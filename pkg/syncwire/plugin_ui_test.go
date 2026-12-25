package syncwire_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func samplePluginUI() *syncwire.PluginManifestUI {
	return &syncwire.PluginManifestUI{
		API:   1,
		Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: strings.Repeat("a", 64), Size: 120},
		Assets: []syncwire.PluginUIFile{
			{Path: "api_key", SHA256: strings.Repeat("b", 64), Size: 7},
			{Path: "ui/engine.js", SHA256: strings.Repeat("c", 64), Size: 2048},
		},
		Claims: []syncwire.PluginUIClaim{
			{Placement: syncwire.PluginUIPlacementTag, Name: "quill"},
			{Placement: syncwire.PluginUIPlacementFence, Name: "sketchlang"},
		},
		Actions:               []string{syncwire.PluginUIActionMessage, syncwire.PluginUIActionOpenLink},
		Domains:               []string{"https://tiles.example.com"},
		UnsupportedPlacements: []string{"sidebar"},
	}
}

const samplePluginUIJSON = `{"api":1,"entry":{"path":"ui/index.html","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":120},` +
	`"assets":[{"path":"api_key","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","size":7},` +
	`{"path":"ui/engine.js","sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","size":2048}],` +
	`"claims":[{"placement":"tag","name":"quill"},{"placement":"fence","name":"sketchlang"}],` +
	`"actions":["message","open-link"],"domains":["https://tiles.example.com"],"unsupported_placements":["sidebar"]}`

