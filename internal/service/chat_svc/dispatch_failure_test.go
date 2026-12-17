package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// 自动化把派发失败的原因原样写进运行记录，用户读的就是这一段：按当前语言渲染，不出现命令行
// 写法（--device / --permission-mode），也不出现原始设备指纹。agrctl 那份措辞不变，仍读错误
// 自己的 Error()。

// Given 参与派发的每台设备都不通过 When 取原因 Then 一句表头加每台设备一行「设备名：原因」，
// 本机写「本机」，没名字的设备写「未命名设备」而不是指纹。
func TestDispatchFailureText_NowhereToRunListsEveryDeviceWithItsReason(t *testing.T) {
	err := &CtlNowhereToRunError{AgentName: "审查员", Devices: []CtlDevice{
		{Name: CtlLocalDevice, IsSelf: true, Fingerprint: "sha256:self",
			Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonRuntimeMissing), Runtime: "codex"}},
		{Name: "build-box", Fingerprint: "sha256:box",
			Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonOffline)}},
		{Name: "sha256:anon", Fingerprint: "sha256:anon",
			Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonNotPaired)}},
		{Name: "ok-box", Fingerprint: "sha256:ok", Eligible: true},
	}}

	zh := DispatchFailureText(context.Background(), err)
	assert.Equal(t, "现在没有能跑这名 Agent 的设备\n本机：没装 Codex\nbuild-box：离线\n未命名设备：这台电脑未配对它", zh)
	assert.NotContains(t, zh, "sha256:", "给用户看的文案里不出现指纹")
	assert.NotContains(t, zh, "--")

	en := DispatchFailureText(i18n.WithLanguage(context.Background(), "en"), err)
	assert.Contains(t, en, "No device can run this agent right now")
	assert.Contains(t, en, "build-box: Offline")
	assert.Contains(t, en, "Unnamed device: This computer isn't paired with it")
	assert.NotContains(t, en, "sha256:")
}

// Given 点名的设备不通过（这里是没有项目的路径）When 取原因 Then 表头加一行设备名与原因。
func TestDispatchFailureText_ChosenDeviceNotEligible(t *testing.T) {
	err := &CtlDeviceNotEligibleError{AgentName: "审查员", Device: CtlDevice{
		Name: "build-box", Fingerprint: "sha256:box",
		Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonNoProjectPath), Project: "agentre"},
	}}

	zh := DispatchFailureText(context.Background(), err)
	assert.Equal(t, "选定的会话设备现在跑不了这名 Agent\nbuild-box：没有 agentre 的路径", zh)
	assert.NotContains(t, zh, "--")
	assert.NotContains(t, zh, "sha256:")

	en := DispatchFailureText(i18n.WithLanguage(context.Background(), "en"), err)
	assert.Contains(t, en, "build-box: No path for agentre")
}

// Given 点名的设备已经不在了 When 取原因 Then 一句「选定的会话设备已不存在」：那条记录上留的
// 可能就是个指纹，不能回显。
func TestDispatchFailureText_ChosenDeviceGone(t *testing.T) {
	err := &CtlDeviceUnknownError{AgentName: "审查员", Ref: "sha256:gone",
		Options: []string{"build-box", CtlLocalDevice}}

	zh := DispatchFailureText(context.Background(), err)
	assert.Equal(t, "这条自动化选定的会话设备已不存在", zh)
	assert.NotContains(t, zh, "sha256:")
}

// Given 引擎配置被删了 When 取原因 Then 就是那句本地化的「引擎配置不存在」，不套命令行措辞。
func TestDispatchFailureText_EngineProfileGone(t *testing.T) {
	ctx := i18n.WithLanguage(context.Background(), "en")
	err := &CtlDispatchError{Step: CtlDispatchStepPlan, Err: i18n.NewError(ctx, code.EngineProfileNotFound)}

	assert.Equal(t, i18n.T(ctx, code.EngineProfileNotFound),
		DispatchFailureText(ctx, err))
}

// Given 自动化选定的模型 / 权限模式目标后端不支持 When 取原因 Then 各一句本地化的话，带上那个
// 值，但不带 --model / --permission-mode 这种命令行写法、也不带候选清单。
func TestDispatchFailureText_UnsupportedOverrides(t *testing.T) {
	model := &CtlDispatchError{Step: CtlDispatchStepOverrides, Err: &CtlOverrideError{
		Flag: "model", Value: "anthropic/gpt-x", Options: []string{"sonnet", "opus"},
	}}
	zh := DispatchFailureText(context.Background(), model)
	assert.Equal(t, "这条自动化选的模型不受目标后端支持：anthropic/gpt-x", zh)
	assert.NotContains(t, zh, "--")
	assert.NotContains(t, zh, "one of")

	mode := &CtlDispatchError{Step: CtlDispatchStepOverrides, Err: &CtlOverrideError{
		Flag: "permission-mode", Value: "acceptEdits",
	}}
	en := DispatchFailureText(i18n.WithLanguage(context.Background(), "en"), mode)
	assert.Equal(t, "The target backend does not support the permission mode this automation selects: acceptEdits", en)
	assert.NotContains(t, en, "--")
}

// Given 这一轮起不来 When 取原因 Then 一句本地化的表头加原始原因（原始原因可能来自 agent CLI，
// 不能被吞掉）。
func TestDispatchFailureText_StartTurnFailed(t *testing.T) {
	err := &CtlDispatchError{Step: CtlDispatchStepStartTurn, Err: errors.New("connection reset by peer")}

	zh := DispatchFailureText(context.Background(), err)
	assert.Equal(t, "这次运行的会话起不来：connection reset by peer", zh)
	assert.NotContains(t, zh, "--")
}

// Given 没被覆盖的错误 When 取原因 Then 原样交回它自己的文本（多数是 i18n 错误，已经是本地化
// 文案）。
func TestDispatchFailureText_PassesThroughOtherErrors(t *testing.T) {
	err := errors.New("database is locked")
	assert.Equal(t, "database is locked", DispatchFailureText(context.Background(), err))
}

// Given 一句要写进运行记录的原因 When 包成错误 Then Error() 是那句话，Unwrap 保留原始错误
// （宿主仍能按类型分流）。
func TestDispatchFailure_KeepsTheCauseUnwrappable(t *testing.T) {
	cause := &CtlDeviceUnknownError{AgentName: "审查员", Ref: "sha256:gone"}

	wrapped := DispatchFailure(context.Background(), cause)
	require.Error(t, wrapped)
	assert.Equal(t, "这条自动化选定的会话设备已不存在", wrapped.Error())
	assert.ErrorIs(t, wrapped, cause)

	var unknown *CtlDeviceUnknownError
	assert.ErrorAs(t, wrapped, &unknown)
}

// Given 已经是本地化文案的错误 When 包一层 Then 原样交回，不多一个包装。
func TestDispatchFailure_ReturnsLocalisedErrorsAsIs(t *testing.T) {
	cause := i18n.NewError(context.Background(), code.AutomationAgentNotFound)
	assert.Equal(t, cause, DispatchFailure(context.Background(), cause))
}
