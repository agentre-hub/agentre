package openclaw

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// chat.history 是账本的首选来源:每条助手消息是一次模型调用,带自己的模型与归一化后的
// input / output / cacheRead / cacheWrite(63778185 的会话行不发缓存读写)。写入档位在网关
// 投影时丢掉了,一律按 5 分钟;cacheUnmeasuredInput 只说明其中多少看不出缓存情况,不改变
// input 的含义。读不到、或消息不带用量时退回会话行(见 usage.go),一轮只走一条路。
const chatHistoryMethod = "chat.history"

const (
	// historyBaselineLimit 是开轮前读的尾部条数:只要认得出「此刻最新到哪」。
	historyBaselineLimit = 20
	// historyPageSize / historyMaxPages 封住收轮时的读取量:从新往旧翻,翻到已经有的消息
	// 就停,长会话不会整份下载。
	historyPageSize = 200
	historyMaxPages = 5
)

type historyMessage struct {
	Role string `json:"role"`
	// Content 只在带正文读时才完整。
	Content   json.RawMessage `json:"content"`
	Provider  string          `json:"provider"`
	Model     string          `json:"model"`
	Timestamp float64         `json:"timestamp"`
	Usage     *struct {
		Input      int64 `json:"input"`
		Output     int64 `json:"output"`
		CacheRead  int64 `json:"cacheRead"`
		CacheWrite int64 `json:"cacheWrite"`
	} `json:"usage"`
	Meta struct {
		ID                string  `json:"id"`
		RunID             string  `json:"runId"`
		Seq               int64   `json:"seq"`
		RecordTimestampMs float64 `json:"recordTimestampMs"`
	} `json:"__openclaw"`
	// sessionID 来自整页应答。
	sessionID string
}

// at 是这条消息写进历史的时间(网关的钟)。
func (m *historyMessage) at() int64 {
	if m.Meta.RecordTimestampMs > 0 {
		return int64(m.Meta.RecordTimestampMs)
	}
	return int64(m.Timestamp)
}

// id 是网关给这条记录的标识;没有时用它在那条会话记录里的序号代替。
func (m *historyMessage) id() string {
	if m.Meta.ID != "" {
		return m.Meta.ID
	}
	return fmt.Sprintf("%s:%d:%d", m.sessionID, m.Meta.Seq, m.at())
}

