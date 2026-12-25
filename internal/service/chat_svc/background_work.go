package chat_svc

import (
	"context"
	"sync"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// 会话的后台工作汇总(规格 2026-12-22):主对话那一轮之外,这个会话还有多少 AI 在干活、还有
// 多少命令开着。界面、通知、退出确认都读这里的同一个答案。三个来源:
//
//   - observed:本机进程或执行端经 agentruntime.BackgroundWorkSource 报出的当前值,最准;
//   - cards:转录里仍在运行的后台任务卡;所在进程自己会报时不看;
//   - sends:`agrctl send` 派给别的会话、还没有结果的任务,由本服务自己跟踪。
//
// 都是内存态:后台工作随进程消失,重启后为空正是事实。

// BackgroundWorkEvent 是「某条会话的后台工作变了」在 Wails 事件总线上的名字,载荷是
// ChatBackgroundWork。应用级事件:没有打开对话面板的会话也收得到。
const BackgroundWorkEvent = "chat:background-work"

// ChatBackgroundWork 见 BackgroundWorkEvent。
type ChatBackgroundWork struct {
	SessionID  int64 `json:"sessionId"`
	BgRunning  bool  `json:"bgRunning"`
	BgAgents   int   `json:"bgAgents"`
	BgCommands int   `json:"bgCommands"`
}

// workCard 是一张仍在运行的后台任务卡。pid 是最近开始或重新叫起它的进程(0 = 不知道):
// 同一会话上新进程可能在旧进程收尾时就起来了,旧进程退出只能清走它自己的任务。
type workCard struct {
	pid  agentruntime.ProcessID
	kind bgwork.Kind
}

type sessionWork struct {
	// publishMu 让「改动 + 通知」成为一步,界面收到的次序与改动一致。先于 mu 取。
	publishMu sync.Mutex
	mu        sync.Mutex
	cards     map[string]workCard // 按 tool_use_id
	observed  map[agentruntime.ProcessID]bgwork.Counts
	sends     map[int64]struct{} // 按子会话 id
	published bgwork.Counts

	// hold 是远程会话还有后台工作或没处理的消息时占着的连接引用,见 syncWorkHold。先于 mu 取 holdMu。
	holdMu  sync.Mutex
	heldBy  *remote.Runtime
	release func()
}

func (w *sessionWork) countsLocked() bgwork.Counts {
	c := bgwork.Counts{Agents: len(w.sends)}
	for _, reported := range w.observed {
		c = c.Plus(reported)
	}
	for _, card := range w.cards {
		if _, ok := w.observed[card.pid]; !ok {
			c.Add(card.kind)
		}
	}
	return c
}

// updateWork 改动会话的后台工作;change 交回有没有真的改动,原样返回。数量变了就通知界面,
// 「有没有 AI 在干活」翻转时另发一次 RunStateEvent。
func (s *chatSvc) updateWork(sessionID int64, change func(*sessionWork) bool) bool {
	if sessionID <= 0 {
		return false
	}
	w := s.workOf(sessionID)
	w.publishMu.Lock()
	defer w.publishMu.Unlock()
	w.mu.Lock()
	changed := change(w)
	before, now := w.published, w.countsLocked()
	w.published = now
	w.mu.Unlock()
	if before == now {
		return changed
	}
	if s.emitter != nil {
		s.emitter.Emit(context.Background(), BackgroundWorkEvent, ChatBackgroundWork{
			SessionID: sessionID, BgRunning: now.Agents > 0, BgAgents: now.Agents, BgCommands: now.Commands,
		})
	}
	s.peerStream().PublishBackgroundWork(sessionID)
	if (before.Agents > 0) != (now.Agents > 0) {
		s.emitRunStateChanged(sessionID)
	}
	return changed
}

func (s *chatSvc) workOf(sessionID int64) *sessionWork {
	v, ok := s.backgroundWork.Load(sessionID)
	if !ok {
		v, _ = s.backgroundWork.LoadOrStore(sessionID, &sessionWork{
			cards: map[string]workCard{}, observed: map[agentruntime.ProcessID]bgwork.Counts{}, sends: map[int64]struct{}{},
		})
	}
	return v.(*sessionWork)
}

// observeBackgroundWork 接上会话当前进程的后台工作清单;runner 不报清单时什么都不做。
func (s *chatSvc) observeBackgroundWork(sessionID int64, runner any) {
	src, ok := runner.(agentruntime.BackgroundWorkSource)
	if !ok || sessionID <= 0 {
		return
	}
	src.ObserveBackgroundWork(sessionID, func(work agentruntime.BackgroundWork) {
		s.updateWork(sessionID, func(w *sessionWork) bool {
			// 换过进程:别的进程已经清空的清单不必再留。
			for pid, reported := range w.observed {
				if pid != work.ProcessID && !reported.Any() {
					delete(w.observed, pid)
				}
			}
			w.observed[work.ProcessID] = work.Counts
			return true
		})
		if _, ok := runner.(*remote.Runtime); ok {
			go s.syncWorkHold(sessionID) // 借连接可能要拨号,不能占着通知循环
		}
	})
}

// syncWorkHold 让远程会话在还有后台工作、或还有排队中与未发送的消息时占着它那台 agentred 的连接,都没
// 有了就放掉。会话自己那份引用随一轮收尾归还,而它们活过那一轮:连接被空闲回收,它们的变化和跑完后的
// 自主续轮就都收不到了。每次都按此刻的值判断,所以并发的几次谁先谁后都一样。
func (s *chatSvc) syncWorkHold(sessionID int64) {
	q := s.hostedQueueOf(sessionID)
	if q == nil {
		return
	}
	w := s.workOf(sessionID)
	w.holdMu.Lock()
	defer w.holdMu.Unlock()
	q.mu.Lock()
	rt, holding := q.rt, holdsMessages(q.snap)
	q.mu.Unlock()
	w.mu.Lock()
	working := w.observed[0].Any() || holding
	w.mu.Unlock()
	if w.release != nil && (!working || w.heldBy != rt) {
		w.release()
		w.release, w.heldBy = nil, nil
	}
	if !working || w.release != nil {
		return
	}
	ctx := context.Background()
	release, err := s.remotePool().HoldRuntime(ctx, rt)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.syncWorkHold: hold connection failed; changes of this idle session may go unnoticed",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return
	}
	w.release, w.heldBy = release, rt
}

