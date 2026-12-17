package ctl_svc

import (
	"context"
	"fmt"
	"net/http"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// writePlan 是一次写请求在执行前就定下来的全部内容：交给网关的写入与变更清单。
type writePlan struct {
	req *agentrewire.CtlWriteRequest
	// command 是给审批卡的命令行：客户端给的那一行，再抹掉请求里出现的密钥明文。
	command string
	writer  KindWriter
	write   Write
	change  *agentrewire.CtlChange
	cascade *blocks.CtlApprovalCascade
}

// serveWrite 先对照当前数据算出变更清单，再按调用方决定审批方式（spec「Routing and
// approval」）：人工直接执行；会话在该会话里出审批卡；外部调用挂到桌面端待审批队列。
func (h *ctlHandler) serveWrite(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlWriteRequest) {
	caller := cred.caller(req.GetCaller())
	plan, err := h.planWrite(r.Context(), req)
	if err != nil {
		h.writeResourceErr(w, r, err)
		return
	}
	approval := approvalRequest{
		toolName: "ctl_" + opName(plan.req.GetOp()) + "_" + kindNames[plan.req.GetKind()],
		input:    approvalInput(plan.command, plan.change, plan.cascade),
		execute: func(ctx context.Context, w http.ResponseWriter) (string, error) {
			done, err := h.executeApproved(ctx, w, r, plan, caller)
			if err != nil {
				return "", err
			}
			return blocks.CtlResultText(done.change), nil
		},
	}
	switch caller.Class {
	case CallerHuman:
		_ = h.executeAndRespond(r.Context(), w, r, plan, caller) // 结果已写进响应
	case CallerSession:
		h.approveInSession(w, r, caller, approval)
	default:
		h.approveInDesktop(w, r, approval, callerInfoOf(plan.req.GetCallerInfo()))
	}
}

// approvalRequest 是一次需要审批的动作：卡上写什么、批准之后执行什么。写操作与「立即运行 /
// 试运行一条自动化」共用这一套分流——人工直接执行、会话里出审批卡、外部调用挂到桌面端弹窗；
// 执行本身与卡上的结果行各由调用方给。
type approvalRequest struct {
	// toolName 是卡上的工具名（ctl_<op>_<kind> 这类写法）。
	toolName string
	// input 是卡的内容。
	input blocks.CtlApprovalInput
	// execute 执行这个动作并把结果写进响应，交回卡上的结果行（批准之后）。
	execute func(ctx context.Context, w http.ResponseWriter) (result string, err error)
}

func (h *ctlHandler) planWrite(ctx context.Context, req *agentrewire.CtlWriteRequest) (*writePlan, error) {
	kind, op := req.GetKind(), req.GetOp()
	// 只写本执行者提供的资源类型（可写字段表就是这份清单）；wire 上还留着的
	// CTL_KIND_BACKEND 与不认识的类型同样拒绝。
	if _, ok := writableFields[kind]; !ok {
		return nil, errUnknownKind(kind)
	}
	switch op {
	case agentrewire.CtlOp_CTL_OP_CREATE, agentrewire.CtlOp_CTL_OP_UPDATE, agentrewire.CtlOp_CTL_OP_DELETE:
	default:
		return nil, errBadRequest("write needs an op: create, update or delete")
	}
	writer := h.resources.Writers[kind]
	if writer == nil {
		return nil, errNotReady("control service not ready")
	}
	plan := &writePlan{req: req, command: blocks.RedactCtlCommand(req), writer: writer, write: Write{Fields: map[string]bool{}}}
	if op != agentrewire.CtlOp_CTL_OP_CREATE {
		cur, err := h.getResource(ctx, kind, req.GetId())
		if err != nil {
			return nil, err
		}
		plan.write.Cur = cur
	}
	fields := req.GetFields()
	nm := h.newNamer(ctx)
	change := &agentrewire.CtlChange{Op: op, Kind: kind, Id: req.GetId()}
	if op == agentrewire.CtlOp_CTL_OP_DELETE {
		plan.write.Cascade, plan.write.Force = req.GetCascade(), req.GetForce()
		change.Name = nm.label(plan.write.Cur)
		if kind == agentrewire.CtlKind_CTL_KIND_DEPARTMENT && req.GetCascade() && h.resources.Cascade != nil {
			depts, agents, err := h.resources.Cascade.CascadeImpact(ctx, req.GetId())
			if err != nil {
				return nil, err
			}
			plan.cascade = &blocks.CtlApprovalCascade{Departments: depts, Agents: agents}
			change.Note = plan.cascade.Note()
		}
		plan.change = change
		return plan, nil
	}

	next, err := mergeDoc(kind, op, plan.write.Cur, req.GetResource(), fields)
	if err != nil {
		return nil, err
	}
	if p := next.GetProject(); p != nil && op == agentrewire.CtlOp_CTL_OP_UPDATE &&
		(len(req.GetAddMemberAgentIds()) > 0 || len(req.GetRemoveMemberAgentIds()) > 0) {
		p.MemberAgentIds = mergeMembers(p.GetMemberAgentIds(), req.GetAddMemberAgentIds(), req.GetRemoveMemberAgentIds())
		fields = append(fields, "memberAgentIds")
	}
	for _, f := range fields {
		plan.write.Fields[f] = true
	}
	// 新供应商还没有模型，创建时不可能启用：在出审批之前就拒绝，别的调用方也不能绕过。
	if op == agentrewire.CtlOp_CTL_OP_CREATE && kind == agentrewire.CtlKind_CTL_KIND_PROVIDER && next.GetProvider().GetEnabled() {
		return nil, errBadRequest(i18n.T(ctx, code.LLMProviderCreateEnabled))
	}
	// 自动化的两个设备字段交来的可能是名字：在出审批之前解析成指纹——不认识 / 对上多台在这里
	// 就是 422（不会让人先批准一条跑不到的自动化），网关也只认指纹。
	if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION {
		if err := h.resolveAutomationDevices(ctx, next.GetAutomation(), plan.write.Cur.GetAutomation(), plan.write.Fields); err != nil {
			return nil, err
		}
	}
	plan.write.Next = next
	change.Fields, err = nm.fieldChanges(kind, plan.write.Cur, next, fields)
	if err != nil {
		return nil, err
	}
	// 密钥环境变量的值也可能内嵌在脚本或提示词里：卡上显示的正文同样要抹掉。
	if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION {
		ctldoc.RedactAutomationChange(change, next.GetAutomation())
	}
	if plan.write.Cur != nil {
		change.Name = nm.label(plan.write.Cur)
	} else {
		change.Name = nm.label(next)
	}
	plan.change = change
	return plan, nil
}

// execute 经网关落库，返回 ctl 响应。
func (h *ctlHandler) execute(ctx context.Context, plan *writePlan) (*agentrewire.CtlWriteResponse, error) {
	var err error
	id := plan.req.GetId()
	switch plan.req.GetOp() {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		id, err = plan.writer.Create(ctx, plan.write)
		plan.change.Id = id
	case agentrewire.CtlOp_CTL_OP_UPDATE:
		err = plan.writer.Update(ctx, plan.write)
	default:
		err = plan.writer.Delete(ctx, plan.write)
	}
	if err != nil {
		return nil, err
	}
	return &agentrewire.CtlWriteResponse{Id: id, Name: plan.change.GetName(), Changes: []*agentrewire.CtlChange{plan.change}}, nil
}

// executeApproved 在批准之后执行。审批最多挂起 4 分钟，其间资源可能被别处改过或删掉，
// 所以按批准时的当前数据重算一遍再写：只写本次字段，不拿挂起前的快照回滚别处的修改。
// 人已经批准了，这之后调用方断开也不中止写入（ctx 脱离请求的取消）——多步写入不能停在
// 半路。返回实际执行的计划（其变更带上新建的 id）与错误，错误已写进响应。
func (h *ctlHandler) executeApproved(ctx context.Context, w http.ResponseWriter, r *http.Request, plan *writePlan, caller Caller) (*writePlan, error) {
	fresh, err := h.planWrite(ctx, plan.req)
	if err != nil {
		h.writeResourceErr(w, r, err)
		return plan, err
	}
	return fresh, h.executeAndRespond(ctx, w, r, fresh, caller)
}

// executeAndRespond 执行并写响应；返回执行错误（nil = 成功）供审批卡回写结果。
func (h *ctlHandler) executeAndRespond(ctx context.Context, w http.ResponseWriter, r *http.Request, plan *writePlan, caller Caller) error {
	resp, err := h.execute(ctx, plan)
	log := logger.Ctx(ctx).With(
		zap.String("op", plan.req.GetOp().String()),
		zap.String("kind", plan.req.GetKind().String()),
		zap.Int64("id", plan.change.GetId()),
		zap.Int("callerClass", int(caller.Class)),
		zap.Int64("sessionId", caller.Session.SessionID))
	if err != nil {
		log.Warn("ctl_svc.serveWrite: write failed", zap.Error(err))
		h.writeResourceErr(w, r, err)
		return err
	}
	log.Info("ctl_svc.serveWrite: written")
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Write{Write: resp}})
	return nil
}

