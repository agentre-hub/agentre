package handlers

import (
	"context"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

func TestSubagentLifecycle(t *testing.T) {
	Convey("Started → Progress → Done 累计状态", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{ToolUses: 3, LastToolName: "Read", TotalTokens: 1000},
			},
			acc, nil, nil)
		_ = SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{Status: "completed", DurationMs: 1234},
			},
			acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Status, ShouldEqual, "completed")
		So(got.DurationMs, ShouldEqual, 1234)
	})
}

func TestSubagentStarted_PersistsKindAndDescription(t *testing.T) {
	Convey("SubagentStarted 落 kind/description + running", t, func() {
		acc := turn.New()
		err := SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu1",
				Info: agentruntime.SubagentInfo{
					Kind:            "local_bash",
					TaskDescription: "sleep 20",
				},
			}, acc, nil, &turn.TurnContext{})
		So(err, ShouldBeNil)

		blks := acc.Finalize()
		So(blks, ShouldHaveLength, 1)
		sb := blks[0].(*blocks.SubagentStateBlock)
		So(sb.Kind, ShouldEqual, "local_bash")
		So(sb.Description, ShouldEqual, "sleep 20")
		So(sb.Status, ShouldEqual, "running")
	})
}

func TestSubagentStarted_PersistsTaskID(t *testing.T) {
	Convey("SubagentStarted 落 CLI task_id(供 stop_task 定位)", t, func() {
		acc := turn.New()
		err := SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu1",
				Info: agentruntime.SubagentInfo{
					TaskID:          "b0n82mqaj",
					Kind:            "local_agent",
					TaskDescription: "background subagent",
				},
			}, acc, nil, &turn.TurnContext{})
		So(err, ShouldBeNil)

		sb := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(sb.TaskID, ShouldEqual, "b0n82mqaj")
	})
}

func TestSubagentProgress_BackfillsTaskID(t *testing.T) {
	Convey("Started 缺 task_id 时,Progress 帧回填", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu1",
				Info:       agentruntime.SubagentInfo{Kind: "local_agent"},
			}, acc, nil, &turn.TurnContext{})
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "tu1",
				Info:       agentruntime.SubagentInfo{TaskID: "b0n82mqaj", ToolUses: 2},
			}, acc, nil, &turn.TurnContext{})

		sb := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(sb.TaskID, ShouldEqual, "b0n82mqaj")
	})
}

func TestSubagentStarted_ForegroundBash_NoOverlay(t *testing.T) {
	Convey("前台 bash(无 run_in_background)的 local_bash 帧不建 overlay", t, func() {
		acc := turn.New()
		// 真实流里 Bash tool_use 先于 task_started 到达。
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID:    "tu-fg",
			Name:  "Bash",
			Input: map[string]any{"command": "git stash -u"},
		}, "")
		err := SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu-fg",
				Info:       agentruntime.SubagentInfo{Kind: "local_bash", TaskDescription: "Stash"},
			}, acc, nil, &turn.TurnContext{})
		So(err, ShouldBeNil)

		blks := acc.Finalize()
		// 只剩 Bash tool_use,没有 SubagentStateBlock overlay。
		So(blks, ShouldHaveLength, 1)
		for _, b := range blks {
			_, isOverlay := b.(*blocks.SubagentStateBlock)
			So(isOverlay, ShouldBeFalse)
		}
	})
}

func TestSubagentStarted_BackgroundBash_CreatesOverlay(t *testing.T) {
	Convey("run_in_background bash 的 local_bash 帧照常建 overlay", t, func() {
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID:    "tu-bg",
			Name:  "Bash",
			Input: map[string]any{"command": "sleep 20", "run_in_background": true},
		}, "")
		err := SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu-bg",
				Info:       agentruntime.SubagentInfo{Kind: "local_bash", TaskDescription: "sleep 20"},
			}, acc, nil, &turn.TurnContext{})
		So(err, ShouldBeNil)

		var sb *blocks.SubagentStateBlock
		for _, b := range acc.Finalize() {
			if x, ok := b.(*blocks.SubagentStateBlock); ok {
				sb = x
			}
		}
		So(sb, ShouldNotBeNil)
		So(sb.Kind, ShouldEqual, "local_bash")
		So(sb.ParentToolCallID, ShouldEqual, "tu-bg")
		So(sb.Status, ShouldEqual, "running")
	})
}

func TestSubagentDone_DefaultStatus(t *testing.T) {
	Convey("SubagentDone info.Status 空时默认 completed", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "t-2"}, acc, nil, nil)
		_ = SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{ToolCallID: "t-2", Info: agentruntime.SubagentInfo{}},
			acc, nil, nil)
		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Status, ShouldEqual, "completed")
	})
}

// TestSubagentModelHandler_RecordsModelAndEmits 覆盖 R2/R6 的 chat_svc 一半:
// SubagentModel 事件到达时,模型并入既有 overlay 的 Model 字段(供 replay),并 emit
// 一个只带 toolUseId + model 的流事件(不是整个 info/block 快照)。
func TestSubagentModelHandler_RecordsModelAndEmits(t *testing.T) {
	Convey("SubagentModel 命中既有 overlay → 记录 Model + emit 只带模型的事件", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1", Info: agentruntime.SubagentInfo{Kind: "local_agent"}},
			acc, nil, &turn.TurnContext{})

		emit := &fakeEmit{}
		err := SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "task-1", Model: "claude-haiku-4-5-20251001"},
			acc, emit, &turn.TurnContext{Stream: "chat:event:1:2"})
		So(err, ShouldBeNil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Model, ShouldEqual, "claude-haiku-4-5-20251001")

		So(emit.events, ShouldHaveLength, 1)
		So(emit.events[0].stream, ShouldEqual, "chat:event:1:2")
		payload := emit.events[0].payload.(map[string]any)
		So(payload["kind"], ShouldEqual, "subagent_model")
		So(payload["toolUseId"], ShouldEqual, "task-1")
		So(payload["model"], ShouldEqual, "claude-haiku-4-5-20251001")
		// 只带模型 —— 不夹带 toolUses/totalTokens/status 等累计态字段,
		// 避免下游对整个 info/block 结构做浅合并时把已有状态覆盖成空串。
		_, hasStatus := payload["status"]
		So(hasStatus, ShouldBeFalse)
		_, hasInfo := payload["info"]
		So(hasInfo, ShouldBeFalse)
	})
}

// TestSubagentModelHandler_FirstWins 覆盖 R3(A5):同一次派遣只认第一个实际模型,
// 后续内部帧(如子代理内部用小模型做摘要)到达时不得改写已记录的模型。
func TestSubagentModelHandler_FirstWins(t *testing.T) {
	Convey("同一 ToolCallID 第二个模型事件不改写已记录模型", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)

		emit := &fakeEmit{}
		_ = SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "task-1", Model: "claude-opus-5"},
			acc, emit, nil)
		err := SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "task-1", Model: "claude-haiku-4-5-20251001"},
			acc, emit, nil)
		So(err, ShouldBeNil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		// first-wins: 第二次帧不应改写。
		So(got.Model, ShouldEqual, "claude-opus-5")
		// 拒绝改写的第二次不应再 emit(只有第一次成功记录才 emit)。
		So(emit.events, ShouldHaveLength, 1)
	})
}

// TestSubagentModelHandler_EmptyModelNoOp 防御性兜底:任务 1 的契约是 claudecode
// 只在 message.model 非空时才产出 SubagentModel 事件,但 handler 自己不应该假设
// 上游永远守约 —— 空模型不该写入累计态,也不该 emit 一个「宣称观测到模型」但其实
// 什么都没有的事件。
func TestSubagentModelHandler_EmptyModelNoOp(t *testing.T) {
	Convey("Model 为空 → 不写入、不 emit", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)

		emit := &fakeEmit{}
		err := SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "task-1", Model: ""},
			acc, emit, nil)
		So(err, ShouldBeNil)
		So(emit.events, ShouldHaveLength, 0)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Model, ShouldEqual, "")
	})
}

// TestSubagentModelHandler_OrphanNoEmit 命中不到既有 overlay(如前台 bash 从未
// track,或 tool_use id 拼写不一致)时不应 emit 孤儿事件,呼应 Progress/Done handler
// 的既有约定(见 trackSubagentState 注释)。
func TestSubagentModelHandler_OrphanNoEmit(t *testing.T) {
	Convey("无匹配 overlay → 不 emit、不 panic", t, func() {
		acc := turn.New()
		emit := &fakeEmit{}
		err := SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "no-such-task", Model: "claude-opus-5"},
			acc, emit, nil)
		So(err, ShouldBeNil)
		So(emit.events, ShouldHaveLength, 0)
		So(acc.Finalize(), ShouldHaveLength, 0)
	})
}

