package sync_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type directTx struct{}

func (directTx) RunInTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type thisDevice struct{}

func (thisDevice) DeviceFingerprint() (devicefp.Carrier, error) { return "sha256:self", nil }
func (thisDevice) List(context.Context) ([]*plugin_svc.RemoteDeviceSummary, error) {
	return nil, nil
}

// flakyKeychain 能读不能写，直到 fail 归零。
type flakyKeychain struct {
	keychain.Keychain
	fail atomic.Int32
}

func (k *flakyKeychain) Set(slot, value string) error {
	if k.fail.Load() > 0 {
		k.fail.Add(-1)
		return errors.New("keychain is locked")
	}
	return k.Keychain.Set(slot, value)
}

// desktop 是一台桌面端：插件服务接在真实的同步引擎上。
type desktop struct {
	*sync_svc.PluginWorld
	svc     *plugin_svc.Service
	kc      *flakyKeychain
	dataDir string
	mu      sync.Mutex
	clock   time.Time
}

func newDesktop(t *testing.T) *desktop {
	t.Helper()
	d := &desktop{
		PluginWorld: sync_svc.NewPluginWorld(t), dataDir: t.TempDir(),
		kc: &flakyKeychain{Keychain: keychain.NewMemory()}, clock: time.UnixMilli(1_800_000_000_000),
	}
	d.start(t)
	return d
}

// start 起插件服务；再调一次就是重启应用。
func (d *desktop) start(t *testing.T) {
	t.Helper()
	engine, ok := d.Engine.(plugin_svc.AccountSyncPort)
	require.True(t, ok)
	first := d.svc == nil
	if !first {
		require.NoError(t, d.svc.Close(context.Background()))
	}
	d.svc = plugin_svc.New(plugin_svc.Deps{
		Plugins: d.Table, Tx: directTx{}, Keychain: d.kc, DataDir: d.dataDir, RemoteDevices: thisDevice{},
		AccountPlugins: d.Server, AccountSync: engine, Now: d.now, FetchRetryBase: time.Hour,
		Store: pluginstore.New(filepath.Join(d.dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true)),
	})
	d.Emitted = func(kinds []string) { d.svc.OnSyncApplied(context.Background(), kinds) }
	if first {
		observer, ok := d.Engine.(sync_svc.AccountCaughtUpObserver)
		require.True(t, ok)
		observer.OnAccountCaughtUp(func(ctx context.Context, id int64) { d.svc.OnAccountCaughtUp(ctx, id) })
		t.Cleanup(func() { _ = d.svc.Close(context.Background()) })
	}
}

func (d *desktop) now() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clock
}

func (d *desktop) advance(by time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.clock = d.clock.Add(by)
}

// rounds 跑 n 个轮询周期，每个之间过足够久，退让不挡路。
func (d *desktop) rounds(t *testing.T, n int) {
	t.Helper()
	for range n {
		d.MustSync(t)
		d.advance(time.Hour)
	}
}

func (d *desktop) view(t *testing.T, key string) *plugin_svc.PluginView {
	t.Helper()
	row := d.Table.ByKey(key)
	require.NotNil(t, row, key)
	view, err := d.svc.GetPlugin(context.Background(), row.SyncID)
	require.NoError(t, err)
	return view
}

func (d *desktop) secret(syncID, key string) string {
	v, _ := d.kc.Get(plugin_svc.PluginSecretSlot(syncID, key))
	return v
}

// quill 是一个有界面、也有设备部分的插件的一个版本；claim 是它接管的标签。
func quill(key, version, claim string) syncwire.PluginPayload {
	return syncwire.PluginPayload{
		Key: key, Name: strings.ToUpper(key[:1]) + key[1:], Version: version, Enabled: true,
		Source: syncwire.PluginSourceRef{
			Type: syncwire.PluginSourceGit, URL: "file:///nowhere/" + key + ".git", Commit: key + "-" + version, Path: "plugin",
		},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		Manifest: syncwire.PluginManifest{
			Config: []syncwire.PluginConfigItem{{Key: "HOST"}, {Key: "TOKEN", Secret: true}},
			UI: &syncwire.PluginManifestUI{
				API: 1, Entry: syncwire.PluginUIFile{Path: "index.html", SHA256: "sha-" + version, Size: 3},
				Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: claim}},
			},
		},
	}
}

// installed 在插件表里放一行，如同没有登录时在本机装好的；来源里也有这个版本。
func (d *desktop) installed(t *testing.T, syncID string, p syncwire.PluginPayload, edit ...func(*plugin_entity.Plugin)) {
	t.Helper()
	d.Server.Publish(p)
	row := &plugin_entity.Plugin{Key: p.Key, Name: p.Name, Version: p.Version, Enabled: p.Enabled}
	row.SyncID = syncID
	require.NoError(t, errors.Join(
		row.SetSource(p.Source), row.SetManifest(p.Manifest), row.SetPlacement(p.Placement),
		row.SetConfig(map[string]string{"HOST": "here"}), row.SetToolModes(plugin_entity.ToolModes{"draw": plugin_entity.ToolModeAllow}),
	))
	for _, fn := range edit {
		fn(row)
	}
	require.NoError(t, d.Table.Create(context.Background(), row))
}

