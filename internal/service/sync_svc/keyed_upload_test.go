package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 上行是后到者胜：本机拿着缺 key 或过时的一行去上行，账号里那把 key、那份设置就没了，
// 所有设备跟着丢。本文件守的是「不上行」，以及用户那次改动没有悄悄消失。

// ── 没落地的一行 ────────────────────────────────────────────────────────────

func TestPushBatch_GivenAHeldProvider_ThenTheEditWaitsAndIsKeptWhenTheAccountVersionLands(t *testing.T) {
	w := newProviderWorld(t)
	base := w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failGet = true
	require.NoError(t, w.poll())
	w.adapter.rows["p-1"] = "Mine"

	w.editLocally("prov-1", "https://mine", "sk-typed")
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpUpdate,
		Meta: syncmeta_entity.SyncMeta{SyncID: "prov-1", SyncAccountID: 7, SyncVersion: base},
	})
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})
	assert.NotNil(t, w.account.rows["project:p-1"], "别的改动照常上行")
	require.Len(t, w.outbound.rows, 1, "供应商的改动留在队列里")
	w.putProvider("prov-1", "https://new", "sk-new") // 又来一版，钥匙串仍然读不了
	require.NoError(t, w.poll())
	require.Len(t, w.outbound.rows, 1)
	assert.Equal(t, "https://mine", w.providers.rows["prov-1"].BaseURL)
	assert.Empty(t, w.lost.rows, "还没被盖掉，不提前记")

	w.kc.failGet = false
	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://new", "sk-new")
	assert.False(t, w.account.pushedProvider("prov-1"))
	assert.Empty(t, w.outbound.rows)
	require.Len(t, w.lost.rows, 1)
	lost := w.lost.rows[0]
	assert.Equal(t, syncqueue_entity.ReasonOverwritten, lost.Reason)
	assert.Equal(t, base, lost.BaseVersion)
	assert.Equal(t, "fp-other", lost.OriginDevice, "被谁盖掉的")
	assert.Contains(t, lost.PayloadJSON, "https://mine")
	w.requireNoKeyAnywhere()
}

// 写入每轮都失败：改动只记一次，不会每 30 秒多一条。
func TestRetryHeld_GivenEveryAttemptFails_ThenTheEditIsRecordedOnce(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.edit("prov-1", "https://mine", "")
	for range 5 {
		require.NoError(t, w.poll())
	}
	require.Len(t, w.lost.rows, 1)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://mine")
}

// 落地到一半的新供应商会被当成「本机新建」认领；那不是用户的改动，不进列表。
func TestRetryHeld_GivenAHalfLandedNewProviderWasClaimed_ThenNothingIsReportedAsLost(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-1", "https://one", "sk-one")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	require.NoError(t, w.poll())

	w.kc.failSet = false
	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://one", "sk-one")
	assert.Empty(t, w.lost.rows)
	assert.Empty(t, w.outbound.rows)
}

// 认领的那一行内容不一样（例如登录前导入过、又改过）就是用户的，要留住。
func TestApplyKeyed_GivenAClaimedRowThatDiffers_ThenItIsKeptAsALostChange(t *testing.T) {
	w := newProviderWorld(t)
	w.providers.store(llm_provider_entity.LLMProvider{
		ProviderKey: "prov-1", Name: "Imported", BaseURL: "https://imported", Status: consts.ACTIVE,
	}, "any", "[]", nil)
	w.putProvider("prov-1", "https://one", "sk-one")

	require.NoError(t, w.poll())

	w.requireSynced("prov-1", "https://one", "sk-one")
	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	require.Len(t, w.lost.rows, 1)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://imported")
	assert.Empty(t, w.outbound.rows)
}

// 删除照发：它不会盖掉 key，扣着它反而会让随后的落地把用户删掉的供应商建回来。
func TestPushBatch_GivenAHeldProviderIsDeletedHere_ThenTheDeletionGoesUp(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())

	w.kc.failSet = false
	w.remove("prov-1")
	w.account.pulls = nil
	require.NoError(t, w.poll())

	assert.Positive(t, w.account.rows[syncwire.KindLLMProvider+":prov-1"].DeletedAt)
	assert.Equal(t, consts.DELETE, w.providers.rows["prov-1"].Status)
	assert.Empty(t, w.inbound.rows)
	assert.Len(t, w.account.pulls, 1, "本机已经站在更新的一版上，不必补取")
	w.requireNoKeyAnywhere()
}

