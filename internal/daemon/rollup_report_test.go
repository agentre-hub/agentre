package daemon

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbpkg "github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 两个统计方法的请求上下文里没有库：端口要自己挂上。账本里记在本机名下的才上报，会话数沿用
// 同一归属（这里在真的 agentred 库上跑，连同那两条查询）。
func TestDaemonRollups_ReportOnlyWhatThisMachineBooked(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	ctx := dbpkg.WithContextDB(context.Background(), d.db)
	at := time.Date(2026, 9, 8, 10, 0, 0, 0, time.UTC).UnixMilli()

	for _, s := range []struct{ conversation, model string }{
		{"018f4c1a-0000-7000-8000-000000000001", "mine"},
		{"018f4c1a-0000-7000-8000-000000000002", "originators"},
	} {
		require.NoError(t, d.db.Create(&session_repo.DaemonSession{
			ConversationID: s.conversation, PeerFingerprint: "sha256:desktop", ModelKey: s.model, Createtime: at, LastMessageAt: at,
		}).Error)
	}
	row := func(conversation, dedupe string, createtime, input int64, reporter string) *usage_entity.Record {
		return &usage_entity.Record{
			ConversationID: conversation, DedupeID: dedupe, Model: "claude-opus-5-6", InputTokens: input, Createtime: createtime,
			DeviceFingerprint: devicefp.Carrier(reporter),
		}
	}
	require.NoError(t, usage_repo.Usage().Append(ctx, []*usage_entity.Record{
		row("018f4c1a-0000-7000-8000-000000000001", "a", at, 1, ""),
		row("018f4c1a-0000-7000-8000-000000000001", "b", at+60_000, 2, ""),
		row("018f4c1a-0000-7000-8000-000000000002", "c", at, 100, "sha256:desktop"),
		// 第一笔定归属：之后本机登录了账号，这条会话仍由发起方数。
		row("018f4c1a-0000-7000-8000-000000000002", "d", at+60_000, 4, ""),
	}))

	ports := d.daemonSessionPorts()
	sessions, err := ports.ActivityRollup(context.Background(), "", "UTC")
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	assert.Equal(t, "mine", sessions[0].ModelKey)

	answer, err := ports.UsageRollup(context.Background(), activityrollup.UsageQuery{SinceDay: "2026-09-08", TimeZone: "UTC"})
	require.NoError(t, err)
	assert.Equal(t, []usagekit.Bucket{{Day: "2026-09-08", ModelKey: "claude-opus-5-6", Tokens: usagekit.Tokens{Input: 7}}}, answer.Buckets)
}

// 增量取数在真的库上走一遍:游标之后的新笔决定从哪天起整段替换。
func TestDaemonUsageRollup_IncrementalPullsMissNoLateRow(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	ctx := dbpkg.WithContextDB(context.Background(), d.db)

	next := 0
	book := func(day int, input int64, reporter devicefp.Carrier) {
		t.Helper()
		next++
		require.NoError(t, usage_repo.Usage().Append(ctx, []*usage_entity.Record{{
			ConversationID: "c", DedupeID: strconv.Itoa(next), InputTokens: input, DeviceFingerprint: reporter,
			Createtime: time.Date(2026, 9, day, 10, 0, 0, 0, time.UTC).UnixMilli(),
		}}))
	}
	pull := func(q activityrollup.UsageQuery) activityrollup.UsageAnswer {
		t.Helper()
		q.TimeZone = "UTC"
		answer, err := d.daemonSessionPorts().UsageRollup(context.Background(), q)
		require.NoError(t, err)
		return answer
	}
	days := func(a activityrollup.UsageAnswer) map[string]int64 {
		out := map[string]int64{}
		for _, b := range a.Buckets {
			out[b.Day] += b.Tokens.Input
		}
		return out
	}

	book(1, 1, "")
	book(5, 2, "")
	book(8, 4, "")

	// 第一次取:从下界起的全部。
	first := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02"})
	assert.Equal(t, map[string]int64{"2026-09-05": 2, "2026-09-08": 4}, days(first))
	assert.Equal(t, []any{int64(3), "2026-09-02", false}, []any{first.RecordCursor, first.FromDay, first.Unchanged})

	// 没有新的:明确答「没变」,不是「替换成空」。
	idle := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02", AfterRecordID: first.RecordCursor})
	assert.Equal(t, activityrollup.UsageAnswer{RecordCursor: 3, Unchanged: true}, idle)

	// 别的机器上报的行、早于下界的行都不引起替换,游标照样前进。
	book(3, 100, "sha256:desktop")
	book(1, 8, "")
	ignored := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02", AfterRecordID: first.RecordCursor})
	assert.Equal(t, activityrollup.UsageAnswer{RecordCursor: 5, Unchanged: true}, ignored)

	// 迟到三天的一笔:从它那天起给出完整合计。
	book(5, 16, "")
	late := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02", AfterRecordID: ignored.RecordCursor})
	assert.Equal(t, map[string]int64{"2026-09-05": 18, "2026-09-08": 4}, days(late))
	assert.Equal(t, []any{int64(6), "2026-09-05", false}, []any{late.RecordCursor, late.FromDay, late.Unchanged})

	// 两页之间记下的不混进这一份,下一次取到。
	book(8, 32, "")
	page := pull(activityrollup.UsageQuery{
		SinceDay: "2026-09-02", AfterRecordID: ignored.RecordCursor, ThroughRecordID: late.RecordCursor, PageFromDay: "2026-09-08",
	})
	assert.Equal(t, map[string]int64{"2026-09-08": 4}, days(page))
	assert.Equal(t, []any{late.RecordCursor, "2026-09-05"}, []any{page.RecordCursor, page.FromDay})
	after := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02", AfterRecordID: late.RecordCursor})
	assert.Equal(t, map[string]int64{"2026-09-08": 36}, days(after))

	// 游标比账本最大主键还大:库重建过,从下界起全量。
	rebuilt := pull(activityrollup.UsageQuery{SinceDay: "2026-09-02", AfterRecordID: 1000})
	assert.Equal(t, map[string]int64{"2026-09-05": 18, "2026-09-08": 36}, days(rebuilt))
	assert.Equal(t, []any{int64(7), "2026-09-02", false}, []any{rebuilt.RecordCursor, rebuilt.FromDay, rebuilt.Unchanged})

	// 续页指着账本里没有的游标:报错,让调用方从头取,不能交出一页会清掉数据的空答复。
	for _, through := range []int64{0, 1000} {
		_, err = d.daemonSessionPorts().UsageRollup(context.Background(), activityrollup.UsageQuery{ThroughRecordID: through, PageFromDay: "2026-09-08"})
		require.Error(t, err)
	}
}
