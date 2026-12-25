package remote_device_svc

//go:generate mockgen -source conn_pool.go -destination mock_remote_device_svc/mock_conn_pool.go

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/deviceidentity"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// ErrPoolClosed 在 Pool.Close 之后调 Borrow 返回。生产路径只在 bootstrap
// shutdown 后才会出现,正常调用方记 warn 即可。
var ErrPoolClosed = errors.New("conn pool closed")

// ErrDeviceNotFound 在 repo 拿不到 device row 时返回。上层(engine_profile_svc
// / chat_svc 等)拿到后通常映射成自己的 i18n 错误码。
var ErrDeviceNotFound = errors.New("remote device not found")

// ErrDeviceUnauthorized 在 keychain 缺 token / device fingerprint,或 daemon
// 拒绝鉴权时返回。
var ErrDeviceUnauthorized = errors.New("remote device unauthorized")

// MapBorrowErr 把 Borrow 借不出连接的原因翻成调用方域的 i18n 码。
//
// 「设备已解除配对」与「凭据失效」各有各的出路,必须与「那台机器此刻够不着」分开说
// (后者过会儿可能就回来了);其余一切原因交给调用方给的兜底码 —— 那些原因归调用方
// 的视图去解释,编一个更具体的码比不给码更糟。
//
// 兜底码是参数,因为它是三个域(工作区文件、端口转发、远端文件)唯一真正的差异:三个域
// 翻的是同一个池的同一组哨兵,各抄一份 switch 的话单边一改就分叉。
func MapBorrowErr(ctx context.Context, err error, offlineCode int) error {
	switch {
	case errors.Is(err, ErrDeviceNotFound):
		return i18n.NewError(ctx, code.RemoteDeviceNotFound)
	case errors.Is(err, ErrDeviceUnauthorized):
		return i18n.NewError(ctx, code.RemoteDeviceUnauthorized)
	}
	return i18n.NewError(ctx, offlineCode)
}

// ConnPool 给上层(chat_svc / engine_profile_svc)提供 device-shared 的已鉴权
// daemon 连接。并发安全;Borrow 与 Lease.Release 可在任意 goroutine 调用。
//
// 与 remote_device_watcher_svc 并存,但**不共享 WS** —— watcher 的 WS 只跑
// health.ping,Pool 的 WS 只跑业务 RPC。详见 spec §0 Q12。
type ConnPool interface {
	Borrow(ctx context.Context, deviceID int64) (Lease, error)
	Close() error
}

// DeviceOnlineSink 是 ConnPool 的可选能力:设备监视报告的在线/离线信号经它告诉池子。
type DeviceOnlineSink interface {
	SetDeviceOnline(deviceID int64, online bool)
}

// defaultDialTimeout 是一次冷拨号的期限,与设备监视的 DialTimeout 一致。
const defaultDialTimeout = 15 * time.Second

// Lease 一次借用的句柄。语义:
//   - Client() 在 Release 前永远非 nil 且可用(底层若已 Close 则 Call 会返
//     net.ErrClosed 等错误,调用方据此重新 Borrow)。
//   - Closed() 在 entry 失效(daemon drop / idle 超时 / Pool.Close)时关闭。
//     chat_svc 用它桥接 *remote.Runtime 失效。
//   - Release() 幂等。
type Lease interface {
	Client() client.ProtobufConnection
	// SelfUpdate 触发远程一键升级 RPC(spec「远程一键升级」)。应答只回受理结果:
	// 受理之后 daemon 会重启,这条连接大概率立刻失效,调用方不应该在这次调用里
	// 依赖 lease 还能继续用。
	SelfUpdate(context.Context, *agentrewire.AgentredSelfUpdateRequest) (*agentrewire.AgentredSelfUpdateResponse, error)
	Closed() <-chan struct{}
	Release()
}

// Option 用于 NewConnPool 的可选配置。
type Option func(*pool)

// WithIdleTimeout 覆盖 refcount=0 后到 entry evict 的等待时长。生产 30s,
// 测试用 50ms / 0(立即 evict)。默认 30s。
func WithIdleTimeout(d time.Duration) Option {
	return func(p *pool) { p.idleTimeout = d }
}

// WithDialTimeout 覆盖一次冷拨号的期限。默认 defaultDialTimeout。
func WithDialTimeout(d time.Duration) Option {
	return func(p *pool) { p.dialTimeout = d }
}

