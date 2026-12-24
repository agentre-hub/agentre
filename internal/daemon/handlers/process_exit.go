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
// 什么都不做(与停止不抢库,下次启动清理)。SubagentActivity 只取其中的用量(followProcessUsage),
// 与卡片无关,不等它。

// AgentProcesses 是 Daemon 级的本机 agent 进程账,零值可用,可并发使用:
//   - 任务归属表:每轮的 TurnContext 带上它,开始帧按它认领任务;进程退出、点停止时按它判断
//     能不能收尾一张卡。
//   - 每个进程(会话 + 进程)还有几份消费没处理完:都处理完、进程又已退出,才收尾它的卡
//     (与桌面端共用 agentruntime.ProcessHolds)。
//   - 每个进程的自主续轮转发、轮次之间用量的收取各自去重:新进程可能在旧进程收尾时就起来,两个
//     进程的流都要有人收。
//   - 每个进程花的 token 归谁(见 usageOwner):它自己起的活动没有请求可取归属。
//
// 它必须 Daemon 级:RuntimeHandlers 每条连接一份,而进程与它的流活过发起它的那条连接,停止也
// 常落在另一条连接上。
type AgentProcesses struct {
	owners taskowner.Registry

	// holds 记每个进程还有几份消费没处理完(见 agentruntime.ProcessHolds)。
	holds agentruntime.ProcessHolds[processKey]

	mu sync.Mutex
	// autoSubs 是在转发自主续轮的进程;转发协程在那条流关闭时退出并摘掉这一格。
	autoSubs map[processKey]struct{}
	// activitySubs 是在收轮次之间用量的进程,usageOwners 是它们花的 token 归谁。
	activitySubs map[processKey]struct{}
	usageOwners  map[processKey]*usageOwner
	// hintSubs 是在转发会话提示的进程。
	hintSubs map[processKey]struct{}
	// watchers 数还在等进程退出、或正在收尾的协程,让测试在换掉全局 logger 之前等它们收场。
	watchers sync.WaitGroup
}

// processKey 是一个进程在一条会话上的流(pid 为 0:runtime 不报进程身份,一条会话只有一个)。
// rid 是 backend 会话键(runtimeSessionID),也是归属表里这条会话的键。
type processKey struct {
	rid int64
	pid agentruntime.ProcessID
}

// subscribeAutonomous 占下 key 的自主续轮转发;已有协程在转发时交回 false。
func (p *AgentProcesses) subscribeAutonomous(key processKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return claimProcess(&p.autoSubs, key)
}

// claimProcess 在 subs 里占下 key;已经有人占着时交回 false。
func claimProcess(subs *map[processKey]struct{}, key processKey) bool {
	if _, ok := (*subs)[key]; ok {
		return false
	}
	if *subs == nil {
		*subs = map[processKey]struct{}{}
	}
	(*subs)[key] = struct{}{}
	return true
}

// subscribeActivity 占下 key 的轮次之间用量的收取;已有协程在收时交回 false。
func (p *AgentProcesses) subscribeActivity(key processKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return claimProcess(&p.activitySubs, key)
}

// subscribeHints 占下 key 的会话提示转发;已有协程在转发时交回 false。
func (p *AgentProcesses) subscribeHints(key processKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return claimProcess(&p.hintSubs, key)
}

func (p *AgentProcesses) unsubscribeHints(key processKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.hintSubs, key)
}

func (p *AgentProcesses) unsubscribeActivity(key processKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.activitySubs, key)
}

// setUsageOwner 记下进程 key 花的 token 归谁。pid 为 0(runtime 不报进程)时不记:那一格会被
// 会话先后的几个进程共用。
func (p *AgentProcesses) setUsageOwner(key processKey, owner *usageOwner) {
	if key.pid == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.usageOwners == nil {
		p.usageOwners = map[processKey]*usageOwner{}
	}
	p.usageOwners[key] = owner
}

// usageOwner 交回进程 key 花的 token 归谁,没有记录时交回 fallback。
func (p *AgentProcesses) usageOwner(key processKey, fallback *usageOwner) *usageOwner {
	p.mu.Lock()
	defer p.mu.Unlock()
	if owner := p.usageOwners[key]; owner != nil {
		return owner
	}
	return fallback
}

func (p *AgentProcesses) forgetUsageOwner(key processKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.usageOwners, key)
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
	release, awaitIdle := h.procs.holds.Hold(key)
	if awaitIdle != nil {
		done := src.Done(agentruntime.ProcessStreamTurns, agentruntime.ProcessStreamAutonomousTurns)
		h.procs.watchers.Add(1)
		go func() {
			defer h.procs.watchers.Done()
			<-done
			awaitIdle()
			h.procs.forgetUsageOwner(key)
			h.settleExitedProcess(em, key.pid)
		}()
	}
	return release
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
	if h.deps.OpenCards == nil {
		return
	}
	cards, err := h.deps.OpenCards.ListUnfinishedSubagentCards(ctx, em.conversationID)
	if err != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.settleExitedProcess: list unfinished cards failed; cards left for next startup",
			zap.String("conversationId", em.conversationID), zap.Uint64("processId", uint64(pid)), zap.Error(err))
		return
	}
	settler := CardSettler{
		Open: h.deps.OpenCards, Transcript: h.deps.Transcript,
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
			changed, err = settler.SettleListed(ctx, em.conversationID, c)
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
