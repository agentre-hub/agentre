package review

import (
	"fmt"
	"strings"
)

// MaxSnippetBytes 是对话串里保存的原文片段上限（UTF-8 字节），与共享界面 MAX_SNIPPET_BYTES、
// 服务端写入校验同值。
const MaxSnippetBytes = 16384

// LineSnippet 按 1 起始的闭区间 [startLine, endLine] 截取文本片段，统一规范化 CRLF
// 并校验行号范围；桌面端 ctl_svc 与 agrctl 账号模式共用这一份实现。
func LineSnippet(content, label string, startLine, endLine int) (string, error) {
	if startLine < 1 || endLine < startLine {
		return "", fmt.Errorf("invalid line range %d-%d", startLine, endLine)
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return "", fmt.Errorf("line %d is outside %s (0 lines)", startLine, label)
	}
	lines := strings.Split(normalized, "\n")
	if startLine > len(lines) || endLine > len(lines) {
		return "", fmt.Errorf("line %d-%d is outside %s (%d lines)", startLine, endLine, label, len(lines))
	}
	// 超过上限时在整行处截断（与共享界面 extractSnippet 同一规则）；第一行本身就超限时不带片段。
	size := 0
	kept := 0
	for i, line := range lines[startLine-1 : endLine] {
		add := len(line)
		if i > 0 {
			add++
		}
		if size+add > MaxSnippetBytes {
			break
		}
		size += add
		kept++
	}
	return strings.Join(lines[startLine-1:startLine-1+kept], "\n"), nil
}
