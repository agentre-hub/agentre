package pluginspec

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// resolveRootDir 解析目录的真实路径，用于后续符号链接越界判定。
func resolveRootDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", newSpecError(ErrInvalidField, dir, "", "not a directory", nil)
	}
	return realRoot, nil
}

// isWithinRoot 判断 target 是否等于 root 或位于 root 之内。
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

// validateRelativePath 校验相对路径不能是绝对路径，也不能经 ".." 越出根目录。
func validateRelativePath(rel, filePath, field string) (string, error) {
	if rel == "" {
		return "", nil
	}
	// 同时拦截 Unix 与 Windows 风格的绝对路径或盘符路径。
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || isWindowsDrivePath(rel) {
		return "", newSpecError(ErrPathEscape, filePath, field, rel, nil)
	}
	normalized := strings.ReplaceAll(rel, `\`, "/")
	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", newSpecError(ErrPathEscape, filePath, field, rel, nil)
	}
	return cleaned, nil
}

func isWindowsDrivePath(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) && p[1] == ':'
}

// checkExistingFileWithin 校验相对路径位于 rootReal 内、文件存在为普通文件且不超过 maxBytes。
func checkExistingFileWithin(rootReal, rel, filePath, field string, maxBytes int64) error {
	cleaned, err := validateRelativePath(rel, filePath, field)
	if err != nil {
		return err
	}
	full := filepath.Join(rootReal, cleaned)
	if err := checkSymlinkWithin(rootReal, full, filePath, field); err != nil {
		return err
	}
	info, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newSpecError(ErrInvalidField, filePath, field, "file does not exist: "+rel, os.ErrNotExist)
		}
		return err
	}
	if info.IsDir() {
		return newSpecError(ErrInvalidField, filePath, field, "expected regular file: "+rel, nil)
	}
	if info.Size() > maxBytes {
		return newSpecError(ErrTooLarge, filePath, field, rel, nil)
	}
	return nil
}

// checkIconFile 校验图标文件位于目录内、扩展名为 .svg/.png、存在且不超过 MaxIconBytes。
func checkIconFile(rootReal, rel, filePath, field string) error {
	cleaned, err := validateRelativePath(rel, filePath, field)
	if err != nil {
		return err
	}
	full := filepath.Join(rootReal, cleaned)
	if err := checkSymlinkWithin(rootReal, full, filePath, field); err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(cleaned))
	if ext != ".svg" && ext != ".png" {
		return newSpecError(ErrInvalidField, filePath, field, "icon must be .svg or .png: "+rel, nil)
	}
	return checkExistingFileWithin(rootReal, rel, filePath, field, MaxIconBytes)
}

// checkSymlinkWithin 检查单个路径（含悬空符号链接）解析后是否留在 rootReal 之内。
func checkSymlinkWithin(rootReal, fullPath, reportPath, field string) error {
	resolved, err := filepath.EvalSymlinks(fullPath)
	if err == nil {
		if !isWithinRoot(rootReal, resolved) {
			return newSpecError(ErrSymlinkEscape, reportPath, field, resolved, nil)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// EvalSymlinks 在目标不存在时会报 ErrNotExist；若自身是悬空符号链接，需要检查其目标是否越界。
	linfo, lerr := os.Lstat(fullPath)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return nil
		}
		return lerr
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		target, rerr := os.Readlink(fullPath)
		if rerr != nil {
			return rerr
		}
		var candidate string
		if filepath.IsAbs(target) {
			candidate = filepath.Clean(target)
		} else {
			candidate = filepath.Clean(filepath.Join(filepath.Dir(fullPath), target))
		}
		if !isWithinRoot(rootReal, candidate) {
			return newSpecError(ErrSymlinkEscape, reportPath, field, target, nil)
		}
	}
	return nil
}

// verifyNoEscapingSymlinks 遍历目录树，拒绝任何解析到 rootReal 之外的文件或目录符号链接，并限制总访问条目数。
func verifyNoEscapingSymlinks(rootReal string) error {
	return verifyNoEscapingSymlinksLimit(rootReal, MaxWalkEntries)
}

func verifyNoEscapingSymlinksLimit(rootReal string, maxEntries int) error {
	visited := map[string]struct{}{rootReal: {}}
	count := 0
	return walkSymlinks(rootReal, rootReal, visited, &count, maxEntries)
}

func walkSymlinks(rootReal, currentDir string, visited map[string]struct{}, count *int, maxEntries int) error {
	entries, err := os.ReadDir(currentDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		full := filepath.Join(currentDir, entry.Name())
		rel, _ := filepath.Rel(rootReal, full)
		relSlash := filepath.ToSlash(rel)

		*count++
		if *count > maxEntries {
			return newSpecError(ErrTooManyEntries, relSlash, "", fmt.Sprintf("exceeds %d entries", maxEntries), nil)
		}

		if entry.Type()&os.ModeSymlink != 0 {
			if err := checkSymlinkWithin(rootReal, full, relSlash, ""); err != nil {
				return err
			}
			// 若指向目录且在 rootReal 内，跟踪扫描并防循环。
			resolved, rerr := filepath.EvalSymlinks(full)
			if rerr != nil {
				continue
			}
			info, serr := os.Stat(resolved)
			if serr == nil && info.IsDir() {
				if _, seen := visited[resolved]; !seen {
					visited[resolved] = struct{}{}
					if err := walkSymlinks(rootReal, resolved, visited, count, maxEntries); err != nil {
						return err
					}
				}
			}
			continue
		}
		if entry.IsDir() {
			if _, seen := visited[full]; !seen {
				visited[full] = struct{}{}
				if err := walkSymlinks(rootReal, full, visited, count, maxEntries); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// readManifestFile 在确认不越界且不超过 MaxManifestBytes 后读取清单文件内容。
func readManifestFile(rootReal, relPath string) ([]byte, error) {
	full := filepath.Join(rootReal, filepath.FromSlash(relPath))
	if err := checkSymlinkWithin(rootReal, full, relPath, ""); err != nil {
		return nil, err
	}
	f, err := os.Open(full) //nolint:gosec // G304: 路径已通过 rootReal 与 checkSymlinkWithin 校验
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxManifestBytes {
		return nil, newSpecError(ErrTooLarge, relPath, "", "exceeds 256 KiB", nil)
	}
	return data, nil
}
