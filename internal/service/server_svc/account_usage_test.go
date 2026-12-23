package server_svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

func accountUsage(t *testing.T, svc server_svc.ServerSvc) usage_view_svc.AccountClient {
	t.Helper()
	client, ok := svc.(usage_view_svc.AccountClient)
	require.True(t, ok)
	return client
}

func TestFetchAccountUsage_AsksForTheContractAndDecodesIt(t *testing.T) {
	var got []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		data := syncwiretest.UsageBill
		if r.URL.Path == syncwire.PathUsageOverview {
			data = syncwiretest.UsageOverview
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":` + data + `}`))
	}))
	defer srv.Close()
	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	client, ctx := accountUsage(t, svc), context.Background()

	overview, err := client.FetchUsageOverview(ctx, syncwire.UsageRange7Days)
	require.NoError(t, err)
	again, err := json.MarshalIndent(overview, "", "  ")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(syncwiretest.UsageOverview), string(again))
	bill, err := client.FetchUsageBill(ctx, "2026-11")
	require.NoError(t, err)
	assert.Equal(t, "119.424548621811", bill.Bill.Total.USD)
	_, err = client.FetchUsageBill(ctx, "")
	require.NoError(t, err)

	require.Len(t, got, 3)
	for _, r := range got {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, syncwire.ContractVersion, r.Header.Get(syncwire.HeaderContractVersion))
	}
	assert.Equal(t, "/v1/usage/overview?range=7d", got[0].URL.String())
	assert.Equal(t, "/v1/usage/bill?month=2026-11", got[1].URL.String())
	assert.Equal(t, "/v1/usage/bill", got[2].URL.String(), "本月由 server 按它的时区定")
}

// Given 未登录、被拒、连不上、答复残缺, When 读账号用量, Then 都是错误;只有 server 明说的
// 「没开启」才是没开启。
func TestFetchAccountUsage_OnlyAnExplicitAnswerMeansNotEnabled(t *testing.T) {
	ask := func(t *testing.T, client usage_view_svc.AccountClient) (*syncwire.UsageOverviewAnswer, []error) {
		o, err := client.FetchUsageOverview(context.Background(), syncwire.UsageRangeAll)
		_, billErr := client.FetchUsageBill(context.Background(), "")
		return o, []error{err, billErr}
	}
	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		ok      bool
	}{
		"not enabled":           {reply(200, `{"code":0,"msg":"ok","data":`+syncwiretest.UsageNotEnabled+`}`), true},
		"no data":               {reply(200, `{"code":0,"msg":"ok"}`), false},
		"ready without figures": {reply(200, `{"code":0,"msg":"ok","data":{"status":"ready"}}`), false},
		"business error":        {reply(200, `{"code":403,"msg":"no"}`), false},
		"forbidden":             {reply(403, `{"code":403,"msg":"no"}`), false},
		"server too old":        {http.NotFound, false},
		"server error":          {reply(500, `{"code":500,"msg":"db"}`), false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
			answer, errs := ask(t, accountUsage(t, svc))
			for _, err := range errs {
				assert.Equal(t, tc.ok, err == nil, "%v", err)
			}
			if tc.ok {
				assert.Equal(t, syncwire.UsageNotEnabled, answer.Status)
			}
		})
	}
	t.Run("signed out sends nothing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") }))
		defer srv.Close()
		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1, ServerURL: srv.URL}, nil).AnyTimes()
		_, errs := ask(t, accountUsage(t, svc))
		for _, err := range errs {
			assert.ErrorIs(t, err, server_svc.ErrNotLoggedIn)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
		_, errs := ask(t, accountUsage(t, svc))
		for _, err := range errs {
			assert.ErrorIs(t, err, server_svc.ErrServerUnreachable)
		}
	})
}
