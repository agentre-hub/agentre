package hermes

import (
	"encoding/json"
	"time"
)

// followUpGrace is how long a turn waits for Hermes to re-enter the session once
// every background subagent has finished. Hermes re-enters within a fraction of
// a second; when it drops a result instead, no frame says so and the turn ends.
var followUpGrace = 5 * time.Second

// delegations decides whether a finished message also ends the turn.
//
// A top-level delegate_task always runs in the background (Hermes v0.23.4): the
// model closes its message right away, and when the children finish Hermes starts
// another message in the same session, unprompted, to hand their results back.
// All of it answers the one prompt the user sent. The count is kept from this
// session's own frames, because the `active_subagents` the gateway reports covers
// every session of the serve.
type delegations struct {
	// live holds the running children of each background delegation.
	live map[string]map[string]bool
	// owed counts delegations that finished and have not re-entered yet.
	owed int
}

func (d *delegations) started(payload json.RawMessage) {
	p, ok := decodePayload[subagentPayload](payload)
	// A child without a delegation id ran synchronously; a nested one reports to
	// its own parent. Neither re-enters this session.
	if !ok || p.DelegationID == "" || p.SubagentID == "" || p.Depth != 0 {
		return
	}
	if d.live == nil {
		d.live = map[string]map[string]bool{}
	}
	if d.live[p.DelegationID] == nil {
		d.live[p.DelegationID] = map[string]bool{}
	}
	d.live[p.DelegationID][p.SubagentID] = true
}

func (d *delegations) finished(payload json.RawMessage) {
	p, _ := decodePayload[subagentPayload](payload)
	children := d.live[p.DelegationID]
	if !children[p.SubagentID] {
		return
	}
	delete(children, p.SubagentID)
	if len(children) == 0 {
		delete(d.live, p.DelegationID)
		d.owed++
	}
}

// reentered records that Hermes started the message handing one result back.
func (d *delegations) reentered() { d.owed = max(d.owed-1, 0) }

func (d *delegations) pending() bool { return len(d.live) > 0 || d.owed > 0 }

// grace is the channel that ends the wait, nil while a child is still running:
// it may take as long as it needs, and the user can stop the turn.
func (d *delegations) grace() <-chan time.Time {
	if len(d.live) > 0 {
		return nil
	}
	return time.After(followUpGrace)
}
