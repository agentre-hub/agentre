package plugin_svc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// memPreinstalls 是跨重启保留的预装记录。
type memPreinstalls struct {
	mu   sync.Mutex
	keys map[string]bool
	err  error
}

func (m *memPreinstalls) Exists(_ context.Context, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keys[key], m.err
}

func (m *memPreinstalls) Create(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if m.keys == nil {
		m.keys = map[string]bool{}
	}
	m.keys[key] = true
	return nil
}

func (m *memPreinstalls) has(key string) bool {
	done, _ := m.Exists(context.Background(), key)
	return done
}

// refusingTransport 记下并拒绝每个网络请求。
type refusingTransport struct{ calls func(string) }

func (r refusingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls(req.URL.String())
	return nil, errors.New("offline")
}

// lockedAccount 让后台协程也能用 fakeAccount，并能中途断开、恢复。
type lockedAccount struct {
	*fakeAccount
	mu sync.Mutex
}

func (a *lockedAccount) set(change func(*fakeAccount)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(a.fakeAccount)
}

func (a *lockedAccount) CurrentAccount(ctx context.Context) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fakeAccount.CurrentAccount(ctx)
}

func (a *lockedAccount) GetPluginFile(ctx context.Context, hash string, maxBytes int64) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fakeAccount.GetPluginFile(ctx, hash, maxBytes)
}

// bundledDesk 是一台附带着插件的桌面端：数据库、预装记录与文件跨重启保留，官方来源仓库在本机，
// 可以随时连不上。
type bundledDesk struct {
	t        *testing.T
	dataDir  string
	repo     *memPluginRepo
	pre      *memPreinstalls
	notify   *spySyncNotifier
	account  *lockedAccount
	official string // 官方来源仓库的本机检出
	online   string // 这个文件在时 git 才连得上
	netLog   string // 每次联网一行
	// updateDelay 是启动后多久检查更新，默认测试期间不检查。
	updateDelay time.Duration

	changed atomic.Int32 // 通知界面的次数

	svc *plugin_svc.Service
}

func newBundledDesk(t *testing.T) *bundledDesk {
	dir := t.TempDir()
	d := &bundledDesk{
		t: t, dataDir: filepath.Join(dir, "data"), repo: newMemPluginRepo(), pre: &memPreinstalls{},
		notify: &spySyncNotifier{}, official: filepath.Join(dir, "official"),
		online: filepath.Join(dir, "online"), netLog: filepath.Join(dir, "net.log"),
		updateDelay: time.Hour,
	}
	d.account = &lockedAccount{fakeAccount: newFakeAccount(t, d.repo, http.DefaultClient)}
	d.account.signedIn = 0
	require.NoError(t, os.MkdirAll(d.official, 0o750))
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> '%s'\n[ -f '%s' ] || { echo 'could not resolve host' >&2; exit 128; }\n"+
		"exec '%s' -c 'url.file://%s.insteadOf=%s' \"$@\"\n", d.netLog, d.online, git, d.official, pluginspec.OfficialSourceURL)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700))
	return d
}

