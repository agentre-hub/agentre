package chat_svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/ipc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
)

// turnRun 承载 runTurn 一轮执行期间的全部可变状态:attachRuntime / initSegment /
// consumeEvents / finalize 依次跑。
type turnRun struct {
	svc *chatSvc

	sess         *chat_entity.Session
	a            *agent_entity.Agent
	be           *engine_profile_entity.Backend
	prov         *llm_provider_entity.LLMProvider
	userMsg      *chat_entity.Message
	assistantMsg *chat_entity.Message
	stream       string
	compact      bool
	extras       turnExtras

	runner agentruntime.Runtime
	events <-chan agentruntime.Event
	// previews 是远端执行那一路的**预览帧**流(见 preview_stream.go)。非 nil 时这一轮
	// 分工:预览帧负责呈现,events 上的持久帧负责转录。本机 runtime 上它是 nil,
	// events 一条流两件事都干,与今天逐字一致。
	previews <-chan agentruntime.Event
	// live 是这一轮所在的流的登记:快照请求从它进来,见 live_snapshot.go。
	live   *liveStream
	result *agentruntime.RunResult
	req    agentruntime.RunRequest
	// releaseProcess 撤销这一轮对跑它的进程的那份消费登记(见 watchProcessExit):这一轮
	// 收尾之后,进程退出时的任务收尾才能进行。attachRuntime 填,runTurn 收尾后调。
	releaseProcess func()

	acc *turn.Accumulator
	// previewAcc 是预览帧用完即弃的累加器:呈现要的那点上下文攒在它里面,它不落库。
	previewAcc *turn.Accumulator
	// durableCtx 是持久帧那一路自己的轮上下文。持久帧只累积、不产生宿主副作用 ——
	// 待决策的登记、计时、前端流都归实时那一路(它在这条会话上先发生过一次),
	// 拿同一个 turnCtx 再走一遍会把已经答完的待决策重新挂回去。
	durableCtx *turn.TurnContext
	// cards 持久帧那一路的子代理卡帧路由,见 durableCards。
	cards         *durableCards
	streamStopErr error
	segmentStart  time.Time
	dispEmit      *dispatcherEmitter
	turnCtx       *turn.TurnContext
	// usage 把这一轮花掉的 token 记进账本,attachRuntime 填。
	usage *turnUsage
	// pendingSteers 已被 backend 消费、但分段还没落地的 steer。见 flushPendingSteers。
	pendingSteers []agentruntime.ConsumedSteer
	// userRow 持久帧里最近那条用户消息,它的图片单独到。见 attachDurableImage。
	userRow durableUserRow
	// engine 非 nil 时这一轮是引擎为排队消息自己开的(见 queued_turn.go):它已经在跑,没有请求发出去。
	engine *queuedTurn
	// openingClosed 这一轮已经断开过:之后送达的不再属于开头那一行。
	openingClosed bool

	// mu 串起事件循环与工具审批那条 goroutine(工具 MCP handler 经 BeginToolApproval /
	// FinishToolApproval 进来):两边都往本轮的累加器与 assistant 消息里写、都 checkpoint。
	// 事件循环逐条事件持有它,审批只在这一轮收口(closeApprovals)之前能拿到它改转录。
	mu sync.Mutex
	// approvals 本轮登记的审批卡;transcriptClosed 之后不再登记、不再改写。都由 mu 守。
	approvals []*turnApproval
	// approvalDone 在 closeApprovals 收口时关闭（由 mu 守，惰性创建），唤醒仍在等审批的插件调用。
	approvalDone chan struct{}
	// transcriptClosed 这一轮已收口(closeApprovals):此后转录归 finalize,事件循环之外的
	// 写入方(审批卡、agrctl send 绑定的卡)都不再碰这一轮的累加器。由 mu 守。
	transcriptClosed bool
	// ctlSends 还没解析的 agrctl send 绑定:send 已到,发出它的 shell 调用还没登记进这一轮
	// (ctl_subagent.go)。每登记一个外层调用重新匹配一次,收口时一律放弃。由 mu 守。
	ctlSends []*ctlSendPendingBind
	// persisted 在 finalize 把这一轮的 assistant 整条落库之后关闭(由 mu 守,惰性创建)。
	// 收口(transcriptClosed)到落库之间,别处对这条消息的定向写入会被收尾那一发整条覆盖
	// 掉;父轮结束后还要往原消息里写的(agrctl send 绑定的卡,ctl_subagent.go)等它再写。
	persisted chan struct{}
	// ended 在这一轮收完尾(落库、会话状态、后台卡登记都写下)之后关闭(由 mu 守,惰性创建),
	// 见 markOver。
	ended     chan struct{}
	endedOnce sync.Once
}

// over 交回「这一轮已收完尾」的信号。
func (t *turnRun) over() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.overLocked()
}

// markOver 发出 over,可重复调用。自动接续的下一轮在这一轮的收尾里跑,所以要在它开始之前调,
// 不能只靠 runTurn 返回。
func (t *turnRun) markOver() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endedOnce.Do(func() { close(t.overLocked()) })
}

func (t *turnRun) overLocked() chan struct{} {
	if t.ended == nil {
		t.ended = make(chan struct{})
	}
	return t.ended
}

// eventOrigin 返回当前轮次的插件事件归属（线程安全）。
func (t *turnRun) eventOrigin() *pluginevents.Origin {
	t.mu.Lock()
	defer t.mu.Unlock()
	return clonePluginOrigin(t.extras.eventOrigin)
}

// persistedSignal 交回「这一轮的 assistant 已整条落库」的信号,见 turnRun.persisted。
func (t *turnRun) persistedSignal() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.persistedLocked()
}

// finalSaveOf 交回这一轮收尾整条落库的信号,仅当 messageID 是这一轮此刻那一行 assistant
// (收尾只整条保存这一行);否则为 nil。
func (t *turnRun) finalSaveOf(messageID int64) <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.assistantMsg == nil || t.assistantMsg.ID != messageID {
		return nil
	}
	return t.persistedLocked()
}

// finalSaveOfCall 同 finalSaveOf,按工具调用问:仅当这一轮此刻那一行里发起过 toolCallID
// 时交回信号。卡片还没落库、查不到它在哪条消息时用。
func (t *turnRun) finalSaveOfCall(toolCallID string) <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.acc.HasToolUse(toolCallID) {
		return nil
	}
	return t.persistedLocked()
}

// markPersisted 由 finalize 在收尾那一发落库之后调用一次。
func (t *turnRun) markPersisted() {
	t.mu.Lock()
	defer t.mu.Unlock()
	close(t.persistedLocked())
}

// persistedLocked 惰性建出 persisted。调用方持有 mu。
func (t *turnRun) persistedLocked() chan struct{} {
	if t.persisted == nil {
		t.persisted = make(chan struct{})
	}
	return t.persisted
}

// processID 是跑这一轮的本机 agent 进程;runner 不报时为 0。
func (t *turnRun) processID() agentruntime.ProcessID {
	if t.engine != nil {
		return t.engine.at.ProcessID
	}
	if t.result == nil {
		return 0
	}
	return t.result.ProcessID
}

