package plugin_svc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// 插件服务层稳定机器可读错误原因码，供桌面端界面映射本地化文案。
const (
	ReasonPluginKeyExists         = "plugin_key_exists"
	ReasonUpdateConfirmRequired   = "plugin_update_confirm_required"
	ReasonClaimConflict           = "plugin_claim_conflict"
	ReasonOfficialSourceLocked    = "official_source_protected"
	ReasonDevicePlacementReq      = "device_placement_required"
	ReasonPageCallMismatch        = "plugin_page_call_mismatch"
	ReasonPluginStarting          = "plugin_starting"
	ReasonPluginStopped           = "plugin_stopped"
	ReasonPluginNeedsConfig       = "plugin_needs_config"
	ReasonPluginNeedsLogin        = "plugin_needs_login"
	ReasonPluginMissingRuntime    = "plugin_missing_runtime"
	ReasonPluginOffline           = "plugin_device_offline"
	ReasonPluginDownloadFailed    = "plugin_download_failed"
	ReasonPluginFailed            = "plugin_failed"
	ReasonCatalogFetchFailed      = "catalog_fetch_failed"
	ReasonCatalogInvalidSource    = "catalog_invalid_source"
	ReasonCatalogChecksumMismatch = "checksum_mismatch"
	ReasonAppInstallUnsupported   = "app_install_unsupported"
	ReasonSourceDirNotFound       = "plugin_source_dir_not_found"
	ReasonSourceManifestMissing   = "plugin_source_manifest_missing"
	ReasonSourceInvalid           = "plugin_source_invalid"

	// 登录账号后经 server 管理带界面插件时的原因。
	ReasonAccountServerUnreachable = "account_server_unreachable"
	ReasonAccountVersionMismatch   = "account_version_mismatch"
	ReasonAccountChanged           = "account_changed"
	ReasonServerSourceRefused      = "plugin_source_refused"
	ReasonServerSourceUnavailable  = "plugin_source_unavailable"
	ReasonServerSourceTooLarge     = "plugin_source_too_large"
	ReasonPluginPreviewStale       = "plugin_preview_stale"
	ReasonPluginStorageFull        = "plugin_storage_full"
	// ReasonAccountRefused server 以本版本不认识的业务码拒绝。
	ReasonAccountRefused = "plugin_account_refused"
)

// installRefusals 是 server 装不了一个插件、重发同一个请求也不会好的原因。
var installRefusals = []string{
	ReasonServerSourceRefused, ReasonServerSourceUnavailable, ReasonServerSourceTooLarge,
	ReasonCatalogChecksumMismatch, pluginrpc.ReasonAppInvalidManifest, ReasonPluginPreviewStale, ReasonPluginStorageFull,
}

var (
	ErrPluginNotFound          = pluginrpc.ErrPluginNotFound
	ErrPluginKeyExists         = &pluginrpc.Error{Code: -32110, Reason: ReasonPluginKeyExists, Message: "plugin key already exists"}
	ErrOfficialSourceProtected = &pluginrpc.Error{Code: -32111, Reason: ReasonOfficialSourceLocked, Message: "official source cannot be deleted"}
	ErrDevicePlacementRequired = &pluginrpc.Error{Code: -32112, Reason: ReasonDevicePlacementReq, Message: "plugin requires fixed device placement"}
	ErrPageCallMismatch        = &pluginrpc.Error{Code: -32113, Reason: ReasonPageCallMismatch, Message: "plugin page call does not match stored page"}
	ErrAppInstallUnsupported   = &pluginrpc.Error{Code: -32114, Reason: ReasonAppInstallUnsupported, Message: "app installation is not wired on this host"}
	ErrSourceDirNotFound       = &pluginrpc.Error{Code: -32115, Reason: ReasonSourceDirNotFound, Message: "source directory does not exist"}
	ErrSourceManifestMissing   = &pluginrpc.Error{Code: -32116, Reason: ReasonSourceManifestMissing, Message: "source does not contain plugin.json"}
	ErrSourceInvalid           = &pluginrpc.Error{Code: -32117, Reason: ReasonSourceInvalid, Message: "source url or path is invalid"}
	ErrDeviceOffline           = &pluginrpc.Error{Code: pluginrpc.CodePluginUnavailable, Reason: ReasonPluginOffline, Message: "target device is offline"}

	// ErrAccountServerUnreachable 账号 server 连不上：登录时带界面的插件要经它安装、更新和启用。
	ErrAccountServerUnreachable = &pluginrpc.Error{Code: -32118, Reason: ReasonAccountServerUnreachable, Message: "account server is unreachable"}
	// ErrAccountVersionMismatch 桌面端与 server 的同步契约版本不同，请求被拒。
	ErrAccountVersionMismatch = &pluginrpc.Error{Code: -32119, Reason: ReasonAccountVersionMismatch, Message: "app and account server versions do not match"}
	// ErrAccountChanged 操作期间登录状态变了，结果没有落到本机。
	ErrAccountChanged = &pluginrpc.Error{Code: -32120, Reason: ReasonAccountChanged, Message: "the signed-in account changed"}
	// ErrServerSourceRefused server 不接受这个来源地址：不是不含账号信息的公网 HTTPS。
	ErrServerSourceRefused = &pluginrpc.Error{Code: -32121, Reason: ReasonServerSourceRefused, Message: "account server refuses this source address"}
	// ErrServerSourceUnavailable server 取不到来源：连不上、要凭据或没有这个版本。
	ErrServerSourceUnavailable = &pluginrpc.Error{Code: -32122, Reason: ReasonServerSourceUnavailable, Message: "account server cannot read this source"}
	ErrServerSourceTooLarge    = &pluginrpc.Error{Code: -32123, Reason: ReasonServerSourceTooLarge, Message: "plugin source is too large"}
	// ErrPluginPreviewStale 来源已经不是预览时的内容，什么都没有装。
	ErrPluginPreviewStale = &pluginrpc.Error{Code: -32124, Reason: ReasonPluginPreviewStale, Message: "plugin source changed since the preview"}
	ErrPluginStorageFull  = &pluginrpc.Error{Code: -32125, Reason: ReasonPluginStorageFull, Message: "account plugin UI storage is full"}
)

