package syncwire_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// apiKeyUnderTest 是 llm_provider 那份用例里的 API Key 取值。取成常量只是为了让
// gosec 的硬编码凭据扫描别在这份契约向量上误报。
const apiKeyUnderTest = "provider-secret-under-test"

// payloadCase 是一种同步对象的载荷契约:一份**每个字段都非零**的取值,以及它与它的
// 零值分别编出来的 JSON。
//
// 两份 golden 各钉一件事,缺一不可:
//
//   - full 钉住**键名与次序**。这些键名是活的线上载荷 —— 它们已经躺在真实账号的
//     sync_objects.payload 里,server 的读路径按键名取值。改一个键名不会有任何编译
//     错误,只会让那一列在每一端静默变空。
//   - zero 钉住 **omitempty 的有无**。omitempty 决定「这个字段没值」在线上是「键不
//     在」还是「键在、值是零」,两者对接收端不是同一件事;PushItem.Payload 少一个
//     omitempty 就把出站队列永久堵死(见 syncwire_test.go 的第一条),那个坑同样能
//     装回到任何一个载荷字段上。
type payloadCase struct {
	kind string
	full any
	// zeroJSON 是该类型零值编出来的 JSON:带 omitempty 的键在这里应当缺席。
	zeroJSON string
	// fullJSON 是 full 编出来的 JSON:每个键名逐字,次序即结构体字段次序。
	fullJSON string
}

// fullEngineProfileConfig 是一份每个键都非零的后端独占设置。键名与桌面端
// engine_profiles.config_json 列逐字相同（camelCase），modelRoutes 是嵌套对象而不是
// 转义字符串。
func fullEngineProfileConfig() syncwire.EngineProfileConfig {
	return syncwire.EngineProfileConfig{
		ModelRoutes:           json.RawMessage(`{"OPUS":{"providerKey":"anthropic-main","modelKey":"opus"}}`),
		Sandbox:               "workspace-write",
		Approval:              "on-request",
		DefaultPermissionMode: "bypassPermissions",
		DefaultModel:          "opus",
		OpenClawGatewayURL:    "wss://gw.example/rpc",
		OpenClawAgentID:       "oc-1",
		OpenClawDefaultModel:  "oc-opus",
		OpenClawSessionMode:   "per-agentre-session",
		HermesURL:             "http://127.0.0.1:9119",
		HermesAuthProvider:    "basic",
		HermesUserID:          "user-7",
		ACPCommand:            "gemini",
		ACPArgs:               []string{"--acp"},
	}
}

const fullEngineProfileConfigJSON = `{"modelRoutes":{"OPUS":{"providerKey":"anthropic-main","modelKey":"opus"}},` +
	`"sandbox":"workspace-write","approval":"on-request","defaultPermissionMode":"bypassPermissions",` +
	`"defaultModel":"opus","openclawGatewayUrl":"wss://gw.example/rpc","openclawAgentId":"oc-1",` +
	`"openclawDefaultModel":"oc-opus","openclawSessionMode":"per-agentre-session",` +
	`"hermesUrl":"http://127.0.0.1:9119","hermesAuthProvider":"basic","hermesUserId":"user-7",` +
	`"acpCommand":"gemini","acpArgs":["--acp"]}`

func boolPtr(v bool) *bool { return &v }

