package portforward

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// fakeApps 是一台设备上正在运行的应用；replace 换进程。
type fakeApps struct {
	mu      sync.Mutex
	running map[string]apphost.RunningApp
}

func (f *fakeApps) lookup(appID string) (apphost.RunningApp, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	app, ok := f.running[appID]
	return app, ok
}

func (f *fakeApps) replace(appID string, app *apphost.RunningApp) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.running, appID)
	if app != nil {
		f.running[appID] = *app
	}
}

// recordingUpstream 是一个裸 TCP 服务：记下收到的全部字节，按请求头回一条应答。凭据的事只能在字节
// 层面断言——net/http 会替被测代码合并、规范化掉重复的头。
type recordingUpstream struct {
	port int
	mu   sync.Mutex
	got  strings.Builder
}

func newRecordingUpstream(t *testing.T, response string) *recordingUpstream {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	up := &recordingUpstream{port: listenerPort(t, listener.Addr().String())}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go up.serve(conn, response)
		}
	}()
	return up
}

func (u *recordingUpstream) serve(conn net.Conn, response string) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		u.record(line)
		if err != nil {
			return
		}
		if line == "\r\n" {
			break
		}
	}
	if !strings.Contains(u.seen(), "chunked") {
		_, _ = io.WriteString(conn, response)
		return
	}
	for !strings.HasSuffix(u.seen(), "\r\n0\r\n\r\n") {
		line, err := reader.ReadString('\n')
		u.record(line)
		if err != nil {
			return
		}
	}
	_, _ = io.WriteString(conn, response)
}

func (u *recordingUpstream) record(s string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.got.WriteString(s)
}

func (u *recordingUpstream) seen() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.got.String()
}

func running(port int, key string) apphost.RunningApp {
	return apphost.RunningApp{Port: port, Key: apphost.NewAccessKey(key)}
}

func ptr(app apphost.RunningApp) *apphost.RunningApp { return &app }

const okResponse = "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"

func appRow(id int64, appID string, enabled bool) *port_forward_entity.PortForward {
	return &port_forward_entity.PortForward{ID: id, Name: AppPortForwardName(appID), Target: AppTarget(appID), Enabled: enabled}
}

func headerValues(values ...string) *agentrewire.HeaderValues {
	return &agentrewire.HeaderValues{Values: values}
}

func openApp(t *testing.T, gate *Handlers, request *agentrewire.PortForwardOpenRequest) (*recorder, *Streams, error) {
	t.Helper()
	rec := newRecorder()
	streams := NewStreams(StreamOptions{Gate: gate, Notify: rec.notify})
	t.Cleanup(streams.CloseAll)
	_, err := streams.Open(context.Background(), request)
	return rec, streams, err
}

// forgedHeaders 是对端伪造凭据头的各种写法。
func forgedHeaders() map[string]*agentrewire.HeaderValues {
	return map[string]*agentrewire.HeaderValues{
		"X-Agentre-App-Access":  headerValues("forged-1", "forged-2"),
		"x-agentre-app-access":  headerValues("forged-3"),
		"X-AGENTRE-APP-ACCESS":  headerValues("forged-4"),
		"X_Agentre_App_Access":  headerValues("forged-5"),
		"x.agentre_app-access":  headerValues("forged-6"),
		"X-Agentre-App-Access ": headerValues("forged-7"),
		"X-Agentre-Visitor":     headerValues("visitor-1"),
		"X-Agentre-App-Accessx": headerValues("other-header"),
		"Trailer":               headerValues("X-Agentre-App-Access"),
	}
}

