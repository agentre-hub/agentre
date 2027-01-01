package pluginrpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

const callPlugin = "plg-calls"

// TestCallPluginProcess 是 re-exec 出来的假插件进程的入口。
func TestCallPluginProcess(*testing.T) { pluginhosttest.RunStdioHelper() }

// callDevice 是一台设备：真实的闸门与真实的插件进程，别的设备经线上协议访问它。
type callDevice struct {
	fp       string
	stateDir string
	host     *pluginhost.Host
	gate     *plugingate.Gate
	registry *protorpc.Registry

	mu       sync.Mutex
	plugin   plugingate.PluginGrant
	router   plugingate.Router
	approve  func(ctx context.Context) agenttool.Decision
	opened   []*pluginhost.PluginCall
	conns    []*protorpc.Conn // 本机一侧
	dials    atomic.Int32
	released atomic.Int32
	offline  atomic.Bool
	// maxMessage 大于零时，在本机打开的调用以它为单条消息上限。
	maxMessage int
	// tap 看到本机发出的每一帧。
	tap func(*agentrewire.RpcFrame)
}

func (d *callDevice) Get(_ context.Context, syncID string) (plugingate.PluginGrant, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.plugin, syncID == callPlugin && d.plugin.SyncID != "", nil
}

func (d *callDevice) ListGranted(context.Context, string) ([]plugingate.PluginGrant, error) {
	return nil, nil
}

func (d *callDevice) SurfacePlugins(context.Context) ([]syncwire.PluginUIHolder, error) {
	return []syncwire.PluginUIHolder{{SyncID: callPlugin, UI: &syncwire.PluginManifestUI{
		API: syncwire.PluginUIAPIVersion, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"},
		Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
	}}}, nil
}

func (d *callDevice) LookupSession(_ context.Context, id string) (plugingate.Session, bool, error) {
	return plugingate.Session{ConversationID: id, AgentSyncID: "ag-stranger", ReadOnly: id == "conv-archived"},
		id == "conv-1" || id == "conv-archived", nil
}

func (d *callDevice) Ask(ctx context.Context, _ plugingate.ApprovalRequest) (agenttool.Decision, error) {
	d.mu.Lock()
	approve := d.approve
	d.mu.Unlock()
	if approve == nil {
		return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
	}
	return approve(ctx), ctx.Err()
}

func (d *callDevice) Always(context.Context, string, string) error { return nil }

func (d *callDevice) LookupPlugin(_ context.Context, syncID string) (*pluginrpc.PluginDefinition, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &pluginrpc.PluginDefinition{SyncID: syncID, Enabled: d.plugin.Enabled}, syncID == callPlugin, nil
}

// OpenCall 与两种宿主的做法相同：页面先登记，再进闸门。
func (d *callDevice) OpenCall(ctx context.Context, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	if req.Page != nil {
		if req.Page.CallID != "page-1" {
			return nil, pluginrpc.ErrInvalidParams.WithMessage("unknown plugin page call_id")
		}
		d.gate.RegisterPageCallWithVersion(req.ConversationID, req.Page.CallID, callPlugin, "1")
	}
	call, err := d.gate.OpenCall(ctx, req)
	if err == nil && d.maxMessage > 0 {
		call = limitedCall{Call: call, maxMessage: d.maxMessage}
	}
	return call, err
}

type limitedCall struct {
	plugingate.Call
	maxMessage int
}

func (c limitedCall) Limits() plugingate.CallLimits {
	l := c.Call.Limits()
	l.MessageBytes = c.maxMessage
	return l
}

// deviceCallHost 记下在插件上打开过的调用。
type deviceCallHost struct{ d *callDevice }

func (h deviceCallHost) OpenCall(ctx context.Context, syncID, tool string, args json.RawMessage, opts pluginhost.OpenCallOptions) (*pluginhost.PluginCall, error) {
	call, err := h.d.host.OpenCall(ctx, syncID, tool, args, opts)
	if err == nil {
		h.d.mu.Lock()
		h.d.opened = append(h.d.opened, call)
		h.d.mu.Unlock()
	}
	return call, err
}

// openCalls 是插件上还没有结束的调用数。
func (d *callDevice) openCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, call := range d.opened {
		if _, ended := call.Outcome(); !ended {
			n++
		}
	}
	return n
}

type remoteRouter struct {
	target *callDevice
	client *pluginrpc.DeviceClient
}

func (r remoteRouter) Status(context.Context, string, string) (plugingate.RemotePluginStatus, error) {
	st := r.target.host.Status(callPlugin)
	st.Tools = append([]pluginhost.Tool(nil), st.Tools...)
	for i := range st.Tools {
		st.Tools[i].AppHidden = false // 线上没有这个字段
	}
	return plugingate.RemotePluginStatus{Online: !r.target.offline.Load(), Status: st}, nil
}

func (remoteRouter) Call(context.Context, string, plugingate.RouteCallRequest) (*plugingate.RouteCallResult, error) {
	return nil, plugingate.ErrDeviceOffline
}

func (r remoteRouter) OpenCall(ctx context.Context, fp string, req plugingate.RouteOpenCallRequest) (plugingate.Call, error) {
	return r.client.OpenPinnedCall(ctx, fp, req)
}

// lateRouter 让测试在设备建好之后再指定固定设备。
type lateRouter struct{ d *callDevice }

func (r lateRouter) get() plugingate.Router {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	return r.d.router
}

func (r lateRouter) Status(ctx context.Context, fp, id string) (plugingate.RemotePluginStatus, error) {
	return r.get().Status(ctx, fp, id)
}

func (r lateRouter) Call(ctx context.Context, fp string, req plugingate.RouteCallRequest) (*plugingate.RouteCallResult, error) {
	return r.get().Call(ctx, fp, req)
}

func (r lateRouter) OpenCall(ctx context.Context, fp string, req plugingate.RouteOpenCallRequest) (plugingate.Call, error) {
	return r.get().OpenCall(ctx, fp, req)
}

