// Package queuetest 是「排队消息以执行端为准」的公共行为测试(规格 2026-12-24-shared-message-queue):
// 每个持有 turnhandover.Table 的执行端用自己的引擎替身各跑一遍,guard_test.go 保证没有漏跑的。
package queuetest

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

// Kind 是一条消息的来源种类。
type Kind string

const (
	// KindLocal 是执行端自己的界面;没有自己界面的执行端不列。
	KindLocal  Kind = "local"
	KindDevice Kind = "device"
	KindApp    Kind = "app"
	KindPlugin Kind = "plugin"
	KindAgrctl Kind = "agrctl"
)

// Sender 是一种发来消息的途径。
type Sender struct {
	Kind Kind
	// Send 给正在跑的一轮插一句话,交回它的编号。
	Send func(t *testing.T, text string) (id string)
	// Want 是队列里应当标明的来源。
	Want turnhandover.Source
}

// ClaimRequest 是一次领取。
type ClaimRequest struct {
	ClaimID string
	// Scope 是 "queued" 或 "undelivered"。
	Scope   string
	IDs     []string
	Discard bool
}

// Claimed 是领到的一条消息。
type Claimed struct {
	ID     string
	Text   string
	Images [][]byte
}

// Fixture 是一个执行端:一条会话正有一轮在跑,引擎收下的插话都扣着,由它不会自己另开一轮。
type Fixture interface {
	// Senders 列出这个执行端收插话的每条途径,除 KindLocal 外每种都要有。
	Senders() []Sender
	// ChangeMode 把一条排队消息改成完成后发送。
	ChangeMode(t *testing.T, id string)
	// SendImage 给正在跑的一轮插一句带一张 png 图的话,交回它的编号。
	SendImage(t *testing.T, text string, png []byte) (id string)
	// SendRead 给正在跑的一轮插一句话,引擎在交出回执之前就报告读走了它;交回编号与应答里的队列版本。
	SendRead(t *testing.T, text string) (id string, revision uint64)
	// Claim 从执行端领走消息。会被多个 goroutine 同时调。
	Claim(req ClaimRequest) ([]Claimed, error)
	// EngineTook 让引擎读走一条,但报告还没到宿主。
	EngineTook(t *testing.T, id string)
	// AlreadyRead 报告领取的错误是否在说「已被 AI 取走」。
	AlreadyRead(err error) bool
	// Withdraw 撤回一条排队消息。
	Withdraw(t *testing.T, id string)
	// Stop 用户停止这一轮,返回时已经收场。
	Stop(t *testing.T)
	// StopCounted 经报出条数的那条途径停止这一轮,交回报出的条数。
	StopCounted(t *testing.T) (undelivered int)
	// Fail 让这一轮出错收场,返回时已经收场。出错前引擎先报告 read 那几条(带 Note 即已送出、撤不回)。
	Fail(t *testing.T, read ...agentruntime.ConsumedSteer)
	// NextTurn 在收场之后起新的一轮。
	NextTurn(t *testing.T)
	// Delete 删除会话。
	Delete(t *testing.T)
	// Load 交回一个此刻才打开这条会话的界面看到的队列。
	Load(t *testing.T) turnhandover.Snapshot
}

// ReportRead 让引擎替身报告读走了一条,等宿主记下之后才返回;回执在这之后交出。
func ReportRead(events chan agentruntime.Event, read agentruntime.ConsumedSteer) {
	events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{read}}
	events <- agentruntime.TextDelta{Text: "answer to " + read.QueuedID} // 宿主取走它时,上一条已经处理完
	for len(events) > 0 {
		time.Sleep(time.Millisecond)
	}
}

// Recorder 按先后记下一个界面收到的每一份队列。
type Recorder struct {
	mu      sync.Mutex
	seen    []turnhandover.Snapshot
	changed chan struct{}
	// react 非 nil 时每收到一份就调一次,不能阻塞。
	react func(turnhandover.Snapshot)
}

