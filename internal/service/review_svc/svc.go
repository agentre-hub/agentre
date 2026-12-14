// Package review_svc 是桌面端审阅模块的应用服务层。
//
// 所有状态流转、交付物演进、多位审阅者裁决、看板阶段映射、短标识与给 agent 的消息模板
// 全部委托给共享纯规则包 pkg/syncwire/review，本包不重复实现任何一条规则。
package review_svc

import (
	"context"
	"encoding/base64"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/issue_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source svc.go -destination mock_review_svc/mock_review.go

const (
	// 与 chat_svc.Send 的图片附件限制保持一致（4 张、单张 ≤ 5 MiB、总计 ≤ 6.7 MiB）。
	maxDeliveryImages      = 4
	maxDeliveryImageBytes  = 5 * 1024 * 1024
	maxDeliveryTotalImages = 6700 * 1024
)

// ReviewSvc 桌面端审阅应用服务接口。
type ReviewSvc interface {
	List(ctx context.Context, req *ListRequest) (*ListResponse, error)
	Get(ctx context.Context, req *GetRequest) (*ReviewDetail, error)
	Create(ctx context.Context, req *CreateRequest) (*MutationResult, error)
	Ready(ctx context.Context, req *ReadyRequest) (*MutationResult, error)
	Submit(ctx context.Context, req *SubmitRequest) (*MutationResult, error)
	Close(ctx context.Context, req *CloseRequest) (*MutationResult, error)
	Reopen(ctx context.Context, req *ReopenRequest) (*MutationResult, error)
	Merged(ctx context.Context, req *MergedRequest) (*MutationResult, error)
	UpstreamResult(ctx context.Context, req *UpstreamResultRequest) (*MutationResult, error)
	Merge(ctx context.Context, req *MergeRequest) (*MergeResult, error)
	RetryUpstream(ctx context.Context, req *RetryUpstreamRequest) (*MutationResult, error)
	FilesOf(ctx context.Context, req *FilesOfRequest) (*FilesOfResult, error)
	FileAt(ctx context.Context, req *FileAtRequest) (*FileAtResult, error)
	PendingCommits(ctx context.Context, req *PendingCommitsRequest) (*PendingCommitsResult, error)
	Branches(ctx context.Context, req *BranchesRequest) (*BranchesResult, error)
	OpenThread(ctx context.Context, req *OpenThreadRequest) (*ThreadMutationResult, error)
	EditThread(ctx context.Context, req *EditThreadRequest) (*ThreadMutationResult, error)
	DeleteThread(ctx context.Context, req *DeleteThreadRequest) error
	ResolveThread(ctx context.Context, req *ResolveThreadRequest) (*ThreadMutationResult, error)
	Reply(ctx context.Context, req *ReplyRequest) (*CommentMutationResult, error)
	Comment(ctx context.Context, req *CommentRequest) (*CommentMutationResult, error)
	WithdrawComment(ctx context.Context, req *WithdrawCommentRequest) error
	SetMark(ctx context.Context, req *SetMarkRequest) (*MarkMutationResult, error)
	ApproveAllMarks(ctx context.Context, req *ApproveAllMarksRequest) (*ApproveAllMarksResult, error)
	AddReviewer(ctx context.Context, req *AddReviewerRequest) (*MutationResult, error)
	RemoveReviewer(ctx context.Context, req *RemoveReviewerRequest) (*MutationResult, error)
	StopWork(ctx context.Context, req *StopWorkRequest) error
	ResumeWork(ctx context.Context, req *ResumeWorkRequest) (*DeliveryResult, error)
	RequestReview(ctx context.Context, req *RequestReviewRequest) (*RequestReviewResult, error)
	SessionArrangeStatus(ctx context.Context, sessionID int64) (*SessionArrangeStatus, error)
	ReviewsOfConversation(ctx context.Context, conversation string) ([]*ReviewSummary, error)
	ReviewsOfIssues(ctx context.Context, issueIDs []int64) (map[int64][]*IssueReviewChip, error)
	SourceOfSession(ctx context.Context, sessionID int64) (*SessionReviewSource, error)
	OnSessionTurnEnded(ctx context.Context, ev chat_svc.TurnEndedEvent)
	// InvalidateHostingCache 清空底层宿主路由器的托管仓库列表缓存（登录、登出或托管变更时调用）。
	InvalidateHostingCache()
}

// Options 构造 ReviewSvc 时的依赖注入项。
type Options struct {
	Host        Host
	Messenger   Messenger
	Attachments attachment_svc.AttachmentSvc
	Issues      IssueMover
	Tx          TxRunner
	Now         func() int64
}

type defaultIssueMover struct{}

func (defaultIssueMover) MoveStage(ctx context.Context, issueID int64, stage string) error {
	svc := issue_svc.Default()
	if svc == nil {
		return nil
	}
	_, err := svc.Move(ctx, &issue_svc.MoveIssueRequest{ID: issueID, Stage: stage})
	return err
}

// pendingThreadReplyWatch 记录一条已投递给某会话的对话串回复，用于在轮次结束时检测
// agent 是否只在对话里回答而未写回对话串。
type pendingThreadReplyWatch struct {
	reviewID     int64
	threadID     int64
	threadSyncID string
	repliedAt    int64
}

type reviewSvc struct {
	host        Host
	messenger   Messenger
	attachments attachment_svc.AttachmentSvc
	issues      IssueMover
	tx          TxRunner
	now         func() int64
	locks       *reviewLockManager

	stateMu        sync.Mutex
	pendingArrange map[int64]bool
	pendingReplies map[string][]pendingThreadReplyWatch

	// mergeBases 记住两个提交的合并基点（不会变），读文件原始侧时不必每个文件重算。
	mergeBases sync.Map // mergeBaseKey → string
}

var (
	defaultMu  sync.RWMutex
	defaultSvc ReviewSvc
)

// Default 返回当前注册的审阅服务单例。
func Default() ReviewSvc {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultSvc
}

// InvalidateHostingCache 委托底层宿主路由器清空托管仓库列表缓存。
func (s *reviewSvc) InvalidateHostingCache() {
	if s == nil || s.host == nil {
		return
	}
	if inv, ok := s.host.(interface{ InvalidateHostingCache() }); ok {
		inv.InvalidateHostingCache()
	}
}

// Register 注册审阅服务单例（bootstrap 与单测装配用）。
func Register(impl ReviewSvc) {
	defaultMu.Lock()
	defaultSvc = impl
	defaultMu.Unlock()
}

// New 构造桌面端审阅服务实例。
func New(opts Options) ReviewSvc {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}
	tx := opts.Tx
	if tx == nil {
		tx = dbTxRunner{}
	}
	issues := opts.Issues
	if issues == nil {
		issues = defaultIssueMover{}
	}
	atts := opts.Attachments
	if atts == nil {
		atts = attachment_svc.Default()
	}
	return &reviewSvc{
		host:           opts.Host,
		messenger:      opts.Messenger,
		attachments:    atts,
		issues:         issues,
		tx:             tx,
		now:            nowFn,
		locks:          newReviewLockManager(),
		pendingArrange: make(map[int64]bool),
		pendingReplies: make(map[string][]pendingThreadReplyWatch),
	}
}

