package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 登录合并要同步引擎与插件服务一起跑才看得出来：真实的引擎接上一个按契约办事的账号 server 与一张
// 有状态的插件表。插件服务依赖本包，所以用例在 sync_svc_test 包里，这里只把世界搭好导出去。

// ── 插件表 ──────────────────────────────────────────────────────────────────

// PluginTable 是 plugins 表的内存替身：唯一索引、软删与条件更新都按真表办，同步元数据与业务列在
// 同一行里。
type PluginTable struct {
	mu     sync.Mutex
	rows   map[int64]*plugin_entity.Plugin
	nextID int64
	// FailUpdate 非 nil 时整行写入以它失败一次。
	FailUpdate error
}

func (r *PluginTable) put(p *plugin_entity.Plugin) error {
	for id, row := range r.rows {
		if id == p.ID {
			continue
		}
		if row.SyncID == p.SyncID {
			return fmt.Errorf("UNIQUE constraint failed: plugins.sync_id %s", p.SyncID)
		}
		if row.Status == consts.ACTIVE && p.Status == consts.ACTIVE && row.Key == p.Key {
			return fmt.Errorf("UNIQUE constraint failed: plugins.key %s", p.Key)
		}
	}
	cp := *p
	if old := r.rows[p.ID]; old != nil {
		meta := old.SyncMeta
		meta.SyncID = p.SyncID
		cp.SyncMeta = meta
	}
	r.rows[p.ID] = &cp
	return nil
}

func (r *PluginTable) Create(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p.EnsureSyncID()
	if p.Status == 0 {
		p.Status = consts.ACTIVE
	}
	r.nextID++
	p.ID = r.nextID
	return r.put(p)
}

func (r *PluginTable) Update(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.FailUpdate; err != nil {
		r.FailUpdate = nil
		return err
	}
	p.EnsureSyncID()
	return r.put(p)
}

func (r *PluginTable) find(match func(*plugin_entity.Plugin) bool) *plugin_entity.Plugin {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if match(row) {
			cp := *row
			return &cp
		}
	}
	return nil
}

func (r *PluginTable) Find(_ context.Context, id int64) (*plugin_entity.Plugin, error) {
	return r.find(func(p *plugin_entity.Plugin) bool { return p.ID == id && p.IsActive() }), nil
}

func (r *PluginTable) FindByKey(_ context.Context, key string) (*plugin_entity.Plugin, error) {
	return r.find(func(p *plugin_entity.Plugin) bool { return p.Key == key && p.IsActive() }), nil
}

func (r *PluginTable) FindBySyncID(_ context.Context, id string) (*plugin_entity.Plugin, error) {
	return r.find(func(p *plugin_entity.Plugin) bool { return p.SyncID == id && p.IsActive() }), nil
}

func (r *PluginTable) List(context.Context) ([]*plugin_entity.Plugin, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*plugin_entity.Plugin
	for _, row := range r.rows {
		if row.IsActive() {
			cp := *row
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *PluginTable) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row := r.rows[id]; row != nil {
		row.Status = consts.DELETE
	}
	return nil
}

func (r *PluginTable) UpdateDeviceState(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row := r.rows[p.ID]; row != nil {
		row.DeviceStateJSON = p.DeviceStateJSON
	}
	return nil
}

func (r *PluginTable) UpdateOutsideAccount(_ context.Context, p *plugin_entity.Plugin) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rows[p.ID]
	if row == nil || !row.IsActive() || row.SyncID != p.SyncID || row.SyncVersion != 0 {
		return false, nil
	}
	row.Enabled, row.LocalOnly, row.Status, row.DeviceStateJSON = p.Enabled, p.LocalOnly, p.Status, p.DeviceStateJSON
	return true, nil
}

// ByKey 取这个标识现在的那一行；没有时返回 nil。
func (r *PluginTable) ByKey(key string) *plugin_entity.Plugin {
	row, _ := r.FindByKey(context.Background(), key)
	return row
}

// worldState 让插件的同步元数据落在 PluginTable 的行上；取数条件同 syncstate_repo。
type worldState struct {
	*fakeSyncState
	table *PluginTable
}

func (s *worldState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	if kind != syncwire.KindPlugin {
		return false, nil
	}
	row := s.table.find(func(p *plugin_entity.Plugin) bool { return p.SyncID == syncID })
	if row == nil {
		return false, nil
	}
	*dest.(*plugin_entity.Plugin) = *row
	return true, nil
}

