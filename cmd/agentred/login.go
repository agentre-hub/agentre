package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/agentre-hub/agentre/internal/daemon"
	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultLoginPollInterval = 5 * time.Second
	slowDownPollIncrement    = 5 * time.Second
)

type loginHTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type loginDeps struct {
	dataDir     func() (string, error)
	http        loginHTTPDoer
	openBrowser func(string) error
	wait        func(time.Duration) error
	platform    string
	version     string
	// hostname 提供设备列表里的显示名。取不到时按空串上报，由服务端回退到指纹
	// 缩写——一个取不到的显示名不该让整次登录失败。
	hostname func() (string, error)
	// daemonRunning 报告本机是否有 daemon 正持有 state.json（见 statefile.go）。
	daemonRunning func() bool
}

type deviceAuthorizeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
}

type deviceTokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int    `json:"refresh_expires_in"`
	DeviceID         int64  `json:"device_id"`
}

type oauthErrorResponse struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func newLoginCmd() *cobra.Command {
	return newLoginCmdWithDeps(loginDeps{
		dataDir:     paths.AgentredDataDir,
		http:        &http.Client{Timeout: 15 * time.Second},
		openBrowser: openBrowser,
		wait: func(delay time.Duration) error {
			time.Sleep(delay)
			return nil
		},
		platform:      runtime.GOOS,
		version:       daemon.BuildIdentity(),
		hostname:      os.Hostname,
		daemonRunning: daemonIsRunning,
	})
}

func newLoginCmdWithDeps(deps loginDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Log this daemon into an account through device authorization",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// 闸门放在**网络之前**：设备流一旦发起就在服务端占了一个待批准的
			// 授权，而这次登录的结果根本存不下来。
			if err := requireNoRunningDaemon(deps.daemonRunning); err != nil {
				return err
			}
			dir, err := deps.dataDir()
			if err != nil {
				return err
			}
			st, err := state.Load(dir)
			if err != nil {
				return err
			}
			if st.IsLoggedIn() {
				return fmt.Errorf("daemon is already logged in; run agentred logout before logging into another account")
			}
			serverURL, err := cmd.Flags().GetString("server")
			if err != nil {
				return err
			}
			serverURL, err = validServerURL(serverURL)
			if err != nil {
				return err
			}

			return login(cmd, deps, st, serverURL)
		},
	}
	cmd.Flags().String("server", strings.TrimSpace(os.Getenv("AGENTRED_SERVER_URL")), "account server base URL (or AGENTRED_SERVER_URL)")
	return cmd
}

