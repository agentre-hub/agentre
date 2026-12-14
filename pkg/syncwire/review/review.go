// Package review 是审阅模块状态流转、看板联动、标识解析与给 agent 的消息模板的唯一纯规则实现。
//
// 桌面端与 agentre-server 共同调用本包：不依赖时钟、不做 I/O、只使用 Go 标准库。
// 所有拒绝原因以结构化错误码（*Error）返回，由各宿主自行渲染本地化文案。
package review

import (
	"slices"
	"strings"
)

// ── 状态与词表 ──────────────────────────────────────────────────────────────

const (
	StatusPending  = "pending"
	StatusChanges  = "changes"
	StatusApproved = "approved"
	StatusMerged   = "merged"
	StatusClosed   = "closed"
)

const (
	ActorUser  = "user"
	ActorAgent = "agent"
)

const (
	OriginSession = "session"
	OriginAgent   = "agent"
	OriginUser    = "user"
)

const (
	HostServer  = "server"
	HostMachine = "machine"
)

const (
	VerdictChanges = "changes"
	VerdictApprove = "approve"
)

const (
	ActivityCreated   = "created"
	ActivityPushed    = "pushed"
	ActivitySubmitted = "submitted"
	ActivityMerged    = "merged"
	ActivityUpstream  = "upstream"
	ActivityClosed    = "closed"
	ActivityReopened  = "reopened"
)

const (
	MergeSquash = "squash"
	MergeCommit = "merge"
)

const (
	UpstreamNone   = ""
	UpstreamOK     = "ok"
	UpstreamFailed = "failed"
)

const (
	SideBase   = "base"
	SideSource = "source"
)

const (
	StageDoing  = "doing"
	StageReview = "review"
	StageDone   = "done"
)

// ShortIDLen 是跨端短标识的固定长度。
const ShortIDLen = 8

// ── 结构化错误 ──────────────────────────────────────────────────────────────

// Error 表示审阅规则拒绝了某次操作；Code 在桌面端、服务端与 CLI 之间稳定不变。
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

// Is 按错误码匹配，让带 Detail 的实例也能被 errors.Is(err, ErrXxx) 识别。
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return e.Code == t.Code
}

var (
	ErrNothingToReview = &Error{Code: "nothing_to_review"}
	ErrNoNewCommits    = &Error{Code: "no_new_commits"}
	ErrNeedsContent    = &Error{Code: "needs_content"}
	ErrNeedsFixer      = &Error{Code: "needs_fixer"}
	ErrNotOpen         = &Error{Code: "not_open"}
	ErrNotReviewer     = &Error{Code: "not_reviewer"}
	ErrNotApproved     = &Error{Code: "not_approved"}
	ErrSourceMoved     = &Error{Code: "source_moved"}
	ErrWrongStatus     = &Error{Code: "wrong_status"}
	ErrAmbiguousID     = &Error{Code: "ambiguous_id"}
	ErrNotFound        = &Error{Code: "not_found"}
	ErrInvalidInput    = &Error{Code: "invalid_input"}
)

// ── 数据结构 ────────────────────────────────────────────────────────────────

// Actor 表示触发审阅动作的操作者（用户或某个 agent）。
type Actor struct {
	Kind        string // user | agent
	AgentSyncID string
}

// CommitInfo 是某一轮审阅包含的单条提交摘要。
type CommitInfo struct {
	SHA     string
	Subject string
}

// Review 是审阅状态机所需的完整状态视图。
type Review struct {
	SyncID                    string
	ProjectSyncID             string
	Title                     string
	Description               string
	SourceBranch              string
	BaseBranch                string
	OriginKind                string // session | agent | user
	OriginAgentSyncID         string
	OriginConversation        string
	OriginTitle               string
	OriginDeviceFingerprint   string
	ReviewerKind              string // user | agent
	ReviewerAgentSyncID       string
	ReviewerConversation      string
	ReviewerDeviceFingerprint string
	HostKind                  string // server | machine
	HostDeviceFingerprint     string
	HostPath                  string
	IssueSyncID               string
	Status                    string // pending | changes | approved | merged | closed
	Round                     int
	HeadSHA                   string
	ApprovedHead              string
	MergedSHA                 string
	MergeMethod               string
	UpstreamState             string // "" | ok | failed
	UpstreamError             string
	HumanVerdictRound         int
	Createtime                int64
	Updatetime                int64
}

