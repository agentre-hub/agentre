package pluginstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
)

// ErrNotPublished 表示来源只给出内容哈希、没有提交：这个版本还没有出现在来源仓库里，联网也取不到。
var ErrNotPublished = errors.New("plugin version is not published in its source")

// LocalRevisions 是这个来源的版本在 <root>/<id>/ 下可能用的目录名，先列内容哈希。
func (src Source) LocalRevisions() []string {
	var out []string
	if src.Type != SourceTypeGit && src.Type != SourceTypeIndex {
		return nil
	}
	if sum := strings.TrimSpace(src.SHA256); sha256Pattern.MatchString(sum) {
		out = append(out, strings.ToLower(sum))
	}
	if commit := strings.TrimSpace(src.Commit); src.Type == SourceTypeGit && gitCommitPattern.MatchString(commit) {
		out = append(out, strings.ToLower(commit))
	}
	return out
}

// Published 报告这个来源的版本能不能联网取到，见 ErrNotPublished。
func (src Source) Published() bool {
	return src.Type != SourceTypeGit || src.Commit != "" || src.SHA256 == ""
}

// Bundled 交回附带插件在本机的目录。第一次使用时解开；每个进程完整核对一次内容，之后只看文件是否
// 齐全，坏了就重新解开。
func (s *Store) Bundled(p bundled.Plugin) (Fetched, error) {
	s.bundledMu.Lock()
	defer s.bundledMu.Unlock()
	dest := filepath.Join(s.root, p.Key, p.ContentHash)
	if ready, ok := s.bundledReady[dest]; ok && p.Complete(dest) {
		return ready, nil
	}
	if p.Verify(dest) != nil {
		if err := s.unpackBundled(p, dest); err != nil {
			return Fetched{}, err
		}
	}
	fetched, err := validateMaterializedDir(dest, p.Key, KindPlugin, p.Commit, p.ContentHash)
	if err != nil {
		return Fetched{}, err
	}
	if s.bundledReady == nil {
		s.bundledReady = make(map[string]Fetched)
	}
	s.bundledReady[dest] = fetched
	return fetched, nil
}

func (s *Store) unpackBundled(p bundled.Plugin, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create plugin parent dir: %w", err)
	}
	staging, err := os.MkdirTemp(s.root, tempDirPrefix+"bundled-")
	if err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := p.Unpack(staging); err != nil {
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("remove damaged plugin dir: %w", err)
	}
	if err := os.Rename(staging, dest); err != nil {
		return fmt.Errorf("commit materialized dir: %w", err)
	}
	return nil
}
