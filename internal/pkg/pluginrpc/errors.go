// Package pluginrpc 提供插件与程序应用 18 个设备 RPC 的共用处理器、双向映射与按设备客户端。
//
// 桌面端与 agentred 共用这一份处理器与客户端，避免两套执行端在鉴权、参数校验、
// 尺寸上限、密钥不回传与错误码语义上出现漂移。本包位于 internal/pkg，不反向依赖
// service / repository / app，全部宿主能力通过端口接口注入。
package pluginrpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 尺寸与载荷上限。
const (
	// MaxSecretBytes 是单个密钥值的最大字节数（64 KiB）。
	MaxSecretBytes = 64 << 10
	// MaxHTMLBytes 是插件页面或网页应用 HTML 的最大字节数（1 MiB）。
	MaxHTMLBytes = syncwire.MaxWebAppHTMLBytes
	// MaxWireJSONBytes 是单次 RPC JSON 载荷（工具入参、结果、事件批次、目录）的上限，
	// 在 wirelimits.MaxPayloadBytes（10 MiB）之下留出 1 MiB 给 Protobuf 帧与中继信封，
	// 防止单次超大调用打断承载多条虚拟通道的物理连接。
	MaxWireJSONBytes = int(wirelimits.MaxPayloadBytes) - (1 << 20)
	// MaxLogBytes 是插件与应用单次日志返回的最大字节数（1 MiB）。
	MaxLogBytes = 1 << 20
)

// 插件与应用专属的稳定 wire 错误码段，避开 pkg/wire/rpcerror 已有段位（-32001..-32080）。
const (
	CodePluginNotFound        int32 = -32090
	CodePluginUnavailable     int32 = -32091
	CodePluginDisabled        int32 = -32092
	CodePluginToolNotFound    int32 = -32093
	CodePluginOAuthFailed     int32 = -32094
	CodePluginBindInvalid     int32 = -32095
	CodePluginBindExpired     int32 = -32096
	CodePluginWrongDevice     int32 = -32097
	CodePluginAgentNotGranted int32 = -32098
	CodePluginToolOff         int32 = -32099
	// CodePluginCallRefused 表示界面发起的调用没有打开；reason 是 plugingate.CallCode 的取值。
	CodePluginCallRefused int32 = -32107

	CodeAppNotFound        int32 = -32100
	CodeAppNotRunning      int32 = -32101
	CodeAppAlreadyExists   int32 = -32102
	CodeAppInvalidManifest int32 = -32103
	CodeAppStartFailed     int32 = -32104
	CodeAppMissingConfig   int32 = -32105
	CodeAppMissingRuntime  int32 = -32106
)

// 稳定机器可读原因码，随 RpcError.Details 过线，供桌面端与控制台各自映射到 i18n 文案。
const (
	ReasonInvalidParams     = "invalid_params"
	ReasonUnknownEnum       = "unknown_enum"
	ReasonSecretTooLarge    = "secret_too_large"
	ReasonSecretNotDeclared = "secret_not_declared" //nolint:gosec // G101: 错误原因码常量，不是凭据
	ReasonSecretInConfig    = "secret_in_config"
	ReasonPayloadTooLarge   = "payload_too_large"
	ReasonHTMLTooLarge      = "html_too_large"
	ReasonExecutorOnly      = "executor_only"

	ReasonPluginNotFound        = "plugin_not_found"
	ReasonPluginUnavailable     = "plugin_unavailable"
	ReasonPluginDisabled        = "plugin_disabled"
	ReasonPluginToolNotFound    = "plugin_tool_not_found"
	ReasonPluginOAuthFailed     = "plugin_oauth_failed"
	ReasonPluginBindInvalid     = "plugin_bind_invalid"
	ReasonPluginBindExpired     = "plugin_bind_expired"
	ReasonPluginWrongDevice     = "plugin_wrong_device"
	ReasonPluginAgentNotGranted = "plugin_agent_not_granted"
	ReasonPluginToolOff         = "plugin_tool_off"

	ReasonAppNotFound        = "app_not_found"
	ReasonAppNotRunning      = "app_not_running"
	ReasonAppAlreadyExists   = "app_already_exists"
	ReasonAppInvalidManifest = "app_invalid_manifest"
	ReasonAppStartFailed     = "app_start_failed"
	ReasonAppMissingConfig   = "app_missing_config"
	ReasonAppMissingRuntime  = "app_missing_runtime"
)

// Error 是带有稳定数字错误码与机器可读 reason 的领域错误，不包含任何密钥或令牌。
type Error struct {
	Code    int32
	Reason  string
	Message string
	cause   *rpcerror.Error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Reason
}

