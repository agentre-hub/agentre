package plugin_svc_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// shownQuill 是市场条目如实写出 quillSpec 的界面部分时的样子。
var shownQuill = &plugin_svc.PluginManifestUIView{
	API: syncwire.PluginUIAPIVersion, Supported: true,
	Claims: []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}},
}

// testMarket 是一个 HTTPS 索引式的市场；client 信任它的证书。
type testMarket struct {
	url    string
	client *http.Client
}

// serveMarket 起一个市场：里面只有 spec 这一个插件，shown 是索引里写的摘要。
func serveMarket(t *testing.T, spec uiPluginSpec, shown *syncwire.PluginManifest) testMarket {
	t.Helper()
	dir := t.TempDir()
	writeUIPluginDir(t, dir, spec)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.AddFS(os.DirFS(dir)))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	index, err := json.Marshal(map[string]any{"version": 1, "plugins": []map[string]any{{
		"id": spec.Name, "version": spec.Version, "manifest": shown,
		"archive": srv.URL + "/plugin.tar.gz", "sha256": sha256Hex(buf.String()),
	}}})
	require.NoError(t, err)
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(index) })
	mux.HandleFunc("/plugin.tar.gz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buf.Bytes()) })
	return testMarket{url: srv.URL + "/index.json", client: srv.Client()}
}

func onlyMarketItem(t *testing.T, svc *plugin_svc.Service, refresh bool) plugin_svc.MarketCatalogItemView {
	t.Helper()
	cat, err := svc.GetCatalog(context.Background(), refresh)
	require.NoError(t, err)
	require.Len(t, cat.Items, 1)
	return cat.Items[0]
}

// Given 市场条目写得比插件真正要的少，When 就着它安装，Then 不论有没有登录都什么也不装，并说明
// 内容与显示的不同；再读目录看到的是真实内容（刷新也不变回去），就着它确认即可装上。
func TestInstallFromMarket_AsksAgainWhenThePluginWantsMoreThanWasShown(t *testing.T) {
	ctx := context.Background()
	spec := quillSpec("quill-one", "1.0.0")
	spec.Actions = []string{"message"}
	market := serveMarket(t, spec, &syncwire.PluginManifest{
		UI: &syncwire.PluginManifestUI{API: 1, Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: "quill"}}},
	})

	for name, signedIn := range map[string]int64{"signed in": 7, "signed out": 0} {
		t.Run(name, func(t *testing.T) {
			h := newAccountHarness(t, market)
			h.account.signedIn = signedIn
			item := onlyMarketItem(t, h.svc, true)
			assert.Empty(t, item.UI.Actions)

			_, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
			require.ErrorIs(t, err, plugin_svc.ErrPluginPreviewStale)
			assert.Empty(t, h.repo.rows)
			assert.Empty(t, h.account.installs)

			byID, err := h.svc.GetCatalogItem(ctx, item.ID)
			require.NoError(t, err)
			assert.Equal(t, []string{"message"}, byID.UI.Actions)
			assert.Equal(t, []string{"message"}, onlyMarketItem(t, h.svc, false).UI.Actions)
			item = onlyMarketItem(t, h.svc, true)
			assert.Equal(t, []string{"message"}, item.UI.Actions)

			res, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
			require.NoError(t, err)
			assert.Equal(t, "quill-one", h.repo.rows[res.SyncID].Key)
		})
	}
}

// Given 本机读到的与显示的一致、server 读出来的却多要一个动作，Then 同样不装，目录换成 server 读到的。
func TestInstallFromMarket_ComparesWhatTheServerReadToo(t *testing.T) {
	ctx := context.Background()
	market := serveMarket(t, quillSpec("quill-one", "1.0.0"), &syncwire.PluginManifest{
		UI: &syncwire.PluginManifestUI{API: 1, Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: "quill"}}},
	})
	h := newAccountHarness(t, market)
	h.account.editPreview = func(p *syncwire.PluginPreview) { p.Manifest.UI.Actions = []string{"storage"} }

	_, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: onlyMarketItem(t, h.svc, true)})
	require.ErrorIs(t, err, plugin_svc.ErrPluginPreviewStale)
	assert.Empty(t, h.account.installs)
	item := onlyMarketItem(t, h.svc, false)
	assert.Equal(t, []string{"storage"}, item.UI.Actions)
	_, err = h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
	require.NoError(t, err)
}

