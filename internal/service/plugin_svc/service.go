package plugin_svc

import (
	"container/list"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultWaitSettledTimeout  = 5 * time.Second
	defaultUpdateCheckInterval = 24 * time.Hour
	defaultOAuthTimeout        = 10 * time.Minute
	defaultFetchConcurrency    = 4
	maxFetchRetryBackoff       = 5 * time.Minute
	maxLivePages               = 512
	maxNotifiedConvsPerPlugin  = 512
)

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

// Service 是桌面端插件应用服务的具体实现。
type Service struct {
	pluginsRepo    plugin_repo.PluginRepo
	sourcesRepo    plugin_repo.PluginSourceRepo
	bundled        []bundled.Plugin
	preinstalls    plugin_repo.PreinstallRepo
	agentsRepo     agent_repo.AgentRepo
	sessionsRepo   SessionRepoPort
	messagesRepo   MessageRepoPort
	tx             TxRunner
	secretStore    *KeychainSecretStore
	store          *pluginstore.Store
	host           *pluginhost.Host
	bindings       *extidentity.Bindings
	deviceClient   *pluginrpc.DeviceClient
	rpcHandlers    *pluginrpc.Handlers
	gate           *plugingate.Gate
	inbox          *pluginevents.Inbox
	publisher      *pluginevents.Publisher
	turnOrigins    *pluginevents.TurnTracker
	deviceFacts    DeviceFactsPort
	remoteDevices  RemoteDevicesPort
	accountDevices AccountDevicesPort
	accountPlugins AccountPluginsPort
	accountSync    AccountSyncPort
	syncNotify     SyncNotifier

	accountPreviews accountPreviews
	uiFiles         uiFileCache

	dataDir                 string
	officialSourceURL       string
	now                     func() time.Time
	hostname                func() (string, error)
	waitSettledTimeout      time.Duration
	updateCheckInterval     time.Duration
	initialUpdateCheckDelay time.Duration
	oauthTimeout            time.Duration
	accountDevicesCacheTTL  time.Duration
	accountDevicesTimeout   time.Duration
	fetchRetryBase          time.Duration
	pendingStillOpen        func(conversationID, requestID string) bool
	consoleURL              func(ctx context.Context) string
	sessionOrigin           func(ctx context.Context, conversationID string) *pluginevents.Origin
	agentBackendType        func(ctx context.Context, a *agent_entity.Agent) string
	extraStoreKeysInUse     func(ctx context.Context) (map[string]struct{}, error)
	onNotified              func(pluginSyncID, conversationID string)

	noticedMu       sync.Mutex
	noticedSessions map[int64]map[string]struct{}

	// joinMu 让并入账号的动作一次只有一个，安装期间一直持有；先于同步引擎的锁与 rowMu。
	joinMu    sync.Mutex
	joins     joinAttempts
	rowMu     sync.Mutex
	applyMu   sync.Mutex
	accountMu sync.Mutex
	lastAcct  string

	started          atomic.Bool
	initialApplyDone chan struct{}
	initialApplyOnce sync.Once

	fetchSem    chan struct{}
	fetchMu     sync.Mutex
	fetches     map[string]*pluginFetchState
	fetchedDirs map[string]cachedFetchedDir
	chosenUI    map[string]bool // 正在从账号 server 取界面文件的插件，见 fetchChosenUI
	// runningDefs 是上次下发给宿主的、带文件目录的定义；新版还在下载时用它让旧版继续跑。由 applyMu 保护。
	runningDefs map[string]pluginhost.Definition

	chatMu sync.RWMutex
	chat   ChatPort

	emitMu         sync.RWMutex
	emitChanged    func()
	onFactsChanged func()

	bgMu      sync.Mutex
	bgClosed  bool
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	startOnce sync.Once
	closeOnce sync.Once

	acctDevMu         sync.Mutex
	acctDevCached     []AccountDeviceSummary
	acctDevHasCache   bool
	acctDevFetchedAt  time.Time
	acctDevRefreshing bool

	stateMu          sync.Mutex
	lastStates       map[string]pluginhost.State
	pendingToolPrune map[string]string // syncID -> target version awaiting tool_modes cleanup

	updatesMu sync.RWMutex
	updates   map[string]*cachedUpdate

	catalogMu         sync.RWMutex
	catalogCache      *MarketCatalogResult
	sourceStatuses    map[string]sourceStatusInfo
	catalogRefreshing map[string]bool
	// catalogFacts 是市场条目真正的清单（按来源与标识），只在条目自己写的不够时记下。
	catalogFacts map[string]catalogFact

	notifiedMu    sync.RWMutex
	notifiedConvs map[string]map[string]struct{}
	notifiedOrder map[string][]string

	livePagesMu    sync.RWMutex
	livePages      map[pageCallKey]livePageMeta // (conversationID, callID) -> 插件归属与产出版本
	livePagesOrder *list.List
	livePagesElems map[pageCallKey]*list.Element

	calls callStreams

	oauthMu      sync.Mutex
	oauthServers map[string]*http.Server
}

type pluginFetchStatus string

const (
	fetchStatusPending pluginFetchStatus = "pending"
	fetchStatusFailed  pluginFetchStatus = "failed"
)

type pluginFetchState struct {
	sourceKey  string
	status     pluginFetchStatus
	reason     string
	reasonCode string
	missingCmd string
	// oldVersionRunning：新版文件还没到手，宿主仍跑着上一版；此时状态以宿主为准，不报「启动中 / 失败」。
	oldVersionRunning bool
	// standIn：顶着的是附带的版本。取不到选定的版本此时是正常状态，不当成更新失败告知。
	standIn   bool
	attempts  int
	nextRetry time.Time
	doneCh    chan struct{}
}

type cachedFetchedDir struct {
	sourceKey string
	dir       string
	plugin    *pluginspec.Plugin
}

type pageCallKey struct {
	conversationID string
	callID         string
}

type sourceStatusInfo struct {
	fetchedAt int64
	stale     bool
	errText   string
	errCode   string
}

