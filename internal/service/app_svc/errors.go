package app_svc

import (
	"errors"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 应用服务层稳定机器可读错误原因码，供 Wails 桥与前端本地化文案映射使用。
const (
	ReasonAppNotFound              = pluginrpc.ReasonAppNotFound
	ReasonAppAlreadyExists         = "app_already_exists"
	ReasonAppNotRunning            = pluginrpc.ReasonAppNotRunning
	ReasonAppInvalidManifest       = pluginrpc.ReasonAppInvalidManifest
	ReasonAppMissingConfig         = "needs_config"
	ReasonAppStartTimeout          = "start_timeout"
	ReasonAppCrashLoop             = "crash_loop"
	ReasonAppMissingRuntime        = "missing_runtime"
	ReasonAppFailed                = "app_failed"
	ReasonAppUnsupportedKind       = "app_unsupported_kind"
	ReasonDeviceOffline            = "app_device_offline"
	ReasonAppCannotEmbed           = "app_cannot_embed"
	ReasonWebAppTooLarge           = "web_app_too_large"
	ReasonInvalidParams            = pluginrpc.ReasonInvalidParams
	ReasonShareNotLoggedIn         = "share_not_logged_in"
	ReasonShareDomainNotConfigured = "share_domain_not_configured"
	ReasonShareNotFound            = "share_not_found"
	ReasonShareAgentAckRequired    = "share_agent_ack_required"
	ReasonShareNotAllowed          = "share_not_allowed"
	ReasonSharePasswordTooShort    = "share_password_too_short"
	ReasonSharePasswordTooLong     = "share_password_too_long"
	ReasonShareContentTooLarge     = "share_content_too_large"
	ReasonShareContentRequired     = "share_content_required"
	ReasonShareInvalidExpiry       = "share_invalid_expiry"
	ReasonShareFailed              = "share_failed"
)

var (
	ErrAppNotFound              = pluginrpc.ErrAppNotFound
	ErrAppNotRunning            = pluginrpc.ErrAppNotRunning
	ErrDeviceOffline            = &pluginrpc.Error{Code: pluginrpc.CodePluginUnavailable, Reason: ReasonDeviceOffline, Message: "target device is offline"}
	ErrAppCannotEmbed           = &pluginrpc.Error{Code: pluginrpc.CodePluginUnavailable, Reason: ReasonAppCannotEmbed, Message: "this computer cannot show the app inside the window"}
	ErrWebAppTooLarge           = &pluginrpc.Error{Code: pluginrpc.ErrPayloadTooLarge.Code, Reason: ReasonWebAppTooLarge, Message: "web app html exceeds 1 MiB limit"}
	ErrShareNotLoggedIn         = &pluginrpc.Error{Code: -32130, Reason: ReasonShareNotLoggedIn, Message: "login required to share apps"}
	ErrShareDomainNotConfigured = &pluginrpc.Error{Code: -32131, Reason: ReasonShareDomainNotConfigured, Message: "server app share domain is not configured"}
	ErrShareAgentAckRequired    = &pluginrpc.Error{Code: -32132, Reason: ReasonShareAgentAckRequired, Message: "visitor risk acknowledgement is required"}
	ErrShareNotAllowed          = &pluginrpc.Error{Code: -32133, Reason: ReasonShareNotAllowed, Message: "the app does not allow sharing"}
)

// ReasonCodeOf 从任意错误提取稳定的机器可读原因码，确保传给前端的错误不退化为裸英文文本。
func ReasonCodeOf(err error) string {
	if err == nil {
		return ""
	}
	if r := pluginrpc.ReasonOf(err); r != "" {
		return r
	}
	var missingRT pluginstore.ErrMissingRuntime
	var specErr *pluginspec.SpecError
	switch {
	case errors.Is(err, protorpc.ErrConnClosed):
		return ReasonDeviceOffline
	case errors.Is(err, apphost.ErrNotFound):
		return ReasonAppNotFound
	case errors.Is(err, apphost.ErrAlreadyExists):
		return ReasonAppAlreadyExists
	case errors.Is(err, apphost.ErrNotRunning):
		return ReasonAppNotRunning
	case errors.Is(err, apphost.ErrUnsupportedKind):
		return ReasonAppUnsupportedKind
	case errors.Is(err, apphost.ErrMissingConfig):
		return ReasonAppMissingConfig
	case errors.Is(err, apphost.ErrStartTimeout):
		return ReasonAppStartTimeout
	case errors.Is(err, apphost.ErrGaveUp):
		return ReasonAppCrashLoop
	case errors.Is(err, app_entity.ErrHTMLTooLarge):
		return ReasonWebAppTooLarge
	case errors.Is(err, app_entity.ErrInvalidName):
		return ReasonInvalidParams
	case errors.Is(err, supervise.ErrCommandNotFound), errors.As(err, &missingRT):
		return ReasonAppMissingRuntime
	case errors.As(err, &specErr):
		return ReasonAppInvalidManifest
	case errors.Is(err, server_svc.ErrNotLoggedIn):
		return ReasonShareNotLoggedIn
	case errors.Is(err, server_svc.ErrAppShareDomainNotConfigured):
		return ReasonShareDomainNotConfigured
	case errors.Is(err, server_svc.ErrAppShareNotFound):
		return ReasonShareNotFound
	case errors.Is(err, server_svc.ErrAppShareAgentAckRequired):
		return ReasonShareAgentAckRequired
	case errors.Is(err, server_svc.ErrAppSharePasswordTooShort):
		return ReasonSharePasswordTooShort
	case errors.Is(err, server_svc.ErrAppSharePasswordTooLong):
		return ReasonSharePasswordTooLong
	case errors.Is(err, server_svc.ErrAppShareContentTooLarge):
		return ReasonShareContentTooLarge
	case errors.Is(err, server_svc.ErrAppShareContentRequired):
		return ReasonShareContentRequired
	case errors.Is(err, server_svc.ErrAppShareInvalidExpiry):
		return ReasonShareInvalidExpiry
	case errors.Is(err, server_svc.ErrAppShareNotAllowed):
		return ReasonShareNotAllowed
	case errors.Is(err, server_svc.ErrServerUnreachable):
		return ReasonShareFailed
	default:
		return ReasonAppFailed
	}
}

// ReasonCodeForApp 根据程序应用运行状态与原因字符串推导出稳定 reasonCode 及崩溃停止标志。
func ReasonCodeForApp(state, reason string, online bool) (reasonCode string, crashLoop bool) {
	if !online {
		return ReasonDeviceOffline, false
	}
	r := strings.TrimSpace(reason)
	lower := strings.ToLower(r)

	switch r {
	case string(apphost.ReasonGaveUp), ReasonAppCrashLoop:
		return ReasonAppCrashLoop, true
	case string(apphost.ReasonNeedsConfig):
		return ReasonAppMissingConfig, false
	case string(apphost.ReasonStartTimeout):
		return ReasonAppStartTimeout, false
	case string(apphost.ReasonCommandNotFound):
		return ReasonAppMissingRuntime, false
	case string(apphost.ReasonInvalidManifest):
		return ReasonAppInvalidManifest, false
	}

	if state == string(apphost.StateFailed) {
		switch {
		case strings.Contains(lower, "gave_up") || strings.Contains(lower, "crash_loop"):
			return ReasonAppCrashLoop, true
		case strings.Contains(lower, "timeout"):
			return ReasonAppStartTimeout, false
		case strings.Contains(lower, "missing") || strings.Contains(lower, "config"):
			return ReasonAppMissingConfig, false
		case strings.Contains(lower, "command not found") || strings.Contains(lower, "executable file not found"):
			return ReasonAppMissingRuntime, false
		default:
			return ReasonAppFailed, false
		}
	}
	return "", false
}