func grantOnly(t *testing.T, ids ...string) func(*plugin_entity.Plugin) {
	return func(p *plugin_entity.Plugin) { require.NoError(t, p.SetAgentSyncIDs(ids)) }
}

func autoGrantExcept(t *testing.T, ids ...string) func(*plugin_entity.Plugin) {
	return func(p *plugin_entity.Plugin) {
		p.AutoGrant = true
		require.NoError(t, p.SetExcludedAgentSyncIDs(ids))
	}
}

func boundTo(t *testing.T, person string) func(*plugin_entity.Plugin) {
	return func(p *plugin_entity.Plugin) {
		require.NoError(t, p.SetLink(&plugin_entity.Link{People: []plugin_entity.BoundPerson{{ExternalID: person, Name: person}}}))
	}
}

func usable(p *syncwire.PluginPayload, agent string) bool {
	return syncwire.IsPluginGrantedToAgent(p.AutoGrant, p.AgentSyncIDs, p.ExcludedAgentSyncIDs, agent)
}

func pushesOf(calls []string, syncID string) int {
	n := 0
	for _, call := range calls {
		if call == "push:plugin:"+syncID {
			n++
		}
	}
	return n
}

// ── 1 账号里有同一个 ────────────────────────────────────────────────────────

// Given 本机与账号各有一份同一来源的插件，When 登录，Then 只剩账号那一份：版本、配置与启停是账号的，
// 本机 agent 的可用设置并进去并送回账号，本机存的密钥、登录与绑定的人接着用。
func TestJoin_GivenTheAccountHasTheSamePlugin_MergesIntoTheAccountsCopy(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.AddAgent("mine-off")
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"), grantOnly(t, "mine-on", "ghost"), boundTo(t, "alice"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", pluginhost.OAuthSecretKey), "oauth-blob"))
	require.NoError(t, d.svc.ApplyFromRepo(context.Background()))
	oldData := filepath.Join(d.dataDir, "plugins", "data", "p-local")
	require.NoError(t, os.MkdirAll(oldData, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(oldData, "state"), []byte("kept"), 0o600))

	d.SignIn(7)
	theirs := quill("quill", "2.0.0", "quill")
	theirs.Enabled, theirs.Config, theirs.AutoGrant = false, map[string]string{"HOST": "account"}, true
	theirs.ExcludedAgentSyncIDs = []string{"mine-on"}
	d.Server.HaveAgent("theirs-1")
	d.Server.Have("p-acct", theirs)
	d.rounds(t, 2)

	row := d.Table.ByKey("quill")
	require.NotNil(t, row)
	assert.Equal(t, "p-acct", row.SyncID)
	assert.Equal(t, "2.0.0", row.Version)
	assert.False(t, row.Enabled)
	assert.JSONEq(t, `{"HOST":"account"}`, row.ConfigJSON)
	assert.Equal(t, []string{"p-acct"}, d.Server.PluginIDs(7))
	assert.Zero(t, d.Server.InstallCount())

	got := d.Server.Plugin(7, "p-acct")
	assert.True(t, usable(got, "mine-on"), "在这台设备上能用的接着能用")
	assert.False(t, usable(got, "mine-off"), "原来不可用的不会因为账号的开关而变为可用")
	assert.True(t, usable(got, "theirs-1"), "账号原有的 agent 不受影响")
	assert.NotContains(t, append(got.AgentSyncIDs, got.ExcludedAgentSyncIDs...), "ghost", "已经不存在的 agent 不带进账号")
	require.NotNil(t, got.Link)
	assert.Equal(t, "alice", got.Link.People[0].ExternalID)

	assert.Equal(t, "s3cret", d.secret("p-acct", "TOKEN"))
	assert.Equal(t, "oauth-blob", d.secret("p-acct", pluginhost.OAuthSecretKey))
	assert.Empty(t, d.secret("p-local", "TOKEN"), "旧标识名下不留")
	kept, err := os.ReadFile(filepath.Join(d.dataDir, "plugins", "data", "p-acct", "state"))
	require.NoError(t, err)
	assert.Equal(t, "kept", string(kept))

	settled := len(d.Server.Calls())
	d.rounds(t, 2)
	assert.Equal(t, 0, pushesOf(d.Server.Calls()[settled:], "p-acct"), "重复执行结果相同，不再上行")
}

