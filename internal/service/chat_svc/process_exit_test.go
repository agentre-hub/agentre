package chat_svc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// 规格 2026-12-01「什么时候处理」→ agent 进程退出时 / 问题 8:一个本机 agent 进程正常关闭、
// 崩溃或被强杀之后,先等它已经发来的轮次与通知处理完,再把它仍然拥有的、没有结果的卡按
// 「任务的最终状态」收尾(子代理已停止,命令结果未知)。新进程接手的卡不动,不知道归谁的卡
// 留到下次启动;中断一轮而进程还在时不处理;退出应用时不与收尾抢,留给下次启动。

const (
	exitingProcess agentruntime.ProcessID = 11
	newerProcess   agentruntime.ProcessID = 12
)

// lockedStreamCapture 是并发安全的 streamCapture:退出处理在它自己的 goroutine 里推事件。
type lockedStreamCapture struct {
	mu     sync.Mutex
	events []streamedEvent
}

func (c *lockedStreamCapture) Emit(_ context.Context, stream string, payload any) {
	if ev, ok := payload.(ChatStreamEvent); ok {
		c.mu.Lock()
		c.events = append(c.events, streamedEvent{stream: stream, ev: ev})
		c.mu.Unlock()
	}
}

func (c *lockedStreamCapture) settled(sessionID int64) map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return settledEventsOn(&streamCapture{events: c.events}, sessionID)
}

func setupProcessExitTest(t *testing.T) (*mock_transcript_repo.MockMessageRepo, *mock_chat_repo.MockSessionRepo, *lockedStreamCapture, *chatSvc) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	prevMsg, prevSess := transcript_repo.Message(), chat_repo.Session()
	transcript_repo.RegisterMessage(msgRepo)
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() {
		transcript_repo.RegisterMessage(prevMsg)
		chat_repo.RegisterSession(prevSess)
	})
	// 卡所在的消息(发给对端那一半)在这些用例里不关心:读不到就不发,收尾照做。
	msgRepo.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	rec := &lockedStreamCapture{}
	return msgRepo, sessRepo, rec, &chatSvc{emitter: rec}
}

// claimedBy 报告 key 此刻是否由 pid 拥有(用一次空写探测,不改任何东西)。
func claimedBy(s *chatSvc, key taskowner.Key, pid agentruntime.ProcessID) bool {
	ok, _ := s.taskOwners.WriteIfOwned(key, pid, func() error { return nil })
	return ok
}

