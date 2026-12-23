package hermes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

const insert = agentruntime.DeliverInsert

// turnsOf subscribes to the turns Hermes opens in the session, as a host does
// once Run returned.
func turnsOf(t *testing.T, rt any, sessionID int64) <-chan agentruntime.AutonomousTurn {
	t.Helper()
	src, ok := rt.(agentruntime.AutonomousTurnSource)
	require.True(t, ok, "the runtime hands over the turns Hermes opens")
	return src.AutonomousTurns(sessionID)
}

func nextTurn(t *testing.T, turns <-chan agentruntime.AutonomousTurn) agentruntime.AutonomousTurn {
	t.Helper()
	select {
	case turn, open := <-turns:
		require.True(t, open, "the session's turns ended")
		return turn
	case <-time.After(peerWait):
		require.FailNow(t, "Hermes' own turn was not handed over")
		return agentruntime.AutonomousTurn{}
	}
}

func requireNoTurn(t *testing.T, turns <-chan agentruntime.AutonomousTurn) {
	t.Helper()
	select {
	case turn := <-turns:
		require.Failf(t, "a turn nobody asked for", "%+v", turn)
	default:
	}
}

func requireNoPrompt(t *testing.T, g *fakeGateway) {
	t.Helper()
	select {
	case msg := <-g.prompts:
		require.Failf(t, "the model got a prompt", "%+v", msg)
	default:
	}
}

func inputBooked(events ...agentruntime.Event) int64 {
	var total int64
	for _, entry := range reported(events) {
		total += entry.Tokens.Input
	}
	return total
}

func texts(events []agentruntime.Event) string {
	var out string
	for _, ev := range events {
		if delta, ok := ev.(agentruntime.TextDelta); ok {
			out += delta.Text
		}
	}
	return out
}

func TestMissedSteer_IsAnsweredInATurnOfItsOwn(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.g.Spend(t, 1)
	s.steer(t, "a", insert)
	s.steer(t, "b", insert)
	s.g.Finish(t)
	events := collect(t, s.out)
	assert.Empty(t, consumedSteers(events), "the turn that ended did not read them")
	assert.Equal(t, agentruntime.Done{}, events[len(events)-1])
	assert.NoError(t, s.result.StopErr)

	turn := nextTurn(t, turns)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "a", Text: "text a"}, {QueuedID: "b", Text: "text b"}}, turn.Queued)
	assert.Equal(t, "text a\ntext b", s.g.Prompt(t).Text)
	assert.Equal(t, sentReceipt, s.steer(t, "c", insert), "the turn takes messages from the moment it is handed over")
	assert.Equal(t, "text c", s.g.ReadInserted(t).Text)

	s.g.push("tool.start", map[string]any{"tool_id": "t1", "name": "terminal", "args": map[string]any{"command": "ls"}})
	s.g.ask("srv-1", "approval", map[string]any{"command": "ls", "choices": []string{"once", "deny"}})
	var seen []agentruntime.Event
	for {
		ev, open := <-turn.Events
		require.True(t, open)
		seen = append(seen, ev)
		if _, asked := ev.(agentruntime.ExecApprovalRequested); asked {
			break
		}
	}
	_, err := s.rt.(agentruntime.ExecApprovalSink).ResolveExecApproval(context.Background(), steerSession, "srv-1", agentruntime.ApprovalDecisionAllowOnce)
	require.NoError(t, err)
	waitFor(t, peerWait, func() bool { return s.g.answered("srv-1") == `{"choice":"once"}` })
	s.g.push("tool.complete", map[string]any{"tool_id": "t1", "name": "terminal", "result": "out"})
	s.g.Spend(t, 10)
	s.g.Finish(t)
	seen = append(seen, collect(t, turn.Events)...)

	assert.Contains(t, seen, agentruntime.Event(agentruntime.ToolResult{ToolCallID: "t1", Content: "out"}))
	assert.Equal(t, "ok", texts(seen))
	assert.Equal(t, agentruntime.Done{}, seen[len(seen)-1])
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "c", Text: "text c"}}, consumedSteers(seen))
	assert.NoError(t, turn.Result.StopErr)
	assert.Equal(t, "stored-1", turn.Result.ProviderSessionID)
	require.NotNil(t, turn.Result.Usage)
	assert.Equal(t, 10, turn.Result.Usage.PromptTokens)
	assert.EqualValues(t, 1, inputBooked(events...))
	assert.EqualValues(t, 11, inputBooked(append(events, seen...)...), "each call is booked once")
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
	_, err = s.rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "x", Text: "x"})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// A message Hermes read is delivered: the rows of the turn say so.
