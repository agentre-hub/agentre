package claudecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
)

// TokenCounts 是 Anthropic 口径的一份 token 数,各格含义同 ModelCall。
type TokenCounts struct {
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	CacheCreation5m     int
	CacheCreation1h     int
}

// ModelTotals 是一个模型在这条会话上的累计用量:主线、子代理与 CLI 自己的调用都在内。
type ModelTotals struct {
	Model string
	Total TokenCounts
	// Before 是这段时间开始时的累计值;CLI 没报、分不出来时为 nil。
	Before *TokenCounts
}

// UsageTotals 是收尾帧里的累计用量(result.modelUsage),随 EventUsageTotals 在 EventDone 之前
// 发出。子代理的逐条消息不完整(实测只来一条、输出是占位值),它是子代理用量唯一可靠的来源。
//
// 累计值跨轮、跨 --resume 连续增加,--fork-session 派生的会话从源会话的数接着加。它随进程
// 正常退出存进转录:进程被强杀后再恢复,会退回上一次存下的数(实测 2.1.355)。
type UsageTotals struct {
	// ID 是收尾帧的 uuid;没有时由进程与次序组成。
	ID string
	// Process 标识这个子进程,Seq 是这份读数在进程内的次序,从 1 起。
	Process string
	Seq     int
	// Models 按名字排序,不含全零的。空表示这是新会话的起点,还没有收尾帧。
	Models []ModelTotals
	// Fresh 表示进程起的是全新会话,累计值从 0 开始;Forked 表示是派生出来的会话。
	Fresh  bool
	Forked bool
	// Calls 是上一份读数之后结束的主线调用,与 EventModelCall 是同一批。
	Calls []ModelCall
	// RequestedModel 是主线此刻请求的模型名(system.init 报的,或自动换过去的),累计值用的是同一个名字;中转可能让调用自己
	// 报出别的名字。
	RequestedModel string
	// SwitchedFrom 是上一份读数之后主线换掉的模型(EventModelFallback),RequestedModel 是换过去的
	// 那个;换之前的调用在累计值里仍记在它们名下。
	SwitchedFrom []string
	// Subagents 表示上一份读数之后有子代理在跑,含此刻仍在后台跑的;Running 只指后者。
	Subagents bool
	Running   bool
}

type rawModelUsage struct {
	InputTokens         int `json:"inputTokens"`
	OutputTokens        int `json:"outputTokens"`
	CacheReadTokens     int `json:"cacheReadInputTokens"`
	CacheCreationTokens int `json:"cacheCreationInputTokens"`
	CacheCreation5m     int `json:"cacheCreationEphemeral5mInputTokens"`
	CacheCreation1h     int `json:"cacheCreationEphemeral1hInputTokens"`
}

// decodeModelUsage 解出每个模型的用量;字段不存在或认不出来时交回 nil,{} 交回空表。
func decodeModelUsage(raw json.RawMessage) map[string]TokenCounts {
	var byModel map[string]rawModelUsage
	if len(raw) == 0 || json.Unmarshal(raw, &byModel) != nil || byModel == nil {
		return nil
	}
	out := make(map[string]TokenCounts, len(byModel))
	for model, u := range byModel {
		out[model] = TokenCounts(u)
	}
	return out
}

func (c TokenCounts) minus(o TokenCounts) TokenCounts {
	return TokenCounts{
		InputTokens: c.InputTokens - o.InputTokens, OutputTokens: c.OutputTokens - o.OutputTokens,
		CacheReadTokens: c.CacheReadTokens - o.CacheReadTokens, CacheCreationTokens: c.CacheCreationTokens - o.CacheCreationTokens,
		CacheCreation5m: c.CacheCreation5m - o.CacheCreation5m, CacheCreation1h: c.CacheCreation1h - o.CacheCreation1h,
	}
}

// usageMeter 给一个子进程的累计用量配齐结算所需的上下文。只由 readLoop 单 goroutine 读写。
//
// 随读数带走的东西在 delivered 时才清:没送到任何一轮的收尾帧(恢复应答、空闲时到达)不该
// 让这段时间的调用跟着丢掉。
type usageMeter struct {
	process       string
	fresh, forked bool
	// started 表示新会话的起点已经交出去。
	started bool
	seq     int
	// results 是已经出过读数的收尾帧 uuid:同一帧重复出现不是又花了一遍。
	results map[string]bool
	// last 是上一份交出去的累计值,nil = 本进程还没有。
	last  map[string]TokenCounts
	calls []ModelCall
	// switchedFrom 见 UsageTotals.SwitchedFrom,与 calls 同进退。
	switchedFrom []string
	subagents    bool
	// running 表示此刻有子代理在后台跑。
	running bool
	// settled 是上一轮收尾时交出去的那些,见 atExit。
	settled struct {
		calls        []ModelCall
		switchedFrom []string
	}
	// exitState 读 CLI 退出时写进会话日志的累计值,见 readCostState;nil = 不知道日志在哪。
	exitState func(sessionID string, wantEarlier bool) (now, earlier map[string]TokenCounts, err error)
}

