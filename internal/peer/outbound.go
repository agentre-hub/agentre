// outbound.go 是桌面端会话级的**出站**对端客户端（任务 10，R18/R19 的出站半边；
// 入站半边在 inbound.go）。传输层复用 server_svc 经账号中继产出的 *client.Client
// （DialDaemonRelay / DialDesktopRelay），本文件不新增任何传输：它只把既有的 wire
// 会话族（list / attach / pull / run / steer / answer / tool-permission）包装成
// 类型化方法，并提供 runtime.event 通知订阅——桌面 A 派活给桌面 B、以及按
// 「设备 → 会话列表 → 一条会话」接入 B 上既有会话，走的都是这一套。
package peer

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Outbound 是拨到另一台桌面端（或 agentred）的会话级客户端。调用方把
// server_svc.DialDesktopRelay 产出的已握手 *client.Client 交给它，peer 指纹
// 只在构造时记录为只读标识，不参与鉴权。
type Outbound struct {
	c  client.ProtobufConnection
	fp devicefp.Carrier
}

// NewOutbound 包装一条已握手、已鉴权的对端中继连接。peerFingerprint 是该目标的
// 设备指纹（DialDesktopRelay 的目标），仅用于会话清单的 PeerFingerprint 语义。
func NewOutbound(c client.ProtobufConnection, peerFingerprint devicefp.Carrier) *Outbound {
	return &Outbound{c: c, fp: peerFingerprint}
}

// PeerFingerprint 返回这条连接指向的对端指纹（会话合并键的一半，见 R20）。
func (o *Outbound) PeerFingerprint() devicefp.Carrier { return o.fp }

// Closed 在底层中继连接断开时关闭。
func (o *Outbound) Closed() <-chan struct{} { return o.c.Closed() }

// Close 释放中继连接。幂等。
func (o *Outbound) Close() error { return o.c.Close() }

// ListSessions 列出对端桌面上的一页会话（R19 / R4）。应答形状复用
// wire.SessionSummary，标题、状态、等待输入、最后活动与 Agent 身份齐全，
// 不存在轮 A 的退化形态。
//
// params 原样过线：不带 Limit 就是不分页（对端交出整份），设备页下钻按页要。
func (o *Outbound) ListSessions(ctx context.Context, params wire.SessionListParams) (*wire.SessionListResult, error) {
	request := &agentrewire.SessionListRequest{
		Keyword:         params.Keyword,
		Cursor:          params.Cursor,
		Limit:           int32(params.Limit),
		ConversationIds: params.ConversationIDs,
	}
	response, err := wirecall.SessionList(ctx, o.c, request)
	if err != nil {
		return nil, err
	}
	result := &wire.SessionListResult{Cursor: response.GetCursor(), HasMore: response.GetHasMore(), Total: response.GetTotal()}
	for _, s := range response.Sessions {
		result.Sessions = append(result.Sessions, protowire.SessionSummaryFromProto(s))
	}
	return result, nil
}

// Attach 把这条连接登记为某条远程会话的实时订阅者（R19 / R6）：此后对端把该会话
// 的 canonical 事件经 runtime.event 推回本连接，直到 Close。LatestSeq 是补齐历史
// 的高水位游标。
func (o *Outbound) Attach(ctx context.Context, params wire.SessionAttachParams) (wire.SessionAttachResult, error) {
	response, err := wirecall.SessionAttach(ctx, o.c, &agentrewire.SessionAttachRequest{ConversationId: params.ConversationID, PeerFingerprint: string(params.PeerFingerprint)})
	if err != nil {
		var result wire.SessionAttachResult
		return result, err
	}
	return wire.SessionAttachResult{ConversationID: response.ConversationId, BackendType: response.BackendType, LifecycleState: response.LifecycleState, LatestSeq: response.LatestSeq}, nil
}

