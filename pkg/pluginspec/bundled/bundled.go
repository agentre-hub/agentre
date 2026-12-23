// Package bundled 是随产品附带、首次使用不必联网的插件，桌面端、agentred 与 agentre-server 共用。
// data/ 由 make bundled-plugins 从来源仓库的检出生成，不手改；具体插件只出现在 data/ 里。
//
// 三端必须遵守的约定
//
//   - 同一个插件：标识相同，且来源是官方来源仓库里的同一个目录（SamePlugin）。标识相同而来源不同的
//     是别人的插件，附带的文件不顶替它。
//   - 同一个版本：来源里的 sha256 等于 ContentHash（SameVersion），此时直接用附带的文件，不联网。
//   - 预装出来的那一份，同步标识固定为 SyncID。各设备与账号因此认得出它是同一个插件，不会各有一份；
//     用户自己装的另有标识，与预装记录无关。
//   - 预装过没有另外记录，不看插件行也不看删除标记：server 每个账号每个标识一条，桌面端每台设备每个
//     标识一条。有记录就不再创建，记录不删除。
package bundled

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

//go:embed data
var embedded embed.FS

const (
	indexFile     = "index.json"
	archiveSuffix = ".tar.gz"
	syncIDPrefix  = "bundled-"
)

// File 是插件里的一个文件。
type File struct {
	// Path 是相对插件目录的路径，用 / 分隔。
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Plugin 是一个附带的插件：一份压缩归档，以及核对它用的哈希。
type Plugin struct {
	Key     string `json:"key"`
	Version string `json:"version"`
	// Path 是它在官方来源仓库里的目录。
	Path string `json:"path"`
	// Commit 是官方来源仓库里含有这份内容的提交；还没有发布时为空，这个版本就只能从附带的得到。
	Commit string `json:"commit,omitempty"`
	// ContentHash 标识这个版本，由全部文件的路径、大小与哈希得出，与打包方式无关。
	ContentHash   string `json:"content_hash"`
	ArchiveSHA256 string `json:"archive_sha256"`
	// Files 按路径排序。
	Files []File `json:"files"`

	archive []byte
}

var loaded = sync.OnceValue(func() []Plugin {
	data, err := fs.Sub(embedded, "data")
	if err != nil {
		panic(err)
	}
	plugins, err := Load(data)
	if err != nil {
		// 数据编译在程序里，对不上只能是提交错了；本包的测试先拦下它。
		panic(err)
	}
	return plugins
})

// Plugins 返回附带的全部插件，不解开归档。
func Plugins() []Plugin { return slices.Clone(loaded()) }

// SyncID 是预装出来的那一份插件的同步标识，在每个账号与每台设备上都相同。
func SyncID(key string) string { return syncIDPrefix + key }

// SyncID 见包级的 SyncID。
func (p Plugin) SyncID() string { return SyncID(p.Key) }

// Archive 返回压缩归档的内容，不能修改。
func (p Plugin) Archive() []byte { return p.archive }

// Source 是这个版本的安装来源，之后按它检查更新。
func (p Plugin) Source() syncwire.PluginSourceRef {
	return syncwire.PluginSourceRef{
		Type: syncwire.PluginSourceGit, URL: pluginspec.OfficialSourceURL, Path: p.Path,
		Commit: p.Commit, SHA256: p.ContentHash,
	}
}

// SamePlugin 报告标识为 key、装自 src 的插件是不是这个插件，版本可以不同。
func (p Plugin) SamePlugin(key string, src syncwire.PluginSourceRef) bool {
	return key == p.Key && src.Type == syncwire.PluginSourceGit &&
		repositoryURL(src.URL) == repositoryURL(pluginspec.OfficialSourceURL) &&
		strings.Trim(src.Path, "/") == p.Path
}

// SameVersion 报告标识为 key、装自 src 的插件是不是就是附带的这个版本。
func (p Plugin) SameVersion(key string, src syncwire.PluginSourceRef) bool {
	return p.SamePlugin(key, src) && strings.EqualFold(src.SHA256, p.ContentHash)
}

func repositoryURL(raw string) string {
	return strings.TrimSuffix(strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/"), ".git")
}

// Unpack 把插件解到 dir；写出的每个文件都核对过。失败时 dir 里可能留有一部分，由调用方清理。
func (p Plugin) Unpack(dir string) error {
	wanted := make(map[string]File, len(p.Files))
	for _, f := range p.Files {
		wanted[f.Path] = f
	}
	gz, err := gzip.NewReader(bytes.NewReader(p.archive))
	if err != nil {
		return p.errorf("read archive: %w", err)
	}
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return p.errorf("read archive: %w", err)
		}
		f, ok := wanted[hdr.Name]
		if !ok || hdr.Typeflag != tar.TypeReg || !filepath.IsLocal(filepath.FromSlash(hdr.Name)) {
			return p.errorf("archive holds an unlisted entry %q", hdr.Name)
		}
		delete(wanted, hdr.Name)
		data, err := io.ReadAll(io.LimitReader(tr, f.Size+1))
		if err != nil {
			return p.errorf("read %s: %w", f.Path, err)
		}
		if describe(f.Path, data) != f {
			return p.errorf("%s differs from the recorded hash", f.Path)
		}
		full := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			return err
		}
	}
	for path := range wanted {
		return p.errorf("archive lacks %s", path)
	}
	return nil
}

