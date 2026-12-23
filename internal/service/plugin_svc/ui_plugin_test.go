package plugin_svc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type spyTxRunner struct {
	calls int
}

func (s *spyTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	s.calls++
	return fn(ctx)
}

// rollbackRepo 包装 memPluginRepo，在事务失败时回滚对内存行的变更，用来证明冲突替换确实运行在同一事务里。
type rollbackRepo struct {
	*memPluginRepo
	failCreate bool
	failUpdate int // >0 时在第 N 次 Update 返回错误
	updates    int
}

func (r *rollbackRepo) Create(ctx context.Context, p *plugin_entity.Plugin) error {
	if r.failCreate {
		return errors.New("simulated create failure")
	}
	return r.memPluginRepo.Create(ctx, p)
}

func (r *rollbackRepo) Update(ctx context.Context, p *plugin_entity.Plugin) error {
	r.updates++
	if r.failUpdate > 0 && r.updates == r.failUpdate {
		return errors.New("simulated update failure")
	}
	return r.memPluginRepo.Update(ctx, p)
}

type rollbackTxRunner struct {
	repo  *memPluginRepo
	calls int
}

func (tx *rollbackTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	tx.calls++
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
	Config      map[string]any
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
	assert.Empty(t, preview.Conflicts)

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

// Given 已启用的插件 A 接管了 <quill>，
// When  安装、启用或更新到同样接管 <quill> 的插件 B，
// Then  未确认时返回占用者名称且什么都不改；确认后在同一事务里停用 A 并启用/保存 B，失败时整笔回滚。
func TestPluginSvc_ClaimCollision_InstallEnableUpdateRequireConfirmationAndSwapAtomically(t *testing.T) {
	ctx := context.Background()
	baseRepo := newMemPluginRepo()
	repo := &rollbackRepo{memPluginRepo: baseRepo}
	tx := &rollbackTxRunner{repo: baseRepo}
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Tx:            tx,
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		SyncNotify:    &spySyncNotifier{},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	repoA, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-alpha",
		DisplayName: "Quill Alpha",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	repoB, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-beta",
		DisplayName: "Quill Beta",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})

	pluginA, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoA,
	})
	require.NoError(t, err)

	// 1. 预检 B 时报告冲突占用者 A。
	previewB, err := svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoB,
	})
	require.NoError(t, err)
	require.Len(t, previewB.Conflicts, 1)
	assert.Equal(t, pluginA.SyncID, previewB.Conflicts[0].SyncID)
	assert.Equal(t, "Quill Alpha", previewB.Conflicts[0].Name)

	// 2. 未带 ReplaceSyncIDs 安装 B：拒绝并返回占用者，A 仍启用、B 未落库。
	_, err = svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoB,
	})
	var conflictErr *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflictErr)
	assert.False(t, conflictErr.LocalOverride)
	require.Len(t, conflictErr.Conflicts, 1)
	assert.Equal(t, "Quill Alpha", conflictErr.Conflicts[0].Name)
	assert.Equal(t, plugin_svc.ReasonClaimConflict, plugin_svc.ReasonCodeOf(err))

	gotA, err := svc.GetPlugin(ctx, pluginA.SyncID)
	require.NoError(t, err)
	assert.True(t, gotA.Enabled)
	all, err := svc.ListPlugins(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// 3. 事务中途创建 B 失败时，停用 A 也一起回滚。
	repo.failCreate = true
	_, err = svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:           syncwire.PluginSourceGit,
		URL:            "file://" + repoB,
		ReplaceSyncIDs: []string{pluginA.SyncID},
	})
	require.Error(t, err)
	repo.failCreate = false
	gotA, _ = svc.GetPlugin(ctx, pluginA.SyncID)
	assert.True(t, gotA.Enabled, "rolled-back tx must keep occupant enabled")

	// 4. 确认替换安装 B：在一次事务里停用 A、创建并启用 B。
	txBefore := tx.calls
	pluginB, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:           syncwire.PluginSourceGit,
		URL:            "file://" + repoB,
		ReplaceSyncIDs: []string{pluginA.SyncID},
	})
	require.NoError(t, err)
	assert.Equal(t, txBefore+1, tx.calls, "disable old and create new must happen in one transaction")
	assert.True(t, pluginB.Enabled)
	gotA, _ = svc.GetPlugin(ctx, pluginA.SyncID)
	assert.False(t, gotA.Enabled)

	// 5. 重新启用 A 时与 B 冲突：不带 ReplaceSyncIDs 拒绝且 B 保持启用；确认后一次事务停 B 启 A。
	enable := true
	_, err = svc.PatchPlugin(ctx, pluginA.SyncID, plugin_svc.PluginPatchInput{Enabled: &enable})
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "Quill Beta", conflictErr.Conflicts[0].Name)
	gotB, _ := svc.GetPlugin(ctx, pluginB.SyncID)
	assert.True(t, gotB.Enabled)

	txBefore = tx.calls
	patchedA, err := svc.PatchPlugin(ctx, pluginA.SyncID, plugin_svc.PluginPatchInput{
		Enabled:        &enable,
		ReplaceSyncIDs: []string{pluginB.SyncID},
	})
	require.NoError(t, err)
	assert.Equal(t, txBefore+1, tx.calls)
	assert.True(t, patchedA.Enabled)
	gotB, _ = svc.GetPlugin(ctx, pluginB.SyncID)
	assert.False(t, gotB.Enabled)

	// 6. 安装不冲突的插件 C（接管 fence:spark），再把 C 更新到新增 <quill> 的 v2：冲突并在确认后原子替换 A。
	repoC, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "spark-gamma",
		DisplayName: "Spark Gamma",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "fence", "name": "spark"}},
	})
	pluginC, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoC,
	})
	require.NoError(t, err)

	writeUIPluginDir(t, repoC, uiPluginSpec{
		Name:        "spark-gamma",
		DisplayName: "Spark Gamma",
		Version:     "2.0.0",
		Claims: []map[string]any{
			{"placement": "fence", "name": "spark"},
			{"placement": "tag", "name": "quill"},
		},
	})
	runGit(t, repoC, "add", ".")
	runGit(t, repoC, "commit", "-m", "v2 adds quill")

	updPreview, err := svc.PreviewUpdate(ctx, pluginC.SyncID)
	require.NoError(t, err)
	assert.True(t, updPreview.HasUpdate)
	require.Len(t, updPreview.Conflicts, 1)
	assert.Equal(t, pluginA.SyncID, updPreview.Conflicts[0].SyncID)

	// 带了 diff confirmToken 但没带 ReplaceSyncIDs：仍返回冲突，A 与 C 均不变。
	_, err = svc.UpdatePlugin(ctx, pluginC.SyncID, updPreview.ConfirmToken)
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "Quill Alpha", conflictErr.Conflicts[0].Name)
	gotA, _ = svc.GetPlugin(ctx, pluginA.SyncID)
	gotC, _ := svc.GetPlugin(ctx, pluginC.SyncID)
	assert.True(t, gotA.Enabled)
	assert.Equal(t, "1.0.0", gotC.Version)

	// 带上 confirmToken 与 ReplaceSyncIDs：一次事务停用 A、更新 C 到 2.0.0。
	txBefore = tx.calls
	updatedC, err := svc.UpdatePlugin(ctx, pluginC.SyncID, updPreview.ConfirmToken, pluginA.SyncID)
	require.NoError(t, err)
	assert.Equal(t, txBefore+1, tx.calls)
	assert.Equal(t, "2.0.0", updatedC.Version)
	gotA, _ = svc.GetPlugin(ctx, pluginA.SyncID)
	assert.False(t, gotA.Enabled)
}

