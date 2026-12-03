package chat_svc

import (
	"context"
	"sync"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// bgRunningSet 是单会话「运行中后台 subagent 的 tool_use_id 集合」。用集合而非计数器：
// add/remove 幂等，杜绝加减泄漏。每个 id 记着最近开始或重新叫起它的进程(0 = 不知道):
// 同一会话上新进程可能在旧进程收尾时就起来了,旧进程退出只能清走它自己的任务。
type bgRunningSet struct {
	mu  sync.Mutex
	ids map[string]agentruntime.ProcessID
}

func (s *chatSvc) bgSet(sessionID int64) *bgRunningSet {
	v, _ := s.bgRunning.LoadOrStore(sessionID, &bgRunningSet{ids: map[string]agentruntime.ProcessID{}})
	return v.(*bgRunningSet)
}

// addProcessBgRunning 把 pid 开始或重新叫起的 ids 加入会话集合,有真正新增时返 true;已在
// 集合里的 id 改记在 pid 名下。集合由空变非空时发一次 RunStateEvent(这条会话开始有后台活动)。
func (s *chatSvc) addProcessBgRunning(sessionID int64, pid agentruntime.ProcessID, ids ...string) bool {
	if sessionID <= 0 || len(ids) == 0 {
		return false
	}
	set := s.bgSet(sessionID)
	set.mu.Lock()
	wasEmpty := len(set.ids) == 0
	changed := false
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := set.ids[id]; !ok {
			changed = true
		}
		set.ids[id] = pid
	}
	set.mu.Unlock()
	if wasEmpty && changed {
		s.emitRunStateChanged(sessionID)
	}
	return changed
}

// removeBgRunning 移除一个 id，有真正移除时返 true。移走最后一个时发一次 RunStateEvent。
func (s *chatSvc) removeBgRunning(sessionID int64, id string) bool {
	if sessionID <= 0 || id == "" {
		return false
	}
	v, ok := s.bgRunning.Load(sessionID)
	if !ok {
		return false
	}
	set := v.(*bgRunningSet)
	set.mu.Lock()
	if _, ok := set.ids[id]; !ok {
		set.mu.Unlock()
		return false
	}
	delete(set.ids, id)
	nowEmpty := len(set.ids) == 0
	set.mu.Unlock()
	if nowEmpty {
		s.emitRunStateChanged(sessionID)
	}
	return true
}

// clearProcessBgRunning 移除记在 pid 名下的 id,有真正移除时返 true;集合因此变空时发一次
// RunStateEvent。别的进程(包括重新叫起了同一个任务的新进程)名下的不动。
func (s *chatSvc) clearProcessBgRunning(sessionID int64, pid agentruntime.ProcessID) bool {
	if sessionID <= 0 {
		return false
	}
	v, ok := s.bgRunning.Load(sessionID)
	if !ok {
		return false
	}
	set := v.(*bgRunningSet)
	set.mu.Lock()
	removed := false
	for id, owner := range set.ids {
		if owner == pid {
			delete(set.ids, id)
			removed = true
		}
	}
	nowEmpty := len(set.ids) == 0
	set.mu.Unlock()
	if removed && nowEmpty {
		s.emitRunStateChanged(sessionID)
	}
	return removed
}

// bgRunningActive 报告会话是否有后台 subagent 在跑（集合非空）。
func (s *chatSvc) bgRunningActive(sessionID int64) bool {
	if sessionID <= 0 {
		return false
	}
	v, ok := s.bgRunning.Load(sessionID)
	if !ok {
		return false
	}
	set := v.(*bgRunningSet)
	set.mu.Lock()
	defer set.mu.Unlock()
	return len(set.ids) > 0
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
		Kind: StreamSessionStatus,
		SessionStatus: &ChatSessionStatusPatch{
			AgentStatus:    sess.AgentStatus,
			NeedsAttention: sess.NeedsAttention,
			BgRunning:      s.bgRunningActive(sess.ID),
		},
	})
}

// reconcileBgRunningOnFinalize 在一轮 finalize 后，把该轮新起的后台 subagent 记在跑这一轮的
// 进程 pid 名下加入会话集合，有变化则 emit session_status。主轮 / 自主轮 finalize 都调它。
func (s *chatSvc) reconcileBgRunningOnFinalize(ctx context.Context, sess *chat_entity.Session, finalBlocks []cagoblocks.ContentBlock, stream string, pid agentruntime.ProcessID) {
	if sess == nil {
		return
	}
	ids := runningBgSubagentIDs(finalBlocks)
	if s.addProcessBgRunning(sess.ID, pid, ids...) {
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

// runningBgSubagentIDs 从一批已 finalize 的块里挑出「运行中后台 subagent」的父 tool_use_id。
// 判据与前端 background-tasks/derive.ts 同款：SubagentStateBlock.Status=="running" 且
// isBackgroundSubagent(kind, 父 tool_use 入参) 为真。前台 / 同步 subagent 不纳入。
func runningBgSubagentIDs(finalBlocks []cagoblocks.ContentBlock) []string {
	inputByToolUse := map[string]map[string]any{}
	for _, b := range finalBlocks {
		switch tu := b.(type) {
		case *cagoblocks.ToolUseBlock:
			inputByToolUse[tu.ID] = tu.Input
		case cagoblocks.ToolUseBlock:
			inputByToolUse[tu.ID] = tu.Input
		}
	}
	var out []string
	for _, b := range finalBlocks {
		sb, ok := b.(*blocks.SubagentStateBlock)
		if !ok || sb.Status != "running" || sb.ParentToolCallID == "" {
			continue
		}
		if isBackgroundSubagent(sb.Kind, inputByToolUse[sb.ParentToolCallID]) {
			out = append(out, sb.ParentToolCallID)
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
