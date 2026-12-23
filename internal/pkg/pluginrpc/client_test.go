package pluginrpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

type memPipe struct {
	in, out chan []byte
	done    chan struct{}
	once    *sync.Once
}

func memPipePair() (*memPipe, *memPipe) {
	a, b := make(chan []byte, 16), make(chan []byte, 16)
	done := make(chan struct{})
	once := &sync.Once{}
	return &memPipe{a, b, done, once}, &memPipe{b, a, done, once}
}

func (p *memPipe) ReadFrame() ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		return nil, io.EOF
	}
}

func (p *memPipe) WriteFrame(b []byte) error {
	select {
	case p.out <- append([]byte(nil), b...):
		return nil
	case <-p.done:
		return io.EOF
	}
}

func (p *memPipe) Close() error          { p.once.Do(func() { close(p.done) }); return nil }
func (p *memPipe) Done() <-chan struct{} { return p.done }

func dialTestWire(t *testing.T, h *pluginrpc.Handlers, auth protorpc.AuthState) (context.Context, *protorpc.Conn) {
	t.Helper()
	reg := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(reg, wireinbound.PeripheralDeps{
		Plugins: h.PluginPort(),
		Apps:    h.AppPort(),
	})

	cPipe, sPipe := memPipePair()
	t.Cleanup(func() {
		_ = cPipe.Close()
		_ = sPipe.Close()
	})
	clientConn := protorpc.NewConn(cPipe, protorpc.NewRegistry())
	serverConn := protorpc.NewConn(sPipe, reg)
	serverConn.SetAuth(auth)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go clientConn.Serve(ctx)
	go serverConn.Serve(ctx)
	return ctx, clientConn
}

// openRefusal 打开一次界面调用并返回对方拒绝的结果码。
func openRefusal(ctx context.Context, t *testing.T, conn *protorpc.Conn) plugingate.CallCode {
	t.Helper()
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{Caller: wirecall.On(conn)}, nil
	}))
	_, err := client.OpenCall(ctx, "sha256:peer", callRequest("read_repo", pluginhosttest.CallArgs{}))
	return refusalCode(t, err)
}

