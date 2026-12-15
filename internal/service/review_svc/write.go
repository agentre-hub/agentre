package review_svc

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/issue_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func (s *reviewSvc) Create(ctx context.Context, req *CreateRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}

	atts, attHashes, err := s.resolveAttachments(ctx, req.Attachments)
	if err != nil {
		return nil, err
	}

	projectID := req.ProjectID
	originKind := strings.TrimSpace(req.OriginKind)
	originAgentID := req.OriginAgentID
	originAgentSyncID := strings.TrimSpace(req.OriginAgentSyncID)
	originConv := ""
	originTitle := ""
	var originDevice devicefp.Carrier
	issueID := req.IssueID
	issueSyncID := ""

	if req.OriginSessionID > 0 {
		sess, err := chat_repo.Session().Find(ctx, req.OriginSessionID)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
		}
		if projectID == 0 {
			projectID = sess.ProjectID
		}
		originKind = sharedreview.OriginSession
		originConv = sess.ConversationID
		originTitle = sess.Title
		originDevice = sess.ExecDeviceFingerprint
		if sess.AgentID > 0 {
			originAgentID = sess.AgentID
			if ag, err := agent_repo.Agent().Find(ctx, sess.AgentID); err == nil && ag != nil {
				originAgentSyncID = ag.SyncID
			}
		}
		// 从会话发起且未显式指定任务时：仅当该会话关联了唯一任务才自动关联。
		if issueID == 0 {
			if linkRepo := session_issue_link_repo.SessionIssueLink(); linkRepo != nil {
				if links, lerr := linkRepo.ListBySession(ctx, sess.ID); lerr == nil && len(links) == 1 {
					issueID = links[0].IssueID
				}
			}
		}
	} else if originKind == "" {
		if actor.Kind == sharedreview.ActorAgent {
			originKind = sharedreview.OriginAgent
		} else {
			originKind = sharedreview.OriginUser
		}
	}
	if originKind == sharedreview.OriginAgent && originAgentSyncID == "" {
		if originAgentID > 0 {
			if ag, err := agent_repo.Agent().Find(ctx, originAgentID); err == nil && ag != nil {
				originAgentSyncID = ag.SyncID
			}
		} else if actor.Kind == sharedreview.ActorAgent {
			originAgentID = actor.AgentID
			originAgentSyncID = actor.AgentSyncID
		}
	}
	if issueID > 0 {
		if repo := issue_repo.Issue(); repo != nil {
			if iss, ierr := repo.Find(ctx, issueID); ierr == nil && iss != nil {
				issueSyncID = iss.SyncID
			}
		}
	}

	sourceBranch := strings.TrimSpace(req.SourceBranch)
	baseBranch := strings.TrimSpace(req.BaseBranch)
	hasCode := sourceBranch != "" || baseBranch != ""
	var hostTarget Target
	headSHA := strings.TrimSpace(req.HeadSHA)
	baseSHA := strings.TrimSpace(req.BaseSHA)
	commits := req.Commits

	if hasCode {
		if sourceBranch == "" || baseBranch == "" {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		if s.host == nil {
			return nil, i18n.NewError(ctx, code.ReviewHostUnavailable)
		}
		target, err := s.host.ResolveTarget(ctx, projectID, req.OriginSessionID)
		if err != nil {
			logger.Ctx(ctx).Warn("review_svc.Create: resolve host target failed",
				zap.Int64("projectId", projectID), zap.Int64("sessionId", req.OriginSessionID), zap.Error(err))
			return nil, i18n.NewError(ctx, code.ReviewHostUnavailableDetail, hostErrDetail(err))
		}
		hostTarget = target
		// 启用托管的项目从会话发起时，先将源分支推到托管仓库；推送失败则拒绝发起。
		if req.OriginSessionID > 0 && hostTarget.Kind == sharedreview.HostServer {
			if err := s.host.PushSource(ctx, hostTarget, sourceBranch); err != nil {
				logger.Ctx(ctx).Warn("review_svc.Create: push source branch failed",
					zap.Int64("projectId", projectID), zap.String("branch", sourceBranch), zap.Error(err))
				return nil, i18n.NewError(ctx, code.ReviewPushFailed, hostErrDetail(err))
			}
		}
		// 只要宿主可从本机读取，始终以宿主返回的 BaseSHA / HeadSHA / Commits 为准；
		// 仅在宿主无法从本机读取（如另一台桌面端）时才信任调用方传入的值。
		rng, err := s.host.Range(ctx, hostTarget, baseBranch, sourceBranch, false)
		if err != nil {
			if reason, _, ok := HostUnavailableReasonOf(err); !ok || reason != HostUnavailableOtherDesktop || headSHA == "" {
				logger.Ctx(ctx).Warn("review_svc.Create: host range failed",
					zap.Int64("projectId", projectID), zap.String("base", baseBranch), zap.String("head", sourceBranch), zap.Error(err))
				return nil, i18n.NewError(ctx, code.ReviewHostUnavailableDetail, hostErrDetail(err))
			}
		} else {
			headSHA = rng.Head
			baseSHA = rng.BaseSHA
			commits = rng.Commits
		}
	}

	reviewers := req.Reviewers
	if len(reviewers) == 0 {
		reviewers = []sharedreview.Reviewer{{Kind: sharedreview.ActorUser}}
	}

	now := s.now()
	row := &review_entity.Review{
		ProjectID:               projectID,
		OriginAgentID:           originAgentID,
		OriginAgentSyncID:       originAgentSyncID,
		OriginConversation:      originConv,
		OriginTitle:             originTitle,
		OriginDeviceFingerprint: originDevice,
		IssueID:                 issueID,
		IssueSyncID:             issueSyncID,
	}
	row.EnsureSyncID()

	snap, acts, err := sharedreview.Create(sharedreview.CreateInput{
		SyncID:                  row.SyncID,
		ProjectSyncID:           strconv.FormatInt(projectID, 10),
		Title:                   strings.TrimSpace(req.Title),
		SourceBranch:            sourceBranch,
		BaseBranch:              baseBranch,
		OriginKind:              originKind,
		OriginAgentSyncID:       originAgentSyncID,
		OriginConversation:      originConv,
		OriginTitle:             originTitle,
		OriginDeviceFingerprint: string(originDevice),
		Reviewers:               reviewers,
		HostKind:                hostTarget.Kind,
		HostDeviceFingerprint:   string(hostTarget.DeviceFingerprint),
		HostPath:                hostTarget.Path,
		IssueSyncID:             issueSyncID,
		HeadSHA:                 headSHA,
		BaseSHA:                 baseSHA,
		Commits:                 commits,
		Deliverables: sharedreview.Deliverables{
			Note:         req.Note,
			Attachments:  atts,
			Checklist:    req.Checklist,
			ChecklistSet: len(req.Checklist) > 0,
		},
	}, sharedActor, now)
	if err != nil {
		return nil, mapReviewError(ctx, err)
	}

	if err := applySharedReview(row, snap.Review); err != nil {
		return nil, err
	}
	row.Createtime = now
	row.Updatetime = now

	var savedActs []*review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		if err := review_repo.Review().Create(txCtx, row); err != nil {
			return err
		}
		for _, act := range acts {
			ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
			if err != nil {
				return err
			}
			if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
				return err
			}
			savedActs = append(savedActs, ae)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 清除来源会话可能存在的「整理成审阅」待处理态。
	if req.OriginSessionID > 0 {
		s.clearPendingArrange(req.OriginSessionID)
	}

	s.ensureUploaded(ctx, attHashes)
	s.notifySyncReviewCreated(ctx, row, savedActs)
	s.moveIssueStage(ctx, row.ID, row.IssueID, sharedreview.ActivityCreated, row.HasCode())

	logger.Ctx(ctx).Info("review_svc.Create: created review",
		zap.Int64("reviewId", row.ID),
		zap.Int64("projectId", row.ProjectID),
		zap.Bool("hasCode", row.HasCode()),
		zap.Int("reviewers", len(snap.Review.Reviewers)))

	var createdAct sharedreview.Activity
	if len(acts) > 0 {
		createdAct = acts[0]
	}
	deliveries := s.dispatchAgentReviewers(ctx, row, snap.Review, createdAct, false)

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	summary := s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, len(createdAct.Attachments), len(createdAct.Checklist))
	return &MutationResult{
		Review:     summary,
		Deliveries: deliveries,
	}, nil
}

