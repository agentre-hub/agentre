package chat_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// SessionPurposeUserChat 给 ! 命令在新会话态先坐实一个「普通用户会话」用 —— 与 subagent
// 子会话不同:Purpose 必须为空,这样它出现在侧栏、可继续对话(不被 repo 隐藏)。
func TestEnsureSession_UserChat(t *testing.T) {
	Convey("Given SessionPurposeUserChat, When EnsureSession is called, Then it creates a normal idle session with empty Purpose", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
		prev := chat_repo.Session()
		chat_repo.RegisterSession(sessRepo)
		t.Cleanup(func() { chat_repo.RegisterSession(prev) })
		registerEngineProfileForSubagentSession(t, ctrl, int64(9), "acceptEdits")

		ctx := context.Background()

		sessRepo.EXPECT().
			Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
				So(s.AgentID, ShouldEqual, 9)
				So(s.AgentStatus, ShouldEqual, "idle")
				So(s.PermissionMode, ShouldEqual, "acceptEdits")
				So(s.PermissionModeAtLaunch, ShouldEqual, "acceptEdits")
				// 普通用户会话:Purpose 留空(侧栏可见、可续聊),不是隔离子会话。
				So(string(s.Purpose), ShouldEqual, "")
				s.ID = 303
				return nil
			})

		var emitted []string
		svc := chat_svc.NewChat(chat_svc.EmitterFunc(func(_ context.Context, name string, _ any) {
			emitted = append(emitted, name)
		}))
		resp, err := svc.EnsureSession(ctx, &chat_svc.EnsureSessionRequest{
			Purpose:   chat_svc.SessionPurposeUserChat,
			AgentID:   9,
			ProjectID: 0,
			Title:     "",
		})
		So(err, ShouldBeNil)
		So(resp.SessionID, ShouldEqual, 303)
		So(resp.Created, ShouldBeTrue)
		So(emitted, ShouldContain, chat_svc.SessionsChangedEvent)
	})

	Convey("Given SessionPurposeUserChat with agentID=0, When EnsureSession is called, Then it returns an error", t, func() {
		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		_, err := svc.EnsureSession(context.Background(), &chat_svc.EnsureSessionRequest{
			Purpose: chat_svc.SessionPurposeUserChat,
			AgentID: 0,
		})
		So(err, ShouldNotBeNil)
	})
}

// 新建会话没人带模式时用引擎配置的默认模式:! 命令先坐实的会话、agrctl send 派发的会话都一样,
// 配了 bypass 就以 bypass 起手。给了 EngineProfileID(这条会话会钉住的那份引擎配置)时按它算,
// 而不是按成员自己的那份。
func TestEnsureSession_PermissionModeFollowsEngineDefault(t *testing.T) {
	setup := func(t *testing.T, agentDefault string, check func(s *chat_entity.Session)) chat_svc.ChatSvc {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
		prev := chat_repo.Session()
		chat_repo.RegisterSession(sessRepo)
		t.Cleanup(func() { chat_repo.RegisterSession(prev) })
		registerEngineProfileForSubagentSession(t, ctrl, int64(9), agentDefault)
		// 另一份会被钉住的引擎配置(id=13):默认 acceptEdits。
		engine_profile_repo.EngineProfile().(*mock_engine_profile_repo.MockEngineProfileRepo).EXPECT().
			Find(gomock.Any(), int64(13)).
			Return(&engine_profile_entity.EngineProfile{
				ID: 13, Type: string(engine_profile_entity.TypeClaudeCode),
				DefaultPermissionMode: "acceptEdits", Status: consts.ACTIVE,
			}, nil).AnyTimes()
		sessRepo.EXPECT().Create(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
				check(s)
				s.ID = 404
				return nil
			})
		return chat_svc.NewChat(chat_svc.NoopEmitter{})
	}

	Convey("Given the member's engine profile defaults to bypass, When a user chat session is ensured, Then it starts in bypass", t, func() {
		svc := setup(t, "bypassPermissions", func(s *chat_entity.Session) {
			So(s.PermissionMode, ShouldEqual, "bypassPermissions")
			So(s.PermissionModeAtLaunch, ShouldEqual, "bypassPermissions")
		})
		_, err := svc.EnsureSession(context.Background(), &chat_svc.EnsureSessionRequest{
			Purpose: chat_svc.SessionPurposeUserChat, AgentID: 9,
		})
		So(err, ShouldBeNil)
	})

	Convey("Given the session will be pinned to another engine profile, When it is ensured, Then the mode follows that profile", t, func() {
		svc := setup(t, "bypassPermissions", func(s *chat_entity.Session) {
			So(s.PermissionMode, ShouldEqual, "acceptEdits")
		})
		_, err := svc.EnsureSession(context.Background(), &chat_svc.EnsureSessionRequest{
			Purpose: chat_svc.SessionPurposeUserChat, AgentID: 9, EngineProfileID: 13,
		})
		So(err, ShouldBeNil)
	})
}
