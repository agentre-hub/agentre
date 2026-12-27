// Package peer owns the desktop's inbound, session-level peer surface.
package peer

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/daemon/relaytransport"
	"github.com/agentre-hub/agentre/internal/daemon/terminal"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type inboundSessionAdapter interface {
	ListPeerSessions(ctx context.Context, params wire.SessionListParams) (*wire.SessionListResult, error)
	CountPeerSessions(ctx context.Context) (*wire.SessionCountsResult, error)
	ActivityRollup(context.Context, string, string) ([]activityrollup.Bucket, error)
	AttachPeerSession(context.Context, wire.SessionAttachParams, chat_svc.PeerSessionSubscriber) (wire.SessionAttachResult, error)
	PullPeerSession(context.Context, wire.SessionPullParams, chat_svc.PeerSessionSubscriber) (wire.SessionPullResult, error)
	PendingPeerSessionWaiters(context.Context, wire.SessionPendingWaitersParams) (wire.SessionPendingWaitersResult, error)
	Delete(context.Context, *chat_svc.DeleteRequest) (*chat_svc.DeleteResponse, error)
	StopPeerSession(ctx context.Context, conversationID string) (undelivered int, err error)
	RunPeerSession(context.Context, wire.RunParams, chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error)
	EnqueuePeerSession(context.Context, wire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error)
	PeerSessionDelivery(context.Context, string, engine_profile_entity.BackendType) (agentruntime.DeliveryProfile, error)
	CancelPeerSessionQueued(context.Context, wire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error)
	ClaimPeerSessionQueued(ctx context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error)
	AnswerPeerUserQuestion(context.Context, wire.SubmitAnswerParams) (chat_svc.PeerSessionControlResult, error)
	AnswerPeerToolPermission(context.Context, wire.SubmitToolPermissionParams) (chat_svc.PeerSessionControlResult, error)
	SetPermissionMode(context.Context, *chat_svc.SetPermissionModeRequest) (*chat_svc.SetPermissionModeResponse, error)
	SetChatSessionModelTarget(context.Context, *chat_svc.SetChatSessionModelTargetRequest) (*chat_svc.SetChatSessionModelTargetResponse, error)
	SetChatSessionReasoningEffort(context.Context, *chat_svc.SetChatSessionReasoningEffortRequest) (*chat_svc.SetChatSessionReasoningEffortResponse, error)
	SetChatSessionCLIModel(context.Context, *chat_svc.SetChatSessionCLIModelRequest) (*chat_svc.SetChatSessionCLIModelResponse, error)
}

// Inbound keeps the desktop registered through one reconnecting relay link and
// turns relay-initiated virtual channels into private Protobuf RPC registries.
type Inbound struct {
	link             *relaytransport.HubLink
	mux              *relaytransport.Multiplexer
	protobufRegistry *protorpc.Registry
	// portForward 是这台桌面端**作为被访问的一方**时那一份判定(声明族 + 拨号闸门)。
	// 声明族进注册面,流族按连接挂 —— 两边共用这一个,声明表与闸门只有一个答复处。
	portForward *portforward.Handlers
	// terminals 是这台桌面端开终端用的后端。
	terminals handlers.PTYBackend
}

// newDevicePortForward 建这台桌面端作为**被访问的一方**时那一份判定:声明族 + 拨号
// 闸门。只拨声明里存着的目标,open 只带映射 id —— 目标不由请求携带。
//
// 它是个函数而不是散在各处的字面量,因为守卫用例要打在**生产装配**上:自己拼一份会把
// 「桌面端到底挂了什么」偷换成「我这条用例挂了什么」。
func newDevicePortForward() *portforward.Handlers {
	return portforward.NewHandlers(portforward.Options{
		Repo: port_forward_repo.NewPortForward(), Dial: portforward.DialTarget, Apps: desktopInboundApps{}.running,
	})
}

func NewInbound(link *relaytransport.HubLink) *Inbound {
	portForward := newDevicePortForward()
	return &Inbound{
		link:             link,
		mux:              relaytransport.NewMultiplexer(link),
		protobufRegistry: NewProtobufInboundRegistry(productionProtobufInboundDeps(portForward)),
		portForward:      portForward,
		terminals:        terminal.LocalBackend(),
	}
}

func (p *Inbound) Run(ctx context.Context) error {
	defer p.mux.Close()
	go p.serve(ctx)
	return p.link.Run(ctx)
}

func (p *Inbound) serve(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case channel := <-p.mux.Accept():
			if channel == nil {
				return
			}
			if channel.ID() == relaytransport.SignalChannelID {
				go drainReservedChannel(channel)
				continue
			}
			conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(channel), p.protobufRegistry.Clone())
			p.bindProtobufConn(conn)
			go conn.Serve(ctx)
		}
	}
}

