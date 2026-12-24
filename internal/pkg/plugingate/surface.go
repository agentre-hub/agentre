package plugingate

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Surfaces 给出本机已启用的界面插件；每一项内容由谁显示见 syncwire.ResolvePluginUIOwners。
type Surfaces interface {
	SurfacePlugins(ctx context.Context) ([]syncwire.PluginUIHolder, error)
}
