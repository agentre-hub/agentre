package pluginstore

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func (s *Store) fetchArchive(ctx context.Context, src Source) (Fetched, error) {
	if err := s.validateHTTPURL(src.Archive); err != nil {
		return Fetched{}, err
	}
	if !sha256Pattern.MatchString(src.SHA256) {
		return Fetched{}, fmt.Errorf("%w: archive requires 64-hex sha256", ErrInvalidSource)
	}
	expectedSHA := strings.ToLower(src.SHA256)

	// 已知 id 且同校验值目录已存在时直接复用，不再请求网络。
	if src.ID != "" {
		dest := filepath.Join(s.root, src.ID, expectedSHA)
		if isDir(dest) {
			validated, err := validateMaterializedDir(dest, src.ID, src.Kind, "", expectedSHA)
			if err != nil {
				return Fetched{}, err
			}
			validated.Archive = src.Archive
			return validated, nil
		}
	}

	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return Fetched{}, fmt.Errorf("create store root: %w", err)
	}

	tmpArchive, err := os.CreateTemp(s.root, tempDirPrefix+"archive-*.tar.gz")
	if err != nil {
		return Fetched{}, fmt.Errorf("create temp archive: %w", err)
	}
	tmpArchivePath := tmpArchive.Name()
	defer func() {
		_ = tmpArchive.Close()
		_ = os.Remove(tmpArchivePath)
	}()

	if err := s.downloadAndVerifyArchive(ctx, src.Archive, expectedSHA, tmpArchive); err != nil {
		return Fetched{}, err
	}
	if _, err := tmpArchive.Seek(0, io.SeekStart); err != nil {
		return Fetched{}, err
	}

	stagingDir, err := os.MkdirTemp(s.root, tempDirPrefix+"extract-")
	if err != nil {
		return Fetched{}, fmt.Errorf("create extract staging dir: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	if err := s.extractTarGz(tmpArchive, stagingDir); err != nil {
		return Fetched{}, err
	}

	contentDir := unwrapSingleRootDir(stagingDir)
	validated, err := validateMaterializedDir(contentDir, src.ID, src.Kind, "", expectedSHA)
	if err != nil {
		return Fetched{}, err
	}

	dest, err := s.commitStagingDir(contentDir, validated.ID, expectedSHA)
	if err != nil {
		return Fetched{}, err
	}
	if contentDir == stagingDir {
		committed = true
	}
	validated.Dir = dest
	validated.Archive = src.Archive
	return validated, nil
}

// downloadAndVerifyArchive 流式下载归档并限制压缩体积，在解压前完成 sha256 校验。
func (s *Store) downloadAndVerifyArchive(ctx context.Context, rawURL, expectedSHA string, dst *os.File) error {
	resp, err := s.httpGet(ctx, rawURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download archive %s: unexpected status %d", rawURL, resp.StatusCode)
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, s.maxCompressedBytes+1)
	n, err := io.Copy(io.MultiWriter(dst, hasher), limited)
	if err != nil {
		return fmt.Errorf("read archive body: %w", err)
	}
	if n > s.maxCompressedBytes {
		return fmt.Errorf("%w: compressed archive exceeds %d bytes", ErrArchiveTooLarge, s.maxCompressedBytes)
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if gotSHA != expectedSHA {
		return fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, gotSHA, expectedSHA)
	}
	return nil
}

