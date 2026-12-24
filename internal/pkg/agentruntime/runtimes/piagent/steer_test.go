package piagent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

const steerSession = int64(61)

func steerRequest(t *testing.T) agentruntime.RunRequest {
	t.Helper()
	return agentruntime.RunRequest{Backend: piBackend(""), SessionID: steerSession, Cwd: t.TempDir(), UserText: "work"}
}

func startSteerTurn(t *testing.T, pi *fakePi, req agentruntime.RunRequest) (*Runtime, <-chan agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	pi.install(t)
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	events, result, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, "work", pi.Prompt(t).Text)
	return r, events, result
}

// Pi 收到 abort 时会把还排着的插话写进对话，用户下一次提问时模型照样去做它。
func TestAbort_LeavesNoSteerInTheConversation(t *testing.T) {
	pi := newFakePi()
	r, events, result := startSteerTurn(t, pi, steerRequest(t))
	_, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "delete everything"})
	require.NoError(t, err)
	pi.wait(t, "the steer never reached pi", func(p *fakePiProcess) bool { return len(p.queue) == 1 })

	_, err = r.Abort(context.Background(), steerSession, 0)
	require.NoError(t, err)
	pi.Stopped(t)
	for ev := range events {
		_, consumed := ev.(agentruntime.SteerConsumed)
		assert.False(t, consumed)
	}
	assert.ErrorIs(t, result.StopErr, agentruntime.ErrAborted)
	assert.Equal(t, []string{"work"}, pi.said())
}

func TestSteerContract(t *testing.T) {
	steertest.Run(t, func(t *testing.T) steertest.Fixture {
		pi := newFakePi()
		pi.install(t)
		return steertest.Fixture{Runtime: NewWithPool(agentruntime.NewCLISessionPool(8)), Peer: pi, Request: steerRequest(t)}
	})
}

// 每次模型调用恰好记一笔,不论这一轮正常结束、停给重发、被用户停下还是出错。
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		pi := newFakePi()
		pi.install(t)
		return steertest.Fixture{Runtime: NewWithPool(agentruntime.NewCLISessionPool(8)), Peer: pi, Request: steerRequest(t)}
	}, nil)
}

// steerRig 是一条正在跑的会话：work 已经发给 pi，还没回答完。
type steerRig struct {
	*Runtime
	t      *testing.T
	pi     *fakePi
	req    agentruntime.RunRequest
	events <-chan agentruntime.Event
	result *agentruntime.RunResult
}

func newSteerRig(t *testing.T, pi *fakePi) *steerRig {
	t.Helper()
	req := steerRequest(t)
	r, events, result := startSteerTurn(t, pi, req)
	return &steerRig{Runtime: r, t: t, pi: pi, req: req, events: events, result: result}
}

func (r *steerRig) send(id string, mode agentruntime.DeliveryMode) agentruntime.SteerReceipt {
	r.t.Helper()
	receipt, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: id, Text: "text " + id, Mode: mode})
	require.NoError(r.t, err)
	return receipt
}

func (r *steerRig) insert(ids ...string) {
	r.t.Helper()
	for _, id := range ids {
		require.Equal(r.t, agentruntime.DeliverInsert, r.send(id, agentruntime.DeliverInsert).Mode)
	}
}

func (r *steerRig) change(id string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	return r.ChangeSteerMode(context.Background(), steerSession, id, mode)
}

// drain 等这一轮收场，交回其间读到的编号。
func (r *steerRig) drain() []string {
	r.t.Helper()
	var ids []string
	for ev := range r.events {
		if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
			ids = append(ids, idsOf(consumed.Steers)...)
		}
	}
	return ids
}

func (r *steerRig) finish() []string {
	r.t.Helper()
	r.pi.Finish(r.t)
	return r.drain()
}

func (r *steerRig) next() []string {
	return idsOf(r.DrainPending(context.Background(), steerSession))
}

func idsOf(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, st := range steers {
		ids = append(ids, st.QueuedID)
	}
	return ids
}

// once 让 intercept 只在头一次遇到这条命令时动手。
func once(command string, act func(p *fakePiProcess, cmd fakePiCommand) bool) func(*fakePiProcess, fakePiCommand) bool {
	done := false
	return func(p *fakePiProcess, cmd fakePiCommand) bool {
		if done || cmd.Type != command {
			return false
		}
		done = true
		return act(p, cmd)
	}
}

func (f *fakePi) onCommand(act func(p *fakePiProcess, cmd fakePiCommand) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intercept = act
}

func (f *fakePi) countOf(command string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.commands {
		if c == command {
			n++
		}
	}
	return n
}

