package review_svc

import (
	"context"
	"fmt"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func (s *reviewSvc) OpenThread(ctx context.Context, req *OpenThreadRequest) (*ThreadMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, _, err := s.normalizeActor(ctx, req.Actor)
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
	if err := sharedreview.ValidateThread(sharedreview.ThreadInput{
		Anchor:    req.Anchor,
		Path:      req.Path,
		Side:      req.Side,
		StartLine: req.StartLine,
		EndLine:   req.EndLine,
		X:         req.X,
		Y:         req.Y,
		ItemID:    req.ItemID,
	}); err != nil {
		return nil, mapReviewError(ctx, err)
	}
	if err := sharedreview.ValidateComment(req.Body, atts); err != nil {
		return nil, mapReviewError(ctx, err)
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
	if !row.IsOpen() {
		return nil, i18n.NewError(ctx, code.ReviewNotOpen)
	}

	round := req.Round
	if round <= 0 {
		round = row.Round
	}
	// 对话串只能挂在已存在的轮次上（与服务端同一口径）：否则永远进不了任何一轮的消息。
	if round > row.Round {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	anchor := strings.TrimSpace(req.Anchor)
	if anchor == "" {
		anchor = sharedreview.AnchorCode
	}
	now := s.now()
	th := &review_entity.Thread{
		ReviewID:         row.ID,
		Round:            round,
		Anchor:           anchor,
		Path:             strings.TrimSpace(req.Path),
		AttachmentSHA256: strings.ToLower(strings.TrimSpace(req.AttachmentSHA256)),
		Side:             strings.TrimSpace(req.Side),
		StartLine:        req.StartLine,
		EndLine:          req.EndLine,
		X:                req.X,
		Y:                req.Y,
		ItemID:           strings.TrimSpace(req.ItemID),
		Snippet:          req.Snippet,
		Draft:            actor.Kind == sharedreview.ActorUser,
		Createtime:       now,
		Updatetime:       now,
	}
	th.EnsureSyncID()

	cm := &review_entity.Comment{
		ReviewID:         row.ID,
		ActorKind:        actor.Kind,
		ActorAgentID:     actor.AgentID,
		ActorAgentSyncID: actor.AgentSyncID,
		Body:             req.Body,
		Createtime:       now,
		Updatetime:       now,
	}
	if err := cm.SetAttachments(atts); err != nil {
		return nil, err
	}
	cm.EnsureSyncID()

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		if err := review_repo.ReviewThread().Create(txCtx, th); err != nil {
			return err
		}
		cm.ThreadID = th.ID
		return review_repo.ReviewComment().Create(txCtx, cm)
	}); err != nil {
		return nil, err
	}

	s.ensureUploaded(ctx, attHashes)
	sync_svc.NotifyCreate(ctx, syncwire.KindReviewThread, th.ID, th.SyncMeta)
	sync_svc.NotifyCreate(ctx, syncwire.KindReviewComment, cm.ID, cm.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewThread, syncwire.KindReviewComment)

	return &ThreadMutationResult{
		ThreadID:      th.ID,
		ThreadSyncID:  th.SyncID,
		CommentID:     cm.ID,
		CommentSyncID: cm.SyncID,
	}, nil
}

func (s *reviewSvc) EditThread(ctx context.Context, req *EditThreadRequest) (*ThreadMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, _, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}

	var atts []sharedreview.Attachment
	var attHashes []string
	if req.Attachments != nil {
		atts, attHashes, err = s.resolveAttachments(ctx, *req.Attachments)
		if err != nil {
			return nil, err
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
	if !row.IsOpen() {
		return nil, i18n.NewError(ctx, code.ReviewNotOpen)
	}

	th, err := s.resolveThread(ctx, row.ID, req.ThreadID, req.ThreadRef)
	if err != nil {
		return nil, err
	}
	if !th.Draft {
		return nil, i18n.NewError(ctx, code.ReviewNotDraft)
	}
	// 草稿只能由本人（用户）编辑。
	if actor.Kind != sharedreview.ActorUser {
		return nil, i18n.NewError(ctx, code.ReviewNotAuthor)
	}

	comments, err := review_repo.ReviewComment().ListByThread(ctx, th.ID)
	if err != nil {
		return nil, err
	}
	if len(comments) == 0 {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	first := comments[0]
	if first.ActorKind != sharedreview.ActorUser {
		return nil, i18n.NewError(ctx, code.ReviewNotAuthor)
	}

	effectiveAtts := atts
	if req.Attachments == nil {
		effectiveAtts, _ = first.Attachments()
	}
	if err := sharedreview.ValidateComment(req.Body, effectiveAtts); err != nil {
		return nil, mapReviewError(ctx, err)
	}

	first.Body = req.Body
	if req.Attachments != nil {
		if err := first.SetAttachments(atts); err != nil {
			return nil, err
		}
	}
	first.Updatetime = s.now()

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		return review_repo.ReviewComment().Update(txCtx, first)
	}); err != nil {
		return nil, err
	}

	s.ensureUploaded(ctx, attHashes)
	sync_svc.NotifyUpdate(ctx, syncwire.KindReviewComment, first.ID, first.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewComment)

	return &ThreadMutationResult{
		ThreadID:      th.ID,
		ThreadSyncID:  th.SyncID,
		CommentID:     first.ID,
		CommentSyncID: first.SyncID,
	}, nil
}

func (s *reviewSvc) DeleteThread(ctx context.Context, req *DeleteThreadRequest) error {
	if req == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, _, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return err
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return err
	}
	if row == nil {
		return i18n.NewError(ctx, code.ReviewNotFound)
	}
	if !row.IsOpen() {
		return i18n.NewError(ctx, code.ReviewNotOpen)
	}

	th, err := s.resolveThread(ctx, row.ID, req.ThreadID, req.ThreadRef)
	if err != nil {
		return err
	}
	if !th.Draft {
		return i18n.NewError(ctx, code.ReviewNotDraft)
	}
	if actor.Kind != sharedreview.ActorUser {
		return i18n.NewError(ctx, code.ReviewNotAuthor)
	}

	comments, err := review_repo.ReviewComment().ListByThread(ctx, th.ID)
	if err != nil {
		return err
	}
	if len(comments) > 0 && comments[0].ActorKind != sharedreview.ActorUser {
		return i18n.NewError(ctx, code.ReviewNotAuthor)
	}

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		return review_repo.ReviewThread().Delete(txCtx, th.ID)
	}); err != nil {
		return err
	}

	sync_svc.NotifyDelete(ctx, syncwire.KindReviewThread, th.ID, th.SyncMeta)
	for _, c := range comments {
		sync_svc.NotifyDelete(ctx, syncwire.KindReviewComment, c.ID, c.SyncMeta)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindReviewThread, syncwire.KindReviewComment)
	return nil
}

