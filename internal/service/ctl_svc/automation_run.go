package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// automationRunRoute 是「立即运行 / 试运行一条自动化」的控制端点（`agrctl run automation`）。
// 它不是资源读写：一次运行会跑用户的脚本并花掉一次 Agent 调用，所以调用方分流与写操作相同
// （人直接执行、会话里出审批卡、外部调用挂到桌面端弹窗）。卡上的事实（哪条自动化、哪个
// Agent、哪台设备执行、试运行要跑的脚本）由执行者按 id 解析定义后算出，不取调用方的正文。
const automationRunRoute = "automation-run"

// automationRunMaxBody 是运行请求的正文上限：它就是一份很小的 JSON。
const automationRunMaxBody = 64 << 10

// automationRunToolName 是审批卡上的工具名：跑一次自动化。
const automationRunToolName = "ctl_run_automation"

// AutomationRuns 是自动化运行 / 试运行的口（生产实现是 automation_svc）。
type AutomationRuns interface {
	// Run 立即运行一次：本机是执行设备就直接触发，否则交给 server 收件箱（outcome sent）。
	Run(ctx context.Context, automationID int64) (*automation_svc.TriggerResult, error)
	// DryRun 用已保存的定义在执行设备上试运行一次脚本：不写 state / 去重 / 运行记录，不调用 Agent。
	DryRun(ctx context.Context, automationID int64) (*automation_svc.DryRunResult, error)
}

// automationRunRequest 是一次运行请求（与 server 的 /v1/ctl/automation-run 同一份 JSON）。
type automationRunRequest struct {
	AutomationID int64                    `json:"automationId"`
	DryRun       bool                     `json:"dryRun"`
	Caller       string                   `json:"caller"`
	CallerInfo   *automationRunCallerInfo `json:"callerInfo,omitempty"`
	Command      string                   `json:"command"`
}

// automationRunCallerInfo 是外部调用方上报的进程信息，只作桌面弹窗上的提示。字段是普通 JSON 的
// camelCase（与 ctl 契约同义），不是 protojson 那份 snake_case。
type automationRunCallerInfo struct {
	ParentProcess string `json:"parentProcess"`
	Pid           int64  `json:"pid"`
	Cwd           string `json:"cwd"`
}

// approvalCaller 把上报的进程信息搬进审批项；没报就没有这一行。
func (c *automationRunCallerInfo) approvalCaller() *CallerInfo {
	if c == nil {
		return nil
	}
	return &CallerInfo{ParentProcess: c.ParentProcess, Pid: c.Pid, WorkingDir: c.Cwd}
}

// automationRunReply 是一次运行的结果：运行 / 排队 / 已发送的状态，或试运行的完整结果。
// dryRun 在场时这次只是试运行：没有运行记录，也就没有 outcome / status。
type automationRunReply struct {
	Outcome      string                       `json:"outcome,omitempty"`
	RunID        int64                        `json:"runId,omitempty"`
	Status       string                       `json:"status,omitempty"`
	Reason       string                       `json:"reason,omitempty"`
	DeviceName   string                       `json:"deviceName,omitempty"`
	DeviceOnline bool                         `json:"deviceOnline,omitempty"`
	DryRun       *automation_svc.DryRunResult `json:"dryRun,omitempty"`
}

// serveAutomationRun 分流一次运行：与写操作同一套审批规则（spec 2026-12-10「agrctl」：写操作与
// 运行沿用现有审批规则）。
func (h *ctlHandler) serveAutomationRun(w http.ResponseWriter, r *http.Request, cred credential) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "automation-run requires POST")
		return
	}
	if h.resources.Runs == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	var req automationRunRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, automationRunMaxBody))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read request body failed")
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AutomationID <= 0 {
		writeErr(w, http.StatusBadRequest, "automationId is required")
		return
	}
	if h.resources.Automations == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	// 先把目标解析出来再谈审批：卡上的事实必须是执行者自己算出来的，解析不出（或读不到）
	// 就不出卡，调用方拿到的是错误而不是一张写不出事实的卡。
	doc, facts, err := h.resolveAutomationRun(r.Context(), req.AutomationID)
	if err != nil {
		h.writeAutomationRunErr(w, err)
		return
	}
	caller := cred.caller(reportedCtlCaller(req.Caller))
	approval := approvalRequest{
		toolName: automationRunToolName,
		input: blocks.CtlApprovalInput{
			Command: automationRunCommand(req, doc),
			Changes: []blocks.CtlApprovalChange{blocks.AutomationRunCard(doc, req.DryRun, facts)},
		},
		execute: func(ctx context.Context, w http.ResponseWriter) (string, error) {
			return h.runAutomation(ctx, w, req)
		},
	}
	switch caller.Class {
	case CallerHuman:
		_, _ = h.runAutomation(r.Context(), w, req) // 结果已写进响应
	case CallerSession:
		h.approveInSession(w, r, caller, approval)
	default:
		h.approveInDesktop(w, r, approval, req.CallerInfo.approvalCaller())
	}
}

