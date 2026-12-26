// Package handlers — runtime.go implements the runtime.* RPC surface,
// a 1:1 transparent proxy of agentruntime.Runtime + its 7 optional control
// sub-interfaces (Steerer / SteerCanceler / SteerDrainer / Aborter /
// PermissionModeSetter / AskAnswerSink / ToolPermissionSink). Each RPC
// method either delegates straight to the backend runtime or returns the
// agentruntime sentinel that the wire codec maps to the client.
//
// 单连接寿命内会有多个 sessionID（每个 chat session 一个）。非 Pi runtime.run
// 直接启动 fanout；Pi 复用同一方法依次注册 generation、PrepareRun、Start。启动后
// fanout 把 backend events 推到 runtime.event notification，channel close 后再发
// runtime.runResultDone 终态帧;之后 session 从 sessions
// map 摘除,gateway token revoke。所有控制方法（Steer / Abort / ...）按
// sessionID 查 backendType,再 type-assert backend runtime 拿对应的子接口,
// 没实现就返 ErrUnsupported,session 不在就返 ErrNoActiveTurn —— 两者都被
// 协议适配层翻译成稳定的类型化 RPC error code 跨进程传递。
package handlers

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/connection"
	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/ctlskill"
	"github.com/agentre-hub/agentre/internal/pkg/idgen"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnstats"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/turnstate"
)

// RuntimeDeps are the explicit constructor inputs for RuntimeHandlers. All
// fields are required except RuntimeFor (defaults to agentruntime.RuntimeFor).
type RuntimeDeps struct {
	// NotifyFor 解析「此刻活着的、属于该对端的」推送端口,没有则返回 nil。它是函数而
	// 不是一个 NotifierPort,因为 RuntimeHandlers 是 per-connection 构造的,而 fanout /
	// forwardAutonomousTurn 的 goroutine 会活过那条连接:静态捕获的端口在客户端重连后
	// 仍指向已死的旧连接,通知就再也发不出去了(见 daemon.bindProtobufConn 注释)。
	NotifyFor func(peerFingerprint devicefp.Initiator) NotifierPort
	// Transcript 是转录的写入口(消息行 + 块行),Daemon 级(每个 daemon 一份),
	// 不随连接生灭。
	Transcript TranscriptPort
	// SubagentCards 找回住在已收口消息里的后台任务派遣卡(Daemon 级),供轮外翻转它的终态。
	// nil = 不接,后台卡停在它收口时的样子。
	SubagentCards SubagentCardPort
	// CardSettle 与 TaskCards 是「点停止而 agent 已不在」那一条路:按 task_id 找到卡
	// (TaskCards),按共用规则收尾(CardSettle)。任一为 nil = 不接,停止照旧只回答
	// 「没有活跃轮次」。
	CardSettle SubagentCardSettlePort
	TaskCards  SubagentTaskCardPort
	// OpenCards 是「agent 进程退出」那一条路:列出这条对话里没有结果的卡,按归属逐张收尾
	// (CardSettle)。nil = 不接,进程退出时不收尾,卡留给下次启动清理。
	OpenCards SubagentOpenCardPort
	// Processes 是 Daemon 级的本机 agent 进程账(任务归属、退出收尾、每个进程的自主续轮转发)。
	// 它必须 Daemon 级:进程与它的流活过发起它的那条连接,停止也常落在另一条连接上。nil 时
	// NewRuntimeHandlers 给这个 handler 自己建一份(单测 / 旧调用)。
	Processes *AgentProcesses
	// Work 是 Daemon 级的后台工作账(见 SessionWork)。nil 时这个 handler 自己建一份,同上。
	Work *SessionWork
	// Sessions 是会话生命周期的写入口,同样 Daemon 级。它落的那一行是重连客户端
	// 拿会话清单的唯一来源,也是 daemon 启动时把非终态会话标成中断(R10)的对象。
	Sessions SessionLifecyclePort
	// SessionQuery 是同一批会话行的读出口(Daemon 级)。提交决策解不出会话时,它是
	// 「这条会话是真的结束了,还是只是不在**这个** handler 手里」的判别依据 ——
	// 内存会话表答不了,因为 registry 是全局一份、每条新连接都会用一张空表覆盖它
	// (见 idempotentSubmitResult)。留空即无判别依据,一律按 R8 折成成功。
	SessionQuery SessionQueryPort
	Gateway      GatewayPort
	Lookup       LLMProviderLookupPort
	RuntimeFor   func(engine_profile_entity.BackendType) agentruntime.Runtime
	// CLIPathForRuntime resolves the claimed daemon's in-memory CLI path override
	// for a runtime type on this device. false preserves paired-desktop behavior
	// before any account snapshot exists; true with an empty path means PATH.
	CLIPathForRuntime func(runtimeType string) (cliPath string, authoritative bool)
	// EngineProfileForSyncID resolves the account-level engine profile from the
	// latest engine snapshot by its sync ID. The boolean is true only when the
	// snapshot carries an entry for that sync ID; an absent entry (or an absent
	// sync ID) preserves the config already present on the wire, so a directly
	// requested paired-desktop turn is never cleared by a snapshot that happens
	// not to mention it. When true the whole config replaces the exclusive
	// settings as one unit — this is what lets a browser/cloud dispatch name only
	// the profile without receiving ACPArgs (arbitrary argv, potentially
	// credentials) over a browser API.
	EngineProfileForSyncID func(syncID string) (profile enginesnapshot.Profile, authoritative bool)
	// PinnedEngineProfileForSyncID is the same lookup widened to a profile that
	// was deleted from the account: for sessions already pinned to it, the last
	// copy seen while this daemon was running (memory only) keeps them going.
	// A new session can never reach it, and it never enters Engines()/device
	// facts. nil = only the current snapshot is available.
	PinnedEngineProfileForSyncID func(syncID string) (profile enginesnapshot.Profile, ok bool)
	// MemberForSyncID resolves a member of the latest account snapshot by its
	// sync ID: the engine profile it effectively runs with and its model /
	// reasoning-effort override. nil = no member layer.
	MemberForSyncID func(syncID string) (member enginesnapshot.Member, ok bool)
	// ConversationExists reports whether this device has the conversation under
	// any peer. A stub turn that finds no row under its own peer uses it to tell a
	// new conversation from one it cannot see; only the latter is refused. nil =
	// not checked.
	ConversationExists func(ctx context.Context, conversationID string) (bool, error)
	// AccountData tells whether data from the account snapshot may be used (the
	// sync versions match) and since when. nil = always.
	AccountData AccountDataPort
	// RunLeases holds the provider leases a desktop attached to a run (in memory
	// only) for as long as that session's process lives here — see
	// holdRunLeases. nil = attached leases are ignored.
	RunLeases RunLeasePort
	// Usage 是用量账本的写入口,Daemon 级。nil = 不接,用量不记。
	Usage UsagePort
	// SharesAccount 报 (服务器, 账号) 是不是这台 agentred 此刻登录的那一个。直连配对的连接上
	// 没有账号身份,谁上报用量由它据请求里带的账号判断。nil = 报出来的
	// 都当成另一个账号。
	SharesAccount func(serverURL, accountID string) bool
	// LoggedInAccountID returns the daemon account authorized to target a
	// non-caller origin peer in control requests.
	LoggedInAccountID func() string
	// Queue 是 Daemon 级的排队消息(见 SessionQueue)。nil 时这个 handler 自己建一份,同 Processes。
	Queue *SessionQueue
	// GenerationRegistry 是 Daemon 级的 generation 属主表(见 sessions.Registry)。
	// RuntimeHandlers 是 per-connection 构造的,而一条会话上在飞的 generation 要跨
	// 连接排他:重连必须等旧属主释放,迟到的旧清理也顶不掉重连。
	GenerationRegistry RuntimeGenerationRegistry
	// Ctl 是 Daemon 级的 agrctl 会话表(见 CtlSessions):runtime.run 在交给 backend 之前
	// 把会话与它的归属登记进去,CLI 子进程拿到的会话级 token 才解得出来。nil = 不接 ctl。
	Ctl *CtlSessions
	// PluginMCP 为已登录 agentred 上的每轮会话组装本机插件网关 MCP 服务与不可用提示。
	// nil 或未登录时返回空（桌面端经既有 MCP 隧道提供插件）。
	PluginMCP func(ctx context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice)
	// PluginSkillsPrompt 为已登录 agentred 上的系统提示词引擎生成插件技能清单。
	// nil、未登录或引擎不走系统提示词通道时返回空串。
	PluginSkillsPrompt func(ctx context.Context, sess plugingate.Session) string
	// HasPluginSessionSnapshot 报告本机插件闸门是否已为该会话拍下快照，
	// 命中时跳过来源查库。
	HasPluginSessionSnapshot func(conversationID string) bool
	// SessionSuppressesUISkills 报告已存在的会话是否由消息类插件或应用发起（无界面显示）。
	SessionSuppressesUISkills func(ctx context.Context, conversationID string) bool
	// PluginEvents 在轮次结束、故障与审批/提问等待处发射插件事件。
	PluginEvents PluginEventSink
}

// AccountDataPort is the account connection's sync version state
// (*syncgate.Gate).
type AccountDataPort interface {
	// Epoch changes whenever account data obtained earlier stops being usable:
	// another account connection, or a version pause starting or ending.
	Epoch() uint64
	// Refusal is the rpcerror.CodeSyncVersionMismatch error while paused, else nil.
	Refusal() error
}

// RuntimeGenerationRegistry owns the cross-connection reservation for a Pi
// generation. The concrete in-memory sessions registry implements it without
// adding a wire field or persistent state.
type RuntimeGenerationRegistry interface {
	ClaimConnection(connection connection.Conn, sessionID int64, generation string) bool
	ReleaseConnection(connection connection.Conn, sessionID int64, generation string) bool
}

// RuntimeHandlers groups the runtime.* RPC handlers and owns the
// per-connection session map so control RPCs can resolve sessionID → backend.
//
// Lock invariant: h.mu is the only lock guarding h.sessions and every mutable
// runtimeSession lifecycle field. Code holding h.mu must never wait on owner
// state, a channel, the generation registry, notifier delivery, or an external
// runtime Close/Abort call. Snapshots and state claims happen under h.mu; all
// potentially blocking work happens after it is released.
// RunLeasePort keeps the provider leases a desktop attached to one run (holder
// names its session) usable until the returned release is called
// (*leases.Manager).
type RunLeasePort interface {
	Attach(holder string, leases []leases.Lease) (release func())
}

type RuntimeHandlers struct {
	deps RuntimeDeps

	// runLeases 是各次 Run 附带租约的 release,按会话键:认领它的 fanout 在跑时归那一轮,
	// 收尾后留给这条会话的进程(见 holdRunLeases / endTurnLeases)。sessionProcs 是各会话
	// 此刻活着的会话进程订阅数(见 startAutonomousFanout)。
	runLeasesMu  sync.Mutex
	runLeases    map[int64][]*runLeaseHold
	runLeaseSeqs uint64
	sessionProcs map[int64]int

	mu sync.RWMutex
	// sessions 的键是**按对端隔离过的 backend 会话键**(runtimeSessionID),不是客户端
	// 报的会话 id:同一台 daemon 服务着多个对端,按裸 id 存放会让同号会话互相顶掉。
	sessions map[int64]*runtimeSession
	// settlingPi 暂存已完成资源释放、正在发终态帧(NotifyRunResultDone)的 Pi 属主:
	// 会话表槽位与 GenerationRegistry 预约在发终态帧之前就已交还，避免客户端一收到
	// 终态就发新一轮撞上 stale Pi generation；而并发到达的 Abort 仍通过这里等到终态
	// 帧送出后再返回。
	settlingPi map[int64]*runtimeSession
	closed     bool

	disconnectOnce sync.Once
	disconnectDone chan struct{}
	disconnectErr  error
	shutdownOnce   sync.Once
	shutdownDone   chan struct{}
	shutdownErr    error
	// runtimeFor mirrors deps.RuntimeFor but is swappable at runtime via
	// SwapRuntimeFor (used by tests that need to flip the runtime registry
	// after a session is already live).
	runtimeFor func(engine_profile_entity.BackendType) agentruntime.Runtime
	// sessionTokens 是每个 session 的常驻 gateway token 缓存(与桌面共用
	// agentruntime.SessionTokenCache:签一次 / 改道 / 撤销只有那一份实现)。
	// 该 token 在 spawn 时烤进 daemon spawn 的 claude 子进程 env,子进程跨轮复用时
	// env 不重建 —— 所以 token 必须签成永久(ttl=0)、跨轮稳定、且 **不在轮末撤销**。
	// 旧实现每轮签 time.Hour token 并在 fanout 轮末撤销,而子进程手里还是首轮那个
	// (已撤销)token → 第二轮起 PostToolUse hook 撞 401、工具跑完之后的目录报不上来。
	// daemon 侧没有 session 关闭钩子(故不调用 Revoke),token 随 daemon 进程退出释放
	// (内存级、有界)。
	sessionTokens *agentruntime.SessionTokenCache
	// background 计着本 handler 起的、还没退出的轮次 goroutine(fanout 与自主续轮转发)。
	// 它们有意活过发起它们的请求与连接,所以谁要换掉它们还在用的东西,得先等它归零。
	background sync.WaitGroup
	// procs 是 deps.Processes(没注入时这个 handler 自己一份):任务归属、进程退出收尾、每个
	// 进程的自主续轮转发去重,见 AgentProcesses。
	procs *AgentProcesses
	work  *SessionWork
	queue *SessionQueue
	// piHooks 仅由单测经 export_test.go 注入，用于在 Pi 交棒竞态窗口确定性停放协程。
	piHooks piHandoverHooks
}

type piHandoverHooks struct {
	beforeSucceedHandover        func()
	beforeClaimedAbort           func()
	beforeHandoverAbort          func()
	beforeFinalizationWait       func()
	beforeMalformedStartFinalize func()
}

func (h *RuntimeHandlers) callPiHook(pick func(*piHandoverHooks) func()) {
	h.mu.RLock()
	fn := pick(&h.piHooks)
	h.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

type runtimeSession struct {
	backendType engine_profile_entity.BackendType
	ctx         context.Context
	cancel      context.CancelFunc
	connection  connection.Conn
	// adopted 标记这是 Adopt 放进来的**占位行**:它只为了让重连后的这条连接解得出
	// 会话(见 Adopt),背后并没有一轮在跑。它必须与真正的 generation 属主区分开 ——
	// 否则 Pi 那道「一条会话同时只有一个 generation」的闸门会把占位行当成在跑的一轮,
	// 重连之后再也开不出新一轮。
	adopted bool
	// streaming 标记这个属主背后**有一轮正在往外发事件**(fanout 已经起来了)。
	// 接管(Adopt)据它决定要不要顶替:占位行顶掉一个正在跑的属主,那一轮剩下的事件
	// 会在 fanout 里被判成 stale 逐条丢弃 —— 不报错、不跳号、日志只有 Debug 一行。
	streaming bool

	prepared          piagentrt.PreparedRun
	providerSessionID string
	generationToken   string
	// engineProfile 是这条 Pi generation 第一次进入 Run 时解出的账号引擎配置:
	// register / prepare / start 三次调用必须按同一份跑(快照可能在三次之间到达或删掉
	// 这份配置)。只在这个属主的内存里,不落库、不进日志。
	engineProfile    turnEngineProfile
	engineProfileSet bool
	// origin 是准备这个 Pi generation 的 runtime 与请求,收尾时据它续跑残留插话。
	origin          *turnOrigin
	preparing       bool
	starting        bool
	started         bool
	cancelRequested bool
	disconnected    bool
	terminalClaimed bool
	finalizing      bool
	aborting        bool
	// piHandover 标记这是 Pi 轮末交棒窗口里暂占会话表的 holder（旧代正在关闭、残留插话
	// 补发尚未开跑）：期间到达的 Abort 必须阻止补发并返回成功，WaitActivePiGenerations 也
	// 必须继续等待。
	piHandover bool
	// stop 记「这一轮被 runtime.abort 要求停止」，见 turnStop。非 Pi 属主与已启动的
	// Pi 属主都会登记（后者在 h.mu 内与 started 一并写入，保证并发 Shutdown/Abort 可见）。
	// 随属主走:下一轮是另一个属主,不继承。
	stop              *turnStop
	terminalDone      chan struct{}
	terminalOnce      sync.Once
	finalErr          error
	closePreparedOnce sync.Once
	closePreparedErr  error
}

// turnStop 是一轮(非 Pi)的停止记号:每次 abort 在下发中断之前 begin(),回执回来 end();
// 中断真下发到了这一轮(backend 没报错、也不是 TurnKindNone)就记 delivered,之后不再撤回。
// 没打断任何东西的那一次只撤回它自己 —— 并发 / 先后到达的另一次已下发的中断不受影响。
// backend 的软中断收尾未必带 stop sentinel(Claude CLI 回一条码 0 的诊断),fanout 据它把
// 这一轮认作用户停止而不是故障 —— 与桌面端 chat_svc 的 aborted 标记同一句话。
//
// 它有自己的锁、不归 h.mu:RuntimeHandlers 是 per-connection 的,停止常常落在**另一条**
// 连接上(agrctl 每条命令一条新连接、控制台的中继通道、承载 send 的连接断开后停子会话),
// 那条连接的 handler 手里只有 attach 放进来的占位行,而这一轮的 fanout 跑在发起它的那条
// 连接的 handler 上。abort 因此一律经 liveTurnStops 找记号 —— 同一条连接手里的属主也可能
// 是刚收场、正把会话交给续跑那一轮的上一轮。
type turnStop struct {
	mu        sync.Mutex
	inFlight  int
	delivered bool
	// handover 标记这一轮正处于 Pi 轮末交棒窗口（旧代收尾、补发轮尚未对外接棒）；
	// handoverAborted 仅记交棒窗口内确认落下的停止请求，绝不提前写入 delivered，
	// 避免交棒窗口内中断失败时污染补发轮自己的收尾判定。
	handover         bool
	handoverAborted  bool
	handoverDone     chan struct{}
	handoverDoneOnce sync.Once
	handoverOutcome  agentruntime.AbortOutcome
	handoverErr      error
}

// errPiHandoverAbortNotDelivered 表示交棒窗口内对刚提交补发轮下发的中断未实际打断该轮
// （backend 返回 TurnKindNone），等待中的 Abort 不得据此报告成功。
var errPiHandoverAbortNotDelivered = errors.New("runtime.abort: replay turn was not interrupted")

// begin 只登记本次在途尝试并回报此刻是否处于交棒窗口；绝不提前把 delivered 置真，
// 只有中断真正送达或交棒窗口确认拦截后才算数。
func (s *turnStop) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inFlight++
	return s.handover
}

func (s *turnStop) end(delivered bool) {
	s.mu.Lock()
	s.inFlight--
	if delivered {
		s.delivered = true
	}
	s.mu.Unlock()
}

func (s *turnStop) enterHandover() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.handover = true
	if s.handoverDone == nil {
		s.handoverDone = make(chan struct{})
	}
	s.mu.Unlock()
}

func (s *turnStop) markDelivered() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.delivered = true
	s.mu.Unlock()
}

// requestHandoverStop 在交棒窗口仍开着(handover=true)时原子记下 handoverAborted 并返回 true，
// 交棒方必然看见该标记并阻止或中断补发；不写 delivered（避免中断失败时污染补发轮）；
// 若交棒已结束(handover=false)，不改动状态并返回 false 由调用方重解析当前属主。
func (s *turnStop) requestHandoverStop() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.handover {
		return false
	}
	s.handoverAborted = true
	return true
}

// endAndRequestHandoverStop 在交棒窗口内的跨连接 abort 收到 ErrNoActiveTurn 时，
// 在同一把锁内撤销本次在途计数并原子判定交棒窗口是否仍开着：仍开着则记 handoverAborted
// 返回 true；已关闭则不留记号并返回 false，交由调用方重解析当前属主。
func (s *turnStop) endAndRequestHandoverStop() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inFlight--
	if !s.handover {
		return false
	}
	s.handoverAborted = true
	return true
}

// leaveHandoverIfUnrequested 在旧轮记号尚未收到任何停止请求时关闭其交棒窗口并返回 true，
// 供 succeedHandover 原子切换到新交棒记号；若已有停止请求或仍在途的跨连接 abort，
// 保持 handover 打开并返回 false，使在途 abort 拿到 ErrNoActiveTurn 后可进入交棒等待。
func (s *turnStop) leaveHandoverIfUnrequested() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.delivered || s.handoverAborted || s.inFlight > 0 {
		return false
	}
	s.handover = false
	return true
}

// handoverStopRequested 只看已确认的交棒停止或已送达中断，不把尚未有结果的在途
// 跨连接 abort 当作已停止，避免失败的跨连接 abort 提前掐掉补发。
func (s *turnStop) handoverStopRequested() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivered || s.handoverAborted
}

func (s *turnStop) finishHandover() (aborted, alreadyDelivered bool) {
	if s == nil {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handover = false
	aborted = s.handoverAborted
	alreadyDelivered = s.delivered
	s.handoverAborted = false
	return aborted, alreadyDelivered
}

func (s *turnStop) handoverDoneChan() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	ch := s.handoverDone
	s.mu.Unlock()
	return ch
}

func (s *turnStop) signalHandoverDone(outcome agentruntime.AbortOutcome, err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	done := s.handoverDone
	s.mu.Unlock()
	if done == nil {
		return
	}
	s.handoverDoneOnce.Do(func() {
		s.handoverOutcome = outcome
		s.handoverErr = err
		close(done)
	})
}

func (s *turnStop) requested() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivered || s.handoverAborted || s.inFlight > 0
}

// turnStopTable 是「会话键 → 正在跑的那一轮的停止记号」。它与 backend 的轮次表同一个作用域:
// backend runtime 按 agentruntime.RuntimeFor 进程级共享、按同一个会话键(runtimeSessionID)
// 持有在跑的一轮,任意一条连接的 abort 都打到它那里 —— 这一轮被要求停止的记号因此也得
// 让任意一条连接找得到,而不是锁在某一条连接的内存会话表里。
type turnStopTable struct {
	mu   sync.Mutex
	live map[int64]*turnStop
}

var liveTurnStops = &turnStopTable{live: map[int64]*turnStop{}}

// open 为 sid 上新开的一轮登记一枚记号(顶掉上一轮遗留的)。
func (t *turnStopTable) open(sid int64) *turnStop {
	s := &turnStop{}
	t.mu.Lock()
	t.live[sid] = s
	t.mu.Unlock()
	return s
}

// openIfIdle 为 sid 上的自主续轮登记一枚记号。已经有一轮(runtime.run 开起来的)在跑时
// 交回 nil:那一轮自己管停止,也由它收尾时取残留插话。
func (t *turnStopTable) openIfIdle(sid int64) *turnStop {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.live[sid] != nil {
		return nil
	}
	s := &turnStop{}
	t.live[sid] = s
	return s
}

// succeed 在 sid 上正常收场的那一轮(prev)之后为 agentred 续跑的下一轮登记记号:prev 已经
// 被要求停止时交回 false —— 停止就是「别再往下跑」,不续。判定与登记在同一把锁里,与
// begin 互斥:此后到达的 abort 记到下一轮身上,此前到达的让 prev 带着停止记号、不再续跑,
// 中间没有一次 abort 落在谁都不看的记号上。
func (t *turnStopTable) succeed(sid int64, prev *turnStop) (*turnStop, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if prev.requested() {
		return nil, false
	}
	next := &turnStop{}
	t.live[sid] = next
	return next, true
}

// restore 撤回一次 succeed:没有要续跑的,sid 上还是 prev 那一轮 —— 它可能还要等引擎开下一轮,停止
// 得找得到它。其间记到 next 身上的停止算它的。
func (t *turnStopTable) restore(sid int64, next, prev *turnStop) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.live[sid] != next {
		return
	}
	if next.requested() {
		prev.markDelivered()
	}
	t.live[sid] = prev
}

// succeedHandover 在 Pi 轮末从上一轮(prev)进入残留插话交棒窗口时登记一枚交棒记号：
// prev 已被要求停止时返回 false；否则原子装入 handover=true 的记号，覆盖旧代关闭到
// 补发轮开跑之间的整段空窗。
func (t *turnStopTable) succeedHandover(sid int64, prev *turnStop) (*turnStop, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !prev.leaveHandoverIfUnrequested() {
		return nil, false
	}
	next := &turnStop{handover: true, handoverDone: make(chan struct{})}
	t.live[sid] = next
	return next, true
}

type piStopOutcome int

