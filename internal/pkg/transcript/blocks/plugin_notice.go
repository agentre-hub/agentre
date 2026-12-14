package blocks

import cagoblocks "github.com/cago-frame/agents/agent/blocks"

// PluginNoticeBlock 是会话开始时某个已授权插件不可用的行内提示块；
// 每个会话每个插件只提示一次。
type PluginNoticeBlock struct {
	PluginSyncID string `json:"plugin_sync_id"`
	PluginName   string `json:"plugin_name"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
}

func (PluginNoticeBlock) Type() string                      { return "plugin_notice" }
func (PluginNoticeBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[PluginNoticeBlock]() }
