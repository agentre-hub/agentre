package blocks

import (
	"encoding/json"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
)

// PluginPageBlock 是插件工具返回自带界面时落库的转录块，内容随会话保存，
// 插件更新或卸载后旧会话仍能查看当时的页面。
type PluginPageBlock struct {
	PluginSyncID string          `json:"plugin_sync_id"`
	PluginName   string          `json:"plugin_name"`
	Tool         string          `json:"tool"`
	CallID       string          `json:"call_id"`
	HTML         string          `json:"html"`
	ResultJSON   json.RawMessage `json:"result_json,omitempty"`
	Domains      []string        `json:"domains,omitempty"`
}

func (PluginPageBlock) Type() string                      { return "plugin_page" }
func (PluginPageBlock) Audience() cagoblocks.AudienceMask { return cagoblocks.ToUI }

func init() { cagoblocks.RegisterFactory[PluginPageBlock]() }
