package workspacefs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/gitkit"
)

func reviewTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // 测试只跑固定的 git 子命令
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Repo Owner",
		"GIT_AUTHOR_EMAIL=owner@example.com",
		"GIT_COMMITTER_NAME=Repo Owner",
		"GIT_COMMITTER_EMAIL=owner@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
	return strings.TrimSpace(string(out))
}

func reviewTestInitRepo(t *testing.T, withOrigin bool) (repoDir, bareDir string) {
	t.Helper()
	repoDir = t.TempDir()
	reviewTestGit(t, repoDir, "init", "-b", "main")
	reviewTestGit(t, repoDir, "config", "user.name", "Repo Owner")
	reviewTestGit(t, repoDir, "config", "user.email", "owner@example.com")

	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(repoDir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "sub", "app.go"), []byte("package sub\n"), 0o644))
	reviewTestGit(t, repoDir, "add", ".")
	reviewTestGit(t, repoDir, "commit", "-m", "init")

	if withOrigin {
		bareDir = t.TempDir()
		reviewTestGit(t, bareDir, "init", "--bare", "-b", "main")
		reviewTestGit(t, repoDir, "remote", "add", "origin", bareDir)
		reviewTestGit(t, repoDir, "push", "-u", "origin", "main")
		reviewTestGit(t, repoDir, "remote", "set-head", "origin", "main")
	}
	return repoDir, bareDir
}

func TestGitHeads_GivenRepoWithAndWithoutOrigin_ThenReportsHeadsDefaultBaseAndOrigin(t *testing.T) {
	ctx := context.Background()

	t.Run("origin has default base", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, true)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/review")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("1\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "a.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "feat commit")

		res, err := GitHeads(ctx, repoDir)
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.Equal(t, "main", res.DefaultBase)
		assert.True(t, res.OriginHasDefaultBase)
		assert.Contains(t, res.OriginHeads, "main")
		assert.Len(t, res.Heads, 2)

		var current string
		for _, h := range res.Heads {
			if h.Current {
				current = h.Name
			}
			assert.Len(t, h.SHA, 40)
		}
		assert.Equal(t, "feat/review", current)
	})

	t.Run("origin missing", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		res, err := GitHeads(ctx, repoDir)
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.Equal(t, "main", res.DefaultBase)
		assert.False(t, res.OriginHasDefaultBase)
		assert.Empty(t, res.OriginHeads)
	})

	t.Run("origin exists without default base", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		bareDir := t.TempDir()
		reviewTestGit(t, bareDir, "init", "--bare", "-b", "other")
		reviewTestGit(t, repoDir, "remote", "add", "origin", bareDir)
		reviewTestGit(t, repoDir, "checkout", "-b", "other")
		reviewTestGit(t, repoDir, "push", "origin", "other")
		reviewTestGit(t, repoDir, "checkout", "main")

		res, err := GitHeads(ctx, repoDir)
		require.NoError(t, err)
		assert.Equal(t, "main", res.DefaultBase)
		assert.False(t, res.OriginHasDefaultBase)
		assert.Equal(t, []string{"other"}, res.OriginHeads)
	})

	t.Run("sub-directory root", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, true)
		res, err := GitHeads(ctx, filepath.Join(repoDir, "sub"))
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.Equal(t, "main", res.DefaultBase)
		assert.True(t, res.OriginHasDefaultBase)
	})

	t.Run("non-git directory returns not_a_repo in response", func(t *testing.T) {
		res, err := GitHeads(ctx, t.TempDir())
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeNotARepo, res.ErrorCode)
	})

	t.Run("missing or malformed root returns sentinel error", func(t *testing.T) {
		_, err := GitHeads(ctx, "")
		assert.ErrorIs(t, err, ErrNoCwd)

		_, err = GitHeads(ctx, "relative/path")
		assert.ErrorIs(t, err, ErrPathRefused)

		_, err = GitHeads(ctx, filepath.Join(t.TempDir(), "does-not-exist"))
		assert.ErrorIs(t, err, ErrNotFound)
	})
}

