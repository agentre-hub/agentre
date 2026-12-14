package desktop

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// fakeAccountClient 是 server_svc.AutomationClient 的替身：只记下调用与交回预设结果。
type fakeAccountClient struct {
	server_svc.AutomationClient
	err    error
	claim  *syncwire.AutomationInboxClaim
	result *syncwire.AutomationRunsResult
	run    *syncwire.AutomationRunResult
	hook   *syncwire.AutomationWebhook
	runs   []syncwire.AutomationRunReport
	acked  []string
}

func (f *fakeAccountClient) ClaimAutomationInbox(context.Context, int) (*syncwire.AutomationInboxClaim, error) {
	return f.claim, f.err
}
func (f *fakeAccountClient) AckAutomationInbox(_ context.Context, ids []string) error {
	f.acked = append(f.acked, ids...)
	return f.err
}
func (f *fakeAccountClient) ReportAutomationRuns(_ context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	f.runs = append(f.runs, runs...)
	return f.result, f.err
}
func (f *fakeAccountClient) ListAutomationRuns(context.Context, string, int) ([]syncwire.AutomationRunReport, error) {
	return f.runs, f.err
}
func (f *fakeAccountClient) ListAutomationLastRuns(context.Context) ([]syncwire.AutomationLastRun, error) {
	return []syncwire.AutomationLastRun{{AutomationSyncID: "01AUTO", Status: "completed", FiredAt: 1}}, f.err
}
func (f *fakeAccountClient) RequestAutomationRun(context.Context, string) (*syncwire.AutomationRunResult, error) {
	return f.run, f.err
}
func (f *fakeAccountClient) OpenAutomationWebhook(context.Context, string) (*syncwire.AutomationWebhook, error) {
	return f.hook, f.err
}
func (f *fakeAccountClient) RotateAutomationWebhook(context.Context, string) (*syncwire.AutomationWebhook, error) {
	return f.hook, f.err
}
func (f *fakeAccountClient) SetAutomationWebhookSecret(context.Context, string, string) (*syncwire.AutomationWebhook, error) {
	return f.hook, f.err
}

func installAutomationClient(t *testing.T, client server_svc.AutomationClient) {
	t.Helper()
	prev := automationClientOf
	automationClientOf = func() server_svc.AutomationClient { return client }
	t.Cleanup(func() { automationClientOf = prev })
}

// Given server 说本机没登录 When 账号侧端口被调用 Then 一律翻成 ErrAccountRequired：
// 调度器据此安静退出，本机的定时 / 手动 / 数据源照常工作。
func TestAccountPorts_GivenNotLoggedIn_ThenAccountRequired(t *testing.T) {
	installAutomationClient(t, &fakeAccountClient{err: server_svc.ErrNotLoggedIn})
	ctx := t.Context()

	_, err := Inbox{}.Claim(ctx, 10)
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
	assert.ErrorIs(t, Inbox{}.Ack(ctx, []string{"e1"}), automation_svc.ErrAccountRequired)
	_, err = RunReporter{}.Report(ctx, []syncwire.AutomationRunReport{{RunUID: "r1"}})
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
	_, err = RunReporter{}.ListRuns(ctx, "01AUTO", 10)
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
	_, err = RunReporter{}.ListLastRuns(ctx)
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
	_, err = RemoteAutomations{}.RequestRun(ctx, "01AUTO")
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
	_, err = RemoteAutomations{}.OpenWebhook(ctx, "01AUTO")
	assert.ErrorIs(t, err, automation_svc.ErrAccountRequired)
}

