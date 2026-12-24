package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/connection"
	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/internal/daemon/lancert"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	daemonmigrations "github.com/agentre-hub/agentre/internal/daemon/migrations"
	"github.com/agentre-hub/agentre/internal/daemon/pairing"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/daemon/relaytransport"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/sessions"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/procscan"
	"github.com/agentre-hub/agentre/internal/pkg/pty"
	"github.com/agentre-hub/agentre/internal/pkg/pty/local"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// dbFileName 是 agentred 自己的 SQLite 库文件名,位于 Options.DataDir(=
// paths.AgentredDataDir())根目录。与桌面端的 agentre.db 各自独立、互不引用
// (见 internal/daemon/migrations 包注释)。
const dbFileName = "agentred.db"

// Options configures the Daemon at construction time.
type Options struct {
	DataDir string
	LANHost string
	LANPort int
	// TLS keeps the LAN port wss-only. Without TLSCertFile/TLSKeyFile it serves
	// the certificate lancert persists in DataDir, and Run fails when that
	// certificate cannot be persisted.
	TLS         bool
	TLSCertFile string
	TLSKeyFile  string
	// AdvertiseAddr is the address this daemon is reached at from other
	// machines — both the one `agentred pair` prints and the one automatic
	// direct connections dial — instead of the ones it sees on its own
	// interfaces. A daemon behind NAT (a container on a bridge network, a
	// published port) can derive neither the reachable host nor the mapped port
	// from the inside, so the operator states it. Empty keeps the automatic
	// behavior.
	AdvertiseAddr string
	// AccountServerURL is the account server base URL used for the daemon's
	// outbound relay connection. An empty URL leaves LAN-only operation intact.
	AccountServerURL string

	// CCUsageFetcher 注入 claudecode.usage handler 用的 OAuth 拉取函数。
	// 留空 → 走 ccoauth.NewLocalFetcher()(从当前机器环境读 token + 调真实 endpoint);
	// 集成测试传入 stub 屏蔽真实网络 / 真实 keychain。
	CCUsageFetcher handlers.CCUsageFetcher

	// DeviceFactsRuntimes 替换设备情况里的运行时探测(四种已知 CLI 的路径 / 版本 /
	// 登录态)。留空 → devicefacts.DefaultRuntimeProbe;测试传入替身,免得真的去跑
	// 本机 CLI 的 --version。
	DeviceFactsRuntimes func(ctx context.Context) []syncwire.RuntimeFact

	// directAddressReachable decides whether another machine can reach a direct
	// address host; nil means reachableFromAnotherMachine. Unexported on purpose:
	// only this package's tests replace it, so a daemon bound to 127.0.0.1 can
	// still deliver auto-direct over a real connection.
	directAddressReachable func(host string) bool
}

// Daemon assembles and runs all agentred sub-systems.
type Daemon struct {
	opts           Options
	state          *state.State
	gateway        *httpgateway.Gateway
	pairing        *pairing.Manager
	ratelim        *pairing.RateLimiter
	auth           *auth.AuthHandlers
	engineSnapshot *enginesnapshot.Manager
	// leases 是账号供应商 key 的内存租约(向账号服务器申请的,与桌面端随一轮附带的),
	// 从不落盘;重启即空,第一次用时重新申请。
	leases *leases.Manager
	// syncGate 是与账号 server 的同步契约版本状态,只在内存里:引擎快照、租约与设备情况
	// 上报共用这一份,state 里的账号供应商元数据能不能用也由它决定。
	syncGate *syncgate.Gate
	// deviceFacts 是这台机器的设备情况:device.facts 读它,连上中继 / 快照变化 /
	// 周期检查时它决定要不要报给账号 server。
	deviceFacts *accountDeviceFacts

	// modelCatalog 按时向账号 server 取模型资料(见 model_catalog.go)。
	modelCatalog *model_catalog_svc.Syncer

	// db is agentred's own SQLite handle (session durability: daemon_sessions
	// + the transcript tables chat_messages / chat_message_blocks /
	// chat_frame_seqs — see internal/daemon/migrations). Deliberately
	// a per-instance field, never a package-level global set via db.SetDefault:
	// integration_test.go constructs several Daemon values in one test process,
	// and a global would make them silently share one database. Callers reach
	// it through ctx (db.WithContextDB at the Run ctx boundary), never directly.
	db *gorm.DB

	// transcript 是转录(消息行 + 块行)的写入口,Daemon 级一份 —— 生产者是活过连接
	// 的 fanout goroutine,断连重连不重置任何东西。
	transcript handlers.TranscriptPort
	// subagentCards 是同一份转录仓储的轮外那一格:找回住在已收口消息里的后台任务派遣卡。
	subagentCards handlers.SubagentCardPort
	// cardSettle / taskCards 是同一份转录仓储的「点停止而 agent 已不在」那一格:按 task_id
	// 找到卡,按共用规则收尾。
	cardSettle handlers.SubagentCardSettlePort
	taskCards  handlers.SubagentTaskCardPort
	// openCards 是同一份转录仓储的「agent 进程退出」那一格:列出一条对话里没有结果的卡。
	openCards handlers.SubagentOpenCardPort
	// processes 是本机 agent 进程账(任务归属、进程退出收尾、每个进程的自主续轮转发),Daemon 级
	// 一份:进程与它的流活过发起它的那条连接,停止也常落在另一条连接上。
	processes *handlers.AgentProcesses
	// usageBook 是用量账本的写入口,Daemon 级一份。
	usageBook usageBook
	// work 是每条会话在主对话之外还在跑的工作,同样跨连接。
	work *handlers.SessionWork

	// sessionStore 是会话身份与生命周期的存取口,同样 Daemon 级。
	sessionStore daemonSessionStore

	// catchup 是断连重连的补齐族 handler(清单 / 拉取 / 待决策 / 接管)。它按对端
	// 限定、不随连接生灭,所以是 Daemon 级构造、静态注册的 —— 唯一的例外是显式接管,
	// 它要知道是**哪条连接**在接管,见 bindProtobufConn。
	catchup *handlers.SessionCatchupHandlers
	// activity 只回答「哪天有几条」——活跃统计的纯计数上报。刻意与 catchup 分开:
	// 同一张表,交出去的东西完全不同,合成一个类型会让那条边界随时间被磨掉。
	activity *handlers.ActivityHandlers

	// sessionDelete 是会话删除 handler。与补齐族同为 Daemon 级、静态注册:它按对端
	// 限定、改的是库而不是「通知推给谁」,与哪条连接在调用无关。
	sessionDelete      *handlers.SessionDeleteHandlers
	sessionModelTarget *handlers.SessionModelTargetHandlers
	// sessionReasoningEffort 与 sessionModelTarget 同族:改这条会话下一轮的 spawn
	// 参数,同为 Daemon 级、静态注册。
	sessionReasoningEffort *handlers.SessionReasoningEffortHandlers
	sessionCLIModel        *handlers.SessionCLIModelHandlers
	// sessionProcess 列出 / 结束会话留下的进程。Daemon 级:扫描按会话标记进行,与
	// 哪条连接在问、会话此刻挂没挂着 CLI 都无关。
	sessionProcess *handlers.SessionProcessHandlers

	mu  sync.RWMutex
	lan *protorpc.LANServer
	// lanCertFile is the certificate a wss-only lan serves, reported to the
	// local CLI for manual pinning; empty while lan also accepts ws.
	lanCertFile string
	hub         *relaytransport.HubLink
	mux         *relaytransport.Multiplexer
	// credRefresher backs both hub's RefreshCredential hook (P2/task 2: one
	// single-flighted refresh on a relay 401, not the permanent state right
	// away) and the scheduled renewal loop started by runCredentialRefresh —
	// same instance, so the two triggers single-flight against each other too.
	credRefresher *credentialRefresher

	// directReconciler reconciles agentred's local direct credentials
	// (state.DirectCredentials) against the account server's device list
	// (D12/D13, task 7): a desktop fingerprint that was revoked or removed
	// from the account loses its local direct credential once this
	// reconciliation actually observes that, never before — a pull that
	// cannot reach the server always keeps what is on file. It runs on the
	// same one-minute cadence the retired revocation poller used, plus
	// immediately on every successful relay (re)connect (see
	// startEngineSnapshotPulls's lifecycle listener).
	directReconciler *directCredentialReconciler

	// conns 是 daemon 的推送路由表:会话通知按**会话**解析到发起它的那条连接,
	// MCP 反向隧道从同一份状态里解析目标,daemon 上没有第二个「当前连接」的全局。
	conns connRegistry

	// steerSource 是「queuedID → 提交方对端」的映射(R17),Daemon 级一份:Steer RPC
	// 可能落在任意一条连接上,而 SteerConsumed 由发起会话那条连接的 fanout 发出。
	steerSource *steerSourceStore

	// generations 是 Daemon 级的 generation 属主表:一条会话上在飞的那一个 generation
	// 属于创建它的那条连接 + 那个不透明 token。重连必须等旧属主完成清理才拿得到它,
	// 而迟到的旧连接清理也顶不掉重连的 generation(见 sessions.Registry)。
	generations *sessions.Registry

	// runtimeHandlers 记住每条连接的 RuntimeHandlers,只为**关机时**能把每条连接
	// 拥有的 Pi generation 逐个收掉(见 closeRuntimeConnections)。连接自己断开时
	// 由 bindProtobufConn 的 Done 监视直接调它那一个 rh.Close。
	runtimeMu        sync.RWMutex
	runtimeHandlers  map[connection.Conn]*handlers.RuntimeHandlers
	protobufRegistry *protorpc.Registry

	// portForward 是这台设备上端口转发的那一份判定(声明族 + 拨号闸门)。它建一次
	// 就够:声明族挂在 daemon 级注册面上,流族挂在每条连接上,两边问的必须是同一张
	// 声明表、同一个闸门 —— 各建一份不会立刻出错,但那时「这个端口声明过没有」就有
	// 了两个答复处。
	portForward *portforward.Handlers

	// ctl 是 agrctl 会话调用的那张表(见 handlers.CtlSessions):runtime.run 登记会话并为
	// CLI 子进程签会话级 token,gateway 上的 ctl 代理凭它按会话归属转发,控制台会话的
	// 审批卡也挂在这里等 toolApproval.answer。Daemon 级一份 —— CLI 子进程跨连接复用。
	ctl *handlers.CtlSessions

	// backendCredentials 是设备本地后端凭据(state.json)的那一份处理器:protobuf 注册面
	// 与 ctl 代理(控制台会话里给绑在本机的 openclaw 后端写 token)共用,不各建一份。
	backendCredentials *handlers.BackendCredentialHandlers

	// extIssuer 是本机插件与应用共用的专用身份令牌签发器，交由 ctlproxy 验签。
	extIssuer *extidentity.Issuer

	// plugins 组合 agentred 侧的全部插件宿主、闸门、事件发布/接收与 RPC 处理器。
	plugins *daemonPlugins

	// apps 组合 agentred 侧的程序应用宿主（apphost.Manager）、独立 store、端口映射与 AppPort RPC。
	apps *daemonApps
}

const daemonConnectionCleanupTimeout = 3 * time.Second

// shutdownAgents 是 daemon 停止时结束所有 agent 的那一步(见 stopAgents);包级变量只为
// 让本包的用例能替换它。
var shutdownAgents = agentruntime.ShutdownAll

// agentStopHardLimit 是 stopAgents 等 shutdownAgents 的硬时限:ShutdownAll 自己按
// ShutdownTimeout 返回,这里在它之上留一点余量,万一它卡住也不会拖死后面的连接清理。
var agentStopHardLimit = agentruntime.ShutdownTimeout + 2*time.Second

// cliSessionSweepInterval 是 idle CLI 会话清扫的巡检间隔。
const cliSessionSweepInterval = time.Minute

// sessionKey 是 daemon 侧的会话身份(R16):(对端设备指纹, 对端会话 id)。会话 id 是
// 各客户端本地自增的,两个对端各自持有同一个 id 时是两条互不相干的会话。
type sessionKey struct {
	peer devicefp.Initiator
	// conversationID 是这条对话的全局身份。从前这里是客户端本地自增的会话号,所以
	// 必须与 peer 配对才唯一;对话身份本身已经全局唯一,peer 留着只承担授权与来源
	// 标注(与 daemon_sessions 上那一列同一次降级)。
	conversationID string
}

// connRegistry 记录 daemon 此刻能把通知推给谁,两张互补的表:
//   - live:已认证且还活着的连接。登记只发生在 auth.pair / auth.connect / auth.account 成功那一刻
//     (bindProtobufConn 是 LANServer 的 OnConn 回调,跑在鉴权**之前**),所以完成 WS 升级却
//     从不认证的连接(LAN 扫描器 / 鉴权失败的客户端 / 掉队的重连)根本进不来;
//   - claims:每条会话的推送目标 —— **发起该会话的那条连接**。
//
// 为什么推送目标不能按设备指纹解析:一台桌面端会同时开 2-3 条**同指纹**的已认证连接
// —— 连接池那条承载会话(chat_svc 的 remote.New(lease.Client())),设备监视心跳与刷新
// 探测各占一条。按指纹索引时,后认证的心跳连接会抢走正在跑的会话的通知(daemon 侧推送
// 「成功」,而发起会话的那条一条也收不到,没有错误也没有 seq 跳号),它关闭时还会把正在
// 用的那条一并删掉(此后只落库不推送)。两种表现都是整轮无限期卡住,且不需要任何异常连接。
//
// 接管规则:一条会话的推送目标是最近为它发过 runtime.* 的那条连接,起点是创建它的
// runtime.run(见 claimThen)。key 里的指纹取自发起调用的那条连接自己的
// rpcerror.AuthState,所以只有**同指纹**的连接接得走一条会话 —— 指纹是接管的授权,不是路由
// 键。属主连接断开 → 该会话的登记随之撤销 → 通知照常落库、不推送(会话挂起,R2),
// 等同指纹的新连接再发一次 runtime.* 接管(与重连补齐是同一件事)。
//
// 不变量:claims 里的连接必然同时在 live 里(remove 在同一把锁下一起清)。
//
// 多客户端同时在场:一条会话的推送**目标**仍是 claims 里那一条(发起 / 已授权接管它
// 的连接),但推送的**收件人**是一个集合 —— subs 里登记的、**上过这条会话**的那些同账号
// 连接(发起它的,以及按 R12 显式接管 / 控制过它的),桌面与手机因此同时收到同一会话的
// 实时事件。未登录 daemon 没有账号可言,一个订阅者都不成立,行为与单目标时代完全一致
// (R13)。MCP 反向隧道不在扇出之列:它按会话解析到发起端那一条(tunnelTargetFor,决策 9)。
//
// 收件人为什么必须按**会话**而不是按账号取:推出去的帧只带一个 sessionId
// (wire.EventFrame / RunResultDoneFrame / AutonomousTurnStartedFrame),而会话主键是
// sessionKey 的两段。把一条会话的事件推给一条从没上过它的同账号连接,对方只剩裸
// sessionId 可用,只能落进它**自己**那条同号会话 —— 别人的转录被写进你的对话。R12 放宽
// 的是可见性的**过滤条件**(list / attach 能看到并操作全部会话),「会话主键结构不变」。
type connRegistry struct {
	// loggedInAccountID 交回 daemon 此刻的归属账号(未登录为空)。订阅资格拿它与连接
	// 自己的 AuthState.AccountID 比 —— 每次解析时现问,不缓存:解除归属(R19)之后
	// 那些还连着的连接必须立刻失去订阅资格。留空(零值 connRegistry)= 未登录。
	loggedInAccountID func() string

	mu     sync.Mutex
	seq    uint64
	live   map[connection.Conn]liveConn
	claims map[sessionKey]sessionClaim
	// subs 是每条会话的订阅者集合:上过这条会话的那些连接。属主换人不清空它 ——
	// 接管的语义是「此后由我消费」,不是「把另一方踢下线」。
	subs map[sessionKey]map[connection.Conn]struct{}
}

// connectionCount reports authenticated client connections that are live now.
// PairedPeers is persisted trust and may remain populated while every client is
// offline, so status must read the live registry instead of deriving from it.
func (r *connRegistry) connectionCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.live)
}

// liveConn is an authenticated connection's push port.
//
// n 是同步端口,会话属主走它 —— 推送失败要如实回到 sessionEmitter(「只落库不推送」
// 的判定靠这个返回值)。fanout 是这条连接**作为订阅者**时的异步端口,只有带账号身份的
// 连接才有:一个卡住的订阅者不得阻塞会话本身与其余订阅者,所以扇出那一路一律经它排队。
type liveConn struct {
	n      handlers.NotifierPort
	fanout *asyncNotifier
}

// subscriberQueueDepth 是每个订阅者的投递缓冲深度。写满 = 这个订阅者已经落后这么多帧,
// 继续排队只会无界吃内存:此时丢弃并记日志,客户端按帧上的 seq 看到跳号,走既有的游标
// 补齐(R6)把缺口拉回来 —— 通知本来就已经落库了。
const subscriberQueueDepth = 256

// asyncNotifier 是一个订阅者的投递队列:一条 goroutine 顺序发,这个订阅者收到的帧因此
// 仍是原序;入队不阻塞调用方,所以慢的、写不动的订阅者只影响它自己。
//
// 排队的是**已经转换好**的 Protobuf 通知(见 handlers.NotifierPort):发送侧转换完就
// 不再碰它,所以入队时不需要再拷一份 —— 属主与每个订阅者共享同一条消息,各自在自己的
// goroutine 上 marshal(并发只读)。
type asyncNotifier struct {
	n    handlers.NotifierPort
	ch   chan *agentrewire.RpcNotification
	stop chan struct{}
	once sync.Once
}

func newAsyncNotifier(n handlers.NotifierPort) *asyncNotifier {
	a := &asyncNotifier{
		n:    n,
		ch:   make(chan *agentrewire.RpcNotification, subscriberQueueDepth),
		stop: make(chan struct{}),
	}
	go a.run()
	return a
}

func (a *asyncNotifier) run() {
	for {
		select {
		case <-a.stop:
			return
		case q := <-a.ch:
			if err := a.n.Notify(q); err != nil {
				log.Printf("daemon: fan-out to subscriber failed method=%s err=%v",
					protowire.NotificationMethod(q), err)
			}
		}
	}
}