func (s *reviewSvc) attachmentSvc() attachment_svc.AttachmentSvc {
	if s.attachments != nil {
		return s.attachments
	}
	return attachment_svc.Default()
}

// normalizeActor 归一化请求中的操作者；Kind 为空默认用户，agent 缺 AgentSyncID 或 AgentID 时补齐。
func (s *reviewSvc) normalizeActor(ctx context.Context, a Actor) (Actor, sharedreview.Actor, error) {
	kind := strings.TrimSpace(a.Kind)
	if kind == "" {
		kind = sharedreview.ActorUser
	}
	switch kind {
	case sharedreview.ActorUser:
		return Actor{Kind: sharedreview.ActorUser}, sharedreview.Actor{Kind: sharedreview.ActorUser}, nil
	case sharedreview.ActorAgent:
		out := Actor{Kind: sharedreview.ActorAgent, AgentID: a.AgentID, AgentSyncID: strings.TrimSpace(a.AgentSyncID)}
		if out.AgentSyncID == "" && out.AgentID > 0 {
			if repo := agent_repo.Agent(); repo != nil {
				ag, err := repo.Find(ctx, out.AgentID)
				if err != nil {
					return Actor{}, sharedreview.Actor{}, err
				}
				if ag != nil {
					out.AgentSyncID = ag.SyncID
				}
			}
		}
		if out.AgentID == 0 && out.AgentSyncID != "" {
			if repo := review_repo.Review(); repo != nil {
				resolved, err := repo.ResolveAgentIDs(ctx, []string{out.AgentSyncID})
				if err != nil {
					return Actor{}, sharedreview.Actor{}, err
				}
				out.AgentID = resolved[out.AgentSyncID]
			}
		}
		if out.AgentSyncID == "" {
			return Actor{}, sharedreview.Actor{}, i18n.NewError(ctx, code.InvalidParameter)
		}
		return out, sharedreview.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: out.AgentSyncID}, nil
	default:
		return Actor{}, sharedreview.Actor{}, i18n.NewError(ctx, code.InvalidParameter)
	}
}