// announcePending 在挂起等审批前先发 102，告诉 agrctl 去哪里批准；最终响应不带这个头。
func announcePending(w http.ResponseWriter, where string) {
	w.Header().Set(ApprovalPendingHeader, where)
	w.WriteHeader(http.StatusProcessing)
	w.Header().Del(ApprovalPendingHeader)
}

type approvalOutcome int

const (
	outcomeApproved approvalOutcome = iota
	outcomeRejected
	outcomeGone // 调用方断开
)

// await 等审批作答，不设时限：只有作答或调用方断开（agrctl 被杀、外层超时）才结束等待。
func (h *ctlHandler) await(ctx context.Context, ch <-chan bool) approvalOutcome {
	select {
	case allow := <-ch:
		if allow {
			return outcomeApproved
		}
		return outcomeRejected
	case <-ctx.Done():
		return outcomeGone
	}
}

// approveInSession 在 token 绑定的会话里出一张 toolKey=ctl 的审批卡，批准后才执行。
func (h *ctlHandler) approveInSession(w http.ResponseWriter, r *http.Request, caller Caller, req approvalRequest) {
	if h.approvals == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	sessionID := caller.Session.SessionID
	requestID := uuid.NewString()
	ch, err := h.approvals.BeginToolApproval(r.Context(), sessionID, &blocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: requestID,
		ToolName:  req.toolName,
		ToolInput: req.input.ToolInput(),
		Status:    "pending",
	})
	if err != nil {
		writeErr(w, http.StatusConflict, fmt.Sprintf("cannot ask for approval in session #%d: %v", sessionID, err))
		return
	}
	finish := func(ctx context.Context, status, result string, decision agenttool.Decision) {
		if err := h.approvals.FinishToolApproval(ctx, sessionID, requestID, status, result, decision); err != nil {
			logger.Ctx(ctx).Warn("ctl_svc.approveInSession: finish approval failed",
				zap.Int64("sessionId", sessionID), zap.String("requestId", requestID), zap.Error(err))
		}
	}
	announcePending(w, fmt.Sprintf("session=%d", sessionID))
	select {
	case dec := <-ch:
		// ctl 内置写操作不开放 session/always，非 deny 决议收敛为 once。
		dec.Kind = agenttool.ClampDecision(dec.Kind, nil)
		if !dec.Allowed() {
			finish(r.Context(), "denied", "", dec)
			writeErr(w, http.StatusForbidden, fmt.Sprintf("rejected in session #%d", sessionID))
			return
		}
		ctx := context.WithoutCancel(r.Context())
		result, err := req.execute(ctx, w)
		if err != nil {
			finish(ctx, "approved", "执行失败："+err.Error(), dec)
			return
		}
		finish(ctx, "approved", result, dec)
	case <-r.Context().Done():
		finish(context.Background(), "expired", "", agenttool.Decision{}) // 请求 ctx 已死
	}
}