func TestProcessExit_SettlesTheCardsTheExitedProcessStillOwns(t *testing.T) {
	Convey("Given a claude process owning unfinished cards, a card a newer process took over and a card nobody claimed", t, func() {
		msgRepo, sessRepo, rec, svc := setupProcessExitTest(t)
		const sessionID = int64(9)
		bashKey := taskowner.KeyFor(sessionID, "t-bash", "tu-bash")
		agentKey := taskowner.KeyFor(sessionID, "t-agent", "tu-agent")
		movedKey := taskowner.KeyFor(sessionID, "t-moved", "tu-moved")
		for key, pid := range map[taskowner.Key]agentruntime.ProcessID{bashKey: exitingProcess, agentKey: exitingProcess, movedKey: newerProcess} {
			_, err := svc.taskOwners.Claim(key, pid, func() error { return nil })
			So(err, ShouldBeNil)
		}
		svc.addProcessBgRunning(sessionID, exitingProcess, "tu-agent")
		svc.addProcessBgRunning(sessionID, newerProcess, "tu-moved")

		src := agentruntime.NewProcessExitSource(exitingProcess)
		closeTurn := src.Open(agentruntime.ProcessStreamTurns)
		// 这个进程的一轮还在收尾(落库、发终态):它占着一份消费。
		releaseTurn := svc.watchProcessExit(sessionID, src, agentruntime.ProcessStreamTurns)

		bashCard := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 90, ToolCallID: "tu-bash", TaskID: "t-bash"}
		agentCard := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 90, BlockIdx: 1, ToolCallID: "tu-agent", TaskID: "t-agent"}
		var listed atomic.Bool
		msgRepo.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), sessionID).
			DoAndReturn(func(context.Context, int64) ([]transcript_repo.UnfinishedCard, error) {
				listed.Store(true)
				return []transcript_repo.UnfinishedCard{bashCard, agentCard,
					{SessionID: sessionID, MessageID: 90, BlockIdx: 2, ToolCallID: "tu-moved", TaskID: "t-moved"},
					{SessionID: sessionID, MessageID: 90, BlockIdx: 3, ToolCallID: "tu-orphan", TaskID: "t-orphan"},
				}, nil
			})
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), bashCard).
			Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-bash", Kind: agentruntime.SubagentKindLocalBash, Status: "unknown"}, nil)
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), agentCard).
			Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-agent", Kind: agentruntime.SubagentKindLocalAgent, Status: "canceled"}, nil)
		sessRepo.EXPECT().Find(gomock.Any(), sessionID).Return(&chat_entity.Session{ID: sessionID, AgentStatus: "idle"}, nil).AnyTimes()

		Convey("When the process exits and its turn stream drains while that turn is still finishing", func() {
			closeTurn()
			src.MarkExited()
			time.Sleep(50 * time.Millisecond)
			// 这一轮还没处理完:什么都不收。
			So(listed.Load(), ShouldBeFalse)
			So(rec.settled(sessionID), ShouldBeEmpty)

			releaseTurn()
			So(eventually(func() bool { return listed.Load() && !claimedBy(svc, bashKey, exitingProcess) }), ShouldBeTrue)
			So(eventually(func() bool { return len(rec.settled(sessionID)) == 2 }), ShouldBeTrue)

			Convey("Then once that turn is handled, only the cards it still owns are settled: the command's result is unknown, the subagent is stopped", func() {
				So(rec.settled(sessionID), ShouldResemble, map[string]string{"tu-bash": "unknown", "tu-agent": "canceled"})
			})

			Convey("Then the newer process keeps its task and its background-running entry", func() {
				So(claimedBy(svc, movedKey, newerProcess), ShouldBeTrue)
				So(bgRunningIDs(svc, sessionID), ShouldResemble, []string{"tu-moved"})
			})

			Convey("Then the exited process's ownership is forgotten", func() {
				ok, _ := svc.taskOwners.WriteIfUnclaimed(agentKey, func() error { return nil })
				So(ok, ShouldBeTrue)
			})
		})

		Convey("When a turn of that process only starts being handled after its exit was handled", func() {
			closeTurn()
			releaseTurn()
			src.MarkExited()
			So(eventually(func() bool { return listed.Load() && !claimedBy(svc, bashKey, exitingProcess) }), ShouldBeTrue)
			So(eventually(func() bool { return len(rec.settled(sessionID)) == 2 }), ShouldBeTrue)

			// 那一轮在退出处理之后才认领了一张卡,它收尾之后这张卡同样要收。
			lateKey := taskowner.KeyFor(sessionID, "t-late", "tu-late")
			releaseLate := svc.watchProcessExit(sessionID, src, agentruntime.ProcessStreamTurns)
			_, err := svc.taskOwners.Claim(lateKey, exitingProcess, func() error { return nil })
			So(err, ShouldBeNil)
			lateCard := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 95, ToolCallID: "tu-late", TaskID: "t-late"}
			msgRepo.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), sessionID).
				Return([]transcript_repo.UnfinishedCard{lateCard}, nil)
			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), lateCard).
				Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-late", Kind: agentruntime.SubagentKindLocalBash, Status: "unknown"}, nil)
			releaseLate()

			Convey("Then the card that turn claimed is settled once it finishes", func() {
				So(eventually(func() bool { return !claimedBy(svc, lateKey, exitingProcess) }), ShouldBeTrue)
				So(rec.settled(sessionID)["tu-late"], ShouldEqual, "unknown")
			})
		})
	})

	Convey("Given a stopped turn whose process keeps running", t, func() {
		_, _, rec, svc := setupProcessExitTest(t)
		key := taskowner.KeyFor(9, "t-bash", "tu-bash")
		_, _ = svc.taskOwners.Claim(key, exitingProcess, func() error { return nil })
		src := agentruntime.NewProcessExitSource(exitingProcess)
		closeTurn := src.Open(agentruntime.ProcessStreamTurns)
		release := svc.watchProcessExit(9, src, agentruntime.ProcessStreamTurns)

		Convey("When the turn ends and is handled but the process does not exit, Then no card is settled", func() {
			closeTurn()
			release()
			time.Sleep(50 * time.Millisecond)
			So(rec.settled(9), ShouldBeEmpty)
			So(claimedBy(svc, key, exitingProcess), ShouldBeTrue)
		})
	})

	Convey("Given the app is shutting down when the process exits", t, func() {
		_, _, rec, svc := setupProcessExitTest(t)
		logs := observeChatLogs(t)
		t.Cleanup(cliprocess.ResetShutdownForTest)
		BeginShutdown()
		key := taskowner.KeyFor(9, "t-bash", "tu-bash")
		_, _ = svc.taskOwners.Claim(key, exitingProcess, func() error { return nil })
		src := agentruntime.NewProcessExitSource(exitingProcess)
		release := svc.watchProcessExit(9, src)

		Convey("When it exits, Then its cards are left for the next startup instead of racing the shutdown", func() {
			src.MarkExited()
			release()
			So(eventually(func() bool {
				return logs.FilterMessage("chat_svc.settleExitedProcess: app is shutting down; cards left for next startup").Len() == 1
			}), ShouldBeTrue)
			So(rec.settled(9), ShouldBeEmpty)
			So(claimedBy(svc, key, exitingProcess), ShouldBeTrue)
		})
	})
}

