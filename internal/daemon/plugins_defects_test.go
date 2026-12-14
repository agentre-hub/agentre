package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func encodeCagoSnapshot(t *testing.T, snap syncwire.EngineSnapshot) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"code": 0, "msg": "ok", "data": snap})
	require.NoError(t, err)
	return raw
}

func TestDaemonPlugins_DefectA_NonAuthoritativeSnapshotPreservesSecretsAndData(t *testing.T) {
	ctx := context.Background()

	newRig := func(t *testing.T, handler http.HandlerFunc) (*daemonPlugins, *state.State, *enginesnapshot.Manager, string) {
		t.Helper()
		dir := t.TempDir()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = srv.URL })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.SetPluginSecret("plg-1", "API_KEY", "secret-val"))
		require.NoError(t, st.Save())

		dataFile := filepath.Join(dir, "plugin-data", "plg-1", "state.txt")
		require.NoError(t, os.MkdirAll(filepath.Dir(dataFile), 0o755))
		require.NoError(t, os.WriteFile(dataFile, []byte("keep"), 0o600))

		gate := syncgate.New(st.AccountConnection)
		mgr := enginesnapshot.New(enginesnapshot.Options{
			State:       st,
			ServerURL:   func() string { return srv.URL },
			AccessToken: func() string { return "tok-1" },
			HTTPClient:  srv.Client(),
			Gate:        gate,
		})
		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        mgr,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })
		return dp, st, mgr, dataFile
	}

	t.Run("Given snapshot not pulled yet, When ReconcileSnapshot runs, Then secrets and data survive", func(t *testing.T) {
		dp, st, _, dataFile := newRig(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})
		dp.ReconcileSnapshot(ctx)

		val, ok := st.PluginSecret("plg-1", "API_KEY")
		assert.True(t, ok, "secret must survive before first snapshot pull")
		assert.Equal(t, "secret-val", val)
		_, err := os.Stat(dataFile)
		assert.NoError(t, err, "plugin-data must survive before first snapshot pull")
	})

	t.Run("Given sync version paused, When ReconcileSnapshot runs, Then secrets and data survive", func(t *testing.T) {
		var returnMismatch atomic.Bool
		dp, st, mgr, dataFile := newRig(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if returnMismatch.Load() {
				w.WriteHeader(http.StatusUpgradeRequired)
				_, _ = w.Write([]byte(`{"code":30506,"msg":"sync version mismatch","data":{"server_version":"9.9.9","client_version":"0.4.0"}}`))
				return
			}
			_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{
				Plugins: []syncwire.SnapshotPlugin{
					{
						SyncID: "plg-1",
						PluginPayload: syncwire.PluginPayload{
							Key:     "demo",
							Name:    "Demo",
							Enabled: true,
						},
					},
				},
			}))
		})

		require.NoError(t, mgr.Pull(ctx))
		dp.ReconcileSnapshot(ctx)

		// Trigger version mismatch pause on the next pull.
		returnMismatch.Store(true)
		err := mgr.Pull(ctx)
		require.Error(t, err)

		dp.ReconcileSnapshot(ctx)

		val, ok := st.PluginSecret("plg-1", "API_KEY")
		assert.True(t, ok, "secret must survive when sync version is paused")
		assert.Equal(t, "secret-val", val)
		_, statErr := os.Stat(dataFile)
		assert.NoError(t, statErr, "plugin-data must survive when sync version is paused")
	})

	t.Run("Given epoch changed before next pull, When ReconcileSnapshot runs, Then secrets and data survive", func(t *testing.T) {
		dp, st, mgr, dataFile := newRig(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{
				Plugins: []syncwire.SnapshotPlugin{
					{
						SyncID: "plg-1",
						PluginPayload: syncwire.PluginPayload{
							Key:     "demo",
							Name:    "Demo",
							Enabled: true,
						},
					},
				},
			}))
		})

		require.NoError(t, mgr.Pull(ctx))
		dp.ReconcileSnapshot(ctx)

		// Re-login same account bumps AccountConnection/epoch without pulling a new snapshot yet.
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-2"})

		dp.ReconcileSnapshot(ctx)

		val, ok := st.PluginSecret("plg-1", "API_KEY")
		assert.True(t, ok, "secret must survive when epoch changed before next pull")
		assert.Equal(t, "secret-val", val)
		_, statErr := os.Stat(dataFile)
		assert.NoError(t, statErr, "plugin-data must survive when epoch changed before next pull")
	})

	t.Run("Given authoritative empty snapshot, When ReconcileSnapshot runs, Then secrets and data are deleted", func(t *testing.T) {
		dp, st, mgr, dataFile := newRig(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{Plugins: []syncwire.SnapshotPlugin{}}))
		})

		require.NoError(t, mgr.Pull(ctx))
		dp.ReconcileSnapshot(ctx)

		_, ok := st.PluginSecret("plg-1", "API_KEY")
		assert.False(t, ok, "secret must be deleted on authoritative empty snapshot")
		_, statErr := os.Stat(dataFile)
		assert.True(t, os.IsNotExist(statErr), "plugin-data must be deleted on authoritative empty snapshot")
	})
}

const daemonPluginStdioHelperEnv = "AGENTRE_TEST_DAEMON_PLUGIN_STDIO_PIDFILE"

