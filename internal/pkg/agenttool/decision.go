package agenttool

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// DecisionKind 是工具审批的四选决议（契约词表）。
type DecisionKind string

const (
	DecisionOnce    DecisionKind = "once"
	DecisionSession DecisionKind = "session"
	DecisionAlways  DecisionKind = "always"
	DecisionDeny    DecisionKind = "deny"
)

// Decision 是一次工具审批的回答及其来源（回答者）。
type Decision struct {
	Kind       DecisionKind
	AnsweredBy string
}

// PluginApprovalRequest 描述插件工具向会话请求一次审批所需的卡片内容。
type PluginApprovalRequest struct {
	RequestID    string
	PluginSyncID string
	PluginName   string
	PluginIcon   string
	ToolName     string
	ToolInput    map[string]any
	// Offers 是本张审批卡允许的回答集合；空表示默认开放全部四项（once/session/always/deny）。
	Offers []string
}

// PluginApprovalOffers 返回插件工具审批默认提供的四项选择。
func PluginApprovalOffers() []string {
	return []string{string(DecisionOnce), string(DecisionSession), string(DecisionAlways), string(DecisionDeny)}
}

// Allowed 报告这次回答是否放行工具调用（once / session / always 均放行，deny 或零值拒绝）。
func (d Decision) Allowed() bool {
	switch d.Kind {
	case DecisionOnce, DecisionSession, DecisionAlways:
		return true
	default:
		return false
	}
}

// ParseDecision 把四选字段与旧客户端的 allow 归一化为 DecisionKind：
// raw 为空时退回 allow（true → once，false → deny）；非空但不在四选词表内时返回错误。
func ParseDecision(raw string, allow bool) (DecisionKind, error) {
	switch DecisionKind(strings.TrimSpace(raw)) {
	case "":
		if allow {
			return DecisionOnce, nil
		}
		return DecisionDeny, nil
	case DecisionOnce:
		return DecisionOnce, nil
	case DecisionSession:
		return DecisionSession, nil
	case DecisionAlways:
		return DecisionAlways, nil
	case DecisionDeny:
		return DecisionDeny, nil
	default:
		return "", fmt.Errorf("agenttool: unsupported approval decision %q", raw)
	}
}

// ClampDecision 按审批卡提供的可选项收窄决议：deny 与 once 原样保留；
// session / always 不在 offers 内时降级为 once（内置工具与未开放长期放行的审批卡走此路径）；
// 空值或非法值安全收敛为 deny。
func ClampDecision(kind DecisionKind, offers []string) DecisionKind {
	switch kind {
	case DecisionOnce:
		return DecisionOnce
	case DecisionSession, DecisionAlways:
		if slices.Contains(offers, string(kind)) {
			return kind
		}
		return DecisionOnce
	default:
		return DecisionDeny
	}
}

// MaxAnsweredByRunes 是工具审批回答者展示名允许的最大 rune 长度。
const MaxAnsweredByRunes = 200

// SanitizeAnsweredBy 清洗外部传入的审批回答者展示名：剔除控制字符、裁剪首尾空白并按 rune
// 截断到 MaxAnsweredByRunes。结果仅作展示文案，绝不参与鉴权；清洗后为空串时调用方应回落默认展示名。
func SanitizeAnsweredBy(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > MaxAnsweredByRunes {
		cleaned = strings.TrimSpace(string(runes[:MaxAnsweredByRunes]))
	}
	return cleaned
}
