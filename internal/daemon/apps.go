package daemon

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

const (
	// 设备情况上报里应用一节的字节与条数上限（契约 §3）。
	maxFactApps         = 100
	maxFactAppDescBytes = 2048
	maxFactAppIconBytes = 8 * 1024
	// APP_SESSIONS 单次返回的会话上限。
	maxAppStartedSessions = 50
)

type daemonAppsOptions struct {
	DataDir        string
	State          *state.State
	DB             *gorm.DB
	Issuer         *extidentity.Issuer
	PortForwards   port_forward_repo.PortForwardRepo
	GatewayURL     func() string
	AgrctlDir      string
	StoreOpts      []pluginstore.Option
	StartTimeout   time.Duration
	ProbeInterval  time.Duration
	Now            func() time.Time
	OnFactsChanged func()
	PublishEvent   func(pluginevents.Event)
	AgentName      func(syncID string) string
}

// daemonApps 组合 agentred 侧的程序应用宿主（apphost.Manager）、独立市场缓存（apps/store）、
// state.json 持久化与密钥仓、端口转发映射、授权弹窗等待协调器以及 8 个 AppPort RPC。
type daemonApps struct {
	state          *state.State
	db             *gorm.DB
	issuer         *extidentity.Issuer
	gatewayURL     func() string
	onFactsChanged func()
	publishEvent   func(pluginevents.Event)
	agentName      func(syncID string) string
	now            func() time.Time

	store       *pluginstore.Store
	access      *extidentity.AccessRequests
	manager     *apphost.Manager
	rpcHandlers *pluginrpc.Handlers

	mu          sync.Mutex
	lastAccount string
	lastConn    state.AccountConnection
	closed      bool
}

func newDaemonApps(ctx context.Context, opts daemonAppsOptions) (*daemonApps, error) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	issuer := opts.Issuer
	if issuer == nil {
		issuer = extidentity.NewIssuer()
	}

	appsRoot := ""
	var store *pluginstore.Store
	var mgrAppsDir, mgrDataDir string
	if strings.TrimSpace(opts.DataDir) != "" {
		appsRoot = filepath.Join(opts.DataDir, "apps")
		// 应用使用独立的 store 根（apps/store），不与 plugins/store 共用清扫目录。
		store = pluginstore.New(filepath.Join(appsRoot, "store"), opts.StoreOpts...)
		mgrAppsDir = filepath.Join(appsRoot, "installed")
		mgrDataDir = filepath.Join(appsRoot, "data")
	}

	da := &daemonApps{
		state:          opts.State,
		db:             opts.DB,
		issuer:         issuer,
		gatewayURL:     opts.GatewayURL,
		onFactsChanged: opts.OnFactsChanged,
		publishEvent:   opts.PublishEvent,
		agentName:      opts.AgentName,
		now:            nowFn,
		store:          store,
		access:         extidentity.NewAccessRequests(nowFn, 0),
	}
	if opts.State != nil {
		da.lastAccount = opts.State.AccountKey()
		da.lastConn = opts.State.AccountConnection()
	}

	var mapper apphost.Mapper
	if opts.PortForwards != nil {
		mapper = &dbBoundAppMapper{
			db:    opts.DB,
			inner: portforward.NewAppMapper(opts.PortForwards),
		}
	}

	agrctlDir := strings.TrimSpace(opts.AgrctlDir)
	if agrctlDir == "" {
		agrctlDir = agentruntime.RegisteredAgrctlDir()
	}

	mgr, err := apphost.New(ctx, apphost.Config{
		Records:       stateAppRecords{state: opts.State},
		Secrets:       stateAppSecretStore{state: opts.State},
		Identity:      &daemonAppIdentityAdapter{issuer: issuer, endpoint: opts.GatewayURL},
		Mapper:        mapper,
		AppsDir:       mgrAppsDir,
		DataDir:       mgrDataDir,
		AgrctlDir:     agrctlDir,
		OnChange:      da.onAppChanged,
		OnGaveUp:      da.onAppGaveUp,
		StartTimeout:  opts.StartTimeout,
		ProbeInterval: opts.ProbeInterval,
	})
	if err != nil {
		return nil, err
	}
	da.manager = mgr

	// WebApps 故意留 nil：agentred 只托管程序应用，拒绝安装 kind=web 目录并返回类型化错误。
	da.rpcHandlers = &pluginrpc.Handlers{
		Apps:             &daemonRPCAppAdapter{Manager: mgr, da: da},
		AppSessionLister: da,
		Store:            store,
		AccessRequests:   da.access,
		Now:              nowFn,
	}
	return da, nil
}