func newCallDevice(t *testing.T, fp string) *callDevice {
	t.Helper()
	d := &callDevice{fp: fp, stateDir: t.TempDir(), registry: protorpc.NewRegistry()}
	d.plugin = plugingate.PluginGrant{SyncID: callPlugin, Key: "calls", Version: "1", Enabled: true}
	d.host = pluginhost.New(pluginhost.Options{})
	t.Cleanup(func() { _ = d.host.Close(context.Background()) })
	t.Cleanup(d.dropConnections)
	command, args, env := pluginhosttest.StdioServer("TestCallPluginProcess", d.stateDir)
	d.host.Apply([]pluginhost.Definition{{
		SyncID: callPlugin, Key: "calls", Version: "1", Enabled: true, Resident: true,
		Plugin: &pluginspec.Plugin{Name: "calls", Version: "1", Servers: map[string]pluginspec.MCPServer{
			"main": {Type: pluginspec.ServerTypeStdio, Command: command, Args: args, Env: env},
		}},
	}})
	require.NoError(t, d.host.WaitSettled(waitCtx(t)))
	require.Equal(t, pluginhost.StateReady, d.host.Status(callPlugin).State, d.host.Log(callPlugin))
	d.gate = plugingate.New(plugingate.Options{
		Host: d.host, Calls: deviceCallHost{d}, Grants: d, Surfaces: d, SessionLookup: d, Approver: d, Persist: d,
		Router: lateRouter{d}, LocalDeviceFingerprint: fp,
	})
	handlers := &pluginrpc.Handlers{DeviceFingerprint: fp, PluginDefs: d, Calls: d}
	wireinbound.RegisterPeripheralMethods(d.registry, wireinbound.PeripheralDeps{Plugins: handlers.PluginPort()})
	return d
}

func (d *callDevice) update(edit func(*plugingate.PluginGrant)) {
	d.mu.Lock()
	edit(&d.plugin)
	d.mu.Unlock()
	d.gate.EndRevokedCalls(context.Background())
}

func (d *callDevice) pinTo(target *callDevice) {
	d.mu.Lock()
	d.router = remoteRouter{target: target, client: pluginrpc.NewDeviceClient(target.dialer("agentred"))}
	d.mu.Unlock()
	d.update(func(g *plugingate.PluginGrant) {
		g.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: target.fp}
	})
	target.update(func(g *plugingate.PluginGrant) {
		g.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: target.fp}
	})
}

type tapPipe struct {
	*memPipe
	tap func([]byte)
}

func (p tapPipe) WriteFrame(b []byte) error {
	p.tap(b)
	return p.memPipe.WriteFrame(b)
}

// connect 建一条到这台设备的连接，返回对端一侧。
func (d *callDevice) connect(kind string) *protorpc.Conn {
	near, far := memPipePair()
	serving := protorpc.NewConn(tapPipe{far, func(b []byte) {
		d.mu.Lock()
		tap := d.tap
		d.mu.Unlock()
		if tap == nil {
			return
		}
		var frame agentrewire.RpcFrame
		if proto.Unmarshal(b, &frame) == nil {
			tap(&frame)
		}
	}}, d.registry.Clone())
	serving.SetAuth(protorpc.AuthState{Authenticated: true, Kind: kind})
	calling := protorpc.NewConn(near, protorpc.NewRegistry())
	go serving.Serve(context.Background())
	go calling.Serve(context.Background())
	d.mu.Lock()
	d.conns = append(d.conns, serving)
	d.mu.Unlock()
	return calling
}

func (d *callDevice) dialer(kind string) pluginrpc.Dialer {
	return pluginrpc.DialerFunc(func(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
		if fp != d.fp || d.offline.Load() {
			return pluginrpc.ConnLease{}, fmt.Errorf("dial tcp 10.0.0.42:7456: refused")
		}
		d.dials.Add(1)
		conn := d.connect(kind)
		return pluginrpc.ConnLease{Caller: wirecall.On(conn), Release: func() {
			d.released.Add(1)
			_ = conn.Close()
		}}, nil
	})
}

func (d *callDevice) dropConnections() {
	d.mu.Lock()
	conns := d.conns
	d.conns = nil
	d.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func (d *callDevice) waitNote(t *testing.T, name string) string {
	t.Helper()
	var raw []byte
	require.Eventually(t, func() bool {
		var err error
		raw, err = os.ReadFile(filepath.Join(d.stateDir, name)) //nolint:gosec // G304: 测试读临时目录
		return err == nil && strings.HasSuffix(string(raw), "\n")
	}, 10*time.Second, 5*time.Millisecond, name)
	return strings.TrimSpace(string(raw))
}

func (d *callDevice) ran(key string) bool {
	_, err := os.Stat(filepath.Join(d.stateDir, "runs-"+key))
	return err == nil
}

func waitCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

var callSeq atomic.Int64

func callRequest(tool string, args pluginhosttest.CallArgs) plugingate.OpenCallRequest {
	id := fmt.Sprintf("call-%d", callSeq.Add(1))
	raw, _ := json.Marshal(args)
	return plugingate.OpenCallRequest{
		CallID: id, ConversationID: "conv-1", PluginSyncID: callPlugin, Tool: tool, Arguments: raw,
		Surface: &plugingate.CallSurface{
			Claim:     syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"},
			ContentID: id, UserActivated: true,
		},
	}
}

func openRemote(t *testing.T, client *pluginrpc.DeviceClient, fp string, req plugingate.OpenCallRequest) plugingate.Call {
	t.Helper()
	call, err := client.OpenCall(context.Background(), fp, req)
	require.NoError(t, err)
	return call
}

func refusedRemote(t *testing.T, client *pluginrpc.DeviceClient, fp string, req plugingate.OpenCallRequest) plugingate.CallCode {
	t.Helper()
	_, err := client.OpenCall(waitCtx(t), fp, req)
	return refusalCode(t, err)
}

func refusalCode(t *testing.T, err error) plugingate.CallCode {
	t.Helper()
	require.Error(t, err)
	refused := plugingate.AsCallError(err)
	assert.NotContains(t, refused.Message, "10.0.0.42", "界面看不到内部地址")
	return refused.Code
}

func drainRemote(t *testing.T, call plugingate.Call) ([]string, plugingate.CallEnd) {
	t.Helper()
	var got []string
	for {
		ev, err := call.Next(waitCtx(t))
		require.NoError(t, err)
		if ev.End != nil {
			return got, *ev.End
		}
		got = append(got, ev.Message.Data)
	}
}

func callText(s string) plugingate.CallMessage {
	return plugingate.CallMessage{Type: plugingate.CallMessageText, Data: s}
}

func TestRemoteCall_GivenAnOrdinaryTool_ThenTheResultIsTheSameAsLocally(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	local := callRequest("plain", pluginhosttest.CallArgs{Payload: "hi"})
	local.ConnectionID = "window"
	here, err := d.gate.OpenCall(context.Background(), local)
	require.NoError(t, err)
	_, want := drainRemote(t, here)

	call := openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Payload: "hi"}))
	assert.False(t, call.HeldOpen())
	msgs, end := drainRemote(t, call)
	assert.Empty(t, msgs)
	assert.Equal(t, want, end)
	assert.Equal(t, plugingate.CallResult, end.Reason)
	assert.Equal(t, plugingate.CallNotHeldOpen, refusalCode(t, call.Send(waitCtx(t), callText("x"))))
}

