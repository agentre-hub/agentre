package review_svc

import (
	"context"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// targetOfReview 按审阅创建时永久记录的宿主信息组装 Target；不重新 ResolveTarget。
func (s *reviewSvc) targetOfReview(ctx context.Context, row *review_entity.Review) Target {
	t := Target{
		Kind:              row.HostKind,
		DeviceFingerprint: row.HostDeviceFingerprint,
		Path:              row.HostPath,
		ProjectID:         row.ProjectID,
	}
	if row.HostKind == sharedreview.HostServer && row.ProjectID > 0 {
		if pRepo := project_repo.Project(); pRepo != nil {
			if proj, err := pRepo.Find(ctx, row.ProjectID); err == nil && proj != nil {
				t.ProjectSyncID = strings.TrimSpace(proj.SyncID)
			}
		}
	}
	return t
}

// withOriginPushSource 给托管审阅的 Target 补上推送来源：源分支的新提交在来源会话所在的
// 机器 / 目录（可能是 agentred 或 worktree），不在项目默认目录。来源会话已不在时保持原样，
// 由 PushSource 回落到项目目录。
func (s *reviewSvc) withOriginPushSource(ctx context.Context, row *review_entity.Review, t Target) Target {
	conv := strings.TrimSpace(row.OriginConversation)
	if t.Kind != sharedreview.HostServer || conv == "" || s.host == nil {
		return t
	}
	sess, err := chat_repo.Session().FindByConversationID(ctx, conv)
	if err != nil || sess == nil {
		return t
	}
	pt, err := s.host.ResolveTarget(ctx, row.ProjectID, sess.ID)
	if err != nil || pt.Kind != sharedreview.HostServer {
		return t
	}
	t.PushDeviceFingerprint = pt.PushDeviceFingerprint
	t.PushPath = pt.PushPath
	return t
}

func (s *reviewSvc) Branches(ctx context.Context, req *BranchesRequest) (*BranchesResult, error) {
	if req == nil || req.ProjectID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "host not configured"}
	}
	target, err := s.host.ResolveTarget(ctx, req.ProjectID, req.SessionID)
	if err != nil {
		return nil, err
	}
	heads, err := s.host.Heads(ctx, target)
	if err != nil {
		return nil, err
	}
	if target.Kind == sharedreview.HostServer {
		heads.Heads = s.mergeSessionHeads(ctx, target, heads.Heads)
	}
	return &BranchesResult{
		Target:               target,
		Heads:                heads.Heads,
		DefaultBase:          heads.DefaultBase,
		OriginHeads:          heads.OriginHeads,
		OriginHasDefaultBase: heads.OriginHasDefaultBase,
	}, nil
}

// mergeSessionHeads 处理托管宿主的分支列表：裸仓库的 HEAD 只是默认分支，不是谁的检出，
// 一律不标当前分支；从会话发起时（带 PushPath）再并入会话所在机器的本地分支，当前分支以
// 会话检出的为准——发起时会先把源分支推到托管仓库。读不到会话机器时只用托管仓库的列表。
func (s *reviewSvc) mergeSessionHeads(ctx context.Context, target Target, hosted []gitkit.Head) []gitkit.Head {
	out := make([]gitkit.Head, 0, len(hosted))
	index := make(map[string]int, len(hosted))
	for _, h := range hosted {
		h.Current = false
		index[h.Name] = len(out)
		out = append(out, h)
	}
	if strings.TrimSpace(target.PushPath) == "" {
		return out
	}
	local, err := s.host.Heads(ctx, Target{
		Kind:              sharedreview.HostMachine,
		DeviceFingerprint: target.PushDeviceFingerprint,
		Path:              target.PushPath,
	})
	if err != nil {
		logger.Ctx(ctx).Warn("review_svc.Branches: read session machine heads failed",
			zap.String("projectSyncId", target.ProjectSyncID), zap.Error(err))
		return out
	}
	for _, h := range local.Heads {
		if i, ok := index[h.Name]; ok {
			out[i].Current = h.Current
			continue
		}
		index[h.Name] = len(out)
		out = append(out, h)
	}
	return out
}