// Manager 返回底层 apphost.Manager（供 ctlproxy 应用读写与测试使用）。
func (da *daemonApps) Manager() *apphost.Manager {
	if da == nil {
		return nil
	}
	return da.manager
}

// runningApp 供端口转发打开应用映射时查应用此刻的进程、端口与访问凭据。
func (d *Daemon) runningApp(appID string) (apphost.RunningApp, bool) {
	if mgr := d.apps.Manager(); mgr != nil {
		return mgr.Running(appID)
	}
	return apphost.RunningApp{}, false
}

// Start 在 daemon 启动完成 HTTP gateway 后拉起所有 autostart=true 的程序应用。
func (da *daemonApps) Start(ctx context.Context) {
	if da == nil || da.manager == nil {
		return
	}
	da.manager.StartAutostart(ctx)
}

// Close 停止全部本机程序应用并唤醒所有等待中的授权请求。
func (da *daemonApps) Close(ctx context.Context) error {
	if da == nil {
		return nil
	}
	da.mu.Lock()
	if da.closed {
		da.mu.Unlock()
		return nil
	}
	da.closed = true
	da.mu.Unlock()

	da.cancelPendingAccess()
	if da.manager != nil {
		return da.manager.Close(ctx)
	}
	return nil
}

// AppPort 返回满足 wireinbound.AppPort 的 7 个应用 RPC 处理器视图。
func (da *daemonApps) AppPort() wireinbound.AppPort {
	if da == nil || da.rpcHandlers == nil {
		return nil
	}
	return &daemonAppPortWrapper{inner: da.rpcHandlers.AppPort(), da: da}
}

// SetSecrets 处理 subject.kind=="app" 的入站 PLUGIN_SET_SECRETS 请求。
func (da *daemonApps) SetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	if da == nil || da.rpcHandlers == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	return da.rpcHandlers.PluginSetSecrets(ctx, req)
}

// OnAccountChanged 在 agentred 登出或切换到另一个账号时同步清掉内存里各应用的 AgentAccess
// 授权并取消挂起的授权等待。应用本身与 appSecrets 归属设备，保持继续运行不重启。
func (da *daemonApps) OnAccountChanged() {
	if da == nil || da.state == nil || da.manager == nil {
		return
	}
	loggedIn := da.state.IsLoggedIn()
	curAccount := da.state.AccountKey()
	curConn := da.state.AccountConnection()

	da.mu.Lock()
	accountSwitched := da.lastAccount != "" && curAccount != "" && da.lastAccount != curAccount
	loggedOut := !loggedIn && (da.lastAccount != "" || da.lastConn != curConn)
	da.lastAccount = curAccount
	da.lastConn = curConn
	da.mu.Unlock()

	if !loggedIn || accountSwitched || loggedOut {
		da.cancelPendingAccess()
		// 仅更新 AgentAccess 不会触发 apphost 重启运行中的应用进程。
		empty := apphost.AgentAccess{}
		for _, app := range da.manager.List() {
			if !app.AgentAccess.Enabled && len(app.AgentAccess.AgentSyncIDs) == 0 &&
				app.AgentAccess.DeniedUntil == 0 && !app.AgentAccess.Decided {
				continue
			}
			if _, err := da.manager.Update(context.Background(), app.ID, apphost.UpdateRequest{
				AgentAccess: &empty,
			}); err != nil {
				logger.Default().Warn("daemon.daemonApps.OnAccountChanged: clear agent access failed",
					zap.String("appId", app.ID), zap.Error(err))
			}
		}
		da.triggerFactsChanged()
	}
}

// AppGrant 返回应用当前使用 agent 的实时授权；未登录账号时一律拒绝。
func (da *daemonApps) AppGrant(appID string) (extidentity.AppGrant, bool) {
	if da == nil || da.manager == nil || da.state == nil || !da.state.IsLoggedIn() {
		return extidentity.AppGrant{}, false
	}
	app, err := da.manager.Get(strings.TrimSpace(appID))
	if err != nil {
		return extidentity.AppGrant{}, false
	}
	return extidentity.AppGrant{
		Enabled:      app.AgentAccess.Enabled,
		AgentSyncIDs: slices.Clone(app.AgentAccess.AgentSyncIDs),
	}, true
}

