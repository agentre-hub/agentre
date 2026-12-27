package syncwire_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 一台设备探到的全部情况,When 编成上报给 server 的 JSON,
// Then 每一类事实都按契约的键名出现,server 解回来的与发出的相同。
func TestDeviceFactsReport_GivenAFullReport_WhenEncoded_ThenItRoundTripsWithContractKeys(t *testing.T) {
	report := syncwire.DeviceFactsReport{
		CollectedAt: 1700000000000,
		Runtimes: []syncwire.RuntimeFact{
			{Runtime: "claudecode", Found: true, Version: "2.1.3", Path: "/usr/local/bin/claude", NativeLogin: syncwire.NativeLoginLoggedIn, NativeLoginMethod: syncwire.NativeLoginMethodClaudeAccount},
			{Runtime: "antigravity", Found: true, Version: "1.4.0", MinimumVersion: "1.5", BelowMinimum: true},
			{Runtime: "piagent"},
		},
		ACPEngines: []syncwire.ACPEngineFact{{EngineSyncID: "eng-acp", Resolvable: true}},
		ServiceEngines: []syncwire.ServiceEngineFact{
			{EngineSyncID: "eng-hermes", Runtime: "hermes", CredentialPresent: true, LastConnection: syncwire.ConnectionFailed, LastConnectionAt: 1699999999000},
			{EngineSyncID: "eng-openclaw", Runtime: "openclaw", LastConnection: syncwire.ConnectionNever},
		},
		SkillPacks: []syncwire.RuntimeSkillPacks{{Runtime: "claudecode", PackIDs: []string{"superpowers@claude-plugins-official"}}},
		LocalPaths: []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work/p1"}},
		Plugins: []syncwire.DevicePlugin{{
			SyncID: "plug-1", Key: "github", Version: "1.0.0", State: syncwire.PluginStateReady,
			Reason: "", MissingConfig: []string{"ORG"}, SecretsSet: []string{"TOKEN"}, Account: "octocat",
			Tools: []syncwire.DevicePluginTool{{Name: "create_issue", Title: "Create Issue", Description: "Create a GitHub issue", ReadOnly: false, Hidden: false}},
		}},
		Apps: []syncwire.DeviceApp{{
			ID: "app-1", Name: "Dashboard", Description: "Ops dashboard", Icon: "chart", Version: "0.1.0",
			Kind: syncwire.AppKindProgram, State: syncwire.AppStateRunning, Source: "git",
			Autostart: true, UsesAgents: true, VisitorAware: true,
			AgentAccess: &syncwire.DeviceAppAgentAccess{Enabled: true, AgentSyncIDs: []string{"agent-1"}, Pending: false},
			Entry:       "/",
			Panel:       syncwire.AppPanel{DefaultSlot: syncwire.AppPanelSlotRightBottom, Follow: true, Permissions: []string{syncwire.AppPanelFullscreen}},
			Shareable:   true,
		}},
	}

	raw, err := json.Marshal(report)
	require.NoError(t, err)

	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &keys))
	for _, key := range []string{"collected_at", "runtimes", "acp_engines", "service_engines", "skill_packs", "local_paths", "plugins", "apps"} {
		assert.Contains(t, keys, key)
	}
	assert.Contains(t, string(raw), `"secrets_set":["TOKEN"]`)
	assert.Contains(t, string(raw), `"agent_access":{"enabled":true,"agent_sync_ids":["agent-1"]}`)
	assert.Contains(t, string(raw), `"panel":{"default_slot":"rightBottom","follow":true,"permissions":["fullscreen"]},"shareable":true`)
	assert.Contains(t, string(raw), `"native_login":"loggedIn","native_login_method":"claudeAccount"`)
	assert.Contains(t, string(raw), `{"runtime":"piagent","found":false,"below_minimum":false}`) // 没有登录态与方式时两个键都不出现
	assert.Contains(t, string(raw), `"below_minimum":true`)
	assert.Contains(t, string(raw), `"credential_present":true`)
	assert.Contains(t, string(raw), `"last_connection":"failed","last_connection_at":1699999999000`)
	assert.Contains(t, string(raw), `"last_connection":"never"`)

	var back syncwire.DeviceFactsReport
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, report, back)
}

