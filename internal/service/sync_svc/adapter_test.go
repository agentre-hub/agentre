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
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// TestProjectAdapter_LoadTranslatesParentToSyncIDAndOmitsLocalPath R2：项目的父项目
// 在载荷里是父项目的**同步标识**，不是本地自增 ID；本机路径（决策 6）与状态位一律
// 不进载荷。
func TestProjectAdapter_LoadTranslatesParentToSyncIDAndOmitsLocalPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProject, "proj-child", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_entity.Project)
			*row = project_entity.Project{
				ID: 5, ParentID: 4, Name: "Child", Path: "/Users/me/secret-repo",
				SortOrder: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-child", SyncVersion: 7},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, Name: "Parent", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-parent"},
	}, nil)
	project_repo.RegisterProject(projects)

	out, err := projectAdapter{}.load(context.Background(), "proj-child")
	require.NoError(t, err)
	require.NotNil(t, out)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "proj-parent", payload["parent_sync_id"])
	assert.NotContains(t, payload, "path", "本机路径只上报、不同步（决策 6）")
	assert.NotContains(t, payload, "parent_id", "载荷里不出现任何本地自增 ID")
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindProject, out.Payload))
}

// TestProjectAdapter_ApplyLandsAsLocalPathMissing R10：同步进来的项目不带源端本机
// 路径，落成「本机未配置路径」状态。
func TestProjectAdapter_ApplyLandsAsLocalPathMissing(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProject, "proj-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	var created *project_entity.Project
	projects.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p *project_entity.Project) error { created = p; return nil })
	projects.EXPECT().SetDefaultDevice(gomock.Any(), gomock.Any(), devicefp.Carrier("")).Return(nil)
	project_repo.RegisterProject(projects)

	err := projectAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProject, SyncID: "proj-1", Version: 3,
		Payload: []byte(`{"name":"Landed","sort_order":1,"default_device_fingerprint":""}`),
	}, map[string]int64{})

	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, "proj-1", created.SyncID, "沿用源端的同步标识（R1）")
	assert.Empty(t, created.Path)
	assert.True(t, created.LocalPathMissing)
	assert.Equal(t, consts.ACTIVE, created.Status)
}

// TestLLMProviderAdapter_LoadCarriesCredentialAndNestedModels verifies the new
// account object keeps provider_key as its sync identity and nests its local
// model catalog at the sync boundary.
func TestLLMProviderAdapter_LoadCarriesCredentialAndNestedModels(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindLLMProvider, "provider-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*llm_provider_entity.LLMProvider) = llm_provider_entity.LLMProvider{
				ID: 8, ProviderKey: "provider-1", Name: "Primary", Type: "anthropic",
				BaseURL: "https://api.example", Enabled: llm_provider_entity.EnabledOn,
				DefaultModelKey: "model-1", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "provider-1"},
				ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	// 桌面端 key 住钥匙串、SQLite 列为空：上行 key 必须经仓储从钥匙串读出，不能取 FindRow 的裸列。
	providers.EXPECT().FindByKey(gomock.Any(), "provider-1").Return(&llm_provider_entity.LLMProvider{
		ID: 8, ProviderKey: "provider-1", APIKey: "sk-secret",
	}, nil)
	providers.EXPECT().ListModels(gomock.Any(), int64(8)).Return([]*llm_provider_model_entity.LLMProviderModel{{
		ModelKey: "model-1", ModelID: "claude-sonnet", Name: "Sonnet", ContextWindow: 200000,
		MaxOutput: 8192, Enabled: llm_provider_model_entity.EnabledOn,
	}}, nil)
	llm_provider_repo.RegisterLLMProvider(providers)

	out, err := llmProviderAdapter{}.load(context.Background(), "provider-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "provider-1", out.SyncID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindLLMProvider, out.Payload))
	assert.JSONEq(t, `{"name":"Primary","type":"anthropic","base_url":"https://api.example","api_key":"sk-secret","default_model_key":"model-1","enabled":true,"models":[{"model_key":"model-1","model_id":"claude-sonnet","name":"Sonnet","enabled":true,"context_window":200000,"max_output":8192}],"reach":{"mode":"any"}}`,
		string(out.Payload))
}

