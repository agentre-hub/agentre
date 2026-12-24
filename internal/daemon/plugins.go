package daemon

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultPluginSettleTimeout = 5 * time.Second
	maxNotifiedPairs           = 2048

	// localOverlayTTL 是本机刚写回账号的改动在快照还没带上它时继续生效的最长时间。
	localOverlayTTL = 2 * time.Minute
	// firstSnapshotWaitPause 是等首份快照超时后,后续轮次不再等待的时长:账号服务端
	// 连不上时不能让每一轮都多等一个预算。
	firstSnapshotWaitPause = time.Minute
)

// localBoundPerson 是本机刚写回账号、快照里可能还没有的绑定人员。
type localBoundPerson struct {
	person syncwire.PluginBoundPerson
	at     time.Time
}

type notifiedPair struct {
	pluginSyncID   string
	conversationID string
}

type notifiedLRU struct {
	max   int
	order *list.List
	index map[notifiedPair]*list.Element
}

func newNotifiedLRU(limit int) *notifiedLRU {
	return &notifiedLRU{
		max:   limit,
		order: list.New(),
		index: make(map[notifiedPair]*list.Element),
	}
}

func (l *notifiedLRU) record(pair notifiedPair) {
	if elem, ok := l.index[pair]; ok {
		l.order.MoveToFront(elem)
		return
	}
	elem := l.order.PushFront(pair)
	l.index[pair] = elem
	for l.order.Len() > l.max {
		back := l.order.Back()
		if back == nil {
			break
		}
		l.order.Remove(back)
		delete(l.index, back.Value.(notifiedPair))
	}
}

func (l *notifiedLRU) has(pair notifiedPair) bool {
	_, ok := l.index[pair]
	return ok
}

func (l *notifiedLRU) len() int {
	return l.order.Len()
}

func (l *notifiedLRU) clear() {
	l.order.Init()
	l.index = make(map[notifiedPair]*list.Element)
}

// ErrPluginAccountWriteUnsupported 表示当前账号服务端尚无供 agentred 写回插件定义
// （如 always 持久化 tool_modes 或写入绑定人员 link.people）的设备鉴权端点。
var ErrPluginAccountWriteUnsupported = errors.New("agentred cannot write account plugin definition: server endpoint unavailable")

type pluginSnapshotSource interface {
	Plugins() ([]syncwire.SnapshotPlugin, bool)
	ResolvePlugin(syncID string) (syncwire.SnapshotPlugin, bool)
	ResolveMember(syncID string) (enginesnapshot.Member, bool)
	Paused() bool
}

type plugingateApproverFunc func(ctx context.Context, req plugingate.ApprovalRequest) (agenttool.Decision, error)

func (f plugingateApproverFunc) Ask(ctx context.Context, req plugingate.ApprovalRequest) (agenttool.Decision, error) {
	return f(ctx, req)
}

type daemonPluginsOptions struct {
	DataDir          string
	SelfFingerprint  string
	DeviceName       func() string
	State            *state.State
	Snapshot         pluginSnapshotSource
	DB               *gorm.DB
	Ctl              *handlers.CtlSessions
	GatewayURL       func() string
	Dialer           pluginrpc.Dialer
	RelayDialer      *daemonRelayDialer
	StoreOpts        []pluginstore.Option
	Bundled          []bundled.Plugin // 随程序附带的插件
	HostOpts         pluginhost.Options
	OnFactsChanged   func()
	SettleTimeout    time.Duration
	FetchRetryBase   time.Duration
	FetchRetryMax    time.Duration
	AccountWriter    *pluginAccountWriter
	StoreKeysInUse   func() []string
	ApproverOverride plugingate.Approver
	Issuer           *extidentity.Issuer
	SessionOrigin    func(conversationID string) *pluginevents.Origin
}

// daemonPlugins 组合 agentred 侧的全部插件能力：快照定义收敛、文件存储、state.json 密钥、
// 专用身份签发与绑定码、会话 MCP 闸门、事件发布/接收与跨设备路由、以及 PluginPort RPC。
type daemonPlugins struct {
	dataDir         string
	selfFingerprint string
	deviceName      func() string
	state           *state.State
	snapshot        pluginSnapshotSource
	db              *gorm.DB
	ctl             *handlers.CtlSessions
	gatewayURL      func() string
	onFactsChanged  func()
	settleTimeout   time.Duration
	fetchRetryBase  time.Duration
	fetchRetryMax   time.Duration
	fetchSem        chan struct{}
	accountWriter   *pluginAccountWriter
	storeKeysInUse  func() []string
	sessionOrigin   func(conversationID string) *pluginevents.Origin
	relayDialer     *daemonRelayDialer

	secrets     *statePluginSecretStore
	issuer      *extidentity.Issuer
	bindings    *extidentity.Bindings
	store       *pluginstore.Store
	bundled     []bundled.Plugin
	host        *pluginhost.Host
	inbox       *pluginevents.Inbox
	publisher   *pluginevents.Publisher
	gate        *plugingate.Gate
	rpcHandlers *pluginrpc.Handlers

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	reconcileMu sync.Mutex

	mu                  sync.Mutex
	closed              bool
	explicitBaseURL     string
	reconcileInFlight   bool
	reconcileQueued     bool
	firstSnapshotSeen   bool
	appliedSnapshotOnce bool
	lastAccount         string
	lastConn            state.AccountConnection
	fetched             map[string]pluginstore.Fetched
	fetchedSourceKeys   map[string]string
	fetchErrors         map[string]error
	fetchTasks          map[string]*pluginFetchTask
	standingIn          map[string]bool // 由附带版本顶着的插件，见 isStandingIn
	linkDigests         map[string]string
	appliedDefs         map[string]pluginhost.Definition // 最近一次用当前来源文件应用的定义
	snapshotWaitAfter   time.Time                        // 在此之前不再为首份快照等待
	localToolAllows     map[string]map[string]time.Time
	localBoundPeople    map[string][]localBoundPerson
	notified            *notifiedLRU
	nativePending       map[string]map[string]struct{} // convID -> requestID set
	turnOrigins         *pluginevents.TurnTracker
	onTurnEnded         func(conversationID string)
	stateCh             chan struct{}
}

