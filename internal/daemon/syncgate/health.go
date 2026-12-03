package syncgate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	healthPath         = "/v1/healthz"
	maxHealthBodyBytes = 64 << 10
)

// CheckServer 用 healthz 核对 server 的同步契约版本：相同返回 nil，不同或没有报告返回
// *syncwire.VersionMismatchError。判法与桌面端相同（server_svc 的 health）：够不着、不是
// 200、错误信封、没有 status 的 200（登录页、代理自己的 JSON）都是 server 的问题，不是版本
// 不一致。这个请求不带凭据，也不带版本头。
func CheckServer(ctx context.Context, client HTTPDoer, baseURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+healthPath, nil)
	if err != nil {
		return fmt.Errorf("build health check: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("account server unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("account server health check returned %s", resp.Status)
	}
	var envelope struct {
		Code int                        `json:"code"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxHealthBodyBytes)).Decode(&envelope); err != nil {
		return fmt.Errorf("account server health check is unreadable: %w", err)
	}
	var status, version string
	if raw, ok := envelope.Data["status"]; ok {
		if err := json.Unmarshal(raw, &status); err != nil {
			return fmt.Errorf("account server health check is unreadable: %w", err)
		}
	}
	if raw, ok := envelope.Data[syncwire.HealthzVersionField]; ok {
		if err := json.Unmarshal(raw, &version); err != nil {
			return fmt.Errorf("account server health check is unreadable: %w", err)
		}
	}
	if envelope.Code != 0 || status == "" {
		return errors.New("account server is not healthy")
	}
	return syncwire.CheckVersion(version, syncwire.ContractVersion)
}