func payloadCases() []payloadCase {
	return []payloadCase{
		{
			kind: syncwire.KindProject,
			full: syncwire.ProjectPayload{
				Name: "Atlas", Icon: "rocket", Color: "blue", Description: "the one",
				ParentSyncID: "proj-parent", SortOrder: 7,
				DefaultDeviceFingerprint: "sha256:dev-a",
			},
			zeroJSON: `{"name":"","icon":"","color":"","description":"","sort_order":0,` +
				`"default_device_fingerprint":""}`,
			fullJSON: `{"name":"Atlas","icon":"rocket","color":"blue","description":"the one",` +
				`"parent_sync_id":"proj-parent","sort_order":7,"default_device_fingerprint":"sha256:dev-a"}`,
		},
		{
			kind: syncwire.KindDepartment,
			full: syncwire.DepartmentPayload{
				Name: "Ops", Description: "keeps it up", Icon: "users", AccentColor: "amber",
				ParentSyncID: "dept-parent", LeadAgentSyncID: "agent-lead", SortOrder: 3,
				DefaultEngineProfileSyncID: "engine-1",
			},
			zeroJSON: `{"name":"","description":"","icon":"","accent_color":"","sort_order":0,` +
				`"default_engine_profile_sync_id":""}`,
			fullJSON: `{"name":"Ops","description":"keeps it up","icon":"users","accent_color":"amber",` +
				`"parent_sync_id":"dept-parent","lead_agent_sync_id":"agent-lead","sort_order":3,` +
				`"default_engine_profile_sync_id":"engine-1"}`,
		},
		{
			kind: syncwire.KindAgent,
			full: syncwire.AgentPayload{
				Name: "Nova", Description: "ships it", AvatarColor: "violet", AvatarIcon: "bot",
				AvatarHash: "9f86d081884c7d65", SystemBadge: "system",
				DepartmentSyncID: "dept-1", ParentAgentSyncID: "agent-parent",
				SortOrder: 2, PromptJSON: `{"role":"dev"}`, ToolsJSON: `["bash"]`, Pinned: true,
				MemoryEnabled: false,
				UIEnabled:     boolPtr(false),
				Engine: syncwire.AgentEnginePayload{
					EngineProfileSyncID: "engine-1",
					ExecConstraint: syncwire.ExecConstraintPayload{
						Mode: "labels", Labels: []string{"gpu"}, Devices: []string{"sha256:dev-a"},
					},
					SkillGrantsRuntime: "claudecode", SkillGrantsJSON: `[{"id":"s"}]`,
					MemberOverride: syncwire.MemberOverride{
						Model: &syncwire.ModelOverride{
							Source: syncwire.ModelOverrideSourceCLI, ProviderKey: "pk-1", ModelKey: "mk-1",
							Runtime: "claudecode", CLIModel: "opus",
						},
						ReasoningEffort: "high",
					},
				},
			},
			zeroJSON: `{"name":"","description":"","avatar_color":"","avatar_icon":"",` +
				`"system_badge":"","sort_order":0,"prompt_json":"","tools_json":"","pinned":false,` +
				`"memory_enabled":false,"engine":{"exec_constraint":{"mode":""}}}`,
			fullJSON: `{"name":"Nova","description":"ships it","avatar_color":"violet","avatar_icon":"bot",` +
				`"avatar_hash":"9f86d081884c7d65","system_badge":"system","department_sync_id":"dept-1",` +
				`"parent_agent_sync_id":"agent-parent","sort_order":2,"prompt_json":"{\"role\":\"dev\"}",` +
				`"tools_json":"[\"bash\"]","pinned":true,"memory_enabled":false,"ui_enabled":false,` +
				`"engine":{"engine_profile_sync_id":"engine-1",` +
				`"exec_constraint":{"mode":"labels","labels":["gpu"],"devices":["sha256:dev-a"]},` +
				`"skill_grants_runtime":"claudecode","skill_grants_json":"[{\"id\":\"s\"}]",` +
				`"model_override":{"source":"cli","provider_key":"pk-1","model_key":"mk-1",` +
				`"runtime":"claudecode","cli_model":"opus"},"reasoning_effort_override":"high"}}`,
		},
		{
			kind: syncwire.KindProjectAgent,
			full: syncwire.ProjectAgentPayload{
				ProjectSyncID: "proj-1", AgentSyncID: "agent-1", JoinedAt: 1788748996601,
			},
			zeroJSON: `{"project_sync_id":"","agent_sync_id":"","joined_at":0}`,
			fullJSON: `{"project_sync_id":"proj-1","agent_sync_id":"agent-1","joined_at":1788748996601}`,
		},
		{
			kind:     syncwire.KindProjectLocation,
			full:     syncwire.ProjectLocationPayload{Path: "/Users/dev/code/atlas"},
			zeroJSON: `{"path":""}`,
			fullJSON: `{"path":"/Users/dev/code/atlas"}`,
		},
		{
			kind: syncwire.KindLLMProvider,
			full: syncwire.LLMProviderPayload{
				Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.anthropic.com",
				APIKey: apiKeyUnderTest, DefaultModelKey: "opus", Enabled: true,
				Models: []syncwire.LLMProviderModel{{
					ModelKey: "opus", ModelID: "claude-opus-5", Name: "Opus 5",
					Enabled: true, ContextWindow: 200000, MaxOutput: 64000, TextOnly: true,
				}},
				Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"sha256:dev-a"}},
			},
			zeroJSON: `{"name":"","type":"","base_url":"","api_key":"","default_model_key":"",` +
				`"enabled":false,"models":null,"reach":{"mode":""}}`,
			fullJSON: `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com",` +
				`"api_key":"` + apiKeyUnderTest + `","default_model_key":"opus","enabled":true,` +
				`"models":[{"model_key":"opus","model_id":"claude-opus-5","name":"Opus 5",` +
				`"enabled":true,"context_window":200000,"max_output":64000,"text_only":true}],` +
				`"reach":{"mode":"devices","devices":["sha256:dev-a"]}}`,
		},
		{
			kind: syncwire.KindEngineProfile,
			full: syncwire.EngineProfilePayload{
				Type: "claudecode", Name: "Claude 主力", ProviderKey: "anthropic-main",
				ModelKey: "opus", EnvJSON: `{"HTTP_PROXY":"http://127.0.0.1:7890"}`, ReasoningEffort: "high",
				Config: fullEngineProfileConfig(), AccountDefault: true,
			},
			zeroJSON: `{"type":"","name":"","provider_key":"","model_key":"","env_json":"",` +
				`"reasoning_effort":"","config":{}}`,
			fullJSON: `{"type":"claudecode","name":"Claude 主力","provider_key":"anthropic-main",` +
				`"model_key":"opus","env_json":"{\"HTTP_PROXY\":\"http://127.0.0.1:7890\"}",` +
				`"reasoning_effort":"high","config":` + fullEngineProfileConfigJSON + `,"account_default":true}`,
		},
		{
			kind:     syncwire.KindDevicePref,
			full:     syncwire.DevicePrefPayload{Labels: []string{"gpu", "home"}, SortOrder: 2},
			zeroJSON: `{"labels":null,"sort_order":0}`,
			fullJSON: `{"labels":["gpu","home"],"sort_order":2}`,
		},
		{
			kind:     syncwire.KindDeviceCLIPath,
			full:     syncwire.DeviceCLIPathPayload{CLIPath: "/opt/homebrew/bin/claude"},
			zeroJSON: `{"cli_path":""}`,
			fullJSON: `{"cli_path":"/opt/homebrew/bin/claude"}`,
		},
		{
			kind:     syncwire.KindLabel,
			full:     syncwire.LabelPayload{Name: "bug", Tone: "red", Status: 1},
			zeroJSON: `{"name":"","tone":"","status":0}`,
			fullJSON: `{"name":"bug","tone":"red","status":1}`,
		},
		{
			kind: syncwire.KindIssue,
			full: syncwire.IssuePayload{
				Title: "Ship it", Description: "why", Stage: "doing", Position: 2.5,
				ProjectSyncID: "proj-1", AgentSyncID: "agent-1", EngineProfileSyncID: "engine-1",
				LLMProviderKey: "anthropic-main", LLMModelKey: "opus", ClosedAt: 1788748996601,
				DeviceFingerprint: "sha256:laptop",
			},
			zeroJSON: `{"title":"","description":"","stage":"","position":0,` +
				`"llm_provider_key":"","llm_model_key":"","closed_at":0,"device_fingerprint":""}`,
			fullJSON: `{"title":"Ship it","description":"why","stage":"doing","position":2.5,` +
				`"project_sync_id":"proj-1","agent_sync_id":"agent-1","engine_profile_sync_id":"engine-1",` +
				`"llm_provider_key":"anthropic-main","llm_model_key":"opus","closed_at":1788748996601,` +
				`"device_fingerprint":"sha256:laptop"}`,
		},
		{
			kind: syncwire.KindAutomation,
			full: syncwire.AutomationPayload{
				Name: "Nightly review", Enabled: true,
				ExecutionDeviceFingerprint: "sha256:laptop",
				ScheduleEnabled:            true, ScheduleCron: "0 9 * * 1-5", ScheduleTimezone: "Asia/Shanghai",
				WebhookEnabled: true,
				SourceEnabled:  true, SourceInterpreter: "bash", SourceInterpreterPath: "/bin/bash",
				SourceScript: "echo hi",
				SourceEnv: []syncwire.AutomationEnvVar{
					{Key: "GITHUB_TOKEN", Secret: true},
					{Key: "REGION", Value: "us-east-1"},
				},
				ProjectSyncID: "proj-1", AgentSyncID: "agent-1", EngineProfileSyncID: "engine-1",
				SessionDeviceFingerprint: "sha256:desk",
				LLMProviderKey:           "anthropic-main", LLMModelKey: "opus",
				PermissionMode: "bypassPermissions", Prompt: "review {{items}}",
			},
			zeroJSON: `{"name":"","enabled":false,"execution_device_fingerprint":"",` +
				`"schedule_enabled":false,"schedule_cron":"","schedule_timezone":"",` +
				`"webhook_enabled":false,"source_enabled":false,"source_interpreter":"",` +
				`"source_interpreter_path":"","source_script":"","source_env":null,` +
				`"session_device_fingerprint":"","llm_provider_key":"","llm_model_key":"",` +
				`"permission_mode":"","prompt":""}`,
			fullJSON: `{"name":"Nightly review","enabled":true,"execution_device_fingerprint":"sha256:laptop",` +
				`"schedule_enabled":true,"schedule_cron":"0 9 * * 1-5","schedule_timezone":"Asia/Shanghai",` +
				`"webhook_enabled":true,"source_enabled":true,"source_interpreter":"bash",` +
				`"source_interpreter_path":"/bin/bash","source_script":"echo hi",` +
				`"source_env":[{"key":"GITHUB_TOKEN","secret":true},` +
				`{"key":"REGION","value":"us-east-1","secret":false}],` +
				`"project_sync_id":"proj-1","agent_sync_id":"agent-1",` +
				`"engine_profile_sync_id":"engine-1","session_device_fingerprint":"sha256:desk",` +
				`"llm_provider_key":"anthropic-main","llm_model_key":"opus",` +
				`"permission_mode":"bypassPermissions","prompt":"review {{items}}"}`,
		},
		{
			kind: syncwire.KindMemory,
			full: syncwire.MemoryPayload{
				OwnerKind: "agent", OwnerSyncID: "agent-1",
				Summary: "prefers tabs", Detail: "since 2026", PrevSummary: "prefers spaces", PrevDetail: "old",
				Pinned: true, State: "archived", CreatorKind: "ai",
				ChangeAction: "edited", ChangeActorKind: "user", ChangedAt: 1788748996601,
			},
			zeroJSON: `{"owner_kind":"","summary":"","detail":"","prev_summary":"","prev_detail":"",` +
				`"pinned":false,"state":"","creator_kind":"","change_action":"","change_actor_kind":"","changed_at":0}`,
			fullJSON: `{"owner_kind":"agent","owner_sync_id":"agent-1","summary":"prefers tabs","detail":"since 2026",` +
				`"prev_summary":"prefers spaces","prev_detail":"old","pinned":true,"state":"archived","creator_kind":"ai",` +
				`"change_action":"edited","change_actor_kind":"user","changed_at":1788748996601}`,
		},
		{
			kind:     syncwire.KindPluginSource,
			full:     syncwire.PluginSourcePayload{Name: "Official", URL: "https://example.com/plugins.git", Ref: "main"},
			zeroJSON: `{"name":"","url":""}`,
			fullJSON: `{"name":"Official","url":"https://example.com/plugins.git","ref":"main"}`,
		},
		{
			kind: syncwire.KindPlugin,
			full: syncwire.PluginPayload{
				Key:         "telegram",
				Name:        "Telegram",
				Version:     "1.2.0",
				Description: "Telegram bot bridge",
				Icon:        "./icon.svg",
				Enabled:     true,
				Source: syncwire.PluginSourceRef{
					Type:         syncwire.PluginSourceIndex,
					URL:          "https://example.com/index.json",
					Ref:          "v1",
					Commit:       "deadbeef",
					Path:         "plugins/telegram",
					Archive:      "https://example.com/telegram.tar.gz",
					SHA256:       "abcd1234",
					SourceSyncID: "src-1",
				},
				Manifest: syncwire.PluginManifest{
					Servers: []syncwire.PluginManifestServer{{
						Name:       "bot",
						Type:       "stdio",
						Command:    "node",
						Args:       []string{"server.mjs"},
						URL:        "https://api.telegram.org",
						EnvKeys:    []string{"BOT_TOKEN", "API_BASE"},
						HeaderKeys: []string{"Authorization"},
					}},
					Config: []syncwire.PluginConfigItem{
						{
							Key:         "BOT_TOKEN",
							Title:       "Bot Token",
							Description: "Telegram bot token",
							Type:        "string",
							Options:     []string{"a"},
							Secret:      true,
							Required:    true,
							Default:     "",
							Header:      &syncwire.PluginConfigHeader{Name: "Authorization", Prefix: "Bearer "},
						},
						{
							Key:      "API_BASE",
							Title:    "API Base",
							Type:     "string",
							Secret:   false,
							Required: false,
							Default:  "https://api.telegram.org",
						},
					},
					Events:      []string{"turn.ended"},
					EventBody:   true,
					Callbacks:   []string{"reply", "approve", "create"},
					Domains:     []string{"api.telegram.org"},
					Permissions: []string{"network", "subprocess"},
					DisplayName: "Telegram",
					Publisher:   "Agentre",
					Categories:  []string{"collab"},
					Homepage:    "https://agentrehub.com/plugins/telegram",
					Placement:   syncwire.PluginPlacementDevice,
					Skills:      []string{"send-msg"},
				},
				Config:       map[string]string{"API_BASE": "https://api.telegram.org"},
				Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:box"},
				ToolModes:    map[string]string{"send_message": "ask"},
				AgentSyncIDs: []string{"agent-1"},
				Link: &syncwire.PluginLink{
					Events:             map[string]bool{"turn.ended": true},
					IncludeBody:        true,
					Can:                syncwire.PluginLinkCapabilities{Reply: true, Approve: true, Create: true},
					CreateAgentSyncIDs: []string{"agent-1"},
					DefaultAgentSyncID: "agent-1",
					People:             []syncwire.PluginBoundPerson{{ExternalID: "tg-42", Name: "Alice", BoundAt: 1700000000000}},
				},
			},
			zeroJSON: `{"key":"","name":"","enabled":false,"source":{"type":""},"manifest":{},"placement":{"mode":""}}`,
			fullJSON: `{"key":"telegram","name":"Telegram","version":"1.2.0","description":"Telegram bot bridge",` +
				`"icon":"./icon.svg","enabled":true,` +
				`"source":{"type":"index","url":"https://example.com/index.json","ref":"v1","commit":"deadbeef",` +
				`"path":"plugins/telegram","archive":"https://example.com/telegram.tar.gz","sha256":"abcd1234","source_sync_id":"src-1"},` +
				`"manifest":{"servers":[{"name":"bot","type":"stdio","command":"node","args":["server.mjs"],` +
				`"url":"https://api.telegram.org","env_keys":["BOT_TOKEN","API_BASE"],"header_keys":["Authorization"]}],` +
				`"config":[{"key":"BOT_TOKEN","title":"Bot Token","description":"Telegram bot token","type":"string",` +
				`"options":["a"],"secret":true,"required":true,"header":{"name":"Authorization","prefix":"Bearer "}},` +
				`{"key":"API_BASE","title":"API Base","type":"string","default":"https://api.telegram.org"}],` +
				`"events":["turn.ended"],"event_body":true,"callbacks":["reply","approve","create"],` +
				`"domains":["api.telegram.org"],"permissions":["network","subprocess"],` +
				`"display_name":"Telegram","publisher":"Agentre","categories":["collab"],` +
				`"homepage":"https://agentrehub.com/plugins/telegram","placement":"device","skills":["send-msg"]},` +
				`"config":{"API_BASE":"https://api.telegram.org"},` +
				`"placement":{"mode":"device","device_fingerprint":"sha256:box"},` +
				`"tool_modes":{"send_message":"ask"},"agent_sync_ids":["agent-1"],` +
				`"link":{"events":{"turn.ended":true},"include_body":true,` +
				`"can":{"reply":true,"approve":true,"create":true},"create_agent_sync_ids":["agent-1"],` +
				`"default_agent_sync_id":"agent-1",` +
				`"people":[{"external_id":"tg-42","name":"Alice","bound_at":1700000000000}]}}`,
		},
		{
			kind: syncwire.KindWebApp,
			full: syncwire.WebAppPayload{
				Name: "Calculator", Icon: "calc", HTML: "<!doctype html><h1>Hi</h1>",
				OriginConversationID: "conv-1",
			},
			zeroJSON: `{"name":"","html":""}`,
			fullJSON: `{"name":"Calculator","icon":"calc","html":"\u003c!doctype html\u003e\u003ch1\u003eHi\u003c/h1\u003e","origin_conversation_id":"conv-1"}`,
		},
		{
			kind:     syncwire.KindIssueLabel,
			full:     syncwire.IssueLabelPayload{IssueSyncID: "issue-1", LabelSyncID: "label-1"},
			zeroJSON: `{"issue_sync_id":"","label_sync_id":""}`,
			fullJSON: `{"issue_sync_id":"issue-1","label_sync_id":"label-1"}`,
		},
	}
}