func newDaemonPlugins(opts daemonPluginsOptions) *daemonPlugins {
	settleTimeout := opts.SettleTimeout
	if settleTimeout <= 0 {
		settleTimeout = defaultPluginSettleTimeout
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())

	issuer := opts.Issuer
	if issuer == nil {
		issuer = extidentity.NewIssuer()
	}
	dp := &daemonPlugins{
		dataDir:           opts.DataDir,
		selfFingerprint:   strings.TrimSpace(opts.SelfFingerprint),
		deviceName:        opts.DeviceName,
		state:             opts.State,
		snapshot:          opts.Snapshot,
		db:                opts.DB,
		ctl:               opts.Ctl,
		gatewayURL:        opts.GatewayURL,
		onFactsChanged:    opts.OnFactsChanged,
		settleTimeout:     settleTimeout,
		fetchRetryBase:    opts.FetchRetryBase,
		fetchRetryMax:     opts.FetchRetryMax,
		fetchSem:          make(chan struct{}, defaultPluginFetchConcurrency),
		accountWriter:     opts.AccountWriter,
		storeKeysInUse:    opts.StoreKeysInUse,
		sessionOrigin:     opts.SessionOrigin,
		relayDialer:       opts.RelayDialer,
		issuer:            issuer,
		bindings:          extidentity.NewBindings(nil),
		store:             pluginstore.New(filepath.Join(opts.DataDir, "plugins"), opts.StoreOpts...),
		bundled:           opts.Bundled,
		bgCtx:             bgCtx,
		bgCancel:          bgCancel,
		fetched:           make(map[string]pluginstore.Fetched),
		fetchedSourceKeys: make(map[string]string),
		fetchErrors:       make(map[string]error),
		fetchTasks:        make(map[string]*pluginFetchTask),
		standingIn:        make(map[string]bool),
		linkDigests:       make(map[string]string),
		localToolAllows:   make(map[string]map[string]time.Time),
		localBoundPeople:  make(map[string][]localBoundPerson),
		appliedDefs:       make(map[string]pluginhost.Definition),
		notified:          newNotifiedLRU(maxNotifiedPairs),
		nativePending:     make(map[string]map[string]struct{}),
		turnOrigins:       pluginevents.NewTurnTracker(pluginevents.TurnTrackerOptions{}),
		stateCh:           make(chan struct{}),
	}

	dp.secrets = &statePluginSecretStore{
		state:    opts.State,
		onChange: dp.triggerFactsChanged,
	}

	hostOpts := opts.HostOpts
	if hostOpts.Secrets == nil {
		hostOpts.Secrets = dp.secrets
	}
	if hostOpts.Identity == nil {
		hostOpts.Identity = &daemonPluginIdentityIssuer{
			issuer:     dp.issuer,
			gatewayURL: opts.GatewayURL,
		}
	}
	prevOnChange := hostOpts.OnChange
	hostOpts.OnChange = func(syncID string) {
		if prevOnChange != nil {
			prevOnChange(syncID)
		}
		dp.onHostChange(syncID)
	}
	dp.host = pluginhost.New(hostOpts)

	dialer := opts.Dialer
	if dialer == nil && opts.RelayDialer != nil {
		dialer = opts.RelayDialer
	}
	var deviceClient *pluginrpc.DeviceClient
	if dialer != nil {
		deviceClient = pluginrpc.NewDeviceClient(dialer)
	}

	dp.inbox = pluginevents.NewInbox(pluginevents.InboxOptions{
		Deliver:          dp.deliverInboxToHost,
		ContextProvider:  dp.contextForPlugin,
		RecordNotified:   dp.recordNotified,
		ResolveOwnership: dp.resolveInboxOwnership,
		Subscription:     dp.eventSubscriptionForPlugin,
		OnTurnHandled:    dp.onInboxTurnHandled,
	})

	var remoteDeliver func(ctx context.Context, deviceFingerprint, pluginSyncID string, events []pluginevents.Event) ([]string, error)
	if deviceClient != nil {
		remoteDeliver = newRemotePluginDeliver(deviceClient)
	}
	dp.publisher = pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: dp.selfFingerprint,
		Subscriptions:          dp.currentSubscriptions,
		LocalDeliver:           dp.inbox.Accept,
		RemoteDeliver:          remoteDeliver,
		PendingStillOpen:       dp.isPendingOpen,
	})

	approver := opts.ApproverOverride
	if approver == nil {
		approver = &daemonPluginApprover{ctl: opts.Ctl}
	}
	var router plugingate.Router
	if dialer != nil {
		router = newPluginDeviceRouter(dialer)
	}
	dp.gate = plugingate.New(plugingate.Options{
		Host:                   dp.host,
		Grants:                 &daemonPluginGrants{dp: dp, state: opts.State, snapshot: opts.Snapshot},
		Approver:               approver,
		Persist:                &daemonPluginPersist{dp: dp},
		Router:                 router,
		Pages:                  &daemonPluginPages{ctl: opts.Ctl},
		Secrets:                dp.secrets,
		SessionLookup:          &daemonSessionLookup{db: opts.DB},
		Calls:                  dp.host,
		Surfaces:               &daemonSurfaces{state: opts.State, snapshot: opts.Snapshot},
		LocalDeviceFingerprint: dp.selfFingerprint,
	})
	if opts.GatewayURL != nil {
		if base := strings.TrimSpace(opts.GatewayURL()); base != "" {
			dp.gate.SetGatewayBaseURL(base)
		}
	}

	dp.rpcHandlers = &pluginrpc.Handlers{
		DeviceFingerprint: dp.selfFingerprint,
		Plugins:           &daemonPluginHostRPC{dp: dp},
		PluginSecrets:     dp.secrets,
		PluginDefs:        &daemonPluginDefStore{dp: dp, state: opts.State, snapshot: opts.Snapshot},
		Store:             dp.store,
		Bindings:          dp.bindings,
		BindPersister:     &daemonBindPersister{dp: dp},
		Calls:             &daemonCallOpener{db: opts.DB, gate: dp.gate},
		Events:            &daemonEventAcceptor{inbox: dp.inbox},
	}

	if opts.State != nil {
		if opts.State.IsLoggedIn() {
			dp.lastAccount = opts.State.AccountKey()
			dp.lastConn = opts.State.AccountConnection()
		}
		opts.State.OnAccountChange(dp.OnAccountChange)
	}

	return dp
}

// OnAccountChange 在运行期发生登出、账号切换或重新登录时立即停止旧账号的插件进程，
// 避免携带旧凭据/旧上下文的子进程继续存活到下一次快照事件。
func (dp *daemonPlugins) OnAccountChange() {
	if dp == nil || dp.state == nil {
		return
	}
	dp.reconcileMu.Lock()
	defer dp.reconcileMu.Unlock()

	if !dp.state.IsLoggedIn() {
		dp.handleLoggedOut()
		return
	}
	conn := dp.state.AccountConnection()
	accountKey := dp.state.AccountKey()
	dp.mu.Lock()
	prevConn := dp.lastConn
	prevAccount := dp.lastAccount
	if prevConn == (state.AccountConnection{}) {
		dp.lastAccount = accountKey
		dp.lastConn = conn
		dp.mu.Unlock()
		return
	}
	dp.mu.Unlock()
	if prevConn != conn {
		dp.host.Apply(nil)
		if prevAccount != "" && prevAccount != accountKey {
			_ = dp.state.ClearPluginSecrets()
		}
		dp.mu.Lock()
		dp.lastAccount = accountKey
		dp.lastConn = conn
		dp.resetAccountStateLocked()
		dp.mu.Unlock()
		if dp.turnOrigins != nil {
			dp.turnOrigins.Clear()
		}
		if dp.relayDialer != nil {
			dp.relayDialer.Close()
		}
		dp.triggerFactsChanged()
	}
}

// OnCredentialRevoked 在服务端永久撤销本机设备凭据（如 invalid_grant）时立即停止全部插件进程。
func (dp *daemonPlugins) OnCredentialRevoked() {
	if dp == nil {
		return
	}
	dp.reconcileMu.Lock()
	defer dp.reconcileMu.Unlock()
	dp.handleLoggedOut()
	dp.triggerFactsChanged()
}

// PluginPort 返回满足 wireinbound.PluginPort 的 11 个插件 RPC 处理器视图。
func (dp *daemonPlugins) PluginPort() wireinbound.PluginPort {
	if dp == nil || dp.rpcHandlers == nil {
		return nil
	}
	return dp.rpcHandlers.PluginPort()
}

// GateHandler 返回承载 /mcp/plugin/* 的本机 MCP HTTP 处理器。
func (dp *daemonPlugins) GateHandler() http.Handler {
	return dp.gate.Handler()
}

// SetGatewayBaseURL 在 HTTP gateway 启动绑定随机端口后更新闸门签发 MCP URL 的基准地址。
func (dp *daemonPlugins) SetGatewayBaseURL(baseURL string) {
	if dp == nil || dp.gate == nil {
		return
	}
	base := strings.TrimSpace(baseURL)
	dp.mu.Lock()
	dp.explicitBaseURL = base
	dp.mu.Unlock()
	dp.gate.SetGatewayBaseURL(base)
}

func (dp *daemonPlugins) resolvedGatewayURL() string {
	dp.mu.Lock()
	base := dp.explicitBaseURL
	dp.mu.Unlock()
	if base != "" {
		return base
	}
	if dp.gatewayURL != nil {
		return strings.TrimSpace(dp.gatewayURL())
	}
	return ""
}

// CancelSession 取消指定会话中仍在等待的插件审批（会话被停止时调用）。
func (dp *daemonPlugins) CancelSession(conversationID string) {
	if dp == nil {
		return
	}
	dp.ClearConversationPending(conversationID)
	if dp.gate != nil {
		dp.gate.CancelSession(conversationID)
	}
}

// ForgetSession 在会话删除时释放闸门中为该会话维护的全部状态。
func (dp *daemonPlugins) ForgetSession(conversationID string) {
	if dp == nil {
		return
	}
	dp.ClearConversationPending(conversationID)
	if dp.gate != nil {
		dp.gate.ForgetSession(conversationID)
	}
}

// DeviceFactsPlugins 返回按上报契约上限截断后的本机插件状态列表；未登录时返回 nil。
func (dp *daemonPlugins) DeviceFactsPlugins() []syncwire.DevicePlugin {
	if dp == nil || dp.state == nil || !dp.state.IsLoggedIn() {
		return nil
	}
	statuses := dp.host.Statuses()
	seen := make(map[string]bool, len(statuses))
	dp.mu.Lock()
	fetchErrs := maps.Clone(dp.fetchErrors)
	maps.DeleteFunc(fetchErrs, func(id string, _ error) bool { return dp.standingIn[id] })
	pendingTasks := make([]syncwire.SnapshotPlugin, 0, len(dp.fetchTasks))
	pendingInFlight := make(map[string]bool, len(dp.fetchTasks))
	for id, task := range dp.fetchTasks {
		pendingTasks = append(pendingTasks, task.snapshot)
		pendingInFlight[id] = task.inFlight
	}
	dp.mu.Unlock()
	for i := range statuses {
		seen[statuses[i].SyncID] = true
		if ferr := fetchErrs[statuses[i].SyncID]; ferr != nil {
			var missingRT pluginstore.ErrMissingRuntime
			if errors.As(ferr, &missingRT) {
				statuses[i].State = pluginhost.StateMissingRuntime
			} else if statuses[i].State != pluginhost.StateReady {
				statuses[i].State = pluginhost.StateFailed
			}
			statuses[i].Reason = ferr.Error()
		}
	}
	for _, sp := range pendingTasks {
		if seen[sp.SyncID] {
			continue
		}
		st := pluginhost.Status{
			SyncID:  sp.SyncID,
			Key:     sp.Key,
			Version: sp.Version,
			State:   pluginhost.StateStopped,
		}
		if ferr := fetchErrs[sp.SyncID]; ferr != nil {
			var missingRT pluginstore.ErrMissingRuntime
			if errors.As(ferr, &missingRT) {
				st.State = pluginhost.StateMissingRuntime
			} else {
				st.State = pluginhost.StateFailed
			}
			st.Reason = ferr.Error()
		} else if pendingInFlight[sp.SyncID] {
			st.Reason = "starting"
		}
		statuses = append(statuses, st)
	}
	return sanitizeDevicePluginFacts(statuses)
}

