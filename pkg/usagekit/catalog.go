package usagekit

import "strings"

// longContextMark 是名字里声明百万上下文的标记,longContextLength 是它代表的长度。
const (
	longContextMark   = "[1m]"
	longContextLength = 1_000_000
)

// ModelEntry 是模型资料表里的一项:一个完整模型名或一个系列,记有官方价、上下文长度或两者。
type ModelEntry struct {
	Name          string       `json:"name"`
	Vendor        string       `json:"vendor,omitempty"`
	Prices        []DatedPrice `json:"prices,omitempty"`
	ContextLength int          `json:"contextLength,omitempty"`
}

// DatedPrice 是一条带生效日期的官方价。
type DatedPrice struct {
	// EffectiveFrom 是生效日(YYYY-MM-DD,含当天)。
	EffectiveFrom string `json:"effectiveFrom"`
	Price         Price  `json:"price"`
	SourceURL     string `json:"sourceUrl,omitempty"`
	CheckedOn     string `json:"checkedOn,omitempty"`
}

// CustomPrice 是用户按「供应商 + 模型名或系列」保存的单价,对全部日期生效。
type CustomPrice struct {
	// ProviderKey 为空表示「未绑定供应商」,它是一个独立的供应商。
	ProviderKey string `json:"providerKey"`
	Name        string `json:"name"`
	Price       Price  `json:"price"`
}

// Catalog 是取价与取上下文长度所需的全部资料。
type Catalog struct {
	Models []ModelEntry  `json:"models"`
	Custom []CustomPrice `json:"custom,omitempty"`
}

// Source 说明单价来自哪里。
type Source string

// 单价来源。
const (
	SourceCustom   Source = "custom"
	SourceOfficial Source = "official"
	SourceUnpriced Source = "unpriced"
)

// Quote 是一次取价的结果。
type Quote struct {
	Source Source `json:"source"`
	// Price 仅在 Source 不是 SourceUnpriced 时有意义。
	Price Price `json:"price"`
	// Entry 是命中那一项的写法;Series 为真时它就是系列写法。
	Entry  string `json:"entry,omitempty"`
	Series bool   `json:"series,omitempty"`
	// EffectiveFrom 是所用官方价的生效日,自定义价为空。
	EffectiveFrom string `json:"effectiveFrom,omitempty"`
}

// ContextMatch 是一次取上下文长度的结果。
type ContextMatch struct {
	Length int `json:"length"`
	// Entry 是命中那一项的写法;长度来自名字里的 [1m] 标记时为空。
	Entry  string `json:"entry,omitempty"`
	Series bool   `json:"series,omitempty"`
}

// Price 按「自定义 → 官方 → 未定价」给 day(YYYY-MM-DD)那天的用量取价。自定义与官方各自
// 先找完整模型名再找系列,自定义价只在它的供应商内有效。
func (c Catalog) Price(providerKey, model, day string) Quote {
	var own []CustomPrice
	for _, p := range c.Custom {
		if p.ProviderKey == providerKey {
			own = append(own, p)
		}
	}
	if m := matching(model, own, func(p CustomPrice) string { return p.Name }); len(m) > 0 {
		return Quote{Source: SourceCustom, Price: m[0].item.Price, Entry: m[0].name, Series: m[0].series}
	}
	return c.officialPrice(model, day)
}

// officialPrice 按优先级找当天已有生效价格的那一项;当天还没有任何一条生效时,用优先级
// 最高那一项里最早的一条。
func (c Catalog) officialPrice(model, day string) Quote {
	var priced []ModelEntry
	for _, e := range c.Models {
		if len(e.Prices) > 0 {
			priced = append(priced, e)
		}
	}
	matches := matching(model, priced, func(e ModelEntry) string { return e.Name })
	if len(matches) == 0 {
		return Quote{Source: SourceUnpriced}
	}
	quote := func(m nameMatch[ModelEntry], p DatedPrice) Quote {
		return Quote{Source: SourceOfficial, Price: p.Price, Entry: m.name, Series: m.series, EffectiveFrom: p.EffectiveFrom}
	}
	for _, m := range matches {
		var current *DatedPrice
		for i, p := range m.item.Prices {
			if p.EffectiveFrom <= day && (current == nil || p.EffectiveFrom > current.EffectiveFrom) {
				current = &m.item.Prices[i]
			}
		}
		if current != nil {
			return quote(m, *current)
		}
	}
	earliest := matches[0].item.Prices[0]
	for _, p := range matches[0].item.Prices[1:] {
		if p.EffectiveFrom < earliest.EffectiveFrom {
			earliest = p
		}
	}
	return quote(matches[0], earliest)
}

// Context 从模型资料取上下文长度;不知道时返回 false,不猜。
//
// 只在后端没上报、用户也没填时调用:到这一步,名字带 [1m] 的按 1,000,000 计。
func (c Catalog) Context(model string) (ContextMatch, bool) {
	if strings.Contains(strings.ToLower(model), longContextMark) {
		return ContextMatch{Length: longContextLength}, true
	}
	var sized []ModelEntry
	for _, e := range c.Models {
		if e.ContextLength > 0 {
			sized = append(sized, e)
		}
	}
	m := matching(model, sized, func(e ModelEntry) string { return e.Name })
	if len(m) == 0 {
		return ContextMatch{}, false
	}
	return ContextMatch{Length: m[0].item.ContextLength, Entry: m[0].name, Series: m[0].series}, true
}
