package turnhandover

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

var (
	profile = agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
	}
	receipt = agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
	}
)

// queue 登记几条引擎已经收下的消息。
func queue(table *Table[string], msgs ...Message) {
	for _, m := range msgs {
		table.Accept(sid, m)
		table.Update(sid, m.ID, profile, "", receipt)
	}
}

func ids(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func requireQueue(t *testing.T, table *Table[string], queued, undelivered []string) {
	t.Helper()
	snap := table.Snapshot(sid)
	assert.Equal(t, queued, ids(snap.Queued), "排队中")
	assert.Equal(t, undelivered, ids(snap.Undelivered), "未发送")
}

func TestSnapshot_ShowsAMessageOnceTheEngineAcceptedIt(t *testing.T) {
	table := &Table[string]{}
	require.True(t, table.Accept(sid, Message{ID: "a"}))
	requireQueue(t, table, []string{}, []string{})
	table.Update(sid, "a", profile, "", receipt)
	requireQueue(t, table, []string{"a"}, []string{})

	assert.False(t, table.Accept(sid, Message{ID: "a", Text: "同一个编号"}), "编号不能重复")
	table.AbandonAll(sid)
	assert.False(t, table.Accept(sid, Message{ID: "a"}), "未发送的也占着编号")
	requireQueue(t, table, []string{}, []string{"a"})
}

func TestSnapshot_CarriesWhatTheInterfaceShows(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{
		ID: "a", Text: "看图",
		Blocks:         []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{}, &blocks.ImageBlock{}},
		Source:         Source{Device: "sha256:phone", Name: "手机"},
		SurfaceReplies: []agentruntime.SurfaceReply{{}},
	})
	raw, err := json.Marshal(table.Snapshot(sid))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.NotEmpty(t, got["hostRunId"])
	assert.Equal(t, []any{}, got["undelivered"], "空的是空数组，不是 null")
	entry := got["queued"].([]any)[0].(map[string]any)
	assert.Len(t, entry["surfaceReplies"], 1)
	delete(entry, "surfaceReplies")
	assert.Equal(t, map[string]any{
		"id": "a", "text": "看图", "imageCount": 2.0, "source": map[string]any{"device": "sha256:phone", "name": "手机"},
		"mode": "insert", "state": "waiting_step", "cancellable": true, "canSendNow": true,
		"canSwitchMode": false, "nowKeepsCommands": false, "imagesBlockInsert": true,
	}, entry)
}

// 哪些操作此刻可用由执行端说了算，规则与原来界面上的一致（agentre-ui steerDeliveryTraits）。
func TestDeliveryOf(t *testing.T) {
	const insert, after, now = agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow
	noInsert := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{after, now}}
	withImages := agentruntime.DeliveryProfile{Modes: profile.Modes, ImagesMidTurn: true, NowKeepsCommands: true}
	for name, tc := range map[string]struct {
		profile         agentruntime.DeliveryProfile
		requested, used agentruntime.DeliveryMode
		images, locked  bool
		canSwitch       bool
		imagesBlock     bool
	}{
		"插入成了":                 {profile: profile, requested: insert, used: insert, canSwitch: true},
		"没点名，按默认插入成了":          {profile: profile, used: insert, canSwitch: true},
		"点名完成后发送":              {profile: profile, requested: after, used: after, canSwitch: true},
		"当前轮收不了图片":             {profile: profile, requested: insert, used: after, images: true, imagesBlock: true},
		"当前轮收得了图片":             {profile: withImages, requested: insert, used: insert, images: true, canSwitch: true},
		"要插入却排到了轮末":            {profile: profile, requested: insert, used: after},
		"没点名，默认的插入排到了轮末":       {profile: profile, used: after},
		"引擎不能插入，不怪到图片头上":       {profile: noInsert, requested: after, used: after, images: true},
		"撤不回的不能切换":             {profile: profile, requested: insert, used: insert, locked: true},
		"会话的能力不知道，什么都不能切换":     {used: after},
		"只能插入的引擎没有另一种方式可以切换过去": {profile: agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{insert}}, used: insert},
	} {
		t.Run(name, func(t *testing.T) {
			got := deliveryOf(tc.profile, tc.requested, tc.images, agentruntime.SteerReceipt{
				Mode: tc.used, State: agentruntime.SteerAfterTurn, Cancellable: !tc.locked, CanSendNow: true,
			})
			assert.Equal(t, Delivery{
				Mode: tc.used, State: agentruntime.SteerAfterTurn, Cancellable: !tc.locked, CanSendNow: true,
				CanSwitchMode: tc.canSwitch, ImagesBlockInsert: tc.imagesBlock, NowKeepsCommands: tc.profile.NowKeepsCommands,
			}, got)
		})
	}
}