// attachRuntime 落 runner-start 侧效果:回吐 provider session id、按 runtime 能力
// 惰性起自主续轮 / 后台 subagent 活动 watcher、把实际下发的 permission mode 落库。
func (t *turnRun) attachRuntime(ctx context.Context) {
	if t.engine != nil {
		// 进程早就在跑,它的 watcher 都在;result 要到事件流关闭才可读。
		t.usage = t.svc.processTurnUsage(t.sess, t.be, t.processID(), nil)
		t.svc.observeHostedQueue(t.sess.ID, t.runner)
		t.svc.observeBackgroundWork(t.sess.ID, t.runner)
		return
	}
	t.usage = t.svc.userTurnUsage(t.sess, t.be, t.processID(), t.req)
	// 派生轮(分支首轮)在 runner 起步时 result 里还是**源**会话 id —— claudecode 的
	// `--resume` 用的就是它,派生出来的新 id 要等帧流走完才回来。在这里把它落成这一轮的
	// provider 会话,分支就会指着原对话的 CLI 会话,两个对话从此共用一个会话。派生轮只由
	// 收尾处认领(见 claimForkedSession),这里一律不写。
	if !t.req.ForkSession && t.result != nil && (t.be.IsClaudeCode() || t.be.IsCodex() || t.be.IsPiAgent()) {
		t.svc.persistProviderSessionID(ctx, t.sess, t.result.ProviderSessionID, "runner-start")
	}
	// 跑这一轮的本机进程退出时,收尾它仍拥有的任务卡;这一轮与下面起的 watcher 都处理完
	// 才收。必须先于 watcher 登记:watcher 的那份消费挂在这里建出的条目上。
	t.watchProcessExit()
	t.svc.observeHostedQueue(t.sess.ID, t.runner)
	t.svc.observeBackgroundWork(t.sess.ID, t.runner)
	t.svc.followSubagentCards(t.sess.ID, t.runner)
	// runtime 若支持「自主续轮」(claudecode / remote claudecode 在 run_in_background
	// 任务完成后**自主**跑一轮),惰性起每会话 watcher 把它落成纯 assistant 轮。session
	// 已在 Run 内 spawn,此刻订阅 AutonomousTurns 才能拿到该会话的 channel;按会话 + 进程
	// 去重,重复调用幂等。watcher 在子进程 evict / CloseSession(channel close)时自行退出。
	if src, ok := t.runner.(agentruntime.AutonomousTurnSource); ok {
		t.svc.startAutonomousWatcher(t.sess.ID, t.processID(), t.be, src)
	}
	if src, ok := t.runner.(agentruntime.SessionHintsSource); ok && t.sess.Purpose == "" {
		t.svc.startSessionHintsWatcher(t.sess.ID, t.processID(), src)
	}
	// runtime 若支持「后台 subagent 内部活动流」(本地 claudecode 在
	// run_in_background subagent 空闲态产出内部工具调用),惰性起每进程 watcher 把每轮活动
	// 嵌套渲染回发起卡并跨消息落库。按会话 + 进程去重,channel close 时自行退出。
	// codex 也走这里,但只交子线程的用量。agentred 上执行的会话不走:那边自己订阅。
	if src, ok := t.runner.(agentruntime.SubagentActivitySource); ok {
		t.svc.startSubagentActivityWatcher(t.sess.ID, t.processID(), t.be, src, t.usage.attribution)
	}
	// runtime spawn 新 CLI 子进程时把实际下发的 --permission-mode 同步回吐到
	// result.LaunchPermissionMode(claudecode 专用,其它 runtime 留空);这里把
	// 它落库到 session.PermissionModeAtLaunch。历史上由 runtime 直接 chat_repo
	// 写,导致 agentred daemon 进程 nil panic,搬到此处后 runtime 不再反向依
	// 赖 repository。值与库内一致时跳过,避免每轮多一次 UPDATE。
	if t.result != nil && t.result.LaunchPermissionMode != "" &&
		t.result.LaunchPermissionMode != t.sess.PermissionModeAtLaunch {
		t.sess.PermissionModeAtLaunch = t.result.LaunchPermissionMode
		if perr := chat_repo.Session().UpdatePermissionModeAtLaunch(
			ctx, t.sess.ID, t.result.LaunchPermissionMode); perr != nil {
			logger.Ctx(ctx).Warn("chat_svc: persist permission_mode_at_launch failed",
				zap.Int64("sessionId", t.sess.ID),
				zap.String("mode", t.result.LaunchPermissionMode),
				zap.Error(perr))
		}
	}
}

// watchProcessExit 把这一轮登记成跑它的进程的一份消费(见 chatSvc.watchProcessExit),等的流是
// 这一轮的 runner 交给宿主的那几类。runner 不报进程时什么都不做。
func (t *turnRun) watchProcessExit() {
	if t.result == nil || t.result.ProcessExit == nil {
		return
	}
	streams := []agentruntime.ProcessStream{agentruntime.ProcessStreamTurns}
	if _, ok := t.runner.(agentruntime.AutonomousTurnSource); ok {
		streams = append(streams, agentruntime.ProcessStreamAutonomousTurns)
	}
	if _, ok := t.runner.(agentruntime.SubagentActivitySource); ok {
		streams = append(streams, agentruntime.ProcessStreamSubagentActivity)
	}
	t.releaseProcess = t.svc.watchProcessExit(t.sess.ID, t.result.ProcessExit, streams...)
}

// releaseProcessHold 撤销 watchProcessExit 的登记;没登记过时什么都不做。
func (t *turnRun) releaseProcessHold() {
	if t.releaseProcess != nil {
		t.releaseProcess()
	}
}

// initSegment 初始化本轮第一个 assistant 分段的计时口径与轮上下文。累加器不在这里建:
// 它随 turnRun 一起建好,这一轮登记之后打进来的审批卡已经写在里面了。
func (t *turnRun) initSegment(startedAt time.Time) {
	t.segmentStart = startedAt
	t.dispEmit = &dispatcherEmitter{svc: t.svc}
	t.turnCtx = t.svc.newTurnContext(t.assistantMsg, t.sess, t.stream, t.be.Type, t.processID())
}

// flushPendingSteers 把 pendingSteers 落成「收口当前 assistant + 插 user 行 +
// 开新 assistant」,并整体切换 assistantMsg/acc/segmentStart/turnCtx 这四个字段。
func (t *turnRun) flushPendingSteers(ctx context.Context) {
	if len(t.pendingSteers) == 0 {
		return
	}
	steers := t.pendingSteers
	t.pendingSteers = nil
	if steerEventOrigin := t.svc.queuedEventOrigin(t.sess.ID, steers); steerEventOrigin != nil {
		// 中途由聊天插件插话：让本轮后续的等待与收尾事件归属到该插件与发话人。
		t.extras.eventOrigin = steerEventOrigin
	}
	if t.joinsOpening(ctx, steers) || t.precedesReply(ctx, steers) {
		return
	}
	t.openingClosed = true
	nextAssistant, payload, perr := t.svc.persistConsumedSteers(
		ctx, t.sess, t.be, t.assistantMsg, t.acc, t.segmentStart,
		t.assistantMsg.Model, steers, t.turnCtx,
	)
	if perr != nil {
		logger.Ctx(ctx).Warn("chat_svc: streamStopErr set by persistConsumedSteers",
			zap.Int64("sessionId", t.sess.ID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.Error(perr))
		t.streamStopErr = perr
		t.svc.steersNotWritten(t.sess.ID, steers)
		return
	}
	if nextAssistant != nil && payload != nil {
		t.assistantMsg = nextAssistant
		t.acc = turn.New()
		// 呈现那一路也从这个分段起重新攒:两只累加器都是「这一段」的状态。
		t.previewAcc = nil
		t.segmentStart = time.Now()
		t.turnCtx = t.svc.newTurnContext(t.assistantMsg, t.sess, t.stream, t.be.Type, t.processID())
		t.live.moveTo(t.assistantMsg.ID)
		t.userRow.landed(payload)
		t.svc.emitter.Emit(ctx, t.stream, *payload)
	}
}

// joinsOpening 把引擎开口之前就报告读走的插话接到开头那一行。交回 false 时照常断开。
func (t *turnRun) joinsOpening(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	if t.engine == nil || t.userMsg == nil || t.openingClosed || !t.acc.Empty() {
		return false
	}
	if err := t.svc.joinOpening(ctx, t.sess, t.be, t.stream, t.userMsg, t.assistantMsg, steers); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.joinsOpening: persist failed; delivered messages start their own segment",
			zap.Int64("sessionId", t.sess.ID), zap.Int64("userMsgId", t.userMsg.ID), zap.Error(err))
		return false
	}
	t.userRow = durableUserRow{claimed: t.userRow.claimed, messageID: t.userMsg.ID, msg: t.userMsg}
	// 界面收到这一行会把在流的内容清空,而远端的预览可能已经先开口。
	if t.previewAcc != nil && !t.previewAcc.Empty() {
		t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc)
	}
	return true
}

