package model_price_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo/mock_model_price_repo"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

type recordingSync struct {
	sync_svc.SyncSvc
	changes []sync_svc.LocalChange
}

func (r *recordingSync) NotifyLocalChange(_ context.Context, ch sync_svc.LocalChange) {
	r.changes = append(r.changes, ch)
}

type fixture struct {
	ctx  context.Context
	repo *mock_model_price_repo.MockModelPriceRepo
	sync *recordingSync
	svc  model_price_svc.ModelPriceSvc
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		ctx: context.Background(), sync: &recordingSync{}, svc: model_price_svc.New(),
		repo: mock_model_price_repo.NewMockModelPriceRepo(gomock.NewController(t)),
	}
	prev := model_price_repo.ModelPrice()
	model_price_repo.RegisterModelPrice(f.repo)
	sync_svc.SetDefault(f.sync)
	t.Cleanup(func() {
		model_price_repo.RegisterModelPrice(prev)
		sync_svc.SetDefault(nil)
	})
	return f
}

func amount(v float64) *float64 { return &v }

func price(input float64) usagekit.PriceDraft {
	return usagekit.PriceDraft{Input: amount(input), Output: amount(2)}
}

func heldRow() *model_price_entity.ModelPrice {
	return &model_price_entity.ModelPrice{
		ID: 4, ProviderKey: "relay", Name: "glm-5.4", NameKey: "glm-5.4", InputRate: 1, OutputRate: 1, Status: 1,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "mp-4", SyncAccountID: 7, SyncVersion: 12},
	}
}

func TestSet_GivenNoPriceYet_ThenCreatesItAndQueuesACreate(t *testing.T) {
	f := setup(t)
	f.repo.EXPECT().FindByKey(f.ctx, "", "claude-opus*").Return(nil, nil)
	f.repo.EXPECT().Create(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, p *model_price_entity.ModelPrice) error {
		assert.Equal(t, "Claude-Opus*", p.Name)
		assert.Equal(t, usagekit.Rate(1_500_000), p.InputRate)
		assert.Nil(t, p.CacheReadRate)
		p.ID, p.SyncID = 8, "mp-new"
		return nil
	})

	require.NoError(t, f.svc.Set(f.ctx, &model_price_svc.SetRequest{Name: "Claude-Opus*", Price: price(1.5), Add: true}))
	require.Len(t, f.sync.changes, 1)
	assert.Equal(t, sync_svc.LocalChange{
		Kind: syncwire.KindModelPrice, LocalID: 8, Op: sync_svc.OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "mp-new"},
	}, f.sync.changes[0])
}

// 修改保留同一个同步标识，并带上编辑时见到的版本作基版本。
func TestSet_GivenAnExistingPrice_ThenUpdatesItAndQueuesAnUpdate(t *testing.T) {
	f := setup(t)
	f.repo.EXPECT().FindByKey(f.ctx, "relay", "glm-5.4").Return(heldRow(), nil)
	f.repo.EXPECT().Update(f.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, p *model_price_entity.ModelPrice) error {
		assert.Equal(t, int64(4), p.ID)
		assert.Equal(t, usagekit.Rate(3_000_000), p.InputRate)
		return nil
	})

	require.NoError(t, f.svc.Set(f.ctx, &model_price_svc.SetRequest{ProviderKey: "relay", Name: "z-ai/GLM-5.4", Price: price(3)}))
	require.Len(t, f.sync.changes, 1)
	assert.Equal(t, sync_svc.OpUpdate, f.sync.changes[0].Op)
	assert.Equal(t, heldRow().SyncMeta, f.sync.changes[0].Meta)
}

// 不合法或（新写的系列）与已有的相同时指出字段，什么都不写。
func TestSet_GivenAnInvalidOrDuplicateEntry_ThenNamesTheFieldAndWritesNothing(t *testing.T) {
	f := setup(t)
	var fieldErr *usagekit.FieldError
	err := f.svc.Set(f.ctx, &model_price_svc.SetRequest{Name: "glm-5.4", Price: price(-1)})
	require.ErrorAs(t, err, &fieldErr)
	assert.Equal(t, usagekit.FieldError{Field: usagekit.FieldInput, Reason: usagekit.ReasonOutOfRange}, *fieldErr)

	f.repo.EXPECT().FindByKey(f.ctx, "relay", "glm*").Return(heldRow(), nil)
	err = f.svc.Set(f.ctx, &model_price_svc.SetRequest{ProviderKey: "relay", Name: "GLM*", Price: price(1), Add: true})
	require.ErrorAs(t, err, &fieldErr)
	assert.Equal(t, usagekit.FieldError{Field: usagekit.FieldName, Reason: model_price_svc.ReasonDuplicate}, *fieldErr)
	assert.Empty(t, f.sync.changes)
}

func TestSet_GivenTheWriteFails_ThenNothingIsQueued(t *testing.T) {
	f := setup(t)
	f.repo.EXPECT().FindByKey(f.ctx, "", "glm-5.4").Return(nil, nil)
	f.repo.EXPECT().Create(f.ctx, gomock.Any()).Return(errors.New("disk full"))
	require.ErrorContains(t, f.svc.Set(f.ctx, &model_price_svc.SetRequest{Name: "glm-5.4", Price: price(1)}), "disk full")
	assert.Empty(t, f.sync.changes)
}

func TestClear_DeletesThePriceAndQueuesADelete(t *testing.T) {
	f := setup(t)
	f.repo.EXPECT().FindByKey(f.ctx, "relay", "glm-5.4").Return(heldRow(), nil)
	f.repo.EXPECT().Delete(f.ctx, int64(4)).Return(nil)
	require.NoError(t, f.svc.Clear(f.ctx, "relay", "GLM-5.4"))
	require.Len(t, f.sync.changes, 1)
	assert.Equal(t, sync_svc.OpDelete, f.sync.changes[0].Op)
	assert.Equal(t, heldRow().SyncMeta, f.sync.changes[0].Meta)

	// 已经没有了（另一台设备先清掉）：结果就是想要的，不算失败。
	f.repo.EXPECT().FindByKey(f.ctx, "relay", "glm-5.4").Return(nil, nil)
	require.NoError(t, f.svc.Clear(f.ctx, "relay", "glm-5.4"))
	assert.Len(t, f.sync.changes, 1)
}

func TestList_ReturnsWhatThePricingRulesTake(t *testing.T) {
	f := setup(t)
	f.repo.EXPECT().List(f.ctx).Return([]*model_price_entity.ModelPrice{heldRow()}, nil)
	got, err := f.svc.List(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, []usagekit.CustomPrice{{ProviderKey: "relay", Name: "glm-5.4", Price: usagekit.Price{Input: 1, Output: 1}}}, got)

	f.repo.EXPECT().List(f.ctx).Return(nil, errors.New("locked"))
	_, err = f.svc.List(f.ctx)
	require.Error(t, err)
}