func (a *asyncNotifier) Notify(notification *agentrewire.RpcNotification) error {
	select {
	case a.ch <- notification:
		return nil
	default:
		method := protowire.NotificationMethod(notification)
		log.Printf("daemon: subscriber is %d frames behind; dropped %s (it catches up by cursor)",
			subscriberQueueDepth, method)
		return fmt.Errorf("daemon: subscriber queue full, dropped %s", method)
	}
}

func (a *asyncNotifier) Request(context.Context, string, any, any) error {
	// 反向请求(MCP 隧道)按会话解析到发起端那一条连接,从不经过订阅者(决策 9)。
	return errors.New("daemon: subscriber ports do not carry reverse requests")
}

// close 停掉投递 goroutine。幂等:连接关闭与重新鉴权都会走到它。
func (a *asyncNotifier) close() { a.once.Do(func() { close(a.stop) }) }

// fanoutNotifier 是一条会话的推送出口:属主连接同步收,同账号的其余订阅者各自异步收。
// 它只在真有订阅者时才出现 —— 单目标时 ownerOf 交回的仍是那条连接的端口本身。
//
// 属主那一路刻意保持同步:推送失败要如实回给 sessionEmitter(R2/R3 的「只落库不推送」
// 判定就靠这个返回值),而未登录 daemon 上只有这一路,行为因此与扇出之前逐字节相同。
// 新增的订阅者一律走异步端口,所以「多接一个客户端」不会给会话添一个能把它卡死的单点。
type fanoutNotifier struct {
	primary handlers.NotifierPort
	extras  []handlers.NotifierPort
}

func (f fanoutNotifier) Notify(notification *agentrewire.RpcNotification) error {
	var delivered bool
	var lastErr error
	for _, extra := range f.extras {
		if err := extra.Notify(notification); err != nil {
			lastErr = err
			continue
		}
		delivered = true
	}
	if f.primary != nil {
		return f.primary.Notify(notification)
	}
	// 属主已经断开,只剩订阅者:全都投递不出去才算这条通知没推出去。
	if delivered {
		return nil
	}
	return lastErr
}

func (f fanoutNotifier) Request(ctx context.Context, method string, params any, result any) error {
	if f.primary == nil {
		return errors.New("daemon: session has no owner connection for a reverse request")
	}
	return f.primary.Request(ctx, method, params, result)
}

// sessionClaim 记住会话此刻的属主连接本身:撤销要按**连接身份**做,不能按指纹 ——
// 同一台设备的另一条连接来去,不得影响正在跑的会话。
type sessionClaim struct {
	// conn receives this session's notifications and may change on an authorized
	// attach/control request. mcpConn remains the connection of the peer that
	// initiated the session, so a cross-account control cannot reroute tools.
	conn    connection.Conn
	mcpConn connection.Conn
	at      uint64
}

// peerIdentity 取连接的对端身份(设备指纹)。身份是鉴权成功那一刻才成立的,报了指纹
// 没通过鉴权不算;空指纹不构成可匹配身份(否则一条空指纹连接就能冒领会话的通知),
// 空指纹在 registerProtobufMethods 的 auth.* 入参处就已挡下,这里是第二道。
func peerIdentity(c connection.Conn) (devicefp.Initiator, bool) {
	if c == nil {
		return "", false
	}
	auth := c.Auth()
	if !auth.Authenticated || auth.DeviceFingerprint == "" {
		return "", false
	}
	return devicefp.Initiator(auth.DeviceFingerprint), true
}

// connClosed 报告连接是否已经关闭。登记前必须查一次:Done 监视 goroutine 与登记是并发
// 的,先关后登记会在表里留下一条指向死连接的陈旧条目,永远等不到清理。
func connClosed(c connection.Conn) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// add 在连接完成 auth.pair / auth.connect / auth.account 之后登记它。同一条连接改认另一个指纹时,
// 它先前以旧指纹认领的会话一并作废 —— 否则旧对端的会话通知会推给一条已经属于别人的连接。
func (r *connRegistry) add(raw any, n handlers.NotifierPort) {
	c := connection.Normalize(raw)
	if n == nil {
		return
	}
	if _, ok := peerIdentity(c); !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropLocked(c) // 重新鉴权 = 重置这条连接的会话认领(它可以再发 runtime.* 认回来)
	if connClosed(c) {
		return
	}
	if r.live == nil {
		r.live = map[connection.Conn]liveConn{}
	}
	entry := liveConn{n: n}
	// 只有带账号身份的连接(auth.account,见任务 6 的账号门)才可能成为订阅者,
	// 也只有它需要那条投递 goroutine —— 纯 LAN 配对的 daemon 因此一条也不起。
	if c.Auth().AccountID != "" {
		entry.fanout = newAsyncNotifier(n)
	}
	r.live[c] = entry
}

// claimTicket 是一次认领的回执,交给 undoClaim 还原用(见 claimThen:认领跑在
// handler 之前,handler 拒了这一条就得还原)。ok 为假表示这次调用什么都没改。
type claimTicket struct {
	key  sessionKey
	conn connection.Conn
	at   uint64
	prev sessionClaim
	ok   bool
	// addedSub 记这次认领是不是**新**把这条连接加进该会话的订阅者集合。被拒的调用
	// 不该让调用方留在会话里旁听,还原时按它撤回;它本来就在里面时不动。
	addedSub bool
}

// claim records a caller's own-peer session target. Account-authorized cross-peer
// operations use claimFor after their origin discriminator has been checked.
func (r *connRegistry) claim(raw any, conversationID string) claimTicket {
	c := connection.Normalize(raw)
	peer, ok := peerIdentity(c)
	if !ok {
		return claimTicket{}
	}
	return r.claimFor(c, peer, conversationID)
}

// claimFor records an already-authorized target peer. Normal callers use
// claim; account-level controls reach this only after ResolveSessionPeer.
func (r *connRegistry) claimFor(raw any, peer devicefp.Initiator, conversationID string) claimTicket {
	c := connection.Normalize(raw)
	if peer == "" || conversationID == "" {
		return claimTicket{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, live := r.live[c]; !live {
		return claimTicket{}
	}
	if connClosed(c) {
		r.dropLocked(c)
		return claimTicket{}
	}
	if r.claims == nil {
		r.claims = map[sessionKey]sessionClaim{}
	}
	r.seq++
	k := sessionKey{peer: peer, conversationID: conversationID}
	prev := r.claims[k]
	mcpConn := prev.mcpConn
	if _, live := r.live[mcpConn]; !live {
		// A session run arrives from its own peer and pins that exact connection.
		// A cross-peer attach/control may never substitute its caller: use an
		// already-live connection of the persisted origin or leave it unavailable.
		if callerPeer, ok := peerIdentity(c); ok && callerPeer == peer {
			mcpConn = c
		} else {
			mcpConn = r.liveForPeerLocked(peer)
		}
	}
	r.claims[k] = sessionClaim{conn: c, mcpConn: mcpConn, at: r.seq}
	added := r.addSubLocked(k, c)
	return claimTicket{key: k, conn: c, at: r.seq, prev: prev, ok: true, addedSub: added}
}

// addSubLocked 把这条连接登记为该会话的订阅者,返回它是不是新加进去的。只有带账号
// 身份的连接(有 fanout 端口)才构成订阅者 —— 纯 LAN 配对的连接不参与扇出(R13)。
func (r *connRegistry) addSubLocked(k sessionKey, c connection.Conn) bool {
	if r.live[c].fanout == nil {
		return false
	}
	if r.subs == nil {
		r.subs = map[sessionKey]map[connection.Conn]struct{}{}
	}
	set := r.subs[k]
	if set == nil {
		set = map[connection.Conn]struct{}{}
		r.subs[k] = set
	}
	if _, ok := set[c]; ok {
		return false
	}
	set[c] = struct{}{}
	return true
}

// removeSubLocked 摘掉一份订阅;集合空了连键一起删,免得会话表随会话数无界长。
func (r *connRegistry) removeSubLocked(k sessionKey, c connection.Conn) {
	set := r.subs[k]
	if set == nil {
		return
	}
	delete(set, c)
	if len(set) == 0 {
		delete(r.subs, k)
	}
}

// undoClaim 撤回一次认领,把属主还原成认领之前的那条连接(没有前主就还原成「无属主」)。
// 还原**不能**简单地删掉这条会话:那会让一个正在被推送的会话平白挂起。三条守则:
//   - 认领已经被更晚的一次接管取代(at 对不上)→ 一概不动,后来者说了算;
//   - 前主此刻已经不在活连接表里(处理期间掉线 / 改认了别的指纹)→ 不写回去,
//     否则表里留下一条指向死连接、或指向已属于别人的连接的条目;
//   - 认领自己已经被撤销(属主连接刚关)→ 前主仍在线时把它还原回来,它才是属主。
func (r *connRegistry) liveForPeerLocked(peer devicefp.Initiator) connection.Conn {
	for c := range r.live {
		if fingerprint, ok := peerIdentity(c); ok && fingerprint == peer {
			return c
		}
	}
	return nil
}

func (r *connRegistry) undoClaim(t claimTicket) {
	if !t.ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if t.addedSub {
		r.removeSubLocked(t.key, t.conn)
	}
	if cur, exists := r.claims[t.key]; exists && cur.at != t.at {
		return
	}
	if fp, ok := peerIdentity(t.prev.conn); ok && fp == t.key.peer {
		if _, live := r.live[t.prev.conn]; live {
			r.claims[t.key] = t.prev
			return
		}
	}
	delete(r.claims, t.key)
}

// remove 撤销这条连接的一切登记(连接关闭时调用)。按连接身份撤销:同一台设备的其它
// 连接、以及重连后的新连接,都不受这条迟到的清理影响。它认领过的会话就此挂起 ——
// 通知继续落库、不推送,等同指纹的新连接接管。
func (r *connRegistry) remove(raw any) {
	c := connection.Normalize(raw)
	if c == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropLocked(c)
}

func (r *connRegistry) dropLocked(c connection.Conn) {
	if lc, ok := r.live[c]; ok && lc.fanout != nil {
		lc.fanout.close() // 摘掉这一份订阅,其余订阅者与它们的队列不受影响
	}
	delete(r.live, c)
	for k, cl := range r.claims {
		if cl.conn == c {
			delete(r.claims, k)
		}
	}
	// 掉一条连接只摘掉它自己那份订阅:同一条会话上的其余客户端继续收实时事件。
	for k := range r.subs {
		r.removeSubLocked(k, c)
	}
}

// ownerOf 返回该会话此刻的推送端口:属主连接 + **这条会话上**的其余同账号订阅者。
// 一个收件人都没有时 nil。
func (r *connRegistry) ownerOf(k sessionKey) handlers.NotifierPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.portForLocked(k)
}

// portForLocked 解出该会话此刻的推送出口。属主可能已经不在(它断开了、而同账号的另一个
// 客户端还连着),订阅者也可能一个都没有(未登录 daemon);两者都空才算这条会话没有出口。
func (r *connRegistry) portForLocked(k sessionKey) handlers.NotifierPort {
	if k.peer == "" { // 空指纹不是可匹配身份,不得据此解析出任何收件人
		return nil
	}
	var primary handlers.NotifierPort
	var owner connection.Conn
	if cl, ok := r.claims[k]; ok {
		owner = cl.conn
		primary = r.live[cl.conn].n
	}
	extras := r.subscribersLocked(k, owner)
	if len(extras) == 0 {
		return primary // 单目标:交回那条连接的端口本身,不套壳
	}
	return fanoutNotifier{primary: primary, extras: extras}
}

// subscribersLocked 交回**这条会话**的订阅者端口,除 exclude(会话属主,它走同步端口)。
//
// 订阅资格两条,缺一不可:
//   - 这条连接上过这条会话(在 subs[k] 里)—— 帧上只有裸 sessionId,推给没上过它的
//     连接就是把别人的转录塞进对方自己那条同号会话(见 connRegistry 的注释);
//   - daemon 已登录某个账号,且这条连接是**同一个账号**认证进来的(auth.account 把
//     归属账号写进 AuthState.AccountID,见任务 6 的账号门)。归属账号每次现问,不缓存
//     —— 解除归属(R19)之后那些还连着的连接必须立刻失去订阅资格。
//
// 未登录 daemon 一个订阅者都没有;只走 LAN 配对的连接也没有:配对是设备级信任,不是
// 账号级可见性,多个配对对端不保证属于同一个人(R13)。
func (r *connRegistry) subscribersLocked(k sessionKey, exclude connection.Conn) []handlers.NotifierPort {
	if r.loggedInAccountID == nil {
		return nil
	}
	claimed := r.loggedInAccountID()
	if claimed == "" {
		return nil
	}
	var out []handlers.NotifierPort
	for c := range r.subs[k] {
		if c == exclude {
			continue
		}
		lc, live := r.live[c]
		if !live || lc.fanout == nil {
			continue
		}
		if c.Auth().AccountID != claimed {
			continue
		}
		out = append(out, lc.fanout)
	}
	return out
}

// routerFor 返回该对端的会话通知出口;该对端的会话此刻一个收件人都没有时返回 nil ——
// 调用方(handlers 的 sessionEmitter)据此走「只落库、不推送」的挂起路径。
func (r *connRegistry) routerFor(peer devicefp.Initiator) handlers.NotifierPort {
	if peer == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.claims {
		if k.peer == peer {
			return sessionRouter{reg: r, peer: peer}
		}
	}
	// 属主都断开了,但这个对端还有会话留着订阅者:会话不算挂起,实时流继续推给它们。
	for k := range r.subs {
		if k.peer != peer {
			continue
		}
		if len(r.subscribersLocked(k, nil)) > 0 {
			return sessionRouter{reg: r, peer: peer}
		}
	}
	return nil
}

// tunnelTargetFor resolves the exact session origin carried in the daemon-local
// MCP URL. There is intentionally no newest-connection fallback: a missing
// originating peer is an unavailable tool, not permission to cross-route it.
// 会话通知的订阅者集合(见 subscribersLocked)在这里**没有**位置:内置工具的实现与数据
// 在发起端本地,把工具请求扇出给同账号的其它客户端就是决策 9 明确否掉的那件事。
func (r *connRegistry) tunnelTargetFor(peer devicefp.Initiator, conversationID string) handlers.NotifierPort {
	if peer == "" || conversationID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	claim, ok := r.claims[sessionKey{peer: peer, conversationID: conversationID}]
	if !ok {
		return nil
	}
	return r.live[claim.mcpConn].n
}

// sessionRouter 是某个对端的会话通知出口:按帧上的 conversationId 把每条通知交给发起
// 该会话的那条连接。conversationId 本来就是通知帧上的会话路由字段(见 wire 包注释),
// daemon 侧按它解析没有引入任何协议内容。
type sessionRouter struct {
	reg  *connRegistry
	peer devicefp.Initiator
}

func (s sessionRouter) Notify(notification *agentrewire.RpcNotification) error {
	conversationID := protowire.NotificationConversationID(notification)
	if conversationID == "" {
		return fmt.Errorf("daemon: cannot route %s: notification carries no conversationId",
			protowire.NotificationMethod(notification))
	}
	n := s.reg.ownerOf(sessionKey{peer: s.peer, conversationID: conversationID})
	if n == nil {
		// 发起该会话的连接已经断开:通知已经落库,等同指纹的新连接接管后补齐。
		return fmt.Errorf("daemon: conversation %s has no live connection", conversationID)
	}
	return n.Notify(notification)
}

func (s sessionRouter) Request(context.Context, string, any, any) error {
	// Reverse requests (the MCP tunnel) resolve their explicit peer/session URL
	// discriminator through connRegistry.tunnelTargetFor instead.
	return errors.New("daemon: reverse requests are not routable per session")
}

// notifierForPeer 解析某个对端的推送出口。每次发送时重新解析,绝不静态捕获 —— 断连
// 重连会换一条连接,捕获下来的端口在重连后指向死连接。
func (d *Daemon) notifierForPeer(peer devicefp.Initiator) handlers.NotifierPort {
	return d.conns.routerFor(peer)
}

// tunnelTargetFor resolves a daemon-local MCP request to its originating
// session owner; no global active-connection heuristic is permitted.
func (d *Daemon) tunnelTargetFor(peer devicefp.Initiator, conversationID string) handlers.NotifierPort {
	return d.conns.tunnelTargetFor(peer, conversationID)
}

func (d *Daemon) loggedInAccountID() string { return d.state.Snapshot().AccountID }

// sharesAccount 报 (serverURL, accountID) 是不是本机此刻登录的那一个。账号编号是各 server 自己
// 的,两台 server 上可能相同,所以连地址一起比;地址只抹掉末尾的斜杠 —— 对不上时用量由对端代报,
// 不重也不漏。
func (d *Daemon) sharesAccount(serverURL, accountID string) bool {
	snap := d.state.Snapshot()
	own := snap.AccountServerURL
	if d.opts.AccountServerURL != "" {
		own = d.opts.AccountServerURL
	}
	return snap.AccountID != "" && accountID == snap.AccountID &&
		strings.TrimRight(serverURL, "/") == strings.TrimRight(own, "/")
}

// currentAccessToken returns the daemon's freshest stored access token. HubLink
// re-resolves it at every dial (via HubLinkOptions.AccessTokenProvider), so a
// token refreshed mid-connection is picked up by the next reconnect (R4/R14).
func (d *Daemon) currentAccessToken() string {
	return d.state.Snapshot().Credential.AccessToken
}

// ctlAccountToken 是账号对端(控制台会话里的 agrctl 会话命令)用的设备凭据:与中继同一份。
func (d *Daemon) ctlAccountToken(context.Context) (string, error) {
	if tok := d.currentAccessToken(); tok != "" {
		return tok, nil
	}
	return "", handlers.ErrCtlServerUnavailable
}

// ctlAccountReauthorize 在 relay 拒收旧凭据之后走共享的单飞刷新,交回刷新后的那份。
func (d *Daemon) ctlAccountReauthorize(ctx context.Context, _ string) (string, error) {
	if err := d.credRefresher.refreshNow(ctx); err != nil {
		return "", err
	}
	return d.ctlAccountToken(ctx)
}

// dialSelf 开一条到本机的进程内通道:服务端与 LAN / 中继连接同形(同一份注册表与连接级
// handler),客户端照常 auth.account,所以身份与范围判定与经 relay 来的对端一致。
func (d *Daemon) dialSelf(ctx context.Context) (*relaypeer.Conn, error) {
	tok, err := d.ctlAccountToken(ctx)
	if err != nil {
		return nil, err
	}
	client, server := relaypeer.Pipe()
	conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(server), d.protobufRegistry.Clone())
	d.bindProtobufConn(conn)
	go conn.Serve(dbpkg.WithContextDB(context.Background(), d.db))
	return relaypeer.OpenChannel(ctx, client, tok)
}

