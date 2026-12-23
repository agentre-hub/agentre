package protowire

import (
	"encoding/json"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func TestRunParamsProtobufDomainRoundTrip(t *testing.T) {
	// Backend 是引擎配置摊成的视图：线上只有引擎配置 + 单列的 CLI 路径，所以往返的是视图带得
	// 动的那些格（没有行号、同步版本与设备）。
	backend := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:     "claudecode",
			Name:     "remote",
			EnvJSON:  `{"A":"B"}`,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "sync-backend"},
		},
		CLIPath: "/bin/claude",
	}
	backendJSON, err := json.Marshal(backend)
	require.NoError(t, err)
	want := wire.RunParams{ //nolint:gosec // G101: DesktopCtlToken is a credential-shaped round-trip fixture, not a real token.
		Backend: backendJSON, AgentID: 3, ConversationID: convID(42), PeerFingerprint: "fp", Cwd: "/work", Title: "title",
		AgentSyncID: "01HXsync000000000000000000", ProjectSyncID: "01HXproj00000000000000000",
		UserText: "hello", UserBlocks: []blocks.StoredBlock{{Type: "image", Data: json.RawMessage{0, 1, 255}}},
		History:        []wire.HistoryMessageWire{{Role: "user", Blocks: []blocks.StoredBlock{{Type: "text", Data: json.RawMessage(`{"text":"hi"}`)}}}},
		MCPServers:     []agentruntime.MCPServerSpec{{Name: "org", URL: "http://local", Headers: map[string]string{"Authorization": "Bearer x"}, Tools: []string{"ask"}}},
		EnabledPlugins: map[string]bool{"skill": true}, SourceDevice: "browser", SourceDeviceName: "Chrome",
		OriginatorServerURL: "https://app.example.com", OriginatorAccountID: "42",
		// 本轮有效思考力度是**独立 run 参数**(spec 2026-09-01 决策 4),不塞在 backend
		// 负载里 —— 浏览器端发的负载只有一个 {type} 空壳。
		ReasoningEffort: "max",
		// 桌面端签给本会话的 agrctl 会话级 token 与它绑定的桌面会话 id(spec 2026-09-22)。
		DesktopCtlToken: "ctl-session-token", DesktopSessionID: 55,
		EngineProfileID: 7,
	}
	pb, err := RunRequestToProto(want)
	require.NoError(t, err)
	require.Equal(t, "max", pb.GetReasoningEffort())
	got, err := RunRequestFromProto(pb)
	require.NoError(t, err)
	require.JSONEq(t, string(want.Backend), string(got.Backend))
	want.Backend, got.Backend = nil, nil
	require.Equal(t, want, got)
}

// Given 分支对话的首轮要 agentred 从原 provider 会话派生新会话,
// When  把这一轮翻上线再翻回来,
// Then  fork_session 与 fork_anchor 原样到达执行侧,provider_session_id 仍是**来源**
// 会话而不是新会话。普通一轮不置这一格。
func TestRunParamsProtobufCarriesForkSession(t *testing.T) {
	pb, err := RunRequestToProto(wire.RunParams{
		ConversationID:    convID(42),
		ProviderSessionID: "sess-source",
		ForkSession:       true,
		ForkAnchor:        "anchor-1",
	})
	require.NoError(t, err)
	require.True(t, pb.GetForkSession(), "分叉轮必须把 fork_session 带上线")
	require.Equal(t, "anchor-1", pb.GetForkAnchor())
	require.Equal(t, "sess-source", pb.GetProviderSessionId(), "分叉轮的 provider_session_id 是来源会话")

	got, err := RunRequestFromProto(pb)
	require.NoError(t, err)
	require.True(t, got.ForkSession)
	require.Equal(t, "anchor-1", got.ForkAnchor)
	require.Equal(t, "sess-source", got.ProviderSessionID)

	ordinary, err := RunRequestToProto(wire.RunParams{ConversationID: convID(42), ProviderSessionID: "sess"})
	require.NoError(t, err)
	require.False(t, ordinary.GetForkSession(), "普通续轮不得带分叉标志")
}