// 键名逐字。这些载荷已经躺在真实账号的 sync_objects.payload 里,server 的读写路径
// 按键名取值 —— 改一个键名编译不出任何错误,只会让那一列在每一端静默变空。
func TestPayloads_GivenAPopulatedValue_ThenEveryJSONKeyIsVerbatim(t *testing.T) {
	t.Parallel()

	for _, c := range payloadCases() {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(c.full)
			require.NoError(t, err)
			require.JSONEq(t, c.fullJSON, string(encoded))
			require.Equal(t, c.fullJSON, string(encoded), "键的次序也是契约的一部分")
		})
	}
}

// omitempty 的有无逐字。它决定「这个字段没值」在线上是「键不在」还是「键在、值是
// 零」——两者对接收端不是同一件事,而 PushItem.Payload 少一个 omitempty 就永久堵死
// 出站队列(syncwire_test.go 的第一条)。零值编出来的这份 JSON 把每个载荷上的这个
// 选择钉住:带 omitempty 的键必须缺席,不带的必须在场。
func TestPayloads_GivenAZeroValue_ThenOnlyOmitemptyKeysAreAbsent(t *testing.T) {
	t.Parallel()

	for _, c := range payloadCases() {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			zero := reflect.New(reflect.TypeOf(c.full)).Elem().Interface()
			encoded, err := json.Marshal(zero)
			require.NoError(t, err)
			require.Equal(t, c.zeroJSON, string(encoded))
		})
	}
}

