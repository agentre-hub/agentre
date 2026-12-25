// Package turnhandover 让一轮结束与引擎自己开的下一轮之间没有空档。
//
// 引擎收下的消息（Steerer.Steer 成功）在一轮正常结束之后要么已经有了下落，要么引擎会为它另开
// 一轮（agentruntime.AutonomousTurn.Queued）。后者晚几百毫秒才到：刚结束的那一轮若就此把会话
// 落回空闲，界面会闪一下、通知会多响一次，期间到的消息还会抢进来。所以宿主记着哪些消息收下了
// 却还没有下落，有的话让结束的那一轮先等着。
//
// 界面看到的排队中与未发送的消息也以这张表为准，见 queue.go。
//
// 桌面端与 agentred 各持一张 Table，规则是同一份。这里只管「等不等、等到了什么」，怎么落库、
// 怎么收场归宿主。
package turnhandover

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Outcome 是一轮结束之后的去向。
type Outcome int

const (
	// Settled 没有要等的，照常收场。
	Settled Outcome = iota
	// Opened 引擎开了下一轮。
	Opened
	// Stopped 等的时候用户点了停止。
	Stopped
	// Yielded 等的时候用户发来了新的一轮，让给它；还没下落的消息仍记着。
	Yielded
	// EngineGone 还有消息没有下落，但引擎不会再开新的一轮了：进程退出、连接断开，或它从不自己
	// 开轮次。
	EngineGone
)

// Table 按会话记着引擎收下、还没有下落的消息，以及占着会话的那一轮。零值可用。
type Table[T any] struct {
	mu       sync.Mutex
	sessions map[int64]*session[T]
	// arrivals 是每条会话上最后到的那条消息，见 InOrder。
	arrivals map[int64]chan struct{}
	// claims 与 finished 比 session 活得久:见 claim.go。
	claims   map[int64]*claimLog
	finished map[int64][]string

	// revision 每次看得见的变化加一，所有会话共用，因而对每条会话都只增不减。
	revision  uint64
	observers []func(int64, Snapshot)
	// outbox 是还没交给观察者的通知，delivering 表示有人正在交。
	outbox     []notification
	delivering bool
}

type session[T any] struct {
	// items 是收下、还没有了结的消息，按收下的先后。
	items []*item
	// undelivered 是确知没有送到、等用户处理的消息。
	undelivered []*item
	// done 是这一次改动里了结的编号,locked 收进 Table.finished。
	done []string
	// dirty 表示这一次改动界面看得见。
	dirty bool
	// turn 是占着会话的那一轮，从拿到会话到放开为止；中间可以接着跑好几轮（Restart）。
	turn *Turn[T]
	// span 收着从最近一轮占下会话起收下的消息的下落,下一轮占下时换新,见 TrackFate。
	span   *span
	offers []T
	// watchers 数着还在听「引擎自己开的轮次」的人，归零 = 引擎不会再开了。
	watchers int
	waiting  bool
	yield    bool
	// changed 在任何一项变化时关闭并换新。
	changed chan struct{}
}

// Turn 是占着会话的一轮。
type Turn[T any] struct {
	table      *Table[T]
	id         int64
	progressed atomic.Bool
	// 以下由 table.mu 保护。
	over     bool
	settling bool
	ended    bool
	done     chan struct{}
}

func (t *Table[T]) locked(sessionID int64, fn func(s *session[T])) {
	defer t.deliver() // 放开 mu 之后
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil {
		s = &session[T]{changed: make(chan struct{}), span: &span{}}
		if t.sessions == nil {
			t.sessions = map[int64]*session[T]{}
		}
		t.sessions[sessionID] = s
	}
	fn(s)
	t.keepFinished(sessionID, s.done)
	s.done = nil
	if s.dirty {
		s.dirty = false
		t.revision++
		if len(t.observers) > 0 {
			t.outbox = append(t.outbox, notification{sessionID, s.snapshot(t.revision)})
		}
	}
	if len(s.items) == 0 && len(s.undelivered) == 0 && s.turn == nil && len(s.offers) == 0 && s.watchers == 0 {
		delete(t.sessions, sessionID)
	}
}

