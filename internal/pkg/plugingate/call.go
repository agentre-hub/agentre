package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// CallCode 是界面发起的插件调用的稳定结果码：打不开、发不出与结束共用这一张表，
// 插件界面与设备部分看到的是同样的取值。
type CallCode string

// 结束的原因；带 * 的也可能在打开时返回。
const (
	// CallResult 表示插件返回了结果（含 isError 的结果）。
	CallResult = CallCode(pluginhost.CallEndResult)
	// CallCanceled 表示打开者取消了调用。*
	CallCanceled = CallCode(pluginhost.CallEndCanceled)
	// CallUIClosed 表示界面已关闭或切走。*
	CallUIClosed = CallCode(pluginhost.CallEndUIClosed)
	// CallDisabled 表示插件已停用或卸载。*
	CallDisabled = CallCode(pluginhost.CallEndDisabled)
	// CallToolOff 表示工具已被用户关闭。*
	CallToolOff = CallCode(pluginhost.CallEndToolOff)
	// CallRestarted 表示插件因更新、改配置或重新登录而重启。
	CallRestarted = CallCode(pluginhost.CallEndRestarted)
	// CallOverflow 表示插件不等回执继续发送，来不及处理。
	CallOverflow = CallCode(pluginhost.CallEndOverflow)
	// CallPluginExited 表示保持打开期间插件进程退出。
	CallPluginExited = CallCode(pluginhost.CallEndPluginExited)
	// CallConnectionLost 表示保持打开期间连接中断。
	CallConnectionLost = CallCode(pluginhost.CallEndConnectionLost)
	// CallOutcomeUnknown 表示普通调用可能已经执行但拿不到结果，不能自动重试。*
	CallOutcomeUnknown = CallCode(pluginhost.CallEndOutcomeUnknown)
	// CallPluginError 表示插件出错或违反约定。*
	CallPluginError = CallCode(pluginhost.CallEndPluginError)
	// CallUnavailable 表示插件未就绪。*
	CallUnavailable = CallCode(pluginhost.CallEndUnavailable)
	// CallDeviceOffline 表示执行设备不在线。*
	CallDeviceOffline CallCode = "device_offline"
)

// 只在打开时返回的错误。
const (
	// CallSessionReadOnly 表示会话只读、已归档或不存在。
	CallSessionReadOnly CallCode = "session_read_only"
	// CallNotClaimed 表示这个插件当前没有接管发起调用的内容。
	CallNotClaimed CallCode = "not_claimed"
	// CallToolNotFound 表示插件没有这个工具，或它不供界面使用。
	CallToolNotFound CallCode = "tool_not_found"
	// CallNeedsUser 表示这个工具要有真实点击或按键才能调用。
	CallNeedsUser CallCode = "user_activation_required"
	// CallInvalidArgs 表示参数不完整或不是 JSON 对象。
	CallInvalidArgs CallCode = "invalid_tool_args"
	// CallArgsTooLarge 表示参数超过上限。
	CallArgsTooLarge CallCode = "tool_args_too_large"
	// CallTooMany 表示同时打开的调用过多。
	CallTooMany CallCode = "too_many_calls"
	// CallDuplicate 表示同一连接上已有相同标识的调用。
	CallDuplicate CallCode = "duplicate_call"
	// CallUnsupportedOption 表示打开时带了不认识的选项。
	CallUnsupportedOption CallCode = "unsupported_option"
	// CallPageRefused 表示插件自带页面不能发起这次调用：来源无效、跨插件，或插件更新后的旧页面。
	CallPageRefused CallCode = "page_refused"
)

// 只在发送时返回的错误；这条消息没有发出，调用不受影响。
const (
	// CallNotOpen 表示调用不存在或已经结束。
	CallNotOpen CallCode = "call_not_open"
	// CallNotHeldOpen 表示工具只返回一个结果，不接收消息。
	CallNotHeldOpen CallCode = "call_not_held_open"
	// CallMessageTooLarge 表示单条消息超过上限。
	CallMessageTooLarge CallCode = "call_message_too_large"
	// CallInvalidMessage 表示消息不是合法的 UTF-8 文字。
	CallInvalidMessage CallCode = "invalid_call_message"
	// CallBinaryUnsupported 表示消息不是文字；现在只支持文字。
	CallBinaryUnsupported CallCode = "binary_unsupported"
)

