// Package model_price_repo 是自定义单价的持久化访问。
package model_price_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
)

//go:generate mockgen -source model_price.go -destination mock_model_price_repo/mock_model_price.go

// ModelPriceRepo 自定义单价仓储。
type ModelPriceRepo interface {
	// List 全部存活的单价，按供应商、名字排序。
	List(ctx context.Context) ([]*model_price_entity.ModelPrice, error)
	// FindByKey 按（供应商, 整理后的名字）取存活的那一行；未命中返回 (nil, nil)。
	FindByKey(ctx context.Context, providerKey, nameKey string) (*model_price_entity.ModelPrice, error)
	Create(ctx context.Context, p *model_price_entity.ModelPrice) error
	// Update 写名字的写法与五格单价，不碰同步元数据；行已被清除时返回 gorm.ErrRecordNotFound。
	Update(ctx context.Context, p *model_price_entity.ModelPrice) error
	// SetSyncID 让本机那一行改用账号里胜出的同步标识。
	SetSyncID(ctx context.Context, id int64, syncID string) error
	// Delete 软删：删除要先送到账号，行得留着。
	Delete(ctx context.Context, id int64) error
}

var defaultModelPrice ModelPriceRepo

// ModelPrice 取默认仓储单例。
func ModelPrice() ModelPriceRepo { return defaultModelPrice }

// RegisterModelPrice 注入仓储实现，由 bootstrap 调用一次。
func RegisterModelPrice(impl ModelPriceRepo) { defaultModelPrice = impl }

type modelPriceRepo struct{}

// NewModelPrice 构造默认 GORM 实现。
func NewModelPrice() ModelPriceRepo { return &modelPriceRepo{} }

func (r *modelPriceRepo) List(ctx context.Context) ([]*model_price_entity.ModelPrice, error) {
	var rows []*model_price_entity.ModelPrice
	err := db.Ctx(ctx).Where("status = ?", consts.ACTIVE).Order("provider_key ASC, name_key ASC").Find(&rows).Error
	return rows, err
}

func (r *modelPriceRepo) FindByKey(ctx context.Context, providerKey, nameKey string) (*model_price_entity.ModelPrice, error) {
	out := &model_price_entity.ModelPrice{}
	err := db.Ctx(ctx).Where("provider_key = ? AND name_key = ? AND status = ?", providerKey, nameKey, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *modelPriceRepo) Create(ctx context.Context, p *model_price_entity.ModelPrice) error {
	now := time.Now().UnixMilli()
	if p.Createtime == 0 {
		p.Createtime = now
	}
	p.Updatetime = now
	p.EnsureSyncID()
	return db.Ctx(ctx).Create(p).Error
}

func (r *modelPriceRepo) Update(ctx context.Context, p *model_price_entity.ModelPrice) error {
	res := db.Ctx(ctx).Model(&model_price_entity.ModelPrice{}).
		Where("id = ? AND status = ?", p.ID, consts.ACTIVE).
		Updates(map[string]any{
			"name":                p.Name,
			"input_rate":          p.InputRate,
			"output_rate":         p.OutputRate,
			"cache_read_rate":     p.CacheReadRate,
			"cache_write_5m_rate": p.CacheWrite5mRate,
			"cache_write_1h_rate": p.CacheWrite1hRate,
			"updatetime":          time.Now().UnixMilli(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *modelPriceRepo) SetSyncID(ctx context.Context, id int64, syncID string) error {
	return db.Ctx(ctx).Model(&model_price_entity.ModelPrice{}).Where("id = ?", id).Update("sync_id", syncID).Error
}

func (r *modelPriceRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&model_price_entity.ModelPrice{}).Where("id = ?", id).
		Updates(map[string]any{"status": consts.DELETE, "updatetime": time.Now().UnixMilli()}).Error
}
