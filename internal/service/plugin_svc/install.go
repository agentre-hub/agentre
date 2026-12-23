package plugin_svc

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// InspectPluginSource 预检 git 仓库或本地目录来源，返回安装确认页所需摘要，不落库。
func (s *Service) InspectPluginSource(ctx context.Context, req InspectPluginSourceInput) (*PluginInspectPreview, error) {
	var src pluginstore.Source
	switch req.Type {
	case syncwire.PluginSourceGit:
		src = pluginstore.Source{
			Kind: pluginstore.KindPlugin,
			Type: pluginstore.SourceTypeGit,
			URL:  strings.TrimSpace(req.URL),
			Ref:  strings.TrimSpace(req.Ref),
			Path: strings.TrimSpace(req.Path),
		}
	case plugin_entity.SourceDirectory:
		src = pluginstore.Source{
			Kind: pluginstore.KindPlugin,
			Type: pluginstore.SourceTypeDirectory,
			Path: strings.TrimSpace(req.Path),
		}
	default:
		return nil, pluginrpc.ErrInvalidParams.WithMessage("inspect only supports git or directory")
	}

	fetched, err := s.store.Fetch(ctx, src)
	if err != nil {
		return nil, addSourceError(src, err)
	}
	if fetched.Plugin == nil {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("not a valid plugin")
	}
	manifest := pluginspec.Normalize(fetched.Plugin)

	needsConfig := make([]string, 0)
	for _, c := range manifest.Config {
		if c.Required {
			title := c.Title
			if title == "" {
				title = c.Key
			}
			needsConfig = append(needsConfig, title)
		}
	}

	placementReq := ""
	if manifestRequiresDevicePlacement(manifest) {
		placementReq = syncwire.PluginPlacementDevice
	}

	origin := PluginOriginView{
		Type:      req.Type,
		URL:       src.URL,
		Ref:       src.Ref,
		Commit:    fetched.Commit,
		Path:      src.Path,
		LocalOnly: req.Type == plugin_entity.SourceDirectory,
		Official:  isOfficialURL(src.URL, s.officialSourceURL),
	}

	name := manifest.DisplayName
	if name == "" {
		name = fetched.Plugin.Name
	}

	conflicts, err := s.inspectConflicts(ctx, req.Type, src, fetched, manifest)
	if err != nil {
		return nil, err
	}

	return &PluginInspectPreview{
		Key:               fetched.Plugin.Name,
		Name:              name,
		Version:           fetched.Plugin.Version,
		Commit:            fetched.Commit,
		Description:       fetched.Plugin.Description,
		Publisher:         manifest.Publisher,
		Official:          origin.Official,
		RunsSummary:       summarizeServers(manifest.Servers),
		RunsSubprocess:    hasStdioServer(manifest.Servers),
		NeedsConfig:       needsConfig,
		Permissions:       append([]string(nil), manifest.Permissions...),
		Domains:           append([]string(nil), manifest.Domains...),
		Callbacks:         append([]string(nil), manifest.Callbacks...),
		Events:            append([]string(nil), manifest.Events...),
		PlacementRequired: placementReq,
		UI:                manifestUIToView(manifest.UI),
		Conflicts:         conflicts,
		Source:            origin,
	}, nil
}

// inspectConflicts 列出安装后会撞上的占用者。归账号管理的插件由 server 预览：它读不了来源时在
// 确认之前就能说明原因。
func (s *Service) inspectConflicts(
	ctx context.Context, srcType string, src pluginstore.Source, fetched pluginstore.Fetched, manifest syncwire.PluginManifest,
) ([]PluginClaimConflictView, error) {
	key := fetched.Plugin.Name
	accountID, err := s.uiAccount(ctx, srcType, manifest.UI != nil)
	if err != nil {
		return nil, err
	}
	if accountID == 0 {
		conflicts, _, err := s.findClaimConflicts(ctx, "", key, manifest.UI)
		return conflicts, err
	}
	preview, err := s.previewOnServer(ctx, accountID, 0, syncwire.PluginPreviewRequest{
		Key: key, Source: gitSourceRef(src, fetched),
	})
	if err != nil {
		return nil, err
	}
	return s.previewConflicts(ctx, "", key, preview.Conflicts, manifest.UI)
}

// gitSourceRef 是手填的 git 来源钉到取回的那个提交后的样子。
func gitSourceRef(src pluginstore.Source, fetched pluginstore.Fetched) plugin_entity.Source {
	return plugin_entity.Source{
		Type: syncwire.PluginSourceGit, URL: src.URL, Ref: src.Ref, Commit: fetched.Commit, Path: src.Path,
	}
}

// AddPlugin 支持四种来源（remote / command / git / directory）安装插件。
// 同账号内插件 key 必须唯一；remote/command 的用户输入请求头或环境变量全部作为密钥存入钥匙串。
func (s *Service) AddPlugin(ctx context.Context, req AddPluginInput) (*PluginView, error) {
	if s.pluginsRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("plugin repository unavailable")
	}

	var (
		row        *plugin_entity.Plugin
		secretVals map[string]string
		err        error
	)

	switch req.Type {
	case syncwire.PluginSourceRemote:
		row, secretVals, err = s.prepareRemotePlugin(req)
	case syncwire.PluginSourceCommand:
		row, secretVals, err = s.prepareCommandPlugin(req)
	case syncwire.PluginSourceGit:
		row, err = s.prepareGitPlugin(ctx, req)
	case plugin_entity.SourceDirectory:
		row, err = s.prepareDirectoryPlugin(ctx, req)
	default:
		return nil, pluginrpc.ErrInvalidParams.WithMessage("unsupported plugin source type")
	}
	if err != nil {
		return nil, err
	}

	manifest, _ := row.GetManifest()
	accountID, err := s.uiAccount(ctx, req.Type, manifest.UI != nil)
	if err != nil {
		return nil, err
	}
	if accountID != 0 {
		return s.addOnServer(ctx, accountID, row, req.ReplaceSyncIDs, nil)
	}
	return s.persistInstalledPlugin(ctx, row, secretVals, req.ReplaceSyncIDs)
}