// resolveReview 按本机 ID、完整同步标识、#N 或短标识前缀定位一篇审阅。
func (s *reviewSvc) resolveReview(ctx context.Context, id int64, ref string) (*review_entity.Review, error) {
	repo := review_repo.Review()
	if id > 0 {
		row, err := repo.Find(ctx, id)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, i18n.NewError(ctx, code.ReviewNotFound)
		}
		return row, nil
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, i18n.NewError(ctx, code.ReviewNotFound)
	}
	if row, err := repo.FindBySyncID(ctx, ref); err != nil {
		return nil, err
	} else if row != nil {
		return row, nil
	}
	if numStr := strings.TrimPrefix(ref, "#"); numStr != "" {
		if numID, err := strconv.ParseInt(numStr, 10, 64); err == nil && numID > 0 {
			row, err := repo.Find(ctx, numID)
			if err != nil {
				return nil, err
			}
			if row != nil {
				return row, nil
			}
		}
	}
	all, err := repo.List(ctx, review_repo.ListFilter{})
	if err != nil {
		return nil, err
	}
	syncIDs := make([]string, 0, len(all))
	bySync := make(map[string]*review_entity.Review, len(all))
	for _, r := range all {
		if r == nil || r.SyncID == "" {
			continue
		}
		syncIDs = append(syncIDs, r.SyncID)
		bySync[r.SyncID] = r
	}
	matched, err := sharedreview.MatchID(syncIDs, ref)
	if err != nil {
		return nil, mapReviewError(ctx, err)
	}
	return bySync[matched], nil
}

