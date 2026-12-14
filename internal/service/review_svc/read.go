package review_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func (s *reviewSvc) List(ctx context.Context, req *ListRequest) (*ListResponse, error) {
	if req == nil {
		req = &ListRequest{}
	}
	_, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}

	baseFilter := review_repo.ListFilter{
		ProjectID:  req.ProjectID,
		ProjectIDs: req.ProjectIDs,
		HasCode:    req.HasCode,
		OriginKind: strings.TrimSpace(req.OriginKind),
	}

	allRows, err := review_repo.Review().List(ctx, baseFilter)
	if err != nil {
		return nil, err
	}
	counts, err := review_repo.Review().StatusCounts(ctx, baseFilter)
	if err != nil {
		return nil, err
	}
	if counts == nil {
		counts = map[string]int64{}
	}

	reviewIDs := make([]int64, 0, len(allRows))
	var syncIDs []string
	var localIDs []int64
	for _, r := range allRows {
		reviewIDs = append(reviewIDs, r.ID)
		sIDs, lIDs := collectReviewAgentRefs(r)
		syncIDs = append(syncIDs, sIDs...)
		localIDs = append(localIDs, lIDs...)
	}

	participated, err := review_repo.Review().UserParticipatedReviewIDs(ctx, reviewIDs)
	if err != nil {
		return nil, err
	}
	unresolved, err := review_repo.ReviewThread().UnresolvedCounts(ctx, reviewIDs)
	if err != nil {
		return nil, err
	}
	unseen, err := review_repo.Review().UnseenChecklistCounts(ctx, reviewIDs, sharedActor)
	if err != nil {
		return nil, err
	}
	roundActs, err := review_repo.ReviewActivity().ListRoundsByReviews(ctx, reviewIDs)
	if err != nil {
		return nil, err
	}
	latestRoundByReview := make(map[int64]*review_entity.Activity, len(allRows))
	for _, a := range roundActs {
		if a != nil {
			latestRoundByReview[a.ReviewID] = a
		}
	}

	draftCountByReview := map[int64]int{}
	if sharedActor.Kind == sharedreview.ActorUser {
		drafts, err := review_repo.ReviewThread().ListDrafts(ctx, 0)
		if err != nil {
			return nil, err
		}
		for _, d := range drafts {
			if d != nil {
				draftCountByReview[d.ReviewID]++
			}
		}
	}

	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	kw := strings.ToLower(strings.TrimSpace(req.Keyword))
	statusFilter := strings.TrimSpace(req.Status)
	statusSet := make(map[string]struct{}, len(req.Statuses))
	for _, st := range req.Statuses {
		if st = strings.TrimSpace(st); st != "" {
			statusSet[st] = struct{}{}
		}
	}
	wantNeedsMe := req.NeedsMe || statusFilter == "needs_me"

	var needsMeCount int64
	items := make([]*ReviewSummary, 0, len(allRows))
	for _, r := range allRows {
		attCount, chkCount := 0, 0
		if lr := latestRoundByReview[r.ID]; lr != nil {
			if rc, rcErr := lr.RoundContent(); rcErr == nil {
				attCount = len(rc.Attachments)
				chkCount = len(rc.Checklist)
			}
		}
		summary := s.buildReviewSummary(
			r,
			resolvedAgents,
			agentNames,
			participated[r.ID],
			unresolved[r.ID],
			draftCountByReview[r.ID],
			unseen[r.ID],
			attCount,
			chkCount,
		)
		if summary.NeedsMe {
			needsMeCount++
		}
		if wantNeedsMe && !summary.NeedsMe {
			continue
		}
		if statusFilter != "" && statusFilter != "all" && statusFilter != "needs_me" && summary.Status != statusFilter {
			continue
		}
		if len(statusSet) > 0 {
			if _, ok := statusSet[summary.Status]; !ok {
				continue
			}
		}
		if kw != "" && !matchesReviewKeyword(summary, kw) {
			continue
		}
		items = append(items, summary)
	}

	return &ListResponse{
		Items:        items,
		StatusCounts: counts,
		NeedsMeCount: needsMeCount,
	}, nil
}

func matchesReviewKeyword(r *ReviewSummary, kw string) bool {
	return strings.Contains(strings.ToLower(r.Title), kw) ||
		strings.Contains(strings.ToLower(r.ShortID), kw) ||
		strings.Contains(strings.ToLower(r.SourceBranch), kw) ||
		strings.Contains(strings.ToLower(r.BaseBranch), kw)
}

