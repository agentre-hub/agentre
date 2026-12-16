package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// automationTestNow 是适配器测试的假时钟：next_run_at 由「现在」起算，真时钟会让
// 断言落在分钟边界上。
const automationTestNow = int64(1_700_000_000_000)

// automationPayload 是一份最小可用的下行载荷。各用例只改自己关心的那几个键，
// 其余字段保持一致，断言失败时就能看出是哪一处触发了重算。
func automationPayload(t *testing.T, mutate func(map[string]any)) []byte {
	t.Helper()
	payload := map[string]any{
		"name":                         "Nightly review",
		"enabled":                      true,
		"execution_device_fingerprint": "sha256:laptop",
		"schedule_enabled":             true,
		"schedule_cron":                "0 9 * * *",
		"schedule_timezone":            "UTC",
		"webhook_enabled":              false,
		"source_enabled":               false,
		"source_interpreter":           "bash",
		"source_interpreter_path":      "",
		"source_script":                "",
		"source_env":                   []any{},
		"project_sync_id":              "proj-1",
		"agent_sync_id":                "agent-1",
		"engine_profile_sync_id":       "engine-1",
		"session_device_fingerprint":   "",
		"llm_provider_key":             "",
		"llm_model_key":                "",
		"permission_mode":              "",
		"prompt":                       "review {{items}}",
	}
	if mutate != nil {
		mutate(payload)
	}
	encoded, err := json.Marshal(payload)
	require.NoError(t, err)
	return encoded
}

// canonicalAutomation 是重算 / 密钥合并用例的共同本机行：触发配置与
// automationPayload 的默认值逐项相同，只有需要触发重算的用例才改其中一项。
func canonicalAutomation() automation_entity.Automation {
	return automation_entity.Automation{
		ID:                         3,
		Name:                       "Nightly review",
		Enabled:                    1,
		ExecutionDeviceFingerprint: "sha256:laptop",
		ScheduleEnabled:            1,
		ScheduleCron:               "0 9 * * *",
		ScheduleTimezone:           "UTC",
		SourceEnvJSON:              "[]",
		StateJSON:                  `{"s":1}`,
		NextRunAt:                  777,
		LastCheckedAt:              12000,
		Status:                     consts.ACTIVE,
		SyncMeta:                   syncmeta_entity.SyncMeta{SyncID: "auto-1"},
	}
}

