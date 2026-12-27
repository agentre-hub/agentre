//go:build !windows

// Package local implements pty.Backend with github.com/creack/pty.
package local

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	creackpty "github.com/creack/pty"
	"golang.org/x/sys/unix"

	pkgpty "github.com/agentre-hub/agentre/internal/pkg/pty"
)

// Backend is the local creack/pty implementation of pty.Backend.
type Backend struct{}

func NewBackend() *Backend { return &Backend{} }

const (
	sigkillGrace   = 200 * time.Millisecond
	reaperDeadline = 200 * time.Millisecond
	// tailDrainLimit 是进程退出后留给 reader 读完余下输出的时间。那些输出已经在内核缓冲里，读完
	// 只要微秒级，读完就往下走；真等满的只有后台子进程还占着终端这一种，结束会晚这么久才报出去。
	// 取半秒：机器满载时 reader 也排得上，人又觉不出终端关得慢。
	tailDrainLimit = 500 * time.Millisecond
)

// Open spawns a shell under a PTY and starts the reaper + reader goroutines.
func (b *Backend) Open(ctx context.Context, spec pkgpty.Spec) (pkgpty.Handle, error) {
	shell := spec.Shell
	if shell == "" {
		if env := os.Getenv("SHELL"); env != "" {
			shell = env
		} else {
			shell = "/bin/sh"
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	args := []string{"-l"}
	if spec.Command != "" {
		args = append(args, "-c", spec.Command)
	}
	cmd := exec.Command(shell, args...) //nolint:gosec // G204: shell from spec/$SHELL; command is the user's own authorized local shell input
	cmd.Dir = spec.Cwd
	cmd.Env = append(os.Environ(), append(spec.Env, "TERM=xterm-256color")...)

	ws := &creackpty.Winsize{Cols: spec.Cols, Rows: spec.Rows}
	f, err := creackpty.StartWithSize(cmd, ws)
	if err != nil {
		return nil, err
	}
	if err := makeReadInterruptible(f); err != nil {
		_ = f.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	h := &handleImpl{
		cmd:        cmd,
		file:       f,
		data:       make(chan []byte, 32),
		exit:       make(chan pkgpty.ExitInfo, 1),
		done:       make(chan struct{}),
		stopReader: make(chan struct{}),
		readerDone: make(chan struct{}),
		tailLimit:  tailDrainLimit,
	}
	go h.reader()
	go h.reaper()
	return h, nil
}

// makeReadInterruptible 让关掉 PTY 能叫醒正在读它的 reader。creack/pty 取过 Fd()，描述符因此是
// 阻塞的；Linux 上只要后台子进程还占着终端，那次读就一直不返回，Data() 也就一直不关。macOS 在
// shell 退出时会收回终端，读自己就会结束。之后不能再对 file 调 Fd()，它会把描述符改回阻塞。
func makeReadInterruptible(f *os.File) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	return ioctl(f, func(fd int) error { return unix.SetNonblock(fd, true) })
}

// ioctl 在描述符有效期间对它做一次操作，不改变它的阻塞方式；文件已关闭时报错。
func ioctl(f *os.File, op func(fd int) error) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var opErr error
	if err := conn.Control(func(fd uintptr) { opErr = op(int(fd)) }); err != nil {
		return err
	}
	return opErr
}

type handleImpl struct {
	cmd  *exec.Cmd
	file *os.File

	data chan []byte
	exit chan pkgpty.ExitInfo

	mu     sync.Mutex
	closed bool
	done   chan struct{}

	stopReader chan struct{}
	// readerDone 在 reader 读完或读不动时关闭。
	readerDone chan struct{}
	tailLimit  time.Duration
}

func (h *handleImpl) Write(p []byte) (int, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return 0, errors.New("pty closed")
	}
	h.mu.Unlock()
	return h.file.Write(p)
}

func (h *handleImpl) Resize(cols, rows uint16) error {
	return ioctl(h.file, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	})
}

func (h *handleImpl) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	close(h.stopReader)
	h.mu.Unlock()

	rootPID, sessionID := h.ownedSession()
	foregroundPGID := h.foregroundProcessGroup(sessionID)
	h.signalProcessGroups(rootPID, sessionID, syscall.SIGHUP, foregroundPGID)
	select {
	case <-h.done:
		// shell 可能响应 HUP 后先退出，而忽略 HUP 的前台任务仍留在原进程组里。
		// root 被回收前记录的 group + session 归属仍是安全的精确所有权边界。
		h.signalProcessGroups(rootPID, sessionID, syscall.SIGKILL, foregroundPGID)
	case <-time.After(sigkillGrace):
		latestForegroundPGID := h.foregroundProcessGroup(sessionID)
		h.signalProcessGroups(rootPID, sessionID, syscall.SIGKILL,
			foregroundPGID, latestForegroundPGID)
		select {
		case <-h.done:
		case <-time.After(reaperDeadline):
		}
	}
	return nil
}