// TestSubagentModelHandler_DoesNotClobberProgress 覆盖 R4(A6):模型事件只更新
// Model 字段,已累计的 toolUses/totalTokens/status 三处都不得被清零或改写。
func TestSubagentModelHandler_DoesNotClobberProgress(t *testing.T) {
	Convey("模型事件到达前后,既有累计态原样保留", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{ToolUses: 3, TotalTokens: 14500},
			}, acc, nil, nil)

		_ = SubagentModelHandler{}.Apply(context.Background(),
			agentruntime.SubagentModel{ToolCallID: "task-1", Model: "claude-opus-5"},
			acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.ToolUses, ShouldEqual, 3)
		So(got.TotalTokens, ShouldEqual, 14500)
		So(got.Status, ShouldEqual, "running")
		So(got.Model, ShouldEqual, "claude-opus-5")
	})
}

// TestSubagentProgressHandler_CopiesDurationMs 覆盖 R10/A11:task_progress 帧携带的
// duration_ms 必须并入累计态,运行中的耗时才能跳动(此前 SubagentProgressHandler 只抄
// TotalTokens/LastToolName/ToolUses,DurationMs 只在 Done 时才写入)。
func TestSubagentProgressHandler_CopiesDurationMs(t *testing.T) {
	Convey("Progress 帧的 DurationMs 写入累计态", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{TotalTokens: 12056, ToolUses: 1, DurationMs: 1959},
			}, acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.DurationMs, ShouldEqual, 1959)
	})
}

// TestSubagentProgressHandler_ZeroDurationMsDoesNotClobber 边界:同一子代理稍后一帧
// DurationMs 为 0(帧未带该字段/异常帧)不应把已记录的耗时清零 —— 与 R4 的
// "不得清空既有累计态" 同一思路。
func TestSubagentProgressHandler_ZeroDurationMsDoesNotClobber(t *testing.T) {
	Convey("后续 Progress 帧 DurationMs=0 不清空已记录耗时", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{DurationMs: 1959},
			}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{DurationMs: 0, ToolUses: 2},
			}, acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.DurationMs, ShouldEqual, 1959)
		So(got.ToolUses, ShouldEqual, 2)
	})
}

// TestSubagentDoneHandler_ZeroDurationMsDoesNotClobber 覆盖 wrap-up 复审 Finding 2:
// SubagentProgressHandler 的 DurationMs 写入已经有零值守卫(见上面
// TestSubagentProgressHandler_ZeroDurationMsDoesNotClobber),但 SubagentDoneHandler 仍是
// 无条件赋值 `b.DurationMs = r.Info.DurationMs`。一帧不带 usage 对象的 task_notification
// 解码成零值 taskUsage{}(DurationMs==0)到达 Done 时,会把 Progress 阶段已累计的耗时清零 ——
// 与 R4「部分更新不得清空既有累计态」同一条不变量,两个 handler 的守卫必须对齐。
func TestSubagentDoneHandler_ZeroDurationMsDoesNotClobber(t *testing.T) {
	Convey("Done 帧 DurationMs=0 不清空 Progress 阶段已累计的耗时", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{DurationMs: 1959},
			}, acc, nil, nil)
		_ = SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{Status: "completed", DurationMs: 0},
			}, acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Status, ShouldEqual, "completed")
		So(got.DurationMs, ShouldEqual, 1959)
	})
}

// TestSubagentProgressHandler_ZeroTotalTokensAndToolUsesDoesNotClobber 覆盖 wrap-up
// 复审第二轮 Finding 1:同一个 mutate 块里,DurationMs 已经有「0 值不覆盖已记录值」的
// 守卫(见 TestSubagentProgressHandler_ZeroDurationMsDoesNotClobber),但 TotalTokens
// 与 ToolUses 仍是无条件赋值。三者来自同一个 CLI usage 对象(taskUsage,值类型无
// 存在性区分):task_progress 帧偶尔缺 usage,解码成零值后若无条件赋值,会把已经
// 攒起来的 token 数与工具数抹回 0(transcript_repo/message.go 的 patch 也记着这一点)。
func TestSubagentProgressHandler_ZeroTotalTokensAndToolUsesDoesNotClobber(t *testing.T) {
	Convey("后续 Progress 帧 TotalTokens/ToolUses=0 不清空已记录的累计态", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{TotalTokens: 14096, ToolUses: 1, DurationMs: 4254},
			}, acc, nil, nil)
		// 下一帧不带 usage(如 task_notification),解码成零值 —— 不该清空。
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{TotalTokens: 0, ToolUses: 0, DurationMs: 0},
			}, acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.TotalTokens, ShouldEqual, 14096)
		So(got.ToolUses, ShouldEqual, 1)
		So(got.DurationMs, ShouldEqual, 4254)
	})
}

// TestSubagentDoneHandler_ZeroTotalTokensAndToolUsesDoesNotClobber 是上一条测试在
// SubagentDoneHandler 上的镜像:一帧不带 usage 对象的 task_notification 到达 Done 时,
// 同样不该把 Progress 阶段已累计的 TotalTokens/ToolUses 清零。
func TestSubagentDoneHandler_ZeroTotalTokensAndToolUsesDoesNotClobber(t *testing.T) {
	Convey("Done 帧 TotalTokens/ToolUses=0 不清空 Progress 阶段已累计的值", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "task-1"}, acc, nil, nil)
		_ = SubagentProgressHandler{}.Apply(context.Background(),
			agentruntime.SubagentProgress{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{TotalTokens: 14096, ToolUses: 1, DurationMs: 4254},
			}, acc, nil, nil)
		_ = SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{
				ToolCallID: "task-1",
				Info:       agentruntime.SubagentInfo{Status: "completed", TotalTokens: 0, ToolUses: 0, DurationMs: 0},
			}, acc, nil, nil)

		got := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(got.Status, ShouldEqual, "completed")
		So(got.TotalTokens, ShouldEqual, 14096)
		So(got.ToolUses, ShouldEqual, 1)
		So(got.DurationMs, ShouldEqual, 4254)
	})
}

// MarkRunningSubagentsCancelled 是 turn abort 收尾的补救：用户 Stop 后 runtime 不会
// 再来 SubagentDone，外层累计态和 normalized runs 的 waiting/running 都必须落为
// canceled；已经 terminal 的证据保持不动。
func TestSubagentLifecycle_NormalizedSnapshotsReplaceAtomically(t *testing.T) {
	Convey("Given a normalized two-run snapshot, When progress and done snapshots arrive, Then runs replace as whole snapshots and a snapshot that omits Runs does not clear them", t, func() {
		acc := turn.New()
		startedRuns := []agentruntime.SubagentRun{
			{ID: "run-0", Index: 0, Task: "inspect", Status: "running"},
			{ID: "run-1", Index: 1, Task: "test", Status: "waiting"},
		}
		_ = SubagentStartedHandler{}.Apply(context.Background(), agentruntime.SubagentStarted{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{Mode: "parallel", Runs: startedRuns, Status: "running"},
		}, acc, nil, nil)

		state := acc.Finalize()[0].(*blocks.SubagentStateBlock)
		So(state.Mode, ShouldEqual, "parallel")
		So(state.Runs, ShouldResemble, startedRuns)
		startedRuns[0].Status = "failed"
		So(state.Runs[0].Status, ShouldEqual, "running")

		progressRuns := []agentruntime.SubagentRun{
			{ID: "run-0", Index: 0, Task: "inspect", Status: "completed", Summary: "done"},
			{ID: "run-1", Index: 1, Task: "test", Status: "running", LastToolName: "bash"},
		}
		_ = SubagentProgressHandler{}.Apply(context.Background(), agentruntime.SubagentProgress{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{Mode: "parallel", Runs: progressRuns, Status: "running"},
		}, acc, nil, nil)
		So(state.Runs, ShouldResemble, progressRuns)
		progressRuns[1].Status = "failed"
		So(state.Runs[1].Status, ShouldEqual, "running")
		progressRuns[1].Status = "running"

		_ = SubagentProgressHandler{}.Apply(context.Background(), agentruntime.SubagentProgress{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{ToolUses: 9},
		}, acc, nil, nil)
		So(state.Mode, ShouldEqual, "parallel")
		So(state.Runs, ShouldResemble, progressRuns)

		emptyRuns := make([]agentruntime.SubagentRun, 0)
		_ = SubagentProgressHandler{}.Apply(context.Background(), agentruntime.SubagentProgress{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{Runs: emptyRuns},
		}, acc, nil, nil)
		So(state.Runs, ShouldNotBeNil)
		So(state.Runs, ShouldHaveLength, 0)
		_ = SubagentProgressHandler{}.Apply(context.Background(), agentruntime.SubagentProgress{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{Runs: progressRuns},
		}, acc, nil, nil)

		doneRuns := []agentruntime.SubagentRun{
			{ID: "run-0", Index: 0, Task: "inspect", Status: "completed", Summary: "done"},
			{ID: "run-1", Index: 1, Task: "test", Status: "failed", ErrorMessage: "boom"},
		}
		_ = SubagentDoneHandler{}.Apply(context.Background(), agentruntime.SubagentDone{
			ToolCallID: "outer",
			Info:       agentruntime.SubagentInfo{Mode: "parallel", Runs: doneRuns, Status: "failed"},
		}, acc, nil, nil)
		So(state.Status, ShouldEqual, "failed")
		So(state.Runs, ShouldResemble, doneRuns)
	})
}

