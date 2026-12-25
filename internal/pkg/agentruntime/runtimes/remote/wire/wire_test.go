package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func TestToFromRPCError_RoundTrip(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
	}{
		{"no active turn", agentruntime.ErrNoActiveTurn, ErrCodeNoActiveTurn},
		{"steer not found", agentruntime.ErrSteerNotFound, ErrCodeSteerNotFound},
		{"unsupported", agentruntime.ErrUnsupported, ErrCodeUnsupported},
		{"aborted", agentruntime.ErrAborted, ErrCodeAborted},
		{"session not found", agentruntime.ErrSessionNotFound, ErrCodeSessionNotFound},
		{"session running", ErrSessionRunning, ErrCodeSessionRunning},
		{"engine profile unavailable", ErrEngineProfileUnavailable, ErrCodeEngineProfileUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := ToRPCError(tc.err)
			require.NotNil(t, out, "sentinel must map to a code")
			assert.EqualValues(t, tc.code, out.Code)
			// Wire bytes round-trip preserves code.
			b, err := json.Marshal(out)
			require.NoError(t, err)
			var back rpcerror.Error
			require.NoError(t, json.Unmarshal(b, &back))
			rehydrated := FromRPCError(&back)
			assert.ErrorIs(t, rehydrated, tc.err)
		})
	}
}

func TestToRPCError_NonSentinel(t *testing.T) {
	// 非 sentinel 错误返 nil,让 daemon 自己用 rpc.ErrInternal 包。
	assert.Nil(t, ToRPCError(errors.New("random")))
	assert.Nil(t, ToRPCError(nil))
}

func TestFromRPCError_Passthrough(t *testing.T) {
	// 未知 code 原样返。
	in := &rpcerror.Error{Code: -99999, Message: "weird"}
	out := FromRPCError(in)
	assert.Equal(t, "weird", out.Error())
	// 完全非 rpcerror.Error 也原样返。
	in2 := errors.New("plain error")
	out2 := FromRPCError(in2)
	assert.Same(t, in2, out2)
}

// TestErrCodes_Stable pins error code values — wire protocol contract.
// Bumping these means every released agentred + agentre must upgrade in lock-step.
func TestErrCodes_Stable(t *testing.T) {
	assert.Equal(t, -32010, ErrCodeNoActiveTurn)
	assert.Equal(t, -32011, ErrCodeSteerNotFound)
	assert.Equal(t, -32012, ErrCodeUnsupported)
	assert.Equal(t, -32013, ErrCodeAborted)
	assert.Equal(t, -32014, ErrCodeSessionNotFound)
	assert.Equal(t, -32015, ErrCodePeerExecutionUnavailable)
	assert.Equal(t, -32018, ErrCodeOutcomeUnknown)
	assert.Equal(t, -32050, ErrCodeProjectNotSynced)
	assert.Equal(t, -32051, ErrCodeProjectInvalidPath)
	assert.Equal(t, -32052, ErrCodeProjectPathNotFound)
}

// TestMethodNames_Stable pins RPC method names — wire protocol contract.
func TestMethodNames_Stable(t *testing.T) {
	for k, v := range map[string]string{
		MethodCapabilities:          "runtime.capabilities",
		MethodRun:                   "runtime.run",
		MethodSteer:                 "runtime.steer",
		MethodCancelSteer:           "runtime.cancelSteer",
		MethodAbort:                 "runtime.abort",
		MethodSetPermissionMode:     "runtime.setPermissionMode",
		MethodSubmitAnswer:          "runtime.submitAnswer",
		MethodSubmitToolPermission:  "runtime.submitToolPermission",
		MethodGetGoal:               "runtime.goal.get",
		MethodSetGoal:               "runtime.goal.set",
		MethodClearGoal:             "runtime.goal.clear",
		NotifyEvent:                 "runtime.event",
		NotifyRunResultDone:         "runtime.runResultDone",
		NotifyAutonomousTurnStarted: "runtime.autonomousTurn.started",
		NotifyAutonomousTurnEvent:   "runtime.autonomousTurn.event",
		NotifyAutonomousTurnDone:    "runtime.autonomousTurn.done",
		MethodSessionDelete:         "runtime.session.delete",
	} {
		assert.Equal(t, v, k)
	}
}

