package app

import (
	"errors"

	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// UsageOverview 汇总本机的 token 用量，供「设置 → 用量」的 Token 视图。
func (a *App) UsageOverview(req *usage_view_svc.OverviewRequest) (*usage_view_svc.Overview, error) {
	res, err := usage_view_svc.Default().Overview(a.ctx, req)
	return res, codedError(err)
}

// RefreshModelCatalog 现在就向账号 server 取一次模型资料(「用量」页打开时、开着时每分钟
// 调一次)。未登录时什么也不做;取到的新资料经 usage:changed 让页面重取。
func (a *App) RefreshModelCatalog() error {
	if s := model_catalog_svc.Default(); s != nil {
		return codedError(s.Refresh(a.ctx))
	}
	return nil
}

// UsageBill 算本机某个自然月的账单。
func (a *App) UsageBill(req *usage_view_svc.BillRequest) (*usage_view_svc.Bill, error) {
	res, err := usage_view_svc.Default().Bill(a.ctx, req)
	return res, codedError(err)
}

// AccountUsageOverview 读整个账号的 token 用量，供「整个账号」下的 Token 视图。账号没开启活跃
// 统计不算错误，看答复里的 NotEnabled。
func (a *App) AccountUsageOverview(req *usage_view_svc.OverviewRequest) (*usage_view_svc.AccountOverview, error) {
	res, err := usage_view_svc.Default().AccountOverview(a.ctx, req)
	return res, codedError(err)
}

// AccountUsageBill 读整个账号某个自然月的账单。
func (a *App) AccountUsageBill(req *usage_view_svc.BillRequest) (*usage_view_svc.AccountBill, error) {
	res, err := usage_view_svc.Default().AccountBill(a.ctx, req)
	return res, codedError(err)
}

// UsagePrices 列出各家供应商的模型与单价。
func (a *App) UsagePrices() (*usage_view_svc.PriceList, error) {
	res, err := usage_view_svc.Default().Prices(a.ctx)
	return res, codedError(err)
}

// PreviewPriceSeries 说明一个还没保存的系列写法会管到哪些模型，或者为什么不能用。
func (a *App) PreviewPriceSeries(req *usage_view_svc.SeriesPreviewRequest) (*usage_view_svc.SeriesPreview, error) {
	res, err := usage_view_svc.Default().PreviewSeries(a.ctx, req)
	return res, codedError(err)
}

// ModelPriceProblem 是一条单价不能保存的原因：哪个字段、什么问题。文案由界面给。
type ModelPriceProblem struct {
	Field  usagekit.Field  `json:"field"`
	Reason usagekit.Reason `json:"reason"`
}

// SetModelPrice 保存一条自定义单价。填得不对时交回 ModelPriceProblem，不算错误；都没有就是存好了。
func (a *App) SetModelPrice(req *model_price_svc.SetRequest) (*ModelPriceProblem, error) {
	err := model_price_svc.Default().Set(a.ctx, req)
	var invalid *usagekit.FieldError
	if errors.As(err, &invalid) {
		return &ModelPriceProblem{Field: invalid.Field, Reason: invalid.Reason}, nil
	}
	return nil, codedError(err)
}

// ClearModelPrice 清除一条自定义单价。
func (a *App) ClearModelPrice(providerKey, name string) error {
	return codedError(model_price_svc.Default().Clear(a.ctx, providerKey, name))
}
