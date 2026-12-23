package plugin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 桌面端窗口与插件调用之间的约定（绑定在 internal/app/plugin_call.go）
//
//  1. 页面加载。脚本载入时调一次 AttachPluginCallPage，得到这次加载的标识。它同时以 ui_closed
//     结束上一次加载留下的调用；重新加载后不调它，旧的调用会一直开着。
//  2. 打开。OpenPluginCall 带上 pageId 与界面生成的 callId（uuid，不能用插件给的标识）。
//     reject 表示没有打开，也不会有任何事件；resolve 之后恰好有一个结束事件。
//     打开可能要等插件启动，期间就可以 CancelPluginCall，此时 reject 的码是取消的原因。
//  3. 监听。事件名是 "plugin:call:" + callId，一次调用一条，载荷是 PluginCallEvent；seq 从 1 起连续，
//     最后一个带 end。监听登记好之后调 AckPluginCall(callId, 0)，在此之前不发任何事件，
//     所以先打开后监听也不会丢。
//  4. 确认。处理完 seq 及以前的全部事件后调 AckPluginCall(callId, seq)，可以隔几条确认一次。
//     没确认的消息达到 16 条或 1 MB 就停发，插件也跟着停下，只影响这一次调用；不确认就收不到后面的。
//  5. 发送。SendPluginCall 在可以接着发下一条时返回。上一条返回之前不能发下一条，
//     否则被拒（send_in_progress）：窗口并发送来的请求没有先后可言。
//  6. 取消。CancelPluginCall(callId, uiClosed)：用户取消传 false，界面卸载或切走会话传 true。
//     还没发出的消息不再发，立即发出结束，不必先确认。
//  7. 拒绝与发送失败都以 "agentre-plugin:<码> <说明>" 抛出，码的全集是 plugingate.CallCode。

// PluginCallEventPrefix 加上 callId 就是一次调用的事件名。
const PluginCallEventPrefix = "plugin:call:"

// callSendInProgress 表示上一条还没有返回就又发了一条；这条消息没有发出。
const callSendInProgress plugingate.CallCode = "send_in_progress"

// desktopWindowConnection 是本窗口在闸门里的连接标识；窗口只有一个。
const desktopWindowConnection = "desktop-window"

// PluginCallSurface 说明调用来自哪一段被接管的内容。
type PluginCallSurface struct {
	Placement string `json:"placement"`
	Name      string `json:"name"`
	// ContentID 区分各段内容，同一段内容每次都要相同。
	ContentID string `json:"contentId"`
}

// OpenPluginCallInput 是界面插件打开一次调用的请求。Tool 与 Arguments 来自插件界面，其余由宿主填写。
type OpenPluginCallInput struct {
	PageID         string            `json:"pageId"`
	CallID         string            `json:"callId"`
	ConversationID string            `json:"conversationId"`
	PluginSyncID   string            `json:"pluginSyncId"`
	Surface        PluginCallSurface `json:"surface"`
	Tool           string            `json:"tool"`
	Arguments      json.RawMessage   `json:"arguments,omitempty"`
	// UserActivated 表示由真实点击或按键引起，由隔离框外层判断。
	UserActivated bool              `json:"userActivated,omitempty"`
	Options       map[string]string `json:"options,omitempty"`
	// DeviceFingerprint 只在本机没有这个会话时填写，是执行它的设备。
	DeviceFingerprint string `json:"deviceFingerprint,omitempty"`
}

// OpenPluginCallResult 告诉界面这次调用的性质与上限。
type OpenPluginCallResult struct {
	// HeldOpen 为 false 的工具只会得到一个结束，不接收消息。
	HeldOpen        bool `json:"heldOpen"`
	MaxMessageBytes int  `json:"maxMessageBytes"`
}

// PluginCallEvent 是一次调用的一个事件：Message 与 End 恰好有一个。
type PluginCallEvent struct {
	Seq     int64                   `json:"seq"`
	Message *plugingate.CallMessage `json:"message,omitempty"`
	End     *PluginCallEnd          `json:"end,omitempty"`
}

// PluginCallEnd 是调用的结束；Reason 为 result 时 Result 是 MCP tools/call 的结果对象。
type PluginCallEnd struct {
	Reason  plugingate.CallCode `json:"reason"`
	Message string              `json:"message,omitempty"`
	Result  json.RawMessage     `json:"result,omitempty"`
	IsError bool                `json:"isError,omitempty"`
}

