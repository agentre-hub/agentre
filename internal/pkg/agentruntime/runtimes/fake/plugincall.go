package fake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// PluginCallDirectivePrefix 触发插件 MCP 工具调用接缝:
// e2e-plugin-call:<pluginKey>:<toolName>:<jsonArgs>。
// 通过会话实际注入的 plugin-<pluginKey> MCP 入口发 JSON-RPC tools/call,
// 让整条「网关鉴权 → 权限闸门 → 审批卡 → 插件子进程 → 结果/拒绝回传」链条真实贯通。
const PluginCallDirectivePrefix = "e2e-plugin-call:"

type pluginCallDirective struct {
	pluginKey string
	toolName  string
	rawArgs   json.RawMessage
}

func parsePluginCallDirective(text string) (pluginCallDirective, bool) {
	raw, ok := parseOnePartDirective(text, PluginCallDirectivePrefix)
	if !ok {
		return pluginCallDirective{}, false
	}
	parts := strings.SplitN(raw, ":", 3)
	if len(parts) != 3 {
		return pluginCallDirective{}, false
	}
	pluginKey := strings.TrimSpace(parts[0])
	toolName := strings.TrimSpace(parts[1])
	argsStr := strings.TrimSpace(parts[2])
	if pluginKey == "" || toolName == "" || argsStr == "" {
		return pluginCallDirective{}, false
	}
	if !json.Valid([]byte(argsStr)) {
		return pluginCallDirective{}, false
	}
	return pluginCallDirective{
		pluginKey: pluginKey,
		toolName:  toolName,
		rawArgs:   json.RawMessage(argsStr),
	}, true
}

func findPluginToolServer(specs []agentruntime.MCPServerSpec, pluginKey, toolName string) (agentruntime.MCPServerSpec, bool) {
	wantName := "plugin-" + pluginKey
	for _, s := range specs {
		if s.Name == wantName && slices.Contains(s.Tools, toolName) {
			return s, true
		}
	}
	return agentruntime.MCPServerSpec{}, false
}

// runPluginCall 经由会话实际注入的 MCP 入口调用插件工具,将工具事件与结果摘要一并写回转录。
// 返回 false 表示 ctx 已取消,调用方应直接退出而不发送 Done。
func runPluginCall(ctx context.Context, out chan<- agentruntime.Event, req agentruntime.RunRequest, d pluginCallDirective) bool {
	spec, ok := findPluginToolServer(req.MCPServers, d.pluginKey, d.toolName)
	if !ok {
		return emit(ctx, out, agentruntime.TextDelta{
			Text: fmt.Sprintf("\ne2e-plugin-result:missing:%s/%s", d.pluginKey, d.toolName),
		})
	}

	callID := fmt.Sprintf("e2e-plugin-call-%d-%s", req.SessionID, d.toolName)
	if !emit(ctx, out, agentruntime.ToolCall{
		ID:    callID,
		Name:  spec.Name + "__" + d.toolName,
		Input: d.rawArgs,
	}) {
		return false
	}

	content, isError, err := postPluginToolCall(ctx, spec, d.toolName, d.rawArgs)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		content = err.Error()
		isError = true
	}

	if !emit(ctx, out, agentruntime.ToolResult{
		ToolCallID: callID,
		Content:    content,
		IsError:    isError,
	}) {
		return false
	}
	status := "ok"
	if isError {
		status = "error"
	}
	return emit(ctx, out, agentruntime.TextDelta{
		Text: fmt.Sprintf("\ne2e-plugin-result:%s:%s", status, content),
	})
}

func postPluginToolCall(ctx context.Context, spec agentruntime.MCPServerSpec, tool string, rawArgs json.RawMessage) (string, bool, error) {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": rawArgs,
		},
	}
	buf, err := json.Marshal(payload)
	if err != nil {
		return "", true, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, bytes.NewReader(buf))
	if err != nil {
		return "", true, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range spec.Headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return "", true, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", true, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", true, fmt.Errorf("%s: unexpected status %d", tool, resp.StatusCode)
	}

	var rpcResp struct {
		Result *struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return "", true, err
	}
	if rpcResp.Error != nil {
		return rpcResp.Error.Message, true, nil
	}
	if rpcResp.Result == nil {
		return "", true, fmt.Errorf("%s: empty rpc result", tool)
	}
	parts := make([]string, 0, len(rpcResp.Result.Content))
	for _, block := range rpcResp.Result.Content {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n"), rpcResp.Result.IsError, nil
}