// Given 应用映射与一批伪造的凭据头，When 普通请求、带请求体的请求与 WebSocket 升级经它转发，Then
// 上游只看到一个凭据头、值是此刻进程的真凭据；访客头与别的头不动。
func TestStreamOpen_GivenAnApp_WhenForwarding_ThenOnlyTheRealAccessKeyArrives(t *testing.T) {
	for name, tc := range map[string]struct {
		method, response string
		hasBody          bool
		extra            map[string]*agentrewire.HeaderValues
	}{
		"plain":       {method: http.MethodGet, response: okResponse},
		"with a body": {method: http.MethodPost, response: okResponse, hasBody: true},
		"upgrade": {
			method: http.MethodGet, response: "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n",
			extra: map[string]*agentrewire.HeaderValues{
				"Connection": headerValues("X-Agentre-App-Access, Upgrade", "x_agentre_app_access"), "Upgrade": headerValues("websocket"),
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			up := newRecordingUpstream(t, tc.response)
			app := running(up.port, "real-key")
			app.Sharing = sharing(true) // 伪造的头里有访客标记
			apps := &fakeApps{running: map[string]apphost.RunningApp{"vnc": app}}
			gate := NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "vnc", true)), Dial: DialTarget, Apps: apps.lookup})
			headers := forgedHeaders()
			for k, v := range tc.extra {
				headers[k] = v
			}
			rec, streams, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{
				StreamId: "s1", MappingId: 5, Method: tc.method, Path: "/", Headers: headers, HasBody: tc.hasBody,
			})
			require.NoError(t, err)
			if tc.hasBody {
				streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 1, Data: []byte("0\r\nX-Agentre-App-Access: forged-8\r\n\r\n")})
				streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 2, Eof: true})
			}
			rec.waitClosed(t)

			head, body, _ := strings.Cut(up.seen(), "\r\n\r\n")
			assert.Equal(t, 1, strings.Count(head, "\r\nX-Agentre-App-Access: real-key"), head)
			assert.NotContains(t, head, "forged")
			assert.Contains(t, head, "X-Agentre-Visitor: visitor-1")
			assert.Contains(t, head, "X-Agentre-App-Accessx: other-header")
			assert.NotContains(t, head, "Trailer")
			if name == "upgrade" {
				assert.Contains(t, head, "\r\nConnection: Upgrade\r\n")
				assert.Equal(t, 1, strings.Count(head, "Connection:"))
			}
			if tc.hasBody {
				assert.True(t, strings.HasSuffix(body, "\r\n0\r\n\r\n"), "结束块后面没有 trailer: %q", body)
			}
			for _, event := range rec.snapshot() {
				assert.NotContains(t, fmt.Sprint(event), "real-key", "凭据不进发给对端的任何通知")
			}
		})
	}
}

// Given 同一个端口既有手动映射又有应用映射，When 分别打开，Then 两条都通，手动那条不带凭据、
// 伪造的也被去掉。
func TestStreamOpen_GivenAManualMappingOnTheAppsPort_WhenForwarding_ThenItCarriesNoAccessKey(t *testing.T) {
	up := newRecordingUpstream(t, okResponse)
	apps := &fakeApps{running: map[string]apphost.RunningApp{"vnc": running(up.port, "real-key")}}
	manual := &port_forward_entity.PortForward{ID: 9, Port: up.port, Name: "mine", Target: fmt.Sprintf("http://127.0.0.1:%d", up.port), Enabled: true}
	gate := NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "vnc", true), manual), Dial: DialTarget, Apps: apps.lookup})

	rec, _, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: 9, Headers: forgedHeaders()})
	require.NoError(t, err)
	rec.waitClosed(t)
	assert.NotContains(t, up.seen(), "X-Agentre-App-Access:")
	assert.NotContains(t, up.seen(), "forged")
	assert.NotContains(t, up.seen(), "real-key")
	assert.Contains(t, up.seen(), "X-Agentre-Visitor: visitor-1")

	rec, _, err = openApp(t, gate, &agentrewire.PortForwardOpenRequest{StreamId: "s2", MappingId: 5})
	require.NoError(t, err)
	rec.waitClosed(t)
	assert.Contains(t, up.seen(), "X-Agentre-App-Access: real-key")
}

// Given 应用没在运行、已停用、或这台设备没有应用宿主，When 打开它的映射，Then 不拨号就明确失败。
func TestDialDeclared_GivenAnAppWithoutAProcess_WhenOpening_ThenNothingIsDialed(t *testing.T) {
	dial := func(context.Context, Target) (net.Conn, error) {
		t.Error("不该拨号")
		return nil, io.EOF
	}
	none := (&fakeApps{}).lookup
	for name, tc := range map[string]struct {
		row  *port_forward_entity.PortForward
		apps AppLookup
		code int32
	}{
		"no process":  {appRow(5, "vnc", true), none, rpcerror.CodePortForwardNoListener},
		"no app host": {appRow(5, "vnc", true), nil, rpcerror.CodePortForwardNoListener},
		"stopped":     {appRow(5, "vnc", false), none, rpcerror.CodePortForwardDisabled},
	} {
		t.Run(name, func(t *testing.T) {
			gate := NewHandlers(Options{Repo: mappingsRepo(t, tc.row), Dial: dial, Apps: tc.apps})
			_, _, err := gate.DialDeclared(context.Background(), 5)
			var refused *rpcerror.Error
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, tc.code, refused.Code)
		})
	}
}

