package ctl_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
)

//go:generate mockgen -source ports.go -destination mock_ctl_svc/mock_ports.go

// 生产写网关依赖的服务层窄投影（ISP）：每个方法都是现有服务的公开方法，写网关只做
// 「ctl 文档 → 服务请求」的翻译，校验、同步通知与 config:changed 都留在服务层。

// DepartmentService 部门读写（department_svc）。
type DepartmentService interface {
	Load(ctx context.Context, req *department_svc.LoadOrgRequest) (*department_svc.LoadOrgResponse, error)
	Create(ctx context.Context, req *department_svc.CreateDepartmentRequest) (*department_svc.CreateDepartmentResponse, error)
	Update(ctx context.Context, req *department_svc.UpdateDepartmentRequest) (*department_svc.UpdateDepartmentResponse, error)
	Move(ctx context.Context, req *department_svc.MoveDepartmentRequest) (*department_svc.MoveDepartmentResponse, error)
	Delete(ctx context.Context, req *department_svc.DeleteDepartmentRequest) (*department_svc.DeleteDepartmentResponse, error)
	CascadeImpact(ctx context.Context, departmentID int64) (departments, agents int, err error)
}

// AgentService Agent 写入（agent_svc）。
type AgentService interface {
	Create(ctx context.Context, req *agent_svc.CreateAgentRequest) (*agent_svc.CreateAgentResponse, error)
	Update(ctx context.Context, req *agent_svc.UpdateAgentRequest) (*agent_svc.UpdateAgentResponse, error)
	Move(ctx context.Context, req *agent_svc.MoveAgentRequest) (*agent_svc.MoveAgentResponse, error)
	Delete(ctx context.Context, req *agent_svc.DeleteAgentRequest) (*agent_svc.DeleteAgentResponse, error)
	SetPinned(ctx context.Context, req *agent_svc.SetPinnedRequest) (*agent_svc.SetPinnedResponse, error)
	// 成员在引擎配置之上的模型 / 力度覆盖：来源与运行时的规则都在成员服务里判。
	SetMemberModelOverride(ctx context.Context, req *agent_svc.SetMemberModelOverrideRequest) (*agent_svc.MemberEngineView, error)
	SetMemberReasoningEffortOverride(ctx context.Context, req *agent_svc.SetMemberReasoningEffortOverrideRequest) (*agent_svc.MemberEngineView, error)
}

// ProjectService 项目写入（project_svc）。
type ProjectService interface {
	Create(ctx context.Context, req *project_svc.CreateProjectRequest) (*project_entity.Project, error)
	Update(ctx context.Context, req *project_svc.UpdateProjectRequest) (*project_entity.Project, error)
	Move(ctx context.Context, req *project_svc.MoveProjectRequest) (*project_entity.Project, error)
	// DeleteLeaf 而不是 Delete：命令面的删除不级联，带子项目的项目由服务层拒绝。
	DeleteLeaf(ctx context.Context, id int64) error
	SetLocalPath(ctx context.Context, id int64, path string) (*project_entity.Project, error)
	ClearLocalPath(ctx context.Context, id int64) (*project_entity.Project, error)
	AddMember(ctx context.Context, projectID, agentID int64) error
	RemoveMember(ctx context.Context, projectID, agentID int64) error
}

// ProviderService 提供方与模型读写（llm_provider_svc）。
type ProviderService interface {
	List(ctx context.Context, req *llm_provider_svc.ListProvidersRequest) (*llm_provider_svc.ListProvidersResponse, error)
	Create(ctx context.Context, req *llm_provider_svc.CreateProviderRequest) (*llm_provider_svc.CreateProviderResponse, error)
	Update(ctx context.Context, req *llm_provider_svc.UpdateProviderRequest) (*llm_provider_svc.UpdateProviderResponse, error)
	Delete(ctx context.Context, req *llm_provider_svc.DeleteProviderRequest) (*llm_provider_svc.DeleteProviderResponse, error)
	SetProviderEnabled(ctx context.Context, req *llm_provider_svc.SetProviderEnabledRequest) (*llm_provider_svc.SetProviderEnabledResponse, error)
	ListModels(ctx context.Context, req *llm_provider_svc.ListModelsRequest) (*llm_provider_svc.ListModelsResponse, error)
	ImportModels(ctx context.Context, req *llm_provider_svc.ImportModelsRequest) (*llm_provider_svc.ImportModelsResponse, error)
	UpdateModel(ctx context.Context, req *llm_provider_svc.UpdateModelRequest) (*llm_provider_svc.UpdateModelResponse, error)
	SetModelDefault(ctx context.Context, req *llm_provider_svc.SetModelDefaultRequest) (*llm_provider_svc.SetModelDefaultResponse, error)
	SetModelEnabled(ctx context.Context, req *llm_provider_svc.SetModelEnabledRequest) (*llm_provider_svc.SetModelEnabledResponse, error)
	DeleteModel(ctx context.Context, req *llm_provider_svc.DeleteModelRequest) (*llm_provider_svc.DeleteModelResponse, error)
	TestConnection(ctx context.Context, req *llm_provider_svc.TestConnectionRequest) (*llm_provider_svc.TestConnectionResponse, error)
	PreviewModels(ctx context.Context, req *llm_provider_svc.PreviewModelsRequest) (*llm_provider_svc.PreviewModelsResponse, error)
}

