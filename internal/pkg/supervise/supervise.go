// Package supervise 守护一个外部程序:按进程组启动与停止、意外退出后退避重连、
// 崩溃窗口内退出过多就停下等人工重试,并保留最近一段输出(遮盖其中的密钥)。
//
// 插件(stdio MCP 服务)与设备上的应用共用它:两者都要「起得来、退得掉、不留孤儿、
// 出错能看日志」,差别只在 stdin/stdout 归谁 —— 协议流归调用方,诊断信息进日志。
package supervise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	"github.com/agentre-hub/agentre/internal/pkg/procattr"
)

// ErrCommandNotFound 表示要跑的命令在本机找不到:缺运行环境,重试没有意义。
var ErrCommandNotFound = errors.New("supervise: command not found")

// errStopped 表示这次启动被并发的停止抢先了,不是失败。
var errStopped = errors.New("supervise: stopped")

const (
	// crashWindow / maxExits:窗口之内意外退出这么多次就停下,等用户重试。
	crashWindow = 10 * time.Minute
	maxExits    = 4
	// maxBackoff 是退避的封顶间隔。
	maxBackoff = 60 * time.Second
	// termLimit 是收到优雅关闭信号后等它自己退出的时长,超时就强杀整棵进程树。
	termLimit = 5 * time.Second
	// waitDelay 是子进程退出后等日志管道排空的上限:防止握着写端的孙进程把 cmd.Wait 永久卡死。
	waitDelay = 2 * time.Second
	// logLimit 是保留的输出上限。
	logLimit = 1 << 20
	// minSecretLen 以下的「密钥」不遮盖:太短的值会把正常输出撕成碎片。
	minSecretLen = 4
)

// redactedMark 是密钥在日志里的替身。
var redactedMark = []byte("••••")

// StateKind 是守护进程对外的状态名。
type StateKind string

const (
	StateStarting StateKind = "starting"
	StateRunning  StateKind = "running"
	StateStopped  StateKind = "stopped"
	StateFailed   StateKind = "failed"
)

// Cause 是失败状态的机器可读原因,界面层据此决定展示什么文案。
type Cause string

const (
	CauseCommandNotFound Cause = "command_not_found"
	CauseStartFailed     Cause = "start_failed"
	CauseExited          Cause = "exited"
	CauseGaveUp          Cause = "gave_up"
)

// State 是一次状态变化;失败时 Cause、Detail 与 ExitCode 说明为什么。
type State struct {
	Kind     StateKind
	Cause    Cause
	Detail   string
	ExitCode int
}

// Spec 描述要守护什么、怎么守护。
type Spec struct {
	Command string
	Args    []string
	Dir     string
	// Env 是叠在白名单宿主环境之上的 "K=V"。
	Env []string
	// Restart 表示这个进程应该一直在:任何退出(包括退出码 0)都算意外,按退避重连。
	Restart bool
	// Secrets 是日志里要遮盖的值。
	Secrets []string
	// PerStart 在每次启动子进程(包括崩溃后的自动拉起)之前调用,交回只给这一次用的环境
	// 变量与要遮盖的值。它失败就不启动。不持锁。
	PerStart func() (StartVars, error)
	// PipeStdio 把 stdin/stdout 交给调用方(MCP stdio 的协议流),只有 stderr 进日志。
	// 每次(重新)启动后管道都是新的:调用方按 OnState 的 running 重新取。
	PipeStdio bool
	// OnState 在每次状态变化后调用,不持锁,可以回调 State/Log。
	OnState func(State)
	// Backoff 覆盖默认退避(1、2、4…最多 60 秒),attempt 从 1 开始。
	Backoff func(attempt int) time.Duration
	// Clock 覆盖时间来源,测试用它跳过退避与崩溃窗口。
	Clock Clock
}

