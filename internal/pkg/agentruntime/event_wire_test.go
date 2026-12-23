package agentruntime

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
)

// TestEvent_RoundTrip 每个 sealed Event 至少 1 个 happy + 1 个边界 case,
// 走 json.Marshal -> UnmarshalEvent 检查值相等。ErrorEvent.Err 单独比 .Error() 字符串
// (errors.New 不能 == )。
func TestEvent_RoundTrip(t *testing.T) {
	cases := []struct {
		name string
		in   Event
	}{
		// TextDelta
		{"text_delta", TextDelta{Text: "hello"}},
		{"text_delta_empty", TextDelta{}},

		// ThinkingDelta
		{"thinking_delta", ThinkingDelta{Text: "let me think"}},
		{"thinking_delta_empty", ThinkingDelta{}},

		// OutputActivity — 无字段的纯计时信号,wire 上只剩 kind
		{"output_activity", OutputActivity{}},

		// ToolCall — 含 / 不含 canonical
		{"tool_call_no_canonical", ToolCall{
			ID: "tu_1", Name: "Bash",
			Input: json.RawMessage(`{"cmd":"ls"}`),
		}},
		{"tool_call_with_file_write", ToolCall{
			ID: "tu_2", Name: "Write",
			Input:     json.RawMessage(`{"file_path":"/a","content":"x"}`),
			Canonical: canonical.FileWrite{Path: "/a", Content: "x", Lines: 1, Bytes: 1},
		}},
		{"tool_call_parent_subagent", ToolCall{
			ID: "tu_3", Name: "Read",
			ParentToolCallID: "tu_parent", SubagentRunID: "run-0",
		}},
		// Cwd:执行侧记下的「AI 当时所在目录」随工具调用往返
		{"tool_call_with_cwd", ToolCall{
			ID: "tu_4", Name: "Bash", Cwd: "/repo/.claude/worktrees/feat",
		}},

		// ToolResult
		{"tool_result_success", ToolResult{
			ToolCallID: "tu_1", Content: "ok",
		}},
		{"tool_result_error", ToolResult{
			ToolCallID: "tu_1", Content: "oops", IsError: true,
			ParentToolCallID: "tu_parent", SubagentRunID: "run-0",
			Meta: json.RawMessage(`{"exitCode":1}`),
		}},
		{"tool_result_with_cwd", ToolResult{
			ToolCallID: "tu_4", Content: "ok", Cwd: "/repo/.claude/worktrees/feat",
		}},

		// SteerConsumed
		{"steer_consumed", SteerConsumed{Steers: []ConsumedSteer{
			{QueuedID: "q1", Text: "hey", SourcePeer: "sha256:peer-a", SourceName: "iPhone"},
			{QueuedID: "q2", Text: "more"},
		}}},
		{"steer_consumed_empty", SteerConsumed{}},

		// UserAskRequest
		{"user_ask_request", UserAskRequest{
			RequestID: "r1", ToolCallID: "tu_a", ParentToolCallID: "tu_parent",
			Questions: []AskQuestion{{
				Question: "Pick one", MultiSelect: false,
				Options: []AskOption{{Label: "A", Description: "first"}, {Label: "B"}},
			}},
		}},
		// 后端逐题关掉「其他」、秘密问题 —— 两个开关都得过 JSON 边界。
		{"user_ask_request_disallow_other_secret", UserAskRequest{
			RequestID: "r3",
			Questions: []AskQuestion{
				{ID: "q1", Question: "Pick", DisallowOther: true, Options: []AskOption{{Label: "A"}}},
				{ID: "q2", Question: "Token?", IsSecret: true, IsOther: true},
			},
		}},

		// UserAskResolved
		{"user_ask_resolved_answered", UserAskResolved{
			RequestID: "r1", ParentToolCallID: "tu_parent",
			Answers: []AskAnswer{{QuestionIndex: 0, Labels: []string{"A"}}},
		}},
		{"user_ask_resolved_skipped", UserAskResolved{RequestID: "r2", Skipped: true}},

		// ToolPermissionRequest
		{"tool_permission_request", ToolPermissionRequest{
			RequestID: "p1", ToolCallID: "tu_x", ToolName: "Bash",
			Input: json.RawMessage(`{"cmd":"rm"}`),
		}},

		// ToolPermissionResolved
		{"tool_permission_resolved_allow", ToolPermissionResolved{
			RequestID: "p1", Allowed: true, AlwaysAllow: true,
		}},
		{"tool_permission_resolved_expired", ToolPermissionResolved{RequestID: "perm_1", Expired: true}},
		{"user_ask_resolved_expired", UserAskResolved{RequestID: "ask_1", Expired: true}},
		{"tool_permission_resolved_deny", ToolPermissionResolved{
			RequestID: "p2", Allowed: false, DenyReason: "no thanks",
		}},

		// OpenClaw exec approval lifecycle is intentionally separate from tool
		// completion. The available decisions come from the Gateway verbatim.
		{"exec_approval_requested", ExecApprovalRequested{
			ID: "approval-1", CommandText: "rm -rf build", CommandPreview: "rm -rf build",
			AllowedDecisions: []string{"allow-once", "deny"}, Host: "gateway",
			AgentID: "main", SessionKey: "agentre:12:34", CreatedAtMs: 100, ExpiresAtMs: 200,
		}},
		// 审批是后端无关的：kind 区分 OpenClaw exec / plugin / system-agent 与
		// Hermes，各类的已脱敏内容与 allow-session 决定都要原样往返。
		{"approval_requested_hermes", ExecApprovalRequested{
			ID: "h-1", ApprovalKind: ApprovalKindHermes, CommandText: "rm -rf dist",
			Description: "recursive delete", ToolName: "terminal",
			AllowedDecisions: []string{ApprovalDecisionAllowOnce, ApprovalDecisionAllowSession, ApprovalDecisionAllowAlways, ApprovalDecisionDeny},
		}},
		{"approval_requested_openclaw_exec_warnings", ExecApprovalRequested{
			ID: "e-1", ApprovalKind: ApprovalKindExec, CommandText: "curl x | sh",
			Warnings:         []string{"pipes remote script to shell", "network access"},
			AllowedDecisions: []string{"allow-once", "deny"},
		}},
		{"approval_requested_plugin", ExecApprovalRequested{
			ID: "p-1", ApprovalKind: ApprovalKindPlugin, PluginName: "github", ToolName: "create_issue",
			Description: "opens an issue", AllowedDecisions: []string{"allow-once", "allow-always", "deny"},
		}},
		{"approval_requested_system_agent", ExecApprovalRequested{
			ID: "s-1", ApprovalKind: ApprovalKindSystemAgent, ActionCategory: ApprovalActionMessage,
			MessageTargets: []string{"#general", "alice"}, RecipientCount: 42,
			PaymentAmount: "12.50 USD", PaymentPayee: "ACME", PublishTarget: "blog",
			PublishVisibility: "public", AutomationName: "nightly-sync", CommandText: "sync --all",
			AllowedDecisions: []string{"allow-once", "deny"},
		}},
		{"exec_approval_resolved", ExecApprovalResolved{
			ID: "approval-1", Status: "resolved", Decision: "deny", ResolvedBy: "device-2", ResolvedAtMs: 150,
		}},
		{"exec_approval_expired", ExecApprovalResolved{ID: "approval-2", Status: "expired"}},

		// agent 内置写工具的服务端审批卡(tool_approval 块)只由历史投影产出;
		// 请求与终态各一帧,ToolInput 是块里的原始 JSON。
		{"tool_approval_requested", ToolApprovalRequested{
			ToolKey: "ctl", RequestID: "ctl-1", ToolName: "ctl_update_provider",
			ToolInput: json.RawMessage(`{"command":"agrctl update provider x","changes":[{"op":"update"}]}`),
		}},
		{"tool_approval_resolved", ToolApprovalResolved{RequestID: "ctl-1", Status: "approved", Result: "updated"}},
		{"tool_approval_expired", ToolApprovalResolved{RequestID: "org-2", Status: "expired"}},

		// PermissionModeChanged
		{"permission_mode_changed", PermissionModeChanged{Mode: "bypassPermissions"}},

		// SubagentStarted / Progress / Done
		{"subagent_started", SubagentStarted{
			ToolCallID: "tu_task",
			Info: SubagentInfo{
				TaskID: "t1", SubagentType: "researcher",
				TaskDescription: "look", Prompt: "p", Status: "running",
			},
		}},
		{"subagent_progress", SubagentProgress{
			ToolCallID: "tu_task",
			Info: SubagentInfo{
				TaskID: "t1", LastToolName: "Read", ToolUses: 3, Status: "running",
				Mode: "single",
				Runs: []SubagentRun{{
					ID: "run-0", Index: 0, Profile: "read-only", Task: "inspect",
					RequestedModel: "requested", Model: "observed", Status: "running",
					LastToolName: "Read", ToolUses: 3,
				}},
			},
		}},
		{"subagent_done", SubagentDone{
			ToolCallID: "tu_task",
			Info: SubagentInfo{
				TaskID: "t1", ToolUses: 8, TotalTokens: 4000, DurationMs: 5000,
				Status: "completed",
			},
		}},
		{"subagent_model", SubagentModel{ToolCallID: "tu_task", Model: "claude-haiku-4-5-20251001"}},
		{"subagent_model_empty", SubagentModel{}},

		// Retry
		{"retry", Retry{
			Message: "rate limited", Details: "wait 5s",
			Attempt: 2, Max: 5,
		}},

		// UsageUpdate
		{"usage_update_full", UsageUpdate{
			Usage: &provider.Usage{
				PromptTokens: 100, CompletionTokens: 50, ReasoningTokens: 25,
				CachedTokens: 10, CacheCreationTokens: 5, TotalTokens: 190,
			},
			TotalInputTokens: 115,
			ContextWindow:    258000,
		}},
		{"usage_update_nil_usage", UsageUpdate{TotalInputTokens: 0}},

		// ContextWindowUpdated
		{"context_window_updated", ContextWindowUpdated{Tokens: 200000}},
		{"context_window_zero", ContextWindowUpdated{}},
		{"context_window_none_of_its_own", ContextWindowUpdated{Model: "claude-opus-5-6"}},

		// CompactBoundary
		{"compact_boundary_manual", CompactBoundary{
			PreTokens: 30117, PostTokens: 2697, Trigger: "manual", DurationMs: 20696,
		}},
		{"compact_boundary_auto_pre_only", CompactBoundary{PreTokens: 12345, Trigger: "auto"}},
		{"compact_boundary_empty", CompactBoundary{}},

		// RuntimeStatus
		{"runtime_status_compacting", RuntimeStatus{Status: "compacting"}},
		{"runtime_status_requesting", RuntimeStatus{Status: "requesting"}},

		// PlanUpdated
		{"plan_updated_steps", PlanUpdated{Plan: canonical.PlanUpdate{
			Steps: []canonical.PlanStep{
				{ID: "s1", Step: "fetch", Status: canonical.StepCompleted},
				{ID: "s2", Step: "render", Status: canonical.StepInProgress},
			},
		}}},
		{"plan_updated_text", PlanUpdated{Plan: canonical.PlanUpdate{
			Text: "## Plan\n- a\n- b",
			Actions: []canonical.PlanAction{
				{ID: "plan.execute", Kind: canonical.PlanActionApprove},
			},
		}}},
		{"plan_updated_empty", PlanUpdated{}},

		// Done
		{"done", Done{}},

		// ErrorEvent
		{"error_with_msg", ErrorEvent{Err: errors.New("boom")}},
		{"error_nil_err", ErrorEvent{}},

		// UnsupportedRequestNotice
		{"unsupported_request_notice_sudo", UnsupportedRequestNotice{Purpose: UnsupportedRequestSudoPassword}},
		{"unsupported_request_notice_empty", UnsupportedRequestNotice{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.in)
			require.NoError(t, err, "marshal")

			// Wire shape sanity: kind present at top level.
			var head struct {
				Kind EventKind `json:"kind"`
			}
			require.NoError(t, json.Unmarshal(b, &head))
			assert.NotEmpty(t, head.Kind, "wire output must carry kind")

			out, err := UnmarshalEvent(b)
			require.NoError(t, err, "unmarshal: %s", string(b))

			// ErrorEvent.Err is errors.New(...) which is not == reflexively;
			// compare by .Error() string.
			if eIn, ok := tc.in.(ErrorEvent); ok {
				eOut, ok2 := out.(ErrorEvent)
				require.True(t, ok2, "type")
				if eIn.Err == nil {
					assert.Nil(t, eOut.Err)
				} else {
					require.NotNil(t, eOut.Err)
					assert.Equal(t, eIn.Err.Error(), eOut.Err.Error())
				}
				return
			}
			assert.Equal(t, tc.in, out)
		})
	}
}

