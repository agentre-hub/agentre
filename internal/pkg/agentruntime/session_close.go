package agentruntime

import (
	"context"
	"sync"
)

// SessionCloser 是 runtime 可选实现的「会话释放口」:把某条 chat 会话在本机常驻的
// CLI 子进程放掉。没有常驻子进程的后端(builtin / remote)不实现它。
type SessionCloser interface {
	CloseSession(ctx context.Context, sessionID int64)
}

// CloseSessionEverywhere 让每个认领了释放口的已注册 runtime 释放这条会话。
//
// 会话删除时哪个后端在池里留着子进程,调用方并不知道(会话行已经没了),所以按注册表
// 广播而不是逐个后端硬写 —— 后者每加一个有常驻子进程的后端就会静默漏一处,漏掉的
// 表现是机器上多一个永不退出的 CLI。
func CloseSessionEverywhere(ctx context.Context, sessionID int64) {
	if sessionID <= 0 {
		return
	}
	for _, rt := range RegisteredRuntimes() {
		if closer, ok := rt.(SessionCloser); ok {
			closer.CloseSession(ctx, sessionID)
		}
	}
}

// AllSessionsCloser 是 runtime 可选实现的「批量收尾口」:把本机此刻还开着的会话全部
// 放掉。宿主关机时用(见 ShutdownAll)。
//
// 契约:ctx 是所有后端共用的时限,各后端被同时调用,实现要在 ctx 到期前返回。本机
// agent 进程和池里的会话由 ShutdownAll 直接结束,这里只需放掉后端自己持有的会话与登记;
// 网关后端只断开连接,远端任务由网关管理。
type AllSessionsCloser interface {
	CloseAllSessions(ctx context.Context)
}

// CloseAllSessionsEverywhere 同时让每个认领了批量收尾口的已注册 runtime 收掉自己的会话,
// 全部返回后返回。
//
// 只扫 CLISessionPool 不够:在飞那一轮的进程不一定在池里(pi 的 CloseAllSessions 收的
// 正是此刻在飞的每一轮),只扫池的收尾够不着它们,确认退出时在跑的那一轮直接变成
// 孤儿(它自带进程组,不会被宿主退出连坐)。并发而不是逐个调:时限由所有后端共用,
// 逐个调会让前面的后端吃掉后面的时间。
func CloseAllSessionsEverywhere(ctx context.Context) {
	var wg sync.WaitGroup
	for _, rt := range RegisteredRuntimes() {
		if closer, ok := rt.(AllSessionsCloser); ok {
			wg.Go(func() { closer.CloseAllSessions(ctx) })
		}
	}
	wg.Wait()
}
