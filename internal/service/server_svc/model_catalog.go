package server_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ModelCatalogClient 是读账号 server 模型资料的口(与 DeviceFactsReporter 同理不并进
// ServerSvc)。
type ModelCatalogClient interface {
	// FetchModelCatalog 交回应答信封里的 data 原文,revision 为空表示要整份。未登录不发
	// 请求。解析与校验归调用方(model_catalog_svc.Decode),它要看到原文才能认出未知字段。
	FetchModelCatalog(ctx context.Context, revision string) (json.RawMessage, error)
}

// FetchModelCatalog 见 ModelCatalogClient。
func (s *service) FetchModelCatalog(ctx context.Context, revision string) (json.RawMessage, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := syncwire.PathModelCatalog
	if revision != "" {
		path += "?" + url.Values{syncwire.ModelCatalogRevisionParam: {revision}}.Encode()
	}
	var out json.RawMessage
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[json.RawMessage]
		if _, doErr := s.getClient().doGated(ctx, http.MethodGet, path, nil, &env); doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: model catalog rejected with code %d", env.Code)
		}
		out = env.Data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
