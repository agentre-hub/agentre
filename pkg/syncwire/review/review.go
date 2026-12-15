// Package review 是审阅模块状态流转、交付物演进、多位审阅者裁决、看板联动、
// 标识解析与给 agent 的消息模板的唯一纯规则实现。
//
// 桌面端与 agentre-server 共同调用本包：不依赖时钟、不做 I/O、只使用 Go 标准库。
// 所有拒绝原因以结构化错误码（*Error）返回，由各宿主自行渲染本地化文案。
package review

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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
	HostNone    = ""
	HostServer  = "server"
	HostMachine = "machine"
)

const (
	VerdictNone    = ""
	VerdictChanges = "changes"
	VerdictApprove = "approve"
)

const (
	ActivityCreated   = "created"
	ActivityPushed    = "pushed"
	ActivitySubmitted = "submitted"
	ActivityRequested = "requested"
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

const (
	RoleFix    = "fix"
	RoleReview = "review"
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
	ErrNothingToReview  = &Error{Code: "nothing_to_review"}
	ErrNothingNew       = &Error{Code: "nothing_new"}
	ErrNeedsReason      = &Error{Code: "needs_reason"}
	ErrTooMany          = &Error{Code: "too_many"}
	ErrTooLarge         = &Error{Code: "too_large"}
	ErrNeedsContent     = &Error{Code: "needs_content"}
	ErrNeedsFixer       = &Error{Code: "needs_fixer"}
	ErrMarksNotApproved = &Error{Code: "marks_not_approved"}
	ErrStaleRound       = &Error{Code: "stale_round"}
	ErrNotOpen          = &Error{Code: "not_open"}
	ErrNotReviewer      = &Error{Code: "not_reviewer"}
	ErrHasVerdict       = &Error{Code: "has_verdict"}
	ErrLastReviewer     = &Error{Code: "last_reviewer"}
	ErrNoCode           = &Error{Code: "no_code"}
	ErrNotApproved      = &Error{Code: "not_approved"}
	ErrSourceMoved      = &Error{Code: "source_moved"}
	ErrWrongStatus      = &Error{Code: "wrong_status"}
	ErrAmbiguousID      = &Error{Code: "ambiguous_id"}
	ErrNotFound         = &Error{Code: "not_found"}
	ErrInvalidInput     = &Error{Code: "invalid_input"}
)

// ── 数据结构 ────────────────────────────────────────────────────────────────

// Actor 表示触发审阅动作的操作者（用户或某个 agent）。
type Actor struct {
	Kind        string // user | agent
	AgentSyncID string
}

// Reviewer 是审阅里的单个审阅者条目（用户或某个 agent）。
// Verdict 与 VerdictRound 仅记录 agent 审阅者最近一次的结论；用户结论记在 Review 顶层。
type Reviewer struct {
	Kind              string // user | agent
	AgentSyncID       string
	Conversation      string
	DeviceFingerprint string
	Verdict           string // "" | changes | approve
	VerdictRound      int
}

// CommitInfo 是某一轮审阅包含的单条提交摘要。
type CommitInfo struct {
	SHA     string
	Subject string
}

// Review 是审阅状态机所需的完整状态视图。
type Review struct {
	SyncID                  string
	ProjectSyncID           string
	Title                   string
	SourceBranch            string
	BaseBranch              string
	OriginKind              string // session | agent | user
	OriginAgentSyncID       string
	OriginConversation      string
	OriginTitle             string
	OriginDeviceFingerprint string
	Reviewers               []Reviewer
	HumanVerdict            string // "" | changes | approve
	HumanVerdictRound       int
	HostKind                string // "" | server | machine
	HostDeviceFingerprint   string
	HostPath                string
	IssueSyncID             string
	Status                  string // pending | changes | approved | merged | closed
	Round                   int
	HeadSHA                 string
	ApprovedHead            string
	MergedSHA               string
	MergeMethod             string
	UpstreamState           string // "" | ok | failed
	UpstreamError           string
	Createtime              int64
	Updatetime              int64
}

// HasCode 报告该审阅是否带有代码分支（在发起时固定，之后轮次不变）。
func (r Review) HasCode() bool {
	return strings.TrimSpace(r.SourceBranch) != ""
}

// Activity 是状态流转产生的一条仅追加动态记录。
type Activity struct {
	Kind             string // created | pushed | submitted | requested | merged | upstream | closed | reopened
	ActorKind        string // user | agent
	ActorAgentSyncID string
	At               int64
	Round            int
	Note             string
	Attachments      []Attachment
	Checklist        []ChecklistItem
	HeadSHA          string
	BaseSHA          string
	Commits          []CommitInfo
	Verdict          string
	Summary          string
	CommentCount     int
	ThreadSyncIDs    []string // 仅 submitted：随这次提交发布的对话串
	FixAgentSyncID   string
	ToAgentSyncID    string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

// Snapshot 是 Create 返回的审阅初始快照。
type Snapshot struct {
	Review Review
}

// CreateInput 是发起一份新审阅的全部输入。
type CreateInput struct {
	SyncID                  string
	ProjectSyncID           string
	Title                   string
	SourceBranch            string
	BaseBranch              string
	OriginKind              string
	OriginAgentSyncID       string
	OriginConversation      string
	OriginTitle             string
	OriginDeviceFingerprint string
	Reviewers               []Reviewer
	HostKind                string
	HostDeviceFingerprint   string
	HostPath                string
	IssueSyncID             string
	HeadSHA                 string
	BaseSHA                 string
	Commits                 []CommitInfo
	Deliverables            Deliverables
}

// ReadyInput 是请求重审时的输入。
type ReadyInput struct {
	Deliverables Deliverables
	HeadSHA      string
	BaseSHA      string
	Commits      []CommitInfo
}

// SubmitInput 是提交审阅意见时的输入。
type SubmitInput struct {
	Verdict      string
	Summary      string
	Attachments  []Attachment
	Drafts       int
	Threads      []string // 随这次提交发布的对话串的同步标识（草稿，或审阅 agent 上次提交后写的）
	MarksChanges int
	ViewedRound  int // 0 视为当前轮；< 当前轮时「通过」被拒、「需修改」落到当前轮
	FixAgent     string
}

// ThreadInput 是新建对话串时的锚点输入，用于 ValidateThread。
type ThreadInput struct {
	Anchor    string
	Path      string
	Side      string
	StartLine int
	EndLine   int
	X         float64
	Y         float64
	ItemID    string
}

// ── 状态流转 ────────────────────────────────────────────────────────────────

// Create 校验发起条件并生成第 1 轮审阅与 created 动态。
// 交付说明、完成清单、附件、代码四者至少有一样；带代码时源分支必须相对基线至少有一个提交。
func Create(in CreateInput, actor Actor, now int64) (Snapshot, []Activity, error) {
	if strings.TrimSpace(in.ProjectSyncID) == "" {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "project_sync_id is required"}
	}
	if strings.TrimSpace(in.Title) == "" {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "title is required"}
	}
	// 标题是每条 agent 消息的抬头，也是合并提交的标题：只能一行，且有长度上限。
	if strings.IndexFunc(in.Title, unicode.IsControl) >= 0 || !utf8.ValidString(in.Title) {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "title must be a single line of text"}
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.Title)) > MaxTitleRunes {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: fmt.Sprintf("title exceeds %d characters", MaxTitleRunes)}
	}

	sourceBranch := strings.TrimSpace(in.SourceBranch)
	baseBranch := strings.TrimSpace(in.BaseBranch)
	hasCode := sourceBranch != "" || baseBranch != ""
	if hasCode && (sourceBranch == "" || baseBranch == "") {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "source_branch and base_branch must both be set or both be empty"}
	}

	if len(in.Deliverables.Note) > MaxNoteBytes {
		return Snapshot{}, nil, &Error{Code: ErrTooLarge.Code, Detail: "note exceeds 256 KiB"}
	}
	manifest, _, err := NextManifest(nil, in.Deliverables)
	if err != nil {
		return Snapshot{}, nil, err
	}
	delivForChecklist := in.Deliverables
	if len(delivForChecklist.Checklist) > 0 {
		delivForChecklist.ChecklistSet = true
	}
	checklist, _, err := NextChecklist(nil, delivForChecklist, 1)
	if err != nil {
		return Snapshot{}, nil, err
	}

	if hasCode {
		if strings.TrimSpace(in.HeadSHA) == "" {
			return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "head sha is required"}
		}
		if len(in.Commits) == 0 {
			return Snapshot{}, nil, ErrNothingToReview
		}
		switch in.HostKind {
		case HostServer:
		case HostMachine:
			if strings.TrimSpace(in.HostDeviceFingerprint) == "" || strings.TrimSpace(in.HostPath) == "" {
				return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "machine host requires device_fingerprint and path"}
			}
		default:
			return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "invalid host_kind"}
		}
	} else {
		if in.HostKind != HostNone {
			return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "review without code must not specify host_kind"}
		}
		if strings.TrimSpace(in.Deliverables.Note) == "" && len(manifest) == 0 && len(checklist) == 0 {
			return Snapshot{}, nil, ErrNothingToReview
		}
	}

	originKind := in.OriginKind
	if originKind == "" {
		originKind = OriginUser
	}
	if originKind != OriginSession && originKind != OriginAgent && originKind != OriginUser {
		return Snapshot{}, nil, &Error{Code: ErrInvalidInput.Code, Detail: "invalid origin_kind"}
	}

	reviewers, err := normalizeReviewers(in.Reviewers)
	if err != nil {
		return Snapshot{}, nil, err
	}

	if actor.Kind == "" {
		actor.Kind = ActorUser
	}
	if err := validateActor(actor); err != nil {
		return Snapshot{}, nil, err
	}

	r := Review{
		SyncID:                  in.SyncID,
		ProjectSyncID:           in.ProjectSyncID,
		Title:                   in.Title,
		SourceBranch:            sourceBranch,
		BaseBranch:              baseBranch,
		OriginKind:              originKind,
		OriginAgentSyncID:       in.OriginAgentSyncID,
		OriginConversation:      in.OriginConversation,
		OriginTitle:             in.OriginTitle,
		OriginDeviceFingerprint: in.OriginDeviceFingerprint,
		Reviewers:               reviewers,
		HostKind:                in.HostKind,
		HostDeviceFingerprint:   in.HostDeviceFingerprint,
		HostPath:                in.HostPath,
		IssueSyncID:             in.IssueSyncID,
		Status:                  StatusPending,
		Round:                   1,
		Createtime:              now,
		Updatetime:              now,
	}
	act := Activity{
		Kind:             ActivityCreated,
		ActorKind:        actor.Kind,
		ActorAgentSyncID: actor.AgentSyncID,
		At:               now,
		Round:            1,
		Note:             in.Deliverables.Note,
		Attachments:      manifest,
		Checklist:        checklist,
	}
	if hasCode {
		r.HeadSHA = in.HeadSHA
		act.HeadSHA = in.HeadSHA
		act.BaseSHA = in.BaseSHA
		act.Commits = slices.Clone(in.Commits)
	}
	return Snapshot{Review: r}, []Activity{act}, nil
}

