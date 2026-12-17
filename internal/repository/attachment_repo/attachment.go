// Package attachment_repo 提供审阅附件本地缓存与上传状态表（review_attachments）的持久化访问。
//
// review_attachments 是纯本机状态表、不同步到服务端；每条记录以内容 sha256 唯一标识，
// 记录本机文件大小、MIME、后台上传状态与退避时间，以及最近一次被存活审阅引用的时刻。
package attachment_repo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
)

//go:generate mockgen -source attachment.go -destination mock_attachment_repo/mock_attachment.go

// 附件后台上传状态枚举（落库在 review_attachments.state）。
const (
	StateLocal     = "local"     // 已落盘，尚未排入上传（或仅本地未引用/未登录）
	StatePending   = "pending"   // 等待后台上传（或退避后重试）
	StateUploading = "uploading" // 正在上传中（清理任务必须跳过；重启时复位为 pending）
	StateUploaded  = "uploaded"  // 已确认存在于服务端（上传成功或从服务端下载入缓存）
	StateQuota     = "quota"     // 服务端返回 507 配额不足：暂停重试直至手动重试、新登录或次日
	StateTooLarge  = "too_large" // 服务端返回 413 超过上限：永不重试
)

// Attachment 对应 migrations/202612170101_reviews.go 建的 review_attachments 表。
type Attachment struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	SHA256           string `gorm:"column:sha256;uniqueIndex;not null"`
	Size             int64  `gorm:"column:size;not null;default:0"`
	MIME             string `gorm:"column:mime;not null;default:''"`
	State            string `gorm:"column:state;not null;default:'local'"`
	UploadError      string `gorm:"column:upload_error;not null;default:''"`
	Attempts         int    `gorm:"column:attempts;not null;default:0"`
	NextRetryAt      int64  `gorm:"column:next_retry_at;not null;default:0"`
	LastReferencedAt int64  `gorm:"column:last_referenced_at;not null;default:0"`
	Createtime       int64  `gorm:"column:createtime;not null;default:0"`
	Updatetime       int64  `gorm:"column:updatetime;not null;default:0"`
}

// TableName 指定对应的表名。
func (*Attachment) TableName() string { return "review_attachments" }

// AttachmentRepo 审阅附件本地状态仓储接口。
type AttachmentRepo interface {
	FindBySHA256(ctx context.Context, sha256 string) (*Attachment, error)
	ListByPrefix(ctx context.Context, prefix string, limit int) ([]*Attachment, error)
	Create(ctx context.Context, row *Attachment) error
	Update(ctx context.Context, row *Attachment) error
	DeleteBySHA256(ctx context.Context, sha256 string) error
	// MarkPending 把指定哈希里仍处于 local 状态的行推进到 pending，已上传/超限/配额/上传中不动。
	MarkPending(ctx context.Context, hashes []string, nowMs int64) error
	// ListPendingUploads 按重试时刻列出全部 pending 行；哪些属于当前账号由调用方判断。
	ListPendingUploads(ctx context.Context) ([]*Attachment, error)
	// ResetStuckUploading 启动恢复：把上次进程异常退出留下的 uploading 行复位为 pending。
	ResetStuckUploading(ctx context.Context, nowMs int64) error
	// ResetQuotaRetries 新登录或跨日时把 quota 行复位为 pending，重新参与上传。
	ResetQuotaRetries(ctx context.Context, nowMs int64) error
	// TouchReferenced 批量刷新仍被审阅引用的附件的 last_referenced_at。
	TouchReferenced(ctx context.Context, hashes []string, nowMs int64) error
	// ListUnreferencedBefore 列出超过保留期未被引用且不在上传中的候选清理行。
	ListUnreferencedBefore(ctx context.Context, cutoffMs int64) ([]*Attachment, error)
	// SyncableAttachmentHashes 返回属于指定账号（或未认领 sync_account_id=0）的存活审阅
	// 动态与评论所引用的附件哈希集合，防止切换账号后把上一个账号的附件误传到当前账号。
	SyncableAttachmentHashes(ctx context.Context, accountID int64) (map[string]struct{}, error)
	// FindOriginDevice 查找引用了该附件哈希的来源设备指纹（未知返回空串）。
	FindOriginDevice(ctx context.Context, sha256 string) (string, error)
}

