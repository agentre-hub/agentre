package pluginhost

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 保持打开的调用：插件作者的约定
//
// 一次调用就是一次标准的 MCP tools/call，只用到进度通知与同一个 server 上的第二个工具，
// 任何语言的 MCP SDK 都能实现。
//
//  1. 声明。工具的 _meta 写 {"agentre/call": {"holdOpen": true}}，并在同一个 server 上提供
//     名为 agentre_receive 的工具。没有这样声明的工具只能直接返回结果。
//  2. 打开。经界面打开时，tools/call 的 _meta 带 progressToken 与
//     {"agentre/call": {"id", "maxMessageBytes", "windowBytes", "windowMessages", "maxResultBytes"}}；
//     id 与 progressToken 相同。没有这一项说明是 agent 在调用，此时按普通工具直接返回。
//  3. 就绪。能接收界面消息后，发一条 progress 为 0、没有 message 的进度通知；
//     在此之前（或第一条消息之前）Agentre 不会送来界面的消息。只向外发送的工具可以省略。
//  4. 插件发给界面。每条消息是一次进度通知：message 是内容，progress 是从 1 开始连续递增的序号。
//     必须按序发送，单条不超过 maxMessageBytes（按 UTF-8 字节计）。
//  5. 回执。已发送而未收到回执的内容不能超过 windowBytes 与 windowMessages 中的任何一个；
//     超出仍继续发的，以 overflow 结束整个调用。
//  6. agentre_receive 的参数是 {"call": id}，外加下面之一：
//     "messages": 界面发来的消息，按序；工具返回即表示已收下，返回之前不会送来下一批；
//     "consumed": {"bytes", "messages"}，界面已处理的累计量，即第 5 条的回执；
//     "end": {"reason"}，Agentre 一侧结束了这次调用，随后会取消 tools/call。它总是最后送到；
//     在途的消息与回执先等工具返回，约一秒内不返回就取消那次接收。
//     消息与回执可能同时到达，处理消息时不能挡住回执。
//     call 不认识时说明那次调用已经结束，忽略并正常返回；返回错误会结束调用。
//  7. 正常结束。tools/call 返回结果，结果的 _meta 写 {"agentre/call": {"messages": n}}，
//     n 是发出的消息总数。MCP 不保证通知先于结果被处理，Agentre 靠它确认一条不少。
//     isError 的结果可以不写，但此时紧挨着它发出的消息可能来不及显示。

const (
	// ReceiveToolName 是插件接收界面消息、回执与结束原因的 MCP 工具名；它对 agent 与页面都不可见。
	ReceiveToolName = "agentre_receive"
	// callMetaKey 是工具声明、打开调用与最终结果三处 _meta 共用的键。
	callMetaKey = "agentre/call"
)

var (
	// ErrCallArgsInvalid 表示打开调用的参数不是合法 JSON。
	ErrCallArgsInvalid = errors.New("pluginhost: invalid call arguments")
	// ErrCallArgsTooLarge 表示打开调用的参数超过上限。
	ErrCallArgsTooLarge = errors.New("pluginhost: call arguments exceed size limit")
	// ErrCallMessageTooLarge 表示发往插件的单条消息超过上限；这条消息没有发出，调用继续。
	ErrCallMessageTooLarge = errors.New("pluginhost: call message exceeds size limit")
	// ErrCallMessageNotText 表示发往插件的消息不是合法 UTF-8 文字。
	ErrCallMessageNotText = errors.New("pluginhost: call message is not text")
	// ErrCallNotHeldOpen 表示工具没有声明可以保持打开，不能向它发消息。
	ErrCallNotHeldOpen = errors.New("pluginhost: tool does not stay open")
	// ErrCallEnded 表示调用已经结束，消息没有发出。
	ErrCallEnded = errors.New("pluginhost: call ended")
)

// CallLimits 是一次调用的上限，全部必须为正数；两个方向的消息各自适用同一组。
type CallLimits struct {
	ArgsBytes    int
	ResultBytes  int
	MessageBytes int
	// WindowBytes 与 WindowMessages 是未确认内容的上限，同时生效。
	WindowBytes    int
	WindowMessages int
}

// OpenCallOptions 是打开调用的选项。
type OpenCallOptions struct {
	Limits CallLimits
	// Admit 在取得连接之后、送给插件之前，按执行时那一版的工具决定放不放行；
	// 返回的错误原样交给 OpenCall 的调用者。nil 表示不检查。
	Admit func(tool Tool) error
}

func (l CallLimits) validate() error {
	if l.ArgsBytes <= 0 || l.ResultBytes <= 0 || l.MessageBytes <= 0 || l.WindowBytes < l.MessageBytes || l.WindowMessages <= 0 {
		return fmt.Errorf("pluginhost: invalid call limits %+v", l)
	}
	return nil
}

