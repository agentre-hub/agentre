package guard_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
)

// Given 插件与应用协议面升级到 0.6.0，
// When  读取 wire.proto 的 descriptor，
// Then  版本号为 0.6.0，18 个新 RPC 连续排在 83..100，既有消息扩展字段、新转录事件与 ctl 扩展全部存在，
// 且任何插件/应用应答消息都不携带密钥或令牌明文字段。
func TestSchema_GivenPluginAndAppProtocol_ThenMethodsFieldsAndEventKindsMatchContract(t *testing.T) {
	t.Parallel()

	require.Equal(t, "0.9.0", protocolversion.Protocol())

	rpcEnum := agentrewire.File_agentre_wire_wire_proto.Enums().ByName("RpcMethod")
	require.NotNil(t, rpcEnum)

	wantMethods := []struct {
		name   protoreflect.Name
		number protoreflect.EnumNumber
	}{
		{"RPC_METHOD_PLUGIN_SET_SECRETS", 83},
		{"RPC_METHOD_PLUGIN_RETRY", 84},
		{"RPC_METHOD_PLUGIN_LOG", 85},
		{"RPC_METHOD_PLUGIN_OAUTH_START", 86},
		{"RPC_METHOD_PLUGIN_OAUTH_FINISH", 87},
		{"RPC_METHOD_PLUGIN_BIND_START", 88},
		{"RPC_METHOD_PLUGIN_BIND_STATUS", 89},
		{"RPC_METHOD_PLUGIN_EVENTS", 90},
		{"RPC_METHOD_PLUGIN_CALL_TOOL", 91},
		{"RPC_METHOD_PLUGIN_PAGE_CALL", 92},
		{"RPC_METHOD_PLUGIN_CATALOG", 93},
		{"RPC_METHOD_APP_LIST", 94},
		{"RPC_METHOD_APP_INSTALL", 95},
		{"RPC_METHOD_APP_CONTROL", 96},
		{"RPC_METHOD_APP_UPDATE", 97},
		{"RPC_METHOD_APP_LOG", 98},
		{"RPC_METHOD_APP_OPEN", 99},
		{"RPC_METHOD_APP_AGENT_ANSWER", 100},
		{"RPC_METHOD_APP_SESSIONS", 101},
	}
	for _, want := range wantMethods {
		val := rpcEnum.Values().ByName(want.name)
		require.NotNilf(t, val, "RpcMethod 缺少 %s", want.name)
		assert.Equal(t, want.number, val.Number(), string(want.name))
	}

	msgs := agentrewire.File_agentre_wire_wire_proto.Messages()

	// 审批四选与插件归属字段。
	answerReq := msgs.ByName("ToolApprovalAnswerRequest")
	require.NotNil(t, answerReq)
	assert.NotNil(t, answerReq.Fields().ByName("decision"))
	assert.NotNil(t, answerReq.Fields().ByName("answered_by"))

	reqEv := msgs.ByName("ToolApprovalRequested")
	require.NotNil(t, reqEv)
	for _, f := range []protoreflect.Name{"plugin_sync_id", "plugin_name", "plugin_icon", "offers"} {
		assert.NotNilf(t, reqEv.Fields().ByName(f), "ToolApprovalRequested 缺少 %s", f)
	}

	resEv := msgs.ByName("ToolApprovalResolved")
	require.NotNil(t, resEv)
	for _, f := range []protoreflect.Name{"decision", "answered_by"} {
		assert.NotNilf(t, resEv.Fields().ByName(f), "ToolApprovalResolved 缺少 %s", f)
	}

	// RuntimeRunRequest 的 ui_enabled（显式 optional，区分缺席与 false）与 origin。
	runReq := msgs.ByName("RuntimeRunRequest")
	require.NotNil(t, runReq)
	uiEnabled := runReq.Fields().ByName("ui_enabled")
	require.NotNil(t, uiEnabled)
	assert.Equal(t, protoreflect.BoolKind, uiEnabled.Kind())
	assert.True(t, uiEnabled.HasPresence(), "ui_enabled 必须是 optional bool 以区分缺席与显式关闭")

	runOrigin := runReq.Fields().ByName("origin")
	require.NotNil(t, runOrigin)
	require.NotNil(t, runOrigin.Message())
	assert.Equal(t, protoreflect.Name("TurnOrigin"), runOrigin.Message().Name())

	// UserMessage 承载 origin，使应用或插件发起的消息随转录帧保留来源。
	userMsg := msgs.ByName("UserMessage")
	require.NotNil(t, userMsg)
	assert.NotNil(t, userMsg.Fields().ByName("origin"))

	// SurfaceReply 认出被回答的是哪一段内容；凡是承载一条用户消息的地方都要能带多份，
	// 因为几条排队的回话会合并成一条消息。
	reply := msgs.ByName("SurfaceReply")
	require.NotNil(t, reply)
	for _, f := range []protoreflect.Name{"message", "surface", "index", "digest", "values", "text"} {
		assert.NotNilf(t, reply.Fields().ByName(f), "SurfaceReply 缺少 %s", f)
	}
	for _, carrier := range []protoreflect.Name{"RuntimeRunRequest", "RuntimeSteerRequest", "UserMessage", "ConsumedSteer"} {
		field := msgs.ByName(carrier).Fields().ByName("surface_replies")
		require.NotNilf(t, field, "%s 缺少 surface_replies", carrier)
		assert.Truef(t, field.IsList(), "%s.surface_replies 必须可以有多份", carrier)
		assert.Equal(t, protoreflect.Name("SurfaceReply"), field.Message().Name())
	}

	// 设备上报的工具说明这次调用是否会保持打开：审批里要写明，而审批可能发生在另一台设备上。
	tool := msgs.ByName("DevicePluginTool")
	require.NotNil(t, tool)
	assert.NotNil(t, tool.Fields().ByName("hold_open"))

	// 新转录事件：plugin_page 与 plugin_notice，均标注 event_kind 选项。
	rtEv := msgs.ByName("RuntimeEventNotification")
	require.NotNil(t, rtEv)
	for fieldName, wantKind := range map[protoreflect.Name]string{
		"plugin_page":   "plugin_page",
		"plugin_notice": "plugin_notice",
	} {
		field := rtEv.Fields().ByName(fieldName)
		require.NotNilf(t, field, "RuntimeEventNotification 缺少 %s", fieldName)
		gotKind, _ := proto.GetExtension(field.Options(), agentrewire.E_EventKind).(string)
		assert.Equal(t, wantKind, gotKind, string(fieldName))
	}

	// DeviceFactsResponse 新增插件与应用状态列表。
	facts := msgs.ByName("DeviceFactsResponse")
	require.NotNil(t, facts)
	assert.NotNil(t, facts.Fields().ByName("plugins"))
	assert.NotNil(t, facts.Fields().ByName("apps"))

	// ctl 新增 app 资源、代表人与绑定消息。
	ctlKind := agentrewire.File_agentre_wire_wire_proto.Enums().ByName("CtlKind")
	require.NotNil(t, ctlKind)
	assert.NotNil(t, ctlKind.Values().ByName("CTL_KIND_APP"))

	ctlRes := msgs.ByName("CtlResource")
	require.NotNil(t, ctlRes)
	assert.NotNil(t, ctlRes.Fields().ByName("app"))

	ctlWrite := msgs.ByName("CtlWriteRequest")
	require.NotNil(t, ctlWrite)
	assert.NotNil(t, ctlWrite.Fields().ByName("as_external_id"))

	ctlReq := msgs.ByName("CtlRequest")
	require.NotNil(t, ctlReq)
	assert.NotNil(t, ctlReq.Fields().ByName("bind"))

	ctlResp := msgs.ByName("CtlResponse")
	require.NotNil(t, ctlResp)
	assert.NotNil(t, ctlResp.Fields().ByName("bind"))
}

