package sync_svc

import (
	"errors"
	"fmt"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	running   = session_dispatch_entity.StatusRunning
	completed = session_dispatch_entity.StatusCompleted
	failed    = session_dispatch_entity.StatusFailed
)

// 两端都已保存：当场上传。载荷只有约定的那几样，任务原文、最后回复与本机主键都不出本机。
func TestSessionDispatch_GivenSavedSessions_ThenItIsUploadedWithoutTheTaskText(t *testing.T) {
	account := newLinkAccount("conv-a", "conv-b")
	mine := newDispatchDevice(t, "m", account)

	mine.dispatch("conv-a", "conv-b")

	row := account.rows[syncwire.KindSessionDispatch+":m-1"]
	require.NotNil(t, row, "不等下一个轮询周期")
	assert.JSONEq(t, `{"dispatcher_conversation_id":"conv-a","dispatched_conversation_id":"conv-b",
		"method":"agrctl_send","isolated":true,"status":"queued","started_at":1000,"finished_at":0}`, string(row.Payload))
	assert.NotContains(t, string(row.Payload), "secret")
	assert.Empty(t, row.ScopeSyncID)
}

// 每次状态变化都是同一条记录的更新。
func TestSessionDispatch_GivenStatusChanges_ThenEachReachesTheAccount(t *testing.T) {
	account := newLinkAccount("conv-a", "conv-b")
	mine := newDispatchDevice(t, "m", account)
	row := mine.dispatch("conv-a", "conv-b")

	mine.advance(row, running, 0, true)
	assert.Equal(t, []string{"conv-a→conv-b:running"}, account.dispatches(t))
	mine.advance(row, completed, 5000, true)
	assert.Equal(t, []string{"conv-a→conv-b:completed"}, account.dispatches(t))
	assert.Contains(t, string(account.rows[syncwire.KindSessionDispatch+":m-1"].Payload), `"finished_at":5000`)

	head := account.head
	mine.poll()
	mine.poll()
	assert.Equal(t, head, account.head, "没有新变化就不再推")
	assert.Empty(t, mine.lost.rows)
}

// 只有一端保存：上传，没保存的一端不带标识；它后来保存了，再推一次补上。
func TestSessionDispatch_GivenOneSavedEnd_ThenTheOtherIsFilledInOnceSaved(t *testing.T) {
	for name, tc := range map[string]struct{ saved, unsaved, before string }{
		"only the dispatcher": {"conv-a", "conv-b", "conv-a→:queued"},
		"only the dispatched": {"conv-b", "conv-a", "→conv-b:queued"},
	} {
		t.Run(name, func(t *testing.T) {
			account := newLinkAccount(tc.saved)
			mine := newDispatchDevice(t, "m", account)
			mine.dispatch("conv-a", "conv-b")
			mine.poll()
			require.Equal(t, []string{tc.before}, account.dispatches(t))
			assert.NotContains(t, string(account.rows[syncwire.KindSessionDispatch+":m-1"].Payload), tc.unsaved)

			account.saved[tc.unsaved] = true
			mine.poll()
			assert.Equal(t, []string{"conv-a→conv-b:queued"}, account.dispatches(t))
			assert.Len(t, account.rows, 1, "是同一条")
		})
	}
}

// 两端都没保存：一个标识也不上传；其中一端后来保存了，补传的是此刻的状态。
func TestSessionDispatch_GivenNeitherEndIsSaved_ThenNothingIsUploadedUntilOneIs(t *testing.T) {
	account := newLinkAccount()
	mine := newDispatchDevice(t, "m", account)
	row := mine.dispatch("conv-a", "conv-b")
	mine.advance(row, completed, 5000, true)
	mine.poll()
	require.Empty(t, account.rows)
	assert.Empty(t, mine.outbound.rows, "也不在队列里排着")

	account.saved["conv-b"] = true
	mine.poll()
	assert.Equal(t, []string{"→conv-b:completed"}, account.dispatches(t))
}

// 同步之前就有的记录没有同步标识：永远不上传，之后的状态变化也一样。
func TestSessionDispatch_GivenARecordFromBeforeSync_ThenItNeverUploads(t *testing.T) {
	account := newLinkAccount("conv-a", "conv-b")
	mine := newDispatchDevice(t, "m", account)
	row := mine.store("conv-a", "conv-b")
	row.SyncID = ""
	mine.poll()
	mine.advance(row, completed, 5000, true)
	mine.poll()
	assert.Empty(t, account.rows)
	assert.Empty(t, account.lookups, "也不为它问账号")
}

// 没有通知到同步的变化（启动时把没跑完的收成终态、登出期间）由下一轮补上，
// 即使这一轮问不到哪些会话已保存。
func TestSessionDispatch_GivenAChangeNobodyAnnounced_ThenTheNextRoundUploadsIt(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newDispatchDevice(t, "m", account)
	row := mine.dispatch("conv-a", "conv-b")
	mine.advance(row, failed, 5000, false)
	account.lookupErr = errors.New("502")

	mine.poll()

	assert.Equal(t, []string{"conv-a→:failed"}, account.dispatches(t))
}

