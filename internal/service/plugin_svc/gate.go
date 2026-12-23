package plugin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func (s *Service) initGate() {
	s.gate = plugingate.New(plugingate.Options{
		Host:                   s.host,
		Grants:                 &gateGrantsAdapter{svc: s},
		Approver:               &gateApproverAdapter{svc: s},
		Persist:                &gatePersistAdapter{svc: s},
		Router:                 &gateRouterAdapter{svc: s},
		Pages:                  &gatePagesAdapter{svc: s},
		Secrets:                s.secretStore,
		SessionLookup:          &gateSessionLookupAdapter{svc: s},
		LocalDeviceFingerprint: s.localFingerprint(),
	})
}

// TurnPluginInput 描述桌面端一轮会话向插件服务请求 MCP 服务与技能提示词时的上下文。
type TurnPluginInput struct {
	Agent            *agent_entity.Agent
	Session          *chat_entity.Session
	Capabilities     capability.Capabilities
	SuppressUISkills bool
}

// BuildTurnPlugins 为桌面端一轮会话组装插件 MCP 服务与系统提示词技能清单。
//
// 规则：
//   - 会话执行端是已登录账号的 agentred 时，由该 agentred 自己注入插件与技能清单，桌面端绝不重复注入；
//   - 本机执行或未登录账号的 agentred（经 MCP 反向隧道）由桌面端提供清单与全文；
//   - agent 未授权任何启用的插件时立刻返回，绝不拖延启动后首轮；
//   - 若某已授权本机插件仍处于启动后首次 stopped/starting，则在建快照前最多等待 WaitSettledTimeout（≤5s）。
func (s *Service) BuildTurnPlugins(ctx context.Context, in TurnPluginInput) ([]agentruntime.MCPServerSpec, string) {
	if s == nil || s.gate == nil || in.Agent == nil || in.Agent.SyncID == "" {
		return nil, ""
	}

	sess := in.Session
	if !s.ShouldInjectPluginsForSession(ctx, sess) {
		return nil, ""
	}

	granted, err := (&gateGrantsAdapter{svc: s}).ListGranted(ctx, in.Agent.SyncID)
	if err != nil || len(granted) == 0 {
		return nil, ""
	}

	// 检查是否存在仍在启动收敛中的本机已授权插件；没有任何插件或均已就绪/稳态时完全不等待。
	s.waitForStartingLocalPlugins(ctx, granted)

	var (
		sessionID int64
		convID    string
	)
	if sess != nil {
		sessionID = sess.ID
		convID = sess.ConversationID
	}
	pgSess := plugingate.Session{
		AgentSyncID:        in.Agent.SyncID,
		AgentID:            in.Agent.ID,
		SessionID:          sessionID,
		ConversationID:     convID,
		BackendSupportsMCP: in.Capabilities.Has(capability.CapMCPTools),
		SkillsRoute:        in.Capabilities.PluginSkillsRoute(),
		SuppressUISkills:   in.SuppressUISkills,
	}
	specs, notices := s.gate.BuildTurnMCP(ctx, pgSess)
	skillsPrompt := s.gate.SkillsPrompt(ctx, pgSess)

	if len(notices) > 0 && sessionID > 0 {
		if fresh := s.filterUnnoticedForSession(ctx, sessionID, notices); len(fresh) > 0 {
			s.emitTurnPluginNotices(ctx, sessionID, fresh)
		}
	}
	return specs, skillsPrompt
}

// BuildTurnMCP 保留按 (agent, sessionID) 请求插件 MCP 服务的入口（供单测与既有调用方使用）。
func (s *Service) BuildTurnMCP(ctx context.Context, a *agent_entity.Agent, sessionID int64) []agentruntime.MCPServerSpec {
	var sess *chat_entity.Session
	if s != nil && s.sessionsRepo != nil && sessionID > 0 {
		if found, err := s.sessionsRepo.Find(ctx, sessionID); err == nil {
			sess = found
		}
	}
	specs, _ := s.BuildTurnPlugins(ctx, TurnPluginInput{
		Agent:   a,
		Session: sess,
		Capabilities: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}},
	})
	return specs
}

