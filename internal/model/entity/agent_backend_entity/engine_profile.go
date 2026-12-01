package agent_backend_entity

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// EngineProfile 引擎配置（spec 2026-11-25 决策 2）：今天的后端去掉「在哪台设备上」与
// 「CLI 在哪」两件事之后剩下的那份「用什么、怎么干活」。一份可被任意多个成员、部门引用；
// 运行时类型创建后不可改（Update 不接 Type）。其中至多一份标为账号默认
// （engine_profiles 上的部分唯一索引）。
//
// 这里也是这些设置的**唯一一份**：运行时与校验消费的 AgentBackend 按值嵌入它，只额外带
// 上执行设备与那台设备上的 CLI 路径。类型专属设置同样收在 config_json（形状是
// syncwire.AgentBackendConfig），校验规则只在本类型上写一份。
type EngineProfile struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// Type 运行时类型（见 BackendType）；创建后不可改。
	Type string `gorm:"column:type;type:text;not null"`
	Name string `gorm:"column:name;type:text;not null"`
	// LLMProviderKey 绑定的供应商；空 = 走 CLI 自身登录态（builtin 除外）。
	LLMProviderKey string `gorm:"column:llm_provider_key;type:text;not null;default:''"`
	// LLMModelKey 主绑定目标（ModelTarget）的稳定 ModelKey。
	// 与 LLMProviderKey 组合决定目标模式：
	//   - 两个都空 = native（CLI 自身登录态）；
	//   - ProviderKey 非空且 ModelKey 空 = provider-default（每轮解析当前默认模型）；
	//   - 两个都非空 = fixed-model（解析指定 Model 记录）。
	// 模型存在 / 启用 / 归属校验由 service 层跨 repo 完成（entity 不碰 DB）。
	LLMModelKey string `gorm:"column:model_key;type:text;not null;default:''"`
	// ModelRoutes 仅 claudecode 使用：`{"OPUS":{"providerKey":"..","modelKey":".."},...}` 子集，
	// 任意 alias 缺省时回落主 LLMProviderKey/LLMModelKey（inherit-main）。
	// 解析 / 序列化分别用 ParseModelRoutes / MarshalModelRoutes（见 kinds.go）。
	ModelRoutes string `gorm:"-"`
	// Sandbox 仅 codex 使用：read-only / workspace-write / danger-full-access；空 = CLI 默认。
	Sandbox string `gorm:"-"`
	// Approval 仅 codex 使用：untrusted / on-request / never；空 = never。
	Approval string `gorm:"-"`
	// EnvJSON claudecode / codex 共用：`{"K":"V"}` 自定义透传环境变量；保留键拒入。
	EnvJSON string `gorm:"column:env_json;type:text;not null;default:'{}'"`
	// ReasoningEffort 思考力度档位（六档）。空串 = 走模型/CLI 默认；其余取值见 effort.go。
	ReasoningEffort string `gorm:"column:reasoning_effort;type:text;not null;default:''"`
	// DefaultPermissionMode 仅 claudecode 使用：CLI 子进程 spawn 时下发的
	// --permission-mode 值；空串走 pkg/claudecode 默认（acceptEdits）。
	// 取值：'' / default / acceptEdits / plan / bypassPermissions。
	// 其它后端类型必须保持空串，否则 Check 报 InvalidParameter。
	DefaultPermissionMode string `gorm:"-"`
	// DefaultModel 仅 claudecode 使用：spawn claude 子进程时下发的 --model 值。
	// 只属于 CLI-native（未绑 provider）场景，是独立自由文本（spec 决策 13）。
	// 切换到 Agentre Provider 后保留但忽略该值（执行由 ModelTarget 决定），
	// 切回 native 后恢复使用。空串 = 不下发 --model，走 CLI 默认。其它后端类型必须保持空串。
	DefaultModel string `gorm:"-"`
	// OpenClawGatewayURL 是 OpenClaw Gateway WebSocket 地址。loopback 可使用 ws；
	// 非 loopback 必须使用 wss。认证信息不得出现在 URL 中。
	OpenClawGatewayURL string `gorm:"-"`
	// OpenClawAgentID 为空时使用 Gateway 默认 agent。
	OpenClawAgentID string `gorm:"-"`
	// OpenClawDefaultModel 为空时使用 OpenClaw agent/session 默认模型。
	OpenClawDefaultModel string `gorm:"-"`
	// OpenClawSessionMode MVP 固定为 per-agentre-session。
	OpenClawSessionMode string `gorm:"-"`
	// HermesURL 仅 hermes 使用：一个已在运行的 `hermes serve` 的地址，规范形式为
	// http(s)://host:port（接 WS 时运行时再换 scheme）。地址也是后端身份的一部分：
	// 同一台机器想连两个 serve，就填两个地址、建两条后端。
	HermesURL string `gorm:"-"`
	// HermesAuthProvider 仅 hermes 使用：gated serve 的认证 provider 名（如 basic）。
	// 非敏感展示字段，落 config_json，不参与同步之外的安全边界。
	HermesAuthProvider string `gorm:"-"`
	// HermesUserID 仅 hermes 使用：登录成功后的用户标识，用于界面显示「已登录为 xxx」。
	HermesUserID string `gorm:"-"`
	// ACPCommand 仅 acp 使用：ACP Agent 可执行文件 —— 绝对路径，或一个
	// exec.LookPath 能解析的裸名字（如 hermes / gemini / npx）。
	ACPCommand string `gorm:"-"`
	// ACPArgs 仅 acp 使用：附加参数，逐项原样作为 argv 传给 ACPCommand
	// （例：["acp"]、["-y","@agentclientprotocol/codex-acp"]、["--acp"]）。
	ACPArgs []string `gorm:"-"`
	// ConfigJSON 存放上面这些单类型独占设置（见 config.go）。它们各自不落列。
	ConfigJSON string `gorm:"column:config_json;type:text;not null;default:'{}'"`
	// IsAccountDefault 账号默认：成员与部门链都没指定时用它。永远只有一份活配置带它。
	IsAccountDefault bool  `gorm:"column:is_account_default;type:boolean;not null;default:0"`
	Status           int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime       int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime       int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	// SyncMeta 账号级同步元数据。sync_id 也是设备本地凭据槽位的键（决策 12）。
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

