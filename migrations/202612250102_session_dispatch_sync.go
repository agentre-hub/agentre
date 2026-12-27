package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612250102 让会话派发记录随账号同步(spec 2026-12-22-app-panels「关联」):两端按对话
// 标识认会话,加上软删标记、上传状态与同步元数据,列含义见
// session_dispatch_entity.SessionDispatch。派发状态从 status 改叫 run_status,status 是软删标记。
//
// SQLite 不能就地去掉带索引的列,所以重建表。已有的记录搬过来照常显示,但不给同步标识:只有新
// 产生的才上传。会话已删的不搬。
func migration202612250102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612250102",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE session_dispatches_next (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dispatcher_conversation_id TEXT NOT NULL DEFAULT '',
	dispatched_conversation_id TEXT NOT NULL DEFAULT '',
	method TEXT NOT NULL,
	task TEXT NOT NULL DEFAULT '',
	isolated INTEGER NOT NULL DEFAULT 0,
	run_status TEXT NOT NULL DEFAULT 'queued',
	reply_message_id INTEGER NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0,
	finishtime BIGINT NOT NULL DEFAULT 0,
	remote INTEGER NOT NULL DEFAULT 0,
	dispatcher_saved INTEGER NOT NULL DEFAULT 0,
	dispatched_saved INTEGER NOT NULL DEFAULT 0,
	sync_pending INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`INSERT INTO session_dispatches_next
	(id, dispatcher_conversation_id, dispatched_conversation_id, method, task, isolated, run_status, reply_message_id, createtime, finishtime)
SELECT d.id, a.conversation_id, b.conversation_id, d.method, d.task, d.isolated, d.status, d.reply_message_id, d.createtime, d.finishtime
FROM session_dispatches d
JOIN chat_sessions a ON a.id = d.dispatcher_session_id AND a.status = 1
JOIN chat_sessions b ON b.id = d.dispatched_session_id AND b.status = 1`,
				`DROP TABLE session_dispatches`,
				`ALTER TABLE session_dispatches_next RENAME TO session_dispatches`,
				`CREATE INDEX ix_session_dispatches_dispatcher ON session_dispatches(dispatcher_conversation_id)`,
				`CREATE INDEX ix_session_dispatches_dispatched ON session_dispatches(dispatched_conversation_id)`,
				`CREATE UNIQUE INDEX uniq_session_dispatches_sync_id ON session_dispatches(sync_id) WHERE sync_id != ''`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
