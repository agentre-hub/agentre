package agentruntime

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

const (
	codexGatewayProviderID = "agentre-gateway"
	codexGatewayAPIKeyEnv  = "OPENAI_API_KEY" // #nosec G101 -- env var name, not a credential value.
	// ClaudeCodeMaxContextTokensEnv 告诉 Claude Code 它不认识的模型的真实上下文窗口;
	// 不设时 CLI 按 200k 自动压缩(2.1.270 实测)。
	ClaudeCodeMaxContextTokensEnv = "CLAUDE_CODE_MAX_CONTEXT_TOKENS"
)

// CLIDeps CLI runner 装配子进程 env 时需要的临时凭证。
// 空对象 = 不签 token，让 CLI 自身 login 状态生效。
type CLIDeps struct {
	Token      string
	GatewayURL string
	// ProviderKey 是本轮 effective provider 的 key（RunRequest.EffectiveProviderKey()
	// 的同源值：会话 provider_key 覆盖 agent 绑定、经缺失/停用回退后的那家）。空串 =
	// 调用方没有会话级覆盖信息可报（见下）。
	//
	// 只用于 claudecode 的 ANTHROPIC_BASE_URL/AUTH_TOKEN 门控（spec 2026-08-10 决策 6）：
	// Token/GatewayURL 是否非空只代表「hook 子进程能不能访问 /hook/v1/inbox」——
	// Claude Code 无论是否绑 provider 都会拿到它俩（PostToolUse hook 需要），不能拿它俩
	// 当「这一轮要不要把 LLM 流量指向网关」的信号，必须单独看 ProviderKey。
	//
	// BuildClaudeCodeEnv 在 ProviderKey 为空时回落 backend.LLMProviderKey：会话级
	// turn 路径总是显式传 ProviderKey（req.EffectiveProviderKey()，已含 backend 回落，
	// 决策 2 的唯一口径）；连通性探测类调用点（daemon cli.probe、engine_profile_svc
	// 的 Test）没有会话概念，只按 backend 自身绑定探测，继续只传 Token/GatewayURL 即可，
	// 不必每处都重复解析一遍 effective provider。
	ProviderKey string
	// ContextWindow 是本轮供应商模型的上下文窗口(tokens):用户填的,留空时取自模型资料;
	// 0 = 没绑供应商,或不知道。
	// 只用于 claudecode:CLI 不认识的模型名一律按 200k 自动压缩,
	// CLAUDE_CODE_MAX_CONTEXT_TOKENS 是告诉它真实窗口的唯一入口。
	ContextWindow int
	// Ctl 是本轮会话的 agrctl 凭证（RunRequest.CtlCredentials()）；四类 CLI 子进程都
	// 注入。零值 = 没有会话身份（探测类调用点），不注入。
	Ctl CtlCredentials
	// Session 是本轮会话的 conversation_id（RunRequest.ConversationID），四类 CLI 子进程
	// 都以 AGENTRE_SESSION 带上，宿主据此认领会话留下的进程。空 = 不写。
	Session string
	// UIEnabled 控制支持画卡片的后端（Claude Code / Codex / Pi）是否注入 AGENTRE_UI=1。
	UIEnabled bool
}

