// Package agent_svc 暴露 Agent 的应用服务接口与请求/响应类型。
package agent_svc

import "github.com/agentre-hub/agentre/internal/service/department_svc"

// 复用 department_svc 里的 AgentItem 作为 service 返回 — 避免重复定义。
type AgentItem = department_svc.AgentItem

// CreateAgentRequest 新建 Agent。SystemBadge 由 service 强制忽略（CEO 仅 seed 写入）。
type CreateAgentRequest struct {
	Name          string                        `json:"name" binding:"required"`
	Description   string                        `json:"description"`
	AvatarColor   string                        `json:"avatarColor"`
	AvatarIcon    string                        `json:"avatarIcon"`
	DepartmentID  int64                         `json:"departmentId"`
	ParentAgentID int64                         `json:"parentAgentId"`
	Prompt        []string                      `json:"prompt"`
	Tools         []department_svc.AgentToolDTO `json:"tools"`
}

type CreateAgentResponse struct {
	Item *AgentItem `json:"item"`
}

// UpdateAgentRequest 更新 Agent；禁止改 system_badge / department_id。整份快照式写入，
// 不是增量 patch。引擎配置、「在哪跑」与技能授权不在这里，由 SetMember* 窄写。
type UpdateAgentRequest struct {
	ID          int64                         `json:"id" binding:"required"`
	Name        string                        `json:"name" binding:"required"`
	Description string                        `json:"description"`
	AvatarColor string                        `json:"avatarColor"`
	AvatarIcon  string                        `json:"avatarIcon"`
	Prompt      []string                      `json:"prompt"`
	Tools       []department_svc.AgentToolDTO `json:"tools"`
	UIEnabled   *bool                         `json:"uiEnabled,omitempty"`
}

type UpdateAgentResponse struct {
	Item *AgentItem `json:"item"`
}

// MoveAgentRequest 换挂载位置 + 同级排序。CEO 拒绝。
type MoveAgentRequest struct {
	ID               int64 `json:"id" binding:"required"`
	NewDepartmentID  int64 `json:"newDepartmentId"`
	NewParentAgentID int64 `json:"newParentAgentId"`
	NewSortOrder     int   `json:"newSortOrder"`
}

type MoveAgentResponse struct {
	Item *AgentItem `json:"item"`
}

// DeleteAgentRequest 软删 Agent。CEO 拒绝。
type DeleteAgentRequest struct {
	ID int64 `json:"id" binding:"required"`
}

type DeleteAgentResponse struct{}

// UploadAvatarRequest 写入 Agent 头像（base64 data URL）。
// DataURL 形如 "data:image/png;base64,..." —— service 会校验前缀与字节数。
type UploadAvatarRequest struct {
	ID      int64  `json:"id" binding:"required"`
	DataURL string `json:"dataUrl" binding:"required"`
}

type UploadAvatarResponse struct {
	Item *AgentItem `json:"item"`
}

// ReorderAgentsRequest 同级密集重排:orderedIds 必须是该组的完整集合。
type ReorderAgentsRequest struct {
	DepartmentID  int64   `json:"departmentId"`
	ParentAgentID int64   `json:"parentAgentId"`
	OrderedIDs    []int64 `json:"orderedIds"`
}

// DeleteAvatarRequest 清空 Agent 头像，回退到首字母。
type DeleteAvatarRequest struct {
	ID int64 `json:"id" binding:"required"`
}

type DeleteAvatarResponse struct {
	Item *AgentItem `json:"item"`
}

// SetPinnedRequest 切换 Agent 用户置顶（侧栏混排列表浮顶）。
type SetPinnedRequest struct {
	ID     int64 `json:"id" binding:"required"`
	Pinned bool  `json:"pinned"`
}

type SetPinnedResponse struct {
	ID     int64 `json:"id"`
	Pinned bool  `json:"pinned"`
}

// SetMemoryEnabledRequest 切换 Agent 的记忆开关。
type SetMemoryEnabledRequest struct {
	ID      int64 `json:"id" binding:"required"`
	Enabled bool  `json:"enabled"`
}

type SetMemoryEnabledResponse struct {
	ID      int64 `json:"id"`
	Enabled bool  `json:"enabled"`
}

// SetUIEnabledRequest 切换 Agent 的画界面开关。
type SetUIEnabledRequest struct {
	ID      int64 `json:"id" binding:"required"`
	Enabled bool  `json:"enabled"`
}

type SetUIEnabledResponse struct {
	ID      int64 `json:"id"`
	Enabled bool  `json:"enabled"`
}

// ExecConstraintDTO 成员「在哪跑」约束：mode = any / labels / devices；labels 模式下设备须带
// 全部所选标签，devices 模式下只在这几台设备（规范指纹）上跑。
type ExecConstraintDTO struct {
	Mode    string   `json:"mode"`
	Labels  []string `json:"labels"`
	Devices []string `json:"devices"`
}

// GetMemberEngineRequest 读成员的执行设置。
type GetMemberEngineRequest struct {
	AgentID int64 `json:"agentId" binding:"required"`
}

// SetMemberEngineRequest 设成员引用的引擎配置；EngineProfileID 0 = 跟随部门。
type SetMemberEngineRequest struct {
	AgentID         int64 `json:"agentId" binding:"required"`
	EngineProfileID int64 `json:"engineProfileId"`
}

// SetMemberExecConstraintRequest 设成员的「在哪跑」约束。
type SetMemberExecConstraintRequest struct {
	AgentID    int64             `json:"agentId" binding:"required"`
	Constraint ExecConstraintDTO `json:"constraint"`
}

