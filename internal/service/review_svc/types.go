package review_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Actor 表示触发审阅动作的操作者（用户或某个 agent）。Kind 为空时默认为用户。
type Actor struct {
	Kind        string // user | agent
	AgentID     int64
	AgentSyncID string
}

// Target 描述带代码审阅的 git 宿主目标（托管服务端或某台机器上的仓库目录）。
type Target struct {
	Kind              string // server | machine
	DeviceFingerprint devicefp.Carrier
	Path              string
}

// HostRange 是宿主返回的两次提交间差异与提交摘要。
type HostRange struct {
	MergeBase string
	Head      string
	// BaseSHA 是基线分支此刻的提交。轮次记的是它，不是 MergeBase：两轮之间基线有没有
	// 前进只能从它看出来。
	BaseSHA   string
	Files     []gitkit.FileChange
	Commits   []sharedreview.CommitInfo
	Truncated bool
}

// Host 是审阅服务依赖的 git 宿主窄端口；由宿主实现（本机 / agentred / 托管服务端）。
type Host interface {
	ResolveTarget(ctx context.Context, projectID int64, sessionID int64) (Target, error)
	Heads(ctx context.Context, target Target) ([]gitkit.Head, error)
	Range(ctx context.Context, target Target, base, head string, direct bool) (HostRange, error)
	PushSource(ctx context.Context, target Target, branch string) error
}

// DeliveryState 描述一次向会话投递消息的结果状态。
type DeliveryState string

const (
	DeliveryStateNone   DeliveryState = ""
	DeliveryStateSent   DeliveryState = "sent"
	DeliveryStateQueued DeliveryState = "queued"
	DeliveryStateFailed DeliveryState = "failed"
)

// DeliveryRole 区分投递目标角色（修复/来源会话 vs 审阅者会话）。
const (
	DeliveryRoleOrigin   = "origin"
	DeliveryRoleReviewer = "reviewer"
)

// DeliveryTarget 描述一次消息投递的目的地：已有会话（Conversation 非空）或按
// (AgentID, ProjectID, Title) 新开会话。
type DeliveryTarget struct {
	Role         string // origin | reviewer
	Conversation string
	AgentID      int64
	AgentSyncID  string
	ProjectID    int64
	Title        string
}

// DeliveryResult 是消息投递后的结果；失败不回滚已持久化的审阅变更，原样交回给界面展示。
type DeliveryResult struct {
	Role              string
	State             DeliveryState
	Conversation      string
	SessionID         int64
	AgentID           int64
	AgentSyncID       string
	DeviceFingerprint devicefp.Carrier
	Title             string
	QueueID           string
	Err               string
}

// Messenger 是审阅服务向会话投递消息、撤回排队消息、停止会话以及检查会话能力的窄端口。
type Messenger interface {
	Deliver(ctx context.Context, target DeliveryTarget, text string, images []chat_svc.SendImage) DeliveryResult
	CancelQueued(ctx context.Context, conversation, queueID string) error
	Stop(ctx context.Context, conversation string) error
	SessionExists(ctx context.Context, conversation string) (bool, error)
	CanRunAgrctl(ctx context.Context, sessionID int64) (bool, string, error)
	SessionAcceptsImages(ctx context.Context, conversation string) (bool, error)
}

// IssueMover 是审阅联动看板任务阶段的窄端口（ISP）。
type IssueMover interface {
	MoveStage(ctx context.Context, issueID int64, stage string) error
}

// AttachmentRefInput 是写操作里传入的附件引用（必须已在 attachment_svc 中落盘）。
type AttachmentRefInput struct {
	SHA256 string
	Name   string
	MIME   string
	Width  int
	Height int
}

// AttachmentView 是视图里展示的单条附件引用。
type AttachmentView struct {
	ID       string
	SHA256   string
	Name     string
	MIME     string
	Size     int64
	Width    int
	Height   int
	Uploaded bool
}