const (
	// piStopNone 表示会话在 liveTurnStops 中已无活跃记号（旧轮已收尾摘除，无补发）。
	piStopNone piStopOutcome = iota
	// piStopMarkedPrev 命中并标记了旧 Pi 属主自己的记号，后续 succeedHandover 会拒绝交棒。
	piStopMarkedPrev
	// piStopMarkedHandover 原子命中仍在交棒窗口内的记号并标记 delivered。
	piStopMarkedHandover
	// piStopHandoverFinished 当前 live 记号已结束交棒（补发或新轮已接棒），未改动其状态，
	// 调用方必须重新解析会话当前属主按在跑轮次路径中断。
	piStopHandoverFinished
)

// requestPiStop 在表锁下对会话当前活跃记号原子判定并记录 Pi 停止请求。
// 与 succeedHandover 互斥：命中旧轮记号(prev)则直接记 delivered 使随后的交棒被拒；
// 命中已切入交棒的新记号则走 requestHandoverStop 原子判定；若交棒已结束则不写记号并
// 返回 piStopHandoverFinished，避免误标正在跑的补发轮。
func (t *turnStopTable) requestPiStop(sid int64, prev *turnStop) (*turnStop, piStopOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur := t.live[sid]
	if cur == nil {
		return nil, piStopNone
	}
	if prev != nil && cur == prev {
		cur.markDelivered()
		return cur, piStopMarkedPrev
	}
	if cur.requestHandoverStop() {
		return cur, piStopMarkedHandover
	}
	return nil, piStopHandoverFinished
}

// close 撤下 sid 上这一轮的记号;已经被下一轮顶掉的不动。
func (t *turnStopTable) close(sid int64, s *turnStop) {
	if s == nil {
		return
	}
	t.mu.Lock()
	if t.live[sid] == s {
		delete(t.live, sid)
	}
	t.mu.Unlock()
}

// begin 把一次 abort 记到 sid 上正在跑的那一轮身上(在下发中断之前),交回它的记号以及
// 该记号此刻是否正处于 Pi 交棒窗口;没有在跑的一轮时交回一枚谁都不看的记号 —— 交给 backend 去判。
func (t *turnStopTable) begin(sid int64) (*turnStop, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.live[sid]
	if s == nil {
		s = &turnStop{}
	}
	return s, s.begin()
}

// turnOriginTable 记着每条会话最近一次开轮用的 runtime 与请求。两处用它:
//   - 自主续轮不是谁要来的,手里没有请求;它收尾时要把残留插话续成下一轮,就照最近
//     那一轮的来。
//   - 一轮收场后撤回插话(CancelSteer):会话已经不在表里,队列还在它的 runtime 手里。
//
// 作用域同 turnStopTable:用它的与最近开轮的不一定是同一条连接。
type turnOriginTable struct {
	mu     sync.Mutex
	latest map[int64]*turnOrigin
}

var latestTurnOrigins = &turnOriginTable{latest: map[int64]*turnOrigin{}}

// record 登记这一轮。只属于那条消息的内容(提示、附件、历史)续跑时用不上,不留。供应商的
// key 也不留:它可能是租来的,而这份记录比那一轮活得久。续跑经网关调用供应商,网关每次
// 都自己取 key。
func (t *turnOriginTable) record(sid int64, origin *turnOrigin) {
	req := origin.req
	req.UserText, req.UserBlocks, req.History = "", nil, nil
	if req.Provider != nil {
		provider := *req.Provider
		provider.APIKey = ""
		req.Provider = &provider
	}
	if req.Effective != nil {
		effective := *req.Effective
		effective.APIKey = ""
		req.Effective = &effective
	}
	t.mu.Lock()
	t.latest[sid] = &turnOrigin{rt: origin.rt, req: req, replay: true, engineProfile: origin.engineProfile, usage: origin.usage}
	t.mu.Unlock()
}

func (t *turnOriginTable) get(sid int64) *turnOrigin {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.latest[sid]
}

// forget 丢掉一条会话的记录:会话已经删除,不会再有一轮照它续跑。
func (t *turnOriginTable) forget(sid int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.latest, sid)
}

// newTurnOwner 是真开起来的一轮(非 Pi 或 Pi 补发/交棒占位)的属主:streaming 在登记那一刻就置上(见 Run),
// stop 是已经登记进 liveTurnStops 的这一轮的停止记号。
func newTurnOwner(bt engine_profile_entity.BackendType, stop *turnStop) *runtimeSession {
	return &runtimeSession{
		backendType:  bt,
		streaming:    true,
		stop:         stop,
		terminalDone: make(chan struct{}),
	}
}

const (
	runtimeConnectionCleanupTimeout = 2 * time.Second
	runtimePiTerminalWaitTimeout    = 2 * time.Second
)

// GatewayPort 必须满足共享令牌缓存的路由端口 —— 编译期钉死,避免端口方法漂移后
// 才在运行期发现会话 token 签不出来。
var _ agentruntime.SessionTokenRouter = (GatewayPort)(nil)

// NewRuntimeHandlers wires the dependencies and prepares the session map.
func NewRuntimeHandlers(deps RuntimeDeps) *RuntimeHandlers {
	if deps.RuntimeFor == nil {
		deps.RuntimeFor = agentruntime.RuntimeFor
	}
	if deps.Processes == nil {
		deps.Processes = &AgentProcesses{}
	}
	if deps.Work == nil {
		deps.Work = &SessionWork{NotifyFor: deps.NotifyFor}
	}
	if deps.Queue == nil {
		deps.Queue = NewSessionQueue(deps.NotifyFor)
	}
	h := &RuntimeHandlers{
		deps:           deps,
		sessions:       map[int64]*runtimeSession{},
		settlingPi:     map[int64]*runtimeSession{},
		runtimeFor:     deps.RuntimeFor,
		disconnectDone: make(chan struct{}),
		shutdownDone:   make(chan struct{}),
		procs:          deps.Processes,
		work:           deps.Work,
		queue:          deps.Queue,
	}
	h.sessionTokens = agentruntime.NewSessionTokenCache(
		"handlers.ensureSessionToken",
		func() agentruntime.SessionTokenRouter {
			if h.deps.Gateway == nil {
				return nil
			}
			return h.deps.Gateway
		},
	)
	return h
}

// Adopt 让这条连接的 handler 认下一条**别处发起的**会话:它此后能像自己起的那样解出
// 会话的 backend,控制 RPC(steer / abort / submitAnswer / submitToolPermission …)因此
// 继续可用。
//
// 它存在是因为 RuntimeHandlers 是 per-connection 构造的:客户端重连后拿到的是一个内存
// 会话表为空的新 handler,断连期间产生的待决策**答不回去** —— submitToolPermission 解不出
// 会话,再被 R8 的幂等折成「成功」,于是 waiter 没人回答、客户端以为答过了,叠加 R9 的
// 不设过期就是永久挂死。只由显式接管(runtime.session.attach)调用,且只在 daemon 已经
// 确认该会话属于调用方之后 —— 认下一条不属于自己的会话等于跨对端夺取控制权。
//
// 认下的是**这个对端**的那条会话:内存会话表与 backend 一样按隔离后的会话键存放,
// 否则同号会话会在这张表里互相顶掉(见 runtimeSessionID)。
func (h *RuntimeHandlers) Adopt(ctx context.Context, conversationID string, backendType engine_profile_entity.BackendType) {
	h.AdoptForPeer(peerFingerprint(ctx), conversationID, backendType)
}

// AdoptForPeer remembers a session under its persisted origin after an
// authorized account-level attach.
//
// 已经有一轮在往外发事件时**不顶替**它。占位行背后没有任何一轮,顶掉的代价是那一轮
// 剩下的事件在 fanout 里逐条被判成 stale 丢光(既不报错也不跳号),而接管想要的东西
// 一样不缺 —— 控制 RPC 靠 resolveSession 解 backend,那一格里放着的真属主同样解得出。
//
// 这不是假想的次序:浏览器从草稿页落到详情页走的就是「同一条中继通道上先 runtime.run
// 再 session.attach」。RuntimeHandlers 是 per-conn 构造的,真正的断连重连拿到的是一张
// 空表,那一路本来就顶不掉谁 —— 会顶掉的只有「自己顶自己」这一种。
func (h *RuntimeHandlers) AdoptForPeer(_ devicefp.Initiator, conversationID string, backendType engine_profile_entity.BackendType) {
	if conversationID == "" || backendType == "" {
		return
	}
	sid := runtimeSessionID(conversationID)
	h.mu.Lock()
	defer h.mu.Unlock()
	if existing := h.sessions[sid]; existing != nil && existing.streaming {
		return
	}
	h.sessions[sid] = &runtimeSession{backendType: backendType, adopted: true}
}

// markStreaming 记下这个属主背后的那一轮已经开始往外发事件了。
func (h *RuntimeHandlers) markStreaming(owner *runtimeSession) {
	h.mu.Lock()
	owner.streaming = true
	h.mu.Unlock()
}

// SwapRuntimeFor replaces the runtime lookup at runtime — test seam only.
// Production code should construct a new RuntimeHandlers instead of mutating.
func (h *RuntimeHandlers) SwapRuntimeFor(fn func(engine_profile_entity.BackendType) agentruntime.Runtime) {
	h.mu.Lock()
	h.runtimeFor = fn
	h.mu.Unlock()
}

