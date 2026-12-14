package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 审阅模块的五个适配器（契约 0.3.0）。引用方向是 review → project/agent/issue，
// review_activity / review_thread / review_mark → review，
// review_comment → review + 可选 thread（空表示概览普通评论）。
//
// 两类引用的处理不一样，这是规格要求的：
//   - 项目 / 审阅 / 非空对话串是**阻塞**引用：父行先要落地（R2a），否则本行暂缓。
//   - Agent（发起者、审阅者、修改者、被请审阅者、@ 对象、对话答复者）与任务是**软**引用：
//     本机不认识时照常落地并原样保留同步标识，推送时不会把账号里的引用擦成空串。

// ── 审阅 ────────────────────────────────────────────────────────────────────

type reviewAdapter struct{ baseAdapter }

func (reviewAdapter) kind() string { return syncwire.KindReview }

func (reviewAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &review_entity.Review{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReview, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	projectSyncID := ""
	if row.ProjectID > 0 {
		project, ferr := project_repo.Project().Find(ctx, row.ProjectID)
		if ferr != nil {
			return nil, ferr
		}
		if project != nil {
			projectSyncID = syncIDOf(project.SyncMeta)
		}
	}
	originAgentSyncID, err := agentSyncIDOrRaw(ctx, row.OriginAgentID, row.OriginAgentSyncID)
	if err != nil {
		return nil, err
	}
	reviewers, err := row.Reviewers()
	if err != nil {
		return nil, err
	}
	issueSyncID, err := issueSyncIDOrRaw(ctx, row.IssueID, row.IssueSyncID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewPayload{
		ProjectSyncID:           projectSyncID,
		Title:                   row.Title,
		SourceBranch:            row.SourceBranch,
		BaseBranch:              row.BaseBranch,
		OriginKind:              row.OriginKind,
		OriginAgentSyncID:       originAgentSyncID,
		OriginConversation:      row.OriginConversation,
		OriginTitle:             row.OriginTitle,
		OriginDeviceFingerprint: string(row.OriginDeviceFingerprint),
		Reviewers:               review_entity.ReviewersToPayload(reviewers),
		HumanVerdict:            row.HumanVerdict,
		HumanVerdictRound:       row.HumanVerdictRound,
		HostKind:                row.HostKind,
		HostDeviceFingerprint:   string(row.HostDeviceFingerprint),
		HostPath:                row.HostPath,
		IssueSyncID:             issueSyncID,
		Status:                  row.ReviewStatus,
		Round:                   row.Round,
		HeadSHA:                 row.HeadSHA,
		ApprovedHead:            row.ApprovedHead,
		MergedSHA:               row.MergedSHA,
		MergeMethod:             row.MergeMethod,
		UpstreamState:           row.UpstreamState,
		UpstreamError:           row.UpstreamError,
		Createtime:              row.Createtime,
		Updatetime:              row.Updatetime,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

// refs 项目是阻塞引用，Agent 与任务都是软引用（Optional）：解析不出时留成 0 或保留原始标识，
// 本行照常落地。
func (reviewAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewPayload
	_ = json.Unmarshal(in.Payload, &p)
	out := make([]ref, 0, 3+len(p.Reviewers))
	out = append(out,
		ref{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID},
		ref{Kind: syncwire.KindAgent, SyncID: p.OriginAgentSyncID, Optional: true},
		ref{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID, Optional: true},
	)
	for _, rv := range p.Reviewers {
		if rv.AgentSyncID != "" {
			out = append(out, ref{Kind: syncwire.KindAgent, SyncID: rv.AgentSyncID, Optional: true})
		}
	}
	return out
}

func (reviewAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &review_entity.Review{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReview, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ProjectID = resolvedID(resolved, ref{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID})
	row.Title = p.Title
	row.SourceBranch, row.BaseBranch = p.SourceBranch, p.BaseBranch

	row.OriginKind = p.OriginKind
	// 同步标识先原样落下，再把本机解析得到的那一行接上（解析不出就留 0）。
	row.OriginAgentSyncID = p.OriginAgentSyncID
	row.OriginAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.OriginAgentSyncID})
	row.OriginConversation, row.OriginTitle = p.OriginConversation, p.OriginTitle
	row.OriginDeviceFingerprint = devicefp.Carrier(p.OriginDeviceFingerprint)

	if err := row.SetReviewers(review_entity.ReviewersFromPayload(p.Reviewers)); err != nil {
		return err
	}
	row.HumanVerdict = p.HumanVerdict
	row.HumanVerdictRound = p.HumanVerdictRound

	row.HostKind = p.HostKind
	row.HostDeviceFingerprint = devicefp.Carrier(p.HostDeviceFingerprint)
	row.HostPath = p.HostPath

	row.IssueSyncID = p.IssueSyncID
	row.IssueID = resolvedID(resolved, ref{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID})

	row.ReviewStatus = p.Status
	row.Round = p.Round
	row.HeadSHA, row.ApprovedHead = p.HeadSHA, p.ApprovedHead
	row.MergedSHA, row.MergeMethod = p.MergedSHA, p.MergeMethod
	row.UpstreamState, row.UpstreamError = p.UpstreamState, p.UpstreamError
	row.Createtime = p.Createtime
	row.Updatetime = p.Updatetime
	row.Status = consts.ACTIVE
	if !found {
		row.SyncID = in.SyncID
		return review_repo.Review().CreateFromSync(ctx, row)
	}
	return review_repo.Review().UpdateFromSync(ctx, row)
}

func (reviewAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReview, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return review_repo.Review().Delete(ctx, id)
}

// children 删审阅时它的动态、对话串、评论与清单标记一并落墓碑（R6）。它们凭**各自的**同步
// 标识上行，不是随审阅一起被删的隐式子行。
func (reviewAdapter) children(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReview, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	return reviewChildRows(ctx, id)
}

// cascadeLocal 本机删审阅：它与四类子行在本机一起软删（墓碑由 children 入队）。
func (reviewAdapter) cascadeLocal(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReview, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	return nil, review_repo.Review().Delete(ctx, id)
}

// reviewChildRows 取一篇审阅的四类子行。四条查询，不按对话串逐条循环。
func reviewChildRows(ctx context.Context, reviewID int64) ([]relatedRow, error) {
	activities, err := review_repo.ReviewActivity().ListUntombstonedByReview(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	threads, err := review_repo.ReviewThread().ListUntombstonedByReview(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	comments, err := review_repo.ReviewComment().ListUntombstonedByReview(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	marks, err := review_repo.ReviewMark().ListUntombstonedByReview(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	out := make([]relatedRow, 0, len(activities)+len(threads)+len(comments)+len(marks))
	for _, row := range activities {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewActivity, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range threads {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewThread, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range comments {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewComment, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range marks {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewMark, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	return keepTombstoneRows(out), nil
}

// projectReviewRows 取一个项目名下五类审阅行（审阅 + 动态 + 对话串 + 评论 + 清单标记），
// 删项目时它们一并落墓碑（R6）。五条查询全部按 project_id 的子查询展开，不按审阅逐篇循环。
func projectReviewRows(ctx context.Context, projectID int64) ([]relatedRow, error) {
	reviews, err := review_repo.Review().ListUntombstonedByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	activities, err := review_repo.ReviewActivity().ListUntombstonedByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	threads, err := review_repo.ReviewThread().ListUntombstonedByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	comments, err := review_repo.ReviewComment().ListUntombstonedByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	marks, err := review_repo.ReviewMark().ListUntombstonedByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]relatedRow, 0, len(reviews)+len(activities)+len(threads)+len(comments)+len(marks))
	for _, row := range reviews {
		out = append(out, relatedRow{
			Kind: syncwire.KindReview, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range activities {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewActivity, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range threads {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewThread, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range comments {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewComment, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	for _, row := range marks {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewMark, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	return keepTombstoneRows(out), nil
}

// keepTombstoneRows 去掉没有同步标识的行：它们上不了行。已经送达过墓碑的行由查询
// 侧的 sync_deleted_at = 0 挡掉，不必在这里再判一次。
func keepTombstoneRows(rows []relatedRow) []relatedRow {
	out := rows[:0]
	for _, row := range rows {
		if row.SyncID == "" {
			continue
		}
		out = append(out, row)
	}
	return out
}

// ── 轮次动态 ────────────────────────────────────────────────────────────────

type reviewActivityAdapter struct{ baseAdapter }

func (reviewActivityAdapter) kind() string { return syncwire.KindReviewActivity }

func (reviewActivityAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &review_entity.Activity{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewActivity, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	reviewSyncID, err := reviewSyncIDOfLocalID(ctx, row.ReviewID)
	if err != nil {
		return nil, err
	}
	if reviewSyncID == "" {
		// 审阅在本机已经不在：这条动态没有可表达的跨机引用，交给它自己的删除路径
		// 落墓碑（与 issueLabelAdapter 同一口径）。
		return nil, nil
	}
	actorSyncID, err := agentSyncIDOrRaw(ctx, row.ActorAgentID, row.ActorAgentSyncID)
	if err != nil {
		return nil, err
	}
	fixAgentSyncID, err := agentSyncIDOrRaw(ctx, row.FixAgentID, row.FixAgentSyncID)
	if err != nil {
		return nil, err
	}
	toAgentSyncID, err := agentSyncIDOrRaw(ctx, row.ToAgentID, row.ToAgentSyncID)
	if err != nil {
		return nil, err
	}
	rc, err := row.RoundContent()
	if err != nil {
		return nil, err
	}
	threadSyncIDs, err := row.ThreadSyncIDs()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewActivityPayload{
		ReviewSyncID:     reviewSyncID,
		Kind:             row.Kind,
		ActorKind:        row.ActorKind,
		ActorAgentSyncID: actorSyncID,
		At:               row.At,
		Round:            row.Round,
		Note:             rc.Note,
		Attachments:      review_entity.AttachmentsToPayload(rc.Attachments),
		Checklist:        review_entity.ChecklistToPayload(rc.Checklist),
		HeadSHA:          rc.HeadSHA,
		BaseSHA:          rc.BaseSHA,
		Commits:          review_entity.CommitsToPayload(rc.Commits),
		Verdict:          row.Verdict,
		CommentCount:     row.CommentCount,
		ThreadSyncIDs:    threadSyncIDs,
		Summary:          row.Summary,
		FixAgentSyncID:   fixAgentSyncID,
		ToAgentSyncID:    toAgentSyncID,
		MergeMethod:      row.MergeMethod,
		MergedSHA:        row.MergedSHA,
		OK:               row.OK,
		Reason:           row.Reason,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

func (reviewActivityAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewActivityPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID, Optional: true},
		{Kind: syncwire.KindAgent, SyncID: p.FixAgentSyncID, Optional: true},
		{Kind: syncwire.KindAgent, SyncID: p.ToAgentSyncID, Optional: true},
	}
}

func (reviewActivityAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewActivityPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reviewID := resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	if reviewID == 0 {
		return errRefMissing
	}
	row := &review_entity.Activity{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewActivity, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID = reviewID
	row.Kind, row.ActorKind = p.Kind, p.ActorKind
	row.ActorAgentSyncID = p.ActorAgentSyncID
	row.ActorAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID})
	row.At, row.Round = p.At, p.Round
	row.Note = p.Note
	if err := row.SetAttachments(review_entity.AttachmentsFromPayload(p.Attachments)); err != nil {
		return err
	}
	if err := row.SetChecklist(review_entity.ChecklistFromPayload(p.Checklist)); err != nil {
		return err
	}
	row.HeadSHA, row.BaseSHA = p.HeadSHA, p.BaseSHA
	if err := row.SetCommits(review_entity.CommitsFromPayload(p.Commits)); err != nil {
		return err
	}
	row.Verdict, row.CommentCount, row.Summary = p.Verdict, p.CommentCount, p.Summary
	if err := row.SetThreadSyncIDs(p.ThreadSyncIDs); err != nil {
		return err
	}
	row.FixAgentSyncID = p.FixAgentSyncID
	row.FixAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.FixAgentSyncID})
	row.ToAgentSyncID = p.ToAgentSyncID
	row.ToAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ToAgentSyncID})
	row.MergeMethod, row.MergedSHA = p.MergeMethod, p.MergedSHA
	row.OK, row.Reason = p.OK, p.Reason
	row.Status = consts.ACTIVE
	row.SyncID = in.SyncID
	if !found {
		return review_repo.ReviewActivity().Append(ctx, row)
	}
	// 动态仅追加：本地没有改一条动态的入口，这里是唯一能覆盖已有行的地方。
	return review_repo.ReviewActivity().UpsertFromSync(ctx, row)
}

func (reviewActivityAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewActivity, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return review_repo.ReviewActivity().Delete(ctx, id)
}

// ── 对话串 ──────────────────────────────────────────────────────────────────

type reviewThreadAdapter struct{ baseAdapter }

func (reviewThreadAdapter) kind() string { return syncwire.KindReviewThread }

func (reviewThreadAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &review_entity.Thread{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewThread, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	reviewSyncID, err := reviewSyncIDOfLocalID(ctx, row.ReviewID)
	if err != nil {
		return nil, err
	}
	if reviewSyncID == "" {
		return nil, nil
	}
	chatReplyAgentSyncID, err := agentSyncIDOrRaw(ctx, row.ChatReplyAgentID, row.ChatReplyAgentSyncID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewThreadPayload{
		ReviewSyncID:          reviewSyncID,
		Round:                 row.Round,
		Anchor:                row.Anchor,
		Path:                  row.Path,
		AttachmentSHA256:      row.AttachmentSHA256,
		Side:                  row.Side,
		StartLine:             row.StartLine,
		EndLine:               row.EndLine,
		X:                     row.X,
		Y:                     row.Y,
		ItemID:                row.ItemID,
		Snippet:               row.Snippet,
		Resolved:              row.Resolved,
		Draft:                 row.Draft,
		ChatReplyConversation: row.ChatReplyConversation,
		ChatReplyMessage:      row.ChatReplyMessage,
		ChatReplyAgentSyncID:  chatReplyAgentSyncID,
		ChatReplyAt:           row.ChatReplyAt,
		Createtime:            row.Createtime,
		Updatetime:            row.Updatetime,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

func (reviewThreadAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewThreadPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.ChatReplyAgentSyncID, Optional: true},
	}
}

func (reviewThreadAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewThreadPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reviewID := resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	if reviewID == 0 {
		return errRefMissing
	}
	row := &review_entity.Thread{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewThread, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID = reviewID
	row.Round = p.Round
	row.Anchor = p.Anchor
	row.Path = p.Path
	row.AttachmentSHA256 = p.AttachmentSHA256
	row.Side = p.Side
	row.StartLine, row.EndLine = p.StartLine, p.EndLine
	row.X, row.Y = p.X, p.Y
	row.ItemID = p.ItemID
	row.Snippet = p.Snippet
	row.Resolved, row.Draft = p.Resolved, p.Draft
	row.ChatReplyConversation = p.ChatReplyConversation
	row.ChatReplyMessage = p.ChatReplyMessage
	row.ChatReplyAgentSyncID = p.ChatReplyAgentSyncID
	row.ChatReplyAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ChatReplyAgentSyncID})
	row.ChatReplyAt = p.ChatReplyAt
	row.Createtime = p.Createtime
	row.Updatetime = p.Updatetime
	row.Status = consts.ACTIVE
	if !found {
		row.SyncID = in.SyncID
		return review_repo.ReviewThread().CreateFromSync(ctx, row)
	}
	return review_repo.ReviewThread().UpdateFromSync(ctx, row)
}

func (reviewThreadAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewThread, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	// 删对话串连同它的评论（仓储级联）：留着评论就是一批指向已消失对话串的孤儿。
	return review_repo.ReviewThread().Delete(ctx, id)
}

// children 删对话串（草稿）时它的评论一并落墓碑（R6）。
func (reviewThreadAdapter) children(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewThread, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	comments, err := review_repo.ReviewComment().ListUntombstonedByThread(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]relatedRow, 0, len(comments))
	for _, row := range comments {
		out = append(out, relatedRow{
			Kind: syncwire.KindReviewComment, LocalID: row.ID,
			SyncID: row.SyncID, Version: row.SyncVersion,
		})
	}
	return keepTombstoneRows(out), nil
}

// cascadeLocal 本机删对话串：它的评论一起软删。
func (reviewThreadAdapter) cascadeLocal(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewThread, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	return nil, review_repo.ReviewComment().DeleteByThread(ctx, id)
}

// ── 评论 ────────────────────────────────────────────────────────────────────

type reviewCommentAdapter struct{ baseAdapter }

func (reviewCommentAdapter) kind() string { return syncwire.KindReviewComment }

func (reviewCommentAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &review_entity.Comment{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewComment, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	reviewSyncID, err := reviewSyncIDOfLocalID(ctx, row.ReviewID)
	if err != nil {
		return nil, err
	}
	if reviewSyncID == "" {
		return nil, nil
	}
	threadSyncID := ""
	if row.ThreadID > 0 {
		threadSyncID, err = threadSyncIDOfLocalID(ctx, row.ThreadID)
		if err != nil {
			return nil, err
		}
		if threadSyncID == "" {
			// 对话串已在本机删除：不要把孤儿回复当成概览普通评论推上去。
			return nil, nil
		}
	}
	actorSyncID, err := agentSyncIDOrRaw(ctx, row.ActorAgentID, row.ActorAgentSyncID)
	if err != nil {
		return nil, err
	}
	atts, err := row.Attachments()
	if err != nil {
		return nil, err
	}
	toAgents, err := row.ToAgentSyncIDs()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewCommentPayload{
		ReviewSyncID:          reviewSyncID,
		ThreadSyncID:          threadSyncID,
		ActorKind:             row.ActorKind,
		ActorAgentSyncID:      actorSyncID,
		Body:                  row.Body,
		Attachments:           review_entity.AttachmentsToPayload(atts),
		ToAgentSyncIDs:        toAgents,
		DeliveredConversation: row.DeliveredConversation,
		DeliveredQueueID:      row.DeliveredQueueID,
		Createtime:            row.Createtime,
	})
	if err != nil {
		return nil, err
	}
	updatedAt := row.Updatetime
	if updatedAt == 0 {
		updatedAt = row.Createtime
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: updatedAt,
		Payload:   payload,
	}, nil
}

// refs 审阅是阻塞引用；若挂在对话串下，对话串也是阻塞引用（ThreadSyncID 为空则是概览普通评论，
// 引擎自动忽略空引用）。操作者与 @ 对象均为软引用。
func (reviewCommentAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewCommentPayload
	_ = json.Unmarshal(in.Payload, &p)
	out := make([]ref, 0, 3+len(p.ToAgentSyncIDs))
	out = append(out,
		ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID},
		ref{Kind: syncwire.KindReviewThread, SyncID: p.ThreadSyncID},
		ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID, Optional: true},
	)
	for _, id := range p.ToAgentSyncIDs {
		if id != "" {
			out = append(out, ref{Kind: syncwire.KindAgent, SyncID: id, Optional: true})
		}
	}
	return out
}

func (reviewCommentAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewCommentPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reviewID := resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	threadID := resolvedID(resolved, ref{Kind: syncwire.KindReviewThread, SyncID: p.ThreadSyncID})
	if reviewID == 0 || (p.ThreadSyncID != "" && threadID == 0) {
		return errRefMissing
	}
	row := &review_entity.Comment{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewComment, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID, row.ThreadID = reviewID, threadID
	row.ActorKind = p.ActorKind
	row.ActorAgentSyncID = p.ActorAgentSyncID
	row.ActorAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID})
	row.Body = p.Body
	if err := row.SetAttachments(review_entity.AttachmentsFromPayload(p.Attachments)); err != nil {
		return err
	}
	if err := row.SetToAgentSyncIDs(p.ToAgentSyncIDs); err != nil {
		return err
	}
	row.DeliveredConversation = p.DeliveredConversation
	row.DeliveredQueueID = p.DeliveredQueueID
	row.Createtime = p.Createtime
	if in.UpdatedAt > 0 {
		row.Updatetime = in.UpdatedAt
	} else {
		row.Updatetime = p.Createtime
	}
	row.Status = consts.ACTIVE
	if !found {
		row.SyncID = in.SyncID
		return review_repo.ReviewComment().CreateFromSync(ctx, row)
	}
	return review_repo.ReviewComment().UpdateFromSync(ctx, row)
}

func (reviewCommentAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewComment, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return review_repo.ReviewComment().Delete(ctx, id)
}

// ── 清单标记 ────────────────────────────────────────────────────────────────

type reviewMarkAdapter struct{ baseAdapter }

func (reviewMarkAdapter) kind() string { return syncwire.KindReviewMark }

func (reviewMarkAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &review_entity.Mark{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewMark, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	reviewSyncID, err := reviewSyncIDOfLocalID(ctx, row.ReviewID)
	if err != nil {
		return nil, err
	}
	if reviewSyncID == "" {
		return nil, nil
	}
	actorSyncID, err := agentSyncIDOrRaw(ctx, row.ActorAgentID, row.ActorAgentSyncID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewMarkPayload{
		ReviewSyncID:     reviewSyncID,
		Round:            row.Round,
		ItemID:           row.ItemID,
		ActorKind:        row.ActorKind,
		ActorAgentSyncID: actorSyncID,
		Mark:             row.Mark,
		Draft:            row.Draft,
		Createtime:       row.Createtime,
		Updatetime:       row.Updatetime,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID:    row.SyncID,
		UpdatedAt: row.Updatetime,
		Payload:   payload,
	}, nil
}

func (reviewMarkAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewMarkPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID, Optional: true},
	}
}

func (reviewMarkAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewMarkPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reviewID := resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	if reviewID == 0 {
		return errRefMissing
	}
	row := &review_entity.Mark{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewMark, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID = reviewID
	row.Round = p.Round
	row.ItemID = p.ItemID
	row.ActorKind = p.ActorKind
	row.ActorAgentSyncID = p.ActorAgentSyncID
	row.ActorAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID})
	row.Mark = p.Mark
	row.Draft = p.Draft
	row.Createtime = p.Createtime
	row.Updatetime = p.Updatetime
	row.Status = consts.ACTIVE
	if !found {
		row.SyncID = in.SyncID
		return review_repo.ReviewMark().CreateFromSync(ctx, row)
	}
	return review_repo.ReviewMark().UpdateFromSync(ctx, row)
}

func (reviewMarkAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewMark, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return review_repo.ReviewMark().Delete(ctx, id)
}

// ── 引用翻译 ────────────────────────────────────────────────────────────────

// agentSyncIDOrRaw 优先按本地 ID 取那一行当前的同步标识；本地 ID 为 0 或那一行已经
// 不在时退回原样保留的标识——本机不认识那个 Agent，不等于账号里没有它。
func agentSyncIDOrRaw(ctx context.Context, localID int64, raw string) (string, error) {
	if localID <= 0 {
		return raw, nil
	}
	syncID, err := agentSyncIDOfLocalID(ctx, localID)
	if err != nil || syncID == "" {
		return raw, err
	}
	return syncID, nil
}

// issueSyncIDOrRaw 与 agentSyncIDOrRaw 同一条规矩：任务在别的机器上可能还没落地，
// 本机那一行也可能已经被删（此时关联早该被清掉，raw 是最后的依据）。
func issueSyncIDOrRaw(ctx context.Context, localID int64, raw string) (string, error) {
	if localID <= 0 {
		return raw, nil
	}
	row, err := issue_repo.Issue().Find(ctx, localID)
	if err != nil {
		return "", err
	}
	if row == nil {
		return raw, nil
	}
	return syncIDOf(row.SyncMeta), nil
}

// reviewSyncIDOfLocalID 取一篇审阅的同步标识；本地 ID 为 0 或行已不在时返回空串。
func reviewSyncIDOfLocalID(ctx context.Context, localID int64) (string, error) {
	if localID <= 0 {
		return "", nil
	}
	row, err := review_repo.Review().Find(ctx, localID)
	if err != nil || row == nil {
		return "", err
	}
	return syncIDOf(row.SyncMeta), nil
}

func threadSyncIDOfLocalID(ctx context.Context, localID int64) (string, error) {
	if localID <= 0 {
		return "", nil
	}
	row, err := review_repo.ReviewThread().Find(ctx, localID)
	if err != nil || row == nil {
		return "", err
	}
	return syncIDOf(row.SyncMeta), nil
}
