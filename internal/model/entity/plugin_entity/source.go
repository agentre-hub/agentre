package plugin_entity

import (
	"strings"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
)

// PluginSource 用户添加的自定义插件市场来源（git 仓库或 HTTPS 索引），随账号同步。
type PluginSource struct {
	ID                       int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name                     string `gorm:"column:name;type:text;not null"`
	URL                      string `gorm:"column:url;type:text;not null"`
	Ref                      string `gorm:"column:ref;type:text;not null;default:''"`
	Status                   int    `gorm:"column:status;type:int;not null;default:1"`
	Createtime               int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime               int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*PluginSource) TableName() string { return "plugin_sources" }

func (s *PluginSource) IsActive() bool { return s != nil && s.Status == consts.ACTIVE }

// Check 校验自定义市场来源的必填字段。
func (s *PluginSource) Check() error {
	if s == nil || strings.TrimSpace(s.Name) == "" {
		return ErrInvalidName
	}
	if strings.TrimSpace(s.URL) == "" {
		return ErrInvalidURL
	}
	return nil
}
