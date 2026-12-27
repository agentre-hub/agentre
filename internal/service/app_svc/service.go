package app_svc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

const (
	defaultAccountDevicesCacheTTL = 15 * time.Second
	defaultAccountDevicesTimeout  = 2 * time.Second
	defaultRemoteAppsCacheTTL     = 3 * time.Second
	defaultRemoteAppsFetchTimeout = 3 * time.Second
	maxCachedRemoteDevices        = 128

	// 契约 §3 设备情况上报字节/数量上限（由上报方截断，避免整份上报被拒）。
	maxDeviceFactsApps      = 100
	maxDeviceAppNameBytes   = 256
	maxDeviceAppReasonBytes = 1024
	maxDeviceAppDescBytes   = 2048
	maxDeviceAppIconBytes   = 8 * 1024
	maxPendingAccessPrompts = 256
)

type cachedRemoteApps struct {
	apps      []pluginrpc.LiveApp
	fetchedAt time.Time
}

type remoteDeviceAppsEntry struct {
	fp              string
	name            string
	online          bool
	unauthenticated bool
	apps            []pluginrpc.LiveApp
}

type realSyncNotifier struct{}

func (realSyncNotifier) NotifyCreate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	sync_svc.NotifyCreate(ctx, kind, localID, meta)
}
func (realSyncNotifier) NotifyUpdate(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	sync_svc.NotifyUpdate(ctx, kind, localID, meta)
}
func (realSyncNotifier) NotifyDelete(ctx context.Context, kind string, localID int64, meta syncmeta_entity.SyncMeta) {
	sync_svc.NotifyDelete(ctx, kind, localID, meta)
}
func (realSyncNotifier) NotifyConfigChanged(kinds ...string) {
	sync_svc.NotifyConfigChanged(kinds...)
}

// Service 是桌面端应用域服务的具体实现。
type Service struct {
	webAppsRepo     app_repo.WebAppRepo
	deviceAppsRepo  app_repo.DeviceAppRepo
	appSessionsRepo app_repo.AppSessionRepo
	sessionsLookup  SessionLookupPort
	agentsLookup    AgentLookupPort
	secretStore     *KeychainSecretStore
	store           *pluginstore.Store
	manager         *apphost.Manager
	access          *extidentity.AccessRequests
	deviceClient    *pluginrpc.DeviceClient
	rpcHandlers     *pluginrpc.Handlers
	deviceFacts     DeviceFactsPort
	remoteDevices   RemoteDevicesPort
	accountDevices  AccountDevicesPort
	shares          server_svc.AppShareClient
	syncNotify      SyncNotifier

	hostname               func() (string, error)
	now                    func() time.Time
	accountDevicesCacheTTL time.Duration
	accountDevicesTimeout  time.Duration

	rowMu sync.Mutex

	emitMu           sync.RWMutex
	emitChanged      func()
	emitAccessPrompt func(AppAgentAccessPrompt)
	onFactsChanged   func()

	forwarderMu  sync.RWMutex
	forwarder    AppForwarder
	localForward *portforward.Handlers

	eventsMu sync.RWMutex
	events   EventPublisher

	promptsMu      sync.Mutex
	pendingPrompts map[string]AppAgentAccessPrompt

	acctDevMu         sync.Mutex
	acctDevCached     []AccountDeviceSummary
	acctDevHasCache   bool
	acctDevFetchedAt  time.Time
	acctDevRefreshing bool
	acctDevInFlight   chan struct{}

	remoteAppsMu    sync.Mutex
	remoteAppsCache map[string]cachedRemoteApps

	bgMu      sync.Mutex
	bgClosed  bool
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	startOnce sync.Once
	closeOnce sync.Once
}

var _ AppSvc = (*Service)(nil)

// New 构造桌面端应用服务并装配内部 apphost.Manager、独立存储根、密钥仓、端口映射器与入站 RPC。
func New(ctx context.Context, deps Deps) (*Service, error) {
	dataDir := strings.TrimSpace(deps.DataDir)
	appsRoot := ""
	if dataDir != "" {
		appsRoot = filepath.Join(dataDir, "apps")
	}

	kc := deps.Keychain
	if kc == nil {
		kc = keychain.Default()
	}
	secretStore := NewKeychainSecretStore(kc, appsRoot)

	store := deps.Store
	if store == nil && appsRoot != "" {
		// 应用使用独立的 store 目录根，避免与 plugin_svc 的 plugins/store 互相清扫干扰。
		store = pluginstore.New(filepath.Join(appsRoot, "store"))
	}

	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hostnameFn := deps.Hostname
	if hostnameFn == nil {
		hostnameFn = os.Hostname
	}
	access := deps.Access
	if access == nil {
		access = extidentity.NewAccessRequests(nowFn, 0)
	}
	syncNotify := deps.SyncNotify
	if syncNotify == nil {
		syncNotify = realSyncNotifier{}
	}
	acctTTL := deps.AccountDevicesCacheTTL
	if acctTTL <= 0 {
		acctTTL = defaultAccountDevicesCacheTTL
	}
	acctTimeout := deps.AccountDevicesTimeout
	if acctTimeout <= 0 {
		acctTimeout = defaultAccountDevicesTimeout
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())

	s := &Service{
		webAppsRepo:            deps.WebApps,
		deviceAppsRepo:         deps.DeviceApps,
		appSessionsRepo:        deps.AppSessions,
		sessionsLookup:         deps.Sessions,
		agentsLookup:           deps.Agents,
		secretStore:            secretStore,
		store:                  store,
		access:                 access,
		deviceFacts:            deps.DeviceFacts,
		remoteDevices:          deps.RemoteDevices,
		accountDevices:         deps.AccountDevices,
		shares:                 deps.ShareClient,
		syncNotify:             syncNotify,
		emitChanged:            deps.EmitChanged,
		emitAccessPrompt:       deps.EmitAccessPrompt,
		onFactsChanged:         deps.OnFactsChanged,
		forwarder:              deps.Forwarder,
		events:                 deps.Events,
		hostname:               hostnameFn,
		now:                    nowFn,
		accountDevicesCacheTTL: acctTTL,
		accountDevicesTimeout:  acctTimeout,
		pendingPrompts:         make(map[string]AppAgentAccessPrompt),
		remoteAppsCache:        make(map[string]cachedRemoteApps),
		bgCtx:                  bgCtx,
		bgCancel:               bgCancel,
	}

	dialer := deps.Dialer
	if dialer == nil {
		dialer = &desktopDeviceDialer{svc: s}
	}
	s.deviceClient = pluginrpc.NewDeviceClient(dialer)

	records := newDeviceAppRecords(deps.DeviceApps)
	var mapper apphost.Mapper
	if deps.PortForwards != nil {
		mapper = portforward.NewAppMapper(deps.PortForwards)
		s.localForward = portforward.NewHandlers(portforward.Options{
			Repo: deps.PortForwards, Dial: portforward.DialTarget, Apps: s.RunningApp,
		})
	}

	mgrAppsDir := ""
	mgrDataDir := ""
	if appsRoot != "" {
		mgrAppsDir = filepath.Join(appsRoot, "installed")
		mgrDataDir = filepath.Join(appsRoot, "data")
	}

	mgr, err := apphost.New(ctx, apphost.Config{
		Records:       records,
		Secrets:       secretStore,
		Identity:      deps.Identity,
		Mapper:        mapper,
		AppsDir:       mgrAppsDir,
		DataDir:       mgrDataDir,
		AgrctlDir:     deps.AgrctlDir,
		OnChange:      s.onLocalAppChanged,
		OnGaveUp:      s.onLocalAppGaveUp,
		StartTimeout:  deps.StartTimeout,
		ProbeInterval: deps.ProbeInterval,
		Clock:         deps.Clock,
		Backoff:       deps.Backoff,
	})
	if err != nil {
		bgCancel()
		return nil, err
	}
	s.manager = mgr
	s.initInboundHandlers()
	return s, nil
}

