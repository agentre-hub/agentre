package codex

import (
	"bufio"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

func breakdown(input, cached, write, output int) map[string]any {
	return map[string]any{
		"inputTokens": input, "cachedInputTokens": cached, "cacheWriteInputTokens": write,
		"outputTokens": output, "reasoningOutputTokens": 0, "totalTokens": input + output,
	}
}

func usageFrame(threadID, turnID string, total, last map[string]any) map[string]any {
	return map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{
		"threadId": threadID, "turnId": turnID,
		"tokenUsage": map[string]any{"total": total, "last": last},
	}}
}

func turnDone(turnID string) map[string]any {
	return map[string]any{"method": "turn/completed", "params": map[string]any{
		"threadId": "thread-main", "turnId": turnID, "turn": map[string]any{"id": turnID, "status": "completed"},
	}}
}

// usageSession 起一个假 app-server:应答握手与 thread/start(或 resume),之后每个 turn/start
// 依次回放 turns 里的一组帧;after 在全部轮次之后发出。
func usageSession(t *testing.T, after []map[string]any, turns ...[]map[string]any) *Session {
	t.Helper()
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thread-main"}, "model": "gpt-main"})
		for i, frames := range turns {
			req := readRPCReq(t, sc)
			respondRPC(h, req, map[string]any{"turn": map[string]any{"id": "turn-" + string(rune('1'+i))}})
			for _, f := range frames {
				h.send(f)
			}
		}
		for _, f := range after {
			h.send(f)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	sess, err := New(WithAppServerRunnerForTesting(runner)).OpenSession(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close(context.Background()) })
	return sess
}

// runTurn 跑一轮,交回主线与子线程各自的用量。
func runTurn(t *testing.T, sess *Session) (main, child []ModelCall, kinds []EventKind) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := sess.Stream(ctx, "go")
	require.NoError(t, err)
	for stream.Next() {
		ev := stream.Event()
		kinds = append(kinds, ev.Kind)
		if ev.Call == nil {
			continue
		}
		if ev.Kind == EventModelCall {
			child = append(child, *ev.Call)
		} else {
			main = append(main, *ev.Call)
		}
	}
	require.NoError(t, stream.Err())
	return main, child, kinds
}

func TestUsage_MainLineCountsEachCallOnce(t *testing.T) {
	first := breakdown(1000, 600, 100, 50)
	second := breakdown(2500, 1700, 100, 80)
	sess := usageSession(t, nil, []map[string]any{
		usageFrame("thread-main", "turn-1", first, first),
		usageFrame("thread-main", "turn-1", first, first), // 同一条通知又来一次
		usageFrame("thread-main", "turn-1", second, breakdown(1500, 1100, 0, 30)),
		// 压缩之后的估算帧:累计值不动,last 只有 totalTokens
		usageFrame("thread-main", "turn-1", second, map[string]any{"totalTokens": 900}),
		turnDone("turn-1"),
	})

	main, child, _ := runTurn(t, sess)

	require.Len(t, main, 2)
	assert.Empty(t, child)
	assert.Equal(t, "gpt-main", main[0].Model)
	assert.False(t, main[0].Subagent)
	assert.Equal(t, usage.Tokens{Input: 300, CacheRead: 600, CacheWrite5m: 100, Output: 50}, main[0].Tokens)
	assert.Equal(t, usage.Tokens{Input: 400, CacheRead: 1100, Output: 30}, main[1].Tokens)
	assert.NotEqual(t, main[0].ID, main[1].ID)
}

func TestUsage_ReplayOnResumeIsNotRecordedAndHistoryIsNotCounted(t *testing.T) {
	history := breakdown(90000, 80000, 0, 4000)
	sess := usageSession(t, nil, []map[string]any{
		// 恢复会话时 app-server 重发上一轮的用量,轮号是旧的
		usageFrame("thread-main", "turn-old", history, breakdown(5000, 4000, 0, 200)),
		usageFrame("thread-main", "turn-1", breakdown(96000, 85000, 0, 4100), breakdown(6000, 5000, 0, 100)),
		turnDone("turn-1"),
	})

	main, _, _ := runTurn(t, sess)

	require.Len(t, main, 1)
	assert.Equal(t, usage.Tokens{Input: 1000, CacheRead: 5000, Output: 100}, main[0].Tokens)
}