// StartVars 是只属于一次启动的那部分。
type StartVars struct {
	// Env 叠在 Spec.Env 之上。
	Env []string
	// Secrets 与 Spec.Secrets 一起在日志里遮盖,下一次启动时换掉。
	Secrets []string
}

// Process 守护一个子进程。零值不可用,用 New 构造。
type Process struct {
	spec    Spec
	clock   Clock
	backoff func(int) time.Duration
	log     *logBuffer

	mu      sync.Mutex
	state   State
	run     *run
	crashAt []time.Time
}

// run 是一次启动会话:Stop 关 stop,守护循环退出时关 done。
type run struct {
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	doneOnce sync.Once
	cmd      *exec.Cmd
	pgid     int
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	exited   chan struct{}
}

// New 按 spec 构造一个还没启动的 Process。
func New(spec Spec) *Process {
	clock := spec.Clock
	if clock == nil {
		clock = realClock{}
	}
	backoff := spec.Backoff
	if backoff == nil {
		backoff = defaultBackoff
	}
	return &Process{
		spec:    spec,
		clock:   clock,
		backoff: backoff,
		log:     newLogBuffer(logLimit, spec.Secrets),
		state:   State{Kind: StateStopped},
	}
}

// Start 启动子进程并接管它的余生;已经在跑时什么都不做。
//
// ctx 只守启动这一步:进程一旦起来,寿命归 Stop 管。把常驻进程绑到某一轮的 ctx 上,
// 等于每轮结束都把它杀掉,下一轮再起一个。
func (p *Process) Start(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	p.mu.Lock()
	if p.run != nil {
		p.mu.Unlock()
		return nil
	}
	// 人工启动重新给足机会:崩溃计数不是判决,用户要能再试一次。
	p.crashAt = nil
	r := &run{stop: make(chan struct{}), done: make(chan struct{})}
	p.run = r
	p.mu.Unlock()

	if err := p.spawn(r); err != nil {
		p.mu.Lock()
		if p.run == r {
			p.run = nil
		}
		p.mu.Unlock()
		if errors.Is(err, errStopped) {
			// 并发 Stop 抢先了:已经停下的东西不算启动失败。先置状态再关 done,保证
			// Stop 返回时状态与回调已经落定。
			p.setState(State{Kind: StateStopped})
			r.doneOnce.Do(func() { close(r.done) })
			return nil
		}
		p.setState(failedStateFromSpawnErr(err, 0))
		r.doneOnce.Do(func() { close(r.done) })
		return err
	}
	go p.supervise(r)
	return nil
}

// Stop 停掉子进程:先给整组发优雅关闭信号,超时或 ctx 结束时强杀整棵树。返回时子进程
// 已经被回收,不会留下孤儿。没在跑时是空操作。
func (p *Process) Stop(ctx context.Context) error {
	p.mu.Lock()
	r := p.run
	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var exited chan struct{}
	if r != nil {
		// 必须在持锁状态下先关 stop 再读 r.cmd，与 spawn 持锁写 r.cmd 后再查 stopping(r)
		// 建立严格的 happens-before：绝不允许 Stop 看到空 cmd 的同时 spawn 看到未停止。
		r.stopOnce.Do(func() { close(r.stop) })
		cmd, stdin, exited = r.cmd, r.stdin, r.exited
	}
	p.mu.Unlock()

	if r == nil {
		return nil
	}
	// 先关 stdin:Windows 上没有可投递的优雅信号,只能靠它;stdio 协议里它也是「说完了」
	// 的表示。
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil && exited != nil {
		cliprocess.TerminateGracefully(ctx, procHandle{cmd.Process}, exited, termLimit)
	}
	<-r.done
	return nil
}

// Retry 清掉崩溃计数并重新启动;失败原因照常通过 OnState 报出。
func (p *Process) Retry() {
	_ = p.Start(context.Background())
}

