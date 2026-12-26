package protowire

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 会话摘要的编解码只许有这一处。
//
// 桌面端出站应答、agentred 出站应答、桌面端解对端清单、桌面端解 agentred 清单都用它。
// 抄成几份的话,proto3 分辨不了「没发这一格」与「发了零值」—— 加一个字段时漏掉其中
// 任何一处,编译器不会报错,往返测试也不会红:发的是零值、解的也是零值,只是标题变空、
// 最后活动时间变 0、思考力度悄悄退回「跟随后端配置」。这类缺陷只会在用户的清单里露面。
// TS 侧同一件事也只有一份(agentre-wire 的 sessionListFromProtobuf)。

// SessionSummaryToProto 把一条会话摘要编成线格式。
//
// PeerFingerprint 在 Go 这一侧是 devicefp.Initiator(发起方角色),线上是裸 string ——
// 角色类型与线格式之间的那次转换只发生在这里。转换点少而集中是 devicefp 那个包
// 明说的边界纪律:wire ↔ handler 上转一次,不在每个调用点各转一次。
func SessionSummaryToProto(value wire.SessionSummary) *agentrewire.SessionSummary {
	var origin *agentrewire.TurnOrigin
	if value.Origin != nil {
		origin = &agentrewire.TurnOrigin{
			Kind:   value.Origin.Kind,
			Name:   value.Origin.Name,
			Person: value.Origin.Person,
		}
	}
	return &agentrewire.SessionSummary{
		ConversationId:     value.ConversationID,
		PeerFingerprint:    string(value.PeerFingerprint),
		AgentId:            value.AgentID,
		Title:              value.Title,
		AgentSyncId:        value.AgentSyncID,
		ProviderSessionId:  value.ProviderSessionID,
		Cwd:                value.Cwd,
		ProjectSyncId:      value.ProjectSyncID,
		BackendType:        value.BackendType,
		LifecycleState:     value.LifecycleState,
		WaitingForInput:    value.WaitingForInput,
		LatestSeq:          value.LatestSeq,
		LastMessageAt:      value.LastMessageAt,
		ProviderKey:        value.ProviderKey,
		ModelKey:           value.ModelKey,
		ReasoningEffort:    value.ReasoningEffort,
		CliModelMode:       value.CLIModelMode,
		CliModel:           value.CLIModel,
		CarrierFingerprint: string(value.CarrierFingerprint),
		Origin:             origin,
		BackgroundWork:     backgroundWorkToProto(value.BackgroundWork),
		QueuedMessages:     int32(value.QueuedMessages), // #nosec G115 -- 一个会话的排队条数
	}
}

// SessionSummaryFromProto 把线格式的一条会话摘要解回来。全程走 getter,对端发来的空
// 指针解成零值摘要而不是 panic —— 清单里的一条坏行不该打断整条补齐链路。
func SessionSummaryFromProto(value *agentrewire.SessionSummary) wire.SessionSummary {
	var origin *wire.TurnOrigin
	if pbOrigin := value.GetOrigin(); pbOrigin != nil {
		origin = &wire.TurnOrigin{
			Kind:   pbOrigin.GetKind(),
			Name:   pbOrigin.GetName(),
			Person: pbOrigin.GetPerson(),
		}
	}
	return wire.SessionSummary{
		ConversationID:     value.GetConversationId(),
		PeerFingerprint:    devicefp.Initiator(value.GetPeerFingerprint()),
		AgentID:            value.GetAgentId(),
		Title:              value.GetTitle(),
		AgentSyncID:        value.GetAgentSyncId(),
		ProviderSessionID:  value.GetProviderSessionId(),
		Cwd:                value.GetCwd(),
		ProjectSyncID:      value.GetProjectSyncId(),
		BackendType:        value.GetBackendType(),
		LifecycleState:     value.GetLifecycleState(),
		WaitingForInput:    value.GetWaitingForInput(),
		LatestSeq:          value.GetLatestSeq(),
		LastMessageAt:      value.GetLastMessageAt(),
		ProviderKey:        value.GetProviderKey(),
		ModelKey:           value.GetModelKey(),
		ReasoningEffort:    value.GetReasoningEffort(),
		CLIModelMode:       value.GetCliModelMode(),
		CLIModel:           value.GetCliModel(),
		CarrierFingerprint: devicefp.Carrier(value.GetCarrierFingerprint()),
		Origin:             origin,
		BackgroundWork:     backgroundWorkFromProto(value.GetBackgroundWork()),
		QueuedMessages:     int(value.GetQueuedMessages()),
	}
}

// backgroundWorkToProto 编后台工作计数;什么都没有时线上未设。
func backgroundWorkToProto(value *wire.BackgroundWork) *agentrewire.BackgroundWork {
	if !value.Counts().Any() {
		return nil
	}
	return &agentrewire.BackgroundWork{Agents: int32(value.Agents), Commands: int32(value.Commands)} // #nosec G115 -- 一个会话的任务数
}

func backgroundWorkFromProto(value *agentrewire.BackgroundWork) *wire.BackgroundWork {
	if value == nil {
		return nil
	}
	return &wire.BackgroundWork{Agents: int(value.GetAgents()), Commands: int(value.GetCommands())}
}
