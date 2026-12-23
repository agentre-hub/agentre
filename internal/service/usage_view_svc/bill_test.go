package usage_view_svc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/usagekittest"
)

func usd(v float64) usagekit.Rate { return usagekit.Rate(v * 1_000_000) }

// officialModel 造一项官方资料。
func officialModel(name string, prices ...usagekit.DatedPrice) usagekit.ModelEntry {
	return usagekit.ModelEntry{Name: name, Prices: prices}
}

// from 造一条只写输入与输出的官方价,缓存按输入价。
func from(day string, input, output float64) usagekit.DatedPrice {
	return usagekit.DatedPrice{EffectiveFrom: day, Price: usagekit.Price{Input: usd(input), Output: usd(output)}}
}

func custom(provider, name string, input, output float64) *model_price_entity.ModelPrice {
	return &model_price_entity.ModelPrice{
		ProviderKey: provider, Name: name, NameKey: usagekit.Normalize(name),
		InputRate: usd(input), OutputRate: usd(output), Status: 1,
	}
}

func (w *world) official(models ...usagekit.ModelEntry) {
	w.svc.official = func() usagekit.Catalog { return usagekit.Catalog{Models: models} }
}

func (w *world) custom(rows ...*model_price_entity.ModelPrice) *gomock.Call {
	return w.prices.EXPECT().List(gomock.Any()).Return(rows, nil).AnyTimes()
}

// provider 登记两家现存的供应商,以及各自的模型(名字前带 - 的是停用的)。
func (w *world) provider(models map[int64][]string) {
	w.llm.EXPECT().ListNames(gomock.Any()).Return([]llm_provider_repo.ProviderName{
		{ID: 1, ProviderKey: "relay", Name: "示例中转"}, {ID: 2, ProviderKey: "ds", Name: "DeepSeek"},
	}, nil).AnyTimes()
	w.llm.EXPECT().ListModels(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) ([]*llm_provider_model_entity.LLMProviderModel, error) {
			out := make([]*llm_provider_model_entity.LLMProviderModel, 0, len(models[id]))
			for _, name := range models[id] {
				m := &llm_provider_model_entity.LLMProviderModel{ModelID: name, Enabled: llm_provider_model_entity.EnabledOn}
				if name[0] == '-' {
					m.ModelID, m.Enabled = name[1:], llm_provider_model_entity.EnabledOff
				}
				out = append(out, m)
			}
			return out, nil
		}).AnyTimes()
}

func (w *world) bill(t *testing.T, month string) *Bill {
	t.Helper()
	out, err := w.svc.Bill(context.Background(), &BillRequest{Month: month})
	require.NoError(t, err)
	return out
}

// million 是一百万 token:金额就等于单价,用例好读。
const million = 1_000_000

var billNow = time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)

