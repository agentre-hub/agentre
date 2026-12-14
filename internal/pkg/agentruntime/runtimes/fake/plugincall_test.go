package fake

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestRun_PluginCallDirectiveInvokesInjectedMCPServer(t *testing.T) {
	var gotAuth string
	var gotMethod string
	var gotTool string
	var gotArgs map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var rpc struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&rpc))
		gotMethod = rpc.Method
		gotTool = rpc.Params.Name
		gotArgs = rpc.Params.Arguments
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result": map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": "secret-sha256:abcdef01"},
				},
				"isError": false,
			},
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 9,
		UserText:  `e2e-plugin-call:demo-mcp:write_note:{"note":"hello"}`,
		MCPServers: []agentruntime.MCPServerSpec{{
			Name:    "plugin-demo-mcp",
			URL:     srv.URL,
			Headers: map[string]string{"Authorization": "Bearer test-tok"},
			Tools:   []string{"read_info", "write_note"},
		}},
	})
	require.NoError(t, err)

	var text string
	var toolCalls []agentruntime.ToolCall
	var toolResults []agentruntime.ToolResult
	var sawDone bool
	for ev := range events {
		switch e := ev.(type) {
		case agentruntime.TextDelta:
			text += e.Text
		case agentruntime.ToolCall:
			toolCalls = append(toolCalls, e)
		case agentruntime.ToolResult:
			toolResults = append(toolResults, e)
		case agentruntime.Done:
			sawDone = true
		}
	}

	assert.Equal(t, "Bearer test-tok", gotAuth)
	assert.Equal(t, "tools/call", gotMethod)
	assert.Equal(t, "write_note", gotTool)
	assert.Equal(t, map[string]any{"note": "hello"}, gotArgs)
	require.Len(t, toolCalls, 1)
	assert.Equal(t, "plugin-demo-mcp__write_note", toolCalls[0].Name)
	require.Len(t, toolResults, 1)
	assert.Equal(t, toolCalls[0].ID, toolResults[0].ToolCallID)
	assert.False(t, toolResults[0].IsError)
	assert.Equal(t, "secret-sha256:abcdef01", toolResults[0].Content)
	assert.Contains(t, text, "e2e-plugin-result:ok:secret-sha256:abcdef01")
	assert.True(t, sawDone)
}

func TestRun_PluginCallDirectiveReportsRefusalError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result": map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": "用户拒绝"},
				},
				"isError": true,
			},
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 10,
		UserText:  `e2e-plugin-call:demo-mcp:write_note:{"note":"denied"}`,
		MCPServers: []agentruntime.MCPServerSpec{{
			Name:    "plugin-demo-mcp",
			URL:     srv.URL,
			Headers: map[string]string{"Authorization": "Bearer test-tok"},
			Tools:   []string{"write_note"},
		}},
	})
	require.NoError(t, err)

	var text string
	var toolResults []agentruntime.ToolResult
	for ev := range events {
		switch e := ev.(type) {
		case agentruntime.TextDelta:
			text += e.Text
		case agentruntime.ToolResult:
			toolResults = append(toolResults, e)
		}
	}

	require.Len(t, toolResults, 1)
	assert.True(t, toolResults[0].IsError)
	assert.Equal(t, "用户拒绝", toolResults[0].Content)
	assert.Contains(t, text, "e2e-plugin-result:error:用户拒绝")
}

func TestRun_PluginCallDirectiveMissingServerReportsDiagnostic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 11,
		UserText:  `e2e-plugin-call:missing-mcp:write_note:{"note":"x"}`,
	})
	require.NoError(t, err)

	var text string
	var sawDone bool
	for ev := range events {
		switch e := ev.(type) {
		case agentruntime.TextDelta:
			text += e.Text
		case agentruntime.Done:
			sawDone = true
		}
	}

	assert.Contains(t, text, "e2e-plugin-result:missing:missing-mcp/write_note")
	assert.True(t, sawDone)
}

func TestRun_PluginCallDirectiveStopsOnContextCancel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	events, _, err := New().Run(ctx, agentruntime.RunRequest{
		SessionID: 12,
		UserText:  `e2e-plugin-call:demo-mcp:write_note:{"note":"block"}`,
		MCPServers: []agentruntime.MCPServerSpec{{
			Name:  "plugin-demo-mcp",
			URL:   srv.URL,
			Tools: []string{"write_note"},
		}},
	})
	require.NoError(t, err)

	doneCh := make(chan bool, 1)
	go func() {
		var sawDone bool
		for ev := range events {
			if _, ok := ev.(agentruntime.Done); ok {
				sawDone = true
			}
		}
		doneCh <- sawDone
	}()

	select {
	case <-started:
	case <-time.After(1 * time.Second):
		cancel()
		t.Fatal("timed out waiting for fake runtime to invoke MCP server")
	}
	cancel()

	assert.False(t, <-doneCh)
}
