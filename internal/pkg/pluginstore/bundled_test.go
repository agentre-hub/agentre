package pluginstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
)

func packBundled(t *testing.T, key, version string) bundled.Plugin {
	t.Helper()
	dir := t.TempDir()
	manifest := `{"name":"` + key + `","version":"` + version + `"}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := bundled.Pack(dir, key, "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Given 一个附带的插件，When 取它的文件，Then 解到按内容哈希命名的目录，之后与重启后都直接复用。
func TestBundled_UnpacksOnceAndReuses(t *testing.T) {
	root := t.TempDir()
	p := packBundled(t, "demo", "1.0.0")
	got, err := New(root).Bundled(p)
	if err != nil {
		t.Fatalf("Bundled: %v", err)
	}
	if want := filepath.Join(root, "demo", p.ContentHash); got.Dir != want || got.SHA256 != p.ContentHash {
		t.Fatalf("Fetched = %+v, want dir %s", got, want)
	}
	if got.Plugin == nil || got.Plugin.Version != "1.0.0" {
		t.Fatalf("Plugin = %+v", got.Plugin)
	}
	manifest := filepath.Join(got.Dir, "plugin.json")
	before, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(root)
	for range 2 {
		if _, err := restarted.Bundled(p); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(manifest)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("the files were unpacked again (%v)", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, tempDirPrefix+"*")); len(left) != 0 {
		t.Fatalf("temporary directories left: %v", left)
	}
}

// 内容被改坏在下次启动时修好，文件缺失当场修好。
func TestBundled_RepairsDamagedFiles(t *testing.T) {
	p := packBundled(t, "demo", "1.0.0")
	root := t.TempDir()
	st := New(root)
	got, err := st.Bundled(p)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(got.Dir, "plugin.json")
	want, err := os.ReadFile(manifest) //nolint:gosec // G304: 测试自己的临时目录
	if err != nil {
		t.Fatal(err)
	}
	expect := func(t *testing.T, s *Store) {
		t.Helper()
		if _, err := s.Bundled(p); err != nil {
			t.Fatal(err)
		}
		if body, _ := os.ReadFile(manifest); string(body) != string(want) { //nolint:gosec // G304: 同上
			t.Fatalf("manifest = %q", body)
		}
	}

	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	expect(t, st)

	if err := os.WriteFile(manifest, []byte(strings.Repeat("x", len(want))), 0o600); err != nil { //nolint:gosec // G703: 测试自己的临时目录
		t.Fatal(err)
	}
	expect(t, New(root))
}

// Given 一个只有内容哈希、没有提交的官方版本（还没有发布），Then 本机有就用，没有就说明取不到，
// 不运行 git。
func TestFetch_UnpublishedVersionNeverTouchesTheNetwork(t *testing.T) {
	root := t.TempDir()
	st := New(root, WithGitBinary("git-must-not-run"))
	p := packBundled(t, "demo", "1.0.0")
	ref := p.Source()
	src := Source{ID: "demo", Kind: KindPlugin, Type: ref.Type, URL: ref.URL, Path: ref.Path, SHA256: ref.SHA256}

	if _, err := st.Fetch(context.Background(), src); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("Fetch = %v, want ErrNotPublished", err)
	}
	if _, err := st.Bundled(p); err != nil {
		t.Fatal(err)
	}
	got, err := st.Fetch(context.Background(), src)
	if err != nil || got.Dir != filepath.Join(root, "demo", p.ContentHash) {
		t.Fatalf("Fetch = %+v, %v", got, err)
	}
}

func TestSource_LocalRevisions(t *testing.T) {
	commit, sum := strings.Repeat("A", 40), strings.Repeat("B", 64)
	for name, c := range map[string]struct {
		src  Source
		want string
	}{
		"git by commit":          {Source{Type: SourceTypeGit, Commit: commit}, strings.ToLower(commit)},
		"git by content":         {Source{Type: SourceTypeGit, SHA256: sum}, strings.ToLower(sum)},
		"git by both":            {Source{Type: SourceTypeGit, Commit: commit, SHA256: sum}, strings.ToLower(sum) + "," + strings.ToLower(commit)},
		"index":                  {Source{Type: SourceTypeIndex, Commit: commit, SHA256: sum}, strings.ToLower(sum)},
		"unpinned":               {Source{Type: SourceTypeGit}, ""},
		"not a revision":         {Source{Type: SourceTypeGit, Commit: "../x", SHA256: ".."}, ""},
		"directory has no store": {Source{Type: SourceTypeDirectory, SHA256: sum}, ""},
	} {
		if got := strings.Join(c.src.LocalRevisions(), ","); got != c.want {
			t.Errorf("%s: LocalRevisions = %q, want %q", name, got, c.want)
		}
	}
}
