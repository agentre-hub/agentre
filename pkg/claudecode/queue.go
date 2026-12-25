package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// QueuePriority 是一条排队消息的送达时机,取值即 CLI user 帧的 priority。
type QueuePriority string

const (
	// PriorityNext 当前这一步(工具 / 前台子代理)结束后读入本轮;本轮先结束则由 CLI 另开一轮。
	PriorityNext QueuePriority = "next"
	// PriorityLater 本轮结束后由 CLI 另开一轮;排着的几条可能合成一轮,/compact 单独一轮。
	PriorityLater QueuePriority = "later"
	// PriorityNow 当前轮立即收尾,CLI 随后另开一轮。2.1.286 起正在跑的命令转到后台,更早的
	// 版本会中止它。
	PriorityNow QueuePriority = "now"
)

// rank 是 CLI 取消息的次序,小的先取。
func (p QueuePriority) rank() int {
	switch p {
	case PriorityNow:
		return 0
	case PriorityNext:
		return 1
	}
	return 2
}

// triggerQueuedMessage:CLI 为排队的消息自己开了一轮。
const triggerQueuedMessage = "queued_message"

// queuedMessage 是一条已写进 CLI、还没收到取走回执的消息。
type queuedMessage struct {
	uuid     string
	text     string
	priority QueuePriority
	order    int
	// withdrawn:CLI 确认撤回了,但调用方没等到那条回执。它不再参与归属判定,只留在
	// UnconsumedQueued 里等调用方来认。
	withdrawn bool
}

// messageQueue 是 CLI 内置队列在本端的账。零值可用;只在持 Session.sinkMu 时读写。
type messageQueue struct {
	// used 一旦入过队就保持为真:此后 Turn 的 user 帧带编号,回执才分得清是谁的。
	used  bool
	order int // 写进 stdin 的先后,Turn 与 Enqueue 共用
	items []*queuedMessage
}

func (q *messageQueue) nextOrder() int {
	q.order++
	return q.order
}

func (q *messageQueue) find(uuid string) *queuedMessage {
	for _, m := range q.items {
		if m.uuid == uuid {
			return m
		}
	}
	return nil
}

// take 把一条消息销账,报告它原本在不在账上 —— 每个编号因此最多交出一次。
func (q *messageQueue) take(uuid string) bool {
	before := len(q.items)
	q.items = slices.DeleteFunc(q.items, func(m *queuedMessage) bool { return m.uuid == uuid })
	return len(q.items) < before
}

// head 是 CLI 接下来会取的那条;没有等着的返回 nil。
func (q *messageQueue) head() *queuedMessage {
	var head *queuedMessage
	for _, m := range q.items {
		if !m.withdrawn && (head == nil || m.priority.rank() < head.priority.rank()) {
			head = m
		}
	}
	return head
}

// Enqueue 把一条消息送进 CLI 的内置队列。uuid 由调用方生成,每次入队都要用新的。
//
// 取走的回执有两种,每个编号只出现其中一次:当前轮取走时,该轮事件流里的
// EventQueuedMessageConsumed;CLI 另开一轮时,AutonomousTurns 交出的那一轮的 QueuedUUIDs。
//
// 只在 Supports 报告 CLI 有内置队列时调用:老 CLI 会忽略编号,回执永远不来。可与 Turn 并发。
func (s *Session) Enqueue(ctx context.Context, uuid, text string, images []Image, priority QueuePriority) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if uuid == "" {
		return errors.New("claudecode: queued message requires a uuid")
	}
	frame := userFrame(text, images)
	frame["uuid"] = uuid
	frame["priority"] = string(priority)
	switch priority {
	case PriorityNext, PriorityLater:
	case PriorityNow:
		// 不标明是用户本人,now 会直接中止正在跑的命令,而不是把它转到后台。
		frame["origin"] = map[string]any{"kind": "human"}
	default:
		return fmt.Errorf("claudecode: invalid queue priority %q (want next|later|now)", priority)
	}
	enc, err := json.Marshal(frame)
	if err != nil {
		return err
	}

	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	if s.closed {
		return errors.New("claudecode: session closed")
	}
	// 登记先于写 stdin,理由同 Turn:回执到达时账上一定已有它。
	s.sinkMu.Lock()
	if s.queue.find(uuid) != nil {
		s.sinkMu.Unlock()
		return fmt.Errorf("claudecode: message %s is already queued", uuid)
	}
	s.queue.used = true
	s.queue.items = append(s.queue.items, &queuedMessage{
		uuid: uuid, text: text, priority: priority, order: s.queue.nextOrder(),
	})
	s.sinkMu.Unlock()
	if _, err := fmt.Fprintf(s.proc.stdin, "%s\n", enc); err != nil {
		s.settleQueued(uuid)
		return s.stdinWriteErr(err)
	}
	return nil
}

