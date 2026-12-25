package handlers

// runtime_transcript.go 是 agentred 的转录写入侧:把一轮执行的后端事件累积成块并
// 落库。它与桌面端 chat_svc 的那一路**同形**,而且用的是同一份代码 ——
// internal/pkg/transcript 的 dispatcher + accumulator(决策 2)、
// internal/repository/transcript_repo 的消息与块仓储(决策 8)。
//
// 这里没有的东西同样是刻意的:发射器(RPC 通知 vs Wails 事件)、会话行与生命周期、
// usage / error 的适配器,都归各自宿主持有(规格「复用边界」)。

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	transcripthandlers "github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// turnTranscript 是一轮执行的转录累积状态。零值不可用;构造走 beginTranscript,
// 没接存储 / 起手失败时它是 nil,后续每个方法都在 nil 上安全地什么都不做 ——
// 转录写不进去不该反过来打断这一轮执行(与会话行写入同一条纪律)。
type turnTranscript struct {
	// mu 串行化 fanout 协程(observe / finish)与 ctl 代理(控制台会话的审批卡,
	// beginApproval / resolveApproval)对同一轮累积状态的读写。只在入口方法上取。
	mu sync.Mutex
	// finished 在 finish 之后置上:这一轮收口了,不再接新的审批卡。
	finished bool
	// approvals 是这一轮里 ctl 代理登记的审批卡(同一指针也在它所属那条消息的累加器里),
	// 终态原地改,并写回**它所属的那条消息** —— 插话分段之后那一条已不是 t.msg。
	approvals []ctlApprovalCard
	// done 在 finish 时关上:还在等作答的 ctl 写入据此收场,迟到的作答一律不挂起。
	done chan struct{}
	// release 在 finish 末尾调用:会话表放掉这一轮(不再是审批卡的落点)。
	release func()
	// outerCallSeen 在 observe 每见到一条外层工具调用时关上并作废(广播):在等那条 shell
	// 调用出现的 send --wait 据此重新匹配(CtlSessions.awaitCtlSendBinding)。nil = 没人在等,
	// 由 ctlSendCandidates 按需新建。
	outerCallSeen chan struct{}

	port       TranscriptPort
	dispatcher *turn.Dispatcher
	acc        *turn.Accumulator
	turnCtx    *turn.TurnContext
	msg        *transcript_entity.Message
	// conversationID 是这条对话的线上身份:投影出来的每一帧带的都是它。
	conversationID string
	// publish 把一条**持久帧**交给这一轮的推送出口。nil = 这一轮没有出口,内容照旧
	// 落库,对端下次补齐时按同样的号拿到它。
	publish func(frame wire.EventFrame)
	// publisher 记着哪些位置已经发布过什么内容。它是两个宿主共用的那一份
	// (transcript.FramePublisher):轮内哪些帧还不该发、哪一次原地修补要重发,
	// agentred 与桌面端必须一字不差。FrameKey 按消息 id 索引,所以它跨得过分段 ——
	// 一轮里的每一条消息共用这一只。
	publisher *transcript.FramePublisher
	// pendingSteers 是引擎报告读走了、还没落进转录的插话:攒到后面真有内容(或等满
	// transcript.SteerSettleDelay)才分段,一轮收口时还攒着的直接记在收口的回复之后。
	// 判据与桌面端同一份(transcript.SplitsBefore)。
	pendingSteers []agentruntime.ConsumedSteer
	// user 是这一轮开头的用户那一行(没有时为 nil)。opening 是同一行,只在还接得上新送达的插话时
	// 非 nil:回答排队插话的一轮、且还没断开过(见 queued_turn.go)。
	user, opening *transcript_entity.Message
	// settle 是攒着的插话等不到下一帧时的落地定时器,见 armSettle。
	settle *time.Timer
	// cards 改写住在更早消息里的后台任务派遣卡(轮外翻转)。nil = 没接 SubagentCardPort。
	cards *finishedCards
	// rid / pid / owners 进每一段的 TurnContext:这一轮所在会话的 backend 会话键、跑它的本机
	// agent 进程(runtime 不报时为 0),以及 Daemon 级的任务归属表 —— 开始帧据此认领任务。
	rid    int64
	pid    agentruntime.ProcessID
	owners *taskowner.Registry
	// queue 是这条会话的排队消息:写进对话的几条由这里移出队列。nil = 没接。
	queue *SessionQueue
}

// ctlApprovalCard 是一张审批卡连同它落在的那一段:消息与承接它的累加器。分段后 t.msg /
// t.acc 换成新的一条,卡仍留在旧的那条里,决议必须落回那里。
type ctlApprovalCard struct {
	blk *transcriptblocks.ToolApprovalBlock
	msg *transcript_entity.Message
	acc *turn.Accumulator
}

// discardEmitter 是 dispatcher 要的那个发射器的空位。agentred 的实时推送走 RPC 通知
// (sessionEmitter),与「事件怎么累积成块」无关 —— handler 往这里 emit 的是桌面端
// 那条 Wails 流的载荷,这台机器上没有它的读者。
type discardEmitter struct{}

func (discardEmitter) Emit(context.Context, string, any) {}