// withIdleAfterFunc 替换空闲计时器的来源,只给单测用手动时钟(见 export_test.go)。
func withIdleAfterFunc(fn func(time.Duration, func()) idleTimer) Option {
	return func(p *pool) { p.afterFunc = fn }
}

// WithRelayDial 注入账号中转拨号端口。注入后 Borrow 会并发发起直连与中转两条
// 尝试、先到者胜（R6），任一路径不可用不构成失败；未注入时保持纯 LAN 行为。
func WithRelayDial(relay RelayDialPort) Option {
	return func(p *pool) { p.relay = relay }
}

// WithAccountCredential 注入账号凭据来源。注入后，本机对目标 daemon 没有配对时
// 直连改出示账号凭据（auth.account）；未注入或未登录时保持既有行为。
func WithAccountCredential(credentials AccountCredentialPort) Option {
	return func(p *pool) { p.credentials = credentials }
}

// WithAccountDirectRecorder 注入账号握手下发内容的落地端口（D3/D4,task 9）。
// 生产装配不必调它——New() 拿到已构造的 pool 后会把 service 自己接进去（见
// impl.go）；这里导出主要给 pool 自身的单测直接构造一个假记录器。
func WithAccountDirectRecorder(r AccountDirectRecorderPort) Option {
	return func(p *pool) { p.recorder = r }
}