// Given 账号那一份关着「自动可用」、已经勾选了一个 agent，本机那一份开着，
// Then 本机带来的 agent 逐个加入，不替账号打开开关，账号已有的勾选不变。
func TestJoin_GivenOnlyThisDeviceAutoGrants_AddsItsAgentsOneByOne(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.AddAgent("mine-off")
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"), autoGrantExcept(t, "mine-off"))
	d.SignIn(7)
	d.Server.HaveAgent("theirs-1")
	d.Server.HaveAgent("theirs-2")
	theirs := quill("quill", "1.0.0", "quill")
	theirs.AgentSyncIDs = []string{"theirs-1"}
	d.Server.Have("p-acct", theirs)
	d.rounds(t, 2)

	got := d.Server.Plugin(7, "p-acct")
	assert.False(t, got.AutoGrant)
	assert.ElementsMatch(t, []string{"theirs-1", "mine-on"}, got.AgentSyncIDs)
}

// Given 两边都是预装的那一份（同步标识相同），Then 合并为一个，本机取消勾选的仍然不可用。
func TestJoin_GivenTheSameBundledCopy_KeepsWhatWasUncheckedHere(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-off")
	d.AddAgent("mine-on")
	id := bundled.SyncID("quill")
	d.installed(t, id, quill("quill", "1.0.0", "quill"), autoGrantExcept(t, "mine-off"))
	d.SignIn(7)
	theirs := quill("quill", "2.0.0", "quill")
	theirs.AutoGrant = true
	d.Server.Have(id, theirs)
	d.rounds(t, 2)

	assert.Equal(t, "2.0.0", d.Table.ByKey("quill").Version)
	got := d.Server.Plugin(7, id)
	assert.False(t, usable(got, "mine-off"))
	assert.True(t, usable(got, "mine-on"))
	assert.Zero(t, d.Server.InstallCount())
}

// Given 预装的那一份在登录前卸载了、又从市场装回（标识是新的），When 登录到有预装那一份的账号，
// Then 照样合并为一个。
func TestJoin_GivenTheBundledCopyWasReinstalledFromTheMarket_StillMerges(t *testing.T) {
	d := newDesktop(t)
	id := bundled.SyncID("quill")
	d.installed(t, id, quill("quill", "1.0.0", "quill"))
	require.NoError(t, d.svc.UninstallPlugin(context.Background(), id))
	d.installed(t, "p-market", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.Have(id, quill("quill", "2.0.0", "quill"))
	d.rounds(t, 2)

	assert.Equal(t, id, d.Table.ByKey("quill").SyncID)
	assert.Equal(t, "2.0.0", d.Table.ByKey("quill").Version)
	assert.Equal(t, []string{id}, d.Server.PluginIDs(7))
}

// Given 预装的那一份在这台设备上卸载过、现在的那一份属于账号 A，When 换到有预装那一份的账号 B，
// Then B 的照常落地，同步不会卡在同步标识重复上。
func TestJoin_GivenTheRetiredCopyComesBackFromAnotherAccount_Lands(t *testing.T) {
	d := newDesktop(t)
	id := bundled.SyncID("quill")
	d.installed(t, id, quill("quill", "1.0.0", "quill"))
	require.NoError(t, d.svc.UninstallPlugin(context.Background(), id))
	d.SignIn(7)
	d.Server.Have("p-a", quill("quill", "1.0.0", "quill"))
	d.rounds(t, 2)
	require.Equal(t, "p-a", d.Table.ByKey("quill").SyncID)
	d.SignOut()
	d.svc.OnAccountLogout(context.Background())

	d.SignIn(8)
	d.Server.Have(id, quill("quill", "2.0.0", "quill"))
	d.rounds(t, 2)

	row := d.Table.ByKey("quill")
	assert.Equal(t, id, row.SyncID)
	assert.Equal(t, "2.0.0", row.Version)
	assert.Equal(t, []string{"p-a"}, d.Server.PluginIDs(7), "不动账号 A 的那一份")
}

// Given 账号里标识相同的是另一个来源的插件，Then 标识归账号的；本机那一份记进「没能同步的改动」，
// 它的密钥与授权不交给另一个来源的代码。
func TestJoin_GivenTheSameKeyFromAnotherOrigin_AccountWinsAndTheLocalOneIsRecorded(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"), grantOnly(t, "mine-on"), boundTo(t, "alice"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	d.SignIn(7)
	theirs := quill("quill", "9.0.0", "quill")
	theirs.Source.URL = "file:///elsewhere/quill.git"
	d.Server.Have("p-acct", theirs)
	d.rounds(t, 2)

	assert.Equal(t, "p-acct", d.Table.ByKey("quill").SyncID)
	assert.Empty(t, d.secret("p-acct", "TOKEN"))
	got := d.Server.Plugin(7, "p-acct")
	assert.False(t, usable(got, "mine-on"))
	assert.Nil(t, got.Link)
	lost := d.LostChanges()
	require.Len(t, lost, 1)
	assert.Equal(t, syncwire.KindPlugin, lost[0].EntityType)
	var kept syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(lost[0].PayloadJSON), &kept))
	assert.Equal(t, "file:///nowhere/quill.git", kept.Source.URL)
	assert.Equal(t, []string{"mine-on"}, kept.AgentSyncIDs)

	// 恢复那条记录不能把账号的那一份改回来。
	_, err := d.Engine.RestoreLostChange(context.Background(), lost[0].ID)
	require.Error(t, err)
	assert.Equal(t, "p-acct", d.Table.ByKey("quill").SyncID)
	assert.Equal(t, "9.0.0", d.Table.ByKey("quill").Version)
}

