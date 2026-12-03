package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 供应商的 key 只住钥匙串。落不了地的那一版因此不能把正文存进暂缓队列（SQLite 明文，
// 最长 30 天）；可只把 key 抹掉又会让它日后以一份丢了 key 的副本落地。所以队列里只留
// 「账号的这一版还没落地」这件事，正文到时候重新取。

func TestPull_GivenProviderCannotBeSaved_ThenNothingWrittenToSQLiteCarriesItsKey(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-1", "https://one", "sk-one")
	w.kc.failSet = true

	require.NoError(t, w.poll())
	require.NotEmpty(t, w.persisted)
	w.requireNoKeyAnywhere()

	w.putProvider("prov-1", "https://two", "sk-two") // 换成更新的一版，再失败一次
	require.NoError(t, w.poll())
	require.Len(t, w.queuedInbound("prov-1"), 1)
	w.requireNoKeyAnywhere()
}

// 没有任何人编辑过：一个只落地了一半的新供应商，行上既没有归属也没有版本，下一轮会被
// 当成「本机新建」认领上行——带着空 key，后到者胜，账号里那把 key 从此没了。
func TestSyncOnce_GivenNewProviderHalfLanded_ThenItIsNotClaimedAndPushedWithoutItsKey(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-1", "https://one", "sk-one")
	w.kc.failSet = true

	require.NoError(t, w.poll())
	require.NoError(t, w.poll())

	assert.Equal(t, "sk-one", w.account.provider(t, "prov-1").APIKey)
	assert.False(t, w.account.pushedProvider("prov-1"))
}

func TestSyncOnce_GivenKeySaveFailed_ThenALocalEditDoesNotOverwriteTheAccount(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	require.Empty(t, w.localKey("prov-1"), "旧 key 已删、新 key 没存上")

	w.edit("prov-1", "https://mine", "")

	assert.False(t, w.account.pushedProvider("prov-1"))
	assert.Equal(t, "sk-new", w.account.provider(t, "prov-1").APIKey)
	assert.Equal(t, "https://new", w.account.provider(t, "prov-1").BaseURL)
}

// 应用停在落地的任何一步：没有失败可记，游标也没动。重启后先上行、后下行，中间的本地
// 编辑（哪怕用户重新输入了 key）都不能盖掉账号那一版。
func TestSyncOnce_GivenAppStoppedWhileLandingAProvider_ThenALocalEditDoesNotOverwriteTheAccount(t *testing.T) {
	for _, window := range []string{"after-delete", "after-commit", "after-set"} {
		for name, newKey := range map[string]string{"edit": "", "edit with a new key": "sk-typed"} {
			t.Run(window+"/"+name, func(t *testing.T) {
				w := newProviderWorld(t)
				w.seedProvider("prov-1", "https://old", "sk-old")
				w.putProvider("prov-1", "https://new", "sk-new")
				w.providers.crashAt = window
				w.crashDuring(func() { _ = w.poll() })

				w.edit("prov-1", "https://mine", newKey)
				require.NoError(t, w.poll())

				assert.False(t, w.account.pushedProvider("prov-1"))
				assert.Equal(t, "sk-new", w.account.provider(t, "prov-1").APIKey)
				w.requireSynced("prov-1", "https://new", "sk-new")
				w.requireNoKeyAnywhere()
			})
		}
	}
}

// ── 带密钥的 kind 只有一处定义 ───────────────────────────────────────────────

// 守卫放行 api_key 的 kind 就是带密钥的 kind：以后多放行一个，这里先红，它才不会带着正文
// 进暂缓队列。
func TestCarriesKey_MatchesTheKindsTheGuardLetsCarryAnAPIKey(t *testing.T) {
	for _, kind := range syncKinds {
		err := syncwire.GuardPayload(kind, []byte(`{"api_key":""}`))
		assert.Equal(t, !errors.Is(err, syncwire.ErrPayloadCredential), carriesKey(kind), kind)
	}
}

// 每一个 kind、每一种写法：写进暂缓队列的文本都没有 api_key。别的 kind 的正文照存，
// 引用到了之后要靠它重放。
func TestEnqueueInbound_GivenAnyKind_ThenTheStoredRowCarriesNoAPIKey(t *testing.T) {
	for _, kind := range syncKinds {
		for _, field := range []string{"api_key", "apiKey", "API-KEY", `api_key`} {
			w := newProviderWorld(t)
			require.NoError(t, w.svc.enqueueInbound(w.ctx, 7, &inbound{
				Kind: kind, SyncID: "x", Version: 3, DeletedAt: 9,
				Payload: json.RawMessage(`{"name":"Kept","` + field + `":"sk-top","nested":[{"` + field + `":"sk-deep"}]}`),
			}))
			w.requireNoKeyAnywhere()
			require.Len(t, w.inbound.rows, 1)
			assert.Equal(t, !carriesKey(kind), strings.Contains(w.inbound.rows[0].PayloadJSON, "Kept"), kind)
		}
	}
}