// CancelQueued 撤回一条排队消息。true = CLI 确认撤回,它不会再运行;false = CLI 已经取走它
// (回执照常到达)或不认识它。
func (s *Session) CancelQueued(ctx context.Context, uuid string) (bool, error) {
	cancelled := func(resp controlResponse) bool {
		var payload struct {
			Cancelled bool `json:"cancelled"`
		}
		return json.Unmarshal(resp.Response, &payload) == nil && payload.Cancelled
	}
	resp, err := s.controlRoundTrip(ctx, "cancel_async_message", map[string]any{
		"subtype":      "cancel_async_message",
		"message_uuid": uuid,
	}, nil, func(resp controlResponse) {
		if cancelled(resp) {
			s.withdraw([]string{uuid})
		}
	})
	if err != nil {
		return false, err
	}
	if err := rejectedControlErr("cancel_async_message", resp); err != nil {
		return false, err
	}
	if !cancelled(resp) && !s.alreadyWithdrawn(uuid) {
		return false, nil
	}
	s.settleQueued(uuid)
	return true, nil
}

// alreadyWithdrawn 报告一条消息是否早被 CLI 确认撤回,只是调用方当时没等到回执(见
// ErrInterruptPending):再撤一次,CLI 只会说不认识它。
func (s *Session) alreadyWithdrawn(uuid string) bool {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	m := s.queue.find(uuid)
	return m != nil && m.withdrawn
}

// InterruptAll 中断当前轮,同时清空 CLI 的内置队列,交回被清掉的消息编号。只用 Interrupt 的话,
// 排着的消息会在中断后自己开一轮。
//
// 与 Interrupt 一样在 interruptAckBound 内没等到回执就返回 ErrInterruptPending:请求已下发,
// 哪些消息没被读从 UnconsumedQueued 看。要求 CLI 支持 interrupt_cancel_queued_v1。
func (s *Session) InterruptAll(ctx context.Context) ([]string, error) {
	cancelled := func(resp controlResponse) []string {
		var payload struct {
			Cancelled []string `json:"cancelled"`
		}
		_ = json.Unmarshal(resp.Response, &payload)
		return payload.Cancelled
	}
	resp, err := s.controlRoundTrip(ctx, "interrupt", map[string]any{
		"subtype":       "interrupt",
		"cancel_queued": true,
	}, time.After(interruptAckBound), func(resp controlResponse) {
		s.withdraw(cancelled(resp))
		s.endIfUnanswered()
	})
	if err != nil {
		return nil, err
	}
	if err := rejectedControlErr("interrupt", resp); err != nil {
		return nil, err
	}
	var own []string
	for _, uuid := range cancelled(resp) {
		if s.settleQueued(uuid) { // 不在账上的(如本包给 Turn 编的号)调用方不认识
			own = append(own, uuid)
		}
	}
	return own, nil
}

// Supports 报告 CLI 有没有声明某项能力(system init 帧的 capabilities)。首个 init 到达前、
// 以及不报 capabilities 的老 CLI 上都是 false。
func (s *Session) Supports(capability string) bool {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	return slices.Contains(s.capabilities, capability)
}

// CLIVersion 是最近一次 init 帧报的 CLI 版本;首个 init 到达前、以及不报版本的 CLI 上为空。
func (s *Session) CLIVersion() string {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	return s.cliVersion
}

// noteCLI 记下 init 帧里 CLI 的自述。
func (s *Session) noteCLI(f rawFrame) {
	var capabilities []string
	_ = json.Unmarshal(f.Capabilities, &capabilities)
	s.sinkMu.Lock()
	s.capabilities, s.cliVersion = capabilities, f.ClaudeCodeVersion
	s.sinkMu.Unlock()
}

// UnconsumedQueued 按入队先后交回已送进 CLI、既没被取走也没向调用方确认撤回的消息编号。
// 进程退出后仍可调用;AutonomousTurns 关闭之后它就是最终结果。
func (s *Session) UnconsumedQueued() []string {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	uuids := make([]string, 0, len(s.queue.items))
	for _, m := range s.queue.items {
		uuids = append(uuids, m.uuid)
	}
	return uuids
}

