package ctl_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc/mock_ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

type mockPorts struct {
	depts       *mock_ctl_svc.MockDepartmentService
	agents      *mock_ctl_svc.MockAgentService
	projects    *mock_ctl_svc.MockProjectService
	providers   *mock_ctl_svc.MockProviderService
	engines     *mock_ctl_svc.MockEngineProfileService
	automations *mock_ctl_svc.MockAutomationService
	ports       servicePorts
}

func newMockPorts(t *testing.T) *mockPorts {
	ctrl := gomock.NewController(t)
	m := &mockPorts{
		depts:       mock_ctl_svc.NewMockDepartmentService(ctrl),
		agents:      mock_ctl_svc.NewMockAgentService(ctrl),
		projects:    mock_ctl_svc.NewMockProjectService(ctrl),
		providers:   mock_ctl_svc.NewMockProviderService(ctrl),
		engines:     mock_ctl_svc.NewMockEngineProfileService(ctrl),
		automations: mock_ctl_svc.NewMockAutomationService(ctrl),
	}
	m.ports = servicePorts{
		departments: func() DepartmentService { return m.depts },
		agents:      func() AgentService { return m.agents },
		projects:    func() ProjectService { return m.projects },
		providers:   func() ProviderService { return m.providers },
		engines:     func() EngineProfileService { return m.engines },
		automations: func() AutomationService { return m.automations },
	}
	return m
}

func fieldSet(fields ...string) map[string]bool {
	out := map[string]bool{}
	for _, f := range fields {
		out[f] = true
	}
	return out
}

func agentRes(a *agentrewire.CtlAgent) *agentrewire.CtlResource { return agentDocRes(a) }
func deptRes(d *agentrewire.CtlDepartment) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: d}}
}
func projectRes(p *agentrewire.CtlProject) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: p}}
}
func providerRes(p *agentrewire.CtlProvider) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: p}}
}
func modelRes(m *agentrewire.CtlModel) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: m}}
}

var ctx = context.Background()

// ---- agents ----

func TestAgentWriter(t *testing.T) {
	item := &department_svc.AgentItem{
		ID: 12, Name: "reviewer", DepartmentID: 2, Prompt: []string{"p"},
		Tools: []department_svc.AgentToolDTO{{Key: "org"}},
	}
	org := &department_svc.LoadOrgResponse{Agents: []*department_svc.AgentItem{item}}

	t.Run("只换部门 → 只走 Move", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().Load(gomock.Any(), gomock.Any()).Return(org, nil)
		m.agents.EXPECT().Move(gomock.Any(), &agent_svc.MoveAgentRequest{ID: 12, NewDepartmentID: 6}).Return(&agent_svc.MoveAgentResponse{}, nil)
		next := agentDocFrom(item)
		next.DepartmentId = 6
		require.NoError(t, agentWriter{m.ports}.Update(ctx, Write{Cur: agentRes(agentDocFrom(item)), Next: agentRes(next)}))
	})
	t.Run("改名并置顶 → Update 整份写，提示词与工具原样带回；再走 SetPinned", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().Load(gomock.Any(), gomock.Any()).Return(org, nil)
		m.agents.EXPECT().Update(gomock.Any(), &agent_svc.UpdateAgentRequest{
			ID: 12, Name: "reviewer-2", Prompt: []string{"p"}, Tools: item.Tools,
		}).Return(&agent_svc.UpdateAgentResponse{}, nil)
		m.agents.EXPECT().SetPinned(gomock.Any(), &agent_svc.SetPinnedRequest{ID: 12, Pinned: true}).Return(&agent_svc.SetPinnedResponse{}, nil)
		next := agentDocFrom(item)
		next.Name, next.Pinned = "reviewer-2", true
		require.NoError(t, agentWriter{m.ports}.Update(ctx, Write{Cur: agentRes(agentDocFrom(item)), Next: agentRes(next)}))
	})
	t.Run("服务层拒绝原样上抛", func(t *testing.T) {
		m := newMockPorts(t)
		m.agents.EXPECT().Delete(gomock.Any(), &agent_svc.DeleteAgentRequest{ID: 12}).Return(nil, errors.New("系统 Agent 不能删除"))
		err := agentWriter{m.ports}.Delete(ctx, Write{Cur: agentRes(agentDocFrom(item))})
		assert.EqualError(t, err, "系统 Agent 不能删除")
	})
}

// ---- departments ----

