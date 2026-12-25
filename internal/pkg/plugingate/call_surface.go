package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// openSurfaceCall 为界面插件打开一次调用。会话空闲与否、它的 agent 有没有授权都不影响。
func (g *Gate) openSurfaceCall(ctx context.Context, rec *callRecord) (Call, error) {
	req := rec.OpenCallRequest
	if err := checkSurfaceArguments(req.Arguments); err != nil {
		return nil, err
	}
	if err := g.checkSurfaceSession(ctx, req.ConversationID); err != nil {
		return nil, err
	}
	grant, err := g.surfaceGrant(ctx, rec)
	if err != nil {
		return nil, err
	}
	if err := g.checkClaim(ctx, req); err != nil {
		return nil, err
	}
	activated := req.Surface.UserActivated
	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		tool, refused := g.findRemoteTool(ctx, grant.SyncID, fp, req.Tool)
		if refused != nil {
			return nil, refused
		}
		if err := admitSurfaceTool(tool, grant.ModeFor(req.Tool), activated); err != nil {
			return nil, err
		}
		return g.router.OpenCall(ctx, fp, RouteOpenCallRequest{
			PluginSyncID:   grant.SyncID,
			Tool:           req.Tool,
			Arguments:      req.Arguments,
			ConversationID: req.ConversationID,
			UserActivated:  activated,
		})
	}
	return g.openLocalCall(ctx, grant, req, activated)
}

// openPinnedCall 处理执行会话的设备转来的调用，不再往下转。
//
// 那台设备说的三件事只能相信它：会话可以操作、这个插件接管了发起调用的内容、有没有真实点击，本机查不到。
// 能相信是因为只有执行端可以这样打开（pluginrpc 按连接的身份核对），它们本来就能替 agent 转来工具调用。
// 其余按本机现在的定义重新核对：插件固定在这里、已启用、工具没有关闭，以及工具能否由界面调用。
// 设备上报的工具不带 AppHidden，两台设备上的定义到达也有先后，那台设备的判断可能是旧的。
func (g *Gate) openPinnedCall(ctx context.Context, rec *callRecord) (Call, error) {
	req := rec.OpenCallRequest
	if err := checkSurfaceArguments(req.Arguments); err != nil {
		return nil, err
	}
	grant, err := g.surfaceGrant(ctx, rec)
	if err != nil {
		return nil, err
	}
	if _, elsewhere := grant.RemoteTarget(g.localDeviceFingerprint); elsewhere || grant.Placement.Mode != syncwire.PluginPlacementDevice {
		return nil, refuse(CallUnavailable, "插件不在这台设备上运行")
	}
	return g.openLocalCall(ctx, grant, req, req.Pinned.UserActivated)
}

func checkSurfaceArguments(args json.RawMessage) error {
	if len(args) > MaxSurfaceCallArgsBytes {
		return refuse(CallArgsTooLarge, "参数超过上限")
	}
	if !isObjectArguments(args) {
		return refuse(CallInvalidArgs, "工具参数必须是 JSON 对象")
	}
	return nil
}

// surfaceGrant 取插件现在的定义，并核对它已启用、工具没有关闭。
func (g *Gate) surfaceGrant(ctx context.Context, rec *callRecord) (PluginGrant, error) {
	if g.grants == nil {
		return PluginGrant{}, refuse(CallUnavailable, "插件当前不可用")
	}
	grant, ok, err := g.grants.Get(ctx, rec.PluginSyncID)
	if err != nil {
		return PluginGrant{}, &CallError{Code: CallUnavailable, Message: "插件当前不可用", cause: err}
	}
	rec.pluginVersion = grant.Version
	if refused := surfaceGrantRefusal(grant, ok, rec.Tool); refused != nil {
		return PluginGrant{}, refused
	}
	return grant, nil
}

func (g *Gate) openLocalCall(ctx context.Context, grant PluginGrant, req OpenCallRequest, activated bool) (Call, error) {
	if g.callHost == nil {
		return nil, refuse(CallUnavailable, "插件当前不可用")
	}
	call, err := g.callHost.OpenCall(ctx, grant.SyncID, req.Tool, req.Arguments, pluginhost.OpenCallOptions{
		Limits: surfaceCallLimits,
		Admit: func(tool pluginhost.Tool) error {
			return admitSurfaceTool(tool, grant.ModeFor(req.Tool), activated)
		},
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
	if syncwire.ResolvePluginUIOwners(plugins).Of(req.Surface.Claim) == req.PluginSyncID {
		return nil
	}
	return refuse(CallNotClaimed, "这个插件没有接管这类内容")
}

// showsWhatSkillTeaches 报告一个技能教 agent 写的内容，此刻是不是都由这个插件显示。会话没有界面，
// 或其中一项由别的插件显示、没有插件显示时，照技能写出来的没人能正确显示。
func (g *Gate) showsWhatSkillTeaches(ctx context.Context, sess Session, syncID string, skill pluginhost.Skill) bool {
	if len(skill.RequiresClaims) == 0 {
		return true
	}
	if sess.SuppressUISkills {
		return false
	}
	if g.surfaces == nil {
		return true
	}
	plugins, err := g.surfaces.SurfacePlugins(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("plugingate.showsWhatSkillTeaches: list surface plugins failed",
			zap.String("pluginSyncId", syncID), zap.Error(err))
		return true
	}
	return len(syncwire.ResolvePluginUIOwners(plugins).Shown(syncID, skill.RequiresClaims)) == len(skill.RequiresClaims)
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