// launchBG 在 bgMu 保护下检查关闭标志后再 bgWG.Add(1)，杜绝 WaitGroup.Add 与 Wait 竞态。
func (s *Service) launchBG(fn func(context.Context)) bool {
	s.bgMu.Lock()
	if s.bgClosed {
		s.bgMu.Unlock()
		return false
	}
	s.bgWG.Add(1)
	bgCtx := s.bgCtx
	s.bgMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		fn(bgCtx)
	}()
	return true
}

// Start 在后台异步拉起所有 autostart=true 的本机程序应用，绝不阻塞窗口启动。
func (s *Service) Start(_ context.Context) {
	s.startOnce.Do(func() {
		s.launchBG(func(bgCtx context.Context) {
			if s.manager != nil {
				s.manager.StartAutostart(bgCtx)
			}
		})
	})
}

// Close 停止所有后台任务与本机程序应用子进程，确保退出时不留孤儿进程。
func (s *Service) Close(ctx context.Context) error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.bgMu.Lock()
		s.bgClosed = true
		s.bgCancel()
		s.bgMu.Unlock()

		if s.manager != nil {
			closeErr = s.manager.Close(ctx)
		}
		s.bgWG.Wait()
	})
	return closeErr
}

func (s *Service) SetEmitter(emit func()) {
	s.emitMu.Lock()
	s.emitChanged = emit
	s.emitMu.Unlock()
}

func (s *Service) SetAccessPromptEmitter(emit func(AppAgentAccessPrompt)) {
	s.emitMu.Lock()
	s.emitAccessPrompt = emit
	s.emitMu.Unlock()
}

func (s *Service) SetAppForwarder(forwarder AppForwarder) {
	s.forwarderMu.Lock()
	s.forwarder = forwarder
	s.forwarderMu.Unlock()
}

func (s *Service) appForwarder() AppForwarder {
	s.forwarderMu.RLock()
	defer s.forwarderMu.RUnlock()
	return s.forwarder
}

func (s *Service) closeAppForward(deviceFingerprint, appID string) {
	if forwarder := s.appForwarder(); forwarder != nil {
		forwarder.CloseApp(deviceFingerprint, appID)
	}
}

// ServeLocalForward 见 AppSvc。本机应用与远端应用走同一份设备侧判定，凭据也由它写入。
func (s *Service) ServeLocalForward(conn *protorpc.Conn) {
	portforward.BindConn(conn, s.localForward, func(context.Context) error { return nil })
}

func (s *Service) SetEventPublisher(pub EventPublisher) {
	s.eventsMu.Lock()
	s.events = pub
	s.eventsMu.Unlock()
}

func (s *Service) notifyChanged() {
	s.emitMu.RLock()
	fn := s.emitChanged
	factsFn := s.onFactsChanged
	s.emitMu.RUnlock()
	if fn != nil {
		fn()
	}
	if factsFn != nil {
		factsFn()
	}
}

func (s *Service) emitPrompt(p AppAgentAccessPrompt) {
	s.emitMu.RLock()
	fn := s.emitAccessPrompt
	s.emitMu.RUnlock()
	if fn != nil {
		fn(p)
	}
}

// OnSyncApplied 在同步下行落地 web_app 变更时通知前端刷新（同步回调内绝不发起网络或进程启动）。
func (s *Service) OnSyncApplied(_ context.Context, kinds []string) {
	for _, k := range kinds {
		if k == syncwire.KindWebApp {
			s.notifyChanged()
			return
		}
	}
}

func (s *Service) onLocalAppChanged(app apphost.App) {
	if app.State != apphost.StateRunning {
		s.closeAppForward(s.localFingerprint(), app.ID)
	}
	s.notifyChanged()
}

func (s *Service) onLocalAppGaveUp(app apphost.App) {
	s.notifyChanged()

	s.eventsMu.RLock()
	pub := s.events
	s.eventsMu.RUnlock()
	if pub == nil {
		return
	}

	at := s.now().UnixMilli()
	errText := strings.TrimSpace(app.Detail)
	if errText == "" {
		errText = string(app.Reason)
	}
	ev := pluginevents.Event{
		Kind: pluginevents.KindAppStopped,
		At:   at,
		Device: &pluginevents.DeviceRef{
			Fingerprint: s.localFingerprint(),
			Name:        s.localDeviceName(),
		},
		App: &pluginevents.AppRef{
			ID:   app.ID,
			Name: app.Name,
		},
		Error: errText,
	}
	ev.ID = pluginevents.StableEventID(ev)
	pub.Publish(ev)
}

// RunningApp 见 AppSvc。
func (s *Service) RunningApp(appID string) (apphost.RunningApp, bool) {
	if s == nil || s.manager == nil {
		return apphost.RunningApp{}, false
	}
	return s.manager.Running(appID)
}

// StoreKeysInUse 返回当前已安装本机程序应用的 ID 集合，供 plugin_svc 清扫 store 时跳过。
// 数据库读取失败时必须原样返回错误（绝不当作空集），由调用方跳过清扫。
func (s *Service) StoreKeysInUse(ctx context.Context) (map[string]struct{}, error) {
	if s.deviceAppsRepo == nil {
		return nil, nil
	}
	rows, err := s.deviceAppsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r != nil && r.AppID != "" {
			out[r.AppID] = struct{}{}
		}
	}
	return out, nil
}

// ── 专用身份宿主端口 ────────────────────────────────────────────────────────