// precedesReply 在当前这条回复还没开口时把插话排到它前面(见 chatSvc.precedeReply)。交回 false 时
// 照常断开。
func (t *turnRun) precedesReply(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	if !t.acc.Empty() {
		return false
	}
	payload, err := t.svc.precedeReply(ctx, t.sess, t.be, t.assistantMsg, steers)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.precedesReply: persist failed; delivered messages follow an empty reply",
			zap.Int64("sessionId", t.sess.ID), zap.Int64("assistantMsgId", t.assistantMsg.ID), zap.Error(err))
		return false
	}
	t.openingClosed = true
	if payload == nil {
		return true
	}
	t.userRow.landed(payload)
	t.svc.emitter.Emit(ctx, t.stream, *payload)
	// 界面收到这一发会把在流的内容清空,而远端的预览可能已经先开口。
	if t.previewAcc != nil && !t.previewAcc.Empty() {
		t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc)
	}
	return true
}

// takeTrailingSteers 取走到收口都没断开的插话:后面再没有内容,由收尾记在收口的回复之后
// (persistTrailingSteers)。
func (t *turnRun) takeTrailingSteers(ctx context.Context) []agentruntime.ConsumedSteer {
	t.mu.Lock()
	defer t.mu.Unlock()
	steers := t.pendingSteers
	t.pendingSteers = nil
	if origin := t.svc.queuedEventOrigin(t.sess.ID, steers); origin != nil {
		t.extras.eventOrigin = origin
	}
	if len(steers) > 0 && (t.joinsOpening(ctx, steers) || t.precedesReply(ctx, steers)) {
		return nil
	}
	return steers
}

// steerIdle 见包级 steerIdle。
func (t *turnRun) steerIdle() <-chan time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return steerIdle(t.pendingSteers, t.acc)
}

// splitBefore 在 ev 落进累加器之前把攒着的插话断开:晚一步,这一帧的内容就会记进本该收口的
// 旧 assistant。看的是落库的那只累加器,预览帧到来时也一样。
func (t *turnRun) splitBefore(ctx context.Context, ev agentruntime.Event) {
	if len(t.pendingSteers) > 0 && transcript.SplitsBefore(ev, t.acc.HasOpenToolUse()) {
		t.flushPendingSteers(ctx)
	}
}

// consumeEvents 消费本轮的事件流直到 runner 那条 channel 关闭。
//
// 远端执行那一路是**两级帧**(规格 2026-09-05「两级帧与补齐」):预览帧只用于即时
// 呈现、不进转录,持久帧是转录与游标的唯一来源。两条流在这一个 goroutine 上消费 ——
// handler 会动 turnCtx 与前端流,两个 goroutine 同时进去就是一场数据竞争。
func (t *turnRun) consumeEvents(ctx context.Context) {
	// 这一轮的事件读完,剩下的是等引擎开下一轮的时间。
	defer t.extras.seat.Over()
	if t.engine != nil {
		for _, ev := range t.engine.early {
			if !t.usage.take(ctx, ev) {
				t.locked(func() { t.applyDurable(ctx, ev) })
			}
		}
	}
	if t.previews == nil {
		// 本机 runtime:没有两级帧,一条流既呈现也落库。
		for {
			select {
			case ev, ok := <-t.events:
				if !ok {
					return
				}
				t.locked(func() { t.applyLive(ctx, ev, false) })
			case <-t.steerIdle():
				t.locked(func() { t.flushPendingSteers(ctx) })
			case <-t.live.requests():
				t.locked(func() { t.emitLiveSnapshot(ctx) })
			}
		}
	}
	for {
		select {
		case ev, ok := <-t.events:
			if !ok {
				// 轮结束。预览与终态帧走同一条读循环、同一个顺序,所以此刻缓冲里
				// 剩下的都是这一轮的,呈现完再收尾。
				t.locked(func() { t.drainPreviews(ctx) })
				return
			}
			t.locked(func() { t.applyDurable(ctx, ev) })
		case preview := <-t.previews:
			t.locked(func() { t.applyPreview(ctx, preview) })
		case <-t.steerIdle():
			t.locked(func() { t.flushPendingSteers(ctx) })
		case <-t.live.requests():
			t.locked(func() { t.emitLiveSnapshot(ctx) })
		}
	}
}

// locked 在 mu 下处理一条事件,见 turnRun.mu。
func (t *turnRun) locked(fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fn()
}

// applyDurable 把一条持久帧累积进本轮转录,并在定稿时刻 checkpoint 一次。
//
// 它**只累积**:呈现、待决策登记、计时都归预览那一路 —— 同一段内容在这条会话上已经
// 实时发生过一次,持久帧是它落库之后的那一份事实,再走一遍宿主副作用就是把已经答完的
// 待决策重新挂回去、把一段话在前端印两遍。
func (t *turnRun) applyDurable(ctx context.Context, ev agentruntime.Event) {
	if ev == nil {
		return
	}
	t.extras.seat.Progress()
	// 宿主分段之后发来的那一行用户消息(持久帧投影)。它只到得了这条流 —— 插话在
	// 实时那一路是**预览帧**(不进转录),宿主落库、取号之后才作为持久帧回来,所以
	// 认领必须发生在这里而不是 applyLive(自主续轮那一路同样在 applyDurable 认领)。
	//
	// 判据是**来源标识**:本轮自己那条提问不带来源(宿主的 StartTurn 不盖),插话
	// 那一行必带(daemon 的 Steer handler 无条件记下提交方)。游标闸门不成立时自己
	// 那条提问会照常送达 —— 无条件分段就凭空多出一行提问。不做内容比对:
	// 2026-09-07 决策 1 的 Rejected A 拒的正是那条路。
	if image, ok := transcript.DurableAttachment(ev); ok {
		t.svc.attachDurableImage(ctx, t.sess, t.stream, t.assistantMsg, t.pendingSteers, t.userRow, image)
		return
	}
	if t.cards == nil {
		t.cards = t.svc.newDurableCards(t.sess, t.stream, t)
	}
	// 更早那条消息里的卡片改写随时可能插进来:它不是这一轮的内容,既不断开插话,也不隔开
	// 一条消息与它随后到的图片。
	if earlierCardOf(t.acc, ev) != "" && t.cards.restore(ctx, t.acc, ev) {
		t.svc.observeToolEvent(ctx, t.sess.ID, ev)
		return
	}
	t.userRow = durableUserRow{}
	if steer, ok := transcript.DurableUserMessage(ev); ok {
		if steer.SourcePeer != "" || t.engine != nil {
			t.svc.settleDurable(ctx, t.sess.ID, t.stream, steer)
			t.userRow.claimed = true
			t.pendingSteers = append(t.pendingSteers, steer)
		}
		return
	}
	t.splitBefore(ctx, ev)
	if t.durableCtx == nil {
		t.durableCtx = &turn.TurnContext{Waits: turn.NewWaitTracker()}
	}
	// 远端那一路的位置信号以持久帧为准(预览帧可能被丢)。
	t.svc.observeToolEvent(ctx, t.sess.ID, ev)
	if t.cards.restore(ctx, t.acc, ev) {
		return
	}
	if err := t.svc.dispatcher.Apply(ctx, ev, t.acc, discardEmitter{}, t.durableCtx); err != nil {
		logger.Ctx(ctx).Warn("chat dispatcher Apply failed",
			zap.String("eventType", fmt.Sprintf("%T", ev)),
			zap.Error(err))
	}
	if shouldCheckpointAssistantAfterEvent(ev) {
		t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	}
}