// Close 清理这条连接名下尚未启动(register/prepare/start 未完成)的 Pi generation；
// 已经进入流式运行的 Pi 轮次与 Claude Code / Codex 一样活过发起它的连接，由 fanout
// 自行跑到收尾落库。daemon 已进入关机(agentruntime.AdmitTurn() != nil)时转走 Shutdown，
// 一并中止并回收所有仍在运行的 Pi generation。两类清理各自有界且幂等，调用方可通过 ctx
// 施加更紧的时限。
func (h *RuntimeHandlers) Close(ctx context.Context) error {
	if agentruntime.AdmitTurn() != nil {
		return h.Shutdown(ctx)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.disconnectOnce.Do(func() {
		go func() {
			h.disconnectErr = h.cleanupConnectionPiGenerations(false)
			close(h.disconnectDone)
		}()
	})
	select {
	case <-h.disconnectDone:
		return h.disconnectErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Shutdown 在 daemon 关机时中止并回收这条连接名下所有（含已启动在跑与正在发终态帧的）
// Pi generation。幂等且有界，可在 Close(普通断连) 之后再次调用。
func (h *RuntimeHandlers) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	h.shutdownOnce.Do(func() {
		go func() {
			h.shutdownErr = h.cleanupConnectionPiGenerations(true)
			close(h.shutdownDone)
		}()
	})
	select {
	case <-h.shutdownDone:
		return h.shutdownErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitActivePiGenerations 等待这条 handler 名下所有已启动、活过断连的 Pi generation
// （含残留插话交棒窗口与补发轮）完成收尾（自然结束或被关机关闭）。用于在连接断开后把
// handler 暂时留在 daemon.runtimeHandlers 里直到轮次结束，既不泄漏条目，又保证期间发生
// 关机时 closeRuntimeConnections 仍能回收这些运行中的 Pi 资源。
func (h *RuntimeHandlers) WaitActivePiGenerations() {
	for {
		h.mu.RLock()
		var done chan struct{}
		for _, owner := range h.sessions {
			if owner.backendType == engine_profile_entity.TypePiAgent && !owner.adopted && (owner.ctx == nil || owner.started) {
				done = owner.terminalDone
				break
			}
		}
		if done == nil {
			for _, owner := range h.settlingPi {
				done = owner.terminalDone
				break
			}
		}
		h.mu.RUnlock()
		if done == nil {
			return
		}
		<-done
	}
}

type runtimeSessionCleanup struct {
	sessionID    int64
	owner        *runtimeSession
	finalize     bool
	handoverStop *turnStop
	abortReplay  bool
}

func (h *RuntimeHandlers) cleanupConnectionPiGenerations(includeStarted bool) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), runtimeConnectionCleanupTimeout)
	defer cancel()

	h.mu.Lock()
	h.closed = true
	owned := make([]runtimeSessionCleanup, 0, len(h.sessions))
	for sessionID, owner := range h.sessions {
		if owner.backendType != engine_profile_entity.TypePiAgent || owner.adopted {
			continue
		}
		if owner.ctx == nil {
			// Pi 残留插话交棒占位与补发轮同样活过普通断连，只在 daemon 关机时收尾。
			if !includeStarted {
				continue
			}
			item := runtimeSessionCleanup{
				sessionID: sessionID,
				owner:     owner,
			}
			if owner.piHandover {
				item.handoverStop = owner.stop
			} else {
				item.abortReplay = true
			}
			owned = append(owned, item)
			continue
		}
		// 已经启动并进入流式运行的 Pi 轮次不得随发起连接一起被杀（例如中继连接池空闲回收），
		// 只有尚未 Start 的三段握手半成品在普通断连时清理；daemon 关机时全部回收。
		if !includeStarted && owner.started {
			continue
		}
		owner.disconnected = true
		owner.cancelRequested = true
		owned = append(owned, runtimeSessionCleanup{
			sessionID: sessionID,
			owner:     owner,
			finalize:  !owner.preparing && !owner.starting && !owner.terminalClaimed && !owner.finalizing,
		})
	}
	if includeStarted {
		for sessionID, owner := range h.settlingPi {
			owned = append(owned, runtimeSessionCleanup{
				sessionID: sessionID,
				owner:     owner,
				finalize:  false,
			})
		}
	}
	h.mu.Unlock()

	for _, item := range owned {
		if item.handoverStop != nil && !item.handoverStop.requestHandoverStop() {
			item.abortReplay = true
		}
		if item.abortReplay {
			if aborter, ok := h.lookupRuntimeByType(item.owner.backendType).(agentruntime.Aborter); ok {
				go func(sid int64) {
					_, _ = aborter.Abort(cleanupCtx, sid, 0)
				}(item.sessionID)
			}
		}
		if item.owner.cancel != nil {
			item.owner.cancel()
		}
		if item.finalize {
			go func(current runtimeSessionCleanup) {
				_ = h.finalizePiGeneration(cleanupCtx, current.sessionID, current.owner)
			}(item)
		}
	}

	var cleanupErr error
	for _, item := range owned {
		select {
		case <-item.owner.terminalDone:
			cleanupErr = errors.Join(cleanupErr, h.piFinalError(item.owner))
		case <-cleanupCtx.Done():
			return errors.Join(cleanupErr, cleanupCtx.Err())
		}
	}
	return cleanupErr
}

// ── Run-scoped leases ───────────────────────────────────────────────────────

// attachRunLeases hands the leases a desktop attached to this run to the lease
// cache and returns their release (nil when nothing was attached). Each lease
// names the connection that attached it (AttachedBy, the paired desktop's
// fingerprint), so removing that pairing drops them wherever they are held.
func (h *RuntimeHandlers) attachRunLeases(rid int64, attached []leases.Lease) func() {
	if h.deps.RunLeases == nil || len(attached) == 0 {
		return nil
	}
	return h.deps.RunLeases.Attach(strconv.FormatInt(rid, 10), attached)
}

// runLeasesFromProto converts the leases attached to a run request.
func runLeasesFromProto(attachedBy devicefp.Initiator, attached []*agentrewire.ProviderLease) []leases.Lease {
	converted := make([]leases.Lease, 0, len(attached))
	for _, lease := range attached {
		converted = append(converted, leases.Lease{
			ProviderKey: lease.GetProviderKey(), APIKey: lease.GetApiKey(), BaseURL: lease.GetBaseUrl(),
			ExpiresAt: time.UnixMilli(lease.GetExpiresAt()), Provider: attachedProviderMeta(lease),
			AttachedBy: string(attachedBy),
		})
	}
	return converted
}

// attachedProviderMeta is the provider metadata a desktop attached with a lease
// (nil when it attached none), for an agentred that has no account snapshot.
func attachedProviderMeta(lease *agentrewire.ProviderLease) *state.LLMProviderMeta {
	if strings.TrimSpace(lease.GetType()) == "" {
		return nil
	}
	models := make([]state.LLMModelMeta, 0, len(lease.GetModels()))
	for _, model := range lease.GetModels() {
		models = append(models, state.LLMModelMeta{
			ModelKey: model.GetModelKey(), ModelID: model.GetModelId(), Name: model.GetName(), Enabled: model.GetEnabled(),
			ContextWindow: model.ContextWindow, MaxOutput: model.MaxOutput, TextOnly: model.GetTextOnly(),
		})
	}
	return &state.LLMProviderMeta{
		Name: lease.GetName(), Type: lease.GetType(), BaseURL: lease.GetBaseUrl(),
		DefaultModelKey: lease.GetDefaultModelKey(), Models: models,
	}
}

// runLeaseHold is one Run's lease release: claimed once a fanout owns it, parked
// once that turn ended while the session's process lives on.
type runLeaseHold struct {
	token   uint64
	release func()
	claimed bool
	parked  bool
}

// holdRunLeases keeps a run's lease release and returns the token that names it.
// The leases live with the session's process on this device, not with the turn
// (规格「agentred：按需租用」): background tasks, subagents and autonomous turns
// keep calling the provider through the gateway after the turn's result. So the
// release runs when the claiming turn ends only if no session process outlives
// it, otherwise when that process ends (endTurnLeases / sessionProcessEnded).
// The lease's own expires_at (24h at most) and a lease-revoked signal end it
// earlier in the lease cache; a newer attach for the same provider under this
// session replaces it there.
//
// Releases still held for the session that no fanout claimed (an earlier call of
// a Pi generation) are superseded — the newer attach under the same holder
// replaced their leases — and dropped now. A claimed or parked release stays.
func (h *RuntimeHandlers) holdRunLeases(rid int64, release func()) uint64 {
	h.runLeasesMu.Lock()
	if h.runLeases == nil {
		h.runLeases = map[int64][]*runLeaseHold{}
	}
	h.runLeaseSeqs++
	token := h.runLeaseSeqs
	var superseded []func()
	kept := []*runLeaseHold{{token: token, release: release}}
	for _, hold := range h.runLeases[rid] {
		if hold.claimed {
			kept = append(kept, hold)
		} else {
			superseded = append(superseded, hold.release)
		}
	}
	h.runLeases[rid] = kept
	h.runLeasesMu.Unlock()
	for _, drop := range superseded {
		drop()
	}
	return token
}

// claimRunLeases hands the session's newest unclaimed lease release to the
// fanout about to start, returning its token (0 = this run attached none).
func (h *RuntimeHandlers) claimRunLeases(rid int64) uint64 {
	h.runLeasesMu.Lock()
	defer h.runLeasesMu.Unlock()
	for _, hold := range h.runLeases[rid] {
		if !hold.claimed {
			hold.claimed = true
			return hold.token
		}
	}
	return 0
}

// releaseRunLeases drops exactly the release token names (a run that failed to
// start): it never takes the leases another turn of the same session attached.
func (h *RuntimeHandlers) releaseRunLeases(rid int64, token uint64) {
	if token == 0 {
		return
	}
	h.runLeasesMu.Lock()
	release := h.takeRunLeaseLocked(rid, token)
	h.runLeasesMu.Unlock()
	if release != nil {
		release()
	}
}

// endTurnLeases is the claiming turn's end: with a session process still alive
// the release is parked for that process; with none it runs now.
func (h *RuntimeHandlers) endTurnLeases(rid int64, token uint64) {
	if token == 0 {
		return
	}
	h.runLeasesMu.Lock()
	var release func()
	if h.sessionProcs[rid] > 0 {
		for _, hold := range h.runLeases[rid] {
			if hold.token == token {
				hold.parked = true
			}
		}
	} else {
		release = h.takeRunLeaseLocked(rid, token)
	}
	h.runLeasesMu.Unlock()
	if release != nil {
		release()
	}
}

// resumeParkedLeases hands the releases parked for the session's process to a
// replay turn about to run and returns their tokens: that turn keeps them even
// if the process ends, and passes each to endTurnLeases at its own end.
func (h *RuntimeHandlers) resumeParkedLeases(rid int64) []uint64 {
	h.runLeasesMu.Lock()
	defer h.runLeasesMu.Unlock()
	var tokens []uint64
	for _, hold := range h.runLeases[rid] {
		if hold.parked {
			hold.parked = false
			tokens = append(tokens, hold.token)
		}
	}
	return tokens
}

// takeRunLeaseLocked removes the hold token names and returns its release (nil
// when it is not held). Caller holds runLeasesMu.
func (h *RuntimeHandlers) takeRunLeaseLocked(rid int64, token uint64) func() {
	var release func()
	holds := h.runLeases[rid]
	for i, hold := range holds {
		if hold.token == token {
			release = hold.release
			holds = append(holds[:i:i], holds[i+1:]...)
			break
		}
	}
	if len(holds) == 0 {
		delete(h.runLeases, rid)
	} else {
		h.runLeases[rid] = holds
	}
	return release
}

// sessionProcessStarted records a live session process (its autonomous-turn
// subscription) for rid.
func (h *RuntimeHandlers) sessionProcessStarted(rid int64) {
	h.runLeasesMu.Lock()
	defer h.runLeasesMu.Unlock()
	if h.sessionProcs == nil {
		h.sessionProcs = map[int64]int{}
	}
	h.sessionProcs[rid]++
}

// sessionProcessEnded is the session process exiting (evicted, closed, killed):
// the leases its ended turns left parked go with it. A turn still running keeps
// its own; it decides at its end.
func (h *RuntimeHandlers) sessionProcessEnded(rid int64) {
	h.runLeasesMu.Lock()
	var drops []func()
	if h.sessionProcs[rid] > 1 {
		h.sessionProcs[rid]--
	} else {
		delete(h.sessionProcs, rid)
		var kept []*runLeaseHold
		for _, hold := range h.runLeases[rid] {
			if hold.parked {
				drops = append(drops, hold.release)
			} else {
				kept = append(kept, hold)
			}
		}
		if len(kept) == 0 {
			delete(h.runLeases, rid)
		} else {
			h.runLeases[rid] = kept
		}
	}
	h.runLeasesMu.Unlock()
	for _, drop := range drops {
		drop()
	}
}

// ── Capabilities ────────────────────────────────────────────────────────────

func (h *RuntimeHandlers) Capabilities(_ context.Context, req *agentrewire.RuntimeCapabilitiesRequest) (*agentrewire.RuntimeCapabilitiesResponse, error) {
	rt := h.lookupRuntimeByType(engine_profile_entity.BackendType(req.GetBackendType()))
	if rt == nil {
		return nil, fmt.Errorf("no runtime registered for backend type %q", req.GetBackendType())
	}
	// 点名会话时送达方式按那条会话问(claudecode 看它的 CLI 版本);runtime 不认识的会话由它自己
	// 按通常的情况答。
	var rid int64
	if conversationID := req.GetConversationId(); conversationID != "" {
		if err := ErrInvalidConversationID(conversationID); err != nil {
			return nil, err
		}
		rid = runtimeSessionID(conversationID)
	}
	return protowire.CapabilitiesToProto(rt.Capabilities(), agentruntime.DeliveryProfileOf(rt, rid)), nil
}

// ── Run ─────────────────────────────────────────────────────────────────────

func (h *RuntimeHandlers) Run(ctx context.Context, request *agentrewire.RuntimeRunRequest) (_ *agentrewire.RuntimeRunResponse, err error) {
	// 身份键收缩到 conversation_id 之后,daemon_sessions 的主键就是它:线上给来的
	// 空串是一个人人都写得进的合法主键,每个这么发的对端都会落在同一行上,转录
	// 也共用同一串帧编号。与另外八个按对话寻址的处理器一样,在边界上拒掉。
	if err := ErrInvalidConversationID(request.GetConversationId()); err != nil {
		return nil, err
	}
	// agentred 开始停止后不再开新一轮:这里拒掉,会话行与转录都还没碰。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	// 按请求带的引擎配置建这一轮（加单列的 CLI 路径）。不带引擎配置的请求说不出要跑哪种运行时，
	// 在边界上拒掉 —— 这是唯一一条路，没有别的字段可退。
	backend := protowire.RunBackendFromProto(request)
	if backend == nil {
		return nil, &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: "runtime.run needs an engine profile"}
	}
	be := *backend
	bt := engine_profile_entity.BackendType(be.Type)
	if bt == engine_profile_entity.TypeBuiltin {
		return nil, errors.New("builtin backend not supported in agentred")
	}
	if bt == engine_profile_entity.TypeOpenClaw {
		return nil, errors.New("openclaw backend not supported in agentred: remote secret enrollment is unavailable")
	}
	// agentred 只存 Hermes 的登录、测连接(见 runtime_imports_test),不跑 hermes runtime;
	// 派发同样不会把 hermes 放到 agentred 上(dispatch.ReasonRuntimeDesktopOnly)。
	if bt == engine_profile_entity.TypeHermes {
		return nil, errors.New("hermes backend not supported in agentred")
	}
	// 账号级引擎配置在 ResolveSessionPeer 之后再解析(见 resolveTurnEngineProfile):
	// 会话钉住的同步 ID 必须按对端的权限读那一行,而且要赶在任何副作用之前决定拒绝。
	if h.deps.CLIPathForRuntime != nil {
		if cliPath, authoritative := h.deps.CLIPathForRuntime(be.Type); authoritative {
			// Account snapshots own this device's per-runtime CLI path override. An
			// absent override authoritatively means PATH, so it also clears a
			// desktop machine's absolute path from the wire payload.
			be.CLIPath = cliPath
		}
	}

	rt := h.lookupRuntimeByType(bt)
	if rt == nil {
		return nil, fmt.Errorf("backend %q not registered", be.Type)
	}
	// 通知出口必须在这里建:对端指纹只有请求 ctx 上有,而 fanout / forwardAutonomousTurn
	// 跑在脱离 ctx 的 goroutine 里(见 sessionEmitter 注释)。它同时定下这一轮的 backend
	// 会话键 em.rid —— 交给 backend 的一律是这个按对端隔离的键,不是客户端报的裸 id。
	//
	// R9:一轮可以由**别的同账号对端**在这条会话上开起来(浏览器给桌面端发起的会话发
	// 新消息)。会话归属因此由点名的 origin 决定,而不是调用方自己的指纹 —— 与控制族
	// 走同一条 ResolveSessionPeer 约定:省略 = 调用方自己的对端,点名别人是账号级能力
	// (配对身份点名一律 ErrUnauthorized)。
	runPeer, err := ResolveSessionPeer(ctx, devicefp.Initiator(request.GetPeerFingerprint()), h.deps.LoggedInAccountID)
	if err != nil {
		return nil, err
	}
	em := h.newEmitterFor(ctx, request.GetConversationId(), runPeer)
	// 运行中的会话不再开新的一轮(spec 2026-11-25 Design 10 / Problem 7):claudecode 复用
	// 活着的 CLI 进程,新消息会被写进还没结束的那一轮。任何对端来都一样;要往当前这一轮
	// 里加话走 runtime.steer,没送进去的插话由这一轮收尾时 agentred 自己补发(见
	// takeLeftoverSteers / openSteerReplay)。Pi 的同一个 generation 分三次走进来,后两次不是新的一轮。
	//
	// 例外:那一轮已经跑完、只是在等引擎为排队的插话开下一轮(见 queued_turn.go),就让它先放开会话。
	if !h.continuesPiGeneration(em.rid, &be, rt) && h.lifecycleRunning(ctx, runPeer, em.conversationID) &&
		(!h.queue.table.Yield(ctx, em.rid) || h.lifecycleRunning(ctx, runPeer, em.conversationID)) {
		logger.Ctx(ctx).Info("handlers.RuntimeHandlers.Run: rejected, conversation is running a turn",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(runPeer)),
			zap.String("callerFingerprint", string(peerFingerprint(ctx))))
		return nil, wire.ErrSessionRunning
	}
	// 这一轮按哪份账号引擎配置跑。空壳派发(控制台 / agrctl / 续聊 / compact 只带
	// {type},或 {type, sync_id})按会话钉住的那份跑,解不出来就拒绝 —— 绝不按运行时
	// 自己的默认设置跑。桌面端交来的整份配置照旧。拒绝必须在任何副作用之前:Ctl
	// 会话表、附带租约、会话行、CLI 子进程、gateway token 都还没碰。
	//
	// Pi 的同一个 generation 分三次走进来(register / prepare / start):第一次解出的
	// 那份随属主缓存,三次按同一份跑 —— 快照可能在三次之间到达或删掉这份配置。
	var piOwner *runtimeSession
	if be.IsPiAgent() {
		if _, ok := rt.(piagentrt.RunPreparer); ok {
			piOwner = h.lookupSession(em.rid)
		}
	}
	cachedProfile, hasCachedProfile := turnEngineProfile{}, false
	if piOwner != nil && !piOwner.adopted {
		cachedProfile, hasCachedProfile = h.cachedPiEngineProfile(piOwner)
	}
	engineProfile, err := h.resolveTurnEngineProfile(ctx, runPeer, em.conversationID, &be,
		request.GetEngineProfileSyncId(), request.GetAgentSyncId(), cachedProfile, hasCachedProfile)
	if err != nil {
		return nil, err
	}
	applyTurnEngineProfile(&be, engineProfile)
	attached := runLeasesFromProto(peerFingerprint(ctx), request.GetProviderLeases())
	if err := h.refuseUnsuppliedAccountProvider(ctx, em.conversationID,
		effectiveProviderKey(request.GetLlmProviderKey(), &be), attached); err != nil {
		return nil, err
	}
	// 本轮有效思考力度作为**独立 run 参数**过线(规格决策 4):浏览器发的是空壳
	// 引擎配置,塞进负载里那条路上恒为空。非空即胜过负载上那一格,合成结果落在**本轮
	// backend 副本**上(决策 3),下游 launchIdentity 与各 runtime 的 session 构造
	// 一字不改就同时拿到它。
	//
	// 缺省**不**视为「用户选了默认」(硬不变量 6)。留空的是没有会话级覆盖的那些轮次
	// (绝大多数),以及尚未接线该字段的浏览器派发;把它们的缺省读成空档,等于让这些
	// 轮次集体丢掉后端配置。
	if effort := strings.TrimSpace(request.GetReasoningEffort()); effort != "" {
		be.ReasoningEffort = effort
	}
	// 桌面端交来的 agrctl 会话 token 登记进 Daemon 级的会话表(跨轮、跨连接保留;不带
	// token 的一轮不抹掉已有归属,见 CtlSessions.bind)。
	h.deps.Ctl.bind(em.rid, em.peer, em.conversationID, DesktopCtlSession{
		DesktopSessionID: request.GetDesktopSessionId(), Token: request.GetDesktopCtlToken(),
	}, request.GetDesktopCtlToken() != "")

	// 直连派发时桌面端随这一轮附带的租约:只放内存,在解析供应商之前交给租约缓存,这一轮
	// 开起来就跟着这条会话在本机的进程走(见 holdRunLeases),没开起来就当场丢掉。放在
	// 「会话正在跑」的拒绝之后:被拒的那次不能顶掉在跑那一轮的租约。先登记再起 fanout,
	// 收尾才一定拿得到它。
	if releaseLeases := h.attachRunLeases(em.rid, attached); releaseLeases != nil {
		token := h.holdRunLeases(em.rid, releaseLeases)
		defer func() {
			if err != nil {
				h.releaseRunLeases(em.rid, token)
			}
		}()
	}

	var piPreparer piagentrt.RunPreparer
	if be.IsPiAgent() {
		if preparer, ok := rt.(piagentrt.RunPreparer); ok {
			piPreparer = preparer
			// 占位行不是一轮:重连接管只是把这条会话认到这条连接名下,新一轮照常从
			// 注册 generation 开始(注册时把占位行顶掉)。
			if piOwner == nil || piOwner.adopted {
				return h.registerPiGeneration(ctx, em, request, &be, engineProfile)
			}
			ownsGeneration := piOwner.generationToken == strings.TrimSpace(request.GetPermissionMode())
			ownsConnection := piOwner.connection == nil || piOwner.connection == connection.FromContext(ctx)
			if !ownsGeneration || !ownsConnection {
				return nil, errors.New("runtime.run: stale Pi generation request")
			}
		}
	}

	// Provider / Gateway 由 daemon 自家解 —— wire 已不再携带客户端版本:
	//   - APIKey 由 daemon 本机 state 读取,不让 desktop 每个 turn 越线漂移;
	//   - GatewayURL 是 daemon 本机 127.0.0.1:<port>,对 daemon spawn 的 CLI 子
	//     进程可达;desktop 本机 URL 在 daemon 上拨不到。
	//
	// 会话级目标(决策 9/11):wire 带 effectiveProviderKey + LLMModelKey(会话
	// provider_key/model_key 优先),daemon 按它们从自家目录自解。provider-default
	// 的 Provider 缺失保留 #39 回退 agent 绑定;fixed-model 缺失/停用/Provider 缺失
	// 一律严格阻止,绝不静默降级为默认模型(决策 7)。
	provider, effective, providerFallbackKey, err := h.resolveTarget(ctx, request.GetLlmProviderKey(), request.GetLlmModelKey(), &be)
	if err != nil {
		return nil, err
	}
	// 发起方解析出的上下文长度优先:两台机器的模型资料可以不是同一份,用户看到的是发起方那个数字。
	// 已回退到 agent 绑定时那个数字说的是另一家的模型,不套用。
	if sent := int(request.GetContextWindow()); sent > 0 && effective != nil && providerFallbackKey == "" {
		effective.ContextWindow = sent
	}

	if piPreparer != nil {
		h.mu.RLock()
		prepared := h.sessions[em.rid] == piOwner && piOwner.prepared != nil
		h.mu.RUnlock()
		if prepared {
			return h.startPreparedPi(em, request, &be, piOwner, bt, providerFallbackKey, engineProfile)
		}
	}

	var gatewayURL, gatewayToken string
	if provider != nil {
		var terr error
		// 会话级常驻 token:首轮签、后续轮复用同一个,**不在轮末撤销**(见
		// sessionTokens 注释)。decode/Run 失败也不撤销 —— token 留着给下一轮重试复用,
		// 没用上的也只是随 daemon 退出释放(有界)。
		// 按解析出来的 provider 路由,而不是 be.LLMProviderKey:桌面端中途换了供应商时,
		// 下一轮 wire 带的是新的 effective key,这条常驻 token 的上游要跟着变(决策 3/12)。
		gatewayURL, gatewayToken, terr = h.ensureSessionToken(ctx, em.rid, &be, provider.ProviderKey, effective.ModelKey)
		if terr != nil {
			return nil, terr
		}
	}

	history, err := decodeHistory(protowire.HistoryMessagesFromProto(request.GetHistory()))
	if err != nil {
		if piPreparer != nil {
			err = errors.Join(fmt.Errorf("decode history: %w", err), h.finalizeRegisteredPiPreStart(em.rid, piOwner))
			return nil, err
		}
		return nil, fmt.Errorf("decode history: %w", err)
	}
	userBlocks, err := decodeUserBlocks(protowire.StoredBlocksFromProto(request.GetUserBlocks()))
	if err != nil {
		if piPreparer != nil {
			err = errors.Join(fmt.Errorf("decode user blocks: %w", err), h.finalizeRegisteredPiPreStart(em.rid, piOwner))
			return nil, err
		}
		return nil, fmt.Errorf("decode user blocks: %w", err)
	}

	mcpServers := rewriteMCPServersForDaemon(
		protowire.MCPServersFromProto(request.GetMcpServers()),
		func() string { return daemonGatewayBase(h.deps.Gateway) },
		string(em.peer),
		em.conversationID,
	)
	caps := rt.Capabilities()
	skillsRoute := caps.PluginSkillsRoute()
	suppressUISkills := false
	if (h.deps.PluginMCP != nil || h.deps.PluginSkillsPrompt != nil) &&
		skillsRoute != capability.PluginSkillsRouteNone &&
		(h.deps.HasPluginSessionSnapshot == nil || !h.deps.HasPluginSessionSnapshot(em.conversationID)) {
		suppressUISkills = h.sessionSuppressesUISkills(ctx, em, request)
	}
	pgSess := plugingate.Session{
		AgentSyncID:        request.GetAgentSyncId(),
		AgentID:            request.GetAgentId(),
		SessionID:          em.rid,
		ConversationID:     em.conversationID,
		BackendSupportsMCP: caps.Has(capability.CapMCPTools),
		SkillsRoute:        skillsRoute,
		SuppressUISkills:   suppressUISkills,
	}
	var pluginNotices []plugingate.Notice
	if h.deps.PluginMCP != nil {
		localPlugins, notices := h.deps.PluginMCP(ctx, pgSess)
		mcpServers = mergeDaemonPluginMCPServers(mcpServers, localPlugins)
		pluginNotices = notices
	}
	systemPrompt := request.GetSystemPrompt()
	if h.deps.PluginSkillsPrompt != nil && skillsRoute == capability.PluginSkillsRouteSystemPrompt {
		systemPrompt = agentruntime.AppendPromptSection(systemPrompt, h.deps.PluginSkillsPrompt(ctx, pgSess))
	}

	req := agentruntime.RunRequest{
		Backend:           &be,
		Provider:          provider,
		Effective:         effective,
		AgentID:           request.GetAgentId(),
		AgentSyncID:       request.GetAgentSyncId(),
		ProjectSyncID:     request.GetProjectSyncId(),
		SessionID:         em.rid,
		ConversationID:    em.conversationID,
		Cwd:               request.GetCwd(),
		SystemPrompt:      systemPrompt,
		ProviderSessionID: request.GetProviderSessionId(),
		UserText:          request.GetUserText(),
		UserBlocks:        userBlocks,
		History:           history,
		Compact:           request.GetCompact(),
		GatewayURL:        gatewayURL,
		GatewayToken:      gatewayToken,
		ForkAnchor:        request.GetForkAnchor(),
		ForkSession:       request.GetForkSession(),
		PermissionMode:    request.GetPermissionMode(),
		CollaborationMode: collaborationModeOf(request, rt),
		CLIModelMode:      request.GetCliModelMode(),
		CLIModel:          request.GetCliModel(),
		// 内置工具 MCP server 的 URL 是 desktop 的 127.0.0.1(在 daemon 主机拨不到),
		// 改写成 daemon 本机 gateway base → CLI 打到本地 /mcp/ 隧道入口,再反向请求回
		// desktop 执行；已登录 agentred 的本机插件服务已直接追加，不走桌面隧道改写。
		MCPServers:     mcpServers,
		EnabledPlugins: enabledPluginsForDaemon(bt, request.GetEnabledPlugins()),
	}
	if piPreparer != nil {
		// PermissionMode carries only the remote transport generation owner for
		// Pi. Pi has no permission-mode capability, so never pass it to runtime.
		req.PermissionMode = ""
	}

	spender := usageOwnerOf(ctx, request, req)
	h.meterGatewayUsage(em, gatewayToken, spender)

	if piPreparer != nil {
		return h.preparePi(em, request, &be, piOwner, piPreparer, &turnOrigin{
			rt: rt, req: req, engineProfile: engineProfile, title: request.GetTitle(), pluginNotices: pluginNotices, usage: spender,
		})
	}

	// 续话(决策 8):provider_session_id 已由上一轮在这台 daemon 上落库,调用方不再需要
	// 提供。这里只改直连(非 Pi)路径 —— Pi 的 prepare/start 由已准备的身份自己带,不受
	// 影响;调用方显式提供的值(重开 fork 等)优先于落库的那份。查不出行或读失败时保持
	// 空,让 runtime 自己新建会话,不拿一个读不出来的库去换续话。
	// 挂账修复(2026-08-11):FreshSession=true 声明这一轮**必须全新**(regenerate 无锚点
	// 时 / provider 会话失效恢复),即使落库有旧 id 也不许续 —— 否则这两条路径的空字段
	// 被重载成「续话」,regenerate 退化成续旧上下文、gone 恢复永远撞同一个失效 id。
	// 分叉(fork_session=true)同理不走这条回落:请求里的 provider_session_id 是**来源**
	// 会话,落库那份却是分支自己的会话 —— 拿它顶上去就等于把新一轮挂回分支上,
	// 而这一轮本该从来源会话派生。分叉轮没给来源 id 时保持为空,让它明确失败。
	if !request.GetFreshSession() && !request.GetForkSession() && strings.TrimSpace(req.ProviderSessionID) == "" && h.deps.SessionQuery != nil {
		if row, err := h.deps.SessionQuery.Find(ctx, em.peer, em.peerSessionID); err == nil && row != nil && row.ProviderSessionID != "" {
			req.ProviderSessionID = row.ProviderSessionID
		}
	}

	// Protobuf 请求在 RunAck 写出后就会取消 ctx；真实 CLI 的 assistant/usage
	// 事件在 ACK 之后才持续到达，不能把一轮 turn 的寿命绑在这次请求上。
	// 保留账号、连接与日志等 value，由 runtime 的结果/Abort/daemon shutdown 收尾。
	runCtx := context.WithoutCancel(ctx)
	// 开轮可能要等很久(Hermes 还在跑断线之前那一轮),等多久由引擎说了算:先认下会话,这段时间里
	// 的插话与停止才到得了引擎。
	if h.lookupSession(em.rid) == nil {
		h.AdoptForPeer(em.peer, em.conversationID, bt)
	}
	h.queue.bind(em.peer, em.conversationID)
	events, result, err := rt.Run(runCtx, req)
	if err != nil {
		if h.queue.table.Queued(em.rid) {
			h.abandonQueued(runCtx, rt, em.conversationID, em.rid)
		}
		return nil, err
	}
	// streaming 在**登记那一刻**就置上,不等下面那句 go h.fanout:登记与起 fanout
	// 之间落进来的一次 attach 同样顶得掉它,而那一轮的事件已经在路上了。
	owner := newTurnOwner(bt, liveTurnStops.open(em.rid))
	h.register(em.rid, owner)
	ack := &agentrewire.RuntimeRunResponse{ConversationId: request.GetConversationId()}
	if providerFallbackKey != "" {
		ack.ProviderFallbackKey = providerFallbackKey
	}
	if result != nil {
		ack.LaunchPermissionMode = result.LaunchPermissionMode
		if be.IsPiAgent() {
			ack.ProviderSessionId = result.ProviderSessionID
		}
	}
	// backendKey 是这条会话在 backend 那边的键(按对端隔离):claudecode / codex 的日志
	// 里报的 sessionID 是它,这一行是把两边对上号的唯一地方。
	logger.Ctx(ctx).Info("handlers.RuntimeHandlers.Run: session started",
		zap.String("conversationId", request.GetConversationId()),
		zap.Int64("runtimeSessionId", em.rid),
		zap.String("backendType", be.Type),
		zap.Int64("agentId", request.GetAgentId()),
		zap.String("peerFingerprint", string(runPeer)),
		zap.Int("userTextBytes", len(request.GetUserText())))
	h.startSession(em, request, bt, providerSessionIDOf(result), engineProfile.syncID)
	// 「这一轮开始了」照自主续轮那一路的次序发:startSession 先把会话行标成 running,
	// 这一帧才出去 —— 收到它的一方立刻去查清单必须已经看到 running。
	//
	// 它补的是订阅者里**不是发起方**的那些:账号镜像、第二台桌面端、手机。发起方自己
	// 知道这一轮开了(它就是发的那个),而其余订阅者此前只看得到轮次结束,整轮里都把
	// 这条对话显示成闲着。
	em.emit(wire.NotifyTurnStarted, &wire.TurnStartedFrame{ConversationID: em.conversationID})
	// 转录起手必须在**这里**、在同步段:用户那一行的最高持久帧号要随应答交回发起方,
	// 发起方据它把游标推进到「我已经持有的内容」(spec 2026-09-07 决策 1)。放进下面
	// 那个协程就等于 ack 先返回、号后取,发起方永远拿不到它。
	//
	// 位置也不是随便挑的:startSession 之后(会话行得先在,StartTurn 才解得出本机主键),
	// turnStarted 之后(用户那一帧要排在开轮帧后面,与本轮之前的帧序一字不差)。
	scribe, userMessageMinSeq, userMessageSeq := h.beginTranscript(em, request.GetUserText(), userBlocks, userSourceFor(request), processIDOf(result))
	ack.UserMessageMinSeq, ack.UserMessageSeq = userMessageMinSeq, userMessageSeq
	h.appendPluginNotices(em.ctx, em.conversationID, pluginNotices)
	origin := &turnOrigin{rt: rt, req: req, engineProfile: engineProfile, title: request.GetTitle(), usage: spender}
	latestTurnOrigins.record(em.rid, origin)
	// 跑这一轮的进程退出时,收尾它仍拥有的卡;这一轮与下面的自主续轮转发都处理完才收。
	// 必须先于两者登记:转发的那份消费挂在这里建出的条目上。
	processHold := h.watchProcessExit(em, result)
	h.followProcessUsage(em, rt, processIDOf(result), spender)
	// 真实 runtime 若支持自主续轮(claudecode),起每个进程一个转发 goroutine 把
	// AutonomousTurns(sid) 推到 client。session 已 spawn,此刻订阅才拿得到 channel。
	// 它先于 fanout 起:会话进程活着这件事要在这一轮收尾之前就记下(见 endTurnLeases)。
	if src, ok := rt.(agentruntime.AutonomousTurnSource); ok {
		h.startAutonomousFanout(em, src, processIDOf(result))
	}
	h.observeBackgroundWork(em, rt)
	h.followSessionHints(em, rt, processIDOf(result))
	h.followSubagentCards(em, rt)
	// 这一轮(连同它续出来的残留插话轮)收尾:会话进程还在时,桌面端随它附带的租约留给
	// 进程,否则随之丢掉。
	leaseToken := h.claimRunLeases(em.rid)
	h.background.Go(func() {
		defer h.endTurnLeases(em.rid, leaseToken)
		h.fanout(em, owner, events, result, scribe, origin, processHold)
	})
	return ack, nil
}

func (h *RuntimeHandlers) registerPiGeneration(
	ctx context.Context,
	em *sessionEmitter,
	request *agentrewire.RuntimeRunRequest,
	be *engine_profile_entity.Backend,
	engineProfile turnEngineProfile,
) (*agentrewire.RuntimeRunResponse, error) {
	generationToken := strings.TrimSpace(request.GetPermissionMode())
	if generationToken == "" {
		return nil, errors.New("runtime.run: Pi generation owner is empty")
	}
	// The generation outlives this RPC response. Protobuf request contexts are
	// canceled as soon as the response frame is written, so retain values while
	// giving the generation its own lifecycle.
	generationCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	owner := &runtimeSession{
		backendType:      engine_profile_entity.TypePiAgent,
		ctx:              generationCtx,
		cancel:           cancel,
		connection:       connection.FromContext(ctx),
		generationToken:  generationToken,
		terminalDone:     make(chan struct{}),
		engineProfile:    engineProfile,
		engineProfileSet: true,
	}
	if !h.registerPiIfAbsent(em.rid, owner) {
		cancel()
		return nil, errors.New("runtime.run: session already has an active generation")
	}
	h.queue.bind(em.peer, em.conversationID)
	logger.Ctx(ctx).Debug("handlers.RuntimeHandlers.Run: Pi generation registered",
		zap.String("conversationId", request.GetConversationId()),
		zap.String("backendType", be.Type),
		zap.String("peerFingerprint", string(em.peer)))
	return &agentrewire.RuntimeRunResponse{ConversationId: request.GetConversationId()}, nil
}

func (h *RuntimeHandlers) preparePi(
	em *sessionEmitter,
	request *agentrewire.RuntimeRunRequest,
	be *engine_profile_entity.Backend,
	owner *runtimeSession,
	preparer piagentrt.RunPreparer,
	origin *turnOrigin,
) (*agentrewire.RuntimeRunResponse, error) {
	h.mu.Lock()
	if h.sessions[em.rid] != owner || owner.backendType != engine_profile_entity.TypePiAgent ||
		owner.cancelRequested || owner.preparing || owner.starting || owner.started ||
		owner.prepared != nil || owner.finalizing {
		h.mu.Unlock()
		return nil, errors.New("runtime.run: Pi preparation does not own the registered generation")
	}
	owner.preparing = true
	owner.origin = origin
	generationCtx := owner.ctx
	h.mu.Unlock()
	latestTurnOrigins.record(em.rid, origin)

	prepared, err := preparer.PrepareRun(generationCtx, origin.req)
	if err != nil {
		h.mu.Lock()
		owner.preparing = false
		h.mu.Unlock()
		cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner)
		return nil, errors.Join(err, cleanupErr)
	}
	identity, hasIdentity := prepared.(piagentrt.PreparedRunIdentity)
	providerSessionID := ""
	if hasIdentity {
		providerSessionID = strings.TrimSpace(identity.ProviderSessionID())
	}

	h.mu.Lock()
	owner.preparing = false
	owner.prepared = prepared
	owner.providerSessionID = providerSessionID
	canceled := h.sessions[em.rid] != owner || owner.cancelRequested || owner.disconnected ||
		owner.finalizing || owner.ctx.Err() != nil
	h.mu.Unlock()

	var prepareErr error
	switch {
	case !hasIdentity:
		prepareErr = errors.New("runtime.run: prepared Pi generation has no pre-prompt identity")
	case providerSessionID == "":
		prepareErr = errors.New("runtime.run: prepared Pi generation returned empty provider session id")
	case canceled:
		prepareErr = context.Canceled
	}
	if prepareErr != nil {
		cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner)
		return nil, errors.Join(prepareErr, cleanupErr)
	}
	logger.Ctx(em.ctx).Debug("handlers.RuntimeHandlers.Run: Pi generation prepared",
		zap.String("conversationId", request.GetConversationId()),
		zap.String("backendType", be.Type),
		zap.String("providerSessionId", providerSessionID),
		zap.String("peerFingerprint", string(em.peer)))
	return &agentrewire.RuntimeRunResponse{ConversationId: request.GetConversationId(), ProviderSessionId: providerSessionID}, nil
}