// 删除还没送到（这一轮的应答里没有它），落地就不能把它建回来。
func TestApplyKeyed_GivenADeletionIsStillQueued_ThenTheRowIsNotRecreated(t *testing.T) {
	for _, held := range []bool{true, false} {
		t.Run(fmt.Sprintf("already held=%v", held), func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			if held {
				w.putProvider("prov-1", "https://new", "sk-new")
				w.kc.failSet = true
				require.NoError(t, w.poll())
				w.kc.failSet = false
			}
			w.account.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) { return nil, nil }
			w.remove("prov-1")
			if !held {
				w.putProvider("prov-1", "https://new", "sk-new")
			}
			require.NoError(t, w.poll())
			assert.Equal(t, consts.DELETE, w.providers.rows["prov-1"].Status)
			assert.Empty(t, w.localKey("prov-1"))

			w.account.results = nil
			require.NoError(t, w.poll())
			assert.Positive(t, w.account.rows[syncwire.KindLLMProvider+":prov-1"].DeletedAt)
			assert.Equal(t, consts.DELETE, w.providers.rows["prov-1"].Status)
			assert.Empty(t, w.inbound.rows)
		})
	}
}

// ── 停在中间 ────────────────────────────────────────────────────────────────

// 版本号已经记下、标记还没撤就停了：本机其实是完整的。重取同一版再落一次，然后撤标记。
func TestSyncOnce_GivenAppStoppedBeforeTheMarkerWasDropped_ThenItIsDroppedNextTime(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.meta.crashAfterSave = true
	w.crashDuring(func() { _ = w.poll() })
	require.Len(t, w.queuedInbound("prov-1"), 1)

	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://new", "sk-new")
	assert.Empty(t, w.lost.rows)
}

// 记版本号失败：内容都在，但不能当成落地了，也不能让随后的编辑上行。
func TestSyncOnce_GivenSavingTheVersionFailed_ThenTheRowStaysHeld(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.meta.saveErr = errors.New("database is locked")
	require.NoError(t, w.poll())
	w.meta.saveErr = nil
	w.edit("prov-1", "https://mine", "")
	assert.False(t, w.account.pushedProvider("prov-1"))

	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://new", "sk-new")
}

// 停在补取落地的中间，同样由标记接住：游标早就越过了这一版。
func TestRetryHeld_GivenAppStoppedWhileLandingAgain_ThenItIsFetchedOnceMore(t *testing.T) {
	for _, window := range []string{"after-delete", "after-commit", "after-set"} {
		t.Run(window, func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			w.putProvider("prov-1", "https://new", "sk-new")
			w.kc.failGet = true
			require.NoError(t, w.poll())
			w.kc.failGet = false
			w.providers.crashAt = window
			w.crashDuring(func() { _ = w.poll() })

			w.edit("prov-1", "https://mine", "sk-typed")
			require.NoError(t, w.poll())
			assert.Equal(t, "sk-new", w.account.provider(t, "prov-1").APIKey)
			w.requireSynced("prov-1", "https://new", "sk-new")
		})
	}
}

// ── 本机没有 key ────────────────────────────────────────────────────────────

func TestConfirmKeyless_GivenAProviderThatNeverHadAKey_ThenItStillSyncs(t *testing.T) {
	w := newProviderWorld(t)
	// 新建：账号从没见过它。
	w.providers.store(llm_provider_entity.LLMProvider{
		ProviderKey: "prov-local", Name: "Ollama", BaseURL: "http://localhost", Status: consts.ACTIVE,
	}, "any", "[]", nil)
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: syncwire.KindLLMProvider, Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "prov-local"},
	})
	assert.Equal(t, "http://localhost", w.account.provider(t, "prov-local").BaseURL, "同一轮就上行")

	// 再改：账号那一版也没有 key，多一次单行查询之后当场上行。
	version := w.version("prov-local")
	w.account.pulls = nil
	w.edit("prov-local", "http://elsewhere", "")
	assert.Equal(t, "http://elsewhere", w.account.provider(t, "prov-local").BaseURL)
	assert.Equal(t, []pullCall{{0, pullLimit}, {version, pullLimit}, {version - 1, 1}}, w.account.pulls)
	assert.Empty(t, w.outbound.rows)
	assert.Empty(t, w.inbound.rows)
	assert.Empty(t, w.lost.rows)

	// 补上第一把 key 是普通的编辑。
	w.edit("prov-local", "http://elsewhere", "sk-first")
	assert.Equal(t, "sk-first", w.account.provider(t, "prov-local").APIKey)
}

