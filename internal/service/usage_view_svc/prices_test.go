package usage_view_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// priceWorld:relay 用过 opus / haiku(其中 opus 有几种写法),另外启用了 sonnet、停用了 old。
func priceWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(map[int64][]string{1: {"claude-sonnet-5-6", "claude-opus-5-6-20261001", "-claude-old"}})
	w.official(
		officialModel("claude-opus-5-6", from("2026-01-01", 5, 25), from("2027-01-01", 9, 9)),
		officialModel("claude-sonnet*", from("2026-01-01", 2, 10)),
	)
	for _, r := range []usage_entity.Record{
		{ProviderKey: "relay", Model: "claude-opus-5-6[1m]"},
		{ProviderKey: "relay", Model: "anthropic/claude-opus-5-6"},
		{ProviderKey: "relay", Model: "claude-haiku-5-5"},
		{ProviderKey: "relay", Model: ""},
		{ProviderKey: "gone", Model: "glm-5.4"},
		{Model: "claude-opus-5-6"},
	} {
		w.book(billNow.AddDate(0, -2, 0), r)
	}
	return w
}

func (w *world) priceGroups(t *testing.T) []PriceGroup {
	t.Helper()
	out, err := w.svc.Prices(context.Background())
	require.NoError(t, err)
	return out.Groups
}