// resolveReviewID 仅解析审阅本机 ID，用于加锁前确定锁键；加锁后事务内重新 Find 最新行。
func (s *reviewSvc) resolveReviewID(ctx context.Context, id int64, ref string) (int64, error) {
	if id > 0 {
		return id, nil
	}
	row, err := s.resolveReview(ctx, 0, ref)
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

func toSharedReview(r *review_entity.Review) (sharedreview.Review, error) {
	revs, err := r.Reviewers()
	if err != nil {
		return sharedreview.Review{}, err
	}
	return sharedreview.Review{
		SyncID:                  r.SyncID,
		ProjectSyncID:           strconv.FormatInt(r.ProjectID, 10),
		Title:                   r.Title,
		SourceBranch:            r.SourceBranch,
		BaseBranch:              r.BaseBranch,
		OriginKind:              r.OriginKind,
		OriginAgentSyncID:       r.OriginAgentSyncID,
		OriginConversation:      r.OriginConversation,
		OriginTitle:             r.OriginTitle,
		OriginDeviceFingerprint: string(r.OriginDeviceFingerprint),
		Reviewers:               revs,
		HumanVerdict:            r.HumanVerdict,
		HumanVerdictRound:       r.HumanVerdictRound,
		HostKind:                r.HostKind,
		HostDeviceFingerprint:   string(r.HostDeviceFingerprint),
		HostPath:                r.HostPath,
		IssueSyncID:             r.IssueSyncID,
		Status:                  r.ReviewStatus,
		Round:                   r.Round,
		HeadSHA:                 r.HeadSHA,
		ApprovedHead:            r.ApprovedHead,
		MergedSHA:               r.MergedSHA,
		MergeMethod:             r.MergeMethod,
		UpstreamState:           r.UpstreamState,
		UpstreamError:           r.UpstreamError,
		Createtime:              r.Createtime,
		Updatetime:              r.Updatetime,
	}, nil
}

func applySharedReview(dst *review_entity.Review, src sharedreview.Review) error {
	dst.Title = src.Title
	dst.SourceBranch = src.SourceBranch
	dst.BaseBranch = src.BaseBranch
	dst.OriginKind = src.OriginKind
	dst.OriginAgentSyncID = src.OriginAgentSyncID
	dst.OriginConversation = src.OriginConversation
	dst.OriginTitle = src.OriginTitle
	dst.OriginDeviceFingerprint = devicefp.Carrier(src.OriginDeviceFingerprint)
	dst.HumanVerdict = src.HumanVerdict
	dst.HumanVerdictRound = src.HumanVerdictRound
	dst.HostKind = src.HostKind
	dst.HostDeviceFingerprint = devicefp.Carrier(src.HostDeviceFingerprint)
	dst.HostPath = src.HostPath
	dst.ReviewStatus = src.Status
	dst.Round = src.Round
	dst.HeadSHA = src.HeadSHA
	dst.ApprovedHead = src.ApprovedHead
	dst.MergedSHA = src.MergedSHA
	dst.MergeMethod = src.MergeMethod
	dst.UpstreamState = src.UpstreamState
	dst.UpstreamError = src.UpstreamError
	if src.Updatetime > 0 {
		dst.Updatetime = src.Updatetime
	}
	return dst.SetReviewers(src.Reviewers)
}

func (s *reviewSvc) activityToEntity(reviewID int64, act sharedreview.Activity, actorAgentID, fixAgentID, toAgentID int64) (*review_entity.Activity, error) {
	row := &review_entity.Activity{
		ReviewID:         reviewID,
		Kind:             act.Kind,
		ActorKind:        act.ActorKind,
		ActorAgentID:     actorAgentID,
		ActorAgentSyncID: act.ActorAgentSyncID,
		At:               act.At,
		Round:            act.Round,
		Note:             act.Note,
		HeadSHA:          act.HeadSHA,
		BaseSHA:          act.BaseSHA,
		Verdict:          act.Verdict,
		CommentCount:     act.CommentCount,
		Summary:          act.Summary,
		FixAgentID:       fixAgentID,
		FixAgentSyncID:   act.FixAgentSyncID,
		ToAgentID:        toAgentID,
		ToAgentSyncID:    act.ToAgentSyncID,
		MergeMethod:      act.MergeMethod,
		MergedSHA:        act.MergedSHA,
		OK:               act.OK,
		Reason:           act.Reason,
	}
	if err := row.SetAttachments(act.Attachments); err != nil {
		return nil, err
	}
	if err := row.SetChecklist(act.Checklist); err != nil {
		return nil, err
	}
	if err := row.SetCommits(act.Commits); err != nil {
		return nil, err
	}
	if err := row.SetThreadSyncIDs(act.ThreadSyncIDs); err != nil {
		return nil, err
	}
	return row, nil
}

// resolveAttachments 校验所有附件引用均已存在于 attachment_svc 中并补齐真实体积与 MIME。
func (s *reviewSvc) resolveAttachments(ctx context.Context, refs []AttachmentRefInput) ([]sharedreview.Attachment, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	attSvc := s.attachmentSvc()
	if attSvc == nil {
		return nil, nil, i18n.NewError(ctx, code.AttachmentNotFound)
	}
	out := make([]sharedreview.Attachment, 0, len(refs))
	hashes := make([]string, 0, len(refs))
	for _, ref := range refs {
		sha := strings.ToLower(strings.TrimSpace(ref.SHA256))
		if sha == "" {
			return nil, nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		info, err := attSvc.Stat(ctx, sha)
		if err != nil {
			return nil, nil, mapAttachmentError(ctx, err)
		}
		if info == nil || (!info.Local && info.Size == 0) {
			return nil, nil, i18n.NewError(ctx, code.AttachmentNotFound)
		}
		mime := strings.TrimSpace(ref.MIME)
		if mime == "" {
			mime = info.MIME
		}
		out = append(out, sharedreview.Attachment{
			SHA256: sha,
			Name:   strings.TrimSpace(ref.Name),
			MIME:   mime,
			Size:   info.Size,
			Width:  ref.Width,
			Height: ref.Height,
		})
		hashes = append(hashes, sha)
	}
	return out, dedupNonEmpty(hashes), nil
}

func (s *reviewSvc) ensureUploaded(ctx context.Context, hashes []string) {
	if len(hashes) == 0 {
		return
	}
	if attSvc := s.attachmentSvc(); attSvc != nil {
		attSvc.EnsureUploaded(ctx, hashes)
	}
}

// moveIssueStage 根据共享规则联动看板任务阶段；任务缺失或移动失败仅记日志，不阻塞审阅动作。
func (s *reviewSvc) moveIssueStage(ctx context.Context, reviewID, issueID int64, event string, hasCode bool) {
	if issueID <= 0 || s.issues == nil {
		return
	}
	stage, move := sharedreview.StageFor(event, hasCode)
	if !move {
		return
	}
	if err := s.issues.MoveStage(ctx, issueID, stage); err != nil {
		logger.Ctx(ctx).Warn("review_svc.moveIssueStage: move linked issue failed",
			zap.Int64("reviewId", reviewID),
			zap.Int64("issueId", issueID),
			zap.String("event", event),
			zap.String("targetStage", stage),
			zap.Error(err))
	}
}

// collectImagesForDelivery 在目标会话空闲且支持图片、且图片满足现有消息附件上限时，
// 从 attachment_svc 读取字节编码为 chat_svc.SendImage 随消息直发；其余附件已列在消息正文中。
func (s *reviewSvc) collectImagesForDelivery(ctx context.Context, conversation string, atts []sharedreview.Attachment) []chat_svc.SendImage {
	if len(atts) == 0 || s.messenger == nil || conversation == "" {
		return nil
	}
	attSvc := s.attachmentSvc()
	if attSvc == nil {
		return nil
	}
	accepts, err := s.messenger.SessionAcceptsImages(ctx, conversation)
	if err != nil || !accepts {
		return nil
	}
	var images []chat_svc.SendImage
	var total int64
	for _, a := range atts {
		if len(images) >= maxDeliveryImages {
			break
		}
		if !isDeliverableImageMIME(a.MIME) {
			continue
		}
		if a.Size <= 0 || a.Size > maxDeliveryImageBytes || total+a.Size > maxDeliveryTotalImages {
			continue
		}
		rc, _, err := attSvc.Open(ctx, a.SHA256)
		if err != nil || rc == nil {
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(rc, maxDeliveryImageBytes+1))
		_ = rc.Close()
		if readErr != nil || int64(len(raw)) > maxDeliveryImageBytes || total+int64(len(raw)) > maxDeliveryTotalImages {
			continue
		}
		total += int64(len(raw))
		images = append(images, chat_svc.SendImage{
			Name:    a.Name,
			DataURL: "data:" + a.MIME + ";base64," + base64.StdEncoding.EncodeToString(raw),
		})
	}
	return images
}

func isDeliverableImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png", "image/jpeg", "image/webp":
		return true
	default:
		return false
	}
}