func TestMarkRunningSubagentsCancelled_NormalizedRuns(t *testing.T) {
	Convey("abort cancels only waiting/running normalized runs and preserves terminal evidence", t, func() {
		state := &blocks.SubagentStateBlock{
			ParentToolCallID: "outer",
			Status:           "running",
			Mode:             "parallel",
			Runs: []agentruntime.SubagentRun{
				{ID: "waiting", Status: "waiting"},
				{ID: "running", Status: "running"},
				{ID: "completed", Status: "completed"},
				{ID: "failed", Status: "failed"},
				{ID: "canceled", Status: "canceled"},
				{ID: "skipped", Status: "skipped"},
				{ID: "unknown", Status: "unknown"},
			},
		}
		MarkRunningSubagentsCancelled([]cagoblocks.ContentBlock{state})

		So(state.Status, ShouldEqual, "canceled")
		So(state.Runs[0].Status, ShouldEqual, "canceled")
		So(state.Runs[1].Status, ShouldEqual, "canceled")
		So(state.Runs[2].Status, ShouldEqual, "completed")
		So(state.Runs[3].Status, ShouldEqual, "failed")
		So(state.Runs[4].Status, ShouldEqual, "canceled")
		So(state.Runs[5].Status, ShouldEqual, "skipped")
		So(state.Runs[6].Status, ShouldEqual, "unknown")
	})
}

func TestMarkRunningSubagentsCancelled(t *testing.T) {
	Convey("abort 时将 running 改成 canceled,其它终态不动", t, func() {
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "running-1"}, acc, nil, nil)
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{ToolCallID: "done-1"}, acc, nil, nil)
		_ = SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{
				ToolCallID: "done-1",
				Info:       agentruntime.SubagentInfo{Status: "completed"},
			},
			acc, nil, nil)

		final := acc.Finalize()
		MarkRunningSubagentsCancelled(final)

		var running, done *blocks.SubagentStateBlock
		for _, b := range final {
			sb, ok := b.(*blocks.SubagentStateBlock)
			if !ok {
				continue
			}
			switch sb.ParentToolCallID {
			case "running-1":
				running = sb
			case "done-1":
				done = sb
			}
		}
		So(running, ShouldNotBeNil)
		So(done, ShouldNotBeNil)
		So(running.Status, ShouldEqual, "canceled")
		So(done.Status, ShouldEqual, "completed")
	})

	Convey("空切片 / 无 SubagentStateBlock 不 panic", t, func() {
		MarkRunningSubagentsCancelled(nil)
		MarkRunningSubagentsCancelled([]cagoblocks.ContentBlock{})
		MarkRunningSubagentsCancelled([]cagoblocks.ContentBlock{
			&cagoblocks.TextBlock{Text: "hi"},
		})
	})
}

func TestMarkRunningSubagentsCancelled_SparesAsyncAgrctl(t *testing.T) {
	Convey("Given 父轮被中止时三张未收尾的卡:异步 agrctl 卡 / --wait 卡 / 普通子代理", t, func() {
		async := &blocks.SubagentStateBlock{
			ParentToolCallID: "sh-async", Kind: agentruntime.SubagentKindAgrctlAsync,
			Origin: agentruntime.SubagentOriginAgrctl, Status: "running",
			Mode: "single", Runs: []agentruntime.SubagentRun{{ID: "agrctl:1", Status: "running"}},
		}
		wait := &blocks.SubagentStateBlock{
			ParentToolCallID: "sh-wait", Kind: agentruntime.SubagentKindAgrctl,
			Origin: agentruntime.SubagentOriginAgrctl, Status: "waiting",
		}
		plain := &blocks.SubagentStateBlock{
			ParentToolCallID: "agent-1", Kind: agentruntime.SubagentKindLocalAgent, Status: "running",
		}
		MarkRunningSubagentsCancelled([]cagoblocks.ContentBlock{async, wait, plain})

		Convey("Then 异步 agrctl 卡照旧跑,等子会话自己的结果(异步 send 不随父轮停止)", func() {
			So(async.Status, ShouldEqual, "running")
			So(async.Runs[0].Status, ShouldEqual, "running")
		})
		Convey("Then --wait 卡与普通子代理照旧被取消", func() {
			So(wait.Status, ShouldEqual, "canceled")
			So(plain.Status, ShouldEqual, "canceled")
		})
	})
}

// fakeSubagentFlipper 记录跨消息定向翻转的调用。
type fakeSubagentFlipper struct {
	calls []flipCall
	err   error
	// resumeOwner 是 ResumeSubagentByTaskID 要交回的原卡 tool_call_id。
	resumeOwner string
	resumeCalls []flipCall
}

type flipCall struct {
	toolCallID string
	taskID     string
	status     string
	summary    string
}

func (f *fakeSubagentFlipper) FlipSubagentStatus(_ context.Context, toolCallID, taskID, status, summary string) error {
	f.calls = append(f.calls, flipCall{toolCallID: toolCallID, taskID: taskID, status: status, summary: summary})
	return f.err
}

// resumeOwner 非空时,ResumeSubagentByTaskID 就当作「更早的消息里找到了那张卡」。
func (f *fakeSubagentFlipper) ResumeSubagentByTaskID(_ context.Context, taskID, status string) (string, error) {
	f.resumeCalls = append(f.resumeCalls, flipCall{toolCallID: taskID, status: status})
	return f.resumeOwner, f.err
}

// TestSubagentDone_CrossTurn_FlipsEarlierMessage 是 sess-2825 的回归:一次
// run_in_background 派遣的 subagent,其完成通知(CLI system.task_notification)可能在
// **别人的轮**进行中到达 —— 此时 pkg/claudecode 不另起自主续轮,而是把这一帧并进当前
// 活跃轮。派遣卡的 subagent_state 块住在更早那条消息里,过不了本轮 accumulator,
// turn.Mutate 必然落空。旧实现在落空时静默 return,该块就永远停在 running:
// FlipSubagentStatus 那条跨轮通路只挂在自主续轮上,这一帧根本走不到。
func TestSubagentDone_CrossTurn_FlipsEarlierMessage(t *testing.T) {
	Convey("Given 派遣卡在更早的消息里(本轮 accumulator 既无 overlay 也无该 tool_use)", t, func() {
		acc := turn.New()
		// 本轮自己的工具调用,与那个后台 subagent 无关。
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID:   "tu-this-turn",
			Name: "Read",
		}, "")
		flipper := &fakeSubagentFlipper{}
		emit := &fakeEmit{}

		Convey("When 它的 SubagentDone 在本轮到达", func() {
			err := SubagentDoneHandler{}.Apply(context.Background(),
				agentruntime.SubagentDone{
					ToolCallID: "toolu-earlier-msg",
					Info:       agentruntime.SubagentInfo{Kind: "local_agent", Status: "completed"},
				},
				acc, emit, &turn.TurnContext{
					Stream:          "chat:event:1:2",
					SubagentFlipper: flipper,
				})

			Convey("Then 该块经跨消息定向翻转落成终态,而不是被静默丢弃", func() {
				So(err, ShouldBeNil)
				So(flipper.calls, ShouldHaveLength, 1)
				So(flipper.calls[0].toolCallID, ShouldEqual, "toolu-earlier-msg")
				So(flipper.calls[0].status, ShouldEqual, "completed")
				// 本轮 accumulator 不该被塞进一个孤儿 overlay(块不属于这条消息)。
				So(acc.Finalize(), ShouldHaveLength, 1)
			})
		})
	})
}

// TestSubagentDone_CrossTurn_DefaultsStatusWhenEmpty 边界:CLI 偶尔不带 status 的
// 完成帧,跨消息路径要与命中路径同样默认 completed —— 否则 FlipSubagentStatus 拿到
// 空 status 会直接 return,卡片仍旧停在 running。
func TestSubagentDone_CrossTurn_DefaultsStatusWhenEmpty(t *testing.T) {
	Convey("Info.Status 为空的跨轮完成帧默认翻成 completed", t, func() {
		flipper := &fakeSubagentFlipper{}
		err := SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{ToolCallID: "toolu-earlier-msg"},
			turn.New(), nil, &turn.TurnContext{SubagentFlipper: flipper})
		So(err, ShouldBeNil)
		So(flipper.calls, ShouldHaveLength, 1)
		So(flipper.calls[0].status, ShouldEqual, "completed")
	})
}

