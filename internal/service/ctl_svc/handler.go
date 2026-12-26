package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// routePrefix 控制 API 的版本化前缀；gateway 已把 /ctl/* 全部转到本 handler。
const routePrefix = "/ctl/v1/"

// ctlHandler 是 /ctl/* 的 HTTP handler：先过 bearer 鉴权，再按路径分发。
type ctlHandler struct {
	// token 是握手 token（全权）；sessions 校验会话级 token（读 + send）。
	token     string
	sessions  SessionTokenVerifier
	agents    AgentGateway
	projects  ProjectGateway
	chat      ChatGateway
	resources Resources
	// conversations 按 conversation_id 定位与操作会话(nil = 未就绪,会话端点 503)。
	conversations Conversations
	// pollInterval 是 wait / tail 复查会话运行态的间隔(0 = defaultPollInterval)。
	pollInterval time.Duration
	// cards 把 send 建出的子会话升级成调用方转录里的子代理卡(nil = 不升级)。
	cards SubagentCards
	// dispatches 登记会话间的派发关系(nil = 不登记),见 dispatch.go。
	dispatches chat_svc.DispatchRecorder
	// approvals 在会话里出审批卡；external 是桌面端弹窗的待审批队列（nil = 不可用）。
	approvals   SessionApprovals
	external    ExternalApprovals
	gitCreds    GitCredentialMinter
	uploadsOnce sync.Once
	uploads     *attachmentUploadStore
	// ext 是应用与插件专用身份（agx_…）的验签、策略与宿主端口。
	ext *ctlExtIdentity
}

func (h *ctlHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cred, ok := h.authenticate(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "invalid control token")
		return
	}
	route := strings.TrimPrefix(r.URL.Path, routePrefix)
	if cred.session && !sessionRoutes[route] {
		writeErr(w, http.StatusForbidden, "a session token cannot call "+route)
		return
	}
	if cred.ext {
		if h.ext == nil || h.ext.gate == nil {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		if err := h.ext.gate.AllowRoute(cred.subject.Kind, route); err != nil {
			writeExtErr(w, err)
			return
		}
	}
	switch route {
	case "resources":
		h.serveResources(w, r, cred)
	case automationRunRoute:
		h.serveAutomationRun(w, r, cred)
	case "provider-test":
		h.serveProviderTest(w, r)
	case "provider-discover":
		h.serveProviderDiscover(w, r)
	case "agents":
		h.serveAgents(w, r, cred)
	case "projects":
		h.serveProjects(w, r)
	case "sessions":
		h.serveSessions(w, r)
	case "send":
		h.serveSend(w, r, cred)
	case "stop":
		h.serveStop(w, r, cred)
	case "answer-permission":
		h.serveAnswerPermission(w, r)
	case "stream":
		h.serveStream(w, r)
	case "wait":
		h.serveWait(w, r, cred)
	case "tail":
		h.serveTail(w, r, cred)
	case "conversations":
		h.serveConversations(w, r, cred)
	case "conversation":
		h.serveConversation(w, r, cred)
	case "messages":
		h.serveMessages(w, r, cred)
	case "pending":
		h.servePending(w, r, cred)
	case "answer":
		h.serveAnswer(w, r, cred)
	case "git-credential":
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveGitCredential(w, r)
	default:
		writeErr(w, http.StatusNotFound, "unknown control endpoint")
	}
}

type agentDTO struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	SystemBadge  string `json:"systemBadge,omitempty"`
	DepartmentID int64  `json:"departmentId,omitempty"`
}

