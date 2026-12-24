package hermes

import (
	"context"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

func TestSteerContract(t *testing.T) {
	steertest.Run(t, func(t *testing.T) steertest.Fixture {
		g := newFakeGateway(t)
		g.stopsItself = true
		return steertest.Fixture{Runtime: New(), Peer: g, Request: gatewayRequest(g, 51, "")}
	})
}

// Every model call is booked exactly once, however its turn ends.
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		g := newFakeGateway(t)
		g.stopsItself = true
		return steertest.Fixture{Runtime: New(), Peer: g, Request: gatewayRequest(g, 51, "")}
	}, nil)
}

type steerable interface {
	agentruntime.Runtime
	agentruntime.Aborter
	agentruntime.Steerer
	agentruntime.SteerModeChanger
	agentruntime.SteerCanceler
	agentruntime.SteerDrainer
	agentruntime.DeliveryProfiler
}

const steerSession = int64(52)

type steerTurn struct {
	g      *fakeGateway
	rt     steerable
	out    <-chan agentruntime.Event
	result *agentruntime.RunResult
	cancel context.CancelFunc
}

func startSteerTurn(t *testing.T) *steerTurn {
	t.Helper()
	g := newFakeGateway(t)
	rt, ok := any(New()).(steerable)
	require.True(t, ok, "the runtime takes messages while a turn runs")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out, result, err := rt.Run(ctx, gatewayRequest(g, steerSession, "work"))
	require.NoError(t, err)
	g.Prompt(t)
	return &steerTurn{g: g, rt: rt, out: out, result: result, cancel: cancel}
}

func (s *steerTurn) steer(t *testing.T, id string, mode agentruntime.DeliveryMode, extra ...cagoblocks.ContentBlock) agentruntime.SteerReceipt {
	t.Helper()
	req := agentruntime.SteerRequest{QueuedID: id, Text: "text " + id, Mode: mode}
	if len(extra) > 0 {
		req.Blocks = append([]cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: req.Text}}, extra...)
	}
	receipt, err := s.rt.Steer(context.Background(), steerSession, req)
	require.NoError(t, err)
	return receipt
}

func (s *steerTurn) drain() []string {
	return steerIDs(s.rt.DrainPending(context.Background(), steerSession))
}

var (
	sentReceipt  = agentruntime.SteerReceipt{Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent}
	afterReceipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true,
	}
)

func TestDeliveryProfile(t *testing.T) {
	rt, ok := any(New()).(steerable)
	require.True(t, ok)
	assert.Equal(t, agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
	}, rt.DeliveryProfile(steerSession))
}

// Nothing takes back a steer Hermes accepted: it can only be waited out.
func TestSteerInsert_SentMessageIsLocked(t *testing.T) {
	s := startSteerTurn(t)
	assert.Equal(t, sentReceipt, s.steer(t, "m", agentruntime.DeliverInsert))
	for _, mode := range []agentruntime.DeliveryMode{agentruntime.DeliverNow, agentruntime.DeliverAfterTurn} {
		_, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", mode)
		assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
	}
	_, err := s.rt.CancelSteer(context.Background(), steerSession, "m")
	assert.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
	removed, err := s.rt.CancelSteer(context.Background(), steerSession, "")
	assert.NoError(t, err)
	assert.Empty(t, removed)
	assert.Equal(t, "text m", s.g.ReadInserted(t).Text)
	assert.Zero(t, s.g.called("session.interrupt"))
	assert.Zero(t, s.g.called("session.redirect"))
	s.g.Finish(t)
	collect(t, s.out)
	assert.Empty(t, s.drain())
}

// An error answer means the same as "rejected": Hermes did not take it. It
// answers so while the turn's agent is still being built, for one.
func TestSteerInsert_RefusedMessageWaitsForTheEndOfTheTurn(t *testing.T) {
	refusals := map[string]func(*fakeGateway){
		"rejected": func(g *fakeGateway) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.running = false
		},
		"error": func(g *fakeGateway) { g.refuseCalls("session.steer", "agent does not support steer") },
	}
	for name, refuse := range refusals {
		t.Run(name, func(t *testing.T) {
			s := startSteerTurn(t)
			refuse(s.g)
			assert.Equal(t, afterReceipt, s.steer(t, "m", agentruntime.DeliverInsert))
			s.g.Finish(t)
			assert.Empty(t, consumedSteers(collect(t, s.out)))
			assert.Equal(t, []string{"m"}, s.drain())
		})
	}
}