func (d *bundledDesk) logNet(line string) {
	f, err := os.OpenFile(d.netLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(d.t, err)
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

func (d *bundledDesk) network() string {
	raw, err := os.ReadFile(d.netLog)
	if err != nil {
		return ""
	}
	return string(raw)
}

// start 启动（或重启）桌面端，等到首次收敛完成。
func (d *bundledDesk) start(plugins ...bundled.Plugin) *plugin_svc.Service {
	d.t.Helper()
	d.stop()
	d.svc = newTestPluginSvc(plugin_svc.Deps{
		Plugins: d.repo, Preinstalls: d.pre, Bundled: plugins, Tx: &rollbackTxRunner{repo: d.repo},
		Keychain: keychain.NewMemory(), DataDir: d.dataDir, SyncNotify: d.notify,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"}, AccountPlugins: d.account, AccountSync: d.account,
		Store: pluginstore.New(filepath.Join(d.dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true),
			pluginstore.WithGitBinary(filepath.Join(filepath.Dir(d.dataDir), "git")),
			pluginstore.WithHTTPClient(&http.Client{Transport: refusingTransport{d.logNet}})),
		InitialUpdateCheckDelay: d.updateDelay, FetchRetryBase: 10 * time.Millisecond,
		EmitChanged: func() { d.changed.Add(1) },
	})
	d.t.Cleanup(d.stop)
	d.svc.Start(context.Background())
	d.svc.WaitInitialApply(context.Background())
	return d.svc
}

func (d *bundledDesk) stop() {
	if d.svc != nil {
		_ = d.svc.Close(context.Background())
		d.svc = nil
	}
}

func (d *bundledDesk) plugin(key string) *plugin_svc.PluginView {
	d.t.Helper()
	views, err := d.svc.ListPlugins(context.Background())
	require.NoError(d.t, err)
	for i := range views {
		if views[i].Key == key {
			return &views[i]
		}
	}
	return nil
}

// surface 交回 key 在对话里接管内容时用的登记；没有接管时为 nil。
func (d *bundledDesk) surface(key string) *plugin_svc.PluginSurfaceView {
	d.t.Helper()
	surfaces, err := d.svc.ListEffectiveSurfaces(context.Background())
	require.NoError(d.t, err)
	for i := range surfaces {
		if surfaces[i].Key == key {
			return &surfaces[i]
		}
	}
	return nil
}

// entry 按登记读出入口网页。
func (d *bundledDesk) entry(key string) string {
	d.t.Helper()
	surface := d.surface(key)
	require.NotNil(d.t, surface)
	body, err := d.svc.ReadPluginUIFile(context.Background(), key, surface.EntryHash)
	require.NoError(d.t, err)
	return string(body)
}

func (d *bundledDesk) skillsFor(agentSyncID string) string {
	_, prompt := d.svc.BuildTurnPlugins(context.Background(), plugin_svc.TurnPluginInput{
		Agent: &agent_entity.Agent{ID: 1, SyncMeta: syncmeta_entity.SyncMeta{SyncID: agentSyncID}},
		Capabilities: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools: true, capability.CapPluginSkillsSystemPrompt: true,
		}},
	})
	return prompt
}

func (d *bundledDesk) setEnabled(key string, enabled bool) {
	d.t.Helper()
	_, err := d.svc.PatchPlugin(context.Background(), d.plugin(key).SyncID, plugin_svc.PluginPatchInput{Enabled: &enabled})
	require.NoError(d.t, err)
}

func demoSpec(version string) uiPluginSpec {
	spec := quillSpec("demo", version)
	spec.HasSkill = true
	return spec
}

// bundledDemo 是附带的 demo 插件：接管 <quill>，带一个技能。
func bundledDemo(t *testing.T, version string) bundled.Plugin {
	t.Helper()
	dir := t.TempDir()
	writeUIPluginDir(t, dir, demoSpec(version))
	p, err := bundled.Pack(dir, "demo", "")
	require.NoError(t, err)
	return p
}

// publish 把 demo 的一个版本提交到官方来源仓库，返回提交与它的清单。
func (d *bundledDesk) publish(version string) (string, syncwire.PluginManifest) {
	d.t.Helper()
	if _, err := os.Stat(filepath.Join(d.official, ".git")); err != nil {
		runGit(d.t, d.official, "init", "-b", "main")
		runGit(d.t, d.official, "config", "user.email", "test@example.com")
		runGit(d.t, d.official, "config", "user.name", "Test")
	}
	dir := filepath.Join(d.official, "demo")
	require.NoError(d.t, os.MkdirAll(dir, 0o750))
	writeUIPluginDir(d.t, dir, demoSpec(version))
	runGit(d.t, d.official, "add", ".")
	runGit(d.t, d.official, "commit", "-m", version)
	parsed, _, err := pluginspec.ParsePlugin(dir)
	require.NoError(d.t, err)
	return runGit(d.t, d.official, "rev-parse", "HEAD"), pluginspec.Normalize(parsed)
}

// chosenInAccount 登录账号，账号里的 demo 是给出的版本，来源由 edit 改写。
func (d *bundledDesk) chosenInAccount(version, commit string, manifest syncwire.PluginManifest, edit func(*syncwire.PluginPayload)) {
	d.t.Helper()
	payload := syncwire.PluginPayload{
		Key: "demo", Name: "Demo", Version: version, Enabled: true, Manifest: manifest, AutoGrant: true,
		Source: syncwire.PluginSourceRef{
			Type: syncwire.PluginSourceGit, URL: pluginspec.OfficialSourceURL, Path: "demo", Commit: commit,
		},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	}
	if edit != nil {
		edit(&payload)
	}
	d.account.set(func(a *fakeAccount) {
		a.signedIn = 7
		a.add(bundled.SyncID("demo"), payload)
		require.NoError(d.t, a.pull(context.Background()))
	})
}

