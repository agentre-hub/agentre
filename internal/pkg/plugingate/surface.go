package plugingate

import (
	"context"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// SurfacePlugin 是参与接管的一个已启用插件。
type SurfacePlugin struct {
	SyncID string
	UI     *syncwire.PluginManifestUI
}

// Surfaces 给出本机已启用的插件，撞上同一项内容时排在前面的优先。
type Surfaces interface {
	SurfacePlugins(ctx context.Context) ([]SurfacePlugin, error)
}

// EffectiveSurfaceClaims 得出每个插件在本机真正接管的内容，键是插件的同步标识。
// 界面登记表与调用的权限核对共用它，两处不会各有一套优先规则。
func EffectiveSurfaceClaims(plugins []SurfacePlugin) map[string][]syncwire.PluginUIClaim {
	taken := make(map[string]struct{})
	out := make(map[string][]syncwire.PluginUIClaim)
	for _, p := range plugins {
		if p.UI == nil || !p.UI.APISupported() || p.UI.Entry.SHA256 == "" {
			continue
		}
		for _, c := range p.UI.Claims {
			key := SurfaceClaimKey(c)
			if _, ok := taken[key]; ok {
				continue
			}
			taken[key] = struct{}{}
			out[p.SyncID] = append(out[p.SyncID], c)
		}
	}
	return out
}

// SurfaceClaimKey 是一项接管内容的比较键；代码块的语言名不分大小写。
func SurfaceClaimKey(c syncwire.PluginUIClaim) string {
	if c.Placement == syncwire.PluginUIPlacementFence {
		return c.Placement + ":" + strings.ToLower(c.Name)
	}
	return c.Placement + ":" + c.Name
}
