package agentruntime

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Event wire 编解码。Event 是 sealed interface，无法靠 stdlib 默认反序列化跨线传递；
// 每个具体 Event 类型自己实现 MarshalJSON 把 `{"kind":"<kind>", ...fields}` 拍平到
// 顶层（reusing EventKind 常量当 discriminator），客户端 / daemon 共用 UnmarshalEvent
// 反向拆出来。
//
// 设计要点：
//   - 字段名一律 lowerCamelCase，与 canonical / frontend wire 风格对齐。
//   - 接口字段（ToolCall.Canonical = canonical.CanonicalTool）走 canonical.MarshalTool /
//     UnmarshalTool 这对外置工厂；不在 canonical 具体类型上挂 MarshalJSON，避免和
//     chat_svc/view/chat_block.go 的 CanonicalBlock 包装路径互相打架。
//   - provider.Usage 是外部包且无 JSON tag，用 usageWire 内部 mirror 保证 wire 字段稳定。
//   - ErrorEvent.Err 只走 .Error() 字符串：grep 过整个 repo 无任何 errors.Is 检查
//     ErrorEvent.Err；sentinel 走 RunResult.StopErr 通道（RunResultDoneFrame 里
//     有专门的错误码字段）。

// usageWire 是 provider.Usage 的 wire 镜像。外部 Usage 无 json tag，
// 直接 json.Marshal 会输出 PascalCase 字段；这里固定 lowerCamelCase 让 wire 稳定。
type usageWire struct {
	PromptTokens        int `json:"promptTokens"`
	CompletionTokens    int `json:"completionTokens"`
	ReasoningTokens     int `json:"reasoningTokens"`
	CachedTokens        int `json:"cachedTokens"`
	CacheCreationTokens int `json:"cacheCreationTokens"`
	TotalTokens         int `json:"totalTokens"`
}

func toUsageWire(u *provider.Usage) *usageWire {
	if u == nil {
		return nil
	}
	return &usageWire{
		PromptTokens:        u.PromptTokens,
		CompletionTokens:    u.CompletionTokens,
		ReasoningTokens:     u.ReasoningTokens,
		CachedTokens:        u.CachedTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		TotalTokens:         u.TotalTokens,
	}
}

func (w *usageWire) toUsage() *provider.Usage {
	if w == nil {
		return nil
	}
	return &provider.Usage{
		PromptTokens:        w.PromptTokens,
		CompletionTokens:    w.CompletionTokens,
		ReasoningTokens:     w.ReasoningTokens,
		CachedTokens:        w.CachedTokens,
		CacheCreationTokens: w.CacheCreationTokens,
		TotalTokens:         w.TotalTokens,
	}
}

// ── MarshalJSON ─────────────────────────────────────────────────────────────

func (e TextDelta) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind EventKind `json:"kind"`
		Text string    `json:"text"`
	}{EventTextDelta, e.Text})
}

func (e ThinkingDelta) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind EventKind `json:"kind"`
		Text string    `json:"text"`
	}{EventThinkingDelta, e.Text})
}

func (e OutputActivity) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind EventKind `json:"kind"`
	}{EventOutputActivity})
}

func (e ToolCall) MarshalJSON() ([]byte, error) {
	canonicalBytes, err := canonical.MarshalTool(e.Canonical)
	if err != nil {
		return nil, fmt.Errorf("agentruntime: ToolCall marshal canonical: %w", err)
	}
	out := struct {
		Kind             EventKind       `json:"kind"`
		ID               string          `json:"id,omitempty"`
		Name             string          `json:"name,omitempty"`
		Input            json.RawMessage `json:"input,omitempty"`
		Canonical        json.RawMessage `json:"canonical,omitempty"`
		ParentToolCallID string          `json:"parentToolCallId,omitempty"`
		SubagentRunID    string          `json:"subagentRunId,omitempty"`
		Cwd              string          `json:"cwd,omitempty"`
	}{
		Kind:             EventToolUseStart,
		ID:               e.ID,
		Name:             e.Name,
		Input:            e.Input,
		ParentToolCallID: e.ParentToolCallID,
		SubagentRunID:    e.SubagentRunID,
		Cwd:              e.Cwd,
	}
	if string(canonicalBytes) != "null" {
		out.Canonical = canonicalBytes
	}
	return json.Marshal(out)
}

func (e ToolResult) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind             EventKind       `json:"kind"`
		ToolCallID       string          `json:"toolCallId,omitempty"`
		Content          string          `json:"content,omitempty"`
		IsError          bool            `json:"isError,omitempty"`
		ParentToolCallID string          `json:"parentToolCallId,omitempty"`
		SubagentRunID    string          `json:"subagentRunId,omitempty"`
		Meta             json.RawMessage `json:"meta,omitempty"`
		Cwd              string          `json:"cwd,omitempty"`
	}{EventToolResult, e.ToolCallID, e.Content, e.IsError, e.ParentToolCallID, e.SubagentRunID, e.Meta, e.Cwd})
}

