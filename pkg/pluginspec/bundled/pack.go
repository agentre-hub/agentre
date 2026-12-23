package bundled

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// Pack 把 dir 里的插件打成附带的样子；path 与 commit 是它在官方来源仓库里的目录与提交，没有发布时
// commit 为空。只带走清单引用的界面文件与图标、全部技能，以及顶层的许可文本，源码、测试与构建配置
// 不带。本地进程会用到目录里的哪些文件无从得知，带本地进程的插件因此拒绝。
func Pack(dir, path, commit string) (Plugin, error) {
	parsed, _, err := pluginspec.ParsePlugin(dir)
	if err != nil {
		return Plugin{}, err
	}
	p := Plugin{Key: parsed.Name, Version: parsed.Version, Path: strings.Trim(path, "/"), Commit: commit}

	manifest := pluginspec.Normalize(parsed)
	paths := []string{"plugin.json"}
	for _, server := range manifest.Servers {
		if server.Type != pluginspec.ServerTypeHTTP {
			return Plugin{}, p.errorf("server %s runs a local process; its files cannot be told apart", server.Name)
		}
	}
	if len(manifest.Servers) > 0 {
		paths = append(paths, "mcp.json")
	}
	if icon := parsed.Agentre.Icon; icon != "" {
		paths = append(paths, filepath.ToSlash(filepath.Clean(icon)))
	}
	if manifest.UI != nil {
		for _, f := range manifest.UI.Files() {
			paths = append(paths, f.Path)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Plugin{}, err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && isLicense(entry.Name()) {
			paths = append(paths, entry.Name())
		}
	}
	if len(parsed.Skills) > 0 {
		err := filepath.WalkDir(filepath.Join(dir, "skills"), func(full string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				return err
			}
			rel, err := filepath.Rel(dir, full)
			paths = append(paths, filepath.ToSlash(rel))
			return err
		})
		if err != nil {
			return Plugin{}, err
		}
	}
	slices.Sort(paths)

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return Plugin{}, err
	}
	tw := tar.NewWriter(gz)
	for _, rel := range slices.Compact(paths) {
		data, err := readFile(dir, rel)
		if err != nil {
			return Plugin{}, p.errorf("%s: %w", rel, err)
		}
		// 只写内容决定的字段，同样的文件每次打出同样的归档。
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: rel, Size: int64(len(data)), Mode: 0o644}); err != nil {
			return Plugin{}, err
		}
		if _, err := tw.Write(data); err != nil {
			return Plugin{}, err
		}
		p.Files = append(p.Files, describe(rel, data))
	}
	if err := tw.Close(); err != nil {
		return Plugin{}, err
	}
	if err := gz.Close(); err != nil {
		return Plugin{}, err
	}
	p.archive = buf.Bytes()
	p.ArchiveSHA256 = hashOf(p.archive)
	p.ContentHash = contentHash(p.Files)
	return p, nil
}

func isLicense(name string) bool {
	upper := strings.ToUpper(name)
	return strings.Contains(upper, "LICENSE") || strings.HasPrefix(upper, "NOTICE")
}

// WriteData 把打好的插件写成 Load 能读的样子，并去掉 dir 里不再附带的归档。
func WriteData(dir string, plugins []Plugin) error {
	stale, err := filepath.Glob(filepath.Join(dir, "*"+archiveSuffix))
	if err != nil {
		return err
	}
	for _, old := range stale {
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	for _, p := range plugins {
		if err := os.WriteFile(filepath.Join(dir, p.Key+archiveSuffix), p.archive, 0o644); err != nil {
			return err
		}
	}
	index, err := json.MarshalIndent(plugins, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, indexFile), append(index, '\n'), 0o644)
}
