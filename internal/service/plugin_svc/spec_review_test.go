package plugin_svc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func newMultiToolMCPHTTPServer(t *testing.T, tools []string) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-mcp", Version: "1.0.0"}, nil)
	for _, name := range tools {
		toolName := name
		srv.AddTool(&mcp.Tool{
			Name:        toolName,
			Description: "tool " + toolName,
			InputSchema: map[string]any{"type": "object"},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "ok:" + toolName}},
			}, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})
	return httptest.NewServer(handler)
}

func TestUpdatePlugin_IndexSourceUpdatesArchiveURLAndRemovesDisappearedTools(t *testing.T) {
	ctx := context.Background()
	mcpV1 := newMultiToolMCPHTTPServer(t, []string{"keep_tool", "old_tool"})
	defer mcpV1.Close()
	mcpV2 := newMultiToolMCPHTTPServer(t, []string{"keep_tool", "new_tool"})
	defer mcpV2.Close()

	v1Tar, sha1 := buildPluginTarGz(t, "idx-plug", "1.0.0", mcpV1.URL)
	v2Tar, sha2 := buildPluginTarGz(t, "idx-plug", "2.0.0", mcpV2.URL)

	var srvURL string
	var serveV2 atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			w.Header().Set("Content-Type", "application/json")
			if serveV2.Load() {
				_, _ = w.Write([]byte(`{"plugins":[{"id":"idx-plug","archive":"` + srvURL + `/v2.tar.gz","sha256":"` + sha2 + `","version":"2.0.0"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"plugins":[{"id":"idx-plug","archive":"` + srvURL + `/v1.tar.gz","sha256":"` + sha1 + `","version":"1.0.0"}]}`))
			}
		case "/v1.tar.gz":
			_, _ = w.Write(v1Tar)
		case "/v2.tar.gz":
			_, _ = w.Write(v2Tar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	dataDir := t.TempDir()
	repo := newMemPluginRepo()
	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithHTTPClient(srv.Client()))
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  dataDir,
		Store:    store,
	})
	defer func() { _ = svc.Close(ctx) }()

	// 安装 v1 并给 keep_tool 和 old_tool 设置权限。
	installed, err := svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{
		Item: plugin_svc.MarketCatalogItemView{
			Kind: "plugin",
			Key:  "idx-plug",
			SourceSpec: plugin_svc.PluginOriginView{
				Type:    syncwire.PluginSourceIndex,
				URL:     srv.URL + "/index.json",
				Archive: srv.URL + "/v1.tar.gz",
				SHA256:  sha1,
			},
		},
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, installed.SyncID)
		return v != nil && len(v.Devices) > 0 && v.Devices[0].State == "ready"
	}, 3*time.Second, 10*time.Millisecond)

	_, err = svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{
		ToolModes: map[string]string{
			"keep_tool": "allow",
			"old_tool":  "allow",
		},
	})
	require.NoError(t, err)

	// 切到 v2 并执行更新。
	serveV2.Store(true)
	preview, err := svc.PreviewUpdate(ctx, installed.SyncID)
	require.NoError(t, err)
	require.True(t, preview.HasUpdate)

	updated, err := svc.UpdatePlugin(ctx, installed.SyncID, preview.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", updated.Version)

	// 1) index 来源更新必须同时更新 archive 与 sha256，不能保留旧 archive 导致其他设备校验失败。
	row, err := repo.FindBySyncID(ctx, installed.SyncID)
	require.NoError(t, err)
	src, err := row.GetSource()
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/v2.tar.gz", src.Archive)
	assert.Equal(t, sha2, src.SHA256)

	// 2) 新版连上后保留已有工具权限（keep_tool），移除已消失的工具（old_tool）。
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, installed.SyncID)
		if v == nil || len(v.Devices) == 0 || v.Devices[0].State != "ready" || v.Devices[0].Version != "2.0.0" {
			return false
		}
		_, hasOld := v.ToolModes["old_tool"]
		return v.ToolModes["keep_tool"] == "allow" && !hasOld
	}, 3*time.Second, 20*time.Millisecond)
}

