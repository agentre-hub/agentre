package automation_svc

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
)

const schedulerTick = 15 * time.Second

// schedulerState 是调度器的生命周期状态。runCtx 同时是跟随器（follower）的生命周期：
// 取消调度器就停跟随，且不写任何终态。
type schedulerState struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	runCtx   context.Context
	loopDone chan struct{}
}

// lifetime 是跟随会话用的生命周期上下文：调度器在跑就用它的，否则用一个不会被请求
// 取消的上下文（手动运行的跟随要活过 Wails 调用）。
func (s *automationSvc) lifetime() context.Context {
	s.sched.mu.Lock()
	ctx := s.sched.runCtx
	s.sched.mu.Unlock()
	// 只有「从未启动过调度器」才用 background；停掉之后继续交回那个已取消的上下文，
	// 这样关停期间在途的触发不会留下会写终态的跟随器。
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// StartScheduler 启动调度：先把下次运行从「现在」重算（错过的定时点不补跑），恢复上一次
// 进程留下的未收尾记录，然后每 15 秒检查一次到点行。返回的 CancelFunc 停止 tick 与所有
// 跟随器，不写终态。
func (s *automationSvc) StartScheduler(parent context.Context) context.CancelFunc {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})

	s.sched.mu.Lock()
	prevCancel := s.sched.cancel
	prevDone := s.sched.loopDone
	s.sched.cancel = cancel
	s.sched.runCtx = ctx
	s.sched.loopDone = done
	s.sched.mu.Unlock()

	// 重复启动时先停掉上一个循环，避免两个 ticker 同时推进。
	if prevCancel != nil {
		prevCancel()
		if prevDone != nil {
			<-prevDone
		}
	}

	s.recomputeNextRuns(ctx)
	s.recoverRuns(ctx)

	go func() {
		defer close(done)
		ticker := time.NewTicker(schedulerTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.schedulerTick(ctx)
			}
		}
	}()
	// 调度器停了就不再防抖上报 / 拉收件箱：正在跑的那次请求跟着 ctx 收尾，留到下次启动补报。
	go func() {
		<-ctx.Done()
		s.stopReportTimer()
	}()
	return cancel
}

// schedulerTick 是调度器每个 15 秒 tick 只做的事:推进定时触发。账号侧的收件箱拉取与
// 运行记录上报**不在**这里重复跑 —— 它们由同步节奏(30 秒)、账号通道(重)连、推送信号与
// 改动后的防抖驱动，避免两个周期同时认领 / 上报。
func (s *automationSvc) schedulerTick(ctx context.Context) {
	s.tick(ctx)
}

// recomputeNextRuns 从「现在」重算每一条的后次运行：关掉定时的折成 0，错过的点不补。
func (s *automationSvc) recomputeNextRuns(ctx context.Context) {
	if automation_repo.Automation() == nil {
		return
	}
	rows, err := automation_repo.Automation().List(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.recomputeNextRuns: list automations failed", zap.Error(err))
		return
	}
	now := s.clock.Now()
	for _, a := range rows {
		if ctx.Err() != nil {
			return
		}
		next := nextRunOf(a, now)
		if next == a.NextRunAt {
			continue
		}
		if err := automation_repo.Automation().UpdateNextRunAt(ctx, a.ID, next); err != nil {
			logger.Ctx(ctx).Warn("automation_svc.recomputeNextRuns: update next run failed",
				zap.Int64("automationId", a.ID), zap.Error(err))
		}
	}
}

// recoverRuns 接上一次进程留下的记录：运行中 / 等你处理的继续跟会话，会话没了收为出错；
// 排队中的在它的自动化没有进行中的运行后按顺序开始。
func (s *automationSvc) recoverRuns(ctx context.Context) {
	if automation_repo.AutomationRun() == nil {
		return
	}
	rows, err := automation_repo.AutomationRun().ListUnfinished(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.recoverRuns: list unfinished failed", zap.Error(err))
		return
	}
	active := map[int64]bool{}
	queued := make([]*automation_entity.AutomationRun, 0)
	for _, run := range rows {
		switch run.RunStatus {
		case automation_entity.RunStatusRunning, automation_entity.RunStatusWaiting:
			if s.resumeRun(ctx, run) {
				active[run.AutomationID] = true
			}
		case automation_entity.RunStatusQueued:
			queued = append(queued, run)
		}
	}
	for _, run := range queued {
		if active[run.AutomationID] {
			continue // 等那条运行收尾时，finishRun 会接着启动它
		}
		active[run.AutomationID] = true
		go s.startQueuedRun(ctx, run.AutomationID, run.ID)
	}
}

