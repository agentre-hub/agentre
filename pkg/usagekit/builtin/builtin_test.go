package builtin_test

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

func checkContexts(t *testing.T, want map[string]int) {
	t.Helper()
	c := builtin.BuiltinCatalog()
	for name, length := range want {
		if m, _ := c.Context(name); m.Length != length {
			t.Errorf("Context(%q) = %d, want %d", name, m.Length, length)
		}
	}
}

// 改动前经第三方目录(llmcatalog,含按前缀猜)查到、且与厂商官网一致或厂商官网无法
// 复核(目录里逐字收录)的数字:改后必须不变。
func TestGivenNamesShownCorrectlyTodayWhenLookedUpThenTheNumberIsUnchanged(t *testing.T) {
	golden := map[int][]string{
		1_000_000: {
			"claude-fable-5.1", "claude-fable-5-1", "claude-fable-5", "claude-fable-5-2",
			"claude-mythos-5.1", "claude-mythos-5-1", "claude-mythos-5", "claude-mythos-5-2",
			"claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-6", "claude-opus-5",
			"claude-sonnet-5", "claude-sonnet-5-5", "claude-sonnet-5-6",
			"claude-opus-4-8", "claude-opus-4.8", "claude-opus-4-7", "claude-opus-4.7",
			"claude-opus-4-6", "claude-opus-4.6", "claude-sonnet-4-6", "claude-sonnet-4.6",
			"gemini-3", // 没有文档页
			"qwen3-coder-plus", "qwen-coder-plus",
			"mimo-v2.6-pro", "mimo-v2-6-pro", "mimo-v2.6-pro-ultraspeed", "mimo-v2-6-pro-ultraspeed",
			"mimo-v2.6-flash", "mimo-v2-6-flash", "mimo-v2.5", "mimo-v2-5", "mimo-2.5",
			"deepseek-flash", "deepseek-v4.1-flash", "deepseek-v4-1-flash", "deepseek-v4-pro",
			"deepseek-v4", "deepseek-reasoner", "deepseek-v4-flash", "deepseek-chat",
		},
		200_000: {
			"claude-haiku-4-5", "claude-haiku-4.5", "claude-haiku-4-5-20251001",
			"glm-5v-turbo", "glm-5v",
		},
		1_050_000: {
			"gpt-6-astra", "gpt-6", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-sol", "gpt-6.2-sol", "gpt-6.2-astra",
			"gpt-5.6-sol", "gpt-5.6", "gpt-5-6", "gpt-5-6-sol", "gpt-5.6-terra", "gpt-5-6-terra",
			"gpt-5.6-luna", "gpt-5-6-luna", "gpt-5.5", "gpt-5-5", "gpt-5.4", "gpt-5-4",
		},
		400_000:   {"gpt-5.3", "gpt-5-3", "gpt-5-codex", "gpt-5.3-codex", "gpt-5-3-codex"},
		500_000:   {"grok-4.7", "grok-4-7"},
		205_000:   {"minimax-m2.7", "minimax-2.7"},
		262_144:   {"qwen3-max", "qwen3-vl-plus", "qwen-vl-plus"},
		1_048_576: {"kimi-k3"},
		256_000:   {"kimi-k2.6-instant", "kimi-k2-6-instant", "kimi-k2-instant"},
	}
	want := map[string]int{}
	for length, names := range golden {
		for _, n := range names {
			want[n] = length
		}
	}
	checkContexts(t, want)
}

// 改动前认错(按前缀猜或目录过期)或认不出的名字:给厂商官网的数字,查不到就不给。
func TestGivenNamesMisreadTodayWhenLookedUpThenTheyAreCorrectOrUnknown(t *testing.T) {
	checkContexts(t, map[string]int{
		"glm-5.4": 1_000_000, "glm-5.3": 1_000_000, "glm-5.3-flash": 1_000_000, "glm-5.2": 1_000_000,
		"glm-5": 200_000, "glm-5.1": 200_000, "glm-4.5": 128_000,
		"claude-haiku-5-5": 1_000_000, "opus": 1_000_000, "sonnet": 1_000_000, "haiku": 1_000_000,
		"gpt-5.4-mini": 400_000, "gpt-5.4-nano": 400_000, "qwen-max": 32_768,
		"grok-4.6": 500_000, "grok-4.5": 500_000, "grok-4.20": 1_000_000,
		"kimi-k2.6": 262_144, "kimi-k2": 262_144, "kimi-k2.7-code": 262_144,
		"gemini-4-neon": 1_048_576,
		// 旧目录把这一代写成整 1,000,000,各自的文档页都是 1,048,576。
		"gemini-3.8-flash": 1_048_576, "gemini-3.6-flash": 1_048_576, "gemini-3.5-flash": 1_048_576,
		"gemini-3.5-flash-lite": 1_048_576, "gemini-3.1-flash-lite": 1_048_576,
		"gemini-3.1-pro-preview": 1_048_576, "gemini-3-pro-preview": 1_048_576, "gemini-3-flash-preview": 1_048_576,
		"gemini-3.1-pro": 1_048_576, "gemini-3-1-pro": 1_048_576, "gemini-3-pro": 1_048_576, "gemini-3-flash": 1_048_576,
		"gemini-2.5-flash-lite": 1_048_576, "gemini-3.1-pro-preview-customtools": 1_048_576,
		// 厂商文档没有现行数字的,不猜。
		"grok-4": 0, "grok-4-fast": 0, "glm-5.9": 0, "glm-5.3-air": 0,
	})
}

