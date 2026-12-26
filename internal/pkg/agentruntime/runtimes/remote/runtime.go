// Package remote 是 agentre 桌面端连远端 agentred daemon 的 agent runtime
// 客户端。daemon 端跑真正的 claudecode / codex / builtin runtime,本包通过
// WebSocket + Protobuf RPC(runtime.* 命名空间)把整个 agentruntime.Runtime
// 接口 + 7 个可选子接口透明代理过去:
//
//   - Run / Steer / CancelSteer / Abort / SetPermissionMode /
//     SubmitAnswer / SubmitToolPermission → existing runtime.* RPC forms
//     (轮末残留插话不经桌面端补发:agentred 自己开下一轮,见 Steer 之后那段说明)
//   - Pi PrepareRun → phased runtime.run registration / preparation / Start
//   - daemon → client 反向 push 用两条 notification:
//     runtime.event(每个 sealed Event 一条)+ runtime.runResultDone(终态)
//
// chat_svc 拿到 *Runtime 后只用接口方法,看不到本地 / 远端区别。
//
// 协议层 sentinel 错误(ErrNoActiveTurn / ErrSteerNotFound / ErrUnsupported /
// ErrAborted)通过 wire.FromRPCError 反向 rehydrate,让 errors.Is 跨进程
// 继续工作。
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// remoteSession 一个远端 daemon 上跑的 chat session 在本地的镜像。sessionID
// 是 client/daemon 共享的 int64(daemon 侧不再分配额外的 string sid),所以一个 map 就够。
type remoteSession struct {
	id          int64
	backendType engine_profile_entity.BackendType
	// events 这一轮的事件流。走 orderedpipe 而不是有界 channel:投递方是 protorpc
	// 读循环,它绝不能因为消费方的节奏而停下(见 handleEvent 的注释)。
	events *orderedpipe.Pipe[agentruntime.Event]
	result *agentruntime.RunResult
	ctx    context.Context
	cancel context.CancelFunc
	// startSeq 是**开轮那一刻** daemon 上这条会话的帧高水位:本轮自己的通知
	// 必然都比它新。它是这一轮在 seq 时间线上的位置 —— 而 runtime.run 这条 RPC 本身
	// 不在那条时间线上(RunAck 不带 seq,持久帧载荷里也没有轮次身份),少了它就分不出
	// 补齐回放上来的一条终态帧到底是谁的。见 handleRunResultDone 与 turnStartFloor。
	//
	// 0 表示未知(没装重连端口 / 这一次没读到),此时守卫退化成今天的行为。
	// 发布进 r.sessions 之前赋值,之后不再改写;读方一律在 r.mu 下。
	startSeq int64

	mu                sync.Mutex
	providerSessionID string
	started           bool
	closed            bool
	registrationDone  chan struct{}
	registrationOnce  sync.Once
	abortOnce         sync.Once
	abortErr          error
	abortOutcome      agentruntime.AbortOutcome

	// runPending 标记直连一轮的 runtime.run 还在等应答。agentred 的 fanout 先于应答写出,
	// 秒结束的一轮(CLI 秒退、只有 Done)的终态帧就会排在应答**前面**到达:那一帧收尾这一轮,
	// 但不能取消 ctx —— 在途的 runtime.run 正是靠它等应答的,取消就把一轮已经跑完的 turn
	// 报成 context canceled,还丢掉应答里的用户消息帧号。Abort / 断连不看它,照旧取消。
	runPending bool
}

func fromProtobufError(err error) error {
	return wire.FromRPCError(err)
}

func (r *Runtime) dispatchProtobufNotification(ctx context.Context, message *agentrewire.RpcNotification) {
	method, params, err := protowire.ProtoNotificationToWire(message)
	if err != nil {
		return
	}
	handler := notifyHandlers[method]
	if handler != nil {
		_, _ = r.dispatchNotification(ctx, method, handler, params)
	}
}

// Runtime 包装 client.ProtobufConnection 把 chat session 委托给远端 daemon。生命周期:
//   - New(client) 立即向 client 注册两条 server-push handler
//   - Run() 调 runtime.run 注册 session,后续 runtime.event / runtime.runResultDone
//     按 sessionID 路由；Pi PrepareRun 复用同一方法分三阶段完成
//   - Prefetch(ctx, backendType) 主动拉一次 daemon 的 capability 矩阵缓存到本地,
//     之后 Capabilities() 同步返(chat_svc UI gating 依赖它是同步的)
type Runtime struct {
	client client.ProtobufConnection

	// cliModels 是本端对各远端会话 CLI 模型的记账（见 cli_model_state.go），只描述这条
	// 会话交给执行端的选择与执行端上报的模型，不是设备目录的默认解析。
	cliModelMu sync.Mutex
	cliModels  map[int64]agentruntime.CLIModelState

	mu              sync.RWMutex
	sessions        map[int64]*remoteSession
	generationGates map[int64]*generationGate
	caps            map[engine_profile_entity.BackendType]capability.Capabilities
	// delivery / sessionDelivery 是执行端答过的送达方式:按后端(随 caps 一起取)与按会话
	// (见 SessionDeliveryProfile)。
	delivery        map[engine_profile_entity.BackendType]agentruntime.DeliveryProfile
	sessionDelivery map[int64]agentruntime.DeliveryProfile
	// autoSessions 是「自主续轮」(AutonomousTurnSource)的会话级镜像,**独立于**
	// per-Run 的 sessions(后者在 runResultDone 时删除,而自主续轮发生在 Run 收尾
	// *之后*)。按 sessionID 持久(跨 turn / 子进程 evict 复用),conn close 时统一拆。
	// 见 autoturn.go。
	autoSessions    map[int64]*autoSession
	piGenerationSeq atomic.Uint64
	// tracked 是 App 启动后按 exec_device_id 找回来、要为之补齐的会话(见 catchup.go)。
	// 它们在本进程内**没有**在飞的一轮 —— 那正是重启后的常态 —— 但断连后仍要重连补齐,
	// 所以必须与 sessions / autoSessions 一起进补齐范围。受 mu 保护。
	tracked map[int64]struct{}
	// ended 见 retire。
	ended bool

	// works 是每条会话最近一次的后台工作,见 background_work.go。
	workMu sync.Mutex
	works  map[int64]*remoteWork

	// queues 是每条会话最近一次的排队消息,见 message_queue.go。
	queueMu sync.Mutex
	queues  map[int64]*remoteQueue

	// hints 是有人订阅的会话提示流,见 session_hints.go。
	hintsMu sync.Mutex
	hints   map[int64]*orderedpipe.Pipe[agentruntime.SessionHint]

	// previewSink 是预览帧的呈现出口(即时呈现用,不进转录)。nil = 预览帧就地丢弃,
	// 见 PreviewSink。只在构造时写,之后只读。
	previewSink PreviewSink
	// usageSink / account 见 usage.go。只在构造时写,之后只读。
	usageSink UsageSink
	account   func(ctx context.Context) (serverURL, accountID string)

	// ── 断连重连(reconnect.go)──
	reconnect    ReconnectPort
	connObserver ConnStateObserver
	cursorPort   agentruntime.SessionCursorPort
	backoff      []time.Duration
	cursorFlush  time.Duration

	// connMu 只保护「当前这条连接」相关的字段:client / daemonFP / connGen / catchingUp / connChanged。
	// 它与 mu 分开,是因为重连期间要在不持有会话表锁的前提下换连接。
	connMu   sync.Mutex
	daemonFP devicefp.Carrier
	// connGen 是「第几条连接」的代号,adoptConn 每换一条连接 +1。开轮位置的探测结果
	// 按它作废(见 turnStartFloor):同一条连接上探一次就够,换了连接必须重探。
	connGen int64
	// catchingUp 从发现断线起、到自己那趟补齐做完(或放弃)为止。connChanged 在它变化、以及换上一条新连接
	// 且 handler 都挂好之后关闭并换新。都由 connMu 保护。
	catchingUp  bool
	connChanged chan struct{}
	// wake 让正等着退避表的重连立刻试一次;retired 在断线后确定不再重连(或 Close)时关闭。见 awaitConnState。
	wake    chan struct{}
	retired chan struct{}

	// sessionState 是每条会话的补齐状态(游标 + 补洞串行化)。
	// 与 sessions 分开:sessions 只活在一轮之内,游标要跨轮存活。
	//
	// 条目**故意不回收**,failSession / failAllSessions 都不删。游标是这里唯一的热副本,
	// 而落库是防抖的(见 recordCursor):failSession 只收尾一条会话、并不 flushCursors
	// (failAllSessions 才会),此刻删掉条目就把最后 cursorFlush 窗口里那截游标推进丢了
	// —— 同一条会话下一轮起来时按库里那个旧游标补洞,已经交付过的通知会被再重放一遍,
	// 直接破「无重复」这条硬不变量。空间是有界的:一个 *Runtime 按设备缓存,它的条目数
	// 至多等于这台 daemon 上被本进程碰过的远端会话数,而最后一条会话引用释放时整个
	// Runtime 连同这张表一起被丢掉(见 chat_svc.releaseRemoteRuntime)。
	stateMu      sync.Mutex
	sessionState map[int64]*sessionSync

	// 游标落库的防抖攒批,见 recordCursor。cursorFlushMu 把「取走脏表 + 落库」串起来,
	// 让并发的两次 flush 不会把更早的那份快照后写进库(见 flushCursors)。
	cursorMu      sync.Mutex
	cursorDirty   map[int64]int64
	cursorTimer   *time.Timer
	cursorFlushMu sync.Mutex

	// originMu / origins 记录每条**对话**的发起对端 —— sessionSummaries 从清单里学到的
	// SessionSummary.PeerFingerprint(R12 桌面侧)。已登录 daemon 上同账号客户端要操作
	// 别的对端发起的会话,attach / pull / pendingWaiters / 控制请求必须把 origin 原样
	// 带过去;空 = 自己对端(未登录 daemon 恒空),这时省略该字段。
	//
	// 键是 conversation_id 而不是裸会话号:同一个号在两个对端上是两条毫不相干的对话,
	// 按号索引会让别的对端那条把自己的顶掉(那正是本轮由构造消灭掉的那类并轨)。
	originMu sync.Mutex
	origins  map[string]devicefp.Initiator

	// convMu / convBySid / sidByConv 是进程内会话键与线上 conversation_id 的双向
	// 映射,见 conversation.go。
	convMu    sync.Mutex
	convBySid map[int64]string
	sidByConv map[string]int64
	// conversations 是「本地会话键 → 线上 conversation_id」的注入式翻译,
	// 见 conversation.go。
	conversations ConversationIDResolver

	// leaseSource 给经直连派发的一轮附带供应商租约(见 provider_lease.go);nil = 不附带。
	leaseSource ProviderLeaseSource

	stopOnce sync.Once
	stopped  chan struct{}
}

