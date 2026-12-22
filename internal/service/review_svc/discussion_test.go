package review_svc_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

const testSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestThreads_OpenEditDelete_OwnDraftsOnly_And_ClosedRefusals(t *testing.T) {
	Convey("Given 对话串的新建、编辑、删除与已关闭拒绝", t, func() {
		Convey("When 编辑已发布对话串时，Then 拒绝并返回 ReviewNotDraft", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.threads.EXPECT().Find(env.ctx, int64(10)).Return(&review_entity.Thread{ID: 10, ReviewID: 1, Draft: false}, nil)

			_, err := env.svc.EditThread(env.ctx, &review_svc.EditThreadRequest{
				ReviewID: 1, ThreadID: 10, Body: "改一下",
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewNotDraft)
		})

		Convey("When agent 尝试删除用户的草稿对话串时，Then 拒绝并返回 ReviewNotAuthor", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, []string{"ag-1"}).Return(map[string]int64{"ag-1": 5}, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.threads.EXPECT().Find(env.ctx, int64(10)).Return(&review_entity.Thread{ID: 10, ReviewID: 1, Draft: true}, nil)

			err := env.svc.DeleteThread(env.ctx, &review_svc.DeleteThreadRequest{
				Actor:    review_svc.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-1"},
				ReviewID: 1, ThreadID: 10,
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewNotAuthor)
		})

		Convey("When 向已合并审阅开对话串或发普通评论时，Then 拒绝 ReviewNotOpen；但回复与解决放行", func() {
			env := newReviewTestEnv(t)
			merged := makeReviewEntity(1, sharedreview.StatusMerged, true, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(merged, nil).Times(3)
			env.threads.EXPECT().Find(env.ctx, int64(10)).Return(&review_entity.Thread{ID: 10, ReviewID: 1, Draft: false}, nil)
			env.threads.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)

			_, err := env.svc.OpenThread(env.ctx, &review_svc.OpenThreadRequest{
				ReviewID: 1, Anchor: sharedreview.AnchorCode, Path: "a.go", Side: sharedreview.SideSource, StartLine: 1, EndLine: 1, Body: "hi",
			})
			So(errCodeOf(err), ShouldEqual, code.ReviewNotOpen)

			_, err = env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, Body: "hi"})
			So(errCodeOf(err), ShouldEqual, code.ReviewNotOpen)

			_, err = env.svc.ResolveThread(env.ctx, &review_svc.ResolveThreadRequest{ReviewID: 1, ThreadID: 10, Resolved: true})
			So(err, ShouldBeNil)
		})

		Convey("When 对话串指向还不存在的轮次时，Then 拒绝（与服务端同一口径：1..当前轮）", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)

			_, err := env.svc.OpenThread(env.ctx, &review_svc.OpenThreadRequest{
				ReviewID: 1, Round: row.Round + 98, Anchor: sharedreview.AnchorCode, Path: "a.go",
				Side: sharedreview.SideSource, StartLine: 1, EndLine: 1, Body: "hi",
			})
			So(errCodeOf(err), ShouldEqual, code.InvalidParameter)
		})
	})
}

