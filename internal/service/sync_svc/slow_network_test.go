package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件守「网络慢、应答丢失」时的几条承诺：用户的修改不丢、没有第二个写入者就不报
// 「被覆盖」、上行不通不拖住下行、也不放大对 server 的压力。

const selfFingerprint = devicefp.Carrier("sha256:self")

var errTimedOut = errors.New("server unreachable")

// slowAccount 是一份按 agentre-server 的规则判冲突的账号：同标识已存在且基版本不符就算冲突，
// 照样落库，并把被覆盖的那一版交回。
type slowAccount struct {
	seq    int64
	rows   map[string]syncwire.PullItem
	pushes [][]syncwire.PushItem
	pulls  []pullCall
	// loseReplies 前 n 次上行照常落库，但应答送不到。
	loseReplies int
	// down 非 nil 时每次上行都失败、什么也不落库。
	down error
	// duringPush / duringPull 在下一次请求「还在路上」时跑一次。
	duringPush, duringPull func()
	pullErr                error
}

func (a *slowAccount) SyncPush(_ context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	a.pushes = append(a.pushes, items)
	if a.down != nil {
		return nil, a.down
	}
	out := make([]syncwire.PushResult, 0, len(items))
	for _, it := range items {
		old, exists := a.rows[it.SyncID]
		if exists && old.DeletedAt > 0 && it.DeletedAt == 0 {
			out = append(out, syncwire.PushResult{SyncID: it.SyncID, Kind: it.Kind, Version: old.Version,
				Status: syncwire.PushStatusRejected, Reason: syncwire.PushRejectReasonDeleted})
			continue
		}
		a.seq++
		res := syncwire.PushResult{SyncID: it.SyncID, Kind: it.Kind, Version: a.seq, Status: syncwire.PushStatusAccepted}
		if exists && it.BaseVersion != old.Version {
			res.Status, res.OverwrittenVersion = syncwire.PushStatusConflict, old.Version
			res.OverwrittenPayload, res.OverwrittenOriginFingerprint = old.Payload, old.OriginFingerprint
		}
		a.rows[it.SyncID] = syncwire.PullItem{Kind: it.Kind, SyncID: it.SyncID, Version: a.seq,
			Payload: it.Payload, OriginFingerprint: string(selfFingerprint), DeletedAt: it.DeletedAt}
		out = append(out, res)
	}
	runOnce(&a.duringPush)
	if a.loseReplies > 0 {
		a.loseReplies--
		return nil, errTimedOut
	}
	return out, nil
}

func (a *slowAccount) SyncPull(_ context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	a.pulls = append(a.pulls, pullCall{cursor, limit})
	runOnce(&a.duringPull)
	if a.pullErr != nil {
		return nil, a.pullErr
	}
	page := &syncwire.PullPage{NextCursor: cursor}
	for v := cursor + 1; v <= a.seq; v++ {
		for _, row := range a.rows {
			if row.Version == v {
				page.Items, page.NextCursor = append(page.Items, row), v
			}
		}
	}
	return page, nil
}

func (*slowAccount) ReportLocalPaths(context.Context, []syncwire.LocalPathItem) error { return nil }
func (*slowAccount) PutAvatar(context.Context, string, string, string) error          { return nil }
func (*slowAccount) GetAvatar(context.Context, string) (string, string, error)        { return "", "", nil }

func runOnce(f *func()) {
	if run := *f; run != nil {
		*f = nil
		run()
	}
}

func projectBody(name string) json.RawMessage {
	return json.RawMessage(`{"default_device_fingerprint": "", "name": "` + name + `"}`)
}

// slowWorld 是接上 slowAccount 的一台桌面端。编辑触发的同步先攒着：真实环境里它们排在同步锁后面。
type slowWorld struct {
	*harness
	account *slowAccount
	waiting []func()
}

func newSlowWorld(t *testing.T) *slowWorld {
	t.Helper()
	w := &slowWorld{harness: newHarness(t, true), account: &slowAccount{rows: map[string]syncwire.PullItem{}}}
	w.row.DeviceFingerprint = selfFingerprint
	w.svc.transport = w.account
	w.svc.background = func(f func()) { w.waiting = append(w.waiting, f) }
	return w
}

// edit 在本机改一行并交给同步层。
func (w *slowWorld) edit(op, syncID, name string) {
	w.adapter.rows[syncID] = name
	w.notify(op, syncID)
}

func (w *slowWorld) notify(op, syncID string) {
	w.svc.NotifyLocalChange(context.Background(), LocalChange{Kind: "project", Op: op, Meta: syncmeta_entity.SyncMeta{
		SyncID: syncID, SyncAccountID: 7, SyncVersion: w.state.meta["project:"+syncID].SyncVersion,
	}})
}

// settle 把攒着的同步跑完。
func (w *slowWorld) settle() {
	for len(w.waiting) > 0 {
		run := w.waiting[0]
		w.waiting = w.waiting[1:]
		run()
	}
}