// CallError 是打开或发送失败的原因。Message 可以交给插件，不含内部地址与密钥。
type CallError struct {
	Code    CallCode
	Message string
	// cause 只进日志；读取授权失败这类宿主自己的错误放在这里。
	cause error
}

func (e *CallError) Error() string { return e.Message }

func (e *CallError) Unwrap() error { return e.cause }

func refuse(code CallCode, message string) *CallError {
	return &CallError{Code: code, Message: message}
}

// 界面插件与插件自带页面的上限。SurfaceConnectionWindow* 由一条设备连接上的全部调用共用。
const (
	SurfaceConnectionWindowBytes    = 4 << 20
	SurfaceConnectionWindowMessages = 64

	MaxSurfaceCallArgsBytes    = 1 << 20
	MaxSurfaceCallResultBytes  = 1 << 20
	MaxSurfaceCallMessageBytes = 256 << 10
	SurfaceCallWindowBytes     = 1 << 20
	SurfaceCallWindowMessages  = 16
	MaxPageCallArgsBytes       = 64 << 10
	MaxCallsPerContent         = 8
	MaxCallsPerConnection      = 64
)

var surfaceCallLimits = pluginhost.CallLimits{
	ArgsBytes:      MaxSurfaceCallArgsBytes,
	ResultBytes:    MaxSurfaceCallResultBytes,
	MessageBytes:   MaxSurfaceCallMessageBytes,
	WindowBytes:    SurfaceCallWindowBytes,
	WindowMessages: SurfaceCallWindowMessages,
}

// CallMessageText 是目前唯一支持的消息类型。
const CallMessageText = "text"

// CallMessage 是保持打开期间的一条消息。
type CallMessage struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

// CallEnd 是调用唯一的结束。ResultJSON 是 MCP tools/call 的结果，仅在 Reason 为 CallResult 时有值。
type CallEnd struct {
	Reason     CallCode
	Message    string
	ResultJSON json.RawMessage
	IsError    bool
}

// CallEvent 是 Call.Next 的一项：End 为 nil 时是插件发来的一条消息。
type CallEvent struct {
	Message CallMessage
	End     *CallEnd
}

// CallLimits 是打开后告诉界面的上限：单条消息，以及未确认内容的字节与条数（同时生效）。
type CallLimits struct {
	MessageBytes   int
	WindowBytes    int
	WindowMessages int
}

// Call 是一次已打开的调用，不区分处理它的是本机、固定设备还是会话所在的设备。
type Call interface {
	// HeldOpen 报告工具是否可以保持打开；不可以的只会得到一个结束。
	HeldOpen() bool
	// Limits 是这次调用的上限，由处理它的设备决定。
	Limits() CallLimits
	// Next 按序取下一条消息，取完后返回结束。取走即视为已处理，插件据此继续发送，
	// 所以还没有地方放时不要取。
	Next(ctx context.Context) (CallEvent, error)
	// Send 按序发一条消息；对方跟不上时等待。失败时返回 *CallError 或 ctx 的错误。
	Send(ctx context.Context, msg CallMessage) error
	// End 以给定原因结束调用；已经结束的不受影响。
	End(reason CallCode)
	// Done 在调用结束时关闭，不等消息被取完。
	Done() <-chan struct{}
	// Outcome 返回调用的结束；还没有结束时第二个值为 false。
	Outcome() (CallEnd, bool)
}

// CallHost 是在本机插件上打开调用的端口，*pluginhost.Host 直接满足该接口。
type CallHost interface {
	OpenCall(ctx context.Context, syncID, tool string, args json.RawMessage, opts pluginhost.OpenCallOptions) (*pluginhost.PluginCall, error)
}

