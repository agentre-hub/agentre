package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612220103 建自定义单价 model_prices(spec 2026-12-22-token-usage「计价规则」),
// 账号级同步表,列含义见 model_price_entity.ModelPrice。
//
// uniq_model_prices_natural 只约束存活的行:清除过的行留着等删除送到账号,同一个模型可以
// 马上再自定义。
func migration202612220103() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612220103",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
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