func newUsageMeter(spec runSpec) usageMeter {
	return usageMeter{process: newControlRequestID(), fresh: spec.resumeID == "", forked: spec.forkSession}
}

// observe 从一帧里看有没有子代理在跑。
func (m *usageMeter) observe(f rawFrame) {
	if f.ParentToolUseID != "" {
		m.subagents = true
	}
	if f.Type != "system" {
		return
	}
	switch f.Subtype {
	case "task_started":
		m.subagents = m.subagents || (f.TaskType != "" && f.TaskType != taskTypeBash)
	case "background_tasks_changed":
		m.running = slices.ContainsFunc(f.Tasks, func(raw json.RawMessage) bool {
			var task struct {
				Type string `json:"task_type"`
			}
			return json.Unmarshal(raw, &task) == nil && task.Type != taskTypeBash
		})
		m.subagents = m.subagents || m.running
	}
}

// readCostState 从会话日志 path 里读 CLI 退出时写下的累计值。日志跨进程只增不减,launched 是这个
// 进程启动时的长度:now 只认那之后写下的,没有(被强杀)时为 nil。earlier 是再往前的一条,即这个
// 进程接着加的起点,只在 wantEarlier 时去找。
func readCostState(path string, launched int64, wantEarlier bool) (now, earlier map[string]TokenCounts, err error) {
	err = scanLinesBackward(path, func(at int64, line []byte) bool {
		if now == nil && at < launched {
			return true
		}
		if !bytes.Contains(line, []byte(`"cost-state"`)) {
			return false
		}
		var state struct {
			Type       string          `json:"type"`
			ModelUsage json.RawMessage `json:"modelUsage"`
		}
		if json.Unmarshal(line, &state) != nil || state.Type != "cost-state" {
			return false
		}
		if now == nil {
			now = decodeModelUsage(state.ModelUsage)
			return !wantEarlier
		}
		earlier = decodeModelUsage(state.ModelUsage)
		return true
	})
	return now, earlier, err
}

// exitStateOf 交回从会话日志里读累计值的函数,在进程启动时调。
func exitStateOf(root, cwd string, spec runSpec) func(string, bool) (now, earlier map[string]TokenCounts, err error) {
	var launched int64
	if spec.resumeID != "" && !spec.forkSession { // 其余情形写的是新文件
		if path, err := defaultSessionJSONLFinder.find(root, cwd, spec.resumeID); err == nil {
			if st, err := os.Stat(path); err == nil {
				launched = st.Size()
			}
		}
	}
	return func(sessionID string, wantEarlier bool) (now, earlier map[string]TokenCounts, err error) {
		path, err := defaultSessionJSONLFinder.find(root, cwd, sessionID)
		if err != nil {
			return nil, nil, err
		}
		return readCostState(path, launched, wantEarlier)
	}
}

// taskTypeBash 是 run_in_background 命令的 task_type,其余类型都是子代理一类的模型任务。
const taskTypeBash = "local_bash"

// start 在新会话的第一条 init 上报起点:之后第一轮就算没有收尾帧,也知道是从 0 起算的。
func (m *usageMeter) start(sid string) []Event {
	if !m.fresh || m.started {
		return nil
	}
	return []Event{{Kind: EventUsageTotals, SessionID: sid, UsageTotals: &UsageTotals{Process: m.process, Fresh: true}}}
}

// note 记下 events 里结束的主线调用,原样交回 events。
func (m *usageMeter) note(events []Event) []Event {
	for _, ev := range events {
		if ev.Kind == EventModelCall && ev.ModelCall != nil {
			m.calls = append(m.calls, *ev.ModelCall)
		}
	}
	return events
}

// reading 把收尾帧里的累计用量翻成一份读数;没有带或全是零时不产出。
func (m *usageMeter) reading(f rawFrame, sid, requestedModel string) []Event {
	totals := decodeModelUsage(f.ModelUsage)
	maps.DeleteFunc(totals, func(_ string, c TokenCounts) bool { return c == TokenCounts{} })
	if len(totals) == 0 || m.results[f.UUID] {
		return nil
	}
	if f.UUID != "" {
		if m.results == nil {
			m.results = map[string]bool{}
		}
		m.results[f.UUID] = true
	}
	return m.report(f.UUID, sid, requestedModel, totals, decodeModelUsage(f.ModelUsageSinceLastResult))
}

