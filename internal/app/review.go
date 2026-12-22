package app

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// reviewLocalFingerprint 返回本机设备指纹；单测可替换。
var reviewLocalFingerprint = func() devicefp.Carrier {
	if rd := remote_device_svc.Default(); rd != nil {
		if fp, err := rd.DeviceFingerprint(); err == nil {
			return fp
		}
	}
	return ""
}

func isLocalReviewHost(hostKind string, hostFP devicefp.Carrier) bool {
	if hostKind != sharedreview.HostMachine {
		return false
	}
	if hostFP == "" {
		return true
	}
	self := reviewLocalFingerprint()
	return self != "" && hostFP == self
}

func mapHostUnavailableReason(r review_svc.HostUnavailableReason) string {
	switch r {
	case review_svc.HostUnavailableOtherDesktop:
		return "otherDesktop"
	case review_svc.HostUnavailableOffline:
		return "offline"
	case review_svc.HostUnavailableOutdated:
		return "outdated"
	case review_svc.HostUnavailableHosting:
		return "hosting"
	case review_svc.HostUnavailableMissing:
		return "missing"
	default:
		return string(r)
	}
}

// ReviewAttachmentInputDTO 是前端写操作里传入的附件引用。
type ReviewAttachmentInputDTO struct {
	SHA256 string `json:"sha256"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ReviewAttachmentDTO 是返回给前端的单条附件视图。
type ReviewAttachmentDTO struct {
	ID       string `json:"id"`
	SHA256   string `json:"sha256"`
	Name     string `json:"name"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Uploaded bool   `json:"uploaded"`
	URL      string `json:"url,omitempty"`
}

// ReviewManifestDiffDTO 是某轮附件清单相对上一轮的差异项。
type ReviewManifestDiffDTO struct {
	Attachment ReviewAttachmentDTO  `json:"attachment"`
	Prev       *ReviewAttachmentDTO `json:"prev,omitempty"`
	Change     string               `json:"change"`
}

// ReviewCommitDTO 是轮次内的提交摘要。
type ReviewCommitDTO struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// ReviewChecklistEvidenceDTO 是完成清单项的依据。
type ReviewChecklistEvidenceDTO struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label,omitempty"`
}

// ReviewChecklistItemDTO 是轮次里的完成清单项。
type ReviewChecklistItemDTO struct {
	ID       string                       `json:"id"`
	Title    string                       `json:"title"`
	Note     string                       `json:"note,omitempty"`
	State    string                       `json:"state"`
	Reason   string                       `json:"reason,omitempty"`
	Evidence []ReviewChecklistEvidenceDTO `json:"evidence,omitempty"`
}

// ReviewChecklistItemViewDTO 是详情页已合算变化与标记的完成清单项。
type ReviewChecklistItemViewDTO struct {
	Item          ReviewChecklistItemDTO  `json:"item"`
	Change        string                  `json:"change,omitempty"`
	Previous      *ReviewChecklistItemDTO `json:"previous,omitempty"`
	PublishedMark string                  `json:"publishedMark,omitempty"`
	DraftMark     string                  `json:"draftMark,omitempty"`
	KeptApproved  bool                    `json:"keptApproved,omitempty"`
}

// ReviewReviewerDTO 是审阅者条目 DTO。
type ReviewReviewerDTO struct {
	Kind              string           `json:"kind"`
	AgentID           int64            `json:"agentId"`
	AgentSyncID       string           `json:"agentSyncId"`
	AgentName         string           `json:"agentName"`
	Conversation      string           `json:"conversation"`
	DeviceFingerprint devicefp.Carrier `json:"deviceFingerprint"`
	Verdict           string           `json:"verdict"`
	VerdictRound      int              `json:"verdictRound"`
}

// ReviewRoundDTO 是单轮交付视图 DTO。
type ReviewRoundDTO struct {
	Round            int                      `json:"round"`
	At               int64                    `json:"at"`
	ActorKind        string                   `json:"actorKind"`
	ActorAgentID     int64                    `json:"actorAgentId"`
	ActorAgentSyncID string                   `json:"actorAgentSyncId"`
	Note             string                   `json:"note"`
	Attachments      []ReviewAttachmentDTO    `json:"attachments"`
	ManifestDiff     []ReviewManifestDiffDTO  `json:"manifestDiff"`
	Checklist        []ReviewChecklistItemDTO `json:"checklist"`
	HeadSHA          string                   `json:"headSha"`
	BaseSHA          string                   `json:"baseSha"`
	Commits          []ReviewCommitDTO        `json:"commits"`
}

// ReviewActivityDTO 是时间线单条动态 DTO。
type ReviewActivityDTO struct {
	ID               int64                 `json:"id"`
	SyncID           string                `json:"syncId"`
	Kind             string                `json:"kind"`
	ActorKind        string                `json:"actorKind"`
	ActorAgentID     int64                 `json:"actorAgentId"`
	ActorAgentSyncID string                `json:"actorAgentSyncId"`
	At               int64                 `json:"at"`
	Round            int                   `json:"round"`
	Note             string                `json:"note"`
	Attachments      []ReviewAttachmentDTO `json:"attachments"`
	HeadSHA          string                `json:"headSha"`
	BaseSHA          string                `json:"baseSha"`
	Commits          []ReviewCommitDTO     `json:"commits"`
	Verdict          string                `json:"verdict"`
	CommentCount     int                   `json:"commentCount"`
	ThreadSyncIDs    []string              `json:"threadSyncIds"`
	Summary          string                `json:"summary"`
	FixAgentID       int64                 `json:"fixAgentId"`
	FixAgentSyncID   string                `json:"fixAgentSyncId"`
	ToAgentID        int64                 `json:"toAgentId"`
	ToAgentSyncID    string                `json:"toAgentSyncId"`
	MergeMethod      string                `json:"mergeMethod"`
	MergedSHA        string                `json:"mergedSha"`
	OK               bool                  `json:"ok"`
	Reason           string                `json:"reason"`
}

// ReviewCommentDTO 是对话串回复或概览普通评论 DTO。
type ReviewCommentDTO struct {
	ID                    int64                 `json:"id"`
	SyncID                string                `json:"syncId"`
	ReviewID              int64                 `json:"reviewId"`
	ThreadID              int64                 `json:"threadId"`
	ThreadSyncID          string                `json:"threadSyncId"`
	ActorKind             string                `json:"actorKind"`
	ActorAgentID          int64                 `json:"actorAgentId"`
	ActorAgentSyncID      string                `json:"actorAgentSyncId"`
	Body                  string                `json:"body"`
	Attachments           []ReviewAttachmentDTO `json:"attachments"`
	ToAgentSyncIDs        []string              `json:"toAgentSyncIds"`
	DeliveredConversation string                `json:"deliveredConversation"`
	DeliveredQueueID      string                `json:"deliveredQueueId"`
	Createtime            int64                 `json:"createtime"`
}

