package chat_svc

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/gogo"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// queued_turn.go:引擎从自己的队列里取出排着的消息、自己开的一轮(AutonomousTurn.Queued)。它是
// 用户的一轮,走与发送同一条路(turnRun);结束的那一轮怎么等到它见 turnhandover。

// remoteTurns 由在别的机器上执行的 runtime 实现(remote.Runtime)。引擎在那边开轮次,桌面端隔着连接
// 看,要另外问得到那边此刻的情形。
type remoteTurns interface {
	QueuedTurnOpen(sessionID int64) bool
	SessionInTurn(ctx context.Context, sessionID int64) (bool, error)
}

// queuedTurn 是还没落行的这样一轮。
type queuedTurn struct {
	svc       *chatSvc
	sessionID int64
	be        *engine_profile_entity.Backend
	runner    agentruntime.Runtime
	at        agentruntime.AutonomousTurn
	// previews 是独立开起来时替它登记的预览流;接在上一轮后面时沿用上一轮那条。
	previews     <-chan agentruntime.Event
	stopPreviews func()
	// early 是开轮之前就读出来、还没处理的事件。
	early []agentruntime.Event
	// releaseProcess 归还对进程的占用:收尾之前它的退出收尾不能进行。
	releaseProcess func()
}

func (q *queuedTurn) release() {
	if q.stopPreviews != nil {
		q.stopPreviews()
	}
	q.releaseProcess()
}

// opening 交回这一轮开头的那几条消息。远端执行时正文与图片以宿主的持久帧为准(随开轮帧到的
// 图片没有数据),先等它的第一条。
func (q *queuedTurn) opening() []agentruntime.ConsumedSteer {
	if _, ok := q.runner.(remoteTurns); !ok {
		return q.at.Queued
	}
	for ev := range q.at.Events {
		if row, isRow := transcript.DurableUserMessage(ev); isRow {
			row.QueuedID = q.at.Queued[0].QueuedID // 展示来源记在编号上
			return []agentruntime.ConsumedSteer{row}
		}
		q.early = append(q.early, ev)
		if _, usage := ev.(agentruntime.UsageReported); !usage && !precedesOpening(ev) {
			break
		}
	}
	return withoutBlocks(q.at.Queued)
}

// precedesOpening 报告 ev 改的是更早那条消息里的卡片:子代理比派出它的那一轮活得久,它的改写会
// 排在下一轮的提问之前到。它不是这一轮的开头,接着等。
func precedesOpening(ev agentruntime.Event) bool {
	return earlierCardOf(turn.New(), ev) != ""
}

func withoutBlocks(steers []agentruntime.ConsumedSteer) []agentruntime.ConsumedSteer {
	out := slices.Clone(steers)
	for i := range out {
		out[i].Blocks = nil
	}
	return out
}

// prepared 把这一轮装成已经在跑的样子交给 runTurn。
func (q *queuedTurn) prepared(req agentruntime.RunRequest, previews <-chan agentruntime.Event) *preparedTurnRun {
	if q.previews != nil {
		previews = q.previews
	}
	return &preparedTurnRun{
		runner: q.runner, events: q.at.Events, result: q.at.Result, req: req,
		release: q.release, previews: previews, engine: q,
	}
}

// engineTurnRequest 是引擎自己开的一轮对应的请求:什么都没有下发,只用来认归属与所选模型。
func engineTurnRequest(
	sess *chat_entity.Session, a *agent_entity.Agent, be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
) agentruntime.RunRequest {
	req := agentruntime.RunRequest{
		Backend: be, EngineProfileID: sess.EngineProfileID, Provider: prov,
		SessionID: sess.ID, ConversationID: sess.ConversationID,
	}
	if a != nil {
		req.AgentID, req.AgentSyncID = a.ID, a.SyncID
	}
	applySessionCLIModel(&req, sess)
	return req
}

