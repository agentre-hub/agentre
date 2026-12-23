package claudecode

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// AutonomousTurns 实现 agentruntime.AutonomousTurnSource:把底层 claudecode.Session
// 自己开的轮(后台任务完成后的续轮、为排队消息开的一轮)桥接成 agentruntime 事件流。
//
// 每个 AutoTurn 复用 drainStream(同 translator / control 协议 / tasks 聚合)。本桥接
// 按 AutoTurn 顺序 **inline** drain —— 自主轮之间不重叠。
//
// 本轮的事件出口是这里新建的 evOut:同步 control_request 经
// handleControlRequest(evOut) 到达前端,异步应答(SubmitAnswer /
// SubmitToolPermission)也按 waiter 记下的 evOut 回投 —— drainStream 用
// attachOut/detachOut 圈住它的存活期,与可能并存的 user turn 通道互不干扰。
//
// sessionID 未 spawn / 已 evict → 返回一个立即 close 的 channel。子进程退出时底层
// AutonomousTurns channel close,本 channel 随之 close。
func (r *Runtime) AutonomousTurns(sessionID int64) <-chan agentruntime.AutonomousTurn {
	out := make(chan agentruntime.AutonomousTurn, 4)
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		close(out)
		return out
	}
	a, ok := v.(*claudeActive)
	if !ok || a.handle == nil {
		close(out)
		return out
	}
	src := a.handle.AutonomousTurns()
	if src == nil {
		close(out)
		return out
	}
	closeStream := a.exit.Open(agentruntime.ProcessStreamAutonomousTurns)
	go func() {
		defer closeStream()
		defer close(out)
		for at := range src {
			evOut := make(chan agentruntime.Event, 32)
			result := &agentruntime.RunResult{ProviderSessionID: at.SessionID}
			var completed *agentruntime.CompletedBackgroundTask
			if at.CompletedTask != nil {
				completed = &agentruntime.CompletedBackgroundTask{
					ToolCallID: at.CompletedTask.ToolUseID,
					TaskID:     at.CompletedTask.TaskID,
					Status:     at.CompletedTask.Status,
					Summary:    at.CompletedTask.Summary,
				}
			}
			// 本轮占着 Session 活跃槽位:期间起的 user turn 收不到任何帧,子进程是忙而不是
			// 卡死(见 claudeActive.outOfBand)。必须先标记再交出:consumer 一拿到这一轮,
			// 会话就显示为在跑、用户就能插话,晚一步 Steer 会报「没有在跑的轮次」。
			turn, queued := r.openOwnTurn(sessionID, a, at)
			// 先把这一轮交给 consumer(它并发 drain evOut),随后 inline 翻译填 evOut。
			// inline(非 goroutine)保证多个自主轮之间顺序处理、不重叠。
			token := a.nextTurnToken(agentruntime.TurnKindAutonomous)
			out <- agentruntime.AutonomousTurn{
				Events: evOut, Result: result, Trigger: at.Trigger, CompletedTask: completed, TurnToken: token, ProcessID: a.pid,
				Queued: queued,
			}
			stream := &ccChanStream{ch: at.Events, sidFn: func() string { return at.SessionID }}
			drainTurn(stream, evOut, result, a, &turnWatch{rt: r, sessionID: sessionID, a: a, turn: turn})
			if sid := stream.SessionID(); sid != "" {
				result.ProviderSessionID = sid
			}
			if len(queued) > 0 {
				// 用户的一轮:进程中途没了要算出错,重新生成、编辑、分叉也要找得到它的位置。
				if result.StopErr == nil && result.Usage == nil {
					result.StopErr = a.handle.ExitErr()
				}
				result.StopErr = mapSessionError(result.StopErr)
				result.UserAnchor = r.userAnchor(a, turn, result.ProviderSessionID, "")
			}
			r.closeMainTurn(context.Background(), sessionID, a, turn, result)
			a.evictIfExited()
			close(evOut)
		}
	}()
	return out
}

// SubagentActivity 实现 agentruntime.SubagentActivitySource:把底层 claudecode.Session
// 的后台 subagent 内部活动流桥接成 agentruntime 事件流。
//
// 每个 SubagentActivity 复用 drainStream(同 translator / control 协议 / tasks 聚合)。本桥接
// 按活动顺序 **inline** drain —— subagent 活动轮之间不重叠。
//
// 串行是**延迟**上的取舍,不再是正确性前提:一主线轮里同时挂多路活动轮时,后来的几路
// 要等前一路被 close 才轮得到,期间它们的帧攒在 Session 那边。这曾经是死锁 ——
// claudecode.Session 的 readLoop 既投递又是唯一的 close 者,串行消费方一停,它就被
// 焊死在投递/交出上(sess-3110,冻了五个多小时)。现在 Session 侧的出口是非阻塞
// pipe(见 internal/pkg/orderedpipe),readLoop 的推进不再依赖这里的节奏。
// 真要让多路活动实时并行渲染,得先让 chat_svc.driveSubagentActivity 能安全并发写
// **同一条发起消息**(AppendSubagentChildren / PatchSubagentProgress 是读-改-写)。
//
// 事件出口与应答回投的规则同 AutonomousTurns 的注释。
//
// sessionID 未 spawn / 已 evict → 返回一个立即 close 的 channel。子进程退出时底层
// SubagentActivity channel close,本 channel 随之 close。
func (r *Runtime) SubagentActivity(sessionID int64) <-chan agentruntime.SubagentActivity {
	out := make(chan agentruntime.SubagentActivity, 4)
	v, ok := r.cache.Get(sessionKey(sessionID))
	if !ok {
		close(out)
		return out
	}
	a, ok := v.(*claudeActive)
	if !ok || a.handle == nil {
		close(out)
		return out
	}
	src := a.handle.SubagentActivity()
	if src == nil {
		close(out)
		return out
	}
	closeStream := a.exit.Open(agentruntime.ProcessStreamSubagentActivity)
	go func() {
		defer closeStream()
		defer close(out)
		for sa := range src {
			evOut := make(chan agentruntime.Event, 32)
			result := &agentruntime.RunResult{ProviderSessionID: sa.SessionID}
			// 与自主续轮同理:本轮占着 Session 活跃槽位,期间起的 user turn 收不到帧,所以也先
			// 标记再交出。但它**不占主线** —— 主线空闲时用户新消息该起新一轮而不是插进子
			// agent 的上下文,故走 enterSubagentActivity 而非 enterOutOfBand(见 mainThreadBusy)。
			//
			// 只带用量的那一路(ToolUseID 为空)不是活动:没有 AI 在干活,不算忙、也不成为可中断的
			// 「当前活跃轮」。
			work := sa.ToolUseID != ""
			var token uint64
			if work {
				a.enterSubagentActivity()
				token = a.nextTurnToken(agentruntime.TurnKindSubagentActivity)
			}
			// 先把这一轮活动交给 consumer(它并发 drain evOut),随后 inline 翻译填 evOut。
			// inline(非 goroutine)保证多个活动轮之间顺序处理、不重叠。
			out <- agentruntime.SubagentActivity{
				ToolCallID: sa.ToolUseID, Events: evOut, TurnToken: token, ProcessID: a.pid,
			}
			stream := &ccChanStream{ch: sa.Events, sidFn: func() string { return sa.SessionID }}
			drainStream(stream, evOut, result, a)
			if work {
				a.leaveSubagentActivity()
			}
			close(evOut)
		}
	}()
	return out
}