// addProcessBgRunning 把 pid 开始或重新叫起的子代理卡 ids 记为在跑,有真正新增时返 true;
// 已记着的 id 改记在 pid 名下。
func (s *chatSvc) addProcessBgRunning(sessionID int64, pid agentruntime.ProcessID, ids ...string) bool {
	cards := make(map[string]bgwork.Kind, len(ids))
	for _, id := range ids {
		cards[id] = bgwork.Agent
	}
	return s.addWorkCards(sessionID, pid, cards)
}

func (s *chatSvc) addWorkCards(sessionID int64, pid agentruntime.ProcessID, cards map[string]bgwork.Kind) bool {
	if len(cards) == 0 {
		return false
	}
	return s.updateWork(sessionID, func(w *sessionWork) bool {
		changed := false
		for id, kind := range cards {
			if id == "" {
				continue
			}
			if _, ok := w.cards[id]; !ok {
				changed = true
			}
			w.cards[id] = workCard{pid: pid, kind: kind}
		}
		return changed
	})
}

// removeBgRunning 移除一张卡,有真正移除时返 true。
func (s *chatSvc) removeBgRunning(sessionID int64, id string) bool {
	return s.updateWork(sessionID, func(w *sessionWork) bool {
		_, ok := w.cards[id]
		delete(w.cards, id)
		return ok
	})
}