// filterUnnoticedForSession 确保每个会话里每个插件的不可用提示最多落一次（跨多轮与重启）：
// 重启后内存状态已空，必须回扫该会话已持久化的 plugin_notice 块以防重复提示。
func (s *Service) filterUnnoticedForSession(ctx context.Context, sessionID int64, notices []plugingate.Notice) []plugingate.Notice {
	if sessionID <= 0 || len(notices) == 0 {
		return notices
	}

	persisted := make(map[string]struct{})
	if s.messagesRepo != nil {
		if msgs, err := s.messagesRepo.List(ctx, sessionID); err == nil {
			for _, m := range msgs {
				if m == nil || !strings.Contains(m.BlocksJSON, `"plugin_notice"`) {
					continue
				}
				bs, berr := m.GetBlocks()
				if berr != nil {
					continue
				}
				for _, blk := range bs {
					switch nb := blk.(type) {
					case blocks.PluginNoticeBlock:
						if nb.PluginSyncID != "" {
							persisted[nb.PluginSyncID] = struct{}{}
						}
					case *blocks.PluginNoticeBlock:
						if nb != nil && nb.PluginSyncID != "" {
							persisted[nb.PluginSyncID] = struct{}{}
						}
					}
				}
			}
		}
	}

	s.noticedMu.Lock()
	defer s.noticedMu.Unlock()
	if s.noticedSessions == nil {
		s.noticedSessions = make(map[int64]map[string]struct{})
	}
	seen := s.noticedSessions[sessionID]
	if seen == nil {
		seen = make(map[string]struct{})
		s.noticedSessions[sessionID] = seen
	}
	for id := range persisted {
		seen[id] = struct{}{}
	}

	out := make([]plugingate.Notice, 0, len(notices))
	for _, n := range notices {
		if n.PluginSyncID == "" {
			continue
		}
		if _, dup := seen[n.PluginSyncID]; dup {
			continue
		}
		seen[n.PluginSyncID] = struct{}{}
		out = append(out, n)
	}
	return out
}

// ShouldInjectPluginsForSession 判断桌面端是否应为该会话注入插件 MCP 服务：
// 本机会话与未登录账号的 agentred 会话返回 true；已登录账号的 agentred 会话返回 false（由它自己注入，避免重复）。
func (s *Service) ShouldInjectPluginsForSession(ctx context.Context, sess *chat_entity.Session) bool {
	if sess == nil {
		return true
	}
	execFP := strings.TrimSpace(string(sess.ExecDeviceFingerprint))
	if execFP == "" || s.isLocalDevice(execFP) {
		return true
	}

	// 执行端是另一台设备（agentred）：据调度时已有的设备事实与配对来源判断其是否已登录账号。
	if s.isLoggedInAgentred(ctx, execFP) {
		return false
	}
	return true
}

func (s *Service) isLoggedInAgentred(ctx context.Context, fingerprint string) bool {
	if s.deviceFacts != nil {
		if views, err := s.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v == nil || string(v.Fingerprint) != fingerprint {
					continue
				}
				if v.InAccount {
					return true
				}
				if v.Facts != nil && len(v.Facts.Plugins) > 0 {
					return true
				}
			}
		}
	}
	if s.remoteDevices != nil {
		if devs, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d == nil || string(d.DaemonFingerprint) != fingerprint {
					continue
				}
				// RevokesOnRemove=false 表示该行源自账号收编或账号直连（而非纯局域网手动配对）。
				if !d.RevokesOnRemove && !d.LeftAccount {
					return true
				}
			}
		}
	}
	return false
}

