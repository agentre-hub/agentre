package server_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const gitHostingNetworkTimeout = 2 * time.Minute

// GitHostingClient 是 Agentre Git 托管服务（C5）的窄 HTTP 客户端接口，本包的 ServerSvc
// 具体实现满足它。独立于 ServerSvc 以免破坏其他包中手写的 ServerSvc 测试替身。
type GitHostingClient interface {
	ListGitRepos(ctx context.Context) ([]GitRepoInfo, error)
	GitRepoHeads(ctx context.Context, projectSyncID string) (*GitHeadsResponse, error)
	GitRepoRange(ctx context.Context, projectSyncID, base, head string, direct bool) (*GitRangeResponse, error)
	GitRepoFile(ctx context.Context, projectSyncID, commit, path string) (*GitFileResponse, error)
	GitRepoMerge(ctx context.Context, projectSyncID string, req GitMergeRequest) (*GitMergeResponse, error)
	GitRepoPushUpstream(ctx context.Context, projectSyncID string, req GitPushUpstreamRequest) (*GitPushUpstreamResponse, error)
	MintGitCredentials(ctx context.Context) (*GitCredential, error)
}

// GitHostingAdminClient 是桌面端托管管理服务（启用、修改上游、手动同步、停用、删除）的窄 HTTP
// 接口，与只读/审阅向的 GitHostingClient 分离（ISP），避免影响审阅测试替身。
type GitHostingAdminClient interface {
	ListGitRepos(ctx context.Context) ([]GitRepoInfo, error)
	EnableGitRepo(ctx context.Context, projectSyncID string, req EnableGitRepoRequest) (*GitRepoInfo, error)
	SyncGitRepo(ctx context.Context, projectSyncID string) (*GitRepoInfo, error)
	DisableGitRepo(ctx context.Context, projectSyncID string) error
	DeleteGitRepo(ctx context.Context, projectSyncID string) error
	MintGitCredentials(ctx context.Context) (*GitCredential, error)
}

// EnableGitRepoRequest 对应 PUT /v1/git/repos/:project 的请求体。
// UpstreamToken 为 nil 时不发送该字段（保留服务端原令牌）；指向空串时发送 ""（清除令牌）。
type EnableGitRepoRequest struct {
	UpstreamURL   string  `json:"upstream_url"`
	UpstreamToken *string `json:"upstream_token,omitempty"`
}

// GitRepoInfo 对应 C5 GET /v1/git/repos 的单项结构。
type GitRepoInfo struct {
	ProjectSyncID     string `json:"project_sync_id"`
	URL               string `json:"url"`
	UpstreamURL       string `json:"upstream_url"`
	UpstreamTokenSet  bool   `json:"upstream_token_set"`
	DefaultBranch     string `json:"default_branch"`
	SizeBytes         int64  `json:"size_bytes"`
	QuotaBytes        int64  `json:"quota_bytes"`
	LastSyncAt        int64  `json:"last_sync_at"`
	LastSyncOK        bool   `json:"last_sync_ok"`
	LastSyncError     string `json:"last_sync_error"`
	LastSyncErrorCode string `json:"last_sync_error_code,omitempty"`
	UpstreamState     string `json:"upstream_state,omitempty"`
	Empty             bool   `json:"empty"`
	Enabled           bool   `json:"enabled"`
}

// GitHead 对应托管仓库的分支头。
type GitHead struct {
	Name    string `json:"name"`
	SHA     string `json:"sha"`
	Current bool   `json:"current"`
}

// GitHeadsResponse 对应 GET /v1/git/repos/:project/heads。
type GitHeadsResponse struct {
	Heads                []GitHead `json:"heads"`
	DefaultBase          string    `json:"default_base"`
	OriginHeads          []string  `json:"origin_heads,omitempty"`
	OriginHasDefaultBase bool      `json:"origin_has_default_base,omitempty"`
}

// GitRangeFile 对应 diff 文件清单项。
type GitRangeFile struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
	OldSize int64  `json:"old_size"`
	NewSize int64  `json:"new_size"`
}

// GitCommit 对应提交摘要。
type GitCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	At      int64  `json:"at"`
}

// GitRangeResponse 对应 GET /v1/git/repos/:project/range。
type GitRangeResponse struct {
	MergeBase string         `json:"merge_base"`
	Head      string         `json:"head"`
	BaseSHA   string         `json:"base_sha"`
	Files     []GitRangeFile `json:"files"`
	Commits   []GitCommit    `json:"commits"`
	Truncated bool           `json:"truncated"`
}

// GitFileResponse 对应 GET /v1/git/repos/:project/file。
type GitFileResponse struct {
	Content  []byte `json:"content"`
	Exists   bool   `json:"exists"`
	TooLarge bool   `json:"too_large"`
}

