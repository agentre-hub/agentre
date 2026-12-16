package server_svc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是自动化的账号侧出入口:触发收件箱、运行记录上报与读取、远程立即运行、Webhook 管理。
//
// 与设备情况上报一样**不并进 ServerSvc**:那是一张宽接口,别的包里有逐方法手写的测试替身,
// 每加一个方法都要它们一起改。消费方(automation_svc 的账号侧适配器)只需要这一组方法。
//
// 载荷不进日志:运行记录里有发送给 Agent 的提示词,Webhook 密钥更不应该出现在任何日志里。

// AutomationClient 是自动化账号侧的网络出入口。
type AutomationClient interface {
	// ClaimAutomationInbox 认领本机作为执行设备的收件箱事件;limit <= 0 时按共享上限认领。
	ClaimAutomationInbox(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error)
	// AckAutomationInbox 确认一批已经持久处理的事件。
	AckAutomationInbox(ctx context.Context, eventIDs []string) error
	// ReportAutomationRuns 上报一批运行记录,交回 server 接受 / 自动化已不存在的 run_uid。
	ReportAutomationRuns(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error)
	// ListAutomationRuns 读一条自动化的运行记录(新的在前)。
	ListAutomationRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error)
	// ListAutomationLastRuns 读每条自动化最近一次运行的状态与触发时刻。
	ListAutomationLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error)
	// RequestAutomationRun 请求在执行设备上立即运行一次,交回事件与执行设备。
	RequestAutomationRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error)
	// OpenAutomationWebhook 查看 / 开启 Webhook 地址(第一次调用时 server 生成地址)。
	OpenAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error)
	// RotateAutomationWebhook 重新生成地址,旧地址立即失效。
	RotateAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error)
	// SetAutomationWebhookSecret 设置 / 清除签名密钥(secret 为空 = 清除)。
	SetAutomationWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error)
}

// AutomationServerError 是 server 对自动化账号侧请求的一次拒绝：HTTP 状态、业务码与 server
// 自己的消息。HTTP 层只交回「状态 + 文本」,消费方(界面 / 上报重试)需要这三样才能分辨
// 可重试与不可重试,并把 server 的原话显示给用户。Err 保留原始错误供日志定位。
type AutomationServerError struct {
	StatusCode int
	Code       int
	Message    string
	Err        error
}

func (e *AutomationServerError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("server: automation request rejected with status %d", e.StatusCode)
}

func (e *AutomationServerError) Unwrap() error         { return e.Err }
func (e *AutomationServerError) HTTPStatus() int       { return e.StatusCode }
func (e *AutomationServerError) ServerCode() int       { return e.Code }
func (e *AutomationServerError) ServerMessage() string { return e.Message }

// automationCallError 把「HTTP 层错误 + 已解码的信封」合成一个能分辨状态与消息的错误。
// 网络错误原样交回(上层按 ErrServerUnreachable 处理)。
func automationCallError[T any](doErr error, env envelope[T]) error {
	if doErr == nil {
		if env.Code != 0 {
			return &AutomationServerError{StatusCode: http.StatusOK, Code: env.Code, Message: env.Msg}
		}
		return nil
	}
	status := 0
	var withStatus interface{ HTTPStatus() int }
	if errors.As(doErr, &withStatus) {
		status = withStatus.HTTPStatus()
	}
	var mismatch *syncwire.VersionMismatchError
	if errors.As(doErr, &mismatch) {
		status = http.StatusUpgradeRequired
	}
	if status >= 400 {
		return &AutomationServerError{StatusCode: status, Code: env.Code, Message: env.Msg, Err: doErr}
	}
	return doErr
}

// ClaimAutomationInbox 见 AutomationClient。未登录不发任何请求。
func (s *service) ClaimAutomationInbox(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > syncwire.AutomationInboxClaimLimit {
		limit = syncwire.AutomationInboxClaimLimit
	}
	out := &syncwire.AutomationInboxClaim{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationInboxClaim]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathAutomationInboxClaim,
			syncwire.AutomationInboxClaimRequest{Limit: limit}, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		*out = env.Data
		if out.Events == nil {
			out.Events = []syncwire.AutomationTriggerEvent{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AckAutomationInbox 见 AutomationClient。空清单不产生请求。
func (s *service) AckAutomationInbox(ctx context.Context, eventIDs []string) error {
	if len(eventIDs) == 0 {
		return nil
	}
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	return s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[struct{}]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathAutomationInboxAck,
			syncwire.AutomationInboxAckRequest{EventIDs: eventIDs}, &env)
		return automationCallError(doErr, env)
	})
}

// ReportAutomationRuns 见 AutomationClient。空清单不产生请求。
func (s *service) ReportAutomationRuns(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	if len(runs) == 0 {
		return &syncwire.AutomationRunsResult{}, nil
	}
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	out := &syncwire.AutomationRunsResult{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationRunsResult]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathAutomationRuns,
			syncwire.AutomationRunsRequest{Runs: runs}, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		*out = env.Data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListAutomationRuns 见 AutomationClient。
func (s *service) ListAutomationRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := syncwire.PathAutomationRuns + "?automation_sync_id=" + url.QueryEscape(automationSyncID)
	if limit > 0 {
		path += "&limit=" + strconv.Itoa(limit)
	}
	var out []syncwire.AutomationRunReport
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationRunsList]
		_, doErr := s.getClient().doGated(ctx, http.MethodGet, path, nil, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		out = env.Data.Runs
		if out == nil {
			out = []syncwire.AutomationRunReport{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListAutomationLastRuns 见 AutomationClient。
func (s *service) ListAutomationLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	var out []syncwire.AutomationLastRun
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationLastRunsList]
		_, doErr := s.getClient().doGated(ctx, http.MethodGet, syncwire.PathAutomationLastRuns, nil, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		out = env.Data.Runs
		if out == nil {
			out = []syncwire.AutomationLastRun{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RequestAutomationRun 见 AutomationClient。
func (s *service) RequestAutomationRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	out := &syncwire.AutomationRunResult{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationRunResult]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathAutomationRun,
			syncwire.AutomationRunRequest{AutomationSyncID: automationSyncID}, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		*out = env.Data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// OpenAutomationWebhook 见 AutomationClient。
func (s *service) OpenAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	return s.automationWebhook(ctx, syncwire.PathAutomationWebhook, automationSyncID)
}

// RotateAutomationWebhook 见 AutomationClient。
func (s *service) RotateAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	return s.automationWebhook(ctx, syncwire.PathAutomationWebhookRotate, automationSyncID)
}

// SetAutomationWebhookSecret 见 AutomationClient。secret 只放进请求体,不进日志。
func (s *service) SetAutomationWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	out := &syncwire.AutomationWebhook{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationWebhook]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathAutomationWebhookSecret,
			syncwire.AutomationWebhookSecretRequest{AutomationSyncID: automationSyncID, Secret: secret}, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		*out = env.Data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) automationWebhook(ctx context.Context, path, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	out := &syncwire.AutomationWebhook{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.AutomationWebhook]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, path,
			syncwire.AutomationWebhookRequest{AutomationSyncID: automationSyncID}, &env)
		if callErr := automationCallError(doErr, env); callErr != nil {
			return callErr
		}
		*out = env.Data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
