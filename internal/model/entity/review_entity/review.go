// Package review_entity 维护审阅的充血实体：状态与轮次的本地形态、本机编号、
// 以及动态 / 对话串 / 评论 / 清单标记四张子表的行。
//
// 状态流转、拒绝条件与给 agent 的文案是两端共用的纯规则（pkg/syncwire/review）；
// 这一层只负责把那些值落到本机的行上，不复制任何一条规则。
package review_entity

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Review 一条审阅记录。
//
// ID 同时是桌面端本机编号 #N（与看板任务一致，只在这台机器上有意义、不进同步载荷）。
// 交付说明属于每一轮（Activity.Note），审阅本身不单设描述列。
//
// 本机可能不认识的外部引用（发起 Agent、关联任务，以及 ReviewersJSON 里的审阅者 Agent）
// 都原样保留同步标识，不在落库时擦掉；任何读取方展示或使用 Agent 引用时，必须经
// review_repo.Review().ResolveAgentIDs 批量解析再配 ResolveAgentID。
type Review struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ProjectID    int64  `gorm:"column:project_id;type:bigint;not null;default:0"`
	Title        string `gorm:"column:title;type:text;not null;default:''"`
	SourceBranch string `gorm:"column:source_branch;type:text;not null;default:''"`
	BaseBranch   string `gorm:"column:base_branch;type:text;not null;default:''"`

	// 发起方：来源会话 / 某个 agent / 我。
	OriginKind              string           `gorm:"column:origin_kind;type:text;not null;default:''"`
	OriginAgentID           int64            `gorm:"column:origin_agent_id;type:bigint;not null;default:0"`
	OriginAgentSyncID       string           `gorm:"column:origin_agent_sync_id;type:text;not null;default:''"`
	OriginConversation      string           `gorm:"column:origin_conversation;type:text;not null;default:''"`
	OriginTitle             string           `gorm:"column:origin_title;type:text;not null;default:''"`
	OriginDeviceFingerprint devicefp.Carrier `gorm:"column:origin_device_fingerprint;type:text;not null;default:''"`

	// ReviewersJSON 存审阅者列表（JSON 数组，含原始 agent_sync_id，读取时再批量解析）。
	ReviewersJSON string `gorm:"column:reviewers_json;type:text;not null;default:''"`
	// HumanVerdict / HumanVerdictRound 记录用户最近一次给出的结论与轮次。
	HumanVerdict      string `gorm:"column:human_verdict;type:text;not null;default:''"`
	HumanVerdictRound int    `gorm:"column:human_verdict_round;type:int;not null;default:0"`

	// 宿主：Agentre 托管 / 某台机器；无代码审阅时为空。
	HostKind              string           `gorm:"column:host_kind;type:text;not null;default:''"`
	HostDeviceFingerprint devicefp.Carrier `gorm:"column:host_device_fingerprint;type:text;not null;default:''"`
	HostPath              string           `gorm:"column:host_path;type:text;not null;default:''"`

	// 可选的关联任务。任务被删时清掉这两列，审阅本身留着。
	IssueID     int64  `gorm:"column:issue_id;type:bigint;not null;default:0"`
	IssueSyncID string `gorm:"column:issue_sync_id;type:text;not null;default:''"`

	// ReviewStatus 是业务状态（pending / changes / approved / merged / closed）。
	// 列名不叫 status：那一个是本表与其余账号级表一致的本地可见性软删列，两者语义
	// 完全不同，同名会让「已关闭」与「已删除」在 SQL 里分不开。
	ReviewStatus string `gorm:"column:review_status;type:text;not null;default:'pending'"`
	Round        int    `gorm:"column:round;type:int;not null;default:0"`
	HeadSHA      string `gorm:"column:head_sha;type:text;not null;default:''"`
	// ApprovedHead 是通过那一刻的源分支头提交：合并前拿它判断「通过后又有新提交」。
	ApprovedHead  string `gorm:"column:approved_head;type:text;not null;default:''"`
	MergedSHA     string `gorm:"column:merged_sha;type:text;not null;default:''"`
	MergeMethod   string `gorm:"column:merge_method;type:text;not null;default:''"`
	UpstreamState string `gorm:"column:upstream_state;type:text;not null;default:''"`
	UpstreamError string `gorm:"column:upstream_error;type:text;not null;default:''"`

	Status     int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	// SyncMeta 账号级同步元数据（R1）。
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Review) TableName() string { return "reviews" }

