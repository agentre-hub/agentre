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
// 累计值、还没交出去的用量。readLoop 与 Stream 的 drain 并发访问。
type usageTracker struct {
	mu sync.Mutex
	// own 是 thread/start|resume|fork|revert 应答过的线程。为空时认不出子线程,一律不接管。
	own      map[string]bool
	models   map[string]string
	rerouted map[string]reroutedModel
	totals   *usage.MemoryBaselines
	// pending 是没有 Stream 会读到的用量:子线程的,以及 CLI 自己开的轮次(目标)的。
	pending []ModelCall
	signal  chan struct{}

	// attending 表示宿主正在 thread 上读一轮(用 turnModel 开的);attended 是那一轮的轮号,还
	// 不知道时为空。running 是本会话线程上最近开始的一轮 —— 没有人在读时它就是 CLI 自己开的。
	attending         bool
	thread, turnModel string
	attended, running string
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
	var res struct {
		appThreadResponse
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(result, &res) != nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.attending && res.Turn.ID != "" {
		u.attended = res.Turn.ID
		// turn/start 被接受之后线程跑的就是它要求的模型。
		u.setModelLocked(u.thread, u.turnModel)
	}
	if res.Thread.ID == "" {
		return
	}
	u.own[res.Thread.ID] = true
	u.setModelLocked(res.Thread.ID, res.Model)
}

// attend 在宿主要在 threadID 上开一轮之前调用;model 是这一轮要求的模型,没要求时为空。
func (u *usageTracker) attend(threadID, model string) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.attending, u.attended = true, ""
	u.thread, u.turnModel = threadID, model
}

// unattend 在这一轮没开起来、或 Stream 读完时调用。
func (u *usageTracker) unattend() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.attending, u.attended = false, ""
}

// observeTurn 跟着轮次的起止走,交回这一帧是不是正在读的那一轮的终态。认定要在 readLoop 里按序
// 做完:终态之后紧跟着的就可能是 CLI 自己开的下一轮,等 Stream 收尾就晚了。
func (u *usageTracker) observeTurn(method, threadID, turnID string) (ended bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if turnID == "" || !u.own[threadID] {
		return false
	}
	if method == appMethodTurnStarted {
		u.running = turnID
		if u.attending {
			// 轮号以 turn/started 为准,见 Stream.adoptStartedTurn。
			u.attended = turnID
		}
		return false
	}
	if !u.attending || u.attended != turnID {
		return false
	}
	u.attending, u.attended = false, ""
	return true
}

// selfStarted 报 threadID 上的 turnID 是不是 CLI 自己开的、没有 Stream 在读的一轮。
func (u *usageTracker) selfStarted(threadID, turnID string) bool {
	if u.isChild(threadID) {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.attending && turnID != "" && turnID == u.running
}

// observeNotification 记下各线程的模型,结算每一条用量通知,并接管没有 Stream 会读到的帧:子线程
// 的用量,以及 CLI 自己开的轮次(目标)—— 那些帧只留下用量,内容丢掉,否则会攒着被下一轮当成
// 自己的回复读走。taken 为真表示这一帧已处理完,不再送给 Stream;其余帧连同结算出的 call 放行。
//
// 结算都在这里按到达的顺序做完:Stream 读得晚,由它来算的话,CLI 自己开的下一轮可能已经把累计值
// 推过去了,旧的读数会被当成重新计数。
func (u *usageTracker) observeNotification(method string, params json.RawMessage) (call *ModelCall, taken bool) {
	if u == nil {
		return nil, false
	}
	n, err := parseNotification(params)
	if err != nil {
		return nil, false
	}
	turnID := n.TurnID
	if n.Turn != nil && n.Turn.ID != "" {
		turnID = n.Turn.ID
	}
	switch method {
	case appMethodThreadTokenUsageUpdated:
		return u.observeUsage(n)
	case appMethodTurnStarted, appMethodTurnCompleted:
		if u.observeTurn(method, n.ThreadID, turnID) {
			return nil, false
		}
	case appMethodThreadStarted, appMethodThreadSettingsUpdated, appMethodModelRerouted,
		appMethodItemStarted, appMethodItemCompleted:
		u.observeModel(method, params)
	}
	return nil, u.selfStarted(n.ThreadID, turnID)
}

func (u *usageTracker) observeUsage(n appNotification) (call *ModelCall, taken bool) {
	u.mu.Lock()
	threadID := n.ThreadID
	if threadID == "" {
		threadID = u.thread
	}
	attending, attended := u.attending, u.attended
	u.mu.Unlock()
	if threadID == "" {
		return nil, false
	}
	child := u.isChild(threadID)
	switch {
	case child, u.selfStarted(threadID, n.TurnID):
		if call := u.account(threadID, n.TurnID, n.Usage); call != nil {
			call.Subagent = child
			u.push(*call)
		}
		return nil, true
	case attending && (n.TurnID == "" || n.TurnID == attended):
		return u.account(threadID, n.TurnID, n.Usage), false
	default:
		// 不是正在读的这一轮:恢复会话时重发的上一轮,或轮号还没确定时收到的帧。
		u.seed(threadID, n.Usage)
		return nil, false
	}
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
	u.pending = append(u.pending, call)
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
	calls := u.pending
	u.pending = nil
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

// ChildCallSignal 在有 Stream 读不到的用量可取时收到一次通知。轮内由 Stream 自己取走;轮外
// (子线程比派发它的那一轮活得久,或目标让 CLI 自己开了轮)由宿主等这个信号后调 TakeChildCalls。
func (s *Session) ChildCallSignal() <-chan struct{} { return s.app.usage.signaled() }

// TakeChildCalls 取走还没交出的这类用量;主线的 Subagent 为假。
func (s *Session) TakeChildCalls() []ModelCall { return s.app.usage.take() }

func (s *Stream) tracker() *usageTracker {
	if s.app == nil {
		return nil
	}
	return s.app.usage
}

// emitChildCalls 把攒下的、Stream 自己读不到的用量交给这一轮的消费方。
func (s *Stream) emitChildCalls() {
	for _, call := range s.tracker().take() {
		s.emit(Event{Kind: EventModelCall, SessionID: s.SessionID(), Call: &call})
	}
}
