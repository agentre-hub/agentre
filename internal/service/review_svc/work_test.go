package review_svc_test

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func TestStopWork_ResumeWork_RequestReview_And_ChatOnlyReply(t *testing.T) {
	Convey("Given StopWork / ResumeWork / RequestReview / OnSessionTurnEnded", t, func() {
		Convey("When 停止并继续审阅者会话时，Then 调用 Stop 并投递 ResumePrompt", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, []sharedreview.Reviewer{
				{Kind: sharedreview.ActorUser},
				{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev", Conversation: "conv-rev"},
			})
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).Times(2)

			So(env.svc.StopWork(env.ctx, &review_svc.StopWorkRequest{
				ReviewID: 1, Role: sharedreview.RoleReview, AgentSyncID: "ag-rev",
			}), ShouldBeNil)
			So(env.messenger.stopped, ShouldResemble, []string{"conv-rev"})

			d, err := env.svc.ResumeWork(env.ctx, &review_svc.ResumeWorkRequest{
				ReviewID: 1, Role: sharedreview.RoleReview, AgentSyncID: "ag-rev",
			})
			So(err, ShouldBeNil)
			So(d.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "conv-rev")
			So(env.messenger.delivered[0].text, ShouldContainSubstring, "继续")
		})

		Convey("When 界面只带修改方 agent 的 sync id（不带 role）停止并继续，Then 落到来源会话", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusChanges, true, []sharedreview.Reviewer{
				{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-rev", Conversation: "conv-rev"},
			})
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil).Times(2)

			So(env.svc.StopWork(env.ctx, &review_svc.StopWorkRequest{
				ReviewID: 1, AgentSyncID: "ag-origin",
			}), ShouldBeNil)
			So(env.messenger.stopped, ShouldResemble, []string{"conv-origin"})

			d, err := env.svc.ResumeWork(env.ctx, &review_svc.ResumeWorkRequest{
				ReviewID: 1, AgentSyncID: "ag-origin",
			})
			So(err, ShouldBeNil)
			So(d.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "conv-origin")
		})

		Convey("When RequestReview「整理成审阅」：正常发送、重复拒绝、轮次结束后恢复可点、不可运行 agrctl 拒绝", func() {
			env := newReviewTestEnv(t)
			var notifiedKinds [][]string
			sync_svc.SetConfigChangeEmitter(func(kinds []string) {
				notifiedKinds = append(notifiedKinds, append([]string(nil), kinds...))
			})
			t.Cleanup(func() { sync_svc.SetConfigChangeEmitter(nil) })

			env.sessions.EXPECT().Find(env.ctx, int64(10)).Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-10", AgentID: 2, ProjectID: 3, Title: "普通会话",
			}, nil).Times(3)

			st0, err := env.svc.SessionArrangeStatus(env.ctx, 10)
			So(err, ShouldBeNil)
			So(st0.CanRun, ShouldBeTrue)
			So(st0.Arranging, ShouldBeFalse)

			res, err := env.svc.RequestReview(env.ctx, &review_svc.RequestReviewRequest{SessionID: 10, HasCode: true})
			So(err, ShouldBeNil)
			So(res.Delivery.State, ShouldEqual, review_svc.DeliveryStateSent)

			st1, err := env.svc.SessionArrangeStatus(env.ctx, 10)
			So(err, ShouldBeNil)
			So(st1.Arranging, ShouldBeTrue)

			// 已有待处理请求 → ReviewArrangePending
			_, err = env.svc.RequestReview(env.ctx, &review_svc.RequestReviewRequest{SessionID: 10, HasCode: true})
			So(errCodeOf(err), ShouldEqual, code.ReviewArrangePending)

			// 轮次结束后恢复可点并通知前端刷新
			notifiedKinds = nil
			env.svc.OnSessionTurnEnded(env.ctx, chat_svc.TurnEndedEvent{SessionID: 10, ConversationID: "conv-10"})
			So(notifiedKinds, ShouldResemble, [][]string{{syncwire.KindReview}})

			st2, err := env.svc.SessionArrangeStatus(env.ctx, 10)
			So(err, ShouldBeNil)
			So(st2.Arranging, ShouldBeFalse)

			_, err = env.svc.RequestReview(env.ctx, &review_svc.RequestReviewRequest{SessionID: 10, HasCode: false})
			So(err, ShouldBeNil)

			// 只读沙箱无法运行 agrctl → ReviewArrangeUnavailable & ReasonCode = codex_read_only
			env.messenger.canRunAgrctl = false
			env.messenger.cantRunReason = "codex read-only sandbox cannot run agrctl"
			stRO, err := env.svc.SessionArrangeStatus(env.ctx, 11)
			So(err, ShouldBeNil)
			So(stRO.CanRun, ShouldBeFalse)
			So(stRO.ReasonCode, ShouldEqual, "codex_read_only")

			env.sessions.EXPECT().Find(env.ctx, int64(11)).Return(&chat_entity.Session{ID: 11, ConversationID: "conv-11"}, nil)
			_, err = env.svc.RequestReview(env.ctx, &review_svc.RequestReviewRequest{SessionID: 11})
			So(errCodeOf(err), ShouldEqual, code.ReviewArrangeUnavailable)
		})

		Convey("When 对话串回复投递后，agent 仅在对话里回答而未写回对话串，Then 轮次结束时写入 chat_reply_*", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			th := &review_entity.Thread{
				ID: 20, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorFile, Path: "doc.md",
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-20"},
			}
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.threads.EXPECT().Find(env.ctx, int64(20)).Return(th, nil).Times(2)
			env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)

			_, err := env.svc.Reply(env.ctx, &review_svc.ReplyRequest{
				ReviewID: 1, ThreadID: 20, Body: "为什么这么写？",
			})
			So(err, ShouldBeNil)

			// 轮次结束，对话串中没有新的 agent 回复 → 写 chat_reply_*
			env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{
				ID: 2, Name: "Coder", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-origin"},
			}, nil)
			env.comments.EXPECT().ListByThread(env.ctx, int64(20)).Return([]*review_entity.Comment{
				{ID: 1, ThreadID: 20, ActorKind: sharedreview.ActorUser, Createtime: env.now},
			}, nil)
			env.threads.EXPECT().Update(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, updated *review_entity.Thread) error {
				So(updated.ChatReplyConversation, ShouldEqual, "conv-origin")
				So(updated.ChatReplyMessage, ShouldEqual, "888")
				So(updated.ChatReplyAgentID, ShouldEqual, int64(2))
				So(updated.ChatReplyAgentSyncID, ShouldEqual, "ag-origin")
				So(updated.ChatReplyAt, ShouldEqual, env.now)
				return nil
			})

			env.svc.OnSessionTurnEnded(env.ctx, chat_svc.TurnEndedEvent{
				SessionID:      10,
				ConversationID: "conv-origin",
				AgentID:        2,
				MessageID:      888,
			})
		})
	})
}

