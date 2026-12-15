package desktop

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/cago-frame/cago/pkg/logger"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件把 automation_svc 的三个账号侧端口接到 server_svc 的 AutomationClient 上：
// 收件箱、运行记录、远程运行 / Webhook。生产路径由 bootstrap 显式传入真实的 server_svc
// 客户端（避免经过默认单例上的装饰器丢掉可选接口）；未登录时统一翻成
// automation_svc.ErrAccountRequired 安静退出；若账号已登录却拿不到客户端，则属于接线故障，
// 记一次 Error 日志并交回 ErrAccountClientMissing，绝不静默吞掉。

// automationClientOf 取默认账号侧出入口；仅在端口未显式注入 Client 时兜底（单测替换它）。
var automationClientOf = func() server_svc.AutomationClient {
	svc := server_svc.Server()
	if svc == nil {
		return nil
	}
	client, _ := svc.(server_svc.AutomationClient)
	return client
}

// missingClientLogged 防止「已登录但未装配客户端」的接线故障在每 30 秒同步节奏里反复刷屏。
var missingClientLogged atomic.Bool

// resolveAutomationClient 取本次调用使用的账号侧客户端：优先显式注入的 Client，其次兜底全局默认。
// 两者皆空时区分「未登录」（安静返回 ErrAccountRequired）与「已登录却缺客户端」（接线故障，
// 记一次 Error 并返回 ErrAccountClientMissing）。
func resolveAutomationClient(ctx context.Context, explicit server_svc.AutomationClient) (server_svc.AutomationClient, error) {
	if explicit != nil {
		return explicit, nil
	}
	if client := automationClientOf(); client != nil {
		return client, nil
	}
	if row, err := serverStateOf(ctx); err == nil && row != nil && row.IsLoggedIn() {
		if missingClientLogged.CompareAndSwap(false, true) {
			logger.Ctx(ctx).Error("desktop.resolveAutomationClient: account is logged in but automation client is not wired")
		}
		return nil, automation_svc.ErrAccountClientMissing
	}
	return nil, automation_svc.ErrAccountRequired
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
type Inbox struct {
	Client server_svc.AutomationClient
}

// Claim 见 automation_svc.Inbox。
func (i Inbox) Claim(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error) {
	client, err := resolveAutomationClient(ctx, i.Client)
	if err != nil {
		return nil, err
	}
	claim, err := client.ClaimAutomationInbox(ctx, limit)
	return claim, accountRequired(err)
}

// Ack 见 automation_svc.Inbox。
func (i Inbox) Ack(ctx context.Context, eventIDs []string) error {
	client, err := resolveAutomationClient(ctx, i.Client)
	if err != nil {
		return err
	}
	return accountRequired(client.AckAutomationInbox(ctx, eventIDs))
}

// RunReporter 是 automation_svc.RunReporter 的桌面端实现。
type RunReporter struct {
	Client server_svc.AutomationClient
}

// Report 见 automation_svc.RunReporter。
func (r RunReporter) Report(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	result, err := client.ReportAutomationRuns(ctx, runs)
	return result, accountRequired(err)
}

// ListRuns 见 automation_svc.RunReporter。
func (r RunReporter) ListRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	runs, err := client.ListAutomationRuns(ctx, automationSyncID, limit)
	return runs, accountRequired(err)
}

// ListLastRuns 见 automation_svc.RunReporter。
func (r RunReporter) ListLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	runs, err := client.ListAutomationLastRuns(ctx)
	return runs, accountRequired(err)
}

// RemoteAutomations 是 automation_svc.RemoteAutomations 的桌面端实现。
type RemoteAutomations struct {
	Client server_svc.AutomationClient
}

// RequestRun 见 automation_svc.RemoteAutomations。
func (r RemoteAutomations) RequestRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	result, err := client.RequestAutomationRun(ctx, automationSyncID)
	return result, accountRequired(err)
}

// OpenWebhook 见 automation_svc.RemoteAutomations。
func (r RemoteAutomations) OpenWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	hook, err := client.OpenAutomationWebhook(ctx, automationSyncID)
	return hook, accountRequired(err)
}

// RotateWebhook 见 automation_svc.RemoteAutomations。
func (r RemoteAutomations) RotateWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	hook, err := client.RotateAutomationWebhook(ctx, automationSyncID)
	return hook, accountRequired(err)
}

// SetWebhookSecret 见 automation_svc.RemoteAutomations。密钥只交给 server，不落本地、不进日志。
func (r RemoteAutomations) SetWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error) {
	client, err := resolveAutomationClient(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	hook, err := client.SetAutomationWebhookSecret(ctx, automationSyncID, secret)
	return hook, accountRequired(err)
}
