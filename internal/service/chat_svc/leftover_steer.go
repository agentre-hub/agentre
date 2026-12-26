package chat_svc

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// leftoverTurn 是一轮收尾时取走的一批残留插话,以及把它跑成下一轮所需的东西。用户轮与
// 自主续轮的收尾共用它:先 begin(落行 + 告诉前端「已取走」),再 run。
//
// 一批要么是若干条普通消息(合并成一段提示),要么是单独一条压缩命令(见
// agentruntime.SteerDrainer)。
type leftoverTurn struct {
	svc      *chatSvc
	sess     *chat_entity.Session
	a        *agent_entity.Agent
	be       *engine_profile_entity.Backend
	prov     *llm_provider_entity.LLMProvider
	runner   agentruntime.Runtime
	previous *chat_entity.Message // 刚收尾的那条 assistant
	// trailing 是上一轮收尾时记在 previous 之后的插话(persistTrailingSteers)。
	trailing []ChatMessage
	stream   string // 沿用的流名
	pending  []agentruntime.ConsumedSteer
	extras   turnExtras
	// engine 非 nil 时这一轮已经由引擎开好,只差落行;pending 由它的开头定。此时 previous 与
	// stream 都可以为空:它前面没有可接的轮次(runQueuedTurn)。
	engine *queuedTurn
	// request / previews 是刚收尾那一轮的,engine 沿用。
	request  *agentruntime.RunRequest
	previews <-chan agentruntime.Event

	nextUser      *chat_entity.Message // 压缩轮没有用户那一行
	nextAssistant *chat_entity.Message
	// releaseLive 撤销 begin 对沿用的那条流的登记(见 live_snapshot.go)。
	releaseLive func()
}

// takeLeftover 取走 runner 里的下一批残留插话。
//
// 退出应用的收尾开始后不取:插话留在 backend 里没送出,不能被当成已送达、补发成下一轮。
func (s *chatSvc) takeLeftover(ctx context.Context, runner agentruntime.Runtime, sessionID int64) []agentruntime.ConsumedSteer {
	drainer, ok := runner.(agentruntime.SteerDrainer)
	if !ok || agentruntime.AdmitTurn() != nil {
		return nil
	}
	taken := drainer.DrainPending(ctx, sessionID)
	s.settleSteers(sessionID, taken)
	return nonEmptyConsumedSteers(taken)
}

// dropQueuedSteers 在一轮出错或被停止之后清掉引擎里还扣着的插话。它们已经交还给用户;留在引擎里的
// 话,用户的下一轮一结束它们又会自己跑起来。
// 引擎已经没有这条会话在跑时,扣着的早就随之作废,不算失败。
func (s *chatSvc) dropQueuedSteers(ctx context.Context, be *engine_profile_entity.Backend, sessionID int64) error {
	canceler, ok := agentruntime.RuntimeFor(engine_profile_entity.BackendType(be.Type)).(agentruntime.SteerCanceler)
	if !ok {
		return nil
	}
	if _, err := canceler.CancelSteer(ctx, sessionID, ""); err != nil && !errors.Is(err, agentruntime.ErrNoActiveTurn) {
		return err
	}
	return nil
}

// fail 收掉 begin 落下、却没能跑起来的那一轮。
func (l *leftoverTurn) fail(ctx context.Context, err error) {
	l.svc.failTurnWithOrigin(ctx, l.sess, l.a, nil, l.nextAssistant, l.stream, err, l.extras.eventOrigin)
	l.svc.abandonOwed(ctx, l.be, l.sess.ID, nil)
}

// compacts 报告这一批是不是要走后端的压缩调用。claudecode 的 CLI 自己认这条命令(不声明
// CapCompact),当普通提示发给它就行。
func (l *leftoverTurn) compacts() bool {
	return l.engine == nil && len(l.pending) == 1 &&
		agentruntime.IsCompactCommand(l.be.Type, l.pending[0].Text) &&
		l.runner.Capabilities().Has(capability.CapCompact)
}

