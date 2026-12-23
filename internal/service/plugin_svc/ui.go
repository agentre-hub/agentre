package plugin_svc

import (
	"cmp"
	"context"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func manifestUIToView(ui *syncwire.PluginManifestUI) *PluginManifestUIView {
	if ui == nil {
		return nil
	}
	claims := make([]PluginUIClaimView, 0, len(ui.Claims))
	for _, c := range ui.Claims {
		claims = append(claims, PluginUIClaimView{
			Placement: c.Placement,
			Name:      c.Name,
		})
	}
	return &PluginManifestUIView{
		API:                   ui.API,
		Supported:             ui.APISupported(),
		Claims:                claims,
		Actions:               slices.Clone(ui.Actions),
		Domains:               slices.Clone(ui.Domains),
		UnsupportedPlacements: slices.Clone(ui.UnsupportedPlacements),
	}
}

func isUIOnlyManifest(m syncwire.PluginManifest) bool {
	return m.UI != nil &&
		len(m.Servers) == 0 &&
		len(m.Skills) == 0 &&
		len(m.Events) == 0 &&
		len(m.Callbacks) == 0
}

func isDirectoryPlugin(row *plugin_entity.Plugin) bool {
	if row == nil {
		return false
	}
	src, _ := row.GetSource()
	return src.Type == plugin_entity.SourceDirectory
}

// directoryUI 是本机目录插件现在的界面：文件以目录里现在的为准，作者改完不必重新添加；接管的内容、动作
// 与联网范围仍是添加时确认过的。目录此刻读不通时用记下的。
func directoryUI(row *plugin_entity.Plugin, src plugin_entity.Source, recorded *syncwire.PluginManifestUI) *syncwire.PluginManifestUI {
	if recorded == nil {
		return nil
	}
	parsed, _, err := pluginspec.ParsePlugin(directoryOf(row, src))
	if err != nil || parsed.Agentre.UI == nil {
		return recorded
	}
	ui := recorded.Clone()
	ui.Entry, ui.Assets = parsed.Agentre.UI.Entry, parsed.Agentre.UI.Assets
	return ui
}

func directoryOf(row *plugin_entity.Plugin, src plugin_entity.Source) string {
	return strings.TrimSpace(cmp.Or(row.LocalDir, src.Path))
}

// addedUIClaimsForUpdate 返回新版本相对已安装旧版本新增的接管项。
// 旧版本无界面或接口版本不受支持时，视为旧版本没有生效的接管项；新版本无界面或不受支持时返回 nil。
func addedUIClaimsForUpdate(oldUI, newUI *syncwire.PluginManifestUI) *syncwire.PluginManifestUI {
	if newUI == nil || !newUI.APISupported() || len(newUI.Claims) == 0 {
		return nil
	}
	oldKeys := make(map[string]struct{})
	if oldUI != nil && oldUI.APISupported() {
		for _, c := range oldUI.Claims {
			oldKeys[plugingate.SurfaceClaimKey(c)] = struct{}{}
		}
	}
	var added []syncwire.PluginUIClaim
	for _, c := range newUI.Claims {
		if _, existed := oldKeys[plugingate.SurfaceClaimKey(c)]; !existed {
			added = append(added, c)
		}
	}
	if len(added) == 0 {
		return nil
	}
	return &syncwire.PluginManifestUI{
		API:    newUI.API,
		Claims: added,
	}
}

func findClaimConflictsInRows(
	rows []*plugin_entity.Plugin,
	excludeSyncID string,
	excludeKey string,
	ui *syncwire.PluginManifestUI,
) ([]PluginClaimConflictView, []*plugin_entity.Plugin) {
	if ui == nil || !ui.APISupported() || len(ui.Claims) == 0 {
		return nil, nil
	}
	wanted := make(map[string]syncwire.PluginUIClaim, len(ui.Claims))
	for _, c := range ui.Claims {
		wanted[plugingate.SurfaceClaimKey(c)] = c
	}

	var conflicts []PluginClaimConflictView
	var occupants []*plugin_entity.Plugin
	for _, row := range rows {
		if row == nil || !row.Enabled {
			continue
		}
		if excludeSyncID != "" && row.SyncID == excludeSyncID {
			continue
		}
		if excludeKey != "" && row.Key == excludeKey {
			continue
		}
		m, _ := row.GetManifest()
		if m.UI == nil || !m.UI.APISupported() || len(m.UI.Claims) == 0 {
			continue
		}
		var overlapping []PluginUIClaimView
		for _, c := range m.UI.Claims {
			if _, ok := wanted[plugingate.SurfaceClaimKey(c)]; ok {
				overlapping = append(overlapping, PluginUIClaimView{
					Placement: c.Placement,
					Name:      c.Name,
				})
			}
		}
		if len(overlapping) == 0 {
			continue
		}
		conflicts = append(conflicts, PluginClaimConflictView{
			SyncID: row.SyncID,
			Name:   row.Name,
			Claims: overlapping,
		})
		occupants = append(occupants, row)
	}
	return conflicts, occupants
}

func (s *Service) findClaimConflicts(
	ctx context.Context,
	excludeSyncID string,
	excludeKey string,
	ui *syncwire.PluginManifestUI,
) ([]PluginClaimConflictView, []*plugin_entity.Plugin, error) {
	if s.pluginsRepo == nil || ui == nil || !ui.APISupported() || len(ui.Claims) == 0 {
		return nil, nil, nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	conflicts, occupants := findClaimConflictsInRows(rows, excludeSyncID, excludeKey, ui)
	return conflicts, occupants, nil
}

func allConflictsConfirmed(conflicts []PluginClaimConflictView, replaceSyncIDs []string) bool {
	if len(conflicts) == 0 {
		return true
	}
	confirmed := make(map[string]struct{}, len(replaceSyncIDs))
	for _, id := range replaceSyncIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			confirmed[trimmed] = struct{}{}
		}
	}
	for _, c := range conflicts {
		if _, ok := confirmed[c.SyncID]; !ok {
			return false
		}
	}
	return true
}

