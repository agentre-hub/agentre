package chat_svc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/logger"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/ctlbind"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// ctl_subagent_test.go 钉住 agrctl send --wait 的本机前台子代理卡(spec 2026-10-27
// 「Binding」「Card lifecycle」):父轮(本机、进行中)的那条 shell 调用经 t.mu 原地升级成
// agrctl overlay;子会话的工具调用 / 结果实时镜像成嵌套步骤且只出现一次;进度、模型、
// 用量跟着子会话走;终态在 Finish 返回时已经落定(serveSend 随后才写响应、shell 才拿到
// 结果);一条 shell 调用只绑一个子会话;不能确定时一律不绑并记 info 日志。
//
// 父轮驱动的是生产的 runTurn(approvalTurnRig,会话 41);子会话是一只真实的 turnRun,
// 经生产的 applyLive 投递事件 —— 镜像接在那里,事件循环怎么与父轮交错正是要守的东西。

const ctlChildSessionID = int64(99)

const reviewCommand = `agrctl send --wait --agent reviewer "审一下 PR 42"`

func bashCall(id, command string, background bool) agentruntime.ToolCall {
	in := map[string]any{"command": command}
	if background {
		in["run_in_background"] = true
	}
	raw, _ := json.Marshal(in)
	return agentruntime.ToolCall{ID: id, Name: "Bash", Input: raw}
}

func reviewBind() CtlSendBindRequest {
	return CtlSendBindRequest{CallerSessionID: approvalSessionID, AgentName: "reviewer", Task: "审一下 PR 42"}
}

// asyncCommand / asyncBind 是不带 --wait 的异步 send(spec 2026-12-04):卡片 kind 是
// agrctl_async,状态只归注入方。
const asyncCommand = `agrctl send --agent reviewer "审一下 PR 42"`

func asyncBind() CtlSendBindRequest {
	req := reviewBind()
	req.Async = true
	return req
}

// newCtlChildTurn 起一只子会话的 turnRun(本机 runtime);事件经 feedChild 走生产的 applyLive。
func newCtlChildTurn(svc *chatSvc, model string) *turnRun {
	child := &turnRun{
		svc:  svc,
		sess: &chat_entity.Session{ID: ctlChildSessionID, AgentID: 8},
		be: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   12,
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		},
		assistantMsg: &chat_entity.Message{
			ID: 9901, SessionID: ctlChildSessionID, Role: "assistant", Model: model, BlocksJSON: "[]",
		},
		stream: StreamName(ctlChildSessionID, 9901),
		acc:    turn.New(),
	}
	child.initSegment(time.Now())
	return child
}

func feedChild(child *turnRun, ev agentruntime.Event) {
	child.locked(func() { child.applyLive(context.Background(), ev, false) })
}

// parentView 在父轮的 t.mu 下取一份父转录快照(值拷贝,不与镜像那条 goroutine 竞争)。
type parentView struct {
	overlays      []blocks.SubagentStateBlock
	nestedUses    []string
	nestedResults []string
}

func readParent(svc *chatSvc) parentView {
	t := svc.activeTurn(approvalSessionID)
	if t == nil {
		return parentView{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return viewOf(t.acc.Snapshot())
}

func outerCalls(svc *chatSvc) int {
	t := svc.activeTurn(approvalSessionID)
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.acc.OuterToolUses())
}

func viewOf(snapshot []cagoblocks.ContentBlock) parentView {
	var v parentView
	for _, b := range snapshot {
		switch blk := b.(type) {
		case *blocks.SubagentStateBlock:
			cp := *blk
			cp.Runs = append([]agentruntime.SubagentRun(nil), blk.Runs...)
			v.overlays = append(v.overlays, cp)
		case *blocks.NestedToolUseBlock:
			v.nestedUses = append(v.nestedUses, blk.ID)
		case *blocks.NestedToolResultBlock:
			v.nestedResults = append(v.nestedResults, blk.ToolCallID)
		}
	}
	return v
}

func eventually(cond func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return cond()
}

// observeChatLogs 把全局 logger 换成可观测的 core,用例结束还原。
func observeChatLogs(t *testing.T) *observer.ObservedLogs {
	core, logs := observer.New(zapcore.InfoLevel)
	old := logger.Default()
	logger.SetLogger(zap.New(core))
	t.Cleanup(func() { logger.SetLogger(old) })
	return logs
}

func ctlNotBoundReasons(logs *observer.ObservedLogs) []string {
	entries := logs.FilterMessage("chat_svc.bindCtlSend: subagent card not bound").All()
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ContextMap()["reason"].(string))
	}
	return out
}

