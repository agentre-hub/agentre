package chat_svc_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// Given 一条会话挂着一条带合法输入的工具审批和一道提问 When 映射成前端响应 Then
// 逐项保留请求 ID、工具名、输入对象与提问字段，JSON 键名按前端约定为 lowerCamelCase。
func TestPendingSessionWaitersResponseOf_MapsToolPermissionsAndQuestions(t *testing.T) {
	got := chat_svc.PendingSessionWaitersResponseOf(wire.SessionPendingWaitersResult{
		ToolPermissions: []agentruntime.PendingToolPermission{{
			RequestID: "r1",
			ToolName:  "Bash",
			Input:     json.RawMessage(`{"command":"ls","timeout":5}`),
		}},
		AskUserQuestions: []agentruntime.PendingAskUserQuestion{{
			RequestID: "q1",
			Questions: []agentruntime.AskQuestion{{
				ID: "q-one", Question: "Which?", Header: "Choice",
				MultiSelect: true, IsOther: true, IsSecret: true, DisallowOther: true,
				Options: []agentruntime.AskOption{{Label: "A", Description: "first", Preview: "a.ts"}},
			}, {
				Question: "No options?",
			}},
		}},
	})
	require.NotNil(t, got)
	if assert.Len(t, got.ToolPermissions, 1) {
		assert.Equal(t, "r1", got.ToolPermissions[0].RequestID)
		assert.Equal(t, "Bash", got.ToolPermissions[0].ToolName)
		assert.Equal(t, map[string]any{"command": "ls", "timeout": float64(5)}, got.ToolPermissions[0].ToolInput)
	}
	if assert.Len(t, got.AskUserQuestions, 1) {
		assert.Equal(t, "q1", got.AskUserQuestions[0].RequestID)
		require.Len(t, got.AskUserQuestions[0].Questions, 2)
		assert.Equal(t, blocks.AskQuestionDTO{
			ID: "q-one", Question: "Which?", Header: "Choice",
			MultiSelect: true, IsOther: true, IsSecret: true, DisallowOther: true,
			Options: []blocks.AskOptionDTO{{Label: "A", Description: "first", Preview: "a.ts"}},
		}, got.AskUserQuestions[0].Questions[0])
		assert.NotNil(t, got.AskUserQuestions[0].Questions[1].Options)
		assert.Empty(t, got.AskUserQuestions[0].Questions[1].Options)
	}

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	perm := requireMap(t, payload["toolPermissions"].([]any)[0])
	assert.Equal(t, "r1", perm["requestId"])
	assert.Equal(t, "Bash", perm["toolName"])
	assert.Equal(t, map[string]any{"command": "ls", "timeout": float64(5)}, perm["toolInput"])
	ask := requireMap(t, payload["askUserQuestions"].([]any)[0])
	assert.Equal(t, "q1", ask["requestId"])
	question := requireMap(t, ask["questions"].([]any)[0])
	assert.Equal(t, "q-one", question["id"])
	assert.Equal(t, "Which?", question["question"])
	assert.Equal(t, "Choice", question["header"])
	assert.Equal(t, true, question["multiSelect"])
	assert.Equal(t, true, question["isOther"])
	assert.Equal(t, true, question["isSecret"])
	assert.Equal(t, true, question["disallowOther"])
	require.Len(t, question["options"].([]any), 1)
}

func requireMap(t *testing.T, value any) map[string]any {
	t.Helper()
	m, ok := value.(map[string]any)
	require.True(t, ok, "expected JSON object, got %T", value)
	return m
}

// Given 工具审批的输入缺失、为 null、不是对象或不是合法 JSON When 映射 Then toolInput
// 是空对象（JSON 里也是 {}），前端永远不会收到 null 或标量。
func TestPendingSessionWaitersResponseOf_NonObjectToolInputBecomesEmptyObject(t *testing.T) {
	inputs := map[string]json.RawMessage{
		"nil":         nil,
		"empty":       json.RawMessage(``),
		"null":        json.RawMessage(`null`),
		"array":       json.RawMessage(`[1,2]`),
		"string":      json.RawMessage(`"text"`),
		"number":      json.RawMessage(`3`),
		"malformed":   json.RawMessage(`{"command":`),
		"blankObject": json.RawMessage(`{ }`),
	}
	for name, raw := range inputs {
		t.Run(name, func(t *testing.T) {
			got := chat_svc.PendingSessionWaitersResponseOf(wire.SessionPendingWaitersResult{
				ToolPermissions: []agentruntime.PendingToolPermission{{
					RequestID: "r1", ToolName: "Bash", Input: raw,
				}},
			})
			require.Len(t, got.ToolPermissions, 1)
			assert.NotNil(t, got.ToolPermissions[0].ToolInput)
			assert.Empty(t, got.ToolPermissions[0].ToolInput)

			encoded, err := json.Marshal(got.ToolPermissions[0])
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, json.Unmarshal(encoded, &payload))
			assert.Equal(t, map[string]any{}, payload["toolInput"])
		})
	}
}

// Given 会话没有待处理项 When 映射 Then 两个列表都是 [] 而不是 null，提问列表里的空
// 问题数组也归一成 []。
func TestPendingSessionWaitersResponseOf_EmptyListsSerializeAsArrays(t *testing.T) {
	got := chat_svc.PendingSessionWaitersResponseOf(wire.SessionPendingWaitersResult{})
	require.NotNil(t, got)
	assert.NotNil(t, got.ToolPermissions)
	assert.NotNil(t, got.AskUserQuestions)
	assert.Empty(t, got.ToolPermissions)
	assert.Empty(t, got.AskUserQuestions)

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"toolPermissions":[],"askUserQuestions":[]}`, string(raw))

	withEmptyQuestions := chat_svc.PendingSessionWaitersResponseOf(wire.SessionPendingWaitersResult{
		AskUserQuestions: []agentruntime.PendingAskUserQuestion{{RequestID: "q1"}},
	})
	require.Len(t, withEmptyQuestions.AskUserQuestions, 1)
	assert.NotNil(t, withEmptyQuestions.AskUserQuestions[0].Questions)
	assert.Empty(t, withEmptyQuestions.AskUserQuestions[0].Questions)
}