func (s *worldState) FindVersion(ctx context.Context, kind, syncID string) (int64, bool, bool, error) {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.FindVersion(ctx, kind, syncID)
	}
	row := s.table.find(func(p *plugin_entity.Plugin) bool { return p.SyncID == syncID })
	if row == nil {
		return 0, false, false, nil
	}
	return row.SyncVersion, row.SyncDeletedAt > 0, true, nil
}

func (s *worldState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta)
	}
	s.table.mu.Lock()
	defer s.table.mu.Unlock()
	for _, row := range s.table.rows {
		if row.SyncID == syncID {
			row.SyncMeta = meta
		}
	}
	return nil
}

func (s *worldState) eachPlugin(fn func(p *plugin_entity.Plugin)) {
	s.table.mu.Lock()
	defer s.table.mu.Unlock()
	for _, row := range s.table.rows {
		if !row.LocalOnly && row.SyncDeletedAt == 0 {
			fn(row)
		}
	}
}

func (s *worldState) ClaimForAccount(ctx context.Context, kind string, accountID int64, except ...string) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
	}
	var out []syncstate_repo.ClaimedRow
	s.eachPlugin(func(p *plugin_entity.Plugin) {
		if p.IsActive() && !p.HasUI() && p.SyncAccountID != accountID {
			p.SyncAccountID, p.SyncVersion = accountID, 0
			out = append(out, syncstate_repo.ClaimedRow{SyncID: p.SyncID})
		}
	})
	return out, nil
}

func (s *worldState) ResetVersions(ctx context.Context, kind string) error {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.ResetVersions(ctx, kind)
	}
	s.eachPlugin(func(p *plugin_entity.Plugin) {
		if p.IsActive() {
			p.SyncVersion = 0
		}
	})
	return nil
}

func (s *worldState) ListUnversioned(ctx context.Context, kind string, accountID int64) ([]string, error) {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.ListUnversioned(ctx, kind, accountID)
	}
	var out []string
	s.eachPlugin(func(p *plugin_entity.Plugin) {
		if p.IsActive() && !p.HasUI() && p.SyncAccountID == accountID && p.SyncVersion == 0 {
			out = append(out, p.SyncID)
		}
	})
	return out, nil
}

func (s *worldState) ListUnsyncedTombstones(ctx context.Context, kind string, accountID int64) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindPlugin {
		return s.fakeSyncState.ListUnsyncedTombstones(ctx, kind, accountID)
	}
	var out []syncstate_repo.ClaimedRow
	s.eachPlugin(func(p *plugin_entity.Plugin) {
		if !p.IsActive() && p.SyncAccountID == accountID && p.SyncVersion != 0 {
			out = append(out, syncstate_repo.ClaimedRow{SyncID: p.SyncID, Version: p.SyncVersion})
		}
	})
	return out, nil
}

// worldAgents 只答「现在有哪些 agent」。
type worldAgents struct {
	agent_repo.AgentRepo
	adapter *fakeAdapter
	state   *fakeSyncState
}

func (a *worldAgents) List(context.Context) ([]*agent_entity.Agent, error) {
	out := make([]*agent_entity.Agent, 0, len(a.adapter.rows))
	for id := range a.adapter.rows {
		meta := a.state.meta["agent:"+id]
		meta.SyncID = id
		out = append(out, &agent_entity.Agent{Name: id, SyncMeta: meta})
	}
	return out, nil
}

// ── 账号 server ─────────────────────────────────────────────────────────────

type serverObject struct {
	kind, syncID, origin string
	version, deletedAt   int64
	payload              json.RawMessage
}

type serverAccount struct {
	version int64
	objects map[string]*serverObject
}

// AccountServer 按契约办事：带界面的插件不接受上行新增，已有的只取客户端能改的字段；安装与启用
// 核对接管内容。Log 按发生的次序记下每一次请求。
type AccountServer struct {
	fakeTransport
	mu       sync.Mutex
	user     func() int64
	accounts map[int64]*serverAccount
	Log      []string
	// published 是来源里有的版本，按提交取。
	published map[string]syncwire.PluginPayload

	// Refuse 非 nil 时安装以它失败；LoseReply 为 true 时安装做完了才断线。
	Refuse    func(syncwire.PluginInstallRequest) error
	LoseReply bool
	Installs  []syncwire.PluginInstallRequest
}

