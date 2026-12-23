package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// pluginEntry 保存单个插件的期望定义、收敛状态、当前连接代、日志缓冲区与状态广播通道。
type pluginEntry struct {
	syncID string

	mu               sync.Mutex
	def              Definition
	resolved         *pluginspec.Plugin
	fingerprint      string
	desiredGen       uint64
	settledGen       uint64
	gen              uint64
	active           *connGroup
	drainingCG       *connGroup
	connectCancel    context.CancelFunc
	reconciling      bool
	reconcilePending bool
	forcePending     bool
	connecting       bool
	draining         bool
	idleStopped      bool
	activeCalls      int
	lastActivity     time.Time
	status           Status
	routes           map[string]toolRoute
	lastWWWAuth      []string
	lastAuthURL      string
	stateCh          chan struct{}
	removed          bool

	// secrets 保存当前已知的全部需要遮盖的凭据（含刷新得到的新 OAuth 令牌）。
	secrets          []string
	loggedDroppedCSP map[string]struct{}

	// hostLog 复用 supervise 的 1 MiB 遮盖日志缓冲区，承接 HTTP 插件与宿主层连接错误；
	// procLogs 保存各 stdio 服务的 supervise.Process 日志。
	hostLog  *supervise.Process
	procLogs map[string]*supervise.Process

	refreshSF singleflight.Group
	wakeSF    singleflight.Group
}

func newPluginEntry(syncID string) *pluginEntry {
	return &pluginEntry{
		syncID:           syncID,
		stateCh:          make(chan struct{}),
		hostLog:          supervise.New(supervise.Spec{}),
		procLogs:         make(map[string]*supervise.Process),
		loggedDroppedCSP: make(map[string]struct{}),
	}
}

func (e *pluginEntry) broadcastLocked() {
	close(e.stateCh)
	e.stateCh = make(chan struct{})
}

// abandonConnectLocked 记下「旧连接已断、新连接没接上」：清掉指纹，让排在后面的那次收敛
// 即使配置没变也会重连，而不是把它当成已经就绪。
func (e *pluginEntry) abandonConnectLocked() {
	e.fingerprint = ""
}

// stopOpenCallsLocked 在插件被停用或卸载时立即结束经界面打开的调用，包括正在排空、等待重启的那一代连接上的。
func (e *pluginEntry) stopOpenCallsLocked(reason string) {
	for _, cg := range []*connGroup{e.active, e.drainingCG} {
		if cg != nil {
			cg.openCalls.retire(retireDisable, reason)
		}
	}
}

func (e *pluginEntry) broadcast() {
	e.mu.Lock()
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *pluginEntry) waitSettledForGen(ctx context.Context, targetGen uint64) error {
	for {
		e.mu.Lock()
		done := e.removed || (!e.reconciling && !e.reconcilePending && !e.draining && !e.connecting && e.settledGen >= targetGen)
		ch := e.stateCh
		e.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (e *pluginEntry) resetLogSecrets(secrets []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.secrets = appendUniqueSecrets(nil, secrets...)
	e.hostLog = supervise.New(supervise.Spec{Secrets: e.secrets})
	e.procLogs = make(map[string]*supervise.Process)
	e.loggedDroppedCSP = make(map[string]struct{})
}

func (e *pluginEntry) addSecrets(extra ...string) {
	e.mu.Lock()
	e.secrets = appendUniqueSecrets(e.secrets, extra...)
	e.mu.Unlock()
}

func (e *pluginEntry) redact(s string) string {
	if s == "" {
		return ""
	}
	e.mu.Lock()
	secs := slices.Clone(e.secrets)
	e.mu.Unlock()
	return redactString(s, secs)
}

func (e *pluginEntry) attachProcLog(name string, proc *supervise.Process) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.procLogs[name] = proc
}

func (e *pluginEntry) appendLog(line string) {
	if line == "" {
		return
	}
	redacted := e.redact(line)
	e.mu.Lock()
	logProc := e.hostLog
	e.mu.Unlock()
	if logProc != nil {
		logProc.AppendLog(redacted)
	}
}

func (e *pluginEntry) noteDroppedCSPDomain(domain, uri string) {
	e.mu.Lock()
	if e.loggedDroppedCSP == nil {
		e.loggedDroppedCSP = make(map[string]struct{})
	}
	if _, already := e.loggedDroppedCSP[domain]; already {
		e.mu.Unlock()
		return
	}
	e.loggedDroppedCSP[domain] = struct{}{}
	e.mu.Unlock()
	e.appendLog(fmt.Sprintf("dropped undeclared CSP domain %q from %s", domain, uri))
}

func (e *pluginEntry) declaredDomains() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.resolved == nil {
		return nil
	}
	return slices.Clone(e.resolved.Agentre.Domains)
}

func (e *pluginEntry) setLastWWWAuth(endpointURL string, headers []string) {
	e.mu.Lock()
	e.lastWWWAuth = slices.Clone(headers)
	if endpointURL != "" {
		e.lastAuthURL = endpointURL
	}
	e.mu.Unlock()
}

func (e *pluginEntry) setAccount(account string) {
	e.mu.Lock()
	e.status.Account = account
	e.mu.Unlock()
}

