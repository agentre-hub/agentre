package server_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是带界面插件的端点（契约见 pkg/syncwire/plugin_ui.go）：只做 HTTP、编解码与错误分类。

const (
	// pluginUIRequestTimeout 是预览、安装与启用的时限：server 从来源取文件最多用两分钟
	// （含排队），这里比它长，等得到它自己给出的原因。
	pluginUIRequestTimeout = 150 * time.Second
	// pluginFileTimeout 是取一个界面文件（最大 10 MB）的时限。
	pluginFileTimeout = 2 * time.Minute
)

// ErrPluginFileNotFound 表示账号里没有启用中的插件引用这个哈希。
var ErrPluginFileNotFound = errors.New("server: plugin UI file not found")

// PluginUIError 是 server 按业务码拒绝的一次插件请求。它不带 server 的原文：那里面可能有
// 内部地址，界面按码自己说明原因。
type PluginUIError struct {
	Code int
	// Problem 指出清单里不合法的那一项，只在 CodePluginManifestInvalid 时有。
	Problem *syncwire.PluginManifestProblem
}

func (e *PluginUIError) Error() string {
	return fmt.Sprintf("server: plugin request refused with code %d", e.Code)
}

// PluginUIClient 是带界面插件的 server 端点，本包的 ServerSvc 实现满足它。撞上占用者不是错误，
// 随结果的 Conflicts 返回。未登录时一律交回 ErrNotLoggedIn，不发请求。
type PluginUIClient interface {
	PreviewPlugin(ctx context.Context, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error)
	InstallPlugin(ctx context.Context, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error)
	EnablePlugin(ctx context.Context, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error)
	// GetPluginFile 取一个界面文件的原文；超过 maxBytes 时出错。内容与哈希是否相符由调用方核对。
	GetPluginFile(ctx context.Context, sha256Hex string, maxBytes int64) ([]byte, error)
}

// IsUnreachable 报告一个错误是不是「server 此刻够不着」：连不上、5xx，或凭据一时续不上。
func IsUnreachable(err error) bool {
	return transientOutage(err) || errors.Is(err, ErrRefreshFailed)
}

func (s *service) PreviewPlugin(ctx context.Context, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	return postPluginUI[syncwire.PluginPreview](ctx, s, syncwire.PathPluginPreview, req)
}

func (s *service) InstallPlugin(ctx context.Context, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error) {
	return postPluginUI[syncwire.PluginInstallResult](ctx, s, syncwire.PathPluginInstall, req)
}

func (s *service) EnablePlugin(ctx context.Context, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error) {
	return postPluginUI[syncwire.PluginEnableResult](ctx, s, syncwire.PathPluginEnable, req)
}

func postPluginUI[T any](ctx context.Context, s *service, path string, req any) (*T, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pluginUIRequestTimeout)
	defer cancel()
	var out *T
	err := s.withAuth(ctx, func(ctx context.Context) error {
		client := s.getClient()
		var env envelope[json.RawMessage]
		status, doErr := client.doRequest(ctx, client.untimedHTTPClient(), http.MethodPost, path, req, &env, true)
		if status == http.StatusUnauthorized || status >= http.StatusInternalServerError {
			return doErr
		}
		if env.Code != 0 {
			refused := &PluginUIError{Code: env.Code}
			var problem syncwire.PluginManifestProblem
			if env.Code == syncwire.CodePluginManifestInvalid && json.Unmarshal(env.Data, &problem) == nil {
				refused.Problem = &problem
			}
			return refused
		}
		if doErr != nil {
			return doErr
		}
		out = new(T)
		return json.Unmarshal(env.Data, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) GetPluginFile(ctx context.Context, sha256Hex string, maxBytes int64) ([]byte, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pluginFileTimeout)
	defer cancel()
	var out []byte
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.getClient().getPluginFile(ctx, syncwire.PluginFilePath(sha256Hex), maxBytes)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *serverClient) getPluginFile(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	if mismatch := c.VersionMismatch(); mismatch != nil {
		return nil, &syncwire.VersionMismatchError{VersionMismatch: *mismatch}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
	if tok := c.AccessToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.untimedHTTPClient().Do(req)
	if err != nil {
		if isUnreachableErr(err) {
			return nil, ErrServerUnreachable
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrPluginFileNotFound
	case http.StatusUpgradeRequired:
		return nil, c.upgradeRequired(resp.Body)
	default:
		return nil, &httpErr{status: resp.StatusCode, body: http.StatusText(resp.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if isUnreachableErr(err) {
			return nil, ErrServerUnreachable
		}
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("server: plugin UI file exceeds %d bytes", maxBytes)
	}
	return data, nil
}
