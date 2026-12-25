package plugingate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const callPlugin = "plg-calls"

// TestCallPluginProcess 是 re-exec 出来的假插件进程的入口。
func TestCallPluginProcess(*testing.T) { pluginhosttest.RunStdioHelper() }

type fakeSurfaces struct {
	mu      sync.Mutex
	plugins []syncwire.PluginUIHolder
}

func (f *fakeSurfaces) SurfacePlugins(context.Context) ([]syncwire.PluginUIHolder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]syncwire.PluginUIHolder(nil), f.plugins...), nil
}

func surfaceUI(claims ...syncwire.PluginUIClaim) *syncwire.PluginManifestUI {
	return &syncwire.PluginManifestUI{
		API:    syncwire.PluginUIAPIVersion,
		Entry:  syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"},
		Claims: claims,
	}
}

var (
	quillTag  = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}
	sketchCMD = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementFence, Name: "Sketch"}
)

// callEnv 是一台执行设备：真实的插件进程，会话的 agent 没有获得任何授权。
type callEnv struct {
	gate     *Gate
	host     *pluginhost.Host
	grants   *fakeGrants
	surfaces *fakeSurfaces
	approver *fakeApprover
	router   *fakeRouter
	sessions map[string]Session
	stateDir string
	def      func(version string) pluginhost.Definition
}

func newCallEnv(t *testing.T) *callEnv {
	t.Helper()
	env := &callEnv{
		stateDir: t.TempDir(),
		surfaces: &fakeSurfaces{plugins: []syncwire.PluginUIHolder{{SyncID: callPlugin, UI: surfaceUI(quillTag, sketchCMD)}}},
		approver: &fakeApprover{},
		router:   newFakeRouter(),
		sessions: map[string]Session{"conv-1": {ConversationID: "conv-1", AgentSyncID: "ag-stranger"}},
	}
	env.grants = newFakeGrants(env.grant(nil))
	command, args, vars := pluginhosttest.StdioServer("TestCallPluginProcess", env.stateDir)
	env.def = func(version string) pluginhost.Definition {
		return pluginhost.Definition{
			SyncID: callPlugin, Key: "calls", Version: version, Enabled: true, Resident: true,
			Plugin: &pluginspec.Plugin{Name: "calls", Version: version, Servers: map[string]pluginspec.MCPServer{
				"main": {Type: pluginspec.ServerTypeStdio, Command: command, Args: args, Env: vars},
			}},
		}
	}
	env.host = pluginhost.New(pluginhost.Options{})
	t.Cleanup(func() { _ = env.host.Close(context.Background()) })
	env.host.Apply([]pluginhost.Definition{env.def("1")})
	require.NoError(t, env.host.WaitSettled(callCtx(t)))
	require.Equal(t, pluginhost.StateReady, env.host.Status(callPlugin).State, env.host.Log(callPlugin))
	env.gate = New(Options{
		Host: env.host, Calls: env.host, Grants: env.grants, Surfaces: env.surfaces, Approver: env.approver, Router: env.router,
		SessionLookup: sessionLookupFunc(func(_ context.Context, id string) (Session, bool, error) {
			s, ok := env.sessions[id]
			return s, ok, nil
		}),
	})
	return env
}

func (e *callEnv) grant(modes map[string]string) PluginGrant {
	return PluginGrant{SyncID: callPlugin, Key: "calls", Version: "1", Enabled: true, ToolModes: modes}
}

func callCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

var callSeq struct {
	sync.Mutex
	n int
}

// request 是一次有真实点击的调用，标识各不相同。
func request(tool string, args pluginhosttest.CallArgs) OpenCallRequest {
	callSeq.Lock()
	callSeq.n++
	id := fmt.Sprintf("call-%d", callSeq.n)
	callSeq.Unlock()
	raw, _ := json.Marshal(args)
	return OpenCallRequest{
		ConnectionID: "ui", CallID: id, ConversationID: "conv-1", PluginSyncID: callPlugin, Tool: tool, Arguments: raw,
		Surface: &CallSurface{Claim: quillTag, ContentID: id, UserActivated: true},
	}
}

func (e *callEnv) open(t *testing.T, req OpenCallRequest) Call {
	t.Helper()
	call, err := e.gate.OpenCall(context.Background(), req)
	require.NoError(t, err)
	return call
}