func TestSteerReadInTheTurn_IsConfirmed(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "a", insert)
	s.g.ReadInserted(t)
	s.steer(t, "b", insert)
	s.g.ReadInserted(t)
	s.g.Finish(t)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "a", Text: "text a"}, {QueuedID: "b", Text: "text b"}},
		consumedSteers(collect(t, s.out)))
	assert.Zero(t, s.g.called("session.history"), "the turn's own report settles it")
	requireNoTurn(t, turns)
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
}

// Hermes joins what it reads at one point into one row, so the number of rows
// alone does not tell which messages were read.
func TestSteer_SomeReadSomeMissed(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "a", insert)
	s.steer(t, "b", insert)
	assert.Equal(t, "text a\ntext b", s.g.ReadInserted(t).Text)
	s.steer(t, "c", insert)
	s.g.Finish(t)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "a", Text: "text a"}, {QueuedID: "b", Text: "text b"}},
		consumedSteers(collect(t, s.out)))
	turn := nextTurn(t, turns)
	assert.Equal(t, []string{"c"}, steerIDs(turn.Queued))
	assert.Equal(t, "text c", s.g.Prompt(t).Text)
	s.g.Finish(t)
	assert.Empty(t, consumedSteers(collect(t, turn.Events)))
}

func TestSteer_UnconfirmedWhereHermesCannotTell(t *testing.T) {
	cases := map[string]func(*fakeGateway){
		"the turn's rows are not all known":      func(g *fakeGateway) { g.hideSteerRows = true },
		"the rows are joined and cannot be read": func(g *fakeGateway) { g.refuseCalls("session.history", "db unavailable") },
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			s := startSteerTurn(t)
			arrange(s.g)
			s.steer(t, "a", insert)
			s.steer(t, "b", insert)
			s.g.ReadInserted(t)
			s.g.Finish(t)
			got := consumedSteers(collect(t, s.out))
			assert.Equal(t, []string{"a", "b"}, steerIDs(got))
			for _, st := range got {
				assert.Equal(t, agentruntime.SteerNoteUnconfirmed, st.Note)
			}
		})
	}
}

// Where the frames do not tell, a turn that follows still does.
func TestMissedSteer_FollowUpWithoutRows(t *testing.T) {
	s := startSteerTurn(t)
	s.g.hideRows = true
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "a", insert)
	s.steer(t, "b", insert)
	s.g.Finish(t)
	assert.Empty(t, consumedSteers(collect(t, s.out)))
	assert.Equal(t, []string{"a", "b"}, steerIDs(nextTurn(t, turns).Queued))
}

type runResult struct {
	out    <-chan agentruntime.Event
	result *agentruntime.RunResult
	err    error
}

func runNext(ctx context.Context, s *steerTurn, rt agentruntime.Runtime, text string) <-chan runResult {
	started := make(chan runResult, 1)
	req := gatewayRequest(s.g, steerSession, text)
	req.ProviderSessionID = "stored-1"
	go func() {
		out, result, err := rt.Run(ctx, req)
		started <- runResult{out, result, err}
	}()
	return started
}

// finishNext lets the model read the next prompt and ends its turn with a reply
// only that turn gives.
func finishNext(t *testing.T, s *steerTurn, started <-chan runResult) {
	t.Helper()
	assert.Equal(t, "next", s.g.Prompt(t).Text)
	run := <-started
	require.NoError(t, run.err)
	s.g.end(map[string]any{"text": "next reply", "status": "complete"})
	assert.Equal(t, "next reply", texts(collect(t, run.out)))
	assert.NoError(t, run.result.StopErr)
	assert.Empty(t, s.g.foldedPrompts(), "a prompt must never become a correction of a running turn")
}

