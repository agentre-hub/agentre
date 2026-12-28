// Package webkitgpu 清理被 WebKit 放弃、却没有真正退出的 GPU 进程。
//
// macOS 上 WebKit 判定 GPU 进程无响应后会终止它，但终止可能失败：WebKit 当它已经退出，
// 进程其实还挂着，于是新的 GPU 进程起不来，窗口一直是黑的。杀掉挂着的那个，WebKit 会自己
// 拉起新进程，页面不用刷新。
package webkitgpu

import (
	"context"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

const (
	checkInterval = 5 * time.Second
	killWindow    = 5 * time.Minute
	maxKills      = 3
)

// Process 是一个 GPU 进程；带上启动时间，PID 被复用时不会认错。
type Process struct {
	PID     int
	StartMs int64
}

type host interface {
	// TrustedPID 是 WebKit 当前认的 GPU 进程，0 表示它认为没有；读不到时 ok 为 false。
	TrustedPID() (pid int, ok bool)
	// LiveProcesses 是本应用名下实际活着的 GPU 进程。
	LiveProcesses() ([]Process, error)
	// Kill 强杀 p；p 已经不在（或 PID 已换人）时什么也不做。
	Kill(p Process) error
}

type watchdog struct {
	host     host
	suspects map[Process]bool // 上一次检查时已被 WebKit 放弃的进程
	kills    []time.Time      // killWindow 之内的强杀时刻
	gaveUp   bool             // 次数用完已记过日志
}

func newWatchdog(h host) *watchdog { return &watchdog{host: h} }

// Run 定期检查，直到 ctx 结束。当前平台或启动方式不适用时立即返回。
func Run(ctx context.Context) {
	h, err := newHost()
	if err != nil {
		logger.Ctx(ctx).Info("webkitgpu.Run: watchdog disabled", zap.Error(err))
		return
	}
	if h == nil {
		return
	}
	logger.Ctx(ctx).Info("webkitgpu.Run: watchdog started")
	w := newWatchdog(h)
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			w.check(ctx, now)
		}
	}
}

// check 强杀连续两次检查都活着、却不是 WebKit 当前所认的 GPU 进程。只看一次会误伤正在正常
// 退出或刚启动、WebKit 还没登记的进程。
func (w *watchdog) check(ctx context.Context, now time.Time) {
	previous := w.suspects
	w.suspects = nil

	live, err := w.host.LiveProcesses()
	if err != nil {
		logger.Ctx(ctx).Debug("webkitgpu.check: list gpu processes failed", zap.Error(err))
		return
	}
	if len(live) == 0 {
		return
	}
	trusted, ok := w.host.TrustedPID()
	if !ok {
		return
	}

	w.suspects = make(map[Process]bool, len(live))
	for _, p := range live {
		if p.PID == trusted {
			continue
		}
		w.suspects[p] = true
		if previous[p] {
			w.kill(ctx, now, p, trusted)
		}
	}
}

// kill 在次数限制之内强杀 p：新进程可能一起来就又卡死，不能无休止地重启它。
func (w *watchdog) kill(ctx context.Context, now time.Time, p Process, trusted int) {
	w.kills = slices.DeleteFunc(w.kills, func(at time.Time) bool { return now.Sub(at) >= killWindow })
	if len(w.kills) >= maxKills {
		if !w.gaveUp {
			w.gaveUp = true
			logger.Ctx(ctx).Error("webkitgpu.kill: gpu process keeps hanging, giving up for now",
				zap.Int("pid", p.PID), zap.Int("kills", len(w.kills)), zap.Duration("window", killWindow))
		}
		return
	}
	w.gaveUp = false
	w.kills = append(w.kills, now)

	fields := []zap.Field{
		zap.Int("pid", p.PID),
		zap.Time("processStartedAt", time.UnixMilli(p.StartMs)),
		zap.Int("trustedPid", trusted),
	}
	if err := w.host.Kill(p); err != nil {
		logger.Ctx(ctx).Warn("webkitgpu.kill: kill abandoned gpu process failed", append(fields, zap.Error(err))...)
		return
	}
	logger.Ctx(ctx).Warn("webkitgpu.kill: killed abandoned gpu process", fields...)
}