type cachedUpdate struct {
	version      string
	commit       string
	archive      string
	sha256       string
	confirmToken string
	changes      []PluginUpdateDiffChange
}

// New 构造桌面端插件服务并完成内部宿主、闸门、事件管线与入站 RPC 装配。
func New(deps Deps) *Service {
	dataDir := strings.TrimSpace(deps.DataDir)
	pluginsDir := ""
	if dataDir != "" {
		pluginsDir = filepath.Join(dataDir, "plugins")
	}

	kc := deps.Keychain
	if kc == nil {
		kc = keychain.Default()
	}
	secretStore := NewKeychainSecretStore(kc, pluginsDir)

	store := deps.Store
	if store == nil {
		storeRoot := filepath.Join(pluginsDir, "store")
		store = pluginstore.New(storeRoot)
	}

	bindings := deps.Bindings
	if bindings == nil {
		bindings = extidentity.NewBindings(nil)
	}

	officialURL := strings.TrimSpace(deps.OfficialSourceURL)
	if officialURL == "" {
		officialURL = DefaultOfficialSourceURL
	}

	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hostnameFn := deps.Hostname
	if hostnameFn == nil {
		hostnameFn = os.Hostname
	}

	waitTimeout := deps.WaitSettledTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultWaitSettledTimeout
	}
	updateInterval := deps.UpdateCheckInterval
	if updateInterval <= 0 {
		updateInterval = defaultUpdateCheckInterval
	}
	initialUpdateDelay := deps.InitialUpdateCheckDelay
	if initialUpdateDelay <= 0 {
		initialUpdateDelay = 15 * time.Second
	}
	oauthTimeout := deps.OAuthTimeout
	if oauthTimeout <= 0 {
		oauthTimeout = defaultOAuthTimeout
	}
	acctDevTTL := deps.AccountDevicesCacheTTL
	if acctDevTTL <= 0 {
		acctDevTTL = 10 * time.Second
	}
	acctDevTimeout := deps.AccountDevicesTimeout
	if acctDevTimeout <= 0 {
		acctDevTimeout = 1500 * time.Millisecond
	}
	fetchRetryBase := deps.FetchRetryBase
	if fetchRetryBase <= 0 {
		fetchRetryBase = 5 * time.Second
	}

	syncNotify := deps.SyncNotify
	if syncNotify == nil {
		syncNotify = realSyncNotifier{}
	}
	txRunner := deps.Tx
	if txRunner == nil {
		txRunner = dbTxRunner{}
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())

	s := &Service{
		pluginsRepo:             deps.Plugins,
		sourcesRepo:             deps.Sources,
		bundled:                 deps.Bundled,
		preinstalls:             deps.Preinstalls,
		agentsRepo:              deps.Agents,
		sessionsRepo:            deps.Sessions,
		messagesRepo:            deps.Messages,
		tx:                      txRunner,
		secretStore:             secretStore,
		store:                   store,
		bindings:                bindings,
		deviceFacts:             deps.DeviceFacts,
		remoteDevices:           deps.RemoteDevices,
		accountDevices:          deps.AccountDevices,
		accountPlugins:          deps.AccountPlugins,
		accountSync:             deps.AccountSync,
		chat:                    deps.Chat,
		syncNotify:              syncNotify,
		dataDir:                 dataDir,
		officialSourceURL:       officialURL,
		emitChanged:             deps.EmitChanged,
		onFactsChanged:          deps.OnFactsChanged,
		now:                     nowFn,
		hostname:                hostnameFn,
		waitSettledTimeout:      waitTimeout,
		updateCheckInterval:     updateInterval,
		initialUpdateCheckDelay: initialUpdateDelay,
		oauthTimeout:            oauthTimeout,
		accountDevicesCacheTTL:  acctDevTTL,
		accountDevicesTimeout:   acctDevTimeout,
		fetchRetryBase:          fetchRetryBase,
		pendingStillOpen:        deps.PendingStillOpen,
		consoleURL:              deps.ConsoleURL,
		sessionOrigin:           deps.SessionOrigin,
		agentBackendType:        deps.AgentBackendType,
		extraStoreKeysInUse:     deps.ExtraStoreKeysInUse,
		onNotified:              deps.OnNotified,
		noticedSessions:         make(map[int64]map[string]struct{}),
		bgCtx:                   bgCtx,
		bgCancel:                bgCancel,
		initialApplyDone:        make(chan struct{}),
		fetchSem:                make(chan struct{}, defaultFetchConcurrency),
		fetches:                 make(map[string]*pluginFetchState),
		fetchedDirs:             make(map[string]cachedFetchedDir),
		chosenUI:                make(map[string]bool),
		runningDefs:             make(map[string]pluginhost.Definition),
		lastStates:              make(map[string]pluginhost.State),
		pendingToolPrune:        make(map[string]string),
		updates:                 make(map[string]*cachedUpdate),
		sourceStatuses:          make(map[string]sourceStatusInfo),
		catalogRefreshing:       make(map[string]bool),
		catalogFacts:            make(map[string]catalogFact),
		notifiedConvs:           make(map[string]map[string]struct{}),
		notifiedOrder:           make(map[string][]string),
		turnOrigins:             pluginevents.NewTurnTracker(pluginevents.TurnTrackerOptions{}),
		livePages:               make(map[pageCallKey]livePageMeta),
		livePagesOrder:          list.New(),
		livePagesElems:          make(map[pageCallKey]*list.Element),
		oauthServers:            make(map[string]*http.Server),
	}
	s.lastAcct = s.loadLastAccountID()
	if pluginsDir != "" {
		s.uiFiles.dir = filepath.Join(pluginsDir, "ui-files")
	}

	dialer := deps.Dialer
	if dialer == nil {
		dialer = &desktopDeviceDialer{svc: s}
	}
	s.deviceClient = pluginrpc.NewDeviceClient(dialer)

	if deps.Host != nil {
		s.host = deps.Host
		s.host.OnChange(s.handleHostChange)
	} else {
		s.host = pluginhost.New(pluginhost.Options{
			Secrets:  secretStore,
			Identity: deps.Identity,
			OnChange: s.handleHostChange,
		})
	}

	s.initEventPipeline()
	s.initGate()
	s.initInboundHandlers()

	return s
}