// TestEvent_WireKindMatchesType pins the discriminator: each concrete type
// must marshal to a kind string equal to the EventKind constant the runtime
// pipeline already uses. Catches accidental typo / drift between MarshalJSON
// and the switch in UnmarshalEvent.
func TestUsageUpdate_ContextWindowWireRoundTrip(t *testing.T) {
	raw := []byte(`{"kind":"usage","usage":{"promptTokens":10},"totalInputTokens":10,"contextWindow":258000}`)

	ev, err := UnmarshalEvent(raw)
	require.NoError(t, err)
	encoded, err := json.Marshal(ev)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(encoded, &got))
	assert.Equal(t, float64(258000), got["contextWindow"])
}

func TestEvent_WireKindMatchesType(t *testing.T) {
	pairs := []struct {
		kind EventKind
		ev   Event
	}{
		{EventTextDelta, TextDelta{}},
		{EventThinkingDelta, ThinkingDelta{}},
		{EventOutputActivity, OutputActivity{}},
		{EventToolUseStart, ToolCall{}},
		{EventToolResult, ToolResult{}},
		{EventSteerConsumed, SteerConsumed{}},
		{EventAskUserQuestion, UserAskRequest{}},
		{EventAskUserQuestionAnswered, UserAskResolved{}},
		{EventToolPermissionRequest, ToolPermissionRequest{}},
		{EventToolPermissionResolved, ToolPermissionResolved{}},
		{EventExecApprovalRequested, ExecApprovalRequested{}},
		{EventExecApprovalResolved, ExecApprovalResolved{}},
		{EventToolApprovalRequested, ToolApprovalRequested{}},
		{EventToolApprovalResolved, ToolApprovalResolved{}},
		{EventPluginPage, PluginPage{}},
		{EventPluginNotice, PluginNotice{}},
		{EventPermissionModeChanged, PermissionModeChanged{}},
		{EventSubagentStarted, SubagentStarted{}},
		{EventSubagentProgress, SubagentProgress{}},
		{EventSubagentDone, SubagentDone{}},
		{EventSubagentModel, SubagentModel{}},
		{EventRetry, Retry{}},
		{EventUsage, UsageUpdate{}},
		{EventUsageRecorded, UsageRecorded{}},
		{EventContextWindowUpdated, ContextWindowUpdated{}},
		{EventCompactBoundary, CompactBoundary{}},
		{EventRuntimeStatus, RuntimeStatus{}},
		{EventPlanUpdated, PlanUpdated{}},
		{EventDone, Done{}},
		{EventError, ErrorEvent{}},
		{EventUnsupportedRequestNotice, UnsupportedRequestNotice{}},
	}
	for _, p := range pairs {
		t.Run(string(p.kind), func(t *testing.T) {
			b, err := json.Marshal(p.ev)
			require.NoError(t, err)
			var head struct {
				Kind EventKind `json:"kind"`
			}
			require.NoError(t, json.Unmarshal(b, &head))
			assert.Equal(t, p.kind, head.Kind)
		})
	}
}