// Is 按 Reason（优先）或 Code 匹配哨兵错误，使 errors.Is 跨线后仍然成立。
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok || e == nil || t == nil {
		return false
	}
	if t.Reason != "" && e.Reason != "" {
		return e.Reason == t.Reason
	}
	return e.Code == t.Code
}

// Unwrap 暴露底层 *rpcerror.Error（如有），方便同时兼容 errors.As(err, &rpcErr)。
func (e *Error) Unwrap() error {
	if e == nil || e.cause == nil {
		return nil
	}
	return e.cause
}

// WithMessage 复制哨兵错误并附加安全诊断说明（绝不可包含密钥或令牌）。
func (e *Error) WithMessage(msg string) *Error {
	cp := *e
	cp.Message = msg
	cp.cause = nil
	return &cp
}

// 哨兵错误表，客户端可通过 errors.Is 与 ReasonOf 精确分支。
var (
	ErrInvalidParams     = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonInvalidParams, Message: "invalid params"}
	ErrUnknownEnum       = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonUnknownEnum, Message: "unknown enum value"}
	ErrSecretTooLarge    = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonSecretTooLarge, Message: "secret value exceeds 64 KiB limit"}
	ErrSecretNotDeclared = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonSecretNotDeclared, Message: "key is not declared as secret for this subject"}
	ErrSecretInConfig    = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonSecretInConfig, Message: "secret key cannot be stored in plain config"}
	ErrPayloadTooLarge   = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonPayloadTooLarge, Message: "payload exceeds wire size limit"}
	ErrHTMLTooLarge      = &Error{Code: rpcerror.CodeInvalidParams, Reason: ReasonHTMLTooLarge, Message: "html exceeds 1 MiB limit"}
	ErrExecutorOnly      = &Error{Code: rpcerror.CodeScopeDenied, Reason: ReasonExecutorOnly, Message: "only executor peers may call this method"}

	ErrPluginNotFound        = &Error{Code: CodePluginNotFound, Reason: ReasonPluginNotFound, Message: "plugin definition not found on this device"}
	ErrPluginUnavailable     = &Error{Code: CodePluginUnavailable, Reason: ReasonPluginUnavailable, Message: "plugin is unavailable"}
	ErrPluginDisabled        = &Error{Code: CodePluginDisabled, Reason: ReasonPluginDisabled, Message: "plugin is disabled"}
	ErrPluginToolNotFound    = &Error{Code: CodePluginToolNotFound, Reason: ReasonPluginToolNotFound, Message: "plugin tool not found"}
	ErrPluginOAuthFailed     = &Error{Code: CodePluginOAuthFailed, Reason: ReasonPluginOAuthFailed, Message: "plugin oauth failed"}
	ErrPluginBindInvalid     = &Error{Code: CodePluginBindInvalid, Reason: ReasonPluginBindInvalid, Message: "binding code is invalid"}
	ErrPluginBindExpired     = &Error{Code: CodePluginBindExpired, Reason: ReasonPluginBindExpired, Message: "binding code has expired"}
	ErrPluginWrongDevice     = &Error{Code: CodePluginWrongDevice, Reason: ReasonPluginWrongDevice, Message: "plugin is not placed on this device"}
	ErrPluginAgentNotGranted = &Error{Code: CodePluginAgentNotGranted, Reason: ReasonPluginAgentNotGranted, Message: "agent is not granted access to this plugin"}
	ErrPluginToolOff         = &Error{Code: CodePluginToolOff, Reason: ReasonPluginToolOff, Message: "plugin tool is disabled"}

	ErrAppNotFound        = &Error{Code: CodeAppNotFound, Reason: ReasonAppNotFound, Message: "app not found on this device"}
	ErrAppNotRunning      = &Error{Code: CodeAppNotRunning, Reason: ReasonAppNotRunning, Message: "app is not running"}
	ErrAppAlreadyExists   = &Error{Code: CodeAppAlreadyExists, Reason: ReasonAppAlreadyExists, Message: "app already exists"}
	ErrAppInvalidManifest = &Error{Code: CodeAppInvalidManifest, Reason: ReasonAppInvalidManifest, Message: "invalid app manifest or source"}
	ErrAppStartFailed     = &Error{Code: CodeAppStartFailed, Reason: ReasonAppStartFailed, Message: "app failed to start"}
	ErrAppMissingConfig   = &Error{Code: CodeAppMissingConfig, Reason: ReasonAppMissingConfig, Message: "app is missing required config"}
	ErrAppMissingRuntime  = &Error{Code: CodeAppMissingRuntime, Reason: ReasonAppMissingRuntime, Message: "required runtime command not found"}
)

type wireErrorDetails struct {
	Reason string `json:"reason"`
}

