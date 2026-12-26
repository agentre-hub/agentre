package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// autonomousTurnRun 承载 driveAutonomousTurn 一轮自主续轮期间的全部可变状态。
// 它**刻意不复用 turnRun**:两条路径的收尾
// 语义不同(前台/全量 subagent 翻转、usage 覆盖口径、无 anchor / 无自动接续、多两发
// 终态事件),合并会把历史上踩出来的差异抹平。
type autonomousTurnRun struct {
	svc *chatSvc

	sessionID int64
	be        *engine_profile_entity.Backend
	at        agentruntime.AutonomousTurn
	sess      *chat_entity.Session
	// usage 把这一轮花掉的 token 记进账本。
	usage *turnUsage

	// early 是先于开头那一行到的卡片改写,见 precedesOpening。
	early    []agentruntime.Event
	first    agentruntime.Event
	hasFirst bool
	prelude  *agentruntime.ConsumedSteer
	// opening 是用户开这一轮的那几条,落成开头的一行;后台任务等引擎自发的一轮为空。
	opening []agentruntime.ConsumedSteer
	// queuedIDs 是 opening 里那几条的排队编号,随开轮告诉界面收掉它们。
	queuedIDs []string
	// openingClosed 见 turnRun。
	openingClosed bool

	userMsg      *chat_entity.Message
	assistantMsg *chat_entity.Message
	completedRef *CompletedTaskRef
	stream       string
	// live / releaseLive 是这一轮所在的流的登记,落行(emitStarted)时才有,见 live_snapshot.go。
	live        *liveStream
	releaseLive func()

	acc           *turn.Accumulator
	dispEmit      *dispatcherEmitter
	turnCtx       *turn.TurnContext
	segmentStart  time.Time
	pendingSteers []agentruntime.ConsumedSteer
	// userRow 持久帧里最近那条用户消息,它的图片单独到。见 attachDurableImage。
	userRow     durableUserRow
	eventOrigin *pluginevents.Origin

	// previews 是远端执行那一路的**预览帧**流(见 preview_stream.go)。自主续轮同样
	// 是一条运行中的轮次:宿主为它发的逐 token 增量是预览帧(agentred 在
	// forwardAutonomousTurn 里显式打 Preview),而 at.Events 上到达的是宿主实时发布
	// 的持久帧。非 nil 时这一轮分工:预览帧负责呈现,持久帧负责转录。本机执行时它是
	// nil,一条流两件事都干,与今天逐字一致。
	previews <-chan agentruntime.Event
	// previewAcc 是预览帧用完即弃的累加器:呈现要的那点上下文攒在它里面,它不落库。
	previewAcc *turn.Accumulator
	// durableCtx 是持久帧那一路自己的轮上下文。理由同 turnRun.durableCtx:持久帧只
	// 累积、不产生宿主副作用,拿同一个 turnCtx 再走一遍会把已经答完的待决策挂回去。
	durableCtx *turn.TurnContext
	// cards 持久帧那一路的子代理卡帧路由,见 durableCards。
	cards *durableCards

	// lazy 这一轮等第一次真正有内容才落行(开轮时定下,见 opensLazily)。
	lazy bool
	// unopened 懒开的这一轮还没落行:没有消息行、会话没翻 running、前端没收到开轮。
	// 第一帧真正给本轮添块的帧到来时落行并清掉它(openOnContent)。
	unopened bool
	// openFailed 懒开落行失败:失败处置已做完(会话翻 error、事件流已抽干),此后的帧一律丢弃。
	openFailed bool
}

// opensLazily 报这一轮要不要等到第一次有内容才落行。
//
// 只有补齐轮(TriggerCatchUp)这样做:远端父轮结束后 agentred 改写原消息里那张 agrctl 卡,
// 变化的块以新 seq 的持久帧发来,桌面端没有在飞的轮就开出一条补齐轮 —— 这些帧全被写回
// 更早那条消息(durableCards),这一轮自己什么都没有。先落行就是一行空 assistant、一条
// 「补齐」分隔、一个停在 running 的会话(r2 报告 R5)。懒开靠持久帧那一路「先累积、后落行」
// 不产生宿主副作用,所以只在两级帧那一路(previews 非 nil;补齐只发生在远端执行)成立。
//
// 其余照旧立刻落行:真·自主续轮(background_task 等)是 CLI 真跑的一轮;带发起方标记的
// 那一轮要先落用户行(R18);本地有派发时建下、还在飞的那一行时,补齐要立刻认领它
// (adoptInFlightAssistant)。判不出有没有可认领的那一行时也照旧,失败处置归 open。
//
// 那一行属于本进程里一轮还没收尾的用户轮时不认领:它有主,那一轮自己会定稿它。远端先说完
// 「这一轮结束」,紧跟着子代理的卡片改写,桌面端这时往往还在收尾。
func (t *autonomousTurnRun) opensLazily(ctx context.Context) bool {
	if t.at.Trigger != remote.TriggerCatchUp || t.prelude != nil || t.previews == nil {
		return false
	}
	latest, err := transcript_repo.Message().LatestAssistant(ctx, t.sessionID)
	if err != nil {
		return false
	}
	if !assistantRowStillInFlight(latest) {
		return true
	}
	owner := t.svc.activeTurn(t.sessionID)
	return owner != nil && owner.finalSaveOf(latest.ID) != nil
}

// open 落这一轮的消息行、翻 running、告诉前端开了一轮,并起第一个分段。交回 false 表示
// 落库失败:失败处置(会话翻 error、推错误事件、中断、抽干事件流、交还排着的消息)已经做完。
func (t *autonomousTurnRun) open(ctx context.Context) bool {
	if err := t.persistTurnMessages(ctx); err != nil {
		logger.Ctx(ctx).Error("chat_svc: driveAutonomousTurn persist assistant failed",
			zap.Int64("sessionId", t.sessionID), zap.Error(err))
		t.openFailed = true
		t.svc.failAutonomousTurnPersist(ctx, t.sess, t.be, err, t.usage, t.at.Events, t.at.TurnToken)
		t.abandonOwed(context.WithoutCancel(ctx), nil)
		return false
	}
	t.unopened = false
	t.emitStarted(ctx)
	t.initSegment()
	if t.cards != nil {
		t.cards.liveStream = t.stream
	}
	t.settleCompletedTask(ctx)
	return true
}

