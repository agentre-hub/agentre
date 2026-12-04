package chat_svc_test

import (
	"context"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	chat_svc "github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// TestDriveAutonomousTurn_LateStartFromAnOldProcessDoesNotReopenTheTask:同一会话上一个新的
// claude 进程已经重新叫起了任务 T;旧进程还在收尾,它迟到的 task_started 不能再把那张卡推回
// 运行中 —— 卡片此后归新进程。
func TestDriveAutonomousTurn_LateStartFromAnOldProcessDoesNotReopenTheTask(t *testing.T) {
	convey.Convey("Given a new process re-invoked task T in its autonomous turn", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx

		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle", ProviderSessionID: "sess-abc"}
		be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 12, Type: "claudecode"}}
		m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
		m.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(5, nil).AnyTimes()
		m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
				msg.ID = 2001
				return nil
			}).AnyTimes()
		m.message.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		resumes := 0
		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		m.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(100), "T").Return(nil, nil).AnyTimes()
		m.message.EXPECT().ResumeSubagentByTaskID(gomock.Any(), int64(100), "T", "running").
			DoAndReturn(func(context.Context, int64, string, string) (string, error) {
				resumes++
				return "tu-A", nil
			}).AnyTimes()

		turnOf := func(pid agentruntime.ProcessID, toolCallID string) agentruntime.AutonomousTurn {
			m.dbMock.ExpectBegin()
			m.dbMock.ExpectCommit()
			evs := make(chan agentruntime.Event, 3)
			evs <- agentruntime.TextDelta{Text: "接着改"}
			evs <- agentruntime.SubagentStarted{
				ToolCallID: toolCallID,
				Info:       agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}
			close(evs)
			return agentruntime.AutonomousTurn{
				Events:    evs,
				Result:    &agentruntime.RunResult{ProviderSessionID: "sess-abc"},
				Trigger:   "background_task",
				ProcessID: pid,
			}
		}
		chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, turnOf(2, "tu-B"))
		convey.So(resumes, convey.ShouldEqual, 1)

		convey.Convey("When the old process's late task_started for T arrives in its own turn", func() {
			chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, turnOf(1, "tu-C"))

			convey.Convey("Then the earlier card is not reopened again", func() {
				convey.So(resumes, convey.ShouldEqual, 1)
			})
		})

		convey.Convey("When the new process re-invokes T again, Then the card is reopened", func() {
			chat_svc.DriveAutonomousTurnForTest(ctx, m.svc, 100, be, turnOf(2, "tu-D"))
			convey.So(resumes, convey.ShouldEqual, 2)
		})
	})
}
