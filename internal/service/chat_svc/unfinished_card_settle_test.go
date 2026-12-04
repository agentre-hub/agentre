package chat_svc

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// 规格 2026-12-01「什么时候处理」→ 桌面端启动时:上一个进程留下的、没有结果的本机原生卡
// (以及旧状态 stopped 的卡)在启动时按「任务的最终状态」收尾;这次启动后重新叫起的任务
// 不能改;单张卡失败只记日志、不挡其余;改过的卡更新已打开的界面、后台运行标记,并以新的
// 持久序号发给网页与 server 的会话副本。

// nativeSettleStartup 是这些用例里的「启动时刻」。
var nativeSettleStartup = time.UnixMilli(1_700_000_000_000)

func setupNativeSettleTest(t *testing.T) (*mock_transcript_repo.MockMessageRepo, *mock_chat_repo.MockSessionRepo, *streamCapture, *chatSvc) {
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
	// 卡所在的消息在这些用例里不关心(发给对端的那一半另有用例):读不到就不发,收尾照做。
	msgRepo.EXPECT().Find(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	rec := &streamCapture{}
	return msgRepo, sessRepo, rec, &chatSvc{emitter: rec}
}

func settledEventsOn(rec *streamCapture, sessionID int64) map[string]string {
	got := map[string]string{}
	for _, e := range rec.events {
		if e.stream == AutonomousStreamName(sessionID) && e.ev.Kind == StreamSubagentDone && e.ev.Subagent != nil {
			got[e.ev.ToolCallID] = e.ev.Subagent.Status
		}
	}
	return got
}

func TestSettleUnfinishedNativeCards(t *testing.T) {
	Convey("Given cards the previous desktop process left without a result", t, func() {
		msgRepo, sessRepo, rec, svc := setupNativeSettleTest(t)
		ctx := context.Background()
		cards := []transcript_repo.UnfinishedCard{
			{SessionID: 7, MessageID: 70, ToolCallID: "tu-agent", TaskID: "t-agent"},
			{SessionID: 7, MessageID: 70, BlockIdx: 1, ToolCallID: "tu-bash", TaskID: "t-bash"},
			{SessionID: 8, MessageID: 80, ToolCallID: "tu-resumed", TaskID: "t-resumed"},
			{SessionID: 9, MessageID: 90, ToolCallID: "tu-broken"},
			{SessionID: 9, MessageID: 91, ToolCallID: "tu-pi"},
		}
		msgRepo.EXPECT().ListUnfinishedNativeCards(gomock.Any(), nativeSettleStartup).Return(cards, nil)

		Convey("When the startup cleanup runs", func() {
			// 这次运行里新进程已经把 t-resumed 重新叫起(认领了它):清理不能碰它。
			_, err := svc.taskOwners.Claim(taskowner.KeyFor(8, "t-resumed", "tu-resumed"), 2, func() error { return nil })
			So(err, ShouldBeNil)
			svc.addBgRunning(7, "tu-agent")
			sessRepo.EXPECT().Find(gomock.Any(), int64(7)).Return(&chat_entity.Session{ID: 7, AgentStatus: "idle"}, nil)

			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), cards[0]).
				Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-agent", Kind: agentruntime.SubagentKindLocalAgent, Status: "canceled"}, nil)
			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), cards[1]).
				Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-bash", Kind: agentruntime.SubagentKindLocalBash, Status: "unknown"}, nil)
			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), cards[3]).Return(nil, errors.New("database is locked"))
			msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), cards[4]).
				Return(&blocks.SubagentStateBlock{ParentToolCallID: "tu-pi", Status: "canceled", Mode: "parallel",
					Runs: []agentruntime.SubagentRun{{ID: "r1", Status: "canceled"}, {ID: "r2", Status: "completed"}}}, nil)

			n, err := svc.SettleUnfinishedNativeCards(ctx, nativeSettleStartup)

			Convey("Then every unclaimed card is settled, the resumed one is untouched and one bad card does not stop the rest", func() {
				So(err, ShouldBeNil)
				So(n, ShouldEqual, 3)
			})

			Convey("Then open UIs see each settled card on the session-level stream, runs included", func() {
				So(settledEventsOn(rec, 7), ShouldResemble, map[string]string{"tu-agent": "canceled", "tu-bash": "unknown"})
				So(settledEventsOn(rec, 9), ShouldResemble, map[string]string{"tu-pi": "canceled"})
				So(settledEventsOn(rec, 8), ShouldBeEmpty)
				for _, e := range rec.events {
					if e.ev.ToolCallID == "tu-pi" {
						So(e.ev.Subagent.Runs, ShouldHaveLength, 2)
						So(e.ev.Subagent.Runs[0].Status, ShouldEqual, "canceled")
						So(e.ev.Subagent.Runs[1].Status, ShouldEqual, "completed")
					}
				}
			})

			Convey("Then the settled card leaves the background-running set and the session's running flag follows", func() {
				So(svc.bgRunningActive(7), ShouldBeFalse)
				var patch *ChatSessionStatusPatch
				for _, e := range rec.events {
					if e.stream == AutonomousStreamName(7) && e.ev.Kind == StreamSessionStatus {
						patch = e.ev.SessionStatus
					}
				}
				So(patch, ShouldNotBeNil)
				So(patch.BgRunning, ShouldBeFalse)
			})
		})
	})

	Convey("Given every card was already settled by an earlier run", t, func() {
		msgRepo, _, rec, svc := setupNativeSettleTest(t)
		card := transcript_repo.UnfinishedCard{SessionID: 7, MessageID: 70, ToolCallID: "tu-agent"}
		msgRepo.EXPECT().ListUnfinishedNativeCards(gomock.Any(), nativeSettleStartup).
			Return([]transcript_repo.UnfinishedCard{card}, nil)
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), card).Return(nil, nil)

		Convey("When the cleanup runs again, Then nothing changes and nothing is pushed", func() {
			n, err := svc.SettleUnfinishedNativeCards(context.Background(), nativeSettleStartup)
			So(err, ShouldBeNil)
			So(n, ShouldEqual, 0)
			So(rec.events, ShouldBeEmpty)
		})
	})

	Convey("Given two unfinished cards in one session that share a tool_call_id", t, func() {
		msgRepo, _, rec, svc := setupNativeSettleTest(t)
		older := transcript_repo.UnfinishedCard{SessionID: 7, MessageID: 70, BlockIdx: 2, ToolCallID: "dup", TaskID: "t-old"}
		newer := transcript_repo.UnfinishedCard{SessionID: 7, MessageID: 72, ToolCallID: "dup", TaskID: "t-new"}
		msgRepo.EXPECT().ListUnfinishedNativeCards(gomock.Any(), nativeSettleStartup).
			Return([]transcript_repo.UnfinishedCard{older, newer}, nil)
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), older).
			Return(&blocks.SubagentStateBlock{ParentToolCallID: "dup", Kind: agentruntime.SubagentKindLocalBash, Status: "unknown"}, nil)
		msgRepo.EXPECT().SettleUnfinishedCard(gomock.Any(), newer).
			Return(&blocks.SubagentStateBlock{ParentToolCallID: "dup", Kind: agentruntime.SubagentKindLocalAgent, Status: "canceled"}, nil)

		Convey("When the startup cleanup runs, Then each card is settled by its own block and both count", func() {
			n, err := svc.SettleUnfinishedNativeCards(context.Background(), nativeSettleStartup)
			So(err, ShouldBeNil)
			So(n, ShouldEqual, 2)
			So(rec.events, ShouldHaveLength, 2)
		})
	})

	Convey("Given the card list cannot be read", t, func() {
		msgRepo, _, _, svc := setupNativeSettleTest(t)
		boom := errors.New("no such table")
		msgRepo.EXPECT().ListUnfinishedNativeCards(gomock.Any(), nativeSettleStartup).Return(nil, boom)

		Convey("When the cleanup runs, Then the error comes back and nothing is written", func() {
			n, err := svc.SettleUnfinishedNativeCards(context.Background(), nativeSettleStartup)
			So(err, ShouldEqual, boom)
			So(n, ShouldEqual, 0)
		})
	})
}

