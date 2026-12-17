package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612160103 给 chat_sessions 加 title_source 列，记录标题来源
// （"" / "initial" = 首句占位，"auto" = 原生协议自动生成，"custom" = 用户手动重命名锁定）。
// 仅作为内部防覆盖保护，不在界面上展示；存量会话零值不变，无需回填。
func migration202612160103() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612160103",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE chat_sessions ADD COLUMN title_source TEXT NOT NULL DEFAULT ''`).Error
		},
	}
}
