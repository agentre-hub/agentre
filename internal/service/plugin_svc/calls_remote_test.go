package plugin_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

const (
	boxFP = "sha256:acct-box"
	pinFP = "sha256:pin-box"
)

// callNet 把几台真实的服务用真实的设备协议连起来；没有登记的设备拨不通。
type callNet struct {
	t       *testing.T
	devices map[string]*callDesktop
	dials   atomic.Int32
}

func (n *callNet) DialDevice(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
	n.dials.Add(1)
	target := n.devices[fp]
	if target == nil {
		return pluginrpc.ConnLease{}, errors.New("dial tcp: connection refused")
	}
	registry := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{Plugins: target.svc.InboundPluginPort()})
	return pluginrpc.ConnLease{Caller: newTestWireCaller(n.t, registry)}, nil
}

func (d *callDesktop) ranHere(key string) bool {
	_, err := os.Stat(filepath.Join(d.stateDir, "runs-"+key))
	return err == nil
}

// pinnedFacts 是固定设备上报的插件状态。
func pinnedFacts() *device_facts_svc.DeviceFactsView {
	return &device_facts_svc.DeviceFactsView{
		Fingerprint: pinFP, Name: "Pin", Kind: "agentred", Reachable: true, InAccount: true,
		Facts: &syncwire.DeviceFactsReport{Plugins: []syncwire.DevicePlugin{{
			SyncID: uiPlugin, Key: "quill-ui", State: syncwire.PluginStateReady,
			Tools: []syncwire.DevicePluginTool{{Name: "live", HoldOpen: true}, {Name: "plain"}},
		}}},
	}
}

func (d *callDesktop) pinPlugin(t *testing.T) *callDesktop {
	t.Helper()
	_, err := d.svc.PatchPlugin(context.Background(), uiPlugin, plugin_svc.PluginPatchInput{
		Placement: &plugin_svc.PluginPlacementView{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: pinFP},
	})
	require.NoError(t, err)
	return d
}

// newBox 是执行会话的那台设备，会话在它那里是本机会话。
func newBox(t *testing.T, fp devicefp.Carrier, options ...func(*plugin_svc.Deps)) *callDesktop {
	return newCallDesktop(t, append([]func(*plugin_svc.Deps){func(deps *plugin_svc.Deps) {
		here := func(id int64, conv string) *chat_entity.Session {
			return &chat_entity.Session{ID: id, AgentID: 10, ConversationID: conv, AgentStatus: "idle", Status: consts.ACTIVE}
		}
		deps.RemoteDevices = stubRemoteDevices{self: fp}
		deps.Sessions = newStubSessionRepo(here(1, "conv-page"), here(2, "conv-foreign"), here(4, "conv-remote"),
			&chat_entity.Session{ID: 3, AgentID: 10, ConversationID: "conv-elsewhere", Status: consts.ACTIVE, ExecDeviceFingerprint: "sha256:third"})
		deps.DeviceFacts = stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: "sha256:third", Kind: "agentred", InAccount: true, Reachable: true},
		}}
	}}, options...)...)
}

