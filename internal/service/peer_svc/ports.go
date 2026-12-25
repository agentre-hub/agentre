// Package peer_svc 是桌面端**出站**对端（另一台桌面端）的会话级客户端（任务 10，
// R18/R19 的出站半边；入站半边在 internal/peer 的 Inbound）。
//
// 传输层复用 server_svc 经账号中继产出的已握手连接：DialDesktopRelay 把「目标桌面
// 端 App 没运行」映射成 ErrDesktopAppNotRunning（与 agentred 离线是两种说法，R2），
// peer.NewOutbound 再把 wire 会话族（list / run / attach / pull / steer / answer /
// tool-permission）包装成类型化方法。本包持有一台远端桌面端一条常驻中继连接：
// Attach 登记实时订阅后，canonical 事件帧经 Emitter 推给前端（R19 / R6）。
package peer_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Dialer 拨到一台具名桌面端。真实现是 server_svc.ServerSvc（DialDesktopRelay）；
// 单测注入直连假对端的 dialer。
type Dialer interface {
	DialDesktopRelay(ctx context.Context, desktopFingerprint devicefp.Carrier, peerFingerprint devicefp.Initiator) (client.ProtobufConnection, error)
}

// Emitter 把 Attach 后的实时事件帧推给上层（生产是 Wails EventsEmit，单测是 spy）。
type Emitter interface {
	Emit(event PeerEvent)
	EmitQueue(queue PeerMessageQueue)
	EmitDisconnected(gone PeerDisconnected)
}

// FingerprintProvider 交出本机设备指纹（R5 硬不变量）。真实现是 remote_device_svc。
type FingerprintProvider interface {
	DeviceFingerprint() (devicefp.Carrier, error)
}

// AgentLookup 是 peer_svc 需要的 agent 行读取子集（派活时把 agentId 翻成账号级
// AgentSyncID，见 RunFreshRequest）。
type AgentLookup interface {
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
}

// ProjectLookup 是 peer_svc 需要的项目行读取子集（派活时把 projectId 翻成这台机器
// 上该项目的 cwd，见 RunFreshRequest）。
type ProjectLookup interface {
	Find(ctx context.Context, id int64) (*project_entity.Project, error)
}

// PeerEvent 是一条推给前端的实时事件帧，带目标指纹供前端按 Peer Tab 路由。
type PeerEvent struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	Seq            int64            `json:"seq,omitempty"`
	// Preview 标出逐片段的预览帧：同一段内容落库后还会作为持久帧再来一次。
	Preview bool            `json:"preview,omitempty"`
	Event   json.RawMessage `json:"event"`
	// Turn 非空时这一条只说一轮开始或结束，没有 Event。
	Turn *PeerTurn `json:"turn,omitempty"`
}

// PeerTurn 是对端会话上一轮的开始或结束。
type PeerTurn struct {
	Ended bool `json:"ended,omitempty"`
	// OK 只在 Ended 时有意义：这一轮正常结束（没出错、没被停止）。
	OK bool `json:"ok,omitempty"`
}

// EventName 是 peer_svc → 前端的事件通道名（Wails EventsOn 用同名订阅）。
const EventName = "peer.event"

// QueueEventName 是「一条对端会话的排队消息变了」的事件通道名,载荷是 PeerMessageQueue。
const QueueEventName = "peer.message-queue"

// PeerMessageQueue 是对端会话此刻排队中与未发送的消息,以对端为准;快照的形状同本机会话的
// chat_svc.ChatMessageQueue。
type PeerMessageQueue struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	turnhandover.Snapshot
}

// DisconnectedEventName 是「到一台对端的连接断了」的事件通道名,载荷是 PeerDisconnected。
const DisconnectedEventName = "peer.disconnected"

// PeerDisconnected 列出因此不再收到实时事件的会话。重新 Attach 会再拨一次;拉平历史之后对端把此刻的
// 队列发过来,它重启过的话 HostRunID 已经换新。
type PeerDisconnected struct {
	Fingerprint     devicefp.Carrier `json:"fingerprint"`
	ConversationIDs []string         `json:"conversationIds"`
}

// RunFreshRequest 是「把一条新对话派到一台具名桌面端」（R18）的入参。peer_svc 把
// agentId / projectId 翻成本机已知的账号级 AgentSyncID 与该项目在本机的 cwd，
// 然后走 wire runtime.run（FreshSession 恒置 true）。返回对端建出的真实会话 id。
// ListSessionsRequest 是设备页下钻要的那一页：哪台机器、从哪接着翻、一页几条。
// Limit 为 0 时对端交出整份（协议里「不分页」那一档），调用方一般不该这么要。
type ListSessionsRequest struct {
	Fingerprint devicefp.Carrier `json:"fingerprint"`
	Cursor      string           `json:"cursor,omitempty"`
	Limit       int              `json:"limit,omitempty"`
}

type RunFreshRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	AgentID        int64            `json:"agentId"`
	ProjectID      int64            `json:"projectId"`
	Title          string           `json:"title,omitempty"`
	UserText       string           `json:"text"`
	PermissionMode string           `json:"permissionMode,omitempty"`
	ProviderKey    string           `json:"providerKey,omitempty"`
	ModelKey       string           `json:"modelKey,omitempty"`
	// ReasoningEffort 是草稿态选中的思考力度（spec 2026-09-01「新建会话」）：与上面
	// 那对瞬态 ModelTarget 同一条规则，仅新建会话（这条派发本就恒为新建）随首条消息
	// 过线；空串 = 跟随对端那一档 backend 的配置。
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// CLIModelMode / CLIModel 是草稿态的 CLI 模型三态选择，同一条规则原样过线。
	CLIModelMode string `json:"cliModelMode,omitempty"`
	CLIModel     string `json:"cliModel,omitempty"`
	// EngineProfileSyncID 是「这次改用」的引擎配置的账号级同步身份（本地 ID 在两台机器上
	// 不同）；空 = 对端按成员生效的那份。Fingerprint 是用户选定的设备：对端复核自己通过后
	// 照此执行，不通过把原因返回，绝不重挑。
	EngineProfileSyncID string `json:"engineProfileSyncId,omitempty"`
	// Images 可以单独发，没有文字。
	Images []chat_svc.SendImage `json:"images,omitempty"`
}

// AttachRequest 是「接入对端一条会话并开始接收实时流」（R19 / R6）的入参。
type AttachRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
}

// PullRequest 是「按游标拉一页对端会话历史」（R19 / R7）的入参。
type PullRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	Cursor         int64            `json:"cursor"`
	Limit          int              `json:"limit,omitempty"`
}

// SteerRequest 是「向已接入的对端会话发一条新消息」（R19 / R9）的入参。
type SteerRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	// QueuedID 由前端生成,对端沿用;空 = 对端生成。
	QueuedID string `json:"queuedId,omitempty"`
	Text     string `json:"text"`
	// SurfaceReplies 见 RunRequest.SurfaceReplies。
	SurfaceReplies []agentruntime.SurfaceReply `json:"surfaceReplies,omitempty"`
	// Mode 是送达方式;空 = 对端那条会话的默认方式。
	Mode   agentruntime.DeliveryMode `json:"mode,omitempty"`
	Images []chat_svc.SendImage      `json:"images,omitempty"`
}

// ChangeSteerModeRequest 给对端一条还没送达的排队消息改送达方式。
type ChangeSteerModeRequest struct {
	Fingerprint    devicefp.Carrier          `json:"fingerprint"`
	ConversationID string                    `json:"conversationId"`
	QueuedID       string                    `json:"queuedId"`
	Mode           agentruntime.DeliveryMode `json:"mode"`
}

// ClaimQueuedRequest 领走对端会话上排队中或未发送的消息,字段同 chat_svc.ClaimQueuedMessagesRequest。
type ClaimQueuedRequest struct {
	Fingerprint    devicefp.Carrier    `json:"fingerprint"`
	ConversationID string              `json:"conversationId"`
	ClaimID        string              `json:"claimId"`
	Scope          chat_svc.ClaimScope `json:"scope"`
	IDs            []string            `json:"ids,omitempty"`
	Discard        bool                `json:"discard,omitempty"`
}

// CapabilitiesRequest 问对端一条会话的能力。BackendType 是 Attach 交回的那个。
type CapabilitiesRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	BackendType    string           `json:"backendType"`
}

// SessionCapabilities 是对端一条会话的能力：支持的能力名，与运行中发的消息能用哪些送达方式。
type SessionCapabilities struct {
	Capabilities []string                     `json:"capabilities"`
	Delivery     agentruntime.DeliveryProfile `json:"delivery"`
}

// PeerAnswer 是回答提问时的一条答案（与前端 AskAnswerDTO 同形，questionIndex /
// labels / otherText）。
type PeerAnswer struct {
	QuestionIndex int      `json:"questionIndex"`
	Labels        []string `json:"labels"`
	OtherText     string   `json:"otherText,omitempty"`
}

// SubmitAnswerRequest 是「回答对端会话上挂起的用户提问」（R10）的入参。应答携带
// AlreadyHandled：同一待决策已被别的端处理过时如实报告，而非报错或静默成功。
type SubmitAnswerRequest struct {
	Fingerprint    devicefp.Carrier `json:"fingerprint"`
	ConversationID string           `json:"conversationId"`
	RequestID      string           `json:"requestId"`
	Answers        []PeerAnswer     `json:"answers,omitempty"`
	Skipped        bool             `json:"skipped,omitempty"`
}