var defaultReasonByCode = map[int32]string{
	rpcerror.CodeInvalidParams: ReasonInvalidParams,
	rpcerror.CodeScopeDenied:   ReasonExecutorOnly,
	CodePluginNotFound:         ReasonPluginNotFound,
	CodePluginUnavailable:      ReasonPluginUnavailable,
	CodePluginDisabled:         ReasonPluginDisabled,
	CodePluginToolNotFound:     ReasonPluginToolNotFound,
	CodePluginOAuthFailed:      ReasonPluginOAuthFailed,
	CodePluginBindInvalid:      ReasonPluginBindInvalid,
	CodePluginBindExpired:      ReasonPluginBindExpired,
	CodePluginWrongDevice:      ReasonPluginWrongDevice,
	CodePluginAgentNotGranted:  ReasonPluginAgentNotGranted,
	CodePluginToolOff:          ReasonPluginToolOff,
	CodeAppNotFound:            ReasonAppNotFound,
	CodeAppNotRunning:          ReasonAppNotRunning,
	CodeAppAlreadyExists:       ReasonAppAlreadyExists,
	CodeAppInvalidManifest:     ReasonAppInvalidManifest,
	CodeAppStartFailed:         ReasonAppStartFailed,
	CodeAppMissingConfig:       ReasonAppMissingConfig,
	CodeAppMissingRuntime:      ReasonAppMissingRuntime,
}

// ToRPCError 把本包错误编码为过线的 *rpcerror.Error（携带 JSON reason details）。
func ToRPCError(err error) *rpcerror.Error {
	if err == nil {
		return nil
	}
	var pe *Error
	if errors.As(err, &pe) {
		var details []byte
		if pe.Reason != "" {
			details, _ = json.Marshal(wireErrorDetails{Reason: pe.Reason})
		}
		return &rpcerror.Error{
			Code:    pe.Code,
			Message: sanitizeUTF8(pe.Error()),
			Details: details,
		}
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return &rpcerror.Error{
			Code:    rpcErr.Code,
			Message: sanitizeUTF8(rpcErr.Message),
			Details: rpcErr.Details,
		}
	}
	return &rpcerror.Error{
		Code:    rpcerror.CodeInternal,
		Message: sanitizeUTF8(err.Error()),
	}
}

// FromRPCError 把线上的 *rpcerror.Error 还原为带 Code 与 Reason 的 *Error。
// 非本包识别的 RPC 错误原样返回。
func FromRPCError(err error) error {
	if err == nil {
		return nil
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe
	}
	var rpcErr *rpcerror.Error
	if !errors.As(err, &rpcErr) {
		return err
	}
	reason := parseErrorReason(rpcErr.Details)
	if reason == "" {
		reason = defaultReasonByCode[rpcErr.Code]
	}
	if reason == "" {
		return err
	}
	return &Error{
		Code:    rpcErr.Code,
		Reason:  reason,
		Message: rpcErr.Message,
		cause:   rpcErr,
	}
}

// CodeOf 提取错误携带的稳定 wire 数字错误码；非编码错误返回 0。
func CodeOf(err error) int32 {
	if err == nil {
		return 0
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Code
	}
	return 0
}

// ReasonOf 提取错误携带的稳定机器可读原因码；无法识别时返回空串。
func ReasonOf(err error) string {
	if err == nil {
		return ""
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Reason
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		if r := parseErrorReason(rpcErr.Details); r != "" {
			return r
		}
		return defaultReasonByCode[rpcErr.Code]
	}
	return ""
}

func parseErrorReason(details []byte) string {
	if len(details) == 0 {
		return ""
	}
	var d wireErrorDetails
	if err := json.Unmarshal(details, &d); err != nil {
		return ""
	}
	return d.Reason
}

// ValidateHTMLSize 校验 HTML 字节数不超过 1 MiB 上限。
func ValidateHTMLSize(html string) error {
	if len(html) > MaxHTMLBytes {
		return ErrHTMLTooLarge
	}
	return nil
}