// Given 带界面的插件定义（附带文件恰好与守卫里的敏感键同名），When 编成同步载荷，
// Then 键名逐字、往返无损且过得了载荷守卫。
func TestPluginManifestUI_GivenASyncedPlugin_ThenItRoundTripsAndPassesTheGuard(t *testing.T) {
	sent := syncwire.PluginPayload{Key: "quill", Name: "Quill", Manifest: syncwire.PluginManifest{UI: samplePluginUI()}}
	raw, err := json.Marshal(sent)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"manifest":{"ui":`+samplePluginUIJSON+`}`)
	require.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, raw))

	var got syncwire.PluginPayload
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, sent, got)

	raw, err = json.Marshal(syncwire.PluginManifest{})
	require.NoError(t, err)
	assert.Equal(t, `{}`, string(raw), "没有界面的插件在线上没有 ui 键")
}

func TestPluginManifestUI_Files_ListTheEntryBeforeTheAssets(t *testing.T) {
	files := samplePluginUI().Files()
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	assert.Equal(t, []string{"ui/index.html", "api_key", "ui/engine.js"}, paths)

	var none *syncwire.PluginManifestUI
	assert.Empty(t, none.Files())
}

func TestPluginManifestUI_Clone_SharesNothingWithTheOriginal(t *testing.T) {
	original := samplePluginUI()
	cloned := original.Clone()
	require.Equal(t, original, cloned)

	cloned.Assets[0].Path = "x"
	cloned.Claims[0].Name = "x"
	cloned.Actions[0] = "x"
	cloned.Domains[0] = "x"
	cloned.UnsupportedPlacements[0] = "x"
	assert.Equal(t, samplePluginUI(), original)

	var none *syncwire.PluginManifestUI
	assert.Nil(t, none.Clone())
}

// 是否支持由读到清单的那一端按自己的版本判断，不是清单里的一个字段。
func TestPluginManifestUI_APISupported_ComparesWithThisBuild(t *testing.T) {
	ui := samplePluginUI()
	ui.API = syncwire.PluginUIAPIVersion
	assert.True(t, ui.APISupported())
	ui.API = syncwire.PluginUIAPIVersion + 1
	assert.False(t, ui.APISupported())
}

func TestPluginUIContract_PathsAndCodesAreTheWireLiterals(t *testing.T) {
	assert.Equal(t, "/v1/plugins/preview", syncwire.PathPluginPreview)
	assert.Equal(t, "/v1/plugins/install", syncwire.PathPluginInstall)
	assert.Equal(t, "/v1/plugins/enable", syncwire.PathPluginEnable)
	assert.Equal(t, "/v1/plugins/ui", syncwire.PathPluginUIs)
	assert.Equal(t, "/v1/plugins/files/:sha256", syncwire.PathPluginFile)
	assert.Equal(t, "/v1/plugins/files/ab12", syncwire.PluginFilePath("ab12"))
	assert.Equal(t, "/v1/plugins/files/..%2Fui", syncwire.PluginFilePath("../ui"))

	assert.Equal(t,
		[]int{31603, 31604, 31605, 31606, 31607, 31608, 31609},
		[]int{
			syncwire.CodePluginSourceRefused, syncwire.CodePluginSourceUnavailable, syncwire.CodePluginSourceTooLarge,
			syncwire.CodePluginChecksumMismatch, syncwire.CodePluginManifestInvalid, syncwire.CodePluginPreviewStale,
			syncwire.CodePluginStorageFull,
		})
}

// Given 安装、启用与登记的每个消息，When 填满后编解码，Then 键名逐字且往返无损；
// 零值编出来的键就是对端一定读得到的那些。
func TestPluginUIContract_MessagesRoundTripWithContractKeys(t *testing.T) {
	source := syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: "https://example.com/quill.git", Commit: "deadbeef"}
	takeovers := []syncwire.PluginTakeover{{
		SyncID: "plg-2", Name: "Other", Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: "quill"}},
	}}
	files := []syncwire.PluginUIFile{{Path: "ui/index.html", SHA256: "aa", Size: 1}}
	const (
		sourceJSON    = `{"type":"git","url":"https://example.com/quill.git","commit":"deadbeef"}`
		takeoversJSON = `[{"sync_id":"plg-2","name":"Other","claims":[{"placement":"tag","name":"quill"}]}]`
		filesJSON     = `[{"path":"ui/index.html","sha256":"aa","size":1}]`
	)
	cases := []struct {
		name               string
		full               any
		fullJSON, zeroJSON string
	}{
		{
			name:     "preview request",
			full:     syncwire.PluginPreviewRequest{SyncID: "plg-1", Key: "quill", Source: source},
			fullJSON: `{"sync_id":"plg-1","key":"quill","source":` + sourceJSON + `}`,
			zeroJSON: `{"source":{"type":""}}`,
		},
		{
			name: "preview",
			full: syncwire.PluginPreview{
				Key: "quill", Name: "Quill", Version: "1.0.0", Description: "d", Icon: "data:x", Source: source,
				Manifest:  syncwire.PluginManifest{DisplayName: "Quill"},
				Changes:   []syncwire.PluginChange{{Kind: syncwire.PluginChangeClaimAdded, Target: "tag:quill", Old: "o", New: "n"}},
				Takeovers: takeovers,
			},
			fullJSON: `{"key":"quill","name":"Quill","version":"1.0.0","description":"d","icon":"data:x","source":` + sourceJSON + `,` +
				`"manifest":{"display_name":"Quill"},"changes":[{"kind":"claim_added","target":"tag:quill","old":"o","new":"n"}],` +
				`"takeovers":` + takeoversJSON + `}`,
			zeroJSON: `{"key":"","name":"","version":"","source":{"type":""},"manifest":{}}`,
		},
		{
			name: "install request",
			full: syncwire.PluginInstallRequest{
				SyncID: "plg-1", Key: "quill", Source: source, Files: files,
				Placement: &syncwire.PluginPlacement{Mode: "session"}, Disabled: true, ClaimedAt: 9,
			},
			fullJSON: `{"sync_id":"plg-1","key":"quill","source":` + sourceJSON + `,"files":` + filesJSON + `,` +
				`"placement":{"mode":"session"},"disabled":true,"claimed_at":9}`,
			zeroJSON: `{"key":"","source":{"type":""}}`,
		},
		{
			name: "install result",
			full: syncwire.PluginInstallResult{
				SyncID: "plg-1", Version: 7, Payload: &syncwire.PluginPayload{Key: "quill", ClaimedAt: 9},
			},
			fullJSON: `{"sync_id":"plg-1","version":7,"payload":{"key":"quill","name":"","enabled":false,"claimed_at":9,"source":{"type":""},` +
				`"manifest":{},"placement":{"mode":""}}}`,
			zeroJSON: `{}`,
		},
		{
			name:     "enable request",
			full:     syncwire.PluginEnableRequest{SyncID: "plg-1"},
			fullJSON: `{"sync_id":"plg-1"}`,
			zeroJSON: `{"sync_id":""}`,
		},
		{
			name:     "enable result",
			full:     syncwire.PluginEnableResult{Version: 8},
			fullJSON: `{"version":8}`,
			zeroJSON: `{}`,
		},
		{
			name: "enabled UI plugins",
			full: syncwire.PluginUIList{Plugins: []syncwire.EnabledPluginUI{{
				SyncID: "plg-1", Key: "quill", Name: "Quill", Version: "1.0.0", UI: *samplePluginUI(), Config: map[string]string{"REGION": "eu"},
			}}},
			fullJSON: `{"plugins":[{"sync_id":"plg-1","key":"quill","name":"Quill","version":"1.0.0","ui":` + samplePluginUIJSON +
				`,"config":{"REGION":"eu"}}]}`,
			zeroJSON: `{"plugins":null}`,
		},
		{
			name:     "manifest problem",
			full:     syncwire.PluginManifestProblem{Path: "plugin.json", Field: "ui.claims[0].name", Detail: "Quill"},
			fullJSON: `{"path":"plugin.json","field":"ui.claims[0].name","detail":"Quill"}`,
			zeroJSON: `{}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := json.Marshal(c.full)
			require.NoError(t, err)
			assert.Equal(t, c.fullJSON, string(raw))

			got := reflect.New(reflect.TypeOf(c.full))
			require.NoError(t, json.Unmarshal(raw, got.Interface()))
			assert.Equal(t, c.full, got.Elem().Interface())

			raw, err = json.Marshal(reflect.Zero(reflect.TypeOf(c.full)).Interface())
			require.NoError(t, err)
			assert.Equal(t, c.zeroJSON, string(raw))
		})
	}
}

