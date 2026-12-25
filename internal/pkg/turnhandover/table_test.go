package turnhandover

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sid = int64(7)

type next struct {
	value   string
	outcome Outcome
}

// finished 开一轮、让它产出过内容再结束，然后在后台问它接下来怎么办。
func finished(t *testing.T, table *Table[string], ctx context.Context) (*Turn[string], <-chan next) {
	t.Helper()
	turn := table.Begin(sid)
	turn.Progress()
	turn.Over()
	got := make(chan next, 1)
	go func() {
		v, outcome := turn.Next(ctx, false)
		got <- next{v, outcome}
	}()
	return turn, got
}

func requireWaiting(t *testing.T, table *Table[string], got <-chan next) {
	t.Helper()
	require.Eventually(t, func() bool { return table.Waiting(sid) }, time.Second, time.Millisecond)
	select {
	case n := <-got:
		t.Fatalf("turn settled while a message is still unaccounted for: %+v", n)
	default:
	}
}

func requireNext(t *testing.T, got <-chan next, want next) {
	t.Helper()
	select {
	case n := <-got:
		assert.Equal(t, want, n)
	case <-time.After(2 * time.Second):
		t.Fatal("the finished turn is still waiting")
	}
}

func TestNext_NothingOwedSettlesAtOnce(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	_, got := finished(t, table, context.Background())
	requireNext(t, got, next{outcome: Settled})
}

func TestNext_OwedWithoutAnEngineThatOpensTurnsSettlesAtOnce(t *testing.T) {
	table := &Table[string]{}
	table.Accept(sid, Message{ID: "a"})
	_, got := finished(t, table, context.Background())
	requireNext(t, got, next{outcome: EngineGone})
}

func TestNext_WaitsForTheTurnTheEngineOpens(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	table.Accept(sid, Message{ID: "a"})
	_, got := finished(t, table, context.Background())
	requireWaiting(t, table, got)

	taken, _ := table.Offer(sid, "queued turn", "a")
	assert.True(t, taken)
	requireNext(t, got, next{"queued turn", Opened})
	assert.Empty(t, table.Owed(sid))
}

// 每一种「引擎不会再开这一轮了」都要把等着的一轮放开。
func TestNext_WaitIsReleased(t *testing.T) {
	for name, tc := range map[string]struct {
		release func(table *Table[string], closeEngine, stop func())
		want    Outcome
		owed    int
	}{
		"进程或连接没了":  {func(_ *Table[string], closeEngine, _ func()) { closeEngine() }, EngineGone, 2},
		"用户点了停止":   {func(_ *Table[string], _, stop func()) { stop() }, Stopped, 2},
		"全部撤回":     {func(table *Table[string], _, _ func()) { table.Settle(sid, "a"); table.Settle(sid, "b") }, Settled, 0},
		"宿主清掉":     {func(table *Table[string], _, _ func()) { table.Clear(sid) }, Settled, 0},
		"用户发来新的一条": {func(table *Table[string], _, _ func()) { go table.Yield(context.Background(), sid) }, Yielded, 2},
	} {
		t.Run(name, func(t *testing.T) {
			table := &Table[string]{}
			closeEngine := table.Watch(sid)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			table.Accept(sid, Message{ID: "a"})
			table.Accept(sid, Message{ID: "b"})
			turn, got := finished(t, table, ctx)
			requireWaiting(t, table, got)
			tc.release(table, closeEngine, stop)
			requireNext(t, got, next{outcome: tc.want})
			assert.Len(t, table.Owed(sid), tc.owed)
			assert.False(t, table.Waiting(sid))
			turn.End()
		})
	}
}

func TestNext_StillWaitsWhenOnlySomeAreAccountedFor(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	table.Accept(sid, Message{ID: "a"})
	table.Accept(sid, Message{ID: "b"})
	turn, got := finished(t, table, context.Background())
	requireWaiting(t, table, got)
	table.Settle(sid, "a")
	requireWaiting(t, table, got)
	taken, _ := table.Offer(sid, "for b", "b")
	require.True(t, taken)
	requireNext(t, got, next{"for b", Opened})
	turn.Restart(true)
	turn.Over()
	_, outcome := turn.Next(context.Background(), false)
	assert.Equal(t, Settled, outcome)
}

// 引擎已经开起来的一轮不能丢：这一轮出错或被停止也照样交出来。
func TestNext_OpenedTurnIsHandedOverEvenAfterAStop(t *testing.T) {
	table := &Table[string]{}
	turn := table.Begin(sid)
	turn.Progress()
	taken, _ := table.Offer(sid, "already running")
	require.True(t, taken)
	turn.Over()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v, outcome := turn.Next(ctx, false)
	assert.Equal(t, next{"already running", Opened}, next{v, outcome})
}

func TestNext_ExpectedTurnIsWaitedForWithoutOwedMessages(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	turn := table.Begin(sid)
	turn.Over()
	go func() {
		for !table.Waiting(sid) {
			time.Sleep(time.Millisecond)
		}
		table.Offer(sid, "from another device")
	}()
	v, outcome := turn.Next(context.Background(), true)
	assert.Equal(t, next{"from another device", Opened}, next{v, outcome})
}

