package chat_svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/gogo"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/transcriptfork"
)

// turnStart 承载 startTurn 一次开轮期间的全部可变状态。每个阶段方法内部负责自己的
// 清理,失败时把错误原样交回 startTurn;轮次锁由 startTurn 放。
type turnStart struct {
	svc *chatSvc

	sess        *chat_entity.Session
	a           *agent_entity.Agent
	be          *engine_profile_entity.Backend
	prov        *llm_provider_entity.LLMProvider
	userBlocks  []blocks.ContentBlock
	preTx       func(txCtx context.Context) error
	replacement *transcriptfork.Lifecycle
	forkAnchor  string
	extras      turnExtras

	lock         *trylockMutex
	userMsg      *chat_entity.Message
	assistantMsg *chat_entity.Message
	// userMessageSeq 是用户那一行在 emitTurnStarted 里取到的最高持久帧号。它随
	// SendResponse 交回发起方:对端经 runtime.run 派发进来时,发起方据它把游标推进到
	// 「我已经持有的内容」(spec 2026-09-07 决策 1)。本机自己发消息时没有对端要对齐,
	// 这一格照样有值但没人读。
	userMessageSeq int64
	// userMessageMinSeq 是同一条用户消息占掉的持久帧里最低的那个号。发起方拿它比
	// 闸门:带附件的用户消息占不止一帧,只有最高号时闸门再也不成立。
	userMessageMinSeq int64
	// savedFailure 非 nil 时:两行已经落库、不会再撤回,但这一轮跑不起来了(见 startPreparedRun)。
	savedFailure error

	prepared                *preparedTurnRun
	turnCtx                 context.Context
	cancel                  context.CancelFunc
	stopRequestCancel       func() bool
	turnControl             *activeTurnControl
	startupCancelRegistered bool
}

// open 走完开跑之前的各个阶段,失败时什么都没有留下(已经落库的替换由各阶段自己撤回)。
func (ts *turnStart) open(ctx context.Context) error {
	for _, stage := range []func(context.Context) error{
		ts.buildMessages, ts.settleSession, ts.piPreflight, ts.persistTurnMessages, ts.startPreparedRun,
	} {
		if err := stage(ctx); err != nil {
			return err
		}
	}
	return nil
}

// newUserMessage 组出一轮的用户消息(不落库)。
func newUserMessage(
	sess *chat_entity.Session,
	userBlocks []blocks.ContentBlock,
	source peerMessageSource,
	surfaceReplies []agentruntime.SurfaceReply,
	origin *agentruntime.TurnOrigin,
) (*chat_entity.Message, error) {
	msg := &chat_entity.Message{SessionID: sess.ID, Role: "user"}
	_ = msg.SetBlocks(userBlocks)
	if err := persistPeerMessageSource(msg, source); err != nil {
		return nil, err
	}
	if err := persistUserSurfaceReplies(msg, surfaceReplies); err != nil {
		return nil, err
	}
	if err := persistUserOrigin(msg, origin); err != nil {
		return nil, err
	}
	return msg, nil
}

// buildMessages 组出 user / assistant 两行(此时尚未落库)并解析本轮执行侧配置;只读不写。
func (ts *turnStart) buildMessages(ctx context.Context) error {
	userMsg, err := newUserMessage(ts.sess, ts.userBlocks, ts.extras.peerSource, ts.extras.surfaceReplies, ts.extras.origin)
	if err != nil {
		return operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", ts.sess.ID),
			zap.String("sourceDevice", string(ts.extras.peerSource.Device)))
	}
	userMsg.DeviceFingerprint = ts.be.DeviceFingerprint
	ts.userMsg = userMsg

	// 解析本轮执行侧配置（EffectiveLLMConfig v1 seam）：provider-default 在 turn 入口
	// 解析 Provider 当前默认模型，assistantMsg.Model 用解析出的 ModelID 占位（真正执行
	// 后由 result.Model 覆盖）。远端 backend 由 daemon 自家解析，desktop 不解析、不发
	// 本地结果（effectiveLLMForNonRemoteTurn 返回 nil）。
	cfg, err := ts.svc.effectiveLLMForNonRemoteTurn(ctx, ts.sess, ts.be, ts.prov)
	if err != nil {
		return err
	}
	model := ""
	if cfg != nil {
		model = cfg.ModelID
	}
	ts.assistantMsg = &chat_entity.Message{
		SessionID:         ts.sess.ID,
		DeviceFingerprint: ts.be.DeviceFingerprint,
		Role:              "assistant",
		BlocksJSON:        "[]",
		Model:             model,
	}
	return nil
}

