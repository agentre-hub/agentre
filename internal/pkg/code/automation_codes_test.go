package code

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
)

// 新增的自动化错误码必须中英文都有可读文案：缺一条时 i18n.T 返回空串，用户只会
// 看到一句没有内容的报错。
func TestAutomationCodesHaveBothLanguages(t *testing.T) {
	codes := map[string]int{
		"AutomationNotFound":           AutomationNotFound,
		"AutomationNameRequired":       AutomationNameRequired,
		"AutomationNameDuplicated":     AutomationNameDuplicated,
		"AutomationAgentRequired":      AutomationAgentRequired,
		"AutomationPromptRequired":     AutomationPromptRequired,
		"AutomationInvalidSchedule":    AutomationInvalidSchedule,
		"AutomationInvalidTimezone":    AutomationInvalidTimezone,
		"AutomationInvalidInterpreter": AutomationInvalidInterpreter,
		"AutomationScriptRequired":     AutomationScriptRequired,
		"AutomationInvalidEnv":         AutomationInvalidEnv,
		"AutomationInvalidState":       AutomationInvalidState,
		"AutomationAgentNotFound":      AutomationAgentNotFound,
		"AutomationLoginRequired":      AutomationLoginRequired,

		"AutomationExecutionDeviceInvalid":   AutomationExecutionDeviceInvalid,
		"AutomationDryRunNotExecutionDevice": AutomationDryRunNotExecutionDevice,
		"AutomationScriptTimedOut":           AutomationScriptTimedOut,
		"AutomationScriptExitNonZero":        AutomationScriptExitNonZero,
		"AutomationScriptBadOutput":          AutomationScriptBadOutput,
		"AutomationOutputTruncated":          AutomationOutputTruncated,
		"AutomationScriptStartFailed":        AutomationScriptStartFailed,
		"AutomationWebhookItemTitle":         AutomationWebhookItemTitle,
		"AutomationRemoteItemTitle":          AutomationRemoteItemTitle,
		"AutomationNotExecutionDevice":       AutomationNotExecutionDevice,
		"AutomationSessionGone":              AutomationSessionGone,
		"AutomationSkippedRunning":           AutomationSkippedRunning,
		"AutomationSkippedQueued":            AutomationSkippedQueued,
		"AutomationScriptStderrTail":         AutomationScriptStderrTail,
		"AutomationScriptStdoutTail":         AutomationScriptStdoutTail,

		"AutomationDispatchNoDevice":                  AutomationDispatchNoDevice,
		"AutomationDispatchDeviceUnavailable":         AutomationDispatchDeviceUnavailable,
		"AutomationDispatchDeviceGone":                AutomationDispatchDeviceGone,
		"AutomationDispatchDeviceUnnamed":             AutomationDispatchDeviceUnnamed,
		"AutomationDispatchModelUnsupported":          AutomationDispatchModelUnsupported,
		"AutomationDispatchPermissionModeUnsupported": AutomationDispatchPermissionModeUnsupported,
		"AutomationDispatchStartTurnFailed":           AutomationDispatchStartTurnFailed,

		"AutomationNotSynced":      AutomationNotSynced,
		"AutomationServerRejected": AutomationServerRejected,
		"AutomationServerRefused":  AutomationServerRefused,
		"AutomationQueueFull":      AutomationQueueFull,
	}
	zh := i18n.WithLanguage(context.Background(), "zh-cn")
	en := i18n.WithLanguage(context.Background(), "en")
	for name, c := range codes {
		if got := i18n.T(zh, c); got == "" {
			t.Errorf("%s has no zh-cn message", name)
		}
		if got := i18n.T(en, c); got == "" {
			t.Errorf("%s has no en message", name)
		}
	}
}
