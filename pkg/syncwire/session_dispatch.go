package syncwire

import (
	"fmt"
	"slices"
)

// 派发方式(SessionDispatchPayload.Method)。
const (
	DispatchMethodAgrctlSend = "agrctl_send"
	DispatchMethodAgentCall  = "agent_call"
)

// 派发状态(SessionDispatchPayload.Status);后三个是终态。
const (
	DispatchStatusQueued    = "queued"
	DispatchStatusRunning   = "running"
	DispatchStatusCompleted = "completed"
	DispatchStatusFailed    = "failed"
	DispatchStatusCanceled  = "canceled"
)

var (
	dispatchMethods  = []string{DispatchMethodAgrctlSend, DispatchMethodAgentCall}
	dispatchStatuses = []string{
		DispatchStatusQueued, DispatchStatusRunning, DispatchStatusCompleted, DispatchStatusFailed, DispatchStatusCanceled,
	}
)

// SessionDispatchPayload 是 kind=session_dispatch 的载荷:一条会话把任务派给了另一条会话。
// 只有标识、枚举与时间;任务原文与最后回复是对话内容,只由会话镜像上传,GuardPayload 不收
// 清单之外的键。每一条只由发起派发的那台桌面端写。
type SessionDispatchPayload struct {
	// 两端会话在账号里的身份(uuid)。空串 = 那一端没有保存到账号;它后来保存时同一个对象会
	// 再推一次补上。至少一端非空。
	DispatcherConversationID string `json:"dispatcher_conversation_id"`
	DispatchedConversationID string `json:"dispatched_conversation_id"`
	// Method 取 DispatchMethod* 之一。
	Method string `json:"method"`
	// Isolated 为 true 时被派发的会话是隔离的子会话。
	Isolated bool `json:"isolated"`
	// Status 取 DispatchStatus* 之一。
	Status string `json:"status"`
	// StartedAt / FinishedAt 是派发与进入终态的时刻(Unix 毫秒);FinishedAt 为 0 = 还没结束。
	StartedAt  int64 `json:"started_at"`
	FinishedAt int64 `json:"finished_at"`
}

// checkSessionDispatch 核对枚举与「至少一端已保存」。缺键不在这里报,由必填检查点名。
func checkSessionDispatch(obj map[string]any) error {
	for key, allowed := range map[string][]string{"method": dispatchMethods, "status": dispatchStatuses} {
		value, present := obj[key]
		if text, ok := value.(string); present && value != nil && (!ok || !slices.Contains(allowed, text)) {
			return fmt.Errorf("sync payload kind %s field %q: %w", KindSessionDispatch, key, ErrPayloadInvalidValue)
		}
	}
	if obj["dispatcher_conversation_id"] == "" && obj["dispatched_conversation_id"] == "" {
		return fmt.Errorf("sync payload kind %s names no saved session: %w", KindSessionDispatch, ErrPayloadInvalidValue)
	}
	return nil
}
