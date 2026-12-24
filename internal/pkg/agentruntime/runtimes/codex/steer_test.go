package codex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

func TestSteerContract(t *testing.T) {
	steertest.Run(t, func(t *testing.T) steertest.Fixture {
		server, runtime := newFakeAppServer(t)
		return steertest.Fixture{Runtime: runtime, Peer: server, Request: steerRunRequest(t, "")}
	})
}

// 每次模型调用恰好记一笔,不论这一轮正常结束、停给重发、被用户停下还是出错。
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		server, runtime := newFakeAppServer(t)
		return steertest.Fixture{Runtime: runtime, Peer: server, Request: steerRunRequest(t, "")}
	}, nil)
}

const (
	insert = agentruntime.DeliverInsert
	after  = agentruntime.DeliverAfterTurn
	now    = agentruntime.DeliverNow
)

// steerTurn 是一轮已经跑起来的 codex。
type steerTurn struct {
	t      *testing.T
	server *fakeAppServer
	rt     servedRuntime
	events <-chan agentruntime.Event
	result *agentruntime.RunResult
}

func startSteerTurn(t *testing.T, configure ...func(*fakeAppServer)) *steerTurn {
	t.Helper()
	server, rt := newFakeAppServer(t)
	for _, set := range configure {
		set(server)
	}
	events, result, err := rt.Run(context.Background(), steerRunRequest(t, "work"))
	require.NoError(t, err)
	server.Prompt(t)
	return &steerTurn{t: t, server: server, rt: rt, events: events, result: result}
}

func (h *steerTurn) send(mode agentruntime.DeliveryMode, id, text string) (agentruntime.SteerReceipt, error) {
	return h.rt.Steer(context.Background(), steerTestSess, agentruntime.SteerRequest{QueuedID: id, Text: text, Mode: mode})
}

func (h *steerTurn) mustSend(mode agentruntime.DeliveryMode, id, text string) agentruntime.SteerReceipt {
	h.t.Helper()
	receipt, err := h.send(mode, id, text)
	require.NoError(h.t, err)
	return receipt
}

func (h *steerTurn) change(id string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	return h.rt.ChangeSteerMode(context.Background(), steerTestSess, id, mode)
}

// receipts 抽干这一轮，交回 AI 读到的几条，按读到的先后。
func (h *steerTurn) receipts() []agentruntime.ConsumedSteer {
	h.t.Helper()
	var got []agentruntime.ConsumedSteer
	deadline := time.After(peerWait)
	for {
		select {
		case ev, ok := <-h.events:
			if !ok {
				return got
			}
			if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
				got = append(got, consumed.Steers...)
			}
		case <-deadline:
			h.t.Fatal("the turn did not end")
		}
	}
}

// drain 交回宿主下一轮要发的几条的编号。
func (h *steerTurn) drain() []string {
	return ids(h.rt.DrainPending(context.Background(), steerTestSess))
}

func ids(steers []agentruntime.ConsumedSteer) []string {
	out := make([]string, 0, len(steers))
	for _, st := range steers {
		out = append(out, st.QueuedID)
	}
	return out
}

// 送达只认编号：文字相同、先后颠倒、被 codex 改写都不影响；没有编号的不是我们插进去的。
func TestSteerReceipt_MatchedByID(t *testing.T) {
	h := startSteerTurn(t)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: insert, State: agentruntime.SteerSent, CanSendNow: true},
		h.mustSend(insert, "a", "same"))
	h.mustSend(insert, "b", "same")

	h.server.echo(h.server.current(), serverSteer{input: []serverInput{{Type: "text", Text: "same"}}})
	h.server.echo(h.server.current(), serverSteer{clientID: "someone else", input: []serverInput{{Type: "text", Text: "same"}}})
	h.server.read("b")
	h.server.read("a")
	h.server.Finish(t)

	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "b", Text: "same"}, {QueuedID: "a", Text: "same"}}, h.receipts())
	assert.Empty(t, h.drain())
}

func TestSteerImageOnly_IsReadAndReceipted(t *testing.T) {
	h := startSteerTurn(t)
	image := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2}}}
	_, err := h.rt.Steer(context.Background(), steerTestSess, agentruntime.SteerRequest{QueuedID: "img", Blocks: []blocks.ContentBlock{image}})
	require.NoError(t, err)
	assert.Equal(t, steertest.Message{Images: 1}, h.server.ReadInserted(t))
	h.server.Finish(t)
	assert.Equal(t, []agentruntime.ConsumedSteer{{QueuedID: "img", Blocks: []blocks.ContentBlock{image}}}, h.receipts())
}

