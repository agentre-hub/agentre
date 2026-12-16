package server_svc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

func TestRegisterLogoutHook_RunsOnExplicitLogoutOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	calls := 0
	unreg := server_svc.RegisterLogoutHook(func(context.Context) {
		calls++
	})
	defer unreg()

	mRepo.EXPECT().ClearLoginFields(gomock.Any()).Return(nil).Times(3)

	require.NoError(t, svc.ClearLogin(context.Background()))
	assert.Equal(t, 0, calls, "ClearLogin（凭据过期/中断登出）绝不能触发退出清理钩子")

	require.NoError(t, svc.Logout(context.Background()))
	assert.Equal(t, 1, calls, "显式 Logout 应触发已注册的退出清理钩子")

	unreg()
	require.NoError(t, svc.Logout(context.Background()))
	assert.Equal(t, 1, calls, "注销钩子后不再触发")
}

func TestRegisterLoginHook_RunsOnPollLoginTokenBeforeEmit(t *testing.T) {
	delegateHit := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/oauth/device/token":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600,"device_id":9}}`))
		case "/v1/auth/me":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"user_id":42,"device_id":9}}`))
		default:
			select {
			case <-delegateHit:
			default:
				close(delegateHit)
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	var order []string
	var gotAccountID string
	svc.SetEmitter(func(ev any) {
		if m, ok := ev.(map[string]any); ok && m["kind"] == "logged_in" {
			order = append(order, "emit_logged_in")
		}
	})
	unreg := server_svc.RegisterLoginHook(func(_ context.Context, accountID string) {
		gotAccountID = accountID
		order = append(order, "login_hook")
	})
	defer unreg()

	mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ID:        1,
		ServerURL: srv.URL,
	}, nil)
	mRepo.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ok, err := svc.PollLoginToken(ctx, "dc-1")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, server_svc.AccountKey(srv.URL, 42), gotAccountID)
	assert.Equal(t, []string{"login_hook", "emit_logged_in"}, order, "登录钩子必须在 logged_in 触发同步之前执行")
	// 等待后台 provisionAgrctlAsync 结束，避免与后续替换 http.DefaultTransport 的测试竞态。
	<-delegateHit
}