// Given 常规插件 A 正在接管 <quill>，
// When  安装同样接管 <quill> 的本地目录插件 L 并确认，
// Then  未确认前不变；确认后 L 在本机优先接管且不改 A 的启用状态、不触发 A 同步；停用或卸载 L 后 A 立刻恢复接管。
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

	// 未确认：报错并标明 LocalOverride=true，A 不变，登记表仍是 A。
	_, err = svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory,
		Path: localDir,
	})
	var conflictErr *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflictErr)
	assert.True(t, conflictErr.LocalOverride)
	require.Len(t, conflictErr.Conflicts, 1)
	assert.Equal(t, "Quill Synced", conflictErr.Conflicts[0].Name)

	// 确认安装本地目录插件：A 保持 enabled=true，且没有发任何针对 A 的同步更新。
	localPlugin, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:           plugin_entity.SourceDirectory,
		Path:           localDir,
		ReplaceSyncIDs: []string{pluginA.SyncID},
	})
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

	// 停用本地目录插件后，A 立刻重新生效。
	disable := false
	_, err = svc.PatchPlugin(ctx, localPlugin.SyncID, plugin_svc.PluginPatchInput{Enabled: &disable})
	require.NoError(t, err)

	surfaces, err = svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-synced", surfaces[0].Key)

	// 重新启用本地目录插件再次需要确认，确认后仍不改动 A 的启用状态。
	enable := true
	_, err = svc.PatchPlugin(ctx, localPlugin.SyncID, plugin_svc.PluginPatchInput{Enabled: &enable})
	require.ErrorAs(t, err, &conflictErr)
	assert.True(t, conflictErr.LocalOverride)

	_, err = svc.PatchPlugin(ctx, localPlugin.SyncID, plugin_svc.PluginPatchInput{
		Enabled:        &enable,
		ReplaceSyncIDs: []string{pluginA.SyncID},
	})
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

	// 磁盘文件被篡改后，ReadUIFile 哈希校验失败。
	require.NoError(t, os.WriteFile(filepath.Join(dir1, "assets", "lib.js"), []byte("tampered"), 0o600))
	_, err = svc.ReadPluginUIFile(ctx, "quill-ok", sha256Hex(assetJS))
	require.Error(t, err)
	assert.True(t, errors.Is(err, pluginspec.ErrContentMismatch))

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