var defaultAttachment AttachmentRepo

// AttachmentStore 返回默认附件仓储单例。
func AttachmentStore() AttachmentRepo { return defaultAttachment }

// RegisterAttachment 由 bootstrap 注入默认实现。
func RegisterAttachment(impl AttachmentRepo) { defaultAttachment = impl }

// NewAttachment 构造 GORM 实现。
func NewAttachment() AttachmentRepo { return &attachmentRepo{} }

type attachmentRepo struct{}

func (r *attachmentRepo) FindBySHA256(ctx context.Context, sha256 string) (*Attachment, error) {
	hash := strings.ToLower(strings.TrimSpace(sha256))
	if hash == "" {
		return nil, nil
	}
	out := &Attachment{}
	err := db.Ctx(ctx).Where("sha256 = ?", hash).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *attachmentRepo) ListByPrefix(ctx context.Context, prefix string, limit int) ([]*Attachment, error) {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 2
	}
	var rows []*Attachment
	err := db.Ctx(ctx).
		Where("sha256 LIKE ?", p+"%").
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func (r *attachmentRepo) Create(ctx context.Context, row *Attachment) error {
	now := time.Now().UnixMilli()
	row.SHA256 = strings.ToLower(strings.TrimSpace(row.SHA256))
	if row.State == "" {
		row.State = StateLocal
	}
	if row.Createtime == 0 {
		row.Createtime = now
	}
	if row.Updatetime == 0 {
		row.Updatetime = now
	}
	if row.LastReferencedAt == 0 {
		row.LastReferencedAt = now
	}
	return db.Ctx(ctx).Create(row).Error
}

func (r *attachmentRepo) Update(ctx context.Context, row *Attachment) error {
	if row.Updatetime == 0 {
		row.Updatetime = time.Now().UnixMilli()
	}
	return db.Ctx(ctx).Save(row).Error
}

func (r *attachmentRepo) DeleteBySHA256(ctx context.Context, sha256 string) error {
	hash := strings.ToLower(strings.TrimSpace(sha256))
	if hash == "" {
		return nil
	}
	return db.Ctx(ctx).Where("sha256 = ?", hash).Delete(&Attachment{}).Error
}

func (r *attachmentRepo) MarkPending(ctx context.Context, hashes []string, nowMs int64) error {
	norm := normalizeHashes(hashes)
	if len(norm) == 0 {
		return nil
	}
	return db.Ctx(ctx).Model(&Attachment{}).
		Where("sha256 IN ? AND state = ?", norm, StateLocal).
		Updates(map[string]any{
			"state":         StatePending,
			"next_retry_at": int64(0),
			"updatetime":    nowMs,
		}).Error
}