// 钥匙串条目没了（换了电脑、被清掉），本机没有任何失败可记：照样不能拿空 key 去上行。
func TestConfirmKeyless_GivenTheKeyWasLostHere_ThenTheAccountKeepsItAndItComesBack(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	require.NoError(t, w.kc.Delete(keychain.LLMProviderAPIKeyAccount("prov-1")))

	w.edit("prov-1", "https://mine", "")
	assert.False(t, w.account.pushedProvider("prov-1"))
	require.NoError(t, w.poll())

	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	w.requireSynced("prov-1", "https://one", "sk-one")
	require.Len(t, w.lost.rows, 1)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://mine")
	w.requireNoKeyAnywhere()
}

// 本机没有 key，而账号刚由另一台设备补上了一把：先收到那一版，改动留证。
func TestConfirmKeyless_GivenTheAccountJustGotAKey_ThenItIsNotCleared(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "")
	w.putProvider("prov-1", "https://one", "sk-added")

	w.edit("prov-1", "https://mine", "")
	require.NoError(t, w.poll())

	assert.Equal(t, "sk-added", w.account.provider(t, "prov-1").APIKey)
	w.requireSynced("prov-1", "https://one", "sk-added")
	require.Len(t, w.lost.rows, 1)
}

// 查询期间那一行又变了：不确定就不上行，等它落地。
func TestConfirmKeyless_GivenTheRowMovedWhileItWasChecked_ThenItIsNotUploaded(t *testing.T) {
	for _, rowBetween := range []bool{true, false} {
		t.Run(fmt.Sprintf("another row comes first=%v", rowBetween), func(t *testing.T) {
			w := newProviderWorld(t)
			version := w.seedProvider("prov-1", "https://one", "")
			if rowBetween {
				w.account.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
			}
			w.account.onPull = func(c pullCall) error {
				if c == (pullCall{version - 1, 1}) {
					w.account.onPull = nil
					w.putProvider("prov-1", "https://one", "sk-added")
				}
				return nil
			}
			w.edit("prov-1", "https://mine", "")
			require.NoError(t, w.poll())

			assert.Equal(t, "sk-added", w.account.provider(t, "prov-1").APIKey)
			w.requireSynced("prov-1", "https://one", "sk-added")
		})
	}
}

// 本机站的版本比账号旧、正常下行也不会再送来（行上的版本号被一次旧的整行回写带回去了）：
// 账号那一版哪怕没有 key 也比本机新，不能拿旧内容去盖。
func TestConfirmKeyless_GivenTheAccountRowIsNewer_ThenItLandsInsteadOfBeingOverwritten(t *testing.T) {
	w := newProviderWorld(t)
	old := w.seedProvider("prov-1", "https://one", "")
	w.putProvider("prov-1", "https://two", "")
	require.NoError(t, w.poll())
	meta := w.state.meta[w.state.key(syncwire.KindLLMProvider, "prov-1")]
	meta.SyncVersion = old
	w.state.meta[w.state.key(syncwire.KindLLMProvider, "prov-1")] = meta

	w.edit("prov-1", "https://mine", "")
	assert.False(t, w.account.pushedProvider("prov-1"))
	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://two", "")
	require.Len(t, w.lost.rows, 1)
}

// 账号那一行解不开，就说不清它有没有 key：当它有。
func TestKeylessPayload_GivenAnUndecodablePayload_ThenItIsNotTakenAsKeyless(t *testing.T) {
	assert.True(t, keylessPayload(json.RawMessage(`{"name":"A"}`)))
	assert.False(t, keylessPayload(json.RawMessage(`{"api_key":"sk-1"}`)))
	assert.False(t, keylessPayload(json.RawMessage(`{"api_key":1}`)))
	assert.False(t, keylessPayload(nil))
}

// 钥匙串读不了时读不出 key：那一条留着，不把整条上行队列与下行一起堵住。
func TestPushBatch_GivenTheKeyStoreCannotBeRead_ThenOtherWorkGoesOn(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	w.adapter.rows["p-1"] = "Mine"
	w.account.put("project", "p-2", `{"name":"Theirs","default_device_fingerprint":""}`)
	w.kc.failGet = true

	w.edit("prov-1", "https://mine", "")
	w.svc.NotifyLocalChange(w.ctx, LocalChange{
		Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})
	require.NoError(t, w.poll())
	assert.NotNil(t, w.account.rows["project:p-1"])
	assert.Contains(t, w.adapter.rows, "p-2")
	require.Len(t, w.outbound.rows, 1)

	w.kc.failGet = false
	require.NoError(t, w.poll())
	assert.Equal(t, "https://mine", w.account.provider(t, "prov-1").BaseURL)
	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	assert.Empty(t, w.outbound.rows)
}