// Given 桌面端已登录账号，
// When  安装无界面插件、本地目录界面插件与远端 Git 界面插件，
// Then  无界面插件与本地目录插件继续走本机，远端 Git 界面插件落入预留的 server 接缝且不写本地库。
func TestPluginSvc_SignedInSeam_RoutesOnlyNonDirectoryUIPluginsToServer(t *testing.T) {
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

	svc.OnAccountLogin(ctx, "https://hub.example#42")

	// 1. 无界面的插件照常本机安装。
	plainRepo, _ := createGitPluginRepo(t, "plain-tool", "1.0.0", []string{"network"})
	plainView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + plainRepo,
	})
	require.NoError(t, err)
	assert.Equal(t, "plain-tool", plainView.Key)

	// 2. 本地目录界面插件照常本机安装。
	localDir := t.TempDir()
	writeUIPluginDir(t, localDir, uiPluginSpec{
		Name:        "local-ui-tool",
		DisplayName: "Local UI",
		Version:     "0.1.0",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	localView, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory,
		Path: localDir,
	})
	require.NoError(t, err)
	assert.True(t, localView.LocalOnly)

	// 3. 已登录时的非本地目录界面插件走 server 接缝（任务 17 实现），不写入本地库。
	gitUIRepo, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "remote-ui-tool",
		DisplayName: "Remote UI",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "fence", "name": "spark"}},
	})
	_, err = svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + gitUIRepo,
	})
	require.ErrorIs(t, err, plugin_svc.ErrServerUIInstallRequired)

	all, err := svc.ListPlugins(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 2, "remote UI plugin must not be persisted locally when signed in")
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

	// 再次读取目录：quill-two 列出与 quill-one 的冲突。
	cat2, err := svc.GetCatalog(ctx, false)
	require.NoError(t, err)
	for _, it := range cat2.Items {
		if it.Key == "quill-two" {
			itemTwo = it
		}
	}
	require.Len(t, itemTwo.Conflicts, 1)
	assert.Equal(t, res1.SyncID, itemTwo.Conflicts[0].SyncID)

	// 未确认安装 quill-two 被拒。
	_, err = svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: itemTwo})
	var conflictErr *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "Quill One", conflictErr.Conflicts[0].Name)

	// 确认替换安装 quill-two：同一事务停用 quill-one 并启用 quill-two。
	txBefore := tx.calls
	res2, err := svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{
		Item:           itemTwo,
		ReplaceSyncIDs: []string{res1.SyncID},
	})
	require.NoError(t, err)
	assert.Equal(t, txBefore+1, tx.calls)
	require.NotEmpty(t, res2.SyncID)

	got1, _ := svc.GetPlugin(ctx, res1.SyncID)
	got2, _ := svc.GetPlugin(ctx, res2.SyncID)
	assert.False(t, got1.Enabled)
	assert.True(t, got2.Enabled)
}

