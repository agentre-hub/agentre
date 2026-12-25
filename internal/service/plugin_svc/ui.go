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

// ── 每一项内容由谁显示 ──────────────────────────────────────────────────────

func uiHolder(row *plugin_entity.Plugin, ui *syncwire.PluginManifestUI) syncwire.PluginUIHolder {
	return syncwire.PluginUIHolder{SyncID: row.SyncID, UI: ui, ClaimedAt: row.ClaimedAt, Local: row.IsDirectory()}
}

// uiHolders 是 rows 里启用着的插件此刻在本机的界面。
func (s *Service) uiHolders(rows []*plugin_entity.Plugin) []syncwire.PluginUIHolder {
	out := make([]syncwire.PluginUIHolder, 0, len(rows))
	for _, row := range rows {
		if row != nil && row.Enabled {
			_, ui := s.surfaceUI(row)
			out = append(out, uiHolder(row, ui))
		}
	}
	return out
}

// uiScreen 是这台设备上启用着的界面插件，用来说明每一项内容由谁显示、装上或更新一个插件会改变什么。
type uiScreen struct {
	rows    []*plugin_entity.Plugin
	holders []syncwire.PluginUIHolder
	owners  syncwire.PluginUIOwners
	nowMs   int64
}

func (s *Service) loadUIScreen(ctx context.Context) (*uiScreen, error) {
	rows, err := s.listPlugins(ctx)
	if err != nil {
		return nil, err
	}
	return s.uiScreenOf(rows), nil
}

func (s *Service) uiScreenOf(rows []*plugin_entity.Plugin) *uiScreen {
	holders := s.uiHolders(rows)
	return &uiScreen{rows: rows, holders: holders, owners: syncwire.ResolvePluginUIOwners(holders), nowMs: s.now().UnixMilli()}
}

// takenOverBy 列出 candidate 装好或更新之后改由它显示、现在由别的插件显示的内容。
func (u *uiScreen) takenOverBy(candidate syncwire.PluginUIHolder) []PluginTakeoverView {
	return u.views(syncwire.PluginUITakeovers(u.holders, candidate, u.nameOf))
}

// takenOverByNew 同 takenOverBy，用于一个还没有安装的插件：装好后用户最近一次选择的就是它。
func (u *uiScreen) takenOverByNew(ui *syncwire.PluginManifestUI, local bool) []PluginTakeoverView {
	return u.takenOverBy(syncwire.PluginUIHolder{UI: ui, ClaimedAt: u.nextClaimedAt(), Local: local})
}

// shownByOthers 列出 row 启用着、但此刻由别的插件显示的内容。
func (u *uiScreen) shownByOthers(row *plugin_entity.Plugin) []PluginTakeoverView {
	manifest, _ := row.GetManifest()
	if !row.Enabled || manifest.UI == nil || !manifest.UI.APISupported() {
		return nil
	}
	out := u.views(u.owners.ShownByOthers(row.SyncID, manifest.UI.Claims, u.nameOf))
	for i := range out {
		out[i].LocalOnly = !row.IsDirectory() && u.row(out[i].SyncID).IsDirectory()
	}
	return out
}

func (u *uiScreen) nextClaimedAt() int64 { return syncwire.NextPluginClaimedAt(u.nowMs, u.holders) }

func (u *uiScreen) nameOf(syncID string) string {
	if row := u.row(syncID); row != nil {
		return row.Name
	}
	return ""
}

func (u *uiScreen) row(syncID string) *plugin_entity.Plugin {
	i := slices.IndexFunc(u.rows, func(row *plugin_entity.Plugin) bool { return row != nil && row.SyncID == syncID })
	if i < 0 {
		return nil
	}
	return u.rows[i]
}

func (u *uiScreen) views(in []syncwire.PluginTakeover) []PluginTakeoverView {
	out := make([]PluginTakeoverView, 0, len(in))
	for _, t := range in {
		claims := make([]PluginUIClaimView, 0, len(t.Claims))
		for _, claim := range t.Claims {
			claims = append(claims, PluginUIClaimView{Placement: claim.Placement, Name: claim.Name})
		}
		out = append(out, PluginTakeoverView{SyncID: t.SyncID, Name: t.Name, Claims: claims})
	}
	return out
}

// ListEffectiveSurfaces 返回当前生效的界面接管登记表：只含已启用且接口版本受支持的插件，
// 每个只列此刻由它显示的内容，配置项只含非密钥字段。
func (s *Service) ListEffectiveSurfaces(ctx context.Context) ([]PluginSurfaceView, error) {
	screen, err := s.loadUIScreen(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PluginSurfaceView, 0, len(screen.rows))
	for _, row := range screen.rows {
		if !row.Enabled {
			continue
		}
		version, ui := s.surfaceUI(row)
		if ui == nil {
			continue
		}
		shown := screen.owners.Shown(row.SyncID, ui.Claims)
		if len(shown) == 0 {
			continue
		}
		manifest, _ := row.GetManifest()
		claimViews := make([]PluginUIClaimView, 0, len(shown))
		for _, c := range shown {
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