// 设计里的每条路线：同一次调用在哪里执行不同，界面看到的完全一样。
func TestPluginCall_EveryRouteGivesTheSameResults(t *testing.T) {
	plugged := func(n *callNet, options ...func(*plugin_svc.Deps)) *callDesktop {
		return newCallDesktop(t, append([]func(*plugin_svc.Deps){func(deps *plugin_svc.Deps) { deps.Dialer = n }}, options...)...)
	}
	for name, setup := range map[string]func(n *callNet) (desktop, runs *callDesktop, in func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput){
		"logged-in device with a local record": func(n *callNet) (*callDesktop, *callDesktop, func(string, string, pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput) {
			box, d := newBox(t, boxFP), plugged(n)
			n.devices[boxFP] = box
			return d, box, func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
				return d.input(id, "conv-remote", tool, args)
			}
		},
		"another desktop's session": func(n *callNet) (*callDesktop, *callDesktop, func(string, string, pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput) {
			other, d := newBox(t, "sha256:other-desktop"), plugged(n)
			n.devices["sha256:other-desktop"] = other
			return d, other, func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
				in := d.input(id, "conv-foreign", tool, args)
				in.DeviceFingerprint = "sha256:other-desktop"
				return in
			}
		},
		"logged-out agentred is served here": func(n *callNet) (*callDesktop, *callDesktop, func(string, string, pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput) {
			d := plugged(n, func(deps *plugin_svc.Deps) {
				deps.DeviceFacts = stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
					{Fingerprint: boxFP, Kind: "agentred", Reachable: true},
				}}
			})
			return d, d, func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
				return d.input(id, "conv-remote", tool, args)
			}
		},
		"plugin pinned to another device": func(n *callNet) (*callDesktop, *callDesktop, func(string, string, pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput) {
			pin := newBox(t, pinFP).pinPlugin(t)
			d := plugged(n, func(deps *plugin_svc.Deps) {
				deps.DeviceFacts = stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{pinnedFacts()}}
			}).pinPlugin(t)
			n.devices[pinFP] = pin
			return d, pin, func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
				return d.input(id, "conv-idle", tool, args)
			}
		},
		"remote session, plugin pinned to a third device": func(n *callNet) (*callDesktop, *callDesktop, func(string, string, pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput) {
			pin := newBox(t, pinFP).pinPlugin(t)
			box := newBox(t, boxFP, func(deps *plugin_svc.Deps) {
				deps.Dialer = n
				deps.DeviceFacts = stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{pinnedFacts()}}
			}).pinPlugin(t)
			d := plugged(n)
			n.devices[boxFP], n.devices[pinFP] = box, pin
			return d, pin, func(id, tool string, args pluginhosttest.CallArgs) plugin_svc.OpenPluginCallInput {
				return d.input(id, "conv-remote", tool, args)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := &callNet{t: t, devices: map[string]*callDesktop{}}
			d, runs, in := setup(n)

			res := d.open(t, in("plain", "plain", pluginhosttest.CallArgs{Key: "p", Payload: "hi"}))
			assert.False(t, res.HeldOpen)
			d.svc.AckPluginCall("plain", 0)
			msgs, end := d.waitEnd(t, "plain")
			assert.Empty(t, msgs)
			assert.Equal(t, plugingate.CallResult, end.Reason)
			assert.Contains(t, string(end.Result), "plain:hi")
			assert.True(t, runs.ranHere("p"))
			if runs != d {
				assert.False(t, d.ranHere("p"), "只在执行设备上运行")
			} else {
				assert.Zero(t, n.dials.Load(), "本机处理时不拨设备")
			}

			res = d.open(t, in("held", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "h"}))
			assert.True(t, res.HeldOpen)
			d.svc.AckPluginCall("held", 0)
			for _, s := range []string{"a", "b", "c"} {
				require.NoError(t, d.svc.SendPluginCall("held", textMsg(s)))
			}
			events := d.waitEvents(t, "held", 3)
			for i, want := range []string{"echo:a", "echo:b", "echo:c"} {
				assert.Equal(t, want, events[i].Message.Data)
			}
			d.svc.CancelPluginCall("held", true)
			_, end = d.waitEnd(t, "held")
			assert.Equal(t, plugingate.CallUIClosed, end.Reason)
			assert.Equal(t, string(plugingate.CallUIClosed), runs.waitNote(t, "end-h"), "执行设备上的插件得知同样的原因")

			silent := in("silent", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "s"})
			silent.UserActivated = false
			assert.Equal(t, plugingate.CallNeedsUser, d.refusedWith(t, silent))
			unclaimed := in("unclaimed", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "s"})
			unclaimed.Surface.Name = "unclaimed"
			assert.Equal(t, plugingate.CallNotClaimed, d.refusedWith(t, unclaimed))
			assert.False(t, runs.ranHere("s"))
		})
	}
}