// TableName 绑定表名。
func (*EngineProfile) TableName() string { return "engine_profiles" }

// IsActive 是否处于启用态。软删的配置仍可被已钉住它的会话读到（按最后的设置继续），
// 但不能再被新会话、成员或部门选中。
func (p *EngineProfile) IsActive() bool { return p != nil && p.Status == consts.ACTIVE }

// IsBuiltin / IsClaudeCode / IsCodex 类型判断；nil receiver 返回 false。
func (p *EngineProfile) IsBuiltin() bool {
	return p != nil && BackendType(p.Type) == TypeBuiltin
}

func (p *EngineProfile) IsClaudeCode() bool {
	return p != nil && BackendType(p.Type) == TypeClaudeCode
}

func (p *EngineProfile) IsCodex() bool {
	return p != nil && BackendType(p.Type) == TypeCodex
}

func (p *EngineProfile) IsPiAgent() bool {
	return p != nil && BackendType(p.Type) == TypePiAgent
}

func (p *EngineProfile) IsOpenClaw() bool {
	return p != nil && BackendType(p.Type) == TypeOpenClaw
}

func (p *EngineProfile) IsHermes() bool {
	return p != nil && BackendType(p.Type) == TypeHermes
}

func (p *EngineProfile) IsACP() bool {
	return p != nil && BackendType(p.Type) == TypeACP
}

func (p *EngineProfile) IsAntigravity() bool {
	return p != nil && BackendType(p.Type) == TypeAntigravity
}

// Kind 返回运行时类型对应的 BackendKind；未知类型返 nil。
func (p *EngineProfile) Kind() BackendKind {
	if p == nil {
		return nil
	}
	return KindFor(BackendType(p.Type))
}

func (p *EngineProfile) hasOpenClawConfig() bool {
	return strings.TrimSpace(p.OpenClawGatewayURL) != "" ||
		strings.TrimSpace(p.OpenClawAgentID) != "" ||
		strings.TrimSpace(p.OpenClawDefaultModel) != "" ||
		strings.TrimSpace(p.OpenClawSessionMode) != ""
}

func (p *EngineProfile) hasHermesConfig() bool {
	return strings.TrimSpace(p.HermesURL) != "" ||
		strings.TrimSpace(p.HermesAuthProvider) != "" ||
		strings.TrimSpace(p.HermesUserID) != ""
}

