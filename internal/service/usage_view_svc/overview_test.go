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

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo/mock_model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type world struct {
	svc      *usageViewSvc
	stats    *mock_usage_repo.MockStatsRepo
	agents   *mock_agent_repo.MockAgentRepo
	projects *mock_project_repo.MockProjectRepo
	llm      *mock_llm_provider_repo.MockLLMProviderRepo
	prices   *mock_model_price_repo.MockModelPriceRepo
	ledger   []usage_entity.Record
	reads    []int64 // 每次读账本时带的 afterID
}

// newWorld 顶一本内存账:ListForStats 按契约(主键次序、续读、limit)从 w.ledger 里取。
func newWorld(t *testing.T, now time.Time) *world {
	t.Helper()
	ctrl := gomock.NewController(t)
	w := &world{
		svc:      &usageViewSvc{now: func() time.Time { return now }},
		stats:    mock_usage_repo.NewMockStatsRepo(ctrl),
		agents:   mock_agent_repo.NewMockAgentRepo(ctrl),
		projects: mock_project_repo.NewMockProjectRepo(ctrl),
		llm:      mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl),
		prices:   mock_model_price_repo.NewMockModelPriceRepo(ctrl),
	}
	usage_repo.RegisterStats(w.stats)
	agent_repo.RegisterAgent(w.agents)
	project_repo.RegisterProject(w.projects)
	llm_provider_repo.RegisterLLMProvider(w.llm)
	model_price_repo.RegisterModelPrice(w.prices)
	w.agents.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 1, Name: "前端工程师", AvatarColor: "agent-1", AvatarIcon: "code", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "a-front"}},
		{ID: 2, Name: "后端工程师", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "a-back"}},
	}, nil).AnyTimes()
	w.projects.EXPECT().List(gomock.Any()).Return([]*project_entity.Project{
		{ID: 4, Name: "示例商城"}, {ID: 5, Name: "内部工具"},
	}, nil).AnyTimes()
	return w
}

func (w *world) serveLedger() {
	w.stats.EXPECT().ListForStats(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, afterID int64, limit int) ([]usage_entity.Record, error) {
			w.reads = append(w.reads, afterID)
			var out []usage_entity.Record
			for _, r := range w.ledger {
				if r.ID > afterID && len(out) < limit {
					out = append(out, r)
				}
			}
			return out, nil
		}).AnyTimes()
}

func (w *world) book(at time.Time, r usage_entity.Record) {
	r.ID = int64(len(w.ledger) + 1)
	r.Createtime = at.UnixMilli()
	if r.InputTokens == 0 {
		r.InputTokens = 1
	}
	w.ledger = append(w.ledger, r)
}

func (w *world) overview(t *testing.T, r Range) *Overview {
	t.Helper()
	out, err := w.svc.Overview(context.Background(), &OverviewRequest{Range: r})
	require.NoError(t, err)
	return out
}

func sumDays(days []Day) (main, sub Tokens) {
	for _, d := range days {
		main, sub = main.add(d.Main), sub.add(d.Subagent)
	}
	return main, sub
}

func sumRanks(rows []Rank) (total Tokens) {
	for _, r := range rows {
		total = total.add(r.Tokens)
	}
	return total
}

func daysOf(days []Day) []string {
	out := make([]string, 0, len(days))
	for _, d := range days {
		out = append(out, d.Day)
	}
	return out
}

var shanghai = time.FixedZone("UTC+8", 8*3600)