func rate(r *usagekit.Rate) float64 {
	if r == nil {
		return -1
	}
	return r.Float64()
}

// 五格依次为输入、输出、缓存读、5 分钟写、1 小时写;-1 表示留空。
func checkPrice(t *testing.T, model, day string, want [5]float64) {
	t.Helper()
	q := builtin.BuiltinCatalog().Price("", model, day)
	if q.Source != usagekit.SourceOfficial {
		t.Errorf("Price(%q) = %s, want official", model, q.Source)
		return
	}
	p := q.Price
	got := [5]float64{p.Input.Float64(), p.Output.Float64(), rate(p.CacheRead), rate(p.CacheWrite5m), rate(p.CacheWrite1h)}
	if got != want {
		t.Errorf("Price(%q, %s) = %v, want %v", model, day, got, want)
	}
}

func TestGivenModelsInUseWhenPricedThenTheOfficialStandardRatesApply(t *testing.T) {
	for model, want := range map[string][5]float64{
		"claude-opus-5-6": {4, 20, .2, 5, 8}, "claude-opus-5-5": {4, 20, .2, 5, 8},
		"gemini-2.5-flash-lite": {.1, .4, .01, -1, -1}, "gemini-3.1-pro-preview-customtools": {2, 12, .2, -1, -1},
		"claude-opus-5": {5, 25, .5, 6.25, 10}, "claude-opus-4-8": {5, 25, .5, 6.25, 10},
		"claude-opus-4-7": {5, 25, .5, 6.25, 10}, "claude-opus-4-6": {5, 25, .5, 6.25, 10},
		"claude-sonnet-5-6": {2, 10, .1, 2.5, 4}, "claude-sonnet-5-5": {2, 10, .1, 2.5, 4},
		"claude-haiku-5-5": {.1, .5, .01, .125, .2}, "claude-fable-5-2": {8, 40, .2, 10, 16},
		"opus": {4, 20, .2, 5, 8}, "sonnet": {2, 10, .1, 2.5, 4}, "haiku": {.1, .5, .01, .125, .2},
		"gpt-6-sol": {2, 10, .2, 2.5, -1}, "gpt-6.1-sol": {2, 10, .1, 2.5, -1},
		"gpt-6.2-sol": {2, 10, .1, 2.5, -1}, "gpt-6-astra": {10, 50, 1, 12.5, -1},
		"gpt-6.2-astra": {8, 40, .4, 10, -1}, "gpt-5.6-sol": {5, 30, .5, 6.25, -1},
		"gpt-5.5":           {5, 30, .5, -1, -1},
		"deepseek-v4-flash": {.3, 1.2, .006, -1, -1}, "deepseek-v4.1-flash": {.3, 1.2, .006, -1, -1},
		"deepseek-flash": {.3, 1.2, .006, -1, -1}, "deepseek-v4-pro": {1.32, 3.96, .044, -1, -1},
		"glm-5.2": {1.4, 4.4, .26, -1, -1}, "glm-5.3": {1.4, 4.4, .26, -1, -1},
		"glm-5.3-flash": {.15, .5, .03, -1, -1}, "glm-5.4": {1.4, 4.4, .26, -1, -1},
		"gemini-4-neon": {3, 15, .15, -1, -1}, "gemini-3.8-flash": {.75, 3.75, .075, -1, -1},
		"grok-4.7": {2, 6, .5, -1, -1}, "kimi-k3": {3, 15, .3, 3, 6},
		// 限时免费的缓存写记 0,而不是留空(留空会按输入价计)。
		"mimo-v2.6-pro": {.435, .87, .0036, 0, 0},
	} {
		checkPrice(t, model, "2026-12-22", want)
	}
}

func TestGivenAPublishedPriceChangeWhenTheDayArrivesThenTheNewRateApplies(t *testing.T) {
	checkPrice(t, "gemini-3.8-flash", "2026-12-31", [5]float64{.75, 3.75, .075, -1, -1})
	checkPrice(t, "gemini-3.8-flash", "2027-01-01", [5]float64{1.5, 7.5, .15, -1, -1})
	checkPrice(t, "gemini-4-neon", "2027-01-11", [5]float64{3, 15, .15, -1, -1})
	checkPrice(t, "gemini-4-neon", "2027-01-12", [5]float64{3, 15, .15, 3.75, -1})
}

