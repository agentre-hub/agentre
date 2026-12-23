package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"strings"
	"sync"
	"time"
)

// 子代理的状态,见 AgentEvent.Status。
const (
	AgentRunning     = "running"
	AgentCompleted   = "completed"
	AgentFailed      = "failed"
	AgentInterrupted = "interrupted"
)

// subAgentActivity 的 kind 与 collabAgentToolCall 的 tool 里会影响子代理本身的几种。
const (
	agentActivityStarted     = "started"
	agentActivityCompleted   = "completed"
	agentActivityInterrupted = "interrupted"
	collabSpawnAgent         = "spawnAgent"
	collabCloseAgent         = "closeAgent"
)

// agentActivityStatus 是收尾类 kind 对应的状态。
var agentActivityStatus = map[string]string{
	agentActivityCompleted:   AgentCompleted,
	agentActivityInterrupted: AgentInterrupted,
}

// AgentEvent 是一个子代理此刻的样子。子代理是主线用一次工具调用派出的独立线程;它自己再派出的
// 只算它的一个步骤。
type AgentEvent struct {
	// CallID 是派出它的那次工具调用,重新叫起时不变。
	CallID   string
	ThreadID string
	// Name 与 Prompt 视工具而定:新的一套只报名字,旧的一套(multi_agent_v1)只报任务文本。
	Name   string
	Prompt string
	Model  string
	Status string
	// Message 是它最近一次的回答;失败时是错误原因。
	Message  string
	LastTool string
	ToolUses int
	// Resumed 只在 EventAgentStarted 上有意义:它跑完之后又被叫起,不是刚派出。
	Resumed bool
	// Duration 是已结束的各段运行时间之和。
	Duration time.Duration
}

// maxUnclaimedAgentEvents 是还没有哪一轮认领时,一个线程最多攒下的事件数。认领只差几毫秒;一直
// 等不到的(恢复会话之后继续跑的旧子代理、目标自己开的轮次派出的)不能无限攒下去。
const maxUnclaimedAgentEvents = 256

// agentRuns 跟踪一个 app-server 进程里的子代理。子线程的通知与主线的分开推送,而且主轮结束后
// 照样来,所以在分发给某一轮的流之前就要看(observe,读循环调用)。
//
// 每个子代理的事件归派出它的那一轮:Stream 发出「开始」之后认领它(claim),流结束时交还
// (release);此后的事件从会话级出口交出(AgentSignal / TakeAgentEvents)。两边各自有序,一条
// 事件只交一次。
type agentRuns struct {
	mu   sync.Mutex
	runs map[string]*agentRun // 按子线程 id

	turnSignal chan struct{} // 有归某一轮的事件可取
	late       []Event
	lateSignal chan struct{}
}

type agentRun struct {
	AgentEvent
	turnID string
	steps  map[string]bool // 已报过开始的步骤
	nested bool            // 子代理派出的子代理
	owner  *Stream
	// released:派出它的那一轮已结束。
	released bool
	pending  []Event
}

func newAgentRuns() *agentRuns {
	return &agentRuns{
		runs:       map[string]*agentRun{},
		turnSignal: make(chan struct{}, 1),
		lateSignal: make(chan struct{}, 1),
	}
}

// AgentSignal 在有轮外的子代理事件可取时收到一次通知,见 TakeAgentEvents。
func (s *Session) AgentSignal() <-chan struct{} { return s.app.agents.lateSignal }

// TakeAgentEvents 取走轮外的子代理事件:派出它们的那一轮已经结束。进程退出(Exited)之前,
// 还在跑的子代理会以 AgentInterrupted 收尾。
func (s *Session) TakeAgentEvents() []Event {
	a := s.app.agents
	a.mu.Lock()
	defer a.mu.Unlock()
	evs := a.late
	a.late = nil
	return evs
}

// InterruptAgent 停下一个子代理,主线与其它子代理不受影响。它没在跑时返回 ErrNoActiveTurn。
func (s *Session) InterruptAgent(ctx context.Context, threadID string) error {
	turnID := s.app.agents.runningTurn(threadID)
	if turnID == "" {
		return ErrNoActiveTurn
	}
	_, err := s.app.Call(ctx, appMethodTurnInterrupt, map[string]any{"threadId": threadID, "turnId": turnID})
	if isNoActiveTurnSteerError(err) {
		return ErrNoActiveTurn
	}
	return err
}

func (a *agentRuns) runningTurn(threadID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.runs[threadID]; r != nil && r.CallID != "" && r.Status == AgentRunning {
		return r.turnID
	}
	return ""
}