// 引擎不会自己开轮次的会话：排队消息看得见，但一轮结束时没有什么可等的。
func TestHostOpens_IsVisibleButNotWaitedFor(t *testing.T) {
	table := &Table[string]{}
	defer table.Watch(sid)()
	queue(table, Message{ID: "a", HostOpens: true})
	requireQueue(t, table, []string{"a"}, []string{})
	assert.Empty(t, table.Owed(sid))
	assert.True(t, table.Queued(sid))
	_, got := finished(t, table, context.Background())
	requireNext(t, got, next{outcome: Settled})
	requireQueue(t, table, []string{"a"}, []string{})
}

// 读走了、还没写进对话的一条仍看得见，只是什么都做不了；写进去之后连同附带信息交给宿主。
func TestSettle_KeepsAMessageVisibleUntilItsRowIsWritten(t *testing.T) {
	table := &Table[string]{}
	source := Source{Name: "手机"}
	queue(table, Message{ID: "a", Source: source})
	table.Settle(sid, "a")
	assert.Empty(t, table.Owed(sid), "不再等它们")
	snap := table.Snapshot(sid)
	require.Equal(t, []string{"a"}, ids(snap.Queued))
	assert.Equal(t, Delivery{Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent}, snap.Queued[0].Delivery)

	// 停止撞上读取：已经读走的不是没送到，迟到的回执也不能把它摆回可撤的样子。
	assert.Empty(t, table.AbandonAll(sid))
	table.Update(sid, "a", profile, "", receipt)
	assert.False(t, table.Snapshot(sid).Queued[0].Cancellable)

	found, ok := table.Find(sid, "a")
	require.True(t, ok)
	assert.Equal(t, source, found.Source)
	taken := table.Take(sid, "a")
	require.Len(t, taken, 1)
	assert.Equal(t, source, taken[0].Source)
	requireQueue(t, table, []string{}, []string{})
	assert.Empty(t, table.Take(sid, "a"), "只交一次")
	assert.Empty(t, table.sessions, "没有留下东西")
}

func TestAbandon(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "a", Text: "一"}, Message{ID: "b"}, Message{ID: "c", HostOpens: true})
	assert.Empty(t, table.Abandon(sid), "没有点名就什么都不转")
	left := table.Abandon(sid, "b")
	require.Len(t, left, 1)
	requireQueue(t, table, []string{"a", "c"}, []string{"b"})
	assert.Len(t, table.Owed(sid), 1)

	assert.Len(t, table.AbandonAll(sid), 2, "只数这一次转过去的")
	requireQueue(t, table, []string{}, []string{"b", "a", "c"})
	assert.Empty(t, table.AbandonAll(sid))
	entry := table.Snapshot(sid).Undelivered[1]
	assert.Equal(t, "一", entry.Text)
	assert.Equal(t, Delivery{Mode: agentruntime.DeliverInsert}, entry.Delivery, "排队时的操作不再可用")

	// 用户继续发新消息不影响它们；引擎后来说送达了、或它没收下时才移除。
	queue(table, Message{ID: "d"})
	table.Clear(sid)
	requireQueue(t, table, []string{}, []string{"b", "a", "c"})
	found, ok := table.Find(sid, "c")
	require.True(t, ok)
	assert.Equal(t, "c", found.ID)
	assert.Len(t, table.Take(sid, "b", "c"), 2)
	requireQueue(t, table, []string{}, []string{"a"})
	table.Forget(sid)
	requireQueue(t, table, []string{}, []string{})
	assert.Empty(t, table.sessions)
}

