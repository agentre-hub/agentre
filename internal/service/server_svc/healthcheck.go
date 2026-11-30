package server_svc

import (
	"context"
	"errors"
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// HealthzResponse 与 hub /v1/healthz 的 data 字段对齐。
// version 是产品版本，与同步契约版本是两回事；后者只认 sync_version。
type HealthzResponse struct {
	Status      string `json:"status"`
	DBPing      bool   `json:"db_ping"`
	Redis       bool   `json:"redis"`
	Version     string `json:"version"`
	SyncVersion string `json:"sync_version"`
}

func (c *serverClient) health(ctx context.Context) (*HealthzResponse, error) {
	var env envelope[HealthzResponse]
	status, err := c.do(ctx, http.MethodGet, "/v1/healthz", nil, &env)
	if err != nil {
		// healthcheck cares about reachability, not the specific HTTP shape:
		// any error (network failure, non-2xx, malformed body) means "the URL
		// the user pasted is not a healthy Hub."
		return nil, ErrServerUnreachable
	}
	// 没有 status 的 200 不是 healthz（登录页、代理自己的 JSON），不能当成「没报告版本」。
	if status != http.StatusOK || env.Code != 0 || env.Data.Status == "" {
		return nil, ErrServerUnreachable
	}
	return &env.Data, nil
}

// applyHealthzVersion 把 healthz 的同步契约版本落到这一条连接上。一致就清掉暂停；
// 不同（包括健康应答里没有报告）就是版本不一致。
func (c *serverClient) applyHealthzVersion(data *HealthzResponse) error {
	if err := syncwire.CheckVersion(data.SyncVersion, syncwire.ContractVersion); err != nil {
		var mismatchErr *syncwire.VersionMismatchError
		if errors.As(err, &mismatchErr) {
			c.setVersionMismatch(&mismatchErr.VersionMismatch)
		}
		return err
	}
	c.clearVersionMismatch()
	return nil
}

// Healthcheck 对 GET /v1/healthz 做一次握手（登录前校验 URL 用）。版本必须一致，
// 否则返回带两端版本的错误。
func (c *serverClient) Healthcheck(ctx context.Context) (string, error) {
	data, err := c.health(ctx)
	if err != nil {
		return "", err
	}
	if err := c.applyHealthzVersion(data); err != nil {
		return "", err
	}
	return data.Version, nil
}

// checkSyncVersion 是已登录后的恢复检查：一致返回 nil，不同返回最新版本；够不着 /
// 非 200 / 错误信封是网络错误（返回 err），暂停状态与上一次已知版本原样保留。
func (c *serverClient) checkSyncVersion(ctx context.Context) (*syncwire.VersionMismatch, error) {
	data, err := c.health(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.applyHealthzVersion(data); err != nil {
		var mismatch *syncwire.VersionMismatchError
		if errors.As(err, &mismatch) {
			return &mismatch.VersionMismatch, nil
		}
		return nil, err
	}
	return nil, nil
}
