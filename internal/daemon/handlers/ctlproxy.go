package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/ctlbind"
	"github.com/agentre-hub/agentre/internal/pkg/tunnelheader"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ctl 代理(规格 2026-09-22 agrctl-resource-management 决策 4「谁拥有会话,请求就交给
// 谁」):agentred 上 CLI 子进程里的 agrctl 打到本机 gateway 的 /ctl/v1/*,这里凭会话级
// token 认出会话,再按归属转发:
//
//   - 桌面端拥有(runtime.run 带来过桌面端的会话 token):读写都经 runtime.mcpProxy 同一条
//     反向隧道转回发起会话的那台桌面端,Authorization 换成桌面端自己签的 token;审批卡
//     出在桌面端的这个会话里。桌面端那一跳用 http.Client 重放,1xx 会被吞掉,所以写请求
//     的 102 等待行由这里先发(session=<桌面会话 id>),最终应答原样透传;
//   - 控制台拥有:读直连 server(设备 Bearer);写先 `?preview=1` 让 server 算变更清单,
//     在本会话里出一张 toolKey=ctl 的审批卡(落进转录 + 实时推出),批准后才提交 server,
//     拒绝 403、4 分钟无人处理 504。OpenClaw 后端绑在这台 agentred 上时,它的 token 由
//     这里写进本机的设备本地凭据,不交 server(见 ctlproxy_localtoken.go)。会话命令(send、
//     会话的读取 / 等待 / 跟随)由这台 agentred 以账号对端身份执行(ctlproxy_console.go)。
//
// 契约与桌面端执行者一致(ctl_svc):请求是 protojson 的 CtlRequest,失败是 {"error": …}。

const (
	ctlResourcesPath = "/ctl/v1/resources"
	ctlSendPath      = "/ctl/v1/send"
	// ctlAutomationRunPath 是 agrctl 的 `run automation`（桌面端 ctl_svc 的 automation-run）。
	ctlAutomationRunPath = "/ctl/v1/automation-run"
	// serverResourcesPath 是 server 执行者的设备 Bearer 接口。send 不经 server:控制台拥有的
	// 会话由这台 agentred 自己以账号对端身份执行(ctlproxy_console.go)。
	serverResourcesPath = "/v1/ctl/resources"
	// serverAutomationRunPath 是 server 执行者的运行接口（与桌面端同一份 JSON 契约）。
	serverAutomationRunPath = "/v1/ctl/automation-run"
	// ctlApprovalPendingHeader 是挂起等审批前那个 102 里的头,与桌面端
	// ctl_svc.ApprovalPendingHeader、agrctl 的 approvalPendingHeader 同值。
	ctlApprovalPendingHeader = "Agentre-Ctl-Approval"
	// ctlBindToolCallHeader / ctlBindBackgroundHeader 把这里绑定的那条 shell 调用(ID 与是否
	// 后台)带给桌面端(spec 2026-10-27「agrctl send 子代理卡」Remote sessions 第 1 条),与桌面端
	// ctl_svc 的同名常量同值。只由本代理写:调用方自带的同名头在转发前一律去掉。
	ctlBindToolCallHeader   = "Agentre-Ctl-Bind-Tool-Call"
	ctlBindBackgroundHeader = "Agentre-Ctl-Bind-Background"
	// ctlMaxBody 是请求正文上限:一次写入只是一份资源文档。
	ctlMaxBody = 1 << 20
	// ctlSendBindWait 是 send 在父轮里还找不到那条 shell 调用时,转发前最多等它出现的
	// 时长(awaitCtlSendBinding);带不带 --wait 都一样。实测 Codex 的 command_execution
	// 比 send 晚约 63ms 开始(运行时验证 V10),2s 留出三十倍的余量盖住本机负载与事件
	// 流转;代价只落在始终匹配不上的 send(命令写法认不出)上,而 --wait 本身要等子会话
	// 跑完整整一轮,多出的至多 2s 不改变用户的体感。命中、有歧义、已绑过的 send 都不等。
	ctlSendBindWait = 2 * time.Second
)

// CtlServerPort 把一次 ctl 请求交给 server 执行者:pathAndQuery 是 server 上的路径
// (可带 ?preview=1),返回 server 的状态码与正文。拿不到可用的账号凭据时返回
// ErrCtlServerUnavailable。
type CtlServerPort interface {
	Post(ctx context.Context, pathAndQuery string, body []byte) (status int, respBody []byte, err error)
	// Get 用同一份设备 Bearer 凭据发只读请求(账号对端读 server 的派发计划与设备列表)。
	Get(ctx context.Context, pathAndQuery string) (status int, respBody []byte, err error)
}

// CtlProxyDeps 是 ctl 代理的依赖。
type CtlProxyDeps struct {
	Sessions *CtlSessions
	// Tunnel 解出发起会话的那条桌面端连接(daemon.tunnelTargetFor);nil = 不在线。
	Tunnel func(peer devicefp.Initiator, conversationID string) NotifierPort
	Server CtlServerPort
	// SendBindWait 是 send 转发前等它那条 shell 调用出现的上限;0 = ctlSendBindWait。
	SendBindWait time.Duration
	// Cards 是父转录里子代理卡的写入口:承载一次已绑定 send 的连接断开时,经它给卡收尾
	// (settleDroppedSend)。nil = 不收尾。
	Cards *SubagentCardInjector
	// Work 是 Daemon 级的后台工作账:控制台拥有的会话派出的 agrctl send 算它还在干活的 AI。
	// 桌面端拥有的会话由桌面端自己算。nil = 不记。
	Work *SessionWork
	// Self 是这台 agentred 的设备指纹:账号对端据它把发往本机的通道留在进程内。
	Self devicefp.Carrier
	// Relay 是控制台拥有的会话里 agrctl 会话命令的账号对端接线(见 CtlRelay)。
	Relay CtlRelay
	// Account 为一次请求造账号对端;nil = 用 Server + Relay 造 ctlaccount.Client(生产)。
	Account func() (CtlAccount, error)
	// Ext 是应用与插件专用身份（agx_…）的验签、策略与宿主端口；nil = 不接受专用身份令牌。
	Ext *CtlExtIdentity
	// Apps 是本机程序应用管理器（*apphost.Manager）；非 nil 时会话内 agent 的 app 资源读写在本机执行。
	Apps CtlAppGateway
}

type ctlProxy struct{ deps CtlProxyDeps }

// NewCtlProxyHandler 返回挂在 daemon gateway /ctl/ 上的 ctl 代理。
func NewCtlProxyHandler(deps CtlProxyDeps) http.Handler {
	if deps.SendBindWait <= 0 {
		deps.SendBindWait = ctlSendBindWait
	}
	return &ctlProxy{deps: deps}
}

func (p *ctlProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if p.deps.Ext != nil && p.deps.Ext.Verifier != nil {
		if sub, ok := p.deps.Ext.Verifier.Verify(token); ok {
			p.serveExt(w, r, sub)
			return
		}
	}
	owner, ok := p.deps.Sessions.resolve(token)
	if !ok {
		writeCtlErr(w, http.StatusUnauthorized, "invalid or unknown session token")
		return
	}
	if !owner.hasDesktop && r.URL.Path == ctlTailPath {
		if r.Method != http.MethodGet {
			writeCtlErr(w, http.StatusMethodNotAllowed, "tail requires GET")
			return
		}
		p.serveConsoleTail(w, r, owner)
		return
	}
	if r.Method != http.MethodPost {
		writeCtlErr(w, http.StatusMethodNotAllowed, "ctl requires POST")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ctlMaxBody))
	if err != nil {
		writeCtlErr(w, http.StatusBadRequest, "read request body failed")
		return
	}
	if r.URL.Path == ctlResourcesPath && p.deps.Apps != nil && isAppResourceRequest(body) {
		p.serveSessionAppResources(w, r, owner, body)
		return
	}
	if owner.hasDesktop {
		p.forwardToDesktop(w, r, owner, body)
		return
	}
	switch r.URL.Path {
	case ctlResourcesPath:
		p.serveConsoleResources(w, r, owner, body)
	case ctlAutomationRunPath:
		p.serveConsoleAutomationRun(w, r, owner, body)
	case ctlSendPath:
		p.serveConsoleSend(w, r, owner, body)
	case ctlGitCredentialPath:
		p.serveConsoleGitCredential(w, r)
	default:
		if isConsoleReadPath(r.URL.Path) {
			p.serveConsoleRead(w, r, owner, r.URL.Path, body)
			return
		}
		// 会话级 token 做不了 answer / stop 这类控制(spec「会话级 token」)。
		writeCtlErr(w, http.StatusForbidden, "not allowed with a session token")
	}
}