// settleCompletedTask 把触发本轮的那个后台任务的终态落到它的派遣卡上。
//
// 必须赶在消费本轮事件之前:完成是这一轮的起因,而主代理可能就在这一轮里用 SendMessage
// 把同一个任务又叫起来。拖到收尾再写,晚到的「完成」会盖掉恢复写下的 running,子代理
// 还在跑、卡片却显示已完成(sess-5258)。agentred 的 forwardAutonomousTurn 是同一次序。
//
// 派遣卡住在更早的消息里,过不了 per-turn accumulator,只能定向重写持久化态。与「完成帧
// 落在别人的轮里」同一条路(落库 → 按实际翻到的那张卡镜像 → 收敛 bgRunning):SendMessage
// 恢复的那一段带的是新 tool call,仓储要靠 task_id 找回原卡,界面也得按原卡的 id 翻
// (sess-4198)。completedRef 为 nil(含 remote 不携带 CompletedTask 的情形)时跳过。
func (t *autonomousTurnRun) settleCompletedTask(ctx context.Context) {
	if t.completedRef == nil {
		return
	}
	// 任务已经完成是事实,不随本轮取消而作废:去掉 cancel 信号但保留 DB 句柄。
	settleCtx := context.WithoutCancel(ctx)
	flipper := subagentFlipperAdapter{svc: t.svc, sess: t.sess, stream: t.stream}
	// completedRef 只在 at.CompletedTask 非空时建立,task_id 直接从那里取。
	if err := flipper.FlipSubagentStatus(settleCtx, t.completedRef.ToolCallID, t.at.CompletedTask.TaskID,
		t.completedRef.Status, t.completedRef.Summary); err != nil {
		logger.Ctx(settleCtx).Warn("chat_svc.driveAutonomousTurn: FlipSubagentStatus failed",
			zap.Int64("sessionId", t.sessionID),
			zap.String("toolUseId", t.completedRef.ToolCallID),
			zap.Error(err))
	}
}

// refreshSession 重读这条会话;读不到时留着手上那份。
func (t *autonomousTurnRun) refreshSession(ctx context.Context) {
	sess, err := chat_repo.Session().Find(ctx, t.sessionID)
	if err != nil || sess == nil {
		logger.Ctx(ctx).Warn("chat_svc.autonomousTurnRun: reload session failed; keeping the snapshot taken at turn start",
			zap.Int64("sessionId", t.sessionID), zap.Error(err))
		return
	}
	t.sess = sess
}

// settlesActiveSession 报懒开、到收尾都没落行的这一轮该不该在收尾时落行:会话在库里还停在
// running / waiting,而本进程里没有别的一轮在管它。这时这一轮的终态就是它唯一会到来的终态
// —— 典型是桌面端在远端一轮中途退出、重开后补齐接回来的那一轮,剩下的帧全写回了更早的卡。
// 不落行,会话永远停在 running,截断理由(StopErr)也没处可看。会话本来就空闲时不落:没有
// 要收的东西,把截断报成一条错误回合是假失败。
func (t *autonomousTurnRun) settlesActiveSession(ctx context.Context) bool {
	if _, busy := t.svc.activeCancels.Load(t.sessionID); busy {
		return false
	}
	t.refreshSession(ctx)
	return t.sess.AgentStatus == "running" || t.sess.AgentStatus == "waiting"
}

// openOnContent 交回这一轮此刻有没有行可写。懒开的一轮还没落行时,hasContent 为真才落行。
func (t *autonomousTurnRun) openOnContent(ctx context.Context, hasContent bool) bool {
	if !t.unopened {
		return true
	}
	if t.openFailed || !hasContent {
		return false
	}
	return t.open(ctx)
}

// openFor 让懒开的一轮以 steer 这一行开头:它前面到的卡片改写都写回了更早的消息。
func (t *autonomousTurnRun) openFor(ctx context.Context, steer agentruntime.ConsumedSteer) {
	t.opening = []agentruntime.ConsumedSteer{steer}
	t.queuedIDs = t.svc.settleMatched(t.sessionID, steer.Text)
	t.open(ctx)
}

// addsBlock 报一帧单独落进一只空累加器会不会长出块。懒开的一轮还没落行时,预览帧靠它判断
// 「这一轮开始有内容了」:此刻呈现那一路的累加器本来就是空的,判断与真落进去一致。一次性
// 累加器配丢弃发射器,不产生宿主副作用(同持久帧那一路)。
func (t *autonomousTurnRun) addsBlock(ctx context.Context, ev agentruntime.Event) bool {
	probe := turn.New()
	_ = t.svc.dispatcher.Apply(ctx, ev, probe, discardEmitter{}, &turn.TurnContext{Waits: turn.NewWaitTracker()})
	return !probe.Empty()
}

// trigger 是这一轮的来由;回答排队消息的一轮由用户发起,没有。
func (t *autonomousTurnRun) trigger() string {
	if len(t.at.Queued) > 0 {
		return ""
	}
	return t.at.Trigger
}