// NewConnPool 构造一个生产 ConnPool。
//   - repo: 查 device row(URL / TLS / fingerprint)
//   - kc:   读 keychain 的 token + device fingerprint(用本包窄接口 KeychainPort)
//   - dial: 真正打 ws + auth.connect 的端口(生产 NewDaemonDial(),测试 mock)
func NewConnPool(
	repo remote_device_repo.PairedAgentredRepo,
	kc KeychainPort,
	dial DaemonDialPort,
	opts ...Option,
) ConnPool {
	p := &pool{
		repo:        repo,
		kc:          kc,
		dial:        dial,
		idleTimeout: 30 * time.Second,
		dialTimeout: defaultDialTimeout,
		afterFunc:   realAfterFunc,
		entries:     map[int64]*entry{},
		flights:     map[int64]*dialFlight{},
		online:      map[int64]struct{}{},
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

// ── 实现 ─────────────────────────────────────────────────────────────────

type pool struct {
	repo        remote_device_repo.PairedAgentredRepo
	kc          KeychainPort
	dial        DaemonDialPort
	relay       RelayDialPort             // 可空:未注入时 Borrow 纯 LAN
	credentials AccountCredentialPort     // 可空:未注入时直连只认配对令牌
	recorder    AccountDirectRecorderPort // 可空:未注入时账号握手下发内容不落地（task 9）
	idleTimeout time.Duration
	dialTimeout time.Duration
	afterFunc   func(time.Duration, func()) idleTimer

	// refreshMu 让「换一张账号凭据」在这个池子里单飞，见 retryWithFreshCredential。
	refreshMu sync.Mutex

	mu      sync.Mutex
	entries map[int64]*entry
	flights map[int64]*dialFlight // 正在进行的冷拨号,同一台设备至多一次(见 Borrow)
	online  map[int64]struct{}    // 设备监视报告在线的设备,池连接保温(SetDeviceOnline)
	closed  bool
}

// setAccountDirectRecorder 供 impl.go 的 New() 在拿到已构造的 pool 后把 service
// 自己接进去用:bootstrap.InitRemoteDevice 里 pool 先于 service 构造完成
// （NewConnPool 在 New 之前调用），落地端口偏偏就是 service 自己——用一次性类型
// 断言接进去，不必改动 bootstrap 的构造顺序，也不必新增导出 setter。
func (p *pool) setAccountDirectRecorder(r AccountDirectRecorderPort) {
	p.recorder = r
}

// accountDirectDeliverer 是 client.ProtobufConnection 的一个可选接口:一条连接
// 若是由 auth.account 握手产生（direct 路径的 client.ProtobufClient、relay 路径
// server_svc 的 relayChannelConn 都实现它），就能原样交出应答里的自动直连下发内容
// （D3）。LAN 配对的 auth.connect 连接、单测里的普通假连接都不实现它——类型断言
// 失败时 recordAccountDirect 直接跳过，不必让 client.ProtobufConnection 这个到处
// 都有实现者的接口多长一个方法（见该接口自己的注释:测试假连接、watcher 的探活
// 连接等广泛实现者都不该被迫跟着长出这个方法）。
type accountDirectDeliverer interface {
	AccountDirectDelivery() (urls []string, certPEM, credential string, ok bool)
}

// idleTimer 是 entry 空闲计时器的窄接口:生产是 *time.Timer,单测换成手动时钟。
type idleTimer interface{ Stop() bool }

func realAfterFunc(d time.Duration, f func()) idleTimer { return time.AfterFunc(d, f) }

// pooledClient 是 entry.client 的窄接口,允许 internal test 用 fake 替身。
// 生产路径 = *client.Client(已实现 DaemonClientPort,即 pooledClient)。
type pooledClient interface {
	client.ProtobufConnection
}

// entry 单 device 的活连接 + refcount。
type entry struct {
	deviceID int64
	client   pooledClient  // raw; only pool 自己调 Close
	closedCh chan struct{} // entry 失效时关闭(once)

	mu        sync.Mutex
	refcount  int
	idleTimer idleTimer
	evicted   bool // markDone 用,防多关 closedCh
}

// lease Pool.Borrow 返回的具体类型。
type lease struct {
	e           *entry
	pool        *pool
	releaseOnce sync.Once
}

func (l *lease) Client() client.ProtobufConnection {
	return noopCloseClient{ProtobufConnection: l.e.client}
}
func (l *lease) SelfUpdate(ctx context.Context, request *agentrewire.AgentredSelfUpdateRequest) (*agentrewire.AgentredSelfUpdateResponse, error) {
	return wirecall.AgentredSelfUpdate(ctx, l.e.client, request)
}
func (l *lease) Closed() <-chan struct{} { return l.e.closedCh }
func (l *lease) Release() {
	l.releaseOnce.Do(func() { l.pool.releaseEntry(l.e) })
}

// noopCloseClient wraps a DaemonClientPort and turns Close into a no-op.
// 防止 lease 持有者(尤其 *remote.Runtime.Close())把池子里的 conn 关掉。
// 只有 Pool 自己持有 raw *client.Client。
type noopCloseClient struct {
	client.ProtobufConnection
}

func (noopCloseClient) Close() error { return nil }

// DirectRoute reports whether the pooled connection is dialed straight to the
// agentred (LAN) rather than a channel through the account relay. It is
// forwarded explicitly because an embedded interface hides optional methods.
func (c noopCloseClient) DirectRoute() bool {
	routed, ok := c.ProtobufConnection.(interface{ DirectRoute() bool })
	return ok && routed.DirectRoute()
}

// HostRunID forwards which process answered the handshake ("" when the
// underlying connection does not know), for the same reason as DirectRoute.
func (c noopCloseClient) HostRunID() string {
	if host, ok := c.ProtobufConnection.(interface{ HostRunID() string }); ok {
		return host.HostRunID()
	}
	return ""
}

// acquire 在 p.mu 已持有时被调。同时取消 idleTimer。
func (e *entry) acquire() {
	e.mu.Lock()
	e.refcount++
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
	e.mu.Unlock()
}

// isEvicted true 表示 closedCh 已关。
func (e *entry) isEvicted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.evicted
}

// ── pool 方法 ────────────────────────────────────────────────────────────

func (p *pool) Borrow(ctx context.Context, deviceID int64) (Lease, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolClosed
	}
	if e, ok := p.entries[deviceID]; ok && !e.isEvicted() {
		e.acquire()
		p.mu.Unlock()
		return &lease{e: e, pool: p}, nil
	}
	// 冷拨号按设备单飞:同一台设备并发到来的冷借用共用这一次拨号。快路径与加入拨号在
	// 同一把锁下判,拨号收场也在这把锁下把 entry 登记进去,所以一次借用要么看到 entry、
	// 要么看到正在进行的拨号,同一台设备不会同时有两次冷拨号。
	f, ok := p.flights[deviceID]
	if ok {
		f.waiters++
	} else {
		f = &dialFlight{done: make(chan struct{}), waiters: 1}
		if p.flights == nil {
			p.flights = map[int64]*dialFlight{}
		}
		p.flights[deviceID] = f
		// 拨号脱离调用方的取消(只保留 ctx 携带的值):领头的那次借用被取消,不能连累
		// 正等着同一次拨号的其它借用。拨号自己的期限由 openTarget 的 dialTimeout 兜住。
		go p.runFlight(context.WithoutCancel(ctx), deviceID, f)
	}
	p.mu.Unlock()

	select {
	case <-f.done:
		if f.err != nil {
			return nil, f.err
		}
		return &lease{e: f.entry, pool: p}, nil
	case <-ctx.Done():
		p.mu.Lock()
		select {
		case <-f.done:
			// 拨号恰好已经收场,这次借用那一份已经计进 refcount:原样还回去。
			p.mu.Unlock()
			if f.err == nil {
				(&lease{e: f.entry, pool: p}).Release()
			}
		default:
			f.waiters--
			p.mu.Unlock()
		}
		return nil, ctx.Err()
	}
}

