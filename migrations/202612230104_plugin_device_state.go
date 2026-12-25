package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230104 给 plugins 追加 device_state_json：插件只属于这台设备、不进同步的状态。
func migration202612230104() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230104",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE plugins ADD COLUMN device_state_json TEXT NOT NULL DEFAULT '{}'`).Error
		},
	}
}