// takeQueuedTurn 接住引擎为排队消息开的一轮:交给刚结束的那一轮接着跑,没有就自己占住会话跑。
// 在 watcher 的 goroutine 上调用,不等这一轮跑完。
func (s *chatSvc) takeQueuedTurn(q *queuedTurn) {
	sid := q.sessionID
	_, isRemote := q.runner.(remoteTurns)
	if !isRemote && agentruntime.AdmitTurn() != nil {
		s.driveUnseatedTurn(q)
		return
	}
	for {
		taken, done := s.turnHandover.Offer(sid, q, consumedSteerIDs(q.at.Queued)...)
		if taken {
			return
		}
		if done == nil {
			break
		}
		<-done
	}
	lock := s.lockFor(sid)
	if !lock.TryLock() {
		// 用户的下一轮已经占着会话、正在引擎里排在它后面:等它放开就是死锁,现在就得读事件。
		s.driveUnseatedTurn(q)
		return
	}
	if isRemote {
		q.previews, q.stopPreviews = s.registerPreviewStream(sid)
	}
	seat := s.turnHandover.Begin(sid)
	s.runInSeat(context.Background(), sid, lock, seat, func(turnCtx, runCtx context.Context) {
		s.runQueuedTurn(turnCtx, runCtx, seat, q)
	})
}

func (s *chatSvc) driveUnseatedTurn(q *queuedTurn) {
	defer q.release()
	s.driveAutonomousTurn(context.Background(), q.sessionID, q.be, q.at)
}

// turnSeat 是占着会话的那一份登记,见 turnhandover.Turn。
type turnSeat = turnhandover.Turn[*queuedTurn]

// leaveSeat 在会话放开之后撤销登记。没人取走的轮次另外接住。
func (s *chatSvc) leaveSeat(seat *turnSeat) {
	for _, q := range seat.End() {
		gogo.Go(func() error {
			s.takeQueuedTurn(q)
			return nil
		}, gogo.WithIgnorePanic())
	}
}

// runInSeat 在自己的 goroutine 里占着会话跑 fn,跑完放开 lock 与 seat。turnCtx 是这一轮的取消域,
// runCtx 只带 DB 句柄。
func (s *chatSvc) runInSeat(
	ctx context.Context, sessionID int64, lock *trylockMutex, seat *turnSeat, fn func(turnCtx, runCtx context.Context),
) {
	runCtx := db.WithContextDB(context.Background(), db.Ctx(ctx))
	turnCtx, cancel := context.WithCancel(runCtx)
	control := &activeTurnControl{cancel: cancel}
	s.activeCancels.Store(sessionID, control)
	gogo.Go(func() error {
		defer s.leaveSeat(seat)
		defer lock.Unlock()
		defer func() {
			s.activeCancels.CompareAndDelete(sessionID, control)
			cancel()
		}()
		fn(turnCtx, runCtx)
		return nil
	}, gogo.WithIgnorePanic())
}

// runQueuedTurn 跑一轮前面没有可接的轮次的排队消息。
func (s *chatSvc) runQueuedTurn(turnCtx, runCtx context.Context, seat *turnSeat, q *queuedTurn) {
	sid := q.sessionID
	fallback := func(reason string, err error) {
		logger.Ctx(runCtx).Warn("chat_svc.runQueuedTurn: cannot run as a user turn; recording it as it comes",
			zap.Int64("sessionId", sid), zap.String("reason", reason), zap.Error(err))
		seat.Restart(true)
		if q.stopPreviews != nil {
			q.stopPreviews() // driveAutonomousTurn 自己登记
		}
		s.driveUnseatedTurn(q)
	}
	sess, err := chat_repo.Session().Find(runCtx, sid)
	if err != nil || sess == nil {
		fallback("load session", err)
		return
	}
	a, be, prov, err := s.resolveBackend(runCtx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		fallback("resolve engine profile", err)
		return
	}
	previous, err := transcript_repo.Message().LatestAssistant(runCtx, sid)
	if err != nil {
		fallback("load latest reply", err)
		return
	}
	next := &leftoverTurn{
		svc: s, sess: sess, a: a, be: be, prov: prov, runner: q.runner,
		previous: previous, engine: q, extras: turnExtras{seat: seat},
	}
	s.publishPeerTurnStarted(sid)
	if next.begin(runCtx) {
		defer s.markStreamDoneForTest(next.nextAssistant.ID)
		next.run(turnCtx, runCtx)
	}
}

