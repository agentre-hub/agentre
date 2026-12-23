package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	agentblocks "github.com/cago-frame/agents/agent/blocks"
	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	"github.com/cago-frame/cago/configs"

	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/notifier"
	"github.com/agentre-hub/agentre/internal/daemon/relaytransport"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentredipc"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/internal/pkg/sqlitesnap"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	desktopmigrations "github.com/agentre-hub/agentre/migrations"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// TestDaemon_OpensOwnDatabaseAndRunsMigrations 覆盖任务目标的第一句:agentred
// 启动时在 DataDir(=AgentredDataDir())下开库并跑自己的迁移。
func TestDaemon_OpensOwnDatabaseAndRunsMigrations(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{DataDir: dir})
	require.NoError(t, err)

	dbPath := filepath.Join(dir, "agentred.db")
	if _, statErr := os.Stat(dbPath); statErr != nil {
		t.Fatalf("sqlite file %s missing: %v", dbPath, statErr)
	}
	require.NotNil(t, d.db)
	assert.True(t, d.db.Migrator().HasTable("daemon_sessions"))
	// 决策 9/11/18:时间戳随工作区惯例叫 createtime、「会话最后活动时刻」叫
	// last_message_at(它唯一的消费方就是会话摘要的那一格)。转录表随桌面端同名。
	assert.True(t, d.db.Migrator().HasTable("chat_messages"))
	assert.True(t, d.db.Migrator().HasTable("chat_message_blocks"))
	for table, columns := range map[string][]string{
		"daemon_sessions": {"createtime", "last_message_at"},
		"chat_messages":   {"createtime", "updatetime"},
	} {
		for _, column := range columns {
			assert.True(t, d.db.Migrator().HasColumn(table, column), "column %s.%s must exist", table, column)
		}
	}
	for table, columns := range map[string][]string{
		"daemon_sessions": {"created_at", "updated_at"},
		"chat_messages":   {"created_at", "updated_at"},
	} {
		for _, column := range columns {
			assert.False(t, d.db.Migrator().HasColumn(table, column), "legacy column %s.%s must not exist", table, column)
		}
	}
}

// 用量账本的两张表(spec 2026-12-22-token-usage「记录规则」)由两个宿主各建一份,却用同一份
// usage_entity / usage_repo 代码读写:漂一格,就是同一笔用量在两台机器上记成两样。agentred 的 DDL
// 逐字取自桌面端,所以直接比建表与建索引语句。
func TestDaemon_UsageLedgerTablesMatchTheDesktopOnes(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	desktop, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "agentre.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, desktopmigrations.RunMigrations(desktop))

	for _, table := range []string{"usage_records", "usage_baselines"} {
		ddl := func(gdb *gorm.DB) []string {
			var stmts []string
			require.NoError(t, gdb.Raw(
				`SELECT sql FROM sqlite_master WHERE tbl_name = ? AND sql IS NOT NULL ORDER BY type, name`, table).Scan(&stmts).Error)
			for i := range stmts {
				stmts[i] = strings.Join(strings.Fields(stmts[i]), " ")
			}
			return stmts
		}
		want := ddl(desktop)
		require.NotEmpty(t, want, "桌面端没有 %s:守卫看的是一张没人建的表", table)
		assert.Equal(t, want, ddl(d.db), "%s 在两个宿主上不同形", table)
	}
}

// primaryKeyColumns 按 PRAGMA table_info 报的 pk 序号取出这张表的主键列(升序)。
//
// 它问的是**真实库上的约束**而不是 GORM 结构体上的 tag:换主键那一批改动里,只有真库
// 能告诉你 ON CONFLICT 的目标列还落不落在一个 PK / UNIQUE 上 —— 仓储的 sqlmock 单测
// 按 SQL 文本匹配,对面根本没有 schema,这类回归它天生看不见(见 session_repo.Upsert)。
func primaryKeyColumns(t *testing.T, gdb *gorm.DB, table string) []string {
	t.Helper()
	var rows []struct {
		Name string `gorm:"column:name"`
		PK   int    `gorm:"column:pk"`
	}
	require.NoError(t, gdb.Raw("SELECT name, pk FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", table).
		Scan(&rows).Error)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Name)
	}
	return out
}

// TestDaemon_MigrationsGiveTheSessionALocalKeyAndTheDesktopTranscriptTables 钉死转录
// 存储的两处 schema 事实(规格 2026-09-05 决策 9 / 1):
//
//   - daemon_sessions 的行身份是本地数字主键 id,与全局标识 conversation_id 是两件事 ——
//     共用的消息实体按数字主键挂靠转录。身份只按 conversation_id 认人,Upsert 的冲突
//     目标也是它(下一条用例在真库上钉住)。
//   - 转录落在与桌面端同形的三张表里,同一段内容只有这一种存储形态。
func TestDaemon_MigrationsGiveTheSessionALocalKeyAndTheDesktopTranscriptTables(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	assert.Equal(t, []string{"id"}, primaryKeyColumns(t, d.db, "daemon_sessions"))
	assert.True(t, d.db.Migrator().HasColumn("daemon_sessions", "conversation_id"))
	assert.True(t, d.db.Migrator().HasColumn("daemon_sessions", "peer_fingerprint"),
		"peer_fingerprint 必须保留为普通列(来源标注与授权)")
	for _, table := range []string{"chat_messages", "chat_message_blocks", "chat_frame_seqs"} {
		assert.True(t, d.db.Migrator().HasTable(table), "转录表 %s 必须建出来", table)
	}
}

// TestDaemon_SessionUpsertStaysIdempotentOnTheNewKey 在**真库**上钉住换主键那一批
// 改动里最容易漏的一格:Upsert 的 ON CONFLICT 目标列必须跟着主键一起换。
//
// SQLite 要求冲突目标逐字落在一个 PK / UNIQUE 约束上,否则每一次起手都在运行期报
// 「ON CONFLICT clause does not match any PRIMARY KEY or UNIQUE constraint」——
// 会话从此一条也建不成。session_repo 的单测是 sqlmock + MySQL 方言,GORM 在那边把
// OnConflict 渲染成不带列名的 ON DUPLICATE KEY UPDATE,对面又没有 schema,所以这类
// 回归**只有真库看得见**。
func TestDaemon_SessionUpsertStaysIdempotentOnTheNewKey(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	conversationID, err := conversationid.New()
	require.NoError(t, err)
	ctx := dbpkg.WithContextDB(context.Background(), d.db)

	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "peerA", PeerSessionID: conversationID,
		BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning, Title: "第一轮",
	}))
	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "peerA", PeerSessionID: conversationID,
		BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning, Title: "第二轮",
	}), "同一条对话的第二轮起手必须更新同一行,而不是撞主键或落在一个不存在的约束上")

	rows, err := d.sessionStore.List(ctx, "peerA", handlers.SessionListFilter{}, 0, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1, "同一条对话只能有一行")
	assert.Equal(t, "第二轮", rows[0].Title, "冲突分支必须真的更新了那一行")

	// 引擎配置同步 ID 在**真库**上先到先得:第一条非空值落下后,之后每轮起手的
	// Upsert(哪怕带着另一个值、或带着空值)都不能改写或清空它 —— 一条会话从不换配置。
	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "peerA", PeerSessionID: conversationID,
		BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
		EngineProfileSyncID: "eng-first",
	}))
	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "peerA", PeerSessionID: conversationID,
		BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
		EngineProfileSyncID: "eng-second",
	}))
	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "peerA", PeerSessionID: conversationID,
		BackendType: "claudecode", LifecycleState: wire.SessionLifecycleRunning,
	}))
	rows, err = d.sessionStore.List(ctx, "peerA", handlers.SessionListFilter{}, 0, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "eng-first", rows[0].EngineProfileSyncID,
		"先落下的引擎配置同步 ID 是这条会话的钉住值,后续 Upsert 既不能改写也不能清空它")
}

// TestDaemon_DatabaseUsesWALSoCatchUpReadsDoNotStallTheStreamingWriter 钉死开库方式的
// 可观察后果:转录的写是**轮内每个定稿时刻一次** checkpoint 事务,而 session.pull 的补齐读是一段
// 持续着的读事务。回滚日志模式下读事务持 SHARED 锁,写事务提交要 EXCLUSIVE —— 写者只能
// 在 5s busy timeout 上干等,等不到就报 database is locked,那条通知既不落库也不推送(R3)。
// WAL 下读写各走一份快照,互不阻塞。
func TestDaemon_DatabaseUsesWALSoCatchUpReadsDoNotStallTheStreamingWriter(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, ctx, d.sessionStore, "peerA", "s1", wire.SessionLifecycleIdle)
	require.NoError(t, seedTranscriptTurn(ctx, d, "s1", "first"))

	// 补齐侧:一次翻页拉取是一段开着的读 —— 游标没读完,它的读锁(WAL 下是读快照)就
	// 一直持有着。用游标而不是 d.db.Begin() 建模:库以 _txlock=immediate 打开,Begin
	// 当场取写锁,那建模的是另一个写者,不是读者。
	cursor, err := d.db.Model(&transcript_entity.Message{}).Rows()
	require.NoError(t, err)
	t.Cleanup(func() { _ = cursor.Close() })
	require.True(t, cursor.Next(), "种子那一轮落了两行,游标停在第一行上仍是一段在飞的读")

	// 流式侧:同一时刻的下一条通知必须照常落库。
	done := make(chan error, 1)
	go func() { done <- seedTranscriptTurn(ctx, d, "s1", "second") }()
	select {
	case appendErr := <-done:
		require.NoError(t, appendErr, "补齐读在飞时,流式转录仍必须落得进库")
	case <-time.After(2 * time.Second):
		t.Fatal("streaming append is stuck behind an open catch-up read — the daemon database must be opened in WAL mode")
	}
}

// Given agentred 自己开的库上一个先读后写的事务(取号就是这个形状:SELECT MAX(seq) → INSERT);
// When  它读完之后、写之前,另一条连接提交了一次写入;
// Then  这个事务照样提交成功,另一次写入也落了库。
//
// 默认的 deferred 事务读时只拿快照,写时才升级取锁;快照已经过期的升级 SQLite 不走
// busy handler,当场报 database is locked —— 流式取号与补齐编号撞在一起时,那一批帧
// 就取不到号、发不出去。immediate 事务在 BEGIN 时就取写锁,另一个写者排队等它。
func TestDaemon_GivenReadThenWriteTx_WhenAnotherConnCommitsInBetween_ThenBothCommit(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	const sessionID = 1
	other := make(chan error, 1)
	txErr := d.db.Transaction(func(tx *gorm.DB) error {
		var latest int64
		if err := tx.Model(&transcript_repo.FrameSeqRow{}).Where("session_id = ?", sessionID).
			Select("COALESCE(MAX(seq), 0)").Scan(&latest).Error; err != nil {
			return err
		}
		go func() {
			other <- d.db.Create(&transcript_repo.FrameSeqRow{SessionID: sessionID, MessageID: 2, Seq: 100}).Error
		}()
		// 读写互不排队时另一个写者转眼就提交完;要排队时它得等本事务提交,这里就不再等它。
		select {
		case otherErr := <-other:
			other <- otherErr
		case <-time.After(200 * time.Millisecond):
		}
		return tx.Create(&transcript_repo.FrameSeqRow{SessionID: sessionID, MessageID: 1, Seq: latest + 1}).Error
	})
	require.NoError(t, txErr, "读与写之间别的连接提交了写入,先读后写的事务仍必须提交成功")
	require.NoError(t, <-other, "排队的那次写入也必须落库")

	var count int64
	require.NoError(t, d.db.Model(&transcript_repo.FrameSeqRow{}).Where("session_id = ?", sessionID).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

// TestDaemon_DatabaseUsesSynchronousNormalSoCommitsDoNotFsync 钉死 daemon 库的
// synchronous 档位。
//
// 这个库的写侧是轮内每个定稿时刻一次 checkpoint 事务。SQLite 默认 synchronous=FULL,
// 在 WAL 下意味着**每次提交都 fsync WAL** —— 实测每次提交约 603µs,NORMAL 档约
// 213µs。WAL + NORMAL 仍然崩溃安全:进程崩溃不损坏数据库,只在断电/内核崩溃时可能丢
// 最后若干已提交事务 —— 这个取舍与 internal/bootstrap/cago.go 的 sqliteDSN 同源。
func TestDaemon_DatabaseUsesSynchronousNormalSoCommitsDoNotFsync(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	// 1 = NORMAL。用 Raw 直接问库,而不是断言 DSN 字符串 —— DSN 只是手段,
	// 「连接上真的生效了」才是这条测试要守的东西。
	var synchronous int
	require.NoError(t, d.db.Raw("PRAGMA synchronous").Scan(&synchronous).Error)
	require.Equal(t, 1, synchronous,
		"agentred 库必须以 synchronous=NORMAL 打开,否则每次提交都要 fsync 一次 WAL")
}

// TestDaemon_DatabaseCapsTheWALFileAfterCheckpoint 钉死 daemon 库的 journal_size_limit。
//
// SQLite 默认不限 -wal 文件大小:检查点把 WAL 并回主库后文件本身并不缩小,一段长补齐
// 读撑住检查点期间累积的 WAL 会一直留在磁盘上(桌面端实测 1.38 GB,见
// internal/bootstrap/cago.go 的 sqliteDSN)。设为 64 MiB 后,检查点写完就把 -wal 截回
// 这个上限以内。
func TestDaemon_DatabaseCapsTheWALFileAfterCheckpoint(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	// 用 Raw 直接问连接,而不是断言 DSN 字符串 —— pragma 是逐连接生效的,「连接上真的
	// 生效了」才是这条测试要守的东西。
	var limit int64
	require.NoError(t, d.db.Raw("PRAGMA journal_size_limit").Scan(&limit).Error)
	require.Equal(t, int64(64<<20), limit,
		"agentred 库必须带 journal_size_limit=64MiB 打开,否则检查点之后 -wal 文件不会缩回")
}

// TestDaemon_NewRegistersTranscriptRepo 回归:New 是 agentred 的组装根,必须像
// internal/bootstrap/cago.go 在 RunMigrations 之后注入仓储默认实现那样,把转录仓储的
// GORM 实现注册进去。不注册的话 transcript_repo.Message() 永远是 nil,一轮执行的
// 落块路径一调就 nil panic。
func TestDaemon_NewRegistersTranscriptRepo(t *testing.T) {
	prev := transcript_repo.Message()
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
	transcript_repo.RegisterMessage(nil)

	_, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)

	assert.NotNil(t, transcript_repo.Message(), "New must register the transcript repo implementation")
}

// TestDaemon_NewFailsWhenDatabaseUnusable 错误路径:库文件存在但不是合法 SQLite 时,
// New 必须带上下文报错返回,而不是揣着一个跑不了迁移的句柄继续启动。
func TestDaemon_NewFailsWhenDatabaseUnusable(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agentred.db"), []byte("not a sqlite file"), 0o600))

	d, err := New(Options{DataDir: dir})
	require.Error(t, err)
	assert.Nil(t, d)
}

// TestDaemon_DatabaseHandlesAreIsolatedPerInstance 回归:两个不同 DataDir 的
// Daemon 各自开的是物理上独立的 SQLite 文件——用两个 Daemon 各自写一段转录,确认
// 经由各自 db.WithContextDB(ctx, d.db) 注入的 ctx 互不可见对方的数据(会捕捉「实际
// 打开的库路径没跟着 DataDir 走」这类 bug,例如两者都落到同一个硬编码/共享路径)。
func TestDaemon_DatabaseHandlesAreIsolatedPerInstance(t *testing.T) {
	d1, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	d2, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)

	require.NotNil(t, d1.db)
	require.NotNil(t, d2.db)
	assert.NotSame(t, d1.db, d2.db, "each Daemon must own its own *gorm.DB handle")

	ctx1 := dbpkg.WithContextDB(context.Background(), d1.db)
	seedSession(t, ctx1, d1.sessionStore, "peer", "s1", wire.SessionLifecycleIdle)
	require.NoError(t, seedTranscriptTurn(ctx1, d1, "s1", "only in d1"))

	ctx2 := dbpkg.WithContextDB(context.Background(), d2.db)
	var rows []*transcript_entity.Message
	require.NoError(t, dbpkg.Ctx(ctx2).Find(&rows).Error)
	assert.Empty(t, rows, "writing through d1's handle must not be visible through d2's handle")
}