func (s *AccountServer) account() *serverAccount { return s.accountOf(s.user()) }

func (s *AccountServer) accountOf(user int64) *serverAccount {
	acct := s.accounts[user]
	if acct == nil {
		acct = &serverAccount{objects: map[string]*serverObject{}}
		s.accounts[user] = acct
	}
	return acct
}

func (a *serverAccount) save(kind, syncID, origin string, payload any) *serverObject {
	raw, ok := payload.(json.RawMessage)
	if !ok {
		raw, _ = json.Marshal(payload)
	}
	a.version++
	obj := &serverObject{kind: kind, syncID: syncID, origin: origin, version: a.version, payload: raw}
	a.objects[syncID] = obj
	return obj
}

func (o *serverObject) plugin() syncwire.PluginPayload {
	var p syncwire.PluginPayload
	_ = json.Unmarshal(o.payload, &p)
	return p
}

// Publish 让来源里有这个版本。
func (s *AccountServer) Publish(p syncwire.PluginPayload) { s.published[p.Source.Commit] = p }

// Have 把一个插件直接放进当前账号，如同在别的设备上装好的。
func (s *AccountServer) Have(syncID string, p syncwire.PluginPayload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account().save(syncwire.KindPlugin, syncID, "sha256:other", p)
}

// HaveAgent 把一个 agent 直接放进当前账号。
func (s *AccountServer) HaveAgent(syncID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account().save(syncwire.KindAgent, syncID, "sha256:other", map[string]any{
		"name": syncID, "memory_enabled": false,
		"engine": map[string]any{"exec_constraint": map[string]any{"mode": "any"}},
	})
}

// Delete 在账号里删除一个对象，如同在别的设备上卸载。
func (s *AccountServer) Delete(syncID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acct := s.account()
	acct.version++
	obj := acct.objects[syncID]
	obj.version, obj.deletedAt = acct.version, 1
}

// Plugin 取账号 user 里这个插件现在的定义；没有时返回 nil。
func (s *AccountServer) Plugin(user int64, syncID string) *syncwire.PluginPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj := s.accountOf(user).objects[syncID]
	if obj == nil || obj.deletedAt != 0 {
		return nil
	}
	p := obj.plugin()
	return &p
}

// PluginIDs 列出账号 user 里现有的插件。
func (s *AccountServer) PluginIDs(user int64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for id, obj := range s.accountOf(user).objects {
		if obj.kind == syncwire.KindPlugin && obj.deletedAt == 0 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Rebuild 清空 server 的全部数据，如同数据库重建。
func (s *AccountServer) Rebuild() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts = map[int64]*serverAccount{}
}

func (s *AccountServer) SyncPush(_ context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acct := s.account()
	out := make([]syncwire.PushResult, 0, len(items))
	for _, it := range items {
		s.Log = append(s.Log, "push:"+it.Kind+":"+it.SyncID)
		res := syncwire.PushResult{Kind: it.Kind, SyncID: it.SyncID, Status: syncwire.PushStatusAccepted}
		existing := acct.objects[it.SyncID]
		var pushed syncwire.PluginPayload
		_ = json.Unmarshal(it.Payload, &pushed)
		switch {
		case existing != nil && existing.deletedAt != 0:
			res.Status, res.Reason, res.Version = syncwire.PushStatusRejected, syncwire.PushRejectReasonDeleted, existing.version
		case it.DeletedAt != 0:
			obj := acct.save(it.Kind, it.SyncID, "sha256:self", json.RawMessage(nil))
			obj.deletedAt = it.DeletedAt
			res.Version = obj.version
		case it.Kind == syncwire.KindPlugin && existing == nil && pushed.Manifest.UI != nil:
			res.Status, res.Reason = syncwire.PushStatusRejected, "payload_rejected"
		case it.Kind == syncwire.KindPlugin && existing != nil && existing.plugin().Manifest.UI != nil:
			stored := existing.plugin()
			stored.Enabled = stored.Enabled && pushed.Enabled
			stored.Config, stored.ToolModes, stored.Placement, stored.Link = pushed.Config, pushed.ToolModes, pushed.Placement, pushed.Link
			stored.AgentSyncIDs, stored.AutoGrant, stored.ExcludedAgentSyncIDs = pushed.AgentSyncIDs, pushed.AutoGrant, pushed.ExcludedAgentSyncIDs
			res.Version = acct.save(it.Kind, it.SyncID, "sha256:self", stored).version
		default:
			res.Version = acct.save(it.Kind, it.SyncID, "sha256:self", it.Payload).version
		}
		out = append(out, res)
	}
	return out, nil
}

func (s *AccountServer) SyncPull(_ context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pullErr != nil {
		return nil, s.pullErr
	}
	acct := s.account()
	if cursor > acct.version {
		return nil, localsync.ErrCursorUnknown
	}
	var due []*serverObject
	for _, obj := range acct.objects {
		if obj.version > cursor {
			due = append(due, obj)
		}
	}
	slices.SortFunc(due, func(a, b *serverObject) int { return int(a.version - b.version) })
	page := &syncwire.PullPage{NextCursor: cursor}
	if len(due) == 0 {
		s.Log = append(s.Log, "caught-up")
		return page, nil
	}
	// 一页只给一条：没拉完的状态因此真的存在。
	obj := due[0]
	s.Log = append(s.Log, "pull:"+obj.kind+":"+obj.syncID)
	page.Items = []syncwire.PullItem{{
		Kind: obj.kind, SyncID: obj.syncID, Version: obj.version, Payload: obj.payload,
		DeletedAt: obj.deletedAt, OriginFingerprint: obj.origin,
	}}
	page.NextCursor, page.HasMore = obj.version, len(due) > 1
	return page, nil
}

// SetPullErr 让拉取失败；nil 恢复。
func (s *AccountServer) SetPullErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pullErr = err
}

