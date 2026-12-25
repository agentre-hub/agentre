package syncwire_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 守卫的签名是契约的一部分:kind 不可省略 —— 唯一可携带 API Key 的 llm_provider
// 靠它与所有其它对象分开。
var _ func(string, []byte) error = syncwire.GuardPayload

// TestGuardPayload_RejectsLocalAutoIncrementIDs R2 的守卫断言：载荷里不出现任何
// 本地自增 ID——「键名以 id 结尾、取值是数字」这个形状只可能是本机主键。
func TestGuardPayload_RejectsLocalAutoIncrementIDs(t *testing.T) {
	for _, payload := range []string{
		`{"name":"x","parent_id":7}`,
		`{"name":"x","agentBackendId":7}`,
		`{"targets":[{"agent-backend-id":7}]}`,
		`{"nested":{"department_id":1}}`,
	} {
		assert.ErrorIs(t, syncwire.GuardPayload("", []byte(payload)), syncwire.ErrPayloadLocalID, payload)
	}
}

// TestGuardPayload_AllowsStringReferences 跨机引用一律是字符串：同步标识、指纹、
// provider_key、model_key，它们照常放行。model_key 是 2026-08-11 LLM Provider
// 多模型契约新增的稳定模型引用（Provider / Models 与 API Key 均不进入账号同步，
// 业务对象只携带 provider_key / model_key 字符串），归一化后是 modelkey，不落进
// apikey / provider / *id 任何一条守卫。
func TestGuardPayload_AllowsStringReferences(t *testing.T) {
	for _, payload := range []string{
		`{"name":"x","parent_sync_id":"01ARZ3ND"}`,
		`{"provider_key":"anthropic-main"}`,
		`{"provider_key":"anthropic-main","model_key":"anthropic-opus-01"}`,
		`{"modelKey":"anthropic-opus-01"}`,
		`{"agent_sync_id":"a","backend_sync_id":"b","sort_order":2}`,
		`{}`,
		``,
	} {
		assert.NoError(t, syncwire.GuardPayload("", []byte(payload)), payload)
	}
}

// TestGuardPayload_RejectsCredentialsAndProviderRows llm_providers 整表（含 APIKey）
// 不出本机（决策 6）：跨机只传 provider_key 这个字符串键。
func TestGuardPayload_RejectsCredentialsAndProviderRows(t *testing.T) {
	assert.ErrorIs(t, syncwire.GuardPayload("", []byte(`{"api_key":"sk-x"}`)), syncwire.ErrPayloadCredential)
	assert.ErrorIs(t, syncwire.GuardPayload("", []byte(`{"apiKey":"sk-x"}`)), syncwire.ErrPayloadCredential)
	assert.ErrorIs(t, syncwire.GuardPayload("", []byte(`{"provider":{"api_key":"sk-x"}}`)), syncwire.ErrPayloadCredential)
	assert.ErrorIs(t, syncwire.GuardPayload("", []byte(`{"providers":[{"name":"p"}]}`)), syncwire.ErrPayloadCredential)
}

