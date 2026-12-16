package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// CtlCallerHeader / CtlCommandHeader / CtlCallerInfoHeader 用于不携带 CtlWriteRequest 包装的
// 写动作（如 CtlReviewAction）向桌面执行者上报调用方分类与审批卡展示信息。
// 与 CtlWriteRequest.caller 一样，只用于握手 token 内部区分人与外部程序，无法绕过会话 token 身份。
const (
	CtlCallerHeader     = "Agentre-Ctl-Caller"
	CtlCommandHeader    = "Agentre-Ctl-Command"
	CtlCallerInfoHeader = "Agentre-Ctl-Caller-Info"
)

// ReviewService 是 ctl_svc 依赖的审阅服务窄端口。
type ReviewService interface {
	List(ctx context.Context, req *review_svc.ListRequest) (*review_svc.ListResponse, error)
	Get(ctx context.Context, req *review_svc.GetRequest) (*review_svc.ReviewDetail, error)
	Create(ctx context.Context, req *review_svc.CreateRequest) (*review_svc.MutationResult, error)
	Ready(ctx context.Context, req *review_svc.ReadyRequest) (*review_svc.MutationResult, error)
	Submit(ctx context.Context, req *review_svc.SubmitRequest) (*review_svc.MutationResult, error)
	Close(ctx context.Context, req *review_svc.CloseRequest) (*review_svc.MutationResult, error)
	Reopen(ctx context.Context, req *review_svc.ReopenRequest) (*review_svc.MutationResult, error)
	Merge(ctx context.Context, req *review_svc.MergeRequest) (*review_svc.MergeResult, error)
	OpenThread(ctx context.Context, req *review_svc.OpenThreadRequest) (*review_svc.ThreadMutationResult, error)
	Reply(ctx context.Context, req *review_svc.ReplyRequest) (*review_svc.CommentMutationResult, error)
	Comment(ctx context.Context, req *review_svc.CommentRequest) (*review_svc.CommentMutationResult, error)
	ResolveThread(ctx context.Context, req *review_svc.ResolveThreadRequest) (*review_svc.ThreadMutationResult, error)
	SetMark(ctx context.Context, req *review_svc.SetMarkRequest) (*review_svc.MarkMutationResult, error)
	SourceOfSession(ctx context.Context, sessionID int64) (*review_svc.SessionReviewSource, error)
	Branches(ctx context.Context, req *review_svc.BranchesRequest) (*review_svc.BranchesResult, error)
	FilesOf(ctx context.Context, req *review_svc.FilesOfRequest) (*review_svc.FilesOfResult, error)
	FileAt(ctx context.Context, req *review_svc.FileAtRequest) (*review_svc.FileAtResult, error)
	// LookupAttachment 检查指定 sha256 是否被本机存活审阅引用，返回其名称（可为空）与是否可见。
	LookupAttachment(ctx context.Context, sha256Hex string) (name string, ok bool, err error)
}

type liveReviews struct{}

func liveReviewSvc() (review_svc.ReviewSvc, error) {
	svc := review_svc.Default()
	if svc == nil {
		return nil, errNotReady("review service not ready")
	}
	return svc, nil
}

func (liveReviews) List(ctx context.Context, req *review_svc.ListRequest) (*review_svc.ListResponse, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.List(ctx, req)
}

func (liveReviews) Get(ctx context.Context, req *review_svc.GetRequest) (*review_svc.ReviewDetail, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Get(ctx, req)
}

func (liveReviews) Create(ctx context.Context, req *review_svc.CreateRequest) (*review_svc.MutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Create(ctx, req)
}

func (liveReviews) Ready(ctx context.Context, req *review_svc.ReadyRequest) (*review_svc.MutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Ready(ctx, req)
}

func (liveReviews) Submit(ctx context.Context, req *review_svc.SubmitRequest) (*review_svc.MutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Submit(ctx, req)
}

func (liveReviews) Close(ctx context.Context, req *review_svc.CloseRequest) (*review_svc.MutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Close(ctx, req)
}

func (liveReviews) Reopen(ctx context.Context, req *review_svc.ReopenRequest) (*review_svc.MutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Reopen(ctx, req)
}

func (liveReviews) Merge(ctx context.Context, req *review_svc.MergeRequest) (*review_svc.MergeResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Merge(ctx, req)
}

func (liveReviews) OpenThread(ctx context.Context, req *review_svc.OpenThreadRequest) (*review_svc.ThreadMutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.OpenThread(ctx, req)
}

func (liveReviews) Reply(ctx context.Context, req *review_svc.ReplyRequest) (*review_svc.CommentMutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Reply(ctx, req)
}

func (liveReviews) Comment(ctx context.Context, req *review_svc.CommentRequest) (*review_svc.CommentMutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Comment(ctx, req)
}

func (liveReviews) ResolveThread(ctx context.Context, req *review_svc.ResolveThreadRequest) (*review_svc.ThreadMutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.ResolveThread(ctx, req)
}

func (liveReviews) SetMark(ctx context.Context, req *review_svc.SetMarkRequest) (*review_svc.MarkMutationResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.SetMark(ctx, req)
}

func (liveReviews) SourceOfSession(ctx context.Context, sessionID int64) (*review_svc.SessionReviewSource, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.SourceOfSession(ctx, sessionID)
}

func (liveReviews) Branches(ctx context.Context, req *review_svc.BranchesRequest) (*review_svc.BranchesResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.Branches(ctx, req)
}

func (liveReviews) FilesOf(ctx context.Context, req *review_svc.FilesOfRequest) (*review_svc.FilesOfResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.FilesOf(ctx, req)
}

func (liveReviews) FileAt(ctx context.Context, req *review_svc.FileAtRequest) (*review_svc.FileAtResult, error) {
	svc, err := liveReviewSvc()
	if err != nil {
		return nil, err
	}
	return svc.FileAt(ctx, req)
}

func (liveReviews) LookupAttachment(ctx context.Context, sha256Hex string) (string, bool, error) {
	repo := review_repo.Review()
	if repo == nil {
		return "", false, nil
	}
	hashes, err := repo.ReferencedAttachmentHashes(ctx)
	if err != nil {
		return "", false, err
	}
	_, ok := hashes[sha256Hex]
	return "", ok, nil
}

// reviewActor 根据鉴权凭据构造审阅操作者：会话内为对应 agent，本机桌面为 user。
func reviewActor(cred credential) review_svc.Actor {
	if cred.session {
		return review_svc.Actor{Kind: sharedreview.ActorAgent, AgentID: cred.ref.AgentID}
	}
	return review_svc.Actor{Kind: sharedreview.ActorUser}
}