func (s *reviewSvc) Ready(ctx context.Context, req *ReadyRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	atts, attHashes, err := s.resolveAttachments(ctx, req.Attachments)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	headSHA := strings.TrimSpace(req.HeadSHA)
	baseSHA := strings.TrimSpace(req.BaseSHA)
	commits := req.Commits

	if row.HasCode() {
		target := s.targetOfReview(ctx, row)
		if row.HostKind == sharedreview.HostServer {
			if s.host == nil {
				return nil, i18n.NewError(ctx, code.ReviewHostUnavailable)
			}
			if err := s.host.PushSource(ctx, target, row.SourceBranch); err != nil {
				logger.Ctx(ctx).Warn("review_svc.Ready: push source branch failed",
					zap.Int64("reviewId", row.ID), zap.String("branch", row.SourceBranch), zap.Error(err))
				return nil, i18n.NewError(ctx, code.ReviewPushFailed, hostErrDetail(err))
			}
		}
		if s.host != nil {
			rng, err := s.host.Range(ctx, target, row.BaseBranch, row.SourceBranch, false)
			if err != nil {
				if reason, _, ok := HostUnavailableReasonOf(err); !ok || reason != HostUnavailableOtherDesktop || headSHA == "" {
					logger.Ctx(ctx).Warn("review_svc.Ready: host range failed",
						zap.Int64("reviewId", row.ID), zap.Error(err))
					return nil, i18n.NewError(ctx, code.ReviewHostUnavailableDetail, hostErrDetail(err))
				}
			} else {
				headSHA = rng.Head
				baseSHA = rng.BaseSHA
				commits = rng.Commits
			}
		}
	}

	var updatedShared sharedreview.Review
	var pushedAct sharedreview.Activity
	var savedAct *review_entity.Activity

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		acts, err := review_repo.ReviewActivity().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		prevState := latestRoundStateFromActivities(acts)

		now := s.now()
		next, act, err := sharedreview.Ready(cur, prevState, sharedActor, sharedreview.ReadyInput{
			Deliverables: sharedreview.Deliverables{
				Note:              req.Note,
				Attachments:       atts,
				RemoveAttachments: req.RemoveAttachments,
				Checklist:         req.Checklist,
				ChecklistSet:      req.ChecklistSet,
			},
			HeadSHA: headSHA,
			BaseSHA: baseSHA,
			Commits: commits,
		}, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		updatedShared = next
		pushedAct = act
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	s.ensureUploaded(ctx, attHashes)
	s.notifySyncReviewUpdated(ctx, row, savedAct)
	s.moveIssueStage(ctx, row.ID, row.IssueID, "ready", row.HasCode())

	logger.Ctx(ctx).Info("review_svc.Ready: next round pushed",
		zap.Int64("reviewId", row.ID),
		zap.Int("round", row.Round))

	deliveries := s.dispatchAgentReviewers(ctx, row, updatedShared, pushedAct, true)

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	summary := s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, len(pushedAct.Attachments), len(pushedAct.Checklist))
	return &MutationResult{
		Review:     summary,
		Deliveries: deliveries,
	}, nil
}