func TestCancelSteer_PutsTheOthersBackInOrder(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a", "b", "c")
	removed, err := r.CancelSteer(context.Background(), steerSession, "b")
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, removed)
	assert.Equal(t, []string{"text a", "text c"}, r.pi.queuedTexts())
	r.insert("d")
	assert.Equal(t, []string{"a", "c", "d"}, r.finish())
	assert.Equal(t, []string{"work", "text a", "text c", "text d"}, r.pi.said())
	assert.Empty(t, r.next())
}

// 文字相同的几条，撤的是点名的那条，其余的编号不变。
func TestCancelSteer_IdenticalTexts(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	for _, id := range []string{"a", "b", "c"} {
		_, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: id, Text: "again"})
		require.NoError(t, err)
	}
	removed, err := r.CancelSteer(context.Background(), steerSession, "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, removed)
	assert.Equal(t, []string{"b", "c"}, r.finish())
}

func TestCancelSteer_All(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a", "b")
	r.send("later", agentruntime.DeliverAfterTurn)
	removed, err := r.CancelSteer(context.Background(), steerSession, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "later"}, removed)
	assert.Empty(t, r.finish())
	assert.Equal(t, []string{"work"}, r.pi.said())
	assert.Empty(t, r.next())
}

// pi 在清队列之前读走了队首：算读到，不算撤回，也不会再送一遍。
func TestWithdrawing_WhilePiReadsAMessage(t *testing.T) {
	readHead := func() func(*fakePiProcess, fakePiCommand) bool {
		return once("clear_queue", func(p *fakePiProcess, _ fakePiCommand) bool { p.step(); return false })
	}
	t.Run("another one was read", func(t *testing.T) {
		r := newSteerRig(t, newFakePi())
		r.insert("a", "b", "c")
		r.pi.onCommand(readHead())
		removed, err := r.CancelSteer(context.Background(), steerSession, "b")
		require.NoError(t, err)
		assert.Equal(t, []string{"b"}, removed)
		assert.Equal(t, []string{"a", "c"}, r.finish())
		assert.Equal(t, []string{"work", "text a", "text c"}, r.pi.said())
	})
	for _, mode := range []agentruntime.DeliveryMode{"", agentruntime.DeliverAfterTurn, agentruntime.DeliverNow} {
		t.Run("this one was read, mode "+string(mode), func(t *testing.T) {
			r := newSteerRig(t, newFakePi())
			r.insert("a", "b")
			r.pi.onCommand(readHead())
			var err error
			if mode == "" {
				_, err = r.CancelSteer(context.Background(), steerSession, "a")
			} else {
				_, err = r.change("a", mode)
			}
			require.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
			assert.Zero(t, r.pi.countOf("abort"), "AI 正在处理它，不能停")
			assert.Equal(t, []string{"a", "b"}, r.finish())
			assert.Equal(t, []string{"work", "text a", "text b"}, r.pi.said())
			assert.Empty(t, r.next())
		})
	}
}

func TestWithdrawing_WhenAStepFailsHalfWay(t *testing.T) {
	refuse := func(text string) func(*fakePiProcess, fakePiCommand) bool {
		return func(p *fakePiProcess, cmd fakePiCommand) bool {
			if cmd.Type != "steer" || cmd.Message != text {
				return false
			}
			p.refuse(cmd, "queue is full")
			return true
		}
	}
	t.Run("pi refuses one of the others", func(t *testing.T) {
		r := newSteerRig(t, newFakePi())
		r.insert("a", "b", "c", "d")
		r.send("later", agentruntime.DeliverAfterTurn)
		r.pi.onCommand(refuse("text c"))
		removed, err := r.CancelSteer(context.Background(), steerSession, "a")
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, removed)
		assert.Equal(t, []string{"text b"}, r.pi.queuedTexts(), "d 不能越过 c")
		// 后来的不能越过没放回去的。
		assert.Equal(t, agentruntime.DeliverAfterTurn, r.send("e", agentruntime.DeliverInsert).Mode)
		removed, err = r.CancelSteer(context.Background(), steerSession, "d")
		require.NoError(t, err)
		assert.Equal(t, []string{"d"}, removed)
		assert.Equal(t, []string{"b"}, r.finish())
		assert.Equal(t, []string{"c", "later", "e"}, r.next())
	})
	t.Run("the turn ends before the others are back", func(t *testing.T) {
		r := newSteerRig(t, newFakePi())
		r.insert("a", "b", "c")
		r.pi.onCommand(once("steer", func(p *fakePiProcess, _ fakePiCommand) bool { p.end("stop"); return false }))
		removed, err := r.CancelSteer(context.Background(), steerSession, "b")
		require.NoError(t, err)
		assert.Equal(t, []string{"b"}, removed)
		assert.Empty(t, r.drain())
		assert.Equal(t, []string{"a", "c"}, r.next())
	})
	t.Run("the user stops before the others are back", func(t *testing.T) {
		r := newSteerRig(t, newFakePi())
		r.insert("a", "b", "c")
		stopped := make(chan struct{})
		r.pi.onCommand(once("steer", func(p *fakePiProcess, _ fakePiCommand) bool {
			go func() {
				defer close(stopped)
				_, _ = r.Abort(context.Background(), steerSession, 0)
			}()
			return false
		}))
		_, err := r.CancelSteer(context.Background(), steerSession, "b")
		require.NoError(t, err)
		<-stopped
		r.pi.Stopped(t)
		assert.Empty(t, r.drain())
		assert.Empty(t, r.next())
		assert.Equal(t, []string{"work"}, r.pi.said())
	})
}

