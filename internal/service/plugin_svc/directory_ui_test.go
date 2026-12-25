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
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 从本机目录添加的界面插件，When 作者改了界面文件，Then 用的是现在的内容，不必重新添加；接管的
// 内容、动作与联网范围仍是添加时确认过的。plugin.json 改坏了时，还没变的文件照样能用。
func TestDirectoryPlugin_ShowsTheFilesAsTheyAreNow(t *testing.T) {
	ctx := context.Background()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins: newMemPluginRepo(), Tx: &spyTxRunner{}, Keychain: keychain.NewMemory(), DataDir: t.TempDir(),
		SyncNotify: &spySyncNotifier{}, RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	dir := t.TempDir()
	spec := quillSpec("quill-dev", "0.1.0")
	spec.Domains, spec.Actions = []string{"https://a.example.com"}, []string{syncwire.PluginUIActionMessage}
	spec.Assets = map[string]string{"lib.js": "one()"}
	writeUIPluginDir(t, dir, spec)
	_, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: dir})
	require.NoError(t, err)

	spec.EntryHTML, spec.Assets = "<html>edited</html>", map[string]string{"lib.js": "two()"}
	spec.Domains = append(spec.Domains, "https://b.example.com")
	spec.Actions = append(spec.Actions, syncwire.PluginUIActionOpenLink)
	spec.Claims = append(spec.Claims, map[string]any{"placement": "tag", "name": "plume"})
	writeUIPluginDir(t, dir, spec)

	list, err := svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	body, err := svc.ReadPluginUIFile(ctx, "quill-dev", list[0].EntryHash)
	require.NoError(t, err)
	assert.Equal(t, "<html>edited</html>", string(body))
	body, err = svc.ReadPluginUIFile(ctx, "quill-dev", list[0].Assets["lib.js"])
	require.NoError(t, err)
	assert.Equal(t, "two()", string(body))
	assert.Equal(t, []string{"https://a.example.com"}, list[0].Domains)
	assert.Equal(t, []string{syncwire.PluginUIActionMessage}, list[0].Actions)
	assert.Equal(t, []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}}, list[0].Claims)

	spec = quillSpec("quill-dev", "0.1.0")
	writeUIPluginDir(t, dir, spec)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte("{"), 0o600))
	list, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1, "登记仍在")
	body, err = svc.ReadPluginUIFile(ctx, "quill-dev", list[0].EntryHash)
	require.NoError(t, err)
	assert.Equal(t, spec.EntryHTML, string(body))
}
