package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

const (
	helperEnvMode     = "AGENTRE_PLUGINHOST_HELPER_MODE"
	helperEnvStateDir = "AGENTRE_PLUGINHOST_HELPER_STATE_DIR"
	helperEnvTag      = "AGENTRE_PLUGINHOST_HELPER_TAG"
)

func applyAndWait(t *testing.T, h *Host, defs []Definition) {
	t.Helper()
	h.Apply(defs)
	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}
}

// TestHelperMCPProcess 通过 re-exec 模式启动真实的假 MCP stdio 进程。
func TestHelperMCPProcess(t *testing.T) {
	mode := os.Getenv(helperEnvMode)
	if mode == "" {
		return
	}
	go exitWithParent()
	runHelperMCPProcess(mode)
	os.Exit(0)
}

// exitWithParent 在测试进程消失后退出。测试超时或 panic 时宿主来不及停止子进程，
// 而个别场景故意不读标准输入，看不到它关闭。
func exitWithParent() {
	parent := os.Getppid()
	for os.Getppid() == parent {
		time.Sleep(200 * time.Millisecond)
	}
	os.Exit(0)
}

func runHelperMCPProcess(mode string) {
	stateDir := os.Getenv(helperEnvStateDir)
	tag := os.Getenv(helperEnvTag)
	if tag == "" {
		tag = "default"
	}

	if stateDir != "" {
		// 记录启动次数与 PID，方便测试断言是否被重启或共用同一进程。
		startLog := filepath.Join(stateDir, "starts-"+tag+".log")
		f, err := os.OpenFile(startLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: 测试辅助子进程写临时状态目录
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
		}
	}

	switch mode {
	case "crash_on_start":
		if sec := os.Getenv("API_SECRET"); sec != "" {
			_, _ = fmt.Fprintf(os.Stderr, "boot failed with secret=%s\n", sec)
		} else {
			_, _ = fmt.Fprintln(os.Stderr, "boot failed immediately")
		}
		os.Exit(2)
	case "bad_handshake":
		_, _ = fmt.Fprintln(os.Stdout, "not-valid-jsonrpc-handshake")
		_, _ = fmt.Fprintln(os.Stderr, "bad handshake stderr")
		os.Exit(1)
	case "crash_once_then_ok":
		marker := filepath.Join(stateDir, "crashed-once-"+tag)
		if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) { //nolint:gosec // G703: 测试辅助子进程写临时目录
			_ = os.WriteFile(marker, []byte("1"), 0o600) //nolint:gosec // G703: 测试辅助子进程写临时目录
			_, _ = fmt.Fprintln(os.Stderr, "first boot intentional crash")
			os.Exit(1)
		}
		serveFakeStdioMCP(stateDir, tag)
	case "serve":
		serveFakeStdioMCP(stateDir, tag)
	case "slow_serve":
		delay := 300 * time.Millisecond
		if raw := os.Getenv("AGENTRE_PLUGINHOST_HELPER_DELAY_MS"); raw != "" {
			if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 {
				delay = time.Duration(ms) * time.Millisecond
			}
		}
		time.Sleep(delay)
		serveFakeStdioMCP(stateDir, tag)
	case "serve_b":
		serveFakeStdioMCPSecondary(stateDir, tag)
	case "serve_calls":
		pluginhosttest.ServeStdio(stateDir)
	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(3)
	}
}

