package plugingate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

// 结果分类标签，仅用于结构化日志统计，不包含任何参数或结果正文。
const (
	outcomeOK       = "ok"
	outcomeDisabled = "disabled"
	outcomeDenied   = "denied"
	outcomeOffline  = "offline"
	outcomeRefused  = "refused"
	outcomeCanceled = "canceled"
	outcomeError    = "error"
)

// callFromAgent 处理来自会话内 agent 的 MCP tools/call：
// 1) 校验该插件与工具位于会话开始时的可见快照中（拒绝隐藏工具或未快照工具）；
// 2) 实时读取 Grants、执行三档权限与审批、审批后二次核对授权；
// 3) 路由到本机 Host 或固定设备 Router；
// 4) 若结果带 _meta.ui.resourceUri 则落 plugin_page 块（页面失败不影响文字/图片透传）。
func (g *Gate) callFromAgent(ctx context.Context, st *sessionState, syncID, tool string, rawArgs json.RawMessage) mcpToolResult {
	start := time.Now()
	if tool == "" || tool == pluginhost.EventToolName {
		g.logOutcome(ctx, syncID, "", tool, st.convID, start, outcomeRefused)
		return newTextToolResult("工具不可用", true)
	}

	st.mu.RLock()
	snap := st.plugins[syncID]
	var inSnapshot bool
	var pluginKey string
	if snap != nil {
		pluginKey = snap.key
		_, inSnapshot = snap.visibleSet[tool]
	}
	st.mu.RUnlock()

	if snap == nil || !inSnapshot {
		g.logOutcome(ctx, syncID, pluginKey, tool, st.convID, start, outcomeRefused)
		return newTextToolResult("已停用", true)
	}

	res, _ := g.executeGatedCall(ctx, st, syncID, tool, rawArgs, true)
	return res
}

// CallFromPage 处理来自前端插件隔离框页面的工具调用：
// 走与 agent 相同的权限闸门、审批与固定设备路由；只允许调用同一插件，
// 允许对模型隐藏但对页面可见（app-visible）的工具，拒绝非 app-visible 工具及 agentre_events。
func (g *Gate) CallFromPage(
	ctx context.Context,
	conversationID, pluginSyncID, callID, tool string,
	args json.RawMessage,
) (*PageCallResult, error) {
	start := time.Now()
	if pluginSyncID == "" || callID == "" || tool == "" {
		g.logOutcome(ctx, pluginSyncID, "", tool, conversationID, start, outcomeRefused)
		return pageErrorResult("参数不完整"), nil
	}
	if tool == pluginhost.EventToolName {
		g.logOutcome(ctx, pluginSyncID, "", tool, conversationID, start, outcomeRefused)
		return pageErrorResult("工具不可由页面调用"), nil
	}

	st, ok := g.resolveSessionForPage(ctx, conversationID)
	if !ok {
		g.logOutcome(ctx, pluginSyncID, "", tool, conversationID, start, outcomeRefused)
		return pageErrorResult("当前会话不可用"), nil
	}

	// 页面必须对应本会话已产出或已登记的 callID，且只能调用产出该页面的同一个插件、同一版本。
	pageRec, hasOwner := st.pageCallOwner(callID)
	if !hasOwner {
		if regRec, okReg := g.takeRegisteredPageCall(conversationID, callID); okReg {
			st.recordPageCall(callID, regRec.pluginSyncID, regRec.pluginVersion)
			pageRec, hasOwner = regRec, true
		}
	}
	if !hasOwner {
		g.logOutcome(ctx, pluginSyncID, "", tool, st.convID, start, outcomeRefused)
		return pageErrorResult("页面来源无效"), nil
	}
	if pageRec.pluginSyncID != pluginSyncID {
		g.logOutcome(ctx, pluginSyncID, "", tool, st.convID, start, outcomeRefused)
		return pageErrorResult("只能调用同一插件的工具"), nil
	}

	// 先核对实时授权，再核对插件版本与工具是否对页面可见（app-visible）。
	grant, allowed, err := g.checkLiveGrant(ctx, st.session.AgentSyncID, pluginSyncID, tool)
	if err != nil {
		g.logOutcome(ctx, pluginSyncID, grant.Key, tool, st.convID, start, outcomeError)
		return nil, err
	}
	if !allowed {
		g.logOutcome(ctx, pluginSyncID, grant.Key, tool, st.convID, start, outcomeDisabled)
		return pageErrorResult("已停用"), nil
	}
	if hasOwner && pageRec.pluginVersion != "" && grant.Version != "" && pageRec.pluginVersion != grant.Version {
		g.logOutcome(ctx, pluginSyncID, grant.Key, tool, st.convID, start, outcomeRefused)
		return pageErrorResult("插件已更新，旧页面无法调用工具"), nil
	}

	visResult, okVis := g.checkPageToolVisibility(ctx, grant, tool)
	if !okVis {
		outcome := outcomeRefused
		if strings.Contains(visResult.text, "不在线") {
			outcome = outcomeOffline
		}
		g.logOutcome(ctx, pluginSyncID, grant.Key, tool, st.convID, start, outcome)
		return pageErrorResult(visResult.text), nil
	}

	res, raw := g.executeGatedCall(ctx, st, pluginSyncID, tool, args, false)
	return &PageCallResult{
		ResultJSON: raw,
		IsError:    res.IsError,
	}, nil
}

