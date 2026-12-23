package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// modelCatalogResponseLimit 是一份模型资料应答的读取上限,远大于实际大小。
const modelCatalogResponseLimit = 4 << 20

// newModelCatalogSyncer 装配取模型资料的服务:用这台 daemon 的账号凭据取,存在数据目录,
// 换进本进程的 llmcatalog。
func (d *Daemon) newModelCatalogSyncer() *model_catalog_svc.Syncer {
	return model_catalog_svc.New(model_catalog_svc.Options{
		Server: d.signedInServerURL,
		Fetch:  d.fetchModelCatalog,
		Store:  model_catalog_svc.NewFileStore(filepath.Join(d.opts.DataDir, model_catalog_svc.FileName)),
		Apply:  llmcatalog.Default().Replace,
	})
}

// signedInServerURL 是这台 daemon 归属账号所在的 server,未登录为空。只读内存里的状态:
// relayServerURL 会从盘上采纳登录并回调账号观察者,不能在取资料服务的锁里调。
func (d *Daemon) signedInServerURL(context.Context) (string, error) {
	snap := d.state.Snapshot()
	if snap.AccountID == "" {
		return "", nil
	}
	own := snap.AccountServerURL
	if d.opts.AccountServerURL != "" {
		own = d.opts.AccountServerURL
	}
	return strings.TrimRight(strings.TrimSpace(own), "/"), nil
}

// fetchModelCatalog 读 syncwire.PathModelCatalog。凭据被拒(401)时走单飞刷新再试一次。
func (d *Daemon) fetchModelCatalog(ctx context.Context, revision string) (json.RawMessage, error) {
	data, status, err := d.getModelCatalog(ctx, revision)
	if status == http.StatusUnauthorized {
		if err := d.credRefresher.refreshNow(ctx); err != nil {
			return nil, fmt.Errorf("refresh account credential: %w", err)
		}
		data, _, err = d.getModelCatalog(ctx, revision)
		return data, err
	}
	return data, err
}

func (d *Daemon) getModelCatalog(ctx context.Context, revision string) (json.RawMessage, int, error) {
	// 凭条要在取地址与凭据之前拿(见 syncgate.Request)。版本暂停时这里直接返回。
	request, err := d.syncGate.Begin()
	if err != nil {
		return nil, 0, err
	}
	server, _ := d.signedInServerURL(ctx)
	token := d.currentAccessToken()
	if server == "" {
		return nil, 0, fmt.Errorf("model catalog: not logged in")
	}
	endpoint := server + syncwire.PathModelCatalog
	if revision != "" {
		endpoint += "?" + url.Values{syncwire.ModelCatalogRevisionParam: {revision}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build model catalog request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := d.syncGate.Do(&http.Client{Timeout: 15 * time.Second}, request, req, modelCatalogResponseLimit)
	if err != nil {
		return nil, 0, fmt.Errorf("model catalog request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("model catalog endpoint returned %s", resp.Status)
	}
	var envelope struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &envelope); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("parse model catalog response: %w", err)
	}
	if envelope.Code != 0 {
		return nil, resp.StatusCode, fmt.Errorf("model catalog rejected with code %d", envelope.Code)
	}
	return envelope.Data, resp.StatusCode, nil
}
