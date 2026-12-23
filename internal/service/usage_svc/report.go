package usage_svc

import (
	"context"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// UsageReport 是向账号上报的取数口,桌面端与 agentred 调同一个。「谁执行谁上报」在记账时
// 就写在每一笔上,这里只照读。
type UsageReport interface {
	// DailyUsage 交回记在本机名下的用量,按(天 × 维度)合计,模型名照记账时的原样。
	//
	// 没有游标(或游标比账本还大:库重建过)时从 q.SinceDay 起全部给出;有游标时只看它之后
	// 本机名下新记的笔:没有就答 Unchanged,有就从其中最早的那一天起给出完整合计 —— 迟到的
	// 一笔因此不会漏。答复以 RecordCursor 为快照,分页期间新记的留给下一次。
	DailyUsage(ctx context.Context, q activityrollup.UsageQuery) (activityrollup.UsageAnswer, error)
	// FirstReporters 交回每条会话第一笔记在谁名下(空 = 本机),会话数统计据此沿用同一归属;
	// 没有记录的会话不在结果里。
	FirstReporters(ctx context.Context, conversationIDs []string) (map[string]devicefp.Carrier, error)
}

var defaultReport UsageReport = usageReport{}

// Report 交回上报取数口。
func Report() UsageReport { return defaultReport }

type usageReport struct{}

func (usageReport) DailyUsage(ctx context.Context, q activityrollup.UsageQuery) (activityrollup.UsageAnswer, error) {
	none := activityrollup.UsageAnswer{}
	loc := activityrollup.Location(q.TimeZone)
	repo := usage_repo.Report()
	through, err := repo.LastRecordID(ctx)
	if err != nil {
		return none, fmt.Errorf("find last usage record: %w", err)
	}
	if q.PageFromDay != "" {
		if q.ThroughRecordID <= 0 || q.ThroughRecordID > through {
			return none, fmt.Errorf("usage snapshot %d is not in this ledger; start again from the first page", q.ThroughRecordID)
		}
		through = q.ThroughRecordID
	}

	fromDay := q.SinceDay
	if q.AfterRecordID > 0 && q.AfterRecordID <= through {
		earliest := int64(0)
		if q.AfterRecordID < through {
			earliest, err = repo.EarliestOwnUsage(ctx, q.AfterRecordID, through, activityrollup.DayStartMillis(q.SinceDay, loc))
			if err != nil {
				return none, fmt.Errorf("find new usage to report: %w", err)
			}
		}
		if earliest == 0 {
			return activityrollup.UsageAnswer{RecordCursor: through, Unchanged: true}, nil
		}
		fromDay = activityrollup.Day(earliest, loc)
	}

	// 续页的起始日不早于整份答复的第一天。
	records, err := repo.ListOwnUsage(ctx, activityrollup.DayStartMillis(max(fromDay, q.PageFromDay), loc), through)
	if err != nil {
		return none, fmt.Errorf("list usage to report: %w", err)
	}
	return activityrollup.UsageAnswer{Buckets: usagekit.Rollup(records, loc), RecordCursor: through, FromDay: fromDay}, nil
}

func (usageReport) FirstReporters(ctx context.Context, conversationIDs []string) (map[string]devicefp.Carrier, error) {
	out, err := usage_repo.Report().FirstReporters(ctx, conversationIDs)
	if err != nil {
		return nil, fmt.Errorf("find who reports sessions: %w", err)
	}
	return out, nil
}