// Pull 拉一页游标之后的持久帧历史（R19 / R7）。桌面端的历史不回收，因此
// OldestSeq 恒为第一条（空历史为 0）。
func (o *Outbound) Pull(ctx context.Context, params wire.SessionPullParams) (wire.SessionPullResult, error) {
	response, err := wirecall.SessionPull(ctx, o.c, &agentrewire.SessionPullRequest{ConversationId: params.ConversationID, PeerFingerprint: string(params.PeerFingerprint), Cursor: params.Cursor, Limit: int32(params.Limit)})
	if err != nil {
		var result wire.SessionPullResult
		return result, err
	}
	result := wire.SessionPullResult{Cursor: response.Cursor, HasMore: response.HasMore, OldestSeq: response.OldestSeq}
	for _, e := range response.Notifications {
		protowire.SetNotificationSeq(e.Payload, e.Seq)
		method, value, x := protowire.ProtoNotificationToWire(e.Payload)
		if x != nil {
			return result, x
		}
		// 不在这里 marshal:Params 装帧本身,真正需要 JSON 的是再往前一步的 Wails
		// 边界,那一跳由 DurableNotification.MarshalJSON 落出同样的形状。
		result.Notifications = append(result.Notifications, wire.DurableNotification{Seq: e.Seq, Method: method, Params: value, Createtime: e.GetCreatetime()})
	}
	return result, nil
}

// RunFresh 在对端桌面端上新建一条会话并跑首轮（R18）。ConversationID 由**本端**铸
// （决策 1：发起端铸号，对端从不发号），对端按「本机查无这条对话」判定建新会话：
// AgentSyncID 是账号级 Agent 标识、Cwd 是本端上报的该机器项目路径。对端建出真会话后
// 把**同一个** ConversationID 放进 RunAck 交回 —— 那条对话的身份自始至终只有一个。
// FreshSession 恒置 true：即便对端落库里有旧上下文也不许续，杜绝派活撞上挂账残留。
func (o *Outbound) RunFresh(ctx context.Context, params wire.RunParams) (wire.RunAck, error) {
	params.FreshSession = true
	return o.Run(ctx, params)
}

// Run 是同一条 runtime.run，但**不替调用方声明 FreshSession**。
//
// 它服务的是另一件事：对端一条**已经存在**的会话此刻空闲，要在它上面起新一轮。
// 插话(runtime.steer)在这里没有轮次可插，对端只会回 ErrNoActiveTurn；对端的
// RunPeerSession 则按 ConversationID 解析得出这条对话、原样续上去。
//
// 这一档绝不能借 RunFresh：那个 true 的含义是「即便对端有旧上下文也不许续」，
// 对一条要接着往下说的对话而言是**反向**的声明。桌面端接收侧今天按对话号解析、
// 不看这一格，但一个说反了的声明迟早会被某个执行端当真。
func (o *Outbound) Run(ctx context.Context, params wire.RunParams) (wire.RunAck, error) {
	request, err := protowire.RunRequestToProto(params)
	if err != nil {
		return wire.RunAck{}, err
	}
	// 豁免默认请求预算:对端那边这一条打到的是同一个 runtime.run(解析后端、准备
	// 工作区、拉起 CLI)。截断它 = 本端判派活失败,而对端会话已经建好并开跑。
	ctx = protorpc.WithoutCallTimeout(ctx)
	response, err := wirecall.RuntimeRun(ctx, o.c, request)
	if err != nil {
		var ack wire.RunAck
		return ack, err
	}
	return wire.RunAck{ConversationID: response.ConversationId, ProviderSessionID: response.ProviderSessionId, LaunchPermissionMode: response.LaunchPermissionMode, ProviderFallbackKey: response.ProviderFallbackKey, UserMessageSeq: response.UserMessageSeq, UserMessageMinSeq: response.UserMessageMinSeq}, nil
}

