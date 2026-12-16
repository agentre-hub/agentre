package devicefacts

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 设备情况上报中插件与应用条目的字节与数量上限。
// 超出任一上限会导致 server 整份拒收，因此在生产侧按 UTF-8 字符边界先行截断。
const (
	MaxDevicePlugins      = 200
	MaxDevicePluginTools  = 1000
	MaxDeviceApps         = 100
	MaxFactReasonBytes    = 1024
	MaxFactShortTextBytes = 256
	MaxFactToolNameBytes  = 128
	MaxFactToolDescBytes  = 2048
	MaxFactAppIconBytes   = 8 * 1024
)

// TruncateUTF8Bytes 把非法 UTF-8 规范化并在 maxBytes 字节上限内按完整 rune 边界截断。
func TruncateUTF8Bytes(s string, maxBytes int) string {
	if s == "" || maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// SanitizeDevicePlugins 按上报上限裁剪插件列表、工具列表及全部字符串字段。
func SanitizeDevicePlugins(in []syncwire.DevicePlugin) []syncwire.DevicePlugin {
	if len(in) == 0 {
		return nil
	}
	n := len(in)
	if n > MaxDevicePlugins {
		n = MaxDevicePlugins
	}
	out := make([]syncwire.DevicePlugin, n)
	for i := 0; i < n; i++ {
		p := in[i]
		p.Reason = TruncateUTF8Bytes(p.Reason, MaxFactReasonBytes)
		p.Account = TruncateUTF8Bytes(p.Account, MaxFactShortTextBytes)
		p.MissingConfig = slices.Clone(p.MissingConfig)
		p.SecretsSet = slices.Clone(p.SecretsSet)
		if len(p.Tools) > 0 {
			tn := len(p.Tools)
			if tn > MaxDevicePluginTools {
				tn = MaxDevicePluginTools
			}
			tools := make([]syncwire.DevicePluginTool, tn)
			for j := 0; j < tn; j++ {
				tl := p.Tools[j]
				tl.Name = TruncateUTF8Bytes(tl.Name, MaxFactToolNameBytes)
				tl.Title = TruncateUTF8Bytes(tl.Title, MaxFactShortTextBytes)
				tl.Description = TruncateUTF8Bytes(tl.Description, MaxFactToolDescBytes)
				tools[j] = tl
			}
			p.Tools = tools
		} else {
			p.Tools = nil
		}
		out[i] = p
	}
	return out
}

// SanitizeDeviceApps 按上报上限裁剪应用列表及各字段；超过 8 KiB 的图标直接省略而非截断损坏。
func SanitizeDeviceApps(in []syncwire.DeviceApp) []syncwire.DeviceApp {
	if len(in) == 0 {
		return nil
	}
	n := len(in)
	if n > MaxDeviceApps {
		n = MaxDeviceApps
	}
	out := make([]syncwire.DeviceApp, n)
	for i := 0; i < n; i++ {
		a := in[i]
		a.Name = TruncateUTF8Bytes(a.Name, MaxFactShortTextBytes)
		a.Reason = TruncateUTF8Bytes(a.Reason, MaxFactReasonBytes)
		a.Description = TruncateUTF8Bytes(a.Description, MaxFactToolDescBytes)
		if len(a.Icon) > MaxFactAppIconBytes {
			a.Icon = ""
		} else if a.Icon != "" && !utf8.ValidString(a.Icon) {
			a.Icon = strings.ToValidUTF8(a.Icon, "\uFFFD")
		}
		if a.AgentAccess != nil {
			acc := *a.AgentAccess
			acc.AgentSyncIDs = slices.Clone(acc.AgentSyncIDs)
			a.AgentAccess = &acc
		}
		out[i] = a
	}
	return out
}
