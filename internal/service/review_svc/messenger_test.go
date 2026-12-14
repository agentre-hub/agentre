package review_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
)

type fakeChatSvc struct {
	chat_svc.ChatSvc
	sendFn         func(ctx context.Context, req *chat_svc.SendRequest) (*chat_svc.SendResponse, error)
	enqueueFn      func(ctx context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error)
	cancelQueuedFn func(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error)
	stopFn         func(ctx context.Context, req *chat_svc.StopRequest) (*chat_svc.StopResponse, error)
}

func (f *fakeChatSvc) Send(ctx context.Context, req *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
	return f.sendFn(ctx, req)
}
func (f *fakeChatSvc) Enqueue(ctx context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
	return f.enqueueFn(ctx, req)
}
func (f *fakeChatSvc) CancelQueued(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error) {
	return f.cancelQueuedFn(ctx, req)
}
func (f *fakeChatSvc) Stop(ctx context.Context, req *chat_svc.StopRequest) (*chat_svc.StopResponse, error) {
	return f.stopFn(ctx, req)
}

func TestChatMessenger_DeliveryFallbacks_CancelQueued_And_CanRunAgrctl(t *testing.T) {
	Convey("Given NewChatMessenger 基于 chat_svc 的投递、排队回退与能力判定", t, func() {
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
		mockEng := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)

		prevSess := chat_repo.Session()
		prevEng := engine_profile_repo.EngineProfile()
		chat_repo.RegisterSession(mockSess)
		engine_profile_repo.RegisterEngineProfile(mockEng)
		t.Cleanup(func() {
			chat_repo.RegisterSession(prevSess)
			engine_profile_repo.RegisterEngineProfile(prevEng)
		})

		fakeChat := &fakeChatSvc{}
		m := review_svc.NewChatMessenger(fakeChat)

		Convey("When 会话忙（ChatSendInFlight）时，Then 回退到 Enqueue 返回 queued 与 queueID", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2, Title: "T",
			}, nil)
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSendInFlight)
			}
			fakeChat.enqueueFn = func(_ context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				So(req.SessionID, ShouldEqual, int64(10))
				So(req.Text, ShouldEqual, "请改")
				return &chat_svc.EnqueueResponse{QueuedID: "q-9"}, nil
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateQueued)
			So(res.QueueID, ShouldEqual, "q-9")
			So(res.Text, ShouldEqual, "请改")
		})

		Convey("When Send 报忙但 Enqueue 报无活跃轮（刚结束），Then 有界重试 Send 并成功发出", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2,
			}, nil)
			sendCalls := 0
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				sendCalls++
				if sendCalls == 1 {
					return nil, i18n.NewError(ctx, code.ChatSendInFlight)
				}
				return &chat_svc.SendResponse{SessionID: 10}, nil
			}
			fakeChat.enqueueFn = func(ctx context.Context, _ *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSteerNoActive)
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(sendCalls, ShouldEqual, 2)
		})

		Convey("When Send 持续忙且 Enqueue 持续报无活跃轮时，Then 到达重试上界后失败不死循环", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2,
			}, nil)
			sendCalls := 0
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				sendCalls++
				return nil, i18n.NewError(ctx, code.ChatSendInFlight)
			}
			fakeChat.enqueueFn = func(ctx context.Context, _ *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSteerNoActive)
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateFailed)
			So(sendCalls, ShouldEqual, 3)
		})

		Convey("When CancelQueued 返回 ChatCancelNotFound 时，Then 映射为 ReviewCommentAlreadyTaken", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{ID: 10, ConversationID: "conv-1"}, nil)
			fakeChat.cancelQueuedFn = func(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error) {
				So(req.SessionID, ShouldEqual, int64(10))
				So(req.QueuedID, ShouldEqual, "q-1")
				return nil, i18n.NewError(ctx, code.ChatCancelNotFound)
			}

			err := m.CancelQueued(ctx, "conv-1", "q-1")
			So(errCodeOf(err), ShouldEqual, code.ReviewCommentAlreadyTaken)
		})

		Convey("When 检查 CanRunAgrctl：Codex read-only 与 builtin 拒绝，workspace-write 放行", func() {
			mockSess.EXPECT().Find(ctx, int64(1)).Return(&chat_entity.Session{ID: 1, EngineProfileID: 100}, nil)
			mockEng.EXPECT().Find(ctx, int64(100)).Return(&engine_profile_entity.EngineProfile{
				ID: 100, Type: string(engine_profile_entity.TypeCodex), Sandbox: "read-only",
			}, nil)
			ok, _, err := m.CanRunAgrctl(ctx, 1)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)

			mockSess.EXPECT().Find(ctx, int64(2)).Return(&chat_entity.Session{ID: 2, EngineProfileID: 101}, nil)
			mockEng.EXPECT().Find(ctx, int64(101)).Return(&engine_profile_entity.EngineProfile{
				ID: 101, Type: string(engine_profile_entity.TypeCodex), Sandbox: "workspace-write",
			}, nil)
			ok, _, err = m.CanRunAgrctl(ctx, 2)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)

			mockSess.EXPECT().Find(ctx, int64(3)).Return(&chat_entity.Session{ID: 3, EngineProfileID: 102}, nil)
			mockEng.EXPECT().Find(ctx, int64(102)).Return(&engine_profile_entity.EngineProfile{
				ID: 102, Type: string(engine_profile_entity.TypeBuiltin),
			}, nil)
			ok, _, err = m.CanRunAgrctl(ctx, 3)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)
		})
	})
}
