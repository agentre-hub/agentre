package plugin_svc_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo/mock_plugin_repo"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type directTx struct{}

func (directTx) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func newTestPluginSvc(deps plugin_svc.Deps) *plugin_svc.Service {
	if deps.Tx == nil {
		deps.Tx = directTx{}
	}
	return plugin_svc.New(deps)
}

type spySyncNotifier struct {
	created []string
	updated []string
	deleted []string
	configs []string
}

func (s *spySyncNotifier) NotifyCreate(_ context.Context, kind string, _ int64, _ syncmeta_entity.SyncMeta) {
	s.created = append(s.created, kind)
}
func (s *spySyncNotifier) NotifyUpdate(_ context.Context, kind string, _ int64, _ syncmeta_entity.SyncMeta) {
	s.updated = append(s.updated, kind)
}
func (s *spySyncNotifier) NotifyDelete(_ context.Context, kind string, _ int64, _ syncmeta_entity.SyncMeta) {
	s.deleted = append(s.deleted, kind)
}
func (s *spySyncNotifier) NotifyConfigChanged(kinds ...string) {
	s.configs = append(s.configs, kinds...)
}

type memPluginRepo struct {
	mu     sync.RWMutex
	nextID int64
	rows   map[string]*plugin_entity.Plugin
}

func newMemPluginRepo() *memPluginRepo {
	return &memPluginRepo{nextID: 1, rows: make(map[string]*plugin_entity.Plugin)}
}

func (r *memPluginRepo) Create(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *p
	if cp.ID == 0 {
		cp.ID = r.nextID
		r.nextID++
	}
	cp.EnsureSyncID()
	p.ID = cp.ID
	p.SyncID = cp.SyncID
	r.rows[cp.SyncID] = &cp
	return nil
}
func (r *memPluginRepo) Update(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *p
	r.rows[cp.SyncID] = &cp
	return nil
}
func (r *memPluginRepo) Find(_ context.Context, id int64) (*plugin_entity.Plugin, error) {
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
func (r *memPluginRepo) FindByKey(_ context.Context, key string) (*plugin_entity.Plugin, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, row := range r.rows {
		if row.Key == key {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}
func (r *memPluginRepo) FindBySyncID(_ context.Context, syncID string) (*plugin_entity.Plugin, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	row, ok := r.rows[syncID]
	if !ok {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}
func (r *memPluginRepo) List(_ context.Context) ([]*plugin_entity.Plugin, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*plugin_entity.Plugin, 0, len(r.rows))
	for _, row := range r.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out, nil
}
func (r *memPluginRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, row := range r.rows {
		if row.ID == id {
			delete(r.rows, k)
		}
	}
	return nil
}

func (r *memPluginRepo) UpdateDeviceState(_ context.Context, p *plugin_entity.Plugin) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row := r.rows[p.SyncID]; row != nil {
		row.DeviceStateJSON = p.DeviceStateJSON
	}
	return nil
}
func (r *memPluginRepo) UpdateOutsideAccount(_ context.Context, p *plugin_entity.Plugin) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rows[p.SyncID]
	if row == nil || row.SyncVersion != 0 {
		return false, nil
	}
	if !p.IsActive() {
		delete(r.rows, p.SyncID)
		return true, nil
	}
	row.Enabled, row.LocalOnly, row.DeviceStateJSON = p.Enabled, p.LocalOnly, p.DeviceStateJSON
	return true, nil
}

type stubRemoteDevices struct {
	self devicefp.Carrier
}

func (s stubRemoteDevices) DeviceFingerprint() (devicefp.Carrier, error) { return s.self, nil }
func (s stubRemoteDevices) List(context.Context) ([]*plugin_svc.RemoteDeviceSummary, error) {
	return nil, nil
}

func makeTestPluginDir(t *testing.T, name, version string, perms []string, events []string) string {
	t.Helper()
	dir := t.TempDir()
	writePluginFiles(t, dir, name, version, perms, events)
	return dir
}

func testPluginIcon(version string) []byte {
	return []byte(`<svg xmlns="http://www.w3.org/2000/svg"><title>` + version + `</title></svg>`)
}

func testPluginIconURI(version string) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(testPluginIcon(version))
}

