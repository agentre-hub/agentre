package codex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/pkg/codex"
)

func agentEvent(kind codex.EventKind, status, message string) codex.Event {
	return codex.Event{Kind: kind, Agent: &codex.AgentEvent{
		CallID: "call-1", ThreadID: "child", Name: "review", Model: "gpt-6-mini", Status: status, Message: message,
	}}
}

// 派出子代理的那次调用显示成子代理卡:与 Claude 同一组事件,没有原始工具行。
func TestRun_SubagentBecomesACard(t *testing.T) {
	useFakeAppServer(t, "testdata/agent_run.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rt := NewWithPool(agentruntime.NewCLISessionPool(4))
	defer rt.CloseAllSessions(ctx)
	out, _, err := rt.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeCodex), EnvJSON: "{}",
		}},
		SessionID: 1, Cwd: t.TempDir(), UserText: "go",
	})
	require.NoError(t, err)

	var outer, nested []agentruntime.ToolCall
	var results []agentruntime.ToolResult
	var started []agentruntime.SubagentStarted
	var models []agentruntime.SubagentModel
	var progress []agentruntime.SubagentProgress
	var done []agentruntime.SubagentDone
	for ev := range out {
		switch e := ev.(type) {
		case agentruntime.ToolCall:
			if e.ParentToolCallID == "" {
				outer = append(outer, e)
			} else {
				nested = append(nested, e)
			}
		case agentruntime.ToolResult:
			results = append(results, e)
		case agentruntime.SubagentStarted:
			started = append(started, e)
		case agentruntime.SubagentModel:
			models = append(models, e)
		case agentruntime.SubagentProgress:
			progress = append(progress, e)
		case agentruntime.SubagentDone:
			done = append(done, e)
		}
	}

	require.Len(t, outer, 1)
	assert.Equal(t, "call-1", outer[0].ID)
	assert.True(t, canonical.IsAgentSpawnToolName(outer[0].Name), "重开会话时靠工具名认出子代理卡")
	assert.Equal(t, canonical.AgentSpawn{SubagentType: "review", Model: "gpt-6-mini"}, outer[0].Canonical)

	require.Len(t, started, 1)
	assert.Equal(t, "call-1", started[0].ToolCallID)
	assert.Equal(t, "child", started[0].Info.TaskID, "停止与重新叫起按子线程认任务")
	assert.Equal(t, agentruntime.SubagentKindLocalAgent, started[0].Info.Kind)
	assert.Equal(t, "running", started[0].Info.Status)
	assert.Equal(t, "review", started[0].Info.TaskDescription)
	assert.Equal(t, []agentruntime.SubagentModel{{ToolCallID: "call-1", Model: "gpt-6-mini"}}, models)

	require.Len(t, nested, 1)
	assert.Equal(t, "call-1", nested[0].ParentToolCallID)
	assert.Equal(t, "/w", nested[0].Cwd)
	require.Len(t, results, 1, "派出的那次调用没有自己的结果,与 Claude 一致")
	assert.Equal(t, "call-1", results[0].ParentToolCallID)
	require.Len(t, progress, 1)
	assert.Equal(t, 1, progress[0].Info.ToolUses)
	assert.Equal(t, "command_execution", progress[0].Info.LastToolName)

	require.Len(t, done, 1)
	info := done[0].Info
	assert.Equal(t, "completed", info.Status)
	assert.Equal(t, "all good", info.Summary)
	assert.Equal(t, 1500, info.DurationMs)
	require.Len(t, info.Runs, 1)
	assert.Equal(t, agentruntime.SubagentRun{
		ID: "child", Agent: "review", Model: "gpt-6-mini", Status: "completed",
		LastToolName: "command_execution", ToolUses: 1, Summary: "all good",
	}, info.Runs[0])
}

func TestTranslateAgent_OutcomeAndTaskText(t *testing.T) {
	done := func(ev codex.Event) agentruntime.SubagentInfo {
		evs, _, stopErr := translate(ev)
		require.NoError(t, stopErr, "子代理失败不等于这一轮失败")
		require.Len(t, evs, 1)
		return evs[0].(agentruntime.SubagentDone).Info
	}
	failed := done(agentEvent(codex.EventAgentFinished, codex.AgentFailed, "overloaded"))
	assert.Equal(t, "failed", failed.Status)
	assert.Equal(t, "overloaded", failed.Runs[0].ErrorMessage)
	assert.Empty(t, failed.Runs[0].Summary)
	assert.Equal(t, "canceled", done(agentEvent(codex.EventAgentFinished, codex.AgentInterrupted, "")).Status)

	// 旧的一套工具只有任务文本,没有名字。
	evs, _, _ := translate(codex.Event{Kind: codex.EventAgentStarted, Agent: &codex.AgentEvent{
		CallID: "call-2", ThreadID: "c2", Prompt: "review it", Status: codex.AgentRunning,
	}})
	require.Len(t, evs, 2)
	assert.Equal(t, canonical.AgentSpawn{TaskDescription: "review it", Prompt: "review it"}, evs[0].(agentruntime.ToolCall).Canonical)
	assert.Equal(t, "review it", evs[1].(agentruntime.SubagentStarted).Info.Runs[0].Task)
}