func (r *approvalTurnRig) subagentEvents(kind ChatStreamEventKind) []ChatStreamEvent {
	r.emitter.mu.Lock()
	defer r.emitter.mu.Unlock()
	var out []ChatStreamEvent
	for _, p := range r.emitter.payloads {
		if ev, ok := p.(ChatStreamEvent); ok && ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func TestCtlSend_GivenLocalForegroundShellCall_WhenChildRunsToCompletion_ThenCardIsLiveAndSettledBeforeReturn(t *testing.T) {
	Convey("Given 本机父轮正在跑 `agrctl send --wait` 的前台 Bash, 子会话先吐了一步才绑定", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.deps.message.EXPECT().UpdateUsage(gomock.Any(), int64(9901), gomock.Any()).Return(nil).AnyTimes()

		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "claude-sonnet-4")
		feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})

		Convey("When 绑定, Then 那条 shell 调用原地升级成运行中的 agrctl overlay(落库 + 实时事件),起轮前的那一步也补上", func() {
			So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)

			v := readParent(rig.svc)
			So(v.overlays, ShouldHaveLength, 1)
			o := v.overlays[0]
			So(o.ParentToolCallID, ShouldEqual, "sh-1")
			So(o.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctl)
			So(o.ChildSessionID, ShouldEqual, ctlChildSessionID)
			So(o.Status, ShouldEqual, "running")
			So(o.Description, ShouldEqual, "审一下 PR 42")
			So(o.Runs, ShouldHaveLength, 1)
			So(o.Runs[0].Agent, ShouldEqual, "reviewer")
			So(o.Runs[0].Task, ShouldEqual, "审一下 PR 42")
			So(o.Runs[0].Status, ShouldEqual, "running")

			stored := rig.lastCheckpoint()
			So(blockTypes(stored), ShouldContain, "subagent_state")
			started := rig.subagentEvents(StreamSubagentStarted)
			So(started, ShouldHaveLength, 1)
			So(started[0].ToolCallID, ShouldEqual, "sh-1")

			So(eventually(func() bool {
				return len(readParent(rig.svc).nestedUses) == 1
			}), ShouldBeTrue)
			So(readParent(rig.svc).nestedUses[0], ShouldEqual, ctlbind.NestedToolCallID("sh-1", "c-1"))

			Convey("When 子会话继续(同一调用重复投递、结果、用量), Then 嵌套步骤各只一份,进度/模型/用量跟上", func() {
				feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})
				feedChild(child, agentruntime.ToolResult{ToolCallID: "c-1", Content: "package a"})
				feedChild(child, agentruntime.ToolResult{ToolCallID: "c-1", Content: "package a"})
				feedChild(child, agentruntime.UsageUpdate{Usage: &provider.Usage{CompletionTokens: 30}, TotalInputTokens: 1000})

				So(eventually(func() bool {
					v := readParent(rig.svc)
					return len(v.nestedResults) == 1 && len(v.overlays) == 1 && v.overlays[0].TotalTokens == 1030
				}), ShouldBeTrue)
				v := readParent(rig.svc)
				So(v.nestedUses, ShouldHaveLength, 1)
				o := v.overlays[0]
				So(o.ToolUses, ShouldEqual, 1)
				So(o.LastToolName, ShouldEqual, "Read")
				So(o.Model, ShouldEqual, "claude-sonnet-4")

				Convey("When Finish(completed), Then 返回时卡片已是完成态并带最终文本、实时 done 已发,之后子会话的事件不再镜像", func() {
					watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM", AssistantMessageID: 9901})

					v := readParent(rig.svc)
					o := v.overlays[0]
					So(o.Status, ShouldEqual, "completed")
					So(o.FinalText, ShouldEqual, "LGTM")
					So(o.Runs[0].Status, ShouldEqual, "completed")
					So(o.Runs[0].Summary, ShouldEqual, "LGTM")
					So(o.Runs[0].Model, ShouldEqual, "claude-sonnet-4")
					So(rig.subagentEvents(StreamSubagentDone), ShouldHaveLength, 1)
					So(approvalsOverlayStatus(rig.lastCheckpoint()), ShouldEqual, "completed")

					feedChild(child, agentruntime.ToolCall{ID: "c-2", Name: "Bash"})
					time.Sleep(20 * time.Millisecond)
					So(readParent(rig.svc).nestedUses, ShouldHaveLength, 1)

					rig.feed(agentruntime.ToolResult{ToolCallID: "sh-1", Content: "LGTM"}, StreamToolResult)
					rig.endTurn()
					rig.mu.Lock()
					final := decodeStored(t, rig.finalBlocks)
					rig.mu.Unlock()
					So(approvalsOverlayStatus(final), ShouldEqual, "completed")
					// 重载读的就是这份:卡片名、模型、状态都在单运行快照里。
					So(storedOverlay(final).Runs, ShouldResemble, []agentruntime.SubagentRun{{
						ID: "agrctl:99", Agent: "reviewer", Task: "审一下 PR 42",
						Status: "completed", Model: "claude-sonnet-4", ToolUses: 1, LastToolName: "Read", Summary: "LGTM",
					}})
				})

				Convey("When Finish(failed), Then 卡片收成失败,原因进最终文本,已镜像的步骤保留", func() {
					watch.Finish(ctx, CtlSendOutcome{Status: CtlSendFailed, FinalText: "boom"})
					v := readParent(rig.svc)
					So(v.overlays[0].Status, ShouldEqual, "failed")
					So(v.overlays[0].FinalText, ShouldEqual, "boom")
					So(v.overlays[0].Runs[0].ErrorMessage, ShouldEqual, "boom")
					So(v.nestedUses, ShouldHaveLength, 1)
				})

				Convey("When Finish(canceled), Then 卡片显示已停止", func() {
					watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCanceled})
					So(readParent(rig.svc).overlays[0].Status, ShouldEqual, "canceled")
				})
			})
		})
	})
}

// storedOverlay 取落库转录里唯一那块 subagent_state。
func storedOverlay(stored []storedBlock) blocks.SubagentStateBlock {
	for _, b := range stored {
		if b.Type != "subagent_state" {
			continue
		}
		var sb blocks.SubagentStateBlock
		if err := json.Unmarshal(b.Data, &sb); err == nil {
			return sb
		}
	}
	return blocks.SubagentStateBlock{}
}

// approvalsOverlayStatus 取落库转录里唯一那块 subagent_state 的状态。
func approvalsOverlayStatus(stored []storedBlock) string {
	for _, b := range stored {
		if b.Type != "subagent_state" {
			continue
		}
		var sb blocks.SubagentStateBlock
		if err := json.Unmarshal(b.Data, &sb); err == nil {
			return sb.Status
		}
	}
	return ""
}

func TestCtlSend_GivenChildWithoutLiveModel_WhenFinished_ThenModelComesFromChildFinalMessage(t *testing.T) {
	Convey("Given 子会话起轮时还不知道模型(CLI 登录), When 收尾, Then 模型取自子轮最终那条消息", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.deps.message.EXPECT().Find(gomock.Any(), int64(9901)).
			Return(&chat_entity.Message{ID: 9901, SessionID: ctlChildSessionID, Model: "gpt-5"}, nil)
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)

		watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "ok", AssistantMessageID: 9901})
		o := readParent(rig.svc).overlays[0]
		So(o.Model, ShouldEqual, "gpt-5")
		So(o.Runs[0].Model, ShouldEqual, "gpt-5")
	})
}

func TestCtlSend_GivenShellCallAlreadyBound_WhenSecondSendArrives_ThenItStaysUnbound(t *testing.T) {
	Convey("Given 同一条 shell 调用已绑过一个子会话, When 同一命令里的第二个 send --wait 到达, Then 不再绑定,记 already_bound", t, func() {
		logs := observeChatLogs(t)
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.feed(bashCall("sh-1", reviewCommand+"; "+reviewCommand, false), StreamToolUse)
		first := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer first.Close()
		So(first.Bind(ctx, reviewBind()), ShouldBeTrue)

		second := rig.svc.WatchCtlSend(ctlChildSessionID + 1)
		defer second.Close()
		So(second.Bind(ctx, reviewBind()), ShouldBeFalse)
		So(ctlNotBoundReasons(logs), ShouldResemble, []string{string(ctlbind.ReasonAlreadyBound)})

		v := readParent(rig.svc)
		So(v.overlays, ShouldHaveLength, 1)
		So(v.overlays[0].ChildSessionID, ShouldEqual, ctlChildSessionID)
		second.Finish(ctx, CtlSendOutcome{Status: CtlSendFailed, FinalText: "x"})
		So(readParent(rig.svc).overlays[0].Status, ShouldEqual, "running")
	})
}

