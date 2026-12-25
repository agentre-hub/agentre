package plugin_svc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 并入账号的四种结果、中断与恢复在 sync_svc 的 plugin_join_test.go，那里连着真的同步引擎。这里是只在
// 这台设备上使用之后的日常操作，与本机标识变了之后的搬动。

// Given 登录着账号、server 装不了的一个插件，When 检查更新、更新、停用再启用、卸载，Then 都在本机完成，
// 不请 server，也不上行。
func TestDeviceOnly_IsManagedOnThisDevice(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	h.account.signedIn = 0
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	id := h.install(t, repoDir).SyncID
	h.account.signedIn = 7
	h.account.refuse = &server_svc.PluginUIError{Code: syncwire.CodePluginSourceRefused}
	h.svc.OnAccountCaughtUp(ctx, 7)
	view, err := h.svc.GetPlugin(ctx, id)
	require.NoError(t, err)
	require.Equal(t, plugin_svc.ReasonServerSourceRefused, view.DeviceOnlyReason)
	requests := h.account.requests()
	h.notify.updated, h.notify.deleted = nil, nil

	commitUIPlugin(t, repoDir, quillSpec("alpha", "2.0.0"))
	h.svc.CheckUpdates(ctx)
	view, err = h.svc.GetPlugin(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, view.UpdateAvailable)
	view, err = h.svc.UpdatePlugin(ctx, id, view.UpdateAvailable.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", view.Version)
	assert.True(t, view.LocalOnly)

	for _, enabled := range []bool{false, true} {
		view, err = h.svc.PatchPlugin(ctx, id, plugin_svc.PluginPatchInput{Enabled: &enabled})
		require.NoError(t, err)
		assert.Equal(t, enabled, view.Enabled)
	}
	require.NoError(t, h.svc.UninstallPlugin(ctx, id))
	assert.Equal(t, requests, h.account.requests())
	assert.Empty(t, h.notify.updated)
	assert.Empty(t, h.notify.deleted)
}

// Given 没有登录，When 重试加入账号，Then 说明没有登录，什么都不请求。
func TestRetryAccountInstall_WithoutAnAccount(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	h.account.signedIn = 0
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	id := h.install(t, repoDir).SyncID

	_, err := h.svc.RetryAccountInstall(ctx, id)
	require.ErrorIs(t, err, plugin_svc.ErrAccountChanged)
	_, err = h.svc.RetryAccountInstall(ctx, "missing")
	require.ErrorIs(t, err, plugin_svc.ErrPluginNotFound)
	assert.Zero(t, h.account.requests())
}

// Given 账号那一份在这台设备上已经有自己的密钥与数据，When 本机的同一个插件并进来，
// Then 以账号那一份为准，两套凭据不混用，旧标识名下的清掉。
func TestCarry_TheAccountsOwnSecretsAndDataWin(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	id := h.install(t, repoDir).SyncID
	kc := keychain.NewMemory()
	store := plugin_svc.NewKeychainSecretStore(kc, filepath.Join(h.dataDir, "plugins"))
	require.NoError(t, store.Set(id, "TOKEN", "account"))
	require.NoError(t, store.Set("p-old", "TOKEN", "local"))
	require.NoError(t, store.Set("p-old", "EXTRA", "local"))
	data := filepath.Join(h.dataDir, "plugins", "data")
	for _, dir := range []string{id, "p-old"} {
		require.NoError(t, os.MkdirAll(filepath.Join(data, dir), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(data, dir, "state"), []byte(dir), 0o600))
	}
	row, err := h.repo.FindBySyncID(ctx, id)
	require.NoError(t, err)
	require.NoError(t, row.SetDeviceState(plugin_entity.DeviceState{CarryFrom: "p-old"}))
	require.NoError(t, h.repo.UpdateDeviceState(ctx, row))

	svc := newTestPluginSvc(plugin_svc.Deps{Plugins: h.repo, Keychain: kc, DataDir: h.dataDir})
	t.Cleanup(func() { _ = svc.Close(ctx) })
	require.NoError(t, svc.ApplyFromRepo(ctx))

	token, _, err := store.Get(id, "TOKEN")
	require.NoError(t, err)
	assert.Equal(t, "account", token)
	_, mixed, err := store.Get(id, "EXTRA")
	require.NoError(t, err)
	assert.False(t, mixed)
	_, left, err := store.Get("p-old", "TOKEN")
	require.NoError(t, err)
	assert.False(t, left)
	state, err := os.ReadFile(filepath.Join(data, id, "state")) //nolint:gosec // 测试自己的临时目录
	require.NoError(t, err)
	assert.Equal(t, id, string(state))
	assert.NoDirExists(t, filepath.Join(data, "p-old"))
	row, err = h.repo.FindBySyncID(ctx, id)
	require.NoError(t, err)
	carried, err := row.GetDeviceState()
	require.NoError(t, err)
	assert.Empty(t, carried.CarryFrom)
}