// Activity 是状态流转产生的一条仅追加动态记录。
type Activity struct {
	Kind             string // created | pushed | submitted | merged | upstream | closed | reopened
	ActorKind        string // user | agent
	ActorAgentSyncID string
	At               int64
	Round            int
	HeadSHA          string
	BaseSHA          string
	Commits          []CommitInfo
	Verdict          string // changes | approve
	CommentCount     int
	Summary          string
	FixAgentSyncID   string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

// Snapshot 是发起审阅后的初始快照。
type Snapshot struct {
	Review Review
}

// CreateInput 是发起审阅的输入参数。
type CreateInput struct {
	SyncID                    string
	ProjectSyncID             string
	Title                     string
	Description               string
	SourceBranch              string
	BaseBranch                string
	OriginKind                string
	OriginAgentSyncID         string
	OriginConversation        string
	OriginTitle               string
	OriginDeviceFingerprint   string
	ReviewerKind              string
	ReviewerAgentSyncID       string
	ReviewerConversation      string
	ReviewerDeviceFingerprint string
	HostKind                  string
	HostDeviceFingerprint     string
	HostPath                  string
	IssueSyncID               string
	Actor                     Actor
	HeadSHA                   string
	BaseSHA                   string
	Commits                   []CommitInfo
}

// ── 状态流转 ────────────────────────────────────────────────────────────────

// Create 校验发起条件并创建第 1 轮待审快照与 created 动态。
func Create(now int64, in CreateInput) (Snapshot, []Activity, error) {
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.SourceBranch) == "" || strings.TrimSpace(in.BaseBranch) == "" {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "title, source_branch and base_branch are required"}
	}
	if in.SourceBranch == in.BaseBranch {
		return Snapshot{}, nil, ErrNothingToReview
	}
	if in.HeadSHA == "" || (in.BaseSHA != "" && in.HeadSHA == in.BaseSHA) || len(in.Commits) == 0 {
		return Snapshot{}, nil, ErrNothingToReview
	}

	originKind := in.OriginKind
	if originKind == "" {
		originKind = OriginUser
	}
	switch originKind {
	case OriginSession, OriginAgent, OriginUser:
	default:
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "invalid origin_kind"}
	}

	reviewerKind := in.ReviewerKind
	if reviewerKind == "" {
		reviewerKind = ActorUser
	}
	switch reviewerKind {
	case ActorUser:
	case ActorAgent:
		if strings.TrimSpace(in.ReviewerAgentSyncID) == "" {
			return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "reviewer_agent_sync_id is required"}
		}
	default:
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "invalid reviewer_kind"}
	}

	switch in.HostKind {
	case HostServer, HostMachine:
	default:
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "invalid host_kind"}
	}

	actor := in.Actor
	if actor.Kind == "" {
		actor.Kind = ActorUser
	}
	if err := validateActor(actor); err != nil {
		return Snapshot{}, nil, err
	}

	r := Review{
		SyncID:                    in.SyncID,
		ProjectSyncID:             in.ProjectSyncID,
		Title:                     in.Title,
		Description:               in.Description,
		SourceBranch:              in.SourceBranch,
		BaseBranch:                in.BaseBranch,
		OriginKind:                originKind,
		OriginAgentSyncID:         in.OriginAgentSyncID,
		OriginConversation:        in.OriginConversation,
		OriginTitle:               in.OriginTitle,
		OriginDeviceFingerprint:   in.OriginDeviceFingerprint,
		ReviewerKind:              reviewerKind,
		ReviewerAgentSyncID:       in.ReviewerAgentSyncID,
		ReviewerConversation:      in.ReviewerConversation,
		ReviewerDeviceFingerprint: in.ReviewerDeviceFingerprint,
		HostKind:                  in.HostKind,
		HostDeviceFingerprint:     in.HostDeviceFingerprint,
		HostPath:                  in.HostPath,
		IssueSyncID:               in.IssueSyncID,
		Status:                    StatusPending,
		Round:                     1,
		HeadSHA:                   in.HeadSHA,
		Createtime:                now,
		Updatetime:                now,
	}
	act := Activity{
		Kind:             ActivityCreated,
		ActorKind:        actor.Kind,
		ActorAgentSyncID: actor.AgentSyncID,
		At:               now,
		Round:            1,
		HeadSHA:          in.HeadSHA,
		BaseSHA:          in.BaseSHA,
		Commits:          slices.Clone(in.Commits),
	}
	return Snapshot{Review: r}, []Activity{act}, nil
}