func TestCtlSend_GivenNoSafeTarget_ThenNothingIsBoundAndTheReasonIsLogged(t *testing.T) {
	Convey("不能确定子会话对应哪条 shell 调用时,一律不绑定、父转录不变、记 info 日志", t, func() {
		logs := observeChatLogs(t)
		ctx := context.Background()

		Convey("调用方会话没有在跑的轮 → no_active_turn", func() {
			deps := setupPeerSessionTest(t)
			w := deps.svc.WatchCtlSend(ctlChildSessionID)
			defer w.Close()
			So(w.Bind(ctx, reviewBind()), ShouldBeFalse)
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{"no_active_turn"})
		})

		Convey("调用方会话的轮在 agentred 上跑(远端父轮)且 agentred 没有附来绑定 → no_host_binding", func() {
			deps := setupPeerSessionTest(t)
			parent := &turnRun{
				svc: deps.svc, sess: &chat_entity.Session{ID: approvalSessionID}, acc: turn.New(),
				previews: make(chan agentruntime.Event),
			}
			deps.svc.activeTurns.Store(approvalSessionID, parent)
			w := deps.svc.WatchCtlSend(ctlChildSessionID)
			defer w.Close()
			So(w.Bind(ctx, reviewBind()), ShouldBeFalse)
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{"no_host_binding"})
		})

		cases := []struct {
			name   string
			calls  []agentruntime.ToolCall
			reason string
		}{
			{"命令里没有 agrctl send → no_candidate", []agentruntime.ToolCall{bashCall("sh-1", "ls -la", false)}, string(ctlbind.ReasonNoCandidate)},
			{"两条一模一样的命令 → ambiguous", []agentruntime.ToolCall{
				bashCall("sh-1", reviewCommand, false), bashCall("sh-2", reviewCommand, false),
			}, string(ctlbind.ReasonAmbiguous)},
		}
		for _, tc := range cases {
			Convey(tc.name, func() {
				rig := startApprovalTurn(t)
				for _, c := range tc.calls {
					rig.feed(c, StreamToolUse)
				}
				// feed 只等「见过 tool_use」:第二条要另等它真的进了父轮的累加器。
				So(eventually(func() bool { return outerCalls(rig.svc) == len(tc.calls) }), ShouldBeTrue)
				w := rig.svc.WatchCtlSend(ctlChildSessionID)
				defer w.Close()
				child := newCtlChildTurn(rig.svc, "m")
				feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})

				So(w.Bind(ctx, reviewBind()), ShouldBeFalse)
				// 没有候选时绑定先待定(调用可能还没登记),send 收尾时才判定不绑。
				w.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "x"})
				So(ctlNotBoundReasons(logs), ShouldResemble, []string{tc.reason})
				v := readParent(rig.svc)
				So(v.overlays, ShouldBeEmpty)
				So(v.nestedUses, ShouldBeEmpty)
				So(rig.subagentEvents(StreamSubagentStarted), ShouldBeEmpty)
			})
		}
	})
}

func TestCtlSend_GivenBindFailed_WhenChildKeepsRunning_ThenItsEventsAreNotRetained(t *testing.T) {
	Convey("Given 子会话起轮前攒了一步、绑定却失败(没有在跑的父轮), When 子会话在 send 返回前继续出步骤, Then 这些事件不再攒在登记里", t, func() {
		deps := setupPeerSessionTest(t)
		deps.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 子会话自己的转录
		ctx := context.Background()
		w := deps.svc.WatchCtlSend(ctlChildSessionID)
		defer w.Close()
		child := newCtlChildTurn(deps.svc, "m")
		feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})

		So(w.Bind(ctx, reviewBind()), ShouldBeFalse)
		for i := 0; i < 3; i++ {
			feedChild(child, agentruntime.ToolResult{ToolCallID: "c-1", Content: strings.Repeat("x", 1024)})
		}
		watch := w.(*ctlSendWatch)
		watch.mu.Lock()
		retained := len(watch.queue)
		watch.mu.Unlock()
		So(retained, ShouldEqual, 0)
	})
}

func TestCtlSend_GivenParentLockHeld_WhenChildEmits_ThenChildEventLoopNeverWaitsOnParent(t *testing.T) {
	Convey("Given 已绑定且父轮的 t.mu 正被占着, When 子会话吐事件, Then 子会话的事件循环立刻返回,父轮放手后照样镜像", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)
		child := newCtlChildTurn(rig.svc, "m")

		parent := rig.svc.activeTurn(approvalSessionID)
		parent.mu.Lock()
		done := make(chan struct{})
		go func() {
			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})
			close(done)
		}()
		var returned bool
		select {
		case <-done:
			returned = true
		case <-time.After(time.Second):
		}
		parent.mu.Unlock()
		So(returned, ShouldBeTrue)
		So(eventually(func() bool { return len(readParent(rig.svc).nestedUses) == 1 }), ShouldBeTrue)
	})
}

func TestCtlSend_GivenForegroundCallStillRunningWhenParentTurnEnds_ThenTheCardIsSettledInTheOriginalMessage(t *testing.T) {
	Convey("Given 前台卡已绑定,父轮先结束而子任务还在跑(例如 Codex 的命令在父轮结束后仍在运行)", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.deps.message.EXPECT().UpdateUsage(gomock.Any(), int64(9901), gomock.Any()).Return(nil).AnyTimes()
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)
		child := newCtlChildTurn(rig.svc, "gpt-5")
		rig.endTurn()

		Convey("Then 父轮收尾不把卡片翻成已取消", func() {
			So(store.load().Status, ShouldEqual, "running")
		})

		Convey("When 子会话继续出步骤并收尾, Then 步骤、进度与终态写回原消息,不碰已收口那一轮的转录", func() {
			checkpointsBefore := parentCheckpoints(rig)

			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})
			feedChild(child, agentruntime.ToolResult{ToolCallID: "c-1", Content: "package a"})
			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})
			So(eventually(func() bool { return len(store.children()) == 2 }), ShouldBeTrue)

			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "late"})

			o := store.load()
			So(o.Status, ShouldEqual, "completed")
			So(o.FinalText, ShouldEqual, "late")
			So(o.ToolUses, ShouldEqual, 1)
			So(o.Model, ShouldEqual, "gpt-5")
			So(o.Runs, ShouldHaveLength, 1)
			So(o.Runs[0].Status, ShouldEqual, "completed")
			So(o.Runs[0].Summary, ShouldEqual, "late")
			So(o.Runs[0].Agent, ShouldEqual, "reviewer")
			So(store.children(), ShouldResemble, []string{
				"nested_tool_use:" + ctlbind.NestedToolCallID("sh-1", "c-1"),
				"nested_tool_result:" + ctlbind.NestedToolCallID("sh-1", "c-1"),
			})
			So(store.childIDs(), ShouldResemble, []string{ctlbind.NestedToolCallID("sh-1", "c-1")})

			So(parentCheckpoints(rig), ShouldEqual, checkpointsBefore)
			// 实时:写回走会话级旁路(同后台 subagent 的空闲活动),卡片元数据镜像到会话级流。
			started := rig.subagentEvents(StreamSubagentActivityStarted)
			So(started, ShouldNotBeEmpty)
			So(started[0].LaunchMessageID, ShouldEqual, 9001)
			So(started[0].ToolCallID, ShouldEqual, "sh-1")
			So(started[0].Stream, ShouldEqual, StreamName(approvalSessionID, 9001))
			So(rig.subagentEvents(StreamSubagentDone), ShouldHaveLength, 2)
		})
	})
}