func TestDaemon_GivenLoggedInAccount_WhenRelayConnectsAndReconnects_ThenPullsEngineSnapshotEachTime(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) {
		s.AccountID = "account-1"
		s.AccountServerURL = "pending"
		s.Credential = state.AccountCredential{AccessToken: "device-token"}
	})
	require.NoError(t, st.Save())

	upgrader := websocket.Upgrader{}
	relayConnections := make(chan *websocket.Conn, 2)
	var snapshotPulls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer device-token", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/v1/relay/daemon":
			conn, upgradeErr := upgrader.Upgrade(w, r, nil)
			if upgradeErr != nil {
				t.Errorf("upgrade relay: %v", upgradeErr)
				return
			}
			relayConnections <- conn
			for {
				if _, _, readErr := conn.ReadMessage(); readErr != nil {
					return
				}
			}
		case "/v1/engine/snapshot":
			pull := snapshotPulls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"providers":[{"provider_key":"provider-%d","name":"P-%d","type":"anthropic","base_url":"","default_model_key":"","models":[]}],"engine_profiles":[],"cli_paths":[]}`, pull, pull)
		case "/v1/devices":
			// Task 7 shares this same relay-(re)connect hook for direct-credential
			// reconciliation; this test only cares about the engine-snapshot pull.
			writeDeviceListResponse(t, w, nil)
		case syncwire.PathDeviceFacts:
			// The same hook reports this device's facts on every (re)connect;
			// accepted and ignored — this test only counts snapshot pulls.
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	// 设备情况的运行时探测换成立即返回的假探测:真探测去跑本机 PATH 上的 CLI,耗时随机器
	// 负载漂移,决定了上报落在测试结束之前还是之后——这条测试不该看运气。
	d, err := New(Options{
		DataDir: dir, AccountServerURL: server.URL,
		DeviceFactsRuntimes: func(context.Context) []syncwire.RuntimeFact { return nil },
	})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	require.NotNil(t, d.engineSnapshot)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d.startEngineSnapshotPulls(ctx)
	hubDone := make(chan error, 1)
	go func() { hubDone <- d.hub.Run(ctx) }()

	var first *websocket.Conn
	select {
	case first = <-relayConnections:
	case <-time.After(2 * time.Second):
		t.Fatal("initial relay connection was not established")
	}
	require.Eventually(t, func() bool { return snapshotPulls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, first.Close())

	select {
	case second := <-relayConnections:
		t.Cleanup(func() { _ = second.Close() })
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not reconnect")
	}
	require.Eventually(t, func() bool {
		return snapshotPulls.Load() == 2 && d.state.Snapshot().LLMProviders["provider-2"].Name == "P-2"
	}, 2*time.Second, 10*time.Millisecond)
	providers := d.state.Snapshot().LLMProviders
	assert.Contains(t, providers, "provider-2")
	assert.NotContains(t, providers, "provider-1", "the second complete snapshot deletes keys absent from it")

	cancel()
	select {
	case runErr := <-hubDone:
		require.NoError(t, runErr)
	case <-time.After(2 * time.Second):
		t.Fatal("hub link did not stop")
	}
}

// accountSyncVersionFrame 编一帧账号信号(sync_version),与 accountchan_svc 广播、
// internal/pkg/syncwire.DecodeAccountChannelFrame 解码的是同一份 WireFrame 编码。
func accountSyncVersionFrame(t *testing.T, version uint64) []byte {
	t.Helper()
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountSyncVersion{
				AccountSyncVersion: &agentrewire.AccountSyncVersion{Version: version},
			},
		}},
	})
	require.NoError(t, err)
	return payload
}

// TestDaemon_GivenAccountSignalOnTheReservedChannel_WhenReceived_ThenPullsEngineSnapshotWithoutTouchingTheRPCRegistry
// 是决策 13/14 在 agentred 这一侧的落地:账号信号经由中继连接上的保留通道
// (relaytransport.SignalChannelID)抵达。serveRelayChannels 不能把 mux.Accept()
// 交出的每一条通道都无差别地包成 protorpc.Conn 并起 Serve——那对保留通道是错的
// (它只出不进,服务端也不会在它上面完成鉴权),因此这条测试断言的是「保留通道的信号
// 触发了 Pull,而不是被当成一条新的 RPC 连接」。
func TestDaemon_GivenAccountSignalOnTheReservedChannel_WhenReceived_ThenPullsEngineSnapshotWithoutTouchingTheRPCRegistry(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) {
		s.AccountID = "account-1"
		s.AccountServerURL = "pending"
		s.Credential = state.AccountCredential{AccessToken: "device-token"}
	})
	require.NoError(t, st.Save())

	upgrader := websocket.Upgrader{}
	relayConn := make(chan *websocket.Conn, 1)
	var snapshotPulls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay/daemon":
			conn, upgradeErr := upgrader.Upgrade(w, r, nil)
			if upgradeErr != nil {
				t.Errorf("upgrade relay: %v", upgradeErr)
				return
			}
			relayConn <- conn
			for {
				if _, _, readErr := conn.ReadMessage(); readErr != nil {
					return
				}
			}
		case "/v1/engine/snapshot":
			pull := snapshotPulls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"providers":[{"provider_key":"provider-%d","name":"P-%d","type":"anthropic","base_url":"","default_model_key":"","models":[]}],"engine_profiles":[],"cli_paths":[]}`, pull, pull)
		case "/v1/devices":
			// Task 7 shares this same relay-(re)connect hook for direct-credential
			// reconciliation; this test only cares about the engine-snapshot pull.
			writeDeviceListResponse(t, w, nil)
		case syncwire.PathDeviceFacts:
			// The same hook reports this device's facts on every (re)connect;
			// accepted and ignored — this test only counts snapshot pulls.
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	// 同上一条:立即返回的假探测,上报时机不随机器负载漂移。
	d, err := New(Options{
		DataDir: dir, AccountServerURL: server.URL,
		DeviceFactsRuntimes: func(context.Context) []syncwire.RuntimeFact { return nil },
	})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d.startEngineSnapshotPulls(ctx)
	go func() { _ = d.hub.Run(ctx) }()
	go d.serveRelayChannels(ctx, d.mux)

	var conn *websocket.Conn
	select {
	case conn = <-relayConn:
	case <-time.After(2 * time.Second):
		t.Fatal("initial relay connection was not established")
	}
	// 连上那一刻已经触发过一次 relay_connected 的 Pull(既有行为,见上一条测试)——
	// 等它先落定,才能把接下来那一次 Pull 干净地归因于保留通道上的信号,而不是
	// 归因于「连接刚建好」这同一个原因。
	require.Eventually(t, func() bool { return snapshotPulls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope(relaytransport.SignalChannelID, accountSyncVersionFrame(t, 7))))

	require.Eventually(t, func() bool { return snapshotPulls.Load() == 2 }, 2*time.Second, 10*time.Millisecond,
		"the reserved-channel signal must trigger its own Pull")

	// 保留通道只出不进,而且服务端从不在它上面做 auth.pair/auth.connect 握手——如果
	// serveRelayChannels 把它误当成一条新的 RPC 连接去 Serve,协议不合法的流量不会让
	// 这条物理连接跳闸,但也绝不会再有第二次 Pull:断言「再来一帧同样的信号,Pull 数
	// 还会继续推进」,证明这条通道之后还在被正常当作信号源使用,而不是已经被判死。
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope(relaytransport.SignalChannelID, accountSyncVersionFrame(t, 8))))
	require.Eventually(t, func() bool { return snapshotPulls.Load() == 3 }, 2*time.Second, 10*time.Millisecond)
}

// leaseRevokedFrame 编一帧账号通道的租约吊销信号(account_lease_revoked)。
func leaseRevokedFrame(t *testing.T, providerKeys ...string) []byte {
	t.Helper()
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountLeaseRevoked{
				AccountLeaseRevoked: &agentrewire.AccountLeaseRevoked{ProviderKeys: providerKeys},
			},
		}},
	})
	require.NoError(t, err)
	return payload
}

// Given agentred 内存里有一份账号供应商的租约,When 账号通道送来点名这个供应商的吊销,
// Then 它立即被丢弃:下一次要用时重新申请,而不是把旧 key 继续用到过期;吊销不触发快照拉取。
func TestDaemon_GivenAHeldLease_WhenTheAccountChannelRevokesIt_ThenItIsDroppedAtOnce(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) {
		s.AccountID = "account-1"
		s.AccountServerURL = "pending"
		s.Credential = state.AccountCredential{AccessToken: "device-token"}
	})
	require.NoError(t, st.Save())

	upgrader := websocket.Upgrader{}
	relayConn := make(chan *websocket.Conn, 1)
	var snapshotPulls, leaseRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay/daemon":
			conn, upgradeErr := upgrader.Upgrade(w, r, nil)
			if upgradeErr != nil {
				t.Errorf("upgrade relay: %v", upgradeErr)
				return
			}
			relayConn <- conn
			for {
				if _, _, readErr := conn.ReadMessage(); readErr != nil {
					return
				}
			}
		case syncwire.PathEngineSnapshot:
			snapshotPulls.Add(1)
			_, _ = io.WriteString(w, `{"providers":[{"provider_key":"pk-1","name":"P","type":"anthropic"}]}`)
		case syncwire.PathProviderLease:
			n := leaseRequests.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": syncwire.LeaseResponse{
				ProviderKey: "pk-1", APIKey: fmt.Sprintf("lease-%d", n), ExpiresAt: time.Now().Add(30 * time.Minute).UnixMilli(),
			}})
		case "/v1/devices":
			writeDeviceListResponse(t, w, nil)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	d, err := New(Options{DataDir: dir, AccountServerURL: server.URL})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d.startEngineSnapshotPulls(ctx)
	go func() { _ = d.hub.Run(ctx) }()
	go d.serveRelayChannels(ctx, d.mux)

	var conn *websocket.Conn
	select {
	case conn = <-relayConn:
	case <-time.After(2 * time.Second):
		t.Fatal("initial relay connection was not established")
	}
	require.Eventually(t, func() bool { return snapshotPulls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)

	first, err := d.leases.Get(ctx, "pk-1", syncwire.LeasePurposeTurn)
	require.NoError(t, err)
	require.Equal(t, "lease-1", first.APIKey)

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope(relaytransport.SignalChannelID, leaseRevokedFrame(t, "pk-1"))))
	require.Eventually(t, func() bool {
		lease, getErr := d.leases.Get(ctx, "pk-1", syncwire.LeasePurposeTurn)
		return getErr == nil && lease.APIKey == "lease-2"
	}, 2*time.Second, 10*time.Millisecond, "the revoked lease must be dropped and re-requested")
	assert.Equal(t, int32(1), snapshotPulls.Load(), "a revoke is not a sync signal")
}

// TestDaemon_NewDoesNotLeakIntoGlobalDefaultDB 回归:New 绝不能调 db.SetDefault
// ——那是 cago database/db 包级全局,会让 internal/daemon/integration_test.go
// 同进程构造的多个 Daemon 静默共享同一个库(参见 db 字段注释)。写入经 d 自己的
// db.WithContextDB(ctx, d.db) 落库,再用完全没有注入过 db 句柄的裸 ctx
// (context.Background())去读同一个键:SetDefault 会让裸 ctx 落回全局、读到这行;
// 正确实现下 db.Ctx 无全局可回落,该调用必须不返回这行数据(cago db.Ctx 在
// defaultDB 未设置时对裸 ctx 的调用会 panic,recover 视为该断言的通过路径)。
func TestDaemon_NewDoesNotLeakIntoGlobalDefaultDB(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)

	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, ctx, d.sessionStore, "leak-guard-peer", "leak-guard-session", wire.SessionLifecycleIdle)
	require.NoError(t, seedTranscriptTurn(ctx, d, "leak-guard-session", "leak guard"))

	func() {
		defer func() {
			// A panic here is the expected outcome when db.Ctx has no global
			// default to fall back to (defaultDB was never set) — that proves
			// New did not call db.SetDefault.
			_ = recover()
		}()
		var rows []*transcript_entity.Message
		if err := dbpkg.Ctx(context.Background()).Find(&rows).Error; err == nil {
			assert.Empty(t, rows, "a bare ctx (never wrapped with db.WithContextDB) must not resolve to this Daemon's data — that would mean New() called db.SetDefault")
		}
	}()
}

// authedConn 造一条「已完成 auth.pair / auth.connect」的连接。ws 传 nil:登记表只读
// AuthState 与 Done(),不碰底层 socket。
func authedConn(fingerprint string) *protorpc.Conn {
	c := protorpc.NewConn(nil, protorpc.NewRegistry())
	c.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: fingerprint})
	return c
}

// openWSConn 造一条**真** ws 的服务端视角连接(rpc.Conn 的 Close / Done 都要底层 socket,
// nil ws 的连接永远关不掉 —— 挂在它 Done() 上的 goroutine 会一直漏着)。
func openWSConn(t *testing.T) *protorpc.Conn {
	t.Helper()
	upgrader := websocket.Upgrader{Subprotocols: []string{protorpc.Subprotocol}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		<-r.Context().Done()
		_ = ws.Close()
	}))
	t.Cleanup(s.Close)
	dialer := *websocket.DefaultDialer
	dialer.Subprotocols = []string{protorpc.Subprotocol}
	ws, resp, err := dialer.Dial("ws"+s.URL[len("http"):]+"/", nil)
	require.NoError(t, err)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return protorpc.NewConn(protorpc.NewWebSocketFrameConn(ws), protorpc.NewRegistry())
}

// closedAuthedConn 造一条**已认证且已经关闭**的连接:模拟「登记 / 认领与 Done 监视赛跑,
// 连接先关一步」的时序。
func closedAuthedConn(t *testing.T, fingerprint string) *protorpc.Conn {
	t.Helper()
	c := openWSConn(t)
	c.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: fingerprint})
	require.NoError(t, c.Close())
	<-c.Done()
	return c
}

// assertTarget 断言解析出来的推送端口就是期望的那条连接的(先确认解析到了东西:
// assert.Same 对 nil 只会报「Both arguments must be pointers」,看不出是没解析到)。
func assertTarget(t *testing.T, want, got handlers.NotifierPort, msg string) {
	t.Helper()
	require.NotNil(t, got, msg)
	assert.Same(t, want, got, msg)
}

// registerAuthed 造一条已认证连接并按「鉴权成功那一刻」登记它,返回连接与它的推送端口。
func registerAuthed(r *connRegistry, fingerprint string) (*protorpc.Conn, handlers.NotifierPort) {
	c := authedConn(fingerprint)
	n := notifier.NewProtobuf(c)
	r.add(c, n)
	return c, n
}

// TestConnRegistry_SessionTargetIsTheConnThatStartedIt 钉死本任务的核心决定:一条会话的
// 推送目标是**发起它的那条连接**,不是「该设备的某条连接」。一台桌面端同时开 2-3 条同
// 指纹的已认证连接(连接池 / 设备监视心跳 / 刷新探测),按指纹索引时后认证的那条会把
// 正在跑的会话整个抢走。
func TestConnRegistry_SessionTargetIsTheConnThatStartedIt(t *testing.T) {
	var r connRegistry
	pool, nPool := registerAuthed(&r, "fp-desktop")
	r.claim(pool, convID(7)) // runtime.run 起会话 7

	_, nHeartbeat := registerAuthed(&r, "fp-desktop") // 心跳连接:同指纹,后认证,不发 runtime.*

	target := r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)})
	assertTarget(t, nPool, target, "会话的通知只推给发起它的那条连接")
	assert.NotSame(t, nHeartbeat, target, "同指纹的后来者不得抢走正在跑的会话")
}

// TestConnRegistry_SameDeviceConnClosingLeavesTheSessionAlone 覆盖撤销侧:同指纹的另一条
// 连接**关闭**时,清理必须按连接身份做 —— 按指纹删会把正在用的那条一并抹掉,此后会话
// 只落库、推不出去。
func TestConnRegistry_SameDeviceConnClosingLeavesTheSessionAlone(t *testing.T) {
	var r connRegistry
	pool, nPool := registerAuthed(&r, "fp-desktop")
	r.claim(pool, convID(7))
	heartbeat, _ := registerAuthed(&r, "fp-desktop")

	r.remove(heartbeat)

	assertTarget(t, nPool, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"一条与会话无关的同设备连接来去,不得改变会话的推送目标")
}

// TestConnRegistry_TakeoverIsPerSessionAndSameFingerprintOnly 覆盖接管规则与它的授权:
// 同指纹的连接为某会话发过 runtime.* 之后接管**那一条**会话(其它会话不受影响);
// 另一台设备的连接怎么发都接管不走 —— 指纹是接管的授权,不是路由键。
func TestConnRegistry_TakeoverIsPerSessionAndSameFingerprintOnly(t *testing.T) {
	var r connRegistry
	first, nFirst := registerAuthed(&r, "fp-desktop")
	r.claim(first, convID(7))
	r.claim(first, convID(8))

	second, nSecond := registerAuthed(&r, "fp-desktop")
	r.claim(second, convID(7)) // 同指纹的新连接为会话 7 发了一次 runtime.*

	assertTarget(t, nSecond, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}), "接管的是这一条会话")
	assertTarget(t, nFirst, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(8)}), "同设备的另一条会话不受牵连")

	other, nOther := registerAuthed(&r, "fp-other")
	r.claim(other, convID(7))
	assertTarget(t, nSecond, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"另一台设备报同一个会话 id 也接管不走 —— 那在 daemon 上是另一条会话(R16)")
	assertTarget(t, nOther, r.ownerOf(sessionKey{peer: "fp-other", conversationID: convID(7)}), "它自己那条会话归它")
}

// TestConnRegistry_UndoClaimRestoresThePreviousOwner 覆盖被拒调用的还原(接管的凭据是
// daemon **受理**了那条 runtime.*):认领必须跑在 handler 之前,所以 handler 拒了这一条时
// 要把属主还原回认领前的那条连接 —— 还原成「无属主」同样是错的,那会让正在跑的会话平白
// 挂起。已经被更晚的认领接走时不得回卷,前主此刻已经不在线时也不得把它写回去(那是一条
// 指向死连接的陈旧条目)。
func TestConnRegistry_UndoClaimRestoresThePreviousOwner(t *testing.T) {
	var r connRegistry
	owner, nOwner := registerAuthed(&r, "fp-desktop")
	r.claim(owner, convID(7))

	intruder, _ := registerAuthed(&r, "fp-desktop")
	r.undoClaim(r.claim(intruder, convID(7)))
	assertTarget(t, nOwner, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"被拒的 runtime.* 不接管:属主还原成认领前的那条连接")

	r.undoClaim(r.claim(intruder, convID(9)))
	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(9)}),
		"认领前没有属主的会话,还原之后仍然没有属主")

	rolled := r.claim(intruder, convID(7))
	later, nLater := registerAuthed(&r, "fp-desktop")
	r.claim(later, convID(7)) // 处理期间另一条连接接管了同一条会话
	r.undoClaim(rolled)
	assertTarget(t, nLater, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"迟到的还原不得回卷更晚落定的接管")

	stale := r.claim(intruder, convID(7))
	r.remove(later) // 前主在 handler 处理期间掉线
	r.undoClaim(stale)
	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"前主已经不在线时,还原不得留下一条指向死连接的条目")
}

// TestConnRegistry_OwnerDeathSuspendsSessionUntilTakeover 覆盖挂起与恢复(R2):属主连接
// 断开 → 该会话解析为「没有出口」(通知照常落库、不推送),同指纹的新连接**认证还不够**,
// 要为它发一次 runtime.* 才接管回来。
func TestConnRegistry_OwnerDeathSuspendsSessionUntilTakeover(t *testing.T) {
	var r connRegistry
	owner, _ := registerAuthed(&r, "fp-desktop")
	r.claim(owner, convID(7))

	r.remove(owner)
	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}), "属主断开 → 会话挂起")
	assert.Nil(t, r.routerFor("fp-desktop"), "该对端此刻没有持有会话的活连接 → 只落库不推送")

	fresh, nFresh := registerAuthed(&r, "fp-desktop")
	assert.Nil(t, r.routerFor("fp-desktop"), "光重连不接管:它还没为任何会话发过 runtime.*")

	r.claim(fresh, convID(7))
	assertTarget(t, nFresh, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}), "重连后发 runtime.* 即接管")
	assert.NotNil(t, r.routerFor("fp-desktop"))
}

// TestConnRegistry_UnauthenticatedConnNeverEnters 覆盖登记的前提是**已认证**:完成 WS
// 升级却从不认证的连接、认证了却没有指纹的连接、报了指纹却没通过鉴权的连接,都既不进
// 活连接表也认领不了会话;空指纹不构成可匹配身份。
func TestConnRegistry_UnauthenticatedConnNeverEnters(t *testing.T) {
	var r connRegistry
	desktop, nDesktop := registerAuthed(&r, "fp-desktop")
	r.claim(desktop, convID(7))

	stray := protorpc.NewConn(nil, protorpc.NewRegistry()) // 从不认证
	r.add(stray, notifier.NewProtobuf(stray))
	r.claim(stray, convID(7))
	blank := protorpc.NewConn(nil, protorpc.NewRegistry())
	blank.SetAuth(protorpc.AuthState{Authenticated: true}) // 认证了但没有指纹
	r.add(blank, notifier.NewProtobuf(blank))
	r.claim(blank, convID(7))
	spoof := protorpc.NewConn(nil, protorpc.NewRegistry())
	// 报了指纹却没通过鉴权:身份是鉴权成功那一刻才成立的,光报不算。
	spoof.SetAuth(protorpc.AuthState{DeviceFingerprint: "fp-desktop"})
	r.add(spoof, notifier.NewProtobuf(spoof))
	r.claim(spoof, convID(7))

	assert.Nil(t, r.routerFor(""), "空指纹不是可匹配身份")
	assert.Nil(t, r.ownerOf(sessionKey{peer: "", conversationID: convID(7)}))
	assertTarget(t, nDesktop, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}), "野连接顶不掉正主")
	assertTarget(t, nDesktop, r.tunnelTargetFor("fp-desktop", convID(7)), "MCP 反向隧道的目标同样只在已认证连接里取")
}

// TestConnRegistry_ReauthDropsClaimsOfThePreviousFingerprint 回归:一条连接先认证 fp-a
// 认领了会话、又改认 fp-b 时,旧指纹下的认领必须一并作废 —— 否则 fp-a 那条会话的通知会
// 推给一条已经属于 fp-b 的连接(跨对端误推)。
func TestConnRegistry_ReauthDropsClaimsOfThePreviousFingerprint(t *testing.T) {
	var r connRegistry
	c, _ := registerAuthed(&r, "fp-a")
	r.claim(c, convID(7))
	require.NotNil(t, r.ownerOf(sessionKey{peer: "fp-a", conversationID: convID(7)}))

	c.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "fp-b"})
	r.add(c, notifier.NewProtobuf(c))

	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-a", conversationID: convID(7)}),
		"改认指纹之后,旧对端的会话不得再解析到这条连接")
	assert.Nil(t, r.routerFor("fp-a"))
}

// TestConnRegistry_ClosedConnLeavesNoStaleEntry 覆盖登记与 Done 监视的竞态:连接先关、
// 登记(或认领)后到时,表里会留下一条指向死连接的陈旧条目 —— 它的清理早就跑过了,
// 之后再没人来收,会话的通知从此推给一条死连接。
func TestConnRegistry_ClosedConnLeavesNoStaleEntry(t *testing.T) {
	var r connRegistry
	dead := closedAuthedConn(t, "fp-desktop")

	r.add(dead, notifier.NewProtobuf(dead))
	r.claim(dead, convID(7))

	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}), "已关闭的连接不得成为会话目标")
	assert.Nil(t, r.routerFor("fp-desktop"))
	assert.Nil(t, r.tunnelTargetFor("fp-desktop", convID(7)), "MCP 反向隧道同样不得指向一条已关闭的连接")
}

