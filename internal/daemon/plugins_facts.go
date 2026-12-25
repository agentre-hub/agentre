package daemon

import (
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 设备情况上报里插件一节的字节与条数上限，与 server device_facts_entity 的校验一致。
// 任意字段超限都会导致整份上报被拒，因此必须在产出侧按 UTF-8 字符边界截断。
const (
	maxFactPlugins          = 200
	maxFactPluginTools      = 1000
	maxFactPluginConfigKeys = 200
	maxFactShortBytes       = 128
	maxFactNameBytes        = 256
	maxFactReasonBytes      = 1024
	maxFactToolDescBytes    = 2048
)

// sanitizeDevicePluginFacts 把本机插件宿主的运行状态列表整理为满足上报契约上限的
// syncwire.DevicePlugin 切片：截断在 UTF-8 字符边界、过滤内部 _oauth 与空项、归一化状态。
func sanitizeDevicePluginFacts(statuses []pluginhost.Status) []syncwire.DevicePlugin {
	if len(statuses) == 0 {
		return nil
	}
	out := make([]syncwire.DevicePlugin, 0, min(len(statuses), maxFactPlugins))
	for _, st := range statuses {
		if len(out) >= maxFactPlugins {
			break
		}
		syncID := truncateUTF8Bytes(strings.TrimSpace(st.SyncID), maxFactShortBytes)
		key := truncateUTF8Bytes(strings.TrimSpace(st.Key), maxFactShortBytes)
		if syncID == "" || key == "" {
			continue
		}
		out = append(out, syncwire.DevicePlugin{
			SyncID:        syncID,
			Key:           key,
			Version:       truncateUTF8Bytes(strings.TrimSpace(st.Version), maxFactShortBytes),
			State:         normalizeFactPluginState(string(st.State)),
			Reason:        truncateUTF8Bytes(st.Reason, maxFactReasonBytes),
			MissingConfig: sanitizeFactKeys(st.MissingConfig, false),
			SecretsSet:    sanitizeFactKeys(st.SecretsSet, true),
			Account:       truncateUTF8Bytes(st.Account, maxFactNameBytes),
			Tools:         sanitizeFactTools(st.Tools),
		})
	}
	return out
}

func normalizeFactPluginState(state string) string {
	switch state {
	case syncwire.PluginStateReady,
		syncwire.PluginStateNeedsConfig,
		syncwire.PluginStateNeedsLogin,
		syncwire.PluginStateMissingRuntime,
		syncwire.PluginStateFailed,
		syncwire.PluginStateStopped:
		return state
	default:
		return syncwire.PluginStateStopped
	}
}

func sanitizeFactKeys(keys []string, filterOAuth bool) []string {
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(keys), maxFactPluginConfigKeys))
	for _, raw := range keys {
		if len(out) >= maxFactPluginConfigKeys {
			break
		}
		k := strings.TrimSpace(raw)
		if k == "" || (filterOAuth && k == pluginhost.OAuthSecretKey) {
			continue
		}
		k = truncateUTF8Bytes(k, maxFactShortBytes)
		if k == "" {
			continue
		}
		out = append(out, k)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeFactTools(tools []pluginhost.Tool) []syncwire.DevicePluginTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]syncwire.DevicePluginTool, 0, min(len(tools), maxFactPluginTools))
	for _, tl := range tools {
		if len(out) >= maxFactPluginTools {
			break
		}
		name := truncateUTF8Bytes(strings.TrimSpace(tl.Name), maxFactShortBytes)
		if name == "" {
			continue
		}
		out = append(out, syncwire.DevicePluginTool{
			Name:        name,
			Title:       truncateUTF8Bytes(tl.Title, maxFactNameBytes),
			Description: truncateUTF8Bytes(tl.Description, maxFactToolDescBytes),
			ReadOnly:    tl.ReadOnly,
			Hidden:      tl.Hidden,
			HoldOpen:    tl.HoldOpen,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// truncateUTF8Bytes 先将非合法 UTF-8 字节替换为 U+FFFD，再按字节上限回退到合法字符边界截断。
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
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