func TestCtlSend_GivenClaudeBackgroundBash_ThenTheCardKeepsLocalBashSemanticsAndOutlivesTheTurn(t *testing.T) {
	Convey("Given 父轮跑 run_in_background 的 `agrctl send --wait`,shell 调用已经拿到结果", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.deps.message.EXPECT().UpdateUsage(gomock.Any(), int64(9901), gomock.Any()).Return(nil).AnyTimes()
		rig.feed(bashCall("sh-bg", reviewCommand, true), StreamToolUse)
		rig.feed(agentruntime.ToolResult{ToolCallID: "sh-bg", Content: "Command running in background with ID: bg-1"}, StreamToolResult)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "claude-sonnet-4")

		Convey("When 绑定, Then 仍升级成卡片,kind 保留 local_bash,带归属与子会话", func() {
			So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)
			o := readParent(rig.svc).overlays[0]
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindLocalBash)
			So(o.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(o.ChildSessionID, ShouldEqual, ctlChildSessionID)
			So(o.Status, ShouldEqual, "running")

			Convey("When CLI 的 task_started 认领这块、父轮结束, Then 后台面板列着它,停止按钮拿得到 task_id", func() {
				rig.feed(agentruntime.SubagentStarted{ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{
					Kind: agentruntime.SubagentKindLocalBash, TaskID: "bg-1", TaskDescription: "agrctl send",
				}}, StreamSubagentProgress)
				rig.endTurn()

				persisted := store.load()
				So(persisted.Status, ShouldEqual, "running")
				So(persisted.Kind, ShouldEqual, agentruntime.SubagentKindLocalBash)
				So(persisted.TaskID, ShouldEqual, "bg-1")
				So(persisted.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
				So(rig.svc.bgRunningActive(approvalSessionID), ShouldBeTrue)

				Convey("When 子会话出步骤并收尾, Then 内容写回原消息,状态仍归 CLI", func() {
					feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Grep"})
					feedChild(child, agentruntime.UsageUpdate{Usage: &provider.Usage{CompletionTokens: 30}, TotalInputTokens: 1000})
					So(eventually(func() bool {
						o := store.load()
						return len(store.children()) == 1 && o.TotalTokens == 1030
					}), ShouldBeTrue)

					watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM"})
					o := store.load()
					So(o.FinalText, ShouldEqual, "LGTM")
					So(o.ToolUses, ShouldEqual, 1)
					So(o.LastToolName, ShouldEqual, "Grep")
					So(o.Model, ShouldEqual, "claude-sonnet-4")
					So(o.Status, ShouldEqual, "running")
					So(o.Runs[0].Summary, ShouldEqual, "LGTM")
					So(o.TaskID, ShouldEqual, "bg-1")
				})
			})
		})
	})
}

func TestCtlSend_GivenParentAborted_WhenLateChildEventsArrive_ThenTheCanceledCardIsNotRevived(t *testing.T) {
	Convey("Given 前台卡已绑定,用户中止父轮、收尾把卡片标成已取消", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.deps.message.EXPECT().UpdateUsage(gomock.Any(), int64(9901), gomock.Any()).Return(nil).AnyTimes()
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)
		child := newCtlChildTurn(rig.svc, "m")
		rig.svc.aborted.Store(approvalSessionID, struct{}{})
		rig.endTurn()
		So(store.load().Status, ShouldEqual, "canceled")

		Convey("When 子会话迟到的步骤、进度与收尾到达, Then 步骤照常写回,卡片仍是已取消", func() {
			feedChild(child, agentruntime.ToolCall{ID: "c-9", Name: "Bash"})
			So(eventually(func() bool { return len(store.children()) == 1 && store.load().ToolUses == 1 }), ShouldBeTrue)
			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCanceled, FinalText: "stopped"})

			o := store.load()
			So(o.Status, ShouldEqual, "canceled")
			So(o.Runs[0].Status, ShouldEqual, "canceled")
		})
	})
}

func TestCtlSend_GivenParentTurnStillPersisting_WhenChildEmits_ThenTheWriteWaitsForTheHandOff(t *testing.T) {
	Convey("Given 前台卡已绑定,父轮已收口但收尾那一发落库还没完成", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)
		child := newCtlChildTurn(rig.svc, "m")
		parent := rig.svc.activeTurn(approvalSessionID)

		rig.mu.Lock() // 收尾的写库卡在这把锁上:整条消息的块还没落库
		rig.ending.Store(true)
		close(rig.events)
		So(eventually(func() bool {
			parent.mu.Lock()
			defer parent.mu.Unlock()
			return parent.transcriptClosed
		}), ShouldBeTrue)

		Convey("When 子会话此刻吐出一步, Then 收尾落库之前不写原消息(否则会被整条覆盖掉),落库之后补上", func() {
			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})
			time.Sleep(50 * time.Millisecond)
			writesBeforeHandOff := store.appendCalls()
			rig.mu.Unlock()
			<-rig.done

			So(writesBeforeHandOff, ShouldEqual, 0)
			So(eventually(func() bool { return len(store.children()) == 1 }), ShouldBeTrue)
			So(store.childIDs(), ShouldResemble, []string{ctlbind.NestedToolCallID("sh-1", "c-1")})
			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "ok"})
			So(store.load().Status, ShouldEqual, "completed")
		})
	})
}

// parentCheckpoints 数父消息的 checkpoint(带卡片的那些;子会话自己那条消息也走同一个桩)。
func parentCheckpoints(rig *approvalTurnRig) int {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	n := 0
	for _, raw := range rig.checkpoints {
		if strings.Contains(raw, `"subagent_state"`) {
			n++
		}
	}
	return n
}

// cardStore 是原消息里那张卡在库里的替身:PatchSubagentState 在它上面跑读-改-写(同仓储的
// 会话锁语义),AppendSubagentChildren 记下追加的子块。卡片的初值取父轮收尾落库的那一份 ——
// 收尾还没落库时库里没有这块(PatchSubagentState 定位不到)。
type cardStore struct {
	rig *approvalTurnRig

	mu      sync.Mutex // 守 overlay;读初值时还会去拿 rig.mu
	overlay *blocks.SubagentStateBlock

	appendMu sync.Mutex // 守追加记录,与 mu 分开:落库卡在半路时也读得到
	blocks   []string   // 追加的子块:"<type>:<id>"
	ids      []string
	appends  int
}

