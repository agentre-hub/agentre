package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// daemonRelayDialer 基于 relaypeer 按设备指纹拨号到同账号其他执行端，
// 实现 pluginrpc.Dialer 供 plugingate.Router 与 pluginevents.RemoteDeliver 共用。
type daemonRelayDialer struct {
	serverURL   func() string
	token       func(context.Context) (string, error)
	reauthorize func(context.Context, string) (string, error)

	mu      sync.Mutex
	baseURL string
	peer    *relaypeer.Peer
}

func newDaemonRelayDialer(
	serverURL func() string,
	token func(context.Context) (string, error),
	reauthorize func(context.Context, string) (string, error),
) *daemonRelayDialer {
	return &daemonRelayDialer{
		serverURL:   serverURL,
		token:       token,
		reauthorize: reauthorize,
	}
}

func (d *daemonRelayDialer) DialDevice(ctx context.Context, deviceFingerprint string) (pluginrpc.ConnLease, error) {
	fp := strings.TrimSpace(deviceFingerprint)
	if fp == "" {
		return pluginrpc.ConnLease{}, relaypeer.ErrTargetInvalid
	}
	peer, err := d.ensurePeer()
	if err != nil {
		return pluginrpc.ConnLease{}, err
	}
	conn, err := peer.Open(ctx, relaypeer.MachineTarget(fp))
	if err != nil {
		return pluginrpc.ConnLease{}, err
	}
	return pluginrpc.ConnLease{
		Caller:  conn,
		Release: func() { _ = conn.Close() },
	}, nil
}

func (d *daemonRelayDialer) ensurePeer() (*relaypeer.Peer, error) {
	var base string
	if d.serverURL != nil {
		base = strings.TrimRight(strings.TrimSpace(d.serverURL()), "/")
	}
	if base == "" {
		return nil, relaypeer.ErrRelayUnavailable
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peer != nil && d.baseURL == base {
		return d.peer, nil
	}
	if d.peer != nil {
		d.peer.Close()
	}
	d.baseURL = base
	d.peer = relaypeer.New(relaypeer.Options{
		ServerURL:   base,
		Token:       d.token,
		Reauthorize: d.reauthorize,
	})
	return d.peer, nil
}

// Close 关闭底层 relaypeer 连接池（daemon 关机或登出时调用）。
func (d *daemonRelayDialer) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	peer := d.peer
	d.peer = nil
	d.baseURL = ""
	d.mu.Unlock()
	if peer != nil {
		peer.Close()
	}
}

// pluginDeviceRouter 是 plugingate.Router 的薄适配器，通过 pluginrpc.DeviceClient 与
// DeviceFacts RPC 访问固定在另一台设备上的插件。
type pluginDeviceRouter struct {
	dialer pluginrpc.Dialer
	client *pluginrpc.DeviceClient
}

func newPluginDeviceRouter(dialer pluginrpc.Dialer) *pluginDeviceRouter {
	return &pluginDeviceRouter{
		dialer: dialer,
		client: pluginrpc.NewDeviceClient(dialer),
	}
}

func (r *pluginDeviceRouter) Status(ctx context.Context, fingerprint, pluginSyncID string) (plugingate.RemotePluginStatus, error) {
	if r == nil || r.dialer == nil {
		return plugingate.RemotePluginStatus{Online: false}, nil
	}
	lease, err := r.dialer.DialDevice(ctx, fingerprint)
	if err != nil {
		if isRelayOfflineErr(err) {
			return plugingate.RemotePluginStatus{Online: false}, nil
		}
		return plugingate.RemotePluginStatus{}, err
	}
	defer lease.Close()

	resp, err := wirecall.DeviceFacts(ctx, lease.Caller, &agentrewire.DeviceFactsRequest{})
	if err != nil {
		if isRelayOfflineErr(err) {
			return plugingate.RemotePluginStatus{Online: false}, nil
		}
		return plugingate.RemotePluginStatus{}, err
	}
	for _, p := range resp.GetPlugins() {
		if p.GetSyncId() == pluginSyncID {
			return plugingate.RemotePluginStatus{
				Online: true,
				Status: devicePluginProtoToHostStatus(p),
			}, nil
		}
	}
	return plugingate.RemotePluginStatus{
		Online: true,
		Status: pluginhost.Status{SyncID: pluginSyncID, State: pluginhost.StateStopped},
	}, nil
}

func (r *pluginDeviceRouter) Call(ctx context.Context, fingerprint string, req plugingate.RouteCallRequest) (*plugingate.RouteCallResult, error) {
	if r == nil || r.client == nil {
		return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
	}
	res, err := r.client.CallTool(ctx, fingerprint, pluginrpc.ToolCallRequest{
		PluginSyncID:   req.PluginSyncID,
		Tool:           req.Tool,
		Arguments:      req.Arguments,
		ConversationID: req.ConversationID,
		AgentSyncID:    req.AgentSyncID,
	})
	if err != nil {
		if isRelayOfflineErr(err) {
			return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
		}
		return nil, err
	}
	hostRes := &pluginhost.Result{IsError: res.IsError}
	if len(res.ResultJSON) > 0 {
		var decoded pluginhost.Result
		if json.Unmarshal(res.ResultJSON, &decoded) == nil {
			hostRes = &decoded
		}
	}
	return &plugingate.RouteCallResult{
		Result: hostRes,
		Page:   res.Page,
	}, nil
}

// OpenCall 把界面调用交给插件固定的那台设备。
func (r *pluginDeviceRouter) OpenCall(ctx context.Context, fingerprint string, req plugingate.RouteOpenCallRequest) (plugingate.Call, error) {
	if r == nil || r.client == nil {
		return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
	}
	return r.client.OpenPinnedCall(ctx, fingerprint, req)
}

func devicePluginProtoToHostStatus(p *agentrewire.DevicePluginState) pluginhost.Status {
	if p == nil {
		return pluginhost.Status{}
	}
	tools := make([]pluginhost.Tool, 0, len(p.GetTools()))
	for _, tl := range p.GetTools() {
		if tl == nil {
			continue
		}
		tools = append(tools, pluginhost.Tool{
			Name:        tl.GetName(),
			Title:       tl.GetTitle(),
			Description: tl.GetDescription(),
			ReadOnly:    tl.GetReadOnly(),
			Hidden:      tl.GetHidden(),
			HoldOpen:    tl.GetHoldOpen(),
		})
	}
	return pluginhost.Status{
		SyncID:        p.GetSyncId(),
		Key:           p.GetKey(),
		Version:       p.GetVersion(),
		State:         pluginhost.State(p.GetState()),
		Reason:        p.GetReason(),
		MissingConfig: append([]string(nil), p.GetMissingConfig()...),
		SecretsSet:    append([]string(nil), p.GetSecretsSet()...),
		Account:       p.GetAccount(),
		Tools:         tools,
	}
}

func isRelayOfflineErr(err error) bool {
	return errors.Is(err, relaypeer.ErrTargetOffline) ||
		errors.Is(err, relaypeer.ErrTargetNotFound) ||
		errors.Is(err, relaypeer.ErrForwardFailed) ||
		errors.Is(err, relaypeer.ErrRelayUnavailable)
}
