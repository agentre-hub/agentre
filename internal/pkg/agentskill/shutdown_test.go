package agentskill

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// Given agent 收尾已经开始, When 列插件(要起一次 CLI), Then 不再起 CLI 进程,如实报出收尾拒绝。
func TestExecRunner_GivenAgentShutdownBegun_ThenCLIIsNotStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary not portable to windows")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	bin := filepath.Join(dir, "claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n: > \""+marker+"\"\necho '[]'\n"), 0o755))
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)
	cliprocess.BeginShutdown()

	_, err := ExecRunner()(context.Background(), bin, "plugin", "list", "--json")

	require.ErrorIs(t, err, cliprocess.ErrShuttingDown)
	time.Sleep(50 * time.Millisecond)
	assert.NoFileExists(t, marker)
}

// 收尾之外照常执行并交回 stdout。
func TestExecRunner_GivenNoShutdown_ThenReturnsStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary not portable to windows")
	}
	bin := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho '[]'\n"), 0o755))
	cliprocess.ResetShutdownForTest()
	t.Cleanup(cliprocess.ResetShutdownForTest)

	out, err := ExecRunner()(context.Background(), bin, "plugin", "list", "--json")

	require.NoError(t, err)
	assert.Equal(t, "[]\n", string(out))
}
