package pluginstore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// 来源类型常量。
const (
	SourceTypeGit       = "git"
	SourceTypeIndex     = "index"
	SourceTypeDirectory = "directory"
)

// 产物类型常量。
const (
	KindPlugin = "plugin"
	KindApp    = "app"
)

const (
	defaultCatalogTTL         = time.Hour
	defaultGitTimeout         = 2 * time.Minute
	defaultMaxCompressedBytes = 100 << 20 // 100 MiB
	defaultMaxExtractedBytes  = 500 << 20 // 500 MiB
	defaultMaxArchiveEntries  = 20000
	defaultHTTPTimeout        = 2 * time.Minute
	catalogCacheDirName       = "_catalogs"
	tempDirPrefix             = ".tmp-"
)

// 哨兵错误供调用方通过 errors.Is 区分失败原因。
var (
	ErrInvalidSource     = errors.New("invalid plugin source")
	ErrChecksumMismatch  = errors.New("archive sha256 mismatch")
	ErrArchiveTooLarge   = errors.New("archive exceeds size or entry limit")
	ErrUnsafeArchive     = errors.New("archive contains unsafe entry")
	ErrRedirectDowngrade = errors.New("redirect downgraded from https")
	ErrGitFailed         = errors.New("git command failed")
)

// ErrMissingRuntime 表示本机缺少执行所需的外部运行环境（例如 git）。
type ErrMissingRuntime struct {
	Name string
}

func (e ErrMissingRuntime) Error() string {
	return fmt.Sprintf("missing runtime: %s", e.Name)
}

// Source 描述一个插件或应用的获取来源。
type Source struct {
	ID      string `json:"id,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Type    string `json:"type"`
	URL     string `json:"url,omitempty"`
	Ref     string `json:"ref,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
	Archive string `json:"archive,omitempty"`
	// SHA256 是 index 来源的归档校验值；git 来源只有附带的插件带它，是 bundled.Plugin.ContentHash。
	SHA256 string `json:"sha256,omitempty"`
}

// SourceRef 标识一个市场目录来源（git 仓库或 HTTPS .json 索引）。
type SourceRef struct {
	URL string `json:"url"`
	Ref string `json:"ref,omitempty"`
}

// Fetched 是 Fetch 成功后返回落盘目录与经 pluginspec 校验后的清单结果。
type Fetched struct {
	ID       string               `json:"id"`
	Kind     string               `json:"kind"`
	Dir      string               `json:"dir"`
	Commit   string               `json:"commit,omitempty"`
	Archive  string               `json:"archive,omitempty"`
	SHA256   string               `json:"sha256,omitempty"`
	Plugin   *pluginspec.Plugin   `json:"plugin,omitempty"`
	Warnings []pluginspec.Warning `json:"warnings,omitempty"`
	App      *pluginspec.App      `json:"app,omitempty"`
}

