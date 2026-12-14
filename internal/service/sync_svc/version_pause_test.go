package sync_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件钉的是规格「已登录的桌面端收到 426 后……不丢失待上行的数据」：暂停可能持续很久，
// 期间用户照常编辑，而被打断的那一轮此刻停在半路。

func pausedErr() error {
	return &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
		ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion,
	}}
}

func projectItem(syncID, name string, version int64) syncwire.PullItem {
	return syncwire.PullItem{
		Kind: syncwire.KindProject, SyncID: syncID, Version: version,
		Payload: []byte(`{"name":"` + name + `","default_device_fingerprint":""}`),
	}
}

func acceptAt(version int64) func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
	return func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		out := make([]syncwire.PushResult, 0, len(items))
		for _, it := range items {
			out = append(out, syncwire.PushResult{
				SyncID: it.SyncID, Kind: it.Kind, Version: version, Status: syncwire.PushStatusAccepted,
			})
		}
		return out, nil
	}
}

// editWhilePaused 在暂停期间改一行：先改本机内容再通知，后台触发的那一次上行自己会被挡住。
func editWhilePaused(h *harness, syncID, name string) {
	h.adapter.rows[syncID] = name
	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: syncwire.KindProject, Op: OpUpdate,
		Meta: syncmeta_entity.SyncMeta{
			SyncID: syncID, SyncAccountID: 7, SyncVersion: h.state.meta["project:"+syncID].SyncVersion,
		},
	})
}

// 重建的快照落到一半就暂停，用户在暂停期间改了两行：一行快照已经落过，一行还没轮到。
// 恢复后两处改动都必须原样上行，接着做完的快照不许把它们盖回 server 的旧内容。
func testEditsSurviveAnInterruptedRebase(t *testing.T, h *harness, gate *versionGateTransport) {
	t.Helper()
	ctx := context.Background()
	h.adapter.rows["p-landed"], h.adapter.rows["p-later"] = "old", "old"
	for _, id := range []string{"p-landed", "p-later"} {
		h.state.meta["project:"+id] = syncmeta_entity.SyncMeta{SyncID: id, SyncAccountID: 7, SyncVersion: 500}
	}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{projectItem("p-landed", "theirs", 2)}, NextCursor: 2, HasMore: true,
	}}

	require.ErrorIs(t, errAsMismatch(h.svc.SyncOnce(ctx)), errMismatchSeen)
	require.Equal(t, "theirs", h.adapter.rows["p-landed"], "前提：第一页已经落地")

	gate.setPaused(true)
	editWhilePaused(h, "p-landed", "edited after landing")
	editWhilePaused(h, "p-later", "edited before its page")
	require.Len(t, h.outbound.rows, 2, "暂停期间的改动照常入队")

	gate.setPaused(false)
	h.transport.pushed, h.transport.pulledAt = nil, nil
	h.transport.results = acceptAt(20)
	// 再从头拉，或者接着拉，两种做法下这几页都在。
	h.transport.pages = []*syncwire.PullPage{
		{Items: []syncwire.PullItem{projectItem("p-landed", "theirs", 2), projectItem("p-later", "theirs", 3)}, NextCursor: 3},
		{NextCursor: 3},
	}
	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Equal(t, "edited after landing", h.adapter.rows["p-landed"])
	assert.Equal(t, "edited before its page", h.adapter.rows["p-later"])
	require.NotEmpty(t, h.transport.pushed)
	sent := map[string]string{}
	for _, batch := range h.transport.pushed {
		for _, it := range batch {
			sent[it.SyncID] = string(it.Payload)
		}
	}
	assert.Contains(t, sent["p-landed"], "edited after landing")
	assert.Contains(t, sent["p-later"], "edited before its page")
	assert.Equal(t, int64(2), h.transport.pulledAt[0], "从已经落到的位置接着拉，不再从头盖一遍")
	assert.Empty(t, h.outbound.rows)
	pending, err := h.svc.loadRebasePending(ctx)
	require.NoError(t, err)
	assert.Zero(t, pending)
}

func TestRebase_GivenEditsWhilePausedMidSnapshot_ThenTheyAreNotOverwritten(t *testing.T) {
	h := newHarness(t, true)
	gate := withVersionGate(h, nil)
	require.NoError(t, h.svc.saveCursor(context.Background(), cursorState{AccountID: 7, Cursor: 500}))
	h.transport.pullErrs = []error{localsync.ErrCursorUnknown, nil, pausedErr()}
	testEditsSurviveAnInterruptedRebase(t, h, gate)
}

// 换了 server / 账号的那次重建是同一条路径；做完之后身份也要一起记下，否则下一轮又从头来。
func TestIdentityRebase_GivenEditsWhilePausedMidSnapshot_ThenTheyAreNotOverwritten(t *testing.T) {
	h := newHarness(t, true)
	gate := withVersionGate(h, nil)
	ctx := context.Background()
	require.NoError(t, h.svc.saveServerIdentity(ctx, serverIdentity{ServerURL: "https://old.example", AccountID: 3}))
	h.transport.pullErrs = []error{nil, pausedErr()}
	testEditsSurviveAnInterruptedRebase(t, h, gate)

	recorded, err := h.svc.loadServerIdentity(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), recorded.AccountID)
	h.transport.pulledAt = nil
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.NotContains(t, h.transport.pulledAt, int64(0), "下一轮不再重建")
}

