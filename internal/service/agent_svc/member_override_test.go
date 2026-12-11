package agent_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo/mock_department_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// boundProfile 是一份绑了供应商的引擎配置；providerKey 空即走 CLI 自身登录。
func boundProfile(id int64, typ, providerKey string) *engine_profile_entity.EngineProfile {
	p := engineProfile(id, "Engine", typ)
	p.LLMProviderKey = providerKey
	return p
}

func setupOverrideSvc(t *testing.T) (
	context.Context,
	*mock_agent_repo.MockAgentRepo,
	*mock_department_repo.MockDepartmentRepo,
	*mock_engine_profile_repo.MockEngineProfileRepo,
	*mock_llm_provider_repo.MockLLMProviderRepo,
	*agentSvc,
) {
	t.Helper()
	ctx, agentMock, deptMock, profiles, svc := setupEngineSvc(t)
	ctrl := gomock.NewController(t)
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	llm_provider_repo.RegisterLLMProvider(providers)
	return ctx, agentMock, deptMock, profiles, providers, svc
}

// expectCatalog 让成员覆盖的目录核对（一次批量读供应商、一次批量读模型）读到 providerKey（id
// providerID）与 models 里的模型；models 不含某个 key 即该模型已删除。
func expectCatalog(
	providers *mock_llm_provider_repo.MockLLMProviderRepo,
	providerKey string, providerID int64, models ...*llm_provider_model_entity.LLMProviderModel,
) {
	providers.EXPECT().ListByKeysAnyStatus(gomock.Any(), []string{providerKey}).Return(
		map[string]*llm_provider_entity.LLMProvider{providerKey: {ID: providerID, ProviderKey: providerKey}}, nil).AnyTimes()
	byKey := map[string]*llm_provider_model_entity.LLMProviderModel{}
	for _, m := range models {
		byKey[m.ModelKey] = m
	}
	providers.EXPECT().BatchFindModelsByKey(gomock.Any(), gomock.Any()).Return(byKey, nil).AnyTimes()
}

func enabledModel(providerID int64, key string) *llm_provider_model_entity.LLMProviderModel {
	return &llm_provider_model_entity.LLMProviderModel{ProviderID: providerID, ModelKey: key, Enabled: llm_provider_model_entity.EnabledOn}
}

func assertMemberModelSaved(t *testing.T, saved *agent_entity.Agent, want syncwire.MemberOverride) {
	t.Helper()
	require.NotNil(t, saved)
	assert.Equal(t, want, saved.GetMemberOverride())
}