// Given 主线与子代理、几个 Agent / 项目 / 模型混在一起的账, When 看近 30 天, Then 三个排行各自
// 的合计、主线加子代理,都等于所选范围的总数,五格都如此;两档缓存写入合成一格。
func TestOverview_EveryDimensionAddsUpToTheSameTotals(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	models := []string{"claude-opus-5-6", "", "gpt-6.2-sol"}
	agents := []string{"a-front", "a-back", "a-gone", ""}
	projects := []int64{4, 5, 0, 77}
	for i := range 240 {
		w.book(now.Add(-time.Duration(i)*7*time.Hour), usage_entity.Record{
			AgentSyncID: agents[i%4], ProjectID: projects[(i/3)%4], Model: models[(i/2)%3], Subagent: i%5 == 0,
			InputTokens: int64(i + 1), OutputTokens: int64(2 * i), CacheReadTokens: int64(100 * i),
			CacheWrite5mTokens: int64(3 * i), CacheWrite1hTokens: int64(5 * i),
		})
	}

	out := w.overview(t, Range30Days)

	var want Tokens
	for _, r := range w.ledger {
		if time.UnixMilli(r.Createtime).In(shanghai).Format(time.DateOnly) >= "2026-11-23" {
			want = want.add(Tokens{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWrite5mTokens + r.CacheWrite1hTokens})
		}
	}
	require.Positive(t, want.CacheWrite)
	main, sub := sumDays(out.Days)
	assert.Equal(t, want, main.add(sub))
	assert.Positive(t, sub.Input)
	assert.Equal(t, want, sumRanks(out.Agents))
	assert.Equal(t, want, sumRanks(out.Projects))
	assert.Equal(t, want, sumRanks(out.Models))
	assert.False(t, out.Empty)
}

// Given 恰好落在两天交界处的几笔, When 看各个范围, Then 按本机时区的自然日归天,范围含今天在内
// 7 天 / 30 天;热力图不受范围影响,固定一年(53 周);全部从最早有用量的那天起。
func TestOverview_RangesAreWholeLocalDaysAndTheHeatmapIsAlwaysAYear(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 5, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	at := func(s string) time.Time {
		v, err := time.ParseInLocation(time.DateTime, s, shanghai)
		require.NoError(t, err)
		return v
	}
	for _, s := range []string{
		"2025-06-01 12:00:00", // 早于热力图
		"2025-12-16 23:59:59", "2025-12-17 00:00:00",
		"2026-11-22 23:59:59", "2026-11-23 00:00:00",
		"2026-12-15 23:59:59", "2026-12-16 00:00:00",
		"2026-12-21 23:59:59", "2026-12-22 00:00:00",
	} {
		w.book(at(s), usage_entity.Record{AgentSyncID: "a-front", Model: "m"})
	}

	week := w.overview(t, Range7Days)
	assert.Equal(t, "2026-12-22", week.Today)
	assert.Equal(t, "2026-12-16", week.From)
	assert.Equal(t, []string{"2026-12-16", "2026-12-21", "2026-12-22"}, daysOf(week.Days))
	year := []string{"2025-12-17", "2026-11-22", "2026-11-23", "2026-12-15", "2026-12-16", "2026-12-21", "2026-12-22"}
	assert.Equal(t, year, daysOf(week.Heatmap))

	month := w.overview(t, Range30Days)
	assert.Equal(t, "2026-11-23", month.From)
	assert.Equal(t, year[2:], daysOf(month.Days))
	assert.Equal(t, year, daysOf(month.Heatmap))

	all := w.overview(t, RangeAll)
	assert.Equal(t, "2025-06-01", all.From)
	assert.Len(t, all.Days, 9)
	assert.Equal(t, year, daysOf(all.Heatmap))
}

// Given 夏令时切换当天只有 23 小时的时区, When 看近 7 天, Then 起始日仍是第 7 个自然日,一笔不差。
func TestOverview_DaylightSavingDoesNotShiftTheRange(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago") // 2026-09-06 零点不存在,直接到 01:00
	require.NoError(t, err)
	w := newWorld(t, time.Date(2026, 9, 12, 9, 0, 0, 0, loc))
	w.serveLedger()
	w.book(time.Date(2026, 9, 5, 23, 59, 59, 0, loc), usage_entity.Record{Model: "m"})
	w.book(time.Date(2026, 9, 6, 1, 0, 0, 0, loc), usage_entity.Record{Model: "m"})

	out := w.overview(t, Range7Days)

	assert.Equal(t, "2026-09-06", out.From)
	assert.Equal(t, []string{"2026-09-06"}, daysOf(out.Days))
	assert.Equal(t, []string{"2026-09-05", "2026-09-06"}, daysOf(out.Heatmap))
}

