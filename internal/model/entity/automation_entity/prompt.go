package automation_entity

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Item 是数据源脚本产出的一条新条目（spec「数据源脚本」）。
type Item struct {
	Title     string          `json:"title"`
	DedupeKey string          `json:"dedupeKey,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// hasPayload 报告这条条目是否带可用的 payload（缺失 / null / 非法 JSON 都算没有）。
func (i Item) hasPayload() bool {
	return len(i.Payload) > 0 && string(i.Payload) != "null" && json.Valid(i.Payload)
}

// RenderPrompt 是提示词模板的纯函数实现（spec「提示词模板」）：只替换 {{items}} /
// {{itemCount}} / {{date}}，未知变量原样保留，替换结果不再被扫描。triggerAtMs 是本次
// 触发时刻，{{date}} 取它在 automation 时区下的 YYYY-MM-DD。
func RenderPrompt(template string, items []Item, triggerAtMs int64, timezone string) string {
	date := time.UnixMilli(triggerAtMs)
	if loc, err := time.LoadLocation(strings.TrimSpace(timezone)); err == nil {
		date = date.In(loc)
	} else {
		date = date.UTC()
	}
	// strings.Replacer 单趟替换：写进条目标题里的 {{date}} 不会被二次展开。
	replacer := strings.NewReplacer(
		"{{items}}", renderItems(items),
		"{{itemCount}}", strconv.Itoa(len(items)),
		"{{date}}", date.Format("2006-01-02"),
	)
	return replacer.Replace(template)
}

// lineBreaks 匹配标题里的一段 CR/LF 以及紧邻的空白，供列表行折成一行。
var lineBreaks = regexp.MustCompile(`[ \t]*[\r\n]+[ \t\r\n]*`)

// singleLine 把标题里的换行折成一个空格：「每条一行」不能被标题里的换行打散。
// JSON 代码块仍保留原始标题。
func singleLine(title string) string {
	return strings.TrimSpace(lineBreaks.ReplaceAllString(title, " "))
}

// renderItems 渲染条目列表；有任一条目带 payload 时，列表后附一个 JSON 代码块，
// 内容是 [{title, dedupeKey, payload}]。代码块里的反引号转义成 \u0060，payload 即使
// 含 ``` 也截不断围栏，JSON 解码后语义不变。
func renderItems(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	for _, item := range items {
		b.WriteString("- ")
		b.WriteString(singleLine(item.Title))
		b.WriteString("\n")
	}
	// 每条条目都进代码块；不可序列化的 payload 只把这一条的 payload 去掉，
	// 条目本身与其余条目的 payload 照常保留。
	blockItems := make([]Item, len(items))
	hasPayload := false
	for i, item := range items {
		blockItems[i] = item
		if item.hasPayload() {
			hasPayload = true
		} else {
			blockItems[i].Payload = nil
		}
	}
	if !hasPayload {
		return strings.TrimSuffix(b.String(), "\n")
	}
	block, err := encodeItems(blockItems)
	if err != nil {
		// 已剔除不可用 payload，这里不应失败；万一失败也不能丢列表，只是不带块。
		return strings.TrimSuffix(b.String(), "\n")
	}
	b.WriteString("\n```json\n")
	b.WriteString(strings.ReplaceAll(string(block), "`", `\u0060`))
	b.WriteString("\n```")
	return b.String()
}

// encodeItems 序列化条目数组，并关掉 HTML 转义：<、>、& 原样给 agent 读。
// 调用方已把不可用的 payload 置空，剩下的都是可编码值。
func encodeItems(items []Item) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(items); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