// Steer 往已接入的远程会话发一条新消息（R19 / R9），走对端既有发送路径；ChangeMode 时改的是
// 对端已经排着的那一条。交回对端认的那个号与引擎的回执。
func (o *Outbound) Steer(ctx context.Context, params wire.SteerParams) (wire.SteerResult, error) {
	response, err := wirecall.RuntimeSteer(ctx, o.c, protowire.SteerParamsToProto(params))
	if err != nil {
		return wire.SteerResult{}, asSteerError(err)
	}
	return protowire.SteerResultFromProto(response), nil
}

// ClaimQueued 把对端会话上排队中或未发送的消息领走一批。More 时还有装不下的留在对端,换一个领取号
// 再领。
func (o *Outbound) ClaimQueued(ctx context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
	response, err := wirecall.RuntimeCancelSteer(ctx, o.c, &agentrewire.RuntimeCancelSteerRequest{
		ConversationId: conversationID, QueuedIds: req.IDs, ClaimId: req.ClaimID, Scope: string(req.Scope), Discard: req.Discard,
	})
	if err != nil {
		return turnhandover.Claimed{}, asSteerError(err)
	}
	return protowire.ClaimResponseFrom(response)
}

// Capabilities 问对端某个后端的能力；带着 ConversationID 时送达方式按那条会话答。
func (o *Outbound) Capabilities(ctx context.Context, params wire.CapabilitiesParams) (wire.CapabilitiesResult, error) {
	response, err := wirecall.RuntimeCapabilities(ctx, o.c, &agentrewire.RuntimeCapabilitiesRequest{
		BackendType: params.BackendType, ConversationId: params.ConversationID,
	})
	if err != nil {
		return wire.CapabilitiesResult{}, err
	}
	set := make(map[capability.Capability]bool, len(response.GetCapabilities()))
	for _, entry := range response.GetCapabilities() {
		set[capability.Capability(entry.GetName())] = entry.GetEnabled()
	}
	return wire.CapabilitiesResult{
		Capabilities: capability.Capabilities{Set: set}, Delivery: protowire.DeliveryProfileFromProto(response.GetDelivery()),
	}, nil
}

// peerSteerError 让调用方按 agentruntime 的哨兵分支,而给人看的仍是对端说的那一句。
type peerSteerError struct{ cause, sentinel error }

func (e *peerSteerError) Error() string   { return e.cause.Error() }
func (e *peerSteerError) Unwrap() []error { return []error{e.cause, e.sentinel} }

func asSteerError(err error) error {
	sentinel := wire.FromRPCError(err)
	if errors.Is(err, sentinel) {
		return err
	}
	return &peerSteerError{cause: err, sentinel: sentinel}
}

// SubmitAnswer 回答对端会话上挂起的用户提问（R10）。AlreadyHandled 报告同一待决策
// 已被别的端处理过；没被处理过的应答解出来就是 false。
func (o *Outbound) SubmitAnswer(ctx context.Context, params wire.SubmitAnswerParams) (wire.PeerSessionControlResult, error) {
	response, err := wirecall.RuntimeSubmitAnswer(ctx, o.c, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: params.ConversationID, PeerFingerprint: string(params.PeerFingerprint), RequestId: params.RequestID, Questions: protowire.AskQuestionsToProto(params.Questions), Answers: protowire.AskAnswersToProto(params.Answers), Skipped: params.Skipped})
	if err != nil {
		var result wire.PeerSessionControlResult
		return result, err
	}
	return wire.PeerSessionControlResult{AlreadyHandled: response.AlreadyHandled}, nil
}

// SubmitToolPermission 决定对端会话上挂起的工具权限（R10），AlreadyHandled 语义
// 同 SubmitAnswer。
func (o *Outbound) SubmitToolPermission(ctx context.Context, params wire.SubmitToolPermissionParams) (wire.PeerSessionControlResult, error) {
	response, err := wirecall.RuntimeSubmitToolPermission(ctx, o.c, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: params.ConversationID, PeerFingerprint: string(params.PeerFingerprint), RequestId: params.RequestID, Allow: params.Allow, AlwaysAllowSession: params.AlwaysAllowSession, DenyReason: params.DenyReason})
	if err != nil {
		var result wire.PeerSessionControlResult
		return result, err
	}
	return wire.PeerSessionControlResult{AlreadyHandled: response.AlreadyHandled}, nil
}

