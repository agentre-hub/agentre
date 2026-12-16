package pluginhost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func countAlivePIDs(t *testing.T, stateDir, tag string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "starts-"+tag+".log")) //nolint:gosec // G304: 读取测试临时目录日志
	if err != nil {
		return 0
	}
	seen := make(map[int]struct{})
	alive := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || pid <= 0 {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		proc, err := os.FindProcess(pid)
		if err != nil {
			continue
		}
		if err := proc.Signal(syscall.Signal(0)); err == nil {
			alive++
		}
	}
	return alive
}

// TestDefect3_CallerCancellationDoesNotBreakOthers 验证：
// 1) 刷新令牌时第一个调用方取消 ctx，第二个调用方仍能完成刷新且不清空登录；
// 2) 空闲唤醒时第一个调用方取消 ctx，第二个调用方仍能成功且插件不变成 failed。
func TestDefect3_CallerCancellationDoesNotBreakOthers(t *testing.T) {
	t.Run("oauth refresh survives first caller cancel", func(t *testing.T) {
		clk := newFakeClock()
		releaseRefresh := make(chan struct{})
		refreshStarted := make(chan struct{}, 1)

		authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case refreshStarted <- struct{}{}:
			default:
			}
			<-releaseRefresh
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-after-cancel-secret",
				"refresh_token": "ref-after-cancel-secret",
				"token_type":    "Bearer",
				"expires_in":    120,
			})
		}))
		defer authSrv.Close()

		mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "c3", Version: "1.0.0"}, nil)
		mcpSrv.AddTool(&mcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
		})
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)
		httpSrv := httptest.NewServer(handler)
		defer httpSrv.Close()

		secrets := newMemSecretStore()
		rec := oauthRecord{ //nolint:gosec // G101: 测试用假令牌
			Issuer:        authSrv.URL,
			Resource:      httpSrv.URL + "/mcp",
			TokenEndpoint: authSrv.URL + "/token",
			ClientID:      "cid-c3",
			AccessToken:   "tok-old-secret",
			RefreshToken:  "ref-old-secret",
			ExpiresAt:     clk.Now().Add(120 * time.Second),
		}
		raw, _ := json.Marshal(rec)
		_ = secrets.Set("p-c3", OAuthSecretKey, string(raw))

		h := New(Options{Secrets: secrets, Clock: clk, ConnectTimeout: 5 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()

		h.Apply([]Definition{{
			SyncID:   "p-c3",
			Key:      "c3",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: httpSrv.URL + "/mcp"}},
			},
		}})

		clk.Advance(130 * time.Second) // 已过期，必须走 refresh

		ctx1, cancel1 := context.WithCancel(context.Background())
		err1Ch := make(chan error, 1)
		go func() {
			_, err := h.Call(ctx1, "p-c3", "ping", nil)
			err1Ch <- err
		}()

		<-refreshStarted
		err2Ch := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-c3", "ping", nil)
			err2Ch <- err
		}()

		time.Sleep(20 * time.Millisecond)
		cancel1()
		if err1 := <-err1Ch; err1 == nil {
			t.Fatal("expected caller 1 to fail on cancel")
		}
		close(releaseRefresh)

		if err2 := <-err2Ch; err2 != nil {
			t.Fatalf("caller 2 failed after caller 1 canceled: %v", err2)
		}
		if st := h.Status("p-c3"); st.State != StateReady {
			t.Fatalf("state = %q, want ready", st.State)
		}
	})

	t.Run("wakeIdleEntry survives first caller cancel", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		srv := helperStdioServer(t, "slow_serve", stateDir, "wake-c3")
		srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "250"

		h := New(Options{
			Clock:          clk,
			IdleTimeout:    10 * time.Minute,
			ConnectTimeout: 5 * time.Second,
		})
		defer func() { _ = h.Close(context.Background()) }()

		h.Apply([]Definition{{
			SyncID:   "p-wake",
			Key:      "wake",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: false,
			Plugin: &pluginspec.Plugin{
				Name:    "wake",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{"main": srv},
			},
		}})
		_ = h.WaitSettled(context.Background())

		// 触发空闲停止（等待 runIdleLoop 注册时钟后再推进）。
		time.Sleep(20 * time.Millisecond)
		clk.Advance(11 * time.Minute)
		deadline := time.Now().Add(2 * time.Second)
		for !h.isIdleStopped("p-wake") && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !h.isIdleStopped("p-wake") {
			t.Fatal("expected idle stopped")
		}

		ctx1, cancel1 := context.WithCancel(context.Background())
		err1Ch := make(chan error, 1)
		go func() {
			_, err := h.Call(ctx1, "p-wake", "echo", json.RawMessage(`{"msg":"c1"}`))
			err1Ch <- err
		}()

		time.Sleep(40 * time.Millisecond)
		err2Ch := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-wake", "echo", json.RawMessage(`{"msg":"c2"}`))
			err2Ch <- err
		}()

		time.Sleep(20 * time.Millisecond)
		cancel1()
		if err1 := <-err1Ch; err1 == nil {
			t.Fatal("expected caller 1 to fail on cancel")
		}

		if err2 := <-err2Ch; err2 != nil {
			t.Fatalf("caller 2 failed during wake after caller 1 canceled: %v", err2)
		}
		if st := h.Status("p-wake"); st.State != StateReady {
			t.Fatalf("state after caller 1 cancel during wake = %q, want ready", st.State)
		}
	})
}