// 重建做到一半 server 的历史又换了一次：接着拉会被判「不认识游标」，这时才从头再来。
func TestRebase_GivenHistoryChangedAgainWhilePaused_ThenItStartsOver(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	ctx := context.Background()
	h.adapter.rows["p-mine"] = "only local"
	h.state.meta["project:p-mine"] = syncmeta_entity.SyncMeta{SyncID: "p-mine", SyncAccountID: 7, SyncVersion: 500}
	require.NoError(t, h.svc.saveCursor(ctx, cursorState{AccountID: 7, Cursor: 500}))
	h.transport.pullErrs = []error{localsync.ErrCursorUnknown, nil, pausedErr(), localsync.ErrCursorUnknown}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{projectItem("p-remote", "theirs", 2)}, NextCursor: 2, HasMore: true,
	}}
	require.Error(t, h.svc.SyncOnce(ctx))

	h.transport.pulledAt, h.transport.results = nil, acceptAt(9)
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 0}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.Equal(t, []int64{2, 0}, h.transport.pulledAt[:2])
	require.NotEmpty(t, h.transport.pushed)
	assert.Contains(t, pushedSyncIDs(h.transport.pushed[len(h.transport.pushed)-1]), "p-mine")
}

// 超窗口设备的全量快照落到一半就暂停：已经被盖掉的那一行，用户那一版只在内存里，必须当场
// 留进「没能同步的改动」；还没轮到的那一行原样留在队列里。
func TestResync_GivenMismatchMidSnapshot_ThenTheUsersOverwrittenContentIsKept(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	ctx := context.Background()
	for _, id := range []string{"p-hit", "p-wait"} {
		h.adapter.rows[id] = "mine " + id
		h.state.meta["project:"+id] = syncmeta_entity.SyncMeta{SyncID: id, SyncAccountID: 7, SyncVersion: 4}
		require.NoError(t, h.outbound.Create(ctx, &syncqueue_entity.OutboundQueueItem{
			SyncAccountID: 7, EntityType: syncwire.KindProject, EntitySyncID: id,
			Op: OpUpdate, BaseVersion: 4, QueuedAt: h.nowMs,
		}))
	}
	// 编辑之后、上行之前落过一次别人的改动：行上的版本比基版本新，但这不是这次快照盖的。
	h.state.meta["project:p-wait"] = syncmeta_entity.SyncMeta{SyncID: "p-wait", SyncAccountID: 7, SyncVersion: 6}
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, localsync.ErrResyncRequired
	}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{projectItem("p-hit", "theirs", 9)}, NextCursor: 9, HasMore: true,
	}}
	h.transport.pullErrs = []error{nil, pausedErr()}

	err := h.svc.SyncOnce(ctx)
	require.ErrorIs(t, errAsMismatch(err), errMismatchSeen)

	assert.Equal(t, "theirs", h.adapter.rows["p-hit"], "前提：快照已经盖掉这一行")
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "p-hit", h.lost.rows[0].EntitySyncID)
	assert.Contains(t, h.lost.rows[0].PayloadJSON, "mine p-hit", "留的是用户那一版，不是 server 的内容")
	require.Len(t, h.outbound.rows, 1)
	assert.Equal(t, "p-wait", h.outbound.rows[0].EntitySyncID)
	assert.Equal(t, "mine p-wait", h.adapter.rows["p-wait"])
}

// 暂停期间的本地编辑只入队：每改一次就问一次 healthz，等于把打字变成请求。
func TestLocalEdits_WhilePaused_AreQueuedWithoutAskingHealthz(t *testing.T) {
	h := newHarness(t, true)
	gate := withVersionGate(h, nil)
	gate.setPaused(true)

	editWhilePaused(h, "p-1", "one")
	editWhilePaused(h, "p-2", "two")

	assert.Zero(t, gate.checkCount())
	assert.Empty(t, h.transport.pushed)
	assert.Len(t, h.outbound.rows, 2)
}

// 这一轮被打断时，已经落地的那些行照样要告诉界面：恢复后它们会被版本守卫当成重复投递
// 跳过，不会再有第二次通知。
func TestPull_GivenMismatchAfterRowsLanded_ThenTheUIIsStillTold(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	var told [][]string
	h.svc.SetEmitter(func(kinds []string) { told = append(told, kinds) })
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{projectItem("p-1", "theirs", 2)}, NextCursor: 2, HasMore: true,
	}}
	h.transport.pullErrs = []error{nil, pausedErr()}

	require.Error(t, h.svc.SyncOnce(context.Background()))
	assert.Equal(t, [][]string{{syncwire.KindProject}}, told)
}

