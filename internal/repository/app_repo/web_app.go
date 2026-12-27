// Package app_repo 提供网页应用、本机程序应用与应用/插件会话关联的持久化访问。
package app_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
)

//go:generate mockgen -source web_app.go -destination mock_app_repo/mock_web_app.go

// WebAppRepo 单文件网页应用的仓储接口（软删，随账号同步）。
type WebAppRepo interface {
	Create(ctx context.Context, w *app_entity.WebApp) error
	Update(ctx context.Context, w *app_entity.WebApp) error
	Find(ctx context.Context, id int64) (*app_entity.WebApp, error)
	FindBySyncID(ctx context.Context, syncID string) (*app_entity.WebApp, error)
	FindBySyncIDIncludeDeleted(ctx context.Context, syncID string) (*app_entity.WebApp, error)
	List(ctx context.Context) ([]*app_entity.WebApp, error)
	Delete(ctx context.Context, id int64) error
}

var defaultWebApp WebAppRepo

func WebApp() WebAppRepo             { return defaultWebApp }
func RegisterWebApp(impl WebAppRepo) { defaultWebApp = impl }
func NewWebApp() WebAppRepo          { return &webAppRepo{} }

type webAppRepo struct{}

func (r *webAppRepo) Create(ctx context.Context, w *app_entity.WebApp) error {
	now := time.Now().UnixMilli()
	if w.Createtime == 0 {
		w.Createtime = now
	}
	w.Updatetime = now
	if w.Status == 0 {
		w.Status = consts.ACTIVE
	}
	w.EnsureSyncID()
	return db.Ctx(ctx).Create(w).Error
}

func (r *webAppRepo) Update(ctx context.Context, w *app_entity.WebApp) error {
	w.Updatetime = time.Now().UnixMilli()
	w.EnsureSyncID()
	return db.Ctx(ctx).Model(&app_entity.WebApp{}).
		Where("id = ?", w.ID).
		Updates(map[string]any{
			"name":                   w.Name,
			"icon":                   w.Icon,
			"html":                   w.HTML,
			"origin_conversation_id": w.OriginConversationID,
			"panel_json":             w.PanelJSON,
			"shareable":              w.Shareable,
			"status":                 w.Status,
			"sync_id":                w.SyncID,
			"updatetime":             w.Updatetime,
		}).Error
}

func (r *webAppRepo) Find(ctx context.Context, id int64) (*app_entity.WebApp, error) {
	return firstWebApp(db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE))
}

func (r *webAppRepo) FindBySyncID(ctx context.Context, syncID string) (*app_entity.WebApp, error) {
	if syncID == "" {
		return nil, nil
	}
	return firstWebApp(db.Ctx(ctx).Where("sync_id = ? AND sync_id != '' AND status = ?", syncID, consts.ACTIVE))
}

func (r *webAppRepo) FindBySyncIDIncludeDeleted(ctx context.Context, syncID string) (*app_entity.WebApp, error) {
	if syncID == "" {
		return nil, nil
	}
	return firstWebApp(db.Ctx(ctx).Where("sync_id = ? AND sync_id != ''", syncID))
}

func (r *webAppRepo) List(ctx context.Context) ([]*app_entity.WebApp, error) {
	var rows []*app_entity.WebApp
	err := db.Ctx(ctx).
		Where("status = ?", consts.ACTIVE).
		Order("id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *webAppRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&app_entity.WebApp{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func firstWebApp(q *gorm.DB) (*app_entity.WebApp, error) {
	out := &app_entity.WebApp{}
	err := q.First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