// Given 拨号期间应用换了进程或停掉，When 连接已经建立，Then 一个字节都不写就断开并报告失败：对面
// 可能是新进程，也可能是恰好占住端口的别的程序。
func TestStreamOpen_GivenTheAppChangesProcessWhileDialing_WhenOpening_ThenNoRequestIsSent(t *testing.T) {
	for name, nextKey := range map[string]string{"restarted": "new-key", "stopped": ""} {
		t.Run(name, func(t *testing.T) {
			up := newRecordingUpstream(t, okResponse)
			apps := &fakeApps{running: map[string]apphost.RunningApp{"vnc": running(up.port, "old-key")}}
			var next *apphost.RunningApp
			if nextKey != "" {
				next = ptr(running(up.port, nextKey))
			}
			gate := NewHandlers(Options{
				Repo: mappingsRepo(t, appRow(5, "vnc", true)), Apps: apps.lookup,
				Dial: func(ctx context.Context, target Target) (net.Conn, error) {
					conn, err := DialTarget(ctx, target)
					apps.replace("vnc", next)
					return conn, err
				},
			})
			_, _, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: 5})
			var refused *rpcerror.Error
			require.ErrorAs(t, err, &refused)
			assert.EqualValues(t, rpcerror.CodePortForwardNoListener, refused.Code)
			assert.Empty(t, up.seen())
		})
	}
}

// Given 端口上没有人监听，When 打开应用，Then 失败里说出应用此刻的地址，不带凭据。
func TestStreamOpen_GivenTheAppRefusesConnections_WhenOpening_ThenTheRefusalNamesItsAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listenerPort(t, listener.Addr().String())
	require.NoError(t, listener.Close())
	apps := &fakeApps{running: map[string]apphost.RunningApp{"vnc": running(port, "real-key")}}
	gate := NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "vnc", true)), Dial: DialTarget, Apps: apps.lookup})
	_, _, err = openApp(t, gate, &agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: 5})
	var refused *rpcerror.Error
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, string(refused.Details), fmt.Sprintf("http://127.0.0.1:%d", port))
	assert.NotContains(t, fmt.Sprintf("%+v", refused), "real-key")
}

// Given 打开着的流，When 应用重启，Then 流上此后的字节里没有新凭据：凭据只在打开时写一次。
func TestStream_GivenAnOpenStream_WhenTheAppRestarts_ThenTheNewKeyIsNotSentOnIt(t *testing.T) {
	up := newRecordingUpstream(t, okResponse)
	apps := &fakeApps{running: map[string]apphost.RunningApp{"vnc": running(up.port, "old-key")}}
	gate := NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "vnc", true)), Dial: DialTarget, Apps: apps.lookup})
	rec, streams, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: 5, Method: http.MethodPost, HasBody: true})
	require.NoError(t, err)
	apps.replace("vnc", ptr(running(up.port, "new-key")))
	streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 1, Data: make([]byte, wirelimits.PortForwardChunkBytes)})
	streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 2, Eof: true})
	rec.waitClosed(t)
	assert.Contains(t, up.seen(), "old-key")
	assert.NotContains(t, up.seen(), "new-key")
}

// 应用映射的保留名字只能由设备自己写：手动建的映射不能冒充。
func TestCreate_GivenAReservedAppName_ThenItIsRefused(t *testing.T) {
	gate := NewHandlers(Options{Repo: mappingsRepo(t)})
	_, err := gate.Create(context.Background(), &agentrewire.PortForwardCreateRequest{Target: "3000", Name: " " + AppPortForwardName("vnc")})
	var refused *rpcerror.Error
	require.ErrorAs(t, err, &refused)
	assert.EqualValues(t, rpcerror.CodeInvalidParams, refused.Code)
}
