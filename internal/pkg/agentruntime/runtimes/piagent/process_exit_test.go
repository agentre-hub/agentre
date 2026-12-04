package piagent

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func closedWithin(ch <-chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

// Pi 的子代理卡也会被认领:每一轮要报出跑它的那个 Pi 进程,宿主才能在进程退出、它的
// 轮次交完之后,只收尾这个进程自己的卡。
func TestRun_ReportsThePiProcessAndWhenItIsGone(t *testing.T) {
	Convey("Given a Pi RPC process that served a turn and stays in the pool", t, func() {
		proc := newRuntimeRPCProcessWithMetadataFailure()
		restore := SetSessionFactoryForTest(runtimeRPCSessionFactory(proc))
		defer restore()
		rt := NewWithPool(nil)
		ctx := context.Background()
		events, result, err := rt.Run(ctx, agentruntime.RunRequest{
			Backend:           &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent), EnvJSON: "{}"}},
			SessionID:         12,
			ProviderSessionID: "session-old",
			Cwd:               t.TempDir(),
			UserText:          "hello",
		})
		So(err, ShouldBeNil)
		for range events { //nolint:revive // drain
		}
		defer rt.CloseAllSessions(ctx)

		Convey("Then the turn reports which process ran it", func() {
			So(result.ProcessID, ShouldNotEqual, agentruntime.ProcessID(0))
			So(result.ProcessExit != nil, ShouldBeTrue)
			So(result.ProcessExit.ProcessID(), ShouldEqual, result.ProcessID)
		})

		Convey("When the process is still alive, Then it is not reported gone", func() {
			So(closedWithin(result.ProcessExit.Done(agentruntime.ProcessStreamTurns), 30*time.Millisecond), ShouldBeFalse)
		})

		Convey("When the session is closed and its process exits, Then the process is reported gone with its turns drained", func() {
			rt.CloseSession(ctx, 12)
			So(closedWithin(result.ProcessExit.Exited(), 2*time.Second), ShouldBeTrue)
			So(closedWithin(result.ProcessExit.Done(agentruntime.ProcessStreamTurns), time.Second), ShouldBeTrue)
		})
	})
}