func (e *callEnv) refused(t *testing.T, req OpenCallRequest) CallCode {
	t.Helper()
	_, err := e.gate.OpenCall(callCtx(t), req)
	return codeOf(t, err)
}

func codeOf(t *testing.T, err error) CallCode {
	t.Helper()
	var refused *CallError
	require.ErrorAs(t, err, &refused)
	require.NotEmpty(t, refused.Message)
	return refused.Code
}

func drainCall(t *testing.T, call Call) ([]string, CallEnd) {
	t.Helper()
	var got []string
	for {
		ev, err := call.Next(callCtx(t))
		require.NoError(t, err)
		if ev.End != nil {
			return got, *ev.End
		}
		got = append(got, ev.Message.Data)
	}
}

func (e *callEnv) waitNote(t *testing.T, name string) string {
	t.Helper()
	var line string
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(filepath.Join(e.stateDir, name)) //nolint:gosec // G304: 测试读临时目录
		line = strings.TrimSpace(string(raw))
		return err == nil && strings.HasSuffix(string(raw), "\n")
	}, 10*time.Second, 5*time.Millisecond, name)
	return line
}

func (e *callEnv) ran(key string) bool {
	_, err := os.Stat(filepath.Join(e.stateDir, "runs-"+key))
	return err == nil
}

func text(data string) CallMessage { return CallMessage{Type: CallMessageText, Data: data} }

func TestOpenCall_GivenAClick_ThenAnAskToolRunsWithoutGrantOrApproval(t *testing.T) {
	env := newCallEnv(t)
	call := env.open(t, request("plain", pluginhosttest.CallArgs{Payload: "hi"}))
	assert.False(t, call.HeldOpen())
	msgs, end := drainCall(t, call)
	assert.Empty(t, msgs)
	assert.Equal(t, CallResult, end.Reason)
	assert.False(t, end.IsError)
	assert.JSONEq(t, `{"content":[{"type":"text","text":"plain:hi:held=false:token=false"}]}`, string(end.ResultJSON))
	assert.Zero(t, env.approver.count(), "界面里点击就是同意")
}

func TestOpenCall_GivenAHeldOpenTool_ThenMessagesFlowInOrderAndItEndsOnce(t *testing.T) {
	env := newCallEnv(t)
	call := env.open(t, request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "h"}))
	require.True(t, call.HeldOpen())
	for i := range 20 {
		require.NoError(t, call.Send(callCtx(t), text(fmt.Sprint(i))))
		ev, err := call.Next(callCtx(t))
		require.NoError(t, err)
		require.Nil(t, ev.End)
		require.Equal(t, text(fmt.Sprintf("echo:%d", i)), ev.Message)
	}
	assert.Equal(t, CallMessageTooLarge, codeOf(t, call.Send(callCtx(t), text(strings.Repeat("x", MaxSurfaceCallMessageBytes+1)))))
	assert.Equal(t, CallBinaryUnsupported, codeOf(t, call.Send(callCtx(t), CallMessage{Type: "binary", Data: "AA=="})))
	assert.Equal(t, CallInvalidMessage, codeOf(t, call.Send(callCtx(t), text("\xff"))))
	require.NoError(t, call.Send(callCtx(t), text("bye")))
	msgs, end := drainCall(t, call)
	assert.Empty(t, msgs)
	assert.Equal(t, CallResult, end.Reason)
	_, again := drainCall(t, call)
	assert.Equal(t, end, again)
	assert.Equal(t, CallNotOpen, codeOf(t, call.Send(callCtx(t), text("late"))))
}

