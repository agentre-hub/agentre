package agentruntime

import "encoding/json"

// 模型降级没有自己的线上判别值:它以落库 notice 块的原件(unrecognized_block + "notice")跨
// 进程,与供应商回退、模型偏离等持久提示同一条路。加一条新的 oneof 会让旧版对端整页拉取
// 失败,抬协议版本则会让两端在都更新之前完全连不上。解码侧用 EventFromStoredNotice 认回来。

// ModelFallbackNoticeKind 是这条提示的 noticeKind,前端据它选文案。
const ModelFallbackNoticeKind = "model_fallback"

// ModelFallbackNoticeLevel 是这条提示落库的级别。
const ModelFallbackNoticeLevel = "warning"

const storedNoticeBlockType = "notice"

// modelFallbackPayload 与 chat_svc/view.ProviderNotice 的同名字段对齐。
type modelFallbackPayload struct {
	Kind   string `json:"kind"`
	From   string `json:"cliModel,omitempty"`
	To     string `json:"actualModel,omitempty"`
	Reason string `json:"fallbackReason,omitempty"`
}

type storedNotice struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// NoticeText 是这条提示写进落库 notice 块 Text 的结构化负载。
func (e ModelFallback) NoticeText() string {
	b, _ := json.Marshal(modelFallbackPayload{Kind: ModelFallbackNoticeKind, From: e.From, To: e.To, Reason: e.Reason})
	return string(b)
}

// StoredNotice 是这条提示跨进程时的形状:它落库的那一块原件。
func (e ModelFallback) StoredNotice() UnrecognizedBlock {
	b, _ := json.Marshal(storedNotice{Level: ModelFallbackNoticeLevel, Text: e.NoticeText()})
	return UnrecognizedBlock{BlockType: storedNoticeBlockType, Data: b}
}

// EventFromStoredNotice 把对端送来的 notice 原件认回 ModelFallback;其它块原样返回。
func EventFromStoredNotice(b UnrecognizedBlock) Event {
	if b.BlockType != storedNoticeBlockType {
		return b
	}
	var notice storedNotice
	if err := json.Unmarshal(b.Data, &notice); err != nil {
		return b
	}
	var p modelFallbackPayload
	if err := json.Unmarshal([]byte(notice.Text), &p); err != nil || p.Kind != ModelFallbackNoticeKind {
		return b
	}
	return ModelFallback{From: p.From, To: p.To, Reason: p.Reason}
}
