package turnhandover

import (
	"context"
	"slices"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/idgen"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// queue.go:界面看得见的那一份——排队中与未发送的消息。它与「等引擎开下一轮」是两回事：引擎不会
// 自己开轮次的会话也有排队消息，读走了、还没写进对话的也仍然看得见。

// OriginAgrctl 标明一条排队消息来自 agrctl。只用在队列里，见 Source.TranscriptOrigin。
const OriginAgrctl = "agrctl"

// Source 是一条消息从哪里来。零值 = 会话所在这台设备上的界面。
type Source struct {
	// Device / Name 是发来它的另一台设备（对端桌面、网页）。
	Device devicefp.Initiator `json:"device,omitempty"`
	Name   string             `json:"name,omitempty"`
	// Origin 是发来它的应用、插件或 agrctl。
	Origin *agentruntime.TurnOrigin `json:"origin,omitempty"`
}

// TranscriptOrigin 是写进对话的那份来源：agrctl 只在队列里标明，对话里不标。
func (s Source) TranscriptOrigin() *agentruntime.TurnOrigin {
	if s.Origin == nil || s.Origin.Kind == OriginAgrctl {
		return nil
	}
	return s.Origin
}

// Message 是一条交给引擎的消息，连同它送达时要用的附带信息。
type Message struct {
	ID   string
	Text string
	// Blocks 非空时是完整内容（文字与图片），同 agentruntime.SteerRequest.Blocks。
	Blocks         []blocks.ContentBlock
	Source         Source
	SurfaceReplies []agentruntime.SurfaceReply
	// EventOrigin 是插件事件的归属，不给界面看。
	EventOrigin *pluginevents.Origin
	// HostOpens：引擎不会为它自己另开一轮，由宿主在轮末取走补发。这样的不计入 Owed。
	HostOpens bool
	// Delivery 由 Update 填。
	Delivery Delivery
}

func (m Message) imageCount() (n int) {
	for _, b := range m.Blocks {
		switch b.(type) {
		case blocks.ImageBlock, *blocks.ImageBlock:
			n++
		}
	}
	return n
}

// Delivery 是一条排队消息怎么送、此刻能对它做什么。
type Delivery struct {
	Mode        agentruntime.DeliveryMode `json:"mode"`
	State       agentruntime.SteerState   `json:"state"`
	Cancellable bool                      `json:"cancellable"`
	CanSendNow  bool                      `json:"canSendNow"`
	// CanSwitchMode：能在「插入当前轮」与「完成后发送」之间切换。
	CanSwitchMode bool `json:"canSwitchMode"`
	// NowKeepsCommands：「立即」不会中止正在跑的命令。
	NowKeepsCommands bool `json:"nowKeepsCommands"`
	// ImagesBlockInsert：本来能插入，只因为带着图片、当前轮收不了，才改成完成后发送。
	ImagesBlockInsert bool `json:"imagesBlockInsert"`
}

// deliveryOf 把会话的能力与引擎的回执对成一条消息此刻的样子。requested 是点名的方式，空 = 没点名。
//
// 要插入却没插成的（/compact、排在它后面的、引擎正在压缩）此刻改回插入也只会再被排到轮末，所以
// 不给切换。
func deliveryOf(
	profile agentruntime.DeliveryProfile, requested agentruntime.DeliveryMode, hasImages bool, receipt agentruntime.SteerReceipt,
) Delivery {
	if requested == "" {
		requested = profile.Default()
	}
	canInsert := profile.Supports(agentruntime.DeliverInsert)
	imagesBlockInsert := canInsert && hasImages && !profile.ImagesMidTurn
	refused := requested == agentruntime.DeliverInsert && receipt.Mode != agentruntime.DeliverInsert
	return Delivery{
		Mode: receipt.Mode, State: receipt.State, Cancellable: receipt.Cancellable, CanSendNow: receipt.CanSendNow,
		CanSwitchMode: receipt.Cancellable && canInsert && profile.Supports(agentruntime.DeliverAfterTurn) &&
			!imagesBlockInsert && !refused,
		NowKeepsCommands:  profile.NowKeepsCommands,
		ImagesBlockInsert: imagesBlockInsert,
	}
}

// Entry 是界面看到的一条消息。图片只说张数。
type Entry struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	ImageCount int    `json:"imageCount"`
	Source     Source `json:"source"`
	Delivery
	SurfaceReplies []agentruntime.SurfaceReply `json:"surfaceReplies,omitempty"`
}

