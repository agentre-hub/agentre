package sync_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo/mock_department_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// stateFinds 让 FindRow(kind, syncID) 把 row 拷进 dest。
func stateFinds(state *mock_syncstate_repo.MockSyncStateRepo, kind, syncID string, fill func(dest any)) {
	state.EXPECT().FindRow(gomock.Any(), kind, syncID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			fill(dest)
			return true, nil
		})
}

func stateMisses(state *mock_syncstate_repo.MockSyncStateRepo, kind, syncID string) {
	state.EXPECT().FindRow(gomock.Any(), kind, syncID, gomock.Any()).Return(false, nil)
}

// ── engine_profile ──────────────────────────────────────────────────────────

func TestEngineProfileAdapter_LoadCarriesIdentityConfigAndDefaultMarkWithoutDeviceOrCLIPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindEngineProfile, "ep-1", func(dest any) {
		*dest.(*engine_profile_entity.EngineProfile) = engine_profile_entity.EngineProfile{
			ID: 3, Type: "codex", Name: "Codex 主力", LLMProviderKey: "openai-main", LLMModelKey: "gpt",
			EnvJSON: `{"K":"V"}`, ReasoningEffort: "high", IsAccountDefault: true,
			ConfigJSON: `{"sandbox":"workspace-write","approval":"on-request"}`,
			SyncMeta:   syncmeta_entity.SyncMeta{SyncID: "ep-1"},
		}
	})
	syncstate_repo.RegisterSyncState(state)

	out, err := engineProfileAdapter{}.load(context.Background(), "ep-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Empty(t, out.AgentredFingerprint, "引擎配置没有设备")
	assert.JSONEq(t, `{"type":"codex","name":"Codex 主力","provider_key":"openai-main","model_key":"gpt",`+
		`"env_json":"{\"K\":\"V\"}","reasoning_effort":"high",`+
		`"config":{"sandbox":"workspace-write","approval":"on-request"},"account_default":true}`, string(out.Payload))
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindEngineProfile, out.Payload))
}

func TestEngineProfileAdapter_ApplyCreatesRowAndMarksAccountDefault(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateMisses(state, syncwire.KindEngineProfile, "ep-1")
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	var created *engine_profile_entity.EngineProfile
	profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			p.ID = 9
			created = p
			return nil
		})
	profiles.EXPECT().SetAccountDefault(gomock.Any(), int64(9)).Return(nil)
	engine_profile_repo.RegisterEngineProfile(profiles)

	err := engineProfileAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindEngineProfile, SyncID: "ep-1",
		Payload: []byte(`{"type":"codex","name":"Codex","provider_key":"","model_key":"",` +
			`"env_json":"{}","reasoning_effort":"","config":{"sandbox":"read-only"},"account_default":true}`),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "ep-1", created.SyncID, "沿用源端同步标识")
	assert.Equal(t, "read-only", created.Sandbox, "config 摊回独占字段")
	assert.Equal(t, consts.ACTIVE, created.Status)
}

func TestEngineProfileAdapter_ApplyExistingRowKeepsDefaultMarkUntouchedWhenNotFlagged(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindEngineProfile, "ep-1", func(dest any) {
		*dest.(*engine_profile_entity.EngineProfile) = engine_profile_entity.EngineProfile{
			ID: 3, Type: "codex", Name: "Old", IsAccountDefault: true,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ep-1"},
		}
	})
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error {
			assert.Equal(t, "Renamed", p.Name)
			assert.Equal(t, int64(3), p.ID)
			return nil
		})
	engine_profile_repo.RegisterEngineProfile(profiles) // 没有 SetAccountDefault 的期望：调用即失败

	require.NoError(t, engineProfileAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindEngineProfile, SyncID: "ep-1",
		Payload: []byte(`{"type":"codex","name":"Renamed","config":{}}`),
	}, nil))
}

func TestEngineProfileAdapter_GivenInvalidPayload_ThenNothingIsWritten(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateMisses(state, syncwire.KindEngineProfile, "ep-bad")
	syncstate_repo.RegisterSyncState(state)
	engine_profile_repo.RegisterEngineProfile(mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl))

	err := engineProfileAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindEngineProfile, SyncID: "ep-bad",
		Payload: []byte(`{"type":"no-such-runtime","name":"x","config":{}}`),
	}, nil)
	assert.Error(t, err)
}

