package pluginrpc

import (
	"context"
	"errors"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 界面调用在设备连接上的往来，约定见 wire.proto 的 PluginCallOpenRequest。
//
// 打开者与处理者用同一份 wireCall：两个方向的编号、确认、上限与收尾完全相同，差别只在处理者
// 另有两个协程把它接到本机闸门打开的调用上（calls_server.go）。
//
// 通知在连接的读循环里派发，那里不能等待任何东西：收到的消息只入队；要发的一律由 wireCall.pump 发，
// 它是这次调用唯一的写者，所以消息与结束不会错位。

const (
	// maxCallIDLength 限制打开者生成的标识；它只是这条连接内的一个名字。
	maxCallIDLength = 128
	// callFrameBytes 是合并相邻消息时一帧内容的上限；单条消息不超过它，所以每一帧都不超过它。
	callFrameBytes = plugingate.MaxSurfaceCallMessageBytes
)

var (
	callWindow       = flowstream.Limits{Bytes: plugingate.SurfaceCallWindowBytes, Messages: plugingate.SurfaceCallWindowMessages}
	callAckThreshold = flowstream.Progress{Bytes: callWindow.Bytes / 4, Messages: callWindow.Messages / 4}
)

// peerEndReasons 是接受打开者给出的结束原因；其余一律按取消处理。固定设备会收到执行设备转来的原因，
// 例如插件在那里被停用。
var peerEndReasons = map[plugingate.CallCode]bool{
	plugingate.CallCanceled:       true,
	plugingate.CallUIClosed:       true,
	plugingate.CallDisabled:       true,
	plugingate.CallToolOff:        true,
	plugingate.CallOverflow:       true,
	plugingate.CallConnectionLost: true,
	plugingate.CallOutcomeUnknown: true,
}

// callLink 是一条连接上的全部调用。
type callLink struct {
	id   string
	conn *protorpc.Conn

	unsubscribe func()
	stop        chan struct{}
	stopOnce    sync.Once

	mu     sync.Mutex
	calls  map[string]*wireCall
	budget *flowstream.Budget
	lost   bool
}

func newCallLink(conn *protorpc.Conn) *callLink {
	l := &callLink{id: uuid.NewString(), conn: conn, stop: make(chan struct{}), calls: make(map[string]*wireCall)}
	l.unsubscribe = conn.Registry().SubscribeNotification(l.onNotification)
	go func() {
		select {
		case <-conn.Done():
			l.connectionLost()
		case <-l.stop:
		}
	}()
	return l
}

// close 不再收这条连接上的通知；只在没有调用时使用。
func (l *callLink) close() {
	l.stopOnce.Do(func() {
		l.unsubscribe()
		close(l.stop)
	})
}

func (l *callLink) connectionLost() {
	l.mu.Lock()
	l.lost = true
	calls := make([]*wireCall, 0, len(l.calls))
	for _, c := range l.calls {
		calls = append(calls, c)
	}
	l.mu.Unlock()
	for _, c := range calls {
		c.close(c.brokenEnd(), false)
	}
}

func (l *callLink) add(c *wireCall) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.lost:
		return refuseCall(plugingate.CallConnectionLost, "连接已中断")
	case l.calls[c.id] != nil:
		return refuseCall(plugingate.CallDuplicate, "调用标识重复")
	case len(l.calls) >= plugingate.MaxCallsPerConnection:
		return refuseCall(plugingate.CallTooMany, "同时打开的调用过多")
	}
	l.calls[c.id] = c
	return nil
}

func (l *callLink) forget(c *wireCall) {
	l.mu.Lock()
	if l.calls[c.id] == c {
		delete(l.calls, c.id)
	}
	l.mu.Unlock()
}

// sharedBudget 是这条连接上全部调用共用的发送上限，以第一次打开时告知的为准。
func (l *callLink) sharedBudget(limits flowstream.Limits) *flowstream.Budget {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.budget == nil {
		l.budget = flowstream.NewBudget(limits)
	}
	return l.budget
}