func entryOf(m Message) Entry {
	return Entry{
		ID: m.ID, Text: m.Text, ImageCount: m.imageCount(), Source: m.Source,
		Delivery: m.Delivery, SurfaceReplies: m.SurfaceReplies,
	}
}

// Snapshot 是一条会话此刻的全部排队中与未发送的消息，按收下的先后。
type Snapshot struct {
	// HostRunID 标明这是哪一个执行端进程的队列：进程重启后队列为空，编号也随之换新。
	HostRunID string `json:"hostRunId"`
	// Revision 在同一个 HostRunID 内只增不减，界面据此丢掉迟到的旧快照。
	Revision    uint64  `json:"revision"`
	Queued      []Entry `json:"queued"`
	Undelivered []Entry `json:"undelivered"`
}

var hostRunID = idgen.New()

// HostRunID 是这个进程的 Snapshot.HostRunID。
func HostRunID() string { return hostRunID }

type notification struct {
	sessionID int64
	snapshot  Snapshot
}

// item 是一条还没了结的消息。
type item struct {
	Message
	// accepted：引擎收下了（有了回执），界面从这时起看得见它。
	accepted bool
	// read：引擎读走了，只等宿主写进对话。
	read bool
	// lost 见 Table.Lose。
	lost bool
	fate *fate
}

// fate 是一条消息的下落,在有下落的当下记下,消息移出队列之后仍在,见 TrackFate。由 Table.mu 保护。
type fate struct {
	// open:还等着引擎读走。
	open bool
	// undelivered:进过「未发送」。此后被界面领走不改变它。
	undelivered bool
}

type span struct{ fates []*fate }

// waiting 报告这一条是否还等着引擎读走。
func (it *item) waiting() bool { return !it.read && !it.lost }

// owed 报告引擎是否还欠着为它开的一轮。
func (it *item) owed() bool { return it.waiting() && !it.HostOpens }

func (s *session[T]) find(id string) *item {
	if i := slices.IndexFunc(s.items, func(it *item) bool { return it.ID == id }); i >= 0 {
		return s.items[i]
	}
	return nil
}

// removeIf 移除并交回符合条件的几条；界面看得见的变了就记下来。
func (s *session[T]) removeIf(match func(*item) bool) (removed []Message) {
	s.items = slices.DeleteFunc(s.items, func(it *item) bool {
		if !match(it) {
			return false
		}
		removed = append(removed, it.Message)
		it.fate.open = false
		if it.accepted {
			s.done = append(s.done, it.ID)
		}
		s.dirty = s.dirty || it.accepted
		return true
	})
	return removed
}

func (s *session[T]) snapshot(revision uint64) Snapshot {
	snap := Snapshot{HostRunID: hostRunID, Revision: revision, Queued: []Entry{}, Undelivered: []Entry{}}
	for _, it := range s.items {
		if it.accepted {
			snap.Queued = append(snap.Queued, entryOf(it.Message))
		}
	}
	for _, it := range s.undelivered {
		snap.Undelivered = append(snap.Undelivered, entryOf(it.Message))
	}
	return snap
}

// Observe 登记一个观察者：看得见的队列每变一次就收到一份完整快照，次序与变化一致，一次一份。fn 在
// 引起变化的（或同时在变的另一个）goroutine 上调，可以回头调 Table。
func (t *Table[T]) Observe(fn func(sessionID int64, snapshot Snapshot)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observers = append(t.observers, fn)
}