// 每一份载荷都过得了自己那一条守卫。这不是重复 guard_test.go:那边钉的是守卫**认
// 什么**,这边钉的是这十二个契约类型**自己**不带守卫要挡的东西 —— 没有本地自增
// ID(跨机引用一律 sync_id / 指纹 / provider_key,全是字符串)、没有头像正文、
// 只有 llm_provider 带 api_key、engine_profile 不带 cli_path。日后往载荷上加字段时,
// 加错形状的那一刻这里就红。
func TestPayloads_GivenEveryContractType_ThenItPassesItsOwnGuard(t *testing.T) {
	t.Parallel()

	for _, c := range payloadCases() {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(c.full)
			require.NoError(t, err)
			require.NoError(t, syncwire.GuardPayload(c.kind, encoded))
		})
	}
}

// 成员的模型 / 力度覆盖在 engine 里过机:供应商来源与 CLI 来源各自往返无损;一份没有这些键的
// 成员载荷(0.1.0 时代的、或成员没设覆盖的)解出来就是「没有覆盖」,而不是某个零值覆盖。
func TestAgentEnginePayload_GivenAMemberOverride_ThenRoundTripsAndAbsentKeysMeanNone(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		sent syncwire.AgentEnginePayload
		json string
	}{
		{
			name: "Given a provider override with a fixed model and an effort, Then both round-trip",
			sent: syncwire.AgentEnginePayload{
				ExecConstraint: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny},
				MemberOverride: syncwire.MemberOverride{
					Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk-1", ModelKey: "mk-2"},
					ReasoningEffort: "low",
				},
			},
			json: `{"exec_constraint":{"mode":"any"},` +
				`"model_override":{"source":"provider","provider_key":"pk-1","model_key":"mk-2"},"reasoning_effort_override":"low"}`,
		},
		{
			name: "Given a provider-default override, Then the model key stays absent",
			sent: syncwire.AgentEnginePayload{
				ExecConstraint: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny},
				MemberOverride: syncwire.MemberOverride{
					Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "pk-1"},
				},
			},
			json: `{"exec_constraint":{"mode":"any"},"model_override":{"source":"provider","provider_key":"pk-1"}}`,
		},
		{
			name: "Given a CLI-default override, Then it records the runtime it was chosen for",
			sent: syncwire.AgentEnginePayload{
				ExecConstraint: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny},
				MemberOverride: syncwire.MemberOverride{
					Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: "codex"},
				},
			},
			json: `{"exec_constraint":{"mode":"any"},"model_override":{"source":"cli","runtime":"codex"}}`,
		},
		{
			name: "Given no override, Then no override key is on the wire",
			sent: syncwire.AgentEnginePayload{ExecConstraint: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny}},
			json: `{"exec_constraint":{"mode":"any"}}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(c.sent)
			require.NoError(t, err)
			require.Equal(t, c.json, string(encoded))

			var got syncwire.AgentEnginePayload
			require.NoError(t, json.Unmarshal(encoded, &got))
			require.Equal(t, c.sent, got)
		})
	}

	t.Run("Given a member payload without the override keys, Then it decodes to no override", func(t *testing.T) {
		t.Parallel()
		var got syncwire.AgentPayload
		require.NoError(t, json.Unmarshal([]byte(`{"memory_enabled":true,"engine":{"engine_profile_sync_id":"engine-1","exec_constraint":{"mode":"any"}}}`), &got))
		require.Nil(t, got.Engine.Model)
		require.Empty(t, got.Engine.ReasoningEffort)
	})
}

// Given AgentPayload 的 ui_enabled 键缺失或显式设置，When 解码并调用 UIEnabledOrDefault，
// Then 缺失时按 true 处理，显式 false/true 原样返回，且不含 ui_enabled 的载荷能通过守卫。
func TestAgentPayload_GivenUIEnabled_ThenMissingDefaultsToTrueAndExplicitOverrides(t *testing.T) {
	t.Parallel()

	t.Run("missing key defaults to true and passes guard", func(t *testing.T) {
		raw := []byte(`{"memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`)
		require.NoError(t, syncwire.GuardPayload(syncwire.KindAgent, raw))
		var p syncwire.AgentPayload
		require.NoError(t, json.Unmarshal(raw, &p))
		require.Nil(t, p.UIEnabled)
		require.True(t, p.UIEnabledOrDefault())
	})

	t.Run("explicit false returns false", func(t *testing.T) {
		raw := []byte(`{"memory_enabled":true,"ui_enabled":false,"engine":{"exec_constraint":{"mode":"any"}}}`)
		require.NoError(t, syncwire.GuardPayload(syncwire.KindAgent, raw))
		var p syncwire.AgentPayload
		require.NoError(t, json.Unmarshal(raw, &p))
		require.NotNil(t, p.UIEnabled)
		require.False(t, *p.UIEnabled)
		require.False(t, p.UIEnabledOrDefault())
	})

	t.Run("explicit true returns true", func(t *testing.T) {
		raw := []byte(`{"memory_enabled":true,"ui_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`)
		var p syncwire.AgentPayload
		require.NoError(t, json.Unmarshal(raw, &p))
		require.NotNil(t, p.UIEnabled)
		require.True(t, *p.UIEnabled)
		require.True(t, p.UIEnabledOrDefault())
	})
}

