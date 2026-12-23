package usage_view_svc

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

// officialSource 是官方价的来源,默认是内置的一份。
var officialSource atomic.Pointer[func() usagekit.Catalog]

// SetOfficialCatalog 换掉官方价的来源:拿到 server 下发的资料之后,由管它的服务注册。src 每次
// 查询都会被调用,应当直接交回已经在内存里的那一份。
func SetOfficialCatalog(src func() usagekit.Catalog) { officialSource.Store(&src) }

// OfficialCatalog 是此刻用来取官方价的资料。
func OfficialCatalog() usagekit.Catalog {
	if src := officialSource.Load(); src != nil {
		return (*src)()
	}
	return builtin.BuiltinCatalog()
}

// catalog 是取价所需的全部资料:官方价加本机的自定义单价。
func (s *usageViewSvc) catalog(ctx context.Context) (usagekit.Catalog, error) {
	custom, err := model_price_svc.Default().List(ctx)
	if err != nil {
		return usagekit.Catalog{}, fmt.Errorf("list custom prices: %w", err)
	}
	c := s.official()
	c.Custom = custom
	return c, nil
}

// pricer 记住取过的价。规则只有 Catalog.Price 那一份;这里只避免对同一个答案反复去问 ——
// 一次匹配要扫整张资料表,而账单按「供应商 × 模型 × 天」取价。
type pricer struct {
	catalog usagekit.Catalog
	// changes 是全部官方价的生效日,升序。相邻两个生效日之间,同一个模型的价格不变。
	changes []string
	quotes  map[quoteKey]usagekit.Quote
}

type quoteKey struct {
	provider, model string
	// period 是 changes 里已经生效的条数。
	period int
}

func newPricer(c usagekit.Catalog) *pricer {
	p := &pricer{catalog: c, quotes: map[quoteKey]usagekit.Quote{}}
	for _, m := range c.Models {
		for _, price := range m.Prices {
			p.changes = append(p.changes, price.EffectiveFrom)
		}
	}
	slices.Sort(p.changes)
	p.changes = slices.Compact(p.changes)
	return p
}

func (p *pricer) quote(provider, model, day string) usagekit.Quote {
	period, found := slices.BinarySearch(p.changes, day)
	if found {
		period++
	}
	key := quoteKey{provider, model, period}
	q, ok := p.quotes[key]
	if !ok {
		q = p.catalog.Price(provider, model, day)
		p.quotes[key] = q
	}
	return q
}

// seriesOf 是按系列计价时那条系列的写法,否则为空。
func seriesOf(q usagekit.Quote) string {
	if q.Series {
		return q.Entry
	}
	return ""
}

// providers 是现存的供应商,按建立的先后。
type providers []llm_provider_repo.ProviderName

func liveProviders(ctx context.Context) (providers, error) {
	list, err := llm_provider_repo.LLMProvider().ListNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	return list, nil
}

// of 交回 provider_key 对应的那一组:现存的用现在的名字,查不到的都算已删除。
func (l providers) of(key string) Provider {
	if key == "" {
		return Provider{Kind: KindNone}
	}
	if i := l.index(key); i < len(l) {
		return Provider{Key: key, Name: l[i].Name}
	}
	return Provider{Key: key, Kind: KindDeleted}
}

// index 是它在现存供应商里的位置,不在其中时为 len(l)。
func (l providers) index(key string) int {
	if i := slices.IndexFunc(l, func(p llm_provider_repo.ProviderName) bool { return p.ProviderKey == key }); i >= 0 {
		return i
	}
	return len(l)
}

// compare 是单价里各组的次序:现存的按建立先后,已删除的在后,未绑定的排最后。
func (l providers) compare(a, b Provider) int {
	return cmp.Or(compareUnbound(a, b), cmp.Compare(l.index(a.Key), l.index(b.Key)), cmp.Compare(a.Key, b.Key))
}

// compareUnbound 把未绑定供应商的那一组排到最后。
func compareUnbound(a, b Provider) int {
	switch {
	case (a.Kind == KindNone) == (b.Kind == KindNone):
		return 0
	case a.Kind == KindNone:
		return 1
	default:
		return -1
	}
}