func (s *Service) localFingerprint() string {
	if s.remoteDevices == nil {
		return ""
	}
	fp, err := s.remoteDevices.DeviceFingerprint()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(fp))
}

func (s *Service) localDeviceName() string {
	if s.hostname == nil {
		return ""
	}
	name, err := s.hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}

func (s *Service) isLocalDevice(fp string) bool {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return true
	}
	local := s.localFingerprint()
	return local != "" && fp == local
}

// SetEmitter 注册前端变更事件发射器（通常在 App.Startup 绑定为 Wails EventsEmit "plugins:changed"）。
func (s *Service) SetEmitter(emit func()) {
	s.emitMu.Lock()
	s.emitChanged = emit
	s.emitMu.Unlock()
}

func (s *Service) emitPluginsChanged() {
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

// RegisterChatPort 延迟绑定 chat_svc 审批与转录块端口（在 App.registerChatService 中调用）。
func (s *Service) RegisterChatPort(chat ChatPort) {
	s.chatMu.Lock()
	s.chat = chat
	s.chatMu.Unlock()
}

func (s *Service) chatPort() ChatPort {
	s.chatMu.RLock()
	defer s.chatMu.RUnlock()
	return s.chat
}

// SetGatewayBaseURL 把本机 httpgateway 监听地址交给插件会话闸门。
func (s *Service) SetGatewayBaseURL(baseURL string) {
	if s.gate != nil {
		s.gate.SetGatewayBaseURL(baseURL)
	}
}

// MCPHandler 返回挂载在 /mcp/plugin/ 的 HTTP 处理器。
func (s *Service) MCPHandler() http.Handler {
	if s.gate == nil {
		return http.NotFoundHandler()
	}
	return s.gate.Handler()
}

// Gate 返回内部 plugingate.Gate 实例。
func (s *Service) Gate() *plugingate.Gate { return s.gate }

func (s *Service) markInitialApplyDone() {
	s.initialApplyOnce.Do(func() {
		close(s.initialApplyDone)
	})
}

func (s *Service) storeRoot() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "plugins", "store")
}

// Start 启动后台插件收敛与每日更新检查；绝不阻塞桌面端启动流程。
func (s *Service) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		s.started.Store(true)
		if !s.spawnBG(func() {
			defer s.markInitialApplyDone()
			runCtx := s.bgCtx
			if ctx != nil && ctx.Err() != nil {
				return
			}
			if err := s.preinstallBundled(runCtx); err != nil {
				logger.Ctx(runCtx).Warn("plugin_svc.Start: preinstall bundled plugins failed, retrying on next start", zap.Error(err))
			}
			if err := s.ApplyFromRepo(runCtx); err != nil {
				logger.Ctx(runCtx).Warn("plugin_svc.Start: initial apply failed", zap.Error(err))
			}
		}) {
			s.markInitialApplyDone()
		}

		s.spawnBG(func() {
			// 预装会决定第一次检查更新的时间。
			select {
			case <-s.bgCtx.Done():
				return
			case <-s.initialApplyDone:
			}
			lastCheck := s.readLastUpdateCheck()
			firstWait := s.initialUpdateCheckDelay
			if !lastCheck.IsZero() {
				elapsed := s.now().Sub(lastCheck)
				if elapsed < s.updateCheckInterval {
					firstWait = s.updateCheckInterval - elapsed
				}
			}
			timer := time.NewTimer(firstWait)
			select {
			case <-s.bgCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				s.CheckUpdates(s.bgCtx)
			}

			ticker := time.NewTicker(s.updateCheckInterval)
			defer ticker.Stop()
			for {
				select {
				case <-s.bgCtx.Done():
					return
				case <-ticker.C:
					s.CheckUpdates(s.bgCtx)
				}
			}
		})
	})
}

// beginBG 登记一件后台的事，做完要 bgWG.Done；服务已经关闭时返回 false。
func (s *Service) beginBG() bool {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgClosed {
		return false
	}
	s.bgWG.Add(1)
	return true
}

func (s *Service) spawnBG(fn func()) bool {
	if !s.beginBG() {
		return false
	}
	go func() {
		defer s.bgWG.Done()
		fn()
	}()
	return true
}

func (s *Service) invalidateAccountDevicesCache() {
	s.acctDevMu.Lock()
	s.acctDevCached = nil
	s.acctDevHasCache = false
	s.acctDevFetchedAt = time.Time{}
	s.acctDevMu.Unlock()
}

// getAccountDevices 读取账号服务端设备在线态，带短时缓存（默认 10s）：
// 缓存新鲜直接返回；过期时立即返回旧值并后台刷新；冷缓存时受短超时约束，不拖慢回合路径。
func (s *Service) getAccountDevices(ctx context.Context) []AccountDeviceSummary {
	if s.accountDevices == nil {
		return nil
	}
	now := s.now()

	s.acctDevMu.Lock()
	if s.acctDevHasCache {
		cached := slices.Clone(s.acctDevCached)
		fresh := now.Sub(s.acctDevFetchedAt) < s.accountDevicesCacheTTL
		if !fresh && !s.acctDevRefreshing {
			s.acctDevRefreshing = true
			s.acctDevMu.Unlock()
			s.spawnBG(func() {
				reqCtx, cancel := context.WithTimeout(s.bgCtx, s.accountDevicesTimeout)
				defer cancel()
				devs, err := s.accountDevices.ListDevices(reqCtx)
				s.acctDevMu.Lock()
				if err == nil {
					s.acctDevCached = slices.Clone(devs)
					s.acctDevHasCache = true
					s.acctDevFetchedAt = s.now()
				}
				s.acctDevRefreshing = false
				s.acctDevMu.Unlock()
			})
			return cached
		}
		s.acctDevMu.Unlock()
		return cached
	}
	s.acctDevMu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, s.accountDevicesTimeout)
	defer cancel()
	devs, err := s.accountDevices.ListDevices(reqCtx)
	if err != nil {
		// 失败也记一次：服务器够不着时，后续调用在缓存期内直接返回，不逐个等到超时。
		devs = nil
	}
	s.acctDevMu.Lock()
	s.acctDevCached = slices.Clone(devs)
	s.acctDevHasCache = true
	s.acctDevFetchedAt = s.now()
	s.acctDevMu.Unlock()
	return slices.Clone(devs)
}

