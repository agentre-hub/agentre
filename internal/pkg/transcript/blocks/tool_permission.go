package blocks

import cagoblocks "github.com/cago-frame/agents/agent/blocks"

// ToolPermissionBlock 持久化 can_use_tool 审批全态:工具名 + input + 决策 + 拒绝原因。
//
// ToolCallID 关联到同 turn 内 raw ToolUseBlock.ID;DenyReason 仅 Resolved=true && !Allowed 时有效。
// LaunchPermissionMode 是发起审批那一轮的启动权限模式:ExitPlanMode 计划卡的按钮组由它决定,
// 回放只看得到块,所以随块落库(旧块缺省为空,按非 bypass 处理)。
type ToolPermissionBlock struct {
	RequestID   string         `json:"request_id"`
	ToolCallID  string         `json:"tool_call_id,omitempty"`
	ToolName    string         `json:"tool_name"`
	ToolInput   map[string]any `json:"tool_input,omitempty"`
	Resolved    bool           `json:"resolved,omitempty"`
	Allowed     bool           `json:"allowed,omitempty"`
	AlwaysAllow bool           `json:"always_allow,omitempty"`
	DenyReason  string         `json:"deny_reason,omitempty"`

	LaunchPermissionMode string `json:"launch_permission_mode,omitempty"`
}

func (ToolPermissionBlock) Type() string                      { return "tool_permission" }
func (ToolPermissionBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[ToolPermissionBlock]() }