func TestDepartmentWriter(t *testing.T) {
	t.Run("create 带负责人 → Create 后补 Update", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().Create(gomock.Any(), &department_svc.CreateDepartmentRequest{Name: "ops", ParentID: 2}).
			Return(&department_svc.CreateDepartmentResponse{Item: &department_svc.DepartmentItem{ID: 40}}, nil)
		m.depts.EXPECT().Update(gomock.Any(), &department_svc.UpdateDepartmentRequest{ID: 40, Name: "ops", LeadAgentID: 3}).
			Return(&department_svc.UpdateDepartmentResponse{}, nil)
		id, err := departmentWriter{m.ports}.Create(ctx, Write{Next: deptRes(&agentrewire.CtlDepartment{Name: "ops", ParentId: 2, LeadAgentId: 3})})
		require.NoError(t, err)
		assert.Equal(t, int64(40), id)
	})
	t.Run("只换父部门 → 只走 Move", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().Move(gomock.Any(), &department_svc.MoveDepartmentRequest{ID: 7, NewParentID: 6}).Return(&department_svc.MoveDepartmentResponse{}, nil)
		require.NoError(t, departmentWriter{m.ports}.Update(ctx, Write{
			Cur:  deptRes(&agentrewire.CtlDepartment{Id: 7, Name: "tmp", ParentId: 2}),
			Next: deptRes(&agentrewire.CtlDepartment{Id: 7, Name: "tmp", ParentId: 6}),
		}))
	})
	t.Run("delete：默认上移，--cascade 级联", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().Delete(gomock.Any(), &department_svc.DeleteDepartmentRequest{ID: 7, Strategy: "reparent"}).Return(&department_svc.DeleteDepartmentResponse{}, nil)
		m.depts.EXPECT().Delete(gomock.Any(), &department_svc.DeleteDepartmentRequest{ID: 7, Strategy: "cascade"}).Return(&department_svc.DeleteDepartmentResponse{}, nil)
		cur := deptRes(&agentrewire.CtlDepartment{Id: 7})
		require.NoError(t, departmentWriter{m.ports}.Delete(ctx, Write{Cur: cur}))
		require.NoError(t, departmentWriter{m.ports}.Delete(ctx, Write{Cur: cur, Cascade: true}))
	})
	t.Run("级联影响：交给服务层按级联删除的口径计数", func(t *testing.T) {
		m := newMockPorts(t)
		m.depts.EXPECT().CascadeImpact(gomock.Any(), int64(2)).Return(2, 3, nil)
		depts, agents, err := departmentWriter{m.ports}.CascadeImpact(ctx, 2)
		require.NoError(t, err)
		assert.Equal(t, 2, depts)
		assert.Equal(t, 3, agents)
	})
}

// ---- projects ----

func TestProjectWriter(t *testing.T) {
	t.Run("create 带初始成员与路径", func(t *testing.T) {
		m := newMockPorts(t)
		m.projects.EXPECT().Create(gomock.Any(), &project_svc.CreateProjectRequest{Name: "docs", ParentID: 1, Path: "/src/docs", InitialAgentIDs: []int64{3}}).
			Return(&project_entity.Project{ID: 50}, nil)
		id, err := projectWriter{m.ports}.Create(ctx, Write{Next: projectRes(&agentrewire.CtlProject{Name: "docs", ParentId: 1, Path: "/src/docs", MemberAgentIds: []int64{3}})})
		require.NoError(t, err)
		assert.Equal(t, int64(50), id)
	})
	t.Run("清空路径 → ClearLocalPath；成员按差集增减；其它字段没变不调 Update", func(t *testing.T) {
		m := newMockPorts(t)
		m.projects.EXPECT().ClearLocalPath(gomock.Any(), int64(1)).Return(&project_entity.Project{}, nil)
		m.projects.EXPECT().AddMember(gomock.Any(), int64(1), int64(12)).Return(nil)
		m.projects.EXPECT().RemoveMember(gomock.Any(), int64(1), int64(3)).Return(nil)
		require.NoError(t, projectWriter{m.ports}.Update(ctx, Write{
			Cur:  projectRes(&agentrewire.CtlProject{Id: 1, Name: "agentre", Path: "/src/agentre", MemberAgentIds: []int64{3}}),
			Next: projectRes(&agentrewire.CtlProject{Id: 1, Name: "agentre", MemberAgentIds: []int64{12}}),
		}))
	})
	t.Run("改路径 → SetLocalPath；改父项目 → Move", func(t *testing.T) {
		m := newMockPorts(t)
		m.projects.EXPECT().Move(gomock.Any(), &project_svc.MoveProjectRequest{ID: 8, NewParentID: 2}).Return(&project_entity.Project{}, nil)
		m.projects.EXPECT().SetLocalPath(gomock.Any(), int64(8), "/new").Return(&project_entity.Project{}, nil)
		require.NoError(t, projectWriter{m.ports}.Update(ctx, Write{
			Cur:  projectRes(&agentrewire.CtlProject{Id: 8, Name: "docs", ParentId: 1, Path: "/old"}),
			Next: projectRes(&agentrewire.CtlProject{Id: 8, Name: "docs", ParentId: 2, Path: "/new"}),
		}))
	})
	// 命令面的约定是带子项目的项目拒删（审批卡上只写得出被删的那一个，server 侧执行者
	// 判的也是这一条）。桌面界面的删除会连子树一起删，那是另一个方法——写网关调错
	// 一个，就是凭一张只提了一个名字的审批卡删掉一整棵子树。
	t.Run("delete 走不级联的 DeleteLeaf，服务层的拒绝原样上抛", func(t *testing.T) {
		m := newMockPorts(t)
		m.projects.EXPECT().DeleteLeaf(gomock.Any(), int64(8)).Return(errors.New("项目下还有子项目，无法删除"))
		err := projectWriter{m.ports}.Delete(ctx, Write{Cur: projectRes(&agentrewire.CtlProject{Id: 8, Name: "docs"})})
		assert.EqualError(t, err, "项目下还有子项目，无法删除")
	})
}

