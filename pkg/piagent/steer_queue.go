package piagent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// SteerMessage 是交给 Pi 排队的一条消息。
type SteerMessage struct {
	// ID 是调用方的编号。Pi 不认它：Stream 按帧的先后对出是哪一条，写进
	// Event.QueuedID 与 QueuedMessage.ID。
	ID     string
	Text   string
	Images []Image
	// FollowUp：等 Pi 没有别的事可做时才发，而不是插进下一步。
	FollowUp bool
}

// QueuedMessage 是 Pi 确认已从队列里移除的一条。ID 为空表示不是经 Stream.Steer 排进去的
// （Pi 扩展发的），此时只剩文字。
type QueuedMessage struct {
	ID       string
	Text     string
	FollowUp bool
}

var (
	// ErrTurnOver：这一轮已经结束或正在停下，消息没有写给 Pi。
	ErrTurnOver = errors.New("piagent: the turn no longer takes queued messages")
	// ErrSteerRejected：Pi 明确拒收，它手上没有这条消息。
	ErrSteerRejected = errors.New("piagent: pi rejected the queued message")
	// ErrQueueUnanswered：命令写出去了，直到这一轮结束也没有应答，Pi 手上可能还有这条消息。
	ErrQueueUnanswered = errors.New("piagent: the turn ended before pi answered")
	// ErrQueueBusy：Pi 可能已经取走队首、还没写进对话（两步之间在压缩），此刻清队列分不清
	// 哪条会被读到。
	ErrQueueBusy = errors.New("piagent: pi may have taken queued messages already")
	// ErrClearQueueUnsupported：这个版本的 Pi 没有 clear_queue。
	ErrClearQueueUnsupported = errors.New("piagent: this pi version cannot clear its queue")
)

// stopReplyWait 是停止之前等上一条 steer 应答的上限。Pi 处理 steer 是异步的：紧跟着写出去的
// clear_queue 可能先生效，漏掉那一条。
const stopReplyWait = 200 * time.Millisecond

// steerQueue 按 Pi 发来的帧跟着它的 steering 队列走，好认出每条回显的 user 消息是哪一条、
// clear_queue 真正移除了哪几条。
//
// 只比对回显文字不够：Pi 会展开 skill 与提示词模板、缩图时在文字后面追加说明，回显因此可能与
// 发出去的不同。queue_update 带着展开之后的完整队列，条目离开队列之后紧接着就是它的回显。
type steerQueue struct {
	mu sync.Mutex
	// over：不再接新命令（正在停下，或这一轮结束了）。
	over bool
	// call 是等应答的那条命令，同一时刻至多一条。
	call *queueCall

	// prompt 是开这一轮的那句；它的回显不是插话，哪怕文字相同。
	prompt     string
	promptSeen bool

	// queued 是 Pi 还排着的；leaving 已经离开队列、还没回显；cleared 是最近一次清掉的。
	queued, leaving, cleared []queueEntry

	// betweenSteps：上一步结束了，下一步读到什么还没定。这段时间里队首可能已被取走，
	// clear_queue 却照样把它列为已移除。
	betweenSteps bool
	compacting   bool
}

type queueEntry struct {
	id, text string
	images   bool
}

// echoedAs 报告一条回显是不是这一条：缩过图的消息，文字后面会多出几行说明。
func (e queueEntry) echoedAs(text string) bool {
	return e.text == text || (e.images && strings.HasPrefix(text, e.text+"\n\n"))
}

type queueCall struct {
	command string
	entry   queueEntry
	// placed：这条消息已经在帧里露过面（进了队列，或者直接被读走）。
	placed bool
	// removed 是 clear_queue 移除的；undecided 时其中还可能有要被读到的。
	removed   []QueuedMessage
	undecided bool
	err       error
	done      chan struct{}
}

func (q *steerQueue) begin(command string, entry queueEntry) (*queueCall, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.over:
		return nil, ErrTurnOver
	case command == "clear_queue" && q.betweenSteps && q.compacting:
		return nil, ErrQueueBusy
	}
	q.call = &queueCall{command: command, entry: entry, done: make(chan struct{})}
	return q.call, nil
}

// finish 交出一条命令的结果；持 mu 调用。
func (q *steerQueue) finish(call *queueCall, err error) {
	if q.call != call {
		return
	}
	q.call = nil
	call.err = err
	close(call.done)
}

func (q *steerQueue) abandon(call *queueCall) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.finish(call, nil)
}