func TestOpenCall_ChecksOnTheExecutingDevice(t *testing.T) {
	env := newCallEnv(t)
	env.sessions["conv-archived"] = Session{ConversationID: "conv-archived", ReadOnly: true}
	env.surfaces.plugins = []syncwire.PluginUIHolder{
		{SyncID: "plg-later", ClaimedAt: 1, UI: surfaceUI(syncwire.PluginUIClaim{Placement: "tag", Name: "shared"})},
		{SyncID: callPlugin, UI: surfaceUI(quillTag, sketchCMD, syncwire.PluginUIClaim{Placement: "tag", Name: "shared"})},
	}
	env.grants.Set(env.grant(map[string]string{"plain": ToolModeOff, "ui_live": ToolModeOff}))
	claim := func(c syncwire.PluginUIClaim) func(*OpenCallRequest) {
		return func(r *OpenCallRequest) { r.Surface.Claim = c }
	}
	for name, tc := range map[string]struct {
		tool string
		edit func(*OpenCallRequest)
		want CallCode
	}{
		"tool turned off":               {"plain", nil, CallToolOff},
		"UI-only tool turned off":       {"ui_live", nil, CallToolOff},
		"tool of another plugin":        {"nope", nil, CallToolNotFound},
		"tool only for the agent":       {"agent_only", nil, CallToolNotFound},
		"internal receive tool":         {pluginhost.ReceiveToolName, nil, CallToolNotFound},
		"internal event tool":           {pluginhost.EventToolName, nil, CallToolNotFound},
		"archived session":              {"live", func(r *OpenCallRequest) { r.ConversationID = "conv-archived" }, CallSessionReadOnly},
		"unknown session":               {"live", func(r *OpenCallRequest) { r.ConversationID = "conv-gone" }, CallSessionReadOnly},
		"content nobody claims":         {"live", claim(syncwire.PluginUIClaim{Placement: "tag", Name: "other"}), CallNotClaimed},
		"content another plugin has":    {"live", claim(syncwire.PluginUIClaim{Placement: "tag", Name: "shared"}), CallNotClaimed},
		"same name in another position": {"live", claim(syncwire.PluginUIClaim{Placement: "fence", Name: "quill"}), CallNotClaimed},
		"uninstalled plugin":            {"live", func(r *OpenCallRequest) { r.PluginSyncID = "plg-gone" }, CallDisabled},
		"arguments that are no object":  {"live", func(r *OpenCallRequest) { r.Arguments = json.RawMessage(`[1]`) }, CallInvalidArgs},
		"oversized arguments":           {"live", func(r *OpenCallRequest) { r.Arguments = json.RawMessage(`{"a":"` + strings.Repeat("x", 1<<20) + `"}`) }, CallArgsTooLarge},
		"unknown option":                {"live", func(r *OpenCallRequest) { r.Options = map[string]string{"delivery": "latest"} }, CallUnsupportedOption},
		"no origin":                     {"live", func(r *OpenCallRequest) { r.Surface = nil }, CallInvalidArgs},
	} {
		t.Run(name, func(t *testing.T) {
			req := request(tc.tool, pluginhosttest.CallArgs{Mode: "echo", Key: "never"})
			if tc.edit != nil {
				tc.edit(&req)
			}
			assert.Equal(t, tc.want, env.refused(t, req))
		})
	}
	assert.False(t, env.ran("never"), "被拒的调用不能到达插件")

	// 代码块的语言名不分大小写。
	req := request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "fence"})
	req.Surface.Claim = syncwire.PluginUIClaim{Placement: "fence", Name: "SKETCH"}
	env.open(t, req).End(CallCanceled)

	disabled := env.grant(nil)
	disabled.Enabled = false
	env.grants.Set(disabled)
	assert.Equal(t, CallDisabled, env.refused(t, request("live", pluginhosttest.CallArgs{Mode: "echo"})))
}

func TestOpenCall_GivenNoClick_ThenOnlyHarmlessToolsRun(t *testing.T) {
	for _, tc := range []struct {
		tool, mode string
		want       CallCode // 空表示放行
	}{
		{"plain", ToolModeAllow, CallNeedsUser},
		{"plain", ToolModeAsk, CallNeedsUser},
		{"read_only", ToolModeAllow, ""},
		{"read_only", ToolModeAsk, CallNeedsUser},
		{"read_only", "", CallNeedsUser},
		{"ui_live", "", ""},
		{"ui_live", ToolModeAsk, ""},
	} {
		t.Run(tc.tool+"/"+tc.mode, func(t *testing.T) {
			env := newCallEnv(t)
			env.grants.Set(env.grant(map[string]string{tc.tool: tc.mode}))
			req := request(tc.tool, pluginhosttest.CallArgs{Mode: "echo", Key: "auto"})
			req.Surface.UserActivated = false
			if tc.want != "" {
				assert.Equal(t, tc.want, env.refused(t, req))
				assert.False(t, env.ran("auto"))
				return
			}
			call := env.open(t, req)
			env.waitNote(t, "runs-auto")
			call.End(CallCanceled)
			assert.Zero(t, env.approver.count())
		})
	}
}