// AppDisplayName 返回应用的展示名，供 TurnOrigin 使用。
func (da *daemonApps) AppDisplayName(appID string) string {
	if da == nil || da.manager == nil {
		return ""
	}
	app, err := da.manager.Get(strings.TrimSpace(appID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(app.Name)
}

// RequestAppAccess 在应用尚未获授权时进入 AccessRequests 等待用户经 APP_AGENT_ANSWER 确认；
// 未登录时直接返回 ErrNotGranted；进入与退出等待都会触发一次轻量设备情况上报，
// 使桌面端与控制台都能看到 pending 状态并弹窗提示。
func (da *daemonApps) RequestAppAccess(ctx context.Context, appID string) error {
	if da == nil || da.manager == nil || da.access == nil || da.state == nil || !da.state.IsLoggedIn() {
		return extidentity.ErrNotGranted
	}
	app, err := da.manager.Get(strings.TrimSpace(appID))
	if err != nil {
		return extidentity.ErrNotGranted
	}
	if app.AgentAccess.Enabled {
		return nil
	}
	dec, reqErr := da.access.Request(ctx, app.ID, app.AgentAccess.DeniedUntil, func() {
		da.triggerFactsChanged()
	})
	da.triggerFactsChanged()
	if reqErr != nil {
		return reqErr
	}
	if !dec.Allow {
		return extidentity.ErrNotGranted
	}
	return nil
}

// DeviceFactsApps 返回满足契约 §3 上限的本机程序应用状态列表（含 pending 标记）。
func (da *daemonApps) DeviceFactsApps() []syncwire.DeviceApp {
	if da == nil || da.manager == nil {
		return nil
	}
	return sanitizeDeviceAppFacts(da.manager.List(), func(appID string) bool {
		return da.access != nil && da.access.Pending(appID)
	})
}

func (da *daemonApps) onAppChanged(_ apphost.App) {
	da.triggerFactsChanged()
}

func (da *daemonApps) onAppGaveUp(app apphost.App) {
	if da == nil || da.publishEvent == nil {
		return
	}
	errMsg := strings.TrimSpace(app.Detail)
	if errMsg == "" {
		errMsg = string(app.Reason)
	}
	da.publishEvent(pluginevents.Event{
		Kind:  pluginevents.KindAppStopped,
		Error: errMsg,
		App: &pluginevents.AppRef{
			ID:   app.ID,
			Name: app.Name,
		},
	})
}

func (da *daemonApps) triggerFactsChanged() {
	if da != nil && da.onFactsChanged != nil {
		da.onFactsChanged()
	}
}

func (da *daemonApps) cancelPendingAccess() {
	if da == nil || da.access == nil || da.manager == nil {
		return
	}
	for _, app := range da.manager.List() {
		if da.access.Pending(app.ID) {
			_, _ = da.access.Answer(app.ID, false, nil)
		}
	}
}

// sanitizeDeviceAppFacts 按契约 §3 截断应用上报字段，避免超限导致整份设备情况上报被拒。
func sanitizeDeviceAppFacts(apps []apphost.App, pendingFn func(appID string) bool) []syncwire.DeviceApp {
	if len(apps) == 0 {
		return nil
	}
	out := make([]syncwire.DeviceApp, 0, min(len(apps), maxFactApps))
	for _, a := range apps {
		if len(out) >= maxFactApps {
			break
		}
		id := truncateUTF8Bytes(strings.TrimSpace(a.ID), maxFactShortBytes)
		if id == "" {
			continue
		}
		icon := a.Icon
		if !pluginspec.IsValidIconDataURI(icon) || len(icon) > maxFactAppIconBytes {
			icon = ""
		}
		reason := strings.TrimSpace(a.Detail)
		if reason == "" {
			reason = string(a.Reason)
		}
		pending := pendingFn != nil && pendingFn(a.ID)
		out = append(out, syncwire.DeviceApp{
			ID:           id,
			Name:         truncateUTF8Bytes(strings.TrimSpace(a.Name), maxFactNameBytes),
			Description:  truncateUTF8Bytes(strings.TrimSpace(a.Description), maxFactAppDescBytes),
			Icon:         icon,
			Version:      truncateUTF8Bytes(strings.TrimSpace(a.Version), maxFactShortBytes),
			Kind:         a.Kind,
			State:        string(a.State),
			Reason:       truncateUTF8Bytes(reason, maxFactReasonBytes),
			Source:       truncateUTF8Bytes(strings.TrimSpace(a.Source), maxFactReasonBytes),
			Autostart:    a.Autostart,
			UsesAgents:   a.UsesAgents,
			VisitorAware: a.VisitorAware,
			Panel:        a.Panel,
			Shareable:    a.Shareable,
			AgentAccess: &syncwire.DeviceAppAgentAccess{
				Enabled:      a.AgentAccess.Enabled,
				AgentSyncIDs: slices.Clone(a.AgentAccess.AgentSyncIDs),
				Pending:      pending,
			},
			Entry: truncateUTF8Bytes(strings.TrimSpace(a.Entry), maxFactNameBytes),
		})
	}
	return out
}

// ── apphost 端口适配器 ────────────────────────────────────────────────────────

type stateAppRecords struct{ state *state.State }

func (r stateAppRecords) List(_ context.Context) ([]apphost.Record, error) {
	if r.state == nil {
		return nil, nil
	}
	return r.state.AppsList(), nil
}

func (r stateAppRecords) Save(_ context.Context, rec apphost.Record) error {
	if r.state == nil {
		return nil
	}
	return r.state.SaveApp(rec)
}

func (r stateAppRecords) Delete(_ context.Context, appID string) error {
	if r.state == nil {
		return nil
	}
	return r.state.DeleteApp(appID)
}

type stateAppSecretStore struct{ state *state.State }

func (s stateAppSecretStore) Get(appID, key string) (string, bool, error) {
	if s.state == nil {
		return "", false, nil
	}
	v, ok := s.state.AppSecret(appID, key)
	return v, ok, nil
}

func (s stateAppSecretStore) Set(appID, key, value string) error {
	if s.state == nil {
		return nil
	}
	return s.state.SetAppSecret(appID, key, value)
}

func (s stateAppSecretStore) Delete(appID, key string) error {
	if s.state == nil {
		return nil
	}
	return s.state.DeleteAppSecret(appID, key)
}

func (s stateAppSecretStore) Keys(appID string) ([]string, error) {
	if s.state == nil {
		return nil, nil
	}
	return s.state.AppSecretKeys(appID), nil
}

type daemonAppIdentityAdapter struct {
	issuer   *extidentity.Issuer
	endpoint func() string
}

func (a *daemonAppIdentityAdapter) Issue(appID string) ([]string, error) {
	sub := extidentity.Subject{Kind: extidentity.KindApp, ID: appID}
	tok, err := a.issuer.Issue(sub)
	if err != nil {
		return nil, err
	}
	env := []string{agentruntime.CtlTokenEnv + "=" + tok}
	if a.endpoint != nil {
		if ep := strings.TrimSpace(a.endpoint()); ep != "" {
			env = append(env, agentruntime.CtlEndpointEnv+"="+ep)
		}
	}
	return env, nil
}

func (a *daemonAppIdentityAdapter) Revoke(appID string) {
	if a.issuer != nil {
		a.issuer.Revoke(extidentity.Subject{Kind: extidentity.KindApp, ID: appID})
	}
}

// dbBoundAppMapper 在 apphost 后台协程调用 Mapper 时补齐本 Daemon 的 SQLite 上下文。
type dbBoundAppMapper struct {
	db    *gorm.DB
	inner apphost.Mapper
}

func (m *dbBoundAppMapper) withDB(ctx context.Context) context.Context {
	if m.db == nil {
		return ctx
	}
	return dbpkg.WithContextDB(ctx, m.db)
}

func (m *dbBoundAppMapper) Ensure(ctx context.Context, appID string, port int) (int64, error) {
	return m.inner.Ensure(m.withDB(ctx), appID, port)
}

func (m *dbBoundAppMapper) Sync(ctx context.Context, appID string, port int) error {
	return m.inner.Sync(m.withDB(ctx), appID, port)
}

func (m *dbBoundAppMapper) Suspend(ctx context.Context, appID string) error {
	return m.inner.Suspend(m.withDB(ctx), appID)
}

func (m *dbBoundAppMapper) Remove(ctx context.Context, appID string) error {
	return m.inner.Remove(m.withDB(ctx), appID)
}

// daemonRPCAppAdapter 在经 RPC 变更应用状态后顺带触发轻量设备情况刷新。
type daemonRPCAppAdapter struct {
	*apphost.Manager
	da *daemonApps
}

func (a *daemonRPCAppAdapter) Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error) {
	out, err := a.Manager.Install(ctx, req)
	if err == nil {
		a.da.triggerFactsChanged()
	}
	return out, err
}

func (a *daemonRPCAppAdapter) Upgrade(ctx context.Context, appID string, req apphost.UpgradeRequest) (apphost.App, error) {
	out, err := a.Manager.Upgrade(ctx, appID, req)
	if err == nil {
		a.da.triggerFactsChanged()
	}
	return out, err
}

func (a *daemonRPCAppAdapter) Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error) {
	out, err := a.Manager.Control(ctx, appID, action)
	if err == nil {
		a.da.triggerFactsChanged()
	}
	return out, err
}