func TestCommentAndReply_MentionDispatch_And_WithdrawQueued(t *testing.T) {
	Convey("Given 回复、普通评论、@ 派发与排队撤回", t, func() {
		Convey("When 用户在普通评论里 @ 非交付人 agent 时，Then 只发给该 agent、加为审阅者并记 requested 动态", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, []string{"ag-sec"}).Return(map[string]int64{"ag-sec": 8}, nil)
			env.agents.EXPECT().Find(env.ctx, int64(8)).Return(&agent_entity.Agent{
				ID: 8, Name: "SecReviewer", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-sec"},
			}, nil)
			env.activities.EXPECT().Append(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, a *review_entity.Activity) error {
				So(a.Kind, ShouldEqual, sharedreview.ActivityRequested)
				So(a.ToAgentSyncID, ShouldEqual, "ag-sec")
				return nil
			})
			env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil).Times(2) // 一次加审阅者，一次回写新会话
			env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)

			res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{
				ReviewID: 1,
				Body:     "@SecReviewer 帮忙看看安全",
				ToAgents: []string{"ag-sec"},
			})
			So(err, ShouldBeNil)
			So(res.Deliveries, ShouldHaveLength, 1)
			So(res.Deliveries[0].AgentSyncID, ShouldEqual, "ag-sec")
			So(env.messenger.delivered, ShouldHaveLength, 1)
			So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "") // 首次开新会话
		})

		Convey("When agent 评论里带 @ 时，Then 当作纯文本不派发也不加审阅者", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			env.reviews.EXPECT().ResolveAgentIDs(env.ctx, []string{"ag-origin"}).Return(map[string]int64{"ag-origin": 2}, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)

			res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{
				Actor:    review_svc.Actor{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-origin"},
				ReviewID: 1,
				Body:     "@ag-sec 只是文本",
				ToAgents: []string{"ag-sec"},
			})
			So(err, ShouldBeNil)
			So(res.Deliveries, ShouldBeEmpty)
			So(env.messenger.delivered, ShouldBeEmpty)
		})

		Convey("When 评论排队投递后撤回：未取走则 CancelQueued 并删除评论；已取走则拒绝且不删除", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.messenger.deliverFn = func(target review_svc.DeliveryTarget, _ string, _ []chat_svc.SendImage) review_svc.DeliveryResult {
				return review_svc.DeliveryResult{
					Role:         target.Role,
					State:        review_svc.DeliveryStateQueued,
					Conversation: "conv-origin",
					QueueID:      "q-42",
				}
			}
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.comments.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, c *review_entity.Comment) error {
				c.ID = 77
				c.EnsureSyncID()
				return nil
			})
			env.comments.EXPECT().UpdateDelivery(env.ctx, int64(77), "conv-origin", "q-42").Return(nil)

			res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, Body: "稍等一下"})
			So(err, ShouldBeNil)
			So(res.Delivery.State, ShouldEqual, review_svc.DeliveryStateQueued)

			// 撤回成功路径
			cm := &review_entity.Comment{
				ID: 77, ReviewID: 1, ActorKind: sharedreview.ActorUser,
				DeliveredConversation: "conv-origin", DeliveredQueueID: "q-42",
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "cm-77"},
			}
			env.comments.EXPECT().Find(env.ctx, int64(77)).Return(cm, nil)
			env.comments.EXPECT().Delete(env.ctx, int64(77)).Return(nil)
			So(env.svc.WithdrawComment(env.ctx, &review_svc.WithdrawCommentRequest{ReviewID: 1, CommentID: 77}), ShouldBeNil)
			So(env.messenger.canceled, ShouldResemble, [][2]string{{"conv-origin", "q-42"}})

			// 已被取走 → 拒绝且不调用 Delete
			env.messenger.cancelErr = errors.New("already taken")
			env.comments.EXPECT().Find(env.ctx, int64(77)).Return(cm, nil)
			err = env.svc.WithdrawComment(env.ctx, &review_svc.WithdrawCommentRequest{ReviewID: 1, CommentID: 77})
			So(errCodeOf(err), ShouldEqual, code.ReviewCommentAlreadyTaken)
		})
	})
}