// ---- providers / models ----

func TestProviderWriter(t *testing.T) {
	cur := &agentrewire.CtlProvider{Id: 1, Name: "anthropic", BaseUrl: "https://x", Enabled: false, ApiKey: "sk-l••••••cdef", DefaultModelKey: "mk-1"} //nolint:gosec // 掩码后的假数据，不是凭据。
	t.Run("写 api key → Update 带明文；设默认模型、启用各走各的方法", func(t *testing.T) {
		m := newMockPorts(t)
		gomock.InOrder(
			m.providers.EXPECT().Update(gomock.Any(), &llm_provider_svc.UpdateProviderRequest{ID: 1, Name: "anthropic", BaseURL: "https://x", APIKey: "sk-new"}).
				Return(&llm_provider_svc.UpdateProviderResponse{}, nil),
			m.providers.EXPECT().SetModelDefault(gomock.Any(), &llm_provider_svc.SetModelDefaultRequest{ProviderID: 1, ModelKey: "mk-2"}).
				Return(&llm_provider_svc.SetModelDefaultResponse{}, nil),
			m.providers.EXPECT().SetProviderEnabled(gomock.Any(), &llm_provider_svc.SetProviderEnabledRequest{ID: 1, Enabled: true}).
				Return(&llm_provider_svc.SetProviderEnabledResponse{}, nil),
		)
		require.NoError(t, providerWriter{m.ports}.Update(ctx, Write{
			Cur:  providerRes(cur),
			Next: providerRes(&agentrewire.CtlProvider{Id: 1, Name: "anthropic", BaseUrl: "https://x", Enabled: true, ApiKey: "sk-new", DefaultModelKey: "mk-2"}),
		}))
	})
	t.Run("只启用 → 不调 Update（空 api key 表示沿用）", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().SetProviderEnabled(gomock.Any(), gomock.Any()).Return(&llm_provider_svc.SetProviderEnabledResponse{}, nil)
		require.NoError(t, providerWriter{m.ports}.Update(ctx, Write{
			Cur:  providerRes(cur),
			Next: providerRes(&agentrewire.CtlProvider{Id: 1, Name: "anthropic", BaseUrl: "https://x", Enabled: true, DefaultModelKey: "mk-1"}),
		}))
	})
	t.Run("delete --force → ConfirmReference", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().Delete(gomock.Any(), &llm_provider_svc.DeleteProviderRequest{ID: 1, ConfirmReference: true}).Return(&llm_provider_svc.DeleteProviderResponse{}, nil)
		require.NoError(t, providerWriter{m.ports}.Delete(ctx, Write{Cur: providerRes(cur), Force: true}))
	})
	t.Run("create 只在服务层创建，不再补启用（创建时 --enable 已被拒）", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().Create(gomock.Any(), &llm_provider_svc.CreateProviderRequest{Type: "anthropic", Name: "a2", APIKey: "sk-x"}).
			Return(&llm_provider_svc.CreateProviderResponse{Item: &llm_provider_svc.ProviderItem{ID: 3}}, nil)
		id, err := providerWriter{m.ports}.Create(ctx, Write{
			Next: providerRes(&agentrewire.CtlProvider{Type: "anthropic", Name: "a2", ApiKey: "sk-x", Enabled: true}), Fields: fieldSet("type", "name", "apiKey", "enabled"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(3), id)
	})
}

