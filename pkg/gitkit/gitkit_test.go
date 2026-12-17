package gitkit_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/gitkit"
)

// testGit 在测试临时目录中直接调用系统 git 布置夹具，隔离全局与系统配置。
func testGit(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
		"LC_ALL=C",
	)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s failed: %v\nstdout: %s\nstderr: %s", args, dir, err, out.String(), errBuf.String())
	}
	return out.String()
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Tester")
	testGit(t, dir, nil, "config", "user.email", "tester@example.com")
	return dir
}

func initBareRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "--bare", "-b", "main")
	return dir
}

func writeRepoFile(t *testing.T, dir, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func commitAll(t *testing.T, dir, msg string) string {
	t.Helper()
	testGit(t, dir, nil, "add", "-A")
	testGit(t, dir, nil, "commit", "-m", msg)
	return strings.TrimSpace(testGit(t, dir, nil, "rev-parse", "HEAD"))
}

func assertErrorCode(t *testing.T, err error, wantCode string) *gitkit.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", wantCode)
	}
	var ge *gitkit.Error
	if !errors.As(err, &ge) {
		t.Fatalf("expected *gitkit.Error (code %q), got %T: %v", wantCode, err, err)
	}
	if ge.Code != wantCode {
		t.Fatalf("expected error code %q, got %q (detail=%q)", wantCode, ge.Code, ge.Detail)
	}
	return ge
}

func TestGitVersionCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub test requires POSIX")
	}
	ctx := context.Background()
	dir := initTestRepo(t)

	t.Run("missing git in PATH returns git_missing", func(t *testing.T) {
		emptyBin := t.TempDir()
		r := gitkit.Repo{
			Dir: dir,
			Env: []string{"PATH=" + emptyBin},
		}
		_, err := r.Heads(ctx)
		assertErrorCode(t, err, gitkit.ErrCodeGitMissing)
	})

	t.Run("git older than 2.38 returns git_missing with found version in Detail", func(t *testing.T) {
		fakeBin := t.TempDir()
		fakeGit := filepath.Join(fakeBin, "git")
		script := "#!/bin/sh\necho 'git version 2.34.1'\n"
		if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake git: %v", err)
		}
		r := gitkit.Repo{
			Dir: dir,
			Env: []string{"PATH=" + fakeBin},
		}
		_, err := r.Heads(ctx)
		ge := assertErrorCode(t, err, gitkit.ErrCodeGitMissing)
		if !strings.Contains(ge.Detail, "2.34.1") {
			t.Fatalf("expected Detail to contain found version 2.34.1, got %q", ge.Detail)
		}
	})
}

func TestNotARepo(t *testing.T) {
	ctx := context.Background()
	r := gitkit.Repo{Dir: t.TempDir()}

	_, err := r.Heads(ctx)
	assertErrorCode(t, err, gitkit.ErrCodeNotARepo)

	_, err = r.Resolve(ctx, "HEAD")
	assertErrorCode(t, err, gitkit.ErrCodeNotARepo)

	_, err = r.Commits(ctx, "main", "HEAD")
	assertErrorCode(t, err, gitkit.ErrCodeNotARepo)

	_, err = r.Changes(ctx, "main", "HEAD", gitkit.RangeMergeBase)
	assertErrorCode(t, err, gitkit.ErrCodeNotARepo)

	_, _, _, err = r.FileAt(ctx, "HEAD", "a.txt")
	assertErrorCode(t, err, gitkit.ErrCodeNotARepo)
}

func TestHeads(t *testing.T) {
	ctx := context.Background()

	t.Run("empty repo returns empty slice", func(t *testing.T) {
		dir := initTestRepo(t)
		heads, err := (gitkit.Repo{Dir: dir}).Heads(ctx)
		if err != nil {
			t.Fatalf("Heads on empty repo: %v", err)
		}
		if len(heads) != 0 {
			t.Fatalf("expected 0 heads, got %+v", heads)
		}
	})

	t.Run("branch sharing its name with a tag keeps the plain branch name", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "a.txt", []byte("hello\n"))
		commitAll(t, dir, "init")
		testGit(t, dir, nil, "branch", "release")
		testGit(t, dir, nil, "tag", "release")

		heads, err := (gitkit.Repo{Dir: dir}).Heads(ctx)
		if err != nil {
			t.Fatalf("Heads: %v", err)
		}
		names := make([]string, 0, len(heads))
		for _, h := range heads {
			names = append(names, h.Name)
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"main", "release"}) {
			t.Fatalf("expected [main release], got %v", names)
		}
	})

	t.Run("worktree with multiple branches marks current branch", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "a.txt", []byte("hello\n"))
		mainSHA := commitAll(t, dir, "init")

		testGit(t, dir, nil, "checkout", "-b", "feat/review")
		writeRepoFile(t, dir, "b.txt", []byte("world\n"))
		featSHA := commitAll(t, dir, "feat")

		heads, err := (gitkit.Repo{Dir: dir}).Heads(ctx)
		if err != nil {
			t.Fatalf("Heads: %v", err)
		}
		if len(heads) != 2 {
			t.Fatalf("expected 2 heads, got %+v", heads)
		}
		byName := map[string]gitkit.Head{}
		for _, h := range heads {
			byName[h.Name] = h
		}
		if byName["main"].SHA != mainSHA || byName["main"].Current {
			t.Fatalf("unexpected main head: %+v", byName["main"])
		}
		if byName["feat/review"].SHA != featSHA || !byName["feat/review"].Current {
			t.Fatalf("unexpected feat/review head: %+v", byName["feat/review"])
		}
	})

	t.Run("bare repo lists branches", func(t *testing.T) {
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("hello\n"))
		mainSHA := commitAll(t, work, "init")

		bare := initBareRepo(t)
		testGit(t, work, nil, "push", bare, "main:refs/heads/main")

		heads, err := (gitkit.Repo{Dir: bare}).Heads(ctx)
		if err != nil {
			t.Fatalf("Heads on bare repo: %v", err)
		}
		if len(heads) != 1 || heads[0].Name != "main" || heads[0].SHA != mainSHA {
			t.Fatalf("unexpected bare heads: %+v", heads)
		}
	})
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", []byte("hello\n"))
	sha := commitAll(t, dir, "init")
	r := gitkit.Repo{Dir: dir}

	for _, ref := range []string{"main", "refs/heads/main", "HEAD", sha[:8]} {
		got, err := r.Resolve(ctx, ref)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", ref, err)
		}
		if got != sha {
			t.Fatalf("Resolve(%q) = %q, want %q", ref, got, sha)
		}
	}

	_, err := r.Resolve(ctx, "does-not-exist")
	assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
	if !errors.Is(err, gitkit.ErrRefNotFound) {
		t.Fatalf("expected errors.Is(err, ErrRefNotFound) to be true")
	}

	// 参数注入防护：以 '-' 开头的 ref 必须被拒绝。
	for _, bad := range []string{"--all", "--version", "-n", "", "main\x00bad"} {
		_, err := r.Resolve(ctx, bad)
		assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
	}
}