// OpenCallRequest 描述一次由界面发起的调用。除 Tool、Arguments 与 Options 外都由 Agentre 填写，
// 不取自插件；Surface、Page 与 Pinned 恰好有一个。
type OpenCallRequest struct {
	// ConnectionID 标明请求来自哪条连接，CallID 在其中唯一。
	ConnectionID   string
	CallID         string
	ConversationID string
	PluginSyncID   string
	Tool           string
	Arguments      json.RawMessage
	// Options 是传输选项；目前没有任何选项，带了就拒绝。
	Options map[string]string

	Surface *CallSurface
	Page    *CallPage
	Pinned  *CallPinned
}

// CallSurface 说明调用来自哪一段被接管的内容。
type CallSurface struct {
	Claim syncwire.PluginUIClaim
	// ContentID 区分同一条连接上的各段内容，只用来限制每段内容同时打开的数量。
	ContentID string
	// UserActivated 表示由真实点击或按键引起，由显示界面的那一端判断。
	UserActivated bool
}

// CallPage 说明调用来自插件自带页面（MCP Apps）。
type CallPage struct {
	// CallID 是产出这个页面的那次工具调用。
	CallID string
}

// CallPinned 说明调用由执行会话的设备转来，本机是插件固定的设备。
type CallPinned struct {
	// UserActivated 表示由真实点击或按键引起。
	UserActivated bool
}

// OpenCall 是界面调用插件的唯一入口：执行会话的设备在这里核对权限，再交给本机插件或固定设备；
// 固定设备在这里再核对一遍它自己看得到的，然后交给本机插件。
// 返回错误表示没有打开，类型是 *CallError；打开之后的一切经 Call 得知，且恰好有一个结束。
// ctx 管整个调用，取消它等于以 CallCanceled 结束。
//
//   - 界面插件：不需要会话的 agent 获得授权，也不审批。
//   - 插件自带页面：核对来源、版本与授权，按档位审批。审批在打开之后进行，拒绝以 isError 的结果结束。
//   - 别的设备转来的：见 openPinnedCall。
func (g *Gate) OpenCall(ctx context.Context, req OpenCallRequest) (Call, error) {
	rec := &callRecord{OpenCallRequest: req, start: time.Now()}
	call, err := g.openCall(ctx, rec)
	if err == nil {
		return call, nil
	}
	refused := AsCallError(err)
	rec.log(ctx, refused.Code, refused.cause)
	return nil, refused
}

func (g *Gate) openCall(ctx context.Context, rec *callRecord) (Call, error) {
	req := rec.OpenCallRequest
	if len(req.Options) > 0 {
		return nil, refuse(CallUnsupportedOption, "不支持这个调用选项")
	}
	origins := 0
	for _, present := range []bool{req.Surface != nil, req.Page != nil, req.Pinned != nil} {
		if present {
			origins++
		}
	}
	if req.ConnectionID == "" || req.CallID == "" || req.PluginSyncID == "" || req.Tool == "" || origins != 1 {
		return nil, refuse(CallInvalidArgs, "参数不完整")
	}
	entry, ctx, err := g.calls.reserve(ctx, req)
	if err != nil {
		return nil, err
	}
	var call Call
	switch {
	case req.Page != nil:
		call, err = g.openPageCall(ctx, rec)
	case req.Pinned != nil:
		call, err = g.openPinnedCall(ctx, rec)
	default:
		call, err = g.openSurfaceCall(ctx, rec)
	}
	if err == nil {
		err = entry.attach(call)
	}
	if err != nil {
		entry.release()
		if ending := entry.endingReason(); ending != "" {
			return nil, refuse(ending, "调用已结束")
		}
		return nil, err
	}
	go func() {
		<-call.Done()
		entry.release()
		if end, ok := call.Outcome(); ok && req.Page == nil {
			rec.log(ctx, end.Reason, nil)
		}
	}()
	return call, nil
}