// InstallFromMarket 从市场目录条目安装插件或应用。
func (s *Service) InstallFromMarket(ctx context.Context, req InstallMarketInput) (*InstallMarketResult, error) {
	if req.Item.Kind == pluginstore.KindApp {
		return nil, ErrAppInstallUnsupported
	}
	if s.pluginsRepo == nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage("plugin repository unavailable")
	}

	srcType := req.Item.SourceSpec.Type
	if srcType == "" {
		if req.Item.SourceSpec.Archive != "" {
			srcType = syncwire.PluginSourceIndex
		} else {
			srcType = syncwire.PluginSourceGit
		}
	}

	storeSrc := pluginstore.Source{
		ID:      req.Item.Key,
		Kind:    pluginstore.KindPlugin,
		Type:    srcType,
		URL:     req.Item.SourceSpec.URL,
		Ref:     req.Item.SourceSpec.Ref,
		Commit:  req.Item.SourceSpec.Commit,
		Path:    req.Item.SourceSpec.Path,
		Archive: req.Item.SourceSpec.Archive,
		SHA256:  req.Item.SourceSpec.SHA256,
	}

	fetched, err := s.store.Fetch(ctx, storeSrc)
	if err != nil {
		return nil, err
	}
	if fetched.Plugin == nil {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("fetched item is not a plugin")
	}

	manifest := pluginspec.Normalize(fetched.Plugin)
	asShown := func(m syncwire.PluginManifest) error { return s.requireShown(ctx, req.Item, m) }
	if err := asShown(manifest); err != nil {
		return nil, err
	}
	var placement *PluginPlacementView
	if strings.TrimSpace(req.DeviceFingerprint) != "" {
		placement = &PluginPlacementView{
			Mode:              syncwire.PluginPlacementDevice,
			DeviceFingerprint: strings.TrimSpace(req.DeviceFingerprint),
		}
	}
	resolvedPlacement, err := s.resolveInitialPlacement(manifest, placement)
	if err != nil {
		return nil, err
	}

	sourceRef := plugin_entity.Source{
		Type:         srcType,
		URL:          storeSrc.URL,
		Ref:          storeSrc.Ref,
		Commit:       fetched.Commit,
		Path:         storeSrc.Path,
		Archive:      storeSrc.Archive,
		SHA256:       fetched.SHA256,
		SourceSyncID: req.Item.SourceSyncID,
	}

	row, err := buildPluginRowFromFetched(fetched, manifest, sourceRef, resolvedPlacement, false, "")
	if err != nil {
		return nil, err
	}
	accountID, err := s.uiAccount(ctx, srcType, manifest.UI != nil)
	if err != nil {
		return nil, err
	}
	var view *PluginView
	if accountID != 0 {
		view, err = s.addOnServer(ctx, accountID, row, req.ReplaceSyncIDs, asShown)
	} else {
		view, err = s.persistInstalledPlugin(ctx, row, nil, req.ReplaceSyncIDs)
	}
	if err != nil {
		return nil, err
	}
	return &InstallMarketResult{SyncID: view.SyncID}, nil
}

// PreviewUpdate 检查插件最新可用版本，计算能力差异并签发本次确认令牌。
func (s *Service) PreviewUpdate(ctx context.Context, syncID string) (*PluginUpdatePreview, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	fetched, err := s.fetchLatestForPlugin(ctx, row)
	if err != nil {
		return nil, err
	}
	if fetched == nil {
		return &PluginUpdatePreview{HasUpdate: false}, nil
	}

	oldManifest, _ := row.GetManifest()
	newManifest := pluginspec.Normalize(fetched.Plugin)
	changes := pluginspec.Diff(oldManifest, newManifest)
	src, _ := row.GetSource()
	accountID, err := s.uiAccount(ctx, src.Type, oldManifest.UI != nil || newManifest.UI != nil)
	if err != nil {
		return nil, err
	}
	var directoryUI *syncwire.PluginManifestUI
	if row.Enabled {
		directoryUI = addedUIClaimsForUpdate(oldManifest.UI, newManifest.UI)
	}
	var conflicts []PluginClaimConflictView
	if accountID != 0 {
		preview, perr := s.previewOnServer(ctx, accountID, row.SyncVersion, syncwire.PluginPreviewRequest{
			SyncID: row.SyncID, Key: row.Key, Source: pinnedToFetched(row, fetched),
		})
		if perr != nil {
			return nil, perr
		}
		changes = preview.Changes
		conflicts, err = s.previewConflicts(ctx, row.SyncID, row.Key, preview.Conflicts, directoryUI)
	} else {
		conflicts, _, err = s.findClaimConflicts(ctx, row.SyncID, row.Key, directoryUI)
	}
	if err != nil {
		return nil, err
	}

	update := newCachedUpdate(row.SyncID, fetched, changes)
	return &PluginUpdatePreview{
		HasUpdate:    true,
		Version:      update.version,
		Commit:       update.commit,
		ConfirmToken: update.confirmToken,
		Changes:      update.changes,
		Conflicts:    conflicts,
	}, nil
}