func (s *reviewSvc) Submit(ctx context.Context, req *SubmitRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	atts, attHashes, err := s.resolveAttachments(ctx, req.Attachments)
	if err != nil {
		return nil, err
	}

	// 解析显式指定的修复 Agent（指定了则始终生效，总是为它新开会话）。
	var fixAgentID int64
	fixAgentSyncID := strings.TrimSpace(req.FixAgentSyncID)
	if req.FixAgentID > 0 || fixAgentSyncID != "" {
		id, sid, _, err := s.resolveAgentByIDOrSync(ctx, req.FixAgentID, fixAgentSyncID)
		if err != nil {
			return nil, err
		}
		fixAgentID = id
		fixAgentSyncID = sid
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	// 检查来源会话是否仍在本机存活：已删除或不存在时，提交「需修改」若未指定修复 Agent 则返回 ReviewNeedsFixer。
	originAlive := false
	if row.OriginConversation != "" && s.messenger != nil {
		if ok, serr := s.messenger.SessionExists(ctx, row.OriginConversation); serr == nil && ok {
			originAlive = true
		}
	}
	if req.Verdict == sharedreview.VerdictChanges && actor.Kind == sharedreview.ActorUser &&
		fixAgentSyncID == "" && row.OriginConversation != "" && !originAlive {
		return nil, i18n.NewError(ctx, code.ReviewNeedsFixer)
	}

	var prevStatus string
	var nextShared sharedreview.Review
	var submitAct sharedreview.Activity
	var savedActs []*review_entity.Activity
	var publishedThreads []*review_entity.Thread
	var deletedMarks []*review_entity.Mark
	var updatedMarks []*review_entity.Mark
	var changesMsgText string
	var changesMsgAtts []sharedreview.Attachment
	var mentionTargets []mentionDispatchItem

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		prevStatus = cur.Status

		acts, err := review_repo.ReviewActivity().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		threads, err := review_repo.ReviewThread().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		comments, err := review_repo.ReviewComment().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		marks, err := review_repo.ReviewMark().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}

		// 找出本轮上一次把意见发给修改者的时间，以及本 agent 本轮上次提交时间。
		submitted := make([]sharedreview.Activity, 0, len(acts))
		var lastAgentSubmitAt int64
		var roundChecklists []sharedreview.RoundChecklist
		for _, a := range acts {
			if a.IsRound() {
				cl, _ := a.Checklist()
				roundChecklists = append(roundChecklists, sharedreview.RoundChecklist{Round: a.Round, Items: cl})
			}
			submitted = append(submitted, sharedreview.Activity{
				Kind: a.Kind, ActorKind: a.ActorKind, Verdict: a.Verdict, Round: a.Round, At: a.At,
			})
			if a.Kind == sharedreview.ActivitySubmitted && a.Round == cur.Round {
				if actor.Kind == sharedreview.ActorAgent && a.ActorKind == sharedreview.ActorAgent &&
					a.ActorAgentSyncID == actor.AgentSyncID && a.At > lastAgentSubmitAt {
					lastAgentSubmitAt = a.At
				}
			}
		}

		// 确定随本次提交发布/关联的对话串：
		// - 用户：本审阅的全部草稿对话串；
		// - Agent：本 agent 自本轮上次提交以来新开的对话串。
		commentsByThread := make(map[int64][]*review_entity.Comment, len(threads))
		for _, c := range comments {
			if !c.IsPlain() {
				commentsByThread[c.ThreadID] = append(commentsByThread[c.ThreadID], c)
			}
		}

		var draftThreads []*review_entity.Thread
		var submitThreadSyncIDs []string
		for _, t := range threads {
			if actor.Kind == sharedreview.ActorUser {
				if t.Draft {
					draftThreads = append(draftThreads, t)
					submitThreadSyncIDs = append(submitThreadSyncIDs, t.SyncID)
				}
			} else {
				if !t.Draft && t.Round == cur.Round && t.Createtime > lastAgentSubmitAt {
					tcs := commentsByThread[t.ID]
					if len(tcs) > 0 && tcs[0].ActorKind == sharedreview.ActorAgent && tcs[0].ActorAgentSyncID == actor.AgentSyncID {
						submitThreadSyncIDs = append(submitThreadSyncIDs, t.SyncID)
					}
				}
			}
		}

		// 处理用户的草稿清单标记（ResolveDraftMarks 决定发布 / 跨轮沿用 / 丢弃）。
		var myDraftMarks []*review_entity.Mark
		draftMarkBySync := make(map[string]*review_entity.Mark)
		myPublishedMarkByItem := make(map[string]*review_entity.Mark)
		allSharedMarks := make([]sharedreview.Mark, 0, len(marks))
		for _, m := range marks {
			if actor.Kind == sharedreview.ActorUser && m.ActorKind == sharedreview.ActorUser && m.Draft {
				myDraftMarks = append(myDraftMarks, m)
				draftMarkBySync[m.SyncID] = m
				continue
			}
			allSharedMarks = append(allSharedMarks, m.ToShared())
			if m.Round == cur.Round && !m.Draft && m.ActorKind == sharedreview.ActorUser {
				myPublishedMarkByItem[m.ItemID] = m
			}
		}

		var draftEntries []sharedreview.DraftMark
		for _, dm := range myDraftMarks {
			draftEntries = append(draftEntries, sharedreview.DraftMark{
				SyncID: dm.SyncID,
				Round:  dm.Round,
				ItemID: dm.ItemID,
				Mark:   dm.Mark,
			})
		}
		decisions := sharedreview.ResolveDraftMarks(roundChecklists, cur.Round, draftEntries)
		decisionBySync := make(map[string]sharedreview.DraftMarkAction, len(decisions))
		for _, d := range decisions {
			decisionBySync[d.SyncID] = d.Action
		}
		for _, dm := range myDraftMarks {
			act := decisionBySync[dm.SyncID]
			if act == sharedreview.DraftMarkPublish || act == sharedreview.DraftMarkCarry {
				allSharedMarks = append(allSharedMarks, sharedreview.Mark{
					Round:     cur.Round,
					ItemID:    dm.ItemID,
					ActorKind: sharedreview.ActorUser,
					Mark:      dm.Mark,
					Draft:     true,
				})
			}
		}

		checklistView := sharedreview.ChecklistView(roundChecklists, allSharedMarks, sharedActor)
		marksChanges := 0
		itemTitles := make(map[string]string, len(checklistView))
		var msgChecklist []sharedreview.MessageChecklistItem
		for _, cv := range checklistView {
			itemTitles[cv.Item.ID] = cv.Item.Title
			if cv.Change == sharedreview.ChangeRemoved {
				continue
			}
			if cv.EffectiveMark == sharedreview.MarkChanges {
				marksChanges++
			}
			if cv.EffectiveMark != sharedreview.MarkNone {
				msgChecklist = append(msgChecklist, sharedreview.MessageChecklistItem{
					ID:    cv.Item.ID,
					Title: cv.Item.Title,
					Mark:  cv.EffectiveMark,
				})
			}
		}

		now := s.now()
		draftsCount := len(draftThreads)
		if actor.Kind == sharedreview.ActorAgent {
			draftsCount = len(submitThreadSyncIDs)
		}
		next, act, err := sharedreview.Submit(cur, sharedActor, sharedreview.SubmitInput{
			Verdict:      req.Verdict,
			Summary:      req.Summary,
			Attachments:  atts,
			Drafts:       draftsCount,
			Threads:      submitThreadSyncIDs,
			MarksChanges: marksChanges,
			ViewedRound:  req.ViewedRound,
			FixAgent:     fixAgentSyncID,
		}, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}

		// 处理用户整体意见中的 @ agent（非修改人自动加入审阅者并记 requested 动态）。
		var reqActs []sharedreview.Activity
		if actor.Kind == sharedreview.ActorUser && len(req.ToAgents) > 0 {
			fixerSync := fixAgentSyncID
			if fixerSync == "" {
				fixerSync = next.OriginAgentSyncID
			}
			for _, ref := range dedupNonEmpty(req.ToAgents) {
				agID, agSync, _, err := s.resolveAgentByIDOrSync(txCtx, 0, ref)
				if err != nil {
					return err
				}
				if agSync == fixerSync {
					continue
				}
				var ra sharedreview.Activity
				next, ra, err = sharedreview.AddReviewer(next, sharedActor, sharedreview.Reviewer{
					Kind:        sharedreview.ActorAgent,
					AgentSyncID: agSync,
				}, now)
				if err != nil {
					return mapReviewError(txCtx, err)
				}
				reqActs = append(reqActs, ra)
				mentionTargets = append(mentionTargets, mentionDispatchItem{
					agentID:     agID,
					agentSyncID: agSync,
					text: sharedreview.MentionPrompt(sharedreview.MentionPromptInput{
						ReviewSyncID: next.SyncID,
						Title:        next.Title,
						Round:        next.Round,
						ActorKind:    sharedreview.ActorUser,
						Body:         req.Summary,
						Attachments:  atts,
					}),
					attachments: atts,
				})
			}
		}

		// 组装「需修改」消息所需的对话串（在草稿翻为 false 之前用 SelectMessageThreads 挑选）。
		if next.Status == sharedreview.StatusChanges && (actor.Kind == sharedreview.ActorUser || prevStatus != sharedreview.StatusChanges) {
			threadStates := make([]sharedreview.ThreadState, 0, len(threads))
			bySync := make(map[string]*review_entity.Thread, len(threads))
			for _, t := range threads {
				threadStates = append(threadStates, sharedreview.ThreadState{
					SyncID:     t.SyncID,
					Round:      t.Round,
					Draft:      t.Draft,
					Resolved:   t.Resolved,
					Createtime: t.Createtime,
				})
				bySync[t.SyncID] = t
			}
			selectedSyncIDs := sharedreview.SelectMessageThreads(threadStates, cur.Round,
				sharedreview.LastChangesSentAt(submitted, cur.Round))
			msgThreads := make([]sharedreview.MessageThread, 0, len(selectedSyncIDs))
			changesMsgAtts = append(changesMsgAtts, atts...)
			for _, sid := range selectedSyncIDs {
				th := bySync[sid]
				if th == nil {
					continue
				}
				tcs := commentsByThread[th.ID]
				msgComs := make([]sharedreview.MessageComment, 0, len(tcs))
				for _, c := range tcs {
					catts, _ := c.Attachments()
					changesMsgAtts = append(changesMsgAtts, catts...)
					msgComs = append(msgComs, sharedreview.MessageComment{
						ActorKind:   c.ActorKind,
						Body:        c.Body,
						Attachments: catts,
					})
				}
				msgThreads = append(msgThreads, sharedreview.MessageThread{
					SyncID:    th.SyncID,
					Anchor:    th.Anchor,
					Path:      th.Path,
					Side:      th.Side,
					StartLine: th.StartLine,
					EndLine:   th.EndLine,
					X:         th.X,
					Y:         th.Y,
					ItemID:    th.ItemID,
					ItemTitle: itemTitles[th.ItemID],
					Snippet:   th.Snippet,
					Comments:  msgComs,
				})
			}
			changesMsgText = sharedreview.ChangesMessage(sharedreview.ChangesMessageInput{
				ReviewSyncID: next.SyncID,
				Title:        next.Title,
				Round:        next.Round,
				HasCode:      next.HasCode(),
				Summary:      req.Summary,
				Attachments:  atts,
				Checklist:    msgChecklist,
				Threads:      msgThreads,
			})
		}

		// 同一事务内发布草稿对话串。
		for _, dt := range draftThreads {
			dt.Draft = false
			dt.Updatetime = now
			if err := review_repo.ReviewThread().Update(txCtx, dt); err != nil {
				return err
			}
			publishedThreads = append(publishedThreads, dt)
		}

		// 同一事务内发布或清理用户的草稿清单标记。
		for _, d := range decisions {
			dm := draftMarkBySync[d.SyncID]
			if dm == nil {
				continue
			}
			if d.Action == sharedreview.DraftMarkDiscard {
				if err := review_repo.ReviewMark().Delete(txCtx, dm.ID); err != nil {
					return err
				}
				deletedMarks = append(deletedMarks, dm)
				continue
			}
			pub := myPublishedMarkByItem[dm.ItemID]
			if dm.Mark == sharedreview.MarkNone {
				if err := review_repo.ReviewMark().Delete(txCtx, dm.ID); err != nil {
					return err
				}
				deletedMarks = append(deletedMarks, dm)
				if pub != nil {
					if err := review_repo.ReviewMark().Delete(txCtx, pub.ID); err != nil {
						return err
					}
					deletedMarks = append(deletedMarks, pub)
				}
				continue
			}
			if pub != nil {
				pub.Mark = dm.Mark
				pub.Updatetime = now
				if err := review_repo.ReviewMark().Update(txCtx, pub); err != nil {
					return err
				}
				updatedMarks = append(updatedMarks, pub)
				if err := review_repo.ReviewMark().Delete(txCtx, dm.ID); err != nil {
					return err
				}
				deletedMarks = append(deletedMarks, dm)
			} else {
				dm.Round = cur.Round
				dm.Draft = false
				dm.Updatetime = now
				if err := review_repo.ReviewMark().Update(txCtx, dm); err != nil {
					return err
				}
				updatedMarks = append(updatedMarks, dm)
			}
		}

		// 写审阅主行与动态。
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, fixAgentID, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedActs = append(savedActs, ae)

		for _, ra := range reqActs {
			toID, _, _, _ := s.resolveAgentByIDOrSync(txCtx, 0, ra.ToAgentSyncID)
			rae, err := s.activityToEntity(row.ID, ra, actor.AgentID, 0, toID)
			if err != nil {
				return err
			}
			if err := review_repo.ReviewActivity().Append(txCtx, rae); err != nil {
				return err
			}
			savedActs = append(savedActs, rae)
		}

		nextShared = next
		submitAct = act
		return nil
	}); err != nil {
		return nil, err
	}

	// 持久化完成后通知同步、后台上传附件与看板阶段联动。
	s.ensureUploaded(ctx, attHashes)
	for _, dt := range publishedThreads {
		sync_svc.NotifyUpdate(ctx, syncwire.KindReviewThread, dt.ID, dt.SyncMeta)
	}
	for _, um := range updatedMarks {
		sync_svc.NotifyUpdate(ctx, syncwire.KindReviewMark, um.ID, um.SyncMeta)
	}
	for _, dm := range deletedMarks {
		sync_svc.NotifyDelete(ctx, syncwire.KindReviewMark, dm.ID, dm.SyncMeta)
	}
	s.notifySyncReviewUpdated(ctx, row, savedActs...)

	if nextShared.Status == sharedreview.StatusChanges && (actor.Kind == sharedreview.ActorUser || prevStatus != sharedreview.StatusChanges) {
		s.moveIssueStage(ctx, row.ID, row.IssueID, sharedreview.VerdictChanges, row.HasCode())
	} else if nextShared.Status == sharedreview.StatusApproved && prevStatus != sharedreview.StatusApproved {
		s.moveIssueStage(ctx, row.ID, row.IssueID, sharedreview.VerdictApprove, row.HasCode())
	}

	logger.Ctx(ctx).Info("review_svc.Submit: verdict submitted",
		zap.Int64("reviewId", row.ID),
		zap.String("actorKind", actor.Kind),
		zap.String("verdict", req.Verdict),
		zap.String("status", nextShared.Status),
		zap.Int("publishedThreads", len(publishedThreads)))

	// 投递消息（失败绝不回滚审阅变更，结果原样返回）。
	var mainDelivery *DeliveryResult
	var deliveries []DeliveryResult

	// 没有指定修复 Agent、也没有来源会话、但有发起 agent 时，发起 agent 就是修改人：为它新开会话。
	newSessionAgentID, newSessionAgentSyncID := fixAgentID, fixAgentSyncID
	if newSessionAgentSyncID == "" && row.OriginConversation == "" && strings.TrimSpace(row.OriginAgentSyncID) != "" {
		newSessionAgentID, newSessionAgentSyncID = row.OriginAgentID, row.OriginAgentSyncID
	}

	if changesMsgText != "" && s.messenger != nil {
		var d DeliveryResult
		if newSessionAgentSyncID != "" {
			// 指定了修复 Agent 时始终生效：为它新开会话，并把审阅的来源会话/Agent/标题/设备更新为该会话。
			d = s.messenger.Deliver(ctx, DeliveryTarget{
				Role:        DeliveryRoleOrigin,
				AgentID:     newSessionAgentID,
				AgentSyncID: newSessionAgentSyncID,
				ProjectID:   row.ProjectID,
				Title:       row.Title,
			}, changesMsgText, nil)
			if d.State == DeliveryStateSent || d.State == DeliveryStateQueued {
				if d.Conversation != "" {
					row.OriginKind = sharedreview.OriginSession
					row.OriginConversation = d.Conversation
					row.OriginAgentID = newSessionAgentID
					row.OriginAgentSyncID = newSessionAgentSyncID
					if d.Title != "" {
						row.OriginTitle = d.Title
					}
					if d.DeviceFingerprint != "" {
						row.OriginDeviceFingerprint = d.DeviceFingerprint
					}
					if err := review_repo.Review().Update(ctx, row); err != nil {
						logger.Ctx(ctx).Warn("review_svc.Submit: persist new fixer origin failed",
							zap.Int64("reviewId", row.ID), zap.Error(err))
					} else {
						s.notifySyncReviewUpdated(ctx, row)
					}
				}
			}
		} else if row.OriginConversation != "" && originAlive {
			imgs := s.collectImagesForDelivery(ctx, row.OriginConversation, changesMsgAtts)
			d = s.messenger.Deliver(ctx, DeliveryTarget{
				Role:         DeliveryRoleOrigin,
				Conversation: row.OriginConversation,
				AgentID:      row.OriginAgentID,
				AgentSyncID:  row.OriginAgentSyncID,
				ProjectID:    row.ProjectID,
				Title:        row.Title,
			}, changesMsgText, imgs)
		}
		if d.State != DeliveryStateNone {
			mainDelivery = &d
			deliveries = append(deliveries, d)
		}
	} else if nextShared.Status == sharedreview.StatusApproved && !nextShared.HasCode() && prevStatus != sharedreview.StatusApproved {
		// 无代码审阅通过 → 向来源会话发送 ApprovedMessage。
		if d := s.deliverApprovedNoCode(ctx, row, submitAct.Summary); d != nil {
			mainDelivery = d
			deliveries = append(deliveries, *d)
		}
	}

	// 派发整体意见里 @ 的审阅者。
	if len(mentionTargets) > 0 {
		mDeliveries := s.deliverMentionedReviewers(ctx, row, mentionTargets)
		deliveries = append(deliveries, mDeliveries...)
	}

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	summary := s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0)
	return &MutationResult{
		Review:     summary,
		Delivery:   mainDelivery,
		Deliveries: deliveries,
	}, nil
}