// SyncSnapshotAsync 异步把最新快照收敛到本机插件宿主，不阻塞调用方或中继线程。
func (dp *daemonPlugins) SyncSnapshotAsync() {
	if dp == nil {
		return
	}
	dp.mu.Lock()
	dp.syncSnapshotAsyncLocked()
	dp.mu.Unlock()
}

func (dp *daemonPlugins) syncSnapshotAsyncLocked() {
	if dp.closed {
		return
	}
	dp.reconcileQueued = true
	dp.broadcastStateLocked()
	if dp.reconcileInFlight {
		return
	}
	dp.reconcileInFlight = true
	dp.bgWG.Add(1)
	go func() {
		defer dp.bgWG.Done()
		for {
			dp.mu.Lock()
			if dp.closed || !dp.reconcileQueued {
				dp.reconcileInFlight = false
				dp.broadcastStateLocked()
				dp.mu.Unlock()
				return
			}
			dp.reconcileQueued = false
			dp.mu.Unlock()

			dp.ReconcileSnapshot(dp.bgCtx)
		}
	}()
}

// ReconcileSnapshot 同步将当前引擎快照里的插件定义应用到本机宿主，并处理卸载清理与上下文推送。
func (dp *daemonPlugins) ReconcileSnapshot(ctx context.Context) {
	if dp == nil {
		return
	}
	dp.reconcileMu.Lock()
	defer dp.reconcileMu.Unlock()

	if dp.state == nil || !dp.state.IsLoggedIn() {
		dp.handleLoggedOut()
		return
	}

	accountKey := dp.state.AccountKey()
	conn := dp.state.AccountConnection()
	dp.mu.Lock()
	switched := (dp.lastAccount != "" && dp.lastAccount != accountKey) ||
		(dp.lastConn != (state.AccountConnection{}) && dp.lastConn != conn)
	accountChanged := dp.lastAccount != "" && dp.lastAccount != accountKey
	dp.lastAccount = accountKey
	dp.lastConn = conn
	dp.mu.Unlock()
	if switched {
		dp.host.Apply(nil)
		if accountChanged {
			_ = dp.state.ClearPluginSecrets()
		}
		dp.mu.Lock()
		dp.resetAccountStateLocked()
		dp.mu.Unlock()
		if dp.turnOrigins != nil {
			dp.turnOrigins.Clear()
		}
		if dp.relayDialer != nil {
			dp.relayDialer.Close()
		}
	}

	var (
		snapshotPlugins []syncwire.SnapshotPlugin
		authoritative   bool
	)
	if dp.snapshot != nil {
		snapshotPlugins, authoritative = dp.snapshot.Plugins()
	}
	if !authoritative {
		// 快照尚未拉取、处于版本暂停或段号已变化时，不把“暂无权威视图”误判为“账号无插件”：
		// 保持正在运行的插件继续运行，绝不删除本地密钥、数据目录或已拉取文件。
		dp.mu.Lock()
		dp.broadcastStateLocked()
		dp.mu.Unlock()
		return
	}

	// 卸载与残留清扫：权威快照落地后，删除快照中已不存在的插件密钥、plugin-data/<syncID>
	// 以及 plugins/<key>（永不碰 _catalogs / 临时目录 / 目录外路径；保留共享存储中其他宿主声明在用的 key）。
	activeIDs := make(map[string]bool, len(snapshotPlugins))
	activeKeys := make(map[string]bool, len(snapshotPlugins))
	for _, sp := range snapshotPlugins {
		if sp.SyncID != "" {
			activeIDs[sp.SyncID] = true
		}
		if sp.Key != "" {
			activeKeys[sp.Key] = true
		}
	}

	defs := make([]pluginhost.Definition, 0, len(snapshotPlugins))
	newDigests := make(map[string]string, len(snapshotPlugins))
	changedLinks := make([]string, 0)

	for _, sp := range snapshotPlugins {
		if sp.SyncID == "" {
			continue
		}
		digest := pluginLinkDigest(sp)
		newDigests[sp.SyncID] = digest
		dp.mu.Lock()
		prevDigest, hadDigest := dp.linkDigests[sp.SyncID]
		dp.mu.Unlock()
		if hadDigest && prevDigest != digest && sp.Enabled {
			changedLinks = append(changedLinks, sp.SyncID)
		}

		// 固定在另一台设备上的插件不在本机拉取文件或启动进程。
		if isPinnedToOtherDevice(sp.Placement, dp.selfFingerprint) {
			continue
		}

		def, ready := dp.buildHostDefinition(sp)
		if ready {
			defs = append(defs, def)
		}
	}

	dp.mu.Lock()
	for id := range dp.fetched {
		if !activeIDs[id] {
			delete(dp.fetched, id)
			delete(dp.fetchedSourceKeys, id)
		}
	}
	for id := range dp.fetchErrors {
		if !activeIDs[id] {
			delete(dp.fetchErrors, id)
		}
	}
	for id := range dp.fetchTasks {
		if !activeIDs[id] {
			dp.cancelFetchLocked(id)
		}
	}
	maps.DeleteFunc(dp.standingIn, func(id string, _ bool) bool { return !activeIDs[id] })
	dp.linkDigests = newDigests
	dp.pruneLocalOverlayLocked(snapshotPlugins)
	dp.mu.Unlock()

	dp.host.Apply(defs)
	dp.gate.EndRevokedCalls(ctx)
	// 先让宿主停掉已卸载的插件再清文件,否则会从还在跑的进程脚下删目录。
	dp.sweepLeftovers(activeIDs, activeKeys)

	dp.mu.Lock()
	applied := make(map[string]pluginhost.Definition, len(defs))
	for _, def := range defs {
		applied[def.SyncID] = def
	}
	dp.appliedDefs = applied
	dp.firstSnapshotSeen = true
	dp.appliedSnapshotOnce = true
	dp.broadcastStateLocked()
	dp.mu.Unlock()

	// 宿主可能在 appliedDefs 更新之前就报告就绪（没有服务要连的插件几乎总是），那一次清理认不出新目录。
	for _, def := range defs {
		if dp.host.Status(def.SyncID).State == pluginhost.StateReady {
			dp.pruneOldVersions(def.SyncID)
		}
	}

	for _, syncID := range changedLinks {
		dp.publisher.Kick(syncID)
		if dp.host.Status(syncID).State == pluginhost.StateReady {
			dp.pushContextAsync(syncID)
		}
	}
}

func (dp *daemonPlugins) sweepLeftovers(activeIDs, activeKeys map[string]bool) {
	for _, storedID := range dp.state.PluginSecretSyncIDs() {
		if !activeIDs[storedID] {
			_ = dp.state.DeleteAllPluginSecrets(storedID)
		}
	}
	if dp.dataDir == "" {
		return
	}

	dataRoot := filepath.Join(dp.dataDir, "plugin-data")
	if entries, err := os.ReadDir(dataRoot); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !isSafeChildName(name) || activeIDs[name] {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dataRoot, name))
		}
	}

	keepKeys := maps.Clone(activeKeys)
	if keepKeys == nil {
		keepKeys = make(map[string]bool)
	}
	if dp.storeKeysInUse != nil {
		for _, k := range dp.storeKeysInUse() {
			if k = strings.TrimSpace(k); k != "" {
				keepKeys[k] = true
			}
		}
	}
	pluginsRoot := filepath.Join(dp.dataDir, "plugins")
	if entries, err := os.ReadDir(pluginsRoot); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !isSafeChildName(name) || name == "_catalogs" || strings.HasPrefix(name, ".tmp-") || keepKeys[name] {
				continue
			}
			_ = os.RemoveAll(filepath.Join(pluginsRoot, name))
		}
	}
}

func isSafeChildName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.Contains(name, "/") && !strings.Contains(name, "\\") && !strings.Contains(name, "..")
}