// text 是这条消息的正文。
func (m *historyMessage) text() string {
	var plain string
	if json.Unmarshal(m.Content, &plain) == nil {
		return plain
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(m.Content, &parts)
	var text strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

func (m *historyMessage) tokens() usage.Tokens {
	if m.Role != "assistant" || m.Usage == nil {
		return usage.Tokens{}
	}
	return usage.Normalize(usage.Report{
		Input: m.Usage.Input, Output: m.Usage.Output, CacheRead: m.Usage.CacheRead, CacheWrite: m.Usage.CacheWrite,
	})
}

// historyMark 划出「已经在那儿」的部分:早于 since 的,以及 ids 里的。
type historyMark struct {
	since int64
	ids   map[string]bool
}

// after 是把 messages 也算作「已经在那儿」之后的位置。时间线不动:同一刻可能还有别的 run 写的。
func (k historyMark) after(messages []historyMessage) *historyMark {
	next := &historyMark{since: k.since, ids: maps.Clone(k.ids)}
	if next.ids == nil {
		next.ids = map[string]bool{}
	}
	for i := range messages {
		next.ids[messages[i].id()] = true
	}
	return next
}

func (k historyMark) covers(m *historyMessage) bool {
	return k.ids[m.id()] || m.at() < k.since
}

// sessionSpend 是一条会话跨轮记着的东西,只活在进程里;只有该会话当前那一轮读写它。
type sessionSpend struct {
	// floor 是 Agentre 在本进程里第一次运行这条会话时历史的最新时间:子会话里早于它的永远
	// 不记,晚于它、上一次读时还没写完的,以后读得到。
	floor int64
	// fromHistory 是按消息记过账的子会话,之后不再按会话行记;rowThrough 是按会话行记过账的
	// 子会话记到了什么时间,它之前的消息不再记。两条路不会记同一次运行。
	fromHistory map[string]bool
	rowThrough  map[string]int64
}

// spendOf 交回 sessionID 的跨轮记录,第一次读到历史时以当时的尾部建立;从没读到过为 nil。
// 这一轮开轮前读不到(mark 为 nil)也交回已有的,免得记过账的子会话又按会话行记一遍。
func (r *Runtime) spendOf(sessionID int64, mark *historyMark) *sessionSpend {
	if spend, ok := r.spend.Load(sessionID); ok {
		return spend.(*sessionSpend)
	}
	if mark == nil {
		return nil
	}
	spend, _ := r.spend.LoadOrStore(sessionID, &sessionSpend{
		floor: mark.since, fromHistory: map[string]bool{}, rowThrough: map[string]int64{},
	})
	return spend.(*sessionSpend)
}

// historyText 是读历史时要不要正文。
type historyText bool

const (
	historyNoText   historyText = false
	historyFullText historyText = true
)

func readHistoryPage(
	ctx context.Context, client *openclawgateway.Client, sessionKey string, limit, offset int, text historyText,
) (messages []historyMessage, nextOffset int, err error) {
	// 参数结构是封闭的;只要用量时 maxChars 取最小值。
	params := map[string]any{"sessionKey": sessionKey, "limit": limit}
	if text == historyNoText {
		params["maxChars"] = 1
	}
	if offset > 0 {
		params["offset"] = offset
	}
	var response struct {
		SessionID  string           `json:"sessionId"`
		Messages   []historyMessage `json:"messages"`
		HasMore    bool             `json:"hasMore"`
		NextOffset int              `json:"nextOffset"`
	}
	if err := client.Call(ctx, chatHistoryMethod, params, &response); err != nil {
		return nil, 0, err
	}
	for i := range response.Messages {
		response.Messages[i].sessionID = response.SessionID
	}
	if !response.HasMore || response.NextOffset <= offset {
		response.NextOffset = 0
	}
	return response.Messages, response.NextOffset, nil
}

// historyBaseline 读开轮前的尾部;nil = 读不到,这一轮按会话行记。
func historyBaseline(ctx context.Context, client *openclawgateway.Client, sessionKey string) *historyMark {
	ctx, cancel := context.WithTimeout(ctx, sessionUsageTimeout)
	defer cancel()
	messages, _, err := readHistoryPage(ctx, client, sessionKey, historyBaselineLimit, 0, historyNoText)
	if err != nil {
		return nil
	}
	mark := &historyMark{ids: map[string]bool{}}
	for i := range messages {
		mark.ids[messages[i].id()] = true
		mark.since = max(mark.since, messages[i].at())
	}
	return mark
}

// readHistory 从新往旧读到碰上 mark 为止;任何一页失败都算读不到。
func readHistory(
	ctx context.Context, client *openclawgateway.Client, sessionKey string, mark historyMark, text historyText,
) ([]historyMessage, bool) {
	var all []historyMessage
	offset := 0
	for range historyMaxPages {
		messages, next, err := readHistoryPage(ctx, client, sessionKey, historyPageSize, offset, text)
		if err != nil {
			return nil, false
		}
		all = append(all, messages...)
		reached := false
		for i := range messages {
			reached = reached || mark.covers(&messages[i])
		}
		if reached || next == 0 {
			break
		}
		offset = next
	}
	return all, true
}

// historyEntries 把 mark 之外的助手消息各翻成一笔。
func historyEntries(sessionKey string, messages []historyMessage, mark historyMark, subagent bool) []usage.Entry {
	var entries []usage.Entry
	for i := range messages {
		m := &messages[i]
		tokens := m.tokens()
		if tokens.IsZero() || mark.covers(m) {
			continue
		}
		entries = append(entries, usage.Entry{
			DedupeID: "openclaw:msg:" + sessionKey + ":" + m.id(),
			Model:    qualifiedModel(m.Provider, m.Model),
			Subagent: subagent,
			Tokens:   tokens,
		})
	}
	return entries
}
