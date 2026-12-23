package chat_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/goal"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/projectsync"
)

// 目标(codex goal)链路已迁到 chat_svc/goal;这里只留 DTO 边界与惰性装配。
func (s *chatSvc) goals() *goal.Controller {
	s.goalsOnce.Do(func() { s.goalsImpl = goal.New(chatGoalHost{s: s}) })
	return s.goalsImpl
}

func (s *chatSvc) GetGoal(ctx context.Context, req *GoalRequest) (*GoalResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	g, err := s.goals().Get(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	return &GoalResponse{Goal: chatGoalFromRuntime(g)}, nil
}

func (s *chatSvc) SetGoal(ctx context.Context, req *SetGoalRequest) (*GoalResponse, error) {
	// 设置目标会让 codex 自己开轮:退出应用的收尾开始后与发消息一样拒绝。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if req.Objective == nil && req.Status == nil && req.TokenBudget == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	g, err := s.goals().Set(ctx, req.SessionID, goal.Patch{
		Objective:   req.Objective,
		Status:      req.Status,
		TokenBudget: req.TokenBudget,
	})
	if err != nil {
		return nil, err
	}
	return &GoalResponse{Goal: chatGoalFromRuntime(g)}, nil
}

func (s *chatSvc) StartGoal(ctx context.Context, req *StartGoalRequest) (*StartGoalResponse, error) {
	// 设置目标会让 codex 自己开轮:退出应用的收尾开始后与发消息一样拒绝。
	if err := agentruntime.AdmitTurn(); err != nil {
		return nil, err
	}
	if req == nil || req.AgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if req.Objective == nil || strings.TrimSpace(*req.Objective) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sessionID, g, err := s.goals().Start(ctx, goal.StartInput{
		AgentID:         req.AgentID,
		ProjectID:       req.ProjectID,
		PermissionMode:  req.PermissionMode,
		Objective:       *req.Objective,
		Patch:           goal.Patch{Status: req.Status, TokenBudget: req.TokenBudget},
		ProviderKey:     req.ProviderKey,
		ModelKey:        req.ModelKey,
		ReasoningEffort: req.ReasoningEffort,
	})
	if err != nil {
		return nil, err
	}
	return &StartGoalResponse{SessionID: sessionID, Goal: chatGoalFromRuntime(g)}, nil
}