func TestRemoteCall_GivenAHeldOpenTool_ThenBothDirectionsKeepOrderAndItEndsOnce(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	call := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "h"}))
	require.True(t, call.HeldOpen())
	const count = 300
	sent := make(chan error, 1)
	go func() {
		for i := range count {
			if err := call.Send(context.Background(), callText(fmt.Sprint(i))); err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	for i := range count {
		ev, err := call.Next(waitCtx(t))
		require.NoError(t, err)
		require.Nil(t, ev.End, "%+v", ev.End)
		require.Equal(t, callText(fmt.Sprintf("echo:%d", i)), ev.Message)
	}
	require.NoError(t, <-sent)

	// 发送失败的消息没有发出，调用不受影响。
	assert.Equal(t, plugingate.CallMessageTooLarge, refusalCode(t, call.Send(waitCtx(t), callText(strings.Repeat("x", plugingate.MaxSurfaceCallMessageBytes+1)))))
	assert.Equal(t, plugingate.CallBinaryUnsupported, refusalCode(t, call.Send(waitCtx(t), plugingate.CallMessage{Type: "binary", Data: "AA=="})))
	assert.Equal(t, plugingate.CallInvalidMessage, refusalCode(t, call.Send(waitCtx(t), callText("\xff"))))

	require.NoError(t, call.Send(waitCtx(t), callText("bye")))
	msgs, end := drainRemote(t, call)
	assert.Empty(t, msgs)
	assert.Equal(t, plugingate.CallResult, end.Reason)
	assert.Contains(t, string(end.ResultJSON), "done")
	call.End(plugingate.CallCanceled)
	_, again := drainRemote(t, call)
	assert.Equal(t, end, again, "只有第一个结束算数")
	assert.Equal(t, plugingate.CallNotOpen, refusalCode(t, call.Send(waitCtx(t), callText("late"))))
}

// 界面没有真实点击、内容没有被接管、工具关闭等都由执行设备拒绝，被拒的调用到不了插件。
func TestRemoteCall_RefusalsComeFromTheExecutingDevice(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("relay_client"))
	d.update(func(g *plugingate.PluginGrant) { g.ToolModes = map[string]string{"plain": "off"} })
	big := json.RawMessage(`{"a":"` + strings.Repeat("x", plugingate.MaxSurfaceCallArgsBytes) + `"}`)
	for name, tc := range map[string]struct {
		tool string
		edit func(*plugingate.OpenCallRequest)
		want plugingate.CallCode
	}{
		"tool turned off":       {"plain", nil, plugingate.CallToolOff},
		"no such tool":          {"nope", nil, plugingate.CallToolNotFound},
		"tool only for agents":  {"agent_only", nil, plugingate.CallToolNotFound},
		"internal tool":         {pluginhost.ReceiveToolName, nil, plugingate.CallToolNotFound},
		"no click":              {"live", func(r *plugingate.OpenCallRequest) { r.Surface.UserActivated = false }, plugingate.CallNeedsUser},
		"archived session":      {"live", func(r *plugingate.OpenCallRequest) { r.ConversationID = "conv-archived" }, plugingate.CallSessionReadOnly},
		"unknown session":       {"live", func(r *plugingate.OpenCallRequest) { r.ConversationID = "conv-made-up" }, plugingate.CallSessionReadOnly},
		"content nobody claims": {"live", func(r *plugingate.OpenCallRequest) { r.Surface.Claim.Name = "other" }, plugingate.CallNotClaimed},
		"another plugin":        {"live", func(r *plugingate.OpenCallRequest) { r.PluginSyncID = "plg-other" }, plugingate.CallDisabled},
		"arguments no object":   {"live", func(r *plugingate.OpenCallRequest) { r.Arguments = json.RawMessage(`[1]`) }, plugingate.CallInvalidArgs},
		"oversized arguments":   {"live", func(r *plugingate.OpenCallRequest) { r.Arguments = big }, plugingate.CallArgsTooLarge},
		"unknown option":        {"live", func(r *plugingate.OpenCallRequest) { r.Options = map[string]string{"delivery": "latest"} }, plugingate.CallUnsupportedOption},
		"no origin":             {"live", func(r *plugingate.OpenCallRequest) { r.Surface = nil }, plugingate.CallInvalidArgs},
		"no call id":            {"live", func(r *plugingate.OpenCallRequest) { r.CallID = "" }, plugingate.CallInvalidArgs},
		"a name-like long id":   {"live", func(r *plugingate.OpenCallRequest) { r.CallID = strings.Repeat("i", 200) }, plugingate.CallInvalidArgs},
		"UI claims to be pinned": {"live", func(r *plugingate.OpenCallRequest) {
			r.Surface, r.Pinned = nil, &plugingate.CallPinned{UserActivated: true}
		}, plugingate.CallPluginError},
	} {
		t.Run(name, func(t *testing.T) {
			req := callRequest(tc.tool, pluginhosttest.CallArgs{Mode: "echo", Key: "never"})
			if tc.edit != nil {
				tc.edit(&req)
			}
			assert.Equal(t, tc.want, refusedRemote(t, client, "box", req))
		})
	}
	assert.False(t, d.ran("never"))
	d.update(func(g *plugingate.PluginGrant) { g.Enabled = false })
	assert.Equal(t, plugingate.CallDisabled, refusedRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo"})))
}

func TestRemoteCall_GivenAnOfflineDevice_ThenItAnswersAtOnce(t *testing.T) {
	d := newCallDevice(t, "box")
	d.offline.Store(true)
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	started := time.Now()
	assert.Equal(t, plugingate.CallDeviceOffline, refusedRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Key: "x"})))
	assert.Less(t, time.Since(started), time.Second)
	d.offline.Store(false)
	_, end := drainRemote(t, openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Key: "x"})))
	assert.Equal(t, plugingate.CallResult, end.Reason, "离线期间的不排队，恢复后能再打开")
	assert.Equal(t, "run", d.waitNote(t, "runs-x"))
}

