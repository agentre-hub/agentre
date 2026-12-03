package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010101 是首发基线的第一份：引擎域 —— 供应商、模型、引擎配置。
//
// 第一条语句建 llm_providers：它在合并前的每一条桌面端迁移链上都已存在，所以拿旧库启动
// 会在这里直接失败，旧表、旧数据和迁移记录都不变。建表语句一律不带 IF NOT EXISTS ——
// 静默跳过会让旧库「启动成功」却跑在半旧的结构上。
//
// llm_providers 不再有 api_key 列：合并前它的最后一个写方（钥匙串迁移）已经把值全部搬进
// 钥匙串并把列清空，此后所有写路径都显式 Omit 这一列；key 只住钥匙串槽位
// keychain.LLMProviderAPIKeyAccount(provider_key)。
func migration202612010101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE llm_providers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	name TEXT NOT NULL,
	base_url TEXT NOT NULL DEFAULT '',
	provider_key TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	default_model_key TEXT NOT NULL DEFAULT '',
	reach_mode TEXT NOT NULL DEFAULT 'any',
	reach_devices_json TEXT NOT NULL DEFAULT '[]',
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_llm_providers_provider_key ON llm_providers(provider_key)`,
				`CREATE UNIQUE INDEX uniq_llm_providers_sync_id
ON llm_providers(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE llm_provider_models (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider_id INTEGER NOT NULL,
	model_key TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	context_window INTEGER NOT NULL DEFAULT 0,
	max_output INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_llm_provider_models_model_key
ON llm_provider_models(model_key)`,
				`CREATE UNIQUE INDEX uniq_llm_provider_models_provider_model_id
ON llm_provider_models(provider_id, model_id)`,
				`CREATE INDEX idx_llm_provider_models_provider
ON llm_provider_models(provider_id, status)`,

				`CREATE TABLE engine_profiles (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	name TEXT NOT NULL,
	llm_provider_key TEXT NOT NULL DEFAULT '',
	model_key TEXT NOT NULL DEFAULT '',
	env_json TEXT NOT NULL DEFAULT '{}',
	reasoning_effort TEXT NOT NULL DEFAULT '',
	config_json TEXT NOT NULL DEFAULT '{}',
	is_account_default BOOLEAN NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_engine_profiles_sync_id
ON engine_profiles(sync_id) WHERE sync_id != ''`,
				`CREATE UNIQUE INDEX uniq_engine_profiles_account_default
ON engine_profiles(is_account_default) WHERE is_account_default = 1 AND status = 1`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
