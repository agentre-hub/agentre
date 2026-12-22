package chat_svc

import (
	"context"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
)

// addBgRunning 把 ids 加入会话集合、不记在任何进程名下(进程身份为 0),见 addProcessBgRunning。
func (s *chatSvc) addBgRunning(sessionID int64, ids ...string) bool {
	return s.addProcessBgRunning(sessionID, 0, ids...)
}

func TestBgRunningSet_AddRemoveClearActive(t *testing.T) {
	s := &chatSvc{}
	if s.bgRunningActive(7) {
		t.Fatal("empty session should be inactive")
	}
	if !s.addBgRunning(7, "tu-1", "tu-2") {
		t.Fatal("first add should report changed")
	}
	if !s.bgRunningActive(7) {
		t.Fatal("session should be active after add")
	}
	if s.addBgRunning(7, "tu-1") {
		t.Fatal("re-add existing id should be no-op (idempotent)")
	}
	if !s.removeBgRunning(7, "tu-1") {
		t.Fatal("remove existing should report changed")
	}
	if s.removeBgRunning(7, "tu-1") {
		t.Fatal("remove missing should be no-op")
	}
	if !s.bgRunningActive(7) {
		t.Fatal("still active: tu-2 remains")
	}
	if !s.clearProcessBgRunning(7, 0) {
		t.Fatal("clear non-empty should report changed")
	}
	if s.bgRunningActive(7) {
		t.Fatal("inactive after clear")
	}
	if s.clearProcessBgRunning(7, 0) {
		t.Fatal("clear empty should be no-op")
	}
}

func TestEmitBgRunningStatus_CarriesFlag(t *testing.T) {
	rec := &captureEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(9, "tu-x")
	sess := &chat_entity.Session{ID: 9, AgentStatus: "idle"}
	s.emitBgRunningStatus(context.Background(), sess, "stream-9")

	if len(rec.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(rec.events))
	}
	ev := rec.events[0]
	if ev.Kind != StreamSessionStatus || ev.SessionStatus == nil {
		t.Fatalf("want session_status event, got %+v", ev)
	}
	if !ev.SessionStatus.BgRunning {
		t.Fatal("want BgRunning=true")
	}
	if ev.SessionStatus.AgentStatus != "idle" {
		t.Fatalf("want agentStatus idle, got %q", ev.SessionStatus.AgentStatus)
	}
}

func TestSessionLiteFromEntity_CarriesBgRunning(t *testing.T) {
	s := &chatSvc{}
	s.addBgRunning(42, "tu-bg")
	sess := &chat_entity.Session{ID: 42, AgentStatus: "idle"}
	lite := s.sessionLiteFromEntity(sess)
	if !lite.BgRunning {
		t.Fatal("want ChatSessionLite.BgRunning=true after addBgRunning")
	}
}

func TestReconcileBgRunningOnFinalize_AddsAndEmits(t *testing.T) {
	rec := &captureEmitter{}
	s := &chatSvc{emitter: rec}
	sess := &chat_entity.Session{}
	sess.ID = 5
	sess.AgentStatus = "idle"
	final := []cagoblocks.ContentBlock{
		&cagoblocks.ToolUseBlock{ID: "bg-1", Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: "bg-1", Kind: "local_agent", Status: "running"},
	}
	s.reconcileBgRunningOnFinalize(context.Background(), sess, final, "stream-5", 0)
	if !s.bgRunningActive(5) {
		t.Fatal("want active after finalize with running bg subagent")
	}
	if len(rec.events) != 1 || !rec.events[0].SessionStatus.BgRunning {
		t.Fatalf("want 1 session_status event with BgRunning=true, got %+v", rec.events)
	}
}

func TestReconcileBgRunningOnComplete_RemovesAndEmits(t *testing.T) {
	rec := &captureEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(11, "bg-done")
	if !s.bgRunningActive(11) {
		t.Fatal("precondition: active")
	}
	sess := &chat_entity.Session{}
	sess.ID = 11
	sess.AgentStatus = "idle"
	s.reconcileBgRunningOnComplete(context.Background(), sess, "bg-done", "stream-11")
	if s.bgRunningActive(11) {
		t.Fatal("want inactive after complete removes bg-done")
	}
	if len(rec.events) != 1 || rec.events[0].SessionStatus.BgRunning {
		t.Fatalf("want 1 session_status event with BgRunning=false, got %+v", rec.events)
	}
}

