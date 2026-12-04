package handlers

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/taskowner"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

const (
	ownerSession                         = int64(42)
	olderProcess  agentruntime.ProcessID = 1
	newerProcess  agentruntime.ProcessID = 2
	newestProcess agentruntime.ProcessID = 3
)

// processTurn 是 pid 这个进程的一轮:与宿主同一份任务归属表。
func processTurn(owners *taskowner.Registry, pid agentruntime.ProcessID, flipper turn.SubagentFlipper) *turn.TurnContext {
	return &turn.TurnContext{
		Stream:          "chat:event:42:1",
		SessionID:       ownerSession,
		ProcessID:       pid,
		TaskOwners:      owners,
		SubagentFlipper: flipper,
	}
}

func claimedBy(owners *taskowner.Registry, taskID string, pid agentruntime.ProcessID) {
	_, _ = owners.Claim(taskowner.KeyFor(ownerSession, taskID, ""), pid, func() error { return nil })
}

// settledCardInTurn 在 acc 里放一张由 tc 那个进程开始、随后以 status 收尾的卡(task T / tool call A)。
func settledCardInTurn(acc *turn.Accumulator, tc *turn.TurnContext, status string) {
	ctx := context.Background()
	_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
		ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
	}, acc, nil, tc)
	_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
		ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{Status: status, Summary: "上一段"},
	}, acc, nil, tc)
}

func TestSubagentStarted_LateStartFromAnOldProcess_InTurn(t *testing.T) {
	Convey("Given the old process's turn holds a settled card for task T", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		oldTurn := processTurn(&owners, olderProcess, &fakeSubagentFlipper{})
		settledCardInTurn(acc, oldTurn, "canceled")

		Convey("And a newer process has since re-invoked task T", func() {
			claimedBy(&owners, "T", newerProcess)

			Convey("When the old process's late task_started for T arrives in its turn", func() {
				emit := &fakeEmit{}
				err := SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
					ToolCallID: "tu-B", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
				}, acc, emit, oldTurn)
				So(err, ShouldBeNil)

				Convey("Then the card stays settled, nothing is recorded as a resume and nothing is shown", func() {
					states := subagentStates(acc.Finalize())
					So(states, ShouldHaveLength, 1)
					So(states[0].Status, ShouldEqual, "canceled")
					So(states[0].Summary, ShouldEqual, "上一段")
					So(states[0].Resumes, ShouldBeEmpty)
					So(emit.events, ShouldBeEmpty)
				})
			})
		})
	})

	Convey("Given a settled card for task T that this same process started", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		tc := processTurn(&owners, olderProcess, &fakeSubagentFlipper{})
		settledCardInTurn(acc, tc, "completed")

		Convey("When the same process re-invokes task T", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, tc)

			Convey("Then the card runs again and the previous status goes into resumes", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].Status, ShouldEqual, "running")
				So(states[0].Resumes, ShouldHaveLength, 1)
				So(states[0].Resumes[0].Status, ShouldEqual, "completed")
			})
		})
	})
}

func TestSubagentStarted_NewerProcessReinvokesTask_InTurn(t *testing.T) {
	Convey("Given an accumulator holding a canceled card for task T owned by the old process", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		settledCardInTurn(acc, processTurn(&owners, olderProcess, &fakeSubagentFlipper{}), "canceled")

		Convey("When a newer process's task_started for T arrives", func() {
			newTurn := processTurn(&owners, newerProcess, &fakeSubagentFlipper{})
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-B", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, newTurn)

			Convey("Then the card runs again, the previous status goes into resumes, and the newer process owns T", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].Status, ShouldEqual, "running")
				So(states[0].Resumes, ShouldHaveLength, 1)
				So(states[0].Resumes[0].Status, ShouldEqual, "canceled")

				ok, _ := owners.WriteIfOwned(taskowner.KeyFor(ownerSession, "T", ""), newerProcess, func() error { return nil })
				So(ok, ShouldBeTrue)
			})
		})
	})
}

func TestSubagentStarted_LateStartFromAnOldProcess_AcrossTurns(t *testing.T) {
	Convey("Given task T's card is in an earlier message and a newer process has re-invoked T", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		claimedBy(&owners, "T", newerProcess)
		flipper := &fakeSubagentFlipper{resumeOwner: "tu-A"}
		acc := turn.New()

		Convey("When the old process's late task_started for T arrives in a later turn of that old process", func() {
			emit := &fakeEmit{}
			err := SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-B", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, emit, processTurn(&owners, olderProcess, flipper))
			So(err, ShouldBeNil)

			Convey("Then the earlier card is not reopened and no second card appears", func() {
				So(flipper.resumeCalls, ShouldBeEmpty)
				So(subagentStates(acc.Finalize()), ShouldBeEmpty)
				So(emit.events, ShouldBeEmpty)
			})
		})

		Convey("When an even newer process re-invokes T", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-C", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, processTurn(&owners, newestProcess, flipper))

			Convey("Then the earlier card is reopened and that process owns T", func() {
				So(flipper.resumeCalls, ShouldHaveLength, 1)
				ok, _ := owners.WriteIfOwned(taskowner.KeyFor(ownerSession, "T", ""), newestProcess, func() error { return nil })
				So(ok, ShouldBeTrue)
			})
		})
	})

	Convey("Given task T was never claimed since startup (its card predates this app run)", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		flipper := &fakeSubagentFlipper{resumeOwner: "tu-A"}

		Convey("When a process re-invokes T, Then the earlier card is reopened", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-B", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, turn.New(), nil, processTurn(&owners, olderProcess, flipper))
			So(flipper.resumeCalls, ShouldHaveLength, 1)
		})
	})
}

