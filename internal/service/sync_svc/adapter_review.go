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
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 审阅模块的四个适配器（契约 0.3.0）。引用方向是 review → project/agent/issue，
// review_activity / review_thread → review，review_comment → review + (thread | activity)。
//
// 两类引用的处理不一样，这是规格要求的：
//   - 项目是**阻塞**引用：审阅属于哪个项目先要落地（R2a），否则这一篇根本挂不到
//     项目树上。
//   - Agent 与任务是**软**引用：本机不认识那个 Agent / 任务时审阅照常落下来，行上
//     原样保留源端给的同步标识。只留本地 ID、推送时再按本地行翻同步标识的话，一次
//     上行就会把账号里的引用擦成空串。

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
	reviewerAgentSyncID, err := agentSyncIDOrRaw(ctx, row.ReviewerAgentID, row.ReviewerAgentSyncID)
	if err != nil {
		return nil, err
	}
	issueSyncID, err := issueSyncIDOrRaw(ctx, row.IssueID, row.IssueSyncID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewPayload{
		ProjectSyncID:             projectSyncID,
		Title:                     row.Title,
		Description:               row.Description,
		SourceBranch:              row.SourceBranch,
		BaseBranch:                row.BaseBranch,
		OriginKind:                row.OriginKind,
		OriginAgentSyncID:         originAgentSyncID,
		OriginConversation:        row.OriginConversation,
		OriginTitle:               row.OriginTitle,
		OriginDeviceFingerprint:   string(row.OriginDeviceFingerprint),
		ReviewerKind:              row.ReviewerKind,
		ReviewerAgentSyncID:       reviewerAgentSyncID,
		ReviewerConversation:      row.ReviewerConversation,
		ReviewerDeviceFingerprint: string(row.ReviewerDeviceFingerprint),
		HostKind:                  row.HostKind,
		HostDeviceFingerprint:     string(row.HostDeviceFingerprint),
		HostPath:                  row.HostPath,
		IssueSyncID:               issueSyncID,
		Status:                    row.ReviewStatus,
		Round:                     row.Round,
		HeadSHA:                   row.HeadSHA,
		ApprovedHead:              row.ApprovedHead,
		MergedSHA:                 row.MergedSHA,
		MergeMethod:               row.MergeMethod,
		UpstreamState:             row.UpstreamState,
		UpstreamError:             row.UpstreamError,
		HumanVerdictRound:         row.HumanVerdictRound,
		Createtime:                row.Createtime,
		Updatetime:                row.Updatetime,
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

// refs 项目是阻塞引用，Agent 与任务都是软引用（Optional）：解析不出时留成 0，
// 本行照常落地。
func (reviewAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindProject, SyncID: p.ProjectSyncID},
		{Kind: syncwire.KindAgent, SyncID: p.OriginAgentSyncID, Optional: true},
		{Kind: syncwire.KindAgent, SyncID: p.ReviewerAgentSyncID, Optional: true},
		{Kind: syncwire.KindIssue, SyncID: p.IssueSyncID, Optional: true},
	}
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
	row.Title, row.Description = p.Title, p.Description
	row.SourceBranch, row.BaseBranch = p.SourceBranch, p.BaseBranch

	row.OriginKind = p.OriginKind
	// 同步标识先原样落下，再把本机解析得到的那一行接上（解析不出就留 0）。
	row.OriginAgentSyncID = p.OriginAgentSyncID
	row.OriginAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.OriginAgentSyncID})
	row.OriginConversation, row.OriginTitle = p.OriginConversation, p.OriginTitle
	row.OriginDeviceFingerprint = devicefp.Carrier(p.OriginDeviceFingerprint)

	row.ReviewerKind = p.ReviewerKind
	row.ReviewerAgentSyncID = p.ReviewerAgentSyncID
	row.ReviewerAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ReviewerAgentSyncID})
	row.ReviewerConversation = p.ReviewerConversation
	row.ReviewerDeviceFingerprint = devicefp.Carrier(p.ReviewerDeviceFingerprint)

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
	row.HumanVerdictRound = p.HumanVerdictRound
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

// children 删审阅时它的动态、对话串、评论一并落墓碑（R6）。它们凭**各自的**同步
// 标识上行，不是随审阅一起被删的隐式子行。
func (reviewAdapter) children(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReview, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	return reviewChildRows(ctx, id)
}

// cascadeLocal 本机删审阅：它与三类子行在本机一起软删（墓碑由 children 入队）。
func (reviewAdapter) cascadeLocal(ctx context.Context, syncID string) ([]relatedRow, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReview, syncID)
	if err != nil || id == 0 {
		return nil, err
	}
	return nil, review_repo.Review().Delete(ctx, id)
}

// reviewChildRows 取一篇审阅的三类子行。三条查询，不按对话串逐条循环。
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
	out := make([]relatedRow, 0, len(activities)+len(threads)+len(comments))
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
	return keepTombstoneRows(out), nil
}

// projectReviewRows 取一个项目名下四类审阅行（审阅 + 动态 + 对话串 + 评论），删项目
// 时它们一并落墓碑（R6）。四条查询全部按 project_id 的子查询展开，不按审阅逐篇循环。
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
	out := make([]relatedRow, 0, len(reviews)+len(activities)+len(threads)+len(comments))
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
	commits := row.Commits()
	payloadCommits := make([]syncwire.ReviewCommitPayload, 0, len(commits))
	for _, c := range commits {
		payloadCommits = append(payloadCommits, syncwire.ReviewCommitPayload{SHA: c.SHA, Subject: c.Subject})
	}
	payload, err := json.Marshal(syncwire.ReviewActivityPayload{
		ReviewSyncID:     reviewSyncID,
		Kind:             row.Kind,
		ActorKind:        row.ActorKind,
		ActorAgentSyncID: actorSyncID,
		At:               row.At,
		Round:            row.Round,
		HeadSHA:          row.HeadSHA,
		BaseSHA:          row.BaseSHA,
		Commits:          payloadCommits,
		Verdict:          row.Verdict,
		CommentCount:     row.CommentCount,
		Summary:          row.Summary,
		FixAgentSyncID:   fixAgentSyncID,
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
	}
}

