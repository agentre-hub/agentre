package app

import (
	"context"
	"errors"
	"strconv"
	"testing"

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

func TestOpenRemoteAppForward_ReusesExistingPortForwardListeners(t *testing.T) {
	a := NewApp()
	a.ctx = context.Background()
	devices := &stubDevices{}
	a.portForwards = portforward.NewListeners(devices)
	t.Cleanup(func() { a.portForwards.CloseAll() })

	url1, err := a.openRemoteAppForward(context.Background(), "sha256:box-1", 7, 42)
	require.NoError(t, err)
	assert.Contains(t, url1, "http://127.0.0.1:")

	// 再次打开同一映射复用同一条监听地址。
	url2, err := a.PortForwardOpen("7", strconv.Itoa(42))
	require.NoError(t, err)
	assert.Equal(t, url1, url2)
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
