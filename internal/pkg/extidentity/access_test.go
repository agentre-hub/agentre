package extidentity

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccessRequests_CoalesceAndAllow(t *testing.T) {
	clk := newFakeClock()
	ar := NewAccessRequests(clk.Now, 5*time.Second)

	var prompts atomic.Int32
	prompted := make(chan struct{}, 1)
	onPrompt := func() {
		prompts.Add(1)
		select {
		case prompted <- struct{}{}:
		default:
		}
	}

	// 同一应用的两个并发请求应共享一次弹窗，并在用户允许后同时返回相同授权。
	var wg sync.WaitGroup
	results := make([]AccessDecision, 2)
	errs := make([]error, 2)

	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = ar.Request(context.Background(), "app-1", 0, onPrompt)
		}(i)
	}

	<-prompted
	// 等两个并发调用方都进入等待队列后再回答，确保共享同一弹窗的断言确定无抖动。
	deadline := time.Now().Add(time.Second)
	for ar.waiterCount("app-1") < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("second waiter did not join pending prompt in time (count=%d)", ar.waiterCount("app-1"))
		}
		time.Sleep(time.Millisecond)
	}
	if !ar.Pending("app-1") {
		t.Fatalf("expected app-1 to be pending")
	}

	dec, ok := ar.Answer("app-1", true, []string{"agent-a", "agent-b"})
	if !ok || !dec.Allow || len(dec.AgentSyncIDs) != 2 {
		t.Fatalf("Answer = (%+v, %v), want allow with 2 agents", dec, ok)
	}

	wg.Wait()
	if prompts.Load() != 1 {
		t.Fatalf("prompt count = %d, want 1", prompts.Load())
	}
	for i := range 2 {
		if errs[i] != nil || !results[i].Allow || len(results[i].AgentSyncIDs) != 2 {
			t.Fatalf("waiter %d: res=%+v err=%v", i, results[i], errs[i])
		}
	}
	if ar.Pending("app-1") {
		t.Fatalf("expected app-1 pending to clear after Answer")
	}
}

func TestAccessRequests_DenyCooldownAndTimeoutAndCancel(t *testing.T) {
	clk := newFakeClock()
	ar := NewAccessRequests(clk.Now, 50*time.Millisecond)

	// 1. 用户拒绝 → 返回 ErrNotGranted 且给出 24 小时冷却截止时间。
	prompted := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, err := ar.Request(context.Background(), "app-deny", 0, func() { prompted <- struct{}{} })
		done <- err
	}()
	<-prompted
	dec, ok := ar.Answer("app-deny", false, nil)
	if !ok || dec.Allow {
		t.Fatalf("deny Answer = (%+v, %v)", dec, ok)
	}
	wantCooldown := clk.Now().Add(AccessDenyCooldown).UnixMilli()
	if dec.DeniedUntil != wantCooldown {
		t.Fatalf("DeniedUntil = %d, want %d", dec.DeniedUntil, wantCooldown)
	}
	if err := <-done; !errors.Is(err, ErrNotGranted) {
		t.Fatalf("denied Request err = %v, want ErrNotGranted", err)
	}

	// 2. 冷却期内再次请求不弹窗，直接返回 ErrNotGranted。
	var reprompted atomic.Bool
	_, err := ar.Request(context.Background(), "app-deny", dec.DeniedUntil, func() { reprompted.Store(true) })
	if !errors.Is(err, ErrNotGranted) {
		t.Fatalf("cooldown Request err = %v, want ErrNotGranted", err)
	}
	if reprompted.Load() {
		t.Fatalf("must not prompt during 24h deny cooldown")
	}

	// 3. 超过 24 小时冷却期后，请求重新触发弹窗，并在超时后返回 ErrNotGranted。
	clk.Advance(AccessDenyCooldown)
	var timedOutPrompt atomic.Bool
	_, err = ar.Request(context.Background(), "app-deny", dec.DeniedUntil, func() { timedOutPrompt.Store(true) })
	if !errors.Is(err, ErrNotGranted) {
		t.Fatalf("timeout Request err = %v, want ErrNotGranted", err)
	}
	if !timedOutPrompt.Load() {
		t.Fatalf("expected prompt after cooldown expired")
	}
	if ar.Pending("app-deny") {
		t.Fatalf("pending should clear after sole waiter times out")
	}

	// 4. ctx 取消释放等待者并清理 pending。
	arLong := NewAccessRequests(clk.Now, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancelPrompted := make(chan struct{}, 1)
	cancelDone := make(chan error, 1)
	go func() {
		_, err := arLong.Request(ctx, "app-cancel", 0, func() { cancelPrompted <- struct{}{} })
		cancelDone <- err
	}()
	<-cancelPrompted
	cancel()
	if err := <-cancelDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Request err = %v, want context.Canceled", err)
	}
	if arLong.Pending("app-cancel") {
		t.Fatalf("pending should clear after sole waiter cancels")
	}

	// 5. 两个并发等待者中一个取消 ctx，不影响另一个继续等待并收到回答。
	ctx1, cancel1 := context.WithCancel(context.Background())
	sharedPrompted := make(chan struct{}, 1)
	res2 := make(chan AccessDecision, 1)
	err1 := make(chan error, 1)
	err2 := make(chan error, 1)
	go func() {
		_, err := arLong.Request(ctx1, "app-shared", 0, func() { sharedPrompted <- struct{}{} })
		err1 <- err
	}()
	<-sharedPrompted
	go func() {
		dec, err := arLong.Request(context.Background(), "app-shared", 0, func() {
			t.Errorf("second waiter must not re-prompt")
		})
		res2 <- dec
		err2 <- err
	}()
	deadline := time.Now().Add(time.Second)
	for arLong.waiterCount("app-shared") < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("second shared waiter did not join")
		}
		time.Sleep(time.Millisecond)
	}
	cancel1()
	if err := <-err1; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled first waiter err = %v, want context.Canceled", err)
	}
	if !arLong.Pending("app-shared") {
		t.Fatalf("pending must remain active while second waiter is waiting")
	}
	if _, ok := arLong.Answer("app-shared", true, []string{"agent-a"}); !ok {
		t.Fatalf("Answer for remaining waiter returned false")
	}
	if err := <-err2; err != nil {
		t.Fatalf("second waiter err = %v, want nil", err)
	}
	if dec := <-res2; !dec.Allow {
		t.Fatalf("second waiter decision = %+v, want allow", dec)
	}

	// 6. 已取消的 ctx 不应触发弹窗。
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	var prePrompted atomic.Bool
	if _, err := arLong.Request(preCtx, "app-pre", 0, func() { prePrompted.Store(true) }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Request err = %v, want context.Canceled", err)
	}
	if prePrompted.Load() {
		t.Fatalf("pre-canceled ctx must not trigger prompt")
	}
}

func (a *AccessRequests) waiterCount(appID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.pending[appID]; ok {
		return p.waiters
	}
	return 0
}