// TestSubagentDone_ForegroundBash_NoCrossTurnFlip 是上面那条的对照面:前台 bash 的
// tool_use 就在本轮,只是按 trackSubagentState 的约定从未建 overlay。它同样命中不到
// Mutate,但绝不能因此去跨消息扫一遍 —— 一条消息里几十次普通 Bash,每次都白跑一趟
// blocks_json LIKE 全表扫描。
func TestSubagentDone_ForegroundBash_NoCrossTurnFlip(t *testing.T) {
	Convey("本轮内的前台 bash 完成帧不触发跨消息翻转", t, func() {
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID:    "tu-fg",
			Name:  "Bash",
			Input: map[string]any{"command": "git status"},
		}, "")
		_ = SubagentStartedHandler{}.Apply(context.Background(),
			agentruntime.SubagentStarted{
				ToolCallID: "tu-fg",
				Info:       agentruntime.SubagentInfo{Kind: "local_bash"},
			}, acc, nil, &turn.TurnContext{})

		flipper := &fakeSubagentFlipper{}
		err := SubagentDoneHandler{}.Apply(context.Background(),
			agentruntime.SubagentDone{
				ToolCallID: "tu-fg",
				Info:       agentruntime.SubagentInfo{Kind: "local_bash", Status: "completed"},
			}, acc, nil, &turn.TurnContext{SubagentFlipper: flipper})

		So(err, ShouldBeNil)
		So(flipper.calls, ShouldHaveLength, 0)
	})
}

// TestSubagentDone_CrossTurn_NilFlipperNoPanic:TurnContext 可能不带 flipper
// (老调用点 / 测试构造的空上下文),此时退回旧的静默行为,不得 panic。
func TestSubagentDone_CrossTurn_NilFlipperNoPanic(t *testing.T) {
	Convey("TurnContext 无 flipper 时跨轮完成帧静默忽略", t, func() {
		So(func() {
			_ = SubagentDoneHandler{}.Apply(context.Background(),
				agentruntime.SubagentDone{ToolCallID: "toolu-earlier-msg"},
				turn.New(), nil, &turn.TurnContext{})
			_ = SubagentDoneHandler{}.Apply(context.Background(),
				agentruntime.SubagentDone{ToolCallID: "toolu-earlier-msg"},
				turn.New(), nil, nil)
		}, ShouldNotPanic)
	})
}

// MarkRunningForegroundSubagentsCancelled 是**正常**收尾用的补救。后台任务(Agent
// 默认后台 / run_in_background 的 Bash)有权活过发起它的那一轮,不能跟着前台 subagent
// 一起判死 —— 否则卡片显示「已停止」而任务还在跑(sess-3275)。
func TestMarkRunningForegroundSubagentsCancelled(t *testing.T) {
	Convey("Given a clean turn end with both foreground and background subagents still running", t, func() {
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID: "agent-bg", Name: "Agent",
			Input: map[string]any{"description": "Wrap-up code review axis"},
		}, "")
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID: "agent-fg", Name: "Agent",
			Input: map[string]any{"run_in_background": false},
		}, "")
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID: "bash-bg", Name: "Bash",
			Input: map[string]any{"command": "sleep 600", "run_in_background": true},
		}, "")

		bgAgent := &blocks.SubagentStateBlock{
			ParentToolCallID: "agent-bg", Kind: "local_agent", Status: "running",
			Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "running"}},
		}
		fgAgent := &blocks.SubagentStateBlock{
			ParentToolCallID: "agent-fg", Kind: "local_agent", Status: "running",
			Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "waiting"}},
		}
		bgBash := &blocks.SubagentStateBlock{
			ParentToolCallID: "bash-bg", Kind: "local_bash", Status: "running",
		}
		// kind 未知:判不出后台,按前台处理(宁可翻 canceled 也不让卡片永远转)。
		unknown := &blocks.SubagentStateBlock{
			ParentToolCallID: "legacy", Kind: "", Status: "running",
		}
		final := append(acc.Finalize(), bgAgent, fgAgent, bgBash, unknown)

		MarkRunningForegroundSubagentsCancelled(acc, final)

		Convey("Then background subagents keep running and only foreground ones are canceled", func() {
			So(bgAgent.Status, ShouldEqual, "running")
			So(bgAgent.Runs[0].Status, ShouldEqual, "running")
			So(bgBash.Status, ShouldEqual, "running")
			So(fgAgent.Status, ShouldEqual, "canceled")
			So(fgAgent.Runs[0].Status, ShouldEqual, "canceled")
			So(unknown.Status, ShouldEqual, "canceled")
		})
	})

	Convey("Given a background Agent whose tool_use block is not in this turn", t, func() {
		acc := turn.New()
		orphan := &blocks.SubagentStateBlock{
			ParentToolCallID: "agent-elsewhere", Kind: "local_agent", Status: "running",
		}

		MarkRunningForegroundSubagentsCancelled(acc, []cagoblocks.ContentBlock{orphan})

		Convey("Then it is still treated as background (Agent defaults to background)", func() {
			So(orphan.Status, ShouldEqual, "running")
		})
	})

	Convey("Given terminal subagent evidence", t, func() {
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{
			ID: "agent-fg", Name: "Agent", Input: map[string]any{"run_in_background": false},
		}, "")
		done := &blocks.SubagentStateBlock{
			ParentToolCallID: "agent-fg", Kind: "local_agent", Status: "completed",
			Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "failed"}},
		}

		MarkRunningForegroundSubagentsCancelled(acc, []cagoblocks.ContentBlock{done})

		Convey("Then it is preserved untouched", func() {
			So(done.Status, ShouldEqual, "completed")
			So(done.Runs[0].Status, ShouldEqual, "failed")
		})
	})
}

// subagentStates 摘出累计块里所有 subagent_state overlay,顺序保持累积顺序。
func subagentStates(blks []cagoblocks.ContentBlock) []*blocks.SubagentStateBlock {
	var out []*blocks.SubagentStateBlock
	for _, b := range blks {
		if sb, ok := b.(*blocks.SubagentStateBlock); ok {
			out = append(out, sb)
		}
	}
	return out
}

// 真实 CLI 在 subagent 被 SendMessage 恢复时,用**同一个 task_id**、**新的 tool_use_id**
// 再发一遍 task_started/task_notification(sess-3504 实测帧序:
// task_started(A) → task_notification(A,failed) → task_started(B) → task_notification(B,completed))。
// overlay 若只按 tool call 归集,恢复后的这一段会另起一块挂在 SendMessage 那次调用上 ——
// 而 SendMessage 不是 agent.spawn 工具名,那块永远没有卡片渲染它:原卡永远停在 failed,
// 恢复后跑出来的报告在界面上一个字都看不到。
func TestSubagentStarted_GivenSameTaskIDUnderANewToolCall_ResumesTheOriginalOverlay(t *testing.T) {
	Convey("Given 一次已失败的 subagent 派遣(task T / tool call A)", t, func() {
		ctx := context.Background()
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "A",
			Info: agentruntime.SubagentInfo{
				TaskID: "T", Kind: "local_agent", TaskDescription: "Fact-check spec citations",
			},
		}, acc, nil, &turn.TurnContext{})
		_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
			ToolCallID: "A",
			Info: agentruntime.SubagentInfo{
				Status: "failed", ToolUses: 61, TotalTokens: 95694,
				Summary: "Agent terminated early due to an API error",
			},
		}, acc, nil, &turn.TurnContext{})

		Convey("When CLI 用同一个 task_id、新的 tool call B 重开(SendMessage 恢复)", func() {
			err := SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "B",
				Info: agentruntime.SubagentInfo{
					TaskID: "T", Kind: "local_agent", TaskDescription: "Fact-check spec citations",
				},
			}, acc, nil, &turn.TurnContext{})
			So(err, ShouldBeNil)

			Convey("Then 不另起第二块,原卡回到运行态,既有累计与中断证据都保留", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].ParentToolCallID, ShouldEqual, "A")
				So(states[0].Status, ShouldEqual, "running")
				So(states[0].ToolUses, ShouldEqual, 61)
				So(states[0].Resumes, ShouldHaveLength, 1)
				So(states[0].Resumes[0].Status, ShouldEqual, "failed")
				So(states[0].Resumes[0].Summary, ShouldEqual, "Agent terminated early due to an API error")
			})

			Convey("And 带新 tool call B 的后续帧落在同一块原卡上", func() {
				_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
					ToolCallID: "B",
					Info:       agentruntime.SubagentInfo{ToolUses: 64, LastToolName: "Bash"},
				}, acc, nil, &turn.TurnContext{})
				_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
					ToolCallID: "B",
					Info:       agentruntime.SubagentInfo{Status: "completed", Summary: "# 规格核查报告"},
				}, acc, nil, &turn.TurnContext{})

				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].Status, ShouldEqual, "completed")
				So(states[0].Summary, ShouldEqual, "# 规格核查报告")
				So(states[0].ToolUses, ShouldEqual, 64)
			})
		})
	})
}

