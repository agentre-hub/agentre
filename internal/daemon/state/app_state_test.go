package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
)

// Given agentred 持久化设备本地应用记录、应用密钥与专用身份会话归属，
// When  写入、重载、登出与切换账号，
// Then  LastPort/Config/AppSecrets 跨重启保留；登出与换号时应用记录与 appSecrets 保留，
// 仅清空应用的 AgentAccess 授权并丢弃 pluginSecrets 与 extSessions。
func TestState_AppsAndAppSecrets_LifecycleAndLogout(t *testing.T) {
	dir := t.TempDir()
	st, err := Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.Save())

	rec := apphost.Record{
		ID:        "demo-app",
		Source:    "https://example.com/index.json",
		Dir:       "/tmp/demo",
		Managed:   true,
		Name:      "Demo App",
		Autostart: true,
		Config:    map[string]string{"MODE": "fast"},
		AgentAccess: apphost.AgentAccess{
			Enabled:      true,
			AgentSyncIDs: []string{"agent-1", "agent-2"},
			DeniedUntil:  999,
			Decided:      true,
		},
		LastPort:  18432,
		CreatedAt: 1700000000000,
	}
	require.NoError(t, st.SaveApp(rec))
	require.NoError(t, st.SetAppSecret("demo-app", "API_KEY", "app-secret-1"))
	require.NoError(t, st.SetPluginSecret("plg-1", "BOT_TOKEN", "plugin-secret-1"))
	require.NoError(t, st.RecordExtSession("conv-1", ExtSessionOwner{
		SubjectKind: "app",
		SubjectID:   "demo-app",
		CreatedAt:   1700000000100,
	}))

	// 持久化重载后 LastPort、AgentAccess、AppSecrets、ExtSessions 全部完好
	reloaded, err := Load(dir)
	require.NoError(t, err)
	apps := reloaded.AppsList()
	require.Len(t, apps, 1)
	assert.Equal(t, 18432, apps[0].LastPort)
	assert.Equal(t, "fast", apps[0].Config["MODE"])
	assert.True(t, apps[0].AgentAccess.Enabled)
	assert.Equal(t, []string{"agent-1", "agent-2"}, apps[0].AgentAccess.AgentSyncIDs)

	sec, ok := reloaded.AppSecret("demo-app", "API_KEY")
	assert.True(t, ok)
	assert.Equal(t, "app-secret-1", sec)
	assert.Equal(t, []string{"API_KEY"}, reloaded.AppSecretKeys("demo-app"))

	owner, ok := reloaded.ExtSessionOwner("conv-1")
	assert.True(t, ok)
	assert.Equal(t, "app", owner.SubjectKind)
	assert.Equal(t, "demo-app", owner.SubjectID)

	// Logout：保留应用记录（含 LastPort 与 Config）和 appSecrets，清空 AgentAccess、pluginSecrets、extSessions
	st.Logout()
	require.NoError(t, st.Save())

	afterLogout := st.AppsList()
	require.Len(t, afterLogout, 1)
	assert.Equal(t, 18432, afterLogout[0].LastPort)
	assert.Equal(t, "fast", afterLogout[0].Config["MODE"])
	assert.False(t, afterLogout[0].AgentAccess.Enabled)
	assert.Empty(t, afterLogout[0].AgentAccess.AgentSyncIDs)
	assert.Zero(t, afterLogout[0].AgentAccess.DeniedUntil)
	assert.False(t, afterLogout[0].AgentAccess.Decided)

	sec, ok = st.AppSecret("demo-app", "API_KEY")
	assert.True(t, ok)
	assert.Equal(t, "app-secret-1", sec)

	_, ok = st.PluginSecret("plg-1", "BOT_TOKEN")
	assert.False(t, ok)
	_, ok = st.ExtSessionOwner("conv-1")
	assert.False(t, ok)
}

func TestState_Apps_AccountSwitchClearsGrantsAndKeepsAppSecrets(t *testing.T) {
	dir := t.TempDir()
	st, err := Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", AccountCredential{DeviceID: 1, AccessToken: "tok-1"})
	require.NoError(t, st.SaveApp(apphost.Record{
		ID:          "demo-app",
		Name:        "Demo",
		LastPort:    19000,
		AgentAccess: apphost.AgentAccess{Enabled: true, AgentSyncIDs: []string{"agent-a"}, Decided: true},
	}))
	require.NoError(t, st.SetAppSecret("demo-app", "TOKEN", "keep-me"))
	require.NoError(t, st.RecordExtSession("conv-a", ExtSessionOwner{SubjectKind: "app", SubjectID: "demo-app", CreatedAt: 1}))

	// 换到另一个账号：清空应用授权与会话归属，保留应用本体与 appSecrets
	st.Login("acc-2", AccountCredential{DeviceID: 2, AccessToken: "tok-2"})
	require.NoError(t, st.Save())

	apps := st.AppsList()
	require.Len(t, apps, 1)
	assert.Equal(t, 19000, apps[0].LastPort)
	assert.False(t, apps[0].AgentAccess.Enabled)
	assert.Empty(t, apps[0].AgentAccess.AgentSyncIDs)

	sec, ok := st.AppSecret("demo-app", "TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "keep-me", sec)
	_, ok = st.ExtSessionOwner("conv-a")
	assert.False(t, ok)
}