// beginTranscript 起一轮转录:落下用户那一行,建一条空的 assistant 消息。
//
// userText 与 userBlocks 都空(自主续轮)时不落用户行 —— 那一轮不是任何人发起的,
// 凭空造一句会在转录里印出一条没人说过的话。
//
// userBlocks 是这一轮随文本一起来的附件,与文本落进同一行用户消息(决策 3)。
//
// source 是提交这一轮的对端身份,盖进用户那一行 —— 它必须骑在转录里,来源才随持久帧
// 一起投影给消费方、也才补得齐。
//
// 后两个返回值是用户那一行占掉的持久帧的**最低号与最高号**(没有用户行 / 取号失败
// 时都是 0)。Run 把它们放进应答交给发起方:发起方拿最低号比闸门(它与游标之间不许
// 有洞)、拿最高号定落点,游标从此表达「我已经持有的内容」—— 补齐不再重放它自己
// 写下的那条用户消息(spec 2026-09-07 决策 1;区间见
// 2026-09-07-host-transcript-user-input 决策 4)。带附件的一条用户消息占不止一帧,
// 所以这里必须是区间而不是单个号。
// 正因为这两个号要随应答走,本函数必须在 Run 的**同步段**跑完,不能留在 fanout 协程里。
//
// pid 是跑这一轮的本机 agent 进程(runtime 不报时为 0):这一轮的开始帧以它的名义认领任务。
func (h *RuntimeHandlers) beginTranscript(
	em *sessionEmitter, userText string, userBlocks []blocks.ContentBlock, source transcript.UserSource,
	pid agentruntime.ProcessID,
) (*turnTranscript, int64, int64) {
	if h.deps.Transcript == nil {
		return nil, 0, 0
	}
	user, msg, err := h.deps.Transcript.StartTurn(em.ctx, em.conversationID, userText, userBlocks, source)
	if err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.beginTranscript: start turn failed",
			zap.String("conversationId", em.conversationID),
			zap.String("peerFingerprint", string(em.peer)),
			zap.Error(err))
		return nil, 0, 0
	}
	if msg == nil {
		return nil, 0, 0
	}
	publish := func(frame wire.EventFrame) {
		em.emit(wire.NotifyEvent, &frame)
	}
	t := &turnTranscript{
		port:           h.deps.Transcript,
		dispatcher:     transcript.NewTurnDispatcher(transcript.Adapters{}),
		acc:            turn.New(),
		msg:            msg,
		user:           user,
		conversationID: em.conversationID,
		publish:        publish,
		publisher:      transcript.NewFramePublisher(),
		done:           make(chan struct{}),
		rid:            em.rid,
		pid:            pid,
		owners:         &h.procs.owners,
		queue:          h.queue,
	}
	t.cards = h.cardsFor(em)
	t.turnCtx = t.newTurnContext()
	// 用户那一行起手就定稿了:它现在就该以持久帧的身份出去,取到的号排在这一轮的
	// 最前面。晚发(等到补齐才编号)会让它排到这一轮的正文之后 —— 对端的转录里
	// 提问跑到回答后面去。
	lowest, highest := t.publishDurable(em.ctx, user, true)
	// 这一轮是本会话此刻的审批卡落点(控制台拥有的会话上 agrctl 写入的那张卡)。
	h.deps.Ctl.attachTurn(em.rid, t)
	t.release = func() { h.deps.Ctl.detachTurn(em.rid, t) }
	return t, lowest, highest
}

// newTurnContext 开一段的 TurnContext。Waits 是待决策 handler 要的那本账;SubagentFlipper
// 让共用的 SubagentDone handler 把「不属于本轮」的后台任务终态翻到它派遣卡所在的那条更早
// 的消息上;SessionID / ProcessID / TaskOwners 让开始帧按进程认领任务(会话键用 backend 会话键,
// 进程退出与点停止时按同一个键判断归属)。宿主那几格(AssistantMsg / Session)留空 —— 它们是
// 桌面端的接线,不共用(规格「复用边界」)。
func (t *turnTranscript) newTurnContext() *turn.TurnContext {
	tc := &turn.TurnContext{Waits: turn.NewWaitTracker(), SessionID: t.rid, ProcessID: t.pid, TaskOwners: t.owners}
	if t.cards != nil {
		tc.SubagentFlipper = t.cards
	}
	return tc
}

// cardsFor 交回这条会话改写更早消息里派遣卡的出口,改动作为持久帧推给 em 的对端。没接
// SubagentCardPort 或转录出口时交回 nil。
func (h *RuntimeHandlers) cardsFor(em *sessionEmitter) *finishedCards {
	if h.deps.SubagentCards == nil || h.deps.Transcript == nil {
		return nil
	}
	return &finishedCards{
		finder: h.deps.SubagentCards, port: h.deps.Transcript, conversationID: em.conversationID,
		publish: func(frame wire.EventFrame) { em.emit(wire.NotifyEvent, &frame) },
	}
}

// finishBackgroundTask 把触发这一轮自主续轮的那个后台任务的终态翻到它的派遣卡上。
// task 为 nil / 不带 tool call(这一轮不是后台任务完成触发的)时什么都不做。空 status
// 读作 completed,与 claudecode.CompletedBackgroundTask 的约定、桌面端 emitStarted 同一默认。
//
// 不取 t.mu:卡住在更早那条消息里,不碰这一轮的累积状态。
func (t *turnTranscript) finishBackgroundTask(ctx context.Context, task *agentruntime.CompletedBackgroundTask) {
	if t == nil || t.cards == nil {
		return
	}
	t.cards.finishBackgroundTask(ctx, task)
}

// finishBackgroundTask 见 turnTranscript.finishBackgroundTask;不依附任何一轮,agentred 收尾时
// 拒开的自主续轮也用它写下触发那一轮的完成通知。
func (c *finishedCards) finishBackgroundTask(ctx context.Context, task *agentruntime.CompletedBackgroundTask) {
	if task == nil || task.ToolCallID == "" {
		return
	}
	status := task.Status
	if status == "" {
		status = "completed"
	}
	if err := c.FlipSubagentStatus(ctx, task.ToolCallID, task.TaskID, status, task.Summary); err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.finishBackgroundTask: flip failed",
			zap.String("conversationId", c.conversationID),
			zap.String("toolUseId", task.ToolCallID),
			zap.String("taskId", task.TaskID),
			zap.Error(err))
	}
}

// ended 在这一轮收口时关上。
func (t *turnTranscript) ended() <-chan struct{} { return t.done }

// errTurnFinished:这一轮已经收口,审批卡无处可落。
var errTurnFinished = errors.New("the turn has finished")

// beginApproval 把一张 pending 的审批卡落进这一轮的转录:追加进累加器、checkpoint 落库,
// 并随之作为持久帧推出(投影成 tool_approval_requested)。返回本机会话 id。
func (t *turnTranscript) beginApproval(ctx context.Context, blk *transcriptblocks.ToolApprovalBlock) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return 0, errTurnFinished
	}
	t.acc.AddBlock(blk, "")
	t.approvals = append(t.approvals, ctlApprovalCard{blk: blk, msg: t.msg, acc: t.acc})
	t.checkpoint(ctx)
	return t.msg.SessionID, nil
}

// resolveApproval 把卡原地改成终态并 checkpoint 它所属的那条消息:决议随之作为持久帧推出
// (tool_approval_resolved)。这一轮已经收口时卡已由 finish 置为 expired,不再改写。
func (t *turnTranscript) resolveApproval(ctx context.Context, requestID, status, result string, decision agenttool.Decision) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	for _, card := range t.approvals {
		if card.blk.RequestID == requestID {
			// 经累加器改:卡被标为改动过,增量 checkpoint 才会重写它。
			card.acc.MutateBlock(card.blk, func() {
				card.blk.Status = status
				card.blk.Result = result
				if decision.Kind != "" {
					card.blk.Decision = string(decision.Kind)
				}
				if decision.AnsweredBy != "" {
					card.blk.AnsweredBy = decision.AnsweredBy
				}
			})
			t.persistApproval(ctx, card)
			return
		}
	}
}

