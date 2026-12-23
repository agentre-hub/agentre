// Package enginesnapshot pulls the account engine subset needed by agentred.
// It deliberately does not implement the workspace sync_objects protocol.
package enginesnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultHTTPTimeout = 15 * time.Second
	maxResponseBytes   = 4 << 20
)

// HTTPDoer is the narrow HTTP seam used for snapshot pulls.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Options supplies account identity and persistence owned by the daemon.
type Options struct {
	State       *state.State
	ServerURL   func() string
	AccessToken func() string
	HTTPClient  HTTPDoer
	Logf        func(format string, args ...any)
	// Gate is the sync-contract version state shared with the lease manager and
	// the device facts report; nil gives this manager one of its own.
	Gate *syncgate.Gate
	// OnApplied runs after every successfully applied snapshot (the account's
	// engines may have changed, so device facts re-check). Nil means no-op.
	OnApplied func()
	// OnRecovered runs instead of OnApplied when applying the snapshot ended a
	// version pause: whatever was held back meanwhile has to be caught up. Nil
	// falls back to OnApplied.
	OnRecovered func()
}

// Manager owns the latest successful account snapshot. Provider metadata is
// persisted through state.State (it carries no key — keys only ever arrive as
// in-memory leases); engine profiles and this device's per-runtime CLI paths
// stay in memory only — absolute paths and arbitrary argv never enter
// state.json.
type Manager struct {
	state       *state.State
	serverURL   func() string
	accessToken func() string
	httpClient  HTTPDoer
	logf        func(format string, args ...any)
	gate        *syncgate.Gate
	onApplied   func()
	onRecovered func()

	pullMu sync.Mutex
	// rechecks 数已经开始的版本核对:排队期间别人已经核对过的,不再各核对一次。
	rechecks atomic.Uint64
	mu       sync.RWMutex
	// epoch 是**这份快照属于哪一段**(见 syncgate.Gate.Current;0 = 还没有快照)。换了账号
	// 连接、登出或版本不一致之后,快照里的任何东西都不再交出去,直到重新拉到一份。
	epoch uint64
	// account 是这份快照属于哪个账号(state.AccountKey),只用来决定最后副本能不能留下。
	account string
	// paths 是这台设备按运行时类型的 CLI 路径覆盖。
	paths map[string]string
	// profiles 是账号级引擎配置,按 sync ID 存放。它只在内存里 —— config 可能带任意
	// argv(含凭据),落盘会把执行期秘密写进 state.json。
	profiles map[string]Profile
	// removed 是**当前快照里已经没有**的配置的最后一份副本,同样只在内存里。它只服务
	// 已钉住它的会话(spec 2026-11-25「被删的按最后的设置继续」),从不被列出、也不
	// 提供给新会话;daemon 重启后自然消失。
	removed map[string]Profile
	// members 是快照成员一节,按成员同步标识存放,同样只在内存里。它只随整份快照换,不留
	// 最后副本:成员没了,跟随它的会话就按引擎配置跑。
	members map[string]Member
	// plugins 是快照插件一节,按插件同步标识存放,同样只在内存里。只随整份快照整份替换,
	// 不含任何密钥值。
	plugins map[string]syncwire.SnapshotPlugin
}

// Profile 是快照里一份账号级引擎配置:类型、独占设置(整份 syncwire.EngineProfileConfig)
// 加上它绑定的供应商与固定模型。账号侧的派发(控制台、agrctl)只点名引擎配置,这一轮
// 跟随配置时要跑的供应商与模型只能从这里来。
type Profile struct {
	syncwire.EngineProfileConfig
	Type string
	Name string
	// ProviderKey / ModelKey 是配置绑定的供应商与固定模型(皆空 = CLI 自身登录态;
	// ModelKey 空 = 跟随供应商默认模型)。
	ProviderKey string
	ModelKey    string
	// ReasoningEffort / EnvJSON 是配置自己的思考力度与透传环境变量(空 = 走模型 / CLI
	// 默认、不透传);同样只在内存里。
	ReasoningEffort string
	EnvJSON         string
}

// Member 是快照成员一节里的一名成员:它的显示名、**生效**的引擎配置(同步标识,空 = 一份都没有)与
// 它的模型 / 力度覆盖。只点名引擎配置的一轮据此叠上成员那一层。
type Member struct {
	Name                string
	EngineProfileSyncID string
	UIEnabled           bool
	Override            syncwire.MemberOverride
}

