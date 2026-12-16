package plugin_svc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 插件正在跑旧版、另一台设备把它升了级，When 本机还没下载到（或下载不到）新版，
// Then 旧版继续可用；新版下载好之后才换过去。
func TestApply_KeepsRunningTheOldVersionUntilTheNewOneIsDownloaded(t *testing.T) {
	mcpSrv := newFakeMCPHTTPServer(t, "tar_tool")
	defer mcpSrv.Close()
	v1, sha1 := buildPluginTarGz(t, "slow-tar", "1.0.0", mcpSrv.URL)
	v2, sha2 := buildPluginTarGz(t, "slow-tar", "2.0.0", mcpSrv.URL)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2.tar.gz" {
			<-release
			_, _ = w.Write(v2)
			return
		}
		_, _ = w.Write(v1)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{SyncID: "plg-tar", Key: "slow-tar", Name: "Slow Tar", Version: "1.0.0", Enabled: true, Status: 1}
	point := func(archive, sha string) {
		require.NoError(t, row.SetSource(plugin_entity.Source{
			Type: syncwire.PluginSourceIndex, URL: srv.URL + "/index.json", Archive: srv.URL + archive, SHA256: sha,
		}))
	}
	point("/v1.tar.gz", sha1)
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpSrv.URL}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, repo.Create(context.Background(), row))

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins: repo, Keychain: keychain.NewMemory(), DataDir: dataDir,
		Store: pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowLoopbackHTTP(true)),
	})
	defer func() { _ = svc.Close(context.Background()) }()
	device := func() plugin_svc.PluginDeviceStateView {
		v, err := svc.GetPlugin(context.Background(), "plg-tar")
		require.NoError(t, err)
		return v.Devices[0]
	}
	svc.OnSyncApplied(context.Background(), []string{syncwire.KindPlugin})
	require.Eventually(t, func() bool { return device().State == "ready" }, 3*time.Second, 10*time.Millisecond)

	row.Version = "2.0.0"
	point("/v2.tar.gz", sha2)
	require.NoError(t, repo.Update(context.Background(), row))
	svc.OnSyncApplied(context.Background(), []string{syncwire.KindPlugin})
	assert.Never(t, func() bool { return device().State != "ready" }, 300*time.Millisecond, 10*time.Millisecond,
		"新版还没到手，旧版不该停")
	assert.Equal(t, "1.0.0", device().Version)

	close(release)
	require.Eventually(t, func() bool { d := device(); return d.State == "ready" && d.Version == "2.0.0" },
		3*time.Second, 10*time.Millisecond)
}

// Given 账号服务器够不着，When 连续多次要设备在线情况，Then 只有第一次去等它。
func TestListDevices_DoesNotWaitForAnUnreachableServerEveryTime(t *testing.T) {
	acct := &fakeAccountDevices{err: errors.New("server unreachable")}
	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins: newMemPluginRepo(), Keychain: keychain.NewMemory(), AccountDevices: acct,
	})
	defer func() { _ = svc.Close(context.Background()) }()
	for range 5 {
		_, err := svc.ListDevices(context.Background())
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, acct.calls.Load())
}