// appendPluginPage 把一张插件自带页面块落进本轮当前 assistant 消息并 checkpoint 推出持久帧。
func (t *turnTranscript) appendPluginPage(ctx context.Context, page transcriptblocks.PluginPageBlock) error {
	if err := page.Validate(); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return errTurnFinished
	}
	cp := page
	cp.ResultJSON = append(json.RawMessage(nil), page.ResultJSON...)
	cp.Domains = slices.Clone(page.Domains)
	t.acc.AddBlock(&cp, "")
	t.checkpoint(ctx)
	return nil
}

// appendPluginNotice 把一条已授权插件不可用提示块落进本轮当前 assistant 消息并 checkpoint 推出持久帧。
func (t *turnTranscript) appendPluginNotice(ctx context.Context, notice transcriptblocks.PluginNoticeBlock) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return errTurnFinished
	}
	cp := notice
	t.acc.AddBlock(&cp, "")
	t.checkpoint(ctx)
	return nil
}

// persistApproval 把一张卡的改动落进它所属的那条消息。还是在途那一条时走常规 checkpoint;
// 已被插话分段收口的那一条,正文早已定稿,就地重写它的块并按收口口径重发 —— 发布台账按
// 指纹只交出变了的那一帧(tool_approval_resolved)。与桌面端 chat_svc 同口径:卡原地改。
func (t *turnTranscript) persistApproval(ctx context.Context, card ctlApprovalCard) {
	if card.msg == t.msg {
		t.checkpoint(ctx)
		return
	}
	card.acc.Finalize()
	t.checkpointMessage(ctx, card.msg, card.acc, true)
}

// publishDurable 把 msg 此刻可以定稿的持久帧取号发出去。
//
// 这是规格 2026-09-05「两级帧与补齐」的第 3 条:**宿主必须实时发布持久帧**,不得只在
// 补齐时才交出。一条持续在线的对端若只收得到预览帧,它的游标永不前进,重连补齐就会
// 从头重放它已经看过的内容 —— 那正是硬不变量 1 禁止的「重」。
//
// 取号与发布不可分:号从台账里取(一次事务),取到了才发 —— 取号失败就不发,否则对端
// 会持有一个宿主认不回来的号(规格「帧编号」)。桌面端做宿主时走的是同一条路
// (chat_svc.publishPeerMessageFrames)。
//
// 返回这一发里取到的**最低号与最高号**,没发出任何帧时都是 0。开轮那一发的返回值随
// 应答交给发起方(见 beginTranscript);轮内与收口那两发的调用方不需要它们。
func (t *turnTranscript) publishDurable(
	ctx context.Context, msg *transcript_entity.Message, final bool,
) (int64, int64) {
	if t == nil {
		return 0, 0
	}
	return publishMessageFrames(ctx, t.port, t.publisher, t.publish, t.conversationID, msg, final)
}

// publishMessageFrames 是 publishDurable 的本体:按 publisher 的台账挑出 msg 此刻该发的持久帧,
// 取号、发布、记账。publish 为 nil(没有对端在线)照样取号并记账:号落进台账,之后重连的对端
// 从游标之后补得到。轮外改写一张更早的派遣卡(finishedCards)也走这一条 —— 只是那时的台账
// 由改写前的正文现场种出来。
func publishMessageFrames(
	ctx context.Context, port TranscriptPort, publisher *transcript.FramePublisher,
	publish func(frame wire.EventFrame), conversationID string, msg *transcript_entity.Message, final bool,
) (int64, int64) {
	if msg == nil {
		return 0, 0
	}
	keyed, err := publisher.Project(conversationID, msg)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.publishMessageFrames: project failed",
			zap.Int64("messageId", msg.ID), zap.Error(err))
		return 0, 0
	}
	pending := publisher.Pending(keyed, final)
	if len(pending) == 0 {
		return 0, 0
	}
	keys := make([]transcript.FrameKey, 0, len(pending))
	for _, frame := range pending {
		keys = append(keys, frame.Key)
	}
	seqs, err := port.AllocateFrameSeqs(ctx, msg.SessionID, keys)
	if err != nil || len(seqs) != len(pending) {
		logger.Ctx(ctx).Warn("handlers.publishMessageFrames: allocate failed; frames withheld",
			zap.Int64("messageId", msg.ID), zap.Error(err))
		return 0, 0
	}
	var lowest, highest int64
	for index := range pending {
		pending[index].Frame.Seq = seqs[index]
		if lowest == 0 || seqs[index] < lowest {
			lowest = seqs[index]
		}
		highest = max(highest, seqs[index])
		if publish != nil {
			publish(pending[index].Frame)
		}
	}
	publisher.Commit(pending)
	return lowest, highest
}

// observe 把一条事件累积进本轮的块,并在定稿时刻 checkpoint 一次。
//
// 判「哪一帧之后 checkpoint」用的是共用的那一份(transcript.ShouldCheckpointAfter):
// 两个宿主必须在同一帧上落同一次 checkpoint,否则「换台机器跑,崩溃后看得见的东西
// 不一样」。
func (t *turnTranscript) observe(ctx context.Context, ev agentruntime.Event) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// 插话不走那张事件→块表:它要的是**轮次分段**(收口当前 assistant、插一行用户
	// 消息、开一条新的),而那张表只表达「这一帧累积成哪个块」。桌面端在同一位置
	// 也把它单独拦下(chat_svc.turnRun.applyLive 的 case SteerConsumed)。
	defer t.armSettle(ctx)
	if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
		for _, steer := range consumed.Steers {
			if steer.Text != "" || len(steer.Blocks) > 0 {
				t.pendingSteers = append(t.pendingSteers, steer)
			} else {
				t.delivered([]agentruntime.ConsumedSteer{steer}) // 没有内容的不写进对话
			}
		}
		return
	}
	// 必须赶在 Apply 之前:晚一步,这一帧的内容就会记进本该收口的旧 assistant。
	if transcript.SplitsBefore(ev, t.acc.HasOpenToolUse()) {
		t.flushPendingSteers(ctx)
	}
	if err := t.dispatcher.Apply(ctx, ev, t.acc, discardEmitter{}, t.turnCtx); err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.observe: dispatcher apply failed",
			zap.Int64("messageId", t.msg.ID), zap.Error(err))
	}
	if transcript.ShouldCheckpointAfter(ev) {
		t.checkpoint(ctx)
	}
	if call, ok := ev.(agentruntime.ToolCall); ok && call.ParentToolCallID == "" && t.outerCallSeen != nil {
		close(t.outerCallSeen)
		t.outerCallSeen = nil
	}
}

