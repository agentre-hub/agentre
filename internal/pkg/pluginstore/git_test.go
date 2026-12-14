package pluginstore

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试辅助函数调用本地 git
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initBareRepoWithWork 创建一个本地裸仓库与工作副本，返回 (bareURL, workDir)。
func initBareRepoWithWork(t *testing.T) (string, string) {
	t.Helper()
	bareDir := filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, bareDir, "init", "--bare", "-b", "main")

	workDir := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, workDir, "init", "-b", "main")
	runGitTest(t, workDir, "remote", "add", "origin", "file://"+filepath.ToSlash(bareDir))
	return "file://" + filepath.ToSlash(bareDir), workDir
}

func commitAndPush(t *testing.T, workDir, msg string) string {
	t.Helper()
	runGitTest(t, workDir, "add", "-A")
	runGitTest(t, workDir, "commit", "-m", msg)
	runGitTest(t, workDir, "push", "-u", "origin", "main")
	return runGitTest(t, workDir, "rev-parse", "HEAD")
}

func TestGitFetch_HappyPathSubdirAndCacheHit(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)

	// Put plugin under a subdirectory and a sibling file that must not be checked out.
	writeMinimalPlugin(t, filepath.Join(workDir, "plugins", "demo-git"), "demo-git", "1.0.0")
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("top-level"), 0o644); err != nil {
		t.Fatal(err)
	}
	c1 := commitAndPush(t, workDir, "v1")

	root := t.TempDir()
	st := New(root, WithAllowFileGit(true))

	got, err := st.Fetch(context.Background(), Source{
		Type: SourceTypeGit,
		URL:  bareURL,
		Ref:  "main",
		Path: "plugins/demo-git",
	})
	if err != nil {
		t.Fatalf("Fetch git: %v", err)
	}
	if got.Commit != c1 {
		t.Fatalf("Commit = %q, want %q", got.Commit, c1)
	}
	if got.ID != "demo-git" || got.Kind != KindPlugin || got.Plugin == nil {
		t.Fatalf("unexpected Fetched: %+v", got)
	}
	wantDir := filepath.Join(root, "demo-git", c1)
	if got.Dir != wantDir {
		t.Fatalf("Dir = %q, want %q", got.Dir, wantDir)
	}
	if _, err := os.Stat(filepath.Join(got.Dir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".git must not exist in materialized dir")
	}
	if _, err := os.Stat(filepath.Join(got.Dir, "README.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sibling file outside subdir must not be materialized")
	}
	assertNoTempDirs(t, root)
	assertNoTempDirs(t, filepath.Join(root, "demo-git"))

	// Same commit already on disk -> must not hit remote even if remote is deleted.
	barePath := strings.TrimPrefix(bareURL, "file://")
	if err := os.RemoveAll(barePath); err != nil {
		t.Fatal(err)
	}
	gotCached, err := st.Fetch(context.Background(), Source{
		ID:     "demo-git",
		Type:   SourceTypeGit,
		URL:    bareURL,
		Commit: c1,
		Path:   "plugins/demo-git",
	})
	if err != nil {
		t.Fatalf("cached Fetch should not touch remote: %v", err)
	}
	if gotCached.Dir != wantDir || gotCached.Commit != c1 {
		t.Fatalf("cached Fetch = %+v, want dir=%s commit=%s", gotCached, wantDir, c1)
	}
}