func serveFakeStdioMCP(stateDir, tag string) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-stdio-" + tag, Version: "1.0.0"}, nil)

	// 1. echo 工具：readOnly=true，带复杂 inputSchema 与 _meta.ui.resourceUri。
	echoSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"msg": map[string]any{"type": "string", "minLength": 1},
		},
		"required":             []any{"msg"},
		"additionalProperties": false,
	}
	srv.AddTool(&mcp.Tool{
		Name:        "echo",
		Title:       "Echo Message",
		Description: "Echo input back with pid",
		InputSchema: echoSchema,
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
				"ui":      map[string]any{"resourceUri": "ui://echo/view"},
				"traceId": "trace-42",
			},
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("echo:%s:pid=%d:cfg=%s", msg, os.Getpid(), os.Getenv("CONFIG_VAL"))},
			},
			StructuredContent: map[string]any{
				"msg":    msg,
				"pid":    os.Getpid(),
				"config": os.Getenv("CONFIG_VAL"),
			},
		}, nil
	})

	// 2. env_dump 工具：返回当前子进程环境变量，用于验证隔离与注入。
	srv.AddTool(&mcp.Tool{
		Name:        "env_dump",
		Description: "Dump process environment",
		InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		envMap := make(map[string]string)
		for _, kv := range os.Environ() {
			k, v, ok := strings.Cut(kv, "=")
			if ok {
				envMap[k] = v
			}
		}
		raw, _ := json.Marshal(envMap)
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
			StructuredContent: envMap,
		}, nil
	})

	// 3. slow 工具：写入 entered 标记文件并阻塞到 release 标记文件出现，用于测试在途调用与并发。
	srv.AddTool(&mcp.Tool{
		Name:        "slow",
		Description: "Block until release file appears",
		InputSchema: map[string]any{"type": "object"},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		id, _ := args["id"].(string)
		if id == "" {
			id = "default"
		}
		if stateDir != "" {
			_ = os.WriteFile(filepath.Join(stateDir, "entered-"+id), []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // G703: 测试辅助子进程写临时目录
			releaseFile := filepath.Join(stateDir, "release-"+id)
			for {
				if _, err := os.Stat(releaseFile); err == nil { //nolint:gosec // G703: 测试辅助子进程轮询临时释放文件
					break
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(10 * time.Millisecond):
				}
			}
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("slow-done:%s:cfg=%s:pid=%d", id, os.Getenv("CONFIG_VAL"), os.Getpid())},
			},
		}, nil
	})

	// 4. secret_stderr 工具：把配置密钥和身份令牌写到 stderr，测试日志遮盖。
	srv.AddTool(&mcp.Tool{
		Name:        "secret_stderr",
		Description: "Write secrets to stderr",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		_, _ = fmt.Fprintf(os.Stderr, "leaked api=%s ctl=%s\n", os.Getenv("API_SECRET"), os.Getenv("AGENTRE_CTL_TOKEN"))
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "logged"}},
		}, nil
	})

	// 5. hidden_only 工具：_meta.ui.visibility 不含 "model"。
	srv.AddTool(&mcp.Tool{
		Name:        "hidden_only",
		Description: "Hidden from model",
		InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []any{"app"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hidden-ok"}}}, nil
	})

	// 6. agentre_events 隐藏事件工具。
	srv.AddTool(&mcp.Tool{
		Name:        "agentre_events",
		Description: "Receive host events",
		InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []any{},
			},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if stateDir != "" {
			_ = os.WriteFile(filepath.Join(stateDir, "last-events-"+tag+".json"), req.Params.Arguments, 0o600) //nolint:gosec // G703: 测试辅助子进程写临时目录
		}
		var body struct {
			Events []struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
			} `json:"events"`
		}
		_ = json.Unmarshal(req.Params.Arguments, &body)
		accepted := make([]string, 0, len(body.Events))
		for _, ev := range body.Events {
			if ev.ID != "" {
				accepted = append(accepted, ev.ID)
			}
		}
		return &mcp.CallToolResult{
			StructuredContent: map[string]any{"accepted_ids": accepted},
			Content:           []mcp.Content{&mcp.TextContent{Text: "ok"}},
		}, nil
	})

	// 7. fail_tool 返回 isError=true。
	srv.AddTool(&mcp.Tool{
		Name:        "fail_tool",
		Description: "Return tool error",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "tool failed"}},
		}, nil
	})

	// 8. trigger_list_changed 动态添加工具并触发 tools/list_changed 通知。
	srv.AddTool(&mcp.Tool{
		Name:        "trigger_list_changed",
		Description: "Add a dynamic tool",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		srv.AddTool(&mcp.Tool{
			Name:        "dynamic_added",
			Description: "Added dynamically",
			InputSchema: map[string]any{"type": "object"},
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "dynamic-ok"}}}, nil
		})
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "triggered"}}}, nil
	})

	// 9. crash_now 立刻以非零状态退出，模拟运行中崩溃。
	srv.AddTool(&mcp.Tool{
		Name:        "crash_now",
		Description: "Exit immediately with code 1",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			_, _ = fmt.Fprintln(os.Stderr, "intentional crash")
			os.Exit(1)
		}()
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "crashing"}}}, nil
	})

	// 资源：ui://echo/view（合法页面 + CSP）与 ui://huge/page（超过 1 MiB）。
	srv.AddResource(&mcp.Resource{
		URI:      "ui://echo/view",
		Name:     "Echo View",
		MIMEType: "text/html",
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      "ui://echo/view",
					MIMEType: "text/html",
					Text:     "<html><body><h1>Echo</h1></body></html>",
					Meta: mcp.Meta{
						"ui": map[string]any{
							"csp": map[string]any{
								"connectDomains":  []any{"https://api.example.com"},
								"resourceDomains": []any{"https://cdn.example.com"},
							},
						},
					},
				},
			},
		}, nil
	})

	srv.AddResource(&mcp.Resource{
		URI:      "ui://huge/page",
		Name:     "Huge Page",
		MIMEType: "text/html",
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		huge := strings.Repeat("A", MaxResourceBytes+16)
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      "ui://huge/page",
					MIMEType: "text/html",
					Text:     huge,
				},
			},
		}, nil
	})

	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "stdio server error: %v\n", err)
		os.Exit(1)
	}
}