// Steer takes text only, so an image waits for the turn: withdrawable, and
// deliverable at once by stopping the turn.
func TestSteer_ImageWhileRunning(t *testing.T) {
	s := startSteerTurn(t)
	image := inlineImage("image/png", "png")
	assert.Equal(t, afterReceipt, s.steer(t, "gone", agentruntime.DeliverInsert, image))
	assert.Equal(t, afterReceipt, s.steer(t, "m", agentruntime.DeliverInsert, image))
	assert.Zero(t, s.g.called("session.steer"))
	_, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", agentruntime.DeliverInsert)
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
	removed, err := s.rt.CancelSteer(context.Background(), steerSession, "gone")
	require.NoError(t, err)
	assert.Equal(t, []string{"gone"}, removed)

	receipt, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "m", agentruntime.DeliverNow)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.DeliverNow, receipt.Mode)
	s.g.Stopped(t)
	events := collect(t, s.out)
	assert.Equal(t, agentruntime.Done{}, events[len(events)-1])
	assert.NoError(t, s.result.StopErr)
	assert.True(t, s.result.Preempted)
	batch := s.rt.DrainPending(context.Background(), steerSession)
	require.Len(t, batch, 1)
	assert.Equal(t, "m", batch[0].QueuedID)
	assert.Contains(t, batch[0].Blocks, image)
	assert.Zero(t, s.g.called("session.redirect"))
}

func TestChangeSteerMode_HeldMessageCanBeInserted(t *testing.T) {
	s := startSteerTurn(t)
	s.steer(t, "a", agentruntime.DeliverAfterTurn)
	s.steer(t, "b", agentruntime.DeliverAfterTurn)
	receipt, err := s.rt.ChangeSteerMode(context.Background(), steerSession, "a", agentruntime.DeliverInsert)
	require.NoError(t, err)
	assert.Equal(t, sentReceipt, receipt)
	assert.Equal(t, "text a", s.g.ReadInserted(t).Text)

	s.g.refuseCalls("session.steer", "not now")
	_, err = s.rt.ChangeSteerMode(context.Background(), steerSession, "b", agentruntime.DeliverInsert)
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
	s.g.Finish(t)
	assert.Equal(t, []string{"a"}, steerIDs(consumedSteers(collect(t, s.out))))
	assert.Equal(t, []string{"b"}, s.drain(), "a refused change leaves it where it was")
}

func consumedSteers(events []agentruntime.Event) []agentruntime.ConsumedSteer {
	var out []agentruntime.ConsumedSteer
	for _, ev := range events {
		if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
			out = append(out, consumed.Steers...)
		}
	}
	return out
}

func steerIDs(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, st := range steers {
		ids = append(ids, st.QueuedID)
	}
	return ids
}

// The end of the turn settles what became of the sent messages: each is reported
// once, in order, while the stream is still open.
func TestSentMessagesAreReportedWhenTheTurnEnds(t *testing.T) {
	cases := []struct {
		name     string
		end      func(t *testing.T, s *steerTurn)
		note     agentruntime.SteerNote
		terminal bool // the turn closes with Done or an error event
		left     []string
		// undelivered: neither message is reported, the host offers them again.
		undelivered bool
	}{
		{"it completed and Hermes cannot name its rows", func(t *testing.T, s *steerTurn) {
			s.g.hideSteerRows = true
			s.g.ReadInserted(t)
			s.g.Finish(t)
		}, agentruntime.SteerNoteUnconfirmed, true, []string{"held"}, false},
		{"it failed", func(t *testing.T, s *steerTurn) { s.g.Fail(t) }, "", true, []string{}, true},
		{"it failed and Hermes cannot name its rows", func(t *testing.T, s *steerTurn) {
			s.g.hideRows = true
			s.g.Fail(t)
		}, agentruntime.SteerNoteSentBeforeStop, true, []string{}, false},
		{"it had read them before the stop", func(t *testing.T, s *steerTurn) {
			s.g.ReadInserted(t)
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
			s.g.Stopped(t)
		}, agentruntime.SteerNoteSentBeforeStop, false, []string{}, false},
		{"the connection was lost", func(_ *testing.T, s *steerTurn) { s.g.dropConnection() }, agentruntime.SteerNoteSentBeforeStop, true, []string{}, false},
		{"the user stopped it", func(t *testing.T, s *steerTurn) {
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
			s.g.Stopped(t)
		}, "", false, []string{}, true},
		{"the user stopped it just as it completed", func(t *testing.T, s *steerTurn) {
			_, err := s.rt.Abort(context.Background(), steerSession, 0)
			require.NoError(t, err)
			s.g.Finish(t)
		}, "", true, []string{}, true},
		{"its context was canceled", func(t *testing.T, s *steerTurn) {
			s.cancel()
			s.g.Stopped(t)
		}, "", true, []string{}, true},
		{"its context was canceled and Hermes does not say how it ended", func(_ *testing.T, s *steerTurn) { s.cancel() },
			agentruntime.SteerNoteSentBeforeStop, true, []string{}, false},
		{"it made way for another message", func(t *testing.T, s *steerTurn) {
			s.steer(t, "now", agentruntime.DeliverNow)
			s.g.Stopped(t)
		}, "", true, []string{"a", "b", "now"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := startSteerTurn(t)
			s.steer(t, "a", agentruntime.DeliverInsert)
			s.steer(t, "held", agentruntime.DeliverAfterTurn)
			s.steer(t, "b", agentruntime.DeliverInsert)
			ended := time.Now()
			tc.end(t, s)
			events := collect(t, s.out)
			assert.Less(t, time.Since(ended), 2*time.Second)

			got := consumedSteers(events)
			want := []string{"a", "b"}
			if tc.undelivered {
				want = []string{}
			}
			assert.Equal(t, want, steerIDs(got))
			for _, st := range got {
				assert.Equal(t, tc.note, st.Note)
				assert.Equal(t, "text "+st.QueuedID, st.Text)
			}
			if tc.terminal {
				_, reportedLast := events[len(events)-1].(agentruntime.SteerConsumed)
				assert.False(t, reportedLast, "the report comes before the event that ends the turn")
			}
			assert.Equal(t, tc.left, s.drain())
			_, err := s.rt.Steer(context.Background(), steerSession+1, agentruntime.SteerRequest{QueuedID: "x", Text: "x"})
			assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
		})
	}
}

