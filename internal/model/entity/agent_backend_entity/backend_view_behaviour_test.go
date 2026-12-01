package agent_backend_entity_test

// 本文件钉住引擎配置与它的执行视图之间的契约：两个类型上每个方法的 nil 语义、Check 的
// 错误与顺序、视图的构造（设置整份带上、行身份清零、改视图不脏配置），以及后端视图的
// JSON 往返。

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const testDevice = devicefp.Carrier("sha256:0123456789abcdef")

// errorCode 取业务错误码；不是业务错误时返回 -1。
func errorCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

// fillEveryField 用反射把 EngineProfile 的每一格（含内嵌的 SyncMeta）填成互不相同的值。
// 目的：任何一格在构造 / JSON 往返里被漏掉，断言都会指出是哪一格，而不是靠人列清单。
func fillEveryField(t *testing.T, v reflect.Value, prefix string) {
	t.Helper()
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		f := v.Field(i)
		if !f.CanSet() {
			continue
		}
		name := prefix + field.Name
		switch f.Kind() {
		case reflect.String:
			f.SetString("v-" + name)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			f.SetInt(int64(1000 + i))
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Slice:
			f.Set(reflect.ValueOf([]string{"a-" + name, "b-" + name}))
		case reflect.Struct:
			if f.Type() == reflect.TypeOf(syncmeta_entity.SyncMeta{}) {
				fillEveryField(t, f, name+".")
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			f.SetUint(uint64(10 + i))
		default:
			t.Fatalf("fillEveryField: no fixture value for %s of kind %s", name, f.Kind())
		}
	}
}

func filledProfile(t *testing.T) *agent_backend_entity.EngineProfile {
	t.Helper()
	p := &agent_backend_entity.EngineProfile{}
	fillEveryField(t, reflect.ValueOf(p).Elem(), "")
	return p
}

// TestAgentBackendNilBehaviour 钉住 nil 视图：它可以被 nil 指到（解析不出配置），经 nil
// 外层指针调用提升来的方法会 panic，所以这些方法必须自己挡住 nil。
func TestAgentBackendNilBehaviour(t *testing.T) {
	var be *agent_backend_entity.AgentBackend

	assert.False(t, be.IsActive())
	assert.False(t, be.IsLocal())
	assert.False(t, be.IsRemote())
	for name, is := range map[string]func() bool{
		"builtin": be.IsBuiltin, "claudecode": be.IsClaudeCode, "codex": be.IsCodex,
		"piagent": be.IsPiAgent, "openclaw": be.IsOpenClaw, "hermes": be.IsHermes,
		"acp": be.IsACP, "antigravity": be.IsAntigravity,
	} {
		assert.False(t, is(), "%s on nil must be false", name)
	}
	assert.Nil(t, be.Kind())
	assert.Equal(t, code.AgentBackendNotFound, errorCode(t, be.Check(context.Background())))
}

// TestEngineProfileNilBehaviour 钉住 nil *EngineProfile 上的同一组语义。
func TestEngineProfileNilBehaviour(t *testing.T) {
	var p *agent_backend_entity.EngineProfile

	assert.False(t, p.IsActive())
	for name, is := range map[string]func() bool{
		"builtin": p.IsBuiltin, "claudecode": p.IsClaudeCode, "codex": p.IsCodex,
		"piagent": p.IsPiAgent, "openclaw": p.IsOpenClaw, "hermes": p.IsHermes,
		"acp": p.IsACP, "antigravity": p.IsAntigravity,
	} {
		assert.False(t, is(), "%s on nil must be false", name)
	}
	assert.Nil(t, p.Kind())
	assert.NoError(t, p.MarshalConfig())
	assert.NoError(t, p.UnmarshalConfig())
	assert.Equal(t, code.EngineProfileNotFound, errorCode(t, p.Check(context.Background())))
}

// checkCase 是一份设置外加两端各自应得的错误码。backend 侧多一个 CLI 路径输入。
type checkCase struct {
	name       string
	profile    *agent_backend_entity.EngineProfile
	cliPath    string
	wantCode   int
	wantViewIs int // 视图（带 cliPath）的错误码；0 = 与 wantCode 相同
}

