package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/gitorigin"
)

const (
	//nolint:gosec // G101: 这是 HTTP 路由路径常量，不是凭据明文
	ctlGitCredentialPath = "/ctl/v1/git-credential"
	//nolint:gosec // G101: 这是服务端 HTTP 路由路径常量，不是凭据明文
	serverGitCredentialPath = "/v1/git/credentials"
	serverGitReposPath      = "/v1/git/repos"
)

// gitCredentialResponse 是 /ctl/v1/git-credential 的窄响应体。
//
// 安全边界：该凭据在 1 小时内可用于向当前账号的托管仓库执行 git push / fetch；
// 本路由仅面向本机已登记的存活会话，绝不暴露设备令牌或任何其它账号凭据，也绝不记进日志。
type gitCredentialResponse struct {
	ServerURL string `json:"server_url"`
	// PublicURLs 是托管仓库地址的 scheme://host（server 的公开地址可能与 agentred 登录的地址不同），
	// 与桌面端网关同一口径；查不到时省略。
	PublicURLs []string `json:"public_urls,omitempty"`
	Username   string   `json:"username"`
	Password   string   `json:"password"`
	ExpiresAt  int64    `json:"expires_at"`
}

// gitCredentialRepoListTimeout 限制顺带查托管仓库公开源站的时间：凭据助手整体只有 4 秒。
const gitCredentialRepoListTimeout = 1500 * time.Millisecond

// hostedRepoPublicOrigins 用设备凭据读 GET /v1/git/repos，取托管仓库地址的公开源站；
// 任何失败都只是不带源站，不影响已签好的凭据。
func hostedRepoPublicOrigins(ctx context.Context, srv CtlServerPort) []string {
	ctx, cancel := context.WithTimeout(ctx, gitCredentialRepoListTimeout)
	defer cancel()
	status, raw, err := srv.Get(ctx, serverGitReposPath)
	if err != nil || status < 200 || status >= 300 {
		return nil
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				URL string `json:"url"`
			} `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Code != 0 {
		return nil
	}
	urls := make([]string, 0, len(env.Data.Items))
	for _, it := range env.Data.Items {
		urls = append(urls, it.URL)
	}
	return gitorigin.PublicOrigins(urls)
}

// MintGitCredentialUsingServer 用 agentred 自己的设备 Bearer 向账号服务端换取 1 小时有效的短期
// git 凭据（POST /v1/git/credentials），返回 (username, password, expiresAt)。
// 绝不记录密码明文，也绝不把响应原文拼入错误文本。
func MintGitCredentialUsingServer(ctx context.Context, srv CtlServerPort) (username, password string, expiresAt int64, err error) {
	if srv == nil {
		return "", "", 0, ErrCtlServerUnavailable
	}
	status, raw, err := srv.Post(ctx, serverGitCredentialPath, []byte("{}"))
	if err != nil {
		return "", "", 0, err
	}
	if status < 200 || status >= 300 {
		return "", "", 0, &gitCredHTTPStatusError{status: status}
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Username  string `json:"username"`
			Password  string `json:"password"`
			ExpiresAt int64  `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Code != 0 || env.Data.Password == "" {
		return "", "", 0, errInvalidGitCredResponse
	}
	return env.Data.Username, env.Data.Password, env.Data.ExpiresAt, nil
}

type gitCredHTTPStatusError struct{ status int }

func (e *gitCredHTTPStatusError) Error() string {
	return http.StatusText(e.status)
}

var errInvalidGitCredResponse = &gitCredHTTPStatusError{status: http.StatusBadGateway}

func (p *ctlProxy) serveConsoleGitCredential(w http.ResponseWriter, r *http.Request) {
	var serverURL string
	if p.deps.Relay.ServerURL != nil {
		serverURL = strings.TrimRight(strings.TrimSpace(p.deps.Relay.ServerURL()), "/")
	}
	if serverURL == "" || p.deps.Server == nil {
		writeCtlErr(w, http.StatusServiceUnavailable, "agentred is not signed in to an Agentre account")
		return
	}
	username, password, expiresAt, err := MintGitCredentialUsingServer(r.Context(), p.deps.Server)
	if err != nil {
		if isCtlServerUnavailable(err) {
			writeCtlErr(w, http.StatusServiceUnavailable, "agentred is not signed in to an Agentre account")
			return
		}
		// 仅记录状态码与错误分类，绝不记录令牌、响应正文或 URL userinfo。
		var statusCode int
		var stErr *gitCredHTTPStatusError
		if errors.As(err, &stErr) {
			statusCode = stErr.status
		}
		logger.Ctx(r.Context()).Warn("handlers.ctlProxy.serveConsoleGitCredential: mint git credential failed",
			zap.Int("statusCode", statusCode), zap.Bool("invalidResponse", errors.Is(err, errInvalidGitCredResponse)))
		writeCtlErr(w, http.StatusBadGateway, "failed to obtain git credential")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(gitCredentialResponse{
		ServerURL:  serverURL,
		PublicURLs: hostedRepoPublicOrigins(r.Context(), p.deps.Server),
		Username:   username,
		Password:   password,
		ExpiresAt:  expiresAt,
	})
}