// hostsConversation 报告这条对话是否在本机的会话表里(账号对端据此不经 relay 访问它)。
func (d *Daemon) hostsConversation(ctx context.Context, conversationID string) bool {
	_, ok, err := d.sessionStore.OwnerOf(ctx, conversationID)
	return err == nil && ok
}

// relayServerURL 在每次 dial 前重新解析中转端点，返回 "" 表示这台 daemon 还没有
// 账号可连。HubLink 收到空值会退避重试而不是把链路当作不存在。
//
// 未登录时**先读一次盘**：`agentred login` 是另一个进程，它把凭据写进 state.json
// 就退出。daemon 手里是启动时读到的内存副本，不重新读盘就永远发现不了自己已经被
// 登录 —— 那正是「先起服务、后登录」恒离线的原因。
// relayLinkOptions 是中继链路里**与运行期身份无关**的那部分配置,单独拎出来是为了
// 能被装配用例读到(见 TestDaemon_RelayLinkSharesTheDirectFrameBound)。
//
// MaxFrameBytes 是直连那条 WebSocket 的载荷预算加一个信封头:两条路收的都是别的设备
// 发来的字节,没理由一条有界一条不有界;而中继这条收到的是服务端**套过信封**的载荷
// (2 字节长度 + 通道 ID),读上限少了这一截,一份刚好顶格的合法载荷就会触发 1009 ——
// 拆掉的是整条链路,那台机器上所有虚拟通道一起陪葬。
//
// 这个数在这里算好传下去,relaytransport 因此不必反向 import 它上面的 protorpc ——
// 传输层不该依赖 RPC 层。
func relayLinkOptions() relaytransport.HubLinkOptions {
	return relaytransport.HubLinkOptions{
		MaxFrameBytes: protorpc.MaxFrameBytes + relaytransport.MaxEnvelopeBytes,
	}
}

func (d *Daemon) relayServerURL() string {
	if !d.state.IsLoggedIn() {
		if _, err := d.state.AdoptLoginFromDisk(); err != nil {
			log.Printf("daemon.relayServerURL: re-read state.json failed: %v", err)
		}
	}
	snap := d.state.Snapshot()
	if snap.AccountID == "" {
		// 没有账号就没有端点。这里返回空而不是返回一个「配置里写着的」地址：
		// 带着空 Bearer 去连只会换来一串 401，把「还没登录」伪装成「登录了但被拒」。
		return ""
	}
	if d.opts.AccountServerURL != "" {
		return d.opts.AccountServerURL
	}
	return snap.AccountServerURL
}

