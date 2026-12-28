package app

import (
	"context"
	"testing"
	"time"
)

func newGPUWatchdogTestApp() (*App, chan context.Context) {
	started := make(chan context.Context, 4)
	return &App{runGPUWatchdog: func(ctx context.Context) { started <- ctx }}, started
}

func waitGPUWatchdog(t *testing.T, started <-chan context.Context) context.Context {
	t.Helper()
	select {
	case ctx := <-started:
		return ctx
	case <-time.After(2 * time.Second):
		t.Fatal("DomReady 之后 GPU 看门狗没有跑起来")
		return nil
	}
}

func TestDomReady_GivenPageReloads_ThenStartsGPUWatchdogOnce(t *testing.T) {
	a, started := newGPUWatchdogTestApp()
	a.DomReady(context.Background())
	waitGPUWatchdog(t, started)

	a.DomReady(context.Background())
	select {
	case <-started:
		t.Fatal("页面重新加载又起了一个 GPU 看门狗")
	case <-time.After(100 * time.Millisecond):
	}
}

// 初始化失败页同样靠 GPU 进程显示,所以看门狗不依赖服务启动,收尾也不能被「服务没启动」跳过。
func TestShutdown_GivenServicesNeverStarted_ThenStopsGPUWatchdog(t *testing.T) {
	a, started := newGPUWatchdogTestApp()
	UseBoot(a, func(context.Context, func(string)) error { return nil })
	a.DomReady(context.Background())
	ctx := waitGPUWatchdog(t, started)

	a.Shutdown(context.Background())
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown 没有停掉 GPU 看门狗")
	}
}