// UpdateInfo 表示 CheckUpdate 检查到的最新可用版本信息。
type UpdateInfo struct {
	HasUpdate bool   `json:"has_update"`
	Commit    string `json:"commit,omitempty"`
	Version   string `json:"version,omitempty"`
	Archive   string `json:"archive,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// Option 用于配置 Store 的可选参数。
type Option func(*Store)

// WithHTTPClient 注入自定义 HTTP 客户端（例如测试用 TLS 客户端）。
func WithHTTPClient(c *http.Client) Option {
	return func(s *Store) {
		if c != nil {
			s.httpClient = c
		}
	}
}

// WithGitBinary 指定 git 可执行文件路径或名称，默认使用 PATH 中的 "git"。
func WithGitBinary(bin string) Option {
	return func(s *Store) {
		if strings.TrimSpace(bin) != "" {
			s.gitBinary = bin
		}
	}
}

// WithAllowFileGit 允许 git 使用 file:// 协议（仅用于测试本地裸仓库）。
func WithAllowFileGit(allow bool) Option {
	return func(s *Store) {
		s.allowFileGit = allow
	}
}

// WithAllowLoopbackHTTP 允许对回环地址使用明文 http://（仅用于测试 httptest 服务）。
func WithAllowLoopbackHTTP(allow bool) Option {
	return func(s *Store) {
		s.allowLoopbackHTTP = allow
	}
}

// WithClock 注入时钟函数以便在测试中控制目录缓存过期判定。
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// WithCatalogTTL 覆盖市场目录缓存有效期（默认 1 小时）。
func WithCatalogTTL(d time.Duration) Option {
	return func(s *Store) {
		if d > 0 {
			s.catalogTTL = d
		}
	}
}

// WithGitTimeout 覆盖单次 git 操作的超时上限（默认 2 分钟）。
func WithGitTimeout(d time.Duration) Option {
	return func(s *Store) {
		if d > 0 {
			s.gitTimeout = d
		}
	}
}

// Store 负责插件/应用文件的获取、校验、版本目录管理与市场目录缓存。
type Store struct {
	root               string
	httpClient         *http.Client
	gitBinary          string
	allowFileGit       bool
	allowLoopbackHTTP  bool
	now                func() time.Time
	catalogTTL         time.Duration
	gitTimeout         time.Duration
	maxCompressedBytes int64
	maxExtractedBytes  int64
	maxArchiveEntries  int
	catalogGroup       singleflight.Group

	bundledMu    sync.Mutex
	bundledReady map[string]Fetched // 本进程里已经完整核对过的附带插件，键是目录
}

// New 创建一个以 root 为落盘根目录的 Store。
func New(root string, opts ...Option) *Store {
	s := &Store{
		root: root,
		httpClient: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
		gitBinary:          "git",
		now:                time.Now,
		catalogTTL:         defaultCatalogTTL,
		gitTimeout:         defaultGitTimeout,
		maxCompressedBytes: defaultMaxCompressedBytes,
		maxExtractedBytes:  defaultMaxExtractedBytes,
		maxArchiveEntries:  defaultMaxArchiveEntries,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Fetch 根据来源获取插件或应用目录，经 pluginspec 校验后返回。
// 失败时不会破坏已有版本目录，并会清理临时目录。
func (s *Store) Fetch(ctx context.Context, src Source) (Fetched, error) {
	if src.ID != "" {
		if err := pluginspec.ValidateKey(src.ID); err != nil {
			return Fetched{}, fmt.Errorf("%w: invalid id %q", ErrInvalidSource, src.ID)
		}
	}
	if src.Kind != "" && src.Kind != KindPlugin && src.Kind != KindApp {
		return Fetched{}, fmt.Errorf("%w: invalid kind %q", ErrInvalidSource, src.Kind)
	}

	switch src.Type {
	case SourceTypeGit:
		return s.fetchGit(ctx, src)
	case SourceTypeIndex:
		return s.fetchArchive(ctx, src)
	case SourceTypeDirectory:
		return s.fetchDirectory(src)
	default:
		return Fetched{}, fmt.Errorf("%w: unsupported source type %q", ErrInvalidSource, src.Type)
	}
}

// Remove 删除指定插件或应用在 Store 下的全部版本目录。
func (s *Store) Remove(id string) error {
	if err := pluginspec.ValidateKey(id); err != nil {
		return fmt.Errorf("%w: invalid id %q", ErrInvalidSource, id)
	}
	target := filepath.Join(s.root, id)
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("remove %s: %w", id, err)
	}
	return nil
}

// Prune 清理指定插件或应用在 Store 下除 keep 之外的旧版本目录与残留临时目录。
func (s *Store) Prune(id, keep string) error {
	if err := pluginspec.ValidateKey(id); err != nil {
		return fmt.Errorf("%w: invalid id %q", ErrInvalidSource, id)
	}
	base := filepath.Join(s.root, id)
	entries, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", id, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if keep != "" && name == keep {
			continue
		}
		if err := os.RemoveAll(filepath.Join(base, name)); err != nil {
			return fmt.Errorf("prune %s/%s: %w", id, name, err)
		}
	}
	return nil
}

// CheckUpdate 检查指定来源是否存在新版本。
// git 来源先解析最新提交；提交未变化时跳过抓取；提交变化时浅层稀疏检出对应子目录读取清单版本，
// 优先按已安装 Version 比较（未提供 Version 时回退到提交哈希比较）。
// index 来源优先比较索引条目 Version 与已安装 Version，任一方未知时回退到 sha256 或提交哈希比较。
func (s *Store) CheckUpdate(ctx context.Context, src Source) (UpdateInfo, error) {
	if src.ID != "" {
		if err := pluginspec.ValidateKey(src.ID); err != nil {
			return UpdateInfo{}, fmt.Errorf("%w: invalid id %q", ErrInvalidSource, src.ID)
		}
	}
	switch src.Type {
	case SourceTypeDirectory:
		return UpdateInfo{HasUpdate: false}, nil
	case SourceTypeGit:
		if err := s.validateGitURL(src.URL); err != nil {
			return UpdateInfo{}, err
		}
		if err := validateGitRef(src.Ref); err != nil {
			return UpdateInfo{}, err
		}
		subPath, err := validateGitSubPath(src.Path)
		if err != nil {
			return UpdateInfo{}, err
		}
		if src.Commit != "" {
			if _, err := normalizeGitCommit(src.Commit); err != nil {
				return UpdateInfo{}, err
			}
		}
		latest, err := s.resolveGitCommit(ctx, src.URL, src.Ref)
		if err != nil {
			return UpdateInfo{}, err
		}
		if src.Commit != "" && strings.EqualFold(latest, src.Commit) {
			return UpdateInfo{
				HasUpdate: false,
				Commit:    latest,
				Version:   src.Version,
			}, nil
		}
		latestVersion, err := s.readGitManifestVersion(ctx, src, latest, subPath)
		if err != nil {
			return UpdateInfo{}, err
		}
		var hasUpdate bool
		if src.Version != "" && latestVersion != "" {
			hasUpdate = latestVersion != src.Version
		} else if src.Commit != "" {
			hasUpdate = !strings.EqualFold(latest, src.Commit)
		}
		return UpdateInfo{
			HasUpdate: hasUpdate,
			Commit:    latest,
			Version:   latestVersion,
		}, nil
	case SourceTypeIndex:
		if strings.TrimSpace(src.URL) == "" || strings.TrimSpace(src.ID) == "" {
			return UpdateInfo{}, fmt.Errorf("%w: index update check requires url and id", ErrInvalidSource)
		}
		cat, err := s.Catalog(ctx, SourceRef{URL: src.URL, Ref: src.Ref}, true)
		if err != nil {
			return UpdateInfo{}, err
		}
		entry, ok := findCatalogEntry(cat, src.ID, src.Kind)
		if !ok {
			return UpdateInfo{}, fmt.Errorf("%w: id %q not found in catalog", ErrInvalidSource, src.ID)
		}
		info := UpdateInfo{
			Commit:  cat.Commit,
			Version: entry.Version,
			Archive: entry.Archive,
			SHA256:  entry.SHA256,
		}
		if entry.Version != "" && src.Version != "" {
			info.HasUpdate = entry.Version != src.Version
		} else if entry.SHA256 != "" && src.SHA256 != "" {
			info.HasUpdate = !strings.EqualFold(entry.SHA256, src.SHA256)
		} else if cat.Commit != "" && src.Commit != "" {
			info.HasUpdate = !strings.EqualFold(cat.Commit, src.Commit)
		}
		return info, nil
	default:
		return UpdateInfo{}, fmt.Errorf("%w: unsupported source type %q", ErrInvalidSource, src.Type)
	}
}

func (s *Store) fetchDirectory(src Source) (Fetched, error) {
	if strings.TrimSpace(src.Path) == "" {
		return Fetched{}, fmt.Errorf("%w: directory source requires path", ErrInvalidSource)
	}
	absDir, err := filepath.Abs(src.Path)
	if err != nil {
		return Fetched{}, fmt.Errorf("%w: resolve path: %v", ErrInvalidSource, err)
	}
	return validateMaterializedDir(absDir, src.ID, src.Kind, "", "")
}

// validateMaterializedDir 使用 pluginspec 校验目录内容并组装 Fetched 结果。
func validateMaterializedDir(dir, expectedID, kind, commit, sha string) (Fetched, error) {
	resolvedKind := kind
	if resolvedKind == "" {
		if fileExists(filepath.Join(dir, "plugin.json")) {
			resolvedKind = KindPlugin
		} else if fileExists(filepath.Join(dir, "app.json")) {
			resolvedKind = KindApp
		} else {
			// 默认走 ParsePlugin 以返回标准的清单缺失错误。
			resolvedKind = KindPlugin
		}
	}

	switch resolvedKind {
	case KindPlugin:
		p, warnings, err := pluginspec.ParsePlugin(dir)
		if err != nil {
			return Fetched{}, err
		}
		id := expectedID
		if id == "" {
			id = p.Name
		}
		return Fetched{
			ID:       id,
			Kind:     KindPlugin,
			Dir:      dir,
			Commit:   commit,
			SHA256:   sha,
			Plugin:   p,
			Warnings: warnings,
		}, nil
	case KindApp:
		a, err := pluginspec.ParseApp(dir)
		if err != nil {
			return Fetched{}, err
		}
		id := expectedID
		if id == "" {
			id = a.ID
		}
		return Fetched{
			ID:     id,
			Kind:   KindApp,
			Dir:    dir,
			Commit: commit,
			SHA256: sha,
			App:    a,
		}, nil
	default:
		return Fetched{}, fmt.Errorf("%w: invalid kind %q", ErrInvalidSource, kind)
	}
}

// commitStagingDir 把已校验通过的临时目录原子重命名为 <root>/<id>/<rev>。
// 若目标已存在则保留既有目录并清理临时目录。
func (s *Store) commitStagingDir(stagingDir, id, rev string) (string, error) {
	if err := pluginspec.ValidateKey(id); err != nil {
		return "", fmt.Errorf("%w: invalid id %q", ErrInvalidSource, id)
	}
	if rev == "" || strings.ContainsAny(rev, `/\`) || rev == "." || rev == ".." {
		return "", fmt.Errorf("%w: invalid revision %q", ErrInvalidSource, rev)
	}
	parent := filepath.Join(s.root, id)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create plugin parent dir: %w", err)
	}
	dest := filepath.Join(parent, rev)
	if isDir(dest) {
		_ = os.RemoveAll(stagingDir)
		return dest, nil
	}
	if err := os.Rename(stagingDir, dest); err != nil {
		// 并发写导致目标刚被创建时，复用已有目录。
		if isDir(dest) {
			_ = os.RemoveAll(stagingDir)
			return dest, nil
		}
		return "", fmt.Errorf("commit materialized dir: %w", err)
	}
	return dest, nil
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}
