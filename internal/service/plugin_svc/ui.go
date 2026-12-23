package plugin_svc

import (
	"cmp"
	"context"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type uiInstallMode int

const (
	uiInstallLocal uiInstallMode = iota
	uiInstallViaServer
)

// decideUIInstallMode 决定带界面插件的安装、更新或启用走本机还是经 server（任务 17 接入 server 路径）：
// - 无界面插件与本地目录插件始终走本机；
// - 未登录账号走本机；
// - 已登录且非本地目录的界面插件走 server。
func (s *Service) decideUIInstallMode(srcType string, hasUI bool) uiInstallMode {
	if !hasUI || srcType == plugin_entity.SourceDirectory {
		return uiInstallLocal
	}
	if s.isSignedIn() {
		return uiInstallViaServer
	}
	return uiInstallLocal
}

func (s *Service) isSignedIn() bool {
	s.accountMu.Lock()
	signedIn := strings.TrimSpace(s.lastAcct) != ""
	s.accountMu.Unlock()
	return signedIn
}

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

func claimKey(c syncwire.PluginUIClaim) string {
	if c.Placement == syncwire.PluginUIPlacementFence {
		return c.Placement + ":" + strings.ToLower(c.Name)
	}
	return c.Placement + ":" + c.Name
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
			oldKeys[claimKey(c)] = struct{}{}
		}
	}
	var added []syncwire.PluginUIClaim
	for _, c := range newUI.Claims {
		if _, existed := oldKeys[claimKey(c)]; !existed {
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
		wanted[claimKey(c)] = c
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
			if _, ok := wanted[claimKey(c)]; ok {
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
	if s.pluginsRepo == nil {
		return []PluginSurfaceView{}, nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil, err
	}

	var dirRows, regularRows []*plugin_entity.Plugin
	for _, row := range rows {
		if row == nil || !row.Enabled {
			continue
		}
		if isDirectoryPlugin(row) {
			dirRows = append(dirRows, row)
		} else {
			regularRows = append(regularRows, row)
		}
	}

	ordered := make([]*plugin_entity.Plugin, 0, len(dirRows)+len(regularRows))
	ordered = append(ordered, dirRows...)
	ordered = append(ordered, regularRows...)

	claimed := make(map[string]struct{})
	out := make([]PluginSurfaceView, 0, len(ordered))
	for _, row := range ordered {
		manifest, _ := row.GetManifest()
		if manifest.UI == nil || !manifest.UI.APISupported() || manifest.UI.Entry.SHA256 == "" || len(manifest.UI.Claims) == 0 {
			continue
		}
		var effectiveClaims []PluginUIClaimView
		for _, c := range manifest.UI.Claims {
			k := claimKey(c)
			if _, taken := claimed[k]; taken {
				continue
			}
			claimed[k] = struct{}{}
			effectiveClaims = append(effectiveClaims, PluginUIClaimView{
				Placement: c.Placement,
				Name:      c.Name,
			})
		}
		if len(effectiveClaims) == 0 {
			continue
		}

		assets := make(map[string]string, len(manifest.UI.Assets))
		for _, a := range manifest.UI.Assets {
			if a.Path != "" && a.SHA256 != "" {
				assets[a.Path] = a.SHA256
			}
		}
		cfg, _ := row.GetConfig()
		safeCfg := filterConfigForManifest(cfg, manifest)

		out = append(out, PluginSurfaceView{
			SyncID:    row.SyncID,
			Key:       row.Key,
			Version:   row.Version,
			EntryHash: manifest.UI.Entry.SHA256,
			Claims:    effectiveClaims,
			Actions:   slices.Clone(manifest.UI.Actions),
			Domains:   slices.Clone(manifest.UI.Domains),
			Assets:    assets,
			Config:    safeCfg,
			LocalOnly: row.LocalOnly,
		})
	}
	return out, nil
}

// ReadPluginUIFile 按插件与内容哈希读取单个界面文件；前端不提供路径，内容经 pluginspec.ReadUIFile 核对哈希。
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

	var matched syncwire.PluginUIFile
	found := false
	for _, f := range manifest.UI.Files() {
		if strings.EqualFold(f.SHA256, sha256Hex) {
			matched = f
			found = true
			break
		}
	}
	if !found {
		return nil, ErrPluginNotFound.WithMessage("UI file hash not found in plugin manifest")
	}

	src, err := row.GetSource()
	if err != nil {
		return nil, err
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
		dir := strings.TrimSpace(cmp.Or(row.LocalDir, src.Path))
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