func (s *reviewSvc) ResolveThread(ctx context.Context, req *ResolveThreadRequest) (*ThreadMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, _, err := s.normalizeActor(ctx, req.Actor); err != nil {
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

	th, err := s.resolveThread(ctx, row.ID, req.ThreadID, req.ThreadRef)
	if err != nil {
		return nil, err
	}
	if th.Draft {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	th.Resolved = req.Resolved
	th.Updatetime = s.now()
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		return review_repo.ReviewThread().Update(txCtx, th)
	}); err != nil {
		return nil, err
	}

	sync_svc.NotifyUpdate(ctx, syncwire.KindReviewThread, th.ID, th.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewThread)
	return &ThreadMutationResult{
		ThreadID:     th.ID,
		ThreadSyncID: th.SyncID,
	}, nil
}

func (s *reviewSvc) Reply(ctx context.Context, req *ReplyRequest) (*CommentMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return s.createComment(ctx, req.Actor, req.ReviewID, req.ReviewRef, req.ThreadID, req.ThreadRef, req.Body, req.Attachments, req.ToAgents, true, false)
}

func (s *reviewSvc) Comment(ctx context.Context, req *CommentRequest) (*CommentMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return s.createComment(ctx, req.Actor, req.ReviewID, req.ReviewRef, 0, "", req.Body, req.Attachments, req.ToAgents, false, req.PublishDrafts)
}