// callTarget 是决定界面调用由谁处理的唯一一处，界面插件与插件自带页面共用。
// 返回空串表示本机处理：会话在本机执行，或在没有登录账号的 agentred 上（插件由桌面端提供）；
// 否则返回执行会话的那台设备。插件固定在别的设备时，由处理者再转给它。
// sess 是本机的会话记录；没有时才采信调用方说的设备。
func (s *Service) callTarget(ctx context.Context, conversationID, claimedDevice string) (device string, sess *chat_entity.Session, err error) {
	if s.sessionsRepo != nil {
		sess, err := s.sessionsRepo.FindByConversationID(ctx, conversationID)
		if err != nil {
			return "", nil, err
		}
		if sess != nil {
			if s.ShouldInjectPluginsForSession(ctx, sess) {
				return "", sess, nil
			}
			return strings.TrimSpace(string(sess.ExecDeviceFingerprint)), sess, nil
		}
	}
	if claimed := strings.TrimSpace(claimedDevice); claimed != "" && !s.isLocalDevice(claimed) {
		return claimed, nil, nil
	}
	return "", nil, nil
}

// openCall 打开一次界面调用，处理者由 callTarget 决定。
func (s *Service) openCall(ctx context.Context, claimedDevice string, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	target, sess, err := s.callTarget(ctx, req.ConversationID, claimedDevice)
	if err != nil {
		return nil, sessionUnavailable()
	}
	if target == "" {
		return s.gate.OpenCall(ctx, req)
	}
	// 归档只记在发起会话的这台设备上，执行设备不知道。
	if sess != nil && !sess.IsActive() {
		return nil, &plugingate.CallError{Code: plugingate.CallSessionReadOnly, Message: "当前会话不能操作"}
	}
	return s.openCallOnDevice(ctx, target, req)
}

func sessionUnavailable() error {
	return &plugingate.CallError{Code: plugingate.CallUnavailable, Message: "当前会话不可用"}
}

// openCallOnDevice 把调用交给执行会话的那台设备，由它的闸门核对权限。
func (s *Service) openCallOnDevice(ctx context.Context, fingerprint string, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	router := &gateRouterAdapter{svc: s}
	if s.deviceClient == nil {
		return nil, plugingate.AsCallError(router.offline(ctx, fingerprint, req.PluginSyncID))
	}
	call, err := s.deviceClient.OpenCall(ctx, fingerprint, req)
	if errors.Is(err, plugingate.ErrDeviceOffline) {
		err = router.offline(ctx, fingerprint, req.PluginSyncID)
	}
	if err != nil {
		return nil, plugingate.AsCallError(err)
	}
	return call, nil
}

// surfacePlugins 按本机的优先次序给出已启用的插件：本地目录插件在前。
func (s *Service) surfacePlugins(ctx context.Context) ([]*plugin_entity.Plugin, error) {
	if s.pluginsRepo == nil {
		return nil, nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	var local, regular []*plugin_entity.Plugin
	for _, row := range rows {
		switch {
		case row == nil || !row.Enabled:
		case isDirectoryPlugin(row):
			local = append(local, row)
		default:
			regular = append(regular, row)
		}
	}
	return append(local, regular...), nil
}

func effectiveClaims(rows []*plugin_entity.Plugin) map[string][]syncwire.PluginUIClaim {
	return plugingate.EffectiveSurfaceClaims(toSurfacePlugins(rows))
}

func toSurfacePlugins(rows []*plugin_entity.Plugin) []plugingate.SurfacePlugin {
	out := make([]plugingate.SurfacePlugin, 0, len(rows))
	for _, row := range rows {
		manifest, _ := row.GetManifest()
		out = append(out, plugingate.SurfacePlugin{SyncID: row.SyncID, UI: manifest.UI})
	}
	return out
}

type gateSurfacesAdapter struct{ svc *Service }

func (a *gateSurfacesAdapter) SurfacePlugins(ctx context.Context) ([]plugingate.SurfacePlugin, error) {
	rows, err := a.svc.surfacePlugins(ctx)
	return toSurfacePlugins(rows), err
}

// callStreams 是窗口上打开的调用。
type callStreams struct {
	mu     sync.Mutex
	pageID string
	open   map[string]*callStream
}

// callStream 把一次调用变成窗口事件，按窗口的确认控制速度。
type callStream struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	// sending 保证同时只有一条在发，见约定第 5 条。
	sending sync.Mutex

	mu     sync.Mutex
	change chan struct{} // 状态变化时关闭并换新
	call   plugingate.Call
	// ending 是窗口一侧要求结束的原因；有值之后不再发消息，只发结束。
	ending     plugingate.CallCode
	listening  bool
	lastSeq    int64
	unacked    []sentEvent
	unackBytes int
}