// 上报的去处是一个固定路径:server 那一侧照这个常量挂路由,两边不各写一份字面量。
func TestDeviceFactsReport_EndpointIsAVersionedServerPath(t *testing.T) {
	assert.Equal(t, "/v1/devices/facts", syncwire.PathDeviceFacts)
}

// 上次连接的三个取值是契约里的字面量:server 与控制台按它们显示。
func TestDeviceFactsReport_LastConnectionVocabulary(t *testing.T) {
	assert.Equal(t, "succeeded", syncwire.ConnectionSucceeded)
	assert.Equal(t, "failed", syncwire.ConnectionFailed)
	assert.Equal(t, "never", syncwire.ConnectionNever)
}

// 登录态的三个取值是契约里的字面量:设备报上来的值原样交给派发函数与界面。
func TestDeviceFactsReport_NativeLoginVocabulary(t *testing.T) {
	assert.Equal(t, "loggedIn", syncwire.NativeLoginLoggedIn)
	assert.Equal(t, "loggedOut", syncwire.NativeLoginLoggedOut)
	assert.Equal(t, "unknown", syncwire.NativeLoginUnknown)
}

// 「已登录 · <方式>」的方式是封闭的一套词:server 原样存、两个宿主按它出文案。它说的是
// 用哪种账号登录,从不是凭据本身。
func TestDeviceFactsReport_NativeLoginMethodVocabulary(t *testing.T) {
	assert.Equal(t, "claudeAccount", syncwire.NativeLoginMethodClaudeAccount)
	assert.Equal(t, "chatgpt", syncwire.NativeLoginMethodChatGPT)
	assert.Equal(t, "apiKey", syncwire.NativeLoginMethodAPIKey)
}

// 插件与应用的设备状态、应用种类是闭合词表，两端按字面量通信。
func TestDeviceFactsReport_PluginAndAppVocabulary(t *testing.T) {
	assert.Equal(t, "ready", syncwire.PluginStateReady)
	assert.Equal(t, "needs_config", syncwire.PluginStateNeedsConfig)
	assert.Equal(t, "needs_login", syncwire.PluginStateNeedsLogin)
	assert.Equal(t, "missing_runtime", syncwire.PluginStateMissingRuntime)
	assert.Equal(t, "failed", syncwire.PluginStateFailed)
	assert.Equal(t, "stopped", syncwire.PluginStateStopped)

	assert.Equal(t, "running", syncwire.AppStateRunning)
	assert.Equal(t, "starting", syncwire.AppStateStarting)
	assert.Equal(t, "stopped", syncwire.AppStateStopped)
	assert.Equal(t, "failed", syncwire.AppStateFailed)

	assert.Equal(t, "program", syncwire.AppKindProgram)
	assert.Equal(t, "web", syncwire.AppKindWeb)
}

// secretWords 是「名字在说它装着一枚秘密」的词根(归一化后的子串)。
var secretWords = []string{"apikey", "token", "secret", "password", "passwd", "credential", "cookie", "privatekey", "bearer", "env", "auth"}

// Given 设备情况上报会发给 server 并按设备持久化、在控制台与其它桌面端上展示,
// When 有人往上报结构里加一个字段,
// Then 名字像秘密的字段只能是布尔值(只说「有没有」),且整棵结构里没有 map ——
// 一个字符串 / 字节 / 任意值字段叫 token / env / credential,或一张自由键值表,
// 就是一条把凭据、token 或环境变量值带出设备的通路(规格「上报的内容」最后一句)。
func TestDeviceFactsReport_GivenEveryField_ThenNoneIsSecretShaped(t *testing.T) {
	assert.Empty(t, secretShapedFields(reflect.TypeOf(syncwire.DeviceFactsReport{}), "DeviceFactsReport"))
}