// 每种结束的原因两边一致，且各自只有一个。
func TestRemoteCall_EachCauseEndsItWithTheSameReasonOnBothSides(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(d *callDevice, call plugingate.Call, cancel context.CancelFunc)
		want plugingate.CallCode
	}{
		{"user cancels", func(_ *callDevice, call plugingate.Call, _ context.CancelFunc) { call.End(plugingate.CallCanceled) }, plugingate.CallCanceled},
		{"context canceled", func(_ *callDevice, _ plugingate.Call, cancel context.CancelFunc) { cancel() }, plugingate.CallCanceled},
		{"UI closes", func(_ *callDevice, call plugingate.Call, _ context.CancelFunc) { call.End(plugingate.CallUIClosed) }, plugingate.CallUIClosed},
		{"plugin disabled there", func(d *callDevice, _ plugingate.Call, _ context.CancelFunc) {
			d.update(func(g *plugingate.PluginGrant) { g.Enabled = false })
		}, plugingate.CallDisabled},
		{"tool turned off there", func(d *callDevice, _ plugingate.Call, _ context.CancelFunc) {
			d.update(func(g *plugingate.PluginGrant) { g.ToolModes = map[string]string{"live": "off"} })
		}, plugingate.CallToolOff},
		{"connection lost", func(d *callDevice, _ plugingate.Call, _ context.CancelFunc) { d.dropConnections() }, plugingate.CallConnectionLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newCallDevice(t, "box")
			client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			call, err := client.OpenCall(ctx, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
			require.NoError(t, err)
			d.waitNote(t, "ready-k")
			tc.do(d, call, cancel)
			_, end := drainRemote(t, call)
			assert.Equal(t, tc.want, end.Reason)
			assert.Equal(t, string(tc.want), d.waitNote(t, "end-k"), "插件恰好得知一次同样的原因")
		})
	}
}

func TestRemoteCall_GivenTheConnectionDropsDuringAnOrdinaryCall_ThenTheOutcomeIsUnknown(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	call := openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Mode: "wait", Key: "w"}))
	d.waitNote(t, "runs-w")
	d.dropConnections()
	_, end := drainRemote(t, call)
	assert.Equal(t, plugingate.CallOutcomeUnknown, end.Reason)
	d.waitNote(t, "canceled-w")
	_, end = drainRemote(t, openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Payload: "again"})))
	assert.Equal(t, plugingate.CallResult, end.Reason, "断线后换一条新连接")
	assert.Equal(t, "run", d.waitNote(t, "runs-w"), "结果未知的不重试")
}

// bouncePipe 像中继那样对待已经掉线的设备：不主动通知，只在再往那边发一帧时才关掉这条通道。
type bouncePipe struct {
	*memPipe
	gone *atomic.Bool
}

func (p bouncePipe) WriteFrame(b []byte) error {
	if p.gone.Load() {
		return p.Close()
	}
	return p.memPipe.WriteFrame(b)
}

// 经中继时设备掉线没有任何通知，等结果的一方又一帧都不发：不主动探一下就会一直等下去。
func TestRemoteCall_GivenTheDeviceVanishesBehindTheRelay_ThenAQuietCallStillEnds(t *testing.T) {
	d := newCallDevice(t, "box")
	var gone atomic.Bool
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(ctx context.Context, _ string) (pluginrpc.ConnLease, error) {
		near, far := memPipePair()
		serving := protorpc.NewConn(far, d.registry.Clone())
		serving.SetAuth(protorpc.AuthState{Authenticated: true, Kind: "relay_client"})
		calling := protorpc.NewConn(bouncePipe{near, &gone}, protorpc.NewRegistry())
		connCtx := context.WithoutCancel(ctx)
		go serving.Serve(connCtx)
		go calling.Serve(connCtx)
		return pluginrpc.ConnLease{Caller: wirecall.On(calling), Release: func() { _ = calling.Close() }}, nil
	}))
	client.SetCallProbe(20 * time.Millisecond)

	call := openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Mode: "wait", Key: "w"}))
	d.waitNote(t, "runs-w")
	time.Sleep(100 * time.Millisecond)
	_, ended := call.Outcome()
	require.False(t, ended, "设备在线时探活不影响调用")

	gone.Store(true)
	_, end := drainRemote(t, call)
	assert.Equal(t, plugingate.CallOutcomeUnknown, end.Reason)
}

// 打开请求已经发出、应答之前断线：插件可能已经执行。
func TestRemoteCall_GivenTheConnectionDropsBeforeTheAnswer_ThenTheOutcomeIsUnknown(t *testing.T) {
	d := newCallDevice(t, "box")
	d.tap = func(frame *agentrewire.RpcFrame) {
		if frame.GetResponse() != nil {
			go d.dropConnections()
			time.Sleep(50 * time.Millisecond)
		}
	}
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	assert.Equal(t, plugingate.CallOutcomeUnknown, refusedRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Mode: "wait", Key: "w"})))
	require.Eventually(t, func() bool { return d.openCalls() == 0 }, 10*time.Second, 5*time.Millisecond)
}

func TestRemoteCall_GivenItIsCanceledWhileOpening_ThenNothingStaysOpen(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	for i := range 40 {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(time.Duration(i*25) * time.Microsecond)
			cancel()
		}()
		call, err := client.OpenCall(ctx, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "c"}))
		if err != nil {
			require.Equal(t, plugingate.CallCanceled, refusalCode(t, err))
			continue
		}
		_, end := drainRemote(t, call)
		require.Equal(t, plugingate.CallCanceled, end.Reason)
	}
	require.Eventually(t, func() bool { return d.openCalls() == 0 }, 10*time.Second, 5*time.Millisecond)
}