func (s *Service) waitForStartingLocalPlugins(ctx context.Context, granted []plugingate.PluginGrant) {
	if s.host == nil {
		return
	}
	localFP := s.localFingerprint()
	localGranted := make([]plugingate.PluginGrant, 0, len(granted))
	for _, g := range granted {
		if !g.Enabled {
			continue
		}
		if _, isRemote := g.RemoteTarget(localFP); isRemote {
			continue
		}
		localGranted = append(localGranted, g)
	}
	if len(localGranted) == 0 {
		return
	}

	waitCtx, cancel := context.WithTimeout(ctx, s.waitSettledTimeout)
	defer cancel()

	// 若服务已启动但首次 ApplyFromRepo 尚未完成，在同一预算内等待其结束，
	// 防止首轮快照在宿主尚未加载任何插件时误判为空。
	if s.started.Load() {
		select {
		case <-s.initialApplyDone:
		case <-waitCtx.Done():
			return
		case <-s.bgCtx.Done():
			return
		}
	}

	// 若某本机已授权插件的文件仍在后台拉取中，也计入「启动中」并在同一预算内等待其落盘收敛。
	for _, g := range localGranted {
		fs := s.getFetchState(g.SyncID)
		if fs == nil || fs.status != fetchStatusPending || fs.doneCh == nil {
			continue
		}
		select {
		case <-fs.doneCh:
		case <-waitCtx.Done():
			return
		case <-s.bgCtx.Done():
			return
		}
	}

	needsWait := false
	for _, g := range localGranted {
		st := s.host.Status(g.SyncID)
		if st.State == pluginhost.StateStopped && st.Reason == "starting" {
			needsWait = true
			break
		}
	}
	if !needsWait {
		return
	}
	_ = s.host.WaitSettled(waitCtx)
}

func (s *Service) emitTurnPluginNotices(ctx context.Context, sessionID int64, notices []plugingate.Notice) {
	chat := s.chatPort()
	if chat == nil {
		return
	}
	pending := make([]blocks.PluginNoticeBlock, 0, len(notices))
	for _, n := range notices {
		blk := blocks.PluginNoticeBlock{
			PluginSyncID: n.PluginSyncID,
			PluginName:   n.PluginName,
			State:        n.State,
			Reason:       n.Reason,
		}
		if err := chat.AppendPluginNotice(ctx, sessionID, blk); err != nil {
			pending = append(pending, blk)
		}
	}
	if len(pending) == 0 {
		return
	}
	// buildRunRequest 发生在 chat_svc.activeTurns.Store 之前微秒级窗口；短时重试直到该轮登记完毕或取消。
	s.spawnBG(func() {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		remaining := pending
		for len(remaining) > 0 {
			select {
			case <-ctx.Done():
				return
			case <-s.bgCtx.Done():
				return
			case <-deadline.C:
				return
			case <-ticker.C:
				c := s.chatPort()
				if c == nil {
					return
				}
				next := remaining[:0]
				for _, blk := range remaining {
					if err := c.AppendPluginNotice(ctx, sessionID, blk); err != nil {
						next = append(next, blk)
					}
				}
				remaining = next
			}
		}
	})
}

// CallPluginPage 处理来自前端插件页面的工具调用。
// 若会话由已登录账号的 agentred（或非本机设备）执行，先在有本机转录时核对落库 plugin_page 块，
// 再通过 deviceClient.PageCall 转发给执行该会话的设备。
func (s *Service) CallPluginPage(ctx context.Context, req CallPluginPageInput) (*CallPluginPageResult, error) {
	return s.callPluginPage(ctx, req, true)
}

