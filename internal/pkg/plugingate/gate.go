package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

type toolScopeKey struct {
	syncID string
	tool   string
}

type pluginSnapshot struct {
	syncID      string
	key         string
	displayName string
	toolNames   []string
	visibleSet  map[string]struct{}
	mcpTools    []mcpToolSchema
}

type mcpToolSchema struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *mcpAnnotations `json:"annotations,omitempty"`
}

type mcpAnnotations struct {
	ReadOnlyHint bool `json:"readOnlyHint,omitempty"`
}

type pageCallRecord struct {
	pluginSyncID  string
	pluginVersion string
}

type sessionState struct {
	convID   string
	session  Session
	tokenRef agenttool.Ref

	buildMu sync.Mutex

	mu                 sync.RWMutex
	snapshotDone       bool
	pendingNotices     []Notice
	pluginOrder        []string
	plugins            map[string]*pluginSnapshot
	skillPlugins       map[string]string // plugin key 或 syncID -> syncID
	hasSkills          bool
	skillsRoute        capability.PluginSkillsRoute
	skillsList         string
	skillsInstructions string
	noticed            map[string]bool
	sessionAllowed     map[toolScopeKey]bool
	pageCalls          map[string]pageCallRecord // callID -> 产出该页面的插件与版本
	pendingAsks        map[string]context.CancelFunc
}

func newSessionState(convID string, sess Session, ref agenttool.Ref) *sessionState {
	return &sessionState{
		convID:         convID,
		session:        sess,
		tokenRef:       ref,
		plugins:        make(map[string]*pluginSnapshot),
		skillPlugins:   make(map[string]string),
		noticed:        make(map[string]bool),
		sessionAllowed: make(map[toolScopeKey]bool),
		pageCalls:      make(map[string]pageCallRecord),
		pendingAsks:    make(map[string]context.CancelFunc),
	}
}

func (s *sessionState) hasSessionAllow(syncID, tool string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionAllowed[toolScopeKey{syncID: syncID, tool: tool}]
}

func (s *sessionState) setSessionAllow(syncID, tool string) {
	s.mu.Lock()
	s.sessionAllowed[toolScopeKey{syncID: syncID, tool: tool}] = true
	s.mu.Unlock()
}

func (s *sessionState) recordPageCall(callID, pluginSyncID, pluginVersion string) {
	if callID == "" || pluginSyncID == "" {
		return
	}
	s.mu.Lock()
	s.pageCalls[callID] = pageCallRecord{
		pluginSyncID:  pluginSyncID,
		pluginVersion: pluginVersion,
	}
	s.mu.Unlock()
}