// settleSession 在这一轮产生任何副作用之前钉住会话(spec 2026-11-25 决策 10;早已钉住的会话是
// no-op),再应用这一轮请求的权限模式。顺序不能换:应用权限模式要取 runner,远端会话因此借连接
// 并写执行设备列。权限模式先校验再钉住 —— 一轮必然被拒的请求不该把会话定下来。
func (ts *turnStart) settleSession(ctx context.Context) error {
	modes, requested := ts.svc.permissionModes(), ts.extras.permission
	mode, err := modes.CheckRequested(ctx, ts.sess, ts.be, requested.mode, requested.allowWaiting)
	if err == nil {
		err = ts.svc.pinTurn(ctx, ts.sess, ts.extras.pin)
	}
	if err == nil && mode != "" {
		err = modes.Persist(ctx, ts.sess, ts.be, mode)
	}
	return err
}

func (ts *turnStart) clearSynchronousTurn() {
	if ts.stopRequestCancel != nil {
		ts.stopRequestCancel()
		ts.stopRequestCancel = nil
	}
	if ts.cancel != nil {
		ts.cancel()
	}
	if ts.startupCancelRegistered {
		ts.svc.activeCancels.CompareAndDelete(ts.sess.ID, ts.turnControl)
		ts.svc.aborted.Delete(ts.sess.ID)
		ts.startupCancelRegistered = false
	}
}

// piPreflight 让 Pi 在事务之前备好 RPC 进程(必要时 fork)但扣住 prompt。
func (ts *turnStart) piPreflight(ctx context.Context) error {
	// Pi prepares/restores its RPC process and, when requested, forks before the
	// transaction, but deliberately withholds the prompt. Register cancellation
	// before preflight so Stop and request cancellation reach both phases.
	if ts.replacement != nil && ts.be.IsPiAgent() {
		runCtx := db.WithContextDB(context.Background(), db.Ctx(ctx))
		ts.turnCtx, ts.cancel = context.WithCancel(runCtx)
		ts.turnControl = &activeTurnControl{cancel: ts.cancel}
		ts.stopRequestCancel = context.AfterFunc(ctx, ts.cancel)
		ts.svc.activeCancels.Store(ts.sess.ID, ts.turnControl)
		ts.startupCancelRegistered = true
		var err error
		ts.prepared, err = ts.svc.prepareTurnRun(ts.turnCtx, ts.sess, ts.a, ts.be, ts.prov, ts.userMsg, ts.assistantMsg, ts.forkAnchor, false, true)
		if err != nil {
			ts.clearSynchronousTurn()
			logger.Ctx(ctx).Warn("chat_svc.startTurn: pi fork startup failed",
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type),
				zap.String("forkAnchor", ts.forkAnchor),
				zap.String("errorType", fmt.Sprintf("%T", err)))
			return err
		}
	}

	return nil
}