func TestSetMemberModelOverride(t *testing.T) {
	convey.Convey("设置成员的模型覆盖", t, func() {
		ctx, agentMock, deptMock, profiles, providers, svc := setupOverrideSvc(t)
		deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(activeDept(2), nil).AnyTimes()
		profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil).AnyTimes()

		convey.Convey("Given 生效配置绑了供应商 p1 When 选它的固定模型 m1 Then 按供应商来源落库并回带生效值", func() {
			a := member(42, 2, 5)
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			providers.EXPECT().FindByKey(gomock.Any(), "p1").Return(&llm_provider_entity.LLMProvider{ID: 7, ProviderKey: "p1"}, nil)
			providers.EXPECT().FindModelByKey(gomock.Any(), "m1").Return(
				&llm_provider_model_entity.LLMProviderModel{ProviderID: 7, ModelKey: "m1", Enabled: llm_provider_model_entity.EnabledOn}, nil)
			expectCatalog(providers, "p1", 7, enabledModel(7, "m1"))
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
			}})
			assert.True(t, view.ModelOverrideApplicable)
			assert.Equal(t, &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"}, view.ModelOverride)
			assert.Equal(t, MemberModelView{ProviderKey: "p1", ModelKey: "m1"}, view.EffectiveModel)
		})

		convey.Convey("Given 生效配置绑了供应商 p1 When 选「该供应商默认」Then 不查具体模型，按供应商来源存空 modelKey", func() {
			a := member(42, 2, 5)
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1"},
			})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1",
			}})
			assert.True(t, view.ModelOverrideApplicable)
		})

		convey.Convey("Given 生效配置绑的是 p1 When 选 p2 的模型 Then 来源不一致，拒绝且不写", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p2", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 生效配置走 CLI 登录 When 选供应商来源 Then 来源不一致，拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", ""), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 生效配置绑了供应商 When 选 CLI 来源 Then 来源不一致，拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"},
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 生效配置走 CLI 登录 When 选同一运行时的 CLI 模型 Then 落库", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", ""), nil).AnyTimes()
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"},
			})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus",
			}})
			assert.True(t, view.ModelOverrideApplicable)
			assert.Equal(t, "opus", view.EffectiveModel.CLIModel)
		})

		convey.Convey("Given 生效配置走 claudecode When 选 codex 的 CLI 模型 Then 运行时不一致，拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", ""), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceCLI, Runtime: "codex", CLIModel: "gpt-5"},
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 生效配置是 openclaw When 设任何模型覆盖 Then 运行时不支持，拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "openclaw", "p1"), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 成员没有生效的引擎配置 When 设模型覆盖 Then 拒绝（无从判断来源）", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 0), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(activeDept(2), nil).AnyTimes()

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1"},
			})
			requireAgentCode(t, err, code.EngineProfileRequired)
		})

		convey.Convey("Given 选了 p1 的固定模型 When 供应商已不存在 Then LLMProviderNotFound", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			providers.EXPECT().FindByKey(gomock.Any(), "p1").Return(nil, nil)

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.LLMProviderNotFound)
		})

		convey.Convey("Given 固定模型不存在 Then LLMProviderModelNotFound", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			providers.EXPECT().FindByKey(gomock.Any(), "p1").Return(&llm_provider_entity.LLMProvider{ID: 7, ProviderKey: "p1"}, nil)
			providers.EXPECT().FindModelByKey(gomock.Any(), "m1").Return(nil, nil)

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.LLMProviderModelNotFound)
		})

		convey.Convey("Given 固定模型已停用 Then LLMProviderModelDisabled", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			providers.EXPECT().FindByKey(gomock.Any(), "p1").Return(&llm_provider_entity.LLMProvider{ID: 7, ProviderKey: "p1"}, nil)
			providers.EXPECT().FindModelByKey(gomock.Any(), "m1").Return(
				&llm_provider_model_entity.LLMProviderModel{ProviderID: 7, ModelKey: "m1", Enabled: llm_provider_model_entity.EnabledOff}, nil)

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.LLMProviderModelDisabled)
		})

		convey.Convey("Given 固定模型属于另一家供应商 Then LLMProviderModelNotOwned", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			providers.EXPECT().FindByKey(gomock.Any(), "p1").Return(&llm_provider_entity.LLMProvider{ID: 7, ProviderKey: "p1"}, nil)
			providers.EXPECT().FindModelByKey(gomock.Any(), "m1").Return(
				&llm_provider_model_entity.LLMProviderModel{ProviderID: 9, ModelKey: "m1", Enabled: llm_provider_model_entity.EnabledOn}, nil)

			_, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{
				AgentID: 42, Model: &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			})
			requireAgentCode(t, err, code.LLMProviderModelNotOwned)
		})

		convey.Convey("Given 两项覆盖都在 When 清模型覆盖 Then 只清模型，力度覆盖保留", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "high",
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberModelOverride(ctx, &SetMemberModelOverrideRequest{AgentID: 42})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
			assert.Nil(t, view.ModelOverride)
			assert.Equal(t, "high", view.ReasoningEffortOverride)
		})
	})
}

