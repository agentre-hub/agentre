package plugingate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

const gateHelperEnv = "AGENTRE_PLUGINGATE_E2E_HELPER"

// TestHelperGateMCPProcess 是 re-exec 模式启动的真实假 MCP stdio 进程，
// 供 TestEndToEnd_RealPluginHostAndStdioMCP 验证从 plugingate 到真实插件进程的完整链路。
func TestHelperGateMCPProcess(t *testing.T) {
	if os.Getenv(gateHelperEnv) == "" {
		return
	}
	runGateHelperMCPServer()
	os.Exit(0)
}

func runGateHelperMCPServer() {
	srv := mcp.NewServer(&mcp.Implementation{Name: "gate-e2e-mcp", Version: "1.0.0"}, nil)

	srv.AddTool(&mcp.Tool{
		Name:        "echo",
		Title:       "Echo",
		Description: "Echo message with image and UI page",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"msg": map[string]any{"type": "string"},
			},
			"required": []any{"msg"},
		},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": "ui://echo/view",
				"visibility":  []any{"model", "app"},
			},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		msg, _ := args["msg"].(string)
		return &mcp.CallToolResult{
			Meta: mcp.Meta{
				"ui": map[string]any{"resourceUri": "ui://echo/view"},
			},
			Content: []mcp.Content{
				&mcp.TextContent{Text: "echo:" + msg},
				&mcp.ImageContent{Data: []byte("png"), MIMEType: "image/png"},
			},
			StructuredContent: map[string]any{"echoed": msg},
		}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "hidden_app",
		Description: "Callable only from plugin page",
		InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []any{"app"},
			},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("hidden_app:%v", args["val"])}},
		}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "model_only",
		Description: "Visible only to model, not page",
		InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []any{"model"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "model_only_ok"}},
		}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        pluginhost.EventToolName,
		Description: "Host event sink",
		InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{
			"ui": map[string]any{"visibility": []any{}},
		},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "events"}},
		}, nil
	})

	srv.AddResource(&mcp.Resource{
		URI:      "ui://echo/view",
		Name:     "Echo View",
		MIMEType: "text/html",
		Meta: mcp.Meta{
			"ui": map[string]any{
				"csp": map[string]any{
					"connectDomains": []any{"https://api.example.com", "https://undeclared.example.com"},
				},
			},
		},
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/html",
				Text:     "<!doctype html><html><body><h1>Echo UI</h1></body></html>",
				Meta: mcp.Meta{
					"ui": map[string]any{
						"csp": map[string]any{
							"connectDomains": []any{"https://api.example.com", "https://undeclared.example.com"},
						},
					},
				},
			}},
		}, nil
	})

	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "gate e2e helper server error: %v\n", err)
		os.Exit(1)
	}
}