func (d *bundledDesk) setOnline(on bool) {
	d.t.Helper()
	if on {
		require.NoError(d.t, os.WriteFile(d.online, nil, 0o600))
		return
	}
	_ = os.Remove(d.online)
}

// ── 预装 ────────────────────────────────────────────────────────────────────

// Given 全新、离线、没有登录的桌面端，When 第一次启动，Then 附带的插件已启用、对每个 agent 可用，
// 界面与技能都来自附带的文件；全程没有联网，也没有向账号上传。
func TestPreinstall_FreshOfflineDesktopIsReadyWithoutNetwork(t *testing.T) {
	d := newBundledDesk(t)
	d.updateDelay = time.Millisecond
	p := bundledDemo(t, "1.0.0")
	d.start(p)

	view := d.plugin("demo")
	require.NotNil(t, view)
	assert.True(t, view.Enabled)
	assert.True(t, view.AutoGrant)
	assert.False(t, view.LocalOnly)
	assert.Equal(t, bundled.SyncID("demo"), view.SyncID)
	assert.True(t, view.Source.Official)
	assert.Equal(t, p.ContentHash, view.Source.SHA256)
	assert.Equal(t, "demo", view.Source.Path)
	assert.Equal(t, "<html>demo 1.0.0</html>", d.entry("demo"))
	assert.Contains(t, d.skillsFor("agent-created-later"), "demo/draw-demo")

	assert.Empty(t, d.notify.created, "没有登录时没有要上传的")
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, d.network())
}

// Given 预装的插件被停用或卸载，When 重启或升级到附带更新版本的程序，Then 都保持用户的选择。
func TestPreinstall_NeverComesBackAfterDisableOrUninstall(t *testing.T) {
	d := newBundledDesk(t)
	d.start(bundledDemo(t, "1.0.0"))

	d.setEnabled("demo", false)
	d.start(bundledDemo(t, "1.0.0"))
	require.NotNil(t, d.plugin("demo"))
	assert.False(t, d.plugin("demo").Enabled)
	d.start(bundledDemo(t, "2.0.0"))
	assert.False(t, d.plugin("demo").Enabled)
	assert.Equal(t, "1.0.0", d.plugin("demo").Version, "之后按普通插件更新，不随程序升级替换")
	assert.Nil(t, d.surface("demo"))

	d.setEnabled("demo", true)
	assert.Equal(t, "<html>demo 1.0.0</html>", d.entry("demo"), "附带的换了版本，装着的那版仍在本机")

	require.NoError(t, d.svc.UninstallPlugin(context.Background(), d.plugin("demo").SyncID))
	d.start(bundledDemo(t, "1.0.0"))
	assert.Nil(t, d.plugin("demo"), "插件行已经不在，仍不再安装")
	d.start(bundledDemo(t, "2.0.0"))
	assert.Nil(t, d.plugin("demo"))
}

// Given 已有插件使用相同标识，Then 不动它，也不再预装；Given 已启用的插件接管同一内容，Then 以停用加入。
func TestPreinstall_GivesWayToWhatIsAlreadyThere(t *testing.T) {
	ctx := context.Background()
	t.Run("same key", func(t *testing.T) {
		d := newBundledDesk(t)
		mine := &plugin_entity.Plugin{Key: "demo", Name: "Mine", Version: "9.0.0", Enabled: false, Status: 1}
		require.NoError(t, mine.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://example.com"}))
		require.NoError(t, d.repo.Create(ctx, mine))
		d.start(bundledDemo(t, "1.0.0"))
		assert.Equal(t, "Mine", d.plugin("demo").Name)
		assert.False(t, d.plugin("demo").Enabled)

		require.NoError(t, d.svc.UninstallPlugin(ctx, mine.SyncID))
		d.start(bundledDemo(t, "1.0.0"))
		assert.Nil(t, d.plugin("demo"))
	})
	t.Run("same content", func(t *testing.T) {
		d := newBundledDesk(t)
		repoDir := filepath.Join(t.TempDir(), "other")
		require.NoError(t, os.MkdirAll(repoDir, 0o750))
		writeUIPluginDir(t, repoDir, quillSpec("other", "1.0.0"))
		d.start()
		_, err := d.svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: repoDir})
		require.NoError(t, err)

		d.changed.Store(0)
		d.start(bundledDemo(t, "1.0.0"))
		require.NotNil(t, d.plugin("demo"))
		assert.False(t, d.plugin("demo").Enabled)
		assert.True(t, d.plugin("demo").AutoGrant)
		assert.NotZero(t, d.changed.Load(), "告诉已经打开的界面多了一个插件")
		assert.True(t, d.plugin("other").Enabled)
	})
}

