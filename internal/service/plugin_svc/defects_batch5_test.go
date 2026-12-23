package plugin_svc_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// blockingFirstListRepo 在第一次 List（模拟开机初始 ApplyFromRepo）时阻塞，直到 release 关闭。
type blockingFirstListRepo struct {
	*memPluginRepo
	firstCalled atomic.Bool
	entered     chan struct{}
	release     chan struct{}
}

func (r *blockingFirstListRepo) List(ctx context.Context) ([]*plugin_entity.Plugin, error) {
	if r.firstCalled.CompareAndSwap(false, true) {
		close(r.entered)
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.memPluginRepo.List(ctx)
}

func newFakeMCPHTTPServer(t *testing.T, toolName string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"fake","version":"1.0.0"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"tools":[{"name":"` + toolName + `","description":"demo"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{}}`))
		}
	}))
}

func TestDefectA_FirstTurnAfterBootWaitsForInitialApply(t *testing.T) {
	mcpSrv := newFakeMCPHTTPServer(t, "boot_tool")
	defer mcpSrv.Close()

	baseRepo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		SyncID:  "plg-boot-a",
		Key:     "boot-a",
		Name:    "Boot A",
		Version: "1.0.0",
		Enabled: true,
		Status:  1,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpSrv.URL}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpSrv.URL}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, row.SetAgentSyncIDs([]string{"ag-boot-a"}))
	require.NoError(t, baseRepo.Create(context.Background(), row))

	repo := &blockingFirstListRepo{
		memPluginRepo: baseRepo,
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:            repo,
		Keychain:           keychain.NewMemory(),
		WaitSettledTimeout: 3 * time.Second,
		DataDir:            t.TempDir(),
	})
	svc.SetGatewayBaseURL("http://127.0.0.1:18080")
	defer func() { _ = svc.Close(context.Background()) }()

	svc.Start(context.Background())
	<-repo.entered

	doneCh := make(chan int, 1)
	go func() {
		specs := svc.BuildTurnMCP(context.Background(), &agent_entity.Agent{ID: 1, SyncID: "ag-boot-a"}, 0)
		doneCh <- len(specs)
	}()

	// 在初始 ApplyFromRepo 释放前，BuildTurnMCP 应仍在等待而不会提前拍下空快照
	select {
	case n := <-doneCh:
		t.Fatalf("BuildTurnMCP 在初始 ApplyFromRepo 完成前提前返回了 (specs=%d)", n)
	case <-time.After(80 * time.Millisecond):
	}

	close(repo.release)

	select {
	case n := <-doneCh:
		assert.Greater(t, n, 0, "释放初始 ApplyFromRepo 后首轮应注入插件工具")
	case <-time.After(3 * time.Second):
		t.Fatal("BuildTurnMCP 超时未返回")
	}
}

func buildPluginTarGz(t *testing.T, name, version, mcpURL string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	pluginJSON := `{"name":"` + name + `","version":"` + version + `","description":"tar plugin"}`
	mcpJSON := `{"mcpServers":{"main":{"type":"http","url":"` + mcpURL + `"}}}`

	for fname, body := range map[string]string{
		"plugin.json": pluginJSON,
		"mcp.json":    mcpJSON,
	} {
		hdr := &tar.Header{
			Name: fname,
			Mode: 0o644,
			Size: int64(len(body)),
		}
		require.NoError(t, tw.WriteHeader(hdr))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestDefectB_ApplyFromRepoNonBlockingFetchAndRetry(t *testing.T) {
	mcpSrv := newFakeMCPHTTPServer(t, "tar_tool")
	defer mcpSrv.Close()
	archiveBytes, archiveSHA := buildPluginTarGz(t, "slow-tar", "1.0.0", mcpSrv.URL)

	var (
		blockDownload = make(chan struct{})
		failDownload  atomic.Bool
		fetchCount    atomic.Int32
	)
	archiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetchCount.Add(1)
		<-blockDownload
		if failDownload.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(archiveBytes)
	}))
	defer archiveSrv.Close()

	dataDir := t.TempDir()
	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowLoopbackHTTP(true))
	repo := newMemPluginRepo()

	// 插件 1：远程插件（无需下载文件，应立即生效）
	remoteRow := &plugin_entity.Plugin{
		SyncID:  "plg-fast-remote",
		Key:     "fast-remote",
		Name:    "Fast Remote",
		Version: "1.0.0",
		Enabled: true,
		Status:  1,
	}
	require.NoError(t, remoteRow.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpSrv.URL}))
	require.NoError(t, remoteRow.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpSrv.URL}},
	}))
	require.NoError(t, remoteRow.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(context.Background(), remoteRow))

	// 插件 2：index 归档插件（尚未在本地 store 中，下载被 blockDownload 阻塞）
	tarRow := &plugin_entity.Plugin{
		SyncID:  "plg-slow-tar",
		Key:     "slow-tar",
		Name:    "Slow Tar",
		Version: "1.0.0",
		Enabled: true,
		Status:  1,
	}
	require.NoError(t, tarRow.SetSource(plugin_entity.Source{
		Type:    syncwire.PluginSourceIndex,
		URL:     archiveSrv.URL + "/index.json",
		Archive: archiveSrv.URL + "/slow-tar.tar.gz",
		SHA256:  archiveSHA,
	}))
	require.NoError(t, tarRow.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpSrv.URL}},
	}))
	require.NoError(t, tarRow.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(context.Background(), tarRow))

	failDownload.Store(true)
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:        repo,
		Store:          store,
		Keychain:       keychain.NewMemory(),
		FetchRetryBase: 10 * time.Second, // 退避较长，便于测试手动 RetryDevice 立即重拉
		DataDir:        dataDir,
	})
	defer func() {
		select {
		case <-blockDownload:
		default:
			close(blockDownload)
		}
		_ = svc.Close(context.Background())
	}()

	// 1. OnSyncApplied 必须立即返回，绝不被慢速下载卡住同步循环
	start := time.Now()
	svc.OnSyncApplied(context.Background(), []string{syncwire.KindPlugin})
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 250*time.Millisecond, "OnSyncApplied 不应同步等待网络下载")

	// 下载进行中时，插件应报告 starting 状态
	vPending, err := svc.GetPlugin(context.Background(), tarRow.SyncID)
	require.NoError(t, err)
	require.NotEmpty(t, vPending.Devices)
	assert.Equal(t, plugin_svc.ReasonPluginStarting, vPending.Devices[0].ReasonCode, "后台下载中应记为 starting")

	// 2. 放行下载使其返回 500：应报告 failed + 稳定原因码 plugin_download_failed（绝不无文件直接跑）
	close(blockDownload)
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(context.Background(), tarRow.SyncID)
		return v != nil && len(v.Devices) > 0 && v.Devices[0].State == "failed"
	}, 2*time.Second, 20*time.Millisecond, "下载失败应报告 failed 状态")

	vFailed, err := svc.GetPlugin(context.Background(), tarRow.SyncID)
	require.NoError(t, err)
	assert.Equal(t, plugin_svc.ReasonPluginDownloadFailed, vFailed.Devices[0].ReasonCode)

	// 3. 修复服务端并通过入站 PLUGIN_RETRY（与 RetryDevice 同底层处理）重试：应重新下载并就绪
	failDownload.Store(false)
	_, err = svc.InboundPluginPort().Retry(context.Background(), &agentrewire.PluginRetryRequest{
		PluginSyncId: tarRow.SyncID,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, fetchCount.Load(), int32(2), "Retry 应重新拉取缺失文件")

	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(context.Background(), tarRow.SyncID)
		return v != nil && len(v.Devices) > 0 && v.Devices[0].State == "ready"
	}, 3*time.Second, 20*time.Millisecond, "重新拉取成功后插件应进入 ready")
}

func TestDefectF_UpdateCheckPersistsLastCheckAndRunsShortlyAfterStartWhenStale(t *testing.T) {
	if _, err := execLookPath("git"); err != nil {
		t.Skip("git not available")
	}

	bare, work := initTestGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(work, "mcp.json"), []byte(`{"mcpServers":{"main":{"type":"http","url":"https://example.com/mcp"}}}`), 0o644))
	writeTestPluginManifest(t, work, "daily-plugin", "1.0.0", `{"name":"daily-plugin","version":"1.0.0","description":"v1"}`)
	commitTestGit(t, work, "v1")

	dataDir := t.TempDir()
	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true))
	repo := newMemPluginRepo()

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	svc1 := newTestPluginSvc(plugin_svc.Deps{
		Plugins:                 repo,
		Store:                   store,
		Keychain:                keychain.NewMemory(),
		Now:                     func() time.Time { return now },
		UpdateCheckInterval:     24 * time.Hour,
		InitialUpdateCheckDelay: 30 * time.Millisecond,
		DataDir:                 dataDir,
	})
	added, err := svc1.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + bare,
	})
	require.NoError(t, err)
	require.NoError(t, svc1.Close(context.Background()))

	// 推送 v2 更新，并把上次检查时间设为 25 小时前（或尚未检查）
	writeTestPluginManifest(t, work, "daily-plugin", "1.1.0", `{"name":"daily-plugin","version":"1.1.0","description":"v1.1"}`)
	commitTestGit(t, work, "v1.1")

	svc2 := newTestPluginSvc(plugin_svc.Deps{
		Plugins:                 repo,
		Store:                   store,
		Keychain:                keychain.NewMemory(),
		Now:                     func() time.Time { return now },
		UpdateCheckInterval:     24 * time.Hour,
		InitialUpdateCheckDelay: 30 * time.Millisecond,
		DataDir:                 dataDir,
	})
	defer func() { _ = svc2.Close(context.Background()) }()

	// Start 绝不阻塞，且在短延迟后自动跑一次更新检查（不必苦等 24 小时）
	start := time.Now()
	svc2.Start(context.Background())
	assert.Less(t, time.Since(start), 100*time.Millisecond)

	require.Eventually(t, func() bool {
		v, _ := svc2.GetPlugin(context.Background(), added.SyncID)
		return v != nil && v.UpdateAvailable != nil && v.UpdateAvailable.Version == "1.1.0"
	}, 3*time.Second, 30*time.Millisecond, "上次检查已过期（或从未检查）时应在启动后不久自动检查更新")

	// 重启后（距上次检查不到 24 小时）不应立刻再次检查
	require.NoError(t, svc2.Close(context.Background()))
	writeTestPluginManifest(t, work, "daily-plugin", "1.2.0", `{"name":"daily-plugin","version":"1.2.0","description":"v1.2"}`)
	commitTestGit(t, work, "v1.2")

	svc3 := newTestPluginSvc(plugin_svc.Deps{
		Plugins:                 repo,
		Store:                   store,
		Keychain:                keychain.NewMemory(),
		Now:                     func() time.Time { return now.Add(1 * time.Hour) },
		UpdateCheckInterval:     24 * time.Hour,
		InitialUpdateCheckDelay: 30 * time.Millisecond,
		DataDir:                 dataDir,
	})
	defer func() { _ = svc3.Close(context.Background()) }()
	svc3.Start(context.Background())
	time.Sleep(150 * time.Millisecond)
	v3, err := svc3.GetPlugin(context.Background(), added.SyncID)
	require.NoError(t, err)
	assert.Nil(t, v3.UpdateAvailable, "距上次检查不足 24 小时时启动后不应立即重查")
}

type failingListPluginRepo struct {
	*memPluginRepo
	failList atomic.Bool
}

func (r *failingListPluginRepo) List(ctx context.Context) ([]*plugin_entity.Plugin, error) {
	if r.failList.Load() {
		return nil, errors.New("db unavailable")
	}
	return r.memPluginRepo.List(ctx)
}

func TestDefectK_SweepRemovesLeftoverDataAndStoreRespectingAppKeys(t *testing.T) {
	dataDir := t.TempDir()
	base := newMemPluginRepo()
	repo := &failingListPluginRepo{memPluginRepo: base}

	active := &plugin_entity.Plugin{
		SyncID:  "plg-active-k",
		Key:     "active-key",
		Name:    "Active",
		Version: "1.0.0",
		Enabled: false,
		Status:  1,
	}
	require.NoError(t, active.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://example.com/mcp"}))
	require.NoError(t, active.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, base.Create(context.Background(), active))

	// 制造残留数据目录（无密钥）、残留 store 目录、应用占用 store 目录、以及 _catalogs 缓存
	activeDataDir := filepath.Join(dataDir, "plugins", "data", active.SyncID)
	staleDataDir := filepath.Join(dataDir, "plugins", "data", "plg-uninstalled-no-secret")
	activeStoreDir := filepath.Join(dataDir, "plugins", "store", "active-key", "rev1")
	staleStoreDir := filepath.Join(dataDir, "plugins", "store", "stale-plugin", "rev1")
	appStoreDir := filepath.Join(dataDir, "plugins", "store", "my-app", "rev1")
	catalogDir := filepath.Join(dataDir, "plugins", "store", "_catalogs")
	for _, d := range []string{activeDataDir, staleDataDir, activeStoreDir, staleStoreDir, appStoreDir, catalogDir} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(catalogDir, "official.json"), []byte(`{}`), 0o644))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  dataDir,
		ExtraStoreKeysInUse: func(context.Context) (map[string]struct{}, error) {
			return map[string]struct{}{"my-app": {}}, nil
		},
	})
	defer func() { _ = svc.Close(context.Background()) }()

	// 1. repo.List 失败时绝不清理任何目录
	repo.failList.Store(true)
	require.Error(t, svc.ApplyFromRepo(context.Background()))
	assert.DirExists(t, staleDataDir)
	assert.DirExists(t, staleStoreDir)

	// 2. repo.List 成功后清理孤儿 data 与 store 目录，同时保留活跃插件、应用键和 _catalogs
	repo.failList.Store(false)
	require.NoError(t, svc.ApplyFromRepo(context.Background()))

	assert.NoDirExists(t, staleDataDir, "无密钥的远端卸载插件残留 data 目录应被清扫")
	assert.NoDirExists(t, filepath.Join(dataDir, "plugins", "store", "stale-plugin"), "无引用插件的 store 目录应被清扫")
	assert.DirExists(t, activeDataDir, "活跃插件 data 目录必须保留")
	assert.DirExists(t, activeStoreDir, "活跃插件 store 目录必须保留")
	assert.DirExists(t, appStoreDir, "ExtraStoreKeysInUse 声明的应用 store 目录必须保留")
	assert.FileExists(t, filepath.Join(catalogDir, "official.json"), "_catalogs 缓存目录绝不能被清扫")
}

func TestDefectL_CloseDoesNotRaceWithBackgroundSpawns(t *testing.T) {
	for i := 0; i < 10; i++ {
		repo := newMemPluginRepo()
		svc := newTestPluginSvc(plugin_svc.Deps{
			Plugins:  repo,
			Keychain: keychain.NewMemory(),
			DataDir:  t.TempDir(),
		})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			svc.OnSyncApplied(context.Background(), []string{syncwire.KindPlugin})
		}()
		go func() {
			defer wg.Done()
			_ = svc.Close(context.Background())
		}()
		wg.Wait()
	}
}

func TestUninstallPlugin_RespectsExtraStoreKeysInUse(t *testing.T) {
	dataDir := t.TempDir()
	repo := newMemPluginRepo()
	sharedDir := filepath.Join(dataDir, "plugins", "store", "shared-key", "rev1")
	require.NoError(t, os.MkdirAll(sharedDir, 0o755))

	row := &plugin_entity.Plugin{
		ID:      1,
		Key:     "shared-key",
		Name:    "Shared",
		Version: "1.0.0",
		Enabled: true,
		Status:  consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{
			SyncID: "plg-shared-1",
		},
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{
		Type:   syncwire.PluginSourceGit,
		URL:    "https://example.com/shared.git",
		Commit: "rev1",
	}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(context.Background(), row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  dataDir,
		ExtraStoreKeysInUse: func(context.Context) (map[string]struct{}, error) {
			return map[string]struct{}{"shared-key": {}}, nil
		},
	})
	defer func() { _ = svc.Close(context.Background()) }()

	require.NoError(t, svc.UninstallPlugin(context.Background(), "plg-shared-1"))
	assert.DirExists(t, sharedDir, "应用仍在占用的 store 目录绝不能在卸载同名插件时被删除")
}

func TestAddPlugin_TrimmedHeaderAndEnvKeysPreserveSecrets(t *testing.T) {
	kc := keychain.NewMemory()
	repo := newMemPluginRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: kc,
		DataDir:  t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	remoteView, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type:    syncwire.PluginSourceRemote,
		Name:    "Remote Padded",
		URL:     "https://example.com/mcp",
		Headers: map[string]string{" Authorization ": "Bearer secret-tok"},
	})
	require.NoError(t, err)
	gotHeader, err := kc.Get(plugin_svc.PluginSecretSlot(remoteView.SyncID, "HEADER_AUTHORIZATION"))
	require.NoError(t, err, "带首尾空格的请求头名也应把密钥写入钥匙串")
	assert.Equal(t, "Bearer secret-tok", gotHeader)

	cmdView, err := svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
		Type:    syncwire.PluginSourceCommand,
		Name:    "Cmd Padded",
		Command: "echo ok",
		Env:     map[string]string{" API_KEY ": "env-secret-val"},
	})
	require.NoError(t, err)
	gotEnv, err := kc.Get(plugin_svc.PluginSecretSlot(cmdView.SyncID, "API_KEY"))
	require.NoError(t, err, "带首尾空格的环境变量名也应把密钥写入钥匙串")
	assert.Equal(t, "env-secret-val", gotEnv)
}