// abortedToolResults 列出此刻还没等到结果的外层调用各自「已中止」的结果,见 settleOpenCalls。
func (t *turnTranscript) abortedToolResults() []agentruntime.ToolResult {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return transcripthandlers.AbortedToolResults(t.acc)
}

// abandonedRequests 列出此刻没人答复的提问与审批各自「已作废」的决议,见 expireOpenRequests。
func (t *turnTranscript) abandonedRequests(awaited map[string]struct{}) []agentruntime.Event {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return transcripthandlers.AbandonedRequests(t.acc, awaited)
}

// armSettle 给攒着的插话重新计时:等满 transcript.SteerSettleDelay 还没有下一帧就落地。每条事件
// 之后调一次,调用方持有 t.mu。
func (t *turnTranscript) armSettle(ctx context.Context) {
	if t.settle != nil {
		t.settle.Stop()
		t.settle = nil
	}
	if !transcript.SplitsWhenIdle(t.pendingSteers, t.acc.HasOpenToolUse()) {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(transcript.SteerSettleDelay, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		// 等锁期间又来了一帧或已经收口:这一次作废。
		if t.settle == timer {
			t.settle = nil
			t.flushPendingSteers(ctx)
		}
	})
	t.settle = timer
}

// injectSubagentEvents 把注入方的一批事件(桌面端镜像来的 agrctl send 子会话事件)写进这一轮:
// 与 beginApproval 同一条路 —— 取 t.mu、进累加器、checkpoint 落库,持久帧随 checkpoint 推出。
// 这一轮里没有 toolCallID 那条外层调用(别的轮发起的 / 已收口)时什么都不做并交回 false,
// 调用方改走轮外写回。整批在一次持锁里投完、只 checkpoint 一次。
func (t *turnTranscript) injectSubagentEvents(ctx context.Context, toolCallID string, events []agentruntime.Event) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished || !t.acc.HasToolUse(toolCallID) {
		return false
	}
	for _, ev := range events {
		if err := t.dispatcher.Apply(ctx, ev, t.acc, discardEmitter{}, t.turnCtx); err != nil {
			logger.Ctx(ctx).Warn("handlers.turnTranscript.injectSubagentEvents: dispatcher apply failed",
				zap.Int64("messageId", t.msg.ID), zap.String("toolUseId", toolCallID), zap.Error(err))
		}
	}
	t.checkpoint(ctx)
	return true
}

// flushPendingSteers 把攒下的插话落成分段:收口当前 assistant、每条插话一行用户消息、
// 再开一条新的 assistant 承接后半段,并按转录顺序依次取号发布。
//
// 什么时候该断开的判据在**调用方**(transcript.SplitsBefore / SplitsWhenIdle),不在这里。
//
// 分段失败(落库出错)时不切换:当前那条 assistant 继续承接后半段,这一轮退回本轮之前
// 的形状(前后两段并在一条消息里)—— 半截切换会让后半段落进一条库里并不存在的消息。
// 插话则退回待分段队列等下一个时机(收口那一次是最后的机会,见 appendReported):清空之后只记
// 一条日志,那一段用户自己打的字就既不在库里也不在队列里,谁也找不回来。
func (t *turnTranscript) flushPendingSteers(ctx context.Context) {
	if t == nil || len(t.pendingSteers) == 0 {
		return
	}
	steers := t.pendingSteers
	t.pendingSteers = nil
	if t.joinOpening(ctx, steers) || t.precedeReply(ctx, steers) {
		return
	}
	// 收口这一段只写相对已落库版本变了的块(与桌面端 persistConsumedSteers 同一条路)。
	// 写集合在分段事务成功之后才提交:回滚时块行并没有落,下一次仍要交出它们。
	cp, err := t.acc.PrepareFinalCheckpoint(t.msg.BlocksJSON, t.acc.Finalize())
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.flushPendingSteers: encode failed",
			zap.Int64("messageId", t.msg.ID), zap.Error(err))
		t.pendingSteers = steers
		return
	}
	prev := t.msg.BlocksJSON
	t.msg.BlocksJSON = cp.BlocksJSON
	users, next, err := t.port.SegmentTurn(ctx, t.msg, checkpointRows(t.msg.ID, cp), cp.TruncateFrom, t.queue.rows(t.rid, steers))
	if err != nil || next == nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.flushPendingSteers: persist failed",
			zap.Int64("messageId", t.msg.ID), zap.Int("steers", len(steers)), zap.Error(err))
		t.msg.BlocksJSON = prev
		t.pendingSteers = steers
		return
	}
	t.acc.CommitCheckpoint(cp)
	// 取号顺序就是补齐的重放顺序:收口的那一条在前,插话那几行紧随其后。晚一步取号
	// 的会排到整段之后 —— 对端的转录里插话就跑到后半段回答的后面去了。
	_, _ = t.publishDurable(ctx, t.msg, true)
	for _, user := range users {
		_, _ = t.publishDurable(ctx, user, true)
	}
	// 整体切换:后半段从这里起攒进新的那一条。turnCtx 也要换 —— 它记的是「这一段」
	// 的首字时刻与待决策账本。
	t.msg = next
	t.opening = nil
	t.acc = turn.New()
	t.turnCtx = t.newTurnContext()
	t.delivered(steers)
}

// delivered 把已经写进对话的几条移出队列。
func (t *turnTranscript) delivered(steers []agentruntime.ConsumedSteer) {
	if t.queue != nil {
		t.queue.taken(t.rid, steers)
	}
}

