package session_repo_test

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// TestSessionRepo_Upsert_WritesRowAndIsRepeatable 覆盖「会话开始时建行」:一轮执行
// 起手时把这条对话写进 daemon_sessions,同一对话再起一轮时更新同一行而不是撞主键报错
// —— conversation_id 在整个会话生命周期里复用,第二轮报错会让清单从此缺这条会话。
//
// 冲突目标是否真的落在库上那个主键约束上,这一层**看不见**:testutils.Database 是
// MySQL 方言 + sqlmock,GORM 把 OnConflict 渲染成不带列名的 ON DUPLICATE KEY UPDATE,
// 对面也没有 schema。那一格由 daemon_test.go 的真库用例守着。
func TestSessionRepo_Upsert_WritesRowAndIsRepeatable(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	row := &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1", AgentID: 7,
		Cwd: "/work", BackendType: "claudecode", LifecycleState: "running",
	}

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `daemon_sessions`.*ON DUPLICATE KEY UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Upsert(ctx, row))
	assert.NotZero(t, row.Createtime, "建行时间必须被填上")
	assert.NotZero(t, row.LastMessageAt)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `daemon_sessions`.*ON DUPLICATE KEY UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Upsert(ctx, row), "同一会话的第二轮必须更新同一行,不能撞主键")

	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_UpdateLifecycle_TouchesOnlyThatPeersRow 覆盖生命周期迁移:轮末
