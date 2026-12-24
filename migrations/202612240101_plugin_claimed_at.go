package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612240101 给 plugins 追加 claimed_at：用户最近一次安装或启用它的时间，决定几个插件
// 接管同一项内容时由谁显示。
func migration202612240101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612240101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE plugins ADD COLUMN claimed_at BIGINT NOT NULL DEFAULT 0`).Error
		},
	}
}
