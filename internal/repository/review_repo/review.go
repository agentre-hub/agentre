// Package review_repo 提供审阅、轮次动态、对话串与评论的持久化访问。
//
// 四张表都是账号级对象（各自匿名内嵌 SyncMeta）：新增与更新都就地补齐同步标识，
// 本机编号 #N 即 reviews.id，只在这一侧生效。
package review_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

//go:generate mockgen -source review.go -destination mock_review_repo/mock_review.go

// ListFilter 是审阅列表与状态计数共用的过滤条件。
type ListFilter struct {
	// ProjectID 单项目筛选；ProjectIDs 非空时优先（带子树的项目范围）。
	ProjectID  int64
	ProjectIDs []int64
	// Statuses 非空 = 只取这几个业务状态。
	Statuses []string
}

// ReviewRepo 审阅仓储接口。
type ReviewRepo interface {
	Create(ctx context.Context, r *review_entity.Review) error
	// CreateFromSync 同步落地专用：保留载荷带来的 createtime / updatetime，不用本机时钟覆盖。
	CreateFromSync(ctx context.Context, r *review_entity.Review) error
	Update(ctx context.Context, r *review_entity.Review) error
	// UpdateFromSync 同步落地专用：按载荷的 createtime / updatetime 落库。
	UpdateFromSync(ctx context.Context, r *review_entity.Review) error
	Find(ctx context.Context, id int64) (*review_entity.Review, error)
	FindBySyncID(ctx context.Context, syncID string) (*review_entity.Review, error)
	List(ctx context.Context, filter ListFilter) ([]*review_entity.Review, error)
	// StatusCounts 按业务状态分桶的条数（列表页每个页签的计数）。
	StatusCounts(ctx context.Context, filter ListFilter) (map[string]int64, error)
	// ListByIssues 一组任务关联的全部审阅（含已合并 / 已关闭，最新在前）。单条查询同时
	// 覆盖 issue_id 已解析的行，以及任务晚于审阅到达时 issue_id 仍为 0、靠 issue_sync_id
	// 匹配的行。
	ListByIssues(ctx context.Context, issueIDs []int64) ([]*review_entity.Review, error)
	// ResolveAgentIDs 批量把迟到 Agent 引用的原始同步标识解析成本机 agents.id（单次查询）。
	// 读取审阅 / 动态 / 评论里的 Agent 引用时都必须通过它 + review_entity.ResolveAgentID。
	ResolveAgentIDs(ctx context.Context, syncIDs []string) (map[string]int64, error)
	// ListByOriginConversation 从某个会话发起的审阅（会话里回看、以及「该会话已
	// 关联唯一任务」时的自动关联）。
	ListByOriginConversation(ctx context.Context, conversation string) ([]*review_entity.Review, error)
	// ListUntombstonedByProject 项目名下全部审阅，含本机已软删、墓碑尚未送达的行：
	// 删项目时它们的墓碑要一并上行（R6），按可见性过滤会让那些墓碑永远发不出去。
	ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Review, error)
	// Delete 软删一篇审阅，连同它的动态、对话串、评论（它们的墓碑各有自己的标识）。
	Delete(ctx context.Context, id int64) error
	// DeleteByProject 软删项目名下的审阅及其子行，四条语句改完（不按审阅逐篇循环）。
	DeleteByProject(ctx context.Context, projectID int64) error
	// ClearIssueLink 清掉指向某个任务的关联（任务被删），审阅本身留着，并返回被改动的
	// 审阅行（id / sync_id / sync_version），供本机删除路径把这些审阅排入出站更新。
	ClearIssueLink(ctx context.Context, issueID int64, issueSyncID string) ([]*review_entity.Review, error)
}

var defaultReview ReviewRepo

func Review() ReviewRepo             { return defaultReview }
func RegisterReview(impl ReviewRepo) { defaultReview = impl }
func NewReview() ReviewRepo          { return &reviewRepo{} }

type reviewRepo struct{}

func (r *reviewRepo) Create(ctx context.Context, row *review_entity.Review) error {
	now := time.Now().UnixMilli()
	if row.Createtime == 0 {
		row.Createtime = now
	}
	row.Updatetime = now
	return r.insert(ctx, row)
}

func (r *reviewRepo) CreateFromSync(ctx context.Context, row *review_entity.Review) error {
	now := time.Now().UnixMilli()
	if row.Createtime == 0 {
		row.Createtime = now
	}
	if row.Updatetime == 0 {
		row.Updatetime = row.Createtime
	}
	return r.insert(ctx, row)
}

func (r *reviewRepo) insert(ctx context.Context, row *review_entity.Review) error {
	if row.Status == 0 {
		row.Status = consts.ACTIVE
	}
	if row.ReviewStatus == "" {
		row.ReviewStatus = sharedreview.StatusPending
	}
	// 同步标识在行创建时就地生成，未登录期间也照常写入（R1/R12a）。
	row.EnsureSyncID()
	return db.Ctx(ctx).Create(row).Error
}

