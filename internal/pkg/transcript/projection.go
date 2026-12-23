package transcript

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ProjectMessages 把落库的消息摊成对端读得到的那份持久帧，并给每一帧配一个
// **发生时刻**（第二个返回值，与帧一一对应）。
//
// 时刻取所属消息的 createtime:一条消息摊开成的若干帧是它的展开,不是各自独立的
// 事件,没有比消息本身更细的时刻可言。它最终落到浏览器控制台转录上那个 HH:mm ——
// 那一侧现折转录,除了帧带来的东西没有别的可读。
//
// 两个宿主共用这一份：桌面端的对端补齐与 agentred 的补齐折出来的必须是同一串帧，
// 否则「同一条对话换台机器看内容不一样」就是漏同步一种块类型的直接后果。
func ProjectMessages(conversationID string, messages []*transcript_entity.Message) ([]wire.EventFrame, []int64, error) {
	sorted := append([]*transcript_entity.Message(nil), messages...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i] == nil {
			return false
		}
		if sorted[j] == nil {
			return true
		}
		return sorted[i].Seq < sorted[j].Seq
	})
	frames := make([]wire.EventFrame, 0)
	createtimes := make([]int64, 0)
	// 当前正在摊开的那条消息的时刻。appendEvent 是这一族帧的唯一出口,所以时刻在
	// 这里配给就够了 —— 新增一种块也不会漏掉它。
	var messageAt int64
	appendEvent := func(event agentruntime.Event) error {
		frames = append(frames, wire.EventFrame{ConversationID: conversationID, Event: event})
		createtimes = append(createtimes, messageAt)
		return nil
	}
	for _, message := range sorted {
		if message == nil {
			continue
		}
		messageAt = message.Createtime
		var stored []cagoblocks.StoredBlock
		if err := json.Unmarshal([]byte(message.BlocksJSON), &stored); err != nil {
			return nil, nil, fmt.Errorf("message %d blocks: %w", message.ID, err)
		}
		toolCwds, err := toolCwdsOf(message, stored)
		if err != nil {
			return nil, nil, err
		}
		startsAt := startingImage(message, len(stored), storedTypeAt(stored))
		for index, block := range stored {
			if message.Role == "assistant" && block.Type == toolCwdBlockType {
				// 目录记录不是独立的转录内容:它已随下面对应的 ToolCall / ToolResult 帧
				// 送出。落成 UnrecognizedBlock 会被对端丢掉,目录也就丢了。
				continue
			}
			if message.Role == "assistant" && block.Type == "user_ask" {
				var data transcriptblocks.UserAskBlock
				if err := json.Unmarshal(block.Data, &data); err != nil {
					return nil, nil, err
				}
				if err := appendEvent(agentruntime.UserAskRequest{RequestID: data.RequestID, ToolCallID: data.ToolCallID, Questions: projectQuestions(data.Questions)}); err != nil {
					return nil, nil, err
				}
				if data.Answered || data.Skipped || data.Expired {
					if err := appendEvent(agentruntime.UserAskResolved{RequestID: data.RequestID, Answers: projectAnswers(data.Answers), Skipped: data.Skipped, Expired: data.Expired}); err != nil {
						return nil, nil, err
					}
				}
				continue
			}
			if message.Role == "assistant" && block.Type == "subagent_state" {
				var data transcriptblocks.SubagentStateBlock
				if err := json.Unmarshal(block.Data, &data); err != nil {
					return nil, nil, err
				}
				if err := appendEvent(agentruntime.SubagentDone{ToolCallID: data.ParentToolCallID, Info: agentruntime.SubagentInfo{
					TaskID: data.TaskID, Kind: data.Kind, TaskDescription: data.Description, LastToolName: data.LastToolName,
					ToolUses: data.ToolUses, TotalTokens: data.TotalTokens, DurationMs: data.DurationMs, Status: data.Status,
					Mode: data.Mode, Runs: data.Runs, Summary: data.Summary,
					Origin: data.Origin, ChildSessionID: data.ChildSessionID, Isolated: data.Isolated, FinalText: data.FinalText,
				}}); err != nil {
					return nil, nil, err
				}
				if data.Model != "" {
					if err := appendEvent(agentruntime.SubagentModel{ToolCallID: data.ParentToolCallID, Model: data.Model}); err != nil {
						return nil, nil, err
					}
				}
				continue
			}
			if message.Role == "assistant" && block.Type == "tool_permission" {
				var data transcriptblocks.ToolPermissionBlock
				if err := json.Unmarshal(block.Data, &data); err != nil {
					return nil, nil, err
				}
				input, err := json.Marshal(data.ToolInput)
				if err != nil {
					return nil, nil, err
				}
				if err := appendEvent(agentruntime.ToolPermissionRequest{RequestID: data.RequestID, ToolCallID: data.ToolCallID, ToolName: data.ToolName, Input: input}); err != nil {
					return nil, nil, err
				}
				if data.Resolved {
					if err := appendEvent(agentruntime.ToolPermissionResolved{RequestID: data.RequestID, Allowed: data.Allowed, AlwaysAllow: data.AlwaysAllow, DenyReason: data.DenyReason, Expired: data.Expired}); err != nil {
						return nil, nil, err
					}
				}
				continue
			}
			if message.Role == "assistant" && block.Type == "tool_approval" {
				// 与 tool_permission 同一形态:请求一帧,终态再回填一帧。请求帧不带状态,
				// 所以块从 pending 原地修补到终态时它的内容不变、不会被重发成第二张卡,
				// 新增的只有同一块的决议帧。
				var data transcriptblocks.ToolApprovalBlock
				if err := json.Unmarshal(block.Data, &data); err != nil {
					return nil, nil, err
				}
				// tool_input 另按原始字节读一遍:块类型把它解成 map[string]any,再编回去
				// 会打乱键序、把大整数经 float64 改写 —— 对端拿到的应当是落库的原件。
				var raw struct {
					ToolInput json.RawMessage `json:"tool_input"`
				}
				if err := json.Unmarshal(block.Data, &raw); err != nil {
					return nil, nil, err
				}
				var input json.RawMessage
				if len(data.ToolInput) > 0 {
					input = raw.ToolInput
				}
				if err := appendEvent(agentruntime.ToolApprovalRequested{
					ToolKey: data.ToolKey, RequestID: data.RequestID, ToolName: data.ToolName, ToolInput: input,
					PluginSyncID: data.PluginSyncID, PluginName: data.PluginName, PluginIcon: data.PluginIcon,
					Offers: append([]string(nil), data.Offers...),
				}); err != nil {
					return nil, nil, err
				}
				if data.Status != "" && data.Status != "pending" {
					if err := appendEvent(agentruntime.ToolApprovalResolved{
						RequestID: data.RequestID, Status: data.Status, Result: data.Result,
						Decision: data.Decision, AnsweredBy: data.AnsweredBy,
					}); err != nil {
						return nil, nil, err
					}
				}
				continue
			}
			if message.Role == "assistant" && block.Type == "exec_approval" {
				// 审批卡在对端只能由请求建起、再由终态收口:只发终态的话对端找不到
				// 那张卡,整张卡(连同它的内容)就在对端消失了。
				var data transcriptblocks.ExecApprovalBlock
				if err := json.Unmarshal(block.Data, &data); err != nil {
					return nil, nil, err
				}
				if err := appendEvent(approvalRequestFromBlock(data)); err != nil {
					return nil, nil, err
				}
				if data.Status == "resolved" || data.Status == "expired" {
					if err := appendEvent(agentruntime.ExecApprovalResolved{ID: data.ID, Status: data.Status, Decision: data.Decision, ResolvedBy: data.ResolvedBy, ResolvedAtMs: data.ResolvedAtMs}); err != nil {
						return nil, nil, err
					}
				}
				continue
			}
			if event, ok, err := EventForStoredBlock(message, block); err != nil {
				return nil, nil, err
			} else if ok {
				if err := appendEvent(withStartsMessage(withToolCwd(event, toolCwds), index == startsAt)); err != nil {
					return nil, nil, err
				}
				// 投射不出来的块原样往下送(R8)。它是一等的密封事件,所以既过得了
				// 协议边界,又不必在这里对载荷做任何解释 —— 上面那张 switch 只覆盖
				// 它认得的几种,落库的块类型比它多。
			} else if err := appendEvent(agentruntime.UnrecognizedBlock{
				BlockType: block.Type,
				Data:      append(json.RawMessage(nil), block.Data...),
			}); err != nil {
				return nil, nil, err
			}
		}
		if message.Role == "assistant" {
			if message.PromptTokens != 0 || message.CompletionTokens != 0 || message.CachedTokens != 0 || message.CacheCreationTokens != 0 || message.ReasoningTokens != 0 || message.TotalInputTokens != 0 {
				if err := appendEvent(agentruntime.UsageUpdate{Usage: &provider.Usage{
					PromptTokens: message.PromptTokens, CompletionTokens: message.CompletionTokens,
					CachedTokens: message.CachedTokens, CacheCreationTokens: message.CacheCreationTokens,
					ReasoningTokens: message.ReasoningTokens,
				}, TotalInputTokens: message.TotalInputTokens}); err != nil {
					return nil, nil, err
				}
			}
			if message.ErrorText != "" {
				if err := appendEvent(agentruntime.ErrorEvent{Err: errors.New(message.ErrorText)}); err != nil {
					return nil, nil, err
				}
			}
			// 收口带上本轮统计:对端 Peer Tab 的 meta(模型 · 耗时 · 首字 · 速率)
			// 读的正是这几格,而它们就在手边这条消息实体上。
			if err := appendEvent(agentruntime.Done{
				Model: message.Model, DurationMs: message.DurationMs,
				FirstTokenMs: message.FirstTokenMs, TokensPerSec: message.TokensPerSec,
			}); err != nil {
				return nil, nil, err
			}
		}
	}
	return frames, createtimes, nil
}