// New constructs an engine snapshot manager.
func New(opts Options) *Manager {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	logf := opts.Logf
	if logf == nil {
		logf = log.Printf
	}
	gate := opts.Gate
	if gate == nil {
		var connection func() state.AccountConnection
		if opts.State != nil {
			connection = opts.State.AccountConnection
		}
		gate = syncgate.New(connection)
	}
	return &Manager{
		state: opts.State, serverURL: opts.ServerURL, accessToken: opts.AccessToken,
		httpClient: client, logf: logf, gate: gate,
		onApplied: opts.OnApplied, onRecovered: opts.OnRecovered, paths: map[string]string{},
		profiles: map[string]Profile{}, removed: map[string]Profile{}, members: map[string]Member{},
	}
}

// Pull fetches and atomically applies one complete snapshot. Any fetch, decode,
// validation, or persistence failure leaves provider metadata, CLI paths and
// engine profiles at the previous successful version.
//
// While the account connection is paused for a version mismatch, a pull asks
// healthz first and pulls only when the versions are equal again; applying that
// snapshot is what ends the pause. Callers queued behind a recheck that started
// after they arrived take its outcome instead of asking again.
func (m *Manager) Pull(ctx context.Context) error {
	return m.pull(ctx, m.rechecks.Load())
}

func (m *Manager) pull(ctx context.Context, arrived uint64) error {
	m.pullMu.Lock()
	defer m.pullMu.Unlock()
	if m.state == nil || !m.state.IsLoggedIn() {
		return errors.New("engine snapshot unavailable: daemon is not logged in")
	}
	// 先认账号连接、再取地址与凭据,落地那一刻再认一次(gate.Commit):中途换了账号,这份
	// 应答就不知道属于谁。
	request, paused := m.gate.Begin()
	connection, account := m.state.AccountConnection(), m.state.AccountKey()
	baseURL, token := m.credentials()
	if baseURL == "" || token == "" {
		return errors.New("engine snapshot unavailable: account endpoint or credential missing")
	}
	if paused != nil {
		if m.rechecks.Load() != arrived {
			return paused
		}
		m.rechecks.Add(1)
		var err error
		if request, err = m.gate.Recheck(ctx, request, func(ctx context.Context) error {
			return syncgate.CheckServer(ctx, m.httpClient, baseURL)
		}); err != nil {
			return fmt.Errorf("recheck sync version: %w", err)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appendEndpoint(baseURL, syncwire.PathEngineSnapshot), nil)
	if err != nil {
		return fmt.Errorf("build engine snapshot request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.gate.Do(m.httpClient, request, req, maxResponseBytes)
	if err != nil {
		return fmt.Errorf("engine snapshot request: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("engine snapshot endpoint returned %s", resp.Status)
	}
	var snapshot syncwire.EngineSnapshot
	if err := cagoenvelope.Decode(resp.Body, &snapshot); err != nil {
		return fmt.Errorf("parse engine snapshot response: %w", err)
	}

	providers := make(map[string]state.LLMProviderMeta, len(snapshot.Providers))
	for _, provider := range snapshot.Providers {
		key := strings.TrimSpace(provider.ProviderKey)
		if key == "" {
			return errors.New("engine snapshot contains a provider without provider_key")
		}
		models := make([]state.LLMModelMeta, 0, len(provider.Models))
		for _, model := range provider.Models {
			models = append(models, state.LLMModelMeta{
				ModelKey: model.ModelKey, ModelID: model.ModelID, Name: model.Name, Enabled: model.Enabled,
				ContextWindow: optionalInt(model.ContextWindow), MaxOutput: optionalInt(model.MaxOutput),
				TextOnly: model.TextOnly,
			})
		}
		providers[key] = state.LLMProviderMeta{
			Name: provider.Name, Type: provider.Type, BaseURL: provider.BaseURL,
			DefaultModelKey: provider.DefaultModelKey, Models: models,
		}
	}
	paths := make(map[string]string, len(snapshot.CLIPaths))
	for _, override := range snapshot.CLIPaths {
		if runtime := strings.TrimSpace(override.Runtime); runtime != "" {
			paths[runtime] = override.CLIPath
		}
	}
	profiles := make(map[string]Profile, len(snapshot.EngineProfiles))
	for _, p := range snapshot.EngineProfiles {
		if key := strings.TrimSpace(p.SyncID); key != "" {
			profiles[key] = Profile{
				EngineProfileConfig: cloneEngineProfileConfig(p.Config),
				Type:                strings.TrimSpace(p.Type), Name: p.Name,
				ProviderKey: strings.TrimSpace(p.ProviderKey), ModelKey: strings.TrimSpace(p.ModelKey),
				ReasoningEffort: strings.TrimSpace(p.ReasoningEffort), EnvJSON: strings.TrimSpace(p.EnvJSON),
			}
		}
	}
	members := make(map[string]Member, len(snapshot.Members))
	for _, member := range snapshot.Members {
		if key := strings.TrimSpace(member.SyncID); key != "" {
			members[key] = Member{
				Name:                strings.TrimSpace(member.Name),
				EngineProfileSyncID: strings.TrimSpace(member.EngineProfileSyncID),
				UIEnabled:           member.UIEnabled,
				Override:            cloneMemberOverride(member.MemberOverride),
			}
		}
	}
	plugins := make(map[string]syncwire.SnapshotPlugin, len(snapshot.Plugins))
	for _, plugin := range snapshot.Plugins {
		if key := strings.TrimSpace(plugin.SyncID); key != "" {
			cp := cloneSnapshotPlugin(plugin)
			cp.SyncID = key
			plugins[key] = cp
		}
	}

	recovered, err := m.gate.Commit(ctx, request, func(epoch uint64) error {
		if err := m.state.ReplaceLLMProviders(connection, providers); err != nil {
			return fmt.Errorf("persist: %w", err)
		}
		m.replace(epoch, account, paths, profiles, members, plugins)
		return nil
	})
	if err != nil {
		return fmt.Errorf("apply engine snapshot: %w", err)
	}
	switch {
	case recovered && m.onRecovered != nil:
		m.onRecovered()
	case m.onApplied != nil:
		m.onApplied()
	}
	return nil
}

// replace 换上一份新快照,并留下仍属同一账号、却已不在快照里的配置的最后副本。
func (m *Manager) replace(
	epoch uint64, account string, paths map[string]string, profiles map[string]Profile,
	members map[string]Member, plugins map[string]syncwire.SnapshotPlugin,
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// 账号换了就换一整套:上一账号的现有配置与最后副本都不能留给这一份快照。
	previousProfiles, removed := m.profiles, m.removed
	if account != m.account {
		previousProfiles, removed = nil, map[string]Profile{}
	}
	for key, previous := range previousProfiles {
		if _, present := profiles[key]; present {
			// 配置回来了:当前这份说了算,旧副本作废。
			delete(removed, key)
			continue
		}
		removed[key] = previous
	}
	m.paths = paths
	m.profiles = profiles
	m.removed = removed
	m.members = members
	m.plugins = plugins
	m.account = account
	m.epoch = epoch
}

func optionalInt(v int) *int64 {
	if v == 0 {
		return nil
	}
	n := int64(v)
	return &n
}

// ResolveCLIPath returns this device's CLI path override for a runtime type.
// The boolean is false until a claimed daemon has applied its first snapshot;
// after that, a missing runtime authoritatively means PATH and returns ("", true).
func (m *Manager) ResolveCLIPath(runtimeType string) (string, bool) {
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return "", false
	}
	return m.paths[strings.TrimSpace(runtimeType)], true
}

// ResolveEngineProfile returns the authoritative account engine profile for a
// sync ID and whether the latest successful snapshot carries that entry. An
// absent entry (or an empty sync ID, or before the first successful snapshot,
// or a snapshot that belongs to an account this daemon has since left) returns
// false — callers must keep a directly-supplied profile rather than clearing it,
// because a paired desktop request is not necessarily an account-scoped
// browser/cloud shell request.
//
// The returned profile is a defensive copy: the snapshot is shared across turns,
// so a caller mutating slices or RawMessage must not reach the stored copy.
func (m *Manager) ResolveEngineProfile(syncID string) (Profile, bool) {
	key := strings.TrimSpace(syncID)
	if key == "" {
		return Profile{}, false
	}
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return Profile{}, false
	}
	p, ok := m.profiles[key]
	if !ok {
		return Profile{}, false
	}
	p.EngineProfileConfig = cloneEngineProfileConfig(p.EngineProfileConfig)
	return p, true
}

// ResolvePinnedEngineProfile 是「已钉住这份配置的会话」专用的解析路:当前快照里有就用
// 当前这份,没有就用这台 daemon 运行时见过的最后一份副本(配置被从账号里删掉)。副本只在
// 内存里、只经这一条路交出去 —— 新会话拿不到它,设备情况也不上报它。重启后副本消失,
// 已钉住的会话因此被拒(规则:重启后不再按旧设置跑)。
func (m *Manager) ResolvePinnedEngineProfile(syncID string) (Profile, bool) {
	key := strings.TrimSpace(syncID)
	if key == "" {
		return Profile{}, false
	}
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return Profile{}, false
	}
	p, ok := m.profiles[key]
	if !ok {
		p, ok = m.removed[key]
	}
	if !ok {
		return Profile{}, false
	}
	p.EngineProfileConfig = cloneEngineProfileConfig(p.EngineProfileConfig)
	return p, true
}

// ResolveMember 按成员的同步标识查当前快照里的这名成员。没有快照、快照已不作数(见
// usableEpoch)或快照里没有这名成员时为 false。交回的是副本,调用方改它碰不到快照。
func (m *Manager) ResolveMember(syncID string) (Member, bool) {
	key := strings.TrimSpace(syncID)
	if key == "" {
		return Member{}, false
	}
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return Member{}, false
	}
	member, ok := m.members[key]
	if !ok {
		return Member{}, false
	}
	member.Override = cloneMemberOverride(member.Override)
	return member, true
}