// TestHelperDaemonPluginStdio 是 Defect B 测试用的真实 MCP stdio 子进程入口。
func TestHelperDaemonPluginStdio(t *testing.T) {
	pidFile := os.Getenv(daemonPluginStdioHelperEnv)
	if pidFile == "" {
		return
	}
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // G703: 测试辅助子进程写临时目录
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-daemon-stdio", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "ping",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
	})
	_ = srv.Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0)
}

func stdioHelperSnapshotPlugin(t *testing.T, syncID, pidFile string) syncwire.SnapshotPlugin {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return syncwire.SnapshotPlugin{
		SyncID: syncID,
		PluginPayload: syncwire.PluginPayload{
			Key:     "stdio-helper",
			Name:    "Stdio Helper",
			Version: "1.0.0",
			Enabled: true,
			Source:  syncwire.PluginSourceRef{Type: "command"},
			Config:  map[string]string{daemonPluginStdioHelperEnv: pidFile},
			Manifest: syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{
						Name:    "main",
						Type:    pluginspec.ServerTypeStdio,
						Command: exe,
						Args:    []string{"-test.run=^TestHelperDaemonPluginStdio$"},
						EnvKeys: []string{daemonPluginStdioHelperEnv},
					},
				},
				Config: []syncwire.PluginConfigItem{
					{Key: daemonPluginStdioHelperEnv, Type: "string"},
				},
				Events: []string{"turn.ended"},
			},
		},
	}
}

func waitChildDead(t *testing.T, pid int) {
	t.Helper()
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) != nil
	}, 3*time.Second, 25*time.Millisecond, "child process %d must exit promptly", pid)
}

func readChildPID(t *testing.T, pidFile string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(pidFile) //nolint:gosec // G304: 读取测试临时目录内的 PID 文件
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || n <= 0 {
			return false
		}
		pid = n
		return true
	}, 5*time.Second, 20*time.Millisecond, "child process must write pid file")
	return pid
}

func TestDaemonPlugins_DefectB_LogoutAccountSwitchAndRevocationStopChildProcess(t *testing.T) {
	ctx := context.Background()

	t.Run("Given running stdio plugin, When state.Logout is called, Then child process exits at once", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "plugin.pid")
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{stdioHelperSnapshotPlugin(t, "plg-stdio", pidFile)})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        snap,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.ReconcileSnapshot(ctx)
		require.Eventually(t, func() bool {
			return dp.host.Status("plg-stdio").State == pluginhost.StateReady
		}, 5*time.Second, 25*time.Millisecond)
		pid := readChildPID(t, pidFile)
		require.NoError(t, syscall.Kill(pid, 0), "child must be alive before logout")

		// Logout without calling ReconcileSnapshot must stop the plugin child process immediately.
		st.Logout()
		waitChildDead(t, pid)
	})

	t.Run("Given running stdio plugin, When another account logs in, Then old child process exits at once", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "plugin.pid")
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{stdioHelperSnapshotPlugin(t, "plg-stdio", pidFile)})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        snap,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.ReconcileSnapshot(ctx)
		require.Eventually(t, func() bool {
			return dp.host.Status("plg-stdio").State == pluginhost.StateReady
		}, 5*time.Second, 25*time.Millisecond)
		pid := readChildPID(t, pidFile)
		require.NoError(t, syscall.Kill(pid, 0))

		// Switch to another account without waiting for a new snapshot.
		st.Login("acc-2", state.AccountCredential{AccessToken: "tok-2"})
		waitChildDead(t, pid)
	})

	t.Run("Given running stdio plugin on Daemon, When server permanently revokes credential, Then child process exits at once", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "plugin.pid")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case syncwire.PathEngineSnapshot:
				_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{
					Plugins: []syncwire.SnapshotPlugin{stdioHelperSnapshotPlugin(t, "plg-stdio", pidFile)},
				}))
			case "/v1/oauth/token/refresh":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"device revoked"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		d, err := New(Options{DataDir: dir, AccountServerURL: srv.URL})
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.plugins.Close(context.Background()) })

		d.state.Mutate(func(s *state.State) { s.AccountServerURL = srv.URL })
		d.state.Login("acc-1", state.AccountCredential{
			AccessToken:  "tok-1",
			RefreshToken: "ref-1",
		})
		require.NoError(t, d.state.Save())

		require.NoError(t, d.engineSnapshot.Pull(ctx))
		d.plugins.ReconcileSnapshot(ctx)
		require.Eventually(t, func() bool {
			return d.plugins.host.Status("plg-stdio").State == pluginhost.StateReady
		}, 5*time.Second, 25*time.Millisecond)
		pid := readChildPID(t, pidFile)
		require.NoError(t, syscall.Kill(pid, 0))

		// Server-side revocation via refresh endpoint returning invalid_grant.
		err = d.credRefresher.refreshNow(ctx)
		require.Error(t, err)
		waitChildDead(t, pid)
	})
}

