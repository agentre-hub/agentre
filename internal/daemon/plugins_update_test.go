package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func loggedInPluginState(t *testing.T, dir string) *state.State {
	t.Helper()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
	st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
	require.NoError(t, st.Save())
	return st
}

func TestDaemonPlugins_KeepsOldVersionUntouchedWhileNewOneDownloads(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{})
	t.Cleanup(mcpSrv.Close)

	// Given 1.0.0 已在本机运行,2.0.0 的文件还在路上。
	_, oldSHA := buildTestPluginArchive(t, "demo", mcpSrv.URL)
	newArchive, newSHA := buildTestPluginArchive(t, "demo", mcpSrv.URL+"/")
	require.NotEqual(t, oldSHA, newSHA)
	oldDir := filepath.Join(dir, "plugins", "demo", oldSHA)
	require.NoError(t, os.MkdirAll(oldDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDir, "plugin.json"), []byte(`{"name":"demo","version":"1.0.0"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(oldDir, "mcp.json"), []byte(`{"mcpServers":{"main":{"type":"http","url":"`+mcpSrv.URL+`"}}}`), 0o600))

	release := make(chan struct{})
	archiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			_, _ = w.Write(newArchive)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(archiveSrv.Close)

	plugin := func(version, sha string) syncwire.SnapshotPlugin {
		return syncwire.SnapshotPlugin{SyncID: "plg-demo", PluginPayload: syncwire.PluginPayload{
			Key: "demo", Name: "Demo", Version: version, Enabled: true,
			Source:       syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, Archive: archiveSrv.URL + "/demo.tar.gz", SHA256: sha},
			AgentSyncIDs: []string{"agent-1"},
		}}
	}
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{plugin("1.0.0", oldSHA)})
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir: dir, SelfFingerprint: "sha256:self", State: loggedInPluginState(t, dir), Snapshot: snap,
		StoreOpts: []pluginstore.Option{pluginstore.WithAllowLoopbackHTTP(true), pluginstore.WithHTTPClient(archiveSrv.Client())},
	})
	t.Cleanup(func() { _ = dp.Close(ctx) })
	dp.ReconcileSnapshot(ctx)
	ready := func(version string) func() bool {
		return func() bool {
			st := dp.host.Status("plg-demo")
			return st.State == pluginhost.StateReady && st.Version == version
		}
	}
	require.Eventually(t, ready("1.0.0"), 3*time.Second, 10*time.Millisecond)

	// When 账号里更新到 2.0.0,文件还没取到。
	snap.Set([]syncwire.SnapshotPlugin{plugin("2.0.0", newSHA)})
	dp.ReconcileSnapshot(ctx)

	// Then 旧版原样继续:不重启、版本号如实是 1.0.0、旧文件还在。
	assert.Never(t, func() bool { return !ready("1.0.0")() }, 200*time.Millisecond, 5*time.Millisecond)
	assert.DirExists(t, oldDir)

	// When 新版取到,Then 切到新版并清掉旧版本目录。
	close(release)
	require.Eventually(t, ready("2.0.0"), 5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		_, err := os.Stat(oldDir)
		return os.IsNotExist(err)
	}, 3*time.Second, 10*time.Millisecond)
	assert.DirExists(t, filepath.Join(dir, "plugins", "demo", newSHA))
}

func TestDaemonPlugins_WaitsForFirstSnapshotOnlyOnceWhenServerIsUnreachable(t *testing.T) {
	// Given 已登录但账号服务端连不上,一份快照都没拿到过。
	ctx := context.Background()
	dir := t.TempDir()
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir: dir, SelfFingerprint: "sha256:self", State: loggedInPluginState(t, dir),
		Snapshot: &neverPulledSnapshot{}, SettleTimeout: 150 * time.Millisecond,
	})
	t.Cleanup(func() { _ = dp.Close(ctx) })
	turn := func() time.Duration {
		start := time.Now()
		dp.BuildTurnMCP(ctx, plugingate.Session{AgentSyncID: "agent-1", ConversationID: "c", BackendSupportsMCP: true})
		return time.Since(start)
	}

	// When 连着来两轮,Then 第一轮等满预算,第二轮不再等。
	assert.GreaterOrEqual(t, turn(), 140*time.Millisecond)
	assert.Less(t, turn(), 100*time.Millisecond)
}

type neverPulledSnapshot struct{ fakePluginSnapshot }

func (*neverPulledSnapshot) Plugins() ([]syncwire.SnapshotPlugin, bool) { return nil, false }

func TestDaemonPlugins_LocalWriteBackSurvivesReconcileWithOlderSnapshot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(apiSrv.Close)
	st := loggedInPluginState(t, dir)
	def := syncwire.SnapshotPlugin{SyncID: "plg-1", PluginPayload: syncwire.PluginPayload{
		Key: "demo", Name: "Demo", Version: "1.0.0", AgentSyncIDs: []string{"agent-1"},
		Source: syncwire.PluginSourceRef{Type: "remote"}, ToolModes: map[string]string{"write": "ask"},
	}}
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{def})
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir: dir, SelfFingerprint: "sha256:self", State: st, Snapshot: snap,
		AccountWriter: &pluginAccountWriter{
			LoggedIn: st.IsLoggedIn, ServerURL: func() string { return apiSrv.URL },
			AccessToken: func() string { return "tok" }, HTTP: apiSrv.Client(),
		},
	})
	t.Cleanup(func() { _ = dp.Close(ctx) })
	require.NoError(t, dp.persistAlways(ctx, "plg-1", "write"))
	mode := func() string {
		sp, ok := dp.resolvePluginWithOverlay("plg-1")
		require.True(t, ok)
		return sp.ToolModes["write"]
	}

	// When 取文件完成等原因用写回之前的快照又收敛了一次,Then 刚点的「以后都允许」仍然有效。
	dp.ReconcileSnapshot(ctx)
	assert.Equal(t, "allow", mode())

	// When 新快照带上了它,之后用户又在账号里改回「询问」,Then 以账号为准。
	def.ToolModes = map[string]string{"write": "allow"}
	snap.Set([]syncwire.SnapshotPlugin{def})
	dp.ReconcileSnapshot(ctx)
	def.ToolModes = map[string]string{"write": "ask"}
	snap.Set([]syncwire.SnapshotPlugin{def})
	dp.ReconcileSnapshot(ctx)
	assert.Equal(t, "ask", mode())
}