// TestUnmarshalEvent_AllKindsCovered guards the symmetry: every EventKind
// emitted by a MarshalJSON above must decode back successfully via
// UnmarshalEvent. Adding a 20th Event type and forgetting to wire it into
// UnmarshalEvent fails here.
func TestUnmarshalEvent_AllKindsCovered(t *testing.T) {
	specimens := []Event{
		TextDelta{}, ThinkingDelta{}, OutputActivity{}, ToolCall{}, ToolResult{}, SteerConsumed{},
		UserAskRequest{}, UserAskResolved{},
		ToolPermissionRequest{}, ToolPermissionResolved{},
		ExecApprovalRequested{}, ExecApprovalResolved{},
		ToolApprovalRequested{}, ToolApprovalResolved{},
		PluginPage{}, PluginNotice{},
		PermissionModeChanged{},
		SubagentStarted{}, SubagentProgress{}, SubagentDone{}, SubagentModel{},
		Retry{}, UsageUpdate{}, UsageRecorded{}, ContextWindowUpdated{}, CompactBoundary{}, RuntimeStatus{}, PlanUpdated{},
		Done{}, ErrorEvent{}, UserMessageEvent{}, UnsupportedRequestNotice{}, ModelFallback{},
	}
	for _, sp := range specimens {
		b, err := json.Marshal(sp)
		require.NoError(t, err)
		_, err = UnmarshalEvent(b)
		require.NoError(t, err, "type %T failed UnmarshalEvent round-trip: %s", sp, string(b))
	}
}