// NewRecorder 造一份空的。
func NewRecorder() *Recorder { return &Recorder{changed: make(chan struct{})} }

// Observe 记下一份;不阻塞。
func (r *Recorder) Observe(snap turnhandover.Snapshot) {
	r.mu.Lock()
	r.seen = append(r.seen, snap)
	close(r.changed)
	r.changed = make(chan struct{})
	react := r.react
	r.mu.Unlock()
	if react != nil {
		react(snap)
	}
}

func (r *Recorder) onQueue(react func(turnhandover.Snapshot)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.react = react
}

func (r *Recorder) history() []turnhandover.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// Await 等到最近一份恰好是 queued 与 undelivered,交回它。
func (r *Recorder) Await(t *testing.T, queued, undelivered []string) turnhandover.Snapshot {
	t.Helper()
	return r.awaitFunc(t, fmt.Sprintf("queued %v undelivered %v", queued, undelivered), func(last turnhandover.Snapshot) bool {
		return slices.Equal(ids(last.Queued), queued) && slices.Equal(ids(last.Undelivered), undelivered)
	})
}

func (r *Recorder) awaitFunc(t *testing.T, want string, ok func(turnhandover.Snapshot) bool) turnhandover.Snapshot {
	t.Helper()
	// 只是失败时的兜底:机器再忙,事件也该在这之前到。
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		var last turnhandover.Snapshot
		if len(r.seen) > 0 {
			last = r.seen[len(r.seen)-1]
		}
		changed := r.changed
		r.mu.Unlock()
		if ok(last) {
			return last
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("want %s, last queued %+v undelivered %+v", want, last.Queued, last.Undelivered)
		}
	}
}

