// Package engine_profile_entity 维护引擎配置（EngineProfile，engine_profiles 表）的充血实体，
// 以及运行时与校验消费的后端视图 Backend。
//
// Backend 不再是一张表的行：它是一份引擎配置落到某台设备上这一轮执行用的视图
// （按值嵌入 EngineProfile + 设备 + 那台设备上的 CLI 路径），也是草稿校验 / 探测的载体：
//   - Type=TypeBuiltin   走 cago github.com/cago-frame/agents/app/coding，绑定一个 LLMProvider；
//   - Type=TypeClaudeCode  通过 cliagent/claudecode 拉 claude CLI，绑定 anthropic 类型 provider；
//   - Type=TypeCodex     通过 github.com/agentre-hub/agentre/pkg/codex 拉 codex CLI，绑定 openai-response provider。
//
// 不同 type 的字段约束由 BackendKind（kinds.go）分派，Check 不再直接 switch type。
package engine_profile_entity

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// BackendType Agent 后端实现类型。
type BackendType string

const (
	// TypeBuiltin 走 cago app/coding，in-process 跑工具调用。
	TypeBuiltin BackendType = "builtin"
	// TypeClaudeCode 包装本地 claude CLI（cliagent/claudecode）。
	TypeClaudeCode BackendType = "claudecode"
	// TypeCodex 包装本地 codex CLI（github.com/agentre-hub/agentre/pkg/codex），默认走 OpenAI Responses API。
	TypeCodex BackendType = "codex"
	// TypePiAgent 包装本地 pi CLI（@earendil-works/pi-coding-agent RPC mode）。
	TypePiAgent BackendType = "piagent"
	// TypeOpenClaw 通过 OpenClaw Gateway WebSocket RPC protocol 4 运行 agent。
	TypeOpenClaw BackendType = "openclaw"
	// TypeHermes 通过连接一个已在运行的 `hermes serve`（WebSocket JSON-RPC）运行
	// agent。Hermes 自带 provider/model/凭证配置，不受 Agentre LLMProvider 绑定，
	// URL 由 backend 自身持有。
	TypeHermes BackendType = "hermes"
	// TypeACP 连一个外部 ACP Agent 子进程（stdio 上的 JSON-RPC，Agent Client
	// Protocol v1）。Agentre 作为 ACP Client，把 ACP 会话流翻译成 sealed 事件；
	// ACP Agent 自带 provider/model/凭证，不受 Agentre LLMProvider 绑定。
	TypeACP BackendType = "acp"
	// TypeAntigravity 包装本机 agy（Antigravity CLI）的 ACP 模式（`agy acp`）。
	// 必须绑定一个 gemini 供应商，LLM 流量经网关；env 里的 GEMINI_API_KEY /
	// GOOGLE_GEMINI_BASE_URL 由 Agentre 写入，故只对该类型保留。
	TypeAntigravity BackendType = "antigravity"
)

const (
	// OpenClawSessionPerAgentRESession 将每条 AgentRE chat_session 稳定映射到一条
	// OpenClaw session。MVP 只支持这一种模式。
	OpenClawSessionPerAgentRESession = "per-agentre-session"
)

// Backend 是一份引擎配置在某台设备上执行用的视图（见包注释）：EngineProfile 按值
// 嵌入，是设置**唯一的一份**；DeviceFingerprint 是执行设备（空 = 本机），CLIPath 是那台
// 设备上这种运行时的 CLI 路径覆盖。它不是哪张表的一行，不能拿去读写库（嵌入会把
// EngineProfile 的 TableName 一起提升上来）。构造它用 NewBackend。
type Backend struct {
	EngineProfile
	DeviceFingerprint devicefp.Carrier
	CLIPath           string
}

// NewBackend 由一份引擎配置建执行视图：设置整份复制（不逐字段抄），设备是执行的那台
// （空 = 本机）。行身份（ID 与账号默认标记）只属于 engine_profiles 的那一行，视图上清零；
// CLI 路径属于设备设置，由执行入口按（运行时, 设备）另行补上。nil 配置建不出视图。
func NewBackend(p *EngineProfile, device devicefp.Carrier) *Backend {
	if p == nil {
		return nil
	}
	b := &Backend{EngineProfile: *p, DeviceFingerprint: device}
	b.ID = 0
	b.IsAccountDefault = false
	return b
}

