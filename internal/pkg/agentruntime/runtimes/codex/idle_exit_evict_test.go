package codex

import (
	"context"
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
