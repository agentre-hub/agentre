package sync_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/service/sync_svc/mock_sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 会话已保存：关联当场上传，载荷只有两个标识，自然键在列上。另一台设备收下后指向它自己的
// 那个任务。
func TestSessionLink_GivenASavedSession_ThenTheLinkReachesTheOtherDevice(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine, other := newLinkDevice(t, "m", account, 0), newLinkDevice(t, "o", account, 100)

	mine.link("conv-a", "issue-1")

	row := account.rows[syncwire.KindSessionIssueLink+":m-1"]
	require.NotNil(t, row, "不等下一个轮询周期")
	assert.JSONEq(t, `{"conversation_id":"conv-a","issue_sync_id":"issue-1"}`, string(row.Payload))
	assert.Equal(t, syncwire.SessionIssueLinkKey("conv-a", "issue-1"), row.ScopeSyncID)
	assert.NotZero(t, mine.links.rows[0].SyncVersion)

	other.poll()
	assert.Equal(t, []string{"conv-a→issue-1"}, other.list(), "那台设备没有这条会话，关联照样留着")
	assert.EqualValues(t, 101, other.links.rows[0].IssueID, "指向本机的任务主键")
}

// 会话没有保存到账号：关联留在本机；之后保存了，下一个周期补传。
func TestSessionLink_GivenTheSessionIsSavedLater_ThenTheLinkIsBackfilled(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)

	mine.link("conv-b", "issue-1")
	mine.poll()
	require.Empty(t, account.links(t), "没保存的会话，标识也不能上传")
	assert.Equal(t, []string{"conv-b→issue-1"}, mine.list())
	assert.Empty(t, mine.outbound.rows, "也不在队列里排着")

	account.saved["conv-b"] = true
	mine.poll()
	assert.Equal(t, []string{"conv-b→issue-1"}, account.links(t))
}

// 升级前就有的关联没有经过通知，登录后的第一轮同步照样上传。
func TestSessionLink_GivenLinksFromBeforeTheUpgrade_ThenTheyAreUploaded(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)
	mine.store("conv-a", "issue-1")
	mine.store("conv-a", "issue-2")
	mine.store("conv-b", "issue-2")

	mine.poll()

	assert.Equal(t, []string{"conv-a→issue-1", "conv-a→issue-2"}, account.links(t))
}

// 问账号的时机：周期同步每轮把待定的会话合成一次问；本地编辑与通道信号触发的那些轮次只问
// 没问过的，不为每次编辑多发一次请求。没有待定的就不问。
func TestSessionLink_AsksOncePerPollAndNotOnEveryEdit(t *testing.T) {
	account := newLinkAccount("conv-a")
	lookup := mock_sync_svc.NewMockSavedConversationLookup(gomock.NewController(t))
	mine := newLinkDevice(t, "m", struct {
		*priceAccount
		SavedConversationLookup
	}{account.priceAccount, lookup}, 0)
	edit := func() {
		mine.use()
		require.NoError(t, mine.svc.syncOnce(mine.ctx, false))
	}

	mine.poll()

	lookup.EXPECT().SavedConversations(gomock.Any(), []string{"conv-b"}).Return(map[string]bool{}, nil)
	mine.link("conv-b", "issue-1")
	mine.link("conv-b", "issue-2")
	edit()

	lookup.EXPECT().SavedConversations(gomock.Any(), []string{"conv-c"}).Return(map[string]bool{"conv-c": true}, nil)
	mine.link("conv-c", "issue-1")
	assert.Equal(t, []string{"conv-c→issue-1"}, account.links(t))

	lookup.EXPECT().SavedConversations(gomock.Any(), []string{"conv-b"}).Return(map[string]bool{}, nil)
	mine.poll()
}

