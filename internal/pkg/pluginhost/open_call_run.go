package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

const (
	// callSettleTimeout 是插件返回结果后等待它声明的其余消息到齐的时间。
	callSettleTimeout = 5 * time.Second
	// callWindDownTimeout 限制收尾的每一步（告知原因、送出取消），不响应的插件不能拖住更新。
	callWindDownTimeout = 2 * time.Second
	// callInFlightTimeout 是告知原因那一步里留给在途消息与回执的时间，余下的留给结束原因本身。
	callInFlightTimeout = time.Second
)

// callOpenMeta 是打开调用时随 tools/call 的 _meta 告诉插件的内容。
type callOpenMeta struct {
	ID              string `json:"id"`
	MaxMessageBytes int    `json:"maxMessageBytes"`
	WindowBytes     int    `json:"windowBytes"`
	WindowMessages  int    `json:"windowMessages"`
	MaxResultBytes  int    `json:"maxResultBytes"`
}

// receiveArgs 是调用 agentre_receive 的参数。
type receiveArgs struct {
	Call     string      `json:"call"`
	Messages []string    `json:"messages,omitempty"`
	Consumed *callVolume `json:"consumed,omitempty"`
	End      *receiveEnd `json:"end,omitempty"`
}

type receiveEnd struct {
	Reason CallEndReason `json:"reason"`
}

// openCallRun 把一次 PluginCall 接到插件的 MCP 连接上，直到结束并归还连接。
type openCallRun struct {
	host        *Host
	ctx         context.Context
	call        *PluginCall
	entry       *pluginEntry
	cg          *connGroup
	sc          *serverConn
	tool        string
	params      *mcp.CallToolParams
	resourceURI string
}

type callReply struct {
	res *mcp.CallToolResult
	err error
}

func (r *openCallRun) loop() {
	defer r.host.releaseConnGroup(r.entry, r.cg)
	defer r.cg.openCalls.remove(r.call)
	stopWatch := context.AfterFunc(r.ctx, r.call.Cancel)
	defer stopWatch()
	// 打开期间已被停用或取消的，不必再送给插件。
	select {
	case <-r.call.ended:
		return
	default:
	}

	// 主调用在插件得知结束原因之后才取消；收发协程不再取新内容，但先送完手上的。
	mainCtx, cancelMain := context.WithCancel(context.WithoutCancel(r.ctx))
	defer cancelMain()
	pumpCtx, cancelPumps := context.WithCancel(mainCtx)
	defer cancelPumps()

	reply := make(chan callReply, 1)
	trace := newToolCallTrace(r.call.attachSession)
	main := r.spawn(func() {
		res, err := r.host.callServerToolParams(mainCtx, r.entry, r.cg, r.sc, r.params, trace)
		reply <- callReply{res, err}
	})
	var pumps []<-chan struct{}
	if r.call.held {
		pumps = append(pumps,
			r.spawn(func() { r.pumpMessages(pumpCtx) }),
			r.spawn(func() { r.pumpReceipts(pumpCtx) }))
	}

	replied := r.awaitEnd(reply)
	running := append(pumps, main)
	end, _ := r.call.Outcome()
	if !replied && !end.severed && r.call.attachedSession() != nil {
		if r.call.held {
			r.noticeEnd(mainCtx, end.Reason, pumps, cancelPumps)
		}
		// 归还连接后宿主可能马上关闭会话，那时取消通知就发不出去了。
		if r.sc.typ == pluginspec.ServerTypeHTTP {
			running = append(running, trace.cancelSent)
		}
	}
	trace.canceling.Store(true)
	cancelMain()
	waitWithin(callWindDownTimeout, running...)
	if end.Reason != CallEndResult && end.Reason != CallEndCanceled && end.Reason != CallEndUIClosed {
		r.entry.appendLog(fmt.Sprintf("call %s ended: %s %s", r.tool, end.Reason, end.Message))
	}
}

// spawn 运行一次可能卡住的 SDK 调用。stdio 插件停止读取时，SDK 的写入不理会 ctx，直到进程停止才返回，
// 所以收尾只限时等待，余下的在关闭连接时收回。
func (r *openCallRun) spawn(fn func()) <-chan struct{} {
	done := make(chan struct{})
	if !r.cg.goBG(func() {
		defer close(done)
		fn()
	}) {
		close(done)
	}
	return done
}