func TestEngineProfileAdapter_RemoveSoftDeletesAndFallsBackReferences(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindEngineProfile, "ep-1").Return(int64(3), nil)
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().Delete(gomock.Any(), int64(3)).Return(nil)
	engine_profile_repo.RegisterEngineProfile(profiles)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().ClearEngineProfile(gomock.Any(), int64(3)).Return(nil)
	agent_repo.RegisterAgent(agents)
	depts := mock_department_repo.NewMockDepartmentRepo(ctrl)
	depts.EXPECT().ClearDefaultEngineProfile(gomock.Any(), int64(3)).Return(nil)
	department_repo.RegisterDepartment(depts)

	require.NoError(t, engineProfileAdapter{}.remove(context.Background(),
		&inbound{Kind: syncwire.KindEngineProfile, SyncID: "ep-1", DeletedAt: 1}))
}

// ── agent 执行设置 ──────────────────────────────────────────────────────────

func TestAgentAdapter_LoadCarriesEngineSettingsByProfileSyncID(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindAgent, "ag-1", func(dest any) {
		a := agent_entity.Agent{
			ID: 4, Name: "Nova", EngineProfileID: 3,
			ExecConstraintJSON: `{"mode":"devices","devices":["sha256:dev-a"]}`,
			SkillGrantsRuntime: "claudecode", SkillGrantsJSON: `[{"id":"s"}]`,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"},
		}
		a.SetMemberOverride(syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			ReasoningEffort: "high",
		})
		*dest.(*agent_entity.Agent) = a
	})
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().Find(gomock.Any(), int64(3)).Return(&engine_profile_entity.EngineProfile{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ep-1"},
	}, nil)
	engine_profile_repo.RegisterEngineProfile(profiles)

	out, err := (&agentAdapter{}).load(context.Background(), "ag-1")
	require.NoError(t, err)
	var payload syncwire.AgentPayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "ep-1", payload.Engine.EngineProfileSyncID, "引用走同步标识，不是本地 id")
	assert.Equal(t, syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{"sha256:dev-a"}}, payload.Engine.ExecConstraint)
	assert.Equal(t, "claudecode", payload.Engine.SkillGrantsRuntime)
	assert.Equal(t, `[{"id":"s"}]`, payload.Engine.SkillGrantsJSON)
	assert.Equal(t, &syncwire.ModelOverride{
		Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
	}, payload.Engine.Model, "模型覆盖按载荷的键上行")
	assert.Equal(t, "high", payload.Engine.ReasoningEffort, "力度覆盖按载荷的键上行")
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindAgent, out.Payload))
}

func TestAgentAdapter_RefsIncludeTheEngineProfile(t *testing.T) {
	refs := (&agentAdapter{}).refs(&inbound{Payload: []byte(`{"memory_enabled":false,"engine":{"engine_profile_sync_id":"ep-1","exec_constraint":{"mode":"any"}}}`)})
	assert.Contains(t, refs, ref{Kind: syncwire.KindEngineProfile, SyncID: "ep-1"})
}

func TestAgentAdapter_ApplyWritesEngineSettingsThroughTheNarrowSetter(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindAgent, "ag-1", func(dest any) {
		*dest.(*agent_entity.Agent) = agent_entity.Agent{ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}
	})
	syncstate_repo.RegisterSyncState(state)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().UpdateRow(gomock.Any(), gomock.Any()).Return(nil)
	var settings *agent_entity.Agent
	agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { settings = a; return nil })
	agent_repo.RegisterAgent(agents)

	err := (&agentAdapter{}).apply(context.Background(), &inbound{
		Kind: syncwire.KindAgent, SyncID: "ag-1",
		Payload: []byte(`{"name":"Nova","memory_enabled":false,"engine":{"engine_profile_sync_id":"ep-1",` +
			`"exec_constraint":{"mode":"labels","labels":["gpu"]},"skill_grants_runtime":"codex","skill_grants_json":"[]",` +
			`"model_override":{"source":"provider","provider_key":"p1","model_key":"m1"},"reasoning_effort_override":"max"}}`),
	}, map[string]int64{"engine_profile:ep-1": 3})
	require.NoError(t, err)
	assert.Equal(t, int64(4), settings.ID)
	assert.Equal(t, int64(3), settings.EngineProfileID, "同步标识解析成本地 id")
	assert.Equal(t, agent_entity.ExecConstraint{Mode: "labels", Labels: []string{"gpu"}}, settings.GetExecConstraint())
	assert.Equal(t, "codex", settings.SkillGrantsRuntime)
	assert.Equal(t, syncwire.MemberOverride{
		Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
		ReasoningEffort: "max",
	}, settings.GetMemberOverride(), "模型 / 力度覆盖经窄写口下落")
}
func TestAgentAdapter_GivenExplicitEmptyEngine_ThenItClearsTheLocalSettings(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindAgent, "ag-1", func(dest any) {
		a := agent_entity.Agent{
			ID: 4, EngineProfileID: 3, ExecConstraintJSON: `{"mode":"devices","devices":["sha256:dev-a"]}`,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"},
		}
		a.SetMemberOverride(syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"},
			ReasoningEffort: "high",
		})
		*dest.(*agent_entity.Agent) = a
	})
	syncstate_repo.RegisterSyncState(state)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().UpdateRow(gomock.Any(), gomock.Any()).Return(nil)
	var settings *agent_entity.Agent
	agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, a *agent_entity.Agent) error { settings = a; return nil })
	agent_repo.RegisterAgent(agents)

	require.NoError(t, (&agentAdapter{}).apply(context.Background(), &inbound{
		Kind: syncwire.KindAgent, SyncID: "ag-1",
		Payload: []byte(`{"name":"Nova","memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`),
	}, map[string]int64{}))
	require.NotNil(t, settings)
	assert.Zero(t, settings.EngineProfileID, "{} 是明确的「没有指定引擎配置」")
	assert.Equal(t, agent_entity.ExecConstraint{Mode: agent_entity.ExecConstraintAny}, settings.GetExecConstraint())
	assert.Empty(t, settings.SkillGrantsRuntime)
	assert.Equal(t, "[]", settings.SkillGrantsJSON)
	assert.Equal(t, syncwire.MemberOverride{}, settings.GetMemberOverride(), "键不在 = 没有覆盖，不能保留旧值")
}

