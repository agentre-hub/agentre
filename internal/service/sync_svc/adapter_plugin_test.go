package sync_svc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo/mock_app_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo/mock_plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestSyncKinds_GivenPluginKinds_AreOrderedAfterAgentAndBeforeMemory(t *testing.T) {
	adapters := defaultAdapters(nil)
	for _, kind := range []string{syncwire.KindPluginSource, syncwire.KindPlugin, syncwire.KindWebApp} {
		assert.NotNil(t, adapters[kind], kind)
		assert.Greater(t, indexOfSyncKind(kind), indexOfSyncKind(syncwire.KindAgent), kind)
		assert.Less(t, indexOfSyncKind(kind), indexOfSyncKind(syncwire.KindMemory), kind)
	}
	assert.Less(t, indexOfSyncKind(syncwire.KindPluginSource), indexOfSyncKind(syncwire.KindPlugin))
}

// ── 市场来源 ────────────────────────────────────────────────────────────────

func TestPluginSourceAdapter_RoundTripAndRemove(t *testing.T) {
	t.Run("上行导出并过守卫", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPluginSource, "src-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*plugin_entity.PluginSource) = plugin_entity.PluginSource{
					ID: 2, Name: "Team Market", URL: "https://example.com/index.json", Ref: "main",
					Status: consts.ACTIVE, Updatetime: 1700,
					SyncMeta: syncmeta_entity.SyncMeta{SyncID: "src-1"},
				}
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)

		out, err := pluginSourceAdapter{}.load(context.Background(), "src-1")
		require.NoError(t, err)
		require.NotNil(t, out)
		assert.Equal(t, "src-1", out.SyncID)
		assert.Equal(t, int64(1700), out.UpdatedAt)
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindPluginSource, out.Payload))
		assert.JSONEq(t, `{"name":"Team Market","url":"https://example.com/index.json","ref":"main"}`, string(out.Payload))
	})

	t.Run("下行新建与更新并落地删除", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPluginSource, "src-1", gomock.Any()).Return(false, nil)
		syncstate_repo.RegisterSyncState(state)

		sources := mock_plugin_repo.NewMockPluginSourceRepo(ctrl)
		var created *plugin_entity.PluginSource
		sources.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *plugin_entity.PluginSource) error {
			created = s
			return nil
		})
		plugin_repo.RegisterPluginSource(sources)

		err := pluginSourceAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindPluginSource, SyncID: "src-1",
			Payload: []byte(`{"name":"Team","url":"https://example.com/index.json","ref":"v1"}`),
		}, nil)
		require.NoError(t, err)
		require.NotNil(t, created)
		assert.Equal(t, "src-1", created.SyncID)
		assert.Equal(t, "Team", created.Name)
		assert.Equal(t, "v1", created.Ref)

		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPluginSource, "src-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*plugin_entity.PluginSource) = plugin_entity.PluginSource{ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "src-1"}}
				return true, nil
			})
		sources.EXPECT().Delete(gomock.Any(), int64(7)).Return(nil)
		require.NoError(t, pluginSourceAdapter{}.remove(context.Background(), &inbound{SyncID: "src-1", DeletedAt: 9}))
	})
}

// ── 插件 ────────────────────────────────────────────────────────────────────

func samplePluginRow(t *testing.T) plugin_entity.Plugin {
	t.Helper()
	p := plugin_entity.Plugin{
		ID: 10, Key: "telegram-bot", Name: "Telegram", Version: "1.0.0",
		Description: "TG collab", Icon: "./icon.svg", Enabled: true,
		Status: consts.ACTIVE, Updatetime: 1900,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-1"},
	}
	require.NoError(t, p.SetSource(plugin_entity.Source{
		Type: syncwire.PluginSourceIndex, URL: "https://example.com/index.json", SourceSyncID: "src-1",
	}))
	require.NoError(t, p.SetManifest(plugin_entity.Manifest{
		Servers: []syncwire.PluginManifestServer{{
			Name: "tg", Type: "stdio", Command: "node", Args: []string{"index.js"}, EnvKeys: []string{"BOT_TOKEN", "POLL_MS"},
		}},
		Config: []syncwire.PluginConfigItem{
			{Key: "BOT_TOKEN", Secret: true, Required: true},
			{Key: "POLL_MS", Secret: false, Default: "1000"},
		},
		Events:    []string{"turn.ended"},
		Callbacks: []string{"reply", "approve", "create"},
	}))
	require.NoError(t, p.SetConfig(map[string]string{"POLL_MS": "2000"}))
	require.NoError(t, p.SetPlacement(plugin_entity.Placement{
		Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:dev1",
	}))
	require.NoError(t, p.SetToolModes(plugin_entity.ToolModes{
		"send_message": plugin_entity.ToolModeAllow,
		"delete_msg":   plugin_entity.ToolModeAsk,
	}))
	require.NoError(t, p.SetAgentSyncIDs([]string{"agent-1", "agent-2"}))
	p.AutoGrant = true
	require.NoError(t, p.SetExcludedAgentSyncIDs([]string{"agent-3"}))
	require.NoError(t, p.SetLink(&plugin_entity.Link{
		Events:             map[string]bool{"turn.ended": true},
		IncludeBody:        true,
		Can:                plugin_entity.LinkCapabilities{Reply: true, Approve: true, Create: true},
		CreateAgentSyncIDs: []string{"agent-1"},
		DefaultAgentSyncID: "agent-1",
		People: []plugin_entity.BoundPerson{{
			ExternalID: "tg-100", Name: "Bob", BoundAt: 1700000000000,
		}},
	}))
	return p
}

