package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140201 建审阅模块的六张表：审阅、轮次动态、对话串、评论、清单标记与
// 仅本地的附件缓存状态表（spec docs/specs/2026-12-10-local-branch-review.md）。
//
// 前五张表是账号级同步对象，六列 SyncMeta 与其余账号级表同名同型，同步标识的唯一
// 索引必须是 `WHERE sync_id != ”` 的部分索引——本仓 DDL 的 sync_id 一律 not null
// default ”，没有这一步多行空标识会互撞。
//
// reviews.id 就是桌面端本机编号 #N（与看板任务一致，只在这台机器上有意义、不进
// 同步载荷）。业务状态列叫 review_status，与本表的本地可见性 status 区分开。
// review_attachments 仅记录本机磁盘上的附件上传/重试与引用时刻，不同步。
func migration202612140201() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140201",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE reviews (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL DEFAULT '',
	source_branch TEXT NOT NULL DEFAULT '',
	base_branch TEXT NOT NULL DEFAULT '',
	origin_kind TEXT NOT NULL DEFAULT '',
	origin_agent_id INTEGER NOT NULL DEFAULT 0,
	origin_agent_sync_id TEXT NOT NULL DEFAULT '',
	origin_conversation TEXT NOT NULL DEFAULT '',
	origin_title TEXT NOT NULL DEFAULT '',
	origin_device_fingerprint TEXT NOT NULL DEFAULT '',
	reviewers_json TEXT NOT NULL DEFAULT '',
	human_verdict TEXT NOT NULL DEFAULT '',
	human_verdict_round INTEGER NOT NULL DEFAULT 0,
	host_kind TEXT NOT NULL DEFAULT '',
	host_device_fingerprint TEXT NOT NULL DEFAULT '',
	host_path TEXT NOT NULL DEFAULT '',
	issue_id INTEGER NOT NULL DEFAULT 0,
	issue_sync_id TEXT NOT NULL DEFAULT '',
	review_status TEXT NOT NULL DEFAULT 'pending',
	"round" INTEGER NOT NULL DEFAULT 0,
	head_sha TEXT NOT NULL DEFAULT '',
	approved_head TEXT NOT NULL DEFAULT '',
	merged_sha TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	upstream_state TEXT NOT NULL DEFAULT '',
	upstream_error TEXT NOT NULL DEFAULT '',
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
				`CREATE UNIQUE INDEX uniq_reviews_sync_id ON reviews(sync_id) WHERE sync_id != ''`,
				`CREATE INDEX idx_reviews_project ON reviews(project_id, status, updatetime)`,
				`CREATE INDEX idx_reviews_issue ON reviews(issue_id, review_status)`,
				`CREATE INDEX idx_reviews_issue_sync_id ON reviews(issue_sync_id) WHERE issue_sync_id != ''`,
				`CREATE INDEX idx_reviews_origin_conversation ON reviews(origin_conversation)`,

				`CREATE TABLE review_activities (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	review_id INTEGER NOT NULL DEFAULT 0,
	kind TEXT NOT NULL DEFAULT '',
	actor_kind TEXT NOT NULL DEFAULT '',
	actor_agent_id INTEGER NOT NULL DEFAULT 0,
	actor_agent_sync_id TEXT NOT NULL DEFAULT '',
	at INTEGER NOT NULL DEFAULT 0,
	"round" INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	attachments_json TEXT NOT NULL DEFAULT '',
	checklist_json TEXT NOT NULL DEFAULT '',
	head_sha TEXT NOT NULL DEFAULT '',
	base_sha TEXT NOT NULL DEFAULT '',
	commits_json TEXT NOT NULL DEFAULT '',
	verdict TEXT NOT NULL DEFAULT '',
	comment_count INTEGER NOT NULL DEFAULT 0,
	thread_sync_ids_json TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	fix_agent_id INTEGER NOT NULL DEFAULT 0,
	fix_agent_sync_id TEXT NOT NULL DEFAULT '',
	to_agent_id INTEGER NOT NULL DEFAULT 0,
	to_agent_sync_id TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	merged_sha TEXT NOT NULL DEFAULT '',
	ok BOOLEAN NOT NULL DEFAULT 0,
	reason TEXT NOT NULL DEFAULT '',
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
				`CREATE UNIQUE INDEX uniq_review_activities_sync_id