func TestWithdraw_OnlyWhenItStopsEveryCopyAndLeavesNoWatch(t *testing.T) {
	queued := func(target review_svc.DeliveryTarget, _ string, _ []chat_svc.SendImage) review_svc.DeliveryResult {
		conv := target.Conversation
		if conv == "" {
			conv = "conv-" + target.AgentSyncID
		}
		return review_svc.DeliveryResult{
			Role: target.Role, State: review_svc.DeliveryStateQueued, Conversation: conv, QueueID: "q-" + conv,
		}
	}

	Convey("Given 一条评论同时排给两位 agent，When 落库，Then 不记可撤回标识：撤回拦不住另一份", t, func() {
		env := newReviewTestEnv(t)
		env.messenger.deliverFn = queued
		row := makeReviewEntity(1, sharedreview.StatusPending, false, []sharedreview.Reviewer{
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-a", Conversation: "conv-a"},
			{Kind: sharedreview.ActorAgent, AgentSyncID: "ag-b", Conversation: "conv-b"},
		})
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		env.reviews.EXPECT().ResolveAgentIDs(env.ctx, gomock.Any()).Return(map[string]int64{"ag-a": 5, "ag-b": 6}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-a"}}, nil).AnyTimes()
		env.agents.EXPECT().Find(env.ctx, int64(6)).Return(&agent_entity.Agent{ID: 6, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-b"}}, nil).AnyTimes()
		env.activities.EXPECT().Append(env.ctx, gomock.Any()).Return(nil).Times(2)
		env.reviews.EXPECT().Update(env.ctx, gomock.Any()).Return(nil)
		env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)
		// 没有 UpdateDelivery 的期望：调用即失败。

		res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, Body: "一起看看", ToAgents: []string{"ag-a", "ag-b"}})

		So(err, ShouldBeNil)
		So(res.Deliveries, ShouldHaveLength, 2)
	})

	Convey("Given 一条排队中的回复已撤回，When 那个会话的当前轮结束，Then 不记「只在对话里回答了」", t, func() {
		env := newReviewTestEnv(t)
		env.messenger.deliverFn = queued
		row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
		th := &review_entity.Thread{ID: 20, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorFile, Path: "doc.md",
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-20"}}
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		// 只在回复时读一次对话串；轮次结束后不得再去读写它。
		env.threads.EXPECT().Find(env.ctx, int64(20)).Return(th, nil)
		var saved *review_entity.Comment
		env.comments.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, c *review_entity.Comment) error {
			c.ID = 77
			saved = c
			return nil
		})
		env.comments.EXPECT().UpdateDelivery(env.ctx, int64(77), "conv-origin", "q-conv-origin").Return(nil)
		_, err := env.svc.Reply(env.ctx, &review_svc.ReplyRequest{ReviewID: 1, ThreadID: 20, Body: "先别改"})
		So(err, ShouldBeNil)
		env.comments.EXPECT().Find(env.ctx, int64(77)).Return(saved, nil)
		env.comments.EXPECT().Delete(env.ctx, int64(77)).Return(nil)
		So(env.svc.WithdrawComment(env.ctx, &review_svc.WithdrawCommentRequest{ReviewID: 1, CommentID: 77}), ShouldBeNil)

		env.svc.OnSessionTurnEnded(env.ctx, chat_svc.TurnEndedEvent{SessionID: 10, ConversationID: "conv-origin", AgentID: 2, MessageID: 888})
	})
}

func TestAttachments_UnknownHashRefused_EnsureUploaded_And_ImageDelivery(t *testing.T) {
	Convey("Given 附件校验、后台上传调度与图片直发", t, func() {
		Convey("When 附件哈希未知时，Then 拒绝写入并返回 AttachmentNotFound", func() {
			env := newReviewTestEnv(t)
			env.atts.EXPECT().Stat(env.ctx, testSHA).Return(nil, attachment_svc.ErrNotFound)

			_, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{
				ReviewID: 1,
				Body:     "看图",
				Attachments: []review_svc.AttachmentRefInput{
					{SHA256: testSHA, Name: "shot.png", MIME: "image/png"},
				},
			})
			So(errCodeOf(err), ShouldEqual, code.AttachmentNotFound)
		})

		Convey("When 评论附带合法图片且目标会话支持图片时，Then 调用 EnsureUploaded 并作为图片附件发出", func() {
			env := newReviewTestEnv(t)
			row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
			env.messenger.exists = map[string]bool{"conv-origin": true}
			env.messenger.acceptsImages = map[string]bool{"conv-origin": true}
			env.atts.EXPECT().Stat(env.ctx, testSHA).Return(&attachment_svc.StatInfo{
				SHA256: testSHA, Size: 12, MIME: "image/png", Local: true,
			}, nil)
			env.atts.EXPECT().EnsureUploaded(env.ctx, []string{testSHA})
			env.atts.EXPECT().Open(env.ctx, testSHA).Return(io.NopCloser(bytes.NewReader([]byte("fake-png-raw"))), &attachment_svc.StatInfo{Size: 12}, nil)
			env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
			env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)

			_, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{
				ReviewID: 1,
				Body:     "请看截图",
				Attachments: []review_svc.AttachmentRefInput{
					{SHA256: testSHA, Name: "shot.png", MIME: "image/png"},
				},
			})
			So(err, ShouldBeNil)
			So(env.messenger.delivered, ShouldHaveLength, 1)
			So(env.messenger.delivered[0].images, ShouldHaveLength, 1)
			So(env.messenger.delivered[0].images[0].Name, ShouldEqual, "shot.png")
		})
	})
}