// Given 账号插件 A 与本地目录插件 L 同时启用且都接管 <quill>（L 在本机胜出），另有插件 C 接管 spark 代码块，
// When  A 更新到接管项不变的 v2，以及更新到新增 spark 代码块的 v3，
// Then  v2 不报冲突、A 与 L 都保持启用且 L 仍在本机胜出；v3 只报与 C 在 spark 上的冲突，确认替换 C 后 L 仍保持启用且继续胜出 <quill>。
func TestPluginSvc_UpdateChecksOnlyNewlyAddedClaims(t *testing.T) {
	ctx := context.Background()
	baseRepo := newMemPluginRepo()
	tx := &rollbackTxRunner{repo: baseRepo}
	dataDir := t.TempDir()
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       baseRepo,
		Tx:            tx,
		Keychain:      keychain.NewMemory(),
		DataDir:       dataDir,
		SyncNotify:    &spySyncNotifier{},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		Store:         pluginstore.New(filepath.Join(dataDir, "store"), pluginstore.WithAllowFileGit(true)),
	})
	defer func() { _ = svc.Close(ctx) }()

	repoA, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-acct",
		DisplayName: "Quill Account",
		Version:     "1.0.0",
		EntryHTML:   "<html>acct-v1</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	pluginA, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoA,
	})
	require.NoError(t, err)

	localDir := t.TempDir()
	writeUIPluginDir(t, localDir, uiPluginSpec{
		Name:        "quill-local",
		DisplayName: "Quill Local",
		Version:     "0.1.0",
		EntryHTML:   "<html>local-v1</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	pluginL, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type:           plugin_entity.SourceDirectory,
		Path:           localDir,
		ReplaceSyncIDs: []string{pluginA.SyncID},
	})
	require.NoError(t, err)

	repoC, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "spark-third",
		DisplayName: "Spark Third",
		Version:     "1.0.0",
		Claims:      []map[string]any{{"placement": "fence", "name": "spark"}},
	})
	pluginC, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoC,
	})
	require.NoError(t, err)

	// 1. A 升到 v2，接管项仍是 <quill>（无新增接管项）：预览与更新均不报冲突，L 不受影响且仍胜出。
	writeUIPluginDir(t, repoA, uiPluginSpec{
		Name:        "quill-acct",
		DisplayName: "Quill Account",
		Version:     "2.0.0",
		EntryHTML:   "<html>acct-v2</html>",
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	runGit(t, repoA, "add", ".")
	runGit(t, repoA, "commit", "-m", "v2 same claims")

	prev2, err := svc.PreviewUpdate(ctx, pluginA.SyncID)
	require.NoError(t, err)
	assert.True(t, prev2.HasUpdate)
	assert.Empty(t, prev2.Conflicts, "unchanged claims must not report conflict with local directory plugin")

	upd2, err := svc.UpdatePlugin(ctx, pluginA.SyncID, prev2.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", upd2.Version)
	gotL, _ := svc.GetPlugin(ctx, pluginL.SyncID)
	assert.True(t, gotL.Enabled, "local directory plugin must stay enabled")

	surfaces, err := svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	var quillOwner string
	for _, s := range surfaces {
		for _, c := range s.Claims {
			if c.Placement == "tag" && c.Name == "quill" {
				quillOwner = s.Key
			}
		}
	}
	assert.Equal(t, "quill-local", quillOwner, "local directory plugin must still win on this device")

	// 2. A 升到 v3，新增 fence:spark：只报与 C 在 spark 上的冲突，不报与 L 在 quill 上的冲突。
	writeUIPluginDir(t, repoA, uiPluginSpec{
		Name:        "quill-acct",
		DisplayName: "Quill Account",
		Version:     "3.0.0",
		EntryHTML:   "<html>acct-v3</html>",
		Claims: []map[string]any{
			{"placement": "tag", "name": "quill"},
			{"placement": "fence", "name": "spark"},
		},
	})
	runGit(t, repoA, "add", ".")
	runGit(t, repoA, "commit", "-m", "v3 adds spark")

	prev3, err := svc.PreviewUpdate(ctx, pluginA.SyncID)
	require.NoError(t, err)
	require.Len(t, prev3.Conflicts, 1)
	assert.Equal(t, pluginC.SyncID, prev3.Conflicts[0].SyncID)
	assert.Equal(t, "Spark Third", prev3.Conflicts[0].Name)
	assert.Equal(t, []plugin_svc.PluginUIClaimView{{Placement: "fence", Name: "spark"}}, prev3.Conflicts[0].Claims)

	_, err = svc.UpdatePlugin(ctx, pluginA.SyncID, prev3.ConfirmToken)
	var conflictErr *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflictErr)
	require.Len(t, conflictErr.Conflicts, 1)
	assert.Equal(t, pluginC.SyncID, conflictErr.Conflicts[0].SyncID)

	upd3, err := svc.UpdatePlugin(ctx, pluginA.SyncID, prev3.ConfirmToken, pluginC.SyncID)
	require.NoError(t, err)
	assert.Equal(t, "3.0.0", upd3.Version)
	gotC, _ := svc.GetPlugin(ctx, pluginC.SyncID)
	gotL, _ = svc.GetPlugin(ctx, pluginL.SyncID)
	assert.False(t, gotC.Enabled)
	assert.True(t, gotL.Enabled, "confirming replacement of C must NOT disable local directory plugin L")

	// 3. 旧版本 API 不受支持时视为没有接管项，升级到受支持版本且与已有启用插件撞上时必须报冲突。
	repoFuture, _ := createGitUIPluginRepo(t, uiPluginSpec{
		Name:        "quill-future-upd",
		DisplayName: "Quill Future",
		Version:     "1.0.0",
		API:         syncwire.PluginUIAPIVersion + 1,
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	pluginF, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: syncwire.PluginSourceGit,
		URL:  "file://" + repoFuture,
	})
	require.NoError(t, err)

	writeUIPluginDir(t, repoFuture, uiPluginSpec{
		Name:        "quill-future-upd",
		DisplayName: "Quill Future",
		Version:     "2.0.0",
		API:         syncwire.PluginUIAPIVersion,
		Claims:      []map[string]any{{"placement": "tag", "name": "quill"}},
	})
	runGit(t, repoFuture, "add", ".")
	runGit(t, repoFuture, "commit", "-m", "v2 supported api")

	prevF, err := svc.PreviewUpdate(ctx, pluginF.SyncID)
	require.NoError(t, err)
	assert.NotEmpty(t, prevF.Conflicts, "unsupported-api old version counts as having no claims")
}