// dialFlight 是同一台设备正在进行的一次冷拨号。waiters 是仍在等它的借用数(p.mu 保护):
// 拨号收场时 entry 的 refcount 直接记成 waiters,每个等到结果的借用拿走一份,中途被取消
// 的借用在收场前自己从 waiters 里退出。
type dialFlight struct {
	done    chan struct{}
	waiters int
	entry   *entry
	err     error
}

// runFlight 执行一次冷拨号,收场时在 p.mu 下把结果登记成 entry 并唤醒全部等待者。
func (p *pool) runFlight(ctx context.Context, deviceID int64, f *dialFlight) {
	c, err := p.dialDevice(ctx, deviceID)

	p.mu.Lock()
	defer p.mu.Unlock()
	defer close(f.done)
	delete(p.flights, deviceID)
	if err != nil {
		f.err = err
		return
	}
	if p.closed {
		_ = c.Close()
		f.err = ErrPoolClosed
		return
	}
	e := &entry{
		deviceID: deviceID,
		client:   c,
		closedCh: make(chan struct{}),
		refcount: f.waiters,
	}
	if _, online := p.online[deviceID]; e.refcount == 0 && !online {
		// 等着的借用全被取消了:连接照常进入空闲回收,而不是没人持有也永不回收。
		p.armIdle(e)
	}
	p.entries[deviceID] = e
	f.entry = e
	go p.watchClient(e)
	logger.Ctx(ctx).Info("conn pool: new entry, dialed daemon",
		zap.Int64("deviceID", deviceID), zap.Int("waiters", f.waiters))
}

// dialDevice 解析设备行与凭据并拨通 daemon。
func (p *pool) dialDevice(ctx context.Context, deviceID int64) (client.ProtobufConnection, error) {
	row, err := p.repo.Get(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrDeviceNotFound
	}
	token, err := p.kc.Get(keychainAccountForToken(deviceID))
	if err != nil {
		// 读不到配对令牌不再直接判死:账号凭据(若有)仍可能连上这台 daemon。
		logger.Ctx(ctx).Warn("conn pool: pairing token unreadable",
			zap.Int64("deviceID", deviceID), zap.Error(err))
		token = ""
	}
	fp, err := p.kc.Get(deviceidentity.KeychainAccount)
	if err != nil || fp == "" {
		return nil, ErrDeviceUnauthorized
	}
	credential := p.accountCredential()
	if token == "" && credential == "" {
		// 既没有本地配对令牌、账号也没登录 —— 没有任何身份可出示。
		return nil, ErrDeviceUnauthorized
	}
	if token == "" {
		logger.Ctx(ctx).Info("conn pool: no local pairing, dialing with the account credential",
			zap.Int64("deviceID", deviceID))
	}
	target := dialTarget{ConnectArgs: ConnectArgs{
		URL:                       row.URL,
		TLSMode:                   row.TLSMode,
		TLSCertPEM:                row.TLSCertPEM,
		DeviceFingerprint:         fp,
		DeviceToken:               token,
		ExpectedDaemonFingerprint: row.DaemonFingerprint,
	}}
	if row.IsAccountDirect() && token != "" {
		// task 8 把本地直连凭据存在与配对令牌同一个钥匙串槽里:先按行的来源分流,否则它
		// 会被当成配对令牌去做 auth.connect、必然被拒。槽为空时没有直连凭据可发,落回
		// 下面「本机没有配对」的既有路径。
		target.DeviceToken = ""
		target.direct = &DirectArgs{
			URLs:                      row.DirectURLs(),
			CertPEM:                   row.TLSCertPEM,
			Credential:                token,
			ExpectedDaemonFingerprint: row.DaemonFingerprint,
		}
	}
	c, directAddress, err := p.openTarget(ctx, target, credential)
	if err != nil && credential != "" && credentialRejected(err) {
		c, directAddress, err = p.retryWithFreshCredential(ctx, target, credential, err)
	}
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			// 直连的 auth.connect 明确拒绝了凭据(设备令牌被撤销 / 已解除配对)。
			// 这是终止条件:上层(chat_svc.terminalBorrowError / remote_fs_svc /
			// sync_provider)靠这个 sentinel 判定「重试也没用」,少了它重连循环会
			// 永远重试一台再也不会接受自己的 daemon。包一层而不是直接返回 sentinel,
			// 是为了保住 R6 要求的「两条路径各自的失败原因」。
			return nil, fmt.Errorf("%w: %w", ErrDeviceUnauthorized, err)
		}
		return nil, err
	}

	if p.recorder != nil {
		p.recordAccountDirect(ctx, target.ExpectedDaemonFingerprint, c)
		if directAddress != "" {
			p.recordDirectSuccess(ctx, deviceID, directAddress)
		}
	}

	return c, nil
}