// deliver 把攒着的通知按先后交给观察者；已经有人在交时由它一并交完。
func (t *Table[T]) deliver() {
	for {
		t.mu.Lock()
		if t.delivering || len(t.outbox) == 0 {
			t.mu.Unlock()
			return
		}
		next, observers := t.outbox[0], t.observers
		t.outbox, t.delivering = t.outbox[1:], true
		t.mu.Unlock()
		func() {
			// 观察者 panic 时也要让出来，否则此后谁都收不到通知。
			defer func() {
				t.mu.Lock()
				t.delivering = false
				t.mu.Unlock()
			}()
			for _, fn := range observers {
				fn(next.sessionID, next.snapshot)
			}
		}()
	}
}

// Snapshot 交回一条会话此刻的队列。
func (t *Table[T]) Snapshot(sessionID int64) (snap Snapshot) {
	t.locked(sessionID, func(s *session[T]) { snap = s.snapshot(t.revision) })
	return snap
}

// Update 记下引擎收下了一条消息（或改了它的送达方式）。requested 是用户点名的方式，空 = 没点名。
//
// 交回这一次改动之后的 revision，界面据它认出哪些快照已经算上了这一条。所以总会通知一份：回执到之前
// 就被读走的，界面从没见过它，要靠这一份知道不必再等。
func (t *Table[T]) Update(
	sessionID int64, id string, profile agentruntime.DeliveryProfile, requested agentruntime.DeliveryMode, receipt agentruntime.SteerReceipt,
) (revision uint64) {
	t.locked(sessionID, func(s *session[T]) {
		s.dirty, revision = true, t.revision+1
		it := s.find(id)
		switch {
		case it == nil:
			s.done = append(s.done, id)
		case !it.read:
			it.accepted = true
			it.Delivery = deliveryOf(profile, requested, it.imageCount() > 0, receipt)
		case !it.accepted:
			it.accepted = true
			it.Delivery = Delivery{Mode: receipt.Mode, State: agentruntime.SteerSent}
		}
	})
	return revision
}

// Find 交回一条还没了结的消息，排队中或未发送。
func (t *Table[T]) Find(sessionID int64, id string) (msg Message, ok bool) {
	t.locked(sessionID, func(s *session[T]) {
		if it := s.find(id); it != nil {
			msg, ok = it.Message, true
			return
		}
		if i := s.indexUndelivered(id); i >= 0 {
			msg, ok = s.undelivered[i].Message, true
		}
	})
	return msg, ok
}

func (s *session[T]) indexUndelivered(id string) int {
	return slices.IndexFunc(s.undelivered, func(it *item) bool { return it.ID == id })
}

// Take 移除已经了结的几条并交回它们：写进对话了、用户撤回了，或引擎没收下。已经转成「未发送」的几条也就
// 不算没送到；用户领走没送到的不是这样，见 TakeUndelivered。
func (t *Table[T]) Take(sessionID int64, ids ...string) (taken []Message) {
	if len(ids) == 0 {
		return nil
	}
	t.locked(sessionID, func(s *session[T]) {
		taken = s.removeIf(func(it *item) bool { return slices.Contains(ids, it.ID) })
		taken = append(taken, s.removeUndelivered(func(it *item) bool {
			settled := slices.Contains(ids, it.ID)
			it.fate.undelivered = it.fate.undelivered && !settled
			return settled
		})...)
		s.signal()
	})
	return taken
}

// removeUndelivered 移除并交回「未发送」里符合条件的几条。
func (s *session[T]) removeUndelivered(match func(*item) bool) (removed []Message) {
	s.undelivered = slices.DeleteFunc(s.undelivered, func(it *item) bool {
		if !match(it) {
			return false
		}
		removed, s.done, s.dirty = append(removed, it.Message), append(s.done, it.ID), true
		return true
	})
	return removed
}