// cloneMemberOverride 复制覆盖里唯一的引用(模型覆盖),存进去的与交出去的互不相通。
func cloneMemberOverride(o syncwire.MemberOverride) syncwire.MemberOverride {
	if o.Model != nil {
		model := *o.Model
		o.Model = &model
	}
	return o
}

// Plugins 返回当前有效快照里的全部插件定义（按 SyncID 排序的深拷贝副本）以及该列表是否权威有效；
// 未登录、未拉取、版本暂停或段号已变化时返回 (nil, false)；已成功拉取且账号下无插件时返回 (nil, true)。
func (m *Manager) Plugins() ([]syncwire.SnapshotPlugin, bool) {
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return nil, false
	}
	if len(m.plugins) == 0 {
		return nil, true
	}
	out := make([]syncwire.SnapshotPlugin, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, cloneSnapshotPlugin(p))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SyncID < out[j].SyncID })
	return out, true
}

// Paused 报告账号连接此刻是否因同步契约版本不一致而暂停。
func (m *Manager) Paused() bool {
	if m.gate == nil {
		return false
	}
	_, paused := m.gate.Current()
	return paused != nil
}

// ResolvePlugin 按插件同步标识查询当前有效快照里的单条插件定义（深拷贝副本）。
func (m *Manager) ResolvePlugin(syncID string) (syncwire.SnapshotPlugin, bool) {
	key := strings.TrimSpace(syncID)
	if key == "" {
		return syncwire.SnapshotPlugin{}, false
	}
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return syncwire.SnapshotPlugin{}, false
	}
	p, ok := m.plugins[key]
	if !ok {
		return syncwire.SnapshotPlugin{}, false
	}
	return cloneSnapshotPlugin(p), true
}