func (r *reviewRepo) Update(ctx context.Context, row *review_entity.Review) error {
	row.Updatetime = time.Now().UnixMilli()
	return r.updateRow(ctx, row, false)
}

func (r *reviewRepo) UpdateFromSync(ctx context.Context, row *review_entity.Review) error {
	if row.Updatetime == 0 {
		row.Updatetime = time.Now().UnixMilli()
	}
	return r.updateRow(ctx, row, true)
}

func (r *reviewRepo) updateRow(ctx context.Context, row *review_entity.Review, writeCreatetime bool) error {
	row.EnsureSyncID()
	fields := map[string]any{
		"project_id":                  row.ProjectID,
		"title":                       row.Title,
		"description":                 row.Description,
		"source_branch":               row.SourceBranch,
		"base_branch":                 row.BaseBranch,
		"origin_kind":                 row.OriginKind,
		"origin_agent_id":             row.OriginAgentID,
		"origin_agent_sync_id":        row.OriginAgentSyncID,
		"origin_conversation":         row.OriginConversation,
		"origin_title":                row.OriginTitle,
		"origin_device_fingerprint":   row.OriginDeviceFingerprint,
		"reviewer_kind":               row.ReviewerKind,
		"reviewer_agent_id":           row.ReviewerAgentID,
		"reviewer_agent_sync_id":      row.ReviewerAgentSyncID,
		"reviewer_conversation":       row.ReviewerConversation,
		"reviewer_device_fingerprint": row.ReviewerDeviceFingerprint,
		"host_kind":                   row.HostKind,
		"host_device_fingerprint":     row.HostDeviceFingerprint,
		"host_path":                   row.HostPath,
		"issue_id":                    row.IssueID,
		"issue_sync_id":               row.IssueSyncID,
		"review_status":               row.ReviewStatus,
		"round":                       row.Round,
		"head_sha":                    row.HeadSHA,
		"approved_head":               row.ApprovedHead,
		"merged_sha":                  row.MergedSHA,
		"merge_method":                row.MergeMethod,
		"upstream_state":              row.UpstreamState,
		"upstream_error":              row.UpstreamError,
		"human_verdict_round":         row.HumanVerdictRound,
		"sync_id":                     row.SyncID,
		"updatetime":                  row.Updatetime,
	}
	if writeCreatetime && row.Createtime > 0 {
		fields["createtime"] = row.Createtime
	}
	return db.Ctx(ctx).Model(&review_entity.Review{}).
		Where("id = ? AND status = ?", row.ID, consts.ACTIVE).
		Updates(fields).Error
}

func (r *reviewRepo) Find(ctx context.Context, id int64) (*review_entity.Review, error) {
	out := &review_entity.Review{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewRepo) FindBySyncID(ctx context.Context, syncID string) (*review_entity.Review, error) {
	if syncID == "" {
		return nil, nil
	}
	out := &review_entity.Review{}
	err := db.Ctx(ctx).
		Where("sync_id = ? AND sync_id != '' AND status = ?", syncID, consts.ACTIVE).
		First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewRepo) List(ctx context.Context, filter ListFilter) ([]*review_entity.Review, error) {
	var rows []*review_entity.Review
	err := r.scoped(ctx, filter).Order("updatetime DESC, id DESC").Find(&rows).Error
	return rows, err
}

// scoped 把 ListFilter 译成 WHERE；List 与 StatusCounts 共用它，页签计数与列表
// 必须出自同一套条件。
func (r *reviewRepo) scoped(ctx context.Context, filter ListFilter) *gorm.DB {
	q := db.Ctx(ctx).Model(&review_entity.Review{}).Where("status = ?", consts.ACTIVE)
	if len(filter.ProjectIDs) > 0 {
		q = q.Where("project_id IN ?", filter.ProjectIDs)
	} else if filter.ProjectID > 0 {
		q = q.Where("project_id = ?", filter.ProjectID)
	}
	if len(filter.Statuses) > 0 {
		q = q.Where("review_status IN ?", filter.Statuses)
	}
	return q
}

func (r *reviewRepo) StatusCounts(ctx context.Context, filter ListFilter) (map[string]int64, error) {
	type agg struct {
		ReviewStatus string `gorm:"column:review_status"`
		Cnt          int64  `gorm:"column:cnt"`
	}
	var rows []agg
	if err := r.scoped(ctx, filter).Select("review_status, count(*) as cnt").
		Group("review_status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]int64, 5)
	for _, row := range rows {
		out[row.ReviewStatus] = row.Cnt
	}
	return out, nil
}

func (r *reviewRepo) ListByIssues(ctx context.Context, issueIDs []int64) ([]*review_entity.Review, error) {
	if len(issueIDs) == 0 {
		return nil, nil
	}
	sub := db.Ctx(ctx).Table("issues").Select("sync_id").
		Where("id IN ? AND sync_id != ''", issueIDs)
	var rows []*review_entity.Review
	err := db.Ctx(ctx).Model(&review_entity.Review{}).
		Where("status = ? AND (issue_id IN ? OR (issue_id = 0 AND issue_sync_id != '' AND issue_sync_id IN (?)))",
			consts.ACTIVE, issueIDs, sub).
		Order("updatetime DESC, id DESC").Find(&rows).Error
	return rows, err
}

func (r *reviewRepo) ResolveAgentIDs(ctx context.Context, syncIDs []string) (map[string]int64, error) {
	seen := make(map[string]struct{}, len(syncIDs))
	unique := make([]string, 0, len(syncIDs))
	for _, s := range syncIDs {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		unique = append(unique, s)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	type pair struct {
		ID     int64  `gorm:"column:id"`
		SyncID string `gorm:"column:sync_id"`
	}
	var rows []pair
	if err := db.Ctx(ctx).Table("agents").
		Select("id, sync_id").
		Where("status = ? AND sync_id IN ? AND sync_id != ''", consts.ACTIVE, unique).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.SyncID] = row.ID
	}
	return out, nil
}

func (r *reviewRepo) ListByOriginConversation(ctx context.Context, conversation string) ([]*review_entity.Review, error) {
	if conversation == "" {
		return nil, nil
	}
	var rows []*review_entity.Review
	err := db.Ctx(ctx).Model(&review_entity.Review{}).
		Where("status = ? AND origin_conversation = ?", consts.ACTIVE, conversation).
		Order("id DESC").Find(&rows).Error
	return rows, err
}

func (r *reviewRepo) ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Review, error) {
	var rows []*review_entity.Review
	err := db.Ctx(ctx).Model(&review_entity.Review{}).
		Where("project_id = ? AND sync_deleted_at = 0", projectID).Find(&rows).Error
	return rows, err
}