func (s *AccountServer) conflicts(self string, ui *syncwire.PluginManifestUI) []syncwire.PluginClaimConflict {
	var out []syncwire.PluginClaimConflict
	for id, obj := range s.account().objects {
		p := obj.plugin()
		if id == self || obj.kind != syncwire.KindPlugin || obj.deletedAt != 0 || !p.Enabled || p.Manifest.UI == nil {
			continue
		}
		for _, claim := range ui.Claims {
			if slices.Contains(p.Manifest.UI.Claims, claim) {
				out = append(out, syncwire.PluginClaimConflict{SyncID: id, Name: p.Name, Claims: []syncwire.PluginUIClaim{claim}})
			}
		}
	}
	return out
}

func (s *AccountServer) PreviewPlugin(context.Context, syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	return nil, errors.New("登录合并装的是记录在案的那个版本，不需要预览")
}

func (s *AccountServer) InstallPlugin(ctx context.Context, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Installs = append(s.Installs, req)
	s.Log = append(s.Log, "install:"+req.SyncID)
	refuse := s.Refuse
	if refuse != nil {
		// 取来源要很久，期间 server 照样答别的请求。
		s.mu.Unlock()
		err := refuse(req)
		s.mu.Lock()
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct := s.account()
	payload, ok := s.published[req.Source.Commit]
	if !ok {
		return nil, &server_svc.PluginUIError{Code: syncwire.CodePluginSourceUnavailable}
	}
	if !slices.Equal(req.Files, payload.Manifest.UI.Files()) {
		return nil, &server_svc.PluginUIError{Code: syncwire.CodePluginPreviewStale}
	}
	existing := acct.objects[req.SyncID]
	if existing != nil && existing.deletedAt != 0 {
		return nil, &server_svc.PluginUIError{Code: 30802}
	}
	if existing != nil {
		payload = existing.plugin()
	} else {
		for _, obj := range acct.objects {
			if obj.kind == syncwire.KindPlugin && obj.deletedAt == 0 && obj.plugin().Key == req.Key {
				return nil, &server_svc.PluginUIError{Code: 31600}
			}
		}
		payload.Enabled, payload.AutoGrant = !req.Disabled, false
		payload.AgentSyncIDs, payload.ExcludedAgentSyncIDs, payload.ToolModes = nil, nil, nil
		payload.Config, payload.Source = nil, req.Source
		if req.Placement != nil {
			payload.Placement = *req.Placement
		}
	}
	if payload.Enabled {
		if conflicts := s.conflicts(req.SyncID, payload.Manifest.UI); len(conflicts) > 0 {
			return &syncwire.PluginInstallResult{Conflicts: conflicts}, nil
		}
	}
	obj := acct.save(syncwire.KindPlugin, req.SyncID, "", payload)
	if s.LoseReply {
		s.LoseReply = false
		return nil, server_svc.ErrServerUnreachable
	}
	return &syncwire.PluginInstallResult{SyncID: req.SyncID, Version: obj.version, Payload: &payload}, nil
}

func (s *AccountServer) EnablePlugin(_ context.Context, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj := s.account().objects[req.SyncID]
	if obj == nil {
		return nil, &server_svc.PluginUIError{Code: 30801}
	}
	p := obj.plugin()
	p.Enabled = true
	return &syncwire.PluginEnableResult{Version: s.account().save(syncwire.KindPlugin, req.SyncID, "", p).version}, nil
}

func (s *AccountServer) GetPluginFile(context.Context, string, int64) ([]byte, error) {
	return nil, server_svc.ErrPluginFileNotFound
}

// Calls 交出到目前为止的请求次序。
func (s *AccountServer) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Log)
}