// 一次调用没人接收时，插件与执行设备都停下；对话事件、其他调用照常，中继上积压的帧有上限。
func TestRemoteCall_GivenASlowReceiver_ThenOnlyItsOwnCallPauses(t *testing.T) {
	d := newCallDevice(t, "box")
	var frames, largest atomic.Int64
	d.tap = func(frame *agentrewire.RpcFrame) {
		if m := frame.GetNotification().GetPluginCallMessages(); m != nil {
			frames.Add(1)
			largest.Store(max(largest.Load(), int64(proto.Size(frame))))
		}
	}
	conn := d.connect("desktop")
	var chat atomic.Int64
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if n.GetTurnStarted() != nil {
			chat.Add(1)
		}
		return nil
	})
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{Caller: wirecall.On(conn)}, nil
	}))
	const count = 400
	slow := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "burst", Key: "slow", Count: count, Size: 8}))
	other := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "other"}))
	for i := range 40 {
		require.NoError(t, other.Send(waitCtx(t), callText(fmt.Sprint(i))))
		ev, err := other.Next(waitCtx(t))
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("echo:%d", i), ev.Message.Data)
		require.NoError(t, d.conns[0].Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_TurnStarted{
			TurnStarted: &agentrewire.TurnStartedNotification{ConversationId: "conv-1"},
		}}))
	}
	require.Eventually(t, func() bool { return chat.Load() == 40 }, 5*time.Second, 5*time.Millisecond)
	raw, err := os.ReadFile(filepath.Join(d.stateDir, "sent-slow"))
	require.NoError(t, err)
	assert.LessOrEqual(t, strings.Count(string(raw), "\n"), 3*plugingate.SurfaceCallWindowMessages, "没人接收时插件停下来")
	assert.LessOrEqual(t, frames.Load(), int64(40+plugingate.SurfaceCallWindowMessages))

	msgs, end := drainRemote(t, slow)
	require.Len(t, msgs, count)
	for i, m := range msgs {
		require.Equal(t, pluginhosttest.Numbered(i, 8), m)
	}
	assert.Equal(t, plugingate.CallResult, end.Reason)
	other.End(plugingate.CallCanceled)
}

// inFlight 按线上看到的消息与确认，记下整条连接上未确认的内容最多到过多少。
type inFlight struct {
	mu                       sync.Mutex
	acked                    map[string]*agentrewire.PluginCallAckNotification
	bytes, msgs              int64
	peakBytes, peakMsgs      int64
	largestFrame, batchedMax int
}

func watchInFlight(d *callDevice, conn *protorpc.Conn) *inFlight {
	f := &inFlight{acked: make(map[string]*agentrewire.PluginCallAckNotification)}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tap = func(frame *agentrewire.RpcFrame) {
		m := frame.GetNotification().GetPluginCallMessages()
		if m == nil {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, msg := range m.GetMessages() {
			f.bytes += int64(len(msg.GetData()))
			f.msgs++
		}
		f.peakBytes, f.peakMsgs = max(f.peakBytes, f.bytes), max(f.peakMsgs, f.msgs)
		f.largestFrame, f.batchedMax = max(f.largestFrame, proto.Size(frame)), max(f.batchedMax, len(m.GetMessages()))
	}
	d.conns[len(d.conns)-1].Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		ack := n.GetPluginCallAck()
		if ack == nil {
			return nil
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		before := f.acked[ack.GetCallId()]
		f.bytes -= ack.GetBytes() - before.GetBytes()
		f.msgs -= ack.GetMessages() - before.GetMessages()
		f.acked[ack.GetCallId()] = ack
		return nil
	})
	return f
}

// 调用很多、每次只发几条时，确认不能留下零头，否则会占死整条连接的额度；未确认的始终不超过上限。
func TestRemoteCall_GivenManyCallsAtOnce_ThenTheSharedLimitHoldsAndNeverStalls(t *testing.T) {
	d := newCallDevice(t, "box")
	conn := d.connect("desktop")
	seen := watchInFlight(d, conn)
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{Caller: wirecall.On(conn)}, nil
	}))
	// 先占住 40 次调用不结束，每次都只收到 3 条，合计远超整条连接的 64 条。
	idle := make([]plugingate.Call, 0, 40)
	for i := range 40 {
		call := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: fmt.Sprint("i", i)}))
		for n := range 3 {
			require.NoError(t, call.Send(waitCtx(t), callText(fmt.Sprint(n))))
			_, err := call.Next(waitCtx(t))
			require.NoError(t, err)
		}
		idle = append(idle, call)
	}
	// 再打开 23 次大量发送的调用，先都不收：未确认的停在整条连接的上限。
	counts := map[plugingate.Call]int{}
	for i := range 23 {
		size, count := 16, 60
		switch i % 4 {
		case 0:
			size, count = plugingate.MaxSurfaceCallMessageBytes, 12
		case 1, 2:
			count = 10 // 不等确认就能发完：没有确认的仍要算在整条连接里
		}
		counts[openRemote(t, client, "box",
			callRequest("live", pluginhosttest.CallArgs{Mode: "burst", Key: fmt.Sprint("b", i), Count: count, Size: size}))] = count
	}
	require.Eventually(t, func() bool {
		seen.mu.Lock()
		defer seen.mu.Unlock()
		return seen.msgs == plugingate.SurfaceConnectionWindowMessages || seen.bytes+plugingate.MaxSurfaceCallMessageBytes > plugingate.SurfaceConnectionWindowBytes
	}, 10*time.Second, 5*time.Millisecond)
	var wg sync.WaitGroup
	for call, count := range counts {
		wg.Go(func() {
			msgs, end := drainRemote(t, call)
			assert.Len(t, msgs, count)
			assert.Equal(t, plugingate.CallResult, end.Reason, "%+v", end)
		})
	}
	wg.Wait()
	for _, call := range idle {
		call.End(plugingate.CallCanceled)
	}
	seen.mu.Lock()
	defer seen.mu.Unlock()
	assert.LessOrEqual(t, seen.peakMsgs, int64(plugingate.SurfaceConnectionWindowMessages))
	assert.LessOrEqual(t, seen.peakBytes, int64(plugingate.SurfaceConnectionWindowBytes))
	assert.Greater(t, seen.batchedMax, 1, "连续的小消息合并发送")
	assert.Less(t, seen.largestFrame, plugingate.MaxSurfaceCallMessageBytes+4096)
	t.Logf("peak %d messages, %d bytes; largest frame %d; at most %d messages in a frame", seen.peakMsgs, seen.peakBytes, seen.largestFrame, seen.batchedMax)
}

