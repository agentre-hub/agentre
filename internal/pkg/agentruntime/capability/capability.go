// Package capability 描述 runtime 支持哪些可选能力,前后端用 bool 集合做 UI gating,
// PermissionModeMeta 用结构化字段消除"每个 backend 各自维护 mode 白名单"的硬编码。
package capability

import "slices"

type Capability string

const (
	CapSteer               Capability = "steer"
	CapCancelSteer         Capability = "cancel_steer"
	CapDrainSteer          Capability = "drain_steer"
	CapAbort               Capability = "abort"
	CapStopBackgroundTask  Capability = "stop_background_task"
	CapImageInput          Capability = "image_input"
	CapSetPermission       Capability = "set_permission_mode"
	CapAnswerUserAsk       Capability = "answer_user_ask"
	CapToolPermission      Capability = "tool_permission_gate"
	CapExecApproval        Capability = "exec_approval"
	CapForkSession         Capability = "fork_session"
	CapReportContextWindow Capability = "report_context_window"
	CapCompact             Capability = "compact"
	CapGoal                Capability = "goal"
	CapMCPTools            Capability = "mcp_tools" // 该 runtime 接受 RunRequest.MCPServers, 可带注入的 MCP tool 启动(org/subagent/hook 工具注入的消费者)
	// CapAutonomousTurn 标记 backend 会「自发产生 turn」—— 当前仅 claudecode:CLI 在
	// run_in_background Bash 任务完成后自主注入 <task-notification> 并跑完整一轮。
	// 实现 AutonomousTurnSource 接口;chat_svc 据此每会话起 watcher 落纯 assistant 轮。
	CapAutonomousTurn Capability = "autonomous_turn"
	// CapSkills 标记 runtime 接受 RunRequest.EnabledPlugins,可按 agent 注入技能包
	// 开关(claudecode 经 --settings,codex 经 --config plugins.*.enabled)。
	CapSkills Capability = "skills"
	// CapReasoningEffort 标记 runtime 会把 Backend.ReasoningEffort 真的下发给它的
	// 引擎(claude 的 --effort / codex 的 model_reasoning_effort / pi 的 --thinking /
	// builtin 的模型参数)。composer 的会话级思考力度选择器据此渲染;为假的后端
	// (openclaw)整颗控件不渲染,而不是置灰(spec 2026-09-01 决策 6)。
	CapReasoningEffort Capability = "reasoning_effort"
	// CapMemory 标记该 runtime 的 CLI 能在会话里跑 agrctl 的记忆命令(读详情、检索、
	// 写入),会话因此带上完整的记忆段落(spec 2026-11-11 决策 12)。远程设备按自身
	// 构建上报:随它发布的 agrctl 认识记忆命令时才有这一项,旧设备不报即不带。
	CapMemory Capability = "memory"
	// CapPromptSuggestion 标记 runtime 会通过原生协议在轮末异步推送下一轮输入预测
	// （claudecode: prompt_suggestion；codex: thread/prediction/updated）。
	CapPromptSuggestion Capability = "prompt_suggestion"
	// CapGenerateTitle 标记 runtime 实现 SessionTitleGenerator，支持原生 AI 起标题
	// （当前为 claudecode 的 generate_session_title 控制请求）。
	CapGenerateTitle Capability = "generate_title"
	// CapRenameSession 标记 runtime 实现 SessionTitleSyncer，支持把改名同步写回底层 CLI
	// （claudecode: rename_session；codex: thread/name/set）。
	CapRenameSession Capability = "rename_session"
	// CapPluginSkillsSystemPrompt 标记 runtime 经 RunRequest.SystemPrompt 接收插件技能清单
	// （配合 CapMCPTools 按需调用 read_plugin_skill 取全文；claudecode / codex / pi）。
	CapPluginSkillsSystemPrompt Capability = "plugin_skills_system_prompt"
	// CapPluginSkillsMCP 标记 runtime 经插件技能 MCP 服务的 initialize.instructions 与
	// read_plugin_skill 工具描述接收技能清单（接受 HTTP MCP 的 ACP 类引擎）。
	CapPluginSkillsMCP Capability = "plugin_skills_mcp"
)

// PluginSkillsRoute 描述一个引擎接收插件技能清单的唯一通道。
type PluginSkillsRoute string

const (
	PluginSkillsRouteNone         PluginSkillsRoute = ""
	PluginSkillsRouteSystemPrompt PluginSkillsRoute = "system_prompt"
	PluginSkillsRouteMCP          PluginSkillsRoute = "mcp"
)

// Capabilities 一个 runtime 的能力矩阵 + permission mode 元数据。
//
// Set bool 与"该 runtime 是否实现对应控制接口"必须一致(capability matrix 测试强制)。
type Capabilities struct {
	Set                map[Capability]bool
	PermissionModeMeta PermissionModeMeta
}

func (c Capabilities) Has(key Capability) bool {
	if c.Set == nil {
		return false
	}
	return c.Set[key]
}

// PluginSkillsRoute 返回该引擎接收插件技能清单的唯一通道。
// 必须同时支持 CapMCPTools 才能调用 read_plugin_skill 读取全文；否则不提供。
func (c Capabilities) PluginSkillsRoute() PluginSkillsRoute {
	if !c.Has(CapMCPTools) {
		return PluginSkillsRouteNone
	}
	if c.Has(CapPluginSkillsSystemPrompt) {
		return PluginSkillsRouteSystemPrompt
	}
	if c.Has(CapPluginSkillsMCP) {
		return PluginSkillsRouteMCP
	}
	return PluginSkillsRouteNone
}

// PermissionModeMeta 把"哪些 mode 合法 / 默认是哪个 / 能否运行时切换"结构化。
type PermissionModeMeta struct {
	AllowedModes         []string // 例 claudecode {default,acceptEdits,plan,bypassPermissions}
	DefaultMode          string   // 例 claudecode "acceptEdits"
	SwitchableDuringTurn bool     // codex=false; claudecode=true
	Order                []string // UI pill 循环顺序(空 = 同 AllowedModes 顺序)
	// LaunchDefaultMode 是 spawn runtime 时 chat_svc 在用户/backend 都没显式选 mode
	// 的兜底落库值。与 DefaultMode 的差异:DefaultMode 是 UI 展示/计算用的"该 runtime
	// 默认 mode 名";LaunchDefaultMode 是 wire 层语义:
	//   - claudecode "" — 不附 --permission-mode flag,让 pkg/claudecode args.go 兜底
	//   - codex "default" — 协议要求每次 launch 显式 collaboration mode
	// 历史 chat_svc.createPermissionMode 用 backendType switch 实现这一差异,挪到 meta
	// 之后 chat_svc 不再需要按 type 分支。
	LaunchDefaultMode string
}

// TravelsWithTurn 报 mode 是不是一个「随每一轮带过去」的合法档位(codex 的 collaboration
// mode):换档没有当场要下发的东西,下一轮带上就生效。
func (m PermissionModeMeta) TravelsWithTurn(mode string) bool {
	return !m.SwitchableDuringTurn && slices.Contains(m.AllowedModes, mode)
}
