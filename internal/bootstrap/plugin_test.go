package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo/mock_app_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

func TestPluginBootAndShutdown_AreSafeAndNonBlocking(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })

	svc := plugin_svc.New(plugin_svc.Deps{DataDir: t.TempDir()})
	plugin_svc.RegisterPlugin(svc)

	PluginBoot(context.Background())
	require.NotNil(t, plugin_svc.Plugin())
	require.NotNil(t, plugin_svc.Plugin().Publisher())
	require.NotNil(t, plugin_svc.Plugin().Inbox())
	require.NotNil(t, plugin_svc.Plugin().InboundPluginPort())
	require.NotNil(t, plugin_svc.Plugin().MCPHandler())

	assert.NoError(t, PluginShutdown(context.Background()))
}

func TestBootstrapPluginWiring_ConsoleURLSessionOriginAndPendingStillOpen(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	// 1. ConsoleURL：已登录返回服务端地址，未登录返回空串。
	prevServerState := server_state_repo.ServerState()
	mServerState := mock_server_state_repo.NewMockServerStateRepo(ctrl)
	server_state_repo.RegisterServerState(mServerState)
	t.Cleanup(func() { server_state_repo.RegisterServerState(prevServerState) })

	mServerState.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ServerURL:       "https://app.agentrehub.com",
		ServerUserID:    7,
		DeviceID:        3,
		KeychainAccount: "agentre.server.refresh_token",
	}, nil)
	assert.Equal(t, "https://app.agentrehub.com", desktopConsoleURL(ctx))

	mServerState.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ServerURL: "https://app.agentrehub.com",
	}, nil)
	assert.Empty(t, desktopConsoleURL(ctx))

	// 2. SessionOrigin：从 app_sessions 读取 kind=started & subject_kind=plugin 的发起者。
	prevAppSess := app_repo.AppSession()
	mAppSess := mock_app_repo.NewMockAppSessionRepo(ctrl)
	app_repo.RegisterAppSession(mAppSess)
	t.Cleanup(func() { app_repo.RegisterAppSession(prevAppSess) })

	mAppSess.EXPECT().ListByConversation(gomock.Any(), "conv-p1").Return([]*app_entity.AppSession{
		{ConversationID: "conv-p1", SubjectKind: app_entity.SubjectKindPlugin, SubjectID: "plg-tg", Kind: app_entity.SessionKindStarted, Person: "tg:42"},
	}, nil)
	assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"}, desktopSessionOrigin(ctx, "conv-p1"))

	mAppSess.EXPECT().ListByConversation(gomock.Any(), "conv-app").Return([]*app_entity.AppSession{
		{ConversationID: "conv-app", SubjectKind: app_entity.SubjectKindApp, SubjectID: "app-1", Kind: app_entity.SessionKindStarted},
	}, nil)
	assert.Nil(t, desktopSessionOrigin(ctx, "conv-app"))

	// 3. PendingStillOpen：chat_svc 未注册时安全返回 false；注册后委托给 chat_svc.Chat()。
	prevChat := chat_svc.Chat()
	chat_svc.RegisterChat(nil)
	t.Cleanup(func() { chat_svc.RegisterChat(prevChat) })
	assert.False(t, desktopPendingStillOpen("conv-1", "req-1"))

	chat_svc.RegisterChat(chat_svc.NewChat(chat_svc.NoopEmitter{}))
	assert.False(t, desktopPendingStillOpen("conv-1", "req-1"))

	// 4. pluginSessionEventSink 满足 chat_svc.PluginEventSink。
	var _ chat_svc.PluginEventSink = pluginSessionEventSink{}
	// 5. desktopTurnPluginProvider 返回非空 TurnPluginProvider 适配函数。
	require.NotNil(t, desktopTurnPluginProvider(plugin_svc.New(plugin_svc.Deps{DataDir: t.TempDir()})))
}