// UpdatePlugin 把插件升级到来源最新版本。若新版本存在权限/工具/命令/域名/回调等新增能力，
// 必须携带匹配的 confirmToken，否则拒绝更新并返回 *UpdateConfirmRequiredError；
// 若启用中的插件升级后与已有插件撞上接管内容，须在 replaceSyncIDs 确认后同一事务替换。
func (s *Service) UpdatePlugin(ctx context.Context, syncID, confirmToken string, replaceSyncIDs ...string) (*PluginView, error) {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return nil, err
	}
	fetched, err := s.fetchLatestForPlugin(ctx, row)
	if err != nil {
		return nil, err
	}
	if fetched == nil || fetched.Plugin == nil {
		return s.buildPluginView(ctx, row), nil
	}
	newManifest := pluginspec.Normalize(fetched.Plugin)
	installed, _ := row.GetManifest()
	origin, _ := row.GetSource()
	accountID, err := s.uiAccount(ctx, origin.Type, installed.UI != nil || newManifest.UI != nil)
	if err != nil {
		return nil, err
	}
	if accountID != 0 {
		return s.updateOnServer(ctx, accountID, row.SyncID, fetched, confirmToken, replaceSyncIDs)
	}

	s.rowMu.Lock()
	row, err = s.requirePlugin(ctx, syncID)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}

	oldManifest, _ := row.GetManifest()
	diffChanges := pluginspec.Diff(oldManifest, newManifest)
	if len(diffChanges) > 0 {
		expected := computeDiffConfirmToken(row.SyncID, fetched.Plugin.Version, fetched.Commit, fetched.SHA256, diffChanges)
		if strings.TrimSpace(confirmToken) != expected {
			s.rowMu.Unlock()
			return nil, &UpdateConfirmRequiredError{
				Version:      fetched.Plugin.Version,
				Commit:       fetched.Commit,
				ConfirmToken: expected,
				Changes:      convertDiffChanges(diffChanges),
			}
		}
	}

	var occupants []*plugin_entity.Plugin
	if row.Enabled {
		conflicts, occs, cerr := s.findClaimConflicts(ctx, row.SyncID, row.Key, addedUIClaimsForUpdate(oldManifest.UI, newManifest.UI))
		if cerr != nil {
			s.rowMu.Unlock()
			return nil, cerr
		}
		if !allConflictsConfirmed(conflicts, replaceSyncIDs) {
			s.rowMu.Unlock()
			return nil, &ClaimConflictError{
				Conflicts:     conflicts,
				LocalOverride: isLocalDirectoryOverride(isDirectoryPlugin(row), occs),
			}
		}
		occupants = occs
	}

	// 保留已有的非密钥配置项（仅保留新清单仍声明的普通项），避免未声明键导致 Check 失败。
	oldCfg, _ := row.GetConfig()
	newCfg := filterConfigForManifest(oldCfg, newManifest)

	displayName := newManifest.DisplayName
	if displayName == "" {
		displayName = fetched.Plugin.Name
	}
	row.Name = displayName
	row.Version = fetched.Plugin.Version
	row.Description = fetched.Plugin.Description
	row.Icon = fetchedPluginIcon(*fetched)
	if err := row.SetSource(pinnedToFetched(row, fetched)); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := row.SetManifest(newManifest); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if err := row.SetConfig(newCfg); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}

	// 若新版本新增事件或回调，按安装时的默认规则补齐 Link，并保留用户已有开关。
	if len(newManifest.Events) > 0 || len(newManifest.Callbacks) > 0 {
		existingLink, _ := row.GetLink()
		merged := mergeLinkForUpdate(existingLink, oldManifest, newManifest)
		if err := row.SetLink(merged); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}

	// 若新版本开始要求固定设备运行且当前尚未指定设备，则默认固定到本机。
	placement, err := s.placementForUpdate(row, newManifest)
	if err == nil && placement != nil {
		err = row.SetPlacement(*placement)
	}
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}

	if len(newManifest.Servers) == 0 {
		if err := row.SetToolModes(plugin_entity.ToolModes{}); err != nil {
			s.rowMu.Unlock()
			return nil, err
		}
	}

	if err := row.Check(); err != nil {
		s.rowMu.Unlock()
		return nil, pluginrpc.ErrInvalidParams.WithMessage(err.Error())
	}

	var disabledOccupants []*plugin_entity.Plugin
	isDir := isDirectoryPlugin(row)
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		for _, occ := range occupants {
			if isDir && !isDirectoryPlugin(occ) {
				continue
			}
			occ.Enabled = false
			if err := s.pluginsRepo.Update(txCtx, occ); err != nil {
				return err
			}
			disabledOccupants = append(disabledOccupants, occ)
		}
		return s.pluginsRepo.Update(txCtx, row)
	}); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	for _, occ := range disabledOccupants {
		if !occ.LocalOnly {
			s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, occ.ID, occ.SyncMeta)
		}
		s.notifyPluginReadyOrChanged(occ.SyncID, false)
	}
	if !row.LocalOnly {
		s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)
	return s.settleUpdate(ctx, row, fetched), nil
}