func TestRemoteCall_LimitsAndDuplicatesPerConnection(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	waiting := func(content string) plugingate.OpenCallRequest {
		req := callRequest("plain", pluginhosttest.CallArgs{Mode: "wait", Key: "w"})
		req.Surface.ContentID = content
		return req
	}
	first := waiting("c0")
	open := []plugingate.Call{openRemote(t, client, "box", first)}
	dup := waiting("c1")
	dup.CallID = first.CallID
	assert.Equal(t, plugingate.CallDuplicate, refusedRemote(t, client, "box", dup))
	select {
	case <-open[0].Done():
		t.Fatal("重复的标识不能影响已经打开的那一次")
	default:
	}
	for len(open) < plugingate.MaxCallsPerContent {
		open = append(open, openRemote(t, client, "box", waiting("c0")))
	}
	assert.Equal(t, plugingate.CallTooMany, refusedRemote(t, client, "box", waiting("c0")))
	for n := len(open); n < plugingate.MaxCallsPerConnection; n++ {
		open = append(open, openRemote(t, client, "box", waiting(fmt.Sprint("c", 1+n/plugingate.MaxCallsPerContent))))
	}
	assert.Equal(t, plugingate.CallTooMany, refusedRemote(t, client, "box", waiting("fresh")))
	assert.EqualValues(t, 1, d.dials.Load(), "同一台设备的调用共用一条连接")
	client.SetCallLinger(100 * time.Millisecond)
	for _, call := range open {
		call.End(plugingate.CallCanceled)
	}
	// 设备收到结束之后才腾出名额，刚结束就打开可能还会撞上限。
	var again plugingate.Call
	require.Eventually(t, func() bool {
		call, err := client.OpenCall(context.Background(), "box", waiting("again"))
		again = call
		return err == nil
	}, 10*time.Second, time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Zero(t, d.released.Load(), "还有调用打开时不归还")
	again.End(plugingate.CallCanceled)
	require.Eventually(t, func() bool { return d.released.Load() == 1 && d.openCalls() == 0 }, 10*time.Second, 5*time.Millisecond,
		"最后一次调用结束后归还连接")
	_, end := drainRemote(t, openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{})))
	assert.Equal(t, plugingate.CallResult, end.Reason)
	assert.EqualValues(t, 2, d.dials.Load())
}

// 归还的定时器响起时连接恰好又被借走再还回，这一次响起作废，由新的定时器归还。
func TestRemoteCall_GivenTheConnectionIsBorrowedAgainAsItsTimerFires_ThenItIsReturnedOnce(t *testing.T) {
	h, _, _, _, _, _, _, _, _, _ := newTestHandlers()
	ctx, conn := dialTestWire(t, h, protorpc.AuthState{Authenticated: true, Kind: "desktop"})
	var leases []*atomic.Int32
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		returned := &atomic.Int32{}
		leases = append(leases, returned)
		return pluginrpc.ConnLease{Caller: wirecall.On(conn), Release: func() { returned.Add(1) }}, nil
	}))
	client.SetCallLinger(time.Nanosecond)
	for range 20000 {
		giveBack, err := client.BorrowCallConn(ctx, "box")
		require.NoError(t, err)
		giveBack()
	}
	require.Eventually(t, func() bool { return leases[len(leases)-1].Load() > 0 }, 10*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	for _, returned := range leases {
		require.EqualValues(t, 1, returned.Load())
	}
}

// callGoroutines 列出还在处理设备间调用或停在插件调用里的协程。
func callGoroutines() []string {
	buf := make([]byte, 4<<20)
	var out []string
	for _, stack := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		for _, owner := range []string{"pluginrpc.(*wireCall)", "pluginrpc.(*callLink)", "pluginrpc.(*callServer)", "pluginhost.(*openCallRun)", "plugingate.(*Gate).openCall"} {
			if strings.Contains(stack, owner) {
				out = append(out, stack)
				break
			}
		}
	}
	return out
}

// 断线后不留协程、不留打开的插件调用。
func TestRemoteCall_GivenThePeerDisconnects_ThenNothingIsLeftBehind(t *testing.T) {
	require.Eventually(t, func() bool { return len(callGoroutines()) == 0 }, 15*time.Second, 20*time.Millisecond, "前面的测试还没有收尾")
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("desktop"))
	open := make([]plugingate.Call, 0, 18)
	for i := range 6 {
		open = append(open,
			openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: fmt.Sprint("e", i)})),
			openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "burst", Key: fmt.Sprint("s", i), Count: 100, Size: 8})),
			openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Mode: "wait", Key: fmt.Sprint("w", i)})))
	}
	require.NotEmpty(t, callGoroutines())
	d.dropConnections()
	for _, call := range open {
		<-call.Done()
	}
	for deadline := time.Now().Add(15 * time.Second); d.openCalls() > 0 || len(callGoroutines()) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("open calls: %d, goroutines:\n%s", d.openCalls(), strings.Join(callGoroutines(), "\n\n"))
		}
	}
	assert.EqualValues(t, 1, d.released.Load(), "断开的连接立即归还")
}

// 会话在 box 上，插件固定在 pin 上：路径多一跳，结果与结束的原因不变。
func TestRemoteCall_GivenAPluginPinnedToAThirdDevice_ThenItRunsThere(t *testing.T) {
	box, pin := newCallDevice(t, "box"), newCallDevice(t, "pin")
	box.pinTo(pin)
	client := pluginrpc.NewDeviceClient(box.dialer("relay_client"))

	_, end := drainRemote(t, openRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Key: "p", Payload: "hi"})))
	assert.Equal(t, plugingate.CallResult, end.Reason)
	assert.Contains(t, string(end.ResultJSON), "plain:hi")
	assert.True(t, pin.ran("p"))
	assert.False(t, box.ran("p"))

	pin.maxMessage = 10
	held := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
	assert.Equal(t, 10, held.Limits().MessageBytes, "固定设备给出的上限经会话所在设备传到界面")
	for i := range 50 {
		require.NoError(t, held.Send(waitCtx(t), callText(fmt.Sprint(i))))
		ev, err := held.Next(waitCtx(t))
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("echo:%d", i), ev.Message.Data)
	}
	held.End(plugingate.CallUIClosed)
	assert.Equal(t, string(plugingate.CallUIClosed), pin.waitNote(t, "end-k"))

	// 会话所在设备停用插件，原因一路传到插件与界面。
	off := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "off"}))
	pin.waitNote(t, "ready-off")
	box.update(func(g *plugingate.PluginGrant) { g.Enabled = false })
	_, end = drainRemote(t, off)
	assert.Equal(t, plugingate.CallDisabled, end.Reason)
	assert.Equal(t, string(plugingate.CallDisabled), pin.waitNote(t, "end-off"))
	box.update(func(g *plugingate.PluginGrant) { g.Enabled = true })

	lost := openRemote(t, client, "box", callRequest("live", pluginhosttest.CallArgs{Mode: "echo", Key: "lost"}))
	pin.waitNote(t, "ready-lost")
	pin.dropConnections()
	_, end = drainRemote(t, lost)
	assert.Equal(t, plugingate.CallConnectionLost, end.Reason, "第二跳断开")
	assert.Equal(t, string(plugingate.CallConnectionLost), pin.waitNote(t, "end-lost"))

	pin.offline.Store(true)
	assert.Equal(t, plugingate.CallDeviceOffline, refusedRemote(t, client, "box", callRequest("plain", pluginhosttest.CallArgs{Key: "gone"})))
	assert.False(t, box.ran("gone"), "绝不改用别的设备")
}

