package ctl_svc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// GitCredential 是 /ctl/v1/git-credential 返回给 agrctl git-credential 的短期凭据。
//
// 安全边界：该凭据在 1 小时内可用于向当前账号的托管仓库执行 git push / fetch，
// 绝不包含设备令牌或账号刷新令牌；本端点仅对本机握手调用与当前账号的存活会话开放，
// 且返回值绝不记录进日志或错误文案。
type GitCredential struct {
	ServerURL string `json:"server_url"`
	// PublicURLs 是 server 自己上报的公开源站（来自托管仓库地址的 scheme://host），
	// 供凭据助手在登录地址与 server 公开地址不同时仍按精确源站匹配。
	PublicURLs []string `json:"public_urls,omitempty"`
	Username   string   `json:"username"`
	Password   string   `json:"password"`
	ExpiresAt  int64    `json:"expires_at"`
}

// GitCredentialMinter 为桌面端 ctl 网关换取仅限 /git/* 的短期凭据（DIP）。
type GitCredentialMinter interface {
	MintGitCredential(ctx context.Context) (*GitCredential, error)
}

// gitCredentialSource 是生产换取器实际需要的 server_svc 能力：换凭据与读 server 上报的
// 托管仓库地址（用来得知 server 的公开源站）。
type gitCredentialSource interface {
	MintGitCredentials(ctx context.Context) (*server_svc.GitCredential, error)
	ListGitRepos(ctx context.Context) ([]server_svc.GitRepoInfo, error)
}

type serverGitCredentialMinter struct{}

// ServerGitCredentialMinter 返回面向 server_svc.Server() 的生产实现。
func ServerGitCredentialMinter() GitCredentialMinter { return serverGitCredentialMinter{} }

func (serverGitCredentialMinter) MintGitCredential(ctx context.Context) (*GitCredential, error) {
	srv := server_svc.Server()
	if srv == nil {
		return nil, server_svc.ErrNotLoggedIn
	}
	st, err := srv.GetState(ctx)
	if err != nil {
		return nil, err
	}
	if st == nil || !st.IsLoggedIn() || strings.TrimSpace(st.ServerURL) == "" {
		return nil, server_svc.ErrNotLoggedIn
	}
	src, ok := srv.(gitCredentialSource)
	if !ok {
		return nil, server_svc.ErrNotLoggedIn
	}
	cred, err := src.MintGitCredentials(ctx)
	if err != nil {
		return nil, err
	}
	var publicURLs []string
	if repos, listErr := src.ListGitRepos(ctx); listErr == nil {
		publicURLs = hostedRepoPublicOrigins(repos)
	}
	return &GitCredential{
		ServerURL:  strings.TrimRight(strings.TrimSpace(st.ServerURL), "/"),
		PublicURLs: publicURLs,
		Username:   cred.Username,
		Password:   cred.Password,
		ExpiresAt:  cred.ExpiresAt,
	}, nil
}

// hostedRepoPublicOrigins 从 server 返回的托管仓库地址提取 scheme://host 源站（去重）。
// 相对地址（server 未配 public_url）不产生源站，绝不凭空构造地址。
func hostedRepoPublicOrigins(repos []server_svc.GitRepoInfo) []string {
	seen := make(map[string]struct{}, len(repos))
	out := make([]string, 0, len(repos))
	for _, repo := range repos {
		u, err := url.Parse(strings.TrimSpace(repo.URL))
		if err != nil || u.Host == "" {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}
		origin := scheme + "://" + u.Host
		key := strings.ToLower(origin)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, origin)
	}
	return out
}

// serveGitCredential 向已鉴权的握手或存活会话返回短期 git 凭据（仅用于 /git/*，1 小时内可 push 当前账号仓库）。
// 绝不返回设备令牌或其它账号信息，也绝不把底层错误原文透回调用方。
func (h *ctlHandler) serveGitCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "git-credential requires POST")
		return
	}
	minter := h.gitCreds
	if minter == nil {
		minter = ServerGitCredentialMinter()
	}
	cred, err := minter.MintGitCredential(r.Context())
	if err != nil {
		if errors.Is(err, server_svc.ErrNotLoggedIn) {
			writeErr(w, http.StatusServiceUnavailable, "not signed in to an Agentre account")
			return
		}
		// 仅记录安全的状态/原因分类，绝不把令牌、响应正文或 URL userinfo 写入日志。
		var statusCode int
		var gitErr *server_svc.GitHostingError
		if errors.As(err, &gitErr) {
			statusCode = gitErr.Status
		}
		logger.Ctx(r.Context()).Warn("ctl_svc.ctlHandler.serveGitCredential: mint git credential failed",
			zap.Int("statusCode", statusCode), zap.Bool("unreachable", errors.Is(err, server_svc.ErrServerUnreachable)))
		writeErr(w, http.StatusBadGateway, "failed to obtain git credential")
		return
	}
	if cred == nil || cred.ServerURL == "" || cred.Password == "" {
		logger.Ctx(r.Context()).Warn("ctl_svc.ctlHandler.serveGitCredential: empty git credential returned",
			zap.Bool("hasServerUrl", cred != nil && cred.ServerURL != ""),
			zap.Bool("hasPassword", cred != nil && cred.Password != ""))
		writeErr(w, http.StatusBadGateway, "failed to obtain git credential")
		return
	}
	writeJSON(w, http.StatusOK, cred)
}
