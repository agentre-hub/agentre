package plugin_svc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

func TestKeychainSecretStore_SlotFormatAndLifecycle(t *testing.T) {
	kc := keychain.NewMemory()
	dir := t.TempDir()
	store := plugin_svc.NewKeychainSecretStore(kc, dir)

	// 契约 §5 槽位名：agentre.plugin.<sync_id>.<KEY>，OAuth 令牌键名 _oauth。
	assert.Equal(t, "agentre.plugin.plug-1.TOKEN", plugin_svc.PluginSecretSlot("plug-1", "TOKEN"))
	assert.Equal(t, "agentre.plugin.plug-1._oauth", plugin_svc.PluginSecretSlot("plug-1", pluginhost.OAuthSecretKey))

	require.NoError(t, store.Set("plug-1", "TOKEN", "ghp_super_secret_value"))
	require.NoError(t, store.Set("plug-1", pluginhost.OAuthSecretKey, `{"access_token":"tok_abc"}`))

	raw, err := kc.Get("agentre.plugin.plug-1.TOKEN")
	require.NoError(t, err)
	assert.Equal(t, "ghp_super_secret_value", raw)

	val, ok, err := store.Get("plug-1", "TOKEN")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "ghp_super_secret_value", val)

	keys := store.Keys("plug-1")
	assert.Equal(t, []string{"TOKEN", "_oauth"}, keys)

	// 索引文件（如落盘）绝不得包含任何明文密钥值。
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, entry.Name())) //nolint:gosec // G304：测试临时目录
		require.NoError(t, rerr)
		assert.NotContains(t, string(data), "ghp_super_secret_value")
		assert.NotContains(t, string(data), "tok_abc")
	}

	// 新建实例（模拟重启）能通过键名索引与钥匙串恢复 Keys。
	store2 := plugin_svc.NewKeychainSecretStore(kc, dir)
	assert.Equal(t, []string{"TOKEN", "_oauth"}, store2.Keys("plug-1"))

	// DeleteAll 清除所有普通密钥与 _oauth。
	require.NoError(t, store2.DeleteAll("plug-1", "EXTRA_KEY"))
	assert.Empty(t, store2.Keys("plug-1"))
	_, err = kc.Get("agentre.plugin.plug-1.TOKEN")
	assert.ErrorIs(t, err, keychain.ErrNotFound)
	_, err = kc.Get("agentre.plugin.plug-1._oauth")
	assert.ErrorIs(t, err, keychain.ErrNotFound)
}