// persistTurnMessages 把本轮两行消息与 running 状态落进一个事务;Pi 转录替换
// 路径走另一条分支,先取 pre-prompt 身份再激活替换。
func (ts *turnStart) persistTurnMessages(ctx context.Context) error {
	if ts.replacement == nil {
		prevStatus := ts.sess.AgentStatus
		ts.sess.AgentStatus = "running"
		if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
			txCtx := db.WithContextDB(ctx, tx)
			if ts.preTx != nil {
				if err := ts.preTx(txCtx); err != nil {
					return err
				}
			}
			nextSeq, err := transcript_repo.Message().NextSeq(txCtx, ts.sess.ID)
			if err != nil {
				return err
			}
			ts.userMsg.Seq = nextSeq
			if err := transcript_repo.Message().Create(txCtx, ts.userMsg); err != nil {
				return err
			}
			ts.assistantMsg.Seq = nextSeq + 1
			if err := transcript_repo.Message().Create(txCtx, ts.assistantMsg); err != nil {
				return err
			}
			ts.sess.LastMessageAt = time.Now().UnixMilli()
			return chat_repo.Session().Update(txCtx, ts.sess)
		}); err != nil {
			ts.sess.AgentStatus = prevStatus
			return operationFailedWithCause(ctx, err,
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type))
		}
	} else {
		providerSessionID, err := ts.prepared.providerSessionIDBeforeStart()
		if err != nil {
			ts.clearSynchronousTurn()
			ts.svc.discardPreparedTurn(ts.sess.ID, ts.prepared)
			return operationFailedWithCause(ctx, err,
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type))
		}
		runningSession := *ts.sess
		runningSession.AgentStatus = "running"
		runningSession.LastMessageAt = time.Now().UnixMilli()
		runningSession.SetProviderSession(providerSessionID)
		if err := db.Ctx(ts.turnCtx).Transaction(func(tx *gorm.DB) error {
			txCtx := db.WithContextDB(ts.turnCtx, tx)
			if err := ts.replacement.Activate(txCtx, ts.sess, providerSessionID, ts.userMsg, ts.assistantMsg); err != nil {
				return err
			}
			return chat_repo.Session().Update(txCtx, &runningSession)
		}); err != nil {
			ts.clearSynchronousTurn()
			ts.svc.discardPreparedTurn(ts.sess.ID, ts.prepared)
			return operationFailedWithCause(ctx, err,
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type))
		}
		*ts.sess = runningSession
	}
	return nil
}

// startPreparedRun 把扣住的 prompt 真正发出去,并收尾 Pi 转录替换。
func (ts *turnStart) startPreparedRun(ctx context.Context) error {
	if ts.prepared != nil {
		if err := ts.prepared.start(ts.turnCtx); err != nil {
			mappingSession := *ts.sess
			mappingSession.ProviderSessionID = ""
			err = ts.svc.mapTurnError(ctx, &mappingSession, ts.be, err)
			ts.clearSynchronousTurn()
			ts.svc.discardPreparedTurn(ts.sess.ID, ts.prepared)
			if restoreErr := transcriptfork.Restore(ctx, ts.replacement, ts.sess); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore Pi transcript: %w", restoreErr))
			}
			logger.Ctx(ctx).Warn("chat_svc.startTurn: pi prompt startup failed",
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type),
				zap.String("forkAnchor", ts.forkAnchor),
				zap.String("errorType", fmt.Sprintf("%T", err)))
			return err
		}
		if finalizeErr := transcriptfork.Finalize(ctx, ts.replacement); finalizeErr != nil {
			ts.clearSynchronousTurn()
			ts.svc.discardPreparedTurn(ts.sess.ID, ts.prepared)
			pending := ts.replacement.RecoveryState() == chat_repo.ReplacementRecoveryPending
			if pending {
				if restoreErr := transcriptfork.Restore(ctx, ts.replacement, ts.sess); restoreErr != nil {
					finalizeErr = errors.Join(finalizeErr, fmt.Errorf("restore Pi transcript: %w", restoreErr))
				}
			}
			err := operationFailedWithCause(ctx, finalizeErr,
				zap.Int64("sessionId", ts.sess.ID),
				zap.Int64("agentId", ts.a.ID),
				zap.String("backendType", ts.be.Type),
				zap.String("recoveryState", string(ts.replacement.RecoveryState())))
			if pending {
				return err
			}
			// 替换已经确认:新两行留在转录里、原来的不会再回来。这不是「没能开跑」的拒绝,
			// 由 startTurn 按落库之后的失败收口。
			ts.savedFailure = err
			return nil
		}
		if ts.stopRequestCancel != nil {
			ts.stopRequestCancel()
			ts.stopRequestCancel = nil
		}
	}
	return nil
}