// persistTurnMessages 事务建 assistant 行(R18 下先建 user 行)并把会话翻 running。
func (t *autonomousTurnRun) persistTurnMessages(ctx context.Context) error {
	t.assistantMsg = &chat_entity.Message{
		SessionID:         t.sessionID,
		DeviceFingerprint: t.be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
		// 「这一轮是被什么起的」要跟着这一行落库:结构上非用户发起的轮不止一种,
		// 而它们在转录里长得一模一样,前端要据此决定给用户看哪一句交代(sess-3797)。
		// 注意只写在**新建**的行上 —— 下面 adoptInFlightAssistant 认领的那一行属于
		// 一次用户发起的轮(补齐重放只是把它跑完),它的来源仍然是「用户」。
		TurnTrigger: t.trigger(),
	}
	if t.at.Result != nil && t.at.Result.Model != "" {
		t.assistantMsg.Model = t.at.Result.Model
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		// 补齐重放的一轮可能是**本端自己派发过**的那一轮:派发时这里已经建过一行
		// assistant,断线期间宿主把它跑完了。续写那一行,不另起一行 —— 否则一个
		// prompt 底下挂两个助手回合,其中一个空白无解释(spec 2026-09-07 决策 2)。
		adopted, err := t.adoptInFlightAssistant(txCtx)
		if err != nil {
			return err
		}
		if adopted {
			t.sess.AgentStatus = "running"
			t.sess.NeedsAttention = false
			t.sess.LastMessageAt = time.Now().UnixMilli()
			return chat_repo.Session().Update(txCtx, t.sess)
		}
		nextSeq, err := transcript_repo.Message().NextSeq(txCtx, t.sessionID)
		if err != nil {
			return err
		}
		// R18:浏览器发起的一轮先落 user 行(seq 在 assistant 之前),转录顺序才正确。
		if len(t.opening) > 0 {
			// R18/R21:来源标识必须**写进落库的 block data**,与 Send / consumed-steer
			// 几条同类路径同一个写点(steerUserMessage)。只把它挂在实时事件上的话,刷新 /
			// 重开会话后转录读路径(toChatMessage)读不到来源,那行用户消息看起来像本机自己
			// 打的字;下游 peer 补齐读同一批字段,同样拿不到。R22:本机发起(来源为空)时
			// 这里是 no-op,落库行逐字节不变。
			t.opening = t.svc.withQueuedDetails(t.sessionID, t.opening)
			if t.userMsg, err = t.svc.deliveredUserMessage(t.sess, t.be, t.opening); err != nil {
				return err
			}
			t.userMsg.Seq = nextSeq
			if err := transcript_repo.Message().Create(txCtx, t.userMsg); err != nil {
				return err
			}
			nextSeq++
		}
		t.assistantMsg.Seq = nextSeq
		if err := transcript_repo.Message().Create(txCtx, t.assistantMsg); err != nil {
			return err
		}
		if t.userMsg != nil {
			t.userRow = durableUserRow{claimed: true, messageID: t.userMsg.ID, msg: t.userMsg}
		}
		t.sess.AgentStatus = "running"
		t.sess.NeedsAttention = false
		t.sess.LastMessageAt = time.Now().UnixMilli()
		return chat_repo.Session().Update(txCtx, t.sess)
	})
}

// adoptInFlightAssistant 认领本地那一行「派发时建下、还没定稿」的 assistant,让补齐
// 续写它而不是另起一行(spec 2026-09-07「补齐与本地在飞的那一轮」的第 2 路)。
//
// 三个前提缺一不可:
//   - 这一轮是**补齐重放**(TriggerCatchUp)。真·自主续轮是后端自发的**新**一轮,
//     把它塞进上一轮那一行会把两轮内容并成一条。
//   - 重放的头一帧不是发起方标记(prelude 为 nil)。带标记的那一路是「别的对端在一条
//     空闲会话上开了新一轮」(R18),本地本来就没有这一轮,该新建。
//   - 本地最后那一行 assistant 既没定稿、也还没落过正文(见 assistantRowStillInFlight)。
//     懒开的一轮在开轮时已经判过没有这样一行(opensLazily),落行时不再认领 —— 那时最后
//     一行可能已经是之后另起的一轮。
//
// 交回 true 表示已把 t.assistantMsg 指到那一行上,调用方不再新建。
func (t *autonomousTurnRun) adoptInFlightAssistant(ctx context.Context) (bool, error) {
	if t.lazy || t.at.Trigger != remote.TriggerCatchUp || t.prelude != nil {
		return false, nil
	}
	latest, err := transcript_repo.Message().LatestAssistant(ctx, t.sessionID)
	if err != nil || latest == nil {
		return false, err
	}
	if !assistantRowStillInFlight(latest) {
		return false, nil
	}
	t.assistantMsg = latest
	if t.at.Result != nil && t.at.Result.Model != "" {
		t.assistantMsg.Model = t.at.Result.Model
	}
	return true, nil
}

// assistantRowStillInFlight 报这一行 assistant 是不是「派发时建下、这一轮还什么都
// 没往里落」。
//
// 两条判据:
//   - 收口那一发写下的那几格(模型 / 耗时 / 错误)都还空着。它们只在 finalize 里被写,
//     有任何一格就说明这一轮已经给过用户交代 —— 补齐不得静默改写它,宁可多一个可
//     解释的回合(spec 2026-09-07「补齐与本地在飞的那一轮」的失败分支)。
//   - 正文块还是空的。补齐重放的只是**游标之后**那一截,而续写用的累加器从空起手:
//     认领一行已经 checkpoint 过内容的消息,下一次 checkpoint 就会把整份正文换成那
//     一截,断线前已落库的块就此消失 —— 那是硬不变量 1 的「漏」,比多一个回合更糟。
//     派发后立刻离线的那一行本来就是空的(spec 2026-09-07 问题 4 的实测:role=assistant、
//     **无块**、error_text 与 model 皆空),这一路要治的正是它。
func assistantRowStillInFlight(m *chat_entity.Message) bool {
	if m == nil || m.Role != "assistant" ||
		m.Model != "" || m.ErrorText != "" || m.DurationMs != 0 {
		return false
	}
	if m.BlocksJSON == "" {
		return true
	}
	var stored []json.RawMessage
	if err := json.Unmarshal([]byte(m.BlocksJSON), &stored); err != nil {
		// 读不懂的正文按「有内容」算:宁可多一个可解释的回合,也不要覆盖掉一行看不清的记录。
		return false
	}
	return len(stored) == 0
}

