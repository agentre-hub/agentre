package claudecode

// ModelCall 是**主线**一次模型调用的真实用量,随 EventModelCall 在这次调用结束时发出。
//
// 它与 EventUsage 是两件事:EventUsage 回答「模型此刻看到多大的上下文」,驱动界面上的
// 进度条;ModelCall 回答「这次调用花了多少」,供记账。
//
// 五个数都是 Anthropic 口径:InputTokens 不含缓存;CacheCreationTokens 是缓存写入的
// 总量,CacheCreation5m / CacheCreation1h 是其中 CLI 报得出档位的部分,两者之和可以小于
// 总量(老 CLI、部分中转不报档位)。
type ModelCall struct {
	// ID 是这次调用的稳定标识(Anthropic message id);CLI 没报时用起始帧的 uuid。
	ID string
	// Model 是这次调用实际使用的模型。
	Model               string
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	CacheCreation5m     int
	CacheCreation1h     int
}

// cacheCreation 是 usage.cache_creation:缓存写入按有效期分的两档。
type cacheCreation struct {
	FiveMinute int `json:"ephemeral_5m_input_tokens"`
	OneHour    int `json:"ephemeral_1h_input_tokens"`
}

// usageIteration 是 message_delta 的 usage.iterations[] 一项,只取缓存写入的档位。
type usageIteration struct {
	CacheCreation cacheCreation `json:"cache_creation"`
}

// modelCalls 把输出流折成「每次主线调用一条」。只属于 Session:磁盘转录与一次性解码器
// 不带它(nil 接收者什么都不做),所以回放历史不会产生用量。
//
// 一次调用在流里的样子(CLI 2.1.355 实录):message_start(带输入、缓存与档位,输出是
// 占位值)→ 若干 merged assistant 帧(每块一帧,用量都是同一份占位)→ message_delta(最终
// 用量,顶层**没有**档位)→ message_stop。被插话、停止或重试截断的调用没有 message_delta,
// 但 CLI 自己的合计按 message_start 算进去了,这里同一口径。
type modelCalls struct {
	// open 是已经开始、还没结束的那次调用。
	open *openModelCall
	// known 是这一轮里已经见过的 message id:它们的 merged 帧不再另计。
	known map[string]bool
}

type openModelCall struct {
	id, model   string
	start, last *rawUsage
}

// onStreamEvent 处理一条主线 stream_event,交回此刻结束的调用。frameUUID 在 message_start
// 不带 message id 时顶上。
func (m *modelCalls) onStreamEvent(ev rawStreamEvent, frameUUID, sid, sessionModel string) []Event {
	if m == nil {
		return nil
	}
	switch ev.Type {
	case "message_start":
		// 上一次调用没等到 message_stop:它已经报过的用量在这里补发。
		ended := m.finish(sid)
		call := &openModelCall{id: ev.Message.ID, model: ev.Message.Model, start: ev.Message.Usage}
		if call.id == "" {
			call.id = frameUUID
		}
		if call.model == "" {
			call.model = sessionModel
		}
		m.remember(call.id)
		m.open = call
		return ended
	case "message_delta":
		// usage 在一条 message 内是累计的,以最后一条为准。
		if m.open != nil && !isZeroUsage(ev.Usage) {
			m.open.last = ev.Usage
		}
	case "message_stop":
		return m.finish(sid)
	}
	return nil
}

// onAssistant 处理一条主线 merged assistant 帧。走流式的调用(见过它的 message_start)
// 这里的用量只是占位;没走流式的(CLI 退回非流式请求)它就是真实用量,同一次调用每块一帧,
// 只计第一帧。没有 message id 就分不清是不是同一次,不计。
func (m *modelCalls) onAssistant(raw rawMessage, sid, sessionModel string) []Event {
	if m == nil || raw.ID == "" || m.known[raw.ID] || isZeroUsage(raw.Usage) {
		return nil
	}
	m.remember(raw.ID)
	call := openModelCall{id: raw.ID, model: raw.Model, last: raw.Usage}
	if call.model == "" {
		call.model = sessionModel
	}
	return call.events(sid)
}

// finish 结束还开着的那次调用并交回它的用量。
func (m *modelCalls) finish(sid string) []Event {
	if m == nil || m.open == nil {
		return nil
	}
	call := m.open
	m.open = nil
	return call.events(sid)
}

// endTurn 在收尾帧到达时调:补发没等到 message_stop 的那次,并清掉这一轮的 id 账。
func (m *modelCalls) endTurn(sid string) []Event {
	ended := m.finish(sid)
	m.known = nil
	return ended
}

func (m *modelCalls) remember(id string) {
	if m.known == nil {
		m.known = map[string]bool{}
	}
	m.known[id] = true
}

func (c openModelCall) events(sid string) []Event {
	call := c.usage()
	if call == nil {
		return nil
	}
	return []Event{{Kind: EventModelCall, SessionID: sid, ModelCall: call}}
}

// usage 合并起始与最终两份用量;一个 token 都没报的(合成帧、开始前就失败)交回 nil。
func (c openModelCall) usage() *ModelCall {
	final := c.last
	if final == nil {
		final = c.start
	}
	if isZeroUsage(final) {
		return nil
	}
	input := *final
	if c.start != nil && input.InputTokens == 0 && input.CacheReadInputTokens == 0 && input.CacheCreationInputTokens == 0 {
		// 只报输出的 message_delta:输入侧以 message_start 为准。
		input = *c.start
	}
	tiers := c.cacheTiers(input.CacheCreationInputTokens)
	return &ModelCall{
		ID: c.id, Model: c.model,
		InputTokens: input.InputTokens, OutputTokens: final.OutputTokens,
		CacheReadTokens: input.CacheReadInputTokens, CacheCreationTokens: input.CacheCreationInputTokens,
		CacheCreation5m: tiers.FiveMinute, CacheCreation1h: tiers.OneHour,
	}
}

// cacheTiers 找出与 total 对得上的那份档位:最终用量自己的 → 它的 iterations → 起始用量的。
// 都对不上就不报档位,由记账一侧按约定归档。
func (c openModelCall) cacheTiers(total int) cacheCreation {
	var candidates []cacheCreation
	for _, u := range []*rawUsage{c.last, c.start} {
		if u == nil {
			continue
		}
		if u.CacheCreation != nil {
			candidates = append(candidates, *u.CacheCreation)
		}
		var sum cacheCreation
		for _, it := range u.Iterations {
			sum.FiveMinute += it.CacheCreation.FiveMinute
			sum.OneHour += it.CacheCreation.OneHour
		}
		candidates = append(candidates, sum)
	}
	for _, t := range candidates {
		if t.FiveMinute+t.OneHour == total {
			return t
		}
	}
	return cacheCreation{}
}