// ── 桌面端拥有的会话 ─────────────────────────────────────────────────────────

func (p *ctlProxy) forwardToDesktop(w http.ResponseWriter, r *http.Request, owner ctlSession, body []byte) {
	var n NotifierPort
	if p.deps.Tunnel != nil {
		n = p.deps.Tunnel(owner.peer, owner.conversationID)
	}
	if n == nil {
		logger.Ctx(r.Context()).Warn("handlers.ctlProxy.forwardToDesktop: owning desktop offline",
			zap.String("conversationId", owner.conversationID), zap.String("path", r.URL.Path))
		writeCtlErr(w, http.StatusServiceUnavailable, "the Agentre desktop that owns this session is not connected")
		return
	}
	headers := tunnelheader.Sanitize(r.Header)
	headers["Authorization"] = []string{"Bearer " + owner.desktop.Token}
	delete(headers, ctlBindToolCallHeader)
	delete(headers, ctlBindBackgroundHeader)
	if needsCtlApproval(r.URL.Path, body) {
		announceCtlPending(w, fmt.Sprintf("session=%d", owner.desktop.DesktopSessionID))
	}
	var bound string
	if r.URL.Path == ctlSendPath {
		bound = p.bindSend(r.Context(), owner, body, headers)
	}
	var resp wire.MCPProxyResponse
	err := n.Request(r.Context(), wire.MethodMCPProxy, wire.MCPProxyRequest{
		Path: r.URL.RequestURI(), Method: r.Method, Headers: headers, Body: body,
	}, &resp)
	if bound != "" && (err != nil || (resp.Status != 0 && resp.Status != http.StatusOK)) {
		p.deps.Sessions.unbindCtlSend(owner, bound)
	}
	if bound != "" && err != nil {
		p.settleDroppedSend(r.Context(), owner, bound)
	}
	if err != nil {
		logger.Ctx(r.Context()).Warn("handlers.ctlProxy.forwardToDesktop: tunnel failed",
			zap.String("conversationId", owner.conversationID), zap.String("path", r.URL.Path), zap.Error(err))
		writeCtlErr(w, http.StatusBadGateway, "lost the connection to the Agentre desktop that owns this session")
		return
	}
	for k, vs := range resp.Headers {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	if resp.Status == 0 {
		resp.Status = http.StatusOK
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write(resp.Body)
}

// settleDroppedSend 承载一次已绑定 send 的连接断开了:桌面端那一侧的请求随之取消,子会话被停
// (spec「Remote sessions」断线期间:按「客户端断开即停止子会话」处理),agrctl 以连接失败退出。
// 卡片按注入方的身份收成已取消 —— 桌面端重启 / 崩溃时它手上的收尾重试一起丢了,agentred 是
// 此刻唯一看得见这件事的一方,不收这张前台卡就永远停在运行中(Hard invariant「卡片状态
// 不说谎」)。写入分工照旧(handlers.ApplyAgrctlInfo):后台卡的状态归 CLI,这一帧不动它;
// 已收尾的卡不被取消覆盖;桌面端若随后送达子轮的真实结果,以它为准。卡还没注入时是空操作。
func (p *ctlProxy) settleDroppedSend(ctx context.Context, owner ctlSession, toolCallID string) {
	if p.deps.Cards == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	done := agentruntime.SubagentDone{ToolCallID: toolCallID, Info: agentruntime.SubagentInfo{
		Origin: agentruntime.SubagentOriginAgrctl, Status: "canceled",
	}}
	if _, err := p.deps.Cards.Inject(ctx, owner.peer, owner.conversationID, toolCallID, []agentruntime.Event{done}); err != nil {
		logger.Ctx(ctx).Warn("handlers.ctlProxy.settleDroppedSend: settle the subagent card failed",
			zap.String("conversationId", owner.conversationID), zap.String("toolUseId", toolCallID), zap.Error(err))
		return
	}
	logger.Ctx(ctx).Info("handlers.ctlProxy.settleDroppedSend: the connection carrying the send dropped; subagent card settled as canceled",
		zap.String("conversationId", owner.conversationID), zap.String("toolUseId", toolCallID))
}

// ctlSendBody 是 send 请求(与桌面端 ctl_svc.sendRequest 同形):绑定要看其中几项,控制台
// 拥有的会话据它交给账号对端。
type ctlSendBody struct {
	// ConversationID 非空 = 继续这条会话;空 = 按 agent / agentId 建新会话。
	ConversationID string             `json:"conversationId"`
	Agent          string             `json:"agent"`
	AgentID        int64              `json:"agentId"`
	ProjectID      int64              `json:"projectId"`
	Title          string             `json:"title,omitempty"`
	Text           string             `json:"text"`
	Images         []ctlaccount.Image `json:"images,omitempty"`
	Steer          bool               `json:"steer,omitempty"`
	Wait           bool               `json:"wait"`
	TimeoutMs      int64              `json:"timeoutMs,omitempty"`
	Isolated       bool               `json:"isolated"`
	Model          string             `json:"model,omitempty"`
	CLIModel       string             `json:"cliModel,omitempty"`
	Effort         string             `json:"effort,omitempty"`
	PermissionMode string             `json:"permissionMode,omitempty"`
	Device         string             `json:"device,omitempty"`
	Engine         string             `json:"engine,omitempty"`
	As             string             `json:"as,omitempty"`
}

func (r ctlSendBody) continuing() bool { return strings.TrimSpace(r.ConversationID) != "" }

// bindSend 在转发一次 send 之前,于这条会话当前这一轮里匹配发出它的那条外层 shell 调用
// (spec 2026-10-27「agrctl send 子代理卡」Remote sessions 第 1 条、Design 12:父轮的宿主
// 负责绑定),绑上就把调用 ID 与是否后台写进转给桌面端的请求头,交回被占住的调用 ID。
// 不绑定时交回空串 —— 桌面端照今天的流程执行,父转录不变。
func (p *ctlProxy) bindSend(ctx context.Context, owner ctlSession, body []byte, headers map[string][]string) string {
	var req ctlSendBody
	if err := json.Unmarshal(body, &req); err != nil {
		logCtlNotBound(ctx, "handlers.ctlProxy.forwardToDesktop", owner, "invalid_body") // 桌面端会照样以 400 拒绝它
		return ""
	}
	binding, ok := p.matchSend(ctx, "handlers.ctlProxy.forwardToDesktop", owner, req)
	if !ok {
		return ""
	}
	headers[ctlBindToolCallHeader] = []string{binding.ToolCallID}
	if binding.Background {
		headers[ctlBindBackgroundHeader] = []string{"true"}
	}
	return binding.ToolCallID
}

// matchSend 是两条路径共用的绑定判定:只绑新会话(带不带 --wait 一样,异步 send 的
// binding.Async 让卡片 kind 是 agrctl_async);那条调用还没出现时至多等 SendBindWait
// (见 awaitCtlSendBinding)。不绑定时以 where 为前缀记一条 info 说明原因。
func (p *ctlProxy) matchSend(ctx context.Context, where string, owner ctlSession, req ctlSendBody) (ctlbind.Binding, bool) {
	if req.continuing() {
		logCtlNotBound(ctx, where, owner, ctlSendExistingSession)
		return ctlbind.Binding{}, false
	}
	target := ctlbind.Target{Task: req.Text}
	if req.AgentID > 0 {
		target.AgentID = req.AgentID
	} else {
		target.AgentName = strings.TrimSpace(req.Agent)
	}
	binding, reason := p.deps.Sessions.awaitCtlSendBinding(ctx, owner, target, p.deps.SendBindWait)
	if reason != "" {
		logCtlNotBound(ctx, where, owner, reason)
		return ctlbind.Binding{}, false
	}
	binding.Async = !req.Wait
	logger.Ctx(ctx).Info(where+": subagent card bound",
		zap.String("conversationId", owner.conversationID),
		zap.String("toolCallId", binding.ToolCallID),
		zap.Bool("background", binding.Background),
		zap.Bool("async", binding.Async))
	return binding, true
}

func logCtlNotBound(ctx context.Context, where string, owner ctlSession, reason string) {
	logger.Ctx(ctx).Info(where+": subagent card not bound",
		zap.String("conversationId", owner.conversationID), zap.String("reason", reason))
}

// needsCtlApproval 判断转发前是否先替桌面端报出等待行：要审批的资源写入，以及每一次运行
// （转发时携带的是桌面端自己的会话 token，桌面端会在那条会话里出审批卡）。记忆写入与非破坏性
// 审阅动作免审批，审阅的 merge / close 沿用破坏性写入规则需要审批；读请求不需要。
func needsCtlApproval(path string, body []byte) bool {
	if path == ctlAutomationRunPath {
		return true
	}
	return path == ctlResourcesPath && awaitsCtlApproval(body)
}

// awaitsCtlApproval 判断请求是不是一次要审批的写入(要发等待行)。记忆写入与非破坏性审阅动作
// 在会话里免审批,由桌面端直接执行,不发;审阅的 merge / close 沿用破坏性写入规则,需要审批。
// 解不开的正文交给执行者报错。
func awaitsCtlApproval(body []byte) bool {
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		return false
	}
	if _, destructive := destructiveReviewAction(req.GetReviewAction()); destructive {
		return true
	}
	return req.GetWrite() != nil && req.GetWrite().GetKind() != agentrewire.CtlKind_CTL_KIND_MEMORY
}

func destructiveReviewAction(act *agentrewire.CtlReviewAction) (string, bool) {
	if act == nil {
		return "", false
	}
	switch act.GetAction().(type) {
	case *agentrewire.CtlReviewAction_Merge:
		return "merge", true
	case *agentrewire.CtlReviewAction_Close:
		return "close", true
	default:
		return "", false
	}
}

// ── 控制台拥有的会话 ─────────────────────────────────────────────────────────

func (p *ctlProxy) serveConsoleResources(w http.ResponseWriter, r *http.Request, owner ctlSession, body []byte) {
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if actionName, destructive := destructiveReviewAction(req.GetReviewAction()); destructive {
		if owner.turn == nil {
			writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: no turn is running")
			return
		}
		p.approveConsoleReviewAction(w, r, owner, req.GetReviewAction(), actionName, body)
		return
	}
	write := req.GetWrite()
	if write == nil {
		p.relayConsoleRead(w, r.Context(), owner, body)
		return
	}
	if owner.turn == nil {
		writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: no turn is running")
		return
	}
	p.approveConsoleWrite(w, r, owner, write, body)
}

// approveConsoleReviewAction 对控制台会话里的破坏性审阅动作（merge / close）出审批卡，
// 批准后原样转发给 server。
func (p *ctlProxy) approveConsoleReviewAction(w http.ResponseWriter, r *http.Request, owner ctlSession, act *agentrewire.CtlReviewAction, actionName string, body []byte) {
	after := actionName
	card := &transcriptblocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: uuid.NewString(),
		ToolName:  "ctl_" + actionName + "_review",
		ToolInput: transcriptblocks.CtlApprovalInput{
			Command: fmt.Sprintf("agrctl update review %s --%s", act.GetRef(), actionName),
			Changes: []transcriptblocks.CtlApprovalChange{{
				Op:   "update",
				Kind: "review",
				Name: act.GetRef(),
				Fields: []transcriptblocks.CtlApprovalField{{
					Field: "action",
					After: &after,
				}},
			}},
		}.ToolInput(),
		Status: "pending",
	}
	p.consoleApproval(w, r, owner, serverResourcesPath, body, card,
		func(_ []byte) string { return fmt.Sprintf("已执行 review %s (%s)", act.GetRef(), actionName) })
}