// clearProcessBgRunning 移除记在 pid 名下的卡与清单,有卡被移除时返 true。别的进程(包括
// 重新叫起了同一个任务的新进程)名下的不动。
func (s *chatSvc) clearProcessBgRunning(sessionID int64, pid agentruntime.ProcessID) bool {
	return s.updateWork(sessionID, func(w *sessionWork) bool {
		removed := false
		for id, card := range w.cards {
			if card.pid == pid {
				delete(w.cards, id)
				removed = true
			}
		}
		delete(w.observed, pid)
		return removed
	})
}

// trackCtlSend / untrackCtlSend 圈住一次绑定成卡的 `agrctl send`:从绑定到子会话交出结果,
// 派出它的会话算有 AI 在干活。
func (s *chatSvc) trackCtlSend(parentSessionID, childSessionID int64) {
	s.updateWork(parentSessionID, func(w *sessionWork) bool {
		w.sends[childSessionID] = struct{}{}
		return true
	})
}

func (s *chatSvc) untrackCtlSend(parentSessionID, childSessionID int64) {
	s.updateWork(parentSessionID, func(w *sessionWork) bool {
		delete(w.sends, childSessionID)
		return true
	})
}

func (s *chatSvc) workCounts(sessionID int64) bgwork.Counts {
	v, ok := s.backgroundWork.Load(sessionID)
	if !ok {
		return bgwork.Counts{}
	}
	w := v.(*sessionWork)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.countsLocked()
}

// bgRunningActive 报告会话的主对话之外是否还有 AI 在干活。只开着命令不算。
func (s *chatSvc) bgRunningActive(sessionID int64) bool { return s.workCounts(sessionID).Agents > 0 }

// sessionsWithBackgroundAgents 交回主对话之外还有 AI 在干活的会话 id。
func (s *chatSvc) sessionsWithBackgroundAgents() []int64 {
	var out []int64
	s.backgroundWork.Range(func(k, _ any) bool {
		if id, ok := k.(int64); ok && s.bgRunningActive(id) {
			out = append(out, id)
		}
		return true
	})
	return out
}

// sessionStatusPatch 是会话此刻的状态:会话行上的那几格加后台工作。
func (s *chatSvc) sessionStatusPatch(sess *chat_entity.Session) *ChatSessionStatusPatch {
	work := s.workCounts(sess.ID)
	return &ChatSessionStatusPatch{
		AgentStatus:    sess.AgentStatus,
		NeedsAttention: sess.NeedsAttention,
		BgRunning:      work.Agents > 0,
		BgAgents:       work.Agents,
		BgCommands:     work.Commands,
	}
}

// emitBgRunningStatus 推一帧 session_status，携带当前 agentStatus/needsAttention + 最新
// bgRunning。后台 subagent 起/完成时调用，让前端 store 即时刷新。stream 是正在流的那一轮;
// 为空(没有在流的一轮,如补齐时整批写回更早的消息)时推到会话级流上,前端在那里只取 bgRunning。
func (s *chatSvc) emitBgRunningStatus(ctx context.Context, sess *chat_entity.Session, stream string) {
	if sess == nil {
		return
	}
	if stream == "" {
		stream = AutonomousStreamName(sess.ID)
	}
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:          StreamSessionStatus,
		SessionStatus: s.sessionStatusPatch(sess),
	})
}

// reconcileBgRunningOnFinalize 在一轮 finalize 后，把该轮新起的后台 subagent 记在跑这一轮的
// 进程 pid 名下加入会话集合，有变化则 emit session_status。主轮 / 自主轮 finalize 都调它。
func (s *chatSvc) reconcileBgRunningOnFinalize(ctx context.Context, sess *chat_entity.Session, finalBlocks []cagoblocks.ContentBlock, stream string, pid agentruntime.ProcessID) {
	if sess == nil {
		return
	}
	if s.addWorkCards(sess.ID, pid, runningBackgroundCards(finalBlocks)) {
		s.emitBgRunningStatus(ctx, sess, stream)
	}
}