// BuildClaudeCodeEnv 装配 claudecode 子进程的环境变量：
//
//   - **AGENTRE_GATEWAY_URL / AGENTRE_GATEWAY_TOKEN**：deps 非空时一律设置。
//     PostToolUse hook 子进程（agrctl claudecode hook post-tool）用它向
//     /hook/v1/inbox 上报工具跑完之后的目录。不走 ANTHROPIC_*，避免被 claude CLI 当成「替
//     OAuth 把 LLM 路由到 gateway」的开关（CLI 登录模式下我们没 provider 转
//     发，会直接挂 LLM）。
//   - **ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN**：只在本轮有 effective provider 时设
//     ——deps.ProviderKey 非空（会话 provider_key 覆盖 agent 绑定后的那家）或
//     b.LLMProviderKey 非空（未传 ProviderKey 的探测类调用点，回落 backend 自身绑定），
//     二者皆空才是真正的 CLI 登录态。有 effective provider 时确实希望 claude CLI 把
//     LLM 请求路由到 gateway，gateway 按 model_routes 转发到对应 provider；CLI 登录
//     模式留空，让 claude 自身 OAuth 直连 anthropic.com。
//   - **CLAUDE_CODE_MAX_CONTEXT_TOKENS**：deps.ContextWindow > 0 时设置，让 CLI 按这个
//     窗口而不是默认 200k 自动压缩；排在 env_json 之前，用户显式写的值优先；
//   - 用户自定义 env_json 追加（保留键已被 entity.Check 拒入）；
//   - 如果 backend.model_routes 含 OPUS/SONNET/HAIKU，注入 ANTHROPIC_DEFAULT_*_MODEL = alias 字符串
//     （上游识别 alias，gateway 按 alias 路由到对应 provider 后再改写成真实 model id）；
//   - 会话级 agrctl 凭证（deps.Ctl → AGENTRE_CTL_*）最后写入，env_json 盖不掉。
//
// 只写 AUTH_TOKEN 不写 API_KEY：
//   - ANTHROPIC_API_KEY 走 x-api-key 头，定位是「直连官方 API」；CLI 检测到 `claude login`
//     订阅 session 时仍会优先 OAuth 直连 anthropic.com，绕过本地 gateway。
//   - ANTHROPIC_AUTH_TOKEN 走 `Authorization: Bearer <token>`，是 anthropic 官方文档里
//     压住 OAuth、把请求转到自定义代理的标准开关，用户参考脚本里也是只设 AUTH_TOKEN。
//   - 两个都写会让上游同时收到 Bearer + x-api-key，部分代理对冲突 auth header 会直接 400。
func BuildClaudeCodeEnv(b *engine_profile_entity.Backend, deps CLIDeps) (map[string]string, error) {
	env := map[string]string{}
	if deps.GatewayURL != "" && deps.Token != "" {
		// hook 子进程总能拿到这两个，无论是否 CLI 登录模式。
		env["AGENTRE_GATEWAY_URL"] = deps.GatewayURL
		env["AGENTRE_GATEWAY_TOKEN"] = deps.Token
		// 只有当本轮有 effective provider 时才让 claude CLI 走 gateway 做 LLM 转发
		// （决策 6）：deps.ProviderKey 优先（backend 未绑定但会话选了 agentre 供应商时
		// 也要生效），未传时回落 b.LLMProviderKey，保持无会话概念的探测类调用点行为不变。
		if strings.TrimSpace(deps.ProviderKey) != "" || (b != nil && strings.TrimSpace(b.LLMProviderKey) != "") {
			env["ANTHROPIC_BASE_URL"] = deps.GatewayURL
			env["ANTHROPIC_AUTH_TOKEN"] = deps.Token
		}
	}
	routes, err := engine_profile_entity.ParseModelRoutes(b.ModelRoutes)
	if err != nil {
		return nil, fmt.Errorf("parse model_routes: %w", err)
	}
	for alias := range routes {
		switch strings.ToUpper(alias) {
		case "OPUS":
			env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = "opus"
		case "SONNET":
			env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = "sonnet"
		case "HAIKU":
			env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = "haiku"
		}
	}
	if deps.ContextWindow > 0 {
		env[ClaudeCodeMaxContextTokensEnv] = strconv.Itoa(deps.ContextWindow)
	}
	user, err := engine_profile_entity.ParseEnvJSON(b.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("parse env_json: %w", err)
	}
	maps.Copy(env, user)
	applyCtlEnv(env, deps.Ctl)
	applySessionEnv(env, deps.Session)
	applyUIEnv(env, deps.UIEnabled)
	return env, nil
}

// BuildCodexEnv 装配 codex 子进程的环境变量：
//   - 关联 provider 时（deps 非空）：只写 OPENAI_API_KEY=<一次性 token>；
//     base_url / model_provider 由 BuildCodexConfig 写入 Codex CLI config override；
//   - 未关联 provider 时（deps 空）：不写 API_KEY，让 codex CLI 自身的 login 状态生效；
//   - 用户自定义 env_json 追加；
//   - 会话级 agrctl 凭证（deps.Ctl → AGENTRE_CTL_*）最后写入，与是否关联 provider 无关。
func BuildCodexEnv(b *engine_profile_entity.Backend, deps CLIDeps) (map[string]string, error) {
	env := map[string]string{}
	if deps.GatewayURL != "" && deps.Token != "" {
		env[codexGatewayAPIKeyEnv] = deps.Token
	}
	user, err := engine_profile_entity.ParseEnvJSON(b.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("parse env_json: %w", err)
	}
	maps.Copy(env, user)
	applyCtlEnv(env, deps.Ctl)
	applySessionEnv(env, deps.Session)
	applyUIEnv(env, deps.UIEnabled)
	return env, nil
}

// BuildPiAgentEnv 装配 pi-agent 子进程环境变量：
//   - 默认 PI_OFFLINE=1，避免桌面启动路径触发 update/network startup；
//   - Pi 自行读取 ~/.pi/agent/models.json / settings.json / auth.json，不走 Agentre gateway；
//   - 用户自定义 env_json 追加（保留键已被 entity.Check 拒入）；
//   - 会话级 agrctl 凭证（deps.Ctl）最后写入。deps 只用这一项。
func BuildPiAgentEnv(b *engine_profile_entity.Backend, deps CLIDeps) (map[string]string, error) {
	env := map[string]string{"PI_OFFLINE": "1"}
	user, err := engine_profile_entity.ParseEnvJSON(b.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("parse env_json: %w", err)
	}
	maps.Copy(env, user)
	applyCtlEnv(env, deps.Ctl)
	applySessionEnv(env, deps.Session)
	applyUIEnv(env, deps.UIEnabled)
	return env, nil
}

