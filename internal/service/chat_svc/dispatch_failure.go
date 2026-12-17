package chat_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// 本文件是「开新会话并起一轮」失败原因**给用户看**的那份。自动化把原因原样写进运行记录，
// 用户读的就是它：所以按 ctx 的语言渲染，且不出现命令行写法（--device / --permission-mode）
// 与原始设备指纹。agrctl 那边不变，仍读错误自己的 Error()（命令行措辞）；两条路共享原因码
// 与措辞（reasonText / code.DispatchDeviceReasonLine），各只负责自己那份外壳。

// DispatchFailure 把一次派发失败换成给用户看的原因：Error() 是那句话，Unwrap 保留原始错误
// （宿主仍可按类型分流）。原因本来就是本地化文案时原样交回，不多包一层。
func DispatchFailure(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	text := DispatchFailureText(ctx, err)
	if text == "" || text == err.Error() {
		return err
	}
	return &dispatchFailureError{text: text, err: err}
}

type dispatchFailureError struct {
	text string
	err  error
}

func (e *dispatchFailureError) Error() string { return e.text }

// Unwrap 让调用方照常按原始错误类型分流。
func (e *dispatchFailureError) Unwrap() error { return e.err }

// DispatchFailureText 渲染给用户看的派发失败原因。没覆盖到的错误原样交回它自己的文本：多数
// 是 i18n 错误（已经是本地化文案），少数是系统错误原文，那也比一句「未知错误」有用。
func DispatchFailureText(ctx context.Context, err error) string {
	var (
		nowhere  *CtlNowhereToRunError
		notElig  *CtlDeviceNotEligibleError
		unknown  *CtlDeviceUnknownError
		override *CtlOverrideError
		step     *CtlDispatchError
	)
	switch {
	case errors.As(err, &nowhere):
		return nowhereToRunText(ctx, nowhere)
	case errors.As(err, &notElig):
		return i18n.T(ctx, code.AutomationDispatchDeviceUnavailable) + "\n" +
			dispatchDeviceReasonLine(ctx, notElig.Device)
	case errors.As(err, &unknown):
		// 记录上留的可能是指纹，不能回显：说清楚是哪件事就够了。
		return i18n.T(ctx, code.AutomationDispatchDeviceGone)
	case errors.As(err, &override):
		return dispatchOverrideText(ctx, override)
	case errors.As(err, &step):
		if step.Step == CtlDispatchStepStartTurn {
			return i18n.T(ctx, code.AutomationDispatchStartTurnFailed, step.Err.Error())
		}
	}
	return err.Error()
}

// nowhereToRunText 是「无处可跑」：一句表头，每台没通过的设备一行「设备名：原因」。
func nowhereToRunText(ctx context.Context, e *CtlNowhereToRunError) string {
	lines := make([]string, 0, len(e.Devices)+1)
	lines = append(lines, i18n.T(ctx, code.AutomationDispatchNoDevice))
	for _, d := range e.Devices {
		if d.Eligible {
			continue
		}
		lines = append(lines, dispatchDeviceReasonLine(ctx, d))
	}
	return strings.Join(lines, "\n")
}

// dispatchDeviceReasonLine 与桌面端「无处可跑」的报错同一份措辞。
func dispatchDeviceReasonLine(ctx context.Context, d CtlDevice) string {
	return i18n.T(ctx, code.DispatchDeviceReasonLine, dispatchDeviceLabel(ctx, d), reasonText(ctx, d.Reason))
}

// dispatchDeviceLabel 是给用户看的设备名：有账号名就用账号名；本机没有名字时写「本机」；其余
// 没有名字的写「未命名设备」——方案里的兜底名可能就是指纹，绝不能原样落到用户面前。
func dispatchDeviceLabel(ctx context.Context, d CtlDevice) string {
	name := strings.TrimSpace(d.Name)
	switch {
	case d.IsSelf && (name == "" || name == CtlLocalDevice):
		return i18n.T(ctx, code.ChatExecTargetDeviceLocal)
	case name == "" || name == string(d.Fingerprint):
		return i18n.T(ctx, code.AutomationDispatchDeviceUnnamed)
	default:
		return name
	}
}

// dispatchOverrideText 是自动化选定的会话覆盖不被目标后端支持：它只有模型与权限模式两个覆盖，
// 各一句（其余覆盖值仍走命令行那份原文）。
func dispatchOverrideText(ctx context.Context, e *CtlOverrideError) string {
	switch e.Flag {
	case "model":
		return i18n.T(ctx, code.AutomationDispatchModelUnsupported, e.Value)
	case "permission-mode":
		return i18n.T(ctx, code.AutomationDispatchPermissionModeUnsupported, e.Value)
	default:
		return e.Error()
	}
}