func (s *reviewSvc) resolveAgentByIDOrSync(ctx context.Context, agentID int64, agentSyncID string) (int64, string, string, error) {
	agentSyncID = strings.TrimSpace(agentSyncID)
	if agentID > 0 {
		ag, err := agent_repo.Agent().Find(ctx, agentID)
		if err != nil {
			return 0, "", "", err
		}
		if ag == nil {
			return 0, "", "", i18n.NewError(ctx, code.AgentNotFound)
		}
		return ag.ID, ag.SyncID, ag.Name, nil
	}
	if agentSyncID != "" {
		resolved, err := review_repo.Review().ResolveAgentIDs(ctx, []string{agentSyncID})
		if err != nil {
			return 0, "", "", err
		}
		id := resolved[agentSyncID]
		if id <= 0 {
			return 0, "", "", i18n.NewError(ctx, code.AgentNotFound)
		}
		ag, err := agent_repo.Agent().Find(ctx, id)
		if err != nil {
			return 0, "", "", err
		}
		if ag == nil {
			return 0, "", "", i18n.NewError(ctx, code.AgentNotFound)
		}
		return ag.ID, ag.SyncID, ag.Name, nil
	}
	return 0, "", "", i18n.NewError(ctx, code.InvalidParameter)
}

func (s *reviewSvc) loadAgentNames(ctx context.Context, syncIDs []string, localIDs []int64) (map[string]int64, map[int64]string) {
	resolved := map[string]int64{}
	cleanSync := dedupNonEmpty(syncIDs)
	if len(cleanSync) > 0 {
		if m, err := review_repo.Review().ResolveAgentIDs(ctx, cleanSync); err == nil && m != nil {
			resolved = m
		}
	}
	allIDs := make([]int64, 0, len(localIDs)+len(resolved))
	for _, id := range localIDs {
		if id > 0 {
			allIDs = append(allIDs, id)
		}
	}
	for _, id := range resolved {
		if id > 0 {
			allIDs = append(allIDs, id)
		}
	}
	slices.Sort(allIDs)
	allIDs = slices.Compact(allIDs)

	names := make(map[int64]string, len(allIDs))
	if repo := agent_repo.Agent(); repo != nil && len(allIDs) > 0 {
		for _, id := range allIDs {
			if ag, err := repo.Find(ctx, id); err == nil && ag != nil {
				names[ag.ID] = ag.Name
			}
		}
	}
	return resolved, names
}