func reviewCallerFromRequest(cred credential, r *http.Request) Caller {
	if cred.session {
		return Caller{Class: CallerSession, Session: cred.ref}
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get(CtlCallerHeader)), "human") {
		return Caller{Class: CallerHuman}
	}
	return Caller{Class: CallerExternal}
}

func reviewCallerInfoFromRequest(r *http.Request) *agentrewire.CtlCallerInfo {
	raw := strings.TrimSpace(r.Header.Get(CtlCallerInfoHeader))
	if raw == "" {
		return nil
	}
	var info CallerInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil
	}
	return &agentrewire.CtlCallerInfo{
		ParentProcess: info.ParentProcess,
		Pid:           info.Pid,
		Cwd:           info.WorkingDir,
	}
}

func (h *ctlHandler) serveListReviews(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlListRequest) {
	if h.resources.Reviews == nil {
		writeErr(w, http.StatusServiceUnavailable, "review service not ready")
		return
	}
	ctx := r.Context()
	listReq := &review_svc.ListRequest{Actor: reviewActor(cred)}
	if proj := strings.TrimSpace(req.GetProject()); proj != "" {
		pid, err := h.resolveProjectID(ctx, proj)
		if err != nil {
			h.writeResourceErr(w, r, err)
			return
		}
		listReq.ProjectID = pid
	}
	if st := strings.TrimSpace(req.GetStatus()); st != "" {
		parts := strings.Split(st, ",")
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				listReq.Statuses = append(listReq.Statuses, p)
			}
		}
	}
	resp, err := h.resources.Reviews.List(ctx, listReq)
	if err != nil {
		h.writeResourceErr(w, r, err)
		return
	}
	projNames := h.projectNameMap(ctx)
	items := make([]*agentrewire.CtlResource, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it == nil {
			continue
		}
		items = append(items, &agentrewire.CtlResource{
			Doc: &agentrewire.CtlResource_Review{Review: reviewSummaryToProto(*it, projNames)},
		})
	}
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{
		List: &agentrewire.CtlListResponse{Items: items},
	}})
}

func (h *ctlHandler) serveGetReview(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlGetRequest) {
	if h.resources.Reviews == nil {
		writeErr(w, http.StatusServiceUnavailable, "review service not ready")
		return
	}
	ctx := r.Context()
	ref := strings.TrimSpace(req.GetRef())
	if ref == "" && req.GetId() > 0 {
		ref = strconv.FormatInt(req.GetId(), 10)
	}
	if ref == "" {
		writeErr(w, http.StatusBadRequest, "review ref is required")
		return
	}
	detail, err := h.resources.Reviews.Get(ctx, &review_svc.GetRequest{
		Actor:     reviewActor(cred),
		ReviewRef: ref,
	})
	if err != nil {
		if refusal := reviewErrorToRefusal(err); refusal != nil && refusal.Code == "not_found" {
			writeErr(w, http.StatusNotFound, refusal.Detail)
			return
		}
		h.writeResourceErr(w, r, err)
		return
	}
	projNames := h.projectNameMap(ctx)
	agentNames := h.agentNameMap(ctx)
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Get{
		Get: &agentrewire.CtlGetResponse{
			Resource: &agentrewire.CtlResource{
				Doc: &agentrewire.CtlResource_Review{Review: reviewDetailToProto(detail, projNames, agentNames)},
			},
		},
	}})
}

func reviewActionNeedsApproval(act *agentrewire.CtlReviewAction) (actionName string, destructive bool) {
	switch act.GetAction().(type) {
	case *agentrewire.CtlReviewAction_Merge:
		return "merge", true
	case *agentrewire.CtlReviewAction_Close:
		return "close", true
	default:
		return "", false
	}
}

func (h *ctlHandler) serveReviewAction(w http.ResponseWriter, r *http.Request, cred credential, act *agentrewire.CtlReviewAction) {
	if h.resources.Reviews == nil {
		writeErr(w, http.StatusServiceUnavailable, "review service not ready")
		return
	}
	if act == nil || act.GetAction() == nil {
		writeErr(w, http.StatusBadRequest, "empty review_action")
		return
	}
	caller := reviewCallerFromRequest(cred, r)
	if actionName, destructive := reviewActionNeedsApproval(act); destructive {
		switch caller.Class {
		case CallerHuman:
			// 人在终端里直接执行。
		case CallerSession:
			h.approveReviewInSession(w, r, cred, caller, act, actionName)
			return
		default:
			h.approveReviewInDesktop(w, r, cred, act, actionName)
			return
		}
	}
	h.executeReviewActionAndRespond(r.Context(), w, r, cred, act)
}

func reviewApprovalInput(r *http.Request, act *agentrewire.CtlReviewAction, actionName string) blocks.CtlApprovalInput {
	cmd := strings.TrimSpace(r.Header.Get(CtlCommandHeader))
	if cmd == "" {
		cmd = fmt.Sprintf("agrctl update review %s --%s", act.GetRef(), actionName)
	}
	return blocks.CtlApprovalInput{
		Command: cmd,
		Changes: []blocks.CtlApprovalChange{{
			Op:   "update",
			Kind: "review",
			Name: act.GetRef(),
			Fields: []blocks.CtlApprovalField{{
				Field: "action",
				After: nonEmpty(actionName),
			}},
		}},
	}
}

func (h *ctlHandler) approveReviewInSession(w http.ResponseWriter, r *http.Request, cred credential, caller Caller, act *agentrewire.CtlReviewAction, actionName string) {
	if h.approvals == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	sessionID := caller.Session.SessionID
	requestID := uuid.NewString()
	ch, err := h.approvals.BeginToolApproval(r.Context(), sessionID, &blocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: requestID,
		ToolName:  "ctl_" + actionName + "_review",
		ToolInput: reviewApprovalInput(r, act, actionName).ToolInput(),
		Status:    "pending",
	})
	if err != nil {
		writeErr(w, http.StatusConflict, fmt.Sprintf("cannot ask for approval in session #%d: %v", sessionID, err))
		return
	}
	finish := func(ctx context.Context, status, result string) {
		if err := h.approvals.FinishToolApproval(ctx, sessionID, requestID, status, result); err != nil {
			logger.Ctx(ctx).Warn("ctl_svc.approveReviewInSession: finish approval failed",
				zap.Int64("sessionId", sessionID), zap.String("requestId", requestID), zap.Error(err))
		}
	}
	announcePending(w, fmt.Sprintf("session=%d", sessionID))
	switch h.await(r.Context(), ch) {
	case outcomeApproved:
		ctx := context.WithoutCancel(r.Context())
		res := h.executeReviewAction(ctx, cred, act)
		if res.GetRefusal() != nil {
			finish(ctx, "approved", "执行失败："+res.GetRefusal().GetDetail())
		} else {
			finish(ctx, "approved", fmt.Sprintf("已执行 review %s (%s)", act.GetRef(), actionName))
		}
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_ReviewAction{ReviewAction: res}})
	case outcomeRejected:
		finish(r.Context(), "denied", "")
		writeErr(w, http.StatusForbidden, fmt.Sprintf("rejected in session #%d", sessionID))
	case outcomeGone:
		finish(context.Background(), "expired", "")
	}
}