func (s *reviewSvc) FilesOf(ctx context.Context, req *FilesOfRequest) (*FilesOfResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}
	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if !row.HasCode() {
		return nil, i18n.NewError(ctx, code.ReviewNoCode)
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "host not configured"}
	}

	acts, err := review_repo.ReviewActivity().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	roundsByNum := make(map[int]*review_entity.Activity)
	var latestRound *review_entity.Activity
	for _, a := range acts {
		if a == nil || !a.IsRound() {
			continue
		}
		roundsByNum[a.Round] = a
		if latestRound == nil || a.Round > latestRound.Round {
			latestRound = a
		}
	}

	target := s.targetOfReview(ctx, row)
	rngKind := strings.TrimSpace(req.Range)
	if rngKind == "" {
		rngKind = DiffRangeAll
	}

	switch rngKind {
	case DiffRangeAll:
		baseRef := row.BaseBranch
		headRef := row.HeadSHA
		if latestRound != nil {
			if strings.TrimSpace(latestRound.BaseSHA) != "" {
				baseRef = strings.TrimSpace(latestRound.BaseSHA)
			}
			if strings.TrimSpace(latestRound.HeadSHA) != "" {
				headRef = strings.TrimSpace(latestRound.HeadSHA)
			}
		}
		if headRef == "" {
			headRef = row.SourceBranch
		}
		rng, err := s.forkRange(ctx, target, baseRef, headRef)
		if err != nil {
			return nil, err
		}
		return &FilesOfResult{
			BaseCommit: rng.MergeBase,
			HeadCommit: rng.Head,
			MergeBase:  rng.MergeBase,
			BaseMoved:  false,
			Files:      rng.Files,
			Commits:    rng.Commits,
			Truncated:  rng.Truncated,
		}, nil

	case DiffRangeRound:
		if req.Round <= 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		rAct := roundsByNum[req.Round]
		if rAct == nil {
			return nil, i18n.NewError(ctx, code.ReviewNotFound)
		}
		baseRef := strings.TrimSpace(rAct.BaseSHA)
		if baseRef == "" {
			baseRef = row.BaseBranch
		}
		headRef := strings.TrimSpace(rAct.HeadSHA)
		if headRef == "" {
			headRef = row.HeadSHA
		}
		rng, err := s.forkRange(ctx, target, baseRef, headRef)
		if err != nil {
			return nil, err
		}
		return &FilesOfResult{
			BaseCommit: rng.MergeBase,
			HeadCommit: rng.Head,
			MergeBase:  rng.MergeBase,
			BaseMoved:  false,
			Files:      rng.Files,
			Commits:    rng.Commits,
			Truncated:  rng.Truncated,
		}, nil

	case DiffRangeSincePrevious:
		curNum := req.Round
		if curNum <= 0 {
			curNum = row.Round
		}
		curAct := roundsByNum[curNum]
		if curAct == nil {
			return nil, i18n.NewError(ctx, code.ReviewNotFound)
		}
		if curNum <= 1 || roundsByNum[curNum-1] == nil {
			// 第一轮没有上一轮，退化为本轮相对基线的完整 diff。
			baseRef := strings.TrimSpace(curAct.BaseSHA)
			if baseRef == "" {
				baseRef = row.BaseBranch
			}
			rng, err := s.forkRange(ctx, target, baseRef, curAct.HeadSHA)
			if err != nil {
				return nil, err
			}
			return &FilesOfResult{
				BaseCommit: rng.MergeBase,
				HeadCommit: rng.Head,
				MergeBase:  rng.MergeBase,
				BaseMoved:  false,
				Files:      rng.Files,
				Commits:    rng.Commits,
				Truncated:  rng.Truncated,
			}, nil
		}

		prevAct := roundsByNum[curNum-1]
		var prevMergeBase, curMergeBase string
		baseMoved := false
		if strings.TrimSpace(prevAct.BaseSHA) != "" && strings.TrimSpace(prevAct.HeadSHA) != "" &&
			strings.TrimSpace(curAct.BaseSHA) != "" && strings.TrimSpace(curAct.HeadSHA) != "" {
			prevRng, err := s.forkRange(ctx, target, prevAct.BaseSHA, prevAct.HeadSHA)
			if err != nil {
				return nil, err
			}
			curRng, err := s.forkRange(ctx, target, curAct.BaseSHA, curAct.HeadSHA)
			if err != nil {
				return nil, err
			}
			prevMergeBase = prevRng.MergeBase
			curMergeBase = curRng.MergeBase
			baseMoved = prevMergeBase != "" && curMergeBase != "" && prevMergeBase != curMergeBase
		}

		// 轮次间直接比较两轮 head，避免基线前进的改动伪装成作者提交。
		rng, err := s.host.Range(ctx, target, prevAct.HeadSHA, curAct.HeadSHA, true)
		if err != nil {
			return nil, err
		}
		return &FilesOfResult{
			BaseCommit: prevAct.HeadSHA,
			HeadCommit: curAct.HeadSHA,
			MergeBase:  curMergeBase,
			BaseMoved:  baseMoved,
			Files:      rng.Files,
			Commits:    rng.Commits,
			Truncated:  rng.Truncated,
		}, nil

	default:
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
}