func (h *RuntimeHandlers) finalizeRegisteredPiPreStart(rid int64, owner *runtimeSession) error {
	if owner == nil {
		return nil
	}
	h.mu.RLock()
	canFinalize := h.sessions[rid] == owner && owner.backendType == engine_profile_entity.TypePiAgent &&
		!owner.preparing && !owner.starting && !owner.started && !owner.finalizing && owner.prepared == nil
	h.mu.RUnlock()
	if !canFinalize {
		return nil
	}
	return h.finalizePiGeneration(context.Background(), rid, owner)
}

func (h *RuntimeHandlers) startPreparedPi(
	em *sessionEmitter,
	request *agentrewire.RuntimeRunRequest,
	be *engine_profile_entity.Backend,
	owner *runtimeSession,
	bt engine_profile_entity.BackendType,
	providerFallbackKey string,
	engineProfile turnEngineProfile,
) (*agentrewire.RuntimeRunResponse, error) {
	// 与非 Pi 那一路同一条纪律：附件解不开就赶在 prepared.Start（及 owner.starting）
	// 之前拒绝并回收已准备的 generation，避免已启动的进程与属主泄漏。
	piUserBlocks, decodeErr := decodeUserBlocks(protowire.StoredBlocksFromProto(request.GetUserBlocks()))

	h.mu.Lock()
	providerSessionID := owner.providerSessionID
	prepared := owner.prepared
	if h.sessions[em.rid] != owner || owner.backendType != engine_profile_entity.TypePiAgent ||
		owner.cancelRequested || owner.starting || owner.started || owner.finalizing || prepared == nil ||
		strings.TrimSpace(request.GetProviderSessionId()) != providerSessionID {
		h.mu.Unlock()
		return nil, errors.New("runtime.run: Pi start does not own the prepared generation")
	}
	if decodeErr != nil {
		// 在同一临界区内把属主标为已取消再解锁，阻止并发到达的同代合法 start 在
		// finalizePiGeneration 设 finalizing 之前穿过归属检查启动 prepared。
		owner.cancelRequested = true
		h.mu.Unlock()
		h.callPiHook(func(hooks *piHandoverHooks) func() { return hooks.beforeMalformedStartFinalize })
		cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner)
		return nil, errors.Join(fmt.Errorf("decode user blocks: %w", decodeErr), cleanupErr)
	}
	owner.starting = true
	h.mu.Unlock()

	events, result, err := prepared.Start(owner.ctx)
	h.mu.Lock()
	owner.starting = false
	canceled := h.sessions[em.rid] != owner || owner.cancelRequested || owner.disconnected ||
		owner.finalizing || owner.ctx.Err() != nil
	if err == nil && !canceled {
		// 跨连接停止记号在 h.mu 内与 started 一并发布，保证并发 Shutdown/Abort 看到的
		// owner.stop 始终一致且不会留下未关闭的 liveTurnStops 条目。
		owner.stop = liveTurnStops.open(em.rid)
		owner.started = true
	}
	h.mu.Unlock()
	if err != nil {
		cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner)
		if cleanupErr != nil {
			logger.Ctx(em.ctx).Warn("handlers.RuntimeHandlers.Run: generation close failed",
				zap.String("conversationId", request.GetConversationId()),
				zap.String("backendType", be.Type),
				zap.String("peerFingerprint", string(em.peer)),
				zap.String("errorType", fmt.Sprintf("%T", cleanupErr)),
				zap.Error(cleanupErr))
		}
		return nil, errors.Join(err, cleanupErr)
	}
	if canceled {
		if events != nil {
			go h.drainKeepingUsage(em, owner.origin.usageOwner(em, bt), events)
		}
		cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner)
		return nil, errors.Join(context.Canceled, cleanupErr)
	}
	ack := &agentrewire.RuntimeRunResponse{ConversationId: request.GetConversationId(), ProviderSessionId: providerSessionID}
	if providerFallbackKey != "" {
		ack.ProviderFallbackKey = providerFallbackKey
	}
	if result != nil {
		ack.LaunchPermissionMode = result.LaunchPermissionMode
		if strings.TrimSpace(result.ProviderSessionID) != "" {
			ack.ProviderSessionId = strings.TrimSpace(result.ProviderSessionID)
		}
	}
	logger.Ctx(em.ctx).Info("handlers.RuntimeHandlers.Run: Pi generation started",
		zap.String("conversationId", request.GetConversationId()),
		zap.Int64("runtimeSessionId", em.rid),
		zap.String("backendType", be.Type),
		zap.String("peerFingerprint", string(em.peer)))
	h.startSession(em, request, bt, providerSessionID, engineProfile.syncID)
	h.markStreaming(owner)
	// 与非 Pi 那一路同一条纪律:转录起手留在同步段,用户那一行的最高持久帧号随应答
	// 交回发起方(spec 2026-09-07 决策 1)。
	scribe, userMessageMinSeq, userMessageSeq := h.beginTranscript(em, request.GetUserText(), piUserBlocks, userSourceFor(request), processIDOf(result))
	ack.UserMessageMinSeq, ack.UserMessageSeq = userMessageMinSeq, userMessageSeq
	if owner.origin != nil && len(owner.origin.pluginNotices) > 0 {
		h.appendPluginNotices(em.ctx, em.conversationID, owner.origin.pluginNotices)
		owner.origin.pluginNotices = nil
	}
	processHold := h.watchProcessExit(em, result)
	h.procs.setUsageOwner(processKey{rid: em.rid, pid: processIDOf(result)}, owner.origin.usageOwner(em, bt))
	leaseToken := h.claimRunLeases(em.rid)
	h.background.Go(func() {
		defer h.endTurnLeases(em.rid, leaseToken)
		h.fanout(em, owner, events, result, scribe, nil, processHold)
	})
	return ack, nil
}

// ── 会话生命周期(running → idle → running,重启 → interrupted)─────────────
//
// 落的那一行是重连客户端拿会话清单的唯一来源,也是 R10 启动清扫的对象。写失败只记
// 日志、不影响这一轮执行:一轮已经在跑了,拿它陪葬换不回任何东西,代价是这条会话在
// 清单里缺席直到下一轮重新建行。

// startSession 在一轮起手时建行并置 running。providerSessionID 是 daemon 这一轮从
// result 收回的 provider 原生会话身份(决策 8):首轮新建后落库,后续轮续用;空串 =
// runtime 还没给出身份(这一轮就是新建)。标题与 Agent 同步标识(R7)随 p 携带、幂等覆盖。
func (h *RuntimeHandlers) startSession(em *sessionEmitter, request *agentrewire.RuntimeRunRequest, bt engine_profile_entity.BackendType, providerSessionID, engineProfileSyncID string) {
	err := h.deps.Sessions.Start(em.ctx, SessionRecord{
		PeerFingerprint:   em.peer,
		PeerSessionID:     em.peerSessionID,
		AgentID:           request.GetAgentId(),
		Cwd:               request.GetCwd(),
		BackendType:       string(bt),
		LifecycleState:    wire.SessionLifecycleRunning,
		Title:             request.GetTitle(),
		AgentSyncID:       request.GetAgentSyncId(),
		ProjectSyncID:     request.GetProjectSyncId(),
		ProviderSessionID: providerSessionID,
		// 引擎配置只落同步身份;设置本体从不进库(见 session_repo.Upsert 的先到先得)。
		EngineProfileSyncID: engineProfileSyncID,
	})
	if err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.startSession: record session failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.String("backendType", string(bt)),
			zap.Int64("agentId", request.GetAgentId()),
			zap.Error(err))
	}
}

// providerSessionIDOf 取这一轮 result 里 runtime 确认的 provider 原生会话身份;result
// 为 nil(直连路径 run 失败前)时回空串。
func providerSessionIDOf(result *agentruntime.RunResult) string {
	if result == nil {
		return ""
	}
	return strings.TrimSpace(result.ProviderSessionID)
}

// runningSession 把会话推回 running(自主续轮开始)。
func (h *RuntimeHandlers) runningSession(em *sessionEmitter) {
	if err := h.deps.Sessions.Running(em.ctx, em.peer, em.peerSessionID); err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.runningSession: mark session running failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Error(err))
	}
}

// settleSession 按这一轮**怎么收的场**落会话行:正常收场落 idle,故障收场落 failed。
//
// 判据走 wire.IsTurnFailure 那一处 —— 重建转录的一侧据同一句话决定画不画错误卡,
// 两处分头写的话,同一轮在列表里和在转录里会给出两种说法(而用户自己按的停止是
// 两边都最容易误伤的那一档)。
func (h *RuntimeHandlers) settleSession(em *sessionEmitter, frame wire.RunResultDoneFrame) {
	if wire.IsTurnFailure(frame) {
		h.failSession(em)
		return
	}
	h.finishSession(em)
}

// interruptedByShutdown 认出「因 agentred 停止而被打断」的一轮:收尾已开始、这一轮却以错误
// 收场(进程收到 SIGTERM / 被强杀,错误文案是 signal: terminated / exit status 143 这类)。
// 这样的一轮不留错误文案(清空 frame 上的错误,转录据此不写信号名与退出码),
// 调用方也不再落会话行、不再向对端发终态帧:行保持 running,下次启动由 InterruptAll
// 标成 interrupted —— 与「进程被系统强杀」同一条恢复路径。
func interruptedByShutdown(frame *wire.RunResultDoneFrame) bool {
	if frame.StopErrMsg == "" || agentruntime.AdmitTurn() == nil {
		return false
	}
	frame.StopErrMsg, frame.StopErrCode = "", 0
	return true
}

// markAbortedStop 把「被 runtime.abort 打断、却以未分类错误收场」的一轮认作用户停止:
// 补上 stop sentinel 码,settleSession 与转录据 wire.IsTurnFailure 同一句话落 idle。
// 停止到时恰好答完的一轮同样这么报:排着的插话已经随停止清掉,客户端要知道它们没送出去。
// 没有 abort 请求的错误原样保留,仍是故障。
func (h *RuntimeHandlers) markAbortedStop(owner *runtimeSession, stop *turnStop, frame *wire.RunResultDoneFrame) {
	if !stop.requested() && !h.piAbortRequested(owner) {
		return
	}
	if frame.StopErrMsg == "" {
		frame.StopErrMsg = agentruntime.ErrAborted.Error()
	}
	frame.StopErrCode = turnstate.AbortedCode
}

// cutShort 报这一轮是不是被停止,或为马上发出排着的消息而停下的。
func cutShort(frame wire.RunResultDoneFrame) bool {
	return frame.Preempted || frame.StopErrCode == turnstate.AbortedCode
}

// settleOpenCalls 替被截断的一轮里没等到结果的调用补上结果(transcripthandlers.AbortedToolResults),
// 与 runtime 自己报的结果同一条路:落进转录、作为持久帧发布,预览帧以 method 推给对端。收口之前调。
// 因 agentred 停止被打断的不补,理由见 interruptedByShutdown。
func settleOpenCalls(em *sessionEmitter, scribe *turnTranscript, frame wire.RunResultDoneFrame, method string) {
	if !cutShort(frame) || agentruntime.AdmitTurn() != nil {
		return
	}
	for _, result := range scribe.abortedToolResults() {
		reportSettled(em, scribe, result, method)
	}
}

// expireOpenRequests 让这一轮里没人答复的提问与审批作废(transcripthandlers.AbandonedRequests),与
// 桌面端 chat_svc.expireAbandonedRequests 同一口径:自己跑完的一轮先问引擎还在等哪些,被停止、被截断
// 或出错的全部作废。同样在收口之前调。
func expireOpenRequests(em *sessionEmitter, scribe *turnTranscript, origin *turnOrigin, frame wire.RunResultDoneFrame, method string) {
	var awaited map[string]struct{}
	if origin != nil && !frame.Preempted && frame.StopErrMsg == "" {
		if lister, ok := origin.rt.(agentruntime.WaiterLister); ok {
			awaited = lister.PendingWaiters(em.ctx, em.rid).RequestIDs()
		}
	}
	for _, ev := range scribe.abandonedRequests(awaited) {
		reportSettled(em, scribe, ev, method)
	}
}

// reportSettled 把收尾时补上的一条事件按 runtime 自己报的处理:落进转录,预览帧推给对端。
func reportSettled(em *sessionEmitter, scribe *turnTranscript, ev agentruntime.Event, method string) {
	scribe.observe(em.ctx, ev)
	em.emit(method, &wire.EventFrame{ConversationID: em.conversationID, Event: ev, Preview: true})
}

// failSession 把会话落成 failed(这一轮以故障收场)。
func (h *RuntimeHandlers) failSession(em *sessionEmitter) {
	if err := h.deps.Sessions.Fail(em.ctx, em.peer, em.peerSessionID); err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.failSession: mark session failed failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Error(err))
	}
}

// finishSession 把会话落回 idle(一轮结束,等下一轮)。
func (h *RuntimeHandlers) finishSession(em *sessionEmitter) {
	if err := h.deps.Sessions.Finish(em.ctx, em.peer, em.peerSessionID); err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.finishSession: mark session idle failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Error(err))
	}
}

// userSourceFor 从 RunParams 取出提交这一轮的对端身份(R18/R19)。桌面端自己发消息不传
// SourceDevice,交回空值 —— 用户那一行因此不盖任何来源,与本机发送逐字节一致。
//
// 它从前的形状是「在事件流开头注入一条 user_message 标记事件」。那条标记现在是多余的:
// 用户那一行起手就落库并作为**持久帧**发布(beginTranscript),而拿帧重建转录的消费方
// 对每一条 user_message 都新建一条用户消息、不去重 —— 一句话于是画出两条(持久那条
// 进转录,预览那条挂在预览尾巴上,要等下一个持久帧才消失)。留下的是持久帧那一条:
// 它带号、进转录、参与补齐,标记这三样一样都没有。
func userSourceFor(request *agentrewire.RuntimeRunRequest) transcript.UserSource {
	var origin *agentruntime.TurnOrigin
	if o := request.GetOrigin(); o != nil && o.GetKind() != "" {
		origin = &agentruntime.TurnOrigin{
			Kind:   o.GetKind(),
			Name:   o.GetName(),
			Person: o.GetPerson(),
		}
	}
	return transcript.UserSource{
		Device:         devicefp.Initiator(request.GetSourceDevice()),
		Name:           request.GetSourceDeviceName(),
		Origin:         origin,
		SurfaceReplies: protowire.SurfaceRepliesFromProto(request.GetSurfaceReplies()),
	}
}

// fanout 把 backend events channel 抽干推到 runtime.event,channel close 后再发
// runtime.runResultDone 终态帧。日志按事件 kind 计数,turn 结束时打一条汇总,
// 排查 stuck-turn / 漏事件时方便对账 client 端实际收到几条。
//
// origin 是开这一轮的 runtime 与请求,收尾时据它续跑残留插话(openSteerReplay)。Pi 的
// generation 由客户端逐步驱动,传 nil:它的 origin 记在属主上,收尾见 settlePiTurn。
//
// processHold 是这一轮对跑它的进程的那份消费登记(watchProcessExit):这一轮收尾之后调,进程
// 退出时的卡片收尾才能进行。
func (h *RuntimeHandlers) fanout(em *sessionEmitter, owner *runtimeSession, ch <-chan agentruntime.Event, result *agentruntime.RunResult, scribe *turnTranscript, origin *turnOrigin, processHold func()) {
	startedAt := time.Now()
	cid, rid := em.conversationID, em.rid
	count := 0
	kindHist := map[string]int{}
	// 本轮的表。按帧重建转录的消费方(浏览器控制台 / peer 视图)拿不到 chat_svc
	// 落库的那三个数,只能由这里就着同一条事件流量出来盖在终态帧上。口径与
	// 「哪条事件动哪一下表」归 internal/pkg/turnstats,与 chat_svc 共用一份。
	meter := turnMeter{}
	meter.clock.StartGenerationAt(startedAt)
	var body turnBodyCollector
	eventOrigin := origin
	if eventOrigin == nil {
		eventOrigin = owner.origin
	}
	// 本轮的转录由调用方起手(beginTranscript)并传进来:用户那一行的取号要随应答
	// 交给发起方,所以它必须发生在 Run 的同步段,而这里是协程(spec 2026-09-07 决策 1)。
	// 它与推送是两件事:推出去的是即时呈现用的预览帧,落进库的是块(2026-09-05 决策 1/4);
	// 轮内每个定稿时刻 checkpoint 一次。
	spender := eventOrigin.usageOwner(em, owner.backendType)
	seat := h.queue.table.Begin(rid)
	defer seat.End()
	// 被顶掉的一轮什么都不再交出。
	deliverable := func() bool {
		if owner.backendType == engine_profile_entity.TypePiAgent && owner.ctx != nil {
			return h.canDeliverPiEvent(rid, owner)
		}
		return h.isCurrent(rid, owner)
	}
	for ev := range ch {
		seat.Progress()
		// 先于「这一轮还是不是当前那一轮」的判断:被顶掉的一轮花掉的 token 照记。
		if h.takeUsage(em, spender, ev) {
			continue
		}
		meter.observe(ev)
		body.observe(ev)
		// R17:SteerConsumed 里的每条 steer 都带着它的提交方来源 —— 实时消费路径
		// 在这里把 Steer RPC 时记下的对端盖回去(轮末残留的补发时同表消费,见 takeLeftoverSteers)。
		// 盖在**密封事件内部**:远端 runtime 把 EventFrame 原样传递、会丢外层字段。
		if sc, ok := ev.(agentruntime.SteerConsumed); ok {
			ev = h.consumedSteers(rid, sc)
		}
		count++
		kind := reflect.TypeOf(ev).Name()
		kindHist[kind]++
		if !deliverable() {
			logger.Ctx(em.ctx).Debug("handlers.RuntimeHandlers.fanout: stale generation dropped",
				zap.String("conversationId", cid),
				zap.String("peerFingerprint", string(em.peer)),
				zap.Int("eventNumber", count),
				zap.String("eventKind", kind))
			h.dropConsumed(rid, ev)
			continue
		}
		h.observe(em, scribe, ev)
		h.observePluginTurnEvent(em, eventOrigin, ev)
		if em.emit(origin.eventMethod(), &wire.EventFrame{
			ConversationID: cid,
			Event:          ev,
			Preview:        true,
		}) && !isNoisyEventKind(kind) {
			// text/thinking/usage 频率极高,kindHist 汇总即可,不逐条 log。
			logger.Ctx(em.ctx).Debug("handlers.RuntimeHandlers.fanout: event delivered",
				zap.String("conversationId", cid),
				zap.String("peerFingerprint", string(em.peer)),
				zap.Int("eventNumber", count),
				zap.String("eventKind", kind))
		}
	}
	seat.Over()
	frame := runResultToFrame(cid, result)
	h.markAbortedStop(owner, nil, &frame)
	meter.stamp(&frame)
	if deliverable() {
		settleOpenCalls(em, scribe, frame, origin.eventMethod())
		expireOpenRequests(em, scribe, eventOrigin, frame, origin.eventMethod())
	}
	if owner.backendType != engine_profile_entity.TypePiAgent || owner.ctx == nil {
		// 生命周期落回 idle 必须在终态帧**之前**:终态帧是客户端得知这一轮结束的那一刻,
		// 它随后立刻查清单时必须已经看到 idle,而不是一个正在收尾的 running。
		//
		// 也必须在摘表**之前**:反过来的话,两者之间(Finish 是一次同步的 SQLite 写,与流式
		// 落库抢锁时能拖到几十毫秒以上)落进来的决策提交会看到「内存表里没有 + 行还在跑」,
		// 被 idempotentSubmitResult 判成真错误,给用户一个假失败。这个顺序下它解得出会话、
		// 照旧走到 backend,由「waiter 已经不在了」按 R8 折成成功。
		//
		// 残留插话要在落行**之前**取:取到了,下一轮就已经占住这条会话,行不落回 idle ——
		// 否则「落回 idle」与「下一轮开起来」之间进来的 runtime.run 会被放行,同一条会话
		// 上又塞进一轮。
		interrupted := interruptedByShutdown(&frame)
		leftover, next := h.replayLeftoverSteers(em, origin, owner.stop, result, frame)
		finish := sync.OnceFunc(func() { scribe.finish(em.ctx, frame) })
		// 引擎自己管队列时由它开下一轮:等到了,这条会话同样不落回 idle。这一轮的正文先收口 ——
		// 等的时候断线重连的对端要补得到完整的回答。
		opened, undelivered := false, false
		if next == nil && !interrupted && origin != nil {
			var awaits bool
			if awaits, undelivered = h.awaitsQueuedTurn(em, origin, result, owner.stop, frame); awaits {
				finish()
				opened, undelivered = h.awaitQueuedTurn(em, seat, owner.stop)
			}
		}
		liveTurnStops.close(rid, owner.stop)
		if next == nil && !interrupted && !opened {
			h.settleSession(em, frame)
			h.emitPluginTurnSettled(em, eventOrigin, scribe, frame, body.text())
		}
		finish()
		emitLeftoverConsumed(em, origin, leftover)
		// 只清 active-turn 记录;**不撤销 gateway token** —— token 是会话级常驻,
		// 跨轮复用,寿命跟随子进程(见 sessionTokens 注释),轮末撤销会让下一轮复用
		// 的子进程手里 token 失效。续跑时会话表这一格直接交给下一轮,中间没有空档:
		// 那段空档里到达的 steer 解不出会话,会被当成「没有在跑的一轮」。
		var removed bool
		switch {
		case next != nil:
			removed = h.handOver(rid, owner, next.owner)
		case opened:
			removed = h.isCurrent(rid, owner) // 引擎开的那一轮起手时顶掉这一格
		default:
			removed = h.unregister(rid, owner)
		}
		if !interrupted {
			done := frame
			if undelivered {
				reportUndelivered(&done)
			}
			h.emitTerminal(em, origin.doneMethod(), &done)
		}
		h.logFanoutSummary(em, owner, startedAt, removed, count, kindHist, frame)
		seat.End()
		if next != nil {
			h.runSteerReplay(em, next, h.handOverProcessHold(em, next, processHold))
		} else {
			processHold()
		}
		return
	}

	// Pi terminal delivery is claimed by the exact in-memory owner while it is
	// still registered. Abort may request cancellation before this claim, but an
	// acknowledged turn still owns its one terminal result. Disconnect and stale
	// owners cannot claim delivery. Finalization runs only after the terminal
	// frame is emitted, so Abort cannot permit a retry before it is settled.
	seat.End()
	current := h.claimPiTerminal(rid, owner)
	var next *steerReplay
	if current {
		next = h.settlePiTurn(em, owner, scribe, result, frame, body.text())
	}
	h.logFanoutSummary(em, owner, startedAt, current, count, kindHist, frame)
	if next != nil {
		h.runSteerReplay(em, next, h.handOverProcessHold(em, next, processHold))
	} else {
		processHold()
	}
}

// handOverProcessHold 先给续跑的那一轮 next 登记它对进程的那份消费,再交回这一轮的 processHold,
// 交回 next 的那份(由 runSteerReplay 跑完那一轮后撤销)。
//
// 顺序不能反:续跑那一轮多半还在同一个进程上,这一轮先交回的话,进程若已退出,收尾会在
// 那一轮还没处理(甚至还没认领它的卡)时就开始 —— 那一轮里有结果的卡先被收成已停止,
// 那一轮认领的卡又被这次收尾末尾的 Release 抹掉归属,它自己的收尾再也认不出来。
func (h *RuntimeHandlers) handOverProcessHold(em *sessionEmitter, next *steerReplay, processHold func()) func() {
	nextHold := h.watchProcessExit(em, next.result)
	processHold()
	return nextHold
}