// Given 会话 41 此刻没有任何对端 attach(server 的会话副本早先拉平到了游标 C),更早那条消息里
// 的后台子代理在上一个进程里还在跑
// When 启动清理把它收成已停止
// Then 那张卡的那一帧取了新号;之后从 C 往后拉的对端看到的是原消息里的那张卡、已停止
func TestSettleUnfinishedNativeCards_GivenNoViewerAttached_ThenTheSettledCardTakesANewSeq(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "running"}
	expectCardTranscript(deps, store)
	_, mirrored := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), 0)
	rows := len(deps.ledger.rows)

	card := transcript_repo.UnfinishedCard{SessionID: 41, MessageID: 92, BlockIdx: 2, ToolCallID: "tu-1", TaskID: "t-1"}
	deps.message.EXPECT().ListUnfinishedNativeCards(gomock.Any(), nativeSettleStartup).
		Return([]transcript_repo.UnfinishedCard{card}, nil)
	deps.message.EXPECT().SettleUnfinishedCard(gomock.Any(), card).DoAndReturn(
		func(context.Context, transcript_repo.UnfinishedCard) (*blocks.SubagentStateBlock, error) {
			store.setStatus("canceled")
			return &blocks.SubagentStateBlock{ParentToolCallID: "tu-1", TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "canceled"}, nil
		})

	n, err := deps.svc.SettleUnfinishedNativeCards(ctx, nativeSettleStartup)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Len(t, deps.ledger.rows, rows+1, "只有那张卡的那一帧取了新号")

	_, page := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), mirrored.Cursor)
	require.Len(t, page.Notifications, 1, "游标之后只有改过的那张卡,没有空白回复也没有重复的帧")
	frame, ok := page.Notifications[0].Params.(*wire.EventFrame)
	if !ok {
		t.Fatalf("want an event frame, got %T", page.Notifications[0].Params)
	}
	assert.Greater(t, frame.Seq, mirrored.Cursor)
	done := subagentDoneOf(t, *frame)
	assert.Equal(t, "tu-1", done.ToolCallID, "仍是原消息里的那张卡")
	assert.Equal(t, "canceled", done.Info.Status)
}