// steerImageWire 是一条送达消息里的一张图。字段名与 ImageBlockEvent 的 JSON 相同。
type steerImageWire struct {
	MediaType string `json:"mediaType,omitempty"`
	Inline    []byte `json:"inline,omitempty"`
	URL       string `json:"url,omitempty"`
}

// consumedSteerFields 借走 ConsumedSteer 的字段与 tag,不借它的 MarshalJSON。
type consumedSteerFields ConsumedSteer

type consumedSteerWire struct {
	consumedSteerFields
	Images []steerImageWire `json:"images,omitempty"`
}

func (s ConsumedSteer) MarshalJSON() ([]byte, error) {
	w := consumedSteerWire{consumedSteerFields: consumedSteerFields(s)}
	for _, img := range s.Images() {
		w.Images = append(w.Images, steerImageWire{MediaType: img.MediaType, Inline: img.Source.Inline, URL: img.Source.URL})
	}
	return json.Marshal(w)
}

func (s *ConsumedSteer) UnmarshalJSON(data []byte) error {
	var w consumedSteerWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	images := make([]blocks.ImageBlock, 0, len(w.Images))
	for _, img := range w.Images {
		images = append(images, blocks.ImageBlock{MediaType: img.MediaType, Source: blocks.BlobSource{Inline: img.Inline, URL: img.URL}})
	}
	*s = ConsumedSteer(w.consumedSteerFields)
	s.Blocks = SteerBlocks(s.Text, images)
	return nil
}

// Images 交回这条消息里的图片,按原顺序。一条消息就是文字加图片,过线时因此拆成
// Text 与 Images 两格,SteerBlocks 把它们合回去。
func (s ConsumedSteer) Images() []blocks.ImageBlock {
	var out []blocks.ImageBlock
	for _, b := range s.Blocks {
		switch v := b.(type) {
		case blocks.ImageBlock:
			out = append(out, v)
		case *blocks.ImageBlock:
			if v != nil {
				out = append(out, *v)
			}
		}
	}
	return out
}

// SteerBlocks 把一条消息的文字与图片合成 SteerRequest.Blocks / ConsumedSteer.Blocks 的形状:
// 没有图片时留空(Text 就是全部内容)。
func SteerBlocks(text string, images []blocks.ImageBlock) []blocks.ContentBlock {
	if len(images) == 0 {
		return nil
	}
	out := make([]blocks.ContentBlock, 0, 1+len(images))
	if text != "" {
		out = append(out, blocks.TextBlock{Text: text})
	}
	for _, img := range images {
		out = append(out, img)
	}
	return out
}

func (e SteerConsumed) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind   EventKind       `json:"kind"`
		Steers []ConsumedSteer `json:"steers,omitempty"`
	}{EventSteerConsumed, e.Steers})
}

func (e UserAskRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind             EventKind     `json:"kind"`
		RequestID        string        `json:"requestId,omitempty"`
		ToolCallID       string        `json:"toolCallId,omitempty"`
		ParentToolCallID string        `json:"parentToolCallId,omitempty"`
		Questions        []AskQuestion `json:"questions,omitempty"`
	}{EventAskUserQuestion, e.RequestID, e.ToolCallID, e.ParentToolCallID, e.Questions})
}

func (e UserAskResolved) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind             EventKind   `json:"kind"`
		RequestID        string      `json:"requestId,omitempty"`
		ParentToolCallID string      `json:"parentToolCallId,omitempty"`
		Answers          []AskAnswer `json:"answers,omitempty"`
		Skipped          bool        `json:"skipped,omitempty"`
		Expired          bool        `json:"expired,omitempty"`
	}{EventAskUserQuestionAnswered, e.RequestID, e.ParentToolCallID, e.Answers, e.Skipped, e.Expired})
}

func (e ToolPermissionRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind       `json:"kind"`
		RequestID  string          `json:"requestId,omitempty"`
		ToolCallID string          `json:"toolCallId,omitempty"`
		ToolName   string          `json:"toolName,omitempty"`
		Input      json.RawMessage `json:"input,omitempty"`
	}{EventToolPermissionRequest, e.RequestID, e.ToolCallID, e.ToolName, e.Input})
}

func (e ToolPermissionResolved) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind        EventKind `json:"kind"`
		RequestID   string    `json:"requestId,omitempty"`
		Allowed     bool      `json:"allowed,omitempty"`
		AlwaysAllow bool      `json:"alwaysAllow,omitempty"`
		DenyReason  string    `json:"denyReason,omitempty"`
		Expired     bool      `json:"expired,omitempty"`
	}{EventToolPermissionResolved, e.RequestID, e.Allowed, e.AlwaysAllow, e.DenyReason, e.Expired})
}

