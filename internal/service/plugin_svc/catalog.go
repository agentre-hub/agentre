package plugin_svc

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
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
	if s.pluginsRepo != nil {
		if rows, lerr := s.pluginsRepo.List(ctx); lerr == nil {
			for _, row := range rows {
				if row != nil {
					installedByKey[row.Key] = row
				}
			}
		}
	}

	type sourceFetchResult struct {
		src MarketSourceView
		cat *pluginstore.Catalog
		err error
	}
	results := make([]sourceFetchResult, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(idx int, ms MarketSourceView) {
			defer wg.Done()
			cat, ferr := s.store.Catalog(ctx, pluginstore.SourceRef{URL: ms.URL, Ref: ms.Ref}, refresh)
			results[idx] = sourceFetchResult{src: ms, cat: cat, err: ferr}
		}(i, src)
	}
	wg.Wait()

	items := make([]MarketCatalogItemView, 0)
	var latestFetched int64
	var anyStale bool
	var firstErr error

	s.catalogMu.Lock()
	for _, r := range results {
		st := sourceStatusInfo{}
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

		if r.cat == nil {
			continue
		}
		for _, entry := range r.cat.Plugins {
			items = append(items, s.catalogEntryToItem(r.src, r.cat, entry, installedByKey))
		}
		for _, entry := range r.cat.Apps {
			items = append(items, s.catalogEntryToItem(r.src, r.cat, entry, installedByKey))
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
	}
	s.catalogCache = out
	s.catalogMu.Unlock()
	return out, nil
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
		if row == nil || row.LocalOnly {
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
		diffChanges := pluginspec.Diff(oldManifest, newManifest)
		token := computeDiffConfirmToken(row.SyncID, fetched.Plugin.Version, fetched.Commit, fetched.SHA256, diffChanges)

		s.updatesMu.Lock()
		prev := s.updates[row.SyncID]
		if prev == nil || prev.version != fetched.Plugin.Version || prev.commit != fetched.Commit || prev.confirmToken != token {
			s.updates[row.SyncID] = &cachedUpdate{
				version:      fetched.Plugin.Version,
				commit:       fetched.Commit,
				archive:      fetched.Dir,
				sha256:       fetched.SHA256,
				confirmToken: token,
				changes:      convertDiffChanges(diffChanges),
			}
			changed = true
		}
		s.updatesMu.Unlock()
	}
	if changed {
		s.emitPluginsChanged()
	}
}

func (s *Service) catalogEntryToItem(
	src MarketSourceView,
	cat *pluginstore.Catalog,
	entry pluginstore.CatalogEntry,
	installedByKey map[string]*plugin_entity.Plugin,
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