func TestAgentAdapter_GivenInvalidConstraint_ThenApplyFailsBeforeAnyWrite(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindAgent, "ag-1", func(dest any) {
		*dest.(*agent_entity.Agent) = agent_entity.Agent{ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}
	})
	syncstate_repo.RegisterSyncState(state)
	agent_repo.RegisterAgent(mock_agent_repo.NewMockAgentRepo(ctrl))

	err := (&agentAdapter{}).apply(context.Background(), &inbound{
		Kind: syncwire.KindAgent, SyncID: "ag-1",
		Payload: []byte(`{"name":"Nova","memory_enabled":false,"engine":{"exec_constraint":{"mode":"labels"}}}`),
	}, map[string]int64{})
	assert.Error(t, err, "labels 模式至少一个标签")
}

// ── department / project / provider ────────────────────────────────────────

func TestDepartmentAdapter_RoundTripsDefaultEngineProfile(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDepartment, "d-1", func(dest any) {
		*dest.(*department_entity.Department) = department_entity.Department{
			ID: 2, Name: "Ops", DefaultEngineProfileID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "d-1"},
		}
	})
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().Find(gomock.Any(), int64(3)).Return(&engine_profile_entity.EngineProfile{
		ID: 3, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ep-1"},
	}, nil)
	engine_profile_repo.RegisterEngineProfile(profiles)

	out, err := departmentAdapter{}.load(context.Background(), "d-1")
	require.NoError(t, err)
	var payload syncwire.DepartmentPayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "ep-1", payload.DefaultEngineProfileSyncID)

	assert.Contains(t, departmentAdapter{}.refs(&inbound{Payload: out.Payload}),
		ref{Kind: syncwire.KindEngineProfile, SyncID: "ep-1"})
}

func TestDepartmentAdapter_ApplyWritesDefaultEngineThroughTheNarrowSetter(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateMisses(state, syncwire.KindDepartment, "d-1")
	syncstate_repo.RegisterSyncState(state)
	depts := mock_department_repo.NewMockDepartmentRepo(ctrl)
	depts.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *department_entity.Department) error { d.ID = 7; return nil })
	depts.EXPECT().UpdateDefaultEngineProfile(gomock.Any(), int64(7), int64(3)).Return(nil)
	department_repo.RegisterDepartment(depts)

	require.NoError(t, departmentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDepartment, SyncID: "d-1",
		Payload: []byte(`{"name":"Ops","default_engine_profile_sync_id":"ep-1"}`),
	}, map[string]int64{"engine_profile:ep-1": 3}))
}