// Given 会话派到别的机器上执行、由那台机器向账号上报, When 看本机, Then 同样计入:「本机」是
// 这台桌面端里的会话,不是由这台机器上报的那部分。SQL 不按上报方过滤由仓储测试锁住。
func TestOverview_CountsSessionsExecutedOnAnotherMachine(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	w.book(now, usage_entity.Record{AgentSyncID: "a-front", Model: "m", OutputTokens: 10})
	w.book(now, usage_entity.Record{AgentSyncID: "a-front", Model: "m", OutputTokens: 32, DeviceFingerprint: devicefp.Carrier("sha256:box")})

	out := w.overview(t, Range7Days)

	require.Len(t, out.Agents, 1)
	assert.EqualValues(t, 42, out.Agents[0].Tokens.Output)
}

// Given 没有项目、没有模型名、已删除的 Agent 与项目, When 汇总, Then 各自折成一行,并标明是哪
// 一种;现存的带名字与头像,按总量从高到低。同一个模型的不同写法算一个。
func TestOverview_FoldsMissingAndDeletedDimensions(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	for _, r := range []usage_entity.Record{
		{AgentSyncID: "a-front", ProjectID: 4, Model: "anthropic/claude-opus-5-6-20261001", InputTokens: 100},
		{AgentSyncID: "a-front", ProjectID: 4, Model: "claude-opus-5-6[1m]", InputTokens: 50},
		{AgentSyncID: "a-gone", ProjectID: 77, Model: "gpt-6.2-sol", InputTokens: 7},
		{AgentSyncID: "a-gone-too", ProjectID: 78, Model: "gpt-6.2-sol-pro", InputTokens: 3},
		{AgentSyncID: "a-back", ProjectID: 0, Model: "", InputTokens: 1},
	} {
		w.book(now, r)
	}

	out := w.overview(t, Range7Days)

	assert.Equal(t, []Rank{
		{Key: "a-front", Name: "前端工程师", AvatarColor: "agent-1", AvatarIcon: "code", Tokens: Tokens{Input: 150}},
		{Key: "deleted", Kind: KindDeleted, Tokens: Tokens{Input: 10}},
		{Key: "a-back", Name: "后端工程师", Tokens: Tokens{Input: 1}},
	}, out.Agents)
	assert.Equal(t, []Rank{
		{Key: "4", Name: "示例商城", Tokens: Tokens{Input: 150}},
		{Key: "deleted", Kind: KindDeleted, Tokens: Tokens{Input: 10}},
		{Key: "none", Kind: KindNone, Tokens: Tokens{Input: 1}},
	}, out.Projects)
	assert.Equal(t, []Rank{
		{Key: "claude-opus-5-6", Name: "claude-opus-5-6", Tokens: Tokens{Input: 150}},
		{Key: "gpt-6.2-sol", Name: "gpt-6.2-sol", Tokens: Tokens{Input: 7}},
		{Key: "gpt-6.2-sol-pro", Name: "gpt-6.2-sol-pro", Tokens: Tokens{Input: 3}},
		{Key: "none", Kind: KindNone, Tokens: Tokens{Input: 1}},
	}, out.Models)
}

// Given 从没记过用量 / 只有更早的用量, When 看近 7 天, Then 前者报「没有任何记录」,后者不报,
// 只是范围内各处为空。
func TestOverview_TellsNoRecordsFromNoneInRange(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	out := w.overview(t, RangeAll)
	assert.True(t, out.Empty)
	assert.Equal(t, "2026-12-22", out.From)
	assert.NotNil(t, out.Days, "空列表要序列化成 [],不是 null")
	assert.NotNil(t, out.Agents)

	w.book(now.AddDate(0, 0, -20), usage_entity.Record{Model: "m"})
	out = w.overview(t, Range7Days)
	assert.False(t, out.Empty)
	assert.Empty(t, out.Days)
	assert.Empty(t, out.Models)
	assert.Equal(t, []string{"2026-12-02"}, daysOf(out.Heatmap))
}