func (s *reviewSvc) FileAt(ctx context.Context, req *FileAtRequest) (*FileAtResult, error) {
	if req == nil || strings.TrimSpace(req.Commit) == "" || strings.TrimSpace(req.Path) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}
	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if !row.HasCode() {
		return nil, i18n.NewError(ctx, code.ReviewNoCode)
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "host not configured"}
	}

	acts, err := review_repo.ReviewActivity().ListByReview(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	target := s.targetOfReview(ctx, row)
	commit := strings.TrimSpace(req.Commit)

	allowed, err := s.isCommitAllowedForReview(ctx, row, acts, target, commit)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	f, err := s.host.FileAt(ctx, target, commit, req.Path)
	if err != nil {
		return nil, err
	}
	return &FileAtResult{
		Content:  f.Content,
		Exists:   f.Exists,
		TooLarge: f.TooLarge,
	}, nil
}

// isCommitAllowedForReview 将 FileAt 限定在审阅自身关联的提交集合内
// （各轮 head、基线提交、合并基点、当前源分支头），防止沦为任意提交的通用文件读取器。
func (s *reviewSvc) isCommitAllowedForReview(
	ctx context.Context,
	row *review_entity.Review,
	acts []*review_entity.Activity,
	target Target,
	commit string,
) (bool, error) {
	if commit == "" {
		return false, nil
	}
	if commit == row.HeadSHA || commit == row.ApprovedHead || commit == row.MergedSHA {
		return true, nil
	}
	var rounds []*review_entity.Activity
	for _, a := range acts {
		if a == nil || !a.IsRound() {
			continue
		}
		if commit == strings.TrimSpace(a.HeadSHA) || commit == strings.TrimSpace(a.BaseSHA) {
			return true, nil
		}
		rounds = append(rounds, a)
	}

	// 各轮的合并基点是 diff 的原始侧，读得最多：先查记住的，再问宿主。
	for _, r := range rounds {
		if mb, ok := s.mergeBases.Load(mergeBaseKeyOf(target, r.BaseSHA, r.HeadSHA)); ok && mb == commit {
			return true, nil
		}
	}

	// 检查宿主当前源分支头。
	heads, err := s.host.Heads(ctx, target)
	if err != nil {
		return false, err
	}
	for _, h := range heads.Heads {
		if h.Name == row.SourceBranch && h.SHA == commit {
			return true, nil
		}
	}

	for _, r := range rounds {
		if strings.TrimSpace(r.BaseSHA) == "" || strings.TrimSpace(r.HeadSHA) == "" {
			continue
		}
		if _, ok := s.mergeBases.Load(mergeBaseKeyOf(target, r.BaseSHA, r.HeadSHA)); ok {
			continue // 上面已经比对过
		}
		rng, rErr := s.forkRange(ctx, target, r.BaseSHA, r.HeadSHA)
		if rErr != nil {
			return false, rErr
		}
		if rng.MergeBase == commit {
			return true, nil
		}
	}
	return false, nil
}

// mergeBaseKey 定位一个宿主仓库里的一对提交。
type mergeBaseKey struct {
	host, repo, base, head string
}

func mergeBaseKeyOf(target Target, base, head string) mergeBaseKey {
	repo := target.Path
	if target.Kind == sharedreview.HostServer {
		repo = target.ProjectSyncID
	}
	return mergeBaseKey{
		host: target.Kind + ":" + string(target.DeviceFingerprint), repo: repo,
		base: strings.TrimSpace(base), head: strings.TrimSpace(head),
	}
}

