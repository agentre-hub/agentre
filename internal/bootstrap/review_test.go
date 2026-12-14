package bootstrap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func TestInitWiresReviewServiceUsableWithoutLogin(t *testing.T) {
	dataDir := t.TempDir()
	kcDir := t.TempDir()
	require.NoError(t, os.Chmod(kcDir, 0o700))
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")
	t.Setenv(KeychainDirEnv, kcDir)
	t.Setenv("AGENTRE_PROXY_PORT", "0")

	ctx := context.Background()
	rt, err := Init(ctx)
	require.NoError(t, err)
	t.Cleanup(rt.Close)

	svc := review_svc.Default()
	require.NotNil(t, svc)

	// 创建一个本地临时 git 仓库并作为项目注册，全程未登录。
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试在临时仓库内执行固定 git 子命令
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, gerr := cmd.CombinedOutput()
		require.NoError(t, gerr, "git %v: %s", args, string(out))
	}
	runGit("init", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("init\n"), 0o644))
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	runGit("checkout", "-b", "feat/bootstrap")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "note.txt"), []byte("hello\n"), 0o644))
	runGit("add", ".")
	runGit("commit", "-m", "feat: add note")

	proj, err := project_svc.Default().Create(ctx, &project_svc.CreateProjectRequest{
		Name: "bootstrap-review-proj",
		Path: repoDir,
	})
	require.NoError(t, err)

	// 1. 查询分支清单（本机宿主，不登录）
	branches, err := svc.Branches(ctx, &review_svc.BranchesRequest{ProjectID: proj.ID})
	require.NoError(t, err)
	assert.Equal(t, sharedreview.HostMachine, branches.Target.Kind)
	assert.Equal(t, "main", branches.DefaultBase)

	// 2. 创建带代码审阅并读取 diff
	created, err := svc.Create(ctx, &review_svc.CreateRequest{
		ProjectID:    proj.ID,
		Title:        "Bootstrap 本地审阅",
		SourceBranch: "feat/bootstrap",
		BaseBranch:   "main",
	})
	require.NoError(t, err)
	assert.Equal(t, sharedreview.StatusPending, created.Review.Status)

	files, err := svc.FilesOf(ctx, &review_svc.FilesOfRequest{ReviewID: created.Review.ID})
	require.NoError(t, err)
	require.Len(t, files.Files, 1)
	assert.Equal(t, "note.txt", files.Files[0].Path)

	// 3. 列表查询
	list, err := svc.List(ctx, &review_svc.ListRequest{ProjectID: proj.ID})
	require.NoError(t, err)
	assert.Len(t, list.Items, 1)
}
