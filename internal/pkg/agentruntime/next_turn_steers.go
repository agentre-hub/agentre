package agentruntime

import (
	"slices"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/steerbatch"
)

// NextTurnSteers 是 runtime 扣在 agentre 这边、留给下一轮的插话。插话一旦送进 codex / pi
// 就由它们在当前这一轮里消费,撤不回来,也等不了;不能进当前这一轮的因此留在这里,轮末
// 由 DrainPending 按批交回(切批规则见 steerbatch)。
//
// 它不自带锁:「有没有在飞的一轮」与「扣下这一条」必须是同一次判定,由 runtime 那把管着
// 在飞轮次的锁一起保护。
type NextTurnSteers struct {
	backendType string
	sessions    map[int64]*nextTurnEntry
}

type nextTurnEntry struct {
	steers []ConsumedSteer
	// handedOff 表示刚交回过一批、调用方紧接着要开下一轮:这段空档里到达的插话没有流
	// 可送,同样接住(SteerDrainer 契约),下一轮登记时清掉。
	handedOff bool
}

// NewNextTurnSteers 返回一份空的;后端类型决定哪些插话要自己占一轮。
func NewNextTurnSteers(backendType engine_profile_entity.BackendType) *NextTurnSteers {
	return &NextTurnSteers{backendType: string(backendType), sessions: map[int64]*nextTurnEntry{}}
}

func (q *NextTurnSteers) solo(st ConsumedSteer) bool {
	return IsCompactCommand(q.backendType, st.Text)
}

// Hold 把一条插话排到队尾。
func (q *NextTurnSteers) Hold(sessionID int64, queuedID, text string) {
	e := q.sessions[sessionID]
	if e == nil {
		e = &nextTurnEntry{}
		q.sessions[sessionID] = e
	}
	e.steers = append(e.steers, ConsumedSteer{QueuedID: queuedID, Text: text})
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
	batch, rest := steerbatch.Next(e.steers, q.solo)
	e.steers, e.handedOff = rest, true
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
	e := q.sessions[sessionID]
	return e != nil && slices.ContainsFunc(e.steers, func(st ConsumedSteer) bool { return st.QueuedID == queuedID })
}

// Withdraw 撤回一条(queuedID 为空 = 全部),交回撤掉的编号;点名的那条不在队里时
// 第二个返回值为 false。
func (q *NextTurnSteers) Withdraw(sessionID int64, queuedID string) ([]string, bool) {
	e := q.sessions[sessionID]
	removed := []string{}
	if e != nil {
		e.steers = slices.DeleteFunc(e.steers, func(st ConsumedSteer) bool {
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