func isLocalDirectoryOverride(candidateIsDir bool, occupants []*plugin_entity.Plugin) bool {
	if !candidateIsDir {
		return false
	}
	for _, occ := range occupants {
		if !isDirectoryPlugin(occ) {
			return true
		}
	}
	return false
}

// ListEffectiveSurfaces 返回当前生效的界面接管登记表：只含已启用且接口版本受支持的插件，
// 本地目录插件在本机优先于其他插件，配置项只含非密钥字段。
func (s *Service) ListEffectiveSurfaces(ctx context.Context) ([]PluginSurfaceView, error) {
	ordered, err := s.surfacePlugins(ctx)
	if err != nil {
		return nil, err
	}
	versions := make([]string, len(ordered))
	surfaces := make([]plugingate.SurfacePlugin, len(ordered))
	for i, row := range ordered {
		surfaces[i].SyncID = row.SyncID
		versions[i], surfaces[i].UI = s.surfaceUI(row)
	}
	claims := plugingate.EffectiveSurfaceClaims(surfaces)
	out := make([]PluginSurfaceView, 0, len(ordered))
	for i, row := range ordered {
		if len(claims[row.SyncID]) == 0 {
			continue
		}
		manifest, _ := row.GetManifest()
		ui, version := surfaces[i].UI, versions[i]
		claimViews := make([]PluginUIClaimView, 0, len(claims[row.SyncID]))
		for _, c := range claims[row.SyncID] {
			claimViews = append(claimViews, PluginUIClaimView{Placement: c.Placement, Name: c.Name})
		}

		assets := make(map[string]string, len(ui.Assets))
		for _, a := range ui.Assets {
			if a.Path != "" && a.SHA256 != "" {
				assets[a.Path] = a.SHA256
			}
		}
		cfg, _ := row.GetConfig()
		safeCfg := filterConfigForManifest(cfg, manifest)

		out = append(out, PluginSurfaceView{
			SyncID:    row.SyncID,
			Key:       row.Key,
			Version:   version,
			EntryHash: ui.Entry.SHA256,
			Claims:    claimViews,
			Actions:   slices.Clone(ui.Actions),
			Domains:   slices.Clone(ui.Domains),
			Assets:    assets,
			Config:    safeCfg,
			LocalOnly: row.LocalOnly,
		})
	}
	return out, nil
}