// Given 任何插件与应用的应答和设备状态消息，
// When  扫描它们的全部字段名，
// Then  不得出现密钥值、令牌或密码等敏感明文字段（只允许 secrets_set 这样的键名列表）。
func TestSchema_GivenPluginAndAppResponses_ThenNoSecretValueFieldExists(t *testing.T) {
	t.Parallel()

	msgs := agentrewire.File_agentre_wire_wire_proto.Messages()
	responseNames := []protoreflect.Name{
		"DevicePluginState",
		"DeviceAppState",
		"PluginSetSecretsResponse",
		"PluginRetryResponse",
		"PluginLogResponse",
		"PluginOAuthStartResponse",
		"PluginOAuthFinishResponse",
		"PluginBindStartResponse",
		"PluginBindStatusResponse",
		"PluginEventsResponse",
		"PluginCallToolResponse",
		"PluginPageCallResponse",
		"PluginCatalogResponse",
		"AppListResponse",
		"AppInstallResponse",
		"AppControlResponse",
		"AppUpdateResponse",
		"AppLogResponse",
		"AppOpenResponse",
		"AppAgentAnswerResponse",
		"AppSessionsResponse",
		"AppStartedSession",
	}
	forbidden := map[protoreflect.Name]bool{
		"values": true, "secrets": true, "secret": true, "token": true,
		"access_token": true, "refresh_token": true, "password": true, "api_key": true,
	}
	for _, name := range responseNames {
		msg := msgs.ByName(name)
		require.NotNilf(t, msg, "缺少消息 %s", name)
		fields := msg.Fields()
		for i := range fields.Len() {
			fname := fields.Get(i).Name()
			assert.Falsef(t, forbidden[fname], "%s 不得携带敏感明文字段 %s", name, fname)
		}
	}
}
