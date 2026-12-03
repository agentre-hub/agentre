package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010107 是首发基线的第七份：应用域 —— 全局键值设置、Hook 定义与
// Hook 输出事件。
//
// 建完 app_settings 立即写进两条代理默认值（loopback 监听）；紧接着建 hooks /
// hook_events。这两张表只有合并前索引调优之后的索引集合，被替换掉的旧索引不再建。
func migration202612010107() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010107",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE app_settings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	key TEXT NOT NULL UNIQUE,
	value TEXT NOT NULL,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`INSERT INTO app_settings (key, value, updatetime) VALUES
	('proxy.listen_host', '127.0.0.1', 0),
	('proxy.listen_port', '52401', 0)`,

				`CREATE TABLE hooks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	interpreter TEXT NOT NULL DEFAULT 'bash',
	interpreter_path TEXT NOT NULL DEFAULT '',
	command TEXT NOT NULL DEFAULT '',
	schedule_expr TEXT NOT NULL DEFAULT '',
	timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
	env_json TEXT NOT NULL DEFAULT '[]',
	state_json TEXT NOT NULL DEFAULT '{}',
	next_run_at INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at INTEGER NOT NULL DEFAULT 0,
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	last_duration_ms INTEGER NOT NULL DEFAULT 0,
	total_count INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_hooks_due ON hooks(enabled, next_run_at)`,

				`CREATE TABLE hook_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	hook_id INTEGER NOT NULL,
	kind TEXT NOT NULL DEFAULT 'output',
	title TEXT NOT NULL,
	dedupe_key TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL DEFAULT '{}',
	received_at INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_hook_events_status_received ON hook_events(status, received_at, id)`,
				`CREATE INDEX idx_hook_events_hook_status_received ON hook_events(hook_id, status, received_at, id)`,
				`CREATE UNIQUE INDEX ux_hook_events_dedupe ON hook_events(hook_id, dedupe_key) WHERE dedupe_key <> ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