func TestPluginAdapter_LoadAndApplyRoundTrip(t *testing.T) {
	t.Run("上行导出全部结构化字段并过守卫", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		row := samplePluginRow(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*plugin_entity.Plugin) = row
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)

		out, err := pluginAdapter{}.load(context.Background(), "plg-1")
		require.NoError(t, err)
		require.NotNil(t, out)
		assert.Equal(t, "plg-1", out.SyncID)
		assert.Equal(t, int64(1900), out.UpdatedAt)
		require.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, out.Payload))

		var p syncwire.PluginPayload
		require.NoError(t, json.Unmarshal(out.Payload, &p))
		assert.Equal(t, "telegram-bot", p.Key)
		assert.Equal(t, map[string]string{"POLL_MS": "2000"}, p.Config)
		assert.Equal(t, "device", p.Placement.Mode)
		assert.Equal(t, "sha256:dev1", p.Placement.DeviceFingerprint)
		assert.Equal(t, map[string]string{"send_message": "allow", "delete_msg": "ask"}, p.ToolModes)
		assert.Equal(t, []string{"agent-1", "agent-2"}, p.AgentSyncIDs)
		assert.True(t, p.AutoGrant)
		assert.Equal(t, []string{"agent-3"}, p.ExcludedAgentSyncIDs)
		require.NotNil(t, p.Link)
		assert.Equal(t, []string{"agent-1"}, p.Link.CreateAgentSyncIDs)
		assert.Len(t, p.Link.People, 1)

		// 下行回放：应完整还原实体且 local_only = false。
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-1", gomock.Any()).Return(false, nil)
		plugins := mock_plugin_repo.NewMockPluginRepo(ctrl)
		plugins.EXPECT().FindByKey(gomock.Any(), "telegram-bot").Return(nil, nil)
		var landed *plugin_entity.Plugin
		plugins.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, pl *plugin_entity.Plugin) error {
			landed = pl
			return nil
		})
		plugin_repo.RegisterPlugin(plugins)

		require.NoError(t, pluginAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindPlugin, SyncID: "plg-1", Payload: out.Payload,
		}, nil))
		require.NotNil(t, landed)
		assert.Equal(t, "plg-1", landed.SyncID)
		assert.False(t, landed.LocalOnly)
		assert.Empty(t, landed.LocalDir)
		assert.True(t, landed.AutoGrant)
		excluded, err := landed.GetExcludedAgentSyncIDs()
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-3"}, excluded)
		modes, err := landed.GetToolModes()
		require.NoError(t, err)
		assert.Equal(t, plugin_entity.ToolModeAllow, modes["send_message"])
		link, err := landed.GetLink()
		require.NoError(t, err)
		require.NotNil(t, link)
		assert.Equal(t, "Bob", link.People[0].Name)
	})

	t.Run("仅此设备插件永不导出也不被墓碑删除", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		localRow := samplePluginRow(t)
		localRow.LocalOnly = true
		localRow.LocalDir = "/Users/me/local-plugin"
		require.NoError(t, localRow.SetSource(plugin_entity.Source{Type: plugin_entity.SourceDirectory}))

		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-local", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*plugin_entity.Plugin) = localRow
				return true, nil
			}).Times(2)
		syncstate_repo.RegisterSyncState(state)
		plugin_repo.RegisterPlugin(mock_plugin_repo.NewMockPluginRepo(ctrl)) // 不应调用 Delete

		out, err := pluginAdapter{}.load(context.Background(), "plg-local")
		require.NoError(t, err)
		assert.Nil(t, out)

		require.NoError(t, pluginAdapter{}.remove(context.Background(), &inbound{SyncID: "plg-local", DeletedAt: 9}))
	})

	t.Run("含密钥配置的载荷在上行与下行两端都被拒绝且不泄露密钥值", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		badRow := samplePluginRow(t)
		require.NoError(t, badRow.SetConfig(map[string]string{
			"POLL_MS":   "2000",
			"BOT_TOKEN": "123456:TOP_SECRET_BOT_TOKEN",
		}))
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-bad", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*plugin_entity.Plugin) = badRow
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)

		out, err := pluginAdapter{}.load(context.Background(), "plg-bad")
		require.Error(t, err)
		assert.Nil(t, out)
		assert.NotContains(t, err.Error(), "TOP_SECRET_BOT_TOKEN")

		// 下行带密钥
		plugin_repo.RegisterPlugin(mock_plugin_repo.NewMockPluginRepo(ctrl))
		secretPayload := mustJSON(t, syncwire.PluginPayload{
			Key: "telegram-bot", Name: "Telegram", Enabled: true,
			Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex},
			Manifest: syncwire.PluginManifest{
				Config: []syncwire.PluginConfigItem{{Key: "BOT_TOKEN", Secret: true}},
			},
			Config:    map[string]string{"BOT_TOKEN": "123456:TOP_SECRET_BOT_TOKEN"},
			Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		})
		err = pluginAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindPlugin, SyncID: "plg-bad", Payload: secretPayload,
		}, nil)
		require.ErrorIs(t, err, syncwire.ErrPayloadCredential)
		assert.NotContains(t, err.Error(), "TOP_SECRET_BOT_TOKEN")
	})

	t.Run("下行同 key 已有同步插件时接管更新；已有仅此设备插件时不覆盖", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		validPayload := mustJSON(t, syncwire.PluginPayload{
			Key: "github-mcp", Name: "GitHub", Enabled: true,
			Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex},
			Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		})

		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-remote", gomock.Any()).Return(false, nil)
		syncstate_repo.RegisterSyncState(state)
		plugins := mock_plugin_repo.NewMockPluginRepo(ctrl)
		plugins.EXPECT().FindByKey(gomock.Any(), "github-mcp").Return(&plugin_entity.Plugin{
			ID: 15, Key: "github-mcp", LocalOnly: false, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-old"},
		}, nil)
		var updated *plugin_entity.Plugin
		plugins.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *plugin_entity.Plugin) error {
			updated = p
			return nil
		})
		plugin_repo.RegisterPlugin(plugins)

		require.NoError(t, pluginAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindPlugin, SyncID: "plg-remote", Payload: validPayload,
		}, nil))
		require.NotNil(t, updated)
		assert.Equal(t, int64(15), updated.ID)
		assert.Equal(t, "plg-remote", updated.SyncID)

		// 若本机占着该 key 的是仅此设备插件，拒绝覆盖。
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindPlugin, "plg-remote-2", gomock.Any()).Return(false, nil)
		plugins.EXPECT().FindByKey(gomock.Any(), "github-mcp").Return(&plugin_entity.Plugin{
			ID: 16, Key: "github-mcp", LocalOnly: true, LocalDir: "/local/gh",
		}, nil)
		err := pluginAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindPlugin, SyncID: "plg-remote-2", Payload: validPayload,
		}, nil)
		require.Error(t, err)
	})
}