func checkCases() []checkCase {
	claude := func() *agent_backend_entity.EngineProfile {
		return &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "cc"}
	}
	return []checkCase{
		{name: "空名称先于任何其它错误", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), EnvJSON: "{bad"}, wantCode: code.InvalidParameter},
		{name: "未知类型先于名称以外的错误", profile: &agent_backend_entity.EngineProfile{Type: "nope", Name: "x", EnvJSON: "{bad"}, wantCode: code.AgentBackendInvalidType},
		{name: "坏 env_json", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", EnvJSON: "{bad"}, wantCode: code.AgentBackendInvalidEnvJSON},
		{name: "保留 env 键", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", EnvJSON: `{"ANTHROPIC_API_KEY":"x"}`}, wantCode: code.AgentBackendReservedEnvKey},
		{name: "坏 model_routes", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", ModelRoutes: "{bad"}, wantCode: code.AgentBackendUnknownAlias},
		{name: "未知 alias", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", ModelRoutes: `{"GEMINI":{"providerKey":"p"}}`}, wantCode: code.AgentBackendUnknownAlias},
		{name: "坏思考力度", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", ReasoningEffort: "extreme"}, wantCode: code.AgentBackendInvalidReasoningEffort},
		{name: "坏 sandbox 在类型独有校验里", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeCodex), Name: "x", Sandbox: "nope"}, wantCode: code.AgentBackendInvalidSandbox},
		{name: "builtin 缺供应商在类型独有校验里", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), Name: "x"}, wantCode: code.AgentBackendLLMProviderRequired},
		{name: "claudecode 原生登录态合法", profile: claude(), wantCode: 0},
		{name: "builtin 不给 CLI 路径", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), Name: "x", LLMProviderKey: "k"}, cliPath: "/opt/cli", wantCode: 0, wantViewIs: code.AgentBackendCLIPathNotAllowed},
		{name: "CLI 路径先于类型独有校验", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), Name: "x"}, cliPath: "/opt/cli", wantCode: code.AgentBackendLLMProviderRequired, wantViewIs: code.AgentBackendCLIPathNotAllowed},
		{name: "CLI 路径先于思考力度", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), Name: "x", LLMProviderKey: "k", ReasoningEffort: "extreme"}, cliPath: "/opt/cli", wantCode: code.AgentBackendInvalidReasoningEffort, wantViewIs: code.AgentBackendCLIPathNotAllowed},
		{name: "模型分级先于 CLI 路径", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeBuiltin), Name: "x", LLMProviderKey: "k", ModelRoutes: `{"OPUS":{"providerKey":"p"}}`}, cliPath: "/opt/cli", wantCode: code.AgentBackendUnknownAlias, wantViewIs: code.AgentBackendUnknownAlias},
		{name: "openclaw 合法", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeOpenClaw), Name: "oc", OpenClawGatewayURL: "ws://localhost:18789", OpenClawSessionMode: agent_backend_entity.OpenClawSessionPerAgentRESession}, wantCode: 0},
		{name: "hermes 合法", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeHermes), Name: "h", HermesURL: "http://127.0.0.1:9119"}, wantCode: 0},
		{name: "acp 缺命令", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeACP), Name: "a"}, wantCode: code.InvalidParameter},
		{name: "别的类型只带 ACP 参数也不行", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", ACPArgs: []string{"--acp"}}, wantCode: code.InvalidParameter},
		{name: "acp 合法", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeACP), Name: "a", ACPCommand: "npx", ACPArgs: []string{"-y", "pkg"}}, wantCode: 0},
		{name: "piagent 拒绝 sandbox", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypePiAgent), Name: "p", Sandbox: "read-only"}, wantCode: code.InvalidParameter},
		{name: "antigravity 缺供应商", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeAntigravity), Name: "g"}, wantCode: code.AgentBackendLLMProviderRequired},
		{name: "空的 api 字段组合", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeClaudeCode), Name: "x", LLMModelKey: "m"}, wantCode: code.InvalidParameter},
		{name: "codex 合法", profile: &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeCodex), Name: "cx", Sandbox: "workspace-write", Approval: "on-request"}, wantCode: 0},
	}
}