func TestNextPrompt_NeverTakesOverHermesOwnTurn(t *testing.T) {
	missOne := func(t *testing.T) (*steerTurn, <-chan agentruntime.AutonomousTurn) {
		s := startSteerTurn(t)
		turns := turnsOf(t, s.rt, steerSession)
		s.steer(t, "m", insert)
		return s, turns
	}
	finishExtra := func(t *testing.T, s *steerTurn, turn agentruntime.AutonomousTurn) {
		s.g.end(map[string]any{"text": "extra reply", "status": "complete"})
		assert.Equal(t, "extra reply", texts(collect(t, turn.Events)))
	}
	t.Run("sent before that turn starts", func(t *testing.T) {
		s, turns := missOne(t)
		s.g.followUpGate = make(chan struct{})
		s.g.Finish(t)
		require.Equal(t, agentruntime.TextDelta{Text: "ok"}, <-s.out)
		started := runNext(context.Background(), s, s.rt, "next")
		close(s.g.followUpGate)
		collect(t, s.out)
		assert.Equal(t, "text m", s.g.Prompt(t).Text)
		finishExtra(t, s, nextTurn(t, turns))
		finishNext(t, s, started)
	})
	t.Run("sent while that turn runs", func(t *testing.T) {
		s, turns := missOne(t)
		s.g.Finish(t)
		collect(t, s.out)
		assert.Equal(t, "text m", s.g.Prompt(t).Text)
		turn := nextTurn(t, turns)
		started := runNext(context.Background(), s, s.rt, "next")
		time.Sleep(20 * time.Millisecond)
		requireNoPrompt(t, s.g)
		finishExtra(t, s, turn)
		finishNext(t, s, started)
	})
	t.Run("sent after that turn", func(t *testing.T) {
		s, turns := missOne(t)
		s.g.Finish(t)
		collect(t, s.out)
		s.g.Prompt(t)
		finishExtra(t, s, nextTurn(t, turns))
		finishNext(t, s, runNext(context.Background(), s, s.rt, "next"))
	})
	t.Run("sent over a new connection while Hermes is still busy", func(t *testing.T) {
		s, _ := missOne(t)
		s.g.dropConnection()
		collect(t, s.out)
		started := runNext(context.Background(), s, New(), "next")
		waitFor(t, peerWait, func() bool { return s.g.called("session.resume") == 1 })
		s.g.ask("srv-1", "approval", map[string]any{"command": "ls", "choices": []string{"once"}})
		waitFor(t, peerWait, func() bool { return s.g.answered("srv-1") != "" })
		assert.Contains(t, s.g.answered("srv-1"), "cannot be answered", "nobody sees that turn, so it must not wait for us")
		s.g.end(map[string]any{"text": "first reply", "status": "complete"})
		assert.Equal(t, "text m", s.g.Prompt(t).Text)
		s.g.end(map[string]any{"text": "extra reply", "status": "complete"})
		finishNext(t, s, started)
	})
	t.Run("another turn claims the session just before", func(t *testing.T) {
		s := startSteerTurn(t)
		s.g.Finish(t)
		collect(t, s.out)
		release := s.g.withholdReplies("session.usage")
		started := runNext(context.Background(), s, s.rt, "next")
		waitFor(t, peerWait, func() bool { return s.g.called("session.usage") == 2 })
		s.g.runOther("other")
		release()
		assert.Equal(t, "other", s.g.Prompt(t).Text)
		waitFor(t, peerWait, func() bool { return s.g.called("prompt.submit") == 2 })
		s.g.Spend(t, 7)
		s.g.end(map[string]any{"text": "other reply", "status": "complete"})
		assert.Equal(t, "next", s.g.Prompt(t).Text)
		run := <-started
		require.NoError(t, run.err)
		s.g.Spend(t, 10)
		s.g.end(map[string]any{"text": "next reply", "status": "complete"})
		events := collect(t, run.out)
		assert.Equal(t, "next reply", texts(events))
		assert.EqualValues(t, 10, inputBooked(events...), "the other turn is not on this one's bill")
		assert.Empty(t, s.g.foldedPrompts())
	})
	t.Run("the user gives up waiting", func(t *testing.T) {
		s, _ := missOne(t)
		s.g.dropConnection()
		collect(t, s.out)
		ctx, cancel := context.WithCancel(context.Background())
		started := runNext(ctx, s, New(), "next")
		waitFor(t, peerWait, func() bool { return s.g.called("session.resume") == 1 })
		s.g.ask("srv-1", "approval", map[string]any{"command": "ls", "choices": []string{"once"}})
		waitFor(t, peerWait, func() bool { return s.g.answered("srv-1") != "" }) // it is waiting now
		cancel()
		run := <-started
		assert.ErrorIs(t, run.err, context.Canceled)
		waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == 1 })
		assert.Zero(t, s.g.called("prompt.submit")-1)
	})
}

