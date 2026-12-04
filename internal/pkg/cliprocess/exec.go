package cliprocess

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
	"github.com/agentre-hub/agentre/internal/pkg/procattr"
	"github.com/agentre-hub/agentre/internal/pkg/procscan"
)

type Options struct {
	Binary string
	Args   []string
	Cwd    string
	Env    []string
	// UnsetEnv 是要从继承来的进程环境里删掉的键(只删父进程那份,Env 里同名的照写)。
	UnsetEnv []string
}

type Handle interface {
	Stdin() io.Writer
	Stdout() io.Reader
	Stderr() io.Reader
	Wait() error
	Kill() error
	Signal(os.Signal) error
}

type execHandle struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	// release 撤销 procscan 的 CLI pid 登记，幂等。
	release func()
	// lease 是这个进程在 agent 收尾登记表里的位置(见 Lease),Wait 返回后撤销。
	lease *Lease
	// exited 在 Wait 返回后关闭,收尾据此判断进程已经退出。
	exited   chan struct{}
	exitOnce sync.Once
	// termOnce 保证优雅关闭信号对一个进程只发一次(平时关闭与收尾可能同时来);
	// terminating 在发出它之前置位:随后死于 SIGTERM 是有意的关闭,Wait 不报失败。
	termOnce    sync.Once
	terminating atomic.Bool
}

func (h *execHandle) Stdin() io.Writer  { return h.stdin }
func (h *execHandle) Stdout() io.Reader { return h.stdout }
func (h *execHandle) Stderr() io.Reader { return h.stderr }
func (h *execHandle) Wait() error {
	err := h.cmd.Wait()
	if h.release != nil {
		h.release()
	}
	if h.terminating.Load() && IsSIGTERMExit(err) {
		err = nil
	}
	if h.exited != nil {
		h.exitOnce.Do(func() { close(h.exited) })
	}
	h.lease.Exited()
	return err
}

// shutdown 是登记给 agent 收尾的方法:直接发优雅关闭信号(Windows 先关 stdin),进程
// 退出就返回,ctx 结束时强杀整棵树。进程退出以调用方的 Wait 返回为准。
func (h *execHandle) shutdown(ctx context.Context) {
	if GracefulCloseClosesStdin && h.stdin != nil {
		_ = h.stdin.Close()
	}
	TerminateGracefully(ctx, h, h.exited, commandTerminateLimit)
}

// Kill 收掉整棵进程树:CLI 自己派生的孙进程握着 stdout 写端,只杀父进程会让读端
// 永远等不到 EOF。
func (h *execHandle) Kill() error {
	if h.cmd.Process == nil {
		return nil
	}
	return killProcessTree(h.cmd.Process)
}

// Signal 同样按树投递(优雅中断要能传到孙进程),拒收时退回单进程。优雅关闭信号
// (SIGTERM)对一个进程只发一次,重复的直接忽略。
func (h *execHandle) Signal(sig os.Signal) error {
	if h.cmd.Process == nil {
		return nil
	}
	if sig != gracefulSignal {
		return signalProcessTree(h.cmd.Process, sig)
	}
	var err error
	h.termOnce.Do(func() {
		h.terminating.Store(true)
		err = signalProcessTree(h.cmd.Process, sig)
	})
	return err
}

// Start 起一个 agent CLI 进程并把它登记进 agent 收尾(见 Lease):收尾开始后返回
// ErrShuttingDown;起来的进程在收尾时直接收到 SIGTERM。调用方必须 Wait,收尾以 Wait
// 返回判断进程已经退出。
func Start(ctx context.Context, opts Options, binaryNotFound error) (Handle, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	lease, err := Admit()
	if err != nil {
		return nil, err
	}
	h, err := start(opts, binaryNotFound)
	if err != nil {
		lease.Exited()
		return nil, err
	}
	h.lease = lease
	lease.Started(h.shutdown)
	return h, nil
}

func start(opts Options, binaryNotFound error) (*execHandle, error) {
	extraEnv := envListToMap(opts.Env)
	searchEnv := clienv.BuildEnvWithout(extraEnv, opts.UnsetEnv, opts.Binary)
	binary, ok := clienv.ResolveBinaryForEnv(opts.Binary, searchEnv)
	if !ok {
		return nil, binaryNotFound
	}
	// #nosec G204 -- callers pass the configured CLI binary plus fixed protocol
	// flags; launching that subprocess is the intended behavior.
	//
	// 刻意用 exec.Command 而非 CommandContext:ctx 只守 spawn 阶段(上面那道
	// 取消检查),进程一旦起来寿命就归调用方 —— CLI 会话跨轮常驻,而调用它的那一轮
	// ctx 每轮都会 cancel,绑上去等于每轮结束都 SIGKILL 掉池里留着复用的进程。
	cmd := exec.Command(binary, opts.Args...)
	procattr.ApplyNoConsoleWindow(cmd)
	applyProcessGroup(cmd)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = clienv.BuildEnvWithout(extraEnv, opts.UnsetEnv, binary)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, binaryNotFound
		}
		return nil, err
	}
	// 登记宿主自己的 CLI pid，认领会话进程时据此排除；Wait 返回（进程被回收）后释放。
	return &execHandle{cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr, release: procscan.TrackCLI(cmd.Process.Pid), exited: make(chan struct{})}, nil
}

func envListToMap(items []string) map[string]string {
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]string, len(items))
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		out[k] = v
	}
	return out
}

// maxDiagnosticBytes 是诊断缓冲区保留的字节上限。
const maxDiagnosticBytes = 64 << 10

// LockedBuffer 是并发安全的诊断缓冲区,只保留最近 maxDiagnosticBytes 字节。
//
// 只留尾巴不是省内存的小聪明:常驻 app-server / RPC 进程可以活几个小时,把整个
// 生命周期的 stderr 留在内存里是无界增长,还让后来的退出错误更可能把很久以前的
// 凭据形状原样带出来。
type LockedBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (b *LockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= maxDiagnosticBytes {
		b.b = append(b.b[:0], p[len(p)-maxDiagnosticBytes:]...)
		return len(p), nil
	}
	if over := len(b.b) + len(p) - maxDiagnosticBytes; over > 0 {
		b.b = b.b[:copy(b.b, b.b[over:])]
	}
	b.b = append(b.b, p...)
	return len(p), nil
}

func (b *LockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}