func TestModelWriter(t *testing.T) {
	t.Run("create → ImportModels 一条，--default 再设默认", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().ListModels(gomock.Any(), &llm_provider_svc.ListModelsRequest{ID: 1}).
			Return(&llm_provider_svc.ListModelsResponse{Items: []*llm_provider_svc.ModelItem{{ID: 21, ModelID: "claude-opus-5"}}}, nil)
		m.providers.EXPECT().ImportModels(gomock.Any(), &llm_provider_svc.ImportModelsRequest{ProviderID: 1, Models: []*llm_provider_svc.ModelInput{{ModelID: "claude-haiku-5", ContextWindow: 200000}}}).
			Return(&llm_provider_svc.ImportModelsResponse{Items: []*llm_provider_svc.ModelItem{
				{ID: 21, ModelID: "claude-opus-5"}, {ID: 23, ProviderID: 1, ModelKey: "mk-3", ModelID: "claude-haiku-5", Enabled: true},
			}}, nil)
		m.providers.EXPECT().SetModelDefault(gomock.Any(), &llm_provider_svc.SetModelDefaultRequest{ProviderID: 1, ModelKey: "mk-3"}).
			Return(&llm_provider_svc.SetModelDefaultResponse{}, nil)
		id, err := modelWriter{m.ports}.Create(ctx, Write{
			Next:   modelRes(&agentrewire.CtlModel{ProviderId: 1, ModelId: "claude-haiku-5", ContextWindow: 200000, IsDefault: true}),
			Fields: fieldSet("providerId", "modelId", "contextWindow", "isDefault"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(23), id)
	})
	t.Run("create --text-only → ImportModels 的 ModelInput 带 TextOnly", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().ListModels(gomock.Any(), &llm_provider_svc.ListModelsRequest{ID: 1}).
			Return(&llm_provider_svc.ListModelsResponse{Items: []*llm_provider_svc.ModelItem{}}, nil)
		m.providers.EXPECT().ImportModels(gomock.Any(), &llm_provider_svc.ImportModelsRequest{ProviderID: 1, Models: []*llm_provider_svc.ModelInput{{ModelID: "qwen3-coder", TextOnly: true}}}).
			Return(&llm_provider_svc.ImportModelsResponse{Items: []*llm_provider_svc.ModelItem{
				{ID: 23, ProviderID: 1, ModelKey: "mk-3", ModelID: "qwen3-coder", Enabled: true, TextOnly: true},
			}}, nil)
		id, err := modelWriter{m.ports}.Create(ctx, Write{
			Next:   modelRes(&agentrewire.CtlModel{ProviderId: 1, ModelId: "qwen3-coder", TextOnly: true}),
			Fields: fieldSet("providerId", "modelId", "textOnly"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(23), id)
	})
	t.Run("update --text-only → UpdateModel 带 TextOnly", func(t *testing.T) {
		m := newMockPorts(t)
		wantTrue := true
		m.providers.EXPECT().UpdateModel(gomock.Any(), &llm_provider_svc.UpdateModelRequest{ID: 22, ModelID: "claude-sonnet-5", TextOnly: &wantTrue}).
			Return(&llm_provider_svc.UpdateModelResponse{}, nil)
		require.NoError(t, modelWriter{m.ports}.Update(ctx, Write{
			Cur:  modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Enabled: true}),
			Next: modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Enabled: true, TextOnly: true}),
		}))
	})
	t.Run("update 只改别的字段 → TextOnly 传 nil，不清掉已存的不支持", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().UpdateModel(gomock.Any(), &llm_provider_svc.UpdateModelRequest{ID: 22, ModelID: "claude-sonnet-5", Name: "Sonnet"}).
			Return(&llm_provider_svc.UpdateModelResponse{}, nil)
		require.NoError(t, modelWriter{m.ports}.Update(ctx, Write{
			Cur:  modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Enabled: true, TextOnly: true}),
			Next: modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Enabled: true, TextOnly: true, Name: "Sonnet"}),
		}))
	})
	t.Run("create 已有的 ModelID → 拒绝，不悄悄改掉已有模型", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().ListModels(gomock.Any(), gomock.Any()).
			Return(&llm_provider_svc.ListModelsResponse{Items: []*llm_provider_svc.ModelItem{{ID: 21, ModelID: "claude-opus-5"}}}, nil)
		_, err := modelWriter{m.ports}.Create(ctx, Write{Next: modelRes(&agentrewire.CtlModel{ProviderId: 1, ModelId: "claude-opus-5"}), Fields: fieldSet("modelId")})
		assert.ErrorContains(t, err, "already exists")
	})
	t.Run("update 元数据 → UpdateModel；--disable → SetModelEnabled", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().UpdateModel(gomock.Any(), &llm_provider_svc.UpdateModelRequest{ID: 22, ModelID: "claude-sonnet-5", Name: "Sonnet"}).
			Return(&llm_provider_svc.UpdateModelResponse{}, nil)
		m.providers.EXPECT().SetModelEnabled(gomock.Any(), &llm_provider_svc.SetModelEnabledRequest{ID: 22, Enabled: false}).
			Return(&llm_provider_svc.SetModelEnabledResponse{}, nil)
		require.NoError(t, modelWriter{m.ports}.Update(ctx, Write{
			Cur:  modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Enabled: true}),
			Next: modelRes(&agentrewire.CtlModel{Id: 22, ProviderId: 1, Key: "mk-2", ModelId: "claude-sonnet-5", Name: "Sonnet"}),
		}))
	})
	t.Run("取消默认模型 → 报错，不调服务", func(t *testing.T) {
		m := newMockPorts(t)
		err := modelWriter{m.ports}.Update(ctx, Write{
			Cur:  modelRes(&agentrewire.CtlModel{Id: 21, ProviderId: 1, ModelId: "claude-opus-5", Enabled: true, IsDefault: true}),
			Next: modelRes(&agentrewire.CtlModel{Id: 21, ProviderId: 1, ModelId: "claude-opus-5", Enabled: true}),
		})
		assert.ErrorContains(t, err, "cannot be unset")
	})
	t.Run("delete --force → ConfirmReference", func(t *testing.T) {
		m := newMockPorts(t)
		m.providers.EXPECT().DeleteModel(gomock.Any(), &llm_provider_svc.DeleteModelRequest{ID: 22, ConfirmReference: true}).Return(&llm_provider_svc.DeleteModelResponse{}, nil)
		require.NoError(t, modelWriter{m.ports}.Delete(ctx, Write{Cur: modelRes(&agentrewire.CtlModel{Id: 22}), Force: true}))
	})
}

