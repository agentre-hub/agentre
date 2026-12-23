package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 帧的形状与顺序都是 codex-cli 0.172.0 实测:新的一套工具报 subAgentActivity,旧的一套报
// collabAgentToolCall;子线程自己的 turn/started、item/*、turn/completed 两套相同。

func note(method string, params map[string]any) map[string]any {
	return map[string]any{"method": method, "params": params}
}

func mainItem(method string, item map[string]any) map[string]any {
	return note(method, map[string]any{"threadId": "thread-main", "turnId": "turn-1", "item": item})
}

func childItem(method, thread string, item map[string]any) map[string]any {
	return note(method, map[string]any{"threadId": thread, "turnId": "t-" + thread, "item": item})
}

func agentActivity(kind, thread string) map[string]any {
	return map[string]any{
		"type": "subAgentActivity", "id": "call-" + kind + "-" + thread, "kind": kind,
		"agentThreadId": thread, "agentPath": "/root/" + thread, "model": "gpt-child",
	}
}

// spawnV2 新的一套:started / completed 两帧都带 kind=started。
func spawnV2(thread string) []map[string]any {
	return []map[string]any{
		mainItem("item/started", agentActivity("started", thread)),
		mainItem("item/completed", agentActivity("started", thread)),
	}
}

// spawnV1 旧的一套:子线程 id 与模型只在完成帧里。
func spawnV1(thread string) []map[string]any {
	item := func(status string, receivers ...string) map[string]any {
		return map[string]any{
			"type": "collabAgentToolCall", "id": "call-started-" + thread, "tool": "spawnAgent", "status": status,
			"senderThreadId": "thread-main", "receiverThreadIds": receivers, "prompt": "review it", "model": "gpt-child",
		}
	}
	return []map[string]any{
		mainItem("item/started", item("inProgress")),
		mainItem("item/completed", item("completed", thread)),
	}
}

func childStarted(thread string) map[string]any {
	return note("turn/started", map[string]any{"threadId": thread, "turn": map[string]any{"id": "t-" + thread, "status": "inProgress"}})
}

func childDone(thread, status string, errMsg any) map[string]any {
	turn := map[string]any{"id": "t-" + thread, "status": status, "durationMs": 1500}
	if errMsg != nil {
		turn["error"] = map[string]any{"message": errMsg}
	}
	return note("turn/completed", map[string]any{"threadId": thread, "turn": turn})
}

func childSays(thread, text string) map[string]any {
	return childItem("item/completed", thread, map[string]any{"type": "agentMessage", "id": "m-" + thread, "text": text})
}

func childCommand(thread, id string) []map[string]any {
	item := map[string]any{"type": "commandExecution", "id": id, "command": "ls", "cwd": "/w", "status": "completed", "aggregatedOutput": "ok"}
	return []map[string]any{childItem("item/started", thread, item), childItem("item/completed", thread, item)}
}

// agentServer 起一个假 app-server,握手与 thread/start 之后交给 rest。
func agentServer(t *testing.T, rest func(*testing.T, *fakeAppServerHandle, *bufio.Scanner)) *Session {
	t.Helper()
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thread-main"}, "model": "gpt-main"})
		rest(t, h, sc)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	sess, err := New(WithAppServerRunnerForTesting(runner)).OpenSession(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close(context.Background()) })
	return sess
}

func sendAll(h *fakeAppServerHandle, fs []map[string]any) {
	for _, f := range fs {
		h.send(f)
	}
}

func frames(groups ...any) []map[string]any {
	var out []map[string]any
	for _, g := range groups {
		switch v := g.(type) {
		case map[string]any:
			out = append(out, v)
		case []map[string]any:
			out = append(out, v...)
		}
	}
	return out
}

// agentTrace 把与子代理有关的事件压成一行一条。
func agentTrace(evs []Event) []string {
	var out []string
	for _, ev := range evs {
		switch {
		case ev.Agent != nil && ev.Tool != nil:
			out = append(out, string(ev.Kind)+" "+ev.Tool.ID+" in "+ev.Agent.CallID)
		case ev.Agent != nil:
			out = append(out, string(ev.Kind)+" "+ev.Agent.CallID+" "+ev.Agent.Status+" "+ev.Agent.Message)
		case ev.Tool != nil:
			out = append(out, string(ev.Kind)+" "+ev.Tool.Name)
		}
	}
	return out
}