// running→idle 只改这一条 (对端, 对话) —— conversation_id 已经全局唯一,对端指纹留在
// 条件里是授权:一个对端推不动另一个对端名下那条会话的生命周期。
func TestSessionRepo_UpdateLifecycle_TouchesOnlyThatPeersRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `daemon_sessions` SET `last_message_at`=\\?,`lifecycle_state`=\\? WHERE peer_fingerprint = \\? AND conversation_id = \\?").
		WithArgs(sqlmock.AnyArg(), "idle", "peerA", "s1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateLifecycle(ctx, "peerA", "s1", "idle"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListByPeer_ScopedToCaller 覆盖清单查询的对端限定(R16):SQL 必须
// 带上 peer_fingerprint 条件,否则一个对端能看见另一个对端的会话。
func TestSessionRepo_ListByPeer_ScopedToCaller(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "agent_id", "cwd", "backend_type", "lifecycle_state", "title", "agent_sync_id", "provider_session_id", "createtime", "last_message_at"}).
		AddRow("peerA", "s1", 7, "/work", "claudecode", "running", "fix the bug", "01HXsync000000000000000000", "claude-abc123", 100, 200).
		AddRow("peerA", "s2", 8, "/other", "codex", "idle", "", "", "", 100, 150)
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? ORDER BY last_message_at DESC, id DESC").
		WithArgs("peerA").
		WillReturnRows(rows)

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "s1", got[0].ConversationID)
	assert.Equal(t, "claudecode", got[0].BackendType)
	assert.Equal(t, "running", got[0].LifecycleState)
	assert.Equal(t, int64(7), got[0].AgentID)
	assert.Equal(t, "fix the bug", got[0].Title)
	assert.Equal(t, "01HXsync000000000000000000", got[0].AgentSyncID)
	assert.Equal(t, "claude-abc123", got[0].ProviderSessionID)
	assert.Empty(t, got[1].Title, "调用方没报这些字段时如实留空")
	assert.Empty(t, got[1].AgentSyncID)
	assert.Empty(t, got[1].ProviderSessionID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListAll_ReturnsRowsAcrossPeers covers claimed-daemon visibility:
// account authorization is decided above the repository, so this deliberately has
// no peer filter while retaining the unchanged composite session primary key.
func TestSessionRepo_ListAll_ReturnsRowsAcrossPeers(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "agent_id", "cwd", "backend_type", "lifecycle_state", "title", "agent_sync_id", "provider_session_id", "createtime", "last_message_at"}).
		AddRow("peerA", "s1", 7, "/work", "claudecode", "running", "", "", "", 100, 200).
		AddRow("peerB", "s1", 8, "/other", "codex", "idle", "", "", "", 100, 150)
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` ORDER BY last_message_at DESC, id DESC").WillReturnRows(rows)

	got, err := repo.ListAll(ctx, session_repo.ListFilter{}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, devicefp.Initiator("peerA"), got[0].PeerFingerprint)
	assert.Equal(t, devicefp.Initiator("peerB"), got[1].PeerFingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListByPeer_PagesWithLimitAndOffset 覆盖分页下推:机器轴一打开就把
// 整台机器的会话全取回来,是「查看全部」卡住的根 —— 页大小必须走进 SQL,而不是取回
// 全部再在内存里切。
func TestSessionRepo_ListByPeer_PagesWithLimitAndOffset(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "lifecycle_state"}).
		AddRow("peerA", "s3", "idle")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? ORDER BY last_message_at DESC, id DESC LIMIT \\? OFFSET \\?").
		WithArgs("peerA", 1, 2).
		WillReturnRows(rows)

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{}, 2, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s3", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListByPeer_UnpagedWhenNoLimit 覆盖 limit<=0 的那一档:协议允许
// 「不分页」(不带 limit),那一档不该退化成 LIMIT 0 把清单筛空。
func TestSessionRepo_ListByPeer_UnpagedWhenNoLimit(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "lifecycle_state"}).
		AddRow("peerA", "s1", "idle")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? ORDER BY last_message_at DESC, id DESC$").
		WithArgs("peerA").
		WillReturnRows(rows)

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_CountByPeer_SharesTheListFilter 覆盖组头那个 N:它必须和清单收同
// 一个 keyword,否则「查看全部 44」下面挂着的是另一批行。
func TestSessionRepo_CountByPeer_SharesTheListFilter(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND title LIKE \\?").
		WithArgs("peerA", "%bug%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(44))

	got, err := repo.CountByPeer(ctx, "peerA", session_repo.ListFilter{Keyword: "bug"})
	require.NoError(t, err)
	assert.Equal(t, int64(44), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListAll_PagesAcrossPeers 覆盖账号可见性那一支同样分页:登录后的
// daemon 走的是 ListAll,不分页的话机器轴照旧把整台机器搬回来。
func TestSessionRepo_ListAll_PagesAcrossPeers(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "lifecycle_state"}).
		AddRow("peerB", "s9", "idle")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` ORDER BY last_message_at DESC, id DESC LIMIT \\? OFFSET \\?").
		WithArgs(1, 20).
		WillReturnRows(rows)

	got, err := repo.ListAll(ctx, session_repo.ListFilter{}, 20, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, devicefp.Initiator("peerB"), got[0].PeerFingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_CountAll_SharesTheListFilter 同 CountByPeer,只是跨对端那一支。
func TestSessionRepo_CountAll_SharesTheListFilter(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `daemon_sessions` WHERE title LIKE \\?").
		WithArgs("%bug%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))

	got, err := repo.CountAll(ctx, session_repo.ListFilter{Keyword: "bug"})
	require.NoError(t, err)
	assert.Equal(t, int64(7), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListByPeerLifecycle_ScopesToStateAndPeer 覆盖「这台机器此刻在跑
// 什么」:设备卡片上那三个数此前是把整份清单拉过去在浏览器里数出来的。数它们不该
// 需要清单,而正在跑的那几条本来就是个小集合 —— 按生命周期取,并且有上界。
func TestSessionRepo_ListByPeerLifecycle_ScopesToStateAndPeer(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "lifecycle_state"}).
		AddRow("peerA", "s1", "running")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND lifecycle_state = \\? ORDER BY last_message_at DESC, id DESC LIMIT \\?").
		WithArgs("peerA", "running", 200).
		WillReturnRows(rows)

	got, err := repo.ListByPeerLifecycle(ctx, "peerA", "running", 200)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s1", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListAllByLifecycle_SpansPeers 覆盖账号可见性那一支:登录后的
// daemon 上,这三个数说的是整台机器,不只是调用方自己那个对端。
func TestSessionRepo_ListAllByLifecycle_SpansPeers(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "lifecycle_state"}).
		AddRow("peerB", "s2", "running")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE lifecycle_state = \\? ORDER BY last_message_at DESC, id DESC LIMIT \\?").
		WithArgs("running", 200).
		WillReturnRows(rows)

	got, err := repo.ListAllByLifecycle(ctx, "running", 200)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, devicefp.Initiator("peerB"), got[0].PeerFingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Find_ScopedToPeer 覆盖单条查询同样带对端限定:调用方拿它判断
// 「这条会话是不是我的」,只按会话 id 查会让跨对端接管在 SQL 层就成立。
func TestSessionRepo_Find_ScopedToPeer(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "backend_type", "lifecycle_state", "title", "agent_sync_id", "provider_session_id"}).
		AddRow("peerA", "s1", "claudecode", "running", "fix the bug", "01HXsync000000000000000000", "claude-abc123")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND conversation_id = \\?").
		WithArgs("peerA", "s1", 1).
		WillReturnRows(rows)

	got, err := repo.Find(ctx, "peerA", "s1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "claudecode", got.BackendType)
	assert.Equal(t, "fix the bug", got.Title)
	assert.Equal(t, "01HXsync000000000000000000", got.AgentSyncID)
	assert.Equal(t, "claude-abc123", got.ProviderSessionID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Find_NotFound 覆盖未命中:按 (nil, nil) 返回,让调用方按「不是我的
// 会话」处理,而不是把 gorm.ErrRecordNotFound 当成 I/O 故障往客户端冒泡。
func TestSessionRepo_Find_NotFound(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions`").
		WithArgs("peerA", "nope", 1).
		WillReturnError(gorm.ErrRecordNotFound)

	got, err := repo.Find(ctx, "peerA", "nope")
	require.NoError(t, err)
	assert.Nil(t, got, "record-not-found should map to (nil, nil)")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_FindByConversation_IsNotScopedToAPeer 覆盖按对话找行:账号鉴权的调用方
// (server)删除时没点名发起端,它要找到这条对话**属于哪个对端**,条件里因此只有
// conversation_id —— 带上调用方指纹就又回到「删 0 行却报成功」。
func TestSessionRepo_FindByConversation_IsNotScopedToAPeer(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "backend_type"}).
		AddRow("peer-desktop", "s1", "claudecode")
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE conversation_id = \\? ORDER BY").
		WithArgs("s1", 1).
		WillReturnRows(rows)

	got, err := repo.FindByConversation(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, devicefp.Initiator("peer-desktop"), got.PeerFingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_FindByConversation_NotFound 覆盖未命中:(nil, nil),删除据此按
// 「这一端已经没有这条对话」幂等返回成功,而不是把 ErrRecordNotFound 当成故障。
func TestSessionRepo_FindByConversation_NotFound(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE conversation_id = \\?").
		WithArgs("nope", 1).
		WillReturnError(gorm.ErrRecordNotFound)

	got, err := repo.FindByConversation(ctx, "nope")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_InterruptAll_SweepsEveryNonTerminalRow 覆盖 R10 的启动清扫:
// daemon 启动时把**全部对端**的非终态会话一次改成已中断。条件必须是
// 「lifecycle_state <> interrupted」而不是按对端或按会话枚举 —— 重启时 daemon 内存里
// 一条会话都没有,没有可枚举的来源。
//
// 决策 5(用户决定):启动清扫不是「活动」,只写 lifecycle_state,不再碰
// last_message_at —— 否则一次重启会把所有被中断会话的最后活动时刻拍平到同一毫秒,
// 抹掉它们真实的活动顺序(要求 7)。
func TestSessionRepo_InterruptAll_SweepsEveryNonTerminalRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `daemon_sessions` SET `lifecycle_state`=\\? WHERE lifecycle_state <> \\?").
		WithArgs("interrupted", "interrupted").
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	n, err := repo.InterruptAll(ctx, "interrupted")
	require.NoError(t, err)
	assert.Equal(t, int64(3), n, "受影响行数要回给调用方,启动日志据此说明清扫了几条")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_CountByLifecycle_CountsOnlyThatState 覆盖 `agentred status` 的
// 「活跃会话数」:它数的是库里此刻停在某个生命周期上的行(daemon 自己记的那份真相),
// 一次 COUNT 拿到,而不是把行全查出来在内存里数。
//
// 这一列曾经答的是一张没有任何写入方的内存表,于是有轮次在跑时也恒印 0 —— 读的人
// 据此以为自己的会话没了。
func TestSessionRepo_CountByLifecycle_CountsOnlyThatState(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `daemon_sessions` WHERE lifecycle_state = \\?").
		WithArgs("running").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	n, err := repo.CountByLifecycle(ctx, "running")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Delete_ScopedToThatPeersRow 覆盖整条会话的删除:只删这一条
// (对端, 会话),并交回真的删了几行。不带对端指纹的 DELETE 会把别的机器上同号的
// 那条会话一起抹掉 —— 会话 id 是各客户端本地自增的,重号是常态。
func TestSessionRepo_Delete_ScopedToThatPeersRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND conversation_id = \\?").
		WithArgs("peerA", "s1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	deleted, err := repo.Delete(ctx, "peerA", "s1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Delete_MissingRowIsNotAnError 覆盖重复删除:会话行早就不在时删掉
// 零行、不报错。报错会让调用方(server 那条删除待办)永远重放同一条指令。
func TestSessionRepo_Delete_MissingRowIsNotAnError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND conversation_id = \\?").
		WithArgs("peerA", "gone").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	deleted, err := repo.Delete(ctx, "peerA", "gone")
	require.NoError(t, err)
	assert.Zero(t, deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Upsert_LeavesTheSessionModelTargetAlone 是一条**纪律守卫**:
// provider_key / model_key 绝不能出现在 Upsert 的赋值列里。
//
// Upsert 在**每一轮起手**都会跑,携带的是当轮 RunParams 里的元数据。会话级
// ModelTarget 不在 RunParams 里,一旦它进了赋值列,每轮起手都会拿零值把用户轮中
// 刚选好的模型冲回「跟随 Agent 绑定」——而且是静默的。桌面端 chat_entity 的
// ModelKey 注释写的是同一条纪律的另一半(「普通 Session Save 必须 Omit 这一列」)。
//
// 断言方式是把整段赋值列钉死并锚到行尾:多出任何一列都匹配不上。
func TestSessionRepo_Upsert_LeavesTheSessionModelTargetAlone(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("ON DUPLICATE KEY UPDATE `agent_id`=VALUES\\(`agent_id`\\),`cwd`=VALUES\\(`cwd`\\)," +
		"`backend_type`=VALUES\\(`backend_type`\\),`lifecycle_state`=VALUES\\(`lifecycle_state`\\)," +
		"`title`=VALUES\\(`title`\\),`agent_sync_id`=VALUES\\(`agent_sync_id`\\)," +
		"`project_sync_id`=VALUES\\(`project_sync_id`\\)," +
		"`provider_session_id`=VALUES\\(`provider_session_id`\\),`last_message_at`=VALUES\\(`last_message_at`\\)$").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Upsert(ctx, &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1", BackendType: "claudecode",
		LifecycleState: "running",
		// 就算调用方糊里糊涂带上了它们,也不该被写进去。
		ProviderKey: "should-not-be-assigned", ModelKey: "should-not-be-assigned",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestDaemonSessionEntity_PlainUpdatesNeverRewriteLastMessageAt 守 decision 10 的
// 那句主张:「会话最后活动时刻」改名成 last_message_at 之后,GORM 把 UpdatedAt 认作
// 行更新时刻、在每一次写入上自动改写它的陷阱随之消失——防御不再需要
// autoUpdateTime:false 之类的标注,因为招来它的那个名字没有了。
//
// 这一格是会话清单的排序键与「最后活动」的唯一真相源(线格式
// SessionSummary.last_message_at)。任何一次不指名它的普通更新都顶掉它,清单顺序就
// 会被一次改模型、一次改标题这样的非活动写入打乱。断言用锚到行尾的赋值列:多出
// 任何一列(尤其是自动补上的时刻列)都匹配不上。
func TestDaemonSessionEntity_PlainUpdatesNeverRewriteLastMessageAt(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `daemon_sessions` SET `cwd`=\\? WHERE peer_fingerprint = \\? AND conversation_id = \\?").
		WithArgs("/work", "peerA", "s1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := db.Ctx(ctx).Model(&session_repo.DaemonSession{}).
		Where("peer_fingerprint = ? AND conversation_id = ?", "peerA", "s1").
		Updates(map[string]any{"cwd": "/work"}).Error
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Upsert_CarriesProjectSyncID 覆盖「会话发起那一刻就记下项目」。
//
// 此前 agentred 只存 cwd,项目归属由服务端按 (指纹, cwd) 反推(agent_sessions 决策
// 12)。日活跃统计要按项目分组,而它走的是一条**不上行任何路径**的纯计数通道 ——
// 反推那条路在那里用不了。项目因此必须在发起时随会话落库。
//
// 它和 title / agent_sync_id 同批:每轮起手携带当轮的值、幂等覆盖,所以既要出现在
// 插入列里,也要出现在冲突更新列里 —— 只插不更新的话,会话换了项目就再也改不回来。
func TestSessionRepo_Upsert_CarriesProjectSyncID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `daemon_sessions`.*`project_sync_id`.*ON DUPLICATE KEY UPDATE.*`project_sync_id`").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Upsert(ctx, &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1",
		Cwd: "/work", BackendType: "claudecode", LifecycleState: "running",
		ProjectSyncID: "prj-9",
	}))

	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── 清单的关键词收窄 ────────────────────────────────────────────────────────
//
// session.list 此前把这台机器上的全部会话整份回传。对端（浏览器的机器轴、桌面端的
// 机器组）真正要的往往只是其中几条,整份拉回去再筛既费带宽也把无关会话的标题送了出去。
// 收窄放在**这一层**而不是调用方: daemon 手上只有 title(它存的是 agent_sync_id /
// project_sync_id, 没有名字), 匹配口径因此只有一条,不必每个调用方各写一遍。

func TestSessionRepo_ListByPeer_NarrowsByKeyword(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	// 对端限定必须**仍在**: 关键词是额外收窄,不是换一条查询。
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND title LIKE \\? ESCAPE '\\\\' ORDER BY last_message_at DESC, id DESC").
		WithArgs("peerA", "%happy%").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "title"}).
			AddRow("peerA", "s1", "看看happy是怎么实现中继的"))

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{Keyword: "happy"}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s1", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepo_ListAll_NarrowsByKeyword(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE title LIKE \\? ESCAPE '\\\\' ORDER BY last_message_at DESC, id DESC").
		WithArgs("%happy%").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id", "title"}).
			AddRow("peerB", "s9", "happy path"))

	got, err := repo.ListAll(ctx, session_repo.ListFilter{Keyword: "happy"}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepo_List_KeywordEscapesWildcards(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	// 不转义的话「100%」会退化成「1、0、0 加任意后缀」—— 搜得越具体命中越宽。
	mock.ExpectQuery("title LIKE").
		WithArgs("peerA", "%100\\%\\_a\\\\b%").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}))

	_, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{Keyword: `100%_a\b`}, 0, 0)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── 清单的点名收窄 ──────────────────────────────────────────────────────────
//
// 调用方常常已经知道自己要哪几条对话。点名因此下推成一段 IN:conversation_id 是库上
// 的一条 UNIQUE 约束,IN 走的是索引点查;而取回整份再在内存里 find 一遍,是这台机器
// 上有几千条对话时最贵的那一次白读。

func TestSessionRepo_ListByPeer_NarrowsByConversationIDs(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	// 对端限定必须**仍在**: 点名是额外收窄,不是换一条查询 —— 少了它,一个对端就能
	// 点名读到另一个对端名下那条会话的标题。
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND conversation_id IN \\(\\?,\\?\\) ORDER BY last_message_at DESC, id DESC").
		WithArgs("peerA", "s2", "s5").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}).AddRow("peerA", "s2"))

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{ConversationIDs: []string{"s2", "s5"}}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s2", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 关键词与点名叠加时两段收窄都要发出去:少发一段,清单就宽于调用方要的那几条。
func TestSessionRepo_ListByPeer_CombinesKeywordAndConversationIDs(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND title LIKE \\? ESCAPE '\\\\' AND conversation_id IN \\(\\?\\) ORDER BY last_message_at DESC, id DESC").
		WithArgs("peerA", "%happy%", "s2").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}).AddRow("peerA", "s2"))

	got, err := repo.ListByPeer(ctx, "peerA",
		session_repo.ListFilter{Keyword: "happy", ConversationIDs: []string{"s2"}}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_CountByPeer_SharesTheConversationIDNarrowing 钉死「N 与清单同条件」
// 的另一半: 点名之后 COUNT 也必须收同一段 IN,否则「查看全部 N」报的是整台机器的条数。
func TestSessionRepo_CountByPeer_SharesTheConversationIDNarrowing(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `daemon_sessions` WHERE peer_fingerprint = \\? AND conversation_id IN \\(\\?\\)").
		WithArgs("peerA", "s2").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	got, err := repo.CountByPeer(ctx, "peerA", session_repo.ListFilter{ConversationIDs: []string{"s2"}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号可见性那一支同样要收窄: 登录后的 daemon 走的是 ListAll / CountAll,漏掉这一支
// 就等于「一登录,点名收窄就静默失效」—— 而控制台恰恰跑在这一支上。
func TestSessionRepo_ListAll_NarrowsByConversationIDs(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE conversation_id IN \\(\\?\\) ORDER BY last_message_at DESC, id DESC").
		WithArgs("s9").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}).AddRow("peerB", "s9"))

	got, err := repo.ListAll(ctx, session_repo.ListFilter{ConversationIDs: []string{"s9"}}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s9", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepo_CountAll_SharesTheConversationIDNarrowing(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `daemon_sessions` WHERE conversation_id IN \\(\\?\\)").
		WithArgs("s9").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	got, err := repo.CountAll(ctx, session_repo.ListFilter{ConversationIDs: []string{"s9"}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 空名单 = 没点名,不发 IN。发一段空 IN 会把整份清单筛成 0 条 —— 在调用方那里读起来
// 是「这台机器上一条会话都没有」。
func TestSessionRepo_List_EmptyConversationIDsEmitNoIn(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? ORDER BY last_message_at DESC, id DESC$").
		WithArgs("peerA").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}).AddRow("peerA", "s1"))

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{ConversationIDs: []string{}}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepo_List_BlankKeywordEmitsNoLike(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	// 全空白与「没给关键词」等价: 一个只按了空格的搜索框不该把整台机器筛空。
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE peer_fingerprint = \\? ORDER BY last_message_at DESC, id DESC$").
		WithArgs("peerA").
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "conversation_id"}).AddRow("peerA", "s1"))

	got, err := repo.ListByPeer(ctx, "peerA", session_repo.ListFilter{Keyword: "   "}, 0, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_SetReasoningEffort_WritesTheEmptyStringToo 覆盖会话级思考力度这
// 一格镜像列的落库(规格 2026-09-01「agentred 侧的会话行」)。
//
// 断言两件事:①条件同时带对端指纹与对话 id —— 指纹是授权,一个对端改不动另一个对端
// 名下那条会话;②空串是**要写下去的值**(改回跟随后端配置)。用 map 而不是结构体正是
// 为了后者:结构体零值会被 GORM 当成「没设」跳过,跳过就等于这次改动没发生。
func TestSessionRepo_SetReasoningEffort_WritesTheEmptyStringToo(t *testing.T) {
	for _, effort := range []string{"xhigh", ""} {
		t.Run("effort="+effort, func(t *testing.T) {
			ctx, _, mock := testutils.Database(t)
			repo := session_repo.NewSession()

			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `daemon_sessions` SET `last_message_at`=\\?,`reasoning_effort`=\\? WHERE peer_fingerprint = \\? AND conversation_id = \\?").
				WithArgs(sqlmock.AnyArg(), effort, "peerA", "s1").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			rows, err := repo.SetReasoningEffort(ctx, "peerA", "s1", effort)
			require.NoError(t, err)
			assert.Equal(t, int64(1), rows)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestSessionRepo_SetReasoningEffort_ReportsNoRowsForAnUnknownSession:本机没有这条
// 会话时交出 0 行 —— 上层据此报错而不是折成成功(handlers.SessionReasoningEffortHandlers)。
func TestSessionRepo_SetReasoningEffort_ReportsNoRowsForAnUnknownSession(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `daemon_sessions` SET").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	rows, err := repo.SetReasoningEffort(ctx, "peerA", "missing", "high")
	require.NoError(t, err)
	assert.Zero(t, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Upsert_LeavesTheSessionReasoningEffortAlone 是与 ModelTarget 那条
// 同款的**纪律守卫**:reasoning_effort 绝不能出现在 Upsert 的赋值列里。
//
// Upsert 每一轮起手都跑,携带的是当轮 RunParams 里的元数据;会话级力度不在其中,
// 一旦它进了赋值列,每轮起手都会拿零值把用户刚选好的档位静默冲回「跟随后端配置」。
func TestSessionRepo_Upsert_LeavesTheSessionReasoningEffortAlone(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("ON DUPLICATE KEY UPDATE `agent_id`=VALUES\\(`agent_id`\\),`cwd`=VALUES\\(`cwd`\\)," +
		"`backend_type`=VALUES\\(`backend_type`\\),`lifecycle_state`=VALUES\\(`lifecycle_state`\\)," +
		"`title`=VALUES\\(`title`\\),`agent_sync_id`=VALUES\\(`agent_sync_id`\\)," +
		"`project_sync_id`=VALUES\\(`project_sync_id`\\)," +
		"`provider_session_id`=VALUES\\(`provider_session_id`\\),`last_message_at`=VALUES\\(`last_message_at`\\)$").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Upsert(ctx, &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1", BackendType: "claudecode",
		LifecycleState: "running",
		// 就算调用方糊里糊涂带上了它,也不该被写进去。
		ReasoningEffort: "should-not-be-assigned",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListCreatedSince_HasNoOrderBy 覆盖活跃统计那条读路径的收窄
// (handlers.ActivityHandlers.ActivityRollup 是唯一调用方,取回的行只喂进
// activityrollup.Aggregate 按天/维度计数,从不依赖行的返回顺序)。
//
// 带上 ORDER BY 的话,EXPLAIN 在 SCAN 之外还多一次 TEMP B-TREE 排序(要求 21),而
// 排序结果没有任何消费者读它,所以不写 ORDER BY,也不补一支索引去满足一个不存在的
// 契约。
func TestSessionRepo_ListCreatedSince_HasNoOrderBy(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"conversation_id", "createtime"}).
		AddRow("s1", 500)
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions` WHERE createtime >= \\?$").
		WithArgs(int64(400)).
		WillReturnRows(rows)

	got, err := repo.ListCreatedSince(ctx, 400)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s1", got[0].ConversationID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_ListCreatedSince_ZeroFloorReadsWholeTable 覆盖「不设下界」那一档:
// sinceDay 为空时调用方传 0,读的是整张表,不该发一段永真的 WHERE。
func TestSessionRepo_ListCreatedSince_ZeroFloorReadsWholeTable(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	rows := sqlmock.NewRows([]string{"conversation_id", "createtime"}).
		AddRow("s1", 500)
	mock.ExpectQuery("SELECT \\* FROM `daemon_sessions`$").
		WillReturnRows(rows)

	got, err := repo.ListCreatedSince(ctx, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSessionRepo_Upsert_PinsTheEngineProfileSyncIDFirstWriteWins 钉住「引擎配置只钉一次」。
//
// 一条会话建立时按哪份账号配置跑,此后就一直是那份。Upsert 每轮起手都跑,携带的是当轮
// 请求点名的配置:它只能把空值补上,不能改写已有的值,也不能把空值写下去。
// 真正的语义(库上的 ON CONFLICT 表达式)由 daemon_test.go 的真库用例守着 —— 这里是
// SQL 形状的守卫:空值那一轮**根本不碰**这一列。
func TestSessionRepo_Upsert_PinsTheEngineProfileSyncIDFirstWriteWins(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_repo.NewSession()

	mock.ExpectBegin()
	mock.ExpectExec("ON DUPLICATE KEY UPDATE.*`engine_profile_sync_id`=CASE WHEN engine_profile_sync_id = '' THEN excluded.engine_profile_sync_id ELSE engine_profile_sync_id END$").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Upsert(ctx, &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1", BackendType: "codex",
		LifecycleState: "running", EngineProfileSyncID: "eng-readonly",
	}))

	// 空值:赋值列里没有 engine_profile_sync_id,库里那份保持不动。
	mock.ExpectBegin()
	mock.ExpectExec("ON DUPLICATE KEY UPDATE `agent_id`=VALUES\\(`agent_id`\\),.*`last_message_at`=VALUES\\(`last_message_at`\\)$").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Upsert(ctx, &session_repo.DaemonSession{
		PeerFingerprint: "peerA", ConversationID: "s1", BackendType: "codex",
		LifecycleState: "running",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}