// Given 第一次启动时已经登录，Then 本机不创建：这一份由账号给出，自己建会得到两份或被拒的上传；
// 之后退出登录、重启也不再创建。登录状态读不出时留到下次再定。
func TestPreinstall_SignedInDesktopLeavesItToTheAccount(t *testing.T) {
	d := newBundledDesk(t)
	d.account.set(func(a *fakeAccount) { a.accountErr = errors.New("locked") })
	d.start(bundledDemo(t, "1.0.0"))
	assert.Nil(t, d.plugin("demo"))
	assert.False(t, d.pre.has("demo"))

	d.account.set(func(a *fakeAccount) { a.accountErr, a.signedIn = nil, 7 })
	d.start(bundledDemo(t, "1.0.0"))
	assert.Nil(t, d.plugin("demo"))
	assert.Zero(t, d.account.requests())
	assert.Empty(t, d.notify.created)

	d.account.set(func(a *fakeAccount) { a.signedIn = 0 })
	d.start(bundledDemo(t, "1.0.0"))
	assert.Nil(t, d.plugin("demo"))
}

// Given 创建时记录写不进去，Then 插件也不留下，下次启动再来一次。
func TestPreinstall_CreatesPluginAndRecordTogether(t *testing.T) {
	d := newBundledDesk(t)
	broken := &createFailsOnce{memPreinstalls: d.pre}
	d.start()
	d.stop()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins: d.repo, Preinstalls: broken, Bundled: []bundled.Plugin{bundledDemo(t, "1.0.0")},
		Tx: &rollbackTxRunner{repo: d.repo}, Keychain: keychain.NewMemory(), DataDir: d.dataDir, SyncNotify: d.notify,
	})
	svc.Start(context.Background())
	svc.WaitInitialApply(context.Background())
	views, err := svc.ListPlugins(context.Background())
	require.NoError(t, err)
	assert.Empty(t, views)
	require.NoError(t, svc.Close(context.Background()))

	d.start(bundledDemo(t, "1.0.0"))
	assert.NotNil(t, d.plugin("demo"))
}

type createFailsOnce struct{ *memPreinstalls }

func (createFailsOnce) Create(context.Context, string) error { return errors.New("disk full") }

// ── 顶替 ────────────────────────────────────────────────────────────────────

// Given 账号里选的版本不在本机、哪里都取不到，Then 界面与技能先用附带的，插件页不报错；
// 能取到之后换成账号里的版本。
func TestBundled_StandsInUntilTheChosenVersionArrives(t *testing.T) {
	d := newBundledDesk(t)
	commit, manifest := d.publish("2.0.0")
	d.chosenInAccount("2.0.0", commit, manifest, nil)
	d.account.set(func(a *fakeAccount) { a.down = server_svc.ErrServerUnreachable })
	d.start(bundledDemo(t, "1.0.0"))

	assert.Equal(t, "<html>demo 1.0.0</html>", d.entry("demo"))
	assert.Equal(t, "1.0.0", d.surface("demo").Version)
	assert.Contains(t, d.skillsFor("agent-1"), "demo/draw-demo")
	require.Eventually(t, func() bool { return d.network() != "" }, 5*time.Second, 10*time.Millisecond, "一直在取")
	view := d.plugin("demo")
	assert.Equal(t, "2.0.0", view.Version, "插件页仍是账号里的版本")
	require.NotEmpty(t, view.Devices)
	assert.Equal(t, string(pluginhost.StateReady), view.Devices[0].State)
	assert.Empty(t, view.Devices[0].Reason)

	d.setOnline(true)
	require.Eventually(t, func() bool { return d.surface("demo").Version == "2.0.0" }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, "<html>demo 2.0.0</html>", d.entry("demo"))
	require.Eventually(t, func() bool { return d.plugin("demo").Devices[0].Version == "2.0.0" }, 5*time.Second, 20*time.Millisecond)
}