// consoleRunRequest 是运行请求里代理要看的那几项（其余原样交给 server）。
type consoleRunRequest struct {
	AutomationID int64  `json:"automationId"`
	DryRun       bool   `json:"dryRun"`
	Command      string `json:"command"`
}

// serveConsoleAutomationRun:控制台拥有的会话里 `agrctl run automation` 在本轮出审批卡，批准
// 后才把运行请求交给 server 的收件箱接口。卡上的事实（哪条自动化、哪个 Agent、哪台设备、
// 哪个引擎配置）只能来自 server 自己的答案：运行请求里只有 id 与调用方写的一行字。试运行
// 只能在执行设备上，agentred 从不做执行设备，所以在任何读之前就以可改的请求错误拒绝
// （agrctl 据此以用法错误退出并说出原因）。
func (p *ctlProxy) serveConsoleAutomationRun(w http.ResponseWriter, r *http.Request, owner ctlSession, body []byte) {
	var req consoleRunRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AutomationID <= 0 {
		writeCtlErr(w, http.StatusBadRequest, "automationId is required")
		return
	}
	if req.DryRun {
		writeCtlErr(w, http.StatusUnprocessableEntity,
			"a dry run needs the automation's execution device; this session runs on agentred, which cannot run automations")
		return
	}
	if owner.turn == nil {
		writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: no turn is running")
		return
	}
	doc, facts, err := p.consoleRunFacts(r.Context(), req.AutomationID)
	if err != nil {
		p.writeConsoleRunFactsErr(w, r.Context(), owner, req.AutomationID, err)
		return
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		command = fmt.Sprintf("agrctl run automation #%d", req.AutomationID)
	}
	card := &transcriptblocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: uuid.NewString(),
		ToolName:  "ctl_run_automation",
		ToolInput: transcriptblocks.CtlApprovalInput{
			Command: ctldoc.RedactAutomationSecrets(command, doc),
			Changes: []transcriptblocks.CtlApprovalChange{transcriptblocks.AutomationRunCard(doc, false, facts)},
		}.ToolInput(),
		Status: "pending",
	}
	p.consoleApproval(w, r, owner, serverAutomationRunPath, body, card, ctlAutomationRunResultText)
}

