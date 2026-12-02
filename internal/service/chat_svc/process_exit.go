package chat_svc

import (
	"context"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// 本机 agent 进程退出时的收尾(规格 2026-12-01「什么时候处理」→ agent 进程退出时;问题 8)。
//
// 正常关闭、崩溃和被强杀都一样:进程退出、它交给宿主的那几类流都交完(ProcessExitSource.Done),
// 而且宿主对这个进程的每一份消费(一轮用户轮的收尾、自主续轮 / 后台活动 watcher)都处理完
// 之后,才把它仍然拥有的、没有结果的卡按「任务的最终状态」收尾。新进程接手的卡不动(归属在
// taskowner 里判断,与写入原子);不知道归谁的卡留到下次启动;中断一轮而进程还在时什么都不做。

// processExitTracker 记每个进程(会话 + 进程)还有几份消费没处理完。零值可用。
type processExitTracker struct {
	mu      sync.Mutex
	entries map[processWatcherKey]*processExitEntry
}

type processExitEntry struct {
	holds int
	// idle 在 holds 归零时关闭;再有消费登记时换一个新的。
	idle chan struct{}
}

// hold 给 key 登记一份消费,交回它所在的条目;isNew 表示条目是这次新建的(调用方要为它起
// 一个等退出的 goroutine)。
func (t *processExitTracker) hold(key processWatcherKey) (e *processExitEntry, isNew bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = map[processWatcherKey]*processExitEntry{}
	}
	e, ok := t.entries[key]
	if !ok {
		e = &processExitEntry{}
		t.entries[key] = e
	}
	e.holdLocked()
	return e, !ok
}

// holdExisting 只在 key 已有条目时登记一份消费(watcher 由已登记的用户轮带起来),否则什么都
// 不做。交回的函数撤销这份登记,重复调用只算一次。
func (t *processExitTracker) holdExisting(key processWatcherKey) func() {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[key]
	if !ok {
		return func() {}
	}
	e.holdLocked()
	return t.releaser(e)
}

func (e *processExitEntry) holdLocked() {
	if e.holds == 0 {
		e.idle = make(chan struct{})
	}
	e.holds++
}

func (t *processExitTracker) releaser(e *processExitEntry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			e.holds--
			if e.holds == 0 {
				close(e.idle)
			}
		})
	}
}

// waitIdle 等 e 上的消费全部处理完,随即把条目摘出表:此后再登记的消费(一轮在这次收尾之后
// 才开始处理)会建新条目、各自再收尾一次。
func (t *processExitTracker) waitIdle(key processWatcherKey, e *processExitEntry) {
	for {
		t.mu.Lock()
		if e.holds == 0 {
			if t.entries[key] == e {
				delete(t.entries, key)
			}
			t.mu.Unlock()
			return
		}
		idle := e.idle
		t.mu.Unlock()
		<-idle
	}
}

// watchProcessExit 登记这一轮对进程 src 的一份消费,交回处理完时要调的函数;这个进程还没有
// 人等它退出时,起一个 goroutine 等:进程退出、streams 这几类流交完、登记的消费都处理完,
// 就收尾它的任务。src 为 nil(runner 不报进程)或会话 id 无效时什么都不做。
func (s *chatSvc) watchProcessExit(sessionID int64, src *agentruntime.ProcessExitSource, streams ...agentruntime.ProcessStream) func() {
	if sessionID <= 0 || src == nil || src.ProcessID() == 0 {
		return func() {}
	}
	key := processWatcherKey{sessionID: sessionID, pid: src.ProcessID()}
	e, isNew := s.processExits.hold(key)
	if isNew {
		done := src.Done(streams...)
		go func() {
			<-done
			s.processExits.waitIdle(key, e)
			s.settleExitedProcess(context.Background(), sessionID, key.pid)
		}()
	}
	return s.processExits.releaser(e)
}

// holdProcess 让进程 pid 的一份流消费(自主续轮 / 后台活动 watcher)推迟它的退出收尾,直到
// 交回的函数被调用。这个进程没有人在等它退出时(runner 不报进程)什么都不做。
func (s *chatSvc) holdProcess(sessionID int64, pid agentruntime.ProcessID) func() {
	if sessionID <= 0 || pid == 0 {
		return func() {}
	}
	return s.processExits.holdExisting(processWatcherKey{sessionID: sessionID, pid: pid})
}

// settleExitedProcess 收尾已退出的进程 pid 在会话里仍拥有的、没有结果的卡(settleCard:子代理
// 已停止,命令与认不出的任务结果未知;改过的卡更新已打开的界面、后台运行标记,并以新的持久
// 序号发给对端),然后忘掉它的归属、清走它名下的后台运行标记。
//
// 退出应用的收尾已经开始时什么都不做:不与收尾抢数据库,卡留给下次启动清理。
func (s *chatSvc) settleExitedProcess(ctx context.Context, sessionID int64, pid agentruntime.ProcessID) {
	if agentruntime.AdmitTurn() != nil {
		logger.Ctx(ctx).Info("chat_svc.settleExitedProcess: app is shutting down; cards left for next startup",
			zap.Int64("sessionId", sessionID), zap.Uint64("processId", uint64(pid)))
		return
	}
	defer func() {
		s.taskOwners.Release(pid)
		s.clearProcessBgRunning(sessionID, pid)
	}()
	cards, err := transcript_repo.Message().ListUnfinishedNativeCards(ctx, time.Now())
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.settleExitedProcess: list unfinished cards failed; cards left for next startup",
			zap.Int64("sessionId", sessionID), zap.Uint64("processId", uint64(pid)), zap.Error(err))
		return
	}
	settled := 0
	for _, c := range cards {
		if c.SessionID != sessionID {
			continue
		}
		if agentruntime.AdmitTurn() != nil {
			logger.Ctx(ctx).Info("chat_svc.settleExitedProcess: app is shutting down; remaining cards left for next startup",
				zap.Int64("sessionId", sessionID), zap.Uint64("processId", uint64(pid)))
			return
		}
		changed := false
		_, err := s.taskOwners.WriteIfOwned(taskowner.KeyFor(c.SessionID, c.TaskID, c.ToolCallID), pid, func() error {
			var err error
			changed, err = s.settleCard(ctx, c.SessionID, c.ToolCallID)
			return err
		})
		if err != nil {
			logger.Ctx(ctx).Warn("chat_svc.settleExitedProcess: settle card failed; left for next startup",
				zap.Int64("sessionId", sessionID), zap.Uint64("processId", uint64(pid)),
				zap.String("toolUseId", c.ToolCallID), zap.String("taskId", c.TaskID), zap.Error(err))
			continue
		}
		if changed {
			settled++
		}
	}
	logger.Ctx(ctx).Info("chat_svc.settleExitedProcess: settled cards of an exited agent process",
		zap.Int64("sessionId", sessionID), zap.Uint64("processId", uint64(pid)), zap.Int("settled", settled))
}