// Abandon 把确知没有送到的几条转成「未发送」，交回这一次转过去的。
func (t *Table[T]) Abandon(sessionID int64, ids ...string) (left []Message) {
	return t.abandon(sessionID, func(it *item) bool { return slices.Contains(ids, it.ID) })
}

// AbandonAll 对所有还等着引擎读走的做同样的事。断了联系、不知道后来怎样的（Lose）不算没送到。
func (t *Table[T]) AbandonAll(sessionID int64) (left []Message) {
	return t.abandon(sessionID, (*item).waiting)
}

func (t *Table[T]) abandon(sessionID int64, match func(*item) bool) (left []Message) {
	t.locked(sessionID, func(s *session[T]) {
		left = s.removeIf(func(it *item) bool {
			if !match(it) {
				return false
			}
			it.fate.undelivered, s.dirty = true, true
			it.Delivery = Delivery{Mode: it.Delivery.Mode}
			s.undelivered = append(s.undelivered, it)
			return true
		})
		s.signal()
	})
	return left
}

// NotWritten 处置引擎读走了、宿主却写不进对话的几条:转成「未发送」,用户打的字还在。带注记的只移出
// 队列:它们已经送出,只是不知道 AI 读到没有,再给用户一份就会发两遍。
func (t *Table[T]) NotWritten(sessionID int64, steers []agentruntime.ConsumedSteer) {
	var lost, sent []string
	for _, st := range steers {
		if st.Note == "" {
			lost = append(lost, st.QueuedID)
		} else {
			sent = append(sent, st.QueuedID)
		}
	}
	t.Abandon(sessionID, lost...)
	t.Take(sessionID, sent...)
}

// TrackFate 在停止之前调。交回的函数在停止之后调,报出有几条因此没有送到:此刻排着的或已经交给引擎的,以及
// 那一轮收场之前又收下的,凡进了「未发送」的都算,哪怕已经被领走;此前就没送到的不算。
//
// 它等到这些都有了下落、那一轮也放开了会话,或 ctx 作罢;一条都没有时不等。
func (t *Table[T]) TrackFate(sessionID int64) (undelivered func(ctx context.Context) int) {
	var (
		queued  []*fate
		current *span
		before  int
		turn    *Turn[T]
	)
	t.locked(sessionID, func(s *session[T]) {
		for _, it := range s.items {
			queued = append(queued, it.fate)
		}
		current, before, turn = s.span, len(s.span.fates), s.turn
	})
	return func(ctx context.Context) (n int) {
		for {
			var changed chan struct{}
			t.locked(sessionID, func(s *session[T]) {
				fates := slices.Concat(queued, current.fates[before:])
				n = 0
				for _, f := range fates {
					if f.undelivered {
						n++
					}
				}
				if slices.ContainsFunc(fates, func(f *fate) bool { return f.open }) ||
					(len(fates) > 0 && turn != nil && !turn.ended) {
					changed = s.changed
				}
			})
			if changed == nil {
				return n
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return n
			}
		}
	}
}

// Queued 报告有没有消息还等着引擎读走，不论由谁开下一轮。
func (t *Table[T]) Queued(sessionID int64) (queued bool) {
	t.locked(sessionID, func(s *session[T]) { queued = s.queued() })
	return queued
}

func (s *session[T]) queued() bool { return slices.ContainsFunc(s.items, (*item).waiting) }

// Forget 用在会话被删除时：排队中和未发送的一并清掉。
func (t *Table[T]) Forget(sessionID int64) {
	t.locked(sessionID, func(s *session[T]) {
		s.removeIf(func(*item) bool { return true })
		s.dirty = s.dirty || len(s.undelivered) > 0
		s.undelivered = nil
		s.signal()
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.claims, sessionID)
	delete(t.finished, sessionID)
}