type generationGate struct {
	mu   sync.Mutex
	refs int
}

// notifyHandler 是一条 daemon → client 通知的处理函数。
type notifyHandler func(*Runtime, context.Context, any) (any, error)

// New 构造一个 remote.Runtime,并把 runtime.event / runtime.runResultDone
// 两个 server-push handler 注册到 client。调用方负责管理 client 的生命周期(通常
// 是 Pool.Lease)。
//
// 额外起一个 goroutine 监 client.Closed():daemon 进程崩溃 / 网络断 / TLS 失
// 败等情况下,在飞的 run session 永远等不到 runResultDone,events channel 不
// 关 → chat_svc.runTurn 卡在 `for ev := range events`,前端会话一直停在「生
// 成中」。
//
// 装了 WithReconnect 时,断连**不**终结会话:会话转入重连态,退避重连并按游标
// 补齐(见 reconnect.go)。没装重连端口、或对面 daemon 不认补齐族 RPC 时,才
// 回落到给所有 live session 注入 ErrDaemonDisconnected 并 close events,
// chat_svc 走 StreamError 解锁前端。
func New(c client.ProtobufConnection, opts ...Option) *Runtime {
	r := &Runtime{
		client:          c,
		sessions:        map[int64]*remoteSession{},
		generationGates: map[int64]*generationGate{},
		caps:            map[engine_profile_entity.BackendType]capability.Capabilities{},
		delivery:        map[engine_profile_entity.BackendType]agentruntime.DeliveryProfile{},
		sessionDelivery: map[int64]agentruntime.DeliveryProfile{},
		autoSessions:    map[int64]*autoSession{},
		sessionState:    map[int64]*sessionSync{},
		origins:         map[string]devicefp.Initiator{},
		convBySid:       map[int64]string{},
		sidByConv:       map[string]int64{},
		connGen:         1, // 0 留给 sessionSync 的零值:那表示「这条会话还没探过」
		backoff:         defaultReconnectBackoff,
		cursorFlush:     defaultCursorFlushInterval,
		stopped:         make(chan struct{}),
		connChanged:     make(chan struct{}),
		wake:            make(chan struct{}, 1),
		retired:         make(chan struct{}),
	}
	for _, o := range opts {
		o(r)
	}
	r.registerHandlers(c)
	if closed := c.Closed(); closed != nil {
		go r.watchClose(closed)
	} else {
		close(r.retired)
	}
	return r
}

// registerHandlers 把五类通知 + MCP 反向隧道挂到一条连接上。重连换连接后要原样再挂
// 一遍 —— 新连接自带一张空的 handler 表。
//
// 五类通知统一经 dispatchNotification 入口,补齐重放走的也是它:实时与补齐因此共用
// 同一套 handler,R5 的等价性是结构性成立的,不只是被测试覆盖。
func (r *Runtime) registerHandlers(c client.ProtobufConnection) {
	c.Conn().Registry().RegisterNotification(func(ctx context.Context, notification *agentrewire.RpcNotification) {
		r.dispatchProtobufNotification(ctx, notification)
	})
	protorpc.RegisterMethod(c.Conn().Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_MCP_PROXY),
		func() *agentrewire.MCPProxyRequest { return &agentrewire.MCPProxyRequest{} }, r.handleProtobufMCPProxy)
}

// notifyHandlers 是 daemon → client 五类通知的方法名 → handler 映射。补齐重放按
// method 找回同一个 handler,所以这张表必须是**唯一**的注册来源。
var notifyHandlers = map[string]notifyHandler{
	wire.NotifyEvent:                 (*Runtime).handleEvent,
	wire.NotifyRunResultDone:         (*Runtime).handleRunResultDone,
	wire.NotifyAutonomousTurnStarted: (*Runtime).handleAutonomousTurnStarted,
	wire.NotifyAutonomousTurnEvent:   (*Runtime).handleAutonomousTurnEvent,
	wire.NotifyAutonomousTurnDone:    (*Runtime).handleAutonomousTurnDone,
	wire.NotifyTurnStarted:           (*Runtime).handleTurnStarted,
	wire.NotifyBackgroundWork:        (*Runtime).handleBackgroundWork,
	wire.NotifySessionHint:           (*Runtime).handleSessionHint,
	wire.NotifyMessageQueue:          (*Runtime).handleMessageQueue,
}

// handleTurnStarted 收下「客户端要的这一轮开始了」,不做任何事。
//
// 这一端**就是**发起方(是它调的 runtime.run),开没开起来它比谁都清楚 —— 这条通知
// 是发给其余订阅者的(账号镜像、第二台桌面端、手机)。
//
// 那为什么还要登记这个 handler:序号闸门只对认得出的方法推进游标(dispatchNotification),
// 而这一帧和别的帧一样占一个 seq。不登记,每一轮的第一条事件都会被判成跳号、白起一次
// 补齐拉取,而拉回来的正是刚被丢掉的那一帧。
func (r *Runtime) handleTurnStarted(_ context.Context, _ any) (any, error) {
	return nil, nil
}

// ErrDaemonDisconnected 当远端 daemon 连接断开(进程崩 / 网络断 / 主动 Close)
// 时,remote.Runtime 注入到在飞 session 的 StopErr。chat_svc 拿到后映射为
// StreamError,前端就能解锁「生成中」并显示一条提示。
var ErrDaemonDisconnected = errors.New("agentruntime/runtimes/remote: daemon connection closed")

const generationControlTimeout = 5 * time.Second

// ErrRunInterrupted 这一轮在远端**被打断**了:daemon 重启后按 R10 把非终态会话标成
// 中断态(接管回 ErrNoActiveTurn / ErrSessionNotFound),或那台 daemon 的实例标识对不上
// 导致游标失效(R12 判「按已中断处理」)。连接本身是好的,只是这一轮接不回去了。
//
// 它必须与 ErrDaemonDisconnected 分开:R15 规定中断沿用既有的 error 态、**由消息文案
// 区分其与真实错误**,而上层能拿到的唯一依据就是 StopErr。折成同一个哨兵,「被打断」
// 与「连不上了」就是同一句话,用户分不出发生了什么。
var ErrRunInterrupted = errors.New("agentruntime/runtimes/remote: run interrupted by daemon restart")

// Close 关掉与 daemon 的 client 连接,并停掉重连状态机。
func (r *Runtime) Close() error {
	r.stopOnce.Do(func() { close(r.stopped) })
	r.flushCursors()
	c := r.conn()
	if c == nil {
		return nil
	}
	return c.Close()
}

// ── Capabilities ───────────────────────────────────────────────────────────

// Prefetch 主动拉一次 daemon 端 backendType 对应 runtime 的 capability 矩阵
// 并缓存,后续 Capabilities() 同步返。chat_svc.borrowRemoteRuntime 在 Pool
// borrow 完成后调一次,避免 turn 启动时再走异步 RPC。
//
// 已缓存的 backendType 重复调直接 noop。
func (r *Runtime) Prefetch(ctx context.Context, bt engine_profile_entity.BackendType) error {
	r.mu.RLock()
	_, ok := r.caps[bt]
	r.mu.RUnlock()
	if ok {
		return nil
	}
	res, err := wirecall.RuntimeCapabilities(ctx, r.conn(), &agentrewire.RuntimeCapabilitiesRequest{BackendType: string(bt)})
	if err != nil {
		return fromProtobufError(err)
	}
	caps := capability.Capabilities{Set: map[capability.Capability]bool{}}
	for _, entry := range res.GetCapabilities() {
		caps.Set[capability.Capability(entry.GetName())] = entry.GetEnabled()
	}
	if meta := res.GetPermissionMode(); meta != nil {
		caps.PermissionModeMeta = capability.PermissionModeMeta{AllowedModes: meta.GetAllowedModes(), DefaultMode: meta.GetDefaultMode(), SwitchableDuringTurn: meta.GetSwitchableDuringTurn(), Order: meta.GetOrder(), LaunchDefaultMode: meta.GetLaunchDefaultMode()}
	}
	r.mu.Lock()
	r.caps[bt] = caps
	r.delivery[bt] = protowire.DeliveryProfileFromProto(res.GetDelivery())
	r.mu.Unlock()
	return nil
}

