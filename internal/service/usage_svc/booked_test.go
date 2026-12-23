package usage_svc

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func bookedRow() (Booked, *usage_entity.Record) {
	return Booked{
		By:           by,
		Entry:        usage.Entry{DedupeID: "m1", Model: opus, Subagent: true, Tokens: usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}},
		RecordedAtMs: 1_700_000_000_000,
	}, &usage_entity.Record{
		ConversationID: "conv-1", DedupeID: "m1", AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
		BackendType: "claudecode", Model: opus, Subagent: true,
		InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWrite5mTokens: 4, CacheWrite1hTokens: 5,
		DeviceFingerprint: "sha256:box", Createtime: 1_700_000_000_000,
	}
}

// Given 别的机器已经入过账的一笔, When 照抄进本机账本, Then 时刻与归属用它原来的,不补本机此刻。
func TestRecordBooked_KeepsTheOriginalTimeAndAttribution(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	booked, row := bookedRow()
	repo.EXPECT().Append(ctx, []*usage_entity.Record{row}).Return(nil)
	require.NoError(t, ledger.RecordBooked(ctx, []Booked{booked}))
}

// Given 一批里有一笔没有时刻、一笔是没结算的读数, When 照抄, Then 只拒这两笔 —— 没有时刻就
// 不知道算在哪一天,读数只能由执行方结算。
func TestRecordBooked_RefusesRowsItCannotCopyVerbatim(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	good, row := bookedRow()
	untimed, unsettled := good, good
	untimed.RecordedAtMs = 0
	unsettled.Entry = usage.Entry{DedupeID: "r1", Reading: &usage.Reading{}}
	repo.EXPECT().Append(ctx, []*usage_entity.Record{row}).Return(nil)
	err := ledger.RecordBooked(ctx, []Booked{untimed, unsettled, good})
	assert.ErrorContains(t, err, "time")
	assert.ErrorContains(t, err, "reading")

	repo.EXPECT().Append(ctx, gomock.Any()).Return(errors.New("disk full"))
	assert.ErrorContains(t, ledger.RecordBooked(ctx, []Booked{good}), "disk full")
}

// Given 账上已有几笔, When 读回某一笔之后的, Then 交回的正是 RecordBooked 收得下的形状。
func TestBookedAfter_ReadsBackWhatRecordBookedAccepts(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	want, row := bookedRow()
	want.ID, row.ID = 8, 8
	repo.EXPECT().LastID(ctx, "conv-1").Return(int64(7), nil)
	repo.EXPECT().ListAfter(ctx, "conv-1", int64(7)).Return([]*usage_entity.Record{row}, nil)

	last, err := ledger.LastBookedID(ctx, "conv-1")
	require.NoError(t, err)
	got, err := ledger.BookedAfter(ctx, "conv-1", last)
	require.NoError(t, err)
	assert.Equal(t, []Booked{want}, got)

	repo.EXPECT().ListAfter(ctx, "conv-1", int64(8)).Return(nil, errors.New("locked"))
	_, err = ledger.BookedAfter(ctx, "conv-1", 8)
	require.ErrorContains(t, err, "locked")
}

// 谁执行谁上报:通常是执行端自己;执行端不在发起方的账号里时由发起方代报。
func TestReporterOnExecutor(t *testing.T) {
	assert.Equal(t, devicefp.Carrier(""), ReporterOnExecutor("sha256:desk", true))
	assert.Equal(t, devicefp.Carrier("sha256:desk"), ReporterOnExecutor("sha256:desk", false))
}

// 执行端账本里的一笔过线再落进桌面端账本:除了「谁上报」换成各自的写法,别的一格都不变。
func TestRecordedRoundTrip_OnlyTheReporterIsRewritten(t *testing.T) {
	booked, _ := bookedRow()
	booked.By.ProjectID = 0
	for _, tc := range []struct{ onExecutor, onDesktop devicefp.Carrier }{
		{"", "sha256:self"},
		{"sha256:desk", ""},
	} {
		booked.By.ReportedBy = tc.onExecutor
		got := BookedElsewhere("conv-1", 4, booked.Recorded("sha256:self"))
		want := booked
		want.By.ProjectID, want.By.ReportedBy = 4, tc.onDesktop
		assert.Equal(t, want, got)
	}
}