func TestGitRange_GivenBranchesAndSHAs_ThenComputesMergeBaseAndDirectRanges(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := reviewTestInitRepo(t, false)
	baseSHA0 := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

	reviewTestGit(t, repoDir, "checkout", "-b", "feat/x")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "feat.txt"), []byte("line1\nline2\n"), 0o644))
	reviewTestGit(t, repoDir, "add", "feat.txt")
	reviewTestGit(t, repoDir, "commit", "-m", "add feat")
	headSHA1 := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "feat.txt"), []byte("line1\nline2\nline3\n"), 0o644))
	reviewTestGit(t, repoDir, "add", "feat.txt")
	reviewTestGit(t, repoDir, "commit", "-m", "expand feat")
	headSHA2 := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

	// Advance main so merge-base != base tip.
	reviewTestGit(t, repoDir, "checkout", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "main.txt"), []byte("main\n"), 0o644))
	reviewTestGit(t, repoDir, "add", "main.txt")
	reviewTestGit(t, repoDir, "commit", "-m", "advance main")
	mainTip := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

	t.Run("merge-base mode from sub-directory root", func(t *testing.T) {
		res, err := GitRange(ctx, filepath.Join(repoDir, "sub"), "main", "feat/x", false)
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.Equal(t, baseSHA0, res.MergeBase)
		assert.Equal(t, headSHA2, res.Head)
		assert.Equal(t, mainTip, res.BaseSHA)
		require.Len(t, res.Files, 1)
		assert.Equal(t, "feat.txt", res.Files[0].Path)
		assert.Equal(t, "A", res.Files[0].Status)
		assert.Equal(t, 3, res.Files[0].Added)
		require.Len(t, res.Commits, 2)
		assert.Equal(t, "expand feat", res.Commits[0].Subject)
		assert.Equal(t, "add feat", res.Commits[1].Subject)
	})

	t.Run("direct mode between two SHAs", func(t *testing.T) {
		res, err := GitRange(ctx, repoDir, headSHA1, headSHA2, true)
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.Equal(t, headSHA1, res.MergeBase)
		assert.Equal(t, headSHA2, res.Head)
		assert.Equal(t, headSHA1, res.BaseSHA)
		require.Len(t, res.Files, 1)
		assert.Equal(t, "M", res.Files[0].Status)
		assert.Equal(t, 1, res.Files[0].Added)
		require.Len(t, res.Commits, 1)
		assert.Equal(t, headSHA2, res.Commits[0].SHA)
	})

	t.Run("untrusted ref or missing ref returns ref_not_found in response", func(t *testing.T) {
		res, err := GitRange(ctx, repoDir, "--all", "feat/x", false)
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeRefNotFound, res.ErrorCode)

		res, err = GitRange(ctx, repoDir, "main", "no-such-branch", false)
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeRefNotFound, res.ErrorCode)
	})

	t.Run("more than 1000 commits returns newest 1000 and sets truncated", func(t *testing.T) {
		bigRepo, _ := reviewTestInitRepo(t, false)
		baseSHA := reviewTestGit(t, bigRepo, "rev-parse", "HEAD")

		// 用 git fast-import 批量构造 1005 个线性提交，避免启动上千次 git commit 进程。
		var stream bytes.Buffer
		for i := 1; i <= 1005; i++ {
			msg := fmt.Sprintf("commit %d\n", i)
			fmt.Fprintf(&stream, "commit refs/heads/feat/many\n")
			fmt.Fprintf(&stream, "mark :%d\n", i)
			fmt.Fprintf(&stream, "committer Repo Owner <owner@example.com> %d +0000\n", 1700000000+i)
			fmt.Fprintf(&stream, "data %d\n%s\n", len(msg), msg)
			if i == 1 {
				fmt.Fprintf(&stream, "from %s\n", baseSHA)
			}
			body := fmt.Sprintf("v%d\n", i)
			fmt.Fprintf(&stream, "M 100644 inline counter.txt\ndata %d\n%s\n", len(body), body)
		}
		cmd := exec.Command("git", "fast-import", "--quiet")
		cmd.Dir = bigRepo
		cmd.Stdin = &stream
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "fast-import failed: %s", string(out))

		res, err := GitRange(ctx, bigRepo, "main", "feat/many", false)
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.True(t, res.Truncated)
		require.Len(t, res.Commits, 1000)
		assert.Equal(t, "commit 1005", res.Commits[0].Subject)
		assert.Equal(t, "commit 6", res.Commits[999].Subject)
	})
}