// binding 标签是 server 拒绝缺字段请求的唯一依据：没有它，缺字段会以空串进到下载与落库。
func TestPluginUIContract_RequestsDeclareTheirRequiredFields(t *testing.T) {
	required := func(typ reflect.Type) []string {
		var out []string
		for i := range typ.NumField() {
			f := typ.Field(i)
			if strings.HasPrefix(f.Tag.Get("binding"), "required") {
				out = append(out, strings.Split(f.Tag.Get("json"), ",")[0])
			}
		}
		return out
	}
	assert.Equal(t, []string{"source"}, required(reflect.TypeFor[syncwire.PluginPreviewRequest]()))
	assert.Equal(t, []string{"key", "source"}, required(reflect.TypeFor[syncwire.PluginInstallRequest]()))
	assert.Equal(t, []string{"sync_id"}, required(reflect.TypeFor[syncwire.PluginEnableRequest]()))
}

// ── 每一种内容由谁显示 ───────────────────────────────────────────────────────

var (
	claimQuill  = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}
	claimSketch = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementFence, Name: "sketch"}
)

func holder(syncID string, claimedAt int64, claims ...syncwire.PluginUIClaim) syncwire.PluginUIHolder {
	return syncwire.PluginUIHolder{SyncID: syncID, ClaimedAt: claimedAt, UI: &syncwire.PluginManifestUI{
		API: syncwire.PluginUIAPIVersion, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"}, Claims: claims,
	}}
}

func nameOf(syncID string) string { return "name of " + syncID }

