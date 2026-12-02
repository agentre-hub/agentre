package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// Given 两张没有结果的卡,第一张读写失败、第二张所属会话已不在库里;When 启动清理;
// Then 失败只跳过那一张、清理继续,不把错误抛给启动。
func TestSettleUnfinishedCards_GivenACardFails_ThenTheRestAreStillTried(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListAllUnfinishedNativeCards(gomock.Any()).Return([]transcript_repo.UnfinishedCard{
		{SessionID: storeTestSessionID, ToolCallID: "tu-fails"},
		{SessionID: 99, ToolCallID: "tu-orphan"},
		{SessionID: storeTestSessionID, ToolCallID: "tu-gone"},
	}, nil)
	f.sessions.EXPECT().ListAll(gomock.Any(), session_repo.ListFilter{}, 0, 500).
		Return([]*session_repo.DaemonSession{{ID: storeTestSessionID, ConversationID: storeTestConversationID}}, nil)
	f.messages.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), storeTestSessionID, "tu-fails").Return(nil, errStoreTestBoom)
	f.messages.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), storeTestSessionID, "tu-gone").Return(nil, nil)

	settled, err := settleUnfinishedCards(ctx, f.store.db, f.store)

	require.NoError(t, err)
	assert.Zero(t, settled)
}

func TestSettleUnfinishedCards_GivenTheListCannotBeRead_ThenTheErrorComesBack(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListAllUnfinishedNativeCards(gomock.Any()).Return(nil, errStoreTestBoom)

	_, err := settleUnfinishedCards(ctx, f.store.db, f.store)

	assert.ErrorIs(t, err, errStoreTestBoom)
}

// Given 库里有几条对话的没有结果的卡;When 列出一条对话的;Then 只交回那条对话的卡(带 task_id)。
func TestListUnfinishedSubagentCards_GivenCardsOfSeveralConversations_ThenOnlyThatConversationsCards(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListAllUnfinishedNativeCards(gomock.Any()).Return([]transcript_repo.UnfinishedCard{
		{SessionID: storeTestSessionID, ToolCallID: "tu-mine", TaskID: "t-mine"},
		{SessionID: 99, ToolCallID: "tu-other", TaskID: "t-other"},
		{SessionID: storeTestSessionID, ToolCallID: "tu-pi"},
	}, nil)

	cards, err := f.store.ListUnfinishedSubagentCards(ctx, storeTestConversationID)

	require.NoError(t, err)
	assert.Equal(t, []handlers.UnfinishedSubagentCard{
		{ToolCallID: "tu-mine", TaskID: "t-mine"}, {ToolCallID: "tu-pi"},
	}, cards)
}

func TestListUnfinishedSubagentCards_GivenTheListCannotBeRead_ThenTheErrorComesBack(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListAllUnfinishedNativeCards(gomock.Any()).Return(nil, errStoreTestBoom)

	_, err := f.store.ListUnfinishedSubagentCards(ctx, storeTestConversationID)

	assert.ErrorIs(t, err, errStoreTestBoom)
}

// Given 对话不在本机;When 列出;Then 空清单,不读卡。
func TestListUnfinishedSubagentCards_GivenAnUnknownConversation_ThenNothing(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.sessions.EXPECT().LocalID(gomock.Any(), "conv-gone").Return(int64(0), nil)

	cards, err := f.store.ListUnfinishedSubagentCards(ctx, "conv-gone")

	require.NoError(t, err)
	assert.Empty(t, cards)
}
