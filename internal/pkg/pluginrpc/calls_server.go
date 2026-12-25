package pluginrpc

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// callServer 是别的设备在本机打开的调用，按连接分开；连接断开时整份丢掉。
type callServer struct {
	mu    sync.Mutex
	links map[*protorpc.Conn]*callLink
}

func (s *callServer) link(conn *protorpc.Conn) *callLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.links[conn]; l != nil {
		return l
	}
	l := newCallLink(conn)
	if s.links == nil {
		s.links = make(map[*protorpc.Conn]*callLink)
	}
	s.links[conn] = l
	go func() {
		<-conn.Done()
		s.mu.Lock()
		delete(s.links, conn)
		s.mu.Unlock()
	}()
	return l
}

// PluginCallOpen 受理别的设备打开的一次界面调用：核对对方能不能这样打开，其余由本机闸门决定。
// 对方说的除「有没有真实点击」外都不采信；执行设备转来的见 plugingate 的 openPinnedCall。
func (h *Handlers) PluginCallOpen(ctx context.Context, req *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
	conn := protorpc.ConnFromContext(ctx)
	if h.Calls == nil || conn == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	if id := req.GetCallId(); id == "" || len(id) > maxCallIDLength {
		return nil, callRPCError(refuseCall(plugingate.CallInvalidArgs, "调用标识无效"))
	}
	if req.GetPinned() != nil {
		// 只有执行端能说「权限已经核对过」；界面一侧不能借此绕过会话、接管与点击的核对。
		if err := requireExecutorPeer(ctx); err != nil {
			return nil, err
		}
	}
	if req.GetPage() != nil {
		def, err := h.requirePluginDef(ctx, req.GetPluginSyncId())
		if err != nil {
			return nil, err
		}
		if !def.Enabled {
			return nil, ToRPCError(ErrPluginDisabled)
		}
	}
	res, err := h.callServer.link(conn).serve(ctx, h.Calls, req)
	if err != nil {
		return nil, callRPCError(err)
	}
	return res, nil
}

func callRPCError(err error) error {
	var refused *plugingate.CallError
	if errors.As(err, &refused) {
		return ToRPCError(&Error{Code: CodePluginCallRefused, Reason: string(refused.Code), Message: refused.Message})
	}
	return mapDomainError(err)
}

func callOpenFromProto(connectionID string, req *agentrewire.PluginCallOpenRequest) plugingate.OpenCallRequest {
	out := plugingate.OpenCallRequest{
		ConnectionID:   connectionID,
		CallID:         req.GetCallId(),
		ConversationID: req.GetConversationId(),
		PluginSyncID:   req.GetPluginSyncId(),
		Tool:           req.GetTool(),
		Arguments:      slices.Clone(req.GetArgumentsJson()),
		Options:        req.GetOptions(),
	}
	switch origin := req.GetOrigin().(type) {
	case *agentrewire.PluginCallOpenRequest_Surface:
		out.Surface = &plugingate.CallSurface{
			Claim:         syncwire.PluginUIClaim{Placement: origin.Surface.GetPlacement(), Name: origin.Surface.GetName()},
			ContentID:     origin.Surface.GetContentId(),
			UserActivated: origin.Surface.GetUserActivated(),
		}
	case *agentrewire.PluginCallOpenRequest_Page:
		out.Page = &plugingate.CallPage{CallID: origin.Page.GetCallId()}
	case *agentrewire.PluginCallOpenRequest_Pinned:
		out.Pinned = &plugingate.CallPinned{UserActivated: origin.Pinned.GetUserActivated()}
	}
	return out
}

// serve 在本机打开调用并接到这条连接上。ctx 只管打开这一段，打开之后跟着连接走。
func (l *callLink) serve(ctx context.Context, opener CallOpener, req *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
	c := newWireCall(l, req.GetCallId())
	c.serving = true
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c.cancelOpen = cancel
	if err := l.add(c); err != nil {
		cancel()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.close(plugingate.CallEnd{Reason: plugingate.CallCanceled}, false) })
	call, err := opener.OpenCall(callCtx, callOpenFromProto(l.id, req))
	if err != nil {
		stop()
		l.forget(c)
		cancel()
		if end, ended := c.Outcome(); ended {
			return nil, refuseCall(end.Reason, "调用已结束")
		}
		return nil, err
	}
	res := &agentrewire.PluginCallOpenResponse{
		HeldOpen:                 call.HeldOpen(),
		MaxMessageBytes:          int64(min(plugingate.MaxSurfaceCallMessageBytes, call.Limits().MessageBytes)),
		WindowBytes:              plugingate.SurfaceCallWindowBytes,
		WindowMessages:           plugingate.SurfaceCallWindowMessages,
		ConnectionWindowBytes:    plugingate.SurfaceConnectionWindowBytes,
		ConnectionWindowMessages: plugingate.SurfaceConnectionWindowMessages,
	}
	c.start(res)
	c.attach(call)
	go func() {
		c.relayFromPlugin(call, req.GetPage() != nil)
		<-call.Done()
		cancel()
	}()
	if call.HeldOpen() {
		go c.relayToPlugin(callCtx, call)
	}
	go c.pump()
	if !stop() {
		return nil, refuseCall(plugingate.CallCanceled, "调用已取消")
	}
	return res, nil
}

// attach 交出打开好的调用；打开期间已经结束的，当场以那个原因结束它。
func (c *wireCall) attach(call plugingate.Call) {
	c.mu.Lock()
	c.call = call
	end := c.end
	c.mu.Unlock()
	if end != nil {
		call.End(end.Reason)
	}
}

// relayFromPlugin 把插件的消息与结束按序发给对方；发送队列满时停下，插件随之暂停。
func (c *wireCall) relayFromPlugin(call plugingate.Call, page bool) {
	for {
		ev, err := call.Next(context.Background())
		if err != nil {
			c.finish(plugingate.CallEnd{Reason: plugingate.CallPluginError, Message: "插件出错"})
			return
		}
		if ev.End != nil {
			end := *ev.End
			if page && end.Reason == plugingate.CallResult {
				if invalid := validateResultJSON(end.ResultJSON); invalid != nil {
					end = plugingate.CallEnd{Reason: plugingate.CallPluginError, Message: invalid.Error()}
				}
			}
			c.finish(end)
			return
		}
		if c.enqueue(context.Background(), []byte(ev.Message.Data)) != nil {
			return
		}
	}
}

// relayToPlugin 把对方的消息按序交给插件，插件收下一条才确认一条。ctx 在调用结束后取消。
func (c *wireCall) relayToPlugin(ctx context.Context, call plugingate.Call) {
	for {
		msg, err := c.rx.Take(ctx)
		if err != nil {
			return
		}
		err = call.Send(ctx, plugingate.CallMessage{Type: plugingate.CallMessageText, Data: string(msg.Data)})
		var refused *plugingate.CallError
		switch {
		case err == nil:
			c.acknowledge()
		case ctx.Err() != nil, errors.As(err, &refused) && refused.Code == plugingate.CallNotOpen:
			return // 结束由 relayFromPlugin 送出
		default:
			end := plugingate.AsCallError(err)
			c.close(plugingate.CallEnd{Reason: end.Code, Message: end.Message}, true)
			return
		}
	}
}