// Given 两家供应商、一家已删除的与未绑定的用量, When 看本月账单, Then 合计 = 供应商费用 + 未绑定,
// 每日、明细小计与两个排行各自都加到同一个数;未定价的列出来但不计入任何金额。
func TestBill_EveryBreakdownAddsUpToTheTotals(t *testing.T) {
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(nil)
	w.official(officialModel("claude-opus*", from("2026-01-01", 5, 25)), officialModel("deepseek-v4", from("2026-01-01", 0.3, 1.2)))
	w.custom(custom("relay", "claude-opus-5-6", 3, 15), custom("ds", "ds-*", 2, 4))
	at := func(day int) time.Time { return time.Date(2026, 12, day, 10, 0, 0, 0, shanghai) }
	w.book(at(1), usage_entity.Record{ProviderKey: "relay", Model: "anthropic/Claude-Opus-5-6-20261001", AgentSyncID: "a-front", ProjectID: 4, InputTokens: million, OutputTokens: million})
	w.book(at(1), usage_entity.Record{ProviderKey: "relay", Model: "claude-opus-5-6[1m]", AgentSyncID: "a-front", ProjectID: 4, InputTokens: million, Subagent: true})
	w.book(at(3), usage_entity.Record{ProviderKey: "ds", Model: "deepseek-v4", AgentSyncID: "a-back", InputTokens: million})
	w.book(at(3), usage_entity.Record{ProviderKey: "ds", Model: "ds-lite", AgentSyncID: "a-back", InputTokens: million})
	w.book(at(3), usage_entity.Record{ProviderKey: "ds", Model: "example-preview", AgentSyncID: "a-back", InputTokens: 9 * million})
	w.book(at(3), usage_entity.Record{ProviderKey: "gone", Model: "claude-opus-5-6", AgentSyncID: "a-gone", ProjectID: 5, InputTokens: million})
	w.book(at(4), usage_entity.Record{Model: "claude-opus-5-6", AgentSyncID: "a-front", ProjectID: 4, InputTokens: million, CacheWrite5mTokens: million, CacheWrite1hTokens: million})
	w.book(at(4), usage_entity.Record{Model: "", AgentSyncID: "a-front", InputTokens: million})
	// 上个月与明天的不算在本月。
	w.book(time.Date(2026, 11, 30, 23, 59, 59, 0, shanghai), usage_entity.Record{Model: "claude-opus-5-6", InputTokens: million})
	w.book(billNow.AddDate(0, 0, 1), usage_entity.Record{Model: "claude-opus-5-6", InputTokens: million})

	out := w.bill(t, "")

	assert.Equal(t, []string{"2026-12", "2026-12", "2026-11", "2026-12-01", "2026-12-22"},
		[]string{out.Month, out.ThisMonth, out.FirstMonth, out.From, out.To})
	assert.Equal(t, "43.3", out.Total.USD)
	assert.Equal(t, "28.3", out.Providers.USD)
	assert.Equal(t, "15", out.Unbound.USD)
	assert.Equal(t, []BillDay{
		{Day: "2026-12-01", Providers: Money{USD: "21", Cents: 2100}, Unbound: Money{USD: "0"}},
		{Day: "2026-12-03", Providers: Money{USD: "7.3", Cents: 730}, Unbound: Money{USD: "0"}},
		{Day: "2026-12-04", Providers: Money{USD: "0"}, Unbound: Money{USD: "15", Cents: 1500}},
	}, out.Days)

	assert.Equal(t, []BillGroup{
		{Provider: Provider{Key: "relay", Name: "示例中转"}, Cost: Money{USD: "21", Cents: 2100}, Rows: []BillRow{
			{Model: "claude-opus-5-6", Tokens: Tokens{Input: 2 * million, Output: million}, Cost: Money{USD: "21", Cents: 2100}, Source: usagekit.SourceCustom},
		}},
		{Provider: Provider{Key: "gone", Kind: KindDeleted}, Cost: Money{USD: "5", Cents: 500}, Rows: []BillRow{
			{Model: "claude-opus-5-6", Tokens: Tokens{Input: million}, Cost: Money{USD: "5", Cents: 500}, Source: usagekit.SourceOfficial, Series: "claude-opus*"},
		}},
		{Provider: Provider{Key: "ds", Name: "DeepSeek"}, Cost: Money{USD: "2.3", Cents: 230}, Rows: []BillRow{
			{Model: "ds-lite", Tokens: Tokens{Input: million}, Cost: Money{USD: "2", Cents: 200}, Source: usagekit.SourceCustom, Series: "ds-*"},
			{Model: "deepseek-v4", Tokens: Tokens{Input: million}, Cost: Money{USD: "0.3", Cents: 30}, Source: usagekit.SourceOfficial},
			{Model: "example-preview", Tokens: Tokens{Input: 9 * million}, Cost: Money{USD: "0"}, Source: usagekit.SourceUnpriced},
		}},
		{Provider: Provider{Kind: KindNone}, Cost: Money{USD: "15", Cents: 1500}, Rows: []BillRow{
			{Model: "claude-opus-5-6", Tokens: Tokens{Input: million, CacheWrite: 2 * million}, Cost: Money{USD: "15", Cents: 1500}, Source: usagekit.SourceOfficial, Series: "claude-opus*"},
			{Model: "", Tokens: Tokens{Input: million}, Cost: Money{USD: "0"}, Source: usagekit.SourceUnpriced},
		}},
	}, out.Groups)
	assert.Equal(t, []CostRank{
		{Key: "a-front", Name: "前端工程师", AvatarColor: "agent-1", AvatarIcon: "code", Cost: Money{USD: "36", Cents: 3600}},
		{Key: "deleted", Kind: KindDeleted, Cost: Money{USD: "5", Cents: 500}},
		{Key: "a-back", Name: "后端工程师", Cost: Money{USD: "2.3", Cents: 230}},
	}, out.Agents)
	assert.Equal(t, []CostRank{
		{Key: "4", Name: "示例商城", Cost: Money{USD: "36", Cents: 3600}},
		{Key: "5", Name: "内部工具", Cost: Money{USD: "5", Cents: 500}},
		{Key: "none", Kind: KindNone, Cost: Money{USD: "2.3", Cents: 230}},
	}, out.Projects)
}

// Given 月中官方调价、并从系列价改成单独定价, When 看账单, Then 每天按当天生效的价格算,这一行
// 标的是最近一天的来源。取价按天,不是按月取一次。
func TestBill_PricesEachDayWithWhatWasInEffect(t *testing.T) {
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(nil)
	w.custom()
	w.official(
		officialModel("glm*", from("2026-01-01", 1, 1), from("2026-12-10", 2, 2)),
		officialModel("glm-5.4", from("2026-12-20", 4, 4)),
	)
	for _, day := range []int{1, 9, 10, 19, 20, 21} {
		w.book(time.Date(2026, 12, day, 0, 0, 0, 0, shanghai), usage_entity.Record{ProviderKey: "relay", Model: "glm-5.4", InputTokens: million})
	}

	out := w.bill(t, "2026-12")

	assert.Equal(t, "14", out.Total.USD) // 1+1 + 2+2 + 4+4
	require.Len(t, out.Groups, 1)
	assert.Equal(t, []BillRow{{Model: "glm-5.4", Tokens: Tokens{Input: 6 * million}, Cost: Money{USD: "14", Cents: 1400}, Source: usagekit.SourceOfficial}}, out.Groups[0].Rows)
}