func expectCardWrites(rig *approvalTurnRig) *cardStore {
	store := &cardStore{rig: rig}
	rig.deps.message.EXPECT().PatchSubagentState(gomock.Any(), approvalSessionID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, toolCallID string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			cur := store.persistedLocked()
			if cur == nil || cur.ParentToolCallID != toolCallID {
				return false, nil
			}
			next := cloneOverlay(*cur)
			if mutate(&next) {
				store.overlay = &next
			}
			return true, nil
		}).AnyTimes()
	rig.deps.message.EXPECT().AppendSubagentChildren(gomock.Any(), approvalSessionID, gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, childJSON string, ids []string) error {
			var stored []storedBlock
			if err := json.Unmarshal([]byte(childJSON), &stored); err != nil {
				return err
			}
			store.appendMu.Lock()
			defer store.appendMu.Unlock()
			store.appends++
			for _, b := range stored {
				var id struct {
					ID         string `json:"id"`
					ToolCallID string `json:"tool_call_id"`
				}
				_ = json.Unmarshal(b.Data, &id)
				store.blocks = append(store.blocks, b.Type+":"+id.ID+id.ToolCallID)
			}
			store.ids = append(store.ids, ids...)
			return nil
		}).AnyTimes()
	return store
}

// persistedLocked 交回库里此刻的那张卡:改写过就是改写后的,否则是收尾落库的那一份。
func (s *cardStore) persistedLocked() *blocks.SubagentStateBlock {
	if s.overlay != nil {
		return s.overlay
	}
	s.rig.mu.Lock()
	raw := s.rig.finalBlocks
	s.rig.mu.Unlock()
	if raw == "" {
		return nil
	}
	var stored []storedBlock
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil
	}
	for _, b := range stored {
		if b.Type != "subagent_state" {
			continue
		}
		var sb blocks.SubagentStateBlock
		if json.Unmarshal(b.Data, &sb) == nil {
			s.overlay = &sb
			return s.overlay
		}
	}
	return nil
}

func (s *cardStore) load() blocks.SubagentStateBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.persistedLocked()
	if cur == nil {
		return blocks.SubagentStateBlock{}
	}
	return cloneOverlay(*cur)
}

func (s *cardStore) children() []string {
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	return append([]string(nil), s.blocks...)
}

func (s *cardStore) childIDs() []string {
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	return append([]string(nil), s.ids...)
}

func (s *cardStore) appendCalls() int {
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	return s.appends
}

func cloneOverlay(b blocks.SubagentStateBlock) blocks.SubagentStateBlock {
	b.Runs = append([]agentruntime.SubagentRun(nil), b.Runs...)
	b.NestedToolCallIDs = append([]string(nil), b.NestedToolCallIDs...)
	return b
}

// ── send 早于它的 shell 调用登记(Codex:command_execution 在 send 到达之后才开始)──────────

// pendingWindow 把这只登记的「待定绑定」时长调到用例的量级。
func pendingWindow(w CtlSendWatch, d time.Duration) CtlSendWatch {
	w.(*ctlSendWatch).bindWindow = d
	return w
}

// awaitParentTurn 等 runTurn 把父轮登记为进行中(send 到达时什么都还没喂进来)。
func awaitParentTurn(rig *approvalTurnRig) {
	So(eventually(func() bool { return rig.svc.activeTurn(approvalSessionID) != nil }), ShouldBeTrue)
}

func retainedChildEvents(w CtlSendWatch) int {
	watch := w.(*ctlSendWatch)
	watch.mu.Lock()
	defer watch.mu.Unlock()
	return len(watch.queue)
}

func TestCtlSend_GivenSendArrivesBeforeItsShellCall_WhenTheCallReachesTheParentTurn_ThenItIsUpgraded(t *testing.T) {
	Convey("Given 本机父轮进行中,send 已到达、子会话已经吐了一步,而发出它的 shell 调用还没登记进父轮", t, func() {
		logs := observeChatLogs(t)
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		rig.deps.message.EXPECT().UpdateUsage(gomock.Any(), int64(9901), gomock.Any()).Return(nil).AnyTimes()
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "gpt-5")
		feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})

		So(watch.Bind(ctx, reviewBind()), ShouldBeFalse) // 此刻还没有可绑的调用
		So(ctlNotBoundReasons(logs), ShouldBeEmpty)      // 不判死:绑定保持待定
		So(readParent(rig.svc).overlays, ShouldBeEmpty)

		Convey("When 那条 shell 调用随后登记进父轮, Then 它原地升级成卡片,待定期间攒下的步骤补上,收尾照常", func() {
			rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)

			So(eventually(func() bool {
				v := readParent(rig.svc)
				return len(v.overlays) == 1 && len(v.nestedUses) == 1
			}), ShouldBeTrue)
			v := readParent(rig.svc)
			So(v.overlays[0].ParentToolCallID, ShouldEqual, "sh-1")
			So(v.overlays[0].ChildSessionID, ShouldEqual, ctlChildSessionID)
			So(v.overlays[0].Runs[0].Agent, ShouldEqual, "reviewer")
			So(v.nestedUses[0], ShouldEqual, ctlbind.NestedToolCallID("sh-1", "c-1"))
			So(rig.subagentEvents(StreamSubagentStarted), ShouldHaveLength, 1)
			So(ctlNotBoundReasons(logs), ShouldBeEmpty)

			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM"})
			o := readParent(rig.svc).overlays[0]
			So(o.Status, ShouldEqual, "completed")
			So(o.FinalText, ShouldEqual, "LGTM")
		})

		Convey("When 先登记一条不相干的 shell 调用, Then 不绑它,仍等自己那条", func() {
			rig.feed(bashCall("sh-0", "ls -la", false), StreamToolUse)
			rig.events <- bashCall("sh-1", reviewCommand, false)
			So(eventually(func() bool { return len(readParent(rig.svc).overlays) == 1 }), ShouldBeTrue)
			So(readParent(rig.svc).overlays[0].ParentToolCallID, ShouldEqual, "sh-1")
		})
	})
}

