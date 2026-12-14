// Package review_entity 维护审阅的充血实体：状态与轮次的本地形态、本机编号、
// 以及动态 / 对话串 / 评论三张子表的行。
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
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Review 一条审阅记录。
//
// ID 同时是桌面端本机编号 #N（与看板任务一致，只在这台机器上有意义、不进同步载荷）。
//
// 三个「本机可能不认识」的引用各存两列：解析出来的本地 ID，以及源端给的那个同步
// 标识。本地 ID 为 0 时同步标识原样留着——本机还没有那个 Agent / 任务，不代表账号里
// 没有；只留本地 ID 的话，下一次推送会把它擦成空串（同 project_location 的
// device_id 缓存 + 原样指纹）。
//
// 迟到引用约定：当 Agent 或任务在审阅之后才同步到达本机时，行上的 *_agent_id /
// issue_id 仍保持 0，只有 *_sync_id 有值。任何读取方展示或使用 Agent 引用时，必须
// 经 review_repo.Review().ResolveAgentIDs 批量解析再配 ResolveAgentID，不要只读
// *_agent_id；按任务查审阅必须走 review_repo.Review().ListByIssues。
type Review struct {
	ID        int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ProjectID int64  `gorm:"column:project_id;type:bigint;not null;default:0"`
	Title     string `gorm:"column:title;type:text;not null;default:''"`
	// Description 是 Markdown 说明。
	Description  string `gorm:"column:description;type:text;not null;default:''"`
	SourceBranch string `gorm:"column:source_branch;type:text;not null;default:''"`
	BaseBranch   string `gorm:"column:base_branch;type:text;not null;default:''"`

	// 发起方：来源会话 / 某个 agent / 我。
	OriginKind              string           `gorm:"column:origin_kind;type:text;not null;default:''"`
	OriginAgentID           int64            `gorm:"column:origin_agent_id;type:bigint;not null;default:0"`
	OriginAgentSyncID       string           `gorm:"column:origin_agent_sync_id;type:text;not null;default:''"`
	OriginConversation      string           `gorm:"column:origin_conversation;type:text;not null;default:''"`
	OriginTitle             string           `gorm:"column:origin_title;type:text;not null;default:''"`
	OriginDeviceFingerprint devicefp.Carrier `gorm:"column:origin_device_fingerprint;type:text;not null;default:''"`

	// 审阅者：我 / 某个 agent（指定 agent 时发起后自动派它来审）。
	ReviewerKind              string           `gorm:"column:reviewer_kind;type:text;not null;default:''"`
	ReviewerAgentID           int64            `gorm:"column:reviewer_agent_id;type:bigint;not null;default:0"`
	ReviewerAgentSyncID       string           `gorm:"column:reviewer_agent_sync_id;type:text;not null;default:''"`
	ReviewerConversation      string           `gorm:"column:reviewer_conversation;type:text;not null;default:''"`
	ReviewerDeviceFingerprint devicefp.Carrier `gorm:"column:reviewer_device_fingerprint;type:text;not null;default:''"`

	// 宿主：Agentre 托管 / 某台机器（机器宿主是承载者指纹 + 项目在那台机器上的路径）。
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
	ApprovedHead      string `gorm:"column:approved_head;type:text;not null;default:''"`
	MergedSHA         string `gorm:"column:merged_sha;type:text;not null;default:''"`
	MergeMethod       string `gorm:"column:merge_method;type:text;not null;default:''"`
	UpstreamState     string `gorm:"column:upstream_state;type:text;not null;default:''"`
	UpstreamError     string `gorm:"column:upstream_error;type:text;not null;default:''"`
	HumanVerdictRound int    `gorm:"column:human_verdict_round;type:int;not null;default:0"`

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

// ResolveAgentID 取一个 Agent 引用在本机的本地 ID：行上已解析出本地 ID 时直接用；
// 若本地 ID 为 0（Agent 在审阅之后才同步到达），则从 review_repo.Review().ResolveAgentIDs
// 返回的批量映射里按原样保留的同步标识查。所有读取审阅 / 动态 / 评论 Agent 引用的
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

// Check 校验必填字段与枚举。状态流转的接受 / 拒绝条件不在这里——那是
// pkg/syncwire/review 的事，这里只保证一行本身写得进去。
func (r *Review) Check(ctx context.Context) error {
	if r == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(r.Title) == "" || strings.TrimSpace(r.SourceBranch) == "" ||
		strings.TrimSpace(r.BaseBranch) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if !IsKnownStatus(r.ReviewStatus) || r.Round < 1 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if r.OriginKind != sharedreview.OriginSession && r.OriginKind != sharedreview.OriginAgent &&
		r.OriginKind != sharedreview.OriginUser {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if r.ReviewerKind != sharedreview.ActorUser && r.ReviewerKind != sharedreview.ActorAgent {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if r.HostKind != sharedreview.HostServer && r.HostKind != sharedreview.HostMachine {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if r.ProjectID < 0 || r.OriginAgentID < 0 || r.ReviewerAgentID < 0 || r.IssueID < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