// TestDefect4_SerializedReconcileNoLeakedChildren 验证：
// 1) 并发 Retry + Apply 后最多只存活 1 个子进程；
// 2) 连接慢服务期间移除插件 → 0 个子进程存活；
// 3) 连接慢服务期间 Close → 0 个子进程存活且在有界时间内返回。
func TestDefect4_SerializedReconcileNoLeakedChildren(t *testing.T) {
	t.Run("concurrent Retry and Apply leaves exactly one child", func(t *testing.T) {
		stateDir := t.TempDir()
		srv := helperStdioServer(t, "slow_serve", stateDir, "conc")
		srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "150"

		h := New(Options{ConnectTimeout: 5 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()

		def := Definition{
			SyncID:   "p-conc",
			Key:      "conc",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "conc",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{"main": srv},
			},
		}
		h.Apply([]Definition{def})

		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				h.Retry(context.Background(), "p-conc")
			}()
			go func(idx int) {
				defer wg.Done()
				d := def
				d.Version = "1.0." + strconv.Itoa(idx)
				h.Apply([]Definition{d})
			}(i)
		}
		wg.Wait()
		_ = h.WaitSettled(context.Background())
		time.Sleep(100 * time.Millisecond)

		if alive := countAlivePIDs(t, stateDir, "conc"); alive != 1 {
			t.Fatalf("alive child processes = %d, want 1", alive)
		}
	})

	t.Run("remove while connecting slow server leaves zero children", func(t *testing.T) {
		stateDir := t.TempDir()
		srv := helperStdioServer(t, "slow_serve", stateDir, "rm-slow")
		srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "5000"

		h := New(Options{ConnectTimeout: 10 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()

		h.Apply([]Definition{{
			SyncID:   "p-rm-slow",
			Key:      "rm-slow",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "rm-slow",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{"main": srv},
			},
		}})

		deadline := time.Now().Add(2 * time.Second)
		for countAlivePIDs(t, stateDir, "rm-slow") == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}

		// 连接尚未完成时移除该插件。
		h.Apply(nil)
		_ = h.WaitSettled(context.Background())
		time.Sleep(150 * time.Millisecond)
		if alive := countAlivePIDs(t, stateDir, "rm-slow"); alive != 0 {
			t.Fatalf("alive child processes after remove while connecting = %d, want 0", alive)
		}
	})

	t.Run("Close while connecting slow server returns in bounded time with zero children", func(t *testing.T) {
		stateDir := t.TempDir()
		srv := helperStdioServer(t, "slow_serve", stateDir, "close-slow")
		srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "5000"

		h := New(Options{ConnectTimeout: 10 * time.Second})
		doneApply := make(chan struct{})
		go func() {
			h.Apply([]Definition{{
				SyncID:   "p-slow-close",
				Key:      "slow-close",
				Version:  "1.0.0",
				Enabled:  true,
				Resident: true,
				Plugin: &pluginspec.Plugin{
					Name:    "slow-close",
					Version: "1.0.0",
					Servers: map[string]pluginspec.MCPServer{"main": srv},
				},
			}})
			close(doneApply)
		}()

		// 等子进程真正起起来。
		deadline := time.Now().Add(2 * time.Second)
		for countAlivePIDs(t, stateDir, "close-slow") == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}

		start := time.Now()
		_ = h.Close(context.Background())
		elapsed := time.Since(start)
		if elapsed > 2*time.Second {
			t.Fatalf("Close took %v, want < 2s", elapsed)
		}
		<-doneApply
		time.Sleep(150 * time.Millisecond)
		if alive := countAlivePIDs(t, stateDir, "close-slow"); alive != 0 {
			t.Fatalf("alive child processes after Close = %d, want 0", alive)
		}
	})
}