// Close 优雅停止全部插件进程、事件发布器、每日巡检与活跃 OAuth 回环监听，不留孤儿进程。
func (s *Service) Close(ctx context.Context) error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.bgMu.Lock()
		s.bgClosed = true
		s.bgMu.Unlock()
		s.endCallStreams()
		s.bgCancel()
		s.closeAllOAuthServers(ctx)
		if s.publisher != nil {
			s.publisher.Close()
		}
		if s.host != nil {
			if ctx == nil {
				ctx = context.Background()
			}
			closeErr = s.host.Close(ctx)
		}
		s.bgWG.Wait()
	})
	return closeErr
}

// OnSyncApplied 在同步下行落地 plugin / plugin_source / agent 变更时触发重新收敛与上下文推送。
func (s *Service) OnSyncApplied(ctx context.Context, kinds []string) {
	hasPlugin := slices.Contains(kinds, syncwire.KindPlugin)
	hasSource := slices.Contains(kinds, syncwire.KindPluginSource)
	hasAgent := slices.Contains(kinds, syncwire.KindAgent)
	if !hasPlugin && !hasSource && !hasAgent {
		return
	}
	if hasPlugin {
		if err := s.ApplyFromRepo(ctx); err != nil {
			logger.Ctx(ctx).Warn("plugin_svc.OnSyncApplied: apply from repo failed", zap.Error(err))
		}
	}
	if hasPlugin || hasAgent {
		s.pushContextForAllReady(ctx)
	}
	s.emitPluginsChanged()
}

// OnAccountLogin 在账号登录完成（确定账号 ID）后、触发同步前执行：
// 若切换到了与上次不同的账号，立即清理旧账号所有同步插件的本机密钥（保留 local_only），
// 同账号重新登录（例如凭据过期后重登）则保留全部密钥。
func (s *Service) OnAccountLogin(ctx context.Context, accountID string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return
	}
	s.accountMu.Lock()
	prev := s.lastAcct
	if prev == "" {
		prev = s.loadLastAccountID()
	}
	switched := prev != "" && prev != accountID
	s.lastAcct = accountID
	s.saveLastAccountID(accountID)
	s.accountMu.Unlock()

	s.invalidateAccountDevicesCache()
	if switched {
		s.wipeSyncedSecrets(ctx)
		_ = s.ApplyFromRepo(ctx)
		s.emitPluginsChanged()
	}
}

// OnAccountLogout 在用户显式退出登录时清除所有同步插件的本机密钥与 OAuth 令牌，
// 保留 local_only（仅此设备）与还没进过账号的界面插件的密钥，并重新收敛宿主状态。
func (s *Service) OnAccountLogout(ctx context.Context) {
	s.accountMu.Lock()
	s.lastAcct = ""
	s.clearLastAccountID()
	s.accountMu.Unlock()
	s.invalidateAccountDevicesCache()
	if s.turnOrigins != nil {
		s.turnOrigins.Clear()
	}

	s.wipeSyncedSecrets(ctx)
	_ = s.ApplyFromRepo(ctx)
	s.emitPluginsChanged()
}

func (s *Service) wipeSyncedSecrets(ctx context.Context) {
	if s.pluginsRepo != nil {
		rows, err := s.pluginsRepo.List(ctx)
		if err != nil {
			logger.Ctx(ctx).Warn("plugin_svc.wipeSyncedSecrets: list plugins failed", zap.Error(err))
		} else {
			for _, row := range rows {
				if row == nil || row.LocalOnly || row.OnlyOnDevice() {
					continue
				}
				manifest, _ := row.GetManifest()
				declared := declaredSecretKeyList(manifest)
				_ = s.secretStore.DeleteAll(row.SyncID, declared...)
				// 合并到一半的，旧标识名下那份同样是这个插件的。
				if state, _ := row.GetDeviceState(); state.CarryFrom != "" {
					_ = s.secretStore.DeleteAll(state.CarryFrom, declared...)
				}
			}
		}
	}
}

func (s *Service) lastAccountFilePath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "plugins", "last_account.txt")
}