// Given RuntimeRunRequest 带有 origin，
// When  翻上线再翻回来，
// Then  origin 字段精确保留，缺席时为 nil。
func TestRunParamsProtobufCarriesOrigin(t *testing.T) {
	pbWithOrigin, err := RunRequestToProto(wire.RunParams{
		ConversationID: convID(42),
		Origin:         &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"},
	})
	require.NoError(t, err)
	require.Equal(t, &agentrewire.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, pbWithOrigin.GetOrigin())

	gotWithOrigin, err := RunRequestFromProto(pbWithOrigin)
	require.NoError(t, err)
	require.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, gotWithOrigin.Origin)

	pbAbsent, err := RunRequestToProto(wire.RunParams{ConversationID: convID(42)})
	require.NoError(t, err)
	require.Nil(t, pbAbsent.GetOrigin())
	gotAbsent, err := RunRequestFromProto(pbAbsent)
	require.NoError(t, err)
	require.Nil(t, gotAbsent.Origin)
}

// Given 一条用户消息回答了两段由界面插件显示的内容（几条排队的回话合并而成），
// When  作为一轮、作为被取走的插话各翻上线再翻回来，
// Then  两份回话逐字段保留、次序不变。
func TestSurfaceRepliesProtobufRoundTrip(t *testing.T) {
	replies := []agentruntime.SurfaceReply{
		{Message: 3, Surface: "tag:poll", Index: 1, Digest: "00aa", Values: json.RawMessage(`{"drink":"tea"}`), Text: "茶"},
		{Surface: "fence:plot", Digest: "00bb", Text: "两杯"},
	}

	request, err := RunRequestToProto(wire.RunParams{ConversationID: convID(42), SurfaceReplies: replies})
	require.NoError(t, err)
	run, err := RunRequestFromProto(request)
	require.NoError(t, err)
	require.Equal(t, replies, run.SurfaceReplies)

	consumed := agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "茶", SurfaceReplies: replies[:1]}}}
	encoded, err := MarshalEventNotification(convID(42), 0, consumed, false)
	require.NoError(t, err)
	notification, _, err := UnmarshalEventNotification(encoded)
	require.NoError(t, err)
	require.Equal(t, consumed, notification.Event)
}

// Given 桌面端解析出了这一轮的上下文窗口；When 翻上线再翻回来；Then 数字原样带到；没有解析出来时
// 线上是 0，执行端自己解析。
func TestRunParamsProtobufCarriesTheResolvedContextWindow(t *testing.T) {
	backendJSON, err := json.Marshal(engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "claudecode"}})
	require.NoError(t, err)
	for _, window := range []int{0, 1_000_000} {
		pb, err := RunRequestToProto(wire.RunParams{Backend: backendJSON, ConversationID: convID(42), ContextWindow: window})
		require.NoError(t, err)
		require.Equal(t, int32(window), pb.GetContextWindow())
		got, err := RunRequestFromProto(pb)
		require.NoError(t, err)
		require.Equal(t, window, got.ContextWindow)
	}
}

