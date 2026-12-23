package usage_view_svc

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// heatmapDays 是热力图最多画的 53 周。
const heatmapDays = 53 * 7

// UsageViewSvc 是「用量」页的查询服务。
type UsageViewSvc interface {
	// Overview 汇总这台桌面端里全部会话的 token 用量,含派到 agentred 上执行的,按本机时区分日。
	Overview(ctx context.Context, req *OverviewRequest) (*Overview, error)
	// Bill 算某个自然月的账单,范围与 Overview 相同。
	Bill(ctx context.Context, req *BillRequest) (*Bill, error)
	// AccountOverview 读整个账号的 token 用量,由 server 算好,按 server 的时区分日。读不到时
	// 交回错误。
	AccountOverview(ctx context.Context, req *OverviewRequest) (*AccountOverview, error)
	// AccountBill 读整个账号某个自然月的账单;月份为空是 server 的本月。
	AccountBill(ctx context.Context, req *BillRequest) (*AccountBill, error)
	// Prices 列出各家供应商用过的与已启用的模型,以及它们今天的单价。
	Prices(ctx context.Context) (*PriceList, error)
	// PreviewSeries 说明一个还没保存的系列写法会管到本组哪些模型,或者为什么不能用。
	PreviewSeries(ctx context.Context, req *SeriesPreviewRequest) (*SeriesPreview, error)
	// Reload 丢掉已汇总的结果,下次从头读账本。改动旧账(合并项目)提交之后调用。
	Reload()
}

type usageViewSvc struct {
	now func() time.Time
	// official 取官方价那一份资料。
	official func() usagekit.Catalog
	pageSize int // 0 = ledgerPageSize
	buckets  buckets
}

// New 构造默认实现。
func New() UsageViewSvc { return &usageViewSvc{now: time.Now, official: OfficialCatalog} }

var defaultSvc = New()

// Default 取默认服务单例。
func Default() UsageViewSvc { return defaultSvc }

func (s *usageViewSvc) Reload() { s.buckets.reset() }