// TestLLMProviderAdapter_ApplySplitsNestedModels verifies a server payload is
// restored into the existing local provider/model tables by the repository
// boundary rather than introducing a second local source of truth.
func TestLLMProviderAdapter_ApplySplitsNestedModels(t *testing.T) {
	ctrl := gomock.NewController(t)
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().UpsertFromSync(gomock.Any(), gomock.Any(), gomock.Any(), "any", "[]").DoAndReturn(
		func(_ context.Context, provider *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, _, _ string) error {
			assert.Equal(t, "provider-1", provider.ProviderKey)
			assert.Equal(t, "sk-secret", provider.APIKey)
			require.Len(t, models, 1)
			assert.Equal(t, "model-1", models[0].ModelKey)
			assert.Equal(t, "claude-sonnet", models[0].ModelID)
			return nil
		})
	llm_provider_repo.RegisterLLMProvider(providers)

	err := llmProviderAdapter{}.apply(context.Background(), &inbound{Kind: syncwire.KindLLMProvider, SyncID: "provider-1",
		Payload: []byte(`{"name":"Primary","type":"anthropic","base_url":"https://api.example","api_key":"sk-secret","default_model_key":"model-1","enabled":true,"models":[{"model_key":"model-1","model_id":"claude-sonnet","enabled":true}],"reach":{"mode":"any"}}`)}, nil)
	require.NoError(t, err)
}

// 对端停用的供应商与模型下行后仍停用，校验过的 reach 和它们一起交给同一个事务写口。
func TestLLMProviderAdapter_ApplyKeepsDisabledProviderAndModelsDisabled(t *testing.T) {
	ctrl := gomock.NewController(t)
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().UpsertFromSync(gomock.Any(), gomock.Any(), gomock.Any(), "devices", `["sha256:a"]`).DoAndReturn(
		func(_ context.Context, provider *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, _, _ string) error {
			assert.Equal(t, llm_provider_entity.EnabledOff, provider.Enabled)
			require.Len(t, models, 1)
			assert.Equal(t, llm_provider_model_entity.EnabledOff, models[0].Enabled)
			return nil
		})
	llm_provider_repo.RegisterLLMProvider(providers)

	err := llmProviderAdapter{}.apply(context.Background(), &inbound{Kind: syncwire.KindLLMProvider, SyncID: "provider-1",
		Payload: []byte(`{"name":"Primary","type":"anthropic","base_url":"https://api.example","api_key":"","default_model_key":"","enabled":false,"models":[{"model_key":"model-1","model_id":"claude-sonnet","enabled":false}],"reach":{"mode":"devices","devices":["sha256:a"]}}`)}, nil)
	require.NoError(t, err)
}

