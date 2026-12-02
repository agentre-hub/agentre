package taskowner

import (
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

const (
	oldProc agentruntime.ProcessID = 1
	newProc agentruntime.ProcessID = 2
)

// recorder 是一次卡片写入:被调用时记一笔,交回给定的错误。
type recorder struct {
	calls int
	err   error
}

func (r *recorder) write() error {
	r.calls++
	return r.err
}

func TestRegistry_Claim(t *testing.T) {
	key := KeyFor(7, "task-1", "toolu-A")

	Convey("Given a task no process has claimed", t, func() {
		var reg Registry

		Convey("When a process claims it, Then its card write runs and the process owns the task", func() {
			w := &recorder{}
			ok, err := reg.Claim(key, oldProc, w.write)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
			So(w.calls, ShouldEqual, 1)

			owned := &recorder{}
			ok, _ = reg.WriteIfOwned(key, oldProc, owned.write)
			So(ok, ShouldBeTrue)
			So(owned.calls, ShouldEqual, 1)

			unclaimed := &recorder{}
			ok, _ = reg.WriteIfUnclaimed(key, unclaimed.write)
			So(ok, ShouldBeFalse)
			So(unclaimed.calls, ShouldEqual, 0)
		})

		Convey("When the claim's card write fails, Then the task stays unclaimed and the error comes back", func() {
			boom := errors.New("db locked")
			ok, err := reg.Claim(key, oldProc, (&recorder{err: boom}).write)
			So(ok, ShouldBeFalse)
			So(err, ShouldEqual, boom)

			owned := &recorder{}
			ok, _ = reg.WriteIfOwned(key, oldProc, owned.write)
			So(ok, ShouldBeFalse)
			So(owned.calls, ShouldEqual, 0)
			unclaimed := &recorder{}
			ok, _ = reg.WriteIfUnclaimed(key, unclaimed.write)
			So(ok, ShouldBeTrue)
			So(unclaimed.calls, ShouldEqual, 1)
		})
	})

	Convey("Given a task the old process owns", t, func() {
		var reg Registry
		_, _ = reg.Claim(key, oldProc, (&recorder{}).write)

		Convey("When the same process claims it again (it re-invokes the task), Then the write runs", func() {
			w := &recorder{}
			ok, err := reg.Claim(key, oldProc, w.write)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
			So(w.calls, ShouldEqual, 1)
		})

		Convey("When a newer process claims it, Then the newer process owns it from then on", func() {
			w := &recorder{}
			ok, err := reg.Claim(key, newProc, w.write)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
			So(w.calls, ShouldEqual, 1)

			Convey("And the old process can neither write as owner nor claim it back", func() {
				owned := &recorder{}
				ok, err := reg.WriteIfOwned(key, oldProc, owned.write)
				So(err, ShouldBeNil)
				So(ok, ShouldBeFalse)
				So(owned.calls, ShouldEqual, 0)

				late := &recorder{}
				ok, err = reg.Claim(key, oldProc, late.write)
				So(err, ShouldBeNil)
				So(ok, ShouldBeFalse)
				So(late.calls, ShouldEqual, 0)

				newOwner := &recorder{}
				ok, _ = reg.WriteIfOwned(key, newProc, newOwner.write)
				So(ok, ShouldBeTrue)
				So(newOwner.calls, ShouldEqual, 1)
			})
		})

		Convey("When a newer process's claim write fails, Then the old process still owns it", func() {
			_, _ = reg.Claim(key, newProc, (&recorder{err: errors.New("db locked")}).write)

			owned := &recorder{}
			ok, _ := reg.WriteIfOwned(key, oldProc, owned.write)
			So(ok, ShouldBeTrue)
			So(owned.calls, ShouldEqual, 1)
		})
	})

	Convey("Given a stream whose process identity is unknown (zero)", t, func() {
		var reg Registry

		Convey("When nothing owns the task, Then it may still write, but owns nothing", func() {
			w := &recorder{}
			ok, _ := reg.Claim(key, 0, w.write)
			So(ok, ShouldBeTrue)
			So(w.calls, ShouldEqual, 1)

			owned := &recorder{}
			ok, _ = reg.WriteIfOwned(key, 0, owned.write)
			So(ok, ShouldBeFalse)
			So(owned.calls, ShouldEqual, 0)
			unclaimed := &recorder{}
			ok, _ = reg.WriteIfUnclaimed(key, unclaimed.write)
			So(ok, ShouldBeTrue)
		})

		Convey("When a known process owns the task, Then the unknown stream cannot take it", func() {
			_, _ = reg.Claim(key, oldProc, (&recorder{}).write)
			w := &recorder{}
			ok, _ := reg.Claim(key, 0, w.write)
			So(ok, ShouldBeFalse)
			So(w.calls, ShouldEqual, 0)
		})
	})
}

func TestRegistry_WriteIfOwned(t *testing.T) {
	Convey("Given a task no process has claimed, When a process writes as its owner, Then nothing is written", t, func() {
		var reg Registry
		w := &recorder{}
		ok, err := reg.WriteIfOwned(KeyFor(7, "task-1", ""), oldProc, w.write)
		So(err, ShouldBeNil)
		So(ok, ShouldBeFalse)
		So(w.calls, ShouldEqual, 0)
	})

	Convey("Given an owner whose card write fails, When it writes, Then the error comes back and it keeps the task", t, func() {
		var reg Registry
		key := KeyFor(7, "task-1", "")
		_, _ = reg.Claim(key, oldProc, (&recorder{}).write)
		boom := errors.New("db locked")
		ok, err := reg.WriteIfOwned(key, oldProc, (&recorder{err: boom}).write)
		So(ok, ShouldBeFalse)
		So(err, ShouldEqual, boom)

		again := &recorder{}
		ok, _ = reg.WriteIfOwned(key, oldProc, again.write)
		So(ok, ShouldBeTrue)
	})
}

func TestRegistry_CheckIsAtomicWithTheWrite(t *testing.T) {
	Convey("Given the old process is in the middle of an owner write, When a newer process claims the task", t, func() {
		var reg Registry
		key := KeyFor(7, "task-1", "")
		_, _ = reg.Claim(key, oldProc, (&recorder{}).write)

		release := make(chan struct{})
		entered := make(chan struct{})
		oldDone := make(chan struct{})
		var order []string
		go func() {
			defer close(oldDone)
			_, _ = reg.WriteIfOwned(key, oldProc, func() error {
				close(entered)
				<-release
				order = append(order, "old")
				return nil
			})
		}()
		<-entered

		claimed := make(chan struct{})
		go func() {
			defer close(claimed)
			_, _ = reg.Claim(key, newProc, func() error {
				order = append(order, "new")
				return nil
			})
		}()

		Convey("Then the claim waits for the old write, and the old process writes nothing after it", func() {
			select {
			case <-claimed:
				t.Fatal("claim ran while the old owner's write was still in progress")
			case <-time.After(50 * time.Millisecond):
			}
			close(release)
			<-oldDone
			<-claimed
			So(order, ShouldResemble, []string{"old", "new"})

			late := &recorder{}
			ok, _ := reg.WriteIfOwned(key, oldProc, late.write)
			So(ok, ShouldBeFalse)
			So(late.calls, ShouldEqual, 0)
		})
	})
}

func TestKeyFor(t *testing.T) {
	Convey("Given the same CLI task seen under a new tool call (a resume), Then both name one task", t, func() {
		So(KeyFor(7, "task-1", "toolu-B"), ShouldResemble, KeyFor(7, "task-1", "toolu-A"))
	})

	Convey("Given a card without a task id (Pi), Then its tool call names the task", t, func() {
		So(KeyFor(7, "", "toolu-A"), ShouldNotResemble, KeyFor(7, "", "toolu-B"))
		So(KeyFor(7, "", "toolu-A"), ShouldResemble, KeyFor(7, "", "toolu-A"))
	})

	Convey("Given the same task id in two sessions, Then they are different tasks", t, func() {
		So(KeyFor(7, "task-1", ""), ShouldNotResemble, KeyFor(8, "task-1", ""))
	})

	Convey("Given a task id that equals another card's tool call id, Then they are different tasks", t, func() {
		So(KeyFor(7, "x", ""), ShouldNotResemble, KeyFor(7, "", "x"))
	})

	Convey("Given neither a task id nor a tool call, Then no process can own the task", t, func() {
		key := KeyFor(7, "", "")
		var reg Registry
		w := &recorder{}
		ok, _ := reg.Claim(key, oldProc, w.write)
		So(ok, ShouldBeTrue)
		So(w.calls, ShouldEqual, 1)

		owned := &recorder{}
		ok, _ = reg.WriteIfOwned(key, oldProc, owned.write)
		So(ok, ShouldBeFalse)
		So(owned.calls, ShouldEqual, 0)
		unclaimed := &recorder{}
		ok, _ = reg.WriteIfUnclaimed(key, unclaimed.write)
		So(ok, ShouldBeTrue)
		So(unclaimed.calls, ShouldEqual, 1)
	})
}

func TestRegistry_Release(t *testing.T) {
	Convey("Given tasks the old process owns and a task a newer process owns", t, func() {
		var reg Registry
		oldA, oldB, fresh := KeyFor(7, "task-a", ""), KeyFor(8, "", "toolu-b"), KeyFor(7, "task-c", "")
		_, _ = reg.Claim(oldA, oldProc, (&recorder{}).write)
		_, _ = reg.Claim(oldB, oldProc, (&recorder{}).write)
		_, _ = reg.Claim(fresh, newProc, (&recorder{}).write)

		Convey("When the old process's exit handling finishes and releases it", func() {
			reg.Release(oldProc)

			Convey("Then its tasks are forgotten: no process owns them and nothing is kept for them", func() {
				for _, key := range []Key{oldA, oldB} {
					owned := &recorder{}
					ok, _ := reg.WriteIfOwned(key, oldProc, owned.write)
					So(ok, ShouldBeFalse)
					unclaimed := &recorder{}
					ok, _ = reg.WriteIfUnclaimed(key, unclaimed.write)
					So(ok, ShouldBeTrue)
				}
				reg.mu.Lock()
				_, kept := reg.tasks[fresh]
				held := len(reg.tasks)
				reg.mu.Unlock()
				So(kept, ShouldBeTrue)
				// WriteIfUnclaimed 上面那两次查询各留下一个无主条目;旧进程那两条已不在。
				So(held, ShouldEqual, 3)
			})

			Convey("Then the newer process still owns its task", func() {
				owned := &recorder{}
				ok, _ := reg.WriteIfOwned(fresh, newProc, owned.write)
				So(ok, ShouldBeTrue)
				So(owned.calls, ShouldEqual, 1)
			})
		})

		Convey("When a newer process claims a released task while the release runs, Then that claim is kept", func() {
			release := make(chan struct{})
			entered := make(chan struct{})
			writing := make(chan struct{})
			go func() {
				defer close(writing)
				_, _ = reg.WriteIfOwned(oldA, oldProc, func() error {
					close(entered)
					<-release
					return nil
				})
			}()
			<-entered
			claimed := make(chan struct{})
			go func() {
				defer close(claimed)
				_, _ = reg.Claim(oldA, newProc, (&recorder{}).write)
			}()
			released := make(chan struct{})
			go func() {
				defer close(released)
				reg.Release(oldProc)
			}()
			close(release)
			<-writing
			<-claimed
			<-released

			owned := &recorder{}
			ok, _ := reg.WriteIfOwned(oldA, newProc, owned.write)
			So(ok, ShouldBeTrue)
		})
	})
}