// consoleRunFacts 把一张运行卡要的事实从 server 的回答里取全：先按 id 取定义，再按定义里的
// 引用取 Agent 与引擎配置的名字。任何一步失败都不该出卡——卡上的事实不能是猜的，更不能是
// 调用方自己写的。
func (p *ctlProxy) consoleRunFacts(ctx context.Context, automationID int64) (*agentrewire.CtlAutomation, transcriptblocks.AutomationRunFacts, error) {
	resource, err := p.consoleGet(ctx, agentrewire.CtlKind_CTL_KIND_AUTOMATION, automationID)
	if err != nil {
		return nil, transcriptblocks.AutomationRunFacts{}, err
	}
	doc := resource.GetAutomation()
	if doc == nil {
		return nil, transcriptblocks.AutomationRunFacts{}, &ctlServerRefusal{
			status: http.StatusNotFound,
			body:   []byte(fmt.Sprintf(`{"error":"automation #%d not found"}`, automationID)),
		}
	}
	agents, err := p.consoleNames(ctx, agentrewire.CtlKind_CTL_KIND_AGENT)
	if err != nil {
		return nil, transcriptblocks.AutomationRunFacts{}, err
	}
	facts := transcriptblocks.AutomationRunFacts{
		AgentName:       consoleName(agents, doc.GetAgentId()),
		SessionDevice:   doc.GetDeviceName(),
		ExecutionDevice: doc.GetExecutionDeviceName(),
		// agentred 从不做执行设备：这次运行交给 server 的收件箱，再由执行设备跑。
		ExecutionDeviceIsCurrent: false,
	}
	if doc.GetEngineId() != 0 {
		engines, err := p.consoleNames(ctx, agentrewire.CtlKind_CTL_KIND_ENGINE)
		if err != nil {
			return nil, transcriptblocks.AutomationRunFacts{}, err
		}
		facts.EngineName = consoleName(engines, doc.GetEngineId())
	}
	return doc, facts, nil
}