// ReviewThreadDTO 是审阅对话串 DTO。
type ReviewThreadDTO struct {
	ID                    int64              `json:"id"`
	SyncID                string             `json:"syncId"`
	ReviewID              int64              `json:"reviewId"`
	Round                 int                `json:"round"`
	Anchor                string             `json:"anchor"`
	Path                  string             `json:"path"`
	AttachmentSHA256      string             `json:"attachmentSha256"`
	Side                  string             `json:"side"`
	StartLine             int                `json:"startLine"`
	EndLine               int                `json:"endLine"`
	X                     float64            `json:"x"`
	Y                     float64            `json:"y"`
	ItemID                string             `json:"itemId"`
	Snippet               string             `json:"snippet"`
	Resolved              bool               `json:"resolved"`
	Draft                 bool               `json:"draft"`
	ChatReplyConversation string             `json:"chatReplyConversation"`
	ChatReplyMessage      string             `json:"chatReplyMessage"`
	ChatReplyAgentID      int64              `json:"chatReplyAgentId"`
	ChatReplyAgentSyncID  string             `json:"chatReplyAgentSyncId"`
	ChatReplyAt           int64              `json:"chatReplyAt"`
	Createtime            int64              `json:"createtime"`
	Updatetime            int64              `json:"updatetime"`
	Comments              []ReviewCommentDTO `json:"comments"`
}

// ReviewSummaryDTO 是列表与关联查询返回的审阅摘要 DTO。
type ReviewSummaryDTO struct {
	ID                      int64               `json:"id"`
	SyncID                  string              `json:"syncId"`
	ShortID                 string              `json:"shortId"`
	ProjectID               int64               `json:"projectId"`
	Title                   string              `json:"title"`
	SourceBranch            string              `json:"sourceBranch"`
	BaseBranch              string              `json:"baseBranch"`
	HasCode                 bool                `json:"hasCode"`
	OriginKind              string              `json:"originKind"`
	OriginAgentID           int64               `json:"originAgentId"`
	OriginAgentSyncID       string              `json:"originAgentSyncId"`
	OriginConversation      string              `json:"originConversation"`
	OriginTitle             string              `json:"originTitle"`
	OriginDeviceFingerprint devicefp.Carrier    `json:"originDeviceFingerprint"`
	Reviewers               []ReviewReviewerDTO `json:"reviewers"`
	HumanVerdict            string              `json:"humanVerdict"`
	HumanVerdictRound       int                 `json:"humanVerdictRound"`
	HostKind                string              `json:"hostKind"`
	HostDeviceFingerprint   devicefp.Carrier    `json:"hostDeviceFingerprint"`
	HostPath                string              `json:"hostPath"`
	HostIsLocal             bool                `json:"hostIsLocal"`
	IssueID                 int64               `json:"issueId"`
	IssueSyncID             string              `json:"issueSyncId"`
	Status                  string              `json:"status"`
	Round                   int                 `json:"round"`
	HeadSHA                 string              `json:"headSha"`
	ApprovedHead            string              `json:"approvedHead"`
	MergedSHA               string              `json:"mergedSha"`
	MergeMethod             string              `json:"mergeMethod"`
	UpstreamState           string              `json:"upstreamState"`
	UpstreamError           string              `json:"upstreamError"`
	Createtime              int64               `json:"createtime"`
	Updatetime              int64               `json:"updatetime"`
	NeedsMe                 bool                `json:"needsMe"`
	UnresolvedCount         int64               `json:"unresolvedCount"`
	DraftCount              int                 `json:"draftCount"`
	UnseenCount             int64               `json:"unseenCount"`
	AttachmentCount         int                 `json:"attachmentCount"`
	ChecklistCount          int                 `json:"checklistCount"`
}

// ReviewDetailDTO 是审阅详情 DTO。
type ReviewDetailDTO struct {
	Review        ReviewSummaryDTO             `json:"review"`
	Rounds        []ReviewRoundDTO             `json:"rounds"`
	Checklist     []ReviewChecklistItemViewDTO `json:"checklist"`
	Reviewers     []ReviewReviewerDTO          `json:"reviewers"`
	Activities    []ReviewActivityDTO          `json:"activities"`
	PlainComments []ReviewCommentDTO           `json:"plainComments"`
	Threads       []ReviewThreadDTO            `json:"threads"`
	NeedsMe       bool                         `json:"needsMe"`
}

// ReviewListRequest 是审阅列表查询参数。
type ReviewListRequest struct {
	ProjectID  int64    `json:"projectId"`
	ProjectIDs []int64  `json:"projectIds"`
	Status     string   `json:"status"`
	Statuses   []string `json:"statuses"`
	OriginKind string   `json:"originKind"`
	Keyword    string   `json:"keyword"`
	NeedsMe    bool     `json:"needsMe"`
}

// ReviewListResponse 是审阅列表返回。
type ReviewListResponse struct {
	Items        []*ReviewSummaryDTO `json:"items"`
	StatusCounts map[string]int64    `json:"statusCounts"`
	NeedsMeCount int64               `json:"needsMeCount"`
}

// ReviewDeliveryDTO 是消息投递结果 DTO。
type ReviewDeliveryDTO struct {
	Role              string           `json:"role"`
	State             string           `json:"state"`
	Conversation      string           `json:"conversation"`
	SessionID         int64            `json:"sessionId"`
	AgentID           int64            `json:"agentId"`
	AgentSyncID       string           `json:"agentSyncId"`
	DeviceFingerprint devicefp.Carrier `json:"deviceFingerprint"`
	Title             string           `json:"title"`
	QueueID           string           `json:"queueId"`
	Text              string           `json:"text,omitempty"`
	Err               string           `json:"err"`
}

// ReviewMutationResultDTO 是审阅主体写操作的返回 DTO。
type ReviewMutationResultDTO struct {
	Review     *ReviewSummaryDTO   `json:"review,omitempty"`
	Delivery   *ReviewDeliveryDTO  `json:"delivery,omitempty"`
	Deliveries []ReviewDeliveryDTO `json:"deliveries"`
}

// ReviewReviewerInputDTO 是创建审阅时指定的审阅者。
type ReviewReviewerInputDTO struct {
	Kind        string `json:"kind"`
	AgentSyncID string `json:"agentSyncId"`
}

// ReviewCreateRequest 是发起审阅请求。
type ReviewCreateRequest struct {
	ProjectID       int64                      `json:"projectId"`
	Title           string                     `json:"title"`
	Note            string                     `json:"note"`
	Attachments     []ReviewAttachmentInputDTO `json:"attachments"`
	SourceBranch    string                     `json:"sourceBranch"`
	BaseBranch      string                     `json:"baseBranch"`
	OriginKind      string                     `json:"originKind"`
	OriginSessionID int64                      `json:"originSessionId"`
	OriginAgentID   int64                      `json:"originAgentId"`
	Reviewers       []ReviewReviewerInputDTO   `json:"reviewers"`
	IssueID         int64                      `json:"issueId"`
}

// ReviewSubmitRequest 是提交审阅意见请求。
type ReviewSubmitRequest struct {
	ReviewRef      string                     `json:"reviewRef"`
	Verdict        string                     `json:"verdict"`
	Summary        string                     `json:"summary"`
	Attachments    []ReviewAttachmentInputDTO `json:"attachments"`
	ViewedRound    int                        `json:"viewedRound"`
	FixAgentID     int64                      `json:"fixAgentId"`
	FixAgentSyncID string                     `json:"fixAgentSyncId"`
	ToAgents       []string                   `json:"toAgents"`
}

// ReviewMergeRequest 是合并审阅分支请求。
type ReviewMergeRequest struct {
	ReviewRef string `json:"reviewRef"`
	Method    string `json:"method"`
}

