package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// Given 两张没有结果的卡,第一张读写失败、第二张所属会话已不在库里;When 启动清理;
// Then 失败只跳过那一张、清理继续,不把错误抛给启动。
func TestSettleUnfinishedCards_GivenACardFails_ThenTheRestAreStillTried(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListAllUnfinishedNativeCards(gomock.Any()).Return([]transcript_repo.UnfinishedCard{
		{SessionID: storeTestSessionID, MessageID: 30, ToolCallID: "tu-fails"},
		{SessionID: 99, MessageID: 31, ToolCallID: "tu-orphan"},
		{SessionID: storeTestSessionID, MessageID: 32, ToolCallID: "tu-gone"},
	}, nil)
	f.sessions.EXPECT().ListAll(gomock.Any(), session_repo.ListFilter{}, 0, 500).
		Return([]*session_repo.DaemonSession{{ID: storeTestSessionID, ConversationID: storeTestConversationID}}, nil)
	f.messages.EXPECT().Find(gomock.Any(), int64(30)).Return(nil, errStoreTestBoom)
	f.messages.EXPECT().Find(gomock.Any(), int64(32)).Return(nil, nil)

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

// Given 库里有几条对话的没有结果的卡;When 列出一条对话的;Then 只按那条对话去读,交回它的卡(带 task_id)。
func TestListUnfinishedSubagentCards_GivenCardsOfSeveralConversations_ThenOnlyThatConversationsCards(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), storeTestSessionID).Return([]transcript_repo.UnfinishedCard{
		{SessionID: storeTestSessionID, MessageID: 30, BlockIdx: 1, ToolCallID: "tu-mine", TaskID: "t-mine"},
		{SessionID: storeTestSessionID, MessageID: 31, ToolCallID: "tu-pi"},
	}, nil)

	cards, err := f.store.ListUnfinishedSubagentCards(ctx, storeTestConversationID)

	require.NoError(t, err)
	assert.Equal(t, []handlers.UnfinishedSubagentCard{
		{MessageID: 30, BlockIdx: 1, ToolCallID: "tu-mine", TaskID: "t-mine"}, {MessageID: 31, ToolCallID: "tu-pi"},
	}, cards)
}

// Given 清单里的一张卡;When 收尾它;Then 按它自己的块(会话、消息、下标)去改,不按 tool_call_id 另找。
func TestSettleUnfinishedSubagentCard_SettlesTheListedBlock(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	card := handlers.UnfinishedSubagentCard{MessageID: 30, BlockIdx: 2, ToolCallID: "dup", TaskID: "t-dup"}
	f.messages.EXPECT().SettleUnfinishedCard(gomock.Any(), transcript_repo.UnfinishedCard{
		SessionID: storeTestSessionID, MessageID: 30, BlockIdx: 2, ToolCallID: "dup", TaskID: "t-dup",
	}).Return(&transcriptblocks.SubagentStateBlock{ParentToolCallID: "dup", Status: "canceled"}, nil)

	changed, err := f.store.SettleUnfinishedSubagentCard(ctx, storeTestConversationID, card)

	require.NoError(t, err)
	assert.True(t, changed)
}

// Given 清单里一张卡所在的消息;When 读回它;Then 交回那条消息;消息不属于这条对话时什么都不交回。
func TestFindUnfinishedCardMessage_ReadsTheListedMessageOfThatConversation(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().Find(gomock.Any(), int64(30)).Return(&transcript_entity.Message{ID: 30, SessionID: storeTestSessionID}, nil)
	f.messages.EXPECT().Find(gomock.Any(), int64(31)).Return(&transcript_entity.Message{ID: 31, SessionID: storeTestSessionID + 1}, nil)

	msg, err := f.store.FindUnfinishedCardMessage(ctx, storeTestConversationID, handlers.UnfinishedSubagentCard{MessageID: 30, ToolCallID: "dup"})
	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.Equal(t, int64(30), msg.ID)

	msg, err = f.store.FindUnfinishedCardMessage(ctx, storeTestConversationID, handlers.UnfinishedSubagentCard{MessageID: 31, ToolCallID: "dup"})
	require.NoError(t, err)
	assert.Nil(t, msg)
}

func TestListUnfinishedSubagentCards_GivenTheListCannotBeRead_ThenTheErrorComesBack(t *testing.T) {
	ctx, f := setupTranscriptStoreTest(t)
	f.messages.EXPECT().ListSessionUnfinishedNativeCards(gomock.Any(), storeTestSessionID).Return(nil, errStoreTestBoom)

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