func TestNotWritten_OnlyWhatWasNotSentBecomesUndelivered(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "typed"}, Message{ID: "sent"}, Message{ID: "waiting"})
	table.NotWritten(sid, []agentruntime.ConsumedSteer{{QueuedID: "typed"}, {QueuedID: "sent", Note: "已送出，AI 可能没有读到"}})
	requireQueue(t, table, []string{"waiting"}, []string{"typed"})
}

// 断了联系不等于没送到：仍算排队中，不进未发送。
func TestLose_IsNotUndelivered(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "a"})
	table.Lose(sid)
	assert.Empty(t, table.AbandonAll(sid))
	requireQueue(t, table, []string{"a"}, []string{})
	assert.False(t, table.Queued(sid))
}

func TestObserve_GetsAFullSnapshotForEveryVisibleChange(t *testing.T) {
	table := &Table[string]{}
	type seen struct{ queued, undelivered []string }
	var got []seen
	var revisions []uint64
	table.Observe(func(id int64, snap Snapshot) {
		assert.Equal(t, sid, id)
		assert.Equal(t, hostRunID, snap.HostRunID)
		got = append(got, seen{ids(snap.Queued), ids(snap.Undelivered)})
		revisions = append(revisions, snap.Revision)
		assert.GreaterOrEqual(t, table.Snapshot(id).Revision, snap.Revision, "通知里可以回头查表")
	})
	seat := table.Begin(sid) // 界面看不见的变化不通知
	table.Accept(sid, Message{ID: "a"})
	table.Update(sid, "a", profile, "", receipt)
	queue(table, Message{ID: "b"})
	table.Update(sid, "b", profile, agentruntime.DeliverAfterTurn, receipt)
	table.Settle(sid, "a")
	table.Settle(sid, "a")
	table.Take(sid, "a")
	table.AbandonAll(sid)
	table.Forget(sid)
	table.Forget(sid)
	seat.End()
	none := []string{}
	assert.Equal(t, []seen{
		{[]string{"a"}, none}, {[]string{"a", "b"}, none}, {[]string{"a", "b"}, none}, {[]string{"a", "b"}, none},
		{[]string{"b"}, none}, {none, []string{"b"}}, {none, none},
	}, got)
	assert.True(t, slices.IsSorted(revisions))
	assert.Len(t, slices.Compact(revisions), len(got))
}

// 几处同时改动：通知的次序与变化一致，最后一份就是最终的样子；撤回与停止撞在一起时每条只有一个去处。
func TestObserve_ConcurrentChangesArriveInOrder(t *testing.T) {
	table := &Table[string]{}
	var mu sync.Mutex
	last := map[int64]Snapshot{}
	table.Observe(func(id int64, snap Snapshot) {
		mu.Lock()
		defer mu.Unlock()
		assert.Greater(t, snap.Revision, last[id].Revision)
		last[id] = snap
	})
	const n = 50
	var withdrawn, left int
	var wg sync.WaitGroup
	for i := range n {
		id := fmt.Sprint(i)
		wg.Go(func() {
			queue(table, Message{ID: id})
			taken := table.Take(sid, id)
			mu.Lock()
			defer mu.Unlock()
			withdrawn += len(taken)
		})
		wg.Go(func() {
			abandoned := table.AbandonAll(sid)
			mu.Lock()
			defer mu.Unlock()
			left += len(abandoned)
		})
	}
	wg.Wait()
	table.Forget(sid)
	assert.Equal(t, n, withdrawn, "每条都恰好被交出一次")
	assert.LessOrEqual(t, left, n)
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, last[sid].Queued)
	assert.Empty(t, last[sid].Undelivered)
	assert.Equal(t, table.Snapshot(sid).Revision, last[sid].Revision)
}