// ReviewMergeResultDTO 是合并审阅分支返回 DTO。
type ReviewMergeResultDTO struct {
	Ok            bool                `json:"ok"`
	Review        *ReviewSummaryDTO   `json:"review,omitempty"`
	Merged        bool                `json:"merged,omitempty"`
	Pushed        bool                `json:"pushed,omitempty"`
	UpstreamState string              `json:"upstreamState,omitempty"`
	UpstreamError string              `json:"upstreamError,omitempty"`
	ErrorCode     string              `json:"errorCode,omitempty"`
	Detail        string              `json:"detail,omitempty"`
	Files         []string            `json:"files,omitempty"`
	Delivery      *ReviewDeliveryDTO  `json:"delivery,omitempty"`
	Deliveries    []ReviewDeliveryDTO `json:"deliveries"`
}

// ReviewFilesRequest 是读取审阅文件变更清单请求。
type ReviewFilesRequest struct {
	ReviewRef string `json:"reviewRef"`
	Range     string `json:"range"` // all | round | since_previous
	Round     int    `json:"round"`
}

// ReviewFileChangeDTO 是单文件变更 DTO。
type ReviewFileChangeDTO struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
	OldSize int64  `json:"oldSize"`
	NewSize int64  `json:"newSize"`
}

// ReviewFilesResultDTO 是读取审阅文件清单返回 DTO。
type ReviewFilesResultDTO struct {
	Ok                bool                  `json:"ok"`
	MergeBase         string                `json:"mergeBase,omitempty"`
	Head              string                `json:"head,omitempty"`
	BaseSHA           string                `json:"baseSha,omitempty"`
	LeftCommit        string                `json:"leftCommit,omitempty"`
	RightCommit       string                `json:"rightCommit,omitempty"`
	BaseUpdated       bool                  `json:"baseUpdated,omitempty"`
	Files             []ReviewFileChangeDTO `json:"files"`
	Commits           []ReviewCommitDTO     `json:"commits"`
	Truncated         bool                  `json:"truncated,omitempty"`
	UnavailableReason string                `json:"unavailableReason,omitempty"`
	UnavailableDetail string                `json:"unavailableDetail,omitempty"`
}

// ReviewFileAtRequest 是读取指定提交单文件内容请求。
type ReviewFileAtRequest struct {
	ReviewRef string `json:"reviewRef"`
	Commit    string `json:"commit"`
	Path      string `json:"path"`
}

// ReviewFileAtResultDTO 是指定提交单文件内容返回 DTO。
type ReviewFileAtResultDTO struct {
	Content  string `json:"content"`
	Exists   bool   `json:"exists"`
	TooLarge bool   `json:"tooLarge"`
}

// ReviewPendingCommitsDTO 是源分支新提交查询结果 DTO。
type ReviewPendingCommitsDTO struct {
	Count int `json:"count"`
	// PushTarget 是合并后会被推送的远端（上游地址或 origin）；只在 PushTargetKnown 为真时可信。
	PushTarget      string `json:"pushTarget"`
	PushTargetKnown bool   `json:"pushTargetKnown"`
}

// ReviewBranchesResultDTO 是项目分支探测结果 DTO。
type ReviewBranchesResultDTO struct {
	Ok                bool             `json:"ok"`
	Branches          []string         `json:"branches"`
	DefaultBase       string           `json:"defaultBase"`
	Hosted            bool             `json:"hosted"`
	HostKind          string           `json:"hostKind"`
	HostDeviceFP      devicefp.Carrier `json:"hostDeviceFingerprint"`
	HostIsLocal       bool             `json:"hostIsLocal"`
	UnavailableReason string           `json:"unavailableReason,omitempty"`
	UnavailableDetail string           `json:"unavailableDetail,omitempty"`
}

// ReviewOpenThreadRequest 是新建对话串请求。
type ReviewOpenThreadRequest struct {
	ReviewRef        string                     `json:"reviewRef"`
	Round            int                        `json:"round"`
	Anchor           string                     `json:"anchor"`
	Path             string                     `json:"path"`
	AttachmentSHA256 string                     `json:"attachmentSha256"`
	Side             string                     `json:"side"`
	StartLine        int                        `json:"startLine"`
	EndLine          int                        `json:"endLine"`
	X                float64                    `json:"x"`
	Y                float64                    `json:"y"`
	ItemID           string                     `json:"itemId"`
	Snippet          string                     `json:"snippet"`
	Body             string                     `json:"body"`
	Attachments      []ReviewAttachmentInputDTO `json:"attachments"`
}

// ReviewEditThreadRequest 是编辑本人草稿对话串请求。
type ReviewEditThreadRequest struct {
	ReviewRef      string                     `json:"reviewRef"`
	ThreadRef      string                     `json:"threadRef"`
	Body           string                     `json:"body"`
	HasAttachments bool                       `json:"hasAttachments"`
	Attachments    []ReviewAttachmentInputDTO `json:"attachments"`
}

// ReviewThreadMutationDTO 是对话串变更返回 DTO。
type ReviewThreadMutationDTO struct {
	ThreadID      int64  `json:"threadId"`
	ThreadSyncID  string `json:"threadSyncId"`
	CommentID     int64  `json:"commentId"`
	CommentSyncID string `json:"commentSyncId"`
}

// ReviewReplyRequest 是回复对话串请求。
type ReviewReplyRequest struct {
	ReviewRef   string                     `json:"reviewRef"`
	ThreadRef   string                     `json:"threadRef"`
	Body        string                     `json:"body"`
	Attachments []ReviewAttachmentInputDTO `json:"attachments"`
	ToAgents    []string                   `json:"toAgents"`
}

// ReviewCommentRequest 是概览普通评论请求。
type ReviewCommentRequest struct {
	ReviewRef     string                     `json:"reviewRef"`
	Body          string                     `json:"body"`
	Attachments   []ReviewAttachmentInputDTO `json:"attachments"`
	ToAgents      []string                   `json:"toAgents"`
	PublishDrafts bool                       `json:"publishDrafts"`
}

// ReviewCommentMutationDTO 是评论写入返回 DTO。
type ReviewCommentMutationDTO struct {
	CommentID     int64               `json:"commentId"`
	CommentSyncID string              `json:"commentSyncId"`
	Delivery      *ReviewDeliveryDTO  `json:"delivery,omitempty"`
	Deliveries    []ReviewDeliveryDTO `json:"deliveries"`
}

// ReviewMarkMutationDTO 是完成清单标记返回 DTO。
type ReviewMarkMutationDTO struct {
	MarkID     int64  `json:"markId"`
	MarkSyncID string `json:"markSyncId"`
	ItemID     string `json:"itemId"`
	Mark       string `json:"mark"`
	Draft      bool   `json:"draft"`
}

// ReviewApproveAllMarksDTO 是批量标记完成清单返回 DTO。
type ReviewApproveAllMarksDTO struct {
	UpdatedCount int      `json:"updatedCount"`
	ItemIDs      []string `json:"itemIds"`
}

// ReviewReviewerRequest 是增删审阅者请求。
type ReviewReviewerRequest struct {
	ReviewRef   string `json:"reviewRef"`
	AgentID     int64  `json:"agentId"`
	AgentSyncID string `json:"agentSyncId"`
	Kind        string `json:"kind"`
}