// Complete 只看 dir 里的文件是否齐全、大小相符，不读内容；内容由 Verify 核对。
func (p Plugin) Complete(dir string) bool {
	for _, f := range p.Files {
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path)))
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			return false
		}
	}
	return true
}

// Verify 逐个核对 dir 里的文件与登记的哈希。
func (p Plugin) Verify(dir string) error {
	for _, f := range p.Files {
		got, err := readFile(dir, f.Path)
		if err != nil {
			return p.errorf("%s: %w", f.Path, err)
		}
		if describe(f.Path, got) != f {
			return p.errorf("%s differs from the recorded hash", f.Path)
		}
	}
	return nil
}

func (p Plugin) errorf(format string, args ...any) error {
	return fmt.Errorf("bundled plugin %s: "+format, append([]any{p.Key}, args...)...)
}

// readFile 只读普通文件：跟着符号链接会把目录外的内容打进包里。
func readFile(dir, rel string) ([]byte, error) {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return os.ReadFile(full) //nolint:gosec // G304: 路径来自打包时登记的清单
}

func describe(path string, data []byte) File {
	return File{Path: path, SHA256: hashOf(data), Size: int64(len(data))}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func contentHash(files []File) string {
	var b strings.Builder
	for _, f := range files {
		_, _ = fmt.Fprintf(&b, "%s %d %s\n", f.SHA256, f.Size, f.Path)
	}
	return hashOf([]byte(b.String()))
}

// Load 读取 WriteData 写出的数据，核对归档与登记的哈希。
func Load(data fs.FS) ([]Plugin, error) {
	raw, err := fs.ReadFile(data, indexFile)
	if err != nil {
		return nil, err
	}
	var plugins []Plugin
	if err := json.Unmarshal(raw, &plugins); err != nil {
		return nil, fmt.Errorf("bundled plugins: %s: %w", indexFile, err)
	}
	for i := range plugins {
		p := &plugins[i]
		if p.archive, err = fs.ReadFile(data, p.Key+archiveSuffix); err != nil {
			return nil, p.errorf("%w", err)
		}
		if hashOf(p.archive) != p.ArchiveSHA256 {
			return nil, p.errorf("archive differs from the recorded hash")
		}
		if contentHash(p.Files) != p.ContentHash {
			return nil, p.errorf("file list differs from the recorded content hash")
		}
	}
	return plugins, nil
}