// 离线超过墓碑窗口时，server 只在上行那一刻认得出来（R6a），而随后的下行会刷新那个窗口。
// 这时不能跳过这一条先去下行：钥匙串恢复后它会当成普通改动上行，把已经删掉、墓碑也回收了的
// 供应商推回去。
func TestPushBatch_GivenTheKeyStoreCannotBeReadAfterTheWindow_ThenNothingIsPulledFirst(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	w.offline(func() { w.edit("prov-1", "https://mine", "") })
	delete(w.account.rows, syncwire.KindLLMProvider+":prov-1")
	w.nowMs += TombstoneWindow.Milliseconds() + 1
	w.kc.failGet, w.account.pulls = true, nil

	require.ErrorIs(t, w.poll(), llm_provider_repo.ErrKeychainUnavailable)
	assert.Empty(t, w.account.pulls)
	require.Len(t, w.outbound.rows, 1)
}

// ── 换账号、登出 ────────────────────────────────────────────────────────────

func TestSyncOnce_GivenLoggedOutOrAnotherAccount_ThenHeldRowsWaitForTheirOwnAccount(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.kc.failSet = false
	mine, marker := w.account, w.queuedInbound("prov-1")[0].PayloadJSON

	// 登出：什么都不发、什么都不动。
	keychainAccount := w.row.KeychainAccount
	w.row.KeychainAccount = ""
	mine.pulls = nil
	require.NoError(t, w.poll())
	assert.Empty(t, mine.pulls)
	assert.Equal(t, marker, w.queuedInbound("prov-1")[0].PayloadJSON)
	w.row.KeychainAccount = keychainAccount

	// 换到另一个账号：不拿上一个账号的版本号去问它，也不拦它自己的供应商。
	other := newAccountServer()
	w.account, w.row.ServerUserID = other, 8
	w.restart()
	w.seedProvider("prov-2", "https://two", "sk-two")
	require.NoError(t, w.poll())
	for _, call := range other.pulls {
		assert.NotEqual(t, 1, call.limit)
	}
	w.edit("prov-2", "https://two-mine", "")
	assert.Equal(t, "https://two-mine", other.provider(t, "prov-2").BaseURL)
	require.Len(t, w.queuedInbound("prov-1"), 1)
	assert.Equal(t, int64(7), w.queuedInbound("prov-1")[0].SyncAccountID)

	// 换回来：全量快照把完整的一版送回来，账号那把 key 没被动过。
	w.account, w.row.ServerUserID = mine, 7
	w.restart()
	require.NoError(t, w.poll())
	assert.Equal(t, "sk-new", mine.provider(t, "prov-1").APIKey)
	w.requireSynced("prov-1", "https://new", "sk-new")
	w.requireNoKeyAnywhere()
}

// ── 版本不一致、重建、重同步 ────────────────────────────────────────────────

func TestRetryHeld_GivenAVersionMismatch_ThenItStopsAndResumesLater(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	version := w.putProvider("prov-1", "https://new", "sk-new")
	w.putProvider("prov-2", "https://two", "sk-two")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.kc.failSet = false

	stopped := &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
		ServerVersion: "9.9.9", ClientVersion: syncwire.ContractVersion,
	}}
	w.account.onPull = func(c pullCall) error {
		if c.limit == 1 {
			return stopped
		}
		return nil
	}
	w.account.pulls = nil
	require.ErrorIs(t, errAsMismatch(w.poll()), errMismatchSeen)
	assert.Len(t, w.account.pulls, 2, "第一次就停，不接着问下一行")
	assert.Len(t, w.inbound.rows, 2)
	st, err := w.svc.loadCursor(w.ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, w.account.head, st.Cursor)
	w.edit("prov-1", "https://mine", "")
	assert.False(t, w.account.pushedProvider("prov-1"))

	w.account.onPull, w.account.pulls = nil, nil
	require.NoError(t, w.poll())
	assert.Contains(t, w.account.pulls, pullCall{version - 1, 1})
	w.requireSynced("prov-1", "https://new", "sk-new")
	w.requireSynced("prov-2", "https://two", "sk-two")
}

// 补取时 server 说不认识这段历史：与普通下行同一条出路，整份重建。
func TestRetryHeld_GivenTheHistoryChanged_ThenTheWholeHistoryIsRebuilt(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.kc.failSet = false
	w.account.onPull = func(c pullCall) error {
		if c.limit == 1 {
			w.account.onPull = nil
			return localsync.ErrCursorUnknown
		}
		return nil
	}
	require.NoError(t, w.poll())
	assert.Contains(t, w.account.pulls, pullCall{0, pullLimit})
	w.requireSynced("prov-1", "https://new", "sk-new")
}