func (s *session[T]) signal() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// InOrder 让一条会话上的消息按到达宿主的先后逐条交给引擎：等前面到的都交完再返回，自己交完调
// leave（可以重复调）。前一条要等引擎接下刚开的一轮时，后面的就排在它后面等。
//
// 先后只能在这里定：引擎那边等的是同一个信号，信号一到，等着的几条同时醒来，谁先往下走由调度器
// 决定，实测多半是后到的先走。
func (t *Table[T]) InOrder(ctx context.Context, sessionID int64) (leave func(), err error) {
	mine := make(chan struct{})
	t.mu.Lock()
	ahead := t.arrivals[sessionID]
	if t.arrivals == nil {
		t.arrivals = map[int64]chan struct{}{}
	}
	t.arrivals[sessionID] = mine
	t.mu.Unlock()
	pass := sync.OnceFunc(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.arrivals[sessionID] == mine {
			delete(t.arrivals, sessionID)
		}
		close(mine)
	})
	if ahead == nil {
		return pass, nil
	}
	select {
	case <-ahead:
		return pass, nil
	case <-ctx.Done():
		// 不等了，但后面的仍要排在前面那条之后。
		go func() { <-ahead; pass() }()
		return nil, ctx.Err()
	}
}

// Accept 登记一条交给引擎的消息。要在交出去**之前**调：引擎可能在应答之前就读走它。没收下就
// Take，收下了就 Update，界面从那时起看得见它。编号已经用着的不登记，交回 false。
func (t *Table[T]) Accept(sessionID int64, msg Message) (accepted bool) {
	t.locked(sessionID, func(s *session[T]) {
		if s.find(msg.ID) != nil || s.indexUndelivered(msg.ID) >= 0 {
			return
		}
		it := &item{Message: msg, fate: &fate{open: true}}
		s.items, accepted = append(s.items, it), true
		s.span.fates = append(s.span.fates, it.fate)
	})
	return accepted
}

// Settle 记下几条已经有了下落：读走了、撤回了、没收下，或引擎为它开了一轮。不再等它们，但留在
// 队列里，直到宿主把它写进对话、调 Take 为止。
func (t *Table[T]) Settle(sessionID int64, ids ...string) {
	if len(ids) == 0 {
		return
	}
	t.locked(sessionID, func(s *session[T]) { s.settle(ids) })
}

func (s *session[T]) settle(ids []string) {
	for _, it := range s.items {
		if it.read || !slices.Contains(ids, it.ID) {
			continue
		}
		it.read, it.fate.open, s.dirty = true, false, s.dirty || it.accepted
		it.Delivery = Delivery{Mode: it.Delivery.Mode, State: agentruntime.SteerSent}
	}
	s.signal()
}

// Clear 划掉全部还没有下落的，交回划掉的那些。
func (t *Table[T]) Clear(sessionID int64) (dropped []Message) {
	t.locked(sessionID, func(s *session[T]) {
		dropped = s.removeIf((*item).waiting)
		s.removeIf(func(it *item) bool { return it.lost })
		s.signal()
	})
	return dropped
}

// Lose 用在与引擎断了联系时：还没有下落的不再等，但引擎可能照样送达它们，之后补齐回来的那一行
// 仍要由 Match 认出来。它们仍算排队中：没有人能说它们没送到。
func (t *Table[T]) Lose(sessionID int64) {
	t.locked(sessionID, func(s *session[T]) {
		for _, it := range s.items {
			it.lost = it.lost || it.waiting()
			it.fate.open = false
		}
		s.signal()
	})
}

