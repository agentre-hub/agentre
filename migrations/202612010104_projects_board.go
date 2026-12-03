package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
)

// migration202612010104 是首发基线的第四份：项目与看板 —— 项目、项目成员、项目位置、
// 看板任务、标签与任务标签。
//
// 建完后 seed 五个内置标签（issue_entity.BuiltinLabelNames 那一份目录与它那套确定性
// 同步标识）；项目、任务本身都不 seed。
func migration202612010104() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010104",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	parent_id INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	color TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL,
	local_path_missing BOOLEAN NOT NULL DEFAULT 0,
	default_device_fingerprint TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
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
				`CREATE INDEX idx_projects_parent_sort
ON projects(parent_id, status, sort_order, id)`,
				`CREATE UNIQUE INDEX uniq_projects_sync_id
ON projects(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE project_agents (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	agent_id INTEGER NOT NULL,
	joined_at INTEGER NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0,
	UNIQUE (project_id, agent_id)
)`,
				`CREATE INDEX idx_project_agents_agent_id ON project_agents(agent_id)`,
				`CREATE UNIQUE INDEX uniq_project_agents_sync_id
ON project_agents(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE project_locations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL,
	device_id TEXT NOT NULL DEFAULT '',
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
				`CREATE UNIQUE INDEX uniq_project_locations_proj_fingerprint
	ON project_locations(project_id, device_fingerprint) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_project_locations_sync_id
ON project_locations(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE issues (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'open',
	agent_status TEXT NOT NULL DEFAULT 'idle',
	stage TEXT NOT NULL DEFAULT 'todo',
	position REAL NOT NULL DEFAULT 0,
	assignee_agent_id INTEGER NOT NULL DEFAULT 0,
	engine_profile_id INTEGER NOT NULL DEFAULT 0,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	llm_provider_key TEXT NOT NULL DEFAULT '',
	llm_model_key TEXT NOT NULL DEFAULT '',
	session_id INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT 'manual',
	closed_at INTEGER NOT NULL DEFAULT 0,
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
				`CREATE INDEX idx_issues_state ON issues(status, state, updatetime)`,
				`CREATE INDEX idx_issues_project ON issues(project_id, status)`,
				`CREATE INDEX idx_issues_board ON issues(status, stage, position)`,
				`CREATE INDEX idx_issues_session_id ON issues(session_id)`,
				`CREATE INDEX idx_issues_assignee_agent_id ON issues(assignee_agent_id)`,
				`CREATE UNIQUE INDEX uniq_issues_sync_id ON issues(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE labels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	tone TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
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
				`CREATE UNIQUE INDEX uniq_labels_name_active ON labels(name) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_labels_sync_id ON labels(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE issue_labels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	issue_id INTEGER NOT NULL,
	label_id INTEGER NOT NULL,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0,
	UNIQUE (issue_id, label_id)
)`,
				`CREATE INDEX idx_issue_labels_label ON issue_labels(label_id)`,
				`CREATE UNIQUE INDEX uniq_issue_labels_sync_id ON issue_labels(sync_id) WHERE sync_id != ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}

			for _, seed := range []struct {
				name string
				tone string
				ord  int
			}{
				{"bug", "red", 1},
				{"critical", "red_solid", 2},
				{"docs", "gray", 3},
				{"feature", "green", 4},
				{"refactor", "steel", 5},
			} {
				if err := tx.Exec(`INSERT INTO labels (name, tone, sort_order, status, createtime, updatetime, sync_id)
VALUES (?, ?, ?, 1, CAST(strftime('%s','now') AS INTEGER) * 1000, CAST(strftime('%s','now') AS INTEGER) * 1000, ?)`,
					seed.name, seed.tone, seed.ord, issue_entity.SeedLabelSyncID(seed.name)).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