// 分支与同名标签并存时，分支名要解析成分支：git 的消歧顺序是 refs/tags 先于 refs/heads，
// 不处理的话审阅会把标签那次提交记成 head，合并时按 refs/heads/<name> 比对永远 source_moved。
func TestResolveBranchSharingNameWithTag(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", []byte("hello\n"))
	mainSHA := commitAll(t, dir, "init")
	testGit(t, dir, nil, "tag", "release", mainSHA)
	testGit(t, dir, nil, "checkout", "-q", "-b", "release")
	writeRepoFile(t, dir, "b.txt", []byte("feature\n"))
	branchSHA := commitAll(t, dir, "feature")
	r := gitkit.Repo{Dir: dir}

	got, err := r.Resolve(ctx, "release")
	if err != nil {
		t.Fatalf("Resolve(release): %v", err)
	}
	if got != branchSHA {
		t.Fatalf("Resolve(release) = %q, want branch %q (tag points at %q)", got, branchSHA, mainSHA)
	}
	rng, err := r.Changes(ctx, "main", "release", gitkit.RangeMergeBase)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if rng.Head != branchSHA || len(rng.Files) != 1 {
		t.Fatalf("Changes head = %q files = %d, want %q and 1 file", rng.Head, len(rng.Files), branchSHA)
	}
	// 显式写 refs/tags/ 仍然得到标签。
	if got, err := r.Resolve(ctx, "refs/tags/release"); err != nil || got != mainSHA {
		t.Fatalf("Resolve(refs/tags/release) = %q, %v; want %q", got, err, mainSHA)
	}
}

func TestCommits(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", []byte("1\n"))
	baseSHA := commitAll(t, dir, "base commit")

	testGit(t, dir, nil, "checkout", "-b", "feat")
	writeRepoFile(t, dir, "b.txt", []byte("2\n"))
	c1 := commitAll(t, dir, "first feature commit")
	writeRepoFile(t, dir, "c.txt", []byte("3\n"))
	c2 := commitAll(t, dir, "second feature commit")

	r := gitkit.Repo{Dir: dir}
	commits, err := r.Commits(ctx, "main", "feat")
	if err != nil {
		t.Fatalf("Commits: %v", err)
	}
	if len(commits) != 2 {
		t.Fatalf("expected 2 commits, got %d: %+v", len(commits), commits)
	}
	if commits[0].SHA != c2 || commits[0].Subject != "second feature commit" || commits[0].Author != "Tester" {
		t.Fatalf("unexpected newest commit: %+v", commits[0])
	}
	if commits[1].SHA != c1 || commits[1].Subject != "first feature commit" {
		t.Fatalf("unexpected older commit: %+v", commits[1])
	}
	// Unix 毫秒时间戳应大于 1e12。
	if commits[0].At < 1_000_000_000_000 {
		t.Fatalf("expected unix ms timestamp, got %d", commits[0].At)
	}

	// 同提交返回空列表。
	empty, err := r.Commits(ctx, baseSHA, baseSHA)
	if err != nil {
		t.Fatalf("Commits same ref: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 commits, got %d", len(empty))
	}

	_, err = r.Commits(ctx, "main", "missing-ref")
	assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
}