// CheckReadyStatus 判断审阅当前状态能否请求重审：只看状态，不看交付物。宿主在推送源分支等
// 有副作用的准备之前先调它，避免一次注定被拒的重审也挪动了托管分支。
func CheckReadyStatus(s Review) error {
	if !IsOpen(s.Status) {
		return ErrNotOpen
	}
	if s.Status != StatusChanges && s.Status != StatusApproved {
		return ErrWrongStatus
	}
	// 没有代码的审阅「已通过」就是终点，只能改为需修改，不能再请求重审。
	if s.Status == StatusApproved && !s.HasCode() {
		return ErrWrongStatus
	}
	return nil
}

// Ready 在需修改或已通过（仅带代码）状态下且交付物有变化时开启下一轮待审。
// 没有新提交、附件清单未变、完成清单未变且未写交付说明时返回 ErrNothingNew。
func Ready(s Review, prev RoundState, a Actor, in ReadyInput, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if err := CheckReadyStatus(s); err != nil {
		return Review{}, Activity{}, err
	}
	if len(in.Deliverables.Note) > MaxNoteBytes {
		return Review{}, Activity{}, &Error{Code: ErrTooLarge.Code, Detail: "note exceeds 256 KiB"}
	}

	manifest, manifestChanged, err := NextManifest(prev.Attachments, in.Deliverables)
	if err != nil {
		return Review{}, Activity{}, err
	}
	checklist, checklistChanged, err := NextChecklist(prev.Checklist, in.Deliverables, s.Round+1)
	if err != nil {
		return Review{}, Activity{}, err
	}
	noteChanged := strings.TrimSpace(in.Deliverables.Note) != ""

	codeChanged := false
	nextHead := s.HeadSHA
	if s.HasCode() {
		if in.HeadSHA != "" && in.HeadSHA != s.HeadSHA {
			codeChanged = true
			nextHead = in.HeadSHA
		}
	}

	if !codeChanged && !manifestChanged && !checklistChanged && !noteChanged {
		return Review{}, Activity{}, ErrNothingNew
	}

	s.Round++
	s.Status = StatusPending
	s.ApprovedHead = ""
	s.Reviewers = slices.Clone(s.Reviewers)
	if s.HasCode() {
		s.HeadSHA = nextHead
	}
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityPushed,
		ActorKind:        a.Kind,
		ActorAgentSyncID: a.AgentSyncID,
		At:               now,
		Round:            s.Round,
		Note:             in.Deliverables.Note,
		Attachments:      manifest,
		Checklist:        checklist,
	}
	if s.HasCode() {
		act.HeadSHA = s.HeadSHA
		act.BaseSHA = in.BaseSHA
		act.Commits = slices.Clone(in.Commits)
	}
	return s, act, nil
}

