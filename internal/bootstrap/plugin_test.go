package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

func TestPluginBootAndShutdown_AreSafeAndNonBlocking(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })

	svc := plugin_svc.New(plugin_svc.Deps{DataDir: t.TempDir()})
	plugin_svc.RegisterPlugin(svc)

	PluginBoot(context.Background())
	require.NotNil(t, plugin_svc.Plugin())
	require.NotNil(t, plugin_svc.Plugin().Publisher())
	require.NotNil(t, plugin_svc.Plugin().Inbox())
	require.NotNil(t, plugin_svc.Plugin().InboundPluginPort())
	require.NotNil(t, plugin_svc.Plugin().MCPHandler())

	assert.NoError(t, PluginShutdown(context.Background()))
}
