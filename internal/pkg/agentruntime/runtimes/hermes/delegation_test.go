package hermes

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// A turn is held open for its background subagents, and Hermes answers a steer the
// turn missed in a turn of its own. These tests have both happen to one turn.

// until collects events up to and including the first one that satisfies done.
func until(t *testing.T, events <-chan agentruntime.Event, done func(agentruntime.Event) bool) []agentruntime.Event {
	t.Helper()
	var got []agentruntime.Event
	deadline := time.After(peerWait)
	for {
		select {
		case ev, open := <-events:
			require.True(t, open, "the turn ended early: %v", got)
			got = append(got, ev)
			if done(ev) {
				return got
			}
		case <-deadline:
			require.Failf(t, "the event never came", "%v", got)
		}
	}
}

func isText(ev agentruntime.Event) bool { _, ok := ev.(agentruntime.TextDelta); return ok }

func isConsumed(ev agentruntime.Event) bool { _, ok := ev.(agentruntime.SteerConsumed); return ok }

// idle waits until the runtime has seen that the turn only waits for subagents.
func (s *steerTurn) idle(t *testing.T) {
	t.Helper()
	rt := s.rt.(*Runtime)
	waitFor(t, peerWait, func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		turn := rt.active[steerSession]
		return turn != nil && turn.idling
	})
}

func TestDelegation_AMissedSteerIsAnsweredWhileTheSubagentRuns(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.g.delegate("d1")
	s.g.Spend(t, 1)
	s.steer(t, "read", insert)
	s.g.ReadInserted(t)
	s.steer(t, "missed", insert)
	s.g.Finish(t)
	first := collect(t, s.out)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "read", Text: "text read"}}, consumedSteers(first))
	assert.Equal(t, agentruntime.Done{}, first[len(first)-1])

	turn := nextTurn(t, turns)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "missed", Text: "text missed"}}, turn.Queued)
	assert.Equal(t, "text missed", s.g.Prompt(t).Text)
	s.g.Spend(t, 10)
	s.g.Finish(t)
	second := until(t, turn.Events, isText)
	s.g.delegationDone("d1", 1000)
	assert.Equal(t, "result d1", s.g.Prompt(t).Text)
	s.g.Spend(t, 100)
	s.g.Finish(t)
	second = append(second, collect(t, turn.Events)...)

	assert.Equal(t, "ok\n\nok", texts(second), "the turn that is open takes the subagent's result")
	assert.EqualValues(t, 1, inputBooked(first...))
	assert.EqualValues(t, 1110, inputBooked(second...))
	assert.Empty(t, consumedSteers(second))
	requireNoTurn(t, turns)
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
}

// The subagent is done before the turn: its result and the missed steer are due at
// the same time, and nothing but the rows of the turn says which one Hermes started.
func TestDelegation_ResultAndMissedSteerAreDueTogether(t *testing.T) {
	setup := func(t *testing.T, resultsFirst bool) (*steerTurn, <-chan agentruntime.AutonomousTurn, agentruntime.AutonomousTurn) {
		s := startSteerTurn(t)
		turns := turnsOf(t, s.rt, steerSession)
		s.g.mu.Lock()
		s.g.resultsFirst = resultsFirst
		s.g.mu.Unlock()
		s.g.delegate("d1")
		s.g.delegationDone("d1", 1000)
		s.steer(t, "m", insert)
		s.g.Spend(t, 1)
		s.g.Finish(t)
		assert.EqualValues(t, 1001, inputBooked(collect(t, s.out)...))
		return s, turns, nextTurn(t, turns)
	}
	t.Run("the steer first", func(t *testing.T) {
		s, turns, turn := setup(t, false)
		assert.Equal(t, []string{"m"}, steerIDs(turn.Queued))
		assert.Equal(t, "text m", s.g.Prompt(t).Text)
		s.g.Finish(t)
		assert.Equal(t, "result d1", s.g.Prompt(t).Text)
		s.g.Spend(t, 10)
		s.g.Finish(t)
		events := collect(t, turn.Events)
		assert.Equal(t, "ok\n\nok", texts(events))
		assert.EqualValues(t, 10, inputBooked(events...))
		requireNoTurn(t, turns)
	})
	t.Run("the result first", func(t *testing.T) {
		s, turns, turn := setup(t, true)
		assert.Equal(t, "result d1", s.g.Prompt(t).Text)
		s.g.Finish(t)
		assert.Equal(t, "text m", s.g.Prompt(t).Text)
		assert.Equal(t, "ok", texts(collect(t, turn.Events)))
		answer := nextTurn(t, turns)
		assert.Empty(t, answer.Queued, "the message is in the transcript already")
		s.g.Spend(t, 10)
		s.g.Finish(t)
		events := collect(t, answer.Events)
		assert.Equal(t, "ok", texts(events), "its answer is shown, too")
		assert.EqualValues(t, 10, inputBooked(events...))
		waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
	})
}

