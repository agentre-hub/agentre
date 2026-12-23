package llm_provider_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func replaceCatalog(t *testing.T, models ...usagekit.ModelEntry) {
	t.Helper()
	was := llmcatalog.Default().Current()
	t.Cleanup(func() { llmcatalog.Default().Replace(was) })
	llmcatalog.Default().Replace(usagekit.Catalog{Models: models})
}

// 执行侧拿到的窗口:用户填的 → 模型资料 → 0。「取自资料」要说出来,不能和用户填的混为一谈。
func TestResolveTarget_ContextWindow_TheUsersNumberThenTheCatalogThenUnknown(t *testing.T) {
	for name, tc := range map[string]struct {
		model    string
		filled   int
		want     int
		followed bool
	}{
		"用户填的优先":    {"glm-5.4", 600_000, 600_000, false},
		"留空跟随资料":    {"glm-5.4", 0, 1_000_000, true},
		"[1m] 标记":   {"relay-model[1m]", 0, 1_000_000, true},
		"资料里没有就不知道": {"glm-5.9", 0, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, repo, _, svc := setupSvcTest(t)
			repo.EXPECT().FindByKey(gomock.Any(), "pk").Return(&llm_provider_entity.LLMProvider{
				ID: 1, ProviderKey: "pk", Enabled: llm_provider_entity.EnabledOn, DefaultModelKey: "mk1", Status: 1,
			}, nil)
			repo.EXPECT().FindModelByKey(gomock.Any(), "mk1").Return(&llm_provider_model_entity.LLMProviderModel{
				ProviderID: 1, ModelKey: "mk1", ModelID: tc.model, ContextWindow: tc.filled,
				Enabled: llm_provider_model_entity.EnabledOn, Status: 1,
			}, nil)
			got, err := svc.ResolveTarget(ctx, ModelTarget{ProviderKey: "pk"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.ContextWindow)
			assert.Equal(t, tc.followed, got.ContextWindowFollowsCatalog)
		})
	}
}

// 列表同时交出「填的」与「留空时会用的」:表单要显示前者,并用后者做占位。
func TestListModels_GivesTheFilledNumberAndTheOneUsedWhenLeftEmpty(t *testing.T) {
	ctx, repo, _, svc := setupSvcTest(t)
	repo.EXPECT().Find(gomock.Any(), int64(1)).Return(&llm_provider_entity.LLMProvider{ID: 1, ProviderKey: "pk", Status: 1}, nil).AnyTimes()
	repo.EXPECT().ListModels(gomock.Any(), int64(1)).Return([]*llm_provider_model_entity.LLMProviderModel{
		{ID: 1, ModelID: "glm-5.4"}, {ID: 2, ModelID: "glm-5.4", ContextWindow: 600_000}, {ID: 3, ModelID: "glm-5.9"},
	}, nil).AnyTimes()
	numbers := func() [][2]int {
		resp, err := svc.ListModels(ctx, &ListModelsRequest{ID: 1})
		require.NoError(t, err)
		out := make([][2]int, 0, len(resp.Items))
		for _, it := range resp.Items {
			out = append(out, [2]int{it.ContextWindow, it.CatalogContextWindow})
		}
		return out
	}
	assert.Equal(t, [][2]int{{0, 1_000_000}, {600_000, 1_000_000}, {0, 0}}, numbers())

	replaceCatalog(t, usagekit.ModelEntry{Name: "glm-*", ContextLength: 128_000})
	assert.Equal(t, [][2]int{{0, 128_000}, {600_000, 128_000}, {0, 128_000}}, numbers(), "资料一变,列表随之变")
}

// 清空即改为跟随。
func TestUpdateModel_GivenTheWindowIsCleared_ThenItFollowsTheCatalog(t *testing.T) {
	ctx, repo, _, svc := setupSvcTest(t)
	repo.EXPECT().FindModel(gomock.Any(), int64(3)).Return(&llm_provider_model_entity.LLMProviderModel{
		ID: 3, ProviderID: 1, ModelKey: "mk", ModelID: "glm-5.4", ContextWindow: 600_000, Status: 1,
	}, nil)
	repo.EXPECT().UpdateModel(gomock.Any(), gomock.Cond(func(m any) bool {
		return m.(*llm_provider_model_entity.LLMProviderModel).ContextWindow == 0
	})).Return(nil)
	repo.EXPECT().Find(gomock.Any(), int64(1)).Return(&llm_provider_entity.LLMProvider{ID: 1}, nil).AnyTimes()
	resp, err := svc.UpdateModel(ctx, &UpdateModelRequest{ID: 3, ContextWindow: 0})
	require.NoError(t, err)
	assert.Zero(t, resp.Item.ContextWindow)
	assert.Equal(t, 1_000_000, resp.Item.CatalogContextWindow)
}

// 长度与其余元数据各查各的:旧目录按前缀把 glm-5.4 认成 glm-5(203K),也认不出 claude-haiku-5-5。
func TestLookupAndPreview_TheLengthComesFromTheModelCatalogAlone(t *testing.T) {
	ctx, repo, doer, svc := setupSvcTest(t)
	for model, want := range map[string]LookupModelResponse{
		"claude-opus-4-7":  {Known: true, ContextWindow: 1_000_000},
		"claude-haiku-5-5": {Known: false, ContextWindow: 1_000_000},
		"glm-5.4":          {Known: true, ContextWindow: 1_000_000},
		"nobody-knows":     {},
	} {
		resp, err := svc.LookupModel(ctx, &LookupModelRequest{ID: model})
		require.NoError(t, err)
		assert.Equal(t, want.ContextWindow, resp.ContextWindow, model)
		assert.Equal(t, want.Known, resp.Known, model)
	}

	repo.EXPECT().Find(gomock.Any(), int64(1)).Return(&llm_provider_entity.LLMProvider{ID: 1, Type: "anthropic", APIKey: "k", Status: 1}, nil)
	doer.respond(200, `{"data":[{"id":"glm-5.4"},{"id":"claude-haiku-5-5"},{"id":"nobody-knows"}]}`)
	resp, err := svc.PreviewModels(ctx, &PreviewModelsRequest{ID: 1, Type: "anthropic"})
	require.NoError(t, err)
	require.Len(t, resp.Items, 3)
	assert.Equal(t, []int{1_000_000, 1_000_000, 0}, []int{resp.Items[0].ContextWindow, resp.Items[1].ContextWindow, resp.Items[2].ContextWindow})
}

// 模型列表与选择器显示的数字会随资料变,所以资料换了也要发 config:changed。
func TestCatalogReplaced_EmitsConfigChanged(t *testing.T) {
	got := registerConfigChangeSpy(t)
	replaceCatalog(t, usagekit.ModelEntry{Name: "glm-*", ContextLength: 128_000})
	assert.Equal(t, [][]string{{syncwire.KindLLMProvider}}, *got)
}
