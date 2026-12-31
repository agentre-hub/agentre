package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
)

// migration202612010102 建组织域：部门、成员、记忆。
//
// agents 的 model_override_* 与 reasoning_effort_override 是成员在引擎配置之上的模型 / 力度覆盖，
// 空串 = 不覆盖。它们和 engine_profile_id / exec_constraint_json / skill_grants_* 一样是执行设置，
// 只由 agent_repo.UpdateEngineSettings 写，整行回写一律 Omit。
//
// 建完后 seed 一条 CEO 助手（固定同步身份、默认入口、org 工具）。它是全新安装唯一
// 自动创建的成员，部门与记忆都不 seed。
func migration202612010102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010102",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE departments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	accent_color TEXT NOT NULL DEFAULT '',
	parent_id INTEGER NOT NULL DEFAULT 0,
	lead_agent_id INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	default_engine_profile_id INTEGER NOT NULL DEFAULT 0,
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
				`CREATE INDEX idx_departments_parent_id ON departments(parent_id)`,
				`CREATE INDEX idx_departments_lead_agent_id ON departments(lead_agent_id)`,
				`CREATE UNIQUE INDEX uniq_departments_sync_id
ON departments(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE agents (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	avatar_color TEXT NOT NULL DEFAULT '',
	avatar_icon TEXT NOT NULL DEFAULT '',
	avatar_data_url TEXT NOT NULL DEFAULT '',
	system_badge TEXT NOT NULL DEFAULT '',
	department_id INTEGER NOT NULL DEFAULT 0,
	parent_agent_id INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	prompt_json TEXT NOT NULL DEFAULT '[]',
	tools_json TEXT NOT NULL DEFAULT '[]',
	pinned BOOLEAN NOT NULL DEFAULT 0,
	memory_enabled BOOLEAN NOT NULL DEFAULT 1,
	engine_profile_id INTEGER NOT NULL DEFAULT 0,
	exec_constraint_json TEXT NOT NULL DEFAULT '{}',
	skill_grants_runtime TEXT NOT NULL DEFAULT '',
	skill_grants_json TEXT NOT NULL DEFAULT '[]',
	model_override_source TEXT NOT NULL DEFAULT '',
	model_override_provider_key TEXT NOT NULL DEFAULT '',
	model_override_model_key TEXT NOT NULL DEFAULT '',
	model_override_runtime TEXT NOT NULL DEFAULT '',
	model_override_cli_model TEXT NOT NULL DEFAULT '',
	reasoning_effort_override TEXT NOT NULL DEFAULT '',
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
				`CREATE INDEX idx_agents_department_id ON agents(department_id)`,
				`CREATE INDEX idx_agents_parent_agent_id ON agents(parent_agent_id)`,
				`CREATE UNIQUE INDEX uniq_agents_sync_id ON agents(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE memories (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_kind TEXT NOT NULL,
	owner_id BIGINT NOT NULL DEFAULT 0,
	summary TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	prev_summary TEXT NOT NULL DEFAULT '',
	prev_detail TEXT NOT NULL DEFAULT '',
	pinned BOOLEAN NOT NULL DEFAULT 0,
	state TEXT NOT NULL DEFAULT 'normal',
	creator_kind TEXT NOT NULL,
	creator_agent_id BIGINT NOT NULL DEFAULT 0,
	creator_session_id BIGINT NOT NULL DEFAULT 0,
	change_action TEXT NOT NULL,
	change_actor_kind TEXT NOT NULL,
	change_agent_id BIGINT NOT NULL DEFAULT 0,
	change_session_id BIGINT NOT NULL DEFAULT 0,
	changed_at BIGINT NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0,
	updatetime BIGINT NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_memories_owner ON memories(owner_kind, owner_id, state)`,
				`CREATE INDEX idx_memories_changed_at ON memories(changed_at)`,
				`CREATE UNIQUE INDEX uniq_memories_sync_id ON memories(sync_id) WHERE sync_id != ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return tx.Exec(`INSERT INTO agents (
	name, description, avatar_color, system_badge,
	department_id, prompt_json, tools_json,
	status, createtime, updatetime, sync_id
)
SELECT
	'CEO 助手', '默认入口 · 不可删除', 'agent-1', 'DEFAULT',
	0, '[]', '[{"key":"org","enabled":true}]',
	1, CAST(strftime('%s','now') AS INTEGER) * 1000, CAST(strftime('%s','now') AS INTEGER) * 1000, ?`,
				agent_entity.DefaultAgentSyncID).Error
		},
	}
}