// resetAccountStateLocked 清空归属单个账号的内存态缓存与运行追踪（调用方须已持有 dp.mu）。
func (dp *daemonPlugins) resetAccountStateLocked() {
	dp.cancelAllFetchesLocked()
	dp.firstSnapshotSeen = false
	dp.appliedSnapshotOnce = false
	dp.snapshotWaitAfter = time.Time{}
	dp.fetched = make(map[string]pluginstore.Fetched)
	dp.fetchedSourceKeys = make(map[string]string)
	dp.fetchErrors = make(map[string]error)
	dp.standingIn = make(map[string]bool)
	dp.linkDigests = make(map[string]string)
	dp.localToolAllows = make(map[string]map[string]time.Time)
	dp.localBoundPeople = make(map[string][]localBoundPerson)
	dp.appliedDefs = make(map[string]pluginhost.Definition)
	dp.nativePending = make(map[string]map[string]struct{})
	if dp.notified != nil {
		dp.notified.clear()
	}
	dp.broadcastStateLocked()
}

func (dp *daemonPlugins) handleLoggedOut() {
	dp.host.Apply(nil)
	dp.mu.Lock()
	dp.lastAccount = ""
	dp.lastConn = state.AccountConnection{}
	dp.resetAccountStateLocked()
	dp.mu.Unlock()
	if dp.turnOrigins != nil {
		dp.turnOrigins.Clear()
	}
	if dp.relayDialer != nil {
		dp.relayDialer.Close()
	}
}

func (dp *daemonPlugins) buildHostDefinition(sp syncwire.SnapshotPlugin) (pluginhost.Definition, bool) {
	manifestCopy := sp.Manifest
	def := pluginhost.Definition{
		SyncID:   sp.SyncID,
		Key:      sp.Key,
		Name:     sp.Name,
		Version:  sp.Version,
		Enabled:  sp.Enabled,
		DataDir:  filepath.Join(dp.dataDir, "plugin-data", sp.SyncID),
		Config:   maps.Clone(sp.Config),
		Resident: len(sp.Manifest.Events) > 0 || len(sp.Manifest.Callbacks) > 0,
	}

	if !sp.Enabled {
		def.Manifest = &manifestCopy
		dp.mu.Lock()
		dp.settleFetchLocked(sp.SyncID)
		dp.mu.Unlock()
		return def, true
	}

	switch sp.Source.Type {
	case pluginstore.SourceTypeGit, pluginstore.SourceTypeIndex:
		srcKey := pluginSourceKey(sp)
		if fetched, ok := dp.bundledFiles(sp, true); ok {
			return dp.useFetched(sp, srcKey, def, fetched), true
		}
		dp.mu.Lock()
		prev, hasPrev := dp.fetched[sp.SyncID]
		prevKey := dp.fetchedSourceKeys[sp.SyncID]
		dp.mu.Unlock()
		if hasPrev && prevKey == srcKey && isExistingDir(prev.Dir) {
			dp.mu.Lock()
			dp.settleFetchLocked(sp.SyncID)
			dp.mu.Unlock()
			def.Dir = prev.Dir
			def.Plugin = prev.Plugin
			def.Manifest = &manifestCopy
			return def, true
		}
		if cached, ok := dp.lookupLocalStore(sp); ok {
			return dp.useFetched(sp, srcKey, def, cached), true
		}
		keepPrev := hasPrev && isExistingDir(prev.Dir)
		var (
			spare    pluginstore.Fetched
			hasSpare bool
		)
		if !keepPrev {
			spare, hasSpare = dp.bundledFiles(sp, false)
		}
		if snapshotToStoreSource(sp).Published() || (!keepPrev && !hasSpare) {
			dp.mu.Lock()
			dp.standingIn[sp.SyncID] = hasSpare
			dp.mu.Unlock()
			// 本地尚未落盘：不阻塞当前收敛，放到后台有界并发拉取并在到达后立刻应用。
			dp.ensureBackgroundFetch(sp, srcKey)
		} else {
			// 还没有发布，去取也取不到；有能用的版本就用着，不反复重试。
			dp.mu.Lock()
			dp.settleFetchLocked(sp.SyncID)
			dp.mu.Unlock()
		}
		if keepPrev {
			// 更新期间继续跑旧版:版本号与清单也要保持旧的,否则宿主会拿旧文件配新清单
			// 白白重启一次。名字与配置不随版本走,照新的来。
			dp.mu.Lock()
			running, ok := dp.appliedDefs[sp.SyncID]
			dp.mu.Unlock()
			if ok && running.Enabled && running.Dir == prev.Dir {
				running.Name = def.Name
				running.Config = def.Config
				return running, true
			}
			def.Dir = prev.Dir
			def.Plugin = prev.Plugin
			def.Manifest = &manifestCopy
			return def, true
		}
		if hasSpare {
			return def.WithVersion(spare.Dir, spare.Plugin), true
		}
		return def, false
	default:
		dp.mu.Lock()
		dp.settleFetchLocked(sp.SyncID)
		dp.mu.Unlock()
		def.Manifest = &manifestCopy
		return def, true
	}
}

// useFetched 记下 sp 选定版本的文件并用它们填好定义。
func (dp *daemonPlugins) useFetched(
	sp syncwire.SnapshotPlugin, srcKey string, def pluginhost.Definition, fetched pluginstore.Fetched,
) pluginhost.Definition {
	dp.mu.Lock()
	dp.fetched[sp.SyncID] = fetched
	dp.fetchedSourceKeys[sp.SyncID] = srcKey
	dp.settleFetchLocked(sp.SyncID)
	dp.mu.Unlock()
	def.Dir, def.Plugin, def.Manifest = fetched.Dir, fetched.Plugin, &sp.Manifest
	return def
}

// BuildTurnMCP 为一轮会话组装 agentred 本机网关服务的插件 MCP 列表与不可用提示。
// 未登录时返回空（由桌面端隧道提供插件）；首轮存在仍在 starting 的已授权本机插件时，
// 仅对这些插件做有界（≤ 5 s）等待再快照工具列表，不拖慢启动。
func (dp *daemonPlugins) BuildTurnMCP(ctx context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
	if dp == nil || dp.state == nil || !dp.state.IsLoggedIn() {
		return nil, nil
	}
	if base := dp.resolvedGatewayURL(); base != "" {
		dp.gate.SetGatewayBaseURL(base)
	}
	if sess.BackendSupportsMCP && sess.AgentSyncID != "" {
		dp.waitGrantedLocalStarting(ctx, sess.AgentSyncID)
	}
	return dp.gate.BuildTurnMCP(ctx, sess)
}

// SkillsPrompt 为已登录 agentred 上的系统提示词引擎生成插件技能清单。
// 未登录时返回空（桌面端会经 SystemPrompt 与 MCP 隧道提供清单和全文）。
func (dp *daemonPlugins) SkillsPrompt(ctx context.Context, sess plugingate.Session) string {
	if dp == nil || dp.state == nil || !dp.state.IsLoggedIn() {
		return ""
	}
	if base := dp.resolvedGatewayURL(); base != "" {
		dp.gate.SetGatewayBaseURL(base)
	}
	if sess.AgentSyncID != "" {
		dp.waitGrantedLocalStarting(ctx, sess.AgentSyncID)
	}
	return dp.gate.SkillsPrompt(ctx, sess)
}

// HasSessionSnapshot 报告本机插件闸门是否已为该会话拍下快照。
func (dp *daemonPlugins) HasSessionSnapshot(conversationID string) bool {
	if dp == nil || dp.gate == nil {
		return false
	}
	return dp.gate.HasSessionSnapshot(conversationID)
}

func (dp *daemonPlugins) waitGrantedLocalStarting(ctx context.Context, agentSyncID string) {
	if dp.snapshot == nil || dp.snapshot.Paused() {
		return
	}
	if !dp.needsFirstTurnWait(agentSyncID) {
		return
	}
	waitCtx, cancel := context.WithTimeout(ctx, dp.settleTimeout)
	defer cancel()

	// 兜底短间隔轮询：防止外部快照源在不经由 SyncSnapshotAsync 的路径上变成可用或暂停。
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		dp.mu.Lock()
		ch := dp.stateCh
		dp.mu.Unlock()
		if !dp.needsFirstTurnWait(agentSyncID) {
			return
		}
		select {
		case <-ch:
		case <-ticker.C:
		case <-waitCtx.Done():
			if _, authoritative := dp.snapshot.Plugins(); !authoritative && ctx.Err() == nil {
				dp.mu.Lock()
				dp.snapshotWaitAfter = time.Now().Add(firstSnapshotWaitPause)
				dp.mu.Unlock()
			}
			return
		}
	}
}