// ReadPluginUIFile 按插件与内容哈希读取单个界面文件；前端不提供路径，内容都按清单登记的哈希与大小核对过。
func (s *Service) ReadPluginUIFile(ctx context.Context, pluginKey, sha256Hex string) ([]byte, error) {
	if s.pluginsRepo == nil {
		return nil, ErrPluginNotFound
	}
	pluginKey = strings.TrimSpace(pluginKey)
	sha256Hex = strings.ToLower(strings.TrimSpace(sha256Hex))
	if pluginKey == "" || !isValidSHA256Hex(sha256Hex) {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("plugin key and sha256 hash are required")
	}

	row, err := s.pluginsRepo.FindByKey(ctx, pluginKey)
	if err != nil {
		return nil, err
	}
	if row == nil {
		row, err = s.pluginsRepo.FindBySyncID(ctx, pluginKey)
		if err != nil {
			return nil, err
		}
	}
	if row == nil {
		return nil, ErrPluginNotFound
	}
	if !row.Enabled {
		return nil, pluginrpc.ErrPluginDisabled
	}

	manifest, err := row.GetManifest()
	if err != nil || manifest.UI == nil || !manifest.UI.APISupported() {
		return nil, pluginrpc.ErrPluginUnavailable.WithMessage("plugin UI is not available on this version")
	}

	src, err := row.GetSource()
	if err != nil {
		return nil, err
	}
	ui := manifest.UI
	if src.Type == plugin_entity.SourceDirectory {
		ui = directoryUI(row, src, ui)
	}
	var matched syncwire.PluginUIFile
	found := false
	for _, f := range ui.Files() {
		if strings.EqualFold(f.SHA256, sha256Hex) {
			matched = f
			found = true
			break
		}
	}
	if !found {
		if read, ok := s.bundledUIFile(row.Key, src, sha256Hex); ok {
			return read()
		}
		return nil, ErrPluginNotFound.WithMessage("UI file hash not found in plugin manifest")
	}

	if src.Type != plugin_entity.SourceDirectory {
		return s.readInstalledUIFile(ctx, row, src, matched)
	}
	dir, err := s.resolvePluginDir(ctx, row, src)
	if err != nil {
		return nil, err
	}
	return pluginspec.ReadUIFile(dir, matched)
}

func (s *Service) resolvePluginDir(ctx context.Context, row *plugin_entity.Plugin, src plugin_entity.Source) (string, error) {
	switch src.Type {
	case plugin_entity.SourceDirectory:
		dir := directoryOf(row, src)
		if dir == "" {
			return "", ErrPluginNotFound
		}
		return dir, nil
	case syncwire.PluginSourceGit, syncwire.PluginSourceIndex:
		if dir, _, ok := s.lookupCachedPluginFiles(row, src); ok {
			return dir, nil
		}
		if s.store == nil {
			return "", pluginrpc.ErrPluginUnavailable.WithMessage("plugin store unavailable")
		}
		fetched, err := s.store.Fetch(ctx, pluginstore.Source{
			ID:      row.Key,
			Kind:    pluginstore.KindPlugin,
			Type:    src.Type,
			URL:     src.URL,
			Ref:     src.Ref,
			Commit:  src.Commit,
			Version: row.Version,
			Path:    src.Path,
			Archive: src.Archive,
			SHA256:  src.SHA256,
		})
		if err != nil {
			return "", err
		}
		s.fetchMu.Lock()
		if fetched.Dir != "" && fetched.Plugin != nil {
			s.fetchedDirs[row.SyncID] = cachedFetchedDir{
				sourceKey: pluginSourceKey(src),
				dir:       fetched.Dir,
				plugin:    fetched.Plugin,
			}
		}
		s.fetchMu.Unlock()
		return fetched.Dir, nil
	default:
		return "", ErrPluginNotFound
	}
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