func (l *callLink) onNotification(_ context.Context, n *agentrewire.RpcNotification) error {
	var id string
	switch p := n.GetPayload().(type) {
	case *agentrewire.RpcNotification_PluginCallMessages:
		id = p.PluginCallMessages.GetCallId()
	case *agentrewire.RpcNotification_PluginCallAck:
		id = p.PluginCallAck.GetCallId()
	case *agentrewire.RpcNotification_PluginCallEnd:
		id = p.PluginCallEnd.GetCallId()
	default:
		return nil
	}
	l.mu.Lock()
	c := l.calls[id]
	l.mu.Unlock()
	if c == nil {
		return nil
	}
	switch p := n.GetPayload().(type) {
	case *agentrewire.RpcNotification_PluginCallMessages:
		c.receive(p.PluginCallMessages.GetMessages())
	case *agentrewire.RpcNotification_PluginCallAck:
		c.peerAcked(flowstream.Progress{Bytes: p.PluginCallAck.GetBytes(), Messages: p.PluginCallAck.GetMessages()})
	case *agentrewire.RpcNotification_PluginCallEnd:
		c.peerEnded(p.PluginCallEnd)
	}
	return nil
}

// wireCall 是一次调用在一条连接上的一端。打开者一端直接就是 plugingate.Call。
type wireCall struct {
	link *callLink
	id   string
	// serving 表示这是处理者一端。
	serving bool
	rx      *flowstream.Receiver
	done    chan struct{}

	mu     sync.Mutex
	change chan struct{} // 状态变化时关闭并换新
	held   bool
	// maxMessage 与 window 由处理者在打开时告知；tx 从那时起才有。
	maxMessage int
	window     flowstream.Limits
	tx         *flowstream.Sender
	outbox     [][]byte
	queued     flowstream.Progress
	// final 是处理者一端的消息全部发出并得到确认之后要给出的结束。
	final *plugingate.CallEnd
	// end 是唯一的结束；tellPeer 表示它还要告诉对方。
	end      *plugingate.CallEnd
	tellPeer bool

	// 处理者一端：call 是本机闸门打开的调用，还没有打开时用 cancelOpen 中止打开。
	call       plugingate.Call
	cancelOpen context.CancelFunc
}

func newWireCall(link *callLink, id string) *wireCall {
	return &wireCall{
		link:   link,
		id:     id,
		rx:     flowstream.NewReceiver(callWindow),
		done:   make(chan struct{}),
		change: make(chan struct{}),
	}
}

func (c *wireCall) broadcastLocked() {
	close(c.change)
	c.change = make(chan struct{})
}

// start 记下打开时告知的性质与上限；已经结束时返回 false。之后要由调用方运行 pump。
func (c *wireCall) start(res *agentrewire.PluginCallOpenResponse) bool {
	budget := c.link.sharedBudget(flowstream.Limits{Bytes: res.GetConnectionWindowBytes(), Messages: res.GetConnectionWindowMessages()})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = res.GetHeldOpen()
	c.maxMessage = int(res.GetMaxMessageBytes())
	c.window = flowstream.Limits{Bytes: res.GetWindowBytes(), Messages: res.GetWindowMessages()}
	c.tx = flowstream.NewSender(c.window, budget)
	return c.end == nil
}

func (c *wireCall) HeldOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

func (c *wireCall) Limits() plugingate.CallLimits {
	c.mu.Lock()
	defer c.mu.Unlock()
	return plugingate.CallLimits{MessageBytes: c.maxMessage, WindowBytes: int(c.window.Bytes), WindowMessages: int(c.window.Messages)}
}

func (c *wireCall) Done() <-chan struct{} { return c.done }

func (c *wireCall) Outcome() (plugingate.CallEnd, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.end == nil {
		return plugingate.CallEnd{}, false
	}
	return *c.end, true
}

// End 立即结束调用并告诉对方；没有发出的消息不再发。它不等待连接，可以在读循环里调用。
func (c *wireCall) End(reason plugingate.CallCode) { c.close(plugingate.CallEnd{Reason: reason}, true) }

func (c *wireCall) Next(ctx context.Context) (plugingate.CallEvent, error) {
	msg, err := c.rx.Take(ctx)
	if errors.Is(err, flowstream.ErrClosed) {
		end, _ := c.Outcome()
		return plugingate.CallEvent{End: &end}, nil
	}
	if err != nil {
		return plugingate.CallEvent{}, err
	}
	c.acknowledge()
	return plugingate.CallEvent{Message: plugingate.CallMessage{Type: plugingate.CallMessageText, Data: string(msg.Data)}}, nil
}

// acknowledge 告诉对方已处理到哪里。攒到阈值才发；没有别的可处理时，不足阈值的也要发：
// 不确认的零头会一直占着整条连接的上限，各次调用凑起来就能让谁都发不出去。
func (c *wireCall) acknowledge() {
	threshold := callAckThreshold
	if c.rx.Received() == c.rx.Consumed() {
		threshold = flowstream.Progress{}
	}
	progress, due := c.rx.AckIf(threshold)
	if _, ended := c.Outcome(); !due || ended {
		return
	}
	_ = c.link.conn.Notify(callAckNotification(c.id, progress))
}