func (h *ctlHandler) serveAgents(w http.ResponseWriter, r *http.Request, cred credential) {
	if cred.ext {
		if err := h.ext.gate.AllowResourceList(cred.subject, extidentity.ResourceAgents); err != nil {
			writeExtErr(w, err)
			return
		}
	}
	if h.agents == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	list, err := h.agents.List(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var allowed map[string]bool
	if cred.ext {
		allowed = h.allowedAgentSyncIDs(cred.subject)
	}
	out := make([]agentDTO, 0, len(list))
	for _, a := range list {
		if a == nil {
			continue
		}
		if cred.ext && !allowed[a.SyncID] {
			continue
		}
		out = append(out, agentDTO{
			ID:           a.ID,
			Name:         a.Name,
			Description:  a.Description,
			SystemBadge:  a.SystemBadge,
			DepartmentID: a.DepartmentID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (h *ctlHandler) serveProjects(w http.ResponseWriter, r *http.Request) {
	if h.projects == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	list, err := h.projects.List(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []ProjectInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": list})
}

type sendRequest struct {
	// ConversationID 非空 = 继续这条会话(不建新会话);空 = 按 agent/agentId 建新会话。
	ConversationID string      `json:"conversationId"`
	Agent          string      `json:"agent"`            // 目标 agent 名称(与 agentId 二选一;纯数字时也按 id 找)
	AgentID        int64       `json:"agentId"`          // 目标 agent id(优先于 agent 名称)
	ProjectID      int64       `json:"projectId"`        // 可选：0 = 自由会话
	Title          string      `json:"title,omitempty"`  // 新会话标题;空 = "ctl: <agent>"
	Text           string      `json:"text"`             // 任务内容
	Images         []sendImage `json:"images,omitempty"` // 附件图片(name + data URL)
	// Steer=true:会话正在跑时把 Text 插进当前这一轮;不在跑时按普通继续处理。
	Steer bool `json:"steer,omitempty"`
	// Wait=true 阻塞到会话空闲、进入等待输入或 TimeoutMs 到期(0 = 不超时),同 /wait。
	Wait      bool  `json:"wait"`
	TimeoutMs int64 `json:"timeoutMs,omitempty"`
	Isolated  bool  `json:"isolated"` // true = 一次性隔离会话(不进侧栏)；默认普通可见会话
	// 本会话设置的覆盖(自下一轮起生效);空串 = 不覆盖。
	Model          string `json:"model,omitempty"`
	CLIModel       string `json:"cliModel,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permissionMode,omitempty"`
	// 新会话在哪跑(都不给 = 按派发规则选设备、用成员生效的引擎配置):Device 是设备名或
	// 指纹(本机也算一台,「本机」「local」都认),Engine 是本会话换用的引擎配置的名字或 id。
	Device string `json:"device,omitempty"`
	Engine string `json:"engine,omitempty"`
	// As 是插件专用身份必须声明的外部账号标识（应用不得传）。
	As string `json:"as,omitempty"`
}

func (r sendRequest) continuing() bool { return strings.TrimSpace(r.ConversationID) != "" }

func (r sendRequest) overrides() chat_svc.CtlOverrides {
	return chat_svc.CtlOverrides{
		Model: strings.TrimSpace(r.Model), CLIModel: strings.TrimSpace(r.CLIModel),
		Effort: strings.TrimSpace(r.Effort), PermissionMode: strings.TrimSpace(r.PermissionMode),
	}
}

// sendImage 是控制 API 收下的图片附件形状,与 chat_svc.SendImage 同形但刻意不复用
// 那个类型:两个包的 JSON 契约各自独立,避免 ctl 的 wire 形状被 chat 域内部类型绑架。
type sendImage struct {
	Name    string `json:"name,omitempty"`
	DataURL string `json:"dataUrl"`
}

// sendDTO 是 /ctl/v1/send 的响应。不等待时 Status 恒为 running;等待时与 /wait 同形。
type sendDTO struct {
	ConversationID     string `json:"conversationId"`
	Agent              string `json:"agent,omitempty"`
	Device             string `json:"device,omitempty"` // 这一轮所在设备的展示名,见 chat_svc.CtlConversation.Device
	AssistantMessageID int64  `json:"assistantMessageId,omitempty"`
	Stream             string `json:"stream,omitempty"`
	Steered            bool   `json:"steered,omitempty"`
	QueuedID           string `json:"queuedId,omitempty"`
	outcomeDTO
	Done bool `json:"done"`
}

// serveSend 派发一次任务:新建会话,或按 conversationId 继续一条会话。cred 决定会话级
// token 的「不能向自己所在的会话发送」,以及要不要把子会话升级成调用方转录里的子代理卡
// (见 watchSubagentCard)。
func (h *ctlHandler) serveSend(w http.ResponseWriter, r *http.Request, cred credential) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "send requires POST")
		return
	}
	if h.agents == nil || h.chat == nil || h.conversations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	var req sendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, "text is required")
		return
	}
	if req.continuing() && (req.Agent != "" || req.AgentID > 0 || req.ProjectID > 0 || req.Isolated || req.Title != "" ||
		req.Device != "" || req.Engine != "") {
		writeErr(w, http.StatusBadRequest, "a session (conversationId) cannot be combined with agent, project, isolated, title, device or engine")
		return
	}
	if req.Steer && len(req.Images) > 0 {
		writeErr(w, http.StatusBadRequest, "--steer cannot carry images")
		return
	}
	if cred.ext {
		if err := h.ext.gate.CheckSendOptions(cred.subject, extidentity.SendOptions{
			Isolated: req.Isolated, ProjectID: req.ProjectID, Engine: req.Engine,
			Model: req.Model, CLIModel: req.CLIModel, Effort: req.Effort,
		}); err != nil {
			writeExtErr(w, err)
			return
		}
		// 插件回复运行中的会话时按规格自动排队，不要求插件显式传 --steer。
		if cred.subject.Kind == extidentity.KindPlugin && req.continuing() && len(req.Images) == 0 {
			req.Steer = true
		}
	}
	ctx := r.Context()
	overrides := req.overrides()

	if req.continuing() {
		if cred.ext {
			if err := h.ext.gate.CheckContinue(cred.subject, strings.TrimSpace(req.ConversationID), req.As, req.PermissionMode); err != nil {
				writeExtErr(w, err)
				return
			}
		}
		c, ok := h.lookupConversation(w, r, req.ConversationID)
		if !ok {
			return
		}
		if cred.session && c.SessionID == cred.ref.SessionID {
			writeErr(w, http.StatusBadRequest, "cannot send to your own session")
			return
		}
		if err := h.conversations.CheckCtlOverrides(ctx, 0, 0, c.SessionID, overrides); err != nil {
			writeOverrideErr(w, err)
			return
		}
		if isActive(c.Status) && !req.Steer {
			writeErr(w, http.StatusConflict, errSessionRunning)
			return
		}
		// 覆盖对之后的轮次生效:插话也先写上,下一轮(含插话补发的那一轮)就用新设置。
		if err := h.conversations.ApplyCtlOverrides(ctx, c.SessionID, overrides); err != nil {
			writeOverrideErr(w, err)
			return
		}
		if isActive(c.Status) && h.steer(w, r, cred, req, c) {
			return
		}
		// 不在跑,或插话没排上(这一轮恰好收口了):按普通继续处理。
		h.dispatch(w, r, cred, req, c, nil)
		return
	}
	if cred.ext {
		if err := h.ext.gate.ValidateCreateInputs(cred.subject, req.As, req.PermissionMode, req.Device); err != nil {
			writeExtErr(w, err)
			return
		}
		if err := h.ensureExtAppAccess(ctx, cred.subject); err != nil {
			writeExtErr(w, err)
			return
		}
	}
	a, err := h.resolveAgent(r, req.Agent, req.AgentID)
	if err != nil {
		if cred.ext {
			writeErrCode(w, http.StatusNotFound, "not_found", err.Error())
		} else {
			writeErr(w, http.StatusNotFound, err.Error())
		}
		return
	}
	var releaseSlot func()
	if cred.ext {
		if err := h.ext.gate.CheckCreate(cred.subject, a.SyncID, req.As, req.PermissionMode, req.Device); err != nil {
			writeExtErr(w, err)
			return
		}
		release, err := h.ext.gate.Policy().Reserve(cred.subject)
		if err != nil {
			writeExtErr(w, err)
			return
		}
		releaseSlot = release
		defer releaseSlot()
	}
	engineID, ok := h.resolveDispatchEngine(w, r, req)
	if !ok {
		return
	}
	// 新会话的派发(方案 → 覆盖 → 建会话 → 钉住 → 起轮)与自动化共用一份实现;这里只补控制
	// API 自己的两件事:派发关系 / 子代理卡必须在起轮之前登记,以及按 --wait 等结果。
	// 卡片的释放由 follow 的 defer 负责(起轮失败时也走它),所以 BeforeSend 不再另外交一份。
	follow := &turnFollow{cancelObserve: func() {}}
	started, err := chat_svc.StartDispatchedSession(ctx, h.conversations, h.chat, &chat_svc.DispatchedSessionRequest{
		Purpose: newSessionPurpose(req), AgentID: a.ID, AgentName: a.Name, ProjectID: req.ProjectID,
		EngineProfileID: engineID, Device: devicefp.Carrier(strings.TrimSpace(req.Device)),
		Title: newSessionTitle(cred, req, a.Name), Text: req.Text, Images: toSendImages(req.Images),
		Origin: h.extOrigin(ctx, cred, req.As), EventOrigin: h.extEventOrigin(cred, req.As),
		Overrides: overrides, Isolated: req.Isolated,
		AfterCreate: func(ctx context.Context, c *chat_svc.CtlConversation) (func(), error) {
			if cred.ext && h.ext != nil && h.ext.host != nil {
				person := ""
				if cred.subject.Kind == extidentity.KindPlugin {
					person = strings.TrimSpace(req.As)
				}
				if err := h.ext.host.RecordSessionOwner(ctx, c.ConversationID, cred.subject, person); err != nil {
					return nil, fmt.Errorf("record session owner failed: %w", err)
				}
			}
			return h.noteExtPluginTurn(cred, c.ConversationID, req.As), nil
		},
		BeforeSend: func(ctx context.Context, sessionID int64) (bool, func()) {
			// 登记同样先于起轮:只有会话 token 才有派发方,卡片也要攒住子会话第一时间的步骤。
			follow.dispatch = h.beginDispatch(ctx, cred, req, sessionID)
			follow.card, follow.carded = h.watchSubagentCard(ctx, cred, req, sessionID)
			return req.Wait || follow.carded || follow.dispatch.recorded(), nil
		},
	})
	if err != nil {
		follow.close()
		h.writeDispatchErr(w, r, err, follow.dispatch)
		return
	}
	follow.turn, follow.cancelObserve, follow.release = started.Turn, started.CancelObserve, started.Release
	defer follow.close()
	dispatch := follow.dispatch
	dispatch.started(ctx)
	if releaseSlot != nil {
		releaseSlot()
	}
	logger.Ctx(ctx).Info("ctl_svc.serveSend: dispatched",
		zap.Int64("agentId", a.ID),
		zap.Int64("sessionId", started.SessionID),
		zap.Bool("continue", false),
		zap.Bool("wait", req.Wait))
	h.afterTurnStarted(w, r, cred, req, started.Conversation, started.Send, follow)
}

// resolveDispatchEngine 解析 --engine(名字或 id)。不存在的引擎配置是用法错误(422,列出可选的)。
func (h *ctlHandler) resolveDispatchEngine(w http.ResponseWriter, r *http.Request, req sendRequest) (int64, bool) {
	ref := strings.TrimSpace(req.Engine)
	if ref == "" {
		return 0, true
	}
	engine, err := h.conversations.ResolveCtlEngine(r.Context(), ref)
	var notFound *chat_svc.CtlEngineNotFoundError
	switch {
	case errors.As(err, &notFound):
		writeErr(w, http.StatusUnprocessableEntity, notFound.Error())
		return 0, false
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "resolve the engine failed: "+err.Error())
		return 0, false
	}
	return engine.ID, true
}