func TestMarks_SetMarkAndApproveAllMarks(t *testing.T) {
	Convey("Given 清单标记 SetMark 与 ApproveAllMarks", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, false, nil)
		r1 := &review_entity.Activity{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1}
		_ = r1.SetChecklist([]sharedreview.ChecklistItem{
			{ID: "c1", Title: "已完成1", State: sharedreview.ItemDone},
			{ID: "c2", Title: "部分完成", State: sharedreview.ItemPartial, Reason: "缺测试"},
			{ID: "c3", Title: "已完成2", State: sharedreview.ItemDone},
		})
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{r1}, nil)
		env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Mark{
			{ID: 1, ReviewID: 1, Round: 1, ItemID: "c3", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkChanges, Draft: true},
		}, nil)
		env.marks.EXPECT().Create(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, m *review_entity.Mark) error {
			So(m.ItemID, ShouldEqual, "c1")
			So(m.Mark, ShouldEqual, sharedreview.MarkApproved)
			So(m.Draft, ShouldBeTrue)
			return nil
		})

		res, err := env.svc.ApproveAllMarks(env.ctx, &review_svc.ApproveAllMarksRequest{ReviewID: 1})
		So(err, ShouldBeNil)
		So(res.UpdatedCount, ShouldEqual, 1)
		So(res.ItemIDs, ShouldResemble, []string{"c1"})
	})
}

