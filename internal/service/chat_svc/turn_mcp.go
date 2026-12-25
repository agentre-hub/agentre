package chat_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// TurnPluginInput 描述一轮会话向插件子系统请求 MCP 服务与技能提示词时的上下文。
type TurnPluginInput struct {
	Agent            *agent_entity.Agent
	Session          *chat_entity.Session
	Capabilities     capability.Capabilities
	SuppressUISkills bool
}

// TurnPluginResult 是插件子系统为一轮会话提供的 MCP 服务与系统提示词技能清单。
type TurnPluginResult struct {
	MCPServers   []agentruntime.MCPServerSpec
	SkillsPrompt string
}

// TurnPluginProvider 按每轮引擎能力与会话来源提供插件 MCP 与系统提示词技能清单。
type TurnPluginProvider func(ctx context.Context, in TurnPluginInput) TurnPluginResult

var turnPluginProvider TurnPluginProvider

// RegisterTurnPluginProvider bootstrap 接线入口（连接 plugin_svc，保持 chat_svc 不反向依赖）。
func RegisterTurnPluginProvider(p TurnPluginProvider) { turnPluginProvider = p }

// ResetTurnPluginProvider 测试清理，防用例间串台；仅测试使用，生产代码勿调。
func ResetTurnPluginProvider() { turnPluginProvider = nil }

func buildTurnPlugins(ctx context.Context, in TurnPluginInput) TurnPluginResult {
	if turnPluginProvider == nil {
		return TurnPluginResult{}
	}
	return turnPluginProvider(ctx, in)
}

// TurnMCPProvider 按 (agent, session) 给 turn 注入额外 MCP server —— agent 级
// 内置工具体系的接缝。bootstrap 注册 orgtool_svc 的实现;空列表 = 不注入。
// 在 runTurn 单点生效,单聊/Regenerate 全覆盖。
type TurnMCPProvider func(ctx context.Context, a *agent_entity.Agent, sessionID int64) []agentruntime.MCPServerSpec

var turnMCPProviders []TurnMCPProvider

// RegisterTurnMCPProvider bootstrap 接线入口(可多次,按注册序拼接)。
func RegisterTurnMCPProvider(p TurnMCPProvider) { turnMCPProviders = append(turnMCPProviders, p) }

// ResetTurnMCPProviders 测试清理,防用例间串台;仅测试使用,生产代码勿调。
func ResetTurnMCPProviders() { turnMCPProviders = nil }

// appendTurnMCP runTurn 在组装 RunRequest 时调用;capOK = runner 声明 CapMCPTools。
func appendTurnMCP(ctx context.Context, base []agentruntime.MCPServerSpec, a *agent_entity.Agent, sessionID int64, capOK bool) []agentruntime.MCPServerSpec {
	if !capOK {
		return base
	}
	for _, p := range turnMCPProviders {
		base = append(base, p(ctx, a, sessionID)...)
	}
	return base
}
