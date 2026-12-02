package handlers

import (
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
)

// agentred 上本机 agent 进程退出时的收尾(规格 2026-12-01「什么时候处理」→ agentred 的 agent
// 退出时)。与桌面端 chat_svc/process_exit.go 同一条路:
//
// 正常关闭、崩溃和被强杀都一样:进程退出、它交给 agentred 的用户轮与自主续轮流都交完
// (ProcessExitSource.Done),而且 agentred 对这个进程的每一份消费(一轮 fanout 的收尾、自主续轮
// 的转发)都处理完之后,才把它仍然拥有的、没有结果的卡按「任务的最终状态」收尾(CardSettler:
// 落库、取新的持久序号、推给此刻在线的对端 —— 发起它的那条连接不在了也照样取号)。新进程接手的
// 卡不动(归属在 taskowner 里判断,与写入原子);不知道归谁的卡留到下次启动;agentred 正在停止时
// 什么都不做(与停止不抢库,下次启动清理)。agentred 不消费 SubagentActivity,不等它。

// AgentProcesses 是 Daemon 级的本机 agent 进程账,零值可用,可并发使用:
//   - 任务归属表:每轮的 TurnContext 带上它,开始帧按它认领任务;进程退出、点停止时按它判断
//     能不能收尾一张卡。
//   - 每个进程(会话 + 进程)还有几份消费没处理完:都处理完、进程又已退出,才收尾它的卡。
//   - 每个进程的自主续轮转发去重:新进程可能在旧进程收尾时就起来,两个进程的流都要有人转发。
//
// 它必须 Daemon 级:RuntimeHandlers 每条连接一份,而进程与它的流活过发起它的那条连接,停止也
// 常落在另一条连接上。
type AgentProcesses struct {
	owners taskowner.Registry

	mu sync.Mutex
	// exits 记每个进程还有几份消费没处理完(见 processHolds)。
	exits map[processKey]*processHolds
	// autoSubs 是在转发自主续轮的进程;转发协程在那条流关闭时退出并摘掉这一格。
	autoSubs map[processKey]struct{}
	// watchers 数还在等进程退出、或正在收尾的协程,让测试在换掉全局 logger 之前等它们收场。
	watchers sync.WaitGroup
}

// processKey 是一个进程在一条会话上的流(pid 为 0:runtime 不报进程身份,一条会话只有一个)。
// rid 是 backend 会话键(runtimeSessionID),也是归属表里这条会话的键。
type processKey struct {
	rid int64
	pid agentruntime.ProcessID
}

type processHolds struct {
	holds int
	// idle 在 holds 归零时关闭;再有消费登记时换一个新的。
	idle chan struct{}
}

// hold 给 key 登记一份消费;isNew 表示条目是这次新建的(调用方要为它起一个等退出的协程)。
// existingOnly 时只在条目已存在时登记(自主续轮由已登记的那一轮带起来),否则交回 nil。
func (p *AgentProcesses) hold(key processKey, existingOnly bool) (e *processHolds, isNew bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.exits[key]
	if !ok {
		if existingOnly {
			return nil, false
		}
		if p.exits == nil {
			p.exits = map[processKey]*processHolds{}
		}
		e = &processHolds{}
		p.exits[key] = e
	}
	if e.holds == 0 {
		e.idle = make(chan struct{})
	}
	e.holds++
	return e, !ok
}

// releaser 交回撤销 e 上一份登记的函数,重复调用只算一次。
func (p *AgentProcesses) releaser(e *processHolds) func() {
	if e == nil {
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			e.holds--
			if e.holds == 0 {
				close(e.idle)
			}
		})
	}
}

// waitIdle 等 e 上的消费全部处理完,随即把条目摘出表:此后再登记的消费(一轮在这次收尾之后
// 才开始处理)建新条目、各自再收尾一次。
func (p *AgentProcesses) waitIdle(key processKey, e *processHolds) {
	for {
		p.mu.Lock()
		if e.holds == 0 {
			if p.exits[key] == e {
				delete(p.exits, key)
			}
			p.mu.Unlock()
			return
		}
		idle := e.idle
		p.mu.Unlock()
		<-idle
	}
}

