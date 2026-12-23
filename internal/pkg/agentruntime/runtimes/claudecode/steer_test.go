//go:build !windows

package claudecode

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

// primed:先跑完一轮再交出去,DeliveryProfile 才答得出这个 CLI 的版本。
func steerFixtures(t *testing.T, kind cliKind, primed bool) func(t *testing.T) steertest.Fixture {
	fleet := newCLIFleet(t, kind, 16)
	return func(t *testing.T) steertest.Fixture {
		rt, cli, req := fleet.attach(t)
		if primed {
			cli.prime(t, rt, req)
		}
		return steertest.Fixture{Runtime: rt, Peer: cli, Request: req}
	}
}

func TestSteerContract(t *testing.T) {
	t.Run("a CLI that has not reported yet", func(t *testing.T) { steertest.Run(t, steerFixtures(t, currentCLI, false)) })
	t.Run("a CLI with the queue", func(t *testing.T) { steertest.Run(t, steerFixtures(t, currentCLI, true)) })
	t.Run("a CLI whose now stops commands", func(t *testing.T) { steertest.Run(t, steerFixtures(t, killingCLI, true)) })
	t.Run("a CLI without the queue", func(t *testing.T) { steertest.Run(t, steerFixtures(t, oldCLI, true)) })
}

func TestSteerUsage(t *testing.T) {
	for name, kind := range map[string]cliKind{"with the queue": currentCLI, "without the queue": oldCLI} {
		t.Run(name, func(t *testing.T) {
			fixtures := steerFixtures(t, kind, true)
			steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
				f := fixtures(t)
				cli := f.Peer.(*fakeCLI)
				cli.tapped = make(chan struct{}, 64)
				f.Runtime = usageTap{Runtime: f.Runtime.(*Runtime), seen: cli.tapped}
				return f
			}, nil)
		})
	}
}

// usageTap 在每次模型调用的用量到达宿主之后报一声:停止会丢掉还没取走的事件,它们改经活动流交出
// (claudecode.Session.deliver),而公共契约的宿主不听那一路。
type usageTap struct {
	*Runtime
	seen chan struct{}
}

func (u usageTap) forward(in <-chan agentruntime.Event) <-chan agentruntime.Event {
	out := make(chan agentruntime.Event)
	go func() {
		defer close(out)
		for ev := range in {
			out <- ev
			if r, ok := ev.(agentruntime.UsageReported); ok && len(r.Entries) > 0 && r.Entries[0].Reading == nil {
				u.seen <- struct{}{}
			}
		}
	}()
	return out
}

func (u usageTap) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	events, result, err := u.Runtime.Run(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	return u.forward(events), result, nil
}

func (u usageTap) AutonomousTurns(sessionID int64) <-chan agentruntime.AutonomousTurn {
	out := make(chan agentruntime.AutonomousTurn)
	in := u.Runtime.AutonomousTurns(sessionID)
	go func() {
		defer close(out)
		for at := range in {
			at.Events = u.forward(at.Events)
			out <- at
		}
	}()
	return out
}

// —— 本引擎自己的约定 ——

// steerRig 是一条会话:runtime、它背后的假 CLI,以及宿主看得见的每一轮。
type steerRig struct {
	t   *testing.T
	rt  *Runtime
	cli *fakeCLI
	req agentruntime.RunRequest
	own <-chan agentruntime.AutonomousTurn
}

type rigTurn struct {
	queued []agentruntime.ConsumedSteer
	result *agentruntime.RunResult
	done   chan struct{}

	mu     sync.Mutex
	events []agentruntime.Event
}

func newSteerRig(t *testing.T, kind cliKind, tune func(*fakeCLI)) *steerRig {
	t.Helper()
	rt, cli, req := newCLIFleet(t, kind, 1).attach(t)
	if tune != nil {
		tune(cli)
	}
	return &steerRig{t: t, rt: rt, cli: cli, req: req}
}

func watchRigTurn(events <-chan agentruntime.Event, result *agentruntime.RunResult, queued []agentruntime.ConsumedSteer) *rigTurn {
	turn := &rigTurn{queued: queued, result: result, done: make(chan struct{})}
	go func() {
		defer close(turn.done)
		for ev := range events {
			turn.mu.Lock()
			turn.events = append(turn.events, ev)
			turn.mu.Unlock()
		}
	}()
	return turn
}