func (s *reviewSvc) Get(ctx context.Context, req *GetRequest) (*ReviewDetail, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	_, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	row, err := s.resolveReview(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	acts, err := review_repo.ReviewActivity().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	threads, err := review_repo.ReviewThread().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	comments, err := review_repo.ReviewComment().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	marks, err := review_repo.ReviewMark().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}

	syncIDs, localIDs := collectReviewAgentRefs(row)
	for _, a := range acts {
		if a.ActorAgentSyncID != "" {
			syncIDs = append(syncIDs, a.ActorAgentSyncID)
		}
		if a.ActorAgentID > 0 {
			localIDs = append(localIDs, a.ActorAgentID)
		}
		if a.FixAgentSyncID != "" {
			syncIDs = append(syncIDs, a.FixAgentSyncID)
		}
		if a.FixAgentID > 0 {
			localIDs = append(localIDs, a.FixAgentID)
		}
		if a.ToAgentSyncID != "" {
			syncIDs = append(syncIDs, a.ToAgentSyncID)
		}
		if a.ToAgentID > 0 {
			localIDs = append(localIDs, a.ToAgentID)
		}
	}
	for _, c := range comments {
		if c.ActorAgentSyncID != "" {
			syncIDs = append(syncIDs, c.ActorAgentSyncID)
		}
		if c.ActorAgentID > 0 {
			localIDs = append(localIDs, c.ActorAgentID)
		}
	}
	for _, t := range threads {
		if t.ChatReplyAgentSyncID != "" {
			syncIDs = append(syncIDs, t.ChatReplyAgentSyncID)
		}
		if t.ChatReplyAgentID > 0 {
			localIDs = append(localIDs, t.ChatReplyAgentID)
		}
	}
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)

	var rounds []RoundView
	var roundChecklists []sharedreview.RoundChecklist
	var prevAtts []sharedreview.Attachment
	activities := make([]ActivityView, 0, len(acts))
	userParticipated := false

	for _, a := range acts {
		if a.ActorKind == sharedreview.ActorUser {
			userParticipated = true
		}
		atts, _ := a.Attachments()
		commits, _ := a.Commits()
		threadSyncIDs, _ := a.ThreadSyncIDs()
		checklist, _ := a.Checklist()

		activities = append(activities, ActivityView{
			ID:               a.ID,
			SyncID:           a.SyncID,
			Kind:             a.Kind,
			ActorKind:        a.ActorKind,
			ActorAgentID:     review_entity.ResolveAgentID(a.ActorAgentID, a.ActorAgentSyncID, resolvedAgents),
			ActorAgentSyncID: a.ActorAgentSyncID,
			At:               a.At,
			Round:            a.Round,
			Note:             a.Note,
			Attachments:      s.toAttachmentViews(ctx, atts),
			HeadSHA:          a.HeadSHA,
			BaseSHA:          a.BaseSHA,
			Commits:          commits,
			Verdict:          a.Verdict,
			CommentCount:     a.CommentCount,
			ThreadSyncIDs:    threadSyncIDs,
			Summary:          a.Summary,
			FixAgentID:       review_entity.ResolveAgentID(a.FixAgentID, a.FixAgentSyncID, resolvedAgents),
			FixAgentSyncID:   a.FixAgentSyncID,
			ToAgentID:        review_entity.ResolveAgentID(a.ToAgentID, a.ToAgentSyncID, resolvedAgents),
			ToAgentSyncID:    a.ToAgentSyncID,
			MergeMethod:      a.MergeMethod,
			MergedSHA:        a.MergedSHA,
			OK:               a.OK,
			Reason:           a.Reason,
		})

		if a.IsRound() {
			diffEntries := sharedreview.ManifestDiff(prevAtts, atts)
			diffViews := make([]ManifestDiffView, 0, len(diffEntries))
			for _, de := range diffEntries {
				av := s.toAttachmentViews(ctx, []sharedreview.Attachment{de.Attachment})[0]
				var prevView *AttachmentView
				if de.Prev != nil {
					pv := s.toAttachmentViews(ctx, []sharedreview.Attachment{*de.Prev})[0]
					prevView = &pv
				}
				diffViews = append(diffViews, ManifestDiffView{
					Attachment: av,
					Prev:       prevView,
					Change:     de.Change,
				})
			}
			rounds = append(rounds, RoundView{
				Round:            a.Round,
				At:               a.At,
				ActorKind:        a.ActorKind,
				ActorAgentID:     review_entity.ResolveAgentID(a.ActorAgentID, a.ActorAgentSyncID, resolvedAgents),
				ActorAgentSyncID: a.ActorAgentSyncID,
				Note:             a.Note,
				Attachments:      s.toAttachmentViews(ctx, atts),
				ManifestDiff:     diffViews,
				Checklist:        checklist,
				HeadSHA:          a.HeadSHA,
				BaseSHA:          a.BaseSHA,
				Commits:          commits,
			})
			roundChecklists = append(roundChecklists, sharedreview.RoundChecklist{
				Round: a.Round,
				Items: checklist,
			})
			prevAtts = atts
		}
	}

	// 草稿标记仅对用户可见：agent 的 Get 不返回草稿标记。
	sharedMarks := make([]sharedreview.Mark, 0, len(marks))
	for _, m := range marks {
		if m.ActorKind == sharedreview.ActorUser {
			userParticipated = true
		}
		if m.Draft && sharedActor.Kind != sharedreview.ActorUser {
			continue
		}
		sharedMarks = append(sharedMarks, m.ToShared())
	}
	checklistView := sharedreview.ChecklistView(roundChecklists, sharedMarks, sharedActor)

	threadSyncByID := make(map[int64]string, len(threads))
	for _, t := range threads {
		threadSyncByID[t.ID] = t.SyncID
	}
	commentsByThread := make(map[int64][]CommentView, len(threads))
	var plainComments []CommentView
	for _, c := range comments {
		if c.ActorKind == sharedreview.ActorUser {
			userParticipated = true
		}
		atts, _ := c.Attachments()
		toAgents, _ := c.ToAgentSyncIDs()
		cv := CommentView{
			ID:                    c.ID,
			SyncID:                c.SyncID,
			ReviewID:              c.ReviewID,
			ThreadID:              c.ThreadID,
			ThreadSyncID:          threadSyncByID[c.ThreadID],
			ActorKind:             c.ActorKind,
			ActorAgentID:          review_entity.ResolveAgentID(c.ActorAgentID, c.ActorAgentSyncID, resolvedAgents),
			ActorAgentSyncID:      c.ActorAgentSyncID,
			Body:                  c.Body,
			Attachments:           s.toAttachmentViews(ctx, atts),
			ToAgentSyncIDs:        toAgents,
			DeliveredConversation: c.DeliveredConversation,
			DeliveredQueueID:      c.DeliveredQueueID,
			Createtime:            c.Createtime,
		}
		if c.IsPlain() {
			plainComments = append(plainComments, cv)
		} else {
			commentsByThread[c.ThreadID] = append(commentsByThread[c.ThreadID], cv)
		}
	}

	// 草稿对话串仅对用户可见：agent 的 Get 绝不返回草稿。
	threadViews := make([]ThreadView, 0, len(threads))
	var unresolvedCount int64
	draftCount := 0
	for _, t := range threads {
		if t.Draft {
			if sharedActor.Kind != sharedreview.ActorUser {
				continue
			}
			draftCount++
		} else if !t.Resolved {
			unresolvedCount++
		}
		threadViews = append(threadViews, ThreadView{
			ID:                    t.ID,
			SyncID:                t.SyncID,
			ReviewID:              t.ReviewID,
			Round:                 t.Round,
			Anchor:                t.Anchor,
			Path:                  t.Path,
			AttachmentSHA256:      t.AttachmentSHA256,
			Side:                  t.Side,
			StartLine:             t.StartLine,
			EndLine:               t.EndLine,
			X:                     t.X,
			Y:                     t.Y,
			ItemID:                t.ItemID,
			Snippet:               t.Snippet,
			Resolved:              t.Resolved,
			Draft:                 t.Draft,
			ChatReplyConversation: t.ChatReplyConversation,
			ChatReplyMessage:      t.ChatReplyMessage,
			ChatReplyAgentID:      review_entity.ResolveAgentID(t.ChatReplyAgentID, t.ChatReplyAgentSyncID, resolvedAgents),
			ChatReplyAgentSyncID:  t.ChatReplyAgentSyncID,
			ChatReplyAt:           t.ChatReplyAt,
			Createtime:            t.Createtime,
			Updatetime:            t.Updatetime,
			Comments:              commentsByThread[t.ID],
		})
	}

	var unseenCount int64
	for _, cv := range checklistView {
		if cv.Change != sharedreview.ChangeRemoved && cv.EffectiveMark == sharedreview.MarkNone {
			unseenCount++
		}
	}
	attCount, chkCount := 0, 0
	if len(rounds) > 0 {
		last := rounds[len(rounds)-1]
		attCount = len(last.Attachments)
		chkCount = len(last.Checklist)
	}

	summary := s.buildReviewSummary(
		row,
		resolvedAgents,
		agentNames,
		userParticipated,
		unresolvedCount,
		draftCount,
		unseenCount,
		attCount,
		chkCount,
	)

	return &ReviewDetail{
		Review:        *summary,
		Rounds:        rounds,
		Checklist:     checklistView,
		Reviewers:     summary.Reviewers,
		Activities:    activities,
		PlainComments: plainComments,
		Threads:       threadViews,
		NeedsMe:       summary.NeedsMe,
	}, nil
}