// Given 这一轮跑在引擎配置上（RunParams 点名了配置 ID，Backend 是配置摊成的视图，带着这台
// 目标设备上这种运行时的 CLI 路径），When 翻上线，Then runtime.run 带上引擎配置（设置与
// 配置自己的同步身份，不带设备）与单列的 cli_path；翻回来 EngineProfileID 不丢。
func TestRunParamsProtobufCarriesEngineProfile(t *testing.T) {
	view := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:            "codex",
			Name:            "Codex",
			LLMProviderKey:  "prov-x",
			LLMModelKey:     "model-x",
			ReasoningEffort: "high",
			Sandbox:         "workspace-write",
			Approval:        "on-request",
			EnvJSON:         `{"A":"B"}`,
			DefaultModel:    "gpt-x",
			SyncMeta:        syncmeta_entity.SyncMeta{SyncID: "profile-31"},
		},
		DeviceFingerprint: "sha256:device-d",
		CLIPath:           "/opt/codex",
	}
	backendJSON, err := json.Marshal(view)
	require.NoError(t, err)

	pb, err := RunRequestToProto(wire.RunParams{Backend: backendJSON, ConversationID: convID(42), EngineProfileID: 31})
	require.NoError(t, err)
	engine := pb.GetEngineProfile()
	require.NotNil(t, engine, "跑在引擎配置上的一轮必须带引擎配置")
	require.Equal(t, int64(31), engine.GetId())
	require.Equal(t, "profile-31", engine.GetSyncId())
	require.Equal(t, "codex", engine.GetType())
	require.Equal(t, "prov-x", engine.GetLlmProviderKey())
	require.Equal(t, "model-x", engine.GetLlmModelKey())
	require.Equal(t, "high", engine.GetReasoningEffort())
	require.Equal(t, "workspace-write", engine.GetSandbox())
	require.Equal(t, "on-request", engine.GetApproval())
	require.Equal(t, `{"A":"B"}`, engine.GetEnvJson())
	require.Equal(t, "gpt-x", engine.GetDefaultModel())
	require.Equal(t, "/opt/codex", pb.GetCliPath())

	got, err := RunRequestFromProto(pb)
	require.NoError(t, err)
	require.Equal(t, int64(31), got.EngineProfileID)

	// 执行端按引擎配置建这一轮的后端：设置与同步身份取自配置，CLI 路径取单列的那一格，
	// 不带设备（它就在这台设备上），也不是 engine_profiles 的一行。
	be := RunBackendFromProto(pb)
	require.NotNil(t, be)
	require.Equal(t, "profile-31", be.SyncID)
	require.Equal(t, "model-x", be.LLMModelKey)
	require.Equal(t, "high", be.ReasoningEffort)
	require.Equal(t, "/opt/codex", be.CLIPath)
	require.Empty(t, be.DeviceFingerprint)
	require.Zero(t, be.ID)
}

// Given runtime.run 只剩引擎配置一条路（没有别的执行目标字段），
// When  发起端的这一轮带着后端视图却没点名配置 ID，
// Then  照样以引擎配置过线（ID 为 0），而不是什么都不带、让执行端读不出要跑什么。
func TestRunParamsProtobufSendsTheViewAsAnEngineProfileWithoutAnID(t *testing.T) {
	backendJSON, err := json.Marshal(engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:     "claudecode",
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "sync-p"},
		},
		CLIPath: "/bin/claude",
	})
	require.NoError(t, err)
	pb, err := RunRequestToProto(wire.RunParams{Backend: backendJSON, ConversationID: convID(42)})
	require.NoError(t, err)
	require.NotNil(t, pb.GetEngineProfile())
	require.Equal(t, "claudecode", pb.GetEngineProfile().GetType())
	require.Equal(t, "sync-p", pb.GetEngineProfile().GetSyncId())
	require.Zero(t, pb.GetEngineProfile().GetId())
	require.Equal(t, "/bin/claude", pb.GetCliPath())
}

// Given 账号侧派发与浏览器续话只送一个引擎配置空壳（类型与已知的同步身份），
// When  执行端建这一轮的后端，
// Then  按空壳建（设置留给账号快照补）；不带引擎配置的请求建不出后端（nil）。
func TestRunBackendFromProto_GivenAStubOrNoEngineProfile(t *testing.T) {
	be := RunBackendFromProto(&agentrewire.RuntimeRunRequest{EngineProfile: &agentrewire.EngineProfile{Type: "codex", SyncId: "profile-9"}})
	require.NotNil(t, be)
	require.Equal(t, "codex", be.Type)
	require.Equal(t, "profile-9", be.SyncID)
	require.Empty(t, be.CLIPath)

	require.Nil(t, RunBackendFromProto(&agentrewire.RuntimeRunRequest{ConversationId: convID(42)}))
	require.Nil(t, RunBackendFromProto(nil))
}

