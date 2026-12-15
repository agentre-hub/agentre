package review_svc

import (
	"context"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func (s *reviewSvc) StopWork(ctx context.Context, req *StopWorkRequest) error {
	if req == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	row, err := s.resolveReview(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return err
	}
	conv, _, _, err := s.resolveWorkConversation(ctx, row, req.Role, req.AgentID, req.AgentSyncID, req.Conversation)
	if err != nil {
		return err
	}
	if s.messenger == nil {
		return i18n.NewError(ctx, code.OperationFailed)
	}
	if err := s.messenger.Stop(ctx, conv); err != nil {
		return err
	}
	logger.Ctx(ctx).Info("review_svc.StopWork: stopped review conversation",
		zap.Int64("reviewId", row.ID), zap.String("role", req.Role))
	return nil
}

func (s *reviewSvc) ResumeWork(ctx context.Context, req *ResumeWorkRequest) (*DeliveryResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	row, err := s.resolveReview(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}
	conv, role, agentSyncID, err := s.resolveWorkConversation(ctx, row, req.Role, req.AgentID, req.AgentSyncID, req.Conversation)
	if err != nil {
		return nil, err
	}
	if s.messenger == nil {
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}
	prompt := sharedreview.ResumePrompt(sharedreview.ResumePromptInput{
		ReviewSyncID: row.SyncID,
		Title:        row.Title,
		Round:        row.Round,
		Role:         role,
	})
	deliveryRole := DeliveryRoleOrigin
	if role == sharedreview.RoleReview {
		deliveryRole = DeliveryRoleReviewer
	}
	d := s.messenger.Deliver(ctx, DeliveryTarget{
		Role:         deliveryRole,
		Conversation: conv,
		AgentSyncID:  agentSyncID,
		ProjectID:    row.ProjectID,
		Title:        row.Title,
	}, prompt, nil)
	logger.Ctx(ctx).Info("review_svc.ResumeWork: resumed review conversation",
		zap.Int64("reviewId", row.ID), zap.String("role", role), zap.String("deliveryState", string(d.State)))
	return &d, nil
}

func (s *reviewSvc) resolveWorkConversation(
	ctx context.Context,
	row *review_entity.Review,
	role string,
	agentID int64,
	agentSyncID string,
	explicitConv string,
) (conv string, resolvedRole string, resolvedAgentSync string, err error) {
	role = strings.TrimSpace(role)
	explicitConv = strings.TrimSpace(explicitConv)
	agentSyncID = strings.TrimSpace(agentSyncID)
	if agentSyncID == "" && agentID > 0 {
		if ag, aerr := agent_repo.Agent().Find(ctx, agentID); aerr == nil && ag != nil {
			agentSyncID = ag.SyncID
		}
	}

	revs, _ := row.Reviewers()
	if explicitConv != "" {
		if row.OriginConversation == explicitConv {
			return explicitConv, sharedreview.RoleFix, row.OriginAgentSyncID, nil
		}
		for _, rv := range revs {
			if rv.Kind == sharedreview.ActorAgent && rv.Conversation == explicitConv {
				return explicitConv, sharedreview.RoleReview, rv.AgentSyncID, nil
			}
		}
		return "", "", "", i18n.NewError(ctx, code.ReviewConversationNotFound)
	}

	if role == sharedreview.RoleFix || (role == "" && agentSyncID == "") {
		if row.OriginConversation == "" {
			return "", "", "", i18n.NewError(ctx, code.ReviewConversationNotFound)
		}
		return row.OriginConversation, sharedreview.RoleFix, row.OriginAgentSyncID, nil
	}

	for _, rv := range revs {
		if rv.Kind == sharedreview.ActorAgent && rv.Conversation != "" {
			if agentSyncID == "" || rv.AgentSyncID == agentSyncID {
				return rv.Conversation, sharedreview.RoleReview, rv.AgentSyncID, nil
			}
		}
	}
	// 只点名 agent、没带 role（界面的停止 / 继续就是这样）：不是审阅者时认来源会话的修改方。
	if role == "" && agentSyncID != "" && agentSyncID == row.OriginAgentSyncID && row.OriginConversation != "" {
		return row.OriginConversation, sharedreview.RoleFix, row.OriginAgentSyncID, nil
	}
	return "", "", "", i18n.NewError(ctx, code.ReviewConversationNotFound)
}

func (s *reviewSvc) RequestReview(ctx context.Context, req *RequestReviewRequest) (*RequestReviewResult, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if s.messenger == nil {
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}

	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	// 检查会话能否运行 agrctl（例如 Codex 只读沙箱或内置后端拒绝）。
	canRun, reason, err := s.messenger.CanRunAgrctl(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	if !canRun {
		logger.Ctx(ctx).Info("review_svc.RequestReview: session cannot run agrctl",
			zap.Int64("sessionId", sess.ID), zap.String("reason", reason))
		return nil, i18n.NewError(ctx, code.ReviewArrangeUnavailable)
	}

	// 同一会话已有待处理的「整理成审阅」请求时拒绝重复发送。
	if !s.tryMarkPendingArrange(sess.ID) {
		return nil, i18n.NewError(ctx, code.ReviewArrangePending)
	}

	prompt := sharedreview.ArrangePrompt(sharedreview.ArrangePromptInput{HasCode: req.HasCode})
	d := s.messenger.Deliver(ctx, DeliveryTarget{
		Role:         DeliveryRoleOrigin,
		Conversation: sess.ConversationID,
		AgentID:      sess.AgentID,
		ProjectID:    sess.ProjectID,
		Title:        sess.Title,
	}, prompt, nil)
	if d.State == DeliveryStateFailed {
		s.clearPendingArrange(sess.ID)
	} else {
		sync_svc.NotifyConfigChanged(syncwire.KindReview)
	}

	logger.Ctx(ctx).Info("review_svc.RequestReview: arrange prompt delivered",
		zap.Int64("sessionId", sess.ID), zap.String("deliveryState", string(d.State)))
	return &RequestReviewResult{Delivery: d}, nil
}

// SessionArrangeStatus 查询会话能否运行 agrctl 以及当前是否处于「整理中」（由 Go 侧单一真源维护）。
func (s *reviewSvc) SessionArrangeStatus(ctx context.Context, sessionID int64) (*SessionArrangeStatus, error) {
	if sessionID <= 0 || s.messenger == nil {
		return &SessionArrangeStatus{CanRun: false, ReasonCode: "no_backend"}, nil
	}
	arranging := s.isPendingArrange(sessionID)
	canRun, reason, err := s.messenger.CanRunAgrctl(ctx, sessionID)
	if err != nil {
		if hasErrCode(err, code.ChatSessionNotFound) {
			return &SessionArrangeStatus{CanRun: false, ReasonCode: "no_backend", Arranging: arranging}, nil
		}
		return nil, err
	}
	if canRun {
		return &SessionArrangeStatus{CanRun: true, Arranging: arranging}, nil
	}
	return &SessionArrangeStatus{
		CanRun:     false,
		ReasonCode: classifyAgrctlReasonCode(reason),
		Reason:     reason,
		Arranging:  arranging,
	}, nil
}

func classifyAgrctlReasonCode(reason string) string {
	lower := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(lower, "codex") && strings.Contains(lower, "read-only"):
		return "codex_read_only"
	case strings.Contains(lower, "builtin"):
		return "builtin"
	case strings.Contains(lower, "no backend") || strings.Contains(lower, "session not found"):
		return "no_backend"
	default:
		return "unsupported"
	}
}

// OnSessionTurnEnded 在会话一轮结束时由 chat_svc 异步回调：
// 1. 清除该会话的「整理成审阅」待处理态（恢复可点），若确实清除了待处理态则通知界面刷新；
// 2. 若这一轮源自某条已投递的对话串回复，且 agent 在本轮结束前未写回该对话串，则记录 chat_reply_*。
func (s *reviewSvc) OnSessionTurnEnded(ctx context.Context, ev chat_svc.TurnEndedEvent) {
	if ev.SessionID > 0 && s.clearPendingArrange(ev.SessionID) {
		sync_svc.NotifyConfigChanged(syncwire.KindReview)
	}
	conv := strings.TrimSpace(ev.ConversationID)
	if conv == "" {
		return
	}
	watches := s.popThreadReplyWatches(conv)
	if len(watches) == 0 || ev.StopErr != nil || ev.MessageID <= 0 {
		return
	}

	var agentSyncID string
	if ev.AgentID > 0 {
		if ag, err := agent_repo.Agent().Find(ctx, ev.AgentID); err == nil && ag != nil {
			agentSyncID = ag.SyncID
		}
	}

	msgIDStr := strconv.FormatInt(ev.MessageID, 10)
	now := s.now()
	for _, w := range watches {
		s.recordChatOnlyReplyIfMissing(ctx, w, conv, msgIDStr, ev.AgentID, agentSyncID, now)
	}
}

func (s *reviewSvc) recordChatOnlyReplyIfMissing(
	ctx context.Context,
	w pendingThreadReplyWatch,
	conversation, messageID string,
	agentID int64,
	agentSyncID string,
	now int64,
) {
	unlock := s.locks.lock(w.reviewID)
	defer unlock()

	th, err := review_repo.ReviewThread().Find(ctx, w.threadID)
	if err != nil || th == nil || th.Draft {
		return
	}
	comments, err := review_repo.ReviewComment().ListByThread(ctx, th.ID)
	if err != nil {
		return
	}
	for _, c := range comments {
		if c != nil && c.ActorKind == sharedreview.ActorAgent && c.Createtime >= w.repliedAt {
			// agent 已经写回对话串，不记 chat_reply_*。
			return
		}
	}

	th.ChatReplyConversation = conversation
	th.ChatReplyMessage = messageID
	th.ChatReplyAgentID = agentID
	th.ChatReplyAgentSyncID = agentSyncID
	th.ChatReplyAt = now
	th.Updatetime = now
	if err := review_repo.ReviewThread().Update(ctx, th); err != nil {
		logger.Ctx(ctx).Warn("review_svc.OnSessionTurnEnded: update thread chat_reply failed",
			zap.Int64("threadId", th.ID), zap.Error(err))
		return
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindReviewThread, th.ID, th.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewThread)
}

func (s *reviewSvc) tryMarkPendingArrange(sessionID int64) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.pendingArrange[sessionID] {
		return false
	}
	s.pendingArrange[sessionID] = true
	return true
}

