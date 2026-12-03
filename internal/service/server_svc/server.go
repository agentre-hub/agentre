package server_svc

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/daemon/relaytransport"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ServerSvc 桌面端接入 Hub 的服务接口。
type ServerSvc interface {
	GetState(ctx context.Context) (*server_state_entity.ServerState, error)
	StartLogin(ctx context.Context, serverURL string) (*StartLoginResult, error)
	PollLoginToken(ctx context.Context, deviceCode string) (bool, error)
	CancelLogin(ctx context.Context) error
	ListDevices(ctx context.Context) ([]Device, error)
	Logout(ctx context.Context) error
	Refresh(ctx context.Context) error
	// RefreshWithBackoff 是开机热身用的刷新：服务端够不着时保留登录态、标记离线
	// 并退避重试；只有服务端明确拒绝凭据才清掉本地登录。会一直跑到成功/被拒/登出/
	// ctx 结束，调用方自己决定是否放进 goroutine。
	RefreshWithBackoff(ctx context.Context)
	// Offline 报告服务端此刻够不着（退避重试进行中）。
	Offline() bool
	ClearLogin(ctx context.Context) error
	// CheckURL validates that the given Server URL is reachable + healthy without
	// affecting the singleton service's state. Returns the hub-reported product
	// version; a different (or missing) sync contract version is an error.
	CheckURL(ctx context.Context, serverURL string) (string, error)
	// SyncVersionMismatch 交回当前 server 连接记着的同步契约版本不一致（没有则为 nil）。
	SyncVersionMismatch() *syncwire.VersionMismatch
	// CheckSyncVersion 用 healthz 重新核对当前连接的同步契约版本：一致时清掉暂停并
	// 返回 nil；仍不一致返回最新版本；healthz 够不着时返回网络错误且保留暂停。
	CheckSyncVersion(ctx context.Context) (*syncwire.VersionMismatch, error)
	SetEmitter(emit func(any))
	// AccessToken returns the current hub access token (empty when not logged in).
	// Consumed by the relay dial to authenticate /v1/relay/client.
	AccessToken() string
	// NewInboundHubLink creates the desktop's one relay-registration transport.
	// The peer package layers its session-level adapter on top of this link.
	NewInboundHubLink(ctx context.Context) (*relaytransport.HubLink, error)
	// DialDaemonRelay connects to the given daemon through the account relay,
	// presenting peerFingerprint (the desktop's own device fingerprint) to
	// auth.account — the same identity the LAN path presents (R5/R6).
	DialDaemonRelay(ctx context.Context, daemonFingerprint devicefp.Carrier, peerFingerprint devicefp.Initiator) (client.ProtobufConnection, error)
	// DialDesktopRelay connects to a desktop App through the account relay. A
	// registered desktop with no live App maps to ErrDesktopAppNotRunning,
	// distinct from the existing agentred offline result.
	DialDesktopRelay(ctx context.Context, desktopFingerprint devicefp.Carrier, peerFingerprint devicefp.Initiator) (client.ProtobufConnection, error)
	// SyncPush 上行一批本地改动；超窗口设备返回 internal/pkg/syncwire.ErrResyncRequired（R6a）。
	SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error)
	// SyncPull 按版本游标增量下行；cursor = 0 拉全量快照。
	SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error)
	// ReportLocalPaths 上报本机路径整份快照（R16）。
	ReportLocalPaths(ctx context.Context, items []syncwire.LocalPathItem) error
	// PutAvatar 把本机持有的头像正文按内容哈希推给对端（R16a）。
	PutAvatar(ctx context.Context, contentHash, contentType, content string) error
	// GetAvatar 取一份尚未持有的头像正文（R16a）。
	GetAvatar(ctx context.Context, contentHash string) (content, contentType string, err error)
	// IntrospectCredential 问 agentre-server 一枚凭据是否属于本机当前登录的账号
	// (H1,桌面端入站侧)。成功缓存 60 秒、失败不缓存、server 够不着答
	// auth.ErrAccountServerUnreachable —— 全部由 auth.Introspector 承担;这个方法
	// 只把它接到本机自己的 server 地址、access token 与一次性刷新上(internal/peer
	// 的 auth.account 消费它)。
	IntrospectCredential(ctx context.Context, token string) (auth.Introspection, error)
	// DeleteSavedSession 请 server 删掉账号里的这条对话并让执行端也删，交回执行端那一份
	// 的去向（MachineStatusDeleted / MachineStatusPending）。machineFingerprint 是执行端
	// （本机执行为空）。未登录交回 ErrNotLoggedIn，不发请求。
	DeleteSavedSession(ctx context.Context, conversationID, machineFingerprint string) (machineStatus string, err error)
}

var defaultSvc ServerSvc

// Hub 返回默认实现单例。
func Server() ServerSvc { return defaultSvc }

// SetDefault 由 bootstrap 注入实现。
func SetDefault(s ServerSvc) { defaultSvc = s }

