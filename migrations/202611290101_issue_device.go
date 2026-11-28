package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611290101 给看板任务加「设备」（spec 2026-11-25「看板任务」）：任务上的
// 「执行后端」改为可选的引擎配置（202611280101 已加的 issues.engine_profile_id）与可选的
// 设备。从任务开会话时，设备作为那条会话手动指定的设备。
//
//   - issues.device_fingerprint  承载者指纹（docs/architecture.md 的规范列名），空 = 不指定。
//
// 只加一列、不回填：已有任务一律是「不指定设备」，与加列前从任务开会话的行为一致。
// 旧的 issues.agent_backend_id 原样保留，由后续任务处理。不可逆的部分：无。
func migration202611290101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611290101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec("ALTER TABLE issues ADD COLUMN device_fingerprint TEXT NOT NULL DEFAULT ''").Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("ALTER TABLE issues DROP COLUMN device_fingerprint").Error
		},
	}
}
