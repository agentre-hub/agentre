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

//go:generate mockgen -source comment.go -destination mock_review_repo/mock_comment.go

// ReviewCommentRepo 评论仓储接口。对话串首条草稿评论可编辑正文/附件，概览普通评论
// （thread_id = 0）在消息排队投递后可更新投递回链。
type ReviewCommentRepo interface {
	Create(ctx context.Context, c *review_entity.Comment) error
	// CreateFromSync 同步落地专用：保留载荷带来的 createtime，不以本机时钟覆盖。
	CreateFromSync(ctx context.Context, c *review_entity.Comment) error
	Update(ctx context.Context, c *review_entity.Comment) error
	// UpdateFromSync 同步落地专用：按载荷更新评论内容与投递回链。
	UpdateFromSync(ctx context.Context, c *review_entity.Comment) error
	// UpdateBody 编辑草稿对话串首条评论的正文，并推进本地 updatetime 供上行推送。
	UpdateBody(ctx context.Context, id int64, body string) error
	// UpdateDelivery 回填消息投递后的会话与队列标识。
	UpdateDelivery(ctx context.Context, id int64, conversation, queueID string) error
	Find(ctx context.Context, id int64) (*review_entity.Comment, error)
	FindBySyncID(ctx context.Context, syncID string) (*review_entity.Comment, error)
	// ListByReview 一篇审阅的全部评论（含对话串评论与概览普通评论），按写入时间与主键升序。
	ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error)
	// ListPlainByReview 一篇审阅的概览普通评论（thread_id = 0），按写入时间与主键升序。
	ListPlainByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error)
	// ListByThread 一条对话串下的全部评论，按写入时间与主键升序。
	ListByThread(ctx context.Context, threadID int64) ([]*review_entity.Comment, error)
	Delete(ctx context.Context, id int64) error
	DeleteByReview(ctx context.Context, reviewID int64) error
	// DeleteByThread 删一条对话串时它的评论一起软删。
	DeleteByThread(ctx context.Context, threadID int64) error
	// ListUntombstonedByReview / ListUntombstonedByProject / ListUntombstonedByThread
	// 见 activity 的同名方法：含本机已软删、墓碑尚未送达的行。
	ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error)
	ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Comment, error)
	ListUntombstonedByThread(ctx context.Context, threadID int64) ([]*review_entity.Comment, error)
}

var defaultReviewComment ReviewCommentRepo

func ReviewComment() ReviewCommentRepo             { return defaultReviewComment }
func RegisterReviewComment(impl ReviewCommentRepo) { defaultReviewComment = impl }
func NewReviewComment() ReviewCommentRepo          { return &reviewCommentRepo{} }

type reviewCommentRepo struct{}

func (r *reviewCommentRepo) Create(ctx context.Context, c *review_entity.Comment) error {
	now := time.Now().UnixMilli()
	if c.Createtime == 0 {
		c.Createtime = now
	}
	c.Updatetime = now
	return r.insert(ctx, c)
}

func (r *reviewCommentRepo) CreateFromSync(ctx context.Context, c *review_entity.Comment) error {
	now := time.Now().UnixMilli()
	if c.Createtime == 0 {
		c.Createtime = now
	}
	if c.Updatetime == 0 {
		c.Updatetime = c.Createtime
	}
	return r.insert(ctx, c)
}

func (r *reviewCommentRepo) insert(ctx context.Context, c *review_entity.Comment) error {
	if c.Status == 0 {
		c.Status = consts.ACTIVE
	}
	c.EnsureSyncID()
	return db.Ctx(ctx).Create(c).Error
}

func (r *reviewCommentRepo) Update(ctx context.Context, c *review_entity.Comment) error {
	c.Updatetime = time.Now().UnixMilli()
	return r.updateRow(ctx, c, false)
}

func (r *reviewCommentRepo) UpdateFromSync(ctx context.Context, c *review_entity.Comment) error {
	if c.Updatetime == 0 {
		c.Updatetime = time.Now().UnixMilli()
	}
	return r.updateRow(ctx, c, true)
}

