package handlers

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// 规格 2026-12-01「任务的最终状态」:agent 进程已不在、任务没有结果时,子代理(含 Pi 的
// 多运行卡)改为已停止,命令与认不出类型的任务改为结果未知;旧状态 stopped 一律改为已停止;
// 已有结果的卡、agrctl 卡不动;只改状态。
func TestSettleUnfinishedSubagent(t *testing.T) {
	Convey("Given a card whose agent process is gone", t, func() {
		Convey("When it is a Claude subagent still running, Then it and its unfinished runs become canceled; finished runs and the rest stay", func() {
			b := &blocks.SubagentStateBlock{
				ParentToolCallID: "tu-1", TaskID: "t-1", Kind: agentruntime.SubagentKindLocalAgent,
				Status: "running", Summary: "half way", ToolUses: 3,
				Resumes: []blocks.SubagentInterruption{{Status: "failed", Summary: "boom"}},
				Runs: []agentruntime.SubagentRun{
					{ID: "r1", Status: "running"}, {ID: "r2", Status: "completed", Summary: "ok"},
				},
			}
			So(SettleUnfinishedSubagent(b), ShouldBeTrue)
			So(b.Status, ShouldEqual, "canceled")
			So(b.Runs[0].Status, ShouldEqual, "canceled")
			So(b.Runs[1].Status, ShouldEqual, "completed")
			So(b.Runs[1].Summary, ShouldEqual, "ok")
			So(b.Summary, ShouldEqual, "half way")
			So(b.ToolUses, ShouldEqual, 3)
			So(b.Resumes, ShouldHaveLength, 1)
		})

		Convey("When it is a Pi subagent card with several runs (no kind) waiting, Then it is a subagent: canceled", func() {
			b := &blocks.SubagentStateBlock{
				ParentToolCallID: "tu-pi", Status: "waiting", Mode: "parallel",
				Runs: []agentruntime.SubagentRun{
					{ID: "r1", Status: "waiting"}, {ID: "r2", Status: "running"}, {ID: "r3", Status: "failed"},
				},
			}
			So(SettleUnfinishedSubagent(b), ShouldBeTrue)
			So(b.Status, ShouldEqual, "canceled")
			So(b.Runs[0].Status, ShouldEqual, "canceled")
			So(b.Runs[1].Status, ShouldEqual, "canceled")
			So(b.Runs[2].Status, ShouldEqual, "failed")
		})

		Convey("When it is a background or foreground command, Then its result is unknown (the command may still run)", func() {
			b := &blocks.SubagentStateBlock{ParentToolCallID: "tu-b", Kind: agentruntime.SubagentKindLocalBash, Status: "running"}
			So(SettleUnfinishedSubagent(b), ShouldBeTrue)
			So(b.Status, ShouldEqual, "unknown")
		})

		Convey("When its type cannot be recognized (legacy card without kind, or a kind we do not know), Then it becomes unknown", func() {
			legacy := &blocks.SubagentStateBlock{ParentToolCallID: "tu-x", Status: "running"}
			So(SettleUnfinishedSubagent(legacy), ShouldBeTrue)
			So(legacy.Status, ShouldEqual, "unknown")

			other := &blocks.SubagentStateBlock{ParentToolCallID: "tu-y", Kind: "remote_agent", Status: "waiting"}
			So(SettleUnfinishedSubagent(other), ShouldBeTrue)
			So(other.Status, ShouldEqual, "unknown")
		})

		Convey("When it carries the legacy status stopped, Then it becomes canceled whatever its type", func() {
			for _, kind := range []string{agentruntime.SubagentKindLocalBash, agentruntime.SubagentKindLocalAgent, "", "remote_agent"} {
				b := &blocks.SubagentStateBlock{ParentToolCallID: "tu-s", Kind: kind, Status: "stopped",
					Runs: []agentruntime.SubagentRun{{ID: "r1", Status: "stopped"}, {ID: "r2", Status: "running"}, {ID: "r3", Status: "completed"}}}
				So(SettleUnfinishedSubagent(b), ShouldBeTrue)
				So(b.Status, ShouldEqual, "canceled")
				So(b.Runs[0].Status, ShouldEqual, "canceled")
				So(b.Runs[1].Status, ShouldEqual, "canceled")
				So(b.Runs[2].Status, ShouldEqual, "completed")
			}
		})

		Convey("When it already has a result, Then nothing changes, even a run left running inside it", func() {
			for _, status := range []string{"completed", "failed", "canceled", "skipped", "unknown"} {
				b := &blocks.SubagentStateBlock{ParentToolCallID: "tu-d", Kind: agentruntime.SubagentKindLocalAgent, Status: status,
					Runs: []agentruntime.SubagentRun{{ID: "r1", Status: "running"}}}
				So(SettleUnfinishedSubagent(b), ShouldBeFalse)
				So(b.Status, ShouldEqual, status)
				So(b.Runs[0].Status, ShouldEqual, "running")
			}
		})

		Convey("When it is an agrctl card, Then it keeps its own rule and is left alone", func() {
			for _, status := range []string{"running", "waiting", "stopped"} {
				b := &blocks.SubagentStateBlock{ParentToolCallID: "sh-1", Kind: agentruntime.SubagentKindAgrctl,
					Origin: agentruntime.SubagentOriginAgrctl, Status: status}
				So(SettleUnfinishedSubagent(b), ShouldBeFalse)
				So(b.Status, ShouldEqual, status)
			}
		})

		Convey("When the rule runs a second time, Then nothing changes", func() {
			b := &blocks.SubagentStateBlock{ParentToolCallID: "tu-b", Kind: agentruntime.SubagentKindLocalBash, Status: "waiting"}
			So(SettleUnfinishedSubagent(b), ShouldBeTrue)
			So(SettleUnfinishedSubagent(b), ShouldBeFalse)
			So(b.Status, ShouldEqual, "unknown")
		})
	})
}