// TestGuardPayload_GivenProviderKind_AllowsAPIKey kind 是守卫唯一的分档依据：
// provider 自己的 API Key 随账号同步，同一个键在别的任何 kind 上都是禁的；
// engine_profile 的 cli_path 同理，那是本机路径。
func TestGuardPayload_GivenProviderKind_AllowsAPIKey(t *testing.T) {
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider, []byte(`{"api_key":"sk-provider","reach":{"mode":"any"}}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindEngineProfile, []byte(`{"cli_path":"/usr/local/bin/claude"}`)), syncwire.ErrPayloadCredential)
}

// TestGuardPayload_RejectsAvatarContent R16a 的守卫断言：同步载荷里只出现头像
// 的内容哈希，正文（avatar_data_url）一律不得出现，不管值是 data URL 还是别的。
func TestGuardPayload_RejectsAvatarContent(t *testing.T) {
	for _, payload := range []string{
		`{"name":"x","avatar_data_url":"data:image/png;base64,AAAA"}`,
		`{"avatarDataUrl":"data:image/png;base64,AAAA"}`,
	} {
		assert.ErrorIs(t, syncwire.GuardPayload("", []byte(payload)), syncwire.ErrPayloadAvatarContent, payload)
	}
	// avatar_hash 是允许的：它是内容哈希这个字符串引用，不是正文。
	assert.NoError(t, syncwire.GuardPayload("", []byte(`{"avatar_hash":"deadbeef"}`)))
}

// TestGuardPayload_RejectsNonObject 载荷必须是一个 JSON 对象。
func TestGuardPayload_RejectsNonObject(t *testing.T) {
	assert.ErrorIs(t, syncwire.GuardPayload("", []byte(`[1,2]`)), syncwire.ErrPayloadNotObject)
	assert.Error(t, syncwire.GuardPayload("", []byte(`{`)))
}

// TestGuardPayload_TheSharedVectors 这张表是两个宿主唯一的那一份测试向量。
//
// 最后一条是刻意的**反向**断言：env_json 是用户自填的透传环境变量表，按设计随
// backend 明文过机，守卫不看 JSON 字符串内部。守卫的注释不承诺它会被过滤，这条测试
// 把「不过滤」钉死，免得日后有人照着注释误以为凭据一定进不了同步载荷。
func TestGuardPayload_TheSharedVectors(t *testing.T) {
	rejected := []string{
		`{"parent_id":7}`,
		`{"agentBackendId":7}`,
		`{"targets":[{"agent-backend-id":7}]}`,
		`{"nested":{"department_id":1}}`,
		`{"api_key":"sk-x"}`,
		`{"apiKey":"sk-x"}`,
		`{"provider":{"api_key":"sk-x"}}`,
		`{"providers":[{"name":"p"}]}`,
		`{"avatar_data_url":"data:image/png;base64,AAAA"}`,
		`{"avatarDataUrl":"data:image/png;base64,AAAA"}`,
	}
	accepted := []string{
		`{"name":"x","parent_sync_id":"01ARZ3ND"}`,
		`{"provider_key":"anthropic-main"}`,
		`{"agent_sync_id":"a","backend_sync_id":"b","sort_order":2}`,
		`{"avatar_hash":"deadbeef"}`,
		`{}`,
		``,
		`{"env_json":"{\"MY_TOKEN\":\"secret\"}"}`,
	}
	for _, payload := range rejected {
		assert.Error(t, syncwire.GuardPayload("", []byte(payload)), payload)
	}
	for _, payload := range accepted {
		assert.NoError(t, syncwire.GuardPayload("", []byte(payload)), payload)
	}
}

// TestGuardPayload_GivenTheBoardPayloads_PassesEveryOne 看板并入同步组后新增的
// 三种载荷（规格「数据与迁移 › 同步（跨仓）」的载荷形状表）逐个过守卫：跨机引用
// 一律是 *_sync_id 字符串，没有一个键以 id 结尾配数字值。
func TestGuardPayload_GivenTheBoardPayloads_PassesEveryOne(t *testing.T) {
	for kind, payload := range map[string]string{
		syncwire.KindLabel: `{"name":"bug","tone":"red","status":1}`,
		syncwire.KindIssue: `{"title":"t","description":"d","stage":"doing","position":1.5,` +
			`"project_sync_id":"p","agent_sync_id":"a","engine_profile_sync_id":"e",` +
			`"llm_provider_key":"anthropic-main","llm_model_key":"opus","closed_at":0,` +
			`"device_fingerprint":""}`,
		syncwire.KindIssueLabel: `{"issue_sync_id":"i","label_sync_id":"l"}`,
	} {
		assert.NoError(t, syncwire.GuardPayload(kind, []byte(payload)), kind)
	}
}

// TestGuardPayload_GivenABoardPayloadCarryingALocalID_Rejects 反向断言：任务载荷
// 里塞一个本机自增项目 ID 必须被拒——它在别的机器上指向完全不同的项目。
func TestGuardPayload_GivenABoardPayloadCarryingALocalID_Rejects(t *testing.T) {
	for _, payload := range []string{
		`{"title":"t","project_id":42}`,
		`{"title":"t","assignee_agent_id":42}`,
		`{"issue_id":1,"label_id":2}`,
	} {
		assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindIssue, []byte(payload)),
			syncwire.ErrPayloadLocalID, payload)
	}
}

// TestGuardPayload_GivenTheEngineAndDevicePayloads_PassesOnlyWithoutKeysOrLocalPaths
// 引擎配置不带设备，所以也不带 CLI 路径（路径是每设备覆盖，自成 device_cli_path）；
// 凭据只属于 llm_provider。新载荷里的引用全是同步标识 / 指纹字符串。
func TestGuardPayload_GivenTheEngineAndDevicePayloads_PassesOnlyWithoutKeysOrLocalPaths(t *testing.T) {
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindEngineProfile,
		[]byte(`{"type":"codex","name":"n","provider_key":"p","model_key":"m","config":{},"account_default":true}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindEngineProfile,
		[]byte(`{"cli_path":"/usr/local/bin/codex"}`)), syncwire.ErrPayloadCredential)
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindEngineProfile,
		[]byte(`{"api_key":"sk-x"}`)), syncwire.ErrPayloadCredential)

	assert.NoError(t, syncwire.GuardPayload(syncwire.KindDeviceCLIPath, []byte(`{"cli_path":"/opt/claude"}`)))
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindDevicePref, []byte(`{"labels":["gpu"],"sort_order":1}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindDevicePref, []byte(`{"api_key":"sk-x"}`)), syncwire.ErrPayloadCredential)

	assert.NoError(t, syncwire.GuardPayload(syncwire.KindAgent,
		[]byte(`{"memory_enabled":false,"engine":{"engine_profile_sync_id":"e","exec_constraint":{"mode":"devices","devices":["sha256:a"]}}}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindAgent,
		[]byte(`{"memory_enabled":false,"engine":{"engine_profile_id":7}}`)), syncwire.ErrPayloadLocalID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider,
		[]byte(`{"api_key":"sk","reach":{"mode":"devices","devices":["sha256:a"]}}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindAgent,
		[]byte(`{"engine":{"api_key":"sk"}}`)), syncwire.ErrPayloadCredential)
}

// TestGuardPayload_GivenAnAutomationSecretEnvValue_ThenRejected 密钥类环境变量的值只
// 存在执行设备上（规格硬不变量）：下行载荷可以带键与「是否密钥」，但密钥项一旦
// 带上了值，这一个载荷就带着一段本就不该离开执行设备的凭据。守卫是最后一道防线
// ——桌面端上行前与 server 落库前跑的是同一份实现。
func TestGuardPayload_GivenAnAutomationSecretEnvValue_ThenRejected(t *testing.T) {
	for _, payload := range []string{
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"source_env":[{"key":"TOKEN","value":"sk-live","secret":true}]}`,
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"source_env":[{"key":"A","value":"x","secret":true},{"key":"B","value":"y","secret":false}]}`,
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"sourceEnv":[{"key":"TOKEN","value":"sk-live","secret":true}]}`,
	} {
		assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindAutomation, []byte(payload)),
			syncwire.ErrPayloadSecretValue, payload)
	}
	for _, payload := range []string{
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"source_env":[{"key":"TOKEN","secret":true}]}`,
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"source_env":[{"key":"TOKEN","value":"","secret":true}]}`,
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":"",` +
			`"source_env":[{"key":"REGION","value":"us-east-1","secret":false}]}`,
		`{"enabled":false,"schedule_enabled":false,"schedule_timezone":"UTC","webhook_enabled":false,` +
			`"source_enabled":false,"execution_device_fingerprint":"","session_device_fingerprint":""}`,
	} {
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindAutomation, []byte(payload)), payload)
	}
}

