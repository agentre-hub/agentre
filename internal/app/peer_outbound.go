package app

import (
	"context"
	"errors"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/peer_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// errPeerServiceUnavailable 是 peer_svc 未接线（Startup 前调用 / 测试缺 wiring）时的
// 失败哨兵。绑定层面对 nil 服务 fail-open，绝不 panic。
var errPeerServiceUnavailable = errors.New("peer service is not available")

// peerSvc 是出站对端客户端的访问器，绑定层不直接 import 服务实现。
var peerSvcAccessor = peer_svc.Default

// registerPeerService 在 composition root 注入 peer_svc 的默认实现并把实时事件接到
// Wails EventsEmit（前端用 peer_svc.EventName 订阅）。在 Startup 里 server_svc /
// remote_device_svc / agent_repo / project_repo 均已就绪后调用。
func (a *App) registerPeerService() {
	// 批量广播:一批帧一次 EventsEmit,而不是一帧一次。帧本身逐字不动、seq 与顺序
	// 原样保留(理由见 peerEventBatcher),所以前端的去重口径不变,只是改成按批消费。
	emit := func(event string, payload any) { wailsruntime.EventsEmit(a.ctx, event, payload) }
	batcher := newPeerEventBatcher(
		peerEventFlushWindow,
		// 定时器一次性用完即弃(每批重新排一次),句柄没有人需要,丢掉即可。
		func(d time.Duration, f func()) { _ = time.AfterFunc(d, f) },
		func(batch []peer_svc.PeerEvent) {
			emit(peer_svc.EventName, batch)
		},
	)
	svc := peer_svc.New(
		serverSvcDialer{},
		&peerEmitter{peerEventBatcher: batcher, emit: emit},
		remoteDeviceFingerprintProvider{},
		agentRepoAccessor{},
		projectRepoAccessor{},
	)
	peer_svc.SetDefault(svc)
}

// ── 生产适配器：peer_svc 端口 → 既有单例访问器 ──────────────────────────────

// serverSvcDialer 是 peer_svc.Dialer 的生产实现：经账号中继拨号（DialDesktopRelay）。
type serverSvcDialer struct{}

func (serverSvcDialer) DialDesktopRelay(ctx context.Context, desktopFingerprint devicefp.Carrier, peerFingerprint devicefp.Initiator) (client.ProtobufConnection, error) {
	return server_svc.Server().DialDesktopRelay(ctx, desktopFingerprint, peerFingerprint)
}

// remoteDeviceFingerprintProvider 是 peer_svc.FingerprintProvider 的生产实现。
type remoteDeviceFingerprintProvider struct{}

func (remoteDeviceFingerprintProvider) DeviceFingerprint() (devicefp.Carrier, error) {
	return remote_device_svc.Default().DeviceFingerprint()
}

// peerEmitter 是 peer_svc.Emitter 的生产实现：事件帧攒批广播；队列与断线立即广播，先把攒着的帧发出去，
// 前端看到的先后与对端发来的一致。
type peerEmitter struct {
	*peerEventBatcher
	emit func(event string, payload any)
}

func (e *peerEmitter) EmitQueue(queue peer_svc.PeerMessageQueue) {
	e.flushPending()
	e.emit(peer_svc.QueueEventName, queue)
}

func (e *peerEmitter) EmitDisconnected(gone peer_svc.PeerDisconnected) {
	e.flushPending()
	e.emit(peer_svc.DisconnectedEventName, gone)
}

// agentRepoAccessor 是 peer_svc.AgentLookup 的生产实现。
type agentRepoAccessor struct{}

func (agentRepoAccessor) Find(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	return agent_repo.Agent().Find(ctx, id)
}

// projectRepoAccessor 是 peer_svc.ProjectLookup 的生产实现。
type projectRepoAccessor struct{}

func (projectRepoAccessor) Find(ctx context.Context, id int64) (*project_entity.Project, error) {
	return project_repo.Project().Find(ctx, id)
}

// ── Wails 绑定：每一条都是 parse → peer_svc.Default().X → return 的薄透传 ──

// PeerListSessions 列出一台远端桌面端上的一页会话（R19 设备页下钻）。
//
// 按页要而不是整份：那台机器上可能有几千条对话，整份搬回来既撑 Wails 桥，
// 也让展开那一下等在解码上。
func (a *App) PeerListSessions(req peer_svc.ListSessionsRequest) (*wire.SessionListResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.ListSessions(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerRunFresh 把一条新对话派到一台具名桌面端上并跑首轮（R18），返回对端真实会话 id。
func (a *App) PeerRunFresh(req peer_svc.RunFreshRequest) (wire.RunAck, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.RunFresh(a.ctx, req)
	}
	return wire.RunAck{}, errPeerServiceUnavailable
}

// PeerRun 在对端一条**已经存在**的会话上起新一轮。会话空闲时 PeerSteer 没有轮次可
// 插（对端一律回 ErrNoActiveTurn），Peer Tab 按会话状态在这两条路之间分流。
func (a *App) PeerRun(req peer_svc.RunRequest) (wire.RunAck, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Run(a.ctx, req)
	}
	return wire.RunAck{}, errPeerServiceUnavailable
}

// PeerAttach 接入远端会话并开始接收实时流（R19），返回高水位游标。
func (a *App) PeerAttach(req peer_svc.AttachRequest) (*wire.SessionAttachResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Attach(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerPull 拉一页远端会话历史（R19 / R7）。
func (a *App) PeerPull(req peer_svc.PullRequest) (*wire.SessionPullResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Pull(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerSteer 向已接入的远端会话发一条新消息（R19 / R9），返回对端的回执。它与下面两个动远端队列的绑定
// 的错误都带业务码，见 peer_svc.PeerSvc.ClaimQueued。
func (a *App) PeerSteer(req peer_svc.SteerRequest) (wire.SteerResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		res, err := svc.Steer(a.ctx, req)
		return res, codedError(err)
	}
	return wire.SteerResult{}, errPeerServiceUnavailable
}

// PeerChangeSteerMode 给远端会话上一条还没送达的排队消息改送达方式，返回新的回执。
func (a *App) PeerChangeSteerMode(req peer_svc.ChangeSteerModeRequest) (wire.SteerResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		res, err := svc.ChangeSteerMode(a.ctx, req)
		return res, codedError(err)
	}
	return wire.SteerResult{}, errPeerServiceUnavailable
}

// PeerClaimQueued 把远端会话上排队中或未发送的消息领走，应答与 ClaimQueuedChatMessages 同形。
func (a *App) PeerClaimQueued(req peer_svc.ClaimQueuedRequest) (*chat_svc.ClaimQueuedMessagesResponse, error) {
	if svc := peerSvcAccessor(); svc != nil {
		res, err := svc.ClaimQueued(a.ctx, req)
		return res, codedError(err)
	}
	return nil, errPeerServiceUnavailable
}

// PeerMessageQueue 交回远端会话最后发来的一份队列，给收到它之后才打开的标签页用；没收到过为 null。
// 入参是裸 string，理由同 PeerDetach。
func (a *App) PeerMessageQueue(fingerprint string, conversationID string) (*peer_svc.PeerMessageQueue, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.MessageQueue(devicefp.Carrier(fingerprint), conversationID), nil
	}
	return nil, errPeerServiceUnavailable
}

// PeerCapabilities 问远端一条会话的能力与送达方式。
func (a *App) PeerCapabilities(req peer_svc.CapabilitiesRequest) (*peer_svc.SessionCapabilities, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Capabilities(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerSubmitAnswer 回答远端会话上挂起的提问（R10），AlreadyHandled 如实上浮。
func (a *App) PeerSubmitAnswer(req peer_svc.SubmitAnswerRequest) (*wire.PeerSessionControlResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.SubmitAnswer(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerSubmitToolPermission 决定远端会话上挂起的工具权限（R10）。
func (a *App) PeerSubmitToolPermission(req peer_svc.SubmitToolPermissionRequest) (*wire.PeerSessionControlResult, error) {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.SubmitToolPermission(a.ctx, req)
	}
	return nil, errPeerServiceUnavailable
}

// PeerDetach 结束本端对一条远端会话的接入（R19：关闭 Tab 只结束本端接入，不删除
// 对端会话）。
// 入参保持裸 string:Wails codegen 会把具名 Go 类型原样写进 App.d.ts 的方法签名,
// 而它只为**结构体字段**生成 TS 类型,方法签名上的 devicefp.Carrier 因此指向一个
// models.ts 里并不存在的命名空间,前端 tsc 直接判红。角色在这里进服务层时声明。
func (a *App) PeerDetach(fingerprint string, conversationID string) error {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Detach(a.ctx, devicefp.Carrier(fingerprint), conversationID)
	}
	return errPeerServiceUnavailable
}

// peerClose 关闭全部对端中继连接（App 退出时调用）。
func (a *App) peerClose() error {
	if svc := peerSvcAccessor(); svc != nil {
		return svc.Close()
	}
	return nil
}
