package pluginrpc

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// callConnLinger 是最后一次调用结束后连接再保留的时间。紧接着的调用不必重新握手；更要紧的是，
// 刚写出的结束要先被对方读到，随即断开会让对方以为是连接中断。
const callConnLinger = 30 * time.Second

// callProbeInterval 是有调用在等的时候探活的间隔，与浏览器一侧相同。
const callProbeInterval = 5 * time.Second

// callClients 让发往同一台设备的调用共用一条连接。
type callClients struct {
	mu       sync.Mutex
	byDevice map[string]*callClient
	linger   time.Duration // 0 用 callConnLinger
	probe    time.Duration // 0 用 callProbeInterval
}

type callClient struct {
	link  *callLink
	lease ConnLease
	refs  int
	idle  *time.Timer // refs 为 0 时等着归还
}

func (c *callClient) alive() bool {
	select {
	case <-c.link.conn.Done():
		return false
	default:
		return true
	}
}

// OpenCall 在指定设备上打开一次界面调用，由那台设备的闸门核对权限。ctx 管整个调用。
// 错误是 *plugingate.CallError、*plugingate.DeviceOfflineError、ctx 的错误，或那台设备答复的其他错误。
// req.ConnectionID 由对方按连接填写，这里不用。
func (d *DeviceClient) OpenCall(ctx context.Context, deviceFingerprint string, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	if len(req.Arguments) > plugingate.MaxSurfaceCallArgsBytes {
		return nil, refuseCall(plugingate.CallArgsTooLarge, "参数超过上限")
	}
	client, err := d.acquireCallClient(ctx, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	call, err := client.link.open(ctx, req, func() { d.releaseCallClient(deviceFingerprint, client) })
	if err != nil {
		return nil, err
	}
	return call, nil
}

// OpenPinnedCall 把已经核对过权限的调用转给插件固定的设备。
func (d *DeviceClient) OpenPinnedCall(ctx context.Context, deviceFingerprint string, req plugingate.RouteOpenCallRequest) (plugingate.Call, error) {
	return d.OpenCall(ctx, deviceFingerprint, plugingate.OpenCallRequest{
		// 来自不同界面的调用在这里汇到同一条连接，界面生成的标识可能相同。
		CallID:         uuid.NewString(),
		ConversationID: req.ConversationID,
		PluginSyncID:   req.PluginSyncID,
		Tool:           req.Tool,
		Arguments:      req.Arguments,
		Pinned:         &plugingate.CallPinned{UserActivated: req.UserActivated},
	})
}

func (d *DeviceClient) acquireCallClient(ctx context.Context, fingerprint string) (*callClient, error) {
	if client, _ := d.shareCallClient(fingerprint, nil); client != nil {
		return client, nil
	}
	if d.dialer == nil {
		return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
	}
	lease, err := d.dialer.DialDevice(ctx, fingerprint)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		logger.Ctx(ctx).Info("pluginrpc.OpenCall: device unreachable", zap.String("fingerprint", fingerprint), zap.Error(err))
		return nil, &plugingate.DeviceOfflineError{Fingerprint: fingerprint}
	}
	client, used := d.shareCallClient(fingerprint, &lease)
	if !used {
		lease.Close() // 并发拨号时只留一条
	}
	return client, nil
}

// shareCallClient 给出发往这台设备的可用连接并占用它；没有时用 fresh 建一个，fresh 为 nil 时返回 nil。
// used 报告 fresh 有没有用上。
func (d *DeviceClient) shareCallClient(fingerprint string, fresh *ConnLease) (client *callClient, used bool) {
	d.calls.mu.Lock()
	defer d.calls.mu.Unlock()
	client = d.calls.byDevice[fingerprint]
	if client == nil || !client.alive() {
		if fresh == nil {
			return nil, false
		}
		client, used = &callClient{link: newCallLink(fresh.Caller.Conn()), lease: *fresh}, true
		if d.calls.byDevice == nil {
			d.calls.byDevice = make(map[string]*callClient)
		}
		d.calls.byDevice[fingerprint] = client
		go client.link.probe(cmp.Or(d.calls.probe, callProbeInterval))
	}
	client.refs++
	if client.idle != nil {
		client.idle.Stop()
		client.idle = nil
	}
	return client, used
}

