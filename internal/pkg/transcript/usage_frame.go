package transcript

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// UsageBlockIdx 是用量帧的块下标:它们不来自任何消息,由账本行投影而来。
const UsageBlockIdx = -2

// KeyedUsage 把执行端账本里的一笔(主键 recordID)投影成持久帧。它与转录帧用同一本编号台账,
// 所以断线后随同一次补齐取回;账本行不改不删,一行恒对应一帧、恒是同一个号。
//
// 不算 Fingerprint:那一格只给会被原地修补、要重发的转录帧用。
func KeyedUsage(conversationID string, recordID int64, ev agentruntime.UsageRecorded) KeyedFrame {
	return KeyedFrame{
		Key:        FrameKey{BlockIdx: UsageBlockIdx, Ordinal: int(recordID)},
		Frame:      wire.EventFrame{ConversationID: conversationID, Event: ev},
		Createtime: ev.RecordedAtMs,
	}
}