// run 发起用户的一轮并等它到达 CLI。
func (r *steerRig) run(ctx context.Context, text string) *rigTurn {
	r.t.Helper()
	req := r.req
	req.UserText = text
	events, result, err := r.rt.Run(ctx, req)
	require.NoError(r.t, err)
	if r.own == nil {
		r.own = r.rt.AutonomousTurns(r.req.SessionID)
	}
	turn := watchRigTurn(events, result, nil)
	require.Equal(r.t, text, r.cli.Prompt(r.t).Text)
	return turn
}

// queuedTurn 等 CLI 自己开的下一轮交给宿主。
func (r *steerRig) queuedTurn() *rigTurn {
	r.t.Helper()
	select {
	case at, ok := <-r.own:
		require.True(r.t, ok, "the CLI process is gone")
		return watchRigTurn(at.Events, at.Result, at.Queued)
	case <-time.After(fakeCLIWait):
		r.t.Fatal("the CLI opened no turn")
		return nil
	}
}

func (r *steerRig) requireNoQueuedTurn() {
	r.t.Helper()
	select {
	case at := <-r.own:
		r.t.Fatalf("a turn nobody asked for: %+v", at.Queued)
	case <-time.After(100 * time.Millisecond):
	}
}

func (r *steerRig) wait(turn *rigTurn) *rigTurn {
	r.t.Helper()
	select {
	case <-turn.done:
	case <-time.After(fakeCLIWait):
		r.t.Fatal("the turn never ended")
	}
	return turn
}

func (r *steerRig) steer(id string, mode agentruntime.DeliveryMode, text string) agentruntime.SteerReceipt {
	r.t.Helper()
	receipt, err := r.rt.Steer(context.Background(), r.req.SessionID, agentruntime.SteerRequest{QueuedID: id, Mode: mode, Text: text})
	require.NoError(r.t, err)
	return receipt
}

// inQueue 交回一条消息此刻在 CLI 队列里的样子。
func (r *steerRig) inQueue(text string) fakeMessage {
	r.t.Helper()
	r.cli.sync(r.t)
	queued := r.cli.queued()
	at := slices.IndexFunc(queued, func(m fakeMessage) bool { return m.text == text })
	require.GreaterOrEqualf(r.t, at, 0, "%q is not in the CLI queue: %v", text, queued)
	return queued[at]
}

// refuse 让 CLI 对一条消息的撤回答「不认识」,就像它刚刚取走。
func (r *steerRig) refuse(uuid string) {
	r.cli.mu.Lock()
	defer r.cli.mu.Unlock()
	r.cli.refuse = map[string]bool{uuid: true}
}

func (turn *rigTurn) consumed() []agentruntime.ConsumedSteer {
	turn.mu.Lock()
	defer turn.mu.Unlock()
	var out []agentruntime.ConsumedSteer
	for _, ev := range turn.events {
		if sc, ok := ev.(agentruntime.SteerConsumed); ok {
			out = append(out, sc.Steers...)
		}
	}
	return out
}

func (turn *rigTurn) errorEvents() int {
	turn.mu.Lock()
	defer turn.mu.Unlock()
	n := 0
	for _, ev := range turn.events {
		if _, ok := ev.(agentruntime.ErrorEvent); ok {
			n++
		}
	}
	return n
}

func steerIDs(steers []agentruntime.ConsumedSteer) []string {
	ids := make([]string, 0, len(steers))
	for _, st := range steers {
		ids = append(ids, st.QueuedID)
	}
	return ids
}

const (
	insert = agentruntime.DeliverInsert
	after  = agentruntime.DeliverAfterTurn
	now    = agentruntime.DeliverNow
)

// Given 三种 CLI:现行的、「立即」会中止命令的、没有内置队列的;
// When  问一条会话能怎么送达;
// Then  照那个 CLI 在 init 里的自述答,报之前按最近见过的一个答。
func TestSteer_DeliveryProfileFollowsTheCLI(t *testing.T) {
	queue := agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{insert, after, now}, NowKeepsCommands: true,
		WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
	killing := queue
	killing.NowKeepsCommands = false
	held := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{after, now}}
	for name, tc := range map[string]struct {
		kind cliKind
		want agentruntime.DeliveryProfile
	}{
		"current": {currentCLI, queue}, "now stops commands": {killingCLI, killing}, "no queue": {oldCLI, held},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSteerRig(t, tc.kind, nil)
			assert.Equal(t, queue, r.rt.DeliveryProfile(r.req.SessionID), "no CLI has reported yet")
			r.cli.prime(t, r.rt, r.req)
			assert.Equal(t, tc.want, r.rt.DeliveryProfile(r.req.SessionID))
			assert.Equal(t, tc.want, r.rt.DeliveryProfile(r.req.SessionID+1_000_000), "a session without a process")
		})
	}
}