func (a *daemonRPCAppAdapter) Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error) {
	out, err := a.Manager.Update(ctx, appID, req)
	if err == nil {
		a.da.triggerFactsChanged()
	}
	return out, err
}

func (a *daemonRPCAppAdapter) SetSecrets(ctx context.Context, appID string, values map[string]string, remove []string) (apphost.App, error) {
	out, err := a.Manager.SetSecrets(ctx, appID, values, remove)
	if err == nil {
		a.da.triggerFactsChanged()
	}
	return out, err
}

type daemonAppPortWrapper struct {
	inner wireinbound.AppPort
	da    *daemonApps
}

func (w *daemonAppPortWrapper) List(ctx context.Context, req *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
	return w.inner.List(ctx, req)
}
func (w *daemonAppPortWrapper) Install(ctx context.Context, req *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error) {
	return w.inner.Install(ctx, req)
}
func (w *daemonAppPortWrapper) Control(ctx context.Context, req *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
	return w.inner.Control(ctx, req)
}
func (w *daemonAppPortWrapper) Update(ctx context.Context, req *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error) {
	return w.inner.Update(ctx, req)
}
func (w *daemonAppPortWrapper) Log(ctx context.Context, req *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error) {
	return w.inner.Log(ctx, req)
}
func (w *daemonAppPortWrapper) Open(ctx context.Context, req *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
	return w.inner.Open(ctx, req)
}
func (w *daemonAppPortWrapper) AgentAnswer(ctx context.Context, req *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error) {
	resp, err := w.inner.AgentAnswer(ctx, req)
	if err == nil {
		w.da.triggerFactsChanged()
	}
	return resp, err
}