// IsActive 报告这一行在本机是否还看得见（本地软删是同步墓碑之外的可见性）。
func (r *Review) IsActive() bool { return r != nil && r.Status == consts.ACTIVE }

// IsOpen 报告审阅是否仍未结束（待审 / 需修改 / 已通过）。
func (r *Review) IsOpen() bool { return r != nil && sharedreview.IsOpen(r.ReviewStatus) }

// HasCode 报告该审阅是否带代码分支（发起时固定，之后轮次不变）。
func (r *Review) HasCode() bool { return r != nil && strings.TrimSpace(r.SourceBranch) != "" }

// Reviewers 解出审阅者列表；坏 JSON 在边界报错。
func (r *Review) Reviewers() ([]sharedreview.Reviewer, error) {
	if r == nil {
		return nil, nil
	}
	items, err := decodeJSONList[syncwire.ReviewReviewerPayload](r.ReviewersJSON)
	if err != nil {
		return nil, err
	}
	return ReviewersFromPayload(items), nil
}

// SetReviewers 把审阅者列表编码写入 ReviewersJSON。
func (r *Review) SetReviewers(reviewers []sharedreview.Reviewer) error {
	raw, err := encodeJSONList(ReviewersToPayload(reviewers))
	if err != nil {
		return err
	}
	r.ReviewersJSON = raw
	return nil
}

// ResolveAgentID 取一个 Agent 引用在本机的本地 ID：行上已解析出本地 ID 时直接用；
// 若本地 ID 为 0（Agent 在审阅之后才同步到达），则从 review_repo.Review().ResolveAgentIDs
// 返回的批量映射里按原样保留的同步标识查。所有读取审阅 / 动态 / 评论 / 标记 Agent 引用的
// 路径都必须走这一口。
func ResolveAgentID(localID int64, syncID string, resolved map[string]int64) int64 {
	if localID > 0 {
		return localID
	}
	if syncID == "" {
		return 0
	}
	return resolved[syncID]
}

// IsKnownStatus 报告取值是不是生命周期里的一个状态。
func IsKnownStatus(status string) bool {
	switch status {
	case sharedreview.StatusPending, sharedreview.StatusChanges,
		sharedreview.StatusApproved, sharedreview.StatusMerged, sharedreview.StatusClosed:
		return true
	default:
		return false
	}
}

// isKnownVerdict 报告取值是不是合法的审阅结论（含空串）。
func isKnownVerdict(v string) bool {
	return v == sharedreview.VerdictNone || v == sharedreview.VerdictChanges || v == sharedreview.VerdictApprove
}

// Check 校验必填字段与枚举。状态流转的接受 / 拒绝条件不在这里——那是
// pkg/syncwire/review 的事，这里只保证一行本身写得进去。
func (r *Review) Check(ctx context.Context) error {
	if r == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(r.Title) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	hasSource := strings.TrimSpace(r.SourceBranch) != ""
	hasBase := strings.TrimSpace(r.BaseBranch) != ""
	if hasSource != hasBase {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if hasSource {
		if r.HostKind != sharedreview.HostServer && r.HostKind != sharedreview.HostMachine {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	} else if r.HostKind != sharedreview.HostNone {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if !IsKnownStatus(r.ReviewStatus) || r.Round < 1 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if r.OriginKind != sharedreview.OriginSession && r.OriginKind != sharedreview.OriginAgent &&
		r.OriginKind != sharedreview.OriginUser {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if !isKnownVerdict(r.HumanVerdict) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	reviewers, err := r.Reviewers()
	if err != nil || len(reviewers) == 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	seenUser := false
	seenAgents := make(map[string]struct{}, len(reviewers))
	for _, rv := range reviewers {
		if !isKnownVerdict(rv.Verdict) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		switch rv.Kind {
		case sharedreview.ActorUser:
			if seenUser || strings.TrimSpace(rv.AgentSyncID) != "" {
				return i18n.NewError(ctx, code.InvalidParameter)
			}
			seenUser = true
		case sharedreview.ActorAgent:
			id := strings.TrimSpace(rv.AgentSyncID)
			if id == "" {
				return i18n.NewError(ctx, code.InvalidParameter)
			}
			if _, dup := seenAgents[id]; dup {
				return i18n.NewError(ctx, code.InvalidParameter)
			}
			seenAgents[id] = struct{}{}
		default:
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	}
	if r.ProjectID < 0 || r.OriginAgentID < 0 || r.IssueID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