// liveAcc 交回呈现这一路此刻该往里写的累加器。分段落地会把它整只换掉,所以每次现取。
func (t *turnRun) liveAcc(preview bool) *turn.Accumulator {
	if !preview {
		return t.acc
	}
	if t.previewAcc == nil {
		t.previewAcc = turn.New()
	}
	return t.previewAcc
}

// drainPreviews 把此刻还没呈现的预览帧呈现完。
func (t *turnRun) drainPreviews(ctx context.Context) {
	for {
		select {
		case preview := <-t.previews:
			t.applyPreview(ctx, preview)
		default:
			return
		}
	}
}

// applyLive 呈现一条实时事件:对端扇出、流式错误与分段这些**宿主副作用**都在这里,
// 内容则累积进 acc。
//
// 两处调用只差 acc 与要不要落库:
//
//   - 本机 runtime(preview=false):acc 就是本轮转录,呈现与落库是同一条流;
//   - 远端执行(preview=true):这条流是**预览帧**,只负责呈现,累积进用完即弃的那只
//     —— 落库归 events 上的持久帧(applyDurable),规格「两级帧与补齐」。
//
// 累加器每次现取(liveAcc):分段落地会把它整只换掉,拿一只在函数入口取好的旧引用
// 往下写,分段之后的内容就全落回收口了的那条消息里。
func (t *turnRun) applyLive(ctx context.Context, ev agentruntime.Event, preview bool) {
	if !preview {
		t.extras.seat.Progress()
	}
	if t.usage.take(ctx, ev) {
		return
	}
	// Peer fanout observes the original canonical event before local reduction;
	// it never replaces the desktop emitter or dispatcher.
	t.svc.publishPeerEvent(t.sess.ID, ev)
	t.svc.observeRuntimePendingEvent(ctx, t.sess, t.a, t.extras.eventOrigin, ev)
	// 这一轮若是某次 `agrctl send --wait` 建出的子会话,同一份原始事件交给父转录里的
	// 子代理卡(ctl_subagent.go)。只入队、不等父轮的锁。
	t.svc.mirrorCtlSendChild(t.sess.ID, t.assistantMsg.Model, ev)
	// 工具事件一到就更新 AI 当前位置并认领(轮次进行中生效)。预览帧只管呈现,位置归
	// 同一帧的持久那一份(applyDurable)。
	if !preview {
		t.svc.observeToolEvent(ctx, t.sess.ID, ev)
	}
	if t.streamStopErr != nil {
		if eventShowsProgressAfterError(ev) {
			fields := make([]zap.Field, 0, 6)
			fields = append(fields,
				zap.Int64("sessionId", t.sess.ID),
				zap.Int64("assistantMsgId", t.assistantMsg.ID),
				zap.String("clearedBy", fmt.Sprintf("%T", ev)),
			)
			fields = append(fields, chatRuntimeErrorLogFields(t.streamStopErr)...)
			logger.Ctx(ctx).Info("chat_svc.runTurn: stream error cleared by progress event", fields...)
			t.streamStopErr = nil
		} else {
			return
		}
	}
	// SteerConsumed + ErrorEvent 不走 dispatcher:
	//   - SteerConsumed:turn-segmentation 紧耦合 assistantMsg/segmentStart/acc/turnCtx
	//     的整体切换,handler 接口表达不了这 4 个字段的同步替换。
	//   - ErrorEvent:旧路径只设 streamStopErr,真正的 StreamError emit 在 finalize
	//     阶段(带 ChatMessage 完整快照);ErrorHandler 单独 emit 会与 finalize 重复
	//     且缺 Message 字段。
	switch e := ev.(type) {
	case agentruntime.SteerConsumed:
		t.svc.settleSteers(t.sess.ID, e.Steers)
		// 两级帧:预览帧**只驱动呈现**(规格 2026-09-05)。远端那一路的插话由宿主
		// 落进转录、取号,再作为持久帧回来 —— 在这里落库会把同一段写两遍
		// (spec 2026-09-07-host-transcript-user-input 决策 2)。chip 仍在这一刻清掉:
		// 它是呈现,不是转录。
		if preview {
			if steerEventOrigin := t.svc.queuedEventOrigin(t.sess.ID, e.Steers); steerEventOrigin != nil {
				t.extras.eventOrigin = steerEventOrigin
			}
			t.previewAcc = nil
			t.svc.emitter.Emit(ctx, t.stream, ChatStreamEvent{
				Kind: StreamSteerConsumed, QueuedIDs: consumedSteerIDs(e.Steers),
			})
			t.svc.takeSteers(t.sess.ID, e.Steers)
			return
		}
		// 先攒着,后面有内容了再分段,见 transcript.SplitsBefore。
		t.pendingSteers = append(t.pendingSteers, e.Steers...)
		return
	case agentruntime.ErrorEvent:
		if e.Err != nil {
			fields := make([]zap.Field, 0, 6)
			fields = append(fields,
				zap.Int64("sessionId", t.sess.ID),
				zap.Int64("assistantMsgId", t.assistantMsg.ID),
				zap.String("stream", t.stream),
			)
			fields = append(fields, chatRuntimeErrorLogFields(e.Err)...)
			logger.Ctx(ctx).Warn("chat_svc.runTurn: ErrorEvent intercepted", fields...)
			t.streamStopErr = e.Err
		}
		return
	}
	t.splitBefore(ctx, ev)
	if t.svc.takeContextWindow(ctx, t.sess, t.be, t.stream, ev) {
		return
	}
	if err := t.svc.dispatcher.Apply(ctx, ev, t.liveAcc(preview), t.dispEmit, t.turnCtx); err != nil {
		logger.Ctx(ctx).Warn("chat dispatcher Apply failed",
			zap.String("eventType", fmt.Sprintf("%T", ev)),
			zap.Error(err))
	}
	// 外层调用刚登记进本轮转录:早到的 agrctl send 也许等的就是它(Codex 的命令在 send
	// 到达之后才登记)。远端那一路的绑定归 agentred,这里不挂待定绑定。
	if call, ok := ev.(agentruntime.ToolCall); ok && !preview && call.ParentToolCallID == "" {
		t.resolveCtlSends(ctx)
	}
	if !preview && shouldCheckpointAssistantAfterEvent(ev) {
		t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	}
}