func TestDaemonPlugins_DefectC_FirstTurnWaitsForFirstSnapshotWithinBudget(t *testing.T) {
	ctx := context.Background()

	t.Run("Given logged-in daemon before first snapshot, When BuildTurnMCP runs and snapshot arrives shortly after, Then it waits within budget and returns plugin MCP", func(t *testing.T) {
		dir := t.TempDir()
		mcpSrv := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{})
		t.Cleanup(mcpSrv.Close)

		snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{
				Plugins: []syncwire.SnapshotPlugin{
					{
						SyncID: "plg-http",
						PluginPayload: syncwire.PluginPayload{
							Key:          "demo",
							Name:         "Demo",
							Version:      "1.0.0",
							Enabled:      true,
							Source:       syncwire.PluginSourceRef{Type: "remote", URL: mcpSrv.URL},
							AgentSyncIDs: []string{"agent-1"},
							Manifest: syncwire.PluginManifest{
								Servers: []syncwire.PluginManifestServer{
									{Name: "main", Type: pluginspec.ServerTypeHTTP, URL: mcpSrv.URL},
								},
							},
						},
					},
				},
			}))
		}))
		t.Cleanup(snapSrv.Close)

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = snapSrv.URL })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		gate := syncgate.New(st.AccountConnection)
		var dp *daemonPlugins
		mgr := enginesnapshot.New(enginesnapshot.Options{
			State:       st,
			ServerURL:   func() string { return snapSrv.URL },
			AccessToken: func() string { return "tok-1" },
			HTTPClient:  snapSrv.Client(),
			Gate:        gate,
			OnApplied: func() {
				if dp != nil {
					dp.SyncSnapshotAsync()
				}
			},
		})
		dp = newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        mgr,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
			SettleTimeout:   3 * time.Second,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		go func() {
			time.Sleep(120 * time.Millisecond)
			_ = mgr.Pull(ctx)
		}()

		specs, _ := dp.BuildTurnMCP(ctx, plugingate.Session{
			AgentSyncID:        "agent-1",
			ConversationID:     "conv-first-turn",
			BackendSupportsMCP: true,
		})
		require.Len(t, specs, 1, "first turn must wait for initial snapshot and expose plugin MCP")
		assert.Equal(t, "plugin-demo", specs[0].Name)
	})

	t.Run("Given sync version is paused, When BuildTurnMCP runs, Then it does not wait", func(t *testing.T) {
		dir := t.TempDir()
		snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"code":30506,"msg":"sync version mismatch","data":{"server_version":"9.9.9","client_version":"0.4.0"}}`))
		}))
		defer snapSrv.Close()

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = snapSrv.URL })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		gate := syncgate.New(st.AccountConnection)
		mgr := enginesnapshot.New(enginesnapshot.Options{
			State:       st,
			ServerURL:   func() string { return snapSrv.URL },
			AccessToken: func() string { return "tok-1" },
			HTTPClient:  snapSrv.Client(),
			Gate:        gate,
		})
		require.Error(t, mgr.Pull(ctx))
		require.True(t, mgr.Paused())

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        mgr,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
			SettleTimeout:   2 * time.Second,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		start := time.Now()
		specs, _ := dp.BuildTurnMCP(ctx, plugingate.Session{
			AgentSyncID:        "agent-1",
			ConversationID:     "conv-paused",
			BackendSupportsMCP: true,
		})
		assert.Empty(t, specs)
		assert.Less(t, time.Since(start), 300*time.Millisecond, "must not wait when sync version is paused")
	})
}

func buildTestPluginArchive(t *testing.T, key, mcpURL string) ([]byte, string) {
	t.Helper()
	pluginJSON := `{"name":"` + key + `","version":"1.0.0","description":"test"}`
	mcpJSON := `{"mcpServers":{"main":{"type":"http","url":"` + mcpURL + `"}}}`

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeEntry := func(name, content string) {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}
		require.NoError(t, tw.WriteHeader(hdr))
		_, err := tw.Write([]byte(content))
		require.NoError(t, err)
	}
	writeEntry("plugin.json", pluginJSON)
	writeEntry("mcp.json", mcpJSON)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestDaemonPlugins_DefectD_AsyncFileFetchCacheHitWaitAndBackoffRetry(t *testing.T) {
	ctx := context.Background()

	t.Run("Given cached plugin and slow uncached plugin, When ReconcileSnapshot runs, Then cached applies immediately and first turn waits for fetching plugin", func(t *testing.T) {
		dir := t.TempDir()
		mcpSrv := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{})
		t.Cleanup(mcpSrv.Close)

		cachedArchive, cachedSHA := buildTestPluginArchive(t, "cached-plg", mcpSrv.URL)
		slowArchive, slowSHA := buildTestPluginArchive(t, "slow-plg", mcpSrv.URL)

		// Pre-populate cached-plg in local store.
		cachedDir := filepath.Join(dir, "plugins", "cached-plg", cachedSHA)
		require.NoError(t, os.MkdirAll(cachedDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(cachedDir, "plugin.json"), []byte(`{"name":"cached-plg","version":"1.0.0"}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(cachedDir, "mcp.json"), []byte(`{"mcpServers":{"main":{"type":"http","url":"`+mcpSrv.URL+`"}}}`), 0o644))
		_ = cachedArchive

		releaseSlow := make(chan struct{})
		slowStarted := make(chan struct{}, 1)
		archiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow.tar.gz" {
				select {
				case slowStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseSlow:
				case <-r.Context().Done():
					return
				}
				_, _ = w.Write(slowArchive)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(func() {
			select {
			case <-releaseSlow:
			default:
				close(releaseSlow)
			}
			archiveSrv.Close()
		})

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{
			{
				SyncID: "plg-slow",
				PluginPayload: syncwire.PluginPayload{
					Key:          "slow-plg",
					Name:         "Slow",
					Version:      "1.0.0",
					Enabled:      true,
					Source:       syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, Archive: archiveSrv.URL + "/slow.tar.gz", SHA256: slowSHA},
					AgentSyncIDs: []string{"agent-slow"},
				},
			},
			{
				SyncID: "plg-cached",
				PluginPayload: syncwire.PluginPayload{
					Key:          "cached-plg",
					Name:         "Cached",
					Version:      "1.0.0",
					Enabled:      true,
					Source:       syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, Archive: archiveSrv.URL + "/cached-never-called.tar.gz", SHA256: cachedSHA},
					AgentSyncIDs: []string{"agent-cached"},
				},
			},
		})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        snap,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
			StoreOpts:       []pluginstore.Option{pluginstore.WithAllowLoopbackHTTP(true), pluginstore.WithHTTPClient(archiveSrv.Client())},
			SettleTimeout:   3 * time.Second,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		start := time.Now()
		dp.ReconcileSnapshot(ctx)
		assert.Less(t, time.Since(start), 500*time.Millisecond, "ReconcileSnapshot must not block on slow uncached fetch")

		// Cached plugin must become ready even while slow-plg is blocked downloading.
		require.Eventually(t, func() bool {
			return dp.host.Status("plg-cached").State == pluginhost.StateReady
		}, 3*time.Second, 20*time.Millisecond)

		select {
		case <-slowStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("slow plugin fetch did not start in background")
		}

		// First turn for agent-slow must wait while slow-plg is being fetched.
		go func() {
			time.Sleep(100 * time.Millisecond)
			close(releaseSlow)
		}()
		specs, _ := dp.BuildTurnMCP(ctx, plugingate.Session{
			AgentSyncID:        "agent-slow",
			ConversationID:     "conv-slow",
			BackendSupportsMCP: true,
		})
		require.Len(t, specs, 1, "first turn must wait for background fetch to finish and expose plugin MCP")
		assert.Equal(t, "plugin-slow-plg", specs[0].Name)
	})

	t.Run("Given a failed fetch, When time passes without snapshot change, Then it retries with backoff and becomes ready", func(t *testing.T) {
		dir := t.TempDir()
		mcpSrv := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{})
		t.Cleanup(mcpSrv.Close)

		flakyArchive, flakySHA := buildTestPluginArchive(t, "flaky-plg", mcpSrv.URL)
		var attempts atomic.Int32
		archiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(flakyArchive)
		}))
		t.Cleanup(archiveSrv.Close)

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{
			{
				SyncID: "plg-flaky",
				PluginPayload: syncwire.PluginPayload{
					Key:     "flaky-plg",
					Name:    "Flaky",
					Version: "1.0.0",
					Enabled: true,
					Source:  syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, Archive: archiveSrv.URL + "/flaky.tar.gz", SHA256: flakySHA},
				},
			},
		})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        snap,
			FetchRetryBase:  30 * time.Millisecond,
			StoreOpts:       []pluginstore.Option{pluginstore.WithAllowLoopbackHTTP(true), pluginstore.WithHTTPClient(archiveSrv.Client())},
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.ReconcileSnapshot(ctx)

		require.Eventually(t, func() bool {
			return dp.host.Status("plg-flaky").State == pluginhost.StateReady
		}, 5*time.Second, 30*time.Millisecond, "failed fetch must retry with backoff and recover")
		assert.GreaterOrEqual(t, attempts.Load(), int32(2))
	})
}