// begin 落下一轮的消息行并 emit StreamSteerConsumed。交回 false 表示没落成:会话已经收场,排着的
// 都没有送到,调用方据此发上一轮的终态事件(StreamAborted)。
func (l *leftoverTurn) begin(ctx context.Context) bool {
	model := ""
	if l.previous != nil {
		model = l.previous.Model
	}
	taken := l.pending
	if l.engine != nil {
		taken, l.pending = l.engine.at.Queued, l.engine.opening()
		l.sess.AgentStatus, l.sess.NeedsAttention = "running", false
	}
	// 接续轮的插件事件归属由这批残留插话决定（不再沿用上一轮的触发者）。
	l.extras.eventOrigin = l.svc.queuedEventOrigin(l.sess.ID, taken)
	nextUser, nextAssistant, payload, err := l.svc.persistAutoContinueTurn(
		ctx, l.sess, l.be, l.previous, model, l.stream, l.pending, l.compacts(), func() {
			// 对端(浏览器控制台、另一台桌面端)不收本机的前端事件,另告诉一声「这几条已取走」:
			// 它们是从队列里取走的,没有经过 runtime 的事件流。
			l.svc.publishPeerEvent(l.sess.ID, agentruntime.SteerConsumed{Steers: taken})
		})
	if err == nil {
		l.svc.takeSteers(l.sess.ID, taken)
		l.nextUser, l.nextAssistant = nextUser, nextAssistant
		if l.engine != nil {
			payload.QueuedIDs = consumedSteerIDs(l.engine.at.Queued)
		}
		if l.stream == "" {
			l.stream = payload.Stream
			_, l.releaseLive = l.svc.openLiveStream(l.sess.ID, l.stream, nextAssistant.ID)
			l.svc.markStreamRunningForTest(nextAssistant.ID)
			l.svc.emitter.Emit(ctx, AutonomousStreamName(l.sess.ID), *payload)
			return true
		}
		// 界面把这一发的行整段接在 previous 之后:trailing 不一起带上,下一轮就会插到它们前面。
		payload.UserMessages = append(l.trailing, payload.UserMessages...)
		// 上一轮的事件循环已经退出,下一轮还没起跑:此刻先登记,中间到的快照请求由下一轮来答。
		_, l.releaseLive = l.svc.openLiveStream(l.sess.ID, l.stream, nextAssistant.ID)
		l.svc.emitter.Emit(ctx, l.stream, *payload)
		return true
	}
	if l.engine != nil {
		l.failEngineTurn(ctx, err)
		return false
	}
	// 写新轮失败 → pending 已经从引擎里取走,却没有送给 AI。不报「已取走」:调用方按「没送到」
	// 发终态,界面(与对端)手里的原文连同图片一起交还给用户。补 idle 让 list UI 状态回正。
	logger.Default().Error("chat_svc: persist auto-continue turn failed; its messages are left to the user",
		zap.Int64("sessionId", l.sess.ID),
		zap.Int("pendingCount", len(l.pending)),
		zap.Error(err),
	)
	l.svc.turnHandover.Abandon(l.sess.ID, consumedSteerIDs(l.pending)...)
	l.svc.abandonOwed(ctx, l.be, l.sess.ID, nil) // 排在它们后面的同样不会再送
	l.sess.AgentStatus = "idle"
	l.sess.NeedsAttention = false
	_ = l.svc.persistSessionStatus(ctx, l.sess)
	// 接续的两行若已落库,那一轮已被记为在跑(persistAutoContinueTurn),它不会再跑了。
	l.svc.peerTurnSettled(ctx, l.sess.ID, l.stream)
	// 上一轮因为还要接续而没发终态帧;接续没开起来,就在这里收场。
	l.svc.publishPeerTurnEnded(l.sess.ID, l.previous, agentruntime.ErrAborted)
	// 收尾时那条 "agent_status finalized" 打的是自动接续的中间态(仍 running)。这条
	// 恢复分支刚把它改成 idle 并落库,不补一条的话,这次会话在日志里的**最后**一条
	// 终态记录与库里的值正好相反 —— 排「卡 running」时按日志对时间线会看反。
	logger.Ctx(ctx).Info("chat_svc: agent_status finalized",
		zap.Int64("sessionId", l.sess.ID),
		zap.Int64("assistantMsgId", l.previous.ID),
		zap.String("agentStatus", l.sess.AgentStatus),
		zap.Bool("needsAttention", l.sess.NeedsAttention),
		zap.Bool("aborted", false),
		zap.Int("pending", 0))
	l.svc.emitter.Emit(ctx, l.stream, ChatStreamEvent{
		Kind: StreamSessionStatus, SessionStatus: l.svc.sessionStatusPatch(l.sess),
	})
	return false
}

// failEngineTurn 处理引擎已经开好的一轮落不成行:与后台任务那一轮落库失败时同一套处置(会话翻
// error、告诉界面、中断引擎、抽干事件流)。排队条上的标记清掉:引擎已经读走它们了。
func (l *leftoverTurn) failEngineTurn(ctx context.Context, err error) {
	defer l.engine.release()
	s, at := l.svc, l.engine.at
	s.takeSteers(l.sess.ID, at.Queued)
	s.publishPeerEvent(l.sess.ID, agentruntime.SteerConsumed{Steers: at.Queued})
	logger.Ctx(ctx).Error("chat_svc.failEngineTurn: persist queued turn failed; its reply is lost",
		zap.Int64("sessionId", l.sess.ID), zap.Strings("queuedIds", consumedSteerIDs(at.Queued)), zap.Error(err))
	if l.stream != "" {
		s.emitter.Emit(ctx, l.stream, ChatStreamEvent{Kind: StreamSteerConsumed, QueuedIDs: consumedSteerIDs(at.Queued)})
	}
	s.failAutonomousTurnPersist(ctx, l.sess, l.be, err, s.processTurnUsage(l.sess, l.be, at.ProcessID, nil), at.Events, at.TurnToken)
	s.abandonOwed(ctx, l.be, l.sess.ID, nil) // 它们后面排着的不再跑
	s.publishPeerTurnEnded(l.sess.ID, l.previous, err)
}