func TestClient_EndToEndAll18RPCsAndTypedErrors(t *testing.T) {
	t.Parallel()

	h, _, _, _, apps, _, bindings, _, _, _ := newTestHandlers()
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:caller-desktop",
		AccountID:         "acc-1",
		Kind:              "desktop",
	})
	client := pluginrpc.NewClient(wirecall.On(conn))

	// 1. SetSecrets
	setKeys, err := client.SetSecrets(ctx, "plugin", "plug-1", map[string]string{"API_TOKEN": "tok-1"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"API_TOKEN"}, setKeys)

	// 2. Retry
	st, err := client.Retry(ctx, "plug-1")
	require.NoError(t, err)
	assert.Equal(t, "plug-1", st.SyncID)

	// 3. PluginLog
	logText, err := client.PluginLog(ctx, "plug-1")
	require.NoError(t, err)
	assert.Contains(t, logText, "started ok")

	// 4. OAuthStart
	oauthStart, err := client.OAuthStart(ctx, "plug-1", "http://127.0.0.1:9999/cb")
	require.NoError(t, err)
	assert.Equal(t, "https://auth.example.com/authorize", oauthStart.AuthorizeURL)
	assert.Equal(t, "st-1", oauthStart.State)

	// 5. OAuthFinish
	oauthFin, err := client.OAuthFinish(ctx, "plug-1", "st-1", "code-1", "")
	require.NoError(t, err)
	assert.Equal(t, "plug-1", oauthFin.SyncID)

	// 6. BindStart & 7. BindStatus (poll + confirm)
	ch, err := client.BindStart(ctx, "plug-1")
	require.NoError(t, err)
	require.NoError(t, bindings.Redeem("plug-1", ch.Code, "tg:77", "Carol"))
	bs, err := client.BindStatus(ctx, "plug-1", ch.Code, true, false)
	require.NoError(t, err)
	assert.Equal(t, "confirmed", string(bs.State))
	assert.Equal(t, "tg:77", bs.ExternalID)

	// 8. Events
	accepted, err := client.Events(ctx, "plug-1", []pluginhost.Event{{ID: "ev-1", Kind: "turn.ended", At: 100}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, accepted)

	// 9. CallTool
	callRes, err := client.CallTool(ctx, pluginrpc.ToolCallRequest{
		PluginSyncID:   "plug-1",
		Tool:           "read_repo",
		Arguments:      []byte(`{"x":1}`),
		ConversationID: "conv-1",
		AgentSyncID:    "agent-1",
	})
	require.NoError(t, err)
	assert.False(t, callRes.IsError)
	assert.NotEmpty(t, callRes.ResultJSON)

	// 10. CallOpen
	assert.Equal(t, plugingate.CallSessionReadOnly, openRefusal(ctx, t, conn))

	// 11. Catalog
	catRes, err := client.Catalog(ctx, pluginstore.SourceRef{URL: "https://example.com/index.json"}, false)
	require.NoError(t, err)
	assert.Equal(t, int64(1700000000000), catRes.FetchedAt)

	// 12. AppList
	list, err := client.AppList(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)

	// 13. AppInstall
	installed, err := client.AppInstall(ctx, pluginstore.Source{
		Type: pluginstore.SourceTypeGit,
		URL:  "https://example.com/repo.git",
	}, map[string]string{"PORT_LABEL": "web"}, map[string]string{"API_KEY": "sec"})
	require.NoError(t, err)
	assert.Equal(t, "new-app", installed.ID)

	// 14. AppLog
	appLog, err := client.AppLog(ctx, "app-1")
	require.NoError(t, err)
	assert.Contains(t, appLog, "listening")

	// 15. AppOpen (running + stopped typed error round-trip)
	openInfo, err := client.AppOpen(ctx, "app-1")
	require.NoError(t, err)
	assert.Equal(t, int64(99), openInfo.MappingID)

	stopped := apps.apps["app-1"]
	stopped.State = apphost.StateStopped
	apps.apps["app-1"] = stopped
	_, err = client.AppOpen(ctx, "app-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, pluginrpc.ErrAppNotRunning)
	assert.Equal(t, pluginrpc.ReasonAppNotRunning, pluginrpc.ReasonOf(err))
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(pluginrpc.CodeAppNotRunning), rpcErr.Code)

	// 16. AppUpdate
	auto := true
	updated, err := client.AppUpdate(ctx, "app-1", apphost.UpdateRequest{Autostart: &auto})
	require.NoError(t, err)
	assert.True(t, updated.Autostart)

	// 17. AppAgentAnswer
	answered, err := client.AppAgentAnswer(ctx, "app-1", true, []string{"agent-1"})
	require.NoError(t, err)
	require.NotNil(t, answered.AgentAccess)
	assert.True(t, answered.AgentAccess.Enabled)

	// 18. AppControl (delete returns zero DeviceApp)
	deleted, err := client.AppControl(ctx, "app-1", apphost.ActionDelete)
	require.NoError(t, err)
	assert.Empty(t, deleted.ID)
}