// EventForStoredBlock 把一条落库的块折成它的持久帧。第二个返回值为 false 表示
// 「本仓折不出来」—— 调用方据此走 agentruntime.UnrecognizedBlock 兜底，块因此
// 永远不会静默消失。
func EventForStoredBlock(message *transcript_entity.Message, block cagoblocks.StoredBlock) (agentruntime.Event, bool, error) {
	if message.Role == "user" && block.Type == "image" {
		// 解进 cago 的块类型本身,而不是就地另抄一份字段:形状的真源是产生方
		// (chat_svc.blocksFromSendImages 落的就是它),抄一份的话它改了这里不会红。
		var data struct {
			cagoblocks.ImageBlock
			userMessageData
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		// 两格来源都空照样发:画不出图,但转录里凭空少一块更难解释,而消费方拿到这
		// 一帧才说得出「这里有一张取不到的图」(与 UnrecognizedBlock 同一条纪律)。
		return agentruntime.ImageBlockEvent{
			MediaType: data.MediaType,
			Inline:    data.Source.Inline,
			URL:       data.Source.URL,

			SourceDevice: devicefp.Initiator(data.SourceDevice), SourceDeviceName: data.SourceDeviceName, Note: data.Note,
		}, true, nil
	}
	if message.Role == "user" && (block.Type == "text" || block.Type == "display_text") {
		var data struct {
			Text string `json:"text"`
			userMessageData
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.UserMessageEvent{
			Text: data.Text, SourceDevice: devicefp.Initiator(data.SourceDevice), SourceDeviceName: data.SourceDeviceName,
			Origin: data.Origin, CardAnswer: data.CardAnswer.toDomain(), Note: data.Note,
		}, true, nil
	}
	if message.Role != "assistant" {
		return nil, false, nil
	}
	switch block.Type {
	case "text", "display_text":
		var data struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.TextDelta{Text: data.Text}, true, nil
	case "thinking":
		var data struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.ThinkingDelta{Text: data.Text}, true, nil
	case "tool_use":
		var data struct {
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		var input map[string]any
		_ = json.Unmarshal(data.Input, &input) // 不是对象的入参没有 canonical,原样送出即可
		return agentruntime.ToolCall{ID: data.ID, Name: data.Name, Input: data.Input, Canonical: canonicalOf(data.Name, input)}, true, nil
	case "tool_result":
		var data struct {
			ToolCallID string                   `json:"tool_use_id"`
			Content    []cagoblocks.StoredBlock `json:"content"`
			IsError    bool                     `json:"is_error"`
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.ToolResult{ToolCallID: data.ToolCallID, Content: projectTextFromStoredBlocks(data.Content), IsError: data.IsError}, true, nil
	case "nested_tool_use":
		// subagent 内层的工具调用:折成带 parent / run 归属的 ToolCall,对端的 raw_tool
		// 处理器据此重建 NestedToolUseBlock。折不出来就落 UnrecognizedBlock,而对端的
		// dispatcher 把它丢掉 —— 嵌套步骤从此在对端的转录里整段消失。
		var data transcriptblocks.NestedToolUseBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		var input json.RawMessage
		if data.Input != nil {
			raw, err := json.Marshal(data.Input)
			if err != nil {
				return nil, false, err
			}
			input = raw
		}
		return agentruntime.ToolCall{ID: data.ID, Name: data.Name, Input: input, Canonical: canonicalOf(data.Name, data.Input), ParentToolCallID: data.ParentToolCallID, SubagentRunID: data.SubagentRunID, Cwd: data.Cwd}, true, nil
	case "nested_tool_result":
		var data transcriptblocks.NestedToolResultBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.ToolResult{ToolCallID: data.ToolCallID, Content: data.Content, IsError: data.IsError, ParentToolCallID: data.ParentToolCallID, SubagentRunID: data.SubagentRunID, Cwd: data.Cwd}, true, nil
	case "permission_mode_change":
		var data transcriptblocks.PermissionModeChangeBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.PermissionModeChanged{Mode: data.To}, true, nil
	case "plan":
		// 计划卡的块类型归宿主（桌面端是 chat_svc.PlanBlock，它同时驮着视图投影）；
		// 折帧只需要它的**载荷形状**，与本函数对 text / tool_use / tool_result 的处理
		// 同一形态 —— 按 JSON 契约读，不 import 宿主的类型。
		var data struct {
			Steps []struct {
				Step   string `json:"step"`
				Status string `json:"status"`
			} `json:"steps"`
			Text    string                 `json:"text"`
			Actions []canonical.PlanAction `json:"actions"`
		}
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		steps := make([]canonical.PlanStep, 0, len(data.Steps))
		for _, step := range data.Steps {
			steps = append(steps, canonical.PlanStep{Step: step.Step, Status: canonical.PlanStepStatus(step.Status)})
		}
		return agentruntime.PlanUpdated{Plan: canonical.PlanUpdate{Steps: steps, Text: data.Text, Actions: data.Actions}}, true, nil
	case "compact_boundary":
		var data transcriptblocks.CompactBoundaryBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.CompactBoundary{PreTokens: data.PreTokens, Trigger: data.Trigger}, true, nil
	case "plugin_page":
		var data transcriptblocks.PluginPageBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.PluginPage{
			PluginSyncID: data.PluginSyncID, PluginName: data.PluginName,
			Tool: data.Tool, CallID: data.CallID, HTML: data.HTML,
			ResultJSON: data.ResultJSON, Domains: data.Domains, PluginIcon: data.PluginIcon,
		}, true, nil
	case "plugin_notice":
		var data transcriptblocks.PluginNoticeBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		return agentruntime.PluginNotice{
			PluginSyncID: data.PluginSyncID, PluginName: data.PluginName,
			State: data.State, Reason: data.Reason,
		}, true, nil
	case "notice":
		// 只认 UnsupportedRequestNoticeHandler 落的那种结构化提示,重放成实时同一个
		// 事件;其它 notice(供应商回退/切换、旧自由文本)仍走 UnrecognizedBlock。
		var data cagoblocks.NoticeBlock
		if err := json.Unmarshal(block.Data, &data); err != nil {
			return nil, false, err
		}
		if payload, ok := transcriptblocks.DecodeUnsupportedRequestNotice(data.Text); ok {
			return agentruntime.UnsupportedRequestNotice{Purpose: agentruntime.UnsupportedRequestPurpose(payload.Purpose)}, true, nil
		}
		return nil, false, nil
	default:
		return nil, false, nil
	}
}

// startingImage 交回从哪张图开始一条没有文字的用户消息(见 agentruntime.ImageBlockEvent.StartsMessage),
// 没有时为 -1。只看排在最前的是图还是文字:后面的文字是接上来的另一条(见 AppendToUserRow),改变不了
// 已经发给对端的这张图。
func startingImage(message *transcript_entity.Message, n int, typeAt func(i int) string) int {
	if message.Role != "user" {
		return -1
	}
	for i := range n {
		switch typeAt(i) {
		case "text", "display_text":
			return -1
		case "image":
			return i
		}
	}
	return -1
}

// withStartsMessage 标上一帧图片是不是一条消息的开头。单看一个块答不出这一问,所以由看得见整条
// 消息的调用方来标。
func withStartsMessage(event agentruntime.Event, starts bool) agentruntime.Event {
	if image, ok := event.(agentruntime.ImageBlockEvent); ok {
		image.StartsMessage = starts
		return image
	}
	return event
}

// toolCwdBlockType 是外层工具调用旁那块目录记录的判别值(transcriptblocks.ToolCwdBlock)。
var toolCwdBlockType = transcriptblocks.ToolCwdBlock{}.Type()

// toolCwdsOf 预扫一条 assistant 消息里的目录记录,按工具调用 id 索引。记录可能落在
// 对应 tool_result 之后(只有结果报了目录时),所以必须先扫完整条消息。
func toolCwdsOf(message *transcript_entity.Message, stored []cagoblocks.StoredBlock) (map[string]transcriptblocks.ToolCwdBlock, error) {
	var out map[string]transcriptblocks.ToolCwdBlock
	for _, block := range stored {
		rec, err := toolCwdRecordOf(message, block)
		if err != nil {
			return nil, err
		}
		if rec == nil {
			continue
		}
		if out == nil {
			out = map[string]transcriptblocks.ToolCwdBlock{}
		}
		out[rec.ToolCallID] = *rec
	}
	return out, nil
}

// toolCwdRecordOf 交回块作为目录记录的内容;不是目录记录(或不是 assistant 消息)时为 nil。
func toolCwdRecordOf(message *transcript_entity.Message, block cagoblocks.StoredBlock) (*transcriptblocks.ToolCwdBlock, error) {
	if message.Role != "assistant" || block.Type != toolCwdBlockType {
		return nil, nil
	}
	var data transcriptblocks.ToolCwdBlock
	if err := json.Unmarshal(block.Data, &data); err != nil {
		return nil, err
	}
	return &data, nil
}

// withToolCwd 把外层工具调用 / 结果帧补上它旁边那块记录里的目录;嵌套调用的目录
// 在嵌套块自己身上,EventForStoredBlock 已经读出,这里不动。
func withToolCwd(event agentruntime.Event, cwds map[string]transcriptblocks.ToolCwdBlock) agentruntime.Event {
	cwd, ok := stampedToolCwd(event, cwds)
	if !ok {
		return event
	}
	switch ev := event.(type) {
	case agentruntime.ToolCall:
		ev.Cwd = cwd
		return ev
	case agentruntime.ToolResult:
		ev.Cwd = cwd
		return ev
	}
	return event
}

// stampedToolCwd 说出 withToolCwd 会给这一帧盖上哪个目录;第二个返回值为假表示原样不动。
// withToolCwd 的结果只取决于帧本身与这两个返回值 —— 记忆版据此判断复用的帧要不要重盖。
func stampedToolCwd(event agentruntime.Event, cwds map[string]transcriptblocks.ToolCwdBlock) (string, bool) {
	switch ev := event.(type) {
	case agentruntime.ToolCall:
		if rec, ok := cwds[ev.ID]; ok && ev.ParentToolCallID == "" {
			return rec.Cwd, true
		}
	case agentruntime.ToolResult:
		if rec, ok := cwds[ev.ToolCallID]; ok && ev.ParentToolCallID == "" {
			return rec.ResultCwd, true
		}
	}
	return "", false
}

// canonicalOf 从落库的工具调用重算它的 canonical 形状,与各 translator 的实时识别同一份
// (canonical.FromToolUse)。认不出时返 nil,对端画通用工具卡。
func canonicalOf(name string, input map[string]any) canonical.CanonicalTool {
	if c, ok := canonical.FromToolUse(name, input); ok {
		return c
	}
	return nil
}

func approvalRequestFromBlock(data transcriptblocks.ExecApprovalBlock) agentruntime.ExecApprovalRequested {
	return agentruntime.ExecApprovalRequested{
		ID: data.ID, ApprovalKind: data.Kind, SessionKey: data.SessionKey,
		CommandText: data.CommandText, CommandPreview: data.CommandPreview,
		Description: data.Description, ToolName: data.ToolName, PluginName: data.PluginName,
		Warnings: data.Warnings, ActionCategory: data.ActionCategory,
		MessageTargets: data.MessageTargets, RecipientCount: data.RecipientCount,
		PaymentAmount: data.PaymentAmount, PaymentPayee: data.PaymentPayee,
		PublishTarget: data.PublishTarget, PublishVisibility: data.PublishVisibility,
		AutomationName: data.AutomationName, AllowedDecisions: data.AllowedDecisions,
		Host: data.Host, NodeID: data.NodeID, AgentID: data.AgentID,
		CreatedAtMs: data.CreatedAtMs, ExpiresAtMs: data.ExpiresAtMs,
	}
}

func projectTextFromStoredBlocks(blocks []cagoblocks.StoredBlock) string {
	var out strings.Builder
	for _, block := range blocks {
		if block.Type != "text" && block.Type != "display_text" {
			continue
		}
		var data struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(block.Data, &data) == nil {
			out.WriteString(data.Text)
		}
	}
	return out.String()
}

func projectQuestions(in []transcriptblocks.AskQuestionDTO) []agentruntime.AskQuestion {
	out := make([]agentruntime.AskQuestion, 0, len(in))
	for _, question := range in {
		options := make([]agentruntime.AskOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, agentruntime.AskOption{Label: option.Label, Description: option.Description, Preview: option.Preview})
		}
		out = append(out, agentruntime.AskQuestion{ID: question.ID, Question: question.Question, Header: question.Header, MultiSelect: question.MultiSelect, IsOther: question.IsOther, IsSecret: question.IsSecret, DisallowOther: question.DisallowOther, Options: options})
	}
	return out
}

func projectAnswers(in []transcriptblocks.AskAnswerDTO) []agentruntime.AskAnswer {
	out := make([]agentruntime.AskAnswer, 0, len(in))
	for _, answer := range in {
		out = append(out, agentruntime.AskAnswer{QuestionIndex: answer.QuestionIndex, Labels: answer.Labels, OtherText: answer.OtherText})
	}
	return out
}