// InstallCount 是收到的安装请求数。
func (s *AccountServer) InstallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Installs)
}

// ── 世界 ────────────────────────────────────────────────────────────────────

// PluginWorld 是一台桌面端：真实的同步引擎、插件表与它登录的账号 server。
type PluginWorld struct {
	Engine  SyncSvc
	Table   *PluginTable
	Server  *AccountServer
	h       *harness
	agents  *fakeAdapter
	Emitted func(kinds []string)
}

// NewPluginWorld 搭一台还没有登录的桌面端。
func NewPluginWorld(t *testing.T) *PluginWorld {
	t.Helper()
	h := newHarness(t, true)
	table := &PluginTable{rows: map[int64]*plugin_entity.Plugin{}}
	plugin_repo.RegisterPlugin(table)
	syncstate_repo.RegisterSyncState(&worldState{fakeSyncState: h.state, table: table})
	agents := newFakeAdapter(syncwire.KindAgent)
	agent_repo.RegisterAgent(&worldAgents{adapter: agents, state: h.state})
	server := &AccountServer{
		user:     func() int64 { return h.row.ServerUserID },
		accounts: map[int64]*serverAccount{}, published: map[string]syncwire.PluginPayload{},
	}
	h.svc.transport = server
	h.svc.tx = &countingTx{}
	h.svc.adapters = map[string]adapter{syncwire.KindAgent: agents, syncwire.KindPlugin: &pluginAdapter{}}
	w := &PluginWorld{Engine: h.svc, Table: table, Server: server, h: h, agents: agents}
	h.svc.SetEmitter(func(kinds []string) {
		if w.Emitted != nil {
			w.Emitted(kinds)
		}
	})
	previous := Default()
	SetDefault(h.svc)
	t.Cleanup(func() { SetDefault(previous) })
	w.SignOut()
	return w
}

// SignIn 登录到账号 user；7 与 8 是同一台 server 上的两个账号。
func (w *PluginWorld) SignIn(user int64) {
	w.h.row.ServerURL, w.h.row.ServerUserID, w.h.row.DeviceID = serverA, user, 3
	w.h.row.KeychainAccount, w.h.row.DeviceFingerprint = "k", "sha256:self"
}

func (w *PluginWorld) SignOut() {
	w.h.row.KeychainAccount, w.h.row.ServerUserID, w.h.row.DeviceID = "", 0, 0
}

// AddAgent 在本机新建一个还没上过云的 agent。
func (w *PluginWorld) AddAgent(syncID string) {
	w.agents.rows[syncID] = syncID
	w.h.state.unowned[syncwire.KindAgent] = append(w.h.state.unowned[syncwire.KindAgent], syncstate_repo.ClaimedRow{SyncID: syncID})
}

// QueueUpload 直接往出站队列里放一条改动。
func (w *PluginWorld) QueueUpload(accountID int64, syncID, op string, base int64) {
	_ = w.h.outbound.Create(context.Background(), &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: accountID, EntityType: syncwire.KindPlugin, EntitySyncID: syncID, Op: op, BaseVersion: base,
	})
}

// QueueLen 是还没送出的改动数。
func (w *PluginWorld) QueueLen() int { return len(w.h.outbound.rows) }

// LostChanges 是「没能同步的改动」。
func (w *PluginWorld) LostChanges() []*syncqueue_entity.LostChange { return w.h.lost.rows }

func (w *PluginWorld) MustSync(t *testing.T) {
	t.Helper()
	require.NoError(t, w.Engine.SyncOnce(context.Background()))
}