func (s *usageViewSvc) Overview(ctx context.Context, req *OverviewRequest) (*Overview, error) {
	now := s.now()
	today := now.Format(time.DateOnly)
	var from string
	switch {
	case req != nil && req.Range == Range7Days:
		from = daysBefore(now, 6)
	case req != nil && req.Range == Range30Days:
		from = daysBefore(now, 29)
	case req != nil && req.Range == RangeAll:
	default:
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	out, err := s.overview(ctx, now, today, from)
	if err != nil {
		logger.Ctx(ctx).Error("usage_view_svc.Overview: summarize usage failed",
			zap.String("range", string(req.Range)), zap.Error(err))
	}
	return out, err
}

// each 逐桶调用 fn,只含今天为止的:今天之后的(时钟偏快的机器记下的)到那天才算,各处一致。
func (s *usageViewSvc) each(ctx context.Context, now time.Time, fn func(usagekit.Bucket)) error {
	today := now.Format(time.DateOnly)
	return s.buckets.each(ctx, now.Location(), cmp.Or(s.pageSize, ledgerPageSize), func(b usagekit.Bucket) {
		if b.Day <= today {
			fn(b)
		}
	})
}

func (s *usageViewSvc) overview(ctx context.Context, now time.Time, today, from string) (*Overview, error) {
	agentOf, err := agentRanks(ctx)
	if err != nil {
		return nil, err
	}
	projectOf, err := projectRanks(ctx)
	if err != nil {
		return nil, err
	}
	modelOf := modelRanks()
	heatFrom := daysBefore(now, heatmapDays-1)
	first := ""
	heatmap, days := dayTable{}, dayTable{}
	agents, projects, models := rankTable{}, rankTable{}, rankTable{}
	err = s.each(ctx, now, func(b usagekit.Bucket) {
		if first == "" || b.Day < first {
			first = b.Day
		}
		if b.Day >= heatFrom {
			heatmap.add(b)
		}
		if b.Day < from {
			return
		}
		days.add(b)
		agents.add(agentOf(b.AgentSyncID), b)
		projects.add(projectOf(b.ProjectSyncID), b)
		models.add(modelOf(b.ModelKey), b)
	})
	if err != nil {
		return nil, err
	}
	return &Overview{
		Empty: first == "", Today: today, From: cmp.Or(from, first, today),
		Heatmap: heatmap.sorted(), Days: days.sorted(),
		Agents: agents.sorted(), Projects: projects.sorted(), Models: models.sorted(),
	}, nil
}

// daysBefore 交回 n 个自然日之前的日期。按日历算而不是减 24 小时:夏令时切换那天不是 24 小时。
func daysBefore(now time.Time, n int) string {
	y, m, d := now.Date()
	return time.Date(y, m, d-n, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

var deletedRank = Rank{Key: string(KindDeleted), Kind: KindDeleted}

var noneRank = Rank{Key: string(KindNone), Kind: KindNone}

// agentRanks 交回「Agent 同步标识 → 排行里的哪一行」。查不到的都算已删除,包括记账时就没查到
// Agent 的。
func agentRanks(ctx context.Context) (func(syncID string) Rank, error) {
	agents, err := agent_repo.Agent().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	live := make(map[string]Rank, len(agents))
	for _, a := range agents {
		if a.SyncID == "" {
			continue
		}
		live[a.SyncID] = Rank{
			Key: a.SyncID, Name: a.Name,
			AvatarColor: a.AvatarColor, AvatarIcon: a.AvatarIcon, AvatarDataURL: a.AvatarDataURL,
		}
	}
	return func(syncID string) Rank {
		if r, ok := live[syncID]; ok {
			return r
		}
		return deletedRank
	}, nil
}

// projectRanks 交回「本机项目主键 → 排行里的哪一行」。
func projectRanks(ctx context.Context) (func(projectID string) Rank, error) {
	projects, err := project_repo.Project().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	ranks := map[string]Rank{"0": noneRank}
	for _, p := range projects {
		id := strconv.FormatInt(p.ID, 10)
		ranks[id] = Rank{Key: id, Name: p.Name}
	}
	return func(projectID string) Rank {
		if r, ok := ranks[projectID]; ok {
			return r
		}
		return deletedRank
	}, nil
}

// modelRanks 交回「模型原名 → 排行里的哪一行」。写法不同(厂商前缀、日期、标记)的同一个模型算
// 一个;每个原名只整理一次,同一个名字会出现在成千上万个桶里。
func modelRanks() func(model string) Rank {
	ranks := map[string]Rank{}
	return func(model string) Rank {
		r, ok := ranks[model]
		if !ok {
			r = noneRank
			if name := usagekit.Normalize(model); name != "" {
				r = Rank{Key: name, Name: name}
			}
			ranks[model] = r
		}
		return r
	}
}

// dayTable 按天合并。
type dayTable map[string]Day

func (t dayTable) add(b usagekit.Bucket) {
	d := t[b.Day]
	d.Day = b.Day
	if b.Subagent {
		d.Subagent = d.Subagent.add(tokensOf(b.Tokens))
	} else {
		d.Main = d.Main.add(tokensOf(b.Tokens))
	}
	t[b.Day] = d
}

func (t dayTable) sorted() []Day {
	out := make([]Day, 0, len(t))
	for _, d := range t {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Day) int { return cmp.Compare(a.Day, b.Day) })
	return out
}

// rankKey 是一行的身份。带上 Kind:具名对象的 Key 可能恰好叫 none / deleted。
type rankKey struct {
	kind Kind
	key  string
}

// rankTable 按排行里的行合并。
type rankTable map[rankKey]Rank

func (t rankTable) add(into Rank, b usagekit.Bucket) {
	key := rankKey{into.Kind, into.Key}
	if r, ok := t[key]; ok {
		into = r
	}
	into.Tokens = into.Tokens.add(tokensOf(b.Tokens))
	t[key] = into
}

func (t rankTable) sorted() []Rank {
	out := make([]Rank, 0, len(t))
	for _, r := range t {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Rank) int {
		return cmp.Or(cmp.Compare(b.Tokens.total(), a.Tokens.total()), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key, b.Key))
	})
	return out
}