func (e *pluginEntry) setNeedsLogin(reason string) {
	e.mu.Lock()
	e.status.State = StateNeedsLogin
	e.status.Reason = reason
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *pluginEntry) setNeedsConfig(reason string, missing []string) {
	e.mu.Lock()
	e.status.State = StateNeedsConfig
	e.status.Reason = reason
	e.status.MissingConfig = slices.Clone(missing)
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *pluginEntry) setFailedIfCurrent(cg *connGroup, st State, reason string, missing ...[]string) {
	e.mu.Lock()
	if e.active != cg {
		e.mu.Unlock()
		return
	}
	e.status.State = st
	e.status.Reason = reason
	if len(missing) > 0 {
		e.status.MissingConfig = slices.Clone(missing[0])
	}
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *pluginEntry) refreshToolsIfCurrent(cg *connGroup) {
	e.mu.Lock()
	if e.active != cg {
		e.mu.Unlock()
		return
	}
	tools, routes := mergeServerTools(cg.servers)
	e.status.State = StateReady
	e.status.Reason = ""
	e.status.Tools = tools
	e.routes = routes
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *pluginEntry) anyServerRestartingLocked() bool {
	if e.draining {
		return true
	}
	if e.active == nil {
		return false
	}
	for _, sc := range e.active.servers {
		sc.mu.Lock()
		r := sc.restarting
		sc.mu.Unlock()
		if r {
			return true
		}
	}
	return false
}

func (e *pluginEntry) isTransitioningLocked() bool {
	if e.draining || e.connecting || e.reconcilePending || e.reconciling {
		return true
	}
	return e.anyServerRestartingLocked()
}

func (e *pluginEntry) snapshotStatus() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := e.status
	cp.MissingConfig = slices.Clone(e.status.MissingConfig)
	cp.SecretsSet = slices.Clone(e.status.SecretsSet)
	if len(e.status.Tools) > 0 {
		cp.Tools = make([]Tool, len(e.status.Tools))
		for i, tl := range e.status.Tools {
			tl.InputSchema = slices.Clone(tl.InputSchema)
			cp.Tools[i] = tl
		}
	}
	return cp
}

func resolvePluginForDef(def Definition) (*pluginspec.Plugin, error) {
	if def.Dir != "" {
		info, err := os.Stat(def.Dir)
		if err != nil {
			return nil, fmt.Errorf("plugin files missing: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("plugin dir is not a directory: %s", def.Dir)
		}
		if def.Plugin != nil {
			return def.Plugin, nil
		}
		p, _, err := pluginspec.ParsePlugin(def.Dir)
		if err != nil {
			return nil, fmt.Errorf("parse plugin failed: %w", err)
		}
		return p, nil
	}
	if def.Plugin != nil {
		return def.Plugin, nil
	}
	if def.Manifest != nil {
		return pluginFromManifest(def), nil
	}
	return nil, errors.New("plugin files and manifest are both missing")
}

func (h *Host) resolveConfigAndSecrets(syncID string, resolved *pluginspec.Plugin, cfg map[string]string) (vals map[string]string, secrets []string, missing []string) {
	vals = make(map[string]string, len(resolved.Agentre.Config))
	for _, cf := range resolved.Agentre.Config {
		if cf.Secret {
			var v string
			var ok bool
			if h.secrets != nil {
				v, ok, _ = h.secrets.Get(syncID, cf.Key)
			}
			if ok && v != "" {
				vals[cf.Key] = v
				secrets = append(secrets, v)
			} else if cf.Required {
				missing = append(missing, cf.Key)
			}
			continue
		}
		v := cfg[cf.Key]
		if v == "" {
			v = cf.Default
		}
		if v != "" {
			vals[cf.Key] = v
		} else if cf.Required {
			missing = append(missing, cf.Key)
		}
	}
	return vals, secrets, missing
}

func (h *Host) listSecretsSet(syncID string) []string {
	if h.secrets == nil {
		return nil
	}
	keys := h.secrets.Keys(syncID)
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == OAuthSecretKey {
			continue
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// oauthFingerprint 仅对登录身份（issuer、client_id、endpoint_origin、account、是否持有令牌）做指纹，
// 刷新得到新令牌值不会触发下一次 Apply 重连。
func (h *Host) oauthFingerprint(syncID string) string {
	rec, ok, err := h.loadOAuthRecord(syncID)
	if err != nil || !ok {
		return ""
	}
	hasToken := rec.AccessToken != "" || rec.RefreshToken != ""
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	_ = enc.Encode(struct {
		Issuer         string
		ClientID       string
		EndpointOrigin string
		Account        string
		HasToken       bool
	}{
		Issuer:         rec.Issuer,
		ClientID:       rec.ClientID,
		EndpointOrigin: rec.EndpointOrigin,
		Account:        rec.Account,
		HasToken:       hasToken,
	})
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func computeRuntimeFingerprint(def Definition, resolved *pluginspec.Plugin, configVals map[string]string, secretsSet []string, oauthFP string) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(struct {
		Key        string
		Name       string
		Version    string
		Enabled    bool
		Dir        string
		DataDir    string
		Resident   bool
		Resolved   *pluginspec.Plugin
		ConfigVals map[string]string
		SecretsSet []string
		OAuthFP    string
	}{
		Key:        def.Key,
		Name:       def.Name,
		Version:    def.Version,
		Enabled:    def.Enabled,
		Dir:        def.Dir,
		DataDir:    def.DataDir,
		Resident:   def.Resident,
		Resolved:   resolved,
		ConfigVals: configVals,
		SecretsSet: secretsSet,
		OAuthFP:    oauthFP,
	})
	return hex.EncodeToString(h.Sum(nil))
}

func cloneDefinition(d Definition) Definition {
	cp := d
	if d.Config != nil {
		cp.Config = make(map[string]string, len(d.Config))
		for k, v := range d.Config {
			cp.Config[k] = v
		}
	}
	return cp
}