func TestCancelSteer_ANewSteerWaitsBehindTheOthers(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a", "b")
	sent := make(chan error, 1)
	r.pi.onCommand(once("clear_queue", func(*fakePiProcess, fakePiCommand) bool {
		go func() {
			_, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "new", Text: "text new"})
			sent <- err
		}()
		time.Sleep(20 * time.Millisecond) // 让它有机会插队
		return false
	}))
	_, err := r.CancelSteer(context.Background(), steerSession, "a")
	require.NoError(t, err)
	require.NoError(t, <-sent)
	assert.Equal(t, []string{"b", "new"}, r.finish())
}

func TestChangeSteerMode_InsertedToAfterTurnAndBack(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a", "b", "c")
	receipt, err := r.change("a", agentruntime.DeliverAfterTurn)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true,
	}, receipt)
	assert.Equal(t, []string{"text b", "text c"}, r.pi.queuedTexts())

	receipt, err = r.change("a", agentruntime.DeliverInsert)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
	}, receipt)
	_, err = r.change("b", agentruntime.DeliverAfterTurn)
	require.NoError(t, err)
	assert.Equal(t, []string{"c", "a"}, r.finish())
	assert.Equal(t, []string{"b"}, r.next())
}

// pi 拒收的（例如扩展命令）留给下一轮，在队里的位置不变。
func TestSteer_RefusedByPiIsHeld(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.pi.onCommand(func(p *fakePiProcess, cmd fakePiCommand) bool {
		if cmd.Type == "steer" {
			p.refuse(cmd, "Extension command cannot be queued")
		}
		return cmd.Type == "steer"
	})
	assert.Equal(t, agentruntime.DeliverAfterTurn, r.send("a", agentruntime.DeliverInsert).Mode)
	r.send("b", agentruntime.DeliverAfterTurn)
	receipt, err := r.change("a", agentruntime.DeliverInsert)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.DeliverAfterTurn, receipt.Mode)
	assert.Empty(t, r.finish())
	assert.NoError(t, r.result.StopErr)
	assert.Equal(t, []string{"a", "b"}, r.next())
}

func TestSteerNow_ResendsOnceWithWhatWasNotRead(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a", "m", "b")
	r.send("later", agentruntime.DeliverAfterTurn)
	receipt, err := r.change("m", agentruntime.DeliverNow)
	require.NoError(t, err)
	assert.Equal(t, nowReceipt, receipt)
	r.pi.Stopped(t)
	assert.Empty(t, r.drain())
	assert.NoError(t, r.result.StopErr)
	assert.True(t, r.result.Preempted)
	assert.Equal(t, []string{"work"}, r.pi.said())
	assert.ElementsMatch(t, []string{"a", "m", "b"}, r.next())
	assert.Equal(t, []string{"later"}, r.next())
	assert.Equal(t, 1, r.pi.countOf("abort"))
}

func TestSteerNow_UserStopWins(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.insert("a")
	r.send("m", agentruntime.DeliverNow)
	_, err := r.Abort(context.Background(), steerSession, 0)
	require.NoError(t, err)
	r.pi.Stopped(t)
	assert.Empty(t, r.drain())
	assert.ErrorIs(t, r.result.StopErr, agentruntime.ErrAborted)
	assert.False(t, r.result.Preempted)
	assert.Empty(t, r.next())
}

