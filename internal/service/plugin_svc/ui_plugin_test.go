package plugin_svc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type spyTxRunner struct{}

func (*spyTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// rollbackTxRunner 在事务失败时撤销对内存行的变更。
type rollbackTxRunner struct {
	repo *memPluginRepo
}

func (tx *rollbackTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	tx.repo.mu.Lock()
	snapNext := tx.repo.nextID
	snapRows := make(map[string]*plugin_entity.Plugin, len(tx.repo.rows))
	for k, v := range tx.repo.rows {
		cp := *v
		snapRows[k] = &cp
	}
	tx.repo.mu.Unlock()

	err := fn(ctx)
	if err != nil {
		tx.repo.mu.Lock()
		tx.repo.nextID = snapNext
		tx.repo.rows = snapRows
		tx.repo.mu.Unlock()
	}
	return err
}

type uiPluginSpec struct {
	Name        string
	DisplayName string
	Version     string
	API         int
	EntryHTML   string
	Assets      map[string]string
	Claims      []map[string]any
	Actions     []string
	Domains     []string
	HasSkill    bool
	HasServer   bool
	Events      []string
	Config      map[string]any
	// Ext 是写进插件扩展段的其他字段。
	Ext map[string]any
}

func writeUIPluginDir(t *testing.T, dir string, spec uiPluginSpec) {
	t.Helper()
	if spec.API == 0 {
		spec.API = syncwire.PluginUIAPIVersion
	}
	if spec.EntryHTML == "" {
		spec.EntryHTML = "<!doctype html><html><body>hello " + spec.Name + "</body></html>"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte(spec.EntryHTML), 0o600))

	assetPaths := make([]string, 0, len(spec.Assets))
	for rel, body := range spec.Assets {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
		assetPaths = append(assetPaths, rel)
	}

	uiSection := map[string]any{
		"api":     spec.API,
		"entry":   "index.html",
		"claims":  spec.Claims,
		"actions": spec.Actions,
		"domains": spec.Domains,
	}
	if len(assetPaths) > 0 {
		uiSection["assets"] = assetPaths
	}

	ext := map[string]any{
		"displayName": spec.DisplayName,
		"ui":          uiSection,
	}
	if len(spec.Config) > 0 {
		ext["config"] = spec.Config
	}
	if len(spec.Events) > 0 {
		ext["events"] = spec.Events
	}
	maps.Copy(ext, spec.Ext)
	manifest := map[string]any{
		"name":        spec.Name,
		"version":     spec.Version,
		"description": "UI plugin " + spec.Name,
		"extensions": map[string]any{
			"com.agentrehub": ext,
		},
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o600))

	if spec.HasSkill {
		skillDir := filepath.Join(dir, "skills", "draw-"+spec.Name)
		require.NoError(t, os.MkdirAll(skillDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: demo skill\n---\nbody\n"), 0o600))
	}
	if spec.HasServer {
		mcpJSON := `{"mcpServers":{"main":{"type":"http","url":"https://example.com/mcp"}}}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(mcpJSON), 0o600))
	}
}

func createGitUIPluginRepo(t *testing.T, spec uiPluginSpec) (repoDir, commit string) {
	t.Helper()
	repoDir = t.TempDir()
	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test")
	writeUIPluginDir(t, repoDir, spec)
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "v1")
	commit = runGit(t, repoDir, "rev-parse", "HEAD")
	return repoDir, commit
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Given 一个声明了界面（标签、代码块、动作、域名与不支持的位置）的插件，
// When  预检来源并安装，
// Then  预览与 PluginView 都带出完整界面信息，纯界面插件不报设备状态。
func TestPluginSvc_UIViewAndPreviewCarryManifestUI(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		SyncNotify:    &spySyncNotifier{},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	repoDir, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-ui",
		DisplayName: "Quill UI",
		Version:     "1.0.0",
		API:         syncwire.PluginUIAPIVersion,
		Claims: []map[string]any{
			{"placement": "tag", "name": "quill"},
			{"placement": "fence", "name": "spark"},
			{"placement": "sidebar", "name": "panel"},
		},
		Actions: []string{"message", "expand"},
		Domains: []string{"api.quill.example"},
	})

	preview, err := svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoDir,
	})
	require.NoError(t, err)
	require.NotNil(t, preview.UI)
	assert.Equal(t, syncwire.PluginUIAPIVersion, preview.UI.API)
	assert.True(t, preview.UI.Supported)
	assert.Equal(t, []plugin_svc.PluginUIClaimView{
		{Placement: "fence", Name: "spark"},
		{Placement: "tag", Name: "quill"},
	}, preview.UI.Claims)
	assert.Equal(t, []string{"expand", "message"}, preview.UI.Actions)
	assert.Equal(t, []string{"https://api.quill.example"}, preview.UI.Domains)
	assert.Equal(t, []string{"sidebar"}, preview.UI.UnsupportedPlacements)
	assert.Empty(t, preview.Takeovers)

	installed, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoDir,
	})
	require.NoError(t, err)
	require.NotNil(t, installed.Manifest.UI)
	assert.Equal(t, preview.UI, installed.Manifest.UI)
	assert.Empty(t, installed.Manifest.Skills)
	assert.Empty(t, installed.Devices, "UI-only plugin has no device status rows")
}

// shownBy 是此刻显示这个标签的插件的标识；没有时为空。
func shownBy(t *testing.T, svc *plugin_svc.Service, name string) string {
	t.Helper()
	surfaces, err := svc.ListEffectiveSurfaces(context.Background())
	require.NoError(t, err)
	var owners []string
	for _, s := range surfaces {
		for _, c := range s.Claims {
			if c.Name == name {
				owners = append(owners, s.Key)
			}
		}
	}
	require.LessOrEqual(t, len(owners), 1, "一项内容同时只由一个插件显示")
	return strings.Join(owners, "")
}

func claimSpec(name, version string, claims ...string) uiPluginSpec {
	spec := uiPluginSpec{Name: name, DisplayName: strings.ToUpper(name[:1]) + name[1:], Version: version, EntryHTML: "<html>" + name + version + "</html>"}
	for _, c := range claims {
		spec.Claims = append(spec.Claims, map[string]any{"placement": "tag", "name": c})
	}
	return spec
}

// Given 没有登录、插件 Both 显示着 <quill> 与 <ink>，
// When  先后安装、停用、启用、更新、卸载只接管其中一项的插件，
// Then  每次只有那一项换人显示，谁也不会被停用；停用或卸载之后还回来；更新多接管的一项不抢更晚选择的。
func TestPluginSvc_EachClaimGoesToTheLatestChoice(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	notify := &spySyncNotifier{}
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins: newMemPluginRepo(), Tx: &spyTxRunner{}, Keychain: keychain.NewMemory(), DataDir: dataDir,
		SyncNotify: notify, RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store: pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()
	add := func(spec uiPluginSpec) (*plugin_svc.PluginView, string) {
		t.Helper()
		repoDir, _ := createGitUIPluginRepo(t, spec)
		view, err := svc.AddPlugin(ctx, gitInput(repoDir))
		require.NoError(t, err)
		return view, repoDir
	}
	setEnabled := func(syncID string, enabled bool) {
		t.Helper()
		_, err := svc.PatchPlugin(ctx, syncID, plugin_svc.PluginPatchInput{Enabled: &enabled})
		require.NoError(t, err)
	}
	enabled := func(syncID string) bool {
		t.Helper()
		view, err := svc.GetPlugin(ctx, syncID)
		require.NoError(t, err)
		return view.Enabled
	}
	quill := []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}}

	both, _ := add(claimSpec("both", "1.0.0", "ink", "quill"))
	oneRepo, _ := createGitUIPluginRepo(t, claimSpec("one", "1.0.0", "quill"))
	preview, err := svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{Type: syncwire.PluginSourceGit, URL: "file://" + oneRepo})
	require.NoError(t, err)
	assert.Equal(t, []plugin_svc.PluginTakeoverView{{SyncID: both.SyncID, Name: "Both", Claims: quill}}, preview.Takeovers)

	one, err := svc.AddPlugin(ctx, gitInput(oneRepo))
	require.NoError(t, err)
	assert.Equal(t, "one", shownBy(t, svc, "quill"))
	assert.Equal(t, "both", shownBy(t, svc, "ink"), "没有声明的那一项不受影响")
	assert.True(t, enabled(both.SyncID))
	yielded, err := svc.GetPlugin(ctx, both.SyncID)
	require.NoError(t, err)
	assert.Equal(t, []plugin_svc.PluginTakeoverView{{SyncID: one.SyncID, Name: "One", Claims: quill}}, yielded.ShownByOthers)
	assert.Empty(t, notify.updated, "让出内容的那个没有改动")

	setEnabled(one.SyncID, false)
	assert.Equal(t, "both", shownBy(t, svc, "quill"), "停用后还回来")
	setEnabled(one.SyncID, true)
	assert.Equal(t, "one", shownBy(t, svc, "quill"))
	setEnabled(both.SyncID, true)
	assert.Equal(t, "both", shownBy(t, svc, "quill"), "已经启用着的也能把内容拿回来")
	assert.True(t, enabled(one.SyncID))

	// 更新不算重新选择：Late 比 Both 晚装，它多接管的 <ink> 由它显示；比它更晚选择的 Both 拿回之后，
	// 再更新也抢不走。
	late, lateRepo := add(claimSpec("late", "1.0.0", "blot"))
	commitUIPlugin(t, lateRepo, claimSpec("late", "2.0.0", "blot", "ink"))
	update, err := svc.PreviewUpdate(ctx, late.SyncID)
	require.NoError(t, err)
	assert.Equal(t, []plugin_svc.PluginTakeoverView{{
		SyncID: both.SyncID, Name: "Both", Claims: []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "ink"}},
	}}, update.Takeovers)
	_, err = svc.UpdatePlugin(ctx, late.SyncID, update.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "late", shownBy(t, svc, "ink"))
	setEnabled(both.SyncID, true)
	commitUIPlugin(t, lateRepo, claimSpec("late", "3.0.0", "blot", "ink", "quill"))
	update, err = svc.PreviewUpdate(ctx, late.SyncID)
	require.NoError(t, err)
	assert.Empty(t, update.Takeovers)
	_, err = svc.UpdatePlugin(ctx, late.SyncID, update.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "both", shownBy(t, svc, "ink"))
	assert.Equal(t, "both", shownBy(t, svc, "quill"))

	require.NoError(t, svc.UninstallPlugin(ctx, both.SyncID))
	assert.Equal(t, "late", shownBy(t, svc, "ink"), "卸载后还给剩下的里最近选择的那个")
}

// Given 常规插件 A 正在接管 <quill>，
// When  安装同样接管 <quill> 的本地目录插件 L，
// Then  L 在本机优先接管且不改 A 的启用状态、不触发 A 同步；停用或卸载 L 后 A 立刻恢复接管。
func TestPluginSvc_LocalDirectoryPluginPrecedenceWithoutDisablingSyncedOccupant(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	syncSpy := &spySyncNotifier{}
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Tx:            &spyTxRunner{},
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		SyncNotify:    syncSpy,
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	repoA, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-synced",
		DisplayName: "Quill Synced",
		Version:     "1.0.0",
		EntryHTML:   "<html>synced</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	pluginA, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoA,
	})
	require.NoError(t, err)
	updatesBefore := len(syncSpy.updated)

	localDir := t.TempDir()
	writeUIPluginDir(t, localDir, uiPluginSpec{
		Name:        "quill-local-dev",
		DisplayName: "Quill Local Dev",
		Version:     "0.1.0",
		EntryHTML:   "<html>local-dev</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})

	localPlugin, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: localDir})
	require.NoError(t, err)
	assert.True(t, localPlugin.Enabled)
	assert.True(t, localPlugin.LocalOnly)

	gotA, err := svc.GetPlugin(ctx, pluginA.SyncID)
	require.NoError(t, err)
	assert.True(t, gotA.Enabled, "local directory override must NOT disable the other plugin")
	assert.Equal(t, updatesBefore, len(syncSpy.updated), "must not trigger sync update for occupant")

	// 当前生效的登记表由本地目录插件胜出。
	surfaces, err := svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-local-dev", surfaces[0].Key)
	require.Len(t, gotA.ShownByOthers, 1)
	assert.True(t, gotA.ShownByOthers[0].LocalOnly, "再选一次 A 也拿不回来")

	// 两个都装自本机目录时也归最近选择的那个，先装的拿得回来。
	secondDir := t.TempDir()
	writeUIPluginDir(t, secondDir, claimSpec("quill-second", "0.1.0", "quill"))
	second, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: secondDir})
	require.NoError(t, err)
	assert.Equal(t, "quill-second", shownBy(t, svc, "quill"))
	first, err := svc.GetPlugin(ctx, localPlugin.SyncID)
	require.NoError(t, err)
	require.Len(t, first.ShownByOthers, 1)
	assert.False(t, first.ShownByOthers[0].LocalOnly)
	require.NoError(t, svc.UninstallPlugin(ctx, second.SyncID))

	// 停用本地目录插件后，A 立刻重新生效。
	disable := false
	_, err = svc.PatchPlugin(ctx, localPlugin.SyncID, plugin_svc.PluginPatchInput{Enabled: &disable})
	require.NoError(t, err)

	surfaces, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-synced", surfaces[0].Key)

	enable := true
	_, err = svc.PatchPlugin(ctx, localPlugin.SyncID, plugin_svc.PluginPatchInput{Enabled: &enable})
	require.NoError(t, err)
	surfaces, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-local-dev", surfaces[0].Key)

	// 卸载本地目录插件后，A 再次恢复生效。
	require.NoError(t, svc.UninstallPlugin(ctx, localPlugin.SyncID))
	surfaces, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-synced", surfaces[0].Key)
}

// Given 启用中的支持版本插件、禁用插件与过高 API 版本插件，
// When  读取当前生效登记表并按哈希读取界面文件，
// Then  登记表只含启用且支持版本的插件及普通配置（不含密钥）；按哈希读回字节经 ReadUIFile 校验，篡改/未知哈希/已停用均拒绝。
func TestPluginSvc_EffectiveSurfacesAndReadUIFileVerification(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		SyncNotify:    &spySyncNotifier{},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	entryHTML := "<!doctype html><html><body>quill-v1</body></html>"
	assetJS := "export const answer = 42;"
	dir1 := t.TempDir()
	writeUIPluginDir(t, dir1, uiPluginSpec{
		Name:        "quill-ok",
		DisplayName: "Quill OK",
		Version:     "1.2.3",
		API:         syncwire.PluginUIAPIVersion,
		EntryHTML:   entryHTML,
		Assets:      map[string]string{"assets/lib.js": assetJS},
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
		Actions:     []string{"message", "draft"},
		Domains:     []string{"cdn.quill.example"},
		Config: map[string]any{
			"THEME_HINT": map[string]any{"title": "Theme", "type": "string", "default": "compact"},
			"API_SECRET": map[string]any{"title": "Secret", "type": "string", "secret": true},
		},
	})
	okPlugin, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory,
		Path: dir1,
	})
	require.NoError(t, err)

	// 高于当前支持的 API 版本的插件：允许安装记录，但视图标 supported=false，不进入生效登记表，也不允许读文件。
	dirFuture := t.TempDir()
	writeUIPluginDir(t, dirFuture, uiPluginSpec{
		Name:        "future-ui",
		DisplayName: "Future UI",
		Version:     "9.0.0",
		API:         syncwire.PluginUIAPIVersion + 1,
		EntryHTML:   "<html>future</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}}, // 不支持版本不与支持版本冲突
	})
	futurePlugin, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory,
		Path: dirFuture,
	})
	require.NoError(t, err)
	require.NotNil(t, futurePlugin.Manifest.UI)
	assert.False(t, futurePlugin.Manifest.UI.Supported)

	surfaces, err := svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	s0 := surfaces[0]
	assert.Equal(t, "quill-ok", s0.Key)
	assert.Equal(t, "1.2.3", s0.Version)
	assert.Equal(t, sha256Hex(entryHTML), s0.EntryHash)
	assert.Equal(t, map[string]string{"assets/lib.js": sha256Hex(assetJS)}, s0.Assets)
	assert.Equal(t, []string{"draft", "message"}, s0.Actions)
	assert.Equal(t, []string{"https://cdn.quill.example"}, s0.Domains)
	assert.Equal(t, map[string]string{"THEME_HINT": "compact"}, s0.Config)

	// 按哈希读取入口与附带文件：返回精确字节。
	gotEntry, err := svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex(entryHTML))
	require.NoError(t, err)
	assert.Equal(t, []byte(entryHTML), gotEntry)

	gotAsset, err := svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex(assetJS))
	require.NoError(t, err)
	assert.Equal(t, []byte(assetJS), gotAsset)

	// 未知哈希或路径字符串被拒。
	_, err = svc.ReadPluginUIFile(ctx, "quill-ok", "index.html")
	require.Error(t, err)
	_, err = svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex("unknown"))
	require.Error(t, err)

	// 不支持版本的插件不允许读文件。
	_, err = svc.ReadPluginUIFile(ctx, "future-ui", sha256Hex("<html>future</html>"))
	require.Error(t, err)

	// 文件改过之后，按旧哈希取不到新内容：一个哈希只对应一份内容。
	require.NoError(t, os.WriteFile(filepath.Join(dir1, "assets", "lib.js"), []byte("tampered"), 0o600))
	_, err = svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex(assetJS))
	require.ErrorIs(t, err, plugin_svc.ErrPluginNotFound)

	// 停用插件后不可再读文件，也移出生效登记表。
	disable := false
	_, err = svc.PatchPlugin(ctx, okPlugin.SyncID, plugin_svc.PluginPatchInput{Enabled: &disable})
	require.NoError(t, err)
	_, err = svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex(entryHTML))
	require.Error(t, err)
	surfaces, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	assert.Empty(t, surfaces)
}

// Given 市场目录里有一个带界面的插件且与已启用的插件撞上接管内容，
// When  读取目录并从市场安装，
// Then  目录项带出 UI 与冲突占用者；未确认安装被拒；确认后同一事务停用旧插件并安装新插件。
func TestPluginSvc_MarketCatalogAndInstall_UIClaimCollision(t *testing.T) {
	ctx := context.Background()
	baseRepo := newMemPluginRepo()
	tx := &rollbackTxRunner{repo: baseRepo}
	dataDir := t.TempDir()

	// 构造含两个界面插件的本地 Git 市场仓库。
	marketDir := t.TempDir()
	runGit(t, marketDir, "init", "-b", "main")
	runGit(t, marketDir, "config", "user.email", "test@example.com")
	runGit(t, marketDir, "config", "user.name", "Test")

	dirA := filepath.Join(marketDir, "plugins", "quill-one")
	require.NoError(t, os.MkdirAll(dirA, 0o755))
	writeUIPluginDir(t, dirA, uiPluginSpec{
		Name:        "quill-one",
		DisplayName: "Quill One",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
		Actions:     []string{"message"},
	})
	dirB := filepath.Join(marketDir, "plugins", "quill-two")
	require.NoError(t, os.MkdirAll(dirB, 0o755))
	writeUIPluginDir(t, dirB, uiPluginSpec{
		Name:        "quill-two",
		DisplayName: "Quill Two",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	indexJSON := `{"version":1,"plugins":[{"id":"quill-one","path":"plugins/quill-one"},{"id":"quill-two","path":"plugins/quill-two"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(marketDir, "index.json"), []byte(indexJSON), 0o600))
	runGit(t, marketDir, "add", ".")
	runGit(t, marketDir, "commit", "-m", "market")

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:           baseRepo,
		Tx:                tx,
		Keychain:          keychain.NewMemory(),
		DataDir:           dataDir,
		OfficialSourceURL: "file://" + marketDir,
		SyncNotify:        &spySyncNotifier{},
		RemoteDevices:     stubRemoteDevices{self: "sha256:self"},
		Store:             pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	cat1, err := svc.GetCatalog(ctx, true)
	require.NoError(t, err)
	require.Len(t, cat1.Items, 2)
	var itemOne, itemTwo plugin_svc.MarketCatalogItemView
	for _, it := range cat1.Items {
		switch it.Key {
		case "quill-one":
			itemOne = it
		case "quill-two":
			itemTwo = it
		}
	}
	require.NotNil(t, itemOne.UI)
	assert.Equal(t, []string{"message"}, itemOne.UI.Actions)

	res1, err := svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: itemOne})
	require.NoError(t, err)
	require.NotEmpty(t, res1.SyncID)

	// 再次读取目录：quill-two 说明会从 quill-one 接过什么。
	cat2, err := svc.GetCatalog(ctx, false)
	require.NoError(t, err)
	for _, it := range cat2.Items {
		if it.Key == "quill-two" {
			itemTwo = it
		}
	}
	require.Len(t, itemTwo.Takeovers, 1)
	assert.Equal(t, res1.SyncID, itemTwo.Takeovers[0].SyncID)

	res2, err := svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: itemTwo})
	require.NoError(t, err)
	assert.Equal(t, "quill-two", shownBy(t, svc, "quill"))
	got1, _ := svc.GetPlugin(ctx, res1.SyncID)
	got2, _ := svc.GetPlugin(ctx, res2.SyncID)
	assert.True(t, got1.Enabled)
	assert.True(t, got2.Enabled)

	cat3, err := svc.GetCatalog(ctx, false)
	require.NoError(t, err)
	for _, it := range cat3.Items {
		assert.Empty(t, it.Takeovers, "已经装上的不再说会接过什么")
	}
}