// Given 账号里的版本来自更新的附带文件、官方来源还没有发布它，Then 界面文件能从账号 server 取到就换过去，
// 不为它去访问来源仓库。
func TestBundled_UnpublishedVersionComesFromTheAccountServer(t *testing.T) {
	d := newBundledDesk(t)
	newer := bundledDemo(t, "2.0.0")
	dir := filepath.Join(t.TempDir(), "newer")
	require.NoError(t, newer.Unpack(dir))
	parsed, _, err := pluginspec.ParsePlugin(dir)
	require.NoError(t, err)
	d.chosenInAccount("2.0.0", "", pluginspec.Normalize(parsed), func(p *syncwire.PluginPayload) { p.Source = newer.Source() })
	d.account.set(func(a *fakeAccount) { a.down = server_svc.ErrServerUnreachable })
	d.start(bundledDemo(t, "1.0.0"))
	assert.Equal(t, "<html>demo 1.0.0</html>", d.entry("demo"))

	d.account.set(func(a *fakeAccount) {
		a.files[sha256Hex("<html>demo 2.0.0</html>")] = []byte("<html>demo 2.0.0</html>")
		a.down = nil
	})
	require.Eventually(t, func() bool { return d.surface("demo").Version == "2.0.0" }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, "<html>demo 2.0.0</html>", d.entry("demo"))
	assert.Contains(t, d.skillsFor("agent-1"), "demo/draw-demo", "技能仍由附带的提供")
	assert.Empty(t, d.network())
}

// Given 账号里的版本与附带的内容相同，Then 直接用附带的，不联网。
func TestBundled_SameContentIsUsedDirectly(t *testing.T) {
	d := newBundledDesk(t)
	p := bundledDemo(t, "1.0.0")
	dir := filepath.Join(t.TempDir(), "same")
	require.NoError(t, p.Unpack(dir))
	parsed, _, err := pluginspec.ParsePlugin(dir)
	require.NoError(t, err)
	d.chosenInAccount("1.0.0", "", pluginspec.Normalize(parsed), func(pl *syncwire.PluginPayload) { pl.Source = p.Source() })
	d.start(p)
	assert.Equal(t, "<html>demo 1.0.0</html>", d.entry("demo"))
	assert.Empty(t, d.network())
	assert.Empty(t, d.account.fileReads)
}

// 附带的不顶替停用的插件、别的来源里标识相同的插件，也不接管账号里那一版没有声明的内容。
func TestBundled_NeverStandsInForAnythingElse(t *testing.T) {
	setup := func(t *testing.T, edit func(*syncwire.PluginPayload)) *bundledDesk {
		d := newBundledDesk(t)
		commit, manifest := d.publish("2.0.0")
		d.chosenInAccount("2.0.0", commit, manifest, edit)
		d.account.set(func(a *fakeAccount) { a.down = server_svc.ErrServerUnreachable })
		d.start(bundledDemo(t, "1.0.0"))
		return d
	}
	bundledEntry := sha256Hex("<html>demo 1.0.0</html>")

	t.Run("disabled", func(t *testing.T) {
		d := setup(t, func(p *syncwire.PluginPayload) { p.Enabled = false })
		assert.Nil(t, d.surface("demo"))
		assert.Empty(t, d.skillsFor("agent-1"))
		_, err := d.svc.ReadPluginUIFile(context.Background(), "demo", bundledEntry)
		require.Error(t, err)
	})
	t.Run("another source", func(t *testing.T) {
		d := setup(t, func(p *syncwire.PluginPayload) { p.Source.URL = "https://example.com/someone/extensions" })
		assert.NotEqual(t, bundledEntry, d.surface("demo").EntryHash)
		assert.Empty(t, d.skillsFor("agent-1"))
		_, err := d.svc.ReadPluginUIFile(context.Background(), "demo", bundledEntry)
		require.Error(t, err)
	})
	t.Run("content the chosen version does not claim", func(t *testing.T) {
		d := setup(t, func(p *syncwire.PluginPayload) {
			p.Manifest.UI = p.Manifest.UI.Clone()
			p.Manifest.UI.Claims = []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "plume"}}
		})
		assert.Nil(t, d.surface("demo"))
	})
}

