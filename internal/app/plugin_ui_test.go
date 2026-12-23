package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

type stubUIPluginSvc struct {
	plugin_svc.PluginSvc
	surfaces          []plugin_svc.PluginSurfaceView
	fileBytes         []byte
	fileErr           error
	gotKey            string
	gotHash           string
	gotReplaceSyncIDs []string
	updateErr         error
}

func (s *stubUIPluginSvc) ListEffectiveSurfaces(context.Context) ([]plugin_svc.PluginSurfaceView, error) {
	return s.surfaces, nil
}

func (s *stubUIPluginSvc) ReadPluginUIFile(_ context.Context, pluginKey, sha256Hex string) ([]byte, error) {
	s.gotKey = pluginKey
	s.gotHash = sha256Hex
	return s.fileBytes, s.fileErr
}

func (s *stubUIPluginSvc) UpdatePlugin(_ context.Context, _, _ string, replaceSyncIDs ...string) (*plugin_svc.PluginView, error) {
	s.gotReplaceSyncIDs = append([]string(nil), replaceSyncIDs...)
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	return &plugin_svc.PluginView{SyncID: "plg-1", Version: "2.0.0"}, nil
}

// Given 桌面端 Wails 绑定暴露界面插件登记表、按哈希读文件与冲突序列化，
// When  通过 App 调用它们，
// Then  登记表与字节按原样返回，ClaimConflictError 编码成带 JSON 载荷的稳定原因码。
func TestApp_PluginUIBindingsAndConflictEncoding(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })

	stub := &stubUIPluginSvc{
		surfaces: []plugin_svc.PluginSurfaceView{{
			SyncID:    "plg-1",
			Key:       "quill-ui",
			Version:   "1.0.0",
			EntryHash: strings.Repeat("a", 64),
			Claims:    []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}},
		}},
		fileBytes: []byte("<html>ok</html>"),
	}
	plugin_svc.RegisterPlugin(stub)

	a := &App{ctx: context.Background()}

	gotSurfaces, err := a.ListPluginSurfaces()
	require.NoError(t, err)
	require.Len(t, gotSurfaces, 1)
	assert.Equal(t, "quill-ui", gotSurfaces[0].Key)

	gotBytes, err := a.ReadPluginUIFile("quill-ui", strings.Repeat("a", 64))
	require.NoError(t, err)
	assert.Equal(t, []byte("<html>ok</html>"), gotBytes)
	assert.Equal(t, "quill-ui", stub.gotKey)
	assert.Equal(t, strings.Repeat("a", 64), stub.gotHash)

	_, err = a.UpdatePlugin("plg-1", "tok", []string{"plg-old"})
	require.NoError(t, err)
	assert.Equal(t, []string{"plg-old"}, stub.gotReplaceSyncIDs)

	stub.updateErr = &plugin_svc.ClaimConflictError{
		Conflicts: []plugin_svc.PluginClaimConflictView{{
			SyncID: "plg-old",
			Name:   "Old Quill",
			Claims: []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}},
		}},
		LocalOverride: true,
	}
	_, err = a.UpdatePlugin("plg-1", "tok", nil)
	require.Error(t, err)
	prefix := PluginErrorPrefix + plugin_svc.ReasonClaimConflict + " "
	require.True(t, strings.HasPrefix(err.Error(), prefix), "unexpected error: %v", err)

	var decoded plugin_svc.ClaimConflictError
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(err.Error(), prefix)), &decoded))
	assert.True(t, decoded.LocalOverride)
	require.Len(t, decoded.Conflicts, 1)
	assert.Equal(t, "Old Quill", decoded.Conflicts[0].Name)
}

type stubRetryPluginSvc struct {
	plugin_svc.PluginSvc
	gotSyncID string
	err       error
}

func (s *stubRetryPluginSvc) RetryAccountInstall(_ context.Context, syncID string) (*plugin_svc.PluginView, error) {
	s.gotSyncID = syncID
	if s.err != nil {
		return nil, s.err
	}
	return &plugin_svc.PluginView{SyncID: syncID, LocalOnly: true, DeviceOnlyReason: plugin_svc.ReasonServerSourceRefused}, nil
}

func TestApp_RetryPluginAccountInstall_ReturnsTheReasonOrAStableCode(t *testing.T) {
	prev := plugin_svc.Plugin()
	t.Cleanup(func() { plugin_svc.RegisterPlugin(prev) })
	stub := &stubRetryPluginSvc{}
	plugin_svc.RegisterPlugin(stub)
	a := &App{ctx: context.Background()}

	view, err := a.RetryPluginAccountInstall("plg-1")
	require.NoError(t, err)
	assert.Equal(t, "plg-1", stub.gotSyncID)
	assert.Equal(t, plugin_svc.ReasonServerSourceRefused, view.DeviceOnlyReason)

	stub.err = plugin_svc.ErrAccountServerUnreachable
	_, err = a.RetryPluginAccountInstall("plg-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), plugin_svc.ReasonCodeOf(plugin_svc.ErrAccountServerUnreachable))
}