func TestSetMemberReasoningEffortOverride(t *testing.T) {
	convey.Convey("设置成员的力度覆盖", t, func() {
		ctx, agentMock, deptMock, profiles, providers, svc := setupOverrideSvc(t)
		// 写完回带的视图按目录核对固定模型 p1/m1：可用。
		expectCatalog(providers, "p1", 7, enabledModel(7, "m1"))
		deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(activeDept(2), nil).AnyTimes()
		profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil).AnyTimes()

		convey.Convey("Given 生效配置是 claudecode When 设 high Then 落库并按覆盖生效", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", ""), nil).AnyTimes()
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberReasoningEffortOverride(ctx, &SetMemberReasoningEffortOverrideRequest{
				AgentID: 42, ReasoningEffort: "high",
			})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
			assert.True(t, view.ReasoningEffortOverrideApplicable)
			assert.Equal(t, "high", view.EffectiveReasoningEffort)
		})

		convey.Convey("Given 生效配置是 claudecode When 设不存在的档位 urgent Then 拒绝且不写", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", ""), nil).AnyTimes()

			_, err := svc.SetMemberReasoningEffortOverride(ctx, &SetMemberReasoningEffortOverrideRequest{
				AgentID: 42, ReasoningEffort: "urgent",
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 生效配置是 antigravity（不下发力度）When 设 high Then 拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "antigravity", "p1"), nil).AnyTimes()

			_, err := svc.SetMemberReasoningEffortOverride(ctx, &SetMemberReasoningEffortOverrideRequest{
				AgentID: 42, ReasoningEffort: "high",
			})
			requireAgentCode(t, err, code.InvalidParameter)
		})

		convey.Convey("Given 成员没有生效的引擎配置 When 设 high Then 拒绝", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 0), nil)

			_, err := svc.SetMemberReasoningEffortOverride(ctx, &SetMemberReasoningEffortOverrideRequest{
				AgentID: 42, ReasoningEffort: "high",
			})
			requireAgentCode(t, err, code.EngineProfileRequired)
		})

		convey.Convey("Given 已有力度覆盖 When 设空 Then 清掉，模型覆盖不受影响", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "high",
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { saved = row; return nil })

			view, err := svc.SetMemberReasoningEffortOverride(ctx, &SetMemberReasoningEffortOverrideRequest{AgentID: 42})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{Model: &syncwire.ModelOverride{
				Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1",
			}})
			assert.Empty(t, view.ReasoningEffortOverride)
			assert.False(t, view.ReasoningEffortOverrideApplicable)
		})
	})
}