func (h *ctlHandler) approveReviewInDesktop(w http.ResponseWriter, r *http.Request, cred credential, act *agentrewire.CtlReviewAction, actionName string) {
	h.approveInDesktop(w, r, reviewApprovalInput(r, act, actionName), reviewCallerInfoFromRequest(r),
		func(ctx context.Context) {
			h.executeReviewActionAndRespond(ctx, w, r, cred, act)
		})
}

func (h *ctlHandler) executeReviewActionAndRespond(ctx context.Context, w http.ResponseWriter, _ *http.Request, cred credential, act *agentrewire.CtlReviewAction) {
	res := h.executeReviewAction(ctx, cred, act)
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_ReviewAction{ReviewAction: res}})
}

func (h *ctlHandler) executeReviewAction(ctx context.Context, cred credential, act *agentrewire.CtlReviewAction) *agentrewire.CtlReviewActionResult {
	actor := reviewActor(cred)
	ref := strings.TrimSpace(act.GetRef())
	projNames := h.projectNameMap(ctx)

	switch a := act.GetAction().(type) {
	case *agentrewire.CtlReviewAction_Create:
		return h.execCreateReview(ctx, cred, actor, a.Create, projNames)
	case *agentrewire.CtlReviewAction_Ready:
		res, err := h.resources.Reviews.Ready(ctx, &review_svc.ReadyRequest{
			Actor:             actor,
			ReviewRef:         ref,
			Note:              a.Ready.GetNote(),
			Attachments:       protoAttachmentsToInput(a.Ready.GetAttachments()),
			RemoveAttachments: a.Ready.GetRemoveAttachments(),
			Checklist:         protoChecklistToShared(a.Ready.GetChecklist()),
			ChecklistSet:      a.Ready.GetChecklistSet(),
			HeadSHA:           a.Ready.GetHeadSha(),
			BaseSHA:           a.Ready.GetBaseSha(),
			Commits:           protoCommitsToShared(a.Ready.GetCommits()),
		})
		return mutationResultToProto(res, err, projNames)
	case *agentrewire.CtlReviewAction_Submit:
		req := &review_svc.SubmitRequest{
			Actor:       actor,
			ReviewRef:   ref,
			Verdict:     a.Submit.GetVerdict(),
			Summary:     a.Submit.GetSummary(),
			Attachments: protoAttachmentsToInput(a.Submit.GetAttachments()),
			ViewedRound: int(a.Submit.GetViewedRound()),
		}
		if fixer := strings.TrimSpace(a.Submit.GetFixAgent()); fixer != "" {
			agID, agSync, err := h.resolveAgentSyncID(ctx, fixer)
			if err != nil {
				return refusalResult("invalid_input", err.Error())
			}
			req.FixAgentID = agID
			req.FixAgentSyncID = agSync
		}
		res, err := h.resources.Reviews.Submit(ctx, req)
		return mutationResultToProto(res, err, projNames)
	case *agentrewire.CtlReviewAction_Close:
		res, err := h.resources.Reviews.Close(ctx, &review_svc.CloseRequest{Actor: actor, ReviewRef: ref})
		return mutationResultToProto(res, err, projNames)
	case *agentrewire.CtlReviewAction_Reopen:
		res, err := h.resources.Reviews.Reopen(ctx, &review_svc.ReopenRequest{Actor: actor, ReviewRef: ref})
		return mutationResultToProto(res, err, projNames)
	case *agentrewire.CtlReviewAction_Merge:
		method := strings.TrimSpace(a.Merge.GetMethod())
		if method == "" {
			method = sharedreview.MergeSquash
		}
		res, err := h.resources.Reviews.Merge(ctx, &review_svc.MergeRequest{
			Actor:     actor,
			ReviewRef: ref,
			Method:    method,
		})
		if err != nil {
			return errorToActionResult(err)
		}
		if res != nil && res.Refusal != nil {
			return &agentrewire.CtlReviewActionResult{
				Refusal: &agentrewire.CtlReviewActionRefusal{
					Code:   res.Refusal.Code,
					Detail: res.Refusal.Detail,
					Files:  res.Refusal.Files,
				},
			}
		}
		if res != nil && res.Review != nil {
			return &agentrewire.CtlReviewActionResult{Review: reviewSummaryToProto(*res.Review, projNames)}
		}
		return &agentrewire.CtlReviewActionResult{}
	case *agentrewire.CtlReviewAction_OpenThread:
		return h.execOpenThread(ctx, actor, ref, a.OpenThread, projNames)
	case *agentrewire.CtlReviewAction_Reply:
		threadRef, err := h.resolveReviewThreadRef(ctx, actor, ref, a.Reply.GetThread())
		if err != nil {
			return errorToActionResult(err)
		}
		_, err = h.resources.Reviews.Reply(ctx, &review_svc.ReplyRequest{
			Actor:       actor,
			ReviewRef:   ref,
			ThreadRef:   threadRef,
			Body:        a.Reply.GetBody(),
			Attachments: protoAttachmentsToInput(a.Reply.GetAttachments()),
		})
		if err != nil {
			return errorToActionResult(err)
		}
		return h.fetchUpdatedReviewResult(ctx, actor, ref, projNames)
	case *agentrewire.CtlReviewAction_Comment:
		_, err := h.resources.Reviews.Comment(ctx, &review_svc.CommentRequest{
			Actor:       actor,
			ReviewRef:   ref,
			Body:        a.Comment.GetBody(),
			Attachments: protoAttachmentsToInput(a.Comment.GetAttachments()),
		})
		if err != nil {
			return errorToActionResult(err)
		}
		return h.fetchUpdatedReviewResult(ctx, actor, ref, projNames)
	case *agentrewire.CtlReviewAction_Resolve:
		threadRef, err := h.resolveReviewThreadRef(ctx, actor, ref, a.Resolve.GetThread())
		if err != nil {
			return errorToActionResult(err)
		}
		_, err = h.resources.Reviews.ResolveThread(ctx, &review_svc.ResolveThreadRequest{
			Actor:     actor,
			ReviewRef: ref,
			ThreadRef: threadRef,
			Resolved:  a.Resolve.GetResolved(),
		})
		if err != nil {
			return errorToActionResult(err)
		}
		return h.fetchUpdatedReviewResult(ctx, actor, ref, projNames)
	case *agentrewire.CtlReviewAction_Mark:
		_, err := h.resources.Reviews.SetMark(ctx, &review_svc.SetMarkRequest{
			Actor:     actor,
			ReviewRef: ref,
			ItemID:    a.Mark.GetItem(),
			Mark:      a.Mark.GetMark(),
		})
		if err != nil {
			return errorToActionResult(err)
		}
		return h.fetchUpdatedReviewResult(ctx, actor, ref, projNames)
	default:
		return refusalResult("invalid_input", "unsupported review action")
	}
}