// settleUpdate 在新版本已经落库之后收尾：清掉旧版本的文件与更新提示，让宿主换到新版本。
func (s *Service) settleUpdate(ctx context.Context, row *plugin_entity.Plugin, fetched *pluginstore.Fetched) *PluginView {
	manifest, _ := row.GetManifest()
	// 清理旧版本缓存目录（保留当前版本目录）。
	if keepRev := filepath.Base(fetched.Dir); keepRev != "" && !isDirectoryPlugin(row) {
		_ = s.store.Prune(row.Key, keepRev)
	}

	s.updatesMu.Lock()
	delete(s.updates, row.SyncID)
	s.updatesMu.Unlock()

	if len(manifest.Servers) > 0 {
		s.recordPendingToolPrune(row.SyncID, row.Version)
	}
	_ = s.ApplyFromRepo(ctx)
	if s.host != nil && len(manifest.Servers) > 0 {
		if st := s.host.Status(row.SyncID); st.State == pluginhost.StateReady && st.Version == row.Version {
			s.maybePruneToolsAfterUpdate(row.SyncID, st)
		}
	}
	if len(manifest.Events) > 0 || len(manifest.Callbacks) > 0 {
		s.notifyPluginReadyOrChanged(row.SyncID, row.Enabled)
	}
	s.emitPluginsChanged()
	return s.buildPluginView(ctx, row)
}