// The wait for another turn can last as long as that turn does. Messages sent
// meanwhile are taken at once, and a stop that reaches the runtime only through
// Abort (agentred gives a turn a context nobody ends) works.
func TestWhileWaitingForAnotherTurn(t *testing.T) {
	const wait = 5 * time.Second
	for name, begin := range map[string]func(t *testing.T) (*steerTurn, steerable, <-chan runResult){
		"before the prompt is sent": func(t *testing.T) (*steerTurn, steerable, <-chan runResult) {
			s := startSteerTurn(t)
			s.g.dropConnection()
			collect(t, s.out)
			rt := New()
			started := runNext(context.Background(), s, rt, "next")
			waitFor(t, peerWait, func() bool { return s.g.called("session.resume") == 1 })
			s.g.ask("srv-1", "approval", map[string]any{"command": "ls", "choices": []string{"once"}})
			waitFor(t, peerWait, func() bool { return s.g.answered("srv-1") != "" })
			return s, rt, started
		},
		"with the prompt queued": func(t *testing.T) (*steerTurn, steerable, <-chan runResult) {
			s := startSteerTurn(t)
			s.g.Finish(t)
			collect(t, s.out)
			release := s.g.withholdReplies("session.usage")
			started := runNext(context.Background(), s, s.rt, "next")
			waitFor(t, peerWait, func() bool { return s.g.called("session.usage") == 2 })
			s.g.runOther("other")
			release()
			assert.Equal(t, "other", s.g.Prompt(t).Text)
			waitFor(t, peerWait, func() bool { return s.g.called("prompt.submit") == 2 })
			s.g.ask("srv-1", "approval", map[string]any{"command": "ls", "choices": []string{"once"}})
			waitFor(t, peerWait, func() bool { return s.g.answered("srv-1") != "" })
			return s, s.rt, started
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, rt, started := begin(t)
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			receipt, err := rt.Steer(ctx, steerSession, agentruntime.SteerRequest{QueuedID: "q", Text: "q"})
			require.NoError(t, err)
			assert.Equal(t, agentruntime.SteerReceipt{
				Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
			}, receipt)
			removed, err := rt.CancelSteer(ctx, steerSession, "q")
			require.NoError(t, err)
			assert.Equal(t, []string{"q"}, removed)

			_, err = rt.Abort(ctx, steerSession, 0)
			require.NoError(t, err)
			run := <-started
			assert.ErrorIs(t, run.err, agentruntime.ErrAborted)
			waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == 1 })
		})
	}
}

func TestHermesOwnTurn_CanBeStopped(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "m", insert)
	s.g.Finish(t)
	collect(t, s.out)
	turn := nextTurn(t, turns)
	s.g.Prompt(t)
	outcome, err := s.rt.Abort(context.Background(), steerSession, s.result.TurnToken)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindNone, outcome.TurnKind, "a late stop of the first turn does not hit the next one")
	assert.Zero(t, s.g.called("session.interrupt"))
	outcome, err = s.rt.Abort(context.Background(), steerSession, turn.TurnToken)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindAutonomous, outcome.TurnKind)
	s.g.Stopped(t)
	collect(t, turn.Events)
	assert.ErrorIs(t, turn.Result.StopErr, agentruntime.ErrAborted)
}

// A message that has to wait for the turn stays queued while Hermes' own turn
// runs, and is handed back after it.
func TestHeldMessage_WaitsForHermesOwnTurn(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "m", insert)
	s.steer(t, "later", agentruntime.DeliverAfterTurn)
	s.g.Finish(t)
	collect(t, s.out)
	assert.Empty(t, s.drain(), "Hermes is already running the next turn")
	turn := nextTurn(t, turns)
	s.g.Prompt(t)
	s.g.Finish(t)
	collect(t, turn.Events)
	assert.Equal(t, []string{"later"}, s.drain())
}

// Hermes can keep a message it accepted too late for the turn to itself; then no
// turn follows although the turn did not read it.
func TestMissedSteer_NoTurnFollows(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.g.noFollowUp = true
	s.steer(t, "m", insert)
	s.g.Finish(t)
	require.Equal(t, agentruntime.TextDelta{Text: "ok"}, <-s.out)
	s.steer(t, "waiting", insert)
	asked := time.Now()
	events := collect(t, s.out)
	assert.Less(t, time.Since(asked), 2*time.Second, "a message that waits cuts the wait short")
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "m", Text: "text m", Note: agentruntime.SteerNoteUnconfirmed}}, consumedSteers(events))
	assert.Equal(t, agentruntime.Done{}, events[len(events)-1])
	assert.Equal(t, []string{"waiting"}, s.drain())
	requireNoTurn(t, turns)
	finishNext(t, s, runNext(context.Background(), s, s.rt, "next"))
}

