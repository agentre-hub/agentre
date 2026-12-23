package daemon

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	desktopmigrations "github.com/agentre-hub/agentre/migrations"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// usageRunner 是 phasedBackendRunner 加上「轮次之间」的活动流(codex 的子线程、Claude Code 被
// 打断的调用都从这里报)。
type usageRunner struct {
	*phasedBackendRunner
	activity chan agentruntime.SubagentActivity
}

func (r usageRunner) SubagentActivity(int64) <-chan agentruntime.SubagentActivity { return r.activity }

// betweenTurns 在没有轮次在跑时报出一笔。
func (r usageRunner) betweenTurns(id string) {
	events := make(chan agentruntime.Event, 1)
	events <- call(id, 7)
	close(events)
	r.activity <- agentruntime.SubagentActivity{Events: events}
}

func call(id string, output int64) agentruntime.UsageReported {
	return agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: id, Model: "claude-opus-5-6",
		Tokens: usage.Tokens{Input: 1, Output: output, CacheRead: 100, CacheWrite5m: 3, CacheWrite1h: 4},
	}}}
}

// settle 是 Claude Code 收尾帧那样的累计读数:子代理花了多少要扣掉已记的主线才知道。
// process 每次运行都要不同:记账入口按它认出同一进程里晚到的旧读数。
func settle(process string, seq int, total int64) agentruntime.UsageReported {
	return agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: "reading-" + string(rune('0'+seq)),
		Reading: &usage.Reading{
			Process: process, Seq: seq, FromZero: true, Subagents: true, MainModel: "claude-opus-5-6",
			Models: []usage.ModelTotal{{Model: "claude-opus-5-6", Total: usage.Tokens{Output: total}}},
		},
	}}}
}

func bootUsageRig(t *testing.T, phases ...scriptPhase) (*pairedTestRig, usageRunner) {
	t.Helper()
	runner := usageRunner{&phasedBackendRunner{phases: phases}, make(chan agentruntime.SubagentActivity, 1)}
	rig := bootRemoteRig(t, nil)
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner))
	return rig, runner
}

// desktopLedger 是发起会话的桌面端自己的库(桌面端的全部迁移),由 remote.Runtime 的记账出口
// 写入,与生产接线(chat_svc.onRemoteUsage)同样照抄执行端的行。
type desktopLedger struct{ db *gorm.DB }

func newDesktopLedger(t *testing.T) *desktopLedger {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "desktop.db")), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(gdb) })
	require.NoError(t, desktopmigrations.RunMigrations(gdb))
	return &desktopLedger{db: gdb}
}

func (l *desktopLedger) sink(t *testing.T) remote.Option {
	return remote.WithUsageSink(remote.UsageSinkFunc(func(ctx context.Context, _ int64, conversationID string, ev agentruntime.UsageRecorded) {
		assert.NoError(t, usage_svc.Ledger().RecordBooked(dbpkg.WithContextDB(ctx, l.db),
			[]usage_svc.Booked{usage_svc.BookedElsewhere(conversationID, 0, ev)}))
	}))
}

// ledgerRows 读出一本账里一条会话的全部行。主键按落库先后编,两台机器上可以不同,抹掉。
func ledgerRows(t *testing.T, gdb *gorm.DB, conversationID string) []usage_entity.Record {
	t.Helper()
	var rows []usage_entity.Record
	require.NoError(t, gdb.Where("conversation_id = ?", conversationID).Order("createtime, dedupe_id").Find(&rows).Error)
	for i := range rows {
		rows[i].ID = 0
	}
	return rows
}

// requireEqualLedgers 等两本账都记满 want 笔,逐格比对。除了「谁上报」用各自的写法(空 = 本机),
// 别的一格都不许不同 —— 时刻也不许:它决定这一笔算在哪一天。
func requireEqualLedgers(t *testing.T, d *Daemon, desktop *desktopLedger, cid string, want int, reporters map[string]devicefp.Carrier) {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(ledgerRows(t, d.db, cid)) == want && len(ledgerRows(t, desktop.db, cid)) == want
	}, 10*time.Second, 10*time.Millisecond, "agentred 与桌面端都该记满 %d 笔", want)
	onExecutor, onDesktop := ledgerRows(t, d.db, cid), ledgerRows(t, desktop.db, cid)
	self := identity.DaemonFingerprint(d.state.InstanceUUID())
	for i := range onExecutor {
		reporter := reporters[onExecutor[i].DedupeID]
		wantOnExecutor, wantOnDesktop := reporter, devicefp.Carrier("")
		if reporter == self {
			wantOnExecutor, wantOnDesktop = "", self
		}
		assert.Equal(t, wantOnExecutor, onExecutor[i].DeviceFingerprint, "agentred 上 %s 由谁上报", onExecutor[i].DedupeID)
		assert.Equal(t, wantOnDesktop, onDesktop[i].DeviceFingerprint, "桌面端上 %s 由谁上报", onDesktop[i].DedupeID)
		onExecutor[i].DeviceFingerprint, onDesktop[i].DeviceFingerprint = "", ""
	}
	assert.Equal(t, onExecutor, onDesktop)
}