func TestGoalParamsProtobufPreservesOptionalZeroValues(t *testing.T) {
	empty, zero := "", 0
	want := wire.GoalParams{ConversationID: convID(42), Objective: &empty, Status: &empty, TokenBudget: &zero}
	pb, err := GoalRequestToProto(want)
	require.NoError(t, err)
	got, err := GoalRequestFromProto(pb)
	require.NoError(t, err)
	require.NotNil(t, got.Objective)
	require.NotNil(t, got.Status)
	require.NotNil(t, got.TokenBudget)
	require.Equal(t, want, got)
}

// TestGoalParamsProtobufCarriesAgentSyncID 钉死账号级同步标识过 protobuf。
// 它是对端在 cwd 为空时命名 Agent 兜底工作目录的依据；漏传一格，跨机的 goal 就
// 退回按发起端本地主键取目录（两台桌面端同号即共用目录），web 发起的会话更是连
// 本地主键都没有，直接失败。
func TestGoalParamsProtobufCarriesAgentSyncID(t *testing.T) {
	want := wire.GoalParams{ConversationID: convID(42), AgentSyncID: "01KZNE7YKJQ6A79YVDCMW1A63R"}
	pb, err := GoalRequestToProto(want)
	require.NoError(t, err)
	got, err := GoalRequestFromProto(pb)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// TestEngineProfileRoundTripPreservesACPLaunchFields acp 配置的启动命令与附加 argv
// 必须原样过 protobuf：daemon 只认 RunBackendFromProto 解出的那一份（handlers/
// runtime.go），这里漏一格，远端派发当场报 "backend has no acpCommand configured"。
// 非 acp 配置往返后仍是零值，不凭空造出空 argv。
func TestEngineProfileRoundTripPreservesACPLaunchFields(t *testing.T) {
	landed := RunBackendFromProto(runRequestOf(t, engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:       "acp",
			Name:       "remote gemini",
			ACPCommand: "npx",
			ACPArgs:    []string{"-y", "@agentclientprotocol/codex-acp"},
		},
	}))
	require.NotNil(t, landed)
	require.Equal(t, "npx", landed.ACPCommand)
	require.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp"}, landed.ACPArgs)

	zeroed := RunBackendFromProto(runRequestOf(t, engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: "claudecode",
			Name: "no acp",
		},
	}))
	require.NotNil(t, zeroed)
	require.Empty(t, zeroed.ACPCommand)
	require.Empty(t, zeroed.ACPArgs)
}

func runRequestOf(t *testing.T, view engine_profile_entity.Backend) *agentrewire.RuntimeRunRequest {
	t.Helper()
	backendJSON, err := json.Marshal(view)
	require.NoError(t, err)
	pb, err := RunRequestToProto(wire.RunParams{Backend: backendJSON, ConversationID: convID(42), EngineProfileID: 11})
	require.NoError(t, err)
	return pb
}

// Given goal 请求与 runtime.run 共用同一个 CLI 会话池（启动期比对键要一致），
// When  发起端带着这条会话的后端视图发 goal 请求，
// Then  线上是同一种引擎配置 + 单列的 CLI 路径（旧的 backend 那一格已删），执行端按它建出
//
//	同样的后端；不带视图的请求（只寻址活着的会话）翻过来仍没有后端。
func TestGoalRequestProtobufCarriesTheEngineProfile(t *testing.T) {
	backendJSON, err := json.Marshal(engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           "codex",
			Name:           "Codex",
			LLMProviderKey: "prov-x",
			ACPArgs:        nil,
			SyncMeta:       syncmeta_entity.SyncMeta{SyncID: "profile-31"},
		},
		CLIPath: "/opt/codex",
	})
	require.NoError(t, err)
	pb, err := GoalRequestToProto(wire.GoalParams{ConversationID: convID(42), Backend: backendJSON})
	require.NoError(t, err)
	require.Equal(t, "codex", pb.GetEngineProfile().GetType())
	require.Equal(t, "profile-31", pb.GetEngineProfile().GetSyncId())
	require.Equal(t, "prov-x", pb.GetEngineProfile().GetLlmProviderKey())
	require.Equal(t, "/opt/codex", pb.GetCliPath())

	req, err := GoalRequestToDomain(pb)
	require.NoError(t, err)
	require.NotNil(t, req.Backend)
	require.Equal(t, "codex", req.Backend.Type)
	require.Equal(t, "profile-31", req.Backend.SyncID)
	require.Equal(t, "/opt/codex", req.Backend.CLIPath)

	got, err := GoalRequestFromProto(pb)
	require.NoError(t, err)
	require.JSONEq(t, string(backendJSON), string(got.Backend))

	bare, err := GoalRequestToDomain(&agentrewire.RuntimeGoalRequest{ConversationId: convID(42)})
	require.NoError(t, err)
	require.Nil(t, bare.Backend)
}

