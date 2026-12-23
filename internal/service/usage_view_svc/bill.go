package usage_view_svc

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

const monthLayout = "2006-01"

func (s *usageViewSvc) Bill(ctx context.Context, req *BillRequest) (*Bill, error) {
	now := s.now()
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	month := cmp.Or(req.Month, now.Format(monthLayout))
	first, err := time.Parse(monthLayout, month)
	if err != nil || month > now.Format(monthLayout) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	out, err := s.bill(ctx, now, first)
	if err != nil {
		logger.Ctx(ctx).Error("usage_view_svc.Bill: compute bill failed", zap.String("month", month), zap.Error(err))
	}
	return out, err
}

func (s *usageViewSvc) bill(ctx context.Context, now, first time.Time) (*Bill, error) {
	catalog, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	live, err := liveProviders(ctx)
	if err != nil {
		return nil, err
	}
	agentOf, err := agentRanks(ctx)
	if err != nil {
		return nil, err
	}
	projectOf, err := projectRanks(ctx)
	if err != nil {
		return nil, err
	}
	prices := newPricer(catalog)
	modelOf := modelRanks()

	today := now.Format(time.DateOnly)
	from := first.Format(time.DateOnly)
	to := min(first.AddDate(0, 1, -1).Format(time.DateOnly), today)
	firstDay := today
	var paid, unbound usagekit.Amount
	days, groups := billDays{}, billGroups{}
	agents, projects := costTable{}, costTable{}
	err = s.each(ctx, now, func(b usagekit.Bucket) {
		firstDay = min(firstDay, b.Day)
		if b.Day < from || b.Day > to {
			return
		}
		quote := prices.quote(b.ProviderKey, b.ModelKey, b.Day)
		cost := usagekit.Bill(quote, b.Tokens)
		if b.ProviderKey == "" {
			unbound = unbound.Add(cost)
		} else {
			paid = paid.Add(cost)
		}
		days.add(b, cost)
		groups.add(b, modelOf(b.ModelKey).Name, quote, cost)
		agents.add(agentOf(b.AgentSyncID), cost)
		projects.add(projectOf(b.ProjectSyncID), cost)
	})
	if err != nil {
		return nil, err
	}
	return &Bill{
		Month: first.Format(monthLayout), ThisMonth: now.Format(monthLayout), FirstMonth: firstDay[:len(monthLayout)],
		From: from, To: to,
		Total: moneyOf(paid.Add(unbound)), Providers: moneyOf(paid), Unbound: moneyOf(unbound),
		Days: days.sorted(), Groups: groups.sorted(live), Agents: agents.sorted(), Projects: projects.sorted(),
	}, nil
}

type dayCost struct{ paid, unbound usagekit.Amount }

// billDays 按天合并费用。
type billDays map[string]dayCost

func (t billDays) add(b usagekit.Bucket, cost usagekit.Amount) {
	d := t[b.Day]
	if b.ProviderKey == "" {
		d.unbound = d.unbound.Add(cost)
	} else {
		d.paid = d.paid.Add(cost)
	}
	t[b.Day] = d
}

func (t billDays) sorted() []BillDay {
	out := make([]BillDay, 0, len(t))
	for day, d := range t {
		out = append(out, BillDay{Day: day, Providers: moneyOf(d.paid), Unbound: moneyOf(d.unbound)})
	}
	slices.SortFunc(out, func(a, b BillDay) int { return cmp.Compare(a.Day, b.Day) })
	return out
}

type billRow struct {
	model  string
	tokens Tokens
	cost   usagekit.Amount
	quote  usagekit.Quote
	// quotedOn 是 quote 取自哪一天。
	quotedOn string
}

// billGroups 按「供应商 × 模型」合并,第一层的键是 provider_key。
type billGroups map[string]map[string]*billRow

func (t billGroups) add(b usagekit.Bucket, model string, quote usagekit.Quote, cost usagekit.Amount) {
	rows := t[b.ProviderKey]
	if rows == nil {
		rows = map[string]*billRow{}
		t[b.ProviderKey] = rows
	}
	row := rows[model]
	if row == nil {
		row = &billRow{model: model}
		rows[model] = row
	}
	row.tokens = row.tokens.add(tokensOf(b.Tokens))
	row.cost = row.cost.Add(cost)
	if b.Day >= row.quotedOn {
		row.quote, row.quotedOn = quote, b.Day
	}
}

// sorted 按小计从高到低,未绑定供应商的排最后;组内按费用,费用相同的按用量。
func (t billGroups) sorted(live providers) []BillGroup {
	type group struct {
		provider Provider
		cost     usagekit.Amount
		rows     []*billRow
	}
	groups := make([]group, 0, len(t))
	for key, rows := range t {
		g := group{provider: live.of(key)}
		for _, r := range rows {
			g.cost = g.cost.Add(r.cost)
			g.rows = append(g.rows, r)
		}
		slices.SortFunc(g.rows, func(a, b *billRow) int {
			return cmp.Or(b.cost.Cmp(a.cost), cmp.Compare(b.tokens.total(), a.tokens.total()), cmp.Compare(a.model, b.model))
		})
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(compareUnbound(a.provider, b.provider), b.cost.Cmp(a.cost),
			cmp.Compare(a.provider.Name, b.provider.Name), cmp.Compare(a.provider.Key, b.provider.Key))
	})
	out := make([]BillGroup, 0, len(groups))
	for _, g := range groups {
		rows := make([]BillRow, 0, len(g.rows))
		for _, r := range g.rows {
			rows = append(rows, BillRow{
				Model: r.model, Tokens: r.tokens, Cost: moneyOf(r.cost), Source: r.quote.Source, Series: seriesOf(r.quote),
			})
		}
		out = append(out, BillGroup{Provider: g.provider, Cost: moneyOf(g.cost), Rows: rows})
	}
	return out
}

type rankCost struct {
	rank Rank
	cost usagekit.Amount
}

// costTable 按排行里的行合并费用。
type costTable map[rankKey]rankCost

func (t costTable) add(into Rank, cost usagekit.Amount) {
	key := rankKey{into.Kind, into.Key}
	t[key] = rankCost{rank: into, cost: t[key].cost.Add(cost)}
}

func (t costTable) sorted() []CostRank {
	rows := make([]rankCost, 0, len(t))
	for _, r := range t {
		rows = append(rows, r)
	}
	slices.SortFunc(rows, func(a, b rankCost) int {
		return cmp.Or(b.cost.Cmp(a.cost), cmp.Compare(a.rank.Name, b.rank.Name), cmp.Compare(a.rank.Key, b.rank.Key))
	})
	out := make([]CostRank, 0, len(rows))
	for _, r := range rows {
		out = append(out, costRankOf(r.rank, moneyOf(r.cost)))
	}
	return out
}

func costRankOf(r Rank, cost Money) CostRank {
	return CostRank{
		Key: r.Key, Kind: r.Kind, Name: r.Name,
		AvatarColor: r.AvatarColor, AvatarIcon: r.AvatarIcon, AvatarDataURL: r.AvatarDataURL,
		Device: r.Device, Cost: cost,
	}
}