func TestDepartmentAdapter_GivenEmptyDefaultEngine_ThenItClearsTheLocalOne(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDepartment, "d-1", func(dest any) {
		*dest.(*department_entity.Department) = department_entity.Department{ID: 7, DefaultEngineProfileID: 3,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "d-1"}}
	})
	syncstate_repo.RegisterSyncState(state)
	depts := mock_department_repo.NewMockDepartmentRepo(ctrl)
	depts.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	depts.EXPECT().UpdateDefaultEngineProfile(gomock.Any(), int64(7), int64(0)).Return(nil)
	department_repo.RegisterDepartment(depts)

	require.NoError(t, departmentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDepartment, SyncID: "d-1",
		Payload: []byte(`{"name":"Ops","default_engine_profile_sync_id":""}`),
	}, map[string]int64{}))
}

func TestProjectAdapter_RoundTripsDefaultDevice(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindProject, "p-1", func(dest any) {
		*dest.(*project_entity.Project) = project_entity.Project{ID: 5, Name: "Atlas",
			DefaultDeviceFingerprint: "sha256:dev-a", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "p-1"}}
	})
	syncstate_repo.RegisterSyncState(state)
	out, err := projectAdapter{}.load(context.Background(), "p-1")
	require.NoError(t, err)
	var payload syncwire.ProjectPayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "sha256:dev-a", payload.DefaultDeviceFingerprint)

	state2 := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state2, syncwire.KindProject, "p-1", func(dest any) {
		*dest.(*project_entity.Project) = project_entity.Project{ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "p-1"}}
	})
	syncstate_repo.RegisterSyncState(state2)
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	projects.EXPECT().SetDefaultDevice(gomock.Any(), int64(5), devicefp.Carrier("sha256:dev-a")).Return(nil)
	project_repo.RegisterProject(projects)
	require.NoError(t, projectAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProject, SyncID: "p-1", Payload: out.Payload}, map[string]int64{}))
}

func TestProjectAdapter_GivenExplicitEmptyDefaultDevice_ThenItClearsTheLocalOne(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindProject, "p-1", func(dest any) {
		*dest.(*project_entity.Project) = project_entity.Project{ID: 5, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "p-1"}}
	})
	syncstate_repo.RegisterSyncState(state)
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	projects.EXPECT().SetDefaultDevice(gomock.Any(), int64(5), devicefp.Carrier("")).Return(nil)
	project_repo.RegisterProject(projects)
	require.NoError(t, projectAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProject, SyncID: "p-1",
		Payload: []byte(`{"name":"x","default_device_fingerprint":""}`)}, map[string]int64{}))
}

func TestLLMProviderAdapter_RoundTripsReach(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindLLMProvider, "pk", func(dest any) {
		*dest.(*llm_provider_entity.LLMProvider) = llm_provider_entity.LLMProvider{
			ID: 8, ProviderKey: "pk", ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:dev-a"]`,
		}
	})
	syncstate_repo.RegisterSyncState(state)
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().FindByKey(gomock.Any(), gomock.Any()).Return(nil, nil)
	providers.EXPECT().ListModels(gomock.Any(), int64(8)).Return(nil, nil)
	llm_provider_repo.RegisterLLMProvider(providers)

	out, err := llmProviderAdapter{}.load(context.Background(), "pk")
	require.NoError(t, err)
	var payload syncwire.LLMProviderPayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"sha256:dev-a"}}, payload.Reach)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider, out.Payload))

	providers2 := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers2.EXPECT().UpsertFromSync(gomock.Any(), gomock.Any(), gomock.Any(), "devices", `["sha256:dev-a"]`).Return(nil)
	llm_provider_repo.RegisterLLMProvider(providers2)
	require.NoError(t, llmProviderAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindLLMProvider, SyncID: "pk", Payload: out.Payload}, nil))
}

// 本机那两列坏了时,上行照原样带出去:换成「任何设备」会把一家限定设备的供应商放开给
// 整个账号。对端落地时会拒绝它(见下一条),派发与租约也当作连不到。
func TestLLMProviderAdapter_GivenCorruptReach_ThenUplinkDoesNotWidenIt(t *testing.T) {
	cases := []struct {
		name      string
		mode, raw string
		want      syncwire.LLMProviderReach
	}{
		{"empty mode", "", `["sha256:dev-a"]`, syncwire.LLMProviderReach{Mode: ""}},
		{"unknown mode", "nearby", `["sha256:dev-a"]`, syncwire.LLMProviderReach{Mode: "nearby"}},
		{"unreadable device list", "devices", `["sha256:dev-a"`, syncwire.LLMProviderReach{Mode: "devices"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			stateFinds(state, syncwire.KindLLMProvider, "pk", func(dest any) {
				*dest.(*llm_provider_entity.LLMProvider) = llm_provider_entity.LLMProvider{
					ID: 8, ProviderKey: "pk", ReachMode: tc.mode, ReachDevicesJSON: tc.raw,
				}
			})
			syncstate_repo.RegisterSyncState(state)
			providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
			providers.EXPECT().FindByKey(gomock.Any(), gomock.Any()).Return(nil, nil)
			providers.EXPECT().ListModels(gomock.Any(), int64(8)).Return(nil, nil)
			llm_provider_repo.RegisterLLMProvider(providers)

			out, err := llmProviderAdapter{}.load(context.Background(), "pk")
			require.NoError(t, err)
			var payload syncwire.LLMProviderPayload
			require.NoError(t, json.Unmarshal(out.Payload, &payload))
			assert.Equal(t, tc.want, payload.Reach)
		})
	}
}