// GetAppGrant 返回指定本机程序应用当前的 agent 使用授权快照（供 extidentity.Grants 实时读取）。
func (s *Service) GetAppGrant(appID string) (extidentity.AppGrant, bool) {
	if s.manager == nil || strings.TrimSpace(appID) == "" {
		return extidentity.AppGrant{}, false
	}
	a, err := s.manager.Get(appID)
	if err != nil {
		return extidentity.AppGrant{}, false
	}
	return extidentity.AppGrant{
		Enabled:      a.AgentAccess.Enabled,
		AgentSyncIDs: slices.Clone(a.AgentAccess.AgentSyncIDs),
	}, true
}

// AppDisplayName 返回本机程序应用的展示名（供 TurnOrigin 使用）。
func (s *Service) AppDisplayName(appID string) string {
	if s.manager == nil || strings.TrimSpace(appID) == "" {
		return ""
	}
	if a, err := s.manager.Get(appID); err == nil {
		return a.Name
	}
	return ""
}

// RequestAppAccess 在应用首次请求使用 agent 时发起授权弹窗事件并等待用户确认（最长 10 分钟）。
func (s *Service) RequestAppAccess(ctx context.Context, appID string) error {
	if s.manager == nil {
		return extidentity.ErrNotGranted
	}
	app, err := s.manager.Get(appID)
	if err != nil {
		return extidentity.ErrNotGranted
	}
	if app.AgentAccess.Enabled {
		return nil
	}
	if s.access == nil {
		return extidentity.ErrNotGranted
	}

	prompt := AppAgentAccessPrompt{
		AppID:             app.ID,
		AppName:           app.Name,
		DeviceFingerprint: s.localFingerprint(),
	}
	dec, reqErr := s.access.Request(ctx, app.ID, app.AgentAccess.DeniedUntil, func() {
		s.addPendingPrompt(prompt)
		s.emitPrompt(prompt)
		s.notifyChanged()
	})
	if !s.access.Pending(app.ID) {
		s.removePendingPrompt(app.ID)
		s.notifyChanged()
	}
	if reqErr != nil {
		return reqErr
	}
	if !dec.Allow {
		return extidentity.ErrNotGranted
	}
	return nil
}

// PendingAgentAccessRequests 返回当前所有正在等待用户回答的应用使用 agent 请求。
func (s *Service) PendingAgentAccessRequests(_ context.Context) []AppAgentAccessPrompt {
	s.promptsMu.Lock()
	defer s.promptsMu.Unlock()
	out := make([]AppAgentAccessPrompt, 0, len(s.pendingPrompts))
	for _, p := range s.pendingPrompts {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppID < out[j].AppID })
	return out
}

func (s *Service) addPendingPrompt(p AppAgentAccessPrompt) {
	s.promptsMu.Lock()
	defer s.promptsMu.Unlock()
	if len(s.pendingPrompts) >= maxPendingAccessPrompts {
		// 达到上界时先清理已经不再 pending 的条目。
		for k := range s.pendingPrompts {
			if s.access == nil || !s.access.Pending(k) {
				delete(s.pendingPrompts, k)
			}
		}
	}
	s.pendingPrompts[p.AppID] = p
}

func (s *Service) removePendingPrompt(appID string) {
	s.promptsMu.Lock()
	delete(s.pendingPrompts, appID)
	s.promptsMu.Unlock()
}

// ── 列表、安装、登记与升级 ───────────────────────────────────────────────────