// ReviewWorkRequest 是停止或继续 agent 会话请求。
type ReviewWorkRequest struct {
	ReviewRef    string `json:"reviewRef"`
	Role         string `json:"role"`
	AgentID      int64  `json:"agentId"`
	AgentSyncID  string `json:"agentSyncId"`
	Conversation string `json:"conversation"`
}

// ReviewIssueChipDTO 是看板任务卡片审阅胶囊 DTO。
type ReviewIssueChipDTO struct {
	ReviewID        int64  `json:"reviewId"`
	ReviewSyncID    string `json:"reviewSyncId"`
	ShortID         string `json:"shortId"`
	Title           string `json:"title"`
	Status          string `json:"status"`
	Round           int    `json:"round"`
	UnresolvedCount int64  `json:"unresolvedCount"`
}

// ReviewIssueChipsGroup 是单条任务的审阅胶囊分组（Wails v2 切片返回值便于生成完整 TS 类型）。
type ReviewIssueChipsGroup struct {
	IssueID int64                 `json:"issueId"`
	Reviews []*ReviewIssueChipDTO `json:"reviews"`
}

// ReviewSessionSourceDTO 是会话「发起审阅」预填来源 DTO。
type ReviewSessionSourceDTO struct {
	SessionID         int64            `json:"sessionId"`
	Conversation      string           `json:"conversation"`
	ProjectID         int64            `json:"projectId"`
	AgentID           int64            `json:"agentId"`
	AgentSyncID       string           `json:"agentSyncId"`
	DeviceFingerprint devicefp.Carrier `json:"deviceFingerprint"`
	Cwd               string           `json:"cwd"`
	OriginTitle       string           `json:"originTitle"`
	IssueID           int64            `json:"issueId"`
	IssueSyncID       string           `json:"issueSyncId"`
}

// ReviewConversationLookupDTO 是跨会话实时状态映射所需的本机会话摘要。
type ReviewConversationLookupDTO struct {
	Conversation string `json:"conversation"`
	SessionID    int64  `json:"sessionId"`
	Exists       bool   `json:"exists"`
	AgentStatus  string `json:"agentStatus"`
	UpdatedAt    int64  `json:"updatedAt"`
	PendingAsk   string `json:"pendingAsk,omitempty"`
	LatestStep   string `json:"latestStep,omitempty"`
	// ActivitySince 是当前活动（这一轮 / 这次等待）的起点（unix ms），活动行据此写「开始了多久」。
	ActivitySince int64 `json:"activitySince,omitempty"`
}

// ListReviews 返回审阅列表与状态计数。
func (a *App) ListReviews(req ReviewListRequest) (*ReviewListResponse, error) {
	res, err := review_svc.Default().List(a.ctx, &review_svc.ListRequest{
		ProjectID:  req.ProjectID,
		ProjectIDs: req.ProjectIDs,
		Status:     req.Status,
		Statuses:   req.Statuses,
		OriginKind: req.OriginKind,
		Keyword:    req.Keyword,
		NeedsMe:    req.NeedsMe,
	})
	if err != nil {
		return nil, codedError(err)
	}
	items := make([]*ReviewSummaryDTO, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, toReviewSummaryDTO(it))
	}
	return &ReviewListResponse{
		Items:        items,
		StatusCounts: res.StatusCounts,
		NeedsMeCount: res.NeedsMeCount,
	}, nil
}

// GetReview 返回单条审阅详情。
func (a *App) GetReview(ref string) (*ReviewDetailDTO, error) {
	res, err := review_svc.Default().Get(a.ctx, &review_svc.GetRequest{ReviewRef: ref})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewDetailDTO(res), nil
}