func TestAutonomousTurnStartedFrame_RoundTrip(t *testing.T) {
	in := AutonomousTurnStartedFrame{ConversationID: convID(77), Trigger: "background_task"}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	var out AutonomousTurnStartedFrame
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, in, out)
}

func TestEventFrame_RoundTrip(t *testing.T) {
	// 帧装的是密封事件本身,JSON 只是它的线上形态:marshal → unmarshal 之后
	// 必须原样还是那个 sealed 值,调用方不再自己 UnmarshalEvent。
	ev := agentruntime.TextDelta{Text: "hi"}

	b, err := json.Marshal(EventFrame{ConversationID: convID(42), Event: ev})
	require.NoError(t, err)
	// 线上形态与「事件自己 marshal 出来的那段」逐字节一致。
	eventJSON, err := json.Marshal(ev)
	require.NoError(t, err)
	assert.JSONEq(t, `{"conversationId":"`+convID(42)+`","event":`+string(eventJSON)+`}`, string(b))

	var decoded EventFrame
	require.NoError(t, json.Unmarshal(b, &decoded))
	assert.Equal(t, convID(42), decoded.ConversationID)
	assert.Equal(t, ev, decoded.Event)
}

// Given 帧分两级(spec 决策 4),预览帧不带 seq、持久帧带 seq;
// When  两级帧各自走一遍 JSON 往返;
// Then  preview 这一格原样往返,而且它是**显式**的一格:持久帧上它不落键,
//
//	消费方因此不必从 seq 是不是 0 去猜这条帧属于哪一级。
func TestEventFrame_PreviewIsAnExplicitLevelDiscriminator(t *testing.T) {
	ev := agentruntime.TextDelta{Text: "逐字"}

	previewJSON, err := json.Marshal(EventFrame{ConversationID: convID(42), Event: ev, Preview: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"conversationId":"`+convID(42)+`","event":{"kind":"text_delta","text":"逐字"},"preview":true}`,
		string(previewJSON))

	var preview EventFrame
	require.NoError(t, json.Unmarshal(previewJSON, &preview))
	assert.True(t, preview.Preview, "预览帧解回来仍是预览帧")
	assert.Zero(t, preview.Seq, "预览帧不带编号")

	durableJSON, err := json.Marshal(EventFrame{ConversationID: convID(42), Event: ev, Seq: 6})
	require.NoError(t, err)
	assert.NotContains(t, string(durableJSON), "preview", "持久帧不该落 preview 这一格")

	var durable EventFrame
	require.NoError(t, json.Unmarshal(durableJSON, &durable))
	assert.False(t, durable.Preview)
	assert.Equal(t, int64(6), durable.Seq)
}

// Given EventFrame 上那组不驱动序列化的 json tag,When 与它自己的 MarshalJSON
// 实际落出来的键比对,Then 两者必须一致。
//
// 为什么单独守:tag 是 TS 编解码生成器唯一读得到的东西,自定义 marshaler 它看不见。
// 两处分家的后果是生成出来的 decodeEventFrame 去找一批根本不存在的键 —— Go 侧
// 编译、测试全绿,浏览器侧整条事件流解码失败。
func TestEventFrameWireTagsMatchMarshaler(t *testing.T) {
	tagged := make([]string, 0, 3)
	typ := reflect.TypeOf(EventFrame{})
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		require.NotEmpty(t, name, "EventFrame.%s 缺 json tag,生成器会读到 Go 字段名", typ.Field(i).Name)
		tagged = append(tagged, name)
	}

	// seq 与 preview 都带 omitempty,只有非零才落键 —— 所以这里要填满。
	b, err := json.Marshal(EventFrame{ConversationID: convID(1), Event: agentruntime.Done{}, Seq: 2, Preview: true})
	require.NoError(t, err)
	var marshaled map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &marshaled))

	emitted := make([]string, 0, len(marshaled))
	for key := range marshaled {
		emitted = append(emitted, key)
	}
	sort.Strings(tagged)
	sort.Strings(emitted)
	require.Equal(t, tagged, emitted)
}

// Given DurableNotification 上那组不驱动序列化的 json tag,When 与它自己的
// MarshalJSON 实际落出来的键比对,Then 两者必须一致 —— 理由与 EventFrame 那条
// 相同:tag 是 TS 生成器唯一读得到的东西。
func TestDurableNotificationWireTagsMatchMarshaler(t *testing.T) {
	tagged := make([]string, 0, 3)
	typ := reflect.TypeOf(DurableNotification{})
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		require.NotEmpty(t, name, "DurableNotification.%s 缺 json tag", typ.Field(i).Name)
		tagged = append(tagged, name)
	}

	b, err := json.Marshal(DurableNotification{
		Seq: 1, Method: NotifyEvent, Params: &EventFrame{ConversationID: convID(2), Event: agentruntime.Done{}},
	})
	require.NoError(t, err)
	var marshaled map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &marshaled))

	emitted := make([]string, 0, len(marshaled))
	for key := range marshaled {
		emitted = append(emitted, key)
	}
	sort.Strings(tagged)
	sort.Strings(emitted)
	require.Equal(t, tagged, emitted)
}

// Given 一行补齐日志,When 走完 marshal → unmarshal,Then Params 回来仍是那个帧
// 本身 —— 线上形态不变(黄金样本守),但进程内不再是一段待解析的字节。
func TestDurableNotification_RoundTripsTypedParams(t *testing.T) {
	in := DurableNotification{
		Seq: 11, Method: NotifyEvent,
		Params: &EventFrame{ConversationID: convID(42), Event: agentruntime.TextDelta{Text: "你好"}},
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)

	var out DurableNotification
	require.NoError(t, json.Unmarshal(b, &out))
	require.Equal(t, in, out)
}

// Given 一条本客户端还不认识的 method,When 解码,Then 得到 nil 帧而不是错误 ——
// 整段补齐不该因为一条新通知而失败,那会把它后面每一条已知通知也一起丢掉。
func TestDurableNotification_UnknownMethodDecodesToNilFrame(t *testing.T) {
	var out DurableNotification
	require.NoError(t, json.Unmarshal(
		[]byte(`{"seq":1,"method":"runtime.somethingNew","params":{"a":1}}`), &out))
	require.Nil(t, out.Params)
}

// Given 一段解不出的事件载荷,When 解码 EventFrame,Then 整帧解码失败而不是
// 留下一个装着半截数据的帧 —— 帧一旦声称自己装的是密封事件,就不能悄悄装 nil。
func TestEventFrame_RejectsUndecodableEvent(t *testing.T) {
	var decoded EventFrame
	err := json.Unmarshal([]byte(`{"conversationId":"`+convID(42)+`","event":{"kind":"no_such_kind"}}`), &decoded)
	require.ErrorContains(t, err, "unknown kind")
}

func TestRunResultDoneFrame_RoundTrip(t *testing.T) {
	in := RunResultDoneFrame{
		ConversationID:    convID(99),
		ProviderSessionID: "sess-1",
		Usage: &UsageWire{
			PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150,
		},
		UserAnchor:    "u-1",
		Model:         "claude-sonnet-4-6",
		ContextWindow: 200000,
		StopErrMsg:    "aborted by user",
		StopErrCode:   ErrCodeAborted,
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	var out RunResultDoneFrame
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, in, out)
}

// TestRunParams_RawBackendOpaque verifies Backend is passed as raw bytes,
// keeping wire schema decoupled from engine_profile_entity layout.
func TestRunParams_RawBackendOpaque(t *testing.T) {
	in := RunParams{
		Backend:        json.RawMessage(`{"ID":1,"Type":"claudecode","Name":"x"}`),
		AgentID:        7,
		ConversationID: convID(42),
		UserText:       "hello",
		Compact:        true,
		PermissionMode: "acceptEdits",
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	var out RunParams
	require.NoError(t, json.Unmarshal(b, &out))
	// JSONEq because key ordering inside Backend may differ.
	assert.JSONEq(t, string(in.Backend), string(out.Backend))
	assert.Equal(t, in.AgentID, out.AgentID)
	assert.Equal(t, in.ConversationID, out.ConversationID)
	assert.Equal(t, in.UserText, out.UserText)
	assert.Equal(t, in.Compact, out.Compact)
	assert.Equal(t, in.PermissionMode, out.PermissionMode)
}

func TestRunParams_HasNoOpenClawSecretField(t *testing.T) {
	// 唯一的豁免:DesktopCtlToken 是桌面端签给本会话、**只有桌面端自己验**的 agrctl
	// 会话级 token(spec 2026-09-22),agentred 要原样带回桌面端,本来就得过线;它
	// 不是 OpenClaw / provider 那种执行侧凭据。
	exempt := map[string]bool{"DesktopCtlToken": true}
	typ := reflect.TypeOf(RunParams{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if exempt[field.Name] {
			continue
		}
		searchable := strings.ToLower(field.Name + " " + field.Tag.Get("json"))
		assert.NotContains(t, searchable, "token", "RunParams must not carry tokens across daemon wire")
		assert.NotContains(t, searchable, "secret", "RunParams must not carry secrets across daemon wire")
	}
}

// TestRunAck_ProviderFallbackKeyRoundTrip 钉死决策 9 信号回传:daemon 在会话所选供应
// 商缺失/非 active 回退 agent 绑定后,把被回退的 key 放进 ack.ProviderFallbackKey 随
// wire 过线;空值因 omitempty 不落字节流。
func TestRunAck_ProviderFallbackKeyRoundTrip(t *testing.T) {
	in := RunAck{ConversationID: convID(42), ProviderFallbackKey: "session-key"}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"providerFallbackKey":"session-key"`)

	var out RunAck
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, in.ProviderFallbackKey, out.ProviderFallbackKey)

	// 未回退 → 字段不出现在字节流。
	none, err := json.Marshal(RunAck{ConversationID: convID(1)})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "providerFallbackKey")
	var outNone RunAck
	require.NoError(t, json.Unmarshal(none, &outNone))
	assert.Equal(t, "", outNone.ProviderFallbackKey)
}

