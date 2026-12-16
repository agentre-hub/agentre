package chat_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// 模型胶囊在第一轮之后把引擎配置显示为锁定：LoadSession 带出会话钉住的那份引擎配置
// （本机 id 与账号级同步标识）；还没钉住（第一轮之前）时两项都是零值。
func TestLoadSession_ReportsPinnedEngineProfile(t *testing.T) {
	m := setupChatTest(t)
	ctx := context.Background()
	chat_svc.RegisterCwdResolver(func(_ context.Context, _ *chat_entity.Session) (string, error) {
		return "", nil
	})
	t.Cleanup(func() { chat_svc.RegisterCwdResolver(nil) })
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(gomock.NewController(t))
	prev := engine_profile_repo.EngineProfile()
	engine_profile_repo.RegisterEngineProfile(profiles)
	t.Cleanup(func() { engine_profile_repo.RegisterEngineProfile(prev) })

	load := func(sess *chat_entity.Session) *chat_svc.LoadSessionResponse {
		t.Helper()
		sess.AgentID, sess.Status = 70, consts.ACTIVE
		m.session.EXPECT().Find(ctx, sess.ID).Return(sess, nil)
		m.agent.EXPECT().Find(ctx, int64(70)).Return(&agent_entity.Agent{
			ID: 70, Name: "A", EngineProfileID: 71, Status: consts.ACTIVE,
		}, nil)
		expectTranscriptWindowFilled(m)
		m.message.EXPECT().ListMeta(ctx, sess.ID).Return(nil, nil)
		resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: sess.ID})
		require.NoError(t, err)
		return resp
	}

	t.Run("Given 第一轮已钉住引擎配置 When 打开会话 Then 带出它的 id 与同步标识", func(t *testing.T) {
		profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(31)).Return(&engine_profile_entity.EngineProfile{
			ID: 31, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "profile-sync-31"},
		}, nil)
		resp := load(&chat_entity.Session{ID: 301, ConversationID: "conv-301", EngineProfileID: 31})
		assert.Equal(t, "conv-301", resp.Session.ConversationID)
		assert.Equal(t, int64(31), resp.Session.EngineProfileID)
		assert.Equal(t, "profile-sync-31", resp.Session.EngineProfileSyncID)
	})

	t.Run("Given 钉住的引擎配置后来被删 When 打开会话 Then 仍带出它（会话按它最后的设置继续）", func(t *testing.T) {
		profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(32)).Return(&engine_profile_entity.EngineProfile{
			ID: 32, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.DELETE,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "profile-sync-32"},
		}, nil)
		resp := load(&chat_entity.Session{ID: 302, EngineProfileID: 32})
		assert.Equal(t, int64(32), resp.Session.EngineProfileID)
		assert.Equal(t, "profile-sync-32", resp.Session.EngineProfileSyncID)
	})

	t.Run("Given 还没跑第一轮 When 打开会话 Then 两项为空，不把成员生效的那份当成已钉住", func(t *testing.T) {
		profiles.EXPECT().Find(ctx, int64(71)).Return(&engine_profile_entity.EngineProfile{
			ID: 71, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "member-effective"},
		}, nil)
		resp := load(&chat_entity.Session{ID: 303})
		assert.Zero(t, resp.Session.EngineProfileID)
		assert.Empty(t, resp.Session.EngineProfileSyncID)
	})
}