func TestGitFileAt_GivenCommitAndPath_ThenReadsBlobAndEnforcesBounds(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := reviewTestInitRepo(t, false)
	large := bytes.Repeat([]byte("a"), 5*1024*1024+16)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "big.bin"), large, 0o644))
	reviewTestGit(t, repoDir, "add", "big.bin")
	reviewTestGit(t, repoDir, "commit", "-m", "add big")
	sha := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

	res, err := GitFileAt(ctx, filepath.Join(repoDir, "sub"), sha, "sub/app.go")
	require.NoError(t, err)
	assert.Empty(t, res.ErrorCode)
	assert.True(t, res.Exists)
	assert.False(t, res.TooLarge)
	assert.Equal(t, []byte("package sub\n"), res.Content)

	missing, err := GitFileAt(ctx, repoDir, sha, "nope.txt")
	require.NoError(t, err)
	assert.Empty(t, missing.ErrorCode)
	assert.False(t, missing.Exists)

	tooBig, err := GitFileAt(ctx, repoDir, sha, "big.bin")
	require.NoError(t, err)
	assert.True(t, tooBig.Exists)
	assert.True(t, tooBig.TooLarge)
	assert.Empty(t, tooBig.Content)

	_, err = GitFileAt(ctx, repoDir, sha, "../escape")
	assert.ErrorIs(t, err, ErrPathRefused)
}