// 不同 task_id 只是碰巧同时在跑,绝不能被归一成一张卡。
func TestSubagentStarted_GivenADifferentTaskID_KeepsASeparateOverlay(t *testing.T) {
	Convey("Given 一个在跑的 subagent(task T1 / tool call A)", t, func() {
		ctx := context.Background()
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "A",
			Info:       agentruntime.SubagentInfo{TaskID: "T1", Kind: "local_agent"},
		}, acc, nil, &turn.TurnContext{})

		Convey("When 另一个 task T2 在新的 tool call B 上开跑", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "B",
				Info:       agentruntime.SubagentInfo{TaskID: "T2", Kind: "local_agent"},
			}, acc, nil, &turn.TurnContext{})

			Convey("Then 两张卡各自独立", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 2)
				So(states[0].ParentToolCallID, ShouldEqual, "A")
				So(states[1].ParentToolCallID, ShouldEqual, "B")
				So(states[1].Resumes, ShouldBeEmpty)
			})
		})
	})
}

// task_id 为空的帧不参与归一 —— 否则所有无 id 的 overlay 会互相吞并。
func TestSubagentStarted_GivenNoTaskID_KeepsASeparateOverlay(t *testing.T) {
	Convey("Given 一个不带 task_id 的 overlay", t, func() {
		ctx := context.Background()
		acc := turn.New()
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "A", Info: agentruntime.SubagentInfo{Kind: "local_agent"},
		}, acc, nil, &turn.TurnContext{})

		Convey("When 又来一个同样不带 task_id 的 overlay", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "B", Info: agentruntime.SubagentInfo{Kind: "local_agent"},
			}, acc, nil, &turn.TurnContext{})

			Convey("Then 各自成卡,不归一", func() {
				So(subagentStates(acc.Finalize()), ShouldHaveLength, 2)
			})
		})
	})
}

// 归一之后,live 事件也必须报**原卡**的 tool_use_id。前端 mergeSubagentMetaBlocks 按
// toolUseId 找外层 tool_use 块挂元数据,若继续报恢复那次的新 id,元数据会挂到
// SendMessage 那个块上 —— 后端归一了、界面上仍是两张卡,直到刷新才对齐。
func TestSubagentResume_EmitsTheOriginalToolUseID(t *testing.T) {
	Convey("Given 一次已失败、随后被同 task_id 重开的派遣", t, func() {
		ctx := context.Background()
		acc := turn.New()
		tc := &turn.TurnContext{Stream: "chat:event:1:2"}
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
		}, acc, nil, tc)

		emit := &fakeEmit{}
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "B", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
		}, acc, emit, tc)

		Convey("When 恢复段的 started/progress/done 事件发出", func() {
			_ = SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "B", Info: agentruntime.SubagentInfo{ToolUses: 3},
			}, acc, emit, tc)
			_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "B", Info: agentruntime.SubagentInfo{Status: "completed"},
			}, acc, emit, tc)

			Convey("Then 三条事件报的都是原卡的 tool_use_id", func() {
				So(emit.events, ShouldHaveLength, 3)
				for _, e := range emit.events {
					So(e.payload.(map[string]any)["toolUseId"], ShouldEqual, "A")
				}
			})
		})
	})
}

// 恢复发生在**后一轮**:原卡早已落库、不在本轮 accumulator 里。此前这种情况会给
// 恢复段另起一块挂在 SendMessage 那次调用上,而 SendMessage 不是 agent.spawn 工具名,
// 那块永远没有卡片渲染它 —— 与同轮恢复修复前的症状一模一样,只是换了个时机。
//
// 同 task 同 tool_use 的再次 task_started 见文件末尾
// TestSubagentStarted_CrossTurnRestartUnderTheSameToolCall_ReopensTheEarlierCard。
func TestSubagentStarted_CrossTurnResume_ReopensTheEarlierCard(t *testing.T) {
	Convey("Given 本轮 accumulator 里没有这个 task 的 overlay(原卡在更早的消息里)", t, func() {
		ctx := context.Background()
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "tu-B", Name: "SendMessage"}, "")
		flipper := &fakeSubagentFlipper{resumeOwner: "tu-A"}
		tc := &turn.TurnContext{SubagentFlipper: flipper}

		Convey("When 同 task_id 的 task_started 带着新的 tool call 到达", func() {
			err := SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-B",
				Info:       agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, tc)
			So(err, ShouldBeNil)

			Convey("Then 不在本轮另起 overlay,改为把更早那张卡推回运行态", func() {
				So(subagentStates(acc.Finalize()), ShouldBeEmpty)
				So(flipper.resumeCalls, ShouldHaveLength, 1)
				So(flipper.resumeCalls[0].toolCallID, ShouldEqual, "T")
				So(flipper.resumeCalls[0].status, ShouldEqual, "running")
			})

			Convey("And 恢复段的完成帧翻的是原卡,带上这一段的结论", func() {
				_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
					ToolCallID: "tu-B",
					Info:       agentruntime.SubagentInfo{Status: "completed", Summary: "报告"},
				}, acc, nil, tc)
				So(flipper.calls, ShouldHaveLength, 1)
				So(flipper.calls[0].toolCallID, ShouldEqual, "tu-A")
				So(flipper.calls[0].status, ShouldEqual, "completed")
				So(flipper.calls[0].summary, ShouldEqual, "报告")
			})
		})
	})
}

// 库里也没有这个 task 时,退回既有行为:照常在本轮建 overlay。
func TestSubagentStarted_CrossTurnResume_NoEarlierCardFallsBackToNewOverlay(t *testing.T) {
	Convey("Given 库里找不到承载该 task_id 的卡", t, func() {
		ctx := context.Background()
		acc := turn.New()
		flipper := &fakeSubagentFlipper{resumeOwner: ""}

		Convey("When task_started 到达", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-new",
				Info:       agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, &turn.TurnContext{SubagentFlipper: flipper})

			Convey("Then 照常在本轮建 overlay", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].ParentToolCallID, ShouldEqual, "tu-new")
			})
		})
	})
}

// 真实 CLI 会对**同一个 task、同一个 tool_use_id** 再发 task_started:后台 subagent 完成
// 之后被继续(sess-4198 日志:task_started(A) → task_notification(A,completed) →
// task_started(A) → task_notification(A,completed),同一 task 最多三遍)。这不是新派遣,
// 是原卡的又一段。此前它在后一轮里被当成新派遣另起一块 overlay,原卡却已经被
// ResumeSubagentByTaskID 推回 running;完成帧随后只翻了这块副本,而界面只渲染与
// tool_use 同消息的那张原卡 —— 原卡永远停在 running,后台任务胶囊一直算它「运行中」。
func TestSubagentStarted_CrossTurnRestartUnderTheSameToolCall_ReopensTheEarlierCard(t *testing.T) {
	Convey("Given 原卡(task T / tool call A)在更早的消息里,本轮没有它的 overlay", t, func() {
		ctx := context.Background()
		acc := turn.New()
		flipper := &fakeSubagentFlipper{resumeOwner: "tu-A"}
		tc := &turn.TurnContext{SubagentFlipper: flipper}

		Convey("When 同一个 task 带着同一个 tool call A 再次 task_started", func() {
			err := SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-A",
				Info:       agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, tc)
			So(err, ShouldBeNil)

			Convey("Then 不在本轮另起副本,原卡被推回运行态", func() {
				So(subagentStates(acc.Finalize()), ShouldBeEmpty)
				So(flipper.resumeCalls, ShouldHaveLength, 1)
			})

			Convey("And 这一段的完成帧翻的是原卡", func() {
				_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
					ToolCallID: "tu-A",
					Info:       agentruntime.SubagentInfo{TaskID: "T", Status: "completed"},
				}, acc, nil, tc)
				So(flipper.calls, ShouldHaveLength, 1)
				So(flipper.calls[0].toolCallID, ShouldEqual, "tu-A")
				So(flipper.calls[0].status, ShouldEqual, "completed")
			})
		})
	})
}

// 同一轮里的同 tool call 重开同理:本轮已经有这张卡的 overlay,不能再叠一块,也不该为此
// 去库里翻 —— 本轮的 overlay 就是原卡,收尾时随本条消息一起落库。
func TestSubagentStarted_InTurnRestartUnderTheSameToolCall_ReusesTheOverlay(t *testing.T) {
	Convey("Given 本轮里一张已完成的卡(task T / tool call A)", t, func() {
		ctx := context.Background()
		acc := turn.New()
		flipper := &fakeSubagentFlipper{resumeOwner: "tu-A"}
		tc := &turn.TurnContext{SubagentFlipper: flipper}
		_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
		}, acc, nil, &turn.TurnContext{})
		_ = SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
			ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{Status: "completed", Summary: "第一段"},
		}, acc, nil, &turn.TurnContext{})

		Convey("When 同一个 task 带着同一个 tool call A 再次 task_started", func() {
			_ = SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "tu-A", Info: agentruntime.SubagentInfo{TaskID: "T", Kind: "local_agent"},
			}, acc, nil, tc)

			Convey("Then 仍只有一块,回到运行态,上一段结论收进 Resumes,且不查库", func() {
				states := subagentStates(acc.Finalize())
				So(states, ShouldHaveLength, 1)
				So(states[0].Status, ShouldEqual, "running")
				So(states[0].Resumes, ShouldHaveLength, 1)
				So(states[0].Resumes[0].Summary, ShouldEqual, "第一段")
				So(flipper.resumeCalls, ShouldBeEmpty)
			})
		})
	})
}