// State 是当前状态。
func (p *Process) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// Alive 报告子进程此刻是不是还在。它比 State 准:崩溃后等退避的那段时间 State 仍是 running。
func (p *Process) Alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == nil || p.run.cmd == nil {
		return false
	}
	// 子进程被回收之后、输出管道排空之前,cmd 还没清掉,但它已经不在了。
	return !errors.Is(p.run.cmd.Process.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

// Log 是最近的输出(已遮盖密钥);PipeStdio 时只有 stderr。
func (p *Process) Log() string { return p.log.String() }

// AppendLog 往日志里补一行(同样遮盖密钥),给守护方自己记的说明用。
func (p *Process) AppendLog(line string) {
	if line == "" {
		return
	}
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	_, _ = p.log.Write([]byte(line))
}

// Stdin 是当前子进程的标准输入,PipeStdio 之外的模式下是 nil。
func (p *Process) Stdin() io.WriteCloser {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == nil {
		return nil
	}
	return p.run.stdin
}

// Stdout 是当前子进程的标准输出,PipeStdio 之外的模式下是 nil。
func (p *Process) Stdout() io.Reader {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == nil {
		return nil
	}
	return p.run.stdout
}

// spawn 起一次子进程并把它的管道交给 run。
func (p *Process) spawn(r *run) error {
	if stopping(r) {
		return errStopped
	}
	p.setState(State{Kind: StateStarting})

	specEnv := p.spec.Env
	if p.spec.PerStart != nil {
		vars, err := p.spec.PerStart()
		if err != nil {
			return err
		}
		specEnv = append(append([]string(nil), specEnv...), vars.Env...)
		p.log.useSecrets(vars.Secrets)
	}
	cmd, stdin, stdout, err := p.build(specEnv)
	if err != nil {
		if stopping(r) {
			return errStopped
		}
		return err
	}
	if stopping(r) {
		return errStopped
	}
	if err := cmd.Start(); err != nil {
		if stopping(r) {
			return errStopped
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrCommandNotFound, p.spec.Command)
		}
		return err
	}
	pgid := 0
	if cmd.Process != nil {
		pgid = cmd.Process.Pid
	}
	p.mu.Lock()
	r.cmd, r.pgid, r.stdin, r.stdout, r.exited = cmd, pgid, stdin, stdout, make(chan struct{})
	p.mu.Unlock()
	if stopping(r) {
		// 停止请求正好赶在两次检查之间:当场收掉它,否则 Stop 会一直等一个没人管的子进程。
		// 回收由守护循环的 Wait 负责,所以这里只投信号。
		_ = cliprocess.KillProcessTree(cmd.Process)
		return nil
	}
	p.setState(State{Kind: StateRunning})
	return nil
}