// Delete 软删一篇审阅与它的三类子行。子行各自的墓碑由同步层按它们自己的同步标识
// 入队（adapter.children），所以这里只改本机的可见性，不删行。
func (r *reviewRepo) Delete(ctx context.Context, id int64) error {
	now := time.Now().UnixMilli()
	if err := softDeleteRows(db.Ctx(ctx).Model(&review_entity.Review{}).Where("id = ?", id), now); err != nil {
		return err
	}
	for _, model := range []any{
		&review_entity.Activity{}, &review_entity.Thread{}, &review_entity.Comment{},
	} {
		if err := softDeleteRows(db.Ctx(ctx).Model(model).Where("review_id = ?", id), now); err != nil {
			return err
		}
	}
	return nil
}

// DeleteByProject 是删项目时的级联：四条语句，子表按 review_id 的子查询一次改完
// （逐篇审阅各改一遍就是 N+1）。
func (r *reviewRepo) DeleteByProject(ctx context.Context, projectID int64) error {
	now := time.Now().UnixMilli()
	if err := softDeleteRows(
		db.Ctx(ctx).Model(&review_entity.Review{}).Where("project_id = ?", projectID), now); err != nil {
		return err
	}
	for _, model := range []any{
		&review_entity.Activity{}, &review_entity.Thread{}, &review_entity.Comment{},
	} {
		sub := db.Ctx(ctx).Model(&review_entity.Review{}).Select("id").Where("project_id = ?", projectID)
		if err := softDeleteRows(db.Ctx(ctx).Model(model).Where("review_id IN (?)", sub), now); err != nil {
			return err
		}
	}
	return nil
}

func (r *reviewRepo) ClearIssueLink(ctx context.Context, issueID int64, issueSyncID string) ([]*review_entity.Review, error) {
	if issueID == 0 && issueSyncID == "" {
		// 两个键都空：不发一条没有 WHERE 的 UPDATE，那会把全部审阅的关联清掉。
		return nil, nil
	}
	scope := func() *gorm.DB {
		q := db.Ctx(ctx).Model(&review_entity.Review{}).Where("status = ?", consts.ACTIVE)
		// 空串不能参与比较：`issue_sync_id = ''` 会把「本来就没有关联」的行也算进来。
		switch {
		case issueSyncID != "" && issueID != 0:
			return q.Where("issue_sync_id = ? OR issue_id = ?", issueSyncID, issueID)
		case issueSyncID != "":
			return q.Where("issue_sync_id = ?", issueSyncID)
		default:
			return q.Where("issue_id = ?", issueID)
		}
	}
	var affected []*review_entity.Review
	if err := scope().Select("id, sync_id, sync_version").Find(&affected).Error; err != nil {
		return nil, err
	}
	if len(affected) == 0 {
		return nil, nil
	}
	if err := scope().Updates(map[string]any{
		"issue_id":      int64(0),
		"issue_sync_id": "",
		"updatetime":    time.Now().UnixMilli(),
	}).Error; err != nil {
		return nil, err
	}
	return affected, nil
}