// TestAutomationAdapter_LoadCarriesEveryDefinitionFieldWithoutSecretsOrRuntimeState
// 上行方向：本地自增 ID 翻成同步标识，密钥值、数据源 state 与两个本机时间列一律
// 不进载荷。
func TestAutomationAdapter_LoadCarriesEveryDefinitionFieldWithoutSecretsOrRuntimeState(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*automation_entity.Automation) = automation_entity.Automation{
				ID: 3, Name: "Nightly review", Enabled: 1,
				ExecutionDeviceFingerprint: "sha256:laptop",
				ScheduleEnabled:            1, ScheduleCron: "0 9 * * 1-5", ScheduleTimezone: "Asia/Shanghai",
				WebhookEnabled: 1,
				SourceEnabled:  1, SourceInterpreter: "bash", SourceInterpreterPath: "/bin/bash",
				SourceScript:  "echo hi",
				SourceEnvJSON: `[{"key":"GITHUB_TOKEN","value":"sk-live","secret":true},{"key":"REGION","value":"us-east-1","secret":false}]`,
				StateJSON:     `{"cursor":7}`, NextRunAt: 1700, LastCheckedAt: 1600,
				ProjectID: 4, AgentID: 5, EngineProfileID: 6,
				SessionDeviceFingerprint: "sha256:desk",
				LLMProviderKey:           "anthropic-main", LLMModelKey: "opus",
				PermissionMode: "bypassPermissions", Prompt: "review {{items}}",
				Status: consts.ACTIVE, Updatetime: 1800,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "auto-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(5)).Return(&agent_entity.Agent{
		ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-1"},
	}, nil)
	agent_repo.RegisterAgent(agents)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().Find(gomock.Any(), int64(6)).Return(&engine_profile_entity.EngineProfile{
		ID: 6, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "engine-1"},
	}, nil)
	engine_profile_repo.RegisterEngineProfile(profiles)

	out, err := automationAdapter{}.load(context.Background(), "auto-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "auto-1", out.SyncID)
	assert.Equal(t, int64(1800), out.UpdatedAt)

	var payload syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "Nightly review", payload.Name)
	assert.True(t, payload.Enabled)
	assert.Equal(t, "sha256:laptop", payload.ExecutionDeviceFingerprint)
	assert.True(t, payload.ScheduleEnabled)
	assert.Equal(t, "0 9 * * 1-5", payload.ScheduleCron)
	assert.Equal(t, "Asia/Shanghai", payload.ScheduleTimezone)
	assert.True(t, payload.WebhookEnabled)
	assert.True(t, payload.SourceEnabled)
	assert.Equal(t, "bash", payload.SourceInterpreter)
	assert.Equal(t, "/bin/bash", payload.SourceInterpreterPath)
	assert.Equal(t, "echo hi", payload.SourceScript)
	require.Len(t, payload.SourceEnv, 2)
	assert.Equal(t, syncwire.AutomationEnvVar{Key: "GITHUB_TOKEN", Secret: true}, payload.SourceEnv[0],
		"密钥项只带键与「是否密钥」，值不上行")
	assert.Equal(t, syncwire.AutomationEnvVar{Key: "REGION", Value: "us-east-1"}, payload.SourceEnv[1])
	assert.Equal(t, "proj-1", payload.ProjectSyncID)
	assert.Equal(t, "agent-1", payload.AgentSyncID)
	assert.Equal(t, "engine-1", payload.EngineProfileSyncID)
	assert.Equal(t, "sha256:desk", payload.SessionDeviceFingerprint)
	assert.Equal(t, "anthropic-main", payload.LLMProviderKey)
	assert.Equal(t, "opus", payload.LLMModelKey)
	assert.Equal(t, "bypassPermissions", payload.PermissionMode)
	assert.Equal(t, "review {{items}}", payload.Prompt)
	assert.NotContains(t, string(out.Payload), "sk-live", "密钥值只存在执行设备上")

	var raw map[string]any
	require.NoError(t, json.Unmarshal(out.Payload, &raw))
	for _, absent := range []string{"id", "state_json", "next_run_at", "last_checked_at", "state"} {
		assert.NotContains(t, raw, absent, "本机运行期列不进载荷")
	}
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindAutomation, out.Payload))
}

// TestAutomationAdapter_LoadGivenAnEmptyExecutionDevice_ThenItSendsThisMachinesFingerprint
// 未登录时创建的自动化本机执行设备为空；上行必须把它填成本机承载者指纹，绝不能
// 让一个空值在别的设备上变成「谁都能跑」。拿不到本机指纹时这一行不发出。
func TestAutomationAdapter_LoadGivenAnEmptyExecutionDevice_ThenItSendsThisMachinesFingerprint(t *testing.T) {
	loadRow := func(t *testing.T) {
		ctrl := gomock.NewController(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*automation_entity.Automation) = automation_entity.Automation{
					ID: 3, Name: "local only", Enabled: 1, SourceEnvJSON: "[]",
					Status: consts.ACTIVE, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "auto-1"},
				}
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)
	}

	t.Run("this computer", func(t *testing.T) {
		loadRow(t)
		ctrl := gomock.NewController(t)
		serverState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
		serverState.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
			ID: 1, DeviceFingerprint: "sha256:self",
		}, nil)
		server_state_repo.RegisterServerState(serverState)

		out, err := automationAdapter{}.load(context.Background(), "auto-1")
		require.NoError(t, err)
		require.NotNil(t, out)
		var payload syncwire.AutomationPayload
		require.NoError(t, json.Unmarshal(out.Payload, &payload))
		assert.Equal(t, "sha256:self", payload.ExecutionDeviceFingerprint)
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindAutomation, out.Payload))
	})

	t.Run("no fingerprint available", func(t *testing.T) {
		loadRow(t)
		ctrl := gomock.NewController(t)
		serverState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
		serverState.EXPECT().Get(gomock.Any()).Return(nil, nil)
		server_state_repo.RegisterServerState(serverState)

		out, err := automationAdapter{}.load(context.Background(), "auto-1")
		require.Error(t, err, "拿不到本机指纹时不能把空执行设备发出去")
		assert.Nil(t, out)
	})

	t.Run("server state read failed", func(t *testing.T) {
		loadRow(t)
		ctrl := gomock.NewController(t)
		serverState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
		serverState.EXPECT().Get(gomock.Any()).Return(nil, errors.New("locked"))
		server_state_repo.RegisterServerState(serverState)

		out, err := automationAdapter{}.load(context.Background(), "auto-1")
		require.Error(t, err)
		assert.Nil(t, out)
	})
}