// 固定设备不看会话与授权，但按自己现在的定义重新核对。
func TestRemoteCall_ThePinnedDeviceChecksWhatItCanSee(t *testing.T) {
	pin := newCallDevice(t, "pin")
	client := pluginrpc.NewDeviceClient(pin.dialer("agentred"))
	here := func(g *plugingate.PluginGrant) {
		*g = plugingate.PluginGrant{SyncID: callPlugin, Version: "1", Enabled: true,
			Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "pin"}}
	}
	open := func(tool string, activated bool) (plugingate.Call, error) {
		return client.OpenPinnedCall(waitCtx(t), "pin", plugingate.RouteOpenCallRequest{
			PluginSyncID: callPlugin, Tool: tool, Arguments: json.RawMessage(`{"key":"n"}`), ConversationID: "conv-elsewhere", UserActivated: activated,
		})
	}
	for name, tc := range map[string]struct {
		edit      func(*plugingate.PluginGrant)
		tool      string
		activated bool
		want      plugingate.CallCode
	}{
		"disabled there":              {func(g *plugingate.PluginGrant) { g.Enabled = false }, "plain", true, plugingate.CallDisabled},
		"tool off there":              {func(g *plugingate.PluginGrant) { g.ToolModes = map[string]string{"plain": "off"} }, "plain", true, plugingate.CallToolOff},
		"tool hidden from UI":         {nil, "agent_only", true, plugingate.CallToolNotFound},
		"no click for an agent tool":  {nil, "plain", false, plugingate.CallNeedsUser},
		"follows the session instead": {func(g *plugingate.PluginGrant) { g.Placement = syncwire.PluginPlacement{} }, "plain", true, plugingate.CallUnavailable},
		"pinned to yet another device": {func(g *plugingate.PluginGrant) { g.Placement.DeviceFingerprint = "fourth" },
			"plain", true, plugingate.CallUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			pin.update(here)
			if tc.edit != nil {
				pin.update(tc.edit)
			}
			_, err := open(tc.tool, tc.activated)
			assert.Equal(t, tc.want, refusalCode(t, err))
		})
	}
	assert.False(t, pin.ran("n"))
	pin.update(here)
	call, err := open("plain", true)
	require.NoError(t, err)
	_, end := drainRemote(t, call)
	assert.Equal(t, plugingate.CallResult, end.Reason)
}

// 插件自带页面走同一个调用：授权与审批照旧，审批没有时限且可以取消。
func TestRemoteCall_GivenAPluginPage_ThenGrantAndApprovalStillApply(t *testing.T) {
	d := newCallDevice(t, "box")
	client := pluginrpc.NewDeviceClient(d.dialer("relay_client"))
	page := func() plugingate.OpenCallRequest {
		req := callRequest("plain", pluginhosttest.CallArgs{Key: "page", Payload: "p"})
		req.Surface, req.Page = nil, &plugingate.CallPage{CallID: "page-1"}
		return req
	}
	assert.Equal(t, plugingate.CallDisabled, refusedRemote(t, client, "box", page()), "没有获得授权的 agent 所在会话")
	d.update(func(g *plugingate.PluginGrant) { g.AgentSyncIDs = []string{"ag-stranger"} })
	forged := page()
	forged.Page.CallID = "page-2"
	_, err := client.OpenCall(waitCtx(t), "box", forged)
	assert.Equal(t, pluginrpc.ReasonInvalidParams, pluginrpc.ReasonOf(err))

	_, end := drainRemote(t, openRemote(t, client, "box", page()))
	assert.False(t, end.IsError)
	assert.Contains(t, string(end.ResultJSON), "plain:p")

	d.approve = func(context.Context) agenttool.Decision { return agenttool.Decision{Kind: agenttool.DecisionDeny} }
	_, end = drainRemote(t, openRemote(t, client, "box", page()))
	assert.True(t, end.IsError)
	assert.Contains(t, string(end.ResultJSON), "用户拒绝")

	asked, gone := make(chan struct{}), make(chan struct{})
	d.mu.Lock()
	d.approve = func(ctx context.Context) agenttool.Decision {
		close(asked)
		<-ctx.Done()
		close(gone)
		return agenttool.Decision{}
	}
	d.mu.Unlock()
	call := openRemote(t, client, "box", page())
	<-asked
	call.End(plugingate.CallUIClosed)
	<-gone
	d.update(func(g *plugingate.PluginGrant) { g.Enabled = false })
	_, err = client.OpenCall(waitCtx(t), "box", page())
	assert.Equal(t, pluginrpc.ReasonPluginDisabled, pluginrpc.ReasonOf(err))
}

// rawPeer 直接收发帧，扮演不守约定的界面一侧或执行设备。
type rawPeer struct {
	conn *protorpc.Conn
	ends chan *agentrewire.PluginCallEndNotification
}

func newRawPeer(conn *protorpc.Conn) *rawPeer {
	p := &rawPeer{conn: conn, ends: make(chan *agentrewire.PluginCallEndNotification, 16)}
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if end := n.GetPluginCallEnd(); end != nil {
			p.ends <- end
		}
		return nil
	})
	return p
}

func (p *rawPeer) messages(t *testing.T, id string, msgs ...*agentrewire.PluginCallMessage) {
	t.Helper()
	require.NoError(t, p.conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallMessages{
		PluginCallMessages: &agentrewire.PluginCallMessagesNotification{CallId: id, Messages: msgs},
	}}))
}

func (p *rawPeer) end(t *testing.T, end *agentrewire.PluginCallEndNotification) {
	t.Helper()
	require.NoError(t, p.conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallEnd{PluginCallEnd: end}}))
}

func (p *rawPeer) waitEnd(t *testing.T) *agentrewire.PluginCallEndNotification {
	t.Helper()
	select {
	case end := <-p.ends:
		return end
	case <-time.After(10 * time.Second):
		t.Fatal("等待调用结束通知超时")
		return nil
	}
}

func rawText(seq uint64, data string) *agentrewire.PluginCallMessage {
	return &agentrewire.PluginCallMessage{Seq: seq, Type: "text", Data: []byte(data)}
}