func (s *Service) loadLastAccountID() string {
	p := s.lastAccountFilePath()
	if p == "" {
		return ""
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304：路径由本服务的数据目录拼成
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (s *Service) saveLastAccountID(accountID string) {
	p := s.lastAccountFilePath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(accountID), 0o600)
}

func (s *Service) clearLastAccountID() {
	p := s.lastAccountFilePath()
	if p == "" {
		return
	}
	_ = os.Remove(p)
}

// ApplyFromRepo 串行读取数据库中全部插件定义：已在本地 store 的插件立即下发到 pluginhost.Host，
// 缺失文件的 git/index 插件转入有界并发后台拉取，绝不阻塞 UI 或同步循环；成功后清扫残留目录。
func (s *Service) ApplyFromRepo(ctx context.Context) error {
	if s.pluginsRepo == nil || s.host == nil {
		s.markInitialApplyDone()
		return nil
	}

	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return err
	}

	activeSyncIDs := make(map[string]struct{}, len(rows))
	activeKeys := make(map[string]struct{}, len(rows))
	defs := make([]pluginhost.Definition, 0, len(rows))
	fetchNeeded := make(map[string]struct{})
	running := make(map[string]pluginhost.Definition, len(rows))

	for _, row := range rows {
		if row == nil {
			continue
		}
		activeSyncIDs[row.SyncID] = struct{}{}
		if row.Key != "" {
			activeKeys[row.Key] = struct{}{}
		}
		manifest, _ := row.GetManifest()
		if state, _ := row.GetDeviceState(); state.CarryFrom != "" && !s.carryLocalData(ctx, row) {
			// 没搬完就不启动：它会以为自己还没有配置，也会在新标识下另写一份数据。
			activeSyncIDs[state.CarryFrom] = struct{}{}
			continue
		}
		s.secretStore.ProbeDeclaredKeys(row.SyncID, declaredSecretKeyList(manifest))

		// 若插件固定在另一台设备上运行，本机不必拉起它的连接或子进程。
		placement, _ := row.GetPlacement()
		if placement.Mode == syncwire.PluginPlacementDevice &&
			strings.TrimSpace(placement.DeviceFingerprint) != "" &&
			!s.isLocalDevice(placement.DeviceFingerprint) {
			s.clearFetchState(row.SyncID)
			continue
		}

		def, needsFetch, storeSrc := s.buildHostDefinitionLocal(row, manifest)
		if needsFetch {
			src, _ := row.GetSource()
			old, hasOld := s.runningDefs[row.SyncID]
			spare, hasSpare := s.bundledFiles(row.Key, src, false)
			if !hasOld && hasSpare {
				old, hasOld = def.WithVersion(spare.Dir, spare.Plugin), true
			}
			if hasOld {
				old.Config = def.Config
				defs = append(defs, old)
				running[row.SyncID] = old
			}
			if hasSpare && !storeSrc.Published() {
				s.clearFetchState(row.SyncID)
				continue
			}
			fetchNeeded[row.SyncID] = struct{}{}
			s.scheduleBackgroundFetch(row.SyncID, row.Key, pluginSourceKey(src), storeSrc, hasOld, hasSpare && old.Dir == spare.Dir)
			continue
		}
		s.clearFetchState(row.SyncID)
		defs = append(defs, def)
		if def.Enabled && def.Dir != "" && def.Plugin != nil {
			running[row.SyncID] = def
		}
	}
	s.runningDefs = running

	s.host.Apply(defs)
	s.gate.EndRevokedCalls(ctx)
	s.pruneFetchStates(activeSyncIDs, fetchNeeded)
	s.sweepLeftovers(ctx, activeSyncIDs, activeKeys)
	s.uiFiles.sweep(rows, s.now())
	for _, row := range rows {
		if row != nil {
			s.fetchChosenUI(row)
		}
	}
	s.markInitialApplyDone()
	return nil
}

func (s *Service) sweepLeftovers(ctx context.Context, activeSyncIDs, activeKeys map[string]struct{}) {
	// 1. 清理已同步删除的插件在本机残留的密钥。
	for _, trackedID := range s.secretStore.TrackedSyncIDs() {
		if _, alive := activeSyncIDs[trackedID]; alive {
			continue
		}
		_ = s.secretStore.DeleteAll(trackedID)
	}

	// 2. 清扫 plugins/data/<syncID> 下无任何行引用的孤儿数据目录（含无密钥插件）。
	if s.dataDir != "" {
		dataRoot := filepath.Join(s.dataDir, "plugins", "data")
		if entries, err := os.ReadDir(dataRoot); err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
					continue
				}
				if _, alive := activeSyncIDs[name]; alive {
					continue
				}
				_ = os.RemoveAll(filepath.Join(dataRoot, name))
			}
		}
	}

	// 3. 清扫 plugins/store/<key> 下无任何插件或应用引用的孤儿文件目录；绝不触碰 _catalogs 或 .tmp-*。
	if storeRoot := s.storeRoot(); storeRoot != "" && s.store != nil {
		var extraKeys map[string]struct{}
		if s.extraStoreKeysInUse != nil {
			var err error
			extraKeys, err = s.extraStoreKeysInUse(ctx)
			if err != nil {
				logger.Ctx(ctx).Warn("plugin_svc.sweepLeftovers: extraStoreKeysInUse failed, skipping store sweep", zap.Error(err))
				goto pruneNotified
			}
		}
		if entries, err := os.ReadDir(storeRoot); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				name := entry.Name()
				if pluginspec.ValidateKey(name) != nil {
					continue
				}
				if _, alive := activeKeys[name]; alive {
					continue
				}
				if _, inUse := extraKeys[name]; inUse {
					continue
				}
				_ = s.store.Remove(name)
			}
		}
	}

pruneNotified:
	// 4. 顺带清理已卸载插件的 notifiedConvs 内存项。
	s.notifiedMu.Lock()
	for syncID := range s.notifiedConvs {
		if _, alive := activeSyncIDs[syncID]; !alive {
			delete(s.notifiedConvs, syncID)
			delete(s.notifiedOrder, syncID)
		}
	}
	s.notifiedMu.Unlock()
}

func (s *Service) buildHostDefinitionLocal(row *plugin_entity.Plugin, manifest syncwire.PluginManifest) (pluginhost.Definition, bool, pluginstore.Source) {
	cfg, _ := row.GetConfig()
	src, _ := row.GetSource()
	dataDir := ""
	if s.dataDir != "" {
		dataDir = filepath.Join(s.dataDir, "plugins", "data", row.SyncID)
	}

	resident := len(manifest.Events) > 0 || len(manifest.Callbacks) > 0
	def := pluginhost.Definition{
		SyncID:   row.SyncID,
		Key:      row.Key,
		Name:     row.Name,
		Version:  row.Version,
		Enabled:  row.Enabled,
		DataDir:  dataDir,
		Manifest: &manifest,
		Config:   cfg,
		Resident: resident,
	}

	switch src.Type {
	case plugin_entity.SourceDirectory:
		dir := row.LocalDir
		if dir == "" {
			dir = src.Path
		}
		def.Dir = dir
		if p, _, err := pluginspec.ParsePlugin(dir); err == nil {
			def.Plugin = p
		}
	case syncwire.PluginSourceGit, syncwire.PluginSourceIndex:
		if !row.Enabled {
			return def, false, pluginstore.Source{}
		}
		if dir, p, ok := s.lookupCachedPluginFiles(row, src); ok {
			def.Dir = dir
			def.Plugin = p
			return def, false, pluginstore.Source{}
		}
		storeSrc := pluginstore.Source{
			ID:      row.Key,
			Kind:    pluginstore.KindPlugin,
			Type:    src.Type,
			URL:     src.URL,
			Ref:     src.Ref,
			Commit:  src.Commit,
			Version: row.Version,
			Path:    src.Path,
			Archive: src.Archive,
			SHA256:  src.SHA256,
		}
		return def, true, storeSrc
	}

	return def, false, pluginstore.Source{}
}