// forkRange 读取 head 相对它与 base 分叉点的差异，并记住分叉点。
func (s *reviewSvc) forkRange(ctx context.Context, target Target, base, head string) (HostRange, error) {
	rng, err := s.host.Range(ctx, target, base, head, false)
	if err != nil {
		return HostRange{}, err
	}
	if rng.MergeBase != "" {
		s.mergeBases.Store(mergeBaseKeyOf(target, base, head), rng.MergeBase)
	}
	return rng, nil
}

func (s *reviewSvc) PendingCommits(ctx context.Context, req *PendingCommitsRequest) (*PendingCommitsResult, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	reviewID, err := s.resolveReviewID(ctx, req.ReviewID, req.ReviewRef)
	if err != nil {
		return nil, err
	}
	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if !row.HasCode() {
		return &PendingCommitsResult{Count: 0}, nil
	}
	from := strings.TrimSpace(row.ApprovedHead)
	if from == "" {
		from = strings.TrimSpace(row.HeadSHA)
	}
	if from == "" {
		return &PendingCommitsResult{Count: 0}, nil
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "host not configured"}
	}

	target := s.targetOfReview(ctx, row)
	heads, err := s.host.Heads(ctx, target)
	if err != nil {
		return nil, err
	}
	curHead := ""
	for _, h := range heads.Heads {
		if h.Name == row.SourceBranch {
			curHead = h.SHA
			break
		}
	}
	if curHead == "" {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "source branch not found"}
	}
	res := &PendingCommitsResult{CurrentHead: curHead, CompareFrom: from}
	if row.ReviewStatus == sharedreview.StatusApproved {
		res.PushTarget, res.PushTargetKnown = s.mergePushTarget(ctx, target, row.BaseBranch, heads)
	}
	if curHead == from {
		return res, nil
	}
	rng, err := s.host.Range(ctx, target, from, curHead, true)
	if err != nil {
		return nil, err
	}
	res.Count = len(rng.Commits)
	return res, nil
}

// mergePushTarget 说明合并会不会推到远端：托管仓库推回上游；机器仓库的 origin 有这条基线时
// 直接推过去（见 workspacefs.GitMerge）。
func (s *reviewSvc) mergePushTarget(ctx context.Context, target Target, base string, heads HostHeads) (string, bool) {
	if target.Kind == sharedreview.HostServer {
		return s.host.UpstreamURL(ctx, target)
	}
	if slices.Contains(heads.OriginHeads, base) {
		return "origin", true
	}
	return "", true
}