func TestPluginCall_GivenTheDeviceCannotServeIt_ThenItSaysWhyAtOnce(t *testing.T) {
	ctx := context.Background()
	box := newBox(t, boxFP)
	n := &callNet{t: t, devices: map[string]*callDesktop{boxFP: box}}
	d := newCallDesktop(t, func(deps *plugin_svc.Deps) {
		deps.Dialer = n
		gone := &chat_entity.Session{ID: 9, ConversationID: "conv-remote-archived", ExecDeviceFingerprint: boxFP, Status: consts.DELETE}
		away := &chat_entity.Session{ID: 8, ConversationID: "conv-away", ExecDeviceFingerprint: "sha256:off-box", Status: consts.ACTIVE}
		live := &chat_entity.Session{ID: 7, ConversationID: "conv-remote", ExecDeviceFingerprint: boxFP, Status: consts.ACTIVE}
		lost := &chat_entity.Session{ID: 6, ConversationID: "conv-elsewhere", ExecDeviceFingerprint: boxFP, Status: consts.ACTIVE}
		deps.Sessions = newStubSessionRepo(gone, away, live, lost)
		deps.DeviceFacts = stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: boxFP, Kind: "agentred", InAccount: true, Reachable: true},
			{Fingerprint: "sha256:off-box", Name: "Office", Kind: "agentred", InAccount: true},
		}}
	})
	args := pluginhosttest.CallArgs{Mode: "echo", Key: "x"}

	assert.Equal(t, plugingate.CallSessionReadOnly, d.refusedWith(t, d.input("archived", "conv-remote-archived", "live", args)), "归档只有本机知道")
	assert.Zero(t, n.dials.Load())

	_, err := d.svc.OpenPluginCall(d.input("away", "conv-away", "live", args), d.emit)
	assert.Equal(t, plugingate.CallDeviceOffline, callCode(t, err))
	assert.Contains(t, err.Error(), "Office")

	// 会话在对方那里又由第三台设备执行：对方不再转发。
	assert.Equal(t, plugingate.CallSessionReadOnly, d.refusedWith(t, d.input("loop", "conv-elsewhere", "live", args)))

	// 本机还启用着，执行设备已经停用：以执行设备为准。
	off := false
	_, err = box.svc.PatchPlugin(ctx, uiPlugin, plugin_svc.PluginPatchInput{Enabled: &off})
	require.NoError(t, err)
	assert.Equal(t, plugingate.CallDisabled, d.refusedWith(t, d.input("disabled", "conv-remote", "live", args)))
	assert.False(t, box.ranHere("x"))
	assert.False(t, d.ranHere("x"), "绝不改用本机")
}

// 自带页面走同一条路：授权与审批都由执行设备决定。
func TestPluginCall_GivenAPluginPageOfARemoteSession_ThenTheExecutingDeviceDecides(t *testing.T) {
	agents := mock_agent_repo.NewMockAgentRepo(gomock.NewController(t))
	agents.EXPECT().Find(gomock.Any(), int64(10)).Return(&agent_entity.Agent{ID: 10, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}, nil).AnyTimes()
	agents.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
	box := newBox(t, boxFP, func(deps *plugin_svc.Deps) { deps.Agents = agents })
	n := &callNet{t: t, devices: map[string]*callDesktop{boxFP: box}}
	d := newCallDesktop(t, func(deps *plugin_svc.Deps) { deps.Dialer = n })
	call := func(conversation string) (*plugin_svc.CallPluginPageResult, error) {
		return d.svc.CallPluginPage(context.Background(), plugin_svc.CallPluginPageInput{
			ConversationID: conversation, DeviceFingerprint: boxFP, PluginSyncID: uiPlugin,
			CallID: "page-1", Tool: "plain", Arguments: json.RawMessage(`{"payload":"p"}`),
		})
	}
	page := func() *plugin_svc.CallPluginPageResult {
		res, err := call("conv-page") // 对方的会话 1，页面块记在它上面
		require.NoError(t, err)
		return res
	}
	_, err := call("conv-foreign")
	require.Error(t, err)
	assert.Equal(t, plugin_svc.ReasonPageCallMismatch, plugin_svc.ReasonCodeOf(err), "对方的这个会话没有产出过这个页面")

	refused := page()
	assert.True(t, refused.IsError)
	assert.Contains(t, string(refused.ResultJSON), "已停用")

	granted := []string{"ag-1"}
	_, err = box.svc.PatchPlugin(context.Background(), uiPlugin, plugin_svc.PluginPatchInput{AgentSyncIDs: &granted})
	require.NoError(t, err)
	res := page()
	assert.False(t, res.IsError)
	assert.Contains(t, string(res.ResultJSON), "plain:p")

	box.chat.mu.Lock()
	box.chat.decision = agenttool.Decision{Kind: agenttool.DecisionDeny}
	box.chat.mu.Unlock()
	denied := page()
	assert.True(t, denied.IsError)
	assert.Contains(t, string(denied.ResultJSON), "用户拒绝")
}