func sameReporter(reporter devicefp.Carrier, ids ...string) map[string]devicefp.Carrier {
	out := map[string]devicefp.Carrier{}
	for _, id := range ids {
		out[id] = reporter
	}
	return out
}

// 硬不变量(spec Testing decisions「桌面端 ↔ agentred 事件往返」):实时、断线、重连补齐、
// 轮次之间、从头重放,任意混着来,两本账逐笔相同。
func TestIntegration_UsageLedgersAgree_ThroughLiveDisconnectCatchUpAndReplay(t *testing.T) {
	const sid int64 = 900
	process := strconv.FormatInt(time.Now().UnixNano(), 10)
	disconnected, caughtUp := make(chan struct{}), make(chan struct{})
	rig, runner := bootUsageRig(t,
		scriptPhase{events: []agentruntime.Event{agentruntime.TextDelta{Text: "one"}, call("m1", 10), settle(process, 1, 25)}},
		scriptPhase{gate: disconnected, events: []agentruntime.Event{call("m2", 20), call("m2", 20), settle(process, 2, 70)}},
		scriptPhase{gate: caughtUp, events: []agentruntime.Event{call("m3", 5), agentruntime.Done{}}},
	)
	cid := convID(sid)
	desktop := newDesktopLedger(t)
	states, previews, reconnect := newConnStateLog(), newPreviewLog(), make(chan struct{})
	rt := rig.durableRunner(t, &notifyRecorder{}, reconnect, states, previews, desktop.sink(t))
	turns := rt.AutonomousTurns(sid)
	events, _ := rig.startRunOn(t, rt, sid)

	// 实时:一笔主线、一份读数结算出的子代理。
	ids := []string{"m1", "reading-1/claude-opus-5-6"}
	desktopReports := devicefp.Carrier(rigDeviceFingerprint) // agentred 没登录,由桌面端代报
	requireEqualLedgers(t, rig.d, desktop, cid, 2, sameReporter(desktopReports, ids...))

	// 断线期间:又一笔主线(重复上报一次)和一份结算,只有 agentred 记到。
	require.NoError(t, rig.proto.Close())
	close(disconnected)
	require.Eventually(t, func() bool { return len(ledgerRows(t, rig.d.db, cid)) == 4 }, 5*time.Second, 5*time.Millisecond)
	assert.Len(t, ledgerRows(t, desktop.db, cid), 2, "没有连接时桌面端不可能收到")
	time.Sleep(20 * time.Millisecond) // 让「补记的时刻」与原时刻必然分得开

	close(reconnect)
	ids = append(ids, "m2", "reading-2/claude-opus-5-6")
	requireEqualLedgers(t, rig.d, desktop, cid, 4, sameReporter(desktopReports, ids...))
	require.Eventually(t, func() bool { return states.sawAfterReconnect(sid) }, 10*time.Second, 10*time.Millisecond)
	close(caughtUp)
	got := drainRuntimeEvents(t, events, 10*time.Second)
	for _, ev := range got {
		_, isUsage := ev.(agentruntime.UsageRecorded)
		assert.False(t, isUsage, "用量不进这一轮的事件流")
	}

	// 轮次之间。
	runner.betweenTurns("child")
	ids = append(ids, "m3", "child")
	requireEqualLedgers(t, rig.d, desktop, cid, 6, sameReporter(desktopReports, ids...))
	select {
	case at := <-turns:
		t.Fatalf("用量开出了一轮 %q", at.Trigger)
	default:
	}
	// 结算只在 agentred 做过一次:两份读数合计 70,主线占 30,子代理是剩下的 40。
	var children int64
	for _, row := range ledgerRows(t, desktop.db, cid) {
		if row.Subagent {
			children += row.OutputTokens
		}
	}
	assert.Equal(t, int64(40), children)

	// 从头重放:桌面端丢了游标(重装、换库),整段历史重来一遍 —— 一笔不多,时刻不变。
	before := ledgerRows(t, desktop.db, cid)
	fresh := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), desktop.sink(t))
	_ = fresh.AutonomousTurns(sid)
	_, err := fresh.CatchUpSessions(context.Background(), []int64{sid})
	require.NoError(t, err)
	assert.Equal(t, before, ledgerRows(t, desktop.db, cid))

	// 连同一本空账:重放足以把整本账补全。
	empty := newDesktopLedger(t)
	refill := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), empty.sink(t))
	_ = refill.AutonomousTurns(sid)
	_, err = refill.CatchUpSessions(context.Background(), []int64{sid})
	require.NoError(t, err)
	requireEqualLedgers(t, rig.d, empty, cid, 6, sameReporter(desktopReports, ids...))
}

