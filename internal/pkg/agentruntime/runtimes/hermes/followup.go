package hermes

import (
	"encoding/json"
	"time"
)

// followUpGrace is how long a turn waits for Hermes to re-enter the session once
// every background subagent has finished. Hermes re-enters within a fraction of
// a second; when it drops a result instead, no frame says so and the turn ends.
var followUpGrace = 5 * time.Second

// followUps decides whether a finished message also ends the turn.
//
// A top-level delegate_task always runs in the background (Hermes v0.23.4): the
// model closes its message right away, and when the children finish Hermes starts
// another message in the same session, unprompted, to hand their results back.
// All of it answers the one prompt the user sent. The count is kept from this
// session's own frames, because the `active_subagents` the gateway reports covers
// every session of the serve.
type followUps struct {
	// live holds the running children of each background delegation.
	live map[string]map[string]bool
	// owed counts delegations that finished and have not re-entered yet.
	owed int
}

func (f *followUps) started(payload json.RawMessage) {
	p, ok := decodePayload[subagentPayload](payload)
	// A child without a delegation id ran synchronously; a nested one reports to
	// its own parent. Neither re-enters this session.
	if !ok || p.DelegationID == "" || p.SubagentID == "" || p.Depth != 0 {
		return
	}
	if f.live == nil {
		f.live = map[string]map[string]bool{}
	}
	if f.live[p.DelegationID] == nil {
		f.live[p.DelegationID] = map[string]bool{}
	}
	f.live[p.DelegationID][p.SubagentID] = true
}

func (f *followUps) finished(payload json.RawMessage) {
	p, _ := decodePayload[subagentPayload](payload)
	children := f.live[p.DelegationID]
	if !children[p.SubagentID] {
		return
	}
	delete(children, p.SubagentID)
	if len(children) == 0 {
		delete(f.live, p.DelegationID)
		f.owed++
	}
}

// reentered records that Hermes started the message handing one result back.
func (f *followUps) reentered() { f.owed = max(f.owed-1, 0) }

func (f *followUps) pending() bool { return len(f.live) > 0 || f.owed > 0 }

// grace is the channel that ends the wait, nil while a child is still running:
// it may take as long as it needs, and the user can stop the turn.
func (f *followUps) grace() <-chan time.Time {
	if len(f.live) > 0 {
		return nil
	}
	return time.After(followUpGrace)
}
