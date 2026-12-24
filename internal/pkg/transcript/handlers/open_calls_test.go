package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// 被截断的一轮里，没等到结果的外层调用各得一条「已中止」的结果；结果由别的卡说明的不碰。
func TestAbortedToolResults(t *testing.T) {
	acc := turn.New()
	call := func(id, name string) {
		require.NoError(t, ToolCallHandler{}.Apply(context.Background(), agentruntime.ToolCall{ID: id, Name: name}, acc, nil, nil))
	}
	call("open", "Bash")
	call("done", "Read")
	require.NoError(t, ToolResultHandler{}.Apply(context.Background(), agentruntime.ToolResult{ToolCallID: "done", Content: "ok"}, acc, nil, nil))
	call("background", "Bash")
	require.NoError(t, ToolResultHandler{}.Apply(context.Background(), agentruntime.ToolResult{ToolCallID: "background", Content: "running in background"}, acc, nil, nil))
	call("agent", "Agent")
	acc.AddBlock(&blocks.SubagentStateBlock{ParentToolCallID: "agent", Status: "running"}, "")
	require.NoError(t, ToolCallHandler{}.Apply(context.Background(), agentruntime.ToolCall{ID: "nested", Name: "Bash", ParentToolCallID: "agent"}, acc, nil, nil))
	call("send", "Bash")
	acc.AddBlock(&blocks.SubagentStateBlock{
		ParentToolCallID: "send", Status: "running", Origin: agentruntime.SubagentOriginAgrctl, Kind: agentruntime.SubagentKindAgrctlAsync,
	}, "")
	call("ask", "AskUserQuestion")
	acc.AddBlock(&blocks.UserAskBlock{RequestID: "r1", ToolCallID: "ask"}, "")
	call("plan", toolNameExitPlanMode)
	acc.AddBlock(&blocks.ToolPermissionBlock{RequestID: "r2", ToolCallID: "plan", ToolName: toolNameExitPlanMode}, "")
	call("permission", "Write")
	acc.AddBlock(&blocks.ToolPermissionBlock{RequestID: "r3", ToolCallID: "permission", ToolName: "Write"}, "")

	assert.Equal(t, []agentruntime.ToolResult{
		{ToolCallID: "open", Content: "Operation aborted", IsError: true},
		{ToolCallID: "permission", Content: "Operation aborted", IsError: true},
	}, AbortedToolResults(acc))
	assert.Empty(t, AbortedToolResults(turn.New()))
}