// Given 搬密钥时钥匙串写不进去，Then 旧标识名下的一份留着，下次接着搬。
func TestJoin_GivenTheKeychainFailsWhileMovingSecrets_FinishesLater(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	require.NoError(t, d.svc.ApplyFromRepo(context.Background()))
	d.SignIn(7)
	d.Server.Have("p-acct", quill("quill", "1.0.0", "quill"))
	d.kc.fail.Store(3)
	d.MustSync(t)
	assert.Equal(t, "s3cret", d.secret("p-local", "TOKEN"))

	d.kc.fail.Store(0)
	d.start(t)
	d.rounds(t, 1)
	assert.Equal(t, "s3cret", d.secret("p-acct", "TOKEN"))
	assert.Empty(t, d.secret("p-local", "TOKEN"))
}

// Given 合并只做到一半就退出登录，Then 本机不留下旧标识名下的密钥。
func TestJoin_GivenSignOutHalfwayThroughAMerge_LeavesNothingBehind(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	require.NoError(t, d.svc.ApplyFromRepo(context.Background()))
	d.SignIn(7)
	d.Server.Have("p-acct", quill("quill", "1.0.0", "quill"))
	d.kc.fail.Store(100)
	d.MustSync(t)

	d.SignOut()
	d.svc.OnAccountLogout(context.Background())
	assert.Empty(t, d.secret("p-local", "TOKEN"))
	assert.Empty(t, d.secret("p-acct", "TOKEN"))
}

// ── 2 账号里没有 ────────────────────────────────────────────────────────────

// Given 账号里没有这个插件，When 登录，Then 数据全部取回之后才请 server 装同一个版本，沿用本机标识，
// 授权、配置、工具设置与绑定的人都带过去；之前没有一条关于它的上行，再跑几轮也不重复安装。
func TestJoin_GivenTheAccountLacksIt_InstallsTheSameVersionAfterReadingTheAccount(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"), grantOnly(t, "mine-on"), boundTo(t, "alice"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	d.SignIn(7)
	d.Server.HaveAgent("theirs-1")
	d.Server.Have("p-other", quill("other", "1.0.0", "other"))
	d.rounds(t, 3)

	require.Equal(t, 1, d.Server.InstallCount())
	req := d.Server.Installs[0]
	assert.Equal(t, "p-local", req.SyncID)
	assert.Equal(t, "quill-1.0.0", req.Source.Commit)
	assert.False(t, req.Disabled)
	calls := d.Server.Calls()
	installAt := slices.Index(calls, "install:p-local")
	assert.Less(t, slices.Index(calls, "pull:plugin:p-other"), installAt)
	assert.Less(t, slices.Index(calls, "caught-up"), installAt)
	assert.Zero(t, pushesOf(calls[:installAt], "p-local"))

	got := d.Server.Plugin(7, "p-local")
	require.NotNil(t, got)
	assert.True(t, got.Enabled)
	assert.Equal(t, []string{"mine-on"}, got.AgentSyncIDs)
	assert.Equal(t, map[string]string{"HOST": "here"}, got.Config)
	assert.Equal(t, map[string]string{"draw": "allow"}, got.ToolModes)
	assert.Equal(t, "alice", got.Link.People[0].ExternalID)
	row := d.Table.ByKey("quill")
	assert.True(t, row.InAccount(7))
	assert.False(t, row.LocalOnly)
	assert.Equal(t, "s3cret", d.secret("p-local", "TOKEN"))
}

// Given 数据只取回了一部分就断了，Then 不安装、不上行；恢复后才继续。
func TestJoin_GivenThePullIsCutShort_DoesNotInstallYet(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.SetPullErr(errors.New("connection reset"))
	require.Error(t, d.Engine.SyncOnce(context.Background()))
	assert.Zero(t, d.Server.InstallCount())
	assert.Zero(t, pushesOf(d.Server.Calls(), "p-local"))
	assert.NotNil(t, d.Table.ByKey("quill"))

	d.Server.SetPullErr(nil)
	d.rounds(t, 2)
	assert.Equal(t, []string{"p-local"}, d.Server.PluginIDs(7))
}

// Given server 一时够不着，Then 不说成「仅此设备」，照常可用；隔一段时间自己再试，成功后归账号。
func TestJoin_GivenATemporaryFailure_BacksOffAndRetriesByItself(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.Refuse = func(syncwire.PluginInstallRequest) error { return server_svc.ErrServerUnreachable }
	d.MustSync(t)
	d.MustSync(t)
	assert.Equal(t, 1, d.Server.InstallCount(), "退让期间不再试")
	view := d.view(t, "quill")
	assert.True(t, view.Enabled)
	assert.False(t, view.LocalOnly)
	assert.Empty(t, view.DeviceOnlyReason)

	d.Server.Refuse = nil
	d.advance(time.Hour)
	d.rounds(t, 2)
	assert.Equal(t, []string{"p-local"}, d.Server.PluginIDs(7))
	assert.Equal(t, 2, d.Server.InstallCount())
}