func TestDaemonPlugins_DefectE_AccountWriteBackToolAllowAndBindPerson(t *testing.T) {
	ctx := context.Background()

	t.Run("Given server supports tool-allow and people endpoints, When Always and AddBoundPerson succeed, Then server receives requests (with 401 refresh) and local view + context push update immediately", func(t *testing.T) {
		dir := t.TempDir()
		pushedContexts := make(chan pluginevents.Context, 4)
		mcpSrv := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{
			onEventBatch: func(raw json.RawMessage) {
				var env struct {
					Context *pluginevents.Context `json:"context"`
				}
				if json.Unmarshal(raw, &env) == nil && env.Context != nil {
					select {
					case pushedContexts <- *env.Context:
					default:
					}
				}
			},
		})
		t.Cleanup(mcpSrv.Close)

		var allowCalls atomic.Int32
		var gotTool string
		var gotPerson struct {
			ExternalID string `json:"external_id"`
			Name       string `json:"name"`
			BoundAt    int64  `json:"bound_at"`
		}
		var currentTok atomic.Value
		currentTok.Store("tok-expired")

		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/devices/self/plugins/plg-chat/tool-allow":
				if allowCalls.Add(1) == 1 {
					assert.Equal(t, "Bearer tok-expired", r.Header.Get("Authorization"))
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				assert.Equal(t, "Bearer tok-fresh", r.Header.Get("Authorization"))
				var body struct {
					Tool string `json:"tool"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				gotTool = body.Tool
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
			case "/v1/devices/self/plugins/plg-chat/people":
				assert.Equal(t, "Bearer tok-fresh", r.Header.Get("Authorization"))
				require.NoError(t, json.NewDecoder(r.Body).Decode(&gotPerson))
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(apiSrv.Close)

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = apiSrv.URL })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-expired"})
		require.NoError(t, st.Save())

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{
			{
				SyncID: "plg-chat",
				PluginPayload: syncwire.PluginPayload{
					Key:          "telegram",
					Name:         "Telegram",
					Version:      "1.0.0",
					Enabled:      true,
					Source:       syncwire.PluginSourceRef{Type: "remote", URL: mcpSrv.URL},
					AgentSyncIDs: []string{"agent-1"},
					ToolModes:    map[string]string{"send_msg": "ask"},
					Manifest: syncwire.PluginManifest{
						Servers:   []syncwire.PluginManifestServer{{Name: "main", Type: pluginspec.ServerTypeHTTP, URL: mcpSrv.URL}},
						Events:    []string{"turn.ended"},
						Callbacks: []string{"reply"},
					},
					Link: &syncwire.PluginLink{
						Can:    syncwire.PluginLinkCapabilities{Reply: true},
						People: []syncwire.PluginBoundPerson{},
					},
				},
			},
		})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        snap,
			AccountWriter: &pluginAccountWriter{
				LoggedIn:  st.IsLoggedIn,
				ServerURL: func() string { return apiSrv.URL },
				AccessToken: func() string {
					return currentTok.Load().(string)
				},
				Refresh: func(context.Context) error {
					currentTok.Store("tok-fresh")
					return nil
				},
				HTTP: apiSrv.Client(),
				Gate: syncgate.New(st.AccountConnection),
			},
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.ReconcileSnapshot(ctx)
		require.Eventually(t, func() bool {
			return dp.host.Status("plg-chat").State == pluginhost.StateReady
		}, 3*time.Second, 20*time.Millisecond)

		// Drain initial ready context push.
		select {
		case <-pushedContexts:
		case <-time.After(2 * time.Second):
		}

		// 1. Always must succeed, refresh on 401, and immediately update local grant view.
		err = dp.persistAlways(ctx, "plg-chat", "send_msg")
		require.NoError(t, err)
		assert.Equal(t, "send_msg", gotTool)
		assert.Equal(t, int32(2), allowCalls.Load())
		grants, err := (&daemonPluginGrants{dp: dp, state: st, snapshot: snap}).ListGranted(ctx, "agent-1")
		require.NoError(t, err)
		require.Len(t, grants, 1)
		assert.Equal(t, "allow", grants[0].ToolModes["send_msg"])

		// 2. AddBoundPerson must succeed and immediately push updated people context to the plugin.
		err = dp.rpcHandlers.BindPersister.AddBoundPerson(ctx, "plg-chat", extidentity.Person{
			ExternalID: "tg-42",
			Name:       "Alice",
			BoundAt:    1700000000000,
		})
		require.NoError(t, err)
		assert.Equal(t, "tg-42", gotPerson.ExternalID)
		assert.Equal(t, "Alice", gotPerson.Name)
		assert.Equal(t, int64(1700000000000), gotPerson.BoundAt)

		select {
		case pushed := <-pushedContexts:
			require.Len(t, pushed.People, 1)
			assert.Equal(t, "tg-42", pushed.People[0].ExternalID)
			assert.Equal(t, "Alice", pushed.People[0].Name)
		case <-time.After(3 * time.Second):
			t.Fatal("expected immediate context push containing newly bound person")
		}
	})

	t.Run("Given old server 404 route vs business 404 vs 403, Then only old route 404 returns ErrPluginAccountWriteUnsupported", func(t *testing.T) {
		dir := t.TempDir()
		var mode atomic.Value
		mode.Store("old404")
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load().(string) {
			case "old404":
				http.NotFound(w, r)
			case "biz404":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":40401,"msg":"plugin not found or disabled"}`))
			case "forbidden":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":40301,"msg":"plugin not pinned to this device"}`))
			}
		}))
		t.Cleanup(apiSrv.Close)

		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = apiSrv.URL })
		st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
		require.NoError(t, st.Save())

		writer := &pluginAccountWriter{
			LoggedIn:    st.IsLoggedIn,
			ServerURL:   func() string { return apiSrv.URL },
			AccessToken: func() string { return "tok-1" },
			HTTP:        apiSrv.Client(),
			Gate:        syncgate.New(st.AccountConnection),
		}

		err = writer.SetToolAllow(ctx, "plg-1", "send_msg")
		assert.ErrorIs(t, err, ErrPluginAccountWriteUnsupported)

		mode.Store("biz404")
		err = writer.SetToolAllow(ctx, "plg-1", "send_msg")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrPluginAccountWriteUnsupported)

		mode.Store("forbidden")
		err = writer.AddBoundPerson(ctx, "plg-1", syncwire.PluginBindPersonRequest{ExternalID: "u1", Name: "Alice"})
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrPluginAccountWriteUnsupported)
	})
}