// While the turn waits, Hermes runs nothing that could read a message.
func TestDelegation_SteerWhileTheTurnWaits(t *testing.T) {
	wait := func(t *testing.T) *steerTurn {
		s := startSteerTurn(t)
		s.g.delegate("d1")
		s.g.Finish(t)
		s.idle(t)
		return s
	}
	t.Run("an insert waits for the end of the turn, and can go in once Hermes runs again", func(t *testing.T) {
		s := wait(t)
		assert.Equal(t, afterReceipt, s.steer(t, "m", insert))
		assert.Equal(t, afterReceipt, s.steer(t, "later", insert))
		_, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", insert)
		require.ErrorIs(t, err, agentruntime.ErrUnsupported)
		assert.Zero(t, s.g.called("session.steer"))

		s.g.delegationDone("d1", 5)
		s.g.Prompt(t)
		waitFor(t, peerWait, func() bool {
			_, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", insert)
			return err == nil
		})
		assert.Equal(t, "text m", s.g.ReadInserted(t).Text)
		s.g.Finish(t)
		events := collect(t, s.out)
		assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "m", Text: "text m"}}, consumedSteers(events))
		assert.Equal(t, "ok\n\nok", texts(events))
		assert.Equal(t, []string{"later"}, s.drain())
	})
	t.Run("now ends the wait", func(t *testing.T) {
		s := wait(t)
		assert.Equal(t, agentruntime.DeliverNow, s.steer(t, "m", agentruntime.DeliverNow).Mode)
		events := collect(t, s.out)
		assert.True(t, s.result.Preempted)
		assert.NoError(t, s.result.StopErr)
		assert.Equal(t, agentruntime.Done{}, events[len(events)-1])
		assert.Equal(t, []string{"m"}, s.drain())
	})
	t.Run("a held one is sent now", func(t *testing.T) {
		s := wait(t)
		s.steer(t, "m", agentruntime.DeliverAfterTurn)
		_, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", agentruntime.DeliverNow)
		require.NoError(t, err)
		collect(t, s.out)
		assert.True(t, s.result.Preempted)
		assert.Equal(t, []string{"m"}, s.drain())
	})
}

func TestDelegation_StopEndsBothWaits(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T, s *steerTurn){
		"the user stopped it": func(t *testing.T, s *steerTurn) {
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
			require.ErrorIs(t, collectStopErr(t, s), agentruntime.ErrAborted)
		},
		"its context was canceled": func(t *testing.T, s *steerTurn) {
			s.cancel()
			require.ErrorIs(t, collectStopErr(t, s), context.Canceled)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := startSteerTurn(t)
			turns := turnsOf(t, s.rt, steerSession)
			gate := make(chan struct{})
			s.g.mu.Lock()
			s.g.followUpGate = gate
			s.g.mu.Unlock()
			s.g.delegate("d1")
			s.g.Spend(t, 1)
			s.steer(t, "m", insert)
			s.steer(t, "held", agentruntime.DeliverAfterTurn)
			s.g.Finish(t)
			s.idle(t)
			s.g.noteStopped()
			stop(t, s)
			assert.Empty(t, s.drain())

			started := runNext(context.Background(), s, s.rt, "next")
			time.Sleep(20 * time.Millisecond)
			close(gate) // Hermes starts on the missed steer and is stopped at once
			finishNext(t, s, started)
			requireNoTurn(t, turns)
		})
	}
}

// collectStopErr drains the stopped turn; the message it missed is not in it.
func collectStopErr(t *testing.T, s *steerTurn) error {
	t.Helper()
	events := collect(t, s.out)
	assert.False(t, slices.ContainsFunc(events, isConsumed), "it goes back to the user")
	assert.EqualValues(t, 1, inputBooked(events...))
	return s.result.StopErr
}
