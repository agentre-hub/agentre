package piagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Given 一条常驻的 Pi RPC 会话, When 进程还活着 / 会话关掉进程退出, Then Exited 只在进程
// 被回收之后才关闭 —— 宿主据此收尾这个进程留下的任务。
func TestSession_Exited_ClosesOnlyAfterTheProcessExits(t *testing.T) {
	client, _, _ := newSingleProcessCaptureClient(strings.Join(append(scriptedTurn(), ""), "\n"))

	session, err := client.OpenSession(context.Background())
	require.NoError(t, err)

	select {
	case <-session.Exited():
		t.Fatal("Exited closed while the process is still running")
	case <-time.After(30 * time.Millisecond):
	}

	require.NoError(t, session.Close(context.Background()))

	select {
	case <-session.Exited():
	case <-time.After(2 * time.Second):
		t.Fatal("Exited did not close after the process exited")
	}
}
