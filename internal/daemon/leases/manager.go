// Package leases holds the provider credential leases an agentred runs with
// (规格「凭据 › agentred：按需租用」). A lease is a provider's key and endpoint for a
// bounded time. It lives in this process's memory only: nothing here ever
// reaches state.json, so a restart starts empty and re-requests on first use.
//
// Two sources feed it:
//
//   - the account server, asked with this device's own account credential when a
//     turn, a provider test or a model discovery needs a provider it holds no valid
//     lease for. A lease still in use is renewed when one third of its lifetime
//     remains (on the next use — every gateway request of a running turn is one);
//   - the desktop, which attaches leases to a run it sends over a direct
//     connection. Those are preferred while their holder keeps them: the runtime
//     handlers hold them for that session's process on this device (background
//     work and autonomous turns run after the turn's result), never past the
//     lease's own expires_at, and a newer attach for the same provider and holder
//     replaces the older one.
//
// The account channel's lease-revoked signal drops both kinds at once; removing
// a desktop's pairing drops every lease that desktop attached. Every relay
// (re)connection drops the account-issued ones (DropServerIssued).
//
// While this agentred and the account server use different sync versions
// (syncgate), account-issued leases are neither used nor requested, and one
// issued before that is never used again. Desktop-attached leases are unaffected.
package leases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

const (
	defaultHTTPTimeout = 15 * time.Second
	maxResponseBytes   = 64 << 10
)

// HTTPDoer is the narrow HTTP seam used for lease requests.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Lease is one provider's credential for a bounded time. Secret — never log it.
type Lease struct {
	ProviderKey string
	APIKey      string
	BaseURL     string
	// IssuedAt is when this process received the lease; ExpiresAt is when it stops
	// being usable. Their difference is the lifetime the renewal threshold is a
	// third of.
	IssuedAt  time.Time
	ExpiresAt time.Time
	// Provider is the provider's non-secret metadata a desktop attached with the
	// lease (an agentred paired without logging in has no snapshot to read it
	// from). Nil for account-issued leases.
	Provider *state.LLMProviderMeta
	// AttachedBy is the device fingerprint of the connection that attached the
	// lease (the paired desktop). Unpairing that desktop drops every lease it
	// attached (RevokeAttachedBy). Empty for account-issued leases.
	AttachedBy string
}

type attachedLease struct {
	Lease
	gen uint64
}

// serverLease is an account-issued lease and the stretch of the account
// connection it belongs to (syncgate.Gate.Current): it is usable in that one only.
type serverLease struct {
	Lease
	epoch uint64
}

func (l Lease) validAt(now time.Time) bool {
	return l.APIKey != "" && now.Before(l.ExpiresAt)
}

// dueForRenewal reports whether no more than a third of the lifetime remains.
func (l Lease) dueForRenewal(now time.Time) bool {
	lifetime := l.ExpiresAt.Sub(l.IssuedAt)
	return l.ExpiresAt.Sub(now)*3 <= lifetime
}

