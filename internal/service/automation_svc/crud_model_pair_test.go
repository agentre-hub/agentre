package automation_svc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// registerProviderRepo 让这条用例里的供应商 / 模型校验走假仓；测试结束还原全局口子。
func registerProviderRepo(t *testing.T) *mock_llm_provider_repo.MockLLMProviderRepo {
	t.Helper()
	prev := llm_provider_repo.LLMProvider()
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
	return repo
}

// storedWithPair 是绑定了供应商与模型的已存在自动化。
func storedWithPair(providerKey, modelKey string) *automation_entity.Automation {
	a := storedAutomation(nil)
	a.LLMProviderKey = providerKey
	a.LLMModelKey = modelKey
	return a
}

// updateRequest 是只换执行归属里供应商 / 模型的保存请求；其余字段沿用已存值。
func updateRequest(providerKey, modelKey string) *automation_svc.SaveAutomationRequest {
	return &automation_svc.SaveAutomationRequest{
		ID: 7, Name: "每日审查", Enabled: true,
		Schedule: automation_svc.AutomationSchedule{Timezone: "Asia/Shanghai"},
		Action: automation_svc.AutomationAction{
			AgentID: 5, Prompt: "审查 {{items}}",
			LLMProviderKey: providerKey, LLMModelKey: modelKey,
		},
	}
}

// Given 新建时选的模型属于另一个供应商 When 保存 Then 组合不成立，拒绝且不写库。
func TestCreate_GivenModelNotOwnedByProvider_ThenRejected(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	providers := registerProviderRepo(t)
	e.repo.EXPECT().FindByName(e.ctx, "每早审查").Return(nil, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	providers.EXPECT().FindByKey(e.ctx, "pk-1").
		Return(&llm_provider_entity.LLMProvider{ID: 1, ProviderKey: "pk-1"}, nil)
	providers.EXPECT().FindModelByKey(e.ctx, "mk-2").
		Return(&llm_provider_model_entity.LLMProviderModel{ID: 22, ProviderID: 2, ModelKey: "mk-2"}, nil)

	_, err := e.svc.Create(e.ctx, &automation_svc.SaveAutomationRequest{
		Name: "每早审查", Enabled: true,
		Action: automation_svc.AutomationAction{
			AgentID: 5, Prompt: "审一遍", LLMProviderKey: "pk-1", LLMModelKey: "mk-2",
		},
	})
	require.Error(t, err)
	assert.Equal(t, code.LLMProviderModelNotOwned, errCode(t, err))
}

// Given 自动化已绑定供应商 1 与模型 21 When 只把供应商换成 2 而不提模型 Then 旧的模型不属于
// 新供应商，必须拒绝且不写库。
func TestUpdate_GivenProviderSwitchedWithoutModel_ThenRejectsStalePair(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	providers := registerProviderRepo(t)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(storedWithPair("pk-1", "mk-1"), nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	providers.EXPECT().FindByKey(e.ctx, "pk-2").
		Return(&llm_provider_entity.LLMProvider{ID: 2, ProviderKey: "pk-2"}, nil)
	providers.EXPECT().FindModelByKey(e.ctx, "mk-1").
		Return(&llm_provider_model_entity.LLMProviderModel{ID: 21, ProviderID: 1, ModelKey: "mk-1"}, nil)

	_, err := e.svc.Update(e.ctx, updateRequest("pk-2", "mk-1"))
	require.Error(t, err)
	assert.Equal(t, code.LLMProviderModelNotOwned, errCode(t, err))
}

// Given 自动化已绑定供应商与模型 When 清空供应商但保留模型 Then 模型没有了归属，同样拒绝且不写库。
func TestUpdate_GivenProviderClearedWithoutModel_ThenRejectsStalePair(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	registerProviderRepo(t)
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(storedWithPair("pk-1", "mk-1"), nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)

	_, err := e.svc.Update(e.ctx, updateRequest("", "mk-1"))
	require.Error(t, err)
	assert.Equal(t, code.LLMProviderModelNotOwned, errCode(t, err))
}

// Given 自动化已绑定供应商 1 与模型 21 When 供应商与模型一起换成属于 2 的模型 Then 组合成立，照常写库。
func TestUpdate_GivenProviderAndModelChangedTogether_ThenAccepted(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	providers := registerProviderRepo(t)
	stored := storedWithPair("pk-1", "mk-1")
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	providers.EXPECT().FindByKey(e.ctx, "pk-2").
		Return(&llm_provider_entity.LLMProvider{ID: 2, ProviderKey: "pk-2"}, nil)
	providers.EXPECT().FindModelByKey(e.ctx, "mk-2").
		Return(&llm_provider_model_entity.LLMProviderModel{ID: 22, ProviderID: 2, ModelKey: "mk-2"}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.AssignableToTypeOf(&automation_entity.Automation{})).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).
		Return(map[int64]*automation_entity.AutomationRun{}, nil)

	_, err := e.svc.Update(e.ctx, updateRequest("pk-2", "mk-2"))
	require.NoError(t, err)
}

// Given 已存的供应商 / 模型组合已经悬空 When 这次保存两个字段都没动（只改提示词）Then 不拿过去的
// 悬空组合挡住这次写入，照常改掉别的字段。
func TestUpdate_GivenNeitherProviderNorModelChanged_ThenStalePairIsLeftAlone(t *testing.T) {
	e := newTestEnv(t)
	e.loggedOut()
	registerProviderRepo(t)
	stored := storedWithPair("pk-gone", "mk-gone")
	e.repo.EXPECT().Find(e.ctx, int64(7)).Return(stored, nil)
	e.agents.EXPECT().Find(e.ctx, int64(5)).Return(&agent_entity.Agent{ID: 5}, nil)
	e.repo.EXPECT().Update(e.ctx, gomock.AssignableToTypeOf(&automation_entity.Automation{})).Return(nil)
	e.notifier.EXPECT().Updated(e.ctx, stored.SyncID)
	e.runs.EXPECT().LatestByAutomationIDs(e.ctx, []int64{7}).
		Return(map[int64]*automation_entity.AutomationRun{}, nil)

	req := updateRequest("pk-gone", "mk-gone")
	req.Action.Prompt = "换个说法 {{items}}"
	_, err := e.svc.Update(e.ctx, req)
	require.NoError(t, err)
}