// Given 退出的进程拥有一个任务,这条会话里有两张没有结果的卡共用它的 tool_call_id(在不同的消息里)
// When 进程退出
// Then 两张卡各按自己的块收尾 —— 按 tool_call_id 找卡只认得其中一张,另一张会一直停在运行中
func TestProcessExit_GivenCardsSharingAToolCallID_ThenEachIsSettledByItsOwnBlock(t *testing.T) {
	Convey("Given an exiting process owning a task whose tool_call_id two unfinished cards share", t, func() {
		msgRepo, _, rec, svc := setupProcessExitTest(t)
		const sessionID = int64(9)
		_, err := svc.taskOwners.Claim(taskowner.KeyFor(sessionID, "", "dup"), exitingProcess, func() error { return nil })
		So(err, ShouldBeNil)
		older := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 90, BlockIdx: 2, ToolCallID: "dup"}
		newer := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 92, ToolCallID: "dup"}
		msgRepo.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), sessionID).
			Return([]transcript_repo.UnfinishedCard{older, newer}, nil)
		var settled atomic.Int32
		for _, c := range []transcript_repo.UnfinishedCard{older, newer} {
			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), c).DoAndReturn(
				func(context.Context, transcript_repo.UnfinishedCard) (*blocks.SubagentStateBlock, error) {
					settled.Add(1)
					return &blocks.SubagentStateBlock{ParentToolCallID: "dup", Kind: agentruntime.SubagentKindLocalAgent, Status: "canceled"}, nil
				})
		}
		src := agentruntime.NewProcessExitSource(exitingProcess)
		release := svc.watchProcessExit(sessionID, src)

		Convey("When it exits, Then both cards are settled", func() {
			src.MarkExited()
			release()
			So(eventually(func() bool { return settled.Load() == 2 }), ShouldBeTrue)
			So(rec.settled(sessionID), ShouldResemble, map[string]string{"dup": "canceled"})
		})
	})
}

// Given 一轮被用户停止,跑它的 claude 进程报了身份且还活着, When 这一轮收尾, Then 前台子代理
// 已停止,而这一轮起的后台命令仍在运行(进程还在跑它),并记进这个进程名下的后台运行集合;
// 别的进程名下的后台运行标记不被清掉。
func TestTurnRunFinalize_GivenAStoppedTurnWhoseProcessKeepsRunning_ThenBackgroundTasksStayItsOwn(t *testing.T) {
	rig := newTurnEndRig(t)
	tr := rig.tr
	tr.acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "agent-fg", Name: "Agent", Input: map[string]any{"run_in_background": false}}, "tool_use:agent-fg")
	fg := &blocks.SubagentStateBlock{ParentToolCallID: "agent-fg", TaskID: "t-fg", Kind: agentruntime.SubagentKindLocalAgent, Status: "running"}
	tr.acc.AddBlock(fg, "subagent_state:agent-fg")
	tr.acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "bash-bg", Name: "Bash", Input: map[string]any{"command": "sleep 600", "run_in_background": true}}, "tool_use:bash-bg")
	bash := &blocks.SubagentStateBlock{ParentToolCallID: "bash-bg", TaskID: "t-bash", Kind: agentruntime.SubagentKindLocalBash, Status: "running"}
	tr.acc.AddBlock(bash, "subagent_state:bash-bg")
	tr.result = &agentruntime.RunResult{ProcessID: exitingProcess}
	tr.svc.addProcessBgRunning(tr.sess.ID, newerProcess, "tu-other")
	tr.svc.aborted.Store(tr.sess.ID, struct{}{})

	ctx, cancel := context.WithCancel(rig.ctx)
	cancel()
	tr.finalize(ctx)

	assert.Equal(t, "canceled", fg.Status, "the stop ends the foreground subagent")
	assert.Equal(t, "running", bash.Status, "the process still runs the background command")
	require.Equal(t, []string{"bash-bg", "tu-other"}, bgRunningIDs(tr.svc, tr.sess.ID))
	assert.True(t, claimedByProcessBg(tr.svc, tr.sess.ID, "bash-bg", exitingProcess))
}

