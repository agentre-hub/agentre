package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612250103 给网页应用加上清单里的 panel 与 shareable（spec 2026-12-22-app-panels
// 「应用面板」）：网页应用装好后不留目录，清单里的值只能随行保存。
func migration202612250103() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612250103",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`ALTER TABLE web_apps ADD COLUMN panel_json TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE web_apps ADD COLUMN shareable BOOLEAN NOT NULL DEFAULT 1`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