// extractTarGz 安全解压 tar.gz：拒绝绝对路径、".."、符号链接越界与设备/特殊文件，限制解压总量与条目数。
func (s *Store) extractTarGz(r io.Reader, dstRoot string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("%w: invalid gzip: %v", ErrUnsafeArchive, err)
	}
	defer func() { _ = gz.Close() }()

	realRoot, err := filepath.EvalSymlinks(dstRoot)
	if err != nil {
		return err
	}

	tr := tar.NewReader(gz)
	entries := 0
	var totalBytes int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: invalid tar stream: %v", ErrUnsafeArchive, err)
		}

		entries++
		if entries > s.maxArchiveEntries {
			return fmt.Errorf("%w: archive exceeds %d entries", ErrArchiveTooLarge, s.maxArchiveEntries)
		}

		// PAX 扩展头由 archive/tar 内部处理，安全跳过。
		if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeGNULongName || hdr.Typeflag == tar.TypeGNULongLink {
			continue
		}

		rel, err := sanitizeTarPath(hdr.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}

		target := filepath.Join(realRoot, filepath.FromSlash(rel))
		parentRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))

		switch hdr.Typeflag {
		case tar.TypeDir:
			if _, err := safeMkdirAll(realRoot, rel); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size < 0 {
				return fmt.Errorf("%w: negative file size for %q", ErrUnsafeArchive, hdr.Name)
			}
			if hdr.Size > s.maxExtractedBytes-totalBytes {
				return fmt.Errorf("%w: extracted size exceeds %d bytes", ErrArchiveTooLarge, s.maxExtractedBytes)
			}
			if _, err := safeMkdirAll(realRoot, parentRel); err != nil {
				return err
			}
			if linfo, lerr := os.Lstat(target); lerr == nil {
				if linfo.Mode()&os.ModeSymlink != 0 || linfo.IsDir() {
					return fmt.Errorf("%w: cannot overwrite non-regular entry %q", ErrUnsafeArchive, hdr.Name)
				}
			} else if !errors.Is(lerr, os.ErrNotExist) {
				return lerr
			}

			perm := sanitizeFileMode(fs.FileMode(hdr.Mode))
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm) //nolint:gosec // G304: 路径已通过 sanitizeTarPath 与逐段防符号链接父目录检查
			if err != nil {
				return err
			}
			remaining := s.maxExtractedBytes - totalBytes
			written, copyErr := io.Copy(out, io.LimitReader(tr, remaining+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			totalBytes += written
			if totalBytes > s.maxExtractedBytes {
				return fmt.Errorf("%w: extracted size exceeds %d bytes", ErrArchiveTooLarge, s.maxExtractedBytes)
			}
		case tar.TypeSymlink:
			if _, err := safeMkdirAll(realRoot, parentRel); err != nil {
				return err
			}
			if _, lerr := os.Lstat(target); lerr == nil {
				return fmt.Errorf("%w: symlink target path already exists: %q", ErrUnsafeArchive, hdr.Name)
			} else if !errors.Is(lerr, os.ErrNotExist) {
				return lerr
			}
			if err := validateTarSymlink(realRoot, target, hdr.Linkname); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		default:
			// 拒绝设备文件（TypeChar/TypeBlock）、管道（TypeFifo）、硬链接（TypeLink）及其他非常规类型。
			return fmt.Errorf("%w: unsupported tar entry type %q for %q", ErrUnsafeArchive, hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

// safeMkdirAll 在 realRoot 下逐段创建目录，拒绝穿过任何既有符号链接或普通文件，
// 防止归档借由先写入的相对符号链接把后续文件或目录落到解压根目录之外。
func safeMkdirAll(realRoot, relDir string) (string, error) {
	if relDir == "" || relDir == "." {
		return realRoot, nil
	}
	cur := realRoot
	for _, seg := range strings.Split(relDir, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("%w: path escapes root: %q", ErrUnsafeArchive, relDir)
		}
		cur = filepath.Join(cur, seg)
		linfo, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := os.Mkdir(cur, 0o755); mkErr != nil {
				return "", mkErr
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: parent dir %q traverses symlink", ErrUnsafeArchive, relDir)
		}
		if !linfo.IsDir() {
			return "", fmt.Errorf("%w: parent path %q is not a directory", ErrUnsafeArchive, relDir)
		}
	}
	return cur, nil
}

func sanitizeTarPath(name string) (string, error) {
	if strings.ContainsRune(name, '\x00') {
		return "", fmt.Errorf("%w: nul byte in path", ErrUnsafeArchive)
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || isWindowsDrive(name) {
		return "", fmt.Errorf("%w: absolute path %q", ErrUnsafeArchive, name)
	}
	normalized := strings.ReplaceAll(name, `\`, "/")
	cleaned := filepath.ToSlash(filepath.Clean(normalized))
	if cleaned == "." || cleaned == "" {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: path escapes root: %q", ErrUnsafeArchive, name)
	}
	return cleaned, nil
}

func validateTarSymlink(dstRoot, linkPath, linkTarget string) error {
	if linkTarget == "" || strings.ContainsRune(linkTarget, '\x00') {
		return fmt.Errorf("%w: invalid symlink target %q", ErrUnsafeArchive, linkTarget)
	}
	if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, `\`) || isWindowsDrive(linkTarget) {
		return fmt.Errorf("%w: absolute symlink target %q", ErrUnsafeArchive, linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(strings.ReplaceAll(linkTarget, `\`, "/"))))
	if !isWithinRoot(dstRoot, resolved) {
		return fmt.Errorf("%w: symlink %q escapes root", ErrUnsafeArchive, linkTarget)
	}
	return nil
}

// ensureParentWithinRoot 确保解压目标的父目录链未通过先前的符号链接越出解压根目录。
func ensureParentWithinRoot(dstRoot, parentDir string) error {
	realRoot, err := filepath.EvalSymlinks(dstRoot)
	if err != nil {
		return err
	}
	realParent, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return err
	}
	if !isWithinRoot(realRoot, realParent) {
		return fmt.Errorf("%w: parent dir escapes root via symlink", ErrUnsafeArchive)
	}
	return nil
}

func isWithinRoot(root, target string) bool {
	if target == root {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(target, prefix)
}

func isWindowsDrive(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) && p[1] == ':'
}

// unwrapSingleRootDir 兼容打包时外层套了一层目录的 tar.gz：若根目录没有清单且仅含一个带清单的子目录则自动解包该层。
func unwrapSingleRootDir(dir string) string {
	if fileExists(filepath.Join(dir, "plugin.json")) || fileExists(filepath.Join(dir, "app.json")) {
		return dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return dir
	}
	sub := filepath.Join(dir, entries[0].Name())
	if fileExists(filepath.Join(sub, "plugin.json")) || fileExists(filepath.Join(sub, "app.json")) {
		return sub
	}
	return dir
}

// httpGet 使用独立克隆的 HTTP 客户端发起 GET 请求，强制禁止从 HTTPS 降级重定向。
func (s *Store) httpGet(ctx context.Context, rawURL string) (*http.Response, error) {
	if err := s.validateHTTPURL(rawURL); err != nil {
		return nil, err
	}

	client := *s.httpClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		for _, prev := range via {
			if strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: %s -> %s", ErrRedirectDowngrade, prev.URL.Scheme, req.URL.Scheme)
			}
		}
		if err := s.validateHTTPURL(req.URL.String()); err != nil {
			return fmt.Errorf("%w: %v", ErrRedirectDowngrade, err)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid url: %v", ErrInvalidSource, err)
	}
	return client.Do(req)
}

func (s *Store) validateHTTPURL(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw || hasControlChar(raw) {
		return fmt.Errorf("%w: invalid url %q", ErrInvalidSource, raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid url %q", ErrInvalidSource, raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if s.allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%w: plain http is not allowed for %q", ErrInvalidSource, raw)
	default:
		return fmt.Errorf("%w: unsupported url scheme %q", ErrInvalidSource, u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
