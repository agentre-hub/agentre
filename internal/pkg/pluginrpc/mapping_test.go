package pluginrpc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestMapping_PluginStatusRoundTripAndNoSecrets(t *testing.T) {
	t.Parallel()

	st := pluginhost.Status{
		SyncID:        "plug-1",
		Key:           "github",
		Version:       "1.2.3",
		State:         pluginhost.StateReady,
		Reason:        "",
		MissingConfig: []string{"ORG"},
		SecretsSet:    []string{"TOKEN", "WEBHOOK_SECRET"},
		Account:       "octocat",
		Tools: []pluginhost.Tool{
			{Name: "list_issues", Title: "List Issues", Description: "List repo issues", ReadOnly: true, Hidden: false},
			{Name: "agentre_events", Hidden: true},
			{Name: "watch", HoldOpen: true},
		},
	}

	syncPlug := pluginrpc.PluginStatusToSync(st)
	assert.Equal(t, "plug-1", syncPlug.SyncID)
	assert.Equal(t, "github", syncPlug.Key)
	assert.Equal(t, "1.2.3", syncPlug.Version)
	assert.Equal(t, syncwire.PluginStateReady, syncPlug.State)
	assert.Equal(t, []string{"ORG"}, syncPlug.MissingConfig)
	assert.Equal(t, []string{"TOKEN", "WEBHOOK_SECRET"}, syncPlug.SecretsSet)
	assert.Equal(t, "octocat", syncPlug.Account)
	require.Len(t, syncPlug.Tools, 3)
	assert.True(t, syncPlug.Tools[0].ReadOnly)
	assert.True(t, syncPlug.Tools[1].Hidden)
	assert.False(t, syncPlug.Tools[1].HoldOpen)
	assert.True(t, syncPlug.Tools[2].HoldOpen)

	pb := pluginrpc.PluginStatusToProto(st)
	roundTripped := pluginrpc.DevicePluginFromProto(pb)
	assert.Equal(t, syncPlug, roundTripped)

	// 确认拷贝独立，外部修改不污染原状态。
	pb.SecretsSet[0] = "MUTATED"
	assert.Equal(t, "TOKEN", st.SecretsSet[0])
}

func TestMapping_AppRoundTripAndPendingFlag(t *testing.T) {
	t.Parallel()

	app := apphost.App{
		ID:           "calc",
		Name:         "Calculator",
		Description:  "Simple calc",
		Icon:         "data:image/svg+xml;base64,AA==",
		Version:      "0.1.0",
		Kind:         "program",
		State:        apphost.StateRunning,
		Reason:       "",
		Source:       "https://github.com/agentre-hub/extensions",
		Autostart:    true,
		UsesAgents:   true,
		VisitorAware: false,
		Entry:        "/ui",
		Panel:        syncwire.AppPanel{DefaultSlot: "rightBottom", Follow: true, Permissions: []string{"clipboard-read", "fullscreen"}},
		Shareable:    true,
		AgentAccess: apphost.AgentAccess{
			Enabled:      true,
			AgentSyncIDs: []string{"agent-1", "agent-2"},
		},
	}

	syncApp := pluginrpc.AppToSync(app, true)
	assert.Equal(t, "calc", syncApp.ID)
	assert.Equal(t, syncwire.AppStateRunning, syncApp.State)
	require.NotNil(t, syncApp.AgentAccess)
	assert.True(t, syncApp.AgentAccess.Enabled)
	assert.Equal(t, []string{"agent-1", "agent-2"}, syncApp.AgentAccess.AgentSyncIDs)
	assert.True(t, syncApp.AgentAccess.Pending)
	assert.Equal(t, app.Panel, syncApp.Panel)
	assert.True(t, syncApp.Shareable)

	pb := pluginrpc.AppToProto(app, true)
	roundTripped := pluginrpc.DeviceAppFromProto(pb)
	assert.Equal(t, syncApp, roundTripped)
}