// TestDefect6_FailedPluginNotRestartedByUnchangedApply 验证处于 StateFailed 的插件在未变更的 Apply 下不会重启。
func TestDefect6_FailedPluginNotRestartedByUnchangedApply(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	h := New(Options{ConnectTimeout: 2 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	def := Definition{
		SyncID:   "p-fail",
		Key:      "fail",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: srv.URL + "/mcp"}},
		},
	}
	h.Apply([]Definition{def})
	_ = h.WaitSettled(context.Background())
	if st := h.Status("p-fail"); st.State != StateFailed {
		t.Fatalf("state = %q, want failed", st.State)
	}
	afterFirst := hits.Load()

	// 再次 Apply 相同定义：不得重新发起连接。
	h.Apply([]Definition{def})
	_ = h.WaitSettled(context.Background())
	if hits.Load() != afterFirst {
		t.Fatalf("unchanged Apply restarted failed plugin: hits before=%d after=%d", afterFirst, hits.Load())
	}

	// Retry 应当重新连接。
	h.Retry(context.Background(), "p-fail")
	if hits.Load() <= afterFirst {
		t.Fatalf("Retry did not attempt reconnect: hits=%d", hits.Load())
	}
}

// TestDefect10_CSPDomainsIntersectWithDeclared 验证 PageResource.CSPDomains 与 manifest 的 agentre.domains 求交集，未声明的被丢弃并仅记一次日志。
func TestDefect10_CSPDomainsIntersectWithDeclared(t *testing.T) {
	stateDir := t.TempDir()
	h := New(Options{ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	// helper_test.go 的 ui://echo/view 返回 https://api.example.com 与 https://cdn.example.com；
	// 这里只声明 api.example.com（忽略 scheme 比较 host），cdn.example.com 应被丢弃且仅记一次日志。
	h.Apply([]Definition{{
		SyncID:   "p-csp",
		Key:      "csp",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Plugin: &pluginspec.Plugin{
			Name:    "csp",
			Version: "1.0.0",
			Agentre: pluginspec.AgentreExtension{
				Domains: []string{"api.example.com"},
			},
			Servers: map[string]pluginspec.MCPServer{
				"main": helperStdioServer(t, "serve", stateDir, "csp"),
			},
		},
	}})

	page, err := h.ReadResource(context.Background(), "p-csp", "ui://echo/view")
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if len(page.CSPDomains) != 1 || !strings.Contains(page.CSPDomains[0], "api.example.com") {
		t.Fatalf("CSPDomains = %v, want only api.example.com", page.CSPDomains)
	}

	// 再读一次，日志里对 cdn.example.com 的丢弃记录只能出现一次。
	if _, err := h.ReadResource(context.Background(), "p-csp", "ui://echo/view"); err != nil {
		t.Fatalf("ReadResource 2: %v", err)
	}
	logs := h.Log("p-csp")
	if count := strings.Count(logs, "cdn.example.com"); count != 1 {
		t.Fatalf("expected undeclared domain logged once, got count=%d in log=%q", count, logs)
	}
}

// TestDefect5_AsyncApplyWaitSettledAndCallWaits 验证：
// 1) Apply 立即返回（不阻塞在慢插件上）；
// 2) 新插件首次连接期间状态为 StateStopped + Reason "starting"，完成后触发 OnChange；
// 3) 连接期间到达的 Call 会等待（≤ RestartWaitTimeout）并成功，而不是立刻失败；
// 4) WaitSettled 等待全部插件收敛。
func TestDefect5_AsyncApplyWaitSettledAndCallWaits(t *testing.T) {
	stateDir := t.TempDir()
	srv := helperStdioServer(t, "slow_serve", stateDir, "async-apply")
	srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "350"

	changed := make(chan string, 10)
	h := New(Options{
		ConnectTimeout:     5 * time.Second,
		RestartWaitTimeout: 3 * time.Second,
		OnChange: func(syncID string) {
			select {
			case changed <- syncID:
			default:
			}
		},
	})
	defer func() { _ = h.Close(context.Background()) }()

	start := time.Now()
	h.Apply([]Definition{{
		SyncID:   "p-async",
		Key:      "async",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Plugin: &pluginspec.Plugin{
			Name:    "async",
			Version: "1.0.0",
			Servers: map[string]pluginspec.MCPServer{"main": srv},
		},
	}})
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("Apply blocked for %v, want async return < 200ms", elapsed)
	}

	st := h.Status("p-async")
	if st.State != StateStopped || st.Reason != "starting" {
		t.Fatalf("initial brand-new status = %+v, want StateStopped + Reason 'starting'", st)
	}

	// 连接期间发起的 Call 应当等待连接完成并成功。
	res, err := h.Call(context.Background(), "p-async", "echo", json.RawMessage(`{"msg":"waited"}`))
	if err != nil {
		t.Fatalf("Call while connecting failed: %v", err)
	}
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("unexpected Call result: %+v", res)
	}

	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}
	if st := h.Status("p-async"); st.State != StateReady {
		t.Fatalf("settled state = %q, want ready", st.State)
	}
	select {
	case id := <-changed:
		if id != "p-async" {
			t.Fatalf("OnChange got %q, want p-async", id)
		}
	case <-time.After(time.Second):
		t.Fatal("expected OnChange to fire on completion")
	}
}

