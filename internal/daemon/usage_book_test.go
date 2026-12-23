package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

const usageRowID = int64(31)

var (
	usageEntries = []usage.Entry{{DedupeID: "m1", Tokens: usage.Tokens{Output: 3}}}
	usageKeys    = []transcript.FrameKey{{BlockIdx: transcript.UsageBlockIdx, Ordinal: int(usageRowID)}}
)

// setupUsageBookTest 的账本已有主键到 30 的行;入账之后读得到新的那一行(主键 31)。
func setupUsageBookTest(t *testing.T) (context.Context, *transcriptStoreFixture, usageBook) {
	t.Helper()
	ctx, f := setupTranscriptStoreTest(t)
	f.usage.EXPECT().LastID(gomock.Any(), storeTestConversationID).Return(usageRowID-1, nil).AnyTimes()
	f.usage.EXPECT().Append(gomock.Any(), gomock.Len(1)).Return(nil)
	f.usage.EXPECT().ListAfter(gomock.Any(), storeTestConversationID, usageRowID-1).Return([]*usage_entity.Record{{
		ID: usageRowID, ConversationID: storeTestConversationID, DedupeID: "m1", OutputTokens: 3, Createtime: 1_700_000_000_000,
	}}, nil).AnyTimes()
	return ctx, f, usageBook{db: f.store.db, backlog: f.store.backlog, self: "sha256:box"}
}

func bookOnce(ctx context.Context, book usageBook, conversationID string) ([]wire.EventFrame, error) {
	var got []wire.EventFrame
	err := book.Book(ctx, usage_svc.Attribution{ConversationID: conversationID}, usageEntries, func(f wire.EventFrame) { got = append(got, f) })
	return got, err
}

// Given 一笔用量入了账, When 转发, Then 发出去的是账本里那一行:带取到的号、入账的时刻与这台
// agentred 的指纹。
func TestUsageBook_ForwardsTheLedgerRowWithItsNumber(t *testing.T) {
	ctx, f, book := setupUsageBookTest(t)
	f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, usageKeys).Return([]int64{12}, nil)
	got, err := bookOnce(ctx, book, storeTestConversationID)
	require.NoError(t, err)
	assert.Equal(t, []wire.EventFrame{{ConversationID: storeTestConversationID, Seq: 12, Event: agentruntime.UsageRecorded{
		Entry: usageEntries[0], RecordedAtMs: 1_700_000_000_000, ReportedBy: "sha256:box",
	}}}, got)
}

// Given 入了账却没取到号, When 下一轮开轮, Then 帧没发出去(对端不能持有台账认不回的号),而
// 开轮会重新补齐编号 —— 否则在线的对端永远收不到这一笔。
func TestUsageBook_ANumberingFailureIsMadeUpByTheNextTurn(t *testing.T) {
	ctx, f, book := setupUsageBookTest(t)
	f.expectBacklogReads(2)
	f.liveTurn(t, ctx)
	f.frameSeqs.EXPECT().Allocate(gomock.Any(), storeTestSessionID, usageKeys).Return(nil, errStoreTestBoom)
	got, err := bookOnce(ctx, book, storeTestConversationID)
	require.ErrorIs(t, err, errStoreTestBoom)
	assert.Empty(t, got)
	f.startTurn(t, ctx)
}

// Given 会话行还没建成, When 用量先到, Then 照样入账,只是不取号、不转发。
func TestUsageBook_WithoutASessionRowTheUsageIsStillBooked(t *testing.T) {
	ctx, f, book := setupUsageBookTest(t)
	f.sessions.EXPECT().LocalID(gomock.Any(), "conv-new").Return(int64(0), nil)
	got, err := bookOnce(ctx, book, "conv-new")
	require.NoError(t, err)
	assert.Empty(t, got)
}
