package pluginhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
)

const maxOAuthResponseBytes = 1 << 20

// oauthRecord 持久化到 SecretStore[syncID]["_oauth"] 中，保存注册信息、登录来源 origin 与令牌。
type oauthRecord struct {
	Issuer          string    `json:"issuer"`
	Resource        string    `json:"resource"`
	EndpointOrigin  string    `json:"endpoint_origin,omitempty"`
	TokenEndpoint   string    `json:"token_endpoint"`
	ClientID        string    `json:"client_id"`
	ClientSecret    string    `json:"client_secret,omitempty"`
	TokenAuthMethod string    `json:"token_auth_method,omitempty"`
	RedirectURI     string    `json:"redirect_uri,omitempty"`
	AccessToken     string    `json:"access_token,omitempty"`
	RefreshToken    string    `json:"refresh_token,omitempty"`
	TokenType       string    `json:"token_type,omitempty"`
	Scope           string    `json:"scope,omitempty"`
	ExpiresAt       time.Time `json:"expires_at,omitempty"`
	Account         string    `json:"account,omitempty"`
}

// oauthPending 仅保存在当前设备内存中，10 分钟后失效，PKCE verifier 绝不离开本机。
type oauthPending struct {
	syncID          string
	state           string
	codeVerifier    string
	redirectURI     string
	issuer          string
	resource        string
	endpointOrigin  string
	tokenEndpoint   string
	clientID        string
	clientSecret    string
	tokenAuthMethod string
	scope           string
	expiresAt       time.Time
	cancel          chan struct{}
}

type oauthTokenEndpointError struct {
	statusCode       int
	oauthError       string
	errorDescription string
}

func (e *oauthTokenEndpointError) Error() string {
	if e.oauthError != "" {
		if e.errorDescription != "" {
			return fmt.Sprintf("oauth token error %s: %s", e.oauthError, e.errorDescription)
		}
		return fmt.Sprintf("oauth token error %s", e.oauthError)
	}
	return fmt.Sprintf("oauth token endpoint returned HTTP %d", e.statusCode)
}

func (e *oauthTokenEndpointError) isDefiniteRejection() bool {
	if e.statusCode != http.StatusBadRequest && e.statusCode != http.StatusUnauthorized {
		return false
	}
	switch e.oauthError {
	case "invalid_grant", "invalid_client", "unauthorized_client", "invalid_token":
		return true
	default:
		return false
	}
}

type oauthTokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	Scope            string `json:"scope"`
	IDToken          string `json:"id_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// OAuthStart 按 MCP 2025-11-25 授权规范执行发现与动态客户端注册，返回浏览器授权地址、state 与 10 分钟过期时间。
func (h *Host) OAuthStart(ctx context.Context, syncID, redirectURI string) (string, string, time.Time, error) {
	entry := h.getEntry(syncID)
	if entry == nil {
		return "", "", time.Time{}, ErrNotFound
	}
	if strings.TrimSpace(redirectURI) == "" {
		return "", "", time.Time{}, errors.New("pluginhost: redirectURI is required")
	}

	endpointURL, wwwAuthHeaders := entry.oauthTarget()
	if endpointURL == "" {
		return "", "", time.Time{}, ErrOAuthNotSupported
	}
	if err := validateHTTPSOrLoopback(endpointURL); err != nil {
		return "", "", time.Time{}, err
	}

	httpClient := h.oauthHTTPClient()

	// 若尚未捕获 401 响应头，则先探测一次以获取 WWW-Authenticate 中的 resource_metadata 与 scope。
	if len(wwwAuthHeaders) == 0 {
		probed, err := probeWWWAuthenticate(ctx, endpointURL, httpClient)
		if err != nil {
			return "", "", time.Time{}, fmt.Errorf("pluginhost: probe resource server: %w", err)
		}
		wwwAuthHeaders = probed
		if len(probed) > 0 {
			entry.setLastWWWAuth(endpointURL, probed)
		}
	}

	challenges, err := oauthex.ParseWWWAuthenticate(wwwAuthHeaders)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("pluginhost: parse WWW-Authenticate: %w", err)
	}

	prm, err := discoverProtectedResource(ctx, endpointURL, challenges, httpClient)
	if err != nil {
		return "", "", time.Time{}, err
	}

	resourceURI := canonicalResourceURI(endpointURL)
	if prm != nil && prm.Resource != "" {
		resourceURI = prm.Resource
	}

	issuerURL := originOfURL(endpointURL)
	if prm != nil && len(prm.AuthorizationServers) > 0 {
		issuerURL = prm.AuthorizationServers[0]
	}
	if err := validateHTTPSOrLoopback(issuerURL); err != nil {
		return "", "", time.Time{}, err
	}

	// RFC 8414 与 OIDC Discovery 1.0 回落发现由官方 SDK 提供。
	asm, err := auth.GetAuthServerMetadata(ctx, issuerURL, httpClient)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("pluginhost: discover authorization server metadata: %w", err)
	}
	if asm == nil {
		return "", "", time.Time{}, fmt.Errorf("pluginhost: authorization server metadata not found for %s", issuerURL)
	}
	if err := validateHTTPSOrLoopback(asm.AuthorizationEndpoint); err != nil {
		return "", "", time.Time{}, err
	}
	if err := validateHTTPSOrLoopback(asm.TokenEndpoint); err != nil {
		return "", "", time.Time{}, err
	}
	if len(asm.CodeChallengeMethodsSupported) > 0 && !slices.Contains(asm.CodeChallengeMethodsSupported, "S256") {
		return "", "", time.Time{}, errors.New("pluginhost: authorization server does not support PKCE S256")
	}

	if strings.TrimSpace(asm.RegistrationEndpoint) == "" {
		return "", "", time.Time{}, ErrOAuthNoRegistration
	}
	if err := validateHTTPSOrLoopback(asm.RegistrationEndpoint); err != nil {
		return "", "", time.Time{}, err
	}

	// 尽量复用同一授权服务器与回调地址的已有动态注册结果。
	clientID, clientSecret, tokenAuthMethod, err := h.ensureDynamicClient(ctx, syncID, asm, redirectURI, httpClient)
	if err != nil {
		return "", "", time.Time{}, err
	}

	state, err := randomURLToken(32)
	if err != nil {
		return "", "", time.Time{}, err
	}
	codeVerifier, err := randomURLToken(32)
	if err != nil {
		return "", "", time.Time{}, err
	}
	challengeSum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	scopes := selectOAuthScopes(challenges, prm, asm)

	authURL, err := url.Parse(asm.AuthorizationEndpoint)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("pluginhost: invalid authorization_endpoint: %w", err)
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	q.Set("resource", resourceURI)
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	authURL.RawQuery = q.Encode()

	expiresAt := h.clock.Now().Add(oauthPendingTTL)
	pending := &oauthPending{
		syncID:          syncID,
		state:           state,
		codeVerifier:    codeVerifier,
		redirectURI:     redirectURI,
		issuer:          asm.Issuer,
		resource:        resourceURI,
		endpointOrigin:  normalizedOrigin(endpointURL),
		tokenEndpoint:   asm.TokenEndpoint,
		clientID:        clientID,
		clientSecret:    clientSecret,
		tokenAuthMethod: tokenAuthMethod,
		scope:           strings.Join(scopes, " "),
		expiresAt:       expiresAt,
	}

	h.savePendingOAuth(pending)
	return authURL.String(), state, expiresAt, nil
}

// OAuthFinish 校验本机内存中的 state 与有效期，兑换授权码并持久化到 SecretStore["_oauth"]，随后重连插件。
func (h *Host) OAuthFinish(ctx context.Context, syncID, state, code, errText string) (Status, error) {
	entry := h.getEntry(syncID)
	if entry == nil {
		return Status{}, ErrNotFound
	}

	pending, ok := h.consumePendingOAuth(syncID, state)
	if !ok || !h.clock.Now().Before(pending.expiresAt) {
		entry.setNeedsLogin("oauth login state invalid or expired")
		h.notifyChange(syncID)
		return h.Status(syncID), ErrOAuthStateInvalid
	}

	if trimmedErr := strings.TrimSpace(errText); trimmedErr != "" {
		entry.setNeedsLogin("oauth denied: " + trimmedErr)
		h.notifyChange(syncID)
		return h.Status(syncID), fmt.Errorf("%w: %s", ErrOAuthDenied, trimmedErr)
	}
	if strings.TrimSpace(code) == "" {
		entry.setNeedsLogin("oauth missing authorization code")
		h.notifyChange(syncID)
		return h.Status(syncID), fmt.Errorf("%w: missing code", ErrOAuthDenied)
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {pending.redirectURI},
		"code_verifier": {pending.codeVerifier},
		"resource":      {pending.resource},
	}
	tokResp, err := postOAuthToken(ctx, h.oauthHTTPClient(), pending.tokenEndpoint, pending.clientID, pending.clientSecret, pending.tokenAuthMethod, form)
	if err != nil {
		sanitized := sanitizeOAuthError(err, pending.clientSecret, code, pending.codeVerifier)
		entry.appendLog("oauth token exchange failed: " + sanitized.Error())
		entry.setNeedsLogin("oauth token exchange failed")
		h.notifyChange(syncID)
		return h.Status(syncID), sanitized
	}

	var expiresAt time.Time
	if tokResp.ExpiresIn > 0 {
		expiresAt = h.clock.Now().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	}
	account := extractAccountFromJWT(tokResp.IDToken)
	if account == "" {
		account = extractAccountFromJWT(tokResp.AccessToken)
	}

	rec := oauthRecord{
		Issuer:          pending.issuer,
		Resource:        pending.resource,
		EndpointOrigin:  pending.endpointOrigin,
		TokenEndpoint:   pending.tokenEndpoint,
		ClientID:        pending.clientID,
		ClientSecret:    pending.clientSecret,
		TokenAuthMethod: pending.tokenAuthMethod,
		RedirectURI:     pending.redirectURI,
		AccessToken:     tokResp.AccessToken,
		RefreshToken:    tokResp.RefreshToken,
		TokenType:       tokResp.TokenType,
		Scope:           firstNonEmpty(tokResp.Scope, pending.scope),
		ExpiresAt:       expiresAt,
		Account:         account,
	}
	entry.addSecrets(rec.AccessToken, rec.RefreshToken, rec.ClientSecret)
	if err := h.saveOAuthRecord(syncID, rec); err != nil {
		entry.setNeedsLogin("failed to store oauth token")
		h.notifyChange(syncID)
		return h.Status(syncID), fmt.Errorf("pluginhost: store oauth credentials: %w", err)
	}

	// 令牌就绪后清理该插件剩余挂起的 OAuth 态并重新连接，更新工具列表与状态。
	h.clearPendingOAuth(syncID)
	st := h.Retry(ctx, syncID)
	return st, nil
}

func (h *Host) oauthHTTPClient() *http.Client {
	base := h.httpClient
	if base == nil {
		base = http.DefaultClient
	}
	cloned := *base
	prevCheck := base.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// 拦截 OAuth 发现/注册/令牌请求重定向降级到非回环明文 http，防止授权码与凭据明文泄露。
		if err := validateHTTPSOrLoopback(req.URL.String()); err != nil {
			return err
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &cloned
}

func closePendingCancel(p *oauthPending) {
	if p == nil || p.cancel == nil {
		return
	}
	select {
	case <-p.cancel:
	default:
		close(p.cancel)
	}
}

func (h *Host) savePendingOAuth(p *oauthPending) {
	now := h.clock.Now()
	p.cancel = make(chan struct{})
	key := p.syncID + "\x00" + p.state
	h.oauthMu.Lock()
	// 顺便清理已过期的挂起项，避免长时间运行累积内存。
	for k, existing := range h.oauthPending {
		if !now.Before(existing.expiresAt) {
			closePendingCancel(existing)
			delete(h.oauthPending, k)
		}
	}
	if prev, ok := h.oauthPending[key]; ok {
		closePendingCancel(prev)
	}
	h.oauthPending[key] = p
	h.oauthMu.Unlock()

	wait := p.expiresAt.Sub(now)
	if wait <= 0 {
		wait = oauthPendingTTL
	}
	h.goDrain(func() {
		timer := h.clock.After(wait)
		select {
		case <-p.cancel:
			return
		case <-h.hostCtx.Done():
			return
		case <-timer:
		}
		h.oauthMu.Lock()
		cur, ok := h.oauthPending[key]
		if !ok || cur != p {
			h.oauthMu.Unlock()
			return
		}
		delete(h.oauthPending, key)
		h.oauthMu.Unlock()

		entry := h.getEntry(p.syncID)
		if entry == nil {
			return
		}
		// 仅在仍处于未登录态时写超时原因，避免覆盖已通过其他流程成功登录的状态。
		if entry.snapshotStatus().State == StateNeedsLogin {
			entry.setNeedsLogin("oauth login timed out")
			h.notifyChange(p.syncID)
		}
	})
}

func (h *Host) consumePendingOAuth(syncID, state string) (*oauthPending, bool) {
	h.oauthMu.Lock()
	defer h.oauthMu.Unlock()
	key := syncID + "\x00" + state
	p, ok := h.oauthPending[key]
	if ok {
		closePendingCancel(p)
		delete(h.oauthPending, key)
	}
	return p, ok
}

func (h *Host) clearPendingOAuth(syncID string) {
	h.oauthMu.Lock()
	defer h.oauthMu.Unlock()
	prefix := syncID + "\x00"
	for k, p := range h.oauthPending {
		if strings.HasPrefix(k, prefix) {
			closePendingCancel(p)
			delete(h.oauthPending, k)
		}
	}
}

func (h *Host) loadOAuthRecord(syncID string) (oauthRecord, bool, error) {
	if h.secrets == nil {
		return oauthRecord{}, false, nil
	}
	raw, ok, err := h.secrets.Get(syncID, OAuthSecretKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return oauthRecord{}, false, err
	}
	var rec oauthRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return oauthRecord{}, false, err
	}
	return rec, true, nil
}

func (h *Host) saveOAuthRecord(syncID string, rec oauthRecord) error {
	if h.secrets == nil {
		return errors.New("pluginhost: secret store is not configured")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return h.secrets.Set(syncID, OAuthSecretKey, string(raw))
}

func (h *Host) ensureDynamicClient(ctx context.Context, syncID string, asm *oauthex.AuthServerMeta, redirectURI string, client *http.Client) (clientID, clientSecret, authMethod string, err error) {
	if existing, ok, _ := h.loadOAuthRecord(syncID); ok &&
		existing.ClientID != "" &&
		strings.TrimRight(existing.Issuer, "/") == strings.TrimRight(asm.Issuer, "/") &&
		existing.RedirectURI == redirectURI {
		return existing.ClientID, existing.ClientSecret, existing.TokenAuthMethod, nil
	}

	preferredAuth := "none"
	if len(asm.TokenEndpointAuthMethodsSupported) > 0 && !slices.Contains(asm.TokenEndpointAuthMethodsSupported, "none") {
		preferredAuth = asm.TokenEndpointAuthMethodsSupported[0]
	}

	regResp, err := oauthex.RegisterClient(ctx, asm.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
		ClientName:              "Agentre",
		RedirectURIs:            []string{redirectURI},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: preferredAuth,
	}, client)
	if err != nil {
		return "", "", "", fmt.Errorf("pluginhost: dynamic client registration failed: %w", err)
	}
	method := regResp.TokenEndpointAuthMethod
	if method == "" {
		if regResp.ClientSecret != "" {
			method = "client_secret_basic"
		} else {
			method = "none"
		}
	}
	return regResp.ClientID, regResp.ClientSecret, method, nil
}

// refreshOAuthTokenSingleFlight 在宿主上下文上单飞合并同一插件的令牌刷新：
// 单个调用方取消 ctx 不会中断刷新；仅当授权服务器明确拒绝（400/401 + invalid_grant 等）时才清空登录。
func (h *Host) refreshOAuthTokenSingleFlight(ctx context.Context, entry *pluginEntry, staleAccessToken string) (string, error) {
	syncID := entry.syncID
	ch := entry.refreshSF.DoChan("refresh", func() (any, error) {
		rec, ok, err := h.loadOAuthRecord(syncID)
		if err != nil {
			return "", &UnavailableError{SyncID: syncID, State: entry.snapshotStatus().State, Reason: "failed to load oauth credentials"}
		}
		if !ok {
			return "", &httpAuthError{statusCode: http.StatusUnauthorized, reason: "oauth login required"}
		}
		// 若其他并发请求已经刷新出新的有效令牌，直接复用，不再重复请求令牌端点。
		if rec.AccessToken != "" && rec.AccessToken != staleAccessToken && !h.isTokenNearExpiry(rec) {
			return rec.AccessToken, nil
		}
		if rec.RefreshToken == "" || rec.TokenEndpoint == "" {
			if rec.AccessToken == "" || h.isTokenExpired(rec) {
				h.invalidateOAuthLogin(entry, "oauth refresh token unavailable")
				return "", &httpAuthError{statusCode: http.StatusUnauthorized, reason: "oauth refresh token unavailable"}
			}
			return rec.AccessToken, nil
		}
		if err := validateHTTPSOrLoopback(rec.TokenEndpoint); err != nil {
			h.invalidateOAuthLogin(entry, "oauth token endpoint invalid")
			return "", &httpAuthError{statusCode: http.StatusUnauthorized, reason: err.Error()}
		}

		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {rec.RefreshToken},
		}
		if rec.Resource != "" {
			form.Set("resource", rec.Resource)
		}

		opCtx, cancel := context.WithTimeout(h.hostCtx, h.connectTimeout)
		defer cancel()
		tokResp, err := postOAuthToken(opCtx, h.oauthHTTPClient(), rec.TokenEndpoint, rec.ClientID, rec.ClientSecret, rec.TokenAuthMethod, form)
		if err != nil {
			sanitized := sanitizeOAuthError(err, rec.AccessToken, rec.RefreshToken, rec.ClientSecret)
			entry.appendLog("oauth token refresh failed: " + sanitized.Error())
			var tokErr *oauthTokenEndpointError
			if errors.As(err, &tokErr) && tokErr.isDefiniteRejection() {
				h.invalidateOAuthLogin(entry, "oauth token refresh rejected: "+tokErr.oauthError)
				return "", &httpAuthError{statusCode: http.StatusUnauthorized, reason: sanitized.Error()}
			}
			return "", &UnavailableError{
				SyncID: syncID,
				State:  entry.snapshotStatus().State,
				Reason: "oauth token refresh temporarily failed",
				Cause:  sanitized,
			}
		}

		rec.AccessToken = tokResp.AccessToken
		if tokResp.RefreshToken != "" {
			rec.RefreshToken = tokResp.RefreshToken
		}
		if tokResp.TokenType != "" {
			rec.TokenType = tokResp.TokenType
		}
		if tokResp.Scope != "" {
			rec.Scope = tokResp.Scope
		}
		if tokResp.ExpiresIn > 0 {
			rec.ExpiresAt = h.clock.Now().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
		} else {
			rec.ExpiresAt = time.Time{}
		}
		if acc := extractAccountFromJWT(tokResp.IDToken); acc != "" {
			rec.Account = acc
		}
		entry.addSecrets(rec.AccessToken, rec.RefreshToken)
		if err := h.saveOAuthRecord(syncID, rec); err != nil {
			return "", &UnavailableError{SyncID: syncID, State: entry.snapshotStatus().State, Reason: "failed to persist refreshed oauth token"}
		}
		entry.setAccount(rec.Account)
		return rec.AccessToken, nil
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		tok, _ := res.Val.(string)
		return tok, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (h *Host) isTokenNearExpiry(rec oauthRecord) bool {
	if rec.ExpiresAt.IsZero() {
		return false
	}
	return !h.clock.Now().Add(oauthRefreshLeeway).Before(rec.ExpiresAt)
}

func (h *Host) isTokenExpired(rec oauthRecord) bool {
	if rec.ExpiresAt.IsZero() {
		return false
	}
	return !h.clock.Now().Before(rec.ExpiresAt)
}

func (h *Host) invalidateOAuthLogin(entry *pluginEntry, reason string) {
	if rec, ok, err := h.loadOAuthRecord(entry.syncID); err == nil && ok {
		rec.AccessToken = ""
		rec.RefreshToken = ""
		rec.ExpiresAt = time.Time{}
		_ = h.saveOAuthRecord(entry.syncID, rec)
	}
	entry.setNeedsLogin(reason)
	h.notifyChange(entry.syncID)
}

func postOAuthToken(ctx context.Context, client *http.Client, tokenEndpoint, clientID, clientSecret, authMethod string, form url.Values) (*oauthTokenResponse, error) {
	if err := validateHTTPSOrLoopback(tokenEndpoint); err != nil {
		return nil, err
	}
	useBasic := clientSecret != "" && authMethod == "client_secret_basic"
	if !useBasic {
		form.Set("client_id", clientID)
		if clientSecret != "" {
			form.Set("client_secret", clientSecret)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic {
		req.SetBasicAuth(clientID, clientSecret)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return nil, err
	}

	var parsed oauthTokenResponse
	_ = json.Unmarshal(body, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &oauthTokenEndpointError{
			statusCode:       resp.StatusCode,
			oauthError:       parsed.Error,
			errorDescription: parsed.ErrorDescription,
		}
	}
	if parsed.AccessToken == "" {
		return nil, errors.New("oauth token response missing access_token")
	}
	return &parsed, nil
}

func probeWWWAuthenticate(ctx context.Context, endpointURL string, client *http.Client) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if hdrs := resp.Header.Values("WWW-Authenticate"); len(hdrs) > 0 {
		return hdrs, nil
	}

	// 部分 Streamable HTTP 服务仅在 POST 上返回 401 + WWW-Authenticate。
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, strings.NewReader(`{}`))
	if err != nil {
		return nil, err
	}
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Accept", "application/json, text/event-stream")
	postResp, err := client.Do(postReq)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(postResp.Body, 4096))
	_ = postResp.Body.Close()
	return postResp.Header.Values("WWW-Authenticate"), nil
}

func discoverProtectedResource(ctx context.Context, endpointURL string, challenges []oauthex.Challenge, client *http.Client) (*oauthex.ProtectedResourceMetadata, error) {
	canonical := canonicalResourceURI(endpointURL)
	origin := originOfURL(endpointURL)

	// 1. 优先使用 WWW-Authenticate 里的 resource_metadata 地址。
	for _, ch := range challenges {
		if ch.Scheme != "bearer" {
			continue
		}
		if metaURL := strings.TrimSpace(ch.Params["resource_metadata"]); metaURL != "" {
			if err := validateHTTPSOrLoopback(metaURL); err != nil {
				return nil, err
			}
			prm, err := fetchPRMWithOriginFallback(ctx, metaURL, canonical, origin, client)
			if err != nil {
				return nil, err
			}
			for _, asURL := range prm.AuthorizationServers {
				if err := validateHTTPSOrLoopback(asURL); err != nil {
					return nil, err
				}
			}
			return prm, nil
		}
	}

	// 2. 按 RFC 9728 尝试 path 插入与根路径 well-known。
	u, err := url.Parse(canonical)
	if err != nil {
		return nil, err
	}
	var candidates []struct {
		metaURL  string
		resource string
	}
	trimmedPath := strings.Trim(u.Path, "/")
	if trimmedPath != "" {
		pCopy := *u
		pCopy.Path = "/.well-known/oauth-protected-resource/" + trimmedPath
		candidates = append(candidates, struct {
			metaURL  string
			resource string
		}{pCopy.String(), canonical})
	}
	rootCopy := *u
	rootCopy.Path = "/.well-known/oauth-protected-resource"
	candidates = append(candidates, struct {
		metaURL  string
		resource string
	}{rootCopy.String(), origin})

	for _, cand := range candidates {
		prm, err := fetchPRMWithOriginFallback(ctx, cand.metaURL, canonical, origin, client)
		if err == nil && prm != nil {
			for _, asURL := range prm.AuthorizationServers {
				if err := validateHTTPSOrLoopback(asURL); err != nil {
					return nil, err
				}
			}
			return prm, nil
		}
	}
	return nil, nil
}

func fetchPRMWithOriginFallback(ctx context.Context, metaURL, canonical, origin string, client *http.Client) (*oauthex.ProtectedResourceMetadata, error) {
	prm, err := oauthex.GetProtectedResourceMetadata(ctx, metaURL, canonical, client)
	if err == nil {
		return prm, nil
	}
	if strings.Contains(err.Error(), "does not use HTTPS or is not a loopback address") {
		return nil, fmt.Errorf("%w: %v", ErrOAuthInsecureURL, err)
	}
	if origin != "" && origin != canonical {
		if prm2, err2 := oauthex.GetProtectedResourceMetadata(ctx, metaURL, origin, client); err2 == nil {
			return prm2, nil
		}
	}
	return nil, err
}

func selectOAuthScopes(challenges []oauthex.Challenge, prm *oauthex.ProtectedResourceMetadata, asm *oauthex.AuthServerMeta) []string {
	var scopes []string
	for _, ch := range challenges {
		if ch.Scheme == "bearer" && ch.Params["scope"] != "" {
			scopes = strings.Fields(ch.Params["scope"])
			break
		}
	}
	if len(scopes) == 0 && prm != nil && len(prm.ScopesSupported) > 0 {
		scopes = slices.Clone(prm.ScopesSupported)
	}
	// 请求 offline_access 以便换取 refresh_token（当授权服务声明支持时）。
	if asm != nil && slices.Contains(asm.ScopesSupported, "offline_access") && !slices.Contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	return scopes
}

// validateHTTPSOrLoopback 强制 OAuth 相关的发行者与元数据地址必须使用 https 或本机回环地址。
func validateHTTPSOrLoopback(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("%w: empty url", ErrOAuthInsecureURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: %s", ErrOAuthInsecureURL, rawURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return nil
	}
	if scheme == "http" && isLoopbackHost(u.Host) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrOAuthInsecureURL, rawURL)
}

func isLoopbackHost(hostPort string) bool {
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func canonicalResourceURI(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func originOfURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return u.Scheme + "://" + u.Host
}

func normalizedOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if h, p, err := net.SplitHostPort(host); err == nil {
		if (scheme == "http" && p == "80") || (scheme == "https" && p == "443") {
			host = h
		}
	}
	return scheme + "://" + host
}

func randomURLToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// sanitizeOAuthError 确保错误文本里绝不包含任何令牌、授权码或客户端密钥。
func sanitizeOAuthError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := redactString(err.Error(), secrets)
	return errors.New(msg)
}

// extractAccountFromJWT 从 JWT 载荷中尽力提取 email / preferred_username / sub 作为展示账号名，失败时静默返回空。
func extractAccountFromJWT(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email             string `json:"email"`
		PreferredUsername string `json:"preferred_username"`
		Sub               string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return firstNonEmpty(claims.Email, claims.PreferredUsername, claims.Sub)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (e *pluginEntry) oauthTarget() (endpointURL string, wwwAuth []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	wwwAuth = slices.Clone(e.lastWWWAuth)
	if e.resolved == nil {
		return "", wwwAuth
	}
	names := sortedKeys(e.resolved.Servers)
	if e.lastAuthURL != "" {
		for _, name := range names {
			srv := e.resolved.Servers[name]
			if srv.Type == pluginspec.ServerTypeHTTP && srv.URL == e.lastAuthURL {
				return srv.URL, wwwAuth
			}
		}
	}
	for _, name := range names {
		srv := e.resolved.Servers[name]
		if srv.Type == pluginspec.ServerTypeHTTP && srv.URL != "" {
			return srv.URL, wwwAuth
		}
	}
	return "", wwwAuth
}