// Options supplies the account endpoint and this device's credential.
type Options struct {
	ServerURL   func() string
	AccessToken func() string
	HTTPClient  HTTPDoer
	// Gate is the sync-contract version state shared with the engine snapshot
	// and the device facts report; nil gives this manager one of its own.
	Gate *syncgate.Gate
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Manager is the in-memory lease cache. The zero value is not usable; call New.
type Manager struct {
	serverURL   func() string
	accessToken func() string
	httpClient  HTTPDoer
	gate        *syncgate.Gate
	now         func() time.Time

	// mu is taken inside gate's lock (gate.Commit); never call gate while holding it.
	mu sync.Mutex
	// server holds the account-issued lease per provider key.
	server map[string]serverLease
	// attached holds desktop-attached leases: provider key → holder (one run) → lease.
	attached map[string]map[string]attachedLease
	// attachGen numbers Attach calls so a late release of an earlier attach under
	// the same holder never drops a newer one.
	attachGen uint64
	// requesting serializes requests per provider key so concurrent needs share one.
	requesting map[string]*sync.Mutex
	// revokedGen counts revokes per provider key and revokeAllGen counts revokes of
	// every lease, so an answer requested before a revoke landed is never kept.
	revokedGen   map[string]uint64
	revokeAllGen uint64
}

// New constructs a lease manager.
func New(opts Options) *Manager {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	gate := opts.Gate
	if gate == nil {
		gate = syncgate.New(nil)
	}
	return &Manager{
		serverURL: opts.ServerURL, accessToken: opts.AccessToken, httpClient: client, gate: gate, now: now,
		server: map[string]serverLease{}, attached: map[string]map[string]attachedLease{}, requesting: map[string]*sync.Mutex{},
		revokedGen: map[string]uint64{},
	}
}

// Get returns a usable lease for providerKey: a valid desktop-attached one first,
// then the account-issued one (renewed when a third of its lifetime remains),
// requesting a new one when none is held. It fails with an error wrapping
// rpcerror.ErrProviderLeaseUnavailable when no valid lease can be had, and with
// rpcerror.CodeSyncVersionMismatch while the sync versions differ.
func (m *Manager) Get(ctx context.Context, providerKey, purpose string) (Lease, error) {
	providerKey = strings.TrimSpace(providerKey)
	if lease, ok := m.attachedLease(providerKey); ok {
		return lease, nil
	}
	epoch, paused := m.gate.Current()
	if paused != nil {
		return Lease{}, syncgate.RPCError(paused)
	}
	current, held := m.serverLease(providerKey, epoch)
	if held && !current.dueForRenewal(m.now()) {
		return current, nil
	}

	requesting := m.requestGate(providerKey)
	requesting.Lock()
	defer requesting.Unlock()
	// 等锁期间别人可能已经申请(或续租)到了,也可能发现了版本不一致。
	if epoch, paused = m.gate.Current(); paused != nil {
		return Lease{}, syncgate.RPCError(paused)
	}
	if current, held = m.serverLease(providerKey, epoch); held && !current.dueForRenewal(m.now()) {
		return current, nil
	}
	fresh, err := m.requestUnrevoked(ctx, providerKey, purpose)
	if err == nil {
		return fresh, nil
	}
	if refusal := syncgate.RPCError(err); refusal != nil {
		return Lease{}, refusal
	}
	// 申请失败的这段时间里可能暂停过或换了账号:手上那份旧租约也不能再顶上。
	now, paused := m.gate.Current()
	if paused != nil {
		return Lease{}, syncgate.RPCError(paused)
	}
	if now != epoch {
		held = false
	}
	if errors.Is(err, errRevokedInFlight) {
		// 吊销信号在申请路上到达:旧租约已被 Revoke 丢掉,别再拿它顶上。
		held = false
	}
	if held && errors.Is(err, errRefused) {
		// server 明确拒绝续租(设备被移除、不在「谁能连到」内……):旧租约就此作废,
		// 不等吊销信号送达。
		m.mu.Lock()
		delete(m.server, providerKey)
		m.mu.Unlock()
	} else if held {
		// 续租没成功(server 一时连不上),旧租约还没到期:照用,下一次使用再续。
		return current, nil
	}
	return Lease{}, fmt.Errorf("provider %q: %w: %w", providerKey, rpcerror.ErrProviderLeaseUnavailable, err)
}

// errRevokedInFlight marks a lease answer a revoke signal overtook twice in a row.
var errRevokedInFlight = errors.New("lease revoked while it was being requested")

// requestUnrevoked requests a lease and caches it unless a revoke of that provider
// (or of every lease) arrived while the request was in flight — the server may
// have read the key the revoke retires. Such an answer is discarded and the
// request made once more.
func (m *Manager) requestUnrevoked(ctx context.Context, providerKey, purpose string) (Lease, error) {
	for attempt := 0; attempt < 2; attempt++ {
		gen := m.revocationGen(providerKey)
		request, err := m.gate.Begin()
		if err != nil {
			return Lease{}, err
		}
		fresh, err := m.request(ctx, request, providerKey, purpose)
		if err != nil {
			if m.revocationGen(providerKey) != gen {
				return Lease{}, fmt.Errorf("%w: %w", errRevokedInFlight, err)
			}
			return Lease{}, err
		}
		kept := false
		if _, err := m.gate.Commit(ctx, request, func(epoch uint64) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if kept = m.revocationGenLocked(providerKey) == gen; kept {
				m.server[providerKey] = serverLease{Lease: fresh, epoch: epoch}
			}
			return nil
		}); err != nil {
			return Lease{}, err
		}
		if kept {
			return fresh, nil
		}
	}
	return Lease{}, errRevokedInFlight
}

func (m *Manager) revocationGen(providerKey string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revocationGenLocked(providerKey)
}

// revocationGenLocked folds the per-key and the revoke-all counters into one
// value that changes whenever either does. Caller holds m.mu.
func (m *Manager) revocationGenLocked(providerKey string) uint64 {
	return m.revokedGen[providerKey] + m.revokeAllGen
}

// Attach records the leases a desktop attached to one run (holder names its
// session) and returns the function that drops them when the holder lets go.
// Calling it again is a no-op. A second Attach under the same holder replaces
// that holder's lease of each provider it carries; a late release of the first
// never drops the second.
func (m *Manager) Attach(holder string, leases []Lease) (release func()) {
	now := m.now()
	m.mu.Lock()
	m.attachGen++
	gen := m.attachGen
	for _, lease := range leases {
		key := strings.TrimSpace(lease.ProviderKey)
		if key == "" || !lease.validAt(now) {
			continue
		}
		if lease.IssuedAt.IsZero() {
			lease.IssuedAt = now
		}
		lease.ProviderKey = key
		if m.attached[key] == nil {
			m.attached[key] = map[string]attachedLease{}
		}
		m.attached[key][holder] = attachedLease{Lease: lease, gen: gen}
	}
	m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			for key, holders := range m.attached {
				if current, ok := holders[holder]; ok && current.gen == gen {
					delete(holders, holder)
				}
				if len(holders) == 0 {
					delete(m.attached, key)
				}
			}
		})
	}
}