// atExit 在进程退出后读出收尾帧之后还花掉的部分(「输入建议」、被停止的那一轮)。只有 CLI 正常
// 退出才写日志,被强杀就没有。
func (m *usageMeter) atExit(sid, requestedModel string) []Event {
	if m.exitState == nil || sid == "" {
		return nil
	}
	totals, earlier, err := m.exitState(sid, m.last == nil && !m.fresh)
	if err != nil || len(totals) == 0 {
		return nil
	}
	reported := m.last
	if reported == nil {
		reported = earlier
	}
	if maps.Equal(totals, reported) || (reported == nil && !m.fresh && len(m.calls) == 0) {
		return nil
	}
	var since map[string]TokenCounts
	if earlier != nil {
		since = make(map[string]TokenCounts, len(totals))
		for model, now := range totals {
			since[model] = now.minus(earlier[model])
		}
	}
	// 上一轮的收尾读数走的是另一路,可能还没入账:它的主线调用再带一次,按 id 去重。
	again := slices.DeleteFunc(slices.Clone(m.settled.calls), func(c ModelCall) bool {
		return slices.ContainsFunc(m.calls, func(have ModelCall) bool { return have.ID == c.ID })
	})
	m.calls = append(again, m.calls...)
	m.switchedFrom = append(slices.Clone(m.settled.switchedFrom), m.switchedFrom...)
	return m.report("", sid, requestedModel, totals, since)
}

// report 组一份累计为 totals 的读数;since 是 CLI 报的这一轮花掉的部分,没报为 nil。
func (m *usageMeter) report(id, sid, requestedModel string, totals, since map[string]TokenCounts) []Event {
	m.seq++
	if id == "" {
		id = fmt.Sprintf("%s/%d", m.process, m.seq)
	}
	r := &UsageTotals{
		ID: id, Process: m.process, Seq: m.seq, Fresh: m.fresh, Forked: m.forked,
		Calls: slices.Clone(m.calls), RequestedModel: requestedModel, SwitchedFrom: slices.Clone(m.switchedFrom),
		Subagents: m.subagents, Running: m.running,
	}
	for _, model := range slices.Sorted(maps.Keys(totals)) {
		mt := ModelTotals{Model: model, Total: totals[model]}
		if m.last != nil || m.fresh {
			before := m.last[model]
			mt.Before = &before
		} else if since != nil {
			before := mt.Total.minus(since[model])
			mt.Before = &before
		}
		r.Models = append(r.Models, mt)
	}
	return []Event{{Kind: EventUsageTotals, SessionID: sid, UsageTotals: r}}
}

// delivered 在 events 交给消费方之后调;turnDone 表示这一帧收尾了一轮。
func (m *usageMeter) delivered(events []Event, turnDone bool) {
	for _, ev := range events {
		if ev.Kind != EventUsageTotals || ev.UsageTotals == nil {
			continue
		}
		m.started = true
		if len(ev.UsageTotals.Models) > 0 {
			m.last = make(map[string]TokenCounts, len(ev.UsageTotals.Models))
			for _, mt := range ev.UsageTotals.Models {
				m.last[mt.Model] = mt.Total
			}
		}
	}
	if turnDone {
		m.settled.calls, m.settled.switchedFrom = m.calls, m.switchedFrom
		m.calls, m.switchedFrom, m.subagents = nil, nil, m.running
	}
}

// deliver 把一帧的事件交给它所属的轮。消费方已经放弃的那一轮收不到任何东西,其中的用量改走
// 活动流交出去:用户点停止时,被打断的调用与收尾帧恰恰在放弃之后才到。
func (s *Session) deliver(at *activeTurn, events []Event, done bool) {
	at.feed(events)
	if !at.abandoned.Load() {
		s.usage.delivered(events, done)
		return
	}
	s.reportUsageAside(events)
	// 活动流与主线的轮各自消费,先后不定:调用留给下一份读数再带一次(按 id 去重),先结算
	// 哪一份都不会漏扣主线。
	calls, switchedFrom := s.usage.calls, s.usage.switchedFrom
	s.usage.delivered(events, done)
	s.usage.calls, s.usage.switchedFrom = calls, switchedFrom
}

// deliverLast 在进程退出、不会再有收尾帧时交出最后的用量 ended。已放弃的那一轮要连同之前的调用
// 一起补:它们喂进去之后可能还没被取走就丢了,重复的由去重标识挡住。
func (s *Session) deliverLast(at *activeTurn, ended []Event) {
	if !at.abandoned.Load() {
		at.feed(ended)
		return
	}
	calls := make([]Event, 0, len(s.usage.calls))
	for i := range s.usage.calls {
		calls = append(calls, Event{Kind: EventModelCall, SessionID: s.sessionID, ModelCall: &s.usage.calls[i]})
	}
	s.reportUsageAside(calls)
}

// reportUsageAside 把 events 里的用量作为一路不属于任何子代理(ToolUseID 为空)的活动交出去。
func (s *Session) reportUsageAside(events []Event) {
	var pipe *orderedpipe.Pipe[Event]
	for _, ev := range events {
		if ev.Kind != EventModelCall && ev.Kind != EventUsageTotals {
			continue
		}
		if pipe == nil {
			pipe = orderedpipe.New[Event]()
			s.subagentCh.Push(&SubagentActivity{Events: pipe.Out(), SessionID: s.sessionID})
		}
		pipe.Push(ev)
	}
	if pipe != nil {
		pipe.Close()
	}
}