func (s *Session) settleQueued(uuid string) bool {
	s.sinkMu.Lock()
	defer s.sinkMu.Unlock()
	return s.queue.take(uuid)
}

// withdraw 记下 CLI 报告已撤回的消息。由 readLoop 在分派回执时调用,而不是等调用方醒来:
// 后面的帧要按「它们已经不在队列里」来归属。
func (s *Session) withdraw(uuids []string) {
	s.sinkMu.Lock()
	waiting := s.waitingUserTurnLocked()
	var ended *activeTurn
	for _, uuid := range uuids {
		if m := s.queue.find(uuid); m != nil {
			m.withdrawn = true
		} else if waiting != nil && (waiting.uuid == uuid || waiting.uuid == "") {
			// 还在排队的 Turn 也被清掉了:它的帧永远不会来,不收尾就永久占住 turnMu。
			// 没带编号的 Turn 对不上号,但账外的编号只可能是它。
			ended = waiting
		}
	}
	s.sinkMu.Unlock()
	if ended != nil {
		s.dropUserTurn(ended)
	}
}

// waitingUserTurnLocked 交回已写进 CLI、还没认领到帧的 user Turn(turnMu 保证最多一个)。
func (s *Session) waitingUserTurnLocked() *activeTurn {
	if s.userTurn == nil || s.userTurn == s.active {
		return nil
	}
	return s.userTurn
}

// queueContestedLocked 报告下一轮主线的归属是否要等回执才知道:有排队消息,或有带编号的
// Turn 在等。
func (s *Session) queueContestedLocked() bool {
	waiting := s.waitingUserTurnLocked()
	return s.queue.head() != nil || (waiting != nil && waiting.uuid != "")
}

// queuedTurnStartLocked 判定一帧不靠回执就能认出是排队消息那一轮的开头,交回那些编号:
//
//   - status:"compacting" 打头 → 排在最前的 /compact。它的回执要到压缩完才来,等它的话整个
//     压缩期间会话看起来是空闲的。
//   - result 里报了编号 → 回执没来、一轮就已经结束(刚取走就被中断)。
func (s *Session) queuedTurnStartLocked(f rawFrame) []string {
	waiting := s.waitingUserTurnLocked()
	if isCompactingStatusFrame(f) {
		head := s.queue.head()
		if head == nil || !isCompactCommand(head.text) {
			return nil
		}
		if waiting != nil && (head.priority.rank() > PriorityNext.rank() ||
			head.priority == PriorityNext && head.order > waiting.order) {
			return nil // Turn 的 user 帧按 next 排队,它在前面
		}
		return []string{head.uuid}
	}
	if f.Type != "result" {
		return nil
	}
	answered := f.userMessageUUIDs()
	if waiting != nil && (waiting.uuid == "" || slices.Contains(answered, waiting.uuid)) {
		return nil
	}
	return slices.DeleteFunc(answered, func(uuid string) bool { return s.queue.find(uuid) == nil })
}

func isCompactCommand(text string) bool {
	fields := strings.Fields(text)
	return len(fields) > 0 && fields[0] == "/compact"
}

func isInitFrame(f rawFrame) bool { return f.Type == "system" && f.Subtype == "init" }

// showsProgress 判定一帧说明「本轮已经开始产出」。在它之前的 init / 回执还在说明这一轮是谁的。
func showsProgress(f rawFrame) bool {
	switch f.Type {
	case "assistant", "user", "stream_event", "result", "control_request":
		return true
	case "system":
		return f.Subtype == "compact_boundary" || f.Subtype == "api_retry" || isCompactingStatusFrame(f)
	}
	return false
}

// openQueuedTurnLocked 占住 active 槽,开一轮由排队消息引起的主线;交出推迟到 handOff。
func (s *Session) openQueuedTurnLocked(uuids []string) *activeTurn {
	for _, uuid := range uuids {
		s.queue.take(uuid)
	}
	at := newActiveTurn(true)
	at.handoff = &AutoTurn{
		Events: at.events.Out(), SessionID: s.sessionID, Trigger: triggerQueuedMessage, QueuedUUIDs: uuids,
	}
	at.held, s.boundaryInit = s.boundaryInit, nil
	s.usage.delivered(at.held, false)
	s.active = at
	return at
}