func TestVersionAtLeast(t *testing.T) {
	for version, want := range map[string]bool{
		"2.1.286": true, "2.1.357": true, "2.2.0": true, "3.0.0": true, "2.1.286-beta.1": true,
		"2.1.285": false, "2.0.999": false, "1.9.400": false, "2.1": false, "": false, "nightly": false,
	} {
		assert.Equalf(t, want, versionAtLeast(version, "2.1.286"), "version %q", version)
	}
}

// Given 一轮在跑;
// When  按三种方式各发一条(插入的带图);
// Then  CLI 收到的优先级是 next / later / now,各有自己的编号,「立即」标明是用户本人发的。
func TestSteer_ModesOnTheWire(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	_, err := r.rt.Steer(context.Background(), r.req.SessionID, agentruntime.SteerRequest{
		QueuedID: "i", Mode: insert, Text: "inserted",
		Blocks: []blocks.ContentBlock{
			&blocks.TextBlock{Text: "inserted"},
			blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}},
		},
	})
	require.NoError(t, err)
	r.steer("a", after, "afterwards")
	i, a := r.inQueue("inserted"), r.inQueue("afterwards")
	assert.Equal(t, "next", i.priority)
	assert.Equal(t, 1, i.images)
	assert.Equal(t, "later", a.priority)
	r.steer("n", now, "urgent")
	n := r.inQueue("urgent")
	assert.Equal(t, "now", n.priority)
	assert.Len(t, map[string]bool{i.uuid: true, a.uuid: true, n.uuid: true}, 3)
	frames := r.cli.frames("user")
	assert.Equal(t, map[string]any{"kind": "human"}, frames[len(frames)-1]["origin"], "otherwise the CLI aborts running commands")

	_, err = r.rt.Abort(context.Background(), r.req.SessionID, 0)
	require.NoError(t, err)
	r.wait(turn)
}

// Given 一条「完成后发送」的消息排在 CLI 的队列里;
// When  改成插入;
// Then  CLI 那边是一条新编号的 next,宿主认的编号没变,回执按它来。
func TestSteer_ModeChangeRequeuesUnderANewUUID(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("m", after, "message")
	before := r.inQueue("message")

	receipt, err := r.rt.ChangeSteerMode(context.Background(), r.req.SessionID, "m", insert)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: insert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true}, receipt)
	changed := r.inQueue("message")
	assert.Len(t, r.cli.queued(), 1)
	assert.Equal(t, "next", changed.priority)
	assert.NotEqual(t, before.uuid, changed.uuid, "the CLI ignores a uuid it has already seen")

	r.cli.ReadInserted(t)
	r.cli.Finish(t)
	assert.Equal(t, []string{"m"}, steerIDs(r.wait(turn).consumed()))
}

// Given CLI 恰在改送达方式(或撤回)之前取走了消息;
// When  它不确认撤回;
// Then  两者都说没有这一条,消息不会送第二遍,回执照常到一次。
func TestSteer_UnconfirmedCancelIsNotAWithdrawal(t *testing.T) {
	for name, act := range map[string]func(r *steerRig) error{
		"withdraw": func(r *steerRig) error {
			removed, err := r.rt.CancelSteer(context.Background(), r.req.SessionID, "m")
			assert.Empty(r.t, removed)
			return err
		},
		"change mode": func(r *steerRig) error {
			_, err := r.rt.ChangeSteerMode(context.Background(), r.req.SessionID, "m", now)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSteerRig(t, currentCLI, nil)
			r.cli.prime(t, r.rt, r.req)
			turn := r.run(context.Background(), "first")
			r.steer("m", insert, "message")
			r.refuse(r.inQueue("message").uuid)

			require.ErrorIs(t, act(r), agentruntime.ErrSteerNotFound)
			assert.Len(t, r.cli.queued(), 1)
			r.cli.ReadInserted(t)
			r.cli.Finish(t)
			assert.Equal(t, []string{"m"}, steerIDs(r.wait(turn).consumed()))
			r.requireNoQueuedTurn()
		})
	}
}