// TestDefect8_DeliverEventBatchAndContext 验证 Deliver 遵循契约 §10：
// EventBatch{Events, Context}、Owned 字段、空 Events + 非空 Context 仍投递、空 Context 被省略、Raw 覆盖。
func TestDefect8_DeliverEventBatchAndContext(t *testing.T) {
	stateDir := t.TempDir()
	h := New(Options{ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:   "p-ev8",
		Key:      "ev8",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Plugin: &pluginspec.Plugin{
			Name:    "ev8",
			Version: "1.0.0",
			Servers: map[string]pluginspec.MCPServer{
				"main": helperStdioServer(t, "serve", stateDir, "ev8"),
			},
		},
	}})
	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}

	// 1) Events + Owned + Raw + Context 全部投递。
	ctxJSON := json.RawMessage(`{"people":[{"externalId":"u1","name":"Alice"}],"can":{"reply":true}}`)
	accepted, err := h.Deliver(context.Background(), "p-ev8", EventBatch{
		Events: []Event{
			{ID: "e1", Kind: "turn.ended", At: 1000, Owned: true},
			{ID: "e2", Kind: "ignored", At: 1001, Raw: json.RawMessage(`{"id":"e2","kind":"custom","owned":false}`)},
		},
		Context: ctxJSON,
	})
	if err != nil {
		t.Fatalf("Deliver 1: %v", err)
	}
	if len(accepted) != 2 || accepted[0] != "e1" || accepted[1] != "e2" {
		t.Fatalf("accepted = %v, want [e1 e2]", accepted)
	}
	rawArgs, err := os.ReadFile(filepath.Join(stateDir, "last-events-ev8.json")) //nolint:gosec // G304: 读取测试临时目录输出
	if err != nil {
		t.Fatalf("read last-events: %v", err)
	}
	var got1 map[string]json.RawMessage
	if err := json.Unmarshal(rawArgs, &got1); err != nil {
		t.Fatalf("unmarshal args: %v", err)
	}
	if _, hasCtx := got1["context"]; !hasCtx {
		t.Fatalf("expected context in tool args, got %s", rawArgs)
	}
	if !strings.Contains(string(got1["events"]), `"owned":true`) {
		t.Fatalf("expected owned:true in events, got %s", got1["events"])
	}
	if !strings.Contains(string(got1["events"]), `"kind":"custom"`) {
		t.Fatalf("expected Raw override in events, got %s", got1["events"])
	}

	// 2) 空 Events + 非空 Context 也必须投递。
	_ = os.Remove(filepath.Join(stateDir, "last-events-ev8.json"))
	if _, err := h.Deliver(context.Background(), "p-ev8", EventBatch{Context: ctxJSON}); err != nil {
		t.Fatalf("Deliver empty events with context: %v", err)
	}
	rawArgs2, err := os.ReadFile(filepath.Join(stateDir, "last-events-ev8.json")) //nolint:gosec // G304: 读取测试临时目录输出
	if err != nil {
		t.Fatalf("expected empty events + non-empty context to be delivered: %v", err)
	}
	var got2 map[string]json.RawMessage
	_ = json.Unmarshal(rawArgs2, &got2)
	if string(got2["events"]) != "[]" {
		t.Fatalf("expected events:[], got %s", got2["events"])
	}
	if _, hasCtx := got2["context"]; !hasCtx {
		t.Fatalf("expected context present, got %s", rawArgs2)
	}

	// 3) 非空 Events + 空 Context → context 键被省略。
	if _, err := h.Deliver(context.Background(), "p-ev8", EventBatch{Events: []Event{{ID: "e3", Kind: "turn.ended", At: 1002}}}); err != nil {
		t.Fatalf("Deliver without context: %v", err)
	}
	rawArgs3, _ := os.ReadFile(filepath.Join(stateDir, "last-events-ev8.json")) //nolint:gosec // G304: 读取测试临时目录输出
	var got3 map[string]json.RawMessage
	_ = json.Unmarshal(rawArgs3, &got3)
	if _, hasCtx := got3["context"]; hasCtx {
		t.Fatalf("expected context omitted when empty, got %s", rawArgs3)
	}
}