// 已经交给 codex 的一条改成「立即」：停下之后没有回执才重发，而且只重发一次。
func TestSteerSentThenNow(t *testing.T) {
	change := func(t *testing.T) *steerTurn {
		h := startSteerTurn(t)
		h.mustSend(after, "later", "later")
		h.mustSend(insert, "m", "message")
		receipt, err := h.change("m", now)
		require.NoError(t, err)
		assert.Equal(t, agentruntime.SteerReceipt{Mode: now, State: agentruntime.SteerWaitingStep}, receipt)
		h.server.waitInterrupt(t)
		return h
	}
	t.Run("unread: resent once, ahead of what waits for the turn", func(t *testing.T) {
		h := change(t)
		h.server.Stopped(t)
		assert.Empty(t, h.receipts())
		assert.True(t, h.result.Preempted)
		assert.Equal(t, []string{"m"}, h.drain())
		assert.Equal(t, []string{"later"}, h.drain())
		assert.Empty(t, h.drain())
	})
	t.Run("read while the interrupt was on its way: never resent", func(t *testing.T) {
		h := change(t)
		h.server.read("m")
		h.server.Stopped(t)
		assert.Equal(t, []string{"m"}, ids(h.receipts()))
		assert.Equal(t, []string{"later"}, h.drain())
		assert.Empty(t, h.drain())
	})
	t.Run("the user stops meanwhile: not resent, a late receipt still counts", func(t *testing.T) {
		h := change(t)
		h.mustSend(after, "x", "x")
		_, err := h.rt.Abort(context.Background(), steerTestSess, 0)
		require.NoError(t, err)
		h.server.read("m")
		h.server.Stopped(t)
		assert.Equal(t, []string{"m"}, ids(h.receipts()))
		assert.False(t, h.result.Preempted)
		assert.Empty(t, h.drain())
	})
}

// 另一条「立即」停下了这一轮：codex 丢掉的插话跟着一起重发，按原来的先后。
func TestSteerNow_TakesUnreadInsertsAlong(t *testing.T) {
	h := startSteerTurn(t)
	h.mustSend(insert, "read", "read")
	h.mustSend(insert, "unread", "unread")
	h.server.read("read")
	h.mustSend(now, "urgent", "urgent")
	// 这一轮正在让路，再插进来的不往里送。
	assert.Equal(t, after, h.mustSend(insert, "late", "late").Mode)
	h.server.Stopped(t)
	assert.Equal(t, []string{"read"}, ids(h.receipts()))
	assert.Equal(t, []string{"unread", "urgent"}, h.drain())
	assert.Equal(t, []string{"late"}, h.drain())
}

// codex 对中断没有应答：送出「立即」的人不用等，这一轮自己停下，或在宽限期后连进程一起收掉，
// 消息都照样发得出去。
func TestSteerNow_InterruptNeverAnswered(t *testing.T) {
	for name, stop := range map[string]func(*steerTurn){
		"the turn stops anyway": func(h *steerTurn) { h.server.Stopped(h.t) },
		"the turn hangs":        func(*steerTurn) {},
	} {
		t.Run(name, func(t *testing.T) {
			h := startSteerTurn(t, func(s *fakeAppServer) { s.ignoreInterrupt, s.interruptGrace = true, 300*time.Millisecond })
			h.mustSend(now, "m", "message")
			stop(h)
			h.receipts()
			assert.True(t, h.result.Preempted)
			assert.NoError(t, h.result.StopErr)
			assert.Equal(t, []string{"m"}, h.drain())
		})
	}
}

func TestSteerUnread_GoesFirstAfterANormalEnd(t *testing.T) {
	h := startSteerTurn(t)
	h.mustSend(after, "later", "later")
	h.mustSend(insert, "a", "a")
	h.mustSend(insert, "b", "b")
	h.server.Finish(t)
	assert.Empty(t, h.receipts())
	assert.Equal(t, []string{"a", "b", "later"}, h.drain())
}

func TestChangeSteerMode_HeldToInsert(t *testing.T) {
	t.Run("goes into the running turn", func(t *testing.T) {
		h := startSteerTurn(t)
		h.mustSend(after, "m", "message")
		receipt, err := h.change("m", insert)
		require.NoError(t, err)
		assert.Equal(t, sentReceipt, receipt)
		h.server.read("m")
		_, err = h.change("m", after)
		require.Error(t, err)
		h.server.Finish(t)
		assert.Equal(t, []string{"m"}, ids(h.receipts()))
		assert.Empty(t, h.drain())
	})
	t.Run("a sent one cannot be taken back into the queue", func(t *testing.T) {
		h := startSteerTurn(t)
		h.mustSend(insert, "m", "message")
		_, err := h.change("m", after)
		require.ErrorIs(t, err, agentruntime.ErrUnsupported)
		h.server.Finish(t)
		h.receipts()
		assert.Equal(t, []string{"m"}, h.drain())
	})
	t.Run("codex refuses: it stays where it was", func(t *testing.T) {
		h := startSteerTurn(t, func(s *fakeAppServer) { s.rejectSteer = "input too large" })
		for _, id := range []string{"a", "b", "c"} {
			h.mustSend(after, id, id)
		}
		_, err := h.change("b", insert)
		require.ErrorContains(t, err, "input too large")
		h.server.Finish(t)
		h.receipts()
		assert.Equal(t, []string{"a", "b", "c"}, h.drain())
	})
}