// 独占设置作为嵌套对象 config 过机：编出去再解回来逐键无损（modelRoutes 仍是
// 同一个对象），而带着这个嵌套对象的载荷照样过得了 engine_profile 的守卫。
func TestEngineProfilePayload_GivenNestedConfig_ThenRoundTripsAndPassesGuard(t *testing.T) {
	t.Parallel()

	sent := syncwire.EngineProfilePayload{Type: "claudecode", Name: "构建机", Config: fullEngineProfileConfig()}
	encoded, err := json.Marshal(sent)
	require.NoError(t, err)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindEngineProfile, encoded))

	var got syncwire.EngineProfilePayload
	require.NoError(t, json.Unmarshal(encoded, &got))
	require.JSONEq(t, string(sent.Config.ModelRoutes), string(got.Config.ModelRoutes))
	got.Config.ModelRoutes = sent.Config.ModelRoutes
	require.Equal(t, sent, got)
}

// 全空的 config 编成 {}：每个键都 omitempty，线上「没配」就是键不在。
func TestEngineProfileConfig_GivenZeroValue_ThenEncodesAsEmptyObject(t *testing.T) {
	t.Parallel()

	encoded, err := json.Marshal(syncwire.EngineProfileConfig{})
	require.NoError(t, err)
	require.Equal(t, `{}`, string(encoded))
}