// serveFakeStdioMCPSecondary 用于测试多 server 插件的工具重名（echo 重名，beta_only 唯一）。
func serveFakeStdioMCPSecondary(_, tag string) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-stdio-b-" + tag, Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "Secondary echo",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "from-server-b"}}}, nil
	})
	srv.AddTool(&mcp.Tool{
		Name:        "beta_only",
		Description: "Only on server B",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "beta-only-ok"}}}, nil
	})
	_ = srv.Run(context.Background(), &mcp.StdioTransport{})
}

// ── 测试替身：可控时钟、内存密钥存储、身份签发器 ─────────────────────────────

type fakeTimer struct {
	deadline time.Time
	ch       chan time.Time
	fired    bool
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1_700_000_000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, &fakeTimer{
		deadline: c.now.Add(d),
		ch:       ch,
	})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	remaining := c.timers[:0]
	for _, tm := range c.timers {
		if !tm.fired && !tm.deadline.After(now) {
			tm.fired = true
			tm.ch <- now
			continue
		}
		if !tm.fired {
			remaining = append(remaining, tm)
		}
	}
	c.timers = remaining
	c.mu.Unlock()
}

func (c *fakeClock) PendingTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

type memSecretStore struct {
	mu   sync.Mutex
	data map[string]map[string]string
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{data: make(map[string]map[string]string)}
}

func (s *memSecretStore) Get(syncID, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data[syncID]
	if m == nil {
		return "", false, nil
	}
	v, ok := m[key]
	return v, ok, nil
}

func (s *memSecretStore) Set(syncID, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data[syncID] == nil {
		s.data[syncID] = make(map[string]string)
	}
	s.data[syncID][key] = value
	return nil
}

func (s *memSecretStore) Delete(syncID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.data[syncID]; m != nil {
		delete(m, key)
	}
	return nil
}

func (s *memSecretStore) Keys(syncID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data[syncID]
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type fakeIdentityIssuer struct {
	mu      sync.Mutex
	issued  map[string]int
	revoked map[string]int
	token   string
}

func newFakeIdentityIssuer(token string) *fakeIdentityIssuer {
	return &fakeIdentityIssuer{
		issued:  make(map[string]int),
		revoked: make(map[string]int),
		token:   token,
	}
}

func (f *fakeIdentityIssuer) Issue(syncID string) (IdentityLease, error) {
	f.mu.Lock()
	f.issued[syncID]++
	tok := f.token
	f.mu.Unlock()
	return IdentityLease{
		Env: []string{
			"AGENTRE_CTL_ENDPOINT=http://127.0.0.1:19999/ctl",
			"AGENTRE_CTL_TOKEN=" + tok,
		},
		Secrets: []string{tok},
		Revoke: func() {
			f.mu.Lock()
			f.revoked[syncID]++
			f.mu.Unlock()
		},
	}, nil
}

func (f *fakeIdentityIssuer) IssuedCount(syncID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued[syncID]
}

func (f *fakeIdentityIssuer) RevokedCount(syncID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revoked[syncID]
}

// helperStdioServer 返回使用当前测试二进制 re-exec 的 MCPServer 配置。
func helperStdioServer(t *testing.T, mode, stateDir, tag string) pluginspec.MCPServer {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return pluginspec.MCPServer{
		Type:    pluginspec.ServerTypeStdio,
		Command: exe,
		Args:    []string{"-test.run=^TestHelperMCPProcess$"},
		Env: map[string]string{
			helperEnvMode:     mode,
			helperEnvStateDir: stateDir,
			helperEnvTag:      tag,
		},
	}
}

func readStartPIDs(t *testing.T, stateDir, tag string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "starts-"+tag+".log")) //nolint:gosec // G304: 测试读取临时目录日志
	if err != nil {
		return nil
	}
	var pids []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			pids = append(pids, s)
		}
	}
	return pids
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func newTestStreamableMCPHandler(t *testing.T, onCall func(r *http.Request)) http.Handler {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-http-mcp", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Title:       "Ping",
		Description: "HTTP ping tool",
		InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "pong"}},
		}, nil
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onCall != nil {
			onCall(r)
		}
		mcpHandler.ServeHTTP(w, r)
	})
}