// 别的桌面收下记录并跟着更新，即使它没有这两条会话；它不把别人的记录再推回去。
func TestSessionDispatch_GivenAnotherDesktop_ThenItKeepsAndFollowsTheRecord(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine, other := newDispatchDevice(t, "m", account), newDispatchDevice(t, "o", account)
	row := mine.dispatch("conv-a", "conv-b")

	other.poll()
	require.Equal(t, []string{"conv-a→:queued"}, other.list())
	landed := other.dispatches.rows[0]
	assert.True(t, landed.Remote)
	assert.True(t, landed.Isolated)
	assert.EqualValues(t, 1000, landed.Createtime)
	assert.Empty(t, landed.Task)

	account.saved["conv-b"] = true
	mine.advance(row, completed, 5000, true)
	mine.poll()
	head := account.head
	other.poll()
	assert.Equal(t, []string{"conv-a→conv-b:completed"}, other.list())
	assert.EqualValues(t, 5000, other.dispatches.rows[0].Finishtime)
	assert.Equal(t, head, account.head)
	assert.Len(t, mine.dispatches.rows, 1, "自己那条不会以别人的身份再来一份")
	assert.False(t, mine.dispatches.rows[0].Remote)
	assert.Equal(t, "secret task text", mine.dispatches.rows[0].Task)
}

// 删除会话时记录跟着软删：下一轮送出墓碑，别的设备也没了。没上传过的不推墓碑。
func TestSessionDispatch_GivenItsSessionIsDeleted_ThenTheRecordIsTombstoned(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine, other := newDispatchDevice(t, "m", account), newDispatchDevice(t, "o", account)
	mine.dispatch("conv-a", "conv-b")
	mine.dispatch("conv-c", "conv-d")
	other.poll()
	for _, row := range mine.dispatches.rows {
		row.RowStatus = consts.DELETE
	}

	mine.poll()
	other.poll()

	assert.Len(t, account.rows, 1)
	assert.NotZero(t, account.rows[syncwire.KindSessionDispatch+":m-1"].DeletedAt)
	assert.Empty(t, other.list())
}

// 删除已保存的会话时 server 先落了墓碑，派发方随后又推了一次状态：记录在本机也删掉，
// 不复活，也不列进「没能同步的改动」——状态不是用户的编辑。
func TestSessionDispatch_GivenTheAccountDeletedIt_ThenALaterStatusDoesNotBringItBack(t *testing.T) {
	account := newLinkAccount("conv-a", "conv-b")
	mine := newDispatchDevice(t, "m", account)
	row := mine.dispatch("conv-a", "conv-b")
	account.tombstone(syncwire.KindSessionDispatch, "m-1")
	// 排进队列但还没推出去时墓碑已经落在账号里。
	mine.use()
	require.NoError(t, mine.svc.enqueue(mine.ctx, 7, LocalChange{Kind: syncwire.KindSessionDispatch, Op: OpUpdate, Meta: row.SyncMeta}))

	mine.poll()

	assert.Empty(t, mine.list())
	assert.Empty(t, mine.lost.rows)
}

// 本机删了、墓碑还没送达时账号那条又下来一次：不救活。
func TestSessionDispatch_GivenASnapshotBringsBackADeletedRecord_ThenItStaysDeleted(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine, other := newDispatchDevice(t, "m", account), newDispatchDevice(t, "o", account)
	mine.dispatch("conv-a", "conv-b")
	other.poll()
	other.dispatches.rows[0].RowStatus = consts.DELETE
	other.dispatches.rows[0].SyncVersion = 0
	other.use()
	require.NoError(t, other.svc.saveCursor(other.ctx, cursorState{AccountID: 7}))

	other.poll()
	assert.Empty(t, other.list())
	other.poll()
	assert.Empty(t, account.dispatches(t))
}

// 换了一个账号：之前账号里保存过的一端不算数，重新问过才带。
func TestSessionDispatch_GivenAnotherServer_ThenOnlyEndsSavedThereAreUploaded(t *testing.T) {
	mine := newDispatchDevice(t, "m", newLinkAccount("conv-a", "conv-b"))
	mine.dispatch("conv-a", "conv-b")

	after := newLinkAccount("conv-b")
	mine.svc.transport = after
	mine.row.ServerURL = serverB
	mine.poll()
	mine.poll()
	assert.Equal(t, []string{"→conv-b:queued"}, after.dispatches(t))
}

// 换到另一套 server、它已经有这条记录（同一个库换了地址）时整份重拉：本机派发的那条照旧，
// 没保存的一端不会被账号里那份的空标识盖掉。
func TestSessionDispatch_GivenAFullSnapshot_ThenTheLocalRecordKeepsBothEnds(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newDispatchDevice(t, "m", account)
	mine.dispatch("conv-a", "conv-b")
	mine.row.ServerURL = serverB

	mine.poll()

	assert.Equal(t, []string{"conv-a→conv-b:queued"}, mine.list())
	assert.Equal(t, []string{"conv-a→:queued"}, account.dispatches(t))
}

// 保存不了的会话越积越多时，每次周期同步重问的条数有上限，轮着来；没问过的总是当场问。
func TestSessionDispatch_GivenManyUnsavedSessions_ThenEachPollAsksABoundedBatchInTurn(t *testing.T) {
	account := newLinkAccount()
	mine := newDispatchDevice(t, "m", account)
	const pairs = 300 // 600 个会话
	for i := range pairs {
		mine.store(fmt.Sprintf("a-%03d", i), fmt.Sprintf("b-%03d", i))
	}
	mine.poll()
	require.Len(t, account.lookups[0], 2*pairs)

	mine.poll()
	mine.poll()

	require.Len(t, account.lookups, 3)
	assert.Len(t, account.lookups[1], reaskLimit)
	asked := map[string]bool{}
	for _, id := range append(account.lookups[1], account.lookups[2]...) {
		asked[id] = true
	}
	assert.Len(t, asked, 2*pairs, "两轮轮完一遍")
}

// 归属与已保存的两端同入队一起落库：停在中间会让队列里那条带出没确认过的标识。
func TestSessionDispatch_ClaimsAndQueuesInOneTransaction(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newDispatchDevice(t, "m", account)
	mine.dispatch("conv-a", "conv-b")
	assert.Equal(t, 1, mine.svc.tx.(*countingTx).runs)
}
