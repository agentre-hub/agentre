package bootstrap

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
)

type catalogClientFunc func(context.Context, string) (json.RawMessage, error)

func (f catalogClientFunc) FetchModelCatalog(ctx context.Context, revision string) (json.RawMessage, error) {
	return f(ctx, revision)
}

// 桌面端装配出来的那一份:取到的资料进数据目录、进 llmcatalog、进账单用的官方价,并让
// 打开着的「用量」页重取;server 地址来自登录态。
func TestModelCatalog_DesktopWiring(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dir)
	was := llmcatalog.Default().Current()
	ctrl := gomock.NewController(t)
	repo := mock_server_state_repo.NewMockServerStateRepo(ctrl)
	server_state_repo.RegisterServerState(repo)
	var signedIn atomic.Bool
	repo.EXPECT().Get(gomock.Any()).DoAndReturn(func(context.Context) (*server_state_entity.ServerState, error) {
		row := &server_state_entity.ServerState{ID: 1, ServerURL: "https://hub.example/"}
		if signedIn.Load() {
			row.ServerUserID, row.DeviceID, row.KeychainAccount = 7, 42, "k"
		}
		return row, nil
	}).AnyTimes()
	var changed, fetched atomic.Int32
	usage_view_svc.SetChangeEmitter(func() { changed.Add(1) })
	t.Cleanup(func() {
		ModelCatalogShutdown()
		model_catalog_svc.SetDefault(nil)
		usage_view_svc.SetChangeEmitter(nil)
		llmcatalog.Default().Replace(was)
	})

	initModelCatalog(catalogClientFunc(func(context.Context, string) (json.RawMessage, error) {
		fetched.Add(1)
		return json.RawMessage(syncwiretest.ModelCatalog), nil
	}))
	svc := model_catalog_svc.Default()
	require.NotNil(t, svc)
	require.NoError(t, svc.Refresh(context.Background()))
	assert.Zero(t, fetched.Load(), "未登录不取")

	signedIn.Store(true)
	before := changed.Load()
	require.NoError(t, svc.Refresh(context.Background()))
	assert.EqualValues(t, 1, fetched.Load())
	assert.Greater(t, changed.Load(), before)
	m, _ := usage_view_svc.OfficialCatalog().Context("qwen3-max")
	assert.Equal(t, 262_144, m.Length)
	assert.Len(t, usage_view_svc.OfficialCatalog().Models, 3, "整张换掉,不与内置的合并")
	saved, err := os.ReadFile(filepath.Join(dir, "model-catalog.json")) //nolint:gosec // G304: 测试自己的临时目录
	require.NoError(t, err)
	assert.Contains(t, string(saved), `"server":"https://hub.example"`)
}