func (h *ctlHandler) execCreateReview(ctx context.Context, cred credential, actor review_svc.Actor, act *agentrewire.CtlReviewCreateAction, projNames map[int64]string) *agentrewire.CtlReviewActionResult {
	doc := act.GetReview()
	if doc == nil {
		return refusalResult("invalid_input", "review payload is required")
	}
	req := &review_svc.CreateRequest{
		Actor:        actor,
		Title:        strings.TrimSpace(doc.GetTitle()),
		SourceBranch: strings.TrimSpace(doc.GetSourceBranch()),
		BaseBranch:   strings.TrimSpace(doc.GetBaseBranch()),
	}
	if len(doc.GetRounds()) > 0 {
		r0 := doc.GetRounds()[0]
		req.Note = r0.GetNote()
		req.Attachments = protoAttachmentsToInput(r0.GetAttachments())
		req.Checklist = protoChecklistToShared(r0.GetChecklist())
		req.HeadSHA = r0.GetHeadSha()
		req.BaseSHA = r0.GetBaseSha()
		req.Commits = protoCommitsToShared(r0.GetCommits())
	}
	if projRef := strings.TrimSpace(doc.GetProject().GetId()); projRef != "" {
		pid, err := h.resolveProjectID(ctx, projRef)
		if err != nil {
			return refusalResult("invalid_input", err.Error())
		}
		req.ProjectID = pid
	}
	if cred.session {
		req.OriginSessionID = cred.ref.SessionID
		req.OriginKind = sharedreview.OriginSession
		if req.ProjectID == 0 {
			src, err := h.resources.Reviews.SourceOfSession(ctx, cred.ref.SessionID)
			if err != nil {
				return errorToActionResult(err)
			}
			if src != nil {
				req.ProjectID = src.ProjectID
			}
		}
	}
	if req.ProjectID == 0 {
		if cred.session {
			return refusalResult("invalid_input", "this session has no project; specify --project")
		}
		return refusalResult("invalid_input", "--project is required outside a session")
	}
	if issID := strings.TrimSpace(doc.GetIssue().GetId()); issID != "" {
		n, err := strconv.ParseInt(strings.TrimPrefix(issID, "#"), 10, 64)
		if err != nil || n <= 0 {
			return refusalResult("invalid_input", fmt.Sprintf("invalid issue id %q", issID))
		}
		req.IssueID = n
	}
	for _, rv := range doc.GetReviewers() {
		if rv == nil {
			continue
		}
		if rv.GetKind() == sharedreview.ActorUser {
			req.Reviewers = append(req.Reviewers, sharedreview.Reviewer{Kind: sharedreview.ActorUser})
			continue
		}
		syncID := strings.TrimSpace(rv.GetAgentSyncId())
		if syncID == "" {
			return refusalResult("invalid_input", "reviewer agent_sync_id is required")
		}
		_, agSync, err := h.resolveAgentSyncID(ctx, syncID)
		if err != nil {
			return refusalResult("invalid_input", err.Error())
		}
		req.Reviewers = append(req.Reviewers, sharedreview.Reviewer{
			Kind:        sharedreview.ActorAgent,
			AgentSyncID: agSync,
		})
	}

	// 有代码（带了源分支、基线或宿主提示）但缺少源分支/基线时，从宿主分支列表自动推断。
	hasCode := req.SourceBranch != "" || req.BaseBranch != "" || doc.GetHost() != nil
	if hasCode && (req.SourceBranch == "" || req.BaseBranch == "") {
		br, err := h.resources.Reviews.Branches(ctx, &review_svc.BranchesRequest{
			ProjectID: req.ProjectID,
			SessionID: req.OriginSessionID,
		})
		if err != nil {
			return errorToActionResult(err)
		}
		if req.SourceBranch == "" {
			for _, hd := range br.Heads {
				if hd.Current {
					req.SourceBranch = hd.Name
					break
				}
			}
			if req.SourceBranch == "" {
				return refusalResult("invalid_input", "cannot infer current branch; specify --source or pass --no-code")
			}
		}
		if req.BaseBranch == "" {
			req.BaseBranch = br.DefaultBase
			if req.BaseBranch == "" {
				return refusalResult("invalid_input", "cannot infer base branch; specify --base")
			}
		}
	}

	res, err := h.resources.Reviews.Create(ctx, req)
	return mutationResultToProto(res, err, projNames)
}

