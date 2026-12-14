package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo/mock_app_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo/mock_plugin_repo"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

func TestAppBootAndShutdown_AreSafeAndNonBlocking(t *testing.T) {
	prev := app_svc.App()
	t.Cleanup(func() { app_svc.RegisterApp(prev) })

	svc, err := app_svc.New(context.Background(), app_svc.Deps{DataDir: t.TempDir()})
	require.NoError(t, err)
	app_svc.RegisterApp(svc)

	AppBoot(context.Background())
	require.NotNil(t, app_svc.App())
	require.NotNil(t, app_svc.App().InboundAppPort())
	require.NotNil(t, app_svc.App().CtlAppGateway())

	assert.NoError(t, AppShutdown(context.Background()))
}

func TestDesktopExtIdentity_SharedIssuerBindingsGrantsAndNotifiedPersistence(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	// 1. 同一个 extidentity.Issuer 同时服务插件（pluginhost.IdentityIssuer）与应用（apphost.IdentityIssuer）。
	issuer := extidentity.NewIssuer()
	ep := func() string { return "http://127.0.0.1:52401" }

	pluginAdapter := newPluginIdentityAdapter(issuer, ep)
	lease, err := pluginAdapter.Issue("plg-1")
	require.NoError(t, err)
	require.Len(t, lease.Secrets, 1)
	assert.True(t, strings.HasPrefix(lease.Secrets[0], extidentity.TokenPrefix))
	assert.Contains(t, lease.Env, "AGENTRE_CTL_ENDPOINT=http://127.0.0.1:52401")
	assert.Contains(t, lease.Env, "AGENTRE_CTL_TOKEN="+lease.Secrets[0])

	sub, ok := issuer.Verify(lease.Secrets[0])
	require.True(t, ok)
	assert.Equal(t, extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plg-1"}, sub)

	lease.Revoke()
	_, ok = issuer.Verify(lease.Secrets[0])
	assert.False(t, ok, "插件撤销租约后令牌应立即失效")

	appAdapter := newAppIdentityAdapter(issuer, ep)
	appEnv, err := appAdapter.Issue("app-1")
	require.NoError(t, err)
	var appTok string
	for _, kv := range appEnv {
		if strings.HasPrefix(kv, "AGENTRE_CTL_TOKEN=") {
			appTok = strings.TrimPrefix(kv, "AGENTRE_CTL_TOKEN=")
		}
	}
	require.NotEmpty(t, appTok)
	sub, ok = issuer.Verify(appTok)
	require.True(t, ok)
	assert.Equal(t, extidentity.Subject{Kind: extidentity.KindApp, ID: "app-1"}, sub)
	appAdapter.Revoke("app-1")
	_, ok = issuer.Verify(appTok)
	assert.False(t, ok)

	// 2. 共享 Bindings：plugin_svc 与 ctl_svc 使用同一个实例，兑换后立即可查。
	bindings := extidentity.NewBindings(nil)
	ch, err := bindings.BindStart("plg-1")
	require.NoError(t, err)
	host := desktopExtHost{bindings: bindings}
	require.NoError(t, host.RedeemBind(ctx, "plg-1", ch.Code, "ext-u1", "Alice"))
	st := bindings.Status("plg-1", ch.Code)
	assert.Equal(t, extidentity.BindStateClaimed, st.State)
	assert.Equal(t, "ext-u1", st.ExternalID)

	// 3. desktopExtGrants 读取已启用插件的 link/people；停用插件返回 ok=false。
	prevPluginRepo := plugin_repo.Plugin()
	mPluginRepo := mock_plugin_repo.NewMockPluginRepo(ctrl)
	plugin_repo.RegisterPlugin(mPluginRepo)
	t.Cleanup(func() { plugin_repo.RegisterPlugin(prevPluginRepo) })

	enabledRow := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-1"},
		Enabled:  true,
	}
	require.NoError(t, enabledRow.SetLink(&plugin_entity.Link{
		Can:                plugin_entity.LinkCapabilities{Reply: true, Approve: true, Create: true},
		CreateAgentSyncIDs: []string{"ag-1"},
		People:             []plugin_entity.BoundPerson{{ExternalID: "ext-u1", Name: "Alice", BoundAt: 1000}},
	}))
	disabledRow := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-off"},
		Enabled:  false,
	}
	mPluginRepo.EXPECT().FindBySyncID(gomock.Any(), "plg-1").Return(enabledRow, nil)
	mPluginRepo.EXPECT().FindBySyncID(gomock.Any(), "plg-off").Return(disabledRow, nil)

	grants := desktopExtGrants{}
	pg, ok := grants.Plugin("plg-1")
	require.True(t, ok)
	assert.True(t, pg.Enabled)
	assert.True(t, pg.CanReply)
	assert.True(t, pg.CanApprove)
	assert.True(t, pg.CanCreate)
	assert.Equal(t, []string{"ag-1"}, pg.CreateAgentSyncIDs)
	require.Len(t, pg.People, 1)
	assert.Equal(t, "ext-u1", pg.People[0].ExternalID)

	_, ok = grants.Plugin("plg-off")
	assert.False(t, ok, "停用的插件不得拥有专用身份权限")

	// 4. Notified 通过 app_sessions kind=notified 持久化，重启后新建空 plugin_svc 仍能命中。
	prevAppSessionRepo := app_repo.AppSession()
	mAppSess := mock_app_repo.NewMockAppSessionRepo(ctrl)
	app_repo.RegisterAppSession(mAppSess)
	t.Cleanup(func() { app_repo.RegisterAppSession(prevAppSessionRepo) })

	var persisted []*app_entity.AppSession
	mAppSess.EXPECT().Record(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_entity.AppSession) error {
		cp := *s
		persisted = append(persisted, &cp)
		return nil
	})
	mAppSess.EXPECT().ListByConversation(gomock.Any(), "conv-99").DoAndReturn(func(_ context.Context, _ string) ([]*app_entity.AppSession, error) {
		return persisted, nil
	})

	persistPluginNotified("plg-1", "conv-99")
	require.Len(t, persisted, 1)
	assert.Equal(t, app_entity.SubjectKindPlugin, persisted[0].SubjectKind)
	assert.Equal(t, app_entity.SessionKindNotified, persisted[0].Kind)

	// 模拟重启：注册全新空白 plugin_svc（内存中无任何 notified 记录）。
	prevPluginSvc := plugin_svc.Plugin()
	freshPluginSvc := plugin_svc.New(plugin_svc.Deps{DataDir: t.TempDir()})
	plugin_svc.RegisterPlugin(freshPluginSvc)
	t.Cleanup(func() {
		_ = freshPluginSvc.Close(context.Background())
		plugin_svc.RegisterPlugin(prevPluginSvc)
	})

	sessions := desktopExtSessions{}
	assert.True(t, sessions.Notified("plg-1", "conv-99"), "重启后应从 app_sessions(kind=notified) 恢复插件通知记录")

	// 5. Running 用单条 CountRunningBySubject 查询统计，不逐条回查 chat_sessions。
	mAppSess.EXPECT().CountRunningBySubject(gomock.Any(), app_entity.SubjectKindApp, "app-1").Return(int64(2), nil)
	assert.Equal(t, 2, sessions.Running(extidentity.Subject{Kind: extidentity.KindApp, ID: "app-1"}))
}

