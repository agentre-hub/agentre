package bootstrap

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
)

// 资料换了,账单与单价跟着变:让打开着的「设置 → 用量」重取。
var _ = llmcatalog.Default().OnChange(usage_view_svc.NotifyChanged)

// initModelCatalog 装配桌面端取模型资料的服务(先不启动)。上下文长度读 llmcatalog,账单的
// 官方价读同一份。
func initModelCatalog(client server_svc.ModelCatalogClient) {
	ModelCatalogShutdown()
	usage_view_svc.SetOfficialCatalog(llmcatalog.Default().Current)
	dir, err := AppDataDir()
	if err != nil {
		logger.Default().Warn("bootstrap.initModelCatalog: no data directory, using the built-in model catalog", zap.Error(err))
		return
	}
	model_catalog_svc.SetDefault(model_catalog_svc.New(model_catalog_svc.Options{
		Server: signedInServerURL,
		Fetch:  client.FetchModelCatalog,
		Store:  model_catalog_svc.NewFileStore(filepath.Join(dir, model_catalog_svc.FileName)),
		Apply:  llmcatalog.Default().Replace,
	}))
}

// signedInServerURL 是登录着的 server 地址,未登录为空串。
func signedInServerURL(ctx context.Context) (string, error) {
	row, err := server_state_repo.ServerState().Get(ctx)
	if err != nil || row == nil || !row.IsLoggedIn() {
		return "", err
	}
	return strings.TrimRight(strings.TrimSpace(row.ServerURL), "/"), nil
}

// ModelCatalogBoot 换上本机存下的模型资料并开始按时取,由 app.go.startup 调用;不等网络。
func ModelCatalogBoot(ctx context.Context) {
	if s := model_catalog_svc.Default(); s != nil {
		s.Start(ctx)
	}
}

// ModelCatalogShutdown 停掉按时取。
func ModelCatalogShutdown() {
	if s := model_catalog_svc.Default(); s != nil {
		s.Stop()
	}
}