func callAckNotification(id string, progress flowstream.Progress) *agentrewire.RpcNotification {
	return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallAck{
		PluginCallAck: &agentrewire.PluginCallAckNotification{CallId: id, Bytes: progress.Bytes, Messages: progress.Messages},
	}}
}

func (c *wireCall) Send(ctx context.Context, msg plugingate.CallMessage) error {
	data := []byte(msg.Data)
	c.mu.Lock()
	held, limit := c.held, c.maxMessage
	c.mu.Unlock()
	if !held {
		return notHeldOpen()
	}
	if refused := checkCallMessage(msg.Type, data, limit); refused != nil {
		return refused
	}
	return c.enqueue(ctx, data)
}

func notHeldOpen() *plugingate.CallError {
	return refuseCall(plugingate.CallNotHeldOpen, "这个工具不接收消息")
}

// checkCallMessage 是两个方向的每条消息都要成立的条件。
func checkCallMessage(kind string, data []byte, limit int) *plugingate.CallError {
	switch {
	case kind != plugingate.CallMessageText:
		return refuseCall(plugingate.CallBinaryUnsupported, "只支持文字消息")
	case len(data) > limit:
		return refuseCall(plugingate.CallMessageTooLarge, "消息超过上限")
	case !utf8.Valid(data):
		return refuseCall(plugingate.CallInvalidMessage, "消息不是合法的文字")
	}
	return nil
}

