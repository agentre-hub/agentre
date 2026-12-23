package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 「用量」页打开时调 RefreshModelCatalog 立刻取一次;登录状态一变就按新账号换资料。
func TestAppModelCatalog_GivenTheUsagePageAsksAndTheLoginChanges(t *testing.T) {
	var server atomic.Value
	server.Store("https://hub.example")
	var fetched atomic.Int32
	var models atomic.Int32
	svc := model_catalog_svc.New(model_catalog_svc.Options{
		Server: func(context.Context) (string, error) { return server.Load().(string), nil },
		Fetch: func(context.Context, string) (json.RawMessage, error) {
			fetched.Add(1)
			return json.RawMessage(syncwiretest.ModelCatalog), nil
		},
		Store: model_catalog_svc.NewFileStore(filepath.Join(t.TempDir(), "c.json")),
		Apply: func(c usagekit.Catalog) { models.Store(int32(len(c.Models))) },
	})
	model_catalog_svc.SetDefault(svc)
	t.Cleanup(func() { svc.Stop(); model_catalog_svc.SetDefault(nil) })

	a := &App{ctx: context.Background()}
	require.NoError(t, a.RefreshModelCatalog())
	assert.EqualValues(t, 1, fetched.Load())
	assert.EqualValues(t, 3, models.Load())

	server.Store("")
	a.onServerStateEvent(map[string]any{"kind": "logged_out"})
	assert.Greater(t, models.Load(), int32(3), "登出:换回内置的一份")

	server.Store("https://hub.example")
	a.onServerStateEvent(map[string]any{"kind": "server_online"})
	assert.EqualValues(t, 3, models.Load())
}

func TestAppRefreshModelCatalog_WithoutAnAssembledService_DoesNothing(t *testing.T) {
	model_catalog_svc.SetDefault(nil)
	require.NoError(t, (&App{ctx: context.Background()}).RefreshModelCatalog())
}