// 收到空的或不认识的模式时不落库,本机原来的值不动。
func TestLLMProviderAdapter_GivenInvalidReachMode_ThenApplyFailsBeforeUpsert(t *testing.T) {
	for _, mode := range []string{"", "nearby"} {
		t.Run("mode "+mode, func(t *testing.T) {
			llm_provider_repo.RegisterLLMProvider(mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t)))
			err := llmProviderAdapter{}.apply(context.Background(), &inbound{
				Kind: syncwire.KindLLMProvider, SyncID: "pk",
				Payload: []byte(`{"name":"n","reach":{"mode":"` + mode + `","devices":["sha256:dev-a"]}}`)}, nil)
			assert.Error(t, err)
		})
	}
}

func TestLLMProviderAdapter_GivenDevicesReachWithoutDevices_ThenApplyFailsBeforeUpsert(t *testing.T) {
	ctrl := gomock.NewController(t)
	llm_provider_repo.RegisterLLMProvider(mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl))
	err := llmProviderAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindLLMProvider, SyncID: "pk",
		Payload: []byte(`{"name":"n","reach":{"mode":"devices"}}`)}, nil)
	assert.Error(t, err)
}

func TestLLMProviderAdapter_GivenExplicitAnyReach_ThenItClearsTheLocalDeviceList(t *testing.T) {
	ctrl := gomock.NewController(t)
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().UpsertFromSync(gomock.Any(), gomock.Any(), gomock.Any(), "any", "[]").Return(nil)
	llm_provider_repo.RegisterLLMProvider(providers)
	require.NoError(t, llmProviderAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindLLMProvider, SyncID: "pk",
		Payload: []byte(`{"name":"n","reach":{"mode":"any"}}`)}, nil))
}

// ── device_pref / device_cli_path ───────────────────────────────────────────

func TestDevicePrefAdapter_LoadUsesFingerprintColumn(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDevicePref, "dp-1", func(dest any) {
		*dest.(*device_pref_entity.DevicePref) = device_pref_entity.DevicePref{
			DeviceFingerprint: "sha256:dev-a", LabelsJSON: `["gpu","home"]`, SortOrder: 2,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "dp-1"},
		}
	})
	syncstate_repo.RegisterSyncState(state)
	out, err := devicePrefAdapter{}.load(context.Background(), "dp-1")
	require.NoError(t, err)
	assert.Equal(t, devicefp.Carrier("sha256:dev-a"), out.AgentredFingerprint)
	assert.JSONEq(t, `{"labels":["gpu","home"],"sort_order":2}`, string(out.Payload))
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindDevicePref, out.Payload))
}

func TestDevicePrefAdapter_ApplyCreatesRowForANewDevice(t *testing.T) {
	ctrl := gomock.NewController(t)
	prefs := mock_device_pref_repo.NewMockDevicePrefRepo(ctrl)
	prefs.EXPECT().List(gomock.Any()).Return(nil, nil)
	var created *device_pref_entity.DevicePref
	prefs.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *device_pref_entity.DevicePref) error { created = p; return nil })
	device_pref_repo.RegisterDevicePref(prefs)

	require.NoError(t, devicePrefAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDevicePref, SyncID: "dp-1", AgentredFingerprint: "sha256:dev-a",
		Payload: []byte(`{"labels":[" gpu ","gpu",""],"sort_order":3}`)}, nil))
	assert.Equal(t, "dp-1", created.SyncID)
	assert.Equal(t, devicefp.Carrier("sha256:dev-a"), created.DeviceFingerprint)
	assert.Equal(t, []string{"gpu"}, created.Labels(), "标签在边界归一")
	assert.Equal(t, 3, created.SortOrder)
}

