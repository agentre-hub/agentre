package plugin_svc

import (
	"context"
	"fmt"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

type internalStubSessions struct {
	byConv map[string]*chat_entity.Session
}

func (s *internalStubSessions) Find(_ context.Context, _ int64) (*chat_entity.Session, error) {
	return nil, nil
}

func (s *internalStubSessions) FindByConversationID(_ context.Context, convID string) (*chat_entity.Session, error) {
	return s.byConv[convID], nil
}

type internalStubMessages struct {
	bySess map[int64][]*transcript_entity.Message
}

func (m *internalStubMessages) List(_ context.Context, sessionID int64) ([]*transcript_entity.Message, error) {
	return m.bySess[sessionID], nil
}

func TestDefectL_LivePagesBoundedAndDroppedWhenPersisted(t *testing.T) {
	msg := &transcript_entity.Message{ID: 1, SessionID: 77}
	require.NoError(t, msg.SetBlocks([]cagoblocks.ContentBlock{
		blocks.PluginPageBlock{PluginSyncID: "plg-l", CallID: "call-persisted"},
	}))
	svc := New(Deps{
		Keychain: keychain.NewMemory(),
		Sessions: &internalStubSessions{
			byConv: map[string]*chat_entity.Session{
				"conv-l": {ID: 77, ConversationID: "conv-l"},
			},
		},
		Messages: &internalStubMessages{
			bySess: map[int64][]*transcript_entity.Message{
				77: {msg},
			},
		},
		DataDir: t.TempDir(),
	})
	defer func() { _ = svc.Close(context.Background()) }()

	adapter := &gatePagesAdapter{svc: svc}
	for i := 0; i < 600; i++ {
		_ = adapter.Emit(context.Background(), plugingate.PagePayload{
			Session:      plugingate.Session{ConversationID: "conv-l", SessionID: 77},
			PluginSyncID: "plg-l",
			CallID:       fmt.Sprintf("call-%d", i),
		})
	}

	svc.livePagesMu.RLock()
	n := len(svc.livePages)
	svc.livePagesMu.RUnlock()
	assert.LessOrEqual(t, n, 512, "livePages 应有上限（≤512）")

	// 插入一条已落盘的块，查到后应从 livePages 中移除
	_ = adapter.Emit(context.Background(), plugingate.PagePayload{
		Session:      plugingate.Session{ConversationID: "conv-l", SessionID: 77},
		PluginSyncID: "plg-l",
		CallID:       "call-persisted",
	})
	owner, found, err := svc.lookupStoredPagePlugin(context.Background(), "conv-l", "call-persisted")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "plg-l", owner)

	svc.livePagesMu.RLock()
	_, stillInLive := svc.livePages[pageCallKey{conversationID: "conv-l", callID: "call-persisted"}]
	svc.livePagesMu.RUnlock()
	assert.False(t, stillInLive, "在持久化转录中查到块后应从 livePages 淘汰")

	// notifiedConvs 同样应有上限，避免无限增长
	for i := 0; i < 600; i++ {
		svc.recordNotifiedConversation("plg-l", fmt.Sprintf("conv-%d", i))
	}
	svc.notifiedMu.RLock()
	notifiedCount := len(svc.notifiedConvs["plg-l"])
	svc.notifiedMu.RUnlock()
	assert.LessOrEqual(t, notifiedCount, 512, "notifiedConvs 每插件应有上限")
}