// New constructs a Daemon from Options. It loads persistent state, creates
// sub-systems, and registers all static (non-per-conn) RPC methods.
func New(opts Options) (*Daemon, error) {
	st, err := state.Load(opts.DataDir)
	if err != nil {
		return nil, err
	}
	gormDB, err := openDB(opts.DataDir)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := daemonmigrations.RunMigrations(gormDB); err != nil {
		closeDB(gormDB)
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	// 注入仓储默认实现,让 session_repo.Session() 拿到 GORM 版。New 是
	// agentred 的组装根,位置对应桌面端 internal/bootstrap/cago.go 里 RunMigrations
	// 之后的那批 RegisterXxx。实现本身无状态(句柄经 ctx 传),同进程多个 Daemon
	// 注册同一个实现互不干扰。
	session_repo.RegisterSession(session_repo.NewSession())
	// 转录(消息 + 块)与桌面端共用同一份仓储实现(决策 8):两个进程各一个库,
	// 句柄经 ctx 传,所以同一份实现在这里注册一次即可。
	transcript_repo.RegisterMessage(transcript_repo.NewMessage())
	// 用量账本同理:usage_svc 与两份仓储都与桌面端共用。
	usage_repo.RegisterUsage(usage_repo.NewUsage())
	usage_repo.RegisterBaseline(usage_repo.NewBaseline())
	usage_repo.RegisterReport(usage_repo.NewReport())
	// R10:daemon 启动时把库里全部非终态会话标记为已中断。它们的子进程随上一个 daemon
	// 进程消亡了,不扫的话客户端重连后会看到一批 running 的僵尸会话、接管上去无限期等待。
	// 清扫失败即 New 失败:扫不动说明库本身有问题,而通知落库也走同一个库,让 daemon
	// 带着一个坏库继续跑只会把问题推迟到看不见的地方。
	swept, err := session_repo.Session().InterruptAll(
		dbpkg.WithContextDB(context.Background(), gormDB), wire.SessionLifecycleInterrupted)
	if err != nil {
		closeDB(gormDB)
		return nil, fmt.Errorf("interrupt stale sessions: %w", err)
	}
	if swept > 0 {
		log.Printf("daemon.New: marked %d non-terminal sessions interrupted after restart", swept)
	}

	pmOpts := pairing.ManagerOpts{TTL: 5 * time.Minute}
	if st.Preferences.PairingCodeTTLSeconds > 0 {
		pmOpts.TTL = time.Duration(st.Preferences.PairingCodeTTLSeconds) * time.Second
	}
	pm := pairing.NewManager(pmOpts)
	rlOpts := pairing.RateLimitOpts{MaxAttempts: 3, Window: 60 * time.Second}
	if st.Preferences.PairingRateLimit.MaxAttemptsPerIP > 0 {
		rlOpts.MaxAttempts = st.Preferences.PairingRateLimit.MaxAttemptsPerIP
	}
	if st.Preferences.PairingRateLimit.WindowSeconds > 0 {
		rlOpts.Window = time.Duration(st.Preferences.PairingRateLimit.WindowSeconds) * time.Second
	}
	rl := pairing.NewRateLimiter(rlOpts)

	backlog := newBacklogMemo()
	holds := newFrameHolds()
	self := identity.DaemonFingerprint(st.InstanceUUID())
	transcripts := transcriptStore{db: gormDB, backlog: backlog, holds: holds, self: self}

	// 收尾上一个进程留下的原生任务卡:它们的 agent 进程随上一个 daemon 进程消亡,没有
	// 结果的卡再没有谁会写终态。放在这里(接受连接之前、新进程还不存在)才不会碰到新进程叫起的
	// 任务。读不出卡清单即 New 失败,理由同上一步。
	if _, err := settleUnfinishedCards(context.Background(), gormDB, transcripts); err != nil {
		closeDB(gormDB)
		return nil, fmt.Errorf("settle unfinished native cards: %w", err)
	}

	d := &Daemon{
		opts: opts, state: st, db: gormDB,
		transcript:    transcripts,
		subagentCards: transcripts,
		cardSettle:    transcripts,
		taskCards:     transcripts,
		openCards:     transcripts,
		processes:     &handlers.AgentProcesses{},
		usageBook:     usageBook{db: gormDB, backlog: backlog, self: self},
		sessionStore:  daemonSessionStore{db: gormDB},
		pairing:       pm, ratelim: rl,
		protobufRegistry: protorpc.NewRegistry(),
		// 只拨声明里存着的目标,open 只带映射 id —— 目标不由请求携带。
		portForward: portforward.NewHandlers(portforward.Options{
			Repo: port_forward_repo.NewPortForward(), Dial: portforward.DialTarget,
		}),
		steerSource:     newSteerSourceStore(),
		generations:     sessions.NewRegistry(),
		runtimeHandlers: map[connection.Conn]*handlers.RuntimeHandlers{},
	}
	// 订阅资格的账号门:登记表每次解析收件人时现问 daemon 此刻的归属账号。
	d.conns.loggedInAccountID = d.loggedInAccountID
	// 中转链路无条件构造：登录状态改由每次 dial 时重新解析（relayServerURL），
	// 不在这里判一次。判一次的后果是未登录启动的进程即使之后登录了也永远没有链路
	// —— login 是另一个进程，写完 state.json 就退出，没有东西会回来建它。
	// Constructed here (not lazily inside runCredentialRefresh, which only starts
	// after login) so hub's RefreshCredential hook and the scheduled renewal loop
	// share one credentialRefresher — and therefore one refreshNow single flight
	// — from the moment the link can start dialing.
	d.credRefresher = newCredentialRefresher(st, opts.AccountServerURL)
	// Task 7: reconciliation reuses the relay link's own server-URL/access-token
	// resolution (relayServerURL re-reads state.json until logged in, then the
	// live account server) and the same single-flighted refresh, so a 401 from
	// GET /v1/devices refreshes at most once and shares an in-flight refresh a
	// concurrent 401 on the relay or introspection path may already be running.
	d.directReconciler = newDirectCredentialReconciler(st, d.relayServerURL, d.currentAccessToken, d.credRefresher.refreshNow)
	// Mode C 握手在线核验(H1-H4):向这台 daemon 所属的账号 server 出示对端凭据,
	// 用的是 daemon 自己那份与中继共用的设备凭据;401 走同一个单飞刷新入口。
	// 超时由 Introspector 按次施加,客户端本身不设。
	// 自动直连的下发(D3/D5)读 LAN server 此刻的直连地址与证书。
	d.auth = auth.NewAuthHandlers(st, pm, rl, auth.NewIntrospector(auth.IntrospectorOptions{
		HTTP:              &http.Client{},
		ServerURL:         d.relayServerURL,
		AccessToken:       d.currentAccessToken,
		RefreshCredential: d.refreshAccountCredential,
	}), d.directEndpoint)
	hubOpts := relayLinkOptions()
	hubOpts.ServerURLProvider = d.relayServerURL
	hubOpts.AccessTokenProvider = d.currentAccessToken
	hubOpts.RefreshCredential = d.credRefresher.refreshNow
	d.hub = relaytransport.NewHubLink(hubOpts)
	d.mux = relaytransport.NewMultiplexer(d.hub)
	d.syncGate = syncgate.New(d.state.AccountConnection)
	d.state.GateAccountProviders(func() bool { return d.syncGate.Refusal() == nil })
	d.engineSnapshot = enginesnapshot.New(enginesnapshot.Options{
		State:       d.state,
		ServerURL:   d.relayServerURL,
		AccessToken: d.currentAccessToken,
		Gate:        d.syncGate,
		// 账号引擎与插件可能变了:ACP 命令、服务型引擎凭据与本机插件状态要重新收敛与核对。
		OnApplied: func() {
			if d.plugins != nil {
				d.plugins.SyncSnapshotAsync()
			}
			go func() { _ = d.deviceFacts.CheckForChange(context.Background()) }()
		},
		// 暂停期间连上中继也没有上报,恢复后补报整份并重新收敛插件。
		OnRecovered: func() {
			if d.plugins != nil {
				d.plugins.SyncSnapshotAsync()
			}
			go func() { _ = d.deviceFacts.Connected(context.Background()) }()
		},
	})
	d.leases = leases.New(leases.Options{ServerURL: d.relayServerURL, AccessToken: d.currentAccessToken, Gate: d.syncGate})
	d.deviceFacts = d.newDeviceFactsReporter()
	d.modelCatalog = d.newModelCatalogSyncer()
	st.OnAccountChange(func() { d.modelCatalog.AccountChanged(context.Background()) })
	d.work = &handlers.SessionWork{NotifyFor: d.notifierForPeer}
	d.catchup = handlers.NewSessionCatchupHandlers(handlers.SessionCatchupDeps{
		Sessions:          d.sessionStore,
		DurableFrames:     durableFrameReader{db: gormDB, holds: holds, self: self},
		LoggedInAccountID: d.loggedInAccountID,
		// d.ctl is built later (it needs the gateway URL); resolved at call time.
		PendingApprovals: func(conversationID string) []handlers.PendingApproval {
			return d.ctl.PendingApprovals(conversationID)
		},
		SessionOrigins: d.lookupSessionOrigins,
		Work:           d.work,
	})
	d.activity = handlers.NewActivityHandlers(handlers.ActivityDeps{Sessions: d.sessionStore, Reporters: usageReport{db: gormDB}})
	d.sessionModelTarget = handlers.NewSessionModelTargetHandlers(handlers.SessionModelTargetDeps{
		Sessions:          d.sessionStore,
		LoggedInAccountID: d.loggedInAccountID,
	})
	d.sessionCLIModel = handlers.NewSessionCLIModelHandlers(handlers.SessionCLIModelDeps{Sessions: d.sessionStore, LoggedInAccountID: d.loggedInAccountID})
	d.sessionProcess = handlers.NewSessionProcessHandlers(handlers.SessionProcessDeps{
		Scanner:           procscan.New(),
		Sessions:          d.sessionStore,
		LoggedInAccountID: d.loggedInAccountID,
	})
	d.sessionReasoningEffort = handlers.NewSessionReasoningEffortHandlers(handlers.SessionReasoningEffortDeps{
		Sessions:          d.sessionStore,
		LoggedInAccountID: d.loggedInAccountID,
	})
	d.sessionDelete = handlers.NewSessionDeleteHandlers(handlers.SessionDeleteDeps{
		Sessions:          d.sessionStore,
		Transcript:        transcriptPurger{db: gormDB, backlog: backlog},
		LoggedInAccountID: d.loggedInAccountID,
	})
	d.gateway = httpgateway.New("127.0.0.1", 0, d.providerLookup())
	// 内置工具 MCP(org/subagent/group/workflow)隧道:daemon 上 CLI 子进程把请求打到
	// 本机 gateway 的 /mcp/*(URL 已由 runtime.Run 改写成 daemon base),这里捕获后反向
	// 请求回 desktop 执行(真 handler 在 desktop)。仅一条 catch-all,serveMCP 最长前缀
	// 匹配下命中所有 /mcp/* 路径。
	mcpTunnelHandler := handlers.NewMCPTunnelHandler(d.tunnelTargetFor)
	d.gateway.RegisterMCP(httpgateway.RouteMCPPrefix, mcpTunnelHandler)
	// agrctl 的 ctl 代理(/ctl/*):本机 CLI 子进程带着 daemon 签的会话级 token 打进来,
	// 桌面端拥有的会话经同一条反向隧道转回桌面端,控制台拥有的会话交给 server 执行
	// (设备 Bearer,与中继同一份凭据与单飞刷新)。会话凭证经 agentruntime 的进程级
	// 注入点交给每个 CLI 子进程。
	d.ctl = handlers.NewCtlSessions(d.gateway.URL).
		WithAnswerAuth(handlers.RequireLoggedInAccount(d.loggedInAccountID)).
		WithOnWaiting(d.onApprovalWaiting)
	d.backendCredentials = handlers.NewBackendCredentialHandlers(handlers.BackendCredentialDeps{State: st})
	d.extIssuer = extidentity.NewIssuer()
	pluginDialer := newDaemonRelayDialer(d.relayServerURL, d.ctlAccountToken, d.ctlAccountReauthorize)
	d.plugins = newDaemonPlugins(daemonPluginsOptions{
		DataDir:         opts.DataDir,
		SelfFingerprint: string(identity.DaemonFingerprint(st.InstanceUUID())),
		DeviceName:      defaultDaemonDeviceName,
		State:           st,
		Snapshot:        d.engineSnapshot,
		DB:              gormDB,
		Ctl:             d.ctl,
		GatewayURL:      d.gateway.URL,
		RelayDialer:     pluginDialer,
		Issuer:          d.extIssuer,
		Bundled:         bundled.Plugins(),
		SessionOrigin:   d.extSessionPluginOrigin,
		AccountWriter: &pluginAccountWriter{
			LoggedIn:    d.state.IsLoggedIn,
			ServerURL:   d.relayServerURL,
			AccessToken: d.currentAccessToken,
			Refresh:     d.credRefresher.refreshNow,
			Gate:        d.syncGate,
		},
		OnFactsChanged: d.deviceFacts.NotifyFastChange,
	})
	d.credRefresher.onRevoked = d.plugins.OnCredentialRevoked

	daemonAppsMgr, err := newDaemonApps(context.Background(), daemonAppsOptions{
		DataDir:        opts.DataDir,
		State:          st,
		DB:             gormDB,
		Issuer:         d.extIssuer,
		PortForwards:   port_forward_repo.NewPortForward(),
		GatewayURL:     d.gateway.URL,
		OnFactsChanged: d.deviceFacts.NotifyFastChange,
		PublishEvent:   d.plugins.PublishEvent,
		AgentName: func(syncID string) string {
			if d.engineSnapshot == nil {
				return ""
			}
			m, ok := d.engineSnapshot.ResolveMember(syncID)
			if !ok {
				return ""
			}
			return m.Name
		},
	})
	if err != nil {
		return nil, fmt.Errorf("init daemon apps: %w", err)
	}
	d.apps = daemonAppsMgr
	st.OnAccountChange(d.apps.OnAccountChanged)

	d.gateway.RegisterMCP(plugingate.MCPPathPrefix, d.pluginOrTunnelMCPHandler(mcpTunnelHandler))
	agentruntime.RegisterCtlCredentialSource(d.ctl.Credentials)
	ctlDeps := handlers.CtlProxyDeps{
		Sessions: d.ctl,
		Tunnel:   d.tunnelTargetFor,
		Server: &handlers.CtlServerClient{
			ServerURL:   d.relayServerURL,
			AccessToken: d.currentAccessToken,
			Refresh:     d.credRefresher.refreshNow,
		},
		// 控制台拥有的会话里的会话命令:这台 agentred 以账号对端身份(同一份设备凭据)经 relay
		// 派发与查询;目标就是本机时走进程内通道,不经 relay 自拨。
		Relay: handlers.CtlRelay{
			ServerURL:         d.relayServerURL,
			Token:             d.ctlAccountToken,
			Reauthorize:       d.ctlAccountReauthorize,
			DialSelf:          d.dialSelf,
			HostsConversation: d.hostsConversation,
		},
		Self: identity.DaemonFingerprint(st.InstanceUUID()),
		// 与 runtime.injectSubagentEvents 同一份父转录写入口:承载 send 的连接断开时给卡收尾。
		Cards: &handlers.SubagentCardInjector{
			NotifyFor: d.notifierForPeer, Ctl: d.ctl, Transcript: d.transcript, Cards: d.subagentCards,
		},
		Work: d.work,
		Apps: d.apps.Manager(),
	}
	ctlDeps.Ext = d.newCtlExtIdentity(ctlDeps)
	d.gateway.RegisterControl(handlers.NewCtlProxyHandler(ctlDeps))
	d.registerProtobufMethods()
	return d, nil
}

// Run starts the HTTP gateway, IPC unix socket, and LAN WebSocket server,
// blocking until ctx is canceled or a fatal error occurs.
func (d *Daemon) Run(ctx context.Context) error {
	// Inject this Daemon's own db handle at the ctx boundary (not db.SetDefault
	// — see the db field's doc comment). Everything downstream derives its ctx
	// from this one (gateway requests, IPC, per-connection RPC handlers), so a
	// repository calling db.Ctx(ctx) anywhere below this point resolves to this
	// instance's database, never another Daemon's.
	ctx = dbpkg.WithContextDB(ctx, d.db)
	// A wss-only port resolves its certificate before anything starts, so one
	// that cannot be persisted stops the daemon instead of leaving it on ws.
	lanCertFile, lanKeyFile, err := d.lanTLSFiles(ctx)
	if err != nil {
		return err
	}
	// Outbound relay failures are deliberately isolated from the LAN server and
	// running sessions. HubLink owns logging, heartbeats, and retry for Run's
	// whole lifetime; the multiplexer consumes its raw-frame seam separately.
	hubCtx, hubCancel := context.WithCancel(ctx)
	d.startEngineSnapshotPulls(hubCtx)
	// 模型资料:先换上本机存下的那份,再按时取;登录落地由账号观察者触发。
	d.modelCatalog.Start(ctx)
	defer d.modelCatalog.Stop()
	// 常驻 CLI 子进程的按时清扫:daemon 一跑就是几周,池的条数上限管不了「留多久」。
	agentruntime.DefaultCLISessionPool().StartIdleSweeper(ctx,
		agentruntime.DefaultIdleSessionTTL, cliSessionSweepInterval)
	go func() { _ = d.hub.Run(hubCtx) }()
	// 凭据续期以「手上已经有凭据」为前提,所以要等登录落地再挂起来 ——
	// 见 runAccountJobsWhenLoggedIn。中转链路本身不必等:它每次 dial 重新解析端点,
	// 解析不出来就退避重试。
	go d.runAccountJobsWhenLoggedIn(ctx, hubCancel)
	defer d.mux.Close()
	go d.serveRelayChannels(ctx, d.mux)
	if err := d.gateway.Start(ctx); err != nil {
		return err
	}
	if base := d.gateway.URL(); base != "" && d.plugins != nil {
		d.plugins.SetGatewayBaseURL(base)
	}
	if d.apps != nil {
		// gateway 启动绑定地址后再拉起开机自启应用，保证子进程拿到有效的 AGENTRE_CTL_ENDPOINT。
		d.apps.Start(ctx)
	}
	// 把 hook 位置簿注入 claudecode runtime:远端会话的 hook cwd 只在这台设备上可得,由这里的
	// runtime 盖到工具事件上随 wire 回桌面(spec 2026-11-24-chat-right-toolwindows 决策 17)。
	// 漏了没有任何编译期检查会提醒,回归锚 TestIntegration_DaemonBoot_WiresTheClaudecodeHookLocations。
	claudecode.Default().SetHookLocations(d.gateway.HookLocations())
	if d.gateway.URL() == "" {
		// Gateway bind failed; keep going — CLI-login backends can still
		// operate without a gateway token. Structured logging is not wired
		// at daemon level yet (T18 MVP); stderr is loud enough for ops.
		fmt.Fprintln(os.Stderr, "agentred: gateway not running; providers without token will attempt CLI login")
	}
	if _, err := d.startIPC(ctx); err != nil {
		return fmt.Errorf("ipc: %w", err)
	}
	lan := protorpc.NewLANServer(protorpc.LANOpts{
		Host:              d.opts.LANHost,
		Port:              d.opts.LANPort,
		TLSCertFile:       lanCertFile,
		TLSKeyFile:        lanKeyFile,
		DirectCertificate: d.lanDirectCertificate(ctx),
		AdvertiseAddr:     d.opts.AdvertiseAddr,
		Registry:          d.protobufRegistry,
		OnConn:            d.bindProtobufConn,
	})
	d.mu.Lock()
	d.lan = lan
	d.lanCertFile = lanCertFile
	d.mu.Unlock()
	runErr := lan.Run(ctx)
	d.shutdown(context.Background())
	return runErr
}

// lanTLSFiles resolves the certificate pair a wss-only LAN port serves: the
// configured pair, or with TLS alone the pair lancert persists in DataDir.
// Empty paths mean the port is not wss-only.
func (d *Daemon) lanTLSFiles(ctx context.Context) (certFile, keyFile string, err error) {
	if !d.opts.TLS || d.opts.TLSCertFile != "" || d.opts.TLSKeyFile != "" {
		return d.opts.TLSCertFile, d.opts.TLSKeyFile, nil
	}
	if _, err := lancert.LoadOrCreate(ctx, d.opts.DataDir); err != nil {
		return "", "", fmt.Errorf("tls: %w", err)
	}
	certFile, keyFile = lancert.Paths(d.opts.DataDir)
	return certFile, keyFile, nil
}

// lanDirectCertificate returns the certificate served beside ws on the LAN port
// for automatic direct connections. A wss-only port (a configured certificate
// or TLS) already serves that certificate, so nothing is served beside it then.
// When none can be persisted the port keeps serving ws only: manual pairing
// still works and no direct address is offered, rather than serving a
// certificate that changes on every start.
func (d *Daemon) lanDirectCertificate(ctx context.Context) *tls.Certificate {
	if d.opts.TLS || d.opts.TLSCertFile != "" || d.opts.TLSKeyFile != "" {
		return nil
	}
	certificate, err := lancert.LoadOrCreate(ctx, d.opts.DataDir)
	if err != nil {
		logger.Ctx(ctx).Warn("daemon.Run: lan certificate unavailable, serving ws only",
			zap.String("dataDir", d.opts.DataDir), zap.Error(err))
		return nil
	}
	return &certificate
}

// directEndpoint reports the LAN server's wss addresses another machine can
// reach and the certificate they present. The LAN server lists an explicit
// listen host verbatim, loopback included, so reachability is decided here for
// wildcard and explicit hosts alike. With no such address — or before the LAN
// server runs — there is nothing to offer, and an account handshake then
// delivers no auto-direct (D5).
func (d *Daemon) directEndpoint() (urls []string, certPEM string) {
	d.mu.RLock()
	lan := d.lan
	d.mu.RUnlock()
	if lan == nil {
		return nil, ""
	}
	reachable := d.opts.directAddressReachable
	if reachable == nil {
		reachable = reachableFromAnotherMachine
	}
	urls = reachableDirectURLs(lan.DirectURLs(), reachable)
	if len(urls) == 0 {
		return nil, ""
	}
	return urls, lan.CertificatePEM()
}

// reachableDirectURLs keeps the addresses whose host reachable accepts.
func reachableDirectURLs(candidates []string, reachable func(host string) bool) []string {
	var out []string
	for _, candidate := range candidates {
		parsed, err := url.Parse(candidate)
		if err != nil || !reachable(parsed.Hostname()) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// reachableFromAnotherMachine rejects hosts only this machine can reach:
// loopback, unspecified and link-local addresses, and localhost. Any other
// host name is the operator's explicit choice and is kept.
func reachableFromAnotherMachine(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	// A zoned IPv6 literal (fe80::1%en0) only parses without its zone, and a
	// zone only exists on link-local addresses.
	if zone := strings.IndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return ip.IsGlobalUnicast()
}

// ValidAdvertiseAddr rejects an Options.AdvertiseAddr no other machine could
// reach. Getting it wrong is silent otherwise: the address is dropped and all
// that is left is "direct never connects to this host", so the caller that
// reads the operator's configuration refuses at startup instead. An empty value
// is the automatic behavior and is accepted.
func ValidAdvertiseAddr(address string) error {
	if address == "" {
		return nil
	}
	host := address
	if splitHost, port, err := net.SplitHostPort(address); err == nil {
		number, convErr := strconv.Atoi(port)
		if convErr != nil || number < 1 || number > 65535 {
			return fmt.Errorf("%q is not a port between 1 and 65535", port)
		}
		host = splitHost
	}
	if !reachableFromAnotherMachine(host) {
		return fmt.Errorf("%q is an address only this machine can reach", host)
	}
	return nil
}

// loginPollInterval 是未登录时重读 state.json 的间隔。只在没有账号期间生效,
// 登录一落地就不再轮询。
const loginPollInterval = 5 * time.Second

// runAccountJobsWhenLoggedIn 等到这台 daemon 登录之后,再启动凭据续期。
//
// 它以「手上已经有凭据」为前提:refresher 见到空的 refresh token 会记一行日志
// 后**永久返回**。未登录时直接起等于把它废掉 —— 之后即使登录成功,访问令牌也没人
// 续期,15 分钟后链路带着过期令牌掉线,再也回不来。
func (d *Daemon) startEngineSnapshotPulls(ctx context.Context) {
	if d.engineSnapshot == nil {
		return
	}
	// A successful physical relay dial means the daemon is back online after
	// any outage. Pull asynchronously so snapshot latency/failure cannot block
	// relay registration or an in-flight round.
	d.hub.AddLifecycleListener(func() {
		// Revoke signals sent while disconnected are lost, so everything leased
		// from the server goes first: this runs before the link reads its first
		// frame, and the server subscribes to the signals before it accepts the
		// connection, so none is missed after it.
		d.leases.DropServerIssued()
		// While paused for a version mismatch this pull rechecks the version; the
		// facts are then neither collected nor reported here — recovery reports them.
		paused := d.syncGate.Refusal() != nil
		d.engineSnapshot.PullAsync(ctx, "relay_connected")
		// D12: reconcile local direct credentials immediately on every
		// (re)connect, not just on the next one-minute tick — a desktop
		// revoked while this daemon was offline must not stay reachable for
		// up to a minute after connectivity comes back. Async for the same
		// reason PullAsync is: a slow or stuck account server must not block
		// relay registration or an in-flight round.
		go d.directReconciler.reconcileOnce(ctx)
		// 连上账号中继就整份报一次设备情况(规格「上报时机」)。失败只记日志,由
		// 下一次触发重试 —— server 可能还没有这个端点。
		if !paused {
			go func() { _ = d.deviceFacts.Connected(ctx) }()
		}
	}, nil)
	// 本机探测结果变了(装了 / 升级了 CLI、登录态变化)就报一次;内容没变不发请求。
	go func() {
		ticker := time.NewTicker(devicefacts.ChangeCheckInterval)
		defer ticker.Stop()
		d.runAccountChecks(ctx, ticker.C)
	}()
	// 账号信号(决策 13)不再是一条独立连接:它现在是同一条中继连接上的保留通道,
	// 由 serveRelayChannels → serveAccountSignal 消费,天然只在 auth.account 握手
	// 成功之后才可能出现——不需要再像旧的 /v1/account/channel 那样额外等
	// awaitLogin。未登录的 daemon 上,relayServerURL() 返回空串,hub 连不上,
	// 保留通道自然也不会出现。
}

func (d *Daemon) runAccountJobsWhenLoggedIn(ctx context.Context, stopRelay context.CancelFunc) {
	if !d.awaitLogin(ctx) {
		return
	}
	// The credential refresher keeps the minute-lived access token ahead of
	// expiry; a permanently dead refresh token cancels the hub link so a
	// doomed relay is not kept alive forever (R4/R14). It never propagates
	// to Run — local sessions and LAN stay healthy either way.
	go d.runCredentialRefresh(ctx, stopRelay)
	// Task 7 (D12): the periodic direct-credential reconciliation. Started
	// only once this daemon is logged in — before that, DirectCredentials is
	// always empty and relayServerURL()/currentAccessToken() resolve empty,
	// so an earlier start would still be a no-op, but starting it here keeps
	// it symmetric with the credential refresher above.
	go d.directReconciler.run(ctx)
}

// awaitLogin 阻塞到这台 daemon 登录,返回 false 表示 ctx 先结束了。未登录期间
// 周期性重读 state.json:登录可能是另一个进程(`agentred login`)写下的。
func (d *Daemon) awaitLogin(ctx context.Context) bool {
	for {
		if d.state.IsLoggedIn() {
			return true
		}
		if _, err := d.state.AdoptLoginFromDisk(); err != nil {
			log.Printf("daemon.awaitLogin: re-read state.json failed: %v", err)
		}
		if d.state.IsLoggedIn() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(loginPollInterval):
		}
	}
}

// runCredentialRefresh launches the R4/R14 credential refresher for the daemon's
// lifetime. stopRelay is invoked only when the refresh token is permanently dead
// (expired or revoked): the relay link is doomed because the access token can no
// longer be renewed, so the hub link is canceled rather than kept retrying a
// dead connection forever. Local sessions and the LAN server are unaffected.
func (d *Daemon) runCredentialRefresh(ctx context.Context, stopRelay context.CancelFunc) {
	d.credRefresher.run(ctx, stopRelay)
}

// refreshAccountCredential is the Mode C introspection's refresh hook: when the
// account server rejects the daemon's own token (HTTP 401), it goes through the
// same single-flighted refreshNow as the relay link. A permanently rejected
// refresh leaves this daemon unable to verify anyone until it logs in again,
// which the handshake reports as auth.ErrReceiverNotReady; any other failure is
// transient.
func (d *Daemon) refreshAccountCredential(ctx context.Context) error {
	err := d.credRefresher.refreshNow(ctx)
	if errors.Is(err, relaytransport.ErrRelayCredentialRejected) {
		return fmt.Errorf("%w: %w", auth.ErrReceiverNotReady, err)
	}
	return err
}

// defaultRefreshMargin is how long before AccessTokenExpiresAt the daemon
// proactively refreshes. Task 16 makes the access TTL minute-level; a two-minute
// margin keeps the relay link comfortably ahead of expiry.
const defaultRefreshMargin = 2 * time.Minute

const (
	refreshRetryInitial = time.Second
	refreshRetryMax     = time.Minute
)

func defaultRefreshBackoff(failures int) time.Duration {
	delay := refreshRetryInitial
	for range failures {
		if delay >= refreshRetryMax/2 {
			delay = refreshRetryMax
			break
		}
		delay *= 2
	}
	return delay
}

// credentialRefresher keeps the account relay link alive (R4/R14): the access
// token is minute-lived and must be renewed well before it expires or the hub
// link dies permanently. It exchanges the stored refresh token at the server's
// refresh endpoint, persists the rotated credential, and lets the HubLink
// re-resolve the freshest access token at each dial. Refresh failures never
// propagate to the daemon run loop — the loop logs and retries with backoff.
type credentialRefresher struct {
	state      *state.State
	serverURL  string
	httpClient *http.Client

	now       func() time.Time
	wait      func(context.Context, time.Duration) error
	backoff   func(int) time.Duration
	margin    time.Duration
	logf      func(format string, args ...any)
	onRevoked func()

	// refreshNowMu/refreshNowCall single-flight refreshNow (P2/task 2): a
	// concurrent second caller — e.g. two 401s racing on the relay link, or a
	// 401 landing while the scheduled loop in run() already has a refresh in
	// flight — must not fire a second HTTP round trip against the same refresh
	// token. It waits for the one in flight and shares its result instead.
	refreshNowMu   sync.Mutex
	refreshNowCall *refreshNowCall
}

// refreshNowCall is the in-flight/most-recent call shared by refreshNow's
// single flight: every caller that joins it waits on done, then reads err.
type refreshNowCall struct {
	done chan struct{}
	err  error
}

func newCredentialRefresher(st *state.State, serverURL string) *credentialRefresher {
	return &credentialRefresher{
		state:      st,
		serverURL:  serverURL,
		httpClient: &http.Client{Timeout: 15 * time.Second},
		now:        time.Now,
		wait:       waitForRefresh,
		backoff:    defaultRefreshBackoff,
		margin:     defaultRefreshMargin,
		logf:       log.Printf,
	}
}

// run refreshes until ctx is canceled or the refresh token is permanently dead.
func (r *credentialRefresher) run(ctx context.Context, stopRelay context.CancelFunc) {
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		credential := r.state.Snapshot().Credential
		now := r.now()
		if credential.RefreshToken == "" {
			// 凭据里没有刷新令牌（可选字段）：没有可续期的东西。不动中继——
			// 它继续用手上那个 access token，一条还能用的链路不值得拆掉。
			r.logf("daemon.refresh: no refresh token; relay renewal disabled")
			return
		}
		if credential.RefreshTokenExpiresAt > 0 && now.Unix() >= credential.RefreshTokenExpiresAt {
			r.logf("daemon.refresh: refresh token expired at %d; relay renewal stopped (LAN unaffected)",
				credential.RefreshTokenExpiresAt)
			if r.onRevoked != nil {
				r.onRevoked()
			}
			stopRelay()
			return
		}
		delay := r.nextRefreshIn(credential, now)
		if err := r.wait(ctx, delay); err != nil {
			return
		}

		// Retry transient failures with backoff without re-entering the schedule
		// wait: the access token is still due until a refresh succeeds. Only a
		// permanent grant rejection (invalid_grant) stops the loop. refreshNow
		// does the HTTP round trip, the single-flighting shared with the relay
		// link's 401 path (P2/task 2), and — on success — the persistence.
		err := r.refreshNow(ctx)
		for err != nil && !errors.Is(err, relaytransport.ErrRelayCredentialRejected) {
			r.logf("daemon.refresh: refresh failed; retrying: %v", err)
			if err := r.wait(ctx, r.backoff(failures)); err != nil {
				return
			}
			failures++
			err = r.refreshNow(ctx)
		}
		if err != nil {
			r.logf("daemon.refresh: refresh token rejected by server; relay renewal stopped (LAN unaffected): %v", err)
			stopRelay()
			return
		}
		failures = 0
	}
}

// refreshNow performs a single, single-flighted credential refresh (P2/task
// 2). It is the shared entry point for two triggers that must never race each
// other over the same stored refresh token: the relay link calls it once when
// a dial is rejected with HTTP 401, instead of falling straight into the
// permanent "needs re-login" state; run's scheduled loop above calls it too.
// A concurrent second caller — two 401s racing, or a 401 landing while the
// scheduled refresh is already in flight — waits for the one in flight and
// shares its result instead of spending a second, possibly already-rotated,
// refresh token.
//
// nil means the credential was rotated and persisted: the caller may retry
// (redial) immediately. An error wrapping relaytransport.ErrRelayCredentialRejected
// means the refresh grant was permanently rejected (expired/revoked/replay, or
// there was no refresh token to try) — the caller must treat this exactly like
// an unrefreshed 401: relay renewal is dead until a human logs in again. Any
// other error is transient (network/5xx) and must be retried, never treated as
// permanent.
func (r *credentialRefresher) refreshNow(ctx context.Context) error {
	r.refreshNowMu.Lock()
	if call := r.refreshNowCall; call != nil {
		r.refreshNowMu.Unlock()
		<-call.done
		return call.err
	}
	call := &refreshNowCall{done: make(chan struct{})}
	r.refreshNowCall = call
	r.refreshNowMu.Unlock()

	call.err = r.doRefreshNow(ctx)

	r.refreshNowMu.Lock()
	r.refreshNowCall = nil
	r.refreshNowMu.Unlock()
	close(call.done)
	return call.err
}

// doRefreshNow is refreshNow's actual work, run by exactly one caller per
// single-flighted round trip.
func (r *credentialRefresher) doRefreshNow(ctx context.Context) error {
	credential := r.state.Snapshot().Credential
	if credential.RefreshToken == "" {
		if r.onRevoked != nil {
			r.onRevoked()
		}
		return fmt.Errorf("%w: no refresh token to retry with", relaytransport.ErrRelayCredentialRejected)
	}
	if credential.RefreshTokenExpiresAt > 0 && r.now().Unix() >= credential.RefreshTokenExpiresAt {
		if r.onRevoked != nil {
			r.onRevoked()
		}
		return fmt.Errorf("%w: refresh token expired at %d", relaytransport.ErrRelayCredentialRejected,
			credential.RefreshTokenExpiresAt)
	}
	token, permanent, err := r.refreshOnce(ctx, credential.RefreshToken)
	if err != nil {
		if permanent {
			if r.onRevoked != nil {
				r.onRevoked()
			}
			return fmt.Errorf("%w: %v", relaytransport.ErrRelayCredentialRejected, err)
		}
		return err
	}
	rotated := state.AccountCredential{
		DeviceID:              credential.DeviceID,
		AccessToken:           token.AccessToken,
		AccessTokenExpiresAt:  r.now().Add(time.Duration(token.ExpiresIn) * time.Second).Unix(),
		RefreshToken:          token.RefreshToken,
		RefreshTokenExpiresAt: r.now().Add(time.Duration(token.RefreshExpiresIn) * time.Second).Unix(),
	}
	r.state.Mutate(func(s *state.State) { s.Credential = rotated })
	if err := r.state.Save(); err != nil {
		r.logf("daemon.refresh: persist refreshed credential: %v", err)
	}
	return nil
}

// nextRefreshIn schedules the next proactive refresh well before the access
// token expires (defaultRefreshMargin). An already-due token refreshes now.
func (r *credentialRefresher) nextRefreshIn(credential state.AccountCredential, now time.Time) time.Duration {
	if credential.AccessTokenExpiresAt <= 0 {
		return r.margin
	}
	remaining := time.Unix(credential.AccessTokenExpiresAt, 0).Sub(now)
	delay := remaining - r.margin
	if delay < 0 {
		return 0
	}
	return delay
}

type refreshTokenResponse struct {
	AccessToken      string `json:"access_token"`
	ExpiresIn        int    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int    `json:"refresh_expires_in"`
}

// refreshOnce exchanges a refresh token for a fresh access token plus a rotated
// refresh token. permanent reports an unrecoverable grant failure (expired /
// revoked / replay) — the loop must stop, not retry, and the relay is dead.
// Network errors and server 5xx are transient and retried by the caller.
func (r *credentialRefresher) refreshOnce(ctx context.Context, refreshToken string) (*refreshTokenResponse, bool, error) {
	body, err := json.Marshal(map[string]string{"refresh_token": refreshToken})
	if err != nil {
		return nil, false, fmt.Errorf("encode refresh request: %w", err)
	}
	endpoint := strings.TrimRight(r.serverURL, "/") + "/v1/oauth/token/refresh"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("build refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("refresh request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false, fmt.Errorf("read refresh response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		var oauthErr struct {
			Code        string `json:"error"`
			Description string `json:"error_description"`
		}
		if cagoenvelope.Decode(payload, &oauthErr) == nil && oauthErr.Code != "" {
			return nil, oauthErr.Code == "invalid_grant",
				fmt.Errorf("refresh rejected: %s: %s", oauthErr.Code, oauthErr.Description)
		}
		return nil, false, fmt.Errorf("refresh endpoint returned %s", resp.Status)
	}
	var token refreshTokenResponse
	if err := cagoenvelope.Decode(payload, &token); err != nil {
		return nil, false, fmt.Errorf("parse refresh response: %w", err)
	}
	if token.AccessToken == "" || token.RefreshToken == "" || token.ExpiresIn <= 0 || token.RefreshExpiresIn <= 0 {
		return nil, false, fmt.Errorf("refresh endpoint returned an invalid token payload")
	}
	return &token, false, nil
}

func waitForRefresh(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// directReconcileInterval is the reconciliation cadence (D12): the same
// one-minute period the retired revocation poller ran on.
const directReconcileInterval = time.Minute

// directReconcileDesktopKind is the GET /v1/devices item kind that vouches
// for a desktop's local direct credential; any other kind reporting the same
// fingerprint (which should not happen — fingerprints are unique per device)
// is not evidence the desktop itself is still active.
const directReconcileDesktopKind = "desktop"

// directDeviceListResponseLimit bounds one GET /v1/devices response body.
const directDeviceListResponseLimit = 1 << 20

// errDirectReconcileUnauthorized marks a 401 from GET /v1/devices: the
// daemon's own device access token was rejected, distinct from every other
// failure shape because it alone is worth one refresh-and-retry.
var errDirectReconcileUnauthorized = errors.New("daemon.directReconcile: account server rejected the daemon's own access token")

// deviceListItem is one entry of the account server's GET /v1/devices
// response, mirroring the fields internal/service/server_svc/devices.go
// decodes on the desktop side. Only the fields task 7 consumes are declared.
type deviceListItem struct {
	Fingerprint string `json:"fingerprint"`
	Kind        string `json:"kind"`
	Status      int    `json:"status"`
}

// directCredentialReconciler implements D12/D13: it periodically compares
// state.DirectCredentials against the account server's device list and
// deletes the local direct credential of any desktop fingerprint that is no
// longer listed, or listed but not active. A pull that cannot reach or
// authenticate to the server changes nothing (D13) — the caller always
// retries on the next tick rather than treating "unreachable" as "revoked".
type directCredentialReconciler struct {
	state       *state.State
	http        *http.Client
	serverURL   func() string
	accessToken func() string
	// refresh refreshes the daemon's own device credential once, after the
	// account server rejected it with HTTP 401 — the same single-flighted
	// entry point the relay link's 401 path and Mode C introspection share.
	refresh  func(context.Context) error
	wait     func(context.Context, time.Duration) error
	interval time.Duration
	logf     func(format string, args ...any)
}

// newDirectCredentialReconciler wires a directCredentialReconciler to its
// host: serverURL/accessToken resolve the daemon's own identity at every
// tick (never captured once), and refresh is the shared single-flighted
// refresh entry point (task 2's (*credentialRefresher).refreshNow).
func newDirectCredentialReconciler(st *state.State, serverURL, accessToken func() string, refresh func(context.Context) error) *directCredentialReconciler {
	return &directCredentialReconciler{
		state:       st,
		http:        &http.Client{Timeout: 15 * time.Second},
		serverURL:   serverURL,
		accessToken: accessToken,
		refresh:     refresh,
		wait:        waitForRefresh,
		interval:    directReconcileInterval,
		logf:        log.Printf,
	}
}

// run reconciles once every r.interval until ctx is canceled. It never stops
// permanently on its own (unlike the credential refresher): a logged-out
// daemon simply resolves an empty server URL/access token at every tick and
// reconcileOnce makes no request at all, per D13's "no server, no change".
func (r *directCredentialReconciler) run(ctx context.Context) {
	for {
		if err := r.wait(ctx, r.interval); err != nil {
			return
		}
		r.reconcileOnce(ctx)
	}
}

// reconcileOnce performs one GET /v1/devices round trip and applies it.
// Any failure to reach a usable answer — network error, timeout, non-2xx
// status other than 401, a malformed body, or a 401 whose single refresh
// attempt also fails — leaves every stored direct credential untouched and
// logs at Warn; the next tick or reconnect tries again (D13). Credentials and
// tokens are never logged, only counts and error shapes.
func (r *directCredentialReconciler) reconcileOnce(ctx context.Context) {
	// Only credentials already on file when the list is requested can be judged
	// by its answer: one issued while the request is in flight belongs to a
	// desktop that list may predate, so its absence observed nothing about it.
	onFile := r.state.Snapshot().DirectCredentials
	if len(onFile) == 0 {
		return
	}
	devices, err := r.fetchDevices(ctx)
	if errors.Is(err, errDirectReconcileUnauthorized) {
		if refreshErr := r.refresh(ctx); refreshErr != nil {
			r.logf("daemon.directReconcile: own access token rejected and refresh failed; keeping local direct credentials: %v", refreshErr)
			return
		}
		devices, err = r.fetchDevices(ctx)
	}
	if err != nil {
		r.logf("daemon.directReconcile: account server unreachable; keeping local direct credentials: %v", err)
		return
	}
	r.apply(ctx, onFile, devices)
}

// fetchDevices resolves the daemon's current server/token and performs one
// GET /v1/devices round trip. Returning errDirectReconcileUnauthorized lets
// reconcileOnce distinguish "worth one refresh-and-retry" from every other
// failure, which is otherwise handled identically (keep everything, retry
// later).
func (r *directCredentialReconciler) fetchDevices(ctx context.Context) ([]deviceListItem, error) {
	serverURL := ""
	if r.serverURL != nil {
		serverURL = strings.TrimRight(strings.TrimSpace(r.serverURL()), "/")
	}
	token := ""
	if r.accessToken != nil {
		token = r.accessToken()
	}
	if serverURL == "" || token == "" {
		// Not logged in (or no server configured yet): nothing to reconcile
		// against, and no request is made — D13 extends to "no answer at all".
		return nil, errors.New("daemon.directReconcile: no account server or access token available")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/v1/devices", http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, directDeviceListResponseLimit))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errDirectReconcileUnauthorized
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("daemon.directReconcile: account server returned status %d", resp.StatusCode)
	}
	var body struct {
		// A pointer tells an absent list (not the contract — nothing observed) from
		// an empty one (the account has no devices).
		Devices *[]deviceListItem `json:"devices"`
	}
	if err := cagoenvelope.Decode(payload, &body); err != nil {
		return nil, fmt.Errorf("daemon.directReconcile: malformed device list response: %w", err)
	}
	if body.Devices == nil {
		return nil, errors.New("daemon.directReconcile: malformed device list response: no device list")
	}
	return *body.Devices, nil
}

// apply deletes the local direct credential of every desktop fingerprint in
// onFile — the credentials stored when fetched was requested — that fetched
// does not vouch for (D12). It names only those fingerprints rather than
// replacing the whole map, so a credential EnsureDirectCredential issues after
// the request went out is never judged by this answer and survives untouched;
// State's own mutex still serializes the two calls.
func (r *directCredentialReconciler) apply(ctx context.Context, onFile map[string]state.DirectCredential, fetched []deviceListItem) {
	active := make(map[string]bool, len(fetched))
	for _, device := range fetched {
		if device.Kind == directReconcileDesktopKind && device.Status == consts.ACTIVE {
			active[device.Fingerprint] = true
		}
	}
	var stale []string
	for fingerprint := range onFile {
		if !active[fingerprint] {
			stale = append(stale, fingerprint)
		}
	}
	if len(stale) == 0 {
		return
	}
	if err := r.state.DeleteDirectCredentials(stale...); err != nil {
		r.logf("daemon.directReconcile: delete stale direct credentials failed: %v", err)
		return
	}
	logger.Ctx(ctx).Info("daemon.directReconcile: removed local direct credentials for desktops revoked or removed from the account",
		zap.Int("count", len(stale)))
}

// serveRelayChannels turns server-initiated virtual channels into the same
// connection shape the LAN server creates. The channel ID and relay envelope
// end at the Multiplexer boundary: Conn and every registered handler see only
// a FrameConn.
//
// 保留号(relaytransport.SignalChannelID,决策 13/14)是一个例外:它不是一条 RPC
// 连接,服务端也从不在它上面完成 auth.pair / auth.connect 握手——把它交给
// protorpc.NewConn 只会让第一帧的协议解码失败。它交给 serveAccountSignal,而不是
// RPC 注册表。
func (d *Daemon) serveRelayChannels(ctx context.Context, mux *relaytransport.Multiplexer) {
	for {
		select {
		case <-ctx.Done():
			return
		case channel := <-mux.Accept():
			if channel == nil {
				return
			}
			if channel.ID() == relaytransport.SignalChannelID {
				go d.serveAccountSignal(ctx, channel)
				continue
			}
			conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(channel), d.protobufRegistry.Clone())
			d.bindProtobufConn(conn)
			go conn.Serve(ctx)
		}
	}
}

// serveAccountSignal consumes the reserved account-signal channel (决策 13):
// it replaces enginesnapshot.Manager's own dial + retry loop against the now
// deleted /v1/account/channel endpoint. The channel is server-opened and
// only-out — a read failure or an empty payload both mean "this channel is
// gone" (the same convention ordinary relay channels use for a close frame),
// and either one simply ends this goroutine; the account still gets refreshed
// on the next relay reconnect (PullAsync("relay_connected"), see
// startEngineSnapshotPulls) or the next time the server reopens the channel.
//
// 未知帧被忽略而不是断开:通道日后会承载别的信号种类,旧的 daemon 构建不该因此
// 判死这条它还认得的通道(与 accountchan_svc 包注释「它可以不可靠」同一前提)。
func (d *Daemon) serveAccountSignal(ctx context.Context, channel relaytransport.PayloadChannel) {
	for {
		payload, err := channel.ReadPayload()
		if err != nil {
			return
		}
		if len(payload) == 0 {
			return
		}
		if providerKeys, revoked := decodeLeaseRevoked(payload); revoked {
			// 设备被移除、供应商被删或改了 key:内存里的租约立即作废,下次要用时重新申请。
			d.leases.Revoke(providerKeys...)
			continue
		}
		frame, known, err := localsync.DecodeAccountChannelFrame(payload)
		if err != nil || !known {
			continue
		}
		// 设备上线通知只让桌面端重读设备清单；只有 sync_version 说明账号快照变了。
		if frame.Type != localsync.AccountChannelSyncVersion {
			continue
		}
		d.engineSnapshot.PullAsync(ctx, "account_signal")
	}
}

// decodeLeaseRevoked recognizes the account channel's lease-revoked signal
// (syncwire.AccountSignalLeaseRevoked, carried as Notification.account_lease_revoked)
// and returns the providers it names; none means every lease.
func decodeLeaseRevoked(payload []byte) ([]string, bool) {
	var envelope agentrewire.WireFrame
	if err := proto.Unmarshal(payload, &envelope); err != nil {
		return nil, false
	}
	revoked := envelope.GetNotification().GetAccountLeaseRevoked()
	if revoked == nil {
		return nil, false
	}
	return revoked.GetProviderKeys(), true
}

// bindProtobufConn is called once per LAN or relay connection.
// 挂载 runtime.* 13 个 RPC 到这条连接的私有 registry。RuntimeHandlers 持有 per-session backend
// type cache,所以是 per-conn 构造的;会话通知**不**推回「这条」连接 —— 它在发送那一刻
// 按会话解析属主连接(见 notifierForPeer / connRegistry),因为 fanout goroutine 会活过
// 这条连接。
//
// bindProtobufConn 跑在鉴权**之前**(它是 OnConn 回调,auth.pair / auth.connect / auth.account 是之后才到的
// RPC),所以这里**不**把连接登记成推送目标 —— 登记只发生在鉴权成功那一刻,会话认领
// 更要等到它真为某条会话发 runtime.*,否则一条从不认证的连接就能顶掉正主。
func (d *Daemon) newRuntimeHandlers() *handlers.RuntimeHandlers {
	return handlers.NewRuntimeHandlers(handlers.RuntimeDeps{
		// 会话通知的推送目标在发送那一刻按会话解析,不捕获 n:RuntimeHandlers 是
		// per-conn 的,而它起的 fanout goroutine 会活过这条连接。
		NotifyFor:  d.notifierForPeer,
		Transcript: d.transcript,
		// 同一份转录仓储的轮外那一格:后台任务的终态晚于发起它的那一轮到达时,据它找回
		// 那张派遣卡所在的消息。
		SubagentCards: d.subagentCards,
		// 点停止而 agent 已不在:按 task_id 找到那张卡并收尾。
		CardSettle: d.cardSettle,
		TaskCards:  d.taskCards,
		// agent 进程退出:列出这条对话里没有结果的卡,按归属收尾。归属表与退出收尾跨连接共用。
		OpenCards: d.openCards,
		Processes: d.processes,
		Work:      d.work,
		Sessions:  d.sessionStore,
		// R17:queuedID → 提交方对端映射是 Daemon 级的 —— Steer RPC 可能落在任意一条
		// 连接(同设备多条连接 / 他端接管),而 SteerConsumed 由发起会话那条连接的
		// fanout 发出,两者必须共享同一张表。
		SteerSource: d.steerSource,
		// 同一个仓储的读侧:提交决策解不出会话时,靠它区分「轮次真的结束了」与
		// 「这个 handler 从没拥有过这条会话」(见 idempotentSubmitResult)。
		SessionQuery:       d.sessionStore,
		Gateway:            d.gateway,
		Lookup:             d.providerLookup(),
		Usage:              d.usageBook,
		SharesAccount:      d.sharesAccount,
		LoggedInAccountID:  d.loggedInAccountID,
		AccountData:        d.syncGate,
		GenerationRegistry: d.generations,
		Ctl:                d.ctl,
		CLIPathForRuntime:  d.engineSnapshot.ResolveCLIPath,
		// 账号级引擎配置与这台设备按运行时的 CLI 覆盖是两条路:前者整份替换独占设置
		// (账号侧派发只点名引擎配置),后者只改可执行文件路径。
		EngineProfileForSyncID: d.engineSnapshot.ResolveEngineProfile,
		// 「被删配置的最后一份副本」只经这条钉住解析路交出去:已钉住它的会话按最后的
		// 设置继续,新会话拿不到(见 enginesnapshot.ResolvePinnedEngineProfile)。
		PinnedEngineProfileForSyncID: d.engineSnapshot.ResolvePinnedEngineProfile,
		// 快照的成员一节:只点名引擎配置的一轮据此叠上成员的模型 / 力度覆盖。
		MemberForSyncID: d.engineSnapshot.ResolveMember,
		ConversationExists: func(ctx context.Context, conversationID string) (bool, error) {
			_, found, err := d.sessionStore.OwnerOf(ctx, conversationID)
			return found, err
		},
		// 桌面端经直连随一轮附带的租约,只在这一轮里有效。
		RunLeases: d.leases,
		// 已登录 agentred 的本机插件 MCP 注入、技能提示词与事件发布；未登录时均返回空。
		PluginMCP: func() func(context.Context, plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
			if d.plugins == nil {
				return nil
			}
			return d.plugins.BuildTurnMCP
		}(),
		PluginSkillsPrompt: func() func(context.Context, plugingate.Session) string {
			if d.plugins == nil {
				return nil
			}
			return d.plugins.SkillsPrompt
		}(),
		HasPluginSessionSnapshot: func() func(string) bool {
			if d.plugins == nil {
				return nil
			}
			return d.plugins.HasSessionSnapshot
		}(),
		SessionSuppressesUISkills: d.sessionSuppressesUISkills,
		PluginEvents: func() handlers.PluginEventSink {
			if d.plugins == nil {
				return nil
			}
			return d.plugins
		}(),
	})
}

// defaultDaemonDeviceName 返回本机在账号设备列表里上报的显示名（与 agentred login 一致，
// 取不到时留空，不把设备指纹当显示名）。
func defaultDaemonDeviceName() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(host)
}