func turnEvents(t *testing.T, sess *Session) []Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := sess.Stream(ctx, "go")
	require.NoError(t, err)
	var evs []Event
	for stream.Next() {
		evs = append(evs, stream.Event())
	}
	return evs
}

// lateAgentEvents 收这一轮之后的子代理更新,直到收到 finished 条完成。
func lateAgentEvents(t *testing.T, sess *Session, finished int) []Event {
	t.Helper()
	var evs []Event
	deadline := time.After(5 * time.Second)
	for {
		evs = append(evs, sess.TakeAgentEvents()...)
		n := 0
		for _, ev := range evs {
			if ev.Kind == EventAgentFinished {
				n++
			}
		}
		if n >= finished {
			return evs
		}
		select {
		case <-sess.AgentSignal():
		case <-deadline:
			t.Fatalf("等不到子代理收尾,已收到 %v", agentTrace(evs))
		}
	}
}

func TestAgentRun_FinishesInsideTheTurn(t *testing.T) {
	for name, spawn := range map[string]func(string) []map[string]any{"activity": spawnV2, "collab v1": spawnV1} {
		t.Run(name, func(t *testing.T) {
			sess := usageSession(t, nil, frames(
				spawn("child"), childStarted("child"), childCommand("child", "c1"), childSays("child", "all good"),
				childDone("child", "completed", nil), turnDone("turn-1"),
			))
			evs := turnEvents(t, sess)

			assert.Equal(t, []string{
				"agent_started call-started-child running ",
				"pre_tool_use c1 in call-started-child",
				"agent_progress call-started-child running ",
				"post_tool_use c1 in call-started-child",
				"agent_finished call-started-child completed all good",
			}, agentTrace(evs))
			start, done := evs[0].Agent, *evs[0].Agent
			for _, ev := range evs {
				if ev.Kind == EventAgentFinished {
					done = *ev.Agent
				}
			}
			assert.Equal(t, "child", start.ThreadID)
			assert.Equal(t, "gpt-child", start.Model)
			assert.Equal(t, 1, done.ToolUses)
			assert.Equal(t, "command_execution", done.LastTool)
			assert.Equal(t, 1500*time.Millisecond, done.Duration)
			if name == "activity" {
				assert.Equal(t, "child", start.Name)
			} else {
				assert.Equal(t, "review it", start.Prompt)
			}
			assert.Empty(t, sess.TakeAgentEvents())
		})
	}
}

// 主轮先结束,子代理继续跑:后面的步骤与结果从会话级出口交出,且不再进任何一轮。
func TestAgentRun_OutlivesTheTurn(t *testing.T) {
	turnOver := make(chan struct{})
	sess := agentServer(t, func(t *testing.T, h *fakeAppServerHandle, sc *bufio.Scanner) {
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1"}})
		sendAll(h, frames(spawnV2("child"), childStarted("child"), turnDone("turn-1")))
		<-turnOver
		sendAll(h, frames(
			childCommand("child", "c1"), childSays("child", "late"), childDone("child", "completed", nil),
			mainItem("item/started", agentActivity("completed", "child")),
		))
	})

	assert.Equal(t, []string{"agent_started call-started-child running "}, agentTrace(turnEvents(t, sess)))
	close(turnOver)
	assert.Equal(t, []string{
		"pre_tool_use c1 in call-started-child",
		"agent_progress call-started-child running ",
		"post_tool_use c1 in call-started-child",
		"agent_finished call-started-child completed late",
	}, agentTrace(lateAgentEvents(t, sess, 1)))
}