// UninstallPlugin 卸载插件：删除定义、停止宿主连接、清除全部钥匙串密钥与 OAuth 令牌、
// 删除 Agentre 管理的缓存文件与数据目录（本地目录插件绝不删除用户自己的目录）。
func (s *Service) UninstallPlugin(ctx context.Context, syncID string) error {
	row, err := s.requirePlugin(ctx, syncID)
	if err != nil {
		return err
	}
	manifest, _ := row.GetManifest()
	src, _ := row.GetSource()

	if err := s.pluginsRepo.Delete(ctx, row.ID); err != nil {
		return err
	}
	if !row.LocalOnly {
		s.syncNotify.NotifyDelete(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)

	// 立刻通知事件发布器与宿主停机，确保不再发出任何事件或工具调用。
	s.notifyPluginReadyOrChanged(row.SyncID, false)
	_ = s.ApplyFromRepo(ctx)

	// 删除本机钥匙串中的所有密钥（含 _oauth）。
	_ = s.secretStore.DeleteAll(row.SyncID, declaredSecretKeyList(manifest)...)

	// 删除 Agentre 托管的插件文件与独立数据目录；不触碰用户本地源目录，
	// 若同一 store 键仍被应用占用（或查询占用失败），跳过移除该键目录。
	if src.Type != plugin_entity.SourceDirectory && row.Key != "" && !s.isStoreKeyInUseExternally(ctx, row.Key) {
		_ = s.store.Remove(row.Key)
	}
	if s.dataDir != "" {
		_ = os.RemoveAll(filepath.Join(s.dataDir, "plugins", "data", row.SyncID))
	}

	s.updatesMu.Lock()
	delete(s.updates, row.SyncID)
	s.updatesMu.Unlock()

	s.emitPluginsChanged()
	return nil
}

func (s *Service) prepareRemotePlugin(req AddPluginInput) (*plugin_entity.Plugin, map[string]string, error) {
	name := strings.TrimSpace(req.Name)
	rawURL := strings.TrimSpace(req.URL)
	if name == "" || rawURL == "" {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("name and url are required")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("valid http(s) url is required")
	}
	key := slugifyPluginKey(name)
	if err := pluginspec.ValidateKey(key); err != nil {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("cannot derive valid plugin key from name")
	}

	headerNames, normHeaders := normalizeKeyValues(req.Headers)

	configItems := make([]syncwire.PluginConfigItem, 0, len(headerNames))
	secretVals := make(map[string]string, len(headerNames))
	for _, hName := range headerNames {
		cfgKey := headerSecretConfigKey(hName)
		configItems = append(configItems, syncwire.PluginConfigItem{
			Key:      cfgKey,
			Title:    hName,
			Type:     "string",
			Secret:   true,
			Required: true,
			Header:   &syncwire.PluginConfigHeader{Name: hName},
		})
		if val := normHeaders[hName]; val != "" {
			secretVals[cfgKey] = val
		}
	}

	manifest := syncwire.PluginManifest{
		DisplayName: name,
		Servers: []syncwire.PluginManifestServer{{
			Name:       "default",
			Type:       pluginspec.ServerTypeHTTP,
			URL:        rawURL,
			HeaderKeys: headerNames,
		}},
		Config: configItems,
	}

	row := &plugin_entity.Plugin{
		Key:       key,
		Name:      name,
		Version:   "0.0.0",
		Enabled:   true,
		LocalOnly: false,
		Status:    consts.ACTIVE,
	}
	if err := row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: rawURL}); err != nil {
		return nil, nil, err
	}
	if err := row.SetManifest(manifest); err != nil {
		return nil, nil, err
	}
	if err := row.SetConfig(map[string]string{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}); err != nil {
		return nil, nil, err
	}
	if err := row.SetToolModes(plugin_entity.ToolModes{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetAgentSyncIDs([]string{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetExcludedAgentSyncIDs([]string{}); err != nil {
		return nil, nil, err
	}
	return row, secretVals, nil
}

func (s *Service) prepareCommandPlugin(req AddPluginInput) (*plugin_entity.Plugin, map[string]string, error) {
	name := strings.TrimSpace(req.Name)
	cmdLine := strings.TrimSpace(req.Command)
	if name == "" || cmdLine == "" {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("name and command are required")
	}
	parts, err := splitCommandLine(cmdLine)
	if err != nil || len(parts) == 0 {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("invalid command line")
	}
	key := slugifyPluginKey(name)
	if err := pluginspec.ValidateKey(key); err != nil {
		return nil, nil, pluginrpc.ErrInvalidParams.WithMessage("cannot derive valid plugin key from name")
	}

	envKeys, normEnv := normalizeKeyValues(req.Env)

	configItems := make([]syncwire.PluginConfigItem, 0, len(envKeys))
	secretVals := make(map[string]string, len(envKeys))
	for _, k := range envKeys {
		configItems = append(configItems, syncwire.PluginConfigItem{
			Key:      k,
			Title:    k,
			Type:     "string",
			Secret:   true,
			Required: true,
		})
		if val := normEnv[k]; val != "" {
			secretVals[k] = val
		}
	}

	manifest := syncwire.PluginManifest{
		DisplayName: name,
		Permissions: []string{"subprocess"},
		Servers: []syncwire.PluginManifestServer{{
			Name:    "default",
			Type:    pluginspec.ServerTypeStdio,
			Command: parts[0],
			Args:    parts[1:],
			EnvKeys: envKeys,
		}},
		Config: configItems,
	}

	row := &plugin_entity.Plugin{
		Key:       key,
		Name:      name,
		Version:   "0.0.0",
		Enabled:   true,
		LocalOnly: false,
		Status:    consts.ACTIVE,
	}
	if err := row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceCommand}); err != nil {
		return nil, nil, err
	}
	if err := row.SetManifest(manifest); err != nil {
		return nil, nil, err
	}
	if err := row.SetConfig(map[string]string{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}); err != nil {
		return nil, nil, err
	}
	if err := row.SetToolModes(plugin_entity.ToolModes{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetAgentSyncIDs([]string{}); err != nil {
		return nil, nil, err
	}
	if err := row.SetExcludedAgentSyncIDs([]string{}); err != nil {
		return nil, nil, err
	}
	return row, secretVals, nil
}

func (s *Service) prepareGitPlugin(ctx context.Context, req AddPluginInput) (*plugin_entity.Plugin, error) {
	storeSrc := pluginstore.Source{
		Kind: pluginstore.KindPlugin,
		Type: pluginstore.SourceTypeGit,
		URL:  strings.TrimSpace(req.URL),
		Ref:  strings.TrimSpace(req.Ref),
		Path: strings.TrimSpace(req.Path),
		// 预览过的提交；空表示取 Ref 的最新。
		Commit: strings.TrimSpace(req.Commit),
	}
	fetched, err := s.store.Fetch(ctx, storeSrc)
	if err != nil {
		return nil, addSourceError(storeSrc, err)
	}
	if fetched.Plugin == nil {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("git source does not contain a valid plugin")
	}
	manifest := pluginspec.Normalize(fetched.Plugin)
	placement, err := s.resolveInitialPlacement(manifest, req.Placement)
	if err != nil {
		return nil, err
	}
	return buildPluginRowFromFetched(fetched, manifest, gitSourceRef(storeSrc, fetched), placement, false, "")
}

func (s *Service) prepareDirectoryPlugin(ctx context.Context, req AddPluginInput) (*plugin_entity.Plugin, error) {
	storeSrc := pluginstore.Source{
		Kind: pluginstore.KindPlugin,
		Type: pluginstore.SourceTypeDirectory,
		Path: strings.TrimSpace(req.Path),
	}
	fetched, err := s.store.Fetch(ctx, storeSrc)
	if err != nil {
		return nil, addSourceError(storeSrc, err)
	}
	if fetched.Plugin == nil {
		return nil, pluginrpc.ErrAppInvalidManifest.WithMessage("directory does not contain a valid plugin")
	}
	manifest := pluginspec.Normalize(fetched.Plugin)
	placement, err := s.resolveInitialPlacement(manifest, req.Placement)
	if err != nil {
		return nil, err
	}
	srcRef := plugin_entity.Source{
		Type: plugin_entity.SourceDirectory,
		Path: fetched.Dir,
	}
	return buildPluginRowFromFetched(fetched, manifest, srcRef, placement, true, fetched.Dir)
}

func (s *Service) resolveInitialPlacement(manifest syncwire.PluginManifest, requested *PluginPlacementView) (plugin_entity.Placement, error) {
	needsDevice := manifestRequiresDevicePlacement(manifest)
	if requested != nil && requested.Mode != "" {
		pl := plugin_entity.Placement{
			Mode:              strings.TrimSpace(requested.Mode),
			DeviceFingerprint: strings.TrimSpace(requested.DeviceFingerprint),
		}
		if needsDevice && pl.Mode != syncwire.PluginPlacementDevice {
			return plugin_entity.Placement{}, ErrDevicePlacementRequired
		}
		if pl.Mode == syncwire.PluginPlacementDevice && pl.DeviceFingerprint == "" {
			pl.DeviceFingerprint = s.localFingerprint()
		}
		return pl, nil
	}
	if needsDevice {
		fp := s.localFingerprint()
		if fp == "" {
			return plugin_entity.Placement{}, ErrDevicePlacementRequired
		}
		return plugin_entity.Placement{
			Mode:              syncwire.PluginPlacementDevice,
			DeviceFingerprint: fp,
		}, nil
	}
	return plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}, nil
}

// fetchedPluginIcon 把清单里声明的相对图标路径读成 data URI 随插件定义同步；
// 别的设备与控制台读不到本机目录，读取失败时留空，由界面显示文字头像。
func fetchedPluginIcon(fetched pluginstore.Fetched) string {
	uri, err := pluginspec.LoadIconDataURI(fetched.Dir, fetched.Plugin.Agentre.Icon)
	if err != nil {
		return ""
	}
	return uri
}

func buildPluginRowFromFetched(
	fetched pluginstore.Fetched,
	manifest syncwire.PluginManifest,
	src plugin_entity.Source,
	placement plugin_entity.Placement,
	localOnly bool,
	localDir string,
) (*plugin_entity.Plugin, error) {
	p := fetched.Plugin
	displayName := manifest.DisplayName
	if displayName == "" {
		displayName = p.Name
	}
	row := &plugin_entity.Plugin{
		Key:         p.Name,
		Name:        displayName,
		Version:     p.Version,
		Description: p.Description,
		Icon:        fetchedPluginIcon(fetched),
		Enabled:     true,
		LocalOnly:   localOnly,
		LocalDir:    localDir,
		Status:      consts.ACTIVE,
	}
	if err := row.SetSource(src); err != nil {
		return nil, err
	}
	if err := row.SetManifest(manifest); err != nil {
		return nil, err
	}
	if err := row.SetConfig(defaultNonSecretConfig(manifest)); err != nil {
		return nil, err
	}
	if err := row.SetPlacement(placement); err != nil {
		return nil, err
	}
	if err := row.SetToolModes(plugin_entity.ToolModes{}); err != nil {
		return nil, err
	}
	if err := row.SetAgentSyncIDs([]string{}); err != nil {
		return nil, err
	}
	if err := row.SetExcludedAgentSyncIDs([]string{}); err != nil {
		return nil, err
	}
	if len(manifest.Events) > 0 || len(manifest.Callbacks) > 0 {
		events := make(map[string]bool, len(manifest.Events))
		for _, k := range manifest.Events {
			events[k] = true
		}
		link := &plugin_entity.Link{
			Events:      events,
			IncludeBody: manifest.EventBody,
			Can: plugin_entity.LinkCapabilities{
				Reply:   containsString(manifest.Callbacks, "reply"),
				Approve: containsString(manifest.Callbacks, "approve"),
				Create:  false, // 开新会话默认关，需用户显式勾选可用与默认 agent
			},
		}
		if err := row.SetLink(link); err != nil {
			return nil, err
		}
	}
	return row, nil
}

func (s *Service) persistInstalledPlugin(
	ctx context.Context,
	row *plugin_entity.Plugin,
	secretVals map[string]string,
	replaceSyncIDs []string,
) (*PluginView, error) {
	if err := row.Check(); err != nil {
		return nil, pluginrpc.ErrInvalidParams.WithMessage(err.Error())
	}
	manifest, _ := row.GetManifest()
	isDir := isDirectoryPlugin(row)

	s.rowMu.Lock()
	existing, err := s.pluginsRepo.FindByKey(ctx, row.Key)
	if err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	if existing != nil {
		s.rowMu.Unlock()
		return nil, ErrPluginKeyExists
	}

	var occupants []*plugin_entity.Plugin
	if row.Enabled {
		conflicts, occs, cerr := s.findClaimConflicts(ctx, "", row.Key, manifest.UI)
		if cerr != nil {
			s.rowMu.Unlock()
			return nil, cerr
		}
		if !allConflictsConfirmed(conflicts, replaceSyncIDs) {
			s.rowMu.Unlock()
			return nil, &ClaimConflictError{
				Conflicts:     conflicts,
				LocalOverride: isLocalDirectoryOverride(isDir, occs),
			}
		}
		occupants = occs
	}

	var disabledOccupants []*plugin_entity.Plugin
	if err := s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		for _, occ := range occupants {
			if isDir && !isDirectoryPlugin(occ) {
				// 本地目录插件仅在本机优先接管，不改动其他插件的启用状态，也不触发同步。
				continue
			}
			occ.Enabled = false
			if err := s.pluginsRepo.Update(txCtx, occ); err != nil {
				return err
			}
			disabledOccupants = append(disabledOccupants, occ)
		}
		return s.pluginsRepo.Create(txCtx, row)
	}); err != nil {
		s.rowMu.Unlock()
		return nil, err
	}
	s.rowMu.Unlock()

	// 密钥只在落库得到稳定 SyncID 后写入本机钥匙串，绝不进入数据库或同步载荷。
	// 若任一密钥写入失败，必须回滚已创建行与已写入密钥，避免残留半安装状态。
	for k, v := range secretVals {
		if v == "" {
			continue
		}
		if err := s.secretStore.Set(row.SyncID, k, v); err != nil {
			_ = s.secretStore.DeleteAll(row.SyncID)
			_ = s.pluginsRepo.Delete(ctx, row.ID)
			return nil, err
		}
	}

	for _, occ := range disabledOccupants {
		if !occ.LocalOnly {
			s.syncNotify.NotifyUpdate(ctx, syncwire.KindPlugin, occ.ID, occ.SyncMeta)
		}
		s.notifyPluginReadyOrChanged(occ.SyncID, false)
	}
	if !row.LocalOnly {
		s.syncNotify.NotifyCreate(ctx, syncwire.KindPlugin, row.ID, row.SyncMeta)
	}
	s.syncNotify.NotifyConfigChanged(syncwire.KindPlugin)

	_ = s.ApplyFromRepo(ctx)
	s.emitPluginsChanged()
	return s.buildPluginView(ctx, row), nil
}

