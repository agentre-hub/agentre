package blocks

import cagoblocks "github.com/cago-frame/agents/agent/blocks"

// ToolPermissionBlock 持久化 can_use_tool 审批全态:工具名 + input + 决策 + 拒绝原因。
//
// ToolCallID 关联到同 turn 内 raw ToolUseBlock.ID;DenyReason 仅 Resolved=true && !Allowed 时有效。
// Expired=true 表示没人决定它就作废了(引擎撤回,或这一轮已经结束):此时 Resolved=true、Allowed=false,
// 只看 Resolved 的读者不会再把它当成待审批。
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
	Expired     bool           `json:"expired,omitempty"`

	LaunchPermissionMode string `json:"launch_permission_mode,omitempty"`
}

func (ToolPermissionBlock) Type() string                      { return "tool_permission" }
func (ToolPermissionBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[ToolPermissionBlock]() }