// 标记的确切样子：认得出是哪一行的哪一版，没有正文。
func TestPull_GivenProviderCannotBeSaved_ThenTheQueueRowIsOnlyAMarker(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-1", "https://one", "sk-one")
	w.kc.failSet = true
	require.NoError(t, w.poll())

	rows := w.queuedInbound("prov-1")
	require.Len(t, rows, 1)
	assert.Equal(t, `{"kind":"llm_provider","sync_id":"prov-1","version":1,"updated_at":1,`+
		`"origin_fingerprint":"fp-other","deleted_at":0}`, rows[0].PayloadJSON)
}

func TestWithoutProviderKey(t *testing.T) {
	for name, tc := range map[string]struct{ kind, in, want string }{
		"top level":        {syncwire.KindLLMProvider, `{"api_key":"sk-1","name":"A"}`, `{"name":"A"}`},
		"other spellings":  {syncwire.KindLLMProvider, `{"API_KEY":"sk-1","apiKey":"sk-2","api-key":"sk-3","name":"A"}`, `{"name":"A"}`},
		"duplicate field":  {syncwire.KindLLMProvider, `{"api_key":"sk-1","api_key":"sk-2","name":"A"}`, `{"name":"A"}`},
		"nested":           {syncwire.KindLLMProvider, `{"models":[{"api_key":"sk-1","n":12345678901234567890}]}`, `{"models":[{"n":12345678901234567890}]}`},
		"nothing to strip": {syncwire.KindLLMProvider, `{ "name": "A" }`, `{ "name": "A" }`},
		"broken":           {syncwire.KindLLMProvider, `{"api_key":"sk-1"`, ""},
		"second value":     {syncwire.KindLLMProvider, `{"name":"A"} {"api_key":"sk-1"}`, ""},
		"not an object":    {syncwire.KindLLMProvider, `"sk-1"`, ""},
		"another kind":     {syncwire.KindProject, `{"name":"A","nested":{"api_key":"sk-1"}}`, `{"name":"A","nested":{}}`},
		"another, broken":  {syncwire.KindProject, `{"name":`, `{"name":`},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, tc.want, withoutProviderKey(tc.kind, tc.in)) })
	}
}

// 30 天回收时信封解不开：那一段原文会被当成正文记下来，里面的 key 也要去掉。
func TestGCDeferred_GivenAnUndecodableEnvelope_ThenTheLostChangeCarriesNoAPIKey(t *testing.T) {
	w := newProviderWorld(t)
	require.NoError(t, w.inbound.Create(w.ctx, &syncqueue_entity.InboundQueueItem{
		SyncAccountID: 7, EntityType: syncwire.KindProject, EntitySyncID: "p-1",
		PayloadJSON: `{"kind":1,"payload":{"name":"Kept","api_key":"sk-one"}}`,
		ReceivedAt:  w.nowMs - TombstoneWindow.Milliseconds(),
	}))

	require.NoError(t, w.svc.gcDeferred(w.ctx, 7))

	require.Len(t, w.lost.rows, 1)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "Kept")
	w.requireNoKeyAnywhere()
}

// 解码失败的文本会带出载荷片段：换成固定的一句，日志与错误里都没有。
func TestPull_GivenAnUnreadableProviderPayload_ThenLogsAndErrorsCarryNoneOfIt(t *testing.T) {
	for name, payload := range map[string]string{
		"wrong type":     `{"api_key":"sk-one","reach":{"mode":"any"},"models":[{"context_window":31.4159}]}`,
		"missing fields": `{"api_key":"sk-one"}`,
		"not an object":  `"sk-one 31.4159"`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newProviderWorld(t)
			w.account.put(syncwire.KindLLMProvider, "prov-1", payload)
			require.NoError(t, w.poll())

			require.Len(t, w.queuedInbound("prov-1"), 1)
			w.requireNoKeyAnywhere()
			for _, entry := range w.logs.All() {
				assert.NotContains(t, fmt.Sprint(entry.ContextMap()), "31.4159")
			}
		})
	}
}

// ── 没落地的供应商：重新取完整的一版 ─────────────────────────────────────────

