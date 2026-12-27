//go:build !windows

package local

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	pkgpty "github.com/agentre-hub/agentre/internal/pkg/pty"
)

// exitedHandle is a handle whose process ends at once while the output side is
// a pipe the test controls. The reader is started by the test, so the reaper
// always gets there first — the interleaving that loses output on a real PTY.
func exitedHandle(t *testing.T, tailLimit time.Duration) (h *handleImpl, output *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h = &handleImpl{
		cmd: exec.Command("/bin/sh", "-c", "exit 3"), file: r,
		data: make(chan []byte, 32), exit: make(chan pkgpty.ExitInfo, 1),
		done: make(chan struct{}), stopReader: make(chan struct{}), readerDone: make(chan struct{}),
		tailLimit: tailLimit,
	}
	require.NoError(t, h.cmd.Start())
	go h.reaper()
	return h, w
}

func (h *handleImpl) awaitExit(t *testing.T) pkgpty.ExitInfo {
	t.Helper()
	select {
	case info := <-h.exit:
		return info
	case <-time.After(5 * time.Second):
		t.Fatal("no exit was delivered")
		return pkgpty.ExitInfo{}
	}
}

func TestReaper_GivenOutputNotReadYet_WhenTheProcessEnds_ThenItIsStillDelivered(t *testing.T) {
	h, w := exitedHandle(t, time.Minute)
	_, err := io.WriteString(w, "last line")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	select {
	case <-h.done:
		t.Fatal("the output side was closed before anything was read")
	case <-time.After(200 * time.Millisecond):
	}

	go h.reader()
	var got []byte
	for chunk := range h.data {
		got = append(got, chunk...)
	}
	require.Equal(t, "last line", string(got))
	require.Equal(t, pkgpty.ExitInfo{Code: 3, Reason: "natural"}, h.awaitExit(t))
}

// A background process that keeps the output side open must not hold the exit back.
func TestReaper_GivenTheOutputSideStaysOpen_WhenTheLimitPasses_ThenBothChannelsEnd(t *testing.T) {
	h, w := exitedHandle(t, 50*time.Millisecond)
	_, err := io.WriteString(w, "last line")
	require.NoError(t, err)
	go h.reader()

	require.Equal(t, pkgpty.ExitInfo{Code: 3, Reason: "natural"}, h.awaitExit(t))
	require.Equal(t, "last line", string(<-h.data))
	select {
	case _, open := <-h.data:
		require.False(t, open)
	case <-time.After(5 * time.Second):
		t.Fatal("the reader is still running")
	}
}

func TestClose_GivenTheReaperIsWaitingForTheLastOutput_ThenItDoesNotWaitForTheLimit(t *testing.T) {
	h, _ := exitedHandle(t, time.Minute)
	go h.reader()
	time.Sleep(100 * time.Millisecond)

	started := time.Now()
	require.NoError(t, h.Close())
	require.Equal(t, 3, h.awaitExit(t).Code)
	require.Less(t, time.Since(started), 5*time.Second)
}

// The same on a real PTY: the shell is gone, its background child still holds the terminal.
func TestLocalBackend_GivenABackgroundChildHoldsTheTerminal_WhenTheCommandEnds_ThenExitIsPromptAndNothingLeaks(t *testing.T) {
	h, err := NewBackend().Open(context.Background(), pkgpty.Spec{
		Cwd: t.TempDir(), Shell: "/bin/sh", Command: `trap "" HUP; sleep 8 & echo started; sleep 0.3; exit 4`, Cols: 80, Rows: 24,
	})
	require.NoError(t, err)
	require.NoError(t, h.Resize(100, 30), "resizing must not make the read uninterruptible again")
	impl := h.(*handleImpl)
	started := time.Now()
	require.Equal(t, 4, impl.awaitExit(t).Code)
	require.Less(t, time.Since(started), 5*time.Second)

	var got []byte
	timeout := time.After(5 * time.Second)
	for {
		select {
		case chunk, open := <-h.Data():
			if !open {
				require.Contains(t, string(got), "started")
				return
			}
			got = append(got, chunk...)
		case <-timeout:
			t.Fatal("the reader is still running")
		}
	}
}