// ── 网页应用 ────────────────────────────────────────────────────────────────

func TestWebAppAdapter_RoundTripSizeGuardAndRemove(t *testing.T) {
	t.Run("上行与下行正常往返并过守卫", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
		state.EXPECT().FindRow(gomock.Any(), syncwire.KindWebApp, "wa-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*app_entity.WebApp) = app_entity.WebApp{
					ID: 4, Name: "ROI Calc", Icon: "chart", HTML: "<div>hi</div>",
					OriginConversationID: "conv-1", Status: consts.ACTIVE, Updatetime: 2000,
					SyncMeta: syncmeta_entity.SyncMeta{SyncID: "wa-1"},
				}
				return true, nil
			})
		syncstate_repo.RegisterSyncState(state)

		out, err := webAppAdapter{}.load(context.Background(), "wa-1")
		require.NoError(t, err)
		require.NotNil(t, out)
		assert.NoError(t, syncwire.GuardPayload(syncwire.KindWebApp, out.Payload))

		state.EXPECT().FindRow(gomock.Any(), syncwire.KindWebApp, "wa-1", gomock.Any()).Return(false, nil)
		apps := mock_app_repo.NewMockWebAppRepo(ctrl)
		var created *app_entity.WebApp
		apps.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, w *app_entity.WebApp) error {
			created = w
			return nil
		})
		app_repo.RegisterWebApp(apps)

		require.NoError(t, webAppAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindWebApp, SyncID: "wa-1", Payload: out.Payload,
		}, nil))
		require.NotNil(t, created)
		assert.Equal(t, "ROI Calc", created.Name)
		assert.Equal(t, "<div>hi</div>", created.HTML)
		assert.Equal(t, "conv-1", created.OriginConversationID)

		state.EXPECT().FindRow(gomock.Any(), syncwire.KindWebApp, "wa-1", gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, dest any) (bool, error) {
				*dest.(*app_entity.WebApp) = app_entity.WebApp{ID: 4, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "wa-1"}}
				return true, nil
			})
		apps.EXPECT().Delete(gomock.Any(), int64(4)).Return(nil)
		require.NoError(t, webAppAdapter{}.remove(context.Background(), &inbound{SyncID: "wa-1", DeletedAt: 9}))
	})

	t.Run("超过 1 MiB 的网页应用在下行被守卫拒绝", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		app_repo.RegisterWebApp(mock_app_repo.NewMockWebAppRepo(ctrl))
		big := mustJSON(t, syncwire.WebAppPayload{
			Name: "Huge", HTML: strings.Repeat("x", syncwire.MaxWebAppHTMLBytes+1),
		})
		err := webAppAdapter{}.apply(context.Background(), &inbound{
			Kind: syncwire.KindWebApp, SyncID: "wa-big", Payload: big,
		}, nil)
		require.ErrorIs(t, err, syncwire.ErrPayloadWebAppHTMLTooLarge)
	})
}