// settlePiTurn 给已经认领了终态的 Pi generation 收尾,交回据残留插话开起来的下一轮
// (没有则为 nil)。
//
// 没有残留插话时，在会话行落回 idle 与发出终态帧之前就先释放 Pi 资源、会话表槽位与
// GenerationRegistry 预约，让一收到终态就发起下一轮的客户端不会撞上旧属主；同时把
// owner 暂留在 settlingPi 里直到终态帧送出，保证并发 Abort 仍等到终态送出后才返回。
//
// 有残留插话时，会话行不落回 idle，中间由 holder 占着会话表，到达的插话照样解得出会话、
// 另起的一轮照样被拒；旧进程关闭期间用户停止了、或 agentred 正在停止时不再补发，先摘掉 holder
// 再收场。终态帧等旧进程关完才发：停止到得及时的话，它要说明插话没有送出去。
//
// 出错、被停止或不能再续跑(canReplaySteers)时,还排着的插话全部转成「未发送」。
func (h *RuntimeHandlers) settlePiTurn(em *sessionEmitter, owner *runtimeSession, scribe *turnTranscript, result *agentruntime.RunResult, frame wire.RunResultDoneFrame, body string) *steerReplay {
	var leftover []agentruntime.ConsumedSteer
	var holderStop *turnStop
	var emptyHandoverStop *turnStop
	replays := false
	if frame.StopErrMsg == "" && !h.piAbortRequested(owner) && h.canReplaySteers(em, owner.origin, result) {
		h.callPiHook(func(hooks *piHandoverHooks) func() { return hooks.beforeSucceedHandover })
		h.mu.RLock()
		prevStop := owner.stop
		h.mu.RUnlock()
		if stop, ok := liveTurnStops.succeedHandover(em.rid, prevStop); ok {
			replays = true
			leftover = h.takeLeftoverSteers(em, owner.origin)
			if len(leftover) == 0 {
				liveTurnStops.close(em.rid, stop)
				emptyHandoverStop = stop
			} else {
				holderStop = stop
			}
		}
	}
	interrupted := interruptedByShutdown(&frame)
	undelivered := !replays && !interrupted && h.queue.table.Queued(em.rid)
	if undelivered {
		h.abandonQueued(em.ctx, h.lookupRuntimeByType(owner.backendType), em.conversationID, em.rid)
	}
	if len(leftover) == 0 {
		closeErr := h.releasePiTurn(context.Background(), em.rid, owner)
		if closeErr != nil {
			logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.fanout: generation finalization failed",
				zap.String("conversationId", em.conversationID),
				zap.String("peerFingerprint", string(em.peer)),
				zap.String("errorType", fmt.Sprintf("%T", closeErr)),
				zap.Error(closeErr))
		}
		if !interrupted {
			h.settleSession(em, frame)
			h.emitPluginTurnSettled(em, owner.origin, scribe, frame, body)
		}
		scribe.finish(em.ctx, frame)
		if !interrupted {
			if undelivered {
				reportUndelivered(&frame)
			}
			h.emitTerminal(em, wire.NotifyRunResultDone, &frame)
		}
		h.completePiSettlement(em.rid, owner, closeErr)
		emptyHandoverStop.signalHandoverDone(agentruntime.AbortOutcome{}, closeErr)
		return nil
	}
	holder := newTurnOwner(owner.backendType, holderStop)
	holder.piHandover = true
	h.handOver(em.rid, owner, holder)
	scribe.finish(em.ctx, frame)
	if cleanupErr := h.finalizePiGeneration(context.Background(), em.rid, owner); cleanupErr != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.fanout: generation finalization failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.String("errorType", fmt.Sprintf("%T", cleanupErr)),
			zap.Error(cleanupErr))
	}
	stopped := holderStop.handoverStopRequested()
	if stopped || agentruntime.AdmitTurn() != nil {
		if !interrupted {
			// 取出来了却没有送给 AI:不报「已取走」,交还给用户。要在放开会话之前,免得算进下一轮收下的。
			h.queue.table.Abandon(em.rid, steerIDs(leftover)...)
			h.abandonQueued(em.ctx, owner.origin.rt, em.conversationID, em.rid)
		}
		liveTurnStops.close(em.rid, holderStop)
		h.beginPiHolderSettlement(em.rid, holder)
		if !interrupted {
			if agentruntime.AdmitTurn() == nil {
				h.settleSession(em, frame)
				h.emitPluginTurnSettled(em, owner.origin, scribe, frame, body)
			}
			reportUndelivered(&frame)
			h.emitTerminal(em, wire.NotifyRunResultDone, &frame)
		}
		h.completePiSettlement(em.rid, holder, nil)
		holderStop.signalHandoverDone(agentruntime.AbortOutcome{}, nil)
		return nil
	}
	emitLeftoverConsumed(em, owner.origin, leftover)
	if !interrupted {
		h.emitTerminal(em, wire.NotifyRunResultDone, &frame)
	}
	next := h.openSteerReplay(em, owner.origin, result, leftover, holderStop)
	h.handOver(em.rid, holder, next.owner)
	abortedDuringOpen, alreadyDelivered := holderStop.finishHandover()
	var handoverOutcome agentruntime.AbortOutcome
	var handoverErr error
	if abortedDuringOpen && !alreadyDelivered && next.started {
		// 补发开跑途中收到了停止请求：立刻向刚开起来的这一轮下发中断，并把真实回执带回
		// 给等待中的 Abort；未实际打断（报错、TurnKindNone 或不支持 Aborter）时绝不把
		// delivered 置真，避免补发轮后续自己的收尾被误判成用户中止。
		if aborter, ok := owner.origin.rt.(agentruntime.Aborter); ok {
			var turnToken uint64
			if next.result != nil {
				turnToken = next.result.TurnToken
			}
			holderStop.begin()
			outcome, err := aborter.Abort(em.ctx, em.rid, turnToken)
			delivered := err == nil && outcome.TurnKind != agentruntime.TurnKindNone
			holderStop.end(delivered)
			if err != nil {
				handoverErr = err
			} else if !delivered {
				handoverErr = errPiHandoverAbortNotDelivered
			} else {
				handoverOutcome = outcome
			}
		} else {
			handoverErr = agentruntime.ErrUnsupported
		}
	}
	holderStop.signalHandoverDone(handoverOutcome, handoverErr)
	return next
}

func (h *RuntimeHandlers) piAbortRequested(owner *runtimeSession) bool {
	if owner == nil {
		return false
	}
	h.mu.RLock()
	requested := owner.cancelRequested || owner.aborting
	stop := owner.stop
	h.mu.RUnlock()
	return requested || stop.requested()
}

// emitLeftoverConsumed 告诉这一轮的订阅者这几条插话已经被取走(发起方据此清掉排队标记)。
// 它是预览帧:插话的正文随下一轮的用户那一行落进转录,这里不落库。下一轮开不起来时也要
// 发 —— 插话已经取出、回不去了,它们随那一轮留在转录里(见 openSteerReplay)。
func emitLeftoverConsumed(em *sessionEmitter, origin *turnOrigin, leftover []agentruntime.ConsumedSteer) {
	if len(leftover) == 0 {
		return
	}
	em.emit(origin.eventMethod(), &wire.EventFrame{
		ConversationID: em.conversationID,
		Event:          agentruntime.SteerConsumed{Steers: leftover},
		Preview:        true,
	})
}

// observe 把一条事件写进这一轮的转录。没有转录时,读走的插话没有别处可写,直接移出队列。
func (h *RuntimeHandlers) observe(em *sessionEmitter, scribe *turnTranscript, ev agentruntime.Event) {
	if scribe == nil {
		h.dropConsumed(em.rid, ev)
		return
	}
	scribe.observe(em.ctx, ev)
}

// dropConsumed 用在 ev 不会写进转录时:它若报告读走了插话,那几条不能一直排着。
func (h *RuntimeHandlers) dropConsumed(rid int64, ev agentruntime.Event) {
	if sc, ok := ev.(agentruntime.SteerConsumed); ok {
		h.queue.taken(rid, sc.Steers)
	}
}

// emitTerminal 发一轮的终态帧。后台工作与排队消息的变化先推出去:对端见到终态时已经知道 AI 是否还在
// 干活、哪几条没有送到。
func (h *RuntimeHandlers) emitTerminal(em *sessionEmitter, method string, frame *wire.RunResultDoneFrame) {
	h.work.flush(em.conversationID)
	h.queue.flush(em.rid)
	em.emit(method, frame)
}

// steerReplayTrigger 是 agentred 为残留插话开的那一轮在 autonomousTurn.started 上报的
// trigger。它不是 CLI 自发的一轮,但同样不是哪个对端用 runtime.run 要的,所以走自主
// 续轮那一族帧;转录里它有用户那一行(插话本身),消费方不会把它画成「后台任务唤醒」。
const steerReplayTrigger = "steer"

// turnOrigin 是 fanout 收尾时续跑残留插话所需的东西:跑这一轮的 runtime 与开这一轮的
// 请求。replay 标记这一轮本身就是 agentred 为残留插话开的那一轮 —— 没有对端为它调过
// runtime.run,它的事件与终态走 autonomousTurn.* 那一族(与 forwardAutonomousTurn 同一套
// 消费方路径)。
type turnOrigin struct {
	rt     agentruntime.Runtime
	req    agentruntime.RunRequest
	replay bool
	// engineProfile 是 req 里的设置按哪份账号配置来的。
	engineProfile turnEngineProfile
	title         string
	pluginNotices []plugingate.Notice
	// usage 是这一轮花掉的 token 记在谁名下。
	usage *usageOwner
}

func (o *turnOrigin) eventMethod() string {
	if o != nil && o.replay {
		return wire.NotifyAutonomousTurnEvent
	}
	return wire.NotifyEvent
}

func (o *turnOrigin) doneMethod() string {
	if o != nil && o.replay {
		return wire.NotifyAutonomousTurnDone
	}
	return wire.NotifyRunResultDone
}

// steerReplay 是已经在 backend 上开起来、还没宣告给订阅者的下一轮。
type steerReplay struct {
	// started 为 false 时这一轮没能交给 backend,events 已经关闭,理由在 result 里。
	started bool
	origin  *turnOrigin
	owner   *runtimeSession
	events  <-chan agentruntime.Event
	result  *agentruntime.RunResult
	source  transcript.UserSource
	// steers 是这一轮回应的插话,随开轮帧告诉订阅者。
	steers []agentruntime.ConsumedSteer
}

// replayLeftoverSteers 在一轮收尾时取走残留插话并把它们续成下一轮(见 openSteerReplay),
// 交回取走的插话与开起来的下一轮(没开起来为 nil)。
//
// 只在这一轮**正常**收尾、且没有被要求停止时续:故障或用户停止之后替用户续跑,等于无视
// 那次停止(与桌面端「abort 路径跳过自动接续」同一条)—— 软中断未必以错误收场,停止请求
// 本身就算数。没取的由 awaitsQueuedTurn 撤回、交还给用户。下一轮的停止记号在取插话之前就登记好
// (succeed),续跑那一轮开起来的途中到达的 abort 记在它身上。
func (h *RuntimeHandlers) replayLeftoverSteers(em *sessionEmitter, origin *turnOrigin, prev *turnStop, result *agentruntime.RunResult, frame wire.RunResultDoneFrame) ([]agentruntime.ConsumedSteer, *steerReplay) {
	if origin == nil || frame.StopErrMsg != "" {
		return nil, nil
	}
	if !h.canReplaySteers(em, origin, result) {
		return nil, nil
	}
	stop, ok := liveTurnStops.succeed(em.rid, prev)
	if !ok {
		return nil, nil
	}
	leftover := h.takeLeftoverSteers(em, origin)
	next := h.openSteerReplay(em, origin, result, leftover, stop)
	if next == nil {
		liveTurnStops.restore(em.rid, stop, prev)
	}
	return leftover, next
}

// canReplaySteers 在取走插话之前问一句:这一轮之后还能不能续跑。不能就一条也不取,由收尾撤回、
// 交还给用户。两种情况不能续:
//   - 这一轮用的账号配置已不能再用 —— 续跑会拿失效的配置开新的一轮;
//   - 这一轮是分支首轮(fork_session),backend 却没报出一个**不同于来源**的新会话。续跑的那一轮
//     不再分叉、只续 provider_session_id(见 openSteerReplay),那就是原对话的会话 —— 插话会被
//     写进原对话,违反分叉的硬不变量。
func (h *RuntimeHandlers) canReplaySteers(em *sessionEmitter, origin *turnOrigin, result *agentruntime.RunResult) bool {
	if origin == nil {
		return false
	}
	if origin.req.ForkSession {
		source := strings.TrimSpace(origin.req.ProviderSessionID)
		if derived := providerSessionIDOf(result); derived == "" || derived == source {
			logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.canReplaySteers: fork turn reported no new provider session; leftover steers are not replayed",
				zap.String("conversationId", em.conversationID),
				zap.String("sourceProviderSessionId", source),
				zap.String("reportedProviderSessionId", derived))
			return false
		}
	}
	if h.accountDataGone(origin.engineProfile) {
		logger.Ctx(em.ctx).Warn("handlers.RuntimeHandlers.canReplaySteers: account data is no longer usable; leftover steers are not replayed",
			zap.String("conversationId", em.conversationID))
		return false
	}
	return true
}

// takeLeftoverSteers 取走 backend 里还没送进去的插话,按原顺序交回,每条盖上提交方来源
// (R17,与实时消费那一路同一处)。
func (h *RuntimeHandlers) takeLeftoverSteers(em *sessionEmitter, origin *turnOrigin) []agentruntime.ConsumedSteer {
	// 收尾开始后不补发:插话留在 backend 里没送出,不能被当成已送达。
	if origin == nil || agentruntime.AdmitTurn() != nil {
		return nil
	}
	drainer, ok := origin.rt.(agentruntime.SteerDrainer)
	if !ok {
		return nil
	}
	var steers []agentruntime.ConsumedSteer
	pending := drainer.DrainPending(em.ctx, em.rid)
	h.queue.table.Settle(em.rid, steerIDs(pending)...)
	for _, st := range pending {
		if strings.TrimSpace(st.Text) != "" || len(st.Blocks) > 0 {
			steers = append(steers, st)
		} else {
			h.queue.taken(em.rid, []agentruntime.ConsumedSteer{st})
		}
	}
	return h.queue.stamped(em.rid, steers)
}

// openSteerReplay 在 backend 上开下一轮,把残留插话按原顺序合成它的提示(spec 2026-11-25
// Design 10:插话由 agentred 补发,调用方退出不影响送达)。没有插话时交回 nil。
//
// 下一轮从这一轮的请求派生:同一个 backend、供应商、工作目录与会话级 token,续用这一轮
// backend 确认的会话身份;附件、历史、压缩、分叉锚点都只属于开这一轮的那条消息。
//
// 开不起来时(后端启动失败、账号配置刚失效、交棒途中被停止)同样交回一轮:它以那个理由收场、没有
// 内容。插话已经取出、回不去了,照实作为这一轮的提问留在转录里,用户看得到它没有得到回答。
//
// 轮到排队的压缩命令时(它自己成一批,见 agentruntime.SteerDrainer),有压缩调用的后端走
// 压缩调用,不带提示;claudecode 的 CLI 自己认这条命令,照常当提示发。
func (h *RuntimeHandlers) openSteerReplay(em *sessionEmitter, origin *turnOrigin, result *agentruntime.RunResult, steers []agentruntime.ConsumedSteer, stop *turnStop) *steerReplay {
	if len(steers) == 0 {
		return nil
	}
	req := origin.req
	var source transcript.UserSource
	req.UserText, req.UserBlocks, source = h.queue.prompt(em.rid, steers)
	req.History = nil
	req.Compact, req.ForkAnchor, req.ForkSession = false, "", false
	if len(steers) == 1 && agentruntime.IsCompactCommand(req.Backend.Type, req.UserText) &&
		origin.rt.Capabilities().Has(capability.CapCompact) {
		req.UserText, req.UserBlocks, req.Compact = "", nil, true
	}
	if id := providerSessionIDOf(result); id != "" {
		req.ProviderSessionID = id
	}
	var (
		events     <-chan agentruntime.Event
		nextResult *agentruntime.RunResult
		err        error
	)
	switch {
	case stop.handoverStopRequested():
		err = agentruntime.ErrAborted
	case h.accountDataGone(origin.engineProfile):
		// 取走插话之后配置才失效(Pi 还要等上一个 generation 放掉进程)。
		err = wire.ErrEngineProfileUnavailable
	default:
		events, nextResult, err = origin.rt.Run(em.ctx, req)
	}
	if err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.openSteerReplay: replay turn not started; leftover steers stay unanswered in the transcript",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Int("steerCount", len(steers)),
			zap.Error(err))
		closed := make(chan agentruntime.Event)
		close(closed)
		events, nextResult = closed, &agentruntime.RunResult{ProviderSessionID: req.ProviderSessionID, StopErr: err}
	} else {
		logger.Ctx(em.ctx).Info("handlers.RuntimeHandlers.openSteerReplay: leftover steers replayed as the next turn",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Int("steerCount", len(steers)))
	}
	replay := &steerReplay{
		started: err == nil,
		origin:  &turnOrigin{rt: origin.rt, req: req, replay: true, engineProfile: origin.engineProfile, title: origin.title, usage: origin.usage},
		owner:   newTurnOwner(engine_profile_entity.BackendType(req.Backend.Type), stop),
		events:  events,
		result:  nextResult,
		source:  source,
		steers:  steers,
	}
	return replay
}

// runSteerReplay 宣告并跑完 openSteerReplay 开起来的那一轮:先 autonomousTurn.started,
// 再起手转录(用户那一行就是合并后的插话),然后与任何一轮一样 fanout —— 收尾时同样会
// 再取一次残留,所以续跑能一轮接一轮地串下去,直到排队清空。
//
// processHold 是调用方已经为这一轮登记好的那份进程消费(watchProcessExit),这一轮收尾后撤销。
func (h *RuntimeHandlers) runSteerReplay(em *sessionEmitter, next *steerReplay, processHold func()) {
	var turnToken uint64
	if next.result != nil {
		turnToken = next.result.TurnToken
	}
	em.emit(wire.NotifyAutonomousTurnStarted, &wire.AutonomousTurnStartedFrame{
		ConversationID: em.conversationID,
		Trigger:        steerReplayTrigger,
		TurnToken:      turnToken,
		Queued:         next.steers,
	})
	scribe, _, _ := h.beginTranscript(em, next.origin.req.UserText, next.origin.req.UserBlocks, next.source, processIDOf(next.result))
	h.queue.taken(em.rid, next.steers)
	if next.started {
		h.followProcessUsage(em, next.origin.rt, processIDOf(next.result), next.origin.usageOwner(em, next.owner.backendType))
		// 续跑的 Run 可能重新 spawn 了子进程:与 Run 一样,这一轮对它的消费已先登记(processHold),
		// 此刻订阅才拿得到新的那条 channel。
		if src, ok := next.origin.rt.(agentruntime.AutonomousTurnSource); ok {
			h.startAutonomousFanout(em, src, processIDOf(next.result))
		}
		h.observeBackgroundWork(em, next.origin.rt)
		h.followSessionHints(em, next.origin.rt, processIDOf(next.result))
		h.followSubagentCards(em, next.origin.rt)
	}
	h.fanout(em, next.owner, next.events, next.result, scribe, next.origin, processHold)
}