// subscribeAutonomous 占下 key 的自主续轮转发;已有协程在转发时交回 false。
func (p *AgentProcesses) subscribeAutonomous(key processKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.autoSubs[key]; ok {
		return false
	}
	if p.autoSubs == nil {
		p.autoSubs = map[processKey]struct{}{}
	}
	p.autoSubs[key] = struct{}{}
	return true
}

func (p *AgentProcesses) unsubscribeAutonomous(key processKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.autoSubs, key)
}

// processIDOf 是跑这一轮的本机 agent 进程;runtime 不报时为 0。
func processIDOf(result *agentruntime.RunResult) agentruntime.ProcessID {
	if result == nil {
		return 0
	}
	return result.ProcessID
}

// watchProcessExit 把这一轮登记成跑它的进程的一份消费,交回这一轮处理完时要调的函数;这个
// 进程还没有人等它退出时,起一个协程等:进程退出、用户轮与自主续轮流都交完、登记的消费都处理
// 完,就收尾它的卡。runtime 不报进程时什么都不做。
//
// 必须先于这一轮的 fanout 与自主续轮转发登记:转发的那份消费挂在这里建出的条目上。
func (h *RuntimeHandlers) watchProcessExit(em *sessionEmitter, result *agentruntime.RunResult) func() {
	if result == nil || result.ProcessExit == nil || result.ProcessExit.ProcessID() == 0 || em.rid == 0 {
		return func() {}
	}
	src := result.ProcessExit
	key := processKey{rid: em.rid, pid: src.ProcessID()}
	e, isNew := h.procs.hold(key, false)
	if isNew {
		done := src.Done(agentruntime.ProcessStreamTurns, agentruntime.ProcessStreamAutonomousTurns)
		h.procs.watchers.Add(1)
		go func() {
			defer h.procs.watchers.Done()
			<-done
			h.procs.waitIdle(key, e)
			h.settleExitedProcess(em, key.pid)
		}()
	}
	return h.procs.releaser(e)
}

// settleExitedProcess 收尾已退出的进程 pid 在这条对话里仍拥有的、没有结果的卡(CardSettler:子代理
// 已停止,命令与认不出的任务结果未知;改过的卡取新的持久序号,推给此刻在线的对端),然后忘掉它的
// 归属。
//
// agentred 的停止已经开始时什么都不做:不与停止抢数据库,卡留给下次启动清理。
func (h *RuntimeHandlers) settleExitedProcess(em *sessionEmitter, pid agentruntime.ProcessID) {
	ctx := em.ctx
	if agentruntime.AdmitTurn() != nil {
		logger.Ctx(ctx).Info("handlers.RuntimeHandlers.settleExitedProcess: agentred is stopping; cards left for next startup",
			zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)))
		return
	}
	defer h.procs.owners.Release(pid)
	if h.deps.OpenCards == nil || h.deps.CardSettle == nil || h.deps.SubagentCards == nil {
		return
	}
	cards, err := h.deps.OpenCards.ListUnfinishedSubagentCards(ctx, em.conversationID)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.settleExitedProcess: list unfinished cards failed; cards left for next startup",
			zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)), zap.Error(err))
		return
	}
	settler := CardSettler{
		Cards: h.deps.SubagentCards, Settler: h.deps.CardSettle, Transcript: h.deps.Transcript,
		Publish: func(frame wire.EventFrame) { em.emit(wire.NotifyEvent, &frame) },
	}
	settled := 0
	for _, c := range cards {
		if agentruntime.AdmitTurn() != nil {
			logger.Ctx(ctx).Info("handlers.RuntimeHandlers.settleExitedProcess: agentred is stopping; remaining cards left for next startup",
				zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)))
			return
		}
		changed := false
		_, err := h.procs.owners.WriteIfOwned(taskowner.KeyFor(em.rid, c.TaskID, c.ToolCallID), pid, func() error {
			var err error
			changed, err = settler.Settle(ctx, em.conversationID, c.ToolCallID)
			return err
		})
		if err != nil {
			logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.settleExitedProcess: settle card failed; left for next startup",
				zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)),
				zap.String("toolUseId", c.ToolCallID), zap.String("taskId", c.TaskID), zap.Error(err))
			continue
		}
		if changed {
			settled++
		}
	}
	logger.Ctx(ctx).Info("handlers.RuntimeHandlers.settleExitedProcess: settled cards of an exited agent process",
		zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)), zap.Int("settled", settled))
}