func TestRunParams_UserBlocksRoundTrip(t *testing.T) {
	// Given a multimodal user message crossing desktop -> agentred,
	// when RunParams is marshaled, then text and inline image bytes survive.
	stored, err := cagoblocks.EncodeAll([]cagoblocks.ContentBlock{
		cagoblocks.TextBlock{Text: "what is this?"},
		cagoblocks.ImageBlock{
			MediaType: "image/png",
			Source:    cagoblocks.BlobSource{Inline: []byte{0x89, 0x50, 0x4e, 0x47}},
		},
	})
	require.NoError(t, err)

	in := RunParams{ConversationID: convID(42), UserText: "what is this?", UserBlocks: stored}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"userBlocks"`)

	var out RunParams
	require.NoError(t, json.Unmarshal(b, &out))
	decoded, err := cagoblocks.DecodeAll(out.UserBlocks)
	require.NoError(t, err)
	require.Len(t, decoded, 2)
	assert.Equal(t, "what is this?", decoded[0].(cagoblocks.TextBlock).Text)
	img := decoded[1].(cagoblocks.ImageBlock)
	assert.Equal(t, "image/png", img.MediaType)
	assert.Equal(t, []byte{0x89, 0x50, 0x4e, 0x47}, img.Source.Inline)
}

// TestParams_FieldShape spot-checks lowerCamelCase tagging by walking a
// representative param set. Adding a struct field without a json tag is a
// common drift; an UPPER-cased key in the wire output would surface here.
func TestParams_FieldShape(t *testing.T) {
	specs := []struct {
		name string
		v    any
		want []string // each expected `"key":` substring
	}{
		{"steer", SteerParams{ConversationID: convID(1), QueuedID: "q", Text: "t"},
			[]string{`"conversationId":"` + convID(1) + `"`, `"queuedId":"q"`, `"text":"t"`}},
		{"cancelSteer", CancelSteerParams{ConversationID: convID(1), QueuedID: "q"},
			[]string{`"conversationId":"` + convID(1) + `"`, `"queuedId":"q"`}},
		{"abort", AbortParams{ConversationID: convID(1)}, []string{`"conversationId":"` + convID(1) + `"`}},
		{"setMode", SetPermissionModeParams{ConversationID: convID(1), Mode: "plan"},
			[]string{`"conversationId":"` + convID(1) + `"`, `"mode":"plan"`}},
		{"submitAnswer", SubmitAnswerParams{ConversationID: convID(1), RequestID: "r", Skipped: true},
			[]string{`"conversationId":"` + convID(1) + `"`, `"requestId":"r"`, `"skipped":true`}},
		{"submitToolPerm", SubmitToolPermissionParams{
			ConversationID: convID(1), RequestID: "r", Allow: true, AlwaysAllowSession: true, DenyReason: "x",
		}, []string{`"conversationId":"` + convID(1) + `"`, `"requestId":"r"`, `"allow":true`, `"alwaysAllowSession":true`, `"denyReason":"x"`}},
		{"goalGet", GoalParams{ConversationID: convID(1), AgentID: 9, ProviderSessionID: "thread-1", Backend: json.RawMessage(`{"Type":"codex"}`)},
			[]string{`"conversationId":"` + convID(1) + `"`, `"agentId":9`, `"providerSessionId":"thread-1"`, `"backend":`, `"Type":"codex"`}},
		{"goalSet", GoalParams{ConversationID: convID(1), AgentID: 9, ProviderSessionID: "thread-1", Backend: json.RawMessage(`{"Type":"codex"}`), Objective: ptrString("ship"), Status: ptrString("active"), TokenBudget: ptrInt(123)},
			[]string{`"conversationId":"` + convID(1) + `"`, `"agentId":9`, `"providerSessionId":"thread-1"`, `"backend":`, `"Type":"codex"`, `"objective":"ship"`, `"status":"active"`, `"tokenBudget":123`}},
		{"goalResult", GoalResult{Goal: &agentruntime.Goal{ThreadID: "thread-1", Objective: "ship", Status: "active"}},
			[]string{`"goal":`, `"threadId":"thread-1"`, `"objective":"ship"`, `"status":"active"`}},
		{"goalClearResult", GoalClearResult{Cleared: true}, []string{`"cleared":true`}},
		{"capabilities", CapabilitiesParams{BackendType: "claudecode"},
			[]string{`"backendType":"claudecode"`}},
		{"runAck", RunAck{ConversationID: convID(42)}, []string{`"conversationId":"` + convID(42) + `"`}},
		{"runParamsCompact", RunParams{ConversationID: convID(42), Compact: true}, []string{`"conversationId":"` + convID(42) + `"`, `"compact":true`}},
		{"runParamsEnabledPlugins", RunParams{ConversationID: convID(42), EnabledPlugins: map[string]bool{"browser@openai-bundled": true}},
			[]string{`"conversationId":"` + convID(42) + `"`, `"enabledPlugins":`, `"browser@openai-bundled":true`}},
		{"cancelSteerResult", CancelSteerResult{Removed: []string{"a", "b"}},
			[]string{`"removed":["a","b"]`}},
	}
	for _, s := range specs {
		t.Run(s.name, func(t *testing.T) {
			b, err := json.Marshal(s.v)
			require.NoError(t, err)
			for _, w := range s.want {
				assert.Contains(t, string(b), w, "missing field: expected %s in %s", w, string(b))
			}
		})
	}
}

// 编译时确认 *rpcerror.Error 满足 error,这样 ToRPCError 返回的可以直接 return。
var _ error = (*rpcerror.Error)(nil)

// TestRunParams_ForkSessionRoundTrip 钉住分叉轮在 JSON 领域结构里的两个格子:
// forkSession 声明「这一轮从 providerSessionId 派生新会话」,forkAnchor 是分叉点(空 =
// 整段)。缺省一轮不带它——旧端读不到这一格，就仍然是普通续轮。
func TestRunParams_ForkSessionRoundTrip(t *testing.T) {
	in := RunParams{ConversationID: convID(42), ProviderSessionID: "sess-source", ForkSession: true, ForkAnchor: "anchor-1"}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"forkSession":true`)
	assert.Contains(t, string(b), `"forkAnchor":"anchor-1"`)

	var out RunParams
	require.NoError(t, json.Unmarshal(b, &out))
	assert.True(t, out.ForkSession)
	assert.Equal(t, "anchor-1", out.ForkAnchor)
	assert.Equal(t, "sess-source", out.ProviderSessionID)

	// 普通一轮（以及旧的发送方）不带这一格。
	none, err := json.Marshal(RunParams{ConversationID: convID(1)})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "forkSession")
}