ON review_activities(sync_id) WHERE sync_id != ''`,
				`CREATE INDEX idx_review_activities_review ON review_activities(review_id, status, at)`,

				`CREATE TABLE review_threads (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	review_id INTEGER NOT NULL DEFAULT 0,
	"round" INTEGER NOT NULL DEFAULT 0,
	anchor TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL DEFAULT '',
	attachment_sha256 TEXT NOT NULL DEFAULT '',
	side TEXT NOT NULL DEFAULT '',
	start_line INTEGER NOT NULL DEFAULT 0,
	end_line INTEGER NOT NULL DEFAULT 0,
	x REAL NOT NULL DEFAULT 0,
	y REAL NOT NULL DEFAULT 0,
	item_id TEXT NOT NULL DEFAULT '',
	snippet TEXT NOT NULL DEFAULT '',
	resolved BOOLEAN NOT NULL DEFAULT 0,
	draft BOOLEAN NOT NULL DEFAULT 0,
	chat_reply_conversation TEXT NOT NULL DEFAULT '',
	chat_reply_message TEXT NOT NULL DEFAULT '',
	chat_reply_agent_id INTEGER NOT NULL DEFAULT 0,
	chat_reply_agent_sync_id TEXT NOT NULL DEFAULT '',
	chat_reply_at INTEGER NOT NULL DEFAULT 0,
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
				`CREATE UNIQUE INDEX uniq_review_threads_sync_id
ON review_threads(sync_id) WHERE sync_id != ''`,
				`CREATE INDEX idx_review_threads_review ON review_threads(review_id, status, draft, resolved)`,
				`CREATE INDEX idx_review_threads_anchor ON review_threads(review_id, anchor, path, start_line)`,

				`CREATE TABLE review_comments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	review_id INTEGER NOT NULL DEFAULT 0,
	thread_id INTEGER NOT NULL DEFAULT 0,
	actor_kind TEXT NOT NULL DEFAULT '',
	actor_agent_id INTEGER NOT NULL DEFAULT 0,
	actor_agent_sync_id TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL DEFAULT '',
	attachments_json TEXT NOT NULL DEFAULT '',
	to_agents_json TEXT NOT NULL DEFAULT '',
	delivered_conversation TEXT NOT NULL DEFAULT '',
	delivered_queue_id TEXT NOT NULL DEFAULT '',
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
				`CREATE UNIQUE INDEX uniq_review_comments_sync_id
ON review_comments(sync_id) WHERE sync_id != ''`,
				`CREATE INDEX idx_review_comments_review ON review_comments(review_id, status, createtime)`,
				`CREATE INDEX idx_review_comments_thread ON review_comments(thread_id)`,

				`CREATE TABLE review_marks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	review_id INTEGER NOT NULL DEFAULT 0,
	"round" INTEGER NOT NULL DEFAULT 0,
	item_id TEXT NOT NULL DEFAULT '',
	actor_kind TEXT NOT NULL DEFAULT '',
	actor_agent_id INTEGER NOT NULL DEFAULT 0,
	actor_agent_sync_id TEXT NOT NULL DEFAULT '',
	mark TEXT NOT NULL DEFAULT '',
	draft BOOLEAN NOT NULL DEFAULT 0,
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
				`CREATE UNIQUE INDEX uniq_review_marks_sync_id
ON review_marks(sync_id) WHERE sync_id != ''`,
				`CREATE INDEX idx_review_marks_review_round ON review_marks(review_id, status, "round", item_id)`,

				`CREATE TABLE review_attachments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	sha256 TEXT NOT NULL UNIQUE,
	size INTEGER NOT NULL DEFAULT 0,
	mime TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'local',
	upload_error TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	next_retry_at INTEGER NOT NULL DEFAULT 0,
	last_referenced_at INTEGER NOT NULL DEFAULT 0,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_review_attachments_state ON review_attachments(state, next_retry_at)`,
				`CREATE INDEX idx_review_attachments_referenced ON review_attachments(last_referenced_at)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