func TestSubagentStarted_NewTaskIsOwnedByItsProcess(t *testing.T) {
	Convey("Given a process starts a brand-new task", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "tu-N", Info: agentruntime.SubagentInfo{TaskID: "N", Kind: "local_agent"},
		}, acc, nil, processTurn(&owners, newerProcess, &fakeSubagentFlipper{}))

		Convey("Then its card is created and that process owns the task", func() {
			So(subagentStates(acc.Finalize()), ShouldHaveLength, 1)
			ok, _ := owners.WriteIfOwned(taskowner.KeyFor(ownerSession, "N", ""), newerProcess, func() error { return nil })
			So(ok, ShouldBeTrue)
		})
	})
}

func TestSubagentProgress_LateProgressDoesNotReopenASettledCard(t *testing.T) {
	Convey("Given a settled card", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		tc := processTurn(&owners, olderProcess, &fakeSubagentFlipper{})

		for _, settled := range []string{"completed", "canceled", "unknown"} {
			Convey("When a late progress frame says "+settled+" is running again", func() {
				acc := turn.New()
				settledCardInTurn(acc, tc, settled)
				emit := &fakeEmit{}
				_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
					ToolCallID: "tu-A",
					Info: agentruntime.SubagentInfo{
						Status: "running",
						Runs:   []agentruntime.SubagentRun{{ID: "run-0", Status: "running"}},
					},
				}, acc, emit, tc)

				Convey("Then the card keeps its result", func() {
					states := subagentStates(acc.Finalize())
					So(states[0].Status, ShouldEqual, settled)
					So(states[0].Runs, ShouldBeEmpty)
				})

				Convey("Then the open view is not told the card runs again", func() {
					for _, ev := range emit.events {
						payload, _ := ev.payload.(map[string]any)
						info, _ := payload["info"].(agentruntime.SubagentInfo)
						So(info.Status, ShouldEqual, settled)
						for _, run := range info.Runs {
							So(run.Status, ShouldNotEqual, "running")
						}
					}
				})
			})
		}

		Convey("When a late frame carries a definite result for a canceled card", func() {
			acc := turn.New()
			settledCardInTurn(acc, tc, "canceled")
			_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{Status: "failed"},
			}, acc, nil, tc)

			Convey("Then the result replaces canceled", func() {
				So(subagentStates(acc.Finalize())[0].Status, ShouldEqual, "failed")
			})
		})
	})

	Convey("Given a running card, When progress arrives, Then its snapshot still applies", t, func() {
		ctx := context.Background()
		acc := turn.New()
		tc := processTurn(&taskowner.Registry{}, olderProcess, &fakeSubagentFlipper{})
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
		}, acc, nil, tc)
		_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
			ToolCallID: "tu-A",
			Info:       agentruntime.SubagentInfo{Status: "waiting", Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "waiting"}}},
		}, acc, nil, tc)
		states := subagentStates(acc.Finalize())
		So(states[0].Status, ShouldEqual, "waiting")
		So(states[0].Runs, ShouldHaveLength, 1)
	})
}

func TestSubagentDone_DefiniteLateResultReplacesUnknown(t *testing.T) {
	Convey("Given a card left as unknown, When a late completion arrives from the old process, Then it becomes completed", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		tc := processTurn(&owners, olderProcess, &fakeSubagentFlipper{})
		settledCardInTurn(acc, tc, "unknown")
		claimedBy(&owners, "T", newerProcess)

		_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{Status: "completed", Summary: "结论"},
		}, acc, nil, tc)
		states := subagentStates(acc.Finalize())
		So(states[0].Status, ShouldEqual, "completed")
		So(states[0].Summary, ShouldEqual, "结论")
	})
}

func TestSubagentProgress_BackfilledTaskIDKeepsTheStartingProcessAsOwner(t *testing.T) {
	Convey("Given a task started without a task_id, When progress backfills it, Then the process that started it still owns it under the stored task_id", t, func() {
		ctx := context.Background()
		var owners taskowner.Registry
		acc := turn.New()
		tc := processTurn(&owners, olderProcess, &fakeSubagentFlipper{})
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{Kind: "local_agent"},
		}, acc, nil, tc)
		_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Status: "running"},
		}, acc, nil, tc)

		So(subagentStates(acc.Finalize())[0].TaskID, ShouldEqual, "T")
		// 进程退出时按落库的卡取键:它带着回填的 task_id。
		ok, _ := owners.WriteIfOwned(taskowner.KeyFor(ownerSession, "T", "tu-A"), olderProcess, func() error { return nil })
		So(ok, ShouldBeTrue)
	})
}