// execOpenThread 校验锚点并由宿主填充代码/交付说明/文本附件的片段；代码路径优先于同名附件。
func (h *ctlHandler) execOpenThread(ctx context.Context, actor review_svc.Actor, ref string, a *agentrewire.CtlReviewOpenThreadAction, projNames map[int64]string) *agentrewire.CtlReviewActionResult {
	detail, err := h.resources.Reviews.Get(ctx, &review_svc.GetRequest{Actor: actor, ReviewRef: ref})
	if err != nil {
		return errorToActionResult(err)
	}
	anchor := strings.TrimSpace(a.GetAnchor())
	path := strings.TrimSpace(a.GetPath())
	side := strings.TrimSpace(a.GetSide())
	if side == "" {
		side = sharedreview.SideSource
	}
	startLine := int(a.GetStartLine())
	endLine := int(a.GetEndLine())
	if startLine > 0 && endLine == 0 {
		endLine = startLine
	}

	req := &review_svc.OpenThreadRequest{
		Actor:       actor,
		ReviewRef:   ref,
		Anchor:      anchor,
		Path:        path,
		Side:        side,
		StartLine:   startLine,
		EndLine:     endLine,
		X:           a.GetX(),
		Y:           a.GetY(),
		ItemID:      strings.TrimSpace(a.GetItem()),
		Snippet:     a.GetSnippet(),
		Body:        a.GetBody(),
		Attachments: protoAttachmentsToInput(a.GetAttachments()),
	}

	switch anchor {
	case "", sharedreview.AnchorCode:
		// anchor 为空表示 CLI 收到 PATH:START[-END]：代码路径优先于同名附件。
		if detail.Review.HasCode {
			snippet, found, rerr := h.codeLineSnippet(ctx, detail, ref, path, side, startLine, endLine)
			if rerr != nil {
				return rerr
			}
			if found {
				req.Anchor = sharedreview.AnchorCode
				req.Snippet = snippet
				break
			}
		}
		if anchor == sharedreview.AnchorCode {
			return refusalResult("not_found", fmt.Sprintf("file %q not found in review", path))
		}
		// 代码里找不到时回退到同名文本附件。
		snippet, sha, rerr := h.attachmentLineSnippet(ctx, detail, path, side, startLine, endLine)
		if rerr != nil {
			return rerr
		}
		req.Anchor = sharedreview.AnchorFileLine
		req.Snippet = snippet
		req.AttachmentSHA256 = sha
	case sharedreview.AnchorFileLine:
		snippet, sha, rerr := h.attachmentLineSnippet(ctx, detail, path, side, startLine, endLine)
		if rerr != nil {
			return rerr
		}
		req.Snippet = snippet
		req.AttachmentSHA256 = sha
	case sharedreview.AnchorNoteLine:
		snippet, rerr := noteLineSnippet(detail, side, startLine, endLine)
		if rerr != nil {
			return rerr
		}
		req.Snippet = snippet
	case sharedreview.AnchorImage:
		if req.X < 0 || req.X > 100 || req.Y < 0 || req.Y > 100 {
			return refusalResult("invalid_input", "image coordinates x,y must be percentages between 0 and 100")
		}
		att := findRoundAttachment(detail, detail.Review.Round, path)
		if att == nil {
			return refusalResult("not_found", fmt.Sprintf("attachment %q not found in current round", path))
		}
		if att.Width <= 0 && !strings.HasPrefix(strings.ToLower(att.MIME), "image/") {
			return refusalResult("invalid_input", fmt.Sprintf("attachment %q is not an image", path))
		}
		req.AttachmentSHA256 = att.SHA256
	case sharedreview.AnchorFile:
		// 代码文件没有整文件评论，整文件评论只可能指附件：本轮有这个附件就评论它（仓库里同名文件不算冲突）；
		// 没有这个附件而路径是代码文件时，提示需要行号。
		if att := findRoundAttachment(detail, detail.Review.Round, path); att != nil {
			req.AttachmentSHA256 = att.SHA256
			break
		}
		if detail.Review.HasCode {
			if commit := strings.TrimSpace(detail.Review.HeadSHA); commit != "" {
				file, err := h.resources.Reviews.FileAt(ctx, &review_svc.FileAtRequest{
					ReviewRef: ref,
					Commit:    commit,
					Path:      path,
				})
				if err != nil {
					// 宿主不可用时确定不了是不是代码文件，按「附件不存在」回答。
					var hostErr *review_svc.HostUnavailableError
					if !errors.As(err, &hostErr) {
						return errorToActionResult(err)
					}
				} else if file != nil && file.Exists {
					return refusalResult("invalid_input", fmt.Sprintf("code file %q can only be commented by line; use %s:LINE", path, path))
				}
			}
		}
		return refusalResult("not_found", fmt.Sprintf("attachment %q not found in current round", path))
	case sharedreview.AnchorChecklist:
		if req.ItemID == "" {
			return refusalResult("invalid_input", "checklist item id is required")
		}
	default:
		return refusalResult("invalid_input", fmt.Sprintf("unsupported anchor %q", anchor))
	}

	if _, err := h.resources.Reviews.OpenThread(ctx, req); err != nil {
		return errorToActionResult(err)
	}
	return h.fetchUpdatedReviewResult(ctx, actor, ref, projNames)
}

func (h *ctlHandler) codeLineSnippet(ctx context.Context, detail *review_svc.ReviewDetail, ref, path, side string, startLine, endLine int) (string, bool, *agentrewire.CtlReviewActionResult) {
	commit := detail.Review.HeadSHA
	if side == sharedreview.SideBase {
		if f, err := h.resources.Reviews.FilesOf(ctx, &review_svc.FilesOfRequest{ReviewRef: ref, Range: review_svc.DiffRangeAll}); err == nil && f != nil {
			if f.MergeBase != "" {
				commit = f.MergeBase
			} else if f.BaseCommit != "" {
				commit = f.BaseCommit
			}
		}
		if commit == detail.Review.HeadSHA {
			if cur := findRound(detail, detail.Review.Round); cur != nil && cur.BaseSHA != "" {
				commit = cur.BaseSHA
			}
		}
	}
	file, err := h.resources.Reviews.FileAt(ctx, &review_svc.FileAtRequest{
		ReviewRef: ref,
		Commit:    commit,
		Path:      path,
	})
	if err != nil {
		return "", false, errorToActionResult(err)
	}
	if file == nil || !file.Exists {
		return "", false, nil
	}
	if file.TooLarge {
		return "", true, refusalResult("too_large", fmt.Sprintf("file %q is too large to comment by line", path))
	}
	snippet, err := sharedreview.LineSnippet(string(file.Content), path, startLine, endLine)
	if err != nil {
		return "", true, refusalResult("invalid_input", err.Error())
	}
	return snippet, true, nil
}

func (h *ctlHandler) attachmentLineSnippet(ctx context.Context, detail *review_svc.ReviewDetail, name, side string, startLine, endLine int) (string, string, *agentrewire.CtlReviewActionResult) {
	round := detail.Review.Round
	if side == sharedreview.SideBase {
		round--
		if round < 1 {
			return "", "", refusalResult("invalid_input", "no previous round for --side base")
		}
	}
	att := findRoundAttachment(detail, round, name)
	if att == nil {
		return "", "", refusalResult("not_found", fmt.Sprintf("attachment %q not found in round %d", name, round))
	}
	if h.resources.Attachments == nil {
		return "", "", refusalResult("invalid_input", "attachment service not ready")
	}
	text, err := h.resources.Attachments.ReadText(ctx, att.SHA256)
	if err != nil {
		if errors.Is(err, attachment_svc.ErrNotText) {
			return "", "", refusalResult("invalid_input", fmt.Sprintf("attachment %q is not a readable UTF-8 text file", name))
		}
		return "", "", errorToActionResult(err)
	}
	snippet, err := sharedreview.LineSnippet(text, name, startLine, endLine)
	if err != nil {
		return "", "", refusalResult("invalid_input", err.Error())
	}
	return snippet, att.SHA256, nil
}

func noteLineSnippet(detail *review_svc.ReviewDetail, side string, startLine, endLine int) (string, *agentrewire.CtlReviewActionResult) {
	round := detail.Review.Round
	if side == sharedreview.SideBase {
		round--
		if round < 1 {
			return "", refusalResult("invalid_input", "no previous round note for --side base")
		}
	}
	rv := findRound(detail, round)
	if rv == nil || rv.Note == "" {
		return "", refusalResult("not_found", fmt.Sprintf("round %d has no note", round))
	}
	snippet, err := sharedreview.LineSnippet(rv.Note, "note", startLine, endLine)
	if err != nil {
		return "", refusalResult("invalid_input", err.Error())
	}
	return snippet, nil
}