func pluginSourceKey(src plugin_entity.Source) string {
	return strings.Join([]string{src.Type, src.URL, src.Ref, src.Commit, src.Path, src.Archive, src.SHA256}, "|")
}

func (s *Service) lookupCachedPluginFiles(row *plugin_entity.Plugin, src plugin_entity.Source) (string, *pluginspec.Plugin, bool) {
	if fetched, ok := s.bundledFiles(row.Key, src, true); ok {
		return fetched.Dir, fetched.Plugin, true
	}
	srcKey := pluginSourceKey(src)
	s.fetchMu.Lock()
	if cached, ok := s.fetchedDirs[row.SyncID]; ok && cached.sourceKey == srcKey && cached.dir != "" && cached.plugin != nil {
		if info, err := os.Stat(cached.dir); err == nil && info.IsDir() {
			s.fetchMu.Unlock()
			return cached.dir, cached.plugin, true
		}
		delete(s.fetchedDirs, row.SyncID)
	}
	s.fetchMu.Unlock()

	root := s.storeRoot()
	if root == "" || row.Key == "" {
		return "", nil, false
	}

	revisions := pluginstore.Source{Type: src.Type, Commit: src.Commit, SHA256: src.SHA256}.LocalRevisions()
	for _, rev := range revisions {
		dest := filepath.Join(root, row.Key, rev)
		if info, err := os.Stat(dest); err != nil || !info.IsDir() {
			continue
		}
		if p, _, err := pluginspec.ParsePlugin(dest); err == nil && p != nil {
			s.fetchMu.Lock()
			s.fetchedDirs[row.SyncID] = cachedFetchedDir{sourceKey: srcKey, dir: dest, plugin: p}
			s.fetchMu.Unlock()
			return dest, p, true
		}
	}
	return "", nil, false
}

func (s *Service) scheduleBackgroundFetch(syncID, pluginKey, srcKey string, storeSrc pluginstore.Source, oldVersionRunning, standIn bool) {
	now := s.now()

	s.fetchMu.Lock()
	cur := s.fetches[syncID]
	if cur != nil && cur.sourceKey == srcKey {
		if cur.status == fetchStatusPending {
			s.fetchMu.Unlock()
			return
		}
		if cur.status == fetchStatusFailed && now.Before(cur.nextRetry) {
			s.fetchMu.Unlock()
			return
		}
	}
	attempts := 0
	if cur != nil && cur.sourceKey == srcKey {
		attempts = cur.attempts
	}
	doneCh := make(chan struct{})
	st := &pluginFetchState{
		sourceKey: srcKey,
		status:    fetchStatusPending,
		attempts:  attempts,
		doneCh:    doneCh,

		oldVersionRunning: oldVersionRunning,
		standIn:           standIn,
	}
	s.fetches[syncID] = st
	s.fetchMu.Unlock()

	if !s.spawnBG(func() {
		s.runBackgroundFetch(syncID, pluginKey, srcKey, storeSrc, st)
	}) {
		s.fetchMu.Lock()
		if s.fetches[syncID] == st {
			closeDoneOnce(st)
			delete(s.fetches, syncID)
		}
		s.fetchMu.Unlock()
	}
}

func (s *Service) runBackgroundFetch(syncID, pluginKey, srcKey string, storeSrc pluginstore.Source, st *pluginFetchState) {
	select {
	case s.fetchSem <- struct{}{}:
		defer func() { <-s.fetchSem }()
	case <-s.bgCtx.Done():
		s.fetchMu.Lock()
		closeDoneOnce(st)
		s.fetchMu.Unlock()
		return
	}

	fetched, err := s.store.Fetch(s.bgCtx, storeSrc)
	if err != nil {
		if s.bgCtx.Err() != nil {
			s.fetchMu.Lock()
			closeDoneOnce(st)
			s.fetchMu.Unlock()
			return
		}
		reason, reasonCode, missingCmd := classifyFetchError(err)
		logger.Ctx(s.bgCtx).Warn("plugin_svc.runBackgroundFetch: fetch plugin files failed",
			zap.String("pluginSyncId", syncID),
			zap.String("pluginKey", pluginKey),
			zap.String("reasonCode", reasonCode),
			zap.Error(err))

		delay := s.fetchBackoff(st.attempts + 1)
		s.fetchMu.Lock()
		if s.fetches[syncID] == st {
			st.status = fetchStatusFailed
			st.reason = reason
			st.reasonCode = reasonCode
			st.missingCmd = missingCmd
			st.attempts++
			st.nextRetry = s.now().Add(delay)
			closeDoneOnce(st)
		}
		s.fetchMu.Unlock()
		s.emitPluginsChanged()

		// 退避后自动重试一次 ApplyFromRepo。
		s.spawnBG(func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-s.bgCtx.Done():
				return
			case <-timer.C:
				_ = s.ApplyFromRepo(s.bgCtx)
			}
		})
		return
	}

	s.fetchMu.Lock()
	if fetched.Dir != "" && fetched.Plugin != nil {
		s.fetchedDirs[syncID] = cachedFetchedDir{
			sourceKey: srcKey,
			dir:       fetched.Dir,
			plugin:    fetched.Plugin,
		}
	}
	if s.fetches[syncID] == st {
		delete(s.fetches, syncID)
	}
	s.fetchMu.Unlock()

	_ = s.ApplyFromRepo(s.bgCtx)
	closeDoneOnce(st)
	s.emitPluginsChanged()
}

