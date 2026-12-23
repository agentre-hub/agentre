package claudecode

import (
	"encoding/json"

	"github.com/cago-frame/agents/provider"
)

// partialText 是 --include-partial-messages 模式下「正文已经流出去过」的账本。
//
// CLI 对同一段正文说两次话:先按 Anthropic SSE 逐帧推 stream_event
// content_block_delta,一段结束后再推一条 merged assistant 帧,里面是这条 message
// 的**全文**。两边都翻成 EventTextDelta 会让转录里的文字翻倍,所以谁流过就由谁负责:
// 某条 message 的 text / thinking 一旦有增量流出去,后到的 merged 帧里对应类型的块
// 就跳过;没有增量(老 CLI、未开 flag、子代理帧、单测 stub)时 merged 帧照旧是唯一来源。
//
// 账本按 turn 收口(result 帧 reset),不跨轮留记录。
type partialText struct {
	// curMsgID 是最近一条 message_start 报的 message id。content_block_delta 自己
	// 不带 message id,只能靠它归属。
	curMsgID string
	// started 记「这条 message 走的是 partial 模式」(见过它的 message_start)。
	// 这类 message 的 merged assistant 帧带的 usage 是 message_start 的占位快照
	// (实测 output_tokens 恒为 1,input/cache 与随后的 message_delta 相同),真实
	// 用量在 message_delta 上,占位那份不能进上层的逐跳累加。
	started  map[string]bool
	text     map[string]bool
	thinking map[string]bool
}

func (p *partialText) noteMessageStart(id string) {
	p.curMsgID = id
	if id == "" {
		return
	}
	if p.started == nil {
		p.started = map[string]bool{}
	}
	p.started[id] = true
}

// placeholderUsage 报告这条 message 的 merged 帧 usage 是否只是占位。
func (p *partialText) placeholderUsage(msgID string) bool {
	return msgID != "" && p.started[msgID]
}

// markText 记下 curMsgID 的正文已流出;curMsgID 为空(没见过 message_start)时返回
// false —— 无法归属就不敢流,退回让 merged 帧全量吐,宁可不流也不能吐两遍。
func (p *partialText) markText() bool {
	if p.curMsgID == "" {
		return false
	}
	if p.text == nil {
		p.text = map[string]bool{}
	}
	p.text[p.curMsgID] = true
	return true
}

func (p *partialText) markThinking() bool {
	if p.curMsgID == "" {
		return false
	}
	if p.thinking == nil {
		p.thinking = map[string]bool{}
	}
	p.thinking[p.curMsgID] = true
	return true
}

func (p *partialText) streamedText(msgID string) bool {
	return msgID != "" && p.text[msgID]
}

func (p *partialText) streamedThinking(msgID string) bool {
	return msgID != "" && p.thinking[msgID]
}

func (p *partialText) reset() {
	p.curMsgID = ""
	p.started = nil
	p.text = nil
	p.thinking = nil
}

// parseStreamEventFrame 把一帧 type=stream_event 翻成 Event 列表。
//
//   - message_start:记住 message id(后面的 delta 靠它归属)。
//   - content_block_start:模型开始产出一个输出块 —— 翻成 EventContentBlockStart,
//     上层拿它记首 token。工具入参那一跳没有可见增量,只有这条能证明模型已开口。
//   - content_block_delta 的 text_delta / thinking_delta:逐帧流出正文。这是上层
//     拿到「第一个可见 token」和真实生成时长的唯一来源 —— merged assistant 帧要等
//     整段生成完才到,拿它当首 token 会让 tok/s 的分母塌成几十毫秒。
//     input_json_delta(工具入参)不流:工具调用由 merged 帧的 tool_use 块整块产出
//     (它的计时由上面的 content_block_start 承担)。
//   - message_delta 的 usage:这次内部 API call 的真实 per-call 用量(见
//     resolveDoneUsage / zero-clobber guard)。
//
// parent_tool_use_id 非空的帧来自 Task/Agent 子代理内部 API call,整帧忽略(与 usage
// 同规矩),它的正文仍由子代理自己的 merged assistant 帧承载。
//
// calls 另外据同一帧记这次调用的真实用量(EventModelCall);nil 时不产出。
func parseStreamEventFrame(
	f rawFrame, sid, sessionModel string, p *partialText, calls *modelCalls, remember func(*rawUsage),
) []Event {
	if f.ParentToolUseID != "" || len(f.Event) == 0 {
		return nil
	}
	var ev rawStreamEvent
	if err := json.Unmarshal(f.Event, &ev); err != nil {
		return nil
	}
	return append(partialEvents(ev, sid, p, remember), calls.onStreamEvent(ev, f.UUID, sid, sessionModel)...)
}

// partialEvents 是 parseStreamEventFrame 里面向界面的那一半:正文增量、计时与上下文占用。
func partialEvents(ev rawStreamEvent, sid string, p *partialText, remember func(*rawUsage)) []Event {
	switch ev.Type {
	case "message_start":
		p.noteMessageStart(ev.Message.ID)
		return nil
	case "content_block_start":
		// 纯计时信号(见 EventContentBlockStart 注释):不带内容,不进 accumulator,
		// 也不参与 partialText 去重账本 —— 它和 merged assistant 帧产出的块不是
		// 同一种东西,不存在"吐两遍"的问题。
		return []Event{{Kind: EventContentBlockStart, SessionID: sid}}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			if ev.Delta.Text == "" || !p.markText() {
				return nil
			}
			return []Event{{Kind: EventTextDelta, SessionID: sid, Text: ev.Delta.Text}}
		case "thinking_delta":
			if ev.Delta.Thinking == "" || !p.markThinking() {
				return nil
			}
			return []Event{{Kind: EventThinkingDelta, SessionID: sid, Text: ev.Delta.Thinking}}
		}
		return nil
	case "message_delta":
		if ev.Usage == nil || isZeroUsage(ev.Usage) {
			return nil
		}
		if remember != nil {
			remember(ev.Usage)
		}
		return []Event{{
			Kind:      EventUsage,
			SessionID: sid,
			Usage: provider.Usage{
				PromptTokens:        ev.Usage.InputTokens,
				CompletionTokens:    ev.Usage.OutputTokens,
				CachedTokens:        ev.Usage.CacheReadInputTokens,
				CacheCreationTokens: ev.Usage.CacheCreationInputTokens,
			},
		}}
	}
	return nil
}

// assistantMessageID 从 assistant 帧的 inner message 里取 message id。
func assistantMessageID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	return m.ID
}