func TestDevicePrefAdapter_ApplyOnHeldDeviceUsesNarrowSetters(t *testing.T) {
	ctrl := gomock.NewController(t)
	prefs := mock_device_pref_repo.NewMockDevicePrefRepo(ctrl)
	prefs.EXPECT().List(gomock.Any()).Return([]*device_pref_entity.DevicePref{{
		ID: 1, DeviceFingerprint: "sha256:dev-a", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "dp-local"},
	}}, nil)
	prefs.EXPECT().SetLabels(gomock.Any(), devicefp.Carrier("sha256:dev-a"), `["gpu"]`).Return(nil)
	prefs.EXPECT().SetSortOrder(gomock.Any(), devicefp.Carrier("sha256:dev-a"), 4).Return(nil)
	device_pref_repo.RegisterDevicePref(prefs)

	require.NoError(t, devicePrefAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDevicePref, SyncID: "dp-remote", AgentredFingerprint: "sha256:dev-a",
		Payload: []byte(`{"labels":["gpu"],"sort_order":4}`)}, nil))
}

func TestDevicePrefAdapter_GivenNoFingerprint_ThenApplyFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	device_pref_repo.RegisterDevicePref(mock_device_pref_repo.NewMockDevicePrefRepo(ctrl))
	assert.Error(t, devicePrefAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDevicePref, SyncID: "dp-1", Payload: []byte(`{"labels":[]}`)}, nil))
}

func TestDeviceCLIPathAdapter_LoadUsesNaturalKeyColumns(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDeviceCLIPath, "cp-1", func(dest any) {
		*dest.(*device_pref_entity.CLIPathOverride) = device_pref_entity.CLIPathOverride{
			RuntimeType: "claudecode", DeviceFingerprint: "sha256:dev-a", CLIPath: "/opt/claude",
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "cp-1"},
		}
	})
	syncstate_repo.RegisterSyncState(state)
	out, err := deviceCLIPathAdapter{}.load(context.Background(), "cp-1")
	require.NoError(t, err)
	assert.Equal(t, "claudecode", out.ScopeSyncID, "运行时类型在 scope 列")
	assert.Equal(t, devicefp.Carrier("sha256:dev-a"), out.AgentredFingerprint)
	assert.JSONEq(t, `{"cli_path":"/opt/claude"}`, string(out.Payload))
}

func TestDeviceCLIPathAdapter_ApplyCreatesThenRemoveDeletes(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDeviceCLIPath, "cp-1", func(dest any) {
		*dest.(*device_pref_entity.CLIPathOverride) = device_pref_entity.CLIPathOverride{ID: 6}
	})
	syncstate_repo.RegisterSyncState(state)
	paths := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
	paths.EXPECT().Find(gomock.Any(), "claudecode", devicefp.Carrier("sha256:dev-a")).Return(nil, nil)
	var created *device_pref_entity.CLIPathOverride
	paths.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *device_pref_entity.CLIPathOverride) error { created = o; return nil })
	paths.EXPECT().Delete(gomock.Any(), int64(6)).Return(nil)
	device_pref_repo.RegisterCLIPath(paths)

	require.NoError(t, deviceCLIPathAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDeviceCLIPath, SyncID: "cp-1", ScopeSyncID: "claudecode", AgentredFingerprint: "sha256:dev-a",
		Payload: []byte(`{"cli_path":"/opt/claude"}`)}, nil))
	assert.Equal(t, "cp-1", created.SyncID)
	assert.Equal(t, "/opt/claude", created.CLIPath)
	assert.Equal(t, consts.ACTIVE, created.Status)

	require.NoError(t, deviceCLIPathAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindDeviceCLIPath, SyncID: "cp-1", DeletedAt: 1}))
}

func TestDeviceCLIPathAdapter_GivenHeldNaturalKey_ThenOnlyThePathIsUpdated(t *testing.T) {
	ctrl := gomock.NewController(t)
	paths := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
	paths.EXPECT().Find(gomock.Any(), "codex", devicefp.Carrier("sha256:dev-a")).
		Return(&device_pref_entity.CLIPathOverride{ID: 2, RuntimeType: "codex", DeviceFingerprint: "sha256:dev-a"}, nil)
	paths.EXPECT().UpdatePath(gomock.Any(), int64(2), "/new/codex").Return(nil)
	device_pref_repo.RegisterCLIPath(paths)
	require.NoError(t, deviceCLIPathAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDeviceCLIPath, SyncID: "cp-remote", ScopeSyncID: "codex", AgentredFingerprint: "sha256:dev-a",
		Payload: []byte(`{"cli_path":"/new/codex"}`)}, nil))
}

