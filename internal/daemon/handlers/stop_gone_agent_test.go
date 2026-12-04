package handlers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 规格 2026-12-01「什么时候处理」→ 点「停止」而 agent 已经不在时(agentred 一侧):桌面端的停止
// 只带 task_id。agentred 的 agent 已不在时,按 task_id 找到那张卡,按「任务的最终状态」收尾、取号
// 并推给对端,然后才回答;回答仍是「没有活跃轮次」,桌面端据此不再自己改卡(远端的卡归 agentred,
// 它的状态随推过去的持久帧到达)。收尾落库失败时回答那个错误。agent 还在时行为不变。

// taskCards 是 SubagentTaskCardPort 的内存实现:task_id → tool_call_id。
type taskCards struct {
	ids   map[string]string
	err   error
	asked []string
}

func (c *taskCards) FindSubagentCardByTaskID(_ context.Context, _, taskID string) (string, error) {
	c.asked = append(c.asked, taskID)
	return c.ids[taskID], c.err
}

type stopGoneRig struct {
	h        *handlers.RuntimeHandlers
	rt       *fullRT
	notif    *recordingOutbound
	store    *cardTranscript
	settler  *cardSettler
	tasks    *taskCards
	cardMsgs int64
}

// newStopGoneRig 让 convID(5) 被这条连接认下(桌面端那一轮早已结束、停止前重新接管了会话),
// 库里有一张 task_id 为 t1 的卡。
func newStopGoneRig(t *testing.T, status, kind string, stopErr error) *stopGoneRig {
	t.Helper()
	store := newCardTranscript()
	rig := &stopGoneRig{
		rt:      &fullRT{stopBgErr: stopErr},
		notif:   newRecordingOutbound(),
		store:   store,
		settler: &cardSettler{store: store},
		tasks:   &taskCards{ids: map[string]string{"t1": "tu1"}},
	}
	rig.cardMsgs = seedCard(t, store, status, kind)
	sess := newRecordingSessions()
	rig.h = handlers.NewRuntimeHandlers(handlers.RuntimeDeps{
		NotifyFor: rig.notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: store, SubagentCards: store, CardSettle: rig.settler, TaskCards: rig.tasks,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rig.rt },
	})
	rig.h.Adopt(context.Background(), convID(5), engine_profile_entity.TypeClaudeCode)
	return rig
}

func (r *stopGoneRig) stop(taskID string) error {
	_, err := r.h.StopBackgroundTask(context.Background(), &agentrewire.RuntimeStopBackgroundTaskRequest{
		ConversationId: convID(5), TaskId: taskID,
	})
	return err
}

func (r *stopGoneRig) publishedCards() []agentruntime.SubagentDone {
	var out []agentruntime.SubagentDone
	for _, f := range r.notif.snapshot() {
		frame, ok := f.params.(*wire.EventFrame)
		if f.method != wire.NotifyEvent || !ok || frame.Preview {
			continue
		}
		if done, ok := frame.Event.(agentruntime.SubagentDone); ok {
			out = append(out, done)
		}
	}
	return out
}

func TestStopBackgroundTask_GivenAgentGone(t *testing.T) {
	t.Run("Given a running command card, When stopped, Then the card becomes unknown and is published before the reply", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", agentruntime.ErrNoActiveTurn)

		err := rig.stop("t1")

		require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn, "桌面端据此不再自己改卡")
		assert.Equal(t, "unknown", rig.store.card(t, rig.cardMsgs, "tu1").Status)
		published := rig.publishedCards()
		require.Len(t, published, 1, "回答之前那张卡的改动已经推出去")
		assert.Equal(t, "tu1", published[0].ToolCallID)
		assert.Equal(t, "unknown", published[0].Info.Status)
		assert.Positive(t, rig.store.seq, "改动取了新的持久序号")
	})

	t.Run("Given a waiting subagent card, When stopped, Then the card becomes canceled", func(t *testing.T) {
		rig := newStopGoneRig(t, "waiting", "local_agent", agentruntime.ErrNoActiveTurn)

		require.ErrorIs(t, rig.stop("t1"), agentruntime.ErrNoActiveTurn)

		assert.Equal(t, "canceled", rig.store.card(t, rig.cardMsgs, "tu1").Status)
		require.Len(t, rig.publishedCards(), 1)
	})

	t.Run("Given the save fails, When stopped, Then the save error is the reply", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", agentruntime.ErrNoActiveTurn)
		rig.settler.err = errors.New("database is locked")

		err := rig.stop("t1")

		require.ErrorContains(t, err, "database is locked")
		assert.NotErrorIs(t, err, agentruntime.ErrNoActiveTurn, "落库失败不能被当成「已停」")
		assert.Empty(t, rig.publishedCards())
	})

	t.Run("Given finding the card fails, When stopped, Then that error is the reply", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", agentruntime.ErrNoActiveTurn)
		rig.tasks.err = errors.New("database is locked")

		err := rig.stop("t1")

		require.ErrorContains(t, err, "database is locked")
		assert.Zero(t, rig.settler.calls)
	})

	t.Run("Given the card already has a result, When stopped, Then nothing is written or published", func(t *testing.T) {
		rig := newStopGoneRig(t, "completed", "local_bash", agentruntime.ErrNoActiveTurn)

		require.ErrorIs(t, rig.stop("t1"), agentruntime.ErrNoActiveTurn)

		assert.Equal(t, "completed", rig.store.card(t, rig.cardMsgs, "tu1").Status)
		assert.Empty(t, rig.publishedCards())
		assert.Zero(t, rig.store.seq)
	})

	t.Run("Given no card of that task, When stopped, Then nothing is settled", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", agentruntime.ErrNoActiveTurn)

		require.ErrorIs(t, rig.stop("t-unknown"), agentruntime.ErrNoActiveTurn)

		assert.Zero(t, rig.settler.calls)
		assert.Equal(t, "running", rig.store.card(t, rig.cardMsgs, "tu1").Status)
	})
}

func TestStopBackgroundTask_GivenAgentAlive_ThenCardsAreLeftToTheAgent(t *testing.T) {
	t.Run("When the agent stops the task, Then success and no card is settled", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", nil)

		require.NoError(t, rig.stop("t1"))

		assert.Equal(t, []stopBgCall{{sid: handlers.RuntimeSessionKey(convID(5)), taskID: "t1"}}, rig.rt.stopBgCalls)
		assert.Empty(t, rig.tasks.asked)
		assert.Equal(t, "running", rig.store.card(t, rig.cardMsgs, "tu1").Status)
	})

	t.Run("When the agent rejects the stop, Then its error is the reply and no card is settled", func(t *testing.T) {
		rig := newStopGoneRig(t, "running", "local_bash", errors.New("task not found"))

		require.ErrorContains(t, rig.stop("t1"), "task not found")

		assert.Empty(t, rig.tasks.asked)
		assert.Equal(t, "running", rig.store.card(t, rig.cardMsgs, "tu1").Status)
	})
}