func TestUserMessageEvent_RoundTrip(t *testing.T) {
	// R18:「开新一轮」发起方标记。Text 是发起方的用户文本,SourceDevice / SourceDeviceName
	// 是发起方设备身份(R19 名字缺失时空,前端回退指纹)。
	cases := []struct {
		name string
		in   Event
	}{
		{"带名字", UserMessageEvent{Text: "跑一下测试", SourceDevice: "sha256:web-device", SourceDeviceName: "Chrome · macOS"}},
		{"名字缺失", UserMessageEvent{Text: "继续", SourceDevice: "sha256:web-device"}},
		{"空文本", UserMessageEvent{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := json.Marshal(c.in)
			require.NoError(t, err)
			assert.Contains(t, string(b), `"kind":"user_message"`)
			got, err := UnmarshalEvent(b)
			require.NoError(t, err)
			assert.Equal(t, c.in, got)
		})
	}
}

// TestImageBlockEvent_RoundTrip 钉住一条用户消息里的图片附件过 wire 的往返。
//
// 它此前根本没有自己的事件:宿主投影一条 role=user 的 image 块时,
// projection.go 的 EventForStoredBlock 认不出来,于是走 R8 兜底发成
// UnrecognizedBlock —— 消费方那一侧只画得出一段 base64 文本。
//
// 形状照 cago 的 blocks.ImageBlock(MediaType + BlobSource 的两格,互斥):
// 字节来源要么内联、要么一个 URL。两格都空是**合法的坏数据**(画不出图),
// 往返同样不能把它变成别的东西 —— 消费方据此才说得出「这里有一张取不到的图」。
func TestImageBlockEvent_RoundTrip(t *testing.T) {
	cases := []struct {
		name string
		in   Event
	}{
		{"内联字节", ImageBlockEvent{MediaType: "image/png", Inline: []byte{0x01, 0x02, 0x03}}},
		{"URL 来源", ImageBlockEvent{MediaType: "image/webp", URL: "https://example.test/a.webp"}},
		{"两格都空", ImageBlockEvent{MediaType: "image/jpeg"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := json.Marshal(c.in)
			require.NoError(t, err)
			assert.Contains(t, string(b), `"kind":"image"`)
			got, err := UnmarshalEvent(b)
			require.NoError(t, err)
			assert.Equal(t, c.in, got)
		})
	}
}