// GitMergeRequest 对应 POST /v1/git/repos/:project/merge 的请求体。
type GitMergeRequest struct {
	Review         string `json:"review,omitempty"`
	Base           string `json:"base"`
	Source         string `json:"source"`
	ExpectedSource string `json:"expected_source"`
	Method         string `json:"method"`
	Title          string `json:"title"`
	Body           string `json:"body,omitempty"`
}

// 托管端推回上游的结果状态。
const (
	GitUpstreamNone   = "none" // 没有配置上游，什么都没推
	GitUpstreamOK     = "ok"
	GitUpstreamFailed = "failed"
)

// GitUpstreamPush 是托管端把基线推回上游的结果；Code 取 diverged / auth_failed / network / rejected。
type GitUpstreamPush struct {
	State  string `json:"state"`
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// GitMergeResponse 对应 POST /v1/git/repos/:project/merge 的响应体；拒绝走 GitHostingError。
type GitMergeResponse struct {
	MergedSHA string          `json:"merged_sha"`
	Pushed    bool            `json:"pushed"`
	Upstream  GitUpstreamPush `json:"upstream"`
}

// GitPushUpstreamRequest 指明要推回上游的分支；Base 为空时托管端推默认分支。
type GitPushUpstreamRequest struct {
	Base string `json:"base,omitempty"`
}

// GitPushUpstreamResponse 对应 POST /v1/git/repos/:project/push-upstream。
type GitPushUpstreamResponse struct {
	Upstream GitUpstreamPush `json:"upstream"`
}

// GitCredential 对应 POST /v1/git/credentials 的短期凭据；Password 绝不进日志。
type GitCredential struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	ExpiresAt int64  `json:"expires_at"`
}

// GitHostingError 描述托管端返回的 HTTP 业务/gitkit 错误，保留状态码、gitkit 错误码、详情与冲突文件。
type GitHostingError struct {
	Status int
	Code   string
	Detail string
	Files  []string
}

func (e *GitHostingError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Detail != "" {
		return fmt.Sprintf("server git hosting (%d %s): %s", e.Status, e.Code, e.Detail)
	}
	if e.Code != "" {
		return fmt.Sprintf("server git hosting (%d %s)", e.Status, e.Code)
	}
	if e.Detail != "" {
		return fmt.Sprintf("server git hosting (%d): %s", e.Status, e.Detail)
	}
	return fmt.Sprintf("server git hosting (%d)", e.Status)
}

func (e *GitHostingError) HTTPStatus() int { return e.Status }

type gitReposListResp struct {
	Items []GitRepoInfo `json:"items"`
}

func (s *service) ListGitRepos(ctx context.Context) ([]GitRepoInfo, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	var out []GitRepoInfo
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var data gitReposListResp
		if err := s.getClient().doGitHosting(ctx, http.MethodGet, "/v1/git/repos", nil, &data, 0); err != nil {
			return err
		}
		if data.Items == nil {
			out = []GitRepoInfo{}
		} else {
			out = data.Items
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) GitRepoHeads(ctx context.Context, projectSyncID string) (*GitHeadsResponse, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/heads"
	var out GitHeadsResponse
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodGet, path, nil, &out, 0)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) GitRepoRange(ctx context.Context, projectSyncID, base, head string, direct bool) (*GitRangeResponse, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("base", base)
	q.Set("head", head)
	q.Set("direct", strconv.FormatBool(direct))
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/range?" + q.Encode()
	var out GitRangeResponse
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodGet, path, nil, &out, 0)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) GitRepoFile(ctx context.Context, projectSyncID, commit, filePath string) (*GitFileResponse, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("commit", commit)
	q.Set("path", filePath)
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/file?" + q.Encode()
	var out GitFileResponse
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodGet, path, nil, &out, 0)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) GitRepoMerge(ctx context.Context, projectSyncID string, req GitMergeRequest) (*GitMergeResponse, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/merge"
	var out GitMergeResponse
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPost, path, req, &out, gitHostingNetworkTimeout)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) GitRepoPushUpstream(ctx context.Context, projectSyncID string, req GitPushUpstreamRequest) (*GitPushUpstreamResponse, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/push-upstream"
	var out GitPushUpstreamResponse
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPost, path, req, &out, gitHostingNetworkTimeout)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) MintGitCredentials(ctx context.Context) (*GitCredential, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	var out GitCredential
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPost, "/v1/git/credentials", struct{}{}, &out, 0)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) EnableGitRepo(ctx context.Context, projectSyncID string, req EnableGitRepoRequest) (*GitRepoInfo, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID))
	var out GitRepoInfo
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPut, path, req, &out, gitHostingNetworkTimeout)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) SyncGitRepo(ctx context.Context, projectSyncID string) (*GitRepoInfo, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/sync"
	var out GitRepoInfo
	err := s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPost, path, struct{}{}, &out, gitHostingNetworkTimeout)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *service) DisableGitRepo(ctx context.Context, projectSyncID string) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID)) + "/disable"
	return s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodPost, path, struct{}{}, nil, 0)
	})
}