// Given 桌面端与 server 共用的那组样例, When 逐笔从账单里看, Then 来源、系列与精确金额都和样例一致。
func TestBill_AgreesWithTheSharedExamples(t *testing.T) {
	examples, err := usagekittest.Load()
	require.NoError(t, err)
	require.NotEmpty(t, examples.Bills)
	for _, c := range examples.Bills {
		t.Run(c.Name, func(t *testing.T) {
			day, err := time.ParseInLocation(time.DateOnly, c.Day, shanghai)
			require.NoError(t, err)
			w := newWorld(t, day.Add(12*time.Hour))
			w.provider(nil)
			w.official(examples.Catalog.Models...)
			rows := make([]*model_price_entity.ModelPrice, 0, len(examples.Catalog.Custom))
			for _, p := range examples.Catalog.Custom {
				rows = append(rows, &model_price_entity.ModelPrice{
					ProviderKey: p.ProviderKey, Name: p.Name, InputRate: p.Price.Input, OutputRate: p.Price.Output,
					CacheReadRate: p.Price.CacheRead, CacheWrite5mRate: p.Price.CacheWrite5m, CacheWrite1hRate: p.Price.CacheWrite1h,
				})
			}
			w.custom(rows...)
			w.ledger = []usage_entity.Record{{
				ID: 1, Createtime: day.UnixMilli(), ProviderKey: c.ProviderKey, Model: c.Model, InputTokens: c.Tokens.Input, OutputTokens: c.Tokens.Output,
				CacheReadTokens: c.Tokens.CacheRead, CacheWrite5mTokens: c.Tokens.CacheWrite5m, CacheWrite1hTokens: c.Tokens.CacheWrite1h,
			}}
			w.serveLedger()

			out := w.bill(t, "")

			require.Len(t, out.Groups, 1)
			row := out.Groups[0].Rows[0]
			assert.Equal(t, c.Amount, out.Total.USD)
			assert.Equal(t, c.Amount, row.Cost.USD)
			assert.Equal(t, c.Source, row.Source)
			if c.Series {
				assert.Equal(t, c.Entry, row.Series)
			} else {
				assert.Empty(t, row.Series)
			}
		})
	}
}

// 不足 1 分的几笔先按精确值相加再舍入,不逐笔舍掉;单独看时标明不足 1 分。
func TestBill_RoundsOnlyWhatIsShown(t *testing.T) {
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(nil)
	w.custom()
	w.official(officialModel("mini*", from("2026-01-01", 1, 1)))
	for _, model := range []string{"mini-1", "mini-2", "mini-3"} {
		w.book(billNow, usage_entity.Record{Model: model, InputTokens: 4000})
	}
	out := w.bill(t, "")
	assert.Equal(t, Money{USD: "0.012", Cents: 1}, out.Total)
	assert.Equal(t, Money{USD: "0.004", UnderOneCent: true}, out.Groups[0].Rows[0].Cost)
}

// Given 过去的整月、没有用量的月与从没有过用量, When 看账单, Then 日期铺满整月,各处是空列表而
// 不是 null;最早能翻到第一笔用量的那个月,还没有用量时就是本月。
func TestBill_PastAndEmptyMonths(t *testing.T) {
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(nil)
	w.custom()
	w.official()
	none := w.bill(t, "")
	assert.Equal(t, "2026-12", none.FirstMonth)
	assert.Equal(t, Money{USD: "0"}, none.Total)
	assert.NotNil(t, none.Days)
	assert.NotNil(t, none.Groups)
	assert.NotNil(t, none.Agents)
	assert.NotNil(t, none.Projects)

	w.book(time.Date(2026, 9, 5, 0, 0, 0, 0, shanghai), usage_entity.Record{Model: "m"})
	past := w.bill(t, "2026-11")
	assert.Equal(t, []string{"2026-11", "2026-12", "2026-09", "2026-11-01", "2026-11-30"},
		[]string{past.Month, past.ThisMonth, past.FirstMonth, past.From, past.To})
	assert.Empty(t, past.Groups)
}

func TestBill_RejectsAMonthItCannotShow(t *testing.T) {
	w := newWorld(t, billNow)
	for _, req := range []*BillRequest{nil, {Month: "2027-01"}, {Month: "2026-13"}, {Month: "2026-12-01"}, {Month: "12"}} {
		_, err := w.svc.Bill(context.Background(), req)
		var coded *httputils.Error
		require.ErrorAs(t, err, &coded)
		assert.EqualValues(t, code.InvalidParameter, coded.Code)
	}
}

// 读不出单价时报错,不能当成没有自定义单价把金额算错。
func TestBill_FailsWhenPricesCannotBeRead(t *testing.T) {
	w := newWorld(t, billNow)
	w.serveLedger()
	w.provider(nil)
	w.official()
	w.prices.EXPECT().List(gomock.Any()).Return(nil, errors.New("database is locked"))
	_, err := w.svc.Bill(context.Background(), &BillRequest{})
	require.ErrorContains(t, err, "database is locked")
}
