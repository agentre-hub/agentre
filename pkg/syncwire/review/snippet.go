package review

import (
	"fmt"
	"strings"
)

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
	return strings.Join(lines[startLine-1:endLine], "\n"), nil
}