func namesOf(rows []PriceRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

// Given 用过的、启用的、停用的模型, When 列单价, Then 用过的与启用的合并去重、停用且没用过的不列;
// 供应商按现有次序,已删除的在后,未绑定的单独一组排最后;没有模型名的用量没法定价,不列。
func TestPrices_ListsUsedAndEnabledModelsOnce(t *testing.T) {
	w := priceWorld(t)
	w.custom()

	groups := w.priceGroups(t)

	require.Len(t, groups, 3)
	assert.Equal(t, Provider{Key: "relay", Name: "示例中转"}, groups[0].Provider)
	assert.Equal(t, []string{"claude-haiku-5-5", "claude-opus-5-6", "claude-sonnet-5-6"}, namesOf(groups[0].Rows))
	assert.Equal(t, Provider{Key: "gone", Kind: KindDeleted}, groups[1].Provider)
	assert.Equal(t, Provider{Kind: KindNone}, groups[2].Provider)

	assert.Equal(t, PriceRow{Name: "claude-haiku-5-5", Source: usagekit.SourceUnpriced}, groups[0].Rows[0])
	assert.Equal(t, PriceRow{
		Name: "claude-opus-5-6", Source: usagekit.SourceOfficial, // 明年才生效的那条不显示
		Price: &usagekit.Price{Input: usd(5), Output: usd(25)},
	}, groups[0].Rows[1])
	assert.Equal(t, PriceRow{
		Name: "claude-sonnet-5-6", Source: usagekit.SourceOfficial, PricedBy: "claude-sonnet*",
		Price: &usagekit.Price{Input: usd(2), Output: usd(10)},
	}, groups[0].Rows[2])
}

// Given 自定义的系列与单个模型的价格, When 列单价, Then 系列排在组内最前并注明用在几个模型上;
// 单个模型的可以清除,清除后落到哪一种说得出来。没用过的模型填过单价也列,否则没有地方能清。
func TestPrices_CustomSeriesComeFirstWithWhatTheyCover(t *testing.T) {
	w := priceWorld(t)
	w.custom(
		custom("relay", "claude-*", 1, 2), custom("relay", "claude-haiku*", 3, 4),
		custom("relay", "claude-opus-5-6", 6, 7), custom("relay", "unused-model", 8, 9),
		custom("", "claude-opus-5-6", 6, 7),
	)

	groups := w.priceGroups(t)

	rows := groups[0].Rows
	assert.Equal(t, []string{"claude-*", "claude-haiku*", "claude-haiku-5-5", "claude-opus-5-6", "claude-sonnet-5-6", "unused-model"}, namesOf(rows))
	assert.Equal(t, PriceRow{
		Name: "claude-*", Series: true, Covers: 1, Source: usagekit.SourceCustom, Clearable: true,
		Price: &usagekit.Price{Input: usd(1), Output: usd(2)},
	}, rows[0], "opus 单独定过价,haiku 有更具体的系列")
	assert.Equal(t, 1, rows[1].Covers)
	assert.Equal(t, PriceRow{
		Name: "claude-haiku-5-5", Source: usagekit.SourceCustom, PricedBy: "claude-haiku*",
		Price: &usagekit.Price{Input: usd(3), Output: usd(4)},
	}, rows[2])
	assert.True(t, rows[3].Clearable)
	assert.Equal(t, usagekit.SourceCustom, rows[3].AfterClear, "清掉后还落在 claude-* 里")
	assert.Equal(t, usagekit.SourceUnpriced, rows[5].AfterClear)

	unbound := groups[2].Rows
	require.Len(t, unbound, 1)
	assert.Equal(t, usagekit.SourceOfficial, unbound[0].AfterClear)
}

func (w *world) preview(t *testing.T, provider, pattern string) SeriesPreview {
	t.Helper()
	out, err := w.svc.PreviewSeries(context.Background(), &SeriesPreviewRequest{ProviderKey: provider, Pattern: pattern})
	require.NoError(t, err)
	return *out
}

// Given 还没保存的一个系列写法, When 预览, Then 列出本组真的会用上它的模型,并说明哪些符合写法却
// 不受影响;与保存之后列表里的归属一致。
func TestPreviewSeries_TellsWhoWouldUseThePrice(t *testing.T) {
	w := priceWorld(t)
	w.custom(custom("relay", "claude-haiku*", 3, 4), custom("relay", "claude-opus-5-6", 6, 7), custom("", "claude*", 1, 1))

	assert.Equal(t, SeriesPreview{
		Applies: []string{"claude-sonnet-5-6"}, OwnPriced: []string{"claude-opus-5-6"}, OtherSeries: []string{"claude-haiku-5-5"},
	}, w.preview(t, "relay", " Claude-* "))
	assert.Equal(t, SeriesPreview{Applies: []string{}, OwnPriced: []string{}, OtherSeries: []string{}}, w.preview(t, "relay", "gpt*"))
	// 系列只在这个供应商内有效。
	assert.Equal(t, []string{"glm-5.4"}, w.preview(t, "gone", "glm*").Applies)
}

// Given 不合法或与本组已有的相同, When 预览, Then 给出原因,不列模型。
func TestPreviewSeries_NamesWhatIsWrong(t *testing.T) {
	w := priceWorld(t)
	w.custom(custom("relay", "claude-haiku*", 3, 4))
	for pattern, want := range map[string]usagekit.Reason{
		"":                         usagekit.ReasonNoWildcard,
		"claude":                   usagekit.ReasonNoWildcard,
		"*":                        usagekit.ReasonTooBroad,
		"claude*[1m]":              usagekit.ReasonNeverMatches,
		"anthropic/CLAUDE-HAIKU* ": model_price_svc.ReasonDuplicate,
	} {
		got := w.preview(t, "relay", pattern)
		assert.Equal(t, want, got.Problem, pattern)
		assert.Empty(t, got.Applies)
	}
	assert.Empty(t, w.preview(t, "gone", "claude-haiku*").Problem, "别家的同一写法不算重复")
}

// Given 从整个账号的账单点「未定价」过来的模型在这台机器上没用过, When 预览系列, Then 正在编辑的
// 这一个也算进本组:保存之后它就按这个价。
func TestPreviewSeries_CountsTheModelBeingEditedEvenIfUnknownHere(t *testing.T) {
	w := priceWorld(t)
	w.custom()
	ask := func(model string) []string {
		out, err := w.svc.PreviewSeries(context.Background(), &SeriesPreviewRequest{ProviderKey: "elsewhere", Pattern: "example-*", Model: model})
		require.NoError(t, err)
		return out.Applies
	}
	assert.Empty(t, ask(""))
	assert.Equal(t, []string{"example-preview"}, ask("example-preview"))
	assert.Empty(t, ask("other-model"))
}
