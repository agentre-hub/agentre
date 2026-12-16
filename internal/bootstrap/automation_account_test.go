package bootstrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/sync_account_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// observingAccountSync 截获同步节奏、账号通道与收件箱提醒的旁听登记。
type observingAccountSync struct {
	sync_svc.SyncSvc
	cadence   []func(context.Context)
	connected []func(context.Context)
	inbox     []func(context.Context)
}

func (o *observingAccountSync) OnCadence(fn func(context.Context)) { o.cadence = append(o.cadence, fn) }
func (o *observingAccountSync) OnAccountChannelConnected(fn func(context.Context)) {
	o.connected = append(o.connected, fn)
}
func (o *observingAccountSync) OnAutomationInbox(fn func(context.Context)) {
	o.inbox = append(o.inbox, fn)
}

// Given 同步引擎在场 When 装配自动化的账号侧 Then 收件箱兜底与上报重试挂在同步节奏上,
// 账号通道每次(重)连上也立刻触发一次,通道上的收件箱提醒点名本机时也立刻拉一次 ——
// 不另起独立的 30 秒循环。
func TestInitAutomationAccount_GivenTheSyncEngine_ThenTheAccountHooksAreWired(t *testing.T) {
	prev := automation_svc.Automation()
	t.Cleanup(func() { automation_svc.SetDefault(prev) })
	initAutomation(nil)
	syncSvc := &observingAccountSync{}

	initAutomationAccount(syncSvc)

	if len(syncSvc.cadence) != 1 {
		t.Fatalf("cadence listeners = %d, want 1", len(syncSvc.cadence))
	}
	if len(syncSvc.connected) != 1 {
		t.Fatalf("account-channel listeners = %d, want 1", len(syncSvc.connected))
	}
	if len(syncSvc.inbox) != 1 {
		t.Fatalf("inbox listeners = %d, want 1", len(syncSvc.inbox))
	}
	// 调度器没起:三个回调都要安静返回,不能碰库也不能发请求。
	syncSvc.cadence[0](context.Background())
	syncSvc.connected[0](context.Background())
	syncSvc.inbox[0](context.Background())
}

// Given 真实 bootstrap.Init + InitServer 装配完成且账号已登录 When 桌面端打开 Webhook、
// 拉取收件箱与上报运行记录 Then 自动化的账号侧端口能穿过默认 server 包装直接命中真实
// server_svc 并发出请求（不能因为 replayOnLoginServer 遮掉可选能力而退回「需要登录账号」）。
func TestInit_GivenLoggedInAccount_ThenAutomationAdapterReachesAccountServer(t *testing.T) {
	var webhookHits, claimHits, reportHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/oauth/token/refresh":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"at-1","refresh_token":"rt-2"}}`))
		case syncwire.PathAutomationWebhook:
			webhookHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"url":"https://hook.example/v1/automations/hook/tok","has_secret":false}}`))
		case syncwire.PathAutomationInboxClaim:
			claimHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"events":[],"more":false}}`))
		case syncwire.PathAutomationRuns:
			reportHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"accepted":["run-boot-1"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("mkdir keychain dir: %v", err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)

	ctx := context.Background()
	rt, err := Init(ctx)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(rt.Close)

	// 模拟已登录账号：写入 server_state 与隔离 keychain 里的 refresh_token，再走一遍真实的 InitServer。
	if err := keychain.Default().Set("agentre.server.refresh_token", "rt-1"); err != nil {
		t.Fatalf("set refresh token: %v", err)
	}
	if err := server_state_repo.ServerState().Save(ctx, &server_state_entity.ServerState{
		ID:                1,
		ServerURL:         srv.URL,
		ServerUserID:      42,
		DeviceID:          7,
		DeviceFingerprint: "sha256:self-boot",
		KeychainAccount:   "agentre.server.refresh_token",
	}); err != nil {
		t.Fatalf("save server_state: %v", err)
	}
	if err := InitServer(ctx); err != nil {
		t.Fatalf("InitServer() error = %v", err)
	}
	if err := server_svc.Server().Refresh(ctx); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	accountID, err := sync_account_repo.SyncAccount().EnsureKey(ctx, srv.URL, 42)
	if err != nil {
		t.Fatalf("EnsureKey() error = %v", err)
	}
	auto := &automation_entity.Automation{
		Name:             "Boot Sync Auto",
		Enabled:          1,
		AgentID:          1,
		Prompt:           "say hi",
		ScheduleTimezone: "Asia/Shanghai",
		SyncMeta: syncmeta_entity.SyncMeta{
			SyncID:        "01BOOTAUTO",
			SyncAccountID: accountID,
		},
		Status: consts.ACTIVE,
	}
	if err := automation_repo.Automation().Create(ctx, auto); err != nil {
		t.Fatalf("Create automation: %v", err)
	}
	run := &automation_entity.AutomationRun{
		AutomationID:  auto.ID,
		RunUID:        "run-boot-1",
		RunStatus:     automation_entity.RunStatusCompleted,
		TriggerSource: automation_entity.TriggerManual,
		FiredAt:       1700000000000,
		Revision:      1,
		Status:        consts.ACTIVE,
	}
	if err := automation_repo.AutomationRun().Create(ctx, run); err != nil {
		t.Fatalf("Create automation run: %v", err)
	}

	svc := automation_svc.Automation()
	stop := svc.StartScheduler(ctx)
	t.Cleanup(stop)

	hook, err := svc.GetWebhook(ctx, auto.ID)
	if err != nil {
		t.Fatalf("GetWebhook() error = %v, want webhook URL from server", err)
	}
	if hook.URL != "https://hook.example/v1/automations/hook/tok" {
		t.Fatalf("GetWebhook().URL = %q", hook.URL)
	}
	if err := svc.PullInbox(ctx); err != nil {
		t.Fatalf("PullInbox() error = %v", err)
	}
	if err := svc.ReportRuns(ctx); err != nil {
		t.Fatalf("ReportRuns() error = %v", err)
	}

	if webhookHits.Load() != 1 {
		t.Fatalf("webhook hits = %d, want 1", webhookHits.Load())
	}
	if claimHits.Load() != 1 {
		t.Fatalf("inbox claim hits = %d, want 1", claimHits.Load())
	}
	if reportHits.Load() != 1 {
		t.Fatalf("run report hits = %d, want 1", reportHits.Load())
	}
}