// ManifestDiffView 是某轮附件清单相对上一轮的差异项。
type ManifestDiffView struct {
	Attachment AttachmentView
	Prev       *AttachmentView
	Change     string // added | modified | removed | unchanged
}

// ReviewerView 是审阅者条目加上本机解析出的 AgentID 与名字。
type ReviewerView struct {
	Kind              string
	AgentID           int64
	AgentSyncID       string
	AgentName         string
	Conversation      string
	DeviceFingerprint devicefp.Carrier
	Verdict           string
	VerdictRound      int
}

// RoundView 是审阅单轮的交付视图（含与上一轮的附件清单差异）。
type RoundView struct {
	Round            int
	At               int64
	ActorKind        string
	ActorAgentID     int64
	ActorAgentSyncID string
	Note             string
	Attachments      []AttachmentView
	ManifestDiff     []ManifestDiffView
	Checklist        []sharedreview.ChecklistItem
	HeadSHA          string
	BaseSHA          string
	Commits          []sharedreview.CommitInfo
}

// ActivityView 是时间线上的单条动态。
type ActivityView struct {
	ID               int64
	SyncID           string
	Kind             string
	ActorKind        string
	ActorAgentID     int64
	ActorAgentSyncID string
	At               int64
	Round            int
	Note             string
	Attachments      []AttachmentView
	HeadSHA          string
	BaseSHA          string
	Commits          []sharedreview.CommitInfo
	Verdict          string
	CommentCount     int
	ThreadSyncIDs    []string
	Summary          string
	FixAgentID       int64
	FixAgentSyncID   string
	ToAgentID        int64
	ToAgentSyncID    string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

// CommentView 是对话串回复或概览普通评论的视图。
type CommentView struct {
	ID                    int64
	SyncID                string
	ReviewID              int64
	ThreadID              int64
	ThreadSyncID          string
	ActorKind             string
	ActorAgentID          int64
	ActorAgentSyncID      string
	Body                  string
	Attachments           []AttachmentView
	ToAgentSyncIDs        []string
	DeliveredConversation string
	DeliveredQueueID      string
	Createtime            int64
}

// ThreadView 是审阅对话串视图（含全部回复与「仅在对话里回复」回链）。
type ThreadView struct {
	ID                    int64
	SyncID                string
	ReviewID              int64
	Round                 int
	Anchor                string
	Path                  string
	AttachmentSHA256      string
	Side                  string
	StartLine             int
	EndLine               int
	X                     float64
	Y                     float64
	ItemID                string
	Snippet               string
	Resolved              bool
	Draft                 bool
	ChatReplyConversation string
	ChatReplyMessage      string
	ChatReplyAgentID      int64
	ChatReplyAgentSyncID  string
	ChatReplyAt           int64
	Createtime            int64
	Updatetime            int64
	Comments              []CommentView
}

// ReviewSummary 是列表与关联查询返回的审阅摘要视图。
type ReviewSummary struct {
	ID                      int64
	SyncID                  string
	ShortID                 string
	ProjectID               int64
	Title                   string
	SourceBranch            string
	BaseBranch              string
	HasCode                 bool
	OriginKind              string
	OriginAgentID           int64
	OriginAgentSyncID       string
	OriginConversation      string
	OriginTitle             string
	OriginDeviceFingerprint devicefp.Carrier
	Reviewers               []ReviewerView
	HumanVerdict            string
	HumanVerdictRound       int
	HostKind                string
	HostDeviceFingerprint   devicefp.Carrier
	HostPath                string
	IssueID                 int64
	IssueSyncID             string
	Status                  string
	Round                   int
	HeadSHA                 string
	ApprovedHead            string
	MergedSHA               string
	MergeMethod             string
	UpstreamState           string
	UpstreamError           string
	Createtime              int64
	Updatetime              int64
	NeedsMe                 bool
	UnresolvedCount         int64
	DraftCount              int
	UnseenCount             int64
	AttachmentCount         int
	ChecklistCount          int
}

// ReviewDetail 是审阅详情页的单次视图模型。
type ReviewDetail struct {
	Review        ReviewSummary
	Rounds        []RoundView
	Checklist     []sharedreview.ChecklistItemView
	Reviewers     []ReviewerView
	Activities    []ActivityView
	PlainComments []CommentView
	Threads       []ThreadView
	NeedsMe       bool
}

// ListRequest 是审阅列表筛选条件。
type ListRequest struct {
	Actor      Actor
	ProjectID  int64
	ProjectIDs []int64
	Status     string // "" | all | needs_me | pending | changes | approved | merged | closed
	Statuses   []string
	HasCode    *bool
	OriginKind string
	Keyword    string
	NeedsMe    bool
}

// ListResponse 是审阅列表与状态分桶计数、待我处理总数。
type ListResponse struct {
	Items        []*ReviewSummary
	StatusCounts map[string]int64
	NeedsMeCount int64
}

// GetRequest 是获取审阅详情的请求。
type GetRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
}