func TestCtlSend_GivenPendingBinding_WhenItCannotResolve_ThenTheShellCallStaysPlain(t *testing.T) {
	Convey("Given send 到达时父轮里还没有它的 shell 调用(绑定待定)", t, func() {
		logs := observeChatLogs(t)
		ctx := context.Background()

		Convey("When 有界的等待到期之后那条调用才登记, Then 不再升级,放掉攒下的子会话事件,记 no_candidate", func() {
			rig := startApprovalTurn(t)
			awaitParentTurn(rig)
			watch := pendingWindow(rig.svc.WatchCtlSend(ctlChildSessionID), 20*time.Millisecond)
			defer watch.Close()
			child := newCtlChildTurn(rig.svc, "m")
			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})
			So(watch.Bind(ctx, reviewBind()), ShouldBeFalse)

			So(eventually(func() bool { return len(ctlNotBoundReasons(logs)) == 1 }), ShouldBeTrue)
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{string(ctlbind.ReasonNoCandidate)})
			So(retainedChildEvents(watch), ShouldEqual, 0)

			rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
			So(eventually(func() bool { return outerCalls(rig.svc) == 1 }), ShouldBeTrue)
			feedChild(child, agentruntime.ToolCall{ID: "c-2", Name: "Read"})
			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "x"})
			v := readParent(rig.svc)
			So(v.overlays, ShouldBeEmpty)
			So(v.nestedUses, ShouldBeEmpty)
			So(rig.subagentEvents(StreamSubagentStarted), ShouldBeEmpty)
			So(retainedChildEvents(watch), ShouldEqual, 0)
		})

		Convey("When 父轮先收口, Then 不再等,记 no_candidate,收尾落库的转录里没有卡片", func() {
			rig := startApprovalTurn(t)
			awaitParentTurn(rig)
			watch := rig.svc.WatchCtlSend(ctlChildSessionID)
			defer watch.Close()
			child := newCtlChildTurn(rig.svc, "m")
			feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})
			So(watch.Bind(ctx, reviewBind()), ShouldBeFalse)

			rig.endTurn()
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{string(ctlbind.ReasonNoCandidate)})
			So(retainedChildEvents(watch), ShouldEqual, 0)
			rig.mu.Lock()
			final := decodeStored(t, rig.finalBlocks)
			rig.mu.Unlock()
			So(blockTypes(final), ShouldNotContain, "subagent_state")
			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "x"})
			So(ctlNotBoundReasons(logs), ShouldHaveLength, 1)
		})

		Convey("When send 在调用登记之前就收尾(Finish), Then 之后登记的调用保持普通 shell 行", func() {
			rig := startApprovalTurn(t)
			awaitParentTurn(rig)
			watch := rig.svc.WatchCtlSend(ctlChildSessionID)
			defer watch.Close()
			So(watch.Bind(ctx, reviewBind()), ShouldBeFalse)
			watch.Finish(ctx, CtlSendOutcome{Status: CtlSendFailed, FinalText: "boom"})
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{string(ctlbind.ReasonNoCandidate)})

			rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
			So(eventually(func() bool { return outerCalls(rig.svc) == 1 }), ShouldBeTrue)
			time.Sleep(20 * time.Millisecond)
			So(readParent(rig.svc).overlays, ShouldBeEmpty)
		})
	})
}

func TestCtlSend_GivenTwoPendingSends_WhenOneShellCallCouldTakeEither_ThenNeitherBinds(t *testing.T) {
	Convey("Given 两个 send 都早于各自的 shell 调用到达,目标与任务一样", t, func() {
		logs := observeChatLogs(t)
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		first := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer first.Close()
		second := rig.svc.WatchCtlSend(ctlChildSessionID + 1)
		defer second.Close()
		So(first.Bind(ctx, reviewBind()), ShouldBeFalse)
		So(second.Bind(ctx, reviewBind()), ShouldBeFalse)

		Convey("When 只有一条能被它们俩任一认领的调用登记, Then 两个都不绑(分不清是谁的),记 ambiguous,之后的调用也不再绑", func() {
			rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
			So(eventually(func() bool { return len(ctlNotBoundReasons(logs)) == 2 }), ShouldBeTrue)
			So(ctlNotBoundReasons(logs), ShouldResemble, []string{string(ctlbind.ReasonAmbiguous), string(ctlbind.ReasonAmbiguous)})
			So(readParent(rig.svc).overlays, ShouldBeEmpty)

			rig.events <- bashCall("sh-2", reviewCommand, false)
			So(eventually(func() bool { return outerCalls(rig.svc) == 2 }), ShouldBeTrue)
			So(readParent(rig.svc).overlays, ShouldBeEmpty)
		})
	})
}

func TestCtlSend_GivenPendingSend_WhenAnotherSendsCallToTheSameAgentArrives_ThenItWaitsForItsOwnCall(t *testing.T) {
	Convey("Given send A(任务「审一下 PR 42」)早于它的 shell 调用到达、绑定待定", t, func() {
		logs := observeChatLogs(t)
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeFalse)

		Convey("When 先登记的是 send B(同一 agent、另一个任务)的调用, Then A 不认领它;A 自己的调用登记后才升级", func() {
			rig.feed(bashCall("sh-b", `agrctl send --wait --agent reviewer "看一下 PR 43"`, false), StreamToolUse)
			So(eventually(func() bool { return outerCalls(rig.svc) == 1 }), ShouldBeTrue)
			time.Sleep(20 * time.Millisecond)
			So(readParent(rig.svc).overlays, ShouldBeEmpty)
			So(ctlNotBoundReasons(logs), ShouldBeEmpty) // 仍在等,不判死

			rig.events <- bashCall("sh-a", reviewCommand, false)
			So(eventually(func() bool { return len(readParent(rig.svc).overlays) == 1 }), ShouldBeTrue)
			So(readParent(rig.svc).overlays[0].ParentToolCallID, ShouldEqual, "sh-a")
		})
	})
}

// ── 异步 send(不带 --wait)的卡片(spec 2026-12-04)────────────────────────────

func TestCtlSend_GivenLocalAsyncSend_WhenChildRuns_ThenTheCardIsAgrctlAsyncAndSettlesWithTheChild(t *testing.T) {
	Convey("Given 本机父轮正在跑不带 --wait 的 `agrctl send` 的前台 Bash, 子会话先吐了一步才绑定", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "claude-sonnet-4")
		feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})

		Convey("When 绑定, Then 那条 shell 调用升级成 agrctl_async 卡,归属、子会话与任务照旧,Started 帧带 agrctl_async", func() {
			So(watch.Bind(ctx, asyncBind()), ShouldBeTrue)

			v := readParent(rig.svc)
			So(v.overlays, ShouldHaveLength, 1)
			o := v.overlays[0]
			So(o.ParentToolCallID, ShouldEqual, "sh-async")
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(o.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(o.ChildSessionID, ShouldEqual, ctlChildSessionID)
			So(o.Status, ShouldEqual, "running")
			So(o.Runs[0].Agent, ShouldEqual, "reviewer")
			So(o.Runs[0].Task, ShouldEqual, "审一下 PR 42")

			started := rig.subagentEvents(StreamSubagentStarted)
			So(started, ShouldHaveLength, 1)
			So(started[0].ToolCallID, ShouldEqual, "sh-async")
			So(started[0].Subagent, ShouldNotBeNil)
			So(started[0].Subagent.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)

			So(eventually(func() bool { return len(readParent(rig.svc).nestedUses) == 1 }), ShouldBeTrue)

			Convey("When 子轮成功收尾, Then 卡片在原位收成完成态并带最终文本", func() {
				watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM", AssistantMessageID: 9901})
				o := readParent(rig.svc).overlays[0]
				So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
				So(o.Status, ShouldEqual, "completed")
				So(o.FinalText, ShouldEqual, "LGTM")
				So(o.Runs[0].Status, ShouldEqual, "completed")
				So(o.Runs[0].Summary, ShouldEqual, "LGTM")
			})

			Convey("When 子轮失败 / 被停, Then 卡片分别收成失败(带原因) / 已停止", func() {
				watch.Finish(ctx, CtlSendOutcome{Status: CtlSendFailed, FinalText: "boom"})
				o := readParent(rig.svc).overlays[0]
				So(o.Status, ShouldEqual, "failed")
				So(o.FinalText, ShouldEqual, "boom")
			})
		})
	})
}

