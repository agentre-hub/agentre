package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// Given 一条提问、一条工具审批、一条计划审批都没等到答复,When 各自作废,
// Then 卡片落成失效(不是「已拒绝」也不是「已回答」),按钮收起,会话不再算在等用户。
func TestResolvedHandlers_AnExpiredRequestIsNeitherAnsweredNorDenied(t *testing.T) {
	ctx, acc, emit := context.Background(), turn.New(), &fakeEmit{}
	transitions := &waitingTransitions{}
	tc := &turn.TurnContext{Session: struct{}{}, SessionTransitioner: transitions, Waits: turn.NewWaitTracker()}
	require.NoError(t, UserAskRequestHandler{}.Apply(ctx, agentruntime.UserAskRequest{RequestID: "ask"}, acc, nil, tc))
	require.NoError(t, ToolPermissionRequestHandler{}.Apply(ctx, agentruntime.ToolPermissionRequest{RequestID: "bash", ToolName: "Bash"}, acc, nil, tc))
	require.NoError(t, ToolPermissionRequestHandler{}.Apply(ctx, agentruntime.ToolPermissionRequest{RequestID: "plan", ToolName: "ExitPlanMode"}, acc, nil, tc))

	require.NoError(t, UserAskResolvedHandler{}.Apply(ctx, agentruntime.UserAskResolved{RequestID: "ask", Expired: true}, acc, emit, tc))
	require.NoError(t, ToolPermissionResolvedHandler{}.Apply(ctx, agentruntime.ToolPermissionResolved{RequestID: "bash", Expired: true}, acc, emit, tc))
	require.NoError(t, ToolPermissionResolvedHandler{}.Apply(ctx, agentruntime.ToolPermissionResolved{RequestID: "plan", Expired: true}, acc, emit, tc))

	got := acc.Snapshot()
	assert.Equal(t, &blocks.UserAskBlock{RequestID: "ask", Expired: true}, got[0])
	assert.Equal(t, &blocks.ToolPermissionBlock{RequestID: "bash", ToolName: "Bash", Resolved: true, Expired: true}, got[1])
	assert.Equal(t, 1, transitions.running)

	require.Len(t, emit.events, 3)
	bash := emit.events[1].payload.(map[string]any)["canonical"]
	assert.Equal(t, canonical.ToolPermission{RequestID: "bash", ToolName: "Bash", Resolved: true, Expired: true}, bash)
	plan := emit.events[2].payload.(map[string]any)["canonical"]
	assert.Equal(t, canonical.PlanApproveRequest{RequestID: "plan", Resolved: true, Expired: true}, plan)
}

// Given 一轮里有答过的、作废过的、还等着的请求,When 这一轮结束,
// Then 只有引擎已经不再等的那些作废;引擎还在等的(后台子代理的审批)照样能答。
func TestAbandonedRequests_LeavesOutWhatIsSettledOrStillAwaited(t *testing.T) {
	acc := turn.New()
	for _, b := range []*blocks.UserAskBlock{
		{RequestID: "ask-open"}, {RequestID: "ask-answered", Answered: true}, {RequestID: "ask-skipped", Skipped: true}, {RequestID: "ask-expired", Expired: true},
	} {
		acc.AddBlock(b, "user_ask:"+b.RequestID)
	}
	for _, b := range []*blocks.ToolPermissionBlock{
		{RequestID: "perm-open"}, {RequestID: "perm-done", Resolved: true}, {RequestID: "perm-background"},
	} {
		acc.AddBlock(b, "tool_permission:"+b.RequestID)
	}
	assert.Equal(t, []agentruntime.Event{
		agentruntime.UserAskResolved{RequestID: "ask-open", Expired: true},
		agentruntime.ToolPermissionResolved{RequestID: "perm-open", Expired: true},
	}, AbandonedRequests(acc, map[string]struct{}{"perm-background": {}}))
	assert.Len(t, AbandonedRequests(acc, nil), 3)
}