// 同一会话里几张卡共用一个 tool_call_id 时一次改写落到哪张(计划 changes 30):优先最新的还没有
// 结果的卡;收尾一类的结果不改写已有结果的卡;明确的结果仍可替换「已停止」「结果未知」;只有一张
// 卡时总是它。
func TestRouteSharedCard(t *testing.T) {
	Convey("Given several cards sharing one tool_call_id (newest first)", t, func() {
		Convey("When one of them is unfinished, Then any update goes to the newest unfinished one", func() {
			for _, update := range []string{"", "running", "completed", "failed", "canceled", "unknown"} {
				So(RouteSharedCard([]string{"completed", "running", "waiting"}, update), ShouldEqual, 1)
			}
		})
		Convey("When all have results, Then an update without a result goes to the newest", func() {
			So(RouteSharedCard([]string{"completed", "canceled"}, ""), ShouldEqual, 0)
			So(RouteSharedCard([]string{"completed", "canceled"}, "running"), ShouldEqual, 0)
		})
		Convey("When all have results, Then an explicit result replaces only the newest canceled or unknown card", func() {
			So(RouteSharedCard([]string{"completed", "unknown", "canceled"}, "completed"), ShouldEqual, 1)
			So(RouteSharedCard([]string{"failed", "completed"}, "failed"), ShouldEqual, -1)
		})
		Convey("When all have results, Then a settle-shaped result rewrites none of them", func() {
			So(RouteSharedCard([]string{"completed", "unknown"}, "canceled"), ShouldEqual, -1)
			So(RouteSharedCard([]string{"completed", "canceled"}, "unknown"), ShouldEqual, -1)
		})
	})
	Convey("Given a single card, Then it always takes the update", t, func() {
		So(RouteSharedCard([]string{"completed"}, "canceled"), ShouldEqual, 0)
		So(RouteSharedCard(nil, "canceled"), ShouldEqual, -1)
	})
}