func ids(entries []turnhandover.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

// sources 是每一条标明的来源,按编号。
func sources(snap turnhandover.Snapshot) map[string]turnhandover.Source {
	out := map[string]turnhandover.Source{}
	for _, e := range slices.Concat(snap.Queued, snap.Undelivered) {
		out[e.ID] = e.Source
	}
	return out
}

// run 是一个子用例:一个执行端和它界面上收到的队列。
type run struct {
	Fixture
	rec  *Recorder
	want map[string]turnhandover.Source
	ids  []string
}

// sendAll 每种途径各发一条,每发一条界面都收到一份完整的、更新的队列。
func (r *run) sendAll(t *testing.T) {
	t.Helper()
	var revision uint64
	for _, sender := range r.Senders() {
		id := sender.Send(t, "来自 "+string(sender.Kind))
		r.ids, r.want[id] = append(r.ids, id), sender.Want
		snap := r.rec.Await(t, r.ids, []string{})
		assert.Greater(t, snap.Revision, revision)
		revision = snap.Revision
		require.Equal(t, r.want, sources(snap), "加上 %s 之后", sender.Kind)
	}
}

// send 经第一条途径发一条。
func (r *run) send(t *testing.T, text string) string {
	t.Helper()
	sender := r.Senders()[0]
	id := sender.Send(t, text)
	r.want[id] = sender.Want
	return id
}

// Run 对一个执行端跑完整套约定。newFixture 要把界面收到的每一份队列交给 rec。
func Run(t *testing.T, newFixture func(t *testing.T, rec *Recorder) Fixture) {
	t.Helper()
	scenario := func(name string, fn func(t *testing.T, r *run)) {
		t.Run(name, func(t *testing.T) {
			rec := NewRecorder()
			fn(t, &run{Fixture: newFixture(t, rec), rec: rec, want: map[string]turnhandover.Source{}})
			checkHistory(t, rec.history())
		})
	}

	scenario("每条途径都测到了", func(t *testing.T, r *run) {
		senders := r.Senders()
		kinds := make([]Kind, 0, len(senders))
		for _, sender := range senders {
			kinds = append(kinds, sender.Kind)
		}
		assert.Subset(t, kinds, []Kind{KindDevice, KindApp, KindPlugin, KindAgrctl})
	})

	scenario("每种来源都在快照里，改方式与撤回后仍是完整的一份", func(t *testing.T, r *run) {
		r.sendAll(t)
		before := r.rec.Await(t, r.ids, []string{})

		r.ChangeMode(t, r.ids[0])
		changed := r.rec.awaitFunc(t, "改成完成后发送", func(last turnhandover.Snapshot) bool {
			return slices.Equal(ids(last.Queued), r.ids) && last.Queued[0].Mode == agentruntime.DeliverAfterTurn
		})
		assert.Greater(t, changed.Revision, before.Revision)
		assert.Equal(t, r.want, sources(changed), "改送达方式不改变来源")

		gone := r.ids[1]
		r.Withdraw(t, gone)
		left := slices.Delete(slices.Clone(r.ids), 1, 2)
		after := r.rec.Await(t, left, []string{})
		assert.Greater(t, after.Revision, changed.Revision)

		r.Stop(t)
		r.rec.Await(t, []string{}, left)
		for _, snap := range r.rec.history() {
			assert.NotContains(t, ids(snap.Undelivered), gone, "撤回的从不算没送到")
		}
	})

	for name, end := range map[string]func(t *testing.T, f Fixture){
		"停止": func(t *testing.T, f Fixture) { f.Stop(t) },
		"出错": func(t *testing.T, f Fixture) { f.Fail(t) },
	} {
		scenario(name+"后不论来源都进未发送，之后的消息不影响它们", func(t *testing.T, r *run) {
			r.sendAll(t)
			end(t, r.Fixture)
			snap := r.rec.Await(t, []string{}, r.ids)
			assert.Equal(t, r.want, sources(snap))
			for _, e := range snap.Undelivered {
				assert.False(t, e.Cancellable, "引擎里已经没有它了")
			}

			r.NextTurn(t)
			next := r.send(t, "新的一条")
			r.rec.Await(t, []string{next}, r.ids)
		})
	}

	scenario("停止报出没送到的条数，马上被领走的也算", func(t *testing.T, r *run) {
		earlier := r.send(t, "上一轮就没送到的")
		r.rec.Await(t, []string{earlier}, []string{})
		r.Stop(t)
		r.rec.Await(t, []string{}, []string{earlier})
		r.NextTurn(t)
		first, gone, last := r.send(t, "第一条"), r.send(t, "撤回的"), r.send(t, "最后一条")
		r.rec.Await(t, []string{first, gone, last}, []string{earlier})
		r.Withdraw(t, gone)
		r.rec.Await(t, []string{first, last}, []string{earlier})

		// 手机上的界面就是这样:自己的消息一变成「未发送」就收回输入框。
		var claims atomic.Int64
		r.rec.onQueue(func(snap turnhandover.Snapshot) {
			if len(snap.Undelivered) == 0 {
				return
			}
			id := fmt.Sprintf("at-once-%d", claims.Add(1))
			go func() { _, _ = r.Claim(ClaimRequest{ClaimID: id, Scope: turnhandover.ScopeUndelivered}) }()
		})
		assert.Equal(t, 2, r.StopCounted(t))
		r.rec.Await(t, []string{}, []string{})
	})

	scenario("读走的与已送出带注记的不算没送到", func(t *testing.T, r *run) {
		noted, read, held := r.send(t, "已送出"), r.send(t, "读走了"), r.send(t, "还排着")
		r.rec.Await(t, []string{noted, read, held}, []string{})
		r.Fail(t,
			agentruntime.ConsumedSteer{QueuedID: noted, Text: "已送出", Note: agentruntime.SteerNoteSentBeforeStop},
			agentruntime.ConsumedSteer{QueuedID: read, Text: "读走了"},
		)
		r.rec.Await(t, []string{}, []string{held})
		for _, snap := range r.rec.history() {
			assert.NotContains(t, ids(snap.Undelivered), noted)
			assert.NotContains(t, ids(snap.Undelivered), read)
		}
	})

	scenario("回执之前就被读走的，界面也得到一份说明它不再排着的队列", func(t *testing.T, r *run) {
		id, revision := r.SendRead(t, "读得快")
		require.NotZero(t, revision)
		r.Fail(t) // 对话里的那一行最迟在收场时写下
		r.rec.awaitFunc(t, "应答之后的一份，不列着它", func(last turnhandover.Snapshot) bool {
			return last.Revision >= revision && !slices.Contains(ids(last.Queued), id)
		})
		for _, snap := range r.rec.history() {
			assert.NotContains(t, ids(snap.Undelivered), id)
		}
	})

	claimScenarios(scenario)

	scenario("后来打开的界面拿到此刻的队列", func(t *testing.T, r *run) {
		left := r.send(t, "没送到的")
		r.rec.Await(t, []string{left}, []string{})
		r.Stop(t)
		r.rec.Await(t, []string{}, []string{left})
		r.NextTurn(t)
		queued := r.send(t, "排着的")
		current := r.rec.Await(t, []string{queued}, []string{left})

		got := r.Load(t)
		assert.Equal(t, current.HostRunID, got.HostRunID)
		assert.Equal(t, current.Revision, got.Revision)
		assert.Equal(t, []string{queued}, ids(got.Queued))
		assert.Equal(t, []string{left}, ids(got.Undelivered))
		assert.Equal(t, r.want, sources(got))
	})

	scenario("删除会话后排队中与未发送的都清掉", func(t *testing.T, r *run) {
		left := r.send(t, "没送到的")
		r.rec.Await(t, []string{left}, []string{})
		r.Stop(t)
		r.rec.Await(t, []string{}, []string{left})
		r.NextTurn(t)
		queued := r.send(t, "排着的")
		r.rec.Await(t, []string{queued}, []string{left})

		r.Delete(t)
		r.rec.Await(t, []string{}, []string{})
	})
}

// claim 领取并要求成功。
func (r *run) claim(t *testing.T, req ClaimRequest) []Claimed {
	t.Helper()
	got, err := r.Claim(req)
	require.NoError(t, err)
	return got
}

func claimedIDs(msgs []Claimed) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.ID)
	}
	return out
}