// SendMessage 恢复与它的完成落在不同的轮里时,恢复那一轮记下的别名已经随轮丢失:完成帧
// 只带着新 tool call,本轮也没有它。只有 task_id 还认得原卡,必须交给 flipper(sess-4198)。
func TestSubagentDone_CrossTurnAfterResumeInAnEarlierTurn_PassesTheTaskID(t *testing.T) {
	Convey("Given 本轮既没有这张卡也没有别名", t, func() {
		flipper := &fakeSubagentFlipper{}

		Convey("When 恢复段(新 tool call B / task T)的完成帧到达", func() {
			err := SubagentDoneHandler{}.Apply(context.Background(), agentruntime.SubagentDone{
				ToolCallID: "tu-B",
				Info:       agentruntime.SubagentInfo{TaskID: "T", Status: "completed"},
			}, turn.New(), nil, &turn.TurnContext{SubagentFlipper: flipper})

			Convey("Then 翻转请求带上 task_id,供按它找回原卡", func() {
				So(err, ShouldBeNil)
				So(flipper.calls, ShouldHaveLength, 1)
				So(flipper.calls[0].toolCallID, ShouldEqual, "tu-B")
				So(flipper.calls[0].taskID, ShouldEqual, "T")
			})
		})
	})
}

// agrctlShell 往 acc 推一条外层 Bash 调用,模拟父轮里 agent 跑的 `agrctl send --wait`。
func agrctlShell(acc *turn.Accumulator, id string, background bool) {
	input := map[string]any{"command": `agrctl send --wait --agent reviewer "审一下"`}
	if background {
		input["run_in_background"] = true
	}
	acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: id, Name: "Bash", Input: input}, "tool_use:"+id)
}

// injected 造一帧注入方(agrctl 绑定)发来的 info。
func injected(info agentruntime.SubagentInfo) agentruntime.SubagentInfo {
	info.Origin = agentruntime.SubagentOriginAgrctl
	return info
}

func overlaysOf(final []cagoblocks.ContentBlock) []*blocks.SubagentStateBlock {
	var out []*blocks.SubagentStateBlock
	for _, b := range final {
		if sb, ok := b.(*blocks.SubagentStateBlock); ok {
			out = append(out, sb)
		}
	}
	return out
}

func TestAgrctlOverlay_Foreground(t *testing.T) {
	Convey("Given 前台 Bash 上绑定的 agrctl overlay", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-1", false)
		emit := &fakeEmit{}
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-1",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindAgrctl, TaskDescription: "审一下",
				ChildSessionID: 77, Isolated: true,
			}),
		}, acc, emit, tc), ShouldBeNil)

		Convey("Then overlay 带上归属、子会话、isolated 与任务文本,状态运行中", func() {
			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			So(got[0].ParentToolCallID, ShouldEqual, "sh-1")
			So(got[0].Kind, ShouldEqual, agentruntime.SubagentKindAgrctl)
			So(got[0].Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(got[0].ChildSessionID, ShouldEqual, 77)
			So(got[0].Isolated, ShouldBeTrue)
			So(got[0].Description, ShouldEqual, "审一下")
			So(got[0].Status, ShouldEqual, "running")
			So(emit.events, ShouldHaveLength, 1)
		})

		Convey("When CLI 为这条 Bash 发来前台 local_bash 的 Started/Progress/Done, Then 全部不生效也不 emit", func() {
			emit.events = nil
			So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "sh-1", Info: agentruntime.SubagentInfo{Kind: "local_bash", TaskID: "b1", TaskDescription: "Run agrctl"},
			}, acc, emit, tc), ShouldBeNil)
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-1", Info: agentruntime.SubagentInfo{ToolUses: 9, TotalTokens: 5, LastToolName: "Bash", Status: "running"},
			}, acc, emit, tc), ShouldBeNil)
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: agentruntime.SubagentInfo{Status: "failed", Summary: "exit code 143"},
			}, acc, emit, tc), ShouldBeNil)

			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			So(got[0].Status, ShouldEqual, "running")
			So(got[0].Summary, ShouldBeEmpty)
			So(got[0].ToolUses, ShouldEqual, 0)
			So(got[0].TaskID, ShouldBeEmpty)
			So(got[0].Description, ShouldEqual, "审一下")
			So(emit.events, ShouldBeEmpty)
		})

		Convey("When 注入方推进度再收尾, Then 进度与子任务最终文本落进 overlay,summary 不被占用", func() {
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{ToolUses: 2, TotalTokens: 300, LastToolName: "Read"}),
			}, acc, emit, tc), ShouldBeNil)
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{FinalText: "结论:没问题", DurationMs: 900}),
			}, acc, emit, tc), ShouldBeNil)

			got := overlaysOf(acc.Snapshot())[0]
			So(got.ToolUses, ShouldEqual, 2)
			So(got.TotalTokens, ShouldEqual, 300)
			So(got.LastToolName, ShouldEqual, "Read")
			So(got.DurationMs, ShouldEqual, 900)
			So(got.Status, ShouldEqual, "completed")
			So(got.FinalText, ShouldEqual, "结论:没问题")
			So(got.Summary, ShouldBeEmpty)
		})

		Convey("When 注入方对同一条调用再发一次 Started, Then 不改绑也不新增 overlay", func() {
			So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "sh-1",
				Info:       injected(agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindAgrctl, TaskDescription: "另一件事", ChildSessionID: 88}),
			}, acc, emit, tc), ShouldBeNil)
			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			So(got[0].ChildSessionID, ShouldEqual, 77)
			So(got[0].Description, ShouldEqual, "审一下")
		})

		Convey("When 父轮被中止、卡片已标成取消, Then 注入方迟到的运行中更新不能把它写回运行中", func() {
			MarkRunningSubagentsCancelled(acc.Snapshot())
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{Status: "running", ToolUses: 3}),
			}, acc, emit, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindAgrctl, Status: "running"}),
			}, acc, emit, tc), ShouldBeNil)
			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			So(got[0].Status, ShouldEqual, "canceled")
		})
	})
}

func TestAgrctlOverlay_Background(t *testing.T) {
	Convey("Given run_in_background 的 Bash 上绑定的 agrctl overlay", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		cliStarted := agentruntime.SubagentStarted{
			ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Kind: "local_bash", TaskID: "bg1", TaskDescription: "Run agrctl in background"},
		}
		agrctlStarted := agentruntime.SubagentStarted{
			ToolCallID: "sh-bg",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindLocalBash, TaskDescription: "审一下", ChildSessionID: 9,
			}),
		}
		assertBound := func(acc *turn.Accumulator) *blocks.SubagentStateBlock {
			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			So(got[0].Kind, ShouldEqual, "local_bash")
			So(got[0].Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(got[0].TaskID, ShouldEqual, "bg1")
			So(got[0].Description, ShouldEqual, "审一下")
			So(got[0].ChildSessionID, ShouldEqual, 9)
			return got[0]
		}

		Convey("When CLI 的 task_started 先到、绑定后到, Then 认领同一块 overlay", func() {
			acc := turn.New()
			agrctlShell(acc, "sh-bg", true)
			So(SubagentStartedHandler{}.Apply(ctx, cliStarted, acc, nil, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, agrctlStarted, acc, nil, tc), ShouldBeNil)
			assertBound(acc)
		})

		Convey("When 绑定先到、CLI 的 task_started 后到, Then 只回填 task_id,不另起一块", func() {
			acc := turn.New()
			agrctlShell(acc, "sh-bg", true)
			So(SubagentStartedHandler{}.Apply(ctx, agrctlStarted, acc, nil, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, cliStarted, acc, nil, tc), ShouldBeNil)
			assertBound(acc)
		})

		Convey("When 子任务与 CLI 先后收尾", func() {
			acc := turn.New()
			agrctlShell(acc, "sh-bg", true)
			So(SubagentStartedHandler{}.Apply(ctx, agrctlStarted, acc, nil, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, cliStarted, acc, nil, tc), ShouldBeNil)

			// CLI 的进度帧不改注入方拥有的工具数/用量。
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-bg", Info: injected(agentruntime.SubagentInfo{ToolUses: 4, TotalTokens: 800}),
			}, acc, nil, tc), ShouldBeNil)
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{ToolUses: 1, TotalTokens: 7},
			}, acc, nil, tc), ShouldBeNil)

			// 父轮正常结束:后台卡保留 local_bash 语义,不被翻成取消。
			MarkRunningForegroundSubagentsCancelled(acc, acc.Snapshot())
			sb := assertBound(acc)
			So(sb.Status, ShouldEqual, "running")
			So(sb.ToolUses, ShouldEqual, 4)
			So(sb.TotalTokens, ShouldEqual, 800)

			// 注入方带来子任务最终文本;后台卡的状态归 CLI,注入方不改。
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: injected(agentruntime.SubagentInfo{FinalText: "子任务结论", Status: "completed"}),
			}, acc, nil, tc), ShouldBeNil)
			So(sb.FinalText, ShouldEqual, "子任务结论")
			So(sb.Status, ShouldEqual, "running")

			// CLI 的完成通知翻状态,summary 是退出码文本,不覆盖最终文本。
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Summary: "Background command completed (exit code 0)"},
			}, acc, nil, tc), ShouldBeNil)
			So(sb.Status, ShouldEqual, "completed")
			So(sb.Summary, ShouldEqual, "Background command completed (exit code 0)")
			So(sb.FinalText, ShouldEqual, "子任务结论")

			// 终态之后迟到的运行中更新(无论来自哪一方)都不能翻回运行中。
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "running"},
			}, acc, nil, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, cliStarted, acc, nil, tc), ShouldBeNil)
			So(sb.Status, ShouldEqual, "completed")
			So(overlaysOf(acc.Snapshot()), ShouldHaveLength, 1)
		})
	})
}