// ownedSession 返回 PTY shell 自己创建并领头的 session。creack/pty 通过 Setsid
// 建这个边界；校验失败时返回 0，让关闭路径只退化为单进程信号，绝不猜一个进程组。
func (h *handleImpl) ownedSession() (rootPID, sessionID int) {
	if h.cmd.Process == nil {
		return 0, 0
	}
	rootPID = h.cmd.Process.Pid
	sid, err := unix.Getsid(rootPID)
	if err != nil || sid != rootPID {
		return rootPID, 0
	}
	return rootPID, sid
}

// foregroundProcessGroup 从 PTY master 查询交互 shell 当前正在 wait 的前台 job。
// 交互 shell 会给 Claude/命令单独建进程组；只杀 shell 自己无法覆盖那棵任务树。
func (h *handleImpl) foregroundProcessGroup(sessionID int) int {
	if sessionID == 0 {
		return 0
	}
	var pgid int
	err := ioctl(h.file, func(fd int) (err error) {
		pgid, err = unix.IoctlGetInt(fd, unix.TIOCGPGRP)
		return err
	})
	if err != nil || !processGroupBelongsToSession(pgid, sessionID) {
		return 0
	}
	return pgid
}

func (h *handleImpl) signalProcessGroups(
	rootPID, sessionID int,
	sig syscall.Signal,
	foregroundPGIDs ...int,
) {
	seen := make(map[int]struct{}, len(foregroundPGIDs)+1)
	for _, pgid := range append(foregroundPGIDs, rootPID) {
		if _, ok := seen[pgid]; ok {
			continue
		}
		seen[pgid] = struct{}{}
		if processGroupBelongsToSession(pgid, sessionID) {
			_ = unix.Kill(-pgid, sig)
		}
	}
	if rootPID != 0 && !processGroupBelongsToSession(rootPID, sessionID) {
		_ = h.cmd.Process.Signal(sig)
	}
}

func processGroupBelongsToSession(pgid, sessionID int) bool {
	if pgid <= 1 || sessionID <= 1 || pgid == syscall.Getpgrp() {
		return false
	}
	actualPGID, err := unix.Getpgid(pgid)
	if err != nil || actualPGID != pgid {
		return false
	}
	actualSID, err := unix.Getsid(pgid)
	return err == nil && actualSID == sessionID
}

func (h *handleImpl) Data() <-chan []byte          { return h.data }
func (h *handleImpl) Exit() <-chan pkgpty.ExitInfo { return h.exit }

func (h *handleImpl) reader() {
	// The reader is the SOLE closer of h.data: it both sends to and closes the
	// channel, so there is never a concurrent send-and-close (which would panic
	// "send on closed channel"). The reaper must NOT close h.data.
	defer close(h.data)
	defer close(h.readerDone)
	buf := make([]byte, 8192)
	for {
		n, err := h.file.Read(buf)
		if n > 0 {
			out := make([]byte, n)
			copy(out, buf[:n])
			select {
			case h.data <- out:
			case <-h.stopReader:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (h *handleImpl) reaper() {
	err := h.cmd.Wait()
	info := pkgpty.ExitInfo{}
	if err == nil {
		info.Reason = "natural"
	} else {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			info.Code = ee.ExitCode()
			if h.wasKilled() {
				info.Reason = "killed"
			} else {
				info.Reason = "natural"
			}
		} else {
			info.Reason = "error"
			info.Msg = err.Error()
		}
	}

	// Output written just before the exit may still sit in the PTY: closing it
	// now would discard whatever the reader has not picked up. Natural exit is
	// deliberately not sent through stopReader, or a reader holding the final
	// bytes could pick that branch at random and drop them.
	limit := time.NewTimer(h.tailLimit)
	defer limit.Stop()
	select {
	case <-h.readerDone:
	case <-h.stopReader:
	case <-limit.C:
	}
	// Closing the PTY releases a reader blocked in Read.
	_ = h.file.Close()
	close(h.done)

	h.exit <- info
	close(h.exit)
	// h.data is closed by reader() (its sole owner), not here — closing it from
	// two goroutines races the reader's send and panics.
}

func (h *handleImpl) wasKilled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

var _ pkgpty.Handle = (*handleImpl)(nil)
var _ pkgpty.Backend = (*Backend)(nil)
