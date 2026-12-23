//go:build !windows

package builtin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// 正在跑的命令转到后台：同一轮马上读到消息，模型得知任务编号，命令接着跑到这一轮结束。
func TestSteerNow_MovesTheRunningCommandToTheBackground(t *testing.T) {
	s := startSteerTurn(t)
	s.model.callTools(bash("echo $$ > pid; exec sleep 60"))
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(s.cwd, "pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	}, modelWait, time.Millisecond)

	s.steer(t, "m", agentruntime.DeliverNow)
	got := s.model.next(t)
	assert.Equal(t, "text-m", got.lastUsers().Text)
	assert.Regexp(t, `moved to the background .* bash \S+`, got.toolResults())
	require.NoError(t, syscall.Kill(pid, 0), "the command keeps running")

	s.model.Finish(t)
	s.wait(t)
	require.NoError(t, s.result.StopErr)
	assert.Len(t, s.reported(), 1)
	assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, modelWait, 5*time.Millisecond,
		"commands do not outlive the turn")
}
