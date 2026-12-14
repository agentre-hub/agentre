package desktop

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件把 automation_svc 的三个账号侧端口接到 server_svc 的 AutomationClient 上：
// 收件箱、运行记录、远程运行 / Webhook。未登录（或服务端接入还没装配）时统一翻成
// automation_svc.ErrAccountRequired，调用方据此安静退出，本机触发不受影响。

// automationClientOf 取账号侧出入口；服务端接入未装配时返回 nil。单测替换它。
var automationClientOf = func() server_svc.AutomationClient {
	svc := server_svc.Server()
	if svc == nil {
		return nil
	}
	client, _ := svc.(server_svc.AutomationClient)
	return client
}

// accountRequired 把 server 账号侧的错误翻成自动化服务认识的那一组：未登录、连不上、
// server 明确拒绝（带状态 / 业务码 / 原话）。其余错误原样保留。
func accountRequired(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, server_svc.ErrNotLoggedIn) {
		return automation_svc.ErrAccountRequired
	}
	if errors.Is(err, server_svc.ErrServerUnreachable) {
		return automation_svc.ErrAccountServerUnreachable
	}
	var rejected interface {
		HTTPStatus() int
		ServerCode() int
		ServerMessage() string
	}
	if errors.As(err, &rejected) {
		return &automation_svc.ServerError{
			StatusCode: rejected.HTTPStatus(),
			Code:       rejected.ServerCode(),
			Message:    rejected.ServerMessage(),
			Err:        err,
		}
	}
	return err
}

// Inbox 是 automation_svc.Inbox 的桌面端实现。
type Inbox struct{}

// Claim 见 automation_svc.Inbox。
func (Inbox) Claim(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	claim, err := client.ClaimAutomationInbox(ctx, limit)
	return claim, accountRequired(err)
}

// Ack 见 automation_svc.Inbox。
func (Inbox) Ack(ctx context.Context, eventIDs []string) error {
	client := automationClientOf()
	if client == nil {
		return automation_svc.ErrAccountRequired
	}
	return accountRequired(client.AckAutomationInbox(ctx, eventIDs))
}

// RunReporter 是 automation_svc.RunReporter 的桌面端实现。
type RunReporter struct{}

// Report 见 automation_svc.RunReporter。
func (RunReporter) Report(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	result, err := client.ReportAutomationRuns(ctx, runs)
	return result, accountRequired(err)
}

// ListRuns 见 automation_svc.RunReporter。
func (RunReporter) ListRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	runs, err := client.ListAutomationRuns(ctx, automationSyncID, limit)
	return runs, accountRequired(err)
}

// ListLastRuns 见 automation_svc.RunReporter。
func (RunReporter) ListLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	runs, err := client.ListAutomationLastRuns(ctx)
	return runs, accountRequired(err)
}

// RemoteAutomations 是 automation_svc.RemoteAutomations 的桌面端实现。
type RemoteAutomations struct{}

// RequestRun 见 automation_svc.RemoteAutomations。
func (RemoteAutomations) RequestRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	result, err := client.RequestAutomationRun(ctx, automationSyncID)
	return result, accountRequired(err)
}

// OpenWebhook 见 automation_svc.RemoteAutomations。
func (RemoteAutomations) OpenWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	hook, err := client.OpenAutomationWebhook(ctx, automationSyncID)
	return hook, accountRequired(err)
}

// RotateWebhook 见 automation_svc.RemoteAutomations。
func (RemoteAutomations) RotateWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	hook, err := client.RotateAutomationWebhook(ctx, automationSyncID)
	return hook, accountRequired(err)
}

// SetWebhookSecret 见 automation_svc.RemoteAutomations。密钥只交给 server，不落本地、不进日志。
func (RemoteAutomations) SetWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error) {
	client := automationClientOf()
	if client == nil {
		return nil, automation_svc.ErrAccountRequired
	}
	hook, err := client.SetAutomationWebhookSecret(ctx, automationSyncID, secret)
	return hook, accountRequired(err)
}