// pluginOrTunnelMCPHandler 把 /mcp/plugin/* 在本机插件闸门与桌面 MCP 隧道之间分流：
// 未登录时或请求带有桌面隧道参数 peerFingerprint 时交回桌面隧道，其余由本机闸门处理。
func (d *Daemon) pluginOrTunnelMCPHandler(tunnel http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.plugins == nil || !d.state.IsLoggedIn() || r.URL.Query().Get("peerFingerprint") != "" {
			tunnel.ServeHTTP(w, r)
			return
		}
		d.plugins.GateHandler().ServeHTTP(w, r)
	})
}

// onApprovalWaiting 在 CtlSessions 挂起审批卡（插件工具审批或控制台写入审批）时发布 session.waiting 事件。
func (d *Daemon) onApprovalWaiting(conversationID string, blk *transcriptblocks.ToolApprovalBlock) {
	if d.plugins == nil || blk == nil || !d.state.IsLoggedIn() {
		return
	}
	ev := pluginevents.Event{
		Kind:           pluginevents.KindSessionWaiting,
		ConversationID: conversationID,
		Pending: &pluginevents.PendingInfo{
			RequestID: blk.RequestID,
			Type:      pluginevents.PendingTypeApproval,
			Tool:      blk.ToolName,
			Summary:   formatApprovalPendingSummary(blk),
			Options:   append([]string(nil), blk.Offers...),
		},
	}
	if d.db != nil && conversationID != "" {
		ctx := dbpkg.WithContextDB(context.Background(), d.db)
		if row, err := session_repo.Session().FindByConversation(ctx, conversationID); err == nil && row != nil {
			ev.Title = row.Title
			if row.AgentSyncID != "" {
				ev.Agent = &pluginevents.AgentRef{SyncID: row.AgentSyncID}
			}
		}
	}
	d.plugins.PublishEvent(ev)
}

