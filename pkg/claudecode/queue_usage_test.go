package claudecode

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 排队消息让一轮有了新的收场与开场方式:CLI 自己为它开一轮、那一轮被 user Turn 接走、now 让当前
// 轮提前收尾。不论哪一种,每次模型调用都恰好交出一次,累计读数首尾相接。

const usageModel = "claude-opus-5"

// callStart 是一次开了头的调用,callFrames 是一次完整的;input 是它的未命中缓存输入。用例给各次
// 调用的数各占一个十进制位,漏记与重复记都看得出来。
func callStart(id string, input int) string {
	return mainFrame(fmt.Sprintf(`{"type":"message_start","message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"output_tokens":0}}}`, id, usageModel, input))
}

func callFrames(id string, input int) []string {
	return []string{callStart(id, input), mainFrame(`{"type":"message_stop"}`)}
}

// spentResult 是累计花到 total 的收尾帧。
func spentResult(id string, total int, uuids ...string) string {
	return strings.TrimSuffix(resultFor(uuids...), "}") +
		fmt.Sprintf(`,"uuid":%q,"modelUsage":{%q:{"inputTokens":%d}}}`, id, usageModel, total)
}

// spending 按到达次序收下几路流里的用量。
type spending struct {
	calls    map[string]int // 每次调用交出了几次
	starts   int            // 「从 0 起算」报了几次
	readings []UsageTotals
}

func (s *spending) drain(t *testing.T, ch <-chan Event) {
	t.Helper()
	for {
		ev, ok := receive(t, ch)
		if !ok {
			return
		}
		switch {
		case ev.ModelCall != nil:
			if s.calls == nil {
				s.calls = map[string]int{}
			}
			s.calls[ev.ModelCall.ID]++
		case ev.UsageTotals != nil && len(ev.UsageTotals.Models) == 0:
			s.starts++
		case ev.UsageTotals != nil:
			s.readings = append(s.readings, *ev.UsageTotals)
		}
	}
}

// require 核对:ids 各交出一次;每份读数接着上一份,并且恰好等于到它为止带来的主线调用之和 ——
// 多出来的会被当成子代理的用量,少了的会记两次。
func (s *spending) require(t *testing.T, total int, ids ...string) {
	t.Helper()
	want := map[string]int{}
	for _, id := range ids {
		want[id] = 1
	}
	assert.Equal(t, want, s.calls)
	require.NotEmpty(t, s.readings)
	seen, sum, last := map[string]bool{}, 0, TokenCounts{}
	for _, r := range s.readings {
		for _, call := range r.Calls {
			if !seen[call.ID] {
				seen[call.ID] = true
				sum += call.InputTokens
			}
		}
		require.Len(t, r.Models, 1)
		assert.Equal(t, &last, r.Models[0].Before)
		last = r.Models[0].Total
		assert.Equal(t, sum, last.InputTokens)
	}
	assert.Equal(t, total, last.InputTokens)
}

func newFreshQueueCLI(t *testing.T) *queueCLI {
	c := newQueueCLI(t)
	c.sess.usage = usageMeter{process: "p", fresh: true}
	return c
}