func (d *DeviceClient) releaseCallClient(fingerprint string, client *callClient) {
	d.calls.mu.Lock()
	defer d.calls.mu.Unlock()
	client.refs--
	if client.refs > 0 {
		return
	}
	linger := cmp.Or(d.calls.linger, callConnLinger)
	if !client.alive() {
		linger = 0
	}
	var timer *time.Timer
	timer = time.AfterFunc(linger, func() {
		d.calls.mu.Lock()
		// 等锁期间可能又被借走再还回，那时由新的定时器归还。
		current := client.idle == timer
		if current && d.calls.byDevice[fingerprint] == client {
			delete(d.calls.byDevice, fingerprint)
		}
		d.calls.mu.Unlock()
		if current {
			client.link.close()
			client.lease.Close()
		}
	})
	client.idle = timer
}

// probe 在有调用等着的时候定期往对方发一帧，直到这条连接不再使用。
//
// 经中继时，对方设备掉线只有在这一侧发出一帧、被退回时才看得出来，而等结果的调用一帧都不发，
// 又没有执行超时。确认是累计的，报 0 不推进任何进度。
func (l *callLink) probe(every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-l.conn.Done():
			return
		case <-l.stop:
			return
		case <-ticker.C:
			if id := l.anyCallID(); id != "" {
				_ = l.conn.Notify(callAckNotification(id, flowstream.Progress{}))
			}
		}
	}
}

func (l *callLink) anyCallID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id := range l.calls {
		return id
	}
	return ""
}

// open 打开一次调用；release 在这次调用不再使用连接时恰好执行一次。
func (l *callLink) open(ctx context.Context, req plugingate.OpenCallRequest, release func()) (plugingate.Call, error) {
	c := newWireCall(l, req.CallID)
	if err := l.add(c); err != nil {
		release()
		return nil, err
	}
	// 打开可能要等插件启动，页面调用还要等人审批，都没有时限；断连由传输层收口。
	res, err := wirecall.PluginCallOpen(protorpc.WithoutCallTimeout(ctx), wirecall.On(l.conn), callOpenToProto(req))
	if err != nil {
		l.forget(c)
		if ctx.Err() != nil {
			// 取消与打开成功的应答可能在途中交错，那时对方已经打开了。
			_ = l.conn.Notify(callEndNotification(c.id, plugingate.CallEnd{Reason: plugingate.CallCanceled}, 0))
		}
		release()
		return nil, callOpenError(ctx, err)
	}
	if !c.start(res) {
		// 结束早于应答：普通调用很快返回时就是这样，消息与结束都已收下。
		c.sendEnd()
		release()
		return c, nil
	}
	stop := context.AfterFunc(ctx, func() { c.End(plugingate.CallCanceled) })
	go func() {
		defer release()
		defer stop()
		c.pump()
	}()
	return c, nil
}

// callOpenError 把打不开的原因还原。请求可能已经送达而没有等到应答的，结果未知。
func callOpenError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, protorpc.ErrConnClosed) {
		return refuseCall(plugingate.CallOutcomeUnknown, "得到答复之前设备连接中断")
	}
	err = FromRPCError(err)
	var pe *Error
	if errors.As(err, &pe) && pe.Code == CodePluginCallRefused {
		return refuseCall(plugingate.CallCode(pe.Reason), pe.Message)
	}
	return err
}

func callOpenToProto(req plugingate.OpenCallRequest) *agentrewire.PluginCallOpenRequest {
	out := &agentrewire.PluginCallOpenRequest{
		CallId:         req.CallID,
		ConversationId: req.ConversationID,
		PluginSyncId:   req.PluginSyncID,
		Tool:           req.Tool,
		ArgumentsJson:  slices.Clone(req.Arguments),
		Options:        req.Options,
	}
	switch {
	case req.Surface != nil:
		out.Origin = &agentrewire.PluginCallOpenRequest_Surface{Surface: &agentrewire.PluginCallSurface{
			Placement: req.Surface.Claim.Placement, Name: req.Surface.Claim.Name,
			ContentId: req.Surface.ContentID, UserActivated: req.Surface.UserActivated,
		}}
	case req.Page != nil:
		out.Origin = &agentrewire.PluginCallOpenRequest_Page{Page: &agentrewire.PluginCallPage{CallId: req.Page.CallID}}
	case req.Pinned != nil:
		out.Origin = &agentrewire.PluginCallOpenRequest_Pinned{Pinned: &agentrewire.PluginCallPinned{UserActivated: req.Pinned.UserActivated}}
	}
	return out
}
