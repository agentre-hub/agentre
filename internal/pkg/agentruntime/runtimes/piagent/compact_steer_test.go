package piagent

import (
	"context"
	"errors"
	"sync"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// compactSteerSession 的 Close 不写任何字段:停止的收尾会同步关一次、池再异步关一次。
type compactSteerSession struct{ steerHoldSession }

func (*compactSteerSession) Close(context.Context) error { return nil }

func compactSteerRuntime(t *testing.T, compact bool) (r *Runtime, recorder *steerRecorder, finish func()) {
	t.Helper()
	recorder = &steerRecorder{}
	release := make(chan struct{})
	var once sync.Once
	restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (sessionHandle, error) {
		return &compactSteerSession{steerHoldSession{
			modelSwitchSession: modelSwitchSession{fakeSession: fakeSession{
				sid: "pi-session", stream: &blockingStream{release: release},
				interrupter: &recordingInterruptor{called: make(chan struct{}, 1)},
			}},
			steers: recorder,
		}}, nil
	})
	t.Cleanup(restore)
	r = NewWithPool(agentruntime.NewCLISessionPool(8))
	events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend: piBackend(""), SessionID: 51, Cwd: t.TempDir(), UserText: "go", Compact: compact,
	})
	require.NoError(t, err)
	finish = func() {
		once.Do(func() { close(release) })
		for range events { //nolint:revive // 等这一轮收尾
		}
	}
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	return r, recorder, finish
}

// 压缩期间 pi 会把 steer 收进自己的队列,压完却不发,要等下一句才一起带出去。
func TestPiSteer_DuringCompactWaitsForNextTurn(t *testing.T) {
	Convey("Given pi 正在压缩, When 用户排一条消息", t, func() {
		ctx := context.Background()
		r, recorder, finish := compactSteerRuntime(t, true)
		So(r.Steer(ctx, 51, "q1", "压完接着做"), ShouldBeNil)

		Convey("Then 不送进 pi,压缩结束时作为下一轮交回", func() {
			So(recorder.sent(), ShouldBeEmpty)
			So(r.SteerCancellable(51, "q1"), ShouldBeTrue)
			finish()
			So(r.DrainPending(ctx, 51), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "压完接着做"}})
		})
		Convey("Then 压缩结束前撤得回来", func() {
			removed, err := r.CancelSteer(ctx, 51, "q1")
			So(err, ShouldBeNil)
			So(removed, ShouldResemble, []string{"q1"})
			finish()
			So(r.DrainPending(ctx, 51), ShouldBeEmpty)
		})
		Convey("Then 用户停止压缩时一并丢弃", func() {
			_, err := r.Abort(ctx, 51, 0)
			So(err, ShouldBeNil)
			finish()
			So(r.DrainPending(ctx, 51), ShouldBeEmpty)
		})
	})
}

func TestPiSteer_QueuedCompactHoldsBackWhatFollows(t *testing.T) {
	Convey("Given pi 在跑普通的一轮, When 依次排 A、/compact、B", t, func() {
		ctx := context.Background()
		r, recorder, finish := compactSteerRuntime(t, false)
		So(r.Steer(ctx, 51, "a", "A"), ShouldBeNil)
		So(r.Steer(ctx, 51, "c", "/compact"), ShouldBeNil)
		So(r.Steer(ctx, 51, "b", "B"), ShouldBeNil)

		Convey("Then 只有 A 进这一轮,/compact 与 B 先后各占一轮", func() {
			So(recorder.sent(), ShouldResemble, []string{"A"})
			finish()
			So(r.DrainPending(ctx, 51), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "c", Text: "/compact"}})
			So(r.DrainPending(ctx, 51), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "b", Text: "B"}})
		})
		Convey("Then 已经送进 pi 的 A 撤不回来", func() {
			So(r.SteerCancellable(51, "a"), ShouldBeFalse)
			_, err := r.CancelSteer(ctx, 51, "a")
			So(errors.Is(err, agentruntime.ErrSteerNotFound), ShouldBeTrue)
			finish()
		})
	})
}