func (s *reviewSvc) Close(ctx context.Context, req *CloseRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	var savedAct *review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		next, act, err := sharedreview.Close(cur, sharedActor, s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	// 关闭不移动看板任务阶段。
	s.notifySyncReviewUpdated(ctx, row, savedAct)
	logger.Ctx(ctx).Info("review_svc.Close: review closed", zap.Int64("reviewId", row.ID))

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
	}, nil
}

func (s *reviewSvc) Reopen(ctx context.Context, req *ReopenRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	var savedAct *review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		next, act, err := sharedreview.Reopen(cur, sharedActor, s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row, savedAct)
	logger.Ctx(ctx).Info("review_svc.Reopen: review reopened", zap.Int64("reviewId", row.ID))

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
	}, nil
}

func (s *reviewSvc) Merged(ctx context.Context, req *MergedRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	// 同值幂等：已经以相同 merge_method 与 merged_sha 记录为已合并时直接成功返回。
	if row.ReviewStatus == sharedreview.StatusMerged &&
		row.MergeMethod == req.Method &&
		row.MergedSHA == strings.TrimSpace(req.MergedSHA) {
		syncIDs, localIDs := collectReviewAgentRefs(row)
		resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
		return &MutationResult{
			Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		}, nil
	}

	var savedAct *review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		curHead := strings.TrimSpace(req.CurrentHead)
		if curHead == "" {
			curHead = cur.HeadSHA
		}
		next, act, err := sharedreview.Merged(cur, sharedActor, curHead, req.Method, strings.TrimSpace(req.MergedSHA), s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row, savedAct)
	s.moveIssueStage(ctx, row.ID, row.IssueID, sharedreview.ActivityMerged, row.HasCode())

	var delivery *DeliveryResult
	if row.OriginConversation != "" && s.messenger != nil {
		if ok, serr := s.messenger.SessionExists(ctx, row.OriginConversation); serr == nil && ok {
			msg := sharedreview.MergedMessage(sharedreview.MergedMessageInput{
				ReviewSyncID: row.SyncID,
				Title:        row.Title,
				SourceBranch: row.SourceBranch,
				BaseBranch:   row.BaseBranch,
				MergeMethod:  row.MergeMethod,
				MergedSHA:    row.MergedSHA,
			})
			d := s.messenger.Deliver(ctx, DeliveryTarget{
				Role:         DeliveryRoleOrigin,
				Conversation: row.OriginConversation,
				AgentID:      row.OriginAgentID,
				AgentSyncID:  row.OriginAgentSyncID,
				ProjectID:    row.ProjectID,
				Title:        row.Title,
			}, msg, nil)
			delivery = &d
		}
	}

	logger.Ctx(ctx).Info("review_svc.Merged: review merged",
		zap.Int64("reviewId", row.ID), zap.String("method", row.MergeMethod))

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review:   s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		Delivery: delivery,
	}, nil
}

