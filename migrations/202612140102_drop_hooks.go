package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140102 删除旧的脚本 Hook 两张表（spec docs/specs/2026-12-10-automation.md
// 决策 18）：自动化取代 Hooks，旧数据不迁移（本机四个渠道的 hooks 都是 0 行）。它们建在
// 202612010107 的首版基线里，只能追加一条迁移来删。
//
// 索引先显式删一遍再删表：SQLite 的 DROP TABLE 本来会一并删掉索引，但在「只删掉表没删干净
// 索引」的半套库上重跑时，显式这一句让整条链仍然幂等。
func migration202612140102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140102",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`DROP INDEX IF EXISTS idx_hooks_due`,
				`DROP INDEX IF EXISTS idx_hook_events_status_received`,
				`DROP INDEX IF EXISTS idx_hook_events_hook_status_received`,
				`DROP INDEX IF EXISTS ux_hook_events_dedupe`,
				`DROP TABLE IF EXISTS hook_events`,
				`DROP TABLE IF EXISTS hooks`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