// TestAgrctlOverlay_OutlivesTheParentTurn 钉住「卡片状态不说谎」在父轮先结束时的那一半
// (spec Card lifecycle「前台与后台」):agrctl 卡的子任务不随父轮结束 —— 前台卡由注入方用
// 子轮结果收尾,后台卡由 CLI 收尾。父轮正常收尾(含自主续轮)不能把它翻成已取消,即便
// 它是前台 kind(Codex 的命令在父轮结束后仍在跑)。
func TestAgrctlOverlay_OutlivesTheParentTurn(t *testing.T) {
	Convey("Given 父轮正常收尾时前台 agrctl 卡的子任务还在跑", t, func() {
		ctx := context.Background()
		acc := turn.New()
		agrctlShell(acc, "sh-1", false)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-1",
			Info:       injected(agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindAgrctl, ChildSessionID: 5}),
		}, acc, nil, &turn.TurnContext{}), ShouldBeNil)
		turn.Mutate[blocks.SubagentStateBlock](acc, "subagent_state:sh-1", func(b *blocks.SubagentStateBlock) {
			b.Mode, b.Runs = "single", []agentruntime.SubagentRun{{ID: "agrctl:5", Status: "running"}}
		})

		MarkRunningForegroundSubagentsCancelled(acc, acc.Finalize())

		Convey("Then 卡片仍在运行中,等子任务的真实结果收尾", func() {
			sb := overlaysOf(acc.Snapshot())[0]
			So(sb.Status, ShouldEqual, "running")
			So(sb.Runs[0].Status, ShouldEqual, "running")
		})
	})
}

// TestAgrctlOverlay_WriteConflicts 钉住 spec「写入冲突」里落在累加器这一侧的情形,以及
// 供宿主在父轮结束后改写原消息时复用的同一套写入分工(ApplyAgrctlInfo)。
func TestAgrctlOverlay_WriteConflicts(t *testing.T) {
	Convey("Given 已完成的后台 agrctl 卡(单运行快照)", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-bg", true)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-bg",
			Info:       injected(agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindLocalBash, ChildSessionID: 9}),
		}, acc, nil, tc), ShouldBeNil)
		turn.Mutate[blocks.SubagentStateBlock](acc, "subagent_state:sh-bg", func(b *blocks.SubagentStateBlock) {
			b.Mode, b.Runs = "single", []agentruntime.SubagentRun{{ID: "agrctl:9", Status: "running"}}
		})

		Convey("When CLI 的完成通知翻状态, Then 单运行快照的状态跟着翻(重载时卡片读的是它)", func() {
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "completed", Summary: "Background command completed (exit code 0)"},
			}, acc, nil, tc), ShouldBeNil)
			sb := overlaysOf(acc.Snapshot())[0]
			So(sb.Status, ShouldEqual, "completed")
			So(sb.Runs[0].Status, ShouldEqual, "completed")

			Convey("When resume 前奏补发这条命令的 stopped 通知, Then 已完成的卡不翻回已取消,summary 也不被改写", func() {
				So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
					ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "canceled", Summary: "stopped"},
				}, acc, nil, tc), ShouldBeNil)
				sb := overlaysOf(acc.Snapshot())[0]
				So(sb.Status, ShouldEqual, "completed")
				So(sb.Runs[0].Status, ShouldEqual, "completed")
				So(sb.Summary, ShouldEqual, "Background command completed (exit code 0)")
			})
		})
	})

	Convey("ApplyAgrctlInfo 对单块套用写入分工", t, func() {
		Convey("不是 agrctl 卡 → bound=false,不动", func() {
			b := &blocks.SubagentStateBlock{ParentToolCallID: "x", Kind: "local_bash", Status: "running"}
			bound, accepted, _ := ApplyAgrctlInfo(b, agentruntime.SubagentInfo{Status: "completed"}, "completed")
			So(bound, ShouldBeFalse)
			So(accepted, ShouldBeFalse)
			So(b.Status, ShouldEqual, "running")
		})
		Convey("前台卡上 CLI 的帧 → 不收", func() {
			b := &blocks.SubagentStateBlock{Kind: agentruntime.SubagentKindAgrctl, Origin: agentruntime.SubagentOriginAgrctl, Status: "running"}
			bound, accepted, _ := ApplyAgrctlInfo(b, agentruntime.SubagentInfo{Status: "failed", Summary: "exit code 143"}, "completed")
			So(bound, ShouldBeTrue)
			So(accepted, ShouldBeFalse)
			So(b.Status, ShouldEqual, "running")
			So(b.Summary, ShouldBeEmpty)
		})
		Convey("用户中止已标取消后,注入方迟到的进度只补内容、不复活", func() {
			b := &blocks.SubagentStateBlock{Kind: agentruntime.SubagentKindAgrctl, Origin: agentruntime.SubagentOriginAgrctl, Status: "canceled"}
			_, accepted, applied := ApplyAgrctlInfo(b, injected(agentruntime.SubagentInfo{Status: "running", ToolUses: 3}), "")
			So(accepted, ShouldBeTrue)
			So(applied.Status, ShouldBeEmpty)
			So(b.Status, ShouldEqual, "canceled")
			So(b.ToolUses, ShouldEqual, 3)
		})
	})
}

