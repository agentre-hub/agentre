package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140101 给 llm_provider_models 追加 text_only 列，标记模型是否仅支持文本输入
// （不支持图片）。列值反向存储：0（默认）= 支持图片输入，1 = 仅文本；既有模型无需回填，
// 保持支持图片输入的原行为。
func migration202612140101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE llm_provider_models ADD COLUMN text_only INTEGER NOT NULL DEFAULT 0`).Error
		},
	}
}