func (s *Service) callPluginPage(ctx context.Context, req CallPluginPageInput, allowForward bool) (*CallPluginPageResult, error) {
	convID := strings.TrimSpace(req.ConversationID)
	callID := strings.TrimSpace(req.CallID)
	tool := strings.TrimSpace(req.Tool)
	claimedPlugin := strings.TrimSpace(req.PluginSyncID)

	if convID == "" || callID == "" || tool == "" {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("conversation_id, call_id and tool are required")
	}

	var sess *chat_entity.Session
	if s.sessionsRepo != nil {
		found, err := s.sessionsRepo.FindByConversationID(ctx, convID)
		if err != nil {
			return nil, err
		}
		sess = found
	}

	if allowForward {
		// 1. 本机有该会话记录，但会话执行端是已登录账号的 agentred（与 ShouldInjectPluginsForSession 同口径）：
		//    先校对本机已落库的 plugin_page 块归属，再转发给执行端由其闸门放行。
		if sess != nil && !s.ShouldInjectPluginsForSession(ctx, sess) {
			actualPlugin, found, err := s.lookupStoredPagePlugin(ctx, convID, callID)
			if err != nil {
				return nil, err
			}
			if !found || actualPlugin == "" {
				return nil, ErrPageCallMismatch.WithMessage("plugin page block not found for call_id")
			}
			if claimedPlugin != "" && claimedPlugin != actualPlugin {
				return nil, ErrPageCallMismatch.WithMessage("plugin_sync_id does not match stored plugin_page block")
			}
			targetFP := strings.TrimSpace(string(sess.ExecDeviceFingerprint))
			return s.forwardPluginPageCall(ctx, targetFP, convID, actualPlugin, callID, tool, req.Arguments)
		}
		// 2. 会话不属于本机且调用方指定了远端设备指纹：直接转发给该设备校验并执行。
		if sess == nil && strings.TrimSpace(req.DeviceFingerprint) != "" && !s.isLocalDevice(req.DeviceFingerprint) {
			return s.forwardPluginPageCall(ctx, strings.TrimSpace(req.DeviceFingerprint), convID, claimedPlugin, callID, tool, req.Arguments)
		}
	}

	storedPage, found, err := s.lookupStoredPage(ctx, convID, callID)
	if err != nil {
		return nil, err
	}
	if !found || storedPage.pluginSyncID == "" {
		return nil, ErrPageCallMismatch.WithMessage("plugin page block not found for call_id")
	}
	actualPlugin := storedPage.pluginSyncID
	if claimedPlugin != "" && claimedPlugin != actualPlugin {
		return nil, ErrPageCallMismatch.WithMessage("plugin_sync_id does not match stored plugin_page block")
	}

	s.gate.RegisterPageCallWithVersion(convID, callID, actualPlugin, storedPage.pluginVersion)

	res, err := s.gate.CallFromPage(ctx, convID, actualPlugin, callID, tool, req.Arguments)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return &CallPluginPageResult{}, nil
	}
	return &CallPluginPageResult{
		ResultJSON: res.ResultJSON,
		IsError:    res.IsError,
	}, nil
}

func (s *Service) forwardPluginPageCall(
	ctx context.Context,
	targetFP, convID, pluginSyncID, callID, tool string,
	args json.RawMessage,
) (*CallPluginPageResult, error) {
	if s.deviceClient == nil || targetFP == "" {
		return nil, ErrDeviceOffline
	}
	res, err := s.deviceClient.PageCall(ctx, targetFP, pluginrpc.PageCallRequest{
		ConversationID: convID,
		PluginSyncID:   pluginSyncID,
		CallID:         callID,
		Tool:           tool,
		Arguments:      args,
	})
	if err != nil {
		if pluginrpc.CodeOf(err) == 0 {
			return nil, ErrDeviceOffline
		}
		return nil, err
	}
	if res == nil {
		return &CallPluginPageResult{}, nil
	}
	return &CallPluginPageResult{
		ResultJSON: res.ResultJSON,
		IsError:    res.IsError,
	}, nil
}

type livePageMeta struct {
	pluginSyncID  string
	pluginVersion string
}

func (s *Service) lookupStoredPagePlugin(ctx context.Context, conversationID, callID string) (string, bool, error) {
	meta, found, err := s.lookupStoredPage(ctx, conversationID, callID)
	return meta.pluginSyncID, found, err
}

func (s *Service) lookupStoredPage(ctx context.Context, conversationID, callID string) (livePageMeta, bool, error) {
	// 1. 优先查持久化转录消息中的 plugin_page 块（跨重启权威来源）。
	if s.sessionsRepo != nil && s.messagesRepo != nil {
		sess, err := s.sessionsRepo.FindByConversationID(ctx, conversationID)
		if err != nil {
			return livePageMeta{}, false, err
		}
		if sess != nil {
			msgs, err := s.messagesRepo.List(ctx, sess.ID)
			if err != nil {
				return livePageMeta{}, false, err
			}
			for _, msg := range msgs {
				if msg == nil {
					continue
				}
				if meta, ok := findPluginPageInMessage(msg, callID); ok {
					// 已在持久化转录中找到权威块，淘汰 livePages 里的内存副本。
					s.deleteLivePage(pageCallKey{conversationID: conversationID, callID: callID})
					return meta, true, nil
				}
			}
		}
	}

	// 2. 回退查进程内刚落块但尚未落盘/单测未配消息仓储时的实时表。
	s.livePagesMu.RLock()
	meta, ok := s.livePages[pageCallKey{conversationID: conversationID, callID: callID}]
	s.livePagesMu.RUnlock()
	if ok && meta.pluginSyncID != "" {
		return meta, true, nil
	}
	return livePageMeta{}, false, nil
}