// nil 保护：视图可以被 nil 指到（这一轮解析不出配置）。Go 里经 nil 外层指针调用提升来的
// 方法会先把外层解引用，所以下面这些会被 nil 视图调到的方法各自挡住 nil，规则本身仍只在
// EngineProfile 上写一份。

// IsActive 是否处于启用态（未被软删除）。
func (b *Backend) IsActive() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsActive()
}

// IsBuiltin / IsClaudeCode / IsCodex 类型判断；nil receiver 返回 false。
func (b *Backend) IsBuiltin() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsBuiltin()
}

// UsesModelProxy 报这种后端绑定供应商时,模型请求是不是经本机代理(httpgateway)转发:
// claudecode 靠 ANTHROPIC_BASE_URL,codex 与 antigravity 各有自己的配置,pi 注册的供应商
// 端点就是代理。内置后端直接调供应商,其余的自带供应商。
func (t BackendType) UsesModelProxy() bool {
	switch t {
	case TypeClaudeCode, TypeCodex, TypePiAgent, TypeAntigravity:
		return true
	}
	return false
}

func (b *Backend) IsClaudeCode() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsClaudeCode()
}

func (b *Backend) IsCodex() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsCodex()
}

func (b *Backend) IsPiAgent() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsPiAgent()
}

func (b *Backend) IsOpenClaw() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsOpenClaw()
}

func (b *Backend) IsHermes() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsHermes()
}

func (b *Backend) IsACP() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsACP()
}

func (b *Backend) IsAntigravity() bool {
	if b == nil {
		return false
	}
	return b.EngineProfile.IsAntigravity()
}

// IsLocal DeviceFingerprint 为空时为本地模式；nil receiver 返回 false。
func (b *Backend) IsLocal() bool { return b != nil && b.DeviceFingerprint == "" }

// IsRemote DeviceFingerprint 非空即视为"绑了远端意图"，无论字段值是否可解析为整数；nil receiver 返回 false。
func (b *Backend) IsRemote() bool { return b != nil && b.DeviceFingerprint != "" }

// Kind 返回当前 backend 对应的 BackendKind；未知类型返 nil。
func (b *Backend) Kind() BackendKind {
	if b == nil {
		return nil
	}
	return b.EngineProfile.Kind()
}

