package handlers_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// cardUpdatesRT 是报「轮外卡片更新」的 runtime(codex)。
type cardUpdatesRT struct {
	*fullRT
	updates chan agentruntime.SubagentCardUpdate
}

func (r cardUpdatesRT) SubagentCardUpdates(int64) <-chan agentruntime.SubagentCardUpdate {
	return r.updates
}

func codexCard(status, summary string) agentruntime.SubagentInfo {
	return agentruntime.SubagentInfo{
		TaskID: "child", Kind: agentruntime.SubagentKindLocalAgent, Status: status, Summary: summary, Mode: "single", ToolUses: 2,
		Runs: []agentruntime.SubagentRun{{ID: "child", Agent: "review", Status: status, Summary: summary}},
	}
}

func codexSpawn() []agentruntime.Event {
	return []agentruntime.Event{
		agentruntime.ToolCall{ID: "call-1", Name: "Agent", Input: json.RawMessage(`{"subagent_type":"review"}`)},
		agentruntime.SubagentStarted{ToolCallID: "call-1", Info: codexCard("running", "")},
	}
}

func cardUpdatesRig(t *testing.T) (*exitRig, cardUpdatesRT) {
	rig := newExitRig(t)
	rt := cardUpdatesRT{fullRT: rig.rt, updates: make(chan agentruntime.SubagentCardUpdate, 4)}
	rig.deps.Ctl = handlers.NewCtlSessions(func() string { return "" })
	rig.deps.RuntimeFor = func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt }
	rig.h = handlers.NewRuntimeHandlers(rig.deps)
	return rig, rt
}

// Given 派出子代理的那一轮已收口
// When runtime 交出它后来的步骤与结果
// Then 原消息里那张卡更新并以新的持久帧推给对端;步骤不写进转录(与 Claude 的空闲活动一致)
func TestRuntime_GivenSubagentOutlivesItsTurn_ThenItsCardIsUpdatedAndPushed(t *testing.T) {
	rig, rt := cardUpdatesRig(t)
	id := rig.run(t, rig.newProc(), codexSpawn()...)
	require.Equal(t, "running", rig.status(t, id, "call-1"))

	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "call-1", Events: []agentruntime.Event{
		agentruntime.ToolCall{ID: "c1", Name: "command_execution", Input: json.RawMessage(`{}`), ParentToolCallID: "call-1"},
		agentruntime.ToolResult{ToolCallID: "c1", Content: "ok", ParentToolCallID: "call-1"},
		agentruntime.SubagentDone{ToolCallID: "call-1", Info: codexCard("completed", "all good")},
	}}
	require.Eventually(t, func() bool { return rig.status(t, id, "call-1") == "completed" }, 5*time.Second, 5*time.Millisecond)
	card := rig.store.card(t, id, "call-1")
	assert.Equal(t, "all good", card.Summary)
	assert.Equal(t, 2, card.ToolUses)
	assert.Zero(t, rig.store.storedTypeCount(t, id, transcriptblocks.NestedToolUseBlock{}.Type()))
	require.Eventually(t, func() bool {
		statuses := rig.publishedStatuses("call-1")
		return len(statuses) > 0 && statuses[len(statuses)-1] == "completed"
	}, 5*time.Second, 5*time.Millisecond)

	// 跑完之后又被叫起。
	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "call-1", Events: []agentruntime.Event{
		agentruntime.SubagentStarted{ToolCallID: "call-1", Info: codexCard("running", "")},
	}}
	require.Eventually(t, func() bool { return rig.status(t, id, "call-1") == "running" }, 5*time.Second, 5*time.Millisecond)
	require.Len(t, rig.store.card(t, id, "call-1").Resumes, 1)
	close(rt.updates)
}