// emitStarted 经会话级旁路把 per-turn 流名 + 新落的消息行推给前端。
func (t *autonomousTurnRun) emitStarted(ctx context.Context) {
	// 若本自主轮由后台命令完成触发,带上完成任务身份,供前端即时翻转上一条消息里
	// 的 subagent_state 块,随后由 settleCompletedTask 落库定向翻转。remote 转发当前不携带 CompletedTask
	// (v1 已知限制),此处对 nil/空 ToolCallID 全程 no-op。
	t.completedRef = completedTaskRef(t.at)

	t.stream = StreamName(t.sessionID, t.assistantMsg.ID)
	t.live, t.releaseLive = t.svc.openLiveStream(t.sessionID, t.stream, t.assistantMsg.ID)
	// 这一轮的 assistant 行已落库:此后的切换 notice 在桌面端排在它之后,对端同样扣到
	// 本轮收口(finalize 的 publishPeerTurnDone)之后再发,见 peer_notice_hold.go。
	t.at.Queued = t.svc.withQueuedDetails(t.sessionID, t.at.Queued)
	if t.svc.peerTurnOpened(t.sessionID, t.stream) {
		t.svc.publishPeerAutonomousTurnStarted(t.sessionID, t.at.Trigger, t.at.Queued)
	}
	logger.Ctx(ctx).Info("chat_svc: autonomous turn started",
		zap.Int64("sessionId", t.sessionID),
		zap.Int64("assistantMsgId", t.assistantMsg.ID),
		zap.String("trigger", t.at.Trigger))
	// R18:浏览器发起的一轮,把刚落的 user 行随 started 事件带给前端(带来源标识)。
	var userEvents []ChatMessage
	if t.userMsg != nil {
		um, err := toChatMessage(t.userMsg)
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc: driveAutonomousTurn encode user msg failed",
				zap.Int64("sessionId", t.sessionID), zap.Error(err))
		} else {
			um.SessionID = t.sessionID
			// 来源标识不在这里手动覆盖:toChatMessage 已经从**落库的** block data 里读出
			// 它(R17 同款投影,本机/未知为空前端就不渲染,名字缺失保持空由前端回退指纹
			// R19)。手动覆盖会让实时事件即使在落库丢了来源时也照样正确,把「实时对、刷新
			// 就没了」这类分歧藏起来 —— 实时与重载因此共用同一个数据源。
			userEvents = []ChatMessage{um}
		}
	}
	// 会话级旁路:让前端插入新 assistant 行并 openStream 订阅 per-turn 流。
	t.svc.emitter.Emit(ctx, AutonomousStreamName(t.sessionID), ChatStreamEvent{
		Kind:             StreamAutonomousStarted,
		Stream:           t.stream,
		Trigger:          t.trigger(),
		QueuedIDs:        t.queuedIDs,
		UserMessages:     userEvents,
		AssistantMessage: chatMessageForEvent(t.sess, t.assistantMsg),
		CompletedTask:    t.completedRef,
	})
	t.svc.turnHandover.Take(t.sessionID, t.queuedIDs...)
}

// completedTaskRef 交回触发这一轮的那个后台任务的完成身份;不是后台任务完成触发的
// (含 remote 不携带 CompletedTask 的情形)交回 nil。
func completedTaskRef(at agentruntime.AutonomousTurn) *CompletedTaskRef {
	if at.CompletedTask == nil || at.CompletedTask.ToolCallID == "" {
		return nil
	}
	st := at.CompletedTask.Status
	if st == "" {
		st = "completed"
	}
	return &CompletedTaskRef{
		ToolCallID: at.CompletedTask.ToolCallID,
		Status:     st,
		Summary:    at.CompletedTask.Summary,
	}
}

// initSegment 初始化本轮第一个 assistant 分段的轮上下文与计时口径。累加器开轮前就在:
// 懒开的一轮落行之前,持久帧已经往里累积了。
func (t *autonomousTurnRun) initSegment() {
	t.dispEmit = &dispatcherEmitter{svc: t.svc}
	t.turnCtx = t.svc.newTurnContext(t.assistantMsg, t.sess, t.stream, t.be.Type, t.at.ProcessID)
	t.segmentStart = time.Now()
}

// flushPendingSteers 把 pendingSteers 落成「收口当前 assistant + 插 user 行 +
// 开新 assistant」,并整体切换 assistantMsg/acc/segmentStart/turnCtx 这四个字段。
// 与 runTurn 共用 persistConsumedSteers,分段语义两条路径同源。
func (t *autonomousTurnRun) flushPendingSteers(ctx context.Context) {
	if len(t.pendingSteers) == 0 {
		return
	}
	steers := t.pendingSteers
	t.pendingSteers = nil
	if evOrigin := t.svc.queuedEventOrigin(t.sessionID, steers); evOrigin != nil {
		t.eventOrigin = evOrigin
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
		logger.Ctx(ctx).Warn("chat_svc: autonomous steer segmentation failed",
			zap.Int64("sessionId", t.sessionID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.Error(perr))
		t.svc.steersNotWritten(t.sessionID, steers)
		return
	}
	if nextAssistant != nil && payload != nil {
		t.assistantMsg = nextAssistant
		t.acc = turn.New()
		// 呈现那一路也从这个分段起重新攒:两只累加器都是「这一段」的状态。
		t.previewAcc = nil
		t.segmentStart = time.Now()
		t.turnCtx = t.svc.newTurnContext(t.assistantMsg, t.sess, t.stream, t.be.Type, t.at.ProcessID)
		t.live.moveTo(t.assistantMsg.ID)
		t.userRow.landed(payload)
		t.svc.emitter.Emit(ctx, t.stream, *payload)
	}
}

// joinsOpening 见 turnRun 的同名方法。
func (t *autonomousTurnRun) joinsOpening(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	// 补齐重放的一轮没有 Queued:它的开头在宿主那边已经接成一行,帧却是一条条到的。
	fromUser := len(t.at.Queued) > 0 || t.at.Trigger == remote.TriggerCatchUp
	if !fromUser || t.userMsg == nil || t.openingClosed || !t.acc.Empty() {
		return false
	}
	if err := t.svc.joinOpening(ctx, t.sess, t.be, t.stream, t.userMsg, t.assistantMsg, steers); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.joinsOpening: persist failed; delivered messages start their own segment",
			zap.Int64("sessionId", t.sessionID), zap.Int64("userMsgId", t.userMsg.ID), zap.Error(err))
		return false
	}
	t.userRow = durableUserRow{claimed: t.userRow.claimed, messageID: t.userMsg.ID, msg: t.userMsg}
	if t.previewAcc != nil && !t.previewAcc.Empty() {
		t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc) // 见 turnRun
	}
	return true
}

// precedesReply 见 turnRun 的同名方法。
func (t *autonomousTurnRun) precedesReply(ctx context.Context, steers []agentruntime.ConsumedSteer) bool {
	if !t.acc.Empty() {
		return false
	}
	payload, err := t.svc.precedeReply(ctx, t.sess, t.be, t.assistantMsg, steers)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.precedesReply: persist failed; delivered messages follow an empty reply",
			zap.Int64("sessionId", t.sessionID), zap.Int64("assistantMsgId", t.assistantMsg.ID), zap.Error(err))
		return false
	}
	t.openingClosed = true
	if payload == nil {
		return true
	}
	t.userRow.landed(payload)
	t.svc.emitter.Emit(ctx, t.stream, *payload)
	if t.previewAcc != nil && !t.previewAcc.Empty() {
		t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc) // 见 turnRun
	}
	return true
}