func (s *reviewSvc) createComment(
	ctx context.Context,
	rawActor Actor,
	reqReviewID int64,
	reqReviewRef string,
	reqThreadID int64,
	reqThreadRef string,
	body string,
	rawAtts []AttachmentRefInput,
	rawToAgents []string,
	isReply bool,
	publishDrafts bool,
) (*CommentMutationResult, error) {
	actor, sharedActor, err := s.normalizeActor(ctx, rawActor)
	if err != nil {
		return nil, err
	}
	reviewID, err := s.resolveReviewID(ctx, reqReviewID, reqReviewRef)
	if err != nil {
		return nil, err
	}
	atts, attHashes, err := s.resolveAttachments(ctx, rawAtts)
	if err != nil {
		return nil, err
	}
	publishDrafts = publishDrafts && actor.Kind == sharedreview.ActorUser
	// 正文与附件都空：只有带着草稿时才放行，有没有草稿要到事务里才知道。
	blank := strings.TrimSpace(body) == "" && len(atts) == 0
	if !blank || !publishDrafts {
		if err := sharedreview.ValidateComment(body, atts); err != nil {
			return nil, mapReviewError(ctx, err)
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
	// 已合并或已关闭的审阅允许回复对话串，但拒绝写概览普通评论。
	if !isReply && !row.IsOpen() {
		return nil, i18n.NewError(ctx, code.ReviewNotOpen)
	}

	var th *review_entity.Thread
	if isReply {
		th, err = s.resolveThread(ctx, row.ID, reqThreadID, reqThreadRef)
		if err != nil {
			return nil, err
		}
		if th.Draft {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
	}

	// 只有用户的 @ 才派发 agent；agent 写的 @ 仅作纯文本。
	var mentionTargets []mentionDispatchItem
	var toAgentSyncIDs []string
	var savedReqActs []*review_entity.Activity
	var cm *review_entity.Comment
	var drafts *publishedDrafts
	now := s.now()

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}

		if publishDrafts {
			drafts, err = publishUserDrafts(txCtx, row, now)
			if err != nil {
				return err
			}
			if blank && !drafts.hasContent() {
				return mapReviewError(txCtx, sharedreview.ErrNeedsContent)
			}
		}

		// 查找清单项标题（若是清单锚点，给消息文案用）。
		itemTitle := ""
		if th != nil && th.Anchor == sharedreview.AnchorChecklist {
			if acts, aerr := review_repo.ReviewActivity().ListByReview(txCtx, row.ID); aerr == nil {
				la := latestRoundActivityFromEntities(acts)
				for _, it := range la.Checklist {
					if it.ID == th.ItemID {
						itemTitle = it.Title
						break
					}
				}
			}
		}

		reviewChanged := false
		if actor.Kind == sharedreview.ActorUser && len(rawToAgents) > 0 {
			for _, ref := range dedupNonEmpty(rawToAgents) {
				agID, agSync, _, err := s.resolveAgentByIDOrSync(txCtx, 0, ref)
				if err != nil {
					return err
				}
				toAgentSyncIDs = append(toAgentSyncIDs, agSync)

				isDeliverer := agSync == cur.OriginAgentSyncID && cur.OriginAgentSyncID != ""
				var promptText string
				if !isDeliverer && row.IsOpen() {
					var reqAct sharedreview.Activity
					cur, reqAct, err = sharedreview.AddReviewer(cur, sharedActor, sharedreview.Reviewer{
						Kind:        sharedreview.ActorAgent,
						AgentSyncID: agSync,
					}, now)
					if err != nil {
						return mapReviewError(txCtx, err)
					}
					reviewChanged = true
					rae, err := s.activityToEntity(row.ID, reqAct, actor.AgentID, 0, agID)
					if err != nil {
						return err
					}
					if err := review_repo.ReviewActivity().Append(txCtx, rae); err != nil {
						return err
					}
					savedReqActs = append(savedReqActs, rae)
				}
				if isDeliverer {
					promptText = buildCommentMessage(row, th, itemTitle, drafts.bodyWith(body), atts)
				} else {
					promptText = buildMentionMessage(row, th, itemTitle, drafts.bodyWith(body), atts)
				}
				mentionTargets = append(mentionTargets, mentionDispatchItem{
					agentID:     agID,
					agentSyncID: agSync,
					text:        drafts.appendTo(promptText),
					attachments: drafts.withAttachments(atts),
				})
			}
			if reviewChanged {
				if err := applySharedReview(row, cur); err != nil {
					return err
				}
				if err := review_repo.Review().Update(txCtx, row); err != nil {
					return err
				}
			}
		}

		if blank {
			return nil
		}
		cm = &review_entity.Comment{
			ReviewID:         row.ID,
			ActorKind:        actor.Kind,
			ActorAgentID:     actor.AgentID,
			ActorAgentSyncID: actor.AgentSyncID,
			Body:             body,
			Createtime:       now,
			Updatetime:       now,
		}
		if th != nil {
			cm.ThreadID = th.ID
		}
		if err := cm.SetAttachments(atts); err != nil {
			return err
		}
		if err := cm.SetToAgentSyncIDs(toAgentSyncIDs); err != nil {
			return err
		}
		cm.EnsureSyncID()
		return review_repo.ReviewComment().Create(txCtx, cm)
	}); err != nil {
		return nil, err
	}

	s.ensureUploaded(ctx, attHashes)
	drafts.notifySync(ctx)
	if cm != nil {
		sync_svc.NotifyCreate(ctx, syncwire.KindReviewComment, cm.ID, cm.SyncMeta)
	}
	if len(savedReqActs) > 0 {
		s.notifySyncReviewUpdated(ctx, row, savedReqActs...)
	} else {
		sync_svc.NotifyConfigChanged(syncwire.KindReviewComment)
	}

	// agent 写回复时清除该对话串的「仅在对话里回复」追踪。
	if actor.Kind == sharedreview.ActorAgent && th != nil {
		s.clearThreadReplyWatch(th.ID)
	}

	result := &CommentMutationResult{}
	if cm != nil {
		result.CommentID, result.CommentSyncID = cm.ID, cm.SyncID
	}
	// agent 写的回复与评论只发布、不投递消息。
	if actor.Kind != sharedreview.ActorUser || s.messenger == nil {
		return result, nil
	}

	var mainDelivery *DeliveryResult
	var deliveries []DeliveryResult

	if len(mentionTargets) > 0 {
		// 有 @ agent 时只发给被 @ 的那些 agent。
		revs, _ := row.Reviewers()
		revBySync := make(map[string]sharedreview.Reviewer, len(revs))
		for _, rv := range revs {
			if rv.Kind == sharedreview.ActorAgent {
				revBySync[rv.AgentSyncID] = rv
			}
		}
		for _, mt := range mentionTargets {
			isDeliverer := mt.agentSyncID == row.OriginAgentSyncID && row.OriginAgentSyncID != ""
			var d DeliveryResult
			if isDeliverer && row.OriginConversation != "" {
				if ok, serr := s.messenger.SessionExists(ctx, row.OriginConversation); serr == nil && ok {
					imgs := s.collectImagesForDelivery(ctx, row.OriginConversation, mt.attachments)
					d = s.messenger.Deliver(ctx, DeliveryTarget{
						Role:         DeliveryRoleOrigin,
						Conversation: row.OriginConversation,
						AgentID:      mt.agentID,
						AgentSyncID:  mt.agentSyncID,
						ProjectID:    row.ProjectID,
						Title:        row.Title,
					}, mt.text, imgs)
				}
			}
			if d.State == DeliveryStateNone {
				rv := revBySync[mt.agentSyncID]
				useExisting := false
				if rv.Conversation != "" {
					if ok, serr := s.messenger.SessionExists(ctx, rv.Conversation); serr == nil && ok {
						useExisting = true
					}
				}
				target := DeliveryTarget{
					Role:        DeliveryRoleReviewer,
					AgentID:     mt.agentID,
					AgentSyncID: mt.agentSyncID,
					ProjectID:   row.ProjectID,
					Title:       fmt.Sprintf("审阅：%s", row.Title),
				}
				var imgs []chat_svc.SendImage
				if useExisting {
					target.Conversation = rv.Conversation
					imgs = s.collectImagesForDelivery(ctx, rv.Conversation, mt.attachments)
				}
				d = s.messenger.Deliver(ctx, target, mt.text, imgs)
				if !useExisting && d.Conversation != "" && (d.State == DeliveryStateSent || d.State == DeliveryStateQueued) {
					s.persistReviewerConversation(ctx, row, mt.agentSyncID, d.Conversation, d.DeviceFingerprint)
				}
			}
			if d.State != DeliveryStateNone {
				deliveries = append(deliveries, d)
				if mainDelivery == nil {
					dc := d
					mainDelivery = &dc
				}
				if isReply && th != nil && d.Conversation != "" && (d.State == DeliveryStateSent || d.State == DeliveryStateQueued) {
					s.trackThreadReplyWatch(d.Conversation, row.ID, th.ID, th.SyncID, now)
				}
			}
		}
	} else if row.OriginConversation != "" {
		// 没有 @ 时发给来源会话（来源会话不在则不发）。
		if ok, serr := s.messenger.SessionExists(ctx, row.OriginConversation); serr == nil && ok {
			itemTitle := ""
			if th != nil && th.Anchor == sharedreview.AnchorChecklist {
				if acts, aerr := review_repo.ReviewActivity().ListByReview(ctx, row.ID); aerr == nil {
					la := latestRoundActivityFromEntities(acts)
					for _, it := range la.Checklist {
						if it.ID == th.ItemID {
							itemTitle = it.Title
							break
						}
					}
				}
			}
			var text string
			if mainBody := drafts.bodyWith(body); strings.TrimSpace(mainBody) != "" || len(atts) > 0 {
				text = buildCommentMessage(row, th, itemTitle, mainBody, atts)
			}
			text = drafts.appendTo(text)
			imgs := s.collectImagesForDelivery(ctx, row.OriginConversation, drafts.withAttachments(atts))
			d := s.messenger.Deliver(ctx, DeliveryTarget{
				Role:         DeliveryRoleOrigin,
				Conversation: row.OriginConversation,
				AgentID:      row.OriginAgentID,
				AgentSyncID:  row.OriginAgentSyncID,
				ProjectID:    row.ProjectID,
				Title:        row.Title,
			}, text, imgs)
			mainDelivery = &d
			deliveries = append(deliveries, d)
			if isReply && th != nil && d.Conversation != "" && (d.State == DeliveryStateSent || d.State == DeliveryStateQueued) {
				s.trackThreadReplyWatch(d.Conversation, row.ID, th.ID, th.SyncID, now)
			}
		}
	}

	// 只有唯一一份、且还在排队时才记下排队标识：它就是「可以撤回」的依据，撤回必须拦得住
	// 这条评论的每一份。草稿随它一起发出时也不记：撤回评论收不回已发布的草稿。
	if cm != nil && !drafts.hasContent() && len(deliveries) == 1 && deliveries[0].State == DeliveryStateQueued && deliveries[0].QueueID != "" {
		s.recordQueuedDelivery(ctx, cm, deliveries[0].Conversation, deliveries[0].QueueID)
	}

	result.Delivery, result.Deliveries = mainDelivery, deliveries
	return result, nil
}