func TestComment_PublishDrafts_SendsDraftsWithoutChangingStatus(t *testing.T) {
	// expectDraftSources 给出一条代码行草稿、一条清单「要改」草稿，外加别人已发布的对话串。
	expectDraftSources := func(env *reviewTestEnv) {
		created := &review_entity.Activity{ID: 1, ReviewID: 1, Kind: sharedreview.ActivityCreated, Round: 1}
		_ = created.SetChecklist([]sharedreview.ChecklistItem{{ID: "c1", Title: "补测试", State: sharedreview.ItemDone}})
		env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Activity{created}, nil)
		env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Thread{
			{ID: 20, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorCode, Path: "a.go", Side: sharedreview.SideSource,
				StartLine: 3, EndLine: 5, Draft: true, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-draft-20"}},
			{ID: 21, ReviewID: 1, Round: 1, Anchor: sharedreview.AnchorCode, Path: "b.go", Side: sharedreview.SideSource,
				StartLine: 1, EndLine: 1, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "th-public-21"}},
		}, nil)
		env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Comment{
			{ID: 30, ReviewID: 1, ThreadID: 20, ActorKind: sharedreview.ActorUser, Body: "这里没处理空值"},
			{ID: 31, ReviewID: 1, ThreadID: 21, ActorKind: sharedreview.ActorAgent, Body: "早就发过的"},
		}, nil)
		env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return([]*review_entity.Mark{
			{ID: 40, ReviewID: 1, Round: 1, ItemID: "c1", ActorKind: sharedreview.ActorUser, Mark: sharedreview.MarkChanges, Draft: true},
		}, nil)
		env.threads.EXPECT().Update(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, th *review_entity.Thread) error {
			So(th.ID, ShouldEqual, int64(20))
			So(th.Draft, ShouldBeFalse)
			return nil
		})
		env.marks.EXPECT().Update(env.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, m *review_entity.Mark) error {
			So(m.ID, ShouldEqual, int64(40))
			So(m.Draft, ShouldBeFalse)
			return nil
		})
	}

	Convey("Given 只写了行评论与清单标记，When 发评论并要求连草稿一起发，Then 草稿全部发布、合成一条消息送到来源会话，不改审阅状态也不建空评论", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		expectDraftSources(env)
		// 没有 Review.Update / ReviewComment.Create / Activity.Append 的期望：调用即失败。

		res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, PublishDrafts: true})

		So(err, ShouldBeNil)
		So(res.CommentID, ShouldEqual, 0)
		So(row.ReviewStatus, ShouldEqual, sharedreview.StatusPending)
		So(env.messenger.delivered, ShouldHaveLength, 1)
		So(env.messenger.delivered[0].target.Conversation, ShouldEqual, "conv-origin")
		text := env.messenger.delivered[0].text
		So(text, ShouldStartWith, "审阅 ")
		So(text, ShouldContainSubstring, "a.go:3-5")
		So(text, ShouldContainSubstring, "这里没处理空值")
		So(text, ShouldContainSubstring, "补测试：要改")
		So(text, ShouldNotContainSubstring, "早就发过的")
	})

	Convey("Given 来源会话正忙，When 文字连同草稿一起发并排队，Then 不记可撤回标识：撤回一条评论收不回已发布的草稿", t, func() {
		env := newReviewTestEnv(t)
		row := makeReviewEntity(1, sharedreview.StatusPending, true, nil)
		env.messenger.deliverFn = func(target review_svc.DeliveryTarget, _ string, _ []chat_svc.SendImage) review_svc.DeliveryResult {
			return review_svc.DeliveryResult{Role: target.Role, State: review_svc.DeliveryStateQueued, Conversation: "conv-origin", QueueID: "q-1"}
		}
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(row, nil)
		expectDraftSources(env)
		env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)
		// 没有 UpdateDelivery 的期望：调用即失败。

		res, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, Body: "整体还行", PublishDrafts: true})

		So(err, ShouldBeNil)
		So(res.Delivery.State, ShouldEqual, review_svc.DeliveryStateQueued)
		So(env.messenger.delivered[0].text, ShouldContainSubstring, "整体还行")
		So(env.messenger.delivered[0].text, ShouldContainSubstring, "这里没处理空值")
	})

	Convey("Given 有草稿但没要求一起发，When 发普通评论，Then 草稿原样留着，连读都不读", t, func() {
		env := newReviewTestEnv(t)
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(makeReviewEntity(1, sharedreview.StatusPending, true, nil), nil)
		env.comments.EXPECT().Create(env.ctx, gomock.Any()).Return(nil)

		_, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, Body: "先说一句"})
		So(err, ShouldBeNil)
	})

	Convey("Given 既没写字也没有草稿，When 要求连草稿一起发，Then 仍以缺内容拒绝", t, func() {
		env := newReviewTestEnv(t)
		env.reviews.EXPECT().Find(env.ctx, int64(1)).Return(makeReviewEntity(1, sharedreview.StatusPending, true, nil), nil)
		env.activities.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
		env.threads.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
		env.comments.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)
		env.marks.EXPECT().ListByReview(env.ctx, int64(1)).Return(nil, nil)

		_, err := env.svc.Comment(env.ctx, &review_svc.CommentRequest{ReviewID: 1, PublishDrafts: true})
		So(errCodeOf(err), ShouldEqual, code.ReviewNeedsContent)
	})
}
