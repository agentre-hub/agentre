package ipc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
)

// deps.go 声明 ipc 对仓储的**窄端口**(ISP,与 project_svc/deps.go 同形):这个包不是
// chat_repo / agent_repo 的属主,只用得上下面这几个方法,不该
// 整体依赖它们各自四十来个方法的胖接口。既有仓储单例结构化满足这些端口,仓储实现与
// 包级访问器都不变,运行期行为不改。

// SessionPort is ipc's narrow view of chat_repo.SessionRepo: capability 查询要按
// sessionID 找会话,权限模式状态机要读回最新值并写 permission_mode 一列。
type SessionPort interface {
	Find(ctx context.Context, id int64) (*chat_entity.Session, error)
	UpdatePermissionMode(ctx context.Context, id int64, mode string) error
}

// MessagePort is ipc's narrow view of transcript_repo.MessageRepo:只用来回看末条 assistant
// 有没有可操作的 plan 块 —— 点查那一条,不读回整条转录。
type MessagePort interface {
	LatestAssistant(ctx context.Context, sessionID int64) (*chat_entity.Message, error)
}

// AgentPort is ipc's narrow view of agent_repo.AgentRepo。
type AgentPort interface {
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
}

// SessionEnginePort 会话此刻用的引擎配置（钉住的那份；还没钉时是成员生效的那份），
// 与 sessionengine.ForSession 同一口径；都没有时为 nil。
type SessionEnginePort interface {
	ForSession(ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error)
}

// SessionDeliveryPort 问跑这条会话的那个 runtime 能用哪些送达方式:会话可能在另一台设备上跑,
// 只有 chat_svc 手里有通往那台设备的连接。
type SessionDeliveryPort interface {
	SessionDelivery(ctx context.Context, sess *chat_entity.Session, bt engine_profile_entity.BackendType) agentruntime.DeliveryProfile
}

// RegisterSessionDelivery 由 chat_svc 注册自己时调用。
func RegisterSessionDelivery(p SessionDeliveryPort) { capabilityDelivery = p }

// registryDelivery 是 chat_svc 注册之前的答法:按这个后端通常的情况。
type registryDelivery struct{}

func (registryDelivery) SessionDelivery(_ context.Context, _ *chat_entity.Session, bt engine_profile_entity.BackendType) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfileOf(agentruntime.RuntimeFor(bt), 0)
}

// 生产实现:懒解析包级仓储单例,兼容 bootstrap 接线晚于本包初始化的时序
// (同 project_svc.sessionRepoDelegate)。
type sessionRepoDelegate struct{}

func (sessionRepoDelegate) Find(ctx context.Context, id int64) (*chat_entity.Session, error) {
	return chat_repo.Session().Find(ctx, id)
}

func (sessionRepoDelegate) UpdatePermissionMode(ctx context.Context, id int64, mode string) error {
	return chat_repo.Session().UpdatePermissionMode(ctx, id, mode)
}

type messageRepoDelegate struct{}

func (messageRepoDelegate) LatestAssistant(ctx context.Context, sessionID int64) (*chat_entity.Message, error) {
	return transcript_repo.Message().LatestAssistant(ctx, sessionID)
}

type agentRepoDelegate struct{}

func (agentRepoDelegate) Find(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	return agent_repo.Agent().Find(ctx, id)
}

type sessionEngineDelegate struct{}

func (sessionEngineDelegate) ForSession(ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	return sessionengine.ForSession(ctx, sess, a)
}

// capability 查询是包级自由函数(Wails 直接绑定),端口因此以包级变量持有;
// 状态机那侧走构造函数注入,见 NewPermissionModeController。
var (
	capabilitySessions SessionPort         = sessionRepoDelegate{}
	capabilityAgents   AgentPort           = agentRepoDelegate{}
	capabilityEngines  SessionEnginePort   = sessionEngineDelegate{}
	capabilityDelivery SessionDeliveryPort = registryDelivery{}
)