func (s *reviewSvc) recordQueuedDelivery(ctx context.Context, cm *review_entity.Comment, conversation, queueID string) {
	cm.DeliveredConversation = conversation
	cm.DeliveredQueueID = queueID
	if err := review_repo.ReviewComment().UpdateDelivery(ctx, cm.ID, conversation, queueID); err != nil {
		logger.Ctx(ctx).Warn("review_svc.recordQueuedDelivery: update comment delivery failed",
			zap.Int64("commentId", cm.ID), zap.Error(err))
		return
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindReviewComment, cm.ID, cm.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewComment)
}

func (s *reviewSvc) WithdrawComment(ctx context.Context, req *WithdrawCommentRequest) error {
	if req == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, _, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return err
	}
	if actor.Kind != sharedreview.ActorUser {
		return i18n.NewError(ctx, code.ReviewNotAuthor)
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return err
	}

	unlock := s.locks.lock(reviewID)
	defer unlock()

	cm, err := s.resolveComment(ctx, reviewID, req.CommentID, req.CommentRef)
	if err != nil {
		return err
	}
	if cm.ActorKind != sharedreview.ActorUser {
		return i18n.NewError(ctx, code.ReviewNotAuthor)
	}
	if cm.DeliveredConversation == "" || cm.DeliveredQueueID == "" || s.messenger == nil {
		return i18n.NewError(ctx, code.ReviewCommentAlreadyTaken)
	}

	// 先经 chat_svc.CancelQueued 撤回排队项；已被取走时拒绝且不删评论。
	if err := s.messenger.CancelQueued(ctx, cm.DeliveredConversation, cm.DeliveredQueueID); err != nil {
		return i18n.NewError(ctx, code.ReviewCommentAlreadyTaken)
	}
	// 这条回复不会有人回答了，别再等那一轮结束。
	if cm.ThreadID > 0 {
		s.clearThreadReplyWatch(cm.ThreadID)
	}

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		return review_repo.ReviewComment().Delete(txCtx, cm.ID)
	}); err != nil {
		return err
	}

	sync_svc.NotifyDelete(ctx, syncwire.KindReviewComment, cm.ID, cm.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindReviewComment)
	logger.Ctx(ctx).Info("review_svc.WithdrawComment: comment withdrawn",
		zap.Int64("reviewId", reviewID), zap.Int64("commentId", cm.ID))
	return nil
}

