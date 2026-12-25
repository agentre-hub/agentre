package pluginhost

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 只有清单、没有本地文件的定义带界面部分，When 转成插件表示，
// Then 界面声明完整保留，且不与清单共用切片。
func TestPluginFromManifest_GivenAUI_ThenKeepsAnIndependentCopy(t *testing.T) {
	manifest := &syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
		API:                   1,
		Entry:                 syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa", Size: 1},
		Assets:                []syncwire.PluginUIFile{{Path: "ui/engine.js", SHA256: "bb", Size: 2}},
		Claims:                []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
		Actions:               []string{syncwire.PluginUIActionMessage},
		Domains:               []string{"https://tiles.example.com"},
		UnsupportedPlacements: []string{"sidebar"},
	}}

	p := pluginFromManifest(Definition{Key: "quill", Manifest: manifest})
	require.NotNil(t, p)
	require.Equal(t, manifest.UI, p.Agentre.UI)

	p.Agentre.UI.Claims[0].Name = "tampered"
	assert.Equal(t, "quill", manifest.UI.Claims[0].Name)
}
