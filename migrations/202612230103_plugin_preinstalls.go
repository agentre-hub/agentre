package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230103 建 plugin_preinstalls：随产品附带的插件每台设备只预装一次。
func migration202612230103() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230103",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE plugin_preinstalls (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					plugin_key TEXT NOT NULL,
					createtime BIGINT NOT NULL DEFAULT 0
				)`,
				`CREATE UNIQUE INDEX uniq_plugin_preinstalls_key ON plugin_preinstalls(plugin_key)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