type visCheckFailure struct {
	text string
}

func (g *Gate) checkPageToolVisibility(ctx context.Context, grant PluginGrant, tool string) (visCheckFailure, bool) {
	var tools []pluginhost.Tool
	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		if fp == "" || g.router == nil {
			return visCheckFailure{text: (&DeviceOfflineError{Fingerprint: fp}).Error()}, false
		}
		remote, err := g.router.Status(ctx, fp, grant.SyncID)
		if err != nil {
			if errors.Is(err, ErrDeviceOffline) {
				return visCheckFailure{text: err.Error()}, false
			}
			return visCheckFailure{text: "插件当前不可用"}, false
		}
		if !remote.Online {
			return visCheckFailure{text: (&DeviceOfflineError{Fingerprint: fp, DeviceName: remote.DeviceName}).Error()}, false
		}
		if remote.Status.State != pluginhost.StateReady {
			return visCheckFailure{text: "插件当前不可用"}, false
		}
		tools = remote.Status.Tools
	} else {
		if g.host == nil {
			return visCheckFailure{text: "插件当前不可用"}, false
		}
		st := g.host.Status(grant.SyncID)
		if st.State != pluginhost.StateReady {
			return visCheckFailure{text: "插件当前不可用"}, false
		}
		tools = st.Tools
	}

	for _, tl := range tools {
		if tl.Name != tool {
			continue
		}
		if tl.AppHidden || tl.Name == pluginhost.EventToolName {
			return visCheckFailure{text: "工具不可由页面调用"}, false
		}
		return visCheckFailure{}, true
	}
	return visCheckFailure{text: "工具不存在"}, false
}

func (g *Gate) resolveSessionForPage(ctx context.Context, conversationID string) (*sessionState, bool) {
	if conversationID == "" {
		return nil, false
	}
	g.mu.RLock()
	st, ok := g.sessionsByConv[conversationID]
	g.mu.RUnlock()
	if ok {
		return st, true
	}
	if g.sessionLookup == nil {
		return nil, false
	}
	sess, found, err := g.sessionLookup.LookupSession(ctx, conversationID)
	if err != nil || !found || sess.AgentSyncID == "" {
		return nil, false
	}
	sess.ConversationID = conversationID
	return g.ensureSession(sess), true
}