// 界面一侧不守约定时，只结束那一次调用，并说明原因。
func TestRemoteCall_GivenAPeerThatBreaksTheRules_ThenOnlyThatCallEnds(t *testing.T) {
	d := newCallDevice(t, "box")
	peer := newRawPeer(d.connect("relay_client"))
	open := func(tool, mode, key string) string {
		req := callRequest(tool, pluginhosttest.CallArgs{Mode: mode, Key: key})
		_, err := wirecall.PluginCallOpen(waitCtx(t), wirecall.On(peer.conn), &agentrewire.PluginCallOpenRequest{
			CallId: req.CallID, ConversationId: "conv-1", PluginSyncId: callPlugin, Tool: tool, ArgumentsJson: req.Arguments,
			Origin: &agentrewire.PluginCallOpenRequest_Surface{Surface: &agentrewire.PluginCallSurface{
				Placement: "tag", Name: "quill", ContentId: req.CallID, UserActivated: true,
			}},
		})
		require.NoError(t, err)
		return req.CallID
	}
	healthy := open("live", "echo", "healthy")
	// 等插件进程真正登记好 healthy 调用，再做后续违规子用例与结束通知。
	d.waitNote(t, "ready-healthy")
	burst := make([]*agentrewire.PluginCallMessage, 0, plugingate.SurfaceCallWindowMessages+1)
	for i := range plugingate.SurfaceCallWindowMessages + 1 {
		burst = append(burst, rawText(uint64(i+1), "x"))
	}
	for _, tc := range []struct {
		name       string
		tool, mode string
		send       []*agentrewire.PluginCallMessage
		want       plugingate.CallCode
	}{
		{"binary message", "live", "echo", []*agentrewire.PluginCallMessage{{Seq: 1, Type: "binary", Data: []byte{0xff}}}, plugingate.CallBinaryUnsupported},
		{"not UTF-8", "live", "echo", []*agentrewire.PluginCallMessage{{Seq: 1, Type: "text", Data: []byte{0xff}}}, plugingate.CallInvalidMessage},
		{"oversized message", "live", "echo", []*agentrewire.PluginCallMessage{rawText(1, strings.Repeat("x", plugingate.MaxSurfaceCallMessageBytes+1))}, plugingate.CallMessageTooLarge},
		{"a message was lost", "live", "echo", []*agentrewire.PluginCallMessage{rawText(2, "x")}, plugingate.CallConnectionLost},
		{"ignores the window", "live", "stuck_receive", burst, plugingate.CallOverflow},
		{"ordinary tool", "plain", "wait", []*agentrewire.PluginCallMessage{rawText(1, "x")}, plugingate.CallNotHeldOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := open(tc.tool, tc.mode, strings.ReplaceAll(tc.name, " ", "-"))
			peer.messages(t, id, tc.send...)
			end := peer.waitEnd(t)
			assert.Equal(t, id, end.GetCallId())
			assert.Equal(t, string(tc.want), end.GetReason())
		})
	}
	// 不认识的标识一律忽略；对方编造的原因按取消处理。
	peer.messages(t, "nobody", rawText(1, "x"))
	peer.end(t, &agentrewire.PluginCallEndNotification{CallId: "nobody", Reason: "canceled"})
	peer.end(t, &agentrewire.PluginCallEndNotification{CallId: healthy, Reason: "made up"})
	assert.Equal(t, "canceled", d.waitNote(t, "end-healthy"))
	require.Eventually(t, func() bool { return d.openCalls() == 0 }, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, peer.ends, "对方先结束的不回")
}

// 中继积压溢出会丢帧：界面一侧发现少了消息时按连接中断处理，不当作完整的结果。
func TestRemoteCall_GivenFramesWereDroppedOnTheWay_ThenItIsNotTakenAsComplete(t *testing.T) {
	near, far := memPipePair()
	registry := protorpc.NewRegistry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_OPEN),
		func() *agentrewire.PluginCallOpenRequest { return &agentrewire.PluginCallOpenRequest{} },
		func(context.Context, *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
			return &agentrewire.PluginCallOpenResponse{HeldOpen: true, MaxMessageBytes: 10, WindowBytes: 100, WindowMessages: 2,
				ConnectionWindowBytes: 100, ConnectionWindowMessages: 2}, nil
		})
	device := protorpc.NewConn(far, registry)
	conn := protorpc.NewConn(near, protorpc.NewRegistry())
	go device.Serve(context.Background())
	go conn.Serve(context.Background())
	t.Cleanup(func() { _ = conn.Close() })
	peer := newRawPeer(device)
	client := pluginrpc.NewDeviceClient(pluginrpc.DialerFunc(func(context.Context, string) (pluginrpc.ConnLease, error) {
		return pluginrpc.ConnLease{Caller: wirecall.On(conn)}, nil
	}))

	req := callRequest("live", pluginhosttest.CallArgs{})
	short := openRemote(t, client, "box", req)
	assert.Equal(t, plugingate.CallLimits{MessageBytes: 10, WindowBytes: 100, WindowMessages: 2}, short.Limits(), "以那台设备告知的为准")
	peer.messages(t, req.CallID, rawText(1, "one"))
	peer.end(t, &agentrewire.PluginCallEndNotification{CallId: req.CallID, Reason: "result", ResultJson: []byte(`{}`), Messages: 2})
	msgs, end := drainRemote(t, short)
	assert.Equal(t, []string{"one"}, msgs)
	assert.Equal(t, plugingate.CallConnectionLost, end.Reason)

	req = callRequest("live", pluginhosttest.CallArgs{})
	gap := openRemote(t, client, "box", req)
	peer.messages(t, req.CallID, rawText(2, "two"))
	_, end = drainRemote(t, gap)
	assert.Equal(t, plugingate.CallConnectionLost, end.Reason)
	assert.Equal(t, "connection_lost", (<-peer.ends).GetReason(), "执行设备也要收尾")

	// 单条大小与未确认量以打开时告知的为准。
	req = callRequest("live", pluginhosttest.CallArgs{})
	limited := openRemote(t, client, "box", req)
	assert.Equal(t, plugingate.CallMessageTooLarge, refusalCode(t, limited.Send(waitCtx(t), callText("12345678901"))))
	require.NoError(t, limited.Send(waitCtx(t), callText("1")))
	require.NoError(t, limited.Send(waitCtx(t), callText("2")))
	blocked, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, limited.Send(blocked, callText("3")), context.DeadlineExceeded)
	require.NoError(t, device.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PluginCallAck{
		PluginCallAck: &agentrewire.PluginCallAckNotification{CallId: req.CallID, Bytes: 1, Messages: 1},
	}}))
	require.NoError(t, limited.Send(waitCtx(t), callText("3")))
	limited.End(plugingate.CallCanceled)
}