// CallEndReason 是调用结束的原因。
type CallEndReason string

const (
	// CallEndResult 表示插件返回了结果（含 isError 的结果）。
	CallEndResult CallEndReason = "result"
	// CallEndCanceled 表示打开者取消了调用。
	CallEndCanceled CallEndReason = "canceled"
	// CallEndUIClosed 表示打开它的界面已经关闭或切走。
	CallEndUIClosed CallEndReason = "ui_closed"
	// CallEndDisabled 表示插件被停用或卸载。
	CallEndDisabled CallEndReason = "disabled"
	// CallEndToolOff 表示工具被用户关闭。
	CallEndToolOff CallEndReason = "tool_off"
	// CallEndRestarted 表示插件因更新、改配置或重新登录而重启。
	CallEndRestarted CallEndReason = "restarted"
	// CallEndOverflow 表示插件不等回执继续发送，超出了打开时告知的上限。
	CallEndOverflow CallEndReason = "overflow"
	// CallEndPluginExited 表示保持打开期间插件进程退出。
	CallEndPluginExited CallEndReason = "plugin_exited"
	// CallEndConnectionLost 表示保持打开期间与插件服务的连接中断。
	CallEndConnectionLost CallEndReason = "connection_lost"
	// CallEndOutcomeUnknown 表示普通调用可能已经执行但拿不到结果，不能自动重试。
	CallEndOutcomeUnknown CallEndReason = "outcome_unknown"
	// CallEndPluginError 表示插件报错或违反了约定。
	CallEndPluginError CallEndReason = "plugin_error"
	// CallEndUnavailable 表示插件不可用：宿主关闭，或没有送达插件。
	CallEndUnavailable CallEndReason = "unavailable"
)

// CallEnd 是调用唯一的结束；Result 仅在 Reason 为 CallEndResult 时有值。
type CallEnd struct {
	Reason  CallEndReason
	Message string
	Result  *Result

	// severed 表示插件已经够不着，不再尝试把结束告诉它。
	severed bool
}

// CallEvent 是 PluginCall.Next 的一项：End 为 nil 时是插件发来的一条消息。
type CallEvent struct {
	Message string
	End     *CallEnd
}

// callVolume 是一段内容的大小与条数。
type callVolume struct {
	Bytes    int `json:"bytes"`
	Messages int `json:"messages"`
}

func (v callVolume) plus(o callVolume) callVolume {
	return callVolume{Bytes: v.Bytes + o.Bytes, Messages: v.Messages + o.Messages}
}

func (v callVolume) minus(o callVolume) callVolume {
	return callVolume{Bytes: v.Bytes - o.Bytes, Messages: v.Messages - o.Messages}
}

func (l CallLimits) windowFits(v callVolume) bool {
	return v.Bytes <= l.WindowBytes && v.Messages <= l.WindowMessages
}

func volumeOf(messages ...string) callVolume {
	v := callVolume{Messages: len(messages)}
	for _, m := range messages {
		v.Bytes += len(m)
	}
	return v
}

// PluginCall 是一次经界面打开的插件调用。调用者用 Next 取到结束为止；不再需要时用 Cancel
// 或取消打开时的 ctx 结束它，否则保持打开的调用会一直占着插件连接。
type PluginCall struct {
	id     string
	held   bool
	limits CallLimits

	mu     sync.Mutex
	change chan struct{} // 状态变化时关闭并换新

	// 插件 → 界面。received ≥ consumed ≥ reported，差额就是占用的上限。
	inbox    []string
	received callVolume
	consumed callVolume
	reported callVolume
	ready    bool

	// 界面 → 插件。outstanding 含排队与已送出但插件尚未收下的。
	outbox      []string
	outstanding callVolume

	// claimed 在插件已返回结果、但声明的消息还没到齐时保存那个结果。
	claimed      *CallEnd
	claimedCount int

	end     *CallEnd
	ended   chan struct{}
	restart chan struct{}
	// session 是承载这次调用的 MCP 会话；宿主弃用某个会话时据此找到受影响的调用。
	session *mcp.ClientSession
}

func newPluginCall(held bool, limits CallLimits) *PluginCall {
	return &PluginCall{
		id:      rand.Text(),
		held:    held,
		limits:  limits,
		change:  make(chan struct{}),
		ended:   make(chan struct{}),
		restart: make(chan struct{}),
	}
}

// HeldOpen 报告工具是否声明了可以保持打开；不可以的只会得到一个结束。
func (c *PluginCall) HeldOpen() bool { return c.held }

// Limits 是打开时给定的上限。
func (c *PluginCall) Limits() CallLimits { return c.limits }