// ListApps 聚合网页应用、本机程序应用及来自设备情况的其他设备程序应用（含离线设备）。
func (s *Service) ListApps(ctx context.Context) ([]AppView, error) {
	var out []AppView

	// 1. 单文件网页应用（同步，未登录时本地也有）。
	if s.webAppsRepo != nil {
		rows, err := s.webAppsRepo.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row == nil {
				continue
			}
			out = append(out, s.webAppToView(row))
		}
	}

	// 2. 本机程序应用（实时状态来自 apphost.Manager）。
	if s.manager != nil {
		for _, a := range s.manager.List() {
			out = append(out, s.localAppToView(a))
		}
	}

	// 3. 其他设备的程序应用：在线设备并行实时拉取 AppList（总耗时限时 3 秒、短缓存 3 秒、失败回落 deviceFacts）；
	// 离线设备沿用已上报的 deviceFacts。
	for _, dev := range s.listRemoteDeviceApps(ctx) {
		for _, da := range dev.apps {
			out = append(out, s.remoteAppToView(da, dev.fp, dev.name, dev.online, dev.unauthenticated))
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		if out[i].DeviceFingerprint != out[j].DeviceFingerprint {
			return out[i].DeviceFingerprint < out[j].DeviceFingerprint
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetApp 按 ID（与可选设备指纹）查询单个应用视图；不存在返回 (nil, nil)。
func (s *Service) GetApp(ctx context.Context, id, deviceFingerprint string) (*AppView, error) {
	id = strings.TrimSpace(id)
	fp := strings.TrimSpace(deviceFingerprint)
	if id == "" {
		return nil, nil
	}

	if fp == "" && s.webAppsRepo != nil {
		row, err := s.webAppsRepo.FindBySyncID(ctx, id)
		if err != nil {
			return nil, err
		}
		if row != nil {
			v := s.webAppToView(row)
			return &v, nil
		}
	}

	if s.isLocalDevice(fp) && s.manager != nil {
		if a, err := s.manager.Get(id); err == nil {
			v := s.localAppToView(a)
			return &v, nil
		}
	}

	list, err := s.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID != id {
			continue
		}
		if fp == "" || list[i].DeviceFingerprint == fp {
			v := list[i]
			return &v, nil
		}
	}
	return nil, nil
}

// ListDevices 列出可用于安装程序应用的全部设备（本机 + 配对/账号设备），本机名为宿主 hostname。
func (s *Service) ListDevices(ctx context.Context) ([]plugin_svc.PluginDeviceOption, error) {
	selfFP := s.localFingerprint()
	seen := map[string]plugin_svc.PluginDeviceOption{}
	if selfFP != "" {
		seen[selfFP] = plugin_svc.PluginDeviceOption{
			Fingerprint: selfFP,
			Name:        s.localDeviceName(),
			Kind:        string(dispatch.KindDesktop),
			Online:      true,
			IsCurrent:   true,
		}
	}
	if s.remoteDevices != nil {
		if devs, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d == nil || d.LeftAccount || d.DaemonFingerprint == "" {
					continue
				}
				fp := string(d.DaemonFingerprint)
				cur := seen[fp]
				cur.Fingerprint = fp
				if d.Name != "" {
					cur.Name = d.Name
				}
				if cur.Kind == "" {
					cur.Kind = string(dispatch.KindAgentred)
				}
				cur.Online = cur.Online || d.Online
				seen[fp] = cur
			}
		}
	}
	for _, ad := range s.listAccountDevicesCached(ctx) {
		fp := string(ad.Fingerprint)
		if fp == "" {
			continue
		}
		cur := seen[fp]
		cur.Fingerprint = fp
		if ad.Name != "" && !cur.IsCurrent {
			cur.Name = ad.Name
		}
		if ad.Kind != "" {
			cur.Kind = ad.Kind
		}
		if ad.IsThisDevice || (selfFP != "" && fp == selfFP) {
			cur.IsCurrent = true
			cur.Online = true
			if cur.Name == "" {
				cur.Name = s.localDeviceName()
			}
		} else {
			cur.Online = cur.Online || ad.Online
		}
		seen[fp] = cur
	}

	out := make([]plugin_svc.PluginDeviceOption, 0, len(seen))
	for _, opt := range seen {
		if opt.Name == "" {
			opt.Name = opt.Fingerprint
		}
		out = append(out, opt)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsCurrent != out[j].IsCurrent {
			return out[i].IsCurrent
		}
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ListAgents 列出可授权给应用使用的全部 agent。
func (s *Service) ListAgents(ctx context.Context) ([]AppAgentOption, error) {
	if s.agentsLookup == nil {
		return []AppAgentOption{}, nil
	}
	rows, err := s.agentsLookup.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AppAgentOption, 0, len(rows))
	for _, a := range rows {
		if a == nil || a.SyncID == "" {
			continue
		}
		out = append(out, AppAgentOption{
			SyncID:        a.SyncID,
			Name:          a.Name,
			AvatarColor:   a.AvatarColor,
			AvatarDataURL: a.AvatarDataURL,
			IconKey:       a.AvatarIcon,
		})
	}
	return out, nil
}

// RegisterDirectoryApp 登记一个本地目录（或指定远端设备目录）为应用：
// 本机目录下 app.json 为 kind=web 时创建/更新同步网页应用；kind=program 时交由 apphost 安装并启动。
func (s *Service) RegisterDirectoryApp(ctx context.Context, input AppRegisterDirectoryInput) (*AppView, error) {
	dir := strings.TrimSpace(input.Path)
	if dir == "" {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("directory path is required")
	}
	targetFP := strings.TrimSpace(input.DeviceFingerprint)
	if !s.isLocalDevice(targetFP) {
		if !s.isDeviceOnline(ctx, targetFP) {
			return nil, ErrDeviceOffline
		}
		installed, err := s.deviceClient.AppInstall(ctx, targetFP, pluginstore.Source{
			Kind: pluginstore.KindApp,
			Type: pluginstore.SourceTypeDirectory,
			Path: dir,
		}, nil, nil)
		if err != nil {
			return nil, err
		}
		s.invalidateRemoteAppsCache(targetFP)
		s.notifyChanged()
		v := s.remoteAppToView(installed, targetFP, s.deviceDisplayName(ctx, targetFP), true, s.isUnauthenticatedAgentred(ctx, targetFP))
		return &v, nil
	}

	manifest, err := pluginspec.ParseApp(dir)
	if err != nil {
		return nil, err
	}
	if manifest.Kind == pluginspec.AppKindWeb {
		return s.upsertWebAppFromDirectory(ctx, dir, manifest)
	}
	installed, err := s.manager.Install(ctx, apphost.InstallRequest{
		Dir:     dir,
		Source:  "directory",
		Managed: false,
	})
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	v := s.localAppToView(installed)
	return &v, nil
}

// InstallFromMarket 从市场来源安装网页应用或程序应用（选定一台在线设备或本机）。
func (s *Service) InstallFromMarket(ctx context.Context, input InstallMarketAppInput) (*AppView, error) {
	src := input.Source
	if src.Kind == "" {
		src.Kind = pluginstore.KindApp
	}
	if src.ID == "" {
		src.ID = strings.TrimSpace(input.AppID)
	}
	targetFP := strings.TrimSpace(input.DeviceFingerprint)

	// 网页应用随账号同步、不占设备，直接在本机拉取并落入 web_apps。
	if input.Kind == pluginspec.AppKindWeb {
		if s.store == nil {
			return nil, pluginrpc.ErrInvalidParams.WithMessage("app store unavailable")
		}
		fetched, err := s.store.Fetch(ctx, src)
		if err != nil {
			return nil, err
		}
		defer s.cleanupFetchedStore(src.Type, fetched)
		if fetched.App == nil || fetched.App.Kind != pluginspec.AppKindWeb {
			return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("fetched item is not a web app")
		}
		return s.upsertWebAppFromDirectory(ctx, fetched.Dir, fetched.App)
	}

	// 远端设备安装程序应用。
	if !s.isLocalDevice(targetFP) {
		if !s.isDeviceOnline(ctx, targetFP) {
			return nil, ErrDeviceOffline
		}
		installed, err := s.deviceClient.AppInstall(ctx, targetFP, src, maps.Clone(input.Config), maps.Clone(input.Secrets))
		if err != nil {
			return nil, err
		}
		s.invalidateRemoteAppsCache(targetFP)
		s.notifyChanged()
		v := s.remoteAppToView(installed, targetFP, s.deviceDisplayName(ctx, targetFP), true, s.isUnauthenticatedAgentred(ctx, targetFP))
		return &v, nil
	}

	if s.store == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("app store unavailable")
	}
	fetched, err := s.store.Fetch(ctx, src)
	if err != nil {
		return nil, err
	}
	defer s.cleanupFetchedStore(src.Type, fetched)
	if fetched.App == nil {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("fetched item does not contain valid app.json")
	}
	if fetched.App.Kind == pluginspec.AppKindWeb {
		return s.upsertWebAppFromDirectory(ctx, fetched.Dir, fetched.App)
	}
	sourceLabel := src.URL
	if sourceLabel == "" {
		sourceLabel = src.Archive
	}
	if sourceLabel == "" {
		sourceLabel = "market"
	}
	if existing, gerr := s.manager.Get(fetched.App.ID); gerr == nil {
		if !existing.Managed {
			// 用户目录登记的同名应用绝不被市场安装覆盖。
			return nil, fmt.Errorf("%w: %s", apphost.ErrAlreadyExists, existing.ID)
		}
		updated, uerr := s.manager.Upgrade(ctx, existing.ID, apphost.UpgradeRequest{
			Dir:    fetched.Dir,
			Source: sourceLabel,
		})
		if uerr != nil {
			return nil, uerr
		}
		s.notifyChanged()
		v := s.localAppToView(updated)
		return &v, nil
	}
	installed, err := s.manager.Install(ctx, apphost.InstallRequest{
		Dir:     fetched.Dir,
		Source:  sourceLabel,
		Managed: true,
		Config:  maps.Clone(input.Config),
		Secrets: maps.Clone(input.Secrets),
	})
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	v := s.localAppToView(installed)
	return &v, nil
}

