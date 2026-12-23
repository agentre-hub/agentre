package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStream_InterruptForwardsRPC 走一个完整 turn：start → interrupt → completed
// {status=interrupted}。验证：
//   - Interrupt 发出了 turn/interrupt RPC，参数 threadId/turnId 正确
//   - 服务端回 ack 后，发 turn/completed{status=interrupted}
//   - drain 看到 turn/completed 自然返回（不 emit error，emit Done）
func TestStream_InterruptForwardsRPC(t *testing.T) {
	turnStarted := make(chan struct{})
	interruptCaptured := make(chan rpcReq, 1)
	allowComplete := make(chan struct{})

	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondRPC(h, readRPCReq(t, sc), map[string]any{}) // initialize
		_ = readRPCReq(t, sc)                              // initialized notification
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thr-1"}})
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})
		close(turnStarted)

		interruptReq := readRPCReq(t, sc)
		assert.Equal(t, "turn/interrupt", interruptReq.Method)
		interruptCaptured <- interruptReq
		respondRPC(h, interruptReq, map[string]any{})

		<-allowComplete
		h.send(map[string]any{
			"method": "turn/completed",
			"params": map[string]any{
				"threadId": "thr-1",
				"turnId":   "turn-1",
				"turn":     map[string]any{"id": "turn-1", "status": "interrupted"},
			},
		})
	}

	client := New(WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := client.Stream(ctx, "long-job")
	require.NoError(t, err)

	select {
	case <-turnStarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("turn/start never completed")
	}

	select {
	case err := <-interruptStream(ctx, stream):
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatalf("Interrupt did not return")
	}

	select {
	case interruptReq := <-interruptCaptured:
		var got map[string]any
		require.NoError(t, json.Unmarshal(interruptReq.Params, &got))
		assert.Equal(t, map[string]any{
			"threadId": "thr-1",
			"turnId":   "turn-1",
		}, got, "codex-cli 0.145.0 TurnInterruptParams has exactly threadId + turnId")
	case <-time.After(2 * time.Second):
		t.Fatalf("turn/interrupt never captured")
	}
	close(allowComplete)

	// drain 自然退出且不 emit error
	sawError := false
	for stream.Next() {
		if ev := stream.Event(); ev.Kind == EventError {
			sawError = true
		}
	}
	assert.False(t, sawError, "interrupted turn should not emit EventError")
	require.NoError(t, stream.Close(ctx))
}

func interruptStream(ctx context.Context, stream *Stream) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- stream.Interrupt(ctx)
	}()
	return errCh
}

// TestStream_InterruptAfterTurnCompletedReturnsNoActive 验证：turn 已结束后调
// Interrupt 立即返 ErrNoActiveTurn（不发 RPC、不 panic）。
func TestStream_InterruptAfterTurnCompletedReturnsNoActive(t *testing.T) {
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondRPC(h, readRPCReq(t, sc), map[string]any{})
		_ = readRPCReq(t, sc)
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thr-1"}})
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})
		h.send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "turn": map[string]any{"id": "turn-1", "status": "completed"}}})
	}

	client := New(WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := client.Stream(ctx, "hi")
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Close(ctx))

	err = stream.Interrupt(ctx)
	require.ErrorIs(t, err, ErrNoActiveTurn)
}

// Given app-server never answers turn/interrupt, when the turn is asked to stop, then the request
// is on the wire and the caller is not held up waiting for the answer.
func TestStream_RequestInterruptDoesNotWaitForTheAnswer(t *testing.T) {
	captured := make(chan rpcReq, 1)
	returned := make(chan struct{})
	active := make(chan struct{})
	stream := runEvalStream(t, "request-interrupt", func(t *testing.T, h *fakeAppServerHandle, sc *bufio.Scanner, threadID, turnID string) {
		close(active)
		captured <- readRPCReq(t, sc)
		<-returned
		h.send(evalCompleted(threadID, turnID, "interrupted"))
	}, nil)
	<-active
	done := make(chan error, 1)
	go func() { done <- stream.RequestInterrupt() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("RequestInterrupt waited for the answer")
	}
	close(returned)
	drainEvalStream(stream, nil)

	req := <-captured
	assert.Equal(t, "turn/interrupt", req.Method)
	assert.JSONEq(t, `{"threadId":"thread-request-interrupt","turnId":"turn-request-interrupt"}`, string(req.Params))
	assert.Equal(t, TurnStateCanceled, stream.State())
	require.ErrorIs(t, stream.RequestInterrupt(), ErrNoActiveTurn)
}
