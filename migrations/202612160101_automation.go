package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612160101 新建自动化（spec docs/specs/2026-12-10-automation.md「数据与兼容」）：
// 自动化定义（带六列账号级同步元数据）、运行记录、去重记录三类数据。旧的 hooks /
// hook_events 表不在这里删除：hook 模块仍在读它们，提前删表会让仍在运行的调度器
// 查到不存在的表；它们随 hook 模块整体移除时再一并删除。
//
// 运行状态列叫 run_status：status 在各表是软删标记（int），两者语义不同。运行记录与
// 去重记录不参与同步，所以不带同步元数据列。
func migration202612160101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612160101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE automations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	execution_device_fingerprint TEXT NOT NULL DEFAULT '',
	schedule_enabled INTEGER NOT NULL DEFAULT 0,
	schedule_cron TEXT NOT NULL DEFAULT '',
	schedule_timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
	webhook_enabled INTEGER NOT NULL DEFAULT 0,
	source_enabled INTEGER NOT NULL DEFAULT 0,
	source_interpreter TEXT NOT NULL DEFAULT 'bash',
	source_interpreter_path TEXT NOT NULL DEFAULT '',
	source_script TEXT NOT NULL DEFAULT '',
	source_env_json TEXT NOT NULL DEFAULT '[]',
	state_json TEXT NOT NULL DEFAULT '{}',
	project_id INTEGER NOT NULL DEFAULT 0,
	agent_id INTEGER NOT NULL DEFAULT 0,
	engine_profile_id INTEGER NOT NULL DEFAULT 0,
	session_device_fingerprint TEXT NOT NULL DEFAULT '',
	llm_provider_key TEXT NOT NULL DEFAULT '',
	llm_model_key TEXT NOT NULL DEFAULT '',
	permission_mode TEXT NOT NULL DEFAULT '',
	prompt TEXT NOT NULL DEFAULT '',
	next_run_at INTEGER NOT NULL DEFAULT 0,
	last_checked_at INTEGER NOT NULL DEFAULT 0,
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
				`CREATE INDEX idx_automations_due
ON automations(status, schedule_enabled, enabled, next_run_at)`,
				`CREATE INDEX idx_automations_name ON automations(name, status)`,
				`CREATE UNIQUE INDEX uniq_automations_sync_id
ON automations(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE automation_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	automation_id INTEGER NOT NULL,
	run_uid TEXT NOT NULL DEFAULT '',
	run_status TEXT NOT NULL DEFAULT '',
	trigger_source TEXT NOT NULL DEFAULT '',
	fired_at INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	item_count INTEGER NOT NULL DEFAULT 0,
	items_json TEXT NOT NULL DEFAULT '[]',
	prompt TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	session_id INTEGER NOT NULL DEFAULT 0,
	conversation_id TEXT NOT NULL DEFAULT '',
	session_title TEXT NOT NULL DEFAULT '',
	session_device_fingerprint TEXT NOT NULL DEFAULT '',
	session_device_name TEXT NOT NULL DEFAULT '',
	pending_events_json TEXT NOT NULL DEFAULT '[]',
	revision INTEGER NOT NULL DEFAULT 0,
	last_reported_revision INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_automation_runs_automation
ON automation_runs(automation_id, fired_at, id)`,
				`CREATE INDEX idx_automation_runs_active
ON automation_runs(status, run_status, id)`,
				`CREATE INDEX idx_automation_runs_report
ON automation_runs(status, revision, last_reported_revision)`,
				`CREATE UNIQUE INDEX uniq_automation_runs_uid
ON automation_runs(run_uid) WHERE run_uid != ''`,

				`CREATE TABLE automation_seen_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	automation_id INTEGER NOT NULL,
	dedupe_key TEXT NOT NULL,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	UNIQUE (automation_id, dedupe_key)
)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
