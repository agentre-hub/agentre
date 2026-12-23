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
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

func TestFetchModelCatalog_GetsTheCatalogConditionallyAndHandsOverTheRawData(t *testing.T) {
	var got []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":` + syncwiretest.ModelCatalog + `}`))
	}))
	defer srv.Close()
	svc, mRepo, _ := setupServerSvc(t, srv.URL)
	mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
	client, ok := svc.(server_svc.ModelCatalogClient)
	require.True(t, ok)

	data, err := client.FetchModelCatalog(context.Background(), "")
	require.NoError(t, err)
	assert.Equal(t, syncwiretest.ModelCatalog, string(data), "原样交回,由调用方做严格解析")
	_, err = client.FetchModelCatalog(context.Background(), "r 1&x")
	require.NoError(t, err)

	require.Len(t, got, 2)
	assert.Equal(t, http.MethodGet, got[0].Method)
	assert.Equal(t, syncwire.PathModelCatalog, got[0].URL.Path)
	assert.Empty(t, got[0].URL.RawQuery)
	assert.Equal(t, syncwire.ContractVersion, got[0].Header.Get(syncwire.HeaderContractVersion))
	assert.Equal(t, "r 1&x", got[1].URL.Query().Get(syncwire.ModelCatalogRevisionParam))
}

func TestFetchModelCatalog_Errors(t *testing.T) {
	t.Run("signed out sends nothing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("unexpected request")
		}))
		defer srv.Close()
		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1, ServerURL: srv.URL}, nil)
		_, err := svc.(server_svc.ModelCatalogClient).FetchModelCatalog(context.Background(), "")
		assert.ErrorIs(t, err, server_svc.ErrNotLoggedIn)
	})
	for name, handler := range map[string]http.HandlerFunc{
		"not found": http.NotFound,
		"business error": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":403,"msg":"no"}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler)
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
			_, err := svc.(server_svc.ModelCatalogClient).FetchModelCatalog(context.Background(), "")
			assert.Error(t, err)
		})
	}
}
