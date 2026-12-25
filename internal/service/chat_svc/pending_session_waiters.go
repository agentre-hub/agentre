package chat_svc

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// PendingSessionWaitersResponse 是一条会话此刻仍在等待处理的审批与提问，桌面端待处理
// 卡片按它渲染。
type PendingSessionWaitersResponse struct {
	ToolPermissions  []PendingSessionToolPermission  `json:"toolPermissions"`
	AskUserQuestions []PendingSessionAskUserQuestion `json:"askUserQuestions"`
}

type PendingSessionToolPermission struct {
	RequestID string         `json:"requestId"`
	ToolName  string         `json:"toolName"`
	ToolInput map[string]any `json:"toolInput"`
}

type PendingSessionAskUserQuestion struct {
	RequestID string                  `json:"requestId"`
	Questions []blocks.AskQuestionDTO `json:"questions"`
}

// PendingSessionWaitersResponseOf 把 wire 快照映射成 Wails 可以直接交给前端的形状：
// 键名是 lowerCamelCase，toolInput 永远是对象（缺失或非法输入归一成 {}），列表永远是 []。
func PendingSessionWaitersResponseOf(result wire.SessionPendingWaitersResult) *PendingSessionWaitersResponse {
	resp := &PendingSessionWaitersResponse{
		ToolPermissions:  make([]PendingSessionToolPermission, 0, len(result.ToolPermissions)),
		AskUserQuestions: make([]PendingSessionAskUserQuestion, 0, len(result.AskUserQuestions)),
	}
	for _, p := range result.ToolPermissions {
		resp.ToolPermissions = append(resp.ToolPermissions, PendingSessionToolPermission{
			RequestID: p.RequestID,
			ToolName:  p.ToolName,
			ToolInput: toolInputObject(p.Input),
		})
	}
	for _, q := range result.AskUserQuestions {
		questions := blocks.QuestionsFromRuntime(q.Questions)
		if questions == nil {
			questions = []blocks.AskQuestionDTO{}
		}
		resp.AskUserQuestions = append(resp.AskUserQuestions, PendingSessionAskUserQuestion{
			RequestID: q.RequestID,
			Questions: questions,
		})
	}
	return resp
}

func toolInputObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil || input == nil {
		return map[string]any{}
	}
	return input
}