// retryWithFreshCredential 换一张账号凭据再拨一次。
//
// 走到这里说明对端拒了我们出示的凭据,而**过期与被撤销在线上是同一个 -32001**
// (daemon/auth.accountCredentialError 对两者都用 ErrUnauthorized.Code,只有 message
// 不同)。桌面端的 access token 只活 15 分钟,刷新一直是被动的(撞上 HTTP 401 才刷,
// 见 server_svc.withAuth),平时靠下行轮询养着——轮询一停,十几分钟后每次账号握手
// 都会被判过期。
//
// 不去比对错误文案分辨这两件事:那等于把 daemon 的措辞变成两端契约。换一张再拨一次
// 直接问出答案——过期的换完就连上,真被撤销的换完照样被拒,那时的 ErrDeviceUnauthorized
// 才是实话。
//
// 换不到新票(server 够不着)时**不能**宣告终止:那正是 R3 这条路径存在的理由——
// server 挂了,而它一挂,刷新也就没了。此时说「重试也没用」是错的,server 回来就好了。
func (p *pool) retryWithFreshCredential(
	ctx context.Context, target dialTarget, stale string, cause error,
) (client.ProtobufConnection, string, error) {
	if p.credentials == nil {
		return nil, "", cause
	}
	// 换票单飞。server_svc.refresh 会**轮换 refresh_token**(响应里带新的、覆盖
	// keychain)而它自己没有串行化:同时刷两次,后写的那次可能把已经作废的那张存回
	// 去,下一次刷新被拒、本地登录被清掉。而重连风暴(几台远端设备同时重连)正是
	// 这种并发的来源。锁里先看一眼手上这张是不是已经被别人换过了——换过就直接用,
	// 连请求都不必发。
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	if current := p.accountCredential(); current != "" && current != stale {
		return p.openTarget(ctx, target, current)
	}
	if err := p.credentials.Refresh(ctx); err != nil {
		logger.Ctx(ctx).Warn("conn pool: account credential rejected and cannot be renewed",
			zap.String("daemonFingerprint", string(target.ExpectedDaemonFingerprint)), zap.Error(err))
		// 原因用 %v 而不是 %w:这条**不能**再带着 ErrUnauthorized 往上走,否则
		// Borrow 照样把它折成 ErrDeviceUnauthorized,上层照样判「重试也没用」——
		// 而我们恰恰还不知道凭据是不是真的被撤销了,只知道换不到新的。文字照留。
		return nil, "", fmt.Errorf("account credential rejected (%v) and could not be renewed: %w", cause, err)
	}
	fresh := p.accountCredential()
	if fresh == "" {
		// 刷完没票 = 已经登出。没有身份可出示,这确实是终止条件(与 Borrow 开头
		// 「既没有配对令牌、账号也没登录」同一句话)。
		return nil, "", fmt.Errorf("%w: %w", ErrUnauthorized, cause)
	}
	logger.Ctx(ctx).Info("conn pool: account credential rejected, retrying once with a fresh one",
		zap.String("daemonFingerprint", string(target.ExpectedDaemonFingerprint)))
	return p.openTarget(ctx, target, fresh)
}