func (s *reviewSvc) SetMark(ctx context.Context, req *SetMarkRequest) (*MarkMutationResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	actor, sharedActor, err := s.normalizeActor(ctx, req.Actor)
	if err != nil {
		return nil, err
	}
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	markVal := strings.TrimSpace(req.Mark)
	switch markVal {
	case sharedreview.MarkApproved, sharedreview.MarkChanges, sharedreview.MarkNone:
	default:
		return nil, i18n.NewError(ctx, code.InvalidParameter)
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
	if !row.IsOpen() {
		return nil, i18n.NewError(ctx, code.ReviewNotOpen)
	}

	isDraft := sharedActor.Kind == sharedreview.ActorUser
	now := s.now()
	var saved *review_entity.Mark
	var deleted *review_entity.Mark
	var created bool

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		// 校验条目在当前轮完成清单中存在。
		acts, err := review_repo.ReviewActivity().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		latest := latestRoundActivityFromEntities(acts)
		found := false
		for _, it := range latest.Checklist {
			if it.ID == itemID {
				found = true
				break
			}
		}
		if !found {
			return i18n.NewError(txCtx, code.ReviewNotFound)
		}

		existing, err := review_repo.ReviewMark().FindByKey(txCtx, row.ID, row.Round, itemID, sharedActor.Kind, sharedActor.AgentSyncID, isDraft)
		if err != nil {
			return err
		}

		if !isDraft && markVal == sharedreview.MarkNone {
			// agent 清除已发布标记直接删除行。
			if existing != nil {
				if err := review_repo.ReviewMark().Delete(txCtx, existing.ID); err != nil {
					return err
				}
				deleted = existing
			}
			return nil
		}

		if existing != nil {
			existing.Mark = markVal
			existing.Updatetime = now
			if err := review_repo.ReviewMark().Update(txCtx, existing); err != nil {
				return err
			}
			saved = existing
			return nil
		}

		m := &review_entity.Mark{
			ReviewID:         row.ID,
			Round:            row.Round,
			ItemID:           itemID,
			ActorKind:        sharedActor.Kind,
			ActorAgentID:     actor.AgentID,
			ActorAgentSyncID: sharedActor.AgentSyncID,
			Mark:             markVal,
			Draft:            isDraft,
			Createtime:       now,
			Updatetime:       now,
		}
		m.EnsureSyncID()
		if err := review_repo.ReviewMark().Create(txCtx, m); err != nil {
			return err
		}
		saved = m
		created = true
		return nil
	}); err != nil {
		return nil, err
	}

	if deleted != nil {
		sync_svc.NotifyDelete(ctx, syncwire.KindReviewMark, deleted.ID, deleted.SyncMeta)
		sync_svc.NotifyConfigChanged(syncwire.KindReviewMark)
		return &MarkMutationResult{ItemID: itemID, Mark: sharedreview.MarkNone, Draft: isDraft}, nil
	}
	if saved != nil {
		if created {
			sync_svc.NotifyCreate(ctx, syncwire.KindReviewMark, saved.ID, saved.SyncMeta)
		} else {
			sync_svc.NotifyUpdate(ctx, syncwire.KindReviewMark, saved.ID, saved.SyncMeta)
		}
		sync_svc.NotifyConfigChanged(syncwire.KindReviewMark)
		return &MarkMutationResult{
			MarkID:     saved.ID,
			MarkSyncID: saved.SyncID,
			ItemID:     saved.ItemID,
			Mark:       saved.Mark,
			Draft:      saved.Draft,
		}, nil
	}
	return &MarkMutationResult{ItemID: itemID, Mark: markVal, Draft: isDraft}, nil
}