func (s *sessionState) pageCallOwner(callID string) (pageCallRecord, bool) {
	if callID == "" {
		return pageCallRecord{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.pageCalls[callID]
	return rec, ok
}

func (s *sessionState) addPendingAsk(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.pendingAsks[id] = cancel
	s.mu.Unlock()
}

func (s *sessionState) removePendingAsk(id string) {
	s.mu.Lock()
	delete(s.pendingAsks, id)
	s.mu.Unlock()
}

func (s *sessionState) cancelAllPendingAsks() {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.pendingAsks))
	for id, fn := range s.pendingAsks {
		cancels = append(cancels, fn)
		delete(s.pendingAsks, id)
	}
	s.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

// Gate 是插件会话 MCP 入口与工具权限闸门。
// 复用 agenttool.TokenSigner 签发与校验会话级无状态令牌，确保桌面端与 agentred 行为一致。
type Gate struct {
	host                       Host
	grants                     Grants
	approver                   Approver
	persist                    Persist
	router                     Router
	pages                      Pages
	secrets                    pluginhost.SecretStore
	sessionLookup              SessionLookup
	surfaces                   Surfaces
	callHost                   CallHost
	calls                      callTable
	localDeviceFingerprint     string
	maxResultBytes             int
	maxSkillsInstructionsBytes int

	signer              *agenttool.TokenSigner
	nextSynthSess       atomic.Int64
	mu                  sync.RWMutex
	baseURL             string
	sessionsByConv      map[string]*sessionState
	sessionsByRef       map[agenttool.Ref]*sessionState
	registeredPageCalls map[string]pageCallRecord // convID+"\x00"+callID -> 宿主登记的落库页面元数据（跨重启）
}

// New 构造插件会话闸门。
func New(opts Options) *Gate {
	maxResult := opts.MaxResultBytes
	if maxResult <= 0 {
		maxResult = DefaultMaxResultBytes
	}
	maxSkills := opts.MaxSkillsInstructionsBytes
	if maxSkills <= 0 {
		maxSkills = DefaultMaxSkillsInstructionsBytes
	}
	return &Gate{
		host:                       opts.Host,
		grants:                     opts.Grants,
		approver:                   opts.Approver,
		persist:                    opts.Persist,
		router:                     opts.Router,
		pages:                      opts.Pages,
		secrets:                    opts.Secrets,
		sessionLookup:              opts.SessionLookup,
		surfaces:                   opts.Surfaces,
		callHost:                   opts.Calls,
		localDeviceFingerprint:     strings.TrimSpace(opts.LocalDeviceFingerprint),
		maxResultBytes:             maxResult,
		maxSkillsInstructionsBytes: maxSkills,
		signer:                     agenttool.NewTokenSigner(),
		sessionsByConv:             make(map[string]*sessionState),
		sessionsByRef:              make(map[agenttool.Ref]*sessionState),
		registeredPageCalls:        make(map[string]pageCallRecord),
	}
}

// SetGatewayBaseURL 注入宿主本地 HTTP 网关的根地址（如 http://127.0.0.1:12345）。
func (g *Gate) SetGatewayBaseURL(u string) {
	g.mu.Lock()
	g.baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
	g.mu.Unlock()
}

func (g *Gate) gatewayBaseURL() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.baseURL
}

// Handler 返回挂载在宿主网关 /mcp/plugin/ 前缀上的 MCP Streamable HTTP 处理器。
func (g *Gate) Handler() http.Handler {
	return http.HandlerFunc(g.serveHTTP)
}

// HasSessionSnapshot 报告闸门内存里是否已为该会话拍下快照，
// 供宿主跳过仅用于首轮建快照的来源查库。
func (g *Gate) HasSessionSnapshot(conversationID string) bool {
	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		return false
	}
	g.mu.RLock()
	st := g.sessionsByConv[convID]
	g.mu.RUnlock()
	if st == nil {
		return false
	}
	st.mu.RLock()
	done := st.snapshotDone
	st.mu.RUnlock()
	return done
}

// CancelSession 取消该会话全部等待中的插件工具审批，但保留会话快照记忆。
func (g *Gate) CancelSession(conversationID string) {
	if conversationID == "" {
		return
	}
	g.mu.RLock()
	st := g.sessionsByConv[conversationID]
	g.mu.RUnlock()
	if st != nil {
		st.cancelAllPendingAsks()
	}
}

// ForgetSession 取消该会话全部等待中的审批并清除会话内全部记忆（快照、本会话放行、未就绪提示、令牌槽位）。
func (g *Gate) ForgetSession(conversationID string) {
	if conversationID == "" {
		return
	}
	g.mu.Lock()
	st := g.sessionsByConv[conversationID]
	if st != nil {
		delete(g.sessionsByConv, conversationID)
		delete(g.sessionsByRef, st.tokenRef)
	}
	g.mu.Unlock()
	if st != nil {
		st.cancelAllPendingAsks()
	}
}

// RegisterPageCall 供宿主在恢复历史会话时登记已落库插件页面的 callID → pluginSyncID 归属，
// 确保页面只能调用同一插件的工具。
func (g *Gate) RegisterPageCall(conversationID, callID, pluginSyncID string) {
	g.RegisterPageCallWithVersion(conversationID, callID, pluginSyncID, "")
}