// 撤回全部时,只有 CLI 确认的那几条算撤回。
func TestSteer_CancelAllReportsOnlyConfirmedOnes(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("a", insert, "text a")
	r.steer("b", after, "text b")
	r.refuse(r.inQueue("text a").uuid)

	removed, err := r.rt.CancelSteer(context.Background(), r.req.SessionID, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, removed)
	r.cli.ReadInserted(t)
	r.cli.Finish(t)
	assert.Equal(t, []string{"a"}, steerIDs(r.wait(turn).consumed()))
}

// Given 一轮在跑,用户发了 /compact,又插了一条;
// When  这一轮结束;
// Then  /compact 自己占一轮,后面那条等它压缩完另开一轮;两条都改不成抢到它前面去的方式。
func TestSteer_CompactRunsAloneAndHoldsBackTheRest(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	assert.Equal(t, agentruntime.SteerReceipt{Mode: after, State: agentruntime.SteerAfterTurn, Cancellable: true},
		r.steer("c", now, "/compact keep the names"), "no way to send it now")
	assert.Equal(t, after, r.steer("m", insert, "message").Mode)
	assert.Equal(t, "later", r.inQueue("/compact keep the names").priority)
	assert.Equal(t, "later", r.inQueue("message").priority)
	_, err := r.rt.ChangeSteerMode(context.Background(), r.req.SessionID, "c", now)
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)
	_, err = r.rt.ChangeSteerMode(context.Background(), r.req.SessionID, "m", insert)
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)

	assert.Empty(t, r.cli.ReadInserted(t).Text)
	r.cli.Finish(t)
	require.NoError(t, r.wait(turn).result.StopErr)
	require.Equal(t, "/compact keep the names", r.cli.Prompt(t).Text)
	compact := r.queuedTurn()
	assert.Equal(t, []string{"c"}, steerIDs(compact.queued))
	r.cli.Finish(t)
	r.wait(compact)
	require.Equal(t, "message", r.cli.Prompt(t).Text)
	behind := r.queuedTurn()
	assert.Equal(t, []string{"m"}, steerIDs(behind.queued))
	r.cli.Finish(t)
	r.wait(behind)
}

// Given 会话的第一轮刚发出,CLI 还没报过自己支持什么;
// When  用户按各种方式发消息;
// Then  先收下、不写给 CLI;它报了之后照先后交出去。
func TestSteer_MessagesBeforeTheCLIReports(t *testing.T) {
	reported := make(chan struct{})
	r := newSteerRig(t, currentCLI, func(c *fakeCLI) { c.holdInit = reported })
	turn := r.run(context.Background(), "first")
	r.steer("a", after, "text a")
	r.steer("i", insert, "text i")
	r.steer("dropped", insert, "text dropped")
	removed, err := r.rt.CancelSteer(context.Background(), r.req.SessionID, "dropped")
	require.NoError(t, err)
	assert.Equal(t, []string{"dropped"}, removed)
	receipt, err := r.rt.ChangeSteerMode(context.Background(), r.req.SessionID, "a", insert)
	require.NoError(t, err)
	assert.Equal(t, insert, receipt.Mode)
	assert.True(t, r.rt.activeOf(r.req.SessionID).Busy())
	assert.Empty(t, r.cli.frames("user")[1:], "the CLI has not said it can take them")

	close(reported)
	assert.Equal(t, "text i\ntext a", r.cli.ReadInserted(t).Text)
	r.cli.Finish(t)
	assert.Equal(t, []string{"i", "a"}, steerIDs(r.wait(turn).consumed()))
}