func (w *daemonAppPortWrapper) Sessions(ctx context.Context, req *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error) {
	return w.inner.Sessions(ctx, req)
}

// ListAppSessions 返回指定程序应用在本机发起过的会话列表（关联 daemon_sessions，按时间倒序，最多 50 条）。
func (da *daemonApps) ListAppSessions(ctx context.Context, appID string) ([]pluginrpc.AppStartedSession, error) {
	appID = strings.TrimSpace(appID)
	if da == nil || da.state == nil || da.db == nil || appID == "" {
		return nil, nil
	}
	cids := da.state.ExtSessionsBySubject(string(extidentity.KindApp), appID)
	if len(cids) == 0 {
		return nil, nil
	}
	// 先按归属记录里的发起时间排好，再从新到旧逐条读会话行，读满上限就停：发起记录会一直累积，
	// 不为看不到的旧会话查库。
	startedAt := make(map[string]int64, len(cids))
	for _, cid := range cids {
		if owner, ok := da.state.ExtSessionOwner(cid); ok {
			startedAt[cid] = owner.CreatedAt
		}
	}
	slices.SortFunc(cids, func(a, b string) int {
		if c := cmp.Compare(startedAt[b], startedAt[a]); c != 0 {
			return c
		}
		return strings.Compare(b, a)
	})
	dbCtx := dbpkg.WithContextDB(ctx, da.db)
	out := make([]pluginrpc.AppStartedSession, 0, min(len(cids), maxAppStartedSessions))
	for _, cid := range cids {
		if len(out) == maxAppStartedSessions {
			break
		}
		row, err := session_repo.Session().FindByConversation(dbCtx, cid)
		if err != nil {
			// 读库失败要如实报出去，不能让界面当成「没有发起过会话」。
			return nil, fmt.Errorf("list app sessions: %w", err)
		}
		if row == nil {
			continue
		}
		title := strings.TrimSpace(row.Title)
		if title == "" {
			title = cid
		}
		var agentName string
		if da.agentName != nil && strings.TrimSpace(row.AgentSyncID) != "" {
			agentName = da.agentName(row.AgentSyncID)
		}
		out = append(out, pluginrpc.AppStartedSession{
			ConversationID: cid,
			Title:          title,
			AgentSyncID:    row.AgentSyncID,
			AgentName:      agentName,
			State:          mapDaemonSessionState(row.LifecycleState),
			CreatedAt:      startedAt[cid],
		})
	}
	return out, nil
}

func mapDaemonSessionState(lifecycle string) string {
	switch lifecycle {
	case wire.SessionLifecycleRunning:
		return "running"
	case ctlaccount.StatusWaiting:
		return "waiting"
	case wire.SessionLifecycleFailed:
		return "failed"
	case wire.SessionLifecycleInterrupted:
		return "stopped"
	default:
		return "done"
	}
}

