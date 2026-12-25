package plugin_svc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

// 检视来源失败时，用户得知道错在哪：原因码把目录、清单缺失、清单不合法分开。
func TestInspectPluginSource_GivenBrokenDirectory_ThenReasonSaysWhichPartIsWrong(t *testing.T) {
	root := t.TempDir()
	emptyDir := filepath.Join(root, "empty")
	require.NoError(t, os.Mkdir(emptyDir, 0o700))
	badDir := filepath.Join(root, "bad")
	require.NoError(t, os.Mkdir(badDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(badDir, "plugin.json"), []byte("{not json"), 0o600))
	plainFile := filepath.Join(root, "file.txt")
	require.NoError(t, os.WriteFile(plainFile, []byte("x"), 0o600))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       newMemPluginRepo(),
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(context.Background()) }()

	for name, tc := range map[string]struct {
		path string
		want string
	}{
		"目录不存在":             {filepath.Join(root, "missing"), plugin_svc.ReasonSourceDirNotFound},
		"给的是文件不是目录":         {plainFile, plugin_svc.ReasonSourceDirNotFound},
		"目录里没有 plugin.json": {emptyDir, plugin_svc.ReasonSourceManifestMissing},
		"plugin.json 不合法":   {badDir, pluginrpc.ReasonAppInvalidManifest},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.InspectPluginSource(context.Background(), plugin_svc.InspectPluginSourceInput{
				Type: "directory", Path: tc.path,
			})
			require.Error(t, err)
			assert.Equal(t, tc.want, plugin_svc.ReasonCodeOf(err))

			// 检视之后目录还可能变，安装这一步说的原因要一致。
			_, err = svc.AddPlugin(context.Background(), plugin_svc.AddPluginInput{
				Type: "directory", Path: tc.path,
			})
			require.Error(t, err)
			assert.Equal(t, tc.want, plugin_svc.ReasonCodeOf(err))
		})
	}
}

func TestInspectPluginSource_GivenBrokenGitSource_ThenReasonSaysWhichPartIsWrong(t *testing.T) {
	dataDir := t.TempDir()
	repoDir, _ := createGitPluginRepo(t, "git-plug", "1.0.0", nil)
	require.NoError(t, os.Mkdir(filepath.Join(repoDir, "docs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "docs", "readme.txt"), []byte("x"), 0o600))
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "docs")

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       newMemPluginRepo(),
		Keychain:      keychain.NewMemory(),
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
		DataDir:       dataDir,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(context.Background()) }()

	for name, tc := range map[string]struct {
		url, path, want string
	}{
		"仓库拉不下来":             {"file://" + filepath.Join(dataDir, "nope"), "", plugin_svc.ReasonPluginDownloadFailed},
		"子目录不存在":             {"file://" + repoDir, "nope", plugin_svc.ReasonSourceInvalid},
		"子目录里没有 plugin.json": {"file://" + repoDir, "docs", plugin_svc.ReasonSourceManifestMissing},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.InspectPluginSource(context.Background(), plugin_svc.InspectPluginSourceInput{
				Type: "git", URL: tc.url, Path: tc.path,
			})
			require.Error(t, err)
			assert.Equal(t, tc.want, plugin_svc.ReasonCodeOf(err))
		})
	}
}
