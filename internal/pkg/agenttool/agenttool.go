// Package agenttool 维护 agent 级内置工具注册表(静态元数据)。leaf 层:
// 只描述 key/挂载路径/MCP tool 名,不 import service —— handler 实现在
// internal/service/orgtool_svc,由 bootstrap 按 MCPPath 挂到 gateway。
package agenttool

// Definition 一个内置 agent 工具(以 MCP server 形态注入会话)。
type Definition struct {
	Key       string   // agents.tools_json 的 key,也是 MCPServerSpec.Name
	MCPPath   string   // gateway 挂载路径
	ToolNames []string // server 暴露的 MCP tool 名(全部进 allowedTools,审批在服务端)
}

// KeyOrg 组织架构读写工具。
const KeyOrg = "org"

// KeySubagent 调用子 agent 工具(把子任务委派给另一具名 agent,同步拿回输出)。
const KeySubagent = "subagent"

// KeyHook 自动化读写与运行工具。存储键仍叫 hook:它与 agents.tools_json 一起同步到
// server,改键需要跨仓迁移;变的只有显示名(「自动化」)与 MCP 工具名。
const KeyHook = "hook"

// KeyCtl 是 agrctl 写操作审批卡的 toolKey（ctl_svc 登记，ToolInput 形状见
// blocks.CtlApprovalInput）。它不是 MCP 工具，不进 registry。
const KeyCtl = "ctl"

// KeyPlugin 是外部插件工具审批卡的 toolKey（由插件闸门登记）。插件是动态装配的，不进静态 registry。
const KeyPlugin = "plugin"

var registry = []Definition{
	{Key: KeyOrg, MCPPath: "/mcp/org/", ToolNames: []string{
		"org_get",
		"org_create_department", "org_update_department", "org_delete_department",
		"org_create_agent", "org_update_agent", "org_delete_agent",
	}},
	{Key: KeySubagent, MCPPath: "/mcp/subagent/", ToolNames: []string{"agent_list", "agent_call"}},
	{Key: KeyHook, MCPPath: "/mcp/automation/", ToolNames: []string{
		"automation_list", "automation_get", "automation_create",
		"automation_update", "automation_delete", "automation_run",
	}},
}

// Lookup 按 key 找定义。
func Lookup(key string) (Definition, bool) {
	for _, d := range registry {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Keys 返回全部工具 key(给前端可用工具清单)。
func Keys() []string {
	out := make([]string, 0, len(registry))
	for _, d := range registry {
		out = append(out, d.Key)
	}
	return out
}
