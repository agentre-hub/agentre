package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220101 建 agentred 自己的用量账本(spec 2026-12-22-token-usage「记录规则」):
// usage_records 一次模型调用一行,usage_baselines 记累计计数上次读到哪里。
//
// DDL 逐字取自桌面端(migrations/202612220101_usage_records.go 与 202612220102_usage_baselines.go):
// 两个宿主共用同一份 usage_entity 与 usage_repo,两个进程各一个库,同形由 usage_parity_test.go
// 钉住。这里的 project_id 恒为 0,device_fingerprint 为空表示由这台 agentred 自己上报。
//
// 与桌面端一样没有任何删除路径:重新生成、编辑重发、删除会话都不动已花掉的 token。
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