func (c *appClient) observeAgents(method string, params json.RawMessage) {
	if c.agents == nil {
		return
	}
	switch method {
	case appMethodTurnStarted, appMethodTurnCompleted, appMethodItemStarted, appMethodItemCompleted:
	default:
		return
	}
	var from struct {
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(params, &from) != nil || from.ThreadID == "" {
		return
	}
	c.agents.observe(method, params, c.usage.isChild(from.ThreadID))
}

// observe 看一条通知。fromChild 表示它来自子线程。
func (a *agentRuns) observe(method string, params json.RawMessage, fromChild bool) {
	if !fromChild && !bytes.Contains(params, []byte(appItemSubAgentActivity)) &&
		!bytes.Contains(params, []byte(appItemCollabAgentTool)) {
		return
	}
	n, err := parseNotification(params)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if n.Item != nil {
		a.agentCall(method, n.Item, fromChild)
	}
	if !fromChild {
		return
	}
	r := a.run(n.ThreadID)
	switch {
	case r.nested:
	case n.Item != nil:
		a.step(r, method == appMethodItemCompleted, n.Item)
	case n.Turn == nil:
	case method == appMethodTurnStarted:
		r.turnID = n.Turn.ID
		if r.Status != AgentRunning {
			r.Status, r.Message = AgentRunning, ""
			r.Resumed = true
			a.emit(r, EventAgentStarted, nil)
		}
	default:
		r.Duration += time.Duration(n.Turn.DurationMs) * time.Millisecond
		// 父线程的收尾通知可能抢先:以这里的状态与耗时为准,再报一次。
		switch n.Turn.Status {
		case appStatusCompleted:
			a.settle(r, AgentCompleted, "")
		case appStatusInterrupted:
			a.settle(r, AgentInterrupted, "")
		default:
			message := ""
			if n.Turn.Error != nil {
				message = sanitizeDiagnostic(n.Turn.Error.Message)
			}
			a.settle(r, AgentFailed, message)
		}
	}
}

// agentCall 处理派出、关闭子代理的那次工具调用。
func (a *agentRuns) agentCall(method string, item *appThreadItem, nested bool) {
	switch item.Type {
	case appItemSubAgentActivity:
		switch item.Kind {
		case agentActivityStarted:
			a.spawned(item.AgentThreadID, item, nested)
		case agentActivityCompleted, agentActivityInterrupted:
			// 结果与耗时在子线程自己的 turn/completed 里;这里兜住它没来的情形。
			if r := a.runs[item.AgentThreadID]; r != nil {
				a.finish(r, agentActivityStatus[item.Kind], "")
			}
		}
	case appItemCollabAgentTool:
		if method != appMethodItemCompleted {
			return
		}
		for _, id := range item.ReceiverThreadIDs {
			switch item.Tool {
			case collabSpawnAgent:
				a.spawned(id, item, nested)
			case collabCloseAgent:
				if r := a.runs[id]; r != nil {
					a.finish(r, AgentInterrupted, "")
				}
			}
		}
	}
}

func (a *agentRuns) spawned(threadID string, item *appThreadItem, nested bool) {
	if threadID == "" || item.ID == "" {
		return
	}
	r := a.run(threadID)
	if nested {
		r.nested, r.pending = true, nil
		return
	}
	if r.CallID != "" {
		return
	}
	r.CallID, r.Prompt, r.Model = item.ID, item.Prompt, item.Model
	if item.AgentPath != "" {
		r.Name = path.Base(item.AgentPath)
	}
	for i := range r.pending { // 先到的那几条还不知道自己属于哪次调用
		ev := *r.pending[i].Agent
		ev.CallID, ev.Name, ev.Prompt, ev.Model = r.CallID, r.Name, r.Prompt, r.Model
		r.pending[i].Agent = &ev
	}
}

func (a *agentRuns) run(threadID string) *agentRun {
	r := a.runs[threadID]
	if r == nil {
		r = &agentRun{AgentEvent: AgentEvent{ThreadID: threadID, Status: AgentRunning}, steps: map[string]bool{}}
		a.runs[threadID] = r
	}
	return r
}

// step 处理子线程的一个条目:工具调用是它的步骤,回答留作结论。
func (a *agentRuns) step(r *agentRun, completed bool, item *appThreadItem) {
	if item.Type == appItemAgentMessage {
		if text := strings.TrimSpace(textForItem(item)); completed && text != "" {
			r.Message = text
		}
		return
	}
	if item.ID == "" || !isToolItemType(item.Type) || agentActivityStatus[item.Kind] != "" {
		return
	}
	if !completed && item.Type == appItemFileChange && len(item.Changes) == 0 {
		return
	}
	reported, started := r.steps[item.ID]
	if !started {
		r.steps[item.ID] = false
		a.emit(r, EventPreToolUse, preToolEvent(item))
		r.ToolUses++
		r.LastTool = toolNameForItem(item)
		a.emit(r, EventAgentProgress, nil)
	}
	if completed && !reported {
		r.steps[item.ID] = true
		a.emit(r, EventPostToolUse, postToolEvent(item))
	}
}

// finish 收尾还在跑的子代理;已经有结果的不动。
func (a *agentRuns) finish(r *agentRun, status, message string) {
	if r.Status == AgentRunning {
		a.settle(r, status, message)
	}
}

func (a *agentRuns) settle(r *agentRun, status, message string) {
	if r.nested {
		return
	}
	r.Status = status
	if message != "" {
		r.Message = message
	}
	a.emit(r, EventAgentFinished, nil)
}

func (a *agentRuns) emit(r *agentRun, kind EventKind, tool *ToolEvent) {
	info := r.AgentEvent
	ev := Event{Kind: kind, Tool: tool, Agent: &info}
	if r.released {
		a.late = append(a.late, ev)
		notify(a.lateSignal)
		return
	}
	if r.owner == nil && len(r.pending) >= maxUnclaimedAgentEvents {
		return
	}
	r.pending = append(r.pending, ev)
	if r.owner != nil {
		notify(a.turnSignal)
	}
}

// claim 把 threadID 那个子代理交给派出它的那一轮,交回要发出的事件:「开始」与此前攒下的。
// 已经认领过时没有事件;known 为 false 表示它不是认得的子代理。
func (a *agentRuns) claim(s *Stream, threadID string) (evs []Event, known bool) {
	if a == nil {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.runs[threadID]
	if r == nil || r.CallID == "" {
		return nil, false
	}
	if r.owner != nil || r.released {
		return nil, true
	}
	r.owner = s
	start := AgentEvent{
		CallID: r.CallID, ThreadID: r.ThreadID, Name: r.Name, Prompt: r.Prompt, Model: r.Model, Status: AgentRunning,
	}
	evs = append([]Event{{Kind: EventAgentStarted, Agent: &start}}, r.pending...)
	r.pending = nil
	return evs, true
}

func (a *agentRuns) known(threadID string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.runs[threadID]
	return r != nil && r.CallID != ""
}

// take 取走归 s 的事件。release 为 true 时同时交还 s 认领的子代理,之后的事件走会话级出口。
func (a *agentRuns) take(s *Stream, release bool) []Event {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var evs []Event
	for _, r := range a.runs {
		if r.owner != s {
			continue
		}
		evs = append(evs, r.pending...)
		r.pending = nil
		if release {
			r.owner, r.released = nil, true
		}
	}
	return evs
}

// close 在进程退出时收尾还在跑的子代理。
func (a *agentRuns) close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.runs {
		if r.CallID != "" {
			a.finish(r, AgentInterrupted, "")
		}
	}
}

func notify(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Stream) agents() *agentRuns {
	if s.app == nil {
		return nil
	}
	return s.app.agents
}

func (s *Stream) agentSignal() <-chan struct{} {
	if a := s.agents(); a != nil {
		return a.turnSignal
	}
	return nil
}

func (s *Stream) emitAgentEvents(release bool) {
	for _, ev := range s.agents().take(s, release) {
		s.emit(ev)
	}
}

// emitAgentItem 处理派出子代理的那次调用与它的收尾通知,交回 true 表示不再当成普通工具调用
// 发出。派不出来的(没有子线程)与发消息、等待这类动作照旧是工具调用。
func (s *Stream) emitAgentItem(item *appThreadItem, completed bool) bool {
	threadID := ""
	switch {
	case item.Type == appItemSubAgentActivity && item.Kind == agentActivityStarted:
		threadID = item.AgentThreadID
	case item.Type == appItemSubAgentActivity:
		return agentActivityStatus[item.Kind] != "" && s.agents().known(item.AgentThreadID)
	case item.Type == appItemCollabAgentTool && item.Tool == collabSpawnAgent:
		if !completed {
			return true // 子线程 id 要到完成时才有
		}
		if len(item.ReceiverThreadIDs) > 0 {
			threadID = item.ReceiverThreadIDs[0]
		}
	default:
		return false
	}
	evs, known := s.agents().claim(s, threadID)
	for _, ev := range evs {
		s.emit(ev)
	}
	return known
}
