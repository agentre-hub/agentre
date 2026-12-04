package codex

import (
	"context"
	"runtime"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// exitingSession 是会报出 app-server 进程退出信号的会话替身。
type exitingSession struct {
	*fakeRuntimeSession
	exited chan struct{}
}

func (s *exitingSession) Exited() <-chan struct{} { return s.exited }

func newExitingSession(sid string) *exitingSession {
	return &exitingSession{
		fakeRuntimeSession: &fakeRuntimeSession{stream: &emptyRuntimeStream{}, sid: sid},
		exited:             make(chan struct{}),
	}
}

func idleCodexRequest(t *testing.T, sessionID int64) agentruntime.RunRequest {
	return agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeCodex), EnvJSON: "{}",
		}},
		SessionID: sessionID, Cwd: t.TempDir(), UserText: "hi",
	}
}

func codexPoolEventuallyLen(pool *agentruntime.CLISessionPool, want int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if pool.Len() == want {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return pool.Len() == want
}

func TestRun_IdleCodexProcessExit_LeavesPool(t *testing.T) {
	Convey("Given a Codex app-server that served a turn and sits idle in the pool", t, func() {
		first, second := newExitingSession("thread-1"), newExitingSession("thread-1")
		sessions := []*exitingSession{first, second}
		restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
			s := sessions[0]
			sessions = sessions[1:]
			return s, nil
		})
		defer restore()
		pool := agentruntime.NewCLISessionPool(8)
		r := NewWithPool(pool)
		run := func(req agentruntime.RunRequest) {
			events, _, err := r.Run(context.Background(), req)
			So(err, ShouldBeNil)
			for range events { //nolint:revive // drain
			}
		}
		req := idleCodexRequest(t, 31)
		run(req)
		So(pool.Len(), ShouldEqual, 1)

		Convey("When the process is killed between turns, Then its entry leaves the pool", func() {
			close(first.exited)
			So(codexPoolEventuallyLen(pool, 0), ShouldBeTrue)
		})

		Convey("When it was already replaced by a newer process, Then the old exit does not evict the new one", func() {
			req.Backend.ReasoningEffort = "high" // 启动身份变了:池驱逐旧的、起新的
			run(req)
			So(pool.Len(), ShouldEqual, 1)
			close(first.exited)
			time.Sleep(50 * time.Millisecond)
			So(pool.Len(), ShouldEqual, 1)
		})
	})
}

// goroutinesSettleAtMost 等 runtime.NumGoroutine 降到 want 以下(刚结束的一轮的协程要一点时间退出)。
func goroutinesSettleAtMost(want int) int {
	deadline := time.Now().Add(2 * time.Second)
	n := runtime.NumGoroutine()
	for n > want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		n = runtime.NumGoroutine()
	}
	return n
}

// goroutinesStable 等 runtime.NumGoroutine 连续几次取样不再变化,交回那时的数。
func goroutinesStable() int {
	n, same := runtime.NumGoroutine(), 0
	for deadline := time.Now().Add(2 * time.Second); same < 5 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		if m := runtime.NumGoroutine(); m == n {
			same++
		} else {
			n, same = m, 0
		}
	}
	return n
}

func TestRun_ReusedCodexProcess_WatchesItsExitOnce(t *testing.T) {
	Convey("Given a pooled Codex app-server reused for many turns", t, func() {
		sess := newExitingSession("thread-1")
		restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
			return sess, nil
		})
		defer restore()
		pool := agentruntime.NewCLISessionPool(8)
		r := NewWithPool(pool)
		run := func() {
			events, _, err := r.Run(context.Background(), idleCodexRequest(t, 32))
			So(err, ShouldBeNil)
			for range events { //nolint:revive // drain
			}
		}
		run()
		base := goroutinesStable()

		Convey("When it serves 40 more turns, Then no goroutine per turn is left waiting for its exit", func() {
			for range 40 {
				run()
			}
			So(goroutinesSettleAtMost(base+5), ShouldBeLessThanOrEqualTo, base+5)
			So(pool.Len(), ShouldEqual, 1)

			Convey("And its exit still evicts it", func() {
				close(sess.exited)
				So(codexPoolEventuallyLen(pool, 0), ShouldBeTrue)
			})
		})
	})
}