// requiredPayloadFieldCases 是「哪些字段是必填」的唯一测试表：每个 kind 一份所有
// 必填字段明确为空的最小载荷，以及一份带真实取值的载荷。缺失、JSON null、明确空值、
// 有值四种情形由同一张表驱动。
type requiredPayloadFieldCase struct {
	kind   string
	empty  map[string]any
	values map[string]any
}

func requiredPayloadFieldCases() []requiredPayloadFieldCase {
	return []requiredPayloadFieldCase{
		{
			kind:   syncwire.KindProject,
			empty:  map[string]any{"default_device_fingerprint": ""},
			values: map[string]any{"default_device_fingerprint": "sha256:dev-a"},
		},
		{
			kind:   syncwire.KindDepartment,
			empty:  map[string]any{"default_engine_profile_sync_id": ""},
			values: map[string]any{"default_engine_profile_sync_id": "engine-1"},
		},
		{
			kind: syncwire.KindAgent,
			empty: map[string]any{
				"memory_enabled": false,
				"engine":         map[string]any{"exec_constraint": map[string]any{"mode": "any"}},
			},
			values: map[string]any{
				"memory_enabled": true,
				"engine": map[string]any{
					"engine_profile_sync_id": "engine-1",
					"exec_constraint":        map[string]any{"mode": "any"},
				},
			},
		},
		{
			kind:   syncwire.KindIssue,
			empty:  map[string]any{"device_fingerprint": ""},
			values: map[string]any{"device_fingerprint": "sha256:dev-a"},
		},
		{
			kind:   syncwire.KindLLMProvider,
			empty:  map[string]any{"reach": map[string]any{"mode": "any"}},
			values: map[string]any{"reach": map[string]any{"mode": "devices", "devices": []string{"sha256:dev-a"}}},
		},
		{
			// 未绑定供应商是明写的空串；0 元也是合法的价格。
			kind:   syncwire.KindModelPrice,
			empty:  map[string]any{"provider_key": "", "name": "", "input": 0, "output": 0},
			values: map[string]any{"provider_key": "relay", "name": "glm-5.4", "input": 1.5, "output": 6},
		},
		{
			kind: syncwire.KindReview,
			empty: map[string]any{
				"project_sync_id": "",
				"status":          "",
			},
			values: map[string]any{
				"project_sync_id": "proj-1",
				"status":          "pending",
			},
		},
		{
			kind: syncwire.KindReviewActivity,
			empty: map[string]any{
				"review_sync_id": "",
				"kind":           "",
			},
			values: map[string]any{
				"review_sync_id": "rev-1",
				"kind":           "created",
			},
		},
		{
			kind: syncwire.KindReviewThread,
			empty: map[string]any{
				"review_sync_id": "",
				"anchor":         "",
			},
			values: map[string]any{
				"review_sync_id": "rev-1",
				"anchor":         "code",
			},
		},
		{
			kind: syncwire.KindReviewComment,
			empty: map[string]any{
				"review_sync_id": "",
			},
			values: map[string]any{
				"review_sync_id": "rev-1",
			},
		},
		{
			kind: syncwire.KindReviewMark,
			empty: map[string]any{
				"review_sync_id": "",
				"item_id":        "",
			},
			values: map[string]any{
				"review_sync_id": "rev-1",
				"item_id":        "item-1",
			},
		},
		{
			kind: syncwire.KindAutomation,
			empty: map[string]any{
				"enabled":                      false,
				"schedule_enabled":             false,
				"schedule_timezone":            "",
				"webhook_enabled":              false,
				"source_enabled":               false,
				"execution_device_fingerprint": "",
				"session_device_fingerprint":   "",
			},
			values: map[string]any{
				"enabled":                      true,
				"schedule_enabled":             true,
				"schedule_timezone":            "Asia/Shanghai",
				"webhook_enabled":              true,
				"source_enabled":               true,
				"execution_device_fingerprint": "sha256:dev-a",
				"session_device_fingerprint":   "sha256:dev-b",
			},
		},
	}
}