// The turn ends while a steer is still unanswered: the stream stays open until
// it is known whether Hermes took the message.
func TestSteerInsert_AnsweredAfterTheTurnCompleted(t *testing.T) {
	s := startSteerTurn(t)
	release := s.g.withholdReplies("session.steer")
	defer release()
	receipts := make(chan agentruntime.SteerReceipt, 1)
	go func() {
		receipt, _ := s.rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		receipts <- receipt
	}()
	waitFor(t, peerWait, func() bool { return s.g.called("session.steer") == 1 })
	s.g.Finish(t)
	require.Equal(t, agentruntime.TextDelta{Text: "ok"}, <-s.out)
	select {
	case ev, open := <-s.out:
		t.Fatalf("the turn ended with a message in flight: %v (open %v)", ev, open)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	assert.Empty(t, consumedSteers(collect(t, s.out)))
	assert.Equal(t, []string{"m"}, steerIDs(nextTurn(t, turnsOf(t, s.rt, steerSession)).Queued))
	assert.Equal(t, sentReceipt, <-receipts)
}

// No answer ever comes and the user stops the turn: the message went out, so it
// may be read later and must not be offered for resending.
func TestSteerInsert_UnansweredWhenTheUserStops(t *testing.T) {
	s := startSteerTurn(t)
	s.g.hideRows = true
	release := s.g.withholdReplies("session.steer")
	defer release()
	receipts := make(chan agentruntime.SteerReceipt, 1)
	go func() {
		receipt, _ := s.rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		receipts <- receipt
	}()
	waitFor(t, peerWait, func() bool { return s.g.called("session.steer") == 1 })
	s.cancel()
	got := consumedSteers(collect(t, s.out))
	require.Equal(t, []string{"m"}, steerIDs(got))
	assert.Equal(t, agentruntime.SteerNoteSentBeforeStop, got[0].Note)
	assert.Equal(t, sentReceipt, <-receipts)
	assert.Empty(t, s.drain())
}

// Messages sent while the gateway is still being dialed wait for the end of the
// turn; there is no step to stop yet.
func TestSteer_WhileTheTurnIsStarting(t *testing.T) {
	g := newFakeGateway(t)
	dialing, proceed := make(chan struct{}), make(chan struct{})
	rt, ok := any(NewWithCredentials(func(ctx context.Context, spec sessionSpec) (Session, error) {
		close(dialing)
		<-proceed
		return defaultSessionFactory(ctx, spec)
	}, nil)).(steerable)
	require.True(t, ok)
	type started struct {
		out <-chan agentruntime.Event
		err error
	}
	run := make(chan started, 1)
	go func() {
		out, _, err := rt.Run(context.Background(), gatewayRequest(g, steerSession, "work"))
		run <- started{out, err}
	}()
	<-dialing
	for _, mode := range []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverNow} {
		receipt, err := rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: string(mode), Text: "m", Mode: mode})
		require.NoError(t, err)
		assert.Equal(t, agentruntime.SteerReceipt{
			Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true,
		}, receipt)
	}
	close(proceed)
	got := <-run
	require.NoError(t, got.err)
	g.Prompt(t)
	g.Finish(t)
	collect(t, got.out)
	assert.Len(t, rt.DrainPending(context.Background(), steerSession), 2)
}

// The turn never started, so no one will come for the messages queued meanwhile.
func TestSteer_FailedStartDropsTheQueue(t *testing.T) {
	g := newFakeGateway(t)
	var rt steerable
	rt, ok := any(NewWithCredentials(func(context.Context, sessionSpec) (Session, error) {
		_, err := rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		assert.NoError(t, err)
		return nil, ErrGatewayUnreachable
	}, nil)).(steerable)
	require.True(t, ok)
	_, _, err := rt.Run(context.Background(), gatewayRequest(g, steerSession, "work"))
	require.ErrorIs(t, err, ErrGatewayUnreachable)
	assert.Empty(t, rt.DrainPending(context.Background(), steerSession))
	_, err = rt.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}