// The user stops while it is still open whether Hermes answers: it must not.
func TestMissedSteer_StoppedBeforeHermesTurn(t *testing.T) {
	stops := map[string]func(t *testing.T, s *steerTurn){
		"stop": func(t *testing.T, s *steerTurn) {
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
		},
		"context canceled": func(_ *testing.T, s *steerTurn) { s.cancel() },
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			s := startSteerTurn(t)
			turns := turnsOf(t, s.rt, steerSession)
			s.g.followUpGate = make(chan struct{})
			s.steer(t, "m", insert)
			s.steer(t, "held", agentruntime.DeliverAfterTurn)
			s.g.Finish(t)
			require.Equal(t, agentruntime.TextDelta{Text: "ok"}, <-s.out)
			asked := time.Now()
			stop(t, s)
			events := collect(t, s.out)
			assert.Less(t, time.Since(asked), 500*time.Millisecond, "the stop does not wait")
			assert.Empty(t, consumedSteers(events), "it is still undelivered")
			assert.Empty(t, s.drain())
			before := s.g.called("session.interrupt")
			s.g.noteStopped()
			close(s.g.followUpGate)
			waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == before+1 })
			waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
			requireNoPrompt(t, s.g)
			requireNoTurn(t, turns)
		})
	}
}

func TestMissedSteer_ConnectionLostBeforeHermesTurn(t *testing.T) {
	s := startSteerTurn(t)
	s.g.followUpGate = make(chan struct{})
	defer close(s.g.followUpGate)
	s.steer(t, "m", insert)
	s.g.Finish(t)
	require.Equal(t, agentruntime.TextDelta{Text: "ok"}, <-s.out)
	s.g.dropConnection()
	events := collect(t, s.out)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "m", Text: "text m", Note: agentruntime.SteerNoteUnconfirmed}}, consumedSteers(events))
	assert.NoError(t, s.result.StopErr)
}

// Hermes runs a steer it did not get to even after a stop. Nobody asked for that
// turn any more: it is stopped before the model sees anything.
func TestStoppedTurn_UnreadSteerIsNotAnswered(t *testing.T) {
	ends := map[string]func(t *testing.T, s *steerTurn){
		"the user stopped it": func(t *testing.T, s *steerTurn) {
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
			s.g.Stopped(t)
		},
		"its context was canceled": func(t *testing.T, s *steerTurn) {
			s.cancel()
			s.g.Stopped(t)
		},
		"its context was canceled and Hermes took long to end it": func(t *testing.T, s *steerTurn) {
			s.cancel()
			collectUntilClosed(t, s.out) // the stop does not wait for the gateway
			s.g.Stopped(t)
		},
		"it failed": func(t *testing.T, s *steerTurn) { s.g.Fail(t) },
		"it made way for another message": func(t *testing.T, s *steerTurn) {
			s.steer(t, "now", agentruntime.DeliverNow)
			s.g.Stopped(t)
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			s := startSteerTurn(t)
			turns := turnsOf(t, s.rt, steerSession)
			activity := s.rt.(agentruntime.SubagentActivitySource).SubagentActivity(steerSession)
			s.g.mu.Lock()
			s.g.followUpGate = make(chan struct{})
			s.g.mu.Unlock()
			s.steer(t, "m", insert)
			end(t, s)
			collectUntilClosed(t, s.out)
			interrupts := s.g.called("session.interrupt")

			started := runNext(context.Background(), s, s.rt, "next")
			time.Sleep(20 * time.Millisecond)
			requireNoPrompt(t, s.g)
			s.g.mu.Lock()
			s.g.spent += 5
			s.g.mu.Unlock()
			close(s.g.followUpGate)
			finishNext(t, s, started)
			assert.Equal(t, interrupts+1, s.g.called("session.interrupt"))
			requireNoTurn(t, turns)
			select {
			case act := <-activity:
				assert.Empty(t, act.ToolCallID, "usage only")
				assert.EqualValues(t, 5, inputBooked(collect(t, act.Events)...))
			case <-time.After(peerWait):
				require.Fail(t, "what that turn cost was not booked")
			}
		})
	}
}

