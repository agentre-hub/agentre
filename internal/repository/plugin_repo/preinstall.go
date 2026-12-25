package plugin_repo

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
)

//go:generate mockgen -source preinstall.go -destination mock_plugin_repo/mock_preinstall.go

// PreinstallRepo 记录哪些附带的插件已经在这台设备上预装过，见 plugin_entity.Preinstall。只增不删。
type PreinstallRepo interface {
	Exists(ctx context.Context, pluginKey string) (bool, error)
	Create(ctx context.Context, pluginKey string) error
}

var defaultPreinstall PreinstallRepo

func Preinstall() PreinstallRepo             { return defaultPreinstall }
func RegisterPreinstall(impl PreinstallRepo) { defaultPreinstall = impl }
func NewPreinstall() PreinstallRepo          { return &preinstallRepo{} }

type preinstallRepo struct{}

func (r *preinstallRepo) Exists(ctx context.Context, pluginKey string) (bool, error) {
	var n int64
	err := db.Ctx(ctx).Model(&plugin_entity.Preinstall{}).Where("plugin_key = ?", pluginKey).Count(&n).Error
	return n > 0, err
}

func (r *preinstallRepo) Create(ctx context.Context, pluginKey string) error {
	return db.Ctx(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&plugin_entity.Preinstall{PluginKey: pluginKey, Createtime: time.Now().UnixMilli()}).Error
}
