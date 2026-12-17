package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// Given 自动化调度器还在跑 When 退出 Then 调度器与它的会话跟随器在 agent 被结束之前停掉：
// 跟随器看到调度上下文已取消就不写终态，运行记录留在未收尾，交给下次启动按会话实际状态恢复
// （spec「桌面端重启」）。
func TestShutdown_StopsTheAutomationSchedulerBeforeAgents(t *testing.T) {
	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, step)
	}
	cleanupDone := make(chan struct{})
	a := &App{
		beginShutdown:             func() { record("begin-shutdown") },
		shutdownAgents:            func(context.Context) { record("agents") },
		agentStopLimit:            time.Second,
		shutdownCleanup:           func(context.Context) { record("cleanup"); close(cleanupDone) },
		automationSchedulerCancel: func() { record("scheduler") },
	}

	a.Shutdown(context.Background())
	select {
	case <-cleanupDone:
	case <-time.After(2 * time.Second):
		t.Fatal("资源清理没有跑起来")
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"begin-shutdown", "scheduler", "agents", "cleanup"}
	if len(order) != len(want) {
		t.Fatalf("shutdown order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("shutdown order = %v, want %v", order, want)
		}
	}
	if a.automationSchedulerCancel != nil {
		t.Fatal("调度器停掉之后要清掉取消函数，避免重复退出路径再停一次")
	}
}

// Given 没装过调度器（单测 / 还没启动） When 停它 Then 是空操作，不 panic。
func TestStopAutomationScheduler_IsIdempotent(t *testing.T) {
	a := &App{}
	a.stopAutomationScheduler()

	calls := 0
	a.automationSchedulerCancel = func() { calls++ }
	a.stopAutomationScheduler()
	a.stopAutomationScheduler()
	if calls != 1 {
		t.Fatalf("cancel called %d times, want 1", calls)
	}
}

// fakeAutomationSvc 只关心调度器的起停：自动化端口在启动 / 退出路径上就这一个动作。
type fakeAutomationSvc struct {
	automation_svc.AutomationSvc
	mu sync.Mutex
	// entered / release 让「启动还在算」的那一段可停住：entered 收到即进了 StartScheduler，
	// 直到 release 收到才返回。
	entered chan struct{}
	release chan struct{}
	starts  int
	stops   int
}

func (f *fakeAutomationSvc) StartScheduler(context.Context) context.CancelFunc {
	f.mu.Lock()
	f.starts++
	entered, release := f.entered, f.release
	f.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if release != nil {
		<-release
	}
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stops++
	}
}

func (f *fakeAutomationSvc) counts() (starts, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.stops
}

func installAutomationService(t *testing.T) *fakeAutomationSvc {
	t.Helper()
	prev := automation_svc.Automation()
	fake := &fakeAutomationSvc{}
	automation_svc.SetDefault(fake)
	t.Cleanup(func() { automation_svc.SetDefault(prev) })
	return fake
}

// installPrimaryGate 把「等主实例确认」换成用例自己开关的门；entered 在启动方走到门前关闭。
func installPrimaryGate(t *testing.T, gate <-chan struct{}) (entered <-chan struct{}) {
	t.Helper()
	reached := make(chan struct{})
	prev := waitAutomationPrimary
	waitAutomationPrimary = func(*App, context.Context) bool {
		close(reached)
		<-gate
		return true
	}
	t.Cleanup(func() { waitAutomationPrimary = prev })
	return reached
}

// Given 本进程还没被 DomReady 确认是主实例 When 启动自动化 Then 调度器先不起；确认之后恰好起
// 一次（Linux 上 Wails 在拿到单实例锁之前就跑 Startup，第二个实例开局即退出）。
func TestStartAutomationScheduler_WaitsForThePrimaryConfirmation(t *testing.T) {
	fake := installAutomationService(t)
	gate := make(chan struct{})
	entered := installPrimaryGate(t, gate)

	a := &App{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.startAutomationScheduler(context.Background())
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("启动之前没有等主实例确认")
	}
	starts, _ := fake.counts()
	assert.Equal(t, 0, starts, "主实例确认之前不起调度器")

	close(gate)
	<-done
	starts, stops := fake.counts()
	assert.Equal(t, 1, starts, "确认之后起一次")
	assert.Equal(t, 0, stops)
}

// Given 退出流程先开始 When 之后才确认主实例 Then 不再起调度器（晚到的启动不能跟停止抢）。
func TestStartAutomationScheduler_DoesNotStartAfterShutdownBegan(t *testing.T) {
	fake := installAutomationService(t)
	gate := make(chan struct{})
	installPrimaryGate(t, gate)

	a := &App{}
	a.stopAutomationScheduler()
	close(gate)
	a.startAutomationScheduler(context.Background())

	starts, _ := fake.counts()
	assert.Equal(t, 0, starts, "退出开始之后不再起调度器")
}

// Given 启动还在算（重算 / 恢复没返回） When 这时退出 Then 退出不等它返回，并且它起来之后
// 立刻被停掉：晚到的启动不跟停止抢。
func TestStartAutomationScheduler_StopsALateStartWhenShutdownRunsDuringIt(t *testing.T) {
	fake := installAutomationService(t)
	fake.entered = make(chan struct{}, 1)
	fake.release = make(chan struct{})
	gate := make(chan struct{})
	close(gate)
	installPrimaryGate(t, gate)

	a := &App{}
	started := make(chan struct{})
	go func() {
		defer close(started)
		a.startAutomationScheduler(context.Background())
	}()
	<-fake.entered

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		a.stopAutomationScheduler()
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("退出等了启动返回")
	}

	close(fake.release)
	<-started
	starts, stops := fake.counts()
	assert.Equal(t, 1, starts)
	assert.Equal(t, 1, stops, "退出之后刚起来的调度器要被停掉")
}

// Given 调度已经起了 When 退出 Then 取消一次，之后清理再停是空操作。
func TestStopAutomationScheduler_CancelsTheStartedSchedulerOnce(t *testing.T) {
	fake := installAutomationService(t)
	gate := make(chan struct{})
	close(gate)
	installPrimaryGate(t, gate)

	a := &App{}
	a.startAutomationScheduler(context.Background())
	a.stopAutomationScheduler()
	a.stopAutomationScheduler()

	starts, stops := fake.counts()
	assert.Equal(t, 1, starts)
	assert.Equal(t, 1, stops, "取消只发一次")
	if a.automationSchedulerCancel != nil {
		t.Fatal("停掉之后要清掉取消函数")
	}
}