// Owed 按先后列出引擎会为之另开一轮、还没有下落的消息。
func (t *Table[T]) Owed(sessionID int64) (owed []Message) {
	t.locked(sessionID, func(s *session[T]) {
		for _, it := range s.items {
			if it.owed() {
				owed = append(owed, it.Message)
			}
		}
	})
	return owed
}

func (s *session[T]) owes() bool { return slices.ContainsFunc(s.items, (*item).owed) }

// Match 认出一行只有正文、不带编号的用户消息是哪几条：单独一条，或相邻几条合成的一段。
func (t *Table[T]) Match(sessionID int64, text string) (ids []string) {
	if text == "" {
		return nil
	}
	t.locked(sessionID, func(s *session[T]) {
		if ids = match(s.items, (*item).waiting, text); ids == nil {
			ids = match(s.items, func(it *item) bool { return it.lost }, text)
		}
	})
	return ids
}

func match(items []*item, eligible func(*item) bool, text string) []string {
	for from := range items {
		var texts, ids []string
		for _, m := range items[from:] {
			if !eligible(m) {
				continue
			}
			ids = append(ids, m.ID)
			if m.Text != "" {
				texts = append(texts, m.Text)
			}
			if strings.Join(texts, "\n\n") == text {
				return ids
			}
		}
	}
	return nil
}

// Watch 登记一个在听引擎自己开的轮次的人；流关闭时调交回的函数。
func (t *Table[T]) Watch(sessionID int64) (closed func()) {
	t.locked(sessionID, func(s *session[T]) { s.watchers++ })
	return sync.OnceFunc(func() {
		t.locked(sessionID, func(s *session[T]) { s.watchers--; s.signal() })
	})
}

// Waiting 报告是否有一轮已经结束、正等着引擎开下一轮。
func (t *Table[T]) Waiting(sessionID int64) (waiting bool) {
	t.locked(sessionID, func(s *session[T]) { waiting = s.waiting })
	return waiting
}

// Begin 登记占着会话的一轮。放开会话之后调 End。
func (t *Table[T]) Begin(sessionID int64) *Turn[T] {
	turn := &Turn[T]{table: t, id: sessionID, done: make(chan struct{})}
	t.locked(sessionID, func(s *session[T]) { s.turn, s.span, s.yield = turn, &span{}, false; s.signal() })
	return turn
}

// Offer 交出引擎刚开的一轮，它回答的那几条就此有了下落。
//
//   - taken：占着会话的那一轮会在结束时取走它（Next）。
//   - done 非 nil 而没取走：那一轮已经在收尾，等 done 关闭再来。
//   - 都不是：没有轮次占着会话；或者占着的那一轮还没收到任何内容 —— 它多半正排在引擎里等
//     这一轮跑完，等它就是死锁。调用方要立即自己消费。
func (t *Table[T]) Offer(sessionID int64, value T, ids ...string) (taken bool, done <-chan struct{}) {
	t.locked(sessionID, func(s *session[T]) {
		s.settle(ids)
		switch turn := s.turn; {
		case turn == nil:
		case turn.settling:
			done = turn.done
		case turn.over || turn.progressed.Load():
			s.offers = append(s.offers, value)
			taken, done = true, turn.done
		}
	})
	return taken, done
}

// EngineIdle 记下引擎说没有在跑的一轮：还有消息没下落，说明占着会话的那一轮在引擎那边已经跑完，
// 只是宿主这边还没收到头。它收尾时不再等，随后的 Yield 等它放开。
func (t *Table[T]) EngineIdle(sessionID int64) {
	t.locked(sessionID, func(s *session[T]) {
		if s.turn != nil && s.queued() {
			s.yield = true
			s.signal()
		}
	})
}

// Yielding 报告占着会话的那一轮是否已被要求让开。
func (t *Table[T]) Yielding(sessionID int64) (yielding bool) {
	t.locked(sessionID, func(s *session[T]) { yielding = s.yield })
	return yielding
}