func TestRetryHeld_GivenTheKeyStoreRecovers_ThenTheFullCurrentVersionLands(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://old", "sk-old")
			version := w.putProvider("prov-1", "https://new", "sk-new")
			for i := range 5 {
				w.account.put("project", fmt.Sprintf("p-%d", i), `{"name":"P","default_device_fingerprint":""}`)
			}
			w.kc.failSet = true
			require.NoError(t, w.poll())
			assert.Len(t, w.adapter.applied, 5, "同一页别的行照常落地")
			assert.Empty(t, w.localKey("prov-1"), "旧 key 不会配上新设置")

			w.kc.failSet = false
			if restart {
				w.restart()
			}
			w.account.pulls, w.emitted = nil, nil
			require.NoError(t, w.poll())

			w.requireSynced("prov-1", "https://new", "sk-new")
			assert.Equal(t, []pullCall{{w.account.head, pullLimit}, {version - 1, 1}}, w.account.pulls,
				"只补取这一行，不重下账号；补取排在拉到头之后")
			assert.Equal(t, [][]string{{syncwire.KindLLMProvider}}, w.emitted, "界面要知道它落地了")
			w.requireNoKeyAnywhere()
		})
	}
}

func TestRetryHeld_GivenTwoProvidersFailed_ThenOneRecoversWithoutTheOther(t *testing.T) {
	w := newProviderWorld(t)
	w.putProvider("prov-bad", "https://bad", "sk-bad")
	w.account.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
	w.putProvider("prov-good", "https://good", "sk-good")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	require.Len(t, w.inbound.rows, 2)

	w.kc.failSet, w.kc.failSetFor = false, "prov-bad"
	require.NoError(t, w.poll())

	w.requireSynced("prov-good", "https://good", "sk-good")
	assert.Len(t, w.queuedInbound("prov-bad"), 1)
	assert.Empty(t, w.localKey("prov-bad"))
	assert.Equal(t, "sk-bad", w.account.provider(t, "prov-bad").APIKey)
}

// 一行取不到（例如 server 解不开它）不影响另一行，也不算这一轮同步失败。
func TestRetryHeld_GivenFetchingOneRowFails_ThenTheOtherStillLands(t *testing.T) {
	w := newProviderWorld(t)
	bad := w.putProvider("prov-bad", "https://bad", "sk-bad")
	w.putProvider("prov-good", "https://good", "sk-good")
	w.kc.failSet = true
	require.NoError(t, w.poll())

	w.kc.failSet = false
	w.account.onPull = func(c pullCall) error {
		if c == (pullCall{bad - 1, 1}) {
			return errors.New("server: sync pull rejected with code 500")
		}
		return nil
	}
	require.NoError(t, w.poll())

	w.requireSynced("prov-good", "https://good", "sk-good")
	assert.Len(t, w.queuedInbound("prov-bad"), 1)
}

func TestRetryHeld_GivenANewerVersionArrives_ThenOnlyThatOneLands(t *testing.T) {
	for _, stillFailing := range []bool{false, true} {
		t.Run(fmt.Sprintf("the newer one fails too=%v", stillFailing), func(t *testing.T) {
			w := newProviderWorld(t)
			w.seedProvider("prov-1", "https://v1", "sk-v1")
			w.putProvider("prov-1", "https://v2", "sk-v2")
			w.kc.failSet = true
			require.NoError(t, w.poll())

			w.putProvider("prov-1", "https://v3", "sk-v3")
			w.kc.failSet = stillFailing
			require.NoError(t, w.poll())
			w.kc.failSet = false
			require.NoError(t, w.poll())

			w.requireSynced("prov-1", "https://v3", "sk-v3")
		})
	}
}

func TestRetryHeld_GivenTheRowMovedWhileItWasFetched_ThenTheNewerOneLands(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://v1", "sk-v1")
	version := w.putProvider("prov-1", "https://v2", "sk-v2")
	w.account.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
	w.kc.failSet = true
	require.NoError(t, w.poll())

	w.kc.failSet = false
	w.account.onPull = func(c pullCall) error {
		if c == (pullCall{version - 1, 1}) { // 拉完之后、补取之前，另一台设备又改了它
			w.account.onPull = nil
			w.putProvider("prov-1", "https://v3", "sk-v3")
		}
		return nil
	}
	require.NoError(t, w.poll())
	require.NoError(t, w.poll())

	w.requireSynced("prov-1", "https://v3", "sk-v3")
	assert.Len(t, w.adapter.applied, 1, "排在它后面的那一行不会被当成它再落一次")
}