// Given 发起端派到另一台桌面端的新会话点名了「这次改用」的引擎配置（只知道它的账号级同步
// 身份：本地 ID 在两台机器上不同），When 翻上线再翻回来，Then 同步身份不丢；没点名时为空。
func TestRunParamsProtobufCarriesEngineProfileSyncID(t *testing.T) {
	pb, err := RunRequestToProto(wire.RunParams{ConversationID: convID(42), EngineProfileSyncID: "profile-sync-31"})
	require.NoError(t, err)
	require.Equal(t, "profile-sync-31", pb.GetEngineProfileSyncId())
	require.Nil(t, pb.GetEngineProfile(), "只点名、不带配置内容：不能冒充执行端按配置建后端的那份引擎配置")

	got, err := RunRequestFromProto(pb)
	require.NoError(t, err)
	require.Equal(t, "profile-sync-31", got.EngineProfileSyncID)

	pb, err = RunRequestToProto(wire.RunParams{ConversationID: convID(42)})
	require.NoError(t, err)
	require.Empty(t, pb.GetEngineProfileSyncId())
}

// Given 一份后端视图把线上引擎配置带得动的每一格都填上, When 经引擎配置 protobuf 往返,
// Then 一格不丢（设备不在线上，它由执行端当作本机；行号由请求单列）。
func TestEngineProfileProtoRoundTripKeepsEveryCarriedSetting(t *testing.T) {
	backend := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:                  "acp",
			Name:                  "remote-acp",
			LLMProviderKey:        "prov-x",
			LLMModelKey:           "model-x",
			ModelRoutes:           `{"OPUS":{"providerKey":"p","modelKey":"m"}}`,
			Sandbox:               "workspace-write",
			Approval:              "on-request",
			EnvJSON:               `{"A":"B"}`,
			ReasoningEffort:       "high",
			DefaultPermissionMode: "plan",
			DefaultModel:          "gpt-x",
			ACPCommand:            "npx",
			ACPArgs:               []string{"-y", "@agentclientprotocol/codex-acp"},
			SyncMeta:              syncmeta_entity.SyncMeta{SyncID: "profile-acp"},
		},
		CLIPath: "/opt/acp",
	}
	backendJSON, err := json.Marshal(backend)
	require.NoError(t, err)
	pb, err := RunRequestToProto(wire.RunParams{Backend: backendJSON, EngineProfileID: 31})
	require.NoError(t, err)

	be := RunBackendFromProto(pb)
	require.NotNil(t, be)
	require.Equal(t, "profile-acp", be.SyncID)
	require.Equal(t, "acp", be.Type)
	require.Equal(t, "remote-acp", be.Name)
	require.Equal(t, "prov-x", be.LLMProviderKey)
	require.Equal(t, "model-x", be.LLMModelKey)
	require.Equal(t, `{"OPUS":{"providerKey":"p","modelKey":"m"}}`, be.ModelRoutes)
	require.Equal(t, "workspace-write", be.Sandbox)
	require.Equal(t, "on-request", be.Approval)
	require.Equal(t, `{"A":"B"}`, be.EnvJSON)
	require.Equal(t, "high", be.ReasoningEffort)
	require.Equal(t, "plan", be.DefaultPermissionMode)
	require.Equal(t, "gpt-x", be.DefaultModel)
	require.Equal(t, "npx", be.ACPCommand)
	require.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp"}, be.ACPArgs)
	require.Equal(t, "/opt/acp", be.CLIPath)
	require.Empty(t, be.DeviceFingerprint)
	require.Zero(t, be.ID)
}