// 后一轮给跑完的子代理再发消息:它重新跑起来归原来那张卡,那一轮里只有发消息这个动作。
func TestAgentRun_ReawakenedInALaterTurn(t *testing.T) {
	sess := usageSession(t, nil,
		frames(spawnV2("child"), childStarted("child"), childSays("child", "one"), childDone("child", "completed", nil), turnDone("turn-1")),
		frames(
			note("item/started", map[string]any{"threadId": "thread-main", "turnId": "turn-2", "item": agentActivity("interacted", "child")}),
			childStarted("child"), childSays("child", "two"), childDone("child", "completed", nil), turnDone("turn-2"),
		),
	)
	turnEvents(t, sess)

	assert.Equal(t, []string{"pre_tool_use subAgentActivity"}, agentTrace(turnEvents(t, sess)))
	late := lateAgentEvents(t, sess, 1)
	assert.Equal(t, []string{
		"agent_started call-started-child running ",
		"agent_finished call-started-child completed two",
	}, agentTrace(late))
	assert.True(t, late[0].Agent.Resumed)
}

// 两个线程的通知谁先到说不准:父线程的「已完成」先到时,耗时与状态仍以子线程自己的收尾为准。
func TestAgentRun_ParentReportsCompletionFirst(t *testing.T) {
	sess := usageSession(t, nil, frames(
		spawnV2("child"), childStarted("child"), childSays("child", "all good"),
		mainItem("item/started", agentActivity("completed", "child")), childDone("child", "completed", nil), turnDone("turn-1"),
	))
	evs := turnEvents(t, sess)
	var last AgentEvent
	for _, ev := range evs {
		if ev.Kind == EventAgentFinished {
			last = *ev.Agent
		}
	}
	assert.Equal(t, AgentCompleted, last.Status)
	assert.Equal(t, "all good", last.Message)
	assert.Equal(t, 1500*time.Millisecond, last.Duration)
}

func TestAgentRun_FailedInterruptedAndClosed(t *testing.T) {
	closeAgent := map[string]any{"type": "collabAgentToolCall", "id": "close-1", "tool": "closeAgent", "status": "completed", "receiverThreadIds": []string{"c"}}
	sess := usageSession(t, nil, frames(
		spawnV2("a"), spawnV2("b"), spawnV1("c"), childStarted("a"), childStarted("b"), childStarted("c"),
		childDone("a", "failed", "model overloaded"),
		childDone("b", "interrupted", nil), mainItem("item/started", agentActivity("interrupted", "b")),
		mainItem("item/started", closeAgent), mainItem("item/completed", closeAgent),
		turnDone("turn-1"),
	))
	var done []string
	for _, line := range agentTrace(turnEvents(t, sess)) {
		if line[:len("agent_finished")] == "agent_finished" {
			done = append(done, line)
		}
	}
	assert.ElementsMatch(t, []string{
		"agent_finished call-started-a failed model overloaded",
		"agent_finished call-started-b interrupted ",
		"agent_finished call-started-c interrupted ",
	}, done)
}

// 子线程的通知与父线程的分开推送:先到的步骤和结果要等派出它的那次调用出现再交出去。
func TestAgentRun_ChildFramesBeforeTheSpawn(t *testing.T) {
	sess := usageSession(t, nil, frames(
		childStarted("child"), childCommand("child", "c1"), childDone("child", "completed", nil),
		spawnV1("child"), turnDone("turn-1"),
	))
	assert.Equal(t, []string{
		"agent_started call-started-child running ",
		"pre_tool_use c1 in call-started-child",
		"agent_progress call-started-child running ",
		"post_tool_use c1 in call-started-child",
		"agent_finished call-started-child completed ",
	}, agentTrace(turnEvents(t, sess)))
}

// 派不出来的(没有子线程)不是子代理:照旧是一次失败的工具调用。
func TestAgentRun_FailedSpawnStaysAToolCall(t *testing.T) {
	item := map[string]any{"type": "collabAgentToolCall", "id": "s1", "tool": "spawnAgent", "status": "failed", "receiverThreadIds": []string{}}
	sess := usageSession(t, nil, frames(mainItem("item/started", item), mainItem("item/completed", item), turnDone("turn-1")))
	evs := turnEvents(t, sess)
	assert.Equal(t, []string{"pre_tool_use subagent.spawnAgent", "post_tool_use subagent.spawnAgent"}, agentTrace(evs))
	assert.Error(t, evs[1].Tool.Err)
}

