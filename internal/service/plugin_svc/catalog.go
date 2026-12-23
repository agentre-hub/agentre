package plugin_svc

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// GetCatalog 并行读取所有已配置市场来源（官方来源 + 自定义来源），合并为市场列表，
// 附带已安装与可更新状态；刷新失败时保留上次成功缓存并标出原因与稳定错误码。
func (s *Service) GetCatalog(ctx context.Context, refresh bool) (*MarketCatalogResult, error) {
	sources, err := s.ListSources(ctx)
	if err != nil {
		return nil, err
	}

	installedByKey := make(map[string]*plugin_entity.Plugin)
	var installedRows []*plugin_entity.Plugin
	if s.pluginsRepo != nil {
		if rows, lerr := s.pluginsRepo.List(ctx); lerr == nil {
			installedRows = rows
			for _, row := range rows {
				if row != nil {
					installedByKey[row.Key] = row
				}
			}
		}
	}

	type sourceFetchResult struct {
		src           MarketSourceView
		cat           *pluginstore.Catalog
		err           error
		preserveState bool
		bgRefresh     bool
	}
	results := make([]sourceFetchResult, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(idx int, ms MarketSourceView) {
			defer wg.Done()
			ref := pluginstore.SourceRef{URL: ms.URL, Ref: ms.Ref}
			if !refresh {
				cached, expired, cerr := s.store.CachedCatalog(ref)
				if cerr != nil {
					results[idx] = sourceFetchResult{src: ms, err: cerr}
					return
				}
				if cached != nil {
					results[idx] = sourceFetchResult{
						src:           ms,
						cat:           cached,
						preserveState: true,
						bgRefresh:     expired,
					}
					return
				}
			}
			cat, ferr := s.store.Catalog(ctx, ref, refresh)
			results[idx] = sourceFetchResult{src: ms, cat: cat, err: ferr}
		}(i, src)
	}
	wg.Wait()

	items := make([]MarketCatalogItemView, 0)
	var latestFetched int64
	var anyStale bool
	var firstErr error
	var firstErrText string
	var firstErrCode string
	var toRefreshBG []MarketSourceView

	s.catalogMu.Lock()
	for _, r := range results {
		st := sourceStatusInfo{}
		if r.preserveState {
			if prev, ok := s.sourceStatuses[r.src.SyncID]; ok && r.cat != nil && prev.fetchedAt == r.cat.FetchedAt && prev.errText != "" {
				st = prev
				if st.stale {
					anyStale = true
				}
				if firstErr == nil && firstErrText == "" {
					firstErrText = st.errText
					firstErrCode = st.errCode
				}
			}
		}
		if r.cat != nil {
			st.fetchedAt = r.cat.FetchedAt
			if r.cat.FetchedAt > latestFetched {
				latestFetched = r.cat.FetchedAt
			}
		}
		if r.err != nil {
			st.errText = r.err.Error()
			st.errCode = ReasonCodeOf(r.err)
			if r.cat != nil {
				st.stale = true
				anyStale = true
			}
			if firstErr == nil {
				firstErr = r.err
			}
		}
		s.sourceStatuses[r.src.SyncID] = st
		if r.bgRefresh {
			toRefreshBG = append(toRefreshBG, r.src)
		}

		if r.cat == nil {
			continue
		}
		for _, entry := range r.cat.Plugins {
			items = append(items, s.catalogEntryToItem(r.src, r.cat, entry, installedByKey, installedRows))
		}
		for _, entry := range r.cat.Apps {
			items = append(items, s.catalogEntryToItem(r.src, r.cat, entry, installedByKey, installedRows))
		}
	}

	out := &MarketCatalogResult{
		Items:     items,
		FetchedAt: latestFetched,
		Stale:     anyStale,
	}
	if firstErr != nil {
		out.Error = firstErr.Error()
		out.ErrorCode = ReasonCodeOf(firstErr)
	} else if firstErrText != "" {
		out.Error = firstErrText
		out.ErrorCode = firstErrCode
	}
	s.catalogCache = out
	s.catalogMu.Unlock()

	for _, ms := range toRefreshBG {
		s.triggerBackgroundCatalogRefresh(ms)
	}
	return out, nil
}