// refuse 不再接新命令，并等一小会儿让已经发出的那条得到应答。
func (q *steerQueue) refuse(wait time.Duration) {
	q.mu.Lock()
	q.over = true
	call := q.call
	undecided := call != nil && call.undecided
	q.mu.Unlock()
	if call == nil || undecided {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-call.done:
	case <-timer.C:
	}
}

// close 在 Pi 不会再读任何消息之后调用。
func (q *steerQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.over = true
	if q.call == nil {
		return
	}
	if q.call.undecided {
		q.finish(q.call, nil)
		return
	}
	q.finish(q.call, ErrQueueUnanswered)
}

// update 收下一帧 queue_update。
func (q *steerQueue) update(texts []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := len(q.queued); len(texts) == n+1 && slices.EqualFunc(q.queued, texts[:n], sameText) {
		q.queued = append(q.queued, q.claim(texts[n]))
		return
	}
	kept, left := alignTail(q.queued, texts)
	q.queued, q.leaving = kept, append(q.leaving, left...)
}

func sameText(e queueEntry, text string) bool { return e.text == text }

// claim 认出刚排进队尾的一条。等着应答的那条 steer 可能被 Pi 展开过，文字对不上时先当作是它，
// 之后出现文字一致的再改认；持 mu 调用。
func (q *steerQueue) claim(text string) queueEntry {
	entry := queueEntry{text: text}
	call := q.call
	if call == nil || call.command != "steer" || (call.placed && text != call.entry.text) {
		return entry
	}
	for i := range q.queued {
		if q.queued[i].id == call.entry.id {
			q.queued[i].id, q.queued[i].images = "", false
		}
	}
	call.placed = true
	entry.id, entry.images = call.entry.id, call.entry.images
	return entry
}

// alignTail 把 texts 对到 entries 上。Pi 从队首取，所以文字相同的几条里留下的是后面的；对不上
// 的没有编号。left 是 texts 里没有的那些。
func alignTail(entries []queueEntry, texts []string) (kept, left []queueEntry) {
	left = slices.Clone(entries)
	kept = make([]queueEntry, len(texts))
	for i := len(texts) - 1; i >= 0; i-- {
		kept[i] = queueEntry{text: texts[i]}
		for j := len(left) - 1; j >= 0; j-- {
			if left[j].text == texts[i] {
				kept[i] = left[j]
				left = slices.Delete(left, j, j+1)
				break
			}
		}
	}
	return kept, left
}

// echoed 认出一条回显的 user 消息，交回它的编号；不是排队消息时为空。
func (q *steerQueue) echoed(text string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.betweenSteps = false
	if first := !q.promptSeen; first {
		q.promptSeen = true
		if text == q.prompt {
			// Pi 只按文字从队列里划掉，会把文字相同的一条插话错划掉；它其实还排着。
			if i := slices.IndexFunc(q.leaving, func(e queueEntry) bool { return e.text == text }); i >= 0 {
				q.queued = slices.Insert(q.queued, 0, q.leaving[i])
				q.leaving = slices.Delete(q.leaving, i, i+1)
			}
			return ""
		}
	}
	for _, list := range []*[]queueEntry{&q.leaving, &q.queued, &q.cleared} {
		i := slices.IndexFunc(*list, func(e queueEntry) bool { return e.echoedAs(text) })
		if i < 0 {
			continue
		}
		entry := (*list)[i]
		*list = slices.Delete(*list, i, i+1)
		if list == &q.cleared {
			q.notRemoved(entry)
		}
		return entry.id
	}
	if call := q.call; call != nil && call.command == "steer" && !call.placed && call.entry.echoedAs(text) {
		call.placed = true
		return call.entry.id
	}
	return ""
}

// notRemoved：clear_queue 列为已移除的一条其实早被取走了；持 mu 调用。
func (q *steerQueue) notRemoved(entry queueEntry) {
	call := q.call
	if call == nil || !call.undecided {
		return
	}
	call.removed = slices.DeleteFunc(call.removed, func(m QueuedMessage) bool {
		return m.ID == entry.id && m.Text == entry.text && !m.FollowUp
	})
	if len(call.removed) == 0 {
		q.finish(call, nil)
	}
}

func (q *steerQueue) stepEnded() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.betweenSteps = true
}

// answering：模型开始回答，这一步该读的都读完了。
func (q *steerQueue) answering() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.betweenSteps, q.cleared = false, nil
	if q.call != nil && q.call.undecided {
		q.finish(q.call, nil)
	}
}