// 归谁上报在入账那一刻定下:agentred 与桌面端在同一个账号里时由 agentred 上报,此后它退出账号
// 只影响之后的用量;桌面端登录的是另一个账号时由桌面端代报。
func TestIntegration_UsageReporterIsFixedAtTheMomentOfRecording(t *testing.T) {
	const sid int64 = 901
	loggedOut, done := make(chan struct{}), make(chan struct{})
	rig, _ := bootUsageRig(t,
		scriptPhase{events: []agentruntime.Event{call("in", 1)}},
		scriptPhase{gate: loggedOut, events: []agentruntime.Event{call("out", 2)}},
		scriptPhase{gate: done, events: []agentruntime.Event{agentruntime.Done{}}},
	)
	loginDaemonForIntegration(t, rig.d, "acct-1")
	server := rig.d.state.Snapshot().AccountServerURL
	desktop := newDesktopLedger(t)
	rt := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), desktop.sink(t),
		remote.WithAccount(func(context.Context) (string, string) { return server + "/", "acct-1" }))
	events, _ := rig.startRunOn(t, rt, sid)
	self, desk := identity.DaemonFingerprint(rig.d.state.InstanceUUID()), devicefp.Carrier(rigDeviceFingerprint)

	reporters := map[string]devicefp.Carrier{"in": self}
	requireEqualLedgers(t, rig.d, desktop, convID(sid), 1, reporters)
	rig.d.state.Mutate(func(s *state.State) { s.AccountID, s.AccountServerURL = "", "" })
	close(loggedOut)
	reporters["out"] = desk
	requireEqualLedgers(t, rig.d, desktop, convID(sid), 2, reporters)
	close(done)
	drainRuntimeEvents(t, events, 5*time.Second)

	loginDaemonForIntegration(t, rig.d, "acct-1")
	const other int64 = 902
	elsewhere := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), desktop.sink(t),
		remote.WithAccount(func(context.Context) (string, string) { return "https://elsewhere.example", "acct-1" }))
	events, _ = rig.startRunOn(t, elsewhere, other)
	drainRuntimeEvents(t, events, 5*time.Second)
	requireEqualLedgers(t, rig.d, desktop, convID(other), 2, sameReporter(desk, "in", "out"))
}

// 谁执行谁上报的四种登录情形。两本账对每一笔都记同一个决定 —— 轮次之间的那笔、从头重放进空账的
// 那几笔也一样。桌面端没登录时没有「这个账号」可言,登录着的 agentred 自己上报,否则账号永远看
// 不到这份用量。
func TestIntegration_UsageReporter_ForEachPairOfSignInStates(t *testing.T) {
	const sid int64 = 903
	for _, tc := range []struct {
		name             string
		agentredSignedIn bool
		desktop          func(server string) (serverURL, accountID string)
		agentredReports  bool
	}{
		{"同一个账号", true, func(server string) (string, string) { return server, "acct-1" }, true},
		{"桌面端没登录", true, func(string) (string, string) { return "", "" }, true},
		{"桌面端登录另一个账号", true, func(server string) (string, string) { return server, "acct-2" }, false},
		{"agentred 没登录", false, func(string) (string, string) { return "https://app.example.com", "acct-1" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig, runner := bootUsageRig(t, scriptPhase{events: []agentruntime.Event{call("turn", 1), agentruntime.Done{}}})
			if tc.agentredSignedIn {
				loginDaemonForIntegration(t, rig.d, "acct-1")
			}
			serverURL, accountID := tc.desktop(rig.d.state.Snapshot().AccountServerURL)
			desktop := newDesktopLedger(t)
			rt := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), desktop.sink(t),
				remote.WithAccount(func(context.Context) (string, string) { return serverURL, accountID }))
			events, _ := rig.startRunOn(t, rt, sid)
			drainRuntimeEvents(t, events, 5*time.Second)
			runner.betweenTurns("between")

			reporter := devicefp.Carrier(rigDeviceFingerprint)
			if tc.agentredReports {
				reporter = identity.DaemonFingerprint(rig.d.state.InstanceUUID())
			}
			requireEqualLedgers(t, rig.d, desktop, convID(sid), 2, sameReporter(reporter, "turn", "between"))

			empty := newDesktopLedger(t)
			refill := rig.durableRunner(t, &notifyRecorder{}, nil, newConnStateLog(), newPreviewLog(), empty.sink(t))
			_ = refill.AutonomousTurns(sid)
			_, err := refill.CatchUpSessions(context.Background(), []int64{sid})
			require.NoError(t, err)
			requireEqualLedgers(t, rig.d, empty, convID(sid), 2, sameReporter(reporter, "turn", "between"))
		})
	}
}