// fetchLatestForPlugin 取回来源里的新版本，没有新版时返回 nil。随程序附带的插件在官方来源里可能还没有
// 发布，离线时也照常可用：查不到只当没有新版，不报错。
func (s *Service) fetchLatestForPlugin(ctx context.Context, row *plugin_entity.Plugin) (*pluginstore.Fetched, error) {
	fetched, err := s.fetchLatestFromSource(ctx, row)
	if err == nil || ctx.Err() != nil {
		return fetched, err
	}
	src, _ := row.GetSource()
	if _, ok := s.bundledFor(row.Key, src); !ok {
		return nil, err
	}
	logger.Ctx(ctx).Info("plugin_svc.fetchLatestForPlugin: no newer version of a bundled plugin can be read from its source",
		zap.String("pluginKey", row.Key), zap.Error(err))
	return nil, nil
}

func (s *Service) fetchLatestFromSource(ctx context.Context, row *plugin_entity.Plugin) (*pluginstore.Fetched, error) {
	src, err := row.GetSource()
	if err != nil {
		return nil, err
	}
	switch src.Type {
	case syncwire.PluginSourceGit:
		info, err := s.store.CheckUpdate(ctx, pluginstore.Source{
			ID:      row.Key,
			Kind:    pluginstore.KindPlugin,
			Type:    pluginstore.SourceTypeGit,
			URL:     src.URL,
			Ref:     src.Ref,
			Commit:  src.Commit,
			Version: row.Version,
			Path:    src.Path,
		})
		if err != nil {
			return nil, err
		}
		if !info.HasUpdate {
			return nil, nil
		}
		fetched, err := s.store.Fetch(ctx, pluginstore.Source{
			ID:     row.Key,
			Kind:   pluginstore.KindPlugin,
			Type:   pluginstore.SourceTypeGit,
			URL:    src.URL,
			Ref:    src.Ref,
			Commit: info.Commit,
			Path:   src.Path,
		})
		if err != nil {
			return nil, err
		}
		return &fetched, nil
	case syncwire.PluginSourceIndex:
		info, err := s.store.CheckUpdate(ctx, pluginstore.Source{
			ID:      row.Key,
			Kind:    pluginstore.KindPlugin,
			Type:    pluginstore.SourceTypeIndex,
			URL:     src.URL,
			Ref:     src.Ref,
			Commit:  src.Commit,
			Version: row.Version,
			Archive: src.Archive,
			SHA256:  src.SHA256,
		})
		if err != nil {
			return nil, err
		}
		if !info.HasUpdate {
			return nil, nil
		}
		fetched, err := s.store.Fetch(ctx, pluginstore.Source{
			ID:      row.Key,
			Kind:    pluginstore.KindPlugin,
			Type:    pluginstore.SourceTypeIndex,
			URL:     src.URL,
			Ref:     src.Ref,
			Archive: info.Archive,
			SHA256:  info.SHA256,
		})
		if err != nil {
			return nil, err
		}
		return &fetched, nil
	default:
		return nil, nil
	}
}

