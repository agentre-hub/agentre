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
	// ProjectSyncID 仅在 Kind == server 时使用，用于拼接 /v1/git/repos/:projectSyncID 路由，
	// 不会写入审阅实体的 host_path 列。
	ProjectSyncID string
	// PushDeviceFingerprint 与 PushPath 仅在 Kind == server 且从会话/机器推送源分支时作为
	// 本次推送的源仓库提示，不持久化到审阅行。
	PushDeviceFingerprint devicefp.Carrier
	PushPath              string
	// ProjectID 用于 server 宿主在未提供 PushPath 时回查项目所在机器目录，不持久化。
	ProjectID int64
}

// HostUnavailableReason 表示审阅 git 宿主不可用的类型化原因，仅影响文件 diff 与合并。
type HostUnavailableReason string

const (
	HostUnavailableOffline      HostUnavailableReason = "offline"
	HostUnavailableOutdated     HostUnavailableReason = "outdated"
	HostUnavailableHosting      HostUnavailableReason = "hosting"
	HostUnavailableMissing      HostUnavailableReason = "missing"
	HostUnavailableOtherDesktop HostUnavailableReason = "other_desktop"
)

// HostUnavailableError 携带类型化的宿主不可用原因。
type HostUnavailableError struct {
	Reason HostUnavailableReason
	Detail string
	Err    error
}

func (e *HostUnavailableError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return "review host unavailable (" + string(e.Reason) + "): " + e.Detail
	}
	if e.Err != nil {
		return "review host unavailable (" + string(e.Reason) + "): " + e.Err.Error()
	}
	return "review host unavailable (" + string(e.Reason) + ")"
}

func (e *HostUnavailableError) Unwrap() error { return e.Err }

// HostHeads 是宿主返回的分支列表与默认基线信息。
type HostHeads struct {
	Heads                []gitkit.Head
	DefaultBase          string
	OriginHeads          []string
	OriginHasDefaultBase bool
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

// HostFile 是宿主返回的指定提交单个文件内容。
type HostFile struct {
	Content  []byte
	Exists   bool
	TooLarge bool
}

// HostMergeRequest 是向宿主发起无工作区合并的输入。
type HostMergeRequest struct {
	ReviewSyncID   string
	Base           string
	Source         string
	ExpectedSource string
	Method         string // squash | merge
	Title          string
	Body           string
	AuthorName     string
	AuthorEmail    string
}

// HostMergeResult 是宿主执行合并后的返回：ErrorCode 非空代表结构化拒绝（冲突、基线被检出等）。
type HostMergeResult struct {
	MergedSHA         string
	Pushed            bool
	HasUpstreamResult bool
	UpstreamOK        bool
	UpstreamError     string
	ErrorCode         string
	Detail            string
	Files             []string
}

// HostUpstreamResult 是托管服务端推送上游后的结果。
type HostUpstreamResult struct {
	OK     bool
	Reason string
}

// Host 是审阅服务依赖的 git 宿主窄端口；由宿主实现（本机 / agentred / 托管服务端）。
type Host interface {
	ResolveTarget(ctx context.Context, projectID int64, sessionID int64) (Target, error)
	Heads(ctx context.Context, target Target) (HostHeads, error)
	Range(ctx context.Context, target Target, base, head string, direct bool) (HostRange, error)
	FileAt(ctx context.Context, target Target, commit, path string) (HostFile, error)
	Merge(ctx context.Context, target Target, req HostMergeRequest) (HostMergeResult, error)
	PushSource(ctx context.Context, target Target, branch string) error
	PushUpstream(ctx context.Context, target Target, base string) (HostUpstreamResult, error)
	// UpstreamURL 返回托管仓库的上游地址（没有上游为空串）；读不到仓库信息时 known 为 false。
	UpstreamURL(ctx context.Context, target Target) (url string, known bool)
}

// DiffRange 取值：查看全部 / 指定轮次 / 自上一轮以来。
const (
	DiffRangeAll           = "all"
	DiffRangeRound         = "round"
	DiffRangeSincePrevious = "since_previous"
)

// FilesOfRequest 是读取审阅代码文件变更清单的请求。
type FilesOfRequest struct {
	ReviewID  int64
	ReviewRef string
	Range     string // all（默认）| round | since_previous
	Round     int    // Range=="round" 时必填；Range=="since_previous" 时默认取当前轮
}

// FilesOfResult 是审阅 diff 文件清单与元信息。
type FilesOfResult struct {
	BaseCommit string
	HeadCommit string
	MergeBase  string
	BaseMoved  bool
	Files      []gitkit.FileChange
	Commits    []sharedreview.CommitInfo
	Truncated  bool
}

// FileAtRequest 是读取审阅关联提交下单个文件内容的请求。
type FileAtRequest struct {
	ReviewID  int64
	ReviewRef string
	Commit    string
	Path      string
}

// FileAtResult 是单个文件内容。
type FileAtResult struct {
	Content  []byte
	Exists   bool
	TooLarge bool
}

// PendingCommitsRequest 是查询源分支在已审/已通过提交之后新增提交数的请求。
type PendingCommitsRequest struct {
	ReviewID  int64
	ReviewRef string
}

// PendingCommitsResult 是未入轮次的源分支提交数，以及合并会推到哪里。
type PendingCommitsResult struct {
	Count       int
	CurrentHead string
	CompareFrom string
	// PushTarget 是合并后会被推送的远端：托管的上游地址，或机器仓库的 "origin"；不推送为空串。
	PushTarget string
	// PushTargetKnown 为 false 表示没查（还没通过）或查不到，不能当成「不会推送」。
	PushTargetKnown bool
}

// BranchesRequest 是新建审阅对话框查询项目分支清单的请求。
type BranchesRequest struct {
	ProjectID int64
	SessionID int64
}

// BranchesResult 是项目分支与默认基线清单。
type BranchesResult struct {
	Target               Target
	Heads                []gitkit.Head
	DefaultBase          string
	OriginHeads          []string
	OriginHasDefaultBase bool
}

// MergeRequest 是在宿主上执行审阅合并并落库的请求。
type MergeRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
	Method    string // squash | merge
}

// MergeRefusal 是合并被拒时的结构化原因（冲突文件、基线被检出、推送被拒等）。
type MergeRefusal struct {
	Code   string
	Detail string
	Files  []string
}

// MergeResult 是审阅合并的结果：被拒时 Merged=false 且 Review 保持 approved。
type MergeResult struct {
	Review   *ReviewSummary
	Merged   bool
	Pushed   bool
	Refusal  *MergeRefusal
	Delivery *DeliveryResult
}

// RetryUpstreamRequest 是对托管已合并审阅重新推送上游的请求。
type RetryUpstreamRequest struct {
	Actor     Actor
	ReviewID  int64
	ReviewRef string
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
	Text              string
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
	// PublishDrafts 连同用户还没提交的行评论与清单标记一起发出，不给结论、不改审阅状态；
	// 有草稿时正文可以为空。只对用户有效：agent 写的对话串本来就即时发布。
	PublishDrafts bool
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

// SessionArrangeStatus 描述会话「整理成审阅」的 agrctl 能力与当前是否处于整理中。
type SessionArrangeStatus struct {
	CanRun     bool
	ReasonCode string
	Reason     string
	Arranging  bool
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
	Title           string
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