// credentialRejected 判「对端拒的是我们出示的凭据」。
//
// 两条路径的失败形状不同:直连由 dial.go 折成 ErrUnauthorized,中转那条(经服务端
// 的虚拟通道做 auth.account)交回的是对端原样的 -32001 —— 它没有经过 dial.go 的
// 翻译层。两种都要认,否则中转那条路上的过期永远换不到新票。
func credentialRejected(err error) bool {
	if errors.Is(err, ErrUnauthorized) {
		return true
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) && rpcErr.Code == rpcerror.ErrUnauthorized.Code {
		return true
	}
	var protobufErr *protorpc.Error
	return errors.As(err, &protobufErr) && protobufErr.Code == rpcerror.ErrUnauthorized.Code
}

// dialTarget 是一次 Borrow 解析出的拨号材料。direct 非 nil 表示这是来自账号的直连行、
// 且钥匙串槽里有本地直连凭据:直连路径走 auth.direct(RaceAccountDirect),ConnectArgs
// 里的配对令牌恒空。
type dialTarget struct {
	ConnectArgs
	direct *DirectArgs
}

// openTarget 按行的来源选路,交回连接与直连赢下时所用的地址(否则为空)。
//
// 每次拨号都带 dialTimeout 的期限:Borrow 的冷拨号已经脱离调用方的取消,而 Wails 绑定
// 交进来的 ctx 本来就没有期限——中转那条路在服务端不可达时会一直等常驻链路连上,没有
// 这个期限 Borrow 就永远挂着。期限只管拨号与握手:连接建好之后的寿命归连接自己
// (protorpc.Conn.Serve 剥掉了拨号 ctx 的取消)。
func (p *pool) openTarget(ctx context.Context, target dialTarget, credential string) (client.ProtobufConnection, string, error) {
	if p.dialTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.dialTimeout)
		defer cancel()
	}
	if target.direct != nil {
		return RaceAccountDirect(ctx, p.dial, p.relay, *target.direct, devicefp.Initiator(target.DeviceFingerprint))
	}
	c, err := p.openAny(ctx, target.ConnectArgs, credential)
	return c, "", err
}

// recordDirectSuccess 把直连赢下的地址记成设备面板的最近地址(D6)。与
// recordAccountDirect 同理:记录失败只记日志,不让已经成功的连接失败。
func (p *pool) recordDirectSuccess(ctx context.Context, deviceID int64, address string) {
	if err := p.recorder.RecordDirectSuccess(ctx, deviceID, address); err != nil {
		logger.Ctx(ctx).Warn("conn_pool.recordDirectSuccess: recording the winning direct address failed",
			zap.Int64("deviceID", deviceID), zap.String("address", address), zap.Error(err))
	}
}

// accountCredential 返回当前账号凭据；未注入凭据来源或未登录时是空串。
func (p *pool) accountCredential() string {
	if p.credentials == nil {
		return ""
	}
	return p.credentials.AccessToken()
}