func (e ToolApprovalRequested) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind         EventKind       `json:"kind"`
		ToolKey      string          `json:"toolKey,omitempty"`
		RequestID    string          `json:"requestId,omitempty"`
		ToolName     string          `json:"toolName,omitempty"`
		ToolInput    json.RawMessage `json:"toolInput,omitempty"`
		PluginSyncID string          `json:"pluginSyncId,omitempty"`
		PluginName   string          `json:"pluginName,omitempty"`
		PluginIcon   string          `json:"pluginIcon,omitempty"`
		Offers       []string        `json:"offers,omitempty"`
	}{EventToolApprovalRequested, e.ToolKey, e.RequestID, e.ToolName, e.ToolInput, e.PluginSyncID, e.PluginName, e.PluginIcon, e.Offers})
}

func (e ToolApprovalResolved) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind `json:"kind"`
		RequestID  string    `json:"requestId,omitempty"`
		Status     string    `json:"status,omitempty"`
		Result     string    `json:"result,omitempty"`
		Decision   string    `json:"decision,omitempty"`
		AnsweredBy string    `json:"answeredBy,omitempty"`
	}{EventToolApprovalResolved, e.RequestID, e.Status, e.Result, e.Decision, e.AnsweredBy})
}

func (e PluginPage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind         EventKind       `json:"kind"`
		PluginSyncID string          `json:"pluginSyncId,omitempty"`
		PluginName   string          `json:"pluginName,omitempty"`
		PluginIcon   string          `json:"pluginIcon,omitempty"`
		Tool         string          `json:"tool,omitempty"`
		CallID       string          `json:"callId,omitempty"`
		HTML         string          `json:"html,omitempty"`
		ResultJSON   json.RawMessage `json:"resultJson,omitempty"`
		Domains      []string        `json:"domains,omitempty"`
	}{EventPluginPage, e.PluginSyncID, e.PluginName, e.PluginIcon, e.Tool, e.CallID, e.HTML, e.ResultJSON, e.Domains})
}

func (e PluginNotice) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind         EventKind `json:"kind"`
		PluginSyncID string    `json:"pluginSyncId,omitempty"`
		PluginName   string    `json:"pluginName,omitempty"`
		State        string    `json:"state,omitempty"`
		Reason       string    `json:"reason,omitempty"`
	}{EventPluginNotice, e.PluginSyncID, e.PluginName, e.State, e.Reason})
}

// execApprovalRequestedWire is the one JSON shape of ExecApprovalRequested, shared
// by MarshalJSON and UnmarshalEvent. The approval kind travels as approvalKind
// because the top-level "kind" is the event discriminator.
type execApprovalRequestedWire struct {
	Kind              EventKind `json:"kind"`
	ID                string    `json:"id,omitempty"`
	ApprovalKind      string    `json:"approvalKind,omitempty"`
	CommandText       string    `json:"commandText,omitempty"`
	CommandPreview    string    `json:"commandPreview,omitempty"`
	Description       string    `json:"description,omitempty"`
	ToolName          string    `json:"toolName,omitempty"`
	PluginName        string    `json:"pluginName,omitempty"`
	Warnings          []string  `json:"warnings,omitempty"`
	ActionCategory    string    `json:"actionCategory,omitempty"`
	MessageTargets    []string  `json:"messageTargets,omitempty"`
	RecipientCount    int       `json:"recipientCount,omitempty"`
	PaymentAmount     string    `json:"paymentAmount,omitempty"`
	PaymentPayee      string    `json:"paymentPayee,omitempty"`
	PublishTarget     string    `json:"publishTarget,omitempty"`
	PublishVisibility string    `json:"publishVisibility,omitempty"`
	AutomationName    string    `json:"automationName,omitempty"`
	AllowedDecisions  []string  `json:"allowedDecisions,omitempty"`
	Host              string    `json:"host,omitempty"`
	NodeID            string    `json:"nodeId,omitempty"`
	AgentID           string    `json:"agentId,omitempty"`
	SessionKey        string    `json:"sessionKey,omitempty"`
	CreatedAtMs       int64     `json:"createdAtMs,omitempty"`
	ExpiresAtMs       int64     `json:"expiresAtMs,omitempty"`
}