// Given 附带的版本比账号里选的版本多要联网范围与操作，When 它顶上，Then 只得到选定版本也声明了的：
// 用户安装时确认的是那个版本，顶替不能让范围变宽。
func TestBundled_StandInGetsNoMoreThanTheChosenVersion(t *testing.T) {
	d := newBundledDesk(t)
	commit, manifest := d.publish("2.0.0")
	manifest.UI = manifest.UI.Clone()
	manifest.UI.Domains, manifest.UI.Actions = []string{"https://both.example.com"}, []string{syncwire.PluginUIActionMessage}
	d.chosenInAccount("2.0.0", commit, manifest, nil)
	d.account.set(func(a *fakeAccount) { a.down = server_svc.ErrServerUnreachable })

	spec := demoSpec("1.0.0")
	spec.Domains, spec.Actions = []string{"https://both.example.com", "https://bundled-only.example.com"}, []string{syncwire.PluginUIActionMessage, syncwire.PluginUIActionOpenLink}
	dir := t.TempDir()
	writeUIPluginDir(t, dir, spec)
	p, err := bundled.Pack(dir, "demo", "")
	require.NoError(t, err)
	d.start(p)

	surface := d.surface("demo")
	require.NotNil(t, surface)
	assert.Equal(t, "1.0.0", surface.Version)
	assert.Equal(t, []string{"https://both.example.com"}, surface.Domains)
	assert.Equal(t, []string{syncwire.PluginUIActionMessage}, surface.Actions)
}

// ── 更新 ────────────────────────────────────────────────────────────────────

// Given 预装的插件，When 官方来源连不上或还没有它，Then 检查更新说没有更新，不报错；发布新版之后按
// 普通插件更新，来源改为那个提交。
func TestBundled_UpdatesLikeAnyPluginOncePublished(t *testing.T) {
	ctx := context.Background()
	d := newBundledDesk(t)
	d.start(bundledDemo(t, "1.0.0"))
	syncID := d.plugin("demo").SyncID
	expectNone := func(t *testing.T) {
		t.Helper()
		preview, err := d.svc.PreviewUpdate(ctx, syncID)
		require.NoError(t, err)
		assert.False(t, preview.HasUpdate)
		view, err := d.svc.UpdatePlugin(ctx, syncID, "")
		require.NoError(t, err)
		assert.Equal(t, "1.0.0", view.Version)
	}
	expectNone(t)

	d.setOnline(true)
	runGit(t, d.official, "init", "-b", "main")
	runGit(t, d.official, "config", "user.email", "test@example.com")
	runGit(t, d.official, "config", "user.name", "Test")
	runGit(t, d.official, "commit", "--allow-empty", "-m", "no such plugin yet")
	expectNone(t)

	commit, _ := d.publish("2.0.0")
	preview, err := d.svc.PreviewUpdate(ctx, syncID)
	require.NoError(t, err)
	require.True(t, preview.HasUpdate)
	view, err := d.svc.UpdatePlugin(ctx, syncID, preview.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", view.Version)
	assert.Equal(t, commit, view.Source.Commit)
	assert.Empty(t, view.Source.SHA256, "附带版本的内容哈希不能留在别的版本上")
	assert.Equal(t, "<html>demo 2.0.0</html>", d.entry("demo"))

	d.setOnline(false)
	d.start(bundledDemo(t, "1.0.0"))
	assert.Equal(t, "<html>demo 2.0.0</html>", d.entry("demo"), "取到过的版本重启后仍用它")
	assert.Equal(t, "2.0.0", d.surface("demo").Version)
	stored, err := os.ReadDir(filepath.Join(d.dataDir, "plugins", "store", "demo"))
	require.NoError(t, err)
	require.Len(t, stored, 1, "用不到时不再解开附带的")
	assert.Equal(t, commit, stored[0].Name())
}