// openAny 拨一台 daemon：未注入 relay 时只走 LAN 直连；注入了 relay 时并发发起
// 直连与中转两条路径、先到者胜（R6）。两条路径解析出的对端标识（DeviceFingerprint）
// 相同——该硬不变量由 client.Race 守卫。
//
// 直连的凭据优先级：该指纹有本地配对就沿用 auth.connect（R2，行为不变）；没有配对
// 才用账号凭据走 auth.account（R3）。中转路径恒用 auth.account，不受影响。
func (p *pool) openAny(ctx context.Context, args ConnectArgs, credential string) (client.ProtobufConnection, error) {
	// 账号来源收编的行没有 LAN 地址（paired_agentred_entity.IsRelayOnly）：直连不是
	// 「拨了没通」而是**根本不存在**这条路。拿空地址去竞速只会白等一次拨号超时，
	// 还会把「这台机器本来就没有 LAN 路径」包装成一条看起来像网络故障的失败原因。
	if strings.TrimSpace(args.URL) == "" {
		if p.relay == nil {
			return nil, fmt.Errorf("device %s has no LAN address and no relay is configured",
				args.ExpectedDaemonFingerprint)
		}
		return p.relay.Open(ctx, args.ExpectedDaemonFingerprint, devicefp.Initiator(args.DeviceFingerprint))
	}
	direct := func(ctx context.Context) (client.ProtobufConnection, error) {
		if args.DeviceToken != "" {
			return p.dial.Open(ctx, args)
		}
		return p.dial.OpenAccount(ctx, AccountArgs{
			URL:                       args.URL,
			TLSMode:                   args.TLSMode,
			TLSCertPEM:                args.TLSCertPEM,
			Credential:                credential,
			ExpectedDaemonFingerprint: args.ExpectedDaemonFingerprint,
		})
	}
	if p.relay == nil {
		return direct(ctx)
	}
	// 胜负偏向直连(racePreferringDirect):中转是在一条早已连着的常驻链路上开一条
	// 虚拟通道,先答上来几乎是必然的——谁先答谁赢会把每一台局域网里的机器都钉死在
	// 账号服务上。这里没有「直连赢下的地址」可言(LAN 行的地址位就是用户配的那个 URL,
	// 不由最近一次成功改写),所以地址一律丢弃。
	c, _, err := racePreferringDirect(ctx,
		func(ctx context.Context) (client.ProtobufConnection, string, error) {
			conn, err := direct(ctx)
			return conn, "", err
		},
		func(ctx context.Context) (client.ProtobufConnection, error) {
			return p.relay.Open(ctx, args.ExpectedDaemonFingerprint, devicefp.Initiator(args.DeviceFingerprint))
		},
	)
	return c, err
}

// recordAccountDirect 把一次成功的 auth.account 握手带回的自动直连下发内容
// （D3/task 9）落到设备行，daemon 指纹就是这次 Borrow 已经解析出的那个
// （args.ExpectedDaemonFingerprint）——不必再猜是哪一台，这正是把它放在 pool 这层
// 而不是 dial.go / relayclient.go 的理由。c 不实现 accountDirectDeliverer（LAN
// 配对的 auth.connect 连接、单测里的普通假连接）或对端应答没带下发内容（D5：
// agentred 没有可路由地址）时，ok 为 false，什么都不记——这正是任务 9 的另一半：
// 「应答无下发内容时不记录」。
//
// 记录失败只记日志、不让这次已经成功的连接失败：这份内容是锦上添花的自动直连，
// 缺了它这次借用照样该把连接交给调用方（账号握手本身已经成功，凭据/协议层面
// 没有任何问题）。
func (p *pool) recordAccountDirect(ctx context.Context, daemonFingerprint devicefp.Carrier, c client.ProtobufConnection) {
	deliverer, ok := c.(accountDirectDeliverer)
	if !ok {
		return
	}
	urls, certPEM, credential, delivered := deliverer.AccountDirectDelivery()
	if !delivered {
		return
	}
	if p.accountCredential() == "" {
		// 已登出：登出清掉并去掉了账号直连行，一次登出前就已握完手的借用不得把行和钥匙串
		// 里的凭据重新建回来。
		return
	}
	if err := p.recorder.RecordAccountDirect(ctx, AccountDirectDelivery{
		DaemonFingerprint: daemonFingerprint,
		URLs:              urls,
		CertPEM:           certPEM,
		Credential:        credential,
	}); err != nil {
		logger.Ctx(ctx).Warn("conn_pool.recordAccountDirect: recording delivery failed",
			zap.String("daemonFingerprint", string(daemonFingerprint)), zap.Error(err))
	}
}

// watchClient 在 entry 建好后启,监听底层 conn 死亡 → evict。
// goroutine 在 closedCh 关闭或 entry 显式 evict(idle / Pool.Close)后退出。
//
// 注意:e.client 可能在 entry 被 tryEvictIdle / Pool.Close 清空,因此先在
// entry mutex 下抓本地引用,nil 时直接退出。
func (p *pool) watchClient(e *entry) {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c == nil {
		return
	}
	<-c.Closed()

	// c.Closed() 同时被「远端 daemon 单方面失效」和「我方主动回收」触发:
	// tryEvictIdle 与 Pool.Close 都会在调 c.Close() *之前*把 e.evicted 置位,
	// 所以此刻读到 evicted=true 就说明是我们自己关的,不是故障。只有 evicted
	// 仍为 false 才是远端断了(进程崩 / 网络断 / TLS 失败)。
	//
	// 这两条路径无法靠「谁持有 closedCh」区分——它们都从 watchClient 经过,而
	// 这正是要修的点:例行 idle 回收曾被报成「远端断了」,把这条 Warn 唯一的
	// 用途(区分用户主动 Close 与 remote 单方面失效)抹掉。
	if !e.isEvicted() {
		logger.Default().Warn("conn pool: daemon connection dropped, evicting entry",
			zap.Int64("deviceID", e.deviceID))
	}

	p.mu.Lock()
	if cur, ok := p.entries[e.deviceID]; ok && cur == e {
		delete(p.entries, e.deviceID)
	}
	p.mu.Unlock()

	e.mu.Lock()
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
	if !e.evicted {
		e.evicted = true
		close(e.closedCh)
	}
	e.mu.Unlock()
}