// CreateRequest 是发起审阅的请求。
type CreateRequest struct {
	Actor             Actor
	ProjectID         int64
	Title             string
	Note              string
	Attachments       []AttachmentRefInput
	Checklist         []sharedreview.ChecklistItem
	SourceBranch      string
	BaseBranch        string
	OriginKind        string // session | agent | user
	OriginSessionID   int64
	OriginAgentID     int64
	OriginAgentSyncID string
	Reviewers         []sharedreview.Reviewer
	IssueID           int64
	// 可选的显式提交信息；为空且带代码时通过 Host 获取。
	HeadSHA string
	BaseSHA string
	Commits []sharedreview.CommitInfo
}

// ReadyRequest 是请求重审的请求。
type ReadyRequest struct {
	Actor             Actor
	ReviewID          int64
	ReviewRef         string
	Note              string
	Attachments       []AttachmentRefInput
	RemoveAttachments []string
	Checklist         []sharedreview.ChecklistItem
	ChecklistSet      bool
	HeadSHA           string
	BaseSHA           string
	Commits           []sharedreview.CommitInfo
}

// SubmitRequest 是提交审阅意见（需修改 / 通过）的请求。
type SubmitRequest struct {
	Actor          Actor
	ReviewID       int64
	ReviewRef      string
	Verdict        string // changes | approve
	Summary        string
	Attachments    []AttachmentRefInput
	ViewedRound    int
	FixAgentID     int64
	FixAgentSyncID string
	ToAgents       []string
}

// CloseRequest / ReopenRequest 是关闭或重新打开审阅的请求。
type CloseRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
}

type ReopenRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
}

// MergedRequest 是宿主完成合并后记录合并结果的请求（同值幂等）。
type MergedRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	CurrentHead string
	Method      string // squash | merge
	MergedSHA   string
}

// UpstreamResultRequest 是记录托管仓库推向上游结果的请求（同值幂等）。
type UpstreamResultRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
	OK        bool
	Reason    string
}

// OpenThreadRequest 是新建对话串的请求（用户写为草稿，agent 立即发布）。
type OpenThreadRequest struct {
	Actor            Actor
	ReviewID         int64
	ReviewRef        string
	Round            int
	Anchor           string
	Path             string
	AttachmentSHA256 string
	Side             string
	StartLine        int
	EndLine          int
	X                float64
	Y                float64
	ItemID           string
	Snippet          string
	Body             string
	Attachments      []AttachmentRefInput
}

// EditThreadRequest 是编辑本人草稿对话串首条评论的请求。
type EditThreadRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	ThreadID    int64
	ThreadRef   string
	Body        string
	Attachments *[]AttachmentRefInput
}

// DeleteThreadRequest 是删除本人草稿对话串的请求。
type DeleteThreadRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
	ThreadID  int64
	ThreadRef string
}

