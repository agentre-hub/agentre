package gitkit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitFixture(t *testing.T, dir string, args ...string) string {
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
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v\nstderr: %s", args, err, errBuf.String())
	}
	return out.String()
}

func TestMergeIntoRefCASRace(t *testing.T) {
	ctx := context.Background()

	t.Run("retries once when Base moves concurrently before update-ref", func(t *testing.T) {
		dir := t.TempDir()
		runGitFixture(t, dir, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, dir, "add", "-A")
		runGitFixture(t, dir, "commit", "-m", "base")

		runGitFixture(t, dir, "checkout", "-b", "feat")
		if err := os.WriteFile(filepath.Join(dir, "feat.txt"), []byte("feat\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, dir, "add", "-A")
		runGitFixture(t, dir, "commit", "-m", "feat")
		sourceSHA := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "HEAD"))

		// 提前构造一个推进 main 的新提交（改不同文件，无冲突）。
		baseOld := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "refs/heads/main"))
		blobSHA := strings.TrimSpace(runGitFixture(t, dir, "hash-object", "-w", filepath.Join(dir, "base.txt")))
		treeIn := "100644 blob " + blobSHA + "\tbase.txt\n100644 blob " + blobSHA + "\tconcurrent.txt\n"
		mkTree := exec.Command("git", "mktree")
		mkTree.Dir = dir
		mkTree.Stdin = strings.NewReader(treeIn)
		treeOut, err := mkTree.Output()
		if err != nil {
			t.Fatalf("mktree: %v", err)
		}
		concurrentBaseSHA := strings.TrimSpace(runGitFixture(t, dir, "commit-tree", strings.TrimSpace(string(treeOut)), "-p", baseOld, "-m", "concurrent main commit"))

		attempts := 0
		beforeUpdateRefHook = func(attempt int) {
			attempts++
			if attempt == 0 {
				// 第一次 update-ref 前推进 main，制造 CAS 失败。
				runGitFixture(t, dir, "update-ref", "refs/heads/main", concurrentBaseSHA, baseOld)
			}
		}
		t.Cleanup(func() { beforeUpdateRefHook = nil })

		res, err := (Repo{Dir: dir}).MergeIntoRef(ctx, MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         MergeMethodSquash,
			Title:          "retry merge",
			Author:         Ident{Name: "Tester", Email: "t@example.com"},
		})
		if err != nil {
			t.Fatalf("expected retry to succeed, got: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("expected 2 attempts (initial + 1 retry), got %d", attempts)
		}
		// 最终提交的父提交必须是并发推进后的 concurrentBaseSHA。
		parents := strings.Fields(runGitFixture(t, dir, "show", "-s", "--format=%P", res.SHA))
		if len(parents) != 1 || parents[0] != concurrentBaseSHA {
			t.Fatalf("parents = %v, want [%s]", parents, concurrentBaseSHA)
		}
	})

	t.Run("returns source_moved when Source moves right before update-ref", func(t *testing.T) {
		dir := t.TempDir()
		runGitFixture(t, dir, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, dir, "add", "-A")
		runGitFixture(t, dir, "commit", "-m", "base")
		baseSHA := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "refs/heads/main"))

		runGitFixture(t, dir, "checkout", "-b", "feat")
		if err := os.WriteFile(filepath.Join(dir, "feat.txt"), []byte("feat\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, dir, "add", "-A")
		runGitFixture(t, dir, "commit", "-m", "feat")
		sourceSHA := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "HEAD"))

		treeSHA := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "feat^{tree}"))
		movedSourceSHA := strings.TrimSpace(runGitFixture(t, dir, "commit-tree", treeSHA, "-p", sourceSHA, "-m", "late push"))

		beforeUpdateRefHook = func(attempt int) {
			if attempt == 0 {
				runGitFixture(t, dir, "update-ref", "refs/heads/feat", movedSourceSHA, sourceSHA)
			}
		}
		t.Cleanup(func() { beforeUpdateRefHook = nil })

		_, err := (Repo{Dir: dir}).MergeIntoRef(ctx, MergeSpec{
			Base:           "main",
			Source:         "feat",
			ExpectedSource: sourceSHA,
			Method:         MergeMethodSquash,
			Title:          "should fail",
			Author:         Ident{Name: "Tester", Email: "t@example.com"},
		})
		var ge *Error
		if !errors.As(err, &ge) || ge.Code != ErrCodeSourceMoved {
			t.Fatalf("expected source_moved, got %v", err)
		}
		if got := strings.TrimSpace(runGitFixture(t, dir, "rev-parse", "refs/heads/main")); got != baseSHA {
			t.Fatalf("base moved despite source_moved: %s != %s", got, baseSHA)
		}
	})
}