func (s *chatSvc) ClearGoal(ctx context.Context, req *ClearGoalRequest) (*ClearGoalResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	cleared, err := s.goals().Clear(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	return &ClearGoalResponse{Cleared: cleared}, nil
}

func (h chatGoalHost) ResolveBackend(
	ctx context.Context, sess *chat_entity.Session, agentID, projectID int64,
) (*agent_entity.Agent, *engine_profile_entity.Backend, *llm_provider_entity.LLMProvider,
	func(context.Context) error, error) {
	a, be, prov, pin, err := h.s.resolveTurn(ctx, sess, agentID, projectID, turnPick{})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return a, be, prov, func(ctx context.Context) error { return h.s.pinTurn(ctx, sess, pin) }, nil
}

func (h chatGoalHost) ResolveNewSessionBackend(
	ctx context.Context, agentID, projectID int64,
) (*agent_entity.Agent, *engine_profile_entity.Backend, *llm_provider_entity.LLMProvider,
	func(context.Context, *chat_entity.Session) error, error) {
	a, be, prov, pin, err := h.s.resolveTurn(ctx, nil, agentID, projectID, turnPick{})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return a, be, prov, func(ctx context.Context, sess *chat_entity.Session) error {
		return h.s.createPinnedSession(ctx, sess, pin)
	}, nil
}

func (h chatGoalHost) ResolveSessionProvider(
	ctx context.Context, sess *chat_entity.Session,
	be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
) (*llm_provider_entity.LLMProvider, *blocks.NoticeBlock, error) {
	return h.s.resolveSessionProvider(ctx, sess, be, prov)
}

func (h chatGoalHost) ValidateSessionModelTarget(
	ctx context.Context, be *engine_profile_entity.Backend, providerKey, modelKey string,
) (*llm_provider_entity.LLMProvider, error) {
	return h.s.validateNewSessionTarget(ctx, be, providerKey, modelKey)
}

func (h chatGoalHost) SelectRunner(
	ctx context.Context, be *engine_profile_entity.Backend, sessionID int64,
) (agentruntime.Runtime, error) {
	return h.s.selectRunner(ctx, be, sessionID)
}

func (h chatGoalHost) EffectiveLLM(
	ctx context.Context, sess *chat_entity.Session,
	be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
) (*agentruntime.EffectiveLLMConfig, error) {
	return h.s.effectiveLLMForNonRemoteTurn(ctx, sess, be, prov)
}

func (h chatGoalHost) AttachGateway(ctx context.Context, sess *chat_entity.Session, req *agentruntime.GoalRequest) error {
	if backendTargetsRemote(req.Backend) || !shouldSignChatGateway(req.Backend, req.Provider) {
		return nil
	}
	url, token, err := h.s.sessionGateway(ctx, sess, req.Backend, req.Provider)
	if err != nil {
		return err
	}
	req.GatewayURL, req.GatewayToken = url, token
	h.s.meterGatewayUsage(ctx, sess, req.Backend, goalSpender(ctx, sess, *req))
	return nil
}

// FollowGoal 订阅进程在轮次之间花掉的用量。远端执行的不走:那台 agentred 自己订阅。
func (h chatGoalHost) FollowGoal(
	ctx context.Context, sess *chat_entity.Session, runner agentruntime.GoalController,
	req agentruntime.GoalRequest, g *agentruntime.Goal,
) {
	src, ok := runner.(agentruntime.SubagentActivitySource)
	if !ok || g == nil || g.ProcessID == 0 {
		return
	}
	by := userTurnAttribution(sess, req.Backend, goalSpender(ctx, sess, req))
	h.s.startSubagentActivityWatcher(sess.ID, g.ProcessID, req.Backend, src, &by)
}

// goalSpender 是目标自己开的轮次花掉的 token 记在谁名下,写成 userTurnAttribution 认的样子。
func goalSpender(ctx context.Context, sess *chat_entity.Session, req agentruntime.GoalRequest) agentruntime.RunRequest {
	// 失败已由 projectsync 记日志;项目标识留空。
	projectSyncID, _ := projectsync.OfSession(ctx, sess)
	return agentruntime.RunRequest{
		Backend: req.Backend, AgentSyncID: req.AgentSyncID, ProjectSyncID: projectSyncID,
		Provider: req.Provider, Effective: req.Effective, GatewayToken: req.GatewayToken,
	}
}

func (h chatGoalHost) ResolveSessionCwd(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend,
) (string, error) {
	return sessionCwd(ctx, sess, be.DeviceFingerprint)
}

func (h chatGoalHost) RemoteLeaseFor(ctx context.Context, be *engine_profile_entity.Backend) (int64, bool) {
	if !backendTargetsRemote(be) {
		return 0, false
	}
	return localPairedDeviceID(ctx, be.DeviceFingerprint)
}

func (h chatGoalHost) ReleaseRemoteRuntime(deviceID, sessionID int64) {
	h.s.releaseRemoteRuntime(deviceID, sessionID)
}

func (h chatGoalHost) ResolveProjectContext(ctx context.Context, projectID, agentID int64) (int64, error) {
	return h.s.resolveProjectContext(ctx, projectID, agentID)
}

func (h chatGoalHost) SessionTitle(text string) string { return sessionTitleFromFirstMessage(text) }

func (h chatGoalHost) Fail(ctx context.Context, cause error) error {
	return operationFailedWithCause(ctx, cause)
}

func chatGoalFromRuntime(g *agentruntime.Goal) *ChatGoal {
	if g == nil {
		return nil
	}
	return &ChatGoal{
		ThreadID:        g.ThreadID,
		Objective:       g.Objective,
		Status:          g.Status,
		TokenBudget:     g.TokenBudget,
		TokensUsed:      g.TokensUsed,
		TimeUsedSeconds: g.TimeUsedSeconds,
		CreatedAt:       g.CreatedAt,
		UpdatedAt:       g.UpdatedAt,
	}
}