// RegisterPageCallWithVersion 在登记页面归属的同时记下产出该页面时的插件版本，
// 插件更新后据此拒绝旧会话页面的工具调用（即使进程重启后会话尚未重新加载入内存也生效）。
func (g *Gate) RegisterPageCallWithVersion(conversationID, callID, pluginSyncID, pluginVersion string) {
	if conversationID == "" || callID == "" || pluginSyncID == "" {
		return
	}
	g.mu.Lock()
	st := g.sessionsByConv[conversationID]
	if st == nil {
		// 进程重启后历史会话尚未入内存，暂存待 CallFromPage 建出会话状态时消费。
		if len(g.registeredPageCalls) >= 1024 {
			clear(g.registeredPageCalls)
		}
		g.registeredPageCalls[conversationID+"\x00"+callID] = pageCallRecord{
			pluginSyncID:  pluginSyncID,
			pluginVersion: pluginVersion,
		}
	}
	g.mu.Unlock()
	if st != nil {
		st.recordPageCall(callID, pluginSyncID, pluginVersion)
	}
}

func (g *Gate) takeRegisteredPageCall(conversationID, callID string) (pageCallRecord, bool) {
	if conversationID == "" || callID == "" {
		return pageCallRecord{}, false
	}
	key := conversationID + "\x00" + callID
	g.mu.Lock()
	rec, ok := g.registeredPageCalls[key]
	if ok {
		delete(g.registeredPageCalls, key)
	}
	g.mu.Unlock()
	return rec, ok
}

// BuildTurnMCP 为本轮会话构建插件 MCPServerSpec 与未就绪插件提示。
// 首次进入会话时拍下工具列表与技能快照；同一会话后续轮次复用快照与令牌，且同一插件只提示一次。
func (g *Gate) BuildTurnMCP(ctx context.Context, sess Session) ([]agentruntime.MCPServerSpec, []Notice) {
	baseURL := g.gatewayBaseURL()
	if !sess.BackendSupportsMCP || baseURL == "" || sess.AgentSyncID == "" || g.grants == nil {
		return nil, nil
	}

	st := g.ensureSession(sess)
	st.buildMu.Lock()
	defer st.buildMu.Unlock()

	g.ensureSessionSnapshotLocked(ctx, st, sess)

	st.mu.Lock()
	notices := st.pendingNotices
	st.pendingNotices = nil
	st.mu.Unlock()

	return g.buildSpecsFromSnapshot(st, baseURL), notices
}

// SkillsPrompt 返回应拼进本轮系统提示词的插件技能清单。
// 仅当引擎声明走系统提示词通道且存在已授权、已启用且本机可用的插件技能时返回非空文本；
// 清单按插件 key、技能名稳定排序，上限 8 KiB，超出时按插件边界截断并记录日志。
func (g *Gate) SkillsPrompt(ctx context.Context, sess Session) string {
	if sess.SkillsRoute != capability.PluginSkillsRouteSystemPrompt || sess.AgentSyncID == "" || g.grants == nil {
		return ""
	}

	st := g.ensureSession(sess)
	st.buildMu.Lock()
	defer st.buildMu.Unlock()

	g.ensureSessionSnapshotLocked(ctx, st, sess)

	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.skillsRoute != capability.PluginSkillsRouteSystemPrompt || !st.hasSkills {
		return ""
	}
	return st.skillsList
}

func (g *Gate) ensureSessionSnapshotLocked(ctx context.Context, st *sessionState, sess Session) {
	st.mu.RLock()
	alreadySnapshotted := st.snapshotDone
	st.mu.RUnlock()
	if alreadySnapshotted {
		return
	}
	notices := g.initSessionSnapshot(ctx, st, sess)
	if len(notices) > 0 {
		st.mu.Lock()
		st.pendingNotices = append(st.pendingNotices, notices...)
		st.mu.Unlock()
	}
}