// resumeRun 继续跟随一条上一次留下的运行；返回它是否仍然活着（会由跟随器收尾）。
func (s *automationSvc) resumeRun(ctx context.Context, run *automation_entity.AutomationRun) bool {
	goneReason := i18n.T(ctx, code.AutomationSessionGone)
	if s.watcher == nil {
		logger.Ctx(ctx).Error("automation_svc.recoverRuns: SessionWatcher is not configured",
			zap.Int64("automationId", run.AutomationID), zap.Int64("runId", run.ID))
		return true // 记录仍未收尾：它的排队记录不能抢跑
	}
	if run.SessionID <= 0 {
		// 记录写着运行中却没有会话（派发中途崩溃）：收为出错，不能再开一轮。
		s.finishRun(ctx, run, SessionState{Phase: SessionPhaseFailed, Error: goneReason})
		return false
	}
	outcome, err := s.watcher.Resume(ctx, run.SessionID)
	if errors.Is(err, ErrSessionGone) {
		s.finishRun(ctx, run, SessionState{Phase: SessionPhaseFailed, Error: goneReason})
		return false
	}
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.recoverRuns: resume session failed",
			zap.Int64("automationId", run.AutomationID), zap.Int64("sessionId", run.SessionID), zap.Error(err))
		return true // 记录仍未收尾：留给下一次启动再试
	}
	if outcome == nil {
		logger.Ctx(ctx).Warn("automation_svc.recoverRuns: empty session outcome",
			zap.Int64("automationId", run.AutomationID), zap.Int64("sessionId", run.SessionID))
		return true
	}
	go s.follow(ctx, run, outcome)
	return true
}

// startOrphanQueued 找到没有运行中 / 等你处理记录挡着的排队记录并重新开始它们。
// startQueuedRun 会在锁里再次确认状态，所以重复调用不会启动两次。
func (s *automationSvc) startOrphanQueued(ctx context.Context) {
	rows, err := automation_repo.AutomationRun().ListUnfinished(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.startOrphanQueued: list unfinished failed", zap.Error(err))
		return
	}
	active := map[int64]bool{}
	queued := make([]*automation_entity.AutomationRun, 0)
	for _, run := range rows {
		switch run.RunStatus {
		case automation_entity.RunStatusRunning, automation_entity.RunStatusWaiting:
			active[run.AutomationID] = true
		case automation_entity.RunStatusQueued:
			queued = append(queued, run)
		}
	}
	for _, run := range queued {
		if active[run.AutomationID] {
			continue
		}
		active[run.AutomationID] = true
		go s.startQueuedRun(ctx, run.AutomationID, run.ID)
	}
}

// tick 检查到点行：先推进 next_run_at（避免同一行被连续两轮抢到），再在后台触发。
// 执行设备是别的机器时只推进不触发；一次数据库错误只影响这一轮。
func (s *automationSvc) tick(ctx context.Context) {
	if automation_repo.Automation() == nil || automation_repo.AutomationRun() == nil {
		return
	}
	// 先补齐「没有在跑的运行挡着」的排队记录：上一次开始可能因为数据库错误失败并一直
	// 留在排队中，不能让这条自动化等到下次启动。
	s.startOrphanQueued(ctx)
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.tick: load device identity failed", zap.Error(err))
		return
	}
	now := s.clock.Now()
	due, err := automation_repo.Automation().ListDue(ctx, now)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.tick: list due automations failed", zap.Error(err))
		return
	}
	for _, a := range due {
		if ctx.Err() != nil {
			return
		}
		next := nextRunOf(a, now)
		if err := automation_repo.Automation().UpdateNextRunAt(ctx, a.ID, next); err != nil {
			logger.Ctx(ctx).Warn("automation_svc.tick: advance next run failed",
				zap.Int64("automationId", a.ID), zap.Error(err))
			continue
		}
		if !isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
			continue // 别的机器负责触发这一条，这里只把时间推过去
		}
		a.NextRunAt = next
		go func(id int64) {
			if _, err := s.Trigger(ctx, &TriggerRequest{AutomationID: id, Source: automation_entity.TriggerSchedule}); err != nil {
				logger.Ctx(ctx).Warn("automation_svc.tick: trigger automation failed",
					zap.Int64("automationId", id), zap.Error(err))
			}
		}(a.ID)
	}
}