// HandleEvent 注册 runtime.event 通知订阅：对端把 attached 会话的 canonical 事件
// 帧推回本连接时，每帧解成 wire.EventFrame 交给 fn。每条连接只注册一次；返回值
// 错误会以 RPC 应答错误形式回给对端（对端忽略通知应答）。
func (o *Outbound) HandleEvent(fn func(wire.EventFrame) error) {
	o.c.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		// 直接转换手上这条已经解好的通知。
		//
		// 不要退回「proto.Marshal 成 RpcFrame 再 UnmarshalEventNotification」那条:
		// 它把上一层栈刚解完的消息重新序列化再反序列化一遍,只为复用一个按字节切入的
		// helper。这里跑的是**每一个 token**。实测(M1,-benchmem):
		//   TextDelta        1041 ns / 413 B / 12 allocs → 43 ns / 48 B / 2 allocs
		//   64KB ToolResult  16.3 µs / 139.8 KB / 13 allocs → 57 ns / 128 B / 2 allocs
		// 大载荷差 285 倍,是因为那条路径会把整个载荷在堆上多拷两遍。
		// internal/daemon/notifier/protobuf.go 早就写明了同一件事:推的是已经转好的
		// 那条消息,不重新转换。
		method, value, err := protowire.ProtoNotificationToWire(notification)
		if err != nil {
			return err
		}
		// 只要用户轮的事件帧。自主续轮的增量不进 Peer 转录(它在对端也不显示),
		// 终态帧 / Started 走的是别的出口。
		if method != wire.NotifyEvent {
			return nil
		}
		frame, ok := value.(*wire.EventFrame)
		if !ok || frame == nil {
			return nil
		}
		return fn(*frame)
	})
}

// HandleQueue 注册对端会话的排队消息通知,回调时机同 HandleTurn。
func (o *Outbound) HandleQueue(fn func(conversationID string, queue turnhandover.Snapshot)) {
	o.c.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		if notification.GetMessageQueue() == nil {
			return nil
		}
		_, value, err := protowire.ProtoNotificationToWire(notification)
		if err != nil {
			return err
		}
		if frame, ok := value.(*wire.MessageQueueFrame); ok {
			fn(frame.ConversationID, protowire.MessageQueueSnapshotOf(frame))
		}
		return nil
	})
}

// TurnBoundary 是对端宣告的一轮开始或结束。
type TurnBoundary struct {
	ConversationID string
	Ended          bool
	// StopErr 是没正常结束的原因（出错或被停止）；空 = 正常结束。
	StopErr string
}

// HandleTurn 注册轮次边界通知的订阅。与 HandleEvent 在同一个 goroutine 上按到达的先后回调。
// 判一轮开始与结束只认它们：持久帧里的 done 是每段回复一条，一轮里可以有好几条。
func (o *Outbound) HandleTurn(fn func(TurnBoundary)) {
	o.c.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		switch notification.GetPayload().(type) {
		case *agentrewire.RpcNotification_TurnStarted, *agentrewire.RpcNotification_AutonomousTurnStarted,
			*agentrewire.RpcNotification_RunResultDone, *agentrewire.RpcNotification_AutonomousTurnDone:
		default:
			return nil
		}
		_, value, err := protowire.ProtoNotificationToWire(notification)
		if err != nil {
			return err
		}
		switch frame := value.(type) {
		case *wire.TurnStartedFrame:
			fn(TurnBoundary{ConversationID: frame.ConversationID})
		case *wire.AutonomousTurnStartedFrame:
			fn(TurnBoundary{ConversationID: frame.ConversationID})
		case *wire.RunResultDoneFrame:
			fn(TurnBoundary{ConversationID: frame.ConversationID, Ended: true, StopErr: frame.StopErrMsg})
		}
		return nil
	})
}
