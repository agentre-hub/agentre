package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 真实 bootstrap.Init + InitServer 装配完成且账号已登录 When 显示与启用一个同步来的界面插件
// Then 文件凭账号从 server 取回;启用走账号这条路 —— 这台 server 答不了同步,于是失败,而不是
// 悄悄只在本机启用。
func TestInit_GivenLoggedInAccount_ThenUIPluginsAreManagedThroughTheAccount(t *testing.T) {
	const body = "<html>quill</html>"
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth/token/refresh":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"at-1","refresh_token":"rt-2"}}`))
		case "/v1/plugins/files/" + hash:
			_, _ = w.Write([]byte(body))
		default:
			http.Error(w, "not today", http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	kcDir := filepath.Join(t.TempDir(), "kc")
	require.NoError(t, os.MkdirAll(kcDir, 0o700))
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	ctx := context.Background()
	rt, err := Init(ctx)
	require.NoError(t, err)
	t.Cleanup(rt.Close)

	require.NoError(t, keychain.Default().Set("agentre.server.refresh_token", "rt-1"))
	require.NoError(t, server_state_repo.ServerState().Save(ctx, &server_state_entity.ServerState{
		ID: 1, ServerURL: srv.URL, ServerUserID: 42, DeviceID: 7,
		DeviceFingerprint: "sha256:self-boot", KeychainAccount: "agentre.server.refresh_token",
	}))
	require.NoError(t, InitServer(ctx))
	require.NoError(t, server_svc.Server().Refresh(ctx))

	accountID, err := pluginAccountSyncAdapter{}.CurrentAccount(ctx)
	require.NoError(t, err)
	require.NotZero(t, accountID)
	row := &plugin_entity.Plugin{
		Key: "quill", Name: "Quill", Version: "1.0.0", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "01QUILL", SyncAccountID: accountID, SyncVersion: 1},
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{
		Type: syncwire.PluginSourceGit, URL: "https://quill.invalid/repo.git", Commit: "1111111111111111111111111111111111111111",
	}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
		API: 1, Entry: syncwire.PluginUIFile{Path: "index.html", SHA256: hash, Size: int64(len(body))},
	}}))
	require.NoError(t, plugin_repo.Plugin().Create(ctx, row))

	got, err := plugin_svc.Plugin().ReadPluginUIFile(ctx, "quill", hash)
	require.NoError(t, err)
	assert.Equal(t, body, string(got))

	row.Enabled = false
	require.NoError(t, plugin_repo.Plugin().Update(ctx, row))
	enable := true
	_, err = plugin_svc.Plugin().PatchPlugin(ctx, "01QUILL", plugin_svc.PluginPatchInput{Enabled: &enable})
	require.ErrorIs(t, err, plugin_svc.ErrAccountServerUnreachable)
}