func writePluginFiles(t *testing.T, dir, name, version string, perms []string, events []string) {
	t.Helper()
	manifest := map[string]any{
		"name":        name,
		"version":     version,
		"description": "Test plugin " + name,
		"extensions": map[string]any{
			"com.agentrehub": map[string]any{
				"displayName": "Display " + name,
				"icon":        "./icon.svg",
				"permissions": perms,
				"events":      events,
				"config": map[string]any{
					"API_TOKEN": map[string]any{
						"title":    "Token",
						"type":     "string",
						"secret":   true,
						"required": true,
					},
					"BASE_URL": map[string]any{
						"title": "Base URL",
						"type":  "string",
					},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "icon.svg"), testPluginIcon(version), 0o600))

	mcpJSON := `{"mcpServers":{"main":{"type":"http","url":"https://example.com/mcp"}}}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(mcpJSON), 0o600))
}

func createGitPluginRepo(t *testing.T, name, version string, perms []string) (repoDir, commit1 string) {
	t.Helper()
	repoDir = t.TempDir()
	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test")
	writePluginFiles(t, repoDir, name, version, perms, nil)
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "v1")
	commit1 = runGit(t, repoDir, "rev-parse", "HEAD")
	return repoDir, commit1
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // G204：测试固定参数
	cmd.Dir = dir
	// 提交身份随命令带上：CI 机器没有全局 git 身份，也猜不出邮箱。
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
	return strings.TrimSpace(string(out))
}

func TestPluginSvc_AddRemoteAndCommand_StoresUserHeadersAndEnvInKeychainOnly(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	kc := keychain.NewMemory()
	syncSpy := &spySyncNotifier{}
	dataDir := t.TempDir()

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      kc,
		DataDir:       dataDir,
		SyncNotify:    syncSpy,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 1. 远程服务：用户填的请求头值必须按密钥存进钥匙串，绝不落入插件定义。
	remoteView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:    "remote",
		Name:    "Linear Remote",
		URL:     "https://mcp.linear.app/mcp",
		Headers: map[string]string{"Authorization": "Bearer lin_secret_123"},
	})
	require.NoError(t, err)
	assert.Equal(t, "linear-remote", remoteView.Key)
	assert.False(t, remoteView.LocalOnly)

	storedRow, err := repo.FindBySyncID(ctx, remoteView.SyncID)
	require.NoError(t, err)
	assert.NotContains(t, storedRow.ConfigJSON, "lin_secret_123")
	assert.NotContains(t, storedRow.ManifestJSON, "lin_secret_123")
	assert.Contains(t, syncSpy.created, syncwire.KindPlugin)

	// 钥匙串槽位里存着明文，且插件声明了对应 secret 配置项。
	foundSecret := false
	for _, cfg := range remoteView.Manifest.Config {
		if cfg.Secret {
			val, gerr := kc.Get(plugin_svc.PluginSecretSlot(remoteView.SyncID, cfg.Key))
			require.NoError(t, gerr)
			if val == "Bearer lin_secret_123" {
				foundSecret = true
			}
		}
	}
	assert.True(t, foundSecret, "远程服务用户输入的请求头值应存入钥匙串")

	// 2. 唯一 key 冲突必须拒绝。
	_, err = svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: "remote",
		Name: "Linear Remote",
		URL:  "https://mcp.linear.app/mcp",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, plugin_svc.ErrPluginKeyExists))

	// 3. 本机命令：用户填的环境变量值必须按密钥存进钥匙串，绝不落入插件定义。
	cmdView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:    "command",
		Name:    "My Tool",
		Command: "node server.js --stdio",
		Env:     map[string]string{"API_KEY": "sk-cmd-secret-999"},
	})
	require.NoError(t, err)
	assert.Equal(t, "my-tool", cmdView.Key)

	cmdRow, err := repo.FindBySyncID(ctx, cmdView.SyncID)
	require.NoError(t, err)
	assert.NotContains(t, cmdRow.ConfigJSON, "sk-cmd-secret-999")
	assert.NotContains(t, cmdRow.ManifestJSON, "sk-cmd-secret-999")

	val, err := kc.Get(plugin_svc.PluginSecretSlot(cmdView.SyncID, "API_KEY"))
	require.NoError(t, err)
	assert.Equal(t, "sk-cmd-secret-999", val)
}

func TestPluginSvc_DirectoryLocalOnly_UninstallAndLogoutSecretCleanup(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	kc := keychain.NewMemory()
	syncSpy := &spySyncNotifier{}
	dataDir := t.TempDir()

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      kc,
		DataDir:       dataDir,
		SyncNotify:    syncSpy,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 安装一个本地目录（local_only）和一个同步远程插件。
	localDir := makeTestPluginDir(t, "local-plug", "1.0.0", nil, nil)
	localView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: "directory",
		Path: localDir,
	})
	require.NoError(t, err)
	assert.True(t, localView.LocalOnly)
	assert.Empty(t, syncSpy.created, "仅此设备插件不得进入同步上行")
	assert.Equal(t, testPluginIconURI("1.0.0"), localView.Icon, "清单里的相对路径别的设备读不到，必须落成可直接显示的图片")

	syncedView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:    "remote",
		Name:    "Synced Plug",
		URL:     "https://example.com/mcp",
		Headers: map[string]string{"X-Api-Key": "synced-secret"},
	})
	require.NoError(t, err)

	// 给本地插件写入密钥与 OAuth 令牌。
	require.NoError(t, kc.Set(plugin_svc.PluginSecretSlot(localView.SyncID, "API_TOKEN"), "local-secret"))
	require.NoError(t, kc.Set(plugin_svc.PluginSecretSlot(syncedView.SyncID, pluginhost.OAuthSecretKey), `{"access_token":"synced-oauth"}`))

	// 退出/切换账号：同步插件的密钥和 OAuth 令牌全部清除，local_only 插件的密钥必须保留。
	svc.OnAccountLogout(ctx)

	_, err = kc.Get(plugin_svc.PluginSecretSlot(syncedView.SyncID, pluginhost.OAuthSecretKey))
	assert.ErrorIs(t, err, keychain.ErrNotFound, "账号退出后同步插件 OAuth 令牌应被删除")
	for _, cfg := range syncedView.Manifest.Config {
		if cfg.Secret {
			_, gerr := kc.Get(plugin_svc.PluginSecretSlot(syncedView.SyncID, cfg.Key))
			assert.ErrorIs(t, gerr, keychain.ErrNotFound, "账号退出后同步插件密钥应被删除")
		}
	}
	localSecretVal, err := kc.Get(plugin_svc.PluginSecretSlot(localView.SyncID, "API_TOKEN"))
	require.NoError(t, err)
	assert.Equal(t, "local-secret", localSecretVal, "账号退出后仅此设备插件密钥必须保留")

	// 卸载 local_only 插件：删除定义、密钥与插件数据目录，但绝不删除用户的源目录。
	pluginDataDir := filepath.Join(dataDir, "plugins", "data", localView.SyncID)
	require.NoError(t, os.MkdirAll(pluginDataDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(pluginDataDir, "state.json"), []byte("{}"), 0o600))

	require.NoError(t, svc.UninstallPlugin(ctx, localView.SyncID))
	_, err = kc.Get(plugin_svc.PluginSecretSlot(localView.SyncID, "API_TOKEN"))
	assert.ErrorIs(t, err, keychain.ErrNotFound)
	_, err = os.Stat(pluginDataDir)
	assert.True(t, os.IsNotExist(err), "卸载应删除插件数据目录")
	_, err = os.Stat(filepath.Join(localDir, "plugin.json"))
	assert.NoError(t, err, "卸载本地目录插件不得删除用户的源目录")
}

func TestPluginSvc_GitInstallAndUpdateWithDiffConfirmToken(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	kc := keychain.NewMemory()
	dataDir := t.TempDir()
	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true))

	gitDir, commit1 := createGitPluginRepo(t, "git-plug", "1.0.0", []string{"network"})
	gitURL := "file://" + gitDir

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      kc,
		Store:         store,
		DataDir:       dataDir,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// Inspect 不落库。
	preview, err := svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{
		Type: "git",
		URL:  gitURL,
		Ref:  "main",
	})
	require.NoError(t, err)
	assert.Equal(t, "git-plug", preview.Key)
	assert.Equal(t, commit1, preview.Commit)
	listed, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, listed)

	// 安装固定精确 commit。
	installed, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: "git",
		URL:  gitURL,
		Ref:  "main",
	})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", installed.Version)
	assert.Equal(t, commit1, installed.Source.Commit)
	assert.Equal(t, testPluginIconURI("1.0.0"), installed.Icon)

	// 推送一个新增 subprocess 权限的 1.1.0 版本。
	writePluginFiles(t, gitDir, "git-plug", "1.1.0", []string{"network", "subprocess"}, nil)
	runGit(t, gitDir, "add", ".")
	runGit(t, gitDir, "commit", "-m", "v1.1.0")
	commit2 := runGit(t, gitDir, "rev-parse", "HEAD")

	// 不带确认令牌更新必须被拒，并返回含确认令牌和差异的错误。
	_, err = svc.UpdatePlugin(ctx, installed.SyncID, "")
	var confirmErr *plugin_svc.UpdateConfirmRequiredError
	require.ErrorAs(t, err, &confirmErr)
	assert.NotEmpty(t, confirmErr.ConfirmToken)
	assert.Equal(t, "1.1.0", confirmErr.Version)
	assert.NotEmpty(t, confirmErr.Changes)

	// 错误令牌同样被拒。
	_, err = svc.UpdatePlugin(ctx, installed.SyncID, "wrong-token")
	require.ErrorAs(t, err, &confirmErr)

	// 带正确确认令牌更新成功并固定到 commit2。
	updated, err := svc.UpdatePlugin(ctx, installed.SyncID, confirmErr.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", updated.Version)
	assert.Equal(t, commit2, updated.Source.Commit)
	assert.Equal(t, testPluginIconURI("1.1.0"), updated.Icon)
}

func TestPluginSvc_PatchPlacementAndSourcesOfficialProtection(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	sourceRepo := mock_plugin_repo.NewMockPluginSourceRepo(ctrl)
	repo := newMemPluginRepo()
	dataDir := t.TempDir()

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Sources:       sourceRepo,
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 事件类插件必须固定在一台设备，不允许切换为 session 跟随模式。
	eventDir := makeTestPluginDir(t, "notify-plug", "1.0.0", nil, []string{"turn.ended"})
	v, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: "directory",
		Path: eventDir,
		Placement: &plugin_svc.PluginPlacementView{
			Mode:              syncwire.PluginPlacementDevice,
			DeviceFingerprint: "sha256:self",
		},
	})
	require.NoError(t, err)

	_, err = svc.PatchPlugin(ctx, v.SyncID, plugin_svc.PluginPatchInput{
		Placement: &plugin_svc.PluginPlacementView{Mode: syncwire.PluginPlacementSession},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, plugin_svc.ErrDevicePlacementRequired))

	// 官方来源不可删除。
	err = svc.RemoveSource(ctx, plugin_svc.OfficialSourceSyncID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, plugin_svc.ErrOfficialSourceProtected))

	// ListSources 始终把内置官方来源排在第一位。
	sourceRepo.EXPECT().List(gomock.Any()).Return([]*plugin_entity.PluginSource{
		{ID: 1, Name: "Team", URL: "https://example.com/index.json", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "src-1"}},
	}, nil)
	sources, err := svc.ListSources(ctx)
	require.NoError(t, err)
	require.Len(t, sources, 2)
	assert.True(t, sources[0].Official)
	assert.Equal(t, plugin_svc.OfficialSourceSyncID, sources[0].SyncID)
	assert.Equal(t, "src-1", sources[1].SyncID)
}

func TestPluginSvc_BootStartDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	start := time.Now()
	svc.Start(ctx)
	assert.Less(t, time.Since(start), 200*time.Millisecond, "启动不得阻塞在插件拉起上")
	require.NoError(t, svc.Close(ctx))
}

func TestPluginSvc_SyncDeleteCleansOrphanedSecretsAndMarketCatalogInstall(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	kc := keychain.NewMemory()
	dataDir := t.TempDir()

	// 构建一个本地 git 市场仓库（含 index.json 与一个插件目录）。
	marketDir := t.TempDir()
	runGit(t, marketDir, "init", "-b", "main")
	runGit(t, marketDir, "config", "user.email", "test@example.com")
	runGit(t, marketDir, "config", "user.name", "Test")
	plugSubdir := filepath.Join(marketDir, "plugins", "demo-plug")
	require.NoError(t, os.MkdirAll(plugSubdir, 0o755))
	writePluginFiles(t, plugSubdir, "demo-plug", "1.0.0", []string{"network"}, nil)
	appSubdir := filepath.Join(marketDir, "apps", "demo-app")
	require.NoError(t, os.MkdirAll(appSubdir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appSubdir, "app.json"), []byte(`{
		"id":"demo-app","name":"Demo App","version":"1.0.0","kind":"program","run":["node","server.mjs"],"entry":"/",
		"config":{"REGION":{"title":"Region","type":"string","required":true},"NOTE":{"title":"Note","type":"string"}}
	}`), 0o600))
	indexRaw := `{"plugins":[{"id":"demo-plug","path":"plugins/demo-plug"}],"apps":[{"id":"demo-app","path":"apps/demo-app"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(marketDir, "index.json"), []byte(indexRaw), 0o600))
	runGit(t, marketDir, "add", ".")
	runGit(t, marketDir, "commit", "-m", "init market")

	store := pluginstore.New(filepath.Join(dataDir, "plugins", "store"), pluginstore.WithAllowFileGit(true))
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:           repo,
		Keychain:          kc,
		Store:             store,
		DataDir:           dataDir,
		OfficialSourceURL: "file://" + marketDir,
		RemoteDevices:     stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 1. 拉取市场目录并从市场安装插件。
	cat, err := svc.GetCatalog(ctx, true)
	require.NoError(t, err)
	require.Len(t, cat.Items, 2)
	assert.Equal(t, "demo-plug", cat.Items[0].Key)
	assert.True(t, cat.Items[0].Official)
	assert.Equal(t, "Token", cat.Items[0].NeedsConfigSummary)

	// 应用与插件一样会在设备上运行程序，安装确认要说得出命令与必填项。
	assert.Equal(t, "demo-app", cat.Items[1].Key)
	assert.Equal(t, "node server.mjs", cat.Items[1].RunsSummary)
	assert.True(t, cat.Items[1].RunsSubprocess)
	assert.Equal(t, "Region", cat.Items[1].NeedsConfigSummary)

	inst, err := svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: cat.Items[0]})
	require.NoError(t, err)
	require.NotEmpty(t, inst.SyncID)

	// 写入本机密钥后，模拟另一台设备卸载并通过同步下行删除了该行。
	require.NoError(t, svc.SetSecrets(ctx, inst.SyncID, plugin_svc.SetPluginSecretsInput{
		Secrets:            map[string]string{"API_TOKEN": "tok-sync-deleted"},
		DeviceFingerprints: []string{"sha256:self"},
	}))
	row, err := repo.FindBySyncID(ctx, inst.SyncID)
	require.NoError(t, err)
	require.NoError(t, repo.Delete(ctx, row.ID))

	svc.OnSyncApplied(ctx, []string{syncwire.KindPlugin})
	_, err = kc.Get(plugin_svc.PluginSecretSlot(inst.SyncID, "API_TOKEN"))
	assert.ErrorIs(t, err, keychain.ErrNotFound, "同步删除插件后应自动清除残留密钥")
}
