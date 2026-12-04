package claudecode

import (
	"context"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// TestRuntime_StreamsCarryTheirProcessID:宿主按进程认任务归属,每条流都要报出产生它的那个
// claude 进程;进程被换掉之后,新进程的流报的是一个更新的身份。
func TestRuntime_StreamsCarryTheirProcessID(t *testing.T) {
	Convey("Given a claude process spawned for a session", t, func() {
		autoSrc := make(chan *claudecode.AutoTurn, 1)
		actSrc := make(chan *claudecode.SubagentActivity, 1)
		restore := SetSessionFactoryForTest(func(ccLaunchSpec) (ccSessionHandle, error) {
			return &fakeCCHandle{
				id:               "fake-sid",
				autoTurns:        autoSrc,
				subagentActivity: actSrc,
				// usage 非空避免 Run 的 0-frame 兜底把 session evict 掉。
				stream: &eventCCStream{events: []claudecode.Event{
					{Kind: claudecode.EventUsage, Usage: provider.Usage{PromptTokens: 1}},
					{Kind: claudecode.EventDone},
				}},
			}, nil
		})
		defer restore()

		r := New()
		ctx := context.Background()
		run := func() *agentruntime.RunResult {
			events, result, err := r.Run(ctx, agentruntime.RunRequest{
				Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}},
				SessionID: 91,
				Cwd:       t.TempDir(),
				UserText:  "go",
			})
			So(err, ShouldBeNil)
			for range events { //nolint:revive // drain
			}
			return result
		}
		first := run()
		defer r.CloseAllSessions(ctx)

		Convey("Then the user turn reports a process identity", func() {
			So(first.ProcessID, ShouldNotEqual, agentruntime.ProcessID(0))
		})

		Convey("When that process runs an autonomous turn and a background subagent activity", func() {
			turns := r.AutonomousTurns(91)
			activities := r.SubagentActivity(91)
			atEvents := make(chan claudecode.Event, 1)
			atEvents <- claudecode.Event{Kind: claudecode.EventDone}
			close(atEvents)
			autoSrc <- &claudecode.AutoTurn{Events: atEvents, SessionID: "fake-sid", Trigger: "background_task"}
			saEvents := make(chan claudecode.Event, 1)
			saEvents <- claudecode.Event{Kind: claudecode.EventDone}
			close(saEvents)
			actSrc <- &claudecode.SubagentActivity{ToolUseID: "tu-bg", Events: saEvents, SessionID: "fake-sid"}

			var at agentruntime.AutonomousTurn
			select {
			case at = <-turns:
			case <-time.After(2 * time.Second):
				t.Fatal("expected a bridged autonomous turn within 2s")
			}
			for range at.Events { //nolint:revive // drain
			}
			var act agentruntime.SubagentActivity
			select {
			case act = <-activities:
			case <-time.After(2 * time.Second):
				t.Fatal("expected a bridged subagent activity within 2s")
			}
			for range act.Events { //nolint:revive // drain
			}

			Convey("Then both report the process that produced them", func() {
				So(at.ProcessID, ShouldEqual, first.ProcessID)
				So(act.ProcessID, ShouldEqual, first.ProcessID)
			})
		})

		Convey("When the process is replaced by a new one", func() {
			r.cache.Remove(sessionKey(91))
			second := run()

			Convey("Then the new process has a newer identity", func() {
				So(second.ProcessID, ShouldBeGreaterThan, first.ProcessID)
			})
		})
	})
}

func closedWithin(ch <-chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

// TestRuntime_ReportsWhenItsProcessIsGoneAndItsStreamsDrained:宿主只在 agent 进程真的退出、
// 且它消费的流都交完之后才收尾这个进程的任务。用户轮的流关了不算进程退出;进程退出了,
// 还在交付的流也要等它交完。
func TestRuntime_ReportsWhenItsProcessIsGoneAndItsStreamsDrained(t *testing.T) {
	Convey("Given a claude process that ran a user turn and whose autonomous-turn stream is being consumed", t, func() {
		exited := make(chan struct{})
		autoSrc := make(chan *claudecode.AutoTurn)
		restore := SetSessionFactoryForTest(func(ccLaunchSpec) (ccSessionHandle, error) {
			return &fakeCCHandle{
				id:        "fake-sid",
				autoTurns: autoSrc,
				exited:    exited,
				stream: &eventCCStream{events: []claudecode.Event{
					{Kind: claudecode.EventUsage, Usage: provider.Usage{PromptTokens: 1}},
					{Kind: claudecode.EventDone},
				}},
			}, nil
		})
		defer restore()

		r := New()
		ctx := context.Background()
		events, result, err := r.Run(ctx, agentruntime.RunRequest{
			Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}},
			SessionID: 92,
			Cwd:       t.TempDir(),
			UserText:  "go",
		})
		So(err, ShouldBeNil)
		for range events { //nolint:revive // drain
		}
		defer r.CloseAllSessions(ctx)
		turns := r.AutonomousTurns(92)

		So(result.ProcessExit != nil, ShouldBeTrue)
		So(result.ProcessExit.ProcessID(), ShouldEqual, result.ProcessID)
		done := result.ProcessExit.Done(agentruntime.ProcessStreamTurns, agentruntime.ProcessStreamAutonomousTurns)

		Convey("When the process is still alive, Then nothing is reported although the user turn's stream has closed", func() {
			So(closedWithin(result.ProcessExit.Exited(), 30*time.Millisecond), ShouldBeFalse)
			So(closedWithin(done, 30*time.Millisecond), ShouldBeFalse)
		})

		Convey("When the process exits while its autonomous stream is still open", func() {
			close(exited)

			Convey("Then the exit is reported but the drain waits for that stream", func() {
				So(closedWithin(result.ProcessExit.Exited(), time.Second), ShouldBeTrue)
				So(closedWithin(done, 30*time.Millisecond), ShouldBeFalse)
			})

			Convey("Then once that stream closes, the process is reported drained", func() {
				close(autoSrc)
				for range turns { //nolint:revive // drain
				}
				So(closedWithin(done, time.Second), ShouldBeTrue)
			})
		})
	})
}
