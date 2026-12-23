package usage_svc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
)

func setupLedgerTest(t *testing.T) (context.Context, *mock_usage_repo.MockUsageRepo, UsageLedger) {
	t.Helper()
	repo := mock_usage_repo.NewMockUsageRepo(gomock.NewController(t))
	old := usage_repo.Usage()
	usage_repo.RegisterUsage(repo)
	t.Cleanup(func() { usage_repo.RegisterUsage(old) })
	return context.Background(), repo, &usageLedger{now: func() time.Time { return time.UnixMilli(1_766_000_000_123) }}
}

var by = Attribution{
	ConversationID: "conv-1", AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
	BackendType: "claudecode", ReportedBy: "sha256:box",
}

func TestRecord_GivenEntries_ThenTimeAndAttributionAreStampedOnEachRow(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	base := usage_entity.Record{
		ConversationID: "conv-1", AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
		BackendType: "claudecode", DeviceFingerprint: "sha256:box", Createtime: 1_766_000_000_123,
	}
	main, sub := base, base
	main.DedupeID, main.Model = "m1", "claude-opus-5-6"
	main.InputTokens, main.OutputTokens, main.CacheReadTokens, main.CacheWrite5mTokens, main.CacheWrite1hTokens = 1, 2, 3, 4, 5
	sub.DedupeID, sub.Subagent, sub.OutputTokens = "s1", true, 9
	repo.EXPECT().Append(ctx, []*usage_entity.Record{&main, &sub}).Return(nil)

	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{
		{DedupeID: "m1", Model: "claude-opus-5-6", Tokens: usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}},
		{DedupeID: "s1", Subagent: true, Tokens: usage.Tokens{Output: 9}},
	}))
}

func TestRecord_GivenEmptyEntries_ThenNothingIsBooked(t *testing.T) {
	ctx, _, ledger := setupLedgerTest(t)
	require.NoError(t, ledger.Record(ctx, by, []usage.Entry{{DedupeID: "m1"}}))
	require.NoError(t, ledger.Record(ctx, by, nil))
}

func TestRecord_GivenAnEntryThatCannotBeDeduplicated_ThenTheOthersAreStillBooked(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	repo.EXPECT().Append(ctx, gomock.Len(1)).Return(nil)
	err := ledger.Record(ctx, by, []usage.Entry{
		{Tokens: usage.Tokens{Output: 1}},
		{DedupeID: "m1", Tokens: usage.Tokens{Output: 1}},
	})
	assert.ErrorContains(t, err, "dedupe id")
}

func TestRecord_GivenNoConversation_ThenItIsRefused(t *testing.T) {
	ctx, _, ledger := setupLedgerTest(t)
	err := ledger.Record(ctx, Attribution{}, []usage.Entry{{DedupeID: "m1", Tokens: usage.Tokens{Output: 1}}})
	assert.ErrorContains(t, err, "conversation id")
}

func TestRecord_GivenTheWriteFails_ThenTheErrorIsReturned(t *testing.T) {
	ctx, repo, ledger := setupLedgerTest(t)
	repo.EXPECT().Append(gomock.Any(), gomock.Any()).Return(errors.New("disk full"))
	assert.ErrorContains(t, ledger.Record(ctx, by, []usage.Entry{{DedupeID: "m1", Tokens: usage.Tokens{Output: 1}}}), "disk full")
}