// executeGatedCall 执行完整闸门流程：实时查授权 → 三档判定 → 审批与二次核对 →
// 本机或固定设备调用 → 可选页面落块 → 上限截断与日志记录。
//
// 并发行为说明：同一工具在尚未被本会话放行时若同时到达多个 ask 调用，每个调用各自弹出独立审批卡；
// 任一调用获得 session 回答后写入会话记忆，其后新到达的调用无需再次弹窗。
func (g *Gate) executeGatedCall(
	ctx context.Context,
	st *sessionState,
	syncID, tool string,
	rawArgs json.RawMessage,
	emitPage bool,
) (mcpToolResult, json.RawMessage) {
	start := time.Now()

	grant, allowed, err := g.checkLiveGrant(ctx, st.session.AgentSyncID, syncID, tool)
	if err != nil {
		g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeError)
		return marshalToolResult(newTextToolResult("插件授权读取失败", true))
	}
	if !allowed {
		g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeDisabled)
		return marshalToolResult(newTextToolResult("已停用", true))
	}

	if !isObjectArguments(rawArgs) {
		// 审批卡只能展示对象参数，其余形状不问也不执行，避免用户对着空卡片放行。
		g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeRefused)
		return marshalToolResult(newTextToolResult("工具参数必须是 JSON 对象", true))
	}

	mode := grant.ModeFor(tool)
	if mode == ToolModeAsk && !st.hasSessionAllow(syncID, tool) {
		if g.approver == nil {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeError)
			return marshalToolResult(newTextToolResult("审批通道不可用", true))
		}

		askID := uuid.NewString()
		askCtx, cancel := context.WithCancel(ctx)
		st.addPendingAsk(askID, cancel)
		secrets := collectPluginSecrets(g.secrets, syncID)
		req := ApprovalRequest{
			Session: st.session,
			Request: agenttool.PluginApprovalRequest{
				RequestID:    askID,
				PluginSyncID: grant.SyncID,
				PluginName:   grant.DisplayName(),
				PluginIcon:   grant.Icon,
				ToolName:     tool,
				ToolInput:    maskApprovalInput(rawArgs, secrets),
				Offers:       agenttool.PluginApprovalOffers(),
			},
		}
		dec, askErr := g.approver.Ask(askCtx, req)
		st.removePendingAsk(askID)
		cancel()

		if askErr != nil {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeCanceled)
			return marshalToolResult(newTextToolResult("审批已取消", true))
		}
		dec.Kind = agenttool.ClampDecision(dec.Kind, req.Request.Offers)
		if !dec.Allowed() {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeDenied)
			return marshalToolResult(newTextToolResult("用户拒绝", true))
		}

		// 审批挂起期间用户可能已取消授权、停用插件或关闭工具：执行与持久化前必须再查一次。
		grant, allowed, err = g.checkLiveGrant(ctx, st.session.AgentSyncID, syncID, tool)
		if err != nil {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeError)
			return marshalToolResult(newTextToolResult("插件授权读取失败", true))
		}
		if !allowed {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeDisabled)
			return marshalToolResult(newTextToolResult("已停用", true))
		}

		switch dec.Kind {
		case agenttool.DecisionSession:
			st.setSessionAllow(syncID, tool)
		case agenttool.DecisionAlways:
			if g.persist != nil {
				if perr := g.persist.Always(ctx, syncID, tool); perr != nil {
					// 没存下来也别在本会话里重复询问。
					st.setSessionAllow(syncID, tool)
					logger.Ctx(ctx).Warn("plugingate.executeGatedCall: persist always failed",
						zap.String("pluginSyncId", syncID),
						zap.String("pluginKey", grant.Key),
						zap.String("tool", tool),
						zap.String("conversationId", st.convID),
						zap.Error(perr))
				}
			}
		}
	}

	hostRes, remotePage, isRemote, callErr := g.invokePlugin(ctx, st, grant, tool, rawArgs)
	if callErr != nil {
		if errors.Is(callErr, ErrDeviceOffline) {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeOffline)
			return marshalToolResult(newTextToolResult(callErr.Error(), true))
		}
		if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
			g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeCanceled)
			return marshalToolResult(newTextToolResult("工具调用已取消", true))
		}
		g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcomeError)
		return marshalToolResult(newTextToolResult(callErr.Error(), true))
	}

	capped, raw := buildCappedToolResult(hostRes, g.maxResultBytes)
	if emitPage && g.pages != nil && hostRes != nil && !hostRes.IsError {
		if uri := ExtractResultResourceURI(hostRes); uri != "" {
			g.tryEmitPage(ctx, st, grant, tool, isRemote, remotePage, uri, raw)
		}
	}

	outcome := outcomeOK
	if capped.IsError {
		outcome = outcomeError
	}
	g.logOutcome(ctx, syncID, grant.Key, tool, st.convID, start, outcome)
	return capped, raw
}

func isObjectArguments(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || (trimmed[0] == '{' && json.Valid(trimmed))
}