// 「哪种 kind 对应哪个载荷类型」在整个工作区只有一个答案。
//
// 它从前只散落在桌面端各 adapter 的 kind() 方法里 —— 一个 kind 与一个私有结构体的
// 对应关系,在 sync_svc 之外没有任何地方说得出来,server 因此只能拿字符串字面量读
// 写同一份 JSON。PayloadFor 把它变成契约的一部分:新增一个 kind 却忘了给它载荷
// 类型,这条当场红,而不是等到某一端解出一片空值。
func TestPayloadFor_GivenTheVocabulary_ThenEveryKindHasExactlyOnePayloadType(t *testing.T) {
	t.Parallel()

	for _, kind := range syncwire.Kinds {
		got, ok := syncwire.PayloadFor(kind)
		require.True(t, ok, "kind %s 没有载荷类型", kind)
		require.NotNil(t, got)
		require.Equal(t, reflect.Pointer, reflect.TypeOf(got).Kind(),
			"要能直接交给 json.Unmarshal,拿到的必须是指针")
	}

	_, ok := syncwire.PayloadFor("issue_comment")
	require.False(t, ok, "取值域与 Kinds 一样是闭合的")
}

// PayloadFor 每次给一份**新的**零值:两个调用方各解各的,谁也别把上一次解出来的
// 残留带给下一次。
func TestPayloadFor_GivenTwoCalls_ThenEachGetsItsOwnZeroValue(t *testing.T) {
	t.Parallel()

	first, ok := syncwire.PayloadFor(syncwire.KindProject)
	require.True(t, ok)
	require.NoError(t, json.Unmarshal([]byte(`{"name":"Atlas"}`), first))
	require.Equal(t, "Atlas", first.(*syncwire.ProjectPayload).Name)

	second, ok := syncwire.PayloadFor(syncwire.KindProject)
	require.True(t, ok)
	require.Empty(t, second.(*syncwire.ProjectPayload).Name)
	require.NotSame(t, first, second)
}