// Next 按发出的顺序取下一条插件消息；消息全部取完后返回结束，此后一直返回同一个结束。
// 取走即视为已处理，由此腾出插件可以继续发送的空间。
func (c *PluginCall) Next(ctx context.Context) (CallEvent, error) {
	for {
		c.mu.Lock()
		if len(c.inbox) > 0 {
			msg := c.inbox[0]
			c.inbox = c.inbox[1:]
			c.consumed = c.consumed.plus(volumeOf(msg))
			c.broadcastLocked()
			c.mu.Unlock()
			return CallEvent{Message: msg}, nil
		}
		if c.end != nil {
			end := *c.end
			c.mu.Unlock()
			return CallEvent{End: &end}, nil
		}
		ch := c.change
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return CallEvent{}, ctx.Err()
		}
	}
}

// Send 把一条消息排进发往插件的队列；插件未收下的内容达到上限时等待。
// 返回 nil 只表示已按序排队，调用提前结束时排队的消息不再送出。
func (c *PluginCall) Send(ctx context.Context, message string) error {
	if !c.held {
		return ErrCallNotHeldOpen
	}
	if len(message) > c.limits.MessageBytes {
		return ErrCallMessageTooLarge
	}
	if !utf8.ValidString(message) {
		return ErrCallMessageNotText
	}
	for {
		c.mu.Lock()
		if c.end != nil {
			c.mu.Unlock()
			return ErrCallEnded
		}
		if next := c.outstanding.plus(volumeOf(message)); c.limits.windowFits(next) {
			c.outbox = append(c.outbox, message)
			c.outstanding = next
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

// Cancel 取消调用；已经结束的不受影响。
func (c *PluginCall) Cancel() { c.End(CallEndCanceled) }

// End 由打开者一侧结束调用，插件会得知原因；已经结束的不受影响。
func (c *PluginCall) End(reason CallEndReason) {
	c.finish(CallEnd{Reason: reason})
}

// Done 在调用结束时关闭；此时可能还有消息等着 Next 取走。
func (c *PluginCall) Done() <-chan struct{} { return c.ended }

// Outcome 返回调用的结束；还没有结束时第二个值为 false。
func (c *PluginCall) Outcome() (CallEnd, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.end == nil {
		return CallEnd{}, false
	}
	return *c.end, true
}

func (c *PluginCall) broadcastLocked() {
	close(c.change)
	c.change = make(chan struct{})
}

func (c *PluginCall) finish(end CallEnd) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishLocked(end)
}

// finishLocked 只认第一个结束。
func (c *PluginCall) finishLocked(end CallEnd) {
	if c.end != nil {
		return
	}
	c.end = &end
	c.outbox = nil
	close(c.ended)
	c.broadcastLocked()
}

// breachLocked 以插件违反约定结束调用。
func (c *PluginCall) breachLocked(format string, args ...any) {
	c.finishLocked(CallEnd{Reason: CallEndPluginError, Message: fmt.Sprintf(format, args...)})
}

// onProgress 处理插件的一条进度通知。它在 SDK 逐条派发通知的协程上运行，不能等待任何东西。
func (c *PluginCall) onProgress(p *mcp.ProgressNotificationParams) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.end != nil {
		return
	}
	if p.Progress == 0 {
		c.ready = true
		c.broadcastLocked()
		return
	}
	if want := c.received.Messages + 1; p.Progress != float64(want) {
		c.breachLocked("message %v is out of order, want %d", p.Progress, want)
		return
	}
	if len(p.Message) > c.limits.MessageBytes {
		c.breachLocked("message of %d bytes exceeds the size limit", len(p.Message))
		return
	}
	received := c.received.plus(volumeOf(p.Message))
	if !c.limits.windowFits(received.minus(c.reported)) {
		c.finishLocked(CallEnd{Reason: CallEndOverflow, Message: "plugin kept sending without waiting for receipts"})
		return
	}
	c.received = received
	c.ready = true
	c.inbox = append(c.inbox, p.Message)
	c.settleClaimLocked()
	c.broadcastLocked()
}

// claim 记下插件的结果，等它声明的消息到齐后才算结束。
func (c *PluginCall) claim(end CallEnd, count int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claimed, c.claimedCount = &end, count
	c.settleClaimLocked()
}

func (c *PluginCall) settleClaimLocked() {
	if c.claimed == nil || c.received.Messages < c.claimedCount {
		return
	}
	if c.received.Messages > c.claimedCount {
		c.breachLocked("result declares %d messages but %d were sent", c.claimedCount, c.received.Messages)
		return
	}
	c.finishLocked(*c.claimed)
}

func (c *PluginCall) abandonClaim() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.breachLocked("result declares %d messages but only %d arrived", c.claimedCount, c.received.Messages)
}