const maxApprovalPendingSummaryBytes = 2048

// formatApprovalPendingSummary 为 session.waiting 构造有界（≤ 2 KiB，UTF-8 字符边界）的审批摘要：
// 控制台写入审批卡优先复用既有 CtlApprovalInput.Command 摘要，其余工具回退到有界 JSON。
func formatApprovalPendingSummary(blk *transcriptblocks.ToolApprovalBlock) string {
	if blk == nil {
		return ""
	}
	if blk.ToolKey == agenttool.KeyCtl {
		if in, err := transcriptblocks.ParseCtlApprovalInput(blk.ToolInput); err == nil {
			if cmd := strings.TrimSpace(in.Command); cmd != "" {
				return truncateUTF8Bytes(cmd, maxApprovalPendingSummaryBytes)
			}
		}
	}
	if len(blk.ToolInput) == 0 {
		return ""
	}
	raw, err := json.Marshal(blk.ToolInput)
	if err != nil {
		return ""
	}
	return truncateUTF8Bytes(string(raw), maxApprovalPendingSummaryBytes)
}

// shutdown 是关机时的收尾,分两段,各有各的时限、谁也占不了谁的:
//
//  1. 结束 agent(stopAgents):先不再开新轮次 / goal / 插话补发 / agent 进程,再让所有
//     agent 共用 agentruntime.ShutdownTimeout(5 秒)收尾 —— 池里常驻的、按需起的、Pi、
//     注册了 AllSessionsCloser 的后端一并在内。
//  2. 清理连接(closeRuntimeConnections):daemonConnectionCleanupTimeout(3 秒)。
//
// 从前两段共用一个 3 秒的上下文:连接清理先占掉它,agent 就只剩零头;而且那一版只会
// 关池,不会终止池外在跑的进程。agent 先于连接:此时连接还在,收尾中的事件仍能送出去,
// 但被收尾打断的轮次不再报终态(见 handlers 的 interruptedByShutdown)。ctx 只提供上下文
// 的值,不提供截止时间 —— 调用方传进来的时限已用尽,也不影响两段各自的预算。
func (d *Daemon) shutdown(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	d.stopAgents(ctx)
	cleanupCtx, cancel := context.WithTimeout(ctx, daemonConnectionCleanupTimeout)
	defer cancel()
	if err := d.closeRuntimeConnections(cleanupCtx); err != nil {
		log.Printf("daemon.shutdown: connection cleanup failed errorType=%T", err)
	}
	if d.plugins != nil {
		pluginCtx, pluginCancel := context.WithTimeout(ctx, defaultPluginSettleTimeout)
		defer pluginCancel()
		if err := d.plugins.Close(pluginCtx); err != nil {
			log.Printf("daemon.shutdown: plugin shutdown failed errorType=%T", err)
		}
	}
	if d.apps != nil {
		appCtx, appCancel := context.WithTimeout(ctx, defaultPluginSettleTimeout)
		defer appCancel()
		if err := d.apps.Close(appCtx); err != nil {
			log.Printf("daemon.shutdown: app shutdown failed errorType=%T", err)
		}
	}
}

// stopAgents 开始收尾并结束所有 agent。shutdownAgents 自己按 ShutdownTimeout 返回;
// agentStopHardLimit 是它之上的最后一道防线,它卡住时放弃等待,让连接清理照常进行。
func (d *Daemon) stopAgents(ctx context.Context) {
	agentruntime.BeginShutdown()
	// 两个包级接缝都在启动 goroutine 之前读成局部值:硬时限触发后 goroutine 仍可能卡着,
	// 它不能再碰包级变量(否则与调用方事后还原接缝的写入构成数据竞争)。
	stop, hardLimit := shutdownAgents, agentStopHardLimit
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop(ctx)
	}()
	timer := time.NewTimer(hardLimit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		log.Printf("daemon.shutdown: agent stop exceeded its hard limit")
	}
}

func (d *Daemon) closeRuntimeConnections(ctx context.Context) error {
	type ownedRuntime struct {
		connection connection.Conn
		handler    *handlers.RuntimeHandlers
	}
	d.runtimeMu.RLock()
	owned := make([]ownedRuntime, 0, len(d.runtimeHandlers))
	for connection, runtimeHandler := range d.runtimeHandlers {
		owned = append(owned, ownedRuntime{connection: connection, handler: runtimeHandler})
	}
	d.runtimeMu.RUnlock()
	for _, current := range owned {
		_ = current.connection.Close()
	}
	results := make(chan error, len(owned))
	for _, current := range owned {
		go func(runtimeHandler *handlers.RuntimeHandlers) {
			results <- runtimeHandler.Shutdown(ctx)
		}(current.handler)
	}
	var cleanupErr error
	for range owned {
		select {
		case err := <-results:
			if err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		case <-ctx.Done():
			return errors.Join(cleanupErr, ctx.Err())
		}
	}
	return cleanupErr
}

// openDB opens agentred's own SQLite handle at <dataDir>/agentred.db (state.Load
// already created dataDir with 0700 before this is called). Deliberately a
// plain gorm.Open — not a cago db.Database() component — because cago's
// database/db package only exports a package-level Default()/SetDefault();
// there is no way to obtain a handle from it without writing that global,
// which this package must not do (see the db field's doc comment).
func openDB(dataDir string) (*gorm.DB, error) {
	dbPath := filepath.Join(dataDir, dbFileName)
	// _txlock=immediate 与 internal/bootstrap/cago.go 的 sqliteDSN 同一条理由:默认的
	// deferred 事务读时只拿快照、写时才升级取锁,而快照已过期的升级 SQLite 不调用 busy
	// handler、当场报 database is locked。取号(SELECT MAX → INSERT)与开轮建行都是先读
	// 后写,流式取号与补齐编号一撞就中。immediate 让事务在 BEGIN 时就取写锁,冲突在
	// busy handler 上排队。
	//
	// 不带 busy_timeout:glebarez 驱动在每个连接建立时无条件执行 pragma BUSY_TIMEOUT(5000)
	// (理由同 sqliteDSN 的注释),这个 DSN 参数从未改变过任何行为。
	//
	// WAL 不是调优,是这个库的工作负载本身要求的:写侧是轮内每个定稿时刻一次 checkpoint
	// 事务,读侧是 session.pull 的翻页补齐 —— 一段开着的读事务。回滚日志模式下两者互斥:
	// 读事务持 SHARED,写事务提交要 EXCLUSIVE,于是写方只能在 busy_timeout 上干等 5 秒,
	// 超时那次写入就失败了(R3)。WAL 下读方读快照、写方追加,谁也不挡谁。
	//
	// synchronous(NORMAL): SQLite 默认的 FULL 档在 WAL 下每次提交都 fsync WAL,实测每次
	// 提交约 603µs,NORMAL 档约 213µs。WAL + NORMAL 仍然崩溃安全:进程崩溃不损坏数据库,
	// 只在断电/内核崩溃时可能丢最后若干已提交事务。与 internal/bootstrap/cago.go 的
	// sqliteDSN 同源取舍。
	//
	// journal_size_limit(67108864): 检查点把 WAL 并回主库之后把 -wal 文件截回 64 MiB 以内。
	// SQLite 默认不限,一段开着的补齐读挡住检查点期间累积的 WAL、或一次大写入撑大的 WAL
	// 会永远留在磁盘上(桌面端实测 1.38 GB)—— 与 internal/bootstrap/cago.go 的 sqliteDSN
	// 同一条理由、同一个上限。
	dsn := dbPath + "?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(67108864)"
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{})
}

// dbSidecarSuffixes 是 SQLite 在主库文件旁边开的两个附属文件。WAL 模式下新写入先落在
// -wal 上(checkpoint 之后才并回主库),只统计主库文件会让「库有多大」在最该看见增长的
// 时刻纹丝不动。
var dbSidecarSuffixes = []string{"-wal", "-shm"}

// dbPath 是这台 daemon 的库文件位置(openDB 打开的那一个)。
func (d *Daemon) dbPath() string {
	return filepath.Join(d.opts.DataDir, dbFileName)
}

// DBStat 交出库文件的路径与体量,喂给两处状态查询(IPC 的 /local/status 与 RPC 的
// health.ping)。统计不到的文件按 0 计:体量是给人看的参考值,读不到某个旁文件不该
// 让一次状态查询失败。
func (d *Daemon) DBStat() handlers.DBStat {
	path := d.dbPath()
	stat := handlers.DBStat{Path: path}
	if fi, err := os.Stat(path); err == nil {
		stat.SizeBytes = fi.Size()
	}
	for _, suffix := range dbSidecarSuffixes {
		if fi, err := os.Stat(path + suffix); err == nil {
			stat.SizeBytes += fi.Size()
		}
	}
	return stat
}

var _ handlers.DBStatPort = (*Daemon)(nil)

// transcriptStore 是 handlers.TranscriptPort 的 daemon 级实现:把一轮执行的转录写进
// 本实例的库,用的是与桌面端**同一份**消息与块仓储(transcript_repo,决策 8)。
//
// 它自己往 ctx 上注入本 Daemon 的 db 句柄:转录的生产者是脱离请求 ctx 的 fanout
// goroutine(它可能拿到的只是一个裸 ctx),而 daemon 故意不写 db.SetDefault(同进程
// 多个 Daemon 会互相串库,见 Daemon.db 注释),所以句柄只能从这里给。
type transcriptStore struct {
	db *gorm.DB
	// backlog 记着哪些会话开轮时可以跳过补齐编号,与本 Daemon 的 transcriptPurger 共用一份。
	backlog *backlogMemo
	// holds 与本 Daemon 的 durableFrameReader 共用一份,见 frameHolds。
	holds *frameHolds
	// self 是这台 agentred 的指纹,投影用量帧要它(见 usageFrames)。
	self devicefp.Carrier
}

var (
	_ handlers.TranscriptPort   = transcriptStore{}
	_ handlers.SubagentCardPort = transcriptStore{}
)

// StartTurn 落下用户那一行(文本与附件都空时跳过)并建一条空的 assistant 消息。
//
// source 是提交这一轮的对端身份(本机自己发的那一句为空值,不盖任何来源)。
//
// 会话身份是 conversation_id,而共用的消息实体按**本机数字主键**挂靠(决策 9)——
// 翻译在这里做一次,handlers 那一层不认识那个数字。会话行还没建成时交回
// (nil, nil):这一轮的转录就此不落,而不是拿它陪葬打断执行。
func (t transcriptStore) StartTurn(
	ctx context.Context, conversationID, userText string, userBlocks []blocks.ContentBlock,
	source transcript.UserSource,
) (*transcript_entity.Message, *transcript_entity.Message, error) {
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil {
		return nil, nil, err
	}
	if sessionID == 0 {
		return nil, nil, nil
	}
	// 这一轮的帧要接在历史后面取号,所以历史里还没有号的那些帧得先补齐 —— 否则新
	// 内容先占掉小号,历史随后被编到它后面,补齐交出的转录里回答排在提问前面。
	// 补的是同一份(transcript_repo.NumberFrames),与补齐读侧一字不差;已经有号的
	// 一个不动。本进程里上一轮已经收口编完号的会话不再读回整段转录(见 backlogMemo)。
	if skip, since := t.backlog.settled(sessionID); !skip {
		if err := t.numberBacklog(ctx, conversationID, sessionID); err != nil {
			return nil, nil, err
		}
		t.backlog.numbered(sessionID, since)
	}
	var user *transcript_entity.Message
	if userText != "" || len(userBlocks) > 0 {
		if user, err = userMessageRow(sessionID, userText, userBlocks, source); err != nil {
			return nil, nil, err
		}
	}
	assistant := &transcript_entity.Message{SessionID: sessionID, Role: "assistant", BlocksJSON: "[]"}
	// 从这两行落库起,这一轮的帧由发布那一侧编号,直到 ReleaseFrames。
	t.holds.hold(sessionID)
	// 取号与两行建行是一次事务:半截开轮留下的用户那一行没有下文,这一轮也不会再有人给它
	// 发帧,下一次开轮补齐编号时它却会被编进转录、重放给对端。正文在事务外就攒好,
	// 事务只持写锁做取号与落库。
	if err := t.db.Transaction(func(tx *gorm.DB) error {
		txCtx := dbpkg.WithContextDB(ctx, tx)
		seq, err := transcript_repo.Message().NextSeq(txCtx, sessionID)
		if err != nil {
			return err
		}
		if user != nil {
			user.Seq = seq
			if err := transcript_repo.Message().Create(txCtx, user); err != nil {
				return err
			}
			seq++
		}
		assistant.Seq = seq
		return transcript_repo.Message().Create(txCtx, assistant)
	}); err != nil {
		t.holds.release(sessionID)
		return nil, nil, err
	}
	t.backlog.opened(sessionID, assistant.ID)
	return user, assistant, nil
}

// userMessageRow 编出一行还没落库的用户消息,开轮与插话都用它。
//
// 正文走共用的累积器:一句纯文本落成什么块,两个宿主必须一致。附件跟在文本后面进同一行 ——
// AddBlock 会先把文本段 flush 掉再 push,顺序因此与桌面端的 userBlocksForSend 一字不差(决策 3)。
//
// 先过 TurnAttachments:content 是那条消息的**全部**块(桌面端 buildRunRequest 派过来的、插话带着
// 的都是),里面已经含着与 text 同一句话的文本块,直接相加会把这句话落成两个文本块、还多占一个
// 持久帧位。
//
// source 盖进这一行(transcript.StampUserMessage,与桌面端做宿主时同一份):它必须骑在转录里,
// 块→帧投影才把它带给消费方。从前它只挂在另发的那条预览帧上,而预览帧不进转录也不参与补齐 ——
// 补齐重放出来的同一句话于是没有来源。
func userMessageRow(sessionID int64, text string, content []blocks.ContentBlock, source transcript.UserSource) (*transcript_entity.Message, error) {
	acc := turn.New()
	if text != "" {
		acc.AddText(text)
	}
	for _, b := range transcript.TurnAttachments(text, content) {
		acc.AddBlock(b, "")
	}
	msg := &transcript_entity.Message{SessionID: sessionID, Role: "user"}
	if err := msg.SetBlocks(acc.Finalize()); err != nil {
		return nil, err
	}
	stamped, err := transcript.StampUserMessage(msg.BlocksJSON, source)
	if err != nil {
		return nil, err
	}
	msg.BlocksJSON = stamped
	return msg, nil
}