func (s *Service) triggerBackgroundCatalogRefresh(ms MarketSourceView) {
	s.catalogMu.Lock()
	if s.catalogRefreshing[ms.SyncID] {
		s.catalogMu.Unlock()
		return
	}
	s.catalogRefreshing[ms.SyncID] = true
	s.catalogMu.Unlock()

	if !s.spawnBG(func() {
		defer func() {
			s.catalogMu.Lock()
			delete(s.catalogRefreshing, ms.SyncID)
			s.catalogMu.Unlock()
		}()
		cat, err := s.store.Catalog(s.bgCtx, pluginstore.SourceRef{URL: ms.URL, Ref: ms.Ref}, true)
		if s.bgCtx.Err() != nil {
			return
		}
		st := sourceStatusInfo{}
		if cat != nil {
			st.fetchedAt = cat.FetchedAt
		}
		if err != nil {
			st.errText = err.Error()
			st.errCode = ReasonCodeOf(err)
			if cat != nil {
				st.stale = true
			}
		}
		s.catalogMu.Lock()
		s.sourceStatuses[ms.SyncID] = st
		s.catalogMu.Unlock()
		s.emitPluginsChanged()
	}) {
		s.catalogMu.Lock()
		delete(s.catalogRefreshing, ms.SyncID)
		s.catalogMu.Unlock()
	}
}