// BuildACPEnv 装配 ACP agent 子进程的环境变量：
//   - ACP Agent 自带 provider/model/凭证，不经 Agentre 网关转发，因此不注入
//     AGENTRE_GATEWAY_* / ANTHROPIC_* / OPENAI_* 任何变量；
//   - 用户自定义 env_json 追加（保留键已被 entity.Check 拒入）；
//   - 会话级 agrctl 凭证（deps.Ctl）最后写入。deps 只用这一项。
func BuildACPEnv(b *engine_profile_entity.Backend, deps CLIDeps) (map[string]string, error) {
	env := map[string]string{}
	user, err := engine_profile_entity.ParseEnvJSON(b.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("parse env_json: %w", err)
	}
	for k, v := range user {
		env[k] = v
	}
	applyCtlEnv(env, deps.Ctl)
	applySessionEnv(env, deps.Session)
	applyUIEnv(env, false)
	return env, nil
}

// antigravityClearedEnv 是 agy 子进程启动前从**继承环境**里删掉的 Google 凭证类变量：
// 任何一个留在父进程环境里都可能盖过网关 token（另一把 key / ADC / Vertex 模式）。
var antigravityClearedEnv = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_CLOUD_PROJECT",
	"GOOGLE_CLOUD_LOCATION",
	"GOOGLE_CLOUD_QUOTA_PROJECT",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"AGY_ADC_AUTH",
}

// AntigravityClearedEnv 交回 antigravityClearedEnv 的副本（cliprocess.Options.UnsetEnv 用）。
func AntigravityClearedEnv() []string { return slices.Clone(antigravityClearedEnv) }

// BuildAntigravityEnv 装配 agy（`agy acp`）子进程的环境变量：
//   - GEMINI_API_KEY = 会话网关 token（agy 经 X-Goog-Api-Key 头带给网关，网关按 token
//     的目标改写路径里的模型）；
//   - GOOGLE_GEMINI_BASE_URL = 网关根地址，不带 /v1（agy 自己拼 /v1beta/models/...）；
//   - AGY_CLI_DISABLE_AUTO_UPDATE=1；
//   - 用户自定义 env_json 追加（两个网关键已被 entity.Check 拒入）；
//   - 会话级 agrctl 凭证（deps.Ctl）与会话标记最后写入。
//
// 继承来的 Google 凭证变量不在这里处理（map 只能加不能删），由调用方把
// AntigravityClearedEnv() 交给 cliprocess.Options.UnsetEnv。
// 没有网关 token 时报错：agy 只认这一条路，退回它自己的登录态就打不到用户选的供应商。
func BuildAntigravityEnv(b *engine_profile_entity.Backend, deps CLIDeps) (map[string]string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(deps.GatewayURL), "/")
	if baseURL == "" || strings.TrimSpace(deps.Token) == "" {
		return nil, errors.New("antigravity needs the Agentre gateway: bind a gemini provider and make sure the local gateway is running")
	}
	env := map[string]string{
		"GEMINI_API_KEY":              deps.Token,
		"GOOGLE_GEMINI_BASE_URL":      baseURL,
		"AGY_CLI_DISABLE_AUTO_UPDATE": "1",
	}
	user, err := engine_profile_entity.ParseEnvJSON(b.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("parse env_json: %w", err)
	}
	maps.Copy(env, user)
	applyCtlEnv(env, deps.Ctl)
	applySessionEnv(env, deps.Session)
	applyUIEnv(env, false)
	return env, nil
}

// CodexReasoningEffortConfigValue 把落库的 reasoning_effort 映射为 codex CLI 配置值。
// 六档（low/medium/high/xhigh/max）原样透传：codex-cli 对 model_reasoning_effort
// 不做本地枚举校验、原样转发给上游（spec 2026-09-01「三后端下发档位的收敛」，本机
// 0.150.1 实测），所以 max 不降档。非法值（含大小写错、含空格）→ ""
// 表示不下发，走 codex 自身默认。
func CodexReasoningEffortConfigValue(s string) string {
	switch s {
	case "low", "medium", "high", "xhigh", "max":
		return s
	default:
		return ""
	}
}

// BuildCodexConfig 返回 Codex CLI 的 -c 覆盖项，让 codex app-server 明确使用
// Agentre 本地 gateway provider。token 不放进 config，避免出现在进程 argv 里。
//
// base_url 必须带 /v1：Codex CLI 在 wire_api="responses" 下直接拼 `<base_url>/responses`，
// 而 gateway 路由是 `/v1/responses`；不带 /v1 会 404。
func BuildCodexConfig(deps CLIDeps) []string {
	baseURL := strings.TrimRight(strings.TrimSpace(deps.GatewayURL), "/")
	if baseURL == "" || strings.TrimSpace(deps.Token) == "" {
		return nil
	}
	if !strings.HasSuffix(baseURL, "/v1") {
		baseURL += "/v1"
	}
	provider := codexGatewayProviderID
	return []string{
		"model_provider=" + strconv.Quote(provider),
		"model_providers." + provider + ".name=" + strconv.Quote("Agentre Gateway"),
		"model_providers." + provider + ".base_url=" + strconv.Quote(baseURL),
		"model_providers." + provider + ".env_key=" + strconv.Quote(codexGatewayAPIKeyEnv),
		"model_providers." + provider + ".wire_api=" + strconv.Quote("responses"),
	}
}
