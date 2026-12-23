package agentruntime

import "slices"

// SteerLedger 记着已经交给引擎、引擎还没说读到了的消息，按交出的先后。没交出去、扣在
// agentre 这边的归 NextTurnSteers。
//
// 它不自带锁，由 runtime 护着在飞轮次的那把锁一起保护（理由同 NextTurnSteers）。
type SteerLedger struct {
	sessions map[int64][]*ledgerEntry
}

type ledgerEntry struct {
	req  SteerRequest
	sent bool
}

// NewSteerLedger 返回一份空账。
func NewSteerLedger() *SteerLedger { return &SteerLedger{sessions: map[int64][]*ledgerEntry{}} }

// Add 在把消息交给引擎**之前**登记：送达回执可能比引擎的应答先到。
func (l *SteerLedger) Add(sessionID int64, req SteerRequest) {
	l.sessions[sessionID] = append(l.sessions[sessionID], &ledgerEntry{req: req})
}

// Sent 记下引擎收下了这一条。它已经被读走或撤回时返回 false。
func (l *SteerLedger) Sent(sessionID int64, queuedID string) bool {
	i := l.index(sessionID, queuedID)
	if i < 0 {
		return false
	}
	l.sessions[sessionID][i].sent = true
	return true
}

// Consume 凭送达回执划掉这一条。每个编号只成功一次；撤回了的、已经拿去重发的也不再算。
func (l *SteerLedger) Consume(sessionID int64, queuedID string) (ConsumedSteer, bool) {
	e := l.remove(sessionID, queuedID)
	if e == nil {
		return ConsumedSteer{}, false
	}
	return e.req.Consumed(), true
}

// Withdraw 在引擎确认移除（或根本没收下）之后划掉这一条。不在账上时返回 false。
func (l *SteerLedger) Withdraw(sessionID int64, queuedID string) bool {
	return l.remove(sessionID, queuedID) != nil
}

// Find 交回这一条，以及引擎收下了没有。
func (l *SteerLedger) Find(sessionID int64, queuedID string) (req SteerRequest, sent, ok bool) {
	i := l.index(sessionID, queuedID)
	if i < 0 {
		return SteerRequest{}, false, false
	}
	e := l.sessions[sessionID][i]
	return e.req, e.sent, true
}

// Unread 列出引擎收下了、还没说读到的消息。还没等到引擎应答的不在其中：那次调用会自己
// 说成没成。
func (l *SteerLedger) Unread(sessionID int64) []SteerRequest {
	var out []SteerRequest
	for _, e := range l.sessions[sessionID] {
		if e.sent {
			out = append(out, e.req)
		}
	}
	return out
}

// TakeUnread 取走 Unread 的那些，用于一轮停下之后重发：之后迟到的回执不再算数。
func (l *SteerLedger) TakeUnread(sessionID int64) []SteerRequest {
	out := l.Unread(sessionID)
	l.set(sessionID, slices.DeleteFunc(l.sessions[sessionID], func(e *ledgerEntry) bool { return e.sent }))
	return out
}

// Forget 丢掉一条会话的全部记录。
func (l *SteerLedger) Forget(sessionID int64) { delete(l.sessions, sessionID) }

func (l *SteerLedger) index(sessionID int64, queuedID string) int {
	return slices.IndexFunc(l.sessions[sessionID], func(e *ledgerEntry) bool { return e.req.QueuedID == queuedID })
}

func (l *SteerLedger) remove(sessionID int64, queuedID string) *ledgerEntry {
	i := l.index(sessionID, queuedID)
	if i < 0 {
		return nil
	}
	e := l.sessions[sessionID][i]
	l.set(sessionID, slices.Delete(l.sessions[sessionID], i, i+1))
	return e
}

func (l *SteerLedger) set(sessionID int64, entries []*ledgerEntry) {
	if len(entries) == 0 {
		delete(l.sessions, sessionID)
		return
	}
	l.sessions[sessionID] = entries
}