func marshalPayloadCase(t *testing.T, v map[string]any) []byte {
	t.Helper()
	encoded, err := json.Marshal(v)
	require.NoError(t, err)
	return encoded
}

func clonePayloadCase(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// TestGuardPayload_GivenARequiredField_ThenOnlyAnExplicitValuePasses 必填字段按原始
// JSON 的键判断：缺失与 JSON null 都算没带，明确空串 / false 是合法的取值。
// 错误必须点名 kind 与字段，且不带载荷里的任何值。
func TestGuardPayload_GivenARequiredField_ThenOnlyAnExplicitValuePasses(t *testing.T) {
	for _, c := range requiredPayloadFieldCases() {
		for field := range c.empty {
			t.Run(c.kind+"/"+field+"/missing", func(t *testing.T) {
				payload := clonePayloadCase(c.empty)
				delete(payload, field)
				err := syncwire.GuardPayload(c.kind, marshalPayloadCase(t, payload))
				assertRequiredFieldError(t, err, c.kind, field)
			})
			t.Run(c.kind+"/"+field+"/null", func(t *testing.T) {
				payload := clonePayloadCase(c.empty)
				payload[field] = nil
				err := syncwire.GuardPayload(c.kind, marshalPayloadCase(t, payload))
				assertRequiredFieldError(t, err, c.kind, field)
			})
			t.Run(c.kind+"/"+field+"/explicit-empty", func(t *testing.T) {
				assert.NoError(t, syncwire.GuardPayload(c.kind, marshalPayloadCase(t, c.empty)))
			})
		}
		t.Run(c.kind+"/explicit-value", func(t *testing.T) {
			payload := clonePayloadCase(c.empty)
			for k, v := range c.values {
				payload[k] = v
			}
			assert.NoError(t, syncwire.GuardPayload(c.kind, marshalPayloadCase(t, payload)))
		})
	}
}

func assertRequiredFieldError(t *testing.T, err error, kind, field string) {
	t.Helper()
	var missing *syncwire.MissingPayloadFieldError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, kind, missing.Kind)
	assert.Equal(t, field, missing.Field)
	assert.ErrorIs(t, err, syncwire.ErrPayloadMissingField)
	assert.Contains(t, err.Error(), kind)
	assert.Contains(t, err.Error(), field)
	assert.NotContains(t, err.Error(), "sha256")
	assert.NotContains(t, err.Error(), "engine-1")
}