func (s *reviewSvc) ReviewsOfConversation(ctx context.Context, conversation string) ([]*ReviewSummary, error) {
	conversation = strings.TrimSpace(conversation)
	if conversation == "" {
		return nil, nil
	}
	rows, err := review_repo.Review().ListByConversation(ctx, conversation)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(rows))
	var syncIDs []string
	var localIDs []int64
	for _, r := range rows {
		ids = append(ids, r.ID)
		sIDs, lIDs := collectReviewAgentRefs(r)
		syncIDs = append(syncIDs, sIDs...)
		localIDs = append(localIDs, lIDs...)
	}
	participated, err := review_repo.Review().UserParticipatedReviewIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	unresolved, err := review_repo.ReviewThread().UnresolvedCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)

	out := make([]*ReviewSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.buildReviewSummary(r, resolvedAgents, agentNames, participated[r.ID], unresolved[r.ID], 0, 0, 0, 0))
	}
	return out, nil
}

func (s *reviewSvc) ReviewsOfIssues(ctx context.Context, issueIDs []int64) (map[int64][]*IssueReviewChip, error) {
	out := make(map[int64][]*IssueReviewChip)
	if len(issueIDs) == 0 {
		return out, nil
	}
	rows, err := review_repo.Review().ListByIssues(ctx, issueIDs)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return out, nil
	}
	reviewIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		reviewIDs = append(reviewIDs, r.ID)
	}
	unresolved, err := review_repo.ReviewThread().UnresolvedCounts(ctx, reviewIDs)
	if err != nil {
		return nil, err
	}

	syncToIssueID := map[string]int64{}
	if repo := issue_repo.Issue(); repo != nil {
		for _, id := range issueIDs {
			if iss, ierr := repo.Find(ctx, id); ierr == nil && iss != nil && iss.SyncID != "" {
				syncToIssueID[iss.SyncID] = iss.ID
			}
		}
	}

	for _, r := range rows {
		issueID := r.IssueID
		if issueID == 0 && r.IssueSyncID != "" {
			issueID = syncToIssueID[r.IssueSyncID]
		}
		if issueID == 0 {
			continue
		}
		unres := unresolved[r.ID]
		if !r.IsOpen() {
			unres = 0
		}
		out[issueID] = append(out[issueID], &IssueReviewChip{
			ReviewID:        r.ID,
			ReviewSyncID:    r.SyncID,
			ShortID:         sharedreview.ShortID(r.SyncID),
			Title:           r.Title,
			Status:          r.ReviewStatus,
			Round:           r.Round,
			UnresolvedCount: unres,
		})
	}
	return out, nil
}