func TestDaemonPlugins_DefectF_EventAndContextCarryDisplayNamesOrEmptyWhenUnknown(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	received := make(chan struct {
		Events  []pluginevents.Event  `json:"events"`
		Context *pluginevents.Context `json:"context"`
	}, 8)
	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{
		onEventBatch: func(raw json.RawMessage) {
			var batch struct {
				Events  []pluginevents.Event  `json:"events"`
				Context *pluginevents.Context `json:"context"`
			}
			if json.Unmarshal(raw, &batch) == nil {
				select {
				case received <- batch:
				default:
				}
			}
		},
	})
	t.Cleanup(mcpSrv.Close)

	snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encodeCagoSnapshot(t, syncwire.EngineSnapshot{
			Members: []syncwire.SnapshotMember{
				{SyncID: "agent-known", Name: "Reviewer"},
				{SyncID: "agent-nameless", Name: ""},
			},
			Plugins: []syncwire.SnapshotPlugin{
				{
					SyncID: "plg-chat",
					PluginPayload: syncwire.PluginPayload{
						Key:     "telegram",
						Name:    "Telegram",
						Version: "1.0.0",
						Enabled: true,
						Source:  syncwire.PluginSourceRef{Type: "remote", URL: mcpSrv.URL},
						Manifest: syncwire.PluginManifest{
							Servers: []syncwire.PluginManifestServer{{Name: "main", Type: pluginspec.ServerTypeHTTP, URL: mcpSrv.URL}},
							Events:  []string{"turn.ended"},
						},
						Link: &syncwire.PluginLink{
							Events:             map[string]bool{"turn.ended": true},
							CreateAgentSyncIDs: []string{"agent-known", "agent-nameless", "agent-missing"},
							DefaultAgentSyncID: "agent-known",
							Can:                syncwire.PluginLinkCapabilities{Create: true},
						},
					},
				},
			},
		}))
	}))
	t.Cleanup(snapSrv.Close)

	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) { s.AccountServerURL = snapSrv.URL })
	st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
	require.NoError(t, st.Save())

	mgr := enginesnapshot.New(enginesnapshot.Options{
		State:       st,
		ServerURL:   func() string { return snapSrv.URL },
		AccessToken: func() string { return "tok-1" },
		HTTPClient:  snapSrv.Client(),
		Gate:        syncgate.New(st.AccountConnection),
	})
	require.NoError(t, mgr.Pull(ctx))

	var devName atomic.Value
	devName.Store("build-box-1")
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "sha256:self",
		DeviceName:      func() string { return devName.Load().(string) },
		State:           st,
		Snapshot:        mgr,
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	dp.ReconcileSnapshot(ctx)
	require.Eventually(t, func() bool {
		return dp.host.Status("plg-chat").State == pluginhost.StateReady
	}, 3*time.Second, 20*time.Millisecond)

	// 1. Context pushed to plugin must use SnapshotMember.Name and leave unknown names empty (not syncID).
	ctxGot, ok := dp.contextForPlugin("plg-chat")
	require.True(t, ok)
	require.Len(t, ctxGot.Agents, 3)
	assert.Equal(t, pluginevents.ContextAgent{SyncID: "agent-known", Name: "Reviewer"}, ctxGot.Agents[0])
	assert.Equal(t, pluginevents.ContextAgent{SyncID: "agent-nameless", Name: ""}, ctxGot.Agents[1])
	assert.Equal(t, pluginevents.ContextAgent{SyncID: "agent-missing", Name: ""}, ctxGot.Agents[2])
	require.NotNil(t, ctxGot.DefaultAgent)
	assert.Equal(t, pluginevents.ContextAgent{SyncID: "agent-known", Name: "Reviewer"}, *ctxGot.DefaultAgent)

	// 2. Published event must fill agent.name from SnapshotMember.Name and device.name from display name.
	dp.PublishEvent(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-1",
		TurnID:         "t-1",
		Agent:          &pluginevents.AgentRef{SyncID: "agent-known"},
	})
	var gotEv *pluginevents.Event
	require.Eventually(t, func() bool {
		select {
		case b := <-received:
			for i := range b.Events {
				if b.Events[i].Kind == pluginevents.KindTurnEnded {
					ev := b.Events[i]
					gotEv = &ev
					return true
				}
			}
		default:
		}
		return false
	}, 3*time.Second, 20*time.Millisecond)
	require.NotNil(t, gotEv)
	require.NotNil(t, gotEv.Agent)
	assert.Equal(t, "Reviewer", gotEv.Agent.Name)
	require.NotNil(t, gotEv.Device)
	assert.Equal(t, "sha256:self", gotEv.Device.Fingerprint)
	assert.Equal(t, "build-box-1", gotEv.Device.Name)

	// 3. When agent name and device name are unknown, leave name empty rather than falling back to id/fingerprint.
	devName.Store("")
	dp.PublishEvent(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-2",
		TurnID:         "t-2",
		Agent:          &pluginevents.AgentRef{SyncID: "agent-missing"},
	})
	var gotUnknown *pluginevents.Event
	require.Eventually(t, func() bool {
		select {
		case b := <-received:
			for i := range b.Events {
				if b.Events[i].ConversationID == "conv-2" {
					ev := b.Events[i]
					gotUnknown = &ev
					return true
				}
			}
		default:
		}
		return false
	}, 3*time.Second, 20*time.Millisecond)
	require.NotNil(t, gotUnknown)
	require.NotNil(t, gotUnknown.Agent)
	assert.Equal(t, "agent-missing", gotUnknown.Agent.SyncID)
	assert.Empty(t, gotUnknown.Agent.Name)
	require.NotNil(t, gotUnknown.Device)
	assert.Equal(t, "sha256:self", gotUnknown.Device.Fingerprint)
	assert.Empty(t, gotUnknown.Device.Name)
}