// build 配好一次子进程:进程组、无控制台窗口、白名单环境,以及两条流归谁。
func (p *Process) build(specEnv []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
	hostEnv := os.Environ()
	probeEnv := buildChildEnv(hostEnv, specEnv, p.spec.Command, isWindowsOS)
	binary, ok := clienv.ResolveBinaryForEnv(p.spec.Command, probeEnv)
	if !ok {
		return nil, nil, nil, fmt.Errorf("%w: %s", ErrCommandNotFound, p.spec.Command)
	}
	// #nosec G204 -- 要跑的就是用户确认过的插件/应用命令,启动它正是本包的职责。
	cmd := exec.Command(binary, p.spec.Args...)
	procattr.ApplyNoConsoleWindow(cmd)
	cliprocess.ApplyProcessGroup(cmd)
	cmd.WaitDelay = waitDelay
	if p.spec.Dir != "" {
		cmd.Dir = p.spec.Dir
	}
	cmd.Env = buildChildEnv(hostEnv, specEnv, binary, isWindowsOS)
	// 两种模式下都把 stderr 直接交给 exec 拷贝到 p.log:Wait 会在 WaitDelay 内把崩溃前
	// 最后几行排空后再返回,避免手动 StderrPipe+io.Copy 与 Wait 竞态丢日志。
	cmd.Stderr = p.log
	if !p.spec.PipeStdio {
		cmd.Stdout = p.log
		return cmd, nil, nil, nil
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	return cmd, stdin, stdout, nil
}

// supervise 等子进程退出,决定是重连、报错还是收工。
func (p *Process) supervise(r *run) {
	var final State
	defer func() {
		p.mu.Lock()
		if p.run == r {
			p.run = nil
		}
		p.mu.Unlock()
		p.setState(final)
		r.doneOnce.Do(func() { close(r.done) })
	}()

	for {
		p.mu.Lock()
		cmd, pgid, exited := r.cmd, r.pgid, r.exited
		p.mu.Unlock()

		waitErr := cmd.Wait()
		close(exited)
		// 无论这次退出是正常、意外还是被 Stop 打断,先按启动时记下的 pgid 清掉整组里可能
		// 残留的孙进程,再做后续重启或上报,避免孤儿越积越多。
		_ = cliprocess.KillProcessGroup(pgid)
		p.mu.Lock()
		r.cmd, r.pgid, r.stdin, r.stdout, r.exited = nil, 0, nil, nil, nil
		p.mu.Unlock()

		code := exitCode(waitErr)

		if stopping(r) {
			final = State{Kind: StateStopped}
			return
		}
		if !p.spec.Restart {
			if code == 0 {
				final = State{Kind: StateStopped}
			} else {
				final = State{Kind: StateFailed, Cause: CauseExited, Detail: exitDetail(waitErr), ExitCode: code}
			}
			return
		}

		exits := p.recordExit()
		if exits >= maxExits {
			final = State{Kind: StateFailed, Cause: CauseGaveUp, Detail: exitDetail(waitErr), ExitCode: code}
			return
		}
		if !p.waitRetry(r, exits) {
			final = State{Kind: StateStopped}
			return
		}
		if err := p.spawn(r); err != nil {
			if errors.Is(err, errStopped) {
				final = State{Kind: StateStopped}
				return
			}
			final = failedStateFromSpawnErr(err, code)
			return
		}
	}
}

// recordExit 记一次意外退出,返回当前崩溃窗口内的累计退出次数。
func (p *Process) recordExit() int {
	now := p.clock.Now()
	cut := now.Add(-crashWindow)
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.crashAt[:0]
	for _, at := range p.crashAt {
		if at.After(cut) {
			kept = append(kept, at)
		}
	}
	p.crashAt = append(kept, now)
	return len(p.crashAt)
}

func failedStateFromSpawnErr(err error, exitCode int) State {
	cause := CauseStartFailed
	if errors.Is(err, ErrCommandNotFound) {
		cause = CauseCommandNotFound
	}
	return State{Kind: StateFailed, Cause: cause, Detail: err.Error(), ExitCode: exitCode}
}

func exitDetail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// waitRetry 等这一次退避;返回 false 表示期间被 Stop 取消了。
func (p *Process) waitRetry(r *run, attempt int) bool {
	d := p.backoff(attempt)
	if d <= 0 {
		select {
		case <-r.stop:
			return false
		default:
			return true
		}
	}
	select {
	case <-r.stop:
		return false
	case <-p.clock.After(d):
		return true
	}
}

// setState 记下新状态并在锁外通知调用方。
func (p *Process) setState(s State) {
	p.mu.Lock()
	p.state = s
	onState := p.spec.OnState
	p.mu.Unlock()
	if onState != nil {
		onState(s)
	}
}

func stopping(r *run) bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// procHandle 把裸 *os.Process 适配成 cliprocess.Terminable:优雅信号与强杀都按整组投递。
type procHandle struct{ proc *os.Process }

func (h procHandle) Signal(sig os.Signal) error { return cliprocess.SignalProcessTree(h.proc, sig) }
func (h procHandle) Kill() error                { return cliprocess.KillProcessTree(h.proc) }