func computeDiffConfirmToken(syncID, version, commit, sha string, changes []syncwire.PluginChange) string {
	rawChanges, _ := json.Marshal(changes)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|", syncID, version, commit, sha)
	_, _ = h.Write(rawChanges)
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func convertDiffChanges(changes []syncwire.PluginChange) []PluginUpdateDiffChange {
	if len(changes) == 0 {
		return nil
	}
	out := make([]PluginUpdateDiffChange, 0, len(changes))
	for _, ch := range changes {
		var kind, action, detail string
		action = "added"
		switch ch.Kind {
		case syncwire.PluginChangePermissionAdded:
			kind = "permission"
		case syncwire.PluginChangeServerChanged:
			kind = "command"
			if strings.HasPrefix(ch.New, "http://") || strings.HasPrefix(ch.New, "https://") {
				kind = "url"
			}
			if ch.Old != "" {
				action = "changed"
				detail = ch.Old + " -> " + ch.New
			} else {
				detail = ch.New
			}
		case syncwire.PluginChangeDomainAdded, syncwire.PluginChangeUIDomainAdded:
			kind = "domain"
		case syncwire.PluginChangeClaimAdded:
			kind = "claim"
		case syncwire.PluginChangeActionAdded:
			kind = "action"
		case syncwire.PluginChangeCallbackAdded:
			kind = "callback"
		default:
			kind = "permission"
		}
		out = append(out, PluginUpdateDiffChange{
			Kind:   kind,
			Action: action,
			Label:  ch.Target,
			Detail: detail,
		})
	}
	return out
}

func defaultNonSecretConfig(m syncwire.PluginManifest) map[string]string {
	out := make(map[string]string)
	for _, item := range m.Config {
		if item.Secret || item.Key == "" || item.Default == "" {
			continue
		}
		out[item.Key] = item.Default
	}
	return out
}

func filterConfigForManifest(cfg map[string]string, m syncwire.PluginManifest) map[string]string {
	allowed := make(map[string]bool, len(m.Config))
	for _, item := range m.Config {
		if item.Key != "" && !item.Secret {
			allowed[item.Key] = true
		}
	}
	out := make(map[string]string)
	for k, v := range cfg {
		if allowed[k] {
			out[k] = v
		}
	}
	return out
}

func manifestRequiresDevicePlacement(m syncwire.PluginManifest) bool {
	return m.Placement == syncwire.PluginPlacementDevice ||
		len(m.Events) > 0 ||
		len(m.Callbacks) > 0
}

func mergeLinkForUpdate(existing *plugin_entity.Link, oldManifest, newManifest syncwire.PluginManifest) *plugin_entity.Link {
	if existing == nil {
		events := make(map[string]bool, len(newManifest.Events))
		for _, ev := range newManifest.Events {
			events[ev] = true
		}
		return &plugin_entity.Link{
			Events:      events,
			IncludeBody: newManifest.EventBody,
			Can: plugin_entity.LinkCapabilities{
				Reply:   containsString(newManifest.Callbacks, "reply"),
				Approve: containsString(newManifest.Callbacks, "approve"),
				Create:  false, // 开新会话默认关，需用户显式开启
			},
		}
	}

	out := *existing
	events := make(map[string]bool, len(existing.Events)+len(newManifest.Events))
	for k, v := range existing.Events {
		events[k] = v
	}
	for _, ev := range newManifest.Events {
		if !containsString(oldManifest.Events, ev) {
			if _, has := events[ev]; !has {
				events[ev] = true
			}
		}
	}
	out.Events = events

	if containsString(newManifest.Callbacks, "reply") && !containsString(oldManifest.Callbacks, "reply") {
		out.Can.Reply = true
	}
	if containsString(newManifest.Callbacks, "approve") && !containsString(oldManifest.Callbacks, "approve") {
		out.Can.Approve = true
	}
	return &out
}

func slugifyPluginKey(name string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		// 非 ASCII 名称回退到基于哈希的稳定合法 key。
		sum := sha256.Sum256([]byte(name))
		return "plugin-" + hex.EncodeToString(sum[:4])
	}
	return out
}