// Given 装好了但应答丢了，Then 下次同步带回来的就是这一次装的：设置仍是本机的，不重复安装。
func TestJoin_GivenTheInstallReplyIsLost_KeepsTheLocalSettings(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"), grantOnly(t, "mine-on"))
	d.SignIn(7)
	d.Server.LoseReply = true
	d.rounds(t, 1)
	d.start(t)
	d.rounds(t, 3)

	assert.Equal(t, 1, d.Server.InstallCount())
	got := d.Server.Plugin(7, "p-local")
	assert.Equal(t, map[string]string{"HOST": "here"}, got.Config)
	assert.Equal(t, []string{"mine-on"}, got.AgentSyncIDs)
	assert.JSONEq(t, `{"HOST":"here"}`, d.Table.ByKey("quill").ConfigJSON)
}

// Given 装好了但本机这一次没写进去，Then 什么都不丢，下一轮接着做完。
func TestJoin_GivenLandingFails_FinishesOnTheNextRound(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Table.FailUpdate = errors.New("database is locked")
	d.rounds(t, 3)

	assert.True(t, d.Table.ByKey("quill").InAccount(7))
	assert.Equal(t, 1, d.Server.InstallCount())
	assert.Equal(t, map[string]string{"HOST": "here"}, d.Server.Plugin(7, "p-local").Config)
}

// Given 上一次的安装还没回来，When 又一轮同步到头，Then 不装第二次；等待期间也不占着同步，
// 别的改动照常往来。
func TestJoin_GivenConcurrentRounds_InstallsOnceAndDoesNotBlockSync(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	started, release := make(chan struct{}), make(chan struct{})
	d.Server.Refuse = func(syncwire.PluginInstallRequest) error { close(started); <-release; return nil }
	first := make(chan error, 1)
	go func() { first <- d.Engine.SyncOnce(context.Background()) }()
	<-started
	for range 3 {
		d.MustSync(t)
	}
	require.NoError(t, d.svc.ApplyFromRepo(context.Background()))
	assert.Equal(t, 1, d.Server.InstallCount())
	close(release)
	require.NoError(t, <-first)
	assert.Equal(t, 1, d.Server.InstallCount())
	assert.Equal(t, []string{"p-local"}, d.Server.PluginIDs(7))
}

// Given 用户在安装途中卸载了它，Then 不把它装回来，账号里也不留。
func TestJoin_GivenUninstalledWhileInstalling_StaysGone(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.Refuse = func(syncwire.PluginInstallRequest) error {
		return d.svc.UninstallPlugin(context.Background(), "p-local")
	}
	d.rounds(t, 3)
	assert.Nil(t, d.Table.ByKey("quill"))
	assert.Empty(t, d.Server.PluginIDs(7))
}

// Given 出站队列里有一条关于它的改动，Then 也不会送出去：server 只会拒绝，还多出一条「没能同步」。
func TestJoin_GivenQueuedEditsOfAPluginTheAccountDoesNotKnow_NeverSendsThem(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.Refuse = func(syncwire.PluginInstallRequest) error { return server_svc.ErrServerUnreachable }
	d.QueueUpload(7, "p-local", sync_svc.OpCreate, 0)
	enabled := false
	d.rounds(t, 1)
	_, err := d.svc.PatchPlugin(context.Background(), "p-local", plugin_svc.PluginPatchInput{Enabled: &enabled})
	require.NoError(t, err)
	enabled = true
	_, err = d.svc.PatchPlugin(context.Background(), "p-local", plugin_svc.PluginPatchInput{Enabled: &enabled})
	require.NoError(t, err, "账号还不认识它，启停在本机完成")
	d.rounds(t, 1)

	assert.Zero(t, pushesOf(d.Server.Calls(), "p-local"))
	assert.Zero(t, d.QueueLen())
	assert.Empty(t, d.LostChanges())
}

// Given 账号里没有预装的那一份，Then 本机的移除，不请求安装；账号随后自己加上时，本机取消勾选的仍不可用。
func TestJoin_GivenTheAccountLacksTheBundledCopy_WithdrawsTheLocalOne(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-off")
	id := bundled.SyncID("quill")
	d.installed(t, id, quill("quill", "1.0.0", "quill"), autoGrantExcept(t, "mine-off"))
	d.SignIn(7)
	d.rounds(t, 2)
	assert.Nil(t, d.Table.ByKey("quill"))
	assert.Zero(t, d.Server.InstallCount())
	assert.Zero(t, pushesOf(d.Server.Calls(), id))

	theirs := quill("quill", "1.0.0", "quill")
	theirs.AutoGrant = true
	d.Server.Have(id, theirs)
	d.rounds(t, 2)
	require.NotNil(t, d.Table.ByKey("quill"))
	assert.False(t, usable(d.Server.Plugin(7, id), "mine-off"))
}