// daemonCombinedPluginPort 把 subject.kind=="app" 的 PLUGIN_SET_SECRETS 分发给 daemonApps，
// 其余 11 个插件 RPC 保持交由 daemonPlugins 处理。
type daemonCombinedPluginPort struct {
	wireinbound.PluginPort
	apps *daemonApps
}

func (p daemonCombinedPluginPort) SetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	if req != nil && req.Subject != nil && req.Subject.Kind == string(extidentity.KindApp) {
		if p.apps == nil {
			return nil, rpcerror.ErrMethodNotFound
		}
		return p.apps.SetSecrets(ctx, req)
	}
	if p.PluginPort == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	return p.PluginPort.SetSecrets(ctx, req)
}

// ── 专用身份（应用 + 插件）对 ctlproxy 的接线 ────────────────────────────────

func (d *Daemon) newCtlExtIdentity(ctlDeps handlers.CtlProxyDeps) *handlers.CtlExtIdentity {
	grants := daemonExtGrants{apps: d.apps, plugins: d.plugins}
	listAccount := func(ctx context.Context) ([]ctlaccount.SessionRow, error) {
		acct, err := handlers.NewCtlAccount(ctlDeps)
		if err != nil {
			return nil, err
		}
		defer acct.Close()
		return acct.ListSessions(ctx, ctlaccount.SessionFilter{})
	}
	sessions := newDaemonExtSessions(d.state, d.db, d.plugins, listAccount)
	if d.plugins != nil {
		d.plugins.SetOnTurnEnded(sessions.MarkEnded)
	}
	policy := extidentity.NewPolicy(grants, sessions)
	return &handlers.CtlExtIdentity{
		Verifier: d.extIssuer,
		Gate:     extidentity.NewCtlGate(policy),
		Grants:   grants,
		Sessions: sessions,
		Host: daemonExtHost{
			apps:     d.apps,
			plugins:  d.plugins,
			state:    d.state,
			sessions: sessions,
		},
	}
}

type daemonExtGrants struct {
	apps    *daemonApps
	plugins *daemonPlugins
}

func (g daemonExtGrants) App(id string) (extidentity.AppGrant, bool) {
	if g.apps == nil {
		return extidentity.AppGrant{}, false
	}
	return g.apps.AppGrant(id)
}

func (g daemonExtGrants) Plugin(syncID string) (extidentity.PluginGrant, bool) {
	if g.plugins == nil {
		return extidentity.PluginGrant{}, false
	}
	return g.plugins.PluginGrant(syncID)
}

const (
	extAccountListCacheTTL = 5 * time.Second
	extAccountListTimeout  = 5 * time.Second
	extFallbackRunningAge  = time.Hour
	extListLagGrace        = 30 * time.Second
	maxEndedTrackEntries   = 2048
)

type daemonExtSessions struct {
	state               *state.State
	db                  *gorm.DB
	plugins             *daemonPlugins
	listAccountSessions func(ctx context.Context) ([]ctlaccount.SessionRow, error)
	now                 func() time.Time

	mu          sync.Mutex
	cacheAt     time.Time
	cacheActive map[string]struct{}
	hasCache    bool
	ended       map[string]time.Time
}

func newDaemonExtSessions(
	st *state.State,
	gormDB *gorm.DB,
	plugins *daemonPlugins,
	listAccount func(ctx context.Context) ([]ctlaccount.SessionRow, error),
) *daemonExtSessions {
	return &daemonExtSessions{
		state:               st,
		db:                  gormDB,
		plugins:             plugins,
		listAccountSessions: listAccount,
		now:                 time.Now,
		ended:               make(map[string]time.Time),
	}
}

func (s *daemonExtSessions) Owner(conversationID string) (extidentity.Subject, bool) {
	if s == nil || s.state == nil || strings.TrimSpace(conversationID) == "" {
		return extidentity.Subject{}, false
	}
	owner, ok := s.state.ExtSessionOwner(strings.TrimSpace(conversationID))
	if !ok {
		return extidentity.Subject{}, false
	}
	sub := extidentity.Subject{Kind: extidentity.SubjectKind(owner.SubjectKind), ID: owner.SubjectID}
	if !sub.Valid() {
		return extidentity.Subject{}, false
	}
	return sub, true
}

