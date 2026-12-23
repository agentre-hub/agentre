package sync_svc

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 上行项：载荷是用户的写法与美元数，留空的缓存格不出现；自然键在 scope 列、按整理后的名字算。
func TestModelPriceAdapter_LoadCarriesTheNaturalKeyInTheScopeColumn(t *testing.T) {
	d := newPriceDevice(t, newPriceAccount())
	d.set("", "openai/GPT-6-astra", 1.25)
	free := usagekit.Rate(0)
	d.prices.rows[0].CacheReadRate = &free

	out, err := modelPriceAdapter{}.load(d.ctx, d.prices.rows[0].SyncID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"provider_key":"","name":"openai/GPT-6-astra","input":1.25,"output":2.5,"cache_read":0}`, string(out.Payload))
	assert.Equal(t, syncwire.ModelPriceKey("", "gpt-6-astra"), out.ScopeSyncID)
	assert.Empty(t, out.AgentredFingerprint)

	out, err = modelPriceAdapter{}.load(d.ctx, "gone")
	require.NoError(t, err)
	assert.Nil(t, out)
}

// 新增、修改、恢复官方价都到达另一台设备；恢复之后再自定义同一个模型是新的同步标识，因此不会
// 被那条墓碑挡住。
func TestModelPriceSync_GivenTwoDevices_ThenEditsClearsAndRecreationsPropagate(t *testing.T) {
	account := newPriceAccount()
	a, b := newPriceDevice(t, account).login(), newPriceDevice(t, account).login()
	a.poll()
	b.poll()

	a.set("relay", "claude-opus*", 4)
	b.poll()
	assert.Equal(t, []string{"relay|claude-opus*=4"}, b.list(), "本机没有这家供应商也照样落地")
	assert.Equal(t, [][]string{{syncwire.KindModelPrice}}, b.emitted)

	b.set("relay", "claude-opus*", 5)
	a.poll()
	assert.Equal(t, []string{"relay|claude-opus*=5"}, a.list())
	a.set("relay", "claude-opus*", 6)
	b.poll()
	assert.Equal(t, []string{"relay|claude-opus*=6"}, b.list())

	b.clear("relay", "claude-opus*")
	a.poll()
	assert.Empty(t, a.list())
	assert.Empty(t, account.prices(t))

	a.set("relay", "claude-opus*", 7)
	b.poll()
	assert.Equal(t, []string{"relay|claude-opus*=7"}, b.list())
	assert.Equal(t, []string{"relay|claude-opus*=7"}, account.prices(t))
	assert.Empty(t, a.lost.rows)
	assert.Empty(t, b.lost.rows)
}

// 两台设备各自为同一家供应商的同一个模型建了一条（写法还不同）：后推上来的为准，两台与账号
// 都只剩这一条。
func TestModelPriceSync_GivenBothDevicesCreateTheSamePrice_ThenTheLaterOneWinsEverywhere(t *testing.T) {
	account := newPriceAccount()
	a, b := newPriceDevice(t, account).login(), newPriceDevice(t, account).login()
	a.poll()
	b.poll()

	a.set("relay", "glm-5.4", 1)
	b.set("relay", "GLM-5.4", 2) // b 还没拉到 a 那一条
	b.set("", "glm-5.4", 9)      // 未绑定供应商是另一个供应商
	a.poll()
	b.poll()

	want := []string{"relay|GLM-5.4=2", "|glm-5.4=9"}
	assert.ElementsMatch(t, want, account.prices(t))
	assert.ElementsMatch(t, want, a.list())
	assert.ElementsMatch(t, want, b.list())

	a.set("relay", "glm-5.4", 3)
	b.poll()
	assert.Contains(t, b.list(), "relay|glm-5.4=3", "合并之后两台改的是同一条")
	assert.Len(t, account.prices(t), 2)
}

// 首次登录：账号已有的那条以账号为准，本机那条不推上去；账号没有的并入账号。
func TestModelPriceSync_GivenPricesSetBeforeLogin_ThenTheAccountsWinAndTheRestJoin(t *testing.T) {
	account := newPriceAccount()
	account.putPrice("mp-account", "relay", "glm-5.4", 8)
	d := newPriceDevice(t, account)
	d.set("relay", "GLM-5.4", 1)
	d.set("", "gpt-6*", 2)

	d.login().poll()

	want := []string{"relay|glm-5.4=8", "|gpt-6*=2"}
	assert.ElementsMatch(t, want, d.list())
	assert.ElementsMatch(t, want, account.prices(t))
	require.Len(t, account.pushed, 1, "只推了账号没有的那一条")
	assert.Equal(t, syncwire.ModelPriceKey("", "gpt-6*"), account.pushed[0][0].ScopeSyncID)

	d.set("relay", "glm-5.4", 9)
	assert.Contains(t, account.prices(t), "relay|glm-5.4=9", "登录之后的修改照常以最后一次为准")
	assert.Empty(t, d.lost.rows)
	pushes := len(account.pushed)
	d.poll()
	assert.Len(t, account.pushed, pushes, "认领只做一次")
}

// 账号还没拉全就推，等于没比对：第一次下行断掉时本机那条留着不推，拉全之后才定。
func TestModelPriceSync_GivenTheFirstPullIsInterrupted_ThenNothingIsPushedUntilItCompletes(t *testing.T) {
	account := newPriceAccount()
	account.putPrice("mp-account", "relay", "glm-5.4", 8)
	d := newPriceDevice(t, account)
	d.set("relay", "glm-5.4", 1)
	d.login().use()
	account.onPull = func(pullCall) error { return errors.New("offline") }
	require.Error(t, d.svc.SyncOnce(d.ctx))
	assert.Empty(t, account.pushed)
	assert.Equal(t, []string{"relay|glm-5.4=1"}, d.list())

	account.onPull = nil
	d.poll()
	assert.Equal(t, []string{"relay|glm-5.4=8"}, d.list())
	assert.Empty(t, account.pushed)
}

// 别的类型照旧：登录前的项目在下行之前就推上去。
func TestModelPriceSync_GivenOtherKindsBeforeLogin_ThenTheyStillPushBeforeThePull(t *testing.T) {
	account := newPriceAccount()
	d := newPriceDevice(t, account)
	d.adapter.rows["p-1"] = "Atlas"
	d.state.unowned["project"] = []syncstate_repo.ClaimedRow{{SyncID: "p-1"}}
	d.set("", "gpt-6*", 2)
	pushedAtFirstPull := -1
	account.onPull = func(pullCall) error {
		if pushedAtFirstPull < 0 {
			pushedAtFirstPull = len(account.pushed)
		}
		return nil
	}

	d.login().poll()

	assert.Equal(t, 1, pushedAtFirstPull)
	require.Len(t, account.pushed, 2)
	assert.Equal(t, "project", account.pushed[0][0].Kind)
	assert.Equal(t, syncwire.KindModelPrice, account.pushed[1][0].Kind)
}

// 登录之后、第一次下行还在进行时用户改了价：这是最后一次修改，账号里那条旧的不能把它盖掉。
func TestModelPriceSync_GivenAnEditDuringTheFirstPull_ThenTheEditWins(t *testing.T) {
	account := newPriceAccount()
	account.putPrice("mp-account", "relay", "glm-5.4", 8)
	d := newPriceDevice(t, account).login()
	d.svc.background = func(func()) {} // 这一轮同步还没跑完，编辑只入队
	account.onPull = func(call pullCall) error {
		account.onPull = nil
		d.set("relay", "glm-5.4", 3)
		return nil
	}

	d.poll()
	d.poll()

	assert.Equal(t, []string{"relay|glm-5.4=3"}, d.list())
	assert.Equal(t, []string{"relay|glm-5.4=3"}, account.prices(t))
	assert.Empty(t, d.inbound.rows)
}

// 换账号：上一个账号的那条同样让位给新账号已有的，新账号没有的并进去。
func TestModelPriceSync_GivenAnotherAccount_ThenItsPricesWinOverTheFormerOnes(t *testing.T) {
	first := newPriceAccount()
	d := newPriceDevice(t, first).login()
	d.set("relay", "glm-5.4", 1)
	d.set("relay", "glm-6*", 2)
	d.poll()

	second := newPriceAccount()
	second.putPrice("mp-second", "relay", "glm-5.4", 8)
	d.row.ServerURL = "https://second.example"
	d.svc.transport = second
	d.poll()

	want := []string{"relay|glm-5.4=8", "relay|glm-6*=2"}
	assert.Equal(t, want, d.list())
	assert.Equal(t, want, second.prices(t))
}

// 一条不合法的单价只影响它自己：同一页其余的行照常落地、游标照常推进，本机原有的那条不动，
// 之后来的合法版本照常覆盖。
func TestModelPriceSync_GivenAnInvalidRow_ThenThePullContinuesWithoutIt(t *testing.T) {
	for name, payload := range map[string]string{
		"负数":      `{"provider_key":"relay","name":"glm-5.4","input":-1,"output":2}`,
		"缺输出":     `{"provider_key":"relay","name":"glm-5.4","input":1}`,
		"不是数字":    `{"provider_key":"relay","name":"glm-5.4","input":"1","output":2}`,
		"系列写法不合法": `{"provider_key":"relay","name":"*","input":1,"output":2}`,
	} {
		t.Run(name, func(t *testing.T) {
			account := newPriceAccount()
			account.putPrice("mp-1", "relay", "glm-5.4", 4)
			d := newPriceDevice(t, account).login()
			d.poll()

			account.put(syncwire.KindModelPrice, "mp-1", payload)
			account.putPrice("mp-2", "relay", "glm-6*", 5)
			d.poll()
			d.poll()
			assert.Equal(t, []string{"relay|glm-5.4=4", "relay|glm-6*=5"}, d.list())

			account.putPrice("mp-1", "relay", "glm-5.4", 6)
			d.poll()
			d.poll()
			assert.Equal(t, []string{"relay|glm-5.4=6", "relay|glm-6*=5"}, d.list())
			assert.Empty(t, d.inbound.rows)
		})
	}
}

// 本机已经清除、删除还没送到账号时来了一次修改：不能把它救活，删除仍然要送达。
func TestModelPriceSync_GivenAnUndeliveredClear_ThenAnIncomingEditDoesNotReviveIt(t *testing.T) {
	account := newPriceAccount()
	account.putPrice("mp-1", "relay", "glm-5.4", 4)
	d := newPriceDevice(t, account).login()
	d.poll()
	d.prices.rows[0].Status = 2 // 软删了，入队那一步没发生
	d.prices.rows[0].SyncMeta = syncmeta_entity.SyncMeta{SyncID: "mp-1", SyncAccountID: 7}
	account.putPrice("mp-1", "relay", "glm-5.4", 6)

	d.poll()
	d.poll()

	assert.Empty(t, d.list())
	assert.Empty(t, account.prices(t))
}
