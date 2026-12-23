package usage_view_svc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func (s *usageViewSvc) Prices(ctx context.Context) (*PriceList, error) {
	groups, err := s.priceGroups(ctx)
	if err != nil {
		logger.Ctx(ctx).Error("usage_view_svc.Prices: list prices failed", zap.Error(err))
		return nil, err
	}
	return &PriceList{Groups: groups}, nil
}

func (s *usageViewSvc) priceGroups(ctx context.Context) ([]PriceGroup, error) {
	now := s.now()
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	live, err := liveProviders(ctx)
	if err != nil {
		return nil, err
	}
	models, err := s.knownModels(ctx, now, live, catalog.Custom)
	if err != nil {
		return nil, err
	}
	today := now.Format(time.DateOnly)
	out := make([]PriceGroup, 0, len(models))
	for key, names := range models {
		if rows := priceRows(catalog, key, names, today); len(rows) > 0 {
			out = append(out, PriceGroup{Provider: live.of(key), Rows: rows})
		}
	}
	slices.SortFunc(out, func(a, b PriceGroup) int { return live.compare(a.Provider, b.Provider) })
	return out, nil
}

// modelSet 是 provider_key → 整理后的模型名。
type modelSet map[string]map[string]struct{}

func (m modelSet) add(provider, model string) {
	if m[provider] == nil {
		m[provider] = map[string]struct{}{}
	}
	if name := usagekit.Normalize(model); name != "" {
		m[provider][name] = struct{}{}
	}
}

// knownModels 是各家供应商用过的、已启用的,以及单独定过价的模型。最后一种要列:单价是跨设备
// 同步的,在这台机器上没用过也得看得到、清得掉。
func (s *usageViewSvc) knownModels(
	ctx context.Context, now time.Time, live providers, custom []usagekit.CustomPrice,
) (modelSet, error) {
	models := modelSet{}
	type used struct{ provider, model string }
	seen := map[used]struct{}{} // 同一个原名会出现在成千上万个桶里,只整理一次
	err := s.each(ctx, now, func(b usagekit.Bucket) {
		seen[used{b.ProviderKey, b.ModelKey}] = struct{}{}
	})
	if err != nil {
		return nil, err
	}
	for u := range seen {
		models.add(u.provider, u.model)
	}
	for _, p := range live {
		rows, err := llm_provider_repo.LLMProvider().ListModels(ctx, p.ID)
		if err != nil {
			return nil, fmt.Errorf("list models of provider %s: %w", p.ProviderKey, err)
		}
		for _, m := range rows {
			if m.IsEnabled() {
				models.add(p.ProviderKey, m.ModelID)
			}
		}
	}
	for _, p := range custom {
		if isSeries(p.Name) {
			models.add(p.ProviderKey, "") // 只有系列价的供应商也要有这一组
		} else {
			models.add(p.ProviderKey, p.Name)
		}
	}
	return models, nil
}

func isSeries(name string) bool { return strings.Contains(usagekit.Normalize(name), "*") }

// ownPrices 是一家供应商的自定义单价。取价时只用得到它们,其余的不必每次都比一遍。
func ownPrices(custom []usagekit.CustomPrice, provider string) []usagekit.CustomPrice {
	return slices.DeleteFunc(slices.Clone(custom), func(p usagekit.CustomPrice) bool { return p.ProviderKey != provider })
}

func priceRows(catalog usagekit.Catalog, provider string, names map[string]struct{}, today string) []PriceRow {
	own := ownPrices(catalog.Custom, provider)
	catalog.Custom = own
	covers := map[string]int{}
	models := make([]PriceRow, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		quote := catalog.Price(provider, name, today)
		row := PriceRow{Name: name, Source: quote.Source, PricedBy: seriesOf(quote)}
		if quote.Source != usagekit.SourceUnpriced {
			row.Price = &quote.Price
		}
		if quote.Source == usagekit.SourceCustom {
			if quote.Series {
				covers[quote.Entry]++
			} else {
				row.Clearable = true
				row.AfterClear = withoutOwnPrice(catalog, name).Price(provider, name, today).Source
			}
		}
		models = append(models, row)
	}
	var series []PriceRow
	for _, p := range own {
		if isSeries(p.Name) {
			series = append(series, PriceRow{
				Name: p.Name, Series: true, Covers: covers[p.Name], Source: usagekit.SourceCustom, Price: &p.Price, Clearable: true,
			})
		}
	}
	slices.SortFunc(series, func(a, b PriceRow) int { return cmp.Compare(a.Name, b.Name) })
	return append(series, models...)
}

// withoutOwnPrice 是清除 name 的单独定价之后的资料。
func withoutOwnPrice(c usagekit.Catalog, name string) usagekit.Catalog {
	c.Custom = slices.DeleteFunc(slices.Clone(c.Custom), func(p usagekit.CustomPrice) bool {
		return usagekit.Normalize(p.Name) == name
	})
	return c
}

func (s *usageViewSvc) PreviewSeries(ctx context.Context, req *SeriesPreviewRequest) (*SeriesPreview, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	out, err := s.previewSeries(ctx, req.ProviderKey, req.Pattern, req.Model)
	if err != nil {
		logger.Ctx(ctx).Error("usage_view_svc.PreviewSeries: preview series failed", zap.Error(err))
	}
	return out, err
}

func (s *usageViewSvc) previewSeries(ctx context.Context, provider, pattern, editing string) (*SeriesPreview, error) {
	out := &SeriesPreview{Applies: []string{}, OwnPriced: []string{}, OtherSeries: []string{}}
	var invalid *usagekit.FieldError
	if err := usagekit.ValidatePattern(pattern); errors.As(err, &invalid) {
		out.Problem = invalid.Reason
		return out, nil
	}
	custom, err := model_price_svc.Default().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list custom prices: %w", err)
	}
	own := ownPrices(custom, provider)
	key := usagekit.Normalize(pattern)
	if slices.ContainsFunc(own, func(p usagekit.CustomPrice) bool { return usagekit.Normalize(p.Name) == key }) {
		out.Problem = model_price_svc.ReasonDuplicate
		return out, nil
	}
	live, err := liveProviders(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	models, err := s.knownModels(ctx, now, live, own)
	if err != nil {
		return nil, err
	}
	models.add(provider, editing)
	// 当作已经存下来去取价,结果就是保存之后的归属。
	candidate := usagekit.CustomPrice{ProviderKey: provider, Name: key}
	alone := usagekit.Catalog{Custom: []usagekit.CustomPrice{candidate}}
	saved := usagekit.Catalog{Custom: append(own, candidate)}
	for _, name := range slices.Sorted(maps.Keys(models[provider])) {
		if alone.Price(provider, name, "").Source != usagekit.SourceCustom {
			continue // 不符合这个写法
		}
		switch quote := saved.Price(provider, name, ""); {
		case !quote.Series:
			out.OwnPriced = append(out.OwnPriced, name)
		case quote.Entry != key:
			out.OtherSeries = append(out.OtherSeries, name)
		default:
			out.Applies = append(out.Applies, name)
		}
	}
	return out, nil
}