// drainReservedChannel 读掉并丢弃保留通道上的帧（决策 13/14）。
//
// 这条入站链路拨的是与 agentred 同一个端点（/v1/relay/daemon），而服务端在那个
// 端点上给每一条连接都开一条保留通道运送账号信号。桌面端在这里**不消费**它：
// 账号信号由这台桌面端唯一的常驻中继客户端连接送达（server_svc 的
// residentRelay.serveSignal），在入站链路上再消费一份只会让同一条信号触发两次
// 同步。要紧的是它绝不能被包成一条 RPC 连接——保留通道只出不进，服务端也从不在
// 它上面完成握手，把它交给注册表就等于让一条没有鉴权的通道去答 RPC。
//
// 读到底而不是当场 Close：关掉它会让服务端那侧的信号写入失败，而这条通道对本端
// 无害；连接收尾时 mux 会一并清掉它。
func drainReservedChannel(channel relaytransport.PayloadChannel) {
	for {
		if _, err := channel.ReadPayload(); err != nil {
			return
		}
	}
}

// bindProtobufConn 是桌面端的**每连接注册面**:挂那些生命周期跟着这一条连接走的方法族。
//
// 转发流族与终端族(与 agentred 的 bindProtobufConn 同形):流与终端的生命周期跟着承载它
// 的连接走,连接一断就把它开着的那些全关掉。声明族不在这里 —— 一张声明
// 表属于这台机器,不属于某一条连接。
//
// 它是一个具名方法而不是 serve 里的两行,因为「桌面端的每条连接到底挂了什么」必须有个
// 用例问得到,而那个用例不该自己拼一份装配。
func (p *Inbound) bindProtobufConn(conn *protorpc.Conn) {
	portforward.BindConn(conn, p.portForward, wireinbound.RequireAuthenticated)
	p.bindTerminal(conn)
}

func localProjectID(ctx context.Context, syncID string) (int64, error) {
	id, err := syncstate_repo.SyncState().FindLocalID(ctx, syncwire.KindProject, syncID)
	if err != nil {
		return 0, &protorpc.Error{Code: protorpc.CodeInternal, Message: err.Error()}
	}
	if id == 0 {
		return 0, &protorpc.Error{Code: wire.ErrCodeProjectNotSynced, Message: "project not synced to this machine"}
	}
	return id, nil
}

func projectPathError(err error) error {
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case code.ProjectNotFound:
			return &protorpc.Error{Code: wire.ErrCodeProjectNotSynced, Message: httpErr.Msg}
		case code.ProjectInvalidPath:
			return &protorpc.Error{Code: wire.ErrCodeProjectInvalidPath, Message: httpErr.Msg}
		case code.ProjectPathNotExist:
			return &protorpc.Error{Code: wire.ErrCodeProjectPathNotFound, Message: httpErr.Msg}
		}
	}
	return &protorpc.Error{Code: protorpc.CodeInternal, Message: err.Error()}
}

// steerError 给会话层的失败配上协议码:对端据此分辨「这一轮已经结束」「已被 AI 读走」、
// 「编号用过了」与「不支持」,与 agentred 答的是同一套;另有一种只有桌面端会答:转交给 agentred 之后断了
// 线,结果不明。说明仍是会话层那一句。
func steerError(err error) error {
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case code.ChatSteerNoActive:
			return &protorpc.Error{Code: wire.ErrCodeNoActiveTurn, Message: httpErr.Msg}
		case code.ChatCancelNotFound:
			return &protorpc.Error{Code: wire.ErrCodeSteerNotFound, Message: httpErr.Msg}
		case code.ChatQueuedIDExists:
			return &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: httpErr.Msg}
		case code.ChatSteerUnsupported, code.ChatCancelUnsupported, code.EngineProfileTypeUnsupported:
			return &protorpc.Error{Code: wire.ErrCodeUnsupported, Message: httpErr.Msg}
		case code.RemoteRunnerConnectionLost:
			return &protorpc.Error{Code: wire.ErrCodeOutcomeUnknown, Message: httpErr.Msg}
		}
	}
	return err
}

func reportLocalPaths(ctx context.Context) {
	if err := sync_svc.ReportLocalPathsNow(ctx); err != nil {
		logger.Ctx(ctx).Debug("peer.reportLocalPaths: immediate report failed, polling will catch up", zap.Error(err))
	}
}

func requireOwnOrigin(originPeer devicefp.Initiator) error {
	if originPeer == "" {
		return nil
	}
	device := remote_device_svc.Default()
	if device == nil {
		return &protorpc.Error{Code: -32001, Message: "unauthorized"}
	}
	fingerprint, err := device.DeviceFingerprint()
	if err != nil || fingerprint == "" || fingerprint != devicefp.Carrier(originPeer) {
		return &protorpc.Error{Code: -32001, Message: "unauthorized"}
	}
	return nil
}