// handoverProbeInterval 是等远端引擎开下一轮时,隔多久问一次 agentred 它是否还在跑这条会话。这
// 不是等待的上限:agentred 说还在跑就继续等。它只管帧丢在重连里、本机永远等不到的那种情况,
// 所以不必密。
const handoverProbeInterval = 5 * time.Second

// awaitQueuedTurn 在一轮正常结束之后问接下来怎么办。snapshot 在等的时候答界面的快照请求。
//
// 交回 EngineGone 时,没有下落的消息已经划掉并记了日志。
func (s *chatSvc) awaitQueuedTurn(
	ctx context.Context, seat *turnSeat, sess *chat_entity.Session, runner agentruntime.Runtime, live *liveStream, snapshot func(),
) (*queuedTurn, turnhandover.Outcome) {
	if seat == nil {
		return nil, turnhandover.Settled
	}
	sid := sess.ID
	if _, opens := runner.(agentruntime.AutonomousTurnSource); !opens {
		s.turnHandover.Clear(sid)
	}
	rt, isRemote := runner.(remoteTurns)
	owed := s.turnHandover.Owed(sid)
	expected := isRemote && rt.QueuedTurnOpen(sid)
	gone := false
	if isRemote && !expected && len(owed) > 0 && !s.turnHandover.Yielding(sid) {
		gone = !s.remoteStillRunning(ctx, rt, sid, false) && !s.turnHandover.Yielding(sid)
	}
	settle := func(q *queuedTurn, outcome turnhandover.Outcome) (*queuedTurn, turnhandover.Outcome) {
		if gone && outcome == turnhandover.Settled {
			outcome = turnhandover.EngineGone
		}
		if outcome == turnhandover.EngineGone {
			if isRemote && s.remoteStillRunning(ctx, rt, sid, true) {
				// 问不到,或那边还在跑、只是连接断了:它们照样可能送达,补齐回来时要认得出。
				s.turnHandover.Lose(sid)
			} else {
				s.turnHandover.Clear(sid)
			}
			logger.Ctx(ctx).Warn("chat_svc.awaitQueuedTurn: engine will not answer the messages it accepted; left to the user",
				zap.Int64("sessionId", sid), zap.Strings("queuedIds", messageIDs(owed)))
		}
		return q, outcome
	}
	if gone {
		s.turnHandover.Lose(sid) // 不再等;要不要还认得它们由 settle 定
	}
	if gone || (!expected && len(owed) == 0) {
		return settle(seat.Next(ctx, false))
	}

	// 等的时候会话行先落下:这一轮认到的 provider 会话不能只在内存里。
	_ = s.persistSessionStatus(context.WithoutCancel(ctx), sess)
	type answer struct {
		turn    *queuedTurn
		outcome turnhandover.Outcome
	}
	answered := make(chan answer, 1)
	go func() {
		q, outcome := seat.Next(ctx, expected)
		answered <- answer{q, outcome}
	}()
	var probe <-chan time.Time
	if isRemote && !expected {
		ticker := time.NewTicker(handoverProbeInterval)
		defer ticker.Stop()
		probe = ticker.C
	}
	for {
		select {
		case got := <-answered:
			return settle(got.turn, got.outcome)
		case <-live.requests():
			snapshot()
		case <-probe:
			if !s.remoteStillRunning(ctx, rt, sid, true) && !s.turnHandover.Yielding(sid) {
				gone = true
				s.turnHandover.Lose(sid)
			}
		}
	}
}

// remoteStillRunning 问 agentred 那条会话是否还在跑一轮;问不到时交回 unknown。
func (s *chatSvc) remoteStillRunning(ctx context.Context, rt remoteTurns, sessionID int64, unknown bool) bool {
	running, err := rt.SessionInTurn(ctx, sessionID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.remoteStillRunning: ask agentred failed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return unknown
	}
	return running
}

