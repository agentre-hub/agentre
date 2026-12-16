package server_svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

// AttachmentClient 是审阅附件二进制上传/下载的窄接口，本包的 ServerSvc 实现满足它。
//
// 刻意不并进 ServerSvc（与 DeviceFactsReporter 同理）：避免改动别的包里手写的
// ServerSvc 测试替身，消费方 attachment_svc 只需这一张小接口，由 bootstrap 装配。
type AttachmentClient interface {
	// PutAttachment 以原始字节把内容上传到 PUT /v1/attachments/:sha256。
	// 需要 io.ReadSeeker 以便遇到 401 刷新令牌后把流倒回起点重试。
	PutAttachment(ctx context.Context, sha256Hex string, body io.ReadSeeker, size int64) error
	// GetAttachment 流式下载 GET /v1/attachments/:sha256，返回响应体与服务端声明的长度
	// （未知时为 -1）。调用方负责关闭返回的 ReadCloser。
	GetAttachment(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)
}

// PutAttachment 上传一份附件字节到账号 server（C5：PUT /v1/attachments/:sha256）。
// 未登录时直接返回 ErrNotLoggedIn，不发任何网络请求；413 / 507 分别映射到
// ErrAttachmentTooLarge / ErrAttachmentQuotaExceeded。
func (s *service) PutAttachment(ctx context.Context, sha256Hex string, body io.ReadSeeker, size int64) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	if body == nil || size < 0 {
		return fmt.Errorf("server: invalid attachment upload body or size")
	}
	hash := strings.ToLower(strings.TrimSpace(sha256Hex))
	path := "/v1/attachments/" + url.PathEscape(hash)

	return s.withAuth(ctx, func(ctx context.Context) error {
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("server: rewind attachment body: %w", err)
		}
		// NopCloser：传输层发完会关掉 io.Closer 请求体，调用方的 *os.File 被关了 401 后就倒不回去。
		return s.getClient().putAttachmentRaw(ctx, path, io.NopCloser(body), size)
	})
}

// GetAttachment 从账号 server 流式下载一份附件（C5：GET /v1/attachments/:sha256）。
// 未登录时直接返回 ErrNotLoggedIn；404 / 507 分别映射到 ErrAttachmentNotFound /
// ErrAttachmentQuotaExceeded。
func (s *service) GetAttachment(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, 0, err
	}
	hash := strings.ToLower(strings.TrimSpace(sha256Hex))
	path := "/v1/attachments/" + url.PathEscape(hash)

	var (
		rc   io.ReadCloser
		size int64
	)
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var doErr error
		rc, size, doErr = s.getClient().getAttachmentRaw(ctx, path)
		return doErr
	})
	if err != nil {
		return nil, 0, err
	}
	return rc, size, nil
}

// attachmentHTTPClient 返回用于大附件流式传输的 http.Client：复用底层 Transport 但不设
// 15 秒总超时，以免 25 MiB 传输在慢速网络下被客户端强行截断；生命周期由调用方 ctx 控制。
func (c *serverClient) attachmentHTTPClient() *http.Client {
	return &http.Client{Transport: c.http.Transport}
}

func (c *serverClient) putAttachmentRaw(ctx context.Context, path string, body io.Reader, size int64) error {
	started := time.Now()
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	if tok := c.AccessToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.attachmentHTTPClient().Do(req)
	if err != nil {
		if isUnreachableErr(err) {
			return ErrServerUnreachable
		}
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if mapped := mapAttachmentHTTPStatus(resp.StatusCode); mapped != nil {
		return mapped
	}
	logger.Ctx(ctx).Debug("server_svc.serverClient.putAttachmentRaw: upload completed",
		zap.Int("statusCode", resp.StatusCode), zap.Int64("size", size),
		zap.Duration("duration", time.Since(started)))
	return nil
}

func (c *serverClient) getAttachmentRaw(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	if tok := c.AccessToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.attachmentHTTPClient().Do(req)
	if err != nil {
		if isUnreachableErr(err) {
			return nil, 0, ErrServerUnreachable
		}
		return nil, 0, err
	}
	if mapped := mapAttachmentHTTPStatus(resp.StatusCode); mapped != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, 0, mapped
	}
	return resp.Body, resp.ContentLength, nil
}

func mapAttachmentHTTPStatus(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		// 保留 *httpErr(401)，让 withAuth 识别并刷新令牌重试一次。
		return &httpErr{status: status, body: http.StatusText(status)}
	case status == http.StatusNotFound:
		return ErrAttachmentNotFound
	case status == http.StatusRequestEntityTooLarge:
		return ErrAttachmentTooLarge
	case status == http.StatusInsufficientStorage:
		return ErrAttachmentQuotaExceeded
	default:
		return &httpErr{status: status, body: http.StatusText(status)}
	}
}

func isUnreachableErr(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) ||
		strings.Contains(err.Error(), "connection refused") ||
		strings.Contains(err.Error(), "no such host") ||
		strings.Contains(err.Error(), "EOF")
}