func headerSecretConfigKey(headerName string) string {
	var b strings.Builder
	b.WriteString("HEADER_")
	for _, r := range strings.ToUpper(strings.TrimSpace(headerName)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func splitCommandLine(input string) ([]string, error) {
	var (
		args    []string
		cur     strings.Builder
		inQuote rune
		escaped bool
		hasTok  bool
	)
	for _, r := range input {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			hasTok = true
			continue
		}
		if r == '\\' && inQuote != '\'' {
			escaped = true
			continue
		}
		if inQuote != 0 {
			if r == inQuote {
				inQuote = 0
			} else {
				cur.WriteRune(r)
			}
			hasTok = true
			continue
		}
		switch r {
		case '"', '\'':
			inQuote = r
			hasTok = true
		case ' ', '\t', '\n', '\r':
			if hasTok {
				args = append(args, cur.String())
				cur.Reset()
				hasTok = false
			}
		default:
			cur.WriteRune(r)
			hasTok = true
		}
	}
	if inQuote != 0 {
		return nil, fmt.Errorf("unterminated quote in command")
	}
	if hasTok {
		args = append(args, cur.String())
	}
	return args, nil
}

func summarizeServers(servers []syncwire.PluginManifestServer) string {
	if len(servers) == 0 {
		return ""
	}
	parts := make([]string, 0, len(servers))
	for _, srv := range servers {
		if srv.Type == pluginspec.ServerTypeHTTP {
			parts = append(parts, srv.URL)
		} else if cmd := pluginspec.CommandLine(srv); cmd != "" {
			parts = append(parts, cmd)
		}
	}
	return strings.Join(parts, "; ")
}

func summarizeRequiredConfig(items []syncwire.PluginConfigItem) string {
	var names []string
	for _, it := range items {
		if it.Required {
			names = append(names, cmp.Or(it.Title, it.Key))
		}
	}
	return strings.Join(names, ", ")
}

func hasStdioServer(servers []syncwire.PluginManifestServer) bool {
	for _, srv := range servers {
		if srv.Type == pluginspec.ServerTypeStdio {
			return true
		}
	}
	return false
}

func isOfficialURL(rawURL, officialURL string) bool {
	a := strings.TrimSuffix(strings.TrimSpace(rawURL), "/")
	b := strings.TrimSuffix(strings.TrimSpace(officialURL), "/")
	return a != "" && b != "" && strings.EqualFold(a, b)
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func (s *Service) isStoreKeyInUseExternally(ctx context.Context, key string) bool {
	if s.extraStoreKeysInUse == nil {
		return false
	}
	extraKeys, err := s.extraStoreKeysInUse(ctx)
	if err != nil {
		return true
	}
	_, inUse := extraKeys[key]
	return inUse
}

// normalizeKeyValues 把带首尾空白的键名归一化并去重，避免按清理后的键回查原 map 导致密钥静默丢失。
func normalizeKeyValues(in map[string]string) ([]string, map[string]string) {
	if len(in) == 0 {
		return nil, nil
	}
	norm := make(map[string]string, len(in))
	for k, v := range in {
		tk := strings.TrimSpace(k)
		if tk == "" {
			continue
		}
		if existing, exists := norm[tk]; !exists || (existing == "" && v != "") {
			norm[tk] = v
		}
	}
	keys := make([]string, 0, len(norm))
	for k := range norm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, norm
}