type agentCardSession struct {
	cxSessionHandle
	signal, exited chan struct{}
	events         chan []codex.Event
	interrupt      func(threadID string) error
}

func newAgentCardSession() *agentCardSession {
	return &agentCardSession{signal: make(chan struct{}, 1), exited: make(chan struct{}), events: make(chan []codex.Event, 4)}
}

func (s *agentCardSession) AgentSignal() <-chan struct{} { return s.signal }
func (s *agentCardSession) Exited() <-chan struct{}      { return s.exited }
func (s *agentCardSession) Close(context.Context) error  { return nil }
func (s *agentCardSession) TakeAgentEvents() []codex.Event {
	select {
	case evs := <-s.events:
		return evs
	default:
		return nil
	}
}
func (s *agentCardSession) InterruptAgent(_ context.Context, threadID string) error {
	return s.interrupt(threadID)
}

func nextCardUpdate(t *testing.T, ch <-chan agentruntime.SubagentCardUpdate) (agentruntime.SubagentCardUpdate, bool) {
	t.Helper()
	select {
	case u, ok := <-ch:
		return u, ok
	case <-time.After(5 * time.Second):
		t.Fatal("等不到卡片更新")
		return agentruntime.SubagentCardUpdate{}, false
	}
}

func TestSubagentCardUpdates_DeliversPerCardAndClosesWithTheProcess(t *testing.T) {
	sess := newAgentCardSession()
	rt := NewWithPool(agentruntime.NewCLISessionPool(4))
	assert.Nil(t, rt.SubagentCardUpdates(7), "没有驻留进程")
	rt.pool.Put(sessionKey(7), sess)

	updates := rt.SubagentCardUpdates(7)
	require.NotNil(t, updates)
	assert.Nil(t, rt.SubagentCardUpdates(7), "同一个进程的更新只交给一个订阅者")

	other := agentEvent(codex.EventAgentFinished, codex.AgentCompleted, "b")
	other.Agent.CallID = "call-2"
	sess.events <- []codex.Event{
		agentEvent(codex.EventAgentProgress, codex.AgentRunning, ""),
		agentEvent(codex.EventAgentFinished, codex.AgentCompleted, "a"),
		other,
	}
	sess.signal <- struct{}{}
	first, _ := nextCardUpdate(t, updates)
	assert.Equal(t, "call-1", first.ToolCallID)
	require.Len(t, first.Events, 2)
	assert.Equal(t, "a", first.Events[1].(agentruntime.SubagentDone).Info.Summary)
	second, _ := nextCardUpdate(t, updates)
	assert.Equal(t, "call-2", second.ToolCallID)

	// 重新叫起:卡片已经在,不再重复一次工具调用。
	again := agentEvent(codex.EventAgentStarted, codex.AgentRunning, "")
	again.Agent.Resumed = true
	sess.events <- []codex.Event{again}
	close(sess.exited)
	last, _ := nextCardUpdate(t, updates)
	require.Len(t, last.Events, 1)
	assert.IsType(t, agentruntime.SubagentStarted{}, last.Events[0])
	_, open := nextCardUpdate(t, updates)
	assert.False(t, open)
}

func TestStopBackgroundTask(t *testing.T) {
	ctx := context.Background()
	rt := NewWithPool(agentruntime.NewCLISessionPool(4))
	assert.ErrorIs(t, rt.StopBackgroundTask(ctx, 7, "child"), agentruntime.ErrNoActiveTurn)

	var asked []string
	sess := newAgentCardSession()
	sess.interrupt = func(threadID string) error {
		asked = append(asked, threadID)
		switch threadID {
		case "gone":
			return codex.ErrNoActiveTurn
		case "broken":
			return errors.New("boom")
		}
		return nil
	}
	rt.pool.Put(sessionKey(7), sess)
	assert.NoError(t, rt.StopBackgroundTask(ctx, 7, "child"))
	assert.ErrorIs(t, rt.StopBackgroundTask(ctx, 7, "gone"), agentruntime.ErrNoActiveTurn)
	assert.ErrorContains(t, rt.StopBackgroundTask(ctx, 7, "broken"), "boom")
	err := rt.StopBackgroundTask(ctx, 7, "")
	require.Error(t, err)
	assert.NotErrorIs(t, err, agentruntime.ErrNoActiveTurn, "进程还在,只是不知道停哪个")
	assert.Equal(t, []string{"child", "gone", "broken"}, asked)
}