func cloneSnapshotPlugin(in syncwire.SnapshotPlugin) syncwire.SnapshotPlugin {
	out := in
	out.Config = maps.Clone(in.Config)
	out.ToolModes = maps.Clone(in.ToolModes)
	out.AgentSyncIDs = slices.Clone(in.AgentSyncIDs)
	out.ExcludedAgentSyncIDs = slices.Clone(in.ExcludedAgentSyncIDs)
	out.Manifest = clonePluginManifest(in.Manifest)
	if in.Link != nil {
		link := *in.Link
		link.Events = maps.Clone(in.Link.Events)
		link.CreateAgentSyncIDs = slices.Clone(in.Link.CreateAgentSyncIDs)
		link.People = slices.Clone(in.Link.People)
		out.Link = &link
	}
	return out
}

func clonePluginManifest(in syncwire.PluginManifest) syncwire.PluginManifest {
	out := in
	if len(in.Servers) > 0 {
		out.Servers = make([]syncwire.PluginManifestServer, len(in.Servers))
		for i, s := range in.Servers {
			s.Args = slices.Clone(s.Args)
			s.EnvKeys = slices.Clone(s.EnvKeys)
			s.HeaderKeys = slices.Clone(s.HeaderKeys)
			out.Servers[i] = s
		}
	}
	if len(in.Config) > 0 {
		out.Config = make([]syncwire.PluginConfigItem, len(in.Config))
		for i, item := range in.Config {
			item.Options = slices.Clone(item.Options)
			if item.Header != nil {
				hdr := *item.Header
				item.Header = &hdr
			}
			out.Config[i] = item
		}
	}
	out.Events = slices.Clone(in.Events)
	out.Callbacks = slices.Clone(in.Callbacks)
	out.Domains = slices.Clone(in.Domains)
	out.Permissions = slices.Clone(in.Permissions)
	out.Categories = slices.Clone(in.Categories)
	out.Skills = slices.Clone(in.Skills)
	out.UI = in.UI.Clone()
	return out
}

