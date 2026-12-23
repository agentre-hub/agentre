// Package builtin 是随程序分发的内置模型资料。
package builtin

import (
	"math"
	"slices"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// checkedOn 是本份资料逐条打开来源页面核对的日期。
const checkedOn = "2026-12-22"

// thirdPartyURL 是改动前使用的第三方目录。只用于上下文长度:名字在目录里逐字收录、
// 而厂商页面没有它现行数字时,沿用目录的数字,免得原本能显示的变成不知道。
const thirdPartyURL = "https://github.com/cago-frame/agents"

// Entry 是内置资料的一项,外加上下文长度的出处(单价的出处记在各条 DatedPrice 上)。
type Entry struct {
	usagekit.ModelEntry
	ContextSourceURL string
	ContextCheckedOn string
}

// Entries 返回内置资料及其出处,每次调用返回一份新的副本。
//
// 收录规则:数字只取自厂商官方页面,查不到就留空。价格是美元 / 百万 token 的标准档,
// 长上下文加价、批量、快速模式与区域价不计;只以人民币公布的价格不换算、不收录。
func Entries() []Entry {
	return slices.Concat(anthropic(), openai(), google(), deepseek(), zhipu(), xai(),
		moonshot(), minimax(), alibaba(), xiaomi())
}

// BuiltinCatalog 返回内置模型资料,每次调用返回一份新的副本。
func BuiltinCatalog() usagekit.Catalog {
	var c usagekit.Catalog
	for _, e := range Entries() {
		c.Models = append(c.Models, e.ModelEntry)
	}
	return c
}

// none 表示该格留空(按输入价计)。
const none = -1

func rate(v float64) usagekit.Rate { return usagekit.Rate(math.Round(v * 1_000_000)) }

// usd 按「输入、输出、缓存读、5 分钟写、1 小时写」造一条带出处的官方价。
func usd(from, source string, input, output, cacheRead, write5m, write1h float64) usagekit.DatedPrice {
	cell := func(v float64) *usagekit.Rate {
		if v == none {
			return nil
		}
		r := rate(v)
		return &r
	}
	return usagekit.DatedPrice{
		EffectiveFrom: from,
		Price: usagekit.Price{
			Input: rate(input), Output: rate(output),
			CacheRead: cell(cacheRead), CacheWrite5m: cell(write5m), CacheWrite1h: cell(write1h),
		},
		SourceURL: source,
		CheckedOn: checkedOn,
	}
}

func entry(vendor, name string, length int, source string, prices ...usagekit.DatedPrice) Entry {
	e := Entry{ModelEntry: usagekit.ModelEntry{Name: name, Vendor: vendor, ContextLength: length, Prices: prices}}
	if length > 0 {
		e.ContextSourceURL, e.ContextCheckedOn = source, checkedOn
	}
	return e
}

// contextOnly 为一组只知道上下文长度的名字造项。
func contextOnly(vendor string, length int, source string, names ...string) []Entry {
	out := make([]Entry, 0, len(names))
	for _, n := range names {
		out = append(out, entry(vendor, n, length, source))
	}
	return out
}