func TestUsage_FirstFrameOfAThreadWithHistoryCountsOnlyTheCall(t *testing.T) {
	sess := usageSession(t, nil, []map[string]any{
		usageFrame("thread-main", "turn-1", breakdown(96000, 85000, 0, 4100), breakdown(6000, 5000, 0, 100)),
		turnDone("turn-1"),
	})

	main, _, _ := runTurn(t, sess)

	require.Len(t, main, 1)
	assert.Equal(t, usage.Tokens{Input: 1000, CacheRead: 5000, Output: 100}, main[0].Tokens)
}

// 中间漏了一条通知:下一次按累计值的增长记,不丢。
func TestUsage_MissedNotificationIsRecoveredFromTheTotal(t *testing.T) {
	sess := usageSession(t, nil, []map[string]any{
		usageFrame("thread-main", "turn-1", breakdown(1000, 0, 0, 50), breakdown(1000, 0, 0, 50)),
		usageFrame("thread-main", "turn-1", breakdown(3500, 1000, 0, 120), breakdown(1500, 800, 0, 30)),
		turnDone("turn-1"),
	})

	main, _, _ := runTurn(t, sess)

	require.Len(t, main, 2)
	assert.Equal(t, usage.Tokens{Input: 1500, CacheRead: 1000, Output: 70}, main[1].Tokens)
}

func TestUsage_ChildThreadUsageFlowsAndNothingElseDoes(t *testing.T) {
	childTotal := breakdown(700, 200, 0, 40)
	sess := usageSession(t, nil, []map[string]any{
		{"method": "thread/started", "params": map[string]any{"thread": map[string]any{
			"id": "thread-child", "model": "gpt-child", "parentThreadId": "thread-main"}}},
		{"method": "item/agentMessage/delta", "params": map[string]any{
			"threadId": "thread-child", "turnId": "turn-child", "itemId": "m", "delta": "child says"}},
		{"method": "item/started", "params": map[string]any{
			"threadId": "thread-child", "turnId": "turn-child",
			"item": map[string]any{"type": "commandExecution", "id": "c1", "command": "ls"}}},
		usageFrame("thread-child", "turn-child", childTotal, childTotal),
		usageFrame("thread-child", "turn-child", childTotal, childTotal),
		usageFrame("thread-unknown-model", "turn-x", childTotal, childTotal),
		turnDone("turn-1"),
	})

	main, child, kinds := runTurn(t, sess)

	assert.Empty(t, main)
	require.Len(t, child, 2)
	assert.Equal(t, "gpt-child", child[0].Model)
	assert.Empty(t, child[1].Model, "子线程模型不知道就留空")
	assert.True(t, child[0].Subagent)
	assert.Equal(t, usage.Tokens{Input: 500, CacheRead: 200, Output: 40}, child[0].Tokens)
	assert.NotEqual(t, child[0].ID, child[1].ID)
	assert.ElementsMatch(t, []EventKind{EventModelCall, EventModelCall, EventDone}, kinds)
}

// 子线程比这一轮活得久:用量经会话级出口交出。
func TestUsage_ChildThreadOutlivingTheTurnIsDeliveredBySession(t *testing.T) {
	total := breakdown(700, 200, 0, 40)
	release := make(chan struct{})
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thread-main"}})
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1"}})
		h.send(turnDone("turn-1"))
		<-release
		h.send(usageFrame("thread-child", "turn-child", total, total))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := New(WithAppServerRunnerForTesting(runner)).OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	_, child, _ := runTurn(t, sess)
	require.Empty(t, child)
	close(release)

	select {
	case <-sess.ChildCallSignal():
	case <-ctx.Done():
		t.Fatal("子线程用量没有通知")
	}
	calls := sess.TakeChildCalls()
	require.Len(t, calls, 1)
	assert.True(t, calls[0].Subagent)
	assert.Empty(t, sess.TakeChildCalls(), "取走之后不再交出")
}