func (s *reviewSvc) isPendingArrange(sessionID int64) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.pendingArrange[sessionID]
}

func (s *reviewSvc) clearPendingArrange(sessionID int64) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if !s.pendingArrange[sessionID] {
		return false
	}
	delete(s.pendingArrange, sessionID)
	return true
}

func (s *reviewSvc) trackThreadReplyWatch(conversation string, reviewID, threadID int64, threadSyncID string, repliedAt int64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	list := s.pendingReplies[conversation]
	for i := range list {
		if list[i].threadID == threadID {
			list[i].repliedAt = repliedAt
			s.pendingReplies[conversation] = list
			return
		}
	}
	s.pendingReplies[conversation] = append(list, pendingThreadReplyWatch{
		reviewID:     reviewID,
		threadID:     threadID,
		threadSyncID: threadSyncID,
		repliedAt:    repliedAt,
	})
}

func (s *reviewSvc) clearThreadReplyWatch(threadID int64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for conv, list := range s.pendingReplies {
		filtered := list[:0]
		for _, w := range list {
			if w.threadID != threadID {
				filtered = append(filtered, w)
			}
		}
		if len(filtered) == 0 {
			delete(s.pendingReplies, conv)
		} else {
			s.pendingReplies[conv] = filtered
		}
	}
}

func (s *reviewSvc) popThreadReplyWatches(conversation string) []pendingThreadReplyWatch {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	watches := s.pendingReplies[conversation]
	delete(s.pendingReplies, conversation)
	return watches
}
