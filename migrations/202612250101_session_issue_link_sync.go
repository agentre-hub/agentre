package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612250101 让会话 ↔ 任务关联随账号同步(spec 2026-12-22-app-panels「关联」):按对话
// 标识认会话而不是本机主键(账号里的会话本机可以没有),加上 status 与同步元数据,列含义见
// session_issue_link_entity.SessionIssueLink。
//
// SQLite 不能就地去掉带索引的列,所以重建表。已有的关联原样搬过来并各给一个同步标识,登录后
// 照常上传;会话已删的不搬。唯一约束只管存活的行:取消之后可以马上再关联。
func migration202612250101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612250101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE session_issue_links_next (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL,
	issue_id INTEGER NOT NULL,
	status INTEGER NOT NULL DEFAULT 1,
	createtime BIGINT NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`INSERT INTO session_issue_links_next (id, conversation_id, issue_id, createtime, sync_id)
SELECT l.id, s.conversation_id, l.issue_id, l.createtime, lower(hex(randomblob(16)))
FROM session_issue_links l JOIN chat_sessions s ON s.id = l.session_id AND s.status = 1`,
				`DROP TABLE session_issue_links`,
				`ALTER TABLE session_issue_links_next RENAME TO session_issue_links`,
				`CREATE UNIQUE INDEX uniq_session_issue_links_pair ON session_issue_links(conversation_id, issue_id) WHERE status = 1`,
				`CREATE INDEX ix_session_issue_links_conversation ON session_issue_links(conversation_id)`,
				`CREATE INDEX ix_session_issue_links_issue ON session_issue_links(issue_id)`,
				`CREATE UNIQUE INDEX uniq_session_issue_links_sync_id ON session_issue_links(sync_id) WHERE sync_id != ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