// TestAutomationAdapter_RefsBlockOnEveryReferencedObject R2a：项目 / Agent / 引擎
// 配置解析不出时这一行暂缓落地，绝不写悬空引用。
func TestAutomationAdapter_RefsBlockOnEveryReferencedObject(t *testing.T) {
	refs := automationAdapter{}.refs(&inbound{Kind: syncwire.KindAutomation, Payload: []byte(
		`{"project_sync_id":"p","agent_sync_id":"a","engine_profile_sync_id":"e"}`)})
	assert.Contains(t, refs, ref{Kind: syncwire.KindProject, SyncID: "p"})
	assert.Contains(t, refs, ref{Kind: syncwire.KindAgent, SyncID: "a"})
	assert.Contains(t, refs, ref{Kind: syncwire.KindEngineProfile, SyncID: "e"})
}

// TestAutomationAdapter_ApplyCreatesWithTheIncomingSyncID 下行落地：引用翻回本机
// 自增 ID，沿用源端的同步标识，并按「现在」排出第一次运行。
func TestAutomationAdapter_ApplyCreatesWithTheIncomingSyncID(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
	var created *automation_entity.Automation
	autos.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *automation_entity.Automation) error { created = a; return nil })
	automation_repo.RegisterAutomation(autos)

	require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
		Kind: syncwire.KindAutomation, SyncID: "auto-1", Version: 9,
		Payload: automationPayload(t, nil),
	}, map[string]int64{
		"project:proj-1":          40,
		"agent:agent-1":           50,
		"engine_profile:engine-1": 60,
	}))

	require.NotNil(t, created)
	assert.Equal(t, "auto-1", created.SyncID)
	assert.Equal(t, "Nightly review", created.Name)
	assert.Equal(t, 1, created.Enabled)
	assert.Equal(t, devicefp.Carrier("sha256:laptop"), created.ExecutionDeviceFingerprint)
	assert.Equal(t, 1, created.ScheduleEnabled)
	assert.Equal(t, "0 9 * * *", created.ScheduleCron)
	assert.Equal(t, "UTC", created.ScheduleTimezone)
	assert.Equal(t, int64(40), created.ProjectID)
	assert.Equal(t, int64(50), created.AgentID)
	assert.Equal(t, int64(60), created.EngineProfileID)
	assert.Equal(t, "review {{items}}", created.Prompt)
	assert.Equal(t, "[]", created.SourceEnvJSON)
	assert.Equal(t, consts.ACTIVE, created.Status)

	want := (&automation_entity.Automation{
		ScheduleEnabled: 1, ScheduleCron: "0 9 * * *", ScheduleTimezone: "UTC",
	}).NextRun(automationTestNow)
	require.NotZero(t, want)
	assert.Equal(t, want, created.NextRunAt, "新建的行从此刻排出下一次运行，不立即触发")
}

