// Package plugin_repo 提供插件与自定义市场来源的持久化访问。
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

//go:generate mockgen -source plugin.go -destination mock_plugin_repo/mock_plugin.go

// PluginRepo 已安装插件的仓储接口（软删）。
type PluginRepo interface {
	Create(ctx context.Context, p *plugin_entity.Plugin) error
	Update(ctx context.Context, p *plugin_entity.Plugin) error
	Find(ctx context.Context, id int64) (*plugin_entity.Plugin, error)
	FindByKey(ctx context.Context, key string) (*plugin_entity.Plugin, error)
	FindBySyncID(ctx context.Context, syncID string) (*plugin_entity.Plugin, error)
	List(ctx context.Context) ([]*plugin_entity.Plugin, error)
	Delete(ctx context.Context, id int64) error
}

var defaultPlugin PluginRepo

func Plugin() PluginRepo             { return defaultPlugin }
func RegisterPlugin(impl PluginRepo) { defaultPlugin = impl }
func NewPlugin() PluginRepo          { return &pluginRepo{} }

type pluginRepo struct{}

func (r *pluginRepo) Create(ctx context.Context, p *plugin_entity.Plugin) error {
	now := time.Now().UnixMilli()
	if p.Createtime == 0 {
		p.Createtime = now
	}
	p.Updatetime = now
	if p.Status == 0 {
		p.Status = consts.ACTIVE
	}
	p.EnsureSyncID()
	return db.Ctx(ctx).Create(p).Error
}

func (r *pluginRepo) Update(ctx context.Context, p *plugin_entity.Plugin) error {
	p.Updatetime = time.Now().UnixMilli()
	p.EnsureSyncID()
	return db.Ctx(ctx).Model(&plugin_entity.Plugin{}).
		Where("id = ?", p.ID).
		Updates(map[string]any{
			"key":                          p.Key,
			"name":                         p.Name,
			"version":                      p.Version,
			"description":                  p.Description,
			"icon":                         p.Icon,
			"enabled":                      p.Enabled,
			"source_json":                  p.SourceJSON,
			"manifest_json":                p.ManifestJSON,
			"config_json":                  p.ConfigJSON,
			"placement_json":               p.PlacementJSON,
			"tool_modes_json":              p.ToolModesJSON,
			"agent_sync_ids_json":          p.AgentSyncIDsJSON,
			"auto_grant":                   p.AutoGrant,
			"excluded_agent_sync_ids_json": p.ExcludedAgentSyncIDsJSON,
			"link_json":                    p.LinkJSON,
			"local_only":                   p.LocalOnly,
			"local_dir":                    p.LocalDir,
			"status":                       p.Status,
			"sync_id":                      p.SyncID,
			"updatetime":                   p.Updatetime,
		}).Error
}

func (r *pluginRepo) Find(ctx context.Context, id int64) (*plugin_entity.Plugin, error) {
	return firstPlugin(db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE))
}

func (r *pluginRepo) FindByKey(ctx context.Context, key string) (*plugin_entity.Plugin, error) {
	return firstPlugin(db.Ctx(ctx).Where("`key` = ? AND status = ?", key, consts.ACTIVE))
}

func (r *pluginRepo) FindBySyncID(ctx context.Context, syncID string) (*plugin_entity.Plugin, error) {
	if syncID == "" {
		return nil, nil
	}
	return firstPlugin(db.Ctx(ctx).Where("sync_id = ? AND sync_id != '' AND status = ?", syncID, consts.ACTIVE))
}

func (r *pluginRepo) List(ctx context.Context) ([]*plugin_entity.Plugin, error) {
	var rows []*plugin_entity.Plugin
	err := db.Ctx(ctx).
		Where("status = ?", consts.ACTIVE).
		Order("id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *pluginRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&plugin_entity.Plugin{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func firstPlugin(q *gorm.DB) (*plugin_entity.Plugin, error) {
	out := &plugin_entity.Plugin{}
	err := q.First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