func (s *Service) retryLocalPlugin(ctx context.Context, syncID string) pluginhost.Status {
	if s.pluginsRepo != nil && s.store != nil {
		if row, err := s.pluginsRepo.FindBySyncID(ctx, syncID); err == nil && row != nil && row.Enabled {
			src, _ := row.GetSource()
			if src.Type == syncwire.PluginSourceGit || src.Type == syncwire.PluginSourceIndex {
				if _, _, ok := s.lookupCachedPluginFiles(row, src); !ok {
					storeSrc := pluginstore.Source{
						ID:      row.Key,
						Kind:    pluginstore.KindPlugin,
						Type:    src.Type,
						URL:     src.URL,
						Ref:     src.Ref,
						Commit:  src.Commit,
						Version: row.Version,
						Path:    src.Path,
						Archive: src.Archive,
						SHA256:  src.SHA256,
					}
					srcKey := pluginSourceKey(src)
					fetched, ferr := s.store.Fetch(ctx, storeSrc)
					if ferr != nil {
						reason, reasonCode, missingCmd := classifyFetchError(ferr)
						delay := s.fetchBackoff(1)
						s.fetchMu.Lock()
						if old := s.fetches[syncID]; old != nil {
							closeDoneOnce(old)
						}
						doneCh := make(chan struct{})
						close(doneCh)
						s.fetches[syncID] = &pluginFetchState{
							sourceKey:  srcKey,
							status:     fetchStatusFailed,
							reason:     reason,
							reasonCode: reasonCode,
							missingCmd: missingCmd,
							attempts:   1,
							nextRetry:  s.now().Add(delay),
							doneCh:     doneCh,
						}
						s.fetchMu.Unlock()
						s.emitPluginsChanged()
						stKind := pluginhost.StateFailed
						if reasonCode == ReasonPluginMissingRuntime {
							stKind = pluginhost.StateMissingRuntime
						}
						return pluginhost.Status{
							SyncID:     row.SyncID,
							Key:        row.Key,
							Version:    row.Version,
							State:      stKind,
							Reason:     reason,
							SecretsSet: filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
						}
					}
					s.fetchMu.Lock()
					if fetched.Dir != "" && fetched.Plugin != nil {
						s.fetchedDirs[syncID] = cachedFetchedDir{
							sourceKey: srcKey,
							dir:       fetched.Dir,
							plugin:    fetched.Plugin,
						}
					}
					if old := s.fetches[syncID]; old != nil {
						closeDoneOnce(old)
						delete(s.fetches, syncID)
					}
					s.fetchMu.Unlock()
					_ = s.ApplyFromRepo(ctx)
				}
			}
		}
	}
	if s.host == nil {
		return pluginhost.Status{SyncID: syncID, State: pluginhost.StateStopped}
	}
	return s.host.Retry(ctx, syncID)
}

func (s *Service) fetchBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := s.fetchRetryBase
	for i := 1; i < attempt && d < maxFetchRetryBackoff; i++ {
		d *= 2
	}
	if d > maxFetchRetryBackoff {
		return maxFetchRetryBackoff
	}
	return d
}

func classifyFetchError(err error) (reason, reasonCode, missingCmd string) {
	if err == nil {
		return "", "", ""
	}
	var missingRT pluginstore.ErrMissingRuntime
	var specErr *pluginspec.SpecError
	switch {
	case errors.As(err, &missingRT):
		return err.Error(), ReasonPluginMissingRuntime, missingRT.Name
	case errors.Is(err, pluginstore.ErrChecksumMismatch):
		return err.Error(), ReasonCatalogChecksumMismatch, ""
	case errors.Is(err, pluginstore.ErrInvalidSource):
		return err.Error(), ReasonCatalogInvalidSource, ""
	case errors.As(err, &specErr):
		return err.Error(), pluginrpc.ReasonAppInvalidManifest, ""
	default:
		return "download failed: " + err.Error(), ReasonPluginDownloadFailed, ""
	}
}

func closeDoneOnce(st *pluginFetchState) {
	if st == nil || st.doneCh == nil {
		return
	}
	select {
	case <-st.doneCh:
	default:
		close(st.doneCh)
	}
}

func (s *Service) clearFetchState(syncID string) {
	s.fetchMu.Lock()
	if st := s.fetches[syncID]; st != nil {
		closeDoneOnce(st)
		delete(s.fetches, syncID)
	}
	s.fetchMu.Unlock()
}

func (s *Service) pruneFetchStates(activeSyncIDs, fetchNeeded map[string]struct{}) {
	s.fetchMu.Lock()
	for syncID, st := range s.fetches {
		if _, alive := activeSyncIDs[syncID]; !alive {
			closeDoneOnce(st)
			delete(s.fetches, syncID)
			delete(s.fetchedDirs, syncID)
			continue
		}
		if _, needed := fetchNeeded[syncID]; !needed {
			closeDoneOnce(st)
			delete(s.fetches, syncID)
		}
	}
	for syncID := range s.fetchedDirs {
		if _, alive := activeSyncIDs[syncID]; !alive {
			delete(s.fetchedDirs, syncID)
		}
	}
	s.fetchMu.Unlock()
}

// getFetchState 交回会影响可用性的取文件状态；旧版还在跑时返回 nil。
func (s *Service) getFetchState(syncID string) *pluginFetchState {
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()
	st := s.fetches[syncID]
	if st == nil || st.oldVersionRunning {
		return nil
	}
	cp := *st
	return &cp
}

// getUpdateFailureState 返回旧版继续运行、但新版取文件失败时的错误详情，供界面与设备情况展示失败原因。
func (s *Service) getUpdateFailureState(syncID string) *pluginFetchState {
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()
	st := s.fetches[syncID]
	if st == nil || !st.oldVersionRunning || st.standIn || st.status != fetchStatusFailed {
		return nil
	}
	cp := *st
	return &cp
}