// 契约里的载荷类型不多不少就是词表那十二个:多出一个没有 kind 的载荷类型,说明
// 要么词表漏了一个 kind,要么这个类型根本不该住在契约里。
func TestPayloadFor_GivenThePayloadTypes_ThenTheyMatchTheVocabularyExactly(t *testing.T) {
	t.Parallel()

	require.Len(t, payloadCases(), len(syncwire.Kinds),
		"每个 kind 恰好一条载荷契约用例")

	covered := make(map[string]bool, len(syncwire.Kinds))
	for _, c := range payloadCases() {
		require.True(t, syncwire.KindValid(c.kind), "%s 不在词表里", c.kind)
		require.False(t, covered[c.kind], "%s 有两条用例", c.kind)
		covered[c.kind] = true

		got, ok := syncwire.PayloadFor(c.kind)
		require.True(t, ok)
		require.Equal(t, reflect.TypeOf(c.full), reflect.TypeOf(got).Elem(),
			"PayloadFor(%s) 与用例里的类型必须是同一个", c.kind)
	}
}

// Given 同步载荷里的模型带 text_only 标记（或旧载荷缺省该键）,
// When  往返编解码 LLMProviderModel,
// Then  true 往返保留且写出 "text_only":true；false 缺席不写键；缺少该键的 JSON 解为 false（支持图片）。
func TestLLMProviderModel_TextOnlyRoundTripAndDefault(t *testing.T) {
	t.Parallel()

	textOnly := syncwire.LLMProviderModel{
		ModelKey: "deepseek-r1", ModelID: "deepseek-reasoner", Name: "R1", Enabled: true, TextOnly: true,
	}
	encoded, err := json.Marshal(textOnly)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"text_only":true`)
	var decoded syncwire.LLMProviderModel
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.True(t, decoded.TextOnly)

	withImages := syncwire.LLMProviderModel{
		ModelKey: "sonnet", ModelID: "claude-sonnet", Name: "Sonnet", Enabled: true, TextOnly: false,
	}
	encodedImages, err := json.Marshal(withImages)
	require.NoError(t, err)
	require.NotContains(t, string(encodedImages), `"text_only"`)

	var fromLegacy syncwire.LLMProviderModel
	require.NoError(t, json.Unmarshal([]byte(`{"model_key":"legacy","model_id":"gpt-4o","name":"4o","enabled":true}`), &fromLegacy))
	require.False(t, fromLegacy.TextOnly)
}
