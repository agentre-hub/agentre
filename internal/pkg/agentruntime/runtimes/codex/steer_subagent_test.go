package codex

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// 子代理与目标自己开的轮次都活得比派出它们的那一轮久。运行中发消息让主线多了几种收场与开场,
// 它们照旧各走各的:回执只认主线,卡片接着更新,每次调用记一笔。

// raw 发一条通知,线程与轮号由用例写在 params 里。
func (s *fakeAppServer) raw(method string, params map[string]any) {
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	p.send(map[string]any{"method": method, "params": params})
}

func itemParams(thread, turn string, item map[string]any) map[string]any {
	return map[string]any{"threadId": thread, "turnId": turn, "item": item}
}

func usageParams(thread, turn string, total, last int) map[string]any {
	tokens := func(n int) map[string]any { return map[string]any{"totalTokens": n, "inputTokens": n} }
	return map[string]any{"threadId": thread, "turnId": turn, "tokenUsage": map[string]any{"total": tokens(total), "last": tokens(last)}}
}

// spawn 让主线派出子代理 child,它随即在跑。
func (s *fakeAppServer) spawn() {
	turn := s.current()
	s.notify("item/started", turn, map[string]any{"item": map[string]any{
		"type": "subAgentActivity", "id": "call-1", "kind": "started", "agentThreadId": "child", "agentPath": "/root/review",
	}})
	s.raw("turn/started", map[string]any{"threadId": "child", "turn": map[string]any{"id": "child-turn", "status": "inProgress"}})
}

// childStep 是子代理的一步:它的线程里也有用户消息,编号与主线的插话相同也不算主线读到了。
func (s *fakeAppServer) childStep(clientID, itemID string, total, last int) {
	s.raw("item/completed", itemParams("child", "child-turn", map[string]any{
		"type": "userMessage", "id": "u-" + itemID, "clientId": clientID, "content": []serverInput{{Type: "text", Text: "from the parent"}},
	}))
	s.raw("item/completed", itemParams("child", "child-turn", map[string]any{
		"type": "commandExecution", "id": itemID, "command": "ls", "cwd": "/w", "status": "completed", "aggregatedOutput": "ok", "exitCode": 0,
	}))
	s.raw("thread/tokenUsage/updated", usageParams("child", "child-turn", total, last))
}

func (s *fakeAppServer) childDone() {
	s.raw("item/completed", itemParams("child", "child-turn", map[string]any{"type": "agentMessage", "id": "m1", "text": "all good"}))
	s.raw("turn/completed", map[string]any{"threadId": "child", "turn": map[string]any{"id": "child-turn", "status": "completed", "durationMs": 1500}})
}

// watched 是宿主从一条会话里收到的全部东西,按来路分开。
type watched struct {
	h       *steerTurn
	cards   <-chan agentruntime.SubagentCardUpdate
	outside <-chan agentruntime.SubagentActivity
	spent   map[string]int64 // 去重标识 → 输入 token
	twice   []string
}

func watch(h *steerTurn) *watched {
	return &watched{
		h: h, cards: h.rt.SubagentCardUpdates(steerTestSess), outside: h.rt.SubagentActivity(steerTestSess), spent: map[string]int64{},
	}
}

func (w *watched) book(ev agentruntime.Event) {
	report, ok := ev.(agentruntime.UsageReported)
	if !ok {
		return
	}
	for _, e := range report.Entries {
		if _, seen := w.spent[e.DedupeID]; seen {
			w.twice = append(w.twice, e.DedupeID)
		}
		w.spent[e.DedupeID] = e.Tokens.Input
	}
}

// turn 抽干一轮。
func (w *watched) turn(events <-chan agentruntime.Event) []agentruntime.Event {
	w.h.t.Helper()
	var got []agentruntime.Event
	deadline := time.After(peerWait)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return got
			}
			w.book(ev)
			got = append(got, ev)
		case <-deadline:
			w.h.t.Fatal("the turn did not end")
		}
	}
}

// requireSpent 等轮外的用量到齐,核对总数且没有重复。
func (w *watched) requireSpent(want int64) {
	w.h.t.Helper()
	total := func() (sum int64) {
		for _, n := range w.spent {
			sum += n
		}
		return sum
	}
	deadline := time.After(peerWait)
	for total() < want {
		select {
		case act := <-w.outside:
			for ev := range act.Events {
				w.book(ev)
			}
		case <-deadline:
			require.Equal(w.h.t, want, total())
		}
	}
	assert.Equal(w.h.t, want, total())
	assert.Empty(w.h.t, w.twice)
}