func TestDeviceClient_DialsByFingerprintAndReleasesLeaseOnError(t *testing.T) {
	t.Parallel()

	h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:caller-agentred",
		AccountID:         "acc-1",
		Kind:              "agentred",
	})

	var released atomic.Int32
	var dialedFP string
	dc := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
		dialedFP = fp
		return pluginrpc.ConnLease{
			Caller:  wirecall.On(conn),
			Release: func() { released.Add(1) },
		}, nil
	}))

	_, err := dc.CallTool(ctx, "sha256:target-dev", pluginrpc.ToolCallRequest{
		PluginSyncID: "plug-1", Tool: "read_repo", AgentSyncID: "agent-1",
	})
	require.NoError(t, err)
	assert.Equal(t, "sha256:target-dev", dialedFP)
	assert.Equal(t, int32(1), released.Load())

	// RPC 返回错误时同样归还租约。
	_, err = dc.CallTool(ctx, "sha256:target-dev", pluginrpc.ToolCallRequest{
		PluginSyncID: "missing", Tool: "read_repo", AgentSyncID: "agent-1",
	})
	require.ErrorIs(t, err, pluginrpc.ErrPluginNotFound)
	assert.Equal(t, int32(2), released.Load())

	// 客户端发送前即拦截超过 64 KiB 的密钥，避免打断物理连接。
	_, err = dc.SetSecrets(ctx, "sha256:target-dev", "plugin", "plug-1", map[string]string{
		"API_TOKEN": strings.Repeat("s", pluginrpc.MaxSecretBytes+1),
	}, nil)
	require.Error(t, err)
	assert.Equal(t, rpcerror.CodeInvalidParams, pluginrpc.CodeOf(err))
	assert.Equal(t, pluginrpc.ReasonSecretTooLarge, pluginrpc.ReasonOf(err))
	assert.Equal(t, int32(2), released.Load(), "oversized secret should fail before dialing")

	// Dialer 报错原样透传。
	dialErr := errors.New("device offline")
	offlineDC := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{}, dialErr
	}))
	_, err = offlineDC.Retry(ctx, "sha256:offline", "plug-1")
	require.ErrorIs(t, err, dialErr)
}

func TestClient_ConsoleCallerRejectedOnExecutorOnlyMethodsViaWireInbound(t *testing.T) {
	t.Parallel()

	h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:console-browser",
		AccountID:         "acc-1",
		Kind:              "relay_client",
	})
	client := pluginrpc.NewClient(wirecall.On(conn))

	// 控制台可以调用面向界面的方法。
	apps, err := client.AppList(ctx)
	require.NoError(t, err)
	require.Len(t, apps, 1)

	assert.Equal(t, plugingate.CallSessionReadOnly, openRefusal(ctx, t, conn))

	// 控制台不得调用仅限执行端的 CallTool / Events。
	_, err = client.CallTool(ctx, pluginrpc.ToolCallRequest{
		PluginSyncID: "plug-1", Tool: "read_repo", AgentSyncID: "agent-1",
	})
	require.Error(t, err)
	assert.Equal(t, rpcerror.CodeScopeDenied, pluginrpc.CodeOf(err))

	_, err = client.Events(ctx, "plug-1", []pluginhost.Event{{ID: "ev-1", Kind: "turn.ended"}})
	require.Error(t, err)
	assert.Equal(t, rpcerror.CodeScopeDenied, pluginrpc.CodeOf(err))
}