// eventNotification / doneNotification 造一条推送用的会话通知 —— 出口收的是**已经
// 转换好**的 Protobuf 通知(见 handlers.NotifierPort),会话路由与日志都从它自己解出。
func eventNotification(conversationID string, seq int64) *agentrewire.RpcNotification {
	return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{
		RuntimeEvent: &agentrewire.RuntimeEventNotification{ConversationId: conversationID, Seq: seq,
			Event: &agentrewire.RuntimeEventNotification_TextDelta{TextDelta: &agentrewire.TextDelta{Text: "hi"}}}}}
}

func doneNotification(conversationID string) *agentrewire.RpcNotification {
	return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RunResultDone{
		RunResultDone: &agentrewire.RunResultDoneNotification{ConversationId: conversationID}}}
}

// recordingNotifier 记下推给它的通知,用来观察一条通知**实际落到了哪条连接**。
// 带锁:扇出给订阅者的投递跑在各自的投递 goroutine 上(见 asyncNotifier),
// 观察方与投递方是并发的。
type recordingNotifier struct {
	mu  sync.Mutex
	got []string
}

func (n *recordingNotifier) Notify(notification *agentrewire.RpcNotification) error {
	method := protowire.NotificationMethod(notification)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, method)
	return nil
}

func (n *recordingNotifier) Request(context.Context, string, any, any) error { return nil }

// methods 交回此刻收到的全部通知方法名(副本)。
func (n *recordingNotifier) methods() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.got...)
}

// TestSessionRouter_RoutesByFrameSessionID 覆盖出口本身的契约:同一个对端出口上,每条
// 通知按帧上的 sessionId 交给发起那条会话的连接(两条会话各归各的);帧上没有 sessionId、
// 或该会话已经没有活属主时,报错而不是推给别的连接 —— 静默推错比推不出去更糟,通知已经
// 落库,推不出去等接管后补齐即可。
func TestSessionRouter_RoutesByFrameSessionID(t *testing.T) {
	var r connRegistry
	connA, connB := authedConn("fp-desktop"), authedConn("fp-desktop")
	nA, nB := &recordingNotifier{}, &recordingNotifier{}
	r.add(connA, nA)
	r.add(connB, nB)
	r.claim(connA, convID(7))
	r.claim(connB, convID(8))

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	require.NoError(t, out.Notify(eventNotification(convID(7), 0)))
	require.NoError(t, out.Notify(doneNotification(convID(8))))
	assert.Equal(t, []string{wire.NotifyEvent}, nA.methods(), "会话 7 的通知只落在发起它的那条连接")
	assert.Equal(t, []string{wire.NotifyRunResultDone}, nB.methods(), "会话 8 的通知只落在发起它的那条连接")

	assert.Error(t, out.Notify(&agentrewire.RpcNotification{}),
		"通知上取不到 sessionId 时必须报错,而不是猜一条连接推过去")
	r.remove(connA)
	assert.Error(t, out.Notify(eventNotification(convID(7), 0)),
		"属主断开后这条会话没有出口(通知已落库,等接管后补齐)")
	assert.Equal(t, []string{wire.NotifyRunResultDone}, nB.methods(), "更不能改推给同设备的另一条连接")
}

// TestConnRegistry_TunnelTargetForSession_RoutesOnlyToTheOriginatingPeer covers R11:
// simultaneous peers each own their session's MCP reverse tunnel; neither can
// override the other by authenticating or claiming later.
func TestConnRegistry_TunnelTargetForSession_RoutesOnlyToTheOriginatingPeer(t *testing.T) {
	var r connRegistry
	peerA, notifierA := registerAuthed(&r, "fp-a")
	peerB, notifierB := registerAuthed(&r, "fp-b")
	r.claim(peerA, convID(7))
	r.claim(peerB, convID(7))

	assertTarget(t, notifierA, r.tunnelTargetFor("fp-a", convID(7)),
		"peer A's local MCP request must return to peer A")
	assertTarget(t, notifierB, r.tunnelTargetFor("fp-b", convID(7)),
		"peer B's same numeric session must return to peer B")

	// A same-account client may take over B's notification/control path, but
	// the local CLI process still belongs to B's originating session.
	r.claimFor(peerA, "fp-b", convID(7))
	assertTarget(t, notifierB, r.tunnelTargetFor("fp-b", convID(7)),
		"an authorized cross-peer control must not reroute B's MCP tunnel to A")
	r.remove(peerB)
	assert.Nil(t, r.tunnelTargetFor("fp-b", convID(7)),
		"the initiating peer offline remains unavailable even when the controller is live")
	assert.Nil(t, r.tunnelTargetFor("fp-a", convID(8)), "an unclaimed session has no fallback target")
}

// ── 多客户端扇出(用户流程「桌面与手机同时连着同一个会话」)────────────────────

// loggedInRegistry 造一台**已登录** daemon 的登记表:扇出的第一道门就是它 ——
// 归属账号为空(未登录)时一条订阅者都不成立。
func loggedInRegistry(accountID string) *connRegistry {
	return &connRegistry{loggedInAccountID: func() string { return accountID }}
}

// registerAccountAuthed 登记一条走 auth.account 认证的连接:账号门(任务 6)把 daemon
// 此刻的归属账号写进 AuthState.AccountID,订阅资格拿它与 state.AccountID 比。
func registerAccountAuthed(r *connRegistry, fingerprint, accountID string) (*protorpc.Conn, *recordingNotifier) {
	c := protorpc.NewConn(nil, protorpc.NewRegistry())
	c.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: fingerprint, AccountID: accountID})
	n := &recordingNotifier{}
	r.add(c, n)
	return c, n
}

// blockingNotifier 是一条**卡住**的订阅者:Notify 一直阻塞到 release 被关闭
// (真机上就是对端 TCP 不收、写缓冲写满)。
type blockingNotifier struct {
	release chan struct{}
	entered chan struct{}
}

func newBlockingNotifier() *blockingNotifier {
	return &blockingNotifier{release: make(chan struct{}), entered: make(chan struct{}, 1)}
}

func (n *blockingNotifier) Notify(*agentrewire.RpcNotification) error {
	select {
	case n.entered <- struct{}{}:
	default:
	}
	<-n.release
	return nil
}

func (n *blockingNotifier) Request(context.Context, string, any, any) error { return nil }

// awaitMethods 等某个订阅者收齐 want 条通知 —— 扇出给订阅者的投递是异步的
// (慢订阅者不得阻塞会话),所以观察必须给它时间。
func awaitMethods(t *testing.T, n *recordingNotifier, want []string, msg string) {
	t.Helper()
	require.Eventually(t, func() bool { return len(n.methods()) >= len(want) }, 2*time.Second, 5*time.Millisecond, msg)
	assert.Equal(t, want, n.methods(), msg)
}

// TestConnRegistry_LoggedInDaemonFansOutSessionEventsToEveryConnOnThatSession 兑现用户
// 流程「桌面与手机同时连着同一个会话,双方都收到实时事件」:已登录 daemon 上,一条会话
// 的通知除了发起它的那条连接,还发给上过这条会话的其余同账号连接。
//
// 同时钉死账号门:订阅资格 = 已登录 **且** 连接的 AuthState.AccountID == 归属账号。
// 别的账号的连接、以及只走 LAN 配对(没有账号身份)的连接,即便点名了这条会话也一条
// 收不到 —— 前者是跨账号信息泄漏,后者是「配对 ≠ 账号级可见性」这条既有分界(R13)。
func TestConnRegistry_LoggedInDaemonFansOutSessionEventsToEveryConnOnThatSession(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	phone, nPhone := registerAccountAuthed(r, "fp-phone", "acct-1")
	stranger, nStranger := registerAccountAuthed(r, "fp-stranger", "acct-2")
	pairedOnly, nPairedOnly := authedConn("fp-lan"), &recordingNotifier{}
	r.add(pairedOnly, nPairedOnly)
	r.claim(desktop, convID(7))
	// 手机按 R12 接管这条会话 —— 「同时连着同一个会话」的那一步。别的账号的连接与只走
	// LAN 配对的连接同样点名这条会话,验的就是它们过不了账号门。
	r.claimFor(phone, "fp-desktop", convID(7))
	r.claimFor(stranger, "fp-desktop", convID(7))
	r.claimFor(pairedOnly, "fp-desktop", convID(7))
	r.claim(desktop, convID(7)) // 还原属主:接管只是为了进订阅者集合

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	require.NoError(t, out.Notify(eventNotification(convID(7), 1)))

	awaitMethods(t, nDesktop, []string{wire.NotifyEvent}, "发起会话的那条连接照收")
	awaitMethods(t, nPhone, []string{wire.NotifyEvent}, "同账号的另一条连接同时收到同一条事件")
	assert.Never(t, func() bool { return len(nStranger.methods()) > 0 }, 200*time.Millisecond, 20*time.Millisecond,
		"别的账号的连接不得收到本账号会话的事件")
	assert.Empty(t, nPairedOnly.methods(), "只走 LAN 配对的连接没有账号身份,不构成订阅者")
}

// TestConnRegistry_FanoutReachesOnlyTheConnsOnThatSession 钉死扇出的边界:一条会话的
// 订阅者是**上过这条会话的**那些连接(发起它、或按 R12 显式接管过它),不是同账号的
// 每一条活连接。
//
// 为什么边界必须在这里:推出去的帧只带一个 sessionId(wire.EventFrame),而会话 id 是
// 各客户端本地自增的 —— daemon 侧的会话主键是 (对端指纹, 会话 id) 两段(见 sessionKey
// 的注释:「两个对端各自持有同一个 id 时是两条互不相干的会话」),帧上只剩后一段。把
// 桌面端会话 7 的事件推给一条从没上过这条会话的同账号连接,对方只能按裸 7 去找,于是
// 落进它**自己**那条同号会话里。R12 明写「放宽的是过滤条件,会话主键结构不变」:同账号
// 客户端**可以**看到并操作全部会话(list / attach),不等于每条会话都无条件推给它。
func TestConnRegistry_FanoutReachesOnlyTheConnsOnThatSession(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	_, nIdle := registerAccountAuthed(r, "fp-idle", "acct-1")
	r.claim(desktop, convID(7))

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	require.NoError(t, out.Notify(eventNotification(convID(7), 1)))

	awaitMethods(t, nDesktop, []string{wire.NotifyEvent}, "发起会话的那条连接照收")
	assert.Never(t, func() bool { return len(nIdle.methods()) > 0 }, 200*time.Millisecond, 20*time.Millisecond,
		"没上过这条会话的同账号连接不得收到它的事件 —— 它只会按裸 sessionId 落进自己的同号会话")
}

// TestConnRegistry_AttachJoinsTheSessionFanout 是上一条的另一半,也是用户流程
// 「桌面与手机**同时连着同一个会话**」的正路:手机按 R12 接管(claimFor)之后,
// 桌面端虽然不再是属主,仍留在这条会话的订阅者里,两边同收一条事件。
func TestConnRegistry_AttachJoinsTheSessionFanout(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	phone, nPhone := registerAccountAuthed(r, "fp-phone", "acct-1")
	r.claim(desktop, convID(7))
	// 手机接管桌面端发起的那条会话:目标对端是桌面端的指纹(R12 的跨对端操作)。
	r.claimFor(phone, "fp-desktop", convID(7))

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	require.NoError(t, out.Notify(eventNotification(convID(7), 1)))

	awaitMethods(t, nPhone, []string{wire.NotifyEvent}, "接管方是属主,同步收")
	awaitMethods(t, nDesktop, []string{wire.NotifyEvent}, "接管不把另一方踢下线,它仍是这条会话的订阅者")
}

// TestConnRegistry_LoggedOutDaemonKeepsPushingOnlyToTheOriginatingPeer 钉死 R13:
// 未登录 daemon(归属账号为空)行为不变 —— 推送目标仍是发起会话的那**一条**连接,
// 解析出来的就是它自己的端口本身,没有任何复合出口。
func TestConnRegistry_LoggedOutDaemonKeepsPushingOnlyToTheOriginatingPeer(t *testing.T) {
	var r connRegistry // 未登录
	desktop, nDesktop := authedConn("fp-desktop"), &recordingNotifier{}
	r.add(desktop, nDesktop)
	other, nOther := authedConn("fp-phone"), &recordingNotifier{}
	r.add(other, nOther)
	r.claim(desktop, convID(7))

	assertTarget(t, nDesktop, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"未登录时会话的推送端口就是发起连接自己的端口")

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	require.NoError(t, out.Notify(eventNotification(convID(7), 0)))
	assert.Never(t, func() bool { return len(nOther.methods()) > 0 }, 200*time.Millisecond, 20*time.Millisecond,
		"未登录 daemon 上另一台已配对设备不得看到别人会话的事件")
}

// TestConnRegistry_FanoutDoesNotBroadcastTheMCPTunnel 钉死决策 9:扇出只作用于会话
// 通知。MCP 反向隧道仍解析到**发起端那一条**连接 —— 内置工具的实现与数据在发起端本地,
// 广播给同账号的其它客户端就是把 A 的工具请求发给 B。
func TestConnRegistry_FanoutDoesNotBroadcastTheMCPTunnel(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	_, nPhone := registerAccountAuthed(r, "fp-phone", "acct-1")
	r.claim(desktop, convID(7))

	assertTarget(t, nDesktop, r.tunnelTargetFor("fp-desktop", convID(7)),
		"隧道目标是发起端那一条连接本身,不是订阅者集合")
	assert.Empty(t, nPhone.methods(), "同账号的另一条连接不参与隧道")
}

// TestConnRegistry_SlowSubscriberBlocksNeitherTheSessionNorItsPeers 钉死扇出的隔离性:
// 一个订阅者写不动(对端不收/网络卡住)时,会话本身与其余订阅者都不受影响。做不到的话,
// 多接一个客户端就等于给每条会话加了一个能把整轮执行卡死的单点。
func TestConnRegistry_SlowSubscriberBlocksNeitherTheSessionNorItsPeers(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	stuck := protorpc.NewConn(nil, protorpc.NewRegistry())
	stuck.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "fp-stuck", AccountID: "acct-1"})
	blocking := newBlockingNotifier()
	r.add(stuck, blocking)
	defer close(blocking.release)
	phone, nPhone := registerAccountAuthed(r, "fp-phone", "acct-1")
	r.claim(desktop, convID(7))
	r.claimFor(stuck, "fp-desktop", convID(7))
	r.claimFor(phone, "fp-desktop", convID(7))
	r.claim(desktop, convID(7)) // 还原属主

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 512; i++ {
			if err := out.Notify(eventNotification(convID(7), int64(i+1))); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("一个卡住的订阅者把会话的推送整个堵死了")
	}

	require.Len(t, nDesktop.methods(), 512, "会话自己的连接一条不少")
	require.Eventually(t, func() bool { return len(nPhone.methods()) > 0 }, 2*time.Second, 5*time.Millisecond,
		"另一个订阅者不受慢订阅者牵连")
	select {
	case <-blocking.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("卡住的那条从没被当成订阅者 —— 这个用例什么也没测到")
	}
}

// TestConnRegistry_LosingOneSubscriberLeavesTheRestReceiving 钉死订阅者集合的生灭:
// 掉一条连接只摘掉它自己那份订阅,其余照收;连发起会话的那条一起掉了也不算挂起 ——
// 只要还有一个订阅者在,实时流就得继续。全部掉光才回到既有的「只落库不推送」。
func TestConnRegistry_LosingOneSubscriberLeavesTheRestReceiving(t *testing.T) {
	r := loggedInRegistry("acct-1")
	desktop, nDesktop := registerAccountAuthed(r, "fp-desktop", "acct-1")
	phone, nPhone := registerAccountAuthed(r, "fp-phone", "acct-1")
	tablet, nTablet := registerAccountAuthed(r, "fp-tablet", "acct-1")
	r.claim(desktop, convID(7))
	r.claimFor(phone, "fp-desktop", convID(7))
	r.claimFor(tablet, "fp-desktop", convID(7))
	r.claim(desktop, convID(7)) // 还原属主

	out := r.routerFor("fp-desktop")
	require.NotNil(t, out)

	r.remove(phone)
	require.NoError(t, out.Notify(eventNotification(convID(7), 1)))
	awaitMethods(t, nDesktop, []string{wire.NotifyEvent}, "掉线的是别人,会话自己的连接照收")
	awaitMethods(t, nTablet, []string{wire.NotifyEvent}, "另一个订阅者照收")
	assert.Empty(t, nPhone.methods(), "掉线的那条不再收到任何东西")

	r.remove(desktop)
	require.NotNil(t, r.routerFor("fp-desktop"), "还有订阅者在,会话不算挂起")
	require.NoError(t, r.routerFor("fp-desktop").Notify(eventNotification(convID(7), 2)))
	awaitMethods(t, nTablet, []string{wire.NotifyEvent, wire.NotifyEvent}, "发起端掉线后剩下的订阅者继续收")

	r.remove(tablet)
	assert.Nil(t, r.routerFor("fp-desktop"), "订阅者全掉光 → 回到只落库不推送")
	assert.Nil(t, r.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}))
}

// TestDaemon_BindConnDoesNotMakeUnauthenticatedConnATarget 钉死接线:bindConn 跑在鉴权
// **之前**(它是 LANServer 的 OnConn 回调),所以它绝不能把连接登记成推送目标 —— 那正是
// 野连接顶掉正主的原因。会话通知与 MCP 反向隧道两条解析都必须仍落在正主那条连接上。
func TestDaemon_BindConnDoesNotMakeUnauthenticatedConnATarget(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	desktop, nDesktop := registerAuthed(&d.conns, "fp-desktop")
	d.conns.claim(desktop, convID(7))

	// 野连接:完成升级,从不认证。用真 ws 连接以便它能真的关闭 —— bindConn 会挂一个
	// 等 Done 的 goroutine,连接永不关闭的话它就永远退不出去(测试进程里的泄漏)。
	stray := openWSConn(t)
	d.bindProtobufConn(stray)
	t.Cleanup(func() { _ = stray.Close() })

	router := d.notifierForPeer("fp-desktop")
	require.NotNil(t, router, "野连接接入后,正主的会话仍必须有推送出口")
	assertTarget(t, nDesktop, d.conns.ownerOf(sessionKey{peer: "fp-desktop", conversationID: convID(7)}),
		"野连接接入后,会话仍解析到发起它的那条连接")
	assertTarget(t, nDesktop, d.tunnelTargetFor("fp-desktop", convID(7)), "MCP 反向隧道目标同样不得被野连接顶掉")
	assert.Nil(t, d.notifierForPeer(""), "空指纹不是可匹配身份")
}

// TestDaemon_GivenLoggedInAndUnavailableRelay_WhenRunning_ThenLANKeepsServing
// covers R14's degradation boundary: a relay failure must stay in the outbound
// background loop rather than preventing the daemon's direct LAN server from starting.
func TestDaemon_GivenLoggedInAndUnavailableRelay_WhenRunning_ThenLANKeepsServing(t *testing.T) {
	var requests atomic.Int32
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer device-access-token", r.Header.Get("Authorization"))
		requests.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(relay.Close)

	dir, err := os.MkdirTemp("", "agentred-hub-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{AccessToken: "device-access-token"})
	require.NoError(t, st.Save())

	d, err := New(Options{
		DataDir:          dir,
		LANHost:          "127.0.0.1",
		LANPort:          0,
		AccountServerURL: relay.URL,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(daemonStopWait):
			t.Error("Run did not return after cancel")
		}
	})

	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready && requests.Load() > 0
	}, 2*time.Second, 10*time.Millisecond, "the LAN server must run while the claimed daemon retries the relay")
}