func (r *Runtime) callRun(ctx context.Context, params wire.RunParams) (wire.RunAck, error) {
	request, err := r.buildRunRequest(ctx, params)
	if err != nil {
		return wire.RunAck{}, err
	}
	// 豁免默认请求预算:daemon 侧的 runtime.run 是同步的,它要解析后端、准备远端
	// 工作区(可能是一次 clone)再把 CLI 拉起来。被预算截断的后果不是「慢了一点」:
	// 桌面判这一轮失败,而 daemon 那边这一轮已经开跑,继续记日志、继续烧 token。
	// 断连仍然由传输层收口(见 protorpc.WithoutCallTimeout)。
	ctx = protorpc.WithoutCallTimeout(ctx)
	response, err := wirecall.RuntimeRun(ctx, r.conn(), request)
	if err != nil {
		return wire.RunAck{}, fromProtobufError(err)
	}
	return wire.RunAck{ConversationID: response.GetConversationId(), ProviderSessionID: response.GetProviderSessionId(), LaunchPermissionMode: response.GetLaunchPermissionMode(), ProviderFallbackKey: response.GetProviderFallbackKey(), UserMessageSeq: response.GetUserMessageSeq(), UserMessageMinSeq: response.GetUserMessageMinSeq()}, nil
}

// Capabilities 返回最近一次 Prefetch 的结果(任意 backendType 第一个命中的);
// 没 Prefetch 时返默认占位矩阵让 UI gating 不挂死。
//
// 一台远端 daemon 通常只跑一种 backend type(claudecode 或 codex),所以单值
// 返回足够;真要同 device 多 backend,chat_svc 拿到 runtime 后立即 Prefetch
// 当前 turn 的 backendType,再调 Capabilities() 命中刚写的 cache。
func (r *Runtime) Capabilities() capability.Capabilities {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, c := range r.caps {
		return c
	}
	return defaultCapsBeforePrefetch
}

// CachedCapabilities 只读返回 bt 这个后端类型已缓存的能力矩阵；没有缓存返回 (空, false)。
// 与 Capabilities 不同：它不回落到占位矩阵、不取别的类型的缓存，也不拨号 —— 调用方要的是
// 「那台设备到底有没有报这个能力」，占位矩阵在这里会被误读成「设备没有报」。
func (r *Runtime) CachedCapabilities(bt engine_profile_entity.BackendType) (capability.Capabilities, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	caps, ok := r.caps[bt]
	return caps, ok
}

// defaultCapsBeforePrefetch 占位矩阵 —— Prefetch 之前 UI 才不会一片灰。
// claudecode 是 daemon 最常见的 backend,所以默认对齐它已知能力子集。
var defaultCapsBeforePrefetch = capability.Capabilities{
	Set: map[capability.Capability]bool{
		capability.CapSteer:              true,
		capability.CapAbort:              true,
		capability.CapStopBackgroundTask: true,
		capability.CapAnswerUserAsk:      true,
		capability.CapToolPermission:     true,
		capability.CapSkills:             true,
	},
	PermissionModeMeta: capability.PermissionModeMeta{
		AllowedModes:         []string{"default", "acceptEdits", "plan", "bypassPermissions"},
		DefaultMode:          "acceptEdits",
		Order:                []string{"default", "acceptEdits", "plan", "bypassPermissions"},
		SwitchableDuringTurn: false,
	},
}

// ── Run ─────────────────────────────────────────────────────────────────────

// Run 在远端 daemon 上启动一轮 chat session;本地返回 sealed Event 流 +
// 一个会异步被填充的 *RunResult。channel close 之后调用方才能读 RunResult,
// 这一契约由 daemon 的 runtime.runResultDone 通知保证:终态帧到达时先填
// result,再 close channel。
func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events, result, err := r.run(ctx, req)
	r.noteCLIModelRun(req, err)
	return events, result, err
}

func (r *Runtime) run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if req.Backend != nil && req.Backend.IsPiAgent() {
		prepared, err := r.PrepareRun(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		return prepared.Start(ctx)
	}
	return r.runDirect(ctx, req)
}

// PrepareRun mirrors Pi's existing local pre-prompt boundary without adding a
// wire method or field. The first runtime.run request prepares/forks on
// agentred and returns RunAck.ProviderSessionID. Start sends the same request a
// second time with that provider identity, which agentred uses to start the
// exact prepared generation only after chat_svc has durably activated it.
func (r *Runtime) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	if req.Backend == nil || !req.Backend.IsPiAgent() {
		return nil, errors.New("remote runtime: prepared runs are only supported for Pi Agent")
	}
	params, err := r.buildRunParams(req)
	if err != nil {
		return nil, err
	}
	// Pi does not consume PermissionMode. Reuse that existing request field as
	// an opaque per-runtime generation owner, and strip it on agentred before
	// constructing the real Pi RunRequest. This avoids a new wire field while
	// letting delayed preparation/start requests fail closed against a retry.
	params.PermissionMode = "remote-pi-generation-" + strconv.FormatUint(r.piGenerationSeq.Add(1), 10)
	generationCtx, cancel := context.WithCancel(ctx)
	sess := &remoteSession{
		id:               req.SessionID,
		backendType:      engine_profile_entity.TypePiAgent,
		events:           orderedpipe.New[agentruntime.Event](),
		result:           &agentruntime.RunResult{},
		ctx:              generationCtx,
		cancel:           cancel,
		registrationDone: make(chan struct{}),
	}
	releaseGenerationGate := r.acquireGenerationGate(req.SessionID)
	r.mu.Lock()
	if _, exists := r.sessions[req.SessionID]; exists {
		r.mu.Unlock()
		releaseGenerationGate()
		cancel()
		return nil, errors.New("remote runtime: session already has an active generation")
	}
	r.sessions[req.SessionID] = sess
	r.mu.Unlock()

	registrationCtx, stopRegistration := context.WithTimeout(context.WithoutCancel(ctx), generationControlTimeout)
	registrationAck, registrationErr := r.callRun(registrationCtx, params)
	stopRegistration()
	sess.registrationOnce.Do(func() { close(sess.registrationDone) })
	releaseGenerationGate()
	if registrationErr != nil {
		_, _ = r.abortGeneration(ctx, sess, 0)
		return nil, wire.FromRPCError(registrationErr)
	}
	if registrationAck.ConversationID != r.conversationID(req.SessionID) {
		_, _ = r.abortGeneration(ctx, sess, 0)
		return nil, fmt.Errorf("remote runtime: Pi registration returned conversation %q for %q", registrationAck.ConversationID, r.conversationID(req.SessionID))
	}
	if err := generationCtx.Err(); err != nil {
		_, _ = r.abortGeneration(ctx, sess, 0)
		return nil, err
	}

	ack, err := r.callRun(generationCtx, params)
	if err != nil {
		_, _ = r.abortGeneration(ctx, sess, 0)
		logger.Ctx(ctx).Warn("remote.Runtime: Pi preparation RPC failed",
			zap.Int64("sessionId", req.SessionID),
			zap.String("errorType", fmt.Sprintf("%T", err)))
		return nil, wire.FromRPCError(err)
	}
	if ack.ConversationID != r.conversationID(req.SessionID) {
		_, _ = r.abortGeneration(ctx, sess, 0)
		return nil, fmt.Errorf("remote runtime: Pi preparation returned conversation %q for %q", ack.ConversationID, r.conversationID(req.SessionID))
	}
	providerSessionID := strings.TrimSpace(ack.ProviderSessionID)
	if providerSessionID == "" {
		_, _ = r.abortGeneration(ctx, sess, 0)
		return nil, errors.New("remote runtime: Pi preparation returned empty provider session id")
	}
	sess.mu.Lock()
	sess.providerSessionID = providerSessionID
	sess.result.ProviderSessionID = providerSessionID
	sess.result.LaunchPermissionMode = ack.LaunchPermissionMode
	sess.mu.Unlock()
	return &remotePreparedRun{runtime: r, session: sess, params: params}, nil
}

type remotePreparedRun struct {
	runtime *Runtime
	session *remoteSession
	params  wire.RunParams

	mu      sync.Mutex
	started bool
	closed  bool
}

func (p *remotePreparedRun) ProviderSessionID() string {
	if p == nil || p.session == nil {
		return ""
	}
	p.session.mu.Lock()
	defer p.session.mu.Unlock()
	return p.session.providerSessionID
}

func (p *remotePreparedRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if p == nil || p.runtime == nil || p.session == nil {
		return nil, nil, errors.New("remote runtime: nil prepared Pi generation")
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, errors.New("remote runtime: prepared Pi generation closed")
	}
	if p.started {
		p.mu.Unlock()
		return nil, nil, errors.New("remote runtime: prepared Pi generation already started")
	}
	p.started = true
	p.mu.Unlock()

	p.params.ProviderSessionID = p.ProviderSessionID()
	p.session.mu.Lock()
	p.session.started = true
	p.session.mu.Unlock()
	// A terminal notification may arrive immediately before the start response.
	// Finishing the generation cancels p.session.ctx, but that must not discard
	// an ACK which is already in flight on the same ordered transport.
	startCtx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	ack, err := p.runtime.callRun(startCtx, p.params)
	if err != nil {
		_, _ = p.runtime.abortGeneration(ctx, p.session, 0)
		return nil, nil, wire.FromRPCError(err)
	}
	if ack.ConversationID != p.runtime.conversationID(p.session.id) || strings.TrimSpace(ack.ProviderSessionID) != p.ProviderSessionID() {
		_, _ = p.runtime.abortGeneration(ctx, p.session, 0)
		return nil, nil, errors.New("remote runtime: Pi start acknowledged a different prepared generation")
	}
	p.session.mu.Lock()
	p.session.result.LaunchPermissionMode = ack.LaunchPermissionMode
	p.session.result.ProviderFallbackKey = ack.ProviderFallbackKey
	p.session.mu.Unlock()
	// 与非 Pi 那一路同一条:开轮这一发才落用户行、才有号(准备那一发没有)。
	p.runtime.adoptDispatchedUserMessageSeq(ctx, p.session.id, ack.UserMessageMinSeq, ack.UserMessageSeq)
	logger.Ctx(ctx).Info("remote.Runtime: Pi generation started",
		zap.Int64("sessionId", p.session.id), zap.String("conversationId", ack.ConversationID),
		zap.String("providerSessionId", ack.ProviderSessionID))
	return p.session.events.Out(), p.session.result, nil
}