// joinSteerTexts 把多条插话按原顺序合成一段提示,段落之间空一行 —— 与桌面端补发本机
// 会话残留插话(chat_svc.joinSteerTexts)同一个形状,同一段话在两种执行位置上读起来一样。
// 只有图片的不占段落。
func joinSteerTexts(steers []agentruntime.ConsumedSteer) string {
	texts := make([]string, 0, len(steers))
	for _, st := range steers {
		if st.Text != "" {
			texts = append(texts, st.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

func (h *RuntimeHandlers) logFanoutSummary(em *sessionEmitter, owner *runtimeSession, startedAt time.Time, current bool, count int, kindHist map[string]int, frame wire.RunResultDoneFrame) {
	logger.Ctx(em.ctx).Info("handlers.RuntimeHandlers.fanout: session ended",
		zap.String("conversationId", em.conversationID),
		zap.Int64("runtimeSessionId", em.rid),
		zap.String("peerFingerprint", string(em.peer)),
		zap.String("backendType", string(owner.backendType)),
		zap.Bool("currentGeneration", current),
		zap.Int("totalEvents", count),
		zap.Any("eventKinds", kindHist),
		zap.Bool("hasStopError", frame.StopErrMsg != ""),
		zap.Int("stopErrorBytes", len(frame.StopErrMsg)),
		zap.Int("stopErrorCode", frame.StopErrCode),
		zap.Duration("duration", time.Since(startedAt)))
}

// startAutonomousFanout 为会话上的进程 pid 起一个 goroutine,把真实 runtime 的自主续轮转发到
// client(每轮:Started → Event* → Done)。按会话 + 进程去重(Daemon 级,跨连接):新进程可能
// 在旧进程收尾时就起来了,两个进程的流都要有人转发。AutonomousTurns(sid) channel close(子进程
// evict)时 goroutine 退出并清去重位。这个进程退出时的卡片收尾要等这里把它的自主续轮都转发完。
//
// 订阅必须在这里同步做完、不能挪进 goroutine:runtime 按会话交出「此刻这条会话的进程」的流,
// 拖到 Run 交回之后才订,会话可能已换成新进程 —— pid 这一格就挂在新进程的流上,直到新进程
// 退出才放手,旧进程的卡片收尾被它拖住。
func (h *RuntimeHandlers) startAutonomousFanout(em *sessionEmitter, src agentruntime.AutonomousTurnSource, pid agentruntime.ProcessID) {
	// 订阅的是 backend 那边的会话键(按对端隔离);日志里报的仍是客户端自己那个 id。
	rid := em.rid
	key := processKey{rid: rid, pid: pid}
	if !h.procs.subscribeAutonomous(key) {
		return
	}
	// 订阅活着 = 这条会话的进程活着:桌面端附带的租约留到它退出(见 holdRunLeases)。
	h.sessionProcessStarted(rid)
	release := h.procs.holds.HoldExisting(key)
	turns := src.AutonomousTurns(rid)
	unwatch := h.queue.table.Watch(rid)
	h.background.Go(func() {
		defer release()
		defer unwatch()
		defer func() {
			h.procs.unsubscribeAutonomous(key)
			h.sessionProcessEnded(rid)
		}()
		for at := range turns {
			if len(at.Queued) > 0 {
				h.forwardQueuedTurn(em, at)
				continue
			}
			h.forwardAutonomousTurn(em, at, nil)
		}
		log.Printf("runtime.autonomousTurn: source closed conversation=%s", em.conversationID)
	})
}

// forwardAutonomousTurn 转发一轮自主续轮:先 Started,再逐事件 Event,最后 Done
// 带 RunResult(复用 runResultToFrame)。语义同 fanout,但走 autonomousTurn.* 方法。
//
// 生命周期同 fanout 一样两端推进:自主续轮同样是「一轮执行中」,不这么做的话一条正在
// 产出事件的会话会在清单里显示成闲置。
//
// stop 是上一轮已经替它登记好的停止记号,为 nil 时自己登记。
func (h *RuntimeHandlers) forwardAutonomousTurn(em *sessionEmitter, at agentruntime.AutonomousTurn, stop *turnStop) {
	if agentruntime.AdmitTurn() != nil {
		h.refuseAutonomousTurnWhileShuttingDown(em, at)
		return
	}
	cid := em.conversationID
	// 这一轮的停止记号:用户停掉它之后不替用户续跑残留插话。
	if stop == nil {
		stop = liveTurnStops.openIfIdle(em.rid)
	}
	queued := len(at.Queued) > 0
	var seat *turnSeat
	if stop != nil {
		seat = h.queue.table.Begin(em.rid)
		seat.Restart(true)
	}
	h.runningSession(em)
	at.Queued = h.queue.stamped(em.rid, at.Queued) // 转录与开轮帧用同一份
	em.emit(wire.NotifyAutonomousTurnStarted, &wire.AutonomousTurnStartedFrame{
		ConversationID: cid,
		Trigger:        at.Trigger,
		TurnToken:      at.TurnToken,
		Queued:         at.Queued,
	})
	count := 0
	var (
		scribe *turnTranscript
		owner  *runtimeSession
		meter  turnMeter
	)
	if queued {
		meter.clock.StartGenerationAt(time.Now())
		scribe, owner = h.openQueuedTurn(em, at, stop)
	} else {
		// 自主续轮同样是一轮转录,只是没有用户那一行 —— 它不是任何人发起的。
		scribe, _, _ = h.beginTranscript(em, "", nil, transcript.UserSource{}, at.ProcessID)
	}
	// 触发这一轮的后台任务已经完成:它的派遣卡住在更早那条消息里,完成身份只骑在
	// CompletedTask 上(那一帧本身不进事件流),这里是它唯一的落点。与桌面端
	// driveAutonomousTurn 同一条路:定向翻转那张卡。
	scribe.finishBackgroundTask(em.ctx, at.CompletedTask)
	var autoBody turnBodyCollector
	autoOrigin := latestTurnOrigins.get(em.rid)
	spender := h.processUsageOwner(em, at.ProcessID)
	for ev := range at.Events {
		if h.takeUsage(em, spender, ev) {
			continue
		}
		// 同 fanout:在这一轮里被读走的插话也要带上提交方。
		if sc, ok := ev.(agentruntime.SteerConsumed); ok {
			ev = h.consumedSteers(em.rid, sc)
		}
		count++
		if queued {
			meter.observe(ev)
		}
		autoBody.observe(ev)
		h.observe(em, scribe, ev)
		h.observePluginTurnEvent(em, autoOrigin, ev)
		em.emit(wire.NotifyAutonomousTurnEvent, &wire.EventFrame{
			ConversationID: cid,
			Event:          ev,
			Preview:        true,
		})
	}
	seat.Over()
	frame := runResultToFrame(cid, at.Result)
	h.markAbortedStop(owner, stop, &frame)
	if queued {
		meter.stamp(&frame)
	}
	settleOpenCalls(em, scribe, frame, wire.NotifyAutonomousTurnEvent)
	expireOpenRequests(em, scribe, autoOrigin, frame, wire.NotifyAutonomousTurnEvent)
	// 同 fanout:因 agentred 停止被打断的一轮不留信号名、不落会话行、不发终态帧。
	interrupted := interruptedByShutdown(&frame)
	// 同 fanout:残留插话在落行之前取,取到了会话行就不落回 idle;先落行,再发终态帧。
	var (
		leftover []agentruntime.ConsumedSteer
		next     *steerReplay
		origin   = latestTurnOrigins.get(em.rid)
	)
	if stop != nil {
		leftover, next = h.replayLeftoverSteers(em, origin, stop, at.Result, frame)
	}
	// settle 收这一轮的场;opened 表示引擎已经为排队的插话开了下一轮,会话接着跑。undelivered 见
	// reportUndelivered。
	finish := sync.OnceFunc(func() { scribe.finish(em.ctx, frame) })
	settle := func(opened, undelivered bool) {
		if stop != nil {
			liveTurnStops.close(em.rid, stop)
		}
		switch {
		case next != nil:
			h.register(em.rid, next.owner)
		case interrupted, opened, queued && stop == nil: // 最后一种:用户自己的一轮还排在后面
		default:
			h.settleSession(em, frame)
			h.emitPluginTurnSettled(em, origin, scribe, frame, autoBody.text())
		}
		finish()
		emitLeftoverConsumed(em, origin, leftover)
		if owner != nil && next == nil && !opened {
			h.unregister(em.rid, owner)
		}
		if !interrupted {
			done := frame
			if undelivered {
				reportUndelivered(&done)
			}
			h.emitTerminal(em, wire.NotifyAutonomousTurnDone, &done)
		}
		seat.End()
	}
	awaits, undelivered := false, false
	if next == nil && stop != nil && !interrupted && origin != nil {
		awaits, undelivered = h.awaitsQueuedTurn(em, origin, at.Result, stop, frame)
	}
	if awaits {
		// 另起协程等:这一个还要接着收引擎开的那一轮。
		finish()
		h.background.Go(func() { settle(h.awaitQueuedTurn(em, seat, stop)) })
	} else {
		settle(false, undelivered)
	}
	if next != nil {
		// 另起协程:这一个还要接着收下一轮自主续轮。留给进程的租约由那一轮接着占着。此刻
		// 进程的订阅还在,它们还没丢(见 sessionProcessEnded)。续跑那一轮对进程的登记在这里
		// 同步做完:转发协程的那份登记随自主续轮流关闭而交回,不能拖到新协程里才登记。
		leaseTokens := h.resumeParkedLeases(em.rid)
		processHold := h.watchProcessExit(em, next.result)
		h.background.Go(func() {
			defer func() {
				for _, token := range leaseTokens {
					h.endTurnLeases(em.rid, token)
				}
			}()
			h.runSteerReplay(em, next, processHold)
		})
	}
	log.Printf("runtime.autonomousTurn: forwarded conversation=%s trigger=%s events=%d hasStopErr=%t stopErrBytes=%d stopErrCode=%d",
		cid, at.Trigger, count, frame.StopErrMsg != "", len(frame.StopErrMsg), frame.StopErrCode)
}

// refuseAutonomousTurnWhileShuttingDown 在 agentred 收尾开始后不开 agent 自己起的这一轮(与桌面端
// 退出应用同一条规则):不翻 running、不落转录、不向对端发开轮帧,事件流抽干(别让 CLI 的读循环
// 卡住)。触发它的那条任务完成通知是收尾之前就到了的事实,照常写进派遣卡并推给对端。
func (h *RuntimeHandlers) refuseAutonomousTurnWhileShuttingDown(em *sessionEmitter, at agentruntime.AutonomousTurn) {
	logger.Ctx(em.ctx).Info("handlers.RuntimeHandlers.forwardAutonomousTurn: autonomous turn not opened; agentred is shutting down",
		zap.String("conversationId", em.conversationID), zap.String("trigger", at.Trigger))
	if cards := h.cardsFor(em); cards != nil {
		cards.finishBackgroundTask(em.ctx, at.CompletedTask)
	}
	h.drainKeepingUsage(em, h.processUsageOwner(em, at.ProcessID), at.Events)
}

// ── 会话通知出口(实时推送)──────────────────────────────────────────────────

// sessionEmitter 是某个 (对端, 会话) 的通知出口:把一帧推给此刻活着的那条连接。
//
// 它**不落库**:落库的是块(见 runtime_transcript.go),这个出口只负责推。
//
// 两级帧都从这里出去(规格 2026-09-05「两级帧与补齐」):
//   - **预览帧**(fanout / forwardAutonomousTurn 逐条推的那些):即时呈现用,不带
//     编号、不参与游标推进与去重,丢失即丢失。逐 token 的生成过程靠它实时可见;
//   - **持久帧**(turnTranscript.publishDurable 在块落库之后推的那些):带着台账里
//     取到的 seq,是对端转录与游标的唯一来源。宿主必须**实时**发它,不得只在补齐时
//     才交出 —— 否则一条持续在线的对端游标永不前进,重连补齐会从头重放它已经看过的
//     内容。
//
// 编号一律不在这里现编:号由 transcript_repo.FrameSeq 的台账发,出口只是把它带出去。
//
// 它按**会话**构造(而不是按连接)有两个原因:
//   - 对端指纹只在 runtime.run 的请求 ctx 上拿得到,而 fanout / forwardAutonomousTurn
//     跑在脱离请求 ctx 的 goroutine 里,只能在 run 期间捕获后随会话带下去;
//   - RuntimeHandlers 自己是 per-connection 构造的,把推送目标静态捕获进来会让客户端
//     重连之后的通知一直发往那条死连接(见 daemon.bindProtobufConn 注释),所以推送目标每次
//     发送时才解析。
type sessionEmitter struct {
	// ctx 派生自 runtime.run 的请求 ctx 但去掉了取消:转录落库要活过发起它的那次请求
	// (fanout 的寿命是整轮执行),但 ctx 上的值(daemon 自己的 db 句柄)必须留着。
	ctx           context.Context
	notifyFor     func(peerFingerprint devicefp.Initiator) NotifierPort
	peer          devicefp.Initiator
	peerSessionID string
	// conversationID 是这条对话的全局身份:落库的会话身份、以及推给客户端的每一帧
	// 带的都是它。
	conversationID string
	// rid 是同一条对话在 backend runtime 那边的进程内会话键(见 runtimeSessionID)。
	// fanout / 自主续轮订阅一律用它,它永远不过线。
	rid int64
}

// newEmitterFor 在 runtime.run 处理期间构造会话通知出口,并据会话归属定下这一轮的
// backend 会话键。归属由调用方给定 —— runtime.run 用它把一轮落在**点名的 origin**
// 名下(R9),而不是调用方自己名下那条同号会话;省略 origin 时调用方传
// peerFingerprint(ctx),即「调用方自己的对端」。
func (h *RuntimeHandlers) newEmitterFor(ctx context.Context, conversationID string, peer devicefp.Initiator) *sessionEmitter {
	return newSessionEmitter(ctx, h.deps.NotifyFor, conversationID, peer)
}

// newSessionEmitter 是 newEmitterFor 不依附某条连接的那一份(Daemon 级的写入方用)。
func newSessionEmitter(
	ctx context.Context, notifyFor func(devicefp.Initiator) NotifierPort, conversationID string, peer devicefp.Initiator,
) *sessionEmitter {
	return &sessionEmitter{
		ctx:       context.WithoutCancel(ctx),
		notifyFor: notifyFor,
		peer:      peer,
		// 会话表按 conversation_id 认人,peerSessionID 就是对话身份本身。
		peerSessionID:  conversationID,
		conversationID: conversationID,
		rid:            runtimeSessionID(conversationID),
	}
}

// emit 推送一条会话通知,返回是否真的推出去了(只给调用方决定要不要打成功日志)。
//
// 推送失败只记一条日志就继续下一条,不重试:内容的事实在块表里 —— 预览帧按定义丢失
// 即丢失,持久帧的号已经落了台账,对端重连后按 seq 从补齐读回同一份。
//
// 「已取走」的预览只说有几张图:图片字节随那条消息的持久帧过线,见 transcript.WithoutImageData。
func (e *sessionEmitter) emit(method string, frame any) bool {
	switch f := frame.(type) {
	case *wire.EventFrame:
		if sc, ok := f.Event.(agentruntime.SteerConsumed); ok {
			light := *f
			light.Event = agentruntime.SteerConsumed{Steers: transcript.WithoutImageData(sc.Steers)}
			frame = &light
		}
	case *wire.AutonomousTurnStartedFrame:
		light := *f
		light.Queued = transcript.WithoutImageData(f.Queued)
		frame = &light
	}
	notification, err := protowire.WireNotificationToProto(method, frame)
	if err != nil {
		logger.Ctx(e.ctx).Error("handlers.sessionEmitter.emit: protobuf conversion failed",
			zap.String("conversationId", e.conversationID),
			zap.String("peerFingerprint", string(e.peer)),
			zap.String("notificationMethod", method),
			zap.Error(err))
		return false
	}
	n := e.pushTarget()
	if n == nil {
		// 对端不在线:这一帧就此丢失,内容由块表保住,等它重连后补齐。
		logger.Ctx(e.ctx).Debug("handlers.sessionEmitter.emit: no live peer to push to",
			zap.String("conversationId", e.conversationID),
			zap.String("peerFingerprint", string(e.peer)),
			zap.String("notificationMethod", method))
		return false
	}
	if err := n.Notify(notification); err != nil {
		logger.Ctx(e.ctx).Warn("handlers.sessionEmitter.emit: notification push failed",
			zap.String("conversationId", e.conversationID),
			zap.String("peerFingerprint", string(e.peer)),
			zap.String("notificationMethod", method),
			zap.Error(err))
		return false
	}
	if method != wire.NotifyEvent && method != wire.NotifyAutonomousTurnEvent {
		logger.Ctx(e.ctx).Debug("handlers.sessionEmitter.emit: notification pushed",
			zap.String("conversationId", e.conversationID),
			zap.String("peerFingerprint", string(e.peer)),
			zap.String("notificationMethod", method))
	}
	return true
}

// pushTarget 解析此刻的推送目标;对端不在线返回 nil。
func (e *sessionEmitter) pushTarget() NotifierPort {
	if e.notifyFor == nil {
		return nil
	}
	return e.notifyFor(e.peer)
}

// peerFingerprint 取发起这轮的对端设备指纹 —— 会话身份的前半段(R16)。它只在请求
// ctx 上有(auth.pair / auth.connect 成功后写进 rpcerror.AuthState),所以必须在 runtime.run
// 处理期间取,fanout 的 goroutine 里已经拿不到连接了。
// 交出的是**发起方**:这条 RPC 是哪一端把活交过来的。连接上那一格在 auth 里叫
// DeviceFingerprint(握手时它回答的是「谁在请求被授权」),到了派发这一侧它回答的
// 已经是另一个问题 —— 所以这里显式换一次角色,而不是让它顺着流下去。
func peerFingerprint(ctx context.Context) devicefp.Initiator {
	if c := connection.FromContext(ctx); c != nil {
		return devicefp.Initiator(c.Auth().DeviceFingerprint)
	}
	return ""
}

// peerName 取发起这条 RPC 的对端设备名(auth.pair 时上报;auth.account 路径为空)。
// 与 peerFingerprint 一样只在请求 ctx 上有,必须在 RPC 处理期间取。
func peerName(ctx context.Context) string {
	if c := connection.FromContext(ctx); c != nil {
		return c.Auth().DeviceName
	}
	return ""
}

// ── backend 会话键(按对端隔离)──────────────────────────────────────────────

// runtimeSessionID 把线上的 conversation_id 翻成本 daemon 进程内唯一的 backend 会话键。
//
// backend runtime 的会话表是**进程内一份、只按 int64 索引**的(claudecode 的
// sessionKey(id)、codex 的 r.active[sessionID]),而对话身份是一个 uuid 字符串,
// 所以调用 backend 之前必须折一次。翻译只发生在这一处:落库的会话身份、推给客户端的
// 每一帧带的都是 conversation_id —— 客户端不知道、也不需要知道这层翻译。
//
// 从前这里还要把对端指纹揉进去:会话 id 曾经是各客户端本地自增的主键,两个对端的
// 42 号会话会在 backend 那边并成一条(跨对端读到别人的 requestID / 工具入参、还能替
// 对方提交审批)。对话身份全局唯一之后,那条泄漏路径**由构造消失** —— 不是被更好地
// 防住了,是没有了,所以这个函数不再接受 peer。
//
// 空 id 返回 0:调用方据此让 backend 自己那条 "invalid sessionID" 校验去拒。
func runtimeSessionID(conversationID string) int64 {
	if conversationID == "" {
		return 0
	}
	sum := fnv.New64a()
	_, _ = sum.Write([]byte(conversationID))
	// 右移一位清掉符号位:backend 一律拒绝非正数会话 id。0 让位给 1 —— 会话键只要求
	// 唯一,不要求可逆。
	if v := int64(sum.Sum64() >> 1); v > 0 {
		return v
	}
	return 1
}

// isNoisyEventKind 标记单 turn 内可能上百次出现的事件类型,逐条 log 会刷屏。
// 它们仍计入 fanout 汇总(kindHist),只是不展开。
func isNoisyEventKind(kind string) bool {
	switch kind {
	case "TextDelta", "ThinkingDelta", "OutputActivity", "UsageUpdate", "ContextWindowUpdated":
		return true
	}
	return false
}

// turnMeter 量这一轮:计时交给共用的 turnstats.Clock,分子(completion token)按
// usage 帧逐跳累加 —— 与 chat_svc 的 usageWriterAdapter 同语义,Done 那一跳的 usage
// 是最后一跳的值,不是合计,拿它当分子会把 tok/s 压成十几分之一。
type turnMeter struct {
	clock      turnstats.Clock
	completion int
}

func (m *turnMeter) observe(ev agentruntime.Event) {
	now := time.Now()
	m.clock.ObserveAt(ev, now)
	if u, ok := ev.(agentruntime.UsageUpdate); ok && u.Usage != nil {
		m.completion += u.Usage.CompletionTokens
	}
}

// stamp 收口并把三个数盖在终态帧上。一个 usage 帧都没来过时分子为 0,tok/s 随之
// 为 0 —— 前端把 0 读作「没这个数」,不显示,而不是显示成 0 tok/s。
func (m *turnMeter) stamp(frame *wire.RunResultDoneFrame) {
	now := time.Now()
	m.clock.PauseGenerationAt(now)
	frame.DurationMs = m.clock.DurationMs(now)
	frame.FirstTokenMs = m.clock.FirstTokenMs()
	frame.TokensPerSec = m.clock.TokensPerSec(m.completion)
}

func runResultToFrame(conversationID string, r *agentruntime.RunResult) wire.RunResultDoneFrame {
	if r == nil {
		return wire.RunResultDoneFrame{ConversationID: conversationID}
	}
	f := wire.RunResultDoneFrame{
		ConversationID:    conversationID,
		ProviderSessionID: r.ProviderSessionID,
		UserAnchor:        r.UserAnchor,
		Model:             r.Model,
		ContextWindow:     r.ContextWindow,
		TurnToken:         r.TurnToken,
		Preempted:         r.Preempted,
	}
	if r.Usage != nil {
		f.Usage = &wire.UsageWire{
			PromptTokens:        r.Usage.PromptTokens,
			CompletionTokens:    r.Usage.CompletionTokens,
			ReasoningTokens:     r.Usage.ReasoningTokens,
			CachedTokens:        r.Usage.CachedTokens,
			CacheCreationTokens: r.Usage.CacheCreationTokens,
			TotalTokens:         r.Usage.TotalTokens,
		}
	}
	if r.StopErr != nil {
		f.StopErrMsg = r.StopErr.Error()
		if rpcErr := wire.ToRPCError(r.StopErr); rpcErr != nil {
			f.StopErrCode = int(rpcErr.Code)
		}
	}
	return f
}

// resolveSessionCapability 解出该会话的 backend 能力,并**一并交回要用来调用它的那个
// 会话键**(runtimeSessionID)。两样东西一起返回是有意的:控制 RPC 全都「先解会话,再调
// backend」,分两次各取一次就有机会解的是折算键、调的却是客户端裸 id。
//
// 会话键**不再含对端**:身份收缩到 conversation_id 之后它只由那个 uuid 折出来。因此
// 对端隔离不在这一层,而在 h.sessions 只认本连接接管过的会话 —— 而接管的唯一入口
// session.attach 走的是按对端收窄的 catchup.findSession(Sessions.Find(peer, cid))。
// 一个对端摸不到别人那一轮,靠的是那道闸;删掉或放宽它,这里就没有第二道了。
func resolveSessionCapability[T any](ctx context.Context, h *RuntimeHandlers, conversationID string, originPeer devicefp.Initiator) (T, int64, error) {
	var zero T
	if err := ErrInvalidConversationID(conversationID); err != nil {
		return zero, 0, err
	}
	if _, err := ResolveSessionPeer(ctx, originPeer, h.deps.LoggedInAccountID); err != nil {
		return zero, 0, err
	}
	rid := runtimeSessionID(conversationID)
	rt, err := h.resolveSession(rid)
	if err != nil {
		return zero, rid, err
	}
	capability, ok := any(rt).(T)
	if !ok {
		return zero, rid, agentruntime.ErrUnsupported
	}
	return capability, rid, nil
}

// ── Control RPCs (Steer / CancelSteer / Abort / SetPM /
//                  SubmitAnswer / SubmitToolPermission) ─────────────────────

func (h *RuntimeHandlers) Steer(ctx context.Context, req *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
	params := protowire.SteerParamsFromProto(req)
	if params.ChangeMode {
		return h.changeSteerMode(ctx, params)
	}
	s, rid, err := resolveSessionCapability[agentruntime.Steerer](ctx, h, params.ConversationID, params.PeerFingerprint)
	if err != nil {
		return nil, err
	}
	// 会话归谁由请求点名,省略就是调用方自己;上面已经验过。
	peer, err := ResolveSessionPeer(ctx, params.PeerFingerprint, h.deps.LoggedInAccountID)
	if err != nil {
		return nil, err
	}
	leave, err := h.queue.table.InOrder(ctx, rid)
	if err != nil {
		return nil, err
	}
	defer leave()
	content, err := steerBlocks(params)
	if err != nil {
		return nil, fmt.Errorf("decode steer blocks: %w", err)
	}
	switch {
	case params.QueuedID == "":
		params.QueuedID = idgen.New()
	case !turnhandover.ValidCallerID(params.QueuedID):
		return nil, &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: "runtime.steer: queued_id is blank or too long"}
	case h.queue.table.Used(rid, params.QueuedID):
		return nil, &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: "runtime.steer: queued_id is already in use"}
	}
	// 要在交给 backend **之前**登记:它可能在 Steer 返回之前就已经消费。没交出去就移除。
	h.queue.bindIfUnknown(peer, params.ConversationID)
	h.queue.table.Accept(rid, turnhandover.Message{
		ID: params.QueuedID, Text: params.Text, Blocks: content,
		Source: steerSource(ctx, params), SurfaceReplies: params.SurfaceReplies,
		HostOpens: !h.engineOpensQueued(rid, s),
	})
	receipt, err := s.Steer(ctx, rid, agentruntime.SteerRequest{
		QueuedID: params.QueuedID, Text: params.Text, Blocks: content, Mode: params.Mode, SurfaceReplies: params.SurfaceReplies,
	})
	leave() // 下面可能要等会话放开,后面的不必跟着等
	if err != nil {
		h.queue.table.Take(rid, params.QueuedID)
		if errors.Is(err, agentruntime.ErrNoActiveTurn) {
			// 发起方随即改成开新的一轮:先让正等着引擎开下一轮的那一轮放开会话。
			if len(h.queue.table.Owed(rid)) > 0 {
				h.queue.table.EngineIdle(rid)
			}
			h.queue.table.Yield(ctx, rid)
		}
		return nil, err
	}
	response := steerResponse(params.QueuedID, receipt)
	response.QueueRevision = h.queue.table.Update(rid, params.QueuedID, agentruntime.DeliveryProfileOf(s, rid), params.Mode, receipt)
	return response, nil
}

// engineOpensQueued 报告引擎会不会为排着的插话自己另开一轮。Pi 的全由 agentred 轮末取走补发。
func (h *RuntimeHandlers) engineOpensQueued(rid int64, rt any) bool {
	if owner := h.lookupSession(rid); owner != nil && owner.backendType == engine_profile_entity.TypePiAgent {
		return false
	}
	_, opens := rt.(agentruntime.AutonomousTurnSource)
	return opens
}

// changeSteerMode 给一条已经排着的插话改送达方式。它的提交方不因此改变:改的人可以是另一个
// 对端,来源标识要标的仍是「谁发的」。
func (h *RuntimeHandlers) changeSteerMode(ctx context.Context, params wire.SteerParams) (*agentrewire.RuntimeSteerResponse, error) {
	if params.QueuedID == "" || params.Mode == "" {
		return nil, rpcerror.ErrInvalidParams
	}
	c, rid, err := resolveSteerQueue[agentruntime.SteerModeChanger](ctx, h, params.ConversationID, params.PeerFingerprint)
	if err != nil {
		return nil, err
	}
	receipt, err := c.ChangeSteerMode(ctx, rid, params.QueuedID, params.Mode)
	if err != nil {
		return nil, err
	}
	h.queue.table.Update(rid, params.QueuedID, agentruntime.DeliveryProfileOf(c, rid), params.Mode, receipt)
	return steerResponse(params.QueuedID, receipt), nil
}

// steerResponse 把 runner 的回执原样交回。句柄原样回显:这一路把调用方给的号直接交给了
// runner,SteerConsumed 里回来的也是它。
func steerResponse(queuedID string, receipt agentruntime.SteerReceipt) *agentrewire.RuntimeSteerResponse {
	return protowire.SteerResultToProto(wire.SteerResult{
		QueuedID: queuedID, Mode: receipt.Mode, State: receipt.State,
		Cancellable: receipt.Cancellable, CanSendNow: receipt.CanSendNow,
	})
}

// steerBlocks 把一条插话的附件拼成 agentruntime.SteerRequest.Blocks 的形状(含文字)。没有附件时
// 留空:两种填法(控制台只放图片,桌面端连文字块一起放)在这里归成一种。
func steerBlocks(params wire.SteerParams) ([]blocks.ContentBlock, error) {
	decoded, err := decodeUserBlocks(params.UserBlocks)
	if err != nil {
		return nil, err
	}
	attachments := transcript.TurnAttachments(params.Text, decoded)
	if len(attachments) == 0 {
		return nil, nil
	}
	if params.Text == "" {
		return attachments, nil
	}
	return append([]blocks.ContentBlock{blocks.TextBlock{Text: params.Text}}, attachments...), nil
}

// resolveSteerQueue 解出扣着这条会话排队插话的那个 runtime。一轮收场就离开会话表,没送达的插话
// 却还在 backend 的队列里:照最近那一轮的 runtime 找。走到 ErrNoActiveTurn 时归属已经验过。
func resolveSteerQueue[T any](ctx context.Context, h *RuntimeHandlers, conversationID string, originPeer devicefp.Initiator) (T, int64, error) {
	queue, rid, err := resolveSessionCapability[T](ctx, h, conversationID, originPeer)
	if errors.Is(err, agentruntime.ErrNoActiveTurn) {
		if origin := latestTurnOrigins.get(rid); origin != nil {
			if held, ok := any(origin.rt).(T); ok {
				return held, rid, nil
			}
		}
	}
	return queue, rid, err
}

func (h *RuntimeHandlers) CancelSteer(ctx context.Context, req *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
	c, rid, err := resolveSteerQueue[agentruntime.SteerCanceler](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	removed, err := c.CancelSteer(ctx, rid, req.GetQueuedId())
	h.queue.table.Take(rid, removed...) // 半途出错时已经撤掉的几条同样不会再送达
	if err != nil {
		return nil, err
	}
	return &agentrewire.RuntimeCancelSteerResponse{Removed: removed}, nil
}

func (h *RuntimeHandlers) Abort(ctx context.Context, req *agentrewire.RuntimeAbortRequest) (*agentrewire.RuntimeAbortResponse, error) {
	// 会话键按对端隔离,而这里要处理的可能是他端(账号)接管后的会话:先解析
	// 提交方对端(省略 = 调用方自己),再按隔离后的键查本 handler 的内存会话表。
	if err := ErrInvalidConversationID(req.GetConversationId()); err != nil {
		return nil, err
	}
	if _, err := ResolveSessionPeer(ctx, devicefp.Initiator(req.GetPeerFingerprint()), h.deps.LoggedInAccountID); err != nil {
		return nil, err
	}
	rid := runtimeSessionID(req.GetConversationId())
	undelivered := h.queue.table.TrackFate(rid)
	response, err := h.abortTurn(ctx, req, rid)
	if err != nil {
		return nil, err
	}
	if response == nil {
		response = &agentrewire.RuntimeAbortResponse{}
	}
	if response.GetTurnKind() != string(agentruntime.TurnKindNone) {
		// 排着的有没有送到,要等这一轮收场才定;停不下来的一轮不能让停止一直等着。
		settled, cancel := context.WithTimeout(ctx, abortSettleLimit)
		defer cancel()
		response.Undelivered = int32(undelivered(settled)) // #nosec G115 -- 一条会话排着的消息数
	}
	return response, nil
}

// abortSettleLimit 是停止的应答最多等多久,好说出有几条排着的插话没有送到。没有排着的不等。
const abortSettleLimit = 2 * time.Second

func (h *RuntimeHandlers) abortTurn(ctx context.Context, req *agentrewire.RuntimeAbortRequest, rid int64) (*agentrewire.RuntimeAbortResponse, error) {
	// retried 是上一圈判定「交棒已结束」时看到的属主：重解析后仍是它（例如它还在关闭、
	// 尚未摘表）就不再空转，按它的收尾等待。
	var retried *runtimeSession
	for {
		h.mu.Lock()
		owner := h.sessions[rid]
		if owner != nil && owner == retried {
			h.mu.Unlock()
			return nil, h.waitPiFinalization(ctx, owner)
		}
		if owner == nil {
			if settling := h.settlingPi[rid]; settling != nil {
				h.mu.Unlock()
				return nil, h.waitPiFinalization(ctx, settling)
			}
			h.mu.Unlock()
			return nil, agentruntime.ErrNoActiveTurn
		}
		if owner.backendType == engine_profile_entity.TypePiAgent && owner.ctx != nil {
			if owner.terminalClaimed || owner.finalizing || owner.aborting {
				started := owner.started
				prevStop := owner.stop
				h.mu.Unlock()
				h.callPiHook(func(hooks *piHandoverHooks) func() { return hooks.beforeClaimedAbort })
				if started {
					stop, outcome := liveTurnStops.requestPiStop(rid, prevStop)
					switch outcome {
					case piStopMarkedHandover:
						if err := h.waitPiFinalization(ctx, owner); err != nil {
							return nil, err
						}
						abortOutcome, err := waitTurnStopHandover(ctx, stop)
						if err != nil {
							return nil, err
						}
						return &agentrewire.RuntimeAbortResponse{TurnKind: string(abortOutcome.TurnKind)}, nil
					case piStopHandoverFinished:
						retried = owner
						continue
					}
				}
				return nil, h.waitPiFinalization(ctx, owner)
			}
			owner.cancelRequested = true
			owner.aborting = true
			preparing := owner.preparing
			starting := owner.starting
			accepted := owner.started
			prepared := owner.prepared
			prevStop := owner.stop
			h.mu.Unlock()
			if accepted {
				_, _ = liveTurnStops.requestPiStop(rid, prevStop)
			}

			if owner.cancel != nil {
				owner.cancel()
			}
			if preparing || starting {
				return nil, h.waitPiFinalization(ctx, owner)
			}
			if !accepted {
				return nil, h.finalizePiGeneration(ctx, rid, owner)
			}

			// An acknowledged prompt owns one terminal settlement. Runtime Abort is
			// invoked without h.mu; fanout may claim delivery concurrently and, if it
			// does, this RPC waits only for the bounded exact-owner finalization.
			var abortErr error
			if aborter, ok := h.lookupRuntimeByType(owner.backendType).(agentruntime.Aborter); ok {
				_, abortErr = aborter.Abort(ctx, rid, req.GetTurnToken())
				if errors.Is(abortErr, agentruntime.ErrNoActiveTurn) {
					abortErr = nil
				}
			}
			if abortErr != nil {
				h.mu.RLock()
				terminalOwned := owner.terminalClaimed || owner.finalizing
				h.mu.RUnlock()
				var closeErr error
				if !terminalOwned {
					// 已启动的 Pi 轮次始终由 fanout 独占终态收尾（落库 idle + 发终态帧 + 摘表）；
					// Abort 失败只关掉底层进程逼事件流收口，不调用 finalizePiGeneration 抢走收尾权。
					closeErr = owner.closePrepared(ctx, prepared)
				}
				waitErr := h.waitPiFinalization(ctx, owner)
				if closeErr != nil && !errors.Is(waitErr, closeErr) {
					return nil, errors.Join(abortErr, closeErr, waitErr)
				}
				return nil, errors.Join(abortErr, waitErr)
			}
			waitErr := h.waitPiFinalization(ctx, owner)
			if waitErr == nil {
				return nil, nil
			}
			h.mu.RLock()
			terminalOwned := owner.terminalClaimed || owner.finalizing
			h.mu.RUnlock()
			if terminalOwned {
				return nil, waitErr
			}
			// 中断未报错但事件流在等待窗口内未收口：同样只关底层进程逼停，终态收尾留给 fanout。
			closeErr := owner.closePrepared(context.Background(), prepared)
			return nil, errors.Join(waitErr, closeErr)
		}
		if owner.piHandover {
			stop := owner.stop
			h.mu.Unlock()
			h.callPiHook(func(hooks *piHandoverHooks) func() { return hooks.beforeHandoverAbort })
			if stop.requestHandoverStop() {
				if err := h.waitPiFinalization(ctx, owner); err != nil {
					return nil, err
				}
				abortOutcome, err := waitTurnStopHandover(ctx, stop)
				if err != nil {
					return nil, err
				}
				return &agentrewire.RuntimeAbortResponse{TurnKind: string(abortOutcome.TurnKind)}, nil
			}
			// 交棒在记号写入前已经结束（finishHandover 已将 handover 翻为 false，补发轮已接棒），
			// 不得污染补发轮记号或凭已关闭的 holder.terminalDone 返回成功：重新解析当前属主按在跑轮次中断。
			retried = owner
			continue
		}
		// 「这一轮被要求停止」在下发中断**之前**记下(与桌面端 takeActiveTurn 先记 aborted 同序):
		// backend 的收尾帧与中断回执没有先后保证,等回执回来再补就会把抢先到的收尾记成故障。
		//
		// 记号记到正在跑的那一轮自己身上(liveTurnStops,见 turnStop):这条连接手里可能只是
		// attach 放进来的占位行,也可能是刚收场、正交棒给续跑那一轮的上一轮。
		h.mu.Unlock()
		stop, inHandover := liveTurnStops.begin(rid)
		if !inHandover && h.stopHandover(ctx, req, rid, stop) {
			stop.end(true)
			return &agentrewire.RuntimeAbortResponse{TurnKind: string(agentruntime.TurnKindUser)}, nil
		}
		outcome, err := h.abortNonPi(ctx, req)
		if inHandover && errors.Is(err, agentruntime.ErrNoActiveTurn) {
			if stop.endAndRequestHandoverStop() {
				abortOutcome, waitErr := waitTurnStopHandover(ctx, stop)
				if waitErr != nil {
					return nil, waitErr
				}
				return &agentrewire.RuntimeAbortResponse{TurnKind: string(abortOutcome.TurnKind)}, nil
			}
			// 交棒在收到 ErrNoActiveTurn 前已关闭，不留停止记号，重解析当前属主按在跑轮次中断。
			continue
		}
		// 中断没下发下去,或 backend 说没有可停的一轮(过期的轮 token):这一次只撤回它自己,
		// 这一轮之后的真故障照旧是故障 —— 除非另一次 abort 已经把中断下发到了这一轮。
		stop.end(err == nil && outcome.TurnKind != agentruntime.TurnKindNone)
		if err != nil {
			return nil, err
		}
		return &agentrewire.RuntimeAbortResponse{TurnKind: string(outcome.TurnKind)}, nil
	}
}

// abortNonPi 把中断交给会话所在的 backend(非 Pi 后端)。
func (h *RuntimeHandlers) abortNonPi(ctx context.Context, req *agentrewire.RuntimeAbortRequest) (agentruntime.AbortOutcome, error) {
	a, rid, err := resolveSessionCapability[agentruntime.Aborter](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return agentruntime.AbortOutcome{}, err
	}
	return a.Abort(ctx, rid, req.GetTurnToken())
}

func (h *RuntimeHandlers) StopBackgroundTask(ctx context.Context, req *agentrewire.RuntimeStopBackgroundTaskRequest) (*agentrewire.Empty, error) {
	s, rid, err := resolveSessionCapability[agentruntime.BackgroundTaskStopper](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	err = s.StopBackgroundTask(ctx, rid, req.GetTaskId())
	if errors.Is(err, agentruntime.ErrNoActiveTurn) {
		err = h.settleGoneAgentTask(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	return &agentrewire.Empty{}, nil
}

// settleGoneAgentTask 处理「点停止而 agent 已不在」(规格 2026-12-01「什么时候处理」):按 task_id
// 找到那张卡,按「任务的最终状态」收尾(子代理已停止,命令与认不出的任务结果未知),改动取号并推给
// 对端,然后才回答。不查找也不结束任何 OS 进程。
//
// 收尾成功(或没有要改的卡)时仍回答 ErrNoActiveTurn:桌面端据此当「任务已不在」,不再自己把卡
// 翻成已停止 —— 远端的卡归 agentred,它的状态随这里推出去的持久帧到达,桌面端若自己再写一次
// 「已停止」就会盖掉「结果未知」。找卡或落库失败时回答那个错误,界面按现有方式提示。
func (h *RuntimeHandlers) settleGoneAgentTask(ctx context.Context, req *agentrewire.RuntimeStopBackgroundTaskRequest) error {
	conversationID, taskID := req.GetConversationId(), req.GetTaskId()
	if taskID == "" || h.deps.TaskCards == nil || h.deps.CardSettle == nil || h.deps.SubagentCards == nil {
		return agentruntime.ErrNoActiveTurn
	}
	peer, err := ResolveSessionPeer(ctx, devicefp.Initiator(req.GetPeerFingerprint()), h.deps.LoggedInAccountID)
	if err != nil {
		return err
	}
	toolCallID, err := h.deps.TaskCards.FindSubagentCardByTaskID(ctx, conversationID, taskID)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.StopBackgroundTask: find card of gone agent failed",
			zap.String("conversationId", conversationID), zap.String("taskId", taskID), zap.Error(err))
		return err
	}
	if toolCallID == "" {
		return agentruntime.ErrNoActiveTurn
	}
	em := newSessionEmitter(ctx, h.deps.NotifyFor, conversationID, peer)
	settler := CardSettler{
		Cards: h.deps.SubagentCards, Settler: h.deps.CardSettle, Transcript: h.deps.Transcript,
		Publish: func(frame wire.EventFrame) { em.emit(wire.NotifyEvent, &frame) },
	}
	// agent 已不在,这次运行里仍有进程认领这个任务,就是更新的进程接了手(或旧进程自己的退出收尾
	// 会处理):不写。点停止的人不知道是哪个进程,所以用 WriteIfUnclaimed 而不是 WriteIfOwned。
	changed := false
	written, err := h.procs.owners.WriteIfUnclaimed(taskowner.KeyFor(runtimeSessionID(conversationID), taskID, toolCallID), func() error {
		var err error
		changed, err = settler.Settle(em.ctx, conversationID, toolCallID)
		return err
	})
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.StopBackgroundTask: settle card of gone agent failed",
			zap.String("conversationId", conversationID), zap.String("taskId", taskID),
			zap.String("toolUseId", toolCallID), zap.Error(err))
		return err
	}
	logger.Ctx(ctx).Info("handlers.RuntimeHandlers.StopBackgroundTask: agent gone; card settled",
		zap.String("conversationId", conversationID), zap.String("taskId", taskID),
		zap.String("toolUseId", toolCallID), zap.Bool("claimedByAProcess", !written), zap.Bool("changed", changed))
	return agentruntime.ErrNoActiveTurn
}

// SetCLIModel 只路由到已附着的本地 runtime，不改写 CLI 的拒绝原文。
func (h *RuntimeHandlers) SetCLIModel(ctx context.Context, req *agentrewire.RuntimeSetCLIModelRequest) (*agentrewire.Empty, error) {
	setter, rid, err := resolveSessionCapability[agentruntime.CLIModelSetter](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	if err := setter.SetCLIModel(ctx, rid, req.GetValue()); err != nil {
		return nil, err
	}
	return &agentrewire.Empty{}, nil
}

// SetPermissionMode 把会话切到 mode。档位随每一轮带过去的 runtime(codex)没有当场切换:
// 调用方下一轮带上它就生效(collaborationModeOf),这里认下合法的档位即可 —— 与桌面端本机
// 执行同一口径(chat_svc/ipc 的 Persist)。
func (h *RuntimeHandlers) SetPermissionMode(ctx context.Context, req *agentrewire.RuntimeSetPermissionModeRequest) (*agentrewire.Empty, error) {
	m, rid, err := resolveSessionCapability[agentruntime.PermissionModeSetter](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if errors.Is(err, agentruntime.ErrUnsupported) {
		if rt, rerr := h.resolveSession(rid); rerr == nil && rt.Capabilities().PermissionModeMeta.TravelsWithTurn(req.GetMode()) {
			return &agentrewire.Empty{}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if err := m.SetPermissionMode(ctx, rid, req.GetMode()); err != nil {
		return nil, err
	}
	return &agentrewire.Empty{}, nil
}

func (h *RuntimeHandlers) SubmitAnswer(ctx context.Context, req *agentrewire.RuntimeSubmitAnswerRequest) (*agentrewire.PeerSessionControlResponse, error) {
	s, rid, err := resolveSessionCapability[agentruntime.AskAnswerSink](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return h.idempotentSubmitResult(ctx, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()), err)
	}
	return h.idempotentSubmitResult(ctx, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()),
		s.SubmitAnswer(ctx, rid, req.GetRequestId(),
			protowire.AskQuestionsFromProto(req.GetQuestions()),
			protowire.AskAnswersFromProto(req.GetAnswers()), req.GetSkipped()))
}

func (h *RuntimeHandlers) SubmitToolPermission(ctx context.Context, req *agentrewire.RuntimeSubmitToolPermissionRequest) (*agentrewire.PeerSessionControlResponse, error) {
	s, rid, err := resolveSessionCapability[agentruntime.ToolPermissionSink](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return h.idempotentSubmitResult(ctx, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()), err)
	}
	return h.idempotentSubmitResult(ctx, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()),
		s.SubmitToolPermission(ctx, rid, req.GetRequestId(), req.GetAllow(), req.GetAlwaysAllowSession(), req.GetDenyReason()))
}

// idempotentSubmitResult folds "waiter no longer exists" errors into a
// success response (R8): the same requestID submitted twice (the second
// take-and-delete misses → ErrWaiterNotFound) and a session that is no
// longer live on this daemon (never started here, already ended, or marked
// interrupted after a daemon restart → ErrNoActiveTurn) both collapse to
// "nothing left to do here", not an error. A reconnected client cannot tell
// whether its previous submission already arrived, so surfacing an error
// here would make it misreport failure to the user. Every other error
// (capability genuinely unsupported, invalid input, a real I/O failure
// talking to the backend) is returned unchanged.
//
// errBackendUnwired 是刻意的例外:一台 backend 没接线的 daemon 会把**每一次**提交
// 都报成 OK,而没有任何 waiter 被回答 —— 叠加 R9 的不设过期,会话就此永久挂死,客户端
// 与运维两边都看不到任何异常。它虽然也是「这条会话此刻没有活的一轮」,但成因是接线
// 故障而不是 R8 描述的那两种正常情况。
//
// ErrNoActiveTurn 同理不能无条件折叠:registry 是全局一份,每条新接入的连接都把 13 个
// runtime.* 重新 Register 一遍(覆盖),所以只要桌面端的心跳 / 刷新那几条连接里任意一条
// 在会话开跑之后接入,提交就落到一个**从没拥有过这条会话**的 RuntimeHandlers 上、解不出
// 会话。它和「轮次真的结束了」共用同一个 sentinel,却是两件事:后者按 R8 折成成功,前者
// 必须如实报错,桌面端 callSession 才会重挂一次再重试(不报错 = 客户端把「已送达」报给
// 前端,而没有任何 waiter 被回答,叠加 R9 的不设过期 = 永久挂死)。
//
// 判别依据是 daemon 自己的会话生命周期行(sessionRunningHere):它是 Daemon 级的、
// 不随连接生灭,正好答得了内存会话表答不了的那个问题。
func (h *RuntimeHandlers) idempotentSubmitResult(ctx context.Context, conversationID string, originPeer devicefp.Initiator, err error) (*agentrewire.PeerSessionControlResponse, error) {
	if err == nil {
		return &agentrewire.PeerSessionControlResponse{}, nil
	}
	if errors.Is(err, errBackendUnwired) {
		return nil, err
	}
	if errors.Is(err, agentruntime.ErrWaiterNotFound) {
		return &agentrewire.PeerSessionControlResponse{}, nil
	}
	if errors.Is(err, agentruntime.ErrNoActiveTurn) {
		if h.sessionRunningHere(ctx, conversationID, originPeer) {
			return nil, err
		}
		return &agentrewire.PeerSessionControlResponse{}, nil
	}
	return nil, err
}

// sessionRunningHere 回答「这条会话此刻在本 daemon 上是不是还在跑一轮」。
//
// 只认 running:idle(那一轮已经结束)、interrupted(子进程随上一个 daemon 进程消亡,
// R10)、以及查无此行(从没在这台 daemon 上跑过,或属于别的对端)都是 R8 说的
// 「没什么可做的了」。
//
// 无判别依据时(没接查询出口 / 读不出来)一律回 false:只有能**证明**会话仍在跑时才
// 把错误抛给客户端,证不了就维持 R8 的幂等,不拿一个读不出来的库去换用户面前一个假失败。
func (h *RuntimeHandlers) sessionRunningHere(ctx context.Context, conversationID string, originPeer devicefp.Initiator) bool {
	peer, err := ResolveSessionPeer(ctx, originPeer, h.deps.LoggedInAccountID)
	if err != nil {
		return false
	}
	return h.lifecycleRunning(ctx, peer, conversationID)
}

// lifecycleRunning 读 daemon 自己的会话生命周期行:这条会话此刻是不是正在跑一轮。它是
// Daemon 级的、不随连接生灭 —— 每条连接一个 RuntimeHandlers,内存会话表只答得了「这条
// 连接上有没有」。证不了(没接查询出口 / 读不出来)就回 false,规则同 sessionRunningHere。
func (h *RuntimeHandlers) lifecycleRunning(ctx context.Context, peer devicefp.Initiator, conversationID string) bool {
	if h.deps.SessionQuery == nil {
		return false
	}
	row, err := h.deps.SessionQuery.Find(ctx, peer, conversationID)
	if err != nil {
		log.Printf("runtime.submit: read session lifecycle failed conversation=%q peer=%q err=%v", conversationID, peer, err)
		return false
	}
	return row != nil && row.LifecycleState == wire.SessionLifecycleRunning
}

func (h *RuntimeHandlers) GetGoal(ctx context.Context, request *agentrewire.RuntimeGoalRequest) (*agentrewire.RuntimeGoalResponse, error) {
	g, req, release, err := h.resolveGoalController(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	goal, err := g.GetGoal(ctx, req)
	if err != nil {
		return nil, err
	}
	return &agentrewire.RuntimeGoalResponse{Goal: protowire.GoalToProto(goal)}, nil
}

func (h *RuntimeHandlers) SetGoal(ctx context.Context, request *agentrewire.RuntimeGoalRequest) (*agentrewire.RuntimeGoalResponse, error) {
	// 设置 goal 会让后端自己开轮:收尾开始后与 Run 一样拒绝。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	g, req, release, err := h.resolveGoalController(ctx, request)
	if err != nil {
		return nil, err
	}
	kept := false
	defer func() {
		if !kept {
			release()
		}
	}()
	goal, err := g.SetGoal(ctx, req)
	if err != nil {
		return nil, err
	}
	h.followGoal(ctx, request, g, &req, goal, release)
	kept = true
	return &agentrewire.RuntimeGoalResponse{Goal: protowire.GoalToProto(goal)}, nil
}

func (h *RuntimeHandlers) ClearGoal(ctx context.Context, request *agentrewire.RuntimeGoalRequest) (*agentrewire.RuntimeGoalClearResponse, error) {
	g, req, release, err := h.resolveGoalController(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	cleared, err := g.ClearGoal(ctx, req)
	if err != nil {
		return nil, err
	}
	return &agentrewire.RuntimeGoalClearResponse{Cleared: cleared}, nil
}

func (h *RuntimeHandlers) resolveGoalController(ctx context.Context, p *agentrewire.RuntimeGoalRequest) (
	_ agentruntime.GoalController, _ agentruntime.GoalRequest, release func(), err error,
) {
	release = func() {}
	req, err := protowire.GoalRequestToDomain(p)
	if err != nil {
		return nil, agentruntime.GoalRequest{}, nil, err
	}
	req.SessionID = runtimeSessionID(p.GetConversationId())
	// goal 也按会话键落到 backend 的会话表上(codex 的 goalSession 走的正是
	// r.active[sessionID] / sessionKey(sessionID)),所以同样要折成进程内会话键。
	if err := ErrInvalidConversationID(p.GetConversationId()); err != nil {
		return nil, agentruntime.GoalRequest{}, nil, err
	}
	peer, err := ResolveSessionPeer(ctx, devicefp.Initiator(p.GetPeerFingerprint()), h.deps.LoggedInAccountID)
	if err != nil {
		return nil, agentruntime.GoalRequest{}, nil, err
	}
	if req.Backend != nil {
		// goal 与 run 共用同一个解析器:空壳 goal 同样按会话钉住的配置跑,解不出来就
		// 拒绝这一轮目标操作(绝不按默认设置开一个目标线程)。goal 本身不建会话行,
		// 因此这里只读钉住值、不回写。
		engineProfile, rerr := h.resolveTurnEngineProfile(ctx, peer, p.GetConversationId(), req.Backend, "",
			p.GetAgentSyncId(), turnEngineProfile{}, false)
		if rerr != nil {
			return nil, agentruntime.GoalRequest{}, nil, rerr
		}
		applyTurnEngineProfile(req.Backend, engineProfile)
		// 桌面端直连时随目标附带的租约,在解析供应商之前交给租约缓存。与 Run 分开持有:一轮收尾
		// 会放掉它那一份,而目标还在跑。
		attached := runLeasesFromProto(peerFingerprint(ctx), p.GetProviderLeases())
		if h.deps.RunLeases != nil && len(attached) > 0 {
			release = h.deps.RunLeases.Attach("goal:"+p.GetConversationId(), attached)
			defer func() {
				if err != nil {
					release()
				}
			}()
		}
		if err := h.hydrateGoalTarget(ctx, h.newEmitterFor(ctx, p.GetConversationId(), peer), &req, p.GetLlmProviderKey(), p.GetLlmModelKey()); err != nil {
			return nil, agentruntime.GoalRequest{}, nil, err
		}
		rt := h.lookupRuntimeByType(engine_profile_entity.BackendType(req.Backend.Type))
		if rt == nil {
			return nil, agentruntime.GoalRequest{}, nil, agentruntime.ErrNoActiveTurn
		}
		g, ok := rt.(agentruntime.GoalController)
		if !ok {
			return nil, agentruntime.GoalRequest{}, nil, agentruntime.ErrUnsupported
		}
		return g, req, release, nil
	}
	var g agentruntime.GoalController
	g, _, err = resolveSessionCapability[agentruntime.GoalController](ctx, h, p.GetConversationId(), devicefp.Initiator(p.GetPeerFingerprint()))
	if err != nil {
		return nil, agentruntime.GoalRequest{}, nil, err
	}
	return g, req, release, nil
}

// followGoal 接住跑目标的进程:它自己开的轮次没有对应的 Run,用量在这里认到会话上;附带的租约
// 留到这个进程退出。runtime 不报进程时没有可等的,租约当场放掉。
func (h *RuntimeHandlers) followGoal(
	ctx context.Context, p *agentrewire.RuntimeGoalRequest, g agentruntime.GoalController,
	req *agentruntime.GoalRequest, goal *agentruntime.Goal, release func(),
) {
	if goal == nil || goal.ProcessID == 0 || req.Backend == nil {
		release()
		return
	}
	if rt, ok := g.(agentruntime.Runtime); ok {
		// 对端已在 resolveGoalController 里认过。
		if peer, err := ResolveSessionPeer(ctx, devicefp.Initiator(p.GetPeerFingerprint()), h.deps.LoggedInAccountID); err == nil {
			em := h.newEmitterFor(ctx, p.GetConversationId(), peer)
			h.followProcessUsage(em, rt, goal.ProcessID, goalUsageOwner(ctx, em, req))
		}
	}
	if goal.Exited == nil {
		release()
		return
	}
	h.background.Go(func() {
		<-goal.Exited
		release()
	})
}

// hydrateGoalTarget 按 wire 的 effective target（决策 11：goal 请求携带
// ProviderKey+ModelKey，与 Run 同形）从 daemon 自家目录解析 provider + 执行侧配置，
// 并带上这条会话的常驻 gateway token。与 Run 走同一 resolveTarget、同一个 token：goal 与
// turn 共用同一个 CLI 会话池，解析不一致会让启动期比对键反复翻转；goal 起的进程又会留给
// 后面的轮次用，手里的 token 不能随这次调用作废。目标会让后端自己开轮，用量观察口也在这里挂上。
func (h *RuntimeHandlers) hydrateGoalTarget(
	ctx context.Context, em *sessionEmitter, req *agentruntime.GoalRequest, wireProviderKey, wireModelKey string,
) error {
	if req.Backend == nil {
		return nil
	}
	provider, effective, _, err := h.resolveTarget(ctx, wireProviderKey, wireModelKey, req.Backend)
	if err != nil {
		return err
	}
	req.Provider = provider
	req.Effective = effective
	if provider == nil {
		return nil
	}
	req.GatewayURL, req.GatewayToken, err = h.ensureSessionToken(ctx, req.SessionID, req.Backend, provider.ProviderKey, effective.ModelKey)
	if err != nil {
		return err
	}
	h.meterGatewayUsage(em, req.GatewayToken, goalUsageOwner(ctx, em, req))
	return nil
}

// ── helpers ─────────────────────────────────────────────────────────────────

func (h *RuntimeHandlers) lookupRuntimeByType(bt engine_profile_entity.BackendType) agentruntime.Runtime {
	h.mu.RLock()
	fn := h.runtimeFor
	h.mu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(bt)
}

// errBackendUnwired 标记**接线故障**:会话在本 handler 上是活的,但它的 backend 在这台
// daemon 上根本解不出 runtime(注册表没接上 / 该类型没注册)。
//
// 它包住 ErrNoActiveTurn,所以过线错误码不变(-32012 之外的那 7 个控制 RPC 在同一条
// resolveSession 上仍拿到 ErrCodeNoActiveTurn,桌面端的 errors.Is 一字未改);daemon
// 内部则据此把它与「会话不在 / 已结束」区分开 —— 后者按 R8 折成成功,前者绝不能
// (见 idempotentSubmitResult)。
var errBackendUnwired = fmt.Errorf("daemon: backend runtime not registered: %w", agentruntime.ErrNoActiveTurn)

func (h *RuntimeHandlers) resolveSession(sid int64) (agentruntime.Runtime, error) {
	h.mu.RLock()
	row, ok := h.sessions[sid]
	fn := h.runtimeFor
	h.mu.RUnlock()
	if !ok || row == nil {
		return nil, agentruntime.ErrNoActiveTurn
	}
	if fn == nil {
		return nil, errBackendUnwired
	}
	rt := fn(row.backendType)
	if rt == nil {
		return nil, errBackendUnwired
	}
	return rt, nil
}

// collaborationModeOf 是这一轮的 collaboration mode。桌面端自己换算好、显式带来;网页控制台
// 每一轮只带 permissionMode,档位随轮走的 runtime(codex)由这里换算。
func collaborationModeOf(request *agentrewire.RuntimeRunRequest, rt agentruntime.Runtime) string {
	if mode := request.GetCollaborationMode(); mode != "" {
		return mode
	}
	if mode := request.GetPermissionMode(); rt.Capabilities().PermissionModeMeta.TravelsWithTurn(mode) {
		return mode
	}
	return ""
}

// effectiveProviderKey 是本轮要用的供应商：会话级的优先，否则是引擎配置绑定的；空 = CLI
// 自身登录态。
func effectiveProviderKey(wireProviderKey string, be *engine_profile_entity.Backend) string {
	if key := strings.TrimSpace(wireProviderKey); key != "" || be == nil {
		return key
	}
	return be.LLMProviderKey
}

// resolveTarget 解析本轮执行目标（provider + 执行侧配置），决策 9/11。
//
// wireProviderKey / wireModelKey 是桌面端透传的 effective target（会话
// provider_key/model_key 优先，未钉时回落 backend 绑定）。daemon 按它们从自家
// 目录自解：
//   - provider-default（modelKey 空）：Provider 缺失/非 active → 回退 agent 绑定
//     （或 CLI 登录态）执行并回传 providerFallbackKey 信号；
//   - fixed-model（modelKey 非空）：Provider 或 Model 缺失/停用/不支持 → 严格阻止，
//     绝不静默降级为默认模型（决策 7/11）。
//
// 返回的 EffectiveLLMConfig 只在 provider 解析成功时非 nil；native（CLI 登录态）时
// 为 nil，runtime 回落 CLI 自身模型。
func (h *RuntimeHandlers) resolveTarget(
	ctx context.Context, wireProviderKey, wireModelKey string, be *engine_profile_entity.Backend,
) (*llm_provider_entity.LLMProvider, *agentruntime.EffectiveLLMConfig, string, error) {
	effectiveKey := effectiveProviderKey(wireProviderKey, be)
	// wire 的 model key 是桌面端按 sessionModelKeyFor 解析好的结果：会话钉了 provider 时
	// 用会话 ModelKey（空 = provider-default），未钉（inherit-agent）时桌面端已回落
	// backend 固定模型透传过来。会话是否钉住只有桌面端知道，daemon 不得再自行派生
	// be.LLMModelKey —— 否则会话钉 provider-default（同 backend 绑定同家）会被 backend
	// 固定模型带偏成 fixed-model，与本地路径 sessionModelKeyFor 的语义分叉（spec 决策 1）。
	// 会话 provider 缺失回退 agent 绑定的情形在下方分支显式用 be.LLMModelKey。
	modelKey := strings.TrimSpace(wireModelKey)
	// wire 连 provider 都没带 = 调用方没有会话级目标(账号侧派发:控制台 / agrctl 只带
	// {type, sync_id}),这一轮跟随后端配置 —— 与桌面端 backendModelKeyFor 同义,用后端的
	// 固定模型。带了 provider 的(哪怕 model 空 = 钉了 provider-default)仍按上面那条不派生。
	if strings.TrimSpace(wireProviderKey) == "" && modelKey == "" && be != nil {
		modelKey = be.LLMModelKey
	}
	if effectiveKey == "" || h.deps.Lookup == nil {
		return nil, nil, "", nil
	}
	pv, err := h.deps.Lookup.FindByKey(ctx, effectiveKey)
	if refusal := providerKeyRefusal(err); refusal != nil {
		return nil, nil, "", refusal
	}
	if err == nil && pv != nil && pv.IsActive() {
		eff, merr := h.resolveEffectiveModel(ctx, pv, modelKey)
		if merr != nil {
			return nil, nil, "", merr
		}
		return pv, eff, "", nil
	}
	if modelKey != "" {
		// fixed-model：Provider 缺失/非 active → 严格阻止，不降级、不回退。
		return nil, nil, "", &rpcerror.Error{
			Code:    rpcerror.ErrProviderMissing.Code,
			Message: fmt.Sprintf("LLM provider %q not configured on remote daemon: %v", effectiveKey, err),
		}
	}
	// provider-default：会话 key 缺失/非 active → 回退 agent 绑定（或 CLI 登录态）。
	providerFallbackKey := effectiveKey
	if be != nil && be.LLMProviderKey != "" && effectiveKey != be.LLMProviderKey {
		bpv, berr := h.deps.Lookup.FindByKey(ctx, be.LLMProviderKey)
		if refusal := providerKeyRefusal(berr); refusal != nil {
			return nil, nil, "", refusal
		}
		if berr != nil {
			return nil, nil, "", &rpcerror.Error{
				Code:    rpcerror.ErrProviderMissing.Code,
				Message: fmt.Sprintf("LLM provider %q not configured on remote daemon: %v", be.LLMProviderKey, berr),
			}
		}
		eff, merr := h.resolveEffectiveModel(ctx, bpv, be.LLMModelKey)
		if merr != nil {
			return nil, nil, "", merr
		}
		return bpv, eff, providerFallbackKey, nil
	}
	// effective key 就是 agent 绑定（或未绑定 CLI 登录态）：缺失直接报 ErrProviderMissing；
	// 未绑定则回落 CLI 登录态。
	if be == nil || be.LLMProviderKey == "" {
		return nil, nil, providerFallbackKey, nil
	}
	return nil, nil, "", &rpcerror.Error{
		Code:    rpcerror.ErrProviderMissing.Code,
		Message: fmt.Sprintf("LLM provider %q not configured on remote daemon: %v", effectiveKey, err),
	}
}

// resolveEffectiveModel 在已解析的 provider 之上解析执行侧配置（EffectiveLLMConfig
// v1 seam）：provider-default 取当前默认模型，fixed-model 取指定模型。模型缺失/停用
// 由 Lookup.ResolveModel 报错，这里原样透出（调用方据此严格阻止本轮）。
//
// 装配本身走共享构造口 agentruntime.NewEffectiveLLMConfig —— 桌面与 daemon 同一套输入
// 必须得到逐字段相同的配置，daemon 自己手写那份曾漏填 ContextWindow / MaxOutput。
func (h *RuntimeHandlers) resolveEffectiveModel(
	ctx context.Context, provider *llm_provider_entity.LLMProvider, modelKey string,
) (*agentruntime.EffectiveLLMConfig, error) {
	eff, err := h.deps.Lookup.ResolveModel(ctx, provider.ProviderKey, modelKey)
	if err != nil {
		return nil, fmt.Errorf("resolve model for provider %q: %w", provider.ProviderKey, err)
	}
	return agentruntime.NewEffectiveLLMConfig(agentruntime.EffectiveLLMConfigInput{
		ProviderKey:                 provider.ProviderKey,
		ProviderType:                provider.Type,
		ProviderName:                provider.Name,
		TargetModelKey:              modelKey,
		ResolvedModelKey:            eff.ModelKey,
		ResolvedModelID:             eff.ModelID,
		ContextWindow:               eff.ContextWindow,
		ContextWindowFollowsCatalog: eff.ContextWindowFollowsCatalog,
		MaxOutput:                   eff.MaxOutput,
		TextOnly:                    eff.TextOnly,
		BaseURL:                     provider.BaseURL,
		APIKey:                      provider.APIKey,
		HasAPIKey:                   provider.APIKey != "",
	}), nil
}

// ensureSessionToken 返回某 session 的 gateway URL + 常驻 token:首轮签一个永久
// (ttl=0)token 并缓存,后续轮复用同一个。该 token 在 spawn 时烤进 claude 子进程
// env,子进程跨轮复用时 env 不重建,所以必须整段会话稳定且永不过期 —— 否则下一轮
// 复用的子进程手里的 token 失效,PostToolUse hook 撞 401、工具跑完之后的目录报不上来。
// Gateway 不可用 / URL 为空时返回空串,调用方按"不签"处理。
//
// providerKey 是本轮解析出来的供应商(wire 的 effectiveProviderKey 自解、必要时已回退):
// 首轮按它签发,之后每轮把既有 token 的路由目标对齐到它 —— 桌面端换供应商后,同一个
// token 字符串继续有效,只是上游变了(决策 3/12)。签一次 / 改道 / 撤销的实现在
// agentruntime.SessionTokenCache,与桌面共用;这里只保留 daemon 自己的可用性判据
// (URL 为空 = 不签)。
func (h *RuntimeHandlers) ensureSessionToken(
	ctx context.Context, sid int64, be *engine_profile_entity.Backend, providerKey, modelKey string,
) (string, string, error) {
	if h.deps.Gateway == nil {
		return "", "", nil
	}
	url := h.deps.Gateway.URL()
	if url == "" {
		return "", "", nil
	}
	tok, err := h.sessionTokens.EnsureToken(ctx, sid, be, providerKey, modelKey)
	if err != nil {
		return "", "", err
	}
	return url, tok, nil
}

// DesktopCtlSession 是桌面端经 runtime.run 交给本会话的 agrctl 会话凭证(spec
// 2026-09-22「桌面端派发到 agentred 的会话」)。
type DesktopCtlSession struct {
	// DesktopSessionID 是 Token 绑定的那条桌面端本地会话 id。
	DesktopSessionID int64
	// Token 是桌面端签的会话级 token。密钥:永远不进日志。
	Token string
}

func (h *RuntimeHandlers) lookupSession(sid int64) *runtimeSession {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[sid]
}

func (h *RuntimeHandlers) isCurrent(sid int64, owner *runtimeSession) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[sid] == owner
}

// continuesPiGeneration 报这次 runtime.run 是不是在推进一个**已经登记**的 Pi
// generation(prepare / start):它们属于同一轮,不是新的一轮。Adopt 的占位行背后
// 没有任何一轮,不算。
func (h *RuntimeHandlers) continuesPiGeneration(sid int64, be *engine_profile_entity.Backend, rt agentruntime.Runtime) bool {
	if !be.IsPiAgent() {
		return false
	}
	if _, ok := rt.(piagentrt.RunPreparer); !ok {
		return false
	}
	owner := h.lookupSession(sid)
	// 没有 generation ctx 的 Pi 属主是 agentred 自己补发的那一轮,不是客户端在驱动的
	// generation。
	return owner != nil && !owner.adopted && owner.ctx != nil
}

// handOver 把会话表这一格从刚收尾的这一轮直接交给续跑的下一轮,交回前者此前是否还是
// 当前属主。
func (h *RuntimeHandlers) handOver(sid int64, from, to *runtimeSession) bool {
	h.mu.Lock()
	current := h.sessions[sid] == from
	h.sessions[sid] = to
	h.mu.Unlock()
	if from != nil && from.ctx == nil {
		from.signalTerminal()
	}
	return current
}

func (h *RuntimeHandlers) register(sid int64, row *runtimeSession) {
	h.mu.Lock()
	prev := h.sessions[sid]
	h.sessions[sid] = row
	h.mu.Unlock()
	if prev != nil && prev != row && prev.ctx == nil {
		prev.signalTerminal()
	}
}

func (h *RuntimeHandlers) registerPiIfAbsent(sid int64, row *runtimeSession) bool {
	claimed := false
	if h.deps.GenerationRegistry != nil {
		claimed = h.deps.GenerationRegistry.ClaimConnection(row.connection, sid, row.generationToken)
		if !claimed {
			return false
		}
	}

	h.mu.Lock()
	// 挡的是「真的有一轮在跑」;Adopt 留下的占位行背后没有任何一轮,直接顶掉它 ——
	// 顶掉之后会话依旧解得出(resolveSession 只看 backendType),而且解出来的是这一轮
	// 真正的属主。
	existing := h.sessions[sid]
	if h.closed || (existing != nil && !existing.adopted) {
		h.mu.Unlock()
		if claimed {
			h.releaseGeneration(sid, row)
		}
		return false
	}
	h.sessions[sid] = row
	h.mu.Unlock()
	return true
}

func (h *RuntimeHandlers) unregister(sid int64, owner *runtimeSession) bool {
	h.mu.Lock()
	current := h.sessions[sid] == owner
	if current {
		delete(h.sessions, sid)
	}
	h.mu.Unlock()
	// 释放**无条件**发生:内存表里的这一格可能已经被别人换掉(例如重连后的
	// runtime.session.attach 会 Adopt 同一条会话),但 generation 属主表里那份
	// 预约仍然记在这个 owner 名下。ReleaseConnection 按 (连接, token)
	// 精确匹配,重复调用与非属主调用都是 no-op。
	h.releaseGeneration(sid, owner)
	if owner != nil && owner.ctx == nil {
		owner.signalTerminal()
	}
	return current
}

func (h *RuntimeHandlers) releaseGeneration(sid int64, owner *runtimeSession) {
	if owner == nil || h.deps.GenerationRegistry == nil {
		return
	}
	h.deps.GenerationRegistry.ReleaseConnection(owner.connection, sid, owner.generationToken)
}

func (h *RuntimeHandlers) canDeliverPiEvent(sid int64, owner *runtimeSession) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[sid] == owner && !owner.disconnected && !owner.finalizing
}

func (h *RuntimeHandlers) claimPiTerminal(sid int64, owner *runtimeSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[sid] != owner || !owner.started || owner.disconnected ||
		owner.finalizing || owner.terminalClaimed {
		return false
	}
	owner.terminalClaimed = true
	owner.stop.enterHandover()
	return true
}

// beginPiHolderSettlement 把未能进入补发的 Pi 交棒 holder 从 sessions 挪进 settlingPi：
// 会话表槽位在落库 idle 前就已释放（避免紧跟 Finish 到来的新一轮撞上 holder），同时
// WaitActivePiGenerations 与并发 Abort 仍等到 settleSession 完成后由 completePiSettlement 唤醒。
func (h *RuntimeHandlers) beginPiHolderSettlement(sid int64, holder *runtimeSession) {
	if holder == nil {
		return
	}
	h.mu.Lock()
	if h.sessions[sid] == holder {
		delete(h.sessions, sid)
	}
	h.settlingPi[sid] = holder
	h.mu.Unlock()
}

// releasePiTurn 在终态可观察前先关闭 Pi 资源并归还会话表槽位与 GenerationRegistry 预约，
// 同时把 owner 留在 settlingPi 里，直到 completePiSettlement 在终态帧送出后唤醒等待中的 Abort。
func (h *RuntimeHandlers) releasePiTurn(ctx context.Context, sid int64, owner *runtimeSession) error {
	if owner == nil {
		return nil
	}
	h.mu.Lock()
	if owner.finalizing {
		h.mu.Unlock()
		return h.waitPiFinalization(ctx, owner)
	}
	owner.finalizing = true
	h.settlingPi[sid] = owner
	prepared := owner.prepared
	stop := owner.stop
	h.mu.Unlock()

	liveTurnStops.close(sid, stop)
	if owner.cancel != nil {
		owner.cancel()
	}
	closeErr := owner.closePrepared(ctx, prepared)
	h.unregister(sid, owner)
	return closeErr
}

func (h *RuntimeHandlers) completePiSettlement(sid int64, owner *runtimeSession, closeErr error) {
	if owner == nil {
		return
	}
	h.mu.Lock()
	if h.settlingPi[sid] == owner {
		delete(h.settlingPi, sid)
	}
	owner.finalErr = closeErr
	stop := owner.stop
	h.mu.Unlock()
	owner.signalTerminal()
	stop.signalHandoverDone(agentruntime.AbortOutcome{}, closeErr)
}

func (h *RuntimeHandlers) finalizePiGeneration(ctx context.Context, sid int64, owner *runtimeSession) error {
	if owner == nil {
		return nil
	}
	h.mu.Lock()
	if owner.finalizing {
		h.mu.Unlock()
		return h.waitPiFinalization(ctx, owner)
	}
	owner.finalizing = true
	prepared := owner.prepared
	stop := owner.stop
	h.mu.Unlock()

	liveTurnStops.close(sid, stop)
	if owner.cancel != nil {
		owner.cancel()
	}
	closeErr := owner.closePrepared(ctx, prepared)
	// 没开起来的一轮收下的插话不会再送达。会话已经交给下一轮时(补发)它们归下一轮。
	if h.isCurrent(sid, owner) && agentruntime.AdmitTurn() == nil && h.queue.table.Queued(sid) {
		h.abandonQueued(context.WithoutCancel(ctx), h.lookupRuntimeByType(owner.backendType), h.queue.conversationOf(sid), sid)
	}
	h.unregister(sid, owner)
	h.mu.Lock()
	owner.finalErr = closeErr
	h.mu.Unlock()
	owner.signalTerminal()
	stop.signalHandoverDone(agentruntime.AbortOutcome{}, closeErr)
	return closeErr
}

func (s *runtimeSession) closePrepared(ctx context.Context, prepared piagentrt.PreparedRun) error {
	if s == nil || prepared == nil {
		return nil
	}
	s.closePreparedOnce.Do(func() {
		closeBase := ctx
		if closeBase == nil || closeBase.Err() != nil {
			closeBase = context.Background()
		}
		closeCtx, cancel := context.WithTimeout(closeBase, runtimeConnectionCleanupTimeout)
		s.closePreparedErr = prepared.Close(closeCtx)
		cancel()
	})
	return s.closePreparedErr
}

func waitTurnStopHandover(ctx context.Context, stop *turnStop) (agentruntime.AbortOutcome, error) {
	done := stop.handoverDoneChan()
	if done == nil {
		return agentruntime.AbortOutcome{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(runtimePiTerminalWaitTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return stop.handoverOutcome, stop.handoverErr
	case <-ctx.Done():
		return agentruntime.AbortOutcome{}, ctx.Err()
	case <-timer.C:
		return agentruntime.AbortOutcome{}, context.DeadlineExceeded
	}
}

func (h *RuntimeHandlers) waitPiFinalization(ctx context.Context, owner *runtimeSession) error {
	h.callPiHook(func(hooks *piHandoverHooks) func() { return hooks.beforeFinalizationWait })
	if owner == nil || owner.terminalDone == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(runtimePiTerminalWaitTimeout)
	defer timer.Stop()
	select {
	case <-owner.terminalDone:
		return h.piFinalError(owner)
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

func (h *RuntimeHandlers) piFinalError(owner *runtimeSession) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return owner.finalErr
}

func (s *runtimeSession) signalTerminal() {
	if s == nil || s.terminalDone == nil {
		return
	}
	s.terminalOnce.Do(func() { close(s.terminalDone) })
}

// decodeHistory turns wire HistoryMessage frames back into the agentruntime
// HistoryMessage shape (typed blocks via blocks.DecodeAll).
func decodeHistory(in []wire.HistoryMessageWire) ([]agentruntime.HistoryMessage, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]agentruntime.HistoryMessage, 0, len(in))
	for _, m := range in {
		bs, err := blocks.DecodeAll(m.Blocks)
		if err != nil {
			return nil, err
		}
		out = append(out, agentruntime.HistoryMessage{Role: m.Role, Blocks: bs})
	}
	return out, nil
}

func decodeUserBlocks(in []blocks.StoredBlock) ([]blocks.ContentBlock, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out, err := blocks.DecodeAll(in)
	if err != nil {
		return nil, err
	}
	// 总量兜底:客户端那一侧拦过一道,但宿主不能信客户端。撞破链路读上限的后果不是
	// 这一次请求失败,是整条物理连接被拆掉、这台机器上所有会话一起重连,所以闸门落在
	// 参数解出来之后、这一轮真的开跑之前。拒的是整轮,不截断附件(理由见该函数注释)。
	if err := transcript.CheckAttachmentBudget(out); err != nil {
		return nil, err
	}
	return out, nil
}

// enabledPluginsForDaemon 把 Claude Code 的 Agentre 技能包默认启用规则叠加到本轮覆盖上，
// 让控制台发起、未带 EnabledPlugins 的会话也能自动启用该包，同时尊重成员显式关闭。
func enabledPluginsForDaemon(bt engine_profile_entity.BackendType, requested map[string]bool) map[string]bool {
	if bt == engine_profile_entity.TypeClaudeCode {
		return ctlskill.ApplyDefaultEnabledPlugins(requested)
	}
	return requested
}