// EngineProfileService 引擎配置读写（engine_profile_svc.EngineProfile）：配置不带设备与凭据。
type EngineProfileService interface {
	Get(ctx context.Context, req *engine_profile_svc.GetEngineProfileRequest) (*engine_profile_svc.GetEngineProfileResponse, error)
	Create(ctx context.Context, req *engine_profile_svc.CreateEngineProfileRequest) (*engine_profile_svc.CreateEngineProfileResponse, error)
	Update(ctx context.Context, req *engine_profile_svc.UpdateEngineProfileRequest) (*engine_profile_svc.UpdateEngineProfileResponse, error)
	Delete(ctx context.Context, req *engine_profile_svc.DeleteEngineProfileRequest) (*engine_profile_svc.DeleteEngineProfileResponse, error)
}

// AutomationService 自动化定义的读写与两个只读投影（automation_svc）。触发、运行记录上报与
// Webhook 管理都不经过 ctl 资源接口：agrctl 只改定义。
type AutomationService interface {
	List(ctx context.Context) ([]*automation_svc.AutomationItem, error)
	Get(ctx context.Context, id int64) (*automation_svc.AutomationItem, error)
	Create(ctx context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error)
	Update(ctx context.Context, req *automation_svc.SaveAutomationRequest) (*automation_svc.AutomationItem, error)
	Delete(ctx context.Context, id int64) error
	// ListRuns 读运行记录（新的在前）：本机执行的读本地，别的设备执行的从 server 读。
	ListRuns(ctx context.Context, automationID int64, limit int) ([]*automation_svc.AutomationRunItem, error)
	// ListExecDevices 是账号里可做执行设备的桌面端；未登录时为 null，读不到时交回错误
	// （调用方按「清单未知」处理：不能当成「账号里没有桌面端」）。
	ListExecDevices(ctx context.Context) ([]*automation_svc.AutomationExecutionDevice, error)
}

// CLIModelCatalog 引擎配置在某台设备上的 CLI 模型目录（engine_profile_svc 的设备服务）：get agent
// 据它写出「跟随 CLI 默认」实际是哪个型号，按本机查——与成员详情同一条。
type CLIModelCatalog interface {
	ListEngineProfileCLIModels(ctx context.Context, req *engine_profile_svc.ListEngineProfileCLIModelsRequest) (*engine_profile_svc.ListCLIModelsResponse, error)
}

// MemoryService 记忆读写（memory_svc）。会话里的写入一律以 AI 写入者进行：只写它所属的
// 层由 memory_svc 把关；会话以外（握手 token）以用户身份写、看得到所有层。删除即归档——
// 这里根本没有彻底删除的方法。
type MemoryService interface {
	SessionOwners(ctx context.Context, actor memory_entity.Actor) ([]memory_entity.Owner, error)
	SessionVisible(ctx context.Context, actor memory_entity.Actor) (*memory_svc.VisibleMemory, error)
	// AllLayers 所有层的正常条目，逐层按预算分好（会话以外的读）。
	AllLayers(ctx context.Context) (*memory_svc.VisibleMemory, error)
	Create(ctx context.Context, req *memory_svc.CreateRequest) (*memory_svc.CreateResult, error)
	Update(ctx context.Context, req *memory_svc.UpdateRequest) (*memory_svc.MemoryItem, error)
	Archive(ctx context.Context, id int64, actor memory_entity.Actor) (*memory_svc.MemoryItem, error)
	ListByOwner(ctx context.Context, owner memory_entity.Owner) (*memory_svc.OwnerList, error)
}

// servicePorts 按调用现取服务单例（bootstrap 之后才注册），测试注入 mock。
type servicePorts struct {
	departments func() DepartmentService
	agents      func() AgentService
	projects    func() ProjectService
	providers   func() ProviderService
	engines     func() EngineProfileService
	automations func() AutomationService
}

func productionPorts() servicePorts {
	return servicePorts{
		departments: func() DepartmentService { return department_svc.Department() },
		agents:      func() AgentService { return agent_svc.Agent() },
		projects:    func() ProjectService { return project_svc.Default() },
		providers:   func() ProviderService { return llm_provider_svc.LLMProvider() },
		engines:     func() EngineProfileService { return engine_profile_svc.EngineProfile() },
		automations: func() AutomationService { return automation_svc.Automation() },
	}
}