// precedeReply 在当前这条回复还没开口时把插话排到它前面:在它这里断开只会留下一条空回复。它一帧都
// 还没发过,号因此照样排在插话之后。交回 false 时照常断开。与桌面端 chat_svc.precedeReply 同一个
// 判据。调用方持有 t.mu。
func (t *turnTranscript) precedeReply(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	if !t.acc.Empty() {
		return false
	}
	users, err := t.port.PrecedeReply(ctx, t.msg, t.queue.rows(t.rid, steers))
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.precedeReply: persist failed; delivered messages follow an empty reply",
			zap.Int64("messageId", t.msg.ID), zap.Int("steers", len(steers)), zap.Error(err))
		return false
	}
	t.opening = nil
	for _, user := range users {
		_, _ = t.publishDurable(ctx, user, true)
	}
	t.delivered(steers)
	return true
}

// checkpoint 把此刻的累积状态落库(只写变化的块行)。这是在途那一轮唯一的抗崩溃
// 手段(决策 5):宿主在轮中消失时,checkpoint 过的块留下,没 checkpoint 的尾巴丢失。
func (t *turnTranscript) checkpoint(ctx context.Context) {
	// 轮内只发已经定稿的那些帧 —— 结尾还会继续长的正文块与消息级派生帧留给收口那一发。
	t.checkpointMessage(ctx, t.msg, t.acc, false)
}

// checkpointMessage 把 msg 推进到 acc 此刻的状态落库,再取号发布。final 与 publishDurable
// 同义:已收口的消息按收口口径发。
//
// 只编码、只写自上一次成功 checkpoint 以来新增与被改动的块(acc.PrepareCheckpoint):
// checkpoint 是每个 ToolResult 一次的高频调用,整份重编码 + 整份差分让一轮成本 O(N²)
// (实测一条消息被 checkpoint 840 次)。与桌面端 chat_svc.checkpointAssistantNew 同一条路。
func (t *turnTranscript) checkpointMessage(
	ctx context.Context, msg *transcript_entity.Message, acc *turn.Accumulator, final bool,
) {
	cp, err := acc.PrepareCheckpoint(msg.BlocksJSON)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.checkpoint: encode failed",
			zap.Int64("messageId", msg.ID), zap.Error(err))
		return
	}
	prev := msg.BlocksJSON
	msg.BlocksJSON = cp.BlocksJSON
	if err := t.port.UpsertBlocks(ctx, msg, checkpointRows(msg.ID, cp), cp.TruncateFrom); err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.checkpoint: persist failed",
			zap.Int64("messageId", msg.ID), zap.Error(err))
		// 落库失败时把内存正文退回上一次落库的那份,写集合不提交:下一次 checkpoint
		// 照样交出这些块。
		msg.BlocksJSON = prev
		return
	}
	acc.CommitCheckpoint(cp)
	// 块落了库才轮到取号(决策 3)。
	_, _ = t.publishDurable(ctx, msg, final)
}

// checkpointRows 把写集合里变了的块编成块行(没有变化的块时为 nil:只写元数据行)。
func checkpointRows(messageID int64, cp *turn.Checkpoint) []*transcript_entity.MessageBlock {
	if len(cp.Changed) == 0 {
		return nil
	}
	rows := make([]*transcript_entity.MessageBlock, 0, len(cp.Changed))
	for _, c := range cp.Changed {
		rows = append(rows, transcript_entity.BlockRow(messageID, c.Idx, c.Block))
	}
	return rows
}

// finish 收口本轮:正文定稿,并把这一轮的模型 / 用量 / 计时 / 错误写在同一行上。
// 取值来自这一轮自己的终态帧 —— fanout 就着同一条事件流量出来的那一份。
func (t *turnTranscript) finish(ctx context.Context, frame wire.RunResultDoneFrame) {
	if t == nil {
		return
	}
	if t.release != nil {
		// 先登记、后取锁:defer 后进先出,放手发生在 t.mu 解开之后,会话表的锁不嵌在转录锁里。
		defer t.release()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.finished {
		// StartTurn 替这一轮占着编号,最后一次发布(下面的 appendReported)之后才放开。
		defer t.port.ReleaseFrames(t.msg.SessionID)
	}
	// 还挂着的审批卡此后没人答得了(与桌面端 turnRun.closeApprovals 同一口径):标成 expired 随
	// 收口一起落库。卡若留在被插话分段收口的前一条消息里,收口那一发够不着它,
	// 在这里写回它所属的那一条。
	t.finished = true
	for _, card := range t.approvals {
		if card.blk.Status != "pending" {
			continue
		}
		card.acc.MutateBlock(card.blk, func() { card.blk.Status = "expired" })
		if card.msg != t.msg {
			t.persistApproval(ctx, card)
		}
	}
	if !isClosed(t.done) {
		close(t.done)
	}
	if t.settle != nil {
		t.settle.Stop()
		t.settle = nil
	}
	// 回复还空着就收场:插话排在它前面。
	if len(t.pendingSteers) > 0 && (t.joinOpening(ctx, t.pendingSteers) || t.precedeReply(ctx, t.pendingSteers)) {
		t.pendingSteers = nil
	}
	// 还攒着的插话排在这一轮的回复之后:defer 让它在回复发布之后、mu 解开之前跑,回复没落成
	// 时也一样。
	defer t.appendReported(ctx)
	// 收口只写相对已落库版本变了的块,不整条删了重插(与桌面端 persistAssistantFinal 同一条路)。
	final := t.acc.Finalize()
	if cutShort(frame) {
		transcripthandlers.SettleInterruptedTurnCards(t.acc, final)
	}
	cp, err := t.acc.PrepareFinalCheckpoint(t.msg.BlocksJSON, final)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.turnTranscript.finish: encode failed",
			zap.Int64("messageId", t.msg.ID), zap.Error(err))
		return
	}
	t.msg.BlocksJSON = cp.BlocksJSON
	t.msg.Model = frame.Model
	t.msg.ErrorText = frame.StopErrMsg
	t.msg.DurationMs = frame.DurationMs
	t.msg.FirstTokenMs = frame.FirstTokenMs
	t.msg.TokensPerSec = frame.TokensPerSec
	transcript.ApplyFinalUsage(t.msg, (*provider.Usage)(frame.Usage), transcript.FinalUsage{DeriveTotalInput: true})
	if err := t.port.FinishTurn(ctx, t.msg, checkpointRows(t.msg.ID, cp), cp.TruncateFrom); err != nil {
		// 收口是这一轮正文的最后一次落库机会:失败即丢,按 Error 记(与桌面端 runTurn 同口径)。
		logger.Ctx(ctx).Error("handlers.turnTranscript.finish: persist failed",
			zap.Int64("sessionId", t.msg.SessionID), zap.Int64("assistantMsgId", t.msg.ID), zap.Error(err))
		return
	}
	t.acc.CommitCheckpoint(cp)
	// 收口:正文定稿,连同消息级派生帧(usage / done)一起发出去。
	_, _ = t.publishDurable(ctx, t.msg, true)
}

