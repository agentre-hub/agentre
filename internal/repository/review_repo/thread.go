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

//go:generate mockgen -source thread.go -destination mock_review_repo/mock_thread.go

// ReviewThreadRepo 对话串仓储接口。
type ReviewThreadRepo interface {
	Create(ctx context.Context, t *review_entity.Thread) error
	// CreateFromSync 同步落地专用：保留载荷的 createtime / updatetime。
	CreateFromSync(ctx context.Context, t *review_entity.Thread) error
	Update(ctx context.Context, t *review_entity.Thread) error
	// UpdateFromSync 同步落地专用：按载荷的 createtime / updatetime 落库。
	UpdateFromSync(ctx context.Context, t *review_entity.Thread) error
	Find(ctx context.Context, id int64) (*review_entity.Thread, error)
	FindBySyncID(ctx context.Context, syncID string) (*review_entity.Thread, error)
	// ListByReview 详情页的对话串，按文件与行号排列。
	ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error)
	// ListDrafts 本机新写、还没随提交意见发布的对话串；reviewID = 0 表示全部审阅
	// （列表页与提交表单的「N 条未提交的评论」）。
	ListDrafts(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error)
	// UnresolvedCounts 一组审阅的未解决、已发布对话串数：一次聚合，列表页每行一个
	// 计数逐篇查就是 N+1。已解决与草稿都不算。
	UnresolvedCounts(ctx context.Context, reviewIDs []int64) (map[int64]int64, error)
	// Delete 软删一条对话串，连同它的评论。
	Delete(ctx context.Context, id int64) error
	// DeleteByReview 软删一篇审阅的全部对话串与评论。
	DeleteByReview(ctx context.Context, reviewID int64) error
	// ListUntombstonedByReview / ListUntombstonedByProject 见 activity 的同名方法：
	// 含本机已软删、墓碑尚未送达的行。
	ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error)
	ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Thread, error)
}

var defaultReviewThread ReviewThreadRepo

func ReviewThread() ReviewThreadRepo             { return defaultReviewThread }
func RegisterReviewThread(impl ReviewThreadRepo) { defaultReviewThread = impl }
func NewReviewThread() ReviewThreadRepo          { return &reviewThreadRepo{} }

type reviewThreadRepo struct{}

func (r *reviewThreadRepo) Create(ctx context.Context, t *review_entity.Thread) error {
	now := time.Now().UnixMilli()
	if t.Createtime == 0 {
		t.Createtime = now
	}
	t.Updatetime = now
	return r.insert(ctx, t)
}

func (r *reviewThreadRepo) CreateFromSync(ctx context.Context, t *review_entity.Thread) error {
	now := time.Now().UnixMilli()
	if t.Createtime == 0 {
		t.Createtime = now
	}
	if t.Updatetime == 0 {
		t.Updatetime = t.Createtime
	}
	return r.insert(ctx, t)
}

func (r *reviewThreadRepo) insert(ctx context.Context, t *review_entity.Thread) error {
	if t.Status == 0 {
		t.Status = consts.ACTIVE
	}
	t.EnsureSyncID()
	return db.Ctx(ctx).Create(t).Error
}

func (r *reviewThreadRepo) Update(ctx context.Context, t *review_entity.Thread) error {
	t.Updatetime = time.Now().UnixMilli()
	return r.updateRow(ctx, t, false)
}

func (r *reviewThreadRepo) UpdateFromSync(ctx context.Context, t *review_entity.Thread) error {
	if t.Updatetime == 0 {
		t.Updatetime = time.Now().UnixMilli()
	}
	return r.updateRow(ctx, t, true)
}

func (r *reviewThreadRepo) updateRow(ctx context.Context, t *review_entity.Thread, writeCreatetime bool) error {
	t.EnsureSyncID()
	fields := map[string]any{
		"review_id":  t.ReviewID,
		"round":      t.Round,
		"path":       t.Path,
		"side":       t.Side,
		"start_line": t.StartLine,
		"end_line":   t.EndLine,
		"snippet":    t.Snippet,
		"resolved":   t.Resolved,
		"draft":      t.Draft,
		"sync_id":    t.SyncID,
		"updatetime": t.Updatetime,
	}
	if writeCreatetime && t.Createtime > 0 {
		fields["createtime"] = t.Createtime
	}
	return db.Ctx(ctx).Model(&review_entity.Thread{}).
		Where("id = ? AND status = ?", t.ID, consts.ACTIVE).
		Updates(fields).Error
}