func (s *Service) lastUpdateCheckFilePath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "plugins", "last_update_check.txt")
}

func (s *Service) readLastUpdateCheck() time.Time {
	p := s.lastUpdateCheckFilePath()
	if p == "" {
		return time.Time{}
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304：路径由本服务的数据目录拼成
	if err != nil {
		return time.Time{}
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func (s *Service) saveLastUpdateCheck(t time.Time) {
	p := s.lastUpdateCheckFilePath()
	if p == "" || t.IsZero() {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(strconv.FormatInt(t.UnixMilli(), 10)), 0o600)
}

func (s *Service) handleHostChange(syncID string) {
	if s.host == nil || syncID == "" {
		return
	}
	st := s.host.Status(syncID)
	s.stateMu.Lock()
	prev := s.lastStates[syncID]
	s.lastStates[syncID] = st.State
	s.stateMu.Unlock()

	if st.State == pluginhost.StateReady {
		if prev != pluginhost.StateReady {
			s.notifyPluginReadyOrChanged(syncID, true)
		}
		s.maybePruneToolsAfterUpdate(syncID, st)
	}
	s.emitPluginsChanged()
}

func (s *Service) recordPendingToolPrune(syncID, targetVersion string) {
	if syncID == "" || targetVersion == "" {
		return
	}
	s.stateMu.Lock()
	s.pendingToolPrune[syncID] = targetVersion
	s.stateMu.Unlock()
}

// maybePruneToolsAfterUpdate 在更新后的新版本首次连上并取到工具列表时，
// 保留已有工具的权限并移除已消失的工具键，防止后续同名工具绕过默认「每次询问」。
func (s *Service) maybePruneToolsAfterUpdate(syncID string, st pluginhost.Status) {
	if st.State != pluginhost.StateReady || s.pluginsRepo == nil {
		return
	}
	s.stateMu.Lock()
	targetVer, pending := s.pendingToolPrune[syncID]
	if !pending || (targetVer != "" && st.Version != targetVer) {
		s.stateMu.Unlock()
		return
	}
	delete(s.pendingToolPrune, syncID)
	s.stateMu.Unlock()

	present := make(map[string]struct{}, len(st.Tools))
	for _, tl := range st.Tools {
		if tl.Name != "" {
			present[tl.Name] = struct{}{}
		}
	}

	s.spawnBG(func() {
		ctx := s.bgCtx
		s.rowMu.Lock()
		row, err := s.requirePlugin(ctx, syncID)
		if err != nil {
			s.rowMu.Unlock()
			return
		}
		if targetVer != "" && row.Version != targetVer {
			s.rowMu.Unlock()
			return
		}
		modes, err := row.GetToolModes()
		if err != nil || len(modes) == 0 {
			s.rowMu.Unlock()
			return
		}
		changed := false
		filtered := make(plugin_entity.ToolModes, len(modes))
		for tool, mode := range modes {
			if _, ok := present[tool]; ok {
				filtered[tool] = mode
			} else {
				changed = true
			}
		}
		if !changed {
			s.rowMu.Unlock()
			return
		}
		if err := row.SetToolModes(filtered); err != nil {
			s.rowMu.Unlock()
			return
		}
		if err := s.pluginsRepo.Update(ctx, row); err != nil {
			s.rowMu.Unlock()
			return
		}
		s.rowMu.Unlock()

		if !row.LocalOnly {
			s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
		}
		s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
		s.emitPluginsChanged()
	})
}

func (s *Service) pushContextForAllReady(ctx context.Context) {
	if s.pluginsRepo == nil || s.host == nil {
		return
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	}
}

// DeviceFactsPlugins 交出本机所有插件的运行状态与工具目录（只含密钥键名，不含值），供设备情况上报。
func (s *Service) DeviceFactsPlugins(ctx context.Context) []syncwire.DevicePlugin {
	if s.pluginsRepo == nil {
		return nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil
	}
	out := make([]syncwire.DevicePlugin, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.LocalOnly {
			// 仅此设备插件不同步，也不必上报给其他设备。
			continue
		}
		var dp syncwire.DevicePlugin
		if fs := s.getFetchState(row.SyncID); fs != nil {
			state := syncwire.PluginStateStopped
			reason := "starting"
			if fs.status == fetchStatusFailed {
				if fs.reasonCode == ReasonPluginMissingRuntime {
					state = syncwire.PluginStateMissingRuntime
				} else {
					state = syncwire.PluginStateFailed
				}
				reason = fs.reason
			}
			dp = syncwire.DevicePlugin{
				SyncID:     row.SyncID,
				Key:        row.Key,
				Version:    row.Version,
				State:      state,
				Reason:     reason,
				SecretsSet: filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
			}
		} else if s.host != nil {
			st := s.host.Status(row.SyncID)
			if st.SyncID != "" {
				dp = pluginrpc.PluginStatusToSync(st)
				if uf := s.getUpdateFailureState(row.SyncID); uf != nil && dp.State == syncwire.PluginStateReady {
					dp.Reason = uf.reason
				}
			}
		}
		if dp.SyncID == "" {
			dp = syncwire.DevicePlugin{
				SyncID:     row.SyncID,
				Key:        row.Key,
				Version:    row.Version,
				State:      syncwire.PluginStateStopped,
				SecretsSet: filterNonOAuthSecretKeys(s.secretStore.Keys(row.SyncID)),
			}
		}
		out = append(out, dp)
	}
	return out
}

func declaredSecretKeyList(m syncwire.PluginManifest) []string {
	var out []string
	for _, item := range m.Config {
		if item.Secret && item.Key != "" {
			out = append(out, item.Key)
		}
	}
	return out
}

func filterNonOAuthSecretKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" || k == pluginhost.OAuthSecretKey {
			continue
		}
		out = append(out, k)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