type sentEvent struct {
	seq  int64
	size int
}

// AttachPluginCallPage 登记窗口的一次页面加载并返回它的标识，同时结束之前的页面留下的调用。
func (s *Service) AttachPluginCallPage() string {
	id := uuid.NewString()
	s.calls.mu.Lock()
	s.calls.pageID = id
	s.calls.mu.Unlock()
	s.endCallStreams()
	return id
}

// endCallStreams 以界面已关闭结束全部窗口调用。
func (s *Service) endCallStreams() {
	s.calls.mu.Lock()
	streams := make([]*callStream, 0, len(s.calls.open))
	for _, st := range s.calls.open {
		streams = append(streams, st)
	}
	s.calls.mu.Unlock()
	for _, st := range streams {
		st.end(plugingate.CallUIClosed)
	}
}

// OpenPluginCall 为界面插件打开一次调用，此后的事件经 emit 发给窗口。约定见本文件开头。
func (s *Service) OpenPluginCall(in OpenPluginCallInput, emit func(event string, payload PluginCallEvent)) (*OpenPluginCallResult, error) {
	st, err := s.addCallStream(in)
	if err != nil {
		return nil, err
	}
	call, err := s.openCall(st.ctx, in.DeviceFingerprint, plugingate.OpenCallRequest{
		ConnectionID:   desktopWindowConnection,
		CallID:         in.CallID,
		ConversationID: strings.TrimSpace(in.ConversationID),
		PluginSyncID:   in.PluginSyncID,
		Tool:           in.Tool,
		Arguments:      in.Arguments,
		Options:        in.Options,
		Surface: &plugingate.CallSurface{
			Claim:         syncwire.PluginUIClaim{Placement: in.Surface.Placement, Name: in.Surface.Name},
			ContentID:     in.Surface.ContentID,
			UserActivated: in.UserActivated,
		},
	})
	if err == nil {
		err = st.attach(call)
	}
	if err == nil && !s.spawnBG(func() {
		defer s.removeCallStream(st)
		st.pump(emit)
	}) {
		call.End(plugingate.CallUIClosed)
		err = &plugingate.CallError{Code: plugingate.CallUIClosed, Message: "应用正在关闭"}
	}
	if err != nil {
		s.removeCallStream(st)
		if ending := st.endingReason(); ending != "" {
			return nil, &plugingate.CallError{Code: ending, Message: "调用已取消"}
		}
		return nil, err
	}
	return &OpenPluginCallResult{HeldOpen: call.HeldOpen(), MaxMessageBytes: plugingate.MaxSurfaceCallMessageBytes}, nil
}

func (s *Service) addCallStream(in OpenPluginCallInput) (*callStream, error) {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	if in.PageID == "" || in.PageID != s.calls.pageID {
		return nil, &plugingate.CallError{Code: plugingate.CallUIClosed, Message: "页面已重新加载"}
	}
	if in.CallID == "" {
		return nil, &plugingate.CallError{Code: plugingate.CallInvalidArgs, Message: "参数不完整"}
	}
	if s.calls.open[in.CallID] != nil {
		return nil, &plugingate.CallError{Code: plugingate.CallDuplicate, Message: "调用标识重复"}
	}
	ctx, cancel := context.WithCancel(s.bgCtx)
	st := &callStream{id: in.CallID, ctx: ctx, cancel: cancel, change: make(chan struct{})}
	if s.calls.open == nil {
		s.calls.open = make(map[string]*callStream)
	}
	s.calls.open[in.CallID] = st
	return st, nil
}

func (s *Service) removeCallStream(st *callStream) {
	s.calls.mu.Lock()
	delete(s.calls.open, st.id)
	s.calls.mu.Unlock()
	st.cancel()
}

func (s *Service) callStream(callID string) *callStream {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	return s.calls.open[callID]
}