func TestGitMerge_GivenOriginAndLocalScenarios_ThenDecidesLandingTargetAndReportsErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("origin has base -> merges and pushes to origin without touching worktree", func(t *testing.T) {
		repoDir, bareDir := reviewTestInitRepo(t, true)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/ok")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "new.txt"), []byte("ok\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "new.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "add new")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

		res, err := GitMerge(ctx, GitMergeRequest{
			Root:           filepath.Join(repoDir, "sub"),
			Base:           "main",
			Source:         "feat/ok",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge feat/ok",
			Body:           "body text",
		})
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.True(t, res.Pushed)
		assert.Len(t, res.MergedSHA, 40)
		assert.Equal(t, res.MergedSHA, reviewTestGit(t, bareDir, "rev-parse", "refs/heads/main"))
		assert.Equal(t, "feat/ok", reviewTestGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	})

	t.Run("origin missing -> falls back to local MergeIntoRef", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/local")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "local.txt"), []byte("local\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "local.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "local commit")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

		res, err := GitMerge(ctx, GitMergeRequest{
			Root:           repoDir,
			Base:           "main",
			Source:         "feat/local",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodMerge,
			Title:          "Merge local",
		})
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.False(t, res.Pushed)
		assert.Equal(t, res.MergedSHA, reviewTestGit(t, repoDir, "rev-parse", "refs/heads/main"))
	})

	t.Run("origin exists without base -> falls back to local MergeIntoRef", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		bareDir := t.TempDir()
		reviewTestGit(t, bareDir, "init", "--bare", "-b", "other")
		reviewTestGit(t, repoDir, "remote", "add", "origin", bareDir)

		reviewTestGit(t, repoDir, "checkout", "-b", "feat/nobase")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "nb.txt"), []byte("nb\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "nb.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "nb commit")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

		res, err := GitMerge(ctx, GitMergeRequest{
			Root:           repoDir,
			Base:           "main",
			Source:         "feat/nobase",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge nb",
		})
		require.NoError(t, err)
		assert.Empty(t, res.ErrorCode)
		assert.False(t, res.Pushed)
		assert.Equal(t, res.MergedSHA, reviewTestGit(t, repoDir, "rev-parse", "refs/heads/main"))
	})

	t.Run("base checked out -> base_checked_out in response", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/co")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "co.txt"), []byte("co\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "co.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "co commit")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")
		reviewTestGit(t, repoDir, "checkout", "main")

		res, err := GitMerge(ctx, GitMergeRequest{
			Root:           repoDir,
			Base:           "main",
			Source:         "feat/co",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge co",
		})
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeBaseCheckedOut, res.ErrorCode)
	})

	t.Run("conflict -> conflict and files in response", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/conflict")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("from feat\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "README.md")
		reviewTestGit(t, repoDir, "commit", "-m", "feat edit")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

		reviewTestGit(t, repoDir, "checkout", "main")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("from main\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "README.md")
		reviewTestGit(t, repoDir, "commit", "-m", "main edit")
		// Checkout feat so base isn't checked out.
		reviewTestGit(t, repoDir, "checkout", "feat/conflict")

		res, err := GitMerge(ctx, GitMergeRequest{
			Root:           repoDir,
			Base:           "main",
			Source:         "feat/conflict",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge conflict",
		})
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeConflict, res.ErrorCode)
		assert.Contains(t, res.Files, "README.md")
	})

	t.Run("deadline exceeded in origin network step returns error_code network, not RPC error", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		reviewTestGit(t, repoDir, "checkout", "-b", "feat/timeout")
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "t.txt"), []byte("t\n"), 0o644))
		reviewTestGit(t, repoDir, "add", "t.txt")
		reviewTestGit(t, repoDir, "commit", "-m", "timeout commit")
		srcSHA := reviewTestGit(t, repoDir, "rev-parse", "HEAD")

		done := make(chan struct{})
		tctx := &deadlineOnDemand{Context: ctx, done: make(chan struct{})}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tctx.expire()
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(done)
			srv.Close()
		}()
		reviewTestGit(t, repoDir, "remote", "add", "origin", srv.URL+"/repo.git")

		res, err := GitMerge(tctx, GitMergeRequest{
			Root:           repoDir,
			Base:           "main",
			Source:         "feat/timeout",
			ExpectedSource: srcSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge timeout",
		})
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeNetwork, res.ErrorCode)
	})
}