func (g *Gate) ensureSession(sess Session) *sessionState {
	convID := strings.TrimSpace(sess.ConversationID)
	if convID == "" {
		convID = fmt.Sprintf("session:%d", sess.SessionID)
		sess.ConversationID = convID
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if st, ok := g.sessionsByConv[convID]; ok {
		return st
	}

	tokenSessionID := sess.SessionID
	if tokenSessionID == 0 {
		// agentred 或控制台会话可能没有数字 SessionID，分配独立负槽位避免令牌冲突。
		tokenSessionID = -g.nextSynthSess.Add(1)
	}
	ref := agenttool.Ref{AgentID: sess.AgentID, SessionID: tokenSessionID}
	// 防御相同 (AgentID, SessionID) 映射到另一条未清理会话的冲突。
	if _, clash := g.sessionsByRef[ref]; clash {
		ref.SessionID = -g.nextSynthSess.Add(1)
	}

	st := newSessionState(convID, sess, ref)
	g.sessionsByConv[convID] = st
	g.sessionsByRef[ref] = st
	return st
}

func (g *Gate) initSessionSnapshot(ctx context.Context, st *sessionState, sess Session) []Notice {
	granted, err := g.grants.ListGranted(ctx, sess.AgentSyncID)
	if err != nil {
		logger.Ctx(ctx).Warn("plugingate.BuildTurnMCP: list granted plugins failed",
			zap.String("conversationId", st.convID),
			zap.Error(err))
		return nil
	}
	sort.Slice(granted, func(i, j int) bool {
		if granted[i].Key != granted[j].Key {
			return granted[i].Key < granted[j].Key
		}
		return granted[i].SyncID < granted[j].SyncID
	})

	var (
		notices     []Notice
		skillGroups []pluginSkillGroup
		pluginOrder []string
		plugins     = make(map[string]*pluginSnapshot)
		skillMap    = make(map[string]string)
	)

	skillsEnabled := sess.SkillsRoute == capability.PluginSkillsRouteSystemPrompt ||
		sess.SkillsRoute == capability.PluginSkillsRouteMCP

	for _, grant := range granted {
		if !grant.Enabled || !grant.GrantedTo(sess.AgentSyncID) {
			continue
		}
		_, isRemote := grant.RemoteTarget(g.localDeviceFingerprint)
		tools, ready, state, reason := g.inspectPluginForSession(ctx, grant)
		if !ready {
			st.mu.Lock()
			already := st.noticed[grant.SyncID]
			if !already {
				st.noticed[grant.SyncID] = true
			}
			st.mu.Unlock()
			if !already {
				notices = append(notices, Notice{
					PluginSyncID: grant.SyncID,
					PluginKey:    grant.Key,
					PluginName:   grant.DisplayName(),
					State:        state,
					Reason:       reason,
				})
			}
			continue
		}

		visibleTools := make([]pluginhost.Tool, 0, len(tools))
		for _, tl := range tools {
			if tl.Hidden || tl.Name == pluginhost.EventToolName {
				continue
			}
			if grant.ModeFor(tl.Name) == ToolModeOff {
				continue
			}
			visibleTools = append(visibleTools, tl)
		}
		sort.Slice(visibleTools, func(i, j int) bool { return visibleTools[i].Name < visibleTools[j].Name })

		var skills []pluginhost.Skill
		if skillsEnabled && !isRemote && g.host != nil {
			rawSkills := g.host.Skills(grant.SyncID)
			for _, sk := range rawSkills {
				if sk.RequiresUI && !g.showsPluginUI(ctx, sess, grant.SyncID) {
					continue
				}
				skills = append(skills, sk)
			}
		}

		// 零可见启用工具且无技能的插件不注入任何 MCP server。
		if len(visibleTools) == 0 && len(skills) == 0 {
			continue
		}

		if len(visibleTools) > 0 {
			snap := &pluginSnapshot{
				syncID:      grant.SyncID,
				key:         grant.Key,
				displayName: grant.DisplayName(),
				toolNames:   make([]string, 0, len(visibleTools)),
				visibleSet:  make(map[string]struct{}, len(visibleTools)),
				mcpTools:    make([]mcpToolSchema, 0, len(visibleTools)),
			}
			for _, tl := range visibleTools {
				snap.toolNames = append(snap.toolNames, tl.Name)
				snap.visibleSet[tl.Name] = struct{}{}
				schema := tl.InputSchema
				if len(schema) == 0 {
					schema = json.RawMessage(`{"type":"object"}`)
				}
				var ann *mcpAnnotations
				if tl.ReadOnly {
					ann = &mcpAnnotations{ReadOnlyHint: true}
				}
				snap.mcpTools = append(snap.mcpTools, mcpToolSchema{
					Name:        tl.Name,
					Title:       tl.Title,
					Description: tl.Description,
					InputSchema: schema,
					Annotations: ann,
				})
			}
			pluginOrder = append(pluginOrder, grant.SyncID)
			plugins[grant.SyncID] = snap
		}

		if len(skills) > 0 {
			skillMap[grant.SyncID] = grant.SyncID
			if grant.Key != "" {
				skillMap[grant.Key] = grant.SyncID
			}
			sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
			skillGroups = append(skillGroups, pluginSkillGroup{
				pluginKey: firstNonEmpty(grant.Key, grant.SyncID),
				skills:    skills,
			})
		}
	}

	skillsList := formatSkillsList(ctx, st.convID, skillGroups, g.maxSkillsInstructionsBytes)
	var instructions string
	if sess.SkillsRoute == capability.PluginSkillsRouteMCP {
		instructions = skillsList
	}

	st.mu.Lock()
	st.pluginOrder = pluginOrder
	st.plugins = plugins
	st.skillPlugins = skillMap
	st.hasSkills = len(skillGroups) > 0
	st.skillsRoute = sess.SkillsRoute
	st.skillsList = skillsList
	st.skillsInstructions = instructions
	st.snapshotDone = true
	st.mu.Unlock()

	return notices
}

const (
	skillsListHeader     = "已授权插件附带了以下技能说明，需要时请调用 read_plugin_skill(plugin, skill, path?) 读取全文或附带文件："
	skillsTruncationNote = "\n...(部分插件技能超出长度上限已省略)"
)

type pluginSkillGroup struct {
	pluginKey string
	skills    []pluginhost.Skill
}

// formatSkillsList 按插件 key、技能名稳定拼接技能清单，总长度不超过 maxBytes。
// 超出上限时按插件边界整块截断（不切在插件或单条技能中间）并记录日志。
func formatSkillsList(ctx context.Context, convID string, groups []pluginSkillGroup, maxBytes int) string {
	if len(groups) == 0 {
		return ""
	}
	blocks := make([]string, len(groups))
	totalBytes := len(skillsListHeader)
	for i, grp := range groups {
		var pb strings.Builder
		for _, sk := range grp.skills {
			pb.WriteString("\n- ")
			pb.WriteString(grp.pluginKey)
			pb.WriteString("/")
			pb.WriteString(sk.Name)
			if desc := strings.TrimSpace(sk.Description); desc != "" {
				pb.WriteString(": ")
				pb.WriteString(desc)
			}
		}
		blocks[i] = pb.String()
		totalBytes += len(blocks[i])
	}

	if maxBytes <= 0 || totalBytes <= maxBytes {
		var sb strings.Builder
		sb.Grow(totalBytes)
		sb.WriteString(skillsListHeader)
		for _, blk := range blocks {
			sb.WriteString(blk)
		}
		return sb.String()
	}

	var sb strings.Builder
	sb.WriteString(skillsListHeader)
	used := len(skillsListHeader)
	included := 0
	for i, blk := range blocks {
		if used+len(blk)+len(skillsTruncationNote) > maxBytes {
			break
		}
		sb.WriteString(blk)
		used += len(blk)
		included = i + 1
	}

	omittedKeys := make([]string, 0, len(groups)-included)
	for _, grp := range groups[included:] {
		omittedKeys = append(omittedKeys, grp.pluginKey)
	}
	logger.Ctx(ctx).Warn("plugingate.formatSkillsList: truncated at plugin boundary",
		zap.String("conversationId", convID),
		zap.Int("includedPlugins", included),
		zap.Int("omittedPlugins", len(omittedKeys)),
		zap.Strings("omittedPluginKeys", omittedKeys),
		zap.Int("maxBytes", maxBytes))

	if included == 0 {
		return ""
	}
	sb.WriteString(skillsTruncationNote)
	return sb.String()
}

func (g *Gate) inspectPluginForSession(ctx context.Context, grant PluginGrant) ([]pluginhost.Tool, bool, string, string) {
	if fp, isRemote := grant.RemoteTarget(g.localDeviceFingerprint); isRemote {
		if fp == "" || g.router == nil {
			return nil, false, "offline", (&DeviceOfflineError{Fingerprint: fp}).Error()
		}
		remote, err := g.router.Status(ctx, fp, grant.SyncID)
		if err != nil {
			if errors.Is(err, ErrDeviceOffline) {
				return nil, false, "offline", err.Error()
			}
			return nil, false, string(pluginhost.StateFailed), err.Error()
		}
		if !remote.Online {
			return nil, false, "offline", (&DeviceOfflineError{Fingerprint: fp, DeviceName: remote.DeviceName}).Error()
		}
		if remote.Status.State != pluginhost.StateReady {
			state := string(remote.Status.State)
			if state == "" {
				state = string(pluginhost.StateFailed)
			}
			return nil, false, state, remote.Status.Reason
		}
		return remote.Status.Tools, true, string(pluginhost.StateReady), ""
	}

	if g.host == nil {
		return nil, false, string(pluginhost.StateFailed), "插件宿主未就绪"
	}
	st := g.host.Status(grant.SyncID)
	if st.State != pluginhost.StateReady {
		state := string(st.State)
		if state == "" {
			state = string(pluginhost.StateFailed)
		}
		return nil, false, state, st.Reason
	}
	return st.Tools, true, string(pluginhost.StateReady), ""
}

func (g *Gate) buildSpecsFromSnapshot(st *sessionState, baseURL string) []agentruntime.MCPServerSpec {
	tok := g.signer.MintToken(st.tokenRef.AgentID, st.tokenRef.SessionID)
	authHeader := map[string]string{"Authorization": "Bearer " + tok}

	st.mu.RLock()
	defer st.mu.RUnlock()

	includeSkillsServer := st.hasSkills &&
		(st.skillsRoute == capability.PluginSkillsRouteSystemPrompt || st.skillsRoute == capability.PluginSkillsRouteMCP)
	capN := len(st.pluginOrder)
	if includeSkillsServer {
		capN++
	}
	if capN == 0 {
		return nil
	}

	specs := make([]agentruntime.MCPServerSpec, 0, capN)
	for _, syncID := range st.pluginOrder {
		snap := st.plugins[syncID]
		if snap == nil || len(snap.toolNames) == 0 {
			continue
		}
		specs = append(specs, agentruntime.MCPServerSpec{
			Name:    "plugin-" + snap.key,
			URL:     baseURL + MCPPathPrefix + snap.syncID,
			Headers: map[string]string{"Authorization": authHeader["Authorization"]},
			Tools:   append([]string(nil), snap.toolNames...),
		})
	}
	if includeSkillsServer {
		specs = append(specs, agentruntime.MCPServerSpec{
			Name:    SkillsServerName,
			URL:     baseURL + SkillsPath,
			Headers: map[string]string{"Authorization": authHeader["Authorization"]},
			Tools:   []string{SkillsToolName},
		})
	}
	return specs
}

func (g *Gate) lookupSessionByToken(tok string) (*sessionState, bool) {
	ref, ok := g.signer.Lookup(tok)
	if !ok {
		return nil, false
	}
	g.mu.RLock()
	st, exists := g.sessionsByRef[ref]
	g.mu.RUnlock()
	return st, exists
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