// waitWithin 最多等 d，报告是否全部完成。
func waitWithin(d time.Duration, done ...<-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for _, ch := range done {
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
	return true
}

// awaitEnd 等到调用结束，返回插件是否已经答复了 tools/call。
func (r *openCallRun) awaitEnd(reply <-chan callReply) (replied bool) {
	restart := r.call.restart
	var restartDeadline, settleDeadline <-chan time.Time
	for {
		select {
		case <-r.call.ended:
			return replied
		case rep := <-reply:
			replied = true
			restart, restartDeadline = nil, nil
			r.settle(rep)
			settleDeadline = r.host.clock.After(callSettleTimeout)
		case <-restart:
			restart = nil
			restartDeadline = r.host.clock.After(r.host.openCallRestartGrace)
		case <-restartDeadline:
			r.call.finish(CallEnd{Reason: CallEndOutcomeUnknown, Message: "plugin restarted before the call finished"})
		case <-settleDeadline:
			r.call.abandonClaim()
		}
	}
}

// settle 把 tools/call 的答复变成结束；保持打开的调用还要等声明的消息到齐。
func (r *openCallRun) settle(rep callReply) {
	if rep.err != nil {
		r.call.finish(r.failure(rep.err))
		return
	}
	res, err := convertCallToolResult(rep.res, r.resourceURI)
	if err != nil {
		r.call.finish(CallEnd{Reason: CallEndPluginError, Message: "plugin returned an unreadable result"})
		return
	}
	if raw, merr := json.Marshal(res); merr != nil || len(raw) > r.call.limits.ResultBytes {
		r.call.finish(CallEnd{Reason: CallEndPluginError, Message: "result exceeds the size limit"})
		return
	}
	end := CallEnd{Reason: CallEndResult, Result: res}
	if !r.call.held || res.IsError {
		r.call.finish(end)
		return
	}
	count, ok := declaredMessageCount(rep.res.Meta)
	if !ok {
		r.call.finish(CallEnd{Reason: CallEndPluginError, Message: "result lacks the message count in _meta " + callMetaKey})
		return
	}
	r.call.claim(end, count)
}

func (r *openCallRun) pumpMessages(ctx context.Context) {
	for {
		batch, ok := r.call.takeOutbox()
		if !ok || !r.deliver(ctx, receiveArgs{Messages: batch}) {
			return
		}
		r.call.outboxAccepted(batch)
	}
}

// pumpReceipts 与 pumpMessages 分开：插件处理界面消息时可能正等着回执才能继续发送。
func (r *openCallRun) pumpReceipts(ctx context.Context) {
	for {
		receipt, ok := r.call.takeReceipt()
		if !ok || !r.deliver(ctx, receiveArgs{Consumed: &receipt}) {
			return
		}
	}
}

func (r *openCallRun) deliver(ctx context.Context, args receiveArgs) bool {
	err := r.callReceive(ctx, args)
	if err != nil {
		r.call.finish(r.failure(err))
	}
	return err == nil
}

// noticeEnd 停下收发，再把 Agentre 一侧决定的结束原因告诉插件，使它成为插件收到的最后一样东西。
// 正在途中的消息与回执先等插件收下，不答复就取消；连取消都停不下来的，后面的内容同样送不出去，不再告知。
func (r *openCallRun) noticeEnd(ctx context.Context, reason CallEndReason, pumps []<-chan struct{}, cancelPumps func()) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, callWindDownTimeout)
	defer cancel()
	if !waitWithin(callInFlightTimeout, pumps...) {
		cancelPumps()
		if !waitWithin(callWindDownTimeout-time.Since(started), pumps...) {
			return
		}
	}
	waitWithin(callWindDownTimeout-time.Since(started), r.spawn(func() {
		_ = r.callReceive(ctx, receiveArgs{End: &receiveEnd{Reason: reason}})
	}))
}

type receiveRefusedError struct{ text string }

func (e *receiveRefusedError) Error() string {
	return ReceiveToolName + " returned an error: " + e.text
}