// UpgradeApp 先在后台目录完整下载并校验新版本（期间旧版本保持运行），确认无误后再原子切换升级。
func (s *Service) UpgradeApp(ctx context.Context, appID string, src pluginstore.Source) (*AppView, error) {
	if s.store == nil || s.manager == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("app manager unavailable")
	}
	if _, err := s.manager.Get(appID); err != nil {
		return nil, err
	}
	src.Kind = pluginstore.KindApp
	if src.ID == "" {
		src.ID = appID
	}
	// 下载与校验阶段不停止旧版本，旧应用继续对外提供服务。
	fetched, err := s.store.Fetch(ctx, src)
	if err != nil {
		return nil, err
	}
	defer s.cleanupFetchedStore(src.Type, fetched)
	if fetched.App == nil || fetched.App.Kind != pluginspec.AppKindProgram {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("upgrade source is not a program app")
	}
	sourceLabel := src.URL
	if sourceLabel == "" {
		sourceLabel = src.Archive
	}
	updated, err := s.manager.Upgrade(ctx, appID, apphost.UpgradeRequest{
		Dir:    fetched.Dir,
		Source: sourceLabel,
	})
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	v := s.localAppToView(updated)
	return &v, nil
}

// cleanupFetchedStore 在安装、升级或网页导入结束（含失败）后清理 apps/store/<id> 临时副本；
// 对目录来源绝不删除用户目录。
func (s *Service) cleanupFetchedStore(sourceType string, fetched pluginstore.Fetched) {
	if sourceType == pluginstore.SourceTypeDirectory {
		return
	}
	if s.store != nil && fetched.App != nil && fetched.App.ID != "" {
		_ = s.store.Remove(fetched.App.ID)
		return
	}
	if strings.TrimSpace(fetched.Dir) != "" {
		_ = os.RemoveAll(fetched.Dir)
	}
}

const maxAppStartedSessions = 50

// listLocalAppSessions 返回本机指定应用发起过的会话列表（来自 app_sessions kind=started，关联 chat_sessions 与 agents，最多 50 条）。
func (s *Service) listLocalAppSessions(ctx context.Context, appID string) ([]AppStartedSessionView, error) {
	if s.appSessionsRepo == nil || strings.TrimSpace(appID) == "" {
		return []AppStartedSessionView{}, nil
	}
	links, err := s.appSessionsRepo.ListBySubject(ctx, app_entity.SubjectKindApp, appID)
	if err != nil {
		return nil, err
	}
	agentByID := map[int64]AppAgentOption{}
	if s.agentsLookup != nil {
		if agents, aerr := s.agentsLookup.List(ctx); aerr == nil {
			for _, a := range agents {
				if a != nil {
					agentByID[a.ID] = AppAgentOption{SyncID: a.SyncID, Name: a.Name}
				}
			}
		}
	}

	out := make([]AppStartedSessionView, 0, min(len(links), maxAppStartedSessions))
	for _, lk := range links {
		if lk == nil || lk.Kind != app_entity.SessionKindStarted {
			continue
		}
		item := AppStartedSessionView{
			ConversationID: lk.ConversationID,
			Title:          lk.ConversationID,
			UpdatedAt:      lk.CreatedAt,
		}
		if s.sessionsLookup != nil {
			if sess, serr := s.sessionsLookup.FindByConversationID(ctx, lk.ConversationID); serr == nil && sess != nil {
				item.SessionID = sess.ID
				if strings.TrimSpace(sess.Title) != "" {
					item.Title = sess.Title
				}
				if sess.Updatetime > 0 {
					item.UpdatedAt = sess.Updatetime
				}
				if ag, ok := agentByID[sess.AgentID]; ok {
					item.AgentName = ag.Name
					item.AgentSyncID = ag.SyncID
				}
				item.State = mapSessionState(sess.AgentStatus)
			}
		}
		out = append(out, item)
		if len(out) >= maxAppStartedSessions {
			break
		}
	}
	return out, nil
}

func mapSessionState(agentStatus string) string {
	switch agentStatus {
	case "running":
		return "running"
	case "waiting":
		return "waiting"
	case "error":
		return "failed"
	case "stopped":
		return "stopped"
	default:
		return "done"
	}
}

// ── 设备情况上报（契约 §3 字节上限与 UTF-8 字符边界截断） ───────────────────

// DeviceFactsApps 产出本机所有程序应用的设备情况摘要，严格遵守契约 §3 截断上限，
// 防止单个超长字段导致整份设备情况上报被 server 拒绝。
func (s *Service) DeviceFactsApps(_ context.Context) []syncwire.DeviceApp {
	if s.manager == nil {
		return nil
	}
	apps := s.manager.List()
	if len(apps) > maxDeviceFactsApps {
		apps = apps[:maxDeviceFactsApps]
	}
	out := make([]syncwire.DeviceApp, 0, len(apps))
	for _, a := range apps {
		icon := a.Icon
		if !pluginspec.IsValidIconDataURI(icon) || len(icon) > maxDeviceAppIconBytes {
			// 契约 §3：应用 icon 须为合法 data URI 且超过 8 KiB 时整体省略，绝不截断损坏。
			icon = ""
		}
		reason := string(a.Reason)
		if a.Detail != "" {
			if reason != "" {
				reason = reason + ": " + a.Detail
			} else {
				reason = a.Detail
			}
		}
		pending := s.access != nil && s.access.Pending(a.ID)
		out = append(out, syncwire.DeviceApp{
			ID:           truncateUTF8Bytes(a.ID, maxDeviceAppNameBytes),
			Name:         truncateUTF8Bytes(a.Name, maxDeviceAppNameBytes),
			Description:  truncateUTF8Bytes(a.Description, maxDeviceAppDescBytes),
			Icon:         icon,
			Version:      truncateUTF8Bytes(a.Version, maxDeviceAppNameBytes),
			Kind:         a.Kind,
			State:        string(a.State),
			Reason:       truncateUTF8Bytes(reason, maxDeviceAppReasonBytes),
			Source:       truncateUTF8Bytes(a.Source, maxDeviceAppNameBytes),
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
			Entry: truncateUTF8Bytes(a.Entry, maxDeviceAppNameBytes),
		})
	}
	return out
}

// truncateUTF8Bytes 在不超过 maxBytes 字节的前提下按 UTF-8 字符边界截断字符串。
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// ── CtlAppGateway（供 ctl_svc.RegisterApps 接入 agrctl create/list/delete app）──

// CtlAppGateway 返回满足 ctl_svc.AppGateway 的网关，使 agrctl create app 同时支持 kind=web 与 kind=program 目录。
func (s *Service) CtlAppGateway() ctl_svc.AppGateway {
	return &ctlAppGateway{svc: s}
}

