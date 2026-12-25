package plugin_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 新版本的界面新增接管内容、动作与网站，When 列给更新确认框，
// Then 各归各的类别，不混进权限。
func TestConvertDiffChanges_GivenUIAdditions_ThenEachKeepsItsOwnCategory(t *testing.T) {
	got := convertDiffChanges([]syncwire.PluginChange{
		{Kind: syncwire.PluginChangeClaimAdded, Target: "tag:quill"},
		{Kind: syncwire.PluginChangeActionAdded, Target: "message"},
		{Kind: syncwire.PluginChangeUIDomainAdded, Target: "https://tiles.example.com"},
	})
	assert.Equal(t, []PluginUpdateDiffChange{
		{Kind: "claim", Action: "added", Label: "tag:quill"},
		{Kind: "action", Action: "added", Label: "message"},
		{Kind: "domain", Action: "added", Label: "https://tiles.example.com"},
	}, got)
}
