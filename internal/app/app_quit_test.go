package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

func TestShouldPreventQuit(t *testing.T) {
	ctx := context.Background()

	t.Run("confirmed quit is allowed without counting or emitting", func(t *testing.T) {
		countCalls, emitCalls := 0, 0
		prevent := shouldPreventQuit(ctx, true,
			func(context.Context) (int, error) { countCalls++; return 3, nil },
			func(int) { emitCalls++ })
		if prevent {
			t.Fatal("confirmed quit must be allowed (prevent=false)")
		}
		if countCalls != 0 {
			t.Fatalf("count called %d times, want 0 (short-circuit on confirmed)", countCalls)
		}
		if emitCalls != 0 {
			t.Fatalf("emit called %d times, want 0", emitCalls)
		}
	})

	t.Run("no active sessions is allowed without emitting", func(t *testing.T) {
		emitCalls := 0
		prevent := shouldPreventQuit(ctx, false,
			func(context.Context) (int, error) { return 0, nil },
			func(int) { emitCalls++ })
		if prevent {
			t.Fatal("zero active sessions must be allowed (prevent=false)")
		}
		if emitCalls != 0 {
			t.Fatalf("emit called %d times, want 0", emitCalls)
		}
	})

	t.Run("active sessions are prevented and emit the count", func(t *testing.T) {
		emitCalls, emitted := 0, 0
		prevent := shouldPreventQuit(ctx, false,
			func(context.Context) (int, error) { return 2, nil },
			func(n int) { emitCalls++; emitted = n })
		if !prevent {
			t.Fatal("active sessions must prevent quit (prevent=true)")
		}
		if emitCalls != 1 {
			t.Fatalf("emit called %d times, want 1", emitCalls)
		}
		if emitted != 2 {
			t.Fatalf("emitted count = %d, want 2", emitted)
		}
	})

	t.Run("count error fails open (allow) without emitting", func(t *testing.T) {
		emitCalls := 0
		prevent := shouldPreventQuit(ctx, false,
			func(context.Context) (int, error) { return 0, errors.New("db down") },
			func(int) { emitCalls++ })
		if prevent {
			t.Fatal("count error must fail open (prevent=false) so the user is never trapped")
		}
		if emitCalls != 0 {
			t.Fatalf("emit called %d times, want 0", emitCalls)
		}
	})
}

func TestConfirmQuit_GivenFinalQuitBlocks_WhenUserConfirms_ThenReturnsImmediatelyAndSchedulesQuitOnce(t *testing.T) {
	t.Parallel()

	quitStarted := make(chan struct{})
	releaseQuit := make(chan struct{})
	var calls atomic.Int32
	a := NewApp()
	a.forceExit = func(int) {}
	a.finalQuit = func(context.Context) {
		calls.Add(1)
		close(quitStarted)
		<-releaseQuit
	}

	returned := make(chan struct{})
	go func() {
		a.ConfirmQuit()
		a.ConfirmQuit()
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(100 * time.Millisecond):
		close(releaseQuit)
		t.Fatal("confirmed quit must return immediately even while the native quit call is blocked")
	}

	select {
	case <-quitStarted:
	case <-time.After(time.Second):
		close(releaseQuit)
		t.Fatal("confirmed quit did not schedule the final native quit")
	}
	if got := calls.Load(); got != 1 {
		close(releaseQuit)
		t.Fatalf("final native quit called %d times, want exactly once", got)
	}
	close(releaseQuit)
}

func TestShutdown_GivenNoAgentsAndResourceCleanupBlocks_WhenAppExits_ThenReturnsWithinDeadline(t *testing.T) {
	t.Parallel()

	for _, confirmed := range []bool{true, false} {
		a, rec := newQuitTestApp(t)
		a.quitConfirmed.Store(confirmed)
		cleanupStarted := make(chan struct{})
		releaseCleanup := make(chan struct{})
		t.Cleanup(func() { close(releaseCleanup) })
		a.shutdownCleanup = func(context.Context) {
			close(cleanupStarted)
			<-releaseCleanup
		}

		returned := make(chan struct{})
		go func() {
			a.Shutdown(context.Background())
			close(returned)
		}()

		select {
		case <-returned:
		case <-time.After(100 * time.Millisecond):
			t.Fatalf("confirmed=%v: shutdown with no agents must return within 100ms even when resource cleanup blocks", confirmed)
		}
		select {
		case <-cleanupStarted:
		case <-time.After(time.Second):
			t.Fatalf("confirmed=%v: shutdown did not schedule necessary resource cleanup", confirmed)
		}
		if got := rec.agentStops.Load(); got != 1 {
			t.Fatalf("confirmed=%v: agents stopped %d times, want exactly once", confirmed, got)
		}
	}
}

