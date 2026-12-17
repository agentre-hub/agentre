// Package automationtool_svc 自动化工具(agent 内置工具 key="hook",显示名「自动化」)的
// MCP 接入与审批编排。业务执行全部委托 automation_svc,本包只做字段裁剪、参数合并,
// 以及 token/开关校验 + 审批挂起。
//
// 工具名是 automation_*(list / get / create / update / delete / run),但存储键与
// agents.tools_json 里的 key 仍是 hook:那个 key 会同步到 server,改键要跨仓迁移。
package automationtool_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

//go:generate mockgen -source deps.go -destination mock_automationtool_svc/mock_deps.go

// AutomationService 是 automation_svc 的窄投影(读 + 写 + 运行 + 试运行)。RunNow 同时
// cover 两条路:本机是执行设备就直接触发,否则经 server 收件箱交给执行设备。
type AutomationService interface {
	List(ctx context.Context) ([]*automation_svc.AutomationItem, error)
	Get(ctx context.Context, id int64) (*automation_svc.AutomationItem, error)
	Create(ctx context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error)
	Update(ctx context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error)
	Delete(ctx context.Context, id int64) error
	ListRuns(ctx context.Context, automationID int64, limit int) ([]*automation_svc.AutomationRunItem, error)
	DryRun(ctx context.Context, req *automation_svc.DryRunRequest) (*automation_svc.DryRunResult, error)
	RunNow(ctx context.Context, automationID int64) (*automation_svc.TriggerResult, error)
}

// AgentLookup 实时校验调用者 agent 的工具开关(agent_repo 的窄投影)。
type AgentLookup interface {
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
}

// ApprovalGateway 审批卡登记/决议(chat_svc 通用工具审批网关的窄投影)。
// Begin 返回等待 channel,waiter 与前端应答路由由 chat_svc 统一持有。
type ApprovalGateway interface {
	BeginToolApproval(ctx context.Context, sessionID int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error)
	FinishToolApproval(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error
}