func TestLookupSessionOrigins_UsesBatchQueryAndHandlesFallbackAndError(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	prevAppSessionRepo := app_repo.AppSession()
	mAppSess := mock_app_repo.NewMockAppSessionRepo(ctrl)
	app_repo.RegisterAppSession(mAppSess)
	t.Cleanup(func() { app_repo.RegisterAppSession(prevAppSessionRepo) })

	prevPluginRepo := plugin_repo.Plugin()
	mPluginRepo := mock_plugin_repo.NewMockPluginRepo(ctrl)
	plugin_repo.RegisterPlugin(mPluginRepo)
	t.Cleanup(func() { plugin_repo.RegisterPlugin(prevPluginRepo) })

	prevAppSvc := app_svc.App()
	app_svc.RegisterApp(nil)
	t.Cleanup(func() { app_svc.RegisterApp(prevAppSvc) })

	cids := []string{"conv-app", "conv-plugin", "conv-removed-plugin", "conv-human"}
	mAppSess.EXPECT().ListStartedByConversations(ctx, cids).Return(map[string]*app_entity.AppSession{
		"conv-app": {
			ConversationID: "conv-app",
			SubjectKind:    app_entity.SubjectKindApp,
			SubjectID:      "status-panel",
			Kind:           app_entity.SessionKindStarted,
		},
		"conv-plugin": {
			ConversationID: "conv-plugin",
			SubjectKind:    app_entity.SubjectKindPlugin,
			SubjectID:      "plg-tg",
			Kind:           app_entity.SessionKindStarted,
			Person:         "ext-alice",
		},
		"conv-removed-plugin": {
			ConversationID: "conv-removed-plugin",
			SubjectKind:    app_entity.SubjectKindPlugin,
			SubjectID:      "plg-gone",
			Kind:           app_entity.SessionKindStarted,
			Person:         "ext-bob",
		},
	}, nil)
	// 会话记录里存的是外部账号标识，列表要显示绑定时的人名。
	telegram := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-tg"},
		Name:     "Telegram",
		Enabled:  true,
	}
	require.NoError(t, telegram.SetLink(&plugin_entity.Link{
		People: []plugin_entity.BoundPerson{{ExternalID: "ext-alice", Name: "Alice"}},
	}))
	mPluginRepo.EXPECT().FindBySyncID(gomock.Any(), "plg-tg").Return(telegram, nil).MinTimes(1)
	mPluginRepo.EXPECT().FindBySyncID(gomock.Any(), "plg-gone").Return(nil, nil).MinTimes(1)

	got := lookupSessionOrigins(ctx, cids)
	assert.Equal(t, map[string]*agentruntime.TurnOrigin{
		"conv-app":            {Kind: app_entity.SubjectKindApp, Name: "status-panel"},
		"conv-plugin":         {Kind: app_entity.SubjectKindPlugin, Name: "Telegram", Person: "Alice"},
		"conv-removed-plugin": {Kind: app_entity.SubjectKindPlugin, Name: "plg-gone"},
	}, got)

	// 批量查询失败时记录日志并返回 nil，不向上抛错。
	mAppSess.EXPECT().ListStartedByConversations(ctx, []string{"conv-err"}).Return(nil, errors.New("db down"))
	assert.Nil(t, lookupSessionOrigins(ctx, []string{"conv-err"}))
}