// Given 那一轮的事件 agentred 还没处理到派出子代理的那一条
// When 它的结果先从轮外的通道到了
// Then 等到那一轮收口再写,结果不丢
func TestRuntime_GivenSubagentResultOvertakesItsTurn_ThenItStillLandsOnTheCard(t *testing.T) {
	rig, rt := cardUpdatesRig(t)
	backlog := make(chan agentruntime.Event)
	rig.rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return backlog, &agentruntime.RunResult{}, nil
	}
	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "call-1", Events: []agentruntime.Event{
		agentruntime.SubagentDone{ToolCallID: "call-1", Info: codexCard("completed", "fast")},
	}}
	go func() {
		time.Sleep(50 * time.Millisecond) // 让更新先到
		for _, ev := range codexSpawn() {
			backlog <- ev
		}
		close(backlog)
	}()
	id := rig.run(t, rig.newProc())
	require.Eventually(t, func() bool {
		card := rig.store.card(t, id, "call-1")
		return card != nil && card.Status == "completed" && card.Summary == "fast"
	}, 5*time.Second, 5*time.Millisecond)
	close(rt.updates)
}

// Given 桌面端随这一轮附带了供应商凭据,派出的子代理比这一轮活得久(codex 没有自主续轮)
// When 这一轮收口
// Then 凭据留给还在跑的进程用;进程退出后才丢掉
func TestRuntime_SessionLeases_GivenSubagentsOutliveTheTurn_ThenTheProcessKeepsTheKey(t *testing.T) {
	events := make(chan agentruntime.Event)
	rt := cardUpdatesRT{fullRT: &fullRT{}, updates: make(chan agentruntime.SubagentCardUpdate)}
	rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return events, &agentruntime.RunResult{}, nil
	}
	rt.autoFn = func(int64) <-chan agentruntime.AutonomousTurn {
		none := make(chan agentruntime.AutonomousTurn)
		close(none)
		return none
	}
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 411, "desk-key")
	f.endTurn(t, events, 1)

	key, err := f.gatewayKey()
	require.NoError(t, err)
	assert.Equal(t, "desk-key", key)

	close(rt.updates)
	require.Eventually(t, func() bool { _, err := f.gatewayKey(); return err != nil }, 5*time.Second, 5*time.Millisecond)
}

// Given 派出子代理的那一轮收尾后,agentred 接着替排队的消息开了下一轮
// When 子代理的结果在这一轮跑着的时候到
// Then 结果写进原消息那张卡,这一轮的转录与它要回答的消息都不受影响
func TestRuntime_GivenHeldMessageRunsNext_WhenTheSubagentFinishes_ThenOnlyTheOriginalCardChanges(t *testing.T) {
	rig, rt := cardUpdatesRig(t)
	turns := newScriptedTurns(2)
	rig.rt.runFn = turns.run
	rig.rt.autoFn = func(int64) <-chan agentruntime.AutonomousTurn {
		none := make(chan agentruntime.AutonomousTurn)
		close(none)
		return none
	}
	rig.rt.drainFn = drainOnce(agentruntime.ConsumedSteer{QueuedID: "q1", Text: "next question"})
	_, err := rig.h.Run(context.Background(), claudeRunRequest(t, convID(exitConv)))
	require.NoError(t, err)
	for _, ev := range codexSpawn() {
		turns.turns[0].events <- ev
	}
	close(turns.turns[0].events)
	first := rig.store.awaitFinished(t)
	require.Eventually(t, func() bool { return len(rig.rt.runRequests()) == 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, "next question", rig.rt.runRequests()[1].UserText)

	turns.turns[1].events <- agentruntime.TextDelta{Text: "answer"}
	rt.updates <- agentruntime.SubagentCardUpdate{ToolCallID: "call-1", Events: []agentruntime.Event{
		agentruntime.SubagentDone{ToolCallID: "call-1", Info: codexCard("completed", "all good")},
	}}
	require.Eventually(t, func() bool { return rig.status(t, first, "call-1") == "completed" }, 5*time.Second, 5*time.Millisecond,
		"下一轮还在跑,不必等它结束")

	close(turns.turns[1].events)
	second := rig.store.awaitFinished(t)
	require.NotEqual(t, first, second)
	assert.Nil(t, rig.store.card(t, second, "call-1"))
	assert.Equal(t, "completed", rig.status(t, first, "call-1"), "下一轮收口不改写它")
	close(rt.updates)
}