func TestDaemonPlugins_DefectG_ApprovalWaitingSummaryUsesCtlCommandAndCapsAt2KiB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	received := make(chan pluginevents.Event, 8)
	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{
		onEventBatch: func(raw json.RawMessage) {
			var batch struct {
				Events []pluginevents.Event `json:"events"`
			}
			if json.Unmarshal(raw, &batch) == nil {
				for _, ev := range batch.Events {
					if ev.Kind == pluginevents.KindSessionWaiting {
						select {
						case received <- ev:
						default:
						}
					}
				}
			}
		},
	})
	t.Cleanup(mcpSrv.Close)

	d, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.plugins.Close(context.Background()) })

	d.state.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
	d.state.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
	require.NoError(t, d.state.Save())

	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{
		{
			SyncID: "plg-watch",
			PluginPayload: syncwire.PluginPayload{
				Key:     "watcher",
				Name:    "Watcher",
				Version: "1.0.0",
				Enabled: true,
				Source:  syncwire.PluginSourceRef{Type: "remote", URL: mcpSrv.URL},
				Manifest: syncwire.PluginManifest{
					Servers: []syncwire.PluginManifestServer{{Name: "main", Type: pluginspec.ServerTypeHTTP, URL: mcpSrv.URL}},
					Events:  []string{"session.waiting"},
				},
				Link: &syncwire.PluginLink{
					Events: map[string]bool{"session.waiting": true},
				},
			},
		},
	})
	d.plugins.snapshot = snap
	d.plugins.ReconcileSnapshot(ctx)
	require.Eventually(t, func() bool {
		return d.plugins.host.Status("plg-watch").State == pluginhost.StateReady
	}, 3*time.Second, 20*time.Millisecond)

	// 1. ctl approval card should use human summary (CtlApprovalInput.Command) instead of raw JSON.
	d.plugins.MarkPendingOpen("conv-ctl", "req-ctl")
	ctlIn := transcriptblocks.CtlApprovalInput{
		Command: "agrctl update provider openai --enabled=false",
		Changes: []transcriptblocks.CtlApprovalChange{{Op: "update", Kind: "provider", Name: "openai"}},
	}
	d.onApprovalWaiting("conv-ctl", &transcriptblocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: "req-ctl",
		ToolName:  "ctl",
		ToolInput: ctlIn.ToolInput(),
		Status:    "pending",
	})
	select {
	case ev := <-received:
		require.NotNil(t, ev.Pending)
		assert.Equal(t, "agrctl update provider openai --enabled=false", ev.Pending.Summary)
	case <-time.After(3 * time.Second):
		t.Fatal("expected session.waiting event for ctl approval")
	}

	// 2. Oversized tool input must be capped at 2 KiB on a UTF-8 rune boundary.
	d.plugins.MarkPendingOpen("conv-huge", "req-huge")
	d.onApprovalWaiting("conv-huge", &transcriptblocks.ToolApprovalBlock{
		ToolKey:   "plugin",
		RequestID: "req-huge",
		ToolName:  "send_doc",
		ToolInput: map[string]any{"body": strings.Repeat("文档内容", 400)},
		Status:    "pending",
	})
	select {
	case ev := <-received:
		require.NotNil(t, ev.Pending)
		assert.LessOrEqual(t, len(ev.Pending.Summary), 2048)
		assert.True(t, utf8.ValidString(ev.Pending.Summary))
	case <-time.After(3 * time.Second):
		t.Fatal("expected session.waiting event for huge approval")
	}
}