func (r *reviewThreadRepo) Find(ctx context.Context, id int64) (*review_entity.Thread, error) {
	out := &review_entity.Thread{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewThreadRepo) FindBySyncID(ctx context.Context, syncID string) (*review_entity.Thread, error) {
	if syncID == "" {
		return nil, nil
	}
	out := &review_entity.Thread{}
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

// threadOrder 是对话串两个列表的排序：详情页按文件与行号，草稿清单也一样——
// 用户找的是「那条写在哪个文件哪一行」。
const threadOrder = "path ASC, start_line ASC, id ASC"

func (r *reviewThreadRepo) ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error) {
	var rows []*review_entity.Thread
	err := db.Ctx(ctx).Model(&review_entity.Thread{}).
		Where("review_id = ? AND status = ?", reviewID, consts.ACTIVE).
		Order(threadOrder).Find(&rows).Error
	return rows, err
}

func (r *reviewThreadRepo) ListDrafts(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error) {
	q := db.Ctx(ctx).Model(&review_entity.Thread{}).Where("status = ?", consts.ACTIVE)
	if reviewID > 0 {
		q = q.Where("review_id = ?", reviewID)
	}
	var rows []*review_entity.Thread
	err := q.Where("draft = ?", true).Order(threadOrder).Find(&rows).Error
	return rows, err
}

func (r *reviewThreadRepo) UnresolvedCounts(ctx context.Context, reviewIDs []int64) (map[int64]int64, error) {
	if len(reviewIDs) == 0 {
		return nil, nil
	}
	type agg struct {
		ReviewID int64 `gorm:"column:review_id"`
		Cnt      int64 `gorm:"column:cnt"`
	}
	var rows []agg
	if err := db.Ctx(ctx).Model(&review_entity.Thread{}).
		Select("review_id, count(*) as cnt").
		Where("status = ? AND draft = ? AND resolved = ?", consts.ACTIVE, false, false).
		Where("review_id IN ?", reviewIDs).
		Group("review_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.ReviewID] = row.Cnt
	}
	return out, nil
}

func (r *reviewThreadRepo) Delete(ctx context.Context, id int64) error {
	now := time.Now().UnixMilli()
	if err := softDeleteRows(db.Ctx(ctx).Model(&review_entity.Thread{}).Where("id = ?", id), now); err != nil {
		return err
	}
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Comment{}).Where("thread_id = ?", id), now)
}

func (r *reviewThreadRepo) DeleteByReview(ctx context.Context, reviewID int64) error {
	now := time.Now().UnixMilli()
	if err := softDeleteRows(db.Ctx(ctx).Model(&review_entity.Thread{}).Where("review_id = ?", reviewID), now); err != nil {
		return err
	}
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Comment{}).Where("review_id = ?", reviewID), now)
}

func (r *reviewThreadRepo) ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Thread, error) {
	var rows []*review_entity.Thread
	err := db.Ctx(ctx).Model(&review_entity.Thread{}).
		Where("review_id = ? AND sync_deleted_at = 0", reviewID).Find(&rows).Error
	return rows, err
}

func (r *reviewThreadRepo) ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Thread, error) {
	var rows []*review_entity.Thread
	err := db.Ctx(ctx).Model(&review_entity.Thread{}).
		Where("review_id IN (?)", db.Ctx(ctx).Model(&review_entity.Review{}).
			Select("id").Where("project_id = ?", projectID)).
		Where("sync_deleted_at = 0").Find(&rows).Error
	return rows, err
}

// softDeleteRows 把一批行置成本机不可见（跨机墓碑由推送成功后写回）。
func softDeleteRows(query *gorm.DB, now int64) error {
	return query.Updates(map[string]any{
		"status":     consts.DELETE,
		"updatetime": now,
	}).Error
}
