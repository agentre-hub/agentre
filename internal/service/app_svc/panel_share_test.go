package app_svc_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// declareInManifest 往应用目录的 app.json 里写入几个顶层字段；值为 nil 时删掉那个字段。
func declareInManifest(t *testing.T, dir string, fields map[string]any) {
	t.Helper()
	path := filepath.Join(dir, "app.json")
	raw, err := os.ReadFile(path) //nolint:gosec // 测试自己写出的临时目录。
	require.NoError(t, err)
	manifest := map[string]any{}
	require.NoError(t, json.Unmarshal(raw, &manifest))
	for k, v := range fields {
		if v == nil {
			delete(manifest, k)
			continue
		}
		manifest[k] = v
	}
	raw, err = json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o644))
}

var (
	desktopPanelManifest = map[string]any{
		"panel":     map[string]any{"defaultSlot": "bottomRight", "follow": false, "permissions": []string{"clipboard-read", "fullscreen"}},
		"shareable": false,
	}
	desktopPanel = syncwire.AppPanel{DefaultSlot: "bottomRight", Permissions: []string{"clipboard-read", "fullscreen"}}
)

// Given 网页应用的清单，When 登记、再次登记、或由 agent 直接新建，Then 视图里的面板与可否分享
// 始终是清单此刻写的；没有清单的用默认值。
func TestAppViews_WebAppCarriesPanelAndShareable(t *testing.T) {
	ctx := context.Background()
	svc := newTestAppService(t, app_svc.Deps{})

	made, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{Name: "Calc", HTML: "<p/>"})
	require.NoError(t, err)
	assert.Equal(t, syncwire.DefaultAppPanel(), viewPanel(*made))
	assert.True(t, made.Shareable)

	dir := writeWebAppDir(t, "desk", "Desk", "<p/>")
	declareInManifest(t, dir, desktopPanelManifest)
	_, err = svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: dir})
	require.NoError(t, err)
	got, err := svc.GetApp(ctx, "desk", "")
	require.NoError(t, err)
	assert.Equal(t, desktopPanel, viewPanel(*got))
	assert.False(t, got.Shareable)

	declareInManifest(t, dir, map[string]any{"panel": nil, "shareable": nil})
	_, err = svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: dir})
	require.NoError(t, err)
	got, err = svc.GetApp(ctx, "desk", "")
	require.NoError(t, err)
	assert.Equal(t, syncwire.DefaultAppPanel(), viewPanel(*got))
	assert.True(t, got.Shareable)
}

// Given 声明了面板的程序应用，When 装在本机、装在别的设备、或经设备协议把网页应用装到这台桌面端，
// Then 三条路上的视图与设备情况都带着清单的值。
func TestAppViews_ProgramAndRemoteAppsCarryPanelAndShareable(t *testing.T) {
	ctx := context.Background()
	appDir := writeHelperProgramAppDir(t, "vnc", "VNC", "serve", false, "")
	declareInManifest(t, appDir, desktopPanelManifest)

	host := newTestAppService(t, app_svc.Deps{Store: pluginstore.New(t.TempDir())})
	local, err := host.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)
	assert.Equal(t, desktopPanel, viewPanel(*local))
	assert.False(t, local.Shareable)
	facts := host.DeviceFactsApps(ctx)
	require.Len(t, facts, 1)
	assert.Equal(t, desktopPanel, facts[0].Panel)
	assert.False(t, facts[0].Shareable)

	const fp = "sha256:other"
	viewer := newTestAppService(t, app_svc.Deps{
		Dialer: newAppPortDialer(fp, host),
		RemoteDevices: stubRemoteDevices{selfFP: "sha256:self", devices: []*app_svc.RemoteDeviceSummary{
			{ID: 7, Name: "Other", DaemonFingerprint: fp, Online: true},
		}},
	})
	remote, err := viewer.GetApp(ctx, "vnc", fp)
	require.NoError(t, err)
	require.NotNil(t, remote)
	assert.Equal(t, desktopPanel, viewPanel(*remote))
	assert.False(t, remote.Shareable)

	webDir := writeWebAppDir(t, "desk", "Desk", "<p/>")
	declareInManifest(t, webDir, desktopPanelManifest)
	installed, err := viewer.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir, DeviceFingerprint: fp})
	require.NoError(t, err)
	assert.Equal(t, desktopPanel, viewPanel(*installed))
	assert.False(t, installed.Shareable)
}

// Given 清单写了 shareable:false 的应用，When 开启分享、换地址或更新分享内容，Then 一律以同一个
// 原因码拒绝，而且不会先去动 server；已有的分享不再显示成有效，仍然可以关掉。
func TestAppShare_NotShareableAppIsRefused(t *testing.T) {
	ctx := context.Background()
	client := newFakeShareClient()
	svc := newTestAppService(t, app_svc.Deps{ShareClient: client})

	appDir := writeHelperProgramAppDir(t, "vnc", "VNC", "serve", false, "")
	declareInManifest(t, appDir, map[string]any{"shareable": false, "usesAgents": false})
	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)
	webDir := writeWebAppDir(t, "desk", "Desk", "<p/>")
	declareInManifest(t, webDir, map[string]any{"shareable": false})
	_, err = svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)

	refused := func(err error) {
		t.Helper()
		assert.Equal(t, app_svc.ReasonShareNotAllowed, app_svc.ReasonCodeOf(err))
	}
	for _, id := range []string{"vnc", "desk"} {
		_, err = svc.UpdateAppShare(ctx, id, "", app_svc.AppShareUpdateInput{Enabled: true, VisitorRiskAcknowledged: true})
		refused(err)
	}
	assert.Empty(t, client.shares)

	client.shares[1] = server_svc.AppShare{ID: 1, Kind: "program", Ref: "vnc", DeviceFingerprint: "sha256:self-desktop", Status: "on", URL: "https://old.apps.test"}
	client.shares[2] = server_svc.AppShare{ID: 2, Kind: "web", Ref: "desk", Status: "on", URL: "https://old-web.apps.test"}
	for _, id := range []string{"vnc", "desk"} {
		view, err := svc.GetAppShare(ctx, id, "")
		require.NoError(t, err)
		assert.False(t, view.Enabled)
		assert.Empty(t, view.URL)
		_, err = svc.UpdateAppShare(ctx, id, "", app_svc.AppShareUpdateInput{Enabled: true, VisitorRiskAcknowledged: true})
		refused(err)
		_, err = svc.RotateAppShare(ctx, id, "")
		refused(err)
	}
	_, err = svc.RefreshWebAppShare(ctx, "desk")
	refused(err)
	assert.Equal(t, "https://old.apps.test", client.shares[1].URL)
	assert.Empty(t, client.lastHTML)

	closed, err := svc.UpdateAppShare(ctx, "vnc", "", app_svc.AppShareUpdateInput{Enabled: false})
	require.NoError(t, err)
	assert.False(t, closed.Enabled)
	assert.Equal(t, "off", client.shares[1].Status)
}

func viewPanel(v app_svc.AppView) syncwire.AppPanel {
	return syncwire.AppPanel(v.Panel)
}

// newAppPortDialer 把 fp 接到另一个桌面端实例的入站应用端口上，走真实的 RPC 编解码。
func newAppPortDialer(fp string, host *app_svc.Service) pluginrpc.Dialer {
	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LIST), func() *agentrewire.AppListRequest { return &agentrewire.AppListRequest{} }, host.InboundAppPort().List)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL), func() *agentrewire.AppInstallRequest { return &agentrewire.AppInstallRequest{} }, host.InboundAppPort().Install)
	return newRegistryDialer(fp, reg)
}