// TestAgrctlOverlay_SingleRunSnapshot 钉住「重载」那一半(spec Card lifecycle「升级」「重载」):
// SubagentStateBlock 不持久化 SubagentType,重载后卡片名只能取 Runs[0].Agent。单运行快照
// (Mode/Runs[0])由这一层随每次写入维护,本机与 agentred 共用同一套 handler,两边都拿得到。
func TestAgrctlOverlay_SingleRunSnapshot(t *testing.T) {
	Convey("Given 前台 Bash 上绑定的 agrctl overlay(注入方的 Started 带目标 agent 与任务文本)", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-1", false)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-1",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindAgrctl, SubagentType: "reviewer", TaskDescription: "审一下",
				ChildSessionID: 77, Status: "running",
			}),
		}, acc, nil, tc), ShouldBeNil)
		run := func() agentruntime.SubagentRun {
			sb := overlaysOf(acc.Snapshot())[0]
			So(sb.Mode, ShouldEqual, "single")
			So(sb.Runs, ShouldHaveLength, 1)
			return sb.Runs[0]
		}

		Convey("Then 绑定即写下单运行快照:目标 agent 名、任务文本、子会话运行 ID、运行中", func() {
			So(run(), ShouldResemble, agentruntime.SubagentRun{
				ID: "agrctl:77", Agent: "reviewer", Task: "审一下", Status: "running",
			})
		})

		Convey("When 子会话的模型、进度、收尾依次到达, Then 快照跟上;模型先到为准,最终文本进 Runs[0].Summary", func() {
			model := func(m string) {
				So(SubagentModelHandler{}.Apply(ctx, agentruntime.SubagentModel{ToolCallID: "sh-1", Model: m}, acc, nil, tc), ShouldBeNil)
			}
			model("claude-sonnet-4")
			model("claude-opus-4")
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{ToolUses: 2, LastToolName: "Read"}),
			}, acc, nil, tc), ShouldBeNil)
			So(run().Model, ShouldEqual, "claude-sonnet-4")
			So(run().ToolUses, ShouldEqual, 2)
			So(run().LastToolName, ShouldEqual, "Read")

			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{Status: "completed", FinalText: "LGTM"}),
			}, acc, nil, tc), ShouldBeNil)
			So(run(), ShouldResemble, agentruntime.SubagentRun{
				ID: "agrctl:77", Agent: "reviewer", Task: "审一下", Status: "completed",
				Model: "claude-sonnet-4", ToolUses: 2, LastToolName: "Read", Summary: "LGTM",
			})
		})

		Convey("When 子任务失败, Then 最终文本进 Runs[0].ErrorMessage 而不是 Summary", func() {
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{Status: "failed", FinalText: "boom"}),
			}, acc, nil, tc), ShouldBeNil)
			So(run().Status, ShouldEqual, "failed")
			So(run().ErrorMessage, ShouldEqual, "boom")
			So(run().Summary, ShouldBeEmpty)
		})

		Convey("When CLI 为这条前台 Bash 发来自己的帧, Then 快照不动", func() {
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: agentruntime.SubagentInfo{Status: "failed", Summary: "exit code 143"},
			}, acc, nil, tc), ShouldBeNil)
			So(run().Status, ShouldEqual, "running")
			So(run().Summary, ShouldBeEmpty)
		})
	})

	Convey("Given CLI 先为后台 Bash 建了 local_bash overlay,注入方随后绑定", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-bg", true)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Kind: "local_bash", TaskID: "bg1", TaskDescription: "Run agrctl"},
		}, acc, nil, tc), ShouldBeNil)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-bg",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindLocalBash, SubagentType: "reviewer", TaskDescription: "审一下", ChildSessionID: 9,
			}),
		}, acc, nil, tc), ShouldBeNil)

		Convey("Then 认领的那块也带上快照,状态取 CLI 的", func() {
			sb := overlaysOf(acc.Snapshot())[0]
			So(sb.Mode, ShouldEqual, "single")
			So(sb.Runs, ShouldResemble, []agentruntime.SubagentRun{{ID: "agrctl:9", Agent: "reviewer", Task: "审一下", Status: "running"}})
		})

		Convey("When 注入方收尾、CLI 再翻状态, Then 快照状态跟 CLI,Summary 是子任务最终文本而不是退出码文本", func() {
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: injected(agentruntime.SubagentInfo{Status: "completed", FinalText: "子任务结论"}),
			}, acc, nil, tc), ShouldBeNil)
			So(overlaysOf(acc.Snapshot())[0].Runs[0].Status, ShouldEqual, "running")
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "completed", Summary: "Background command completed (exit code 0)"},
			}, acc, nil, tc), ShouldBeNil)
			run := overlaysOf(acc.Snapshot())[0].Runs[0]
			So(run.Status, ShouldEqual, "completed")
			So(run.Summary, ShouldEqual, "子任务结论")
			So(run.Agent, ShouldEqual, "reviewer")
		})
	})

	Convey("Given 不是 agrctl 的 normalized overlay(Pi 的单运行快照)", t, func() {
		ctx := context.Background()
		acc := turn.New()
		acc.AddBlock(&blocks.SubagentStateBlock{
			ParentToolCallID: "pi-1", Status: "running", Mode: "single",
			Runs: []agentruntime.SubagentRun{{ID: "r1", Agent: "scout", Task: "看看", Status: "running"}},
		}, "subagent_state:pi-1")

		Convey("When 模型帧到达, Then 只记 overlay 的模型,Pi 自己的 runs 原样保留", func() {
			So(SubagentModelHandler{}.Apply(ctx, agentruntime.SubagentModel{ToolCallID: "pi-1", Model: "m"}, acc, nil, &turn.TurnContext{}), ShouldBeNil)
			sb := overlaysOf(acc.Snapshot())[0]
			So(sb.Model, ShouldEqual, "m")
			So(sb.Runs, ShouldResemble, []agentruntime.SubagentRun{{ID: "r1", Agent: "scout", Task: "看看", Status: "running"}})
		})
	})
}

// TestAgrctlOverlay_Async 钉住 spec 决策 5、6 与 Card lifecycle「与父轮无关」:异步 send 的
// 卡状态一律归注入方 —— 承载它的后台 Bash 在 send 返回后立刻结束,CLI 为这条 shell 调用
// 发的 local_bash 帧(完成 / 停止 / 跨消息翻转)都不能改它。
func TestAgrctlOverlay_Async(t *testing.T) {
	Convey("Given CLI 先为后台 Bash 建了 local_bash overlay,注入方的异步 Started 随后绑定", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-bg", true)
		cliStarted := agentruntime.SubagentStarted{
			ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Kind: "local_bash", TaskID: "bg1", TaskDescription: "Run agrctl"},
		}
		So(SubagentStartedHandler{}.Apply(ctx, cliStarted, acc, nil, tc), ShouldBeNil)
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-bg",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindAgrctlAsync, SubagentType: "reviewer",
				TaskDescription: "审一下", ChildSessionID: 11,
			}),
		}, acc, nil, tc), ShouldBeNil)
		card := func() *blocks.SubagentStateBlock {
			got := overlaysOf(acc.Snapshot())
			So(got, ShouldHaveLength, 1)
			return got[0]
		}

		Convey("Then 认领的那块被改写成 agrctl_async,CLI 的 task_id 保留", func() {
			sb := card()
			So(sb.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(sb.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(sb.TaskID, ShouldEqual, "bg1")
			So(sb.ChildSessionID, ShouldEqual, 11)
			So(sb.Status, ShouldEqual, "running")
		})

		Convey("When CLI 为这条后台 Bash 发来进度 / 完成 / 停止帧, Then 状态与 summary 都不动", func() {
			So(SubagentProgressHandler{}.Apply(ctx, agentruntime.SubagentProgress{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{ToolUses: 1, Status: "running"},
			}, acc, nil, tc), ShouldBeNil)
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "completed", Summary: "Background command completed (exit code 0)"},
			}, acc, nil, tc), ShouldBeNil)
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{Status: "canceled", Summary: "stopped"},
			}, acc, nil, tc), ShouldBeNil)

			sb := card()
			So(sb.Status, ShouldEqual, "running")
			So(sb.Summary, ShouldBeEmpty)
			So(sb.ToolUses, ShouldEqual, 0)
		})

		Convey("When CLI 跨消息翻转这张卡, Then FlipAgrctlCard 不落任何改动", func() {
			sb := card()
			So(FlipAgrctlCard(sb, "completed", "Background command completed (exit code 0)"), ShouldBeFalse)
			So(FlipAgrctlCard(sb, "canceled", "stopped"), ShouldBeFalse)
			So(sb.Status, ShouldEqual, "running")
		})

		Convey("Given 换成 --wait 的后台绑定同样认领这一块, Then kind 保持 local_bash(状态仍归 CLI)", func() {
			waitAcc := turn.New()
			agrctlShell(waitAcc, "sh-bg", true)
			So(SubagentStartedHandler{}.Apply(ctx, cliStarted, waitAcc, nil, tc), ShouldBeNil)
			So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
				ToolCallID: "sh-bg",
				Info:       injected(agentruntime.SubagentInfo{Kind: agentruntime.SubagentKindLocalBash, ChildSessionID: 9}),
			}, waitAcc, nil, tc), ShouldBeNil)

			So(overlaysOf(waitAcc.Snapshot())[0].Kind, ShouldEqual, agentruntime.SubagentKindLocalBash)
		})
	})
}

func TestAgrctlOverlay_LiveEventsCarryTheSingleRunSnapshot(t *testing.T) {
	Convey("Given 注入方把一条前台 Bash 升级成 agrctl 卡", t, func() {
		ctx := context.Background()
		tc := &turn.TurnContext{}
		acc := turn.New()
		agrctlShell(acc, "sh-1", false)
		emit := &fakeEmit{}
		info := func(i int) agentruntime.SubagentInfo {
			payload, ok := emit.events[i].payload.(map[string]any)
			So(ok, ShouldBeTrue)
			got, ok := payload["info"].(agentruntime.SubagentInfo)
			So(ok, ShouldBeTrue)
			return got
		}
		So(SubagentStartedHandler{}.Apply(ctx, agentruntime.SubagentStarted{
			ToolCallID: "sh-1",
			Info: injected(agentruntime.SubagentInfo{
				Kind: agentruntime.SubagentKindAgrctl, SubagentType: "reviewer", TaskDescription: "审一下",
				ChildSessionID: 77, Status: "running",
			}),
		}, acc, emit, tc), ShouldBeNil)

		Convey("Then 实时的 started 带着与落库 overlay 同一份单运行快照(重载前后卡片的运行是同一个)", func() {
			So(emit.events, ShouldHaveLength, 1)
			So(info(0).Mode, ShouldEqual, "single")
			So(info(0).Runs, ShouldResemble, overlaysOf(acc.Snapshot())[0].Runs)
		})

		Convey("When 收尾, Then 实时的 done 带着跟上之后的快照", func() {
			So(SubagentDoneHandler{}.Apply(ctx, agentruntime.SubagentDone{
				ToolCallID: "sh-1", Info: injected(agentruntime.SubagentInfo{Status: "completed", FinalText: "LGTM"}),
			}, acc, emit, tc), ShouldBeNil)
			So(emit.events, ShouldHaveLength, 2)
			So(info(1).Runs, ShouldResemble, []agentruntime.SubagentRun{{
				ID: "agrctl:77", Agent: "reviewer", Task: "审一下", Status: "completed", Summary: "LGTM",
			}})
		})
	})
}