// ctlServerRefusal 是 server 对一次资源读的拒绝：状态码与正文原样交回 agrctl（与读请求的
// 转发同一条规则）。
type ctlServerRefusal struct {
	status int
	body   []byte
}

func (e *ctlServerRefusal) Error() string {
	return fmt.Sprintf("server answered %d", e.status)
}

// writeConsoleRunFactsErr 把取事实的失败交回 agrctl：server 的拒绝原样透出（404 的正文就是
// server 说的那句话），连不上按 503 / 502。
func (p *ctlProxy) writeConsoleRunFactsErr(w http.ResponseWriter, ctx context.Context, owner ctlSession, automationID int64, err error) {
	var refusal *ctlServerRefusal
	if errors.As(err, &refusal) {
		logger.Ctx(ctx).Warn("handlers.ctlProxy.serveConsoleAutomationRun: no card without the server's definition",
			zap.String("conversationId", owner.conversationID),
			zap.Int64("automationId", automationID), zap.Int("status", refusal.status))
		writeCtlRaw(w, refusal.status, refusal.body)
		return
	}
	p.writeServerErr(w, ctx, owner, err)
}

// consoleGet 按 id 取一条资源详情，答案只认 server 的。
func (p *ctlProxy) consoleGet(ctx context.Context, kind agentrewire.CtlKind, id int64) (*agentrewire.CtlResource, error) {
	body, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{Kind: kind, Id: id}},
	})
	if err != nil {
		return nil, err
	}
	var resp agentrewire.CtlResponse
	if err := p.consoleRead(ctx, body, &resp); err != nil {
		return nil, err
	}
	return resp.GetGet().GetResource(), nil
}