// SubmitToolPermissionRequest 是「决定对端会话上挂起的工具权限」（R10）的入参。
type SubmitToolPermissionRequest struct {
	Fingerprint        devicefp.Carrier `json:"fingerprint"`
	ConversationID     string           `json:"conversationId"`
	RequestID          string           `json:"requestId"`
	Allow              bool             `json:"allow"`
	AlwaysAllowSession bool             `json:"alwaysAllowSession,omitempty"`
	DenyReason         string           `json:"denyReason,omitempty"`
}

// PeerSvc 是桌面端出站对端客户端的窄接口。服务只在内存里持有中继连接与实时订阅，
// 不持久化任何会话内容（硬不变量：server 与对端内容都不落本机盘）。
type PeerSvc interface {
	// ListSessions 列出对端桌面上的一页会话（短连接）。目标 App 未运行时返回
	// server_svc.ErrDesktopAppNotRunning（R2 与「机器离线」区分）。
	//
	// 分页参数原样过线：设备页下钻按页要，不再把对端的整张会话表搬回本机。
	ListSessions(ctx context.Context, req ListSessionsRequest) (*wire.SessionListResult, error)
	// RunFresh 在远端桌面端上新建一条会话并跑首轮（R18），返回对端真实会话 id。
	RunFresh(ctx context.Context, req RunFreshRequest) (wire.RunAck, error)
	// Run 在对端一条**已经存在**的会话上起新一轮（长连接）。对端会话空闲时 Steer
	// 无轮次可插，这一条是它的出路，见 run.go。
	Run(ctx context.Context, req RunRequest) (wire.RunAck, error)
	// Attach 接入对端会话并开始接收实时流，返回高水位游标（短连接建立常驻连接）。
	Attach(ctx context.Context, req AttachRequest) (*wire.SessionAttachResult, error)
	// Pull 拉一页游标之后的历史（长连接，会话需已 Attach）。
	Pull(ctx context.Context, req PullRequest) (*wire.SessionPullResult, error)
	// Steer 向已接入的对端会话发一条新消息（长连接），交回对端认的号与引擎的回执。
	Steer(ctx context.Context, req SteerRequest) (wire.SteerResult, error)
	// ChangeSteerMode 给对端一条还没送达的排队消息改送达方式（长连接），交回新的回执。
	ChangeSteerMode(ctx context.Context, req ChangeSteerModeRequest) (wire.SteerResult, error)
	// ClaimQueued 把对端会话上排队中或未发送的消息领走（长连接）,对端一次装不下时自己领完。
	//
	// Steer / ChangeSteerMode / ClaimQueued 的错误码:ChatSteerNoActive 没有在跑的
	// 一轮;ChatCancelNotFound 已经没有这一条;RemoteRunnerConnectionLost 不知道执行端收没收到;其余
	// 是拒绝（Steer 拨不通也在其中:确知没有发出去）。
	ClaimQueued(ctx context.Context, req ClaimQueuedRequest) (*chat_svc.ClaimQueuedMessagesResponse, error)
	// MessageQueue 是对端会话最后发来的一份队列,给收到它之后才打开的界面用;没收到过为 nil。
	MessageQueue(fingerprint devicefp.Carrier, conversationID string) *PeerMessageQueue
	// Capabilities 问对端一条会话的能力（长连接）。
	Capabilities(ctx context.Context, req CapabilitiesRequest) (*SessionCapabilities, error)
	// SubmitAnswer 回答对端会话上挂起的提问（长连接），AlreadyHandled 如实上浮。
	SubmitAnswer(ctx context.Context, req SubmitAnswerRequest) (*wire.PeerSessionControlResult, error)
	// SubmitToolPermission 决定对端会话上挂起的工具权限（长连接），语义同 SubmitAnswer。
	SubmitToolPermission(ctx context.Context, req SubmitToolPermissionRequest) (*wire.PeerSessionControlResult, error)
	// Detach 结束本端对一条对端会话的接入（长连接）。只解除本地订阅，不删除对端会话
	// （R19：关闭 Tab 只结束本端接入）。该指纹名下没有其它接入会话时关闭中继连接。
	Detach(ctx context.Context, fingerprint devicefp.Carrier, conversationID string) error
	// Close 关闭全部对端中继连接（App 退出）。
	Close() error
}

// Default 返回默认实现单例（由 composition root 在 internal/app 注入）。
func Default() PeerSvc { return defaultSvc }

// SetDefault 注入默认实现。
func SetDefault(s PeerSvc) { defaultSvc = s }