// Yield 替用户要发的新一轮把会话要过来：占着会话的那一轮已经结束时让它别再等，并等到它放开，
// 交回 true。没有这样的一轮、或它接着跑下一轮去了，交回 false。
func (t *Table[T]) Yield(ctx context.Context, sessionID int64) bool {
	var turn *Turn[T]
	for {
		var changed chan struct{}
		freed, stop := false, false
		t.locked(sessionID, func(s *session[T]) {
			if turn == nil {
				turn = s.turn
			}
			switch {
			case turn == nil:
				stop = true
			case turn.ended:
				freed, stop = true, true
			case s.yield:
			case !turn.over:
				stop = true
			default:
				s.yield = true
				s.signal()
			}
			changed = s.changed
		})
		if stop {
			return freed
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// Progress 记下引擎已经在回答这一轮。每条事件都可以调。
func (t *Turn[T]) Progress() {
	if t != nil && !t.progressed.Load() {
		t.progressed.Store(true)
	}
}

// Over 记下这一轮的事件流已经结束。
func (t *Turn[T]) Over() {
	if t == nil {
		return
	}
	t.table.locked(t.id, func(s *session[T]) { t.over = true; s.signal() })
}

// Restart 在同一次占用里接着跑下一轮时调。progressed 为真表示引擎已经在跑它。
func (t *Turn[T]) Restart(progressed bool) {
	if t == nil {
		return
	}
	t.table.locked(t.id, func(s *session[T]) {
		t.over, t.settling, s.yield = false, false, false
		t.progressed.Store(progressed)
		s.signal()
	})
}

// Take 取走已经交出的下一轮，不等。
func (t *Turn[T]) Take() (value T, ok bool) {
	if t == nil {
		return value, false
	}
	t.table.locked(t.id, func(s *session[T]) { value, ok = s.take() })
	return value, ok
}

func (s *session[T]) take() (value T, ok bool) {
	if len(s.offers) == 0 {
		return value, false
	}
	value, s.offers = s.offers[0], s.offers[1:]
	return value, true
}

// Next 在这一轮结束之后问接下来怎么办，有消息没下落时等引擎开下一轮。expected 表示宿主另外知道
// 下一轮已经开了、只是还没交到（远端会话）。不是 Opened 就进入收尾，之后的 Offer 不再交给它。
//
// 没有时限：引擎多久开下一轮由它自己定，猜一个上限会在它慢的时候把这一轮拆成两轮。等待总能由
// 停止、新的一轮、撤回或引擎退出结束。
func (t *Turn[T]) Next(ctx context.Context, expected bool) (value T, outcome Outcome) {
	if t == nil {
		return value, Settled
	}
	for {
		var changed chan struct{}
		t.table.locked(t.id, func(s *session[T]) {
			ok := false
			if value, ok = s.take(); ok {
				s.waiting, outcome = false, Opened
				s.signal()
				return
			}
			switch {
			case ctx.Err() != nil && (s.waiting || expected || s.owes()):
				outcome = Stopped
			case !s.owes() && !expected:
				outcome = Settled
			case s.watchers == 0:
				outcome = EngineGone
			case s.yield:
				outcome = Yielded
			default:
				s.waiting, changed = true, s.changed
				return
			}
			s.waiting, t.settling = false, true
			s.signal()
		})
		if changed == nil {
			return value, outcome
		}
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
}

// End 在会话放开之后调一次。交回已经交出、却没人取走的轮次（这一轮没走到 Next：出错、被停止或
// panic），调用方要再 Offer 一遍，它们的事件流还等着人读。
func (t *Turn[T]) End() (left []T) {
	if t == nil {
		return nil
	}
	t.table.locked(t.id, func(s *session[T]) {
		if t.ended {
			return
		}
		t.ended = true
		close(t.done)
		if s.turn == t {
			s.turn, s.waiting = nil, false
			left, s.offers = s.offers, nil
		}
		s.signal()
	})
	return left
}