// Given 一张后台任务卡在没有任何一轮在流的时候结束(agentred 补齐时整批写回更早的消息、
// 没开出新的一轮), When 它退出后台运行集合, Then 新的后台运行标记推到会话级流上 ——
// 没有流名就什么都不推,打开着的界面会一直显示「后台运行中」。
func TestReconcileBgRunningOnComplete_GivenNoTurnStream_ThenItEmitsOnTheSessionStream(t *testing.T) {
	rec := &recordingEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(12, "bg-done")
	sess := &chat_entity.Session{ID: 12, AgentStatus: "idle"}

	s.reconcileBgRunningOnComplete(context.Background(), sess, "bg-done", "")

	got := rec.events()
	if len(got) != 1 {
		t.Fatalf("want 1 session_status event, got %+v", got)
	}
	if got[0].Name != AutonomousStreamName(12) || got[0].Payload.Kind != StreamSessionStatus || got[0].Payload.SessionStatus.BgRunning {
		t.Fatalf("want BgRunning=false session_status on %s, got %+v", AutonomousStreamName(12), got[0])
	}
}

func TestRunningBackgroundCards(t *testing.T) {
	blks := []cagoblocks.ContentBlock{
		// 后台 subagent(显式): Agent tool_use run_in_background=true + running
		&cagoblocks.ToolUseBlock{ID: "bg-1", Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: "bg-1", Kind: "local_agent", Status: "running"},
		// 后台 subagent(默认): Agent 工具默认后台,run_in_background 缺省即后台 → 纳入
		&cagoblocks.ToolUseBlock{ID: "bg-default", Input: map[string]any{}},
		&blocks.SubagentStateBlock{ParentToolCallID: "bg-default", Kind: "local_agent", Status: "running"},
		// 前台(同步) subagent: 显式 run_in_background=false → 不纳入
		&cagoblocks.ToolUseBlock{ID: "fg-1", Input: map[string]any{"run_in_background": false}},
		&blocks.SubagentStateBlock{ParentToolCallID: "fg-1", Kind: "local_agent", Status: "running"},
		// 前台 Bash: local_bash 默认前台,无 run_in_background → 不纳入
		&cagoblocks.ToolUseBlock{ID: "bash-fg", Input: map[string]any{}},
		&blocks.SubagentStateBlock{ParentToolCallID: "bash-fg", Kind: "local_bash", Status: "running"},
		// 后台 Bash: local_bash + run_in_background=true → 纳入
		&cagoblocks.ToolUseBlock{ID: "bash-bg", Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: "bash-bg", Kind: "local_bash", Status: "running"},
		// agrctl send 的卡由派发登记跟踪 → 不纳入
		&cagoblocks.ToolUseBlock{ID: "send", Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: "send", Kind: "local_bash", Origin: "agrctl", Status: "running"},
		// 后台但已完成 → status 非 running → 不纳入
		&cagoblocks.ToolUseBlock{ID: "done-1", Input: map[string]any{"run_in_background": true}},
		&blocks.SubagentStateBlock{ParentToolCallID: "done-1", Kind: "local_agent", Status: "completed"},
	}
	assert.Equal(t, map[string]bgwork.Kind{
		"bg-1": bgwork.Agent, "bg-default": bgwork.Agent, "bash-bg": bgwork.Command,
	}, runningBackgroundCards(blks))
}