func findRound(detail *review_svc.ReviewDetail, round int) *review_svc.RoundView {
	for i := range detail.Rounds {
		if detail.Rounds[i].Round == round {
			return &detail.Rounds[i]
		}
	}
	return nil
}

func findRoundAttachment(detail *review_svc.ReviewDetail, round int, name string) *review_svc.AttachmentView {
	rv := findRound(detail, round)
	if rv == nil {
		return nil
	}
	for i := range rv.Attachments {
		if rv.Attachments[i].Name == name {
			return &rv.Attachments[i]
		}
	}
	return nil
}

// resolveReviewThreadRef 把本审阅内对话串的短标识（同步标识末 8 位等唯一后缀）解析成完整
// 同步标识。未知引用原样交给服务层按既有「不存在」拒绝，不在这里另造文案。
func (h *ctlHandler) resolveReviewThreadRef(ctx context.Context, actor review_svc.Actor, reviewRef, threadRef string) (string, error) {
	threadRef = strings.TrimSpace(threadRef)
	if threadRef == "" || h.resources.Reviews == nil {
		return threadRef, nil
	}
	detail, err := h.resources.Reviews.Get(ctx, &review_svc.GetRequest{Actor: actor, ReviewRef: reviewRef})
	if err != nil {
		return "", err
	}
	if detail == nil {
		return threadRef, nil
	}
	ids := make([]string, 0, len(detail.Threads))
	for _, th := range detail.Threads {
		if th.SyncID != "" {
			ids = append(ids, th.SyncID)
		}
	}
	matched, err := sharedreview.MatchThreadID(ids, threadRef)
	if err != nil {
		if errors.Is(err, sharedreview.ErrNotFound) {
			return threadRef, nil
		}
		return "", err
	}
	return matched, nil
}

func (h *ctlHandler) fetchUpdatedReviewResult(ctx context.Context, actor review_svc.Actor, ref string, projNames map[int64]string) *agentrewire.CtlReviewActionResult {
	detail, err := h.resources.Reviews.Get(ctx, &review_svc.GetRequest{Actor: actor, ReviewRef: ref})
	if err != nil || detail == nil {
		return &agentrewire.CtlReviewActionResult{}
	}
	return &agentrewire.CtlReviewActionResult{Review: reviewDetailToProto(detail, projNames, h.agentNameMap(ctx))}
}

// resolveProjectID 只接受项目的 sync_id 或本机数字 id；名字与路径解析在 agrctl 客户端完成。
func (h *ctlHandler) resolveProjectID(ctx context.Context, ref string) (int64, error) {
	projs, err := h.resources.Projects.ListProjects(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range projs {
		if p.GetSyncId() != "" && p.GetSyncId() == ref {
			return p.GetId(), nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		for _, p := range projs {
			if p.GetId() == id {
				return p.GetId(), nil
			}
		}
	}
	return 0, errBadRequest(fmt.Sprintf("project %q not found", ref))
}

// resolveAgentSyncID 只接受 agent 的 sync_id，不存在时明确拒绝，不回落到名字或数字 id。
func (h *ctlHandler) resolveAgentSyncID(ctx context.Context, syncID string) (int64, string, error) {
	agents, err := h.resources.Org.ListAgents(ctx)
	if err != nil {
		return 0, "", err
	}
	for _, a := range agents {
		if a.GetSyncId() != "" && a.GetSyncId() == syncID {
			return a.GetId(), a.GetSyncId(), nil
		}
	}
	return 0, "", errBadRequest(fmt.Sprintf("agent %q not found", syncID))
}

func (h *ctlHandler) projectNameMap(ctx context.Context) map[int64]string {
	out := map[int64]string{}
	if h.resources.Projects == nil {
		return out
	}
	projs, err := h.resources.Projects.ListProjects(ctx)
	if err != nil {
		return out
	}
	for _, p := range projs {
		out[p.GetId()] = p.GetName()
	}
	return out
}

// ── 错误映射与 Proto 投影 ───────────────────────────────────────────────────

func refusalResult(codeStr, detail string) *agentrewire.CtlReviewActionResult {
	return &agentrewire.CtlReviewActionResult{
		Refusal: &agentrewire.CtlReviewActionRefusal{Code: codeStr, Detail: detail},
	}
}

func mutationResultToProto(res *review_svc.MutationResult, err error, projNames map[int64]string) *agentrewire.CtlReviewActionResult {
	if err != nil {
		return errorToActionResult(err)
	}
	if res != nil && res.Review != nil {
		return &agentrewire.CtlReviewActionResult{Review: reviewSummaryToProto(*res.Review, projNames)}
	}
	return &agentrewire.CtlReviewActionResult{}
}

func errorToActionResult(err error) *agentrewire.CtlReviewActionResult {
	if r := reviewErrorToRefusal(err); r != nil {
		return &agentrewire.CtlReviewActionResult{Refusal: r}
	}
	return refusalResult("failed", err.Error())
}

func reviewErrorToRefusal(err error) *agentrewire.CtlReviewActionRefusal {
	if err == nil {
		return nil
	}
	var hostErr *review_svc.HostUnavailableError
	if errors.As(err, &hostErr) {
		return &agentrewire.CtlReviewActionRefusal{
			Code:   "host_" + string(hostErr.Reason),
			Detail: hostErr.Error(),
		}
	}
	var re *sharedreview.Error
	if errors.As(err, &re) {
		return &agentrewire.CtlReviewActionRefusal{Code: re.Code, Detail: re.Error()}
	}
	var he *httputils.Error
	if errors.As(err, &he) {
		refCode, ok := codeToRefusalCode[he.Code]
		if !ok {
			refCode = "failed"
		}
		// 错误里已格式化好的原话优先：带参数的错误码（推送失败、宿主不可用的具体原因）
		// 用 i18n.T 重新取模板会丢掉原因。
		detail := he.Msg
		if detail == "" {
			detail = i18n.T(context.Background(), he.Code)
		}
		if detail == "" {
			detail = err.Error()
		}
		return &agentrewire.CtlReviewActionRefusal{Code: refCode, Detail: detail}
	}
	return nil
}

var codeToRefusalCode = map[int]string{
	code.ReviewNothingToReview:  sharedreview.ErrNothingToReview.Code,
	code.ReviewNothingNew:       sharedreview.ErrNothingNew.Code,
	code.ReviewNeedsReason:      sharedreview.ErrNeedsReason.Code,
	code.ReviewTooMany:          sharedreview.ErrTooMany.Code,
	code.ReviewTooLarge:         sharedreview.ErrTooLarge.Code,
	code.ReviewNeedsContent:     sharedreview.ErrNeedsContent.Code,
	code.ReviewNeedsFixer:       sharedreview.ErrNeedsFixer.Code,
	code.ReviewMarksNotApproved: sharedreview.ErrMarksNotApproved.Code,
	code.ReviewStaleRound:       sharedreview.ErrStaleRound.Code,
	code.ReviewNotOpen:          sharedreview.ErrNotOpen.Code,
	code.ReviewNotReviewer:      sharedreview.ErrNotReviewer.Code,
	code.ReviewHasVerdict:       sharedreview.ErrHasVerdict.Code,
	code.ReviewLastReviewer:     sharedreview.ErrLastReviewer.Code,
	code.ReviewNoCode:           sharedreview.ErrNoCode.Code,
	code.ReviewNotApproved:      sharedreview.ErrNotApproved.Code,
	code.ReviewSourceMoved:      sharedreview.ErrSourceMoved.Code,
	code.ReviewWrongStatus:      sharedreview.ErrWrongStatus.Code,
	code.ReviewAmbiguousID:      sharedreview.ErrAmbiguousID.Code,
	code.ReviewNotFound:         sharedreview.ErrNotFound.Code,
	code.ReviewNotDraft:         "not_draft",
	code.ReviewNotAuthor:        "not_author",
	code.ReviewPushFailed:       "push_failed",
	code.ReviewHostUnavailable:  "host_unavailable",
	code.InvalidParameter:       sharedreview.ErrInvalidInput.Code,
	code.AttachmentNotFound:     "not_found",
	code.AttachmentTooLarge:     sharedreview.ErrTooLarge.Code,
	code.AttachmentHashMismatch: "hash_mismatch",
	code.AttachmentAmbiguousID:  sharedreview.ErrAmbiguousID.Code,
	code.AttachmentNotText:      "not_text",

	code.ReviewHostUnavailableDetail: "host_unavailable",
}

func protoAttachmentsToInput(in []*agentrewire.CtlAttachment) []review_svc.AttachmentRefInput {
	if len(in) == 0 {
		return nil
	}
	out := make([]review_svc.AttachmentRefInput, 0, len(in))
	for _, a := range in {
		if a == nil {
			continue
		}
		out = append(out, review_svc.AttachmentRefInput{
			SHA256: a.GetSha256(),
			Name:   a.GetName(),
			MIME:   a.GetMime(),
			Width:  int(a.GetWidth()),
			Height: int(a.GetHeight()),
		})
	}
	return out
}

func protoChecklistToShared(in []*agentrewire.CtlReviewChecklistItem) []sharedreview.ChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.ChecklistItem, 0, len(in))
	for _, it := range in {
		if it == nil {
			continue
		}
		ci := sharedreview.ChecklistItem{
			ID:     it.GetId(),
			Title:  it.GetTitle(),
			Note:   it.GetNote(),
			State:  it.GetState(),
			Reason: it.GetReason(),
		}
		for _, ev := range it.GetEvidence() {
			if ev == nil {
				continue
			}
			ci.Evidence = append(ci.Evidence, sharedreview.Evidence{
				Kind:  ev.GetKind(),
				Ref:   ev.GetRef(),
				Label: ev.GetLabel(),
			})
		}
		out = append(out, ci)
	}
	return out
}