// TestCheckSameErrorsOnProfileAndView 钉住「配置」和「它的执行视图」在同样的设置上返回
// 同一个错误、同样的顺序；CLI 路径只属于视图，它带来多出来的一条（且位置固定）。
func TestCheckSameErrorsOnProfileAndView(t *testing.T) {
	ctx := context.Background()
	for _, c := range checkCases() {
		t.Run(c.name, func(t *testing.T) {
			view := agent_backend_entity.NewAgentBackend(c.profile, "")
			require.NotNil(t, view)
			view.CLIPath = c.cliPath
			wantView := c.wantCode
			if c.wantViewIs != 0 {
				wantView = c.wantViewIs
			}
			assert.Equal(t, c.wantCode, errorCode(t, c.profile.Check(ctx)), "profile")
			assert.Equal(t, wantView, errorCode(t, view.Check(ctx)), "view")
		})
	}
}

// TestNewAgentBackend_KeepsEverySettingAndDropsRowIdentity 钉住视图的构造：设置整份带上、
// 设备是传进来的那台、CLI 路径留空、行身份（ID 与账号默认）清零，改视图不会写回配置。
func TestNewAgentBackend_KeepsEverySettingAndDropsRowIdentity(t *testing.T) {
	profile := filledProfile(t)
	snapshot := *profile

	view := agent_backend_entity.NewAgentBackend(profile, testDevice)
	require.NotNil(t, view)

	want := snapshot
	want.ID, want.IsAccountDefault = 0, false
	assert.Equal(t, agent_backend_entity.AgentBackend{EngineProfile: want, DeviceFingerprint: testDevice}, *view)

	view.ID, view.IsAccountDefault, view.Name, view.SyncID = 42, true, "changed", "changed"
	view.ACPArgs = []string{"changed"}
	assert.Equal(t, snapshot, *profile)
}

// TestAgentBackendJSONRoundTripKeepsEveryField 钉住进程内那条 JSON 通道
// （remote/runtime 的 buildRunParams / goalParams 与 protowire 的 decodeBackendJSON）：
// 后端视图每一格都能原样来回；键名是平的（不是嵌套的 EngineProfile 对象）。
func TestAgentBackendJSONRoundTripKeepsEveryField(t *testing.T) {
	view := agent_backend_entity.NewAgentBackend(filledProfile(t), testDevice)
	view.CLIPath = "/opt/claude"

	raw, err := json.Marshal(view)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"LLMModelKey":"v-LLMModelKey"`, "settings must stay flat JSON keys")
	assert.Contains(t, string(raw), `"DeviceFingerprint":"sha256:0123456789abcdef"`)
	assert.Contains(t, string(raw), `"CLIPath":"/opt/claude"`)
	assert.NotContains(t, string(raw), `"EngineProfile":`, "the embedded profile must not nest")

	var back agent_backend_entity.AgentBackend
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, *view, back)
}

// TestNewAgentBackend_NilProfile 钉住 nil 配置建不出视图。
func TestNewAgentBackend_NilProfile(t *testing.T) {
	assert.Nil(t, agent_backend_entity.NewAgentBackend(nil, testDevice))
}

// TestIsLocalRemoteFollowTheDevice 钉住「在哪台设备上」仍由视图自己回答。
func TestIsLocalRemoteFollowTheDevice(t *testing.T) {
	p := &agent_backend_entity.EngineProfile{Type: string(agent_backend_entity.TypeCodex), Name: "x", Status: consts.ACTIVE}
	assert.True(t, agent_backend_entity.NewAgentBackend(p, "").IsLocal())
	assert.False(t, agent_backend_entity.NewAgentBackend(p, "").IsRemote())
	assert.False(t, agent_backend_entity.NewAgentBackend(p, testDevice).IsLocal())
	assert.True(t, agent_backend_entity.NewAgentBackend(p, testDevice).IsRemote())
}