// emitTurnStarted 给非查看者发起的轮补一发会话级旁路事件,让已打开的面板画出提问、接上流。
func (ts *turnStart) emitTurnStarted(ctx context.Context, stream string) {
	// 用户消息此刻已落库,它的持久帧在这里取号 —— 必须赶在本轮 assistant 的任何一帧
	// 之前,否则下一次 attach 时它是唯一没编号的那一条,惰性补齐会把它排到整段回答
	// 之后(编号顺序就是补齐的重放顺序)。
	//
	// 这一轮从这里起算在跑:此后的切换 notice 扣到它收口之后(见 peer_notice_hold.go)。
	if ts.svc.peerTurnOpened(ts.sess.ID, stream) {
		// 开轮帧排在用户那一行之前:对端(控制台 / 账号镜像)据它把这条会话翻成在跑。
		ts.svc.publishPeerTurnStarted(ts.sess.ID)
	}
	ts.userMessageMinSeq, ts.userMessageSeq = ts.svc.publishPeerMessageFrames(ctx, ts.sess.ID, ts.userMsg, true)
	// 这里不另发 user_message **预览帧**(R18 的发起方标记):上面那一发已经把同一句话
	// 作为**持久帧**交出去了,而拿帧重建转录的消费方(浏览器控制台、桌面端 Peer Tab)对
	// 每条 user_message 都新建一条用户消息、不去重 —— 再发一条就画出两条。持久帧带号、
	// 进转录、参与补齐,预览帧这三样一样都没有。来源标识在 persistPeerMessageSource 里
	// 就盖上了。
	//
	// 非查看者发起的轮(子 agent 调用 / ctl 派发 / 账号对端,见
	// SendRequest.EmitTurnStartedBypass):per-turn 流名只有发起者能从
	// Send 响应拿到,该会话已打开(可能在后台)的 ChatPanel 拿不到 → 不接流、不翻 running。
	// 复用 autonomous 会话级旁路把流名 + 新 assistant 行推给它,让它走与自主轮相同的
	// openStream 路径实时渲染。前端 Send 默认不带此标志,避免发起者重复 openStream 双开流。
	if ts.extras.emitTurnStartedBypass {
		ts.svc.emitter.Emit(ctx, AutonomousStreamName(ts.sess.ID), ChatStreamEvent{
			Kind:             StreamAutonomousStarted,
			Stream:           stream,
			UserMessages:     userMessagesForEvent(ts.sess, ts.userMsg),
			AssistantMessage: chatMessageForEvent(ts.sess, ts.assistantMsg),
		})
	}
}

// dispatchTurn 注册取消入口,并把本轮真正交给后台 goroutine 执行。
func (ts *turnStart) dispatchTurn(ctx context.Context, stream string) {
	ts.svc.markStreamRunningForTest(ts.assistantMsg.ID)
	if ts.prepared == nil {
		runCtx := db.WithContextDB(context.Background(), db.Ctx(ctx))
		ts.turnCtx, ts.cancel = context.WithCancel(runCtx)
		ts.turnControl = &activeTurnControl{cancel: ts.cancel}
		// Non-prepared turns become cancellable immediately before async dispatch.
		ts.svc.activeCancels.Store(ts.sess.ID, ts.turnControl)
	}
	seat := ts.svc.turnHandover.Begin(ts.sess.ID)
	ts.extras.seat = seat
	// Prepared Pi turns were registered before synchronous preflight; all other
	// turns are registered above. Either way Stop can cancel before gogo.Go runs.
	gogo.Go(func() error {
		// defer 顺序：LIFO。先注册 unlock，最后释放；中间的 cancel cleanup
		// 跑在 lock 还持有期间，新 turn 起不来 → 直接 Delete 安全。
		defer ts.svc.leaveSeat(ts.sess.ID, seat)
		defer ts.lock.Unlock()
		defer ts.svc.markStreamDoneForTest(ts.assistantMsg.ID)
		defer func() {
			ts.svc.activeCancels.CompareAndDelete(ts.sess.ID, ts.turnControl)
			ts.cancel() // 兜底：runTurn 自己没 cancel（正常完成路径）也补一刀，无副作用
		}()
		ts.svc.runTurn(ts.turnCtx, ts.sess, ts.a, ts.be, ts.prov, ts.userMsg, ts.assistantMsg, stream, ts.forkAnchor, false, ts.prepared, ts.extras)
		return nil
	}, gogo.WithIgnorePanic())
}
