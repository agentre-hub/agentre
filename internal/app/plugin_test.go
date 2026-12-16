package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

type stubPluginSvc struct {
	plugin_svc.PluginSvc
	listCalled   bool
	closedCalled bool
	addErr       error
	logText      string
}

func (s *stubPluginSvc) ListPlugins(context.Context) ([]plugin_svc.PluginView, error) {
	s.listCalled = true
	return []plugin_svc.PluginView{{SyncID: "p-1", Key: "github", Name: "GitHub"}}, nil
}

func (s *stubPluginSvc) AddPlugin(context.Context, plugin_svc.AddPluginInput) (*plugin_svc.PluginView, error) {
	if s.addErr != nil {
		return nil, s.addErr
	}
	return &plugin_svc.PluginView{SyncID: "p-2", Key: "linear"}, nil
}

func (s *stubPluginSvc) GetDeviceLog(context.Context, string, string) (string, error) {
	return s.logText, nil
}

func (s *stubPluginSvc) Close(context.Context) error {
	s.closedCalled = true
	return nil
}

func TestAppPluginBindings_DelegateAndPreserveErrorReason(t *testing.T) {
	prev := plugin_svc.Plugin()
	stub := &stubPluginSvc{
		addErr:  plugin_svc.ErrPluginKeyExists,
		logText: "line1\nline2",
	}
	plugin_svc.RegisterPlugin(stub)
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })

	a := NewApp()
	a.ctx = context.Background()

	list, err := a.ListPlugins()
	require.NoError(t, err)
	assert.True(t, stub.listCalled)
	require.Len(t, list, 1)
	assert.Equal(t, "github", list[0].Key)

	logText, err := a.GetPluginDeviceLog("p-1", "sha256:self")
	require.NoError(t, err)
	assert.Equal(t, "line1\nline2", logText)

	// 错误跨 Wails 桥必须保留稳定的 reason 码，绝不丢失成裸英文。
	_, err = a.AddPlugin(plugin_svc.AddPluginInput{Type: "remote", Name: "GitHub", URL: "https://example.com"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), plugin_svc.ReasonPluginKeyExists)
}

func TestAppCleanupResources_ClosesPluginService(t *testing.T) {
	prev := plugin_svc.Plugin()
	stub := &stubPluginSvc{}
	plugin_svc.RegisterPlugin(stub)
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })

	a := NewApp()
	a.cleanupResources(context.Background())
	assert.True(t, stub.closedCalled, "桌面端清理资源时必须优雅关闭插件服务")
}