func TestDaemonPlugins_DefectH_AuthoritativeSnapshotSweepsDiskLeftovers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Create on-disk files simulating plugins uninstalled while the daemon was stopped.
	mkFile := func(rel string) string {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		return p
	}
	activeStoreFile := mkFile("plugins/active-key/v1/plugin.json")
	orphanStoreFile := mkFile("plugins/orphan-key/v1/plugin.json")
	appStoreFile := mkFile("plugins/app-shared/v1/app.json")
	catalogFile := mkFile("plugins/_catalogs/index.json")
	activeDataFile := mkFile("plugin-data/plg-active/db.txt")
	orphanDataFile := mkFile("plugin-data/plg-orphan/db.txt")
	outsideFile := mkFile("outside.txt")

	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.invalid" })
	st.Login("acc-1", state.AccountCredential{AccessToken: "tok-1"})
	require.NoError(t, st.Save())

	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{
		{
			SyncID: "plg-active",
			PluginPayload: syncwire.PluginPayload{
				Key:     "active-key",
				Name:    "Active",
				Enabled: false,
			},
		},
	})

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "sha256:self",
		State:           st,
		Snapshot:        snap,
		StoreKeysInUse:  func() []string { return []string{"app-shared"} },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	// Fresh daemon has empty in-memory fetched map; authoritative snapshot must still sweep disk leftovers.
	dp.ReconcileSnapshot(ctx)

	_, err = os.Stat(orphanStoreFile)
	assert.True(t, os.IsNotExist(err), "orphan plugins/<key> must be swept after authoritative snapshot")
	_, err = os.Stat(orphanDataFile)
	assert.True(t, os.IsNotExist(err), "orphan plugin-data/<syncID> must be swept after authoritative snapshot")

	_, err = os.Stat(activeStoreFile)
	assert.NoError(t, err, "active plugins/<key> must survive")
	_, err = os.Stat(appStoreFile)
	assert.NoError(t, err, "StoreKeysInUse key must survive")
	_, err = os.Stat(activeDataFile)
	assert.NoError(t, err, "active plugin-data/<syncID> must survive")
	_, err = os.Stat(catalogFile)
	assert.NoError(t, err, "_catalogs must never be deleted")
	_, err = os.Stat(outsideFile)
	assert.NoError(t, err, "files outside plugin dirs must never be touched")
}

