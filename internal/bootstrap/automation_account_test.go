package bootstrap

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
)

// observingCadenceSync 截获同步节奏与账号通道的旁听登记。
type observingCadenceSync struct {
	sync_svc.SyncSvc
	cadence   []func(context.Context)
	connected []func(context.Context)
}

func (o *observingCadenceSync) OnCadence(fn func(context.Context)) { o.cadence = append(o.cadence, fn) }
func (o *observingCadenceSync) OnAccountChannelConnected(fn func(context.Context)) {
	o.connected = append(o.connected, fn)
}

// Given 同步引擎在场 When 装配自动化的账号侧 Then 收件箱兜底与上报重试挂在同步节奏上,
// 账号通道每次(重)连上也立刻触发一次 —— 不另起独立的 30 秒循环。
func TestInitAutomationAccount_GivenTheSyncEngine_ThenTheAutomationCadenceIsWired(t *testing.T) {
	prev := automation_svc.Automation()
	t.Cleanup(func() { automation_svc.SetDefault(prev) })
	initAutomation()
	syncSvc := &observingCadenceSync{}

	initAutomationAccount(syncSvc)

	if len(syncSvc.cadence) != 1 {
		t.Fatalf("cadence listeners = %d, want 1", len(syncSvc.cadence))
	}
	if len(syncSvc.connected) != 1 {
		t.Fatalf("account-channel listeners = %d, want 1", len(syncSvc.connected))
	}
	// 调度器没起:两个回调都要安静返回,不能碰库也不能发请求。
	syncSvc.cadence[0](context.Background())
	syncSvc.connected[0](context.Background())
}