// TestDaemon_GivenLoggedOutRelayURL_WhenConstructed_ThenKeepsLANOnly ensures
// relay **traffic** remains gated by account ownership: a configured server URL
// alone must not get anything dialed.
//
// 断言的位置从「链路对象是不是 nil」挪到「端点解析得出来吗」：链路本身现在无条件
// 存在（否则未登录启动的进程登录之后没有东西会把它建起来，见
// TestDaemon_GivenLoggedOutAtStartup_...），拦住出站流量的是解析结果为空。
func TestDaemon_GivenLoggedOutRelayURL_WhenConstructed_ThenKeepsLANOnly(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir(), AccountServerURL: "http://relay.example"})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	assert.Empty(t, d.relayServerURL(),
		"没有账号归属时，配置里的 server URL 不足以让它去连中转")
	assert.NotNil(t, d.hub, "链路要在，登录之后才有东西接管")
	assert.NotNil(t, d.mux)
}

func TestDaemon_BootShutdown(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{
		DataDir: dir,
		LANHost: "127.0.0.1",
		LANPort: 0,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		lan := d.lan
		d.mu.RUnlock()
		return lan != nil && lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-errCh:
		assert.NoError(t, err)
	case <-time.After(daemonStopWait):
		t.Fatal("Run did not return after cancel")
	}
}

func TestDaemon_TwoConnectionsKeepTerminalHandlersIsolated(t *testing.T) {
	dataDir, err := os.MkdirTemp("", "agentred-isolation-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	d, err := New(Options{DataDir: dataDir, LANHost: "127.0.0.1", LANPort: 0})
	require.NoError(t, err)
	daemonCtx, stopDaemon := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(daemonCtx) }()
	defer func() {
		stopDaemon()
		select {
		case runErr := <-errCh:
			assert.NoError(t, runErr)
		case <-time.After(daemonStopWait):
			t.Error("daemon did not stop within 3s")
		}
	}()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)

	pairBody := readLocalPair(t, d)
	pairCode, _ := pairBody["code"].(string)
	require.Len(t, pairCode, 6)

	d.mu.RLock()
	lanURL := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientA, err := client.DialProtobuf(ctx, client.Options{URL: lanURL})
	require.NoError(t, err)
	defer func() { _ = clientA.Close() }()
	pairResp, err := clientA.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: pairCode, DeviceName: "connection-a", DeviceFingerprint: "sha256:shared-device"})
	require.NoError(t, err)

	clientB, err := client.DialProtobuf(ctx, client.Options{URL: lanURL})
	require.NoError(t, err)
	defer func() { _ = clientB.Close() }()
	_, err = clientB.AuthConnect(ctx, &agentrewire.AuthConnectRequest{DeviceFingerprint: "sha256:shared-device", DeviceToken: pairResp.GetDeviceToken(), ExpectedDaemonFingerprint: pairResp.GetDaemonFingerprint()})
	require.NoError(t, err)

	require.NoError(t, protorpc.CallMessage(ctx, clientA.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING), &agentrewire.HealthPingRequest{}, &agentrewire.HealthPingResponse{}))
	require.NoError(t, protorpc.CallMessage(ctx, clientB.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING), &agentrewire.HealthPingRequest{}, &agentrewire.HealthPingResponse{}))

	// Filling A's bounded pending-close tombstones exercises A's
	// TerminalHandlers without opening a real platform PTY. B must retain a
	// fresh handler set even after A reaches its own capacity and disconnects.
	var capacityErr error
	for i := 0; i < 1024 && capacityErr == nil; i++ {
		capacityErr = protorpc.CallMessage(ctx, clientA.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE), &agentrewire.TerminalCloseRequest{TerminalId: fmt.Sprintf("connection-a-%d", i), CancelPendingOpen: true}, &agentrewire.Empty{})
	}
	require.Error(t, capacityErr)
	require.Contains(t, capacityErr.Error(), "capacity")
	require.NoError(t, clientA.Close())
	require.NoError(t, protorpc.CallMessage(ctx, clientB.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE), &agentrewire.TerminalCloseRequest{TerminalId: "connection-b-after-a-close", CancelPendingOpen: true}, &agentrewire.Empty{}))

}

func localIPCClient(dataDir string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: agentredipc.DialContext(dataDir)}}
}

func waitForLocalIPC(t *testing.T, client *http.Client) {
	t.Helper()
	require.Eventually(t, func() bool {
		response, err := client.Get("http://daemon/local/status")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return true
	}, 2*time.Second, 10*time.Millisecond)
}

func TestGivenRunningDaemonWhenReadingIPCStatusThenReportsIdentityAndPairing(t *testing.T) {
	previousVersion, previousCommit := configs.Version, buildinfo.CommitID
	configs.Version, buildinfo.CommitID = "v1.2.3", "abcdef1234567890"
	t.Cleanup(func() {
		configs.Version, buildinfo.CommitID = previousVersion, previousCommit
	})

	dir, err := os.MkdirTemp("", "agentred-ipc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{
		DataDir: dir,
		LANHost: "127.0.0.1",
		LANPort: 0,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	c := localIPCClient(dir)
	waitForLocalIPC(t, c)

	resp, err := c.Get("http://daemon/local/status")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	var v map[string]any
	require.NoError(t, json.Unmarshal(body, &v))
	assert.NotEmpty(t, v["daemonUUID"])
	assert.Equal(t, "v1.2.3 (abcdef1)", v["version"])
	assert.Equal(t, false, v["relayConnected"])
	assert.Equal(t, float64(0), v["clientConnectionCount"])
	assert.NotContains(t, v, "keyStorage")

	resp2, err := c.Get("http://daemon/local/pair")
	require.NoError(t, err)
	defer func() { _ = resp2.Body.Close() }()
	body2, _ := io.ReadAll(resp2.Body)
	var pp map[string]any
	require.NoError(t, json.Unmarshal(body2, &pp))
	code, _ := pp["code"].(string)
	assert.Len(t, code, 6)
}

// TestDaemon_IPCStatus_ReportsDatabasePathAndSize 覆盖规格「安全、隐私…/磁盘增长」的
// 那一句:库文件路径与体量必须在 daemon 状态查询里看得见,用户才能自行判断何时清理。
//
// 断言的是可观察事实而不是「有这两个键」:路径要真的指向这个 DataDir 下的库文件,
// 体量要跟着库一起长 —— 写进去一批通知之后报出来的字节数必须变大,不能是一个常量、
// 也不能只报主库文件而漏掉 WAL 旁文件(WAL 模式下新写入先落在 -wal 上)。
func TestDaemon_IPCStatus_ReportsDatabasePathAndSize(t *testing.T) {
	// 不用 t.TempDir():它以测试名建目录,而 unix socket 的路径在 macOS 上只有 104 字节,
	// 长测试名会让 IPC 直接绑不上。
	dir, err := os.MkdirTemp("", "agentred-status")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = d.Run(ctx) }()
	client := localIPCClient(dir)
	waitForLocalIPC(t, client)
	status := func() map[string]any {
		t.Helper()
		resp, getErr := client.Get("http://daemon/local/status")
		require.NoError(t, getErr)
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var v map[string]any
		require.NoError(t, json.Unmarshal(body, &v))
		return v
	}

	before := status()
	assert.Equal(t, filepath.Join(dir, dbFileName), before["dbPath"],
		"状态查询必须交出这台 daemon 真实的库文件路径")
	sizeBefore, ok := before["dbSizeBytes"].(float64)
	require.True(t, ok, "状态查询必须交出库文件体量")
	assert.Positive(t, sizeBefore)

	dbCtx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, dbCtx, d.sessionStore, "peerA", "s1", wire.SessionLifecycleIdle)
	text := strings.Repeat("x", 4096)
	// 落几轮真实的转录,看库体量跟不跟着长。轮数不是契约:每轮 StartTurn 都要给
	// 回填的 backlog 重新投影一遍已落的全部消息,200 轮就是 2 万次投影(十秒级的
	// 测试时间花在这里)。20 轮 × 4KB 已经让库长大几百 KB,远大于一页,仍然能
	// 把「返回一个常量」的实现打红。
	for range 20 {
		require.NoError(t, seedTranscriptTurn(dbCtx, d, "s1", text))
	}

	sizeAfter, ok := status()["dbSizeBytes"].(float64)
	require.True(t, ok)
	assert.Greater(t, sizeAfter, sizeBefore, "体量必须跟着库一起长,而不是一个常量")
}

// TestDaemon_IPCStatus_CountsSessionsRunningRightNow 钉死状态查询里的「活跃会话数」:
// 它必须来自 daemon 自己记着的生命周期(一轮起手 running、轮末 idle、重启标 interrupted),
// 而不是一张没有任何写入方的内存表 —— 那样的话有轮次正在跑时 `agentred status` 照样
// 印 Active sessions: 0,读的人据此以为自己的会话没了。
func TestDaemon_IPCStatus_CountsSessionsRunningRightNow(t *testing.T) {
	// 不用 t.TempDir():它以测试名建目录,而 unix socket 的路径在 macOS 上只有 104 字节。
	dir, err := os.MkdirTemp("", "agentred-active")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = d.Run(ctx) }()
	client := localIPCClient(dir)
	waitForLocalIPC(t, client)
	activeSessions := func() float64 {
		t.Helper()
		resp, getErr := client.Get("http://daemon/local/status")
		require.NoError(t, getErr)
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var v map[string]any
		require.NoError(t, json.Unmarshal(body, &v))
		n, ok := v["activeSessions"].(float64)
		require.True(t, ok, "状态查询必须交出活跃会话数")
		return n
	}

	assert.Zero(t, activeSessions(), "一轮都没跑过时是 0")

	dbCtx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, dbCtx, d.sessionStore, "peerA", "1", wire.SessionLifecycleRunning)
	seedSession(t, dbCtx, d.sessionStore, "peerA", "2", wire.SessionLifecycleIdle)
	// 第三条属于另一个对端 —— 身份键收缩之后对话号全局唯一,「两个对端各持一个同号
	// 会话」已经构造不出来了,它必须是另一个 conversation_id。
	seedSession(t, dbCtx, d.sessionStore, "peerB", "3", wire.SessionLifecycleRunning)

	assert.Equal(t, float64(2), activeSessions(),
		"数的是此刻真的在跑的那些:空闲会话不算,别的对端在跑的算")
}

// Given 真库上一条由 peerA 发起的对话, When 删除前按对话找它的主人, Then 交回 peerA;
// 对话不存在时交回 found=false。账号鉴权的删除(决策 16)靠它把转录清理与会话行删除
// 收窄到真正的主人 —— 交错了就是删 0 行却报成功。
func TestDaemon_SessionOwnerOf_FindsTheOwningPeerByConversation(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	conversationID, err := conversationid.New()
	require.NoError(t, err)
	seedSession(t, ctx, d.sessionStore, "peerA", conversationID, wire.SessionLifecycleIdle)

	owner, found, err := d.sessionStore.OwnerOf(ctx, conversationID)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, devicefp.Initiator("peerA"), owner)

	missing, err := conversationid.New()
	require.NoError(t, err)
	_, found, err = d.sessionStore.OwnerOf(ctx, missing)
	require.NoError(t, err)
	assert.False(t, found, "没有这条对话时不能交回一个看上去合法的空指纹主人")
}

// seedSession 给某会话建一条生命周期行。
func seedSession(t *testing.T, ctx context.Context, store daemonSessionStore, peer devicefp.Initiator, sid, lifecycle string) {
	t.Helper()
	require.NoError(t, store.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: peer, PeerSessionID: sid, BackendType: "claudecode", LifecycleState: lifecycle,
	}))
}

// seedTranscriptTurn 落一轮最小转录(用户一行 + 一条 assistant 消息),用来在真库上
// 观察写入本身的行为(WAL / 句柄隔离 / 库体量)。走的是生产那条 TranscriptPort。
func seedTranscriptTurn(ctx context.Context, d *Daemon, conversationID, text string) error {
	_, msg, err := d.transcript.StartTurn(ctx, conversationID, text, nil, transcript.UserSource{})
	if err != nil || msg == nil {
		return err
	}
	acc := turn.New()
	acc.AddText(text)
	if err := msg.SetBlocks(acc.Finalize()); err != nil {
		return err
	}
	rows, err := transcript_entity.SplitBlocksJSON(msg.ID, msg.BlocksJSON)
	if err != nil {
		return err
	}
	return d.transcript.FinishTurn(ctx, msg, rows, -1)
}

// Given 一条由带设备身份的对端(浏览器控制台 / 手机)提交的轮次;
// When  去 agentred 自己的库里看用户那一行;
// Then  提交方的设备身份盖在它的第一个文本块里 —— 与插话那一路(SegmentTurn)、与
//
//	桌面端做宿主时(chat_svc.persistPeerMessageSource)同一个位置、同样的键名。
//
// 此前它只挂在另发的那条 user_message **预览帧**上,而预览帧不进转录、不带号、也不
// 参与补齐:重连补齐重放出来的同一句话没有来源,换台机器看就成了「不知道谁说的」。
func TestDaemon_StartTurn_StampsTheSubmittingPeerOntoTheUserRow(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, ctx, d.sessionStore, "peerA", "s1", wire.SessionLifecycleRunning)

	user, assistant, err := d.transcript.StartTurn(ctx, "s1", "看看目录", nil,
		transcript.UserSource{Device: "sha256:browser", Name: "Edge · macOS"})
	require.NoError(t, err)
	require.NotNil(t, assistant)
	require.NotNil(t, user)

	assert.JSONEq(t,
		`[{"type":"text","data":{"text":"看看目录","sourceDevice":"sha256:browser","sourceDeviceName":"Edge · macOS"}}]`,
		user.BlocksJSON,
		"来源要盖进用户那一行的第一个文本块")

	// 本机自己发的那一句不盖任何来源:空来源与「没有来源」必须是同一种字节,否则同一句话
	// 在两台宿主上投影出的帧不一样。
	own, _, err := d.transcript.StartTurn(ctx, "s1", "本机发的", nil, transcript.UserSource{})
	require.NoError(t, err)
	require.NotNil(t, own)
	assert.JSONEq(t, `[{"type":"text","data":{"text":"本机发的"}}]`, own.BlocksJSON)
}

// Given 一条会话,库里的 assistant 那一行写不进去(触发器注入写失败);
// When  带着用户那一句开一轮;
// Then  StartTurn 报错,且转录里一行都没留下。
//
// 半截开轮留下的用户那一行没有下文,而这一轮已经不会再有人给它发帧:下一次开轮补齐
// 编号时它被编进转录、补齐时重放给对端 —— 一句没被执行过的提问。
func TestDaemon_GivenAssistantWriteFails_WhenStartingATurn_ThenNoMessageRowOfThatTurnRemains(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	seedSession(t, ctx, d.sessionStore, "peerA", "s1", wire.SessionLifecycleRunning)
	require.NoError(t, d.db.Exec(`CREATE TRIGGER fail_assistant_insert BEFORE INSERT ON chat_messages
		WHEN NEW.role = 'assistant' BEGIN SELECT RAISE(ABORT, 'assistant write failed'); END`).Error)

	_, _, err = d.transcript.StartTurn(ctx, "s1", "看看目录", nil, transcript.UserSource{})
	require.Error(t, err)

	var count int64
	require.NoError(t, d.db.Model(&transcript_entity.Message{}).Count(&count).Error)
	assert.Zero(t, count, "开轮任一写入失败时,这一轮的消息行必须一行都不留")
}

// TestDaemon_GivenLoggedInDaemon_WhenRunning_ThenItPollsNeitherRevocationsNorVerificationKeys
// 钉住 H6 的 agentred 侧:账号握手改为在线核验之后,本地没有任何需要保鲜的验证材料 ——
// 吊销列表轮询与公钥刷新都已删除。一台已登录的 daemon 跑起来去拨中继,但绝不再碰
// 这两个端点(server 侧也会删掉它们)。
func TestDaemon_GivenLoggedInDaemon_WhenRunning_ThenItPollsNeitherRevocationsNorVerificationKeys(t *testing.T) {
	var relayDials, staleRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay/daemon":
			relayDials.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/v1/devices/revocations", "/v1/keys":
			staleRequests.Add(1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	dir, err := os.MkdirTemp("", "agentred-no-poll-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken: "device-access-token", AccessTokenExpiresAt: time.Now().Add(15 * time.Minute).Unix(),
	})
	require.NoError(t, st.Save())

	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, AccountServerURL: server.URL})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	})

	require.Eventually(t, func() bool { return relayDials.Load() >= 1 }, 3*time.Second, 20*time.Millisecond,
		"the logged-in daemon's account jobs must be running (it dials the relay)")
	require.Never(t, func() bool { return staleRequests.Load() > 0 }, 500*time.Millisecond, 20*time.Millisecond,
		"a logged-in daemon must not poll the revocation list or refresh verification keys")
}

// TestDaemon_RefreshAccountCredential_GivenTheRefreshOutcome_ThenMapsItOntoTheHandshakeVocabulary
// 钉住 Mode C 核验的刷新口(H4):refresh grant 被 server 永久拒绝时,这台 daemon 在重新
// 登录之前无法核验任何人,必须被认成「接收方未就绪」(-32001);网络 / 5xx 这种暂时失败
// 绝不能被认成它,否则一次 server 抖动会被对端当成不可恢复的拒绝。
func TestDaemon_RefreshAccountCredential_GivenTheRefreshOutcome_ThenMapsItOntoTheHandshakeVocabulary(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		body         string
		wantNotReady bool
	}{
		{name: "refresh grant permanently rejected", status: http.StatusBadRequest,
			body: `{"error":"invalid_grant","error_description":"refresh token revoked"}`, wantNotReady: true},
		{name: "refresh endpoint transiently unavailable", status: http.StatusServiceUnavailable,
			body: `unavailable`, wantNotReady: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/v1/oauth/token/refresh", r.URL.Path)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)
			dir := t.TempDir()
			st, err := state.Load(dir)
			require.NoError(t, err)
			st.Login("account-42", state.AccountCredential{
				AccessToken: "access-1", RefreshToken: "refresh-1",
				RefreshTokenExpiresAt: time.Now().Add(time.Hour).Unix(),
			})
			require.NoError(t, st.Save())
			d, err := New(Options{DataDir: dir, AccountServerURL: server.URL})
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(d.db) })

			err = d.refreshAccountCredential(context.Background())

			require.Error(t, err)
			assert.Equal(t, tc.wantNotReady, errors.Is(err, auth.ErrReceiverNotReady))
		})
	}
}

// refreshTestClock is the injectable clock for the credential refresh loop: the
// loop asks how much to wait, the test releases it and advances the clock by
// exactly that delay, so the refresh fires at a fully deterministic time.
type refreshTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *refreshTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *refreshTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// requireNextRefreshScheduled 等循环按新凭据排好下一次刷新。服务端收到刷新请求时，客户端还没读
// 应答；循环排下一次之前才把轮换后的凭据写进内存和 state.json，之后才能去读它。
func requireNextRefreshScheduled(t *testing.T, requested <-chan time.Duration) {
	t.Helper()
	select {
	case delay := <-requested:
		assert.Equal(t, 13*time.Minute, delay, "the next refresh must be scheduled from the rotated 15m access token")
	case <-time.After(2 * time.Second):
		t.Fatal("refresher never scheduled the refresh after a successful one")
	}
}

