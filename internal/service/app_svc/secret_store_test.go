package app_svc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
)

func TestKeychainSecretStore_SlotIsolationAndNoPlaintextOnDisk(t *testing.T) {
	dir := t.TempDir()
	kc := keychain.NewMemory()
	store := app_svc.NewKeychainSecretStore(kc, dir)

	assert.Equal(t, "agentre.app.status-board.API_KEY", app_svc.AppSecretSlot("status-board", "API_KEY"))

	const secretValue = "super-secret-app-token-9999"
	require.NoError(t, store.Set("status-board", "API_KEY", secretValue))

	got, ok, err := store.Get("status-board", "API_KEY")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, secretValue, got)

	// 磁盘索引文件只保存键名，绝不保存明文值。
	raw, err := os.ReadFile(filepath.Join(dir, ".secret-keys.json")) //nolint:gosec // G304: 测试临时目录内的固定文件名
	require.NoError(t, err)
	assert.Contains(t, string(raw), "API_KEY")
	assert.NotContains(t, string(raw), secretValue)

	// 模拟重启后从磁盘索引恢复键名列表。
	reloaded := app_svc.NewKeychainSecretStore(kc, dir)
	keys, err := reloaded.Keys("status-board")
	require.NoError(t, err)
	assert.Equal(t, []string{"API_KEY"}, keys)

	// DeleteAll 清除所有密钥。
	require.NoError(t, reloaded.DeleteAll("status-board"))
	_, ok, err = reloaded.Get("status-board", "API_KEY")
	require.NoError(t, err)
	assert.False(t, ok)
	keys, err = reloaded.Keys("status-board")
	require.NoError(t, err)
	assert.Empty(t, keys)
}