// EndRevokedCalls 在插件定义变化后，立即结束插件已停用或工具已关闭的界面调用。
// 正在打开的同样处理：调用先登记再读授权，两边不会互相错过。
func (g *Gate) EndRevokedCalls(ctx context.Context) {
	if g.grants == nil {
		return
	}
	for _, entry := range g.calls.revocable() {
		grant, ok, err := g.grants.Get(ctx, entry.req.PluginSyncID)
		if err != nil {
			logger.Ctx(ctx).Warn("plugingate.EndRevokedCalls: read plugin failed",
				zap.String("pluginSyncId", entry.req.PluginSyncID), zap.Error(err))
			continue
		}
		if refused := surfaceGrantRefusal(grant, ok, entry.req.Tool); refused != nil {
			entry.end(refused.Code)
		}
	}
}

// AsCallError 把任何错误归成稳定的结果码；认不出的原文只留给日志，它可能带有内部地址。
func AsCallError(err error) *CallError {
	var refused *CallError
	switch {
	case errors.As(err, &refused):
		return refused
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return refuse(CallCanceled, "调用已取消")
	case errors.Is(err, ErrDeviceOffline):
		return refuse(CallDeviceOffline, err.Error())
	case errors.Is(err, pluginhost.ErrToolNotFound):
		return refuse(CallToolNotFound, "工具不存在")
	case errors.Is(err, pluginhost.ErrCallArgsTooLarge):
		return refuse(CallArgsTooLarge, "参数超过上限")
	case errors.Is(err, pluginhost.ErrCallArgsInvalid):
		return refuse(CallInvalidArgs, "工具参数必须是 JSON 对象")
	case errors.Is(err, pluginhost.ErrUnavailable):
		return &CallError{Code: CallUnavailable, Message: "插件当前不可用", cause: err}
	default:
		return &CallError{Code: CallPluginError, Message: "插件出错", cause: err}
	}
}

// callRecord 是一次请求与写日志时要用到的事实。
type callRecord struct {
	OpenCallRequest
	start time.Time
	// pluginVersion 在读到插件定义之前为空。
	pluginVersion string
}

func (r *callRecord) log(ctx context.Context, outcome CallCode, cause error) {
	fields := []zap.Field{
		zap.String("pluginSyncId", r.PluginSyncID),
		zap.String("pluginVersion", r.pluginVersion),
		zap.String("tool", r.Tool),
		zap.String("conversationId", r.ConversationID),
		zap.String("callId", r.CallID),
		zap.Int64("durationMs", time.Since(r.start).Milliseconds()),
		zap.String("outcome", string(outcome)),
	}
	if r.Surface != nil {
		fields = append(fields, zap.String("surface", r.Surface.Claim.Placement+":"+r.Surface.Claim.Name))
	}
	if cause != nil {
		fields = append(fields, zap.Error(cause))
	}
	logger.Ctx(ctx).Info("plugingate.OpenCall: finished", fields...)
}

// callTable 登记正在打开与已打开的调用，按连接限制数量并拒绝重复标识。
type callTable struct {
	mu    sync.Mutex
	conns map[string]map[string]*callEntry
}

type callEntry struct {
	table  *callTable
	req    OpenCallRequest
	cancel context.CancelFunc

	mu     sync.Mutex
	call   Call     // 打开完成之前为 nil
	ending CallCode // 打开完成之前就要求结束的原因
}

func (t *callTable) reserve(ctx context.Context, req OpenCallRequest) (*callEntry, context.Context, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	calls := t.conns[req.ConnectionID]
	if _, dup := calls[req.CallID]; dup {
		return nil, nil, refuse(CallDuplicate, "调用标识重复")
	}
	sameContent := 0
	for _, other := range calls {
		if req.Surface != nil && other.req.Surface != nil &&
			other.req.ConversationID == req.ConversationID && other.req.Surface.ContentID == req.Surface.ContentID {
			sameContent++
		}
	}
	if len(calls) >= MaxCallsPerConnection || sameContent >= MaxCallsPerContent {
		return nil, nil, refuse(CallTooMany, "同时打开的调用过多")
	}
	callCtx, cancel := context.WithCancel(ctx)
	entry := &callEntry{table: t, req: req, cancel: cancel}
	if calls == nil {
		calls = make(map[string]*callEntry)
		if t.conns == nil {
			t.conns = make(map[string]map[string]*callEntry)
		}
		t.conns[req.ConnectionID] = calls
	}
	calls[req.CallID] = entry
	return entry, callCtx, nil
}