// Given 账号侧出入口可用 When 端口被调用 Then 原样转发，不做第二套判定。
func TestAccountPorts_GivenServerAvailable_ThenForward(t *testing.T) {
	client := &fakeAccountClient{
		claim:  &syncwire.AutomationInboxClaim{Events: []syncwire.AutomationTriggerEvent{{EventID: "e1"}}},
		result: &syncwire.AutomationRunsResult{Accepted: []string{"r1"}},
		run:    &syncwire.AutomationRunResult{EventID: "e9", Device: syncwire.AutomationRunDevice{Name: "box"}},
		hook:   &syncwire.AutomationWebhook{URL: "https://example/hook/t", HasSecret: true},
	}
	installAutomationClient(t, client)
	ctx := t.Context()

	claim, err := Inbox{}.Claim(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, "e1", claim.Events[0].EventID)
	require.NoError(t, Inbox{}.Ack(ctx, []string{"e1"}))
	assert.Equal(t, []string{"e1"}, client.acked)
	result, err := RunReporter{}.Report(ctx, []syncwire.AutomationRunReport{{RunUID: "r1"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"r1"}, result.Accepted)
	last, err := RunReporter{}.ListLastRuns(ctx)
	require.NoError(t, err)
	assert.Equal(t, "01AUTO", last[0].AutomationSyncID)
	run, err := RemoteAutomations{}.RequestRun(ctx, "01AUTO")
	require.NoError(t, err)
	assert.Equal(t, "box", run.Device.Name)
	hook, err := RemoteAutomations{}.SetWebhookSecret(ctx, "01AUTO", "s")
	require.NoError(t, err)
	assert.True(t, hook.HasSecret)
}

// Given 未登录 When 问当前账号键 Then 是 0 且不去分配新键；登录时按规范化后的 server 地址
// 与远端用户主键取本机账号键（换账号不能把上一个账号的运行记录上报出去）。
func TestDeviceIdentity_CurrentAccountID(t *testing.T) {
	prevState, prevKey := serverStateOf, accountKeyOf
	t.Cleanup(func() { serverStateOf, accountKeyOf = prevState, prevKey })
	serverStateOf = func(context.Context) (*server_state_entity.ServerState, error) {
		return &server_state_entity.ServerState{ID: 1}, nil
	}
	accountKeyOf = func(context.Context, string, int64) (int64, error) {
		t.Fatal("未登录时不该分配账号键")
		return 0, nil
	}
	id, err := DeviceIdentity{}.CurrentAccountID(t.Context())
	require.NoError(t, err)
	assert.Zero(t, id)

	serverStateOf = func(context.Context) (*server_state_entity.ServerState, error) {
		return &server_state_entity.ServerState{ID: 1, ServerURL: "https://a.example/", ServerUserID: 7, DeviceID: 3, KeychainAccount: "k"}, nil
	}
	accountKeyOf = func(_ context.Context, url string, userID int64) (int64, error) {
		assert.Equal(t, "https://a.example", url, "账号键用规范化后的 server 地址")
		assert.Equal(t, int64(7), userID)
		return 11, nil
	}
	id, err = DeviceIdentity{}.CurrentAccountID(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(11), id)
}

// 端口装配缺失时按未登录处理，不让本机自动化因为服务端接入没就绪而报错。
func TestAccountPorts_GivenNoServerService_ThenAccountRequired(t *testing.T) {
	installAutomationClient(t, nil)
	_, err := Inbox{}.Claim(t.Context(), 10)
	assert.True(t, errors.Is(err, automation_svc.ErrAccountRequired))
}

// Given server 用 4xx 拒绝并带上原话 When 账号侧端口交回错误 Then 翻成自动化服务能分辨的
// ServerError（状态、业务码、消息都保留）;连不上 server 翻成专门的哨兵。
func TestAccountPorts_GivenServerRejection_ThenCarriesStatusAndMessage(t *testing.T) {
	installAutomationClient(t, &fakeAccountClient{err: &server_svc.AutomationServerError{
		StatusCode: 422, Code: 10004, Message: "automation is invalid",
	}})
	_, err := RemoteAutomations{}.RequestRun(t.Context(), "01AUTO")
	var rejected *automation_svc.ServerError
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, 422, rejected.StatusCode)
	assert.Equal(t, 10004, rejected.Code)
	assert.Equal(t, "automation is invalid", rejected.Message)

	installAutomationClient(t, &fakeAccountClient{err: server_svc.ErrServerUnreachable})
	_, err = Inbox{}.Claim(t.Context(), 10)
	assert.ErrorIs(t, err, automation_svc.ErrAccountServerUnreachable)
}