type ctlAppGateway struct{ svc *Service }

func (g *ctlAppGateway) List() []apphost.App {
	var out []apphost.App
	if g.svc.manager != nil {
		out = append(out, g.svc.manager.List()...)
	}
	if g.svc.webAppsRepo != nil {
		if rows, err := g.svc.webAppsRepo.List(context.Background()); err == nil {
			for _, w := range rows {
				if w == nil {
					continue
				}
				out = append(out, apphost.App{
					ID:        w.SyncID,
					Name:      w.Name,
					Icon:      w.Icon,
					Kind:      syncwire.AppKindWeb,
					State:     apphost.StateRunning,
					CreatedAt: w.Createtime,
				})
			}
		}
	}
	return out
}

func (g *ctlAppGateway) Get(appID string) (apphost.App, error) {
	if g.svc.manager != nil {
		if a, err := g.svc.manager.Get(appID); err == nil {
			return a, nil
		}
	}
	if g.svc.webAppsRepo != nil {
		if w, err := g.svc.webAppsRepo.FindBySyncID(context.Background(), appID); err == nil && w != nil {
			return apphost.App{
				ID:        w.SyncID,
				Name:      w.Name,
				Icon:      w.Icon,
				Kind:      syncwire.AppKindWeb,
				State:     apphost.StateRunning,
				CreatedAt: w.Createtime,
			}, nil
		}
	}
	return apphost.App{}, apphost.ErrNotFound
}

func (g *ctlAppGateway) Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error) {
	manifest, err := pluginspec.ParseApp(req.Dir)
	if err != nil {
		return apphost.App{}, err
	}
	if manifest.Kind == pluginspec.AppKindWeb {
		v, uerr := g.svc.upsertWebAppFromDirectory(ctx, req.Dir, manifest)
		if uerr != nil {
			return apphost.App{}, uerr
		}
		return apphost.App{
			ID:    v.ID,
			Name:  v.Name,
			Icon:  v.Icon,
			Kind:  syncwire.AppKindWeb,
			State: apphost.StateRunning,
			Dir:   req.Dir,
		}, nil
	}
	installed, err := g.svc.manager.Install(ctx, req)
	if err == nil {
		g.svc.notifyChanged()
	}
	return installed, err
}

func (g *ctlAppGateway) Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error) {
	if g.svc.webAppsRepo != nil {
		if w, err := g.svc.webAppsRepo.FindBySyncID(ctx, appID); err == nil && w != nil {
			return apphost.App{}, apphost.ErrUnsupportedKind
		}
	}
	if g.svc.manager == nil {
		return apphost.App{}, apphost.ErrNotFound
	}
	out, err := g.svc.manager.Control(ctx, appID, action)
	if err == nil {
		g.svc.notifyChanged()
	}
	return out, err
}

func (g *ctlAppGateway) Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error) {
	if g.svc.webAppsRepo != nil {
		if w, err := g.svc.webAppsRepo.FindBySyncID(ctx, appID); err == nil && w != nil {
			return apphost.App{}, apphost.ErrUnsupportedKind
		}
	}
	if g.svc.manager == nil {
		return apphost.App{}, apphost.ErrNotFound
	}
	out, err := g.svc.manager.Update(ctx, appID, req)
	if err == nil {
		g.svc.notifyChanged()
	}
	return out, err
}

func (g *ctlAppGateway) Delete(ctx context.Context, appID string) error {
	if g.svc.manager != nil {
		if _, err := g.svc.manager.Get(appID); err == nil {
			if derr := g.svc.manager.Delete(ctx, appID); derr != nil {
				return derr
			}
			if g.svc.appSessionsRepo != nil {
				_ = g.svc.appSessionsRepo.DeleteBySubject(ctx, app_entity.SubjectKindApp, appID)
			}
			g.svc.deleteProgramAppShareBestEffort(appID, g.svc.localFingerprint())
			g.svc.notifyChanged()
			return nil
		}
	}
	if g.svc.webAppsRepo != nil {
		if w, err := g.svc.webAppsRepo.FindBySyncID(ctx, appID); err == nil && w != nil {
			return g.svc.DeleteWebApp(ctx, appID)
		}
	}
	return apphost.ErrNotFound
}

// ── 内部视图映射与设备在线态辅助 ────────────────────────────────────────────

func (s *Service) localAppToView(a apphost.App) AppView {
	reasonStr := string(a.Reason)
	if a.Detail != "" {
		if reasonStr != "" {
			reasonStr = reasonStr + ": " + a.Detail
		} else {
			reasonStr = a.Detail
		}
	}
	reasonCode, crashLoop := ReasonCodeForApp(string(a.State), string(a.Reason), true)
	originType := "directory"
	originDir := a.Dir
	originURL := ""
	if a.Managed {
		originType = "market"
		originDir = ""
		if strings.HasPrefix(a.Source, "http://") || strings.HasPrefix(a.Source, "https://") {
			originURL = a.Source
		}
	}
	cfgFields := make([]plugin_svc.PluginConfigFieldSpec, 0, len(a.ConfigSchema))
	for _, f := range a.ConfigSchema {
		var hdr *plugin_svc.PluginConfigHeaderSpec
		if f.Header != nil {
			hdr = &plugin_svc.PluginConfigHeaderSpec{Name: f.Header.Name, Prefix: f.Header.Prefix}
		}
		cfgFields = append(cfgFields, plugin_svc.PluginConfigFieldSpec{
			Key:         f.Key,
			Title:       f.Title,
			Description: f.Description,
			Type:        f.Type,
			Options:     slices.Clone(f.Options),
			Secret:      f.Secret,
			Required:    f.Required,
			Default:     f.Default,
			Header:      hdr,
		})
	}
	pending := s.access != nil && s.access.Pending(a.ID)
	ids := slices.Clone(a.AgentAccess.AgentSyncIDs)
	if ids == nil {
		ids = []string{}
	}
	return AppView{
		ID:                a.ID,
		Name:              a.Name,
		Description:       a.Description,
		Icon:              a.Icon,
		Version:           a.Version,
		Kind:              syncwire.AppKindProgram,
		State:             string(a.State),
		Reason:            reasonStr,
		ReasonCode:        reasonCode,
		CrashLoopStopped:  crashLoop,
		DeviceFingerprint: s.localFingerprint(),
		DeviceName:        s.localDeviceName(),
		DeviceOnline:      true,
		Source: AppOriginView{
			Type:      originType,
			Managed:   a.Managed,
			Directory: originDir,
			URL:       originURL,
		},
		Autostart:     a.Autostart,
		Entry:         a.Entry,
		ConfigFields:  cfgFields,
		Config:        maps.Clone(a.Config),
		SecretsSet:    slices.Clone(a.SecretsSet),
		MissingConfig: slices.Clone(a.MissingConfig),
		UsesAgents:    a.UsesAgents,
		VisitorAware:  a.VisitorAware,
		Panel:         AppPanelView(a.Panel),
		Shareable:     a.Shareable,
		AgentAccess: &AppAgentAccessView{
			Enabled:      a.AgentAccess.Enabled,
			AgentSyncIDs: ids,
			Pending:      pending,
		},
		UpdatedAt: a.CreatedAt,
	}
}