// ---- engines ----

func (m *mockPorts) expectKeyLookups() {
	m.providers.EXPECT().List(gomock.Any(), gomock.Any()).Return(&llm_provider_svc.ListProvidersResponse{
		Items: []*llm_provider_svc.ProviderItem{{ID: 1, ProviderKey: "pk-1"}},
	}, nil).AnyTimes()
	m.providers.EXPECT().ListModels(gomock.Any(), gomock.Any()).Return(&llm_provider_svc.ListModelsResponse{
		Items: []*llm_provider_svc.ModelItem{{ID: 21, ModelKey: "mk-1"}},
	}, nil).AnyTimes()
}

func engineRes(e *agentrewire.CtlEngine) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: e}}
}

func TestEngineWriter(t *testing.T) {
	ctx := context.Background()
	t.Run("create 把供应商与模型 id 换成 key、设置收进请求，没有设备", func(t *testing.T) {
		m := newMockPorts(t)
		m.expectKeyLookups()
		m.engines.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *engine_profile_svc.CreateEngineProfileRequest) (*engine_profile_svc.CreateEngineProfileResponse, error) {
				assert.Equal(t, "codex", req.Type)
				assert.Equal(t, "codex-main", req.Name)
				assert.Equal(t, "pk-1", req.LLMProviderKey)
				assert.Equal(t, "mk-1", req.LLMModelKey)
				assert.Equal(t, "workspace-write", req.Sandbox)
				assert.Equal(t, "high", req.ReasoningEffort)
				assert.JSONEq(t, `{"A":"1"}`, req.EnvJSON)
				return &engine_profile_svc.CreateEngineProfileResponse{Item: &engine_profile_svc.EngineProfileItem{ID: 70, SyncID: "sy-70"}}, nil
			})
		id, err := engineWriter{m.ports}.Create(ctx, Write{
			Next: engineRes(&agentrewire.CtlEngine{
				Type: "codex", Name: "codex-main", ProviderId: 1, ModelId: 21, ReasoningEffort: "high",
				Env: map[string]string{"A": "1"}, ConfigJson: `{"sandbox":"workspace-write"}`,
			}),
			Fields: fieldSet("type", "name", "providerId", "modelId", "reasoningEffort", "env", "configJson"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(70), id)
	})
	t.Run("update 没写的引用沿用服务层原始 key", func(t *testing.T) {
		m := newMockPorts(t)
		m.engines.EXPECT().Get(gomock.Any(), &engine_profile_svc.GetEngineProfileRequest{ID: 31}).Return(&engine_profile_svc.GetEngineProfileResponse{
			Item: &engine_profile_svc.EngineProfileItem{ID: 31, LLMProviderKey: "pk-dangling", LLMModelKey: "mk-dangling"},
		}, nil)
		m.engines.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, req *engine_profile_svc.UpdateEngineProfileRequest) (*engine_profile_svc.UpdateEngineProfileResponse, error) {
				assert.Equal(t, int64(31), req.ID)
				assert.Equal(t, "pk-dangling", req.LLMProviderKey)
				assert.Equal(t, "mk-dangling", req.LLMModelKey)
				assert.Equal(t, "high", req.ReasoningEffort)
				assert.Equal(t, "workspace-write", req.Sandbox)
				return &engine_profile_svc.UpdateEngineProfileResponse{Item: &engine_profile_svc.EngineProfileItem{ID: 31}}, nil
			})
		require.NoError(t, engineWriter{m.ports}.Update(ctx, Write{
			Cur:    engineRes(&agentrewire.CtlEngine{Id: 31, Name: "codex-main", Type: "codex"}),
			Next:   engineRes(&agentrewire.CtlEngine{Id: 31, Name: "codex-main", Type: "codex", ReasoningEffort: "high", ConfigJson: `{"sandbox":"workspace-write"}`}),
			Fields: fieldSet("reasoningEffort"),
		}))
	})
	t.Run("delete → 服务层的删除（引用改为跟随上一级）", func(t *testing.T) {
		m := newMockPorts(t)
		m.engines.EXPECT().Delete(gomock.Any(), &engine_profile_svc.DeleteEngineProfileRequest{ID: 31}).Return(&engine_profile_svc.DeleteEngineProfileResponse{}, nil)
		require.NoError(t, engineWriter{m.ports}.Delete(ctx, Write{Cur: engineRes(&agentrewire.CtlEngine{Id: 31})}))
	})
	// 服务层只给出网关地址被拒的原因（它也答 GUI）；agrctl 的 --config 字段名在这里补，
	// 并作为调用方的输入错误（400）而不是服务端故障（500）回给 agrctl。
	t.Run("网关地址被服务层拒绝 → 400，原因后点名 --config openclawGatewayUrl（create 与 update）", func(t *testing.T) {
		rejected := &engine_profile_svc.OpenClawGatewayURLError{Err: engine_profile_entity.ErrOpenClawGatewayURLRequired}
		m := newMockPorts(t)
		m.engines.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil, rejected)
		_, err := engineWriter{m.ports}.Create(ctx, Write{
			Next:   engineRes(&agentrewire.CtlEngine{Type: "openclaw", Name: "claw"}),
			Fields: fieldSet("type", "name"),
		})
		var bad errBadRequest
		require.ErrorAs(t, err, &bad)
		assert.Equal(t, "openclaw gateway URL is required (--config openclawGatewayUrl)", err.Error())

		m.engines.EXPECT().Get(gomock.Any(), &engine_profile_svc.GetEngineProfileRequest{ID: 11}).Return(&engine_profile_svc.GetEngineProfileResponse{
			Item: &engine_profile_svc.EngineProfileItem{ID: 11},
		}, nil)
		m.engines.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil, rejected)
		err = engineWriter{m.ports}.Update(ctx, Write{
			Cur: engineRes(&agentrewire.CtlEngine{Id: 11, Type: "openclaw"}), Next: engineRes(&agentrewire.CtlEngine{Id: 11, Type: "openclaw", Name: "claw"}),
			Fields: fieldSet("name"),
		})
		require.ErrorAs(t, err, &bad)
		assert.Equal(t, "openclaw gateway URL is required (--config openclawGatewayUrl)", err.Error())
	})
	t.Run("账号默认不可删的拒绝原样上抛", func(t *testing.T) {
		m := newMockPorts(t)
		m.engines.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)
		assert.ErrorIs(t, engineWriter{m.ports}.Delete(ctx, Write{Cur: engineRes(&agentrewire.CtlEngine{Id: 31})}), assert.AnError)
	})
}