func (c *PluginCall) attachSession(sess *mcp.ClientSession) {
	c.mu.Lock()
	c.session = sess
	c.mu.Unlock()
}

func (c *PluginCall) attachedSession() *mcp.ClientSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// takeOutbox 等到有可以送给插件的消息；调用结束后返回 false。
func (c *PluginCall) takeOutbox() ([]string, bool) {
	for {
		c.mu.Lock()
		if c.end != nil {
			c.mu.Unlock()
			return nil, false
		}
		if c.ready && len(c.outbox) > 0 {
			batch := c.outbox
			c.outbox = nil
			c.mu.Unlock()
			return batch, true
		}
		ch := c.change
		c.mu.Unlock()
		<-ch
	}
}

func (c *PluginCall) outboxAccepted(batch []string) {
	c.mu.Lock()
	c.outstanding = c.outstanding.minus(volumeOf(batch...))
	c.broadcastLocked()
	c.mu.Unlock()
}

// takeReceipt 等到有新的处理进度要告诉插件；连续的进度自然合并成一个累计值。
func (c *PluginCall) takeReceipt() (callVolume, bool) {
	for {
		c.mu.Lock()
		if c.end != nil {
			c.mu.Unlock()
			return callVolume{}, false
		}
		if c.consumed != c.reported {
			c.reported = c.consumed
			receipt := c.reported
			c.mu.Unlock()
			return receipt, true
		}
		ch := c.change
		c.mu.Unlock()
		<-ch
	}
}

// OpenCall 打开一次插件调用。返回错误表示没有送到插件；此后的一切都经 PluginCall 得知，且恰好有一个结束。
// ctx 管整个调用，取消它等于 Cancel。结果未知时不会自动重试。
func (h *Host) OpenCall(ctx context.Context, syncID, tool string, args json.RawMessage, opts OpenCallOptions) (*PluginCall, error) {
	if err := opts.Limits.validate(); err != nil {
		return nil, err
	}
	if len(args) > opts.Limits.ArgsBytes {
		return nil, ErrCallArgsTooLarge
	}
	argObj, err := parseToolArguments(args)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCallArgsInvalid, err)
	}

	cg, entry, err := h.acquireConnGroup(ctx, syncID)
	if err != nil {
		return nil, err
	}
	run, err := h.prepareOpenCall(ctx, entry, cg, tool, argObj, opts)
	if err != nil {
		h.releaseConnGroup(entry, cg)
		return nil, err
	}
	cg.openCalls.add(run.call)
	if !cg.goBG(run.loop) {
		cg.openCalls.remove(run.call)
		h.releaseConnGroup(entry, cg)
		return nil, &UnavailableError{SyncID: syncID, State: entry.snapshotStatus().State, Reason: "server closed"}
	}
	return run.call, nil
}

func (h *Host) prepareOpenCall(ctx context.Context, entry *pluginEntry, cg *connGroup, tool string, argObj any, opts OpenCallOptions) (*openCallRun, error) {
	limits := opts.Limits
	entry.mu.Lock()
	route, ok := entry.routes[tool]
	listed := slices.IndexFunc(entry.status.Tools, func(t Tool) bool { return t.Name == tool })
	var meta Tool
	if listed >= 0 {
		meta = entry.status.Tools[listed]
	}
	receivable := false
	for _, r := range entry.routes {
		receivable = receivable || (r.serverName == route.serverName && r.originalName == ReceiveToolName)
	}
	entry.mu.Unlock()
	if !ok || listed < 0 || isHostOnlyTool(route.originalName) {
		return nil, fmt.Errorf("%w: %s", ErrToolNotFound, tool)
	}
	if opts.Admit != nil {
		if err := opts.Admit(meta); err != nil {
			return nil, err
		}
	}
	unavailable := func(reason string) error {
		return &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: reason}
	}
	sc, ok := cg.servers[route.serverName]
	if !ok {
		return nil, unavailable("server not connected")
	}
	if route.holdOpen && !receivable {
		return nil, unavailable("plugin does not expose " + ReceiveToolName)
	}

	call := newPluginCall(route.holdOpen, limits)
	params := &mcp.CallToolParams{Name: route.originalName, Arguments: argObj}
	if call.held {
		params.Meta = mcp.Meta{callMetaKey: callOpenMeta{
			ID:              call.id,
			MaxMessageBytes: limits.MessageBytes,
			WindowBytes:     limits.WindowBytes,
			WindowMessages:  limits.WindowMessages,
			MaxResultBytes:  limits.ResultBytes,
		}}
		params.SetProgressToken(call.id)
	}
	return &openCallRun{
		host: h, ctx: ctx, call: call, entry: entry, cg: cg, sc: sc,
		tool: tool, params: params, resourceURI: route.resourceURI,
	}, nil
}
