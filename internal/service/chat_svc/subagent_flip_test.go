package chat_svc

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// streamCapture 与 captureEmitter 的区别:保留 stream 名。跨轮翻转的镜像必须落在
// **会话级**流上(派遣卡不在任何 liveBlocks 里,per-turn 流那一路合并必然落空),
// 所以流名本身就是契约的一部分。
type streamCapture struct{ events []streamedEvent }

type streamedEvent struct {
	stream string
	ev     ChatStreamEvent
}

func (c *streamCapture) Emit(_ context.Context, stream string, payload any) {
	if ev, ok := payload.(ChatStreamEvent); ok {
		c.events = append(c.events, streamedEvent{stream: stream, ev: ev})
	}
}

func setupFlipperTest(t *testing.T) (*mock_transcript_repo.MockMessageRepo, *streamCapture, *chatSvc) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
	rec := &streamCapture{}
	return msgRepo, rec, &chatSvc{emitter: rec}
}

// TestSubagentFlipperAdapter_PersistsAndMirrors 是 sess-2825 回归的 chat_svc 一半:
// handler 判定「这条完成帧属于更早的消息」之后,真正把它落到库里并让已打开的界面即时
// 翻转的那一步。
func TestSubagentFlipperAdapter_PersistsAndMirrors(t *testing.T) {
	Convey("Given 会话 42 有一个后台 subagent 记在 bgRunning 集合里", t, func() {
		msgRepo, rec, svc := setupFlipperTest(t)
		sess := &chat_entity.Session{}
		sess.ID = 42
		sess.AgentStatus = "running"
		svc.addBgRunning(42, "toolu-earlier-msg")

		Convey("When 它的完成帧在别人的轮里到达,经 flipper 落地", func() {
			// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
			msgRepo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(42), "toolu-earlier-msg", gomock.Any()).Return(nil, nil)
			msgRepo.EXPECT().
				FlipSubagentStatus(gomock.Any(), int64(42), "toolu-earlier-msg", "", "completed", "报告全文").
				Return("toolu-earlier-msg", nil)

			a := subagentFlipperAdapter{svc: svc, sess: sess, stream: "chat:event:42:99"}
			err := a.FlipSubagentStatus(context.Background(), "toolu-earlier-msg", "", "completed", "报告全文")

			Convey("Then 落库 + 会话级流镜像 subagent_done + 退出 bgRunning 集合", func() {
				So(err, ShouldBeNil)

				var mirror *streamedEvent
				for i := range rec.events {
					if rec.events[i].ev.Kind == StreamSubagentDone {
						mirror = &rec.events[i]
					}
				}
				So(mirror, ShouldNotBeNil)
				// 会话级流:ChatPanel 常驻订阅它,能就地合并进已落库的那张派遣卡。
				So(mirror.stream, ShouldEqual, AutonomousStreamName(42))
				So(mirror.ev.ToolCallID, ShouldEqual, "toolu-earlier-msg")
				So(mirror.ev.Subagent, ShouldNotBeNil)
				So(mirror.ev.Subagent.Status, ShouldEqual, "completed")

				So(svc.bgRunningActive(42), ShouldBeFalse)
			})
		})
	})
}