// Ready 在需修改或已通过状态下且源分支头提交有变化时开启下一轮待审。
func Ready(s Review, a Actor, head, base string, commits []CommitInfo, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, Activity{}, ErrNotOpen
	}
	if s.Status != StatusChanges && s.Status != StatusApproved {
		return Review{}, Activity{}, ErrWrongStatus
	}
	if head == "" {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "head sha is required"}
	}
	if head == s.HeadSHA {
		return Review{}, Activity{}, ErrNoNewCommits
	}

	s.Round++
	s.Status = StatusPending
	s.HeadSHA = head
	s.ApprovedHead = ""
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityPushed,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
		HeadSHA:          head,
		BaseSHA:          base,
		Commits:          slices.Clone(commits),
	}
	return s, act, nil
}

// Submit 提交审阅意见（需修改或通过）。
//
// 用户在待审 / 需修改 / 已通过下随时可提交（已通过下仅允许改为需修改）；
// 只有被指定的审阅 agent 能提交，且仅在待审且用户本轮尚未给过结论时改变状态，否则只记录动态不改状态。
func Submit(s Review, a Actor, verdict, summary string, drafts int, fixAgent string, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, Activity{}, ErrNotOpen
	}
	if verdict != VerdictChanges && verdict != VerdictApprove {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "invalid verdict"}
	}
	if verdict == VerdictChanges && drafts <= 0 && strings.TrimSpace(summary) == "" {
		return Review{}, Activity{}, ErrNeedsContent
	}

	hasOrigin := strings.TrimSpace(s.OriginConversation) != "" || strings.TrimSpace(s.OriginAgentSyncID) != ""

	switch a.Kind {
	case ActorUser:
		if s.Status == StatusApproved && verdict != VerdictChanges {
			return Review{}, Activity{}, ErrWrongStatus
		}
		if verdict == VerdictChanges && !hasOrigin && strings.TrimSpace(fixAgent) == "" {
			return Review{}, Activity{}, ErrNeedsFixer
		}
		if verdict == VerdictChanges {
			s.Status = StatusChanges
			s.ApprovedHead = ""
		} else {
			s.Status = StatusApproved
			s.ApprovedHead = s.HeadSHA
		}
		s.HumanVerdictRound = s.Round

	case ActorAgent:
		// 写代码的 agent 也拿得到 agrctl，不限定身份它就能给自己的改动标「通过」再合并。
		if s.ReviewerKind != ActorAgent || s.ReviewerAgentSyncID != a.AgentSyncID {
			return Review{}, Activity{}, ErrNotReviewer
		}
		// 仅当待审且用户本轮尚未给出结论时，agent 的结论才改变审阅状态；
		// 其余打开状态下照常发布动态，但不改状态也不动已通过的头提交。
		if s.Status == StatusPending && s.HumanVerdictRound != s.Round {
			if verdict == VerdictChanges {
				if !hasOrigin && strings.TrimSpace(fixAgent) == "" {
					return Review{}, Activity{}, ErrNeedsFixer
				}
				s.Status = StatusChanges
				s.ApprovedHead = ""
			} else {
				s.Status = StatusApproved
				s.ApprovedHead = s.HeadSHA
			}
		}
	}

	s.Updatetime = now
	act := Activity{
		Kind:             ActivitySubmitted,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
		Verdict:          verdict,
		CommentCount:     drafts,
		Summary:          summary,
		FixAgentSyncID:   fixAgent,
	}
	return s, act, nil
}

// CanMerge 检查审阅是否满足合并前置条件（已通过且通过时的头提交就是当前源分支头）。
func CanMerge(s Review, currentHead string) error {
	if s.Status != StatusApproved {
		return ErrNotApproved
	}
	if currentHead == "" || s.ApprovedHead == "" || currentHead != s.ApprovedHead {
		return ErrSourceMoved
	}
	return nil
}

// Merged 在宿主完成合并后记录合并结果，状态进入终态 merged。
func Merged(s Review, a Actor, currentHead, method, mergedSHA string, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if err := CanMerge(s, currentHead); err != nil {
		return Review{}, Activity{}, err
	}
	if method != MergeSquash && method != MergeCommit {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "invalid merge method"}
	}
	if strings.TrimSpace(mergedSHA) == "" {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "merged sha is required"}
	}

	s.Status = StatusMerged
	s.MergeMethod = method
	s.MergedSHA = mergedSHA
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityMerged,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
		MergeMethod:      method,
		MergedSHA:        mergedSHA,
	}
	return s, act, nil
}

// UpstreamResult 记录托管仓库合并后推向上游的结果；失败时审阅保持已合并。
func UpstreamResult(s Review, a Actor, ok bool, reason string, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if s.Status != StatusMerged {
		return Review{}, Activity{}, ErrWrongStatus
	}

	if ok {
		s.UpstreamState = UpstreamOK
		s.UpstreamError = ""
	} else {
		s.UpstreamState = UpstreamFailed
		s.UpstreamError = reason
	}
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityUpstream,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
		OK:               ok,
		Reason:           reason,
	}
	return s, act, nil
}

