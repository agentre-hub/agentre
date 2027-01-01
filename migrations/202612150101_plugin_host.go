package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612150101 建插件与应用：市场来源、插件、预装记录、网页应用、本机程序应用，以及应用 /
// 插件与会话的关联。
//
// plugins：device_state_json 只属于这台设备、不进同步；claimed_at 是用户最近一次安装或启用它的
// 时间，几个插件接管同一项内容时据此决定由谁显示；auto_grant 与 excluded_agent_sync_ids_json
// 表达「新建的成员自动可用，除了这几个」。
//
// plugin_preinstalls：随产品附带的插件每台设备只预装一次，删掉插件不删这条记录。
//
// web_apps 的 panel_json 与 shareable 抄自清单：网页应用装好后不留目录，只能随行保存。
func migration202612150101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612150101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE plugin_sources (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	ref TEXT NOT NULL DEFAULT '',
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
				`CREATE UNIQUE INDEX uniq_plugin_sources_sync_id ON plugin_sources(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE plugins (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	key TEXT NOT NULL,
	name TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT 1,
	source_json TEXT NOT NULL DEFAULT '{}',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	config_json TEXT NOT NULL DEFAULT '{}',
	placement_json TEXT NOT NULL DEFAULT '{}',
	tool_modes_json TEXT NOT NULL DEFAULT '{}',
	agent_sync_ids_json TEXT NOT NULL DEFAULT '[]',
	link_json TEXT NOT NULL DEFAULT '',
	local_only BOOLEAN NOT NULL DEFAULT 0,
	local_dir TEXT NOT NULL DEFAULT '',
	auto_grant BOOLEAN NOT NULL DEFAULT 0,
	excluded_agent_sync_ids_json TEXT NOT NULL DEFAULT '[]',
	device_state_json TEXT NOT NULL DEFAULT '{}',
	claimed_at BIGINT NOT NULL DEFAULT 0,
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
				`CREATE UNIQUE INDEX uniq_plugins_key_active ON plugins(key) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_plugins_sync_id ON plugins(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE plugin_preinstalls (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	plugin_key TEXT NOT NULL,
	createtime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_plugin_preinstalls_key ON plugin_preinstalls(plugin_key)`,

				`CREATE TABLE web_apps (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	html TEXT NOT NULL DEFAULT '',
	origin_conversation_id TEXT NOT NULL DEFAULT '',
	panel_json TEXT NOT NULL DEFAULT '',
	shareable BOOLEAN NOT NULL DEFAULT 1,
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
				`CREATE UNIQUE INDEX uniq_web_apps_sync_id ON web_apps(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE device_apps (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	app_id TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'program',
	state TEXT NOT NULL DEFAULT 'stopped',
	reason TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	source_json TEXT NOT NULL DEFAULT '{}',
	dir TEXT NOT NULL DEFAULT '',
	managed BOOLEAN NOT NULL DEFAULT 0,
	autostart BOOLEAN NOT NULL DEFAULT 0,
	uses_agents BOOLEAN NOT NULL DEFAULT 0,
	visitor_aware BOOLEAN NOT NULL DEFAULT 0,
	entry TEXT NOT NULL DEFAULT '/',
	last_port INTEGER NOT NULL DEFAULT 0,
	config_json TEXT NOT NULL DEFAULT '{}',
	agent_access_json TEXT NOT NULL DEFAULT '{}',
	createtime BIGINT NOT NULL DEFAULT 0,
	updatetime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_device_apps_app_id ON device_apps(app_id)`,

				`CREATE TABLE app_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL,
	subject_kind TEXT NOT NULL,
	subject_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	person TEXT NOT NULL DEFAULT '',
	created_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_app_sessions_record ON app_sessions(conversation_id, subject_kind, subject_id, kind)`,
				`CREATE INDEX idx_app_sessions_subject ON app_sessions(subject_kind, subject_id, created_at)`,
				`CREATE INDEX idx_app_sessions_conversation ON app_sessions(conversation_id)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
