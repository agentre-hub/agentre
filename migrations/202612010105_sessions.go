package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010105 建会话域：会话、消息、块、对端帧编号台账、待删除、派发记录、看板任务
// 关联、工作目录。
//
// chat_messages / chat_message_blocks / chat_frame_seqs 与 agentred 一侧
// （internal/daemon/migrations）逐列同形，由 transcript_parity_test.go 钉住。
//
// chat_sessions 的 forked_from_* 与 pending_fork_* 是分支会话的来源与首轮待派生的位置，只在建档时
// 写一次，不在 sessionUpdateWhitelist 里。title_source 记标题来源（"" / "initial" = 首句占位，
// "auto" = 自动生成，"custom" = 用户改名后锁定），只用来防覆盖。
//
// session_dispatches 与 session_issue_links 随账号同步，因此按对话标识而不是本机主键认会话（账号里
// 的会话本机可以没有）。派发状态叫 run_status，status 是软删标记。关联的唯一约束只管存活的行：
// 取消之后可以马上再关联。
func migration202612010105() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010105",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE chat_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL DEFAULT '',
	agent_id INTEGER NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	agent_status TEXT NOT NULL DEFAULT 'idle',
	last_message_at INTEGER NOT NULL DEFAULT 0,
	provider_session_id TEXT NOT NULL DEFAULT '',
	project_id INTEGER NOT NULL DEFAULT 0,
	purpose TEXT NOT NULL DEFAULT '',
	last_read_at INTEGER NOT NULL DEFAULT 0,
	context_window INTEGER NOT NULL DEFAULT 0,
	permission_mode TEXT NOT NULL DEFAULT '',
	permission_mode_at_launch TEXT NOT NULL DEFAULT '',
	cli_model_mode TEXT NOT NULL DEFAULT '',
	cli_model TEXT NOT NULL DEFAULT '',
	provider_key TEXT NOT NULL DEFAULT '',
	model_key TEXT NOT NULL DEFAULT '',
	reasoning_effort TEXT NOT NULL DEFAULT '',
	engine_profile_id INTEGER NOT NULL DEFAULT 0,
	exec_device_id BIGINT NOT NULL DEFAULT 0,
	exec_device_fingerprint TEXT NOT NULL DEFAULT '',
	event_cursor BIGINT NOT NULL DEFAULT 0,
	cwd TEXT NOT NULL DEFAULT '',
	memory_snapshot TEXT NOT NULL DEFAULT '',
	memory_snapshot_taken BOOLEAN NOT NULL DEFAULT 0,
	forked_from_session_id BIGINT NOT NULL DEFAULT 0,
	forked_from_message_id BIGINT NOT NULL DEFAULT 0,
	forked_from_title TEXT NOT NULL DEFAULT '',
	pending_fork_provider_session_id TEXT NOT NULL DEFAULT '',
	pending_fork_anchor TEXT NOT NULL DEFAULT '',
	title_source TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_chat_sessions_conversation_id ON chat_sessions(conversation_id)`,
				`CREATE INDEX idx_chat_sessions_agent_status_last ON chat_sessions(agent_id, status, last_message_at)`,
				`CREATE INDEX idx_chat_sessions_status_last ON chat_sessions(status, last_message_at DESC, id DESC)`,
				`CREATE INDEX idx_chat_sessions_project_status_last ON chat_sessions(project_id, status, last_message_at DESC, id DESC)`,
				`CREATE INDEX idx_chat_sessions_device_status_last ON chat_sessions(exec_device_id, status, last_message_at DESC, id DESC)`,
				`CREATE INDEX idx_chat_sessions_status_created ON chat_sessions(status, createtime, id)`,

				`CREATE TABLE chat_messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id INTEGER NOT NULL,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	prompt_tokens INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_input_tokens INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	first_token_ms INTEGER NOT NULL DEFAULT 0,
	tokens_per_sec REAL NOT NULL DEFAULT 0,
	fork_anchor TEXT NOT NULL DEFAULT '',
	error_text TEXT NOT NULL DEFAULT '',
	seq INTEGER NOT NULL DEFAULT 0,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	turn_trigger TEXT NOT NULL DEFAULT ''
)`,
				`CREATE INDEX idx_chat_messages_session_seq
ON chat_messages(session_id, seq)`,

				`CREATE TABLE chat_message_blocks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
	idx INTEGER NOT NULL,
	type TEXT NOT NULL DEFAULT '',
	tool_call_id TEXT NOT NULL DEFAULT '',
	codec INTEGER NOT NULL DEFAULT 0,
	data BLOB NOT NULL
)`,
				`CREATE UNIQUE INDEX ux_chat_message_blocks_message_idx ON chat_message_blocks(message_id, idx)`,
				`CREATE INDEX idx_chat_message_blocks_tool_call ON chat_message_blocks(tool_call_id, type, message_id) WHERE tool_call_id != ''`,
				`CREATE INDEX idx_chat_message_blocks_type_message ON chat_message_blocks(type, message_id)`,

				`CREATE TABLE chat_frame_seqs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id INTEGER NOT NULL,
	message_id INTEGER NOT NULL,
	block_idx INTEGER NOT NULL,
	ordinal INTEGER NOT NULL,
	seq INTEGER NOT NULL
)`,
				`CREATE UNIQUE INDEX ux_chat_frame_seqs_session_seq ON chat_frame_seqs(session_id, seq)`,
				`CREATE INDEX idx_chat_frame_seqs_session_frame ON chat_frame_seqs(session_id, message_id, block_idx, ordinal)`,

				`CREATE TABLE chat_pending_deletes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL,
	target TEXT NOT NULL,
	machine_fingerprint TEXT NOT NULL DEFAULT '',
	device_id BIGINT NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_chat_pending_deletes_conversation_target ON chat_pending_deletes(conversation_id, target)`,

				`CREATE TABLE session_dispatches (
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
				`CREATE INDEX ix_session_dispatches_dispatcher ON session_dispatches(dispatcher_conversation_id)`,
				`CREATE INDEX ix_session_dispatches_dispatched ON session_dispatches(dispatched_conversation_id)`,
				`CREATE UNIQUE INDEX uniq_session_dispatches_sync_id ON session_dispatches(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE session_issue_links (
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
				`CREATE UNIQUE INDEX uniq_session_issue_links_pair ON session_issue_links(conversation_id, issue_id) WHERE status = 1`,
				`CREATE INDEX ix_session_issue_links_conversation ON session_issue_links(conversation_id)`,
				`CREATE INDEX ix_session_issue_links_issue ON session_issue_links(issue_id)`,
				`CREATE UNIQUE INDEX uniq_session_issue_links_sync_id ON session_issue_links(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE session_work_roots (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id INTEGER NOT NULL,
	path TEXT NOT NULL,
	worktree TEXT NOT NULL DEFAULT '',
	removed_at BIGINT NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_session_work_roots_session_path ON session_work_roots(session_id, path)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
