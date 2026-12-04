package cliprocess

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/procattr"
)

// ErrShuttingDown 表示宿主已经开始收尾 agent 进程,不再启动新的 agent 进程。
var ErrShuttingDown = errors.New("cliprocess: agent processes are shutting down")

// Lease 是一个 agent 进程在收尾登记表里的位置。
//
// 每个起 agent 进程的地方都按同一个顺序用它:Admit(通过检查,进程还没起来)→ 起进程 →
// Started(交出收尾方法)→ 进程退出(或没起来)后 Exited。收尾只认登记表,所以池里的、
// 按需启动的、一次性的、查模型的、探测的进程一个都不会漏;Admit 发生在起进程之前,
// 收尾开始那一刻正在启动的进程也已经在表里,起来后同样被收尾。
//
// 零值以外的 Lease 只能来自 Admit。nil Lease 的方法都是空操作(手搓的测试替身不登记)。
type Lease struct {
	reg *registry

	// 以下字段由 reg.mu 守护。
	terminate func(context.Context)
	// running 在这次收尾调起 terminate 时创建,terminate 返回后关闭。
	running chan struct{}

	settled    chan struct{} // 进程退出或收尾结束时关闭
	settleOnce sync.Once
}

// Admit 为一个即将启动的 agent 进程占位;收尾开始后返回 ErrShuttingDown。
func Admit() (*Lease, error) { return defaultRegistry.admit() }

// Started 交出这个进程的收尾方法:直接发 SIGTERM(Windows 维持各后端原来的关闭方式),
// 进程退出就返回;ctx 结束时强杀并返回。收尾已经开始时当场按收尾的 ctx 调起它。
func (l *Lease) Started(terminate func(context.Context)) {
	if l == nil || terminate == nil {
		return
	}
	r := l.reg
	r.mu.Lock()
	defer r.mu.Unlock()
	l.terminate = terminate
	if _, live := r.leases[l]; live && r.ctx != nil {
		l.launchLocked(r.ctx)
	}
}

// Exited 在进程退出(或最终没起来)后撤销登记。重复调用无害。
func (l *Lease) Exited() {
	if l == nil {
		return
	}
	r := l.reg
	r.mu.Lock()
	delete(r.leases, l)
	r.mu.Unlock()
	l.settle()
}

func (l *Lease) settle() { l.settleOnce.Do(func() { close(l.settled) }) }

// launchLocked 在 reg.mu 下调起收尾,每个进程只调一次。
func (l *Lease) launchLocked(ctx context.Context) {
	if l.terminate == nil || l.running != nil {
		return
	}
	running := make(chan struct{})
	l.running = running
	terminate := l.terminate
	go func() {
		defer close(running)
		defer l.settle()
		terminate(ctx)
	}()
}

// BeginShutdown 开始收尾:此后不再启动新的 agent 进程。可重复调用。
func BeginShutdown() { defaultRegistry.begin() }

// ShuttingDown 报告收尾是否已经开始。
func ShuttingDown() bool { return defaultRegistry.shuttingDown() }

// TerminateAll 同时收尾所有登记过的 agent 进程:一起调起各自的收尾方法,全部退出就返回。
// ctx 是所有进程共用的时限 —— 到期时各收尾方法强杀还没退出的进程,TerminateAll 等这些
// 强杀发完再返回;还在启动、到期仍没起来的进程不再等,它们起来时当场强杀。
//
// 会先 BeginShutdown。没有进程时立刻返回。
func TerminateAll(ctx context.Context) { defaultRegistry.terminateAll(ctx) }

// ResetShutdownForTest 撤销「收尾已经开始」并清空登记表,让同一个测试进程里后面的用例
// 从干净的状态开始(前面用例起过却没 Wait 的进程不会被后面的收尾等)。仅供单测使用。
func ResetShutdownForTest() { defaultRegistry.reset() }

var defaultRegistry = &registry{leases: map[*Lease]struct{}{}}

type registry struct {
	mu       sync.Mutex
	shutting bool
	// ctx 是正在进行(或已经结束)的那次收尾的时限;收尾开始后才起来的进程按它收尾。
	ctx    context.Context
	leases map[*Lease]struct{}
}

func (r *registry) admit() (*Lease, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shutting {
		return nil, ErrShuttingDown
	}
	l := &Lease{reg: r, settled: make(chan struct{})}
	r.leases[l] = struct{}{}
	return l, nil
}

func (r *registry) begin() {
	r.mu.Lock()
	r.shutting = true
	r.mu.Unlock()
}

func (r *registry) shuttingDown() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shutting
}

func (r *registry) reset() {
	r.mu.Lock()
	r.shutting = false
	r.ctx = nil
	r.leases = map[*Lease]struct{}{}
	r.mu.Unlock()
}

func (r *registry) terminateAll(ctx context.Context) {
	r.mu.Lock()
	r.shutting = true
	r.ctx = ctx
	leases := make([]*Lease, 0, len(r.leases))
	for l := range r.leases {
		leases = append(leases, l)
		l.launchLocked(ctx)
	}
	r.mu.Unlock()
	for _, l := range leases {
		select {
		case <-l.settled:
			continue
		case <-ctx.Done():
		}
		// 到期了:已经在收尾的进程要等它的强杀发完,否则宿主紧接着退出会把它留下。
		r.mu.Lock()
		running := l.running
		r.mu.Unlock()
		if running != nil {
			<-running
		}
	}
}

// commandTerminateLimit 是登记进收尾的进程收到 SIGTERM 后最多等的时长,与各后端平时
// 关闭的 5 秒一致;收尾共用的时限通常先到,到了就强杀。
const commandTerminateLimit = 5 * time.Second

// Run 跑一个短命的 agent CLI 命令(探测版本、列插件之类)并等它结束,把它纳入 agent 收尾:
// 收尾开始后拒绝启动(ErrShuttingDown);正在跑的随其他 agent 一起收到 SIGTERM,到时限强杀。
// 调用方 ctx 取消时强杀整棵进程树。cmd 的 stdio 由调用方设好。
func Run(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lease, err := Admit()
	if err != nil {
		return err
	}
	procattr.ApplyNoConsoleWindow(cmd)
	applyProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		lease.Exited()
		return err
	}
	h := &execHandle{cmd: cmd, lease: lease, exited: make(chan struct{})}
	lease.Started(h.shutdown)
	go func() {
		select {
		case <-ctx.Done():
			_ = h.Kill()
		case <-h.exited:
		}
	}()
	return h.Wait()
}
