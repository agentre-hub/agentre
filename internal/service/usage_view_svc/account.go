package usage_view_svc

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// AccountClient 向账号 server 读整个账号的用量与账单,契约见 pkg/syncwire/usage.go。未登录、
// 连不上或答复不合契约都交回错误。
type AccountClient interface {
	FetchUsageOverview(ctx context.Context, usageRange string) (*syncwire.UsageOverviewAnswer, error)
	// FetchUsageBill 的 month 为空表示 server 的本月。
	FetchUsageBill(ctx context.Context, month string) (*syncwire.UsageBillAnswer, error)
}

var accountClient atomic.Pointer[AccountClient]

// SetAccountClient 由 bootstrap 装配;nil 表示没有。
func SetAccountClient(c AccountClient) {
	if c == nil {
		accountClient.Store(nil)
		return
	}
	accountClient.Store(&c)
}

var errNoAccountClient = errors.New("usage_view_svc: no account client")

func currentAccountClient() (AccountClient, error) {
	if c := accountClient.Load(); c != nil {
		return *c, nil
	}
	return nil, errNoAccountClient
}

func (s *usageViewSvc) AccountOverview(ctx context.Context, req *OverviewRequest) (*AccountOverview, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	client, err := currentAccountClient()
	if err != nil {
		return nil, err
	}
	answer, err := client.FetchUsageOverview(ctx, string(req.Range))
	if err != nil {
		logger.Ctx(ctx).Warn("usage_view_svc.AccountOverview: read account usage failed",
			zap.String("range", string(req.Range)), zap.Error(err))
		return nil, err
	}
	if answer.Overview == nil {
		return &AccountOverview{NotEnabled: true}, nil
	}
	o, rank := answer.Overview, s.accountRanks(ctx)
	tokenRank := func(r syncwire.UsageTokenRank) Rank {
		out := rank(r.UsageRank)
		out.Tokens = Tokens(r.Tokens)
		return out
	}
	day := func(d syncwire.UsageDay) Day {
		return Day{Day: d.Day, Main: Tokens(d.Main), Subagent: Tokens(d.Subagent)}
	}
	return &AccountOverview{Overview: &Overview{
		Empty: o.Empty, Today: o.Today, From: o.From,
		Heatmap: each(o.Heatmap, day), Days: each(o.Days, day),
		Agents: each(o.Agents, tokenRank), Projects: each(o.Projects, tokenRank),
		Models: each(o.Models, tokenRank), Devices: each(o.Devices, tokenRank),
	}}, nil
}

func (s *usageViewSvc) AccountBill(ctx context.Context, req *BillRequest) (*AccountBill, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	client, err := currentAccountClient()
	if err != nil {
		return nil, err
	}
	answer, err := client.FetchUsageBill(ctx, req.Month)
	if err != nil {
		logger.Ctx(ctx).Warn("usage_view_svc.AccountBill: read account bill failed",
			zap.String("month", req.Month), zap.Error(err))
		return nil, err
	}
	if answer.Bill == nil {
		return &AccountBill{NotEnabled: true}, nil
	}
	b, rank := answer.Bill, s.accountRanks(ctx)
	costRank := func(r syncwire.UsageCostRank) CostRank { return costRankOf(rank(r.UsageRank), Money(r.Cost)) }
	return &AccountBill{Bill: &Bill{
		Month: b.Month, ThisMonth: b.ThisMonth, FirstMonth: b.FirstMonth, From: b.From, To: b.To,
		Total: Money(b.Total), Providers: Money(b.Providers), Unbound: Money(b.Unbound),
		Days: each(b.Days, func(d syncwire.UsageBillDay) BillDay {
			return BillDay{Day: d.Day, Providers: Money(d.Providers), Unbound: Money(d.Unbound)}
		}),
		Groups: each(b.Groups, func(g syncwire.UsageBillGroup) BillGroup {
			return BillGroup{
				Provider: Provider{Key: g.Provider.Key, Kind: Kind(g.Provider.Kind), Name: g.Provider.Name},
				Cost:     Money(g.Cost),
				Rows: each(g.Rows, func(r syncwire.UsageBillRow) BillRow {
					return BillRow{
						Model: r.Model, Tokens: Tokens(r.Tokens), Cost: Money(r.Cost),
						Source: usagekit.Source(r.Source), Series: r.Series,
					}
				}),
			}
		}),
		Agents: each(b.Agents, costRank), Projects: each(b.Projects, costRank), Devices: each(b.Devices, costRank),
	}}, nil
}

// accountRanks 把 server 给的一行换成界面的一行。名字与折叠都用 server 的;只有自定义头像的图片
// 不在答复里,Agent 随账号同步,就取本机的那一份,没有的用颜色与图标。
func (s *usageViewSvc) accountRanks(ctx context.Context) func(syncwire.UsageRank) Rank {
	local, err := agentRanks(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("usage_view_svc.accountRanks: list agents failed, showing no avatar images", zap.Error(err))
		local = func(string) Rank { return Rank{} }
	}
	return func(r syncwire.UsageRank) Rank {
		out := Rank{Key: r.Key, Kind: Kind(r.Kind), Name: r.Name, AvatarColor: r.AvatarColor, AvatarIcon: r.AvatarIcon}
		if r.AvatarHash != "" {
			out.AvatarDataURL = local(r.Key).AvatarDataURL
		}
		if r.Device != nil {
			out.Device = &DeviceReport{Kind: r.Device.Kind, Online: r.Device.Online, ReportedThrough: r.Device.ReportedThrough}
		}
		return out
	}
}

// each 逐项换成另一种类型,没有项时交回空的而不是 nil。
func each[T, R any](in []T, to func(T) R) []R {
	out := make([]R, 0, len(in))
	for _, v := range in {
		out = append(out, to(v))
	}
	return out
}