func TestPull_GivenADeletionArrivesForAHeldProvider_ThenItIsDeletedAndNeverComesBack(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://v1", "sk-v1")
	w.putProvider("prov-1", "https://v2", "sk-v2")
	w.kc.failSet = true
	require.NoError(t, w.poll())
	w.edit("prov-1", "https://mine", "")

	w.account.tombstone(syncwire.KindLLMProvider, "prov-1")
	w.kc.failSet = false
	require.NoError(t, w.poll())
	require.NoError(t, w.poll())

	assert.Equal(t, consts.DELETE, w.providers.rows["prov-1"].Status)
	assert.Empty(t, w.queuedInbound("prov-1"))
	assert.Empty(t, w.outbound.rows)
	assert.False(t, w.account.pushedProvider("prov-1"))
	require.Len(t, w.lost.rows, 1, "没上行的改动留在列表里")
	assert.Equal(t, syncqueue_entity.ReasonRejected, w.lost.rows[0].Reason)
	assert.Contains(t, w.lost.rows[0].PayloadJSON, "https://mine")
	w.requireNoKeyAnywhere()
}

// 删除本身落不了地（删供应商也要读钥匙串）：它不需要正文，留在队列里重试，重试失败也不能
// 丢，过了 30 天也不回收。
func TestReplayDeferred_GivenAProviderDeletionCannotLand_ThenItIsKeptUntilItDoes(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://v1", "sk-v1")
	w.account.tombstone(syncwire.KindLLMProvider, "prov-1") // 墓碑带着最后一版正文，含 key
	w.kc.failGet = true
	for range 3 {
		require.NoError(t, w.poll())
		require.Len(t, w.queuedInbound("prov-1"), 1)
	}
	w.nowMs += 2 * TombstoneWindow.Milliseconds()
	require.NoError(t, w.poll())
	require.Equal(t, consts.ACTIVE, w.providers.rows["prov-1"].Status)
	w.requireNoKeyAnywhere()

	w.kc.failGet = false
	w.restart()
	require.NoError(t, w.poll())
	assert.Equal(t, consts.DELETE, w.providers.rows["prov-1"].Status)
	assert.Empty(t, w.inbound.rows)
	assert.Empty(t, w.lost.rows)
}

// 别的 kind 同理：重放里的删除失败一次，不能连同这条删除一起丢。
func TestReplayDeferred_GivenADeletionFailsAgain_ThenItStaysQueued(t *testing.T) {
	w := newProviderWorld(t)
	w.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 7, SyncVersion: 1}
	failing := &failingRemove{fakeAdapter: w.adapter, err: errors.New("database is locked")}
	w.svc.adapters["project"] = failing
	seedDeferred(t, w.harness, &inbound{Kind: "project", SyncID: "p-1", Version: 2, DeletedAt: 1700}, w.nowMs)

	require.NoError(t, w.poll())
	require.Len(t, w.inbound.rows, 1)

	failing.err = nil
	require.NoError(t, w.poll())
	assert.Equal(t, []string{"p-1"}, w.adapter.removed)
	assert.Empty(t, w.inbound.rows)
}

type failingRemove struct {
	*fakeAdapter
	err error
}

func (f *failingRemove) remove(ctx context.Context, in *inbound) error {
	if f.err != nil {
		return f.err
	}
	return f.fakeAdapter.remove(ctx, in)
}

// ── 请求次数、30 天、别的行 ─────────────────────────────────────────────────

func TestRetryHeld_GivenTheKeyStoreStaysUnavailable_ThenNoRequestStorm(t *testing.T) {
	for name, tc := range map[string]struct {
		breakIt func(*flakyKeychain)
		fetches int
	}{
		"cannot be read: nothing to fetch":                   {func(k *flakyKeychain) { k.failGet = true }, 0},
		"cannot be written: one row each, once per the poll": {func(k *flakyKeychain) { k.failSet = true }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			w := newProviderWorld(t)
			first := w.putProvider("prov-1", "https://one", "sk-one")
			second := w.putProvider("prov-2", "https://two", "sk-two")
			tc.breakIt(w.kc)
			require.NoError(t, w.poll())

			for round := range 50 {
				if round == 25 {
					w.nowMs += 2 * TombstoneWindow.Milliseconds() // 过了 30 天照样留着
				}
				w.account.put("project", fmt.Sprintf("p-%d", round), `{"name":"P","default_device_fingerprint":""}`)
				w.account.pulls = nil
				require.NoError(t, w.poll(), "同步本身不算失败，不会被退让拖慢")
				require.Len(t, w.adapter.applied, round+1, "别的行照常落地")

				want := []pullCall{{w.account.head - 1, pullLimit}, {w.account.head, pullLimit}}
				if tc.fetches > 0 {
					want = append(want, pullCall{first - 1, 1}, pullCall{second - 1, 1})
				}
				require.Equal(t, want, w.account.pulls)
			}
			assert.Len(t, w.inbound.rows, 2)
			assert.Empty(t, w.lost.rows, "账号那份完好，没有要记下的东西")

			w.kc.failGet, w.kc.failSet = false, false
			require.NoError(t, w.poll())
			w.requireSynced("prov-1", "https://one", "sk-one")
			w.requireSynced("prov-2", "https://two", "sk-two")
		})
	}
}