// Given agent 还在收尾, When 应用退出, Then Shutdown 先不再开新轮,再等 agent 全部结束才返回,
// 其他资源清理排在 agent 之后。
func TestShutdown_GivenAgentsStillStopping_WhenAppExits_ThenWaitsForThemBeforeReturning(t *testing.T) {
	t.Parallel()

	a, rec := newQuitTestApp(t)
	agentsStopping := make(chan struct{})
	releaseAgents := make(chan struct{})
	var began atomic.Bool
	var beganBeforeAgents atomic.Bool
	a.beginShutdown = func() { began.Store(true) }
	a.shutdownAgents = func(ctx context.Context) {
		rec.agentStops.Add(1)
		beganBeforeAgents.Store(began.Load())
		if ctx.Err() != nil {
			t.Errorf("agents got an already-ended context: %v", ctx.Err())
		}
		close(agentsStopping)
		<-releaseAgents
	}
	cleanupStarted := make(chan struct{})
	a.shutdownCleanup = func(context.Context) { close(cleanupStarted) }

	returned := make(chan struct{})
	go func() {
		a.Shutdown(context.Background())
		close(returned)
	}()

	select {
	case <-agentsStopping:
	case <-time.After(time.Second):
		close(releaseAgents)
		t.Fatal("shutdown never started ending the agents")
	}
	if !beganBeforeAgents.Load() {
		t.Fatal("shutdown must refuse new turns before it starts ending the agents")
	}
	select {
	case <-returned:
		t.Fatal("shutdown returned while agents were still stopping")
	case <-cleanupStarted:
		t.Fatal("resource cleanup started before the agents ended")
	default:
	}

	close(releaseAgents)
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not return once the agents ended")
	}
	select {
	case <-cleanupStarted:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not schedule resource cleanup after the agents ended")
	}
}