func TestMemberEngineView_MemberOverride(t *testing.T) {
	convey.Convey("成员执行设置视图里的覆盖状态", t, func() {
		ctx, agentMock, deptMock, profiles, providers, svc := setupOverrideSvc(t)
		deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(activeDept(2), nil).AnyTimes()
		profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil).AnyTimes()

		convey.Convey("Given 供应商覆盖与引擎配置一致 When 读 Then 适用，生效值是覆盖的模型与力度", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "max",
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			p := boundProfile(5, "claudecode", "p1")
			p.LLMModelKey = "m-base"
			p.ReasoningEffort = "low"
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(p, nil).AnyTimes()
			expectCatalog(providers, "p1", 7, enabledModel(7, "m1"))

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.True(t, view.ModelOverrideApplicable)
			assert.False(t, view.ModelOverrideUnavailable)
			assert.True(t, view.ReasoningEffortOverrideApplicable)
			assert.Equal(t, MemberModelView{ProviderKey: "p1", ModelKey: "m1"}, view.EffectiveModel)
			assert.Equal(t, "max", view.EffectiveReasoningEffort)
			assert.True(t, view.ModelOverrideSupported)
			assert.True(t, view.ReasoningEffortOverrideSupported)
		})

		unavailable := []struct {
			name  string
			model *llm_provider_model_entity.LLMProviderModel
		}{
			{"已停用", &llm_provider_model_entity.LLMProviderModel{ProviderID: 7, ModelKey: "m1", Enabled: llm_provider_model_entity.EnabledOff}},
			{"已删除", nil},
			{"已不属于所选供应商", enabledModel(9, "m1")},
		}
		for _, c := range unavailable {
			convey.Convey("Given 覆盖的固定模型"+c.name+" When 读 Then 标为目标失效：存着的覆盖照带，模型回落到引擎配置，力度覆盖照用", func() {
				a := member(42, 2, 5)
				a.SetMemberOverride(syncwire.MemberOverride{
					Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
					ReasoningEffort: "max",
				})
				agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
				p := boundProfile(5, "claudecode", "p1")
				p.LLMModelKey = "m-base"
				p.ReasoningEffort = "low"
				profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(p, nil).AnyTimes()
				if c.model != nil {
					expectCatalog(providers, "p1", 7, c.model)
				} else {
					expectCatalog(providers, "p1", 7)
				}

				view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
				require.NoError(t, err)
				assert.True(t, view.ModelOverrideUnavailable)
				assert.False(t, view.ModelOverrideApplicable, "这一轮不用它")
				assert.Equal(t, &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"}, view.ModelOverride)
				assert.Equal(t, MemberModelView{ProviderKey: "p1", ModelKey: "m-base"}, view.EffectiveModel)
				assert.True(t, view.ReasoningEffortOverrideApplicable)
				assert.Equal(t, "max", view.EffectiveReasoningEffort)
			})
		}

		convey.Convey("Given 「该供应商默认」或 CLI 来源的覆盖 When 读 Then 没有可失效的目标，不查目录", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1"},
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "claudecode", "p1"), nil).AnyTimes()

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.True(t, view.ModelOverrideApplicable)
			assert.False(t, view.ModelOverrideUnavailable)
		})

		convey.Convey("Given 引擎配置是 antigravity、存着力度覆盖 When 读 Then 支持模型覆盖、不支持力度覆盖，力度覆盖照带但不适用", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{ReasoningEffort: "high"})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(boundProfile(5, "antigravity", "p1"), nil).AnyTimes()

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.True(t, view.ModelOverrideSupported)
			assert.False(t, view.ReasoningEffortOverrideSupported)
			assert.Equal(t, "high", view.ReasoningEffortOverride)
			assert.False(t, view.ReasoningEffortOverrideApplicable)
		})

		convey.Convey("Given 引擎配置换了供应商 When 读 Then 覆盖仍在但不适用，生效值是引擎配置的值", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "max",
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			p := boundProfile(5, "claudecode", "p2")
			p.LLMModelKey = "m-other"
			p.ReasoningEffort = "low"
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(p, nil).AnyTimes()

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.False(t, view.ModelOverrideApplicable)
			assert.Equal(t, &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"}, view.ModelOverride)
			assert.Equal(t, MemberModelView{ProviderKey: "p2", ModelKey: "m-other"}, view.EffectiveModel)
			assert.True(t, view.ReasoningEffortOverrideApplicable, "力度与模型来源无关")
			assert.Equal(t, "max", view.EffectiveReasoningEffort)
		})

		convey.Convey("Given 引擎配置是 openclaw When 读 Then 两项都不适用", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "max",
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			p := boundProfile(5, "openclaw", "p1")
			p.ReasoningEffort = "low"
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(p, nil).AnyTimes()

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.False(t, view.ModelOverrideApplicable)
			assert.False(t, view.ReasoningEffortOverrideApplicable)
			assert.Equal(t, "low", view.EffectiveReasoningEffort)
			assert.False(t, view.ModelOverrideSupported)
			assert.False(t, view.ReasoningEffortOverrideSupported)
		})

		convey.Convey("Given 成员没有覆盖 When 读 Then 视图不带覆盖，生效值就是引擎配置的值", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(member(42, 2, 5), nil)
			p := boundProfile(5, "claudecode", "")
			p.DefaultModel = "claude-base"
			p.ReasoningEffort = "medium"
			profiles.EXPECT().Find(gomock.Any(), int64(5)).Return(p, nil).AnyTimes()

			view, err := svc.GetMemberEngine(ctx, &GetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assert.Nil(t, view.ModelOverride)
			assert.Empty(t, view.ReasoningEffortOverride)
			assert.False(t, view.ModelOverrideApplicable)
			assert.False(t, view.ReasoningEffortOverrideApplicable)
			assert.Equal(t, MemberModelView{CLIModel: "claude-base"}, view.EffectiveModel)
			assert.Equal(t, "medium", view.EffectiveReasoningEffort)
		})
	})
}