func TestOffer_TellsWhoeverRunsTheTurnWhatToDo(t *testing.T) {
	table := &Table[string]{}
	taken, done := table.Offer(sid, "x")
	assert.False(t, taken, "没有轮次占着会话")
	assert.Nil(t, done)

	turn := table.Begin(sid)
	taken, done = table.Offer(sid, "x")
	assert.False(t, taken, "这一轮还没收到任何内容：它可能正排在引擎里等这一轮跑完")
	assert.Nil(t, done)

	turn.Over()
	_, outcome := turn.Next(context.Background(), false)
	require.Equal(t, Settled, outcome)
	taken, done = table.Offer(sid, "x")
	assert.False(t, taken, "已经在收尾：等它放开会话")
	require.NotNil(t, done)
	turn.End()
	<-done
}

func TestYield(t *testing.T) {
	table := &Table[string]{}
	assert.False(t, table.Yield(context.Background(), sid), "没有轮次")
	turn := table.Begin(sid)
	turn.Progress()
	assert.False(t, table.Yield(context.Background(), sid), "还在跑")

	turn.Over()
	freed := make(chan bool, 1)
	go func() { freed <- table.Yield(context.Background(), sid) }()
	time.Sleep(5 * time.Millisecond)
	turn.End()
	assert.True(t, <-freed)

	turn = table.Begin(sid)
	turn.Over()
	go func() { freed <- table.Yield(context.Background(), sid) }()
	time.Sleep(5 * time.Millisecond)
	turn.Restart(false)
	assert.False(t, <-freed, "接着跑下一轮了：会话没有放开")
}

func TestOwed_KeepsArrivalOrderAndTexts(t *testing.T) {
	table := &Table[string]{}
	table.Accept(sid, Message{ID: "a", Text: "一"})
	table.Accept(sid, Message{ID: "b", Text: "二"})
	table.Accept(sid, Message{ID: "c", Text: "三"})
	assert.Equal(t, []string{"a", "b"}, table.Match(sid, "一\n\n二"))
	assert.Equal(t, []string{"b"}, table.Match(sid, "二"))
	assert.Empty(t, table.Match(sid, "没有这一条"))
	table.Settle(sid, "b")
	assert.Equal(t, []Message{{ID: "a", Text: "一"}, {ID: "c", Text: "三"}}, table.Owed(sid))
}

// Given 与引擎断了联系，不知道收下的消息后来怎样，
// Then 会话不再等它们，补齐时仍认得出是哪几条；有了下落就不再认。
func TestLose_StopsWaitingButStillRecognisesThem(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	table.Accept(sid, Message{ID: "a", Text: "一"})
	table.Accept(sid, Message{ID: "b", Text: "二"})
	table.Lose(sid)
	assert.Empty(t, table.Owed(sid))
	seat := table.Begin(sid)
	seat.Over()
	_, outcome := seat.Next(context.Background(), false)
	assert.Equal(t, Settled, outcome)
	seat.End()

	table.Accept(sid, Message{ID: "c", Text: "二"})
	assert.Equal(t, []string{"c"}, table.Match(sid, "二"), "还在等的先认")
	assert.Equal(t, []string{"a", "b"}, table.Match(sid, "一\n\n二"))
	table.Settle(sid, "a", "c")
	assert.Equal(t, []string{"b"}, table.Match(sid, "二"))
	table.Clear(sid)
	assert.Empty(t, table.Match(sid, "二"))
}

// Given 引擎已经说没有在跑的一轮、宿主还没收到那一轮的头，When 用户改成直接发送，
// Then 发送等那一轮放开，那一轮也不再等引擎。引擎不欠消息时照旧立刻拒绝。
func TestYield_WaitsForATurnTheEngineAlreadyFinished(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	turn := table.Begin(sid)
	table.EngineIdle(sid)
	assert.False(t, table.Yield(context.Background(), sid))

	table.Accept(sid, Message{ID: "a"})
	table.EngineIdle(sid)
	assert.True(t, table.Yielding(sid))
	freed := make(chan bool, 1)
	go func() { freed <- table.Yield(context.Background(), sid) }()
	select {
	case <-freed:
		t.Fatal("the session is still held")
	case <-time.After(5 * time.Millisecond):
	}
	turn.Over()
	_, outcome := turn.Next(context.Background(), false)
	assert.Equal(t, Yielded, outcome)
	turn.End()
	assert.True(t, <-freed)
	assert.Len(t, table.Owed(sid), 1)
}

// 没人取走的轮次在这一轮放开时交回，不能就此没人读。
func TestEnd_ReturnsTheTurnsNobodyTook(t *testing.T) {
	table := &Table[string]{}
	turn := table.Begin(sid)
	turn.Over()
	taken, _ := table.Offer(sid, "queued turn")
	require.True(t, taken)
	assert.Equal(t, []string{"queued turn"}, turn.End())
	assert.Empty(t, turn.End())
}

// 排着的一条不等了，后面的仍排在它前面那条之后；会话之间互不相干。
func TestInOrder_AnAbandonedPlaceKeepsTheOrder(t *testing.T) {
	table := &Table[string]{}
	leaveFirst, err := table.InOrder(context.Background(), sid)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = table.InOrder(ctx, sid)
	require.ErrorIs(t, err, context.Canceled)

	third := make(chan func(), 1)
	go func() {
		leave, err := table.InOrder(context.Background(), sid)
		assert.NoError(t, err)
		third <- leave
	}()
	leaveOther, err := table.InOrder(context.Background(), sid+1)
	require.NoError(t, err)
	leaveOther()
	select {
	case <-third:
		t.Fatal("overtook the message still being handed over")
	case <-time.After(50 * time.Millisecond):
	}
	leaveFirst()
	leaveFirst()
	select {
	case leave := <-third:
		leave()
	case <-time.After(2 * time.Second):
		t.Fatal("never got its turn")
	}
	assert.Empty(t, table.arrivals)
}