// SetMemberSkillGrantsRequest 整份替换成员的技能授权（继承 / 强制开 / 强制关：不在列表里 = 继承）。
// 传入只含有效授权的列表即「一键移除失效授权」。
type SetMemberSkillGrantsRequest struct {
	AgentID int64                          `json:"agentId" binding:"required"`
	Skills  []department_svc.AgentSkillDTO `json:"skills"`
}

// MemberModelOverrideDTO 是成员模型覆盖的线上形状，与 syncwire.ModelOverride 同形：
//
//   - source = provider：ProviderKey 是所选供应商，ModelKey 是它的固定模型；ModelKey 空 =
//     该供应商的默认模型；
//   - source = cli：Runtime 是选它时的运行时类型，CLIModel 是交给 CLI 的模型值；CLIModel
//     空 = CLI 默认。
type MemberModelOverrideDTO struct {
	Source      string `json:"source"`
	ProviderKey string `json:"providerKey"`
	ModelKey    string `json:"modelKey"`
	Runtime     string `json:"runtime"`
	CLIModel    string `json:"cliModel"`
}

// SetMemberModelOverrideRequest 设 / 清成员的模型覆盖；Model 为 nil = 跟随引擎配置。
type SetMemberModelOverrideRequest struct {
	AgentID int64                   `json:"agentId" binding:"required"`
	Model   *MemberModelOverrideDTO `json:"model"`
}

// SetMemberReasoningEffortOverrideRequest 设 / 清成员的力度覆盖；ReasoningEffort 空 =
// 跟随引擎配置。取值 low / medium / high / xhigh / max。
type SetMemberReasoningEffortOverrideRequest struct {
	AgentID         int64  `json:"agentId" binding:"required"`
	ReasoningEffort string `json:"reasoningEffort"`
}

// MemberModelView 是成员这一层之后的模型（覆盖生效时是覆盖的值，否则是引擎配置的值）。
// 供应商来源看 ProviderKey + ModelKey（ModelKey 空 = 供应商默认）；CLI 来源看 CLIModel
// （空 = CLI 默认，不下发模型参数）。
type MemberModelView struct {
	ProviderKey string `json:"providerKey"`
	ModelKey    string `json:"modelKey"`
	CLIModel    string `json:"cliModel"`
}

// MemberModelState 是成员模型 / 力度覆盖那几项（与 MemberEngineView 的同名字段同口径）：
// 存着的覆盖、对生效引擎配置适不适用、这一层之后实际跑的值。ListMemberModels 一批交出，
// 给只要这几项的读者（agrctl 的成员清单）用，不必逐成员取整份执行设置。
type MemberModelState struct {
	ModelOverride                     *MemberModelOverrideDTO
	ModelOverrideApplicable           bool
	ModelOverrideUnavailable          bool
	ReasoningEffortOverride           string
	ReasoningEffortOverrideApplicable bool
	EffectiveModel                    MemberModelView
	EffectiveReasoningEffort          string
	ModelOverrideSupported            bool
	ReasoningEffortOverrideSupported  bool
}

// MemberEngineView 成员的执行设置。EngineProfileID 是成员自己的引用（0 = 跟随）；Inherited
// 是跟随时会落到的那份（选择弹层第一项「跟随 <部门> · <配置名>」），Effective 是现在生效的
// 那份。SkillGrants 是与生效运行时对得上的授权，InvalidSkillGrants 是对不上、待移除的那些。
//
// ModelOverride / ReasoningEffortOverride 是存着的覆盖（nil / 空 = 跟随引擎配置）；
// *OverrideApplicable 报告那一项对现在的生效引擎配置适不适用（不适用的覆盖保留在成员上，
// 运行时按引擎配置跑，界面标为不适用）；EffectiveModel / EffectiveReasoningEffort 是这一层
// 之后实际跑的值——跟随时就是引擎配置的值。
//
// ModelOverrideUnavailable 报告模型覆盖来源对得上、但它指向的固定模型已停用 / 删除 / 不再属于
// 所选供应商（目标失效）：这一轮模型回落到引擎配置（ModelOverrideApplicable 为 false，
// EffectiveModel 是引擎配置的值），界面把存着的覆盖显示为失效目标。
// ModelOverrideSupported / ReasoningEffortOverrideSupported 报告生效配置的运行时支不支持这两项
// 覆盖（dispatch.MemberOverrideSupported / ReasoningEffortSupported）；没有生效配置时都为 false。
type MemberEngineView struct {
	AgentID            int64                               `json:"agentId"`
	EngineProfileID    int64                               `json:"engineProfileId"`
	Constraint         ExecConstraintDTO                   `json:"constraint"`
	SkillGrants        []department_svc.AgentSkillDTO      `json:"skillGrants"`
	InvalidSkillGrants []department_svc.AgentSkillDTO      `json:"invalidSkillGrants"`
	Inherited          *department_svc.EffectiveEngineView `json:"inherited"`
	Effective          *department_svc.EffectiveEngineView `json:"effective"`

	ModelOverride                     *MemberModelOverrideDTO `json:"modelOverride"`
	ModelOverrideApplicable           bool                    `json:"modelOverrideApplicable"`
	ReasoningEffortOverride           string                  `json:"reasoningEffortOverride"`
	ReasoningEffortOverrideApplicable bool                    `json:"reasoningEffortOverrideApplicable"`
	EffectiveModel                    MemberModelView         `json:"effectiveModel"`
	EffectiveReasoningEffort          string                  `json:"effectiveReasoningEffort"`
	ModelOverrideUnavailable          bool                    `json:"modelOverrideUnavailable"`
	ModelOverrideSupported            bool                    `json:"modelOverrideSupported"`
	ReasoningEffortOverrideSupported  bool                    `json:"reasoningEffortOverrideSupported"`
}