// 赶在这一轮最后一次取消息之后才到的，pi 只是收着：作为下一轮发出，排在「完成后发送」的前面，
// 而那个进程不再复用，免得它在下一轮里又被读到一次。
func TestSteer_LeftInPiWhenTheTurnEnds(t *testing.T) {
	r := newSteerRig(t, newFakePi())
	r.send("later", agentruntime.DeliverAfterTurn)
	r.insert("a", "b")
	r.pi.mu.Lock()
	r.pi.current.end("stop")
	r.pi.mu.Unlock()
	assert.Empty(t, r.drain())
	assert.Equal(t, []string{"a", "b", "later"}, r.next())

	req := r.req
	req.ProviderSessionID, req.UserText = "pi-session", "merged"
	events, _, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	r.pi.Prompt(t)
	r.pi.Finish(t)
	for range events { //nolint:revive // 等这一轮收尾
	}
	assert.Equal(t, []string{"work", "merged"}, r.pi.said())
}

// 0.84.4 之前的 pi 没有 clear_queue：试过才知道，之后照实说撤不回来，消息仍只送达一次。
func TestSteer_PiWithoutClearQueue(t *testing.T) {
	old := func(t *testing.T) *steerRig {
		pi := newFakePi()
		pi.old = true
		r := newSteerRig(t, pi)
		r.insert("a", "b")
		return r
	}
	t.Run("a refused withdrawal leaves the message", func(t *testing.T) {
		r := old(t)
		_, err := r.CancelSteer(context.Background(), steerSession, "a")
		require.ErrorIs(t, err, agentruntime.ErrUnsupported)
		_, err = r.change("a", agentruntime.DeliverAfterTurn)
		require.ErrorIs(t, err, agentruntime.ErrUnsupported)
		assert.False(t, r.DeliveryProfile(steerSession).WithdrawInserted)
		assert.Equal(t, agentruntime.SteerReceipt{
			Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent, CanSendNow: true,
		}, r.send("c", agentruntime.DeliverInsert))
		r.send("later", agentruntime.DeliverAfterTurn)
		removed, err := r.CancelSteer(context.Background(), steerSession, "")
		require.NoError(t, err)
		assert.Equal(t, []string{"later"}, removed)
		assert.Equal(t, []string{"a", "b", "c"}, r.finish())
		assert.NoError(t, r.result.StopErr)
		assert.Empty(t, r.next())
	})
	t.Run("a stop reports what pi wrote into the conversation", func(t *testing.T) {
		r := old(t)
		_, err := r.Abort(context.Background(), steerSession, 0)
		require.NoError(t, err)
		r.pi.Stopped(t)
		var notes []agentruntime.SteerNote
		for ev := range r.events {
			if consumed, ok := ev.(agentruntime.SteerConsumed); ok {
				notes = append(notes, consumed.Steers[0].Note)
			}
		}
		assert.Equal(t, []agentruntime.SteerNote{agentruntime.SteerNoteSentBeforeStop, agentruntime.SteerNoteSentBeforeStop}, notes)
		assert.Empty(t, r.next())
	})
	t.Run("now waits for the turn to stop before resending", func(t *testing.T) {
		r := old(t)
		r.send("later", agentruntime.DeliverAfterTurn)
		r.pi.onCommand(once("abort", func(p *fakePiProcess, _ fakePiCommand) bool {
			p.step() // 停下之前读走一条，其余的留在它的队列里
			p.aborted = true
			return true
		}))
		receipt, err := r.change("b", agentruntime.DeliverNow)
		require.NoError(t, err)
		assert.Equal(t, agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}, receipt)
		r.pi.Stopped(t)
		assert.Equal(t, []string{"a"}, r.drain())
		assert.True(t, r.result.Preempted)
		assert.Equal(t, []string{"b"}, r.next())
		assert.Equal(t, []string{"later"}, r.next())
	})
}

func TestSteerNow_StopsACompaction(t *testing.T) {
	pi := newFakePi()
	pi.install(t)
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	req := steerRequest(t)
	req.Compact = true
	events, result, err := r.Run(context.Background(), req)
	require.NoError(t, err)
	pi.Prompt(t)
	receipt, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m", Mode: agentruntime.DeliverNow})
	require.NoError(t, err)
	assert.Equal(t, agentruntime.DeliverNow, receipt.Mode)
	pi.Stopped(t)
	for range events { //nolint:revive // 等这一轮收尾
	}
	assert.NoError(t, result.StopErr)
	assert.Equal(t, []string{"m"}, idsOf(r.DrainPending(context.Background(), steerSession)))
}

