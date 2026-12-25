package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type stubAppSvc struct {
	app_svc.AppSvc
	listCalled    bool
	closedCalled  bool
	shareErr      error
	installCalled bool
	lastInstall   app_svc.InstallMarketAppInput
	logText       string
	deviceKinds   map[string]string
	localServed   atomic.Int32
}

func (s *stubAppSvc) DeviceKind(_ context.Context, fp string) string {
	if s.deviceKinds != nil {
		if k, ok := s.deviceKinds[fp]; ok && k != "" {
			return k
		}
	}
	return string(dispatch.KindDesktop)
}

func (s *stubAppSvc) ListApps(context.Context) ([]app_svc.AppView, error) {
	s.listCalled = true
	return []app_svc.AppView{{ID: "app-1", Name: "Board", Kind: "program", State: "running"}}, nil
}

func (s *stubAppSvc) GetAppLog(context.Context, string, string) (string, error) {
	return s.logText, nil
}

func (s *stubAppSvc) UpdateAppShare(context.Context, string, string, app_svc.AppShareUpdateInput) (*app_svc.AppShareView, error) {
	if s.shareErr != nil {
		return nil, s.shareErr
	}
	return &app_svc.AppShareView{Enabled: true, URL: "https://s-1.apps.test"}, nil
}

func (s *stubAppSvc) InstallFromMarket(_ context.Context, input app_svc.InstallMarketAppInput) (*app_svc.AppView, error) {
	s.installCalled = true
	s.lastInstall = input
	return &app_svc.AppView{ID: input.AppID, Name: "Installed", Kind: input.Kind, State: "running"}, nil
}

func (s *stubAppSvc) Close(context.Context) error {
	s.closedCalled = true
	return nil
}

func TestAppBindings_DelegateAndPreserveErrorReason(t *testing.T) {
	prev := app_svc.App()
	stub := &stubAppSvc{
		shareErr: app_svc.ErrShareNotLoggedIn,
		logText:  "boot ok\nlistening",
	}
	app_svc.RegisterApp(stub)
	t.Cleanup(func() { app_svc.RegisterApp(prev) })

	a := NewApp()
	a.ctx = context.Background()

	list, err := a.ListApps()
	require.NoError(t, err)
	assert.True(t, stub.listCalled)
	require.Len(t, list, 1)
	assert.Equal(t, "app-1", list[0].ID)

	logText, err := a.GetAppLog("app-1", "sha256:self")
	require.NoError(t, err)
	assert.Equal(t, "boot ok\nlistening", logText)

	// 错误跨 Wails 桥必须携带稳定前缀与 reasonCode。
	_, err = a.UpdateAppShare("app-1", "", app_svc.AppShareUpdateInput{Enabled: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), AppErrorPrefix+app_svc.ReasonShareNotLoggedIn)
}

func TestInstallFromMarket_RoutesAppKindToAppSvc(t *testing.T) {
	prevApp := app_svc.App()
	stub := &stubAppSvc{}
	app_svc.RegisterApp(stub)
	t.Cleanup(func() { app_svc.RegisterApp(prevApp) })

	a := NewApp()
	a.ctx = context.Background()

	res, err := a.InstallFromMarket(plugin_svc.InstallMarketInput{
		Item: plugin_svc.MarketCatalogItemView{
			ID:      "status-board",
			Kind:    "app",
			Key:     "status-board",
			AppKind: "program",
			SourceSpec: plugin_svc.PluginOriginView{
				Type: "git",
				URL:  "https://github.com/agentre-hub/extensions",
				Path: "apps/status-board",
			},
		},
		DeviceFingerprint: "sha256:box-1",
	})
	require.NoError(t, err)
	assert.True(t, stub.installCalled)
	assert.Equal(t, "status-board", res.AppID)
	assert.Equal(t, "sha256:box-1", stub.lastInstall.DeviceFingerprint)
	assert.Equal(t, "program", stub.lastInstall.Kind)
}

func (s *stubAppSvc) ServeLocalForward(*protorpc.Conn) { s.localServed.Add(1) }

func openAppEntry(t *testing.T, a *App, forward app_svc.AppForward) (address, host string) {
	t.Helper()
	entry, err := appForwarder{a}.OpenApp(context.Background(), forward)
	require.NoError(t, err)
	assert.NotEmpty(t, entry.OpenID)
	parsed, err := url.Parse(entry.URL)
	require.NoError(t, err)
	assert.NotEmpty(t, parsed.Query().Get("ticket"))
	return "http://127.0.0.1:" + parsed.Port(), parsed.Port()
}