func (s *reviewSvc) UpstreamResult(ctx context.Context, req *UpstreamResultRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	// 同值幂等。
	wantState := sharedreview.UpstreamFailed
	wantReason := req.Reason
	if req.OK {
		wantState = sharedreview.UpstreamOK
		wantReason = ""
	}
	if row.ReviewStatus == sharedreview.StatusMerged && row.UpstreamState == wantState && row.UpstreamError == wantReason {
		syncIDs, localIDs := collectReviewAgentRefs(row)
		resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
		return &MutationResult{
			Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		}, nil
	}

	var savedAct *review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		next, act, err := sharedreview.UpstreamResult(cur, sharedActor, req.OK, req.Reason, s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row, savedAct)
	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
	}, nil
}

func (s *reviewSvc) AddReviewer(ctx context.Context, req *AddReviewerRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		if req.AgentID > 0 || strings.TrimSpace(req.AgentSyncID) != "" {
			kind = sharedreview.ActorAgent
		} else {
			kind = sharedreview.ActorUser
		}
	}

	var targetAgentID int64
	var targetAgentSyncID string
	if kind == sharedreview.ActorAgent {
		id, sid, _, err := s.resolveAgentByIDOrSync(ctx, req.AgentID, req.AgentSyncID)
		if err != nil {
			return nil, err
		}
		targetAgentID = id
		targetAgentSyncID = sid
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	var updatedShared sharedreview.Review
	var latestAct sharedreview.Activity
	var savedAct *review_entity.Activity

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		acts, err := review_repo.ReviewActivity().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		latestAct = latestRoundActivityFromEntities(acts)

		next, act, err := sharedreview.AddReviewer(cur, sharedActor, sharedreview.Reviewer{
			Kind:        kind,
			AgentSyncID: targetAgentSyncID,
		}, s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, act, actor.AgentID, 0, targetAgentID)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		updatedShared = next
		savedAct = ae
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row, savedAct)
	logger.Ctx(ctx).Info("review_svc.AddReviewer: reviewer added",
		zap.Int64("reviewId", row.ID), zap.String("kind", kind), zap.Int64("agentId", targetAgentID))

	var delivery *DeliveryResult
	var deliveries []DeliveryResult
	if kind == sharedreview.ActorAgent {
		for _, rv := range updatedShared.Reviewers {
			if rv.Kind == sharedreview.ActorAgent && rv.AgentSyncID == targetAgentSyncID {
				d := s.dispatchSingleReviewer(ctx, row, rv, targetAgentID, latestAct, rv.Conversation != "")
				if d != nil {
					delivery = d
					deliveries = append(deliveries, *d)
				}
				break
			}
		}
	}

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review:     s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		Delivery:   delivery,
		Deliveries: deliveries,
	}, nil
}

