package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220101 建用量账本 usage_records(spec 2026-12-22-token-usage「记录规则」)。
//
// 一次模型调用一行,独立于 chat_messages 与 chat_sessions:不设外键,也没有任何删除路径 ——
// 重新生成、编辑重发、删除会话都不动它。列含义见 usage_entity.Record。
//
//   - ux_usage_records_conversation_dedupe 是判重的依据,usage_repo.Append 的 ON CONFLICT 目标
//     逐字对应它;按会话合计也走它的前缀。
//   - idx_usage_records_createtime 接住按日期范围的汇总。
func migration202612220101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612220101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE usage_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL DEFAULT '',
	dedupe_id TEXT NOT NULL DEFAULT '',
	agent_sync_id TEXT NOT NULL DEFAULT '',
	project_sync_id TEXT NOT NULL DEFAULT '',
	project_id INTEGER NOT NULL DEFAULT 0,
	backend_type TEXT NOT NULL DEFAULT '',
	provider_key TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	subagent BOOLEAN NOT NULL DEFAULT 0,
	input_tokens BIGINT NOT NULL DEFAULT 0,
	output_tokens BIGINT NOT NULL DEFAULT 0,
	cache_read_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_5m_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_1h_tokens BIGINT NOT NULL DEFAULT 0,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	createtime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_usage_records_conversation_dedupe ON usage_records(conversation_id, dedupe_id)`,
				`CREATE INDEX idx_usage_records_createtime ON usage_records(createtime)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