func protoCommitsToShared(in []*agentrewire.CtlReviewCommit) []sharedreview.CommitInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]sharedreview.CommitInfo, 0, len(in))
	for _, c := range in {
		if c == nil {
			continue
		}
		out = append(out, sharedreview.CommitInfo{SHA: c.GetSha(), Subject: c.GetSubject()})
	}
	return out
}

func attachmentViewToProto(a review_svc.AttachmentView) *agentrewire.CtlAttachment {
	id := a.ID
	if id == "" && a.SHA256 != "" {
		id = sharedreview.AttachmentID(a.SHA256)
	}
	return &agentrewire.CtlAttachment{
		Id:     id,
		Sha256: a.SHA256,
		Name:   a.Name,
		Mime:   a.MIME,
		Size:   a.Size,
		Width:  int32(a.Width),
		Height: int32(a.Height),
	}
}

func attachmentViewsToProto(in []review_svc.AttachmentView) []*agentrewire.CtlAttachment {
	if len(in) == 0 {
		return nil
	}
	out := make([]*agentrewire.CtlAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, attachmentViewToProto(a))
	}
	return out
}

func commitsToProto(in []sharedreview.CommitInfo) []*agentrewire.CtlReviewCommit {
	if len(in) == 0 {
		return nil
	}
	out := make([]*agentrewire.CtlReviewCommit, 0, len(in))
	for _, c := range in {
		out = append(out, &agentrewire.CtlReviewCommit{Sha: c.SHA, Subject: c.Subject})
	}
	return out
}

func checklistItemsToProto(in []sharedreview.ChecklistItem) []*agentrewire.CtlReviewChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]*agentrewire.CtlReviewChecklistItem, 0, len(in))
	for _, it := range in {
		ci := &agentrewire.CtlReviewChecklistItem{
			Id:     it.ID,
			Title:  it.Title,
			Note:   it.Note,
			State:  it.State,
			Reason: it.Reason,
		}
		for _, ev := range it.Evidence {
			ci.Evidence = append(ci.Evidence, &agentrewire.CtlReviewChecklistEvidence{
				Kind:  ev.Kind,
				Ref:   ev.Ref,
				Label: ev.Label,
			})
		}
		out = append(out, ci)
	}
	return out
}

func checklistViewsToProto(in []sharedreview.ChecklistItemView) []*agentrewire.CtlReviewChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]*agentrewire.CtlReviewChecklistItem, 0, len(in))
	for _, v := range in {
		ci := &agentrewire.CtlReviewChecklistItem{
			Id:           v.Item.ID,
			Title:        v.Item.Title,
			Note:         v.Item.Note,
			State:        v.Item.State,
			Reason:       v.Item.Reason,
			Change:       v.Change,
			Mark:         v.EffectiveMark,
			KeptApproved: v.KeptApproved,
		}
		for _, ev := range v.Item.Evidence {
			ci.Evidence = append(ci.Evidence, &agentrewire.CtlReviewChecklistEvidence{
				Kind:  ev.Kind,
				Ref:   ev.Ref,
				Label: ev.Label,
			})
		}
		out = append(out, ci)
	}
	return out
}