// reconcileBgRunningOnComplete 后台 subagent 完成时从集合移除，有变化则 emit。
func (s *chatSvc) reconcileBgRunningOnComplete(ctx context.Context, sess *chat_entity.Session, toolCallID, stream string) {
	if sess == nil {
		return
	}
	if s.removeBgRunning(sess.ID, toolCallID) {
		s.emitBgRunningStatus(ctx, sess, stream)
	}
}

// runningBackgroundCards 从一批已 finalize 的块里挑出仍在运行的后台任务卡:父 tool_use_id →
// 子代理还是命令。判据与前端 background-tasks/derive.ts 同款:SubagentStateBlock.Status 是
// running,且 isBackgroundSubagent(kind, 父 tool_use 入参) 为真。前台 / 同步 subagent 不纳入;
// agrctl send 的卡由 trackCtlSend 跟踪,也不纳入。
func runningBackgroundCards(finalBlocks []cagoblocks.ContentBlock) map[string]bgwork.Kind {
	inputByToolUse := map[string]map[string]any{}
	for _, b := range finalBlocks {
		switch tu := b.(type) {
		case *cagoblocks.ToolUseBlock:
			inputByToolUse[tu.ID] = tu.Input
		case cagoblocks.ToolUseBlock:
			inputByToolUse[tu.ID] = tu.Input
		}
	}
	out := map[string]bgwork.Kind{}
	for _, b := range finalBlocks {
		sb, ok := b.(*blocks.SubagentStateBlock)
		if !ok || sb.Status != "running" || sb.ParentToolCallID == "" ||
			sb.Origin == agentruntime.SubagentOriginAgrctl {
			continue
		}
		if isBackgroundSubagent(sb.Kind, inputByToolUse[sb.ParentToolCallID]) {
			kind := bgwork.Command
			if sb.Kind == agentruntime.SubagentKindLocalAgent {
				kind = bgwork.Agent
			}
			out[sb.ParentToolCallID] = kind
		}
	}
	return out
}

// isBackgroundSubagent 判定一个 subagent 是否「后台」。两种工具默认相反,判据按 kind
// 分叉(与前端 background-tasks/derive.ts 的 isBackground 同款):
//   - local_bash(Bash)默认前台,仅工具入参 run_in_background===true 为后台;
//   - local_agent(subagent / Agent 工具)默认后台,run_in_background 缺省即后台,
//     仅显式 run_in_background===false 才是前台(同步)。
//
// 空/未知 kind 不纳入,与前端 derive 的 kind 白名单一致。
func isBackgroundSubagent(kind string, input map[string]any) bool {
	rib, present := input["run_in_background"].(bool)
	switch kind {
	case "local_bash":
		return present && rib
	case "local_agent":
		return !present || rib
	default:
		return false
	}
}

// clearBgRunningOnSourceClosed 进程 pid 已不在(后台活动 channel 关闭、进程退出)时清走它名下的
// 后台任务——CLI 子进程死了它派的后台 subagent 也都死了，防止 bgRunning 永久泄漏。
// 新进程(它可能已经重新叫起了同一个任务)名下的不动。真有清走时把会话新的后台运行标记推到
// 会话级流上:这时没有在流的一轮,不推的话已打开的界面会一直显示「后台」和停止按钮。
func (s *chatSvc) clearBgRunningOnSourceClosed(ctx context.Context, sessionID int64, pid agentruntime.ProcessID) {
	if s.clearProcessBgRunning(sessionID, pid) {
		s.pushSessionBgRunning(ctx, sessionID)
	}
}

// pushSessionBgRunning 在没有在流的一轮时(进程已不在、卡被收尾),重读会话并把它此刻的后台
// 运行标记推到会话级流上。
func (s *chatSvc) pushSessionBgRunning(ctx context.Context, sessionID int64) {
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil || sess == nil {
		logger.Ctx(ctx).Warn("chat_svc.pushSessionBgRunning: reload session failed; running flag not pushed to open UIs",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return
	}
	s.emitBgRunningStatus(ctx, sess, AutonomousStreamName(sessionID))
}
