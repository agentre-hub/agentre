package agentruntime

// 控制平面小接口:Runtime 按需实现;chat_svc 通过 type assertion 取得。
// Capabilities() 中的 bool 与"该 runtime 是否实现对应接口"必须一致(capability
// matrix 测试强制)。
//
// Steerer / Aborter / SteerCanceler / SteerDrainer / PermissionModeSetter /
// AskAnswerSink / ToolPermissionSink 仍住 runner.go。

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
)

type Goal struct {
	ThreadID        string `json:"threadId"`
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	TokenBudget     *int   `json:"tokenBudget,omitempty"`
	TokensUsed      int    `json:"tokensUsed"`
	TimeUsedSeconds int    `json:"timeUsedSeconds"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	// ProcessID 是跑这个目标的本机进程,Exited 在它退出时关闭;SetGoal 填好,供宿主接住它自己
	// 开的轮次花掉的用量。0 / nil = 不在本机跑,或 runtime 不报。
	ProcessID ProcessID       `json:"-"`
	Exited    <-chan struct{} `json:"-"`
}

type GoalRequest struct {
	SessionID int64
	// ConversationID 是这条对话的全局身份，与 RunRequest.ConversationID 同源同义：
	// goal 路径也可能新起 CLI，要靠它注入 AGENTRE_SESSION 会话标记。
	ConversationID string
	AgentID        int64
	// AgentSyncID 是 Agent 的账号级同步标识，与 RunRequest.AgentSyncID 同源同义：
	// Cwd 为空时的兜底目录由它定（AgentID=0 的 web 发起会话没有本地主键可用），
	// 跨机执行也只发它——agent_id 是发起端库里的自增主键，两台桌面端同号会在同一个
	// agentred 上共用目录。
	AgentSyncID       string
	ProviderSessionID string
	Backend           *engine_profile_entity.Backend
	Provider          *llm_provider_entity.LLMProvider
	// Effective 是本轮执行侧唯一解析结果（EffectiveLLMConfig v1 seam），
	// 与 RunRequest.Effective 同源；goal 与 turn 共用同一个 CLI 会话池，
	// 两边解析不一致会让启动期比对键反复翻转、把在用的子进程 evict 掉。
	Effective    *EffectiveLLMConfig
	Cwd          string
	GatewayURL   string
	GatewayToken string
	// UIEnabled 与 RunRequest.UIEnabled 同源:它决定进程怎么启动,两边不一致时一次目标操作就会
	// 把这条会话的进程换掉,连同跑到一半的目标。
	UIEnabled   bool
	Objective   *string
	Status      *string
	TokenBudget *int
}

type GoalController interface {
	GetGoal(ctx context.Context, req GoalRequest) (*Goal, error)
	SetGoal(ctx context.Context, req GoalRequest) (*Goal, error)
	ClearGoal(ctx context.Context, req GoalRequest) (bool, error)
}

// SessionHintKind 是底层 CLI 在会话级异步发出的非对话流提示事件类型。
type SessionHintKind string

const (
	SessionHintPromptSuggestion SessionHintKind = "prompt_suggestion"
	SessionHintTitleChanged     SessionHintKind = "session_title_changed"
)

// SessionHint 承载一条会话级异步提示（下一轮输入预测或 CLI 侧标题变更）。
type SessionHint struct {
	Kind SessionHintKind
	Text string
}

// SessionHintsSource 由支持会话级异步提示的 runtime 实现（claudecode / codex）。
// 返回的 channel 在该会话当前底层进程退出或被驱逐后关闭。
type SessionHintsSource interface {
	SessionHints(sessionID int64) <-chan SessionHint
}

type RenameSessionRequest struct {
	SessionID int64
	Title     string
}

// SessionTitleSyncer 把宿主改名同步写回底层活跃 CLI 会话。
type SessionTitleSyncer interface {
	RenameSession(ctx context.Context, req RenameSessionRequest) error
}

type GenerateTitleRequest struct {
	SessionID   int64
	Description string
	Persist     bool
}

// SessionTitleGenerator 调用底层 CLI 原生能力为会话生成短标题。
type SessionTitleGenerator interface {
	GenerateSessionTitle(ctx context.Context, req GenerateTitleRequest) (string, error)
}