func (r *reviewCommentRepo) updateRow(ctx context.Context, c *review_entity.Comment, writeCreatetime bool) error {
	c.EnsureSyncID()
	fields := map[string]any{
		"review_id":              c.ReviewID,
		"thread_id":              c.ThreadID,
		"actor_kind":             c.ActorKind,
		"actor_agent_id":         c.ActorAgentID,
		"actor_agent_sync_id":    c.ActorAgentSyncID,
		"body":                   c.Body,
		"attachments_json":       c.AttachmentsJSON,
		"to_agents_json":         c.ToAgentsJSON,
		"delivered_conversation": c.DeliveredConversation,
		"delivered_queue_id":     c.DeliveredQueueID,
		"sync_id":                c.SyncID,
		"updatetime":             c.Updatetime,
	}
	if writeCreatetime && c.Createtime > 0 {
		fields["createtime"] = c.Createtime
	}
	return db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("id = ? AND status = ?", c.ID, consts.ACTIVE).
		Updates(fields).Error
}

func (r *reviewCommentRepo) UpdateBody(ctx context.Context, id int64, body string) error {
	return db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("id = ? AND status = ?", id, consts.ACTIVE).
		Updates(map[string]any{
			"body":       body,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func (r *reviewCommentRepo) UpdateDelivery(ctx context.Context, id int64, conversation, queueID string) error {
	return db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("id = ? AND status = ?", id, consts.ACTIVE).
		Updates(map[string]any{
			"delivered_conversation": conversation,
			"delivered_queue_id":     queueID,
			"updatetime":             time.Now().UnixMilli(),
		}).Error
}

func (r *reviewCommentRepo) Find(ctx context.Context, id int64) (*review_entity.Comment, error) {
	out := &review_entity.Comment{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *reviewCommentRepo) FindBySyncID(ctx context.Context, syncID string) (*review_entity.Comment, error) {
	if syncID == "" {
		return nil, nil
	}
	out := &review_entity.Comment{}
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

func (r *reviewCommentRepo) ListByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("review_id = ? AND status = ?", reviewID, consts.ACTIVE).
		Order("createtime ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (r *reviewCommentRepo) ListPlainByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("review_id = ? AND thread_id = 0 AND status = ?", reviewID, consts.ACTIVE).
		Order("createtime ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (r *reviewCommentRepo) ListByThread(ctx context.Context, threadID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("thread_id = ? AND status = ?", threadID, consts.ACTIVE).
		Order("createtime ASC, id ASC").Find(&rows).Error
	return rows, err
}

func (r *reviewCommentRepo) Delete(ctx context.Context, id int64) error {
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Comment{}).Where("id = ?", id),
		time.Now().UnixMilli())
}

func (r *reviewCommentRepo) DeleteByReview(ctx context.Context, reviewID int64) error {
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Comment{}).Where("review_id = ?", reviewID),
		time.Now().UnixMilli())
}

func (r *reviewCommentRepo) DeleteByThread(ctx context.Context, threadID int64) error {
	return softDeleteRows(db.Ctx(ctx).Model(&review_entity.Comment{}).Where("thread_id = ?", threadID),
		time.Now().UnixMilli())
}

func (r *reviewCommentRepo) ListUntombstonedByReview(ctx context.Context, reviewID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("review_id = ? AND sync_deleted_at = 0", reviewID).Find(&rows).Error
	return rows, err
}

func (r *reviewCommentRepo) ListUntombstonedByProject(ctx context.Context, projectID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("review_id IN (?)", db.Ctx(ctx).Model(&review_entity.Review{}).
			Select("id").Where("project_id = ?", projectID)).
		Where("sync_deleted_at = 0").Find(&rows).Error
	return rows, err
}

func (r *reviewCommentRepo) ListUntombstonedByThread(ctx context.Context, threadID int64) ([]*review_entity.Comment, error) {
	var rows []*review_entity.Comment
	err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Where("thread_id = ? AND sync_deleted_at = 0", threadID).Find(&rows).Error
	return rows, err
}