// takeTrailingSteers 见 turnRun 的同名方法。
func (t *autonomousTurnRun) takeTrailingSteers(ctx context.Context) []agentruntime.ConsumedSteer {
	steers := t.pendingSteers
	t.pendingSteers = nil
	if origin := t.svc.queuedEventOrigin(t.sessionID, steers); origin != nil {
		t.eventOrigin = origin
	}
	if len(steers) > 0 && (t.joinsOpening(ctx, steers) || t.precedesReply(ctx, steers)) {
		return nil
	}
	return steers
}

// splitBefore 见 turnRun 的同名方法。
func (t *autonomousTurnRun) splitBefore(ctx context.Context, ev agentruntime.Event) {
	if len(t.pendingSteers) > 0 && transcript.SplitsBefore(ev, t.acc.HasOpenToolUse()) {
		t.flushPendingSteers(ctx)
	}
}

// consumeSteer 认领 SteerConsumed 并报告「这条事件已处理,不要进 dispatcher」。
// 分段不走 dispatcher —— 它是 assistantMsg/acc/segmentStart/turnCtx 这四个字段的
// 整体替换,handler 接口表达不了(与 runTurn 的 switch 同一个理由)。
func (t *autonomousTurnRun) consumeSteer(ctx context.Context, ev agentruntime.Event, preview bool) bool {
	sc, ok := ev.(agentruntime.SteerConsumed)
	if !ok {
		return false
	}
	t.svc.settleSteers(t.sessionID, sc.Steers)
	// 预览帧只驱动呈现:落库归 at.Events 上的持久帧,理由与 turnRun 那一处同源
	// (spec 2026-09-07-host-transcript-user-input 决策 2)。chip 仍在这一刻清掉 ——
	// 它是呈现,不是转录。
	if preview {
		t.previewAcc = nil
		t.svc.emitter.Emit(ctx, t.stream, ChatStreamEvent{
			Kind: StreamSteerConsumed, QueuedIDs: consumedSteerIDs(sc.Steers),
		})
		t.svc.takeSteers(t.sessionID, sc.Steers)
		return true
	}
	// 先攒着,后面有内容了再分段,见 transcript.SplitsBefore。
	t.pendingSteers = append(t.pendingSteers, sc.Steers...)
	return true
}

// consumeEvents 消费本轮事件流直到 at.Events 关闭(首条已被上游先读走)。
//
// 远端执行那一路是**两级帧**(规格 2026-09-05「两级帧与补齐」):at.Events 上到的是
// 宿主实时发布的持久帧,只累积、不呈现;逐 token 的呈现走预览流。两条流在这一个
// goroutine 上消费 —— dispatcher 会动 turnCtx 与前端流,两个 goroutine 同时进去
// 就是一场数据竞争。
func (t *autonomousTurnRun) consumeEvents(ctx context.Context) {
	// The first event can be the persisted user-message prelude; it is still a
	// canonical event for remote peers even though the local reducer does not
	// add it to assistant blocks.
	if t.hasFirst {
		t.svc.publishPeerEvent(t.sessionID, t.first)
	}
	for _, ev := range t.early {
		t.applyDurable(ctx, ev)
	}
	// 首条若已是标记之外的普通事件,它仍要进 dispatcher(用户消息不进 assistant 内容)。
	if t.hasFirst && t.prelude == nil {
		switch {
		case t.previews != nil:
			t.applyDurable(ctx, t.first)
		case !t.consumeSteer(ctx, t.first, false):
			t.svc.observeToolEvent(ctx, t.sessionID, t.first)
			if err := t.svc.dispatcher.Apply(ctx, t.first, t.acc, t.dispEmit, t.turnCtx); err != nil {
				logger.Ctx(ctx).Warn("chat_svc: autonomous dispatcher Apply failed",
					zap.String("eventType", fmt.Sprintf("%T", t.first)), zap.Error(err))
			}
			if shouldCheckpointAssistantAfterEvent(t.first) {
				t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
			}
		}
	}
	if t.previews == nil {
		t.consumeLocalEvents(ctx)
	} else {
		t.consumeTwoLevelFrames(ctx)
	}
}

// consumeLocalEvents 消费本机执行的事件流:没有两级帧,一条流既呈现也落库。
func (t *autonomousTurnRun) consumeLocalEvents(ctx context.Context) {
	for {
		select {
		case ev, ok := <-t.at.Events:
			if !ok {
				return
			}
			t.applyLive(ctx, ev, false)
		case <-steerIdle(t.pendingSteers, t.acc):
			t.flushPendingSteers(ctx)
		case <-t.live.requests():
			t.emitLiveSnapshot(ctx)
		}
	}
}

// consumeTwoLevelFrames 消费远端执行那一路的两条流:持久帧进转录,预览帧只呈现。
func (t *autonomousTurnRun) consumeTwoLevelFrames(ctx context.Context) {
	for {
		select {
		case ev, ok := <-t.at.Events:
			if !ok {
				// 轮结束。预览与持久帧走同一条读循环、同一个顺序,所以此刻缓冲里剩下
				// 的都是这一轮的,呈现完再收尾。
				t.drainPreviews(ctx)
				return
			}
			t.applyDurable(ctx, ev)
		case preview := <-t.previews:
			t.applyLive(ctx, preview, true)
		case <-steerIdle(t.pendingSteers, t.acc):
			t.flushPendingSteers(ctx)
		case <-t.live.requests():
			t.emitLiveSnapshot(ctx)
		}
	}
}

// drainPreviews 把此刻还没呈现的预览帧呈现完。
func (t *autonomousTurnRun) drainPreviews(ctx context.Context) {
	for {
		select {
		case preview := <-t.previews:
			t.applyLive(ctx, preview, true)
		default:
			return
		}
	}
}

