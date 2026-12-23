package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220102 建累计计数的基线 usage_baselines(spec 2026-12-22-token-usage「Claude
// Code 子代理的边界情况」):后端只报会话累计值时,上次读到哪里必须跨重启仍在。
//
// 每条会话几行:ux_usage_baselines_conversation_name 是 usage_repo.Baseline().Save 的
// ON CONFLICT 目标,也接住唯一的查法。
func migration202612220102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612220102",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE usage_baselines (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	input_tokens BIGINT NOT NULL DEFAULT 0,
	output_tokens BIGINT NOT NULL DEFAULT 0,
	cache_read_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_5m_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_1h_tokens BIGINT NOT NULL DEFAULT 0,
	updatetime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_usage_baselines_conversation_name ON usage_baselines(conversation_id, name)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