// 本地编辑与账号通道的信号各跑一轮同步，但不补取：否则每次编辑、每条信号都是一串请求。
func TestRetryHeld_GivenEditsAndSignals_ThenOnlyThePollFetches(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://one", "sk-one")
	w.kc.failSet = true
	require.NoError(t, w.poll())

	w.account.pulls = nil
	for range 10 {
		w.svc.syncOnceForSignal(w.ctx, "signal")
		w.edit("prov-1", "https://mine", "")
	}
	for _, call := range w.account.pulls {
		assert.Equal(t, pullLimit, call.limit)
	}
	require.NoError(t, w.poll())
	assert.Equal(t, 1, w.account.pulls[len(w.account.pulls)-1].limit)
}

// 本机从没落地过的行被删：压在队列里等引用的旧副本一起作废，引用到了也不会建出来。
func TestPull_GivenADeletionOfARowThatNeverLanded_ThenItsDeferredCopyIsDropped(t *testing.T) {
	w := newProviderWorld(t)
	w.adapter.needRef = ref{Kind: "department", SyncID: "dep-1"}
	w.account.put("project", "p-1", `{"name":"P","default_device_fingerprint":""}`)
	require.NoError(t, w.poll())
	require.Len(t, w.inbound.rows, 1)

	w.account.tombstone("project", "p-1")
	w.state.ids["department:dep-1"] = 3
	require.NoError(t, w.poll())
	assert.Empty(t, w.adapter.applied)
	assert.Empty(t, w.inbound.rows)
}

// 写不进库（还没碰钥匙串）也是同一条路；本机那份旧设置和旧 key 原样还在，但不能上行。
func TestSyncOnce_GivenTheDatabaseWriteFailed_ThenTheOldCopyIsNotUploaded(t *testing.T) {
	w := newProviderWorld(t)
	w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	w.providers.upsertErr = errors.New("database is locked")
	require.NoError(t, w.poll())
	w.edit("prov-1", "https://mine", "")
	assert.Equal(t, "sk-old", w.localKey("prov-1"))

	assert.Equal(t, "sk-new", w.account.provider(t, "prov-1").APIKey)
	w.providers.upsertErr = nil
	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://new", "sk-new")
}

// 标记写不下去就什么都不动：本机仍是完整的旧版，游标停在这一页之前。
func TestPull_GivenTheMarkerCannotBeWritten_ThenNothingIsTouched(t *testing.T) {
	w := newProviderWorld(t)
	version := w.seedProvider("prov-1", "https://old", "sk-old")
	w.putProvider("prov-1", "https://new", "sk-new")
	upserts := w.providers.upserts
	w.queueErr = errors.New("database is locked")
	require.Error(t, w.poll())

	assert.Equal(t, upserts, w.providers.upserts)
	assert.Equal(t, "https://old", w.providers.rows["prov-1"].BaseURL)
	assert.Equal(t, "sk-old", w.localKey("prov-1"))
	st, err := w.svc.loadCursor(w.ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, version, st.Cursor)

	w.queueErr = nil
	require.NoError(t, w.poll())
	w.requireSynced("prov-1", "https://new", "sk-new")
}

// 等引用的别的 kind 照旧：正文原样存着，引用到了从队列重放，等不到就按 30 天回收。
func TestDefer_GivenAnotherKindWaitsForAReference_ThenItsBodyIsStoredAndReplayed(t *testing.T) {
	w := newProviderWorld(t)
	w.adapter.needRef = ref{Kind: "department", SyncID: "dep-1"}
	w.account.put("project", "p-1", `{"name":"<A> & B","default_device_fingerprint":""}`)
	require.NoError(t, w.poll())
	require.Len(t, w.inbound.rows, 1)
	want, err := json.Marshal(inboundOf(*w.account.rows["project:p-1"]))
	require.NoError(t, err)
	assert.Equal(t, string(want), w.inbound.rows[0].PayloadJSON)

	w.state.ids["department:dep-1"] = 3
	w.account.pulls = nil
	require.NoError(t, w.poll())
	assert.Equal(t, []string{"p-1@<A> & B"}, w.adapter.applied)
	assert.Empty(t, w.inbound.rows)
	assert.Len(t, w.account.pulls, 1, "不重新取")
}
