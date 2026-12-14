package pluginstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Catalog 是市场目录的解析与缓存结果。
type Catalog struct {
	Source    SourceRef      `json:"source"`
	Commit    string         `json:"commit,omitempty"`
	FetchedAt int64          `json:"fetched_at"`
	Plugins   []CatalogEntry `json:"plugins,omitempty"`
	Apps      []CatalogEntry `json:"apps,omitempty"`
	Errors    []CatalogError `json:"errors,omitempty"`
}

// CatalogError 记录索引中单个损坏条目的错误，不阻断其余有效条目。
type CatalogError struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
	ID      string `json:"id,omitempty"`
	Message string `json:"message"`
}

// CatalogEntry 包含市场卡片与详情页所需的清单摘要及安装定位信息。
// 对于 HTTPS 索引，条目中内联的摘要与 manifest 仅为不可信展示数据，
// 实际下载归档后仍会通过 pluginspec 重新解析并校验真实清单。
type CatalogEntry struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
	Homepage    string   `json:"homepage,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Icon        string   `json:"icon,omitempty"`

	Path    string `json:"path,omitempty"`
	Archive string `json:"archive,omitempty"`
	SHA256  string `json:"sha256,omitempty"`

	Manifest *syncwire.PluginManifest    `json:"manifest,omitempty"`
	Tools    []syncwire.DevicePluginTool `json:"tools,omitempty"`

	AppKind      string                      `json:"app_kind,omitempty"`
	Run          []string                    `json:"run,omitempty"`
	Entry        string                      `json:"entry,omitempty"`
	Autostart    bool                        `json:"autostart,omitempty"`
	Config       []syncwire.PluginConfigItem `json:"config,omitempty"`
	UsesAgents   bool                        `json:"uses_agents,omitempty"`
	VisitorAware bool                        `json:"visitor_aware,omitempty"`
}

// ValidateCatalogSource 校验市场来源是否为合法的 git 仓库或以 .json 结尾的 HTTPS 索引。
func (s *Store) ValidateCatalogSource(ref SourceRef) error {
	_, err := s.classifyCatalogSource(ref)
	return err
}

// CachedCatalog 只读取磁盘缓存而不发起网络请求；返回缓存目录与是否已超过 1 小时有效期。
// 供上层实现「先显示上次成功的目录，再在后台刷新」。
func (s *Store) CachedCatalog(ref SourceRef) (*Catalog, bool, error) {
	if _, err := s.classifyCatalogSource(ref); err != nil {
		return nil, true, err
	}
	cached := s.loadCatalogCache(catalogCacheKey(ref))
	if cached == nil {
		return nil, true, nil
	}
	age := s.now().Sub(time.UnixMilli(cached.FetchedAt))
	return cached, age >= s.catalogTTL, nil
}

// Catalog 读取并缓存一个市场来源（git 仓库或以 .json 结尾的 HTTPS 索引）。
// 未过期且未强制刷新时立即返回磁盘缓存；刷新失败时保留旧缓存并把旧缓存与错误一并返回；
// 同一来源的并发刷新自动合并为一次上游请求。
func (s *Store) Catalog(ctx context.Context, ref SourceRef, refresh bool) (*Catalog, error) {
	isJSONIndex, err := s.classifyCatalogSource(ref)
	if err != nil {
		return nil, err
	}

	cacheKey := catalogCacheKey(ref)
	cached := s.loadCatalogCache(cacheKey)
	if cached != nil && !refresh {
		age := s.now().Sub(time.UnixMilli(cached.FetchedAt))
		if age < s.catalogTTL {
			return cached, nil
		}
	}

	ch := s.catalogGroup.DoChan(cacheKey, func() (any, error) {
		// 脱离单个调用方取消信号，避免并发等待者被其中一个调用方中断，同时保留固定超时上限。
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.gitTimeout)
		defer cancel()

		var fresh *Catalog
		var fetchErr error
		if isJSONIndex {
			fresh, fetchErr = s.fetchHTTPSIndexCatalog(fetchCtx, ref)
		} else {
			fresh, fetchErr = s.fetchGitCatalog(fetchCtx, ref)
		}
		if fetchErr != nil {
			return nil, fetchErr
		}
		fresh.FetchedAt = s.now().UnixMilli()
		if saveErr := s.saveCatalogCache(cacheKey, fresh); saveErr != nil {
			// 写缓存失败不影响返回本次已成功取回的目录。
			logger.Ctx(fetchCtx).Warn("pluginstore.Catalog: save catalog cache failed",
				zap.String("cacheKey", cacheKey),
				zap.Error(saveErr))
		}
		return fresh, nil
	})

	select {
	case <-ctx.Done():
		if cached != nil {
			return cached, ctx.Err()
		}
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			if cached != nil {
				return cached, res.Err
			}
			return nil, res.Err
		}
		return res.Val.(*Catalog), nil
	}
}

func (s *Store) classifyCatalogSource(ref SourceRef) (isJSONIndex bool, err error) {
	raw := strings.TrimSpace(ref.URL)
	if raw == "" || raw != ref.URL || hasControlChar(raw) {
		return false, fmt.Errorf("%w: invalid catalog url %q", ErrInvalidSource, ref.URL)
	}
	if u, parseErr := url.Parse(raw); parseErr == nil && (strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "http")) {
		if strings.HasSuffix(strings.ToLower(u.Path), ".json") {
			if err := s.validateHTTPURL(raw); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	if err := s.validateGitURL(raw); err != nil {
		return false, err
	}
	if err := validateGitRef(ref.Ref); err != nil {
		return false, err
	}
	return false, nil
}

func (s *Store) fetchGitCatalog(ctx context.Context, ref SourceRef) (*Catalog, error) {
	commit, err := s.resolveGitCommit(ctx, ref.URL, ref.Ref)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return nil, fmt.Errorf("create store root: %w", err)
	}
	repoTmp, err := os.MkdirTemp(s.root, tempDirPrefix+"catalog-git-")
	if err != nil {
		return nil, fmt.Errorf("create catalog temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(repoTmp) }()

	if err := s.checkoutGitCommit(ctx, repoTmp, ref.URL, commit, ""); err != nil {
		return nil, err
	}

	indexPath := filepath.Join(repoTmp, "index.json")
	if err := ensureParentWithinRoot(repoTmp, indexPath); err != nil {
		return nil, fmt.Errorf("%w: index.json escapes repository", ErrInvalidSource)
	}
	rawIndex, err := readLimitedFile(indexPath, pluginspec.MaxIndexBytes)
	if err != nil {
		return nil, fmt.Errorf("read index.json: %w", err)
	}

	idx, entryErrs, err := pluginspec.ParseIndex(rawIndex)
	if err != nil {
		return nil, err
	}
	inlinePlugins, inlineApps := parseInlineIndexSummaries(rawIndex)

	cat := &Catalog{
		Source: ref,
		Commit: commit,
		Errors: convertEntryErrors(entryErrs),
	}

	for i, pe := range idx.Plugins {
		if pe.Path != "" {
			dir := filepath.Join(repoTmp, filepath.FromSlash(pe.Path))
			if err := ensureParentWithinRoot(repoTmp, dir); err != nil {
				cat.Errors = append(cat.Errors, CatalogError{
					Section: "plugins",
					Index:   i,
					ID:      pe.ID,
					Message: err.Error(),
				})
				continue
			}
			entry, parseErr := buildGitPluginCatalogEntry(pe, dir)
			if parseErr != nil {
				cat.Errors = append(cat.Errors, CatalogError{
					Section: "plugins",
					Index:   i,
					ID:      pe.ID,
					Message: parseErr.Error(),
				})
				continue
			}
			if inline, ok := inlinePlugins[pe.ID]; ok && len(entry.Tools) == 0 && len(inline.Tools) > 0 {
				entry.Tools = slices.Clone(inline.Tools)
			}
			cat.Plugins = append(cat.Plugins, entry)
		} else {
			entry := inlinePlugins[pe.ID]
			entry.ID = pe.ID
			entry.Kind = KindPlugin
			entry.Path = ""
			entry.Archive = pe.Archive
			entry.SHA256 = pe.SHA256
			if !pluginspec.IsValidIconDataURI(entry.Icon) {
				entry.Icon = ""
			}
			cat.Plugins = append(cat.Plugins, entry)
		}
	}

	for i, ae := range idx.Apps {
		if ae.Path != "" {
			dir := filepath.Join(repoTmp, filepath.FromSlash(ae.Path))
			if err := ensureParentWithinRoot(repoTmp, dir); err != nil {
				cat.Errors = append(cat.Errors, CatalogError{
					Section: "apps",
					Index:   i,
					ID:      ae.ID,
					Message: err.Error(),
				})
				continue
			}
			entry, parseErr := buildGitAppCatalogEntry(ae, dir)
			if parseErr != nil {
				cat.Errors = append(cat.Errors, CatalogError{
					Section: "apps",
					Index:   i,
					ID:      ae.ID,
					Message: parseErr.Error(),
				})
				continue
			}
			cat.Apps = append(cat.Apps, entry)
		} else {
			entry := inlineApps[ae.ID]
			entry.ID = ae.ID
			entry.Kind = KindApp
			entry.Path = ""
			entry.Archive = ae.Archive
			entry.SHA256 = ae.SHA256
			if !pluginspec.IsValidIconDataURI(entry.Icon) {
				entry.Icon = ""
			}
			cat.Apps = append(cat.Apps, entry)
		}
	}

	return cat, nil
}

func buildGitPluginCatalogEntry(ie pluginspec.IndexEntry, dir string) (CatalogEntry, error) {
	p, _, err := pluginspec.ParsePlugin(dir)
	if err != nil {
		return CatalogEntry{}, err
	}
	norm := pluginspec.Normalize(p)
	iconURI := ""
	if p.Agentre.Icon != "" {
		iconURI, _ = pluginspec.LoadIconDataURI(dir, p.Agentre.Icon)
	}
	return CatalogEntry{
		ID:          ie.ID,
		Kind:        KindPlugin,
		Name:        p.Name,
		DisplayName: norm.DisplayName,
		Description: p.Description,
		Version:     p.Version,
		Publisher:   norm.Publisher,
		Homepage:    norm.Homepage,
		Categories:  slices.Clone(norm.Categories),
		Icon:        iconURI,
		Path:        ie.Path,
		Manifest:    &norm,
	}, nil
}

func buildGitAppCatalogEntry(ie pluginspec.IndexEntry, dir string) (CatalogEntry, error) {
	a, err := pluginspec.ParseApp(dir)
	if err != nil {
		return CatalogEntry{}, err
	}
	iconURI := ""
	if a.Icon != "" {
		iconURI, _ = pluginspec.LoadIconDataURI(dir, a.Icon)
	}
	return CatalogEntry{
		ID:           ie.ID,
		Kind:         KindApp,
		Name:         a.Name,
		Description:  a.Description,
		Version:      a.Version,
		Icon:         iconURI,
		Path:         ie.Path,
		AppKind:      a.Kind,
		Run:          slices.Clone(a.Run),
		Entry:        a.Entry,
		Autostart:    a.Autostart,
		Config:       convertAppConfig(a.Config),
		UsesAgents:   a.UsesAgents,
		VisitorAware: a.VisitorAware,
	}, nil
}

func (s *Store) fetchHTTPSIndexCatalog(ctx context.Context, ref SourceRef) (*Catalog, error) {
	resp, err := s.httpGet(ctx, ref.URL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch index %s: unexpected status %d", ref.URL, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, pluginspec.MaxIndexBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read index body: %w", err)
	}
	if len(raw) > pluginspec.MaxIndexBytes {
		return nil, fmt.Errorf("%w: index exceeds %d bytes", ErrArchiveTooLarge, pluginspec.MaxIndexBytes)
	}

	idx, entryErrs, err := pluginspec.ParseIndex(raw)
	if err != nil {
		return nil, err
	}

	inlinePlugins, inlineApps := parseInlineIndexSummaries(raw)

	cat := &Catalog{
		Source: ref,
		Errors: convertEntryErrors(entryErrs),
	}

	for _, pe := range idx.Plugins {
		entry := inlinePlugins[pe.ID]
		entry.ID = pe.ID
		entry.Kind = KindPlugin
		entry.Path = pe.Path
		entry.Archive = pe.Archive
		entry.SHA256 = pe.SHA256
		if !pluginspec.IsValidIconDataURI(entry.Icon) {
			entry.Icon = ""
		}
		cat.Plugins = append(cat.Plugins, entry)
	}

	for _, ae := range idx.Apps {
		entry := inlineApps[ae.ID]
		entry.ID = ae.ID
		entry.Kind = KindApp
		entry.Path = ae.Path
		entry.Archive = ae.Archive
		entry.SHA256 = ae.SHA256
		if !pluginspec.IsValidIconDataURI(entry.Icon) {
			entry.Icon = ""
		}
		cat.Apps = append(cat.Apps, entry)
	}

	return cat, nil
}

// parseInlineIndexSummaries 按 CatalogEntry 自身的扁平 snake_case JSON 结构解析 HTTPS 索引内联摘要。
// 返回的数据仅用于市场展示，调用方必须用 pluginspec 校验后的标识与来源字段覆盖，并过滤非法图标。
func parseInlineIndexSummaries(raw []byte) (map[string]CatalogEntry, map[string]CatalogEntry) {
	var doc struct {
		Plugins []json.RawMessage `json:"plugins"`
		Apps    []json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil
	}
	parseSection := func(list []json.RawMessage) map[string]CatalogEntry {
		out := make(map[string]CatalogEntry, len(list))
		for _, item := range list {
			var entry CatalogEntry
			if err := json.Unmarshal(item, &entry); err != nil || entry.ID == "" {
				continue
			}
			if _, dup := out[entry.ID]; dup {
				continue
			}
			out[entry.ID] = entry
		}
		return out
	}
	return parseSection(doc.Plugins), parseSection(doc.Apps)
}

func convertAppConfig(fields []pluginspec.ConfigField) []syncwire.PluginConfigItem {
	if len(fields) == 0 {
		return nil
	}
	out := make([]syncwire.PluginConfigItem, 0, len(fields))
	for _, f := range fields {
		item := syncwire.PluginConfigItem{
			Key:         f.Key,
			Title:       f.Title,
			Description: f.Description,
			Type:        f.Type,
			Options:     slices.Clone(f.Options),
			Secret:      f.Secret,
			Required:    f.Required,
			Default:     f.Default,
		}
		if f.Header != nil {
			item.Header = &syncwire.PluginConfigHeader{
				Name:   f.Header.Name,
				Prefix: f.Header.Prefix,
			}
		}
		out = append(out, item)
	}
	return out
}

func convertEntryErrors(errs []pluginspec.EntryError) []CatalogError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]CatalogError, 0, len(errs))
	for _, e := range errs {
		msg := ""
		if e.Err != nil {
			msg = e.Err.Error()
		}
		out = append(out, CatalogError{
			Section: e.Section,
			Index:   e.Index,
			ID:      e.ID,
			Message: msg,
		})
	}
	return out
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: 仅用于已通过边界校验的目录内文件
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func catalogCacheKey(ref SourceRef) string {
	sum := sha256.Sum256([]byte(ref.URL + "\x00" + ref.Ref))
	return hex.EncodeToString(sum[:])
}

func (s *Store) catalogCachePath(key string) string {
	return filepath.Join(s.root, catalogCacheDirName, key+".json")
}

func (s *Store) loadCatalogCache(key string) *Catalog {
	raw, err := os.ReadFile(s.catalogCachePath(key))
	if err != nil {
		return nil
	}
	var cat Catalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil
	}
	return &cat
}

func (s *Store) saveCatalogCache(key string, cat *Catalog) error {
	cacheDir := filepath.Join(s.root, catalogCacheDirName)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(cacheDir, tempDirPrefix+"cat-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.catalogCachePath(key)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func findCatalogEntry(cat *Catalog, id, kind string) (CatalogEntry, bool) {
	if cat == nil {
		return CatalogEntry{}, false
	}
	if kind == "" || kind == KindPlugin {
		for _, p := range cat.Plugins {
			if p.ID == id {
				return p, true
			}
		}
	}
	if kind == "" || kind == KindApp {
		for _, a := range cat.Apps {
			if a.ID == id {
				return a, true
			}
		}
	}
	return CatalogEntry{}, false
}
