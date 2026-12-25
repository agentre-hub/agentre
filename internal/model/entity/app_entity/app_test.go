package app_entity_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestWebApp_Check(t *testing.T) {
	t.Run("合法网页应用通过校验", func(t *testing.T) {
		w := &app_entity.WebApp{
			Name:                 "Budget Calc",
			Icon:                 "chart",
			HTML:                 "<div>ok</div>",
			OriginConversationID: "conv-1",
		}
		assert.NoError(t, w.Check())
	})

	t.Run("空名称被拒绝", func(t *testing.T) {
		w := &app_entity.WebApp{Name: "   ", HTML: "<div>ok</div>"}
		assert.ErrorIs(t, w.Check(), app_entity.ErrInvalidName)
	})

	t.Run("超过 1 MiB 上限的 HTML 被拒绝且恰好 1 MiB 放行", func(t *testing.T) {
		exact := &app_entity.WebApp{
			Name: "Exact",
			HTML: strings.Repeat("a", syncwire.MaxWebAppHTMLBytes),
		}
		assert.NoError(t, exact.Check())

		over := &app_entity.WebApp{
			Name: "TooBig",
			HTML: strings.Repeat("a", syncwire.MaxWebAppHTMLBytes+1),
		}
		assert.ErrorIs(t, over.Check(), app_entity.ErrHTMLTooLarge)
	})
}

func TestWebApp_Panel(t *testing.T) {
	w := &app_entity.WebApp{Name: "Desk"}
	got, err := w.GetPanel()
	require.NoError(t, err)
	assert.Equal(t, syncwire.DefaultAppPanel(), got)

	want := syncwire.AppPanel{DefaultSlot: "bottomRight", Permissions: []string{"fullscreen"}}
	require.NoError(t, w.SetPanel(want))
	got, err = w.GetPanel()
	require.NoError(t, err)
	assert.Equal(t, want, got)

	w.PanelJSON = "{"
	_, err = w.GetPanel()
	assert.ErrorIs(t, err, app_entity.ErrInvalidJSON)
	assert.ErrorIs(t, w.Check(), app_entity.ErrInvalidJSON)
}

func TestDeviceApp_CheckAndTypedAccessors(t *testing.T) {
	t.Run("本机应用结构化字段往返与校验", func(t *testing.T) {
		d := &app_entity.DeviceApp{
			AppID:        "status-panel",
			Name:         "Status Panel",
			Description:  "Monitor URLs",
			Version:      "0.1.0",
			Kind:         syncwire.AppKindProgram,
			State:        syncwire.AppStateStopped,
			Source:       "index",
			Dir:          "/Users/demo/.agentre/apps/status-panel",
			Managed:      true,
			Autostart:    true,
			UsesAgents:   true,
			VisitorAware: true,
			Entry:        "/",
		}
		require.NoError(t, d.SetSourceRef(app_entity.DeviceAppSource{
			Type:   "index",
			URL:    "https://example.com/index.json",
			SHA256: "abc123",
		}))
		require.NoError(t, d.SetConfig(map[string]string{"INTERVAL": "60"}))
		require.NoError(t, d.SetAgentAccess(app_entity.DeviceAppAgentAccess{
			Enabled:      true,
			AgentSyncIDs: []string{"agent-1", "agent-2"},
			Decided:      true,
			DeniedUntil:  1700000086400,
		}))
		require.NoError(t, d.Check())

		src, err := d.GetSourceRef()
		require.NoError(t, err)
		assert.Equal(t, "index", src.Type)
		assert.Equal(t, "abc123", src.SHA256)

		cfg, err := d.GetConfig()
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"INTERVAL": "60"}, cfg)

		access, err := d.GetAgentAccess()
		require.NoError(t, err)
		assert.True(t, access.Enabled)
		assert.Equal(t, []string{"agent-1", "agent-2"}, access.AgentSyncIDs)
		assert.True(t, access.Decided)
		assert.Equal(t, int64(1700000086400), access.DeniedUntil)

		changed, err := d.RemoveAgentSyncID("agent-1")
		require.NoError(t, err)
		assert.True(t, changed)
		access, err = d.GetAgentAccess()
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-2"}, access.AgentSyncIDs)
	})

	t.Run("非法字段与密钥入库被拒绝", func(t *testing.T) {
		assert.ErrorIs(t, (&app_entity.DeviceApp{Name: "A", Kind: syncwire.AppKindProgram}).Check(), app_entity.ErrInvalidAppID)
		assert.ErrorIs(t, (&app_entity.DeviceApp{AppID: "a", Name: " ", Kind: syncwire.AppKindProgram}).Check(), app_entity.ErrInvalidName)
		assert.ErrorIs(t, (&app_entity.DeviceApp{AppID: "a", Name: "A", Kind: "unknown"}).Check(), app_entity.ErrInvalidKind)

		d := &app_entity.DeviceApp{AppID: "a", Name: "A", Kind: syncwire.AppKindProgram}
		require.NoError(t, d.SetConfig(map[string]string{"API_TOKEN": "super-secret-value"}))
		err := d.CheckConfigSecrets(map[string]bool{"API_TOKEN": true})
		require.ErrorIs(t, err, app_entity.ErrSecretInConfig)
		assert.NotContains(t, err.Error(), "super-secret-value")
	})
}

func TestAppSession_Check(t *testing.T) {
	t.Run("合法应用与插件会话关联通过校验", func(t *testing.T) {
		s1 := &app_entity.AppSession{
			ConversationID: "conv-1",
			SubjectKind:    app_entity.SubjectKindApp,
			SubjectID:      "status-panel",
			Kind:           app_entity.SessionKindStarted,
			CreatedAt:      1700000000000,
		}
		assert.NoError(t, s1.Check())

		s2 := &app_entity.AppSession{
			ConversationID: "conv-1",
			SubjectKind:    app_entity.SubjectKindPlugin,
			SubjectID:      "plugin-sync-1",
			Kind:           app_entity.SessionKindNotified,
			Person:         "tg-42",
			CreatedAt:      1700000000000,
		}
		assert.NoError(t, s2.Check())
	})

	t.Run("非法关联记录被拒绝", func(t *testing.T) {
		assert.ErrorIs(t, (&app_entity.AppSession{
			SubjectKind: app_entity.SubjectKindApp, SubjectID: "a", Kind: app_entity.SessionKindStarted,
		}).Check(), app_entity.ErrInvalidConversationID)
		assert.ErrorIs(t, (&app_entity.AppSession{
			ConversationID: "c", SubjectKind: "other", SubjectID: "a", Kind: app_entity.SessionKindStarted,
		}).Check(), app_entity.ErrInvalidSubject)
		assert.ErrorIs(t, (&app_entity.AppSession{
			ConversationID: "c", SubjectKind: app_entity.SubjectKindApp, SubjectID: "", Kind: app_entity.SessionKindStarted,
		}).Check(), app_entity.ErrInvalidSubject)
		assert.ErrorIs(t, (&app_entity.AppSession{
			ConversationID: "c", SubjectKind: app_entity.SubjectKindApp, SubjectID: "a", Kind: "watched",
		}).Check(), app_entity.ErrInvalidSessionKind)
	})
}