// newSessionPurpose 是新会话的用途:--isolated 是一次性隔离子会话,其余是普通对话会话。
func newSessionPurpose(req sendRequest) chat_svc.SessionPurpose {
	if req.Isolated {
		return chat_svc.SessionPurposeSubagentCall
	}
	return chat_svc.SessionPurposeUserChat
}

// newSessionTitle 是新会话的标题;没给时外部应用/插件按首行文本起名,其余按 agent 起名。
func newSessionTitle(cred credential, req sendRequest, agentName string) string {
	if title := strings.TrimSpace(req.Title); title != "" {
		return title
	}
	if cred.ext {
		return extSessionTitle(req.Text, agentName)
	}
	return "ctl: " + agentName
}

// createConversation 建一条会话并带回它的对话身份(ACP session/new 用;它不派发,也不钉设备)。
func (h *ctlHandler) createConversation(
	w http.ResponseWriter, r *http.Request, cred credential, req sendRequest, a agentResolved, engineProfileID int64,
) (*chat_svc.CtlConversation, bool) {
	ensured, err := h.chat.EnsureSession(r.Context(), &chat_svc.EnsureSessionRequest{
		Purpose: newSessionPurpose(req), AgentID: a.ID, ProjectID: req.ProjectID,
		Title: newSessionTitle(cred, req, a.Name), EngineProfileID: engineProfileID,
	})
	if err != nil || ensured == nil || ensured.SessionID <= 0 {
		writeErr(w, http.StatusInternalServerError, "create session failed")
		return nil, false
	}
	c, err := h.conversations.DescribeCtlConversation(r.Context(), ensured.SessionID)
	if err != nil || c == nil {
		writeErr(w, http.StatusInternalServerError, "read created session failed")
		return nil, false
	}
	c.AgentName = a.Name
	return c, true
}