// 重建做到一半被打断，期间用户改了那家供应商。接着做的那一轮先上行再拉快照，所以标记必须
// 一直在；它记的版本号属于旧历史，不能再拿去问新历史。
func TestRebase_GivenItIsInterruptedWithAHeldProvider_ThenTheEditDoesNotOverwriteTheAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		held bool
		key  string
	}{
		"held, edited":                  {true, ""},
		"held, edited with a new key":   {true, "sk-typed"},
		"not held, its key is gone too": {false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			if tc.held {
				w.putProvider("prov-1", "https://new", "sk-new")
				w.kc.failSet = true
				require.NoError(t, w.poll())
				w.kc.failSet = false
			} else {
				require.NoError(t, w.kc.Delete(keychain.LLMProviderAPIKeyAccount("prov-1")))
			}

			// 换到同一账号的另一套历史：版本序列从头开始，内容还在。
			rebuilt := newAccountServer()
			rebuilt.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
			rebuilt.put(syncwire.KindLLMProvider, "prov-1", providerJSON(t, "https://rebuilt", "sk-rebuilt"))
			w.account = rebuilt
			require.NoError(t, w.svc.saveCursor(w.ctx, cursorState{AccountID: 7, Cursor: 1000}))
			rebuilt.onPull = func(c pullCall) error {
				if c.cursor == 0 {
					return errors.New("offline")
				}
				return nil
			}
			w.restart()
			require.Error(t, w.poll())
			pending, err := w.svc.loadRebasePending(w.ctx)
			require.NoError(t, err)
			require.Equal(t, int64(7), pending)

			w.edit("prov-1", "https://mine", tc.key) // 这一轮也断在快照上
			assert.False(t, rebuilt.pushedProvider("prov-1"))

			rebuilt.onPull, rebuilt.pulls = nil, nil
			w.restart()
			require.NoError(t, w.poll())
			assert.False(t, rebuilt.pushedProvider("prov-1"))
			w.requireSynced("prov-1", "https://rebuilt", "sk-rebuilt")
			require.Len(t, w.lost.rows, 1)
			assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://mine")
			for _, call := range rebuilt.pulls {
				assert.NotEqual(t, 1, call.limit)
			}
			w.requireNoKeyAnywhere()
		})
	}
}

// 新历史里没有这家供应商：旧标记不能把它永远扣住。确认账号里没有之后照常当新建上行。
func TestRebase_GivenTheNewHistoryHasNoSuchProvider_ThenItIsUploadedAsNew(t *testing.T) {
	w := newProviderWorld(t)
	w.account.head = 500 // 旧历史的版本号比新历史的头还大：拿它去问，每一轮都会再重建一次
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failGet = true
	require.NoError(t, w.poll())
	w.kc.failGet = false

	rebuilt := newAccountServer()
	rebuilt.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
	w.account = rebuilt
	require.NoError(t, w.svc.saveCursor(w.ctx, cursorState{AccountID: 7, Cursor: 1000}))
	w.restart()
	require.NoError(t, w.poll())
	rebuilt.pulls = nil
	require.NoError(t, w.poll())
	assert.Equal(t, []pullCall{{1, pullLimit}, {0, pullLimit}}, rebuilt.pulls, "从头找一遍，没有就放行")

	assert.Equal(t, "https://old", rebuilt.provider(t, "prov-1").BaseURL)
	assert.Equal(t, "sk-old", rebuilt.provider(t, "prov-1").APIKey)
	assert.Empty(t, w.inbound.rows)
	assert.Empty(t, w.outbound.rows)
	assert.Empty(t, w.lost.rows)
}

// 新历史里没有它、本机这份又丢了 key：推上去的话，另一台还留着完整一份的设备会被它盖掉，
// 最后一把 key 也没了。扣着不推，也不反复从头找；别的设备推上来就落地，用户补上 key 就上行。
func TestRebase_GivenTheNewHistoryHasNoSuchProviderAndTheKeyIsLost_ThenItIsNotPublished(t *testing.T) {
	for name, finish := range map[string]func(*providerWorld){
		"another device uploads it": func(w *providerWorld) {
			w.putProvider("prov-1", "https://full", "sk-full")
			require.NoError(w.t, w.poll())
			w.requireSynced("prov-1", "https://full", "sk-full")
		},
		"the user enters a key": func(w *providerWorld) {
			w.edit("prov-1", "https://mine", "sk-typed")
			require.NoError(w.t, w.poll())
			assert.Equal(w.t, "sk-typed", w.account.provider(w.t, "prov-1").APIKey)
			assert.Empty(w.t, w.inbound.rows)
		},
		"the user deletes it": func(w *providerWorld) {
			w.remove("prov-1")
			require.NoError(w.t, w.poll())
			assert.Positive(w.t, w.account.rows[syncwire.KindLLMProvider+":prov-1"].DeletedAt)
			assert.Empty(w.t, w.inbound.rows)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			w.putProvider("prov-1", "https://new", "sk-new")
			w.kc.failSet = true
			require.NoError(t, w.poll())
			w.kc.failSet = false
			require.Empty(t, w.localKey("prov-1"))

			rebuilt := newAccountServer()
			rebuilt.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
			w.account = rebuilt
			require.NoError(t, w.svc.saveCursor(w.ctx, cursorState{AccountID: 7, Cursor: 1000}))
			w.restart()
			require.NoError(t, w.poll())
			require.NoError(t, w.poll())
			rebuilt.pulls = nil
			for range 5 {
				require.NoError(t, w.poll())
				w.edit("prov-1", "https://mine", "")
			}
			assert.Nil(t, rebuilt.rows[syncwire.KindLLMProvider+":prov-1"])
			for _, call := range rebuilt.pulls {
				assert.Equal(t, pullCall{rebuilt.head, pullLimit}, call, "不再去找")
			}

			finish(w)
			assert.Empty(t, w.outbound.rows)
			w.requireNoKeyAnywhere()
		})
	}
}

