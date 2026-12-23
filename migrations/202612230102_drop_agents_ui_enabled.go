package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230102 删除 agents.ui_enabled 列：画卡片改为普通界面插件，不再按成员存单独开关。
func migration202612230102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230102",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE agents DROP COLUMN ui_enabled`).Error
		},
	}
}
