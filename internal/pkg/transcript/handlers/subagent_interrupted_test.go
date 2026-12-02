package handlers

import (
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// 规格 2026-12-01 问题 8 / 决策 6:一轮被用户停止或被截断时,本轮的前台任务随这一轮结束(已停止);
// 后台任务不随这一轮结束 —— 跑它的进程报了身份时,进程还在就还在跑,进程退出时由宿主按归属收尾;
// 不知道是哪个进程时只能当场按「进程已不在」收尾:命令结果未知,子代理已停止。
func TestSettleInterruptedTurnCards(t *testing.T) {
	newTurn := func() (*turn.Accumulator, map[string]*blocks.SubagentStateBlock, []cagoblocks.ContentBlock) {
		acc := turn.New()
		acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "agent-fg", Name: "Agent", Input: map[string]any{"run_in_background": false}}, "")
		acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "agent-bg", Name: "Agent", Input: map[string]any{"description": "review"}}, "")
		acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "bash-bg", Name: "Bash", Input: map[string]any{"command": "sleep 600", "run_in_background": true}}, "")
		acc.AddToolUse(&cagoblocks.ToolUseBlock{ID: "agrctl", Name: "Bash", Input: map[string]any{"command": "agrctl send", "run_in_background": true}}, "")
		cards := map[string]*blocks.SubagentStateBlock{
			"agent-fg": {ParentToolCallID: "agent-fg", Kind: agentruntime.SubagentKindLocalAgent, Status: "running",
				Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "waiting"}}},
			"agent-bg": {ParentToolCallID: "agent-bg", Kind: agentruntime.SubagentKindLocalAgent, Status: "running",
				Runs: []agentruntime.SubagentRun{{ID: "run-0", Status: "running"}, {ID: "run-1", Status: "completed"}}},
			"bash-bg": {ParentToolCallID: "bash-bg", Kind: agentruntime.SubagentKindLocalBash, Status: "running"},
			"agrctl": {ParentToolCallID: "agrctl", Kind: agentruntime.SubagentKindLocalBash, Status: "running",
				Origin: agentruntime.SubagentOriginAgrctl},
			"done": {ParentToolCallID: "done", Kind: agentruntime.SubagentKindLocalBash, Status: "completed"},
		}
		final := acc.Finalize()
		for _, id := range []string{"agent-fg", "agent-bg", "bash-bg", "agrctl", "done"} {
			final = append(final, cards[id])
		}
		return acc, cards, final
	}

	Convey("Given a stopped turn whose agent process reported its identity", t, func() {
		acc, cards, final := newTurn()

		SettleInterruptedTurnCards(acc, final, true)

		Convey("Then the foreground subagent is canceled with its unfinished runs", func() {
			So(cards["agent-fg"].Status, ShouldEqual, "canceled")
			So(cards["agent-fg"].Runs[0].Status, ShouldEqual, "canceled")
		})

		Convey("Then background tasks keep running: the process may still run them, and its exit handling settles them otherwise", func() {
			So(cards["agent-bg"].Status, ShouldEqual, "running")
			So(cards["agent-bg"].Runs[0].Status, ShouldEqual, "running")
			So(cards["bash-bg"].Status, ShouldEqual, "running")
		})

		Convey("Then an agrctl card keeps its existing rule (canceled) and a finished card is untouched", func() {
			So(cards["agrctl"].Status, ShouldEqual, "canceled")
			So(cards["done"].Status, ShouldEqual, "completed")
		})
	})

	Convey("Given a stopped turn whose process identity is unknown", t, func() {
		acc, cards, final := newTurn()

		SettleInterruptedTurnCards(acc, final, false)

		Convey("Then a background command's result is unknown, not canceled", func() {
			So(cards["bash-bg"].Status, ShouldEqual, "unknown")
		})

		Convey("Then a background subagent is canceled and only its unfinished runs follow", func() {
			So(cards["agent-bg"].Status, ShouldEqual, "canceled")
			So(cards["agent-bg"].Runs[0].Status, ShouldEqual, "canceled")
			So(cards["agent-bg"].Runs[1].Status, ShouldEqual, "completed")
		})

		Convey("Then foreground, agrctl and finished cards follow the same rules as before", func() {
			So(cards["agent-fg"].Status, ShouldEqual, "canceled")
			So(cards["agrctl"].Status, ShouldEqual, "canceled")
			So(cards["done"].Status, ShouldEqual, "completed")
		})
	})
}