func TestCtlSend_GivenClaudeBackgroundBashWithAsyncSend_ThenTheAdoptedCardBecomesAgrctlAsync(t *testing.T) {
	Convey("Given 父轮跑 run_in_background 的异步 `agrctl send`,CLI 已经为这条 Bash 建了 local_bash overlay", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		// CLI 的 task_started 带 task_id,父轮里没有同 id 的卡,仓储回「没有」。
		rig.deps.message.EXPECT().ResumeSubagentByTaskID(gomock.Any(), approvalSessionID, "bg-1", "running").
			Return("", nil).AnyTimes()
		rig.deps.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), approvalSessionID, "bg-1").
			Return(nil, nil).AnyTimes()
		rig.feed(bashCall("sh-bg", asyncCommand, true), StreamToolUse)
		rig.feed(agentruntime.SubagentStarted{ToolCallID: "sh-bg", Info: agentruntime.SubagentInfo{
			Kind: agentruntime.SubagentKindLocalBash, TaskID: "bg-1", TaskDescription: "agrctl send",
		}}, StreamSubagentStarted)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "claude-sonnet-4")

		Convey("When 绑定, Then 认领那块 overlay 并把 kind 改成 agrctl_async,不再另起一块", func() {
			before := len(rig.subagentEvents(StreamSubagentStarted)) // CLI 自己那一帧
			So(watch.Bind(ctx, asyncBind()), ShouldBeTrue)

			v := readParent(rig.svc)
			So(v.overlays, ShouldHaveLength, 1)
			o := v.overlays[0]
			So(o.ParentToolCallID, ShouldEqual, "sh-bg")
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(o.Origin, ShouldEqual, agentruntime.SubagentOriginAgrctl)
			So(o.ChildSessionID, ShouldEqual, ctlChildSessionID)
			So(o.Status, ShouldEqual, "running")
			started := rig.subagentEvents(StreamSubagentStarted)[before:]
			So(started, ShouldHaveLength, 1)
			So(started[0].Subagent.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)

			Convey("When 子会话收尾, Then 状态归注入方:卡片收成完成态(后台 Bash 的 CLI 状态不参与)", func() {
				feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Grep"})
				So(eventually(func() bool { return len(readParent(rig.svc).nestedUses) == 1 }), ShouldBeTrue)

				watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM"})
				o := readParent(rig.svc).overlays[0]
				So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
				So(o.Status, ShouldEqual, "completed")
				So(o.FinalText, ShouldEqual, "LGTM")
				So(rig.subagentEvents(StreamSubagentDone), ShouldHaveLength, 1)
			})
		})
	})
}

func TestCtlSend_GivenAsyncSendArrivesBeforeItsShellCall_WhenTheCallReachesTheParentTurn_ThenTheCardIsAgrctlAsync(t *testing.T) {
	Convey("Given 异步 send 早于它的 shell 调用到达(绑定待定)", t, func() {
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, asyncBind()), ShouldBeFalse)

		Convey("When 那条调用随后登记进父轮, Then 待定绑定也用 agrctl_async 升级", func() {
			rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)
			So(eventually(func() bool { return len(readParent(rig.svc).overlays) == 1 }), ShouldBeTrue)
			o := readParent(rig.svc).overlays[0]
			So(o.ParentToolCallID, ShouldEqual, "sh-async")
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(rig.subagentEvents(StreamSubagentStarted), ShouldHaveLength, 1)
			So(rig.subagentEvents(StreamSubagentStarted)[0].Subagent.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
		})
	})
}

// progressStatuses 取实时 subagent_progress 事件里带状态的那些帧的状态(纯进度帧跳过)。
func progressStatuses(events []ChatStreamEvent) []string {
	var out []string
	for _, ev := range events {
		if ev.Subagent != nil && ev.Subagent.Status != "" {
			out = append(out, ev.Subagent.Status)
		}
	}
	return out
}

// childSession 是子会话自己的那条会话行(它此刻在跑)。
func childSession() *chat_entity.Session {
	return &chat_entity.Session{ID: ctlChildSessionID, AgentStatus: "running"}
}

func TestCtlSend_GivenAsyncCard_WhenChildWaitsForInput_ThenTheCardShowsWaitingAndRunningAgain(t *testing.T) {
	Convey("Given 本机父轮的异步卡已绑定,子会话在跑", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		child := newCtlChildTurn(rig.svc, "claude-sonnet-4")
		childSess := childSession()
		feedChild(child, agentruntime.ToolCall{ID: "c-1", Name: "Read"})
		So(watch.Bind(ctx, asyncBind()), ShouldBeTrue)
		So(eventually(func() bool { return len(readParent(rig.svc).nestedUses) == 1 }), ShouldBeTrue)

		Convey("When 子会话开始等用户输入, Then 卡片翻成等待中,实时事件也带 waiting", func() {
			rig.svc.markSessionWaiting(ctx, childSess, StreamName(ctlChildSessionID, 9901))

			So(eventually(func() bool {
				v := readParent(rig.svc)
				return len(v.overlays) == 1 && v.overlays[0].Status == "waiting"
			}), ShouldBeTrue)
			o := readParent(rig.svc).overlays[0]
			So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(o.Status, ShouldEqual, "waiting")
			So(o.Runs[0].Status, ShouldEqual, "waiting")
			So(progressStatuses(rig.subagentEvents(StreamSubagentProgress)), ShouldResemble, []string{"waiting"})

			Convey("When 子会话被答完恢复运行, Then 卡片回到运行中", func() {
				rig.svc.markSessionRunning(ctx, childSess, StreamName(ctlChildSessionID, 9901))

				So(eventually(func() bool { return readParent(rig.svc).overlays[0].Status == "running" }), ShouldBeTrue)
				So(readParent(rig.svc).overlays[0].Runs[0].Status, ShouldEqual, "running")
				So(progressStatuses(rig.subagentEvents(StreamSubagentProgress)), ShouldResemble, []string{"waiting", "running"})

				Convey("Then 之后的步骤照常镜像,进度不被状态帧清掉", func() {
					feedChild(child, agentruntime.ToolResult{ToolCallID: "c-1", Content: "package a"})
					So(eventually(func() bool { return len(readParent(rig.svc).nestedResults) == 1 }), ShouldBeTrue)
					So(readParent(rig.svc).overlays[0].Status, ShouldEqual, "running")
					So(readParent(rig.svc).overlays[0].ToolUses, ShouldEqual, 1)
				})
			})
		})
	})
}