// 问不到不影响别的同步，也不当成「没保存」：下一轮（哪怕只是一次编辑）接着问。
func TestSessionLink_GivenTheLookupFails_ThenTheRoundCompletesAndItIsAskedAgain(t *testing.T) {
	account := newLinkAccount("conv-a")
	account.lookupErr = errors.New("502")
	mine := newLinkDevice(t, "m", account, 0)
	mine.adapter.rows["p-1"] = "Alpha"
	mine.link("conv-a", "issue-1")
	mine.svc.NotifyLocalChange(mine.ctx, LocalChange{Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"}})
	assert.Contains(t, account.rows, "project:p-1")
	assert.Empty(t, account.links(t))

	account.lookupErr = nil
	require.NoError(t, mine.svc.syncOnce(mine.ctx, false))
	assert.Equal(t, []string{"conv-a→issue-1"}, account.links(t))
}

// 出入口没有查询能力时一条也不传：宁可不传，不能当成都保存了。
func TestSessionLink_GivenNoLookup_ThenNothingIsUploaded(t *testing.T) {
	account := newLinkAccount()
	mine := newLinkDevice(t, "m", account.priceAccount, 0)
	mine.link("conv-a", "issue-1")
	mine.poll()
	assert.Empty(t, account.links(t))
}

// 任务还没到：关联先等着，任务落地后跟着落地。
func TestSessionLink_GivenTheIssueHasNotArrived_ThenTheLinkWaits(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine, other := newLinkDevice(t, "m", account, 0), newLinkDevice(t, "o", account, 100)
	mine.addIssue("issue-9", 9)
	mine.link("conv-a", "issue-9")

	other.poll()
	require.Empty(t, other.list())
	other.addIssue("issue-9", 109)
	other.poll()
	assert.Equal(t, []string{"conv-a→issue-9"}, other.list())
}

// 两台设备互不知情地关联了同一对：账号与两台设备最后都只有一条，也不留「没能同步的改动」。
func TestSessionLink_GivenTheSamePairLinkedOnTwoDevices_ThenOneLinkRemains(t *testing.T) {
	for name, unsaved := range map[string]bool{"both upload": false, "the second is only claimed later": true} {
		t.Run(name, func(t *testing.T) {
			account := newLinkAccount("conv-a")
			a, b := newLinkDevice(t, "a", account, 0), newLinkDevice(t, "b", account, 100)
			if unsaved {
				b.store("conv-a", "issue-1")
				a.link("conv-a", "issue-1")
			} else {
				a.link("conv-a", "issue-1")
				// b 还没拉到 a 那条就已经把自己的排进了队列。
				b.use()
				row := b.store("conv-a", "issue-1")
				row.SyncAccountID = 7
				require.NoError(t, b.svc.enqueue(b.ctx, 7, LocalChange{Kind: syncwire.KindSessionIssueLink, Op: OpCreate, Meta: row.SyncMeta}))
			}
			for range 2 {
				b.poll()
				a.poll()
			}

			assert.Equal(t, []string{"conv-a→issue-1"}, account.links(t))
			assert.Equal(t, []string{"conv-a→issue-1"}, a.list())
			assert.Equal(t, []string{"conv-a→issue-1"}, b.list())
			assert.Equal(t, a.links.live("conv-a", 1).SyncID, b.links.live("conv-a", 101).SyncID, "是同一条")
			assert.Empty(t, append(a.lost.rows, b.lost.rows...))
		})
	}
}

// 取消关联到达另一台设备；取消之后再关联是新的一条，两台都看得到。
func TestSessionLink_GivenUnlinkThenRelink_ThenBothDevicesFollow(t *testing.T) {
	account := newLinkAccount("conv-a")
	a, b := newLinkDevice(t, "a", account, 0), newLinkDevice(t, "b", account, 100)
	a.link("conv-a", "issue-1")
	b.poll()

	b.unlink("conv-a", "issue-1")
	a.poll()
	assert.Empty(t, account.links(t))
	assert.Empty(t, a.list())

	b.link("conv-a", "issue-1")
	a.poll()
	assert.Equal(t, []string{"conv-a→issue-1"}, account.links(t))
	assert.Equal(t, []string{"conv-a→issue-1"}, a.list())
}

// 一台取消、另一台取消后又关联：不论谁先上行，结果都是关联着（新的那条没有被取消过）。
func TestSessionLink_GivenUnlinkOnOneAndRelinkOnAnother_ThenTheNewLinkWins(t *testing.T) {
	for _, relinkFirst := range []bool{true, false} {
		account := newLinkAccount("conv-a")
		a, b := newLinkDevice(t, "a", account, 0), newLinkDevice(t, "b", account, 100)
		a.link("conv-a", "issue-1")
		b.poll()

		// 两台都离线着改，随后各自上线。
		a.links.live("conv-a", 1).Status = consts.DELETE
		b.links.live("conv-a", 101).Status = consts.DELETE
		b.store("conv-a", "issue-1")
		first, second := a, b
		if relinkFirst {
			first, second = b, a
		}
		for range 2 {
			first.poll()
			second.poll()
		}

		assert.Equal(t, []string{"conv-a→issue-1"}, account.links(t))
		assert.Equal(t, []string{"conv-a→issue-1"}, a.list())
		assert.Equal(t, []string{"conv-a→issue-1"}, b.list())
		assert.Empty(t, append(a.lost.rows, b.lost.rows...), "同一条被两台各取消一次，不是没能同步的改动")
	}
}

// 没上传过的关联取消时账号什么都不知道，不推墓碑。
func TestSessionLink_GivenANeverUploadedLinkIsRemoved_ThenNothingIsPushed(t *testing.T) {
	account := newLinkAccount()
	mine := newLinkDevice(t, "m", account, 0)
	mine.link("conv-b", "issue-1")
	mine.unlink("conv-b", "issue-1")
	mine.poll()
	assert.Empty(t, account.rows)
}

// 会话或任务删除时仓储直接软删关联（没有逐条通知）：下一轮同步把传过的那些落墓碑。
func TestSessionLink_GivenItsSessionOrIssueIsDeleted_ThenTheUploadedLinksAreTombstoned(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)
	mine.link("conv-a", "issue-1")
	mine.link("conv-b", "issue-2")
	for _, row := range mine.links.rows {
		row.Status = consts.DELETE
	}

	mine.poll()

	assert.NotZero(t, account.rows[syncwire.KindSessionIssueLink+":m-1"].DeletedAt)
	assert.Len(t, account.rows, 1, "没传过的那条不推墓碑")
	assert.NotZero(t, mine.links.rows[0].SyncDeletedAt, "送达之后不再重推")
}

// 删除会话时 server 先把它的关联落了墓碑，本机随后又推自己的那条：同一次删除，不留记录。
func TestSessionLink_GivenTheServerTombstonedItFirst_ThenNoLostChangeIsKept(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)
	mine.link("conv-a", "issue-1")
	mine.links.rows[0].Status = consts.DELETE
	account.tombstone(syncwire.KindSessionIssueLink, "m-1")

	mine.poll()

	assert.Empty(t, account.links(t))
	assert.Empty(t, mine.lost.rows)
}