func (s *reviewSvc) ApproveAllMarks(ctx context.Context, req *ApproveAllMarksRequest) (*ApproveAllMarksResult, error) {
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
	if !row.IsOpen() {
		return nil, i18n.NewError(ctx, code.ReviewNotOpen)
	}

	isDraft := sharedActor.Kind == sharedreview.ActorUser
	now := s.now()
	var createdMarks []*review_entity.Mark
	var updatedMarks []*review_entity.Mark
	var itemIDs []string

	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		acts, err := review_repo.ReviewActivity().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		marks, err := review_repo.ReviewMark().ListByReview(txCtx, row.ID)
		if err != nil {
			return err
		}
		var roundChecklists []sharedreview.RoundChecklist
		for _, a := range acts {
			if a.IsRound() {
				cl, _ := a.Checklist()
				roundChecklists = append(roundChecklists, sharedreview.RoundChecklist{Round: a.Round, Items: cl})
			}
		}
		sharedMarks := make([]sharedreview.Mark, 0, len(marks))
		existingByItem := make(map[string]*review_entity.Mark)
		for _, m := range marks {
			sharedMarks = append(sharedMarks, m.ToShared())
			if m.Round == row.Round && m.Draft == isDraft && m.ActorKind == sharedActor.Kind && m.ActorAgentSyncID == sharedActor.AgentSyncID {
				existingByItem[m.ItemID] = m
			}
		}
		view := sharedreview.ChecklistView(roundChecklists, sharedMarks, sharedActor)
		for _, cv := range view {
			if cv.Change == sharedreview.ChangeRemoved {
				continue
			}
			// 只标记当前轮「已完成（done）」且尚未有生效标记的条目。
			if cv.Item.State != sharedreview.ItemDone || cv.EffectiveMark != sharedreview.MarkNone {
				continue
			}
			if ex := existingByItem[cv.Item.ID]; ex != nil {
				ex.Mark = sharedreview.MarkApproved
				ex.Updatetime = now
				if err := review_repo.ReviewMark().Update(txCtx, ex); err != nil {
					return err
				}
				updatedMarks = append(updatedMarks, ex)
			} else {
				m := &review_entity.Mark{
					ReviewID:         row.ID,
					Round:            row.Round,
					ItemID:           cv.Item.ID,
					ActorKind:        sharedActor.Kind,
					ActorAgentID:     actor.AgentID,
					ActorAgentSyncID: sharedActor.AgentSyncID,
					Mark:             sharedreview.MarkApproved,
					Draft:            isDraft,
					Createtime:       now,
					Updatetime:       now,
				}
				m.EnsureSyncID()
				if err := review_repo.ReviewMark().Create(txCtx, m); err != nil {
					return err
				}
				createdMarks = append(createdMarks, m)
			}
			itemIDs = append(itemIDs, cv.Item.ID)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	for _, m := range createdMarks {
		sync_svc.NotifyCreate(ctx, syncwire.KindReviewMark, m.ID, m.SyncMeta)
	}
	for _, m := range updatedMarks {
		sync_svc.NotifyUpdate(ctx, syncwire.KindReviewMark, m.ID, m.SyncMeta)
	}
	if len(itemIDs) > 0 {
		sync_svc.NotifyConfigChanged(syncwire.KindReviewMark)
	}
	return &ApproveAllMarksResult{
		UpdatedCount: len(itemIDs),
		ItemIDs:      itemIDs,
	}, nil
}

func (s *reviewSvc) resolveThread(ctx context.Context, reviewID, threadID int64, threadRef string) (*review_entity.Thread, error) {
	var th *review_entity.Thread
	var err error
	if threadID > 0 {
		th, err = review_repo.ReviewThread().Find(ctx, threadID)
	} else if ref := strings.TrimSpace(threadRef); ref != "" {
		th, err = review_repo.ReviewThread().FindBySyncID(ctx, ref)
	} else {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if err != nil {
		return nil, err
	}
	if th == nil || th.ReviewID != reviewID {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	return th, nil
}

func (s *reviewSvc) resolveComment(ctx context.Context, reviewID, commentID int64, commentRef string) (*review_entity.Comment, error) {
	var cm *review_entity.Comment
	var err error
	if commentID > 0 {
		cm, err = review_repo.ReviewComment().Find(ctx, commentID)
	} else if ref := strings.TrimSpace(commentRef); ref != "" {
		cm, err = review_repo.ReviewComment().FindBySyncID(ctx, ref)
	} else {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if err != nil {
		return nil, err
	}
	if cm == nil || cm.ReviewID != reviewID {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	return cm, nil
}

func buildCommentMessage(row *review_entity.Review, th *review_entity.Thread, itemTitle, body string, atts []sharedreview.Attachment) string {
	in := sharedreview.CommentMessageInput{
		ReviewSyncID: row.SyncID,
		Title:        row.Title,
		ActorKind:    sharedreview.ActorUser,
		Body:         body,
		Attachments:  atts,
	}
	if th != nil {
		in.ThreadSyncID = th.SyncID
		in.Anchor = th.Anchor
		in.Path = th.Path
		in.Side = th.Side
		in.StartLine = th.StartLine
		in.EndLine = th.EndLine
		in.X = th.X
		in.Y = th.Y
		in.ItemID = th.ItemID
		in.ItemTitle = itemTitle
	}
	return sharedreview.CommentMessage(in)
}

func buildMentionMessage(row *review_entity.Review, th *review_entity.Thread, itemTitle, body string, atts []sharedreview.Attachment) string {
	in := sharedreview.MentionPromptInput{
		ReviewSyncID: row.SyncID,
		Title:        row.Title,
		Round:        row.Round,
		ActorKind:    sharedreview.ActorUser,
		Body:         body,
		Attachments:  atts,
	}
	if th != nil {
		in.ThreadSyncID = th.SyncID
		in.Anchor = th.Anchor
		in.Path = th.Path
		in.Side = th.Side
		in.StartLine = th.StartLine
		in.EndLine = th.EndLine
		in.X = th.X
		in.Y = th.Y
		in.ItemID = th.ItemID
		in.ItemTitle = itemTitle
	}
	return sharedreview.MentionPrompt(in)
}
