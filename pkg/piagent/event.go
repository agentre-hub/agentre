package piagent

import "github.com/cago-frame/agents/provider"

type EventKind string

const (
	EventTextDelta     EventKind = "text_delta"
	EventThinkingDelta EventKind = "thinking_delta"
	EventPreToolUse    EventKind = "pre_tool_use"
	EventToolUseUpdate EventKind = "tool_use_update"
	EventPostToolUse   EventKind = "post_tool_use"
	EventUsage         EventKind = "usage"
	// EventCacheOnlyUsage 是一次只有缓存读写的调用:只用于记账,不是上下文占用快照。
	EventCacheOnlyUsage  EventKind = "cache_only_usage"
	EventContextWindow   EventKind = "context_window"
	EventCompactBoundary EventKind = "compact_boundary"
	EventRuntimeStatus   EventKind = "runtime_status"
	EventRetry           EventKind = "retry"
	// EventUserMessage Pi 把用户消息（首条 prompt 或 mid-turn steer 注入）回显
	// 成一条 user message。Text 是该消息文本；是经 Stream.Steer 排进去的那种时，
	// QueuedID 带着它的编号，runtime 据此 emit SteerConsumed。
	EventUserMessage EventKind = "user_message"
	EventError       EventKind = "error"
	EventDone        EventKind = "done"
)

type Event struct {
	Kind     EventKind
	Text     string
	QueuedID string
	Tool     ToolEvent
	Retry    *RetryEvent
	Usage    provider.Usage
	// CallID 与 CacheWrite1h 只在实时流的 EventUsage 上有值:这次调用的身份(重发同值),
	// 以及缓存写入里 1 小时档的部分。
	CallID        string
	CacheWrite1h  int
	Model         string
	ContextWindow int
	SessionID     string
	Err           error
}

type RetryEvent struct {
	Attempt      int
	MaxAttempts  int
	DelayMs      float64
	ErrorMessage string
}

type StreamDiagnostics struct {
	FinalErrorEventType  string
	FinalErrorStopReason string
	FinalErrorMessage    string
	FinalErrorFrame      string
	StderrTail           string
}

type ToolEvent struct {
	ID            string
	Name          string
	Input         []byte
	PartialResult []byte
	Content       string
	Details       []byte
	IsError       bool
}