func (s *reviewSvc) toAttachmentViews(ctx context.Context, atts []sharedreview.Attachment) []AttachmentView {
	if len(atts) == 0 {
		return nil
	}
	attSvc := s.attachmentSvc()
	out := make([]AttachmentView, 0, len(atts))
	for _, a := range atts {
		uploaded := false
		if attSvc != nil {
			if info, err := attSvc.Stat(ctx, a.SHA256); err == nil && info != nil {
				uploaded = info.Local || info.State == "uploaded"
			}
		}
		out = append(out, AttachmentView{
			ID:       sharedreview.AttachmentID(a.SHA256),
			SHA256:   a.SHA256,
			Name:     a.Name,
			MIME:     a.MIME,
			Size:     a.Size,
			Width:    a.Width,
			Height:   a.Height,
			Uploaded: uploaded,
		})
	}
	return out
}

func (s *reviewSvc) buildReviewSummary(
	row *review_entity.Review,
	resolvedAgents map[string]int64,
	agentNames map[int64]string,
	participated bool,
	unresolvedCount int64,
	draftCount int,
	unseenCount int64,
	attachmentCount int,
	checklistCount int,
) *ReviewSummary {
	revs, _ := row.Reviewers()
	revViews := make([]ReviewerView, 0, len(revs))
	for _, rv := range revs {
		var agID int64
		var agName string
		if rv.Kind == sharedreview.ActorAgent {
			agID = review_entity.ResolveAgentID(0, rv.AgentSyncID, resolvedAgents)
			agName = agentNames[agID]
		}
		revViews = append(revViews, ReviewerView{
			Kind:              rv.Kind,
			AgentID:           agID,
			AgentSyncID:       rv.AgentSyncID,
			AgentName:         agName,
			Conversation:      rv.Conversation,
			DeviceFingerprint: devicefp.Carrier(rv.DeviceFingerprint),
			Verdict:           rv.Verdict,
			VerdictRound:      rv.VerdictRound,
		})
	}
	shared, _ := toSharedReview(row)
	originAgentID := review_entity.ResolveAgentID(row.OriginAgentID, row.OriginAgentSyncID, resolvedAgents)
	originKind := row.OriginKind
	if strings.TrimSpace(row.OriginConversation) != "" {
		originKind = sharedreview.OriginSession
	}
	return &ReviewSummary{
		ID:                      row.ID,
		SyncID:                  row.SyncID,
		ShortID:                 sharedreview.ShortID(row.SyncID),
		ProjectID:               row.ProjectID,
		Title:                   row.Title,
		SourceBranch:            row.SourceBranch,
		BaseBranch:              row.BaseBranch,
		HasCode:                 row.HasCode(),
		OriginKind:              originKind,
		OriginAgentID:           originAgentID,
		OriginAgentSyncID:       row.OriginAgentSyncID,
		OriginConversation:      row.OriginConversation,
		OriginTitle:             row.OriginTitle,
		OriginDeviceFingerprint: row.OriginDeviceFingerprint,
		Reviewers:               revViews,
		HumanVerdict:            row.HumanVerdict,
		HumanVerdictRound:       row.HumanVerdictRound,
		HostKind:                row.HostKind,
		HostDeviceFingerprint:   row.HostDeviceFingerprint,
		HostPath:                row.HostPath,
		IssueID:                 row.IssueID,
		IssueSyncID:             row.IssueSyncID,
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
		NeedsMe:                 sharedreview.NeedsMe(shared, participated),
		UnresolvedCount:         unresolvedCount,
		DraftCount:              draftCount,
		UnseenCount:             unseenCount,
		AttachmentCount:         attachmentCount,
		ChecklistCount:          checklistCount,
	}
}