func TestClient_LogsAndStrings_SanitizeInvalidUTF8AndCutOnRuneBoundary(t *testing.T) {
	t.Parallel()

	h, ph, _, _, apps, store, _, _, _, _ := newTestHandlers()
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:caller-desktop",
		AccountID:         "acc-1",
		Kind:              "desktop",
	})
	client := pluginrpc.NewClient(wirecall.On(conn))

	// 1. 插件日志：包含非法 UTF-8 字节，通过真实 protorpc 往返不报编码错误。
	ph.logs["plug-1"] = "head-\xff\xfe\xfd-tail"
	gotLog, err := client.PluginLog(ctx, "plug-1")
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(gotLog))
	assert.Contains(t, gotLog, "head-")
	assert.Contains(t, gotLog, "-tail")

	// 2. 插件日志：超过 1 MiB 的中文日志在 rune 边界截断，通过真实 protorpc 往返成功。
	ph.logs["plug-1"] = strings.Repeat("中", pluginrpc.MaxLogBytes/3+1024)
	gotLog, err = client.PluginLog(ctx, "plug-1")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(gotLog), pluginrpc.MaxLogBytes)
	assert.True(t, utf8.ValidString(gotLog))
	assert.NotEmpty(t, gotLog)

	// 3. 应用日志：非法 UTF-8 字节 + 超过 1 MiB 中文日志。
	apps.logs["app-1"] = "app-\xff\xfe-log"
	gotAppLog, err := client.AppLog(ctx, "app-1")
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(gotAppLog))
	assert.Contains(t, gotAppLog, "app-")
	assert.Contains(t, gotAppLog, "-log")

	apps.logs["app-1"] = strings.Repeat("汉", pluginrpc.MaxLogBytes/3+1024)
	gotAppLog, err = client.AppLog(ctx, "app-1")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(gotAppLog), pluginrpc.MaxLogBytes)
	assert.True(t, utf8.ValidString(gotAppLog))
	assert.NotEmpty(t, gotAppLog)

	// 4. 其它来自进程/插件/网络的字符串字段（status reason / tool description / app error / catalog error / OAuth error）。
	ph.statuses["plug-1"] = pluginhost.Status{
		SyncID: "plug-1",
		Key:    "demo",
		State:  pluginhost.StateFailed,
		Reason: "stderr:\xff\xfe boom",
		Tools: []pluginhost.Tool{
			{Name: "t1", Description: "desc:\xff\xfe ok"},
		},
	}
	st, err := client.Retry(ctx, "plug-1")
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(st.Reason))
	require.Len(t, st.Tools, 1)
	assert.True(t, utf8.ValidString(st.Tools[0].Description))

	store.catalogErr = errors.New("upstream:\xff\xfe failed")
	catRes, err := client.Catalog(ctx, pluginstore.SourceRef{URL: "https://example.com/index.json"}, true)
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(catRes.Error))
	assert.Contains(t, catRes.Error, "upstream:")

	ph.oauthFinEr = errors.New("oauth:\xff\xfe invalid")
	_, err = client.OAuthFinish(ctx, "plug-1", "st-1", "code-1", "")
	require.Error(t, err)
	assert.True(t, utf8.ValidString(err.Error()))

	apps.mu.Lock()
	a := apps.apps["app-1"]
	a.Reason = apphost.Reason("exit:\xff\xfe")
	apps.apps["app-1"] = a
	apps.mu.Unlock()
	list, err := client.AppList(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, utf8.ValidString(list[0].Reason))
}

