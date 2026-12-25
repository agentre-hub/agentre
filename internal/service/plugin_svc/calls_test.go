package plugin_svc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// TestCallPluginProcess 是 re-exec 出来的假插件进程的入口。
func TestCallPluginProcess(*testing.T) { pluginhosttest.RunStdioHelper() }

const uiPlugin = "plg-ui-calls"

// callDesktop 是一台桌面端：本地目录里的界面插件带真实进程，没有授权给任何 agent。
type callDesktop struct {
	svc      *plugin_svc.Service
	page     string
	stateDir string
	chat     *stubChatPort

	mu     sync.Mutex
	change chan struct{}
	events map[string][]plugin_svc.PluginCallEvent
}

func newCallDesktop(t *testing.T, options ...func(*plugin_svc.Deps)) *callDesktop {
	t.Helper()
	ctx := context.Background()
	d := &callDesktop{
		stateDir: t.TempDir(),
		chat:     &stubChatPort{decision: agenttool.Decision{Kind: agenttool.DecisionOnce}},
		change:   make(chan struct{}),
		events:   make(map[string][]plugin_svc.PluginCallEvent),
	}
	command, args, env := pluginhosttest.StdioServer("TestCallPluginProcess", d.stateDir)
	mcpJSON, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"main": map[string]any{
		// 清单不接受绝对路径的命令，经 sh 转一下。
		"type": "stdio", "command": "sh", "args": append([]string{"-c", `exec "$0" "$@"`, command}, args...), "env": env,
	}}})
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ui"), 0o750))
	for name, content := range map[string]string{
		"ui/index.html": "<!doctype html><title>quill</title>",
		"mcp.json":      string(mcpJSON),
		"plugin.json": `{"name":"quill-ui","version":"1.0.0","extensions":{"com.agentrehub":{"ui":{
			"api":1,"entry":"ui/index.html","claims":[{"placement":"tag","name":"quill"}],"actions":["call"]}}}}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	parsed, _, err := pluginspec.ParsePlugin(dir)
	require.NoError(t, err)
	row := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: uiPlugin}, Key: "quill-ui", Name: "Quill", Version: "1.0.0",
		Enabled: true, Status: consts.ACTIVE, LocalDir: dir, LocalOnly: true,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: plugin_entity.SourceDirectory, Path: dir}))
	require.NoError(t, row.SetManifest(pluginspec.Normalize(parsed)))
	repo := newMemPluginRepo()
	require.NoError(t, repo.Create(ctx, row))

	page := &transcript_entity.Message{SessionID: 1}
	require.NoError(t, page.SetBlocks([]cagoblocks.ContentBlock{
		blocks.PluginPageBlock{PluginSyncID: uiPlugin, CallID: "page-1", Tool: "plain"},
	}))
	session := func(id int64, conv, status string) *chat_entity.Session {
		return &chat_entity.Session{ID: id, AgentID: 10, ConversationID: conv, AgentStatus: status, Status: consts.ACTIVE}
	}
	remote := session(4, "conv-remote", "idle")
	remote.ExecDeviceFingerprint = "sha256:acct-box"
	archived := session(3, "conv-archived", "idle")
	archived.Status = consts.DELETE
	deps := plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		Sessions: newStubSessionRepo(session(1, "conv-idle", "idle"), session(2, "conv-running", "running"), archived, remote),
		Messages: &stubMessageRepo{bySess: map[int64][]*transcript_entity.Message{1: {page}}},
		Chat:     d.chat,
		DeviceFacts: stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: "sha256:acct-box", Kind: "agentred", Reachable: true, InAccount: true},
		}},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
		DataDir:       t.TempDir(),
	}
	for _, option := range options {
		option(&deps)
	}
	d.svc = newTestPluginSvc(deps)
	t.Cleanup(func() { _ = d.svc.Close(ctx) })
	require.NoError(t, d.svc.ApplyFromRepo(ctx))
	require.Eventually(t, func() bool {
		view, verr := d.svc.GetPlugin(ctx, uiPlugin)
		return verr == nil && len(view.Devices) > 0 && view.Devices[0].State == string(pluginhost.StateReady)
	}, 15*time.Second, 10*time.Millisecond)
	d.page = d.svc.AttachPluginCallPage()
	return d
}

func (d *callDesktop) emit(event string, payload plugin_svc.PluginCallEvent) {
	d.mu.Lock()
	id := strings.TrimPrefix(event, plugin_svc.PluginCallEventPrefix)
	d.events[id] = append(d.events[id], payload)
	close(d.change)
	d.change = make(chan struct{})
	d.mu.Unlock()
}

func (d *callDesktop) got(id string) []plugin_svc.PluginCallEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]plugin_svc.PluginCallEvent(nil), d.events[id]...)
}

func (d *callDesktop) waitEvents(t *testing.T, id string, n int) []plugin_svc.PluginCallEvent {
	t.Helper()
	require.Eventually(t, func() bool { return len(d.got(id)) >= n }, 10*time.Second, 2*time.Millisecond)
	return d.got(id)
}

// waitEnd 边收边确认，直到唯一的结束；序号必须连续。
func (d *callDesktop) waitEnd(t *testing.T, id string) ([]string, plugin_svc.PluginCallEnd) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		events := d.got(id)
		if n := len(events); n > 0 {
			d.svc.AckPluginCall(id, events[n-1].Seq)
			if events[n-1].End != nil {
				var msgs []string
				for i, ev := range events {
					require.Equal(t, int64(i+1), ev.Seq)
					if ev.Message != nil {
						require.Nil(t, ev.End)
						msgs = append(msgs, ev.Message.Data)
					}
				}
				require.Len(t, msgs, n-1, "只有最后一个是结束")
				return msgs, *events[n-1].End
			}
		}
		require.True(t, time.Now().Before(deadline), "call %s did not end: %+v", id, events)
		time.Sleep(2 * time.Millisecond)
	}
}

func (d *callDesktop) input(id, conversation, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
	raw, _ := json.Marshal(args)
	return plugin_svc.OpenPluginCallInput{
		PageID: d.page, CallID: id, ConversationID: conversation, PluginSyncID: uiPlugin,
		Surface: plugin_svc.PluginCallSurface{Placement: "tag", Name: "quill", ContentID: "msg-1:0"},
		Tool:    tool, Arguments: raw, UserActivated: true,
	}
}

func (d *callDesktop) open(t *testing.T, in plugin_svc.OpenPluginCallInput) *plugin_svc.OpenPluginCallResult {
	t.Helper()
	res, err := d.svc.OpenPluginCall(in, d.emit)
	require.NoError(t, err)
	return res
}

func (d *callDesktop) refusedWith(t *testing.T, in plugin_svc.OpenPluginCallInput) plugingate.CallCode {
	t.Helper()
	_, err := d.svc.OpenPluginCall(in, d.emit)
	return callCode(t, err)
}

func callCode(t *testing.T, err error) plugingate.CallCode {
	t.Helper()
	var refused *plugingate.CallError
	require.ErrorAs(t, err, &refused)
	return refused.Code
}

func (d *callDesktop) waitNote(t *testing.T, name string) string {
	t.Helper()
	var raw []byte
	require.Eventually(t, func() bool {
		var err error
		raw, err = os.ReadFile(filepath.Join(d.stateDir, name)) //nolint:gosec // G304: 测试读临时目录
		return err == nil && strings.HasSuffix(string(raw), "\n")
	}, 10*time.Second, 5*time.Millisecond, name)
	return strings.TrimSpace(string(raw))
}

func textMsg(s string) plugingate.CallMessage {
	return plugingate.CallMessage{Type: plugingate.CallMessageText, Data: s}
}

func TestPluginCall_GivenALocalSessionIdleOrRunning_ThenBothDirectionsFlowAndItEndsOnce(t *testing.T) {
	d := newCallDesktop(t)
	for _, conversation := range []string{"conv-idle", "conv-running"} {
		t.Run(conversation, func(t *testing.T) {
			id := "echo-" + conversation
			res := d.open(t, d.input(id, conversation, "live", pluginhosttest.CallArgs{Mode: "echo", Key: id}))
			assert.Equal(t, plugin_svc.OpenPluginCallResult{
				HeldOpen: true, MaxMessageBytes: plugingate.MaxSurfaceCallMessageBytes,
				WindowBytes: plugingate.SurfaceCallWindowBytes, WindowMessages: plugingate.SurfaceCallWindowMessages,
			}, *res)
			d.svc.AckPluginCall(id, 0)
			for i := range 5 {
				require.NoError(t, d.svc.SendPluginCall(id, textMsg(fmt.Sprint(i))))
			}
			require.NoError(t, d.svc.SendPluginCall(id, textMsg("bye")))
			msgs, end := d.waitEnd(t, id)
			assert.Equal(t, []string{"echo:0", "echo:1", "echo:2", "echo:3", "echo:4"}, msgs)
			assert.Equal(t, plugingate.CallResult, end.Reason)
			assert.Contains(t, string(end.Result), "done")
			assert.Equal(t, plugingate.CallNotOpen, callCode(t, d.svc.SendPluginCall(id, textMsg("late"))))
		})
	}
}

func TestPluginCall_GivenTheListenerAttachesLate_ThenNothingIsLost(t *testing.T) {
	d := newCallDesktop(t)
	d.open(t, d.input("late", "conv-idle", "plain", pluginhosttest.CallArgs{Payload: "x", Key: "late"}))
	d.waitNote(t, "runs-late")
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, d.got("late"), "界面说准备好之前不发事件")
	d.svc.AckPluginCall("late", 0)
	_, end := d.waitEnd(t, "late")
	assert.Equal(t, plugingate.CallResult, end.Reason)
}

func TestPluginCall_GivenASlowWindow_ThenThePluginPausesAndOtherCallsGoOn(t *testing.T) {
	d := newCallDesktop(t)
	d.open(t, d.input("slow", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "burst", Key: "slow", Count: 200, Size: 8}))
	d.svc.AckPluginCall("slow", 0)
	d.waitEvents(t, "slow", plugingate.SurfaceCallWindowMessages)
	d.open(t, d.input("other", "conv-idle", "plain", pluginhosttest.CallArgs{Payload: "x"}))
	d.svc.AckPluginCall("other", 0)
	_, end := d.waitEnd(t, "other")
	assert.Equal(t, plugingate.CallResult, end.Reason)

	assert.Len(t, d.got("slow"), plugingate.SurfaceCallWindowMessages, "没有确认就不再发事件")
	sent, err := os.ReadFile(filepath.Join(d.stateDir, "sent-slow"))
	require.NoError(t, err)
	assert.Less(t, strings.Count(string(sent), "\n"), 3*plugingate.SurfaceCallWindowMessages, "插件跟着停下，不在内存里堆积")

	msgs, end := d.waitEnd(t, "slow")
	require.Len(t, msgs, 200)
	for i, m := range msgs {
		require.Equal(t, pluginhosttest.Numbered(i, 8), m)
	}
	assert.Equal(t, plugingate.CallResult, end.Reason)
}

// 界面不再确认时取消，也要立即得到唯一的结束，不能被没确认的消息挡住。
func TestPluginCall_GivenUnacknowledgedMessages_WhenEnded_ThenTheEndComesAtOnce(t *testing.T) {
	d := newCallDesktop(t)
	for name, tc := range map[string]struct {
		do   func(id string)
		want plugingate.CallCode
	}{
		"canceled":    {func(id string) { d.svc.CancelPluginCall(id, false) }, plugingate.CallCanceled},
		"UI closed":   {func(id string) { d.svc.CancelPluginCall(id, true) }, plugingate.CallUIClosed},
		"page reload": {func(string) { d.page = d.svc.AttachPluginCallPage() }, plugingate.CallUIClosed},
	} {
		t.Run(name, func(t *testing.T) {
			key := strings.ReplaceAll(name, " ", "-")
			d.open(t, d.input(key, "conv-idle", "live", pluginhosttest.CallArgs{Mode: "burst", Key: key, Count: 200, Size: 8}))
			d.svc.AckPluginCall(key, 0)
			d.waitEvents(t, key, plugingate.SurfaceCallWindowMessages)
			tc.do(key)
			events := d.waitEvents(t, key, plugingate.SurfaceCallWindowMessages+1)
			require.Len(t, events, plugingate.SurfaceCallWindowMessages+1)
			require.NotNil(t, events[len(events)-1].End)
			assert.Equal(t, tc.want, events[len(events)-1].End.Reason)
			assert.Equal(t, string(tc.want), d.waitNote(t, "end-"+key))
		})
	}
}

func TestPluginCall_GivenTheUserChangesThePlugin_ThenOpenCallsEndWithTheReason(t *testing.T) {
	ctx := context.Background()
	off, on := false, true
	for name, tc := range map[string]struct {
		patch plugin_svc.PluginPatchInput
		want  plugingate.CallCode
	}{
		"plugin disabled": {plugin_svc.PluginPatchInput{Enabled: &off}, plugingate.CallDisabled},
		"tool turned off": {plugin_svc.PluginPatchInput{ToolModes: map[string]string{"live": "off"}}, plugingate.CallToolOff},
	} {
		t.Run(name, func(t *testing.T) {
			d := newCallDesktop(t)
			d.open(t, d.input("c", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "c"}))
			d.svc.AckPluginCall("c", 0)
			d.waitNote(t, "ready-c")
			// 撤回授权不影响界面调用。
			none := []string{}
			_, err := d.svc.PatchPlugin(ctx, uiPlugin, plugin_svc.PluginPatchInput{AgentSyncIDs: &none})
			require.NoError(t, err)
			require.NoError(t, d.svc.SendPluginCall("c", textMsg("still")))
			d.waitEvents(t, "c", 1)

			_, err = d.svc.PatchPlugin(ctx, uiPlugin, tc.patch)
			require.NoError(t, err)
			_, end := d.waitEnd(t, "c")
			assert.Equal(t, tc.want, end.Reason)
			assert.Equal(t, string(tc.want), d.waitNote(t, "end-c"))
			assert.Equal(t, tc.want, d.refusedWith(t, d.input("again", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "echo"})))
			if tc.want == plugingate.CallDisabled {
				_, err = d.svc.PatchPlugin(ctx, uiPlugin, plugin_svc.PluginPatchInput{Enabled: &on})
				require.NoError(t, err)
			}
		})
	}
}

func TestPluginCall_RefusalsAtTheDesktop(t *testing.T) {
	d := newCallDesktop(t)
	args := pluginhosttest.CallArgs{Mode: "echo", Key: "held"}
	assert.Equal(t, plugingate.CallSessionReadOnly, d.refusedWith(t, d.input("a", "conv-archived", "live", args)))
	assert.Equal(t, plugingate.CallDeviceOffline, d.refusedWith(t, d.input("b", "conv-remote", "live", args)), "别的设备上的会话不在本机执行")
	foreign := d.input("c", "conv-foreign", "live", args)
	foreign.DeviceFingerprint = "sha256:other-desktop"
	assert.Equal(t, plugingate.CallDeviceOffline, d.refusedWith(t, foreign))
	other := d.input("d", "conv-idle", "live", args)
	other.Surface.Name = "unclaimed"
	assert.Equal(t, plugingate.CallNotClaimed, d.refusedWith(t, other))
	idle := d.input("e", "conv-idle", "live", args)
	idle.UserActivated = false
	assert.Equal(t, plugingate.CallNeedsUser, d.refusedWith(t, idle))

	stale := d.input("f", "conv-idle", "live", args)
	stale.PageID = "before-reload"
	assert.Equal(t, plugingate.CallUIClosed, d.refusedWith(t, stale))

	d.open(t, d.input("g", "conv-idle", "live", args))
	assert.Equal(t, plugingate.CallDuplicate, d.refusedWith(t, d.input("g", "conv-idle", "live", args)))
	assert.Empty(t, d.got("a"), "没有打开的调用没有事件")
	assert.Equal(t, plugingate.CallNotOpen, callCode(t, d.svc.SendPluginCall("a", textMsg("x"))))
	d.svc.AckPluginCall("a", 9)
	d.svc.CancelPluginCall("a", false)
}

// 自带页面共用同一条路，规则不变：会话的 agent 要获得授权，「每次询问」的工具要审批。
func TestPluginCall_GivenAPluginPage_ThenGrantAndApprovalStillApply(t *testing.T) {
	ctx := context.Background()
	agents := mock_agent_repo.NewMockAgentRepo(gomock.NewController(t))
	agents.EXPECT().Find(gomock.Any(), int64(10)).Return(&agent_entity.Agent{ID: 10, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}, nil).AnyTimes()
	agents.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	d := newCallDesktop(t, func(deps *plugin_svc.Deps) { deps.Agents = agents })
	call := func() *plugin_svc.CallPluginPageResult {
		res, err := d.svc.CallPluginPage(ctx, plugin_svc.CallPluginPageInput{
			ConversationID: "conv-idle", CallID: "page-1", Tool: "plain", Arguments: json.RawMessage(`{"payload":"p"}`),
		})
		require.NoError(t, err)
		return res
	}
	refused := call()
	assert.True(t, refused.IsError)
	assert.Contains(t, string(refused.ResultJSON), "已停用")

	granted := []string{"ag-1"}
	_, err := d.svc.PatchPlugin(ctx, uiPlugin, plugin_svc.PluginPatchInput{AgentSyncIDs: &granted})
	require.NoError(t, err)
	res := call()
	assert.False(t, res.IsError)
	assert.Contains(t, string(res.ResultJSON), "plain:p")

	d.chat.mu.Lock()
	d.chat.decision = agenttool.Decision{Kind: agenttool.DecisionDeny}
	d.chat.mu.Unlock()
	denied := call()
	assert.True(t, denied.IsError)
	assert.Contains(t, string(denied.ResultJSON), "用户拒绝")
}

// 退出应用时仍打开的调用也要收尾，不能让关闭一直等待。
func TestPluginCall_GivenTheServiceCloses_ThenEveryCallEnds(t *testing.T) {
	d := newCallDesktop(t)
	d.open(t, d.input("held", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "burst", Key: "held", Count: 200, Size: 8}))
	d.svc.AckPluginCall("held", 0)
	d.waitEvents(t, "held", plugingate.SurfaceCallWindowMessages)
	d.open(t, d.input("unread", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "unread"}))
	done := make(chan struct{})
	go func() {
		_ = d.svc.Close(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("close hangs on open calls")
	}
	for _, id := range []string{"held", "unread"} {
		events := d.got(id)
		require.NotEmpty(t, events)
		require.NotNil(t, events[len(events)-1].End)
		assert.Equal(t, plugingate.CallUIClosed, events[len(events)-1].End.Reason)
	}
}

// 设备视图与固定设备的状态都要带上「保持打开」，漏拷一处就会当成普通工具。
func TestPluginDeviceView_CarriesHoldOpen(t *testing.T) {
	d := newCallDesktop(t)
	view, err := d.svc.GetPlugin(context.Background(), uiPlugin)
	require.NoError(t, err)
	held := map[string]bool{}
	for _, tool := range view.Devices[0].Tools {
		held[tool.Name] = tool.HoldOpen
	}
	assert.True(t, held["live"])
	assert.False(t, held["plain"])
}