// mapDomainError 把 pluginhost / apphost / pluginstore / extidentity / pluginspec 领域错误映射为稳定编码错误。
func mapDomainError(err error, redact ...string) *rpcerror.Error {
	if err == nil {
		return nil
	}
	var pe *Error
	if errors.As(err, &pe) {
		return ToRPCError(pe.WithMessage(sanitizeUTF8(redactString(pe.Error(), redact))))
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return &rpcerror.Error{
			Code:    rpcErr.Code,
			Message: sanitizeUTF8(redactString(rpcErr.Message, redact)),
			Details: rpcErr.Details,
		}
	}

	safeMsg := sanitizeUTF8(redactString(err.Error(), redact))
	var missingRT pluginstore.ErrMissingRuntime
	var specErr *pluginspec.SpecError

	switch {
	case errors.Is(err, pluginhost.ErrNotFound):
		return ToRPCError(ErrPluginNotFound.WithMessage(safeMsg))
	case errors.Is(err, pluginhost.ErrToolNotFound):
		return ToRPCError(ErrPluginToolNotFound.WithMessage(safeMsg))
	case errors.Is(err, pluginhost.ErrUnavailable):
		return ToRPCError(ErrPluginUnavailable.WithMessage(safeMsg))
	case errors.Is(err, pluginhost.ErrResourceTooLarge):
		return ToRPCError(ErrHTMLTooLarge.WithMessage(safeMsg))
	case errors.Is(err, pluginhost.ErrResourceInvalid):
		return ToRPCError(ErrInvalidParams.WithMessage(safeMsg))
	case errors.Is(err, pluginhost.ErrOAuthStateInvalid),
		errors.Is(err, pluginhost.ErrOAuthDenied),
		errors.Is(err, pluginhost.ErrOAuthNoRegistration),
		errors.Is(err, pluginhost.ErrOAuthInsecureURL),
		errors.Is(err, pluginhost.ErrOAuthNotSupported):
		return ToRPCError(ErrPluginOAuthFailed.WithMessage(safeMsg))

	case errors.Is(err, extidentity.ErrCodeInvalid):
		return ToRPCError(ErrPluginBindInvalid.WithMessage(safeMsg))
	case errors.Is(err, extidentity.ErrCodeExpired):
		return ToRPCError(ErrPluginBindExpired.WithMessage(safeMsg))

	case errors.Is(err, apphost.ErrNotFound):
		return ToRPCError(ErrAppNotFound.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrNotRunning):
		return ToRPCError(ErrAppNotRunning.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrAlreadyExists):
		return ToRPCError(ErrAppAlreadyExists.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrSecretInConfig):
		return ToRPCError(ErrSecretInConfig.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrMissingConfig):
		return ToRPCError(ErrAppMissingConfig.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrInvalidAction):
		return ToRPCError(ErrUnknownEnum.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrUnsupportedKind),
		errors.Is(err, apphost.ErrInvalidCommand):
		return ToRPCError(ErrAppInvalidManifest.WithMessage(safeMsg))
	case errors.Is(err, apphost.ErrStartTimeout),
		errors.Is(err, apphost.ErrGaveUp):
		return ToRPCError(ErrAppStartFailed.WithMessage(safeMsg))
	case errors.Is(err, supervise.ErrCommandNotFound),
		errors.As(err, &missingRT):
		return ToRPCError(ErrAppMissingRuntime.WithMessage(safeMsg))

	case errors.Is(err, pluginstore.ErrInvalidSource):
		return ToRPCError(ErrInvalidParams.WithMessage(safeMsg))
	case errors.Is(err, pluginstore.ErrChecksumMismatch),
		errors.Is(err, pluginstore.ErrArchiveTooLarge),
		errors.Is(err, pluginstore.ErrUnsafeArchive),
		errors.Is(err, pluginstore.ErrRedirectDowngrade),
		errors.As(err, &specErr):
		return ToRPCError(ErrAppInvalidManifest.WithMessage(safeMsg))
	default:
		return &rpcerror.Error{
			Code:    rpcerror.CodeInternal,
			Message: safeMsg,
		}
	}
}

func redactString(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	// 按长度降序替换，防止短密钥先吃掉长密钥前缀而漏出后半段。
	ordered := slices.Clone(secrets)
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	out := text
	for _, s := range ordered {
		if s == "" {
			continue
		}
		out = strings.ReplaceAll(out, s, "[redacted]")
	}
	return out
}

func mapValues(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for _, v := range m {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// validateResultJSON 校验工具结果载荷在 wire 上限内，且内嵌 html 字段不超过 1 MiB。
func validateResultJSON(raw []byte) error {
	if len(raw) > MaxWireJSONBytes {
		return ErrPayloadTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	obj, ok := decodeJSONObject(trimmed)
	if !ok {
		return nil
	}
	if err := checkEmbeddedHTML(obj); err != nil {
		return err
	}
	if sc, exists := obj["structuredContent"]; exists {
		if nested, nestedOK := decodeJSONObject(sc); nestedOK {
			if err := checkEmbeddedHTML(nested); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkEmbeddedHTML(obj map[string]json.RawMessage) error {
	rawHTML, ok := obj["html"]
	if !ok {
		return nil
	}
	var html string
	if err := json.Unmarshal(rawHTML, &html); err != nil {
		// 非字符串类型的 html 字段不是 HTML 文本，不按 HTML 体积拦截。
		return nil //nolint:nilerr // 非字符串字段跳过体积检查
	}
	return ValidateHTMLSize(html)
}

func decodeJSONObject(raw []byte) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}