func (g *Gate) checkLiveGrant(ctx context.Context, agentSyncID, syncID, tool string) (PluginGrant, bool, error) {
	if g.grants == nil {
		return PluginGrant{}, false, nil
	}
	grant, ok, err := g.grants.Get(ctx, syncID)
	if err != nil {
		return PluginGrant{}, false, err
	}
	if !ok || !grant.Enabled || !grant.GrantedTo(agentSyncID) {
		return grant, false, nil
	}
	if grant.ModeFor(tool) == ToolModeOff {
		return grant, false, nil
	}
	return grant, true, nil
}

func (g *Gate) invokePlugin(
	ctx context.Context,
	st *sessionState,
	grant PluginGrant,
	tool string,
	rawArgs json.RawMessage,
) (*pluginhost.Result, *pluginhost.PageResource, bool, error) {
	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		// 固定在另一台设备：只走 Router，绝不回退到本机 Host。
		if fp == "" || g.router == nil {
			return nil, nil, true, &DeviceOfflineError{Fingerprint: fp}
		}
		res, err := g.router.Call(ctx, fp, RouteCallRequest{
			PluginSyncID:   grant.SyncID,
			Tool:           tool,
			Arguments:      rawArgs,
			ConversationID: st.convID,
			AgentSyncID:    st.session.AgentSyncID,
		})
		if err != nil {
			return nil, nil, true, err
		}
		if res == nil {
			return nil, nil, true, nil
		}
		return res.Result, res.Page, true, nil
	}
	if g.host == nil {
		return nil, nil, false, pluginhost.ErrUnavailable
	}
	res, err := g.host.Call(ctx, grant.SyncID, tool, rawArgs)
	return res, nil, false, err
}

func (g *Gate) tryEmitPage(
	ctx context.Context,
	st *sessionState,
	grant PluginGrant,
	tool string,
	isRemote bool,
	remotePage *pluginhost.PageResource,
	uri string,
	resultJSON json.RawMessage,
) {
	var (
		page *pluginhost.PageResource
		err  error
	)
	if isRemote {
		page = remotePage
	} else {
		if g.host == nil {
			return
		}
		page, err = g.host.ReadResource(ctx, grant.SyncID, uri)
	}
	if err != nil || page == nil || page.HTML == "" || len(page.HTML) > pluginhost.MaxResourceBytes {
		logger.Ctx(ctx).Warn("plugingate.tryEmitPage: dropped plugin page",
			zap.String("pluginSyncId", grant.SyncID),
			zap.String("pluginKey", grant.Key),
			zap.String("tool", tool),
			zap.String("conversationId", st.convID),
			zap.Error(err))
		return
	}

	callID := uuid.NewString()
	st.recordPageCall(callID, grant.SyncID, grant.Version)
	if emitErr := g.pages.Emit(ctx, PagePayload{
		Session:       st.session,
		PluginSyncID:  grant.SyncID,
		PluginName:    grant.DisplayName(),
		PluginIcon:    grant.Icon,
		PluginVersion: grant.Version,
		Tool:          tool,
		CallID:        callID,
		HTML:          page.HTML,
		ResultJSON:    append(json.RawMessage(nil), resultJSON...),
		Domains:       append([]string(nil), page.CSPDomains...),
	}); emitErr != nil {
		logger.Ctx(ctx).Warn("plugingate.tryEmitPage: emit plugin page failed",
			zap.String("pluginSyncId", grant.SyncID),
			zap.String("pluginKey", grant.Key),
			zap.String("tool", tool),
			zap.String("conversationId", st.convID),
			zap.Error(emitErr))
	}
}