func (p *remotePreparedRun) Close(ctx context.Context) error {
	if p == nil || p.runtime == nil || p.session == nil {
		return nil
	}
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	_, err := p.runtime.abortGeneration(ctx, p.session, 0)
	return err
}

func (r *Runtime) runDirect(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	params, err := r.buildRunParams(req)
	if err != nil {
		return nil, nil, err
	}
	generationCtx, cancel := context.WithCancel(ctx)
	// 开轮前读一眼帧高水位,把这一轮钉在 seq 时间线上:
	// 不比它新的终态帧都属于已经结束的轮次。见 turnStartFloor。
	floor := r.turnStartFloor(ctx, req.SessionID)
	sess := &remoteSession{
		id:          req.SessionID,
		backendType: engine_profile_entity.BackendType(req.Backend.Type),
		events:      orderedpipe.New[agentruntime.Event](),
		result:      &agentruntime.RunResult{},
		ctx:         generationCtx,
		cancel:      cancel,
		started:     true,
		startSeq:    floor,
		runPending:  true,
	}
	r.mu.Lock()
	r.sessions[req.SessionID] = sess
	r.mu.Unlock()

	ack, err := r.callRun(generationCtx, params)
	sess.mu.Lock()
	sess.runPending = false
	endedBeforeAck := sess.closed
	sess.mu.Unlock()
	if endedBeforeAck {
		// 终态帧先于应答到过(见 runPending):它没取消 ctx,这里替它释放。
		cancel()
	}
	if err != nil {
		r.finishSession(sess, nil)
		fields := make([]zap.Field, 0, 3)
		fields = append(fields, zap.Int64("requestedSid", req.SessionID))
		fields = append(fields, remoteErrorLogFields(err)...)
		logger.Ctx(ctx).Error("remote.Run: RPC failed", fields...)
		return nil, nil, wire.FromRPCError(err)
	}

	// daemon 交回的对话身份就是本端送过去的那一个(它从不发号)。翻回本地会话键,
	// 让「daemon 认下的会话」与本进程表里的那条对得上。
	ackSid := r.localSessionID(ack.ConversationID)
	if ackSid == 0 {
		ackSid = req.SessionID
	}
	sess.mu.Lock()
	sess.id = ackSid
	sess.providerSessionID = strings.TrimSpace(ack.ProviderSessionID)
	sess.result.ProviderSessionID = ack.ProviderSessionID
	sess.result.LaunchPermissionMode = ack.LaunchPermissionMode
	sess.result.ProviderFallbackKey = ack.ProviderFallbackKey
	sess.mu.Unlock()
	if ackSid != req.SessionID {
		r.mu.Lock()
		if r.sessions[req.SessionID] == sess {
			delete(r.sessions, req.SessionID)
			r.sessions[ackSid] = sess
		}
		r.mu.Unlock()
	}
	// 宿主为这一轮的用户消息分配的持久帧号:把游标推进到「我已经持有的内容」,
	// 补齐从此不再把这条本端自己写下的用户消息交回来(spec 2026-09-07 决策 1)。
	// 必须用翻译过的 ackSid —— 游标是按本地会话键存的。
	r.adoptDispatchedUserMessageSeq(ctx, ackSid, ack.UserMessageMinSeq, ack.UserMessageSeq)
	logger.Ctx(ctx).Info("remote.Runtime: session started",
		zap.Int64("sessionId", ackSid), zap.String("conversationId", ack.ConversationID),
		zap.String("backendType", req.Backend.Type))
	return sess.events.Out(), sess.result, nil
}

// crossHostAgentID 决定本地 Agent 主键要不要跟着一轮过线。
//
// 有账号级同步标识时**不发**:对端按 ResolveAgentCwd 解析 Agent 工作目录,agent_id > 0
// 就用它拼 <AppDataDir>/agents/<agent_id>/ —— 而这个号是发起端库里的自增主键,两台桌面
// 端各自从 1 开始。同一个 agentred 上,桌面端 A 的 agent#3 与桌面端 B 的 agent#3 会静默
// 落进同一个目录,两个毫不相干的 Agent 的文件混在一起(SyncAccountID 记下的「两套自建
// 部署的第一个用户都是 1」是同一形状的事故)。省掉它,对端就走 agents/sync-<syncID>/,
// 目录名由跨机唯一的那个标识决定。
//
// 标识为空时照旧发:sync_id 在 DDL 上是 not null default ”,老库里可能留空,两个身份都
// 不发会让对端两头落空直接报错 —— 把一条本来能跑的执行变成失败。那种库上撞号无解,但
// 不该由这里制造新的失败路径。
//
// 只作用于跨机边界。本机执行不经过 wire,照旧用 agents/<agentID>/,老目录不搬家。
func crossHostAgentID(agentID int64, agentSyncID string) int64 {
	if strings.TrimSpace(agentSyncID) != "" {
		return 0
	}
	return agentID
}

// buildRunParams 序列化 agentruntime.RunRequest 成 wire.RunParams。Backend
// 走 json.RawMessage 透传(避免 wire 硬依赖 entity 内部结构),History 通过
// blocks.EncodeAll 转成 StoredBlock 形式。
//
// 故意不发 req.Provider / GatewayURL / GatewayToken —— 见 wire.RunParams 注释:
// daemon 端在 handlers/runtime.go 里自家 ProviderLookup + 自家 Gateway 解出来,
// desktop 那份是本机 127.0.0.1 + 含 APIKey 的明文,跨进程发过去既不可达也不安全。
func (r *Runtime) buildRunParams(req agentruntime.RunRequest) (wire.RunParams, error) {
	backendJSON, err := json.Marshal(req.Backend)
	if err != nil {
		return wire.RunParams{}, fmt.Errorf("marshal backend: %w", err)
	}
	history, err := encodeHistory(req.History)
	if err != nil {
		return wire.RunParams{}, err
	}
	userBlocks, err := blocks.EncodeAll(req.UserBlocks)
	if err != nil {
		return wire.RunParams{}, fmt.Errorf("encode user blocks: %w", err)
	}
	desktopCtlToken, desktopSessionID := desktopCtlCredentials(req)
	return wire.RunParams{
		Backend:           backendJSON,
		EngineProfileID:   req.EngineProfileID,
		AgentID:           crossHostAgentID(req.AgentID, req.AgentSyncID),
		ConversationID:    r.conversationID(req.SessionID),
		Cwd:               req.Cwd,
		Title:             req.Title,
		AgentSyncID:       req.AgentSyncID,
		ProjectSyncID:     req.ProjectSyncID,
		SystemPrompt:      req.SystemPrompt,
		ProviderSessionID: req.ProviderSessionID,
		FreshSession:      req.FreshSession,
		UserText:          req.UserText,
		UserBlocks:        userBlocks,
		SurfaceReplies:    req.SurfaceReplies,
		History:           history,
		Compact:           req.Compact,
		ForkAnchor:        req.ForkAnchor,
		ForkSession:       req.ForkSession,
		PermissionMode:    req.PermissionMode,
		CollaborationMode: req.CollaborationMode,
		MCPServers:        req.MCPServers,
		EnabledPlugins:    req.EnabledPlugins,
		LLMProviderKey:    req.LLMProviderKey,
		LLMModelKey:       remoteModelKey(req),
		ContextWindow:     remoteContextWindow(req),
		CLIModelMode:      req.CLIModelMode,
		CLIModel:          req.CLIModel,
		// 本轮有效力度已由发起端的那一个边界函数合成进 Backend 副本(硬不变量 2),
		// 这里只把它单列过线 —— 浏览器端发的 backend 负载是空壳,只塞负载到不了执行侧。
		ReasoningEffort:  remoteReasoningEffort(req),
		DesktopCtlToken:  desktopCtlToken,
		DesktopSessionID: desktopSessionID,
	}, nil
}

// desktopCtlCredentials 取本轮要交给 agentred 的桌面端 agrctl 会话凭证:token 来自与
// 本地 CLI 注入同一个来源(RunRequest.CtlCredentials()),会话 id 是它绑定的本地会话。
// Endpoint 不过线 —— 桌面端的 127.0.0.1 在 agentred 主机上拨不到,agentred 的 ctl
// 代理经同一条连接转回。签不出 token 时两格成对为空。
func desktopCtlCredentials(req agentruntime.RunRequest) (string, int64) {
	token := req.CtlCredentials().Token
	if token == "" {
		return "", 0
	}
	return token, req.SessionID
}

// remoteContextWindow 取桌面端给这一轮解析出的上下文窗口，没有时为 0。
func remoteContextWindow(req agentruntime.RunRequest) int {
	if req.Effective == nil {
		return 0
	}
	return req.Effective.ContextWindow
}

// remoteReasoningEffort 取本轮交给 runtime 的 Backend 上那一格力度。不在这里重算
// 「会话覆盖 > 后端配置」:那条合成只允许发生在发起端的一个边界函数里(硬不变量 2)。
func remoteReasoningEffort(req agentruntime.RunRequest) string {
	if req.Backend == nil {
		return ""
	}
	return strings.TrimSpace(req.Backend.ReasoningEffort)
}

