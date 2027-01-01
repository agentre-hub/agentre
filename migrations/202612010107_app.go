package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010107 建应用设置 app_settings（全局键值），并写进两条代理默认值（loopback 监听）。
func migration202612010107() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010107",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE app_settings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	key TEXT NOT NULL UNIQUE,
	value TEXT NOT NULL,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`INSERT INTO app_settings (key, value, updatetime) VALUES
	('proxy.listen_host', '127.0.0.1', 0),
	('proxy.listen_port', '52401', 0)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