// The stopped turn already holds the message: nothing follows, nothing to wait for.
func TestStoppedTurn_SteerItReadNeedsNoSecondStop(t *testing.T) {
	s := startSteerTurn(t)
	s.steer(t, "m", insert)
	s.g.ReadInserted(t)
	_, err := s.rt.Abort(context.Background(), steerSession, 0)
	require.NoError(t, err)
	s.g.Stopped(t)
	got := consumedSteers(collect(t, s.out))
	require.Len(t, got, 1)
	assert.Equal(t, agentruntime.SteerNoteSentBeforeStop, got[0].Note)
	waitFor(t, time.Second, func() bool { return s.g.connections() == 0 })
	assert.Equal(t, 1, s.g.called("session.interrupt"))
}

func TestCloseSession_EndsHermesTurns(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.steer(t, "m", insert)
	s.g.Finish(t)
	collect(t, s.out)
	turn := nextTurn(t, turns)
	s.rt.(interface {
		CloseSession(ctx context.Context, sessionID int64)
	}).CloseSession(context.Background(), steerSession)
	collect(t, turn.Events)
	assert.Error(t, turn.Result.StopErr)
	select {
	case _, open := <-turns:
		assert.False(t, open)
	case <-time.After(peerWait):
		assert.Fail(t, "the session's turns never end")
	}
	_, open := <-turnsOf(t, s.rt, steerSession)
	assert.False(t, open, "an unknown session has no turns")
}

func collectUntilClosed(t *testing.T, out <-chan agentruntime.Event) []agentruntime.Event {
	t.Helper()
	var events []agentruntime.Event
	deadline := time.After(peerWait)
	for {
		select {
		case ev, open := <-out:
			if !open {
				return events
			}
			events = append(events, ev)
		case <-deadline:
			require.FailNow(t, "the turn never ended")
		}
	}
}

var _ steertest.UsagePeer = (*fakeGateway)(nil)

// The frames recorded from Hermes 0.23.4 for a steer it missed that then ran a
// command, trimmed to the fields read here.
func TestMissedSteer_RecordedFrames(t *testing.T) {
	fake := newFakeSession()
	fake.steerQueued = true
	rt := NewWithCredentials(func(context.Context, sessionSpec) (Session, error) { return fake, nil }, nil)
	out, _, err := rt.Run(context.Background(), runRequest(steerSession))
	require.NoError(t, err)
	turns := rt.AutonomousTurns(steerSession)
	_, err = rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "RUNTOOLS one"})
	require.NoError(t, err)
	for _, frame := range [][2]string{
		{"message.start", `{"turn_id":"e079a5a2e3e34977bee352ccd73d0cfb"}`},
		{"message.delta", `{"offset":0,"segment":0,"text":"SLOW 0 1","turn_id":"e079a5a2e3e34977bee352ccd73d0cfb"}`},
		{"message.complete", `{"persisted_turn":{"complete":true,"final_assistant_row_id":110,"row_ids":[108,110],"user_row_id":108,"user_row_ids":[108]},"status":"complete","text":"SLOW 0 1","usage":{"calls":1,"completion":5,"input":10,"model":"mock","output":5,"prompt":10,"reasoning":0,"total":15}}`},
		{"session.info", `{"running":false,"usage":{"calls":1,"completion":5,"input":10,"model":"mock","output":5,"prompt":10,"reasoning":0,"total":15}}`},
		{"message.start", `{"turn_id":"93d479de30e34e9f8f2b728c919ce04d"}`},
		{"tool.generating", `{"name":"terminal"}`},
		{"tool.start", `{"args":{"command":"sleep 6; echo AAA"},"context":"sleep 6 + 1 command","name":"terminal","tool_id":"call_1798024706723388680"}`},
		{"tool.complete", `{"args":{"command":"sleep 6; echo AAA"},"duration_s":7.35,"name":"terminal","result":{"error":null,"exit_code":0,"output":"AAA"},"tool_id":"call_1798024706723388680"}`},
		{"message.delta", `{"offset":0,"segment":0,"text":"DONE","turn_id":"93d479de30e34e9f8f2b728c919ce04d"}`},
		{"message.complete", `{"persisted_turn":{"complete":true,"final_assistant_row_id":126,"row_ids":[114,115,125,126],"user_row_id":114,"user_row_ids":[114]},"status":"complete","text":"DONE","usage":{"calls":3,"completion":15,"input":30,"model":"mock","output":15,"prompt":30,"reasoning":0,"total":45}}`},
	} {
		fake.push(Event{Kind: EventKind(frame[0]), Session: fake.liveSID, Payload: []byte(frame[1])})
	}
	first := collect(t, out)
	assert.Equal(t, "SLOW 0 1", texts(first))
	turn := nextTurn(t, turns)
	second := collect(t, turn.Events)
	assert.Equal(t, "DONE", texts(second))
	assert.EqualValues(t, 10, inputBooked(first...))
	assert.EqualValues(t, 20, inputBooked(second...))
	assert.Equal(t, "mock", turn.Result.Model)
	var tools []string
	for _, ev := range second {
		switch ev := ev.(type) {
		case agentruntime.ToolCall:
			tools = append(tools, "call "+ev.Name)
		case agentruntime.ToolResult:
			tools = append(tools, "result of "+ev.ToolCallID)
		}
	}
	assert.Equal(t, []string{"call terminal", "result of call_1798024706723388680"}, tools)
}