func (e ExecApprovalRequested) MarshalJSON() ([]byte, error) {
	return json.Marshal(execApprovalRequestedWire{
		Kind: EventExecApprovalRequested, ID: e.ID, ApprovalKind: e.ApprovalKind,
		CommandText: e.CommandText, CommandPreview: e.CommandPreview,
		Description: e.Description, ToolName: e.ToolName, PluginName: e.PluginName,
		Warnings: e.Warnings, ActionCategory: e.ActionCategory,
		MessageTargets: e.MessageTargets, RecipientCount: e.RecipientCount,
		PaymentAmount: e.PaymentAmount, PaymentPayee: e.PaymentPayee,
		PublishTarget: e.PublishTarget, PublishVisibility: e.PublishVisibility,
		AutomationName: e.AutomationName, AllowedDecisions: e.AllowedDecisions,
		Host: e.Host, NodeID: e.NodeID, AgentID: e.AgentID, SessionKey: e.SessionKey,
		CreatedAtMs: e.CreatedAtMs, ExpiresAtMs: e.ExpiresAtMs,
	})
}

func (e ExecApprovalResolved) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind         EventKind `json:"kind"`
		ID           string    `json:"id,omitempty"`
		Status       string    `json:"status,omitempty"`
		Decision     string    `json:"decision,omitempty"`
		ResolvedBy   string    `json:"resolvedBy,omitempty"`
		ResolvedAtMs int64     `json:"resolvedAtMs,omitempty"`
	}{EventExecApprovalResolved, e.ID, e.Status, e.Decision, e.ResolvedBy, e.ResolvedAtMs})
}

func (e PermissionModeChanged) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind EventKind `json:"kind"`
		Mode string    `json:"mode,omitempty"`
	}{EventPermissionModeChanged, e.Mode})
}

func (e SubagentStarted) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind    `json:"kind"`
		ToolCallID string       `json:"toolCallId,omitempty"`
		Info       SubagentInfo `json:"info"`
	}{EventSubagentStarted, e.ToolCallID, e.Info})
}

func (e SubagentProgress) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind    `json:"kind"`
		ToolCallID string       `json:"toolCallId,omitempty"`
		Info       SubagentInfo `json:"info"`
	}{EventSubagentProgress, e.ToolCallID, e.Info})
}

func (e SubagentDone) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind    `json:"kind"`
		ToolCallID string       `json:"toolCallId,omitempty"`
		Info       SubagentInfo `json:"info"`
	}{EventSubagentDone, e.ToolCallID, e.Info})
}

func (e SubagentModel) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind `json:"kind"`
		ToolCallID string    `json:"toolCallId,omitempty"`
		Model      string    `json:"model,omitempty"`
	}{EventSubagentModel, e.ToolCallID, e.Model})
}

func (e Retry) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind    EventKind `json:"kind"`
		Message string    `json:"message,omitempty"`
		Details string    `json:"details,omitempty"`
		Attempt int       `json:"attempt,omitempty"`
		Max     int       `json:"max,omitempty"`
	}{EventRetry, e.Message, e.Details, e.Attempt, e.Max})
}

func (e UsageUpdate) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind             EventKind  `json:"kind"`
		Usage            *usageWire `json:"usage,omitempty"`
		TotalInputTokens int        `json:"totalInputTokens,omitempty"`
		ContextWindow    int        `json:"contextWindow,omitempty"`
	}{EventUsage, toUsageWire(e.Usage), e.TotalInputTokens, e.ContextWindow})
}

func (e ContextWindowUpdated) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind   EventKind `json:"kind"`
		Tokens int       `json:"tokens"`
		Model  string    `json:"model,omitempty"`
	}{EventContextWindowUpdated, e.Tokens, e.Model})
}

func (e CompactBoundary) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind       EventKind `json:"kind"`
		PreTokens  int       `json:"preTokens,omitempty"`
		PostTokens int       `json:"postTokens,omitempty"`
		Trigger    string    `json:"trigger,omitempty"`
		DurationMs int       `json:"durationMs,omitempty"`
	}{EventCompactBoundary, e.PreTokens, e.PostTokens, e.Trigger, e.DurationMs})
}

func (e RuntimeStatus) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind   EventKind `json:"kind"`
		Status string    `json:"status,omitempty"`
	}{EventRuntimeStatus, e.Status})
}

func (e PlanUpdated) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind EventKind            `json:"kind"`
		Plan canonical.PlanUpdate `json:"plan"`
	}{EventPlanUpdated, e.Plan})
}

func (e UnrecognizedBlock) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind      EventKind       `json:"kind"`
		BlockType string          `json:"blockType,omitempty"`
		Data      json.RawMessage `json:"data,omitempty"`
	}{EventUnrecognizedBlock, e.BlockType, e.Data})
}

func (e ImageBlockEvent) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind      EventKind `json:"kind"`
		MediaType string    `json:"mediaType,omitempty"`
		Inline    []byte    `json:"inline,omitempty"`
		URL       string    `json:"url,omitempty"`

		StartsMessage    bool      `json:"startsMessage,omitempty"`
		SourceDevice     string    `json:"sourceDevice,omitempty"`
		SourceDeviceName string    `json:"sourceDeviceName,omitempty"`
		Note             SteerNote `json:"note,omitempty"`
	}{EventImage, e.MediaType, e.Inline, e.URL, e.StartsMessage, string(e.SourceDevice), e.SourceDeviceName, e.Note})
}

