package app_svc_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
)

// fakeForwarder 记下应用入口被怎么打开、怎么关掉。
type fakeForwarder struct {
	mu     sync.Mutex
	opened []app_svc.AppForward
	closed []string
}

func (f *fakeForwarder) OpenApp(_ context.Context, forward app_svc.AppForward) (app_svc.AppEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, forward)
	return app_svc.AppEntry{URL: "http://app-x.localhost:20001/__agentre/open?ticket=t", OpenID: "open-1"}, nil
}

func (f *fakeForwarder) CloseApp(deviceFingerprint, appID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, deviceFingerprint+"/"+appID)
}

func (f *fakeForwarder) takeClosed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.closed
	f.closed = nil
	return out
}

// Given 本机运行着一个应用,When 打开它,Then 地址来自本机入口,不是应用自己的端口,结果里也不出现那个端口;
// 停止、重启、删除都会关掉入口。
func TestOpenApp_LocalAppsGoThroughTheForwardEntry(t *testing.T) {
	ctx := context.Background()
	svc := newTestAppService(t, app_svc.Deps{})
	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{
		Path: writeHelperProgramAppDir(t, "vnc", "VNC", "serve", false, ""),
	})
	require.NoError(t, err)

	_, err = svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeBrowser)
	require.Error(t, err, "入口没接上时必须失败,不能退回应用自己的端口")

	forwarder := &fakeForwarder{}
	svc.SetAppForwarder(forwarder)
	opened, err := svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeBrowser)
	require.NoError(t, err)
	assert.Equal(t, "http://app-x.localhost:20001/__agentre/open?ticket=t", opened.URL)
	require.Len(t, forwarder.opened, 1)
	got := forwarder.opened[0]
	assert.Equal(t, "open-1", opened.OpenID)
	require.NotNil(t, got.SameProcess)
	sameProcess := got.SameProcess
	assert.True(t, sameProcess())
	got.SameProcess = nil
	assert.NotZero(t, got.MappingID)
	assert.Equal(t, app_svc.AppForward{
		AppID: "vnc", DeviceFingerprint: "sha256:self-desktop", Local: true, MappingID: got.MappingID, Path: "/",
	}, got)
	_, err = svc.OpenApp(ctx, "vnc", "", "")
	assert.Equal(t, app_svc.ReasonInvalidParams, app_svc.ReasonCodeOf(err))
	running, ok := svc.RunningApp("vnc")
	require.True(t, ok)
	raw, err := json.Marshal(opened)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), strconv.Itoa(running.Port))

	_, err = svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeEmbed)
	require.NoError(t, err)
	assert.True(t, forwarder.opened[1].Embedded)
	_, err = svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeBrowserLoopback)
	require.NoError(t, err)
	assert.True(t, forwarder.opened[2].Loopback)
	assert.False(t, forwarder.opened[2].Embedded)

	forwarder.takeClosed()
	for _, action := range []string{"restart", "stop"} {
		_, err = svc.ControlApp(ctx, "vnc", "", action)
		require.NoError(t, err)
		assert.Contains(t, forwarder.takeClosed(), "sha256:self-desktop/vnc", action)
		assert.False(t, sameProcess(), action)
	}
	require.NoError(t, svc.DeleteApp(ctx, "vnc", ""))
	assert.Contains(t, forwarder.takeClosed(), "sha256:self-desktop/vnc", "delete")
}

// Given 本机应用经本机入口打开,When 浏览器换到会话后访问,Then 请求经设备侧同一份闸门到达应用;应用停止后到不了。
func TestServeLocalForward_ReachesTheRunningAppOnly(t *testing.T) {
	ctx := context.Background()
	svc := newTestAppService(t, app_svc.Deps{})
	listeners := portforward.NewListeners(localDevice{svc})
	t.Cleanup(listeners.CloseAll)
	svc.SetAppForwarder(listenerForwarder{listeners})
	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{
		Path: writeHelperProgramAppDir(t, "vnc", "VNC", "serve", false, ""),
	})
	require.NoError(t, err)
	opened, err := svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeBrowser)
	require.NoError(t, err)

	// 两次请求都直接拨环回地址:测试机不一定解析得了 *.localhost。
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(addr)
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
	}}}
	entered, err := client.Get(opened.URL)
	require.NoError(t, err)
	_ = entered.Body.Close()
	require.Equal(t, http.StatusOK, entered.StatusCode)
	at, err := url.Parse(opened.URL)
	require.NoError(t, err)
	get := func() (int, string) {
		request, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+at.Host+"/", nil)
		require.NoError(t, rerr)
		for _, cookie := range entered.Cookies() {
			request.AddCookie(cookie)
		}
		response, rerr := client.Do(request)
		require.NoError(t, rerr)
		defer func() { _ = response.Body.Close() }()
		body, rerr := io.ReadAll(response.Body)
		require.NoError(t, rerr)
		return response.StatusCode, string(body)
	}
	status, body := get()
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "ok:serve", body)

	_, err = svc.ControlApp(ctx, "vnc", "", "stop")
	require.NoError(t, err)
	status, body = get()
	assert.Equal(t, http.StatusForbidden, status)
	assert.NotContains(t, body, "ok:")
	status, _ = get()
	assert.Equal(t, http.StatusForbidden, status)
}

type localDevice struct{ svc *app_svc.Service }

func (d localDevice) Borrow(context.Context, int64) (portforward.DeviceConn, error) {
	return portforward.NewLocalConn(d.svc.ServeLocalForward), nil
}

// listenerForwarder 刻意不实现关闭:停掉的应用打不开,不能只靠入口关得及时。
type listenerForwarder struct{ listeners *portforward.Listeners }

func (f listenerForwarder) OpenApp(ctx context.Context, forward app_svc.AppForward) (app_svc.AppEntry, error) {
	address, err := f.listeners.OpenApp(ctx, portforward.AppTarget{
		Target: portforward.Target{DeviceID: 1, MappingID: strconv.FormatInt(forward.MappingID, 10)},
		Key:    forward.DeviceFingerprint + "/" + forward.AppID, Path: forward.Path,
	})
	return app_svc.AppEntry{URL: address}, err
}
func (f listenerForwarder) CloseApp(string, string) {}