func TestCtlSend_GivenAsyncCardWhoseParentTurnEnded_WhenChildWaitsForInput_ThenTheOriginalMessageIsUpdated(t *testing.T) {
	Convey("Given 异步卡已绑定、父轮先结束(卡片写回原消息)", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		childSess := childSession()
		So(watch.Bind(ctx, asyncBind()), ShouldBeTrue)
		rig.endTurn()
		So(store.load().Status, ShouldEqual, "running")

		Convey("When 子会话开始等用户输入, Then 写回的那张卡翻成等待中;恢复后回到运行中", func() {
			rig.svc.markSessionWaiting(ctx, childSess, StreamName(ctlChildSessionID, 9901))
			So(eventually(func() bool { return store.load().Status == "waiting" }), ShouldBeTrue)
			So(store.load().Runs[0].Status, ShouldEqual, "waiting")

			rig.svc.markSessionRunning(ctx, childSess, StreamName(ctlChildSessionID, 9901))
			So(eventually(func() bool { return store.load().Status == "running" }), ShouldBeTrue)
			So(store.load().Runs[0].Status, ShouldEqual, "running")

			Convey("Then 收尾照常落定", func() {
				watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM"})
				So(store.load().Status, ShouldEqual, "completed")
				So(store.load().FinalText, ShouldEqual, "LGTM")
			})
		})
	})
}

func TestCtlSend_GivenWaitCard_WhenChildWaitsForInput_ThenNoStatusFrameIsWritten(t *testing.T) {
	Convey("Given 本机父轮的 --wait 卡已绑定, When 子会话开始等用户输入, Then 卡片仍是运行中(spec 硬约束:--wait 行为不变)", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		childSess := childSession()
		So(watch.Bind(ctx, reviewBind()), ShouldBeTrue)

		rig.svc.markSessionWaiting(ctx, childSess, StreamName(ctlChildSessionID, 9901))
		rig.svc.markSessionRunning(ctx, childSess, StreamName(ctlChildSessionID, 9901))

		time.Sleep(20 * time.Millisecond)
		o := readParent(rig.svc).overlays[0]
		So(o.Kind, ShouldEqual, agentruntime.SubagentKindAgrctl)
		So(o.Status, ShouldEqual, "running")
		So(progressStatuses(rig.subagentEvents(StreamSubagentProgress)), ShouldBeEmpty)
	})
}

func TestCtlSend_GivenSettledAsyncCard_WhenChildWaitsForInput_ThenTheCardIsNotRevived(t *testing.T) {
	Convey("Given 异步卡已绑定、子轮收尾把卡片标成已完成", t, func() {
		rig := startApprovalTurn(t)
		ctx := context.Background()
		store := expectCardWrites(rig)
		rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		childSess := childSession()
		So(watch.Bind(ctx, asyncBind()), ShouldBeTrue)
		rig.endTurn()
		watch.Finish(ctx, CtlSendOutcome{Status: CtlSendCompleted, FinalText: "LGTM"})
		So(store.load().Status, ShouldEqual, "completed")

		Convey("When 子会话迟到的等待中 / 运行中到达, Then 卡片仍是已完成", func() {
			rig.svc.markSessionWaiting(ctx, childSess, StreamName(ctlChildSessionID, 9901))
			rig.svc.markSessionRunning(ctx, childSess, StreamName(ctlChildSessionID, 9901))
			time.Sleep(20 * time.Millisecond)
			So(store.load().Status, ShouldEqual, "completed")
			So(store.load().Runs[0].Status, ShouldEqual, "completed")
		})
	})
}

func TestCtlSend_GivenPendingAsyncBinding_WhenChildWaitsForInput_ThenWaitingIsAppliedAfterItBinds(t *testing.T) {
	Convey("Given 异步 send 早于它的 shell 调用到达(绑定待定)", t, func() {
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, asyncBind()), ShouldBeFalse)

		Convey("When 子会话先开始等用户输入、那条调用随后才登记, Then 绑定后卡片是等待中", func() {
			rig.svc.markSessionWaiting(ctx, childSession(), StreamName(ctlChildSessionID, 9901))
			rig.feed(bashCall("sh-async", asyncCommand, false), StreamToolUse)

			So(eventually(func() bool {
				v := readParent(rig.svc)
				return len(v.overlays) == 1 && v.overlays[0].Status == "waiting"
			}), ShouldBeTrue)
			So(readParent(rig.svc).overlays[0].Kind, ShouldEqual, agentruntime.SubagentKindAgrctlAsync)
			So(progressStatuses(rig.subagentEvents(StreamSubagentProgress)), ShouldResemble, []string{"waiting"})
		})
	})

	Convey("Given --wait 的 send 早于它的 shell 调用到达(绑定待定)", t, func() {
		rig := startApprovalTurn(t)
		awaitParentTurn(rig)
		ctx := context.Background()
		watch := rig.svc.WatchCtlSend(ctlChildSessionID)
		defer watch.Close()
		So(watch.Bind(ctx, reviewBind()), ShouldBeFalse)

		Convey("When 子会话等用户输入、那条调用随后登记, Then 绑定后卡片仍是运行中", func() {
			rig.svc.markSessionWaiting(ctx, childSession(), StreamName(ctlChildSessionID, 9901))
			rig.feed(bashCall("sh-1", reviewCommand, false), StreamToolUse)

			So(eventually(func() bool { return len(readParent(rig.svc).overlays) == 1 }), ShouldBeTrue)
			time.Sleep(20 * time.Millisecond)
			So(readParent(rig.svc).overlays[0].Status, ShouldEqual, "running")
			So(progressStatuses(rig.subagentEvents(StreamSubagentProgress)), ShouldBeEmpty)
		})
	})
}

// 已收尾的卡不收迟到的等待中 / 运行中(handlers 的 agrctlStatusAccepted):写回那一发即便
// 送达也不改状态,卡片状态不说谎。
func TestCtlSend_GivenSettledCardFrame_WhenChildStatusArrives_ThenTheStatusIsKept(t *testing.T) {
	Convey("Given 异步卡已经收尾", t, func() {
		card := blocks.SubagentStateBlock{
			ParentToolCallID: "sh-async",
			Origin:           agentruntime.SubagentOriginAgrctl,
			Kind:             agentruntime.SubagentKindAgrctlAsync,
			Status:           "completed",
		}

		Convey("When 子会话迟到的等待中 / 运行中帧到达, Then 状态仍是已完成", func() {
			for _, status := range []string{"waiting", "running"} {
				payload := applyCardFrame(&card, agentruntime.SubagentProgress{ToolCallID: "sh-async", Info: agentruntime.SubagentInfo{
					Origin: agentruntime.SubagentOriginAgrctl, Status: status,
				}})
				So(card.Status, ShouldEqual, "completed")
				if payload != nil {
					So(payload["info"].(agentruntime.SubagentInfo).Status, ShouldBeEmpty)
				}
			}
		})
	})
}
