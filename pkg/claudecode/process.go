package claudecode

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	"github.com/agentre-hub/agentre/internal/pkg/procattr"
	"github.com/agentre-hub/agentre/internal/pkg/procscan"
)

type processSpec struct {
	binary string
	args   []string
	cwd    string
	env    map[string]string
}

// process 简单封装 *exec.Cmd + stdio pipes。stderr 暂存到内存（cap 一下避免炸）。
//
// 退出事件 channel 化：startProcess 起一个 reaper goroutine 跑 cmd.Wait()，
// 收完 exit 后把分类后的错误存到 exitErr，最后 close(exit)。后续的 wait /
// hasExited / exitErrIfDone 都从这份 cached 状态读，幂等。
//
// stdout 先由内部 goroutine 转发并读到 EOF，reaper 再调用 cmd.Wait；这样既遵守
// os/exec 的 StdoutPipe 生命周期约束，也保证 Session 看到完整输出和稳定的 EOF。
type process struct {
	cmd *exec.Cmd
	// tree 给这个进程的整个进程组投递信号 / 强杀;没有真实子进程时为 nil。
	tree      cliprocess.Terminable
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderrBuf *boundedBuffer

	exit     chan struct{} // reaper goroutine 退出后 close
	exitCode int           // exit channel close 之后有效
	exitErr  error         // exit channel close 之后有效（已经过 classifyStderr 包装）

	// termOnce 保证 SIGTERM 那一步对一个进程只做一次(见 shutdown)。terminating 在发
	// SIGTERM 前置位:随后死于 SIGTERM 是我们有意的关闭,不算失败。
	termOnce    sync.Once
	terminating atomic.Bool

	// lease 是这个进程在 agent 收尾登记表里的位置(见 cliprocess.Lease),reaper 收尾后撤销。
	lease *cliprocess.Lease
}

const maxStderrBytes = 64 << 10 // 64KB；超出后丢弃前面内容

func startProcess(ctx context.Context, spec processSpec) (*process, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	// 先在 agent 收尾登记表里占位:收尾开始后不再起进程,而已经过了这一步的进程起来后
	// 同样会被收尾。
	lease, err := cliprocess.Admit()
	if err != nil {
		return nil, err
	}
	p, err := spawnProcess(spec, lease)
	if err != nil {
		lease.Exited()
		return nil, err
	}
	// 收尾时直接 SIGTERM,不经「关 stdin、等 3 秒」那一步。
	lease.Started(func(ctx context.Context) { _ = p.shutdown(ctx, false) })
	return p, nil
}

// spawnProcess 起子进程并挂好 stdout 转发与 reaper;reaper 收尾后撤销 lease。
func spawnProcess(spec processSpec, lease *cliprocess.Lease) (*process, error) {
	searchEnv := clienv.BuildEnv(spec.env, spec.binary)
	binary, ok := clienv.ResolveBinaryForEnv(spec.binary, searchEnv)
	if !ok {
		return nil, ErrBinaryNotFound
	}
	// #nosec G204 -- binary/args come from agent backend config (CLIPath + flags
	// 由 agentruntime 装配)，不接受用户输入。
	//
	// 刻意用 exec.Command 而非 CommandContext:ctx 只守 spawn 阶段(上面那道取消
	// 检查),进程一旦起来寿命就归调用方 —— 会话跨轮常驻,而开它的那一轮 ctx 会在
	// 轮末 cancel,绑上去就是每轮结束都 SIGKILL 掉池里留着复用的进程。
	cmd := exec.Command(binary, spec.args...)
	procattr.ApplyNoConsoleWindow(cmd)
	setProcessGroup(cmd)
	if spec.cwd != "" {
		cmd.Dir = spec.cwd
	}
	// 关键：必须从 os.Environ() 继承再追加，并补全 GUI App 缺失的 PATH。
	// claude CLI 依赖 HOME 找 ~/.claude/projects、PATH 找 git/ripgrep/bash/node 等
	// 子工具；Finder/Dock 启动的 app bundle 默认拿不到用户 shell PATH。
	cmd.Env = clienv.BuildEnv(spec.env, binary)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmdStdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdout, stdoutWriter := io.Pipe()
	stderrBuf := newBoundedBuffer(maxStderrBytes)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stdoutWriter.Close()
		return nil, classifyExecErr(err)
	}
	// 登记宿主自己的 CLI pid，认领会话进程时据此排除；reaper 收到退出后释放。
	releaseCLI := procscan.TrackCLI(cmd.Process.Pid)
	stdoutDone := make(chan struct{})
	go func() {
		_, copyErr := io.Copy(stdoutWriter, cmdStdout)
		_ = stdoutWriter.CloseWithError(copyErr)
		close(stdoutDone)
	}()
	p := &process{
		cmd:       cmd,
		tree:      cmdTree{cmd},
		stdin:     stdin,
		stdout:    stdout,
		stderrBuf: stderrBuf,
		exit:      make(chan struct{}),
		lease:     lease,
	}
	// reaper：阻塞等子进程退出，分类 stderr，存到 process 然后 close(exit)。
	// 多次 wait / hasExited / exitErrIfDone 从这份 cached 结果读。
	go func() {
		// StdoutPipe requires all reads to finish before Wait. Waiting for the
		// forwarding reader prevents cmd.Wait from closing the OS pipe under an
		// in-flight caller read and turning a clean EOF into os.ErrClosed.
		<-stdoutDone
		werr := cmd.Wait()
		releaseCLI()
		exit := 0
		if ee, ok := werr.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else if werr != nil {
			exit = -1
		}
		p.exitCode = exit
		classified := exit
		if p.terminating.Load() && cliprocess.IsSIGTERMExit(werr) {
			classified = 0 // 我们自己发的 SIGTERM 让它退出,不是失败
		}
		p.exitErr = classifyStderr(p.stderrBuf.String(), classified)
		close(p.exit)
		p.lease.Exited()
	}()
	return p, nil
}

