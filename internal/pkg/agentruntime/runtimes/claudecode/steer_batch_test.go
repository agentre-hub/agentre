package claudecode

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
)

func steerBatchRuntime(sid int64) (*Runtime, *claudeActive) {
	r := New()
	r.SetSteerInbox(httpgateway.NewSteerInbox())
	a := &claudeActive{handle: &fakeCCHandle{}, sessionUUID: "uuid-batch"}
	r.cache.Put(sessionKey(sid), a)
	return r, a
}

func steerTexts(items []agentruntime.ConsumedSteer) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

func TestRuntime_Steer_CompactWaitsForItsOwnTurn(t *testing.T) {
	Convey("Given 一轮在跑, When 排进 /compact 和一句后续", t, func() {
		ctx := context.Background()
		r, a := steerBatchRuntime(531)
		a.inTurn.Store(true)
		So(r.Steer(ctx, 531, "q-1", "/compact 保留接口约定"), ShouldBeNil)
		So(r.Steer(ctx, 531, "q-2", "压缩完再做这个"), ShouldBeNil)

		Convey("Then hook 一条都取不走", func() {
			So(r.steer.Drain("uuid-batch"), ShouldBeEmpty)
		})
		Convey("Then 轮末先单独交出 /compact,再交出后续", func() {
			r.markIdle(531)
			So(steerTexts(r.DrainPending(ctx, 531)), ShouldResemble, []string{"/compact 保留接口约定"})
			So(steerTexts(r.DrainPending(ctx, 531)), ShouldResemble, []string{"压缩完再做这个"})
		})
	})
}

func TestRuntime_DrainPending_LeavesQueueToRunningAutonomousTurn(t *testing.T) {
	Convey("Given 主线上正跑着自主续轮, When 取残留", t, func() {
		ctx := context.Background()
		r, a := steerBatchRuntime(532)
		a.enterOutOfBand()
		So(r.Steer(ctx, 532, "q-1", "补一句"), ShouldBeNil)

		Convey("Then 留给那一轮,不往忙着的 CLI 里再塞一轮", func() {
			So(r.DrainPending(ctx, 532), ShouldBeEmpty)
			So(a.inTurn.Load(), ShouldBeFalse)
		})
		Convey("Then 那一轮结束后照常取走", func() {
			a.leaveOutOfBand()
			So(steerTexts(r.DrainPending(ctx, 532)), ShouldResemble, []string{"补一句"})
		})
	})
}

func TestRuntime_Abort_WithdrawsQueueWithoutReportingItConsumed(t *testing.T) {
	Convey("Given 排着普通消息和 /compact, When 用户停止这一轮", t, func() {
		ctx := context.Background()
		r, a := steerBatchRuntime(533)
		a.inTurn.Store(true)
		So(r.Steer(ctx, 533, "q-1", "还没送到"), ShouldBeNil)
		So(r.Steer(ctx, 533, "q-2", "/compact"), ShouldBeNil)
		drained, cancel := r.steer.SubscribeDrain("uuid-batch")
		defer cancel()

		_, err := r.Abort(ctx, 533, 0)
		So(err, ShouldBeNil)

		Convey("Then 没有一条被报成「AI 已取走」", func() {
			So(len(drained), ShouldEqual, 0)
		})
		Convey("Then 队列清空,停止之后不会冒出一次压缩", func() {
			r.markIdle(533)
			So(r.DrainPending(ctx, 533), ShouldBeEmpty)
		})
	})
}
