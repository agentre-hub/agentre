package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// bundledBox 是一台已登录账号、附带着 demo 1.0.0 的 agentred；官方来源仓库在本机，可以连不上。
type bundledBox struct {
	t                      *testing.T
	dir, official, online  string
	netLog, git, commit    string
	snap                   *fakePluginSnapshot
	plugin                 bundled.Plugin
	manifest, manifestNext syncwire.PluginManifest
	dp                     *daemonPlugins
}

func writeDemoPlugin(t *testing.T, dir, version string) syncwire.PluginManifest {
	t.Helper()
	for rel, body := range map[string]string{
		"plugin.json":          `{"name":"demo","version":"` + version + `"}`,
		"skills/draw/SKILL.md": "---\nname: draw\ndescription: Draw " + version + "\n---\nbody " + version,
	} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	parsed, _, err := pluginspec.ParsePlugin(dir)
	require.NoError(t, err)
	return pluginspec.Normalize(parsed)
}

func newBundledBox(t *testing.T) *bundledBox {
	t.Helper()
	root := t.TempDir()
	b := &bundledBox{
		t: t, dir: filepath.Join(root, "data"), official: filepath.Join(root, "official"),
		online: filepath.Join(root, "online"), netLog: filepath.Join(root, "net.log"), git: filepath.Join(root, "git"),
		snap: &fakePluginSnapshot{},
	}
	require.NoError(t, os.MkdirAll(b.dir, 0o750))
	src := t.TempDir()
	b.manifest = writeDemoPlugin(t, src, "1.0.0")
	var err error
	b.plugin, err = bundled.Pack(src, "demo", "")
	require.NoError(t, err)

	gitBin, err := exec.LookPath("git")
	require.NoError(t, err)
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> '%s'\n[ -f '%s.hang' ] && exec sleep 30\n[ -f '%s' ] || { echo 'could not resolve host' >&2; exit 128; }\n"+
		"exec '%s' -c 'url.file://%s.insteadOf=%s' \"$@\"\n", b.netLog, b.online, b.online, gitBin, b.official, pluginspec.OfficialSourceURL)
	require.NoError(t, os.WriteFile(b.git, []byte(script), 0o700))

	b.manifestNext = writeDemoPlugin(t, filepath.Join(b.official, "demo"), "2.0.0")
	run := func(args ...string) string {
		cmd := exec.Command(gitBin, args...) //nolint:gosec // G204: 测试自己的仓库
		cmd.Dir = b.official
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	run("add", ".")
	run("commit", "-m", "2.0.0")
	b.commit = run("rev-parse", "HEAD")
	return b
}

// start 启动 agentred，账号里只有给出的这些插件。
func (b *bundledBox) start(plugins ...syncwire.SnapshotPlugin) {
	b.t.Helper()
	b.snap.Set(plugins)
	b.dp = newDaemonPlugins(daemonPluginsOptions{
		DataDir: b.dir, SelfFingerprint: "sha256:self", State: loggedInPluginState(b.t, b.dir), Snapshot: b.snap,
		GatewayURL: func() string { return "http://127.0.0.1:28888" }, Bundled: []bundled.Plugin{b.plugin},
		FetchRetryBase: 10 * time.Millisecond, FetchRetryMax: 50 * time.Millisecond,
		StoreOpts: []pluginstore.Option{pluginstore.WithGitBinary(b.git), pluginstore.WithAllowFileGit(true)},
	})
	b.t.Cleanup(func() { _ = b.dp.Close(context.Background()) })
	b.dp.ReconcileSnapshot(context.Background())
}

func (b *bundledBox) chosen(edit func(*syncwire.SnapshotPlugin)) syncwire.SnapshotPlugin {
	sp := syncwire.SnapshotPlugin{SyncID: bundled.SyncID("demo"), PluginPayload: syncwire.PluginPayload{
		Key: "demo", Name: "Demo", Version: "2.0.0", Enabled: true, AutoGrant: true, Manifest: b.manifestNext,
		Source: syncwire.PluginSourceRef{
			Type: syncwire.PluginSourceGit, URL: pluginspec.OfficialSourceURL, Path: "demo", Commit: b.commit,
		},
	}}
	if edit != nil {
		edit(&sp)
	}
	return sp
}

func (b *bundledBox) skills() string {
	return b.dp.SkillsPrompt(context.Background(), plugingate.Session{
		AgentSyncID: "agent-1", ConversationID: "conv-" + time.Now().String(), BackendSupportsMCP: true,
		SkillsRoute: capability.PluginSkillsRouteSystemPrompt,
	})
}

func (b *bundledBox) network() string {
	raw, _ := os.ReadFile(b.netLog)
	return string(raw)
}