// approveInDesktop 把外部调用挂到桌面端待审批队列；批准后执行（执行的 ctx 脱离请求的取消：
// 人已经批准了，调用方断开也不中止它）。不设时限，调用方断开即撤下。
func (h *ctlHandler) approveInDesktop(w http.ResponseWriter, r *http.Request, req approvalRequest, info *CallerInfo) {
	if h.external == nil {
		writeErr(w, http.StatusServiceUnavailable, "approval in the Agentre desktop is not available")
		return
	}
	requestID := uuid.NewString()
	ch, err := h.external.Enqueue(r.Context(), ExternalApproval{
		RequestID: requestID,
		Input:     req.input,
		Caller:    info,
	})
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "cannot ask for approval in the Agentre desktop: "+err.Error())
		return
	}
	announcePending(w, "desktop")
	switch h.await(r.Context(), ch) {
	case outcomeApproved:
		_, _ = req.execute(context.WithoutCancel(r.Context()), w)
	case outcomeRejected:
		writeErr(w, http.StatusForbidden, "rejected in the Agentre desktop")
	case outcomeGone:
		h.external.Withdraw(requestID)
	}
}

// callerInfoOf 把 agrctl 上报的调用方进程信息原样搬进审批项；没报就没有这一行。
func callerInfoOf(info *agentrewire.CtlCallerInfo) *CallerInfo {
	if info == nil {
		return nil
	}
	return &CallerInfo{ParentProcess: info.GetParentProcess(), Pid: info.GetPid(), WorkingDir: info.GetCwd()}
}
