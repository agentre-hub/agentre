package plugin_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
)

//go:generate mockgen -source source.go -destination mock_plugin_repo/mock_source.go

// PluginSourceRepo 自定义插件市场来源的仓储接口（软删）。
type PluginSourceRepo interface {
	Create(ctx context.Context, s *plugin_entity.PluginSource) error
	Update(ctx context.Context, s *plugin_entity.PluginSource) error
	Find(ctx context.Context, id int64) (*plugin_entity.PluginSource, error)
	FindBySyncID(ctx context.Context, syncID string) (*plugin_entity.PluginSource, error)
	List(ctx context.Context) ([]*plugin_entity.PluginSource, error)
	Delete(ctx context.Context, id int64) error
}

var defaultPluginSource PluginSourceRepo

func PluginSource() PluginSourceRepo             { return defaultPluginSource }
func RegisterPluginSource(impl PluginSourceRepo) { defaultPluginSource = impl }
func NewPluginSource() PluginSourceRepo          { return &pluginSourceRepo{} }

type pluginSourceRepo struct{}

func (r *pluginSourceRepo) Create(ctx context.Context, s *plugin_entity.PluginSource) error {
	now := time.Now().UnixMilli()
	if s.Createtime == 0 {
		s.Createtime = now
	}
	s.Updatetime = now
	if s.Status == 0 {
		s.Status = consts.ACTIVE
	}
	s.EnsureSyncID()
	return db.Ctx(ctx).Create(s).Error
}

func (r *pluginSourceRepo) Update(ctx context.Context, s *plugin_entity.PluginSource) error {
	s.Updatetime = time.Now().UnixMilli()
	s.EnsureSyncID()
	return db.Ctx(ctx).Model(&plugin_entity.PluginSource{}).
		Where("id = ?", s.ID).
		Updates(map[string]any{
			"name":       s.Name,
			"url":        s.URL,
			"ref":        s.Ref,
			"status":     s.Status,
			"sync_id":    s.SyncID,
			"updatetime": s.Updatetime,
		}).Error
}

func (r *pluginSourceRepo) Find(ctx context.Context, id int64) (*plugin_entity.PluginSource, error) {
	return firstSource(db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE))
}

func (r *pluginSourceRepo) FindBySyncID(ctx context.Context, syncID string) (*plugin_entity.PluginSource, error) {
	if syncID == "" {
		return nil, nil
	}
	return firstSource(db.Ctx(ctx).Where("sync_id = ? AND sync_id != '' AND status = ?", syncID, consts.ACTIVE))
}

func (r *pluginSourceRepo) List(ctx context.Context) ([]*plugin_entity.PluginSource, error) {
	var rows []*plugin_entity.PluginSource
	err := db.Ctx(ctx).
		Where("status = ?", consts.ACTIVE).
		Order("id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *pluginSourceRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&plugin_entity.PluginSource{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func firstSource(q *gorm.DB) (*plugin_entity.PluginSource, error) {
	out := &plugin_entity.PluginSource{}
	err := q.First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