// run 跑 begin 落下的那一轮,直到它(以及它收尾时再续的)结束。ctx 是这一轮的取消域,
// finalCtx 只带 DB 句柄、不受取消影响。
func (l *leftoverTurn) run(ctx, finalCtx context.Context) {
	defer l.releaseLive()
	s := l.svc
	if l.engine != nil {
		req := engineTurnRequest(l.sess, l.a, l.be, l.prov)
		if l.request != nil {
			req = *l.request
			req.Compact, req.ForkAnchor, req.ForkSession = false, "", false
		}
		s.runTurn(ctx, l.sess, l.a, l.be, l.prov, l.nextUser, l.nextAssistant, l.stream, "", false,
			l.engine.prepared(req, l.previews), l.extras)
		return
	}
	if l.be.IsClaudeCode() || l.be.IsCodex() || l.be.IsPiAgent() {
		s.permissionModes().RefreshForAutoContinue(finalCtx, l.sess)
	}
	if _, ok := l.runner.(agentruntime.CLIModelSetter); ok {
		if err := refreshCLIModelChoice(finalCtx, l.sess); err != nil {
			l.fail(finalCtx, err)
			return
		}
		base := l.prov
		if l.be.LLMProviderKey == "" {
			base = nil
		}
		nextProv, notice, err := s.resolveSessionProvider(finalCtx, l.sess, l.be, base)
		if err != nil {
			l.fail(finalCtx, err)
			return
		}
		l.prov, l.extras.providerFallbackNotice = nextProv, notice
	}
	// 同 goroutine + 同锁 + 同 stream 名跑下一轮：runTurn 内部
	// chatMessageForEvent / StreamDone 会以 nextAssistant 为目标 emit，
	// 前端 store 通过 StreamSteerConsumed.AssistantMessage 已经把活动
	// assistant 切到 nextAssistant。
	// 自动续轮沿用本轮 extras(如 providerFallbackNotice):它们需要在同一会话的
	// 整个续轮链上保持,而非只在首轮生效。
	s.runTurn(ctx, l.sess, l.a, l.be, l.prov, l.nextUser, l.nextAssistant, l.stream, "", l.compacts(), nil, l.extras)
}

// claimLeftover 在自主续轮正常收尾时取走残留插话,并占住会话的轮次锁(由 runLeftover
// 那一轮释放)。没有可续的交回 nil。
//
// 自主续轮不持轮次锁:锁在别人手里说明用户自己的一轮已经在跑或正排在后面,插话留给它
// 收尾。远端会话由 agentred 自己补发(见 remote.Runtime),这里不碰。
func (t *autonomousTurnRun) claimLeftover(ctx context.Context) (*leftoverTurn, *trylockMutex) {
	if backendTargetsRemote(t.be) {
		return nil, nil
	}
	runner, err := t.svc.selectRunner(ctx, t.be, t.sessionID)
	if err != nil {
		return nil, nil
	}
	lock := t.svc.lockFor(t.sessionID)
	if !lock.TryLock() {
		return nil, nil
	}
	pending := t.svc.takeLeftover(ctx, runner, t.sessionID)
	if len(pending) == 0 {
		lock.Unlock()
		return nil, nil
	}
	return &leftoverTurn{
		svc: t.svc, sess: t.sess, be: t.be, runner: runner,
		previous: t.assistantMsg, stream: t.stream, pending: pending,
	}, lock
}

// runLeftover 在自己的 goroutine 里跑 begin 落下的那一轮:watcher 要接着收下一轮自主
// 续轮,不能被它占住。
func (t *autonomousTurnRun) runLeftover(ctx context.Context, next *leftoverTurn, lock *trylockMutex) {
	s, sid, assistantID := t.svc, t.sessionID, next.nextAssistant.ID
	s.markStreamRunningForTest(assistantID)
	seat := s.turnHandover.Begin(sid)
	next.extras.seat = seat
	s.runInSeat(ctx, sid, lock, seat, func(turnCtx, runCtx context.Context) {
		defer next.releaseLive()
		defer s.markStreamDoneForTest(assistantID)
		// 自主续轮只带着 watcher 启动时那份后端;真要开一轮,Agent 与供应商按现在的来。
		a, be, prov, err := s.resolveBackend(runCtx, next.sess, next.sess.AgentID, next.sess.ProjectID)
		if err != nil {
			next.fail(runCtx, err)
			return
		}
		if prov, next.extras.providerFallbackNotice, err = s.resolveSessionProvider(runCtx, next.sess, be, prov); err != nil {
			next.a = a
			next.fail(runCtx, err)
			return
		}
		next.a, next.be, next.prov = a, be, prov
		next.run(turnCtx, runCtx)
	})
}