// TestAutomationAdapter_ApplyGivenASecretEnv_ThenKeepsOnlyTheLocalValue 密钥合并按
// 键：载荷里的密钥项保留本机同名键的值（原来是不是密钥都一样），本机没有这一项
// 就是空；非密钥项用载荷里的值。运行期列一律不被载荷覆盖。
func TestAutomationAdapter_ApplyGivenASecretEnv_ThenKeepsOnlyTheLocalValue(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	previous := canonicalAutomation()
	previous.SourceEnvJSON = `[{"key":"TOKEN","value":"local-secret","secret":true},{"key":"PLAIN","value":"old-plain","secret":false}]`
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*automation_entity.Automation) = previous
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	serverState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
	serverState.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ID: 1, DeviceFingerprint: "sha256:laptop",
	}, nil)
	server_state_repo.RegisterServerState(serverState)

	autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
	var updated *automation_entity.Automation
	autos.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *automation_entity.Automation) error { updated = a; return nil })
	automation_repo.RegisterAutomation(autos)

	require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
		Kind: syncwire.KindAutomation, SyncID: "auto-1",
		Payload: automationPayload(t, func(payload map[string]any) {
			payload["source_env"] = []any{
				map[string]any{"key": "TOKEN", "secret": true},
				map[string]any{"key": "PLAIN", "secret": true},
				map[string]any{"key": "NEW_SECRET", "secret": true},
				map[string]any{"key": "REGION", "value": "us-east-1", "secret": false},
			}
		}),
	}, map[string]int64{
		"project:proj-1": 40, "agent:agent-1": 50, "engine_profile:engine-1": 60,
	}))

	require.NotNil(t, updated)
	env, err := automation_entity.ParseEnvVars(updated.SourceEnvJSON)
	require.NoError(t, err)
	assert.Equal(t, []automation_entity.EnvVar{
		{Key: "TOKEN", Value: "local-secret", Secret: true},
		{Key: "PLAIN", Value: "old-plain", Secret: true},
		{Key: "NEW_SECRET", Value: "", Secret: true},
		{Key: "REGION", Value: "us-east-1", Secret: false},
	}, env)
	assert.Equal(t, previous.StateJSON, updated.StateJSON, "数据源 state 不被下行覆盖")
	assert.Equal(t, previous.NextRunAt, updated.NextRunAt)
	assert.Equal(t, previous.LastCheckedAt, updated.LastCheckedAt)
}

// TestAutomationAdapter_ApplyGivenANewSecretOnAnotherMachine_ThenDropsTheOldPlainValue
// 下行把一个本机原来的非密钥变量改成密钥：只有这台机器就是载荷里的执行设备时，
// 才保留本机那份明文值；换到别的机器、本机指纹为空或拿不到时，值必须丢弃——密钥
// 的值只存在执行设备上。本机本来就是这个键的密钥时，值原样保留。
func TestAutomationAdapter_ApplyGivenANewSecretOnAnotherMachine_ThenDropsTheOldPlainValue(t *testing.T) {
	for _, tc := range []struct {
		name       string
		localState *server_state_entity.ServerState
		serverErr  error
	}{
		{name: "another machine", localState: &server_state_entity.ServerState{ID: 1, DeviceFingerprint: "sha256:other"}},
		{name: "empty local fingerprint", localState: &server_state_entity.ServerState{ID: 1}},
		{name: "no local fingerprint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			previous := canonicalAutomation()
			previous.SourceEnvJSON = `[{"key":"TOKEN","value":"local-secret","secret":true},{"key":"PLAIN","value":"old-plain","secret":false}]`
			state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
					*dest.(*automation_entity.Automation) = previous
					return true, nil
				})
			syncstate_repo.RegisterSyncState(state)

			serverState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
			serverState.EXPECT().Get(gomock.Any()).Return(tc.localState, tc.serverErr)
			server_state_repo.RegisterServerState(serverState)

			autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
			var updated *automation_entity.Automation
			autos.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, a *automation_entity.Automation) error { updated = a; return nil })
			automation_repo.RegisterAutomation(autos)

			require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
				Kind: syncwire.KindAutomation, SyncID: "auto-1",
				Payload: automationPayload(t, func(payload map[string]any) {
					payload["source_env"] = []any{
						map[string]any{"key": "TOKEN", "secret": true},
						map[string]any{"key": "PLAIN", "secret": true},
					}
				}),
			}, map[string]int64{
				"project:proj-1": 40, "agent:agent-1": 50, "engine_profile:engine-1": 60,
			}))
			require.NotNil(t, updated)
			env, err := automation_entity.ParseEnvVars(updated.SourceEnvJSON)
			require.NoError(t, err)
			assert.Equal(t, []automation_entity.EnvVar{
				{Key: "TOKEN", Value: "local-secret", Secret: true},
				{Key: "PLAIN", Value: "", Secret: true},
			}, env)
		})
	}
}