// Given 别的机器时钟偏快,照抄来的一笔落在明天, When 汇总, Then 到那天才算进来:热力图不画今天
// 之后的格子,数字、趋势和排行也不能比它多。
func TestOverview_LeavesOutUsageDatedAfterToday(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 50, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	w.book(now, usage_entity.Record{Model: "m", InputTokens: 5})
	w.book(now.Add(time.Hour), usage_entity.Record{Model: "m", InputTokens: 9})

	out := w.overview(t, RangeAll)
	assert.EqualValues(t, 5, sumRanks(out.Models).Input)
	assert.Equal(t, []string{"2026-12-22"}, daysOf(out.Days))

	w.svc.now = func() time.Time { return now.Add(time.Hour) }
	assert.EqualValues(t, 14, sumRanks(w.overview(t, RangeAll).Models).Input)
}

// Given 已经汇总过一次, When 又记下几笔再看, Then 只读新增的,结果与从头算一样 —— 账本有几十万
// 笔,每次自动更新都从头读会让页面跟不上。
func TestOverview_ReadsOnlyWhatWasBookedSince(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.svc.pageSize = 2
	w.serveLedger()
	for range 5 {
		w.book(now, usage_entity.Record{AgentSyncID: "a-front", ProjectID: 4, Model: "m", InputTokens: 10})
	}
	assert.EqualValues(t, 50, sumRanks(w.overview(t, RangeAll).Agents).Input)
	assert.Equal(t, []int64{0, 2, 4}, w.reads)

	w.reads = nil
	// 补抄来的旧日子的一笔,主键仍然更大。
	w.book(now.AddDate(0, 0, -3), usage_entity.Record{AgentSyncID: "a-front", ProjectID: 4, Model: "m", InputTokens: 1})
	out := w.overview(t, RangeAll)
	assert.EqualValues(t, 51, sumRanks(out.Agents).Input)
	assert.Equal(t, []string{"2026-12-19", "2026-12-22"}, daysOf(out.Days))
	assert.Equal(t, []int64{5}, w.reads)
}

// Given 汇总过之后合并了两个项目, When 重新读账, Then 被并入项目的用量算在保留的项目上。
func TestReload_PicksUpProjectsReassignedByAMerge(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.serveLedger()
	w.book(now, usage_entity.Record{ProjectID: 4, Model: "m", InputTokens: 10})
	w.book(now, usage_entity.Record{ProjectID: 6, Model: "m", InputTokens: 5})
	require.Len(t, w.overview(t, RangeAll).Projects, 2)

	w.ledger[1].ProjectID = 4
	w.svc.Reload()

	assert.Equal(t, []Rank{{Key: "4", Name: "示例商城", Tokens: Tokens{Input: 15}}}, w.overview(t, RangeAll).Projects)
}

// Given 读账本失败, When 汇总, Then 报错;恢复之后重试得到完整的数字,失败那次读到的一半既不
// 丢也不重复。
func TestOverview_RecoversAfterAFailedRead(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, shanghai)
	w := newWorld(t, now)
	w.svc.pageSize = 2
	for range 3 {
		w.book(now, usage_entity.Record{Model: "m", InputTokens: 10})
	}
	gomock.InOrder(
		w.stats.EXPECT().ListForStats(gomock.Any(), int64(0), 2).Return(w.ledger[:2], nil),
		w.stats.EXPECT().ListForStats(gomock.Any(), int64(2), 2).Return(nil, errors.New("database is locked")),
		w.stats.EXPECT().ListForStats(gomock.Any(), int64(2), 2).Return(w.ledger[2:], nil),
	)

	_, err := w.svc.Overview(context.Background(), &OverviewRequest{Range: RangeAll})
	require.ErrorContains(t, err, "database is locked")
	assert.EqualValues(t, 30, sumRanks(w.overview(t, RangeAll).Models).Input)
}

// Given 认不出的范围, When 汇总, Then 报参数错误,不当成某个默认范围。
func TestOverview_RejectsAnUnknownRange(t *testing.T) {
	w := newWorld(t, time.Now())
	for _, req := range []*OverviewRequest{nil, {}, {Range: "90d"}} {
		_, err := w.svc.Overview(context.Background(), req)
		var coded *httputils.Error
		require.ErrorAs(t, err, &coded)
		assert.EqualValues(t, code.InvalidParameter, coded.Code)
	}
}