// service 是 ServerSvc 的具体实现。
type service struct {
	mu            sync.Mutex
	client        *serverClient
	loginInFlight bool
	offline       bool      // 服务端够不着；由 markOffline/markOnline 翻转
	emitState     func(any) // 由 bootstrap 注入的 Wails 事件发射器；测试时可为 nil
	// sleepFn 是退避等待，单测注入假等待用；返回 false 表示 ctx 结束、别再试了。
	sleepFn func(ctx context.Context, d time.Duration) bool
	// relay 是这台桌面端唯一的常驻中继客户端连接（决策 13），懒创建，见 relayclient.go
	// 的 ensureRelay。受 s.mu 保护，与 client / loginInFlight / emitState 同一把锁。
	relay *residentRelay
	// refreshMu 单独护着刷新的单飞状态（refresh.go）：refresh_token 是一次性的，
	// 同一时刻放两条刷新出去，必然有一条拿着已被消费的旧票根去撞服务端的重放检测。
	// 它不能与 s.mu 合并 —— 刷新期间要调用 getClient()/SetAccessToken，那些走 s.mu。
	refreshMu sync.Mutex
	// refreshInFlight 是此刻正在跑的那条刷新；并发调用方等它的结果而不是各自再发一次。
	refreshInFlight *refreshFlight
	// refreshGen 每成功刷新一次 +1。调用方发请求前取一次，撞 401 后拿它比对：
	// 代次变了就说明别人已经把凭据续上了，直接用新的重试，别再刷一次。
	refreshGen uint64
	// agrctlMu 串行化桌面代签与回收（agrctl_peer.go）；agrctlEpoch 在每次回收时 +1，
	// 让排队中 / 铸造中的代签发现桌面已退出而自行作废。
	agrctlMu    sync.Mutex
	agrctlEpoch atomic.Uint64
	// introspectOnce/introspector 懒建这台桌面端唯一的 auth.Introspector 实例
	// (introspect.go 的 accountIntrospector)。必须只建一份：H2 的 60 秒成功缓存
	// 挂在实例内部，每次调用都新建就等于从不命中缓存。
	introspectOnce sync.Once
	introspector   *auth.Introspector
}

// New 构造一个 service。client + emit 由 bootstrap 装配。
func New(client *serverClient, emit func(any)) ServerSvc {
	s := &service{client: client, emitState: emit, sleepFn: waitOrDone}
	s.bindVersionObserver(client)
	return s
}

// Refresh exposes the package-private refresh() for callers like remote_device_svc's
// ConnPool (AccountCredentialPort), which retries a rejected account credential once.
func (s *service) Refresh(ctx context.Context) error { return s.refresh(ctx) }

// SetEmitter swaps the Wails event emitter at runtime. Called from App.Startup
// once the wails context exists; safe to call before any concurrent reader.
func (s *service) SetEmitter(emit func(any)) {
	s.mu.Lock()
	s.emitState = emit
	s.mu.Unlock()
}

// emit safely invokes the registered Wails event emitter, if any.
// Reads s.emitState under the same mutex SetEmitter uses to write it.
func (s *service) emit(payload any) {
	s.mu.Lock()
	fn := s.emitState
	s.mu.Unlock()
	if fn != nil {
		fn(payload)
	}
}

// getClient returns the current serverClient under the mutex.
// client field is protected by s.mu (shared with loginInFlight + emitState).
func (s *service) getClient() *serverClient {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// setClient atomically replaces the serverClient under the mutex.
func (s *service) setClient(c *serverClient) {
	s.mu.Lock()
	s.client = c
	s.mu.Unlock()
	s.bindVersionObserver(c)
}

// dropConnection 在登出时换上一条同地址、没有凭据的新连接。access token 与版本暂停都跟着
// 旧连接走：还在路上的请求迟到的结果只会落在旧连接上。
func (s *service) dropConnection() {
	s.setClient(NewHTTPClient(s.getClient().baseURL, ""))
}

// bindVersionObserver 把版本状态变化接到界面事件上。回调只在这一条连接仍是当前连接
// 时生效：旧连接迟到的 426 / healthz 结果因此改不到新连接，也不会把旧服务器的版本
// 显示到新登录的账号下。
func (s *service) bindVersionObserver(c *serverClient) {
	if c == nil {
		return
	}
	c.setVersionObserver(func(changed *serverClient, mismatch *syncwire.VersionMismatch) {
		if s.getClient() != changed {
			return
		}
		if mismatch == nil {
			s.emit(map[string]any{"kind": "sync_version_ok"})
			return
		}
		s.emit(map[string]any{"kind": "sync_version_mismatch", "mismatch": *mismatch})
	})
}

// SyncVersionMismatch 见 ServerSvc。
func (s *service) SyncVersionMismatch() *syncwire.VersionMismatch {
	c := s.getClient()
	if c == nil {
		return nil
	}
	return c.VersionMismatch()
}

// CheckSyncVersion 见 ServerSvc。
func (s *service) CheckSyncVersion(ctx context.Context) (*syncwire.VersionMismatch, error) {
	c := s.getClient()
	if c == nil {
		return nil, ErrNotLoggedIn
	}
	return c.checkSyncVersion(ctx)
}

// GetState, ListDevices, and Logout are implemented in state.go, devices.go, and logout.go.
