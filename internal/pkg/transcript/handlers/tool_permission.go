package handlers

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

const toolNameExitPlanMode = "ExitPlanMode"

type ToolPermissionRequestHandler struct{}

func (ToolPermissionRequestHandler) Apply(ctx context.Context, ev agentruntime.Event, acc *turn.Accumulator, emit turn.Emitter, tc *turn.TurnContext) error {
	r := ev.(agentruntime.ToolPermissionRequest)
	var input map[string]any
	if len(r.Input) > 0 {
		_ = json.Unmarshal(r.Input, &input)
	}
	// claudecode v2.1.x:ExitPlanMode 的 input={},plan markdown 由先前的 Write 写到
	// ~/.claude/plans/<slug>.md,ToolCallHandler 寄到 tc。这里注入回 input["plan"],
	// 让 持久化 block + live canonical + 回放 (toolPermissionBlockToChatBlock 读
	// ToolInput["plan"]) 三条路径共用同一份 plan,不必各自兜底。
	if r.ToolName == toolNameExitPlanMode && tc != nil && tc.LastPlanWriteContent != "" {
		if input == nil {
			input = map[string]any{}
		}
		if existing, _ := input["plan"].(string); existing == "" {
			input["plan"] = tc.LastPlanWriteContent
		}
	}
	blk := &blocks.ToolPermissionBlock{
		RequestID:            r.RequestID,
		ToolCallID:           r.ToolCallID,
		ToolName:             r.ToolName,
		ToolInput:            input,
		LaunchPermissionMode: launchModeOf(tc),
	}
	acc.AddBlock(blk, "tool_permission:"+r.RequestID)

	if emit != nil {
		emit.Emit(ctx, streamOf(tc), map[string]any{
			"kind":           "tool_permission_request",
			"requestId":      r.RequestID,
			"toolCallId":     r.ToolCallID,
			"toolName":       r.ToolName,
			"toolInput":      input,
			"toolPermission": blk,
			"canonical":      ToolPermissionCanonical(*blk),
		})
	}
	tc.BeginWait(ctx, "tool_permission", r.RequestID)
	return nil
}

type ToolPermissionResolvedHandler struct{}

func (ToolPermissionResolvedHandler) Apply(ctx context.Context, ev agentruntime.Event, acc *turn.Accumulator, emit turn.Emitter, tc *turn.TurnContext) error {
	r := ev.(agentruntime.ToolPermissionResolved)
	// captured 暴露 Mutate 闭包内的 *block,emit 时一并下发 toolName/toolInput,
	// 否则 dispatcher_emitter 据空 toolName 把 ExitPlanMode 误切到 tool.permission
	// canonical,前端 PlanApproveCard 被覆盖成空白 ToolPermissionCard。
	var captured *blocks.ToolPermissionBlock
	hit := turn.Mutate[blocks.ToolPermissionBlock](acc, "tool_permission:"+r.RequestID, func(b *blocks.ToolPermissionBlock) {
		b.Resolved = true
		b.Allowed = r.Allowed
		b.AlwaysAllow = r.AlwaysAllow
		b.DenyReason = r.DenyReason
		b.Expired = r.Expired
		captured = b
	})
	if !hit {
		return nil
	}
	if emit != nil {
		emit.Emit(ctx, streamOf(tc), map[string]any{
			"kind":           "tool_permission_request",
			"requestId":      r.RequestID,
			"toolCallId":     captured.ToolCallID,
			"toolName":       captured.ToolName,
			"toolInput":      captured.ToolInput,
			"resolved":       true,
			"allowed":        r.Allowed,
			"alwaysAllow":    r.AlwaysAllow,
			"denyReason":     r.DenyReason,
			"toolPermission": captured,
			"canonical":      ToolPermissionCanonical(*captured),
		})
	}
	tc.ResolveWait(ctx, "tool_permission", r.RequestID)
	return nil
}

// ToolPermissionCanonical 是审批卡的唯一 canonical 装配:实时流(请求 / 决议)与回放
// (chat_svc 的历史投影)都从同一份持久化块算,两条路给出的卡不会各说各话。
// ExitPlanMode 走 PlanApproveRequest,未决时按块里记下的启动权限模式带上按钮组;
// 其它工具走 ToolPermission(无按钮组)。已决时不带按钮,前端切只读态。
func ToolPermissionCanonical(b blocks.ToolPermissionBlock) canonical.CanonicalTool {
	if b.ToolName == toolNameExitPlanMode {
		planText, _ := b.ToolInput["plan"].(string)
		req := canonical.PlanApproveRequest{
			RequestID: b.RequestID,
			PlanText:  planText,
			Resolved:  b.Resolved,
			Allowed:   b.Allowed,
			Expired:   b.Expired,
		}
		if !b.Resolved {
			req.Actions = BuildPlanApproveActions(b.LaunchPermissionMode)
		}
		return req
	}
	return canonical.ToolPermission{
		RequestID:   b.RequestID,
		ToolName:    b.ToolName,
		ToolInput:   b.ToolInput,
		Resolved:    b.Resolved,
		Allowed:     b.Allowed,
		AlwaysAllow: b.AlwaysAllow,
		Expired:     b.Expired,
	}
}

func launchModeOf(tc *turn.TurnContext) string {
	if tc == nil {
		return ""
	}
	return tc.LaunchPermissionMode
}