func TestGivenEveryBuiltinEntryThenItIsValidSourcedAndUnique(t *testing.T) {
	entries := builtin.Entries()
	if len(entries) == 0 {
		t.Fatal("内置资料是空的")
	}
	sourced := func(name, src, day string) {
		u, err := url.Parse(src)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			t.Errorf("%s: source %q", name, src)
		}
		if _, err := time.Parse(time.DateOnly, day); err != nil {
			t.Errorf("%s: checked on %q", name, day)
		}
	}
	seen := map[string]bool{}
	for _, e := range entries {
		n := e.Name
		if n == "" || n != usagekit.Normalize(n) || e.Vendor == "" {
			t.Errorf("invalid name or vendor: %q", n)
		}
		if seen[n] {
			t.Errorf("duplicate %q", n)
		}
		seen[n] = true
		if strings.Contains(n, "*") {
			if err := usagekit.ValidatePattern(n); err != nil {
				t.Errorf("%s: %v", n, err)
			}
		}
		if len(e.Prices) == 0 && e.ContextLength == 0 {
			t.Errorf("%s: empty entry", n)
		}
		if e.ContextLength != 0 {
			if _, err := usagekit.ValidateContextLength(float64(e.ContextLength)); err != nil {
				t.Errorf("%s: %v", n, err)
			}
			sourced(n, e.ContextSourceURL, e.ContextCheckedOn)
		}
		days := map[string]bool{}
		for _, p := range e.Prices {
			sourced(n, p.SourceURL, p.CheckedOn)
			if _, err := time.Parse(time.DateOnly, p.EffectiveFrom); err != nil || days[p.EffectiveFrom] {
				t.Errorf("%s: effective %q", n, p.EffectiveFrom)
			}
			days[p.EffectiveFrom] = true
			d := usagekit.PriceDraft{}
			for _, f := range []struct {
				dst **float64
				src *usagekit.Rate
			}{{&d.Input, &p.Price.Input}, {&d.Output, &p.Price.Output}, {&d.CacheRead, p.Price.CacheRead},
				{&d.CacheWrite5m, p.Price.CacheWrite5m}, {&d.CacheWrite1h, p.Price.CacheWrite1h}} {
				if f.src != nil {
					v := f.src.Float64()
					*f.dst = &v
				}
			}
			if _, err := usagekit.ValidatePrice(d); err != nil || p.Price.Input == 0 || p.Price.Output == 0 {
				t.Errorf("%s: price %+v %v", n, p.Price, err)
			}
		}
	}
}

func samePrices(a, b []usagekit.DatedPrice) bool {
	return slices.EqualFunc(a, b, func(x, y usagekit.DatedPrice) bool {
		return x.Price.Input == y.Price.Input && x.Price.Output == y.Price.Output &&
			rate(x.Price.CacheRead) == rate(y.Price.CacheRead) &&
			rate(x.Price.CacheWrite5m) == rate(y.Price.CacheWrite5m) &&
			rate(x.Price.CacheWrite1h) == rate(y.Price.CacheWrite1h)
	})
}

// 系列覆盖到的现有型号,必须在系列给出的每一项上都与系列同值。
func TestGivenASeriesThenEveryExistingSiblingItCoversHasTheSameValues(t *testing.T) {
	entries := builtin.Entries()
	series := 0
	for _, s := range entries {
		if !strings.Contains(s.Name, "*") {
			continue
		}
		series++
		only := usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: s.Name, ContextLength: 1000}}}
		covered := 0
		for _, e := range entries {
			if _, ok := only.Context(e.Name); strings.Contains(e.Name, "*") || !ok {
				continue
			}
			covered++
			if len(s.Prices) > 0 && !samePrices(s.Prices, e.Prices) {
				t.Errorf("series %s covers %s with a different price", s.Name, e.Name)
			}
			if s.ContextLength > 0 && s.ContextLength != e.ContextLength {
				t.Errorf("series %s covers %s with a different context", s.Name, e.Name)
			}
		}
		if covered < 2 {
			t.Errorf("series %s has %d siblings", s.Name, covered)
		}
	}
	if series == 0 {
		t.Error("没有任何系列项")
	}
}

func TestGivenANewSiblingWhenPricedThenOnlyAnAgreedSeriesAnswers(t *testing.T) {
	for model, want := range map[string][5]float64{
		"claude-opus-5-7": {4, 20, .2, 5, 8}, "claude-sonnet-5-7": {2, 10, .1, 2.5, 4},
		"gpt-6.4-sol": {2, 10, .1, 2.5, -1}, "gpt-6.4-astra": {8, 40, .4, 10, -1},
	} {
		checkPrice(t, model, "2026-12-22", want)
	}
	c := builtin.BuiltinCatalog()
	for _, model := range []string{
		"claude-opus-4-9", "claude-haiku-5-6", "claude-fable-5-3", "gpt-7-sol", "gpt-6.4-sol-mini",
		"gpt-6.4-luna", "glm-5.5", "glm-5.5-flash", "deepseek-v5-flash", "gemini-4-neon-lite", "grok-4.8",
	} {
		if q := c.Price("", model, "2026-12-22"); q.Source != usagekit.SourceUnpriced {
			t.Errorf("Price(%q) priced by %q", model, q.Entry)
		}
	}
}