// StatusAfterVerdicts 根据本轮已给出的审阅结论计算审阅状态：
//   - 用户本轮点了「通过」立即算已通过，且在本轮内终局；用户本轮点了「需修改」同理；
//   - 否则本轮任一位审阅者要求修改 → 需修改；
//   - 全部审阅者在本轮均已通过 → 已通过；
//   - 其余情况 → 待审。
func StatusAfterVerdicts(s Review) string {
	if s.HumanVerdictRound == s.Round && s.HumanVerdict != VerdictNone {
		if s.HumanVerdict == VerdictApprove {
			return StatusApproved
		}
		if s.HumanVerdict == VerdictChanges {
			return StatusChanges
		}
	}

	for _, rev := range s.Reviewers {
		if rev.Kind == ActorAgent && rev.VerdictRound == s.Round && rev.Verdict == VerdictChanges {
			return StatusChanges
		}
	}

	if len(s.Reviewers) == 0 {
		return StatusPending
	}
	for _, rev := range s.Reviewers {
		switch rev.Kind {
		case ActorUser:
			// 用户若在本轮已给结论，上面分支已提前返回。
			return StatusPending
		case ActorAgent:
			if rev.VerdictRound != s.Round || rev.Verdict != VerdictApprove {
				return StatusPending
			}
		}
	}
	return StatusApproved
}

