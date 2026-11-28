package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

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
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider, []byte(`{"api_key":"sk-provider"}`)))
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
			`"llm_provider_key":"anthropic-main","llm_model_key":"opus","closed_at":0}`,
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
		[]byte(`{"engine":{"engine_profile_sync_id":"e","exec_constraint":{"mode":"devices","devices":["sha256:a"]}}}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindAgent,
		[]byte(`{"engine":{"engine_profile_id":7}}`)), syncwire.ErrPayloadLocalID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider,
		[]byte(`{"api_key":"sk","reach":{"mode":"devices","devices":["sha256:a"]}}`)))
	assert.ErrorIs(t, syncwire.GuardPayload(syncwire.KindAgent,
		[]byte(`{"engine":{"api_key":"sk"}}`)), syncwire.ErrPayloadCredential)
}
