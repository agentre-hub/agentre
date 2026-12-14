package cliprocess

import (
	"context"
	"os"
	"strings"
	"time"
)

// Terminable 是 TerminateGracefully 需要的最小能力:投递优雅关闭信号与强杀。调用方
// 手里只有一个 *os.Process、没有整份 Handle 时也用它收尾。
type Terminable interface {
	Signal(os.Signal) error
	Kill() error
}

// TerminateGracefully 让 h 对应的 CLI 进程有机会自己收尾:先发优雅信号(Unix 上是
// SIGTERM,Windows 没有对应物,沿用原来的 os.Interrupt,投不出去也无妨),等 exited
// 关闭;limit 到了还没退出就强杀整棵进程树。
//
// exited 由调用方在 Wait 返回后关闭。进程已经退出时不再发任何信号,提前退出立刻返回,
// 所以重复调用没有额外效果。limit <= 0 表示发完信号立刻强杀。ctx 取消同样直接强杀。
// 返回 true 表示最终动用了强杀。
func TerminateGracefully(ctx context.Context, h Terminable, exited <-chan struct{}, limit time.Duration) (forced bool) {
	select {
	case <-exited:
		return false
	default:
	}
	_ = h.Signal(gracefulSignal)
	if limit > 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		select {
		case <-exited:
			return false
		case <-timer.C:
		case <-ctx.Done():
		}
	} else {
		select {
		case <-exited:
			return false
		default:
		}
	}
	_ = h.Kill()
	return true
}

// IsSIGTERMExit 判断 Wait 的错误是否「死于 SIGTERM」:这是我们自己发的优雅关闭,不是
// 失败。SIGKILL(强杀)和普通退出码不算。
func IsSIGTERMExit(err error) bool {
	return err != nil && strings.TrimSpace(err.Error()) == "signal: terminated"
}
