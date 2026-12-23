package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo/mock_model_price_repo"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// Given 单价不合法 / 系列重复 / 写库失败, When 从界面保存, Then 前两种指出是哪个字段、什么原因,
// 不当成异常;写库失败才是错误。
func TestSetModelPrice_SeparatesFieldProblemsFromFailures(t *testing.T) {
	repo := mock_model_price_repo.NewMockModelPriceRepo(gomock.NewController(t))
	prev := model_price_repo.ModelPrice()
	model_price_repo.RegisterModelPrice(repo)
	t.Cleanup(func() { model_price_repo.RegisterModelPrice(prev) })
	a := &App{ctx: context.Background()}
	one, two, many := 1.0, 2.0, 0.0000001
	set := func(name string, draft usagekit.PriceDraft, add bool) (*ModelPriceProblem, error) {
		return a.SetModelPrice(&model_price_svc.SetRequest{ProviderKey: "relay", Name: name, Price: draft, Add: add})
	}

	problem, err := set("glm-5.4", usagekit.PriceDraft{Input: &one, Output: &many}, false)
	require.NoError(t, err)
	assert.Equal(t, &ModelPriceProblem{Field: usagekit.FieldOutput, Reason: usagekit.ReasonTooManyDecimals}, problem)

	repo.EXPECT().FindByKey(gomock.Any(), "relay", "glm*").Return(&model_price_entity.ModelPrice{ID: 4}, nil)
	problem, err = set("glm*", usagekit.PriceDraft{Input: &one, Output: &two}, true)
	require.NoError(t, err)
	assert.Equal(t, &ModelPriceProblem{Field: usagekit.FieldName, Reason: model_price_svc.ReasonDuplicate}, problem)

	repo.EXPECT().FindByKey(gomock.Any(), "relay", "glm-5.4").Return(nil, nil).Times(2)
	repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("disk full"))
	problem, err = set("glm-5.4", usagekit.PriceDraft{Input: &one, Output: &two}, false)
	require.ErrorContains(t, err, "disk full")
	assert.Nil(t, problem)

	repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	problem, err = set("glm-5.4", usagekit.PriceDraft{Input: &one, Output: &two}, false)
	require.NoError(t, err)
	assert.Nil(t, problem)
}
