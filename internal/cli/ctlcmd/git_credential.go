package ctlcmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/agrctlcred"
	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
)

const (
	//nolint:gosec // G101: 这是 HTTP 路由路径常量，不是凭据明文
	gitCredentialGatewayPath = "/ctl/v1/git-credential"
	gitCredentialUsername    = "agentre"
)

// gitCredentialTimeout 限制单次换取凭据的超时（≤ 5 秒），确保 Codex 等沙箱阻断回环时快速失败。
var gitCredentialTimeout = 4 * time.Second

type gitCredentialRequest struct {
	protocol string
	host     string
	path     string
}

type gatewayGitCredentialResponse struct {
	ServerURL string `json:"server_url"`
	// PublicURLs 是 server 自己上报的公开源站（如托管仓库地址的 scheme://host），
	// 与登录时填的地址不同时（IP 别名、内网域名）也允许凭据按精确源站匹配。
	PublicURLs []string `json:"public_urls"`
	Username   string   `json:"username"`
	Password   string   `json:"password"`
	ExpiresAt  int64    `json:"expires_at"`
}

func runGitCredential(args []string, s *sys) error {
	if len(args) == 0 {
		return usageErrorf("usage: agrctl git-credential <get|store|erase>")
	}
	switch args[0] {
	case "store", "erase":
		// 短期凭据绝不落盘缓存，store / erase 均为空操作。
		return nil
	case "get":
		return runGitCredentialGet(s)
	default:
		return usageErrorf("unknown git-credential action %q (expected get, store, or erase)", args[0])
	}
}

func runGitCredentialGet(s *sys) error {
	req, err := parseGitCredentialStdin(s.stdin)
	if err != nil {
		return err
	}
	// 只应答 http/https 且路径在 /git/ 之下的请求；其它请求静默退出 0 让 git 继续尝试其它 helper。
	if !isHostedGitPath(req.protocol, req.host, req.path) {
		return nil
	}

	// 1. 会话内：通过会话网关（桌面端 ctl_svc 或 agentred ctlProxy）换取短期凭据，绝不接触设备令牌。
	if envSet(s, "AGENTRE_CTL_ENDPOINT") || envSet(s, "AGENTRE_CTL_TOKEN") {
		ep, err := ctlclient.Resolve("", "", s.lookupEnv)
		if err != nil {
			return fmt.Errorf("git-credential: invalid session gateway environment: %w", err)
		}
		return fetchAndEmitFromGateway(s, ep, req, "session gateway")
	}

	// 2. 显式个人令牌（需具备 git:read / git:write 范围）。
	if tok, ok := s.lookupEnv("AGENTRE_TOKEN"); ok && strings.TrimSpace(tok) != "" {
		serverURL := personalTokenServer(s)
		if !sameOrigin(req.protocol, req.host, serverURL) {
			return nil
		}
		return emitGitCredential(s.stdout, gitCredentialUsername, strings.TrimSpace(tok))
	}

	// 3. 会话外：本机桌面握手文件。
	if ep, err := ctlclient.ResolveDesktop(); err == nil {
		return fetchAndEmitFromGateway(s, ep, req, "local desktop")
	}

	// 4. 若存在 agrctl login 的 CLI 设备凭据：CLI 设备令牌不能用于 git 鉴权，绝不泄露给 git。
	if dir, err := paths.AppDataDir(); err == nil {
		if c, lerr := agrctlcred.Load(dir); lerr == nil && c != nil && strings.TrimSpace(c.ServerURL) != "" {
			if !sameOrigin(req.protocol, req.host, c.ServerURL) {
				return nil
			}
			return errors.New("git-credential: agrctl login cannot authenticate git directly; start Agentre desktop or set AGENTRE_TOKEN with git scopes")
		}
	}

	return errors.New("git-credential: no running Agentre desktop, session gateway, or AGENTRE_TOKEN available")
}

