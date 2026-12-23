package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
)

// 「整个账号」的读取接到真正的 server_svc 上:没登录时答的是「没登录」,而不是「没装配」。
func TestAccountUsage_ReadsThroughTheServerService(t *testing.T) {
	repo := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
	prev := server_state_repo.ServerState()
	server_state_repo.RegisterServerState(repo)
	t.Cleanup(func() {
		server_state_repo.RegisterServerState(prev)
		usage_view_svc.SetAccountClient(nil)
	})
	repo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{}, nil).AnyTimes()

	initAccountUsage(server_svc.New(server_svc.NewHTTPClient("https://hub.example", ""), nil))

	_, err := usage_view_svc.Default().AccountOverview(context.Background(), &usage_view_svc.OverviewRequest{Range: usage_view_svc.Range7Days})
	assert.ErrorIs(t, err, server_svc.ErrNotLoggedIn)
	_, err = usage_view_svc.Default().AccountBill(context.Background(), &usage_view_svc.BillRequest{})
	assert.ErrorIs(t, err, server_svc.ErrNotLoggedIn)
}