func TestReviewsOfIssues_And_SourceOfSession(t *testing.T) {
	Convey("Given ReviewsOfIssues 与 SourceOfSession", t, func() {
		env := newReviewTestEnv(t)
		rOpen := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
		rClosed := makeReviewEntity(2, sharedreview.StatusClosed, true, nil)
		rClosed.IssueID = 99
		env.reviews.EXPECT().ListByIssues(env.ctx, []int64{99}).Return([]*review_entity.Review{rOpen, rClosed}, nil)
		env.threads.EXPECT().UnresolvedCounts(env.ctx, []int64{1, 2}).Return(map[int64]int64{1: 3, 2: 5}, nil)
		env.issues.EXPECT().Find(env.ctx, int64(99)).Return(&issue_entity.Issue{ID: 99, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "iss-99"}}, nil)

		chips, err := env.svc.ReviewsOfIssues(env.ctx, []int64{99})
		So(err, ShouldBeNil)
		So(chips[99], ShouldHaveLength, 2)
		So(chips[99][0].Title, ShouldEqual, rOpen.Title)
		So(chips[99][0].UnresolvedCount, ShouldEqual, int64(3))
		So(chips[99][1].Title, ShouldEqual, rClosed.Title)
		So(chips[99][1].UnresolvedCount, ShouldEqual, int64(0)) // 已关闭不显示未解决数

		// SourceOfSession 仅在关联唯一任务时预填 IssueID
		env.sessions.EXPECT().Find(env.ctx, int64(10)).Return(&chat_entity.Session{
			ID: 10, ConversationID: "conv-10", ProjectID: 3, AgentID: 2, Title: "修 bug",
		}, nil)
		env.agents.EXPECT().Find(env.ctx, int64(2)).Return(&agent_entity.Agent{ID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-2"}}, nil)
		env.links.EXPECT().ListBySession(env.ctx, int64(10)).Return([]*session_issue_link_entity.SessionIssueLink{
			{SessionID: 10, IssueID: 99},
		}, nil)
		env.issues.EXPECT().Find(env.ctx, int64(99)).Return(&issue_entity.Issue{ID: 99, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "iss-99"}}, nil)

		src, err := env.svc.SourceOfSession(env.ctx, 10)
		So(err, ShouldBeNil)
		So(src.ProjectID, ShouldEqual, int64(3))
		So(src.IssueID, ShouldEqual, int64(99))
		So(src.OriginTitle, ShouldEqual, "修 bug")
	})
}