func TestClient_CallTool_RoundTripsPageResource(t *testing.T) {
	t.Parallel()

	h, ph, _, _, _, _, _, _, _, _ := newTestHandlers()
	ph.callResult = &pluginhost.Result{
		Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"chart ready"}`)},
		Meta:    json.RawMessage(`{"ui":{"resourceUri":"ui://demo/chart"}}`),
	}
	ph.readRes = &pluginhost.PageResource{
		URI:        "ui://demo/chart",
		HTML:       "<html><body>remote-chart</body></html>",
		CSPDomains: []string{"https://charts.example.com"},
	}

	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:caller-agentred",
		AccountID:         "acc-1",
		Kind:              "agentred",
	})
	dc := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{Caller: wirecall.On(conn)}, nil
	}))

	res, err := dc.CallTool(ctx, "sha256:target-dev", pluginrpc.ToolCallRequest{
		PluginSyncID:   "plug-1",
		Tool:           "read_repo",
		Arguments:      []byte(`{}`),
		ConversationID: "conv-1",
		AgentSyncID:    "agent-1",
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	require.NotNil(t, res.Page)
	assert.Equal(t, "<html><body>remote-chart</body></html>", res.Page.HTML)
	assert.Equal(t, []string{"https://charts.example.com"}, res.Page.CSPDomains)
}

// slowPipe 把每个应答帧拖延一段时间，模拟工具跑得久或在等人审批。
type slowPipe struct {
	*memPipe
	delay time.Duration
}

func (p *slowPipe) WriteFrame(b []byte) error {
	time.Sleep(p.delay)
	return p.memPipe.WriteFrame(b)
}

func TestClient_ToolCallsOutliveDefaultCallTimeout(t *testing.T) {
	t.Parallel()

	// Given 连接的默认请求预算远短于工具的耗时（工具没有时限，页面调用还要等人审批）。
	h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
	reg := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(reg, wireinbound.PeripheralDeps{
		Plugins: h.PluginPort(),
		Apps:    h.AppPort(),
	})
	cPipe, sPipe := memPipePair()
	t.Cleanup(func() { _ = cPipe.Close() })
	clientConn := protorpc.NewConn(cPipe, protorpc.NewRegistry(), protorpc.WithCallTimeout(20*time.Millisecond))
	serverConn := protorpc.NewConn(&slowPipe{memPipe: sPipe, delay: 150 * time.Millisecond}, reg)
	serverConn.SetAuth(protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:caller-agentred",
		AccountID:         "acc-1",
		Kind:              "agentred",
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go clientConn.Serve(ctx)
	go serverConn.Serve(ctx)
	client := pluginrpc.NewClient(wirecall.On(clientConn))

	// When / Then 两种工具调用都等到真正的结果。
	_, err := client.CallTool(ctx, pluginrpc.ToolCallRequest{
		PluginSyncID: "plug-1", Tool: "read_repo", Arguments: []byte(`{}`),
		ConversationID: "conv-1", AgentSyncID: "agent-1",
	})
	require.NoError(t, err)
	assert.Equal(t, plugingate.CallSessionReadOnly, openRefusal(ctx, t, clientConn))

	// 安装应用要取文件并等程序启动，同样不能被默认预算切断（这里只关心不是超时）。
	_, err = client.AppInstall(ctx, pluginstore.Source{Kind: pluginstore.KindApp, Type: pluginstore.SourceTypeDirectory, Path: t.TempDir()}, nil, nil)
	require.NotErrorIs(t, err, context.DeadlineExceeded)

	// And 普通查询仍受默认预算约束，不会一直挂着。
	_, err = client.AppList(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

type fakeAppSessionLister struct {
	sessions []pluginrpc.AppStartedSession
}

func (f *fakeAppSessionLister) ListAppSessions(_ context.Context, _ string) ([]pluginrpc.AppStartedSession, error) {
	return f.sessions, nil
}

func TestClient_AppSessions_RoundTripAndNilLister(t *testing.T) {
	t.Parallel()

	h := &pluginrpc.Handlers{
		AppSessionLister: &fakeAppSessionLister{
			sessions: []pluginrpc.AppStartedSession{
				{
					ConversationID: "conv-1",
					Title:          "Daily check",
					AgentSyncID:    "ag-1",
					AgentName:      "Ops",
					State:          "running",
					CreatedAt:      1700000000000,
				},
			},
		},
	}
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:desk",
		AccountID:         "acc-1",
		Kind:              "desktop",
	})
	client := pluginrpc.NewClient(wirecall.On(conn))

	got, err := client.AppSessions(ctx, "app-1")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "conv-1", got[0].ConversationID)
	assert.Equal(t, "Daily check", got[0].Title)
	assert.Equal(t, "ag-1", got[0].AgentSyncID)
	assert.Equal(t, "Ops", got[0].AgentName)
	assert.Equal(t, "running", got[0].State)
	assert.Equal(t, int64(1700000000000), got[0].CreatedAt)

	_, err = client.AppSessions(ctx, "   ")
	require.Error(t, err)
	assert.ErrorIs(t, err, pluginrpc.ErrInvalidParams)

	// Nil AppSessionLister -> method not found.
	hNil := &pluginrpc.Handlers{}
	ctx2, conn2 := dialTestWire(t, hNil, protorpc.AuthState{
		Authenticated:     true,
		DeviceFingerprint: "sha256:desk",
		AccountID:         "acc-1",
		Kind:              "desktop",
	})
	_, err = pluginrpc.NewClient(wirecall.On(conn2)).AppSessions(ctx2, "app-1")
	require.Error(t, err)
	assert.Equal(t, int32(rpcerror.CodeMethodNotFound), pluginrpc.CodeOf(err))
}