// 嵌套的模式键决定放不放宽：缺了会被读成零值，所以与顶层字段一样必须在场。
func TestGuardPayload_GivenAMissingNestedMode_ThenRejected(t *testing.T) {
	for _, tc := range []struct{ name, kind, payload, field string }{
		{"empty reach", syncwire.KindLLMProvider, `{"reach":{}}`, "reach.mode"},
		{"reach without mode", syncwire.KindLLMProvider, `{"reach":{"devices":["sha256:a"]}}`, "reach.mode"},
		{"null reach mode", syncwire.KindLLMProvider, `{"reach":{"mode":null}}`, "reach.mode"},
		{"reach is not an object", syncwire.KindLLMProvider, `{"reach":"any"}`, "reach.mode"},
		{"empty engine", syncwire.KindAgent, `{"memory_enabled":true,"engine":{}}`, "engine.exec_constraint.mode"},
		{"empty constraint", syncwire.KindAgent, `{"memory_enabled":true,"engine":{"exec_constraint":{}}}`, "engine.exec_constraint.mode"},
		{"null constraint", syncwire.KindAgent, `{"memory_enabled":true,"engine":{"exec_constraint":null}}`, "engine.exec_constraint.mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertRequiredFieldError(t, syncwire.GuardPayload(tc.kind, []byte(tc.payload)), tc.kind, tc.field)
			assertRequiredFieldError(t, syncwire.RequirePayloadFields(tc.kind, []byte(tc.payload)), tc.kind, tc.field)
		})
	}
}

// 有效条目（非墓碑）没有正文 = 必填字段全缺；没有必填字段的 kind 不受影响。
func TestRequirePayloadFields_GivenAnEmptyLivePayload_ThenRequiredFieldsAreMissing(t *testing.T) {
	for _, c := range requiredPayloadFieldCases() {
		var missing *syncwire.MissingPayloadFieldError
		require.ErrorAs(t, syncwire.RequirePayloadFields(c.kind, nil), &missing, c.kind)
		assert.Equal(t, c.kind, missing.Kind)
	}
	assert.NoError(t, syncwire.RequirePayloadFields(syncwire.KindLabel, nil))
}