// TestSubagentFlipperAdapter_ResolvedByTaskID_MirrorsTheOriginalCard 是 sess-4198 的回归:
// SendMessage 恢复与完成落在不同的轮里,完成帧带的是恢复那次的新 tool call。仓储按 task_id
// 找回原卡后,界面镜像和 bgRunning 都必须用原卡的 id —— 报新 id 时前端找不到那张卡,
// 胶囊也会一直把原卡算作运行中。
func TestSubagentFlipperAdapter_ResolvedByTaskID_MirrorsTheOriginalCard(t *testing.T) {
	Convey("Given 原卡 toolu-A(task T)记在 bgRunning 里", t, func() {
		msgRepo, rec, svc := setupFlipperTest(t)
		sess := &chat_entity.Session{}
		sess.ID = 42
		svc.addBgRunning(42, "toolu-A")

		Convey("When 恢复段 toolu-B 的完成帧经 flipper 落地,仓储按 task_id 认出原卡", func() {
			// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
			msgRepo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(42), "toolu-B", gomock.Any()).Return(nil, nil)
			msgRepo.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(42), "T").Return(nil, nil)
			msgRepo.EXPECT().
				FlipSubagentStatus(gomock.Any(), int64(42), "toolu-B", "T", "completed", "报告").
				Return("toolu-A", nil)

			a := subagentFlipperAdapter{svc: svc, sess: sess, stream: "chat:event:42:99"}
			err := a.FlipSubagentStatus(context.Background(), "toolu-B", "T", "completed", "报告")

			Convey("Then 镜像报原卡的 id,原卡退出 bgRunning", func() {
				So(err, ShouldBeNil)
				var mirror *streamedEvent
				for i := range rec.events {
					if rec.events[i].ev.Kind == StreamSubagentDone {
						mirror = &rec.events[i]
					}
				}
				So(mirror, ShouldNotBeNil)
				So(mirror.ev.ToolCallID, ShouldEqual, "toolu-A")
				So(svc.bgRunningActive(42), ShouldBeFalse)
			})
		})
	})
}

// TestSubagentFlipperAdapter_PersistFailedNoMirror 失败路径:落库失败时不得镜像
// 「已完成」——界面翻成 completed 而库里仍是 running,重开会话又变回 running,比一直
// 显示 running 更难排查。错误上抛由 dispatcher 记日志。
func TestSubagentFlipperAdapter_PersistFailedNoMirror(t *testing.T) {
	Convey("落库失败 → 上抛错误且不镜像终态", t, func() {
		msgRepo, rec, svc := setupFlipperTest(t)
		sess := &chat_entity.Session{}
		sess.ID = 42
		svc.addBgRunning(42, "toolu-earlier-msg")

		// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
		msgRepo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(42), "toolu-earlier-msg", gomock.Any()).Return(nil, nil)
		msgRepo.EXPECT().
			FlipSubagentStatus(gomock.Any(), int64(42), "toolu-earlier-msg", "", "failed", "").
			Return("", errors.New("db is locked"))

		a := subagentFlipperAdapter{svc: svc, sess: sess, stream: "chat:event:42:99"}
		err := a.FlipSubagentStatus(context.Background(), "toolu-earlier-msg", "", "failed", "")

		So(err, ShouldNotBeNil)
		for _, e := range rec.events {
			So(e.ev.Kind, ShouldNotEqual, StreamSubagentDone)
		}
		// 落库没成功,集合也不该被清 —— 否则后台任务胶囊先消失、界面却还是 running。
		So(svc.bgRunningActive(42), ShouldBeTrue)
	})
}

// TestSubagentFlipperAdapter_NoSessionNoOp 边界:没有会话上下文时(sess 为 nil /
// 未落库的 id)不得拿 sessionID=0 去扫全库。
func TestSubagentFlipperAdapter_NoSessionNoOp(t *testing.T) {
	Convey("sess 缺失 / 会话 id 为零 → 静默 no-op,不触库", t, func() {
		_, _, svc := setupFlipperTest(t) // repo mock 没有 EXPECT,被调用即 ctrl.Finish 报错

		So(subagentFlipperAdapter{svc: svc}.
			FlipSubagentStatus(context.Background(), "toolu-x", "", "completed", ""), ShouldBeNil)
		So(subagentFlipperAdapter{svc: svc, sess: &chat_entity.Session{}}.
			FlipSubagentStatus(context.Background(), "toolu-x", "", "completed", ""), ShouldBeNil)
	})
}