// Given InitServer 给默认 server_svc 套上 replayOnLoginServer 装饰器 When 调用方按可选接口断言
// server_svc.Server() Then AutomationClient / DeviceFactsReporter / DeviceFactsReader /
// AccountChannelDialer 全部保持可达，不会被装饰器静默吞掉。
func TestInitServer_GivenWrappedDefaultServer_ThenOptionalCapabilitiesRemainReachable(t *testing.T) {
	dataDir := t.TempDir()
	kcDir := filepath.Join(t.TempDir(), "kc")
	if err := os.MkdirAll(kcDir, 0o700); err != nil {
		t.Fatalf("mkdir keychain dir: %v", err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)

	rt, err := Init(context.Background())
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(rt.Close)

	srv := server_svc.Server()
	ac, ok := srv.(server_svc.AutomationClient)
	if !ok {
		t.Fatal("server_svc.Server() lost server_svc.AutomationClient")
	}
	if _, err := ac.ClaimAutomationInbox(context.Background(), 10); err != server_svc.ErrNotLoggedIn {
		t.Fatalf("wrapped AutomationClient.ClaimAutomationInbox() err = %v, want ErrNotLoggedIn from real service", err)
	}
	dfr, ok := srv.(server_svc.DeviceFactsReporter)
	if !ok {
		t.Fatal("server_svc.Server() lost server_svc.DeviceFactsReporter")
	}
	if err := dfr.ReportDeviceFacts(context.Background(), &syncwire.DeviceFactsReport{}); err != server_svc.ErrNotLoggedIn {
		t.Fatalf("wrapped DeviceFactsReporter.ReportDeviceFacts() err = %v, want ErrNotLoggedIn from real service", err)
	}
	dfReader, ok := srv.(server_svc.DeviceFactsReader)
	if !ok {
		t.Fatal("server_svc.Server() lost server_svc.DeviceFactsReader")
	}
	if _, err := dfReader.ListDeviceFacts(context.Background()); err != server_svc.ErrNotLoggedIn {
		t.Fatalf("wrapped DeviceFactsReader.ListDeviceFacts() err = %v, want ErrNotLoggedIn from real service", err)
	}
	dialer, ok := srv.(sync_svc.AccountChannelDialer)
	if !ok {
		t.Fatal("server_svc.Server() lost sync_svc.AccountChannelDialer")
	}
	if _, err := dialer.DialAccountChannel(context.Background()); err == nil || err == errServerCapabilityUnavailable {
		t.Fatalf("wrapped AccountChannelDialer.DialAccountChannel() err = %v, want real service error", err)
	}
}