func TestDeviceCLIPathAdapter_GivenRuntimeWithoutCLI_ThenApplyFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	paths := mock_device_pref_repo.NewMockCLIPathRepo(ctrl)
	paths.EXPECT().Find(gomock.Any(), "hermes", gomock.Any()).Return(nil, nil).AnyTimes()
	device_pref_repo.RegisterCLIPath(paths)
	assert.Error(t, deviceCLIPathAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindDeviceCLIPath, SyncID: "cp-1", ScopeSyncID: "hermes", AgentredFingerprint: "sha256:dev-a",
		Payload: []byte(`{"cli_path":"/x"}`)}, nil))
}

func TestAgentAdapter_ApplyNewRowWritesEngineSettingsAfterCreate(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateMisses(state, syncwire.KindAgent, "ag-new")
	syncstate_repo.RegisterSyncState(state)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	gomock.InOrder(
		agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, a *agent_entity.Agent) error { a.ID = 12; return nil }),
		agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, a *agent_entity.Agent) error {
				assert.Equal(t, int64(12), a.ID, "窄写口要拿到刚建好的本地 id")
				assert.Equal(t, int64(3), a.EngineProfileID)
				return nil
			}),
	)
	agent_repo.RegisterAgent(agents)

	require.NoError(t, (&agentAdapter{}).apply(context.Background(), &inbound{
		Kind: syncwire.KindAgent, SyncID: "ag-new",
		Payload: []byte(`{"name":"Nova","memory_enabled":true,"engine":{"engine_profile_sync_id":"ep-1","exec_constraint":{"mode":"any"}}}`),
	}, map[string]int64{"engine_profile:ep-1": 3}))
}

func TestDevicePrefAdapter_RemoveSoftDeletesTheRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindDevicePref, "dp-1", func(dest any) {
		*dest.(*device_pref_entity.DevicePref) = device_pref_entity.DevicePref{ID: 9, DeviceFingerprint: "sha256:dev-a"}
	})
	syncstate_repo.RegisterSyncState(state)
	prefs := mock_device_pref_repo.NewMockDevicePrefRepo(ctrl)
	prefs.EXPECT().Delete(gomock.Any(), int64(9)).Return(nil)
	device_pref_repo.RegisterDevicePref(prefs)

	require.NoError(t, devicePrefAdapter{}.remove(context.Background(), &inbound{
		Kind: syncwire.KindDevicePref, SyncID: "dp-1", DeletedAt: 1}))
}

// TestEngineProfileAdapter_ApplyReplacesStoredConfigWholesale 下行的 config 整体替换
// 本地那一份：载荷里有的键落地，本地原有而载荷缺席的键变空；落库时列与字段一致。
func TestEngineProfileAdapter_ApplyReplacesStoredConfigWholesale(t *testing.T) {
	cases := []struct {
		name     string
		payload  string
		wantCol  string
		wantMode string
	}{
		{
			name:     "config 里的键落地、缺席的键变空",
			payload:  `{"type":"codex","name":"Codex","config":{"sandbox":"read-only"}}`,
			wantCol:  `{"sandbox":"read-only"}`,
			wantMode: "read-only",
		},
		{
			name:    "缺整个 config 等同 {}",
			payload: `{"type":"codex","name":"Codex"}`,
			wantCol: `{}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			// FindRow 是裸读：只有 config_json 列有值，独占字段（gorm:"-"）恒为零。
			stateFinds(state, syncwire.KindEngineProfile, "ep-1", func(dest any) {
				*dest.(*engine_profile_entity.EngineProfile) = engine_profile_entity.EngineProfile{
					ID: 9, Type: "codex", Name: "Codex", EnvJSON: "{}",
					ConfigJSON: `{"sandbox":"danger-full-access","approval":"never"}`,
					SyncMeta:   syncmeta_entity.SyncMeta{SyncID: "ep-1"},
				}
			})
			syncstate_repo.RegisterSyncState(state)
			profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
			var updated *engine_profile_entity.EngineProfile
			profiles.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, p *engine_profile_entity.EngineProfile) error { updated = p; return nil })
			engine_profile_repo.RegisterEngineProfile(profiles)

			require.NoError(t, engineProfileAdapter{}.apply(context.Background(), &inbound{
				Kind: syncwire.KindEngineProfile, SyncID: "ep-1", Payload: []byte(c.payload),
			}, nil))
			require.NotNil(t, updated)
			assert.Equal(t, c.wantMode, updated.Sandbox)
			assert.Empty(t, updated.Approval, "本地原有、载荷缺席的键必须变空")
			require.NoError(t, updated.MarshalConfig())
			assert.JSONEq(t, c.wantCol, updated.ConfigJSON)
		})
	}
}

// TestEngineProfileAdapter_GivenBadConfig_ThenApplyFailsWithoutWriting config 不是
// 对象、或替换后过不了既有校验时，这一条应用失败，一次写口都不碰——本地原值不变。
// 仓储 mock 没有任何期望：Create / Update 一旦被调用 gomock 当场失败。
func TestEngineProfileAdapter_GivenBadConfig_ThenApplyFailsWithoutWriting(t *testing.T) {
	cases := map[string]string{
		"config 是字符串":          `{"type":"claudecode","name":"Claude","config":"{\"sandbox\":\"read-only\"}"}`,
		"config 是数组":           `{"type":"claudecode","name":"Claude","config":[]}`,
		"claudecode 带 sandbox": `{"type":"claudecode","name":"Claude","config":{"sandbox":"read-only"}}`,
		"非法权限模式":               `{"type":"claudecode","name":"Claude","config":{"defaultPermissionMode":"yolo"}}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			state.EXPECT().FindRow(gomock.Any(), syncwire.KindEngineProfile, "ep-1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
					*dest.(*engine_profile_entity.EngineProfile) = engine_profile_entity.EngineProfile{
						ID: 9, Type: "claudecode", Name: "Claude",
						ConfigJSON: `{"defaultPermissionMode":"bypassPermissions"}`,
						SyncMeta:   syncmeta_entity.SyncMeta{SyncID: "ep-1"},
					}
					return true, nil
				}).AnyTimes()
			syncstate_repo.RegisterSyncState(state)
			engine_profile_repo.RegisterEngineProfile(mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl))

			assert.Error(t, engineProfileAdapter{}.apply(context.Background(), &inbound{
				Kind: syncwire.KindEngineProfile, SyncID: "ep-1", Payload: []byte(payload),
			}, nil))
		})
	}
}