func TestGitSyncRemote_GivenURLHelperAndToken_ThenConfiguresSafelyAndDetectsConflicts(t *testing.T) {
	ctx := context.Background()
	helperWithSpace := "/Users/alice/Application Support/Agentre Dev/bin/agrctl"

	t.Run("adds remote and quotes helper with spaces, idempotent on repeat and repairs half-written state", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		targetURL := "https://app.agentrehub.com/git/proj123.git"
		helperKey := "credential.https://app.agentrehub.com.helper"
		wantHelper := "!'" + helperWithSpace + "' git-credential"
		wantLines := []string{"", wantHelper}

		res, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       filepath.Join(repoDir, "sub"),
			RemoteName: "agentre",
			URL:        targetURL,
		}, helperWithSpace)
		require.NoError(t, err)
		assert.False(t, res.Conflict)
		assert.Empty(t, res.ErrorCode)

		assert.Equal(t, targetURL, reviewTestGit(t, repoDir, "config", "--local", "--get", "remote.agentre.url"))
		rawHelpers, err := exec.Command("git", "-C", repoDir, "config", "--local", "--get-all", helperKey).CombinedOutput() //nolint:gosec // 测试只跑固定的 git 子命令
		require.NoError(t, err, string(rawHelpers))
		assert.Equal(t, wantLines, strings.Split(strings.TrimSuffix(string(rawHelpers), "\n"), "\n"))
		assert.Equal(t, "true", reviewTestGit(t, repoDir, "config", "--local", "--get", "credential.https://app.agentrehub.com.useHttpPath"))

		// Repeat with same URL is idempotent and keeps exact two entries ("" then ours).
		res2, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        targetURL,
		}, helperWithSpace)
		require.NoError(t, err)
		assert.False(t, res2.Conflict)
		rawHelpers2, err := exec.Command("git", "-C", repoDir, "config", "--local", "--get-all", helperKey).CombinedOutput() //nolint:gosec // G204: 测试只跑固定 git config 子命令
		require.NoError(t, err, string(rawHelpers2))
		assert.Equal(t, wantLines, strings.Split(strings.TrimSuffix(string(rawHelpers2), "\n"), "\n"))

		// Repair half-written / stale single-value state (e.g. only ours, only "", or reversed).
		for _, broken := range [][]string{
			{wantHelper},
			{""},
			{wantHelper, ""},
			{"", "osxkeychain", wantHelper},
		} {
			_, _ = exec.Command("git", "-C", repoDir, "config", "--local", "--unset-all", helperKey).CombinedOutput() //nolint:gosec // G204: 测试只跑固定 git config 子命令
			for _, v := range broken {
				reviewTestGit(t, repoDir, "config", "--local", "--add", helperKey, v)
			}
			resRepair, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
				Root:       repoDir,
				RemoteName: "agentre",
				URL:        targetURL,
			}, helperWithSpace)
			require.NoError(t, err)
			assert.False(t, resRepair.Conflict)
			repaired, err := exec.Command("git", "-C", repoDir, "config", "--local", "--get-all", helperKey).CombinedOutput() //nolint:gosec // G204: 测试只跑固定 git config 子命令
			require.NoError(t, err, string(repaired))
			assert.Equal(t, wantLines, strings.Split(strings.TrimSuffix(string(repaired), "\n"), "\n"), "repair from %v", broken)
		}
	})

	t.Run("real git isolates global credential helper for this host while keeping it for other hosts", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		tmp := t.TempDir()
		globalLog := filepath.Join(tmp, "global.log")
		localLog := filepath.Join(tmp, "local.log")

		globalHelper := filepath.Join(tmp, "fake-global-helper.sh")
		globalScript := fmt.Sprintf(`#!/bin/sh
action="$1"
host=""
while IFS= read -r line; do
  case "$line" in
    host=*) host="${line#host=}" ;;
  esac
done
printf '%%s %%s\n' "$action" "$host" >> %q
if [ "$action" = "get" ]; then
  printf 'username=globaluser\npassword=globalpass\n'
fi
`, globalLog)
		require.NoError(t, os.WriteFile(globalHelper, []byte(globalScript), 0o755))

		localHelper := filepath.Join(tmp, "fake-agrctl.sh")
		localScript := fmt.Sprintf(`#!/bin/sh
# 忽略第一个参数 "git-credential"
shift
action="$1"
host=""
while IFS= read -r line; do
  case "$line" in
    host=*) host="${line#host=}" ;;
  esac
done
printf '%%s %%s\n' "$action" "$host" >> %q
if [ "$action" = "get" ]; then
  printf 'username=agentre\npassword=fresh-token\n'
fi
`, localLog)
		require.NoError(t, os.WriteFile(localHelper, []byte(localScript), 0o755))

		globalCfg := filepath.Join(tmp, "gitconfig")
		require.NoError(t, os.WriteFile(globalCfg, []byte(fmt.Sprintf("[credential]\n\thelper = !'%s'\n", globalHelper)), 0o644))

		res, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        "https://app.agentrehub.com/git/proj123.git",
		}, localHelper)
		require.NoError(t, err)
		assert.False(t, res.Conflict)

		runCred := func(subcmd, stdin string) string {
			cmd := exec.Command("git", "credential", subcmd) //nolint:gosec // G204: 测试只跑固定 git credential 子命令
			cmd.Dir = repoDir
			cmd.Env = append(os.Environ(),
				"GIT_CONFIG_GLOBAL="+globalCfg,
				"GIT_CONFIG_NOSYSTEM=1",
				"GIT_TERMINAL_PROMPT=0",
			)
			cmd.Stdin = strings.NewReader(stdin)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "git credential %s failed: %s", subcmd, string(out))
			return string(out)
		}

		// 托管域名：只能走本地 helper，全局 helper 不能被 get 也不能收到 store。
		hostedReq := "protocol=https\nhost=app.agentrehub.com\npath=git/proj123.git\n\n"
		fillHosted := runCred("fill", hostedReq)
		assert.Contains(t, fillHosted, "username=agentre\n")
		assert.Contains(t, fillHosted, "password=fresh-token\n")
		runCred("approve", fillHosted+"\n")

		// 其他域名：全局 helper 仍然正常生效（get + store）。
		otherReq := "protocol=https\nhost=other.example.com\npath=org/repo.git\n\n"
		fillOther := runCred("fill", otherReq)
		assert.Contains(t, fillOther, "username=globaluser\n")
		assert.Contains(t, fillOther, "password=globalpass\n")
		runCred("approve", fillOther+"\n")

		globalBytes, err := os.ReadFile(globalLog) //nolint:gosec // 测试临时目录里的路径
		require.NoError(t, err)
		globalText := string(globalBytes)
		assert.NotContains(t, globalText, "app.agentrehub.com", "global helper must never be invoked for hosted origin")
		assert.Contains(t, globalText, "get other.example.com")
		assert.Contains(t, globalText, "store other.example.com")

		localBytes, err := os.ReadFile(localLog) //nolint:gosec // 测试临时目录里的路径
		require.NoError(t, err)
		assert.Contains(t, string(localBytes), "get app.agentrehub.com")
	})

	t.Run("remote conflict compares configured remote.<name>.url, ignoring url.insteadOf", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		targetURL := "https://app.agentrehub.com/git/proj123.git"
		reviewTestGit(t, repoDir, "remote", "add", "agentre", targetURL)
		// 配置 url.insteadOf，使 git remote get-url 返回被改写后的镜像地址。
		reviewTestGit(t, repoDir, "config", "--local", "url.https://mirror.example.com/.insteadOf", "https://app.agentrehub.com/")
		assert.Equal(t, "https://mirror.example.com/git/proj123.git", reviewTestGit(t, repoDir, "remote", "get-url", "agentre"))

		res, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        targetURL,
		}, helperWithSpace)
		require.NoError(t, err)
		assert.False(t, res.Conflict, "configured remote.agentre.url matches targetURL despite url.insteadOf")
		assert.Empty(t, res.ErrorCode)
	})

	t.Run("remote name conflict changes nothing", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		reviewTestGit(t, repoDir, "remote", "add", "agentre", "https://other.example.com/repo.git")

		res, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        "https://app.agentrehub.com/git/proj123.git",
		}, helperWithSpace)
		require.NoError(t, err)
		assert.True(t, res.Conflict)
		assert.Equal(t, "https://other.example.com/repo.git", reviewTestGit(t, repoDir, "remote", "get-url", "agentre"))

		cmd := exec.Command("git", "config", "--local", "--get", "credential.https://app.agentrehub.com.helper")
		cmd.Dir = repoDir
		assert.Error(t, cmd.Run(), "credential helper must not be written on conflict")
	})

	t.Run("rejects non-http(s) URL and URL with userinfo", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		for _, bad := range []string{
			"ssh://git@example.com/repo.git",
			"file:///tmp/repo.git",
			"https://user:secret@app.agentrehub.com/git/proj.git",
			"http://user@app.agentrehub.com/git/proj.git",
		} {
			_, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
				Root:       repoDir,
				RemoteName: "agentre",
				URL:        bad,
			}, helperWithSpace)
			assert.True(t, errors.Is(err, ErrInvalidInput), "url %q should be rejected", bad)
		}
	})

	t.Run("push with token never leaks token into config or error detail", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		secretToken := "agt_super_secret_token_987654321"
		var sawAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawAuth = r.Header.Get("Authorization")
			// Echo back an error that includes the token to verify scrubbing.
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("denied for " + secretToken))
		}))
		defer srv.Close()

		res, err := GitSyncRemote(ctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        srv.URL + "/git/proj.git",
			PushBranch: "main",
			GitToken:   secretToken,
		}, helperWithSpace)
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeAuthFailed, res.ErrorCode)
		assert.NotContains(t, res.Detail, secretToken)

		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("agentre:"+secretToken))
		assert.Equal(t, wantAuth, sawAuth)

		cfgBytes, readErr := os.ReadFile(filepath.Join(repoDir, ".git", "config")) //nolint:gosec // 测试临时目录里的路径
		require.NoError(t, readErr)
		assert.NotContains(t, string(cfgBytes), secretToken)
	})

	t.Run("deadline exceeded in push returns error_code network, not RPC error", func(t *testing.T) {
		repoDir, _ := reviewTestInitRepo(t, false)
		done := make(chan struct{})
		tctx := &deadlineOnDemand{Context: ctx, done: make(chan struct{})}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tctx.expire()
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(done)
			srv.Close()
		}()

		res, err := GitSyncRemote(tctx, GitSyncRemoteRequest{
			Root:       repoDir,
			RemoteName: "agentre",
			URL:        srv.URL + "/git/proj.git",
			PushBranch: "main",
			GitToken:   "agt_secret_timeout_token",
		}, helperWithSpace)
		require.NoError(t, err)
		assert.Equal(t, gitkit.ErrCodeNetwork, res.ErrorCode)
		assert.NotContains(t, res.Detail, "agt_secret_timeout_token")
	})
}

