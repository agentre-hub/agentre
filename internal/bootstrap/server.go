package bootstrap

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/gogo"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/sync_account_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// InitServer wires the server_state_repo + server_svc defaults.
// The server_svc starts WITHOUT a wails event emitter; app.go.startup binds it
// later via server_svc.Server().SetEmitter(...).
//
// The keychain backend is established earlier in Init (initKeychain), before any
// keychain-dependent service is assembled; InitServer must not reset it.
//
// Reads the persisted server_url to point the http client at the right host;
// when no row exists yet, the client base URL is empty and StartLogin will
// rebuild it from the user-supplied URL anyway.
func InitServer(ctx context.Context) error {
	server_state_repo.RegisterServerState(server_state_repo.NewServerState())

	row, _ := server_state_repo.ServerState().Get(ctx)
	baseURL := ""
	if row != nil {
		baseURL = row.ServerURL
	}
	svc := server_svc.New(server_svc.NewHTTPClient(baseURL, ""), nil)
	server_svc.SetDefault(&replayOnLoginServer{ServerSvc: svc})

	// 工作区多端同步：server_svc 充当网络出入口，域服务通过 sync_svc.Notify 交出
	// 改动。未登录时同步引擎自己就是空操作（R12），因此这里无条件装配。
	//
	// sync_account_repo 是同步归属的身份来源：行 / 队列 / 游标上盖的账号键由它分配
	// （server 的 user_id 跨 server 不唯一，见 sync_account_entity）。
	sync_account_repo.RegisterSyncAccount(sync_account_repo.NewSyncAccount())
	syncstate_repo.RegisterSyncState(syncstate_repo.NewSyncState())
	syncSvc := sync_svc.New(svc)
	sync_svc.SetDefault(syncSvc)
	initDeviceFacts(svc, syncSvc)
	initAutomation(svc)
	initAutomationAccount(syncSvc)
	logger.Ctx(ctx).Debug("bootstrap.InitServer: services initialized",
		zap.Bool("hasServerURL", baseURL != ""))
	return nil
}

var errServerCapabilityUnavailable = errors.New("bootstrap: server service capability unavailable")

// replayOnLoginServer 在 server_svc 报告账号登录成功 / 服务端恢复可达时，补发记在 server
// 目标上的待删除。它包住 SetEmitter：app 之后装上的界面 emitter 照常收到每个事件，
// 补发只是多挂了一个旁路，不阻塞事件分发（补发在 chat_svc 里后台单飞）。
//
// 同时透传 *server_svc.service 实现的可选接口（AutomationClient / DeviceFactsReporter /
// DeviceFactsReader / AccountChannelDialer），避免任何经 server_svc.Server() 断言可选能力的
// 调用方被装饰器静默遮断。
type replayOnLoginServer struct {
	server_svc.ServerSvc
}

var (
	_ server_svc.AutomationClient    = (*replayOnLoginServer)(nil)
	_ server_svc.DeviceFactsReporter = (*replayOnLoginServer)(nil)
	_ server_svc.DeviceFactsReader   = (*replayOnLoginServer)(nil)
	_ sync_svc.AccountChannelDialer  = (*replayOnLoginServer)(nil)
)

func (s *replayOnLoginServer) SetEmitter(emit func(any)) {
	s.ServerSvc.SetEmitter(func(payload any) {
		if emit != nil {
			emit(payload)
		}
		if m, ok := payload.(map[string]any); ok {
			if kind, _ := m["kind"].(string); kind == "logged_in" || kind == "server_online" {
				pendingDeleteReplay.Server()
			}
		}
	})
}

func (s *replayOnLoginServer) ClaimAutomationInbox(ctx context.Context, limit int) (*syncwire.AutomationInboxClaim, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.ClaimAutomationInbox(ctx, limit)
}

func (s *replayOnLoginServer) AckAutomationInbox(ctx context.Context, eventIDs []string) error {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return errServerCapabilityUnavailable
	}
	return c.AckAutomationInbox(ctx, eventIDs)
}

func (s *replayOnLoginServer) ReportAutomationRuns(ctx context.Context, runs []syncwire.AutomationRunReport) (*syncwire.AutomationRunsResult, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.ReportAutomationRuns(ctx, runs)
}

func (s *replayOnLoginServer) ListAutomationRuns(ctx context.Context, automationSyncID string, limit int) ([]syncwire.AutomationRunReport, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.ListAutomationRuns(ctx, automationSyncID, limit)
}

func (s *replayOnLoginServer) ListAutomationLastRuns(ctx context.Context) ([]syncwire.AutomationLastRun, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.ListAutomationLastRuns(ctx)
}

func (s *replayOnLoginServer) RequestAutomationRun(ctx context.Context, automationSyncID string) (*syncwire.AutomationRunResult, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.RequestAutomationRun(ctx, automationSyncID)
}