func (dp *daemonPlugins) needsFirstTurnWait(agentSyncID string) bool {
	if dp.state == nil || !dp.state.IsLoggedIn() || dp.snapshot == nil {
		return false
	}
	if dp.snapshot.Paused() {
		return false
	}
	plugins, authoritative := dp.snapshot.Plugins()
	if !authoritative {
		dp.mu.Lock()
		seen := dp.firstSnapshotSeen || time.Now().Before(dp.snapshotWaitAfter)
		dp.mu.Unlock()
		// 登录后的首次可用快照尚未到达：在同一个有界预算内等待它落地；
		// 已经拿过首份快照后不再为后续非权威态等待。
		return !seen
	}
	dp.mu.Lock()
	dp.firstSnapshotSeen = true
	reconciling := dp.reconcileInFlight || dp.reconcileQueued || !dp.appliedSnapshotOnce
	dp.mu.Unlock()

	for _, sp := range plugins {
		if !sp.Enabled || !syncwire.IsPluginGrantedToAgent(sp.AutoGrant, sp.AgentSyncIDs, sp.ExcludedAgentSyncIDs, agentSyncID) {
			continue
		}
		if isPinnedToOtherDevice(sp.Placement, dp.selfFingerprint) {
			continue
		}
		if dp.isPluginFetching(sp.SyncID) && !dp.isStandingIn(sp.SyncID) {
			return true
		}
		st := dp.host.Status(sp.SyncID)
		if st.State == "" && reconciling {
			return true
		}
		if st.State == pluginhost.StateStopped && st.Reason == "starting" {
			return true
		}
	}
	return false
}

// PublishEvent 满足 handlers.PluginEventSink：向已登录 agentred 的事件发布器发布宿主事件。
func (dp *daemonPlugins) Publish(ev pluginevents.Event) {
	dp.PublishEvent(ev)
}

// PublishEvent 发布一条宿主事件（未登录时为空操作）。
func (dp *daemonPlugins) PublishEvent(ev pluginevents.Event) {
	if dp == nil || dp.publisher == nil || dp.state == nil || !dp.state.IsLoggedIn() {
		return
	}
	if ev.Device == nil && dp.selfFingerprint != "" {
		ev.Device = &pluginevents.DeviceRef{
			Fingerprint: dp.selfFingerprint,
			Name:        dp.deviceDisplayName(),
		}
	} else if ev.Device != nil && ev.Device.Name == "" && ev.Device.Fingerprint == dp.selfFingerprint {
		devCopy := *ev.Device
		devCopy.Name = dp.deviceDisplayName()
		ev.Device = &devCopy
	}
	if ev.Agent != nil && ev.Agent.Name == "" && ev.Agent.SyncID != "" {
		agentCopy := *ev.Agent
		agentCopy.Name = dp.memberDisplayName(agentCopy.SyncID)
		ev.Agent = &agentCopy
	}
	if ev.ConversationID != "" {
		if ev.URL == "" {
			if base := strings.TrimRight(strings.TrimSpace(dp.state.Snapshot().AccountServerURL), "/"); base != "" {
				ev.URL = base + "/chat/" + url.PathEscape(ev.ConversationID)
			}
		}
		if ev.SessionOrigin == nil && dp.sessionOrigin != nil {
			ev.SessionOrigin = dp.sessionOrigin(ev.ConversationID)
		}
		if ev.TurnOrigin == nil && dp.turnOrigins != nil {
			ev.TurnOrigin = dp.turnOrigins.Lookup(ev.ConversationID)
		}
	}
	dp.publisher.Publish(ev)
}

func (dp *daemonPlugins) eventSubscriptionForPlugin(pluginSyncID string) (pluginevents.Subscription, bool) {
	if dp == nil || strings.TrimSpace(pluginSyncID) == "" {
		return pluginevents.Subscription{}, false
	}
	for _, sub := range dp.currentSubscriptions() {
		if sub.PluginSyncID == pluginSyncID {
			return sub, true
		}
	}
	return pluginevents.Subscription{}, false
}

// NotePluginTurn 记录当前这一轮由哪个插件与绑定账号触发，供事件发布器与接收端补齐 owned / startedBy；
// 返回的撤销函数在发送失败时调用，立即撤回该轮标记。
func (dp *daemonPlugins) NotePluginTurn(conversationID, pluginSyncID, externalID string) func() {
	if dp == nil || dp.turnOrigins == nil || conversationID == "" || pluginSyncID == "" {
		return func() {}
	}
	return dp.turnOrigins.Note(conversationID, pluginevents.Origin{
		PluginSyncID: pluginSyncID,
		ExternalID:   externalID,
	})
}

// SetOnTurnEnded 注册跨设备轮次终态事件被处理时的回调，用于更新远端会话活跃计数回退表。
func (dp *daemonPlugins) SetOnTurnEnded(fn func(conversationID string)) {
	if dp == nil {
		return
	}
	dp.mu.Lock()
	dp.onTurnEnded = fn
	dp.mu.Unlock()
}

func (dp *daemonPlugins) resolveInboxOwnership(_ context.Context, conversationID string) (*pluginevents.Origin, *pluginevents.Origin) {
	if dp == nil || conversationID == "" {
		return nil, nil
	}
	var sessionOrigin *pluginevents.Origin
	if dp.sessionOrigin != nil {
		sessionOrigin = dp.sessionOrigin(conversationID)
	}
	return sessionOrigin, dp.turnOrigins.Lookup(conversationID)
}

func (dp *daemonPlugins) onInboxTurnHandled(pluginSyncID, conversationID string) {
	if dp == nil || conversationID == "" {
		return
	}
	if dp.turnOrigins != nil {
		dp.turnOrigins.Complete(conversationID, pluginSyncID)
	}
	dp.mu.Lock()
	cb := dp.onTurnEnded
	dp.mu.Unlock()
	if cb != nil {
		cb(conversationID)
	}
}

// PluginGrant 返回插件在当前快照与本地绑定叠层下的回调与绑定权限；未登录、快照不可用或停用返回 false。
func (dp *daemonPlugins) PluginGrant(syncID string) (extidentity.PluginGrant, bool) {
	if dp == nil || dp.snapshot == nil || dp.state == nil || !dp.state.IsLoggedIn() || strings.TrimSpace(syncID) == "" {
		return extidentity.PluginGrant{}, false
	}
	p, ok := dp.snapshot.ResolvePlugin(strings.TrimSpace(syncID))
	if !ok || !p.Enabled {
		return extidentity.PluginGrant{}, false
	}
	p = dp.applyLocalOverlay(p)
	grant := extidentity.PluginGrant{Enabled: true}
	if p.Link != nil {
		grant.CanReply = p.Link.Can.Reply
		grant.CanApprove = p.Link.Can.Approve
		grant.CanCreate = p.Link.Can.Create
		grant.CreateAgentSyncIDs = slices.Clone(p.Link.CreateAgentSyncIDs)
		for _, person := range p.Link.People {
			grant.People = append(grant.People, extidentity.Person{
				ExternalID: person.ExternalID,
				Name:       person.Name,
				BoundAt:    person.BoundAt,
			})
		}
	}
	return grant, true
}

// PluginDisplayName 返回插件的展示名（用于 TurnOrigin）。
func (dp *daemonPlugins) PluginDisplayName(syncID string) string {
	if dp == nil || dp.snapshot == nil || strings.TrimSpace(syncID) == "" {
		return ""
	}
	p, ok := dp.snapshot.ResolvePlugin(strings.TrimSpace(syncID))
	if !ok {
		return ""
	}
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return strings.TrimSpace(p.Key)
}

// WasNotified 报告指定插件是否曾收到过该会话的事件通知。
func (dp *daemonPlugins) WasNotified(pluginSyncID, conversationID string) bool {
	return dp.wasNotified(pluginSyncID, conversationID)
}

// RedeemBind 兑换插件提交的 6 位绑定码。
func (dp *daemonPlugins) RedeemBind(pluginSyncID, code, externalID, name string) error {
	if dp == nil || dp.bindings == nil {
		return extidentity.ErrCodeInvalid
	}
	return dp.bindings.Redeem(pluginSyncID, code, externalID, name)
}

func (dp *daemonPlugins) deviceDisplayName() string {
	if dp == nil || dp.deviceName == nil {
		return ""
	}
	return strings.TrimSpace(dp.deviceName())
}

