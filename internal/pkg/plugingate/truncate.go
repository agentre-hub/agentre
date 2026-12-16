package plugingate

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

const resultTruncationNote = "\n...[结果超过传输上限，已截断]"

// mcpToolResult 是 MCP tools/call 返回给 CLI 或插件页面的标准载荷结构。
type mcpToolResult struct {
	Content           []json.RawMessage `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError,omitempty"`
}

func newTextToolResult(text string, isError bool) mcpToolResult {
	blk, _ := json.Marshal(map[string]any{"type": "text", "text": text})
	return mcpToolResult{
		Content: []json.RawMessage{blk},
		IsError: isError,
	}
}

// buildCappedToolResult 把 pluginhost.Result 转为 MCP tool result：
// 未超上限时原样透传 text / image / structuredContent；超出 maxBytes 时安全截断并附截断说明。
func buildCappedToolResult(res *pluginhost.Result, maxBytes int) (mcpToolResult, json.RawMessage) {
	if res == nil {
		out := mcpToolResult{Content: []json.RawMessage{}}
		raw, _ := json.Marshal(out)
		return out, raw
	}
	content := res.Content
	if content == nil {
		content = []json.RawMessage{}
	}
	out := mcpToolResult{
		Content:           content,
		StructuredContent: res.StructuredContent,
		IsError:           res.IsError,
	}
	raw, err := json.Marshal(out)
	if err == nil && (maxBytes <= 0 || len(raw) <= maxBytes) {
		return out, raw
	}

	// 超限：先尝试去掉 structuredContent 保留原始内容块并追加截断提示；仍超则逐块裁剪。
	trimmed := truncateToolResult(out, maxBytes)
	rawTrimmed, _ := json.Marshal(trimmed)
	return trimmed, rawTrimmed
}

func truncateToolResult(in mcpToolResult, maxBytes int) mcpToolResult {
	noteBlock := marshalTextBlock(resultTruncationNote)
	// 计算空信封 + 截断说明的基础开销。
	minEnvelope := mcpToolResult{
		Content: []json.RawMessage{noteBlock},
		IsError: in.IsError,
	}
	minRaw, _ := json.Marshal(minEnvelope)
	if maxBytes <= len(minRaw) {
		// 预算极端小（仅测试场景可能出现），尽量缩短提示语仍保持合法 JSON。
		shortText := trimUTF8ToBytes("...[已截断]", max(8, maxBytes-40))
		return mcpToolResult{
			Content: []json.RawMessage{marshalTextBlock(shortText)},
			IsError: in.IsError,
		}
	}

	out := mcpToolResult{
		Content: make([]json.RawMessage, 0, len(in.Content)+1),
		IsError: in.IsError,
	}
	// 先留出最后一个截断提示块与逗号的余量。
	reserve := len(noteBlock) + 1
	truncated := in.StructuredContent != nil

	for _, blk := range in.Content {
		candidate := out
		candidate.Content = append(append([]json.RawMessage(nil), out.Content...), blk)
		rawCand, err := json.Marshal(candidate)
		if err == nil && len(rawCand)+reserve <= maxBytes {
			out.Content = candidate.Content
			continue
		}

		// 若当前块是 text，按剩余字节预算截断文本并直接收尾。
		if txt, isText := extractTextBlock(blk); isText {
			baseRaw, _ := json.Marshal(out)
			// 扣除信封、逗号及 JSON 序列化开销估算剩余字符预算。
			avail := maxBytes - len(baseRaw) - len(resultTruncationNote) - 36
			if avail > 0 {
				prefix := trimUTF8ToBytes(txt, avail)
				merged := marshalTextBlock(prefix + resultTruncationNote)
				cand := out
				cand.Content = append(append([]json.RawMessage(nil), out.Content...), merged)
				// JSON 转义（如引号/换行）可能令编码略大于原始字节数，按需回缩直到严格达标。
				for rawM, _ := json.Marshal(cand); len(rawM) > maxBytes && len(prefix) > 0; rawM, _ = json.Marshal(cand) {
					step := max(1, len(prefix)/4)
					prefix = trimUTF8ToBytes(prefix, len(prefix)-step)
					merged = marshalTextBlock(prefix + resultTruncationNote)
					cand.Content[len(cand.Content)-1] = merged
				}
				if rawM, _ := json.Marshal(cand); len(rawM) <= maxBytes {
					return cand
				}
			}
		}

		truncated = true
		break
	}

	if truncated || len(out.Content) < len(in.Content) {
		cand := out
		cand.Content = append(append([]json.RawMessage(nil), out.Content...), noteBlock)
		if rawCand, _ := json.Marshal(cand); len(rawCand) <= maxBytes {
			return cand
		}
	}
	if len(out.Content) == 0 {
		return minEnvelope
	}
	return out
}

func marshalTextBlock(text string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"type": "text", "text": text})
	return raw
}

func extractTextBlock(raw json.RawMessage) (string, bool) {
	var blk struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blk); err != nil || blk.Type != "text" {
		return "", false
	}
	return blk.Text, true
}

// trimUTF8ToBytes 把字符串裁到不超过 limit 字节，保证不断在多字节 UTF-8 字符中间。
func trimUTF8ToBytes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	// 确认最后一个字符完整落在 cut 之前。
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut]
}

// capUTF8WithSuffix 把文本限制在 maxBytes 内，超限时保留合法 UTF-8 前缀并拼接 suffix。
func capUTF8WithSuffix(s, suffix string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if len(suffix) >= maxBytes {
		return trimUTF8ToBytes(suffix, maxBytes)
	}
	prefix := strings.TrimRight(trimUTF8ToBytes(s, maxBytes-len(suffix)), " \t\n")
	return prefix + suffix
}