// deadlineOnDemand 是由测试决定何时到期的 ctx:expire 之后与真实到期一样,Done 关闭、
// Err 为 context.DeadlineExceeded。用例在「请求到了服务端」时让它到期,而不是按墙上时钟:
// 否则机器一忙,前面那几条本地 git 命令就会先把时限耗光,测到的不再是网络这一步超时。
type deadlineOnDemand struct {
	context.Context
	once sync.Once
	done chan struct{}
}

func (c *deadlineOnDemand) expire()               { c.once.Do(func() { close(c.done) }) }
func (c *deadlineOnDemand) Done() <-chan struct{} { return c.done }
func (c *deadlineOnDemand) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestInspectGitRemote(t *testing.T) {
	ctx := context.Background()

	// 1. 非 git 目录
	plainDir := t.TempDir()
	u, exists, isRepo := InspectGitRemote(ctx, plainDir, "agentre")
	assert.False(t, isRepo)
	assert.False(t, exists)
	assert.Empty(t, u)

	// 2. git 仓库但尚未配置 remote
	repoDir, _ := reviewTestInitRepo(t, false)
	u, exists, isRepo = InspectGitRemote(ctx, repoDir, "agentre")
	assert.True(t, isRepo)
	assert.False(t, exists)
	assert.Empty(t, u)

	// 3. 已配置 remote
	reviewTestGit(t, repoDir, "remote", "add", "agentre", "https://app.agentrehub.com/git/p1.git")
	u, exists, isRepo = InspectGitRemote(ctx, repoDir, "agentre")
	assert.True(t, isRepo)
	assert.True(t, exists)
	assert.Equal(t, "https://app.agentrehub.com/git/p1.git", u)
}