func TestQueueUsage_EachCallIsReportedOnce(t *testing.T) {
	// begin 起一轮,花掉一次调用;排上 u1。
	begin := func(t *testing.T, p QueuePriority) (*queueCLI, <-chan Event) {
		c := newFreshQueueCLI(t)
		ch := c.startedTurn("go")
		c.emit(callFrames("m1", 1)...)
		c.enqueue("u1", "x", p)
		return c, ch
	}
	for _, order := range [][]string{{initFrame, replayFrame("u1", "x")}, {replayFrame("u1", "x"), initFrame}} {
		t.Run("the CLI opens a turn for it", func(t *testing.T) {
			c, ch := begin(t, PriorityLater)
			c.emit(spentResult("r1", 1))
			c.emit(order...)
			c.emit(callFrames("m2", 10)...)
			c.emit(spentResult("r2", 11, "u1"))
			var got spending
			got.drain(t, ch)
			got.drain(t, c.nextAutoTurn().Events)
			got.require(t, 11, "m1", "m2")
			assert.Equal(t, 1, got.starts)
		})
	}
	t.Run("now cuts the running call short", func(t *testing.T) {
		c, ch := begin(t, PriorityNow)
		c.emit(callStart("m2", 10), spentResult("r1", 11))
		c.emit(replayFrame("u1", "x"), initFrame)
		c.emit(callFrames("m3", 100)...)
		c.emit(spentResult("r2", 111, "u1"))
		var got spending
		got.drain(t, ch)
		got.drain(t, c.nextAutoTurn().Events)
		got.require(t, 111, "m1", "m2", "m3")
	})
	t.Run("a user turn is read inside the queued one, which gets no result", func(t *testing.T) {
		c, ch := begin(t, PriorityLater)
		c.emit(spentResult("r1", 1))
		mine := c.turn("mine")
		uuid, _ := c.expect()["uuid"].(string)
		c.emit(initFrame, replayFrame("u1", "x"))
		c.emit(callFrames("m2", 10)...)
		c.emit(callStart("m3", 100), replayFrame(uuid, "mine"))
		c.emit(callFrames("m4", 1000)...)
		c.emit(spentResult("r2", 1111, "u1", uuid))
		var got spending
		got.drain(t, ch)
		got.drain(t, c.nextAutoTurn().Events)
		got.drain(t, mine)
		got.require(t, 1111, "m1", "m2", "m3", "m4")
	})
	t.Run("the user stops the turn and the message runs after it", func(t *testing.T) {
		c := newFreshQueueCLI(t)
		ctx, cancel := context.WithCancel(context.Background())
		ch, err := c.sess.Turn(ctx, "go")
		require.NoError(t, err)
		c.expect()
		c.emit(initFrame)
		c.emit(callFrames("m1", 1)...)
		var got spending
		for range 3 { // init、起点、m1:放弃之前送到的
			ev, _ := receive(t, ch)
			got.starts += btoi(ev.UsageTotals != nil)
			if ev.ModelCall != nil {
				got.calls = map[string]int{ev.ModelCall.ID: 1}
			}
		}
		c.enqueue("u1", "x", PriorityLater)
		cancel()
		require.Eventually(t, func() bool {
			c.sess.sinkMu.Lock()
			defer c.sess.sinkMu.Unlock()
			return c.sess.active.abandoned.Load()
		}, queueTestWait, time.Millisecond)
		c.emit(callStart("m2", 10), spentResult("r1", 11))
		got.drain(t, ch)
		aside, _ := receive(t, c.sess.SubagentActivity())
		got.drain(t, aside.Events) // 被打断的那次调用与收尾读数
		c.emit(replayFrame("u1", "x"), initFrame)
		c.emit(callFrames("m3", 100)...)
		c.emit(spentResult("r2", 111, "u1"))
		got.drain(t, c.nextAutoTurn().Events)
		got.require(t, 111, "m1", "m2", "m3")
		assert.Equal(t, 1, got.starts)
	})
}

// 会话的第一轮就是 CLI 为排队消息开的:「从 0 起算」只在开头报一次。之后的 init 再报一次的话,
// 记账那边会把已经入账的调用当成起点之前的,整份累计值再算一遍。
func TestQueueUsage_AFreshSessionStartsCountingOnce(t *testing.T) {
	c := newFreshQueueCLI(t)
	c.enqueue("u1", "x", PriorityLater)
	c.emit(initFrame, replayFrame("u1", "x"))
	c.emit(callFrames("m1", 1)...)
	c.emit(initFrame) // 一轮里会再来一帧 init
	c.emit(callFrames("m2", 10)...)
	c.emit(spentResult("r1", 11, "u1"))
	var got spending
	got.drain(t, c.nextAutoTurn().Events)
	got.require(t, 11, "m1", "m2")
	assert.Equal(t, 1, got.starts)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
