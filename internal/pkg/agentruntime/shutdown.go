package agentruntime

import (
	"context"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// ShutdownTimeout 是退出应用 / 停止 agentred 时结束 agent 的时限,所有 agent 共用,
// 不逐个累加:全部退出就立刻返回,满时限仍没退出的强杀。
const ShutdownTimeout = 5 * time.Second

// BeginShutdown 开始收尾:此后 AdmitTurn 拒绝新轮次,起 agent 进程的地方拒绝起进程。
// 已经过了检查、正在启动的进程不受影响,它们起来后由 ShutdownAll 一并结束。可重复调用。
func BeginShutdown() { cliprocess.BeginShutdown() }

// AdmitTurn 在开一个新轮次(用户消息、排队消息、自动接续轮、其他设备发来的消息)之前
// 调用;收尾开始后返回 ErrShuttingDown。
func AdmitTurn() error {
	if cliprocess.ShuttingDown() {
		return ErrShuttingDown
	}
	return nil
}

// terminator 是池条目可选实现的直接收尾口:跳过「关 stdin、等 3 秒」,立刻 SIGTERM,
// ctx 结束时强杀。Claude 与 ACP 的条目实现了它;没实现的条目(Codex / Pi)平时关闭
// 本来就直接 SIGTERM,收尾时走 Close。
type terminator interface {
	Terminate(ctx context.Context) error
}

// ShutdownAll 结束本机所有 agent,给退出应用和停止 agentred 用。
//
// 先 BeginShutdown,然后同时做三件事,共用一个时限(ShutdownTimeout,ctx 更早到期时取 ctx):
//   - 本机每个 agent CLI 进程直接收到 SIGTERM —— 池里的、按需启动的、一次性的、查模型的、
//     探测的,以及收尾开始时正在启动的(见 cliprocess.TerminateAll);
//   - 池里的常驻会话走直接收尾,顺带清掉会话级登记;
//   - 每个认领了 AllSessionsCloser 的后端收掉自己的会话(网关后端只断开连接)。
//
// 全部结束就立刻返回;到时限时还没退出的进程被强杀,等这些强杀发完后返回,不再等
// 迟迟不返回的后端。没有 agent 时立刻返回。
func ShutdownAll(ctx context.Context) {
	BeginShutdown()
	ctx, cancel := context.WithTimeout(ctx, ShutdownTimeout)
	defer cancel()

	processes := make(chan struct{})
	go func() {
		defer close(processes)
		cliprocess.TerminateAll(ctx)
	}()

	var sessions sync.WaitGroup
	for _, entry := range defaultCLISessionPool.drainAll() {
		sessions.Go(func() { terminateEntry(ctx, entry) })
	}
	sessions.Go(func() { CloseAllSessionsEverywhere(ctx) })
	sessionsDone := make(chan struct{})
	go func() {
		sessions.Wait()
		close(sessionsDone)
	}()

	select {
	case <-sessionsDone:
	case <-ctx.Done():
	}
	<-processes
}

// terminateEntry 直接收尾一个池条目,时限到了还没收完就硬杀(认领 ctxKiller 的条目)。
func terminateEntry(ctx context.Context, entry ctxCloser) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if t, ok := entry.(terminator); ok {
			_ = t.Terminate(ctx)
			return
		}
		_ = entry.Close(ctx)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		if killer, ok := entry.(ctxKiller); ok {
			_ = killer.Kill(context.Background())
		}
	}
}
