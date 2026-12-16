package daemon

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
	pluginWriteTimeout          = 15 * time.Second
	pluginWriteMaxResponseBytes = 64 << 10
)

// pluginAccountWriter 用与设备情况上报同一套设备凭据 + 单飞刷新 + syncgate 版本检查，
// 把「以后都允许」与「绑定外部人员」写回账号服务端。
type pluginAccountWriter struct {
	LoggedIn    func() bool
	ServerURL   func() string
	AccessToken func() string
	Refresh     func(context.Context) error
	HTTP        syncgate.HTTPDoer
	Gate        *syncgate.Gate
}

func (w *pluginAccountWriter) SetToolAllow(ctx context.Context, syncID, tool string) error {
	if strings.TrimSpace(syncID) == "" || strings.TrimSpace(tool) == "" {
		return errors.New("plugin tool-allow requires sync_id and tool")
	}
	return w.postJSON(ctx, syncwire.DeviceSelfPluginToolAllowPath(syncID), syncwire.PluginToolAllowRequest{
		Tool: tool,
	})
}

func (w *pluginAccountWriter) AddBoundPerson(ctx context.Context, syncID string, req syncwire.PluginBindPersonRequest) error {
	if strings.TrimSpace(syncID) == "" || strings.TrimSpace(req.ExternalID) == "" {
		return errors.New("plugin bind person requires sync_id and external_id")
	}
	return w.postJSON(ctx, syncwire.DeviceSelfPluginPeoplePath(syncID), req)
}

func (w *pluginAccountWriter) postJSON(ctx context.Context, path string, payload any) error {
	if w == nil {
		return ErrPluginAccountWriteUnsupported
	}
	if w.LoggedIn == nil || !w.LoggedIn() {
		return errors.New("plugin account write unavailable: daemon is not logged in")
	}
	gate := w.Gate
	if gate == nil {
		gate = syncgate.New(nil)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode plugin write request: %w", err)
	}
	client := w.HTTP
	if client == nil {
		client = &http.Client{Timeout: pluginWriteTimeout}
	}

	refreshed := false
	for {
		request, err := gate.Begin()
		if err != nil {
			return err
		}
		baseURL, token := "", ""
		if w.ServerURL != nil {
			baseURL = strings.TrimRight(strings.TrimSpace(w.ServerURL()), "/")
		}
		if w.AccessToken != nil {
			token = strings.TrimSpace(w.AccessToken())
		}
		if baseURL == "" || token == "" {
			return errors.New("plugin account write unavailable: account endpoint or credential missing")
		}
		if gate.Epoch() != request.Epoch() {
			return syncgate.ErrSuperseded
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("build plugin write request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		resp, err := gate.Do(client, request, req, pluginWriteMaxResponseBytes)
		if err != nil {
			return fmt.Errorf("plugin account write request: %w", err)
		}
		if resp.StatusCode == http.StatusUnauthorized && !refreshed && w.Refresh != nil {
			if rerr := w.Refresh(ctx); rerr == nil {
				refreshed = true
				continue
			}
		}
		return classifyPluginWriteResponse(ctx, gate, request, resp)
	}
}

func classifyPluginWriteResponse(ctx context.Context, gate *syncgate.Gate, request syncgate.Request, resp syncgate.Response) error {
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	trimmed := bytes.TrimSpace(resp.Body)
	hasEnvelope := len(trimmed) > 0 && json.Unmarshal(trimmed, &envelope) == nil

	if resp.StatusCode == http.StatusNotFound {
		// 旧服务端没有这条路由时通常返回纯文本 404（无 cago JSON 业务码），
		// 保持 ErrPluginAccountWriteUnsupported 语义以让会话级兜底继续工作；
		// 若服务端返回带业务码的 JSON 404（插件不存在或已停用），则作为普通错误返回。
		if !hasEnvelope || envelope.Code == 0 {
			return ErrPluginAccountWriteUnsupported
		}
		return fmt.Errorf("plugin account write rejected (%s, code %d): %s", resp.Status, envelope.Code, envelope.Msg)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if hasEnvelope && envelope.Msg != "" {
			return fmt.Errorf("plugin account write returned %s: %s", resp.Status, envelope.Msg)
		}
		return fmt.Errorf("plugin account write returned %s", resp.Status)
	}
	if hasEnvelope && envelope.Code != 0 {
		return fmt.Errorf("plugin account write rejected with code %d: %s", envelope.Code, envelope.Msg)
	}
	_, err := gate.Commit(ctx, request, func(uint64) error { return nil })
	return err
}
