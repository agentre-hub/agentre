package sync_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// modelPriceAdapter 同步自定义单价。账号内自然键是（供应商, 整理后的名字），由载荷算出、放在
// scope 列（syncwire.ModelPriceKey）。
type modelPriceAdapter struct{ baseAdapter }

func (modelPriceAdapter) kind() string { return syncwire.KindModelPrice }

func (modelPriceAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &model_price_entity.ModelPrice{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindModelPrice, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.ModelPricePayload{
		ProviderKey: row.ProviderKey, Name: row.Name,
		Input: row.InputRate.Float64(), Output: row.OutputRate.Float64(),
		CacheRead:    dollars(row.CacheReadRate),
		CacheWrite5m: dollars(row.CacheWrite5mRate),
		CacheWrite1h: dollars(row.CacheWrite1hRate),
	})
	if err != nil {
		return nil, err
	}
	return &outbound{
		SyncID: row.SyncID, UpdatedAt: row.Updatetime,
		ScopeSyncID: syncwire.ModelPriceKey(row.ProviderKey, row.NameKey), Payload: payload,
	}, nil
}

func dollars(r *usagekit.Rate) *float64 {
	if r == nil {
		return nil
	}
	v := r.Float64()
	return &v
}

// refs 供应商不是引用：它删掉之后，它的单价照样要到达各端。
func (modelPriceAdapter) refs(*inbound) []ref { return nil }

// rowOf 把载荷过一遍与本机保存相同的校验；不合法的不落库。
func (modelPriceAdapter) rowOf(in *inbound) (*model_price_entity.ModelPrice, error) {
	var p syncwire.ModelPricePayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return nil, err
	}
	return model_price_entity.New(p.ProviderKey, p.Name, usagekit.PriceDraft{
		Input: &p.Input, Output: &p.Output,
		CacheRead: p.CacheRead, CacheWrite5m: p.CacheWrite5m, CacheWrite1h: p.CacheWrite1h,
	})
}

// localTwin 见 accountFirst。
func (a modelPriceAdapter) localTwin(ctx context.Context, in *inbound) (string, error) {
	row, err := a.rowOf(in)
	if err != nil {
		return "", err
	}
	held, err := model_price_repo.ModelPrice().FindByKey(ctx, row.ProviderKey, row.NameKey)
	if err != nil || held == nil || held.SyncID == in.SyncID {
		return "", err
	}
	return held.SyncID, nil
}

func (a modelPriceAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	row, err := a.rowOf(in)
	if err != nil {
		return err
	}
	held := &model_price_entity.ModelPrice{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindModelPrice, in.SyncID, held)
	if err != nil {
		return err
	}
	if !found {
		if held, err = model_price_repo.ModelPrice().FindByKey(ctx, row.ProviderKey, row.NameKey); err != nil {
			return err
		}
		if held == nil {
			row.SyncID = in.SyncID
			return model_price_repo.ModelPrice().Create(ctx, row)
		}
		// 本机为同一个键另建过一行：自然键就是身份，让那一行改用账号里这个同步标识。
		if err := model_price_repo.ModelPrice().SetSyncID(ctx, held.ID, in.SyncID); err != nil {
			return err
		}
	}
	if !held.IsActive() {
		// 本机清除了它、删除还没送到账号：不救活。版本号照常跟上，补墓碑那一步
		// （reconcileLostTombstones）据此把删除送出去。
		return nil
	}
	row.ID = held.ID
	return model_price_repo.ModelPrice().Update(ctx, row)
}

func (modelPriceAdapter) remove(ctx context.Context, in *inbound) error {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindModelPrice, in.SyncID)
	if err != nil || id == 0 {
		return err
	}
	return model_price_repo.ModelPrice().Delete(ctx, id)
}
