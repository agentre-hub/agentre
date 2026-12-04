package agentruntime

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// closedWithin 报告 ch 是否在 d 内关闭。
func closedWithin(ch <-chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

func TestProcessExitSource(t *testing.T) {
	Convey("Given an agent process with a user turn still delivering its output", t, func() {
		src := NewProcessExitSource(7)
		closeTurn := src.Open(ProcessStreamTurns)
		done := src.Done(ProcessStreamTurns)

		Convey("Then it reports its process identity and nothing is finished yet", func() {
			So(src.ProcessID(), ShouldEqual, ProcessID(7))
			So(closedWithin(src.Exited(), 20*time.Millisecond), ShouldBeFalse)
			So(closedWithin(done, 20*time.Millisecond), ShouldBeFalse)
		})

		Convey("When the stream closes but the process is still alive, Then the turns are not drained", func() {
			closeTurn()
			So(closedWithin(done, 20*time.Millisecond), ShouldBeFalse)

			Convey("And when the process then exits, Then exit and drain are both reported", func() {
				src.MarkExited()
				So(closedWithin(src.Exited(), time.Second), ShouldBeTrue)
				So(closedWithin(done, time.Second), ShouldBeTrue)
			})
		})

		Convey("When the process exits while the turn is still delivering, Then the turns wait for that turn", func() {
			src.MarkExited()
			So(closedWithin(src.Exited(), time.Second), ShouldBeTrue)
			So(closedWithin(done, 20*time.Millisecond), ShouldBeFalse)

			Convey("And once the turn closes, Then the turns are drained", func() {
				closeTurn()
				So(closedWithin(done, time.Second), ShouldBeTrue)
			})
		})

		Convey("When the process exits, Then a stream nobody opened counts as drained and does not hold up the others", func() {
			activity := src.Done(ProcessStreamSubagentActivity)
			src.MarkExited()
			So(closedWithin(activity, time.Second), ShouldBeTrue)
			So(closedWithin(done, 20*time.Millisecond), ShouldBeFalse)
		})
	})

	Convey("Given an exited process whose streams have all drained", t, func() {
		src := NewProcessExitSource(8)
		src.Open(ProcessStreamAutonomousTurns)()
		src.MarkExited()
		src.MarkExited() // 重复上报退出不出错

		Convey("When a late delivery opens and closes on it, Then the stream stays drained", func() {
			src.Open(ProcessStreamAutonomousTurns)()
			So(closedWithin(src.Drained(ProcessStreamAutonomousTurns), time.Second), ShouldBeTrue)
		})

		Convey("When a host asks for no particular stream, Then done means the process exited", func() {
			So(closedWithin(src.Done(), time.Second), ShouldBeTrue)
		})
	})
}
