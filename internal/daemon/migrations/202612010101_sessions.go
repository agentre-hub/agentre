package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010101 是 agentred 首发基线(两份,按领域划分)的第一份:会话与转录。
//
// 第一条语句建 daemon_sessions:首发前的每一份 agentred 库里都有它,所以拿旧库启动会在
// 这里直接失败,旧表、旧数据和迁移记录都不变。建表语句一律不带 IF NOT EXISTS——
// 静默跳过会让旧库「启动成功」却跑在半旧的结构上。
//
// daemon_sessions——会话表。行身份是自增的 id:库里每一张表的行身份都是一个与业务取值无关
// 的数字(同一条约定见 desktop 的 internal/bootstrap 与 entity 的
// TestEveryEntityHasAutoIncrementIDPrimaryKey)。对话身份全局唯一,落在
// ux_daemon_sessions_conversation_id 这个唯一索引上——session_repo.Upsert 的
// ON CONFLICT (conversation_id) 认的就是它。
// peer_fingerprint 是普通列,做来源标注与授权收窄用(session_repo 的读路径按它收窄),
// 并单独建索引把「列出某个对端的会话、按最近活动倒序」那条查询接住。agent_id 是对端
// (桌面端)本地的数字 agent 主键,原样透传保存。不含「等待输入」列——那是 running 之上的
// 实时叠加,不落库(R11)。
// 「某会话最新的 seq」以转录表自己的 MAX(seq)为唯一真相源,不在会话表重复维护游标。
// provider_key / model_key / reasoning_effort 与 cli_model_mode / cli_model 是会话级覆盖的
// 镜像,只供显示,执行路径不读它们;取值词表由发起端把关,不在 DDL 上加 CHECK——档位表会
// 随后端能力演进,写死在表结构里改一次要重写整张表。cli_model_mode / cli_model 是 CLI 三态
// 选择,空串表示跟随 Agent——列上的 DEFAULT 已经把这句话说完。
//
// 下面三条索引接住会话列表三条主要读路径(规格 2026-09-11「数据库性能」):
//   - idx_daemon_sessions_lifecycle_last (lifecycle_state, last_message_at DESC, id DESC)
//     接住 ListAllByLifecycle / CountByLifecycle 与 ListByPeerLifecycle /
//     CountByPeerLifecycle 的 `peer_fingerprint = ? AND lifecycle_state = ?`(无统计信息的
//     规划器会把等值条件挪到这条索引上——可接受:同时在跑的会话本来就是个小集合)。
//   - idx_daemon_sessions_createtime (createtime) 接住 ListCreatedSince 的下界扫描;它不带
//     排序列,因为该查询已经不再排序。
//   - idx_daemon_sessions_last (last_message_at DESC, id DESC) 接住 ListAll / CountAll 的
//     全表最近排序(ORDER BY last_message_at DESC, id DESC)。
//
// chat_messages / chat_message_blocks / chat_frame_seqs 是消息行 + 块行 + 帧台账——规格
// 2026-09-05 决策 1 / 8 / 9。DDL 逐字取自桌面端(migrations/202612010105_sessions.go):
// 两个宿主共用同一份实体(transcript_entity)与仓储(transcript_repo)代码,表结构错一格就是
// 同一行代码在两台机器上写出两种结果。两个进程各一个库,所以这里是**复制 DDL** 而不是共享
// 一张表;两边形状是否真的一致由 transcript_parity_test.go 盯着。
// turn_trigger 排在消息表最后不是随手放的:桌面端那张表的列序如此。
func migration202612010101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE daemon_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL,
	peer_fingerprint TEXT NOT NULL,
	agent_id INTEGER NOT NULL DEFAULT 0,
	cwd TEXT NOT NULL DEFAULT '',
	backend_type TEXT NOT NULL DEFAULT '',
	lifecycle_state TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	agent_sync_id TEXT NOT NULL DEFAULT '',
	provider_session_id TEXT NOT NULL DEFAULT '',
	engine_profile_sync_id TEXT NOT NULL DEFAULT '',
	provider_key TEXT NOT NULL DEFAULT '',
	model_key TEXT NOT NULL DEFAULT '',
	reasoning_effort TEXT NOT NULL DEFAULT '',
	cli_model_mode TEXT NOT NULL DEFAULT '',
	cli_model TEXT NOT NULL DEFAULT '',
	project_sync_id TEXT NOT NULL DEFAULT '',
	createtime INTEGER NOT NULL DEFAULT 0,
	last_message_at INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_daemon_sessions_conversation_id
	ON daemon_sessions (conversation_id)`,
				`CREATE INDEX idx_daemon_sessions_peer_fingerprint
	ON daemon_sessions (peer_fingerprint, last_message_at)`,
				`CREATE INDEX idx_daemon_sessions_lifecycle_last
	ON daemon_sessions (lifecycle_state, last_message_at DESC, id DESC)`,
				`CREATE INDEX idx_daemon_sessions_createtime
	ON daemon_sessions (createtime)`,
				`CREATE INDEX idx_daemon_sessions_last
	ON daemon_sessions (last_message_at DESC, id DESC)`,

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
				`CREATE UNIQUE INDEX ux_chat_message_blocks_message_idx
	ON chat_message_blocks(message_id, idx)`,
				`CREATE INDEX idx_chat_message_blocks_tool_call
	ON chat_message_blocks(tool_call_id, type, message_id) WHERE tool_call_id != ''`,
				`CREATE INDEX idx_chat_message_blocks_type_message
	ON chat_message_blocks(type, message_id)`,

				`CREATE TABLE chat_frame_seqs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id INTEGER NOT NULL,
	message_id INTEGER NOT NULL,
	block_idx INTEGER NOT NULL,
	ordinal INTEGER NOT NULL,
	seq INTEGER NOT NULL
)`,
				`CREATE UNIQUE INDEX ux_chat_frame_seqs_session_seq
	ON chat_frame_seqs(session_id, seq)`,
				`CREATE INDEX idx_chat_frame_seqs_session_frame
	ON chat_frame_seqs(session_id, message_id, block_idx, ordinal)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