// ── 3 接管内容相同，与本机的选择 ──────────────────────────────────────────────────────

// claimedAt 是用户在这台设备上选择它的时间。
func claimedAt(ms int64) func(*plugin_entity.Plugin) {
	return func(p *plugin_entity.Plugin) { p.ClaimedAt = ms }
}

func switchedOff(p *plugin_entity.Plugin) { p.Enabled = false }

func (d *desktop) shownBy(t *testing.T, name string) string {
	t.Helper()
	surfaces, err := d.svc.ListEffectiveSurfaces(context.Background())
	require.NoError(t, err)
	for _, s := range surfaces {
		for _, c := range s.Claims {
			if c.Name == name {
				return s.Key
			}
		}
	}
	return ""
}

// Given 账号里启用着的另一个插件接管同样的内容，Then 照常启用着加入并带上本机的选择时间：谁更晚被选择就
// 由谁显示，账号里的那个不受影响。
func TestJoin_GivenAnAccountPluginWithTheSameContent_TheLaterChoiceShowsIt(t *testing.T) {
	for want, mine := range map[string]int64{"quill": 200, "holder": 50} {
		t.Run(want, func(t *testing.T) {
			d := newDesktop(t)
			d.installed(t, "p-local", quill("quill", "1.0.0", "shared"), claimedAt(mine))
			d.SignIn(7)
			holder := quill("holder", "1.0.0", "shared")
			holder.ClaimedAt = 100
			d.Server.Have("p-holder", holder)
			d.rounds(t, 3)

			assert.Equal(t, []string{"p-holder", "p-local"}, d.Server.PluginIDs(7))
			assert.True(t, d.Server.Plugin(7, "p-local").Enabled)
			assert.Equal(t, mine, d.Server.Plugin(7, "p-local").ClaimedAt)
			assert.True(t, d.Server.Plugin(7, "p-holder").Enabled)
			assert.Equal(t, want, d.shownBy(t, "shared"))
		})
	}
}

// Given 账号里那一份是没人动过的预装默认值，Then 本机的停用、卸载与更晚的选择都算数；有人选择过的，以账号
// 为准。
func TestJoin_GivenTheAccountsCopyIsAnUntouchedDefault_KeepsTheChoiceMadeHere(t *testing.T) {
	id := bundled.SyncID("quill")
	uninstalled := func(p *plugin_entity.Plugin) { p.Status = consts.DELETE }
	for name, c := range map[string]struct {
		here          []func(*plugin_entity.Plugin)
		chosen        int64
		wantEnabled   bool
		wantClaimedAt int64
	}{
		"本机停用过":        {[]func(*plugin_entity.Plugin){switchedOff}, 0, false, 0},
		"本机卸载过":        {[]func(*plugin_entity.Plugin){uninstalled}, 0, false, 0},
		"本机没有动过":       {nil, 0, true, 0},
		"本机重新选择过":      {[]func(*plugin_entity.Plugin){claimedAt(60)}, 0, true, 60},
		"账号里选择过，本机停用过": {[]func(*plugin_entity.Plugin){switchedOff}, 50, true, 50},
		"账号里选择过，本机卸载过": {[]func(*plugin_entity.Plugin){uninstalled}, 50, true, 50},
		"账号里选择得更晚":     {[]func(*plugin_entity.Plugin){claimedAt(40)}, 50, true, 50},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesktop(t)
			d.installed(t, id, quill("quill", "1.0.0", "quill"), c.here...)
			d.SignIn(7)
			theirs := quill("quill", "1.0.0", "quill")
			theirs.AutoGrant, theirs.ClaimedAt = true, c.chosen
			d.Server.Have(id, theirs)
			d.rounds(t, 3)

			got := d.Server.Plugin(7, id)
			assert.Equal(t, c.wantEnabled, got.Enabled)
			assert.Equal(t, c.wantClaimedAt, got.ClaimedAt)
			assert.Equal(t, c.wantEnabled, d.view(t, "quill").Enabled)
		})
	}
}

// Given 账号里停用过预装的那一份，When 本机选择过它的设备登录，Then 仍然停用。
func TestJoin_GivenTheAccountDisabledItsDefault_StaysDisabled(t *testing.T) {
	d := newDesktop(t)
	id := bundled.SyncID("quill")
	d.installed(t, id, quill("quill", "1.0.0", "quill"), claimedAt(60))
	d.SignIn(7)
	theirs := quill("quill", "1.0.0", "quill")
	theirs.Enabled = false
	d.Server.Have(id, theirs)
	d.rounds(t, 3)
	assert.False(t, d.Server.Plugin(7, id).Enabled, "在账号里停用过的，不因为这台设备登录又启用")
	assert.False(t, d.view(t, "quill").Enabled)
}

// ── 4 server 取不到来源 ─────────────────────────────────────────────────────

func refuseWith(code int) func(syncwire.PluginInstallRequest) error {
	return func(syncwire.PluginInstallRequest) error { return &server_svc.PluginUIError{Code: code} }
}