// usableEpoch 交回此刻能用的是哪一段的快照。没登录、或账号连接因版本不一致暂停时没有
// 能用的;换账号、重新登录、暂停过之后段号都变了,内存里的旧快照一律不再作数,下一份成功
// 快照落地才恢复。要在拿 m.mu 之前问:Commit 是先拿 gate 的锁、再拿 m.mu。
func (m *Manager) usableEpoch() (uint64, bool) {
	if m.state == nil || !m.state.IsLoggedIn() {
		return 0, false
	}
	epoch, paused := m.gate.Current()
	return epoch, paused == nil
}

// Engines lists the account engine profiles that carry device facts — ACP,
// Hermes and OpenClaw — keyed by the profile's sync ID and sorted by it. The
// profile's own type decides; empty before the first successful snapshot.
func (m *Manager) Engines() []devicefacts.Engine {
	epoch, usable := m.usableEpoch()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !usable || m.epoch != epoch {
		return nil
	}
	out := make([]devicefacts.Engine, 0, len(m.profiles))
	for syncID, p := range m.profiles {
		switch p.Type {
		case "acp":
			out = append(out, devicefacts.Engine{SyncID: syncID, Runtime: "acp", ACPCommand: p.ACPCommand})
		case "hermes":
			out = append(out, devicefacts.Engine{SyncID: syncID, Runtime: "hermes", HermesURL: p.HermesURL})
		case "openclaw":
			out = append(out, devicefacts.Engine{SyncID: syncID, Runtime: "openclaw", OpenClawGatewayURL: p.OpenClawGatewayURL})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SyncID < out[j].SyncID })
	return out
}

// cloneEngineProfileConfig deep-copies the mutable fields (the argv slice and the
// nested model-routes JSON) so a resolved config never aliases the stored one.
func cloneEngineProfileConfig(cfg syncwire.EngineProfileConfig) syncwire.EngineProfileConfig {
	if len(cfg.ACPArgs) > 0 {
		cfg.ACPArgs = append([]string(nil), cfg.ACPArgs...)
	}
	if len(cfg.ModelRoutes) > 0 {
		cfg.ModelRoutes = append(json.RawMessage(nil), cfg.ModelRoutes...)
	}
	return cfg
}

// PullAsync isolates a trigger failure from relay handling and running rounds.
// Triggers that arrive while the connection is paused share one recheck (see Pull).
func (m *Manager) PullAsync(ctx context.Context, cause string) {
	arrived := m.rechecks.Load()
	go func() {
		err := m.pull(ctx, arrived)
		var mismatch *syncwire.VersionMismatchError
		if errors.As(err, &mismatch) {
			return // 开始暂停与版本变化由 syncgate 各记一次,不按每次触发重复记。
		}
		if err != nil && ctx.Err() == nil {
			m.logf("enginesnapshot.Manager.Pull: pull failed; keeping previous snapshot cause=%s err=%v", cause, err)
		}
	}()
}

func (m *Manager) credentials() (string, string) {
	var baseURL, token string
	if m.serverURL != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(m.serverURL()), "/")
	}
	if m.accessToken != nil {
		token = strings.TrimSpace(m.accessToken())
	}
	return baseURL, token
}

func appendEndpoint(baseURL, endpoint string) string {
	return strings.TrimRight(baseURL, "/") + endpoint
}