func TestUpdateFailure_KeepsOldVersionAndReportsFailureReason(t *testing.T) {
	ctx := context.Background()
	mcpSrv := newFakeMCPHTTPServer(t, "tar_tool")
	defer mcpSrv.Close()
	v1, sha1 := buildPluginTarGz(t, "fail-upd", "1.0.0", mcpSrv.URL)
	_, sha2 := buildPluginTarGz(t, "fail-upd", "2.0.0", mcpSrv.URL)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2.tar.gz" {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write(v1)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{SyncID: "plg-fail-upd", Key: "fail-upd", Name: "Fail Update", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, row.SetSource(plugin_entity.Source{
		Type: syncwire.PluginSourceIndex, URL: srv.URL + "/index.json", Archive: srv.URL + "/v1.tar.gz", SHA256: sha1,
	}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpSrv.URL}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(ctx, row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:        repo,
		Keychain:       keychain.NewMemory(),
		DataDir:        dataDir,
		Store:          pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowLoopbackHTTP(true)),
		FetchRetryBase: time.Hour,
	})
	defer func() { _ = svc.Close(ctx) }()

	svc.OnSyncApplied(ctx, []string{syncwire.KindPlugin})
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, "plg-fail-upd")
		return v != nil && len(v.Devices) > 0 && v.Devices[0].State == "ready"
	}, 3*time.Second, 10*time.Millisecond)

	// 同步切到 v2，但 v2 下载失败：本机必须继续运行 1.0.0（ready），并上报更新失败原因。
	row.Version = "2.0.0"
	require.NoError(t, row.SetSource(plugin_entity.Source{
		Type: syncwire.PluginSourceIndex, URL: srv.URL + "/index.json", Archive: srv.URL + "/v2.tar.gz", SHA256: sha2,
	}))
	require.NoError(t, repo.Update(ctx, row))
	svc.OnSyncApplied(ctx, []string{syncwire.KindPlugin})

	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, "plg-fail-upd")
		return v != nil && len(v.Devices) > 0 && v.Devices[0].Reason != ""
	}, 3*time.Second, 15*time.Millisecond)

	v, err := svc.GetPlugin(ctx, "plg-fail-upd")
	require.NoError(t, err)
	assert.Equal(t, "ready", v.Devices[0].State)
	assert.Equal(t, "1.0.0", v.Devices[0].Version)
	assert.NotEmpty(t, v.Devices[0].Reason)
	assert.NotEmpty(t, v.Devices[0].ReasonCode)

	facts := svc.DeviceFactsPlugins(ctx)
	require.Len(t, facts, 1)
	assert.Equal(t, syncwire.PluginStateReady, facts[0].State)
	assert.Equal(t, "1.0.0", facts[0].Version)
	assert.NotEmpty(t, facts[0].Reason)

	// 远端设备在 ready 状态下附带更新失败 reason 时，ReasonCodeForStatus 也应返回稳定原因码。
	rc, _ := plugin_svc.ReasonCodeForStatus("ready", "download failed: status 502", true)
	assert.NotEmpty(t, rc)
}

func TestFetchMissingGitRuntime_ReportsMissingRuntimeState(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{SyncID: "plg-nogit", Key: "nogit", Name: "NoGit", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, row.SetSource(plugin_entity.Source{
		Type:   syncwire.PluginSourceGit,
		URL:    "https://github.com/example/nogit",
		Commit: "1111111111111111111111111111111111111111",
	}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(ctx, row))

	store := pluginstore.New(
		filepath.Join(dataDir, "plugins", "store"),
		pluginstore.WithGitBinary("definitely-nonexistent-git-binary-xyz"),
	)
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:        repo,
		Keychain:       keychain.NewMemory(),
		DataDir:        dataDir,
		Store:          store,
		FetchRetryBase: time.Hour,
	})
	defer func() { _ = svc.Close(ctx) }()

	svc.OnSyncApplied(ctx, []string{syncwire.KindPlugin})
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, "plg-nogit")
		return v != nil && len(v.Devices) > 0 && v.Devices[0].ReasonCode == plugin_svc.ReasonPluginMissingRuntime
	}, 3*time.Second, 15*time.Millisecond)

	v, err := svc.GetPlugin(ctx, "plg-nogit")
	require.NoError(t, err)
	assert.Equal(t, "missing_runtime", v.Devices[0].State)
	assert.Equal(t, "git", v.Devices[0].MissingCommand)

	facts := svc.DeviceFactsPlugins(ctx)
	require.Len(t, facts, 1)
	assert.Equal(t, syncwire.PluginStateMissingRuntime, facts[0].State)
}

type memSourceRepo struct {
	mu     sync.RWMutex
	nextID int64
	rows   map[string]*plugin_entity.PluginSource
}

func newMemSourceRepo() *memSourceRepo {
	return &memSourceRepo{nextID: 1, rows: make(map[string]*plugin_entity.PluginSource)}
}

func (r *memSourceRepo) Create(_ context.Context, s *plugin_entity.PluginSource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *s
	if cp.ID == 0 {
		cp.ID = r.nextID
		r.nextID++
	}
	cp.EnsureSyncID()
	s.ID = cp.ID
	s.SyncID = cp.SyncID
	r.rows[cp.SyncID] = &cp
	return nil
}

func (r *memSourceRepo) Update(_ context.Context, s *plugin_entity.PluginSource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *s
	r.rows[cp.SyncID] = &cp
	return nil
}

