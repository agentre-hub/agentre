package chat_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
)

// openRequestID 交回一块还没人答复的提问 / 工具审批(含计划审批)的 requestID;别的块交回空串。
func openRequestID(b *ChatBlock) string {
	if ask := b.AskUserQuestion; ask != nil && !ask.Answered && !ask.Skipped && !ask.Expired {
		return ask.RequestID
	}
	if perm := b.ToolPermission; perm != nil && !perm.Resolved {
		return perm.RequestID
	}
	return ""
}

// expireRequest 把一块还没人答复的提问 / 工具审批标成作废(blocks.ToolPermissionBlock.Expired)。
func expireRequest(b *ChatBlock) {
	if b.AskUserQuestion != nil {
		b.AskUserQuestion.Expired = true
		if b.Canonical != nil && b.Canonical.UserAsk != nil {
			b.Canonical.UserAsk.Expired = true
		}
	}
	if b.ToolPermission == nil {
		return
	}
	b.ToolPermission.Resolved, b.ToolPermission.Expired = true, true
	if b.Canonical == nil {
		return
	}
	if perm := b.Canonical.ToolPermission; perm != nil {
		perm.Resolved, perm.Expired = true, true
	}
	if plan := b.Canonical.PlanApprove; plan != nil {
		plan.Resolved, plan.Expired, plan.Actions = true, true, nil
	}
}

// hasOpenRequest 快速扫描消息里是否存在还没人答复的提问或审批卡。
// 绝大多数读路径都没有,先扫一遍能零开销跳过 waiter 查询。
func hasOpenRequest(msgs []ChatMessage) bool {
	for i := range msgs {
		for j := range msgs[i].Blocks {
			if openRequestID(&msgs[i].Blocks[j]) != "" {
				return true
			}
		}
	}
	return false
}

// reconcileOpenRequests 用运行时真实的待决策快照校对读回的提问与审批卡:桌面端重启后 finalize 未及
// 运行,或请求在发起它的一轮结束之后才作废,库里都会残留未决的块;只要对应 waiter 已不在,就在投影
// 出口标成 expired(与 agrctl pending 同一真相源),避免前端把已丢失的请求画成可回答、点提交才报错。
//
// 执行端后端视图走 peerSessionExecBackend(与 PendingCtlWaiters / PendingPeerSessionWaiters
// 同源,直接读会话行上记着的远端设备指纹),避免 LoadSession 里 sessionPlace 不可用时把
// 远端会话误判成本机;执行端无法解析时不误标 expired。
func (s *chatSvc) reconcileOpenRequests(
	ctx context.Context,
	sess *chat_entity.Session,
	activeTurn bool,
	msgs []ChatMessage,
) {
	if !hasOpenRequest(msgs) || sess == nil {
		return
	}
	be, err := s.peerSessionExecBackend(ctx, sess)
	if err != nil || be == nil {
		return
	}
	live, known := s.awaitedRequestIDs(ctx, sess, be, activeTurn)
	if !known {
		return
	}
	for i := range msgs {
		for j := range msgs[i].Blocks {
			b := &msgs[i].Blocks[j]
			id := openRequestID(b)
			if _, ok := live[id]; id != "" && !ok {
				expireRequest(b)
			}
		}
	}
}

// awaitedRequestIDs 返回当前会话仍在等待答复的提问与工具审批的 requestID 集合;
// known=false 表示此刻无法权威确认(如远端 daemon 尚未重连且会话仍标记为 waiting/running,
// 或不实现 WaiterLister 的本机后端仍有活跃轮次),调用方不该误把它们标成已失效。
func (s *chatSvc) awaitedRequestIDs(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	activeTurn bool,
) (map[string]struct{}, bool) {
	if be == nil {
		return nil, false
	}
	if backendTargetsRemote(be) {
		if deviceID, ok := localPairedDeviceID(ctx, be.DeviceFingerprint); ok {
			if rt := s.cachedRemoteRuntime(deviceID); rt != nil {
				if res, err := rt.PendingWaiters(ctx, sess.ID); err == nil {
					return agentruntime.WaiterSnapshot{
						ToolPermissions: res.ToolPermissions, AskUserQuestions: res.AskUserQuestions,
					}.RequestIDs(), true
				}
			}
		}
		if sess != nil && (sess.AgentStatus == "waiting" || sess.AgentStatus == "running") {
			return nil, false
		}
		return nil, true
	}
	if lister := localWaiterLister(be); lister != nil {
		return lister.PendingWaiters(ctx, sess.ID).RequestIDs(), true
	}
	if activeTurn {
		return nil, false
	}
	return nil, true
}