// SendPluginCall 把界面的一条消息发给插件，可以接着发下一条时返回。
func (s *Service) SendPluginCall(callID string, msg plugingate.CallMessage) error {
	notOpen := &plugingate.CallError{Code: plugingate.CallNotOpen, Message: "调用已结束"}
	st := s.callStream(callID)
	if st == nil {
		return notOpen
	}
	if !st.sending.TryLock() {
		return &plugingate.CallError{Code: callSendInProgress, Message: "上一条消息还没有发完"}
	}
	defer st.sending.Unlock()
	st.mu.Lock()
	call := st.call
	st.mu.Unlock()
	if call == nil {
		return notOpen
	}
	err := call.Send(st.ctx, msg)
	if err != nil && st.ctx.Err() != nil {
		return notOpen
	}
	return err
}

// AckPluginCall 表示窗口已处理 seq 及以前的事件；第一次确认（seq 为 0）表示监听已登记。
func (s *Service) AckPluginCall(callID string, seq int64) {
	if st := s.callStream(callID); st != nil {
		st.ack(seq)
	}
}

// CancelPluginCall 结束一次调用；uiClosed 表示因界面卸载或切走，而不是用户取消。
func (s *Service) CancelPluginCall(callID string, uiClosed bool) {
	reason := plugingate.CallCanceled
	if uiClosed {
		reason = plugingate.CallUIClosed
	}
	if st := s.callStream(callID); st != nil {
		st.end(reason)
	}
}

func (st *callStream) broadcastLocked() {
	close(st.change)
	st.change = make(chan struct{})
}

func (st *callStream) attach(call plugingate.Call) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.ending != "" {
		call.End(st.ending)
		return &plugingate.CallError{Code: st.ending, Message: "调用已取消"}
	}
	st.call = call
	return nil
}

func (st *callStream) endingReason() plugingate.CallCode {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.ending
}

func (st *callStream) end(reason plugingate.CallCode) {
	st.mu.Lock()
	if st.ending != "" {
		st.mu.Unlock()
		return
	}
	st.ending = reason
	call := st.call
	st.broadcastLocked()
	st.mu.Unlock()
	if call != nil {
		call.End(reason)
		return
	}
	st.cancel()
}

func (st *callStream) ack(seq int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.listening = true
	for len(st.unacked) > 0 && st.unacked[0].seq <= seq {
		st.unackBytes -= st.unacked[0].size
		st.unacked = st.unacked[1:]
	}
	st.broadcastLocked()
}

// waitRoom 等到窗口放得下一条最大的消息，或窗口一侧已要求结束。
func (st *callStream) waitRoom() {
	for {
		st.mu.Lock()
		room := st.listening && len(st.unacked) < plugingate.SurfaceCallWindowMessages &&
			st.unackBytes+plugingate.MaxSurfaceCallMessageBytes <= plugingate.SurfaceCallWindowBytes
		ready, ch := room || st.ending != "", st.change
		st.mu.Unlock()
		if ready {
			return
		}
		<-ch
	}
}

// pump 有地方放才取下一条，取走就等于允许插件继续发送。它只在结束时返回。
func (st *callStream) pump(emit func(event string, payload PluginCallEvent)) {
	for {
		st.waitRoom()
		ev, err := st.call.Next(context.Background())
		if err != nil {
			ev.End = &plugingate.CallEnd{Reason: plugingate.CallPluginError}
		}
		out, ok := st.next(ev)
		if !ok {
			continue
		}
		emit(PluginCallEventPrefix+st.id, out)
		if out.End != nil {
			return
		}
	}
}

// next 给事件编号并计入未确认；要求结束之后的消息不再发出。
func (st *callStream) next(ev plugingate.CallEvent) (PluginCallEvent, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if ev.End == nil && st.ending != "" {
		return PluginCallEvent{}, false
	}
	st.lastSeq++
	out := PluginCallEvent{Seq: st.lastSeq}
	if ev.End != nil {
		out.End = &PluginCallEnd{Reason: ev.End.Reason, Message: ev.End.Message, Result: ev.End.ResultJSON, IsError: ev.End.IsError}
		return out, true
	}
	out.Message = &ev.Message
	st.unacked = append(st.unacked, sentEvent{seq: out.Seq, size: len(ev.Message.Data)})
	st.unackBytes += len(ev.Message.Data)
	return out, true
}