// TestSubagentFlipperAdapter_Resume_PersistsAndMirrors 是 sess-5258 的回归:跨轮恢复把更早
// 那张卡推回运行态,界面与 bgRunning 也得跟着回来。完成时这两样都收掉了,恢复只改库的话,
// 已打开的界面一直显示「已完成」,会话也不再算作有后台任务。
func TestSubagentFlipperAdapter_Resume_PersistsAndMirrors(t *testing.T) {
	Convey("Given 原卡 toolu-A(task T)已完成、不在 bgRunning 里", t, func() {
		msgRepo, rec, svc := setupFlipperTest(t)
		sess := &chat_entity.Session{}
		sess.ID = 42
		sess.AgentStatus = "running"
		a := subagentFlipperAdapter{svc: svc, sess: sess, stream: "chat:event:42:99"}

		Convey("When 后一轮恢复它,仓储找回原卡", func() {
			// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
			msgRepo.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(42), "T").Return(nil, nil)
			msgRepo.EXPECT().
				ResumeSubagentByTaskID(gomock.Any(), int64(42), "T", "running").
				Return("toolu-A", nil)
			owner, err := a.ResumeSubagentByTaskID(context.Background(), "T", "running")

			Convey("Then 会话级流报原卡运行中,原卡回到 bgRunning,会话状态随之刷新", func() {
				So(err, ShouldBeNil)
				So(owner, ShouldEqual, "toolu-A")

				var mirror, status *streamedEvent
				for i := range rec.events {
					switch rec.events[i].ev.Kind {
					case StreamSubagentStarted:
						mirror = &rec.events[i]
					case StreamSessionStatus:
						status = &rec.events[i]
					}
				}
				So(mirror, ShouldNotBeNil)
				So(mirror.stream, ShouldEqual, AutonomousStreamName(42))
				So(mirror.ev.ToolCallID, ShouldEqual, "toolu-A")
				So(mirror.ev.Subagent, ShouldNotBeNil)
				So(mirror.ev.Subagent.Status, ShouldEqual, "running")

				So(svc.bgRunningActive(42), ShouldBeTrue)
				So(status, ShouldNotBeNil)
				So(status.ev.SessionStatus.BgRunning, ShouldBeTrue)
			})

			Convey("And 恢复的那一段完成后,原卡再次退出 bgRunning", func() {
				// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
				msgRepo.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(42), "toolu-B", gomock.Any()).Return(nil, nil)
				msgRepo.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(42), "T").Return(nil, nil)
				msgRepo.EXPECT().
					FlipSubagentStatus(gomock.Any(), int64(42), "toolu-B", "T", "completed", "报告").
					Return("toolu-A", nil)
				So(a.FlipSubagentStatus(context.Background(), "toolu-B", "T", "completed", "报告"), ShouldBeNil)
				So(svc.bgRunningActive(42), ShouldBeFalse)
			})
		})
	})
}

// TestSubagentFlipperAdapter_Resume_NothingReopened 边界:没有卡被推回运行态(找不到 / 落库
// 失败)时,不得告诉界面它在跑,也不得记进 bgRunning —— 没有谁会来把它移走。
func TestSubagentFlipperAdapter_Resume_NothingReopened(t *testing.T) {
	for name, tc := range map[string]struct{ err error }{
		"仓储找不到这个 task 的卡": {},
		"落库失败":            {err: errors.New("db is locked")},
	} {
		Convey(name+" → 不镜像、不进 bgRunning", t, func() {
			msgRepo, rec, svc := setupFlipperTest(t)
			sess := &chat_entity.Session{}
			sess.ID = 42
			// 卡所在的消息在这里不关心:读不到就不发给对端,落库照做。
			msgRepo.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(42), "T").Return(nil, nil)
			msgRepo.EXPECT().
				ResumeSubagentByTaskID(gomock.Any(), int64(42), "T", "running").
				Return("", tc.err)

			owner, err := subagentFlipperAdapter{svc: svc, sess: sess, stream: "chat:event:42:99"}.
				ResumeSubagentByTaskID(context.Background(), "T", "running")

			So(err, ShouldEqual, tc.err)
			So(owner, ShouldBeEmpty)
			So(rec.events, ShouldBeEmpty)
			So(svc.bgRunningActive(42), ShouldBeFalse)
		})
	}
}