// abandonOwed 在一轮因 cause 出错或被停止(cause 为 nil)之后撤回引擎里排着的消息,并划掉它还没交代
// 下落的:排着的消息随这样的一轮作废(引擎停下时多半已经丢掉,不会再逐条报出来),由用户决定要不要再发。
// 只有问不到引擎时才说不准它们会不会再跑,那才值得警告。
func (s *chatSvc) abandonOwed(ctx context.Context, be *engine_profile_entity.Backend, sessionID int64, cause error) {
	if errors.Is(cause, remote.ErrDaemonDisconnected) {
		// 只是断了联系:agentred 上那一轮可能还在跑,照样会送达它们。补齐回来时要认得出。
		s.turnHandover.Lose(sessionID)
		return
	}
	if be == nil || backendTargetsRemote(be) { // 远端的队列由 agentred 自己清,这里只是不再等
		s.turnHandover.Clear(sessionID)
		return
	}
	dropped, err := s.dropQueuedSteers(ctx, be, sessionID)
	left := messageIDs(s.turnHandover.Clear(sessionID))
	fields := []zap.Field{zap.Int64("sessionId", sessionID), zap.String("backendType", be.Type)}
	switch {
	case err != nil:
		logger.Ctx(ctx).Warn("chat_svc.abandonOwed: withdraw failed; the engine may still run queued messages",
			append(fields, zap.Strings("queuedIds", left), zap.Error(err))...)
	case len(dropped)+len(left) > 0:
		logger.Ctx(ctx).Info("chat_svc.abandonOwed: undelivered messages left to the user",
			append(fields, zap.Int("count", len(dropped)+len(left)))...)
	}
}

func messageIDs(msgs []turnhandover.Message) []string {
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	return ids
}

// settleSteers 记下这几条已经有了下落。
func (s *chatSvc) settleSteers(sessionID int64, steers []agentruntime.ConsumedSteer) {
	s.turnHandover.Settle(sessionID, consumedSteerIDs(steers)...)
}

// settleMatched 按正文认出还没有下落的排队消息,记下它们已有下落,交回编号。
func (s *chatSvc) settleMatched(sessionID int64, text string) []string {
	ids := s.turnHandover.Match(sessionID, text)
	s.turnHandover.Settle(sessionID, ids...)
	return ids
}

// settleDurable 认出持久帧里的一行是哪几条还没有下落的排队消息(持久帧不带编号)。认得出来说明
// 报告「已取走」的预览帧丢了,在这里补告诉界面,排队条才收得掉。
func (s *chatSvc) settleDurable(ctx context.Context, sessionID int64, stream string, row agentruntime.ConsumedSteer) {
	ids := s.settleMatched(sessionID, row.Text)
	if len(ids) == 0 {
		return
	}
	s.emitter.Emit(ctx, stream, ChatStreamEvent{Kind: StreamSteerConsumed, QueuedIDs: ids})
}

// joinOpening 把开口之前才报告读走的几条接到这一轮开头的那一行:它们是同一次提问。
func (s *chatSvc) joinOpening(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, stream string,
	user, assistant *chat_entity.Message, steers []agentruntime.ConsumedSteer,
) error {
	steers = s.withPeerSteerSources(nonEmptyConsumedSteers(steers))
	if len(steers) == 0 {
		return nil
	}
	added, err := s.deliveredUserMessage(sess, be, steers)
	if err != nil {
		return err
	}
	joined, rows, err := transcript.AppendToUserRow(user.ID, user.BlocksJSON, added.BlocksJSON)
	if err != nil {
		return err
	}
	next := *user
	next.BlocksJSON = joined
	if err := transcript_repo.Message().UpsertBlocks(ctx, &next, rows, -1); err != nil {
		return err
	}
	*user = next
	_, _ = s.publishPeerMessageFrames(ctx, sess.ID, user, true)
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind: StreamSteerConsumed, QueuedIDs: consumedSteerIDs(steers),
		UserMessages:     chatMessagesForEvent(sess, []*chat_entity.Message{user}),
		AssistantMessage: chatMessageForEvent(sess, assistant),
	})
	return nil
}
