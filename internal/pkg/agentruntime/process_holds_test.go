package agentruntime

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// awaited 在 d 内调完 awaitIdle 时交回 true。
func awaited(awaitIdle func(), d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		awaitIdle()
	}()
	return closedWithin(done, d)
}

func TestProcessHolds(t *testing.T) {
	Convey("Given a turn of a process registered as the first consumer", t, func() {
		var holds ProcessHolds[int]
		releaseTurn, awaitIdle := holds.Hold(1)
		So(awaitIdle, ShouldNotBeNil)

		Convey("When a watcher of the same process registers too, Then nobody else is asked to wait for the exit", func() {
			releaseWatcher, again := holds.Hold(1)
			So(again, ShouldBeNil)

			Convey("And the wait ends only after both are handled", func() {
				releaseTurn()
				So(awaited(awaitIdle, 20*time.Millisecond), ShouldBeFalse)
				releaseWatcher()
				So(awaited(awaitIdle, time.Second), ShouldBeTrue)
			})
		})

		Convey("When a stream consumer registers only if the process is already watched, Then it holds the wait too", func() {
			releaseStream := holds.HoldExisting(1)
			releaseTurn()
			So(awaited(awaitIdle, 20*time.Millisecond), ShouldBeFalse)
			releaseStream()
			So(awaited(awaitIdle, time.Second), ShouldBeTrue)
		})

		Convey("When a release is called twice, Then it counts once", func() {
			releaseStream := holds.HoldExisting(1)
			releaseStream()
			releaseStream()
			So(awaited(awaitIdle, 20*time.Millisecond), ShouldBeFalse)
			releaseTurn()
			So(awaited(awaitIdle, time.Second), ShouldBeTrue)
		})

		Convey("When the wait has ended, Then a later consumer starts a new wait of its own", func() {
			releaseTurn()
			So(awaited(awaitIdle, time.Second), ShouldBeTrue)
			_, next := holds.Hold(1)
			So(next, ShouldNotBeNil)
		})
	})

	Convey("Given nobody watches a process", t, func() {
		var holds ProcessHolds[int]

		Convey("When a stream consumer registers only if the process is already watched, Then nothing is registered", func() {
			holds.HoldExisting(2)()
			_, awaitIdle := holds.Hold(2)
			So(awaitIdle, ShouldNotBeNil)
		})
	})
}