// 账号里早就删掉它、墓碑也回收了：标记撤掉，没上行的改动按 R6a 记下，不把它推回去。
func TestDropAbsent_GivenTheRowWasDeletedAndReclaimed_ThenTheEditIsRecordedNotUploaded(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failGet = true
	require.NoError(t, w.poll())
	w.edit("prov-1", "https://mine", "")
	delete(w.account.rows, syncwire.KindLLMProvider+":prov-1")

	w.kc.failGet = false
	require.NoError(t, w.poll())
	require.NoError(t, w.poll())

	assert.Nil(t, w.account.rows[syncwire.KindLLMProvider+":prov-1"])
	assert.Empty(t, w.inbound.rows)
	assert.Empty(t, w.outbound.rows)
	require.Len(t, w.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonRejected, w.lost.rows[0].Reason)
}

// 标记读不出来：不知道是哪一版，就从头找一遍，找到当前的一版落地。找不完要退让，不能每
// 30 秒把整个账号重下一遍；期间照样不上行。
func TestLookUpMoved_GivenAnUnreadableMarker_ThenTheRowIsLookedUpWithBackoff(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	for i := range 2 * pullLimit {
		w.account.put("project", fmt.Sprintf("p-%d", i), `{"name":"P","default_device_fingerprint":""}`)
	}
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.queuedInbound("prov-1")[0].PayloadJSON = `{"kind":`
	w.kc.failSet = false
	w.edit("prov-1", "https://mine", "sk-typed")
	assert.False(t, w.account.pushedProvider("prov-1"))

	lookups := func() (n int) {
		for _, call := range w.account.pulls {
			if call.cursor == 0 {
				n++
			}
		}
		return n
	}
	w.account.pulls = nil
	w.account.onPull = func(c pullCall) error {
		if c.cursor == int64(pullLimit+1) || c.cursor == int64(pullLimit) {
			return errors.New("server: sync pull rejected with code 500")
		}
		return nil
	}
	for range 100 {
		require.NoError(t, w.poll())
	}
	assert.LessOrEqual(t, lookups(), 8)
	assert.Positive(t, lookups())
	require.Len(t, w.queuedInbound("prov-1"), 1)

	w.account.onPull = nil
	for range maxBackoffTicks + 1 {
		require.NoError(t, w.poll())
	}
	w.requireSynced("prov-1", "https://new", "sk-new")
	w.account.pulls = nil
	require.NoError(t, w.poll())
	assert.Zero(t, lookups(), "落地之后不再找")
}

// 找到了、但那一版本身落不了地：标记跟到那一版，之后只补取它，不再每轮从头找。
func TestLookUpMoved_GivenTheFoundRowCannotLand_ThenItIsNotLookedUpAgain(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	version := w.account.put(syncwire.KindLLMProvider, "prov-1", `{"api_key":"sk-broken"}`)
	require.NoError(t, w.poll())
	w.queuedInbound("prov-1")[0].PayloadJSON = `{"kind":`
	require.NoError(t, w.poll())

	for range 5 {
		w.account.pulls = nil
		require.NoError(t, w.poll())
		assert.Equal(t, []pullCall{{version, pullLimit}, {version - 1, 1}}, w.account.pulls)
	}
	w.requireNoKeyAnywhere()
}

