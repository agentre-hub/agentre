package claudecode

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 一个常驻的 claude 进程, When 它还活着 / 它退出, Then Exited 只在进程真正退出(被回收)
// 之后才关闭。宿主据此判断「agent 进程已不在」,而不是看某条事件流有没有关:流可能在进程
// 退出之前就被关掉。
func TestSession_Exited_ClosesOnlyAfterTheProcessExits(t *testing.T) {
	exit := make(chan struct{})
	fakeCLI := func(_ io.Reader, _ io.Writer) { <-exit }
	c := New(WithBinary("fake"), pipeSpawner(t, fakeCLI))

	sess, err := c.OpenSession(context.Background())
	require.NoError(t, err)

	select {
	case <-sess.Exited():
		t.Fatal("Exited closed while the process is still running")
	case <-time.After(30 * time.Millisecond):
	}

	close(exit)

	select {
	case <-sess.Exited():
	case <-time.After(2 * time.Second):
		t.Fatal("Exited did not close after the process exited")
	}
	assert.NoError(t, sess.ExitErr())
}