// TestRunParams_LLMTargetKeysRoundTrip 钉死决策 11:RunParams 同时携带
// LLMProviderKey 与 LLMModelKey,且空值因 omitempty 不落字节流。
func TestRunParams_LLMTargetKeysRoundTrip(t *testing.T) {
	in := RunParams{ConversationID: convID(42), LLMProviderKey: "prov-1", LLMModelKey: "model-7"}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"llmProviderKey":"prov-1"`)
	assert.Contains(t, string(b), `"llmModelKey":"model-7"`)

	var out RunParams
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, "prov-1", out.LLMProviderKey)
	assert.Equal(t, "model-7", out.LLMModelKey)

	// provider-default:model key 空 → 字段不出现在字节流,对面解码不受影响。
	none, err := json.Marshal(RunParams{ConversationID: convID(1), LLMProviderKey: "prov-1"})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "llmModelKey")
}

// TestGoalParams_LLMTargetKeysRoundTrip 钉死决策 11:GoalParams 补齐了
// LLMProviderKey + LLMModelKey(与 RunParams 同形),goal 与 turn 不再各自解析。
func TestGoalParams_LLMTargetKeysRoundTrip(t *testing.T) {
	in := GoalParams{
		ConversationID: convID(42), ProviderSessionID: "thread-1",
		Backend:        json.RawMessage(`{"Type":"codex"}`),
		LLMProviderKey: "prov-1", LLMModelKey: "model-7",
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"llmProviderKey":"prov-1"`)
	assert.Contains(t, string(b), `"llmModelKey":"model-7"`)

	var out GoalParams
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, "prov-1", out.LLMProviderKey)
	assert.Equal(t, "model-7", out.LLMModelKey)
}

