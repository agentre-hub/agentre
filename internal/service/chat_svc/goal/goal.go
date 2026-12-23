// Package goal 持有 codex「目标」(agentruntime.GoalController 端口)的会话侧编排:
// 解析会话上下文 → 取控制器 → 读/写/清目标,以及「以一个目标开一条新会话」。
//
// 它从 chat_svc 拆出来的判据是这条链路早就站在 agentruntime.GoalController 这个端口
// 之后:目标不写转录、不进 turn 队列、不碰 activeCancels —— 唯一伸进 chat_svc 的是
// 会话/Agent/后端/供应商的解析,以 Host 窄端口注入。
package goal

import (
	"context"
	"strings"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/ipc"
)

// Host 是本包对 chat_svc 的窄端口(ISP):只声明目标链路真正调用的那几件事。
// 会话表、runtime 注册表、i18n 错误码本包自己会用,不必经宿主。
type Host interface {
	// ResolveBackend 解析这条已落库的会话该用哪个 Agent / 后端（钉住的那份；没钉住时
	// 按派发方案现选，不写库）/ 供应商。pin 把现选的设备与引擎配置写进会话行（早已钉住时是
	// no-op）；会让会话开跑的操作必须先调它，返回错误时不能继续。
	ResolveBackend(ctx context.Context, sess *chat_entity.Session, agentID, projectID int64) (
		_ *agent_entity.Agent, _ *engine_profile_entity.Backend, _ *llm_provider_entity.LLMProvider,
		pin func(context.Context) error, _ error)
	// ResolveNewSessionBackend 与 ResolveBackend 同一解析，给尚未落库的新会话：create 建
	// 会话行，派发出来的设备与引擎配置在同一条写入里；返回错误时没有会话行，不能继续。
	ResolveNewSessionBackend(ctx context.Context, agentID, projectID int64) (
		_ *agent_entity.Agent, _ *engine_profile_entity.Backend, _ *llm_provider_entity.LLMProvider,
		create func(context.Context, *chat_entity.Session) error, _ error)
	// ResolveSessionProvider 把 agent 绑定的供应商按会话覆盖/回退解析成本轮真正生效的那家。
	ResolveSessionProvider(
		ctx context.Context, sess *chat_entity.Session,
		be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
	) (*llm_provider_entity.LLMProvider, *blocks.NoticeBlock, error)
	// SelectRunner 取本地 / 远端 runner。
	SelectRunner(ctx context.Context, be *engine_profile_entity.Backend, sessionID int64) (agentruntime.Runtime, error)
	// EffectiveLLM 交出与 turn 同源的执行侧配置(远端为 keys-only)。
	EffectiveLLM(
		ctx context.Context, sess *chat_entity.Session,
		be *engine_profile_entity.Backend, prov *llm_provider_entity.LLMProvider,
	) (*agentruntime.EffectiveLLMConfig, error)
	// AttachGateway 给 req 带上这条会话连本机网关的常驻凭证(与 turn 同一个),并把经它的用量认到
	// 会话上;不经本机网关的不动。goal 起的进程会留给后面的轮次用,不带它就一直绕过所选供应商。
	AttachGateway(ctx context.Context, sess *chat_entity.Session, req *agentruntime.GoalRequest) error
	// FollowGoal 在目标设好之后接住跑它的进程:目标让 CLI 自己开的轮次没有对应的用户轮,花掉的
	// 用量要在这里认到会话上。
	FollowGoal(ctx context.Context, sess *chat_entity.Session, runner agentruntime.GoalController,
		req agentruntime.GoalRequest, goal *agentruntime.Goal)
	// ResolveSessionCwd 解析这条会话的工作目录。
	ResolveSessionCwd(ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend) (string, error)
	// RemoteLeaseFor 报告这一档是否跑在远端,以及它对应的本机配对行 ID。
	// (deviceID, true) 时调用方在用完控制器后必须 ReleaseRemoteRuntime。
	RemoteLeaseFor(ctx context.Context, be *engine_profile_entity.Backend) (int64, bool)
	// ReleaseRemoteRuntime 归还一次远端租约引用。
	ReleaseRemoteRuntime(deviceID, sessionID int64)
	// ValidateSessionModelTarget 校验新会话所选 ModelTarget 可在这一档上运行，返回它指向的
	// 供应商（双空 key 返回 nil = 跟随 agent 绑定）。与首条 Send 建会话同一套校验口径。
	ValidateSessionModelTarget(ctx context.Context, be *engine_profile_entity.Backend, providerKey, modelKey string) (
		*llm_provider_entity.LLMProvider, error)
	// ResolveProjectContext 校验并归一 StartGoal 传来的 projectID。
	ResolveProjectContext(ctx context.Context, projectID, agentID int64) (int64, error)
	// SessionTitle 由首条文本派生会话标题。
	SessionTitle(text string) string
	// Fail 是宿主的通用失败包装(cause 一并进日志与前端)。
	Fail(ctx context.Context, cause error) error
}