// keepSteer runs a turn whose steer Hermes keeps past the end, and leaves Hermes
// free to use it from then on.
func keepSteer(t *testing.T, end func(t *testing.T, s *steerTurn)) (*steerTurn, <-chan agentruntime.AutonomousTurn) {
	t.Helper()
	s := startSteerTurn(t)
	s.rt.(*Runtime).waits.grace = time.Second
	turns := turnsOf(t, s.rt, steerSession)
	s.g.mu.Lock()
	s.g.noFollowUp = true
	s.g.mu.Unlock()
	s.steer(t, "kept", insert)
	end(t, s)
	collect(t, s.out)
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
	s.g.mu.Lock()
	s.g.noFollowUp = false
	s.g.mu.Unlock()
	return s, turns
}

func finishNormally(t *testing.T, s *steerTurn) { s.g.Finish(t) }

func stopIt(t *testing.T, s *steerTurn) {
	_, err := s.rt.Abort(context.Background(), steerSession, 0)
	require.NoError(t, err)
	s.g.Stopped(t)
}

// beginNext starts the user's next turn and lets the model read its prompt.
func beginNext(t *testing.T, s *steerTurn) runResult {
	t.Helper()
	started := runNext(context.Background(), s, s.rt, "next")
	require.Equal(t, "next", s.g.Prompt(t).Text)
	run := <-started
	require.NoError(t, run.err)
	return run
}

// Hermes accepted the message too late for the turn and runs it after the next
// one. It is in the transcript already, so only the turn is new.
func TestKeptSteer_ItsTurnIsShown(t *testing.T) {
	s, turns := keepSteer(t, finishNormally)
	run := beginNext(t, s)
	assert.Equal(t, sentReceipt, s.steer(t, "own", insert))
	s.g.Finish(t)
	assert.Empty(t, consumedSteers(collect(t, run.out)))
	turn := nextTurn(t, turns)
	assert.Equal(t, []string{"own"}, steerIDs(turn.Queued), "the kept one was already accounted for")
	assert.Equal(t, "queued_message", turn.Trigger)
	assert.Equal(t, "text kept\ntext own", s.g.Prompt(t).Text)
	s.g.Finish(t)
	assert.Equal(t, "ok", texts(collect(t, turn.Events)))

	s, turns = keepSteer(t, finishNormally)
	run = beginNext(t, s)
	s.g.Finish(t)
	assert.Empty(t, consumedSteers(collect(t, run.out)))
	turn = nextTurn(t, turns)
	assert.Empty(t, turn.Queued)
	assert.Equal(t, "external", turn.Trigger, "the host names it as a turn Hermes opened, not as a finished background task")
	assert.Equal(t, "text kept", s.g.Prompt(t).Text)
	outcome, err := s.rt.Abort(context.Background(), steerSession, turn.TurnToken)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindAutonomous, outcome.TurnKind)
	s.g.Stopped(t)
	collect(t, turn.Events)
	assert.ErrorIs(t, turn.Result.StopErr, agentruntime.ErrAborted)
}

func TestKeptSteer_ReadByTheNextTurn(t *testing.T) {
	s, turns := keepSteer(t, finishNormally)
	run := beginNext(t, s)
	s.steer(t, "own", insert)
	assert.Equal(t, "text kept\ntext own", s.g.ReadInserted(t).Text)
	s.g.Finish(t)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "own", Text: "text own"}}, consumedSteers(collect(t, run.out)))
	requireNoTurn(t, turns)
}