func (s *service) DeleteGitRepo(ctx context.Context, projectSyncID string) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	path := "/v1/git/repos/" + url.PathEscape(strings.TrimSpace(projectSyncID))
	return s.withAuth(ctx, func(ctx context.Context) error {
		return s.getClient().doGitHosting(ctx, http.MethodDelete, path, nil, nil, 0)
	})
}

// doGitHosting 发起一次受同步契约版本门控的托管 HTTP 请求，并在非 2xx 时尽量提取结构化的
// gitkit 错误体（兼容 cago 响应壳与扁平 {code, detail, files}）。
func (c *serverClient) doGitHosting(ctx context.Context, method, path string, body any, out any, timeout time.Duration) error {
	if mismatch := c.VersionMismatch(); mismatch != nil {
		return &syncwire.VersionMismatchError{VersionMismatch: *mismatch}
	}
	started := time.Now()
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return err
	}

	var reqBody io.Reader
	if body != nil {
		b, mErr := json.Marshal(body)
		if mErr != nil {
			return mErr
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), reqBody)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
	if tok := c.AccessToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	httpCli := c.http
	if timeout > 0 {
		httpCli = &http.Client{Transport: c.http.Transport, Timeout: timeout}
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		if isUnreachableErr(err) {
			return ErrServerUnreachable
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return &httpErr{status: http.StatusUnauthorized, body: http.StatusText(http.StatusUnauthorized)}
	}

	if resp.StatusCode == http.StatusUpgradeRequired {
		var env envelope[syncwire.VersionMismatch]
		if json.NewDecoder(resp.Body).Decode(&env) == nil && env.Code == syncwire.CodeVersionMismatch {
			mismatch := syncwire.VersionMismatch{
				ServerVersion: env.Data.ServerVersion,
				ClientVersion: syncwire.ContractVersion,
			}
			c.setVersionMismatch(&mismatch)
			return &syncwire.VersionMismatchError{VersionMismatch: mismatch}
		}
		return &GitHostingError{Status: resp.StatusCode, Detail: http.StatusText(resp.StatusCode)}
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 12*1024*1024))
	if readErr != nil {
		return readErr
	}

	if resp.StatusCode >= 400 {
		return parseGitHostingError(resp.StatusCode, raw)
	}

	var env envelope[json.RawMessage]
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if env.Code != 0 {
		return parseGitHostingError(resp.StatusCode, raw)
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return err
		}
	}

	// 只记录方法、无敏感查询参数的路径前缀与耗时，绝不记录凭据或文件内容。
	logger.Ctx(ctx).Debug("server_svc.serverClient.doGitHosting: request completed",
		zap.String("method", method), zap.String("path", u.Path),
		zap.Int("statusCode", resp.StatusCode), zap.Duration("duration", time.Since(started)))
	return nil
}

func parseGitHostingError(status int, raw []byte) error {
	// 1. 尝试扁平 {code: string, detail: string, files: []string}
	var flat struct {
		Code   string   `json:"code"`
		Detail string   `json:"detail"`
		Msg    string   `json:"msg"`
		Files  []string `json:"files"`
	}
	if err := json.Unmarshal(raw, &flat); err == nil && (flat.Code != "" || len(flat.Files) > 0) {
		detail := flat.Detail
		if detail == "" {
			detail = flat.Msg
		}
		return &GitHostingError{
			Status: status,
			Code:   flat.Code,
			Detail: detail,
			Files:  flat.Files,
		}
	}
	// 2. 尝试 cago envelope {code: int, msg: string, data: {code, detail, files}}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Code   string   `json:"code"`
			Detail string   `json:"detail"`
			Files  []string `json:"files"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && (env.Code != 0 || env.Msg != "" || env.Data.Code != "") {
		detail := env.Data.Detail
		if detail == "" {
			detail = env.Msg
		}
		return &GitHostingError{
			Status: status,
			Code:   env.Data.Code,
			Detail: detail,
			Files:  env.Data.Files,
		}
	}
	return &GitHostingError{
		Status: status,
		Detail: http.StatusText(status),
	}
}

// 确保 *service 满足 GitHostingClient 与 GitHostingAdminClient。
var (
	_ GitHostingClient      = (*service)(nil)
	_ GitHostingAdminClient = (*service)(nil)
)