// writeDispatchErr 把新会话派发的失败翻成控制 API 的状态码与文案:引擎配置 / 设备不对是用法
// 错误(422),派发规则拒绝是 409,起轮撞上在跑的轮次是 409,其余 500。
func (h *ctlHandler) writeDispatchErr(w http.ResponseWriter, r *http.Request, err error, dispatch dispatchHandle) {
	var (
		nowhere  *chat_svc.CtlNowhereToRunError
		notElig  *chat_svc.CtlDeviceNotEligibleError
		unknown  *chat_svc.CtlDeviceUnknownError
		usage    *ctlaccount.UsageError
		override *chat_svc.CtlOverrideError
		step     *chat_svc.CtlDispatchError
	)
	stepName := chat_svc.CtlDispatchStep("")
	if errors.As(err, &step) {
		stepName = step.Step
	}
	switch {
	case errors.As(err, &nowhere), errors.As(err, &notElig):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.As(err, &unknown), errors.As(err, &usage):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.As(err, &override):
		writeErr(w, http.StatusUnprocessableEntity, override.Error())
	case stepName == chat_svc.CtlDispatchStepPlan:
		writeErr(w, http.StatusInternalServerError, "plan the dispatch failed: "+err.Error())
	case stepName == chat_svc.CtlDispatchStepCreateSession:
		writeErr(w, http.StatusInternalServerError, "create session failed")
	case stepName == chat_svc.CtlDispatchStepReadSession:
		writeErr(w, http.StatusInternalServerError, "read created session failed")
	case stepName == chat_svc.CtlDispatchStepPin:
		writeErr(w, http.StatusInternalServerError, "pin the dispatched device failed: "+err.Error())
	case stepName == chat_svc.CtlDispatchStepOverrides:
		writeOverrideErr(w, err)
	case stepName == chat_svc.CtlDispatchStepStartTurn:
		dispatch.finish(r.Context(), chat_svc.DispatchOutcome{Status: chat_svc.CtlSendFailed})
		if isSessionRunningErr(err) {
			writeErr(w, http.StatusConflict, errSessionRunning)
			return
		}
		writeErr(w, http.StatusInternalServerError, "start turn failed: "+err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

// steer 把插话排进正在跑的这一轮并写响应;这一轮恰好已收口时什么都不写、交回 false,
// 由调用方按普通继续处理。
func (h *ctlHandler) steer(w http.ResponseWriter, r *http.Request, cred credential, req sendRequest, c *chat_svc.CtlConversation) bool {
	var queuedID string
	var err error
	undoTurn := h.noteExtPluginTurn(cred, c.ConversationID, req.As)
	if cred.ext {
		queuedID, err = h.conversations.SteerCtlConversation(r.Context(), c.SessionID, req.Text, chat_svc.CtlSteerOrigin{
			Display: h.extOrigin(r.Context(), cred, req.As),
			Event:   h.extEventOrigin(cred, req.As),
		})
	} else {
		queuedID, err = h.conversations.SteerCtlConversation(r.Context(), c.SessionID, req.Text)
	}
	if err != nil {
		undoTurn()
		if hasErrCode(err, code.ChatSteerNoActive) {
			return false
		}
		writeErr(w, http.StatusInternalServerError, "steer failed: "+err.Error())
		return true
	}
	logger.Ctx(r.Context()).Info("ctl_svc.serveSend: steered",
		zap.Int64("sessionId", c.SessionID), zap.String("queuedId", queuedID))
	out := sendDTO{
		ConversationID: c.ConversationID, Agent: c.AgentName, Device: c.Device,
		Steered: true, QueuedID: queuedID, outcomeDTO: outcomeDTO{Status: string(chat_svc.CtlStatusRunning)},
	}
	if req.Wait {
		res, err := h.awaitConversation(r.Context(), c.SessionID, millis(req.TimeoutMs), nil)
		if err != nil {
			writeAwaitErr(w, err)
			return true
		}
		out.outcomeDTO, out.Done = res.dto, res.settled()
	}
	writeJSON(w, http.StatusOK, out)
	return true
}

// afterFirstTurn 让响应报出这一轮真正所在的设备:派发前读到的会话还没钉住时,起轮已经把它钉住,
// 重读一次。重读失败不影响已经起来的这一轮,仍报原来那份(最多写成「还没定」,不会写成本机)。
func (h *ctlHandler) afterFirstTurn(ctx context.Context, target *chat_svc.CtlConversation) *chat_svc.CtlConversation {
	if target.Pinned {
		return target
	}
	fresh, err := h.conversations.DescribeCtlConversation(ctx, target.SessionID)
	if err != nil || fresh == nil {
		logger.Ctx(ctx).Warn("ctl_svc.serveSend: reread after the first turn failed",
			zap.Int64("sessionId", target.SessionID), zap.Error(err))
		return target
	}
	fresh.AgentName = target.AgentName
	return fresh
}

// turnFollow 是一次 send 之后跟着这一轮的那些句柄:子代理卡、派发行、终态订阅,以及 BeforeSend
// 交回的收尾函数。它们默认由调用方的 defer 释放;移交给后台 goroutine 的那一份由它自己释放,
// 各自记着是否已移交。
//
// 新会话路径的这些句柄在起轮之前就登记好了(见 StartDispatchedSession 的 BeforeSend),
// 继续一条会话的路径在 dispatch 里现场登记,收尾逻辑同一份。
type turnFollow struct {
	card          chat_svc.CtlSendWatch
	carded        bool
	dispatch      dispatchHandle
	turn          <-chan chat_svc.TurnResult
	cancelObserve func()
	release       func()
	// cardDetached / observeDetached 表示已移交后台 goroutine。
	cardDetached, observeDetached bool
}

// close 释放还没移交的那几份。
func (f *turnFollow) close() {
	if !f.cardDetached {
		if f.card != nil {
			f.card.Close()
		}
		if f.release != nil {
			f.release()
		}
	}
	if !f.observeDetached {
		f.cancelObserve()
	}
}

// dispatch 在 target 上起一轮,按 req.Wait 立即返回或等到结果(继续一条已有会话的路径)。
// onStarted 若非 nil，在 Send 起轮成功（已计入运行态）后立即调用一次（用于释放并发预留名额，避免 --wait 期间双计）。
func (h *ctlHandler) dispatch(w http.ResponseWriter, r *http.Request, cred credential, req sendRequest, target *chat_svc.CtlConversation, onStarted func()) {
	sessionID := target.SessionID
	// 派发关系:登记同样先于起轮;只有会话 token 才有派发方。
	dispatch := h.beginDispatch(r.Context(), cred, req, sessionID)

	// 子代理卡:登记同样必须在 Send 之前(子会话起轮第一时间的步骤要攒住)。带不带 --wait
	// 都登记:异步 send 的卡片跟着子轮收尾。
	card, carded := h.watchSubagentCard(r.Context(), cred, req, sessionID)
	// --wait 要等结果,要登记派发的、有卡片的异步 send 也要知道这一轮何时收尾:订阅必须在
	// Send 之前(快 turn 的回执会丢)。
	followDetached := !req.Wait && (carded || dispatch.recorded())
	follow := &turnFollow{card: card, carded: carded, dispatch: dispatch, cancelObserve: func() {}}
	if req.Wait || followDetached {
		follow.turn, follow.cancelObserve = h.chat.ObserveTurn(sessionID)
	}
	defer follow.close()

	agentID := int64(0)
	if !req.continuing() {
		agentID = target.AgentID
	}
	undoTurn := h.noteExtPluginTurn(cred, target.ConversationID, req.As)
	sendResp, err := h.chat.Send(r.Context(), &chat_svc.SendRequest{
		SessionID:             sessionID,
		AgentID:               agentID,
		Text:                  req.Text,
		Images:                toSendImages(req.Images),
		Origin:                h.extOrigin(r.Context(), cred, req.As),
		EventOrigin:           h.extEventOrigin(cred, req.As),
		EmitTurnStartedBypass: req.Isolated, // 隔离会话不需要前端正常轮起始事件；可见会话要
	})
	if err != nil {
		undoTurn()
		if isSessionRunningErr(err) {
			if req.Steer && req.continuing() && h.steer(w, r, cred, req, target) {
				return
			}
			dispatch.finish(r.Context(), chat_svc.DispatchOutcome{Status: chat_svc.CtlSendFailed})
			writeErr(w, http.StatusConflict, errSessionRunning)
			return
		}
		dispatch.finish(r.Context(), chat_svc.DispatchOutcome{Status: chat_svc.CtlSendFailed})
		writeErr(w, http.StatusInternalServerError, "start turn failed: "+err.Error())
		return
	}
	dispatch.started(r.Context())
	if onStarted != nil {
		onStarted()
	}
	target = h.afterFirstTurn(r.Context(), target)
	logger.Ctx(r.Context()).Info("ctl_svc.serveSend: dispatched",
		zap.Int64("agentId", target.AgentID),
		zap.Int64("sessionId", sessionID),
		zap.Bool("continue", req.continuing()),
		zap.Bool("wait", req.Wait))
	h.afterTurnStarted(w, r, cred, req, target, sendResp, follow)
}

// afterTurnStarted 是一轮已经起来之后的收尾:写响应、绑定子代理卡,等结果(--wait)或把派发行
// 与卡片交给后台跟着这一轮收口。新会话与继续一条会话两条路径共用这一份。
func (h *ctlHandler) afterTurnStarted(
	w http.ResponseWriter, r *http.Request, cred credential, req sendRequest,
	target *chat_svc.CtlConversation, sendResp *chat_svc.SendResponse, follow *turnFollow,
) {
	sessionID := target.SessionID
	out := sendDTO{
		ConversationID: target.ConversationID, Agent: target.AgentName, Device: target.Device,
		AssistantMessageID: sendResp.AssistantMessageID, Stream: sendResp.Stream,
		outcomeDTO: outcomeDTO{Status: string(chat_svc.CtlStatusRunning)},
	}

	// 绑定以起轮成功为准(spec「Binding」规则 4)。不绑定时句柄的后续操作都是空操作。
	// 异步 send 也在写响应之前判定:shell 调用拿到结果时,已绑上的那条已经是子代理卡;
	// 父轮里还没有那条调用时绑定保持待定,不等它(Bind 不阻塞响应)。
	follow.card.Bind(r.Context(), chat_svc.CtlSendBindRequest{
		CallerSessionID: cred.ref.SessionID,
		AgentName:       target.AgentName,
		AgentID:         req.AgentID,
		Task:            req.Text,
		Isolated:        req.Isolated,
		Async:           !req.Wait,
		HostToolCallID:  r.Header.Get(HostBindToolCallHeader),
		HostBackground:  r.Header.Get(HostBindBackgroundHeader) == "true",
	})

	if !req.Wait {
		switch {
		case follow.carded:
			// 卡片与派发行跟着子轮收口:同一个后台收尾,派发行只落一次终态。
			follow.cardDetached, follow.observeDetached = true, true
			go h.finishCardLater(context.WithoutCancel(r.Context()), follow.card, follow.dispatch, follow.turn, follow.cancelObserve, sessionID)
		case follow.dispatch.recorded():
			// 响应不等收尾:后台盯着这一轮,收尾时把派发行落成终态。
			follow.observeDetached = true
			go follow.dispatch.track(context.WithoutCancel(r.Context()), follow.turn, follow.cancelObserve)
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	res, err := h.awaitConversation(r.Context(), sessionID, millis(req.TimeoutMs), follow.turn)
	if err != nil {
		if r.Context().Err() != nil {
			// CLI 断开/取消 → 中止该轮，不留悬空 turn（用 Background：请求 ctx 已取消）。
			_, _ = h.chat.Stop(context.Background(), &chat_svc.StopRequest{SessionID: sessionID})
			follow.dispatch.finish(context.WithoutCancel(r.Context()), chat_svc.DispatchOutcome{Status: chat_svc.CtlSendCanceled})
			follow.card.Finish(context.WithoutCancel(r.Context()), chat_svc.CtlSendOutcome{Status: chat_svc.CtlSendCanceled})
		} else {
			follow.dispatch.finish(r.Context(), chat_svc.DispatchOutcome{Status: chat_svc.CtlSendFailed})
		}
		writeAwaitErr(w, err)
		return
	}
	if res.settled() {
		// 派发行与卡片的终态一律在写响应之前落定:前台 shell 调用拿到结果时,两者都已收尾。
		outcome := res.cardOutcome()
		follow.dispatch.finish(r.Context(), chat_svc.DispatchOutcome{Status: outcome.Status, ReplyMessageID: outcome.AssistantMessageID})
		follow.card.Finish(r.Context(), outcome)
	} else {
		// 等待输入或超时返回时这一轮还在跑:派发行与卡片跟着它直到真正收口。
		follow.cardDetached, follow.observeDetached = true, true
		go h.finishCardLater(context.WithoutCancel(r.Context()), follow.card, follow.dispatch, follow.turn, follow.cancelObserve, sessionID)
	}
	out.outcomeDTO, out.Done = res.dto, res.settled()
	if res.assistantMessageID > 0 {
		out.AssistantMessageID = res.assistantMessageID
	}
	writeJSON(w, http.StatusOK, out)
}

// finishCardLater 在 send 提前返回(--wait 等到等待输入或超时;异步 send 回完响应)之后,
// 等子会话这一轮真正收口再把子代理卡与派发行落成终态 —— 一次 send 只有一个跟这一轮的人,
// 派发行与卡片不会各收尾一遍。
// ctx 不随请求结束而取消:响应已经写出,卡片还要跟着这一轮。
func (h *ctlHandler) finishCardLater(
	ctx context.Context, card chat_svc.CtlSendWatch, dispatch dispatchHandle,
	turnCh <-chan chat_svc.TurnResult, cancel func(), sessionID int64,
) {
	defer cancel()
	defer card.Close()
	timer := time.NewTimer(detachedCardMaxWait)
	defer timer.Stop()
	select {
	case res := <-turnCh:
		dispatch.finish(ctx, chat_svc.DispatchOutcomeOfTurn(res))
		text, _ := h.chat.FinalAssistantText(ctx, res.AssistantMessageID)
		status := chat_svc.CtlSendCompleted
		switch {
		case res.Err != nil:
			status, text = chat_svc.CtlSendFailed, res.Err.Error()
		case res.Aborted:
			status = chat_svc.CtlSendCanceled
		}
		card.Finish(ctx, chat_svc.CtlSendOutcome{Status: status, FinalText: text, AssistantMessageID: res.AssistantMessageID})
	case <-timer.C:
		logger.Ctx(ctx).Info("ctl_svc.finishCardLater: gave up waiting for the turn",
			zap.Int64("sessionId", sessionID))
	}
}

// detachedCardMaxWait 是提前返回之后子代理卡最多跟一轮多久;过了就收成已取消。
const detachedCardMaxWait = 24 * time.Hour

// resolveAgent 优先按 id，否则按名称(名称是纯数字且没有同名 agent 时按 id)，再按 SyncID 匹配;
// 找不到返回错误(供上层转 404)。
func (h *ctlHandler) resolveAgent(r *http.Request, agentName string, agentID int64) (agentResolved, error) {
	if agentID > 0 {
		a, err := h.agents.Find(r.Context(), agentID)
		if err != nil || a == nil {
			return agentResolved{}, errAgentNotFound(agentName, agentID)
		}
		return agentResolved{ID: a.ID, Name: a.Name, SyncID: a.SyncID}, nil
	}
	name := strings.TrimSpace(agentName)
	if name == "" {
		return agentResolved{}, errAgentNotFound(agentName, agentID)
	}
	a, err := h.agents.FindByName(r.Context(), name)
	if err == nil && a != nil {
		return agentResolved{ID: a.ID, Name: a.Name, SyncID: a.SyncID}, nil
	}
	if id, perr := strconv.ParseInt(name, 10, 64); perr == nil && id > 0 {
		if a, err := h.agents.Find(r.Context(), id); err == nil && a != nil {
			return agentResolved{ID: a.ID, Name: a.Name, SyncID: a.SyncID}, nil
		}
	}
	if list, lerr := h.agents.List(r.Context()); lerr == nil {
		for _, item := range list {
			if item != nil && item.SyncID != "" && item.SyncID == name {
				return agentResolved{ID: item.ID, Name: item.Name, SyncID: item.SyncID}, nil
			}
		}
	}
	return agentResolved{}, errAgentNotFound(agentName, agentID)
}

type agentResolved struct {
	ID     int64
	Name   string
	SyncID string
}

// toSendImages 把控制 API 的图片 DTO 映射到 chat_svc 的 SendImage(同形,显式转换)。
func toSendImages(images []sendImage) []chat_svc.SendImage {
	if len(images) == 0 {
		return nil
	}
	out := make([]chat_svc.SendImage, 0, len(images))
	for _, img := range images {
		out = append(out, chat_svc.SendImage{Name: img.Name, DataURL: img.DataURL})
	}
	return out
}

// ---- sessions ----

// sessionsRequest 是「新建一个 Agentre 会话」的入参(ACP session/new 的落脚点)。
type sessionsRequest struct {
	Agent     string `json:"agent"`
	AgentID   int64  `json:"agentId"`
	ProjectID int64  `json:"projectId"`
}

func (h *ctlHandler) serveSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "sessions requires POST")
		return
	}
	if h.agents == nil || h.chat == nil || h.conversations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	var req sessionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	a, err := h.resolveAgent(r, req.Agent, req.AgentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	c, ok := h.createConversation(w, r, credential{}, sendRequest{ProjectID: req.ProjectID}, a, 0)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversationId": c.ConversationID})
}

// ---- stop ----

type stopRequest struct {
	ConversationID string `json:"conversationId"`
	As             string `json:"as,omitempty"`
}

// stopDTO:Running=false 表示会话本就没在跑(什么都没做);DroppedSteers 是没有送到的插话条数,
// 它们留在会话的「未发送」里。
type stopDTO struct {
	Stopped       bool `json:"stopped"`
	Running       bool `json:"running"`
	DroppedSteers int  `json:"droppedSteers"`
}

func (h *ctlHandler) serveStop(w http.ResponseWriter, r *http.Request, cred credential) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "stop requires POST")
		return
	}
	if h.chat == nil || h.conversations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	var req stopRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if cred.ext {
		if err := h.ext.gate.CheckSession(cred.subject, strings.TrimSpace(req.ConversationID), req.As, extidentity.OpStop); err != nil {
			writeExtErr(w, err)
			return
		}
	}
	c, ok := h.lookupConversation(w, r, req.ConversationID)
	if !ok {
		return
	}
	if !isActive(c.Status) {
		writeJSON(w, http.StatusOK, stopDTO{})
		return
	}
	// 先撤插话再停:撤下来的转成「未发送」。交给了引擎、撤不回来的要等停下之后才知道送到没有;在
	// agentred 上执行的不撤,停下之后由那边报。
	undelivered, err := h.conversations.DiscardCtlSteers(r.Context(), c.SessionID)
	if err != nil {
		logger.Ctx(r.Context()).Warn("ctl_svc.serveStop: discard steers failed",
			zap.Int64("sessionId", c.SessionID), zap.Error(err))
	}
	stopped, err := h.chat.Stop(r.Context(), &chat_svc.StopRequest{SessionID: c.SessionID})
	if err != nil {
		if hasErrCode(err, code.ChatStopNoActive) {
			writeJSON(w, http.StatusOK, stopDTO{DroppedSteers: undelivered(r.Context())})
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	dropped := undelivered(r.Context()) + stopped.Undelivered
	logger.Ctx(r.Context()).Info("ctl_svc.serveStop: stopped",
		zap.Int64("sessionId", c.SessionID), zap.Int("droppedSteers", dropped))
	writeJSON(w, http.StatusOK, stopDTO{Stopped: true, Running: true, DroppedSteers: dropped})
}

// ---- answer-permission ----

// answerPermissionRequest 是 agrctl acp 把 ACP client 的权限决策回灌给目标 agent 的
// 入参。Allow=false 时 AlwaysAllowSession 被忽略(deny 永远单次);DenyReason 非空时
// 作为用户反馈注入目标 agent。
type answerPermissionRequest struct {
	ConversationID     string `json:"conversationId"`
	RequestID          string `json:"requestId"`
	Allow              bool   `json:"allow"`
	AlwaysAllowSession bool   `json:"alwaysAllowSession,omitempty"`
	DenyReason         string `json:"denyReason,omitempty"`
}

func (h *ctlHandler) serveAnswerPermission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "answer-permission requires POST")
		return
	}
	if h.chat == nil || h.conversations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	var req answerPermissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if strings.TrimSpace(req.RequestID) == "" {
		writeErr(w, http.StatusBadRequest, "requestId is required")
		return
	}
	c, ok := h.lookupConversation(w, r, req.ConversationID)
	if !ok {
		return
	}
	if _, err := h.chat.AnswerToolPermission(r.Context(), &chat_svc.AnswerToolPermissionRequest{
		SessionID:          c.SessionID,
		RequestID:          req.RequestID,
		Allow:              req.Allow,
		AlwaysAllowSession: req.AlwaysAllowSession,
		DenyReason:         req.DenyReason,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"answered": true})
}

// ---- stream (SSE) ----

// serveStream 把某会话的流事件逐条以 SSE 推给订阅者(agrctl acp 消费)。
//
// 订阅必须先于响应头:调用方的顺序是「先打开这条流、再发 send」,它把「收到响应头」
// 当作「订阅已生效」。若先写头后订阅,首片会在那个窗口里丢掉。
func (h *ctlHandler) serveStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "stream requires GET")
		return
	}
	if h.chat == nil || h.conversations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	c, ok := h.lookupConversation(w, r, r.URL.Query().Get("conversationId"))
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ch, cancel := h.chat.SubscribeSessionEvents(c.SessionID)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