func (s *reviewSvc) SourceOfSession(ctx context.Context, sessionID int64) (*SessionReviewSource, error) {
	if sessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}

	src := &SessionReviewSource{
		SessionID:         sess.ID,
		Conversation:      sess.ConversationID,
		ProjectID:         sess.ProjectID,
		AgentID:           sess.AgentID,
		DeviceFingerprint: sess.ExecDeviceFingerprint,
		OriginTitle:       sess.Title,
	}
	if sess.AgentID > 0 {
		if ag, err := agent_repo.Agent().Find(ctx, sess.AgentID); err == nil && ag != nil {
			src.AgentSyncID = ag.SyncID
		}
	}
	if d := dispatch_svc.Dispatch(); d != nil {
		if place, err := d.SessionPlace(ctx, sess); err == nil && place != nil {
			src.DeviceFingerprint = place.Device
			if cwd, err := d.SessionCwd(ctx, sess, place.Device); err == nil {
				src.Cwd = cwd
			}
		}
	}
	if linkRepo := session_issue_link_repo.SessionIssueLink(); linkRepo != nil {
		if links, err := linkRepo.ListBySession(ctx, sess.ID); err == nil && len(links) == 1 {
			if iss, ierr := issue_repo.Issue().Find(ctx, links[0].IssueID); ierr == nil && iss != nil {
				src.IssueID = iss.ID
				src.IssueSyncID = iss.SyncID
			}
		}
	}
	return src, nil
}