// consoleNames 取一类资源的 id → 名字；卡上写名字，不写内部 id。
func (p *ctlProxy) consoleNames(ctx context.Context, kind agentrewire.CtlKind) (map[int64]string, error) {
	body, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{Kind: kind}},
	})
	if err != nil {
		return nil, err
	}
	var resp agentrewire.CtlResponse
	if err := p.consoleRead(ctx, body, &resp); err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(resp.GetList().GetItems()))
	for _, it := range resp.GetList().GetItems() {
		out[ctlResourceID(it)] = ctlResourceName(it)
	}
	return out, nil
}

// consoleRead 发一次只为出卡的资源读：非 200 原样透出，解不开的正文也算失败。
func (p *ctlProxy) consoleRead(ctx context.Context, body []byte, out *agentrewire.CtlResponse) error {
	status, raw, err := p.postServer(ctx, serverResourcesPath, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return &ctlServerRefusal{status: status, body: raw}
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode the server's resources answer: %w", err)
	}
	return nil
}

// consoleName 是引用在卡上的写法：清单里没有就写 #id（与写入卡一致）。
func consoleName(names map[int64]string, id int64) string {
	return cmp.Or(names[id], "#"+strconv.FormatInt(id, 10))
}

// ctlResourceID / ctlResourceName 是列表里一条资源的 id 与名字：出卡只需要 Agent、引擎配置
// 与自动化这三种，其余资源类型在这里没有读者。
func ctlResourceID(r *agentrewire.CtlResource) int64 {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		return d.Agent.GetId()
	case *agentrewire.CtlResource_Engine:
		return d.Engine.GetId()
	case *agentrewire.CtlResource_Automation:
		return d.Automation.GetId()
	}
	return 0
}

func ctlResourceName(r *agentrewire.CtlResource) string {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		return d.Agent.GetName()
	case *agentrewire.CtlResource_Engine:
		return d.Engine.GetName()
	case *agentrewire.CtlResource_Automation:
		return d.Automation.GetName()
	}
	return ""
}

// ctlAutomationRunResultText 是批准并交给 server 之后卡上的结果行：措辞与桌面端执行者共用
// 同一个写法（transcriptblocks.AutomationRunResultText），这里只负责读 server 的应答。
func ctlAutomationRunResultText(raw []byte) string {
	var out struct {
		Outcome      string `json:"outcome"`
		Reason       string `json:"reason"`
		DeviceName   string `json:"deviceName"`
		DeviceOnline bool   `json:"deviceOnline"`
	}
	_ = json.Unmarshal(raw, &out) // 读不懂就当没有结果词：卡上写「已提交运行」
	return transcriptblocks.AutomationRunResultText(out.Outcome, out.Reason, out.DeviceName, out.DeviceOnline)
}