func TestResolvePluginUIOwners_EachClaimGoesToTheLatestChoice(t *testing.T) {
	preinstalled := holder("a", 0, claimQuill, claimSketch)
	newer := holder("b", 5, claimSketch)
	upper := holder("c", 9, syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementFence, Name: "SKETCH"})
	tooNew := holder("d", 99, claimQuill)
	tooNew.UI.API = syncwire.PluginUIAPIVersion + 1
	noFile := holder("e", 99, claimQuill)
	noFile.UI.Entry.SHA256 = ""
	directory := holder("z", 1, claimSketch)
	directory.Local = true

	for name, c := range map[string]struct {
		holders       []syncwire.PluginUIHolder
		quill, sketch string
	}{
		"只接走自己声明的那一项":   {[]syncwire.PluginUIHolder{preinstalled, newer}, "a", "b"},
		"不随列出的次序变化":     {[]syncwire.PluginUIHolder{newer, preinstalled}, "a", "b"},
		"接走的不在了就还回来":    {[]syncwire.PluginUIHolder{preinstalled}, "a", "a"},
		"最近选择的在前，不分大小写": {[]syncwire.PluginUIHolder{preinstalled, newer, upper}, "a", "c"},
		"时间相同按同步标识":     {[]syncwire.PluginUIHolder{holder("y", 5, claimSketch), newer}, "", "b"},
		"界面运行不了的不参与":    {[]syncwire.PluginUIHolder{preinstalled, tooNew, noFile, {SyncID: "f", ClaimedAt: 99}}, "a", "a"},
		"本机目录的总是优先":     {[]syncwire.PluginUIHolder{preinstalled, upper, directory}, "a", "z"},
	} {
		t.Run(name, func(t *testing.T) {
			owners := syncwire.ResolvePluginUIOwners(c.holders)
			assert.Equal(t, c.quill, owners.Of(claimQuill))
			assert.Equal(t, c.sketch, owners.Of(claimSketch))
		})
	}

	owners := syncwire.ResolvePluginUIOwners([]syncwire.PluginUIHolder{preinstalled, newer})
	assert.Equal(t, []syncwire.PluginUIClaim{claimQuill}, owners.Shown("a", preinstalled.UI.Claims))
	assert.Equal(t, []syncwire.PluginTakeover{{SyncID: "b", Name: "name of b", Claims: []syncwire.PluginUIClaim{claimSketch}}},
		owners.ShownByOthers("a", preinstalled.UI.Claims, nameOf))
	assert.Empty(t, owners.ShownByOthers("b", newer.UI.Claims, nameOf))
}

func TestPluginUITakeovers_ListOnlyWhatChangesHands(t *testing.T) {
	both := holder("a", 5, claimQuill, claimSketch)
	assert.Equal(t, []syncwire.PluginTakeover{{SyncID: "a", Name: "name of a", Claims: []syncwire.PluginUIClaim{claimSketch}}},
		syncwire.PluginUITakeovers([]syncwire.PluginUIHolder{both}, holder("n", 6, claimSketch), nameOf))

	// 更新不改变选择的时间：新版本多接管的内容由更晚选择的插件显示着时，仍归那一个。
	older := holder("n", 1, claimQuill)
	assert.Empty(t, syncwire.PluginUITakeovers([]syncwire.PluginUIHolder{both, older}, holder("n", 1, claimQuill, claimSketch), nameOf))
	assert.Empty(t, syncwire.PluginUITakeovers([]syncwire.PluginUIHolder{both}, syncwire.PluginUIHolder{SyncID: "n", ClaimedAt: 9}, nameOf))
}

func TestNextPluginClaimedAt_IsLaterThanEveryEarlierChoice(t *testing.T) {
	assert.Equal(t, int64(100), syncwire.NextPluginClaimedAt(100, []syncwire.PluginUIHolder{holder("a", 5)}))
	assert.Equal(t, int64(201), syncwire.NextPluginClaimedAt(100, []syncwire.PluginUIHolder{holder("a", 200), holder("b", 5)}))
}