func TestSubagentStarted_KindRoundTrip(t *testing.T) {
	ev := SubagentStarted{ToolCallID: "tu1", Info: SubagentInfo{Kind: "local_bash"}}
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	got, err := UnmarshalEvent(b)
	require.NoError(t, err)
	assert.Equal(t, "local_bash", got.(SubagentStarted).Info.Kind)
}

func TestSubagentRuntimeContractsUseLowerCamelWireFields(t *testing.T) {
	ev := SubagentProgress{ToolCallID: "outer", Info: SubagentInfo{
		Mode: "parallel",
		Runs: []SubagentRun{
			{ID: "run-0", Index: 0, Agent: "a", Task: "inspect", Model: "model-a", Status: "completed"},
			{ID: "run-1", Index: 1, Agent: "b", Task: "test", Status: "failed", ErrorMessage: "boom"},
		},
	}}
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"kind":"subagent_progress",
		"toolCallId":"outer",
		"info":{"mode":"parallel","runs":[
			{"id":"run-0","index":0,"agent":"a","task":"inspect","model":"model-a","status":"completed"},
			{"id":"run-1","index":1,"agent":"b","task":"test","status":"failed","errorMessage":"boom"}
		]}
	}`, string(b))
	decoded, err := UnmarshalEvent(b)
	require.NoError(t, err)
	assert.Equal(t, ev, decoded)

	for _, event := range []Event{
		ToolCall{ID: "child-call", ParentToolCallID: "outer", SubagentRunID: "run-0"},
		ToolResult{ToolCallID: "child-call", ParentToolCallID: "outer", SubagentRunID: "run-0", Content: "ok"},
	} {
		wire, marshalErr := json.Marshal(event)
		require.NoError(t, marshalErr)
		assert.Contains(t, string(wire), `"subagentRunId":"run-0"`)
		roundTrip, unmarshalErr := UnmarshalEvent(wire)
		require.NoError(t, unmarshalErr)
		assert.Equal(t, event, roundTrip)
	}
}

// TestSubagentModel_KindRoundTrip 独立事件类型透传（不复用 SubagentProgress，见
// spec 实现决策 3）：wire 上只有 toolCallId + model 两个字段，不携带
// toolUses/totalTokens/status，保证反序列化端不会误以为这是一次完整的进度更新。
func TestSubagentModel_KindRoundTrip(t *testing.T) {
	ev := SubagentModel{ToolCallID: "tu1", Model: "claude-haiku-4-5-20251001"}
	b, err := json.Marshal(ev)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(b, &raw))
	assert.NotContains(t, raw, "toolUses")
	assert.NotContains(t, raw, "totalTokens")
	assert.NotContains(t, raw, "status")

	got, err := UnmarshalEvent(b)
	require.NoError(t, err)
	assert.Equal(t, ev, got.(SubagentModel))
}

func TestUnmarshalEvent_ErrorPaths(t *testing.T) {
	t.Run("empty bytes", func(t *testing.T) {
		_, err := UnmarshalEvent(nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty data")
	})
	t.Run("missing kind", func(t *testing.T) {
		_, err := UnmarshalEvent([]byte(`{"text":"x"}`))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing kind")
	})
	t.Run("unknown kind", func(t *testing.T) {
		_, err := UnmarshalEvent([]byte(`{"kind":"flying_squirrel"}`))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown kind")
	})
	t.Run("malformed json", func(t *testing.T) {
		_, err := UnmarshalEvent([]byte(`{not json`))
		require.Error(t, err)
	})
	t.Run("tool_call with bad canonical", func(t *testing.T) {
		_, err := UnmarshalEvent([]byte(`{"kind":"tool_use_start","id":"x","canonical":{"kind":"unknown.thing"}}`))
		require.Error(t, err)
	})
}

// TestEvent_InterfaceFieldDispatch verifies that json.Marshal on an
// `interface Event` field dispatches to the concrete type's MarshalJSON.
// This is the property that lets daemon's notifyEvents do
// `json.Marshal(wire.EventFrame{Event: ev})` without writing a switch.
func TestEvent_InterfaceFieldDispatch(t *testing.T) {
	type envelope struct {
		Event Event `json:"event"`
	}
	in := envelope{Event: TextDelta{Text: "hi"}}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"kind":"text_delta"`)
	assert.Contains(t, string(b), `"text":"hi"`)
}