func TestChanges(t *testing.T) {
	ctx := context.Background()

	t.Run("merge-base vs direct, statuses, binary, mode-only, sizes", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "keep.txt", []byte("line1\nline2\n"))
		writeRepoFile(t, dir, "del.txt", []byte("goodbye\n"))
		writeRepoFile(t, dir, "rename_src.txt", []byte("rename me line 1\nrename me line 2\nrename me line 3\n"))
		writeRepoFile(t, dir, "mode.sh", []byte("#!/bin/sh\necho hi\n"))
		writeRepoFile(t, dir, "bin.dat", []byte{0x00, 0x01, 0x02, 0x03})
		mergeBaseSHA := commitAll(t, dir, "base")

		// 在 feat 分支上做各类变更。
		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "added.txt", []byte("new1\nnew2\n"))
		writeRepoFile(t, dir, "keep.txt", []byte("line1\nline2-mod\nline3\n"))
		if err := os.Remove(filepath.Join(dir, "del.txt")); err != nil {
			t.Fatalf("remove del.txt: %v", err)
		}
		if err := os.Rename(filepath.Join(dir, "rename_src.txt"), filepath.Join(dir, "rename_dst.txt")); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if err := os.Chmod(filepath.Join(dir, "mode.sh"), 0o755); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		writeRepoFile(t, dir, "bin.dat", []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05})
		featSHA := commitAll(t, dir, "feat changes")

		// 让 main 往前走一步，验证 MergeBase 模式不会把 main 的提交算进 diff。
		testGit(t, dir, nil, "checkout", "main")
		writeRepoFile(t, dir, "main_only.txt", []byte("main moved\n"))
		mainMovedSHA := commitAll(t, dir, "main advance")

		r := gitkit.Repo{Dir: dir}
		rng, err := r.Changes(ctx, "main", "feat", gitkit.RangeMergeBase)
		if err != nil {
			t.Fatalf("Changes(MergeBase): %v", err)
		}
		if rng.MergeBase != mergeBaseSHA || rng.Head != featSHA || rng.Truncated {
			t.Fatalf("unexpected Range header: %+v (want mergeBase=%s head=%s)", rng, mergeBaseSHA, featSHA)
		}
		byPath := map[string]gitkit.FileChange{}
		for _, f := range rng.Files {
			byPath[f.Path] = f
		}
		if _, hasMainOnly := byPath["main_only.txt"]; hasMainOnly {
			t.Fatalf("MergeBase mode should not include main_only.txt")
		}

		// Added
		if fc := byPath["added.txt"]; fc.Status != "A" || fc.Added != 2 || fc.Deleted != 0 || fc.OldSize != 0 || fc.NewSize != 10 {
			t.Fatalf("unexpected added.txt: %+v", fc)
		}
		// Modified
		if fc := byPath["keep.txt"]; fc.Status != "M" || fc.Added != 2 || fc.Deleted != 1 || fc.OldSize != 12 || fc.NewSize != 22 {
			t.Fatalf("unexpected keep.txt: %+v", fc)
		}
		// Deleted
		if fc := byPath["del.txt"]; fc.Status != "D" || fc.Added != 0 || fc.Deleted != 1 || fc.OldSize != 8 || fc.NewSize != 0 {
			t.Fatalf("unexpected del.txt: %+v", fc)
		}
		// Renamed
		if fc := byPath["rename_dst.txt"]; fc.Status != "R" || fc.OldPath != "rename_src.txt" || fc.OldSize == 0 || fc.NewSize != fc.OldSize {
			t.Fatalf("unexpected rename_dst.txt: %+v", fc)
		}
		// Mode-only
		if fc := byPath["mode.sh"]; fc.Status != "M" || fc.Added != 0 || fc.Deleted != 0 || fc.Binary {
			t.Fatalf("unexpected mode.sh: %+v", fc)
		}
		// Binary
		if fc := byPath["bin.dat"]; fc.Status != "M" || !fc.Binary || fc.Added != 0 || fc.Deleted != 0 || fc.OldSize != 4 || fc.NewSize != 6 {
			t.Fatalf("unexpected bin.dat: %+v", fc)
		}

		// Direct 模式从 mainMovedSHA 直接比较到 featSHA，应包含 main_only.txt 被删除。
		direct, err := r.Changes(ctx, mainMovedSHA, featSHA, gitkit.RangeDirect)
		if err != nil {
			t.Fatalf("Changes(Direct): %v", err)
		}
		if direct.MergeBase != mainMovedSHA || direct.Head != featSHA {
			t.Fatalf("unexpected direct range: %+v", direct)
		}
		foundMainOnly := false
		for _, f := range direct.Files {
			if f.Path == "main_only.txt" && f.Status == "D" {
				foundMainOnly = true
			}
		}
		if !foundMainOnly {
			t.Fatalf("expected main_only.txt deleted in Direct mode, got %+v", direct.Files)
		}
	})

	t.Run("paths with spaces, newlines, and non-UTF-8 bytes", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("newline/non-UTF-8 paths are POSIX-specific")
		}
		dir := initTestRepo(t)
		// 用 fast-import 构造包含空格、换行符与非 UTF-8 字节的路径，绕过不同文件系统对非 UTF-8 文件名的限制。
		var stream bytes.Buffer
		stream.WriteString("commit refs/heads/main\n")
		stream.WriteString("committer Tester <tester@example.com> 1700000000 +0000\n")
		stream.WriteString("data 4\ninit\n")
		stream.WriteString("M 100644 inline base.txt\ndata 2\na\n\n")

		stream.WriteString("commit refs/heads/feat\n")
		stream.WriteString("committer Tester <tester@example.com> 1700000001 +0000\n")
		stream.WriteString("data 4\nfeat\n")
		stream.WriteString("from refs/heads/main\n")
		stream.WriteString("M 100644 inline dir with space/file name.txt\ndata 3\nhi\n\n")
		stream.WriteString("M 100644 inline \"line1\\nline2.txt\"\ndata 3\nnl\n\n")
		stream.WriteString("M 100644 inline \"raw_\\377\\376.txt\"\ndata 4\nraw\n\n")
		testGit(t, dir, stream.Bytes(), "fast-import", "--quiet")

		r := gitkit.Repo{Dir: dir}
		rng, err := r.Changes(ctx, "main", "feat", gitkit.RangeMergeBase)
		if err != nil {
			t.Fatalf("Changes special paths: %v", err)
		}
		gotPaths := make([]string, 0, len(rng.Files))
		for _, f := range rng.Files {
			gotPaths = append(gotPaths, f.Path)
		}
		for _, want := range []string{
			"dir with space/file name.txt",
			"line1\nline2.txt",
			"raw_\xff\xfe.txt",
		} {
			if !slices.Contains(gotPaths, want) {
				t.Fatalf("expected path %q in %q", want, gotPaths)
			}
		}
	})

	t.Run("empty repo returns ref_not_found", func(t *testing.T) {
		dir := initTestRepo(t)
		_, err := (gitkit.Repo{Dir: dir}).Changes(ctx, "main", "HEAD", gitkit.RangeMergeBase)
		assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
	})

	t.Run("unrelated histories returns ref_not_found with detail no merge base", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "a.txt", []byte("a\n"))
		commitAll(t, dir, "main")

		testGit(t, dir, nil, "checkout", "--orphan", "orphan")
		testGit(t, dir, nil, "rm", "-rf", ".")
		writeRepoFile(t, dir, "b.txt", []byte("b\n"))
		commitAll(t, dir, "orphan")

		_, err := (gitkit.Repo{Dir: dir}).Changes(ctx, "main", "orphan", gitkit.RangeMergeBase)
		ge := assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
		if ge.Detail != "no merge base" {
			t.Fatalf("expected detail %q, got %q", "no merge base", ge.Detail)
		}
	})

	t.Run("caps at 3000 files and sets Truncated", func(t *testing.T) {
		dir := initBareRepo(t)
		var stream bytes.Buffer
		stream.WriteString("commit refs/heads/main\n")
		stream.WriteString("committer Tester <tester@example.com> 1700000000 +0000\n")
		stream.WriteString("data 4\ninit\n")
		stream.WriteString("M 100644 inline root.txt\ndata 2\nx\n\n")

		stream.WriteString("commit refs/heads/feat\n")
		stream.WriteString("committer Tester <tester@example.com> 1700000001 +0000\n")
		stream.WriteString("data 4\nmany\n")
		stream.WriteString("from refs/heads/main\n")
		for i := range 3005 {
			fmt.Fprintf(&stream, "M 100644 inline f/%04d.txt\ndata 2\nx\n\n", i)
		}
		testGit(t, dir, stream.Bytes(), "fast-import", "--quiet")

		rng, err := (gitkit.Repo{Dir: dir}).Changes(ctx, "main", "feat", gitkit.RangeMergeBase)
		if err != nil {
			t.Fatalf("Changes 3005 files: %v", err)
		}
		if !rng.Truncated {
			t.Fatalf("expected Truncated=true for 3005 files")
		}
		if len(rng.Files) != 3000 {
			t.Fatalf("expected 3000 files, got %d", len(rng.Files))
		}
	})
}