func TestMapping_AppConfigFieldsAndNoSecretLeak(t *testing.T) {
	t.Parallel()

	app := apphost.App{
		ID:    "status-panel",
		Name:  "Status Panel",
		Icon:  "./icon.svg",
		Kind:  "program",
		State: apphost.StateRunning,
		ConfigSchema: []pluginspec.ConfigField{
			{
				Key:         "TITLE",
				Title:       "Title",
				Description: "Page title",
				Type:        "string",
				Default:     "Status",
				Required:    true,
			},
			{
				Key:     "MODE",
				Title:   "Mode",
				Type:    "select",
				Options: []string{"compact", "full"},
				Default: "compact",
			},
			{
				Key:      "API_KEY",
				Title:    "API Key",
				Type:     "string",
				Secret:   true,
				Required: true,
			},
		},
		// 即使普通配置 map 意外混入声明为 secret 的键，线上编码也必须剔除，绝不泄露密钥值。
		Config: map[string]string{
			"TITLE":   "My Panel",
			"API_KEY": "super-secret-value",
		},
		SecretsSet:    []string{"API_KEY"},
		MissingConfig: []string{"MODE"},
	}

	pb := pluginrpc.AppToProto(app, false)
	assert.Empty(t, pb.Icon, "raw relative icon path must not be sent on wire")
	require.Len(t, pb.ConfigFields, 3)
	assert.Equal(t, "TITLE", pb.ConfigFields[0].Key)
	assert.Equal(t, "Title", pb.ConfigFields[0].Title)
	assert.Equal(t, "Page title", pb.ConfigFields[0].Description)
	assert.Equal(t, "string", pb.ConfigFields[0].Type)
	assert.Equal(t, "Status", pb.ConfigFields[0].DefaultValue)
	assert.True(t, pb.ConfigFields[0].Required)
	assert.Equal(t, []string{"compact", "full"}, pb.ConfigFields[1].Options)
	assert.True(t, pb.ConfigFields[2].Secret)
	assert.Equal(t, map[string]string{"TITLE": "My Panel"}, pb.Config)
	assert.NotContains(t, pb.Config, "API_KEY", "secret value must never leak via config map")
	assert.Equal(t, []string{"API_KEY"}, pb.SecretsSet)
	assert.Equal(t, []string{"MODE"}, pb.MissingConfig)

	// DeviceFacts 路径（DeviceAppToProto）绝不携带配置声明、值或密钥键名。
	factsPB := pluginrpc.DeviceAppToProto(pluginrpc.AppToSync(app, false))
	assert.Empty(t, factsPB.ConfigFields)
	assert.Empty(t, factsPB.Config)
	assert.Empty(t, factsPB.SecretsSet)
	assert.Empty(t, factsPB.MissingConfig)
}

func TestMapping_StoreSourceAndOpenInfoAndBindAndEvents(t *testing.T) {
	t.Parallel()

	src := pluginstore.Source{
		Kind:    pluginstore.KindApp,
		Type:    pluginstore.SourceTypeIndex,
		URL:     "https://example.com/index.json",
		Ref:     "main",
		Commit:  "abc123",
		Path:    "apps/calc",
		Archive: "https://example.com/calc.tar.gz",
		SHA256:  "deadbeef",
	}
	pbSrc := pluginrpc.AppInstallSourceFromStore(src)
	gotSrc := pluginrpc.AppInstallSourceToStore(pbSrc)
	assert.Equal(t, src, gotSrc)

	openInfo := apphost.OpenInfo{MappingID: 7, LocalPort: 41234, Path: "/app"}
	assert.Equal(t, openInfo, pluginrpc.AppOpenInfoFromProto(pluginrpc.AppOpenInfoToProto(openInfo)))

	bind := extidentity.BindStatus{
		State:      extidentity.BindStateClaimed,
		ExternalID: "tg:123",
		Name:       "Alice",
	}
	assert.Equal(t, bind, pluginrpc.BindStatusFromProto(pluginrpc.BindStatusToProto(bind)))

	evs := []pluginhost.Event{
		{ID: "ev-1", Kind: "turn.ended", At: 1700000000000, Raw: []byte(`{"id":"ev-1","kind":"turn.ended"}`)},
	}
	pbEvs := pluginrpc.PluginEventsToProto(evs)
	gotEvs := pluginrpc.PluginEventsFromProto(pbEvs)
	require.Len(t, gotEvs, 1)
	assert.Equal(t, "ev-1", gotEvs[0].ID)
	assert.Equal(t, "turn.ended", gotEvs[0].Kind)
	assert.Equal(t, int64(1700000000000), gotEvs[0].At)
	assert.JSONEq(t, `{"id":"ev-1","kind":"turn.ended"}`, string(gotEvs[0].Raw))
}