func findPluginPageInMessage(msg interface {
	GetBlocks() ([]cagoblocks.ContentBlock, error)
}, callID string) (livePageMeta, bool) {
	decoded, err := msg.GetBlocks()
	if err != nil {
		return livePageMeta{}, false
	}
	for _, blk := range decoded {
		switch b := blk.(type) {
		case blocks.PluginPageBlock:
			if b.CallID == callID && b.PluginSyncID != "" {
				return livePageMeta{pluginSyncID: b.PluginSyncID, pluginVersion: b.PluginVersion}, true
			}
		case *blocks.PluginPageBlock:
			if b != nil && b.CallID == callID && b.PluginSyncID != "" {
				return livePageMeta{pluginSyncID: b.PluginSyncID, pluginVersion: b.PluginVersion}, true
			}
		}
	}
	return livePageMeta{}, false
}

// ── plugingate 端口适配实现 ──────────────────────────────────────────────────

type gateGrantsAdapter struct{ svc *Service }

func (a *gateGrantsAdapter) ListGranted(ctx context.Context, agentSyncID string) ([]plugingate.PluginGrant, error) {
	if a.svc.pluginsRepo == nil || strings.TrimSpace(agentSyncID) == "" {
		return nil, nil
	}
	rows, err := a.svc.pluginsRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]plugingate.PluginGrant, 0)
	for _, row := range rows {
		if row == nil {
			continue
		}
		g := pluginEntityToGrant(row)
		if g.GrantedTo(agentSyncID) {
			out = append(out, g)
		}
	}
	return out, nil
}

func (a *gateGrantsAdapter) Get(ctx context.Context, syncID string) (plugingate.PluginGrant, bool, error) {
	if a.svc.pluginsRepo == nil || strings.TrimSpace(syncID) == "" {
		return plugingate.PluginGrant{}, false, nil
	}
	row, err := a.svc.pluginsRepo.FindBySyncID(ctx, syncID)
	if err != nil || row == nil {
		return plugingate.PluginGrant{}, false, err
	}
	return pluginEntityToGrant(row), true, nil
}

func pluginEntityRevision(row *plugin_entity.Plugin) string {
	if row == nil {
		return ""
	}
	ver := strings.TrimSpace(row.Version)
	src, _ := row.GetSource()
	if commit := strings.TrimSpace(src.Commit); commit != "" {
		return ver + "@" + commit
	}
	if sum := strings.TrimSpace(src.SHA256); sum != "" {
		return ver + "@" + sum
	}
	return ver
}

func pluginEntityToGrant(row *plugin_entity.Plugin) plugingate.PluginGrant {
	placement, _ := row.GetPlacement()
	modes, _ := row.GetToolModes()
	agents, _ := row.GetAgentSyncIDs()
	excluded, _ := row.GetExcludedAgentSyncIDs()
	return plugingate.PluginGrant{
		SyncID:               row.SyncID,
		Key:                  row.Key,
		Name:                 row.Name,
		Icon:                 row.Icon,
		Version:              pluginEntityRevision(row),
		Enabled:              row.Enabled,
		Placement:            placement,
		ToolModes:            modes.ToWire(),
		AgentSyncIDs:         slices.Clone(agents),
		AutoGrant:            row.AutoGrant,
		ExcludedAgentSyncIDs: slices.Clone(excluded),
	}
}

type gateApproverAdapter struct{ svc *Service }

