package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/pkg/codex"
)

var (
	_ agentruntime.SubagentCardSource    = (*Runtime)(nil)
	_ agentruntime.BackgroundTaskStopper = (*Runtime)(nil)
)

// agentToolName 让派出子代理的那次调用在实时与重开会话两条路上都被认成子代理卡
// (canonical.IsAgentSpawnToolName)。
const agentToolName = "Agent"

// agentStatus 把协议的状态换成卡片的。
var agentStatus = map[string]string{
	codex.AgentRunning:     "running",
	codex.AgentCompleted:   "completed",
	codex.AgentFailed:      "failed",
	codex.AgentInterrupted: "canceled",
}

// translateAgent 把子代理的事件翻成子代理卡的那一组,与 claudecode 产出的同形:一次没有自己结果的
// 派出调用、卡片的开始 / 进展 / 收尾,以及挂在它下面的步骤。
func translateAgent(ev codex.Event) []agentruntime.Event {
	a := ev.Agent
	switch ev.Kind {
	case codex.EventAgentStarted:
		started := agentruntime.SubagentStarted{ToolCallID: a.CallID, Info: agentInfo(a)}
		if a.Resumed {
			return []agentruntime.Event{started}
		}
		events := []agentruntime.Event{agentSpawnCall(a), started}
		if a.Model != "" {
			events = append(events, agentruntime.SubagentModel{ToolCallID: a.CallID, Model: a.Model})
		}
		return events
	case codex.EventAgentProgress:
		return []agentruntime.Event{agentruntime.SubagentProgress{ToolCallID: a.CallID, Info: agentInfo(a)}}
	case codex.EventAgentFinished:
		return []agentruntime.Event{agentruntime.SubagentDone{ToolCallID: a.CallID, Info: agentInfo(a)}}
	case codex.EventPreToolUse:
		return []agentruntime.Event{toolCallOf(ev.Tool, a.CallID)}
	case codex.EventPostToolUse:
		return []agentruntime.Event{toolResultOf(ev.Tool, a.CallID)}
	}
	return nil
}

func agentSpawnCall(a *codex.AgentEvent) agentruntime.ToolCall {
	input := map[string]any{}
	for key, value := range map[string]string{
		"subagent_type": a.Name, "description": a.Prompt, "prompt": a.Prompt, "model": a.Model,
	} {
		if value != "" {
			input[key] = value
		}
	}
	raw, _ := json.Marshal(input)
	call := agentruntime.ToolCall{ID: a.CallID, Name: agentToolName, Input: raw}
	if spawn, ok := canonical.AgentSpawnFromInput(input); ok {
		call.Canonical = spawn
	}
	return call
}

// agentInfo 是卡片此刻的样子。结论放在单运行快照里:派出的那次调用没有自己的结果,卡片从快照取。
func agentInfo(a *codex.AgentEvent) agentruntime.SubagentInfo {
	run := agentruntime.SubagentRun{
		ID: a.ThreadID, Agent: a.Name, Task: a.Prompt, Model: a.Model, Status: agentStatus[a.Status],
		LastToolName: a.LastTool, ToolUses: a.ToolUses,
	}
	info := agentruntime.SubagentInfo{
		TaskID: a.ThreadID, SubagentType: a.Name, Kind: agentruntime.SubagentKindLocalAgent,
		TaskDescription: a.Prompt, Prompt: a.Prompt, Status: run.Status, Mode: "single",
		LastToolName: a.LastTool, ToolUses: a.ToolUses, DurationMs: int(a.Duration.Milliseconds()),
	}
	if info.TaskDescription == "" {
		info.TaskDescription = a.Name
	}
	switch a.Status {
	case codex.AgentRunning:
	case codex.AgentFailed:
		run.ErrorMessage, info.Summary = a.Message, a.Message
	default:
		run.Summary, info.Summary = a.Message, a.Message
	}
	info.Runs = []agentruntime.SubagentRun{run}
	return info
}

// cxAgentSource 是会话可选的子代理口子。
type cxAgentSource interface {
	AgentSignal() <-chan struct{}
	TakeAgentEvents() []codex.Event
	Exited() <-chan struct{}
}

// SubagentCardUpdates 见 agentruntime.SubagentCardSource。
func (r *Runtime) SubagentCardUpdates(sessionID int64) <-chan agentruntime.SubagentCardUpdate {
	v, ok := r.pool.Get(sessionKey(sessionID))
	if !ok {
		return nil
	}
	src, ok := v.(cxAgentSource)
	if !ok || src.Exited() == nil {
		return nil
	}
	if _, taken := r.cardSubs.LoadOrStore(src, struct{}{}); taken {
		return nil
	}
	signal, exited := src.AgentSignal(), src.Exited()
	out := make(chan agentruntime.SubagentCardUpdate, 4)
	go func() {
		defer close(out)
		defer r.cardSubs.Delete(src)
		for done := false; ; {
			for _, update := range cardUpdates(src.TakeAgentEvents()) {
				out <- update
			}
			if done {
				return
			}
			select {
			case <-signal:
			case <-exited:
				done = true
			}
		}
	}()
	return out
}

// cardUpdates 按发生顺序把事件并成一张卡一批,相邻的同一张卡合在一起。
func cardUpdates(evs []codex.Event) []agentruntime.SubagentCardUpdate {
	var updates []agentruntime.SubagentCardUpdate
	for _, ev := range evs {
		if n := len(updates); n == 0 || updates[n-1].ToolCallID != ev.Agent.CallID {
			updates = append(updates, agentruntime.SubagentCardUpdate{ToolCallID: ev.Agent.CallID})
		}
		last := &updates[len(updates)-1]
		last.Events = append(last.Events, translateAgent(ev)...)
	}
	return updates
}

// StopBackgroundTask 停下一个子代理;taskID 是它的线程 id。它已经不在跑时返回 ErrNoActiveTurn,
// 宿主据此按卡片现有的结果收尾。
func (r *Runtime) StopBackgroundTask(ctx context.Context, sessionID int64, taskID string) error {
	v, ok := r.pool.Get(sessionKey(sessionID))
	if !ok {
		return agentruntime.ErrNoActiveTurn
	}
	stopper, ok := v.(interface {
		InterruptAgent(ctx context.Context, threadID string) error
	})
	if !ok {
		return agentruntime.ErrNoActiveTurn
	}
	if taskID == "" {
		return errors.New("agentruntime/runtimes/codex: missing subagent thread id")
	}
	err := stopper.InterruptAgent(ctx, taskID)
	if errors.Is(err, codex.ErrNoActiveTurn) {
		return agentruntime.ErrNoActiveTurn
	}
	return err
}
