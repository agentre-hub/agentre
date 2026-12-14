package bootstrap

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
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
	initAutomation()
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