func (s *reviewSvc) Merge(ctx context.Context, req *MergeRequest) (*MergeResult, error) {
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

	// 合并全程持有单篇审阅锁，确保并发合并严格串行。
	unlock := s.locks.lock(reviewID)
	defer unlock()

	row, err := review_repo.Review().Find(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if !row.HasCode() {
		return nil, i18n.NewError(ctx, code.ReviewNoCode)
	}
	method := strings.TrimSpace(req.Method)
	if method != sharedreview.MergeSquash && method != sharedreview.MergeCommit {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "host not configured"}
	}

	cur, err := toSharedReview(row)
	if err != nil {
		return nil, err
	}

	target := s.targetOfReview(ctx, row)
	heads, err := s.host.Heads(ctx, target)
	if err != nil {
		return nil, err
	}
	liveSourceHead := ""
	for _, h := range heads.Heads {
		if h.Name == row.SourceBranch {
			liveSourceHead = h.SHA
			break
		}
	}
	if liveSourceHead == "" {
		return nil, &HostUnavailableError{Reason: HostUnavailableMissing, Detail: "source branch not found"}
	}

	if err := sharedreview.CanMerge(cur, liveSourceHead); err != nil {
		return nil, mapReviewError(ctx, err)
	}

	// 正文列真正要合入的提交，而不是各轮累计的记录：中途改写过历史时旧提交已不在分支上。
	rng, err := s.host.Range(ctx, target, row.BaseBranch, liveSourceHead, false)
	if err != nil {
		return nil, err
	}
	title, body := sharedreview.MergeMessage(row.Title, method, rng.Commits)

	hostRes, err := s.host.Merge(ctx, target, HostMergeRequest{
		ReviewSyncID:   row.SyncID,
		Base:           row.BaseBranch,
		Source:         row.SourceBranch,
		ExpectedSource: liveSourceHead,
		Method:         method,
		Title:          title,
		Body:           body,
	})
	if err != nil {
		return nil, err
	}
	if hostRes.ErrorCode != "" {
		// 被拒绝时审阅保持 approved，不落任何状态变更。
		syncIDs, localIDs := collectReviewAgentRefs(row)
		resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
		return &MergeResult{
			Review: s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
			Merged: false,
			Refusal: &MergeRefusal{
				Code:   hostRes.ErrorCode,
				Detail: hostRes.Detail,
				Files:  hostRes.Files,
			},
		}, nil
	}

	// 宿主已经合并，改不回来：调用方这时断开也要把结果记完。
	ctx = context.WithoutCancel(ctx)
	var savedActs []*review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		now := s.now()
		next, mergedAct, err := sharedreview.Merged(cur, sharedActor, liveSourceHead, method, strings.TrimSpace(hostRes.MergedSHA), now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		var upAct *sharedreview.Activity
		if row.HostKind == sharedreview.HostServer && hostRes.HasUpstreamResult {
			next2, ua, err := sharedreview.UpstreamResult(next, sharedActor, hostRes.UpstreamOK, hostRes.UpstreamError, now)
			if err != nil {
				return mapReviewError(txCtx, err)
			}
			next = next2
			upAct = &ua
		}
		if err := applySharedReview(row, next); err != nil {
			return err
		}
		if err := review_repo.Review().Update(txCtx, row); err != nil {
			return err
		}
		ae, err := s.activityToEntity(row.ID, mergedAct, actor.AgentID, 0, 0)
		if err != nil {
			return err
		}
		if err := review_repo.ReviewActivity().Append(txCtx, ae); err != nil {
			return err
		}
		savedActs = append(savedActs, ae)

		if upAct != nil {
			uae, err := s.activityToEntity(row.ID, *upAct, actor.AgentID, 0, 0)
			if err != nil {
				return err
			}
			if err := review_repo.ReviewActivity().Append(txCtx, uae); err != nil {
				return err
			}
			savedActs = append(savedActs, uae)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	s.notifySyncReviewUpdated(ctx, row, savedActs...)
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

	logger.Ctx(ctx).Info("review_svc.Merge: host merged and recorded",
		zap.Int64("reviewId", row.ID), zap.String("method", row.MergeMethod), zap.Bool("pushed", hostRes.Pushed))

	syncIDs, localIDs := collectReviewAgentRefs(row)
	resolvedAgents, agentNames := s.loadAgentNames(ctx, syncIDs, localIDs)
	return &MergeResult{
		Review:   s.buildReviewSummary(row, resolvedAgents, agentNames, actor.Kind == sharedreview.ActorUser, 0, 0, 0, 0, 0),
		Merged:   true,
		Pushed:   hostRes.Pushed,
		Delivery: delivery,
	}, nil
}

func (s *reviewSvc) RetryUpstream(ctx context.Context, req *RetryUpstreamRequest) (*MutationResult, error) {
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
	if !row.HasCode() {
		return nil, i18n.NewError(ctx, code.ReviewNoCode)
	}
	if row.HostKind != sharedreview.HostServer {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if row.ReviewStatus != sharedreview.StatusMerged {
		return nil, i18n.NewError(ctx, code.ReviewWrongStatus)
	}
	if s.host == nil {
		return nil, &HostUnavailableError{Reason: HostUnavailableHosting, Detail: "host not configured"}
	}

	target := s.targetOfReview(ctx, row)
	upRes, err := s.host.PushUpstream(ctx, target, row.BaseBranch)
	if err != nil {
		return nil, err
	}

	ctx = context.WithoutCancel(ctx) // 上游已经推过，结果必须记下来
	var savedAct *review_entity.Activity
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		cur, err := toSharedReview(row)
		if err != nil {
			return err
		}
		next, act, err := sharedreview.UpstreamResult(cur, sharedActor, upRes.OK, upRes.Reason, s.now())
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