// remoteModelKey 返回本轮远端执行目标的稳定 ModelKey（决策 11）：直接透传执行侧
// 解析结果（EffectiveLLMConfig v1 seam）的 ModelKey，绝不自行派生 backend 主绑定的
// 固定模型。
//
// 会话是否钉住 provider 只有桌面端知道：chat_svc 的 remoteKeysOnlyEffective 已把
// 「会话钉了 provider → 用会话 ModelKey（空 = provider-default）；未钉 → 用 backend
// 固定模型」这一口径解析好。空 ModelKey 是**有意义的 provider-default**，不是「未
// 提供」——若在这里回落到 backend 固定模型，会话钉 provider-default 就会被 backend
// 固定模型带偏（spec 决策 1），与本地路径 sessionModelKeyFor 的语义分叉。仅当执行侧
// 结果完全缺失（防御）时才回落 backend 绑定。
func remoteModelKey(req agentruntime.RunRequest) string {
	if req.Effective != nil {
		return strings.TrimSpace(req.Effective.ModelKey)
	}
	if req.Backend != nil {
		return strings.TrimSpace(req.Backend.LLMModelKey)
	}
	return ""
}

func encodeHistory(in []agentruntime.HistoryMessage) ([]wire.HistoryMessageWire, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]wire.HistoryMessageWire, 0, len(in))
	for _, m := range in {
		sbs, err := blocks.EncodeAll(withoutToolCwd(m.Blocks))
		if err != nil {
			return nil, fmt.Errorf("encode history blocks: %w", err)
		}
		out = append(out, wire.HistoryMessageWire{Role: m.Role, Blocks: sbs})
	}
	return out, nil
}

// withoutToolCwd 去掉历史里的目录记录(transcriptblocks.ToolCwdBlock)。它只给界面
// 看,执行侧用不上,不随历史发过去。这里是落库历史编给 agentred 的唯一出口,所以只在这里滤一次。
func withoutToolCwd(in []blocks.ContentBlock) []blocks.ContentBlock {
	out := make([]blocks.ContentBlock, 0, len(in))
	for _, b := range in {
		switch b.(type) {
		case transcriptblocks.ToolCwdBlock, *transcriptblocks.ToolCwdBlock:
			continue
		}
		out = append(out, b)
	}
	return out
}

func usageFromWire(u *wire.UsageWire) *provider.Usage {
	if u == nil {
		return nil
	}
	return &provider.Usage{
		PromptTokens:        u.PromptTokens,
		CompletionTokens:    u.CompletionTokens,
		ReasoningTokens:     u.ReasoningTokens,
		CachedTokens:        u.CachedTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		TotalTokens:         u.TotalTokens,
	}
}

// ── server-push handlers ───────────────────────────────────────────────────

// remoteEventLogFields 给一条远端事件配上可安全落日志的身份。
//
// 事件到这里已经是密封值,不再是一段不可信 JSON:类型名由 Go 类型系统给出,
// 天然在词表内,所以原先那道「白名单过滤 kind 字符串」的清洗步骤连同它守护的
// 攻击面一起没有了(载荷也不再有字节数可报)。
func remoteEventLogFields(event agentruntime.Event) []zap.Field {
	if event == nil {
		return nil
	}
	return []zap.Field{zap.String("eventType", fmt.Sprintf("%T", event))}
}

func remoteErrorLogFields(err error) []zap.Field {
	if err == nil {
		return nil
	}
	return []zap.Field{
		zap.String("errorClass", fmt.Sprintf("%T", err)),
		zap.Int("errorBytes", len(err.Error())),
	}
}

// notificationFrameOf 把分派进来的通知帧收窄成具体类型。
//
// 类型不符只可能是本包内部把 handler 接错了表 —— 帧的来源只有 protowire 的转换与
// 补齐解码两处,两处都按 method 产出对应类型。所以这里如实记一行然后放弃这一条,
// 而不是让它继续往下走成一个零值帧。
func notificationFrameOf[T any](ctx context.Context, where string, frame any) (*T, bool) {
	typed, ok := frame.(*T)
	if !ok {
		logger.Ctx(ctx).Warn(where+": 通知帧类型不符",
			zap.String("frameType", fmt.Sprintf("%T", frame)))
		return nil, false
	}
	return typed, true
}

func (r *Runtime) handleEvent(ctx context.Context, params any) (any, error) {
	frame, ok := notificationFrameOf[wire.EventFrame](ctx, "remote.handleEvent", params)
	if !ok {
		return nil, nil
	}
	// 线上身份是 conversation_id;本进程的会话表按 int64 索引(决策 6),翻译只在这里。
	sid := r.localSessionID(frame.ConversationID)
	if frame.Preview {
		// 预览帧只用于即时呈现:它**不进这条会话的事件流**,因为那条流就是消费方的
		// 转录来源(chat_svc 的累积器逐条追加)。同一段内容随后会以持久帧的身份再来
		// 一次,两条都累积就是同一段话记两遍 —— 而它正是重连补齐「重发已看过内容」
		// 的另一半(规格 2026-09-05「两级帧与补齐」第 1/2 条)。
		r.deliverPreview(sid, frame.Event)
		return nil, nil
	}
	if used, ok := frame.Event.(agentruntime.UsageRecorded); ok {
		// 用量不是转录内容:不进这一轮的事件流,轮次之间到的也不开补齐轮。
		r.deliverUsage(ctx, sid, frame.ConversationID, used)
		return nil, nil
	}
	r.mu.RLock()
	sess := r.sessions[sid]
	knownSids := make([]int64, 0, len(r.sessions))
	for k := range r.sessions {
		knownSids = append(knownSids, k)
	}
	r.mu.RUnlock()
	if sess == nil && frame.Seq <= 0 {
		// 帧上没有重放序号(seq <= 0)就不属于任何补齐轮:发它的对端没给这一格。解码
		// 前丢掉,只记有序的元数据,不把不可信载荷写进日志。
		fields := make([]zap.Field, 0, 4)
		fields = append(fields,
			zap.Int64("frameSid", sid),
			zap.Int64s("knownSids", knownSids),
		)
		fields = append(fields, remoteEventLogFields(frame.Event)...)
		logger.Ctx(ctx).Warn("remote.handleEvent: event for unknown session dropped", fields...)
		return nil, nil
	}
	ev := frame.Event
	if sess != nil && frame.Seq > 0 && frame.Seq <= sess.startSeq {
		// 补齐回放上来的、属于**已结束轮次**的事件:它在开轮之前就落库了。放进当前
		// 这一轮的 events,上一轮的 TextDelta 会一字不差地追加到用户刚发出的那条消息
		// 的回答里 —— 用户看到的是一段答非所问的历史。它归补齐轮。
		logger.Ctx(ctx).Debug("remote.Runtime: event from an ended turn — routed to catch-up",
			zap.Int64("sessionId", sid), zap.Int64("seq", frame.Seq),
			zap.Int64("turnStartSeq", sess.startSeq))
		sess = nil
	}
	if sess == nil {
		// 带 seq 的事件必定来自认得补齐族的 daemon:它要么是重放上来的历史,要么是
		// 一条本进程还没有轮次去接的实时通知(App 刚重启)。两种都是用户没见过的
		// 转录内容,交给补齐轮落成一轮,不丢掉。
		if frame.Seq > 0 && r.deliverToCatchUpTurn(ctx, sid, ev) {
			return nil, nil
		}
		fields := make([]zap.Field, 0, 4)
		fields = append(fields,
			zap.Int64("frameSid", sid),
			zap.Int64s("knownSids", knownSids),
		)
		fields = append(fields, remoteEventLogFields(frame.Event)...)
		logger.Ctx(ctx).Warn("remote.handleEvent: event for unknown session dropped", fields...)
		return nil, nil
	}
	sess.mu.Lock()
	if !sess.started {
		sess.mu.Unlock()
		logger.Ctx(ctx).Warn("remote.handleEvent: event before prepared generation start dropped",
			zap.Int64("sessionId", sid),
			zap.String("eventType", fmt.Sprintf("%T", ev)))
		return nil, nil
	}
	if sess.closed {
		sess.mu.Unlock()
		logger.Ctx(ctx).Warn("remote.handleEvent: event after session close dropped",
			zap.Int64("sessionId", sid),
			zap.String("eventType", fmt.Sprintf("%T", ev)))
		return nil, nil
	}
	// 投递走 orderedpipe.Push:永不阻塞。这是硬要求 —— 调用它的是 protorpc 读循环
	// (conn.Serve inline 派发通知),它同时还负责把 RPC 应答交回等待方。在这里停一下,
	// 停的是整条连接:所有会话的通知与所有在飞 RPC 的应答一起停,而解除阻塞要等消费方
	// 先走,消费方却可能正等着一个回不来的应答 —— 闭环。
	//
	// 旧实现用「有界 128 + 溢出取消这一个 generation」达到同样的不阻塞,但代价太重:
	// 消费方(chat_svc 的 turn 循环)只要卡一下 —— 一条 12MB 的 blocks_json 检查点就够
	// —— 用户这一轮就被判死,前端拿到一句 "event delivery exceeded bounded buffer"。
	// 128 帧在流式回复里不过一两秒的量。管道两头都占:读循环照样不阻塞,慢消费方只是
	// 慢。代价是消费方真停摆时缓冲无上限,那是 bug 不是稳态(见 orderedpipe 包注释)。
	sess.events.Push(ev)
	sess.mu.Unlock()
	logger.Ctx(ctx).Debug("remote.handleEvent: event delivered",
		zap.Int64("sessionId", sid),
		zap.String("eventType", fmt.Sprintf("%T", ev)))
	return nil, nil
}