func TestOpenCall_GivenAnOpenCall_ThenEachCauseEndsItOnceWithItsReasonOnBothSides(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(env *callEnv, call Call, cancel context.CancelFunc)
		want CallCode
	}{
		{"user cancels", func(_ *callEnv, call Call, _ context.CancelFunc) { call.End(CallCanceled) }, CallCanceled},
		{"context canceled", func(_ *callEnv, _ Call, cancel context.CancelFunc) { cancel() }, CallCanceled},
		{"UI closes", func(_ *callEnv, call Call, _ context.CancelFunc) { call.End(CallUIClosed) }, CallUIClosed},
		{"plugin disabled", func(env *callEnv, _ Call, _ context.CancelFunc) {
			g := env.grant(nil)
			g.Enabled = false
			env.grants.Set(g)
			env.gate.EndRevokedCalls(context.Background())
		}, CallDisabled},
		{"plugin uninstalled", func(env *callEnv, _ Call, _ context.CancelFunc) {
			env.grants.Delete(callPlugin)
			env.gate.EndRevokedCalls(context.Background())
		}, CallDisabled},
		{"tool turned off", func(env *callEnv, _ Call, _ context.CancelFunc) {
			env.grants.Set(env.grant(map[string]string{"live": ToolModeOff}))
			env.gate.EndRevokedCalls(context.Background())
		}, CallToolOff},
		{"plugin updated", func(env *callEnv, _ Call, _ context.CancelFunc) {
			env.host.Apply([]pluginhost.Definition{env.def("2")})
		}, CallRestarted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCallEnv(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			call, err := env.gate.OpenCall(ctx, request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
			require.NoError(t, err)
			env.waitNote(t, "ready-k")
			tc.do(env, call, cancel)
			_, end := drainCall(t, call)
			assert.Equal(t, tc.want, end.Reason)
			call.End(CallToolOff)
			_, again := drainCall(t, call)
			assert.Equal(t, tc.want, again.Reason, "只有第一个原因算数")
			assert.Equal(t, string(tc.want), env.waitNote(t, "end-k"))
		})
	}

	t.Run("revoking an agent or turning another tool off changes nothing", func(t *testing.T) {
		env := newCallEnv(t)
		g := env.grant(nil)
		g.AgentSyncIDs = []string{"ag-stranger"}
		env.grants.Set(g)
		call := env.open(t, request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
		env.grants.Set(env.grant(map[string]string{"plain": ToolModeOff}))
		env.gate.EndRevokedCalls(context.Background())
		require.NoError(t, call.Send(callCtx(t), text("still")))
		ev, err := call.Next(callCtx(t))
		require.NoError(t, err)
		assert.Equal(t, "echo:still", ev.Message.Data)
	})
}

// 工具在核对之后、送给插件之前被关闭：这次调用不能打开，也不能漏过去。
func TestOpenCall_GivenTheToolIsTurnedOffWhileOpening_ThenItIsRefusedWithThatReason(t *testing.T) {
	env := newCallEnv(t)
	entered, release := make(chan struct{}), make(chan struct{})
	env.gate.callHost = callHostFunc(func(ctx context.Context, syncID, tool string, args json.RawMessage, opts pluginhost.OpenCallOptions) (*pluginhost.PluginCall, error) {
		close(entered)
		<-release
		// 即便宿主没有理会取消，打开好的调用也要立刻结束。
		return env.host.OpenCall(context.WithoutCancel(ctx), syncID, tool, args, opts)
	})
	result := make(chan error, 1)
	go func() {
		_, err := env.gate.OpenCall(context.Background(), request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
		result <- err
	}()
	<-entered
	env.grants.Set(env.grant(map[string]string{"live": ToolModeOff}))
	env.gate.EndRevokedCalls(context.Background())
	close(release)
	assert.Equal(t, CallToolOff, codeOf(t, <-result))
}

type callHostFunc func(ctx context.Context, syncID, tool string, args json.RawMessage, opts pluginhost.OpenCallOptions) (*pluginhost.PluginCall, error)

func (f callHostFunc) OpenCall(ctx context.Context, syncID, tool string, args json.RawMessage, opts pluginhost.OpenCallOptions) (*pluginhost.PluginCall, error) {
	return f(ctx, syncID, tool, args, opts)
}

func TestOpenCall_GivenASlowReceiver_ThenOnlyItsOwnCallPauses(t *testing.T) {
	env := newCallEnv(t)
	slow := env.open(t, request("live", pluginhosttest.CallArgs{Mode: "burst", Key: "slow", Count: 100, Size: 8}))
	env.waitNote(t, "sent-slow")
	other := env.open(t, request("live", pluginhosttest.CallArgs{Mode: "echo", Key: "other"}))
	for i := range 40 {
		require.NoError(t, other.Send(callCtx(t), text(fmt.Sprint(i))))
		ev, err := other.Next(callCtx(t))
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("echo:%d", i), ev.Message.Data)
	}
	raw, err := os.ReadFile(filepath.Join(env.stateDir, "sent-slow"))
	require.NoError(t, err)
	assert.LessOrEqual(t, strings.Count(string(raw), "\n"), SurfaceCallWindowMessages, "没人接收时插件要停下来")

	msgs, end := drainCall(t, slow)
	require.Len(t, msgs, 100)
	for i, m := range msgs {
		require.Equal(t, pluginhosttest.Numbered(i, 8), m)
	}
	assert.Equal(t, CallResult, end.Reason)
}

func TestOpenCall_LimitsPerContentAndConnection(t *testing.T) {
	env := newCallEnv(t)
	waiting := func(content string) OpenCallRequest {
		req := request("plain", pluginhosttest.CallArgs{Mode: "wait", Key: "w"})
		req.Surface.ContentID = content
		return req
	}
	var open []Call
	first := waiting("c0")
	open = append(open, env.open(t, first))
	dup := waiting("c1")
	dup.CallID = first.CallID
	assert.Equal(t, CallDuplicate, env.refused(t, dup))
	elsewhere := waiting("c0")
	elsewhere.CallID, elsewhere.ConnectionID = first.CallID, "another-connection"
	env.open(t, elsewhere).End(CallCanceled)

	for len(open) < MaxCallsPerContent {
		open = append(open, env.open(t, waiting("c0")))
	}
	assert.Equal(t, CallTooMany, env.refused(t, waiting("c0")))
	for n := len(open); n < MaxCallsPerConnection; n++ {
		open = append(open, env.open(t, waiting(fmt.Sprintf("c%d", 1+n/MaxCallsPerContent))))
	}
	assert.Equal(t, CallTooMany, env.refused(t, waiting("fresh")))

	// 结束就腾出位置，不等界面取走结束。
	open[0].End(CallCanceled)
	require.Eventually(t, func() bool {
		call, err := env.gate.OpenCall(context.Background(), waiting("fresh"))
		if err != nil {
			return false
		}
		call.End(CallCanceled)
		return true
	}, 5*time.Second, 10*time.Millisecond)
	for _, call := range open {
		call.End(CallCanceled)
	}
}

func TestOpenCall_GivenAnOversizedResult_ThenItIsAnErrorNotTruncated(t *testing.T) {
	env := newCallEnv(t)
	_, end := drainCall(t, env.open(t, request("plain", pluginhosttest.CallArgs{Mode: "big_result", Size: MaxSurfaceCallResultBytes + 1})))
	assert.Equal(t, CallPluginError, end.Reason)
	assert.Empty(t, end.ResultJSON)
}

// 固定设备：会话所在设备核对权限后转给它，够不着时立即返回，不改用本机。
func TestOpenCall_GivenAPluginPinnedElsewhere_ThenItGoesThroughTheRouter(t *testing.T) {
	env := newCallEnv(t)
	pinned := env.grant(nil)
	pinned.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:box"}
	env.grants.Set(pinned)

	assert.Equal(t, CallDeviceOffline, env.refused(t, request("plain", pluginhosttest.CallArgs{Key: "p"})))

	online := RemotePluginStatus{Online: true, Status: pluginhost.Status{State: pluginhost.StateReady, Tools: []pluginhost.Tool{
		{Name: "plain"}, {Name: "ui_live", Hidden: true}, {Name: pluginhost.ReceiveToolName, Hidden: true}, {Name: "srv__" + pluginhost.EventToolName, Hidden: true},
	}}}
	env.router.statuses["sha256:box|"+callPlugin] = online
	for _, internal := range []string{pluginhost.ReceiveToolName, "srv__" + pluginhost.EventToolName} {
		assert.Equal(t, CallToolNotFound, env.refused(t, request(internal, pluginhosttest.CallArgs{})))
	}
	noClick := request("plain", pluginhosttest.CallArgs{})
	noClick.Surface.UserActivated = false
	assert.Equal(t, CallNeedsUser, env.refused(t, noClick))
	assert.Empty(t, env.router.opened)

	req := request("plain", pluginhosttest.CallArgs{Key: "p"})
	assert.Equal(t, CallDeviceOffline, env.refused(t, req))
	require.Len(t, env.router.opened, 1)
	assert.Equal(t, RouteOpenCallRequest{
		PluginSyncID: callPlugin, Tool: "plain", Arguments: req.Arguments, ConversationID: "conv-1", UserActivated: true,
	}, env.router.opened[0])
	assert.False(t, env.ran("p"), "绝不回退到本机")
}

// 插件自带页面走同一个入口：来源、授权与审批照旧，审批期间可以取消，拒绝是 isError 的结果。
func TestOpenCall_GivenAPluginPage_ThenGrantAndApprovalStillApply(t *testing.T) {
	env := newCallEnv(t)
	page := func() OpenCallRequest {
		req := request("plain", pluginhosttest.CallArgs{Payload: "p"})
		req.Surface, req.Page = nil, &CallPage{CallID: "page-1"}
		return req
	}
	assert.Equal(t, CallPageRefused, env.refused(t, page()), "没有登记过的页面")
	env.gate.RegisterPageCallWithVersion("conv-1", "page-1", callPlugin, "1")
	assert.Equal(t, CallDisabled, env.refused(t, page()), "没有获得授权的 agent 所在会话")

	granted := env.grant(nil)
	granted.AgentSyncIDs = []string{"ag-stranger"}
	env.grants.Set(granted)
	_, end := drainCall(t, env.open(t, page()))
	assert.Equal(t, CallResult, end.Reason)
	assert.Contains(t, string(end.ResultJSON), "plain:p")
	assert.Equal(t, 1, env.approver.count())

	env.approver.askFn = func(context.Context, ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionDeny}, nil
	}
	_, end = drainCall(t, env.open(t, page()))
	assert.True(t, end.IsError)
	assert.Contains(t, string(end.ResultJSON), "用户拒绝")

	asked, gone := make(chan struct{}), make(chan struct{})
	env.approver.askFn = func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		close(asked)
		<-ctx.Done()
		close(gone)
		return agenttool.Decision{}, ctx.Err()
	}
	call := env.open(t, page())
	<-asked
	call.End(CallUIClosed)
	_, end = drainCall(t, call)
	assert.Equal(t, CallUIClosed, end.Reason)
	<-gone

	updated := granted
	updated.Version = "2"
	env.grants.Set(updated)
	assert.Equal(t, CallPageRefused, env.refused(t, page()), "插件更新后的旧页面")

	tooLarge := page()
	tooLarge.Arguments = json.RawMessage(`{"a":"` + strings.Repeat("x", MaxPageCallArgsBytes) + `"}`)
	assert.Equal(t, CallArgsTooLarge, env.refused(t, tooLarge))
}

