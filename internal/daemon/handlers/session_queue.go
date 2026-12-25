package handlers

import (
	"context"
	"reflect"
	"slices"
	"sync"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// SessionQueue 是这台 agentred 上每条会话排队中与未发送的消息(规格 2026-12-24-shared-message-queue),
// 连同占着会话的那一轮(见 queued_turn.go),只在内存里。
//
// 它必须 Daemon 级(与 SessionWork 同一个理由):收下插话的、跑着那一轮的、来停止的不一定是同一条
// 连接,清单又由另一族 handler 回答。变化时把完整的一份推给打开着会话的对端;通知没有 seq、不补发,
// 由 SendCurrent 在接管时重发。
type SessionQueue struct {
	// table 以 runtimeSessionID 为键。
	table     turnhandover.Table[*queuedHandover]
	notifyFor func(peerFingerprint devicefp.Initiator) NotifierPort

	mu    sync.Mutex
	feeds map[int64]*queueFeed
}

// queueFeed 是一条会话的推送。建了就不删(很小),理由同 sessionWork。
type queueFeed struct {
	conversationID string
	// 以下由 SessionQueue.mu 保护。changed 是最近一次变化的 revision。
	peer    devicefp.Initiator
	changed uint64

	// pushMu 让「读当前值 + 推」成为一步,对端收到的次序与变化的次序一致。sent 由它保护。
	pushMu sync.Mutex
	sent   turnhandover.Snapshot
}

// NewSessionQueue 建一份;notifyFor 解析推送目标,nil = 只记不推。
func NewSessionQueue(notifyFor func(peerFingerprint devicefp.Initiator) NotifierPort) *SessionQueue {
	q := &SessionQueue{notifyFor: notifyFor, feeds: map[int64]*queueFeed{}}
	q.table.Observe(q.changed)
	return q
}

// bind 记下会话归哪个对端,推送据此找到打开着它的连接。
func (q *SessionQueue) bind(peer devicefp.Initiator, conversationID string) *queueFeed {
	q.mu.Lock()
	defer q.mu.Unlock()
	f := q.feedLocked(peer, conversationID)
	f.peer = peer
	return f
}

// bindIfUnknown 同 bind,已经知道归谁时不改:插话的请求可以不点名归属,那时解析出来的是调用方自己。
func (q *SessionQueue) bindIfUnknown(peer devicefp.Initiator, conversationID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.feedLocked(peer, conversationID)
}

func (q *SessionQueue) feedLocked(peer devicefp.Initiator, conversationID string) *queueFeed {
	rid := runtimeSessionID(conversationID)
	f := q.feeds[rid]
	if f == nil {
		f = &queueFeed{conversationID: conversationID, peer: peer}
		q.feeds[rid] = f
	}
	return f
}

func (q *SessionQueue) feedOf(rid int64) *queueFeed {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.feeds[rid]
}

// ownerOf 交回 rid 这条会话归哪个对端;从没记过归属的会话没有排过消息。
func (q *SessionQueue) ownerOf(rid int64) (devicefp.Initiator, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	f := q.feeds[rid]
	if f == nil {
		return "", false
	}
	return f.peer, true
}

// conversationOf 交回 rid 是哪条对话,给日志用。
func (q *SessionQueue) conversationOf(rid int64) string {
	if f := q.feedOf(rid); f != nil {
		return f.conversationID
	}
	return ""
}

// changed 收下 table 的每一次变化。推送可能等在网络上,而调用方是读引擎输出的 goroutine,所以另起
// 协程推;要赶在某一帧之前推出去的,用 flush。
func (q *SessionQueue) changed(rid int64, snapshot turnhandover.Snapshot) {
	q.mu.Lock()
	f := q.feeds[rid]
	if f != nil {
		f.changed = max(f.changed, snapshot.Revision)
	}
	q.mu.Unlock()
	if f != nil {
		go q.push(rid, f, false)
	}
}

// flush 在返回之前把还没推的变化推出去。每一轮的终态帧之前调它:对端收到终态时已经看得到哪些没有
// 送到。
func (q *SessionQueue) flush(rid int64) {
	if f := q.feedOf(rid); f != nil {
		q.push(rid, f, false)
	}
}

// SendCurrent 把当前的队列推给刚接管这条会话的对端,空的也推:断线期间的变化不补发,这是纠正它手里
// 旧值的唯一机会。
func (q *SessionQueue) SendCurrent(peer devicefp.Initiator, conversationID string) {
	q.push(runtimeSessionID(conversationID), q.bind(peer, conversationID), true)
}

// push 推当前的完整一份;除非 always,没有变化就不推。推送失败不重试:对端重新接管时会重发。
//
// 看 changed 也看内容:变化的通知可能还在别的 goroutine 手里、没到 changed,flush 不能因此漏推。
func (q *SessionQueue) push(rid int64, f *queueFeed, always bool) {
	f.pushMu.Lock()
	defer f.pushMu.Unlock()
	now := q.table.Snapshot(rid)
	q.mu.Lock()
	peer, changed := f.peer, f.changed > f.sent.Revision
	q.mu.Unlock()
	if !always && !changed && sameEntries(now.Queued, f.sent.Queued) && sameEntries(now.Undelivered, f.sent.Undelivered) {
		return
	}
	f.sent = now
	newSessionEmitter(context.Background(), q.notifyFor, f.conversationID, peer).
		emit(wire.NotifyMessageQueue, protowire.MessageQueueFrameOf(f.conversationID, now))
}

func sameEntries(a, b []turnhandover.Entry) bool {
	return slices.EqualFunc(a, b, func(x, y turnhandover.Entry) bool { return reflect.DeepEqual(x, y) })
}

// Count 是一条会话排队中与未发送的消息合计几条。nil 接收者 = 没接这张表。
func (q *SessionQueue) Count(conversationID string) int {
	if q == nil {
		return 0
	}
	snap := q.table.Snapshot(runtimeSessionID(conversationID))
	return len(snap.Queued) + len(snap.Undelivered)
}

// Forget 用在会话被删除时:排队中与未发送的一并清掉。
func (q *SessionQueue) Forget(conversationID string) {
	if q != nil {
		q.table.Forget(runtimeSessionID(conversationID))
	}
}

// steerSource 是一条插话的提交方。转交它的一方写明了设备、应用或插件就照写明的(与 runtime.run 的
// userSourceFor 同一口径),没写就是调用连接自己的对端 —— 他端接管别人的会话时,提交方不等于会话的
// 发起方。个人 token 只能以自己的身份提交,只有「来自 agrctl」照实标:它不写进对话。
func steerSource(ctx context.Context, params wire.SteerParams) turnhandover.Source {
	source := turnhandover.Source{Device: peerFingerprint(ctx), Name: peerName(ctx)}
	if _, personal := auth.IsPersonalToken(ctx); personal {
		if params.Origin != nil && params.Origin.Kind == turnhandover.OriginAgrctl {
			source.Origin = &agentruntime.TurnOrigin{Kind: turnhandover.OriginAgrctl}
		}
		return source
	}
	source.Origin = params.Origin
	switch {
	case params.SourceDevice != "":
		source.Device, source.Name = params.SourceDevice, params.SourceDeviceName
	case source.Name == "":
		source.Name = params.SourceDeviceName
	}
	return source
}

// stamped 给引擎交回的插话盖上提交方与它回答的界面内容(R17)。交回新的切片,不改引擎那一份。
func (q *SessionQueue) stamped(rid int64, steers []agentruntime.ConsumedSteer) []agentruntime.ConsumedSteer {
	out := slices.Clone(steers)
	for i := range out {
		msg, ok := q.table.Find(rid, out[i].QueuedID)
		if !ok {
			continue
		}
		if msg.Source.Device != "" || msg.Source.Name != "" {
			out[i].SourcePeer, out[i].SourceName = msg.Source.Device, msg.Source.Name
		}
		if len(msg.SurfaceReplies) > 0 {
			out[i].SurfaceReplies = msg.SurfaceReplies
		}
	}
	return out
}

// prompt 同 steersPrompt,并带上它们写进对话时要标的应用或插件(取第一条有的)。
func (q *SessionQueue) prompt(rid int64, steers []agentruntime.ConsumedSteer) (string, []blocks.ContentBlock, transcript.UserSource) {
	text, content, source := steersPrompt(steers)
	for _, row := range q.rows(rid, steers) {
		if source.Origin = row.Origin; source.Origin != nil {
			break
		}
	}
	return text, content, source
}

// rows 给几条要写进对话的插话补上应用或插件来源。
func (q *SessionQueue) rows(rid int64, steers []agentruntime.ConsumedSteer) []SteerRow {
	out := make([]SteerRow, 0, len(steers))
	for _, st := range steers {
		row := SteerRow{ConsumedSteer: st}
		if q != nil {
			msg, _ := q.table.Find(rid, st.QueuedID)
			row.Origin = msg.Source.TranscriptOrigin()
		}
		out = append(out, row)
	}
	return out
}

// taken 把已经写进对话的几条移出队列;写不进去、不会再写的也一样:引擎读走了它们,不能一直排着。
func (q *SessionQueue) taken(rid int64, steers []agentruntime.ConsumedSteer) {
	q.table.Take(rid, steerIDs(steers)...)
}
