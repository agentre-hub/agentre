package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
)

// Given daemon 网关同时挂载了桌面 MCP 隧道（/mcp/）与本机插件闸门（/mcp/plugin/），
// When  未登录时或请求带 peerFingerprint 隧道标记时访问 /mcp/plugin/*，与已登录且不带 peerFingerprint 时访问 /mcp/plugin/*，
// Then  前者回落到桌面隧道处理器，后者由本机插件闸门处理。
func TestDaemon_PluginOrTunnelMCPHandler_RoutesByLoginAndTunnelParam(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = d.plugins.Close(context.Background())
		closeDB(d.db)
	})

	var tunnelHits atomic.Int32
	tunnel := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tunnelHits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	})
	h := d.pluginOrTunnelMCPHandler(tunnel)

	// 1. 未登录时：/mcp/plugin/plg-1 一律回落桌面隧道
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/plugin/plg-1?peerFingerprint=fp-desktop&conversationId=c1", nil)
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, int32(1), tunnelHits.Load())

	// 2. 登录后：不带 peerFingerprint 的请求走本机插件闸门（合法 JSON 但无令牌应返回 401）
	d.state.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/mcp/plugin/plg-1", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	h.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusUnauthorized, rec2.Code)
	assert.Equal(t, int32(1), tunnelHits.Load())

	// 3. 登录后：带 peerFingerprint 的桌面隧道请求仍走隧道
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/mcp/plugin/plg-local-only?peerFingerprint=fp-desktop&conversationId=c1", nil)
	h.ServeHTTP(rec3, req3)
	assert.Equal(t, http.StatusAccepted, rec3.Code)
	assert.Equal(t, int32(2), tunnelHits.Load())
}