func (s *reviewSvc) RemoveReviewer(ctx context.Context, req *RemoveReviewerRequest) (*MutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		if req.AgentID > 0 || strings.TrimSpace(req.AgentSyncID) != "" {
			kind = sharedreview.ActorAgent
		} else {
			kind = sharedreview.ActorUser
		}
	}
	targetSyncID := strings.TrimSpace(req.AgentSyncID)
	if kind == sharedreview.ActorAgent && targetSyncID == "" && req.AgentID > 0 {
		if ag, err := agent_repo.Agent().Find(ctx, req.AgentID); err == nil && ag != nil {
			targetSyncID = ag.SyncID
		}
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}

	// 若被移开的审阅者是正在运行的 agent 会话，先停止它的会话。
	if kind == sharedreview.ActorAgent && s.messenger != nil {
		if revs, rerr := row.Reviewers(); rerr == nil {
			for _, rv := range revs {
				if rv.Kind == sharedreview.ActorAgent && rv.AgentSyncID == targetSyncID && rv.Conversation != "" {
					if serr := s.messenger.Stop(ctx, rv.Conversation); serr != nil {
						logger.Ctx(ctx).Info("review_svc.RemoveReviewer: stop reviewer session ignored",
							zap.Int64("reviewId", row.ID), zap.Error(serr))
					}
					break
				}
			}
		}
	}

	var prevStatus string
	var nextShared sharedreview.Review

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		prevStatus = cur.Status
		next, err := sharedreview.RemoveReviewer(cur, sharedActor, sharedreview.Actor{
			Kind:        kind,
			AgentSyncID: targetSyncID,
		}, s.now())
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		nextShared = next
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row)
	logger.Ctx(ctx).Info("review_svc.RemoveReviewer: reviewer removed",
		zap.Int64("reviewId", row.ID), zap.String("prevStatus", prevStatus), zap.String("status", nextShared.Status))

	// 移开审阅者导致 pending → approved 时，走与裁决通过完全相同的后续联动（看板阶段 + 无代码 ApprovedMessage）。
	var delivery *DeliveryResult
	if prevStatus == sharedreview.StatusPending && nextShared.Status == sharedreview.StatusApproved {
		s.moveIssueStage(ctx, row.ID, row.IssueID, sharedreview.VerdictApprove, row.HasCode())
		if !nextShared.HasCode() {
			delivery = s.deliverApprovedNoCode(ctx, row, "")
		}
	}

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MutationResult{
		Review:   s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		Delivery: delivery,
	}, nil
}

