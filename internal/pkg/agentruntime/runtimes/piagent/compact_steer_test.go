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
		receipt, err := r.Steer(ctx, 51, agentruntime.SteerRequest{QueuedID: "q1", Text: "压完接着做"})
		So(err, ShouldBeNil)

		Convey("Then 不送进 pi,压缩结束时作为下一轮交回", func() {
			So(recorder.sent(), ShouldBeEmpty)
			So(receipt, ShouldResemble, agentruntime.SteerReceipt{Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true})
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
		pi := newFakePi()
		r, events, _ := startSteerTurn(t, pi, steerRequest(t))
		modes := make([]agentruntime.DeliveryMode, 0, 3)
		for _, text := range []string{"A", "/compact", "B"} {
			receipt, err := r.Steer(ctx, steerSession, agentruntime.SteerRequest{QueuedID: text, Text: text})
			So(err, ShouldBeNil)
			modes = append(modes, receipt.Mode)
		}

		Convey("Then 只有 A 进这一轮,/compact 与 B 先后各占一轮", func() {
			So(modes, ShouldResemble, []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverAfterTurn})
			pi.Finish(t)
			for range events { //nolint:revive // 等这一轮收尾
			}
			So(pi.said(), ShouldResemble, []string{"work", "A"})
			So(r.DrainPending(ctx, steerSession), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "/compact", Text: "/compact"}})
			So(r.DrainPending(ctx, steerSession), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "B", Text: "B"}})
		})
		Convey("Then B 不能改成插入, /compact 不能立即", func() {
			_, err := r.ChangeSteerMode(ctx, steerSession, "B", agentruntime.DeliverInsert)
			So(errors.Is(err, agentruntime.ErrUnsupported), ShouldBeTrue)
			_, err = r.ChangeSteerMode(ctx, steerSession, "/compact", agentruntime.DeliverNow)
			So(errors.Is(err, agentruntime.ErrUnsupported), ShouldBeTrue)
			pi.Finish(t)
			for range events { //nolint:revive // 等这一轮收尾
			}
		})
	})
}
