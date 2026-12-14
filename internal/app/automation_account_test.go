package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// fakeAutomationAccount 只实现账号侧的几个 Wails 绑定目标；其余方法由嵌入的接口兜着。
type fakeAutomationAccount struct {
	automation_svc.AutomationSvc
	devices []*automation_svc.AutomationExecutionDevice
	hook    *automation_svc.AutomationWebhook
	secret  string
	calls   []string
}

func (f *fakeAutomationAccount) ListExecDevices(context.Context) ([]*automation_svc.AutomationExecutionDevice, error) {
	f.calls = append(f.calls, "devices")
	return f.devices, nil
}

func (f *fakeAutomationAccount) GetWebhook(context.Context, int64) (*automation_svc.AutomationWebhook, error) {
	f.calls = append(f.calls, "get")
	return f.hook, nil
}

func (f *fakeAutomationAccount) RotateWebhook(context.Context, int64) (*automation_svc.AutomationWebhook, error) {
	f.calls = append(f.calls, "rotate")
	return f.hook, nil
}

func (f *fakeAutomationAccount) SetWebhookSecret(_ context.Context, _ int64, secret string) (*automation_svc.AutomationWebhook, error) {
	f.calls = append(f.calls, "secret")
	f.secret = secret
	return f.hook, nil
}

func installAutomationAccount(t *testing.T) *fakeAutomationAccount {
	t.Helper()
	prev := automation_svc.Automation()
	fake := &fakeAutomationAccount{hook: &automation_svc.AutomationWebhook{URL: "https://example/hook/t", HasSecret: true}}
	automation_svc.SetDefault(fake)
	t.Cleanup(func() { automation_svc.SetDefault(prev) })
	return fake
}

// Given 未登录 When 看执行设备 Then 交回 nil（界面按 null 不显示该字段）。
func TestListAutomationExecDevices_GivenLoggedOut_ThenNull(t *testing.T) {
	installAutomationAccount(t)
	a := &App{ctx: context.Background()}

	devices, err := a.ListAutomationExecDevices()
	require.NoError(t, err)
	assert.Nil(t, devices)
}

// Given 账号里有多台桌面端 When 看执行设备 Then 原样交给界面（含在线与本机标记）。
func TestListAutomationExecDevices_GivenDevices_ThenListed(t *testing.T) {
	fake := installAutomationAccount(t)
	fake.devices = []*automation_svc.AutomationExecutionDevice{
		{Fingerprint: "sha256:self", Name: "本机 Mac", Online: true, IsCurrent: true},
		{Fingerprint: "sha256:box", Name: "build-box"},
	}
	a := &App{ctx: context.Background()}

	devices, err := a.ListAutomationExecDevices()
	require.NoError(t, err)
	require.Len(t, devices, 2)
	assert.True(t, devices[0].IsCurrent)
	assert.Equal(t, "build-box", devices[1].Name)
}

// Given 已登录且自动化已同步 When 查看 / 重新生成 / 设置签名密钥 Then 三个绑定各自转给服务层，
// 密钥只往服务层传、不回给界面。
func TestAutomationWebhookBindings_ThenForwardToTheService(t *testing.T) {
	fake := installAutomationAccount(t)
	a := &App{ctx: context.Background()}

	hook, err := a.GetAutomationWebhook(7)
	require.NoError(t, err)
	assert.Equal(t, "https://example/hook/t", hook.URL)
	assert.True(t, hook.HasSecret)
	hook, err = a.RotateAutomationWebhook(7)
	require.NoError(t, err)
	assert.Equal(t, "https://example/hook/t", hook.URL)
	hook, err = a.SetAutomationWebhookSecret(7, "s3cret")
	require.NoError(t, err)
	assert.Equal(t, "https://example/hook/t", hook.URL)
	assert.Equal(t, "s3cret", fake.secret)
	assert.Equal(t, []string{"get", "rotate", "secret"}, fake.calls)
}