// AttachedProviders returns, by provider key, the metadata desktops attached
// with still-valid leases that are still held.
func (m *Manager) AttachedProviders() map[string]state.LLMProviderMeta {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]state.LLMProviderMeta{}
	for key, holders := range m.attached {
		for _, lease := range holders {
			if lease.validAt(now) && lease.Provider != nil {
				out[key] = *lease.Provider
				break
			}
		}
	}
	return out
}

// Revoke drops every lease (account-issued and attached) of the named providers
// at once; no names means every lease this process holds.
func (m *Manager) Revoke(providerKeys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(providerKeys) == 0 {
		m.revokeAllGen++
		m.server = map[string]serverLease{}
		m.attached = map[string]map[string]attachedLease{}
		return
	}
	for _, key := range providerKeys {
		key = strings.TrimSpace(key)
		m.revokedGen[key]++
		delete(m.server, key)
		delete(m.attached, key)
	}
}

// DropServerIssued drops every account-issued lease, including answers still in
// flight, and keeps the desktop-attached ones: after a disconnection the revoke
// signals sent meanwhile are lost, so nothing leased before it can be trusted.
func (m *Manager) DropServerIssued() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokeAllGen++
	m.server = map[string]serverLease{}
}

// RevokeAttachedBy drops every desktop-attached lease the connection with this
// device fingerprint attached, whichever holder keeps it — the pairing that
// vouched for it is gone (unpaired, or its token replaced). The holders' later
// releases are no-ops. An empty fingerprint drops nothing.
func (m *Manager) RevokeAttachedBy(fingerprint string) {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, holders := range m.attached {
		for holder, lease := range holders {
			if lease.AttachedBy == fingerprint {
				delete(holders, holder)
			}
		}
		if len(holders) == 0 {
			delete(m.attached, key)
		}
	}
}

func (m *Manager) attachedLease(providerKey string) (Lease, bool) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	var best Lease
	found := false
	for _, lease := range m.attached[providerKey] {
		if lease.validAt(now) && (!found || lease.ExpiresAt.After(best.ExpiresAt)) {
			best, found = lease.Lease, true
		}
	}
	return best, found
}

func (m *Manager) serverLease(providerKey string, epoch uint64) (Lease, bool) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	lease, ok := m.server[providerKey]
	if ok && (!lease.validAt(now) || lease.epoch != epoch) {
		delete(m.server, providerKey)
		return Lease{}, false
	}
	return lease.Lease, ok
}

func (m *Manager) requestGate(providerKey string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	gate, ok := m.requesting[providerKey]
	if !ok {
		gate = &sync.Mutex{}
		m.requesting[providerKey] = gate
	}
	return gate
}

// errRefused marks a lease request the account server answered and refused —
// the device is removed or not allowed, or the provider is out of its reach or
// gone. Unlike an outage it ends a held lease at once.
var errRefused = errors.New("lease refused by the account server")

// refusedStatus reports whether the server's answer is a refusal rather than a
// passing failure (timeouts, rate limits and server errors are passing).
func refusedStatus(code int) bool {
	return code >= http.StatusBadRequest && code < http.StatusInternalServerError &&
		code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

// request asks the account server for a lease. Any failure — not logged in, the
// server unreachable, an endpoint it does not serve yet (404), a refusal, or an
// unusable answer — is an error; the caller maps all of them to "no lease",
// except a sync version mismatch.
func (m *Manager) request(ctx context.Context, request syncgate.Request, providerKey, purpose string) (Lease, error) {
	var baseURL, token string
	if m.serverURL != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(m.serverURL()), "/")
	}
	if m.accessToken != nil {
		token = strings.TrimSpace(m.accessToken())
	}
	if baseURL == "" || token == "" {
		return Lease{}, errors.New("account endpoint or credential missing")
	}
	body, err := json.Marshal(syncwire.LeaseRequest{ProviderKey: providerKey, Purpose: purpose})
	if err != nil {
		return Lease{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+syncwire.PathProviderLease, bytes.NewReader(body))
	if err != nil {
		return Lease{}, fmt.Errorf("build lease request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.gate.Do(m.httpClient, request, req, maxResponseBytes)
	if err != nil {
		return Lease{}, fmt.Errorf("lease request: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if refusedStatus(resp.StatusCode) {
			return Lease{}, fmt.Errorf("lease endpoint returned %s: %w", resp.Status, errRefused)
		}
		return Lease{}, fmt.Errorf("lease endpoint returned %s", resp.Status)
	}
	var response syncwire.LeaseResponse
	if err := cagoenvelope.Decode(resp.Body, &response); err != nil {
		return Lease{}, fmt.Errorf("parse lease response: %w", err)
	}
	now := m.now()
	lease := Lease{
		ProviderKey: strings.TrimSpace(response.ProviderKey), APIKey: response.APIKey, BaseURL: response.BaseURL,
		IssuedAt: now, ExpiresAt: time.UnixMilli(response.ExpiresAt),
	}
	if lease.ProviderKey != providerKey {
		return Lease{}, errors.New("lease response names another provider")
	}
	if !lease.validAt(now) {
		return Lease{}, errors.New("lease response carries no usable credential")
	}
	return lease, nil
}