// Submit 提交审阅意见（需修改或通过）。
//
// 用户在待审 / 需修改 / 已通过下随时可提交（已通过下仅允许改为需修改）；
// agent 仅限审阅者列表中的成员提交，且在用户本轮已给过结论后照常记录动态与自身结论、但不改变状态。
func Submit(s Review, a Actor, in SubmitInput, now int64) (Review, Activity, error) {
	if err := validateActor(a); err != nil {
		return Review{}, Activity{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, Activity{}, ErrNotOpen
	}
	if in.Verdict != VerdictChanges && in.Verdict != VerdictApprove {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "invalid verdict"}
	}
	if len(in.Summary) > MaxBodyBytes {
		return Review{}, Activity{}, &Error{Code: ErrTooLarge.Code, Detail: "summary exceeds 64 KiB"}
	}
	if len(in.Attachments) > MaxCommentAttachments {
		return Review{}, Activity{}, &Error{Code: ErrTooMany.Code, Detail: fmt.Sprintf("attachments exceed %d", MaxCommentAttachments)}
	}
	for _, att := range in.Attachments {
		if err := validateAttachment(att); err != nil {
			return Review{}, Activity{}, err
		}
	}
	if in.ViewedRound < 0 || in.ViewedRound > s.Round {
		return Review{}, Activity{}, &Error{Code: ErrInvalidInput.Code, Detail: "invalid viewed_round"}
	}
	if in.ViewedRound > 0 && in.ViewedRound < s.Round && in.Verdict == VerdictApprove {
		return Review{}, Activity{}, ErrStaleRound
	}
	if in.Verdict == VerdictApprove && in.MarksChanges > 0 {
		return Review{}, Activity{}, ErrMarksNotApproved
	}
	if in.Verdict == VerdictChanges &&
		in.Drafts <= 0 &&
		in.MarksChanges <= 0 &&
		strings.TrimSpace(in.Summary) == "" &&
		len(in.Attachments) == 0 {
		return Review{}, Activity{}, ErrNeedsContent
	}

	hasOrigin := strings.TrimSpace(s.OriginConversation) != "" || strings.TrimSpace(s.OriginAgentSyncID) != ""
	s.Reviewers = slices.Clone(s.Reviewers)

	switch a.Kind {
	case ActorUser:
		if s.Status == StatusApproved && in.Verdict != VerdictChanges {
			return Review{}, Activity{}, ErrWrongStatus
		}
		if in.Verdict == VerdictChanges && !hasOrigin && strings.TrimSpace(in.FixAgent) == "" {
			return Review{}, Activity{}, ErrNeedsFixer
		}
		s.HumanVerdict = in.Verdict
		s.HumanVerdictRound = s.Round
		s.Status = StatusAfterVerdicts(s)
		if s.Status == StatusApproved && s.HasCode() {
			s.ApprovedHead = s.HeadSHA
		} else {
			s.ApprovedHead = ""
		}

	case ActorAgent:
		idx := findReviewerIndex(s.Reviewers, a)
		if idx < 0 {
			return Review{}, Activity{}, ErrNotReviewer
		}
		s.Reviewers[idx].Verdict = in.Verdict
		s.Reviewers[idx].VerdictRound = s.Round

		// 用户本轮已经给过结论时，agent 的结论照常记录与发布，但不改变审阅状态。
		if s.HumanVerdictRound != s.Round {
			nextStatus := StatusAfterVerdicts(s)
			// 已通过后再加审阅者时状态先保持已通过；新审阅者点「通过」不回退成待审，只有「需修改」才翻转。
			if s.Status == StatusApproved && nextStatus == StatusPending {
				nextStatus = StatusApproved
			}
			if nextStatus == StatusChanges && !hasOrigin && strings.TrimSpace(in.FixAgent) == "" {
				return Review{}, Activity{}, ErrNeedsFixer
			}
			s.Status = nextStatus
			if s.Status == StatusApproved && s.HasCode() {
				s.ApprovedHead = s.HeadSHA
			} else {
				s.ApprovedHead = ""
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
		Verdict:          in.Verdict,
		Summary:          in.Summary,
		Attachments:      slices.Clone(in.Attachments),
		CommentCount:     in.Drafts,
		ThreadSyncIDs:    slices.Clone(in.Threads),
		FixAgentSyncID:   in.FixAgent,
	}
	return s, act, nil
}

// AddReviewer 添加一位审阅者（已存在时不重复添加，仍产生一条 requested 动态以便再次派发）。
// 添加审阅者不改变当前状态。
func AddReviewer(s Review, actor Actor, rev Reviewer, now int64) (Review, Activity, error) {
	if err := validateActor(actor); err != nil {
		return Review{}, Activity{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, Activity{}, ErrNotOpen
	}
	if err := validateReviewer(rev); err != nil {
		return Review{}, Activity{}, err
	}

	s.Reviewers = slices.Clone(s.Reviewers)
	target := Actor{Kind: rev.Kind, AgentSyncID: rev.AgentSyncID}
	if findReviewerIndex(s.Reviewers, target) < 0 {
		s.Reviewers = append(s.Reviewers, Reviewer{
			Kind:              rev.Kind,
			AgentSyncID:       rev.AgentSyncID,
			Conversation:      rev.Conversation,
			DeviceFingerprint: rev.DeviceFingerprint,
		})
	}
	s.Updatetime = now

	act := Activity{
		Kind:             ActivityRequested,
		ActorKind:        actor.Kind,
		ActorAgentSyncID: actor.AgentSyncID,
		At:               now,
		Round:            s.Round,
		ToAgentSyncID:    rev.AgentSyncID,
	}
	return s, act, nil
}

// RemoveReviewer 移开一位尚未在本轮给出结论的审阅者；至少保留一位审阅者。
// 移开后若剩余审阅者均已在本轮通过，状态自动变为已通过。
func RemoveReviewer(s Review, actor Actor, target Actor, now int64) (Review, error) {
	if err := validateActor(actor); err != nil {
		return Review{}, err
	}
	if err := validateActor(target); err != nil {
		return Review{}, err
	}
	if !IsOpen(s.Status) {
		return Review{}, ErrNotOpen
	}
	idx := findReviewerIndex(s.Reviewers, target)
	if idx < 0 {
		return Review{}, ErrNotFound
	}
	if len(s.Reviewers) <= 1 {
		return Review{}, ErrLastReviewer
	}
	if target.Kind == ActorUser {
		if s.HumanVerdictRound == s.Round && s.HumanVerdict != VerdictNone {
			return Review{}, ErrHasVerdict
		}
	} else if s.Reviewers[idx].VerdictRound == s.Round && s.Reviewers[idx].Verdict != VerdictNone {
		return Review{}, ErrHasVerdict
	}

	s.Reviewers = slices.Delete(slices.Clone(s.Reviewers), idx, idx+1)
	if s.Status == StatusPending {
		if next := StatusAfterVerdicts(s); next == StatusApproved {
			s.Status = StatusApproved
			if s.HasCode() {
				s.ApprovedHead = s.HeadSHA
			}
		}
	}
	s.Updatetime = now
	return s, nil
}

// CanMerge 检查审阅是否满足合并前置条件（带代码、已通过、且通过时的头提交就是当前源分支头）。
func CanMerge(s Review, currentHead string) error {
	if !s.HasCode() {
		return ErrNoCode
	}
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
	// 重新打开就是请人重新看：留着关闭前的结论，待审的审阅会不再提醒我，agent 的新结论也不生效。
	s.HumanVerdict, s.HumanVerdictRound = VerdictNone, 0
	s.Reviewers = slices.Clone(s.Reviewers)
	for i := range s.Reviewers {
		s.Reviewers[i].Verdict, s.Reviewers[i].VerdictRound = VerdictNone, 0
	}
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
// 没有代码的审阅在「通过」时直接进入已完成，带代码的审阅在「合并」时进入已完成。
func StageFor(event string, hasCode bool) (stage string, move bool) {
	switch event {
	case ActivityCreated, "ready", ActivityPushed:
		return StageReview, true
	case VerdictChanges:
		return StageDoing, true
	case ActivityMerged:
		return StageDone, true
	case VerdictApprove:
		if !hasCode {
			return StageDone, true
		}
		return "", false
	default:
		return "", false
	}
}

// NeedsMe 报告审阅是否属于「待我处理」：
//   - 审阅者里有我、状态为待审且我本轮还没给结论；
//   - 或者带代码、状态为已通过且我发起 / 审阅 / 参与过。
//
// （「有 agent 在等我回答」由查看端根据实时会话状态叠加。）
func NeedsMe(s Review, iParticipated bool) bool {
	isUserReviewer := findReviewerIndex(s.Reviewers, Actor{Kind: ActorUser}) >= 0
	switch s.Status {
	case StatusPending:
		userDecided := s.HumanVerdictRound == s.Round && s.HumanVerdict != VerdictNone
		return isUserReviewer && !userDecided
	case StatusApproved:
		return s.HasCode() && (s.OriginKind == OriginUser || isUserReviewer || iParticipated)
	default:
		return false
	}
}

// ValidateThread 按锚点类型校验对话串的位置参数。
func ValidateThread(in ThreadInput) error {
	switch in.Anchor {
	case AnchorCode, AnchorFileLine:
		if strings.TrimSpace(in.Path) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "path is required"}
		}
		return validateLineRange(in.Side, in.StartLine, in.EndLine)
	case AnchorNoteLine:
		return validateLineRange(in.Side, in.StartLine, in.EndLine)
	case AnchorImage:
		if strings.TrimSpace(in.Path) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "image path is required"}
		}
		if math.IsNaN(in.X) || math.IsNaN(in.Y) || in.X < 0 || in.X > 100 || in.Y < 0 || in.Y > 100 {
			return &Error{Code: ErrInvalidInput.Code, Detail: "image coordinates must be within 0..100"}
		}
		return nil
	case AnchorFile:
		if strings.TrimSpace(in.Path) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "file path is required"}
		}
		return nil
	case AnchorChecklist:
		if strings.TrimSpace(in.ItemID) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "item_id is required"}
		}
		return nil
	default:
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid anchor"}
	}
}