// 只有看见空页才算拉到头；没拉到头时，没有版本号也不等于账号没见过它。
func TestPullFrom_ReportsCaughtUpOnlyAfterAnEmptyPage(t *testing.T) {
	w := newProviderWorld(t)
	w.account.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
	caughtUp, err := w.svc.pull(w.ctx, 7)
	require.NoError(t, err)
	assert.True(t, caughtUp)

	w.svc.transport = &endlessTransport{accountServer: w.account}
	caughtUp, err = w.svc.pull(w.ctx, 7)
	require.NoError(t, err)
	assert.False(t, caughtUp)
}

func TestSyncOnce_GivenItHasNotCaughtUp_ThenAKeylessProviderIsNotUploaded(t *testing.T) {
	w := newProviderWorld(t)
	w.providers.store(llm_provider_entity.LLMProvider{
		ProviderKey: "prov-1", Name: "Imported", Status: consts.ACTIVE,
	}, "any", "[]", nil)
	w.svc.transport = &endlessTransport{accountServer: w.account}

	require.NoError(t, w.poll())

	assert.False(t, w.account.pushedProvider("prov-1"))
	require.Len(t, w.outbound.rows, 1)
}

// endlessTransport 永远还有下一页。
type endlessTransport struct{ *accountServer }

func (e *endlessTransport) SyncPull(_ context.Context, cursor int64, _ int) (*syncwire.PullPage, error) {
	return &syncwire.PullPage{
		Items: []syncwire.PullItem{{
			Kind: "unknown", SyncID: "x", Version: cursor + 1, Payload: json.RawMessage(`{}`),
		}},
		NextCursor: cursor + 1, HasMore: true,
	}, nil
}

// R6a 的重同步：快照盖掉本机之前已经记过那次改动，重新判去留时不再记一遍；盖到一半失败的
// 那一行不能接着上行。
func TestPushBatch_GivenAResyncLandsTheProvider_ThenTheEditIsRecordedOnce(t *testing.T) {
	for _, failSet := range []bool{false, true} {
		t.Run(fmt.Sprintf("saving the key fails=%v", failSet), func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			w.offline(func() { w.edit("prov-1", "https://mine", "") })
			w.putProvider("prov-1", "https://new", "sk-new")
			w.kc.failSet = failSet
			attempts := 0
			w.account.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
				attempts++
				if attempts > 1 {
					t.Error("重同步之后没有该上行的了")
				}
				return nil, localsync.ErrResyncRequired
			}

			require.NoError(t, w.poll())
			w.account.results = nil
			w.kc.failSet = false
			require.NoError(t, w.poll())

			assert.Equal(t, "sk-new", w.account.provider(t, "prov-1").APIKey)
			w.requireSynced("prov-1", "https://new", "sk-new")
			require.Len(t, w.lost.rows, 1)
			assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://mine")
			w.requireNoKeyAnywhere()
		})
	}
}

// ── 恢复一条「没能同步的改动」 ───────────────────────────────────────────────

// lostProvider 留一条供应商的记录，返回它的 ID。
func (w *providerWorld) lostProvider(syncID, baseURL string) int64 {
	w.t.Helper()
	require.NoError(w.t, w.svc.recordLostChange(w.ctx, 7, &syncqueue_entity.LostChange{
		EntityType: syncwire.KindLLMProvider, EntitySyncID: syncID,
		Reason: syncqueue_entity.ReasonOverwritten, PayloadJSON: providerJSON(w.t, baseURL, "sk-recorded"),
	}))
	return w.lost.rows[len(w.lost.rows)-1].ID
}

func TestRestoreLostChange_GivenAProvider_ThenItIsUploadedWithItsCurrentKey(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	outcome, err := w.svc.RestoreLostChange(w.ctx, w.lostProvider("prov-1", "https://restored"))
	require.NoError(t, err)
	assert.True(t, outcome.Restored)
	assert.Equal(t, "https://restored", w.account.provider(t, "prov-1").BaseURL)
	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	assert.Empty(t, w.inbound.rows)
	assert.Empty(t, w.lost.rows)
	w.requireNoKeyAnywhere()
}