// appendReported 记下到收口还攒着的插话:后面再没有内容,直接排在收口的回复之后,不为它们另开
// 一条空回复。它们已经被引擎取走了,丢掉就是用户打的字进了模型却没进转录;写不进去只能记下来。
func (t *turnTranscript) appendReported(ctx context.Context) {
	if len(t.pendingSteers) == 0 {
		return
	}
	steers := t.pendingSteers
	t.pendingSteers = nil
	if t.joinOpening(ctx, steers) {
		return
	}
	users, err := t.port.AppendUserMessages(ctx, t.msg.SessionID, t.queue.rows(t.rid, steers))
	if err != nil {
		logger.Ctx(ctx).Error("handlers.turnTranscript.appendReported: persist failed; delivered messages missing from the transcript",
			zap.Int64("sessionId", t.msg.SessionID), zap.Int64("assistantMsgId", t.msg.ID),
			zap.Int("steers", len(steers)), zap.Error(err))
		if t.queue != nil {
			t.queue.table.NotWritten(t.rid, steers)
		}
		return
	}
	for _, user := range users {
		_, _ = t.publishDurable(ctx, user, true)
	}
	t.delivered(steers)
}

// finishedCards 改写住在**已收口消息**里的后台任务派遣卡(subagent_state 块),并把改动作为
// 持久帧推出去。
//
// 后台任务有权活过发起它的那一轮,它的终态却只在之后才到:自主续轮的 CompletedTask,或并进
// 别人那一轮的一条 SubagentDone。卡早已随发起它的那条消息落库,过不了当前这一轮的累加器;
// 不走这里,agentred 落库的那张卡就永远停在 running —— 对端补齐、控制台读到的都是它
// (spec 2026-10-27-agrctl-send-subagent-card,Problem 7)。
//
// 它实现 turn.SubagentFlipper,由共用的 SubagentDone handler 在本轮找不到那张卡时调用;
// 桌面端的同位实现是 chat_svc.subagentFlipperAdapter。
//
// 落库走 TranscriptPort.Checkpoint:差分只写那一张卡的块行。发布只交出这次改动真正变了的
// 那几帧 —— 那条消息其余的帧早在它收口时就发过了,重发就是对端转录里的「重」。
//
// 它只认对话身份与推送出口,不依附任何一轮:父轮早已收口、此刻没有轮在跑时,照样能拿
// 这两样造一个来用。
type finishedCards struct {
	finder         SubagentCardPort
	settler        SubagentCardSettlePort
	port           TranscriptPort
	conversationID string
	publish        func(frame wire.EventFrame)
}

var _ turn.SubagentFlipper = (*finishedCards)(nil)

// FlipSubagentStatus 见 turn.SubagentFlipper:把 toolCallID 那张卡改成 status,summary 非空时
// 一并写入(只触碰这两格,与桌面端 transcript_repo.FlipSubagentInBlockData 同口径);agrctl
// 绑定的卡按它的写入分工来(transcripthandlers.FlipAgrctlCard)。
//
// taskID 在这里用不上:按 task_id 找回原卡是给跨轮恢复(SendMessage 换了新 tool call)那一段
// 用的,而 agentred 不认领跨轮恢复(见 ResumeSubagentByTaskID),恢复段的卡就挂在它自己的
// tool call 上,按 toolCallID 找得到。
func (c *finishedCards) FlipSubagentStatus(ctx context.Context, toolCallID, _, status, summary string) error {
	if status == "" {
		return nil
	}
	_, err := c.patchFor(ctx, toolCallID, status, func(card *transcriptblocks.SubagentStateBlock) bool {
		if card.Origin == agentruntime.SubagentOriginAgrctl {
			return transcripthandlers.FlipAgrctlCard(card, status, summary)
		}
		if card.Status == status && (summary == "" || card.Summary == summary) {
			return false
		}
		card.Status = status
		if summary != "" {
			card.Summary = summary
		}
		return true
	})
	return err
}

// ResumeSubagentByTaskID 见 turn.SubagentFlipper。agentred 不认领跨轮恢复:按 task_id 定位一张
// 更早的卡,共用仓储没有给出这一格(桌面端走的是 transcript_repo 里不导出的扫描)。交回空串,
// 共用 handler 据此退回「在本轮另起一块」—— 与接这条通路之前的行为一致。
func (c *finishedCards) ResumeSubagentByTaskID(context.Context, string, string) (string, error) {
	return "", nil
}

// Patch 找回承载 toolCallID 那张派遣卡的已收口消息,交给 mutate 就地改写;mutate 交回 false
// 表示没有改动,此时既不落库也不发布。交回是否找到了那张卡。
//
// 它是 agentred 上「轮外更新一张派遣卡」的入口:落库只写那一张卡的块行,发布只交出这次
// 改动真正变了的帧(台账由改写前的正文现场种出来)。其它块原样留在原位,不经解码重编。
func (c *finishedCards) Patch(
	ctx context.Context, toolCallID string, mutate func(card *transcriptblocks.SubagentStateBlock) bool,
) (bool, error) {
	return c.patchFor(ctx, toolCallID, "", mutate)
}

// patchFor 同 Patch,update 是这次改写写下的状态(不带结果的改写为空):同一条对话里几张卡共用
// toolCallID 时,改的是按共用规则能接住它的那张(SubagentCardPort.FindSubagentCardFor)。
func (c *finishedCards) patchFor(
	ctx context.Context, toolCallID, update string, mutate func(card *transcriptblocks.SubagentStateBlock) bool,
) (bool, error) {
	return c.rewriteFor(ctx, toolCallID, update, func(stored []blocks.StoredBlock, index int, card *transcriptblocks.SubagentStateBlock) ([]blocks.StoredBlock, bool, error) {
		if !mutate(card) {
			return stored, false, nil
		}
		encoded, err := blocks.Encode(card)
		if err != nil {
			return stored, false, err
		}
		stored[index] = encoded
		return stored, true, nil
	})
}