// 版本不一致不算上报失败：退让最长 30 分钟，算进去的话恢复之后本机路径还要再等那么久。
func TestReportBackoff_GivenAVersionMismatch_ThenItDoesNotGrow(t *testing.T) {
	var off backoff
	for range 10 {
		off.settle(pausedErr(), true)
		assert.True(t, off.due())
	}
	off.settle(localsync.ErrResyncRequired, true)
	assert.False(t, off.due(), "其它失败照常退让")

	var syncOff backoff
	syncOff.settle(pausedErr(), false)
	assert.False(t, syncOff.due(), "同步按既有节奏重新核对，照常退让")
}

// 别的账号的重建没做完时切到这个账号：本机版本号已经被清过，身份却还是这个账号的。只认
// 「同一个账号」的标记会让这里按普通下行走，server 不认识的本地行再也不会重推。
func TestRebase_GivenAnotherAccountsUnfinishedRebase_ThenThisAccountRebuildsFromScratch(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	ctx := context.Background()
	require.NoError(t, h.svc.saveServerIdentity(ctx, serverIdentity{ServerURL: normalizeServerURL(serverA), AccountID: 7}))
	require.NoError(t, h.svc.saveRebasePending(ctx, 3))
	require.NoError(t, h.svc.saveCursor(ctx, cursorState{AccountID: 7, Cursor: 40}))
	h.adapter.rows["p-mine"] = "only local"
	h.state.meta["project:p-mine"] = syncmeta_entity.SyncMeta{SyncID: "p-mine", SyncAccountID: 7}
	h.transport.results = acceptAt(9)

	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Equal(t, int64(0), h.transport.pulledAt[0])
	require.NotEmpty(t, h.transport.pushed)
	assert.Contains(t, pushedSyncIDs(h.transport.pushed[0]), "p-mine")
	pending, err := h.svc.loadRebasePending(ctx)
	require.NoError(t, err)
	assert.Zero(t, pending)
}

// 合并落败的那一行已经删掉、胜者也已落地，这一轮才被打断：下次墓碑会被当成重复投递，
// 不会再有第二次留证的机会，所以打断时也要把「被覆盖」记下。
func TestPull_GivenMismatchAfterAMergeLoss_ThenTheLosingContentIsStillRecorded(t *testing.T) {
	for name, interrupt := range map[string]func(h *harness){
		"next page": func(h *harness) { h.transport.pullErrs = []error{nil, pausedErr()} },
		"replaying deferred rows": func(h *harness) {
			h.adapter.applyFn = func(*inbound) error { return pausedErr() }
			require.NoError(t, h.inbound.Create(context.Background(), &syncqueue_entity.InboundQueueItem{
				SyncAccountID: 7, EntityType: syncwire.KindProject, EntitySyncID: "p-waiting", ReceivedAt: h.nowMs,
				PayloadJSON: `{"kind":"project","sync_id":"p-waiting","version":5,"payload":{"name":"x","default_device_fingerprint":""}}`,
			}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, true)
			withVersionGate(h, nil)
			loc := newFakeAdapter(syncwire.KindProjectLocation)
			loc.rows["loc-mine"] = "/srv/mine"
			loc.loadFn = func(syncID string) (*outbound, error) {
				return &outbound{
					SyncID: syncID, ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
					Payload: []byte(`{"path":"/srv/mine"}`),
				}, nil
			}
			h.svc.adapters[loc.kind()] = loc
			h.state.meta["project_location:loc-mine"] = syncmeta_entity.SyncMeta{SyncID: "loc-mine", SyncVersion: 3}
			loc.naturalKey["proj-1|fp-builder"] = "loc-winner"
			h.transport.pages = []*syncwire.PullPage{{
				Items: []syncwire.PullItem{{
					Kind: syncwire.KindProjectLocation, SyncID: "loc-mine", Version: 10,
					ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder", DeletedAt: 1700,
				}},
				NextCursor: 10, HasMore: name == "next page",
			}}
			interrupt(h)

			require.ErrorIs(t, errAsMismatch(h.svc.SyncOnce(context.Background())), errMismatchSeen)
			require.Len(t, h.lost.rows, 1)
			assert.JSONEq(t, `{"path":"/srv/mine"}`, h.lost.rows[0].PayloadJSON)
		})
	}
}

// 暂停期间恢复一份带头像的内容会因为取不到头像而失败：给用户的是两端版本，不是内部英文。
func TestRestoreLostChange_WhilePaused_ReportsBothVersions(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	h.adapter.applyFn = func(*inbound) error { return pausedErr() }
	require.NoError(t, h.lost.Create(context.Background(), &syncqueue_entity.LostChange{
		SyncAccountID: 7, EntityType: syncwire.KindProject, EntitySyncID: "p-1",
		PayloadJSON: `{"name":"mine","default_device_fingerprint":""}`,
	}))

	_, err := h.svc.RestoreLostChange(context.Background(), h.lost.rows[0].ID)
	var coded *httputils.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, code.ServerSyncVersionMismatch, coded.Code)
	assert.Contains(t, coded.Msg, otherSyncVersion)
	assert.Contains(t, coded.Msg, syncwire.ContractVersion)
	assert.Len(t, h.lost.rows, 1, "没恢复成就还留在列表里")
}