// Given server 不接受来源地址，Then 只在这台设备上接着用并说明原因；之后的同步、退出登录、换账号都
// 不动它和它的密钥；原因没变之前不自己反复请求，用户重试成功后归账号。
func TestJoin_GivenTheServerRefusesTheSource_StaysOnThisDeviceUntilARetryWorks(t *testing.T) {
	ctx := context.Background()
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	require.NoError(t, d.kc.Set(plugin_svc.PluginSecretSlot("p-local", "TOKEN"), "s3cret"))
	d.svc.OnAccountLogin(ctx, "hub#7")
	d.SignIn(7)
	d.Server.Refuse = refuseWith(syncwire.CodePluginSourceRefused)
	d.rounds(t, 4)
	assert.Equal(t, 1, d.Server.InstallCount())
	view := d.view(t, "quill")
	assert.True(t, view.Enabled)
	assert.True(t, view.LocalOnly)
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, view.DeviceOnlyReason)

	d.SignOut()
	d.svc.OnAccountLogout(ctx)
	assert.True(t, d.view(t, "quill").Enabled)
	assert.Equal(t, "s3cret", d.secret("p-local", "TOKEN"))
	assert.Empty(t, d.view(t, "quill").DeviceOnlyReason, "没有登录时没有账号可说")

	d.svc.OnAccountLogin(ctx, "hub#8")
	d.SignIn(8)
	d.rounds(t, 3)
	assert.Equal(t, 2, d.Server.InstallCount(), "换到另一个账号要再问一次它的 server")
	assert.Equal(t, "s3cret", d.secret("p-local", "TOKEN"))
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, d.view(t, "quill").DeviceOnlyReason)

	still, err := d.svc.RetryAccountInstall(ctx, "p-local")
	require.NoError(t, err)
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, still.DeviceOnlyReason)
	d.Server.Refuse = func(syncwire.PluginInstallRequest) error { return server_svc.ErrServerUnreachable }
	_, err = d.svc.RetryAccountInstall(ctx, "p-local")
	require.ErrorIs(t, err, plugin_svc.ErrAccountServerUnreachable)
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, d.view(t, "quill").DeviceOnlyReason, "够不着不改变已经知道的原因")
	d.Server.Refuse = nil
	joined, err := d.svc.RetryAccountInstall(ctx, "p-local")
	require.NoError(t, err)
	assert.False(t, joined.LocalOnly)
	assert.Empty(t, joined.DeviceOnlyReason)
	assert.Equal(t, []string{"p-local"}, d.Server.PluginIDs(8))
	assert.Empty(t, d.Server.PluginIDs(7))
}

// Given server 现在取不到来源（可能只是一时），Then 说明原因，同时自己隔一段时间再试。
func TestJoin_GivenTheSourceIsUnavailable_ExplainsAndKeepsTrying(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "quill"))
	d.SignIn(7)
	d.Server.Refuse = refuseWith(syncwire.CodePluginSourceUnavailable)
	d.MustSync(t)
	d.MustSync(t)
	assert.Equal(t, 1, d.Server.InstallCount())
	assert.Equal(t, plugin_svc.ReasonServerSourceUnavailable, d.view(t, "quill").DeviceOnlyReason)

	d.Server.Refuse = nil
	d.advance(time.Hour)
	d.rounds(t, 2)
	assert.True(t, d.Table.ByKey("quill").InAccount(7))
	assert.Empty(t, d.view(t, "quill").DeviceOnlyReason)
}

// Given 只在这台设备上用的插件，When 账号后来启用了接管同样内容的插件，Then 由更晚选择的显示，本机这一个
// 照样启用；账号后来有了同一个插件，Then 合并。
func TestJoin_GivenADeviceOnlyPlugin_SharesTheContentWithTheAccountLater(t *testing.T) {
	d := newDesktop(t)
	d.installed(t, "p-local", quill("quill", "1.0.0", "shared"), claimedAt(50))
	d.SignIn(7)
	d.Server.Refuse = refuseWith(syncwire.CodePluginSourceRefused)
	d.rounds(t, 2)
	holder := quill("holder", "1.0.0", "shared")
	holder.ClaimedAt = 100
	d.Server.Have("p-holder", holder)
	d.rounds(t, 2)
	view := d.view(t, "quill")
	assert.True(t, view.Enabled)
	require.Len(t, view.ShownByOthers, 1)
	assert.Equal(t, "Holder", view.ShownByOthers[0].Name)
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, view.DeviceOnlyReason)

	d.Server.Delete("p-holder")
	d.Server.Have("p-acct", quill("quill", "2.0.0", "shared"))
	d.rounds(t, 2)
	row := d.Table.ByKey("quill")
	assert.Equal(t, "p-acct", row.SyncID)
	assert.False(t, row.LocalOnly)
	assert.True(t, row.Enabled)
	assert.Empty(t, d.view(t, "quill").ShownByOthers)
}