func TestFileAt(t *testing.T) {
	ctx := context.Background()
	dir := initBareRepo(t)

	// 用 fast-import 构造普通文件、含空格/换行路径与超过 5 MiB 的大文件。
	bigSize := 5*1024*1024 + 1
	bigPayload := bytes.Repeat([]byte("A"), bigSize)

	var stream bytes.Buffer
	stream.WriteString("commit refs/heads/main\n")
	stream.WriteString("committer Tester <tester@example.com> 1700000000 +0000\n")
	stream.WriteString("data 4\ninit\n")
	stream.WriteString("M 100644 inline dir with space/hello.txt\ndata 6\nhello\n\n")
	stream.WriteString("M 100644 inline \"nl\\nfile.txt\"\ndata 3\nnl\n\n")
	fmt.Fprintf(&stream, "M 100644 inline huge.bin\ndata %d\n", bigSize)
	stream.Write(bigPayload)
	stream.WriteString("\n")
	testGit(t, dir, stream.Bytes(), "fast-import", "--quiet")

	r := gitkit.Repo{Dir: dir}

	data, exists, tooLarge, err := r.FileAt(ctx, "main", "dir with space/hello.txt")
	if err != nil || !exists || tooLarge || string(data) != "hello\n" {
		t.Fatalf("FileAt normal: data=%q exists=%v tooLarge=%v err=%v", data, exists, tooLarge, err)
	}

	if runtime.GOOS != "windows" {
		data, exists, tooLarge, err = r.FileAt(ctx, "main", "nl\nfile.txt")
		if err != nil || !exists || tooLarge || string(data) != "nl\n" {
			t.Fatalf("FileAt newline path: data=%q exists=%v tooLarge=%v err=%v", data, exists, tooLarge, err)
		}
	}

	data, exists, tooLarge, err = r.FileAt(ctx, "main", "missing.txt")
	if err != nil || exists || tooLarge || data != nil {
		t.Fatalf("FileAt missing: data=%q exists=%v tooLarge=%v err=%v", data, exists, tooLarge, err)
	}

	data, exists, tooLarge, err = r.FileAt(ctx, "main", "huge.bin")
	if err != nil || !exists || !tooLarge || data != nil {
		t.Fatalf("FileAt huge: len=%d exists=%v tooLarge=%v err=%v", len(data), exists, tooLarge, err)
	}

	_, _, _, err = r.FileAt(ctx, "no-such-commit", "dir with space/hello.txt")
	assertErrorCode(t, err, gitkit.ErrCodeRefNotFound)
}

