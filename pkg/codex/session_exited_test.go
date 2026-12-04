package codex

import (
	"bufio"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Given 一个已开的 Session, When app-server 进程退出, Then Exited 在那一刻关闭;进程还活着时不关。
func TestSessionExited_ClosesWhenTheProcessExits(t *testing.T) {
	die := make(chan struct{})
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondRPC(h, readRPCReq(t, sc), map[string]any{})
		_ = readRPCReq(t, sc) // initialized
		<-die
		_ = h.Kill()
	}
	client := New(WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	select {
	case <-sess.Exited():
		t.Fatal("Exited closed while the process is alive")
	case <-time.After(30 * time.Millisecond):
	}
	close(die)
	select {
	case <-sess.Exited():
	case <-time.After(2 * time.Second):
		t.Fatal("Exited not closed after the process exited")
	}
}