// 本地目录插件照旧：不进账号，也不被账号里同标识的替换。
func TestJoin_GivenADirectoryPlugin_LeavesItAlone(t *testing.T) {
	d := newDesktop(t)
	p := quill("quill", "1.0.0", "quill")
	p.Source = syncwire.PluginSourceRef{Type: plugin_entity.SourceDirectory, Path: "/tmp/quill"}
	d.installed(t, "p-dir", p, func(row *plugin_entity.Plugin) { row.LocalOnly, row.LocalDir = true, "/tmp/quill" })
	d.SignIn(7)
	d.Server.Have("p-acct", quill("quill", "2.0.0", "quill"))
	d.rounds(t, 2)
	row := d.Table.ByKey("quill")
	assert.Equal(t, "p-dir", row.SyncID)
	assert.True(t, row.Enabled)
	assert.Zero(t, d.Server.InstallCount())
}

// ── 换账号、重建、没有界面的插件 ────────────────────────────────────────────

// Given 登录过账号 A、又装了一个本机的，When 换到 B，Then 只有本机的那个进 B，A 的不搬过去也不丢；
// 回到 A 时一切照旧，A 里后来取消的授权不会因为本机的旧副本恢复。
func TestJoin_GivenSwitchingAccounts_BringsOnlyWhatBelongsToTheDevice(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine")
	d.SignIn(7)
	ofA := quill("ofa", "1.0.0", "a")
	ofA.AgentSyncIDs = []string{"mine"}
	d.Server.Publish(ofA)
	d.Server.Have("p-a", ofA)
	d.rounds(t, 2)
	d.SignOut()
	d.svc.OnAccountLogout(context.Background())
	d.installed(t, "p-mine", quill("mine", "1.0.0", "m"))

	d.SignIn(8)
	d.Server.Have("p-b", quill("ofb", "1.0.0", "a"))
	d.rounds(t, 3)
	assert.Equal(t, []string{"p-b", "p-mine"}, d.Server.PluginIDs(8))
	left := d.Table.ByKey("ofa")
	require.NotNil(t, left)
	assert.True(t, left.Enabled, "撞上这个账号的插件时也不停用")

	d.SignIn(7)
	revoked := ofA
	revoked.AgentSyncIDs = nil
	d.Server.Have("p-a", revoked)
	d.rounds(t, 3)
	assert.Equal(t, []string{"p-a"}, d.Server.PluginIDs(7))
	back := d.Table.ByKey("ofa")
	assert.True(t, back.Enabled)
	assert.False(t, usable(d.Server.Plugin(7, "p-a"), "mine"))
}

// Given server 的数据重建了，When 重新连接，Then 先把新的数据取完，再装回本机这些；重建后的账号里
// 已经有的合并，不上传。
func TestJoin_GivenTheServerWasRebuilt_InstallsWhatItLost(t *testing.T) {
	d := newDesktop(t)
	d.AddAgent("mine-on")
	d.installed(t, "p-lost", quill("lost", "1.0.0", "l"), grantOnly(t, "mine-on"))
	d.installed(t, "p-both", quill("both", "1.0.0", "b"), grantOnly(t, "mine-on"))
	d.SignIn(7)
	d.rounds(t, 3)
	require.Equal(t, []string{"p-both", "p-lost"}, d.Server.PluginIDs(7))

	d.Server.Rebuild()
	d.Server.Have("p-both-2", quill("both", "3.0.0", "b"))
	before := len(d.Server.Calls())
	d.rounds(t, 4)
	assert.Equal(t, []string{"p-both-2", "p-lost"}, d.Server.PluginIDs(7))
	assert.Equal(t, []string{"mine-on"}, d.Server.Plugin(7, "p-lost").AgentSyncIDs)
	assert.Equal(t, []string{"mine-on"}, d.Server.Plugin(7, "p-both-2").AgentSyncIDs)
	assert.Equal(t, "3.0.0", d.Table.ByKey("both").Version)
	calls := d.Server.Calls()[before:]
	installAt := slices.Index(calls, "install:p-lost")
	require.Positive(t, installAt)
	assert.Zero(t, pushesOf(calls[:installAt], "p-lost")+pushesOf(calls[:installAt], "p-both"))
	assert.Less(t, slices.Index(calls, "caught-up"), installAt)
}

// 没有界面的插件照旧：登录后随第一轮上行，排在下行之前。
func TestJoin_GivenAPluginWithoutUI_UploadsItAsBefore(t *testing.T) {
	d := newDesktop(t)
	plain := quill("plain", "1.0.0", "x")
	plain.Manifest.UI = nil
	d.installed(t, "p-plain", plain)
	d.SignIn(7)
	d.Server.Have("p-other", quill("other", "1.0.0", "other"))
	d.MustSync(t)
	calls := d.Server.Calls()
	assert.Less(t, slices.Index(calls, "push:plugin:p-plain"), slices.Index(calls, "pull:plugin:p-other"))
	assert.NotNil(t, d.Server.Plugin(7, "p-plain"))
	assert.Zero(t, d.Server.InstallCount())
}