// expireAbandonedRequests 在一轮收尾时把没人答复的提问与审批落成作废(handlers.AbandonedRequests),
// 走 runtime 自己报决议的同一条路。自己跑完的一轮先问引擎还在等哪些;被停止、被截断或出错的一轮
// (interrupted)全部作废。
func (s *chatSvc) expireAbandonedRequests(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	interrupted bool,
	acc *turn.Accumulator,
	emit turn.Emitter,
	turnCtx *turn.TurnContext,
) {
	open := handlers.AbandonedRequests(acc, nil)
	if len(open) == 0 {
		return
	}
	if !interrupted {
		awaited, known := s.awaitedRequestIDs(ctx, sess, be, false)
		if !known {
			return
		}
		open = handlers.AbandonedRequests(acc, awaited)
	}
	for _, ev := range open {
		s.publishPeerEvent(sess.ID, ev)
		s.observeRuntimePendingEvent(ctx, sess, nil, nil, ev)
		if err := s.dispatcher.Apply(ctx, ev, acc, emit, turnCtx); err != nil {
			logger.Ctx(ctx).Warn("chat_svc.expireAbandonedRequests: apply failed",
				zap.Int64("sessionId", sess.ID), zap.Error(err))
		}
	}
}

// askUserQuestionBlockToChatBlock 把持久化的 blocks.UserAskBlock 投影到前端
// 显示用的 ChatBlock。history 回放走 toChatMessage 时调用。Canonical 字段让
// 前端 CanonicalToolRouter 与 live 路径共用一份渲染入口(UserAskCard)。
func askUserQuestionBlockToChatBlock(b blocks.UserAskBlock) ChatBlock {
	return ChatBlock{
		Type: ChatBlockTypeAskUserQuestion,
		AskUserQuestion: &ChatBlockAskUserQuestion{
			RequestID: b.RequestID,
			Questions: b.Questions,
			Answered:  b.Answered,
			Answers:   b.Answers,
			Skipped:   b.Skipped,
			Expired:   b.Expired,
		},
		Canonical: view.FromCanonical(canonical.UserAsk{
			RequestID: b.RequestID,
			Questions: b.Questions,
			Answers:   b.Answers,
			Answered:  b.Answered,
			Skipped:   b.Skipped,
			Expired:   b.Expired,
		}),
	}
}

// AnswerUserQuestionRequest 前端答完题调 App.AnswerUserQuestion 时的 payload。
// RequestID 必填 —— 它是 agentre runtime 端 waiter 表的主键，也是 CLI
// 端 control_request.request_id。Skipped=true 时 Answers 可为空。
type AnswerUserQuestionRequest struct {
	SessionID int64                 `json:"sessionId"`
	RequestID string                `json:"requestId"`
	Answers   []blocks.AskAnswerDTO `json:"answers,omitempty"`
	Skipped   bool                  `json:"skipped,omitempty"`
}

// AnswerUserQuestionResponse 当前没有载荷；保留结构便于将来扩展
// （比如返回更新后的 ChatBlock 让前端重渲染）。
type AnswerUserQuestionResponse struct{}

// AnswerUserQuestion 把用户答案通过 backend 的 AskAnswerSink 投回正在等待的
// 交互请求，backend 收到答案后在同 turn 内继续推进。
//
// 流程：
//  1. 校验 session 存在 + 取 agent backend
//  2. s.selectRunner(ctx, be, sess.ID) 拿 runner；类型断言为 AskAnswerSink
//     —— claudecode / codex 均实现；其它 backend 接入时沿用同一接口
//  3. 反向转换 DTO → runtime 类型，再调 sink.SubmitAnswer
func (s *chatSvc) AnswerUserQuestion(ctx context.Context, req *AnswerUserQuestionRequest) (*AnswerUserQuestionResponse, error) {
	if req == nil || req.SessionID <= 0 || req.RequestID == "" {
		if req != nil {
			logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: invalid request",
				zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
		} else {
			logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: request is nil")
		}
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if !req.Skipped && len(req.Answers) == 0 {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: answers required for non-skipped request",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
	}
	if sess == nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: session not found",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil || a == nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: agent not found",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID), zap.Error(err))
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	// 会话钉住的引擎配置与设备（决策 10）—— 正在等待应答的这一轮已经跑在那里,答案必须
	// 投回同一个 runner,不能按成员当前生效的配置重新解析（那可能已经换成别的了）。
	be, err := sessionExecBackend(ctx, sess, a)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: session backend unresolved",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID), zap.Error(err))
		return nil, err
	}
	if be == nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: engine profile required",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}

	runner, err := s.selectRunner(ctx, be, sess.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: selectRunner failed",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID), zap.Error(err))
		return nil, runnerUnavailable(ctx, err)
	}
	sink, ok := runner.(agentruntime.AskAnswerSink)
	if !ok {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: runner does not implement AskAnswerSink",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID))
		return nil, i18n.NewError(ctx, code.EngineProfileTypeUnsupported)
	}

	rtAnswers := blocks.AnswersToRuntime(req.Answers)
	if err := sink.SubmitAnswer(ctx, req.SessionID, req.RequestID, nil, rtAnswers, req.Skipped); err != nil {
		logger.Ctx(ctx).Warn("chat_svc.AnswerUserQuestion: SubmitAnswer failed",
			zap.Int64("sessionId", req.SessionID), zap.String("requestId", req.RequestID), zap.Error(err))
		return nil, err
	}
	return &AnswerUserQuestionResponse{}, nil
}