func (s *Service) remoteAppToView(da pluginrpc.LiveApp, fp, devName string, online, unauthenticated bool) AppView {
	reasonCode, crashLoop := ReasonCodeForApp(da.State, da.Reason, online)
	origin := remoteAppOriginFromSource(da.Source)
	icon := da.Icon
	if !pluginspec.IsValidIconDataURI(icon) {
		icon = ""
	}
	var cfgFields []plugin_svc.PluginConfigFieldSpec
	if len(da.ConfigFields) > 0 {
		cfgFields = make([]plugin_svc.PluginConfigFieldSpec, 0, len(da.ConfigFields))
		for _, f := range da.ConfigFields {
			cfgFields = append(cfgFields, plugin_svc.PluginConfigFieldSpec{
				Key:         f.Key,
				Title:       f.Title,
				Description: f.Description,
				Type:        f.Type,
				Options:     slices.Clone(f.Options),
				Secret:      f.Secret,
				Required:    f.Required,
				Default:     f.Default,
			})
		}
	}
	var accessView *AppAgentAccessView
	if unauthenticated {
		// 未登录账号的 agentred 上没有 agent 数据，应用无法使用 agent，授权项需明示要求登录。
		accessView = &AppAgentAccessView{
			Enabled:               false,
			AgentSyncIDs:          []string{},
			Pending:               false,
			DeviceUnauthenticated: true,
		}
	} else if da.AgentAccess != nil {
		ids := slices.Clone(da.AgentAccess.AgentSyncIDs)
		if ids == nil {
			ids = []string{}
		}
		accessView = &AppAgentAccessView{
			Enabled:      da.AgentAccess.Enabled,
			AgentSyncIDs: ids,
			Pending:      da.AgentAccess.Pending,
		}
	}
	return AppView{
		ID:                da.ID,
		Name:              da.Name,
		Description:       da.Description,
		Icon:              icon,
		Version:           da.Version,
		Kind:              syncwire.AppKindProgram,
		State:             da.State,
		Reason:            da.Reason,
		ReasonCode:        reasonCode,
		CrashLoopStopped:  crashLoop,
		DeviceFingerprint: fp,
		DeviceName:        devName,
		DeviceOnline:      online,
		Source:            origin,
		Autostart:         da.Autostart,
		Entry:             da.Entry,
		ConfigFields:      cfgFields,
		Config:            maps.Clone(da.Config),
		SecretsSet:        slices.Clone(da.SecretsSet),
		MissingConfig:     slices.Clone(da.MissingConfig),
		UsesAgents:        da.UsesAgents,
		VisitorAware:      da.VisitorAware,
		Panel:             AppPanelView(da.Panel),
		Shareable:         da.Shareable,
		AgentAccess:       accessView,
	}
}

func remoteAppOriginFromSource(source string) AppOriginView {
	src := strings.TrimSpace(source)
	switch {
	case src == "" || src == "directory":
		return AppOriginView{Type: "directory", Managed: false}
	case src == "agent":
		return AppOriginView{Type: "agent", Managed: false}
	case hasHTTPURLScheme(src):
		return AppOriginView{Type: "market", Managed: true, URL: src}
	default:
		return AppOriginView{Type: "market", Managed: true}
	}
}

func hasHTTPURLScheme(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func (s *Service) invalidateRemoteAppsCache(fp string) {
	s.remoteAppsMu.Lock()
	defer s.remoteAppsMu.Unlock()
	if fp == "" {
		clear(s.remoteAppsCache)
		return
	}
	delete(s.remoteAppsCache, fp)
}

func (s *Service) listRemoteDeviceApps(ctx context.Context) []remoteDeviceAppsEntry {
	selfFP := s.localFingerprint()
	onlineByFP, nameByFP := s.devicePresenceMap(ctx)

	factsByFP := map[string][]syncwire.DeviceApp{}
	factsNameByFP := map[string]string{}
	if s.deviceFacts != nil {
		if views, err := s.deviceFacts.List(ctx); err == nil {
			for _, dv := range views {
				if dv == nil {
					continue
				}
				fp := string(dv.Fingerprint)
				if fp == "" || (selfFP != "" && fp == selfFP) {
					continue
				}
				if dv.Name != "" {
					factsNameByFP[fp] = dv.Name
				}
				if dv.Facts != nil {
					factsByFP[fp] = dv.Facts.Apps
				}
			}
		}
	}

	fpsSet := map[string]struct{}{}
	for fp := range factsByFP {
		fpsSet[fp] = struct{}{}
	}
	for fp, online := range onlineByFP {
		if online && fp != "" && (selfFP == "" || fp != selfFP) {
			fpsSet[fp] = struct{}{}
		}
	}
	if len(fpsSet) == 0 {
		return nil
	}

	now := s.now()
	liveByFP := map[string][]pluginrpc.LiveApp{}
	var toFetch []string

	s.remoteAppsMu.Lock()
	for fp := range fpsSet {
		if !onlineByFP[fp] {
			continue
		}
		if entry, ok := s.remoteAppsCache[fp]; ok && now.Sub(entry.fetchedAt) < defaultRemoteAppsCacheTTL {
			liveByFP[fp] = slices.Clone(entry.apps)
			continue
		}
		toFetch = append(toFetch, fp)
	}
	s.remoteAppsMu.Unlock()

	if len(toFetch) > 0 && s.deviceClient != nil {
		fetchCtx, cancel := context.WithTimeout(ctx, defaultRemoteAppsFetchTimeout)
		defer cancel()

		var resMu sync.Mutex
		var wg sync.WaitGroup
		for _, fp := range toFetch {
			wg.Add(1)
			go func(targetFP string) {
				defer wg.Done()
				apps, err := s.deviceClient.AppList(fetchCtx, targetFP)
				if err != nil {
					return
				}
				fetchedAt := s.now()
				resMu.Lock()
				liveByFP[targetFP] = apps
				resMu.Unlock()

				s.remoteAppsMu.Lock()
				if len(s.remoteAppsCache) >= maxCachedRemoteDevices {
					clear(s.remoteAppsCache)
				}
				s.remoteAppsCache[targetFP] = cachedRemoteApps{
					apps:      slices.Clone(apps),
					fetchedAt: fetchedAt,
				}
				s.remoteAppsMu.Unlock()
			}(fp)
		}
		wg.Wait()
	}

	fps := make([]string, 0, len(fpsSet))
	for fp := range fpsSet {
		fps = append(fps, fp)
	}
	sort.Strings(fps)

	out := make([]remoteDeviceAppsEntry, 0, len(fps))
	for _, fp := range fps {
		apps, hasLive := liveByFP[fp]
		if !hasLive {
			factApps := factsByFP[fp]
			apps = make([]pluginrpc.LiveApp, len(factApps))
			for i, fa := range factApps {
				apps[i] = pluginrpc.LiveApp{DeviceApp: fa}
			}
		}
		devName := nameByFP[fp]
		if devName == "" {
			devName = factsNameByFP[fp]
		}
		if devName == "" {
			devName = fp
		}
		out = append(out, remoteDeviceAppsEntry{
			fp:              fp,
			name:            devName,
			online:          onlineByFP[fp],
			unauthenticated: s.isUnauthenticatedAgentred(ctx, fp),
			apps:            apps,
		})
	}
	return out
}

// isUnauthenticatedAgentred 判断指定远端设备是否为未登录账号的 agentred：
// 账号设备清单中存在的设备已登录；否则在设备事实中为非账号 agentred，或为仅局域网手动配对
// （RevokesOnRemove=true）的 agentred，均视为未登录，不允许开启应用使用 agent。
func (s *Service) isUnauthenticatedAgentred(ctx context.Context, fp string) bool {
	fp = strings.TrimSpace(fp)
	if fp == "" || s.isLocalDevice(fp) {
		return false
	}
	for _, ad := range s.listAccountDevicesCached(ctx) {
		if string(ad.Fingerprint) == fp {
			return false
		}
	}
	if s.deviceFacts != nil {
		if views, err := s.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v == nil || string(v.Fingerprint) != fp {
					continue
				}
				if v.InAccount || v.Kind == string(dispatch.KindDesktop) {
					return false
				}
				if v.Kind == string(dispatch.KindAgentred) {
					return true
				}
			}
		}
	}
	if s.remoteDevices != nil {
		if devs, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d == nil || d.LeftAccount || string(d.DaemonFingerprint) != fp {
					continue
				}
				return d.RevokesOnRemove
			}
		}
	}
	return false
}