// 子代理自己又派出的子代理算它的一个步骤,不另起一张卡。
func TestAgentRun_GrandchildIsAStepOfTheChild(t *testing.T) {
	sess := usageSession(t, nil, frames(
		spawnV2("child"), childStarted("child"),
		childItem("item/started", "child", agentActivity("started", "grand")),
		childItem("item/completed", "child", agentActivity("started", "grand")),
		childStarted("grand"), childCommand("grand", "g1"), childDone("grand", "completed", nil),
		childDone("child", "completed", nil), turnDone("turn-1"),
	))
	assert.Equal(t, []string{
		"agent_started call-started-child running ",
		"pre_tool_use call-started-grand in call-started-child",
		"agent_progress call-started-child running ",
		"post_tool_use call-started-grand in call-started-child",
		"agent_finished call-started-child completed ",
	}, agentTrace(turnEvents(t, sess)))
}

// app-server 没了,还在跑的子代理跟着没了。
func TestAgentRun_ProcessExitInterruptsRunningAgents(t *testing.T) {
	sess := usageSession(t, nil, frames(spawnV2("child"), childStarted("child"), turnDone("turn-1")))
	turnEvents(t, sess)
	require.NoError(t, sess.Close(context.Background()))
	<-sess.Exited()
	assert.Equal(t, []string{"agent_finished call-started-child interrupted "}, agentTrace(sess.TakeAgentEvents()))
}

func TestInterruptAgent(t *testing.T) {
	got := make(chan string, 1)
	sess := agentServer(t, func(t *testing.T, h *fakeAppServerHandle, sc *bufio.Scanner) {
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1"}})
		sendAll(h, frames(spawnV2("child"), childStarted("child"), turnDone("turn-1")))
		req := readRPCReq(t, sc)
		got <- req.Method + string(req.Params)
		respondRPC(h, req, map[string]any{})
		h.send(childDone("child", "interrupted", nil))
	})
	turnEvents(t, sess)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	assert.ErrorIs(t, sess.InterruptAgent(ctx, "someone-else"), ErrNoActiveTurn)
	require.NoError(t, sess.InterruptAgent(ctx, "child"))
	assert.Equal(t, `turn/interrupt{"threadId":"child","turnId":"t-child"}`, <-got)
	lateAgentEvents(t, sess, 1)
	assert.ErrorIs(t, sess.InterruptAgent(ctx, "child"), ErrNoActiveTurn, "已经停下的不再发中断")
}

// 别的条目里的同名字段不一定是子代理条目的形状,不能连累整条通知。
func TestAgentRun_SameNamedFieldsOnOtherItemsAreIgnored(t *testing.T) {
	item := map[string]any{"type": "commandExecution", "id": "c1", "command": "ls", "status": "completed", "kind": map[string]any{"type": "x"}, "model": 1}
	sess := usageSession(t, nil, frames(mainItem("item/completed", item), turnDone("turn-1")))
	evs := turnEvents(t, sess)
	assert.Equal(t, []string{"pre_tool_use command_execution", "post_tool_use command_execution"}, agentTrace(evs))
	for _, ev := range evs {
		assert.NoError(t, ev.Err)
	}
}

// 目标让 CLI 自己开的轮次没有 Stream 在读:那里派出的子代理不会有人认领,跑多久都不能一直攒。
func TestAgentRun_SpawnedWithNobodyReadingIsBounded(t *testing.T) {
	a := newAgentRuns()
	observe := func(frames []map[string]any, child bool) {
		for _, f := range frames {
			params, err := json.Marshal(f["params"])
			require.NoError(t, err)
			a.observe(f["method"].(string), params, child)
		}
	}
	observe(spawnV2("a"), false)
	for i := range maxUnclaimedAgentEvents {
		observe(childCommand("a", fmt.Sprintf("cmd-%d", i)), true)
	}
	assert.Len(t, a.runs["a"].pending, maxUnclaimedAgentEvents)
}