// createSteerRows 从 seq 起给每条插话落一行用户消息。调用方在事务里。
func createSteerRows(txCtx context.Context, sessionID int64, seq int, steers []agentruntime.ConsumedSteer) ([]*transcript_entity.Message, error) {
	users := make([]*transcript_entity.Message, 0, len(steers))
	for i, steer := range steers {
		msg, err := userMessageRow(sessionID, steer.Text, steer.Blocks, transcript.SourceOf(steer))
		if err != nil {
			return nil, err
		}
		msg.Seq = seq + i
		if err := transcript_repo.Message().Create(txCtx, msg); err != nil {
			return nil, err
		}
		users = append(users, msg)
	}
	return users, nil
}

// PrecedeReply 见 handlers.TranscriptPort。
func (t transcriptStore) PrecedeReply(
	ctx context.Context, reply *transcript_entity.Message, steers []agentruntime.ConsumedSteer,
) ([]*transcript_entity.Message, error) {
	var users []*transcript_entity.Message
	before := reply.Seq
	if err := t.db.Transaction(func(tx *gorm.DB) error {
		txCtx := dbpkg.WithContextDB(ctx, tx)
		seq, err := transcript_repo.Message().NextSeq(txCtx, reply.SessionID)
		if err != nil {
			return err
		}
		if users, err = createSteerRows(txCtx, reply.SessionID, seq, steers); err != nil {
			return err
		}
		reply.Seq = seq + len(users)
		return transcript_repo.Message().UpsertBlocks(txCtx, reply, nil, -1)
	}); err != nil {
		reply.Seq = before
		return nil, err
	}
	return users, nil
}

// AppendUserMessages 见 handlers.TranscriptPort。
func (t transcriptStore) AppendUserMessages(
	ctx context.Context, sessionID int64, steers []agentruntime.ConsumedSteer,
) ([]*transcript_entity.Message, error) {
	var users []*transcript_entity.Message
	err := t.db.Transaction(func(tx *gorm.DB) error {
		txCtx := dbpkg.WithContextDB(ctx, tx)
		seq, err := transcript_repo.Message().NextSeq(txCtx, sessionID)
		if err != nil {
			return err
		}
		users, err = createSteerRows(txCtx, sessionID, seq, steers)
		return err
	})
	if err != nil {
		return nil, err
	}
	return users, nil
}

// SegmentTurn 在插话被消费的那一刻把这一轮切开(spec
// 2026-09-07-host-transcript-user-input 决策 1)。
//
// 一次事务落三样:收口的 current、每条插话的一行用户消息、承接后半段的空 assistant。
// 半截分段会在转录里留下一条没有下文的用户消息,而它已经带着号发给了对端 —— 那一段
// 此后既补不齐也删不掉。
//
// 用户那几行走与 StartTurn 同一条(userMessageRow):同一句插话在两台宿主上必须落成逐字节
// 相同的块。
func (t transcriptStore) SegmentTurn(
	ctx context.Context, current *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int,
	steers []agentruntime.ConsumedSteer,
) ([]*transcript_entity.Message, *transcript_entity.Message, error) {
	if current == nil || len(steers) == 0 {
		return nil, nil, nil
	}
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID := current.SessionID
	var users []*transcript_entity.Message
	next := &transcript_entity.Message{SessionID: sessionID, Role: "assistant", BlocksJSON: "[]"}
	if err := t.db.Transaction(func(tx *gorm.DB) error {
		txCtx := dbpkg.WithContextDB(ctx, tx)
		// 收口的 current 只写变了的块行(调用方交来的增量写集合),不整条删了重插。
		if err := transcript_repo.Message().UpsertBlocks(txCtx, current, rows, truncateFrom); err != nil {
			return err
		}
		nextSeq, err := transcript_repo.Message().NextSeq(txCtx, sessionID)
		if err != nil {
			return err
		}
		if users, err = createSteerRows(txCtx, sessionID, nextSeq, steers); err != nil {
			return err
		}
		next.Seq = nextSeq + len(users)
		return transcript_repo.Message().Create(txCtx, next)
	}); err != nil {
		return nil, nil, err
	}
	t.backlog.opened(sessionID, next.ID)
	return users, next, nil
}

// numberBacklog 给这条转录里此刻还没有号的既有帧补齐编号。开轮时调一次。读转录与编号
// 在这条会话的取号锁下(见 lockFrameNumbering)。
func (t transcriptStore) numberBacklog(ctx context.Context, conversationID string, sessionID int64) error {
	defer lockFrameNumbering(sessionID)()
	messages, err := transcript_repo.Message().List(ctx, sessionID)
	if err != nil {
		return err
	}
	keyed, err := transcript.ProjectKeyedMessages(conversationID, messages)
	if err != nil {
		return err
	}
	used, err := usageFrames(ctx, conversationID, 0, t.self)
	if err != nil {
		return err
	}
	if keyed = append(keyed, used...); len(keyed) == 0 {
		return nil
	}
	return transcript_repo.NumberFrames(ctx, sessionID, keyed)
}

// backlogMemo 记着本进程里哪些会话的转录此刻没有没号的帧,开轮时据此跳过 numberBacklog
// 那次整段读回。Daemon 级一份:会话主键只在本库内唯一。nil 即什么也不记 —— 每次开轮
// 照旧补齐。
//
// 可以跳过要两件事都成立:
//   - 这条会话开轮补齐成功过,且此后没有一次取号失败(失败的那一批帧留在库里没有号);
//   - 最近开出的那条 assistant 已经收口,且收口之后那一发取到了号。轮末的正文与消息级
//     派生帧(assistant 恒有一帧 Done)只在那一发里编号:没收口(轮中断、收口落库失败)
//     或收口后没人取号(导入回放只落库不发布)的转录,尾巴上就是没号的帧。
//
// 任一条不成立,开轮就与没有这份记录时一样整段补齐。进程重启后记录为空,积压仍由首轮补齐。
type backlogMemo struct {
	mu sync.Mutex
	// forgets 每忘掉一条会话 +1。补齐的读回在锁外进行,期间发生过忘记的那次补齐不能记下。
	forgets  uint64
	sessions map[int64]*backlogMark
}

// backlogMark 是一条补齐过的会话此刻的收口进度。
type backlogMark struct {
	open    int64 // 开出了、还没收口的 assistant
	closed  int64 // 收口落了库、等收口那一发取号的 assistant
	settled bool  // 没有在途的 assistant:可以跳过补齐
}

func newBacklogMemo() *backlogMemo {
	return &backlogMemo{sessions: map[int64]*backlogMark{}}
}

// settled 回答开轮能不能跳过补齐;不能时交回的计数由补齐成功后的 numbered 带回来。
func (m *backlogMemo) settled(sessionID int64) (bool, uint64) {
	if m == nil {
		return false, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mark := m.sessions[sessionID]
	return mark != nil && mark.settled, m.forgets
}

// numbered 记下补齐成功:此刻这条转录的帧全都有号。since 之后忘记过则不记。
func (m *backlogMemo) numbered(sessionID int64, since uint64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forgets != since {
		return
	}
	m.sessions[sessionID] = &backlogMark{settled: true}
}

// opened 记下这条会话开出了一条新的 assistant。
func (m *backlogMemo) opened(sessionID, assistantID int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if mark := m.sessions[sessionID]; mark != nil {
		*mark = backlogMark{open: assistantID}
	}
}

// finished 记下在途的那条 assistant 收口落了库。
func (m *backlogMemo) finished(sessionID, messageID int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if mark := m.sessions[sessionID]; mark != nil && mark.open == messageID {
		mark.open, mark.closed = 0, messageID
	}
}

// allocated 记下一次取号成功。取到号的帧里有等着的那条收口消息,转录的尾巴就编完了。
func (m *backlogMemo) allocated(sessionID int64, keys []transcript.FrameKey) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mark := m.sessions[sessionID]
	if mark == nil || mark.closed == 0 {
		return
	}
	for _, key := range keys {
		if key.MessageID == mark.closed {
			mark.closed, mark.settled = 0, true
			return
		}
	}
}

// forget 忘掉这条会话:取号失败留下了没号的帧,或它的转录被整段清掉。
func (m *backlogMemo) forget(sessionID int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
	m.forgets++
}

// frameHolds 记着哪些会话此刻有写入方正在「先落库、再取号发布」。Daemon 级一份。nil 即没有。
//
// 写入方占着期间,没号的帧归它编号:补齐若抢先给刚落库的那一帧取了号,发布时同一个位置又取一个,
// 对端就收到两份同一段内容。补齐因此只交已经有号的那些,剩下的随发布实时送达。判据不能用会话的
// 生命周期:一轮收口时会话先落回 idle,最后一段随后才落库、发布。
type frameHolds struct {
	mu   sync.Mutex
	held map[int64]int
}

func newFrameHolds() *frameHolds { return &frameHolds{held: map[int64]int{}} }

// hold 登记一个写入方。在取号锁下登记:已经读过登记的那次补齐编完号,写入方才开始落库。
func (h *frameHolds) hold(sessionID int64) {
	if h == nil {
		return
	}
	defer lockFrameNumbering(sessionID)()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held[sessionID]++
}

// release 撤掉一个写入方。它没能编上号的帧(取号失败)从此由补齐编。
func (h *frameHolds) release(sessionID int64) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held[sessionID] <= 1 {
		delete(h.held, sessionID)
		return
	}
	h.held[sessionID]--
}

func (h *frameHolds) active(sessionID int64) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held[sessionID] > 0
}

// HoldFrames 见 handlers.TranscriptPort。
func (t transcriptStore) HoldFrames(sessionID int64) { t.holds.hold(sessionID) }

// ReleaseFrames 见 handlers.TranscriptPort。
func (t transcriptStore) ReleaseFrames(sessionID int64) { t.holds.release(sessionID) }

// frameNumberingLocks 是帧取号的会话级锁:session_id → *sync.Mutex。凡是在这条会话上取号
// 的都持它 —— 实时发布(AllocateFrameSeqs)、用量入账(usageBook)、开轮补齐(numberBacklog)、补齐读侧的「读转录
// + 编号」(durableFrameReader.durableFrames)。
//
// 补齐页的消费方会越过页内缺的号(remote.Runtime.dispatchPulled),依据是「页里没有的号
// 不属于任何现存帧」。这要求读转录与编号之间没有别人取号:实时那一轮若在拉取读完转录之后
// 才落库、却赶在拉取编号之前取到号,那个号小于页尾却不在页里,消费方越过它,随后实时到达的
// 那一帧又被当成重复丢掉 —— 内容永久缺失。锁随会话常驻(同 transcript_repo.sessionMutexes)。
var frameNumberingLocks sync.Map

// lockFrameNumbering 取这条会话的取号锁,交回解锁函数。
func lockFrameNumbering(sessionID int64) func() {
	v, _ := frameNumberingLocks.LoadOrStore(sessionID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// AllocateFrameSeqs 给这些帧位置取下一串号并落库。取号与发布不可分:调用方取到了才
// 发得出去(规格「帧编号」)。
func (t transcriptStore) AllocateFrameSeqs(
	ctx context.Context, sessionID int64, keys []transcript.FrameKey,
) ([]int64, error) {
	defer lockFrameNumbering(sessionID)()
	seqs, err := transcript_repo.FrameSeq().Allocate(dbpkg.WithContextDB(ctx, t.db), sessionID, keys)
	if err != nil {
		t.backlog.forget(sessionID)
		return nil, err
	}
	t.backlog.allocated(sessionID, keys)
	return seqs, nil
}

func (t transcriptStore) Checkpoint(
	ctx context.Context, m *transcript_entity.Message, prevBlocksJSON string,
) error {
	return transcript_repo.Message().CheckpointBlocks(dbpkg.WithContextDB(ctx, t.db), m, prevBlocksJSON)
}

func (t transcriptStore) UpsertBlocks(
	ctx context.Context, m *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int,
) error {
	return transcript_repo.Message().UpsertBlocks(dbpkg.WithContextDB(ctx, t.db), m, rows, truncateFrom)
}

// FindSubagentCard 找回承载这张后台任务派遣卡的已收口消息(正文齐全),与桌面端
// driveSubagentActivity 定位发起消息用的是同一个仓储方法。
func (t transcriptStore) FindSubagentCard(
	ctx context.Context, conversationID, toolCallID string,
) (*transcript_entity.Message, error) {
	if toolCallID == "" {
		return nil, nil
	}
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return nil, err
	}
	return transcript_repo.Message().FindAssistantBySubagentToolCallID(ctx, sessionID, toolCallID)
}

// FindSubagentCardFor 同 FindSubagentCard,交回状态为 update 的一次改写会落到的那张卡所在的消息
// (同一条对话里几张卡共用 toolCallID 时按共用规则挑)。
func (t transcriptStore) FindSubagentCardFor(
	ctx context.Context, conversationID, toolCallID, update string,
) (*transcript_entity.Message, error) {
	if toolCallID == "" {
		return nil, nil
	}
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return nil, err
	}
	return transcript_repo.Message().FindAssistantForSubagentUpdate(ctx, sessionID, toolCallID, update)
}

// FindSubagentCardByTaskID 按 CLI task_id 认出这条对话里那张派遣卡的 tool_call_id(点停止而
// agent 已不在时,停止请求只带 task_id)。对话不在本机 / 找不到时 ("", nil)。
func (t transcriptStore) FindSubagentCardByTaskID(ctx context.Context, conversationID, taskID string) (string, error) {
	if taskID == "" {
		return "", nil
	}
	ctx = dbpkg.WithContextDB(ctx, t.db)
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	if err != nil || sessionID == 0 {
		return "", err
	}
	return transcript_repo.Message().FindSubagentToolCallIDByTaskID(ctx, sessionID, taskID)
}

// FinishTurn 收口:元数据整行写库,块行只写 rows / truncateFrom(收尾那一发的增量写集合,
// 此前一块都没落过的消息就是它的全部块),不整条删了重插。
func (t transcriptStore) FinishTurn(
	ctx context.Context, m *transcript_entity.Message, rows []*transcript_entity.MessageBlock, truncateFrom int,
) error {
	if err := transcript_repo.Message().UpsertBlocks(dbpkg.WithContextDB(ctx, t.db), m, rows, truncateFrom); err != nil {
		return err
	}
	t.backlog.finished(m.SessionID, m.ID)
	return nil
}

// daemonSessionStore 同时是 handlers 的会话生命周期写入口与查询出口:两个接口在
// handlers 那边按 ISP 分开声明(跑一轮的一侧只写,补齐的一侧只读),daemon 这边由同一
// 个仓储实现供给,不必为此拆成两个类型。
//
// 与 durableFrameReader 同理,它自己往 ctx 上注入本 Daemon 的 db 句柄:生命周期的写入
// 方是脱离请求 ctx 的 fanout goroutine,而 daemon 故意不写 db.SetDefault(同进程多个
// Daemon 会互相串库,见 Daemon.db 注释)。
type daemonSessionStore struct{ db *gorm.DB }

// steerSourceStore 是「queuedID → 提交方对端」的映射(R17),Daemon 级一份(见
// Daemon.steerSource 注释)。queuedID 是桌面端生成的 UUID v4,跨对端天然唯一,所以可以
// 用裸 ID 做键而不必按会话/对端隔离。映射在 Steer RPC 时写入、SteerConsumed / 轮末
// 补发时消费后删除;撤回的 steer 由 CancelSteer 显式 Forget,不会无界增长。
// 实现满足 handlers.SteerSourcePort(按 DIP 声明在消费方)。
type steerSourceStore struct {
	mu sync.Mutex
	m  map[string]handlers.SteerSourceEntry
}

var _ handlers.SteerSourcePort = (*steerSourceStore)(nil)

func newSteerSourceStore() *steerSourceStore {
	return &steerSourceStore{m: make(map[string]handlers.SteerSourceEntry)}
}

func (s *steerSourceStore) Record(queuedID string, entry handlers.SteerSourceEntry) {
	if queuedID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[queuedID] = entry
}

func (s *steerSourceStore) Consume(queuedID string) (handlers.SteerSourceEntry, bool) {
	if queuedID == "" {
		return handlers.SteerSourceEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[queuedID]
	if ok {
		delete(s.m, queuedID)
	}
	return e, ok
}

func (s *steerSourceStore) Forget(queuedID string) {
	if queuedID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, queuedID)
}

var (
	_ handlers.SessionLifecyclePort = daemonSessionStore{}
	_ handlers.SessionQueryPort     = daemonSessionStore{}
)

// Start 建行 / 幂等覆盖一条会话。handlers.SessionRecord.PeerSessionID 装的就是线上那个
// conversation_id(线格式上早已只有它),库里那一列因此直接由它填;handlers 那一侧的字段
// 名还没跟着改,是本轮之外的一笔命名欠账。
func (s daemonSessionStore) Start(ctx context.Context, rec handlers.SessionRecord) error {
	return session_repo.Session().Upsert(dbpkg.WithContextDB(ctx, s.db), &session_repo.DaemonSession{
		ConversationID:      rec.PeerSessionID,
		PeerFingerprint:     rec.PeerFingerprint,
		AgentID:             rec.AgentID,
		Cwd:                 rec.Cwd,
		BackendType:         rec.BackendType,
		LifecycleState:      rec.LifecycleState,
		Title:               rec.Title,
		AgentSyncID:         rec.AgentSyncID,
		ProjectSyncID:       rec.ProjectSyncID,
		ProviderSessionID:   rec.ProviderSessionID,
		EngineProfileSyncID: rec.EngineProfileSyncID,
	})
}

func (s daemonSessionStore) Running(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) error {
	return session_repo.Session().UpdateLifecycle(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID, wire.SessionLifecycleRunning)
}

func (s daemonSessionStore) Finish(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) error {
	return session_repo.Session().UpdateLifecycle(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID, wire.SessionLifecycleIdle)
}

// Fail 把会话落成 failed(轮次以故障收场,见 handlers.SessionLifecyclePort.Fail)。
func (s daemonSessionStore) Fail(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) error {
	return session_repo.Session().UpdateLifecycle(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID, wire.SessionLifecycleFailed)
}

