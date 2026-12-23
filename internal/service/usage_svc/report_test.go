package usage_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func setupReport(t *testing.T) *mock_usage_repo.MockReportRepo {
	t.Helper()
	repo := mock_usage_repo.NewMockReportRepo(gomock.NewController(t))
	old := usage_repo.Report()
	usage_repo.RegisterReport(repo)
	t.Cleanup(func() { usage_repo.RegisterReport(old) })
	return repo
}

// Given 账本里本机名下的几笔, When 按调用方的时区取每日合计, Then 下界是那一天当地零点,
// 按天与维度分桶,主线与子代理分开,模型名照记账时的原样。
func TestDailyUsage_BucketsThisMachinesRowsInTheRequestedZone(t *testing.T) {
	repo := setupReport(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	since := time.Date(2026, 8, 28, 0, 0, 0, 0, shanghai).UnixMilli()
	record := usagekit.Record{
		At: since + 1000, AgentSyncID: "a", BackendType: "claudecode", ModelKey: "anthropic/x[1m]",
		Tokens: usagekit.Tokens{Input: 1, Output: 2},
	}
	sub := record
	sub.Subagent = true
	repo.EXPECT().LastRecordID(gomock.Any()).Return(int64(3), nil)
	repo.EXPECT().ListOwnUsage(gomock.Any(), since, int64(3)).Return([]usagekit.Record{record, record, sub}, nil)

	got, err := usage_svc.Report().DailyUsage(context.Background(), activityrollup.UsageQuery{SinceDay: "2026-08-28", TimeZone: "Asia/Shanghai"})
	require.NoError(t, err)
	assert.Equal(t, []usagekit.Bucket{
		{Day: "2026-08-28", AgentSyncID: "a", BackendType: "claudecode", ModelKey: "anthropic/x[1m]", Tokens: usagekit.Tokens{Input: 2, Output: 4}},
		{Day: "2026-08-28", AgentSyncID: "a", BackendType: "claudecode", ModelKey: "anthropic/x[1m]", Subagent: true, Tokens: usagekit.Tokens{Input: 1, Output: 2}},
	}, got.Buckets)
	assert.Equal(t, []any{int64(3), "2026-08-28"}, []any{got.RecordCursor, got.FromDay})
}

func TestDailyUsage_WithoutABoundAsksForEverythingAndFailsAsAWhole(t *testing.T) {
	repo := setupReport(t)
	repo.EXPECT().LastRecordID(gomock.Any()).Return(int64(3), nil)
	repo.EXPECT().ListOwnUsage(gomock.Any(), int64(0), int64(3)).Return(nil, errors.New("locked"))
	got, err := usage_svc.Report().DailyUsage(context.Background(), activityrollup.UsageQuery{TimeZone: "Nowhere/Unknown"})
	require.ErrorContains(t, err, "locked")
	assert.Equal(t, activityrollup.UsageAnswer{}, got)
}

// Given 游标之后有新笔, When 新笔的查询读不出, Then 整份失败,不退回成「没变」。
func TestDailyUsage_ACursorThatCannotBeCheckedFails(t *testing.T) {
	repo := setupReport(t)
	repo.EXPECT().LastRecordID(gomock.Any()).Return(int64(9), nil)
	repo.EXPECT().EarliestOwnUsage(gomock.Any(), int64(4), int64(9), int64(0)).Return(int64(0), errors.New("locked"))
	_, err := usage_svc.Report().DailyUsage(context.Background(), activityrollup.UsageQuery{AfterRecordID: 4})
	require.ErrorContains(t, err, "locked")

	repo.EXPECT().LastRecordID(gomock.Any()).Return(int64(0), errors.New("disk"))
	_, err = usage_svc.Report().DailyUsage(context.Background(), activityrollup.UsageQuery{})
	require.ErrorContains(t, err, "disk")
}

func TestFirstReporters_AnswersFromTheLedger(t *testing.T) {
	repo := setupReport(t)
	repo.EXPECT().FirstReporters(gomock.Any(), []string{"c1"}).Return(map[string]devicefp.Carrier{"c1": "sha256:box"}, nil)
	got, err := usage_svc.Report().FirstReporters(context.Background(), []string{"c1"})
	require.NoError(t, err)
	assert.Equal(t, map[string]devicefp.Carrier{"c1": "sha256:box"}, got)

	repo.EXPECT().FirstReporters(gomock.Any(), []string{"c2"}).Return(nil, errors.New("locked"))
	_, err = usage_svc.Report().FirstReporters(context.Background(), []string{"c2"})
	require.ErrorContains(t, err, "locked")
}

// Given 界面绑定了事件发送口, When 账号用量有更新, Then 发一次;没绑定时什么都不做。
func TestNotifyAccountUsageChanged_CallsTheBoundEmitterOnly(t *testing.T) {
	calls := 0
	usage_svc.SetAccountUsageChangedEmitter(func() { calls++ })
	usage_svc.NotifyAccountUsageChanged()
	usage_svc.SetAccountUsageChangedEmitter(nil)
	usage_svc.NotifyAccountUsageChanged()
	assert.Equal(t, 1, calls)
}