func TestDaemonPlugins_DefectI_BoundedNotifiedLRUAndCloseRace(t *testing.T) {
	t.Run("Given more than 2048 notified pairs, When recordNotified is called, Then LRU caps size at 2048 and evicts oldest", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        &fakePluginSnapshot{},
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		for i := range 2048 {
			dp.recordNotified("plg-1", "conv-"+strconv.Itoa(i))
		}
		// Touch conv-0 so conv-1 becomes the least recently used.
		dp.recordNotified("plg-1", "conv-0")
		for i := 2048; i < 2100; i++ {
			dp.recordNotified("plg-1", "conv-"+strconv.Itoa(i))
		}

		assert.Equal(t, 2048, dp.notifiedCount(), "notified must be bounded at 2048 pairs")
		assert.True(t, dp.wasNotified("plg-1", "conv-0"), "recently touched pair must survive LRU eviction")
		assert.False(t, dp.wasNotified("plg-1", "conv-1"), "oldest untouched pair must be evicted")
		assert.True(t, dp.wasNotified("plg-1", "conv-2099"), "newest pair must be present")
	})

	t.Run("Given concurrent pushContextAsync and SyncSnapshotAsync, When Close runs, Then no WaitGroup race or panic occurs", func(t *testing.T) {
		for range 50 {
			dir := t.TempDir()
			st, err := state.Load(dir)
			require.NoError(t, err)
			dp := newDaemonPlugins(daemonPluginsOptions{
				DataDir:         dir,
				SelfFingerprint: "sha256:self",
				State:           st,
				Snapshot:        &fakePluginSnapshot{},
			})

			start := make(chan struct{})
			done := make(chan struct{}, 2)
			go func() {
				<-start
				for range 20 {
					dp.pushContextAsync("plg-1")
				}
				done <- struct{}{}
			}()
			go func() {
				<-start
				for range 20 {
					dp.SyncSnapshotAsync()
				}
				done <- struct{}{}
			}()
			close(start)
			require.NoError(t, dp.Close(context.Background()))
			<-done
			<-done
		}
	})
}

func TestDaemonPlugins_LookupLocalStore_RejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	// 在 plugins/<key>/ 之外放置一个合法插件目录，验证恶意 commit/sha256 不能借路径穿越命中它。
	escapeDir := filepath.Join(dir, "escape-target")
	require.NoError(t, os.MkdirAll(escapeDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(escapeDir, "plugin.json"), []byte(`{
		"name": "escape-target",
		"version": "1.0.0",
		"mcpServers": {"main": {"command": "echo", "args": ["ok"]}}
	}`), 0o600))

	st, err := state.Load(dir)
	require.NoError(t, err)
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "sha256:self",
		State:           st,
		Snapshot:        &fakePluginSnapshot{},
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	cases := []struct {
		name string
		src  syncwire.PluginSourceRef
	}{
		{
			name: "git commit traversal",
			src:  syncwire.PluginSourceRef{Type: pluginstore.SourceTypeGit, Commit: "../../escape-target"},
		},
		{
			name: "index sha256 traversal",
			src:  syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, SHA256: "../../escape-target"},
		},
		{
			name: "non-hex git commit",
			src:  syncwire.PluginSourceRef{Type: pluginstore.SourceTypeGit, Commit: "not-a-valid-sha"},
		},
		{
			name: "short index sha256",
			src:  syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, SHA256: "deadbeef"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := dp.lookupLocalStore(syncwire.SnapshotPlugin{
				SyncID: "plg-escape",
				PluginPayload: syncwire.PluginPayload{
					Key:     "demo",
					Name:    "Demo",
					Enabled: true,
					Source:  tc.src,
				},
			})
			assert.False(t, ok, "lookupLocalStore must reject invalid or path-traversing revision")
		})
	}
}

func TestDaemonPlugins_LogoutAndAccountSwitch_ClearsPerAccountRuntimeState(t *testing.T) {
	t.Run("Given notified and pending state on account A, When logging out and logging into account B, Then account A state is cleared", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.test" })
		st.Login("acc-a", state.AccountCredential{AccessToken: "tok-a"})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        &fakePluginSnapshot{},
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.recordNotified("plg-1", "conv-a")
		dp.MarkPendingOpen("conv-a", "req-a")
		dp.mu.Lock()
		dp.snapshotWaitAfter = time.Now().Add(time.Minute)
		dp.mu.Unlock()

		st.Logout()
		st.Login("acc-b", state.AccountCredential{AccessToken: "tok-b"})

		assert.False(t, dp.WasNotified("plg-1", "conv-a"), "logout must clear notified pairs before another account logs in")
		assert.False(t, dp.isPendingOpen("conv-a", "req-a"), "logout must clear nativePending")
		dp.mu.Lock()
		waitAfter := dp.snapshotWaitAfter
		dp.mu.Unlock()
		assert.True(t, waitAfter.IsZero(), "logout must reset snapshotWaitAfter")
	})

	t.Run("Given notified and turn origin state on account A, When switching directly to account B, Then per-account state is cleared", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Mutate(func(s *state.State) { s.AccountServerURL = "https://example.test" })
		st.Login("acc-a", state.AccountCredential{AccessToken: "tok-a"})

		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "sha256:self",
			State:           st,
			Snapshot:        &fakePluginSnapshot{},
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.recordNotified("plg-1", "conv-a")
		dp.MarkPendingOpen("conv-a", "req-a")
		dp.NotePluginTurn("conv-a", "plg-1", "ext-1")

		st.Login("acc-b", state.AccountCredential{AccessToken: "tok-b"})

		assert.False(t, dp.WasNotified("plg-1", "conv-a"), "account switch must clear notified pairs")
		assert.False(t, dp.isPendingOpen("conv-a", "req-a"), "account switch must clear nativePending")
		assert.Nil(t, dp.turnOrigins.Lookup("conv-a"), "account switch must clear turnOrigins")
	})
}