// 恢复写到一半失败或停下，本机那把 key 就没了：账号的不能跟着没，本机随后回到账号那一版，
// 记录还在，可以再恢复一次。
func TestRestoreLostChange_GivenItStopsHalfway_ThenTheAccountVersionComesBack(t *testing.T) {
	for _, window := range []string{"key save fails", "after-delete", "after-commit"} {
		t.Run(window, func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://one", "sk-one")
			id := w.lostProvider("prov-1", "https://restored")
			if window == "key save fails" {
				w.kc.failSet = true
				_, err := w.svc.RestoreLostChange(w.ctx, id)
				require.ErrorIs(t, err, errLocked)
				w.kc.failSet = false
			} else {
				w.providers.crashAt = window
				w.crashDuring(func() { _, _ = w.svc.RestoreLostChange(w.ctx, id) })
			}
			require.Empty(t, w.localKey("prov-1"))

			_, err := w.svc.RestoreLostChange(w.ctx, id)
			require.ErrorIs(t, err, ErrAccountVersionPending, "手上没有 key，不能再恢复")
			w.edit("prov-1", "https://mine", "sk-typed")
			assert.False(t, w.account.pushedProvider("prov-1"))

			require.NoError(t, w.poll())
			assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
			w.requireSynced("prov-1", "https://one", "sk-one")

			outcome, err := w.svc.RestoreLostChange(w.ctx, id)
			require.NoError(t, err)
			assert.True(t, outcome.Restored)
			assert.Equal(t, "https://restored", w.account.provider(t, "prov-1").BaseURL)
			assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
			w.requireNoKeyAnywhere()
		})
	}
}

// 重建做到一半时，本机每一行的版本号都清零了，账号里却有它：恢复同样要先留标记。
func TestRestoreLostChange_GivenAnInterruptedRebase_ThenAFailureIsStillHeld(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	id := w.lostProvider("prov-1", "https://restored")
	require.NoError(t, w.svc.beginRebase(w.ctx, 7))
	require.Zero(t, w.version("prov-1"))

	w.kc.failSet = true
	_, err := w.svc.RestoreLostChange(w.ctx, id)
	require.ErrorIs(t, err, errLocked)
	w.kc.failSet = false
	w.edit("prov-1", "https://mine", "sk-typed")
	require.NoError(t, w.poll())

	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	w.requireSynced("prov-1", "https://one", "sk-one")
}

// 恢复与后台同步不能交错：写入中间有一刻本机没有 key，同步正好在那时上行就会清掉账号的。
func TestRestoreLostChange_GivenAProvider_ThenItHoldsTheSyncLockWhileWriting(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	id := w.lostProvider("prov-1", "https://restored")
	checked := false
	w.svc.adapters[syncwire.KindLLMProvider] = &lockProbe{check: func() {
		if !checked {
			checked = true
			free := w.svc.syncing.TryLock()
			if free {
				w.svc.syncing.Unlock()
			}
			assert.False(t, free)
			assert.Len(t, w.queuedInbound("prov-1"), 1, "标记先于写入")
		}
	}}
	_, err := w.svc.RestoreLostChange(w.ctx, id)
	require.NoError(t, err)
	assert.True(t, checked)
}

type lockProbe struct {
	llmProviderAdapter
	check func()
}

func (p *lockProbe) apply(ctx context.Context, in *inbound, resolved map[string]int64) error {
	p.check()
	return p.llmProviderAdapter.apply(ctx, in, resolved)
}

// 按一条记录新建：新的标识账号没见过，不留标记。
func TestRecreateFromLostChange_GivenAProvider_ThenTheCopyIsUploadedWithTheKey(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://one", "sk-one")
	require.NoError(t, w.svc.RecreateFromLostChange(w.ctx, w.lostProvider("prov-1", "https://restored")))
	require.NoError(t, w.poll())

	var copies []string
	for syncID := range w.providers.rows {
		if syncID != "prov-1" {
			copies = append(copies, syncID)
		}
	}
	require.Len(t, copies, 1)
	assert.Equal(t, "sk-one", w.account.provider(t, copies[0]).APIKey)
	assert.Empty(t, w.inbound.rows)
	w.requireNoKeyAnywhere()
}

// 冲突、被拒（含目标已删除）：留存记录与界面看到的那一份都没有 key。
func TestApplyPushResult_GivenConflictOrRejection_ThenNothingCarriesAKey(t *testing.T) {
	for name, prepare := range map[string]func(*providerWorld){
		"conflict": func(w *providerWorld) { w.putProvider("prov-1", "https://new", "sk-new") },
		"deleted":  func(w *providerWorld) { w.account.tombstone(syncwire.KindLLMProvider, "prov-1") },
		"rejected": func(w *providerWorld) {
			w.account.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
				return []syncwire.PushResult{{
					SyncID: items[0].SyncID, Kind: items[0].Kind,
					Status: syncwire.PushStatusRejected, Reason: syncwire.PushRejectReasonPayload,
				}}, nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://one", "sk-one")
			prepare(w)
			w.edit("prov-1", "https://mine", "sk-mine")

			require.Len(t, w.lost.rows, 1)
			w.requireNoKeyAnywhere()
			views, err := w.svc.ListLostChanges(w.ctx)
			require.NoError(t, err)
			require.Len(t, views, 1)
			assert.NotContains(t, views[0].PayloadJSON, "api_key")
		})
	}
}