// enqueue 把一条消息排进发送队列；排队与未确认的合计达到上限时等待。
func (c *wireCall) enqueue(ctx context.Context, data []byte) error {
	for {
		c.mu.Lock()
		if c.end != nil || c.final != nil {
			c.mu.Unlock()
			return refuseCall(plugingate.CallNotOpen, "调用已结束")
		}
		inFlight := c.tx.InFlight()
		if c.queued.Bytes+inFlight.Bytes+int64(len(data)) <= c.window.Bytes && c.queued.Messages+inFlight.Messages < c.window.Messages {
			c.outbox = append(c.outbox, data)
			c.queued.Bytes += int64(len(data))
			c.queued.Messages++
			c.broadcastLocked()
			c.mu.Unlock()
			return nil
		}
		ch := c.change
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// finish 是处理者一端的正常收尾：已排队的消息发完并得到确认之后再给出结束。
func (c *wireCall) finish(end plugingate.CallEnd) {
	c.mu.Lock()
	if c.final == nil {
		c.final = &end
		c.broadcastLocked()
	}
	c.mu.Unlock()
}

// close 立即结束，只认第一次。tellPeer 为 false 表示对方已经知道，或已经够不着。
func (c *wireCall) close(end plugingate.CallEnd, tellPeer bool) {
	c.mu.Lock()
	if c.end != nil {
		c.mu.Unlock()
		return
	}
	c.end, c.tellPeer = &end, tellPeer
	c.outbox = nil
	tx, call, cancelOpen := c.tx, c.call, c.cancelOpen
	c.broadcastLocked()
	c.mu.Unlock()

	outcome := flowstream.Outcome{Reason: string(end.Reason), Message: end.Message}
	if tx != nil {
		tx.Close(outcome)
	}
	c.rx.Close(outcome)
	close(c.done)
	switch {
	case call != nil:
		call.End(end.Reason)
	case cancelOpen != nil:
		cancelOpen()
	}
}

// brokenEnd 是连接断开或中途丢了内容时的结束：普通调用可能已经执行，只能说结果未知。
func (c *wireCall) brokenEnd() plugingate.CallEnd {
	if c.HeldOpen() {
		return plugingate.CallEnd{Reason: plugingate.CallConnectionLost, Message: "设备连接中断"}
	}
	return plugingate.CallEnd{Reason: plugingate.CallOutcomeUnknown, Message: "得到结果之前设备连接中断"}
}

// receive 收下对方的消息，不等待任何东西。违反约定的只结束这一次调用。
func (c *wireCall) receive(msgs []*agentrewire.PluginCallMessage) {
	batch := make([]flowstream.Message, 0, len(msgs))
	for _, m := range msgs {
		refused := checkCallMessage(m.GetType(), m.GetData(), plugingate.MaxSurfaceCallMessageBytes)
		if c.serving && !c.HeldOpen() {
			refused = notHeldOpen()
		}
		if refused != nil {
			c.close(plugingate.CallEnd{Reason: refused.Code, Message: refused.Message}, true)
			return
		}
		batch = append(batch, flowstream.Message{Seq: m.GetSeq(), Data: m.GetData()})
	}
	switch err := c.rx.DeliverBatch(batch); {
	case err == nil, errors.Is(err, flowstream.ErrClosed):
	case errors.Is(err, flowstream.ErrWindowExceeded):
		c.close(plugingate.CallEnd{Reason: plugingate.CallOverflow, Message: "不等确认继续发送"}, true)
	default:
		c.close(c.brokenEnd(), true)
	}
}

func (c *wireCall) peerAcked(progress flowstream.Progress) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tx == nil {
		return
	}
	_ = c.tx.Ack(progress)
	c.broadcastLocked()
}

func (c *wireCall) peerEnded(p *agentrewire.PluginCallEndNotification) {
	reason := plugingate.CallCode(p.GetReason())
	if c.serving {
		if !peerEndReasons[reason] {
			reason = plugingate.CallCanceled
		}
		c.close(plugingate.CallEnd{Reason: reason}, false)
		return
	}
	end := plugingate.CallEnd{Reason: reason, Message: p.GetMessage(), ResultJSON: p.GetResultJson(), IsError: p.GetIsError()}
	if reason == plugingate.CallResult && c.rx.Received().Messages != p.GetMessages() {
		end = c.brokenEnd()
	}
	c.close(end, false)
}

// pump 发出排队的消息，最后发出结束；它返回之后这一端不再碰连接。
func (c *wireCall) pump() {
	for {
		batch, final := c.nextWork()
		switch {
		case len(batch) > 0:
			c.sendBatch(batch)
		case final != nil:
			c.close(*final, true)
		default:
			c.sendEnd()
			return
		}
	}
}

// nextWork 等到有事可做：待发的消息，或消息全部被确认后的结束。两者都没有表示已经结束。
// 等到确认是因为结束会归还这次调用占用的上限，而没有确认的消息可能还排在中继里。
func (c *wireCall) nextWork() ([][]byte, *plugingate.CallEnd) {
	for {
		c.mu.Lock()
		switch {
		case c.end != nil:
			c.mu.Unlock()
			return nil, nil
		case len(c.outbox) > 0:
			batch := c.outbox
			c.mu.Unlock()
			return batch, nil
		case c.final != nil && c.tx.InFlight().Messages == 0:
			final := c.final
			c.mu.Unlock()
			return nil, final
		}
		ch := c.change
		c.mu.Unlock()
		<-ch
	}
}

func (c *wireCall) sendBatch(payloads [][]byte) {
	// 单次调用的上限在 enqueue 已经留出，这里等的是整条连接的上限，各次调用按先后轮流。
	batch, err := c.tx.AcquireBatch(context.Background(), payloads, callFrameBytes)
	if err != nil {
		return // 只会是已经结束
	}
	c.mu.Lock()
	if c.end == nil {
		c.outbox = c.outbox[len(batch.Messages):]
		c.queued.Bytes -= batch.Bytes
		c.queued.Messages -= int64(len(batch.Messages))
	}
	c.mu.Unlock()
	msgs := make([]*agentrewire.PluginCallMessage, len(batch.Messages))
	for i, m := range batch.Messages {
		msgs[i] = &agentrewire.PluginCallMessage{Seq: m.Seq, Type: plugingate.CallMessageText, Data: m.Data}
	}
	if err := c.link.conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallMessages{
		PluginCallMessages: &agentrewire.PluginCallMessagesNotification{CallId: c.id, Messages: msgs},
	}}); err != nil {
		c.close(c.brokenEnd(), false)
	}
}

func (c *wireCall) sendEnd() {
	c.link.forget(c)
	c.mu.Lock()
	end, tell, tx := *c.end, c.tellPeer, c.tx
	c.mu.Unlock()
	if !tell {
		return
	}
	_ = c.link.conn.Notify(callEndNotification(c.id, end, tx.Sent().Messages))
}

func callEndNotification(id string, end plugingate.CallEnd, sent int64) *agentrewire.RpcNotification {
	return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallEnd{
		PluginCallEnd: &agentrewire.PluginCallEndNotification{
			CallId: id, Reason: string(end.Reason), Message: sanitizeUTF8(end.Message),
			ResultJson: end.ResultJSON, IsError: end.IsError, Messages: sent,
		},
	}}
}

func refuseCall(code plugingate.CallCode, message string) *plugingate.CallError {
	return &plugingate.CallError{Code: code, Message: message}
}

var _ plugingate.Call = (*wireCall)(nil)