func (e Done) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind         EventKind `json:"kind"`
		Model        string    `json:"model,omitempty"`
		DurationMs   int       `json:"durationMs,omitempty"`
		FirstTokenMs int       `json:"firstTokenMs,omitempty"`
		TokensPerSec float64   `json:"tokensPerSec,omitempty"`
	}{EventDone, e.Model, e.DurationMs, e.FirstTokenMs, e.TokensPerSec})
}

func (e ErrorEvent) MarshalJSON() ([]byte, error) {
	msg := ""
	if e.Err != nil {
		msg = e.Err.Error()
	}
	return json.Marshal(struct {
		Kind    EventKind `json:"kind"`
		Message string    `json:"message,omitempty"`
	}{EventError, msg})
}

func (e UserMessageEvent) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind             EventKind      `json:"kind"`
		Text             string         `json:"text,omitempty"`
		SourceDevice     string         `json:"sourceDevice,omitempty"`
		SourceDeviceName string         `json:"sourceDeviceName,omitempty"`
		Origin           *TurnOrigin    `json:"origin,omitempty"`
		SurfaceReplies   []SurfaceReply `json:"surfaceReplies,omitempty"`
		Note             SteerNote      `json:"note,omitempty"`
	}{EventUserMessage, e.Text, string(e.SourceDevice), e.SourceDeviceName, e.Origin, e.SurfaceReplies, e.Note})
}

func (e UnsupportedRequestNotice) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind    EventKind                 `json:"kind"`
		Purpose UnsupportedRequestPurpose `json:"purpose,omitempty"`
	}{EventUnsupportedRequestNotice, e.Purpose})
}

func (e ModelFallback) MarshalJSON() ([]byte, error) {
	return json.Marshal(e.StoredNotice())
}

// EventContextWindowUpdated 给 ContextWindowUpdated 事件做 wire discriminator。
// 老 RuntimeEvent 时 ContextWindow 走 RunResult,因此 runner.go 的 EventKind 列表里
// 没这个常量,这里补上。
const EventContextWindowUpdated EventKind = "context_window_updated"

// EventUsageRecorded 是执行端转来的一笔用量。它不影响任何显示,界面词表认得它只为忽略它。
const EventUsageRecorded EventKind = "usage_recorded"

// usageRecordedWire 是 UsageRecorded 的 JSON 形状,MarshalJSON 与 UnmarshalEvent 共用。
type usageRecordedWire struct {
	Kind               EventKind        `json:"kind"`
	DedupeID           string           `json:"dedupeId,omitempty"`
	RecordedAtMs       int64            `json:"recordedAtMs,omitempty"`
	Model              string           `json:"model,omitempty"`
	Subagent           bool             `json:"subagent,omitempty"`
	InputTokens        int64            `json:"inputTokens,omitempty"`
	OutputTokens       int64            `json:"outputTokens,omitempty"`
	CacheReadTokens    int64            `json:"cacheReadTokens,omitempty"`
	CacheWrite5mTokens int64            `json:"cacheWrite5mTokens,omitempty"`
	CacheWrite1hTokens int64            `json:"cacheWrite1hTokens,omitempty"`
	AgentSyncID        string           `json:"agentSyncId,omitempty"`
	ProjectSyncID      string           `json:"projectSyncId,omitempty"`
	BackendType        string           `json:"backendType,omitempty"`
	ProviderKey        string           `json:"providerKey,omitempty"`
	ReportedBy         devicefp.Carrier `json:"reportedBy,omitempty"`
}

func (e UsageRecorded) MarshalJSON() ([]byte, error) {
	t := e.Entry.Tokens
	return json.Marshal(usageRecordedWire{
		Kind: EventUsageRecorded, DedupeID: e.Entry.DedupeID, RecordedAtMs: e.RecordedAtMs,
		Model: e.Entry.Model, Subagent: e.Entry.Subagent,
		InputTokens: t.Input, OutputTokens: t.Output, CacheReadTokens: t.CacheRead,
		CacheWrite5mTokens: t.CacheWrite5m, CacheWrite1hTokens: t.CacheWrite1h,
		AgentSyncID: e.AgentSyncID, ProjectSyncID: e.ProjectSyncID,
		BackendType: e.BackendType, ProviderKey: e.ProviderKey, ReportedBy: e.ReportedBy,
	})
}

// ── UnmarshalEvent ──────────────────────────────────────────────────────────

