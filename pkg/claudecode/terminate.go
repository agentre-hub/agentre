package claudecode

import (
	"bytes"
	"context"
	"io"
	"os"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// 关闭 CLI 子进程的两段时限:平时关闭先关 stdin、等 closeStdinWait 让 CLI 自己退出;
// 还没退出就发 SIGTERM,再等最多 terminateWait,仍没退出才强杀整个进程组。真实进程的单测会覆写它们。
var (
	closeStdinWait = 3 * time.Second
	terminateWait  = 5 * time.Second
)

// shutdown 结束子进程并等它退出,是所有关闭路径(会话、一次性 Stream、模型查询、取消的
// 启动)的唯一实现。
//
// viaStdin=true 是平时关闭:先关 stdin,等 closeStdinWait;没退出再 SIGTERM。
// viaStdin=false 是退出流程用的直接收尾:跳过 stdin 那一步,立刻 SIGTERM。
// SIGTERM 之后最多等 terminateWait,仍没退出就强杀整个进程组。
//
// 进程提前退出就立刻结束等待、不再发信号;SIGTERM 这一步对一个进程只做一次,并发或
// 重复调用都等同一次收尾。ctx 结束时不再等,直接强杀。
//
// Windows 没有 SIGTERM:平时关闭维持原来的「关 stdin → 等 3 秒 → 强杀」;直接收尾也先关
// stdin,再最多等 terminateWait。
func (p *process) shutdown(ctx context.Context, viaStdin bool) error {
	stdinWait, termWait := closeStdinWait, terminateWait
	if viaStdin || cliprocess.GracefulCloseClosesStdin {
		p.closeStdin()
	}
	if viaStdin {
		timer := time.NewTimer(stdinWait)
		select {
		case <-p.exit:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if cliprocess.GracefulCloseClosesStdin {
			termWait = 0
		}
	}
	p.termOnce.Do(func() {
		// 先置位再发信号:reaper 据此把随后的 SIGTERM 退出当作有意的关闭。
		p.terminating.Store(true)
		cliprocess.TerminateGracefully(ctx, processHandle{p}, p.exit, termWait)
	})
	select {
	case <-p.exit:
		return p.exitErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *process) closeStdin() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
}

// discardStdout 在没人读 stdout 时把它读空:转发 goroutine 写的是无缓冲的 io.Pipe,
// 没人读它就卡住,进程退出也等不到 exit。
func (p *process) discardStdout() {
	if p.stdout == nil {
		return
	}
	go func() { _, _ = io.Copy(io.Discard, p.stdout) }()
}

// processHandle 把 *process 适配成 cliprocess.Handle,供 TerminateGracefully 发信号和强杀。
type processHandle struct{ p *process }

func (h processHandle) Stdin() io.Writer  { return h.p.stdin }
func (h processHandle) Stdout() io.Reader { return h.p.stdout }

// Stderr:stderr 由 process 自己收进有界缓冲,不再单独交出。
func (h processHandle) Stderr() io.Reader { return bytes.NewReader(nil) }
func (h processHandle) Wait() error {
	<-h.p.exit
	return h.p.exitErr
}
func (h processHandle) Kill() error                { h.p.kill(); return nil }
func (h processHandle) Signal(sig os.Signal) error { return h.p.signal(sig) }

// Terminate 直接收尾:不经「关 stdin、等 3 秒」那一步,立刻发 SIGTERM,最多等 5 秒,
// 仍没退出就强杀整个进程组。给退出应用、停止 agentred 这类所有 agent 共用一个时限的
// 收尾用;平时关闭用 Close。与 Close 并发或重复调用时 SIGTERM 只发一次。
func (s *Session) Terminate(ctx context.Context) error {
	s.stdinMu.Lock()
	s.closed = true
	s.stdinMu.Unlock()
	defer s.removeSettings()
	return s.proc.shutdown(ctx, false)
}