// Given 供应商下同时有仅文本模型与支持图片模型,
// When  经同步适配器上行 load 与下行 apply（含旧载荷缺省 text_only 键）,
// Then  仅文本标记在双向往返中保留，缺省一律落地为 false（支持图片）。
func TestLLMProviderAdapter_PreservesTextOnlyBothDirections(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindLLMProvider, "provider-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			*dest.(*llm_provider_entity.LLMProvider) = llm_provider_entity.LLMProvider{
				ID: 8, ProviderKey: "provider-1", Name: "Primary", Type: "anthropic",
				BaseURL: "https://api.example", Enabled: llm_provider_entity.EnabledOn,
				DefaultModelKey: "m-text", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "provider-1"},
				ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)

	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().FindByKey(gomock.Any(), "provider-1").Return(&llm_provider_entity.LLMProvider{
		ID: 8, ProviderKey: "provider-1", APIKey: "sk-secret",
	}, nil)
	providers.EXPECT().ListModels(gomock.Any(), int64(8)).Return([]*llm_provider_model_entity.LLMProviderModel{
		{ModelKey: "m-text", ModelID: "deepseek-r1", Name: "R1", Enabled: llm_provider_model_entity.EnabledOn, TextOnly: true},
		{ModelKey: "m-img", ModelID: "claude-sonnet", Name: "Sonnet", Enabled: llm_provider_model_entity.EnabledOn, TextOnly: false},
	}, nil)
	providers.EXPECT().UpsertFromSync(gomock.Any(), gomock.Any(), gomock.Any(), "any", "[]").DoAndReturn(
		func(_ context.Context, _ *llm_provider_entity.LLMProvider, models []*llm_provider_model_entity.LLMProviderModel, _, _ string) error {
			require.Len(t, models, 2)
			assert.True(t, models[0].TextOnly)
			assert.False(t, models[1].TextOnly)
			return nil
		})
	llm_provider_repo.RegisterLLMProvider(providers)

	out, err := llmProviderAdapter{}.load(context.Background(), "provider-1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Primary","type":"anthropic","base_url":"https://api.example","api_key":"sk-secret","default_model_key":"m-text","enabled":true,"models":[{"model_key":"m-text","model_id":"deepseek-r1","name":"R1","enabled":true,"text_only":true},{"model_key":"m-img","model_id":"claude-sonnet","name":"Sonnet","enabled":true}],"reach":{"mode":"any"}}`,
		string(out.Payload))

	err = llmProviderAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindLLMProvider, SyncID: "provider-1", Payload: out.Payload,
	}, nil)
	require.NoError(t, err)
}

// TestProjectAgentAdapter_TranslatesBothEnds R2：成员关系的项目与 Agent 双方都用
// 同步标识表达。
func TestProjectAgentAdapter_TranslatesBothEnds(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectAgent, "pa-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_entity.ProjectAgent)
			*row = project_entity.ProjectAgent{
				ProjectID: 4, AgentID: 2, JoinedAt: 999,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pa-1"},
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
	agents.EXPECT().Find(gomock.Any(), int64(2)).Return(&agent_entity.Agent{
		ID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-1"},
	}, nil)
	agent_repo.RegisterAgent(agents)

	out, err := projectAgentAdapter{}.load(context.Background(), "pa-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(out.Payload, &payload))
	assert.Equal(t, "proj-1", payload["project_sync_id"])
	assert.Equal(t, "agent-1", payload["agent_sync_id"])
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindProjectAgent, out.Payload))
}

// TestProjectAgentAdapter_GivenProjectWithoutSyncID_SkipsTheRow 项目行还在、但它还没
// 拿到同步标识（R12a 的认领失效时就是这样，本机上 21 个项目因此在库里盖着空标识）。
// 此刻这条成员关系**表达不出**它属于哪个项目：照发就是一条 `project_sync_id` 为空串
// 的载荷，server 上那条成员关系此后不属于任何项目——它既不进任何一个项目的成员清单，
// 也不会再被认领（它已经是那个账号的行）。本机不发，等本行拿到标识后的重发。
func TestProjectAgentAdapter_GivenProjectWithoutSyncID_SkipsTheRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectAgent, "pa-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_entity.ProjectAgent)
			*row = project_entity.ProjectAgent{
				ProjectID: 4, AgentID: 2, JoinedAt: 999,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pa-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, Name: "Agentre",
	}, nil)
	project_repo.RegisterProject(projects)
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(2)).Return(&agent_entity.Agent{
		ID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-1"},
	}, nil)
	agent_repo.RegisterAgent(agents)

	out, err := projectAgentAdapter{}.load(context.Background(), "pa-1")
	require.NoError(t, err)
	assert.Nil(t, out, "引用表达不出来时一条都不发")
}

// TestProjectAgentAdapter_GivenAgentWithoutSyncID_SkipsTheRow 同一个口子的另一半：
// Agent 那一行在、但没有同步标识。空引用的成员关系在 server 上是一个不入任何清单的
// 孤儿行，宁可先不发。
func TestProjectAgentAdapter_GivenAgentWithoutSyncID_SkipsTheRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectAgent, "pa-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_entity.ProjectAgent)
			*row = project_entity.ProjectAgent{
				ProjectID: 4, AgentID: 2, JoinedAt: 999,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pa-1"},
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
	agents.EXPECT().Find(gomock.Any(), int64(2)).Return(&agent_entity.Agent{ID: 2, Name: "CEO"}, nil)
	agent_repo.RegisterAgent(agents)

	out, err := projectAgentAdapter{}.load(context.Background(), "pa-1")
	require.NoError(t, err)
	assert.Nil(t, out, "引用表达不出来时一条都不发")
}

// TestProjectLocationAdapter_GivenProjectWithoutSyncID_SkipsTheRow 同一条规则用在
// 路径记录上：项目没有同步标识时，它的**自然键**（项目标识 × 指纹）只能退化成空串，
// 而 server 那边空作用域的行会彼此碰撞（同指纹的第二条被自然键合并掉）——不发。
func TestProjectLocationAdapter_GivenProjectWithoutSyncID_SkipsTheRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectLocation, "loc-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_location_entity.ProjectLocation)
			*row = project_location_entity.ProjectLocation{
				ID: 6, ProjectID: 4, DeviceFingerprint: "fp-builder", Path: "/srv/repo",
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "loc-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{ID: 4, Name: "Agentre"}, nil)
	project_repo.RegisterProject(projects)

	out, err := projectLocationAdapter{}.load(context.Background(), "loc-1")
	require.NoError(t, err)
	assert.Nil(t, out, "引用表达不出来时一条都不发")
}

// TestProjectLocationAdapter_CarriesNaturalKeyOutsidePayload R4b/决策 26：路径记录的
// 账号内自然键（项目同步标识, agentred 指纹）走上行项的顶层字段，server 据此合并。
func TestProjectLocationAdapter_CarriesNaturalKeyOutsidePayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectLocation, "loc-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
			row := dest.(*project_location_entity.ProjectLocation)
			*row = project_location_entity.ProjectLocation{
				ID: 6, ProjectID: 4, DeviceFingerprint: "fp-builder", Path: "/srv/repo",
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "loc-1"},
			}
			return true, nil
		})
	syncstate_repo.RegisterSyncState(state)
	projects := mock_project_repo.NewMockProjectRepo(ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(4)).Return(&project_entity.Project{
		ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "proj-1"},
	}, nil)
	project_repo.RegisterProject(projects)

	out, err := projectLocationAdapter{}.load(context.Background(), "loc-1")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "proj-1", out.ScopeSyncID)
	assert.Equal(t, devicefp.Carrier("fp-builder"), out.AgentredFingerprint)
	assert.JSONEq(t, `{"path":"/srv/repo"}`, string(out.Payload))
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindProjectLocation, out.Payload))
}

// TestProjectLocationAdapter_ApplyResolvesDeviceIDWhenPaired 决策 26/34：device_id 是
// 「由指纹解析出的本地缓存」，本机已配对那台 agentred 时**落地当场就该解析出来**，
// 而不是等用户点开项目设置的「位置」页签才回填——决策 34 的「本机没路径就落到配了
// 路径的那一档」与两个 cwd 解析点都按 device_id 查行（FindByProjectAndDevice），
// 缓存空着它们就一律判成「这台机器上没配这个项目的路径」。
func TestProjectLocationAdapter_ApplyResolvesDeviceIDWhenPaired(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectLocation, "loc-1", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	paired := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
	paired.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
		{ID: 9, DaemonFingerprint: "fp-builder"},
	}, nil).AnyTimes()
	remote_device_repo.RegisterPairedAgentred(paired)

	locations := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	locations.EXPECT().FindByProjectAndFingerprint(gomock.Any(), int64(4), devicefp.Carrier("fp-builder")).Return(nil, nil)
	var created *project_location_entity.ProjectLocation
	locations.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *project_location_entity.ProjectLocation) error {
			created = row
			return nil
		})
	project_location_repo.RegisterProjectLocation(locations)

	err := projectLocationAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProjectLocation, SyncID: "loc-1",
		ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
		Payload: []byte(`{"path":"/srv/repo"}`),
	}, map[string]int64{ref{Kind: syncwire.KindProject, SyncID: "proj-1"}.key(): 4})
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, "9", created.DeviceID, "已配对：落地当场解析出本地缓存")
	assert.Equal(t, devicefp.Carrier("fp-builder"), created.DeviceFingerprint, "身份仍然是指纹")
}

// TestProjectLocationAdapter_ApplyLeavesDeviceIDEmptyWhenUnpaired R2b：本机没配对
// 那台 agentred 时缓存留空——行本身照常留着，只是不参与解析、不呈现。
func TestProjectLocationAdapter_ApplyLeavesDeviceIDEmptyWhenUnpaired(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectLocation, "loc-2", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	paired := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
	paired.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	remote_device_repo.RegisterPairedAgentred(paired)

	locations := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	locations.EXPECT().FindByProjectAndFingerprint(gomock.Any(), int64(4), devicefp.Carrier("fp-unknown")).Return(nil, nil)
	var created *project_location_entity.ProjectLocation
	locations.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *project_location_entity.ProjectLocation) error {
			created = row
			return nil
		})
	project_location_repo.RegisterProjectLocation(locations)

	err := projectLocationAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProjectLocation, SyncID: "loc-2",
		ScopeSyncID: "proj-1", AgentredFingerprint: "fp-unknown",
		Payload: []byte(`{"path":"/srv/repo"}`),
	}, map[string]int64{ref{Kind: syncwire.KindProject, SyncID: "proj-1"}.key(): 4})
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Empty(t, created.DeviceID)
}

// TestProjectLocationAdapter_GivenNaturalKeyHeldLocally_TakesOverThatRow 两端各自为
// 同一个（项目, agentred 指纹）建了一行，带着不同的同步标识落在同一个自然键上
// （R4b）。本机那一行还占着 uniq_project_locations_proj_fingerprint，硬插会撞唯一
// 索引，抛出一个原始的 SQLite 错误——而这正好发生在「合并落败方」这一类行上。
//
// 自然键就是身份：接管本机那一行（改写正文并让它跟随账号里胜出的那个同步标识），
// 不为同一件事再插一行。兄弟适配器 projectAgentAdapter 早就这么处理同类冲突了。
func TestProjectLocationAdapter_GivenNaturalKeyHeldLocally_TakesOverThatRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectLocation, "loc-remote", gomock.Any()).
		Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	paired := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
	paired.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	remote_device_repo.RegisterPairedAgentred(paired)

	locations := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	locations.EXPECT().FindByProjectAndFingerprint(gomock.Any(), int64(4), devicefp.Carrier("fp-builder")).Return(
		&project_location_entity.ProjectLocation{
			ID: 11, ProjectID: 4, Path: "/old", DeviceFingerprint: "fp-builder",
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "loc-local"},
		}, nil)
	var saved *project_location_entity.ProjectLocation
	locations.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *project_location_entity.ProjectLocation) error {
			saved = row
			return nil
		})
	// Create 没有 EXPECT：再插一行就会撞唯一索引。
	project_location_repo.RegisterProjectLocation(locations)

	err := projectLocationAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProjectLocation, SyncID: "loc-remote",
		ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
		Payload: []byte(`{"path":"/srv/repo"}`),
	}, map[string]int64{ref{Kind: syncwire.KindProject, SyncID: "proj-1"}.key(): 4})

	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, int64(11), saved.ID, "接管本机那一行，不新插一行")
	assert.Equal(t, "/srv/repo", saved.Path)
	assert.Equal(t, "loc-remote", saved.SyncID, "自然键上的行跟随账号里胜出的同步标识")
}

// TestProjectAgentAdapter_GivenSamePairAlreadyLocal_KeepsLocalRow 两端各自把同一个
// Agent 加进同一个项目时，两行带着不同的同步标识落在同一个联合主键上：保留本机
// 那一行，不硬插一条撞主键（撞了会把整轮下行带崩）。
func TestProjectAgentAdapter_GivenSamePairAlreadyLocal_KeepsLocalRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindRow(gomock.Any(), syncwire.KindProjectAgent, "pa-remote", gomock.Any()).Return(false, nil)
	syncstate_repo.RegisterSyncState(state)

	members := mock_project_repo.NewMockProjectAgentRepo(ctrl)
	members.EXPECT().ListByProject(gomock.Any(), int64(4)).Return([]*project_entity.ProjectAgent{
		{ProjectID: 4, AgentID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pa-local"}},
	}, nil)
	// CreateFromSync 一次都不该被调用：没有设期望，调到就直接失败。
	project_repo.RegisterProjectAgent(members)

	err := projectAgentAdapter{}.apply(context.Background(), &inbound{
		Kind: syncwire.KindProjectAgent, SyncID: "pa-remote",
		Payload: []byte(`{"project_sync_id":"proj-1","agent_sync_id":"agent-1","joined_at":9}`),
	}, map[string]int64{"project:proj-1": 4, "agent:agent-1": 2})

	require.NoError(t, err)
}

// TestDefaultAdapters_GivenTheVocabulary_ThenEveryKindHasAnAdapterAndAPayloadType
// 把三份注册表钉在一起:词表(syncwire.Kinds)、这里的适配器表、契约里的载荷类型表。
//
// 三者各自漏掉一个 kind 的后果都不报错,只是没有:
//
//   - 适配器表漏了 → 那一类对象入队时被静默丢弃,一端也收不到;
//   - 载荷类型表漏了 → server 那一侧只能回到字符串字面量读写这份 JSON,而「这个
//     kind 的载荷长什么样」重新变成一个没有答案的问题。
//
// 「哪种 kind 对应哪个载荷类型」从前只散落在各适配器的 kind() 方法里 —— 一个 kind
// 与一个私有结构体的对应关系,在这个包之外说不出来。它现在归契约所有,这条守着
// 桌面端这一侧不掉队。
func TestDefaultAdapters_GivenTheVocabulary_ThenEveryKindHasAnAdapterAndAPayloadType(t *testing.T) {
	adapters := defaultAdapters(nil)
	require.Len(t, adapters, len(syncKinds), "适配器表与词表必须一一对应,不多不少")

	for _, kind := range syncKinds {
		a := adapters[kind]
		require.NotNil(t, a, "%s 没有适配器,那一类对象入队时会被静默丢弃", kind)
		assert.Equal(t, kind, a.kind(), "适配器登记在 %s 上,自己报的却是别的类型", kind)

		payload, ok := syncwire.PayloadFor(kind)
		assert.True(t, ok, "%s 在契约里没有载荷类型", kind)
		assert.NotNil(t, payload)
	}
}