// Given 引擎在回执之前就读走了一条,When 回执到了,Then 总有一份不低于回执版本的快照说明它的去向:还没写进
// 对话的先列着、什么都做不了,写进去之后不再列出;编号之后不能再用。
func TestUpdate_TellsWhatBecameOfAMessageReadBeforeItsReceipt(t *testing.T) {
	reads := map[string]func(*Table[string]){
		"报告读走了": func(table *Table[string]) { table.Settle(sid, "a") },
		"开了下一轮": func(table *Table[string]) { table.Offer(sid, "turn", "a") },
	}
	for name, read := range reads {
		observed := func() (*Table[string], *[]Snapshot) {
			table, seen := &Table[string]{}, &[]Snapshot{}
			table.Observe(func(_ int64, snap Snapshot) { *seen = append(*seen, snap) })
			return table, seen
		}
		t.Run(name+",回执到时还没写进对话", func(t *testing.T) {
			table, seen := observed()
			table.Accept(sid, Message{ID: "a"})
			read(table)
			revision := table.Update(sid, "a", profile, "", receipt)
			require.Len(t, *seen, 1)
			assert.Equal(t, revision, (*seen)[0].Revision)
			require.Equal(t, []string{"a"}, ids((*seen)[0].Queued))
			assert.Equal(t, Delivery{Mode: agentruntime.DeliverInsert, State: agentruntime.SteerSent}, (*seen)[0].Queued[0].Delivery)
			table.Take(sid, "a")
			require.Len(t, *seen, 2)
			assert.Empty(t, (*seen)[1].Queued)
			assert.True(t, table.Used(sid, "a"))
		})
		t.Run(name+",回执到时已经写进对话", func(t *testing.T) {
			table, seen := observed()
			table.Accept(sid, Message{ID: "a"})
			read(table)
			table.Take(sid, "a")
			assert.Empty(t, *seen, "界面还不知道有这一条")
			revision := table.Update(sid, "a", profile, "", receipt)
			require.Len(t, *seen, 1)
			assert.Equal(t, revision, (*seen)[0].Revision)
			assert.Empty(t, (*seen)[0].Queued)
			assert.True(t, table.Used(sid, "a"))
		})
	}
}

// 回执报出的版本就是列出这一条的那一版:同时在变的别的会话不能让它错位。
func TestUpdate_ReturnsTheRevisionThatListsTheMessage(t *testing.T) {
	table := &Table[string]{}
	var mu sync.Mutex
	first := map[string]uint64{}
	table.Observe(func(_ int64, snap Snapshot) {
		mu.Lock()
		defer mu.Unlock()
		for _, id := range ids(snap.Queued) {
			if first[id] == 0 {
				first[id] = snap.Revision
			}
		}
	})
	got := make([]uint64, 50)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			id := fmt.Sprint(i)
			table.Accept(int64(i%3), Message{ID: id})
			got[i] = table.Update(int64(i%3), id, profile, "", receipt)
		})
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	for i, revision := range got {
		assert.Equal(t, first[fmt.Sprint(i)], revision)
	}
}

// 观察者出事不能让之后的通知都停下。
func TestObserve_SurvivesAPanickingObserver(t *testing.T) {
	table := &Table[string]{}
	calls := 0
	table.Observe(func(int64, Snapshot) {
		calls++
		if calls == 1 {
			panic("boom")
		}
	})
	assert.Panics(t, func() { queue(table, Message{ID: "a"}) })
	table.Forget(sid)
	assert.Equal(t, 2, calls)
}

