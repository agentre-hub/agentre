package codex

import (
	"context"
	"errors"
	"sync"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgcodex "github.com/agentre-hub/agentre/pkg/codex"
)

// steerableStream 一直跑到 release,并记下真正送进 codex 的 steer。
type steerableStream struct {
	release chan struct{}
	mu      sync.Mutex
	texts   []string
}

func (s *steerableStream) Next() bool                    { <-s.release; return false }
func (*steerableStream) Event() pkgcodex.Event           { return pkgcodex.Event{} }
func (*steerableStream) SessionID() string               { return "thread-1" }
func (*steerableStream) Interrupt(context.Context) error { return nil }
func (s *steerableStream) Steer(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, text)
	return nil
}

func (s *steerableStream) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

func compactSteerRuntime(t *testing.T, compact bool) (r *Runtime, stream *steerableStream, finish func()) {
	t.Helper()
	stream = &steerableStream{release: make(chan struct{})}
	restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
		return &fakeRuntimeSession{stream: stream, sid: "thread-1"}, nil
	})
	t.Cleanup(restore)
	r = NewWithPool(agentruntime.NewCLISessionPool(8))
	events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend:   &agent_backend_entity.AgentBackend{Type: string(agent_backend_entity.TypeCodex)},
		SessionID: 61, Cwd: t.TempDir(), UserText: "go", Compact: compact, ProviderSessionID: "thread-1",
	})
	require.NoError(t, err)
	var once sync.Once
	finish = func() {
		once.Do(func() { close(stream.release) })
		for range events { //nolint:revive // 等这一轮收尾
		}
	}
	t.Cleanup(func() { once.Do(func() { close(stream.release) }) })
	return r, stream, finish
}

// 压缩期间 codex 拒绝一切插话(cannot steer a compact turn)。
func TestCodexSteer_DuringCompactWaitsForNextTurn(t *testing.T) {
	Convey("Given codex 正在压缩, When 用户排一条消息", t, func() {
		ctx := context.Background()
		r, stream, finish := compactSteerRuntime(t, true)
		So(r.Steer(ctx, 61, "q1", "压完接着做"), ShouldBeNil)

		Convey("Then 不送进 codex,压缩结束时作为下一轮交回", func() {
			So(stream.sent(), ShouldBeEmpty)
			So(r.SteerCancellable(61, "q1"), ShouldBeTrue)
			finish()
			So(r.DrainPending(ctx, 61), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "压完接着做"}})
		})
		Convey("Then 交回之后、下一轮开始前到达的也接得住", func() {
			finish()
			So(r.DrainPending(ctx, 61), ShouldHaveLength, 1)
			So(r.Steer(ctx, 61, "q2", "再补一句"), ShouldBeNil)
			So(r.DrainPending(ctx, 61), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "再补一句"}})
		})
		Convey("Then 用户停止压缩时一并丢弃", func() {
			_, err := r.Abort(ctx, 61, 0)
			So(err, ShouldBeNil)
			finish()
			So(r.DrainPending(ctx, 61), ShouldBeEmpty)
		})
		Convey("Then 会话被关掉时随之作废", func() {
			finish()
			r.CloseSession(ctx, 61)
			So(r.DrainPending(ctx, 61), ShouldBeEmpty)
		})
	})
}

func TestCodexSteer_QueuedCompactHoldsBackWhatFollows(t *testing.T) {
	Convey("Given codex 在跑普通的一轮, When 依次排 A、/compact、B", t, func() {
		ctx := context.Background()
		r, stream, finish := compactSteerRuntime(t, false)
		So(r.Steer(ctx, 61, "a", "A"), ShouldBeNil)
		So(r.Steer(ctx, 61, "c", "/compact"), ShouldBeNil)
		So(r.Steer(ctx, 61, "b", "B"), ShouldBeNil)

		Convey("Then 只有 A 进这一轮,/compact 与 B 先后各占一轮", func() {
			So(stream.sent(), ShouldResemble, []string{"A"})
			finish()
			So(r.DrainPending(ctx, 61), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "c", Text: "/compact"}})
			So(r.DrainPending(ctx, 61), ShouldResemble, []agentruntime.ConsumedSteer{{QueuedID: "b", Text: "B"}})
		})
		Convey("Then 已经送进 codex 的 A 撤不回来", func() {
			So(r.SteerCancellable(61, "a"), ShouldBeFalse)
			_, err := r.CancelSteer(ctx, 61, "a")
			So(errors.Is(err, agentruntime.ErrSteerNotFound), ShouldBeTrue)
			finish()
		})
	})

	Convey("Given 没有在跑的一轮, When 排消息, Then 照旧报无轮可插", t, func() {
		r := NewWithPool(agentruntime.NewCLISessionPool(8))
		So(errors.Is(r.Steer(context.Background(), 62, "q", "/compact"), agentruntime.ErrNoActiveTurn), ShouldBeTrue)
	})
}