// ── 派发与辅助 ──────────────────────────────────────────────────────────────

type mentionDispatchItem struct {
	agentID     int64
	agentSyncID string
	text        string
	attachments []sharedreview.Attachment
}

func (s *reviewSvc) dispatchAgentReviewers(
	ctx context.Context,
	row *review_entity.Review,
	revState sharedreview.Review,
	roundAct sharedreview.Activity,
	isNextRound bool,
) []DeliveryResult {
	if s.messenger == nil {
		return nil
	}
	var syncIDs []string
	for _, rv := range revState.Reviewers {
		if rv.Kind == sharedreview.ActorAgent && rv.AgentSyncID != "" {
			syncIDs = append(syncIDs, rv.AgentSyncID)
		}
	}
	if len(syncIDs) == 0 {
		return nil
	}
	resolved, _ := review_repo.Review().ResolveAgentIDs(ctx, syncIDs)
	var out []DeliveryResult
	for _, rv := range revState.Reviewers {
		if rv.Kind != sharedreview.ActorAgent {
			continue
		}
		agID := review_entity.ResolveAgentID(0, rv.AgentSyncID, resolved)
		d := s.dispatchSingleReviewer(ctx, row, rv, agID, roundAct, isNextRound)
		if d != nil {
			out = append(out, *d)
		}
	}
	return out
}