func (s *replayOnLoginServer) OpenAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.OpenAutomationWebhook(ctx, automationSyncID)
}

func (s *replayOnLoginServer) RotateAutomationWebhook(ctx context.Context, automationSyncID string) (*syncwire.AutomationWebhook, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.RotateAutomationWebhook(ctx, automationSyncID)
}

func (s *replayOnLoginServer) SetAutomationWebhookSecret(ctx context.Context, automationSyncID, secret string) (*syncwire.AutomationWebhook, error) {
	c, ok := s.ServerSvc.(server_svc.AutomationClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return c.SetAutomationWebhookSecret(ctx, automationSyncID, secret)
}

func (s *replayOnLoginServer) ReportDeviceFacts(ctx context.Context, report *syncwire.DeviceFactsReport) error {
	r, ok := s.ServerSvc.(server_svc.DeviceFactsReporter)
	if !ok {
		return errServerCapabilityUnavailable
	}
	return r.ReportDeviceFacts(ctx, report)
}

func (s *replayOnLoginServer) ListDeviceFacts(ctx context.Context) (syncwire.DeviceFactsList, error) {
	r, ok := s.ServerSvc.(server_svc.DeviceFactsReader)
	if !ok {
		return syncwire.DeviceFactsList{}, errServerCapabilityUnavailable
	}
	return r.ListDeviceFacts(ctx)
}

func (s *replayOnLoginServer) DialAccountChannel(ctx context.Context) (<-chan localsync.AccountChannelFrame, error) {
	d, ok := s.ServerSvc.(sync_svc.AccountChannelDialer)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return d.DialAccountChannel(ctx)
}

// SyncBoot 起 30 秒周期的下行轮询（R3）。与 ServerBoot 一样由 app.go.startup 调用。
func SyncBoot(ctx context.Context) {
	logger.Ctx(ctx).Debug("bootstrap.SyncBoot: starting sync service")
	sync_svc.Default().Start(ctx)
}

// ServerBoot runs the per-startup server-side warm-up: refreshes the access token
// if logged in and emits the current state. It deliberately does **not** touch the
// device fingerprint — see the fresh-install branch below.
//
// Should be called from app.go.startup, after SetEmitter is bound. Runs in a
// goroutine (via gogo.Go) so it doesn't block UI; logs all errors.
func ServerBoot(ctx context.Context) {
	gogo.Go(func() error {
		logger.Ctx(ctx).Debug("bootstrap.ServerBoot: starting")
		row, err := server_state_repo.ServerState().Get(ctx)
		if err != nil {
			logger.Default().Warn("server boot: load state", zap.Error(err))
			return nil
		}
		if row == nil {
			// 全新安装：没有指纹要补，也没有登录可刷。
			//
			// 指纹**不在这里铸**。它是 keychain 那一个来源的值（internal/pkg/deviceidentity，
			// R5 决策 8），由登录路径读出或铸出后再持久化。在这里另铸一个随机串会落进别的值空间
			// （没有 `sha256:` 前缀），从生成那一刻起就不可能等于本机真实指纹。
			logger.Ctx(ctx).Debug("bootstrap.ServerBoot: fresh install, nothing to warm up")
			return nil
		}

		// Inconsistent-state guard: any of (user_id, device_id, keychain_account)
		// being zero when others are non-zero means a previous logout was interrupted.
		// Clear and re-emit logged_out so the UI doesn't show stale identity.
		userBound := row.ServerUserID != 0
		deviceBound := row.DeviceID != 0
		keychainBound := row.KeychainAccount != ""
		if userBound != deviceBound || userBound != keychainBound {
			_ = server_svc.Server().ClearLogin(ctx) // also emits logged_out{reason:"refresh_expired"}
			return nil
		}

		if !row.IsLoggedIn() {
			logger.Ctx(ctx).Debug("bootstrap.ServerBoot: no logged-in account")
			return nil
		}

		// Refresh on boot — keeps the access token fresh after a long sleep.
		//
		// 刷新失败**不等于**该登出：服务端够不着 / 5xx 时 RefreshWithBackoff 保留
		// 登录态、把自己标成离线并退避重试，只有服务端明确拒绝这份 refresh_token
		// 才清本地登录。（旧实现一律清，一次服务端停机就把 keychain 里的凭据删了，
		// 服务端恢复也回不来，用户只能重新扫码登录。）
		server_svc.Server().RefreshWithBackoff(ctx)
		// 登录刷新过了：补发 server 那一份没删成的待删除（没登录则原样留着）。
		pendingDeleteReplay.Server()
		logger.Ctx(ctx).Debug("bootstrap.ServerBoot: refresh completed",
			zap.Int64("userId", row.ServerUserID), zap.Int64("deviceId", row.DeviceID))
		return nil
	})
}