// runAutomation 运行或试运行一次，把结果写进响应并交回卡上的结果行。
func (h *ctlHandler) runAutomation(ctx context.Context, w http.ResponseWriter, req automationRunRequest) (string, error) {
	log := logger.Ctx(ctx).With(zap.Int64("automationId", req.AutomationID), zap.Bool("dryRun", req.DryRun))
	if req.DryRun {
		res, err := h.resources.Runs.DryRun(ctx, req.AutomationID)
		if err != nil {
			log.Warn("ctl_svc.runAutomation: dry run failed", zap.Error(err))
			h.writeAutomationRunErr(w, err)
			return "", err
		}
		writeJSON(w, http.StatusOK, automationRunReply{DryRun: res})
		log.Info("ctl_svc.runAutomation: dry run finished", zap.Int("newItems", res.NewCount), zap.Bool("failed", res.Failed))
		return blocks.AutomationDryRunResultText(res.Failed, res.ExitCode, res.NewCount, res.Reason), nil
	}
	res, err := h.resources.Runs.Run(ctx, req.AutomationID)
	if err != nil {
		log.Warn("ctl_svc.runAutomation: run failed", zap.Error(err))
		h.writeAutomationRunErr(w, err)
		return "", err
	}
	writeJSON(w, http.StatusOK, automationRunReplyOf(res))
	log.Info("ctl_svc.runAutomation: run triggered",
		zap.String("outcome", res.Outcome), zap.Int64("runId", res.RunID), zap.String("status", res.Status))
	return blocks.AutomationRunResultText(res.Outcome, res.Reason, res.DeviceName, res.DeviceOnline), nil
}

// writeAutomationRunErr 把服务层的拒绝翻成状态码：找不到 404；只能在执行设备上做 422（调用方
// 可改的请求错误，agrctl 据此以用法错误退出并原样说出原因）；其余按执行失败 500。
func (h *ctlHandler) writeAutomationRunErr(w http.ResponseWriter, err error) {
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case code.AutomationNotFound:
			writeErr(w, http.StatusNotFound, httpErr.Error())
			return
		case code.AutomationDryRunNotExecutionDevice, code.AutomationNotExecutionDevice,
			code.AutomationScriptRequired, code.AutomationInvalidInterpreter:
			writeErr(w, http.StatusUnprocessableEntity, httpErr.Error())
			return
		case code.InvalidParameter:
			writeErr(w, http.StatusBadRequest, httpErr.Error())
			return
		}
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

// automationRunReplyOf 把服务层的结果翻成响应；nil 结果交回空响应（不会发生，服务层不会给
// 没有结果的成功）。
func automationRunReplyOf(res *automation_svc.TriggerResult) automationRunReply {
	if res == nil {
		return automationRunReply{}
	}
	return automationRunReply{
		Outcome: res.Outcome, RunID: res.RunID, Status: res.Status, Reason: res.Reason,
		DeviceName: res.DeviceName, DeviceOnline: res.DeviceOnline,
	}
}

// resolveAutomationRun 按 id 取定义并算出卡上的事实：Agent 与引擎配置的名字靠资源清单
// 解析（取不到就写 #id，与写入卡一致），执行设备则要分清是不是这台机器。
func (h *ctlHandler) resolveAutomationRun(ctx context.Context, id int64) (*agentrewire.CtlAutomation, blocks.AutomationRunFacts, error) {
	doc, err := h.resources.Automations.GetAutomation(ctx, id)
	if err != nil {
		return nil, blocks.AutomationRunFacts{}, err
	}
	if doc == nil {
		return nil, blocks.AutomationRunFacts{}, i18n.NewError(ctx, code.AutomationNotFound)
	}
	namer := h.newNamer(ctx)
	facts := blocks.AutomationRunFacts{
		AgentName:                namer.refName(agentrewire.CtlKind_CTL_KIND_AGENT, doc.GetAgentId()),
		SessionDevice:            namer.device.label(doc.GetDevice()),
		ExecutionDevice:          namer.device.label(doc.GetExecutionDevice()),
		ExecutionDeviceIsCurrent: namer.device.isCurrent(doc.GetExecutionDevice()),
	}
	if doc.GetEngineId() != 0 {
		facts.EngineName = namer.refName(agentrewire.CtlKind_CTL_KIND_ENGINE, doc.GetEngineId())
	}
	return doc, facts, nil
}

// automationRunCommand 是卡上的命令行：客户端没给就按目标 id 写一条，卡上不出现空白。
// 已保存定义里的密钥值若也出现在命令行里（人把 token 贴进去过），一律换成 …——与写入卡
// 同一条规则。
func automationRunCommand(req automationRunRequest, doc *agentrewire.CtlAutomation) string {
	command := strings.TrimSpace(req.Command)
	if command == "" {
		command = fmt.Sprintf("agrctl run automation #%d", req.AutomationID)
	}
	return ctldoc.RedactAutomationSecrets(command, doc)
}

// reportedCtlCaller 把 agrctl 上报的调用方分类字符串翻成枚举。它只是护栏：会话 token 永远按
// 会话调用处理，握手 token 却自称会话或没上报时按外部调用处理（见 credential.caller）。
func reportedCtlCaller(s string) agentrewire.CtlCaller {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "human", "ctl_caller_human":
		return agentrewire.CtlCaller_CTL_CALLER_HUMAN
	case "session", "ctl_caller_session":
		return agentrewire.CtlCaller_CTL_CALLER_SESSION
	default:
		return agentrewire.CtlCaller_CTL_CALLER_EXTERNAL
	}
}