// GetCatalogItem 从缓存目录中查找单条市场项；缓存为空时先按非强制刷新拉取一次。
func (s *Service) GetCatalogItem(ctx context.Context, id string) (*MarketCatalogItemView, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	s.catalogMu.RLock()
	cache := s.catalogCache
	s.catalogMu.RUnlock()
	if cache == nil {
		var err error
		cache, err = s.GetCatalog(ctx, false)
		if err != nil {
			return nil, err
		}
	}
	for i := range cache.Items {
		if cache.Items[i].ID == id || cache.Items[i].Key == id {
			cp := cache.Items[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// CheckUpdates 检查所有可更新插件（git / index 来源）的新版本并缓存差异与确认令牌。
func (s *Service) CheckUpdates(ctx context.Context) {
	if s.pluginsRepo == nil || s.store == nil {
		return
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return
	}
	s.saveLastUpdateCheck(s.now())
	changed := false
	for _, row := range rows {
		if row == nil || row.IsDirectory() {
			continue
		}
		fetched, ferr := s.fetchLatestForPlugin(ctx, row)
		if ferr != nil {
			continue
		}
		if fetched == nil || fetched.Plugin == nil {
			s.updatesMu.Lock()
			if _, existed := s.updates[row.SyncID]; existed {
				delete(s.updates, row.SyncID)
				changed = true
			}
			s.updatesMu.Unlock()
			continue
		}
		oldManifest, _ := row.GetManifest()
		newManifest := pluginspec.Normalize(fetched.Plugin)
		update := newCachedUpdate(row.SyncID, fetched, pluginspec.Diff(oldManifest, newManifest))

		s.updatesMu.Lock()
		prev := s.updates[row.SyncID]
		if prev == nil || prev.version != update.version || prev.commit != update.commit || prev.confirmToken != update.confirmToken {
			s.updates[row.SyncID] = update
			changed = true
		}
		s.updatesMu.Unlock()
	}
	if changed {
		s.emitPluginsChanged()
	}
}

// catalogFact 是取来 origin 之后读到的清单。
type catalogFact struct {
	origin   string
	manifest syncwire.PluginManifest
}

func catalogFactKey(item MarketCatalogItemView) string { return item.SourceSyncID + "|" + item.Key }

func catalogOrigin(item MarketCatalogItemView) string {
	src := item.SourceSpec
	return pluginSourceKey(plugin_entity.Source{
		URL: src.URL, Ref: src.Ref, Commit: src.Commit, Path: src.Path, Archive: src.Archive, SHA256: src.SHA256,
	})
}

// requireShown 拒绝安装一个要得比条目写出来的多的界面插件：用户同意的只是条目上的那些。真正的清单
// 记下来，接下来读目录看到的就是它，用户能就着它重新确认。
func (s *Service) requireShown(ctx context.Context, item MarketCatalogItemView, manifest syncwire.PluginManifest) error {
	if manifest.UI == nil {
		return nil
	}
	shown := syncwire.PluginManifest{
		Permissions: item.Permissions, Domains: item.Domains, Callbacks: item.Callbacks, Events: item.Events,
	}
	if item.UI != nil {
		shown.UI = &syncwire.PluginManifestUI{Actions: item.UI.Actions, Domains: item.UI.Domains}
		for _, c := range item.UI.Claims {
			shown.UI.Claims = append(shown.UI.Claims, syncwire.PluginUIClaim{Placement: c.Placement, Name: c.Name})
		}
	}
	unseen := pluginspec.Diff(shown, syncwire.PluginManifest{
		Permissions: manifest.Permissions, Domains: manifest.Domains, Callbacks: manifest.Callbacks,
		Events: manifest.Events, UI: manifest.UI,
	})
	// 条目不带启动清单，只有给用户看的那一行：运行的命令或连接的地址与它不同，就是没有看过。
	runs := summarizeServers(manifest.Servers)
	if len(unseen) == 0 && (runs == "" || runs == item.RunsSummary) {
		return nil
	}
	s.catalogMu.Lock()
	s.catalogFacts[catalogFactKey(item)] = catalogFact{origin: catalogOrigin(item), manifest: manifest}
	s.catalogCache = nil
	s.catalogMu.Unlock()
	s.emitPluginsChanged()
	logger.Ctx(ctx).Info("plugin_svc.requireShown: plugin asks for more than its market entry showed",
		zap.String("pluginKey", item.Key), zap.Int("unseen", len(unseen)), zap.Bool("runsDiffer", runs != item.RunsSummary))
	return ErrPluginPreviewStale
}

func (s *Service) catalogEntryToItem(
	src MarketSourceView,
	cat *pluginstore.Catalog,
	entry pluginstore.CatalogEntry,
	installedByKey map[string]*plugin_entity.Plugin,
	installedRows []*plugin_entity.Plugin,
) MarketCatalogItemView {
	name := entry.DisplayName
	if name == "" {
		name = entry.Name
	}
	if name == "" {
		name = entry.ID
	}
	itemID := src.SyncID + ":" + entry.Kind + ":" + entry.ID
	srcType := syncwire.PluginSourceGit
	if entry.Archive != "" {
		srcType = syncwire.PluginSourceIndex
	}

	item := MarketCatalogItemView{
		ID:           itemID,
		Kind:         entry.Kind,
		Key:          entry.ID,
		Name:         name,
		Version:      entry.Version,
		Description:  entry.Description,
		Icon:         entry.Icon,
		Publisher:    entry.Publisher,
		Categories:   slices.Clone(entry.Categories),
		SourceSyncID: src.SyncID,
		SourceName:   src.Name,
		Official:     src.Official,
		Homepage:     entry.Homepage,
		UsesAgents:   entry.UsesAgents,
		AppKind:      entry.AppKind,
		Permissions:  []string{},
		Tools:        syncToolsToView(entry.Tools),
		SourceSpec: PluginOriginView{
			Type:         srcType,
			URL:          src.URL,
			Ref:          src.Ref,
			Commit:       cat.Commit,
			Path:         entry.Path,
			Archive:      entry.Archive,
			SHA256:       entry.SHA256,
			SourceSyncID: src.SyncID,
			SourceName:   src.Name,
			Official:     src.Official,
		},
	}
	if item.Categories == nil {
		item.Categories = []string{}
	}
	if fact, ok := s.catalogFacts[catalogFactKey(item)]; ok && fact.origin == catalogOrigin(item) {
		entry.Manifest = &fact.manifest
	}
	if entry.Manifest != nil {
		item.Permissions = slices.Clone(entry.Manifest.Permissions)
		if item.Permissions == nil {
			item.Permissions = []string{}
		}
		item.Domains = slices.Clone(entry.Manifest.Domains)
		item.Callbacks = slices.Clone(entry.Manifest.Callbacks)
		item.Events = slices.Clone(entry.Manifest.Events)
		item.RunsSummary = summarizeServers(entry.Manifest.Servers)
		item.RunsSubprocess = hasStdioServer(entry.Manifest.Servers)
		item.NeedsConfigSummary = summarizeRequiredConfig(entry.Manifest.Config)
		if manifestRequiresDevicePlacement(*entry.Manifest) {
			item.PlacementRequired = syncwire.PluginPlacementDevice
		}
		if entry.Manifest.UI != nil {
			item.UI = manifestUIToView(entry.Manifest.UI)
			item.Conflicts, _ = findClaimConflictsInRows(installedRows, "", entry.ID, entry.Manifest.UI)
		}
	}

	if entry.AppKind == syncwire.AppKindProgram {
		item.RunsSummary = strings.Join(entry.Run, " ")
		item.RunsSubprocess = true
		item.NeedsConfigSummary = summarizeRequiredConfig(entry.Config)
	}

	if entry.Kind == pluginstore.KindPlugin {
		if installed, ok := installedByKey[entry.ID]; ok && installed != nil {
			item.InstalledSyncID = installed.SyncID
			item.InstalledVersion = installed.Version
			if len(item.Tools) == 0 && s.host != nil {
				if hostTools := s.host.Tools(installed.SyncID); len(hostTools) > 0 {
					tools := make([]PluginToolView, 0, len(hostTools))
					for _, tl := range hostTools {
						if tl.Hidden {
							continue
						}
						tools = append(tools, PluginToolView{
							Name:        tl.Name,
							Title:       tl.Title,
							Description: tl.Description,
							ReadOnly:    tl.ReadOnly,
						})
					}
					item.Tools = tools
				}
			}
			s.updatesMu.RLock()
			upd := s.updates[installed.SyncID]
			s.updatesMu.RUnlock()
			if upd != nil {
				item.UpdateAvailable = &PluginUpdateAvailableView{
					Version:      upd.version,
					Commit:       upd.commit,
					ConfirmToken: upd.confirmToken,
					Changes:      slices.Clone(upd.changes),
				}
			}
		}
	}
	return item
}
