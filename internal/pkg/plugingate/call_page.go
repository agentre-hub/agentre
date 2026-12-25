package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

// CallFromPage 处理来自插件自带页面的一次工具调用，等到它结束。拒绝以 isError 的结果返回。
func (g *Gate) CallFromPage(
	ctx context.Context,
	conversationID, pluginSyncID, callID, tool string,
	args json.RawMessage,
) (*PageCallResult, error) {
	id := uuid.NewString()
	call, err := g.OpenCall(ctx, OpenCallRequest{
		ConnectionID:   id,
		CallID:         id,
		ConversationID: conversationID,
		PluginSyncID:   pluginSyncID,
		Tool:           tool,
		Arguments:      args,
		Page:           &CallPage{CallID: callID},
	})
	if err != nil {
		if cause := errors.Unwrap(err); cause != nil {
			return nil, cause
		}
		return PageRefusal(err), nil
	}
	<-call.Done()
	end, _ := call.Outcome()
	return &PageCallResult{ResultJSON: end.ResultJSON, IsError: end.IsError}, nil
}

// PageRefusal 把打不开的原因变成页面看到的 isError 结果。
func PageRefusal(err error) *PageCallResult { return pageErrorResult(err.Error()) }

// openPageCall 核对页面的来源、授权与版本，再走与 agent 相同的闸门。
// 只允许调用同一插件；对模型隐藏但对页面可见的工具可以调用。
func (g *Gate) openPageCall(ctx context.Context, rec *callRecord) (Call, error) {
	req := rec.OpenCallRequest
	callID := req.Page.CallID
	if callID == "" {
		return nil, refuse(CallInvalidArgs, "参数不完整")
	}
	if len(req.Arguments) > MaxPageCallArgsBytes {
		return nil, refuse(CallArgsTooLarge, "参数超过上限")
	}
	if req.Tool == pluginhost.EventToolName {
		return nil, refuse(CallToolNotFound, "工具不可由页面调用")
	}
	st, ok := g.resolveSessionForPage(ctx, req.ConversationID)
	if !ok {
		return nil, refuse(CallSessionReadOnly, "当前会话不可用")
	}

	// 页面必须对应本会话已产出或已登记的 callID，且只能调用产出该页面的同一个插件、同一版本。
	owner, hasOwner := st.pageCallOwner(callID)
	if !hasOwner {
		if owner, hasOwner = g.takeRegisteredPageCall(req.ConversationID, callID); hasOwner {
			st.recordPageCall(callID, owner.pluginSyncID, owner.pluginVersion)
		}
	}
	if !hasOwner {
		return nil, refuse(CallPageRefused, "页面来源无效")
	}
	if owner.pluginSyncID != req.PluginSyncID {
		return nil, refuse(CallPageRefused, "只能调用同一插件的工具")
	}

	// 先核对实时授权，再核对插件版本与工具是否对页面可见（app-visible）。
	grant, allowed, err := g.checkLiveGrant(ctx, st.session.AgentSyncID, req.PluginSyncID, req.Tool)
	if err != nil {
		return nil, &CallError{Code: CallUnavailable, Message: "插件授权读取失败", cause: err}
	}
	rec.pluginVersion = grant.Version
	if !allowed {
		return nil, refuse(CallDisabled, "已停用")
	}
	if owner.pluginVersion != "" && grant.Version != "" && owner.pluginVersion != grant.Version {
		return nil, refuse(CallPageRefused, "插件已更新，旧页面无法调用工具")
	}
	if refused := g.checkPageToolVisibility(ctx, grant, req.Tool); refused != nil {
		return nil, refused
	}

	callCtx, cancel := context.WithCancel(ctx)
	call := &pageCall{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer cancel()
		res, raw := g.executeGatedCall(callCtx, st, req.PluginSyncID, req.Tool, req.Arguments, false)
		call.finish(CallEnd{Reason: CallResult, ResultJSON: raw, IsError: res.IsError})
	}()
	return call, nil
}

func (g *Gate) checkPageToolVisibility(ctx context.Context, grant PluginGrant, name string) *CallError {
	var (
		tool    pluginhost.Tool
		refused *CallError
	)
	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		tool, refused = g.findRemoteTool(ctx, grant.SyncID, fp, name)
	} else if g.host == nil {
		refused = refuse(CallUnavailable, "插件当前不可用")
	} else {
		tool, refused = findReadyTool(g.host.Status(grant.SyncID), name)
	}
	if refused == nil && !callableFromUI(tool) {
		refused = refuse(CallToolNotFound, "工具不可由页面调用")
	}
	return refused
}

// pageCall 是插件自带页面的一次调用：审批与执行都在打开之后，只有一个结果。
type pageCall struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
	end    CallEnd // done 关闭后不再改变
}

func (c *pageCall) finish(end CallEnd) {
	c.once.Do(func() {
		c.end = end
		close(c.done)
	})
}

func (c *pageCall) HeldOpen() bool { return false }
func (c *pageCall) Limits() CallLimits {
	return CallLimits{MessageBytes: MaxSurfaceCallMessageBytes, WindowBytes: SurfaceCallWindowBytes, WindowMessages: SurfaceCallWindowMessages}
}
func (c *pageCall) Done() <-chan struct{} { return c.done }

func (c *pageCall) End(reason CallCode) {
	c.finish(CallEnd{Reason: reason})
	c.cancel()
}

func (c *pageCall) Next(ctx context.Context) (CallEvent, error) {
	select {
	case <-c.done:
		return CallEvent{End: &c.end}, nil
	case <-ctx.Done():
		return CallEvent{}, ctx.Err()
	}
}

func (c *pageCall) Send(context.Context, CallMessage) error {
	return refuse(CallNotHeldOpen, "这个工具不接收消息")
}

func (c *pageCall) Outcome() (CallEnd, bool) {
	select {
	case <-c.done:
		return c.end, true
	default:
		return CallEnd{}, false
	}
}
