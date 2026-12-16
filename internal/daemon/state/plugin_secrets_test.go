package state

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 已登录的 agentred 状态，
// When  写入、读取、删除插件密钥并重启加载，
// Then  密钥以 0600 落盘 state.json、快照深拷贝隔离、卸载/登出/切换账号时被清除。
func TestState_PluginSecrets_LifecycleAndCleanup(t *testing.T) {
	dir := t.TempDir()
	st, err := Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.Save())

	// 写入与读取
	require.NoError(t, st.SetPluginSecret("plg-1", "API_TOKEN", "sec-abc"))
	require.NoError(t, st.SetPluginSecret("plg-1", "WEBHOOK_KEY", "sec-xyz"))
	require.NoError(t, st.SetPluginSecret("plg-2", "DB_URL", "postgres://secret"))

	got, ok := st.PluginSecret("plg-1", "API_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "sec-abc", got)
	assert.Equal(t, []string{"API_TOKEN", "WEBHOOK_KEY"}, st.PluginSecretKeys("plg-1"))
	assert.Equal(t, []string{"plg-1", "plg-2"}, st.PluginSecretSyncIDs())

	// 磁盘权限为 0600，重启后能读回
	if runtime.GOOS != "windows" {
		fi, statErr := os.Stat(filepath.Join(dir, stateFileName))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}

	reloaded, err := Load(dir)
	require.NoError(t, err)
	got, ok = reloaded.PluginSecret("plg-1", "API_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "sec-abc", got)

	// Snapshot 深拷贝隔离：改动快照不得影响活状态
	snap := st.Snapshot()
	snap.PluginSecrets["plg-1"]["API_TOKEN"] = "tampered"
	got, ok = st.PluginSecret("plg-1", "API_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "sec-abc", got)

	// 删除单个密钥
	require.NoError(t, st.DeletePluginSecret("plg-1", "WEBHOOK_KEY"))
	_, ok = st.PluginSecret("plg-1", "WEBHOOK_KEY")
	assert.False(t, ok)
	assert.Equal(t, []string{"API_TOKEN"}, st.PluginSecretKeys("plg-1"))

	// 卸载单个插件：删除该插件全部密钥，不影响其余插件
	require.NoError(t, st.DeleteAllPluginSecrets("plg-1"))
	assert.Empty(t, st.PluginSecretKeys("plg-1"))
	_, ok = st.PluginSecret("plg-2", "DB_URL")
	assert.True(t, ok)
}

func TestState_PluginSecrets_DroppedOnLogoutAndAccountSwitch(t *testing.T) {
	t.Run("Logout 通过白名单丢弃 pluginSecrets", func(t *testing.T) {
		dir := t.TempDir()
		st, err := Load(dir)
		require.NoError(t, err)
		st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
		require.NoError(t, st.SetPluginSecret("plg-1", "TOKEN", "secret-1"))

		st.Logout()
		require.NoError(t, st.Save())

		_, ok := st.PluginSecret("plg-1", "TOKEN")
		assert.False(t, ok)
		assert.Empty(t, st.PluginSecretSyncIDs())

		reloaded, err := Load(dir)
		require.NoError(t, err)
		assert.Empty(t, reloaded.PluginSecrets)
	})

	t.Run("切换账号时清空上一账号的 pluginSecrets，同账号重新登录保留", func(t *testing.T) {
		dir := t.TempDir()
		st, err := Load(dir)
		require.NoError(t, err)
		st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
		require.NoError(t, st.SetPluginSecret("plg-1", "TOKEN", "secret-1"))

		// 同账号重新登录（刷新/重绑）不丢密钥
		st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-2"})
		got, ok := st.PluginSecret("plg-1", "TOKEN")
		assert.True(t, ok)
		assert.Equal(t, "secret-1", got)

		// 切换到另一账号时立刻清空
		st.Login("acc-2", AccountCredential{DeviceID: 2, AccessToken: "tok-3"})
		require.NoError(t, st.Save())
		_, ok = st.PluginSecret("plg-1", "TOKEN")
		assert.False(t, ok)
		assert.Empty(t, st.PluginSecretSyncIDs())
	})
}