// cardEnds 等到卡片收尾,交回它最后的样子。
func (w *watched) cardEnds() agentruntime.SubagentInfo {
	w.h.t.Helper()
	deadline := time.After(peerWait)
	for {
		select {
		case update := <-w.cards:
			assert.Equal(w.h.t, "call-1", update.ToolCallID)
			for _, ev := range update.Events {
				if done, ok := ev.(agentruntime.SubagentDone); ok {
					return done.Info
				}
			}
		case <-deadline:
			w.h.t.Fatal("the card never finished")
		}
	}
}

func consumedIn(events []agentruntime.Event) []string {
	var got []string
	for _, ev := range events {
		if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
			got = append(got, ids(consumed.Steers)...)
		}
	}
	return got
}

func hasCardEvent(events []agentruntime.Event) bool {
	for _, ev := range events {
		switch ev.(type) {
		case agentruntime.SubagentStarted, agentruntime.SubagentProgress, agentruntime.SubagentDone:
			return true
		}
	}
	return false
}

func (h *steerTurn) resend(text string) <-chan agentruntime.Event {
	h.t.Helper()
	events, _, err := h.rt.Run(context.Background(), steerRunRequest(h.t, text))
	require.NoError(h.t, err)
	assert.Equal(h.t, text, h.server.Prompt(h.t).Text)
	return events
}

func TestSubagent_GoesOnThroughAMessageSentAtOnce(t *testing.T) {
	h := startSteerTurn(t)
	w := watch(h)
	h.server.spawn()
	h.mustSend(insert, "m", "message")
	h.mustSend(after, "later", "later")
	h.server.childStep("m", "c1", 1, 1)
	h.server.Spend(t, 10)
	_, err := h.change("m", now)
	require.NoError(t, err)
	h.server.Stopped(t)

	first := w.turn(h.events)
	assert.True(t, hasCardEvent(first), "派出它的那一轮里显示成卡片")
	assert.Empty(t, consumedIn(first), "子代理线程里的编号不是主线的回执")
	assert.True(t, h.result.Preempted)
	assert.Equal(t, []string{"m"}, h.drain())

	resent := h.resend("message")
	h.server.childStep("later", "c2", 101, 100)
	h.server.Spend(t, 1000)
	h.server.childDone()
	info := w.cardEnds()
	assert.Equal(t, "completed", info.Status, "停下主线不等于停下子代理")
	assert.Equal(t, 2, info.ToolUses)
	h.server.Finish(t)
	second := w.turn(resent)
	assert.False(t, hasCardEvent(second), "上一轮的卡片不混进重发的这一轮")
	assert.Empty(t, consumedIn(second))
	assert.Equal(t, []string{"later"}, h.drain())
	w.requireSpent(1111)
}

func TestSubagent_GoesOnAfterAStop(t *testing.T) {
	h := startSteerTurn(t)
	w := watch(h)
	h.server.spawn()
	h.mustSend(insert, "m", "message")
	h.server.childStep("m", "c1", 1, 1)
	_, err := h.rt.Abort(context.Background(), steerTestSess, 0)
	require.NoError(t, err)
	h.server.Stopped(t)
	assert.Empty(t, consumedIn(w.turn(h.events)))
	assert.Empty(t, h.drain(), "停止之后没读到的交还给用户")

	h.server.childStep("m", "c2", 11, 10)
	h.server.childDone()
	assert.Equal(t, "completed", w.cardEnds().Status)
	w.requireSpent(11)
}

// 目标让 CLI 在主线结束之后自己开了一轮:它的内容与回执都不算进随后重发的那一轮,用量照记。
func TestGoalTurn_BetweenATurnAndTheResentOne(t *testing.T) {
	h := startSteerTurn(t)
	w := watch(h)
	h.mustSend(after, "later", "later")
	h.server.Spend(t, 1)
	h.server.Finish(t)
	w.turn(h.events)
	assert.Equal(t, []string{"later"}, h.drain())

	goal := &serverTurn{id: "goal-1"}
	h.server.notify("turn/started", goal, map[string]any{"turn": map[string]any{"id": goal.id, "status": "inProgress"}})
	h.server.echo(goal, serverSteer{clientID: "later", input: []serverInput{{Type: "text", Text: "goal"}}})
	h.server.notify("item/completed", goal, map[string]any{"item": map[string]any{"type": "agentMessage", "id": "g1", "text": "goal reply"}})
	h.server.mu.Lock()
	h.server.spent += 10
	h.server.mu.Unlock()
	h.server.raw("thread/tokenUsage/updated", usageParams("thr", goal.id, 11, 10))
	h.server.notify("turn/completed", goal, map[string]any{"turn": map[string]any{"id": goal.id, "status": "completed"}})

	resent := h.resend("later")
	h.server.Spend(t, 100)
	h.server.Finish(t)
	events := w.turn(resent)
	assert.Empty(t, consumedIn(events))
	assert.NotContains(t, events, agentruntime.Event(agentruntime.TextDelta{Text: "goal reply"}))
	w.requireSpent(111)
}
