package webkitgpu

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

type fakeHost struct {
	trusted   int
	noWebView bool
	live      []Process
	liveErr   error
	killErr   error
	killed    []Process
}

func (f *fakeHost) TrustedPID() (int, bool)           { return f.trusted, !f.noWebView }
func (f *fakeHost) LiveProcesses() ([]Process, error) { return f.live, f.liveErr }
func (f *fakeHost) Kill(p Process) error {
	f.killed = append(f.killed, p)
	return f.killErr
}

func TestWatchdogCheck(t *testing.T) {
	Convey("Given 应用名下有 GPU 进程", t, func() {
		ctx := context.Background()
		now := time.Unix(1_000_000, 0)
		stuck := Process{PID: 100, StartMs: 1}
		host := &fakeHost{live: []Process{stuck}}
		w := newWatchdog(host)
		check := func() {
			w.check(ctx, now)
			now = now.Add(checkInterval)
		}

		Convey("When WebKit 已放弃它而它连续两次检查都还活着, Then 第二次检查才杀掉它", func() {
			check()
			So(host.killed, ShouldBeEmpty)
			check()
			So(host.killed, ShouldResemble, []Process{stuck})
		})

		Convey("When WebKit 正在用它, Then 不杀", func() {
			host.trusted = stuck.PID
			check()
			check()
			check()
			So(host.killed, ShouldBeEmpty)
		})

		Convey("When WebKit 已换上新进程而旧的还挂着, Then 只杀旧的", func() {
			host.trusted = 200
			host.live = []Process{stuck, {PID: 200, StartMs: 2}}
			check()
			check()
			So(host.killed, ShouldResemble, []Process{stuck})
		})

		Convey("When 两次检查之间 WebKit 又认了它, Then 重新计数", func() {
			check()
			host.trusted = stuck.PID
			check()
			host.trusted = 0
			check()
			So(host.killed, ShouldBeEmpty)
		})

		Convey("When 同一个 PID 换成了另一个进程, Then 不沿用旧进程的计数", func() {
			check()
			host.live = []Process{{PID: stuck.PID, StartMs: 99}}
			check()
			So(host.killed, ShouldBeEmpty)
		})

		Convey("When 读不到 WebKit 认的 PID, Then 不杀, 也不沿用之前的计数", func() {
			check()
			host.noWebView = true
			check()
			host.noWebView = false
			check()
			So(host.killed, ShouldBeEmpty)
		})

		Convey("When 枚举进程失败, Then 不杀, 也不沿用之前的计数", func() {
			check()
			host.liveErr = errors.New("sysctl failed")
			check()
			host.liveErr = nil
			check()
			So(host.killed, ShouldBeEmpty)
		})

		Convey("When 新进程一再卡死, Then 一个时间窗内最多杀 maxKills 次, 过了时间窗才恢复", func() {
			for i := range 20 {
				host.live = []Process{{PID: 300 + i/2, StartMs: int64(i / 2)}}
				check()
			}
			So(host.killed, ShouldHaveLength, maxKills)

			now = now.Add(killWindow)
			check()
			So(host.killed, ShouldHaveLength, maxKills+1)
		})

		Convey("When 杀进程失败, Then 也计入次数, 不会无限重试", func() {
			host.killErr = errors.New("operation not permitted")
			for range 20 {
				check()
			}
			So(host.killed, ShouldHaveLength, maxKills)
		})
	})
}