func TestSteerRefusedByCodex(t *testing.T) {
	t.Run("a refusal is an error and leaves nothing behind", func(t *testing.T) {
		h := startSteerTurn(t, func(s *fakeAppServer) { s.rejectSteer = "input too large" })
		_, err := h.send(insert, "m", "message")
		require.ErrorContains(t, err, "input too large")
		h.server.Finish(t)
		h.receipts()
		assert.Empty(t, h.drain())
	})
	// codex 那边已经结束、我们还没走完收尾：宿主此刻开不了新的一轮，这条得接住。
	t.Run("its turn is already over: the message becomes the next one", func(t *testing.T) {
		h := startSteerTurn(t, func(s *fakeAppServer) { s.rejectSteer = "no active turn to steer" })
		receipt := h.mustSend(insert, "m", "message")
		assert.Equal(t, agentruntime.SteerReceipt{Mode: after, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true}, receipt)
		h.server.Finish(t)
		h.receipts()
		assert.Equal(t, []string{"m"}, h.drain())
	})
}

// 一轮结束时 turn/steer 还没等到应答。
func TestSteerUnansweredWhenTheTurnEnds(t *testing.T) {
	start := func(t *testing.T) (*steerTurn, chan struct{}, chan error) {
		gate := make(chan struct{})
		h := startSteerTurn(t, func(s *fakeAppServer) { s.steerGate = gate })
		sent := make(chan error, 1)
		go func() { _, err := h.send(insert, "m", "message"); sent <- err }()
		<-h.server.steers
		return h, gate, sent
	}
	t.Run("normally: handed to the next turn, once", func(t *testing.T) {
		h, gate, sent := start(t)
		h.server.Finish(t)
		h.receipts()
		assert.Equal(t, []string{"m"}, h.drain())
		close(gate)
		require.NoError(t, <-sent)
		assert.Empty(t, h.drain())
	})
	t.Run("by the user: refused, and no other turn is asked for", func(t *testing.T) {
		h, gate, sent := start(t)
		_, err := h.rt.Abort(context.Background(), steerTestSess, 0)
		require.NoError(t, err)
		h.server.Stopped(t)
		h.receipts()
		close(gate)
		err = <-sent
		require.ErrorIs(t, err, errTurnOver)
		assert.NotErrorIs(t, err, agentruntime.ErrNoActiveTurn)
		assert.Empty(t, h.drain())
	})
}

// 等应答的调用方先走了：codex 可能已经收下，回执照样算数。
func TestSteerCallerGivesUp_ReceiptStillCounts(t *testing.T) {
	gate := make(chan struct{})
	h := startSteerTurn(t, func(s *fakeAppServer) { s.steerGate = gate })
	ctx, cancel := context.WithCancel(context.Background())
	sent := make(chan error, 1)
	go func() {
		_, err := h.rt.Steer(ctx, steerTestSess, agentruntime.SteerRequest{QueuedID: "m", Text: "message"})
		sent <- err
	}()
	<-h.server.steers
	cancel()
	require.NoError(t, <-sent)
	close(gate)
	require.Eventually(t, func() bool { return len(h.server.read()) == 1 }, peerWait, time.Millisecond)
	h.server.Finish(t)
	assert.Equal(t, []string{"m"}, ids(h.receipts()))
	assert.Empty(t, h.drain())
}

// app-server 还没接下这一轮：没有轮可插、可停，如实说成等这一轮；没起来就一起作废。
func TestSteer_WhileTheTurnIsStarting(t *testing.T) {
	server, rt := newFakeAppServer(t)
	factory := cxSessionFactory
	var receipt agentruntime.SteerReceipt
	fail := errors.New("spawn failed")
	defer SetSessionFactoryForTest(func(req agentruntime.RunRequest, env map[string]string, cwd string) (cxSessionHandle, error) {
		var err error
		receipt, err = rt.Steer(context.Background(), steerTestSess, agentruntime.SteerRequest{QueuedID: "m", Text: "message", Mode: now})
		assert.NoError(t, err)
		_, err = rt.ChangeSteerMode(context.Background(), steerTestSess, "m", now)
		assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
		if fail != nil {
			return nil, fail
		}
		return factory(req, env, cwd)
	})()
	_, _, err := rt.Run(context.Background(), steerRunRequest(t, "work"))
	require.ErrorIs(t, err, fail)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: after, State: agentruntime.SteerAfterTurn, Cancellable: true}, receipt)
	assert.Empty(t, rt.DrainPending(context.Background(), steerTestSess))
	_, err = rt.Steer(context.Background(), steerTestSess, agentruntime.SteerRequest{QueuedID: "m", Text: "message"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)

	fail = nil
	events, _, err := rt.Run(context.Background(), steerRunRequest(t, "work"))
	require.NoError(t, err)
	server.Prompt(t)
	server.Finish(t)
	for range events { //nolint:revive // 等这一轮收尾
	}
	assert.Equal(t, []string{"m"}, ids(rt.DrainPending(context.Background(), steerTestSess)))
}