// UnmarshalEvent 反向解出具体 Event 类型。data 是 `{"kind":"<kind>", ...}` 的整段 JSON。
//
// 任何 kind 必须在下面的 switch 里有对应分支;新增 sealed Event 类型时编译器虽然不
// 会提醒(没有 exhaustiveness 检查),event_wire_test.go::TestUnmarshalEvent_AllKindsCovered
// 会兜底失败。
func UnmarshalEvent(data []byte) (Event, error) {
	if len(data) == 0 {
		return nil, errors.New("agentruntime: UnmarshalEvent: empty data")
	}
	var head struct {
		Kind EventKind `json:"kind"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("agentruntime: UnmarshalEvent: read kind: %w", err)
	}
	if head.Kind == "" {
		return nil, errors.New("agentruntime: UnmarshalEvent: missing kind")
	}
	switch head.Kind {
	case EventOutputActivity:
		return OutputActivity{}, nil
	case EventTextDelta:
		var w struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return TextDelta{Text: w.Text}, nil
	case EventThinkingDelta:
		var w struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ThinkingDelta{Text: w.Text}, nil
	case EventToolUseStart:
		var w struct {
			ID               string          `json:"id"`
			Name             string          `json:"name"`
			Input            json.RawMessage `json:"input"`
			Canonical        json.RawMessage `json:"canonical"`
			ParentToolCallID string          `json:"parentToolCallId"`
			SubagentRunID    string          `json:"subagentRunId"`
			Cwd              string          `json:"cwd"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		var c canonical.CanonicalTool
		if len(w.Canonical) > 0 && string(w.Canonical) != "null" {
			parsed, err := canonical.UnmarshalTool(w.Canonical)
			if err != nil {
				return nil, fmt.Errorf("agentruntime: ToolCall unmarshal canonical: %w", err)
			}
			c = parsed
		}
		return ToolCall{
			ID:               w.ID,
			Name:             w.Name,
			Input:            w.Input,
			Canonical:        c,
			ParentToolCallID: w.ParentToolCallID,
			SubagentRunID:    w.SubagentRunID,
			Cwd:              w.Cwd,
		}, nil
	case EventToolResult:
		var w struct {
			ToolCallID       string          `json:"toolCallId"`
			Content          string          `json:"content"`
			IsError          bool            `json:"isError"`
			ParentToolCallID string          `json:"parentToolCallId"`
			SubagentRunID    string          `json:"subagentRunId"`
			Meta             json.RawMessage `json:"meta"`
			Cwd              string          `json:"cwd"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ToolResult{
			ToolCallID:       w.ToolCallID,
			Content:          w.Content,
			IsError:          w.IsError,
			ParentToolCallID: w.ParentToolCallID,
			SubagentRunID:    w.SubagentRunID,
			Meta:             w.Meta,
			Cwd:              w.Cwd,
		}, nil
	case EventSteerConsumed:
		var w struct {
			Steers []ConsumedSteer `json:"steers"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return SteerConsumed{Steers: w.Steers}, nil
	case EventAskUserQuestion:
		var w struct {
			RequestID        string        `json:"requestId"`
			ToolCallID       string        `json:"toolCallId"`
			ParentToolCallID string        `json:"parentToolCallId"`
			Questions        []AskQuestion `json:"questions"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UserAskRequest{
			RequestID:        w.RequestID,
			ToolCallID:       w.ToolCallID,
			ParentToolCallID: w.ParentToolCallID,
			Questions:        w.Questions,
		}, nil
	case EventAskUserQuestionAnswered:
		var w struct {
			RequestID        string      `json:"requestId"`
			ParentToolCallID string      `json:"parentToolCallId"`
			Answers          []AskAnswer `json:"answers"`
			Skipped          bool        `json:"skipped"`
			Expired          bool        `json:"expired"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UserAskResolved{
			RequestID:        w.RequestID,
			ParentToolCallID: w.ParentToolCallID,
			Answers:          w.Answers,
			Skipped:          w.Skipped,
			Expired:          w.Expired,
		}, nil
	case EventToolPermissionRequest:
		var w struct {
			RequestID  string          `json:"requestId"`
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Input      json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ToolPermissionRequest{
			RequestID:  w.RequestID,
			ToolCallID: w.ToolCallID,
			ToolName:   w.ToolName,
			Input:      w.Input,
		}, nil
	case EventToolPermissionResolved:
		var w struct {
			RequestID   string `json:"requestId"`
			Allowed     bool   `json:"allowed"`
			AlwaysAllow bool   `json:"alwaysAllow"`
			DenyReason  string `json:"denyReason"`
			Expired     bool   `json:"expired"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ToolPermissionResolved{
			RequestID:   w.RequestID,
			Allowed:     w.Allowed,
			AlwaysAllow: w.AlwaysAllow,
			DenyReason:  w.DenyReason,
			Expired:     w.Expired,
		}, nil
	case EventToolApprovalRequested:
		var w struct {
			ToolKey      string          `json:"toolKey"`
			RequestID    string          `json:"requestId"`
			ToolName     string          `json:"toolName"`
			ToolInput    json.RawMessage `json:"toolInput"`
			PluginSyncID string          `json:"pluginSyncId"`
			PluginName   string          `json:"pluginName"`
			PluginIcon   string          `json:"pluginIcon"`
			Offers       []string        `json:"offers"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ToolApprovalRequested{
			ToolKey: w.ToolKey, RequestID: w.RequestID, ToolName: w.ToolName, ToolInput: w.ToolInput,
			PluginSyncID: w.PluginSyncID, PluginName: w.PluginName, PluginIcon: w.PluginIcon, Offers: w.Offers,
		}, nil
	case EventToolApprovalResolved:
		var w struct {
			RequestID  string `json:"requestId"`
			Status     string `json:"status"`
			Result     string `json:"result"`
			Decision   string `json:"decision"`
			AnsweredBy string `json:"answeredBy"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ToolApprovalResolved{
			RequestID: w.RequestID, Status: w.Status, Result: w.Result,
			Decision: w.Decision, AnsweredBy: w.AnsweredBy,
		}, nil
	case EventPluginPage:
		var w struct {
			PluginSyncID string          `json:"pluginSyncId"`
			PluginName   string          `json:"pluginName"`
			PluginIcon   string          `json:"pluginIcon"`
			Tool         string          `json:"tool"`
			CallID       string          `json:"callId"`
			HTML         string          `json:"html"`
			ResultJSON   json.RawMessage `json:"resultJson"`
			Domains      []string        `json:"domains"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return PluginPage{
			PluginSyncID: w.PluginSyncID, PluginName: w.PluginName, PluginIcon: w.PluginIcon, Tool: w.Tool, CallID: w.CallID,
			HTML: w.HTML, ResultJSON: w.ResultJSON, Domains: w.Domains,
		}, nil
	case EventPluginNotice:
		var w struct {
			PluginSyncID string `json:"pluginSyncId"`
			PluginName   string `json:"pluginName"`
			State        string `json:"state"`
			Reason       string `json:"reason"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return PluginNotice{
			PluginSyncID: w.PluginSyncID, PluginName: w.PluginName, State: w.State, Reason: w.Reason,
		}, nil
	case EventUsageRecorded:
		var w usageRecordedWire
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UsageRecorded{
			Entry: usage.Entry{DedupeID: w.DedupeID, Model: w.Model, Subagent: w.Subagent, Tokens: usage.Tokens{
				Input: w.InputTokens, Output: w.OutputTokens, CacheRead: w.CacheReadTokens,
				CacheWrite5m: w.CacheWrite5mTokens, CacheWrite1h: w.CacheWrite1hTokens,
			}},
			RecordedAtMs: w.RecordedAtMs, AgentSyncID: w.AgentSyncID, ProjectSyncID: w.ProjectSyncID,
			BackendType: w.BackendType, ProviderKey: w.ProviderKey, ReportedBy: w.ReportedBy,
		}, nil
	case EventExecApprovalRequested:
		var w execApprovalRequestedWire
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ExecApprovalRequested{
			ID: w.ID, ApprovalKind: w.ApprovalKind,
			CommandText: w.CommandText, CommandPreview: w.CommandPreview,
			Description: w.Description, ToolName: w.ToolName, PluginName: w.PluginName,
			Warnings: w.Warnings, ActionCategory: w.ActionCategory,
			MessageTargets: w.MessageTargets, RecipientCount: w.RecipientCount,
			PaymentAmount: w.PaymentAmount, PaymentPayee: w.PaymentPayee,
			PublishTarget: w.PublishTarget, PublishVisibility: w.PublishVisibility,
			AutomationName: w.AutomationName, AllowedDecisions: w.AllowedDecisions,
			Host: w.Host, NodeID: w.NodeID, AgentID: w.AgentID, SessionKey: w.SessionKey,
			CreatedAtMs: w.CreatedAtMs, ExpiresAtMs: w.ExpiresAtMs,
		}, nil
	case EventExecApprovalResolved:
		var w struct {
			ID           string `json:"id"`
			Status       string `json:"status"`
			Decision     string `json:"decision"`
			ResolvedBy   string `json:"resolvedBy"`
			ResolvedAtMs int64  `json:"resolvedAtMs"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ExecApprovalResolved{
			ID: w.ID, Status: w.Status, Decision: w.Decision,
			ResolvedBy: w.ResolvedBy, ResolvedAtMs: w.ResolvedAtMs,
		}, nil
	case EventPermissionModeChanged:
		var w struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return PermissionModeChanged{Mode: w.Mode}, nil
	case EventSubagentStarted:
		var w struct {
			ToolCallID string       `json:"toolCallId"`
			Info       SubagentInfo `json:"info"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return SubagentStarted{ToolCallID: w.ToolCallID, Info: w.Info}, nil
	case EventSubagentProgress:
		var w struct {
			ToolCallID string       `json:"toolCallId"`
			Info       SubagentInfo `json:"info"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return SubagentProgress{ToolCallID: w.ToolCallID, Info: w.Info}, nil
	case EventSubagentDone:
		var w struct {
			ToolCallID string       `json:"toolCallId"`
			Info       SubagentInfo `json:"info"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return SubagentDone{ToolCallID: w.ToolCallID, Info: w.Info}, nil
	case EventSubagentModel:
		var w struct {
			ToolCallID string `json:"toolCallId"`
			Model      string `json:"model"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return SubagentModel{ToolCallID: w.ToolCallID, Model: w.Model}, nil
	case EventRetry:
		var w struct {
			Message string `json:"message"`
			Details string `json:"details"`
			Attempt int    `json:"attempt"`
			Max     int    `json:"max"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return Retry{Message: w.Message, Details: w.Details, Attempt: w.Attempt, Max: w.Max}, nil
	case EventUsage:
		var w struct {
			Usage            *usageWire `json:"usage"`
			TotalInputTokens int        `json:"totalInputTokens"`
			ContextWindow    int        `json:"contextWindow"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UsageUpdate{
			Usage:            w.Usage.toUsage(),
			TotalInputTokens: w.TotalInputTokens,
			ContextWindow:    w.ContextWindow,
		}, nil
	case EventContextWindowUpdated:
		var w struct {
			Tokens int    `json:"tokens"`
			Model  string `json:"model"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ContextWindowUpdated{Tokens: w.Tokens, Model: w.Model}, nil
	case EventCompactBoundary:
		var w struct {
			PreTokens  int    `json:"preTokens"`
			PostTokens int    `json:"postTokens"`
			Trigger    string `json:"trigger"`
			DurationMs int    `json:"durationMs"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return CompactBoundary{
			PreTokens:  w.PreTokens,
			PostTokens: w.PostTokens,
			Trigger:    w.Trigger,
			DurationMs: w.DurationMs,
		}, nil
	case EventRuntimeStatus:
		var w struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return RuntimeStatus{Status: w.Status}, nil
	case EventPlanUpdated:
		var w struct {
			Plan canonical.PlanUpdate `json:"plan"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return PlanUpdated{Plan: w.Plan}, nil
	case EventUnrecognizedBlock:
		var w struct {
			BlockType string          `json:"blockType"`
			Data      json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return EventFromStoredNotice(UnrecognizedBlock{BlockType: w.BlockType, Data: w.Data}), nil
	case EventImage:
		var w struct {
			MediaType string `json:"mediaType"`
			Inline    []byte `json:"inline"`
			URL       string `json:"url"`

			StartsMessage    bool      `json:"startsMessage"`
			SourceDevice     string    `json:"sourceDevice"`
			SourceDeviceName string    `json:"sourceDeviceName"`
			Note             SteerNote `json:"note"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ImageBlockEvent{
			MediaType: w.MediaType, Inline: w.Inline, URL: w.URL, StartsMessage: w.StartsMessage,
			SourceDevice: devicefp.Initiator(w.SourceDevice), SourceDeviceName: w.SourceDeviceName, Note: w.Note,
		}, nil
	case EventDone:
		var w struct {
			Model        string  `json:"model"`
			DurationMs   int     `json:"durationMs"`
			FirstTokenMs int     `json:"firstTokenMs"`
			TokensPerSec float64 `json:"tokensPerSec"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return Done{Model: w.Model, DurationMs: w.DurationMs, FirstTokenMs: w.FirstTokenMs, TokensPerSec: w.TokensPerSec}, nil
	case EventUserMessage:
		var w struct {
			Text             string         `json:"text"`
			SourceDevice     string         `json:"sourceDevice"`
			SourceDeviceName string         `json:"sourceDeviceName"`
			Origin           *TurnOrigin    `json:"origin"`
			SurfaceReplies   []SurfaceReply `json:"surfaceReplies"`
			Note             SteerNote      `json:"note"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UserMessageEvent{
			Text:             w.Text,
			SourceDevice:     devicefp.Initiator(w.SourceDevice),
			SourceDeviceName: w.SourceDeviceName,
			Origin:           w.Origin,
			SurfaceReplies:   w.SurfaceReplies,
			Note:             w.Note,
		}, nil
	case EventError:
		var w struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		var ev ErrorEvent
		if w.Message != "" {
			ev.Err = errors.New(w.Message)
		}
		return ev, nil
	case EventUnsupportedRequestNotice:
		var w struct {
			Purpose UnsupportedRequestPurpose `json:"purpose"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return UnsupportedRequestNotice{Purpose: w.Purpose}, nil
	default:
		return nil, fmt.Errorf("agentruntime: UnmarshalEvent: unknown kind %q", head.Kind)
	}
}
