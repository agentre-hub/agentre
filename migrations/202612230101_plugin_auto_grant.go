package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230101 给 plugins 追加 auto_grant 与 excluded_agent_sync_ids_json 列，
// 支持「新建的 agent 自动可用」开关与按排除列表收紧授权。
func migration202612230101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`ALTER TABLE plugins ADD COLUMN auto_grant BOOLEAN NOT NULL DEFAULT 0`,
				`ALTER TABLE plugins ADD COLUMN excluded_agent_sync_ids_json TEXT NOT NULL DEFAULT '[]'`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