// Given 会话的后台运行集合里有进程 pid 名下的任务, When 这个进程已不在(后台活动 channel 关闭),
// Then 它的任务清出集合,新的标记推到会话级流上(这时没有在流的一轮);集合里没有它的任务时什么都不推。
func TestClearBgRunningOnSourceClosed_ClearsSetAndPushesTheFlag(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	prev := chat_repo.Session()
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prev) })
	sessRepo.EXPECT().Find(gomock.Any(), int64(3)).Return(&chat_entity.Session{ID: 3, AgentStatus: "idle"}, nil).Times(1)

	rec := &recordingEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(3, "bg-x")
	if !s.bgRunningActive(3) {
		t.Fatal("precondition: session 3 should be active")
	}
	s.clearBgRunningOnSourceClosed(context.Background(), 3, 0)
	if s.bgRunningActive(3) {
		t.Fatal("want inactive after source closed")
	}
	got := rec.events()
	if len(got) != 1 || got[0].Name != AutonomousStreamName(3) || got[0].Payload.Kind != StreamSessionStatus || got[0].Payload.SessionStatus.BgRunning {
		t.Fatalf("want 1 BgRunning=false session_status on %s, got %+v", AutonomousStreamName(3), got)
	}

	s.clearBgRunningOnSourceClosed(context.Background(), 3, 0)
	if n := len(rec.events()); n != 1 {
		t.Fatalf("want nothing pushed when the process had no task left, got %d events", n)
	}
}

// TestMarkSessionWaiting_CarriesBgRunning verifies that markSessionWaiting emits
// BgRunning=true when the session has an active background subagent.
func TestMarkSessionWaiting_CarriesBgRunning(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	prev := chat_repo.Session()
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prev) })
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	rec := &captureEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(20, "tu-bg")

	sess := &chat_entity.Session{ID: 20, AgentStatus: "running"}
	s.markSessionWaiting(context.Background(), sess, "stream-20")

	if len(rec.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(rec.events))
	}
	ev := rec.events[0]
	if ev.SessionStatus == nil {
		t.Fatal("want session_status event with non-nil SessionStatus")
	}
	if !ev.SessionStatus.BgRunning {
		t.Fatal("want BgRunning=true when bg subagent is active")
	}
}

// TestMarkSessionRunning_CarriesBgRunning verifies that markSessionRunning emits
// BgRunning=true when the session has an active background subagent.
func TestMarkSessionRunning_CarriesBgRunning(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	prev := chat_repo.Session()
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prev) })
	sessRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	rec := &captureEmitter{}
	s := &chatSvc{emitter: rec}
	s.addBgRunning(21, "tu-bg")

	// Start from waiting so markSessionRunning doesn't short-circuit.
	sess := &chat_entity.Session{ID: 21, AgentStatus: "waiting", NeedsAttention: true}
	s.markSessionRunning(context.Background(), sess, "stream-21")

	if len(rec.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(rec.events))
	}
	ev := rec.events[0]
	if ev.SessionStatus == nil {
		t.Fatal("want session_status event with non-nil SessionStatus")
	}
	if !ev.SessionStatus.BgRunning {
		t.Fatal("want BgRunning=true when bg subagent is active")
	}
}

// workRecorder 记下应用级的后台工作事件。
type workRecorder struct{ got []ChatBackgroundWork }

func (r *workRecorder) Emit(_ context.Context, name string, payload any) {
	if name == BackgroundWorkEvent {
		r.got = append(r.got, payload.(ChatBackgroundWork))
	}
}

// fakeWorkSource 是一个会报后台工作清单的 runner。
type fakeWorkSource struct {
	report func(agentruntime.BackgroundWork)
}

func (f *fakeWorkSource) ObserveBackgroundWork(_ int64, fn func(agentruntime.BackgroundWork)) bool {
	f.report = fn
	return true
}

func agentItem(id string) bgwork.Item   { return bgwork.Item{ID: id, Kind: bgwork.Agent} }
func commandItem(id string) bgwork.Item { return bgwork.Item{ID: id, Kind: bgwork.Command} }

// Given 会话的进程报出后台工作清单, When 清单变化, Then 应用级事件带着新的数量;只剩命令时
// 不算有 AI 在干活;数量没变时不重复通知。
func TestBackgroundWork_ReportedListDrivesTheSessionAndTheAppEvent(t *testing.T) {
	rec, src := &workRecorder{}, &fakeWorkSource{}
	s := &chatSvc{emitter: rec}
	s.observeBackgroundWork(4, src)

	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{agentItem("a"), commandItem("c")}})
	assert.True(t, s.bgRunningActive(4))
	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{agentItem("b"), commandItem("c")}})
	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{commandItem("c")}})
	assert.False(t, s.bgRunningActive(4), "只剩命令")
	src.report(agentruntime.BackgroundWork{ProcessID: 1})

	assert.Equal(t, []ChatBackgroundWork{
		{SessionID: 4, BgRunning: true, BgAgents: 1, BgCommands: 1},
		{SessionID: 4, BgCommands: 1},
		{SessionID: 4},
	}, rec.got)
}