// Given 本机、配对设备上的应用各一个,When 打开它们,Then 都得到自己的应用入口,重复打开还是同一个入口;
// 关掉一个不影响另一个,也不影响同一台设备上的手动转发;退出时全部关掉。
func TestAppForwarder_OpensAndClosesEachAppsOwnEntry(t *testing.T) {
	prev := app_svc.App()
	stub := &stubAppSvc{}
	app_svc.RegisterApp(stub)
	t.Cleanup(func() { app_svc.RegisterApp(prev) })
	a := NewApp()
	a.ctx = context.Background()
	a.portForwards = portforward.NewListeners(&stubDevices{})
	t.Cleanup(func() { a.portForwards.CloseAll(); a.closeAllAppForwards() })

	local := app_svc.AppForward{AppID: "vnc", DeviceFingerprint: "sha256:self", Local: true, MappingID: 42, Path: "/"}
	paired := app_svc.AppForward{AppID: "vnc", DeviceFingerprint: "sha256:box-1", RemoteDeviceID: 7, MappingID: 42, Path: "/"}
	localAddress, localHost := openAppEntry(t, a, local)
	pairedAddress, pairedHost := openAppEntry(t, a, paired)
	assert.EqualValues(t, 1, stub.localServed.Load())
	assert.NotEqual(t, localHost, pairedHost)
	_, again := openAppEntry(t, a, local)
	assert.Equal(t, localHost, again)
	manual, err := a.PortForwardOpen("7", "11")
	require.NoError(t, err)
	_, err = a.PortForwardOpen("7", "42")
	require.Error(t, err, "应用映射不能当手动映射打开")

	appForwarder{a}.CloseApp("sha256:box-1", "vnc")
	requireListenerGone(t, pairedAddress)
	assert.True(t, listenerAlive(t, localAddress))
	assert.True(t, listenerAlive(t, manual))
	appForwarder{a}.CloseApp("sha256:box-1", "never-opened")

	a.closeAllAppForwards()
	requireListenerGone(t, localAddress)
}

// 浏览器带着票据到了入口,前端就收到这次打开的编号;事件里没有地址。
func TestAppForwarder_ReportsWhenTheEntryIsReached(t *testing.T) {
	prev := app_svc.App()
	app_svc.RegisterApp(&stubAppSvc{})
	t.Cleanup(func() { app_svc.RegisterApp(prev) })
	a := NewApp()
	a.ctx = context.Background()
	type event struct {
		name string
		data []any
	}
	events := make(chan event, 4)
	a.emit = func(_ context.Context, name string, data ...any) { events <- event{name, data} }
	t.Cleanup(a.closeAllAppForwards)

	entry, err := appForwarder{a}.OpenApp(context.Background(), app_svc.AppForward{
		AppID: "vnc", DeviceFingerprint: "sha256:self", Local: true, MappingID: 42, Path: "/", Loopback: true,
	})
	require.NoError(t, err)
	assert.Empty(t, events)
	response, err := http.Get(entry.URL)
	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	select {
	case got := <-events:
		assert.Equal(t, app_svc.AppEntryOpenedEvent, got.name)
		assert.Equal(t, []any{map[string]any{"openId": entry.OpenID}}, got.data)
	case <-time.After(3 * time.Second):
		t.Fatal("没有收到入口已打开的事件")
	}
}

func TestAppCleanupResources_ClosesAppService(t *testing.T) {
	prev := app_svc.App()
	stub := &stubAppSvc{}
	app_svc.RegisterApp(stub)
	t.Cleanup(func() { app_svc.RegisterApp(prev) })

	a := NewApp()
	a.cleanupResources(context.Background())
	assert.True(t, stub.closedCalled, "桌面端清理资源时必须优雅关闭应用服务")
}

type fakeRelayServer struct {
	server_svc.ServerSvc
	daemonDialed  []devicefp.Carrier
	desktopDialed []devicefp.Carrier
}

func (f *fakeRelayServer) DialDaemonRelay(_ context.Context, target devicefp.Carrier, _ devicefp.Initiator) (client.ProtobufConnection, error) {
	f.daemonDialed = append(f.daemonDialed, target)
	return nil, errors.New("dialed daemon")
}

func (f *fakeRelayServer) DialDesktopRelay(_ context.Context, target devicefp.Carrier, _ devicefp.Initiator) (client.ProtobufConnection, error) {
	f.desktopDialed = append(f.desktopDialed, target)
	return nil, errors.New("dialed desktop")
}

type fakeRemoteDeviceSvc struct {
	remote_device_svc.RemoteDeviceSvc
	selfFP devicefp.Carrier
}

func (f *fakeRemoteDeviceSvc) DeviceFingerprint() (devicefp.Carrier, error) {
	return f.selfFP, nil
}

// Defect L: An account-only agentred device must use DialDaemonRelay, while a desktop device uses DialDesktopRelay.
func TestDefectL_RelayAppForwardUsesDaemonRelayForAccountAgentred(t *testing.T) {
	prevApp := app_svc.App()
	prevSrv := server_svc.Server()
	prevRD := remote_device_svc.Default()
	t.Cleanup(func() {
		app_svc.RegisterApp(prevApp)
		server_svc.SetDefault(prevSrv)
		remote_device_svc.SetDefault(prevRD)
	})

	stubApp := &stubAppSvc{
		deviceKinds: map[string]string{
			"sha256:acct-agentred": string(dispatch.KindAgentred),
			"sha256:acct-desktop":  string(dispatch.KindDesktop),
		},
	}
	app_svc.RegisterApp(stubApp)
	srv := &fakeRelayServer{}
	server_svc.SetDefault(srv)
	remote_device_svc.SetDefault(&fakeRemoteDeviceSvc{selfFP: "sha256:self"})

	_, err := (relayDesktopForwardDevices{fingerprint: "sha256:acct-agentred"}).Borrow(context.Background(), 1)
	require.Error(t, err)
	assert.Equal(t, []devicefp.Carrier{"sha256:acct-agentred"}, srv.daemonDialed, "account-only agentred must use DialDaemonRelay")
	assert.Empty(t, srv.desktopDialed)

	_, err = (relayDesktopForwardDevices{fingerprint: "sha256:acct-desktop"}).Borrow(context.Background(), 1)
	require.Error(t, err)
	assert.Equal(t, []devicefp.Carrier{"sha256:acct-desktop"}, srv.desktopDialed, "desktop peer must use DialDesktopRelay")
}