// race 两处同时领取同一批,交回各自领到的。
func (r *run) race(t *testing.T, scope string) (first, second []Claimed) {
	t.Helper()
	var (
		wg      sync.WaitGroup
		results [2][]Claimed
		errs    [2]error
	)
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = r.Claim(ClaimRequest{ClaimID: fmt.Sprintf("race-%s-%d", scope, i), Scope: scope})
		}()
	}
	close(start)
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	return results[0], results[1]
}

// claimScenarios 是领取(撤回、恢复、丢弃)的约定。
func claimScenarios(scenario func(string, func(*testing.T, *run))) {
	long := strings.Repeat("很长的话", 4<<10)
	image := []byte("PNG-BYTES")

	// sendThree 发三条:一条普通、一条长文带图、一条普通。
	sendThree := func(t *testing.T, r *run) []string {
		t.Helper()
		a := r.send(t, "第一条")
		b := r.SendImage(t, long, image)
		c := r.send(t, "第三条")
		r.rec.Await(t, []string{a, b, c}, []string{})
		return []string{a, b, c}
	}
	full := func(t *testing.T, got []Claimed, sent []string) {
		t.Helper()
		require.Equal(t, sent, claimedIDs(got), "按收下的先后")
		assert.Equal(t, "第一条", got[0].Text)
		assert.Equal(t, long, got[1].Text, "完整正文")
		assert.Equal(t, [][]byte{image}, got[1].Images, "原图")
		assert.Empty(t, got[0].Images)
	}

	for _, scope := range []string{"queued", "undelivered"} {
		// prepare 让三条处在 scope 里,交回它们。
		prepare := func(t *testing.T, r *run) []string {
			t.Helper()
			sent := sendThree(t, r)
			if scope == "undelivered" {
				r.Stop(t)
				r.rec.Await(t, []string{}, sent)
			}
			return sent
		}

		scenario("领取"+scope+"得到完整内容,重试拿到同一份", func(t *testing.T, r *run) {
			sent := prepare(t, r)
			req := ClaimRequest{ClaimID: "c1", Scope: scope}
			full(t, r.claim(t, req), sent)
			r.rec.Await(t, []string{}, []string{})

			if scope == "undelivered" {
				r.NextTurn(t)
			}
			later := r.send(t, "后来的")
			r.rec.Await(t, []string{later}, []string{})
			full(t, r.claim(t, req), sent)
			r.rec.Await(t, []string{later}, []string{})
		})

		scenario("两处同时领取"+scope+"只有一处得到", func(t *testing.T, r *run) {
			sent := prepare(t, r)
			first, second := r.race(t, scope)
			got := append(append([]Claimed{}, first...), second...)
			assert.ElementsMatch(t, sent, claimedIDs(got), "每一条恰好一处得到")
			assert.True(t, len(first) == 0 || len(second) == 0, "一次领取一起拿走: %v %v", claimedIDs(first), claimedIDs(second))
			r.rec.Await(t, []string{}, []string{})
		})

		scenario("丢弃"+scope+"不交回内容", func(t *testing.T, r *run) {
			sent := prepare(t, r)
			req := ClaimRequest{ClaimID: "d1", Scope: scope, IDs: sent[:2], Discard: true}
			assert.Empty(t, r.claim(t, req))
			assert.Empty(t, r.claim(t, req), "重试也不交回")
			left := sent[2:]
			if scope == "undelivered" {
				r.rec.Await(t, []string{}, left)
				return
			}
			r.rec.Await(t, left, []string{})
			r.Stop(t)
			r.rec.Await(t, []string{}, left)
		})
	}

	scenario("领走的排队消息之后不会再送达,也不算没送到", func(t *testing.T, r *run) {
		sent := sendThree(t, r)
		assert.Equal(t, sent[1:2], claimedIDs(r.claim(t, ClaimRequest{ClaimID: "c1", Scope: "queued", IDs: sent[1:2]})))
		rest := []string{sent[0], sent[2]}
		r.rec.Await(t, rest, []string{})
		r.Stop(t)
		r.rec.Await(t, []string{}, rest)
	})

	scenario("引擎已经取走的领不到", func(t *testing.T, r *run) {
		taken, kept := r.send(t, "读走了"), r.send(t, "还排着")
		r.rec.Await(t, []string{taken, kept}, []string{})
		r.EngineTook(t, taken)

		got, err := r.Claim(ClaimRequest{ClaimID: "c1", Scope: "queued", IDs: []string{taken}})
		require.Error(t, err)
		assert.True(t, r.AlreadyRead(err), "want already read, got %v", err)
		assert.Empty(t, got)

		assert.Equal(t, []string{kept}, claimedIDs(r.claim(t, ClaimRequest{ClaimID: "c2", Scope: "queued"})), "撤得回的照常交出")
		r.rec.Await(t, []string{taken}, []string{})
	})
}

// checkHistory:版本号在同一个进程里只增不减,版本号相同的两份一字不差。
func checkHistory(t *testing.T, history []turnhandover.Snapshot) {
	t.Helper()
	for i := 1; i < len(history); i++ {
		prev, next := history[i-1], history[i]
		assert.Equal(t, prev.HostRunID, next.HostRunID)
		assert.NotEmpty(t, next.HostRunID)
		assert.GreaterOrEqual(t, next.Revision, prev.Revision)
		if next.Revision == prev.Revision {
			assert.True(t, reflect.DeepEqual(prev, next), "同一个版本号的两份不同: %+v / %+v", prev, next)
		}
	}
}