// liveAcc 交回呈现这一路此刻该往里写的累加器。分段落地会把 acc 整只换掉,所以每次现取。
func (t *autonomousTurnRun) liveAcc(preview bool) *turn.Accumulator {
	if !preview {
		return t.acc
	}
	if t.previewAcc == nil {
		t.previewAcc = turn.New()
	}
	return t.previewAcc
}

// applyDurable 把一条持久帧累积进本轮转录,并在定稿时刻 checkpoint 一次。
//
// 它**只累积**:呈现归预览那一路 —— 同一段内容在这条会话上已经实时呈现过一次,
// 持久帧是它落库之后的那一份事实,再走一遍宿主副作用就是把一段话在前端印两遍。
func (t *autonomousTurnRun) applyDurable(ctx context.Context, ev agentruntime.Event) {
	if ev == nil {
		return
	}
	// 宿主分段之后发来的那一行用户消息(持久帧投影)。判据是**来源标识**,与 turnRun
	// 那一处同源:本轮自己那条提问不带来源,插话那一行必带。
	if image, ok := transcript.DurableAttachment(ev); ok {
		t.svc.attachDurableImage(ctx, t.sess, t.stream, t.assistantMsg, t.pendingSteers, t.userRow, image)
		return
	}
	if t.cards == nil {
		t.cards = t.svc.newDurableCards(t.sess, t.stream, nil)
	}
	if earlierCardOf(t.acc, ev) != "" && t.cards.restore(ctx, t.acc, ev) { // 见 turnRun
		t.svc.observeToolEvent(ctx, t.sessionID, ev)
		return
	}
	t.userRow = durableUserRow{}
	if steer, ok := transcript.DurableUserMessage(ev); ok {
		if t.unopened && !t.openFailed {
			t.openFor(ctx, steer)
			return
		}
		if (steer.SourcePeer != "" || len(t.at.Queued) > 0) && t.openOnContent(ctx, true) {
			t.svc.settleDurable(ctx, t.sessionID, t.stream, steer)
			t.userRow.claimed = true
			t.pendingSteers = append(t.pendingSteers, steer)
		}
		return
	}
	t.splitBefore(ctx, ev)
	if t.durableCtx == nil {
		t.durableCtx = &turn.TurnContext{Waits: turn.NewWaitTracker()}
	}
	t.svc.observeToolEvent(ctx, t.sessionID, ev)
	if t.cards.restore(ctx, t.acc, ev) {
		return
	}
	if err := t.svc.dispatcher.Apply(ctx, ev, t.acc, discardEmitter{}, t.durableCtx); err != nil {
		logger.Ctx(ctx).Warn("chat_svc: autonomous dispatcher Apply failed",
			zap.String("eventType", fmt.Sprintf("%T", ev)), zap.Error(err))
	}
	// 持久帧只累积、不产生宿主副作用,所以先累积、再看累加器长没长出块来决定落不落行。
	if !t.openOnContent(ctx, !t.acc.Empty()) {
		return
	}
	if shouldCheckpointAssistantAfterEvent(ev) {
		t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	}
}

// applyLive 呈现一条实时事件:对端扇出、插话分段这些**宿主副作用**都在这里,内容则
// 累积进 acc。preview=true 时累积进用完即弃的那只 —— 落库归 at.Events 上的持久帧。
//
// 懒开的一轮还没落行时只有预览帧会到这里(懒开只在两级帧那一路):给本轮添块的那一帧先落行
// 再呈现,其余丢掉 —— 还没有一行可以呈现在上面。
func (t *autonomousTurnRun) applyLive(ctx context.Context, ev agentruntime.Event, preview bool) {
	if t.usage.take(ctx, ev) {
		return
	}
	if t.unopened && !t.openOnContent(ctx, t.addsBlock(ctx, ev)) {
		return
	}
	t.svc.publishPeerEvent(t.sessionID, ev)
	t.svc.observeRuntimePendingEvent(ctx, t.sess, nil, t.eventOrigin, ev)
	if !preview {
		t.svc.observeToolEvent(ctx, t.sessionID, ev)
	}
	if t.consumeSteer(ctx, ev, preview) {
		return
	}
	if t.svc.takeContextWindow(ctx, t.sess, t.be, t.stream, ev) {
		return
	}
	t.splitBefore(ctx, ev)
	if err := t.svc.dispatcher.Apply(ctx, ev, t.liveAcc(preview), t.dispEmit, t.turnCtx); err != nil {
		logger.Ctx(ctx).Warn("chat_svc: autonomous dispatcher Apply failed",
			zap.String("eventType", fmt.Sprintf("%T", ev)), zap.Error(err))
	}
	if !preview && shouldCheckpointAssistantAfterEvent(ev) {
		t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	}
}

