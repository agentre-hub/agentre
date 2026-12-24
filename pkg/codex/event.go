package codex

import (
	"encoding/json"

	"github.com/cago-frame/agents/provider"
)

type EventKind string

const (
	EventTextDelta           EventKind = "text_delta"
	EventThinkingDelta       EventKind = "thinking_delta"
	EventUserMessage         EventKind = "user_message"
	EventPreToolUse          EventKind = "pre_tool_use"
	EventPostToolUse         EventKind = "post_tool_use"
	EventApprovalRequest     EventKind = "approval_request"
	EventRequestUserInput    EventKind = "request_user_input"
	EventRequestResolved     EventKind = "request_resolved"
	EventPlanUpdated         EventKind = "plan_updated"
	EventUsage               EventKind = "usage"
	EventModelCall           EventKind = "model_call"
	EventCompactBoundary     EventKind = "compact_boundary"
	EventRetry               EventKind = "retry"
	EventDone                EventKind = "done"
	EventError               EventKind = "error"
	EventPromptSuggestion    EventKind = "prompt_suggestion"
	EventSessionTitleChanged EventKind = "session_title_changed"
	// 子代理(见 AgentEvent)。它的步骤仍是 EventPreToolUse / EventPostToolUse,带上 Agent。
	EventAgentStarted  EventKind = "agent_started"
	EventAgentProgress EventKind = "agent_progress"
	EventAgentFinished EventKind = "agent_finished"
)

type ToolSource string

const (
	ToolSourceUnknown ToolSource = ""
	ToolSourceMCP     ToolSource = "mcp"
	ToolSourceBuiltin ToolSource = "builtin"
)

type ToolEvent struct {
	ID       string
	Name     string
	Input    json.RawMessage
	Response json.RawMessage
	Err      error
	Source   ToolSource
}

type ApprovalRequestEvent struct {
	RequestID string
	ThreadID  string
	TurnID    string
	ItemID    string
	ToolName  string
	Input     json.RawMessage
}

type RetryEvent struct {
	Message           string
	AdditionalDetails string
	Attempt           int
	MaxAttempts       int
}

type CompactEvent struct {
	PreTokens int
	Trigger   string
}

type RequestUserInputOption struct {
	Label       string
	Description string
}

type RequestUserInputQuestion struct {
	ID       string
	Header   string
	Question string
	IsOther  bool
	IsSecret bool
	Options  []RequestUserInputOption
}

type RequestUserInputEvent struct {
	RequestID string
	ThreadID  string
	TurnID    string
	ItemID    string
	Questions []RequestUserInputQuestion
}

type RequestKind string

const (
	RequestKindUserInput RequestKind = "user_input"
	RequestKindApproval  RequestKind = "approval"
)

// RequestResolvedEvent means app-server reports that a prior server request is
// no longer pending (for example, it timed out or another client resolved it).
// It deliberately carries no fabricated answer or approval decision.
type RequestResolvedEvent struct {
	RequestID string
	Kind      RequestKind
}

type PlanStep struct {
	Step   string
	Status string
}

type Event struct {
	Kind      EventKind
	SessionID string
	Text      string
	// ClientID is set on EventUserMessage only: the id the message was steered with
	// (see Stream.Steer). Empty for the prompt that opened the turn.
	ClientID string
	Tool     *ToolEvent
	// Agent 非空表示这条事件属于一个子代理,不是主线的。
	Agent            *AgentEvent
	Approval         *ApprovalRequestEvent
	RequestUserInput *RequestUserInputEvent
	RequestResolved  *RequestResolvedEvent
	Plan             []PlanStep
	PlanText         string
	Retry            *RetryEvent
	Compact          *CompactEvent
	Usage            provider.Usage
	// Call 是这一帧该记账的一笔:EventUsage 上是主线(重发的帧为 nil),EventModelCall 上是
	// 子线程。
	Call *ModelCall
	// ContextWindow 是 runtime 上报的模型上下文窗口大小（tokens）。
	// 仅在 EventUsage / EventDone 上有值；0 表示 codex app-server 在本轮没报，
	// 调用方按 cago catalog / 用户配置 fallback。
	ContextWindow int
	Err           error
	Raw           json.RawMessage
}