// 键名黑名单只管上行：落地前只问必填字段在不在。
func TestRequirePayloadFields_DoesNotApplyTheUplinkDenyList(t *testing.T) {
	payload := []byte(`{"default_device_fingerprint":"","api_key":"sk"}`)
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindProject, payload), syncwire.ErrPayloadCredential)
	assert.NoError(t, syncwire.RequirePayloadFields(syncwire.KindProject, payload))
}

// Given kind=plugin 的同步载荷，When config 包含清单标为 secret 的键或未在清单声明的键，
// Then 守卫拒绝该条；合法的非密钥声明键（含与黑名单同名但显式声明为非密钥的键）放行，
// 而 config 之外的 api_key 与其他 kind 的旧黑名单保持严格不变。
func TestGuardPayload_GivenPluginConfig_ThenEnforcesManifestSecretAndDeclaredKeys(t *testing.T) {
	manifest := `{"config":[{"key":"TOKEN","secret":true},{"key":"API_KEY","secret":true},{"key":"BASE_URL","secret":false},{"key":"api_key","secret":false}]}`

	t.Run("non-secret declared config passes", func(t *testing.T) {
		payload := []byte(`{"key":"demo","manifest":` + manifest + `,"config":{"BASE_URL":"https://example.com"}}`)
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, payload))
	})

	t.Run("declared non-secret key named api_key in plugin config passes", func(t *testing.T) {
		payload := []byte(`{"key":"demo","manifest":` + manifest + `,"config":{"api_key":"public-header-name"}}`)
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, payload))
	})

	t.Run("secret declared config key is rejected", func(t *testing.T) {
		for _, key := range []string{"TOKEN", "API_KEY"} {
			payload := []byte(`{"key":"demo","manifest":` + manifest + `,"config":{"` + key + `":"secret-val"}}`)
			err := syncwire.GuardPayload(syncwire.KindPlugin, payload)
			assert.ErrorIs(t, err, syncwire.ErrPayloadCredential, key)
			assert.NotContains(t, err.Error(), "secret-val")
		}
	})

	t.Run("undeclared config key is rejected", func(t *testing.T) {
		payload := []byte(`{"key":"demo","manifest":` + manifest + `,"config":{"EXTRA_KEY":"value"}}`)
		err := syncwire.GuardPayload(syncwire.KindPlugin, payload)
		assert.ErrorIs(t, err, syncwire.ErrPayloadPluginUndeclaredConfig)
		assert.NotContains(t, err.Error(), "value")
	})

	t.Run("config without manifest is rejected when non-empty", func(t *testing.T) {
		payload := []byte(`{"key":"demo","config":{"BASE_URL":"https://example.com"}}`)
		assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindPlugin, payload), syncwire.ErrPayloadPluginUndeclaredConfig)
	})

	t.Run("empty or omitted config passes", func(t *testing.T) {
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, []byte(`{"key":"demo","manifest":`+manifest+`}`)))
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, []byte(`{"key":"demo","manifest":`+manifest+`,"config":{}}`)))
	})

	t.Run("non-object config is rejected", func(t *testing.T) {
		payload := []byte(`{"key":"demo","manifest":` + manifest + `,"config":["bad"]}`)
		assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindPlugin, payload), syncwire.ErrPayloadNotObject)
	})

	t.Run("api_key outside plugin config is still rejected", func(t *testing.T) {
		payload := []byte(`{"key":"demo","api_key":"sk-leak","manifest":` + manifest + `}`)
		assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindPlugin, payload), syncwire.ErrPayloadCredential)
	})
}

// Given kind=web_app 的同步载荷，When html 超过 1 MiB，Then 守卫以具名错误拒绝；
// 恰好等于 1 MiB 时放行。
func TestGuardPayload_GivenWebAppHTMLSize_ThenEnforcesOneMiBLimit(t *testing.T) {
	atLimit, err := json.Marshal(syncwire.WebAppPayload{
		Name:  "ok",
		HTML:  strings.Repeat("a", syncwire.MaxWebAppHTMLBytes),
		Panel: syncwire.DefaultAppPanel(),
	})
	require.NoError(t, err)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindWebApp, atLimit))

	overLimit, err := json.Marshal(syncwire.WebAppPayload{
		Name: "too-big",
		HTML: strings.Repeat("a", syncwire.MaxWebAppHTMLBytes+1),
	})
	require.NoError(t, err)
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindWebApp, overLimit), syncwire.ErrPayloadWebAppHTMLTooLarge)
}

