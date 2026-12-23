package plugingate

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

// openSurfaceCall 为界面插件打开一次调用。会话空闲与否、它的 agent 有没有授权都不影响。
func (g *Gate) openSurfaceCall(ctx context.Context, req OpenCallRequest) (Call, error) {
	if len(req.Arguments) > MaxSurfaceCallArgsBytes {
		return nil, refuse(CallArgsTooLarge, "参数超过上限")
	}
	if !isObjectArguments(req.Arguments) {
		return nil, refuse(CallInvalidArgs, "工具参数必须是 JSON 对象")
	}
	if err := g.checkSurfaceSession(ctx, req.ConversationID); err != nil {
		return nil, err
	}
	if g.grants == nil {
		return nil, refuse(CallUnavailable, "插件当前不可用")
	}
	grant, ok, err := g.grants.Get(ctx, req.PluginSyncID)
	if err != nil {
		return nil, &CallError{Code: CallUnavailable, Message: "插件当前不可用", cause: err}
	}
	if refused := surfaceGrantRefusal(grant, ok, req.Tool); refused != nil {
		return nil, refused
	}
	if err := g.checkClaim(ctx, req); err != nil {
		return nil, err
	}
	admit := func(tool pluginhost.Tool) error {
		return admitSurfaceTool(tool, grant.ModeFor(req.Tool), req.Surface.UserActivated)
	}

	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		tool, refused := g.findRemoteTool(ctx, grant.SyncID, fp, req.Tool)
		if refused != nil {
			return nil, refused
		}
		if err := admit(tool); err != nil {
			return nil, err
		}
		return g.router.OpenCall(ctx, fp, RouteOpenCallRequest{
			PluginSyncID:   grant.SyncID,
			CallID:         req.CallID,
			Tool:           req.Tool,
			Arguments:      req.Arguments,
			ConversationID: req.ConversationID,
		})
	}
	if g.callHost == nil {
		return nil, refuse(CallUnavailable, "插件当前不可用")
	}
	call, err := g.callHost.OpenCall(ctx, grant.SyncID, req.Tool, req.Arguments, pluginhost.OpenCallOptions{
		Limits: surfaceCallLimits,
		Admit:  admit,
	})
	if err != nil {
		return nil, err
	}
	return hostCall{call: call}, nil
}

// checkSurfaceSession 每次都向宿主重新查会话：闸门内存里的会话可能已被删除或归档。
func (g *Gate) checkSurfaceSession(ctx context.Context, conversationID string) error {
	if g.sessionLookup == nil || conversationID == "" {
		return refuse(CallSessionReadOnly, "当前会话不可用")
	}
	sess, found, err := g.sessionLookup.LookupSession(ctx, conversationID)
	if err != nil {
		return &CallError{Code: CallUnavailable, Message: "当前会话不可用", cause: err}
	}
	if !found || sess.ReadOnly {
		return refuse(CallSessionReadOnly, "当前会话不能操作")
	}
	return nil
}

func (g *Gate) checkClaim(ctx context.Context, req OpenCallRequest) error {
	if g.surfaces == nil {
		return refuse(CallNotClaimed, "这个插件没有接管这类内容")
	}
	plugins, err := g.surfaces.SurfacePlugins(ctx)
	if err != nil {
		return &CallError{Code: CallUnavailable, Message: "插件当前不可用", cause: err}
	}
	want := SurfaceClaimKey(req.Surface.Claim)
	for _, claim := range EffectiveSurfaceClaims(plugins)[req.PluginSyncID] {
		if SurfaceClaimKey(claim) == want {
			return nil
		}
	}
	return refuse(CallNotClaimed, "这个插件没有接管这类内容")
}

// surfaceGrantRefusal 是打开时与打开期间都要成立的条件；不成立时给出结束原因。
func surfaceGrantRefusal(grant PluginGrant, found bool, tool string) *CallError {
	if !found || !grant.Enabled {
		return refuse(CallDisabled, "插件已停用")
	}
	if grant.ModeFor(tool) == ToolModeOff {
		return refuse(CallToolOff, "工具已关闭")
	}
	return nil
}

// admitSurfaceTool 决定界面能否调用这个工具。只供界面使用的随时可以；agent 也能用的要有真实点击，
// 只有声明为只读且用户设为「允许」的可以自动发起。
func admitSurfaceTool(tool pluginhost.Tool, mode string, userActivated bool) error {
	if !callableFromUI(tool) {
		return refuse(CallToolNotFound, "工具不供界面使用")
	}
	if tool.Hidden || userActivated || (tool.ReadOnly && mode == ToolModeAllow) {
		return nil
	}
	return refuse(CallNeedsUser, "需要用户操作")
}

// callableFromUI 报告工具是否对界面可见。固定设备上报的工具不带 AppHidden，
// 约定的内部工具因此再按名称认一次（多个 server 重名时带前缀）。
func callableFromUI(tool pluginhost.Tool) bool {
	if tool.AppHidden {
		return false
	}
	for _, internal := range []string{pluginhost.EventToolName, pluginhost.ReceiveToolName} {
		if tool.Name == internal || strings.HasSuffix(tool.Name, "__"+internal) {
			return false
		}
	}
	return true
}

// findRemoteTool 从固定设备上报的状态里找到工具；设备或插件不可用时给出对应的结果码。
func (g *Gate) findRemoteTool(ctx context.Context, syncID, fp, name string) (pluginhost.Tool, *CallError) {
	if fp == "" || g.router == nil {
		return pluginhost.Tool{}, refuse(CallDeviceOffline, (&DeviceOfflineError{Fingerprint: fp}).Error())
	}
	remote, err := g.router.Status(ctx, fp, syncID)
	switch {
	case errors.Is(err, ErrDeviceOffline):
		return pluginhost.Tool{}, refuse(CallDeviceOffline, err.Error())
	case err != nil:
		return pluginhost.Tool{}, refuse(CallUnavailable, "插件当前不可用")
	case !remote.Online:
		return pluginhost.Tool{}, refuse(CallDeviceOffline, (&DeviceOfflineError{Fingerprint: fp, DeviceName: remote.DeviceName}).Error())
	}
	return findReadyTool(remote.Status, name)
}

func findReadyTool(status pluginhost.Status, name string) (pluginhost.Tool, *CallError) {
	if status.State != pluginhost.StateReady {
		return pluginhost.Tool{}, refuse(CallUnavailable, "插件当前不可用")
	}
	i := slices.IndexFunc(status.Tools, func(t pluginhost.Tool) bool { return t.Name == name })
	if i < 0 {
		return pluginhost.Tool{}, refuse(CallToolNotFound, "工具不存在")
	}
	return status.Tools[i], nil
}