func (p *pool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	evicting := make([]*entry, 0, len(p.entries))
	for _, e := range p.entries {
		evicting = append(evicting, e)
	}
	p.entries = map[int64]*entry{}
	p.mu.Unlock()

	for _, e := range evicting {
		e.mu.Lock()
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		c := e.client
		e.client = nil
		if !e.evicted {
			e.evicted = true
			close(e.closedCh)
		}
		e.mu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	}
	return nil
}

func (p *pool) releaseEntry(e *entry) {
	// 先 p.mu 后 e.mu(与 tryEvictIdle / SetDeviceOnline 同序):「设备在不在线」与
	// 「refcount 落到 0」必须在同一把锁下判,否则与 SetDeviceOnline(false) 交错时
	// 两边都以为对方会起空闲计时,entry 就离线了还永远不回收。
	p.mu.Lock()
	defer p.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.refcount <= 0 {
		// 已经全部释放(典型场景:Pool.Close 已 evict);幂等。
		return
	}
	e.refcount--
	if e.refcount > 0 {
		return
	}
	// refcount 落到 0:设备在线就保温,否则启动 idle timer。
	if _, online := p.online[e.deviceID]; online {
		return
	}
	p.armIdle(e)
}

// armIdle 给一个 refcount=0 的 entry 起空闲计时。调用方持有 e.mu。
func (p *pool) armIdle(e *entry) {
	after := p.afterFunc
	if after == nil {
		after = realAfterFunc
	}
	e.idleTimer = after(p.idleTimeout, func() { p.tryEvictIdle(e) })
}

// SetDeviceOnline 实现 DeviceOnlineSink。设备在线期间它的池连接不因空闲关闭——watcher
// 另持一条探活连接,在线就说明这台机器随时可能被用到,空闲 30 秒就关意味着下一次借用
// 要重走钥匙串 + 拨号 + 握手。离线后恢复正常的空闲回收。
//
// 离线信号可能随 watcher 的每次重拨失败反复到来:已经在走的空闲计时不重起,否则离线
// 事件比空闲期限来得勤时 entry 永远回收不掉。
func (p *pool) SetDeviceOnline(deviceID int64, online bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if online {
		if p.online == nil {
			p.online = map[int64]struct{}{}
		}
		p.online[deviceID] = struct{}{}
	} else {
		delete(p.online, deviceID)
	}
	e, ok := p.entries[deviceID]
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if online {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		return
	}
	if e.refcount == 0 && !e.evicted && e.idleTimer == nil {
		p.armIdle(e)
	}
}

// tryEvictIdle 由 idleTimer 触发。重检 refcount + entry 在 map 中。
func (p *pool) tryEvictIdle(e *entry) {
	p.mu.Lock()
	e.mu.Lock()
	_, online := p.online[e.deviceID]
	if e.refcount != 0 || e.evicted || online {
		// online:设备在计时到点的同一刻上线,Stop 没拦住这次回调。
		e.mu.Unlock()
		p.mu.Unlock()
		return
	}
	cur, ok := p.entries[e.deviceID]
	if !ok || cur != e {
		// entry 已被其它路径(daemon drop / Pool.Close)替换或删除。
		e.mu.Unlock()
		p.mu.Unlock()
		return
	}
	delete(p.entries, e.deviceID)
	p.mu.Unlock()

	c := e.client
	e.client = nil
	e.evicted = true
	close(e.closedCh)
	e.mu.Unlock()
	logger.Default().Debug("conn pool: idle timeout, evicted entry",
		zap.Int64("deviceID", e.deviceID))
	_ = c.Close()
}
