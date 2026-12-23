package daemon

import (
	"context"

	dbpkg "github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// usageReport 是上报取数口在 agentred 上的样子:取数与桌面端共用 usage_svc,只把本实例的库
// 挂上请求上下文(daemon 没有全局默认库)。
type usageReport struct{ db *gorm.DB }

var _ handlers.SessionReporterPort = usageReport{}

func (r usageReport) DailyUsage(ctx context.Context, q activityrollup.UsageQuery) (activityrollup.UsageAnswer, error) {
	return usage_svc.Report().DailyUsage(dbpkg.WithContextDB(ctx, r.db), q)
}

func (r usageReport) FirstReporters(ctx context.Context, conversationIDs []string) (map[string]devicefp.Carrier, error) {
	return usage_svc.Report().FirstReporters(dbpkg.WithContextDB(ctx, r.db), conversationIDs)
}