// Check 校验通用字段 + 通过 BackendKind 分派类型独有校验。
//
// 规则：
//   - nil receiver → EngineProfileNotFound
//   - 空 name → InvalidParameter
//   - 未知 type → EngineProfileInvalidType
//   - env_json 反序列化失败 → EngineProfileInvalidEnvJSON
//   - env_json 含保留键 → EngineProfileReservedEnvKey
//   - model_routes 反序列化失败 / 含未知 alias → EngineProfileUnknownAlias
//   - cli_path 在不允许该字段的 kind 上非空 → EngineProfileCLIPathNotAllowed
//   - 其它 kind 独有字段（sandbox / approval / llm_provider_key）由 ValidateExtra 抛
//
// 只看设置的规则在 EngineProfile.checkSettings 里；这里多出来的是设备相关的 CLI 路径那一条
// （配置上没有 CLI 路径，所以规则天然只属于视图），以及它的先后位置。
func (b *Backend) Check(ctx context.Context) error {
	if b == nil {
		return i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	kind, err := b.checkSettings(ctx)
	if err != nil {
		return err
	}

	// cli_path：kind 决定能否非空。
	if !kind.AllowsCLIPath() && strings.TrimSpace(b.CLIPath) != "" {
		return i18n.NewError(ctx, code.EngineProfileCLIPathNotAllowed)
	}

	if err := b.checkEffort(ctx); err != nil {
		return err
	}

	return kind.ValidateExtra(ctx, b)
}

// validPermissionModes 与 pkg/claudecode/session.go::validPermissionModes 对齐。
// 空串单独由 caller 处理（claudecode 允许 "" = 走 acceptEdits 默认）。
var validPermissionModes = map[string]struct{}{
	"default":           {},
	"acceptEdits":       {},
	"plan":              {},
	"bypassPermissions": {},
}

// IsValidPermissionMode 校验 default_permission_mode 取值（不含空串语义）。
func IsValidPermissionMode(mode string) bool {
	_, ok := validPermissionModes[mode]
	return ok
}

// NormalizeOpenClawGatewayURL validates and normalizes a Gateway WebSocket URL.
// Plaintext WebSocket is intentionally limited to loopback. User info, query and
// fragment components are rejected so credentials cannot be smuggled into a
// persisted URL or later appear in logs/errors.
// OpenClaw Gateway URL 的各条拒绝原因都有自己的哨兵错误:调用方(service 层)据此
// 给前端结构化的 Code,前端才能用本地化文案说清"错在哪个字段"。全部塌成一个
// InvalidParameter 时,用户只会看到一句没有信息量的「参数错误」。
var (
	ErrOpenClawGatewayURLRequired        = errors.New("openclaw gateway URL is required")
	ErrOpenClawGatewayURLScheme          = errors.New("openclaw gateway URL must use ws or wss")
	ErrOpenClawGatewayURLHost            = errors.New("openclaw gateway URL must include a host")
	ErrOpenClawGatewayURLCredentials     = errors.New("openclaw gateway URL cannot contain credentials, query, or fragment")
	ErrOpenClawGatewayURLPlaintextRemote = errors.New("plaintext openclaw gateway URL is limited to loopback")
)

// NormalizeHermesURL validates and normalizes a Hermes `serve` URL.
//
// Accepted inputs are `http(s)://host:port` and `ws(s)://host:port`; the canonical
// stored form is always `http(s)://host:port` (the runtime swaps in ws/wss when it
// dials). A port is mandatory: `hermes serve --port` always binds one, and an
// implicit 80/443 hides a typo behind a connection that silently fails. User info,
// query, fragment and non-root paths are rejected so credentials cannot be smuggled
// into a persisted URL or leak into logs/errors.
//
// Every rejection reason collapses into one sentinel: nothing in production
// matches it (the service layer maps it to code.InvalidParameter), and the
// specific reason stays in the wrapped message for logs.
var (
	ErrHermesURLInvalid = errors.New("hermes server URL is invalid")
)

func NormalizeHermesURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: server URL is required", ErrHermesURLInvalid)
	}
	// A missing scheme is the common typo (`127.0.0.1:9119`) and url.Parse would call
	// the colon an invalid path segment; classify it as the scheme problem it is.
	if !strings.Contains(raw, "://") {
		return "", fmt.Errorf("%w: must use http, https, ws, or wss", ErrHermesURLInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrHermesURLInvalid, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "ws":
		scheme = "http"
	case "https", "wss":
		scheme = "https"
	default:
		return "", fmt.Errorf("%w: must use http, https, ws, or wss", ErrHermesURLInvalid)
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return "", fmt.Errorf("%w: must include a host", ErrHermesURLInvalid)
	}
	port := u.Port()
	if port == "" {
		return "", fmt.Errorf("%w: must include a port", ErrHermesURLInvalid)
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%w: cannot contain credentials, query, or fragment", ErrHermesURLInvalid)
	}
	if strings.Trim(u.Path, "/") != "" {
		return "", fmt.Errorf("%w: cannot contain a path", ErrHermesURLInvalid)
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	u.Scheme = scheme
	u.Host = net.JoinHostPort(hostname, port)
	u.Path = ""
	return u.String(), nil
}

func NormalizeOpenClawGatewayURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrOpenClawGatewayURLRequired
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("openclaw gateway URL is invalid: %w", err)
	}
	u.Scheme = strings.ToLower(strings.TrimSpace(u.Scheme))
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return "", ErrOpenClawGatewayURLScheme
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return "", ErrOpenClawGatewayURLHost
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrOpenClawGatewayURLCredentials
	}

	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	loopback := hostname == "localhost"
	if ip := net.ParseIP(hostname); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme == "ws" && !loopback {
		return "", ErrOpenClawGatewayURLPlaintextRemote
	}

	port := u.Port()
	switch {
	case port != "":
		u.Host = net.JoinHostPort(hostname, port)
	case strings.Contains(hostname, ":"):
		u.Host = "[" + hostname + "]"
	default:
		u.Host = hostname
	}
	return u.String(), nil
}