func (r *memSourceRepo) Find(_ context.Context, id int64) (*plugin_entity.PluginSource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, row := range r.rows {
		if row.ID == id {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memSourceRepo) FindBySyncID(_ context.Context, syncID string) (*plugin_entity.PluginSource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	row, ok := r.rows[syncID]
	if !ok {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (r *memSourceRepo) List(_ context.Context) ([]*plugin_entity.PluginSource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*plugin_entity.PluginSource, 0, len(r.rows))
	for _, row := range r.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memSourceRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, row := range r.rows {
		if row.ID == id {
			delete(r.rows, k)
		}
	}
	return nil
}

func TestAddSource_RejectsInvalidURLAndAcceptsGitOrHTTPSJSON(t *testing.T) {
	ctx := context.Background()
	sourcesRepo := newMemSourceRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  newMemPluginRepo(),
		Sources:  sourcesRepo,
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
	})
	defer func() { _ = svc.Close(ctx) }()

	_, err := svc.AddSource(ctx, plugin_svc.AddSourceInput{URL: "ftp://example.com/index.json"})
	require.Error(t, err)
	assert.Equal(t, plugin_svc.ReasonCatalogInvalidSource, plugin_svc.ReasonCodeOf(err))

	_, err = svc.AddSource(ctx, plugin_svc.AddSourceInput{URL: "http://example.com/index.json"})
	require.Error(t, err)
	assert.Equal(t, plugin_svc.ReasonCatalogInvalidSource, plugin_svc.ReasonCodeOf(err))

	ok1, err := svc.AddSource(ctx, plugin_svc.AddSourceInput{URL: "https://example.com/index.json"})
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/index.json", ok1.URL)

	ok2, err := svc.AddSource(ctx, plugin_svc.AddSourceInput{URL: "https://github.com/org/repo", Ref: "main"})
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/org/repo", ok2.URL)
}

func TestGetCatalog_ShowsExpiredCacheImmediatelyRefreshesInBackgroundAndPropagatesTools(t *testing.T) {
	ctx := context.Background()
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	var (
		mu       sync.Mutex
		now      = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		version  = "1.0.0"
		gate     = make(chan struct{})
		gateNext atomic.Bool
	)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gateNext.Load() {
			<-gate
		}
		mu.Lock()
		ver := version
		mu.Unlock()
		sha := shaA
		if ver == "2.0.0" {
			sha = shaB
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
  "plugins": [{
    "id": "cat-plug",
    "archive": "https://example.com/cat-plug.tar.gz",
    "sha256": "` + sha + `",
    "display_name": "Cat Plug",
    "version": "` + ver + `",
    "tools": [{"name": "list_items", "description": "List items", "read_only": true}]
  }]
}`))
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	store := pluginstore.New(
		filepath.Join(dataDir, "plugins", "store"),
		pluginstore.WithAllowLoopbackHTTP(true),
		pluginstore.WithClock(clock),
	)
	changed := make(chan struct{}, 8)
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:           newMemPluginRepo(),
		Keychain:          keychain.NewMemory(),
		DataDir:           dataDir,
		Store:             store,
		OfficialSourceURL: srv.URL + "/index.json",
		EmitChanged: func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 1) 首次冷缓存同步拉取并校验工具列表透传。
	first, err := svc.GetCatalog(ctx, false)
	require.NoError(t, err)
	require.Len(t, first.Items, 1)
	assert.Equal(t, "1.0.0", first.Items[0].Version)
	require.Len(t, first.Items[0].Tools, 1)
	assert.Equal(t, "list_items", first.Items[0].Tools[0].Name)
	assert.True(t, first.Items[0].Tools[0].ReadOnly)

	// 2) 超过 1 小时后再次调用 GetCatalog(false)：上游阻塞时必须立刻返回旧缓存，不能卡住调用方。
	mu.Lock()
	now = now.Add(2 * time.Hour)
	version = "2.0.0"
	mu.Unlock()
	gateNext.Store(true)

	start := time.Now()
	staleFirst, err := svc.GetCatalog(ctx, false)
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.Less(t, elapsed, 300*time.Millisecond, "过期缓存应立刻返回，不能同步等待上游刷新")
	require.Len(t, staleFirst.Items, 1)
	assert.Equal(t, "1.0.0", staleFirst.Items[0].Version)

	// 3) 放行上游后后台刷新完成并发出变更事件，再次读取已更新到 2.0.0。
	close(gate)
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected EmitChanged after background catalog refresh completed")
	}
	refreshed, err := svc.GetCatalog(ctx, false)
	require.NoError(t, err)
	require.Len(t, refreshed.Items, 1)
	assert.Equal(t, "2.0.0", refreshed.Items[0].Version)
}