func (r *openCallRun) callReceive(ctx context.Context, args receiveArgs) error {
	sess := r.call.attachedSession()
	if sess == nil {
		return nil
	}
	args.Call = r.call.id
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: ReceiveToolName, Arguments: args})
	if err != nil {
		return err
	}
	if res.IsError {
		text := ""
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(*mcp.TextContent); ok {
				text = tc.Text
			}
		}
		return &receiveRefusedError{text: text}
	}
	return nil
}

// failure 判断一次失败该算哪种结束。说明里只放插件自己的文字，不放连接错误原文，那里可能有内部地址。
func (r *openCallRun) failure(err error) CallEnd {
	if text, ok := pluginReplyText(err); ok {
		return CallEnd{Reason: CallEndPluginError, Message: r.entry.redact(text)}
	}
	r.entry.appendLog(fmt.Sprintf("call %s failed: %v", r.tool, err))
	if neverReachedPlugin(err) {
		return CallEnd{Reason: CallEndUnavailable, Message: "plugin is unavailable", severed: true}
	}
	if r.sc.typ != pluginspec.ServerTypeHTTP && !isStdioClosedError(err) {
		return CallEnd{Reason: CallEndPluginError, Message: "plugin returned an unreadable reply"}
	}
	return r.call.brokenEnd(r.sc.typ)
}

// brokenEnd 是连接断开时的结束：普通调用可能已经执行，只能说结果未知。
func (c *PluginCall) brokenEnd(serverType string) CallEnd {
	switch {
	case !c.held:
		return CallEnd{Reason: CallEndOutcomeUnknown, Message: "connection to the plugin was lost before it answered", severed: true}
	case serverType == pluginspec.ServerTypeHTTP:
		return CallEnd{Reason: CallEndConnectionLost, Message: "connection to the plugin was lost", severed: true}
	default:
		return CallEnd{Reason: CallEndPluginExited, Message: "plugin process exited", severed: true}
	}
}

func declaredMessageCount(meta mcp.Meta) (int, bool) {
	fields, _ := meta[callMetaKey].(map[string]any)
	n, ok := fields["messages"].(float64)
	if !ok || n < 0 || n != float64(int(n)) {
		return 0, false
	}
	return int(n), true
}

// JSON-RPC 传输层自己合成的错误码；SDK 没有导出，用来与插件答复的错误区分。
const (
	rpcCodeConnClosing = -32004
	rpcCodeRejected    = -32005
)

// pluginReplyText 取出插件明确答复的错误文字。
func pluginReplyText(err error) (string, bool) {
	var refused *receiveRefusedError
	if errors.As(err, &refused) {
		return refused.Error(), true
	}
	var wire *jsonrpc.Error
	if errors.Is(err, mcp.ErrConnectionClosed) || !errors.As(err, &wire) ||
		wire.Code == rpcCodeConnClosing || wire.Code == rpcCodeRejected {
		return "", false
	}
	return wire.Message, true
}