// approveConsoleWrite:预览(server 算变更清单)→ 本会话审批卡 → 批准后提交 server。
func (p *ctlProxy) approveConsoleWrite(w http.ResponseWriter, r *http.Request, owner ctlSession, write *agentrewire.CtlWriteRequest, body []byte) {
	preview, ok := p.previewConsoleWrite(w, r.Context(), owner, body)
	if !ok {
		return
	}
	card := &transcriptblocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: uuid.NewString(),
		ToolName:  "ctl_" + transcriptblocks.CtlOpName(write.GetOp()) + "_" + transcriptblocks.CtlKindNames[write.GetKind()],
		ToolInput: ctlApprovalInput(transcriptblocks.RedactCtlCommand(write), preview.GetChanges()).ToolInput(),
		Status:    "pending",
	}
	p.consoleApproval(w, r, owner, serverResourcesPath, body, card,
		func(raw []byte) string { return ctlResultText(raw, preview) })
}

// consoleApproval 是控制台拥有的会话里一次「先在本轮出审批卡、批准后才交给 server」的动作：
// 资源写入与自动化运行共用这一段——server 路径、卡的内容与批准后卡上的结果行由调用方给。
func (p *ctlProxy) consoleApproval(w http.ResponseWriter, r *http.Request, owner ctlSession, serverPath string, body []byte, card *transcriptblocks.ToolApprovalBlock, resultText func(raw []byte) string) {
	ctx := r.Context()
	requestID := card.RequestID
	ch := p.deps.Sessions.beginWait(owner.conversationID, card, owner.turn.ended())
	sessionID, err := owner.turn.beginApproval(ctx, card)
	if err != nil {
		p.deps.Sessions.endWait(requestID)
		writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: "+err.Error())
		return
	}
	log := logger.Ctx(ctx).With(zap.String("conversationId", owner.conversationID),
		zap.Int64("sessionId", sessionID), zap.String("requestId", requestID),
		zap.String("tool", card.ToolName), zap.String("serverPath", serverPath))
	log.Info("handlers.ctlProxy.consoleApproval: awaiting approval")
	announceCtlPending(w, fmt.Sprintf("session=%d", sessionID))

	dec, answered := p.awaitAnswer(ctx, ch, requestID, owner.turn.ended())
	switch {
	case !answered && isClosed(owner.turn.ended()):
		// 这一轮先收口了:卡已随收口记成 expired,不再提交。
		log.Info("handlers.ctlProxy.consoleApproval: turn ended before an answer")
		writeCtlErr(w, http.StatusConflict, "the turn ended before the approval was answered")
	case !answered && ctx.Err() != nil:
		// agrctl 走了(被杀 / 轮次中止):卡就此作废,请求 ctx 已死,落库用新的。
		owner.turn.resolveApproval(context.WithoutCancel(ctx), requestID, "expired", "", agenttool.Decision{})
		log.Info("handlers.ctlProxy.consoleApproval: caller gone")
	case !dec.Allowed():
		dec.Kind = agenttool.ClampDecision(dec.Kind, nil)
		owner.turn.resolveApproval(ctx, requestID, "denied", "", dec)
		log.Info("handlers.ctlProxy.consoleApproval: rejected")
		writeCtlErr(w, http.StatusForbidden, fmt.Sprintf("rejected in session #%d", sessionID))
	default:
		// ctl 写操作不开放 session/always，非 deny 决议收敛为 once。
		dec.Kind = agenttool.ClampDecision(dec.Kind, nil)
		// 人已经批准了:之后 agrctl 断开也把这次动作做完、把结果落到卡上(ctx 脱离请求的取消)。
		ctx := context.WithoutCancel(ctx)
		status, raw, err := p.postServer(ctx, serverPath, body)
		switch {
		case err != nil:
			owner.turn.resolveApproval(ctx, requestID, "approved", "执行失败："+err.Error(), dec)
			p.writeServerErr(w, ctx, owner, err)
			return
		case status != http.StatusOK:
			owner.turn.resolveApproval(ctx, requestID, "approved", "执行失败："+ctlErrMessage(raw), dec)
			log.Warn("handlers.ctlProxy.consoleApproval: server refused", zap.Int("status", status))
			writeCtlRaw(w, status, raw)
			return
		}
		owner.turn.resolveApproval(ctx, requestID, "approved", resultText(raw), dec)
		log.Info("handlers.ctlProxy.consoleApproval: done")
		writeCtlRaw(w, http.StatusOK, raw)
	}
}

// previewConsoleWrite 取审批卡要展示的变更清单,由 server 预览算。失败时已经写好应答,
// 返回 false。
func (p *ctlProxy) previewConsoleWrite(w http.ResponseWriter, ctx context.Context, owner ctlSession, body []byte) (*agentrewire.CtlWriteResponse, bool) {
	status, raw, err := p.postServer(ctx, serverResourcesPath+"?preview=1", body)
	if err != nil {
		p.writeServerErr(w, ctx, owner, err)
		return nil, false
	}
	if status != http.StatusOK {
		writeCtlRaw(w, status, raw)
		return nil, false
	}
	var resp agentrewire.CtlResponse
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &resp); err != nil || resp.GetWrite() == nil {
		writeCtlErr(w, http.StatusBadGateway, "the Agentre server answered the preview with an unreadable change list")
		return nil, false
	}
	return resp.GetWrite(), true
}

