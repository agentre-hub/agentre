package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// ModelCall 是一次模型调用花掉的 token,记账用;与 Event.Usage(上下文占用的显示口径)无关。
type ModelCall struct {
	// ID 由线程号与这次读到的累计值组成:同一条通知无论重发几次都得同一个值。
	ID string
	// Model 是这条线程此刻用的模型;CLI 没报时为空,不猜。
	Model string
	// Subagent 为真表示花在子线程里。
	Subagent bool
	Tokens   usage.Tokens
}

// usageTracker 是一个 app-server 进程的用量账:哪些线程是本会话自己的、各线程的模型与
// 累计值、还没交出去的子线程用量。readLoop 与 Stream 的 drain 并发访问。
type usageTracker struct {
	mu sync.Mutex
	// own 是 thread/start|resume|fork|revert 应答过的线程。为空时认不出子线程,一律不接管。
	own      map[string]bool
	models   map[string]string
	rerouted map[string]reroutedModel
	totals   *usage.MemoryBaselines
	children []ModelCall
	signal   chan struct{}
}

type reroutedModel struct{ turnID, model string }

func newUsageTracker() *usageTracker {
	return &usageTracker{
		own:      map[string]bool{},
		models:   map[string]string{},
		rerouted: map[string]reroutedModel{},
		totals:   usage.NewMemoryBaselines(),
		signal:   make(chan struct{}, 1),
	}
}

// observeResponse 从 RPC 应答里认出本会话自己的线程。必须在 readLoop 里按序调用:紧跟在
// 应答后面的重放帧要已经认得这条线程。
func (u *usageTracker) observeResponse(result json.RawMessage) {
	if u == nil || len(result) == 0 {
		return
	}
	var res appThreadResponse
	if json.Unmarshal(result, &res) != nil || res.Thread.ID == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.own[res.Thread.ID] = true
	u.setModelLocked(res.Thread.ID, res.Model)
}

// observeNotification 记下各线程的模型,并接管子线程的用量帧。返回 true 表示这一帧已处理完,
// 不再送给 Stream(它本来就会因线程号不同丢弃);其余帧原样放行。
func (u *usageTracker) observeNotification(method string, params json.RawMessage) bool {
	if u == nil {
		return false
	}
	switch method {
	case appMethodThreadTokenUsageUpdated:
		n, err := parseNotification(params)
		if err != nil || n.ThreadID == "" || !u.isChild(n.ThreadID) {
			return false
		}
		if call := u.account(n.ThreadID, n.TurnID, n.Usage); call != nil {
			call.Subagent = true
			u.push(*call)
		}
		return true
	case appMethodThreadStarted, appMethodThreadSettingsUpdated, appMethodModelRerouted,
		appMethodItemStarted, appMethodItemCompleted:
		u.observeModel(method, params)
	}
	return false
}

