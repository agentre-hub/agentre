package blocks

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
)

// MaxPluginPageHTMLBytes 是单个插件自带页面的 HTML 上限（1 MiB）。
// 超出时不落 plugin_page 块，仅保留普通文字结果。
const MaxPluginPageHTMLBytes = 1 << 20

// ErrPluginPageTooLarge 表示插件返回的页面 HTML 超过 MaxPluginPageHTMLBytes。
var ErrPluginPageTooLarge = errors.New("plugin page html exceeds 1 MiB limit")

// PluginPageBlock 是插件工具返回自带界面时落库的转录块，内容随会话保存，
// 插件更新或卸载后旧会话仍能查看当时的页面。
type PluginPageBlock struct {
	PluginSyncID  string          `json:"plugin_sync_id"`
	PluginName    string          `json:"plugin_name"`
	PluginIcon    string          `json:"plugin_icon,omitempty"`
	PluginVersion string          `json:"plugin_version,omitempty"`
	Tool          string          `json:"tool"`
	CallID        string          `json:"call_id"`
	HTML          string          `json:"html"`
	ResultJSON    json.RawMessage `json:"result_json,omitempty"`
	Domains       []string        `json:"domains,omitempty"`
}

// Validate 校验页面 HTML 字节数不超过 MaxPluginPageHTMLBytes。
func (b PluginPageBlock) Validate() error {
	if len(b.HTML) > MaxPluginPageHTMLBytes {
		return ErrPluginPageTooLarge
	}
	return nil
}

// PlainText 返回用于纯文本导出的可读摘要，不输出原始 HTML。
func (b PluginPageBlock) PlainText() string {
	header := strings.TrimSpace(b.PluginName)
	tool := strings.TrimSpace(b.Tool)
	if header != "" && tool != "" {
		header = "[" + header + " · " + tool + "]"
	} else if header != "" {
		header = "[" + header + "]"
	} else if tool != "" {
		header = "[" + tool + "]"
	}
	result := compactResultText(b.ResultJSON)
	switch {
	case header != "" && result != "":
		return header + " " + result
	case result != "":
		return result
	default:
		return header
	}
}

func compactResultText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.TrimSpace(s)
	}
	var buf bytes.Buffer
	if json.Compact(&buf, trimmed) == nil {
		return buf.String()
	}
	return string(trimmed)
}

func (PluginPageBlock) Type() string                      { return "plugin_page" }
func (PluginPageBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[PluginPageBlock]() }