// Given 停止时还排着几条,When 有的被读走、有的没送到,Then 等到都有了下落才交回没送到的条数,停止之后、收场
// 之前到的也算。迟迟没有下落时,到 ctx 作罢为止数得出多少算多少。
func TestTable_TrackFateCountsWhatWasNotDelivered(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "read"}, Message{ID: "lost"}, Message{ID: "last"})
	undelivered := table.TrackFate(sid)
	queue(table, Message{ID: "later"})
	counted := make(chan int, 1)
	go func() { counted <- undelivered(context.Background()) }()
	table.Settle(sid, "read")
	table.Abandon(sid, "lost", "later")
	select {
	case n := <-counted:
		t.Fatalf("还有一条没有下落就交回了 %d", n)
	case <-time.After(20 * time.Millisecond):
	}
	gaveUp, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Equal(t, 2, undelivered(gaveUp))

	table.Take(sid, "last")
	assert.Equal(t, 2, <-counted)
}

// Given 有人在消息变成「未发送」的当下就把它领走,Then 它仍算没送到,而且只算一次。
func TestTable_TrackFateCountsWhatWasClaimedAtOnce(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "before"})
	table.AbandonAll(sid)
	queue(table, Message{ID: "phone"}, Message{ID: "desk"}, Message{ID: "unsaved"})
	table.Observe(func(_ int64, snap Snapshot) {
		if len(snap.Undelivered) > 0 {
			table.TakeUndelivered(sid)
		}
	})
	undelivered := table.TrackFate(sid)
	table.Abandon(sid, "phone")
	table.Settle(sid, "unsaved")
	table.NotWritten(sid, []agentruntime.ConsumedSteer{{QueuedID: "unsaved"}})
	table.AbandonAll(sid)
	requireQueue(t, table, []string{}, []string{})
	assert.Equal(t, 3, undelivered(context.Background()), "停止之前就没送到的不算")
}

// Given 停止时排着的消息,When 用户撤回了它、引擎其实没收下它,或它随后写进了对话,Then 不算没送到,哪怕
// 收场已经先把它转成了「未发送」。
func TestTable_TrackFateSkipsWhatTurnedOutOtherwise(t *testing.T) {
	table := &Table[string]{}
	queue(table, Message{ID: "withdrawn"}, Message{ID: "refused"}, Message{ID: "lost"})
	undelivered := table.TrackFate(sid)
	table.Take(sid, "withdrawn")
	table.AbandonAll(sid)
	table.Take(sid, "refused")
	assert.Equal(t, 1, undelivered(context.Background()))
}

// Given 被停下的一轮还没放开会话,When 其间又收下一条、它也没送到,Then 等到放开才交回,把它算上;下一轮
// 收下的不算,也不等。
func TestTable_TrackFateCoversTheTurnUntilItEnds(t *testing.T) {
	table := &Table[string]{}
	turn := table.Begin(sid)
	queue(table, Message{ID: "queued"})
	undelivered := table.TrackFate(sid)
	table.AbandonAll(sid)
	counted := make(chan int, 1)
	go func() { counted <- undelivered(context.Background()) }()
	select {
	case n := <-counted:
		t.Fatalf("那一轮还没放开会话就交回了 %d", n)
	case <-time.After(20 * time.Millisecond):
	}
	queue(table, Message{ID: "late"})
	table.AbandonAll(sid)
	turn.End()
	assert.Equal(t, 2, <-counted)

	table.Begin(sid)
	queue(table, Message{ID: "next"}, Message{ID: "next waiting"})
	table.Abandon(sid, "next")
	assert.Equal(t, 2, undelivered(context.Background()))
}

// 什么都没排着时不等那一轮收场。
func TestTable_TrackFateDoesNotWaitWithNothingQueued(t *testing.T) {
	table := &Table[string]{}
	table.Begin(sid)
	assert.Zero(t, table.TrackFate(sid)(context.Background()))
}