// ResolveThreadRequest 是标记已解决或重新打开已发布对话串的请求。
type ResolveThreadRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
	ThreadID  int64
	ThreadRef string
	Resolved  bool
}

// ReplyRequest 是回复某条已发布对话串的请求。
type ReplyRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	ThreadID    int64
	ThreadRef   string
	Body        string
	Attachments []AttachmentRefInput
	ToAgents    []string
}

// CommentRequest 是发概览普通评论的请求。
type CommentRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	Body        string
	Attachments []AttachmentRefInput
	ToAgents    []string
}

// WithdrawCommentRequest 是撤回排队中评论的请求。
type WithdrawCommentRequest struct {
	Actor      Actor
	ReviewID   int64
	ReviewRef  string
	CommentID  int64
	CommentRef string
}

// SetMarkRequest 是给单条完成清单项打标记（approved / changes / ""）的请求。
type SetMarkRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
	ItemID    string
	Mark      string
}

// ApproveAllMarksRequest 是把当前轮所有未标记的已完成条目一键标为认可的请求。
type ApproveAllMarksRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
}

// AddReviewerRequest / RemoveReviewerRequest 是添加或移开审阅者的请求。
type AddReviewerRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	AgentID     int64
	AgentSyncID string
	Kind        string // user | agent (default agent if AgentID/AgentSyncID set)
}

type RemoveReviewerRequest struct {
	Actor       Actor
	ReviewID    int64
	ReviewRef   string
	AgentID     int64
	AgentSyncID string
	Kind        string
}

// StopWorkRequest / ResumeWorkRequest 针对修复人或审阅者会话的停止与继续。
type StopWorkRequest struct {
	Actor        Actor
	ReviewID     int64
	ReviewRef    string
	Role         string // fix | review
	AgentID      int64
	AgentSyncID  string
	Conversation string
}

type ResumeWorkRequest struct {
	Actor        Actor
	ReviewID     int64
	ReviewRef    string
	Role         string // fix | review
	AgentID      int64
	AgentSyncID  string
	Conversation string
}

// RequestReviewRequest 是普通会话「整理成审阅」的请求。
type RequestReviewRequest struct {
	SessionID int64
	HasCode   bool
}

// RequestReviewResult 是「整理成审阅」的返回。
type RequestReviewResult struct {
	Delivery DeliveryResult
}

// MutationResult 是审阅主体变更后的返回。
type MutationResult struct {
	Review     *ReviewSummary
	Delivery   *DeliveryResult
	Deliveries []DeliveryResult
}

// ThreadMutationResult 是对话串变更后的返回。
type ThreadMutationResult struct {
	ThreadID      int64
	ThreadSyncID  string
	CommentID     int64
	CommentSyncID string
}

// CommentMutationResult 是回复或普通评论写入后的返回。
type CommentMutationResult struct {
	CommentID     int64
	CommentSyncID string
	Delivery      *DeliveryResult
	Deliveries    []DeliveryResult
}

// MarkMutationResult 是单条清单标记写入后的返回。
type MarkMutationResult struct {
	MarkID     int64
	MarkSyncID string
	ItemID     string
	Mark       string
	Draft      bool
}

// ApproveAllMarksResult 是批量标记完成清单后的返回。
type ApproveAllMarksResult struct {
	UpdatedCount int
	ItemIDs      []string
}

// IssueReviewChip 是看板任务卡片上展示的审阅胶囊数据。
type IssueReviewChip struct {
	ReviewID        int64
	ReviewSyncID    string
	ShortID         string
	Status          string
	Round           int
	UnresolvedCount int64
}

// SessionReviewSource 是从会话打开「发起审阅」对话框时的预填数据。
type SessionReviewSource struct {
	SessionID         int64
	Conversation      string
	ProjectID         int64
	AgentID           int64
	AgentSyncID       string
	DeviceFingerprint devicefp.Carrier
	Cwd               string
	OriginTitle       string
	IssueID           int64
	IssueSyncID       string
}