func TestKeptSteer_NextTurnIsStopped(t *testing.T) {
	s, turns := keepSteer(t, finishNormally)
	run := beginNext(t, s)
	stopIt(t, s)
	assert.Empty(t, consumedSteers(collect(t, run.out)))
	waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == 2 && s.g.connections() == 0 })
	requireNoPrompt(t, s.g)
	requireNoTurn(t, turns)
}

// The user was told the message is undelivered: Hermes must not run it later.
func TestKeptSteer_OfAStoppedTurnNeverRuns(t *testing.T) {
	s, turns := keepSteer(t, stopIt)
	run := beginNext(t, s)
	s.g.mu.Lock()
	s.g.stopped, s.g.followUpGate = true, make(chan struct{})
	s.g.mu.Unlock()
	s.g.Finish(t)
	ended := time.Now()
	collect(t, run.out)
	assert.Less(t, time.Since(ended), 500*time.Millisecond, "the turn does not wait for it")
	close(s.g.followUpGate)
	waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == 2 && s.g.connections() == 0 })
	requireNoPrompt(t, s.g)
	requireNoTurn(t, turns)
}

// A turn that failed may never have come to the point where Hermes hands it on.
func TestKeptSteer_SurvivesAFailedTurn(t *testing.T) {
	s, turns := keepSteer(t, finishNormally)
	s.g.mu.Lock()
	s.g.noFollowUp = true
	s.g.mu.Unlock()
	run := beginNext(t, s)
	s.g.Fail(t)
	collect(t, run.out)
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
	s.g.mu.Lock()
	s.g.noFollowUp, s.g.stopped, s.g.followUpGate = false, true, make(chan struct{})
	s.g.mu.Unlock()
	run = beginNext(t, s)
	s.g.Finish(t)
	collect(t, run.out)
	close(s.g.followUpGate)
	waitFor(t, peerWait, func() bool { return s.g.called("session.interrupt") == 1 && s.g.connections() == 0 })
	requireNoPrompt(t, s.g)
	requireNoTurn(t, turns)
}

// Hermes no longer has it, after a restart for one.
func TestKeptSteer_GoneFromHermes(t *testing.T) {
	forget := func(t *testing.T) (*steerTurn, <-chan agentruntime.AutonomousTurn) {
		s, turns := keepSteer(t, finishNormally)
		s.g.mu.Lock()
		s.g.steers = nil
		s.g.mu.Unlock()
		return s, turns
	}
	t.Run("the watch ends with the next turn", func(t *testing.T) {
		s, turns := forget(t)
		for _, quick := range []bool{false, true} {
			run := beginNext(t, s)
			s.g.Finish(t)
			ended := time.Now()
			assert.Empty(t, consumedSteers(collect(t, run.out)))
			assert.Equal(t, quick, time.Since(ended) < 500*time.Millisecond)
		}
		requireNoTurn(t, turns)
	})
	t.Run("it is not mistaken for another message", func(t *testing.T) {
		s, turns := forget(t)
		run := beginNext(t, s)
		s.steer(t, "own", insert)
		s.g.ReadInserted(t)
		s.g.Finish(t)
		assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "own", Text: "text own"}}, consumedSteers(collect(t, run.out)))
		requireNoTurn(t, turns)
	})
}

// Missed one, accepted the next too late: Hermes answers them in two turns.
func TestKeptSteer_BehindAMissedOne(t *testing.T) {
	s := startSteerTurn(t)
	turns := turnsOf(t, s.rt, steerSession)
	s.g.mu.Lock()
	s.g.tooLate = 1
	s.g.mu.Unlock()
	for _, id := range []string{"a", "b", "late"} {
		s.steer(t, id, insert)
	}
	s.g.Finish(t)
	collect(t, s.out)
	turn := nextTurn(t, turns)
	assert.Equal(t, []string{"a", "b", "late"}, steerIDs(turn.Queued))
	assert.Equal(t, "text a\ntext b", s.g.Prompt(t).Text)
	s.g.Finish(t)
	assert.Empty(t, consumedSteers(collect(t, turn.Events)))
	turn = nextTurn(t, turns)
	assert.Empty(t, turn.Queued)
	assert.Equal(t, "text late", s.g.Prompt(t).Text)
	s.g.Finish(t)
	assert.Equal(t, "ok", texts(collect(t, turn.Events)))
	waitFor(t, peerWait, func() bool { return s.g.connections() == 0 })
}