// Delete 删掉这一条 (对端, 会话) 的会话行(handlers.SessionDeletePort)。它只删身份
// 行,那条会话的转录由 transcriptPurger 清 —— 各张表各自的仓储各管各的。
func (s daemonSessionStore) Delete(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (int64, error) {
	return session_repo.Session().Delete(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID)
}

// OwnerOf 交回这条对话挂在哪个对端名下(handlers.SessionDeletePort),不按调用方收窄。
func (s daemonSessionStore) OwnerOf(ctx context.Context, conversationID string) (devicefp.Initiator, bool, error) {
	row, err := session_repo.Session().FindByConversation(dbpkg.WithContextDB(ctx, s.db), conversationID)
	if err != nil || row == nil {
		return "", false, err
	}
	return row.PeerFingerprint, true, nil
}

// CountRunning 数一数这台 daemon 此刻正在跑的会话(本机状态查询用,见 ipcStatus)。
// 只服务本机 IPC,不经 LAN 出去,因此不按对端限定 —— 它答的是「这台机器忙不忙」。
func (s daemonSessionStore) CountRunning(ctx context.Context) (int64, error) {
	return session_repo.Session().CountByLifecycle(
		dbpkg.WithContextDB(ctx, s.db), wire.SessionLifecycleRunning)
}

func (s daemonSessionStore) List(
	ctx context.Context, peerFingerprint devicefp.Initiator, filter handlers.SessionListFilter, offset, limit int,
) ([]handlers.SessionRecord, error) {
	rows, err := session_repo.Session().ListByPeer(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, listFilterOf(filter), offset, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionRecordOf(row))
	}
	return out, nil
}

func (s daemonSessionStore) Count(
	ctx context.Context, peerFingerprint devicefp.Initiator, filter handlers.SessionListFilter,
) (int64, error) {
	return session_repo.Session().CountByPeer(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, listFilterOf(filter))
}

func (s daemonSessionStore) ListAll(
	ctx context.Context, filter handlers.SessionListFilter, offset, limit int,
) ([]handlers.SessionRecord, error) {
	rows, err := session_repo.Session().ListAll(dbpkg.WithContextDB(ctx, s.db), listFilterOf(filter), offset, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionRecordOf(row))
	}
	return out, nil
}

func (s daemonSessionStore) ListByLifecycle(ctx context.Context, peerFingerprint devicefp.Initiator, state string, limit int) ([]handlers.SessionRecord, error) {
	rows, err := session_repo.Session().ListByPeerLifecycle(dbpkg.WithContextDB(ctx, s.db), peerFingerprint, state, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionRecordOf(row))
	}
	return out, nil
}

func (s daemonSessionStore) ListAllByLifecycle(ctx context.Context, state string, limit int) ([]handlers.SessionRecord, error) {
	rows, err := session_repo.Session().ListAllByLifecycle(dbpkg.WithContextDB(ctx, s.db), state, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionRecordOf(row))
	}
	return out, nil
}

func (s daemonSessionStore) ListCreatedSince(ctx context.Context, createdFromMs int64) ([]handlers.SessionRecord, error) {
	rows, err := session_repo.Session().ListCreatedSince(dbpkg.WithContextDB(ctx, s.db), createdFromMs)
	if err != nil {
		return nil, err
	}
	out := make([]handlers.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionRecordOf(row))
	}
	return out, nil
}

func (s daemonSessionStore) CountAll(ctx context.Context, filter handlers.SessionListFilter) (int64, error) {
	return session_repo.Session().CountAll(dbpkg.WithContextDB(ctx, s.db), listFilterOf(filter))
}

// listFilterOf 把 handlers 那一侧的收窄条件翻成仓储的。两个包各自声明自己的类型是
// DIP:端口按消费方(handlers)的话说,仓储不必因为它而被人反向依赖 —— 翻译只此一处。
func listFilterOf(filter handlers.SessionListFilter) session_repo.ListFilter {
	return session_repo.ListFilter{Keyword: filter.Keyword, ConversationIDs: filter.ConversationIDs}
}

func (s daemonSessionStore) Find(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (*handlers.SessionRecord, error) {
	row, err := session_repo.Session().Find(dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID)
	if err != nil || row == nil {
		return nil, err
	}
	rec := sessionRecordOf(row)
	return &rec, nil
}

func (s daemonSessionStore) SetModelTarget(
	ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID, providerKey, modelKey string,
) (int64, error) {
	return session_repo.Session().SetModelTarget(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID, providerKey, modelKey)
}

func (s daemonSessionStore) SetCLIModel(ctx context.Context, peerFingerprint devicefp.Initiator, conversationID, mode, value string) (int64, error) {
	return session_repo.Session().SetCLIModel(dbpkg.WithContextDB(ctx, s.db), peerFingerprint, conversationID, mode, value)
}

func (s daemonSessionStore) SetReasoningEffort(
	ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID, reasoningEffort string,
) (int64, error) {
	return session_repo.Session().SetReasoningEffort(
		dbpkg.WithContextDB(ctx, s.db), peerFingerprint, peerSessionID, reasoningEffort)
}

func sessionRecordOf(row *session_repo.DaemonSession) handlers.SessionRecord {
	return handlers.SessionRecord{
		PeerFingerprint:     row.PeerFingerprint,
		PeerSessionID:       row.ConversationID,
		AgentID:             row.AgentID,
		Cwd:                 row.Cwd,
		BackendType:         row.BackendType,
		LifecycleState:      row.LifecycleState,
		Title:               row.Title,
		AgentSyncID:         row.AgentSyncID,
		ProjectSyncID:       row.ProjectSyncID,
		ProviderSessionID:   row.ProviderSessionID,
		EngineProfileSyncID: row.EngineProfileSyncID,
		LastMessageAt:       row.LastMessageAt,
		Createtime:          row.Createtime,
		ProviderKey:         row.ProviderKey,
		ModelKey:            row.ModelKey,
		ReasoningEffort:     row.ReasoningEffort,
		CLIModelMode:        row.CLIModelMode,
		CLIModel:            row.CLIModel,
	}
}

// transcriptPurger 是转录的删除侧(会话删除用)。它与写入侧(transcriptStore)分开:
// 整段清空是唯一一条会让已落库的转录消失的路径,handlers 那边也按 ISP 单独声明了它
// (TranscriptPurgePort)。
//
// 块行必须先于宿主消息删除,否则会在两条语句之间短暂变成孤儿 —— 顺序由
// transcript_repo 的导出口收口,这里不自己重写一份。
type transcriptPurger struct {
	db *gorm.DB
	// backlog 是写入侧那份开轮补齐记录:转录清掉之后这条会话的记录作废。
	backlog *backlogMemo
}

var _ handlers.TranscriptPurgePort = transcriptPurger{}

func (t transcriptPurger) DeleteAll(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (int64, error) {
	ctx = dbpkg.WithContextDB(ctx, t.db)
	// 按对端收窄:这一层就是权限边界本身,一个对端点名别人的对话号必须删不掉一行。
	// 走 Find(它按对端收窄)而不是 LocalID(它不收窄,服务的是本机写入侧)。
	row, err := session_repo.Session().Find(ctx, peerFingerprint, peerSessionID)
	if err != nil || row == nil || row.ID == 0 {
		return 0, err
	}
	sessionID := row.ID
	// 删到一半失败也要忘:剩下的行可能已经丢了台账上的号。
	defer t.backlog.forget(sessionID)
	if err := transcript_repo.DeleteBlocksOfMessages(ctx, "session_id = ?", sessionID); err != nil {
		return 0, err
	}
	// 台账也一并清:它给这条转录的每一帧记着号,转录没了那些行就没有主人。留着不会
	// 让别的会话读错号(会话主键是 AUTOINCREMENT,不重用),但它是这条转录的一部分
	// ——「身份行与它的全部转录一并消失」(规格「生命周期与删除」)。
	if _, err := transcript_repo.FrameSeq().DeleteBySession(ctx, sessionID); err != nil {
		return 0, err
	}
	return transcript_repo.Message().DeleteFromSeq(ctx, sessionID, 0)
}

// durableFrameReader 是补齐的读侧。它没有自己的存储:每次调用都现从 transcript_repo
// 读出这条会话的消息与块,经共用投影器(internal/pkg/transcript)折成持久帧。
// 只投影持久帧:预览帧从不落库,补齐因此天然不带逐 token 的过程(规格「两级帧与补齐」)。
//
// 编号只在**真被补齐**时落库(durableFrames);清单那条只读探测按台账预测,不写一行
// —— 「未被访问的对话不付出任何代价」(规格「帧编号」)。
type durableFrameReader struct {
	db *gorm.DB
	// holds 与本 Daemon 的 transcriptStore 共用一份,见 frameHolds。
	holds *frameHolds
	// self 是这台 agentred 的指纹,投影用量帧要它(见 usageFrames)。
	self devicefp.Carrier
}

var _ handlers.DurableFrameReaderPort = durableFrameReader{}

// keyedFrames 是清单探测(LatestSeq)的读取入口:解出本机会话、读回整段转录、投影出
// 带位置的持久帧 —— **不取号**。它与补齐(ListSince)必须读同一份计算结果(同一个
// projectSession),否则 List 报的高水位与 Pull 实际补到的末尾对不上,对端会把两者的
// 差当成跳号。
//
// 解不出会话行时交回 0、不报错 —— 补齐一条从没在这台机器上跑过的会话是正常情况,
// 不是故障。
//
// 取号(写库)刻意留在调用方:只有真被补齐的那一条路(ListSince)才惰性补齐编号,
// 清单那条只读探测按台账预测(见 LatestSeq)。
func (j durableFrameReader) keyedFrames(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (int64, []transcript.KeyedFrame, error) {
	row, err := localSession(ctx, peerFingerprint, peerSessionID)
	if err != nil || row == nil {
		return 0, nil, err
	}
	keyed, err := projectSession(ctx, peerSessionID, row, j.self)
	if err != nil {
		return 0, nil, err
	}
	return row.ID, keyed, nil
}

// localSession 解出本机会话行;解不出时为 nil、不报错(见 keyedFrames)。
func localSession(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (*session_repo.DaemonSession, error) {
	row, err := session_repo.Session().Find(ctx, peerFingerprint, peerSessionID)
	if err != nil || row == nil || row.ID == 0 {
		return nil, err
	}
	return row, nil
}

// projectSession 读回这条会话的整段转录与账本,投影出带位置的持久帧(不取号)。用量帧排在转录
// 之后:有号的按号排,没号的(入账后没取到号)接在末尾。
func projectSession(ctx context.Context, peerSessionID string, row *session_repo.DaemonSession, self devicefp.Carrier) ([]transcript.KeyedFrame, error) {
	messages, err := transcript_repo.Message().List(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	keyed, err := transcript.ProjectKeyedMessages(peerSessionID, messages)
	if err != nil {
		return nil, err
	}
	if row.LifecycleState == wire.SessionLifecycleRunning && len(messages) > 0 {
		// 在飞那条消息里还没定稿的尾巴不进补齐:定稿判据与实时发布那一侧是同一行
		// 代码,两个时刻因此在同一帧上定稿(transcript.WithoutUnsettledTail)。
		keyed = transcript.WithoutUnsettledTail(keyed, messages[len(messages)-1].ID)
	}
	used, err := usageFrames(ctx, peerSessionID, 0, self)
	if err != nil {
		return nil, err
	}
	return append(keyed, used...), nil
}

// durableFrames 是补齐真正读的那一份:在 keyedFrames 之上把缺号的位置**当场补齐并
// 落库**(与桌面端 chat_svc 的 attach 同一条纪律,那边在 peerstream.initializePeerPublication)。
// 读转录与编号在这条会话的取号锁下,理由见 frameNumberingLocks。
func (j durableFrameReader) durableFrames(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) ([]wire.EventFrame, []int64, error) {
	row, err := localSession(ctx, peerFingerprint, peerSessionID)
	if err != nil || row == nil {
		return nil, nil, err
	}
	keyed, err := j.numberedFrames(ctx, peerSessionID, row)
	if err != nil {
		return nil, nil, err
	}
	frames := make([]wire.EventFrame, len(keyed))
	createtimes := make([]int64, len(keyed))
	for i := range keyed {
		frames[i] = keyed[i].Frame
		createtimes[i] = keyed[i].Createtime
	}
	return frames, createtimes, nil
}

func (j durableFrameReader) ListSince(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string, cursor int64, limit int) ([]handlers.DurableFrameRow, bool, error) {
	ctx = dbpkg.WithContextDB(ctx, j.db)
	frames, createtimes, err := j.durableFrames(ctx, peerFingerprint, peerSessionID)
	if err != nil {
		return nil, false, err
	}
	// 只转换这一页真要交出去的帧:整段转录逐帧转换再截断,一次全量补齐的工作量就是
	// 帧数²/limit。多看一帧只为回答「后面还有没有」,不转换它。
	rows := make([]handlers.DurableFrameRow, 0, min(len(frames), max(limit, 0)))
	hasMore := false
	for i, frame := range frames {
		if frame.Seq <= cursor {
			continue
		}
		if limit > 0 && len(rows) == limit {
			hasMore = true
			break
		}
		notification, err := protowire.WireNotificationToProto(wire.NotifyEvent, &frame)
		if err != nil {
			return nil, false, fmt.Errorf("encode durable frame seq %d: %w", frame.Seq, err)
		}
		rows = append(rows, handlers.DurableFrameRow{Seq: frame.Seq, Notification: notification, Createtime: createtimes[i]})
	}
	return rows, hasMore, nil
}

// numberedFrames 在取号锁下读回转录、投影并补齐编号。有写入方占着时不编号,只留已经有号的帧
// (见 frameHolds);清单报的高水位仍把它们算在内 —— 它们马上就会取到那些号,报低了会让对端以为
// 已经追平。
func (j durableFrameReader) numberedFrames(ctx context.Context, peerSessionID string, row *session_repo.DaemonSession) ([]transcript.KeyedFrame, error) {
	defer lockFrameNumbering(row.ID)()
	// 先问再读转录:反过来的话,读到半截正文之后写入方恰好收口,那半截就会被编上号。
	held := j.holds.active(row.ID)
	keyed, err := projectSession(ctx, peerSessionID, row, j.self)
	if err != nil {
		return nil, err
	}
	if held {
		ledger, err := transcript_repo.FrameSeq().Load(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		keyed = slices.DeleteFunc(keyed, func(frame transcript.KeyedFrame) bool {
			_, numbered := ledger[frame.Key]
			return !numbered
		})
	}
	if err := transcript_repo.NumberFrames(ctx, row.ID, keyed); err != nil {
		return nil, err
	}
	return keyed, nil
}

// LatestSeq 报这条会话的持久编号计数器此刻的末尾(规格「生命周期与删除」)。
//
// 它**只读不写**:未编号的帧按「真去分配一次会拿到什么号」预测(PredictLatestSeq),
// 而不是就地补齐编号。清单 RPC 是对端每代连接开轮前的一次探测,拿它给每一条对话
// 补齐编号会让「未被访问的对话不付出任何代价」当场破掉。
func (j durableFrameReader) LatestSeq(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (int64, error) {
	ctx = dbpkg.WithContextDB(ctx, j.db)
	sessionID, keyed, err := j.keyedFrames(ctx, peerFingerprint, peerSessionID)
	if err != nil || sessionID == 0 || len(keyed) == 0 {
		return 0, err
	}
	return transcript_repo.PredictLatestSeq(ctx, sessionID, keyed)
}

// OldestSeq 报这条会话现存最老的持久帧号。当前版本从不回收帧(决策 8「永不回收」
// 本轮不动),所以只要发过号,最老的那个恒是 1 —— 与桌面端 chat_svc 的
// PullPeerSession 同一条判据。
//
// 判据是帧台账里有没有行(一次索引上的存在性探测),而不是投影整段转录:session.pull
// 每一页都先问它,投影只为得出「有没有帧」会让一次全量补齐对转录多做 O(页数) 遍投影。
// 号从 1 起、只增不减,台账有行时 1 不可能高于现存任何一帧的号,下界因此不会报高
// (报高会让客户端把真实存在的行当成已回收的区间跳过)。还没人补齐过的会话台账为空,
// 报 0(=不知道),这一页随后的 ListSince 才给它编号。
func (j durableFrameReader) OldestSeq(ctx context.Context, peerFingerprint devicefp.Initiator, peerSessionID string) (int64, error) {
	ctx = dbpkg.WithContextDB(ctx, j.db)
	row, err := localSession(ctx, peerFingerprint, peerSessionID)
	if err != nil || row == nil {
		return 0, err
	}
	numbered, err := transcript_repo.FrameSeq().HasAny(ctx, row.ID)
	if err != nil || !numbered {
		return 0, err
	}
	return 1, nil
}

// LatestSeqs 只对调用方给的这些行求最新 seq(决策 1 / 要求 8):session.list 传的是
// 它刚查出来的那一页,取代此前的 LatestSeqByPeer —— 后者会把这个对端全部会话重新
// ListByPeer 一遍(offset=0/limit=0 = 全表)再逐条投影整段转录求 seq,是清单分页时
// 最大的一次白读。空 rows 不发任何查询。
func (j durableFrameReader) LatestSeqs(ctx context.Context, rows []handlers.SessionRecord) (map[string]int64, error) {
	ctx = dbpkg.WithContextDB(ctx, j.db)
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		latest, err := j.LatestSeq(ctx, row.PeerFingerprint, row.PeerSessionID)
		if err != nil {
			return nil, err
		}
		out[row.PeerSessionID] = latest
	}
	return out, nil
}

// closeDB 关闭 openDB 拿到的句柄。只在 New 的失败路径上用:Daemon 构造失败时若不关,
// 这个 sql.DB 与它的文件句柄会一直挂着(进程内重试构造会每次泄一份)。构造成功后的
// 句柄跟随进程存活,没有单独的关闭时机。
func closeDB(gormDB *gorm.DB) {
	sqlDB, err := gormDB.DB()
	if err != nil {
		return
	}
	_ = sqlDB.Close()
}

type remoteAddrKey struct{}

func ipFromContext(ctx context.Context) string {
	v := ctx.Value(remoteAddrKey{})
	if s, ok := v.(string); ok {
		host, _, err := net.SplitHostPort(s)
		if err == nil {
			return host
		}
		return s
	}
	return ""
}

// localPTYBackendAdapter bridges *local.Backend (returns pty.Handle) to
// handlers.PTYBackend (returns handlers.PTYHandle). The returned pty.Handle
// structurally satisfies handlers.PTYHandle (identical method set).
type localPTYBackendAdapter struct {
	be *local.Backend
}

func (a localPTYBackendAdapter) Open(ctx context.Context, spec pty.Spec) (handlers.PTYHandle, error) {
	return a.be.Open(ctx, spec)
}

var _ handlers.PTYBackend = localPTYBackendAdapter{}