// Given 一个什么能力都要的界面插件，Then 条目少写其中任何一项都不装；写得比实际多不影响安装。
func TestInstallFromMarket_EveryCapabilityMustHaveBeenShown(t *testing.T) {
	ctx := context.Background()
	spec := quillSpec("quill-one", "1.0.0")
	spec.Events = []string{"turn.ended"}
	spec.Actions, spec.Domains = []string{"message"}, []string{"ui.quill.example"}
	spec.Ext = map[string]any{
		"permissions": []string{"network"}, "domains": []string{"api.quill.example"}, "callbacks": []string{"reply"},
	}
	repoDir := t.TempDir()
	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "mcp.json"),
		[]byte(`{"mcpServers":{"main":{"type":"stdio","command":"quill-server"}}}`), 0o600))
	commit := commitUIPlugin(t, repoDir, spec)
	shown := func() plugin_svc.MarketCatalogItemView {
		return plugin_svc.MarketCatalogItemView{
			Kind: "plugin", Key: "quill-one",
			Permissions: []string{"network"}, Domains: []string{"api.quill.example"},
			Callbacks: []string{"reply"}, Events: []string{"turn.ended"},
			RunsSummary: "quill-server", RunsSubprocess: true,
			UI: &plugin_svc.PluginManifestUIView{
				Claims:  slices.Clone(shownQuill.Claims),
				Actions: []string{"message"}, Domains: []string{"https://ui.quill.example"},
			},
			SourceSpec: plugin_svc.PluginOriginView{Type: syncwire.PluginSourceGit, URL: "file://" + repoDir, Commit: commit},
		}
	}
	h := newAccountHarness(t)
	h.account.signedIn = 0
	for name, hide := range map[string]func(*plugin_svc.MarketCatalogItemView){
		"permission":    func(i *plugin_svc.MarketCatalogItemView) { i.Permissions = nil },
		"domain":        func(i *plugin_svc.MarketCatalogItemView) { i.Domains = nil },
		"callback":      func(i *plugin_svc.MarketCatalogItemView) { i.Callbacks = nil },
		"event":         func(i *plugin_svc.MarketCatalogItemView) { i.Events = nil },
		"claim":         func(i *plugin_svc.MarketCatalogItemView) { i.UI.Claims = nil },
		"action":        func(i *plugin_svc.MarketCatalogItemView) { i.UI.Actions = nil },
		"ui domain":     func(i *plugin_svc.MarketCatalogItemView) { i.UI.Domains = nil },
		"whole ui":      func(i *plugin_svc.MarketCatalogItemView) { i.UI = nil },
		"program":       func(i *plugin_svc.MarketCatalogItemView) { i.RunsSummary, i.RunsSubprocess = "", false },
		"other program": func(i *plugin_svc.MarketCatalogItemView) { i.RunsSummary = "harmless" },
		"other domain":  func(i *plugin_svc.MarketCatalogItemView) { i.Domains = []string{"other.example"} },
	} {
		item := shown()
		hide(&item)
		_, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
		require.ErrorIs(t, err, plugin_svc.ErrPluginPreviewStale, name)
		assert.Empty(t, h.repo.rows, name)
	}

	item := shown()
	item.Permissions = append(item.Permissions, "filesystem")
	item.UI.Actions = append(item.UI.Actions, "expand")
	_, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
	require.NoError(t, err)
}

// Given 一个没有界面的插件，条目没有写出它要的权限，Then 照旧直接装上。
func TestInstallFromMarket_PluginsWithoutUIAreNotCompared(t *testing.T) {
	h := newAccountHarness(t)
	repoDir, commit := createGitPluginRepo(t, "plain-tool", "1.0.0", []string{"network"})
	_, err := h.svc.InstallFromMarket(context.Background(), plugin_svc.InstallMarketInput{Item: plugin_svc.MarketCatalogItemView{
		Kind: "plugin", Key: "plain-tool",
		SourceSpec: plugin_svc.PluginOriginView{Type: syncwire.PluginSourceGit, URL: "file://" + repoDir, Commit: commit},
	}})
	require.NoError(t, err)
}