func (u *usageTracker) observeModel(method string, params json.RawMessage) {
	var p struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		ToModel  string `json:"toModel"`
		Thread   struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		} `json:"thread"`
		ThreadSettings struct {
			Model string `json:"model"`
		} `json:"threadSettings"`
		Item struct {
			Type              string   `json:"type"`
			Model             string   `json:"model"`
			AgentThreadID     string   `json:"agentThreadId"`
			ReceiverThreadIDs []string `json:"receiverThreadIds"`
		} `json:"item"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	switch method {
	case appMethodThreadStarted:
		u.setModelLocked(p.Thread.ID, p.Thread.Model)
	case appMethodThreadSettingsUpdated:
		u.setModelLocked(p.ThreadID, p.ThreadSettings.Model)
	case appMethodModelRerouted:
		u.rerouted[p.ThreadID] = reroutedModel{turnID: p.TurnID, model: strings.TrimSpace(p.ToModel)}
	default:
		switch p.Item.Type {
		case appItemSubAgentActivity:
			u.setModelLocked(p.Item.AgentThreadID, p.Item.Model)
		case appItemCollabAgentTool:
			// 这里是派发时要求的模型,只在还不知道时采用。
			for _, id := range p.Item.ReceiverThreadIDs {
				if u.models[id] == "" {
					u.setModelLocked(id, p.Item.Model)
				}
			}
		}
	}
}

func (u *usageTracker) setModel(threadID, model string) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.setModelLocked(threadID, model)
}

func (u *usageTracker) setModelLocked(threadID, model string) {
	if model = strings.TrimSpace(model); threadID != "" && model != "" {
		u.models[threadID] = model
	}
}

func (u *usageTracker) isChild(threadID string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.own) > 0 && !u.own[threadID]
}

// account 把一条用量通知换成这次该记的一笔;没有可记的返回 nil。
//
// 单次用量以 last 为准:total 含恢复 / 分叉带来的历史,而 last 在重发时会重复。total 用来
// 认出重发(它没动),以及补回漏掉的通知(它比 last 涨得多)。
func (u *usageTracker) account(threadID, turnID string, report *appTokenUsage) *ModelCall {
	if u == nil || report == nil {
		return nil
	}
	total, last := report.Total.tokens(), report.Last.tokens()
	key := usage.Series{Session: threadID}

	u.mu.Lock()
	defer u.mu.Unlock()
	// MemoryBaselines 不会失败。
	prev, known, _ := u.totals.Load(context.Background(), key)
	delta, _ := usage.Advance(context.Background(), u.totals, key, total, usage.FirstIsBaseline)
	if known && total == prev {
		return nil
	}
	tokens := last
	if known && total.Total() >= prev.Total() && covers(delta, last) {
		tokens = delta
	}
	if tokens.IsZero() {
		return nil
	}
	model := u.models[threadID]
	if r, ok := u.rerouted[threadID]; ok && r.turnID == turnID && r.model != "" {
		model = r.model
	}
	t := report.Total
	return &ModelCall{
		ID: fmt.Sprintf("codex:%s:%d-%d-%d-%d",
			threadID, t.InputTokens, t.CachedInputTokens, t.CacheWriteInputTokens, t.OutputTokens),
		Model:  model,
		Tokens: tokens,
	}
}

// seed 在这条线程还没有累计值时记下它,不产生用量:恢复会话时重发的上一轮用量走这里。
// 已经有累计值时不动,漏掉的部分留给下一次调用按增长补上。
func (u *usageTracker) seed(threadID string, report *appTokenUsage) {
	if u == nil || report == nil {
		return
	}
	key := usage.Series{Session: threadID}
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, known, _ := u.totals.Load(context.Background(), key); !known {
		_ = u.totals.Save(context.Background(), key, report.Total.tokens())
	}
}

func (u *usageTracker) push(call ModelCall) {
	u.mu.Lock()
	u.children = append(u.children, call)
	u.mu.Unlock()
	select {
	case u.signal <- struct{}{}:
	default:
	}
}

func (u *usageTracker) take() []ModelCall {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	calls := u.children
	u.children = nil
	return calls
}

func (u *usageTracker) signaled() <-chan struct{} {
	if u == nil {
		return nil
	}
	return u.signal
}

func covers(a, b usage.Tokens) bool {
	return a.Input >= b.Input && a.Output >= b.Output && a.CacheRead >= b.CacheRead &&
		a.CacheWrite5m >= b.CacheWrite5m && a.CacheWrite1h >= b.CacheWrite1h
}

// tokens 按共用口径换算:codex 的输入含缓存读写,推理已含在输出里。
func (b appTokenBreakdown) tokens() usage.Tokens {
	return usage.Normalize(usage.Report{
		Input: int64(b.InputTokens), Output: int64(b.OutputTokens),
		CacheRead: int64(b.CachedInputTokens), CacheWrite: int64(b.CacheWriteInputTokens),
		InputIncludesCache: true,
	})
}

// ChildCallSignal 在有子线程用量可取时收到一次通知。轮内由 Stream 自己取走;轮外(子线程
// 比派发它的那一轮活得久)由宿主等这个信号后调 TakeChildCalls。
func (s *Session) ChildCallSignal() <-chan struct{} { return s.app.usage.signaled() }

// TakeChildCalls 取走还没交出的子线程用量。
func (s *Session) TakeChildCalls() []ModelCall { return s.app.usage.take() }

// accountUsage 处理本线程的一条用量通知。轮号还没确定(手动压缩开轮前)时收到带轮号的帧,
// 是恢复会话的重发。
func (s *Stream) accountUsage(n appNotification) *ModelCall {
	threadID := n.ThreadID
	if threadID == "" {
		threadID = s.SessionID()
	}
	s.mu.RLock()
	turnID := s.turnID
	s.mu.RUnlock()
	if turnID == "" && n.TurnID != "" {
		s.tracker().seed(threadID, n.Usage)
		return nil
	}
	return s.tracker().account(threadID, n.TurnID, n.Usage)
}

func (s *Stream) tracker() *usageTracker {
	if s.app == nil {
		return nil
	}
	return s.app.usage
}

// emitChildCalls 把攒下的子线程用量交给这一轮的消费方。
func (s *Stream) emitChildCalls() {
	for _, call := range s.tracker().take() {
		s.emit(Event{Kind: EventModelCall, SessionID: s.SessionID(), Call: &call})
	}
}
