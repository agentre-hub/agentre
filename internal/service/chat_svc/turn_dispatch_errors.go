package chat_svc

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// NoEligibleDeviceError 是新会话第一轮「无处可跑」（spec「会话 › 无处可跑」）：派发对参与的
// 每一台设备都给出了不通过的原因，这一轮不发出。Devices 按派发顺序带着每台设备的结果与
// 原因码，供调用方结构化消费；Error() 是同一份信息渲染成的文本（表头 + 每台设备一行
// 「设备名：原因」，原因按码与参数译成当前语言），是 Wails 边界唯一透给前端的通道。
type NoEligibleDeviceError struct {
	httpErr *httputils.Error
	text    string
	Devices []*dispatch_svc.DeviceResult
}

func (e *NoEligibleDeviceError) Error() string { return e.text }

// As 让调用方照常按 *httputils.Error 取错误码（code.DispatchNoEligibleDevice）。
func (e *NoEligibleDeviceError) As(target any) bool {
	if p, ok := target.(**httputils.Error); ok {
		*p = e.httpErr
		return true
	}
	return false
}

// newNoEligibleDeviceError 把派发方案渲染成那一段文本。整段在构造时按调用方 ctx 的语言
// 渲染好：Error() 没有 ctx。
func newNoEligibleDeviceError(ctx context.Context, plan *dispatch_svc.Plan) *NoEligibleDeviceError {
	var devices []*dispatch_svc.DeviceResult
	if plan != nil {
		devices = plan.Devices
	}
	headline := i18n.T(ctx, code.DispatchNoEligibleDevice)
	lines := make([]string, 0, len(devices)+1)
	lines = append(lines, headline)
	for _, d := range devices {
		if d == nil || d.Eligible {
			continue
		}
		lines = append(lines, i18n.T(ctx, code.DispatchDeviceReasonLine, deviceLabel(ctx, d), reasonText(ctx, d.Reason)))
	}
	return &NoEligibleDeviceError{
		httpErr: &httputils.Error{Status: http.StatusBadRequest, Code: code.DispatchNoEligibleDevice, Msg: headline},
		text:    strings.Join(lines, "\n"),
		Devices: devices,
	}
}

// providerBlockedError 把共享的供应商原因渲染成这一轮的错误：用户看到的与派发同一句
// 话（找不到供应商 / 已停用 / 连不到这台设备），不是笼统的「不能对话」。
func providerBlockedError(ctx context.Context, reason dispatch.Reason) error {
	view := reason.View()
	return &httputils.Error{Status: http.StatusBadRequest, Code: code.ChatAgentNotChattable, Msg: reasonText(ctx, &view)}
}

// deviceLabel 设备的显示名：有名字用名字；本机没有账号名时写「本机」；都没有时用指纹。
func deviceLabel(ctx context.Context, d *dispatch_svc.DeviceResult) string {
	if name := strings.TrimSpace(d.Name); name != "" {
		return name
	}
	if d.IsSelf {
		return i18n.T(ctx, code.ChatExecTargetDeviceLocal)
	}
	return string(d.Fingerprint)
}

// reasonText 把一台设备没通过的原因译成一句话（码 → code.DispatchReason*，参数按码填）。
// 运行时写产品名（Claude Code / Codex…），不写内部类型串。
func reasonText(ctx context.Context, r *dispatch_svc.ReasonView) string {
	if r == nil {
		return i18n.T(ctx, code.DispatchReasonUnknown)
	}
	runtime := engine_profile_entity.DefaultEngineProfileName(r.Runtime)
	switch dispatch.ReasonCode(r.Code) {
	case dispatch.ReasonOffline:
		if r.LastSeen > 0 {
			return i18n.T(ctx, code.DispatchReasonOffline, time.UnixMilli(r.LastSeen).Local().Format("2006-01-02 15:04"))
		}
		return i18n.T(ctx, code.DispatchReasonOfflineNever)
	case dispatch.ReasonAppNotRunning:
		return i18n.T(ctx, code.DispatchReasonAppNotRunning)
	case dispatch.ReasonNotPaired:
		return i18n.T(ctx, code.DispatchReasonNotPaired)
	case dispatch.ReasonLabelMissing:
		return i18n.T(ctx, code.DispatchReasonLabelMissing, strings.Join(r.Labels, ", "))
	case dispatch.ReasonNotInDevices:
		return i18n.T(ctx, code.DispatchReasonNotInDevices)
	case dispatch.ReasonRuntimeDesktopOnly:
		return i18n.T(ctx, code.DispatchReasonRuntimeDesktopOnly, runtime)
	case dispatch.ReasonRuntimeMissing:
		return i18n.T(ctx, code.DispatchReasonRuntimeMissing, runtime)
	case dispatch.ReasonRuntimeTooOld:
		return i18n.T(ctx, code.DispatchReasonRuntimeTooOld, runtime)
	case dispatch.ReasonNotLoggedIn:
		return i18n.T(ctx, code.DispatchReasonNotLoggedIn, runtime)
	case dispatch.ReasonProviderNotFound:
		return i18n.T(ctx, code.DispatchReasonProviderNotFound, r.Provider)
	case dispatch.ReasonProviderDisabled:
		return i18n.T(ctx, code.DispatchReasonProviderDisabled, r.Provider)
	case dispatch.ReasonProviderUnreachable:
		return i18n.T(ctx, code.DispatchReasonProviderUnreachable, r.Provider)
	case dispatch.ReasonNoCredential:
		return i18n.T(ctx, code.DispatchReasonEngineKeyMissing, r.Engine)
	case dispatch.ReasonNoProjectPath:
		return i18n.T(ctx, code.DispatchReasonNoProjectPath, r.Project)
	default:
		return i18n.T(ctx, code.DispatchReasonUnknown)
	}
}