// Given 进程自己报清单, Then 它名下的转录卡不再参与判断:漏掉一条完成消息的卡不能让会话一直
// 显示在跑。不报清单的来源(远程会话,进程身份 0)仍按卡片算。
func TestBackgroundWork_ReportedListOverridesCardsOfThatProcess(t *testing.T) {
	s, src := &chatSvc{}, &fakeWorkSource{}
	s.observeBackgroundWork(4, src)
	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{agentItem("a")}})
	s.addProcessBgRunning(4, 1, "tu-a")
	assert.Equal(t, workCounts{agents: 1}, s.workCounts(4), "同一件工作只算一次")

	src.report(agentruntime.BackgroundWork{ProcessID: 1})
	assert.False(t, s.bgRunningActive(4), "卡还停在运行中,以清单为准")

	s.addBgRunning(4, "remote")
	assert.True(t, s.bgRunningActive(4))
}

// Given 会话换过进程, When 旧进程收尾, Then 只清走它自己的;新进程的清单不动。
func TestBackgroundWork_OldProcessExitKeepsTheNewOnesList(t *testing.T) {
	s, src := &chatSvc{}, &fakeWorkSource{}
	s.observeBackgroundWork(4, src)
	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{agentItem("old")}})
	src.report(agentruntime.BackgroundWork{ProcessID: 2, Items: []bgwork.Item{agentItem("new")}})
	assert.Equal(t, 2, s.workCounts(4).agents)

	s.clearProcessBgRunning(4, 1)
	assert.Equal(t, 1, s.workCounts(4).agents)
}

// Given 一次绑定成卡的 agrctl send, Then 从绑定到子会话交出结果,派出它的会话算有 AI 在干活。
func TestBackgroundWork_CtlSendCountsUntilItFinishes(t *testing.T) {
	s := &chatSvc{}
	w := s.WatchCtlSend(90).(*ctlSendWatch)
	w.attach(context.Background(), 4, &noopCtlSendSink{})
	assert.Equal(t, workCounts{agents: 1}, s.workCounts(4))

	w.Finish(context.Background(), CtlSendOutcome{Status: CtlSendCanceled})
	assert.Equal(t, workCounts{}, s.workCounts(4))
}

type noopCtlSendSink struct{}

func (*noopCtlSendSink) mirror(context.Context, []agentruntime.Event, string) {}
func (*noopCtlSendSink) finish(context.Context, int64, CtlSendOutcome)        {}

// 退出确认:主对话已结束但还有 AI 在干活的会话也算;一轮在跑的不重复计;只开着命令的不算。
func TestCountActiveSessions_IncludesBackgroundAgentsOnce(t *testing.T) {
	ctrl := gomock.NewController(t)
	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	prev := chat_repo.Session()
	chat_repo.RegisterSession(sessRepo)
	t.Cleanup(func() { chat_repo.RegisterSession(prev) })
	sessRepo.EXPECT().CountActive(gomock.Any(), []string{"running", "waiting"}).Return(int64(1), nil)
	sessRepo.EXPECT().Find(gomock.Any(), int64(1)).Return(&chat_entity.Session{ID: 1, Status: 1, AgentStatus: "running"}, nil)
	sessRepo.EXPECT().Find(gomock.Any(), int64(2)).Return(&chat_entity.Session{ID: 2, Status: 1, AgentStatus: "idle"}, nil)

	s, src := &chatSvc{}, &fakeWorkSource{}
	s.addBgRunning(1, "a")
	s.addBgRunning(2, "b")
	s.observeBackgroundWork(3, src)
	src.report(agentruntime.BackgroundWork{ProcessID: 1, Items: []bgwork.Item{commandItem("dev server")}})

	n, err := s.CountActiveSessions(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 2, n)
}

func TestBackgroundWorkEventWireName(t *testing.T) {
	assert.Equal(t, "chat:background-work", BackgroundWorkEvent)
}