// ClaimConflictError 在安装、启用或更新带界面的插件撞上已启用的占用者时返回；
// 确认替换前不修改任何插件状态。LocalOverride=true 表示本地目录插件仅在本机覆盖，不停用原插件。
type ClaimConflictError struct {
	Conflicts     []PluginClaimConflictView `json:"conflicts"`
	LocalOverride bool                      `json:"localOverride,omitempty"`
}

func (e *ClaimConflictError) Error() string {
	if e == nil {
		return ReasonClaimConflict
	}
	names := make([]string, 0, len(e.Conflicts))
	for _, c := range e.Conflicts {
		if c.Name != "" {
			names = append(names, c.Name)
		}
	}
	return fmt.Sprintf("%s: collides with %s", ReasonClaimConflict, strings.Join(names, ", "))
}

func (e *ClaimConflictError) ReasonCode() string { return ReasonClaimConflict }

// UpdateConfirmRequiredError 在新版本扩大权限、工具、命令、域名或回调能力时返回，
// 调用方展示差异并由用户确认后，携带 ConfirmToken 再次调用 UpdatePlugin 即可放行。
type UpdateConfirmRequiredError struct {
	Version      string                   `json:"version"`
	Commit       string                   `json:"commit,omitempty"`
	ConfirmToken string                   `json:"confirmToken"`
	Changes      []PluginUpdateDiffChange `json:"changes"`
}

func (e *UpdateConfirmRequiredError) Error() string {
	if e == nil {
		return ReasonUpdateConfirmRequired
	}
	return fmt.Sprintf("%s: version %s requires confirmation (token=%s)", ReasonUpdateConfirmRequired, e.Version, e.ConfirmToken)
}

func (e *UpdateConfirmRequiredError) ReasonCode() string { return ReasonUpdateConfirmRequired }

// ReasonCodeOf 从任意错误提取稳定的机器可读原因码（优先 pluginrpc / 服务层哨兵错误），
// 确保送往界面的状态与错误永不只有裸英文文本。
func ReasonCodeOf(err error) string {
	if err == nil {
		return ""
	}
	var confirmErr *UpdateConfirmRequiredError
	if errors.As(err, &confirmErr) {
		return ReasonUpdateConfirmRequired
	}
	var conflictErr *ClaimConflictError
	if errors.As(err, &conflictErr) {
		return ReasonClaimConflict
	}
	if r := pluginrpc.ReasonOf(err); r != "" {
		return r
	}
	var missingRT pluginstore.ErrMissingRuntime
	var specErr *pluginspec.SpecError
	switch {
	case errors.Is(err, pluginhost.ErrNotFound):
		return pluginrpc.ReasonPluginNotFound
	case errors.Is(err, pluginhost.ErrUnavailable):
		return pluginrpc.ReasonPluginUnavailable
	case errors.Is(err, pluginhost.ErrToolNotFound):
		return pluginrpc.ReasonPluginToolNotFound
	case errors.Is(err, pluginhost.ErrOAuthStateInvalid),
		errors.Is(err, pluginhost.ErrOAuthDenied),
		errors.Is(err, pluginhost.ErrOAuthNoRegistration),
		errors.Is(err, pluginhost.ErrOAuthInsecureURL),
		errors.Is(err, pluginhost.ErrOAuthNotSupported):
		return pluginrpc.ReasonPluginOAuthFailed
	case errors.Is(err, supervise.ErrCommandNotFound), errors.As(err, &missingRT):
		return ReasonPluginMissingRuntime
	case errors.Is(err, pluginstore.ErrInvalidSource):
		return ReasonCatalogInvalidSource
	case errors.Is(err, pluginstore.ErrGitFailed):
		return ReasonPluginDownloadFailed
	case errors.Is(err, pluginstore.ErrChecksumMismatch):
		return ReasonCatalogChecksumMismatch
	case errors.As(err, &specErr):
		return pluginrpc.ReasonAppInvalidManifest
	default:
		return ReasonPluginFailed
	}
}