// Given 结束 agent 那一步卡死, When 应用退出, Then Shutdown 到硬时限就放弃等待,照常返回。
func TestShutdown_GivenAgentStopHangs_WhenHardLimitPasses_ThenReturnsAnyway(t *testing.T) {
	t.Parallel()

	a, _ := newQuitTestApp(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	a.shutdownAgents = func(context.Context) { <-release }
	a.agentStopLimit = 20 * time.Millisecond
	cleanupStarted := make(chan struct{})
	a.shutdownCleanup = func(context.Context) { close(cleanupStarted) }

	returned := make(chan struct{})
	go func() {
		a.Shutdown(context.Background())
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("a hung agent stop must not keep shutdown from returning past its hard limit")
	}
	select {
	case <-cleanupStarted:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not schedule resource cleanup after giving up on the agents")
	}
}

func TestNewApp_GivenDefaults_ThenForcedExitLeavesRoomForTheSharedAgentWait(t *testing.T) {
	t.Parallel()

	a := NewApp()
	if a.agentStopLimit <= agentruntime.ShutdownTimeout {
		t.Fatalf("agent stop limit %s must exceed the shared agent wait %s", a.agentStopLimit, agentruntime.ShutdownTimeout)
	}
	if a.forcedExitDelay <= a.agentStopLimit {
		t.Fatalf("forced exit %s must come after the agent stop limit %s", a.forcedExitDelay, a.agentStopLimit)
	}
	if a.forcedExitDelay > 2*agentruntime.ShutdownTimeout {
		t.Fatalf("forced exit %s must stay bounded (at most %s)", a.forcedExitDelay, 2*agentruntime.ShutdownTimeout)
	}
}

func TestConfirmQuit_GivenNativeQuitDoesNotTerminate_WhenGracePeriodExpires_ThenForcesProcessExit(t *testing.T) {
	t.Parallel()

	nativeQuit := make(chan struct{})
	releaseNativeQuit := make(chan struct{})
	forcedExit := make(chan int, 1)
	a := NewApp()
	a.forcedExitDelay = time.Millisecond
	a.finalQuit = func(context.Context) {
		close(nativeQuit)
		<-releaseNativeQuit
	}
	a.forceExit = func(code int) { forcedExit <- code }
	t.Cleanup(func() { close(releaseNativeQuit) })

	a.ConfirmQuit()

	select {
	case <-nativeQuit:
	case <-time.After(time.Second):
		t.Fatal("confirmed quit must request the normal native quit first")
	}
	select {
	case code := <-forcedExit:
		if code != 0 {
			t.Fatalf("forced exit code = %d, want 0", code)
		}
	case <-time.After(time.Second):
		t.Fatal("confirmed quit must force process exit when native quit does not terminate")
	}
}

// TestOnBeforeClose_NilChatServiceFailsOpen guards the race where the user quits
// before Startup finishes wiring the chat service. Wails runs OnStartup in a
// goroutine concurrent with the window run loop (darwin/windows/linux all do), so
// cmd+Q / close button can fire OnBeforeClose while chat_svc.Chat() is still nil.
// That must fail open (allow quit), never panic on a nil-interface dereference.
func TestOnBeforeClose_NilChatServiceFailsOpen(t *testing.T) {
	withQuitGateChat(t, nil)

	a, _ := newQuitTestApp(t)
	// quitConfirmed defaults to false → OnBeforeClose has to count active sessions.
	if prevent := a.OnBeforeClose(context.Background()); prevent {
		t.Fatal("early quit before chat service registration must fail open (prevent=false)")
	}
}

// Given 退出被放行(没有活动会话的直接退出,或已确认的退出), When OnBeforeClose 返回,
// Then 主窗口已经隐藏、不再开新轮,并且装好了强制退出的兜底。
func TestOnBeforeClose_GivenQuitAllowed_ThenHidesWindowBeginsShutdownAndArmsForcedExit(t *testing.T) {
	cases := []struct {
		name      string
		confirmed bool
		active    int
	}{
		{name: "direct quit with no active sessions", active: 0},
		{name: "confirmed quit with active sessions", confirmed: true, active: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withQuitGateChat(t, &quitGateChat{active: tc.active})
			a, rec := newQuitTestApp(t)
			a.quitConfirmed.Store(tc.confirmed)
			a.forcedExitDelay = time.Millisecond
			ctx := context.WithValue(context.Background(), quitCtxKey{}, "wails")

			if prevent := a.OnBeforeClose(ctx); prevent {
				t.Fatal("quit must be allowed")
			}
			if got := rec.hides.Load(); got != 1 {
				t.Fatalf("window hidden %d times by the time OnBeforeClose returned, want 1", got)
			}
			if got, _ := rec.hideCtx.Load().(context.Context); got == nil || got.Value(quitCtxKey{}) != "wails" {
				t.Fatal("window must be hidden through the Wails context OnBeforeClose received")
			}
			if got := rec.begins.Load(); got == 0 {
				t.Fatal("an allowed quit must stop new turns right away")
			}
			select {
			case code := <-rec.forcedExit:
				if code != 0 {
					t.Fatalf("forced exit code = %d, want 0", code)
				}
			case <-time.After(time.Second):
				t.Fatal("an allowed quit must arm the forced-exit fallback")
			}
		})
	}
}

// Given 有活动会话且没确认, When OnBeforeClose, Then 退出被拦下:窗口不隐藏、不开始收尾、
// 不装强制退出,只把数量交给前端弹确认框。
func TestOnBeforeClose_GivenActiveSessionsUnconfirmed_ThenKeepsWindowAndDoesNotStartQuitting(t *testing.T) {
	withQuitGateChat(t, &quitGateChat{active: 2})
	a, rec := newQuitTestApp(t)
	a.forcedExitDelay = time.Millisecond
	var emitted atomic.Value
	a.emit = func(_ context.Context, name string, _ ...any) { emitted.Store(name) }

	if prevent := a.OnBeforeClose(context.Background()); !prevent {
		t.Fatal("active sessions must block an unconfirmed quit")
	}
	if got, _ := emitted.Load().(string); got != "app:quit-blocked" {
		t.Fatalf("emitted %q, want app:quit-blocked", got)
	}
	if rec.hides.Load() != 0 || rec.begins.Load() != 0 {
		t.Fatalf("a blocked quit hid the window %d times and began shutdown %d times, want 0 and 0",
			rec.hides.Load(), rec.begins.Load())
	}
	select {
	case <-rec.forcedExit:
		t.Fatal("a blocked quit must not arm the forced exit")
	case <-time.After(50 * time.Millisecond):
	}
}