// TestAutomationAdapter_ApplyGivenATriggerChange_ThenRecomputesNextRun 新建或
// enabled / 定时 / 时区 / 执行设备发生变化时，下一次运行从此刻重算——新指派的
// 执行设备既不会立即触发，也不会永远不触发。
func TestAutomationAdapter_ApplyGivenATriggerChange_ThenRecomputesNextRun(t *testing.T) {
	for _, tc := range []struct {
		name          string
		previous      func() automation_entity.Automation
		mutatePayload func(map[string]any)
		after         func(*automation_entity.Automation)
	}{
		{
			name:          "schedule turned off",
			previous:      canonicalAutomation,
			mutatePayload: func(p map[string]any) { p["schedule_enabled"] = false },
			after:         func(a *automation_entity.Automation) { a.ScheduleEnabled = 0 },
		},
		{
			name: "schedule turned on",
			previous: func() automation_entity.Automation {
				a := canonicalAutomation()
				a.ScheduleEnabled, a.NextRunAt = 0, 0
				return a
			},
			after: func(a *automation_entity.Automation) { a.ScheduleEnabled = 1 },
		},
		{
			name: "cron changed",
			previous: func() automation_entity.Automation {
				a := canonicalAutomation()
				a.ScheduleCron = "0 8 * * *"
				return a
			},
			after: func(a *automation_entity.Automation) { a.ScheduleCron = "0 9 * * *" },
		},
		{
			name: "timezone changed",
			previous: func() automation_entity.Automation {
				a := canonicalAutomation()
				a.ScheduleTimezone = "Asia/Tokyo"
				return a
			},
			after: func(a *automation_entity.Automation) { a.ScheduleTimezone = "UTC" },
		},
		{
			name: "execution device changed",
			previous: func() automation_entity.Automation {
				a := canonicalAutomation()
				a.ExecutionDeviceFingerprint = "sha256:old"
				return a
			},
			after: func(a *automation_entity.Automation) { a.ExecutionDeviceFingerprint = "sha256:laptop" },
		},
		{
			name:          "enabled changed",
			previous:      canonicalAutomation,
			mutatePayload: func(p map[string]any) { p["enabled"] = false },
			after:         func(a *automation_entity.Automation) { a.Enabled = 0 },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			previous := tc.previous()
			state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
					*dest.(*automation_entity.Automation) = previous
					return true, nil
				})
			syncstate_repo.RegisterSyncState(state)

			expected := previous
			tc.after(&expected)
			want := int64(0)
			if expected.IsEnabled() {
				want = expected.NextRun(automationTestNow)
			}

			autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
			var updated *automation_entity.Automation
			gomock.InOrder(
				autos.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, a *automation_entity.Automation) error { updated = a; return nil }),
				autos.EXPECT().UpdateNextRunAt(gomock.Any(), int64(3), want).Return(nil),
			)
			automation_repo.RegisterAutomation(autos)

			require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
				Kind: syncwire.KindAutomation, SyncID: "auto-1",
				Payload: automationPayload(t, tc.mutatePayload),
			}, map[string]int64{
				"project:proj-1": 40, "agent:agent-1": 50, "engine_profile:engine-1": 60,
			}))
			require.NotNil(t, updated)
		})
	}
}