// deliverPreview 把一条预览帧里的事件交给呈现出口。没接出口就丢 —— 预览帧丢失即
// 丢失、不补(规格「两级帧与补齐」),它的内容此刻正被宿主 checkpoint 进块表,补齐读
// 的是那一份。
func (r *Runtime) deliverPreview(sid int64, ev agentruntime.Event) {
	if r.previewSink == nil || ev == nil {
		return
	}
	r.previewSink.OnPreviewEvent(sid, ev)
}

func (r *Runtime) handleRunResultDone(ctx context.Context, params any) (any, error) {
	frame, ok := notificationFrameOf[wire.RunResultDoneFrame](ctx, "remote.handleRunResultDone", params)
	if !ok {
		return nil, nil
	}
	sid := r.localSessionID(frame.ConversationID)
	r.mu.RLock()
	sess, ok := r.sessions[sid]
	r.mu.RUnlock()
	if ok && frame.Seq > 0 && frame.Seq <= sess.startSeq {
		// 补齐回放上来的、属于**已结束轮次**的终态帧:它在开轮之前就落库了,不可能是
		// 这一轮的结果。放它进去会删掉会话表里当前这一轮、用旧结果覆盖它的 RunResult、
		// 并 close 掉它的 events —— 用户刚发出的消息瞬间「结束」并带着上一轮的答案,
		// 其后的实时帧则全部走 handleEvent 的「未知会话」被丢弃。
		//
		// 它与同一轮回放上来的事件走同一个去处:补齐轮。事件在 handleEvent 里按同一条
		// 判据分流,这一帧则是那一轮的收尾 —— 两者合起来,回放的每一轮都完整落成一张
		// 自己的卡片,而不是揉进用户刚发起的这一轮里。
		logger.Ctx(ctx).Warn("remote.Runtime: runResultDone from an ended turn — routed to catch-up",
			zap.Int64("sessionId", sid),
			zap.Int64("seq", frame.Seq),
			zap.Int64("turnStartSeq", sess.startSeq))
		// 它是**那一轮**的收尾:补齐轮攒的正是那一轮的内容,到此为止。
		r.closeCatchUpTurn(ctx, *frame)
		return nil, nil
	}
	if !ok {
		logger.Ctx(ctx).Info("remote.handleRunResultDone: no live generation for terminal frame",
			zap.Int64("sessionId", sid),
			zap.Int("stopErrCode", frame.StopErrCode))
		// 本进程没有这一轮(App 重启后补齐回放的整轮就长这样):补齐轮攒到这里为止。
		r.closeCatchUpTurn(ctx, *frame)
		return nil, nil
	}
	// The provider session identity only discriminates stale generations for Pi
	// prepared runs, where the pre-prompt fork fixes it before Start. Direct runs
	// (e.g. a claudecode fork on Regenerate) legitimately change the provider
	// session during the turn, so comparing it would drop the real terminal frame
	// and leave the events channel open forever; the map-identity check below
	// already guards against a replaced generation for those runs.
	sess.mu.Lock()
	piGeneration := sess.backendType == engine_profile_entity.TypePiAgent
	expectedProviderSessionID := sess.providerSessionID
	sess.mu.Unlock()
	if piGeneration && expectedProviderSessionID != "" && frame.ProviderSessionID != "" &&
		frame.ProviderSessionID != expectedProviderSessionID {
		logger.Ctx(ctx).Warn("remote.handleRunResultDone: stale generation dropped",
			zap.Int64("sessionId", sid),
			zap.Int("stopErrCode", frame.StopErrCode))
		return nil, nil
	}
	r.mu.Lock()
	if r.sessions[sid] != sess {
		r.mu.Unlock()
		logger.Ctx(ctx).Warn("remote.handleRunResultDone: replaced generation dropped",
			zap.Int64("sessionId", sid),
			zap.Int("stopErrCode", frame.StopErrCode))
		return nil, nil
	}
	delete(r.sessions, sid)
	r.mu.Unlock()

	sess.mu.Lock()
	// 终态帧只说明这一轮结束了,不是放弃它:runtime.run 的应答还在路上时,ctx 留给
	// runDirect 收到应答后再释放(见 runPending)。
	if sess.cancel != nil && !sess.runPending {
		sess.cancel()
	}
	sess.result.ProviderSessionID = frame.ProviderSessionID
	sess.result.UserAnchor = frame.UserAnchor
	sess.result.Model = frame.Model
	sess.result.ContextWindow = frame.ContextWindow
	sess.result.TurnToken = frame.TurnToken
	if frame.Usage != nil {
		// provider.Usage 没 JSON tag,wire 端用 UsageWire 中转,这里 1:1 拷回。
		sess.result.Usage = usageFromWire(frame.Usage)
	}
	sess.result.StopErr, sess.result.Preempted = stopErrFromFrame(*frame), frame.Preempted
	r.noteCLIModelResult(sid, frame.Model, sess.result.StopErr)
	if !sess.closed {
		sess.closed = true
		sess.events.Close()
	}
	sess.mu.Unlock()
	logger.Ctx(ctx).Info("remote.handleRunResultDone: session ended",
		zap.Int64("sessionId", sid),
		zap.Bool("hasStopErr", frame.StopErrMsg != ""),
		zap.Int("stopErrBytes", len(frame.StopErrMsg)),
		zap.Int("stopErrCode", frame.StopErrCode))
	return nil, nil
}

func stopErrFromFrame(f wire.RunResultDoneFrame) error {
	if f.StopErrCode == 0 && f.StopErrMsg == "" {
		return nil
	}
	if sent := wire.SentinelFromCode(f.StopErrCode); sent != nil {
		return sent
	}
	return errors.New(f.StopErrMsg)
}

// ── control RPCs ────────────────────────────────────────────────────────────

// Steer 把消息原样交给执行端:收不收、实际采用哪种方式都由那边在跑的 runtime 说了算。
func (r *Runtime) Steer(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	receipt, _, err := r.SteerHosted(ctx, sessionID, req)
	return receipt, err
}

// SteerHosted 同 Steer,并交回执行端收下之后的队列版本(RuntimeSteerResponse.queue_revision)。
func (r *Runtime) SteerHosted(
	ctx context.Context, sessionID int64, req agentruntime.SteerRequest,
) (receipt agentruntime.SteerReceipt, queueRevision uint64, err error) {
	params := wire.SteerParams{
		QueuedID: req.QueuedID, Text: req.Text, SurfaceReplies: req.SurfaceReplies, Mode: req.Mode,
		SourceDevice: req.SourcePeer, SourceDeviceName: req.SourceName, Origin: req.Origin,
	}
	if len(req.Blocks) > 0 {
		stored, err := blocks.EncodeAll(req.Blocks)
		if err != nil {
			return agentruntime.SteerReceipt{}, 0, fmt.Errorf("encode steer blocks: %w", err)
		}
		params.UserBlocks = stored
	}
	return r.callSteer(ctx, sessionID, params)
}

// ChangeSteerMode 实现 agentruntime.SteerModeChanger。
func (r *Runtime) ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	receipt, _, err := r.callSteer(ctx, sessionID, wire.SteerParams{QueuedID: queuedID, Mode: mode, ChangeMode: true})
	return receipt, err
}

func (r *Runtime) callSteer(
	ctx context.Context, sessionID int64, params wire.SteerParams,
) (receipt agentruntime.SteerReceipt, queueRevision uint64, err error) {
	if !r.hasSession(sessionID) {
		return receipt, 0, agentruntime.ErrNoActiveTurn
	}
	if !r.Connected() {
		// 正在重连:没发出去,调用方可以放心让用户重发(与 OutcomeUnknown 相对)。
		return receipt, 0, ErrDaemonDisconnected
	}
	params.ConversationID, params.PeerFingerprint = r.conversationID(sessionID), r.originFor(sessionID)
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeSteer, wire.MethodSteer, protowire.SteerParamsToProto(params))
	if err != nil {
		return receipt, 0, err
	}
	result := protowire.SteerResultFromProto(res)
	receipt = agentruntime.SteerReceipt{
		Mode: result.Mode, State: result.State, Cancellable: result.Cancellable, CanSendNow: result.CanSendNow,
	}
	return receipt, result.QueueRevision, nil
}

// SessionDeliveryProfile 向执行端问这条会话的 DeliveryProfile,并记下供 DeliveryProfile 同步返。
// 问不到时交回手上已有的那份,与错误一起。它带 ctx、会失败,理由同 PendingWaiters。
func (r *Runtime) SessionDeliveryProfile(ctx context.Context, sessionID int64, bt engine_profile_entity.BackendType) (agentruntime.DeliveryProfile, error) {
	res, err := callSentinel(ctx, r, wirecall.RuntimeCapabilities, &agentrewire.RuntimeCapabilitiesRequest{
		BackendType: string(bt), ConversationId: r.conversationID(sessionID),
	})
	if err != nil {
		return r.lastDeliveryProfile(sessionID, bt), err
	}
	profile := protowire.DeliveryProfileFromProto(res.GetDelivery())
	r.mu.Lock()
	r.sessionDelivery[sessionID] = profile
	r.mu.Unlock()
	return profile, nil
}

// DeliveryProfile 实现 agentruntime.DeliveryProfiler,不拨号。认不出会话的后端时按 claudecode 答
// (同 defaultCapsBeforePrefetch)。
func (r *Runtime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	backendType := engine_profile_entity.TypeClaudeCode
	r.mu.RLock()
	if sess := r.sessions[sessionID]; sess != nil && sess.backendType != "" {
		backendType = sess.backendType
	}
	r.mu.RUnlock()
	return r.lastDeliveryProfile(sessionID, backendType)
}