func (a *gateApproverAdapter) Ask(ctx context.Context, req plugingate.ApprovalRequest) (agenttool.Decision, error) {
	chat := a.svc.chatPort()
	if chat == nil {
		return agenttool.Decision{Kind: agenttool.DecisionDeny}, errors.New("chat approval service unavailable")
	}
	return chat.RequestPluginApproval(ctx, req.Session.SessionID, req.Request)
}

type gatePersistAdapter struct{ svc *Service }

func (a *gatePersistAdapter) Always(ctx context.Context, syncID, tool string) error {
	return a.svc.persistToolModeAlways(ctx, syncID, tool)
}

type gatePagesAdapter struct{ svc *Service }

func (s *Service) recordLivePage(key pageCallKey, meta livePageMeta) {
	s.livePagesMu.Lock()
	defer s.livePagesMu.Unlock()
	if elem, ok := s.livePagesElems[key]; ok {
		s.livePages[key] = meta
		s.livePagesOrder.MoveToFront(elem)
		return
	}
	s.livePages[key] = meta
	elem := s.livePagesOrder.PushFront(key)
	s.livePagesElems[key] = elem
	for len(s.livePages) > maxLivePages {
		oldest := s.livePagesOrder.Back()
		if oldest == nil {
			break
		}
		oldKey := oldest.Value.(pageCallKey)
		s.livePagesOrder.Remove(oldest)
		delete(s.livePagesElems, oldKey)
		delete(s.livePages, oldKey)
	}
}

func (s *Service) deleteLivePage(key pageCallKey) {
	s.livePagesMu.Lock()
	defer s.livePagesMu.Unlock()
	if elem, ok := s.livePagesElems[key]; ok {
		s.livePagesOrder.Remove(elem)
		delete(s.livePagesElems, key)
	}
	delete(s.livePages, key)
}

func (a *gatePagesAdapter) Emit(ctx context.Context, page plugingate.PagePayload) error {
	if page.Session.ConversationID != "" && page.CallID != "" && page.PluginSyncID != "" {
		a.svc.recordLivePage(
			pageCallKey{conversationID: page.Session.ConversationID, callID: page.CallID},
			livePageMeta{pluginSyncID: page.PluginSyncID, pluginVersion: page.PluginVersion},
		)
	}
	chat := a.svc.chatPort()
	if chat == nil {
		return nil
	}
	return chat.AppendPluginPage(ctx, page.Session.SessionID, blocks.PluginPageBlock{
		PluginSyncID:  page.PluginSyncID,
		PluginName:    page.PluginName,
		PluginIcon:    page.PluginIcon,
		PluginVersion: page.PluginVersion,
		Tool:          page.Tool,
		CallID:        page.CallID,
		HTML:          page.HTML,
		ResultJSON:    append(json.RawMessage(nil), page.ResultJSON...),
		Domains:       slices.Clone(page.Domains),
	})
}

type gateSessionLookupAdapter struct{ svc *Service }

func (a *gateSessionLookupAdapter) LookupSession(ctx context.Context, conversationID string) (plugingate.Session, bool, error) {
	if a.svc.sessionsRepo == nil || strings.TrimSpace(conversationID) == "" {
		return plugingate.Session{}, false, nil
	}
	sess, err := a.svc.sessionsRepo.FindByConversationID(ctx, conversationID)
	if err != nil || sess == nil {
		return plugingate.Session{}, false, err
	}
	agentSyncID := ""
	if a.svc.agentsRepo != nil && sess.AgentID > 0 {
		if ag, aerr := a.svc.agentsRepo.Find(ctx, sess.AgentID); aerr == nil && ag != nil {
			agentSyncID = ag.SyncID
		}
	}
	return plugingate.Session{
		AgentSyncID:        agentSyncID,
		AgentID:            sess.AgentID,
		SessionID:          sess.ID,
		ConversationID:     sess.ConversationID,
		BackendSupportsMCP: true,
	}, true, nil
}

// gateRouterAdapter 是 plugingate.Router 的薄适配：状态/工具/在线来自同步的设备情况，
// 实际工具调用通过 pluginrpc.DeviceClient.CallTool（同时透传插件页面）。
type gateRouterAdapter struct{ svc *Service }