// TestEngineProfileAdapter_ApplyLandsModelKeyAndACPIdentity 下行方向：model_key 落回
// LLMModelKey（与 provider_key 一样只搬字符串），acp 的两个启动字段原样落回实体——
// 漏掉后者，别的设备同步来的 acp 配置在本机连一条可执行命令都没有。
func TestEngineProfileAdapter_ApplyLandsModelKeyAndACPIdentity(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateMisses(state, syncwire.KindEngineProfile, "ep-acp")
	syncstate_repo.RegisterSyncState(state)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	var created *engine_profile_entity.EngineProfile
	profiles.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *engine_profile_entity.EngineProfile) error { created = p; return nil })
	engine_profile_repo.RegisterEngineProfile(profiles)

	require.NoError(t, engineProfileAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindEngineProfile, SyncID: "ep-acp",
		Payload: []byte(`{"type":"acp","name":"Gemini","provider_key":"google-main","model_key":"gemini-pro",` +
			`"config":{"acpCommand":"gemini","acpArgs":["--acp"]}}`),
	}, nil))
	require.NotNil(t, created)
	assert.Equal(t, "google-main", created.LLMProviderKey)
	assert.Equal(t, "gemini-pro", created.LLMModelKey)
	assert.Equal(t, "gemini", created.ACPCommand)
	assert.Equal(t, []string{"--acp"}, created.ACPArgs)
}

// TestEngineProfileAdapter_LoadCarriesACPIdentity acp 的启动字段是账号级身份，随配置
// 载荷上行，不走 device_cli_path 那条每设备覆盖通路。
func TestEngineProfileAdapter_LoadCarriesACPIdentity(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	stateFinds(state, syncwire.KindEngineProfile, "ep-acp", func(dest any) {
		*dest.(*engine_profile_entity.EngineProfile) = engine_profile_entity.EngineProfile{
			ID: 12, Type: "acp", Name: "Gemini",
			ConfigJSON: `{"acpCommand":"npx","acpArgs":["-y","@agentclientprotocol/codex-acp"]}`,
			SyncMeta:   syncmeta_entity.SyncMeta{SyncID: "ep-acp"},
		}
	})
	syncstate_repo.RegisterSyncState(state)

	out, err := engineProfileAdapter{}.load(context.Background(), "ep-acp")
	require.NoError(t, err)
	require.NotNil(t, out)
	var payload syncwire.EngineProfilePayload
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "npx", payload.Config.ACPCommand)
	assert.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp"}, payload.Config.ACPArgs)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindEngineProfile, out.Payload))
}
