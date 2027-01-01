package cliprocess

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resetShutdown 让本用例从「没有在收尾」开始,结束后再复位:收尾状态是进程级的。
func resetShutdown(t *testing.T) {
	t.Helper()
	ResetShutdownForTest()
	t.Cleanup(ResetShutdownForTest)
}

// startedLease 登记一个已经起来的进程,它的收尾在 exit 关闭(进程退出)或 ctx 结束(强杀)
// 后返回;calls 收到每次被收尾时拿到的 ctx。
func startedLease(t *testing.T, exit <-chan struct{}, calls chan<- context.Context) *Lease {
	t.Helper()
	lease, err := Admit()
	require.NoError(t, err)
	lease.Started(func(ctx context.Context) {
		calls <- ctx
		select {
		case <-exit:
		case <-ctx.Done():
		}
		lease.Exited()
	})
	return lease
}

// Given 两个正在跑的 agent 进程, When 收尾, Then 两个同时开始收尾(谁也不等谁),
// 都退出后立刻返回。
func TestTerminateAll_GivenRunningProcesses_WhenShuttingDown_ThenAllTerminateAtOnceAndReturnOnExit(t *testing.T) {
	resetShutdown(t)
	exit := make(chan struct{})
	calls := make(chan context.Context, 2)
	startedLease(t, exit, calls)
	startedLease(t, exit, calls)

	done := make(chan struct{})
	go func() {
		TerminateAll(context.Background())
		close(done)
	}()
	for range 2 {
		select {
		case <-calls:
		case <-time.After(2 * time.Second):
			t.Fatal("第二个进程要等第一个退出才开始收尾:收尾必须同时开始")
		}
	}
	select {
	case <-done:
		t.Fatal("还有进程没退出就返回了")
	case <-time.After(20 * time.Millisecond):
	}
	close(exit)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("全部退出后没有立刻返回")
	}
}

// 边界:没有任何 agent 进程时立刻返回。
func TestTerminateAll_GivenNoProcesses_WhenShuttingDown_ThenReturnsImmediately(t *testing.T) {
	resetShutdown(t)
	done := make(chan struct{})
	go func() {
		TerminateAll(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("没有任何进程时收尾不该阻塞")
	}
}

// Given 收尾已经开始, When 再要启动 agent 进程, Then 拒绝。
func TestAdmit_GivenShutdownBegun_WhenStartingAProcess_ThenRefused(t *testing.T) {
	resetShutdown(t)
	_, err := Admit()
	require.NoError(t, err, "收尾前照常放行")

	BeginShutdown()

	_, err = Admit()
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.True(t, ShuttingDown())
}

// Given 一个已经通过检查、正在启动的进程, When 收尾开始后它才起来, Then 它也被这次收尾
// 结束,收尾等它退出才返回。
func TestTerminateAll_GivenProcessStillStarting_WhenItStartsDuringShutdown_ThenItIsTerminatedToo(t *testing.T) {
	resetShutdown(t)
	starting, err := Admit()
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		TerminateAll(context.Background())
		close(done)
	}()
	require.Eventually(t, ShuttingDown, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("还在启动的进程没被等到就返回了")
	case <-time.After(20 * time.Millisecond):
	}

	exit := make(chan struct{})
	called := make(chan context.Context, 1)
	starting.Started(func(ctx context.Context) {
		called <- ctx
		<-exit
		starting.Exited()
	})
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("收尾开始后才起来的进程没有被收尾")
	}
	close(exit)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("它退出后收尾没有返回")
	}
}

// Given 一个正在启动的进程最后没起来(启动失败), Then 收尾不再等它。
func TestTerminateAll_GivenStartingProcessFails_ThenShutdownStopsWaitingForIt(t *testing.T) {
	resetShutdown(t)
	starting, err := Admit()
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		TerminateAll(context.Background())
		close(done)
	}()
	require.Eventually(t, ShuttingDown, time.Second, time.Millisecond)

	starting.Exited()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("启动失败的进程把收尾挂住了")
	}
}

// Given 一个进程收尾时不退出, When 时限到, Then 它的收尾拿到同一个到期的 ctx(去强杀),
// 收尾在它返回后结束,不会一直等。
func TestTerminateAll_GivenProcessIgnoresTerm_WhenDeadlinePasses_ThenItsTerminateSeesTheSharedDeadline(t *testing.T) {
	resetShutdown(t)
	never := make(chan struct{})
	calls := make(chan context.Context, 2)
	startedLease(t, never, calls)
	startedLease(t, never, calls)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Hour))
	defer cancel()

	done := make(chan struct{})
	go func() {
		TerminateAll(ctx)
		close(done)
	}()

	var deadlines []time.Time
	for range 2 {
		select {
		case c := <-calls:
			d, ok := c.Deadline()
			require.True(t, ok)
			deadlines = append(deadlines, d)
		case <-time.After(5 * time.Second):
			t.Fatal("两个进程必须同时收到收尾通知,不能逐个等待")
		}
	}
	assert.Equal(t, deadlines[0], deadlines[1], "所有进程共用同一个截止时间")
	select {
	case <-done:
		t.Fatal("时限到之前不能放弃")
	default:
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("时限到期后收尾没有结束")
	}
}

// Given 进程在收尾前已经退出, Then 收尾不再碰它。
func TestTerminateAll_GivenProcessAlreadyExited_ThenItIsNotTerminated(t *testing.T) {
	resetShutdown(t)
	lease, err := Admit()
	require.NoError(t, err)
	var mu sync.Mutex
	called := false
	lease.Started(func(context.Context) {
		mu.Lock()
		called = true
		mu.Unlock()
	})
	lease.Exited()

	TerminateAll(context.Background())

	mu.Lock()
	defer mu.Unlock()
	assert.False(t, called)
}

// Given 上一次收尾已经结束, When 迟到的进程这时才起来, Then 当场强杀(收尾的 ctx 已到期),
// 不留下没人管的进程。
func TestLease_GivenShutdownAlreadyOver_WhenProcessStartsLate_ThenTerminatedWithExpiredContext(t *testing.T) {
	resetShutdown(t)
	late, err := Admit()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	TerminateAll(ctx)

	got := make(chan context.Context, 1)
	late.Started(func(c context.Context) { got <- c })

	select {
	case c := <-got:
		assert.Error(t, c.Err(), "收尾已经结束,迟到的进程直接强杀")
	case <-time.After(2 * time.Second):
		t.Fatal("迟到的进程没有被收尾")
	}
}