func (dp *daemonPlugins) memberDisplayName(syncID string) string {
	if dp == nil || dp.snapshot == nil || strings.TrimSpace(syncID) == "" {
		return ""
	}
	member, ok := dp.snapshot.ResolveMember(syncID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(member.Name)
}

// MarkPendingOpen 记录一条会话内待处理的原生工具权限或提问请求（用于断线补送过滤）。
func (dp *daemonPlugins) MarkPendingOpen(conversationID, requestID string) {
	if dp == nil || conversationID == "" || requestID == "" {
		return
	}
	dp.mu.Lock()
	if dp.nativePending[conversationID] == nil {
		dp.nativePending[conversationID] = make(map[string]struct{})
	}
	dp.nativePending[conversationID][requestID] = struct{}{}
	dp.mu.Unlock()
}

// MarkPendingClosed 标记一条待处理原生请求已解决。
func (dp *daemonPlugins) MarkPendingClosed(conversationID, requestID string) {
	if dp == nil || conversationID == "" || requestID == "" {
		return
	}
	dp.mu.Lock()
	if bucket := dp.nativePending[conversationID]; bucket != nil {
		delete(bucket, requestID)
		if len(bucket) == 0 {
			delete(dp.nativePending, conversationID)
		}
	}
	dp.mu.Unlock()
}

// ClearConversationPending 清除指定会话记录的全部待处理原生请求。
func (dp *daemonPlugins) ClearConversationPending(conversationID string) {
	if dp == nil || conversationID == "" {
		return
	}
	dp.mu.Lock()
	delete(dp.nativePending, conversationID)
	dp.mu.Unlock()
}

func (dp *daemonPlugins) isPendingOpen(conversationID, requestID string) bool {
	if dp.ctl != nil && dp.ctl.HasPendingApproval(conversationID, requestID) {
		return true
	}
	dp.mu.Lock()
	defer dp.mu.Unlock()
	_, ok := dp.nativePending[conversationID][requestID]
	return ok
}

// Close 停止事件发布器、全部插件连接与子进程以及远端中继拨号池。
func (dp *daemonPlugins) Close(ctx context.Context) error {
	if dp == nil {
		return nil
	}
	dp.mu.Lock()
	dp.closed = true
	dp.cancelAllFetchesLocked()
	dp.broadcastStateLocked()
	dp.mu.Unlock()

	dp.bgCancel()
	if dp.publisher != nil {
		dp.publisher.Close()
	}
	var hostErr error
	if dp.host != nil {
		hostErr = dp.host.Close(ctx)
	}
	if dp.relayDialer != nil {
		dp.relayDialer.Close()
	}
	dp.bgWG.Wait()
	return hostErr
}

func (dp *daemonPlugins) onHostChange(syncID string) {
	dp.mu.Lock()
	dp.broadcastStateLocked()
	dp.mu.Unlock()

	if dp.host.Status(syncID).State == pluginhost.StateReady {
		dp.publisher.Kick(syncID)
		dp.pushContextAsync(syncID)
		dp.pruneOldVersions(syncID)
	}
	dp.triggerFactsChanged()
}

// pruneOldVersions 在插件就绪后删掉它的旧版本目录;新版本还在取的时候不动(取到一半的
// 文件就在同一个目录下)。
func (dp *daemonPlugins) pruneOldVersions(syncID string) {
	dp.mu.Lock()
	fetched, ok := dp.fetched[syncID]
	_, fetching := dp.fetchTasks[syncID]
	running := dp.appliedDefs[syncID]
	dp.mu.Unlock()
	if !ok || fetching || fetched.Dir == "" || running.Dir != fetched.Dir {
		return
	}
	if err := dp.store.Prune(fetched.ID, filepath.Base(fetched.Dir)); err != nil {
		logger.Ctx(dp.bgCtx).Debug("daemon.plugins: prune old versions failed",
			zap.String("pluginSyncId", syncID), zap.Error(err))
	}
}

func (dp *daemonPlugins) pushContextAsync(syncID string) {
	dp.mu.Lock()
	if dp.closed {
		dp.mu.Unlock()
		return
	}
	dp.bgWG.Add(1)
	dp.mu.Unlock()
	go func() {
		defer dp.bgWG.Done()
		ctx, cancel := context.WithTimeout(dp.bgCtx, pluginevents.DefaultDeliverTimeout)
		defer cancel()
		if err := dp.inbox.PushContext(ctx, syncID); err != nil && dp.bgCtx.Err() == nil {
			logger.Ctx(ctx).Debug("daemon.plugins: push context failed",
				zap.String("pluginSyncId", syncID),
				zap.Error(err))
		}
	}()
}

func (dp *daemonPlugins) triggerFactsChanged() {
	if dp.onFactsChanged != nil {
		dp.onFactsChanged()
	}
}

func (dp *daemonPlugins) broadcastStateLocked() {
	close(dp.stateCh)
	dp.stateCh = make(chan struct{})
}

func (dp *daemonPlugins) currentSubscriptions() []pluginevents.Subscription {
	if dp.state == nil || !dp.state.IsLoggedIn() || dp.snapshot == nil {
		return nil
	}
	plugins, ok := dp.snapshot.Plugins()
	if !ok {
		return nil
	}
	return pluginSubscriptionsFromSnapshot(plugins)
}

func (dp *daemonPlugins) contextForPlugin(pluginSyncID string) (*pluginevents.Context, bool) {
	if dp.state == nil || !dp.state.IsLoggedIn() || dp.snapshot == nil {
		return nil, false
	}
	sp, ok := dp.resolvePluginWithOverlay(pluginSyncID)
	if !ok || !sp.Enabled {
		return nil, false
	}
	return pluginContextFromSnapshot(sp, dp.memberDisplayName), true
}

func (dp *daemonPlugins) persistAlways(ctx context.Context, syncID, tool string) error {
	if dp == nil || dp.accountWriter == nil {
		return ErrPluginAccountWriteUnsupported
	}
	if err := dp.accountWriter.SetToolAllow(ctx, syncID, tool); err != nil {
		return err
	}
	dp.mu.Lock()
	if dp.localToolAllows[syncID] == nil {
		dp.localToolAllows[syncID] = make(map[string]time.Time)
	}
	dp.localToolAllows[syncID][tool] = time.Now()
	dp.mu.Unlock()
	return nil
}

func (dp *daemonPlugins) addBoundPerson(ctx context.Context, syncID string, person extidentity.Person) error {
	if dp == nil || dp.accountWriter == nil {
		return ErrPluginAccountWriteUnsupported
	}
	boundAt := person.BoundAt
	if boundAt <= 0 {
		boundAt = time.Now().UnixMilli()
	}
	req := syncwire.PluginBindPersonRequest{
		ExternalID: person.ExternalID,
		Name:       person.Name,
		BoundAt:    boundAt,
	}
	if err := dp.accountWriter.AddBoundPerson(ctx, syncID, req); err != nil {
		return err
	}
	dp.mu.Lock()
	list := slices.DeleteFunc(dp.localBoundPeople[syncID], func(p localBoundPerson) bool {
		return p.person.ExternalID == req.ExternalID
	})
	list = append(list, localBoundPerson{person: syncwire.PluginBoundPerson(req), at: time.Now()})
	dp.localBoundPeople[syncID] = list
	dp.mu.Unlock()

	if dp.publisher != nil {
		dp.publisher.Kick(syncID)
	}
	if dp.host != nil && dp.host.Status(syncID).State == pluginhost.StateReady {
		dp.pushContextAsync(syncID)
	}
	return nil
}

func (dp *daemonPlugins) resolvePluginWithOverlay(syncID string) (syncwire.SnapshotPlugin, bool) {
	if dp == nil || dp.snapshot == nil {
		return syncwire.SnapshotPlugin{}, false
	}
	sp, ok := dp.snapshot.ResolvePlugin(syncID)
	if !ok {
		return syncwire.SnapshotPlugin{}, false
	}
	return dp.applyLocalOverlay(sp), true
}

// pruneLocalOverlayLocked 丢掉快照已经带上(或等得太久)的本机写回改动。收敛也会由取文件完成
// 触发,那时手里还是写回之前的快照,所以不能每次收敛都整个清空。
func (dp *daemonPlugins) pruneLocalOverlayLocked(snapshot []syncwire.SnapshotPlugin) {
	byID := make(map[string]syncwire.SnapshotPlugin, len(snapshot))
	for _, sp := range snapshot {
		byID[sp.SyncID] = sp
	}
	now := time.Now()
	for syncID, tools := range dp.localToolAllows {
		sp, ok := byID[syncID]
		for tool, at := range tools {
			if !ok || sp.ToolModes[tool] == "allow" || now.Sub(at) > localOverlayTTL {
				delete(tools, tool)
			}
		}
		if len(tools) == 0 {
			delete(dp.localToolAllows, syncID)
		}
	}
	for syncID, people := range dp.localBoundPeople {
		sp, ok := byID[syncID]
		kept := slices.DeleteFunc(people, func(p localBoundPerson) bool {
			if !ok || now.Sub(p.at) > localOverlayTTL {
				return true
			}
			return sp.Link != nil && slices.ContainsFunc(sp.Link.People, func(have syncwire.PluginBoundPerson) bool {
				return have.ExternalID == p.person.ExternalID && have.BoundAt >= p.person.BoundAt
			})
		})
		if len(kept) == 0 {
			delete(dp.localBoundPeople, syncID)
		} else {
			dp.localBoundPeople[syncID] = kept
		}
	}
}

func (dp *daemonPlugins) applyLocalOverlay(sp syncwire.SnapshotPlugin) syncwire.SnapshotPlugin {
	if dp == nil {
		return sp
	}
	dp.mu.Lock()
	allows := maps.Clone(dp.localToolAllows[sp.SyncID])
	people := slices.Clone(dp.localBoundPeople[sp.SyncID])
	dp.mu.Unlock()

	if len(allows) > 0 {
		modes := maps.Clone(sp.ToolModes)
		if modes == nil {
			modes = make(map[string]string, len(allows))
		}
		for tool := range allows {
			modes[tool] = "allow"
		}
		sp.ToolModes = modes
	}
	if len(people) > 0 {
		var link syncwire.PluginLink
		if sp.Link != nil {
			link = *sp.Link
			link.People = slices.Clone(sp.Link.People)
		}
		for _, local := range people {
			added := local.person
			replaced := false
			for i := range link.People {
				if link.People[i].ExternalID == added.ExternalID {
					link.People[i] = added
					replaced = true
					break
				}
			}
			if !replaced {
				link.People = append(link.People, added)
			}
		}
		sp.Link = &link
	}
	return sp
}

func (dp *daemonPlugins) deliverInboxToHost(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
	hostEvents, err := pluginEventsToHost(env.Events)
	if err != nil {
		return nil, err
	}
	var ctxRaw json.RawMessage
	if env.Context != nil {
		raw, merr := json.Marshal(env.Context)
		if merr != nil {
			return nil, merr
		}
		ctxRaw = raw
	}
	return dp.host.Deliver(ctx, pluginSyncID, pluginhost.EventBatch{
		Events:  hostEvents,
		Context: ctxRaw,
	})
}

func (dp *daemonPlugins) recordNotified(pluginSyncID, conversationID string) {
	if pluginSyncID == "" || conversationID == "" {
		return
	}
	dp.mu.Lock()
	if dp.notified == nil {
		dp.notified = newNotifiedLRU(maxNotifiedPairs)
	}
	dp.notified.record(notifiedPair{pluginSyncID: pluginSyncID, conversationID: conversationID})
	dp.mu.Unlock()
}

func (dp *daemonPlugins) notifiedCount() int {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	if dp.notified == nil {
		return 0
	}
	return dp.notified.len()
}

func (dp *daemonPlugins) wasNotified(pluginSyncID, conversationID string) bool {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	if dp.notified == nil {
		return false
	}
	return dp.notified.has(notifiedPair{pluginSyncID: pluginSyncID, conversationID: conversationID})
}

func isPinnedToOtherDevice(p syncwire.PluginPlacement, selfFP string) bool {
	if p.Mode != syncwire.PluginPlacementDevice {
		return false
	}
	fp := strings.TrimSpace(p.DeviceFingerprint)
	if fp == "" {
		return false
	}
	return selfFP == "" || fp != selfFP
}

func pluginLinkDigest(sp syncwire.SnapshotPlugin) string {
	type digestShape struct {
		Enabled   bool
		Placement syncwire.PluginPlacement
		Link      *syncwire.PluginLink
	}
	raw, _ := json.Marshal(digestShape{
		Enabled:   sp.Enabled,
		Placement: sp.Placement,
		Link:      sp.Link,
	})
	return string(raw)
}

// ── 端口适配器 ────────────────────────────────────────────────────────────────

type statePluginSecretStore struct {
	state    *state.State
	onChange func()
}

func (s *statePluginSecretStore) Get(syncID, key string) (string, bool, error) {
	if s.state == nil {
		return "", false, nil
	}
	v, ok := s.state.PluginSecret(syncID, key)
	return v, ok, nil
}

func (s *statePluginSecretStore) Set(syncID, key, value string) error {
	if s.state == nil {
		return errors.New("state unavailable")
	}
	if err := s.state.SetPluginSecret(syncID, key, value); err != nil {
		return err
	}
	if s.onChange != nil {
		s.onChange()
	}
	return nil
}

func (s *statePluginSecretStore) Delete(syncID, key string) error {
	if s.state == nil {
		return errors.New("state unavailable")
	}
	if err := s.state.DeletePluginSecret(syncID, key); err != nil {
		return err
	}
	if s.onChange != nil {
		s.onChange()
	}
	return nil
}

func (s *statePluginSecretStore) Keys(syncID string) []string {
	if s.state == nil {
		return nil
	}
	return s.state.PluginSecretKeys(syncID)
}

type daemonPluginIdentityIssuer struct {
	issuer     *extidentity.Issuer
	gatewayURL func() string
}

func (i *daemonPluginIdentityIssuer) Issue(syncID string) (pluginhost.IdentityLease, error) {
	sub := extidentity.Subject{Kind: extidentity.KindPlugin, ID: syncID}
	tok, err := i.issuer.Issue(sub)
	if err != nil {
		return pluginhost.IdentityLease{}, err
	}
	env := []string{agentruntime.CtlTokenEnv + "=" + tok}
	if i.gatewayURL != nil {
		if base := strings.TrimSpace(i.gatewayURL()); base != "" {
			env = append(env, agentruntime.CtlEndpointEnv+"="+base)
		}
	}
	return pluginhost.IdentityLease{
		Env:     env,
		Secrets: []string{tok},
		Revoke:  func() { i.issuer.Revoke(sub) },
	}, nil
}

type daemonPluginGrants struct {
	dp       *daemonPlugins
	state    *state.State
	snapshot pluginSnapshotSource
}

func (g *daemonPluginGrants) ListGranted(_ context.Context, agentSyncID string) ([]plugingate.PluginGrant, error) {
	if g.state == nil || !g.state.IsLoggedIn() || g.snapshot == nil || agentSyncID == "" {
		return nil, nil
	}
	plugins, ok := g.snapshot.Plugins()
	if !ok {
		return nil, nil
	}
	out := make([]plugingate.PluginGrant, 0, len(plugins))
	for _, sp := range plugins {
		if !syncwire.IsPluginGrantedToAgent(sp.AutoGrant, sp.AgentSyncIDs, sp.ExcludedAgentSyncIDs, agentSyncID) {
			continue
		}
		if g.dp != nil {
			sp = g.dp.applyLocalOverlay(sp)
		}
		out = append(out, snapshotToPluginGrant(sp))
	}
	return out, nil
}

func (g *daemonPluginGrants) Get(_ context.Context, syncID string) (plugingate.PluginGrant, bool, error) {
	if g.state == nil || !g.state.IsLoggedIn() || g.snapshot == nil {
		return plugingate.PluginGrant{}, false, nil
	}
	sp, ok := g.snapshot.ResolvePlugin(syncID)
	if !ok {
		return plugingate.PluginGrant{}, false, nil
	}
	if g.dp != nil {
		sp = g.dp.applyLocalOverlay(sp)
	}
	return snapshotToPluginGrant(sp), true, nil
}

// daemonSurfaces 给出账号里已启用的插件；同一项内容只由一个插件接管由 server 保证。
type daemonSurfaces struct {
	state    *state.State
	snapshot pluginSnapshotSource
}

func (s *daemonSurfaces) SurfacePlugins(context.Context) ([]plugingate.SurfacePlugin, error) {
	if s.state == nil || !s.state.IsLoggedIn() || s.snapshot == nil {
		return nil, nil
	}
	plugins, _ := s.snapshot.Plugins()
	out := make([]plugingate.SurfacePlugin, 0, len(plugins))
	for _, sp := range plugins {
		if sp.Enabled {
			out = append(out, plugingate.SurfacePlugin{SyncID: sp.SyncID, UI: sp.Manifest.UI})
		}
	}
	return out, nil
}

func snapshotPluginRevision(sp syncwire.SnapshotPlugin) string {
	ver := strings.TrimSpace(sp.Version)
	if commit := strings.TrimSpace(sp.Source.Commit); commit != "" {
		return ver + "@" + commit
	}
	if sum := strings.TrimSpace(sp.Source.SHA256); sum != "" {
		return ver + "@" + sum
	}
	return ver
}

func snapshotToPluginGrant(sp syncwire.SnapshotPlugin) plugingate.PluginGrant {
	return plugingate.PluginGrant{
		SyncID:               sp.SyncID,
		Key:                  sp.Key,
		Name:                 sp.Name,
		Icon:                 sp.Icon,
		Version:              snapshotPluginRevision(sp),
		Enabled:              sp.Enabled,
		Placement:            sp.Placement,
		ToolModes:            maps.Clone(sp.ToolModes),
		AgentSyncIDs:         slices.Clone(sp.AgentSyncIDs),
		AutoGrant:            sp.AutoGrant,
		ExcludedAgentSyncIDs: slices.Clone(sp.ExcludedAgentSyncIDs),
	}
}

type daemonPluginApprover struct {
	ctl *handlers.CtlSessions
}

func (a *daemonPluginApprover) Ask(ctx context.Context, req plugingate.ApprovalRequest) (agenttool.Decision, error) {
	if a.ctl == nil {
		return agenttool.Decision{}, errors.New("ctl sessions unavailable")
	}
	return a.ctl.RequestPluginApproval(ctx, req.Session.ConversationID, req.Request)
}

type daemonPluginPersist struct {
	dp *daemonPlugins
}

func (p *daemonPluginPersist) Always(ctx context.Context, syncID, tool string) error {
	if p == nil || p.dp == nil {
		return ErrPluginAccountWriteUnsupported
	}
	return p.dp.persistAlways(ctx, syncID, tool)
}

type daemonBindPersister struct {
	dp *daemonPlugins
}

func (p *daemonBindPersister) AddBoundPerson(ctx context.Context, syncID string, person extidentity.Person) error {
	if p == nil || p.dp == nil {
		return ErrPluginAccountWriteUnsupported
	}
	return p.dp.addBoundPerson(ctx, syncID, person)
}

type daemonPluginPages struct {
	ctl *handlers.CtlSessions
}

func (p *daemonPluginPages) Emit(ctx context.Context, page plugingate.PagePayload) error {
	if p.ctl == nil {
		return nil
	}
	return p.ctl.AppendPluginPage(ctx, page.Session.ConversationID, transcriptblocks.PluginPageBlock{
		PluginSyncID:  page.PluginSyncID,
		PluginName:    page.PluginName,
		PluginIcon:    page.PluginIcon,
		PluginVersion: page.PluginVersion,
		Tool:          page.Tool,
		CallID:        page.CallID,
		HTML:          page.HTML,
		ResultJSON:    page.ResultJSON,
		Domains:       page.Domains,
	})
}

type daemonSessionLookup struct {
	db *gorm.DB
}

func (l *daemonSessionLookup) LookupSession(ctx context.Context, conversationID string) (plugingate.Session, bool, error) {
	if l.db == nil || strings.TrimSpace(conversationID) == "" {
		return plugingate.Session{}, false, nil
	}
	ctx = dbpkg.WithContextDB(ctx, l.db)
	row, err := session_repo.Session().FindByConversation(ctx, conversationID)
	if err != nil || row == nil {
		return plugingate.Session{}, false, err
	}
	return plugingate.Session{
		AgentSyncID:        row.AgentSyncID,
		AgentID:            row.AgentID,
		SessionID:          row.ID,
		ConversationID:     row.ConversationID,
		BackendSupportsMCP: true,
	}, true, nil
}

type daemonPluginDefStore struct {
	dp       *daemonPlugins
	state    *state.State
	snapshot pluginSnapshotSource
}

func (s *daemonPluginDefStore) LookupPlugin(_ context.Context, syncID string) (*pluginrpc.PluginDefinition, bool, error) {
	if s.state == nil || !s.state.IsLoggedIn() || s.snapshot == nil {
		return nil, false, nil
	}
	sp, ok := s.snapshot.ResolvePlugin(syncID)
	if !ok {
		return nil, false, nil
	}
	if s.dp != nil {
		sp = s.dp.applyLocalOverlay(sp)
	}
	return &pluginrpc.PluginDefinition{
		SyncID:               sp.SyncID,
		Key:                  sp.Key,
		Enabled:              sp.Enabled,
		Placement:            sp.Placement,
		Manifest:             sp.Manifest,
		ToolModes:            maps.Clone(sp.ToolModes),
		AgentSyncIDs:         slices.Clone(sp.AgentSyncIDs),
		AutoGrant:            sp.AutoGrant,
		ExcludedAgentSyncIDs: slices.Clone(sp.ExcludedAgentSyncIDs),
	}, true, nil
}

// daemonCallOpener 把别的设备打开的调用交给本机闸门。插件自带页面先按落盘转录里的 plugin_page 块校验
// call_id 归属，确保重启后内存 gate 不认识旧 call_id 时依然能准确验明产出插件并拒绝伪造/错配。
type daemonCallOpener struct {
	db   *gorm.DB
	gate *plugingate.Gate
}

func (c *daemonCallOpener) OpenCall(ctx context.Context, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	if req.Page != nil {
		ownerSyncID, ownerVersion, found, err := lookupStoredPluginPageOwner(ctx, c.db, req.ConversationID, req.Page.CallID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, pluginrpc.ErrInvalidParams.WithMessage("unknown plugin page call_id")
		}
		if ownerSyncID != req.PluginSyncID {
			return nil, pluginrpc.ErrInvalidParams.WithMessage("plugin_sync_id does not match stored plugin_page owner")
		}
		c.gate.RegisterPageCallWithVersion(req.ConversationID, req.Page.CallID, ownerSyncID, ownerVersion)
	}
	return c.gate.OpenCall(ctx, req)
}

func lookupStoredPluginPageOwner(ctx context.Context, gormDB *gorm.DB, conversationID, callID string) (string, string, bool, error) {
	if gormDB == nil || strings.TrimSpace(conversationID) == "" || strings.TrimSpace(callID) == "" {
		return "", "", false, nil
	}
	ctx = dbpkg.WithContextDB(ctx, gormDB)
	localID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || localID == 0 {
		return "", "", false, err
	}
	msgs, err := transcript_repo.Message().ListMeta(ctx, localID)
	if err != nil || len(msgs) == 0 {
		return "", "", false, err
	}
	if err := transcript_repo.Message().FillBlocksByType(ctx, msgs, []string{(transcriptblocks.PluginPageBlock{}).Type()}); err != nil {
		return "", "", false, err
	}
	for _, msg := range msgs {
		blks, berr := msg.GetBlocks()
		if berr != nil {
			continue
		}
		for _, blk := range blks {
			switch p := blk.(type) {
			case transcriptblocks.PluginPageBlock:
				if p.CallID == callID {
					return p.PluginSyncID, p.PluginVersion, true, nil
				}
			case *transcriptblocks.PluginPageBlock:
				if p != nil && p.CallID == callID {
					return p.PluginSyncID, p.PluginVersion, true, nil
				}
			}
		}
	}
	return "", "", false, nil
}

type daemonEventAcceptor struct {
	inbox *pluginevents.Inbox
}

func (a *daemonEventAcceptor) Accept(ctx context.Context, pluginSyncID string, events []pluginhost.Event) ([]string, error) {
	mapped, err := pluginEventsFromHost(events)
	if err != nil {
		return nil, err
	}
	return a.inbox.Accept(ctx, pluginSyncID, mapped)
}

// daemonPluginHostRPC 包装 pluginhost.Host：Retry 在存在取文件失败时先重拉快照来源再重连。
type daemonPluginHostRPC struct {
	dp *daemonPlugins
}

func (h *daemonPluginHostRPC) Status(syncID string) pluginhost.Status {
	st := h.dp.host.Status(syncID)
	h.dp.mu.Lock()
	ferr := h.dp.fetchErrors[syncID]
	task := h.dp.fetchTasks[syncID]
	fetching := task != nil && task.inFlight
	var taskSnap syncwire.SnapshotPlugin
	if task != nil {
		taskSnap = task.snapshot
	}
	h.dp.mu.Unlock()
	if st.SyncID == "" && task != nil {
		st.SyncID = taskSnap.SyncID
		st.Key = taskSnap.Key
		st.Version = taskSnap.Version
	}
	if ferr != nil {
		var missingRT pluginstore.ErrMissingRuntime
		if errors.As(ferr, &missingRT) {
			st.State = pluginhost.StateMissingRuntime
		} else if st.State != pluginhost.StateReady {
			st.State = pluginhost.StateFailed
		}
		st.Reason = ferr.Error()
	} else if fetching && st.State == "" {
		st.State = pluginhost.StateStopped
		st.Reason = "starting"
	}
	return st
}

func (h *daemonPluginHostRPC) Retry(ctx context.Context, syncID string) pluginhost.Status {
	if h.dp.retryFetchNow(syncID) {
		h.dp.triggerFactsChanged()
		return h.Status(syncID)
	}
	h.dp.mu.Lock()
	hadFetchErr := h.dp.fetchErrors[syncID] != nil
	h.dp.mu.Unlock()
	if hadFetchErr {
		h.dp.ReconcileSnapshot(ctx)
	}
	st := h.dp.host.Retry(ctx, syncID)
	h.dp.triggerFactsChanged()
	return st
}

func (h *daemonPluginHostRPC) Log(syncID string) string {
	return h.dp.host.Log(syncID)
}

func (h *daemonPluginHostRPC) OAuthStart(ctx context.Context, syncID, redirectURI string) (string, string, time.Time, error) {
	return h.dp.host.OAuthStart(ctx, syncID, redirectURI)
}

func (h *daemonPluginHostRPC) OAuthFinish(ctx context.Context, syncID, state, code, errText string) (pluginhost.Status, error) {
	st, err := h.dp.host.OAuthFinish(ctx, syncID, state, code, errText)
	if err == nil {
		h.dp.triggerFactsChanged()
	}
	return st, err
}

func (h *daemonPluginHostRPC) Call(ctx context.Context, syncID, tool string, args json.RawMessage) (*pluginhost.Result, error) {
	return h.dp.host.Call(ctx, syncID, tool, args)
}

func (h *daemonPluginHostRPC) ReadResource(ctx context.Context, syncID, uri string) (*pluginhost.PageResource, error) {
	return h.dp.host.ReadResource(ctx, syncID, uri)
}

func (h *daemonPluginHostRPC) Deliver(ctx context.Context, syncID string, batch pluginhost.EventBatch) ([]string, error) {
	return h.dp.host.Deliver(ctx, syncID, batch)
}
