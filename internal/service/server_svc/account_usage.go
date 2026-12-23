package server_svc

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// FetchUsageOverview 读整个账号的 token 用量(usage_view_svc.AccountClient)。未登录不发请求;
// 答复里没有明说「有数据」或「没开启」的算失败。
func (s *service) FetchUsageOverview(ctx context.Context, usageRange string) (*syncwire.UsageOverviewAnswer, error) {
	query := url.Values{syncwire.UsageRangeParam: {usageRange}}
	return fetchUsage[syncwire.UsageOverviewAnswer](ctx, s, syncwire.PathUsageOverview, query)
}

// FetchUsageBill 读整个账号某个自然月的账单,month 为空由 server 取它的本月。
func (s *service) FetchUsageBill(ctx context.Context, month string) (*syncwire.UsageBillAnswer, error) {
	query := url.Values{}
	if month != "" {
		query.Set(syncwire.UsageMonthParam, month)
	}
	return fetchUsage[syncwire.UsageBillAnswer](ctx, s, syncwire.PathUsageBill, query)
}

func fetchUsage[T interface{ Check() error }](ctx context.Context, s *service, path string, query url.Values) (*T, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var out T
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[T]
		if _, err := s.getClient().doGated(ctx, http.MethodGet, path, nil, &env); err != nil {
			return err
		}
		if env.Code != 0 {
			return fmt.Errorf("server: usage rejected with code %d", env.Code)
		}
		out = env.Data
		return out.Check()
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