// Given 带「AI 当时所在目录」的工具调用 / 结果;When 编成 JSON 事件;Then 目录以
// lowerCamel 的 cwd 键出现,且解回原值。没有目录的事件不写这个键(旧消费方看到的
// 形态不变)。
func TestToolEvents_CwdUsesLowerCamelWireFieldAndIsOmittedWhenEmpty(t *testing.T) {
	for _, event := range []Event{
		ToolCall{ID: "c1", Name: "Bash", Cwd: "/repo/wt"},
		ToolResult{ToolCallID: "c1", Content: "ok", Cwd: "/repo/wt"},
	} {
		wire, err := json.Marshal(event)
		require.NoError(t, err)
		assert.Contains(t, string(wire), `"cwd":"/repo/wt"`)
		roundTrip, err := UnmarshalEvent(wire)
		require.NoError(t, err)
		assert.Equal(t, event, roundTrip)
	}
	for _, event := range []Event{ToolCall{ID: "c1"}, ToolResult{ToolCallID: "c1"}} {
		wire, err := json.Marshal(event)
		require.NoError(t, err)
		assert.NotContains(t, string(wire), `"cwd"`)
	}
}

// Given 一条模型降级, When 它跨进程送给对端,
// Then 走的是对端早已认得的落库 notice 原件(不占新的判别值,旧版对端照样解得开),
// 新版对端解回同一个事件;别的 notice 仍原样保留。
func TestModelFallback_TravelsAsStoredNotice(t *testing.T) {
	in := ModelFallback{From: "claude-opus-5-6", To: "claude-opus-4-8", Reason: "cyber"}
	encoded, err := json.Marshal(in)
	require.NoError(t, err)

	var raw struct {
		Kind      EventKind `json:"kind"`
		BlockType string    `json:"blockType"`
		Data      struct {
			Level string `json:"level"`
			Text  string `json:"text"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(encoded, &raw))
	assert.Equal(t, EventUnrecognizedBlock, raw.Kind)
	assert.Equal(t, "notice", raw.BlockType)
	assert.Equal(t, "warning", raw.Data.Level)
	assert.JSONEq(t, `{"kind":"model_fallback","cliModel":"claude-opus-5-6","actualModel":"claude-opus-4-8","fallbackReason":"cyber"}`, raw.Data.Text)

	out, err := UnmarshalEvent(encoded)
	require.NoError(t, err)
	assert.Equal(t, in, out)

	other := UnrecognizedBlock{BlockType: "notice", Data: json.RawMessage(`{"level":"info","text":"{\"kind\":\"cli_model\"}"}`)}
	assert.Equal(t, other, EventFromStoredNotice(other))
}