// handOff 把一轮推迟交出的主线交给 AutonomousTurns 的消费方。推迟是因为一轮回答几条消息、
// 乃至它是不是后台任务的续轮,要等 init 与回执都到齐才知道。
func (s *Session) handOff(at *activeTurn) {
	auto := at.handoff
	if auto == nil {
		return
	}
	at.release()
	s.autoCh <- auto
}

// release 结束推迟状态,把攒下的事件放进出口。
func (at *activeTurn) release() {
	held := at.held
	at.handoff, at.held, at.completion = nil, nil, nil
	at.feed(held)
}

// routeReplay 处理 --replay-user-messages 的回显:CLI 刚把这条消息读进对话。只认自己写出去的
// 编号,其余(CLI 自造的 <task-notification>、没带编号的 Turn)直接丢掉,不参与归属。
func (s *Session) routeReplay(f rawFrame) {
	if f.UUID == "" {
		return
	}
	s.sinkMu.Lock()
	active, waiting := s.active, s.waitingUserTurnLocked()
	queued := s.queue.take(f.UUID)
	s.sinkMu.Unlock()
	consumed := Event{Kind: EventQueuedMessageConsumed, SessionID: s.sessionID, MessageUUID: f.UUID}
	idle := active == nil || active.subagentToolUseID != ""
	switch {
	case waiting != nil && waiting.uuid == f.UUID:
		s.startUserTurn(waiting)
	case !queued:
	case idle && waiting != nil && waiting.uuid == "":
		// 没带编号的 Turn 写在第一次入队之前,CLI 先读它,这条是并进来的。
		s.startUserTurn(waiting)
		waiting.feed([]Event{consumed})
	case !idle && (active.progressed || !active.autonomous):
		active.feed([]Event{consumed})
	default:
		s.addToQueuedTurn(f.UUID)
	}
}

// startUserTurn 让等待中的 user Turn 接管主线:CLI 刚读到它,往后的帧都是在回答它。
func (s *Session) startUserTurn(user *activeTurn) {
	s.unregisterPendingTurn(user)
	s.sinkMu.Lock()
	previous := s.active
	s.sinkMu.Unlock()
	opening := s.boundaryInit
	if previous != nil {
		if previous.handoff != nil { // 还没交出的那一轮其实是它:一起回答的消息、完成通知都归它
			opening = append(previous.completion, previous.held...)
			for _, uuid := range previous.handoff.QueuedUUIDs {
				opening = append(opening, Event{Kind: EventQueuedMessageConsumed, SessionID: s.sessionID, MessageUUID: uuid})
			}
		} else if previous.subagentToolUseID == "" && previous.progressed {
			opening = nil // 读在那一轮中途,不是新一轮的开头
		}
		s.finishActiveTurn(previous)
	}
	s.boundaryInit = nil
	s.sinkMu.Lock()
	s.active = user
	s.sinkMu.Unlock()
	s.deliver(user, opening, false)
}

// addToQueuedTurn 把一条在一轮开头取走的消息记到那一轮上;那一轮还没开就开。
func (s *Session) addToQueuedTurn(uuid string) {
	s.sinkMu.Lock()
	active := s.active
	s.sinkMu.Unlock()
	if active != nil && active.handoff != nil {
		if active.handoff.Trigger != triggerQueuedMessage {
			// 后台任务的完成通知先到,CLI 却先回答了排队消息。通知按「轮内完成」交出去,
			// 派遣卡靠它翻终态;那个任务自己的续轮随后会以外部轮浮现。
			active.held = append(active.completion, active.held...)
			active.completion = nil
			active.handoff = &AutoTurn{Events: active.events.Out(), SessionID: s.sessionID, Trigger: triggerQueuedMessage}
		}
		active.handoff.QueuedUUIDs = append(active.handoff.QueuedUUIDs, uuid)
		return
	}
	if active != nil { // 子 agent 活动轮,或已交出却还没产出的后台续轮
		s.finishActiveTurn(active)
	}
	s.sinkMu.Lock()
	s.openQueuedTurnLocked([]string{uuid})
	s.sinkMu.Unlock()
}

// consumedByResult 把 result 报出、却没见过回执的编号补成事件。
func (s *Session) consumedByResult(f rawFrame) []Event {
	var events []Event
	for _, uuid := range f.userMessageUUIDs() {
		if s.settleQueued(uuid) {
			events = append(events, Event{Kind: EventQueuedMessageConsumed, SessionID: s.sessionID, MessageUUID: uuid})
		}
	}
	return events
}
