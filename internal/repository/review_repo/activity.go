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

//go:generate mockgen -source activity.go -destination mock_review_repo/mock_activity.go

// ReviewActivityRepo 审阅动态仓储接口。动态**仅追加**：本地没有改一条动态的入口，
// 唯一能覆盖同一行的地方是同步落地（UpsertFromSync）——对端可能先记下合并结果、
// 本机再收到同一版。
type ReviewActivityRepo interface {
	Append(ctx context.Context, a *review_entity.Activity) error
	Find(ctx context.Context, id int64) (*review_entity.Activity, error)
	FindBySyncID(ctx context.Context, syncID string) (*review_entity.Activity, error)
	// ListByReview 概览里的时间线，按发生时间与主键稳定升序。
	ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Activity, error)
	// ListRoundsByReviews 批量取一组审阅的全部轮次快照动态（created / pushed），
	// 按 review_id、round、at、id 升序，用于列表/详情组装而无 N+1 查询。
	ListRoundsByReviews(ctx context.Context, reviewIDs []int64) ([]*review_entity.Activity, error)
	// UpsertFromSync 只给同步适配器用：按同步标识落一条外来动态。
	UpsertFromSync(ctx context.Context, a *review_entity.Activity) error
	Delete(ctx context.Context, id int64) error
	// ListUntombstonedByReview / ListUntombstonedByProject 删审阅 / 删项目时它们的
	// 墓碑凭各自的同步标识一并上行（R6）；含本机已软删、墓碑未送达的行。
	ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Activity, error)
	ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Activity, error)
}

var defaultReviewActivity ReviewActivityRepo

func ReviewActivity() ReviewActivityRepo             { return defaultReviewActivity }
func RegisterReviewActivity(impl ReviewActivityRepo) { defaultReviewActivity = impl }
func NewReviewActivity() ReviewActivityRepo          { return &reviewActivityRepo{} }

type reviewActivityRepo struct{}

func (r *reviewActivityRepo) Append(ctx context.Context, a *review_entity.Activity) error {
	now := time.Now().UnixMilli()
	if a.At == 0 {
		a.At = now
	}
	a.Createtime = now
	a.Updatetime = now
	if a.Status == 0 {
		a.Status = consts.ACTIVE
	}
	a.EnsureSyncID()
	return db.Ctx(ctx).Create(a).Error
}

func (r *reviewActivityRepo) Find(ctx context.Context, id int64) (*review_entity.Activity, error) {
	out := &review_entity.Activity{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewActivityRepo) FindBySyncID(ctx context.Context, syncID string) (*review_entity.Activity, error) {
	if syncID == "" {
		return nil, nil
	}
	out := &review_entity.Activity{}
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

func (r *reviewActivityRepo) ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Activity, error) {
	var rows []*review_entity.Activity
	err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Where("review_id = ? AND status = ?", reviewID, consts.ACTIVE).
		Order("at ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (r *reviewActivityRepo) ListRoundsByReviews(ctx context.Context, reviewIDs []int64) ([]*review_entity.Activity, error) {
	if len(reviewIDs) == 0 {
		return nil, nil
	}
	var rows []*review_entity.Activity
	err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Where("status = ? AND kind IN ? AND review_id IN ?",
			consts.ACTIVE, []string{sharedreview.ActivityCreated, sharedreview.ActivityPushed}, reviewIDs).
		Order("review_id ASC, round ASC, at ASC, id ASC").Find(&rows).Error
	return rows, err
}

// UpsertFromSync 见接口注释。查找按同步标识、不看可见性：同一版本重放时那一行可能
// 已经落过，再插一条就让概览里出现两条一模一样的动态。
func (r *reviewActivityRepo) UpsertFromSync(ctx context.Context, a *review_entity.Activity) error {
	existing := &review_entity.Activity{}
	err := db.Ctx(ctx).Where("sync_id = ? AND sync_id != ''", a.SyncID).First(existing).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		a.ID = 0
		return r.Append(ctx, a)
	case err != nil:
		return err
	}
	a.ID = existing.ID
	a.Updatetime = time.Now().UnixMilli()
	return db.Ctx(ctx).Model(&review_entity.Activity{}).Where("id = ?", a.ID).
		Updates(map[string]any{
			"review_id":            a.ReviewID,
			"kind":                 a.Kind,
			"actor_kind":           a.ActorKind,
			"actor_agent_id":       a.ActorAgentID,
			"actor_agent_sync_id":  a.ActorAgentSyncID,
			"at":                   a.At,
			"round":                a.Round,
			"note":                 a.Note,
			"attachments_json":     a.AttachmentsJSON,
			"checklist_json":       a.ChecklistJSON,
			"head_sha":             a.HeadSHA,
			"base_sha":             a.BaseSHA,
			"commits_json":         a.CommitsJSON,
			"verdict":              a.Verdict,
			"comment_count":        a.CommentCount,
			"thread_sync_ids_json": a.ThreadSyncIDsJSON,
			"summary":              a.Summary,
			"fix_agent_id":         a.FixAgentID,
			"fix_agent_sync_id":    a.FixAgentSyncID,
			"to_agent_id":          a.ToAgentID,
			"to_agent_sync_id":     a.ToAgentSyncID,
			"merge_method":         a.MergeMethod,
			"merged_sha":           a.MergedSHA,
			"ok":                   a.OK,
			"reason":               a.Reason,
			"sync_id":              a.SyncID,
			"updatetime":           a.Updatetime,
		}).Error
}

func (r *reviewActivityRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&review_entity.Activity{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func (r *reviewActivityRepo) ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Activity, error) {
	var rows []*review_entity.Activity
	err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Where("review_id = ? AND sync_deleted_at = 0", reviewID).Find(&rows).Error
	return rows, err
}

func (r *reviewActivityRepo) ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Activity, error) {
	var rows []*review_entity.Activity
	err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Where("review_id IN (?)", db.Ctx(ctx).Model(&review_entity.Review{}).
			Select("id").Where("project_id = ?", projectID)).
		Where("sync_deleted_at = 0").Find(&rows).Error
	return rows, err
}