// finalize 收尾本轮:落 blocks + usage/model、翻终态、发终态事件。
// 懒开的一轮到收尾都没落行(帧全写回了更早的消息,或落行失败已处置)时,只有会话还停在
// 运行中才在此刻落行收尾(见 settlesActiveSession);否则什么都不做:没有行可收,会话状态
// 也从没被这一轮动过。
func (t *autonomousTurnRun) finalize(ctx context.Context) {
	if t.unopened {
		if t.openFailed {
			return
		}
		if !t.settlesActiveSession(ctx) {
			logger.Ctx(ctx).Info("chat_svc: catch-up turn closed without content of its own; no row",
				zap.Int64("sessionId", t.sessionID),
				zap.Bool("hasStopErr", t.at.Result != nil && t.at.Result.StopErr != nil))
			return
		}
		if !t.open(ctx) {
			return
		}
	}
	trailing := t.takeTrailingSteers(context.WithoutCancel(ctx))
	cutShort := t.at.Result != nil && (t.at.Result.StopErr != nil || t.at.Result.Preempted)
	if cutShort {
		for _, result := range handlers.AbortedToolResults(t.acc) { // 见 turnRun.settleOpenCalls
			t.applyLive(context.WithoutCancel(ctx), result, false)
		}
	}
	t.svc.expireAbandonedRequests(context.WithoutCancel(ctx), t.sess, t.be, cutShort, t.acc, t.dispEmit, t.turnCtx)
	finalBlocks := t.acc.Finalize()
	// 镜像 Send 路径(chat.go):本自主轮结束时仍 running 的 subagent(没等到
	// SubagentDone,如轮被中断)收尾,否则原样落 DB 让前端后台任务芯片永远 spin。只动本轮
	// finalBlocks,不碰更早消息里的后台 bash 块(那条由 FlipSubagentStatus 定向翻转)。
	//
	// 但「本轮结束」不等于「任务结束」:正常收尾时后台任务本就活过这一轮 —— runtime 随后
	// 会为它另开旁路活动轮继续收帧 —— 只能翻前台的,否则卡片显示「已停止」而任务还在跑
	// (sess-3275)。轮被截断(StopErr)时同样只有前台的随这一轮结束;后台的交给跑它的进程:
	// 它退出时按归属收尾,不知道是哪个进程的留到下次启动(见 SettleInterruptedTurnCards)。
	if cutShort {
		handlers.SettleInterruptedTurnCards(t.acc, finalBlocks)
	} else {
		handlers.MarkRunningForegroundSubagentsCancelled(t.acc, finalBlocks)
	}
	// 与用户轮同一套收表口径(turn_run.finalize):同一条会话里自动续的轮与用户发起的轮
	// 一样要有耗时 / 首字 / 速率。
	t.assistantMsg.DurationMs = int(time.Since(t.segmentStart).Milliseconds())
	t.turnCtx.PauseGeneration()
	t.assistantMsg.FirstTokenMs = t.turnCtx.FirstTokenMs()
	if t.at.Result != nil {
		// 消息上显示的输出因此是最后一次调用的;花了多少由账本回答(usage_ledger.go)。
		transcript.ApplyFinalUsage(t.assistantMsg, t.at.Result.Usage, transcript.FinalUsage{})
		if t.at.Result.Model != "" {
			t.assistantMsg.Model = t.at.Result.Model
		}
		if t.at.Result.ProviderSessionID != "" {
			t.sess.SetProviderSession(t.at.Result.ProviderSessionID)
		}
		if t.userMsg != nil {
			_ = t.svc.persistUserAnchor(context.WithoutCancel(ctx), t.userMsg, t.at.Result.UserAnchor, false)
		}
	}
	// 分子要等 usage 落定,所以在 Result 的用量 patch 之后。
	t.assistantMsg.TokensPerSec = t.turnCtx.TokensPerSec(t.assistantMsg.CompletionTokens)
	// finalCtx 去掉 cancel 信号但保留 DB 句柄 —— 已经流出去的内容必须落库。
	finalCtx := context.WithoutCancel(ctx)
	// 这一轮是被截断的(远端断连 / 会话在那台 daemon 上已中断)时,StopErr 带着终止理由。
	// 不看它就等于把一条**半截**的回答按「正常跑完」落库:errorText 空、会话翻 idle、
	// emit StreamDone —— 用户看到一条戛然而止却「成功」的回答,分不出发生了什么。
	// 文案由 mapTurnError 统一给(与用户发起的那条轮次同一套),这里只负责落成终态。
	var stopErr error
	// 因退出应用被打断的一轮:不留信号名 / 退出码,也不改会话行、不发终态(见 interruptedByShutdown)。
	interrupted := t.at.Result != nil && interruptedByShutdown(t.at.Result.StopErr)
	// 停下的一轮照常收场,排着的交还给用户,不是故障。
	stopped := stoppedElsewhere(t.at.Result)
	if t.at.Result != nil && t.at.Result.StopErr != nil && !interrupted && !stopped {
		stopErr = t.svc.mapTurnError(finalCtx, t.sess, t.be, t.at.Result.StopErr)
		t.assistantMsg.ErrorText = stopErr.Error()
		logger.Ctx(finalCtx).Warn("chat_svc: autonomous turn terminated",
			zap.Int64("sessionId", t.sessionID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.Error(t.at.Result.StopErr))
	}
	// 只写相对已落库版本变了的块,不整条重写(同 turnRun.finalize)。
	if err := persistAssistantFinal(finalCtx, t.assistantMsg, t.acc, finalBlocks); err != nil {
		logger.Ctx(finalCtx).Error("chat_svc.driveAutonomousTurn: persist assistant message failed",
			zap.Int64("sessionId", t.sessionID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID),
			zap.Error(err))
	}
	t.svc.publishPeerTurnDone(finalCtx, t.sessionID, t.stream, t.assistantMsg)
	trailingRows := t.svc.persistTrailingSteers(finalCtx, t.sess, t.be, t.stream, t.assistantMsg, trailing)
	if interrupted {
		logger.Ctx(finalCtx).Info("chat_svc: autonomous turn interrupted by app shutdown; session status left for next startup",
			zap.Int64("sessionId", t.sessionID),
			zap.Int64("assistantMsgId", t.assistantMsg.ID))
		return
	}

	// 这一轮里排的消息,最后一次主线工具调用之后就再没有 hook 来取,只能由收尾送出去。
	// 故障之后不续,理由同用户轮的收尾。取到了就已经占住会话:状态不落回 idle,免得
	// 「落回 idle」与「下一轮开起来」之间又塞进一轮。
	var next *leftoverTurn
	var nextLock *trylockMutex
	if stopErr == nil && !stopped {
		if next, nextLock = t.claimLeftover(finalCtx); next != nil {
			next.trailing = trailingRows
		}
		if next == nil && t.holdForQueuedTurn(finalCtx, finalBlocks, trailingRows) {
			return
		}
	} else {
		t.abandonOwed(finalCtx, t.at.Result.StopErr)
	}

	// 回答排队消息的一轮跑在用户已经发出的下一轮前面时,会话还在跑。
	_, userTurn := t.svc.activeCancels.Load(t.sessionID)
	endErr := stopErr
	if stopped {
		endErr = agentruntime.ErrAborted
	}
	t.settle(finalCtx, endErr, next != nil || (userTurn && len(t.at.Queued) > 0))
	if next == nil {
		t.svc.dispatchAutonomousTurnEnded(t.sessionID, t.assistantMsg, endErr)
	}
	if next != nil {
		// 对端看到的是两轮:自主续轮到此为止,插话开了新的一轮。本机前端不发这一轮的终态
		// 事件 —— 收场会让它把还排着的消息标成「未送达」,而它们正要作为同一条流的下一段跑。
		t.svc.publishPeerTurnStarted(t.sessionID)
		if next.begin(finalCtx) {
			t.runLeftover(finalCtx, next, nextLock)
			return
		}
		nextLock.Unlock()
	}
	t.emitEnd(finalCtx, finalBlocks, stopErr, stopped || next != nil)
}

// abandonOwed 把随这一轮作废的排队消息交还给用户,见 chatSvc.abandonOwed。锁在别人手里 = 用户自己的一轮在跑
// 或正排着,插话是它的。
func (t *autonomousTurnRun) abandonOwed(ctx context.Context, cause error) {
	lock := t.svc.lockFor(t.sessionID)
	if !lock.TryLock() {
		return
	}
	defer lock.Unlock()
	t.svc.abandonOwed(ctx, t.be, t.sessionID, cause)
}

// holdForQueuedTurn 在这一轮里收下的消息还没有下落时占住会话,等引擎为它们开下一轮;等到了就在
// 同一条流上接着跑,等不到再收场。交回 true 表示后面的收尾都归它。
//
// 在自己的 goroutine 里等:watcher 还要接着读引擎开的那一轮。锁在别人手里时不等,同 claimLeftover。
func (t *autonomousTurnRun) holdForQueuedTurn(
	ctx context.Context, finalBlocks []cagoblocks.ContentBlock, trailing []ChatMessage,
) bool {
	s, sid := t.svc, t.sessionID
	runner, err := s.selectRunner(ctx, t.be, sid)
	if err != nil {
		return false
	}
	rt, isRemote := runner.(remoteTurns)
	if len(s.turnHandover.Owed(sid)) == 0 && (!isRemote || !rt.QueuedTurnOpen(sid)) {
		return false
	}
	lock := s.lockFor(sid)
	if !lock.TryLock() {
		return false
	}
	seat := s.turnHandover.Begin(sid)
	seat.Restart(true)
	seat.Over()
	live, releaseLive := s.openLiveStream(sid, t.stream, t.assistantMsg.ID)
	var previews <-chan agentruntime.Event
	stopPreviews := func() {}
	if isRemote {
		previews, stopPreviews = s.registerPreviewStream(sid)
	}
	s.runInSeat(ctx, sid, lock, seat, func(turnCtx, runCtx context.Context) {
		defer releaseLive()
		defer stopPreviews()
		q, outcome := s.awaitQueuedTurn(turnCtx, seat, t.sess, runner, live, func() {
			s.emitLiveSnapshot(runCtx, t.sess, t.stream, t.assistantMsg, t.acc, nil)
		})
		if q == nil {
			stopped := outcome == turnhandover.Stopped
			if stopped {
				s.aborted.Delete(sid)
				s.abandonOwed(runCtx, t.be, sid, nil)
			}
			undelivered := stopped || outcome == turnhandover.EngineGone
			var endErr error
			if undelivered {
				endErr = agentruntime.ErrAborted
			}
			t.settle(runCtx, endErr, false)
			s.dispatchTurnEnded(sid, t.assistantMsg, endErr)
			t.emitEnd(runCtx, finalBlocks, nil, undelivered)
			return
		}
		next := &leftoverTurn{
			svc: s, sess: t.sess, be: t.be, runner: runner, previous: t.assistantMsg, trailing: trailing,
			stream: t.stream, engine: q, previews: previews, extras: turnExtras{seat: seat},
		}
		// 解析不出来时照样接着跑:引擎已经在回答了,这些只用来认归属。
		if a, be, prov, err := s.resolveBackend(runCtx, t.sess, t.sess.AgentID, t.sess.ProjectID); err == nil {
			next.a, next.be, next.prov = a, be, prov
		}
		t.settle(runCtx, nil, true)
		s.publishPeerTurnStarted(sid)
		if next.begin(runCtx) {
			next.run(turnCtx, runCtx)
			return
		}
		t.emitEnd(runCtx, finalBlocks, nil, true)
	})
	return true
}

// settle 把会话落成这一轮收场之后的状态,并告诉对端它结束了。running = 会话还有别的一轮要跑。
// stopErr 为 ErrAborted 时不是故障:它被停下了,或有收下的消息没送出去,对端据此交还给用户。
func (t *autonomousTurnRun) settle(finalCtx context.Context, stopErr error, running bool) {
	t.sess.AgentStatus = "idle"
	switch {
	case running:
		t.sess.AgentStatus = "running"
	case stopErr != nil && !errors.Is(stopErr, agentruntime.ErrAborted):
		t.sess.AgentStatus = "error"
	}
	t.sess.NeedsAttention = false
	t.sess.LastMessageAt = time.Now().UnixMilli()
	_ = t.svc.persistSessionStatus(finalCtx, t.sess)
	// 行已落成终态,终态帧此刻才发(对端收到即查清单)。
	t.svc.publishPeerAutonomousTurnEnded(t.sessionID, t.assistantMsg, stopErr)
	logger.Ctx(finalCtx).Info("chat_svc: autonomous turn finalized",
		zap.Int64("sessionId", t.sessionID),
		zap.Int64("assistantMsgId", t.assistantMsg.ID),
		zap.String("agentStatus", t.sess.AgentStatus))
}

// emitEnd 把这一轮的终态发给本机界面。undelivered = 有排队消息没送出去,要交还给用户。
func (t *autonomousTurnRun) emitEnd(
	finalCtx context.Context, finalBlocks []cagoblocks.ContentBlock, stopErr error, undelivered bool,
) {
	t.svc.emitter.Emit(finalCtx, t.stream, ChatStreamEvent{
		Kind: StreamSessionStatus, SessionStatus: t.svc.sessionStatusPatch(t.sess),
	})
	end := ChatStreamEvent{Kind: StreamDone}
	if undelivered {
		end.Kind = StreamAborted
	}
	if stopErr != nil {
		end = ChatStreamEvent{Kind: StreamError, Error: stopErr.Error()}
	}
	terminal := end
	terminal.Message = chatMessageForEvent(t.sess, t.assistantMsg)
	t.svc.emitter.Emit(finalCtx, t.stream, terminal)
	t.svc.emitter.Emit(finalCtx, t.stream, ChatStreamEvent{Kind: StreamClosed})
	t.svc.announceTurnEnd(finalCtx, t.sess, t.assistantMsg, t.stream, end)
	t.svc.emitTurnSettledEvent(finalCtx, t.sess, nil, t.assistantMsg, finalBlocks, stopErr, false, nil, t.eventOrigin)
}