// TestProviderSummary_ModelSummaries 钉死「远端目录只含非敏感摘要」:Provider/Model
// 稳定 key + 实际 model id + 启用态可过线,但 wire 形状里不存在 APIKey / BaseURL 字段。
func TestProviderSummary_ModelSummaries(t *testing.T) {
	typ := reflect.TypeOf(ProviderSummary{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		searchable := strings.ToLower(field.Name + " " + field.Tag.Get("json"))
		assert.NotContains(t, searchable, "apikey", "ProviderSummary must never carry API keys")
		assert.NotContains(t, searchable, "baseurl", "ProviderSummary must never carry base URLs")
	}

	in := ProviderSummary{
		Key: "prov-1", Name: "Anthropic Prod", Type: "anthropic",
		DefaultModelKey: "model-1",
		Models: []ModelSummary{
			{Key: "model-1", ModelID: "claude-opus-4", Name: "Opus", Enabled: true},
			{Key: "model-2", ModelID: "claude-sonnet-4", Enabled: false},
		},
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"defaultModelKey":"model-1"`)
	assert.Contains(t, string(b), `"modelId":"claude-opus-4"`)
	assert.Contains(t, string(b), `"enabled":false`)

	var out ProviderSummary
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, in, out)
}

func ptrString(v string) *string { return &v }
func ptrInt(v int) *int          { return &v }

// TestSkillsCatalogMethod_Stable 钉住技能目录方法名与三种 discovery 取值:两端都按它们
// 认,改了就对不上。
func TestSkillsCatalogMethod_Stable(t *testing.T) {
	assert.Equal(t, "skills.catalog", MethodSkillsCatalog)
	assert.Equal(t, "ok", SkillDiscoveryOK)
	assert.Equal(t, "unavailable", SkillDiscoveryUnavailable)
	assert.Equal(t, "unsupported", SkillDiscoveryUnsupported)
}

// TestSkillCatalogParams_FieldShape 钉住请求的字节形状:授权集随请求一起来 —— 执行端上
// 没有组织架构库,答不出「这个成员授权了什么」,那份真相在调用方手里。
func TestSkillCatalogParams_FieldShape(t *testing.T) {
	b, err := json.Marshal(SkillCatalogParams{
		BackendType: "claudecode",
		CLIPath:     "/usr/local/bin/claude",
		Authorized: []SkillAuthorization{
			{ID: "superpowers@claude-plugins-official", Enabled: true},
		},
	})
	require.NoError(t, err)
	for _, want := range []string{
		`"backendType":"claudecode"`,
		`"cliPath":"/usr/local/bin/claude"`,
		`"authorized":[{"id":"superpowers@claude-plugins-official","enabled":true}]`,
	} {
		assert.Contains(t, string(b), want)
	}
}

// TestSkillCatalogResult_DiscoveryIsAlwaysOnTheWire 是本方法最要紧的一条:发现失败 /
// 机器离线时**不能用空目录冒充「这台机器上没有技能」**。discovery 因此没有 omitempty,
// 空目录必须自带一个说明它为什么空的判别值。
func TestSkillCatalogResult_DiscoveryIsAlwaysOnTheWire(t *testing.T) {
	b, err := json.Marshal(SkillCatalogResult{Packs: []SkillPackSummary{}, Discovery: SkillDiscoveryUnavailable})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"discovery":"unavailable"`)
	assert.Contains(t, string(b), `"packs":[]`)

	// 零值同样带着 discovery 键出场 —— 解码方永远不必猜「没这个键算什么」。
	b2, err := json.Marshal(SkillCatalogResult{})
	require.NoError(t, err)
	assert.Contains(t, string(b2), `"discovery":`)
}

// TestSkillPackSummary_RoundTrip 钉住浏览器画一行要读的那几格(见 agentre 的
// skillPacksToCatalog → CatalogItem):id / name / description / 包内内容 /
// 是否已装 / 这一档是否已授权 / 全局是否已启用。
func TestSkillPackSummary_RoundTrip(t *testing.T) {
	in := SkillPackSummary{
		ID:              "superpowers@claude-plugins-official",
		Name:            "superpowers",
		Description:     "brainstorming and TDD",
		Skills:          []string{"brainstorming", "test-driven-development"},
		Installed:       true,
		Enabled:         true,
		GloballyEnabled: true,
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	var out SkillPackSummary
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, in, out)
	assert.Contains(t, string(b), `"skills":["brainstorming","test-driven-development"]`)
}

// convID 把一个短会话号折成一条格式合法的 conversation_id,只在测试里用。
func convID(n int64) string {
	return fmt.Sprintf("00000000-0000-7000-8000-%012d", n)
}

// ── failed:上一轮跑挂了,但会话照旧接得上 ──────────────────────────────────

// failed 与 interrupted 是**两件事**,取值因此不能合并。这一条守的是那个分界:
// interrupted 是自锁终态(接不回实时流),failed 只是「上一轮的结局是错误」。
func TestSessionLifecycleFailed_IsItsOwnValue(t *testing.T) {
	assert.Equal(t, "failed", SessionLifecycleFailed)
	assert.NotEqual(t, SessionLifecycleInterrupted, SessionLifecycleFailed,
		"合并成一个值就等于让跑挂一次的会话再也接不上实时流")
}

// IsTurnFailure 是「这一轮算不算故障收场」的**唯一**判据:daemon 拿它决定落
// failed 还是 idle,浏览器拿它决定画不画错误卡,两处必须是同一句话。
func TestIsTurnFailure(t *testing.T) {
	t.Run("没有停止错误 = 正常收场", func(t *testing.T) {
		assert.False(t, IsTurnFailure(RunResultDoneFrame{}))
	})
	t.Run("用户自己按的停止不算故障", func(t *testing.T) {
		// 中断在线上同样带 stopErrMsg(ErrAborted 的文案),只能靠 code 区分。
		// 不认这一格的话,每次点「停止」都会把会话标成失败。
		assert.False(t, IsTurnFailure(RunResultDoneFrame{
			StopErrMsg: "aborted", StopErrCode: ErrCodeAborted,
		}))
	})
	t.Run("有文案、不是中断 = 故障", func(t *testing.T) {
		assert.True(t, IsTurnFailure(RunResultDoneFrame{StopErrMsg: "boom"}))
	})
	t.Run("判据是文案非空而不是 code 非零", func(t *testing.T) {
		// StopErrCode = 0 的含义是「没有 sentinel」,不是「没出错」——真正的
		// 启动失败(CLI 直接 exit 1)正是这一档。
		assert.True(t, IsTurnFailure(RunResultDoneFrame{
			StopErrMsg: "exit status 1", StopErrCode: 0,
		}))
	})
}