// awaitAnswer 等作答到调用方断开或这一轮收口为止,不设时限。没等到时撤下卡,再收一次:作答可能
// 恰好在撤下之前投进了 channel —— 控制台已经收到「成功」,这一票不能丢。收口的那一轮
// 不在此列:它的卡已经记成 expired,收口之后的作答 AnswerToolApproval 一律不收。
func (p *ctlProxy) awaitAnswer(ctx context.Context, ch <-chan agenttool.Decision, requestID string, ended <-chan struct{}) (dec agenttool.Decision, answered bool) {
	select {
	case dec = <-ch:
		return dec, true
	case <-ctx.Done():
	case <-ended:
		p.deps.Sessions.endWait(requestID)
		return agenttool.Decision{}, false
	}
	p.deps.Sessions.endWait(requestID)
	select {
	case dec = <-ch:
		return dec, true
	default:
		return agenttool.Decision{}, false
	}
}

// relayConsoleRead 把读原样交给 server。
func (p *ctlProxy) relayConsoleRead(w http.ResponseWriter, ctx context.Context, owner ctlSession, body []byte) {
	status, raw, err := p.postServer(ctx, serverResourcesPath, body)
	if err != nil {
		p.writeServerErr(w, ctx, owner, err)
		return
	}
	writeCtlRaw(w, status, raw)
}

func (p *ctlProxy) postServer(ctx context.Context, path string, body []byte) (int, []byte, error) {
	if p.deps.Server == nil {
		return 0, nil, ErrCtlServerUnavailable
	}
	return p.deps.Server.Post(ctx, path, body)
}

func (p *ctlProxy) writeServerErr(w http.ResponseWriter, ctx context.Context, owner ctlSession, err error) {
	logger.Ctx(ctx).Warn("handlers.ctlProxy: server executor unreachable",
		zap.String("conversationId", owner.conversationID), zap.Error(err))
	if isCtlServerUnavailable(err) {
		writeCtlErr(w, http.StatusServiceUnavailable, "this agentred is not signed in to an Agentre account")
		return
	}
	writeCtlErr(w, http.StatusBadGateway, "cannot reach the Agentre server")
}

// ── 审批卡内容 ───────────────────────────────────────────────────────────────

// ctlApprovalInput 把 server 算出的变更清单转成审批卡的 ToolInput(前后值不取自客户端)。
// 级联数量只拿得到 server 的附注,按约定句式还原。
func ctlApprovalInput(command string, changes []*agentrewire.CtlChange) transcriptblocks.CtlApprovalInput {
	in := transcriptblocks.CtlApprovalInput{Command: command}
	for _, c := range changes {
		in.Changes = append(in.Changes, transcriptblocks.NewCtlApprovalChange(c, transcriptblocks.ParseCtlCascadeNote(c.GetNote())))
	}
	return in
}

// ctlResultText 是批准后卡上的结果行。create 的新 id 取自 server 的写入应答;读不出来时
// 退回预览里的那条变更。
func ctlResultText(raw []byte, preview *agentrewire.CtlWriteResponse) string {
	change := firstChange(preview)
	var resp agentrewire.CtlResponse
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &resp); err == nil {
		if c := firstChange(resp.GetWrite()); c != nil {
			change = c
		}
	}
	return transcriptblocks.CtlResultText(change)
}

func firstChange(resp *agentrewire.CtlWriteResponse) *agentrewire.CtlChange {
	if changes := resp.GetChanges(); len(changes) > 0 {
		return changes[0]
	}
	return nil
}

// ── HTTP 小工具 ──────────────────────────────────────────────────────────────

// announceCtlPending 在挂起等审批前先发 102,告诉 agrctl 去哪里批准;最终响应不带这个头。
func announceCtlPending(w http.ResponseWriter, where string) {
	w.Header().Set(ctlApprovalPendingHeader, where)
	w.WriteHeader(http.StatusProcessing)
	w.Header().Del(ctlApprovalPendingHeader)
}

func writeCtlErr(w http.ResponseWriter, status int, msg string) {
	raw, _ := json.Marshal(map[string]string{"error": msg})
	writeCtlRaw(w, status, raw)
}

func writeCtlErrCode(w http.ResponseWriter, status int, code, msg string) {
	payload := map[string]string{"error": msg}
	if code != "" {
		payload["code"] = code
	}
	raw, _ := json.Marshal(payload)
	writeCtlRaw(w, status, raw)
}

func writeCtlRaw(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// ctlErrMessage 从 {"error": "..."} 里取消息,取不到就回原文。
func ctlErrMessage(raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(string(raw))
}