// Settle 把 toolCallID 那张卡按共用的收尾规则改成终态(agent 进程已不在),并把改动作为持久帧
// 取号、发布。交回是否改了卡:找不到卡、卡已有结果时都是 false,且既不取号也不发布。
//
// 落库走 settler(原始 JSON 写入,保留未知字段),所以这里不经 rewrite 的「解码重编」;取号与
// 发布的口径与 rewrite 一致 —— 台账由改写前的正文现场种出来,只交出变了的帧。publish 为 nil
// (启动清理时没有对端在线)也取号:之后重连的桌面端从台账里按游标补得到这次改动。
func (c *finishedCards) Settle(ctx context.Context, toolCallID string) (bool, error) {
	if c == nil || c.settler == nil || toolCallID == "" {
		return false, nil
	}
	return c.settleWith(ctx, toolCallID,
		func(ctx context.Context) (*transcript_entity.Message, error) {
			return c.finder.FindSubagentCard(ctx, c.conversationID, toolCallID)
		},
		func(ctx context.Context) (bool, error) {
			return c.settler.SettleSubagentCard(ctx, c.conversationID, toolCallID)
		})
}

// settleWith 是 Settle 与 CardSettler.SettleListed 共用的收尾:在对话锁里 find 读出改写前的那条
// 消息,settle 落库,再读一次、把变了的帧取号发布。find 交回 nil 时不调 settle。
func (c *finishedCards) settleWith(
	ctx context.Context, toolCallID string,
	find func(context.Context) (*transcript_entity.Message, error), settle func(context.Context) (bool, error),
) (bool, error) {
	unlock := lockFinishedCards(c.conversationID)
	defer unlock()
	before, err := find(ctx)
	if err != nil || before == nil {
		return false, err
	}
	c.port.HoldFrames(before.SessionID)
	defer c.port.ReleaseFrames(before.SessionID)
	changed, err := settle(ctx)
	if err != nil || !changed {
		return false, err
	}
	after, err := find(ctx)
	if err != nil || after == nil {
		return true, err
	}
	c.publishRewritten(ctx, before, after, toolCallID)
	return true, nil
}

// CardSettler 是 finishedCards 收尾的对外入口:daemon 在启动清理、进程退出与停止里用它收尾卡,
// 不依附任何一轮。Publish 为 nil = 没有对端在线,只取号不发布。
//
// Settle 按 tool_call_id 找卡(停止请求只认得它),用 Cards / Settler;SettleListed 按清单给出的块
// 身份收尾,用 Open。
type CardSettler struct {
	Cards      SubagentCardPort
	Settler    SubagentCardSettlePort
	Open       SubagentOpenCardPort
	Transcript TranscriptPort
	Publish    func(frame wire.EventFrame)
}

// Settle 收尾 conversationID 里 toolCallID 那张卡,见 finishedCards.Settle。
func (s CardSettler) Settle(ctx context.Context, conversationID, toolCallID string) (bool, error) {
	cards := &finishedCards{
		finder: s.Cards, settler: s.Settler, port: s.Transcript,
		conversationID: conversationID, publish: s.Publish,
	}
	return cards.Settle(ctx, toolCallID)
}

// SettleListed 收尾清单交出的那一张卡(按它的块身份,不按 tool_call_id 另找:同一条对话里几张卡
// 可能共用一个 tool_call_id,按它找只认得最新的那张)。取号与发布同 Settle。
func (s CardSettler) SettleListed(ctx context.Context, conversationID string, card UnfinishedSubagentCard) (bool, error) {
	if s.Open == nil || card.ToolCallID == "" {
		return false, nil
	}
	cards := &finishedCards{port: s.Transcript, conversationID: conversationID, publish: s.Publish}
	return cards.settleWith(ctx, card.ToolCallID,
		func(ctx context.Context) (*transcript_entity.Message, error) {
			return s.Open.FindUnfinishedCardMessage(ctx, conversationID, card)
		},
		func(ctx context.Context) (bool, error) {
			return s.Open.SettleUnfinishedSubagentCard(ctx, conversationID, card)
		})
}

// Inject 把一批注入方事件(见 ctlbind:agrctl 绑定的 Subagent 帧与嵌套的 ToolCall / ToolResult)
// 写回承载 toolCallID 那张派遣卡的已收口消息:overlay 按写入分工补上,嵌套步骤追加在消息末尾。
//
// 事件走的是在途那一轮用的同一张 dispatcher 表,不另写一套「哪种事件落哪种块」。办法是
// 把原消息里这张卡(以及它已有的嵌套步骤)种进一个新累加器再投递:嵌套事件按 ID 去重由
// handler 保证,所以重复投递不会再追加;种进去的卡才让 handler 认得「这里已有 agrctl overlay」。
// 累加器末尾比种入时多出来的块就是新增的嵌套步骤。
func (c *finishedCards) Inject(ctx context.Context, toolCallID string, events []agentruntime.Event) (bool, error) {
	return c.rewrite(ctx, toolCallID, func(stored []blocks.StoredBlock, index int, card *transcriptblocks.SubagentStateBlock) ([]blocks.StoredBlock, bool, error) {
		before, err := blocks.Encode(card)
		if err != nil {
			return stored, false, err
		}
		acc := turn.New()
		acc.AddBlock(card, "subagent_state:"+toolCallID)
		if err := seedNestedBlocks(acc, stored, toolCallID); err != nil {
			return stored, false, err
		}
		seeded := len(acc.Snapshot())
		dispatcher := transcript.NewTurnDispatcher(transcript.Adapters{})
		turnCtx := &turn.TurnContext{Waits: turn.NewWaitTracker()}
		for _, ev := range events {
			if err := dispatcher.Apply(ctx, ev, acc, discardEmitter{}, turnCtx); err != nil {
				logger.Ctx(ctx).Warn("handlers.finishedCards.Inject: dispatcher apply failed",
					zap.String("conversationId", c.conversationID), zap.String("toolUseId", toolCallID), zap.Error(err))
			}
		}
		final := acc.Finalize()
		changed := false
		if after, err := blocks.Encode(card); err != nil {
			return stored, false, err
		} else if string(after.Data) != string(before.Data) {
			stored[index], changed = after, true
		}
		for _, added := range final[seeded:] {
			encoded, err := blocks.Encode(added)
			if err != nil {
				return stored, false, err
			}
			stored, changed = append(stored, encoded), true
		}
		return stored, changed, nil
	})
}