// lastDeliveryProfile 是执行端最近一次对这条会话的答法;没问过时是它对这个后端的通常答法,
// 连那也没问过时按本机登记的同一个后端:两端协议版本相同,答法来自同一份代码。
func (r *Runtime) lastDeliveryProfile(sessionID int64, bt engine_profile_entity.BackendType) agentruntime.DeliveryProfile {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if profile, ok := r.sessionDelivery[sessionID]; ok {
		return profile
	}
	if profile, ok := r.delivery[bt]; ok {
		return profile
	}
	return agentruntime.DeliveryProfileOf(agentruntime.RuntimeFor(bt), 0)
}

// CancelSteer 不看本机是否还登记着这条会话的轮次(同 StopBackgroundTask):队列在 agentred 上,断开
// 之后那边的一轮可能还在跑,还排着没有只有它知道。
func (r *Runtime) CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error) {
	if r.conversationID(sessionID) == "" {
		return nil, agentruntime.ErrNoActiveTurn
	}
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeCancelSteer, wire.MethodCancelSteer, &agentrewire.RuntimeCancelSteerRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), QueuedId: queuedID})
	if err != nil {
		return nil, err
	}
	return res.GetRemoved(), nil
}

// 这里刻意**没有** DrainPending(不实现 agentruntime.SteerDrainer):一轮收尾时还没送进去
// 的插话由执行这一轮的 agentred 自己按原顺序开下一轮送出(spec 2026-11-25 Design 10),
// 那一轮以 autonomousTurn.* 推上来。桌面端再取一次就是把同一条插话送两遍 —— chat_svc
// 只在 runner 实现 SteerDrainer 时补发,所以缺这个方法就是「远端会话由 agentred 补发」。

func (r *Runtime) Abort(ctx context.Context, sessionID int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	r.mu.RLock()
	sess := r.sessions[sessionID]
	r.mu.RUnlock()
	// 本进程在跑 Pi generation:走本地收尾路径(main 的 Pi abort)。
	if sess != nil && sess.backendType == engine_profile_entity.TypePiAgent {
		return r.abortGeneration(ctx, sess, turnToken)
	}
	// 其余会话(含补齐进 tracked / autoSessions 的 R12 远端会话):用 HEAD 的
	// hasSession 判定 + origin 路由,避免把无本地 Run 的会话拦成 ErrNoActiveTurn。
	if !r.hasSession(sessionID) {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeAbort, wire.MethodAbort, &agentrewire.RuntimeAbortRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), TurnToken: turnToken})
	if err != nil {
		return agentruntime.AbortOutcome{}, err
	}
	return abortOutcomeOf(res), nil
}

func abortOutcomeOf(res *agentrewire.RuntimeAbortResponse) agentruntime.AbortOutcome {
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKind(res.GetTurnKind()), Undelivered: int(res.GetUndelivered())}
}

// StopBackgroundTask 不看本机是否还登记着这条会话的轮次:后台任务活过发起它的那一轮,
// agent 已不在时也只有 agentred 能按 task_id 找到它的卡并收尾(规格 2026-12-01「点停止而
// agent 已经不在时」)。没有对话身份 = 从没在 agentred 上跑过,那里没有它的任务。
func (r *Runtime) StopBackgroundTask(ctx context.Context, sessionID int64, taskID string) error {
	conversationID := r.conversationID(sessionID)
	if conversationID == "" {
		return agentruntime.ErrNoActiveTurn
	}
	_, err := callSession(ctx, r, sessionID, wirecall.RuntimeStopBackgroundTask, wire.MethodStopBackgroundTask, &agentrewire.RuntimeStopBackgroundTaskRequest{ConversationId: conversationID, PeerFingerprint: string(r.originFor(sessionID)), TaskId: taskID})
	return err
}

// SetCLIModel 沿附着会话的控制通道转交执行设备，拒绝原文不改写。
func (r *Runtime) SetCLIModel(ctx context.Context, sessionID int64, value string) error {
	// 常驻 CLI 活过轮次；本地 events 流已关闭也要向执行端发请求，必要时由 callSession 接管。
	_, err := callSession(ctx, r, sessionID, wirecall.RuntimeSetCLIModel, wire.MethodSetCLIModel, &agentrewire.RuntimeSetCLIModelRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), Value: value})
	r.noteCLIModelSwitch(sessionID, value, err)
	return err
}

// InjectSubagentEvents 把 `agrctl send --wait` 子会话的一批事件交给 agentred,由它写进这条会话
// 的父转录(spec 2026-10-27「agrctl send 子代理卡」Remote sessions 第 2 条):进行中的轮直接写,
// 已结束的轮写回原消息。一批一次往返;不看本机是否还登记着这条会话的轮次 —— 后台 shell 调用
// 的卡在父轮结束后照样要更新,只要认得这条会话的线上身份即可。
func (r *Runtime) InjectSubagentEvents(ctx context.Context, sessionID int64, toolCallID string, events []agentruntime.Event) error {
	conversationID := r.conversationID(sessionID)
	if conversationID == "" {
		return fmt.Errorf("remote.Runtime.InjectSubagentEvents: session %d has no conversation id", sessionID)
	}
	req := &agentrewire.RuntimeInjectSubagentEventsRequest{
		ConversationId:  conversationID,
		PeerFingerprint: string(r.originForConversation(conversationID)),
		ToolCallId:      toolCallID,
	}
	for _, ev := range events {
		frame, err := injectedEventFrame(conversationID, ev)
		if err != nil {
			return err
		}
		req.Events = append(req.Events, frame)
	}
	_, err := callSentinel(ctx, r, wirecall.RuntimeInjectSubagentEvents, req)
	return err
}

// injectedEventFrame 按运行时事件通知的同一套编码包一条事件,agentred 那一侧原样解回。
func injectedEventFrame(conversationID string, ev agentruntime.Event) (*agentrewire.RuntimeEventNotification, error) {
	raw, err := protowire.MarshalEventNotification(conversationID, 0, ev, false)
	if err != nil {
		return nil, err
	}
	var frame agentrewire.RpcFrame
	if err := proto.Unmarshal(raw, &frame); err != nil {
		return nil, err
	}
	return frame.GetNotification().GetRuntimeEvent(), nil
}

func (r *Runtime) SetPermissionMode(ctx context.Context, sessionID int64, mode string) error {
	if !r.hasSession(sessionID) {
		return agentruntime.ErrNoActiveTurn
	}
	_, err := callSession(ctx, r, sessionID, wirecall.RuntimeSetPermissionMode, wire.MethodSetPermissionMode, &agentrewire.RuntimeSetPermissionModeRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), Mode: mode})
	return err
}

func (r *Runtime) SubmitAnswer(ctx context.Context, sessionID int64, requestID string, questions []agentruntime.AskQuestion, answers []agentruntime.AskAnswer, skipped bool) error {
	if !r.hasSession(sessionID) {
		return agentruntime.ErrNoActiveTurn
	}
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeSubmitAnswer, wire.MethodSubmitAnswer, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), RequestId: requestID, Questions: protowire.AskQuestionsToProto(questions), Answers: protowire.AskAnswersToProto(answers), Skipped: skipped})
	if err != nil {
		return err
	}
	return controlResultError(wire.PeerSessionControlResult{AlreadyHandled: res.GetAlreadyHandled()})
}

func (r *Runtime) SubmitToolPermission(ctx context.Context, sessionID int64, requestID string, allow, alwaysAllowSession bool, denyReason string) error {
	if !r.hasSession(sessionID) {
		return agentruntime.ErrNoActiveTurn
	}
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeSubmitToolPermission, wire.MethodSubmitToolPermission, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)), RequestId: requestID, Allow: allow, AlwaysAllowSession: alwaysAllowSession, DenyReason: denyReason})
	if err != nil {
		return err
	}
	return controlResultError(wire.PeerSessionControlResult{AlreadyHandled: res.GetAlreadyHandled()})
}

// PendingWaiters 交出那台 daemon 上这条会话此刻仍在阻塞的全部待决策 —— 与
// SubmitAnswer / SubmitToolPermission 这两个写侧同源的读侧。
//
// 它刻意**不**实现 agentruntime.WaiterLister,尽管名字与语义都对得上:那个接口没有
// 错误返回,契约明写 PendingWaiters 是一次进程内内存快照读(mirrors
// SteerDrainer.DrainPending)、不是 I/O 调用。远端这一路偏偏是一次 RPC —— 会阻塞、
// 会失败,而在没有错误返回的形状里,失败只能被降级成零值快照;零值快照的语义又恰好是
// 「确实没有待决策」。于是一次瞬时网络故障就把一条正卡在审批上的会话画成空闲:用户
// 看不到卡片,也无从知道自己漏了什么。所以远端走自己的形状,把错误如实交给调用方,
// 由它决定是报错还是回退(LSP:实现不得悄悄违背接口契约)。
//
// 不像别的控制类调用那样先过 hasSession:这是只读快照,daemon 对不属于调用方 / 它不
// 认识的会话本就回空列表而不是报错(R7),本地再加一道「不认识就当空」只会多造一个
// 说不清是「真没有」还是「本机没跟上」的静默分支。
func (r *Runtime) PendingWaiters(ctx context.Context, sessionID int64) (wire.SessionPendingWaitersResult, error) {
	res, err := callSentinel(ctx, r, wirecall.SessionPendingWaiters, &agentrewire.SessionPendingWaitersRequest{ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID))})
	if err != nil {
		return wire.SessionPendingWaitersResult{}, err
	}
	return protowire.PendingWaitersResponseFromProto(res), nil
}