func TestSetMemberEngine_MemberOverride(t *testing.T) {
	convey.Convey("换引擎时的模型 / 力度覆盖", t, func() {
		ctx, agentMock, deptMock, profiles, providers, svc := setupOverrideSvc(t)
		// 写完回带的视图按目录核对固定模型 p1/m1：可用。
		expectCatalog(providers, "p1", 7, enabledModel(7, "m1"))
		// 部门 2 没有默认引擎：生效配置只看成员自己的引用。
		noDeptDefault := func() {
			deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(activeDept(2), nil).AnyTimes()
			profiles.EXPECT().FindAccountDefault(gomock.Any()).Return(nil, nil).AnyTimes()
		}

		providerOverride := syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
			ReasoningEffort: "high",
		}
		memberWithOverride := func() *agent_entity.Agent {
			a := member(42, 2, 5)
			a.SetMemberOverride(providerOverride)
			return a
		}
		capture := func(saved **agent_entity.Agent) {
			agentMock.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *agent_entity.Agent) error { *saved = row; return nil })
		}

		convey.Convey("Given 供应商 p1 的覆盖 When 换到同一供应商的另一份配置 Then 模型与力度都留", func() {
			noDeptDefault()
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(boundProfile(9, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42, EngineProfileID: 9})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, providerOverride)
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 换到绑 p2 的配置 Then 模型覆盖清掉、力度保留", func() {
			noDeptDefault()
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(boundProfile(9, "claudecode", "p2"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			view, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42, EngineProfileID: 9})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
			assert.Nil(t, view.ModelOverride)
			assert.Equal(t, "high", view.ReasoningEffortOverride)
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 换到走 CLI 登录的配置 Then 模型覆盖清掉", func() {
			noDeptDefault()
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(boundProfile(9, "claudecode", ""), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42, EngineProfileID: 9})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
		})

		convey.Convey("Given CLI 覆盖 When 换到绑了供应商的配置 Then 模型覆盖清掉", func() {
			noDeptDefault()
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"},
			})
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(boundProfile(9, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42, EngineProfileID: 9})
			require.NoError(t, err)
			assert.Equal(t, syncwire.MemberOverride{}, saved.GetMemberOverride())
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 换到不支挂覆盖的运行时 Then 模型覆盖清掉、力度保留", func() {
			noDeptDefault()
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			profiles.EXPECT().Find(gomock.Any(), int64(9)).Return(boundProfile(9, "openclaw", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42, EngineProfileID: 9})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 换引擎后没有生效配置 Then 无从比较，覆盖不动", func() {
			noDeptDefault()
			a := member(42, 2, 0)
			a.SetMemberOverride(providerOverride)
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(a, nil)
			var saved *agent_entity.Agent
			capture(&saved)

			view, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, providerOverride)
			assert.False(t, view.ModelOverrideApplicable)
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 改回跟随且部门默认仍是 p1 Then 都留", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(
				&department_entity.Department{ID: 2, DefaultEngineProfileID: 8, Status: consts.ACTIVE}, nil).AnyTimes()
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Return(boundProfile(8, "claudecode", "p1"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, providerOverride)
		})

		convey.Convey("Given 供应商 p1 的覆盖 When 改回跟随且部门默认换成 p2 Then 清模型留力度", func() {
			agentMock.EXPECT().Find(gomock.Any(), int64(42)).Return(memberWithOverride(), nil)
			deptMock.EXPECT().Find(gomock.Any(), int64(2)).Return(
				&department_entity.Department{ID: 2, DefaultEngineProfileID: 8, Status: consts.ACTIVE}, nil).AnyTimes()
			profiles.EXPECT().Find(gomock.Any(), int64(8)).Return(boundProfile(8, "claudecode", "p2"), nil).AnyTimes()
			var saved *agent_entity.Agent
			capture(&saved)

			_, err := svc.SetMemberEngine(ctx, &SetMemberEngineRequest{AgentID: 42})
			require.NoError(t, err)
			assertMemberModelSaved(t, saved, syncwire.MemberOverride{ReasoningEffort: "high"})
		})
	})
}