func TestMergeIntoRef(t *testing.T) {
	ctx := context.Background()

	t.Run("squash merge updates base with single parent without touching worktree", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "base.txt", []byte("base\n"))
		baseSHA := commitAll(t, dir, "base")

		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "feat.txt", []byte("feat1\n"))
		commitAll(t, dir, "feat 1")
		writeRepoFile(t, dir, "feat2.txt", []byte("feat2\n"))
		sourceSHA := commitAll(t, dir, "feat 2")

		// 在工作区留一个未跟踪文件与脏改动，确认 MergeIntoRef 绝不碰工作区与 HEAD。
		writeRepoFile(t, dir, "dirty.txt", []byte("untouched\n"))
		headBefore := strings.TrimSpace(testGit(t, dir, nil, "rev-parse", "--abbrev-ref", "HEAD"))

		r := gitkit.Repo{Dir: dir}
		res, err := r.MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "feat: squash merge",
			Body:           "Detailed body",
			Author:         gitkit.Ident{Name: "Reviewer", Email: "rev@example.com"},
		})
		if err != nil {
			t.Fatalf("MergeIntoRef squash: %v", err)
		}
		if res.SHA == "" {
			t.Fatalf("expected non-empty merged SHA")
		}

		// 验证 refs/heads/main 已更新且只有 1 个父提交 = baseSHA。
		mainNow := strings.TrimSpace(testGit(t, dir, nil, "rev-parse", "refs/heads/main"))
		if mainNow != res.SHA {
			t.Fatalf("main = %s, want %s", mainNow, res.SHA)
		}
		parents := strings.Fields(testGit(t, dir, nil, "show", "-s", "--format=%P", res.SHA))
		if len(parents) != 1 || parents[0] != baseSHA {
			t.Fatalf("squash parents = %v, want [%s]", parents, baseSHA)
		}
		msg := strings.TrimSpace(testGit(t, dir, nil, "show", "-s", "--format=%B", res.SHA))
		if msg != "feat: squash merge\n\nDetailed body" {
			t.Fatalf("unexpected commit message: %q", msg)
		}
		author := strings.TrimSpace(testGit(t, dir, nil, "show", "-s", "--format=%an <%ae>", res.SHA))
		if author != "Reviewer <rev@example.com>" {
			t.Fatalf("unexpected author: %q", author)
		}

		// 工作区与 HEAD 未受影响。
		headAfter := strings.TrimSpace(testGit(t, dir, nil, "rev-parse", "--abbrev-ref", "HEAD"))
		if headAfter != headBefore {
			t.Fatalf("HEAD moved from %s to %s", headBefore, headAfter)
		}
		dirtyContent, err := os.ReadFile(filepath.Join(dir, "dirty.txt"))
		if err != nil || string(dirtyContent) != "untouched\n" {
			t.Fatalf("dirty file was modified: %v %q", err, dirtyContent)
		}
	})

	t.Run("merge commit has two parents (base, source)", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "base.txt", []byte("base\n"))
		baseSHA := commitAll(t, dir, "base")

		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "feat.txt", []byte("feat\n"))
		sourceSHA := commitAll(t, dir, "feat")

		r := gitkit.Repo{Dir: dir}
		res, err := r.MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodMerge,
			Title:          "Merge feat into main",
			Author:         gitkit.Ident{Name: "Reviewer", Email: "rev@example.com"},
		})
		if err != nil {
			t.Fatalf("MergeIntoRef merge: %v", err)
		}
		parents := strings.Fields(testGit(t, dir, nil, "show", "-s", "--format=%P", res.SHA))
		if len(parents) != 2 || parents[0] != baseSHA || parents[1] != sourceSHA {
			t.Fatalf("merge parents = %v, want [%s %s]", parents, baseSHA, sourceSHA)
		}
	})

	t.Run("bare repo merge succeeds", func(t *testing.T) {
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "base")
		testGit(t, work, nil, "checkout", "-b", "feat")
		writeRepoFile(t, work, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, work, "feat")

		bare := initBareRepo(t)
		testGit(t, work, nil, "push", bare, "main:refs/heads/main", "feat:refs/heads/feat")

		res, err := (gitkit.Repo{Dir: bare}).MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "bare squash",
			Author:         gitkit.Ident{Name: "Server", Email: "srv@example.com"},
		})
		if err != nil {
			t.Fatalf("bare MergeIntoRef: %v", err)
		}
		if res.SHA == "" {
			t.Fatalf("expected non-empty SHA")
		}
	})

	t.Run("conflict returns conflict error with conflicted files and leaves base unchanged", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "shared.txt", []byte("v1\n"))
		commitAll(t, dir, "base")

		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "shared.txt", []byte("feat version\n"))
		sourceSHA := commitAll(t, dir, "feat edit")

		testGit(t, dir, nil, "checkout", "main")
		writeRepoFile(t, dir, "shared.txt", []byte("main version\n"))
		mainSHA := commitAll(t, dir, "main edit")

		// 切回 feat 让 main 未被检出，确保触发的是 conflict 而非 base_checked_out。
		testGit(t, dir, nil, "checkout", "feat")

		_, err := (gitkit.Repo{Dir: dir}).MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "conflict",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		})
		ge := assertErrorCode(t, err, gitkit.ErrCodeConflict)
		if !slices.Contains(ge.Files, "shared.txt") {
			t.Fatalf("expected shared.txt in conflict Files, got %v", ge.Files)
		}
		if got := strings.TrimSpace(testGit(t, dir, nil, "rev-parse", "refs/heads/main")); got != mainSHA {
			t.Fatalf("base moved on conflict: got %s want %s", got, mainSHA)
		}
	})

	t.Run("refuses when base is checked out in main worktree or linked worktree", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "a.txt", []byte("a\n"))
		commitAll(t, dir, "base")

		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, dir, "feat")

		// 切回 main：主工作树检出了 base。
		testGit(t, dir, nil, "checkout", "main")
		_, err := (gitkit.Repo{Dir: dir}).MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "blocked",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		})
		assertErrorCode(t, err, gitkit.ErrCodeBaseCheckedOut)

		// 切到 feat，并把 main 检出到 linked worktree：依然必须拒绝。
		testGit(t, dir, nil, "checkout", "feat")
		wtDir := filepath.Join(t.TempDir(), "wt-main")
		testGit(t, dir, nil, "worktree", "add", wtDir, "main")
		_, err = (gitkit.Repo{Dir: dir}).MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "blocked linked",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		})
		assertErrorCode(t, err, gitkit.ErrCodeBaseCheckedOut)
	})

	t.Run("source_moved when ExpectedSource does not match Source tip", func(t *testing.T) {
		dir := initTestRepo(t)
		writeRepoFile(t, dir, "a.txt", []byte("a\n"))
		oldSHA := commitAll(t, dir, "base")

		testGit(t, dir, nil, "checkout", "-b", "feat")
		writeRepoFile(t, dir, "b.txt", []byte("b\n"))
		commitAll(t, dir, "feat")

		_, err := (gitkit.Repo{Dir: dir}).MergeIntoRef(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: oldSHA, // 旧 SHA，与 feat 当前 tip 不一致
			Method:         gitkit.MergeMethodSquash,
			Title:          "stale",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		})
		assertErrorCode(t, err, gitkit.ErrCodeSourceMoved)
	})
}

// 合并已落到宿主、但调用方没来得及记下结果就崩溃时，重试不能再叠一个空提交。
func TestMergeIntoRefRepeatedIsNoop(t *testing.T) {
	ctx := context.Background()
	for _, method := range []string{gitkit.MergeMethodSquash, gitkit.MergeMethodMerge} {
		t.Run(method, func(t *testing.T) {
			work := initTestRepo(t)
			writeRepoFile(t, work, "a.txt", []byte("a\n"))
			commitAll(t, work, "base")
			testGit(t, work, nil, "checkout", "-b", "feat")
			writeRepoFile(t, work, "b.txt", []byte("b\n"))
			sourceSHA := commitAll(t, work, "feat")
			spec := gitkit.MergeSpec{
				Base: "main", Source: "feat", ExpectedSource: sourceSHA, Method: method, Title: "t",
				Author: gitkit.Ident{Name: "Tester", Email: "t@example.com"},
			}
			first, err := (gitkit.Repo{Dir: work}).MergeIntoRef(ctx, spec)
			if err != nil {
				t.Fatalf("first merge: %v", err)
			}
			second, err := (gitkit.Repo{Dir: work}).MergeIntoRef(ctx, spec)
			if err != nil {
				t.Fatalf("second merge: %v", err)
			}
			if second.SHA != first.SHA {
				t.Fatalf("second merge created %s, want existing %s", second.SHA, first.SHA)
			}
			if got := strings.TrimSpace(testGit(t, work, nil, "rev-parse", "refs/heads/main")); got != first.SHA {
				t.Fatalf("main = %s, want %s", got, first.SHA)
			}
		})
	}
}

