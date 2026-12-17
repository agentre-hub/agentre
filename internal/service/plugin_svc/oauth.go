package plugin_svc

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

const oauthCallbackPath = "/oauth/callback"

// StartOAuth 在桌面端开一个一次性回环监听 http://127.0.0.1:<port>/oauth/callback（10 分钟有效），
// 在目标设备上启动 OAuth（PKCE 校验值始终留在目标设备），浏览器回跳后把授权码转发回目标设备完成换票。
func (s *Service) StartOAuth(ctx context.Context, syncID, deviceFingerprint string) (*PluginOAuthStartResult, error) {
	if _, err := s.requirePlugin(ctx, syncID); err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen oauth loopback: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected loopback listener address")
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", tcpAddr.Port, oauthCallbackPath)

	var (
		authURL   string
		state     string
		expiresAt int64
	)
	if s.isLocalDevice(deviceFingerprint) {
		resp, serr := s.rpcHandlers.PluginOAuthStart(ctx, &agentrewire.PluginOAuthStartRequest{
			PluginSyncId: syncID,
			RedirectUri:  redirectURI,
		})
		if serr != nil {
			_ = ln.Close()
			return nil, pluginrpc.FromRPCError(serr)
		}
		authURL = resp.GetAuthorizeUrl()
		state = resp.GetState()
		expiresAt = resp.GetExpiresAt()
	} else {
		res, serr := s.deviceClient.OAuthStart(ctx, deviceFingerprint, syncID, redirectURI)
		if serr != nil {
			_ = ln.Close()
			return nil, serr
		}
		authURL = res.AuthorizeURL
		state = res.State
		expiresAt = res.ExpiresAt
	}

	if strings.TrimSpace(state) == "" || strings.TrimSpace(authURL) == "" {
		_ = ln.Close()
		return nil, pluginrpc.ErrPluginOAuthFailed.WithMessage("oauth start returned empty state or authorize_url")
	}

	if !s.serveOAuthLoopback(ln, syncID, deviceFingerprint, state) {
		return nil, pluginrpc.ErrPluginOAuthFailed.WithMessage("plugin service is closing")
	}

	return &PluginOAuthStartResult{
		AuthorizeURL: authURL,
		State:        state,
		ExpiresAt:    expiresAt,
	}, nil
}

func (s *Service) serveOAuthLoopback(ln net.Listener, syncID, deviceFingerprint, expectedState string) bool {
	var (
		once     sync.Once
		srv      *http.Server
		shutdown func()
	)

	mux := http.NewServeMux()
	mux.HandleFunc(oauthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		gotState := strings.TrimSpace(q.Get("state"))
		if gotState != expectedState {
			http.Error(w, "invalid oauth state", http.StatusBadRequest)
			return
		}
		code := strings.TrimSpace(q.Get("code"))
		errText := strings.TrimSpace(q.Get("error"))
		if desc := strings.TrimSpace(q.Get("error_description")); desc != "" {
			if errText != "" {
				errText = errText + ": " + desc
			} else {
				errText = desc
			}
		}

		handled := false
		var finishErr error
		once.Do(func() {
			handled = true
			finishCtx, cancel := context.WithTimeout(s.bgCtx, 30*time.Second)
			defer cancel()
			finishErr = s.finishOAuthOnTarget(finishCtx, syncID, deviceFingerprint, gotState, code, errText)
			s.emitPluginsChanged()
			go shutdown()
		})
		if !handled {
			http.Error(w, "oauth callback already handled", http.StatusGone)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if finishErr != nil || errText != "" {
			w.WriteHeader(http.StatusBadRequest)
			msg := errText
			if msg == "" && finishErr != nil {
				msg = ReasonCodeOf(finishErr)
			}
			_, _ = fmt.Fprintf(w, "<!doctype html><html><body><h3>Authorization failed</h3><p>%s</p><p>You may close this window.</p></body></html>", html.EscapeString(msg))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><html><body><h3>Authorization complete</h3><p>You may close this window and return to Agentre.</p></body></html>"))
	})

	srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	var closeOnce sync.Once
	shutdown = func() {
		closeOnce.Do(func() {
			s.oauthMu.Lock()
			delete(s.oauthServers, expectedState)
			s.oauthMu.Unlock()
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		})
	}

	// 在 bgMu 保护下先判 bgClosed，再登记 oauthServers 与 bgWG.Add(1)，
	// 避免与 Close 的 closeAllOAuthServers / bgWG.Wait 竞态并防止监听套接字泄露。
	s.bgMu.Lock()
	if s.bgClosed {
		s.bgMu.Unlock()
		_ = ln.Close()
		return false
	}
	s.oauthMu.Lock()
	s.oauthServers[expectedState] = srv
	s.oauthMu.Unlock()
	s.bgWG.Add(1)
	s.bgMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		timer := time.NewTimer(s.oauthTimeout)
		defer timer.Stop()

		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Default().Warn("plugin_svc.oauthLoopback: serve error",
					zap.String("pluginSyncId", syncID),
					zap.Error(err))
			}
		}()

		select {
		case <-serveDone:
			shutdown()
		case <-timer.C:
			shutdown()
			<-serveDone
		case <-s.bgCtx.Done():
			shutdown()
			<-serveDone
		}
	}()
	return true
}

func (s *Service) finishOAuthOnTarget(ctx context.Context, syncID, deviceFingerprint, state, code, errText string) error {
	if s.isLocalDevice(deviceFingerprint) {
		_, err := s.rpcHandlers.PluginOAuthFinish(ctx, &agentrewire.PluginOAuthFinishRequest{
			PluginSyncId: syncID,
			State:        state,
			Code:         code,
			Error:        errText,
		})
		if err != nil {
			return pluginrpc.FromRPCError(err)
		}
		return nil
	}
	_, err := s.deviceClient.OAuthFinish(ctx, deviceFingerprint, syncID, state, code, errText)
	return err
}

func (s *Service) closeAllOAuthServers(ctx context.Context) {
	s.oauthMu.Lock()
	servers := make([]*http.Server, 0, len(s.oauthServers))
	for state, srv := range s.oauthServers {
		servers = append(servers, srv)
		delete(s.oauthServers, state)
	}
	s.oauthMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, srv := range servers {
		_ = srv.Shutdown(shutCtx)
	}
}