// Given 更新已装好, When RestartApp, Then 先交给 helper(它等旧进程退出再拉新版),旧进程
// 再走与确认退出同一条路:原生退出 + 强制退出兜底。
func TestRestartApp_GivenRelaunchHelperStarted_ThenQuitsThroughTheConfirmedQuitPath(t *testing.T) {
	t.Parallel()

	a, rec := newQuitTestApp(t)
	a.forcedExitDelay = time.Millisecond
	var helperPID atomic.Int64
	a.relaunch = func(pid int, _ relaunchTarget) error {
		helperPID.Store(int64(pid))
		return nil
	}

	if err := a.RestartApp(); err != nil {
		t.Fatalf("RestartApp: %v", err)
	}
	if helperPID.Load() == 0 {
		t.Fatal("the relaunch helper must be started with this process's PID before quitting")
	}
	if !a.quitConfirmed.Load() {
		t.Fatal("restart must bypass the active-session confirmation")
	}
	select {
	case <-rec.nativeQuit:
	case <-time.After(time.Second):
		t.Fatal("restart must request the native quit")
	}
	select {
	case <-rec.forcedExit:
	case <-time.After(time.Second):
		t.Fatal("restart must arm the same forced-exit fallback as a confirmed quit")
	}
}

// Given 起 helper 失败, When RestartApp, Then 报错且不退出。
func TestRestartApp_GivenRelaunchHelperFails_ThenReturnsErrorWithoutQuitting(t *testing.T) {
	t.Parallel()

	a, rec := newQuitTestApp(t)
	a.forcedExitDelay = time.Millisecond
	a.relaunch = func(int, relaunchTarget) error { return errors.New("spawn failed") }

	if err := a.RestartApp(); err == nil {
		t.Fatal("RestartApp must report a helper that failed to start")
	}
	if a.quitConfirmed.Load() {
		t.Fatal("a failed restart must not confirm the quit")
	}
	select {
	case <-rec.nativeQuit:
		t.Fatal("a failed restart must not quit")
	case <-rec.forcedExit:
		t.Fatal("a failed restart must not arm the forced exit")
	case <-time.After(relaunchQuitDelay + 50*time.Millisecond):
	}
}

type quitCtxKey struct{}

// quitRecorder 记录退出流程对外部世界的每一次调用。
type quitRecorder struct {
	hides      atomic.Int32
	hideCtx    atomic.Value
	begins     atomic.Int32
	agentStops atomic.Int32
	nativeQuit chan struct{}
	quitOnce   sync.Once
	forcedExit chan int
}

// newQuitTestApp 返回一个所有退出接缝都换成记录器的 App:不碰 Wails、不碰进程级的收尾
// 状态,也不会真的结束测试进程。
func newQuitTestApp(t *testing.T) (*App, *quitRecorder) {
	t.Helper()
	rec := &quitRecorder{nativeQuit: make(chan struct{}), forcedExit: make(chan int, 1)}
	a := NewApp()
	a.hideWindow = func(ctx context.Context) {
		rec.hideCtx.Store(ctx)
		rec.hides.Add(1)
	}
	a.emit = func(context.Context, string, ...any) {}
	a.beginShutdown = func() { rec.begins.Add(1) }
	a.shutdownAgents = func(context.Context) { rec.agentStops.Add(1) }
	a.shutdownCleanup = func(context.Context) {}
	a.relaunch = func(int, relaunchTarget) error { return nil }
	a.finalQuit = func(context.Context) { rec.quitOnce.Do(func() { close(rec.nativeQuit) }) }
	a.forceExit = func(code int) {
		select {
		case rec.forcedExit <- code:
		default:
		}
	}
	return a, rec
}

// quitGateChat 只实现退出确认要数的活动会话;嵌入的 ChatSvc 留 nil,碰到别的方法当场 panic。
type quitGateChat struct {
	chat_svc.ChatSvc
	active int
}

func (c *quitGateChat) CountActiveSessions(context.Context) (int, error) { return c.active, nil }

func withQuitGateChat(t *testing.T, chat chat_svc.ChatSvc) {
	t.Helper()
	prev := chat_svc.Chat()
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })
	chat_svc.RegisterChat(chat)
}
