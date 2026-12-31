package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220101 建用量：账本 usage_records、累计计数的基线 usage_baselines、自定义单价
// model_prices。
//
// usage_records 一次模型调用一行，独立于 chat_messages 与 chat_sessions：不设外键，也没有任何删除
// 路径——重新生成、编辑重发、删除会话都不动它。ux_usage_records_conversation_dedupe 是判重的依据，
// usage_repo.Append 的 ON CONFLICT 目标逐字对应它。
//
// usage_baselines 记后端只报会话累计值时上次读到哪里，跨重启仍在；它的唯一索引是
// usage_repo.Baseline().Save 的 ON CONFLICT 目标。这两张表与 agentred 一侧逐列同形，由
// internal/daemon/daemon_test.go 钉住。
//
// model_prices 随账号同步，uniq_model_prices_natural 只约束存活的行：清除过的行留着等删除送到
// 账号，同一个模型可以马上再自定义。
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

				`CREATE TABLE model_prices (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider_key TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	name_key TEXT NOT NULL DEFAULT '',
	input_rate BIGINT NOT NULL DEFAULT 0,
	output_rate BIGINT NOT NULL DEFAULT 0,
	cache_read_rate BIGINT,
	cache_write_5m_rate BIGINT,
	cache_write_1h_rate BIGINT,
	status INTEGER NOT NULL DEFAULT 1,
	createtime BIGINT NOT NULL DEFAULT 0,
	updatetime BIGINT NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_model_prices_natural ON model_prices(provider_key, name_key) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_model_prices_sync_id ON model_prices(sync_id) WHERE sync_id != ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
