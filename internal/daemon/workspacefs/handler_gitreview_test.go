package workspacefs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func testHandlerGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // 测试只跑固定的 git 子命令
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Handler Test",
		"GIT_AUTHOR_EMAIL=handler@example.com",
		"GIT_COMMITTER_NAME=Handler Test",
		"GIT_COMMITTER_EMAIL=handler@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
	return strings.TrimSpace(string(out))
}

func TestHandlers_GitReviewMethods_EndToEndAndErrorMapping(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	testHandlerGit(t, repoDir, "init", "-b", "main")
	testHandlerGit(t, repoDir, "config", "user.name", "Handler Test")
	testHandlerGit(t, repoDir, "config", "user.email", "handler@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v1\n"), 0o644))
	testHandlerGit(t, repoDir, "add", "a.txt")
	testHandlerGit(t, repoDir, "commit", "-m", "initial")

	testHandlerGit(t, repoDir, "checkout", "-b", "feat/h")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "b.txt"), []byte("hello\n"), 0o644))
	testHandlerGit(t, repoDir, "add", "b.txt")
	testHandlerGit(t, repoDir, "commit", "-m", "add b")
	headSHA := testHandlerGit(t, repoDir, "rev-parse", "HEAD")

	h := NewHandlers(Options{AgrctlPath: "/opt/Agentre Dev/bin/agrctl"})

	headsResp, err := h.GitHeads(ctx, &agentrewire.WorkspaceFsGitHeadsRequest{Root: repoDir})
	require.NoError(t, err)
	assert.Equal(t, "main", headsResp.GetDefaultBase())
	assert.Len(t, headsResp.GetHeads(), 2)

	rangeResp, err := h.GitRange(ctx, &agentrewire.WorkspaceFsGitRangeRequest{
		Root: repoDir, Base: "main", Head: "feat/h", Direct: false,
	})
	require.NoError(t, err)
	assert.Equal(t, headSHA, rangeResp.GetHead())
	require.Len(t, rangeResp.GetFiles(), 1)
	assert.Equal(t, "b.txt", rangeResp.GetFiles()[0].GetPath())
	require.Len(t, rangeResp.GetCommits(), 1)
	assert.Equal(t, "add b", rangeResp.GetCommits()[0].GetSubject())

	fileResp, err := h.GitFileAt(ctx, &agentrewire.WorkspaceFsGitFileAtRequest{
		Root: repoDir, Commit: headSHA, Path: "b.txt",
	})
	require.NoError(t, err)
	assert.True(t, fileResp.GetExists())
	assert.Equal(t, []byte("hello\n"), fileResp.GetContent())

	mergeResp, err := h.GitMerge(ctx, &agentrewire.WorkspaceFsGitMergeRequest{
		Root: repoDir, Base: "main", Source: "feat/h", ExpectedSource: headSHA,
		Method: gitkit.MergeMethodSquash, Title: "Merge feat/h",
	})
	require.NoError(t, err)
	assert.Empty(t, mergeResp.GetErrorCode())
	assert.False(t, mergeResp.GetPushed())
	assert.Len(t, mergeResp.GetMergedSha(), 40)

	syncResp, err := h.GitSyncRemote(ctx, &agentrewire.WorkspaceFsGitSyncRemoteRequest{
		Root: repoDir, RemoteName: "agentre", Url: "https://app.agentrehub.com/git/p1.git",
	})
	require.NoError(t, err)
	assert.False(t, syncResp.GetConflict())
	assert.Equal(t, "!'/opt/Agentre Dev/bin/agrctl' git-credential",
		testHandlerGit(t, repoDir, "config", "--local", "--get", "credential.https://app.agentrehub.com.helper"))

	// Error mapping checks
	_, err = h.GitHeads(ctx, &agentrewire.WorkspaceFsGitHeadsRequest{Root: ""})
	assert.ErrorIs(t, err, wire.ErrNoCwd)

	_, err = h.GitHeads(ctx, &agentrewire.WorkspaceFsGitHeadsRequest{Root: filepath.Join(t.TempDir(), "missing")})
	assert.ErrorIs(t, err, wire.ErrNotFound)

	_, err = h.GitFileAt(ctx, &agentrewire.WorkspaceFsGitFileAtRequest{Root: repoDir, Commit: headSHA, Path: "../x"})
	assert.ErrorIs(t, err, wire.ErrPathRefused)

	_, err = h.GitMerge(ctx, &agentrewire.WorkspaceFsGitMergeRequest{Root: repoDir, Base: "main", Source: "feat/h", ExpectedSource: headSHA, Method: "rebase"})
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
}