func (s *reviewSvc) dispatchSingleReviewer(
	ctx context.Context,
	row *review_entity.Review,
	rv sharedreview.Reviewer,
	agentID int64,
	roundAct sharedreview.Activity,
	isNextRound bool,
) *DeliveryResult {
	if s.messenger == nil {
		return nil
	}
	useExisting := false
	if rv.Conversation != "" {
		if ok, err := s.messenger.SessionExists(ctx, rv.Conversation); err == nil && ok {
			useExisting = true
		}
	}
	var text string
	if isNextRound && useExisting {
		text = sharedreview.NextRoundPrompt(sharedreview.NextRoundPromptInput{
			ReviewSyncID: row.SyncID,
			Title:        row.Title,
			Round:        row.Round,
			Note:         roundAct.Note,
			Attachments:  roundAct.Attachments,
		})
	} else {
		text = sharedreview.ReviewerPrompt(sharedreview.ReviewerPromptInput{
			ReviewSyncID: row.SyncID,
			Title:        row.Title,
			Round:        row.Round,
			SourceBranch: row.SourceBranch,
			BaseBranch:   row.BaseBranch,
			HeadSHA:      row.HeadSHA,
			BaseSHA:      roundAct.BaseSHA,
			Note:         roundAct.Note,
			Attachments:  roundAct.Attachments,
			Checklist:    roundAct.Checklist,
		})
	}

	target := DeliveryTarget{
		Role:        DeliveryRoleReviewer,
		AgentID:     agentID,
		AgentSyncID: rv.AgentSyncID,
		ProjectID:   row.ProjectID,
		Title:       fmt.Sprintf("审阅：%s", row.Title),
	}
	if useExisting {
		target.Conversation = rv.Conversation
	}
	d := s.messenger.Deliver(ctx, target, text, nil)
	if !useExisting && d.Conversation != "" && (d.State == DeliveryStateSent || d.State == DeliveryStateQueued) {
		s.persistReviewerConversation(ctx, row, rv.AgentSyncID, d.Conversation, d.DeviceFingerprint)
	}
	return &d
}

func (s *reviewSvc) deliverMentionedReviewers(ctx context.Context, row *review_entity.Review, items []mentionDispatchItem) []DeliveryResult {
	if s.messenger == nil || len(items) == 0 {
		return nil
	}
	revs, _ := row.Reviewers()
	revBySync := make(map[string]sharedreview.Reviewer, len(revs))
	for _, rv := range revs {
		if rv.Kind == sharedreview.ActorAgent {
			revBySync[rv.AgentSyncID] = rv
		}
	}
	var out []DeliveryResult
	for _, it := range items {
		rv := revBySync[it.agentSyncID]
		useExisting := false
		if rv.Conversation != "" {
			if ok, err := s.messenger.SessionExists(ctx, rv.Conversation); err == nil && ok {
				useExisting = true
			}
		}
		target := DeliveryTarget{
			Role:        DeliveryRoleReviewer,
			AgentID:     it.agentID,
			AgentSyncID: it.agentSyncID,
			ProjectID:   row.ProjectID,
			Title:       fmt.Sprintf("审阅：%s", row.Title),
		}
		var imgs []chat_svc.SendImage
		if useExisting {
			target.Conversation = rv.Conversation
			imgs = s.collectImagesForDelivery(ctx, rv.Conversation, it.attachments)
		}
		d := s.messenger.Deliver(ctx, target, it.text, imgs)
		if !useExisting && d.Conversation != "" && (d.State == DeliveryStateSent || d.State == DeliveryStateQueued) {
			s.persistReviewerConversation(ctx, row, it.agentSyncID, d.Conversation, d.DeviceFingerprint)
		}
		out = append(out, d)
	}
	return out
}

func (s *reviewSvc) persistReviewerConversation(ctx context.Context, row *review_entity.Review, agentSyncID, conv string, fp devicefp.Carrier) {
	revs, err := row.Reviewers()
	if err != nil {
		return
	}
	changed := false
	for i := range revs {
		if revs[i].Kind == sharedreview.ActorAgent && revs[i].AgentSyncID == agentSyncID {
			revs[i].Conversation = conv
			if fp != "" {
				revs[i].DeviceFingerprint = string(fp)
			}
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	if err := row.SetReviewers(revs); err != nil {
		return
	}
	if err := review_repo.Review().Update(ctx, row); err != nil {
		logger.Ctx(ctx).Warn("review_svc.persistReviewerConversation: update review failed",
			zap.Int64("reviewId", row.ID), zap.Error(err))
		return
	}
	s.notifySyncReviewUpdated(ctx, row)
}

func (s *reviewSvc) deliverApprovedNoCode(ctx context.Context, row *review_entity.Review, summary string) *DeliveryResult {
	if s.messenger == nil || row.OriginConversation == "" {
		return nil
	}
	ok, err := s.messenger.SessionExists(ctx, row.OriginConversation)
	if err != nil || !ok {
		return nil
	}
	msg := sharedreview.ApprovedMessage(sharedreview.ApprovedMessageInput{
		ReviewSyncID: row.SyncID,
		Title:        row.Title,
		Round:        row.Round,
		Summary:      summary,
	})
	d := s.messenger.Deliver(ctx, DeliveryTarget{
		Role:         DeliveryRoleOrigin,
		Conversation: row.OriginConversation,
		AgentID:      row.OriginAgentID,
		AgentSyncID:  row.OriginAgentSyncID,
		ProjectID:    row.ProjectID,
		Title:        row.Title,
	}, msg, nil)
	return &d
}

func latestRoundStateFromActivities(acts []*review_entity.Activity) sharedreview.RoundState {
	var last *review_entity.Activity
	for _, a := range acts {
		if a != nil && a.IsRound() {
			last = a
		}
	}
	if last == nil {
		return sharedreview.RoundState{}
	}
	rc, err := last.RoundContent()
	if err != nil {
		return sharedreview.RoundState{}
	}
	return sharedreview.RoundState{
		Attachments: rc.Attachments,
		Checklist:   rc.Checklist,
	}
}

func latestRoundActivityFromEntities(acts []*review_entity.Activity) sharedreview.Activity {
	var last *review_entity.Activity
	for _, a := range acts {
		if a != nil && a.IsRound() {
			last = a
		}
	}
	if last == nil {
		return sharedreview.Activity{}
	}
	rc, _ := last.RoundContent()
	return sharedreview.Activity{
		Round:       last.Round,
		Note:        rc.Note,
		Attachments: rc.Attachments,
		Checklist:   rc.Checklist,
		HeadSHA:     rc.HeadSHA,
		BaseSHA:     rc.BaseSHA,
		Commits:     rc.Commits,
	}
}