// MarkEnded 记录某条远端归属会话已知收口（turn.ended / session.failed），供账号列表不可读时的回退统计排除。
func (s *daemonExtSessions) MarkEnded(conversationID string) {
	if s == nil {
		return
	}
	cid := strings.TrimSpace(conversationID)
	if cid == "" {
		return
	}
	now := s.currentTime()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended == nil {
		s.ended = make(map[string]time.Time)
	}
	s.ended[cid] = now
	if len(s.ended) > maxEndedTrackEntries {
		var oldestID string
		var oldestAt time.Time
		first := true
		for id, at := range s.ended {
			if first || at.Before(oldestAt) {
				oldestID, oldestAt, first = id, at, false
			}
		}
		if oldestID != "" {
			delete(s.ended, oldestID)
		}
	}
}

// ClearEnded 在同一会话上发起新轮次时清除已结束标记。
func (s *daemonExtSessions) ClearEnded(conversationID string) {
	if s == nil {
		return
	}
	cid := strings.TrimSpace(conversationID)
	if cid == "" {
		return
	}
	s.mu.Lock()
	delete(s.ended, cid)
	s.mu.Unlock()
}

func (s *daemonExtSessions) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *daemonExtSessions) activeRemoteSessions() (map[string]struct{}, bool) {
	if s == nil || s.listAccountSessions == nil {
		return nil, false
	}
	now := s.currentTime()
	s.mu.Lock()
	if s.hasCache && now.Sub(s.cacheAt) < extAccountListCacheTTL {
		cached := s.cacheActive
		s.mu.Unlock()
		return cached, true
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), extAccountListTimeout)
	defer cancel()
	rows, err := s.listAccountSessions(ctx)
	if err != nil {
		return nil, false
	}
	active := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Status == ctlaccount.StatusRunning || row.Status == ctlaccount.StatusWaiting {
			active[row.ID] = struct{}{}
		}
	}
	s.mu.Lock()
	s.cacheActive = active
	s.cacheAt = now
	s.hasCache = true
	s.mu.Unlock()
	return active, true
}

func (s *daemonExtSessions) Running(sub extidentity.Subject) int {
	if s == nil || s.state == nil || !sub.Valid() {
		return 0
	}
	cids := s.state.ExtSessionsBySubject(string(sub.Kind), sub.ID)
	if len(cids) == 0 {
		return 0
	}

	running := 0
	var missing []string
	var dbCtx context.Context
	if s.db != nil {
		dbCtx = dbpkg.WithContextDB(context.Background(), s.db)
	}
	for _, cid := range cids {
		if dbCtx != nil {
			row, err := session_repo.Session().FindByConversation(dbCtx, cid)
			if err == nil && row != nil {
				if row.LifecycleState == wire.SessionLifecycleRunning || row.LifecycleState == ctlaccount.StatusWaiting {
					running++
				}
				continue
			}
		}
		missing = append(missing, cid)
	}
	if len(missing) == 0 {
		return running
	}

	active, listed := s.activeRemoteSessions()
	// 账号列表可读时以它为准，只给刚发起、还没登记进列表的会话留一小段宽限；
	// 列表不可读时，1 小时内由本机发起且尚无已知终态的会话都按运行中计入，避免上限失效。
	assumeRunningFor := extFallbackRunningAge
	if listed {
		assumeRunningFor = extListLagGrace
	}
	now := s.currentTime()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cid := range missing {
		if _, ok := active[cid]; ok {
			running++
			continue
		}
		if _, ended := s.ended[cid]; ended {
			continue
		}
		owner, ok := s.state.ExtSessionOwner(cid)
		if ok && owner.CreatedAt > 0 && now.Sub(time.UnixMilli(owner.CreatedAt)) <= assumeRunningFor {
			running++
		}
	}
	return running
}

func (s *daemonExtSessions) Notified(pluginSyncID, conversationID string) bool {
	if s == nil || s.plugins == nil {
		return false
	}
	return s.plugins.WasNotified(pluginSyncID, conversationID)
}

type daemonExtHost struct {
	apps     *daemonApps
	plugins  *daemonPlugins
	state    *state.State
	sessions *daemonExtSessions
}

func (h daemonExtHost) SubjectName(_ context.Context, sub extidentity.Subject) string {
	switch sub.Kind {
	case extidentity.KindApp:
		if h.apps != nil {
			return h.apps.AppDisplayName(sub.ID)
		}
	case extidentity.KindPlugin:
		if h.plugins != nil {
			return h.plugins.PluginDisplayName(sub.ID)
		}
	}
	return ""
}

func (h daemonExtHost) RequestAppAccess(ctx context.Context, appID string) error {
	if h.apps == nil {
		return extidentity.ErrNotGranted
	}
	return h.apps.RequestAppAccess(ctx, appID)
}

