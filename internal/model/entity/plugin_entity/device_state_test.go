package plugin_entity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func granting(t *testing.T, auto bool, agents ...string) *plugin_entity.Plugin {
	t.Helper()
	p := &plugin_entity.Plugin{AutoGrant: auto}
	if auto {
		require.NoError(t, p.SetExcludedAgentSyncIDs(agents))
	} else {
		require.NoError(t, p.SetAgentSyncIDs(agents))
	}
	return p
}

// Given 账号里的一份与本机的一份，When 合并可用设置，Then 本机能用的继续能用、不能用的不变成能用，
// 账号原有 agent 的设置只听用户明确的选择，已经不存在的 agent 不出现。
func TestPlugin_MergeAvailability(t *testing.T) {
	// here 由这台设备带进账号，there 是账号原有的。
	live, brought := []string{"here", "there"}, []string{"here"}
	for _, tc := range []struct {
		name           string
		account, local *plugin_entity.Plugin
		usable         []string
		changed        bool
	}{
		{"both choose one by one", granting(t, false, "there"), granting(t, false, "here"), []string{"here", "there"}, true},
		{"already usable in the account", granting(t, false, "here"), granting(t, false, "here"), []string{"here"}, false},
		{"unusable here does not become usable", granting(t, true), granting(t, false), []string{"there"}, true},
		{"unchecked here stays unchecked", granting(t, true), granting(t, true, "here"), []string{"there"}, true},
		{"unchecked here applies to the account's own agents", granting(t, true), granting(t, true, "there"), []string{"here"}, true},
		{"excluded in the account but usable here", granting(t, true, "here"), granting(t, true), []string{"here", "there"}, true},
		{"the account's own exclusion stands", granting(t, true, "there"), granting(t, true), []string{"here"}, false},
		{"only this device grants by itself", granting(t, false), granting(t, true), []string{"here"}, true},
		{"a grant in the account is not revoked", granting(t, false, "here"), granting(t, false), []string{"here"}, false},
		{"an agent that no longer exists", granting(t, false), granting(t, false, "gone"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auto := tc.account.AutoGrant
			changed, err := tc.account.MergeAvailability(tc.local, live, brought)
			require.NoError(t, err)
			assert.Equal(t, tc.changed, changed)
			assert.Equal(t, auto, tc.account.AutoGrant, "the account's switch is never flipped")

			agents, err := tc.account.GetAgentSyncIDs()
			require.NoError(t, err)
			excluded, err := tc.account.GetExcludedAgentSyncIDs()
			require.NoError(t, err)
			var usable []string
			for _, id := range live {
				if syncwire.IsPluginGrantedToAgent(auto, agents, excluded, id) {
					usable = append(usable, id)
				}
			}
			assert.Equal(t, tc.usable, usable)
			assert.NotContains(t, append(agents, excluded...), "gone")
		})
	}
}

func TestSameOrigin(t *testing.T) {
	git := plugin_entity.Source{Type: syncwire.PluginSourceGit, URL: "https://github.com/acme/quill", Commit: "a", Path: "plugins/quill"}
	for _, tc := range []struct {
		name  string
		other plugin_entity.Source
		same  bool
	}{
		{"another version", plugin_entity.Source{Type: git.Type, URL: git.URL, Commit: "b", Path: git.Path}, true},
		{"spelled differently", plugin_entity.Source{Type: git.Type, URL: "https://GitHub.com/acme/quill.git/", Path: "/plugins/quill/"}, true},
		{"another path", plugin_entity.Source{Type: git.Type, URL: git.URL, Path: "plugins/other"}, false},
		{"another repository", plugin_entity.Source{Type: git.Type, URL: "https://github.com/acme/Quill", Path: git.Path}, false},
		{"another type", plugin_entity.Source{Type: syncwire.PluginSourceIndex, URL: git.URL, Path: git.Path}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.same, plugin_entity.SameOrigin(git, tc.other))
		})
	}
}

// Given 带界面的插件的几种归属，Then 只有这台设备自己的、账号还不认识的那些等着并入账号。
func TestPlugin_AwaitsAccount(t *testing.T) {
	ui := func(account, version int64, source string) *plugin_entity.Plugin {
		p := &plugin_entity.Plugin{}
		p.SyncAccountID, p.SyncVersion = account, version
		require.NoError(t, p.SetSource(plugin_entity.Source{Type: source}))
		require.NoError(t, p.SetManifest(plugin_entity.Manifest{UI: &syncwire.PluginManifestUI{}}))
		return p
	}
	git := syncwire.PluginSourceGit
	assert.True(t, ui(0, 0, git).AwaitsAccount(7), "installed while signed out")
	assert.True(t, ui(7, 0, git).AwaitsAccount(7), "the server was rebuilt")
	assert.False(t, ui(7, 3, git).AwaitsAccount(7), "already in the account")
	assert.False(t, ui(8, 0, git).AwaitsAccount(7), "another account's")
	assert.False(t, ui(0, 0, plugin_entity.SourceDirectory).AwaitsAccount(7), "a directory plugin")

	plain := &plugin_entity.Plugin{}
	require.NoError(t, plain.SetSource(plugin_entity.Source{Type: git}))
	assert.False(t, plain.AwaitsAccount(7), "no interface")

	assert.True(t, ui(0, 0, git).OnlyOnDevice())
	assert.False(t, ui(7, 0, git).OnlyOnDevice())
	assert.True(t, ui(7, 3, git).InAccount(7))
	assert.False(t, ui(7, 3, git).InAccount(0))
}