// synced 让本机与账号都站在同一版上。
func (w *slowWorld) synced(syncID, name string) {
	w.account.seq++
	w.account.rows[syncID] = syncwire.PullItem{Kind: "project", SyncID: syncID, Version: w.account.seq, Payload: projectBody(name)}
	w.adapter.rows[syncID] = name
	w.state.meta["project:"+syncID] = syncmeta_entity.SyncMeta{SyncID: syncID, SyncAccountID: 7, SyncVersion: w.account.seq}
	_ = w.svc.saveCursor(context.Background(), cursorState{AccountID: 7, Cursor: w.account.seq, LastSuccessAt: w.nowMs - 1000})
}

// remote 是另一台设备在账号里写的一版。
func (w *slowWorld) remote(syncID, name string, deletedAt int64) {
	w.account.seq++
	w.account.rows[syncID] = syncwire.PullItem{Kind: "project", SyncID: syncID, Version: w.account.seq,
		Payload: projectBody(name), OriginFingerprint: "sha256:other", DeletedAt: deletedAt}
}

func (w *slowWorld) accountName(t *testing.T, syncID string) string {
	t.Helper()
	var p struct{ Name string }
	require.NoError(t, json.Unmarshal(w.account.rows[syncID].Payload, &p))
	return p.Name
}

func TestPull_GivenTheRowIsEditedWhileThePageIsInFlight_ThenTheEditWins(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.remote("p-1", "remote", 0)
	w.account.duringPull = func() { w.edit(OpUpdate, "p-1", "mine") }

	require.NoError(t, w.svc.SyncOnce(context.Background()))
	assert.Equal(t, "mine", w.adapter.rows["p-1"], "下行不能盖掉还没上行的修改")
	w.settle()

	assert.Equal(t, "mine", w.adapter.rows["p-1"])
	assert.Equal(t, "mine", w.accountName(t, "p-1"))
	require.Len(t, w.lost.rows, 1, "另一台设备那一版真的被盖掉了，要能追回")
	assert.Equal(t, "sha256:other", w.lost.rows[0].OriginDevice)
	assert.JSONEq(t, string(projectBody("remote")), w.lost.rows[0].PayloadJSON)
	assert.Empty(t, w.inbound.rows, "暂缓的那一版已经过时，不留在队列里")
}

func TestPull_GivenTheRowIsDeletedElsewhereWhileBeingEdited_ThenTheEditIsKeptAsALostChange(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.remote("p-1", "old", 1)
	w.account.duringPull = func() { w.edit(OpUpdate, "p-1", "mine") }

	require.NoError(t, w.svc.SyncOnce(context.Background()))
	w.settle()

	assert.NotContains(t, w.adapter.rows, "p-1", "删除不被复活")
	require.Len(t, w.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonRejected, w.lost.rows[0].Reason)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "mine")
	assert.Empty(t, w.inbound.rows)
}

func TestPull_GivenTheRowIsDeletedHereWhileThePageIsInFlight_ThenItDoesNotComeBack(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.remote("p-1", "remote", 0)
	w.account.duringPull = func() {
		delete(w.adapter.rows, "p-1")
		w.notify(OpDelete, "p-1")
	}

	require.NoError(t, w.svc.SyncOnce(context.Background()))
	w.settle()
	require.NoError(t, w.svc.SyncOnce(context.Background()))

	assert.NotContains(t, w.adapter.rows, "p-1")
	assert.NotZero(t, w.account.rows["p-1"].DeletedAt)
	assert.Empty(t, w.inbound.rows)
}

func TestFlush_GivenTheRowIsEditedWhileThePushIsInFlight_ThenItIsNotAConflict(t *testing.T) {
	w := newSlowWorld(t)
	w.account.duringPush = func() { w.edit(OpUpdate, "p-1", "second") }

	w.edit(OpCreate, "p-1", "first")
	w.settle()

	assert.Equal(t, "second", w.accountName(t, "p-1"))
	assert.Empty(t, w.lost.rows, "只有这一台设备在写")
}

func TestFlush_GivenTheReplyWasLost_ThenOurOwnEarlierPushIsNotAConflict(t *testing.T) {
	w := newSlowWorld(t)
	w.account.loseReplies = 2
	w.edit(OpCreate, "p-1", "first")
	w.settle()
	w.edit(OpUpdate, "p-1", "second")
	w.settle()
	require.NoError(t, w.svc.SyncOnce(context.Background()))

	assert.Equal(t, "second", w.accountName(t, "p-1"))
	assert.Empty(t, w.lost.rows, "盖掉的是自己上一次没收到应答的那一份")
	assert.Empty(t, w.outbound.rows)
}

func TestFlush_GivenTheReplyWasLostAndAnotherDeviceWroteSince_ThenThatVersionIsStillRecorded(t *testing.T) {
	w := newSlowWorld(t)
	w.account.loseReplies = 1
	w.edit(OpCreate, "p-1", "first")
	w.account.duringPush = func() { w.remote("p-1", "remote", 0) }
	w.settle()
	w.settle()
	require.NoError(t, w.svc.SyncOnce(context.Background()))

	require.Len(t, w.lost.rows, 1)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "remote")
}