// TestAutomationAdapter_ApplyGivenAnUnrelatedChange_ThenLeavesNextRunAlone 只改名称
// 或提示词时，下一次运行与上次检查、state 都原样留着。
func TestAutomationAdapter_ApplyGivenAnUnrelatedChange_ThenLeavesNextRunAlone(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	previous := canonicalAutomation()
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*automation_entity.Automation) = previous
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
	var updated *automation_entity.Automation
	autos.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *automation_entity.Automation) error { updated = a; return nil })
	automation_repo.RegisterAutomation(autos)

	require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
		Kind: syncwire.KindAutomation, SyncID: "auto-1",
		Payload: automationPayload(t, func(payload map[string]any) {
			payload["name"] = "Renamed"
			payload["prompt"] = "new prompt"
		}),
	}, map[string]int64{
		"project:proj-1": 40, "agent:agent-1": 50, "engine_profile:engine-1": 60,
	}))

	require.NotNil(t, updated)
	assert.Equal(t, "Renamed", updated.Name)
	assert.Equal(t, int64(777), updated.NextRunAt, "无关改动不动下一次运行")
	assert.Equal(t, int64(12000), updated.LastCheckedAt)
	assert.Equal(t, `{"s":1}`, updated.StateJSON)
}

// TestAutomationAdapter_ApplyGivenNewDisabledAutomation_ThenNextRunIsZero 新建下行到达的
// 停用自动化即使开着定时开关，next_run_at 也必须为 0（与本机创建 / 停用一致）。
func TestAutomationAdapter_ApplyGivenNewDisabledAutomation_ThenNextRunIsZero(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindAutomation, "auto-disabled", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
	var created *automation_entity.Automation
	autos.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *automation_entity.Automation) error { created = a; return nil })
	automation_repo.RegisterAutomation(autos)

	require.NoError(t, automationAdapter{now: func() int64 { return automationTestNow }}.apply(context.Background(), &inbound{
		Kind: syncwire.KindAutomation, SyncID: "auto-disabled",
		Payload: automationPayload(t, func(p map[string]any) { p["enabled"] = false }),
	}, map[string]int64{
		"project:proj-1": 40, "agent:agent-1": 50, "engine_profile:engine-1": 60,
	}))
	require.NotNil(t, created)
	assert.Zero(t, created.NextRunAt, "停用的自动化不定时触发，next_run_at 必须为 0")
}

// TestAutomationAdapter_RemoveSoftDeletes 墓碑到达：自动化在本机软删；运行记录留在
// 自己的表里（它们本来就不是同步对象，也没有随本行落墓碑的从属行）。
func TestAutomationAdapter_RemoveSoftDeletes(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindAutomation, "auto-1").Return(int64(3), nil)
	syncstate_repo.RegisterSyncState(state)

	autos := mock_automation_repo.NewMockAutomationRepo(ctrl)
	autos.EXPECT().Delete(gomock.Any(), int64(3)).Return(nil)
	automation_repo.RegisterAutomation(autos)

	require.NoError(t, automationAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindAutomation, SyncID: "auto-1", DeletedAt: 1700,
	}))
}

// TestAutomationAdapter_GivenTheRegistration_ThenItIsKnownAndOrderedAfterItsReferences
// 自动化必须注册进 defaultAdapters（否则入队时被静默丢弃），并排在它引用的项目 /
// Agent / 引擎配置之后。
func TestAutomationAdapter_GivenTheRegistration_ThenItIsKnownAndOrderedAfterItsReferences(t *testing.T) {
	assert.NotNil(t, defaultAdapters(nil)[syncwire.KindAutomation])
	for _, referenced := range []string{
		syncwire.KindProject, syncwire.KindAgent, syncwire.KindEngineProfile,
	} {
		assert.Greater(t, indexOfSyncKind(syncwire.KindAutomation), indexOfSyncKind(referenced),
			"自动化引用 %s，它必须排在前面", referenced)
	}
}
