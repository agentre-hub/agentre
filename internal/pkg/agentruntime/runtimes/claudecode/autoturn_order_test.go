package claudecode

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// 带外轮交给消费方的那一刻，会话就显示为在跑、用户就能插话：必须先标记占用再交出，否则紧接着
// 的 Steer 会被当成「没有在跑的轮次」拒掉，空闲清扫也会把它看成空闲。
//
// 交出用的 channel 有缓冲，所以先用已经结束的轮把它填满，让下一轮停在「交出」这一步再看标记：
// 那一轮从来源里取走时，前面几轮都已经收尾，此后的占用只可能是它的。

// Given 没有人接自主续轮，When 一轮正等着交出，Then 主线已经标记为正忙、插话进得去。
func TestAutonomousTurns_MarksTheMainThreadBusyBeforeHandingTheTurnOver(t *testing.T) {
	src := make(chan *claudecode.AutoTurn, 5)
	r, a := newOutOfBandRuntime(t, 91, &fakeCCHandle{id: "fake-sid", autoTurns: src})
	turns := r.AutonomousTurns(91)
	for range cap(src) {
		events := make(chan claudecode.Event)
		close(events)
		src <- &claudecode.AutoTurn{Events: events, SessionID: "fake-sid"}
	}
	close(src)

	require.Eventually(t, func() bool { return len(src) == 0 && len(turns) == cap(turns) }, 2*time.Second, time.Millisecond)
	assert.Eventually(t, a.mainThreadBusy, 2*time.Second, time.Millisecond, "还没交出就要标记正忙")
	for turn := range turns {
		drainEvents(turn.Events)
	}
	assert.False(t, a.mainThreadBusy(), "收尾之后不再占用")
}

// Given 没有人接后台 subagent 活动轮，When 一轮正等着交出，Then 会话已经算忙，但主线仍空闲。
func TestSubagentActivity_MarksTheSessionBusyBeforeHandingTheActivityOver(t *testing.T) {
	src := make(chan *claudecode.SubagentActivity, 5)
	r, a := newOutOfBandRuntime(t, 92, &fakeCCHandle{id: "fake-sid", subagentActivity: src})
	activities := r.SubagentActivity(92)
	for range cap(src) {
		events := make(chan claudecode.Event)
		close(events)
		src <- &claudecode.SubagentActivity{ToolUseID: "tu-bg", Events: events, SessionID: "fake-sid"}
	}
	close(src)

	require.Eventually(t, func() bool { return len(src) == 0 && len(activities) == cap(activities) }, 2*time.Second, time.Millisecond)
	assert.Eventually(t, a.outOfBandActive, 2*time.Second, time.Millisecond, "还没交出就要算忙")
	assert.False(t, a.mainThreadBusy(), "活动轮不占主线")
	for activity := range activities {
		drainEvents(activity.Events)
	}
	assert.False(t, a.outOfBandActive(), "收尾之后不再占用")
}

// Given 一路只带用量的活动(不属于任何子代理),When 它正交给消费方,Then 会话不算忙,也不占「当前
// 活跃轮」:没有 AI 在干活,而紧接着那一轮的停止不能因此被当成过期的。
func TestSubagentActivity_UsageOnlyActivityIsNotWork(t *testing.T) {
	src := make(chan *claudecode.SubagentActivity, 1)
	r, a := newOutOfBandRuntime(t, 93, &fakeCCHandle{id: "fake-sid", subagentActivity: src})
	userTurn := a.nextTurnToken(agentruntime.TurnKindUser)
	events := make(chan claudecode.Event)
	src <- &claudecode.SubagentActivity{Events: events, SessionID: "fake-sid"}
	close(src)

	activity := <-r.SubagentActivity(93)
	assert.False(t, a.Busy())
	assert.Equal(t, userTurn, a.curTurnToken.Load())
	assert.Zero(t, activity.TurnToken)
	close(events)
	drainEvents(activity.Events)
}

func drainEvents(events <-chan agentruntime.Event) {
	for range events { //nolint:revive // 只要读到关闭
	}
}

// newOutOfBandRuntime 装一条已经起好进程的会话。
func newOutOfBandRuntime(t *testing.T, sessionID int64, handle *fakeCCHandle) (*Runtime, *claudeActive) {
	t.Helper()
	r := New()
	a := &claudeActive{handle: handle}
	r.cache.Put(sessionKey(sessionID), a)
	t.Cleanup(func() { r.cache.Remove(sessionKey(sessionID)) })
	return r, a
}