func commentViewToProto(c review_svc.CommentView, agentNames map[int64]string) *agentrewire.CtlReviewComment {
	id := c.SyncID
	if id == "" && c.ID > 0 {
		id = strconv.FormatInt(c.ID, 10)
	}
	return &agentrewire.CtlReviewComment{
		Id:               id,
		ThreadId:         c.ThreadSyncID,
		ActorKind:        c.ActorKind,
		ActorAgentSyncId: c.ActorAgentSyncID,
		ActorName:        agentNames[c.ActorAgentID],
		Body:             c.Body,
		Attachments:      attachmentViewsToProto(c.Attachments),
		CreatedAt:        c.Createtime,
	}
}

func reviewSummaryToProto(s review_svc.ReviewSummary, projNames map[int64]string) *agentrewire.CtlReview {
	doc := &agentrewire.CtlReview{
		Id:            s.SyncID,
		ShortId:       s.ShortID,
		Number:        s.ID,
		Title:         s.Title,
		SourceBranch:  s.SourceBranch,
		BaseBranch:    s.BaseBranch,
		Status:        s.Status,
		Round:         int32(s.Round),
		HeadSha:       s.HeadSHA,
		ApprovedHead:  s.ApprovedHead,
		MergedSha:     s.MergedSHA,
		MergeMethod:   s.MergeMethod,
		UpstreamState: s.UpstreamState,
		UpstreamError: s.UpstreamError,
		CreatedAt:     s.Createtime,
		UpdatedAt:     s.Updatetime,
	}
	if s.ProjectID > 0 {
		doc.Project = &agentrewire.CtlReviewProject{
			Id:   strconv.FormatInt(s.ProjectID, 10),
			Name: projNames[s.ProjectID],
		}
	}
	if s.OriginKind != "" || s.OriginConversation != "" {
		doc.Origin = &agentrewire.CtlReviewOrigin{
			Kind:              s.OriginKind,
			AgentSyncId:       s.OriginAgentSyncID,
			Conversation:      s.OriginConversation,
			Title:             s.OriginTitle,
			DeviceFingerprint: string(s.OriginDeviceFingerprint),
		}
	}
	if s.HostKind != "" {
		doc.Host = &agentrewire.CtlReviewHost{
			Kind:              s.HostKind,
			DeviceFingerprint: string(s.HostDeviceFingerprint),
			Path:              s.HostPath,
		}
	}
	if s.IssueID > 0 {
		doc.Issue = &agentrewire.CtlReviewIssue{Id: strconv.FormatInt(s.IssueID, 10)}
	}
	for _, rv := range s.Reviewers {
		doc.Reviewers = append(doc.Reviewers, &agentrewire.CtlReviewReviewer{
			Kind:              rv.Kind,
			AgentSyncId:       rv.AgentSyncID,
			AgentName:         rv.AgentName,
			Conversation:      rv.Conversation,
			DeviceFingerprint: string(rv.DeviceFingerprint),
			Verdict:           rv.Verdict,
			VerdictRound:      int32(rv.VerdictRound),
		})
	}
	return doc
}

func (h *ctlHandler) agentNameMap(ctx context.Context) map[int64]string {
	out := map[int64]string{}
	if h.resources.Org == nil {
		return out
	}
	agents, err := h.resources.Org.ListAgents(ctx)
	if err != nil {
		return out
	}
	for _, a := range agents {
		out[a.GetId()] = a.GetName()
	}
	return out
}

func reviewDetailToProto(d *review_svc.ReviewDetail, projNames map[int64]string, agentNames map[int64]string) *agentrewire.CtlReview {
	doc := reviewSummaryToProto(d.Review, projNames)
	if len(d.Reviewers) > 0 {
		doc.Reviewers = nil
		for _, rv := range d.Reviewers {
			doc.Reviewers = append(doc.Reviewers, &agentrewire.CtlReviewReviewer{
				Kind:              rv.Kind,
				AgentSyncId:       rv.AgentSyncID,
				AgentName:         rv.AgentName,
				Conversation:      rv.Conversation,
				DeviceFingerprint: string(rv.DeviceFingerprint),
				Verdict:           rv.Verdict,
				VerdictRound:      int32(rv.VerdictRound),
			})
		}
	}
	for i, r := range d.Rounds {
		pr := &agentrewire.CtlReviewRound{
			Round:       int32(r.Round),
			HeadSha:     r.HeadSHA,
			BaseSha:     r.BaseSHA,
			Commits:     commitsToProto(r.Commits),
			At:          r.At,
			Note:        r.Note,
			Attachments: attachmentViewsToProto(r.Attachments),
		}
		if i == len(d.Rounds)-1 && len(d.Checklist) > 0 {
			pr.Checklist = checklistViewsToProto(d.Checklist)
		} else {
			pr.Checklist = checklistItemsToProto(r.Checklist)
		}
		doc.Rounds = append(doc.Rounds, pr)
	}
	for _, act := range d.Activities {
		doc.Activities = append(doc.Activities, &agentrewire.CtlReviewActivity{
			Id:               act.SyncID,
			Kind:             act.Kind,
			ActorKind:        act.ActorKind,
			ActorAgentSyncId: act.ActorAgentSyncID,
			At:               act.At,
			Round:            int32(act.Round),
			HeadSha:          act.HeadSHA,
			BaseSha:          act.BaseSHA,
			Commits:          commitsToProto(act.Commits),
			Verdict:          act.Verdict,
			CommentCount:     int32(act.CommentCount),
			Summary:          act.Summary,
			FixAgentSyncId:   act.FixAgentSyncID,
			MergeMethod:      act.MergeMethod,
			MergedSha:        act.MergedSHA,
			Ok:               act.OK,
			Reason:           act.Reason,
			Attachments:      attachmentViewsToProto(act.Attachments),
			ToAgentSyncId:    act.ToAgentSyncID,
		})
	}
	for _, th := range d.Threads {
		id := th.SyncID
		if id == "" && th.ID > 0 {
			id = strconv.FormatInt(th.ID, 10)
		}
		pt := &agentrewire.CtlReviewThread{
			Id:               id,
			Round:            int32(th.Round),
			Anchor:           th.Anchor,
			Path:             th.Path,
			Side:             th.Side,
			StartLine:        int32(th.StartLine),
			EndLine:          int32(th.EndLine),
			Snippet:          th.Snippet,
			Resolved:         th.Resolved,
			Draft:            th.Draft,
			CreatedAt:        th.Createtime,
			UpdatedAt:        th.Updatetime,
			AttachmentSha256: th.AttachmentSHA256,
			X:                th.X,
			Y:                th.Y,
			ItemId:           th.ItemID,
		}
		for _, c := range th.Comments {
			pt.Comments = append(pt.Comments, commentViewToProto(c, agentNames))
		}
		doc.Threads = append(doc.Threads, pt)
	}
	for _, c := range d.PlainComments {
		doc.Comments = append(doc.Comments, commentViewToProto(c, agentNames))
	}
	return doc
}