func (s *Service) localFingerprint() string {
	if s.remoteDevices == nil {
		return ""
	}
	fp, err := s.remoteDevices.DeviceFingerprint()
	if err != nil {
		return ""
	}
	return string(fp)
}

func (s *Service) localDeviceName() string {
	if s.hostname != nil {
		if h, err := s.hostname(); err == nil && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h)
		}
	}
	return s.localFingerprint()
}

func (s *Service) devicePresenceMap(ctx context.Context) (online map[string]bool, names map[string]string) {
	online = map[string]bool{}
	names = map[string]string{}
	if selfFP := s.localFingerprint(); selfFP != "" {
		online[selfFP] = true
		names[selfFP] = s.localDeviceName()
	}
	if s.remoteDevices != nil {
		if devs, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d == nil || d.LeftAccount || d.DaemonFingerprint == "" {
					continue
				}
				fp := string(d.DaemonFingerprint)
				online[fp] = online[fp] || d.Online
				if d.Name != "" {
					names[fp] = d.Name
				}
			}
		}
	}
	for _, ad := range s.listAccountDevicesCached(ctx) {
		fp := string(ad.Fingerprint)
		if fp == "" {
			continue
		}
		online[fp] = online[fp] || ad.Online || ad.IsThisDevice
		if ad.Name != "" && names[fp] == "" {
			names[fp] = ad.Name
		}
	}
	return online, names
}

func (s *Service) isDeviceOnline(ctx context.Context, fp string) bool {
	if s.isLocalDevice(fp) {
		return true
	}
	online, _ := s.devicePresenceMap(ctx)
	return online[fp]
}

func (s *Service) deviceDisplayName(ctx context.Context, fp string) string {
	if s.isLocalDevice(fp) {
		return s.localDeviceName()
	}
	_, names := s.devicePresenceMap(ctx)
	if n := names[fp]; n != "" {
		return n
	}
	return fp
}

func (s *Service) listAccountDevicesCached(ctx context.Context) []AccountDeviceSummary {
	if s.accountDevices == nil {
		return nil
	}
	now := s.now()
	s.acctDevMu.Lock()
	if s.acctDevHasCache && now.Sub(s.acctDevFetchedAt) < s.accountDevicesCacheTTL {
		out := slices.Clone(s.acctDevCached)
		s.acctDevMu.Unlock()
		return out
	}
	if s.acctDevHasCache {
		// 命中过期缓存时先交回旧缓存，后台刷新，绝不卡住列表渲染。
		out := slices.Clone(s.acctDevCached)
		if !s.acctDevRefreshing {
			s.acctDevRefreshing = true
			s.acctDevMu.Unlock()
			s.launchBG(func(bgCtx context.Context) {
				s.refreshAccountDevices(bgCtx)
			})
			return out
		}
		s.acctDevMu.Unlock()
		return out
	}
	// 冷缓存时多个并发调用共享同一次在途请求，避免服务器不可达时并发排队等待。
	if ch := s.acctDevInFlight; ch != nil {
		s.acctDevMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil
		}
		s.acctDevMu.Lock()
		out := slices.Clone(s.acctDevCached)
		s.acctDevMu.Unlock()
		return out
	}
	ch := make(chan struct{})
	s.acctDevInFlight = ch
	s.acctDevMu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, s.accountDevicesTimeout)
	defer cancel()
	devs, err := s.accountDevices.ListDevices(fetchCtx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			logger.Ctx(ctx).Debug("app_svc.listAccountDevicesCached: fetch failed", zap.Error(err))
		}
		// 失败也在缓存期内记住空结果，避免离线或服务器不可达时每次调用重复等待超时。
		devs = nil
	}
	s.acctDevMu.Lock()
	s.acctDevCached = slices.Clone(devs)
	s.acctDevHasCache = true
	s.acctDevFetchedAt = s.now()
	s.acctDevInFlight = nil
	close(ch)
	s.acctDevMu.Unlock()
	return devs
}

func (s *Service) refreshAccountDevices(ctx context.Context) {
	defer func() {
		s.acctDevMu.Lock()
		s.acctDevRefreshing = false
		s.acctDevMu.Unlock()
	}()
	fetchCtx, cancel := context.WithTimeout(ctx, s.accountDevicesTimeout)
	defer cancel()
	devs, err := s.accountDevices.ListDevices(fetchCtx)
	s.acctDevMu.Lock()
	if err == nil {
		s.acctDevCached = slices.Clone(devs)
	}
	s.acctDevHasCache = true
	s.acctDevFetchedAt = s.now()
	s.acctDevMu.Unlock()
}