func (g *Gate) callReadSkill(ctx context.Context, st *sessionState, rawArgs json.RawMessage) (mcpToolResult, *jsonRPCError) {
	start := time.Now()
	var args struct {
		Plugin string `json:"plugin"`
		Skill  string `json:"skill"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return mcpToolResult{}, &jsonRPCError{code: -32602, msg: "invalid arguments"}
	}
	args.Plugin = strings.TrimSpace(args.Plugin)
	args.Skill = strings.TrimSpace(args.Skill)
	args.Path = strings.TrimSpace(args.Path)
	if args.Plugin == "" || args.Skill == "" {
		return mcpToolResult{}, &jsonRPCError{code: -32602, msg: "plugin and skill are required"}
	}

	st.mu.RLock()
	syncID, ok := st.skillPlugins[args.Plugin]
	st.mu.RUnlock()
	if !ok {
		g.logOutcome(ctx, args.Plugin, args.Plugin, SkillsToolName, st.convID, start, outcomeDisabled)
		return newTextToolResult("已停用", true), nil
	}

	// 实时核对插件仍启用且授权给当前 agent。
	if g.grants != nil {
		grant, found, err := g.grants.Get(ctx, syncID)
		if err != nil {
			g.logOutcome(ctx, syncID, grant.Key, SkillsToolName, st.convID, start, outcomeError)
			return newTextToolResult("插件授权读取失败", true), nil
		}
		if !found || !grant.Enabled || !grant.GrantedTo(st.session.AgentSyncID) {
			g.logOutcome(ctx, syncID, grant.Key, SkillsToolName, st.convID, start, outcomeDisabled)
			return newTextToolResult("已停用", true), nil
		}
	}

	if g.host == nil {
		g.logOutcome(ctx, syncID, args.Plugin, SkillsToolName, st.convID, start, outcomeError)
		return newTextToolResult("插件宿主未就绪", true), nil
	}
	if st.session.SuppressUISkills {
		for _, sk := range g.host.Skills(syncID) {
			if sk.Name == args.Skill && sk.RequiresUI {
				g.logOutcome(ctx, syncID, args.Plugin, SkillsToolName, st.convID, start, outcomeRefused)
				return newTextToolResult("该技能需要界面显示，当前会话不可用", true), nil
			}
		}
	}

	text, err := g.host.ReadSkill(syncID, args.Skill, args.Path)
	if err != nil {
		g.logOutcome(ctx, syncID, args.Plugin, SkillsToolName, st.convID, start, outcomeError)
		return newTextToolResult(err.Error(), true), nil
	}

	res, _ := buildCappedToolResult(&pluginhost.Result{
		Content: []json.RawMessage{marshalTextBlock(text)},
	}, g.maxResultBytes)
	g.logOutcome(ctx, syncID, args.Plugin, SkillsToolName, st.convID, start, outcomeOK)
	return res, nil
}

// ExtractResultResourceURI 从工具调用结果中提取关联的插件页面资源 URI（优先 ResourceURI，其次 _meta.ui.resourceUri / _meta["ui/resourceUri"]）。
func ExtractResultResourceURI(res *pluginhost.Result) string {
	if res == nil {
		return ""
	}
	if uri := strings.TrimSpace(res.ResourceURI); uri != "" {
		return uri
	}
	if len(res.Meta) == 0 {
		return ""
	}
	var meta map[string]any
	if err := json.Unmarshal(res.Meta, &meta); err != nil {
		return ""
	}
	if ui, ok := meta["ui"].(map[string]any); ok {
		if uri, ok := ui["resourceUri"].(string); ok && strings.TrimSpace(uri) != "" {
			return strings.TrimSpace(uri)
		}
	}
	if uri, ok := meta["ui/resourceUri"].(string); ok && strings.TrimSpace(uri) != "" {
		return strings.TrimSpace(uri)
	}
	return ""
}

func marshalToolResult(res mcpToolResult) (mcpToolResult, json.RawMessage) {
	raw, _ := json.Marshal(res)
	return res, raw
}

func pageErrorResult(msg string) *PageCallResult {
	_, raw := marshalToolResult(newTextToolResult(msg, true))
	return &PageCallResult{ResultJSON: raw, IsError: true}
}

func (g *Gate) logOutcome(ctx context.Context, pluginSyncID, pluginKey, tool, conversationID string, start time.Time, outcome string) {
	// 严禁记录工具参数、返回正文、密钥或令牌，仅记录元信息、耗时与结果类别。
	logger.Ctx(ctx).Info("plugingate.callTool: finished",
		zap.String("pluginSyncId", pluginSyncID),
		zap.String("pluginKey", pluginKey),
		zap.String("tool", tool),
		zap.String("conversationId", conversationID),
		zap.Int64("durationMs", time.Since(start).Milliseconds()),
		zap.String("outcome", outcome))
}