// TestDefect9_ResultPreservesMeta 验证 Call 返回的 Result.Meta 原样保留了工具结果的 _meta。
func TestDefect9_ResultPreservesMeta(t *testing.T) {
	stateDir := t.TempDir()
	h := New(Options{ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:   "p-meta",
		Key:      "meta",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Plugin: &pluginspec.Plugin{
			Name:    "meta",
			Version: "1.0.0",
			Servers: map[string]pluginspec.MCPServer{
				"main": helperStdioServer(t, "serve", stateDir, "meta"),
			},
		},
	}})
	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}

	res, err := h.Call(context.Background(), "p-meta", "echo", json.RawMessage(`{"msg":"hi"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(res.Meta) == 0 {
		t.Fatalf("Result.Meta is empty, want verbatim _meta")
	}
	var m map[string]any
	if err := json.Unmarshal(res.Meta, &m); err != nil {
		t.Fatalf("unmarshal Result.Meta: %v", err)
	}
	if m["traceId"] != "trace-42" {
		t.Fatalf("Result.Meta[traceId] = %v, want trace-42 (raw=%s)", m["traceId"], res.Meta)
	}
}

// 已就绪的插件正在换代重连时，又来一次内容相同的 Apply（同步每次都会触发）：
// 先前那次连接作废后必须补连，不能停在「显示就绪、其实没有连接」。
func TestApply_GivenSameDefinitionArrivesDuringReconnect_ThenPluginEndsConnected(t *testing.T) {
	stateDir := t.TempDir()
	srv := helperStdioServer(t, "slow_serve", stateDir, "re")
	srv.Env["AGENTRE_PLUGINHOST_HELPER_DELAY_MS"] = "300"

	h := New(Options{ConnectTimeout: 5 * time.Second})
	defer func() { _ = h.Close(context.Background()) }()

	def := Definition{
		SyncID: "p-re", Key: "re", Version: "1.0.0", Enabled: true, Resident: true,
		Plugin: &pluginspec.Plugin{Name: "re", Version: "1.0.0", Servers: map[string]pluginspec.MCPServer{"main": srv}},
	}
	applyAndWait(t, h, []Definition{def})

	def.Version = "1.0.1"
	h.Apply([]Definition{def})
	waitForCondition(t, 3*time.Second, "second child started", func() bool { return len(readStartPIDs(t, stateDir, "re")) == 2 })
	h.Apply([]Definition{def})
	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatal(err)
	}

	if st := h.Status("p-re"); st.State != StateReady || st.Version != "1.0.1" {
		t.Fatalf("status = %+v, want ready 1.0.1", st)
	}
	if alive := countAlivePIDs(t, stateDir, "re"); alive != 1 {
		t.Fatalf("alive child processes = %d, want 1", alive)
	}
}