// Given 账号里的版本与附带的内容相同，When 离线的 agentred 第一次启动，Then 直接可用，不联网。
func TestDaemonPlugins_BundledVersionIsUsedOffline(t *testing.T) {
	b := newBundledBox(t)
	b.start(b.chosen(func(sp *syncwire.SnapshotPlugin) {
		sp.Version, sp.Manifest, sp.Source = "1.0.0", b.manifest, b.plugin.Source()
	}))
	assert.Contains(t, b.skills(), "Draw 1.0.0")
	body, err := b.dp.host.ReadSkill(bundled.SyncID("demo"), "draw", "")
	require.NoError(t, err)
	assert.Contains(t, body, "body 1.0.0")
	assert.Empty(t, b.network())
}

// Given 账号里的版本一直取不到，Then 先用附带的，不上报出错；取到之后换过去，附带的那份随旧版本
// 一起清掉。
func TestDaemonPlugins_BundledStandsInUntilTheChosenVersionArrives(t *testing.T) {
	b := newBundledBox(t)
	b.start(b.chosen(nil))
	require.Eventually(t, func() bool { return b.network() != "" }, 5*time.Second, 5*time.Millisecond)

	assert.Contains(t, b.skills(), "Draw 1.0.0")
	for range 20 {
		facts := b.dp.DeviceFactsPlugins()
		require.Len(t, facts, 1)
		assert.Equal(t, syncwire.PluginStateReady, facts[0].State)
		assert.Empty(t, facts[0].Reason)
		assert.Equal(t, "1.0.0", facts[0].Version, "如实报告在跑的版本")
		time.Sleep(5 * time.Millisecond)
	}

	require.NoError(t, os.WriteFile(b.online, nil, 0o600))
	require.Eventually(t, func() bool {
		return b.dp.host.Status(bundled.SyncID("demo")).Version == "2.0.0"
	}, 10*time.Second, 20*time.Millisecond)
	assert.Contains(t, b.skills(), "Draw 2.0.0")
	require.Eventually(t, func() bool {
		stored, err := os.ReadDir(filepath.Join(b.dir, "plugins", "demo"))
		return err == nil && len(stored) == 1 && stored[0].Name() == b.commit
	}, 5*time.Second, 20*time.Millisecond)
}

// Given 下载卡着不动，Then 首轮不等它：附带的已经可用。
func TestDaemonPlugins_BundledStandInDoesNotWaitForTheDownload(t *testing.T) {
	b := newBundledBox(t)
	require.NoError(t, os.WriteFile(b.online+".hang", nil, 0o600))
	b.start(b.chosen(nil))
	started := time.Now()
	assert.Contains(t, b.skills(), "Draw 1.0.0")
	assert.Less(t, time.Since(started), 2*time.Second)
	assert.True(t, b.dp.isPluginFetching(bundled.SyncID("demo")))
}

// Given 官方来源还没有发布的版本（没有提交），Then 用附带的，不去反复联网。
func TestDaemonPlugins_BundledStandsInForAnUnpublishedVersion(t *testing.T) {
	b := newBundledBox(t)
	b.start(b.chosen(func(sp *syncwire.SnapshotPlugin) {
		sp.Source.Commit, sp.Source.SHA256 = "", strings.Repeat("a", 64)
	}))
	assert.Contains(t, b.skills(), "Draw 1.0.0")
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, b.network())
	facts := b.dp.DeviceFactsPlugins()
	require.Len(t, facts, 1)
	assert.Equal(t, syncwire.PluginStateReady, facts[0].State)
	assert.Empty(t, facts[0].Reason)
}

// 停用、卸载的插件，以及别的来源里标识相同的插件，都不由附带的顶上。
func TestDaemonPlugins_BundledNeverStandsInForAnythingElse(t *testing.T) {
	for name, edit := range map[string]func(*syncwire.SnapshotPlugin){
		"disabled":       func(sp *syncwire.SnapshotPlugin) { sp.Enabled = false },
		"another source": func(sp *syncwire.SnapshotPlugin) { sp.Source.URL = "https://example.com/someone/extensions" },
		"another path":   func(sp *syncwire.SnapshotPlugin) { sp.Source.Path = "forks/demo" },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBundledBox(t)
			b.start(b.chosen(edit))
			assert.Empty(t, b.skills())
			assert.NotEqual(t, pluginhost.StateReady, b.dp.host.Status(bundled.SyncID("demo")).State)
		})
	}
	t.Run("uninstalled", func(t *testing.T) {
		b := newBundledBox(t)
		b.start()
		assert.Empty(t, b.skills())
		assert.Empty(t, b.dp.host.Statuses())
		_, err := os.Stat(filepath.Join(b.dir, "plugins", "demo"))
		assert.True(t, os.IsNotExist(err))
	})
}

// 生产装配带上了随程序附带的全部插件。
func TestNew_CarriesTheBundledPlugins(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	require.NotEmpty(t, bundled.Plugins())
	assert.Len(t, d.plugins.bundled, len(bundled.Plugins()))
}