// Given kind=web_app 的同步载荷没有 panel 与 shareable，When 过守卫并解码，Then 收下，两项取
// 清单没写时的默认值；面板一旦写了就要写全，免得缺的那一项被当成别的意思。
func TestGuardPayload_GivenWebAppWithoutPanelOrShareable_ThenTheManifestDefaultsApply(t *testing.T) {
	for _, payload := range []string{`{"name":"x","html":""}`, `{"name":"x","html":"","panel":null,"shareable":null}`} {
		require.NoError(t, syncwire.GuardPayload(syncwire.KindWebApp, []byte(payload)))
		var got syncwire.WebAppPayload
		require.NoError(t, json.Unmarshal([]byte(payload), &got))
		assert.Equal(t, syncwire.WebAppPayload{Name: "x", Panel: syncwire.DefaultAppPanel(), Shareable: true}, got)
	}
	for payload, field := range map[string]string{
		`{"panel":{}}`:                                  "panel.default_slot",
		`{"panel":{"follow":true}}`:                     "panel.default_slot",
		`{"panel":{"default_slot":"rightTop"}}`:         "panel.follow",
		`{"panel":{"default_slot":null,"follow":true}}`: "panel.default_slot",
	} {
		assertRequiredFieldError(t, syncwire.GuardPayload(syncwire.KindWebApp, []byte(payload)), syncwire.KindWebApp, field)
	}
}

// shareable:false 必须显式上线，解码后还是 false。
func TestWebAppPayload_ShareableFalseSurvivesTheRoundTrip(t *testing.T) {
	raw, err := json.Marshal(syncwire.WebAppPayload{Name: "x", Panel: syncwire.DefaultAppPanel()})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"shareable":false`)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindWebApp, raw))
	got := syncwire.WebAppPayload{Shareable: true}
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.False(t, got.Shareable)
}

func TestGuardPayload_GivenWebAppShareableOfAnotherType_ThenRejected(t *testing.T) {
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindWebApp, []byte(`{"shareable":"false"}`)), syncwire.ErrPayloadInvalidValue)
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindWebApp, []byte(`{"panel":["fullscreen"]}`)), syncwire.ErrPayloadInvalidValue)
}

// Given kind=web_app 的同步载荷，When 面板的位置或浏览器权限不在词表里，Then 守卫拒绝：
// 这两个值会决定别的设备与控制台给这个页面开什么权限。
func TestGuardPayload_GivenWebAppPanelValues_ThenOnlyTheVocabularyPasses(t *testing.T) {
	for panel, ok := range map[string]bool{
		`{"default_slot":"bottomRight","follow":true,"permissions":["clipboard-read","clipboard-write","fullscreen"]}`: true,
		`{"default_slot":"rightTop","follow":true,"permissions":[]}`:                                                   true,
		`{"default_slot":"left","follow":true}`:                                                                        false,
		`{"default_slot":"","follow":true}`:                                                                            false,
		`{"default_slot":"rightTop","follow":"true"}`:                                                                  false,
		`{"default_slot":1,"follow":true}`:                                                                             false,
		`{"default_slot":"rightTop","follow":true,"permissions":["fullscreen","camera"]}`:                              false,
		`{"default_slot":"rightTop","follow":true,"permissions":[1]}`:                                                  false,
		`{"default_slot":"rightTop","follow":true,"permissions":"fullscreen"}`:                                         false,
	} {
		err := syncwire.GuardPayload(syncwire.KindWebApp, []byte(`{"name":"x","html":"","shareable":true,"panel":`+panel+`}`))
		if ok {
			assert.NoError(t, err, panel)
		} else {
			assert.ErrorIs(t, err, syncwire.ErrPayloadInvalidValue, panel)
		}
	}
}