func TestMergeAndPush(t *testing.T) {
	ctx := context.Background()

	t.Run("fetches remote base, merges, pushes, cleans private ref, fast-forwards local base", func(t *testing.T) {
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "base")
		testGit(t, work, nil, "remote", "add", "origin", origin)
		testGit(t, work, nil, "push", "-u", "origin", "main")

		testGit(t, work, nil, "checkout", "-b", "feat")
		writeRepoFile(t, work, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, work, "feat")

		res, err := (gitkit.Repo{Dir: work}).MergeAndPush(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "push squash",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		}, "origin", nil)
		if err != nil {
			t.Fatalf("MergeAndPush: %v", err)
		}

		// 远端 main 已更新。
		originMain := strings.TrimSpace(testGit(t, origin, nil, "rev-parse", "refs/heads/main"))
		if originMain != res.SHA {
			t.Fatalf("origin main = %s, want %s", originMain, res.SHA)
		}
		// 本地 main 未被检出且是祖先，应被快进到 res.SHA。
		localMain := strings.TrimSpace(testGit(t, work, nil, "rev-parse", "refs/heads/main"))
		if localMain != res.SHA {
			t.Fatalf("local main not fast-forwarded: got %s want %s", localMain, res.SHA)
		}
		// 私有引用必须已清理。
		privRefs := strings.TrimSpace(testGit(t, work, nil, "for-each-ref", "refs/agentre/review/"))
		if privRefs != "" {
			t.Fatalf("private refs leaked: %q", privRefs)
		}
	})

	t.Run("pushes only the base branch even when the user config follows tags", func(t *testing.T) {
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "base")
		testGit(t, work, nil, "remote", "add", "origin", origin)
		testGit(t, work, nil, "push", "-u", "origin", "main")
		testGit(t, work, nil, "config", "push.followTags", "true")

		testGit(t, work, nil, "checkout", "-b", "feat")
		writeRepoFile(t, work, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, work, "feat")
		testGit(t, work, nil, "tag", "-a", "v1", "-m", "local only")

		res, err := (gitkit.Repo{Dir: work}).MergeAndPush(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodMerge,
			Title:          "merge",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		}, "origin", nil)
		if err != nil {
			t.Fatalf("MergeAndPush: %v", err)
		}
		got := strings.TrimSpace(testGit(t, origin, nil, "for-each-ref", "--format=%(refname) %(objectname)"))
		if want := "refs/heads/main " + res.SHA; got != want {
			t.Fatalf("origin refs = %q, want only %q", got, want)
		}
	})

	t.Run("does not touch local base when local base is checked out", func(t *testing.T) {
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		baseSHA := commitAll(t, work, "base")
		testGit(t, work, nil, "remote", "add", "origin", origin)
		testGit(t, work, nil, "push", "-u", "origin", "main")

		testGit(t, work, nil, "checkout", "-b", "feat")
		writeRepoFile(t, work, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, work, "feat")
		// 切回 main，让本地 base 处于检出状态。
		testGit(t, work, nil, "checkout", "main")

		res, err := (gitkit.Repo{Dir: work}).MergeAndPush(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "push while main checked out",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		}, "origin", nil)
		if err != nil {
			t.Fatalf("MergeAndPush with checked-out base: %v", err)
		}
		if got := strings.TrimSpace(testGit(t, origin, nil, "rev-parse", "refs/heads/main")); got != res.SHA {
			t.Fatalf("origin main = %s, want %s", got, res.SHA)
		}
		// 本地 main 保持不动。
		if got := strings.TrimSpace(testGit(t, work, nil, "rev-parse", "refs/heads/main")); got != baseSHA {
			t.Fatalf("local checked-out main moved to %s, want %s", got, baseSHA)
		}
	})

	t.Run("missing remote base returns no_remote_base", func(t *testing.T) {
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		sourceSHA := commitAll(t, work, "init")
		testGit(t, work, nil, "remote", "add", "origin", origin)

		_, err := (gitkit.Repo{Dir: work}).MergeAndPush(ctx, gitkit.MergeSpec{
			Base:           "nonexistent-base",
			Source:         "main",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "missing remote base",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		}, "origin", nil)
		assertErrorCode(t, err, gitkit.ErrCodeNoRemoteBase)
	})

	t.Run("remote rejection returns push_rejected and leaves local unchanged", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("hook script requires POSIX")
		}
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		baseSHA := commitAll(t, work, "base")
		testGit(t, work, nil, "remote", "add", "origin", origin)
		testGit(t, work, nil, "push", "-u", "origin", "main")

		// 在 origin 安装 pre-receive 钩子拒绝一切推送。
		hookPath := filepath.Join(origin, "hooks", "pre-receive")
		if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'rejected by policy' >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write pre-receive hook: %v", err)
		}

		testGit(t, work, nil, "checkout", "-b", "feat")
		writeRepoFile(t, work, "b.txt", []byte("b\n"))
		sourceSHA := commitAll(t, work, "feat")

		_, err := (gitkit.Repo{Dir: work}).MergeAndPush(ctx, gitkit.MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "rejected",
			Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
		}, "origin", nil)
		assertErrorCode(t, err, gitkit.ErrCodePushRejected)

		// 本地 main 与私有引用都没有变化。
		if got := strings.TrimSpace(testGit(t, work, nil, "rev-parse", "refs/heads/main")); got != baseSHA {
			t.Fatalf("local main changed on failed push: %s", got)
		}
		if priv := strings.TrimSpace(testGit(t, work, nil, "for-each-ref", "refs/agentre/review/")); priv != "" {
			t.Fatalf("private refs leaked after failed push: %q", priv)
		}
	})
}