// finalize 收尾本轮:落地残留分段、结算 usage / anchor / 状态,分派终态事件,
// 并在有残留 steer 时递归跑自动接续轮。
func (t *turnRun) finalize(ctx context.Context) {
	// 先关上审批:之后没有别的 goroutine 再碰本轮转录,仍挂起的卡原地标 expired,
	// 随下面的落库与 publishPeerTurnDone 出去(卡本来就在累加器里,不再另行追加)。
	t.closeApprovals(ctx)
	// 不会再有外层调用登记了:还在等自己那条 shell 调用的 agrctl send 不再绑定。
	t.abandonCtlSends(ctx)
	// 流结束时仍攒着的插话已经从 inbox drain 走了,不落就丢。
	trailing := t.takeTrailingSteers(context.WithoutCancel(ctx))
	t.turnCtx.ClearWaits()

	if t.req.CollaborationMode == ipc.ModePlan && !t.compact && t.acc.Empty() {
		t.acc.AddText("Plan mode completed without executable changes.")
	}
	// 为了马上发出排着的消息而停下的一轮,同样被中途截断。
	preempted := t.result != nil && t.result.Preempted
	if t.compact && t.streamStopErr == nil && !preempted && !hasCompactBoundaryBlock(t.acc.Snapshot()) {
		if err := t.svc.dispatcher.Apply(ctx, agentruntime.CompactBoundary{Trigger: "manual"}, t.acc, t.dispEmit, t.turnCtx); err != nil {
			logger.Ctx(ctx).Warn("chat compact fallback boundary failed", zap.Error(err))
		}
	}
	// abort flag 提前到这里取 —— 若已 abort,需要在落库之前收尾本轮没有结果的调用,以及仍 running
	// 的卡(前台的已停止;后台的见 SettleInterruptedTurnCards)。否则 CLI 被 interrupt 后没有
	// ToolResult / SubagentDone 到达,running 会被原样落 DB 让前端的卡永远 spin。
	_, aborted := t.svc.aborted.LoadAndDelete(t.sess.ID)
	aborted = aborted || stoppedElsewhere(t.result)
	if aborted || preempted {
		t.settleOpenCalls(context.WithoutCancel(ctx))
	}
	failed := t.streamStopErr != nil || (t.result != nil && t.result.StopErr != nil)
	t.svc.expireAbandonedRequests(context.WithoutCancel(ctx), t.sess, t.be, aborted || preempted || failed, t.acc, t.dispEmit, t.turnCtx)
	finalBlocks := t.acc.Finalize()
	if aborted || preempted {
		handlers.SettleInterruptedTurnCards(t.acc, finalBlocks)
	}

	t.assistantMsg.DurationMs = int(time.Since(t.segmentStart).Milliseconds())
	t.turnCtx.PauseGeneration()
	t.assistantMsg.FirstTokenMs = t.turnCtx.FirstTokenMs()
	// 终止原因的**唯一**翻译点:流里的 ErrorEvent 与 RunResult.StopErr 在这里汇合,只翻一次。
	// 落在 ErrorText / StreamError / TurnResult 的必须是翻过的那句话,否则分支源缺失
	// (ChatForkSourceGone)这类分类永远不成立。
	//
	// runtime 报了 StopErr 时以它为准:哨兵只走这一路(agentruntime/event_wire.go 的约定)——
	// agentred 上的一轮,ErrorEvent 过线只剩 .Error() 原文,带领域码的是终态帧里的 StopErr。
	// 拿流里那份去分类,远端的「会话不存在」就永远只剩英文。流里的错误只在 runtime 没报
	// StopErr 时顶上(含宿主本地的落库失败,见 flushPendingSteers)。
	rawStopErr := t.streamStopErr
	promotedFromResult := false
	if t.result != nil && t.result.StopErr != nil {
		rawStopErr, promotedFromResult = t.result.StopErr, t.streamStopErr == nil
	}
	stopErr := t.svc.mapTurnError(ctx, t.sess, t.be, rawStopErr)
	// 这一轮要续 / 派生的 provider 会话已不存在:runtime 照样会报回一个会话 id(纯 resume 时就是
	// 那个已不存在的 id),认领它等于把 mapTurnError 刚做的重置又撤回去,下一轮还是同一个报错。
	providerSessionGone := providerSessionNotFound(rawStopErr)
	if promotedFromResult {
		fields := make([]zap.Field, 0, 6)
		fields = append(fields,
			zap.Int64("sessionId", t.sess.ID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.String("stream", t.stream),
		)
		fields = append(fields, chatRuntimeErrorLogFields(stopErr)...)
		logger.Ctx(ctx).Warn("chat_svc.runTurn: stopErr promoted from RunResult.StopErr", fields...)
	}
	var anchorPersistErr error
	if t.result != nil {
		transcript.ApplyFinalUsage(t.assistantMsg, t.result.Usage, transcript.FinalUsage{KeepSummedOutput: true})
		// runner 上报的实际模型 id 覆盖创建时的占位值：
		//   - builtin: 与原值相同（都来自解析出的 ModelID）→ 不变
		//   - claudecode CLI login: 创建时 model="" → 这里被填上 system.init.model 真值
		//   - codex CLI login: 同上，填上 Agentre 的 codex 默认模型
		// LoadSession 后续就能用这个字段在模型资料里查上下文长度。
		if t.result.Model != "" {
			t.assistantMsg.Model = t.result.Model
		}
		// Send 时 sess 之前没有 session id，runner 返回新 id 落库；
		// Regenerate-fork 时 sess 有旧 id 但 runner 返回 fork 出来的新 id，必须覆盖。
		// claudecode resume 同 session 时返回的 id 与原 id 相同，覆盖无副作用。
		//
		// 唯一不认领的情况：fork 轮以错误收场。fork 失败时后端照样会报一个新铸的
		// provider session id（claudecode 的 `--fork-session` 在锚点无效时就是这样），
		// 而那个会话根本没被建出来——认领它等于把整段对话指向一个不存在的目标，
		// 下一轮必然 SessionNotFound、上下文整段丢掉。fork **不改源会话**，
		// 所以旧 id 此刻仍然可续，保留它是唯一安全的落点。
		//
		// 分支首轮(ForkSession)的认领另有一套口径 —— 认领与清空两列待派生是同一条窄写,
		// 且只认领**不同于源会话**的新 id,见 claimForkedSession。
		forkFailed := (t.req.ForkSession || t.req.ForkAnchor != "") && stopErr != nil
		switch {
		case t.req.ForkSession && !forkFailed:
			if claimErr := t.claimForkedSession(ctx, aborted); claimErr != nil {
				stopErr = errors.Join(stopErr, claimErr)
			}
		case t.result.ProviderSessionID != "" && !forkFailed && !providerSessionGone:
			t.sess.SetProviderSession(t.result.ProviderSessionID)
		}
		// Runtime 抽到的本轮 user anchor 必须可靠落库；短暂写失败重试一次，
		// 持续失败则保留已生成回答但把 turn 标成 error，不能伪装成可继续分叉的成功轮。
		if err := t.svc.persistUserAnchor(
			context.WithoutCancel(ctx),
			t.userMsg,
			t.result.UserAnchor,
			t.be.IsPiAgent(),
		); err != nil {
			anchorPersistErr = err
			stopErr = errors.Join(stopErr, err)
		}
		// 后端自己报出来的上下文长度落到 session 字段，下次 LoadSession 优先读它
		// （resolveContextWindow）。0 = 这一轮没报，保留已存的实测值；作废旧值只由
		// takeContextWindow 做。
		if t.result.ContextWindow > 0 {
			t.sess.ContextWindow = t.result.ContextWindow
		}
		// 会话所选供应商缺失/停用/不兼容、本轮回退 agent 绑定(spec 决策 8,本地):追加
		// 一条持久 notice。必须排在 assistantMsg.Model 被 result.Model 覆盖之后与
		// 落库之前。
		if t.extras.providerFallbackNotice != nil {
			finalBlocks = append(finalBlocks, *t.extras.providerFallbackNotice)
		}
		// 远端(决策 9):daemon 按 wire 的 effectiveProviderKey 自解失败、回退 agent
		// 绑定后经 ack 回传被回退的 provider_key,这里据此追加同一条持久 notice(与
		// 本地 Q3 一致;provider_key 不清除)。wire 只带 key 不带展示名(远端不在本轮
		// 范围内,见 spec Out of scope),notice 保持只显示 key。
		if t.result.ProviderFallbackKey != "" {
			finalBlocks = append(finalBlocks, blocks.NoticeBlock{
				Level: "info",
				Text:  view.EncodeProviderFallback(t.result.ProviderFallbackKey, ""),
			})
		}
	}
	if t.req.CLIModelMode == agentruntime.CLIModelModeFixed && t.req.Provider == nil && (t.req.Effective == nil || t.req.Effective.ProviderKey == "") && t.result != nil && t.result.Model != "" && t.result.Model != t.req.CLIModel {
		// 目录只用于解析所选别名；实际使用值始终来自这一轮的 RunResult。远端后端的目录
		// 由 ListCLIModels 按后端所在设备路由，本机与远端同一条判据。CLI 报的正是所选值
		// 时无需解析，也不为此起查询进程。
		models, catalogKnown := t.cliModelCatalog(ctx)
		if notice := cliModelDeviation(t.req, t.result.Model, models, catalogKnown); notice != nil && !hasModelFallbackNotice(finalBlocks) {
			finalBlocks = append(finalBlocks, *notice)
		}
	}
	t.assistantMsg.TokensPerSec = t.turnCtx.TokensPerSec(t.assistantMsg.CompletionTokens)
	// aborted 已在 acc.Finalize() 之后取出(见上方 SettleInterruptedTurnCards 调用)；
	// 这里的判定决定 StreamAborted vs StreamError/Done,以及 abort 路径跳过自动接续。
	awaitingPlanAction := stopErr == nil && !aborted &&
		!t.compact &&
		t.req.CollaborationMode == ipc.ModePlan &&
		hasActionablePlanBlock(finalBlocks)

	// 因退出应用被打断的一轮:不留信号名 / 退出码,也不改会话行、不发终态(见 interruptedByShutdown)。
	interrupted := !aborted && interruptedByShutdown(stopErr)
	if stopErr != nil && (!aborted || anchorPersistErr != nil) && !interrupted {
		t.assistantMsg.ErrorText = stopErr.Error()
	}
	// finalCtx：去掉 cancel 信号但保留 DB 句柄。abort 路径下 turnCtx 已 cancel，
	// 用它写库会静默失败，partial 内容就丢了。
	finalCtx := context.WithoutCancel(ctx)
	// 只写相对已落库版本变了的块(收尾就地翻的卡、追加的 notice 也在比较之列),不整条重写。
	if err := persistAssistantFinal(finalCtx, t.assistantMsg, t.acc, finalBlocks); err != nil {
		logger.Ctx(finalCtx).Error("chat_svc.runTurn: persist assistant message failed",
			zap.Int64("sessionId", t.sess.ID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.Error(err))
	}
	// 交接:此后对这条消息的定向写入不会再被收尾覆盖。
	t.markPersisted()
	// 落库之后立刻把同一份统计发给对端订阅者:Peer Tab 的 meta 与本机看到的是
	// 同一条 assistant 消息,数不该只有本机有。
	t.svc.publishPeerTurnDone(finalCtx, t.sess.ID, t.stream, t.assistantMsg)
	trailingRows := t.svc.persistTrailingSteers(finalCtx, t.sess, t.be, t.stream, t.assistantMsg, trailing)
	if interrupted {
		logger.Ctx(finalCtx).Info("chat_svc.runTurn: turn interrupted by app shutdown; session status left for next startup",
			zap.Int64("sessionId", t.sess.ID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.String("agentStatus", t.sess.AgentStatus))
		return
	}

	// turn 结束（无错且未 abort）→ 看 runner 还有没有 mid-turn 排进来但 hook 没拉走的
	// 残留 Steer 消息。有的话合并成一条 user msg、emit StreamSteerConsumed、
	// 复用当前 goroutine + 锁递归跑下一轮 —— 替代旧 Stop hook block=continue
	// 把戏（旧路径在 Claude TUI 会渲染成红色 "Stop hook error" 误导文案，
	// 且 hook 自身执行期内到达的新消息会因 stop_hook_active=true 被静默丢掉）。
	// 出错与 abort 路径：跳过自动接续，让用户自己决定要不要再发。
	var pending []agentruntime.ConsumedSteer
	// 引擎自己管队列时由它开下一轮:这一轮等到它、接着跑,中间会话不落回空闲。
	var engine *queuedTurn
	undelivered := false
	if stopErr == nil && !aborted {
		engine, pending, aborted, undelivered = t.nextFromQueue(ctx, finalCtx)
	}
	if stopErr != nil || aborted {
		t.svc.abandonOwed(finalCtx, t.be, t.sess.ID, rawStopErr)
	}
	continues := len(pending) > 0 || engine != nil

	t.sess.LastMessageAt = time.Now().UnixMilli()
	// 即将自动接续的中间态：不要把 session 状态打成 idle，等最终轮收尾再翻。
	if !continues {
		switch {
		case stopErr != nil && (!aborted || anchorPersistErr != nil):
			t.sess.AgentStatus = "error"
			t.sess.NeedsAttention = false
		case awaitingPlanAction && !aborted:
			t.sess.AgentStatus = "waiting"
			t.sess.NeedsAttention = true
		default:
			t.sess.AgentStatus = "idle"
			// turn 真正结束（含 abort）：清掉 ask/审批待响应留下的 attention 标记，
			// 防止用户在等待期间点「停止」后 sidebar bubble 永远亮着。
			t.sess.NeedsAttention = false
		}
	}
	_ = t.svc.persistSessionStatus(finalCtx, t.sess)
	// 行已落成终态,终态帧此刻才发(对端收到即查清单)。还要自动接续时这一轮没完,不发:
	// 接续的那一轮收口时再发,对端看到的是一整轮。
	if !continues {
		var peerStopErr error
		switch {
		case stopErr != nil && (!aborted || anchorPersistErr != nil):
			peerStopErr = stopErr
		case aborted || undelivered:
			peerStopErr = agentruntime.ErrAborted
		}
		t.svc.publishPeerTurnEnded(t.sess.ID, t.assistantMsg, peerStopErr)
	}
	// 停止或出错收场与正常收尾一样:这一轮起的后台任务仍在运行(中断一轮不等于进程退出),记进
	// 跑它的进程名下,进程退出时由退出收尾清走;别的进程名下的不动。
	t.svc.reconcileBgRunningOnFinalize(finalCtx, t.sess, finalBlocks, t.stream, t.processID())
	// 诊断: 落库的最终(或自动接续中间态)agent_status。下面那段只在 error/waiting 时
	// emit+log;这一条覆盖所有终态(含 pending>0 自动接续仍 running 的中间态),排查
	// 「状态停在 running / 被过期快照盖回 idle」时才对得上时间线。
	logger.Ctx(finalCtx).Info("chat_svc: agent_status finalized",
		zap.Int64("sessionId", t.sess.ID),
		zap.Int64("assistantMsgId", t.assistantMsg.ID),
		zap.String("agentStatus", t.sess.AgentStatus),
		zap.Bool("needsAttention", t.sess.NeedsAttention),
		zap.Bool("aborted", aborted),
		zap.Bool("engineTurn", engine != nil),
		zap.Int("pending", len(pending)))
	// 最后一轮收尾统一先推 session_status，再推 done/error/aborted。前端底部输出由
	// LiveStream 生命周期驱动，tab/toolbar/sidebar 由 session-status-store 驱动；若
	// idle 只靠 done 后异步 reload 回填，两套视图必然存在不一致窗口。
	if !continues {
		fields := make([]zap.Field, 0, 11)
		fields = append(fields,
			zap.Int64("sessionId", t.sess.ID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.String("stream", t.stream),
			zap.String("agentStatus", t.sess.AgentStatus),
			zap.Bool("needsAttention", t.sess.NeedsAttention),
			zap.Bool("aborted", aborted),
			zap.Bool("awaitingPlanAction", awaitingPlanAction),
			zap.String("source", "finalize"),
		)
		fields = append(fields, chatRuntimeErrorLogFields(stopErr)...)
		logger.Ctx(finalCtx).Info("chat_svc.runTurn: session status emit", fields...)
		t.svc.emitter.Emit(finalCtx, t.stream, ChatStreamEvent{
			Kind:          StreamSessionStatus,
			SessionStatus: t.svc.sessionStatusPatch(t.sess),
		})
	}

	t.markOver()
	if continues {
		next := &leftoverTurn{
			svc: t.svc, sess: t.sess, a: t.a, be: t.be, prov: t.prov, runner: t.runner,
			previous: t.assistantMsg, trailing: trailingRows, stream: t.stream, pending: pending, extras: t.extras,
			engine: engine, request: &t.req, previews: t.previews,
		}
		if next.begin(finalCtx) {
			next.run(ctx, finalCtx)
			return
		}
		undelivered = true
	}

	end := ChatStreamEvent{Kind: StreamDone}
	switch {
	// 没送达的留在「正常结束」里会一直排着,界面要把它们交还给用户。
	case (aborted || undelivered) && anchorPersistErr == nil:
		end.Kind = StreamAborted
	case stopErr != nil:
		end.Kind, end.Error = StreamError, stopErr.Error()
	}
	terminal := end
	terminal.Message = chatMessageForEvent(t.sess, t.assistantMsg)
	t.svc.emitter.Emit(finalCtx, t.stream, terminal)
	t.svc.announceTurnEnd(finalCtx, t.sess, t.assistantMsg, t.stream, end)
	t.svc.emitTurnSettledEvent(finalCtx, t.sess, t.a, t.assistantMsg, finalBlocks, stopErr, aborted, anchorPersistErr, t.eventOrigin())
	// turn 正常收尾(含 abort)的唯一终态回灌点。错误路径走 failTurn 后 return,
	// 自动接续路径在递归 runTurn 的 finalize 回灌(本帧 len(pending)>0 已提前 return)。
	t.svc.publishTurnResult(t.sess.ID, TurnResult{
		SessionID:          t.sess.ID,
		AssistantMessageID: t.assistantMsg.ID,
		Aborted:            aborted,
		Err:                stopErr,
	})
	if !aborted && stopErr == nil && !t.compact &&
		t.sess.Purpose == "" &&
		t.userMsg != nil && t.userMsg.Seq == 1 &&
		t.sess.TitleSource != chat_entity.TitleSourceCustom &&
		t.sess.TitleSource != chat_entity.TitleSourceAuto {
		t.svc.maybeAutoGenerateTitle(finalCtx, t.sess, t.be, t.runner)
	}
}

// settleOpenCalls 替被截断的一轮里没等到结果的调用补上结果(handlers.AbortedToolResults),走
// runtime 自己报结果的同一条路:在看的界面、对端与落库的转录都收到。
func (t *turnRun) settleOpenCalls(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// 流里报过的错仍是这一轮的收场:补的结果不是「出错之后又有了进展」。
	stopErr := t.streamStopErr
	t.streamStopErr = nil
	for _, result := range handlers.AbortedToolResults(t.acc) {
		t.applyLive(ctx, result, false)
	}
	t.streamStopErr = stopErr
}

// stoppedElsewhere 报告这一轮是不是被停下的,而停止没有经过这里:别的客户端停了 agentred 上的会话,
// 或引擎自己报的。agentred 有收下的消息没送出去时也这样收场。退出应用时引擎同样这么报,那不是停止
// (见 interruptedByShutdown)。
func stoppedElsewhere(result *agentruntime.RunResult) bool {
	return result != nil && errors.Is(result.StopErr, agentruntime.ErrAborted) && agentruntime.AdmitTurn() == nil
}

// nextFromQueue 在这一轮正常结束之后问接下来跑什么:引擎已经开好或将要开的一轮,或它交回来、由
// 我们补发的一批。stopped = 等的时候用户点了停止;undelivered = 引擎不会再回答它收下的几条。
func (t *turnRun) nextFromQueue(ctx, finalCtx context.Context) (
	engine *queuedTurn, pending []agentruntime.ConsumedSteer, stopped, undelivered bool,
) {
	seat, sid := t.extras.seat, t.sess.ID
	// 已经开好的先接:它在等人读事件,引擎这时没有空回答别的。
	if engine, ok := seat.Take(); ok {
		return engine, nil, false, false
	}
	if ctx.Err() != nil && t.svc.turnHandover.Queued(sid) {
		// 停止赶在这一轮收尾的途中到:还没送出去的不能再作为下一轮跑起来。
		t.svc.aborted.Delete(sid)
		return nil, nil, true, false
	}
	if pending = t.svc.takeLeftover(finalCtx, t.runner, sid); len(pending) > 0 {
		return nil, pending, false, false
	}
	engine, outcome := t.svc.awaitQueuedTurn(ctx, seat, t.sess, t.runner, t.live, func() {
		t.locked(func() { t.emitLiveSnapshot(finalCtx) })
	})
	if outcome == turnhandover.Stopped {
		t.svc.aborted.Delete(sid)
	}
	return engine, nil, outcome == turnhandover.Stopped, outcome == turnhandover.EngineGone
}

// claimForkedSession 是一轮派生成败的唯一判决点:交回非 nil 表示这一轮按失败收口。
//
// 三条口径:
//   - 只有拿到一个**非空且不同于源会话**的新 id 才算派生成功。后端把源 id 原样报回来
//     说明派生没有真的发生,认领它等于让分支与原对话共用一个 CLI 会话 —— 下一轮两边
//     互相续在同一个会话上,原对话被改写(硬不变量);
//   - 认领与清空两列待派生是**同一条**窄写(chat_repo.CompleteFork):待派生列不在整行
//     回写的白名单里,拆成两次写中途崩一次就留下「已指向新会话、却还挂着待派生」的行,
//     下一次发送会再派生一次,上一轮的上下文整段丢掉;
//   - 写库失败按 persistUserAnchor 的硬失败处理:内存里的会话一并不动,交回错误让这一轮
//     标错,而不是静默继续跑在源会话上。
//
// 用户自己停掉(aborted)的派生轮不报错,库与内存也都不动:待派生还在,下一轮再派。
func (t *turnRun) claimForkedSession(ctx context.Context, aborted bool) error {
	newID := strings.TrimSpace(t.result.ProviderSessionID)
	sourceID := strings.TrimSpace(t.req.ProviderSessionID)
	if newID == "" || newID == sourceID {
		fields := []zap.Field{
			zap.Int64("sessionId", t.sess.ID),
			zap.String("sourceProviderSessionID", sourceID),
			zap.String("reportedProviderSessionID", newID),
			zap.Bool("aborted", aborted),
		}
		if aborted {
			logger.Ctx(ctx).Warn("chat_svc.claimForkedSession: fork turn aborted before a new session appeared", fields...)
			return nil
		}
		logger.Ctx(ctx).Error("chat_svc.claimForkedSession: fork produced no new provider session", fields...)
		return i18n.NewError(ctx, code.ChatForkSourceGone)
	}
	if err := chat_repo.Session().CompleteFork(context.WithoutCancel(ctx), t.sess.ID, newID); err != nil {
		logger.Ctx(ctx).Error("chat_svc.claimForkedSession: persist forked provider session failed",
			zap.Int64("sessionId", t.sess.ID),
			zap.String("providerSessionID", newID),
			zap.Error(err))
		return fmt.Errorf("persist forked provider session: %w", err)
	}
	t.sess.SetProviderSession(newID)
	t.sess.PendingForkProviderSessionID = ""
	t.sess.PendingForkAnchor = ""
	return nil
}

// durableCards 一轮持久帧里的子代理卡帧怎么落,两条 applyDurable(当前那一轮、补齐 /
// 自主续轮)各持一只:
//
//   - 发起它的调用在本轮:SubagentDone 当整份快照还原进本轮(restoreSubagentSnapshot);
//   - 发起它的调用在更早的消息里:写回那条原消息(writeBackEarlierCard,ctl_subagent.go)。
//     agentred 在父轮结束后改写原消息里的卡(agrctl 卡的步骤与收尾;原生卡在别的轮完成、
//     agent 退出或 agentred 重启时收尾),变化的块以新 seq 的持久帧发来,帧不带消息归属 ——
//     不认领的话卡片停在旧状态,嵌套步骤落进这一轮新长的那一行。原生卡只认领 SubagentDone
//     (整份快照,writeBackNativeCard);它的嵌套步骤与模型帧照旧走原有路径。
//
// 其余(找不到卡)走原有路径。
type durableCards struct {
	svc       *chatSvc
	sess      *chat_entity.Session
	sessionID int64
	// liveStream 这一轮自己的流。
	liveStream string
	// passOn 已知交回原有路径的发起调用(库里没有这张卡;或它是原生卡,对快照以外的帧):
	// 同一轮里它们的帧不再查库 —— 一个原生后台子代理的嵌套步骤可以有成百上千帧。
	passOn map[string]earlierCardKind
	// owner 持有这只的那一轮(当前那一轮);补齐 / 自主续轮那一路为 nil。
	owner *turnRun
}

// earlierCardKind 更早那条消息里那张卡查下来是什么。
type earlierCardKind int

const (
	earlierCardMissing earlierCardKind = iota + 1
	earlierCardNative
)

func (s *chatSvc) newDurableCards(sess *chat_entity.Session, liveStream string, owner *turnRun) *durableCards {
	return &durableCards{
		svc: s, sess: sess, sessionID: sess.ID, liveStream: liveStream,
		passOn: map[string]earlierCardKind{}, owner: owner,
	}
}

// restore 交回 true 表示这一帧已处理、不再进 dispatcher。
func (c *durableCards) restore(ctx context.Context, acc *turn.Accumulator, ev agentruntime.Event) bool {
	done, isSnapshot := ev.(agentruntime.SubagentDone)
	if isSnapshot && restoreSubagentSnapshot(acc, done) {
		return true
	}
	toolCallID := earlierCardOf(acc, ev)
	if toolCallID == "" {
		return false
	}
	switch c.passOn[toolCallID] {
	case earlierCardMissing:
		return false
	case earlierCardNative:
		if !isSnapshot {
			return false
		}
	}
	return c.writeBackEarlierCard(ctx, toolCallID, ev)
}

// restoreSubagentSnapshot 把持久帧里的 SubagentDone 当作 subagent_state 块的**整份快照**
// 落进本轮转录。
//
// 持久帧是宿主落库之后的那一份事实:agentred 的 subagent_state 块投影成一帧 SubagentDone,
// 带着卡片的全部内容。回放没有实时那一路的 Started / Progress,SubagentDoneHandler 又只
// 改已有的 overlay,所以走 dispatcher 时这张卡整张回放不出来(远端的原生子代理卡与
// agrctl 卡一样)。快照语义也比逐字段合并准确:块里什么就是什么,不受 handler 的写入
// 分工(注入方 / CLI)约束。
//
// 返回 false 表示这不是本轮里一次调用的卡片(发起它的 tool_use 在更早的消息里,例如后台
// 任务在别的轮完成),交回调用方。Model 不在这里处理:它随后的 SubagentModel 帧另带,经
// handler 写入这块 overlay。
func restoreSubagentSnapshot(acc *turn.Accumulator, done agentruntime.SubagentDone) bool {
	if done.ToolCallID == "" || !acc.HasToolUse(done.ToolCallID) {
		return false
	}
	key := "subagent_state:" + done.ToolCallID
	apply := func(b *transcriptblocks.SubagentStateBlock) { applySubagentSnapshot(b, done) }
	if turn.Mutate[transcriptblocks.SubagentStateBlock](acc, key, apply) {
		return true
	}
	blk := &transcriptblocks.SubagentStateBlock{}
	apply(blk)
	acc.AddBlock(blk, key)
	return true
}

// applySubagentSnapshot 把持久帧带来的整份卡片内容写到 b 上。帧里没有的字段(Model、
// nested_tool_call_ids、resumes)原样保留:它们另有帧 / 写入方。
func applySubagentSnapshot(b *transcriptblocks.SubagentStateBlock, done agentruntime.SubagentDone) {
	info := done.Info
	b.ParentToolCallID = done.ToolCallID
	b.TaskID, b.Kind, b.Description = info.TaskID, info.Kind, info.TaskDescription
	b.Status, b.Summary, b.Mode = info.Status, info.Summary, info.Mode
	b.Runs = append([]agentruntime.SubagentRun(nil), info.Runs...)
	b.LastToolName, b.ToolUses = info.LastToolName, info.ToolUses
	b.TotalTokens, b.DurationMs = info.TotalTokens, info.DurationMs
	b.Origin, b.ChildSessionID, b.Isolated, b.FinalText = info.Origin, info.ChildSessionID, info.Isolated, info.FinalText
}

// cliModelSource 是「这一轮模型与上次不同」提示读 CLI 模型目录的口子。
type cliModelSource interface {
	ListEngineProfileCLIModels(ctx context.Context, req *engine_profile_svc.ListEngineProfileCLIModelsRequest) (*engine_profile_svc.ListCLIModelsResponse, error)
}

// cliModelCatalog 取本轮后端所在设备上的 CLI 模型目录；known=false 表示没取到（查询失败、
// CLI 报了错，或这一轮没有引擎配置），调用方据此不下偏差结论。按（配置, 设备）查。
func (t *turnRun) cliModelCatalog(ctx context.Context) (models []agentruntime.CLIModel, known bool) {
	var src cliModelSource = engine_profile_svc.EngineDevice()
	if t.svc != nil && t.svc.cliModels != nil {
		src = t.svc.cliModels
	}
	if t.req.EngineProfileID <= 0 {
		return nil, false
	}
	catalog, err := src.ListEngineProfileCLIModels(ctx, &engine_profile_svc.ListEngineProfileCLIModelsRequest{EngineProfileID: t.req.EngineProfileID, Device: t.be.DeviceFingerprint})
	if err != nil || catalog == nil || catalog.Error != "" {
		return nil, false
	}
	return catalog.Models, true
}
