package agentruntime

import "github.com/agentre-hub/agentre/internal/pkg/bgwork"

// BackgroundWork 是一个 agent 进程此刻仍在跑的后台工作(规格 2026-12-22),总是完整的当前值。
type BackgroundWork struct {
	// ProcessID 是报出它的本机进程:同一会话换过进程时,各进程互不覆盖。远程会话为 0,由
	// 执行端合计。
	ProcessID ProcessID
	bgwork.Counts
}

// BackgroundWorkSource 由「主对话那一轮结束后仍可能有工作在跑」的 runtime 实现。所有工作都
// 在轮内跑完的 runtime(如 Pi)不实现它。
//
// ObserveBackgroundWork 登记会话当前进程的观察者(每个进程只留最后登记的那个),交回会话此刻
// 有没有这样的进程。约定,由 backgroundworktest 对每个实现各跑一遍:
//
//   - 登记时立刻收到当前值,之后每次变化都收到**完整**的当前值,不是增减;
//   - 进程退出时收到零值,此后不再有;
//   - 有工作在跑的进程不被空闲清扫回收。
//
// onChange 在读进程输出的 goroutine 里同步调用,不得阻塞。同步是有意的:一轮的终态交到宿主
// 手里时,在它之前的变化一定已经交到了。
type BackgroundWorkSource interface {
	ObserveBackgroundWork(sessionID int64, onChange func(BackgroundWork)) bool
}