func TestListMemberModels(t *testing.T) {
	convey.Convey("一批成员的模型 / 力度覆盖视图", t, func() {
		ctx, agentMock, deptMock, profiles, providers, svc := setupOverrideSvc(t)

		convey.Convey("Given 一名成员在供应商配置上设了覆盖、一名成员在 CLI 配置上没设 When ListMemberModels Then 生效配置一次批量解析（不逐成员查库），各项与 GetMemberEngine 同口径", func() {
			a := member(42, 2, 5)
			a.SetMemberOverride(syncwire.MemberOverride{
				Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ReasoningEffort: "high",
			})
			b := member(43, 2, 6)
			cli := engineProfile(6, "CLI", "codex")
			cli.DefaultModel = "gpt-5"
			cli.ReasoningEffort = "low"
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{a, b}, nil)
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{activeDept(2)}, nil)
			profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{boundProfile(5, "claudecode", "p1"), cli}, nil)
			expectCatalog(providers, "p1", 7, enabledModel(7, "m1"))

			got, err := svc.ListMemberModels(ctx)
			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, &MemberModelState{
				ModelOverride:                     &MemberModelOverrideDTO{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: "m1"},
				ModelOverrideApplicable:           true,
				ReasoningEffortOverride:           "high",
				ReasoningEffortOverrideApplicable: true,
				EffectiveModel:                    MemberModelView{ProviderKey: "p1", ModelKey: "m1"},
				EffectiveReasoningEffort:          "high",
				ModelOverrideSupported:            true,
				ReasoningEffortOverrideSupported:  true,
			}, got[42])
			assert.Equal(t, &MemberModelState{
				EffectiveModel:                   MemberModelView{CLIModel: "gpt-5"},
				EffectiveReasoningEffort:         "low",
				ModelOverrideSupported:           true,
				ReasoningEffortOverrideSupported: true,
			}, got[43])
		})

		convey.Convey("Given 三名成员的固定模型覆盖（一个可用、一个已停用、一个已删除）When ListMemberModels Then 目录各批量读一次，失效的两名标为目标失效、模型回落到引擎配置", func() {
			fixed := func(id int64, modelKey string) *agent_entity.Agent {
				a := member(id, 2, 5)
				a.SetMemberOverride(syncwire.MemberOverride{
					Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "p1", ModelKey: modelKey},
				})
				return a
			}
			bound := boundProfile(5, "claudecode", "p1")
			bound.LLMModelKey = "m-base"
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{fixed(42, "m1"), fixed(43, "m-off"), fixed(44, "m-gone")}, nil)
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{activeDept(2)}, nil)
			profiles.EXPECT().List(gomock.Any()).Return([]*engine_profile_entity.EngineProfile{bound}, nil)
			providers.EXPECT().ListByKeysAnyStatus(gomock.Any(), []string{"p1"}).Return(
				map[string]*llm_provider_entity.LLMProvider{"p1": {ID: 7, ProviderKey: "p1"}}, nil).Times(1)
			providers.EXPECT().BatchFindModelsByKey(gomock.Any(), gomock.InAnyOrder([]string{"m1", "m-off", "m-gone"})).Return(
				map[string]*llm_provider_model_entity.LLMProviderModel{
					"m1":    enabledModel(7, "m1"),
					"m-off": {ProviderID: 7, ModelKey: "m-off", Enabled: llm_provider_model_entity.EnabledOff},
				}, nil).Times(1)

			got, err := svc.ListMemberModels(ctx)
			require.NoError(t, err)
			assert.False(t, got[42].ModelOverrideUnavailable)
			assert.Equal(t, MemberModelView{ProviderKey: "p1", ModelKey: "m1"}, got[42].EffectiveModel)
			for _, id := range []int64{43, 44} {
				assert.True(t, got[id].ModelOverrideUnavailable, "agent %d", id)
				assert.False(t, got[id].ModelOverrideApplicable, "agent %d", id)
				assert.Equal(t, MemberModelView{ProviderKey: "p1", ModelKey: "m-base"}, got[id].EffectiveModel, "agent %d", id)
			}
		})

		convey.Convey("Given 成员一级引擎配置都没有 When ListMemberModels Then 存着的覆盖照带、两项都不适用", func() {
			a := member(42, 2, 0)
			a.SetMemberOverride(syncwire.MemberOverride{ReasoningEffort: "max"})
			agentMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{a}, nil)
			deptMock.EXPECT().List(gomock.Any()).Return([]*department_entity.Department{activeDept(2)}, nil)
			profiles.EXPECT().List(gomock.Any()).Return(nil, nil)

			got, err := svc.ListMemberModels(ctx)
			require.NoError(t, err)
			assert.Equal(t, &MemberModelState{ReasoningEffortOverride: "max"}, got[42])
		})
	})
}