// Close 关闭任何未合并的打开审阅；已合并与已关闭均拒绝。
func Close(s Review, a Actor, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, Activity{}, ErrNotOpen
	}

	s.Status = StatusClosed
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityClosed,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
	}
	return s, act, nil
}

// Reopen 重新打开已关闭的审阅并回到待审；已合并是终态不可重开。
func Reopen(s Review, a Actor, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if s.Status != StatusClosed {
		return Review{}, Activity{}, ErrWrongStatus
	}

	s.Status = StatusPending
	s.ApprovedHead = ""
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityReopened,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
	}
	return s, act, nil
}

// ── 辅助判定与看板联动 ──────────────────────────────────────────────────────

// IsOpen 报告审阅是否处于打开状态（待审 / 需修改 / 已通过）。
func IsOpen(status string) bool {
	return status == StatusPending || status == StatusChanges || status == StatusApproved
}

// StageFor 返回审阅事件对应的看板任务目标阶段；不触发阶段联动时返回 ("", false)。
func StageFor(event string) (stage string, move bool) {
	switch event {
	case ActivityCreated, "ready", ActivityPushed:
		return StageReview, true
	case VerdictChanges:
		return StageDoing, true
	case ActivityMerged:
		return StageDone, true
	default:
		return "", false
	}
}

// NeedsMe 报告审阅是否属于「待我处理」：
// 审阅者是我且状态为待审，或者我发起 / 审阅过、状态为已通过但未合并。
func NeedsMe(s Review, iParticipated bool) bool {
	switch s.Status {
	case StatusPending:
		return s.ReviewerKind == ActorUser
	case StatusApproved:
		return s.OriginKind == OriginUser || s.ReviewerKind == ActorUser || iParticipated
	default:
		return false
	}
}

// ValidateThread 校验对话串锚点的路径、侧与行范围。
func ValidateThread(path, side string, startLine, endLine int) error {
	if strings.TrimSpace(path) == "" {
		return &Error{Code: ErrInvalidInput.Code, Detail: "path is required"}
	}
	if side != SideBase && side != SideSource {
		return &Error{Code: ErrInvalidInput.Code, Detail: "side must be base or source"}
	}
	if startLine <= 0 || endLine < startLine {
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid line range"}
	}
	return nil
}

// ValidateCommentTarget 校验评论必须且只能挂在对话串或整体意见动态之一上。
func ValidateCommentTarget(threadSyncID, activitySyncID string) error {
	hasThread := strings.TrimSpace(threadSyncID) != ""
	hasActivity := strings.TrimSpace(activitySyncID) != ""
	if hasThread == hasActivity {
		return &Error{Code: ErrInvalidInput.Code, Detail: "exactly one of thread_sync_id or activity_sync_id is required"}
	}
	return nil
}

// ── 跨端短标识 ──────────────────────────────────────────────────────────────

// ShortID 返回同步标识的末 8 个字符。
//
// 同步标识是 ULID：开头是毫秒时间戳，同一秒内连发的几条对话串前 8 位完全相同，
// 能区分它们的只有尾部的随机段。
func ShortID(syncID string) string {
	if len(syncID) <= ShortIDLen {
		return syncID
	}
	return syncID[len(syncID)-ShortIDLen:]
}

// MatchID 在候选列表中按精确匹配或不少于 8 字符的唯一后缀解析同步标识，不区分大小写。
func MatchID(list []string, ref string) (string, error) {
	ref = strings.ToUpper(strings.TrimSpace(ref))
	if ref == "" {
		return "", ErrNotFound
	}
	for _, id := range list {
		if strings.ToUpper(id) == ref {
			return id, nil
		}
	}
	if len(ref) < ShortIDLen {
		return "", &Error{Code: ErrNotFound.Code, Detail: ref}
	}
	var matched string
	for _, id := range list {
		if !strings.HasSuffix(strings.ToUpper(id), ref) {
			continue
		}
		if matched == "" {
			matched = id
			continue
		}
		if matched != id {
			return "", &Error{Code: ErrAmbiguousID.Code, Detail: ref}
		}
	}
	if matched == "" {
		return "", &Error{Code: ErrNotFound.Code, Detail: ref}
	}
	return matched, nil
}

func validateActor(a Actor) error {
	switch a.Kind {
	case ActorUser:
		return nil
	case ActorAgent:
		if strings.TrimSpace(a.AgentSyncID) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "actor agent_sync_id is required"}
		}
		return nil
	default:
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid actor kind"}
	}
}