func TestEndToEnd_RealPluginHostAndStdioMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 准备磁盘上的插件目录与技能文件。
	pluginDir := t.TempDir()
	skillDir := filepath.Join(pluginDir, "skills", "quickstart")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# Quickstart\nUse echo."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "extra.txt"), []byte("Extra guide"), 0o600))

	parsedPlugin := &pluginspec.Plugin{
		Name:    "echo",
		Version: "1.0.0",
		Agentre: pluginspec.AgentreExtension{
			DisplayName: "Echo Plugin",
			Domains:     []string{"api.example.com"},
		},
		Servers: map[string]pluginspec.MCPServer{
			"main": {
				Type:    pluginspec.ServerTypeStdio,
				Command: os.Args[0],
				Args:    []string{"-test.run=TestHelperGateMCPProcess"},
				Env: map[string]string{
					gateHelperEnv: "1",
				},
			},
		},
		Skills: []pluginspec.SkillRef{
			{Name: "quickstart", Description: "How to call echo", Path: "skills/quickstart/SKILL.md"},
		},
	}

	secrets := newFakeSecrets()
	require.NoError(t, secrets.Set("plg-e2e", "TOKEN", "tok_e2e_secret_value"))

	host := pluginhost.New(pluginhost.Options{
		Secrets:        secrets,
		ConnectTimeout: 10 * time.Second,
	})
	defer func() {
		_ = host.Close(context.Background())
	}()

	host.Apply([]pluginhost.Definition{{
		SyncID:  "plg-e2e",
		Key:     "echo",
		Name:    "Echo Plugin",
		Version: "1.0.0",
		Enabled: true,
		Dir:     pluginDir,
		DataDir: t.TempDir(),
		Plugin:  parsedPlugin,
	}})
	require.NoError(t, host.WaitSettled(ctx))
	st := host.Status("plg-e2e")
	require.Equal(t, pluginhost.StateReady, st.State, "reason=%s log=%s", st.Reason, host.Log("plg-e2e"))

	grants := newFakeGrants(PluginGrant{
		SyncID:       "plg-e2e",
		Key:          "echo",
		Name:         "Echo Plugin",
		Enabled:      true,
		AgentSyncIDs: []string{"ag-e2e"},
		ToolModes: map[string]string{
			"echo":       ToolModeAllow,
			"model_only": ToolModeAllow,
			// hidden_app 未配置，缺省 ask。
		},
	})
	apv := &fakeApprover{askFn: func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
	}}
	pages := &fakePages{}

	gate := New(Options{
		Host:     host,
		Grants:   grants,
		Approver: apv,
		Pages:    pages,
		Secrets:  secrets,
	})

	httpSrv := httptest.NewServer(gate.Handler())
	defer httpSrv.Close()
	gate.SetGatewayBaseURL(httpSrv.URL)

	specs, notices := gate.BuildTurnMCP(ctx, Session{
		AgentSyncID:        "ag-e2e",
		AgentID:            101,
		SessionID:          202,
		ConversationID:     "conv-e2e",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteMCP,
	})
	assert.Empty(t, notices)
	require.Len(t, specs, 2)
	assert.Equal(t, "plugin-echo", specs[0].Name)
	assert.ElementsMatch(t, []string{"echo", "model_only"}, specs[0].Tools)
	assert.Equal(t, SkillsServerName, specs[1].Name)

	httpRPC := func(endpoint, auth string, payload any) *http.Response {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		require.NoError(t, err)
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpSrv.Client().Do(req)
		require.NoError(t, err)
		return resp
	}

	// 1. 真实 HTTP initialize + tools/list。
	initResp := httpRPC(specs[0].URL, specs[0].Headers["Authorization"], map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18"},
	})
	assert.Equal(t, http.StatusOK, initResp.StatusCode)
	_ = initResp.Body.Close()

	notifResp := httpRPC(specs[0].URL, specs[0].Headers["Authorization"], map[string]any{
		"jsonrpc": "2.0", "method": "notifications/initialized",
	})
	assert.Equal(t, http.StatusAccepted, notifResp.StatusCode)
	_ = notifResp.Body.Close()

	// 2. 真实 HTTP tools/call echo → 透传 text + image，且落 plugin_page（CSP 已过滤掉未声明域名）。
	callResp := httpRPC(specs[0].URL, specs[0].Headers["Authorization"], map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "echo", "arguments": map[string]any{"msg": "hello"}},
	})
	var env mcpCallEnvelope
	require.NoError(t, json.NewDecoder(callResp.Body).Decode(&env))
	_ = callResp.Body.Close()
	assert.False(t, env.Result.IsError)
	require.Len(t, env.Result.Content, 2)
	assert.Equal(t, "echo:hello", env.Result.Content[0].Text)
	assert.Equal(t, "image", env.Result.Content[1].Type)

	require.Len(t, pages.pages, 1)
	assert.Contains(t, pages.pages[0].HTML, "Echo UI")
	assert.Equal(t, []string{"https://api.example.com"}, pages.pages[0].Domains)
	callID := pages.pages[0].CallID

	// 3. 真实 HTTP plugin-skills 读取技能主文件与附带文件。
	skResp := httpRPC(specs[1].URL, specs[1].Headers["Authorization"], map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "echo", "skill": "quickstart", "path": "extra.txt"}},
	})
	var skEnv mcpCallEnvelope
	require.NoError(t, json.NewDecoder(skResp.Body).Decode(&skEnv))
	_ = skResp.Body.Close()
	assert.False(t, skEnv.Result.IsError)
	assert.Equal(t, "Extra guide", skEnv.Result.Content[0].Text)

	// 4. CallFromPage：隐藏但 app 可见的 hidden_app 经审批放行（入参密钥被遮盖）；model_only 与 agentre_events 被拒绝。
	hiddenRes, err := gate.CallFromPage(ctx, "conv-e2e", "plg-e2e", callID, "hidden_app", json.RawMessage(`{"val":"tok_e2e_secret_value"}`))
	require.NoError(t, err)
	assert.False(t, hiddenRes.IsError)
	assert.Contains(t, string(hiddenRes.ResultJSON), "hidden_app:tok_e2e_secret_value")
	require.Equal(t, 1, apv.count())
	assert.Equal(t, "••••", apv.requests[0].Request.ToolInput["val"])

	modelOnlyRes, err := gate.CallFromPage(ctx, "conv-e2e", "plg-e2e", callID, "model_only", nil)
	require.NoError(t, err)
	assert.True(t, modelOnlyRes.IsError)

	eventRes, err := gate.CallFromPage(ctx, "conv-e2e", "plg-e2e", callID, pluginhost.EventToolName, nil)
	require.NoError(t, err)
	assert.True(t, eventRes.IsError)

	// 5. ForgetSession 后旧令牌立刻失效（401）。
	gate.ForgetSession("conv-e2e")
	afterForget := httpRPC(specs[0].URL, specs[0].Headers["Authorization"], map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/list",
	})
	assert.Equal(t, http.StatusUnauthorized, afterForget.StatusCode)
	_ = afterForget.Body.Close()

	// 清理测试中生成的非关键检查（避免未使用 import 误报）。
	assert.True(t, strings.HasPrefix(specs[0].URL, httpSrv.URL))
}