// wait 阻塞等子进程退出（或 ctx 取消）。
// 多次调用读同一份 cached 退出结果，幂等。reaper goroutine 在 startProcess
// 里已经在跑，这里只 select 等它收尾。
func (p *process) wait(ctx context.Context) (int, error) {
	select {
	case <-p.exit:
		return p.exitCode, p.exitErr
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// exitStatusWait 是输出断开之后等退出状态的上限:平时只差几毫秒,进程关了输出却不肯退出、或它的
// 子进程还握着 stderr 时才等得满。
const exitStatusWait = 2 * time.Second

// awaitExit 等子进程被回收,最多等 limit。
func (p *process) awaitExit(limit time.Duration) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.exit:
	case <-timer.C:
	}
}

// hasExited 非阻塞查询：reaper 已经填好 exitCode/exitErr 时返 true。
// OpenSession 的健康检查窗口和 Turn 写 stdin 失败路径用它判断"现在挂没挂"。
func (p *process) hasExited() bool {
	select {
	case <-p.exit:
		return true
	default:
		return false
	}
}

// exitErrIfDone 已退出 → 返 cached 退出错误（可能是 ErrSessionNotFound 或
// *ProcessExitError，也可能是 nil 表示 exit 0 且 stderr 没命中 sentinel）；
// 还活着 → 返 nil。调用方先 hasExited / 这里返非 nil 才表示进程确实死了。
//
// 重要：返 nil 不一定代表进程活着——也可能进程已经正常 exit(0)。配合
// hasExited() 一起用：hasExited()==true 且 exitErrIfDone()==nil 表示"已退且无错"。
func (p *process) exitErrIfDone() error {
	if !p.hasExited() {
		return nil
	}
	return p.exitErr
}

// pid 交出子进程号;进程还没起来 / 已经没了时为 0。
func (p *process) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// kill 给子进程所在进程组发 SIGKILL（不可被忽略），用于子进程卡死、优雅 Close(关 stdin)
// 救不回来的场景（典型：CLI 卡在 MCP 初始化连不上、根本不读 stdin）。整组硬杀会连带
// CLI 派生的孙进程（它们继承并握住 stdout pipe）一起终止，否则 reaper 的 io.Copy 等
// 不到 EOF、exit channel 永不关闭。进程死亡后 reaper 的 cmd.Wait 返回、parent-side
// stdout pipe 关闭 → scanner 拿到 EOF → readLoop 收尾未决轮。多次调用幂等。
func (p *process) kill() {
	if p.tree != nil {
		_ = p.tree.Kill()
	}
}

// signal 给子进程所在进程组投递 sig(优雅关闭的 SIGTERM 要传到 CLI 派生的孙进程)。
func (p *process) signal(sig os.Signal) error {
	if p.tree == nil {
		return nil
	}
	return p.tree.Signal(sig)
}

// cmdTree 把已经起来的 cmd 所在的进程组适配成 cliprocess.Terminable。
type cmdTree struct{ cmd *exec.Cmd }

func (t cmdTree) Signal(sig os.Signal) error { return signalProcessGroup(t.cmd, sig) }
func (t cmdTree) Kill() error                { return killProcessGroup(t.cmd) }

// boundedBuffer 是一个上限可丢前的 io.Writer，避免 stderr 把内存吃爆。
type boundedBuffer struct {
	buf      []byte
	capacity int
}

func newBoundedBuffer(capacity int) *boundedBuffer { return &boundedBuffer{capacity: capacity} }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.capacity; over > 0 {
		b.buf = b.buf[over:]
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string { return string(b.buf) }
