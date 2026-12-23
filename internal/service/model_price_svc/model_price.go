// Package model_price_svc 管自定义单价（spec 2026-12-22-token-usage「计价规则」「单价」）：
// 按「供应商 + 完整模型名或系列」设、改、清除，对全部日期生效，随账号同步。
//
// 取价与算账不在这里：List 的结果交给 usagekit.Catalog.Custom，规则只有那一份。
package model_price_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// ReasonDuplicate 是新写的系列与这家供应商已有的一条相同，和 usagekit 的原因码一起用。
const ReasonDuplicate usagekit.Reason = "duplicate"

// ModelPriceSvc 自定义单价应用服务。
type ModelPriceSvc interface {
	// List 全部自定义单价，按供应商、名字排序。
	List(ctx context.Context) ([]usagekit.CustomPrice, error)
	// Set 保存一条单价：已有就改，没有就新建。不合法时返回 *usagekit.FieldError，指出是
	// 哪个字段，原单价不变。
	Set(ctx context.Context, req *SetRequest) error
	// Clear 清除一条单价（「恢复官方价」「清除单价」）；本来就没有时什么都不做。
	Clear(ctx context.Context, providerKey, name string) error
}

// SetRequest 是要保存的一条单价。
type SetRequest struct {
	// ProviderKey 是供应商的 provider_key，与用量记录里的同一个值；空 = 未绑定供应商。
	ProviderKey string `json:"providerKey"`
	// Name 是完整模型名，或带 * 的系列。
	Name  string              `json:"name"`
	Price usagekit.PriceDraft `json:"price"`
	// Add 表示用户新写了一个系列：这家供应商已有相同的一条时拒绝（ReasonDuplicate），
	// 而不是改掉那一条。
	Add bool `json:"add"`
}

type modelPriceSvc struct{}

// New 构造默认实现。
func New() ModelPriceSvc { return &modelPriceSvc{} }

var defaultSvc = New()

// Default 取默认服务单例。
func Default() ModelPriceSvc { return defaultSvc }

func (s *modelPriceSvc) List(ctx context.Context) ([]usagekit.CustomPrice, error) {
	rows, err := model_price_repo.ModelPrice().List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]usagekit.CustomPrice, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Custom())
	}
	return out, nil
}

func (s *modelPriceSvc) Set(ctx context.Context, req *SetRequest) error {
	err := s.set(ctx, req)
	var invalid *usagekit.FieldError
	if err != nil && !errors.As(err, &invalid) {
		logger.Ctx(ctx).Error("model_price_svc.Set: save price failed",
			zap.String("providerKey", req.ProviderKey), zap.String("name", req.Name), zap.Error(err))
	}
	return err
}

func (s *modelPriceSvc) set(ctx context.Context, req *SetRequest) error {
	row, err := model_price_entity.New(req.ProviderKey, req.Name, req.Price)
	if err != nil {
		return err
	}
	held, err := model_price_repo.ModelPrice().FindByKey(ctx, row.ProviderKey, row.NameKey)
	if err != nil {
		return err
	}
	if held == nil {
		if err := model_price_repo.ModelPrice().Create(ctx, row); err != nil {
			return err
		}
		sync_svc.NotifyCreate(ctx, syncwire.KindModelPrice, row.ID, row.SyncMeta)
		return nil
	}
	if req.Add {
		return &usagekit.FieldError{Field: usagekit.FieldName, Reason: ReasonDuplicate}
	}
	row.ID = held.ID
	if err := model_price_repo.ModelPrice().Update(ctx, row); err != nil {
		return err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindModelPrice, held.ID, held.SyncMeta)
	return nil
}

func (s *modelPriceSvc) Clear(ctx context.Context, providerKey, name string) error {
	err := s.clear(ctx, providerKey, name)
	if err != nil {
		logger.Ctx(ctx).Error("model_price_svc.Clear: clear price failed",
			zap.String("providerKey", providerKey), zap.String("name", name), zap.Error(err))
	}
	return err
}

func (s *modelPriceSvc) clear(ctx context.Context, providerKey, name string) error {
	held, err := model_price_repo.ModelPrice().FindByKey(ctx, strings.TrimSpace(providerKey), usagekit.Normalize(name))
	if err != nil || held == nil {
		return err
	}
	if err := model_price_repo.ModelPrice().Delete(ctx, held.ID); err != nil {
		return err
	}
	sync_svc.NotifyDelete(ctx, syncwire.KindModelPrice, held.ID, held.SyncMeta)
	return nil
}
