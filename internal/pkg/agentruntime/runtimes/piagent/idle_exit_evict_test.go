package piagent

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func piIdleRequest(t *testing.T, sessionID int64) agentruntime.RunRequest {
	return agentruntime.RunRequest{
		Backend:           &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), EnvJSON: "{}"}},
		SessionID:         sessionID,
		ProviderSessionID: "session-old",
		Cwd:               t.TempDir(),
		UserText:          "hello",
	}
}

func poolEventuallyLen(rt *Runtime, want int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rt.pool.Len() == want {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return rt.pool.Len() == want
}

func TestRun_IdlePiProcessExit_LeavesPool(t *testing.T) {
	Convey("Given a Pi RPC process that served a turn and sits idle in the pool", t, func() {
		proc := newRuntimeRPCProcessWithMetadataFailure()
		restore := SetSessionFactoryForTest(runtimeRPCSessionFactory(proc))
		defer restore()
		rt := NewWithPool(nil)
		ctx := context.Background()
		events, result, err := rt.Run(ctx, piIdleRequest(t, 13))
		So(err, ShouldBeNil)
		for range events { //nolint:revive // drain
		}
		defer rt.CloseAllSessions(ctx)
		So(rt.pool.Len(), ShouldEqual, 1)

		Convey("When the process is killed between turns, Then its entry leaves the pool", func() {
			_ = proc.finish()
			So(closedWithin(result.ProcessExit.Exited(), 2*time.Second), ShouldBeTrue)
			So(poolEventuallyLen(rt, 0), ShouldBeTrue)
		})
	})
}
