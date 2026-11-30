// Package devicefactsreport 把 agentred 的设备情况交给账号 server(规格「设备情况
// 上报」)。只做 HTTP:什么时候报、报哪一份由 devicefacts.Reporter 决定。
package devicefactsreport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultTimeout   = 15 * time.Second
	maxResponseBytes = 64 << 10
)

// ErrNotLoggedIn 是未登录账号的 agentred:它不上报,只供已配对桌面端直读。
var ErrNotLoggedIn = errors.New("device facts report skipped: daemon is not logged in")

// HTTPDoer 是 HTTP 接缝。
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Uploader 用 daemon 自己的设备凭据把情况 POST 到 syncwire.PathDeviceFacts。
type Uploader struct {
	LoggedIn    func() bool
	ServerURL   func() string
	AccessToken func() string
	// HTTP 为 nil 时用一个带超时的默认客户端。
	HTTP HTTPDoer
	// Gate 是与引擎快照、租约共用的同步契约版本状态;nil 时这一次单独用一份。
	Gate *syncgate.Gate
	// CollectedIn 交回要报的这份情况是在哪一段采集的(syncgate.Gate.Epoch):之后换了账号
	// 连接或暂停过就不再交上去,等下一次重新采集。nil 表示不核对。
	CollectedIn func() uint64
}

// Upload 上报一份情况。未登录不发请求;非 2xx 或业务码非 0 都是错误(server 还没有
// 这个端点时就是一个 404),由调用方在下一次触发时重试。版本不一致时返回
// *syncwire.VersionMismatchError;已经暂停时不发请求。
func (u Uploader) Upload(ctx context.Context, report *syncwire.DeviceFactsReport) error {
	if u.LoggedIn == nil || !u.LoggedIn() {
		return ErrNotLoggedIn
	}
	gate := u.Gate
	if gate == nil {
		gate = syncgate.New(nil)
	}
	request, err := gate.Begin()
	if err != nil {
		return err
	}
	if u.CollectedIn != nil && u.CollectedIn() != request.Epoch() {
		return syncgate.ErrSuperseded
	}
	baseURL, token := "", ""
	if u.ServerURL != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(u.ServerURL()), "/")
	}
	if u.AccessToken != nil {
		token = strings.TrimSpace(u.AccessToken())
	}
	if baseURL == "" || token == "" {
		return errors.New("device facts report unavailable: account endpoint or credential missing")
	}
	// 取地址与凭据的这段时间里换过连接的话，它们可能已经是新账号的：段没变，才是同一个。
	if gate.Epoch() != request.Epoch() {
		return syncgate.ErrSuperseded
	}
	body, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode device facts: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+syncwire.PathDeviceFacts, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build device facts request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := u.HTTP
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	resp, err := gate.Do(client, request, req, maxResponseBytes)
	if err != nil {
		return fmt.Errorf("device facts request: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("device facts endpoint returned %s", resp.Status)
	}
	var envelope struct {
		Code int `json:"code"`
	}
	if len(bytes.TrimSpace(resp.Body)) > 0 {
		if err := json.Unmarshal(resp.Body, &envelope); err != nil {
			return fmt.Errorf("parse device facts response: %w", err)
		}
	}
	if envelope.Code != 0 {
		return fmt.Errorf("device facts report rejected with code %d", envelope.Code)
	}
	// 应答到的时候换了账号连接或暂停过,就不算报成功:Reporter 的「上次成功上报」不能
	// 沿用到新的连接上。
	_, err = gate.Commit(ctx, request, func(uint64) error { return nil })
	return err
}
