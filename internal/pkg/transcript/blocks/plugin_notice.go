package blocks

import (
	"strings"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
)

// PluginNoticeBlock 是会话开始时某个已授权插件不可用的行内提示块；
// 每个会话每个插件只提示一次。
type PluginNoticeBlock struct {
	PluginSyncID string `json:"plugin_sync_id"`
	PluginName   string `json:"plugin_name"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
}

// PlainText 返回用于纯文本导出的可读摘要。
func (b PluginNoticeBlock) PlainText() string {
	name := strings.TrimSpace(b.PluginName)
	detail := strings.TrimSpace(b.Reason)
	if detail == "" {
		detail = strings.TrimSpace(b.State)
	}
	switch {
	case name != "" && detail != "":
		return "[" + name + "] " + detail
	case name != "":
		return "[" + name + "]"
	default:
		return detail
	}
}

func (PluginNoticeBlock) Type() string                      { return "plugin_notice" }
func (PluginNoticeBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[PluginNoticeBlock]() }