// seedNestedBlocks 把原消息里挂在 parentToolCallID 下的嵌套步骤按原顺序种进累加器。
func seedNestedBlocks(acc *turn.Accumulator, stored []blocks.StoredBlock, parentToolCallID string) error {
	for _, sb := range stored {
		if sb.Type != (transcriptblocks.NestedToolUseBlock{}).Type() &&
			sb.Type != (transcriptblocks.NestedToolResultBlock{}).Type() {
			continue
		}
		decoded, err := blocks.Decode(sb)
		if err != nil {
			return err
		}
		switch b := decoded.(type) {
		case *transcriptblocks.NestedToolUseBlock:
			if b.ParentToolCallID == parentToolCallID {
				acc.AddToolUse(b, "")
			}
		case transcriptblocks.NestedToolUseBlock:
			if b.ParentToolCallID == parentToolCallID {
				acc.AddToolUse(&b, "")
			}
		case *transcriptblocks.NestedToolResultBlock:
			if b.ParentToolCallID == parentToolCallID {
				acc.AddToolResult(b)
			}
		case transcriptblocks.NestedToolResultBlock:
			if b.ParentToolCallID == parentToolCallID {
				acc.AddToolResult(&b)
			}
		}
	}
	return nil
}

// rewrite 是轮外改写一条已收口消息的公共部分:找回承载 toolCallID 那张卡的消息,把它的块
// 与卡的一份副本交给 edit,edit 交回新的块列表与是否有改动;有改动才落库(只写变化的块行)
// 并发布变了的持久帧,其余不动。交回是否找到了那张卡。
func (c *finishedCards) rewrite(
	ctx context.Context, toolCallID string,
	edit func(stored []blocks.StoredBlock, index int, card *transcriptblocks.SubagentStateBlock) ([]blocks.StoredBlock, bool, error),
) (bool, error) {
	return c.rewriteFor(ctx, toolCallID, "", edit)
}

// findCard 找回状态为 update 的改写会落到的那张卡所在的消息。不带结果的改写(update 为空)
// 就是 FindSubagentCard 那一张。
func (c *finishedCards) findCard(ctx context.Context, toolCallID, update string) (*transcript_entity.Message, error) {
	if update == "" {
		return c.finder.FindSubagentCard(ctx, c.conversationID, toolCallID)
	}
	return c.finder.FindSubagentCardFor(ctx, c.conversationID, toolCallID, update)
}

// rewriteFor 同 rewrite,找卡按状态为 update 的改写挑(见 patchFor)。
func (c *finishedCards) rewriteFor(
	ctx context.Context, toolCallID, update string,
	edit func(stored []blocks.StoredBlock, index int, card *transcriptblocks.SubagentStateBlock) ([]blocks.StoredBlock, bool, error),
) (bool, error) {
	if c == nil || toolCallID == "" {
		return false, nil
	}
	// 读-改-写整段在这条对话的锁下:注入 RPC 各在自己的协程里跑,同一条消息里的两张卡
	// (两条后台 send)、或一次注入与 fanout 的轮外翻转并发改写时,后写的那一发不能盖掉
	// 先写的(与桌面端仓储 transcript_repo.lockForSession 同一要求)。
	unlock := lockFinishedCards(c.conversationID)
	defer unlock()
	msg, err := c.findCard(ctx, toolCallID, update)
	if err != nil || msg == nil {
		return false, err
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(msg.BlocksJSON), &stored); err != nil {
		return true, err
	}
	index, card, err := subagentCardAt(stored, toolCallID)
	if err != nil || index < 0 {
		return index >= 0, err
	}
	stored, changed, err := edit(stored, index, card)
	if err != nil || !changed {
		return true, err
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return true, err
	}
	before := *msg
	msg.BlocksJSON = string(body)
	c.port.HoldFrames(msg.SessionID)
	defer c.port.ReleaseFrames(msg.SessionID)
	if err := c.port.Checkpoint(ctx, msg, before.BlocksJSON); err != nil {
		return true, err
	}
	c.publishRewritten(ctx, &before, msg, toolCallID)
	return true, nil
}

// publishRewritten 把 before → msg 这次改写变了的持久帧取号并发布。台账种成「改写前的正文已经
// 全部发过」:它确实发过 —— 那条消息收口时整条都发了。
func (c *finishedCards) publishRewritten(ctx context.Context, before, msg *transcript_entity.Message, toolCallID string) {
	// 种台账走同一只 publisher 的记忆投影:改写只动了一张卡,下面投影改写后的正文时其余的块
	// 原样复用。
	publisher := transcript.NewFramePublisher()
	seeded, err := publisher.Project(c.conversationID, before)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.finishedCards.publishRewritten: project previous body failed; frames withheld",
			zap.Int64("messageId", msg.ID), zap.String("toolUseId", toolCallID), zap.Error(err))
		return
	}
	publisher.Commit(seeded)
	_, _ = publishMessageFrames(ctx, c.port, publisher, c.publish, c.conversationID, msg, true)
	logger.Ctx(ctx).Info("handlers.finishedCards.publishRewritten: subagent card message rewritten",
		zap.String("conversationId", c.conversationID), zap.Int64("messageId", msg.ID),
		zap.String("toolUseId", toolCallID))
}

// finishedCardLocks 是 finishedCards 轮外改写的对话级锁:conversation_id → *sync.Mutex。
// 它在包级,因为 RuntimeHandlers 每条连接一份,而同一条对话的改写可能从不同连接进来。
// 锁随对话常驻,对话数实践上有限(同 transcript_repo.sessionMutexes)。
var finishedCardLocks sync.Map

func lockFinishedCards(conversationID string) func() {
	v, _ := finishedCardLocks.LoadOrStore(conversationID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// subagentCardAt 在一条消息的块里找 parent_tool_call_id==toolCallID 的那张派遣卡,交回它的
// 下标与解出来的一份副本;找不到下标是 -1。
func subagentCardAt(stored []blocks.StoredBlock, toolCallID string) (int, *transcriptblocks.SubagentStateBlock, error) {
	for index, sb := range stored {
		if sb.Type != (transcriptblocks.SubagentStateBlock{}).Type() {
			continue
		}
		decoded, err := blocks.Decode(sb)
		if err != nil {
			return -1, nil, err
		}
		var card transcriptblocks.SubagentStateBlock
		switch v := decoded.(type) {
		case *transcriptblocks.SubagentStateBlock:
			card = *v
		case transcriptblocks.SubagentStateBlock:
			card = v
		default:
			continue
		}
		if card.ParentToolCallID == toolCallID {
			return index, &card, nil
		}
	}
	return -1, nil, nil
}