// addSourceError 给用户手填来源（git / 本地目录）的取回失败标上具体原因：取回层对缺目录、
// 缺清单只返回系统的 not exist 错误，分不清是哪一个；地址或子目录不对时返回的又是市场来源的错误。
func addSourceError(src pluginstore.Source, err error) error {
	if src.Type == pluginstore.SourceTypeDirectory && src.Path != "" {
		info, serr := os.Stat(src.Path)
		if errors.Is(serr, fs.ErrNotExist) || (serr == nil && !info.IsDir()) {
			return ErrSourceDirNotFound.WithMessage(err.Error())
		}
	}
	var pathErr *fs.PathError
	if errors.Is(err, fs.ErrNotExist) && errors.As(err, &pathErr) && filepath.Base(pathErr.Path) == "plugin.json" {
		return ErrSourceManifestMissing.WithMessage(err.Error())
	}
	if errors.Is(err, pluginstore.ErrInvalidSource) {
		return ErrSourceInvalid.WithMessage(err.Error())
	}
	return err
}

// ReasonCodeForStatus 根据插件在单台设备上的状态与诊断原文推导出稳定 reasonCode 与缺失命令名。
// 任何非 ready 的异常或受阻状态都必须携带稳定 reasonCode，前端不再依赖英文子串反猜。
func ReasonCodeForStatus(state, reason string, online bool) (reasonCode string, missingCommand string) {
	if !online {
		return ReasonPluginOffline, ""
	}
	r := strings.TrimSpace(reason)
	lower := strings.ToLower(r)

	switch state {
	case string(pluginhost.StateReady):
		// 旧版继续运行、但新版更新失败时仍处于 ready 并附带失败诊断原因。
		if r == "" {
			return "", ""
		}
		switch {
		case strings.Contains(lower, "missing runtime") || strings.Contains(lower, "executable file not found") || strings.Contains(lower, "command not found"):
			return ReasonPluginMissingRuntime, extractMissingCommand(r)
		case strings.Contains(lower, "checksum") || strings.Contains(lower, "sha256"):
			return ReasonCatalogChecksumMismatch, ""
		case strings.Contains(lower, "manifest") || strings.Contains(lower, "plugin.json"):
			return pluginrpc.ReasonAppInvalidManifest, ""
		default:
			return ReasonPluginDownloadFailed, ""
		}
	case string(pluginhost.StateNeedsConfig):
		return ReasonPluginNeedsConfig, ""
	case string(pluginhost.StateNeedsLogin):
		if strings.Contains(lower, "oauth") || strings.Contains(lower, "denied") || strings.Contains(lower, "expired") {
			return pluginrpc.ReasonPluginOAuthFailed, ""
		}
		return ReasonPluginNeedsLogin, ""
	case string(pluginhost.StateMissingRuntime):
		return ReasonPluginMissingRuntime, extractMissingCommand(r)
	case string(pluginhost.StateStopped):
		if lower == "starting" {
			return ReasonPluginStarting, ""
		}
		return ReasonPluginStopped, ""
	case string(pluginhost.StateFailed):
		switch {
		case strings.Contains(lower, "missing runtime") || strings.Contains(lower, "executable file not found") || strings.Contains(lower, "command not found"):
			return ReasonPluginMissingRuntime, extractMissingCommand(r)
		case strings.Contains(lower, "oauth"):
			return pluginrpc.ReasonPluginOAuthFailed, ""
		case strings.Contains(lower, "checksum") || strings.Contains(lower, "sha256"):
			return ReasonCatalogChecksumMismatch, ""
		case strings.Contains(lower, "manifest") || strings.Contains(lower, "plugin.json"):
			return pluginrpc.ReasonAppInvalidManifest, ""
		case strings.Contains(lower, "unavailable"):
			return pluginrpc.ReasonPluginUnavailable, ""
		default:
			return ReasonPluginFailed, ""
		}
	default:
		if r != "" {
			return ReasonPluginFailed, ""
		}
		return "", ""
	}
}

func extractMissingCommand(reason string) string {
	for _, prefix := range []string{"missing runtime:", "command not found:"} {
		if idx := strings.Index(strings.ToLower(reason), prefix); idx >= 0 {
			rest := strings.TrimSpace(reason[idx+len(prefix):])
			if fields := strings.Fields(rest); len(fields) > 0 {
				return strings.Trim(fields[0], `"'`)
			}
		}
	}
	// Go exec.LookPath 常见形如 `exec: "node": executable file not found in $PATH`
	if idx := strings.Index(reason, `exec: "`); idx >= 0 {
		rest := reason[idx+len(`exec: "`):]
		if end := strings.IndexByte(rest, '"'); end > 0 {
			return rest[:end]
		}
	}
	return ""
}