func login(cmd *cobra.Command, deps loginDeps, st *state.State, serverURL string) error {
	// 版本不同(或没有报告)时,登录之后这台 daemon 也用不了账号的任何东西:在申请设备码
	// 之前就停下。
	if err := syncgate.CheckServer(cmd.Context(), deps.http, serverURL); err != nil {
		return fmt.Errorf("check account server: %w", err)
	}
	authorize := deviceAuthorizeResponse{}
	// 主机名取不到不影响登录：空串上报，服务端回退到指纹缩写。
	name := ""
	if deps.hostname != nil {
		if got, err := deps.hostname(); err == nil {
			name = got
		}
	}
	if _, err := doJSON(cmd, deps.http, http.MethodPost, serverURL+"/v1/oauth/device/authorize", "", map[string]any{
		"device_kind": "agentred",
		// 账号侧的设备指纹与 auth.pair 交给桌面端做 TOFU 的那一个是同一个东西:
		// identity.DaemonFingerprint(instance uuid)。桌面端手上只有这个形态 —— 它按本地
		// 配对行里的 DaemonFingerprint 向 server 点名中转目标(server 拿它查
		// devices.fingerprint),也按它把 LAN 与账号两个来源合并成设备面板的一行。
		// 登记裸 uuid 会让两边永远对不上:中转恒报「这台 daemon 从未登记过」,面板恒把
		// 已登录的机器标成未登录。
		"fingerprint": identity.DaemonFingerprint(st.InstanceUUID()),
		"platform":    deps.platform,
		"version":     deps.version,
		// 设备流是账号侧拿到这台机器名字的唯一途径：不带上它，设备列表里每台机器
		// 都只能叫指纹缩写。
		"name": name,
	}, &authorize); err != nil {
		return fmt.Errorf("authorize device login: %w", err)
	}
	if authorize.DeviceCode == "" || authorize.UserCode == "" || authorize.VerificationURIComplete == "" || authorize.ExpiresIn <= 0 {
		return fmt.Errorf("authorize device login: invalid response")
	}
	verificationURL, err := validHTTPURL(authorize.VerificationURIComplete)
	if err != nil {
		return fmt.Errorf("authorize device login: invalid verification URL")
	}

	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "User code: %s\n", authorize.UserCode)
	_, _ = fmt.Fprintf(out, "Open this URL to approve this daemon: %s\n", verificationURL)
	if err := deps.openBrowser(verificationURL); err != nil {
		_, _ = fmt.Fprintf(out, "Could not open a browser automatically; open the URL above manually: %v\n", err)
	}

	interval := time.Duration(authorize.Interval) * time.Second
	if interval <= 0 {
		interval = defaultLoginPollInterval
	}
	deadline := time.Now().Add(time.Duration(authorize.ExpiresIn) * time.Second)
	var token deviceTokenResponse
	for {
		if time.Now().Add(interval).After(deadline) {
			return fmt.Errorf("device authorization expired before approval")
		}
		if err := deps.wait(interval); err != nil {
			return fmt.Errorf("wait to poll device authorization: %w", err)
		}
		oauthErr, err := doJSON(cmd, deps.http, http.MethodPost, serverURL+"/v1/oauth/device/token", "", map[string]string{
			"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
			"device_code": authorize.DeviceCode,
		}, &token)
		if err != nil {
			return fmt.Errorf("poll device authorization: %w", err)
		}
		if oauthErr == nil {
			break
		}
		switch oauthErr.Code {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += slowDownPollIncrement
			continue
		case "expired_token", "access_denied", "invalid_grant":
			return fmt.Errorf("device authorization %s: %s", oauthErr.Code, oauthErr.Description)
		default:
			return fmt.Errorf("device authorization failed: %s", oauthErr.Code)
		}
	}
	if token.AccessToken == "" || token.RefreshToken == "" || token.ExpiresIn <= 0 || token.RefreshExpiresIn <= 0 {
		return fmt.Errorf("poll device authorization: invalid token response")
	}
	accountID, err := fetchAccountID(cmd, deps.http, serverURL, token.AccessToken)
	if err != nil {
		return err
	}
	now := time.Now()
	st.Login(accountID, state.AccountCredential{
		DeviceID:              token.DeviceID,
		AccessToken:           token.AccessToken,
		AccessTokenExpiresAt:  now.Add(time.Duration(token.ExpiresIn) * time.Second).Unix(),
		RefreshToken:          token.RefreshToken,
		RefreshTokenExpiresAt: now.Add(time.Duration(token.RefreshExpiresIn) * time.Second).Unix(),
	})
	st.Mutate(func(current *state.State) {
		current.AccountServerURL = serverURL
	})
	if err := st.Save(); err != nil {
		return fmt.Errorf("save account login: %w", err)
	}
	engineSnapshot := enginesnapshot.New(enginesnapshot.Options{
		State: st,
		ServerURL: func() string {
			return serverURL
		},
		AccessToken: func() string {
			return st.Snapshot().Credential.AccessToken
		},
		HTTPClient: deps.http,
	})
	// The account claim is already durable. Engine configuration is a
	// best-effort post-login refresh and must not turn a successful device
	// authorization into a failed login; relay/channel triggers retry it.
	var mismatch *syncwire.VersionMismatchError
	if err := engineSnapshot.Pull(cmd.Context()); errors.As(err, &mismatch) {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: engine snapshot could not be refreshed: %v\n", mismatch)
	} else if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning: engine snapshot could not be refreshed; the daemon will retry after it connects.")
	}
	_, _ = fmt.Fprintln(out, "Logged in. This daemon now belongs to the account.")
	return nil
}

// doJSON handles both the raw endpoint payload described by the public
// contract and cago's {data: ...} response envelope. token 非空时附加
// Authorization 头;登录那条路径按约定传空串(从不带凭据)。
func doJSON(cmd *cobra.Command, client loginHTTPDoer, method, endpoint, token string, requestBody, responseBody any) (*oauthErrorResponse, error) {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(cmd.Context(), method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if requestBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		oauthErr := oauthErrorResponse{}
		if err := cagoenvelope.Decode(payload, &oauthErr); err == nil && oauthErr.Code != "" {
			return &oauthErr, nil
		}
		return nil, fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	if responseBody == nil {
		return nil, nil
	}
	if err := cagoenvelope.Decode(payload, responseBody); err != nil {
		return nil, err
	}
	return nil, nil
}

// fetchAccountID asks the account server whose freshly issued device token this
// is (GET /v1/auth/me). The token is opaque: nothing about the account can be
// read from it locally (spec H5).
func fetchAccountID(cmd *cobra.Command, client loginHTTPDoer, serverURL, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, serverURL+"/v1/auth/me", nil)
	if err != nil {
		return "", fmt.Errorf("identify account: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("identify account: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("identify account: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("identify account: server returned %s", resp.Status)
	}
	var me struct {
		UserID int64 `json:"user_id"`
	}
	if err := cagoenvelope.Decode(payload, &me); err != nil {
		return "", fmt.Errorf("identify account: %w", err)
	}
	if me.UserID <= 0 {
		return "", fmt.Errorf("identify account: server returned no account identifier")
	}
	return strconv.FormatInt(me.UserID, 10), nil
}

func validServerURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", newUsageError("--server is required (or set AGENTRED_SERVER_URL)")
	}
	if _, err := validHTTPURL(trimmed); err != nil {
		return "", newUsageError("--server must be an http(s) base URL")
	}
	return trimmed, nil
}

func validHTTPURL(raw string) (string, error) {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("invalid http(s) URL")
	}
	return raw, nil
}

func openBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", url) //nolint:gosec // validHTTPURL permits only http(s) URLs.
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url) //nolint:gosec // validHTTPURL permits only http(s) URLs.
	default:
		command = exec.Command("xdg-open", url) //nolint:gosec // validHTTPURL permits only http(s) URLs.
	}
	return command.Start()
}