func controlResultError(res wire.PeerSessionControlResult) error {
	if res.AlreadyHandled {
		return agentruntime.ErrWaiterNotFound
	}
	return nil
}

func (r *Runtime) GetGoal(ctx context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	params, err := r.goalParams(req)
	if err != nil {
		return nil, err
	}
	request, err := r.buildGoalRequest(ctx, params)
	if err != nil {
		return nil, err
	}
	res, err := callSentinel(ctx, r, wirecall.RuntimeGoalGet, request)
	if err != nil {
		return nil, err
	}
	return protowire.GoalResponseFromProto(res), nil
}

func (r *Runtime) SetGoal(ctx context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	params, err := r.goalParams(req)
	if err != nil {
		return nil, err
	}
	request, err := r.buildGoalRequest(ctx, params)
	if err != nil {
		return nil, err
	}
	res, err := callSentinel(ctx, r, wirecall.RuntimeGoalSet, request)
	if err != nil {
		return nil, err
	}
	return protowire.GoalResponseFromProto(res), nil
}

func (r *Runtime) ClearGoal(ctx context.Context, req agentruntime.GoalRequest) (bool, error) {
	params, err := r.goalParams(req)
	if err != nil {
		return false, err
	}
	request, err := r.buildGoalRequest(ctx, params)
	if err != nil {
		return false, err
	}
	res, err := callSentinel(ctx, r, wirecall.RuntimeGoalClear, request)
	if err != nil {
		return false, err
	}
	return res.GetCleared(), nil
}

func (r *Runtime) goalParams(req agentruntime.GoalRequest) (wire.GoalParams, error) {
	var backendJSON json.RawMessage
	if req.Backend != nil {
		raw, err := json.Marshal(req.Backend)
		if err != nil {
			return wire.GoalParams{}, fmt.Errorf("marshal backend: %w", err)
		}
		backendJSON = raw
	}
	return wire.GoalParams{
		ConversationID:    r.conversationID(req.SessionID),
		PeerFingerprint:   r.originFor(req.SessionID),
		AgentID:           crossHostAgentID(req.AgentID, req.AgentSyncID),
		AgentSyncID:       req.AgentSyncID,
		ProviderSessionID: req.ProviderSessionID,
		Backend:           backendJSON,
		Cwd:               req.Cwd,
		Objective:         req.Objective,
		Status:            req.Status,
		TokenBudget:       req.TokenBudget,
		LLMProviderKey:    remoteGoalProviderKey(req),
		LLMModelKey:       remoteGoalModelKey(req),
	}, nil
}

// remoteGoalProviderKey 返回 goal 的执行侧 ProviderKey（决策 11）：优先取执行侧
// 解析结果，缺省回落 backend 主绑定 —— 与 Run 的 effectiveProviderKey 同口径，
// 保证 goal 与 turn 共用同一个 CLI 会话池时启动期比对键不翻转。
func remoteGoalProviderKey(req agentruntime.GoalRequest) string {
	if req.Effective != nil {
		if pk := strings.TrimSpace(req.Effective.ProviderKey); pk != "" {
			return pk
		}
	}
	if req.Backend != nil {
		return strings.TrimSpace(req.Backend.LLMProviderKey)
	}
	return ""
}

// remoteGoalModelKey 返回 goal 的执行侧 ModelKey（决策 11），语义同 remoteModelKey：
// 直接透传执行侧结果，空 ModelKey（provider-default）不被 backend 固定模型带偏。
func remoteGoalModelKey(req agentruntime.GoalRequest) string {
	if req.Effective != nil {
		return strings.TrimSpace(req.Effective.ModelKey)
	}
	if req.Backend != nil {
		return strings.TrimSpace(req.Backend.LLMModelKey)
	}
	return ""
}

// ── helpers ─────────────────────────────────────────────────────────────────

func (r *Runtime) abortGeneration(ctx context.Context, sess *remoteSession, turnToken uint64) (agentruntime.AbortOutcome, error) {
	if sess == nil {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	r.mu.RLock()
	current := r.sessions[sess.id] == sess
	r.mu.RUnlock()
	if !current {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}

	// Cancellation is owner-local and must reach preparation immediately. Only
	// the SessionID-only daemon Abort call waits behind the generation gate.
	sess.mu.Lock()
	if sess.cancel != nil {
		sess.cancel()
	}
	registrationDone := sess.registrationDone
	sess.mu.Unlock()
	if registrationDone != nil {
		<-registrationDone
	}

	releaseGenerationGate := r.acquireGenerationGate(sess.id)
	defer releaseGenerationGate()
	r.mu.RLock()
	current = r.sessions[sess.id] == sess
	r.mu.RUnlock()
	if !current {
		return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
	}
	sess.abortOnce.Do(func() {
		base := ctx
		if base == nil {
			base = context.Background()
		}
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(base), generationControlTimeout)
		defer cancel()
		res, err := callSentinel(abortCtx, r, wirecall.RuntimeAbort, &agentrewire.RuntimeAbortRequest{ConversationId: r.conversationID(sess.id), TurnToken: turnToken})
		if errors.Is(err, agentruntime.ErrNoActiveTurn) {
			err = nil
		}
		sess.abortErr = err
		sess.abortOutcome = abortOutcomeOf(res)
		r.finishSession(sess, agentruntime.ErrAborted)
	})
	return sess.abortOutcome, sess.abortErr
}

func (r *Runtime) finishSession(sess *remoteSession, stopErr error) {
	if sess == nil {
		return
	}
	r.mu.Lock()
	if r.sessions[sess.id] == sess {
		delete(r.sessions, sess.id)
	}
	r.mu.Unlock()
	sess.mu.Lock()
	if sess.cancel != nil {
		sess.cancel()
	}
	if stopErr != nil && sess.result != nil && sess.result.StopErr == nil {
		sess.result.StopErr = stopErr
	}
	if !sess.closed {
		sess.closed = true
		sess.events.Close()
	}
	sess.mu.Unlock()
}

func (r *Runtime) acquireGenerationGate(sid int64) func() {
	r.mu.Lock()
	gate := r.generationGates[sid]
	if gate == nil {
		gate = &generationGate{}
		r.generationGates[sid] = gate
	}
	gate.refs++
	r.mu.Unlock()

	gate.mu.Lock()
	return func() {
		gate.mu.Unlock()
		r.mu.Lock()
		gate.refs--
		if gate.refs == 0 && r.generationGates[sid] == gate {
			delete(r.generationGates, sid)
		}
		r.mu.Unlock()
	}
}

func (r *Runtime) hasSession(sid int64) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.sessions[sid]
	if ok {
		return true
	}
	// 已登录 daemon 上同账号客户端要操作别的对端发起的会话(R12):那条会话没有本地
	// Run,是经补齐被接管进 tracked / autoSessions 的。不把它们算进来,控制请求就会
	// 被 ErrNoActiveTurn 拦在本地 —— 用户能看到那条会话却发不了指令。
	if _, ok = r.autoSessions[sid]; ok {
		return true
	}
	_, ok = r.tracked[sid]
	return ok
}

// callSentinel 跑一次不带会话身份的调用。
//
// method 收的是 wirecall 里那个方法的**函数本身**,不是方法号 —— 「方法号 ↔ 消息
// 类型」的配对因此一次都不在这里出现,它在 pkg/wire/wirecall 里。
//
// 失败时交回的是应答的零值(nil 指针)。调用方照旧可以对它取值:生成的 getter 对
// nil 接收者返回零值,与从前那种「先分配好、失败时保持空」的形状等价。
func callSentinel[Req proto.Message, Resp proto.Message](
	ctx context.Context, r *Runtime,
	method func(context.Context, wirecall.Caller, Req) (Resp, error), request Req,
) (Resp, error) {
	resp, err := method(ctx, r.conn(), request)
	if err != nil {
		return resp, fromProtobufError(err)
	}
	return resp, nil
}

// callSession 是带会话身份的控制类调用。ErrNoActiveTurn 时**重新接管一次再重试**。
//
// 为什么必须重试:daemon 的 runtime.* 是 per-connection 注册进共享 registry 的,
// 每条新连接都会带着一张空的会话表把它们重新注册一遍,把上一次 runtime.session.attach
// 的接管静默还原。而桌面端同时握着 2-3 条同指纹连接(连接池 / 设备心跳 / 刷新探测),
// 只要其中任意一条重连过,接管就没了 —— 此后提交决策会被 daemon 的幂等折叠(R8)
// 折成 OK,会话永久停在等待输入上。所以接管必须是可反复发起的。
func callSession[Req proto.Message, Resp proto.Message](
	ctx context.Context, r *Runtime, sessionID int64,
	method func(context.Context, wirecall.Caller, Req) (Resp, error), label string, request Req,
) (Resp, error) {
	resp, err := callSentinel(ctx, r, method, request)
	// canReconnect 同时管住两件事:没装重连端口的调用方(老接线、单测)一律走今天
	// 的路径,不会凭空多出一次 attach。
	if err == nil || !errors.Is(err, agentruntime.ErrNoActiveTurn) || !r.canReconnect() {
		return resp, err
	}
	if _, aerr := r.attachSession(ctx, sessionID); aerr != nil {
		logger.Ctx(ctx).Warn("remote.Runtime: re-attach before retry failed",
			zap.Int64("sessionId", sessionID), zap.String("method", label), zap.Error(aerr))
		return resp, err
	}
	logger.Ctx(ctx).Info("remote.Runtime: re-attached session, retrying control call",
		zap.Int64("sessionId", sessionID), zap.String("method", label))
	return callSentinel(ctx, r, method, request)
}
