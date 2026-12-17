package review_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
)

//go:generate mockgen -source mark.go -destination mock_review_repo/mock_mark.go

// ReviewMarkRepo 完成清单标记仓储接口。
type ReviewMarkRepo interface {
	Create(ctx context.Context, m *review_entity.Mark) error
	// CreateFromSync 同步落地专用：保留载荷的 createtime / updatetime。
	CreateFromSync(ctx context.Context, m *review_entity.Mark) error
	Update(ctx context.Context, m *review_entity.Mark) error
	// UpdateFromSync 同步落地专用：按载荷的 createtime / updatetime 落库。
	UpdateFromSync(ctx context.Context, m *review_entity.Mark) error
	Find(ctx context.Context, id int64) (*review_entity.Mark, error)
	FindBySyncID(ctx context.Context, syncID string) (*review_entity.Mark, error)
	// FindByKey 按自然键 (review, round, item, actor, draft) 查本机存活行。
	FindByKey(ctx context.Context, reviewID int64, round int, itemID, actorKind, actorAgentSyncID string, draft bool) (*review_entity.Mark, error)
	// ListByReview 一篇审阅的全部标记，按创建时间与主键稳定升序。
	ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Mark, error)
	// ListByRound 某一轮的全部标记，按创建时间与主键稳定升序。
	ListByRound(ctx context.Context, reviewID int64, round int) ([]*review_entity.Mark, error)
	// ListByReviews 批量取一组审阅的全部标记（无 N+1）。
	ListByReviews(ctx context.Context, reviewIDs []int64) ([]*review_entity.Mark, error)
	Delete(ctx context.Context, id int64) error
	DeleteByReview(ctx context.Context, reviewID int64) error
	ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Mark, error)
	ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Mark, error)
}

var defaultReviewMark ReviewMarkRepo

func ReviewMark() ReviewMarkRepo             { return defaultReviewMark }
func RegisterReviewMark(impl ReviewMarkRepo) { defaultReviewMark = impl }
func NewReviewMark() ReviewMarkRepo          { return &reviewMarkRepo{} }

type reviewMarkRepo struct{}

func (r *reviewMarkRepo) Create(ctx context.Context, m *review_entity.Mark) error {
	now := time.Now().UnixMilli()
	if m.Createtime == 0 {
		m.Createtime = now
	}
	m.Updatetime = now
	return r.insert(ctx, m)
}

func (r *reviewMarkRepo) CreateFromSync(ctx context.Context, m *review_entity.Mark) error {
	now := time.Now().UnixMilli()
	if m.Createtime == 0 {
		m.Createtime = now
	}
	if m.Updatetime == 0 {
		m.Updatetime = m.Createtime
	}
	return r.insert(ctx, m)
}

func (r *reviewMarkRepo) insert(ctx context.Context, m *review_entity.Mark) error {
	if m.Status == 0 {
		m.Status = consts.ACTIVE
	}
	m.EnsureSyncID()
	return db.Ctx(ctx).Create(m).Error
}

func (r *reviewMarkRepo) Update(ctx context.Context, m *review_entity.Mark) error {
	m.Updatetime = time.Now().UnixMilli()
	return r.updateRow(ctx, m, false)
}

func (r *reviewMarkRepo) UpdateFromSync(ctx context.Context, m *review_entity.Mark) error {
	if m.Updatetime == 0 {
		m.Updatetime = time.Now().UnixMilli()
	}
	return r.updateRow(ctx, m, true)
}

func (r *reviewMarkRepo) updateRow(ctx context.Context, m *review_entity.Mark, writeCreatetime bool) error {
	m.EnsureSyncID()
	fields := map[string]any{
		"review_id":           m.ReviewID,
		"round":               m.Round,
		"item_id":             m.ItemID,
		"actor_kind":          m.ActorKind,
		"actor_agent_id":      m.ActorAgentID,
		"actor_agent_sync_id": m.ActorAgentSyncID,
		"mark":                m.Mark,
		"draft":               m.Draft,
		"sync_id":             m.SyncID,
		"updatetime":          m.Updatetime,
	}
	if writeCreatetime && m.Createtime > 0 {
		fields["createtime"] = m.Createtime
	}
	return db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("id = ? AND status = ?", m.ID, consts.ACTIVE).
		Updates(fields).Error
}

func (r *reviewMarkRepo) Find(ctx context.Context, id int64) (*review_entity.Mark, error) {
	out := &review_entity.Mark{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewMarkRepo) FindBySyncID(ctx context.Context, syncID string) (*review_entity.Mark, error) {
	if syncID == "" {
		return nil, nil
	}
	out := &review_entity.Mark{}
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

func (r *reviewMarkRepo) FindByKey(ctx context.Context, reviewID int64, round int, itemID, actorKind, actorAgentSyncID string, draft bool) (*review_entity.Mark, error) {
	out := &review_entity.Mark{}
	err := db.Ctx(ctx).
		Where("review_id = ? AND round = ? AND item_id = ? AND actor_kind = ? AND actor_agent_sync_id = ? AND draft = ? AND status = ?",
			reviewID, round, itemID, actorKind, actorAgentSyncID, draft, consts.ACTIVE).
		First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

const markOrder = "createtime ASC, id ASC"

func (r *reviewMarkRepo) ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Mark, error) {
	var rows []*review_entity.Mark
	err := db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("review_id = ? AND status = ?", reviewID, consts.ACTIVE).
		Order(markOrder).Find(&rows).Error
	return rows, err
}

func (r *reviewMarkRepo) ListByRound(ctx context.Context, reviewID int64, round int) ([]*review_entity.Mark, error) {
	var rows []*review_entity.Mark
	err := db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("review_id = ? AND round = ? AND status = ?", reviewID, round, consts.ACTIVE).
		Order(markOrder).Find(&rows).Error
	return rows, err
}

func (r *reviewMarkRepo) ListByReviews(ctx context.Context, reviewIDs []int64) ([]*review_entity.Mark, error) {
	if len(reviewIDs) == 0 {
		return nil, nil
	}
	var rows []*review_entity.Mark
	err := db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("review_id IN ? AND status = ?", reviewIDs, consts.ACTIVE).
		Order("review_id ASC, createtime ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (r *reviewMarkRepo) Delete(ctx context.Context, id int64) error {
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Mark{}).Where("id = ?", id),
		time.Now().UnixMilli())
}

func (r *reviewMarkRepo) DeleteByReview(ctx context.Context, reviewID int64) error {
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Mark{}).Where("review_id = ?", reviewID),
		time.Now().UnixMilli())
}

func (r *reviewMarkRepo) ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Mark, error) {
	var rows []*review_entity.Mark
	err := db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("review_id = ? AND sync_deleted_at = 0", reviewID).Find(&rows).Error
	return rows, err
}

func (r *reviewMarkRepo) ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Mark, error) {
	var rows []*review_entity.Mark
	err := db.Ctx(ctx).Model(&review_entity.Mark{}).
		Where("review_id IN (?)", db.Ctx(ctx).Model(&review_entity.Review{}).
			Select("id").Where("project_id = ?", projectID)).
		Where("sync_deleted_at = 0").Find(&rows).Error
	return rows, err
}