// revocable 给出除插件自带页面外的全部调用；页面调用经审批执行，不随授权变化中断。
func (t *callTable) revocable() []*callEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*callEntry
	for _, calls := range t.conns {
		for _, entry := range calls {
			if entry.req.Page == nil {
				out = append(out, entry)
			}
		}
	}
	return out
}

func (e *callEntry) release() {
	e.table.mu.Lock()
	calls := e.table.conns[e.req.ConnectionID]
	delete(calls, e.req.CallID)
	if len(calls) == 0 {
		delete(e.table.conns, e.req.ConnectionID)
	}
	e.table.mu.Unlock()
	e.cancel()
}

// attach 交出打开好的调用；打开期间已要求结束的，直接以那个原因结束它。
func (e *callEntry) attach(call Call) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ending != "" {
		call.End(e.ending)
		return refuse(e.ending, "调用已结束")
	}
	e.call = call
	return nil
}

func (e *callEntry) end(reason CallCode) {
	e.mu.Lock()
	call := e.call
	if call == nil && e.ending == "" {
		e.ending = reason
	}
	e.mu.Unlock()
	if call != nil {
		call.End(reason)
		return
	}
	e.cancel()
}

func (e *callEntry) endingReason() CallCode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ending
}

// hostCall 把本机插件上的调用接到 Call。
type hostCall struct{ call *pluginhost.PluginCall }

func (c hostCall) HeldOpen() bool { return c.call.HeldOpen() }
func (c hostCall) Limits() CallLimits {
	l := c.call.Limits()
	return CallLimits{MessageBytes: l.MessageBytes, WindowBytes: l.WindowBytes, WindowMessages: l.WindowMessages}
}
func (c hostCall) Done() <-chan struct{} { return c.call.Done() }
func (c hostCall) End(reason CallCode)   { c.call.End(pluginhost.CallEndReason(reason)) }

func (c hostCall) Next(ctx context.Context) (CallEvent, error) {
	ev, err := c.call.Next(ctx)
	if err != nil {
		return CallEvent{}, err
	}
	if ev.End != nil {
		end := hostCallEnd(*ev.End)
		return CallEvent{End: &end}, nil
	}
	return CallEvent{Message: CallMessage{Type: CallMessageText, Data: ev.Message}}, nil
}

func (c hostCall) Send(ctx context.Context, msg CallMessage) error {
	if msg.Type != CallMessageText {
		return refuse(CallBinaryUnsupported, "只支持文字消息")
	}
	err := c.call.Send(ctx, msg.Data)
	switch {
	case errors.Is(err, pluginhost.ErrCallEnded):
		return refuse(CallNotOpen, "调用已结束")
	case errors.Is(err, pluginhost.ErrCallNotHeldOpen):
		return refuse(CallNotHeldOpen, "这个工具不接收消息")
	case errors.Is(err, pluginhost.ErrCallMessageTooLarge):
		return refuse(CallMessageTooLarge, "消息超过上限")
	case errors.Is(err, pluginhost.ErrCallMessageNotText):
		return refuse(CallInvalidMessage, "消息不是合法的文字")
	default:
		return err
	}
}

func (c hostCall) Outcome() (CallEnd, bool) {
	end, ok := c.call.Outcome()
	if !ok {
		return CallEnd{}, false
	}
	return hostCallEnd(end), true
}

func hostCallEnd(end pluginhost.CallEnd) CallEnd {
	out := CallEnd{Reason: CallCode(end.Reason), Message: end.Message}
	if end.Reason == pluginhost.CallEndResult {
		// 大小已由 pluginhost 按上限核对，超出的以插件出错结束，这里不截断。
		res, raw := buildCappedToolResult(end.Result, 0)
		out.ResultJSON, out.IsError = raw, res.IsError
	}
	return out
}