func (a *gateRouterAdapter) Status(ctx context.Context, fingerprint, pluginSyncID string) (plugingate.RemotePluginStatus, error) {
	fp := strings.TrimSpace(fingerprint)
	out := plugingate.RemotePluginStatus{}
	if fp == "" {
		return out, nil
	}

	if a.svc.remoteDevices != nil {
		if devs, err := a.svc.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d != nil && string(d.DaemonFingerprint) == fp {
					out.DeviceName = d.Name
					out.Online = d.Online
					break
				}
			}
		}
	}

	if a.svc.deviceFacts != nil {
		if views, err := a.svc.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v == nil || string(v.Fingerprint) != fp {
					continue
				}
				if out.DeviceName == "" {
					out.DeviceName = v.Name
				}
				if v.Reachable {
					out.Online = true
				}
				if v.Facts != nil {
					for _, dp := range v.Facts.Plugins {
						if dp.SyncID == pluginSyncID {
							out.Status = devicePluginToHostStatus(dp)
							break
						}
					}
				}
				break
			}
		}
	}

	for _, ad := range a.svc.getAccountDevices(ctx) {
		if string(ad.Fingerprint) != fp {
			continue
		}
		if out.DeviceName == "" {
			out.DeviceName = ad.Name
		}
		if ad.Online {
			out.Online = true
		}
		break
	}

	return out, nil
}

func (a *gateRouterAdapter) Call(ctx context.Context, fingerprint string, req plugingate.RouteCallRequest) (*plugingate.RouteCallResult, error) {
	if a.svc.deviceClient == nil {
		return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
	}
	res, err := a.svc.deviceClient.CallTool(ctx, fingerprint, pluginrpc.ToolCallRequest{
		PluginSyncID:   req.PluginSyncID,
		Tool:           req.Tool,
		Arguments:      req.Arguments,
		ConversationID: req.ConversationID,
		AgentSyncID:    req.AgentSyncID,
	})
	if err != nil {
		// 仅把传输/离线类错误翻为 DeviceOfflineError；插件自身业务错误原样透传。
		if pluginrpc.CodeOf(err) == 0 {
			st, _ := a.Status(ctx, fingerprint, req.PluginSyncID)
			logger.Ctx(ctx).Debug("plugin_svc.router: remote call failed, treating device as offline",
				zap.String("fingerprint", fingerprint),
				zap.String("pluginSyncId", req.PluginSyncID),
				zap.Error(err))
			return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint, DeviceName: st.DeviceName}
		}
		return nil, err
	}
	if res == nil {
		return &plugingate.RouteCallResult{Result: &pluginhost.Result{}}, nil
	}
	var hostRes pluginhost.Result
	if len(res.ResultJSON) > 0 {
		if uerr := json.Unmarshal(res.ResultJSON, &hostRes); uerr != nil {
			hostRes = pluginhost.Result{
				Content: []json.RawMessage{mustMarshalTextContent(string(res.ResultJSON))},
				IsError: res.IsError,
			}
		}
	}
	if res.IsError {
		hostRes.IsError = true
	}
	return &plugingate.RouteCallResult{
		Result: &hostRes,
		Page:   res.Page,
	}, nil
}

func devicePluginToHostStatus(dp syncwire.DevicePlugin) pluginhost.Status {
	tools := make([]pluginhost.Tool, len(dp.Tools))
	for i, tl := range dp.Tools {
		tools[i] = pluginhost.Tool{
			Name:        tl.Name,
			Title:       tl.Title,
			Description: tl.Description,
			ReadOnly:    tl.ReadOnly,
			Hidden:      tl.Hidden,
		}
	}
	return pluginhost.Status{
		SyncID:        dp.SyncID,
		Key:           dp.Key,
		Version:       dp.Version,
		State:         pluginhost.State(dp.State),
		Reason:        dp.Reason,
		MissingConfig: slices.Clone(dp.MissingConfig),
		SecretsSet:    slices.Clone(dp.SecretsSet),
		Account:       dp.Account,
		Tools:         tools,
	}
}

func mustMarshalTextContent(text string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	return raw
}