// CLI 刚报完、扣着的几条还没来得及交出去时又到了一条:它不能越过它们。
func TestSteer_LateArrivalStaysBehindWaitingMessages(t *testing.T) {
	for name, kind := range map[string]cliKind{"queue": currentCLI, "no queue": oldCLI} {
		t.Run(name, func(t *testing.T) {
			reported := make(chan struct{})
			r := newSteerRig(t, kind, func(c *fakeCLI) { c.holdInit = reported })
			turn := r.run(context.Background(), "first")
			r.steer("a", after, "text a")
			active := r.rt.activeOf(r.req.SessionID)
			r.rt.steerMu.Lock()
			active.features = &cliFeatures{queue: kind.queue, nowKeepsCommands: true}
			r.rt.steerMu.Unlock()
			r.steer("b", after, "text b")
			close(reported)
			r.cli.catchUp(t)
			if !kind.queue {
				r.cli.Finish(t)
				r.wait(turn)
				assert.Equal(t, []string{"a", "b"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
				return
			}
			r.inQueue("text b")
			r.cli.Finish(t)
			assert.Equal(t, "text a\ntext b", r.cli.Prompt(t).Text)
		})
	}
}

// 同上,但它报出来的是没有内置队列:应下的插入改作下一轮发出,「立即」停下当前轮。
func TestSteer_MessagesBeforeAnOldCLIReports(t *testing.T) {
	reported := make(chan struct{})
	r := newSteerRig(t, oldCLI, func(c *fakeCLI) { c.holdInit = reported })
	turn := r.run(context.Background(), "first")
	assert.Equal(t, insert, r.steer("i", insert, "text i").Mode)
	assert.Equal(t, now, r.steer("n", now, "text n").Mode)

	close(reported)
	r.cli.Stopped(t)
	r.wait(turn)
	assert.True(t, turn.result.Preempted)
	require.NoError(t, turn.result.StopErr)
	assert.Zero(t, turn.errorEvents())
	assert.Len(t, r.cli.frames("user"), 1, "nothing is written into the running turn")
	assert.Equal(t, []string{"n"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
	assert.Equal(t, []string{"i"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
}

// Given 排着两条消息的一轮以错误结束;
// When  CLI 抢在撤回前面取走了其中一条、开起了下一轮;
// Then  那一轮当场被停下,读走的那条照实报一次,没读的那条不再运行,用户的下一轮不受影响。
func TestSteer_TurnOpenedAfterAnErrorIsStoppedAtOnce(t *testing.T) {
	r := newSteerRig(t, currentCLI, func(c *fakeCLI) { c.rushed = true })
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("i", insert, "text i")
	r.steer("a", after, "text a")
	r.refuse(r.inQueue("text i").uuid) // 撤回到的时候它已经被取走

	r.cli.Fail(t)
	require.Equal(t, "text i", r.cli.Prompt(t).Text)
	require.Error(t, r.wait(turn).result.StopErr)
	overrun := r.queuedTurn()
	assert.Equal(t, []string{"i"}, steerIDs(overrun.queued), "it is part of the conversation now")
	r.cli.Stopped(t)
	r.wait(overrun)
	require.ErrorIs(t, overrun.result.StopErr, agentruntime.ErrAborted)
	assert.Zero(t, overrun.errorEvents(), "stopping it is not a failure of its own")
	r.requireNoQueuedTurn()
	assert.Empty(t, r.cli.queued())
	assert.Empty(t, append(turn.consumed(), overrun.consumed()...))

	next := r.run(context.Background(), "next")
	r.cli.Finish(t)
	require.NoError(t, r.wait(next).result.StopErr)
}

// Given CLI 为排队消息开了一轮,模型还没开始回话,宿主因此还不知道有这一轮;
// When  用户「立即」发一条,更早的 CLI 以错误结束那一轮;
// Then  那一轮算让路,不算出错,后来的那条照常另开一轮。
func TestSteer_NowDuringAQueuedTurnNotYetReported(t *testing.T) {
	r := newSteerRig(t, killingCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("a", after, "text a")
	r.inQueue("text a")
	r.cli.mu.Lock()
	r.cli.silent = true
	r.cli.mu.Unlock()
	r.cli.Finish(t)
	r.wait(turn)
	require.Equal(t, "text a", r.cli.Prompt(t).Text)

	r.steer("n", now, "text n")
	require.Equal(t, "text n", r.cli.TakeNow(t).Text)
	yielded := r.wait(r.queuedTurn())
	assert.Equal(t, []string{"a"}, steerIDs(yielded.queued))
	require.NoError(t, yielded.result.StopErr)
	assert.True(t, yielded.result.Preempted)
	assert.Zero(t, yielded.errorEvents())
	r.cli.Finish(t)
	urgent := r.wait(r.queuedTurn())
	assert.Equal(t, []string{"n"}, steerIDs(urgent.queued))
	require.NoError(t, urgent.result.StopErr)
	assert.False(t, urgent.result.Preempted)
}

// Given 一条「立即」没能交给 CLI;
// When  这一轮自己出了错;
// Then  那是真的故障,照常报出来。
func TestSteer_ANowThatWasNeverSentHidesNoError(t *testing.T) {
	r := newSteerRig(t, killingCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.rt.Steer(canceled, r.req.SessionID, agentruntime.SteerRequest{QueuedID: "n", Mode: now, Text: "text n"})
	require.ErrorIs(t, err, context.Canceled)

	r.cli.Fail(t)
	require.Error(t, r.wait(turn).result.StopErr)
	assert.False(t, turn.result.Preempted)
	assert.Equal(t, 1, turn.errorEvents())
	r.requireNoQueuedTurn()
}

// Given 一条插话已经被读走,回执还没到宿主,这一轮的 context 就取消了;
// When  停止;
// Then  它补报为「停下之前送出的」,不能当成没读到交还给用户。
func TestSteer_ReceiptLostToTheStopIsReportedAnyway(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	ctx, cancel := context.WithCancel(context.Background())
	turn := r.run(ctx, "first")
	r.steer("read", insert, "text read")
	r.steer("left", after, "text left")
	cancel()
	time.Sleep(20 * time.Millisecond) // 让 Session.Turn 认出取消,此后它不再转发事件
	require.Equal(t, "text read", r.cli.ReadInserted(t).Text)
	_, err := r.rt.Abort(context.Background(), r.req.SessionID, 0)
	require.NoError(t, err)

	steers := r.wait(turn).consumed()
	require.Equal(t, []string{"read"}, steerIDs(steers))
	assert.Equal(t, agentruntime.SteerNoteSentBeforeStop, steers[0].Note)
	assert.Empty(t, r.cli.queued())
	r.requireNoQueuedTurn()
}

// 用户的停止连队列一起清:用的是带 cancel_queued 的中断,清掉的不算送达。
func TestSteer_StopClearsTheQueue(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("i", insert, "text i")
	r.steer("a", after, "text a")
	_, err := r.rt.Abort(context.Background(), r.req.SessionID, 0)
	require.NoError(t, err)
	assert.Empty(t, r.wait(turn).consumed())
	assert.Empty(t, r.cli.queued())
	r.requireNoQueuedTurn()
	assert.False(t, r.rt.activeOf(r.req.SessionID).Busy())
	stops := slices.DeleteFunc(r.cli.frames("control_request"), func(f map[string]any) bool {
		return f["request"].(map[string]any)["subtype"] != "interrupt"
	})
	require.Len(t, stops, 1)
	assert.Equal(t, true, stops[0]["request"].(map[string]any)["cancel_queued"])
}

// Given CLI 为排队消息开的一轮正在跑,后面还排着一条;
// When  用户停止,而那一轮被停下或刚好已经答完;
// Then  它都按停止收场:排着的那条已经清掉,宿主得知道不会再有下一轮。
func TestSteer_StoppingAQueuedTurnAlwaysEndsItAsStopped(t *testing.T) {
	for name, outpaced := range map[string]bool{"被停下": false, "刚好答完": true} {
		t.Run(name, func(t *testing.T) {
			r := newSteerRig(t, currentCLI, func(c *fakeCLI) { c.outpaced = outpaced })
			r.cli.prime(t, r.rt, r.req)
			turn := r.run(context.Background(), "first")
			r.steer("a", after, "text a")
			r.inQueue("text a")
			r.cli.Finish(t)
			r.wait(turn)
			own := r.queuedTurn()
			require.Equal(t, "text a", r.cli.Prompt(t).Text)
			r.steer("b", after, "text b")
			r.inQueue("text b")
			_, err := r.rt.Abort(context.Background(), r.req.SessionID, 0)
			require.NoError(t, err)
			require.ErrorIs(t, r.wait(own).result.StopErr, agentruntime.ErrAborted)
			assert.Empty(t, own.consumed())
			assert.Empty(t, r.cli.queued())
			r.requireNoQueuedTurn()
		})
	}
}

// Given 排着消息时 CLI 进程没了;
// When  这一轮收场;
// Then  它算出错,一条都不报成送达,AutonomousTurns 随之关闭。
func TestSteer_ProcessExitLeavesNothingBehind(t *testing.T) {
	r := newSteerRig(t, killingCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("i", insert, "text i")
	r.steer("n", now, "text n")
	handle := r.rt.activeOf(r.req.SessionID).handle
	require.NoError(t, handle.Kill(context.Background()))
	_ = r.cli.stdout.Close()

	require.Error(t, r.wait(turn).result.StopErr)
	assert.False(t, turn.result.Preempted)
	assert.Empty(t, turn.consumed())
	assert.Len(t, handle.UnconsumedQueued(), 2)
	select {
	case _, open := <-r.own:
		assert.False(t, open)
	case <-time.After(fakeCLIWait):
		t.Fatal("hosts keep waiting for a turn that never comes")
	}
	removed, err := r.rt.CancelSteer(context.Background(), r.req.SessionID, "")
	require.NoError(t, err)
	assert.Empty(t, removed)
	_, err = r.rt.Steer(context.Background(), r.req.SessionID, agentruntime.SteerRequest{QueuedID: "x", Text: "x"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// Given 一轮正为「立即」让路,或者 CLI 正在回答排着的消息;
// When  CLI 中途没了,输出先断、退出码后到,哪怕退出码是 0;
// Then  这一轮算出错:它既不是让路,也不是答完了。
func TestSteer_ACLIThatDiesMidTurnIsAFailure(t *testing.T) {
	for name, code := range map[string]int{"crashed": 1, "exited cleanly": 0} {
		t.Run(name, func(t *testing.T) {
			kind := killingCLI
			kind.script = lateExitScript(code)
			t.Run("making way", func(t *testing.T) {
				r := newSteerRig(t, kind, nil)
				r.cli.prime(t, r.rt, r.req)
				turn := r.run(context.Background(), "first")
				r.steer("n", now, "text n")
				_ = r.cli.stdout.Close()
				require.Error(t, r.wait(turn).result.StopErr)
				assert.False(t, turn.result.Preempted)
			})
			t.Run("answering a queued message", func(t *testing.T) {
				r := newSteerRig(t, kind, nil)
				r.cli.prime(t, r.rt, r.req)
				turn := r.run(context.Background(), "first")
				r.steer("a", after, "text a")
				r.inQueue("text a")
				r.cli.Finish(t)
				r.wait(turn)
				own := r.queuedTurn()
				_ = r.cli.stdout.Close()
				require.Error(t, r.wait(own).result.StopErr)
			})
		})
	}
}

// Given 引擎已经为「立即」停下了用例读过的那一轮,重发的那条也开起来了;
// When  用例这时才让它读过的那一轮收尾;
// Then  重发的那一轮不受影响,要等用例读到它才能收尾(steertest.Peer.Finish)。
func TestFakeCLI_FinishLeavesTheResentTurnAlone(t *testing.T) {
	r := newSteerRig(t, oldCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	first := r.run(context.Background(), "first")
	r.steer("n", now, "text n")
	require.True(t, r.wait(first).result.Preempted)
	require.Equal(t, []string{"n"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
	req := r.req
	req.UserText = "text n"
	events, result, err := r.rt.Run(context.Background(), req)
	require.NoError(t, err)
	resent := watchRigTurn(events, result, nil)
	r.cli.when(t, "the message was never resent", r.cli.busy, func() {})

	r.cli.Finish(t)
	r.cli.when(t, "the resent turn is gone", r.cli.busy, func() {})
	require.Equal(t, "text n", r.cli.Prompt(t).Text)
	r.cli.Finish(t)
	assert.NoError(t, r.wait(resent).result.StopErr)
}

// Given 排着的几条合成了一轮,或只有一条开了一轮;
// When  那一轮结束;
// Then  UserAnchor 指向提问前面那条回复,重新生成、编辑、分叉从那里起。
func TestSteer_QueuedTurnsCarryTheirAnchor(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENTRE_CLAUDE_PROJECTS_DIR", root)
	r := newSteerRig(t, currentCLI, func(c *fakeCLI) { c.projects = root })
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first") // 前面那条回复是 reply-1
	r.steer("a", after, "text a")
	r.steer("b", after, "text b")
	r.inQueue("text b")
	r.cli.Finish(t) // reply-2
	r.wait(turn)
	assert.Equal(t, "reply-1", turn.result.UserAnchor)

	require.Equal(t, "text a\ntext b", r.cli.Prompt(t).Text)
	merged := r.queuedTurn()
	assert.Equal(t, []string{"a", "b"}, steerIDs(merged.queued))
	r.steer("c", insert, "text c")
	r.cli.ReadInserted(t) // 占去 3 号,插进来的一条不改这一轮的起点
	r.steer("d", insert, "text d")
	r.inQueue("text d")
	r.cli.Finish(t) // reply-4
	assert.Equal(t, "reply-2", r.wait(merged).result.UserAnchor)

	require.Equal(t, "text d", r.cli.Prompt(t).Text)
	single := r.queuedTurn()
	r.cli.Finish(t)
	assert.Equal(t, "reply-4", r.wait(single).result.UserAnchor)
}

// Given 一条消息排在 CLI 队列里;
// When  这一轮里来了 AskUserQuestion 与工具审批;
// Then  两者照常等用户回答、答了照常继续,消息留在队列里等它的边界。
func TestSteer_PromptsWorkWhileMessagesAreQueued(t *testing.T) {
	r := newSteerRig(t, currentCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("m", after, "message")
	r.cli.emitLocked(
		`{"type":"control_request","request_id":"ask-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?","header":"Pick","options":[{"label":"A"},{"label":"B"}]}]}}}`,
		`{"type":"control_request","request_id":"perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
	a := r.rt.activeOf(r.req.SessionID)
	require.Eventually(t, func() bool {
		w := a.pendingWaiters()
		return len(w.AskUserQuestions) == 1 && len(w.ToolPermissions) == 1
	}, fakeCLIWait, time.Millisecond)

	r.steer("i", insert, "inserted")
	require.NoError(t, r.rt.SubmitToolPermission(context.Background(), r.req.SessionID, "perm-1", true, false, ""))
	require.NoError(t, r.rt.SubmitAnswer(context.Background(), r.req.SessionID, "ask-1", nil, nil, true))
	r.cli.sync(t)
	assert.Len(t, r.cli.frames("control_response"), 2)
	assert.Len(t, r.cli.queued(), 2)
	r.cli.ReadInserted(t)
	r.cli.Finish(t)
	assert.Equal(t, []string{"i"}, steerIDs(r.wait(turn).consumed()))
	r.cli.Prompt(t)
	assert.Equal(t, []string{"m"}, steerIDs(r.queuedTurn().queued))
	r.cli.Finish(t)
}

// Given 没有内置队列的 CLI 上扣着一条;
// When  会话被关掉,或者接着的一轮没能开起来;
// Then  它随之作废:用户之后的消息不能带出一条早就没下文的旧消息。
func TestSteer_HeldMessagesGoWithTheSession(t *testing.T) {
	for name, end := range map[string]func(r *steerRig){
		"session closed":      func(r *steerRig) { r.rt.CloseSession(context.Background(), r.req.SessionID) },
		"all sessions closed": func(r *steerRig) { r.rt.CloseAllSessions(context.Background()) },
		"next turn never started": func(r *steerRig) {
			require.Equal(r.t, []string{"c"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
			r.rt.cache.Remove(sessionKey(r.req.SessionID)) // 假 CLI 只有一个,再起就失败
			_, _, err := r.rt.Run(context.Background(), r.req)
			require.Error(r.t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSteerRig(t, oldCLI, nil)
			r.cli.prime(t, r.rt, r.req)
			turn := r.run(context.Background(), "first")
			r.steer("c", after, "/compact")
			r.steer("m", after, "message")
			r.cli.Finish(t)
			r.wait(turn)

			end(r)
			assert.Empty(t, r.rt.DrainPending(context.Background(), r.req.SessionID))
			_, err := r.rt.Steer(context.Background(), r.req.SessionID, agentruntime.SteerRequest{QueuedID: "x", Text: "x"})
			require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
		})
	}
}

// Given 没有内置队列的 CLI 上扣着一条,CLI 自己又开了一轮(后台任务的续轮);
// When  上一轮收尾的宿主来取;
// Then  取不到:往正在跑轮的 CLI 里写会被并进那一轮。续轮结束后才交出。
func TestSteer_NothingIsHandedOutDuringAnAutonomousTurn(t *testing.T) {
	r := newSteerRig(t, oldCLI, nil)
	r.cli.prime(t, r.rt, r.req)
	turn := r.run(context.Background(), "first")
	r.steer("m", after, "message")
	a := r.rt.activeOf(r.req.SessionID)
	r.cli.Finish(t)
	r.wait(turn)

	a.enterOutOfBand()
	assert.Empty(t, r.rt.DrainPending(context.Background(), r.req.SessionID))
	assert.Equal(t, after, r.steer("late", "", "late").Mode)
	a.leaveOutOfBand()
	assert.Equal(t, []string{"m", "late"}, steerIDs(r.rt.DrainPending(context.Background(), r.req.SessionID)))
}