func (r *attachmentRepo) ListPendingUploads(ctx context.Context) ([]*Attachment, error) {
	var rows []*Attachment
	err := db.Ctx(ctx).
		Where("state = ?", StatePending).
		Order("next_retry_at ASC, id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *attachmentRepo) ResetStuckUploading(ctx context.Context, nowMs int64) error {
	return db.Ctx(ctx).Model(&Attachment{}).
		Where("state = ?", StateUploading).
		Updates(map[string]any{
			"state":         StatePending,
			"next_retry_at": int64(0),
			"updatetime":    nowMs,
		}).Error
}

func (r *attachmentRepo) ResetQuotaRetries(ctx context.Context, nowMs int64) error {
	return db.Ctx(ctx).Model(&Attachment{}).
		Where("state = ?", StateQuota).
		Updates(map[string]any{
			"state":         StatePending,
			"attempts":      0,
			"next_retry_at": int64(0),
			"upload_error":  "",
			"updatetime":    nowMs,
		}).Error
}

func (r *attachmentRepo) TouchReferenced(ctx context.Context, hashes []string, nowMs int64) error {
	norm := normalizeHashes(hashes)
	if len(norm) == 0 {
		return nil
	}
	const batchSize = 200
	for start := 0; start < len(norm); start += batchSize {
		end := start + batchSize
		if end > len(norm) {
			end = len(norm)
		}
		if err := db.Ctx(ctx).Model(&Attachment{}).
			Where("sha256 IN ?", norm[start:end]).
			Updates(map[string]any{
				"last_referenced_at": nowMs,
				"updatetime":         nowMs,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *attachmentRepo) ListUnreferencedBefore(ctx context.Context, cutoffMs int64) ([]*Attachment, error) {
	var rows []*Attachment
	err := db.Ctx(ctx).
		Where("last_referenced_at < ? AND createtime < ? AND state != ?", cutoffMs, cutoffMs, StateUploading).
		Order("id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *attachmentRepo) SyncableAttachmentHashes(ctx context.Context, accountID int64) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	addFromJSON := func(rows []string) error {
		for _, raw := range rows {
			atts, err := review_entity.DecodeAttachments(raw)
			if err != nil {
				return err
			}
			for _, a := range atts {
				if h := strings.ToLower(strings.TrimSpace(a.SHA256)); h != "" {
					out[h] = struct{}{}
				}
			}
		}
		return nil
	}

	var actJSONs []string
	if err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Joins("JOIN reviews ON reviews.id = review_activities.review_id").
		Where("review_activities.status = ? AND reviews.status = ? AND review_activities.attachments_json != '' "+
			"AND (reviews.sync_account_id = 0 OR reviews.sync_account_id = ?) "+
			"AND (review_activities.sync_account_id = 0 OR review_activities.sync_account_id = ?)",
			consts.ACTIVE, consts.ACTIVE, accountID, accountID).
		Pluck("review_activities.attachments_json", &actJSONs).Error; err != nil {
		return nil, err
	}
	if err := addFromJSON(actJSONs); err != nil {
		return nil, err
	}

	var commentJSONs []string
	if err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Joins("JOIN reviews ON reviews.id = review_comments.review_id").
		Where("review_comments.status = ? AND reviews.status = ? AND review_comments.attachments_json != '' "+
			"AND (reviews.sync_account_id = 0 OR reviews.sync_account_id = ?) "+
			"AND (review_comments.sync_account_id = 0 OR review_comments.sync_account_id = ?)",
			consts.ACTIVE, consts.ACTIVE, accountID, accountID).
		Pluck("review_comments.attachments_json", &commentJSONs).Error; err != nil {
		return nil, err
	}
	if err := addFromJSON(commentJSONs); err != nil {
		return nil, err
	}

	return out, nil
}

func (r *attachmentRepo) FindOriginDevice(ctx context.Context, sha256 string) (string, error) {
	hash := strings.ToLower(strings.TrimSpace(sha256))
	if hash == "" {
		return "", nil
	}
	pattern := `%"` + hash + `"%`

	var actOrigin string
	if err := db.Ctx(ctx).Model(&review_entity.Activity{}).
		Select("sync_origin_fingerprint").
		Where("status = ? AND attachments_json LIKE ? AND sync_origin_fingerprint != ''", consts.ACTIVE, pattern).
		Order("id DESC").
		Limit(1).
		Scan(&actOrigin).Error; err != nil {
		return "", err
	}
	if actOrigin != "" {
		return actOrigin, nil
	}

	var commentOrigin string
	if err := db.Ctx(ctx).Model(&review_entity.Comment{}).
		Select("sync_origin_fingerprint").
		Where("status = ? AND attachments_json LIKE ? AND sync_origin_fingerprint != ''", consts.ACTIVE, pattern).
		Order("id DESC").
		Limit(1).
		Scan(&commentOrigin).Error; err != nil {
		return "", err
	}
	if commentOrigin != "" {
		return commentOrigin, nil
	}

	var reviewOrigin string
	if err := db.Ctx(ctx).Model(&review_entity.Thread{}).
		Joins("JOIN reviews ON reviews.id = review_threads.review_id").
		Select("reviews.origin_device_fingerprint").
		Where("review_threads.status = ? AND review_threads.attachment_sha256 = ? AND reviews.origin_device_fingerprint != ''",
			consts.ACTIVE, hash).
		Order("review_threads.id DESC").
		Limit(1).
		Scan(&reviewOrigin).Error; err != nil {
		return "", err
	}
	return reviewOrigin, nil
}

func normalizeHashes(hashes []string) []string {
	if len(hashes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hashes))
	out := make([]string, 0, len(hashes))
	for _, raw := range hashes {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}