func (q *steerQueue) setCompacting(compacting bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.compacting = compacting
}

// replied 收下一条队列命令的应答。taken 非空时这条消息已被 Pi 扩展处理掉，不会再回显。
func (q *steerQueue) replied(response rpcResponse) (taken string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	call := q.call
	if call != nil && (call.command != response.Command || call.undecided) {
		call = nil
	}
	if response.Command == "clear_queue" {
		q.clearedBy(call, response)
		return ""
	}
	if call == nil {
		return ""
	}
	if !response.Success {
		q.finish(call, ErrSteerRejected)
		return ""
	}
	var data struct {
		Disposition string `json:"disposition"`
	}
	_ = json.Unmarshal(response.Data, &data)
	if call.command == "steer" && !call.placed {
		if data.Disposition == "handled" {
			taken = call.entry.id
		} else {
			// 旧版 Pi 不发 queue_update。
			q.queued = append(q.queued, call.entry)
		}
	}
	q.finish(call, nil)
	return taken
}

func (q *steerQueue) clearedBy(call *queueCall, response rpcResponse) {
	if !response.Success {
		if call != nil {
			q.finish(call, ErrClearQueueUnsupported)
		}
		return
	}
	var data struct {
		Steering []string `json:"steering"`
		FollowUp []string `json:"followUp"`
	}
	if err := json.Unmarshal(response.Data, &data); err != nil {
		if call != nil {
			q.finish(call, ErrQueueUnanswered)
		}
		return
	}
	q.cleared, q.leaving = alignTail(append(q.leaving, q.queued...), data.Steering)
	q.queued = nil
	if call == nil {
		return
	}
	for _, entry := range q.cleared {
		call.removed = append(call.removed, QueuedMessage{ID: entry.id, Text: entry.text})
	}
	for _, text := range data.FollowUp {
		call.removed = append(call.removed, QueuedMessage{Text: text, FollowUp: true})
	}
	if q.betweenSteps && len(q.cleared) > 0 {
		call.undecided = true
		return
	}
	q.finish(call, nil)
}

// Steer 把一条消息排进 Pi 的队列，等到它应答。返回 ErrTurnOver 或 ErrSteerRejected 时 Pi 手上
// 没有这条消息；其他错误说不准。
func (s *Stream) Steer(ctx context.Context, msg SteerMessage) error {
	command := "steer"
	if msg.FollowUp {
		command = "follow_up"
	}
	frame := map[string]any{"type": command, "message": msg.Text}
	images := imagesToWire(msg.Images)
	if len(images) > 0 {
		frame["images"] = images
	}
	_, err := s.queueCommand(ctx, frame, queueEntry{id: msg.ID, text: msg.Text, images: len(images) > 0})
	return err
}

// ClearQueue 清掉 Pi 的队列，按原顺序交回确实不会再被读到的几条。返回错误时队列保持原样
// （ErrQueueUnanswered 除外：那时这一轮已经结束）。
func (s *Stream) ClearQueue(ctx context.Context) ([]QueuedMessage, error) {
	if !s.CanClearQueue() {
		return nil, ErrClearQueueUnsupported
	}
	return s.queueCommand(ctx, map[string]any{"type": "clear_queue"}, queueEntry{})
}

// CanClearQueue 报告这个 Pi 进程认不认识 clear_queue；没试过之前当作认识。
func (s *Stream) CanClearQueue() bool {
	return s != nil && s.proc != nil && !s.proc.noClearQueue.Load()
}

func (s *Stream) queueCommand(ctx context.Context, frame map[string]any, entry queueEntry) ([]QueuedMessage, error) {
	if s == nil || s.proc == nil {
		return nil, errStreamClosed
	}
	s.queueOps.Lock()
	defer s.queueOps.Unlock()
	command, _ := frame["type"].(string)
	call, err := s.steers.begin(command, entry)
	if err != nil {
		return nil, err
	}
	if err := s.send(ctx, frame); err != nil {
		s.steers.abandon(call)
		return nil, err
	}
	// 写出去之后不再理会 ctx：半途走开的话，谁也说不清 Pi 收没收下。这一轮结束时必有结果。
	<-call.done
	return call.removed, call.err
}

func (s *Stream) handleQueueReply(response rpcResponse) {
	if response.Command == "clear_queue" && !response.Success {
		s.proc.noClearQueue.Store(true)
	}
	if id := s.steers.replied(response); id != "" {
		s.emit(Event{Kind: EventUserMessage, QueuedID: id})
	}
}