func TestSteer_WhilePiIsStartingTheTurn(t *testing.T) {
	start := func(t *testing.T, pi *fakePi) (*Runtime, chan error, fakePiCommand) {
		asked := make(chan fakePiCommand, 1)
		pi.onCommand(once("prompt", func(_ *fakePiProcess, cmd fakePiCommand) bool { asked <- cmd; return true }))
		pi.install(t)
		r := NewWithPool(agentruntime.NewCLISessionPool(8))
		run := make(chan error, 1)
		go func() {
			events, _, err := r.Run(context.Background(), steerRequest(t))
			if err == nil {
				for range events { //nolint:revive // 等这一轮收尾
				}
			}
			run <- err
		}()
		return r, run, <-asked
	}
	t.Run("a message waits for pi to accept the turn", func(t *testing.T) {
		pi := newFakePi()
		r, run, prompt := start(t, pi)
		time.AfterFunc(20*time.Millisecond, func() {
			pi.mu.Lock()
			defer pi.mu.Unlock()
			pi.current.handle(prompt)
		})
		receipt, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		require.NoError(t, err)
		assert.Equal(t, agentruntime.DeliverInsert, receipt.Mode)
		pi.Finish(t)
		require.NoError(t, <-run)
		assert.Equal(t, []string{"work", "m"}, pi.said())
	})
	t.Run("a slow start holds it, a failed one drops it", func(t *testing.T) {
		pi := newFakePi()
		r, run, prompt := start(t, pi)
		r.steerWait = time.Millisecond
		receipt, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "m", Text: "m"})
		require.NoError(t, err)
		assert.Equal(t, agentruntime.DeliverAfterTurn, receipt.Mode)
		pi.mu.Lock()
		pi.current.refuse(prompt, "no model")
		pi.mu.Unlock()
		require.Error(t, <-run)
		assert.Empty(t, r.DrainPending(context.Background(), steerSession))
	})
}

// settling 是一轮刚从 active 摘掉、还没定下怎么收场的那一刻，a 还没被读到。
func settling(t *testing.T) (*Runtime, *activeSession) {
	t.Helper()
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	p := &preparedRun{runtime: r, begun: make(chan struct{})}
	p.markBegun()
	a := &activeSession{rt: r, sessionID: steerSession, prepared: p, preempt: agentruntime.NewTurnPreempt(), steers: newSteering()}
	a.steers.ledger.Add(steerSession, agentruntime.SteerRequest{QueuedID: "a", Text: "a"})
	a.steers.ledger.Sent(steerSession, "a")
	r.prepared[steerSession] = p
	return r, a
}

func TestAbort_WhileTheTurnIsSettling(t *testing.T) {
	r, a := settling(t)
	_, err := r.Abort(context.Background(), steerSession, 0)
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	a.settle(context.Background(), &agentruntime.RunResult{})
	_, err = r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "b", Text: "b", Mode: agentruntime.DeliverAfterTurn})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	assert.Empty(t, r.DrainPending(context.Background(), steerSession))
}

// 被新的一轮顶掉的那一轮收场时，不碰新的一轮扣着的消息。
func TestSettle_LeavesTheNextTurnsMessagesAlone(t *testing.T) {
	r, a := settling(t)
	r.prepared[steerSession] = &preparedRun{runtime: r, begun: make(chan struct{})}
	r.held.Hold(steerSession, agentruntime.SteerRequest{QueuedID: "new", Text: "new"})
	a.settle(context.Background(), &agentruntime.RunResult{StopErr: agentruntime.ErrAborted})
	assert.Equal(t, []string{"new"}, idsOf(r.DrainPending(context.Background(), steerSession)))
}

// steerFunc 是只会应答 steer 的流。
type steerFunc struct {
	steerRecorder
	steer func(pkgpi.SteerMessage) error
}

func (f *steerFunc) Steer(_ context.Context, msg pkgpi.SteerMessage) error { return f.steer(msg) }

// steer 还没应答，这一轮就出错收场：读到了的不能说成没收下，没读到的不能让宿主另开一轮。
func TestSteer_TurnFailsBeforePiAnswers(t *testing.T) {
	for _, read := range []bool{true, false} {
		r, a := settling(t)
		r.active[steerSession] = a
		a.stream = &steerFunc{steer: func(msg pkgpi.SteerMessage) error {
			if read {
				_, ok := a.readSteer(context.Background(), msg.ID)
				assert.True(t, ok)
			}
			a.settle(context.Background(), &agentruntime.RunResult{StopErr: errors.New("model unavailable")})
			return pkgpi.ErrQueueUnanswered
		}}
		_, err := r.Steer(context.Background(), steerSession, agentruntime.SteerRequest{QueuedID: "b", Text: "b"})
		if read {
			assert.NoError(t, err)
		} else {
			assert.ErrorIs(t, err, errTurnOver)
		}
		assert.Empty(t, r.DrainPending(context.Background(), steerSession))
	}
}