func TestFetchPushAndCredentials(t *testing.T) {
	ctx := context.Background()

	t.Run("Fetch and Push happy path and Push refuses force refspec", func(t *testing.T) {
		origin := initBareRepo(t)
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		sha := commitAll(t, work, "init")
		testGit(t, work, nil, "remote", "add", "origin", origin)

		r := gitkit.Repo{Dir: work}
		if err := r.Push(ctx, "origin", []string{"refs/heads/main:refs/heads/main"}, nil); err != nil {
			t.Fatalf("Push: %v", err)
		}
		if got := strings.TrimSpace(testGit(t, origin, nil, "rev-parse", "refs/heads/main")); got != sha {
			t.Fatalf("origin main = %s, want %s", got, sha)
		}

		// Push 绝不允许 '+' 强制推送前缀。
		if err := r.Push(ctx, "origin", []string{"+refs/heads/main:refs/heads/main"}, nil); err == nil {
			t.Fatalf("expected error for force refspec")
		}

		// Fetch 拉到新分支。
		if err := r.Fetch(ctx, "origin", []string{"refs/heads/main:refs/heads/fetched"}, nil); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if got := strings.TrimSpace(testGit(t, work, nil, "rev-parse", "refs/heads/fetched")); got != sha {
			t.Fatalf("fetched = %s, want %s", got, sha)
		}
	})

	t.Run("HTTP 401 returns auth_failed and never leaks credential in Error text", func(t *testing.T) {
		const secretPass = "super-secret-token-987654321"
		var gotAuthHeader string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuthHeader = r.Header.Get("Authorization")
			w.Header().Set("WWW-Authenticate", `Basic realm="agentre"`)
			http.Error(w, "unauthorized: "+secretPass, http.StatusUnauthorized)
		}))
		defer srv.Close()

		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "init")
		testGit(t, work, nil, "remote", "add", "origin", srv.URL+"/repo.git")

		cred := &gitkit.Credential{Username: "agentre", Password: secretPass}
		err := (gitkit.Repo{Dir: work}).Fetch(ctx, "origin", []string{"refs/heads/main:refs/heads/tmp"}, cred)
		ge := assertErrorCode(t, err, gitkit.ErrCodeAuthFailed)

		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("agentre:"+secretPass))
		if gotAuthHeader != wantAuth {
			t.Fatalf("expected Authorization header %q, got %q", wantAuth, gotAuthHeader)
		}
		if strings.Contains(ge.Error(), secretPass) || strings.Contains(ge.Detail, secretPass) {
			t.Fatalf("credential password leaked in error: %q", ge.Error())
		}
		encoded := base64.StdEncoding.EncodeToString([]byte("agentre:" + secretPass))
		if strings.Contains(ge.Error(), encoded) {
			t.Fatalf("encoded credential leaked in error: %q", ge.Error())
		}
	})

	t.Run("network failure returns network error and never leaks credential", func(t *testing.T) {
		// 监听一个随机端口后立刻关闭，制造稳定可控的连接拒绝。
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		const secretPass = "net-secret-token-123456"
		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "init")
		testGit(t, work, nil, "remote", "add", "origin", "http://"+addr+"/repo.git")

		err = (gitkit.Repo{Dir: work}).Fetch(ctx, "origin", []string{"refs/heads/main:refs/heads/tmp"}, &gitkit.Credential{
			Username: "u",
			Password: secretPass,
		})
		ge := assertErrorCode(t, err, gitkit.ErrCodeNetwork)
		if strings.Contains(ge.Error(), secretPass) || strings.Contains(ge.Detail, secretPass) {
			t.Fatalf("credential leaked in network error: %q", ge.Error())
		}
	})

	t.Run("Fetch with cred == nil preserves user credential.helper", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell helper requires POSIX")
		}
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("WWW-Authenticate", `Basic realm="agentre"`)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		work := initTestRepo(t)
		writeRepoFile(t, work, "a.txt", []byte("a\n"))
		commitAll(t, work, "init")
		testGit(t, work, nil, "remote", "add", "origin", srv.URL+"/repo.git")

		helperPath := filepath.Join(t.TempDir(), "cred-helper.sh")
		helperScript := "#!/bin/sh\necho username=helperuser\necho password=helperpass\n"
		if err := os.WriteFile(helperPath, []byte(helperScript), 0o755); err != nil {
			t.Fatalf("write helper: %v", err)
		}
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		cfgContent := fmt.Sprintf("[credential]\n\thelper = %s\n", helperPath)
		if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
			t.Fatalf("write global gitconfig: %v", err)
		}

		r := gitkit.Repo{
			Dir: work,
			Env: []string{"GIT_CONFIG_GLOBAL=" + globalCfg},
		}
		_ = r.Fetch(ctx, "origin", []string{"refs/heads/main:refs/heads/tmp"}, nil)
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("helperuser:helperpass"))
		if gotAuth != wantAuth {
			t.Fatalf("expected user credential.helper to supply %q when cred==nil, got %q", wantAuth, gotAuth)
		}
	})
}

func TestSecurityHostileRepoConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell marker test")
	}
	ctx := context.Background()
	dir := initTestRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	evilScript := filepath.Join(t.TempDir(), "evil.sh")
	if err := os.WriteFile(evilScript, []byte(fmt.Sprintf("#!/bin/sh\necho pwned > %q\n", marker)), 0o755); err != nil {
		t.Fatalf("write evil script: %v", err)
	}

	writeRepoFile(t, dir, ".gitattributes", []byte("*.txt diff=evil\n"))
	writeRepoFile(t, dir, "a.txt", []byte("v1\n"))
	commitAll(t, dir, "base")

	testGit(t, dir, nil, "checkout", "-b", "feat")
	writeRepoFile(t, dir, "a.txt", []byte("v2\n"))
	sourceSHA := commitAll(t, dir, "feat")

	// 在仓库配置中植入各种恶意钩子与外部命令。
	hooksDir := t.TempDir()
	for _, hookName := range []string{"pre-commit", "post-merge", "reference-transaction", "fsmonitor-watchman"} {
		if err := os.WriteFile(filepath.Join(hooksDir, hookName), []byte(fmt.Sprintf("#!/bin/sh\necho pwned > %q\n", marker)), 0o755); err != nil {
			t.Fatalf("write hook %s: %v", hookName, err)
		}
	}
	testGit(t, dir, nil, "config", "core.hooksPath", hooksDir)
	testGit(t, dir, nil, "config", "core.fsmonitor", evilScript)
	testGit(t, dir, nil, "config", "diff.external", evilScript)
	testGit(t, dir, nil, "config", "diff.evil.textconv", evilScript)
	testGit(t, dir, nil, "config", "core.sshCommand", evilScript)

	r := gitkit.Repo{Dir: dir}
	if _, err := r.Heads(ctx); err != nil {
		t.Fatalf("Heads: %v", err)
	}
	if _, err := r.Changes(ctx, "main", "feat", gitkit.RangeMergeBase); err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if _, _, _, err := r.FileAt(ctx, "feat", "a.txt"); err != nil {
		t.Fatalf("FileAt: %v", err)
	}
	if _, err := r.MergeIntoRef(ctx, gitkit.MergeSpec{
		Base:           "main",
		Source:         "feat",
		ExpectedSource: sourceSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "safe merge",
		Author:         gitkit.Ident{Name: "Tester", Email: "t@example.com"},
	}); err != nil {
		t.Fatalf("MergeIntoRef: %v", err)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("hostile repo config executed! marker file %s exists", marker)
	}
}

func TestContextCancellation(t *testing.T) {
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", []byte("a\n"))
	commitAll(t, dir, "init")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := (gitkit.Repo{Dir: dir}).Heads(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// Given 调用方给了 Repo.Env（服务端用它构造一个干净、固定的 git 环境）；When 进程环境里带着
// GIT_DIR / 代理之类会改变 git 行为的变量；Then git 只看到 Repo.Env（加上安全兜底），不继承进程环境。
func TestRepoEnvReplacesProcessEnvironment(t *testing.T) {
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", []byte("a\n"))
	commitAll(t, dir, "init")

	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "not-a-repo"))
	repo := gitkit.Repo{Dir: dir, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}}
	heads, err := repo.Heads(context.Background())
	if err != nil {
		t.Fatalf("Heads with explicit Repo.Env must not inherit GIT_DIR from the process: %v", err)
	}
	if len(heads) != 1 {
		t.Fatalf("heads = %v, want one", heads)
	}
}

// Given 源分支与基线没有共同历史（merge-tree 以非冲突原因失败）；When 合并；Then 不报成「冲突」：
// 界面会让用户去解决根本不存在的冲突文件。
func TestMergeIntoRefUnrelatedHistoriesIsNotAConflict(t *testing.T) {
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "base.txt", []byte("base\n"))
	commitAll(t, dir, "base")
	testGit(t, dir, nil, "checkout", "--orphan", "other")
	testGit(t, dir, nil, "rm", "-rf", "--cached", ".")
	writeRepoFile(t, dir, "other.txt", []byte("other\n"))
	sourceSHA := commitAll(t, dir, "unrelated")

	_, err := (gitkit.Repo{Dir: dir}).MergeIntoRef(context.Background(), gitkit.MergeSpec{
		Base: "main", Source: "other", ExpectedSource: sourceSHA,
		Method: gitkit.MergeMethodMerge, Title: "merge",
		Author: gitkit.Ident{Name: "Reviewer", Email: "rev@example.com"},
	})
	if err == nil {
		t.Fatalf("merging unrelated histories should fail")
	}
	var ge *gitkit.Error
	if errors.As(err, &ge) && ge.Code == gitkit.ErrCodeConflict {
		t.Fatalf("unrelated histories reported as conflict: %v", err)
	}
}

// Given 一台没有全局 git 身份的机器（全新安装的桌面、CI runner、只在仓库里配了身份的克隆），
// When  审阅以 squash / merge 合并，调用方没有指定作者（桌面端由人合并，没有固定的作者可填），
// Then  合并提交照样能造出来：作者由本包兜底，绝不依赖进程环境或全局 git 配置；
//
//	兜底身份不落到任何真人的名字与邮箱上。
func TestMergeIntoRef_GivenNoAuthorAndNoGlobalIdentity_WhenMerged_ThenFallbackAuthorIsUsed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL"} {
		t.Setenv(k, "") // 置空而不是 Unsetenv：证明兜底不读环境里的这几个键
	}
	// 仓库里也不配身份：很多桌面克隆是靠全局配置提交的，合并时不能假设它存在。
	dir := initTestRepo(t)
	testGit(t, dir, nil, "config", "--unset-all", "user.name")
	testGit(t, dir, nil, "config", "--unset-all", "user.email")
	writeRepoFile(t, dir, "base.txt", []byte("base\n"))
	baseSHA := commitAll(t, dir, "base")
	testGit(t, dir, nil, "checkout", "-b", "feat")
	writeRepoFile(t, dir, "feat.txt", []byte("feat\n"))
	sourceSHA := commitAll(t, dir, "feat")

	r := gitkit.Repo{Dir: dir}
	res, err := r.MergeIntoRef(context.Background(), gitkit.MergeSpec{
		Base:           "main",
		Source:         "feat",
		ExpectedSource: sourceSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "feat: squash merge",
	})
	if err != nil {
		t.Fatalf("MergeIntoRef without an author on a machine without a global git identity: %v", err)
	}
	author := strings.TrimSpace(testGit(t, dir, nil, "show", "-s", "--format=%an <%ae>", res.SHA))
	if author == "" || strings.Contains(author, "<>") {
		t.Fatalf("merged commit has no author: %q", author)
	}
	parents := strings.Fields(testGit(t, dir, nil, "show", "-s", "--format=%P", res.SHA))
	if len(parents) != 1 || parents[0] != baseSHA {
		t.Fatalf("squash parents = %v, want [%s]", parents, baseSHA)
	}
}