// 认不出的错误不把原文交给界面，它可能带有内部地址。
func TestAsCallError_KeepsInternalDetailsOutOfTheMessage(t *testing.T) {
	for _, err := range []error{
		errors.New("dial tcp 10.0.0.42:7456: refused"),
		&pluginhost.UnavailableError{SyncID: "plg", State: pluginhost.StateFailed, Reason: "dial tcp 10.0.0.42:7456"},
	} {
		got := AsCallError(err)
		assert.NotContains(t, got.Error(), "10.0.0.42")
		assert.ErrorIs(t, got, err, "原文留给日志")
	}
}

func TestOpenCall_LogsThePluginVersionAndTheOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		modes   map[string]string
		outcome CallCode
	}{
		"finished": {outcome: CallResult},
		"refused":  {modes: map[string]string{"plain": ToolModeOff}, outcome: CallToolOff},
	} {
		t.Run(name, func(t *testing.T) {
			env := newCallEnv(t)
			env.grants.Set(env.grant(tc.modes))
			core, recorded := observer.New(zapcore.InfoLevel)
			ctx := logger.WithContextLogger(callCtx(t), zap.New(core))

			call, err := env.gate.OpenCall(ctx, request("plain", pluginhosttest.CallArgs{}))
			if err == nil {
				<-call.Done()
			}

			require.Eventually(t, func() bool {
				return recorded.FilterMessage("plugingate.OpenCall: finished").Len() == 1
			}, 5*time.Second, 5*time.Millisecond)
			fields := recorded.FilterMessage("plugingate.OpenCall: finished").All()[0].ContextMap()
			assert.Equal(t, "1", fields["pluginVersion"])
			assert.Equal(t, string(tc.outcome), fields["outcome"])
		})
	}
}