// neverReachedPlugin 只在能证明插件没有收到请求时为真。
func neverReachedPlugin(err error) bool {
	var auth *httpAuthError
	if errors.Is(err, ErrUnavailable) || errors.As(err, &auth) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func isStdioClosedError(err error) bool {
	var pathErr *fs.PathError
	return errors.Is(err, mcp.ErrConnectionClosed) || errors.As(err, &pathErr)
}

// toolCallTrace 记录一次 tools/call 在 HTTP 上的去向。
type toolCallTrace struct {
	attach func(*mcp.ClientSession)
	// mayHaveRun 表示请求可能已被插件服务执行。会话失效的错误也会落到同一会话上正在执行的
	// 其他调用头上，只有自己的请求被拒收才能补发。
	mayHaveRun atomic.Bool
	// canceling 之后送出的取消通知经 cancelSent 得知；SDK 在后台发它，随即关闭会话会让它发不出去。
	canceling  atomic.Bool
	cancelOnce sync.Once
	cancelSent chan struct{}
}

type toolCallTraceKey struct{}

func newToolCallTrace(attach func(*mcp.ClientSession)) *toolCallTrace {
	return &toolCallTrace{attach: attach, cancelSent: make(chan struct{})}
}

// setSession 在每次发出前给出承载它的会话；请求确定没有执行时给出 nil，会话失效便与它无关。
func (t *toolCallTrace) setSession(sess *mcp.ClientSession) {
	if t.attach != nil {
		t.attach(sess)
	}
}

func traceHTTPSend(req *http.Request, resp *http.Response, err error) {
	trace, ok := req.Context().Value(toolCallTraceKey{}).(*toolCallTrace)
	if !ok || req.Method != http.MethodPost {
		return
	}
	// 取消通知沿用调用的 ctx 值但不随它取消，据此与 tools/call 本身区分。
	if trace.canceling.Load() && req.Context().Err() == nil {
		trace.cancelOnce.Do(func() { close(trace.cancelSent) })
	}
	switch {
	case err != nil && neverReachedPlugin(err), err == nil && resp.StatusCode == http.StatusNotFound:
		trace.setSession(nil)
	case err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400:
		// 重定向之后的请求会再经过这里。
	default:
		trace.mayHaveRun.Store(true)
	}
}

// retireKind 是一代连接停止服务的方式，数值大的优先；零值表示仍在服务。
type retireKind int

const (
	// retireRestart：保持打开的立即结束，普通调用再等一段时间。
	retireRestart retireKind = iota + 1
	// retireStop：全部立即结束。
	retireStop
	// retireDisable：同上，因为插件被停用或卸载。
	retireDisable
)

// openCallSet 是一代连接上经界面打开的调用。打开与停用并发时，晚登记的调用也要得到同样的处理。
type openCallSet struct {
	mu      sync.Mutex
	calls   map[string]*PluginCall
	change  chan struct{} // 有调用移除时关闭并换新
	retired retireKind
	reason  string
}

func newOpenCallSet() *openCallSet {
	return &openCallSet{calls: make(map[string]*PluginCall), change: make(chan struct{})}
}

func (s *openCallSet) add(c *PluginCall) {
	s.mu.Lock()
	s.calls[c.id] = c
	kind, reason := s.retired, s.reason
	s.mu.Unlock()
	c.retire(kind, reason)
}

func (s *openCallSet) remove(c *PluginCall) {
	s.mu.Lock()
	delete(s.calls, c.id)
	close(s.change)
	s.change = make(chan struct{})
	s.mu.Unlock()
}

// waitEmpty 等全部调用收尾；每个调用的收尾都有时限。
func (s *openCallSet) waitEmpty(ctx context.Context) {
	for {
		s.mu.Lock()
		left, ch := len(s.calls), s.change
		s.mu.Unlock()
		if left == 0 {
			return
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
	}
}

func (s *openCallSet) snapshot() []*PluginCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := make([]*PluginCall, 0, len(s.calls))
	for _, c := range s.calls {
		calls = append(calls, c)
	}
	return calls
}

func (s *openCallSet) retire(kind retireKind, reason string) {
	s.mu.Lock()
	if kind > s.retired {
		s.retired, s.reason = kind, reason
	}
	s.mu.Unlock()
	for _, c := range s.snapshot() {
		c.retire(kind, reason)
	}
}

// endSession 结束承载在某个失效会话上的调用，它们不会再有答复。
func (s *openCallSet) endSession(sess *mcp.ClientSession, serverType string) {
	for _, c := range s.snapshot() {
		if c.attachedSession() == sess {
			c.finish(c.brokenEnd(serverType))
		}
	}
}

func (s *openCallSet) dispatchProgress(p *mcp.ProgressNotificationParams) {
	id, _ := p.ProgressToken.(string)
	s.mu.Lock()
	c := s.calls[id]
	s.mu.Unlock()
	if c != nil {
		c.onProgress(p)
	}
}

func (c *PluginCall) retire(kind retireKind, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case kind == retireDisable:
		c.finishLocked(CallEnd{Reason: CallEndDisabled, Message: reason})
	case kind == retireStop:
		c.finishLocked(CallEnd{Reason: CallEndUnavailable, Message: reason})
	case kind == retireRestart && c.held:
		c.finishLocked(CallEnd{Reason: CallEndRestarted, Message: reason})
	case kind == retireRestart:
		select {
		case <-c.restart:
		default:
			close(c.restart)
		}
	}
}