func TestGitFetch_FailurePreservesOldDirectory(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)
	writeMinimalPlugin(t, workDir, "demo-keep", "1.0.0")
	c1 := commitAndPush(t, workDir, "good v1")

	root := t.TempDir()
	st := New(root, WithAllowFileGit(true))

	v1, err := st.Fetch(context.Background(), Source{
		ID:   "demo-keep",
		Type: SourceTypeGit,
		URL:  bareURL,
		Ref:  "main",
	})
	if err != nil {
		t.Fatalf("initial Fetch: %v", err)
	}
	if v1.Commit != c1 {
		t.Fatalf("v1.Commit = %q, want %q", v1.Commit, c1)
	}

	// Push a broken plugin.json as v2.
	if err := os.WriteFile(filepath.Join(workDir, "plugin.json"), []byte(`{invalid json`), 0o644); err != nil {
		t.Fatal(err)
	}
	c2 := commitAndPush(t, workDir, "broken v2")

	_, err = st.Fetch(context.Background(), Source{
		ID:     "demo-keep",
		Type:   SourceTypeGit,
		URL:    bareURL,
		Commit: c2,
	})
	if err == nil {
		t.Fatalf("expected Fetch of broken v2 to fail")
	}

	// Old v1 directory must remain completely intact and no temp dir left behind.
	if _, err := os.Stat(filepath.Join(v1.Dir, "plugin.json")); err != nil {
		t.Fatalf("old v1 directory was damaged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo-keep", c2)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed v2 directory must not exist: %v", err)
	}
	assertNoTempDirs(t, root)
	assertNoTempDirs(t, filepath.Join(root, "demo-keep"))
}

func TestGitFetch_CheckUpdate(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)
	writeMinimalPlugin(t, workDir, "demo-upd", "1.0.0")
	c1 := commitAndPush(t, workDir, "v1")

	st := New(t.TempDir(), WithAllowFileGit(true))

	upd1, err := st.CheckUpdate(context.Background(), Source{
		Type:   SourceTypeGit,
		URL:    bareURL,
		Ref:    "main",
		Commit: c1,
	})
	if err != nil {
		t.Fatalf("CheckUpdate at v1: %v", err)
	}
	if upd1.HasUpdate || upd1.Commit != c1 {
		t.Fatalf("upd1 = %+v, want HasUpdate=false Commit=%s", upd1, c1)
	}

	writeMinimalPlugin(t, workDir, "demo-upd", "1.1.0")
	c2 := commitAndPush(t, workDir, "v2")

	upd2, err := st.CheckUpdate(context.Background(), Source{
		Type:   SourceTypeGit,
		URL:    bareURL,
		Ref:    "main",
		Commit: c1,
	})
	if err != nil {
		t.Fatalf("CheckUpdate at v2: %v", err)
	}
	if !upd2.HasUpdate || upd2.Commit != c2 || upd2.Version != "1.1.0" {
		t.Fatalf("upd2 = %+v, want HasUpdate=true Commit=%s Version=1.1.0", upd2, c2)
	}
}