// CreateReview 发起一条新审阅。
func (a *App) CreateReview(req ReviewCreateRequest) (*ReviewMutationResultDTO, error) {
	revs := make([]sharedreview.Reviewer, 0, len(req.Reviewers))
	for _, r := range req.Reviewers {
		revs = append(revs, sharedreview.Reviewer{
			Kind:        r.Kind,
			AgentSyncID: r.AgentSyncID,
		})
	}
	res, err := review_svc.Default().Create(a.ctx, &review_svc.CreateRequest{
		ProjectID:       req.ProjectID,
		Title:           req.Title,
		Note:            req.Note,
		Attachments:     toAttachmentRefInputs(req.Attachments),
		SourceBranch:    req.SourceBranch,
		BaseBranch:      req.BaseBranch,
		OriginKind:      req.OriginKind,
		OriginSessionID: req.OriginSessionID,
		OriginAgentID:   req.OriginAgentID,
		Reviewers:       revs,
		IssueID:         req.IssueID,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// ReadyReview 请求重审（推进到下一轮）。
func (a *App) ReadyReview(ref string) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().Ready(a.ctx, &review_svc.ReadyRequest{ReviewRef: ref})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// SubmitReview 提交审阅意见（需修改 / 通过）。
func (a *App) SubmitReview(req ReviewSubmitRequest) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().Submit(a.ctx, &review_svc.SubmitRequest{
		ReviewRef:      req.ReviewRef,
		Verdict:        req.Verdict,
		Summary:        req.Summary,
		Attachments:    toAttachmentRefInputs(req.Attachments),
		ViewedRound:    req.ViewedRound,
		FixAgentID:     req.FixAgentID,
		FixAgentSyncID: req.FixAgentSyncID,
		ToAgents:       req.ToAgents,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// CloseReview 关闭审阅。
func (a *App) CloseReview(ref string) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().Close(a.ctx, &review_svc.CloseRequest{ReviewRef: ref})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// ReopenReview 重新打开审阅。
func (a *App) ReopenReview(ref string) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().Reopen(a.ctx, &review_svc.ReopenRequest{ReviewRef: ref})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// MergeReview 执行无工作区合并。
func (a *App) MergeReview(req ReviewMergeRequest) (*ReviewMergeResultDTO, error) {
	res, err := review_svc.Default().Merge(a.ctx, &review_svc.MergeRequest{
		ReviewRef: req.ReviewRef,
		Method:    req.Method,
	})
	if err != nil {
		var uerr *review_svc.HostUnavailableError
		if errors.As(err, &uerr) {
			// 对方版本过旧单独给出，界面据此写「需要升级」而不是「宿主不可用」。
			errorCode := "host_unavailable"
			if uerr.Reason == review_svc.HostUnavailableOutdated {
				errorCode = "host_outdated"
			}
			return &ReviewMergeResultDTO{
				Ok:        false,
				ErrorCode: errorCode,
				Detail:    uerr.Detail,
			}, nil
		}
		return nil, codedError(err)
	}
	deliveryDTO := toReviewDeliveryDTO(res.Delivery)
	deliveries := []ReviewDeliveryDTO{}
	if deliveryDTO != nil {
		deliveries = append(deliveries, *deliveryDTO)
	}
	out := &ReviewMergeResultDTO{
		Ok:         res.Merged && res.Refusal == nil,
		Review:     toReviewSummaryDTO(res.Review),
		Merged:     res.Merged,
		Pushed:     res.Pushed,
		Delivery:   deliveryDTO,
		Deliveries: deliveries,
	}
	if res.Review != nil {
		out.UpstreamState = res.Review.UpstreamState
		out.UpstreamError = res.Review.UpstreamError
	}
	if res.Refusal != nil {
		out.ErrorCode = res.Refusal.Code
		out.Detail = res.Refusal.Detail
		out.Files = res.Refusal.Files
	}
	return out, nil
}

// RetryReviewUpstream 重试推送上游仓库。
func (a *App) RetryReviewUpstream(ref string) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().RetryUpstream(a.ctx, &review_svc.RetryUpstreamRequest{ReviewRef: ref})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// ReviewFiles 读取审阅指定范围的文件变更清单；宿主不可用时返回结构化原因而非抛错。
func (a *App) ReviewFiles(req ReviewFilesRequest) (*ReviewFilesResultDTO, error) {
	res, err := review_svc.Default().FilesOf(a.ctx, &review_svc.FilesOfRequest{
		ReviewRef: req.ReviewRef,
		Range:     req.Range,
		Round:     req.Round,
	})
	if err != nil {
		var uerr *review_svc.HostUnavailableError
		if errors.As(err, &uerr) {
			return &ReviewFilesResultDTO{
				Ok:                false,
				Files:             []ReviewFileChangeDTO{},
				Commits:           []ReviewCommitDTO{},
				UnavailableReason: mapHostUnavailableReason(uerr.Reason),
				UnavailableDetail: uerr.Detail,
			}, nil
		}
		return nil, codedError(err)
	}
	return &ReviewFilesResultDTO{
		Ok:          true,
		MergeBase:   res.MergeBase,
		Head:        res.HeadCommit,
		BaseSHA:     res.BaseCommit,
		LeftCommit:  res.BaseCommit,
		RightCommit: res.HeadCommit,
		BaseUpdated: res.BaseMoved,
		Files:       toFileChangeDTOs(res.Files),
		Commits:     toCommitDTOs(res.Commits),
		Truncated:   res.Truncated,
	}, nil
}

// ReviewFileAt 按提交和路径按需读取单侧文件内容。
func (a *App) ReviewFileAt(req ReviewFileAtRequest) (*ReviewFileAtResultDTO, error) {
	res, err := review_svc.Default().FileAt(a.ctx, &review_svc.FileAtRequest{
		ReviewRef: req.ReviewRef,
		Commit:    req.Commit,
		Path:      req.Path,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return &ReviewFileAtResultDTO{
		Content:  string(res.Content),
		Exists:   res.Exists,
		TooLarge: res.TooLarge,
	}, nil
}

// ReviewPendingCommits 查询源分支相对当前轮次头提交的新提交数。
func (a *App) ReviewPendingCommits(ref string) (*ReviewPendingCommitsDTO, error) {
	res, err := review_svc.Default().PendingCommits(a.ctx, &review_svc.PendingCommitsRequest{ReviewRef: ref})
	if err != nil {
		var uerr *review_svc.HostUnavailableError
		if errors.As(err, &uerr) {
			return &ReviewPendingCommitsDTO{Count: 0}, nil
		}
		return nil, codedError(err)
	}
	return &ReviewPendingCommitsDTO{
		Count:           res.Count,
		PushTarget:      res.PushTarget,
		PushTargetKnown: res.PushTargetKnown,
	}, nil
}

// ReviewBranches 探测项目可用分支与宿主状态；宿主不可用时返回结构化原因。
func (a *App) ReviewBranches(projectID int64) (*ReviewBranchesResultDTO, error) {
	res, err := review_svc.Default().Branches(a.ctx, &review_svc.BranchesRequest{ProjectID: projectID})
	if err != nil {
		var uerr *review_svc.HostUnavailableError
		if errors.As(err, &uerr) {
			return &ReviewBranchesResultDTO{
				Ok:                false,
				Branches:          []string{},
				UnavailableReason: mapHostUnavailableReason(uerr.Reason),
				UnavailableDetail: uerr.Detail,
			}, nil
		}
		return nil, codedError(err)
	}
	branches := make([]string, 0, len(res.Heads))
	for _, h := range res.Heads {
		branches = append(branches, h.Name)
	}
	return &ReviewBranchesResultDTO{
		Ok:           true,
		Branches:     branches,
		DefaultBase:  res.DefaultBase,
		Hosted:       res.Target.Kind == sharedreview.HostServer,
		HostKind:     res.Target.Kind,
		HostDeviceFP: res.Target.DeviceFingerprint,
		HostIsLocal:  isLocalReviewHost(res.Target.Kind, res.Target.DeviceFingerprint),
	}, nil
}

// ReviewOpenThread 新建一条讨论（用户侧先存为草稿）。
func (a *App) ReviewOpenThread(req ReviewOpenThreadRequest) (*ReviewThreadMutationDTO, error) {
	res, err := review_svc.Default().OpenThread(a.ctx, &review_svc.OpenThreadRequest{
		ReviewRef:        req.ReviewRef,
		Round:            req.Round,
		Anchor:           req.Anchor,
		Path:             req.Path,
		AttachmentSHA256: req.AttachmentSHA256,
		Side:             req.Side,
		StartLine:        req.StartLine,
		EndLine:          req.EndLine,
		X:                req.X,
		Y:                req.Y,
		ItemID:           req.ItemID,
		Snippet:          req.Snippet,
		Body:             req.Body,
		Attachments:      toAttachmentRefInputs(req.Attachments),
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toThreadMutationDTO(res), nil
}

// ReviewEditThread 编辑本人草稿对话串。
func (a *App) ReviewEditThread(req ReviewEditThreadRequest) (*ReviewThreadMutationDTO, error) {
	svcReq := &review_svc.EditThreadRequest{
		ReviewRef: req.ReviewRef,
		ThreadRef: req.ThreadRef,
		Body:      req.Body,
	}
	if req.HasAttachments {
		atts := toAttachmentRefInputs(req.Attachments)
		svcReq.Attachments = &atts
	}
	res, err := review_svc.Default().EditThread(a.ctx, svcReq)
	if err != nil {
		return nil, codedError(err)
	}
	return toThreadMutationDTO(res), nil
}

// ReviewDeleteThread 删除本人草稿对话串。
func (a *App) ReviewDeleteThread(reviewRef, threadRef string) error {
	return codedError(review_svc.Default().DeleteThread(a.ctx, &review_svc.DeleteThreadRequest{
		ReviewRef: reviewRef,
		ThreadRef: threadRef,
	}))
}

// ReviewResolveThread 标记对话串已解决或重新打开。
func (a *App) ReviewResolveThread(reviewRef, threadRef string, resolved bool) (*ReviewThreadMutationDTO, error) {
	res, err := review_svc.Default().ResolveThread(a.ctx, &review_svc.ResolveThreadRequest{
		ReviewRef: reviewRef,
		ThreadRef: threadRef,
		Resolved:  resolved,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toThreadMutationDTO(res), nil
}

// ReviewReply 回复已发布对话串。
func (a *App) ReviewReply(req ReviewReplyRequest) (*ReviewCommentMutationDTO, error) {
	res, err := review_svc.Default().Reply(a.ctx, &review_svc.ReplyRequest{
		ReviewRef:   req.ReviewRef,
		ThreadRef:   req.ThreadRef,
		Body:        req.Body,
		Attachments: toAttachmentRefInputs(req.Attachments),
		ToAgents:    req.ToAgents,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toCommentMutationDTO(res), nil
}

// ReviewComment 发概览普通评论。
func (a *App) ReviewComment(req ReviewCommentRequest) (*ReviewCommentMutationDTO, error) {
	res, err := review_svc.Default().Comment(a.ctx, &review_svc.CommentRequest{
		ReviewRef:     req.ReviewRef,
		Body:          req.Body,
		Attachments:   toAttachmentRefInputs(req.Attachments),
		ToAgents:      req.ToAgents,
		PublishDrafts: req.PublishDrafts,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toCommentMutationDTO(res), nil
}

// ReviewWithdrawComment 撤回排队中的评论或回复。
func (a *App) ReviewWithdrawComment(reviewRef, commentRef string) error {
	return codedError(review_svc.Default().WithdrawComment(a.ctx, &review_svc.WithdrawCommentRequest{
		ReviewRef:  reviewRef,
		CommentRef: commentRef,
	}))
}

// ReviewSetMark 给单条完成清单项打草稿标记。
func (a *App) ReviewSetMark(reviewRef, itemID, mark string) (*ReviewMarkMutationDTO, error) {
	res, err := review_svc.Default().SetMark(a.ctx, &review_svc.SetMarkRequest{
		ReviewRef: reviewRef,
		ItemID:    itemID,
		Mark:      mark,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return &ReviewMarkMutationDTO{
		MarkID:     res.MarkID,
		MarkSyncID: res.MarkSyncID,
		ItemID:     res.ItemID,
		Mark:       res.Mark,
		Draft:      res.Draft,
	}, nil
}

// ReviewApproveAllMarks 一键认可当前轮未标记的已完成清单项。
func (a *App) ReviewApproveAllMarks(reviewRef string) (*ReviewApproveAllMarksDTO, error) {
	res, err := review_svc.Default().ApproveAllMarks(a.ctx, &review_svc.ApproveAllMarksRequest{
		ReviewRef: reviewRef,
	})
	if err != nil {
		return nil, codedError(err)
	}
	ids := res.ItemIDs
	if ids == nil {
		ids = []string{}
	}
	return &ReviewApproveAllMarksDTO{
		UpdatedCount: res.UpdatedCount,
		ItemIDs:      ids,
	}, nil
}

// ReviewAddReviewer 添加审阅者。
func (a *App) ReviewAddReviewer(req ReviewReviewerRequest) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().AddReviewer(a.ctx, &review_svc.AddReviewerRequest{
		ReviewRef:   req.ReviewRef,
		AgentID:     req.AgentID,
		AgentSyncID: req.AgentSyncID,
		Kind:        req.Kind,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// ReviewRemoveReviewer 移开审阅者。
func (a *App) ReviewRemoveReviewer(req ReviewReviewerRequest) (*ReviewMutationResultDTO, error) {
	res, err := review_svc.Default().RemoveReviewer(a.ctx, &review_svc.RemoveReviewerRequest{
		ReviewRef:   req.ReviewRef,
		AgentID:     req.AgentID,
		AgentSyncID: req.AgentSyncID,
		Kind:        req.Kind,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewMutationResultDTO(res), nil
}

// ReviewStopWork 停止修复人或审阅者会话。
func (a *App) ReviewStopWork(req ReviewWorkRequest) error {
	return codedError(review_svc.Default().StopWork(a.ctx, &review_svc.StopWorkRequest{
		ReviewRef:    req.ReviewRef,
		Role:         req.Role,
		AgentID:      req.AgentID,
		AgentSyncID:  req.AgentSyncID,
		Conversation: req.Conversation,
	}))
}

// ReviewResumeWork 让已停止的修复人或审阅者会话继续。
func (a *App) ReviewResumeWork(req ReviewWorkRequest) (*ReviewDeliveryDTO, error) {
	res, err := review_svc.Default().ResumeWork(a.ctx, &review_svc.ResumeWorkRequest{
		ReviewRef:    req.ReviewRef,
		Role:         req.Role,
		AgentID:      req.AgentID,
		AgentSyncID:  req.AgentSyncID,
		Conversation: req.Conversation,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewDeliveryDTO(res), nil
}

// ReviewsOfIssues 一次性查询看板上多个任务的审阅胶囊摘要。
func (a *App) ReviewsOfIssues(issueIDs []int64) ([]*ReviewIssueChipsGroup, error) {
	res, err := review_svc.Default().ReviewsOfIssues(a.ctx, issueIDs)
	if err != nil {
		return nil, codedError(err)
	}
	out := make([]*ReviewIssueChipsGroup, 0, len(res))
	for id, chips := range res {
		list := make([]*ReviewIssueChipDTO, 0, len(chips))
		for _, c := range chips {
			if c == nil {
				continue
			}
			list = append(list, &ReviewIssueChipDTO{
				ReviewID:        c.ReviewID,
				ReviewSyncID:    c.ReviewSyncID,
				ShortID:         c.ShortID,
				Title:           c.Title,
				Status:          c.Status,
				Round:           c.Round,
				UnresolvedCount: c.UnresolvedCount,
			})
		}
		out = append(out, &ReviewIssueChipsGroup{
			IssueID: id,
			Reviews: list,
		})
	}
	return out, nil
}

// ReviewsOfConversation 查询某条会话关联的全部审阅摘要。
func (a *App) ReviewsOfConversation(conversation string) ([]*ReviewSummaryDTO, error) {
	res, err := review_svc.Default().ReviewsOfConversation(a.ctx, conversation)
	if err != nil {
		return nil, codedError(err)
	}
	out := make([]*ReviewSummaryDTO, 0, len(res))
	for _, it := range res {
		out = append(out, toReviewSummaryDTO(it))
	}
	return out, nil
}

// ReviewSourceOfSession 获取从会话打开「发起审阅」对话框时的预填来源。
func (a *App) ReviewSourceOfSession(sessionID int64) (*ReviewSessionSourceDTO, error) {
	res, err := review_svc.Default().SourceOfSession(a.ctx, sessionID)
	if err != nil {
		return nil, codedError(err)
	}
	return &ReviewSessionSourceDTO{
		SessionID:         res.SessionID,
		Conversation:      res.Conversation,
		ProjectID:         res.ProjectID,
		AgentID:           res.AgentID,
		AgentSyncID:       res.AgentSyncID,
		DeviceFingerprint: res.DeviceFingerprint,
		Cwd:               res.Cwd,
		OriginTitle:       res.OriginTitle,
		IssueID:           res.IssueID,
		IssueSyncID:       res.IssueSyncID,
	}, nil
}

// ReviewLookupConversations 批量把跨端 conversation UUID 解析为本机会话 ID、状态与活动摘要，
// 供审阅页的 liveSessions、origin.gone 与「打开来源会话」使用。
func (a *App) ReviewLookupConversations(conversations []string) ([]*ReviewConversationLookupDTO, error) {
	svc := review_svc.Default()
	if svc == nil || len(conversations) == 0 {
		return make([]*ReviewConversationLookupDTO, 0), nil
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := svc.LookupConversations(ctx, conversations)
	if err != nil {
		return nil, codedError(err)
	}
	out := make([]*ReviewConversationLookupDTO, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, &ReviewConversationLookupDTO{
			Conversation:  row.Conversation,
			SessionID:     row.SessionID,
			Exists:        row.Exists,
			AgentStatus:   row.AgentStatus,
			UpdatedAt:     row.UpdatedAt,
			PendingAsk:    row.PendingAsk,
			LatestStep:    row.LatestStep,
			ActivitySince: row.ActivitySince,
		})
	}
	return out, nil
}

// ReviewAgrctlCapabilityDTO 描述某个会话是否具备运行 agrctl 的能力、不可用原因与是否正在整理中。
type ReviewAgrctlCapabilityDTO struct {
	CanRun     bool   `json:"canRun"`
	ReasonCode string `json:"reasonCode,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Arranging  bool   `json:"arranging"`
}

// ReviewRequestReview 向普通会话发送「整理成审阅」请求，返回投递状态。
func (a *App) ReviewRequestReview(sessionID int64, hasCode bool) (*ReviewDeliveryDTO, error) {
	res, err := review_svc.Default().RequestReview(a.ctx, &review_svc.RequestReviewRequest{
		SessionID: sessionID,
		HasCode:   hasCode,
	})
	if err != nil {
		return nil, codedError(err)
	}
	return toReviewDeliveryDTO(&res.Delivery), nil
}

// ReviewSessionCanRunAgrctl 查询某个会话能否运行 agrctl 以及当前是否正在「整理成审阅」。
func (a *App) ReviewSessionCanRunAgrctl(sessionID int64) (*ReviewAgrctlCapabilityDTO, error) {
	st, err := review_svc.Default().SessionArrangeStatus(a.ctx, sessionID)
	if err != nil {
		return nil, codedError(err)
	}
	if st == nil {
		return &ReviewAgrctlCapabilityDTO{CanRun: false, ReasonCode: "no_backend"}, nil
	}
	return &ReviewAgrctlCapabilityDTO{
		CanRun:     st.CanRun,
		ReasonCode: st.ReasonCode,
		Reason:     st.Reason,
		Arranging:  st.Arranging,
	}, nil
}

// ── DTO 转换辅助 ───────────────────────────────────────────────────────────────

func toAttachmentRefInputs(in []ReviewAttachmentInputDTO) []review_svc.AttachmentRefInput {
	if len(in) == 0 {
		return nil
	}
	out := make([]review_svc.AttachmentRefInput, 0, len(in))
	for _, a := range in {
		out = append(out, review_svc.AttachmentRefInput{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Width:  a.Width,
			Height: a.Height,
		})
	}
	return out
}

func toAttachmentDTO(a review_svc.AttachmentView) ReviewAttachmentDTO {
	return ReviewAttachmentDTO{
		ID:       a.ID,
		SHA256:   a.SHA256,
		Name:     a.Name,
		MIME:     a.MIME,
		Size:     a.Size,
		Width:    a.Width,
		Height:   a.Height,
		Uploaded: a.Uploaded,
	}
}

func toAttachmentDTOs(in []review_svc.AttachmentView) []ReviewAttachmentDTO {
	out := make([]ReviewAttachmentDTO, 0, len(in))
	for _, a := range in {
		out = append(out, toAttachmentDTO(a))
	}
	return out
}

func toCommitDTOs(in []sharedreview.CommitInfo) []ReviewCommitDTO {
	out := make([]ReviewCommitDTO, 0, len(in))
	for _, c := range in {
		out = append(out, ReviewCommitDTO{SHA: c.SHA, Subject: c.Subject})
	}
	return out
}

func toFileChangeDTOs(in []gitkit.FileChange) []ReviewFileChangeDTO {
	out := make([]ReviewFileChangeDTO, 0, len(in))
	for _, f := range in {
		out = append(out, ReviewFileChangeDTO{
			Path:    f.Path,
			OldPath: f.OldPath,
			Status:  f.Status,
			Added:   f.Added,
			Deleted: f.Deleted,
			Binary:  f.Binary,
			OldSize: f.OldSize,
			NewSize: f.NewSize,
		})
	}
	return out
}

func toChecklistItemDTO(it sharedreview.ChecklistItem) ReviewChecklistItemDTO {
	ev := make([]ReviewChecklistEvidenceDTO, 0, len(it.Evidence))
	for _, e := range it.Evidence {
		ev = append(ev, ReviewChecklistEvidenceDTO{
			Kind:  e.Kind,
			Ref:   e.Ref,
			Label: e.Label,
		})
	}
	return ReviewChecklistItemDTO{
		ID:       it.ID,
		Title:    it.Title,
		Note:     it.Note,
		State:    it.State,
		Reason:   it.Reason,
		Evidence: ev,
	}
}

func toReviewerDTOs(in []review_svc.ReviewerView) []ReviewReviewerDTO {
	out := make([]ReviewReviewerDTO, 0, len(in))
	for _, r := range in {
		out = append(out, ReviewReviewerDTO{
			Kind:              r.Kind,
			AgentID:           r.AgentID,
			AgentSyncID:       r.AgentSyncID,
			AgentName:         r.AgentName,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		})
	}
	return out
}

func toReviewSummaryDTO(r *review_svc.ReviewSummary) *ReviewSummaryDTO {
	if r == nil {
		return nil
	}
	return &ReviewSummaryDTO{
		ID:                      r.ID,
		SyncID:                  r.SyncID,
		ShortID:                 r.ShortID,
		ProjectID:               r.ProjectID,
		Title:                   r.Title,
		SourceBranch:            r.SourceBranch,
		BaseBranch:              r.BaseBranch,
		HasCode:                 r.HasCode,
		OriginKind:              r.OriginKind,
		OriginAgentID:           r.OriginAgentID,
		OriginAgentSyncID:       r.OriginAgentSyncID,
		OriginConversation:      r.OriginConversation,
		OriginTitle:             r.OriginTitle,
		OriginDeviceFingerprint: r.OriginDeviceFingerprint,
		Reviewers:               toReviewerDTOs(r.Reviewers),
		HumanVerdict:            r.HumanVerdict,
		HumanVerdictRound:       r.HumanVerdictRound,
		HostKind:                r.HostKind,
		HostDeviceFingerprint:   r.HostDeviceFingerprint,
		HostPath:                r.HostPath,
		HostIsLocal:             isLocalReviewHost(r.HostKind, r.HostDeviceFingerprint),
		IssueID:                 r.IssueID,
		IssueSyncID:             r.IssueSyncID,
		Status:                  r.Status,
		Round:                   r.Round,
		HeadSHA:                 r.HeadSHA,
		ApprovedHead:            r.ApprovedHead,
		MergedSHA:               r.MergedSHA,
		MergeMethod:             r.MergeMethod,
		UpstreamState:           r.UpstreamState,
		UpstreamError:           r.UpstreamError,
		Createtime:              r.Createtime,
		Updatetime:              r.Updatetime,
		NeedsMe:                 r.NeedsMe,
		UnresolvedCount:         r.UnresolvedCount,
		DraftCount:              r.DraftCount,
		UnseenCount:             r.UnseenCount,
		AttachmentCount:         r.AttachmentCount,
		ChecklistCount:          r.ChecklistCount,
	}
}

func toReviewCommentDTO(c review_svc.CommentView) ReviewCommentDTO {
	toAgents := c.ToAgentSyncIDs
	if toAgents == nil {
		toAgents = []string{}
	}
	return ReviewCommentDTO{
		ID:                    c.ID,
		SyncID:                c.SyncID,
		ReviewID:              c.ReviewID,
		ThreadID:              c.ThreadID,
		ThreadSyncID:          c.ThreadSyncID,
		ActorKind:             c.ActorKind,
		ActorAgentID:          c.ActorAgentID,
		ActorAgentSyncID:      c.ActorAgentSyncID,
		Body:                  c.Body,
		Attachments:           toAttachmentDTOs(c.Attachments),
		ToAgentSyncIDs:        toAgents,
		DeliveredConversation: c.DeliveredConversation,
		DeliveredQueueID:      c.DeliveredQueueID,
		Createtime:            c.Createtime,
	}
}

func toReviewDetailDTO(d *review_svc.ReviewDetail) *ReviewDetailDTO {
	if d == nil {
		return nil
	}
	rounds := make([]ReviewRoundDTO, 0, len(d.Rounds))
	for _, rd := range d.Rounds {
		diff := make([]ReviewManifestDiffDTO, 0, len(rd.ManifestDiff))
		for _, md := range rd.ManifestDiff {
			var prev *ReviewAttachmentDTO
			if md.Prev != nil {
				p := toAttachmentDTO(*md.Prev)
				prev = &p
			}
			diff = append(diff, ReviewManifestDiffDTO{
				Attachment: toAttachmentDTO(md.Attachment),
				Prev:       prev,
				Change:     md.Change,
			})
		}
		cl := make([]ReviewChecklistItemDTO, 0, len(rd.Checklist))
		for _, it := range rd.Checklist {
			cl = append(cl, toChecklistItemDTO(it))
		}
		rounds = append(rounds, ReviewRoundDTO{
			Round:            rd.Round,
			At:               rd.At,
			ActorKind:        rd.ActorKind,
			ActorAgentID:     rd.ActorAgentID,
			ActorAgentSyncID: rd.ActorAgentSyncID,
			Note:             rd.Note,
			Attachments:      toAttachmentDTOs(rd.Attachments),
			ManifestDiff:     diff,
			Checklist:        cl,
			HeadSHA:          rd.HeadSHA,
			BaseSHA:          rd.BaseSHA,
			Commits:          toCommitDTOs(rd.Commits),
		})
	}
	checklist := make([]ReviewChecklistItemViewDTO, 0, len(d.Checklist))
	for _, cv := range d.Checklist {
		var prev *ReviewChecklistItemDTO
		if cv.Previous != nil {
			p := toChecklistItemDTO(*cv.Previous)
			prev = &p
		}
		draftMark := ""
		if cv.DraftMark != nil {
			draftMark = *cv.DraftMark
		}
		checklist = append(checklist, ReviewChecklistItemViewDTO{
			Item:          toChecklistItemDTO(cv.Item),
			Change:        cv.Change,
			Previous:      prev,
			PublishedMark: cv.PublishedMark,
			DraftMark:     draftMark,
			KeptApproved:  cv.KeptApproved,
		})
	}
	activities := make([]ReviewActivityDTO, 0, len(d.Activities))
	for _, a := range d.Activities {
		tids := a.ThreadSyncIDs
		if tids == nil {
			tids = []string{}
		}
		activities = append(activities, ReviewActivityDTO{
			ID:               a.ID,
			SyncID:           a.SyncID,
			Kind:             a.Kind,
			ActorKind:        a.ActorKind,
			ActorAgentID:     a.ActorAgentID,
			ActorAgentSyncID: a.ActorAgentSyncID,
			At:               a.At,
			Round:            a.Round,
			Note:             a.Note,
			Attachments:      toAttachmentDTOs(a.Attachments),
			HeadSHA:          a.HeadSHA,
			BaseSHA:          a.BaseSHA,
			Commits:          toCommitDTOs(a.Commits),
			Verdict:          a.Verdict,
			CommentCount:     a.CommentCount,
			ThreadSyncIDs:    tids,
			Summary:          a.Summary,
			FixAgentID:       a.FixAgentID,
			FixAgentSyncID:   a.FixAgentSyncID,
			ToAgentID:        a.ToAgentID,
			ToAgentSyncID:    a.ToAgentSyncID,
			MergeMethod:      a.MergeMethod,
			MergedSHA:        a.MergedSHA,
			OK:               a.OK,
			Reason:           a.Reason,
		})
	}
	plain := make([]ReviewCommentDTO, 0, len(d.PlainComments))
	for _, c := range d.PlainComments {
		plain = append(plain, toReviewCommentDTO(c))
	}
	threads := make([]ReviewThreadDTO, 0, len(d.Threads))
	for _, t := range d.Threads {
		cmts := make([]ReviewCommentDTO, 0, len(t.Comments))
		for _, c := range t.Comments {
			cmts = append(cmts, toReviewCommentDTO(c))
		}
		threads = append(threads, ReviewThreadDTO{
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
			ChatReplyAgentID:      t.ChatReplyAgentID,
			ChatReplyAgentSyncID:  t.ChatReplyAgentSyncID,
			ChatReplyAt:           t.ChatReplyAt,
			Createtime:            t.Createtime,
			Updatetime:            t.Updatetime,
			Comments:              cmts,
		})
	}
	sum := toReviewSummaryDTO(&d.Review)
	return &ReviewDetailDTO{
		Review:        *sum,
		Rounds:        rounds,
		Checklist:     checklist,
		Reviewers:     toReviewerDTOs(d.Reviewers),
		Activities:    activities,
		PlainComments: plain,
		Threads:       threads,
		NeedsMe:       d.NeedsMe,
	}
}

func toReviewDeliveryDTO(d *review_svc.DeliveryResult) *ReviewDeliveryDTO {
	if d == nil {
		return nil
	}
	return &ReviewDeliveryDTO{
		Role:              d.Role,
		State:             string(d.State),
		Conversation:      d.Conversation,
		SessionID:         d.SessionID,
		AgentID:           d.AgentID,
		AgentSyncID:       d.AgentSyncID,
		DeviceFingerprint: d.DeviceFingerprint,
		Title:             d.Title,
		QueueID:           d.QueueID,
		Text:              d.Text,
		Err:               d.Err,
	}
}

func toReviewMutationResultDTO(r *review_svc.MutationResult) *ReviewMutationResultDTO {
	if r == nil {
		return nil
	}
	ds := make([]ReviewDeliveryDTO, 0, len(r.Deliveries))
	for i := range r.Deliveries {
		ds = append(ds, *toReviewDeliveryDTO(&r.Deliveries[i]))
	}
	return &ReviewMutationResultDTO{
		Review:     toReviewSummaryDTO(r.Review),
		Delivery:   toReviewDeliveryDTO(r.Delivery),
		Deliveries: ds,
	}
}

func toThreadMutationDTO(r *review_svc.ThreadMutationResult) *ReviewThreadMutationDTO {
	if r == nil {
		return nil
	}
	return &ReviewThreadMutationDTO{
		ThreadID:      r.ThreadID,
		ThreadSyncID:  r.ThreadSyncID,
		CommentID:     r.CommentID,
		CommentSyncID: r.CommentSyncID,
	}
}

func toCommentMutationDTO(r *review_svc.CommentMutationResult) *ReviewCommentMutationDTO {
	if r == nil {
		return nil
	}
	ds := make([]ReviewDeliveryDTO, 0, len(r.Deliveries))
	for i := range r.Deliveries {
		ds = append(ds, *toReviewDeliveryDTO(&r.Deliveries[i]))
	}
	return &ReviewCommentMutationDTO{
		CommentID:     r.CommentID,
		CommentSyncID: r.CommentSyncID,
		Delivery:      toReviewDeliveryDTO(r.Delivery),
		Deliveries:    ds,
	}
}
