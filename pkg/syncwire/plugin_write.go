package syncwire

import "net/url"

// ── agentred 写回账号插件定义（设备 → server）──────────────────────────────
//
// 鉴权与 PathDeviceFacts 同一组（设备自己的账号凭据 + 同步版本检查；个人令牌与 cli 设备拒绝）。
// 两者都产生一条正常的 plugin 修订，桌面端、控制台与各 agentred 走既有同步与快照刷新拿到。

// PathDeviceSelfPlugins 是设备写回自身可见插件定义的前缀。
const PathDeviceSelfPlugins = "/v1/devices/self/plugins"

// PathDeviceSelfPluginToolAllow 是把插件工具档位设为 allow（「以后都允许」）的端点模板。
const PathDeviceSelfPluginToolAllow = "/v1/devices/self/plugins/:sync_id/tool-allow"

// PathDeviceSelfPluginPeople 是绑定确认后追加/更新外部人员的端点模板。
const PathDeviceSelfPluginPeople = "/v1/devices/self/plugins/:sync_id/people"

// DeviceSelfPluginToolAllowPath 构造指定插件的 tool-allow 请求路径。
func DeviceSelfPluginToolAllowPath(syncID string) string {
	return PathDeviceSelfPlugins + "/" + url.PathEscape(syncID) + "/tool-allow"
}

// DeviceSelfPluginPeoplePath 构造指定插件的 people 请求路径。
func DeviceSelfPluginPeoplePath(syncID string) string {
	return PathDeviceSelfPlugins + "/" + url.PathEscape(syncID) + "/people"
}

// PluginToolAllowRequest 是 POST /v1/devices/self/plugins/:sync_id/tool-allow 的请求体。
type PluginToolAllowRequest struct {
	Tool string `json:"tool" binding:"required,max=128"`
}

// PluginBindPersonRequest 是 POST /v1/devices/self/plugins/:sync_id/people 的请求体。
type PluginBindPersonRequest struct {
	ExternalID string `json:"external_id" binding:"required,max=256"`
	Name       string `json:"name"        binding:"max=256"`
	BoundAt    int64  `json:"bound_at"`
}