func TestGitCheckUpdate_MonorepoVersionComparisonAndSkipFetch(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)
	writeMinimalPlugin(t, filepath.Join(workDir, "plugins", "plug-a"), "plug-a", "1.0.0")
	writeMinimalPlugin(t, filepath.Join(workDir, "plugins", "plug-b"), "plug-b", "1.0.0")
	c1 := commitAndPush(t, workDir, "initial monorepo")

	// Wrapper script that records git subcommands so we can verify fetch is skipped when commit did not move.
	logFile := filepath.Join(t.TempDir(), "git-calls.log")
	wrapperPath := filepath.Join(t.TempDir(), "git-wrapper.sh")
	wrapperScript := "#!/bin/sh\necho \"$*\" >> \"" + logFile + "\"\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapperPath, []byte(wrapperScript), 0o755); err != nil {
		t.Fatal(err)
	}

	st := New(t.TempDir(), WithAllowFileGit(true), WithGitBinary(wrapperPath))

	// Same commit: must skip git fetch and report no update.
	updSame, err := st.CheckUpdate(context.Background(), Source{
		Type:    SourceTypeGit,
		URL:     bareURL,
		Ref:     "main",
		Commit:  c1,
		Path:    "plugins/plug-a",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("CheckUpdate same commit: %v", err)
	}
	if updSame.HasUpdate || updSame.Commit != c1 || updSame.Version != "1.0.0" {
		t.Fatalf("updSame = %+v, want HasUpdate=false Commit=%s Version=1.0.0", updSame, c1)
	}
	calls, err := os.ReadFile(logFile) //nolint:gosec // G304: 测试临时目录内文件
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(calls), " fetch ") {
		t.Fatalf("expected git fetch to be skipped when commit did not move, calls:\n%s", string(calls))
	}

	// Only plug-b bumps version; plug-a stays at 1.0.0 while repo HEAD moves to c2.
	writeMinimalPlugin(t, filepath.Join(workDir, "plugins", "plug-b"), "plug-b", "1.1.0")
	c2 := commitAndPush(t, workDir, "bump plug-b")

	updA, err := st.CheckUpdate(context.Background(), Source{
		Type:    SourceTypeGit,
		URL:     bareURL,
		Ref:     "main",
		Commit:  c1,
		Path:    "plugins/plug-a",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("CheckUpdate plug-a: %v", err)
	}
	if updA.HasUpdate || updA.Commit != c2 || updA.Version != "1.0.0" {
		t.Fatalf("updA = %+v, want HasUpdate=false Commit=%s Version=1.0.0", updA, c2)
	}

	updB, err := st.CheckUpdate(context.Background(), Source{
		Type:    SourceTypeGit,
		URL:     bareURL,
		Ref:     "main",
		Commit:  c1,
		Path:    "plugins/plug-b",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("CheckUpdate plug-b: %v", err)
	}
	if !updB.HasUpdate || updB.Commit != c2 || updB.Version != "1.1.0" {
		t.Fatalf("updB = %+v, want HasUpdate=true Commit=%s Version=1.1.0", updB, c2)
	}

	// Empty installed Version falls back to comparing commits.
	updFallback, err := st.CheckUpdate(context.Background(), Source{
		Type:   SourceTypeGit,
		URL:    bareURL,
		Ref:    "main",
		Commit: c1,
		Path:   "plugins/plug-a",
	})
	if err != nil {
		t.Fatalf("CheckUpdate fallback: %v", err)
	}
	if !updFallback.HasUpdate || updFallback.Commit != c2 || updFallback.Version != "1.0.0" {
		t.Fatalf("updFallback = %+v, want HasUpdate=true Commit=%s Version=1.0.0", updFallback, c2)
	}
}

func TestGitFetch_ProtocolAndInputSecurity(t *testing.T) {
	st := New(t.TempDir()) // default: file:// disallowed

	badSources := []struct {
		name string
		src  Source
	}{
		{"ext protocol", Source{Type: SourceTypeGit, URL: "ext::sh -c touch /tmp/pwn"}},
		{"leading dash url", Source{Type: SourceTypeGit, URL: "--upload-pack=evil"}},
		{"control char url", Source{Type: SourceTypeGit, URL: "https://example.com/repo\n.git"}},
		{"plain http", Source{Type: SourceTypeGit, URL: "http://example.com/repo.git"}},
		{"file protocol disallowed by default", Source{Type: SourceTypeGit, URL: "file:///tmp/repo.git"}},
		{"leading dash ref", Source{Type: SourceTypeGit, URL: "https://example.com/repo.git", Ref: "--all"}},
		{"control char ref", Source{Type: SourceTypeGit, URL: "https://example.com/repo.git", Ref: "main\x00"}},
		{"path traversal", Source{Type: SourceTypeGit, URL: "https://example.com/repo.git", Path: "../escape"}},
		{"invalid commit", Source{Type: SourceTypeGit, URL: "https://example.com/repo.git", Commit: "not-a-sha"}},
	}

	for _, tc := range badSources {
		t.Run(tc.name, func(t *testing.T) {
			_, err := st.Fetch(context.Background(), tc.src)
			if !errors.Is(err, ErrInvalidSource) {
				t.Fatalf("Fetch(%s) err = %v, want ErrInvalidSource", tc.name, err)
			}
		})
	}
}

func TestGitFetch_MissingGitReturnsErrMissingRuntime(t *testing.T) {
	st := New(t.TempDir(), WithGitBinary("definitely-nonexistent-git-binary-xyz"))
	_, err := st.Fetch(context.Background(), Source{
		Type: SourceTypeGit,
		URL:  "https://example.com/org/repo.git",
	})
	var missing ErrMissingRuntime
	if !errors.As(err, &missing) || missing.Name != "git" {
		t.Fatalf("err = %v, want ErrMissingRuntime{Name: \"git\"}", err)
	}
	if !errors.Is(err, ErrMissingRuntime{Name: "git"}) {
		t.Fatalf("errors.Is failed for ErrMissingRuntime{\"git\"}")
	}
}