func (p *EngineProfile) hasACPConfig() bool {
	return strings.TrimSpace(p.ACPCommand) != "" || len(p.ACPArgs) > 0
}

// checkSettings 校验只看设置本身、排在 CLI 路径那一条之前的通用规则（名称、类型、别的
// 类型的专属字段、模型目标自洽、环境变量、模型分级），返回 kind 供 AgentBackend.Check
// 接上 CLI 路径、思考力度（checkEffort）与类型独有校验。
func (p *EngineProfile) checkSettings(ctx context.Context) (BackendKind, error) {
	if strings.TrimSpace(p.Name) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	kind := p.Kind()
	if kind == nil {
		return nil, i18n.NewError(ctx, code.AgentBackendInvalidType)
	}
	if !p.IsOpenClaw() && p.hasOpenClawConfig() {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if !p.IsHermes() && p.hasHermesConfig() {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if !p.IsACP() && p.hasACPConfig() {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	// ModelTarget 自洽性：fixed-model（ModelKey 非空）必须同时钉住 ProviderKey。
	// provider-default / native 的 ModelKey 必须为空。
	if strings.TrimSpace(p.LLMModelKey) != "" && strings.TrimSpace(p.LLMProviderKey) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	// env_json：反序列化 + 保留键白名单。
	envMap, err := ParseEnvJSON(p.EnvJSON)
	if err != nil {
		return nil, i18n.NewError(ctx, code.AgentBackendInvalidEnvJSON)
	}
	for k := range envMap {
		if IsReservedEnvKey(k) {
			return nil, i18n.NewError(ctx, code.AgentBackendReservedEnvKey)
		}
	}

	// model_routes：反序列化 + alias 集合限定。空集对所有 kind 都合法。
	routes, err := ParseModelRoutes(p.ModelRoutes)
	if err != nil {
		return nil, i18n.NewError(ctx, code.AgentBackendUnknownAlias)
	}
	if len(routes) > 0 {
		known := kind.KnownAliases()
		if len(known) == 0 {
			return nil, i18n.NewError(ctx, code.AgentBackendUnknownAlias)
		}
		allowed := make(map[string]struct{}, len(known))
		for _, a := range known {
			allowed[a] = struct{}{}
		}
		for alias, route := range routes {
			if _, ok := allowed[alias]; !ok {
				return nil, i18n.NewError(ctx, code.AgentBackendUnknownAlias)
			}
			if strings.TrimSpace(route.ProviderKey) == "" {
				return nil, i18n.NewError(ctx, code.AgentBackendAliasProviderInvalid)
			}
		}
	}

	return kind, nil
}

// checkEffort 校验 reasoning_effort：三种 type 共用同一枚举；codex 的 max 由启动层
// clamp，不在 entity 层拒绝（避免 type 切换时丢值）。它排在 CLI 路径那一条之后、类型
// 独有校验之前，调用点见 AgentBackend.Check。
func (p *EngineProfile) checkEffort(ctx context.Context) error {
	if !IsValidReasoningEffort(p.ReasoningEffort) {
		return i18n.NewError(ctx, code.AgentBackendInvalidReasoningEffort)
	}
	return nil
}

// Check 与 AgentBackend.Check 同一套规则；nil 报引擎配置不存在。配置没有设备与 CLI
// 路径，所以它在视图上跑出来的仍是同一组错误（CLI 路径那一条恒成立）。
func (p *EngineProfile) Check(ctx context.Context) error {
	if p == nil {
		return i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	return (&AgentBackend{EngineProfile: *p}).Check(ctx)
}

// runtimeDisplayNames 运行时的产品名，新建引擎配置时没填名称就用它（「新建时默认名称为
// 运行时名」）。产品名不随界面语言变化。
var runtimeDisplayNames = map[BackendType]string{
	TypeBuiltin:     "Builtin",
	TypeClaudeCode:  "Claude Code",
	TypeCodex:       "Codex",
	TypePiAgent:     "Pi Agent",
	TypeOpenClaw:    "OpenClaw",
	TypeHermes:      "Hermes",
	TypeACP:         "ACP",
	TypeAntigravity: "Antigravity",
}

// DefaultEngineProfileName 返回运行时名；未知类型退回类型串本身。
func DefaultEngineProfileName(t string) string {
	if name, ok := runtimeDisplayNames[BackendType(t)]; ok {
		return name
	}
	return t
}