// 守卫本身要能红:一个装着 token 字符串的结构、map 或任意非豁免的 secrets_set 都必须被它认出来,
// 否则上面那条全绿只说明守卫是瞎的。
func TestDeviceFactsGuard_GivenASecretCarryingShape_ThenItIsFlagged(t *testing.T) {
	type leaky struct {
		Runtime       string            `json:"runtime"`
		Token         string            `json:"gateway_token"`
		Env           map[string]string `json:"env"`
		SecretsMap    map[string]string `json:"secrets_set"`
		SecretValue   string            `json:"secret_value"`
		OtherKeyNames []string          `json:"secrets_names"`
		HasAuth       bool              `json:"has_auth"`
	}
	flagged := secretShapedFields(reflect.TypeOf(leaky{}), "leaky")
	assert.Contains(t, flagged, "leaky.gateway_token")
	assert.Contains(t, flagged, "leaky.env")
	assert.Contains(t, flagged, "leaky.secrets_set")
	assert.Contains(t, flagged, "leaky.secret_value")
	assert.Contains(t, flagged, "leaky.secrets_names")
	assert.NotContains(t, flagged, "leaky.has_auth")
	assert.NotContains(t, flagged, "leaky.runtime")
}

// isAllowedSecretKeyNameList 仅对 DevicePlugin.SecretsSet（[]string）放行：它只上报
// 这台设备上哪些密钥键名已存有值，不包含任何密钥值；改成 map 或 string 或放到别的
// 结构体上都会被守卫拒绝。
func isAllowedSecretKeyNameList(owner reflect.Type, field reflect.StructField) bool {
	return owner == reflect.TypeOf(syncwire.DevicePlugin{}) &&
		field.Name == "SecretsSet" &&
		field.Type == reflect.TypeOf([]string(nil))
}

// secretShapedFields 列出结构树里每一个「名字像秘密却不是布尔」的字段与每一个 map 字段。
// 字段的 JSON 键名与 Go 名都要看:两者任一在说「秘密」都算。
func secretShapedFields(root reflect.Type, rootPath string) []string {
	var flagged []string
	seen := map[reflect.Type]bool{}
	var walk func(typ reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			field := typ.Field(i)
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "" {
				name = field.Name
			}
			fieldPath := path + "." + name
			if field.Type.Kind() == reflect.Map {
				flagged = append(flagged, fieldPath)
				continue
			}
			if isAllowedSecretKeyNameList(typ, field) {
				continue
			}
			if field.Type.Kind() != reflect.Bool && (namesSecret(name) || namesSecret(field.Name)) {
				flagged = append(flagged, fieldPath)
			}
			walk(field.Type, fieldPath)
		}
	}
	walk(root, rootPath)
	return flagged
}

func namesSecret(name string) bool {
	norm := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
	for _, word := range secretWords {
		if strings.Contains(norm, word) {
			return true
		}
	}
	return false
}

func TestDeviceFactsRead_PathsAndResponseContract(t *testing.T) {
	assert.Equal(t, "/v1/devices/facts", syncwire.PathDeviceFactsList)
	assert.Equal(t, "/v1/devices/42/facts", syncwire.PathDeviceFactsOf(42))

	list := syncwire.DeviceFactsList{Devices: []syncwire.DeviceFactsEntry{{
		DeviceID: 7, Fingerprint: "sha256:box", Name: "box", Kind: "agentred",
		DeviceFactsResponse: syncwire.DeviceFactsResponse{Reported: true, ReportedAt: 1800, Report: &syncwire.DeviceFactsReport{CollectedAt: 1700}},
	}, {DeviceID: 8, Fingerprint: "sha256:new", Kind: "desktop"}}}
	raw, err := json.Marshal(list)
	require.NoError(t, err)
	var generic map[string]any
	require.NoError(t, json.Unmarshal(raw, &generic))
	first := generic["devices"].([]any)[0].(map[string]any)
	for _, key := range []string{"device_id", "fingerprint", "name", "kind", "reported", "reported_at", "report"} {
		assert.Contains(t, first, key)
	}

	one, err := json.Marshal(syncwire.DeviceFactsResponse{Reported: true, ReportedAt: 5, Report: &syncwire.DeviceFactsReport{}})
	require.NoError(t, err)
	assert.Contains(t, string(one), `"reported":true`)
	assert.Contains(t, string(one), `"report":`)

	assert.Empty(t, secretShapedFields(reflect.TypeOf(syncwire.DeviceFactsList{}), "DeviceFactsList"))
}