func parseGitCredentialStdin(r io.Reader) (gitCredentialRequest, error) {
	var (
		req    gitCredentialRequest
		rawURL string
	)
	if r == nil {
		return req, nil
	}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "protocol":
			req.protocol = strings.ToLower(strings.TrimSpace(v))
		case "host":
			req.host = strings.TrimSpace(v)
		case "path":
			req.path = strings.TrimSpace(v)
		case "url":
			rawURL = strings.TrimSpace(v)
		}
	}
	if err := sc.Err(); err != nil {
		return gitCredentialRequest{}, fmt.Errorf("git-credential: read stdin failed")
	}
	if rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			if req.protocol == "" {
				req.protocol = strings.ToLower(u.Scheme)
			}
			if req.host == "" {
				req.host = u.Host
			}
			if req.path == "" {
				req.path = u.Path
			}
		}
	}
	return req, nil
}

func isHostedGitPath(protocol, host, p string) bool {
	if (protocol != "http" && protocol != "https") || host == "" {
		return false
	}
	if strings.ContainsAny(host, "\r\n\x00/@") {
		return false
	}
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsAny(p, "\r\n\x00\\") {
		return false
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if !strings.HasPrefix(p, "/git/") || len(p) <= len("/git/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func sameOrigin(protocol, host, serverURL string) bool {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	wantScheme := strings.ToLower(u.Scheme)
	if strings.ToLower(protocol) != wantScheme {
		return false
	}
	reqHost, reqPort := splitHostPortDefault(host, protocol)
	srvHost, srvPort := splitHostPortDefault(u.Host, wantScheme)
	return reqHost != "" && strings.EqualFold(reqHost, srvHost) && reqPort == srvPort
}

func splitHostPortDefault(hostport, scheme string) (string, string) {
	defPort := ""
	switch strings.ToLower(scheme) {
	case "http":
		defPort = "80"
	case "https":
		defPort = "443"
	}
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		if p == "" {
			p = defPort
		}
		return strings.Trim(h, "[]"), p
	}
	return strings.Trim(hostport, "[]"), defPort
}

func fetchAndEmitFromGateway(s *sys, ep ctlclient.Endpoint, req gitCredentialRequest, source string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitCredentialTimeout)
	defer cancel()

	endpoint := strings.TrimRight(strings.TrimSpace(ep.Base), "/") + gitCredentialGatewayPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return fmt.Errorf("git-credential: invalid %s endpoint", source)
	}
	httpReq.Header.Set("Authorization", "Bearer "+ep.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	cli := &http.Client{Timeout: gitCredentialTimeout}
	resp, err := cli.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			return fmt.Errorf("git-credential: timed out contacting %s (loopback may be blocked by sandbox)", source)
		}
		return fmt.Errorf("git-credential: cannot reach %s (loopback may be blocked or desktop is not running)", source)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return fmt.Errorf("git-credential: failed reading response from %s", source)
	}
	if resp.StatusCode != http.StatusOK {
		msg := extractGatewayErrMessage(raw)
		if msg != "" {
			return fmt.Errorf("git-credential: %s rejected request (%d): %s", source, resp.StatusCode, msg)
		}
		return fmt.Errorf("git-credential: %s rejected request (%d)", source, resp.StatusCode)
	}
	var cred gatewayGitCredentialResponse
	if err := json.Unmarshal(raw, &cred); err != nil || cred.ServerURL == "" || cred.Password == "" {
		return fmt.Errorf("git-credential: invalid credential response from %s", source)
	}
	// 严格校验源站：只认登录源站或 server 上报的公开源站，永不对其它站（含重定向目标）吐出凭据。
	if !credentialMatchesOrigin(req, cred.ServerURL, cred.PublicURLs) {
		return nil
	}
	username := cred.Username
	if username == "" {
		username = gitCredentialUsername
	}
	return emitGitCredential(s.stdout, username, cred.Password)
}

func credentialMatchesOrigin(req gitCredentialRequest, loginURL string, publicURLs []string) bool {
	if sameOrigin(req.protocol, req.host, loginURL) {
		return true
	}
	for _, publicURL := range publicURLs {
		if sameOrigin(req.protocol, req.host, publicURL) {
			return true
		}
	}
	return false
}

func extractGatewayErrMessage(raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil {
		return strings.TrimSpace(e.Error)
	}
	return ""
}

func emitGitCredential(w io.Writer, username, password string) error {
	if strings.ContainsAny(username, "\r\n\x00") || strings.ContainsAny(password, "\r\n\x00") {
		return errors.New("git-credential: invalid control characters in credential")
	}
	_, err := fmt.Fprintf(w, "username=%s\npassword=%s\n", username, password)
	return err
}