func TestSyncOnce_GivenUploadsFail_ThenDownloadsStillArrive(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.remote("p-2", "remote", 0)
	w.account.down = errTimedOut
	w.edit(OpUpdate, "p-1", "mine")

	err := w.svc.SyncOnce(context.Background())

	require.ErrorIs(t, err, errTimedOut, "上行没成，这一轮仍要报失败")
	assert.Equal(t, "remote", w.adapter.rows["p-2"])
	assert.Equal(t, "mine", w.adapter.rows["p-1"])
	assert.NotEmpty(t, w.outbound.rows)
}

// 离线超过墓碑窗口只有上行那一刻认得出来：上行没成就下行，server 会刷新窗口，下一次上行
// 便可能把已经回收的删除推回去。
func TestSyncOnce_GivenUploadsFailPastTheTombstoneWindow_ThenItDoesNotDownload(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.nowMs += TombstoneWindow.Milliseconds() + 1
	w.account.down = errTimedOut
	w.edit(OpUpdate, "p-1", "mine")

	require.Error(t, w.svc.SyncOnce(context.Background()))

	assert.Empty(t, w.account.pulls)
}

func TestNotifyLocalChange_GivenABurstOfEdits_ThenOneSyncCoversThemAll(t *testing.T) {
	w := newSlowWorld(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		w.edit(OpCreate, id, id)
	}
	require.Len(t, w.waiting, 1)
	w.account.duringPush = func() {
		w.edit(OpCreate, "e", "e")
		w.edit(OpCreate, "f", "f")
		assert.Len(t, w.waiting, 1, "已经开跑的那一轮看不到新编辑，要再排一轮，但只排一轮")
	}
	w.settle()

	require.Len(t, w.account.pushes, 2)
	assert.Len(t, w.account.pushes[0], 4)
	assert.Len(t, w.account.pushes[1], 2)
}

// 一批在时限内传不完时原样重试永远传不完：失败就减半，成功再逐步放回去。
func TestSyncOnce_GivenRequestsTimeOut_ThenBatchesShrinkAndRecover(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-0", "old")
	for i := range 8 {
		w.edit(OpCreate, string(rune('a'+i)), "x")
	}
	w.account.down, w.account.pullErr = errTimedOut, errTimedOut
	for range 3 {
		require.Error(t, w.svc.SyncOnce(context.Background()))
	}
	w.account.down, w.account.pullErr = nil, nil
	require.NoError(t, w.svc.SyncOnce(context.Background()))

	pushed := make([]int, 0, len(w.account.pushes))
	for _, items := range w.account.pushes {
		pushed = append(pushed, len(items))
	}
	assert.Equal(t, []int{8, 4, 2, 1, 2, 4, 1}, pushed)
	limits := make([]int, 0, len(w.account.pulls))
	for _, call := range w.account.pulls[:4] {
		limits = append(limits, call.limit)
	}
	assert.Equal(t, []int{200, 100, 50, 25}, limits)
}

// 超窗口重同步时快照为准，但排在后面几批里的修改同样要留底，不能被快照盖掉之后再把账号自己的
// 内容推一遍。
func TestFlush_GivenResyncRequiredWithMoreThanOneBatch_ThenLaterEditsAreKeptAsLostChanges(t *testing.T) {
	w := newSlowWorld(t)
	w.synced("p-1", "old")
	w.synced("p-2", "old")
	w.edit(OpUpdate, "p-1", "mine-1")
	w.edit(OpUpdate, "p-2", "mine-2")
	w.edit(OpCreate, "p-3", "new")
	w.remote("p-1", "remote", 0)
	w.remote("p-2", "remote", 0)
	w.svc.pushSize.failed(1) // 上一次请求失败，批次缩到 1
	refused := 0
	w.svc.transport = &resyncFirst{slowAccount: w.account, refused: &refused}

	require.NoError(t, w.svc.SyncOnce(context.Background()))

	assert.Equal(t, 1, refused)
	kept := make([]string, 0, len(w.lost.rows))
	for _, row := range w.lost.rows {
		assert.Equal(t, syncqueue_entity.ReasonRejected, row.Reason)
		kept = append(kept, row.PayloadJSON)
	}
	require.Len(t, kept, 2)
	assert.Contains(t, kept[0], "mine-1")
	assert.Contains(t, kept[1], "mine-2")
	assert.Equal(t, "remote", w.accountName(t, "p-1"))
	assert.Equal(t, "remote", w.adapter.rows["p-2"], "快照为准")
	assert.Equal(t, "new", w.accountName(t, "p-3"), "离线期间新建的照常上行")
	require.Len(t, w.account.pushes, 1, "账号自己的内容不再推一遍")
}

// resyncFirst 第一次上行答「离线超过窗口」。
type resyncFirst struct {
	*slowAccount
	refused *int
}

func (r *resyncFirst) SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	if *r.refused == 0 {
		*r.refused++
		return nil, localsync.ErrResyncRequired
	}
	return r.slowAccount.SyncPush(ctx, items)
}