func (s *reviewSvc) notifySyncReviewCreated(ctx context.Context, r *review_entity.Review, acts []*review_entity.Activity) {
	sync_svc.NotifyCreate(ctx, syncwire.KindReview, r.ID, r.SyncMeta)
	for _, a := range acts {
		sync_svc.NotifyCreate(ctx, syncwire.KindReviewActivity, a.ID, a.SyncMeta)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindReview, syncwire.KindReviewActivity)
}

func (s *reviewSvc) notifySyncReviewUpdated(ctx context.Context, r *review_entity.Review, acts ...*review_entity.Activity) {
	sync_svc.NotifyUpdate(ctx, syncwire.KindReview, r.ID, r.SyncMeta)
	kinds := []string{syncwire.KindReview}
	if len(acts) > 0 {
		for _, a := range acts {
			if a != nil {
				sync_svc.NotifyCreate(ctx, syncwire.KindReviewActivity, a.ID, a.SyncMeta)
			}
		}
		kinds = append(kinds, syncwire.KindReviewActivity)
	}
	sync_svc.NotifyConfigChanged(kinds...)
}

func dedupNonEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func collectReviewAgentRefs(r *review_entity.Review) ([]string, []int64) {
	var syncIDs []string
	var localIDs []int64
	if r.OriginAgentSyncID != "" {
		syncIDs = append(syncIDs, r.OriginAgentSyncID)
	}
	if r.OriginAgentID > 0 {
		localIDs = append(localIDs, r.OriginAgentID)
	}
	if revs, err := r.Reviewers(); err == nil {
		for _, rv := range revs {
			if rv.Kind == sharedreview.ActorAgent && rv.AgentSyncID != "" {
				syncIDs = append(syncIDs, rv.AgentSyncID)
			}
		}
	}
	return syncIDs, localIDs
}