// ── Agent ui_enabled 双向同步 ───────────────────────────────────────────────

func TestAgentAdapter_UIEnabledRoundTripAndMissingDefaultsTrue(t *testing.T) {
	t.Run("上行按实值导出 ui_enabled", func(t *testing.T) {
		for _, enabled := range []bool{true, false} {
			ctrl := gomock.NewController(t)
			state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
			state.EXPECT().FindRow(gomock.Any(), syncwire.KindAgent, "agent-1", gomock.Any()).DoAndReturn(
				func(_ context.Context, _, _ string, dest any) (bool, error) {
					*dest.(*agent_entity.Agent) = agent_entity.Agent{
						ID: 5, Name: "Ava", MemoryEnabled: true, UIEnabled: enabled,
						SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-1"},
					}
					return true, nil
				})
			syncstate_repo.RegisterSyncState(state)

			out, err := (&agentAdapter{}).load(context.Background(), "agent-1")
			require.NoError(t, err)
			var p syncwire.AgentPayload
			require.NoError(t, json.Unmarshal(out.Payload, &p))
			require.NotNil(t, p.UIEnabled)
			assert.Equal(t, enabled, *p.UIEnabled)
		}
	})

	t.Run("下行缺省 ui_enabled 按 true 落地，显式 false 按 false 落地", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			payload string
			want    bool
		}{
			{"missing defaults true", `{"name":"Ava","memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`, true},
			{"explicit false", `{"name":"Ava","memory_enabled":true,"ui_enabled":false,"engine":{"exec_constraint":{"mode":"any"}}}`, false},
			{"explicit true", `{"name":"Ava","memory_enabled":true,"ui_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
				state.EXPECT().FindRow(gomock.Any(), syncwire.KindAgent, "agent-1", gomock.Any()).Return(false, nil)
				syncstate_repo.RegisterSyncState(state)
				agents := mock_agent_repo.NewMockAgentRepo(ctrl)
				var created *agent_entity.Agent
				agents.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a *agent_entity.Agent) error {
					a.ID = 8
					created = a
					return nil
				})
				agents.EXPECT().UpdateEngineSettings(gomock.Any(), gomock.Any()).Return(nil)
				agent_repo.RegisterAgent(agents)

				require.NoError(t, (&agentAdapter{}).apply(context.Background(), &inbound{
					SyncID: "agent-1", Payload: []byte(tc.payload),
				}, map[string]int64{}))
				require.NotNil(t, created)
				assert.Equal(t, tc.want, created.UIEnabled)
			})
		}
	})
}