func (h daemonExtHost) RecordSessionOwner(_ context.Context, conversationID string, sub extidentity.Subject, person string) error {
	if h.state == nil || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	return h.state.RecordExtSession(strings.TrimSpace(conversationID), state.ExtSessionOwner{
		SubjectKind: string(sub.Kind),
		SubjectID:   sub.ID,
		Person:      strings.TrimSpace(person),
		CreatedAt:   time.Now().UnixMilli(),
	})
}

func (h daemonExtHost) RedeemBind(_ context.Context, pluginSyncID, code, externalID, name string) error {
	if h.plugins == nil {
		return extidentity.ErrCodeInvalid
	}
	return h.plugins.RedeemBind(pluginSyncID, code, externalID, name)
}

func (h daemonExtHost) NotePluginTurn(conversationID, pluginSyncID, externalID string) func() {
	if h.sessions != nil {
		h.sessions.ClearEnded(conversationID)
	}
	if h.plugins != nil {
		return h.plugins.NotePluginTurn(conversationID, pluginSyncID, externalID)
	}
	return func() {}
}

func (d *Daemon) extSessionPluginOrigin(conversationID string) *pluginevents.Origin {
	if d == nil || d.state == nil || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	owner, ok := d.state.ExtSessionOwner(strings.TrimSpace(conversationID))
	if !ok || owner.SubjectKind != string(extidentity.KindPlugin) || owner.SubjectID == "" {
		return nil
	}
	return &pluginevents.Origin{
		PluginSyncID: owner.SubjectID,
		ExternalID:   owner.Person,
	}
}

// sessionSuppressesUISkills 报告该会话是否由消息类插件或应用发起（无界面显示）：
// 未登录时直接跳过（agentred 不注入插件）；优先查 state.json 的 ExtSessionOwner
// （覆盖本机应用与插件发起的会话，跨重启有效），未命中时用有界单行查询读首条用户消息的 TurnOrigin。
func (d *Daemon) sessionSuppressesUISkills(ctx context.Context, conversationID string) bool {
	if d == nil || d.state == nil || !d.state.IsLoggedIn() || strings.TrimSpace(conversationID) == "" {
		return false
	}
	cid := strings.TrimSpace(conversationID)
	if owner, ok := d.state.ExtSessionOwner(cid); ok {
		if agentruntime.IsNonUIOriginKind(owner.SubjectKind) {
			return true
		}
	}
	if d.db == nil {
		return false
	}
	dbCtx := dbpkg.WithContextDB(ctx, d.db)
	localID, err := session_repo.Session().LocalID(dbCtx, cid)
	if err != nil || localID == 0 {
		return false
	}
	firstUser, err := transcript_repo.Message().FirstByRole(dbCtx, localID, "user")
	if err != nil || firstUser == nil {
		return false
	}
	frames, _, err := transcript.ProjectMessages("", []*transcript_entity.Message{firstUser})
	if err != nil {
		return false
	}
	for _, f := range frames {
		if ev, ok := f.Event.(agentruntime.UserMessageEvent); ok && ev.Origin != nil {
			return ev.Origin.SuppressesUISkills()
		}
	}
	return false
}

// lookupSessionOrigins 批量查询一组会话是否由本机应用或插件发起，复用 daemonExtHost.SubjectName 解析展示名。
func (d *Daemon) lookupSessionOrigins(ctx context.Context, conversationIDs []string) (map[string]*agentrewire.TurnOrigin, error) {
	if d == nil || d.state == nil || len(conversationIDs) == 0 {
		return nil, nil
	}
	owners := d.state.ExtSessionOwners(conversationIDs)
	if len(owners) == 0 {
		return nil, nil
	}
	host := daemonExtHost{apps: d.apps, plugins: d.plugins}
	grants := daemonExtGrants{apps: d.apps, plugins: d.plugins}
	out := make(map[string]*agentrewire.TurnOrigin, len(owners))
	for cid, owner := range owners {
		sub := extidentity.Subject{
			Kind: extidentity.SubjectKind(owner.SubjectKind),
			ID:   owner.SubjectID,
		}
		if !sub.Valid() {
			continue
		}
		name := strings.TrimSpace(host.SubjectName(ctx, sub))
		if name == "" {
			name = owner.SubjectID
		}
		origin := &agentrewire.TurnOrigin{
			Kind: owner.SubjectKind,
			Name: name,
		}
		if sub.Kind == extidentity.KindPlugin {
			origin.Person = extidentity.BoundPersonName(grants, owner.SubjectID, owner.Person)
		}
		out[cid] = origin
	}
	return out, nil
}
