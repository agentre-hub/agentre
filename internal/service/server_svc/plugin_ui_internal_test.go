package server_svc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given server 从来源取插件比普通请求的时限久，When 安装，Then 等到结果而不是当成 server 够不着：
// server 那边最多用两分钟，这里得比它长。
func TestPluginUIClient_OutlastsTheOrdinaryRequestTimeout(t *testing.T) {
	assert.Greater(t, pluginUIRequestTimeout, 2*time.Minute)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"sync_id":"p-1","version":3}}`))
	}))
	defer srv.Close()
	repo := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ID: 1, ServerURL: srv.URL, ServerUserID: 7, DeviceID: 3, KeychainAccount: "k",
	}, nil).AnyTimes()
	server_state_repo.RegisterServerState(repo)

	client := NewHTTPClient(srv.URL, "tok")
	client.http.Timeout = 30 * time.Millisecond
	res, err := New(client, nil).(PluginUIClient).InstallPlugin(context.Background(), syncwire.PluginInstallRequest{Key: "quill"})
	require.NoError(t, err)
	assert.Equal(t, "p-1", res.SyncID)
}
