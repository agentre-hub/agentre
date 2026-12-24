package agentruntime

import (
	"slices"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

// NextTurnSteers 是 runtime 扣在 agentre 这边、留给下一轮的插话。插话一旦送进 codex / pi
// 就由它们在当前这一轮里消费,撤不回来,也等不了;不能进当前这一轮的因此留在这里,轮末
// 由 DrainPending 按批交回(切批规则见 nextBatch)。
//
// 它不自带锁:「有没有在飞的一轮」与「扣下这一条」必须是同一次判定,由 runtime 那把管着
// 在飞轮次的锁一起保护。
type NextTurnSteers struct {
	backendType string
	sessions    map[int64]*nextTurnEntry
}

type nextTurnEntry struct {
	steers []SteerRequest
	// handedOff 表示刚交回过一批、调用方紧接着要开下一轮:这段空档里到达的插话没有流
	// 可送,同样接住(SteerDrainer 契约),下一轮登记时清掉。
	handedOff bool
}

// NewNextTurnSteers 返回一份空的;后端类型决定哪些插话要自己占一轮。
func NewNextTurnSteers(backendType engine_profile_entity.BackendType) *NextTurnSteers {
	return &NextTurnSteers{backendType: string(backendType), sessions: map[int64]*nextTurnEntry{}}
}

func (q *NextTurnSteers) solo(st SteerRequest) bool {
	return IsCompactCommand(q.backendType, st.Text)
}

func (q *NextTurnSteers) entry(sessionID int64) *nextTurnEntry {
	e := q.sessions[sessionID]
	if e == nil {
		e = &nextTurnEntry{}
		q.sessions[sessionID] = e
	}
	return e
}

// Hold 把一条插话排到队尾。
func (q *NextTurnSteers) Hold(sessionID int64, req SteerRequest) {
	if req.Mode == "" {
		req.Mode = DeliverAfterTurn
	}
	e := q.entry(sessionID)
	e.steers = append(e.steers, req)
}

// HoldFront 把已经送进引擎、一轮停下时还没被读走的几条按原顺序放回队首：它们比队里的都早。
func (q *NextTurnSteers) HoldFront(sessionID int64, reqs ...SteerRequest) {
	if len(reqs) == 0 {
		return
	}
	e := q.entry(sessionID)
	e.steers = slices.Insert(e.steers, 0, reqs...)
}

// HoldNow 放一条「立即」的：排在先前的「立即」后面、其余的前面。
func (q *NextTurnSteers) HoldNow(sessionID int64, req SteerRequest) {
	req.Mode = DeliverNow
	e := q.entry(sessionID)
	at := 0
	for i, st := range e.steers {
		if st.Mode == DeliverNow {
			at = i + 1
		}
	}
	e.steers = slices.Insert(e.steers, at, req)
}

// Promote 把排着的一条改成「立即」。undo 在停不下当前这一轮时把它放回原位；期间它已经被
// 撤回就什么都不做。不在队里时 ok 为 false。
func (q *NextTurnSteers) Promote(sessionID int64, queuedID string) (undo func(), ok bool) {
	at := q.index(sessionID, queuedID)
	if at < 0 {
		return nil, false
	}
	e := q.sessions[sessionID]
	original := e.steers[at]
	if original.Mode == DeliverNow {
		return func() {}, true
	}
	e.steers = slices.Delete(e.steers, at, at+1)
	q.HoldNow(sessionID, original)
	return func() {
		i := q.index(sessionID, queuedID)
		if i < 0 {
			return
		}
		e := q.sessions[sessionID]
		e.steers = slices.Delete(e.steers, i, i+1)
		e.steers = slices.Insert(e.steers, min(at, len(e.steers)), original)
	}, true
}

// Blocked 报告队里是否排着要自己占一轮的命令:后来的插话不能越过它进当前这一轮。
func (q *NextTurnSteers) Blocked(sessionID int64) bool {
	e := q.sessions[sessionID]
	return e != nil && slices.ContainsFunc(e.steers, q.solo)
}

// Take 取走下一批;取到了就进入交接态,直到 EndHandoff。
func (q *NextTurnSteers) Take(sessionID int64) []ConsumedSteer {
	e := q.sessions[sessionID]
	if e == nil || len(e.steers) == 0 {
		return nil
	}
	batch := cutAfterNow(q.nextBatch(e.steers))
	e.steers, e.handedOff = e.steers[len(batch):], true
	out := make([]ConsumedSteer, 0, len(batch))
	for _, st := range batch {
		out = append(out, st.Consumed())
	}
	return out
}

// nextBatch 从队首切出下一批。要自己占一轮的命令(压缩上下文)前面的先一起走,轮到它时只取它
// 自己,后面的等它那一轮结束。
func (q *NextTurnSteers) nextBatch(steers []SteerRequest) []SteerRequest {
	switch i := slices.IndexFunc(steers, q.solo); i {
	case -1:
		return steers
	case 0:
		return steers[:1]
	default:
		return steers[:i]
	}
}

// cutAfterNow 让「立即」的一批不带上「完成后发送」的：它们要等它那一轮也结束。
func cutAfterNow(batch []SteerRequest) []SteerRequest {
	if !slices.ContainsFunc(batch, func(st SteerRequest) bool { return st.Mode == DeliverNow }) {
		return batch
	}
	if i := slices.IndexFunc(batch, func(st SteerRequest) bool { return st.Mode == DeliverAfterTurn }); i > 0 {
		return batch[:i]
	}
	return batch
}

// HandedOff 报告是否处在「交回了一批、下一轮还没登记」的空档里。
func (q *NextTurnSteers) HandedOff(sessionID int64) bool {
	e := q.sessions[sessionID]
	return e != nil && e.handedOff
}

// EndHandoff 在下一轮登记时调用;还扣着的留到那一轮轮末。
func (q *NextTurnSteers) EndHandoff(sessionID int64) {
	if e := q.sessions[sessionID]; e != nil {
		e.handedOff = false
		q.dropIfEmpty(sessionID, e)
	}
}

// Holds 报告这一条是否还扣在这里(也就是还撤得回来)。
func (q *NextTurnSteers) Holds(sessionID int64, queuedID string) bool {
	return q.index(sessionID, queuedID) >= 0
}

// Find 交回还扣在这里的一条。
func (q *NextTurnSteers) Find(sessionID int64, queuedID string) (SteerRequest, bool) {
	at := q.index(sessionID, queuedID)
	if at < 0 {
		return SteerRequest{}, false
	}
	return q.sessions[sessionID].steers[at], true
}

func (q *NextTurnSteers) index(sessionID int64, queuedID string) int {
	e := q.sessions[sessionID]
	if e == nil {
		return -1
	}
	return slices.IndexFunc(e.steers, func(st SteerRequest) bool { return st.QueuedID == queuedID })
}

// Withdraw 撤回一条(queuedID 为空 = 全部),交回撤掉的编号;点名的那条不在队里时
// 第二个返回值为 false。
func (q *NextTurnSteers) Withdraw(sessionID int64, queuedID string) ([]string, bool) {
	e := q.sessions[sessionID]
	removed := []string{}
	if e != nil {
		e.steers = slices.DeleteFunc(e.steers, func(st SteerRequest) bool {
			if queuedID != "" && st.QueuedID != queuedID {
				return false
			}
			removed = append(removed, st.QueuedID)
			return true
		})
		q.dropIfEmpty(sessionID, e)
	}
	return removed, queuedID == "" || len(removed) > 0
}

// Forget 丢掉一条会话的全部记录。
func (q *NextTurnSteers) Forget(sessionID int64) { delete(q.sessions, sessionID) }

// Clear 丢掉所有会话的记录。
func (q *NextTurnSteers) Clear() { clear(q.sessions) }

func (q *NextTurnSteers) dropIfEmpty(sessionID int64, e *nextTurnEntry) {
	if len(e.steers) == 0 && !e.handedOff {
		delete(q.sessions, sessionID)
	}
}