// Given 一轮被用户停止,runner 不报进程身份(远端等), When 这一轮收尾, Then 后台命令同样不随这一轮
// 收尾,仍记在后台运行集合里 —— 卡还在运行中,标记不能先清掉;别的进程名下的也不动。
func TestTurnRunFinalize_GivenAStoppedTurnOfAnUnknownProcess_ThenBackgroundTasksStayRunning(t *testing.T) {
	rig := newTurnEndRig(t)
	tr := rig.tr
	tr.acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "bash-bg", Name: "Bash", Input: map[string]any{"command": "sleep 600", "run_in_background": true}}, "tool_use:bash-bg")
	bash := &blocks.SubagentStateBlock{ParentToolCallID: "bash-bg", TaskID: "t-bash", Kind: agentruntime.SubagentKindLocalBash, Status: "running"}
	tr.acc.AddBlock(bash, "subagent_state:bash-bg")
	tr.result = &agentruntime.RunResult{}
	tr.svc.addProcessBgRunning(tr.sess.ID, newerProcess, "tu-other")
	tr.svc.aborted.Store(tr.sess.ID, struct{}{})

	ctx, cancel := context.WithCancel(rig.ctx)
	cancel()
	tr.finalize(ctx)

	assert.Equal(t, "running", bash.Status, "an interrupted turn does not mean the process is gone")
	assert.Equal(t, []string{"bash-bg", "tu-other"}, bgRunningIDs(tr.svc, tr.sess.ID))
}

// claimedByProcessBg 报告后台运行集合里 id 是否记在 pid 名下。
func claimedByProcessBg(s *chatSvc, sessionID int64, id string, pid agentruntime.ProcessID) bool {
	v, ok := s.backgroundWork.Load(sessionID)
	if !ok {
		return false
	}
	work := v.(*sessionWork)
	work.mu.Lock()
	defer work.mu.Unlock()
	card, ok := work.cards[id]
	return ok && card.pid == pid
}

// sessionBgRunning 交回会话级流上最近一帧 session_status 的后台运行标记;没有这样的帧时 ok 为 false。
func (c *lockedStreamCapture) sessionBgRunning(sessionID int64) (bgRunning, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.events {
		if e.stream == AutonomousStreamName(sessionID) && e.ev.Kind == StreamSessionStatus && e.ev.SessionStatus != nil {
			bgRunning, ok = e.ev.SessionStatus.BgRunning, true
		}
	}
	return bgRunning, ok
}

// Given 一条会话只有一条后台命令在跑(它在会话的后台运行集合里,归跑它的 claude 进程),
// 这个进程的后台活动正有人在听
// When 进程被强杀:后台活动流关闭、进程退出
// Then 已打开的界面在会话级流上收到「没有后台运行」—— 否则标签页一直显示「后台」、
// 标题栏和输入框一直是停止按钮,要重新载入才对(真机 V7d)
func TestProcessExit_GivenTheSessionsOnlyBackgroundTask_ThenOpenUIsSeeNothingRunning(t *testing.T) {
	Convey("Given a claude process whose background command is the session's only background-running task", t, func() {
		msgRepo, sessRepo, rec, svc := setupProcessExitTest(t)
		const sessionID = int64(9)
		_, err := svc.taskOwners.Claim(taskowner.KeyFor(sessionID, "t-bash", "tu-bash"), exitingProcess, func() error { return nil })
		So(err, ShouldBeNil)
		svc.addProcessBgRunning(sessionID, exitingProcess, "tu-bash")
		sessRepo.EXPECT().Find(gomock.Any(), sessionID).Return(&chat_entity.Session{ID: sessionID, AgentStatus: "idle"}, nil).AnyTimes()
		bashCard := transcript_repo.UnfinishedCard{SessionID: sessionID, MessageID: 90, ToolCallID: "tu-bash", TaskID: "t-bash"}
		msgRepo.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), sessionID).Return([]transcript_repo.UnfinishedCard{bashCard}, nil)
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), bashCard).
			Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-bash", Kind: agentruntime.SubagentKindLocalBash, Status: "unknown"}, nil)

		exit := agentruntime.NewProcessExitSource(exitingProcess)
		closeActivity := exit.Open(agentruntime.ProcessStreamSubagentActivity)
		// 起这条命令的那一轮登记了对进程的消费,交回之前后台活动 watcher 已经挂上。
		releaseTurn := svc.watchProcessExit(sessionID, exit, agentruntime.ProcessStreamSubagentActivity)
		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}}
		activity := &processSources{}
		svc.startSubagentActivityWatcher(sessionID, exitingProcess, be, activity, nil)
		releaseTurn()
		So(eventually(func() bool { _, b := activity.subscriptions(); return b == 1 }), ShouldBeTrue)

		Convey("When the process is killed: its activity stream closes and it exits", func() {
			activity.closeAll()
			closeActivity()
			exit.MarkExited()
			So(eventually(func() bool { return rec.settled(sessionID)["tu-bash"] == "unknown" }), ShouldBeTrue)

			Convey("Then the open UI is told on the session stream that nothing runs in the background any more", func() {
				So(eventually(func() bool {
					bg, ok := rec.sessionBgRunning(sessionID)
					return ok && !bg
				}), ShouldBeTrue)
				So(svc.bgRunningActive(sessionID), ShouldBeFalse)
			})
		})
	})
}