// Controller 是目标链路的编排者。
type Controller struct{ host Host }

// New 构造编排者。
func New(host Host) *Controller { return &Controller{host: host} }

// Patch 是 SetGoal 的三个可选字段;三个都为 nil 由调用方拒绝(InvalidParameter)。
type Patch struct {
	Objective   *string
	Status      *string
	TokenBudget *int
}

// StartInput 是 StartGoal 的入参。
type StartInput struct {
	AgentID        int64
	ProjectID      int64
	PermissionMode string
	Objective      string
	Patch          Patch
	// ProviderKey / ModelKey / ReasoningEffort 是草稿态的瞬态选择，随这次建会话一起
	// 校验并落库（与首条 Send 建会话同一条规则）。
	ProviderKey     string
	ModelKey        string
	ReasoningEffort string
}

// Get 读取该会话当前的目标。
func (c *Controller) Get(ctx context.Context, sessionID int64) (*agentruntime.Goal, error) {
	controller, goalReq, release, err := c.controller(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	goal, err := controller.GetGoal(ctx, goalReq)
	if err != nil {
		logger.Ctx(ctx).Warn("goal.Get: runner.GetGoal failed",
			zap.Int64("sessionId", sessionID),
			zap.Error(err))
		return nil, i18n.NewError(ctx, code.ChatGoalInternal)
	}
	return goal, nil
}

// Set 写入/更新该会话的目标。
func (c *Controller) Set(ctx context.Context, sessionID int64, patch Patch) (*agentruntime.Goal, error) {
	sess, a, be, prov, pin, err := c.sessionContext(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	// 设置目标会让会话开跑：还没钉住的会话（例如导入的）先钉住，钉不上就不碰 runtime。
	if err := pin(ctx); err != nil {
		return nil, err
	}
	goal, release, err := c.setOnSession(ctx, sess, a, be, prov, patch)
	defer release()
	return goal, err
}

// Clear 清掉该会话的目标。
func (c *Controller) Clear(ctx context.Context, sessionID int64) (bool, error) {
	controller, goalReq, release, err := c.controller(ctx, sessionID)
	if err != nil {
		return false, err
	}
	defer release()
	cleared, err := controller.ClearGoal(ctx, goalReq)
	if err != nil {
		logger.Ctx(ctx).Warn("goal.Clear: runner.ClearGoal failed",
			zap.Int64("sessionId", sessionID),
			zap.Error(err))
		return false, i18n.NewError(ctx, code.ChatGoalInternal)
	}
	return cleared, nil
}

// Start 以一个目标开一条新会话:建会话行(连同钉住) → 下发目标 → 把 codex 交回的 threadID
// 记成 provider session。threadID 为空视为失败(会话没有可续的 provider 侧身份)。
func (c *Controller) Start(ctx context.Context, in StartInput) (int64, *agentruntime.Goal, error) {
	// 全新会话，还没有钉住什么；projectID 用请求原始值 —— ResolveProjectContext 的默认 /
	// 成员校验发生在下面，这里只用来喂派发的「那台设备上有没有这个项目的路径」判据，两边
	// 算的是同一个 project id。
	a, be, prov, create, err := c.host.ResolveNewSessionBackend(ctx, in.AgentID, in.ProjectID)
	if err != nil {
		return 0, nil, err
	}
	if !be.IsCodex() {
		return 0, nil, i18n.NewError(ctx, code.ChatGoalUnsupported)
	}
	reasoningEffort := strings.TrimSpace(in.ReasoningEffort)
	if !engine_profile_entity.IsValidReasoningEffort(reasoningEffort) {
		return 0, nil, i18n.NewError(ctx, code.EngineProfileInvalidReasoningEffort)
	}
	providerKey := strings.TrimSpace(in.ProviderKey)
	modelKey := strings.TrimSpace(in.ModelKey)
	if providerKey != "" || modelKey != "" {
		sessionProv, verr := c.host.ValidateSessionModelTarget(ctx, be, providerKey, modelKey)
		if verr != nil {
			return 0, nil, verr
		}
		prov = sessionProv
	}
	projectID, err := c.host.ResolveProjectContext(ctx, in.ProjectID, in.AgentID)
	if err != nil {
		return 0, nil, err
	}
	permissionMode, err := ipc.CreatePermissionMode(ctx, be, in.PermissionMode)
	if err != nil {
		return 0, nil, err
	}
	objective := strings.TrimSpace(in.Objective)
	sess := &chat_entity.Session{
		AgentID:                in.AgentID,
		ProjectID:              projectID,
		PermissionMode:         permissionMode,
		PermissionModeAtLaunch: permissionMode,
		ProviderKey:            providerKey,
		ModelKey:               modelKey,
		ReasoningEffort:        reasoningEffort,
		Title:                  c.host.SessionTitle(objective),
		AgentStatus:            "idle",
		Status:                 consts.ACTIVE,
	}
	// 会话行与第一轮派发出来的设备、引擎配置（spec 2026-11-25 决策 10）一次写入。
	if err := create(ctx, sess); err != nil {
		return 0, nil, err
	}
	patch := in.Patch
	patch.Objective = &objective
	goal, release, err := c.setOnSession(ctx, sess, a, be, prov, patch)
	defer release()
	if err != nil {
		return 0, nil, err
	}
	if goal != nil {
		providerSessionID := strings.TrimSpace(goal.ThreadID)
		if providerSessionID == "" {
			return 0, nil, i18n.NewError(ctx, code.ChatGoalInternal)
		}
		sess.SetProviderSession(providerSessionID)
		if err := chat_repo.Session().Update(ctx, sess); err != nil {
			return 0, nil, c.host.Fail(ctx, err)
		}
	}
	return sess.ID, goal, nil
}

// sessionContext 解析目标链路要的四样东西与写钉住的 pin(见 Host.ResolveBackend),并做
// 两道前置门禁:会话必须已有 provider session(否则没有可下发目标的 codex 线程),后端必须是
// codex。
func (c *Controller) sessionContext(ctx context.Context, sessionID int64) (
	*chat_entity.Session, *agent_entity.Agent, *engine_profile_entity.Backend, *llm_provider_entity.LLMProvider,
	func(context.Context) error, error,
) {
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, nil, nil, c.host.Fail(ctx, err)
	}
	if sess == nil {
		return nil, nil, nil, nil, nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	if strings.TrimSpace(sess.ProviderSessionID) == "" {
		return nil, nil, nil, nil, nil, i18n.NewError(ctx, code.ChatGoalNoSession)
	}
	a, be, prov, pin, err := c.host.ResolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if !be.IsCodex() {
		return nil, nil, nil, nil, nil, i18n.NewError(ctx, code.ChatGoalUnsupported)
	}
	// goal 与 turn 共用同一个 codex app-server 会话池,所以供应商必须同一口径解析
	// (会话 provider_key > agent 绑定,spec 2026-08-10)。各读各的会让 acquireSession
	// 的启动期比对键(effectiveModel + effectiveProviderKey,决策 4)在 goal 与 turn 之间
	// 反复翻转 —— 一次 /goal 就把这条会话正在用的 app-server evict 掉重 spawn,而且这次
	// goal 本身打在用户没选的那家上游。回退 notice 丢弃:goal 不写 transcript,回退提示
	// 由真正跑轮的那条路径产出。fixed-model 目标失效 → 严格阻止（决策 7）。
	prov, _, err = c.host.ResolveSessionProvider(ctx, sess, be, prov)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return sess, a, be, prov, pin, nil
}

func (c *Controller) controller(ctx context.Context, sessionID int64) (
	agentruntime.GoalController, agentruntime.GoalRequest, func(), error,
) {
	sess, a, be, prov, _, err := c.sessionContext(ctx, sessionID)
	if err != nil {
		return nil, agentruntime.GoalRequest{}, func() {}, err
	}
	return c.controllerForSession(ctx, sess, a, be, prov)
}

func (c *Controller) controllerForSession(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
) (agentruntime.GoalController, agentruntime.GoalRequest, func(), error) {
	release := func() {}
	runner, err := c.host.SelectRunner(ctx, be, sess.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("goal.controllerForSession: selectRunner failed",
			zap.Int64("sessionId", sess.ID),
			zap.String("backendType", be.Type),
			zap.Error(err))
		return nil, agentruntime.GoalRequest{}, release, i18n.NewError(ctx, code.ChatGoalUnsupported)
	}
	if deviceID, ok := c.host.RemoteLeaseFor(ctx, be); ok {
		released := false
		release = func() {
			if released {
				return
			}
			released = true
			c.host.ReleaseRemoteRuntime(deviceID, sess.ID)
		}
	}
	if !runner.Capabilities().Has(capability.CapGoal) {
		release()
		return nil, agentruntime.GoalRequest{}, func() {}, i18n.NewError(ctx, code.ChatGoalUnsupported)
	}
	controller, ok := runner.(agentruntime.GoalController)
	if !ok {
		release()
		return nil, agentruntime.GoalRequest{}, func() {}, i18n.NewError(ctx, code.ChatGoalUnsupported)
	}
	cwd, err := c.host.ResolveSessionCwd(ctx, sess, be)
	if err != nil {
		return nil, agentruntime.GoalRequest{}, release, err
	}
	// goal 与 turn 共用同一执行侧配置（EffectiveLLMConfig v1 seam）：codex goal 会话池
	// 与 turn 同源解析，避免启动期比对键在 goal 与 turn 之间反复翻转。远端由 daemon
	// 自家解析，desktop 不解析、不发本地结果。
	cfg, err := c.host.EffectiveLLM(ctx, sess, be, prov)
	if err != nil {
		return nil, agentruntime.GoalRequest{}, release, err
	}
	req := agentruntime.GoalRequest{
		SessionID:         sess.ID,
		ConversationID:    sess.ConversationID,
		ProviderSessionID: sess.ProviderSessionID,
		Backend:           be,
		Provider:          prov,
		Effective:         cfg,
		Cwd:               cwd,
		AgentID:           a.ID,
		// 跨机执行只认账号级同步标识：AgentID 是本机自增主键，两台桌面端同号会在
		// 同一个 agentred 上共用 Agent 工作目录（remote.crossHostAgentID 据此压号）。
		AgentSyncID: a.SyncID,
		UIEnabled:   a.UIEnabled,
	}
	if err := c.host.AttachGateway(ctx, sess, &req); err != nil {
		return nil, agentruntime.GoalRequest{}, release, err
	}
	return controller, req, release, nil
}

func (c *Controller) setOnSession(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	be *engine_profile_entity.Backend,
	prov *llm_provider_entity.LLMProvider,
	patch Patch,
) (*agentruntime.Goal, func(), error) {
	controller, goalReq, release, err := c.controllerForSession(ctx, sess, a, be, prov)
	if err != nil {
		return nil, release, err
	}
	goalReq.Objective = patch.Objective
	goalReq.Status = patch.Status
	goalReq.TokenBudget = patch.TokenBudget
	goal, err := controller.SetGoal(ctx, goalReq)
	if err != nil {
		release()
		logger.Ctx(ctx).Warn("goal.setOnSession: runner.SetGoal failed",
			zap.Int64("sessionId", sess.ID),
			zap.Error(err))
		return nil, func() {}, i18n.NewError(ctx, code.ChatGoalInternal)
	}
	c.host.FollowGoal(ctx, sess, controller, goalReq, goal)
	return goal, release, nil
}