// 本机刚取消、删除还没送达时，账号那条又下来一次（全量快照）：不救活，删除照常送达。
func TestSessionLink_GivenASnapshotBringsBackARemovedLink_ThenItStaysRemoved(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)
	mine.link("conv-a", "issue-1")
	mine.links.rows[0].Status = consts.DELETE
	mine.links.rows[0].SyncVersion = 0
	require.NoError(t, mine.svc.saveCursor(mine.ctx, cursorState{AccountID: 7}))

	mine.poll()
	assert.Empty(t, mine.list())
	mine.poll()
	assert.Empty(t, account.links(t))
}

// 换了一套 server：会话在新账号里没保存，旧账号里传过的关联也不能带过去；保存之后补传。
func TestSessionLink_GivenAnotherServer_ThenOnlySessionsSavedThereAreUploaded(t *testing.T) {
	before := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", before, 0)
	mine.link("conv-a", "issue-1")
	require.Len(t, before.links(t), 1)

	after := newLinkAccount()
	mine.svc.transport = after
	mine.row.ServerURL = serverB
	mine.poll()
	mine.poll()
	require.Empty(t, after.links(t))
	assert.Equal(t, []string{"conv-a→issue-1"}, mine.list())

	after.saved["conv-a"] = true
	mine.poll()
	assert.Equal(t, []string{"conv-a→issue-1"}, after.links(t))
}

// 同一套 server 的库被重建：归属没变、版本号没了，同样要重新确认会话保存着没有。
func TestSessionLink_GivenTheServerWasRebuilt_ThenSavedStateIsCheckedAgain(t *testing.T) {
	account := newLinkAccount("conv-a")
	mine := newLinkDevice(t, "m", account, 0)
	mine.link("conv-a", "issue-1")
	mine.poll() // 游标走到自己刚推的那一版，重建之后才认得出
	require.Len(t, account.links(t), 1)

	account.rows, account.head = map[string]*syncwire.PullItem{}, 0
	account.saved = map[string]bool{}
	mine.poll()
	mine.poll()
	require.Empty(t, account.links(t))

	account.saved["conv-a"] = true
	mine.poll()
	assert.Equal(t, []string{"conv-a→issue-1"}, account.links(t))
}

// 载荷缺一半标识的关联不落库。
func TestSessionIssueLinkAdapter_GivenAnEmptyIdentifier_ThenNothingIsWritten(t *testing.T) {
	account := newLinkAccount()
	mine := newLinkDevice(t, "m", account, 0)
	account.put(syncwire.KindSessionIssueLink, "bad-1", `{"conversation_id":"","issue_sync_id":"issue-1"}`)
	account.put(syncwire.KindSessionIssueLink, "bad-2", `{"conversation_id":"conv-a","issue_sync_id":""}`)
	mine.poll()
	assert.Empty(t, mine.links.rows)
}

// 任务已经不在本机：没有可表达的引用，不上行。
func TestSessionIssueLinkAdapter_GivenItsIssueIsGone_ThenItIsNotLoaded(t *testing.T) {
	mine := newLinkDevice(t, "m", newLinkAccount("conv-a"), 0)
	mine.use()
	mine.store("conv-a", "issue-1")
	delete(mine.issues.rows, 1)

	out, err := (&sessionIssueLinkAdapter{}).load(context.Background(), "m-1")
	require.NoError(t, err)
	assert.Nil(t, out)
}