func (reviewActivityAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewActivityPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &review_entity.Activity{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewActivity, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID = resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	row.Kind, row.ActorKind = p.Kind, p.ActorKind
	row.ActorAgentSyncID = p.ActorAgentSyncID
	row.ActorAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID})
	row.At, row.Round = p.At, p.Round
	row.HeadSHA, row.BaseSHA = p.HeadSHA, p.BaseSHA
	commits := make([]sharedreview.CommitInfo, 0, len(p.Commits))
	for _, c := range p.Commits {
		commits = append(commits, sharedreview.CommitInfo{SHA: c.SHA, Subject: c.Subject})
	}
	row.SetCommits(commits)
	row.Verdict, row.CommentCount, row.Summary = p.Verdict, p.CommentCount, p.Summary
	row.FixAgentSyncID = p.FixAgentSyncID
	row.FixAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.FixAgentSyncID})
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
	payload, err := json.Marshal(syncwire.ReviewThreadPayload{
		ReviewSyncID: reviewSyncID,
		Round:        row.Round,
		Path:         row.Path,
		Side:         row.Side,
		StartLine:    row.StartLine,
		EndLine:      row.EndLine,
		Snippet:      row.Snippet,
		Resolved:     row.Resolved,
		Draft:        row.Draft,
		Createtime:   row.Createtime,
		Updatetime:   row.Updatetime,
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
	return []ref{{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID}}
}

func (reviewThreadAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewThreadPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &review_entity.Thread{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewThread, in.SyncID, row)
	if err != nil {
		return err
	}
	row.ReviewID = resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	row.Round = p.Round
	row.Path, row.Side = p.Path, p.Side
	row.StartLine, row.EndLine = p.StartLine, p.EndLine
	row.Snippet = p.Snippet
	row.Resolved, row.Draft = p.Resolved, p.Draft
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
	threadSyncID, err := threadSyncIDOfLocalID(ctx, row.ThreadID)
	if err != nil {
		return nil, err
	}
	activitySyncID, err := activitySyncIDOfLocalID(ctx, row.ActivityID)
	if err != nil {
		return nil, err
	}
	actorSyncID, err := agentSyncIDOrRaw(ctx, row.ActorAgentID, row.ActorAgentSyncID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ReviewCommentPayload{
		ReviewSyncID:     reviewSyncID,
		ThreadSyncID:     threadSyncID,
		ActivitySyncID:   activitySyncID,
		ActorKind:        row.ActorKind,
		ActorAgentSyncID: actorSyncID,
		Body:             row.Body,
		Createtime:       row.Createtime,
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

// refs 评论挂在对话串或整体意见动态上，两者都是阻塞引用：父行还没落地时这一条
// 暂缓（R2a），不写悬空引用。
func (reviewCommentAdapter) refs(in *inbound) []ref {
	var p syncwire.ReviewCommentPayload
	_ = json.Unmarshal(in.Payload, &p)
	return []ref{
		{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID},
		{Kind: syncwire.KindReviewThread, SyncID: p.ThreadSyncID},
		{Kind: syncwire.KindReviewActivity, SyncID: p.ActivitySyncID},
		{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID, Optional: true},
	}
}

func (reviewCommentAdapter) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	var p syncwire.ReviewCommentPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	reviewID := resolvedID(resolved, ref{Kind: syncwire.KindReview, SyncID: p.ReviewSyncID})
	threadID := resolvedID(resolved, ref{Kind: syncwire.KindReviewThread, SyncID: p.ThreadSyncID})
	activityID := resolvedID(resolved, ref{Kind: syncwire.KindReviewActivity, SyncID: p.ActivitySyncID})
	if reviewID == 0 || (threadID == 0 && activityID == 0) {
		return errRefMissing
	}
	row := &review_entity.Comment{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindReviewComment, in.SyncID, row)
	if err != nil {
		return err
	}
	if !found {
		row.ReviewID, row.ThreadID, row.ActivityID = reviewID, threadID, activityID
		row.ActorKind = p.ActorKind
		row.ActorAgentSyncID = p.ActorAgentSyncID
		row.ActorAgentID = resolvedID(resolved, ref{Kind: syncwire.KindAgent, SyncID: p.ActorAgentSyncID})
		row.Body = p.Body
		row.Createtime = p.Createtime
		row.Updatetime = p.Createtime
		row.Status = consts.ACTIVE
		row.SyncID = in.SyncID
		return review_repo.ReviewComment().CreateFromSync(ctx, row)
	}
	// 草稿对话串的首条评论可编辑正文；同一版本重放且正文未变时保持无副作用。
	if row.Body == p.Body {
		return nil
	}
	return review_repo.ReviewComment().UpdateBody(ctx, row.ID, p.Body)
}

func (reviewCommentAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindReviewComment, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return review_repo.ReviewComment().Delete(ctx, id)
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

func activitySyncIDOfLocalID(ctx context.Context, localID int64) (string, error) {
	if localID <= 0 {
		return "", nil
	}
	row, err := review_repo.ReviewActivity().Find(ctx, localID)
	if err != nil || row == nil {
		return "", err
	}
	return syncIDOf(row.SyncMeta), nil
}