// ValidateComment 校验一条评论（对话串回复或概览普通评论）的正文与附件。
// 正文与附件至少要有其一。
func ValidateComment(body string, attachments []Attachment) error {
	if strings.TrimSpace(body) == "" && len(attachments) == 0 {
		return ErrNeedsContent
	}
	if len(body) > MaxBodyBytes {
		return &Error{Code: ErrTooLarge.Code, Detail: "comment body exceeds 64 KiB"}
	}
	if len(attachments) > MaxCommentAttachments {
		return &Error{Code: ErrTooMany.Code, Detail: fmt.Sprintf("attachments exceed %d", MaxCommentAttachments)}
	}
	for _, a := range attachments {
		if err := validateAttachment(a); err != nil {
			return err
		}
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

// MatchThreadID 在某个审阅的对话串同步标识中按精确匹配或不少于 8 字符的唯一后缀解析引用，
// 不区分大小写。有歧义时明确说是对话串标识，避免与审阅标识的歧义混淆。
func MatchThreadID(list []string, ref string) (string, error) {
	matched, err := MatchID(list, ref)
	if err != nil {
		if re, ok := err.(*Error); ok && re.Code == ErrAmbiguousID.Code {
			return "", &Error{
				Code:   ErrAmbiguousID.Code,
				Detail: fmt.Sprintf("thread %q matches multiple threads in this review; use a longer id", strings.TrimSpace(ref)),
			}
		}
		return "", err
	}
	return matched, nil
}

// ── 内部校验辅助 ────────────────────────────────────────────────────────────

func validateLineRange(side string, startLine, endLine int) error {
	if side != SideBase && side != SideSource {
		return &Error{Code: ErrInvalidInput.Code, Detail: "side must be base or source"}
	}
	if startLine <= 0 || endLine < startLine {
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid line range"}
	}
	return nil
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

func validateReviewer(r Reviewer) error {
	switch r.Kind {
	case ActorUser:
		if strings.TrimSpace(r.AgentSyncID) != "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "user reviewer must not have agent_sync_id"}
		}
		return nil
	case ActorAgent:
		if strings.TrimSpace(r.AgentSyncID) == "" {
			return &Error{Code: ErrInvalidInput.Code, Detail: "agent reviewer requires agent_sync_id"}
		}
		return nil
	default:
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid reviewer kind"}
	}
}

func normalizeReviewers(in []Reviewer) ([]Reviewer, error) {
	if len(in) == 0 {
		return []Reviewer{{Kind: ActorUser}}, nil
	}
	out := make([]Reviewer, 0, len(in))
	seenUser := false
	seenAgents := make(map[string]struct{}, len(in))
	for _, r := range in {
		if err := validateReviewer(r); err != nil {
			return nil, err
		}
		if r.Kind == ActorUser {
			if seenUser {
				return nil, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate user reviewer"}
			}
			seenUser = true
		} else {
			if _, dup := seenAgents[r.AgentSyncID]; dup {
				return nil, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate agent reviewer: " + r.AgentSyncID}
			}
			seenAgents[r.AgentSyncID] = struct{}{}
		}
		out = append(out, Reviewer{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
		})
	}
	return out, nil
}

func findReviewerIndex(list []Reviewer, a Actor) int {
	for i, r := range list {
		if r.Kind != a.Kind {
			continue
		}
		if a.Kind == ActorUser || r.AgentSyncID == a.AgentSyncID {
			return i
		}
	}
	return -1
}