// TestDaemon_RefreshLoop_RefreshesBeforeExpiryAndRelayDialUsesFreshToken is the
// R4/R14 happy path: with a minute-level access token the daemon must refresh
// well before expiry, rotate both tokens back into state.json, and hand the
// relay link the freshest access token at its next dial.
func TestDaemon_RefreshLoop_RefreshesBeforeExpiryAndRelayDialUsesFreshToken(t *testing.T) {
	clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}

	var refreshCalls atomic.Int32
	sentRefresh := make(chan string, 1)
	dialAuth := make(chan string, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth/token/refresh":
			refreshCalls.Add(1)
			body, _ := io.ReadAll(r.Body)
			var req struct {
				RefreshToken string `json:"refresh_token"`
			}
			_ = json.Unmarshal(body, &req)
			sentRefresh <- req.RefreshToken
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"access-2","expires_in":900,"refresh_token":"refresh-2","refresh_expires_in":3600}`))
		case "/v1/relay/daemon":
			dialAuth <- r.Header.Get("Authorization")
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = ws.Close() }()
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		DeviceID:              7,
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  clock.Now().Add(15 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: clock.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	requested := make(chan time.Duration, 8)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stopped atomic.Bool
	refresher := &credentialRefresher{
		state:      st,
		serverURL:  server.URL,
		httpClient: server.Client(),
		now:        clock.Now,
		wait: func(loopCtx context.Context, delay time.Duration) error {
			requested <- delay
			select {
			case <-release:
				clock.Advance(delay)
				return nil
			case <-loopCtx.Done():
				return loopCtx.Err()
			}
		},
		backoff: defaultRefreshBackoff,
		logf:    t.Logf,
		margin:  2 * time.Minute,
	}
	go refresher.run(ctx, func() { stopped.Store(true) })

	select {
	case delay := <-requested:
		assert.Equal(t, 13*time.Minute, delay, "the refresh must be scheduled well before the access token expires")
	case <-time.After(2 * time.Second):
		t.Fatal("refresher never scheduled a pre-expiry refresh")
	}

	release <- struct{}{} // let the first refresh fire
	require.Eventually(t, func() bool { return refreshCalls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	select {
	case rt := <-sentRefresh:
		assert.Equal(t, "refresh-1", rt, "the refresh request must present the stored refresh token")
	case <-time.After(time.Second):
		t.Fatal("refresh endpoint never received the refresh token")
	}
	requireNextRefreshScheduled(t, requested)

	updated := st.Snapshot().Credential
	assert.Equal(t, "access-2", updated.AccessToken, "state must hold the refreshed access token")
	assert.Equal(t, "refresh-2", updated.RefreshToken, "state must hold the rotated refresh token")
	// The refresh fired at now+13m; the server granted a 15m access and 1h refresh TTL.
	assert.Equal(t, clock.Now().Add(15*time.Minute).Unix(), updated.AccessTokenExpiresAt)
	assert.Equal(t, clock.Now().Add(time.Hour).Unix(), updated.RefreshTokenExpiresAt)
	assert.Equal(t, int64(7), updated.DeviceID, "DeviceID must survive a refresh")
	assert.False(t, stopped.Load(), "a successful refresh must not stop relay renewal")

	// A relay link whose token provider reads the same state must dial with the
	// refreshed access token, not the one captured at construction.
	relayCtx, relayCancel := context.WithCancel(context.Background())
	defer relayCancel()
	link := relaytransport.NewHubLink(relaytransport.HubLinkOptions{
		ServerURL:           server.URL,
		AccessToken:         "access-1", // stale static fallback; the provider must win
		AccessTokenProvider: func() string { return st.Snapshot().Credential.AccessToken },
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 0.5 },
	})
	go func() { _ = link.Run(relayCtx) }()

	select {
	case auth := <-dialAuth:
		assert.Equal(t, "Bearer access-2", auth, "the relay dial must use the freshly refreshed access token")
	case <-time.After(2 * time.Second):
		t.Fatal("relay link did not dial with the fresh token")
	}
}

// TestDaemon_RefreshLoop_ExpiredRefreshTokenStopsWithoutServerCall covers the
// R4 stop path: an already-expired refresh token must not hit the server, must
// stop relay renewal (no dead link kept alive forever), and must leave local
// sessions untouched.
func TestDaemon_RefreshLoop_ExpiredRefreshTokenStopsWithoutServerCall(t *testing.T) {
	clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  clock.Now().Add(10 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: clock.Now().Add(-time.Minute).Unix(), // already expired
	})
	require.NoError(t, st.Save())

	refresher := &credentialRefresher{
		state:      st,
		serverURL:  server.URL,
		httpClient: server.Client(),
		now:        clock.Now,
		wait:       func(context.Context, time.Duration) error { return nil },
		backoff:    defaultRefreshBackoff,
		logf:       t.Logf,
		margin:     2 * time.Minute,
	}
	stopped := false
	refresher.run(context.Background(), func() { stopped = true })

	assert.True(t, stopped, "an expired refresh token must stop relay renewal")
	assert.Zero(t, calls.Load(), "an expired refresh token must not hit the server")
}

// TestDaemon_RefreshLoop_GivenTransientRefreshFailure_WhenRetrySucceeds_ThenCredentialRotated
// covers the "log + retry with backoff" half of R14: a 5xx refresh failure is
// transient, retried on the configured backoff, and must never propagate to the
// daemon run loop.
func TestDaemon_RefreshLoop_GivenTransientRefreshFailure_WhenRetrySucceeds_ThenCredentialRotated(t *testing.T) {
	clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "boom", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-2","expires_in":900,"refresh_token":"refresh-2","refresh_expires_in":3600}`))
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  clock.Now().Add(time.Minute).Unix(), // due before the margin
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: clock.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	requested := make(chan time.Duration, 8)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refresher := &credentialRefresher{
		state:      st,
		serverURL:  server.URL,
		httpClient: server.Client(),
		now:        clock.Now,
		wait: func(loopCtx context.Context, delay time.Duration) error {
			requested <- delay
			select {
			case <-release:
				clock.Advance(delay)
				return nil
			case <-loopCtx.Done():
				return loopCtx.Err()
			}
		},
		backoff: defaultRefreshBackoff,
		logf:    t.Logf,
		margin:  2 * time.Minute,
	}
	go refresher.run(ctx, func() {})

	// The access token is already inside the margin, so the first wait is zero.
	select {
	case delay := <-requested:
		assert.Zero(t, delay, "an already-due access token must refresh immediately")
	case <-time.After(2 * time.Second):
		t.Fatal("refresher never attempted a refresh")
	}
	release <- struct{}{}
	require.Eventually(t, func() bool { return calls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)

	// The failed refresh must back off before retrying.
	select {
	case delay := <-requested:
		assert.Equal(t, time.Second, delay, "the first retry must wait the initial backoff")
	case <-time.After(2 * time.Second):
		t.Fatal("refresher never backed off after a transient failure")
	}
	release <- struct{}{}
	require.Eventually(t, func() bool { return calls.Load() == 2 }, 2*time.Second, 10*time.Millisecond)
	requireNextRefreshScheduled(t, requested)

	updated := st.Snapshot().Credential
	assert.Equal(t, "access-2", updated.AccessToken, "a transient failure must not prevent the eventual refresh")
	assert.Equal(t, "refresh-2", updated.RefreshToken)
}

// TestCredentialRefresher_RefreshNow_ConcurrentCallersSingleFlightOneHTTPRoundTrip
// is task 2's own single-flight guarantee (P2): refreshNow is the shared entry
// point HubLink's 401 path and the scheduled loop above both call, and two
// callers racing each other — the scenario a 401 landing mid-scheduled-refresh
// would create — must share one refresh HTTP round trip rather than each
// spending the (possibly single-use) refresh token.
func TestCredentialRefresher_RefreshNow_ConcurrentCallersSingleFlightOneHTTPRoundTrip(t *testing.T) {
	// synctest：synctest.Wait 只在两个调用方都停稳之后才返回——一个卡在刷新的 HTTP 往返里，
	// 另一个在等它加入的那次刷新。只看「请求到了一个」不够：第二个调用方若被调度得晚，
	// 会在第一次刷新已结束后才进 refreshNow，照规矩自己再刷一次，测试就假红。
	// 往返换成内存里的 RoundTripper，这样卡住的调用方才算「停稳」。
	synctest.Test(t, func(t *testing.T) {
		clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}
		var calls atomic.Int32
		proceed := make(chan struct{})
		transport := refreshRoundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			<-proceed
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"access-2","expires_in":900,"refresh_token":"refresh-2","refresh_expires_in":3600}`)),
			}, nil
		})

		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Login("account-42", state.AccountCredential{
			AccessToken:           "access-1",
			AccessTokenExpiresAt:  clock.Now().Add(15 * time.Minute).Unix(),
			RefreshToken:          "refresh-1",
			RefreshTokenExpiresAt: clock.Now().Add(24 * time.Hour).Unix(),
		})
		require.NoError(t, st.Save())

		refresher := &credentialRefresher{
			state: st, serverURL: "http://refresh.invalid", httpClient: &http.Client{Transport: transport},
			now: clock.Now, logf: t.Logf,
		}

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range 2 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = refresher.refreshNow(context.Background())
			}(i)
		}
		synctest.Wait()
		assert.Equal(t, int32(1), calls.Load(), "with both callers inside refreshNow, only one refresh may be in flight")
		close(proceed)
		wg.Wait()

		assert.Equal(t, int32(1), calls.Load(), "two concurrent refreshNow callers must share one HTTP round trip")
		assert.NoError(t, errs[0])
		assert.NoError(t, errs[1])
		assert.Equal(t, "access-2", st.Snapshot().Credential.AccessToken)
	})
}

// refreshRoundTripFunc 让测试在内存里应答刷新请求。
type refreshRoundTripFunc func(*http.Request) (*http.Response, error)

func (f refreshRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestCredentialRefresher_RefreshNow_GivenPermanentGrantRejection_ThenErrorWrapsRelayCredentialRejected
// covers the "refresh itself is rejected" half of P2: a confirmed invalid_grant
// must be reported through the same sentinel HubLink already uses for an
// unrefreshed 401, so the relay link's 401 handling can tell this apart from a
// transient failure without a second, parallel error taxonomy.
func TestCredentialRefresher_RefreshNow_GivenPermanentGrantRejection_ThenErrorWrapsRelayCredentialRejected(t *testing.T) {
	clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"invalid_grant","error_description":"refresh token revoked"}`, http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  clock.Now().Add(15 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: clock.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	refresher := &credentialRefresher{
		state: st, serverURL: server.URL, httpClient: server.Client(), now: clock.Now, logf: t.Logf,
	}
	err = refresher.refreshNow(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, relaytransport.ErrRelayCredentialRejected,
		"a server-confirmed invalid_grant must be reported the same way an unrefreshed 401 is")
	assert.Equal(t, "access-1", st.Snapshot().Credential.AccessToken, "a rejected refresh must not touch the stored credential")
}

// TestCredentialRefresher_RefreshNow_GivenTransientFailure_ThenErrorDoesNotWrapRelayCredentialRejected
// is the boundary the permanent-rejection test does not cover: a 5xx or
// network failure is not evidence the grant was rejected, so the caller (the
// relay link on a 401) must not mistake it for the permanent state.
func TestCredentialRefresher_RefreshNow_GivenTransientFailure_ThenErrorDoesNotWrapRelayCredentialRejected(t *testing.T) {
	clock := &refreshTestClock{now: time.Unix(1_700_000_000, 0)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  clock.Now().Add(15 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: clock.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	refresher := &credentialRefresher{
		state: st, serverURL: server.URL, httpClient: server.Client(), now: clock.Now, logf: t.Logf,
	}
	err = refresher.refreshNow(context.Background())
	require.Error(t, err)
	assert.NotErrorIs(t, err, relaytransport.ErrRelayCredentialRejected,
		"a transient 503 must not be reported as a permanent credential rejection")
	assert.Equal(t, "access-1", st.Snapshot().Credential.AccessToken)
}

// TestDaemon_GivenRelayRejectsTheStoredAccessToken_WhenTheDaemonRefreshesItOnce_ThenTheHubRedialsAndConnects
// is the end-to-end wiring proof for P2: a real Daemon built by New() — not a
// hand-assembled HubLink/credentialRefresher pair — must route a relay 401
// through its credential refresher and land connected, without a human
// re-login. This is the "upgrade without forcing anyone to log in again"
// scenario the spec's P2 describes.
func TestDaemon_GivenRelayRejectsTheStoredAccessToken_WhenTheDaemonRefreshesItOnce_ThenTheHubRedialsAndConnects(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  time.Now().Add(15 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	var relayAttempts, refreshCalls atomic.Int32
	upgrader := websocket.Upgrader{}
	connected := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth/token/refresh":
			refreshCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"access-2","expires_in":900,"refresh_token":"refresh-2","refresh_expires_in":3600}`))
		case "/v1/relay/daemon":
			attempt := relayAttempts.Add(1)
			if attempt == 1 {
				assert.Equal(t, "Bearer access-1", r.Header.Get("Authorization"), "the first dial presents the stale pre-upgrade token")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			assert.Equal(t, "Bearer access-2", r.Header.Get("Authorization"), "the redial must present the refreshed token")
			ws, upErr := upgrader.Upgrade(w, r, nil)
			if upErr != nil {
				return
			}
			defer func() { _ = ws.Close() }()
			connected <- struct{}{}
			for {
				if _, _, readErr := ws.ReadMessage(); readErr != nil {
					return
				}
			}
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	d, err := New(Options{DataDir: dir, AccountServerURL: server.URL})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hubDone := make(chan error, 1)
	go func() { hubDone <- d.hub.Run(ctx) }()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("hub never redialed successfully after the refresh")
	}
	assert.Equal(t, int32(1), refreshCalls.Load(), "the 401 must trigger exactly one credential refresh")
	assert.Equal(t, int32(2), relayAttempts.Load(), "one rejected dial plus one successful redial")

	cancel()
	select {
	case runErr := <-hubDone:
		require.NoError(t, runErr)
	case <-time.After(2 * time.Second):
		t.Fatal("hub link did not stop")
	}
}

type daemonPreparedPiRT struct {
	mu       sync.Mutex
	prepared []*daemonPreparedPiRun
	next     int
}

func newDaemonPreparedPiRT(ids ...string) *daemonPreparedPiRT {
	r := &daemonPreparedPiRT{}
	for _, id := range ids {
		r.prepared = append(r.prepared, &daemonPreparedPiRun{
			providerSessionID: id,
			events:            make(chan agentruntime.Event),
			closed:            make(chan struct{}),
		})
	}
	return r
}

func (*daemonPreparedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*daemonPreparedPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("daemon prepared Pi runtime must use PrepareRun")
}

func (r *daemonPreparedPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.next >= len(r.prepared) {
		return nil, errors.New("unexpected daemon Pi preparation")
	}
	prepared := r.prepared[r.next]
	r.next++
	return prepared, nil
}

type daemonPreparedPiRun struct {
	providerSessionID string
	events            chan agentruntime.Event
	closed            chan struct{}
	closeOnce         sync.Once
	finishOnce        sync.Once
}

func (p *daemonPreparedPiRun) ProviderSessionID() string { return p.providerSessionID }

func (p *daemonPreparedPiRun) Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return p.events, &agentruntime.RunResult{ProviderSessionID: p.providerSessionID}, nil
}

func (p *daemonPreparedPiRun) finish() {
	p.finishOnce.Do(func() { close(p.events) })
}

func (p *daemonPreparedPiRun) Close(context.Context) error {
	p.closeOnce.Do(func() {
		close(p.closed)
		p.finish()
	})
	return nil
}

func TestDaemon_ConnectionCleanupIsolatesReconnectWithSameSession(t *testing.T) {
	runtime := newDaemonPreparedPiRT("shared-native-session", "shared-native-session")
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypePiAgent, runtime)
	t.Cleanup(restore)
	d, stop := startTaskDaemon(t)
	defer stop()

	first, pair := pairDaemonClient(t, d, "sha256:cleanup-first")
	second := connectDaemonClient(t, d, "sha256:cleanup-first", pair)
	params := daemonPiRunParams(t, convID(501), "generation-first")
	prepareDaemonPi(t, first, params)

	require.NoError(t, first.Close())
	select {
	case <-runtime.prepared[0].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("first connection close did not close its real PreparedRun resource")
	}

	params.PermissionMode = "generation-second"
	prepareDaemonPi(t, second, params)
	select {
	case <-runtime.prepared[1].closed:
		t.Fatal("old connection cleanup closed the reconnect generation with the same session identities")
	case <-time.After(150 * time.Millisecond):
	}
	require.NoError(t, second.Close())
	select {
	case <-runtime.prepared[1].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("reconnect generation was not closed by its own connection")
	}
}

func TestDaemon_ShutdownClosesRunningPiGenerationBeforeReturning(t *testing.T) {
	runtime := newDaemonPreparedPiRT("shutdown-native-session")
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypePiAgent, runtime)
	t.Cleanup(restore)
	dir, err := os.MkdirTemp("", "ard-cleanup")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0})
	require.NoError(t, err)
	daemonCtx, cancelDaemon := context.WithCancel(context.Background())
	errC := make(chan error, 1)
	go func() { errC <- d.Run(daemonCtx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.lan != nil && d.lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)

	conn, _ := pairDaemonClient(t, d, "sha256:shutdown")
	params := daemonPiRunParams(t, convID(502), "generation-shutdown")
	ack := prepareDaemonPi(t, conn, params)
	params.ProviderSessionID = ack.ProviderSessionID
	callCtx, cancelCall := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelCall()
	runRequest, err := protowire.RunRequestToProto(params)
	require.NoError(t, err)
	require.NoError(t, protorpc.CallMessage(callCtx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), runRequest, &agentrewire.RuntimeRunResponse{}))

	cancelDaemon()
	select {
	case <-runtime.prepared[0].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("daemon shutdown returned without closing the running Pi generation")
	}
	select {
	case runErr := <-errC:
		assert.NoError(t, runErr)
	case <-time.After(daemonStopWait):
		t.Fatal("daemon Run did not wait boundedly for connection runtime cleanup")
	}
}

func TestDaemon_StartedPiTurnSurvivesConnectionCloseAndAllowsNextConnectionRun(t *testing.T) {
	runtime := newDaemonPreparedPiRT("survive-native-1", "survive-native-2")
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypePiAgent, runtime)
	t.Cleanup(restore)
	d, stop := startTaskDaemon(t)
	defer stop()

	first, pair := pairDaemonClient(t, d, "sha256:pi-survive")
	second := connectDaemonClient(t, d, "sha256:pi-survive", pair)
	params := daemonPiRunParams(t, convID(503), "generation-survive-1")
	ack := prepareDaemonPi(t, first, params)
	params.ProviderSessionID = ack.ProviderSessionID
	callCtx, cancelCall := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelCall()
	runRequest, err := protowire.RunRequestToProto(params)
	require.NoError(t, err)
	require.NoError(t, protorpc.CallMessage(callCtx, first.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), runRequest, &agentrewire.RuntimeRunResponse{}))

	// 关闭发起该轮的连接，轮次不得被中止。
	require.NoError(t, first.Close())
	select {
	case <-runtime.prepared[0].closed:
		t.Fatal("closing the originating connection aborted a started Pi turn")
	case <-time.After(150 * time.Millisecond):
	}

	// 自然结束后资源回收、会话落回 idle，另一条连接可以开启新一轮。
	runtime.prepared[0].finish()
	select {
	case <-runtime.prepared[0].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("started Pi turn did not finalize after completing")
	}
	require.Eventually(t, func() bool {
		rec, findErr := d.sessionStore.Find(context.Background(), "sha256:pi-survive", convID(503))
		return findErr == nil && rec != nil && rec.LifecycleState == wire.SessionLifecycleIdle
	}, 2*time.Second, 10*time.Millisecond, "persisted session must settle back to idle")

	nextParams := daemonPiRunParams(t, convID(503), "generation-survive-2")
	nextAck := prepareDaemonPi(t, second, nextParams)
	nextParams.ProviderSessionID = nextAck.ProviderSessionID
	nextReq, err := protowire.RunRequestToProto(nextParams)
	require.NoError(t, err)
	require.NoError(t, protorpc.CallMessage(callCtx, second.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), nextReq, &agentrewire.RuntimeRunResponse{}))
	runtime.prepared[1].finish()
	select {
	case <-runtime.prepared[1].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("next connection Pi turn did not finalize")
	}
}

func startTaskDaemon(t *testing.T) (*Daemon, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ard-cleanup")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errC := make(chan error, 1)
	go func() { errC <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.lan != nil && d.lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)
	return d, func() {
		cancel()
		awaitDaemonStopped(t, errC)
	}
}

func pairDaemonClient(t *testing.T, d *Daemon, fingerprint string) (*client.ProtobufClient, *agentrewire.AuthPairResponse) {
	t.Helper()
	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	result, err := conn.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-desktop", DeviceFingerprint: fingerprint})
	require.NoError(t, err)
	require.NotEmpty(t, result.GetDeviceToken())
	return conn, result
}

func connectDaemonClient(t *testing.T, d *Daemon, fingerprint string, pair *agentrewire.AuthPairResponse) *client.ProtobufClient {
	t.Helper()
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	_, err = conn.AuthConnect(ctx, &agentrewire.AuthConnectRequest{DeviceFingerprint: fingerprint, DeviceToken: pair.GetDeviceToken(), ExpectedDaemonFingerprint: pair.GetDaemonFingerprint()})
	require.NoError(t, err)
	return conn
}

func daemonPiRunParams(t *testing.T, conversationID string, generation string) wire.RunParams {
	t.Helper()
	backend, err := json.Marshal(engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
			Name: "pi",
		},
	})
	require.NoError(t, err)
	return wire.RunParams{
		Backend: json.RawMessage(backend), ConversationID: conversationID, PermissionMode: generation, Cwd: t.TempDir(), UserText: "hello",
	}
}

func prepareDaemonPi(t *testing.T, conn *client.ProtobufClient, params wire.RunParams) wire.RunAck {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := protowire.RunRequestToProto(params)
	require.NoError(t, err)
	registration := &agentrewire.RuntimeRunResponse{}
	require.NoError(t, protorpc.CallMessage(ctx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), request, registration))
	preparedPB := &agentrewire.RuntimeRunResponse{}
	require.NoError(t, protorpc.CallMessage(ctx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), request, preparedPB))
	prepared := wire.RunAck{ConversationID: preparedPB.GetConversationId(), ProviderSessionID: preparedPB.GetProviderSessionId()}
	require.NotEmpty(t, prepared.ProviderSessionID)
	return prepared
}

// TestDaemon_GivenLoggedOutAtStartup_WhenLoginLandsOnDisk_ThenTheRelayLinkPicksItUp
// 钉死「先起服务、后 agentred login」这条路径。
//
// 登录状态原本只在 New 里判一次：未登录启动的 daemon 连 HubLink 都不构造，之后
// 无论怎么登录都不会有中转链路——而 login 是另一个进程，它写完 state.json 就退出，
// 没有任何东西会回来把链路建起来。症状是设备在控制台恒显示离线，且没有一行日志
// 说明为什么，只能靠重启进程恢复。
func TestDaemon_GivenLoggedOutAtStartup_WhenLoginLandsOnDisk_ThenTheRelayLinkPicksItUp(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	// 未登录启动：链路必须已经存在并处于「解析不出端点」的等待态，而不是不存在。
	require.NotNil(t, d.hub, "未登录启动也要有中转链路，否则登录之后没有东西会把它建起来")
	require.NotNil(t, d.mux)
	assert.Empty(t, d.relayServerURL(), "还没登录时解析不出端点")

	// 另一个进程完成 login。
	other, err := state.Load(dir)
	require.NoError(t, err)
	other.Mutate(func(s *state.State) { s.AccountServerURL = "https://server.example" })
	other.Login("42", state.AccountCredential{DeviceID: 7, AccessToken: "at-1", RefreshToken: "rt-1"})
	require.NoError(t, other.Save())

	assert.Equal(t, "https://server.example", d.relayServerURL(),
		"下一次 dial 重新解析时就该看到这次登录")
	assert.Equal(t, "at-1", d.currentAccessToken(), "凭据也一并被采纳，dial 才带得上 Bearer")
}

func TestDaemon_GivenLoggedOutDaemon_WhenEngineRPCIsAuthenticated_ThenRejectsIt(t *testing.T) {
	d := startEngineDaemon(t, Options{DataDir: engineDataDir(t), LANHost: "127.0.0.1", LANPort: 0})
	conn, _ := pairDaemonClient(t, d, "sha256:engine-logged-out")
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	calls := []struct {
		name      string
		id        uint32
		req, resp proto.Message
	}{
		{"engine.test", uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST), &agentrewire.EngineTestRequest{ProviderKey: "provider-key"}, &agentrewire.EngineTestResponse{}},
		{"engine.discover", uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER), &agentrewire.EngineDiscoverRequest{ProviderKey: "provider-key"}, &agentrewire.EngineDiscoverResponse{}},
		{"engine.scan", uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_SCAN), &agentrewire.EngineScanRequest{}, &agentrewire.EngineScanResponse{}},
	}
	for _, call := range calls {
		err := protorpc.CallMessage(ctx, conn.Conn(), call.id, call.req, call.resp)
		require.Error(t, err, "%s must reject a logged-out daemon", call.name)
		var rpcErr *protorpc.Error
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(rpcerror.ErrUnauthorized.Code), rpcErr.Code, "%s must reject because it is logged out", call.name)
	}
}

// Given 一台已登录的 agentred,账号供应商在 state 里只有元数据,When 控制台对它做供应商测试与
// 模型发现,Then key 经设备凭据向账号服务器租来、只在内存里用(发现复用同一份),应答不带它,
// 用过之后 state.json 里也没有它的任何字节。
func TestDaemon_GivenLoggedInDaemon_WhenEngineRPCsAreCalled_ThenTheyLeaseTheKeyAndKeepItOffDisk(t *testing.T) {
	var leasePurposes []string
	var leaseMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case syncwire.PathProviderLease:
			assert.Equal(t, "Bearer device-access-token", r.Header.Get("Authorization"))
			var request syncwire.LeaseRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			leaseMu.Lock()
			leasePurposes = append(leasePurposes, request.Purpose)
			leaseMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": syncwire.LeaseResponse{
				ProviderKey: request.ProviderKey, APIKey: "daemon-engine-secret", ExpiresAt: time.Now().Add(30 * time.Minute).UnixMilli(),
			}})
		case "/chat/completions":
			assert.Equal(t, "Bearer daemon-engine-secret", r.Header.Get("Authorization"))
			_, err := w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
			require.NoError(t, err)
		case "/models":
			assert.Equal(t, "Bearer daemon-engine-secret", r.Header.Get("Authorization"))
			_, err := w.Write([]byte(`{"data":[{"id":"gpt-daemon","name":"Daemon GPT"}]}`))
			require.NoError(t, err)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	dir := engineDataDir(t)
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{AccessToken: "device-access-token"})
	st.Mutate(func(s *state.State) {
		s.LLMProviders["provider-key"] = state.LLMProviderMeta{
			Type: "openai-chat", BaseURL: server.URL,
			DefaultModelKey: "model-key",
			Models:          []state.LLMModelMeta{{ModelKey: "model-key", ModelID: "gpt-daemon", Enabled: true}},
		}
	})
	require.NoError(t, st.Save())

	d := startEngineDaemon(t, Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, AccountServerURL: server.URL})

	conn, _ := pairDaemonClient(t, d, "sha256:engine-claimed")
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	testResult, err := protorpc.CallMethod(ctx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST), &agentrewire.EngineTestRequest{ProviderKey: "provider-key"}, func() *agentrewire.EngineTestResponse { return &agentrewire.EngineTestResponse{} })
	require.NoError(t, err)
	assert.True(t, testResult.GetOk())
	assert.NotContains(t, mustJSON(t, testResult), "daemon-engine-secret")
	assert.NotContains(t, mustJSON(t, testResult), "provider-key")

	discovered, err := protorpc.CallMethod(ctx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER), &agentrewire.EngineDiscoverRequest{ProviderKey: "provider-key"}, func() *agentrewire.EngineDiscoverResponse { return &agentrewire.EngineDiscoverResponse{} })
	require.NoError(t, err)
	require.Len(t, discovered.GetModels(), 1)
	assert.Equal(t, "gpt-daemon", discovered.GetModels()[0].GetModelId())
	assert.Equal(t, "Daemon GPT", discovered.GetModels()[0].GetName())
	assert.NotContains(t, mustJSON(t, discovered), "daemon-engine-secret")
	assert.NotContains(t, mustJSON(t, discovered), "provider-key")

	scanned, err := protorpc.CallMethod(ctx, conn.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_SCAN), &agentrewire.EngineScanRequest{}, func() *agentrewire.EngineScanResponse { return &agentrewire.EngineScanResponse{} })
	require.NoError(t, err)
	assert.Len(t, scanned.GetItems(), 3)
	assert.NotContains(t, mustJSON(t, scanned), "path")
	assert.NotContains(t, mustJSON(t, scanned), "/")

	leaseMu.Lock()
	assert.Equal(t, []string{syncwire.LeasePurposeTest}, leasePurposes, "the test leases the key; discovery reuses the lease still held in memory")
	leaseMu.Unlock()
	require.NoError(t, d.state.Save())
	onDisk, err := os.ReadFile(filepath.Join(dir, "state.json")) //nolint:gosec // G304: the path is this test's own temp dir
	require.NoError(t, err)
	assert.NotContains(t, string(onDisk), "daemon-engine-secret", "a leased key never reaches state.json")
}

func engineDataDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ard-engine-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func startEngineDaemon(t *testing.T, opts Options) *Daemon {
	t.Helper()
	d, err := New(opts)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		select {
		case err := <-runErr:
			t.Fatalf("daemon failed before listening: %v", err)
		default:
		}
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.lan != nil && d.lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runErr:
			require.NoError(t, err)
		case <-time.After(daemonStopWait):
			t.Error("daemon did not stop")
		}
	})
	return d
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	return string(body)
}

// pooledSession 是一个假的常驻 CLI 会话:只记录自己有没有被关掉。
type pooledSession struct {
	once   sync.Once
	closed chan struct{}
}

func newPooledSession() *pooledSession {
	return &pooledSession{closed: make(chan struct{})}
}

func (p *pooledSession) Close(context.Context) error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

// Given 这台 daemon 上还留着跨轮常驻的 claude / codex 子进程会话, When daemon 关机,
// Then 它们必须被收掉。
//
// 从前关机只收 Pi generation(closeRuntimeConnections),CLISessionPool 里的 claude /
// codex 子进程一个都不释放。它们自带进程组,不会被 daemon 退出时的 SIGHUP 连坐 ——
// 于是每重启一次 agentred 就在机器上多留一批孤儿 CLI,还各自握着 MCP server 与网关 token。
func TestDaemon_GivenPooledCLISessions_WhenShuttingDown_ThenTheyAreReleased(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	session := newPooledSession()
	agentruntime.DefaultCLISessionPool().Put("daemon-shutdown-test", session)
	t.Cleanup(func() { agentruntime.DefaultCLISessionPool().Remove("daemon-shutdown-test") })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	d.shutdown(ctx)

	select {
	case <-session.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("关机没有释放常驻 CLI 子进程会话:daemon 退出后它们会变成孤儿")
	}
}

// ctxRecordingSession 记下 Close 被调用那一刻收到的 ctx 是否已经失效。
type ctxRecordingSession struct {
	called chan error
}

func (s *ctxRecordingSession) Close(ctx context.Context) error {
	s.called <- ctx.Err()
	return nil
}

// Given daemon 停止时传进来的上下文已经用尽(连接清理占光了它的预算), When 关机,
// Then 结束 agent 仍拿到自己的新预算:收尾 agent 的上下文没有失效。
func TestDaemon_GivenExhaustedCleanupContext_WhenShuttingDown_ThenAgentsStillGetTheirOwnBudget(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	session := &ctxRecordingSession{called: make(chan error, 4)}
	agentruntime.DefaultCLISessionPool().Put("daemon-shutdown-budget-test", session)
	t.Cleanup(func() { agentruntime.DefaultCLISessionPool().Remove("daemon-shutdown-budget-test") })
	t.Cleanup(cliprocess.ResetShutdownForTest)

	useRealAgentShutdown(t)
	spent, cancel := context.WithCancel(context.Background())
	cancel()
	d.shutdown(spent)

	select {
	case ctxErr := <-session.called:
		require.NoError(t, ctxErr, "agents are closed under their own budget, not the exhausted one")
	case <-time.After(2 * time.Second):
		t.Fatal("the pooled session was never closed")
	}
}

// Given daemon 关机, When 关机开始, Then 不再开新一轮(AdmitTurn 拒绝),
// 即使连接清理还在进行。
func TestDaemon_WhenShuttingDown_ThenNewTurnsAreRefused(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	t.Cleanup(cliprocess.ResetShutdownForTest)
	require.NoError(t, agentruntime.AdmitTurn())
	useRealAgentShutdown(t)

	d.shutdown(context.Background())

	require.ErrorIs(t, agentruntime.AdmitTurn(), agentruntime.ErrShuttingDown)
}

// Given 结束 agent 的那一步卡住不返回, When 关机, Then 它被自己的硬时限截断,
// 关机仍然返回(连接清理不会被它拖死)。
func TestDaemon_GivenAgentStopHangs_WhenShuttingDown_ThenShutdownStillReturnsWithinItsBound(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	t.Cleanup(cliprocess.ResetShutdownForTest)
	prevStop, prevLimit := shutdownAgents, agentStopHardLimit
	t.Cleanup(func() { shutdownAgents, agentStopHardLimit = prevStop, prevLimit })
	shutdownAgents = func(context.Context) { <-release }
	agentStopHardLimit = 100 * time.Millisecond

	returned := make(chan struct{})
	go func() { d.shutdown(context.Background()); close(returned) }()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("a hung agent stop blocked daemon shutdown past its hard limit")
	}
}

// Given 结束 agent 的预算是 ShutdownTimeout, When 看硬时限, Then 它在预算之上留了余量。
func TestDaemon_AgentStopHardLimitExceedsTheSharedBudget(t *testing.T) {
	require.Greater(t, agentStopHardLimit, agentruntime.ShutdownTimeout)
}

// Given daemon 装配中继链路,When 读取它配下去的帧上限,Then 与直连那条 WebSocket
// 同值。
//
// 两条路收的都是别的设备发来的字节。直连那条早就有界(protorpc/transport.go 的
// SetReadLimit),中继这条一直没有 —— 对面说多大就分配多大。这条用例钉住的是
// 「同一个数」:relaytransport 不 import protorpc(传输层不该反向依赖 RPC 层),
// 所以同源只能在这个装配点上守。
// 中继与直连共用同一个**载荷**预算,但两条线上跑的东西不是一回事:直连收裸载荷,
// 中继收的是服务端套过信封的载荷(2 字节长度 + 通道 ID)。所以中继那条的读上限要
// 正好高出一个信封头 —— 少了它,一份刚好顶格的合法载荷只因为路上被套了个信封就
// 触发 1009,而 1009 拆掉的是**整条**物理连接,那台机器上所有虚拟通道一起陪葬。
func TestDaemon_RelayLinkSharesTheDirectFrameBound(t *testing.T) {
	require.Equal(t, protorpc.MaxFrameBytes+relaytransport.MaxEnvelopeBytes,
		relayLinkOptions().MaxFrameBytes,
		"中继的读上限必须是直连的载荷预算加一个信封头")
	require.Positive(t, relayLinkOptions().MaxFrameBytes)
}

// 载荷预算与服务端那侧必须是同一个数(agentre-server 的 relayws.MaxPayloadBytes)。
// 两个仓各自写一份字面量,没有编译器会替我们发现它们漂开,所以这里把数字本身钉住。
func TestDaemon_PayloadBudgetMatchesTheRelayServer(t *testing.T) {
	// 两个数如今各有唯一的主人(pkg/wire 的 wirelimits 与 relayenvelope),三个宿主
	// 取的是同一个常量,漂移不再靠人记着同时改两处。这里留下的是一条**独立的字面量
	// 锚**:它不防跨仓漂移(那已经由类型系统防住了),它防的是有人顺手把预算本身改掉。
	require.Equal(t, int64(10<<20), wirelimits.MaxPayloadBytes,
		"载荷预算是整条链路共用的数,改它要先想清楚 1009 会拆掉整条物理连接")
	require.Equal(t, int64(2+128), relaytransport.MaxEnvelopeBytes,
		"信封头余量 = 2 字节长度前缀 + 通道 ID 上限")
}

// convID 是 rig 里那台桌面端为它本机第 n 条会话交出去的对话身份 —— **测试装置
// 自己约定的值**:生产上这个值读自 chat_sessions.conversation_id 那一列(桌面端由
// chat_svc 经 remote.WithConversationIDResolver 注入),而这里没有那张表,所以 rig
// 把这个函数原样注入给 remote.Runtime,用例断言的就是它。
//
// 取值后 12 位随会话号递增(按 id 排序即按会话号排序),连接注册表那几个用例只要一个
// 合法 uuid,用它同样合适。
func convID(n int64) string {
	return fmt.Sprintf("018f4c1a-0000-7000-8000-%012x", n)
}

// TestDaemon_EveryTableHasAutoIncrementIDPrimaryKey 钉死 agentred 库的行身份约定：迁移
// 建出的每一张表都以单列 `id` 为主键，且该列自增。
//
// 与桌面端 internal/bootstrap 的同名用例是同一条约定的两半：两个 migrations 包互不引用，
// 却共用同一份实体与仓储代码（transcript_entity / transcript_repo），表结构错一格就是同
// 一行代码在两台机器上写出两种结果。
func TestDaemon_EveryTableHasAutoIncrementIDPrimaryKey(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	var tables []struct {
		Name string `gorm:"column:name"`
		SQL  string `gorm:"column:sql"`
	}
	require.NoError(t, d.db.Raw(`SELECT name, sql FROM sqlite_master
WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'migrations'`).Scan(&tables).Error)
	require.NotEmpty(t, tables, "migration chain produced no tables")

	for _, table := range tables {
		t.Run(table.Name, func(t *testing.T) {
			var cols []struct {
				Name string `gorm:"column:name"`
				Type string `gorm:"column:type"`
				PK   int    `gorm:"column:pk"`
			}
			require.NoError(t, d.db.Raw(`SELECT name, type, pk FROM pragma_table_info(?)`, table.Name).
				Scan(&cols).Error)
			var pk []string
			for _, col := range cols {
				if col.PK > 0 {
					pk = append(pk, col.Name)
					if col.Name == "id" {
						assert.True(t, strings.EqualFold(col.Type, "INTEGER"),
							"id column type = %q, want INTEGER", col.Type)
					}
				}
			}
			assert.Equal(t, []string{"id"}, pk)
			assert.Contains(t, strings.ToUpper(table.SQL), "AUTOINCREMENT",
				"primary key is not AUTOINCREMENT; DDL:\n%s", table.SQL)
		})
	}
}

// agentredBaselineMigrationIDs 是 agentred 首发基线的两份迁移编号(规格 2026-11-30
// 「迁移基线」):会话与转录、端口转发。
//
// 编号全部是新取的:gormigrate 只按编号跳过已执行过的迁移,沿用旧链编号的基线会在旧库上
// 被静默跳过,于是「旧库在第一条语句失败」这条边界根本不会被触发。
var agentredBaselineMigrationIDs = []string{"202612010101", "202612010102"}

// assertAgentredLedgerStartsWithBaseline 只固定开头两条:基线之后照常在末尾追加迁移。
func assertAgentredLedgerStartsWithBaseline(t *testing.T, ids []string) {
	t.Helper()
	n := len(agentredBaselineMigrationIDs)
	require.GreaterOrEqual(t, len(ids), n, "migrations ledger = %v, want it to start with %v", ids, agentredBaselineMigrationIDs)
	assert.Equal(t, agentredBaselineMigrationIDs, ids[:n],
		"migrations ledger = %v, want it to start with %v", ids, agentredBaselineMigrationIDs)
}

// TestDaemon_BaselineMigrationsAreTwoFixedIDs 钉死首发基线的编号清单:全新库的迁移记录必须
// 以这两条开头,少一条、换了编号或中间插一条都会失败。
func TestDaemon_BaselineMigrationsAreTwoFixedIDs(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	var ids []string
	require.NoError(t, d.db.Raw("SELECT id FROM migrations ORDER BY id").Scan(&ids).Error)
	assertAgentredLedgerStartsWithBaseline(t, ids)
}

// TestDaemon_SecondStartAddsNoRecordsOrSchemaChanges 钉死真实启动路径上的幂等:同一份数据
// 目录起两次,迁移记录、表结构和任何一张表的任何一行都没变。
func TestDaemon_SecondStartAddsNoRecordsOrSchemaChanges(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(first.db) })
	before := sqlitesnap.Take(t, first.db)

	var firstIDs []string
	require.NoError(t, first.db.Raw("SELECT id FROM migrations ORDER BY id").Scan(&firstIDs).Error)

	second, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(second.db) })
	after := sqlitesnap.Take(t, second.db)

	var secondIDs []string
	require.NoError(t, second.db.Raw("SELECT id FROM migrations ORDER BY id").Scan(&secondIDs).Error)
	assertAgentredLedgerStartsWithBaseline(t, secondIDs)
	assert.Equal(t, firstIDs, secondIDs, "second start added or removed migration records")
	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("second start changed the database: %s", line)
	}
}

// seedExistingAgentredDatabase 造一份「旧库」:已经有 daemon_sessions(含一行数据)和一条
// 旧迁移记录。基线第一条语句就撞上它。
func seedExistingAgentredDatabase(t *testing.T, path string) {
	t.Helper()
	gormDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() on %s: %v", path, err)
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			t.Fatalf("close sqlite %s: %v", path, err)
		}
	}()

	for _, stmt := range []string{
		`CREATE TABLE migrations (id TEXT, PRIMARY KEY (id))`,
		`INSERT INTO migrations (id) VALUES ('202609040101')`,
		`CREATE TABLE daemon_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL,
	peer_fingerprint TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT ''
)`,
		`INSERT INTO daemon_sessions (conversation_id, peer_fingerprint, title)
VALUES ('kept-conversation', 'sha256:kept', 'kept')`,
	} {
		if err := gormDB.Exec(stmt).Error; err != nil {
			t.Fatalf("seed existing database: %v\n%s", err, stmt)
		}
	}
}

// TestDaemon_RefusesADatabaseThatAlreadyHasDaemonSessions 钉死旧库的边界:库里已经有
// daemon_sessions(带一行数据)和一条旧迁移记录时,启动在第一条建表语句失败;失败后表结构、
// 数据和迁移记录一格都不变(整轮迁移连同迁移记录一起回滚)。
func TestDaemon_RefusesADatabaseThatAlreadyHasDaemonSessions(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "agentred.db")
	seedExistingAgentredDatabase(t, dbPath)
	before := snapshotAgentredDBFile(t, dbPath)

	_, err := New(Options{DataDir: dir})
	require.Error(t, err, "New() succeeded on a database that already has daemon_sessions")
	assert.Contains(t, err.Error(), "table daemon_sessions already exists",
		"New() error = %v, want the first baseline statement to fail", err)

	// 重新打开同一份文件既是「再读一遍」也是「句柄已释放」:失败路径上 daemon.go 会关库。
	after := snapshotAgentredDBFile(t, dbPath)
	for _, line := range sqlitesnap.Diff(before, after) {
		t.Errorf("failed startup changed the existing database: %s", line)
	}

	// WAL 的 -wal / -shm 随最后一个连接关闭一起消失;它们还留着说明失败路径漏了一个句柄。
	for _, suffix := range []string{"-wal", "-shm"} {
		_, statErr := os.Stat(dbPath + suffix)
		assert.True(t, os.IsNotExist(statErr), "sidecar %s still exists after a failed New(): %v", suffix, statErr)
	}
}

// TestDaemon_BaselineFailureRollsBackTheWholeChain 钉死「整轮迁移是一个事务」:只预先建出
// 第二份迁移的表,第一份会完整跑完并写下记录,到第二份才撞车。此时第一份建的表、索引和
// 迁移记录(包括 migrations 表本身)都必须回滚 —— 只让第一条语句失败测不出这一点,
// 因为那时有没有事务结果都一样。
func TestDaemon_BaselineFailureRollsBackTheWholeChain(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "agentred.db")
	gormDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, gormDB.Exec(`CREATE TABLE port_forwards (id INTEGER PRIMARY KEY AUTOINCREMENT)`).Error)
	closeDB(gormDB)
	before := snapshotAgentredDBFile(t, dbPath)

	_, err = New(Options{DataDir: dir})
	require.Error(t, err, "New() succeeded with port_forwards already present")
	assert.Contains(t, err.Error(), "table port_forwards already exists")

	for _, line := range sqlitesnap.Diff(before, snapshotAgentredDBFile(t, dbPath)) {
		t.Errorf("a failed migration left changes behind: %s", line)
	}
}

func snapshotAgentredDBFile(t *testing.T, path string) sqlitesnap.Snapshot {
	t.Helper()
	gormDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("DB() on %s: %v", path, err)
	}
	defer func() { _ = sqlDB.Close() }()
	return sqlitesnap.Take(t, gormDB)
}

// ---- Task 7: direct-credential reconciliation (D12/D13) ----
//
// agentred periodically reconciles state.DirectCredentials against the
// account server's device list (GET /v1/devices, the same shape the desktop
// decodes in internal/service/server_svc/devices.go): a desktop fingerprint
// absent from the list, or present with a non-active status, had its direct
// credential revoked or the desktop removed from the account (D12). A GET
// failure of any kind — network, timeout, 5xx, an unrefreshable 401, or a
// malformed body — must never delete a stored credential (D13): a revocation
// only takes effect once a reconciliation actually observes it.

// loadDirectCredentialTestState logs a fresh on-disk state into "account-42"
// and seeds it with the given desktop direct credentials.
func loadDirectCredentialTestState(t *testing.T, credentials map[string]string) *state.State {
	t.Helper()
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{AccessToken: "access-1"})
	for fingerprint, credential := range credentials {
		_, _, err := st.EnsureDirectCredential(fingerprint, "account-42", credential)
		require.NoError(t, err)
	}
	require.NoError(t, st.Save())
	return st
}

// writeDeviceListResponse answers a GET /v1/devices request through cago's
// {code, data} envelope, matching cagoenvelope.Decode's contract.
func writeDeviceListResponse(t *testing.T, w http.ResponseWriter, devices []deviceListItem) {
	t.Helper()
	body := struct {
		Code int `json:"code"`
		Data struct {
			Devices []deviceListItem `json:"devices"`
		} `json:"data"`
	}{}
	if devices == nil {
		// The server builds the list with make(): an account without devices answers [], never null.
		devices = []deviceListItem{}
	}
	body.Data.Devices = devices
	w.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(w).Encode(body))
}

// TestDirectCredentialReconciler_ReconcileOnce_AppliesDeviceListToStoredDirectCredentials
// covers D12's core mapping: a fingerprint absent from the account's device
// list, or listed but not active, loses its stored direct credential; a
// fingerprint listed active under kind=desktop keeps it; a fingerprint
// reported only under a non-desktop kind must not count as evidence the
// desktop is still active (only a desktop's own row vouches for its
// credential).
func TestDirectCredentialReconciler_ReconcileOnce_AppliesDeviceListToStoredDirectCredentials(t *testing.T) {
	cases := []struct {
		name    string
		devices []deviceListItem
		deleted bool
	}{
		{
			name:    "fingerprint absent from the device list",
			devices: nil,
			deleted: true,
		},
		{
			name:    "fingerprint present but revoked (non-active status)",
			devices: []deviceListItem{{Fingerprint: "sha256:desk-a", Kind: "desktop", Status: 2}},
			deleted: true,
		},
		{
			name:    "fingerprint present, kind=desktop, active status",
			devices: []deviceListItem{{Fingerprint: "sha256:desk-a", Kind: "desktop", Status: 1}},
			deleted: false,
		},
		{
			name:    "fingerprint present only under a non-desktop kind",
			devices: []deviceListItem{{Fingerprint: "sha256:desk-a", Kind: "agentred", Status: 1}},
			deleted: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred"})
			auths := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/v1/devices", r.URL.Path)
				auths <- r.Header.Get("Authorization")
				writeDeviceListResponse(t, w, tc.devices)
			}))
			t.Cleanup(server.Close)

			reconciler := &directCredentialReconciler{
				state:       st,
				http:        server.Client(),
				serverURL:   func() string { return server.URL },
				accessToken: func() string { return "access-1" },
				refresh:     func(context.Context) error { return nil },
				logf:        t.Logf,
			}
			reconciler.reconcileOnce(context.Background())

			select {
			case auth := <-auths:
				assert.Equal(t, "Bearer access-1", auth, "the reconcile must present the daemon's own device access token")
			case <-time.After(time.Second):
				t.Fatal("reconcile never called GET /v1/devices")
			}

			_, ok := st.Snapshot().DirectCredentials["sha256:desk-a"]
			if tc.deleted {
				assert.False(t, ok, "the stored direct credential must have been deleted")
			} else {
				assert.True(t, ok, "the stored direct credential must have been kept")
			}
		})
	}
}

// TestDirectCredentialReconciler_ReconcileOnce_GivenRequestFailureOfAnyKind_KeepsAllStoredCredentials
// is D13's floor: a network error, a timeout, a 5xx, a malformed 2xx body, or
// a 401 whose refresh itself fails must all leave every stored direct
// credential untouched — a revocation this reconcile could not actually
// observe must not take effect.
func TestDirectCredentialReconciler_ReconcileOnce_GivenRequestFailureOfAnyKind_KeepsAllStoredCredentials(t *testing.T) {
	cases := []struct {
		name   string
		server func(t *testing.T) (baseURL string, client *http.Client)
	}{
		{
			name: "network error (nothing listening)",
			server: func(t *testing.T) (string, *http.Client) {
				return "http://127.0.0.1:1", &http.Client{Timeout: 200 * time.Millisecond}
			},
		},
		{
			name: "request timeout",
			server: func(t *testing.T) (string, *http.Client) {
				s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					time.Sleep(100 * time.Millisecond)
				}))
				t.Cleanup(s.Close)
				return s.URL, &http.Client{Timeout: 5 * time.Millisecond}
			},
		},
		{
			name: "account server 5xx",
			server: func(t *testing.T) (string, *http.Client) {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "boom", http.StatusServiceUnavailable)
				}))
				t.Cleanup(s.Close)
				return s.URL, s.Client()
			},
		},
		{
			name: "malformed 2xx body",
			server: func(t *testing.T) (string, *http.Client) {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte("not json"))
				}))
				t.Cleanup(s.Close)
				return s.URL, s.Client()
			},
		},
		{
			name: "401 and the refresh itself fails",
			server: func(t *testing.T) (string, *http.Client) {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				}))
				t.Cleanup(s.Close)
				return s.URL, s.Client()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred"})
			baseURL, client := tc.server(t)
			reconciler := &directCredentialReconciler{
				state:       st,
				http:        client,
				serverURL:   func() string { return baseURL },
				accessToken: func() string { return "access-1" },
				refresh:     func(context.Context) error { return errors.New("refresh failed") },
				logf:        t.Logf,
			}
			reconciler.reconcileOnce(context.Background())

			_, ok := st.Snapshot().DirectCredentials["sha256:desk-a"]
			assert.True(t, ok, "a %s must not delete any stored direct credential", tc.name)
		})
	}
}

// TestDirectCredentialReconciler_ReconcileOnce_Given401_WhenRefreshSucceeds_ThenRetriesOnceWithTheFreshToken
// covers the 401 recovery path: exactly one refresh, exactly one retried GET
// bearing the refreshed token, and the retried answer is the one actually
// applied — not silently discarded after the refresh succeeded.
func TestDirectCredentialReconciler_ReconcileOnce_Given401_WhenRefreshSucceeds_ThenRetriesOnceWithTheFreshToken(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var auths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if n == 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// The desktop is absent from this (post-refresh) answer, so applying
		// it must delete the stored credential — proof the retry's answer,
		// not the failed first attempt, drove the outcome.
		writeDeviceListResponse(t, w, nil)
	}))
	t.Cleanup(server.Close)

	st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred"})
	token := "access-1"
	var refreshCalls atomic.Int32
	reconciler := &directCredentialReconciler{
		state:       st,
		http:        server.Client(),
		serverURL:   func() string { return server.URL },
		accessToken: func() string { return token },
		refresh: func(context.Context) error {
			refreshCalls.Add(1)
			token = "access-2"
			return nil
		},
		logf: t.Logf,
	}
	reconciler.reconcileOnce(context.Background())

	assert.Equal(t, int32(1), refreshCalls.Load(), "a 401 must trigger exactly one refresh")
	assert.Equal(t, int32(2), calls.Load(), "the daemon must retry the GET exactly once after refreshing")
	mu.Lock()
	require.Len(t, auths, 2)
	assert.Equal(t, "Bearer access-2", auths[1], "the retry must present the freshly refreshed token")
	mu.Unlock()
	_, ok := st.Snapshot().DirectCredentials["sha256:desk-a"]
	assert.False(t, ok, "the retried GET's answer must be the one applied")
}

// TestDirectCredentialReconciler_ReconcileOnce_GivenNoAccountServerOrAccessToken_ThenMakesNoRequest
// is the logged-out floor: with no account server or access token to present
// (exactly what a daemon that has never logged in, or just logged out,
// resolves), the reconciler must not call the account server at all — not
// even to receive and discard a response.
func TestDirectCredentialReconciler_ReconcileOnce_GivenNoAccountServerOrAccessToken_ThenMakesNoRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	t.Cleanup(server.Close)

	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	reconciler := &directCredentialReconciler{
		state:       st,
		http:        server.Client(),
		serverURL:   func() string { return "" },
		accessToken: func() string { return "" },
		refresh:     func(context.Context) error { return nil },
		logf:        t.Logf,
	}
	reconciler.reconcileOnce(context.Background())

	assert.Equal(t, int32(0), calls.Load(), "a logged-out daemon must not call the account server")
}

// TestDirectCredentialReconciler_ReconcileOnce_ConcurrentEnsureDirectCredential_ForAnUnrelatedDesktopSurvives
// covers the interleave the review boundary calls out by name: apply() must
// name the specific stale fingerprints to delete (state.DeleteDirectCredentials)
// rather than rebuild and replace the whole map — the latter would silently
// drop whatever a concurrent auto-direct handshake
// (state.EnsureDirectCredential) had just recorded for a different, already
// active desktop. The GET response is held open until the concurrent
// handshake has landed, so the credential for "sha256:desk-b" exists in state
// strictly before apply() reads it — and it must still be there afterward.
func TestDirectCredentialReconciler_ReconcileOnce_ConcurrentEnsureDirectCredential_ForAnUnrelatedDesktopSurvives(t *testing.T) {
	st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred-a"})

	proceed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-proceed
		writeDeviceListResponse(t, w, []deviceListItem{
			{Fingerprint: "sha256:desk-a", Kind: "desktop", Status: 2}, // revoked
			{Fingerprint: "sha256:desk-b", Kind: "desktop", Status: 1}, // active
		})
	}))
	t.Cleanup(server.Close)

	reconciler := &directCredentialReconciler{
		state:       st,
		http:        server.Client(),
		serverURL:   func() string { return server.URL },
		accessToken: func() string { return "access-1" },
		refresh:     func(context.Context) error { return nil },
		logf:        t.Logf,
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		reconciler.reconcileOnce(context.Background())
	}()

	_, issued, err := st.EnsureDirectCredential("sha256:desk-b", "account-42", "direct-cred-b")
	require.NoError(t, err)
	require.True(t, issued)
	close(proceed)
	<-done

	snap := st.Snapshot()
	_, deskAKept := snap.DirectCredentials["sha256:desk-a"]
	assert.False(t, deskAKept, "the revoked desktop's credential must still be deleted")
	deskB, deskBKept := snap.DirectCredentials["sha256:desk-b"]
	assert.True(t, deskBKept, "a credential issued concurrently with the reconcile must not be lost")
	assert.Equal(t, "direct-cred-b", deskB.Credential)
}

// TestDirectCredentialReconciler_ReconcileOnce_CredentialIssuedWhileTheListIsInFlight_IsNotJudgedByThatList
// covers the other half of the same interleave: a desktop whose credential is
// issued while GET /v1/devices is in flight (it logged in after the server
// built that list) is absent from the answer, yet that absence observed
// nothing about it. Only credentials already on file when the fetch began may
// be judged by its answer; a newer one waits for the next reconciliation.
func TestDirectCredentialReconciler_ReconcileOnce_CredentialIssuedWhileTheListIsInFlight_IsNotJudgedByThatList(t *testing.T) {
	st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred-a"})

	requested := make(chan struct{})
	proceed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requested)
		<-proceed
		// Built before desk-b existed on the server: desk-a revoked, desk-b unknown.
		writeDeviceListResponse(t, w, []deviceListItem{{Fingerprint: "sha256:desk-a", Kind: "desktop", Status: 2}})
	}))
	t.Cleanup(server.Close)

	reconciler := &directCredentialReconciler{
		state:       st,
		http:        server.Client(),
		serverURL:   func() string { return server.URL },
		accessToken: func() string { return "access-1" },
		refresh:     func(context.Context) error { return nil },
		logf:        t.Logf,
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		reconciler.reconcileOnce(context.Background())
	}()

	<-requested
	_, issued, err := st.EnsureDirectCredential("sha256:desk-b", "account-42", "direct-cred-b")
	require.NoError(t, err)
	require.True(t, issued)
	close(proceed)
	<-done

	snap := st.Snapshot()
	_, deskAKept := snap.DirectCredentials["sha256:desk-a"]
	assert.False(t, deskAKept, "the revoked desktop's credential must still be deleted")
	_, deskBKept := snap.DirectCredentials["sha256:desk-b"]
	assert.True(t, deskBKept, "a credential issued after the list was requested must not be deleted by that list")
}

// TestDirectCredentialReconciler_ReconcileOnce_Given2xxWithoutADeviceList_KeepsAllStoredCredentials
// is D13 for a body that parses but is not the contract (a proxy or gateway
// answering 200 with an empty envelope): no device list is not "no devices",
// so nothing may be deleted.
func TestDirectCredentialReconciler_ReconcileOnce_Given2xxWithoutADeviceList_KeepsAllStoredCredentials(t *testing.T) {
	for _, body := range []string{`{}`, `{"code":0,"data":null}`, `{"code":0,"data":{}}`} {
		t.Run(body, func(t *testing.T) {
			st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred"})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(server.Close)

			reconciler := &directCredentialReconciler{
				state:       st,
				http:        server.Client(),
				serverURL:   func() string { return server.URL },
				accessToken: func() string { return "access-1" },
				refresh:     func(context.Context) error { return nil },
				logf:        t.Logf,
			}
			reconciler.reconcileOnce(context.Background())

			_, ok := st.Snapshot().DirectCredentials["sha256:desk-a"]
			assert.True(t, ok, "a 2xx body without a device list must not delete any stored direct credential")
		})
	}
}

// TestDirectCredentialReconciler_ReconcileOnce_GivenNoCredentialOnFile_ThenMakesNoRequest
// pins that a logged-in daemon with nothing to reconcile does not poll the
// account server's device list every minute for an answer it cannot use.
func TestDirectCredentialReconciler_ReconcileOnce_GivenNoCredentialOnFile_ThenMakesNoRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeDeviceListResponse(t, w, nil)
	}))
	t.Cleanup(server.Close)

	reconciler := &directCredentialReconciler{
		state:       loadDirectCredentialTestState(t, nil),
		http:        server.Client(),
		serverURL:   func() string { return server.URL },
		accessToken: func() string { return "access-1" },
		refresh:     func(context.Context) error { return nil },
		logf:        t.Logf,
	}
	reconciler.reconcileOnce(context.Background())

	assert.Equal(t, int32(0), calls.Load(), "no stored direct credential means nothing to reconcile")
}

// TestDirectCredentialReconciler_Run_ReconcilesOnTheSameOneMinuteCadence pins
// the periodic schedule: the loop asks to wait one minute — the retired
// revocation poller's own cadence — before every tick, using the injectable
// wait seam so the test drives ticks deterministically instead of sleeping.
func TestDirectCredentialReconciler_Run_ReconcilesOnTheSameOneMinuteCadence(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Keeps the desktop active, so every tick still has a credential to reconcile.
		writeDeviceListResponse(t, w, []deviceListItem{{Fingerprint: "sha256:desk-a", Kind: "desktop", Status: 1}})
	}))
	t.Cleanup(server.Close)

	st := loadDirectCredentialTestState(t, map[string]string{"sha256:desk-a": "direct-cred"})
	requested := make(chan time.Duration, 8)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reconciler := &directCredentialReconciler{
		state:       st,
		http:        server.Client(),
		serverURL:   func() string { return server.URL },
		accessToken: func() string { return "access-1" },
		refresh:     func(context.Context) error { return nil },
		interval:    time.Minute,
		wait: func(loopCtx context.Context, delay time.Duration) error {
			requested <- delay
			select {
			case <-release:
				return nil
			case <-loopCtx.Done():
				return loopCtx.Err()
			}
		},
		logf: t.Logf,
	}
	go reconciler.run(ctx)

	for tick := range 2 {
		select {
		case delay := <-requested:
			assert.Equal(t, time.Minute, delay, "tick %d must wait exactly one minute", tick+1)
		case <-time.After(2 * time.Second):
			t.Fatalf("reconciler never scheduled tick %d", tick+1)
		}
		release <- struct{}{}
		want := int32(tick + 1)
		require.Eventually(t, func() bool { return calls.Load() == want }, 2*time.Second, 10*time.Millisecond)
	}
}

// TestDaemon_GivenRelayReconnects_ThenReconcilesDirectCredentialsImmediately
// is the end-to-end wiring proof: a real Daemon built by New() must reconcile
// right after a successful relay (re)connect — the same hook that already
// triggers the engine-snapshot pull — instead of waiting for the next
// one-minute tick (D12's "重新连上 server 时立即对账").
func TestDaemon_GivenRelayReconnects_ThenReconcilesDirectCredentialsImmediately(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken:           "access-1",
		AccessTokenExpiresAt:  time.Now().Add(15 * time.Minute).Unix(),
		RefreshToken:          "refresh-1",
		RefreshTokenExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
	})
	// Stale on file: the account server no longer lists this desktop. Only the
	// immediate post-connect reconcile (not the 1-minute tick, far outside
	// this test's timeout) can be the thing that prunes it.
	_, _, err = st.EnsureDirectCredential("sha256:desk-a", "account-42", "direct-cred")
	require.NoError(t, err)
	require.NoError(t, st.Save())

	upgrader := websocket.Upgrader{}
	devicesHit := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay/daemon":
			ws, upErr := upgrader.Upgrade(w, r, nil)
			if upErr != nil {
				return
			}
			defer func() { _ = ws.Close() }()
			for {
				if _, _, readErr := ws.ReadMessage(); readErr != nil {
					return
				}
			}
		case "/v1/devices":
			writeDeviceListResponse(t, w, nil)
			select {
			case devicesHit <- struct{}{}:
			default:
			}
		default:
			// The engine-snapshot pull the same reconnect hook also triggers
			// (task 7 shares the hook, not the endpoint) hits its own path;
			// this test only cares about /v1/devices.
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	d, err := New(Options{DataDir: dir, AccountServerURL: server.URL})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d.startEngineSnapshotPulls(ctx)
	go func() { _ = d.hub.Run(ctx) }()

	select {
	case <-devicesHit:
	case <-time.After(2 * time.Second):
		t.Fatal("relay reconnect never triggered an immediate GET /v1/devices")
	}

	require.Eventually(t, func() bool {
		_, ok := d.state.Snapshot().DirectCredentials["sha256:desk-a"]
		return !ok
	}, 2*time.Second, 10*time.Millisecond, "the immediate post-connect reconcile must prune the stale direct credential")
}

// seedSettleCards 往 agentred 库里一条会话写一条 assistant 消息,里面是给定状态的卡
// (tool_call_id 即键),交回会话数字主键与消息 id。
func seedSettleCards(t *testing.T, gdb *gorm.DB, conversationID string, cards map[string]*transcriptblocks.SubagentStateBlock, order []string) (int64, int64) {
	t.Helper()
	ctx := dbpkg.WithContextDB(context.Background(), gdb)
	require.NoError(t, session_repo.Session().Upsert(ctx, &session_repo.DaemonSession{
		ConversationID: conversationID, PeerFingerprint: "peerA", LifecycleState: wire.SessionLifecycleIdle,
	}))
	sessionID, err := session_repo.Session().LocalID(ctx, conversationID)
	require.NoError(t, err)
	bs := make([]agentblocks.ContentBlock, 0, len(order))
	for _, id := range order {
		bs = append(bs, cards[id])
	}
	msg := &transcript_entity.Message{SessionID: sessionID, Role: "assistant", Seq: 1}
	require.NoError(t, msg.SetBlocks(bs))
	require.NoError(t, transcript_repo.Message().Create(ctx, msg))
	return sessionID, msg.ID
}

func settleCardStatuses(t *testing.T, gdb *gorm.DB, messageID int64) map[string]string {
	t.Helper()
	msg, err := transcript_repo.Message().Find(dbpkg.WithContextDB(context.Background(), gdb), messageID)
	require.NoError(t, err)
	bs, err := msg.GetBlocks()
	require.NoError(t, err)
	out := map[string]string{}
	for _, b := range bs {
		switch c := b.(type) {
		case *transcriptblocks.SubagentStateBlock:
			out[c.ParentToolCallID] = c.Status
		case transcriptblocks.SubagentStateBlock:
			out[c.ParentToolCallID] = c.Status
		}
	}
	return out
}

// Given 上一个 agentred 进程留下没有结果的原生卡(子代理、命令、旧状态 stopped)、已完成的卡和
// agrctl 卡,且没有任何对端在线;When 新进程启动(接受连接之前);Then 原生卡按共用规则收尾,
// 其余不变,改过的卡取到新的持久序号(重连的桌面端从台账补得到),第二次启动什么都不再变。
func TestDaemon_GivenUnfinishedNativeCards_WhenStarting_ThenSettledWithDurableSeqsAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	cards := map[string]*transcriptblocks.SubagentStateBlock{
		"agent":   {ParentToolCallID: "agent", Kind: "local_agent", Status: "running", TaskID: "t-agent"},
		"bash":    {ParentToolCallID: "bash", Kind: "local_bash", Status: "running", TaskID: "t-bash"},
		"legacy":  {ParentToolCallID: "legacy", Kind: "local_bash", Status: "stopped"},
		"done":    {ParentToolCallID: "done", Kind: "local_agent", Status: "completed"},
		"agrctl":  {ParentToolCallID: "agrctl", Status: "running", Origin: agentruntime.SubagentOriginAgrctl},
		"waiting": {ParentToolCallID: "waiting", Kind: "local_agent", Status: "waiting"},
	}
	sessionID, messageID := seedSettleCards(t, first.db, "conv-settle", cards,
		[]string{"agent", "bash", "legacy", "done", "agrctl", "waiting"})
	closeDB(first.db)

	second, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(second.db) })

	assert.Equal(t, map[string]string{
		"agent": "canceled", "bash": "unknown", "legacy": "canceled",
		"done": "completed", "agrctl": "running", "waiting": "canceled",
	}, settleCardStatuses(t, second.db, messageID))
	ctx := dbpkg.WithContextDB(context.Background(), second.db)
	ledger, err := transcript_repo.FrameSeq().Load(ctx, sessionID)
	require.NoError(t, err)
	assert.NotEmpty(t, ledger, "没有对端在线,改动也要取到持久序号")
	versionBefore, err := transcript_repo.Message().Find(ctx, messageID)
	require.NoError(t, err)

	closeDB(second.db)
	third, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(third.db) })
	ctx = dbpkg.WithContextDB(context.Background(), third.db)
	again, err := transcript_repo.FrameSeq().Load(ctx, sessionID)
	require.NoError(t, err)
	assert.Equal(t, ledger, again, "第二次启动不再取号")
	versionAfter, err := transcript_repo.Message().Find(ctx, messageID)
	require.NoError(t, err)
	assert.Equal(t, versionBefore.Updatetime, versionAfter.Updatetime, "第二次启动不再改卡")
}

// Given 库里有一张解不开的卡和一张正常的没有结果的卡;When 启动;Then 坏卡被跳过(记日志),
// 正常的卡照样收尾,启动不失败。
func TestDaemon_GivenAnUndecodableCard_WhenStarting_ThenItIsSkippedAndTheRestSettled(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	_, messageID := seedSettleCards(t, first.db, "conv-bad", map[string]*transcriptblocks.SubagentStateBlock{
		"ok": {ParentToolCallID: "ok", Kind: "local_agent", Status: "running"},
	}, []string{"ok"})
	// 坏块放在另一条消息里:测试自己读回「ok」那条消息时不能被它绊倒。
	_, badMessageID := seedSettleCards(t, first.db, "conv-bad", map[string]*transcriptblocks.SubagentStateBlock{
		"fine": {ParentToolCallID: "fine", Kind: "local_agent", Status: "completed"},
	}, []string{"fine"})
	require.NoError(t, first.db.Create(&transcript_entity.MessageBlock{
		MessageID: badMessageID, Idx: 99, Type: transcript_entity.BlockTypeSubagentState, ToolCallID: "broken",
		Codec: transcript_entity.BlockCodecDeflate, Data: []byte("not a compressed block"),
	}).Error)
	closeDB(first.db)

	second, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(second.db) })

	assert.Equal(t, "canceled", settleCardStatuses(t, second.db, messageID)["ok"])
}

// Given 一条对话里两张卡共用同一个 tool_call_id —— 较早的那张没有结果、较新的已完成,以及另一对
// 两张都没有结果;When 新进程启动;Then 每张没有结果的卡都按它自己的块收尾,已完成的那张不变。
// 按 (对话, tool_call_id) 找卡只认得较新的一张,较早那张会永远停在运行中。
func TestDaemon_GivenCardsSharingAToolCallID_WhenStarting_ThenEachUnfinishedCardIsSettled(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	const conv = "conv-shared-id"
	_, olderRunning := seedSettleCards(t, first.db, conv, map[string]*transcriptblocks.SubagentStateBlock{
		"dup":  {ParentToolCallID: "dup", Kind: "local_bash", Status: "running"},
		"both": {ParentToolCallID: "both", Kind: "local_agent", Status: "running"},
	}, []string{"dup", "both"})
	_, newerDone := seedSettleCards(t, first.db, conv, map[string]*transcriptblocks.SubagentStateBlock{
		"dup":  {ParentToolCallID: "dup", Kind: "local_bash", Status: "completed"},
		"both": {ParentToolCallID: "both", Kind: "local_agent", Status: "waiting"},
	}, []string{"dup", "both"})
	closeDB(first.db)

	second, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(second.db) })

	assert.Equal(t, map[string]string{"dup": "unknown", "both": "canceled"}, settleCardStatuses(t, second.db, olderRunning),
		"较早那条消息里的卡也要收尾")
	assert.Equal(t, map[string]string{"dup": "completed", "both": "canceled"}, settleCardStatuses(t, second.db, newerDone),
		"已有结果的卡不变,另一张没有结果的照样收尾")
}

// Given 库里有一张未压缩、正文却不是合法 JSON 的卡;When 启动;Then 同样只跳过它,其余的卡照样
// 收尾,启动不失败 —— 一张坏卡不能让整个清单读不出来。
func TestDaemon_GivenAMalformedUncompressedCard_WhenStarting_ThenItIsSkippedAndTheRestSettled(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	_, messageID := seedSettleCards(t, first.db, "conv-malformed", map[string]*transcriptblocks.SubagentStateBlock{
		"ok": {ParentToolCallID: "ok", Kind: "local_agent", Status: "running"},
	}, []string{"ok"})
	_, badMessageID := seedSettleCards(t, first.db, "conv-malformed", map[string]*transcriptblocks.SubagentStateBlock{
		"fine": {ParentToolCallID: "fine", Kind: "local_agent", Status: "completed"},
	}, []string{"fine"})
	require.NoError(t, first.db.Create(&transcript_entity.MessageBlock{
		MessageID: badMessageID, Idx: 99, Type: transcript_entity.BlockTypeSubagentState, ToolCallID: "broken",
		Codec: transcript_entity.BlockCodecRaw, Data: []byte(`{"status":"running"`),
	}).Error)
	closeDB(first.db)

	second, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(second.db) })

	assert.Equal(t, "canceled", settleCardStatuses(t, second.db, messageID)["ok"])
}

// Given 库里读不出卡清单(表结构坏了);When 启动;Then 启动失败 —— 与上一次启动留下的
// 中断标记同一条纪律,不带着坏库继续跑。
func TestDaemon_GivenAnUnreadableCardList_WhenStarting_ThenStartupFails(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	require.NoError(t, first.db.Exec("ALTER TABLE chat_message_blocks RENAME COLUMN tool_call_id TO tool_call_id_gone").Error)
	closeDB(first.db)

	_, err = New(Options{DataDir: dir})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "settle unfinished native cards")
}

// goneAgentStopper 是 agent 已不在的 claudecode 后端:停后台任务一律答「没有活跃轮次」。
type goneAgentStopper struct{}

func (goneAgentStopper) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (goneAgentStopper) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("not used")
}

func (goneAgentStopper) StopBackgroundTask(context.Context, int64, string) error {
	return agentruntime.ErrNoActiveTurn
}

// Given agentred 库里有一张仍在运行的命令卡,它的 agent 已不在;When 桌面端点停止(只带 task_id,
// 停止前重新接管了会话);Then agentred 自己的库里那张卡按 task_id 被找到并改为结果未知、取到新的
// 持久序号,回答仍是「没有活跃轮次」,同一会话里别的卡不动。
func TestDaemon_GivenAgentGone_WhenStoppingATask_ThenItsCardIsSettledInAgentredsDB(t *testing.T) {
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, goneAgentStopper{}))
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	conv := convID(616)
	sessionID, messageID := seedSettleCards(t, d.db, conv, map[string]*transcriptblocks.SubagentStateBlock{
		"bash":  {ParentToolCallID: "bash", Kind: "local_bash", Status: "running", TaskID: "t-bash"},
		"other": {ParentToolCallID: "other", Kind: "local_agent", Status: "running", TaskID: "t-other"},
	}, []string{"bash", "other"})
	h := d.newRuntimeHandlers()
	h.Adopt(context.Background(), conv, engine_profile_entity.TypeClaudeCode)

	_, err = h.StopBackgroundTask(context.Background(), &agentrewire.RuntimeStopBackgroundTaskRequest{
		ConversationId: conv, TaskId: "t-bash",
	})

	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	assert.Equal(t, map[string]string{"bash": "unknown", "other": "running"}, settleCardStatuses(t, d.db, messageID))
	ledger, err := transcript_repo.FrameSeq().Load(dbpkg.WithContextDB(context.Background(), d.db), sessionID)
	require.NoError(t, err)
	assert.NotEmpty(t, ledger, "改动取到了新的持久序号")
}

// exitingAgentRT 是一个报进程身份的 claudecode 后端:一轮里派出一条后台命令,进程由测试决定何时
// 退出。停后台任务一律答「没有活跃轮次」(agent 自己认不出这个任务)。
type exitingAgentRT struct {
	exit *agentruntime.ProcessExitSource
	ran  chan struct{}
}

func (*exitingAgentRT) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *exitingAgentRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	closeTurn := r.exit.Open(agentruntime.ProcessStreamTurns)
	input, _ := json.Marshal(map[string]any{"command": "sleep 100", "run_in_background": true})
	events := []agentruntime.Event{
		agentruntime.ToolCall{ID: "bash", Name: "Bash", Input: input},
		agentruntime.SubagentStarted{ToolCallID: "bash", Info: agentruntime.SubagentInfo{
			TaskID: "t-bash", Kind: agentruntime.SubagentKindLocalBash, TaskDescription: "sleep", Status: "running",
		}},
		agentruntime.ToolResult{ToolCallID: "bash", Content: "Command running in background"},
		agentruntime.Done{},
	}
	ch := make(chan agentruntime.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	closeTurn()
	close(r.ran)
	return ch, &agentruntime.RunResult{ProcessID: r.exit.ProcessID(), ProcessExit: r.exit}, nil
}

func (*exitingAgentRT) StopBackgroundTask(context.Context, int64, string) error {
	return agentruntime.ErrNoActiveTurn
}

// Given 一条账号连接在 agentred 上起了一轮、派出一条后台命令后挂断;When 另一条连接点停止
// 而 agent 进程仍认领着这个任务;Then 卡不动。When 之后 agent 进程退出;Then agentred 自己库里
// 那张卡改为结果未知,取到新的持久序号 —— 发起它的连接早已不在。
func TestDaemon_GivenAgentProcessExits_ThenItsOwnedCardsAreSettledInAgentredsDB(t *testing.T) {
	rt := &exitingAgentRT{exit: agentruntime.NewProcessExitSource(agentruntime.NewProcessID()), ran: make(chan struct{})}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	rig := newScopeRig(t, cliIntrospection())
	d := rig.daemon
	conv := convID(717)
	conn := openAs(t, rig, "cli-credential")
	_, err := wirecall.RuntimeRun(rig.ctx, conn, &agentrewire.RuntimeRunRequest{
		ConversationId: conv, Cwd: t.TempDir(), UserText: "run it in the background",
		EngineProfile: &agentrewire.EngineProfile{Type: "claudecode", Name: "claudecode"},
	})
	require.NoError(t, err)
	<-rt.ran
	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	var cardMsg *transcript_entity.Message
	require.Eventually(t, func() bool {
		cardMsg, err = d.subagentCards.FindSubagentCard(ctx, conv, "bash")
		return err == nil && cardMsg != nil && settleCardStatuses(t, d.db, cardMsg.ID)["bash"] == "running"
	}, 5*time.Second, 10*time.Millisecond, "前提:后台命令卡落进 agentred 的库")
	require.NoError(t, conn.Close())
	<-conn.Done()

	other := d.newRuntimeHandlers()
	other.Adopt(context.Background(), conv, engine_profile_entity.TypeClaudeCode)
	_, err = other.StopBackgroundTask(context.Background(), &agentrewire.RuntimeStopBackgroundTaskRequest{
		ConversationId: conv, TaskId: "t-bash",
	})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	assert.Equal(t, "running", settleCardStatuses(t, d.db, cardMsg.ID)["bash"], "仍被 agent 进程认领的任务不由停止收尾")
	before, err := transcript_repo.FrameSeq().Load(ctx, cardMsg.SessionID)
	require.NoError(t, err)

	rt.exit.MarkExited()

	require.Eventually(t, func() bool { return settleCardStatuses(t, d.db, cardMsg.ID)["bash"] == "unknown" },
		5*time.Second, 10*time.Millisecond, "agent 进程退出后后台命令结果未知")
	// 取号紧跟在改卡之后(同一次收尾里),所以也等它。
	require.Eventually(t, func() bool {
		after, err := transcript_repo.FrameSeq().Load(ctx, cardMsg.SessionID)
		return err == nil && maxFrameSeq(after) > maxFrameSeq(before)
	}, 5*time.Second, 10*time.Millisecond, "改动取到新的持久序号")
}

func maxFrameSeq(ledger map[transcript_repo.FrameKey]int64) int64 {
	var top int64
	for _, seq := range ledger {
		top = max(top, seq)
	}
	return top
}
