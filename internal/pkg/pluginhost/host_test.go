package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestHost_StatusOrderAndValidation(t *testing.T) {
	t.Run("Given missing plugin dir When Apply runs Then status is failed with reason", func(t *testing.T) {
		h := New(Options{})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-missing",
			Key:     "missing",
			Name:    "Missing",
			Version: "1.0.0",
			Enabled: true,
			Dir:     filepath.Join(t.TempDir(), "does-not-exist"),
		}})

		st := h.Status("p-missing")
		if st.State != StateFailed {
			t.Fatalf("State = %q, want %q", st.State, StateFailed)
		}
		if st.Reason == "" {
			t.Fatal("expected non-empty Reason for missing files")
		}
	})

	t.Run("Given missing required config and secret When Apply runs Then status is needs_config listing keys and SecretsSet excludes _oauth", func(t *testing.T) {
		secrets := newMemSecretStore()
		_ = secrets.Set("p-cfg", "OPTIONAL_SEC", "opt-val")
		_ = secrets.Set("p-cfg", OAuthSecretKey, `{"access_token":"tok"}`)

		h := New(Options{Secrets: secrets})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-cfg",
			Key:     "cfg",
			Name:    "Cfg",
			Version: "1.0.0",
			Enabled: true,
			Plugin: &pluginspec.Plugin{
				Name:    "cfg",
				Version: "1.0.0",
				Agentre: pluginspec.AgentreExtension{
					Config: []pluginspec.ConfigField{
						{Key: "REGION", Required: true},
						{Key: "API_TOKEN", Secret: true, Required: true},
						{Key: "OPTIONAL_SEC", Secret: true, Required: false},
						{Key: "WITH_DEFAULT", Required: true, Default: "us-east"},
					},
				},
				Servers: map[string]pluginspec.MCPServer{
					"main": {Type: pluginspec.ServerTypeStdio, Command: "definitely-not-installed-binary-xyz"},
				},
			},
		}})

		st := h.Status("p-cfg")
		if st.State != StateNeedsConfig {
			t.Fatalf("State = %q, want %q (reason=%q)", st.State, StateNeedsConfig, st.Reason)
		}
		if got := strings.Join(st.MissingConfig, ","); got != "REGION,API_TOKEN" {
			t.Fatalf("MissingConfig = %v, want [REGION API_TOKEN]", st.MissingConfig)
		}
		if got := strings.Join(st.SecretsSet, ","); got != "OPTIONAL_SEC" {
			t.Fatalf("SecretsSet = %v, want [OPTIONAL_SEC] (excluding _oauth)", st.SecretsSet)
		}
	})

	t.Run("Given HTTP 401 without configured headers When Apply runs Then status is needs_login", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer ts.Close()

		h := New(Options{HTTPClient: ts.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-http-401",
			Key:     "remote-oauth",
			Name:    "Remote OAuth",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: ts.URL},
				},
			},
		}})

		st := h.Status("p-http-401")
		if st.State != StateNeedsLogin {
			t.Fatalf("State = %q, want %q (reason=%q)", st.State, StateNeedsLogin, st.Reason)
		}
	})

	t.Run("Given HTTP 401 WITH configured headers When Apply runs Then status is needs_config", func(t *testing.T) {
		var gotAuth string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer ts.Close()

		secrets := newMemSecretStore()
		_ = secrets.Set("p-http-pat", "PAT", "bad-token-12345")

		h := New(Options{Secrets: secrets, HTTPClient: ts.Client()})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-http-pat",
			Key:     "github",
			Name:    "GitHub",
			Version: "1.0.0",
			Enabled: true,
			Manifest: &syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{
					{Name: "api", Type: pluginspec.ServerTypeHTTP, URL: ts.URL},
				},
				Config: []syncwire.PluginConfigItem{
					{
						Key:      "PAT",
						Secret:   true,
						Required: true,
						Header:   &syncwire.PluginConfigHeader{Name: "Authorization", Prefix: "Bearer "},
					},
				},
			},
		}})

		if gotAuth != "Bearer bad-token-12345" {
			t.Fatalf("server got Authorization=%q, want Bearer bad-token-12345", gotAuth)
		}
		st := h.Status("p-http-pat")
		if st.State != StateNeedsConfig {
			t.Fatalf("State = %q, want %q (reason=%q)", st.State, StateNeedsConfig, st.Reason)
		}
		if strings.Contains(st.Reason, "bad-token-12345") {
			t.Fatalf("token leaked into status reason: %q", st.Reason)
		}
	})

	t.Run("Given stdio command not found When Apply runs Then status is missing_runtime naming the command", func(t *testing.T) {
		h := New(Options{})
		defer func() { _ = h.Close(context.Background()) }()

		cmdName := "agentre-nonexistent-runtime-99999"
		applyAndWait(t, h, []Definition{{
			SyncID:  "p-noruntime",
			Key:     "noruntime",
			Name:    "No Runtime",
			Version: "1.0.0",
			Enabled: true,
			Plugin: &pluginspec.Plugin{
				Name:    "noruntime",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": {Type: pluginspec.ServerTypeStdio, Command: cmdName},
				},
			},
		}})

		st := h.Status("p-noruntime")
		if st.State != StateMissingRuntime {
			t.Fatalf("State = %q, want %q (reason=%q)", st.State, StateMissingRuntime, st.Reason)
		}
		if !strings.Contains(st.Reason, cmdName) {
			t.Fatalf("Reason %q should contain missing command %q", st.Reason, cmdName)
		}
	})

	t.Run("Given stdio handshake failure When Apply runs Then status is failed", func(t *testing.T) {
		stateDir := t.TempDir()
		h := New(Options{ConnectTimeout: 3 * time.Second})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:  "p-badhs",
			Key:     "badhs",
			Name:    "Bad Handshake",
			Version: "1.0.0",
			Enabled: true,
			Plugin: &pluginspec.Plugin{
				Name:    "badhs",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "bad_handshake", stateDir, "badhs"),
				},
			},
		}})

		st := h.Status("p-badhs")
		if st.State != StateFailed {
			t.Fatalf("State = %q, want %q (reason=%q)", st.State, StateFailed, st.Reason)
		}
		if st.Reason == "" {
			t.Fatal("expected non-empty Reason on handshake failure")
		}
	})
}

func TestHost_StdioToolsEnvIsolationCallResourceEventsAndLogs(t *testing.T) {
	// 注入宿主敏感环境变量，验证不会泄漏到插件子进程。
	t.Setenv("AGENTRE_CTL_ENDPOINT", "http://127.0.0.1:44444/real-host")
	t.Setenv("AGENTRE_CTL_TOKEN", "real-host-ctl-secret-99999")
	t.Setenv("OPENAI_API_KEY", "sk-real-host-openai-secret")

	pluginDir := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "plugin-data")
	stateDir := t.TempDir()

	secrets := newMemSecretStore()
	_ = secrets.Set("p-cb", "API_SECRET", "super-secret-api-key-7777")
	identity := newFakeIdentityIssuer("issued-plugin-ctl-token-8888")

	var changes sync.Map
	h := New(Options{
		Secrets:  secrets,
		Identity: identity,
	})
	h.OnChange(func(syncID string) {
		changes.Store(syncID, true)
	})
	defer func() { _ = h.Close(context.Background()) }()

	// 带 callbacks 的插件：应收到 IdentityIssuer 签发的 env。
	defWithCB := Definition{
		SyncID:   "p-cb",
		Key:      "with-cb",
		Name:     "With Callbacks",
		Version:  "1.0.0",
		Enabled:  true,
		Dir:      pluginDir,
		DataDir:  dataDir,
		Resident: true,
		Config:   map[string]string{"CONFIG_VAL": "v1"},
		Plugin: &pluginspec.Plugin{
			Name:    "with-cb",
			Version: "1.0.0",
			Agentre: pluginspec.AgentreExtension{
				Callbacks: []string{pluginspec.CallbackReply},
				Domains:   []string{"api.example.com", "cdn.example.com"},
				Config: []pluginspec.ConfigField{
					{Key: "CONFIG_VAL", Required: true},
					{Key: "API_SECRET", Secret: true, Required: true},
				},
			},
			Servers: map[string]pluginspec.MCPServer{
				"main": helperStdioServer(t, "serve", stateDir, "cb"),
			},
		},
	}

	// 不带 callbacks 的插件：绝不能调用 IdentityIssuer。
	defNoCB := Definition{
		SyncID:   "p-nocb",
		Key:      "no-cb",
		Name:     "No Callbacks",
		Version:  "1.0.0",
		Enabled:  true,
		Dir:      pluginDir,
		DataDir:  dataDir,
		Resident: true,
		Config:   map[string]string{"CONFIG_VAL": "v1"},
		Plugin: &pluginspec.Plugin{
			Name:    "no-cb",
			Version: "1.0.0",
			Agentre: pluginspec.AgentreExtension{
				Config: []pluginspec.ConfigField{
					{Key: "CONFIG_VAL", Required: true},
				},
			},
			Servers: map[string]pluginspec.MCPServer{
				"main": helperStdioServer(t, "serve", stateDir, "nocb"),
			},
		},
	}

	applyAndWait(t, h, []Definition{defWithCB, defNoCB})

	st := h.Status("p-cb")
	if st.State != StateReady {
		t.Fatalf("p-cb State = %q, want %q (reason=%q, log=%q)", st.State, StateReady, st.Reason, h.Log("p-cb"))
	}
	if _, ok := changes.Load("p-cb"); !ok {
		t.Fatal("expected OnChange to fire for p-cb")
	}

	// 验证工具元数据：read_only、hidden、verbatim inputSchema、resourceUri。
	tools := h.Tools("p-cb")
	toolByName := make(map[string]Tool, len(tools))
	for _, tl := range tools {
		toolByName[tl.Name] = tl
	}
	echoTool, ok := toolByName["echo"]
	if !ok {
		t.Fatalf("missing echo tool in %v", tools)
	}
	if !echoTool.ReadOnly || echoTool.Hidden || echoTool.ResourceURI != "ui://echo/view" {
		t.Fatalf("echo tool metadata wrong: %+v", echoTool)
	}
	var schemaCheck map[string]any
	if err := json.Unmarshal(echoTool.InputSchema, &schemaCheck); err != nil {
		t.Fatalf("echo inputSchema not valid JSON: %v", err)
	}
	if schemaCheck["additionalProperties"] != false {
		t.Fatalf("echo inputSchema not preserved verbatim: %s", string(echoTool.InputSchema))
	}
	if !toolByName["hidden_only"].Hidden || toolByName["hidden_only"].AppHidden {
		t.Fatalf("expected hidden_only to be Hidden=true, AppHidden=false: %+v", toolByName["hidden_only"])
	}
	if !toolByName["agentre_events"].Hidden || !toolByName["agentre_events"].AppHidden {
		t.Fatalf("expected agentre_events to be Hidden=true, AppHidden=true: %+v", toolByName["agentre_events"])
	}
	if echoTool.AppHidden {
		t.Fatalf("expected echo to be AppHidden=false: %+v", echoTool)
	}

	// 验证环境变量注入与宿主环境隔离。
	ctx := context.Background()
	resCB, err := h.Call(ctx, "p-cb", "env_dump", nil)
	if err != nil {
		t.Fatalf("Call env_dump p-cb: %v", err)
	}
	var envCB map[string]string
	if err := json.Unmarshal(resCB.StructuredContent, &envCB); err != nil {
		t.Fatalf("unmarshal envCB: %v", err)
	}
	if envCB["PLUGIN_ROOT"] != pluginDir || envCB["PLUGIN_DATA"] != dataDir {
		t.Fatalf("PLUGIN_ROOT/PLUGIN_DATA wrong: root=%q data=%q", envCB["PLUGIN_ROOT"], envCB["PLUGIN_DATA"])
	}
	if envCB["CONFIG_VAL"] != "v1" || envCB["API_SECRET"] != "super-secret-api-key-7777" {
		t.Fatalf("config/secret env missing: %v", envCB)
	}
	if envCB["AGENTRE_CTL_TOKEN"] != "issued-plugin-ctl-token-8888" {
		t.Fatalf("expected issued identity token, got %q", envCB["AGENTRE_CTL_TOKEN"])
	}
	if envCB["OPENAI_API_KEY"] != "" {
		t.Fatalf("parent OPENAI_API_KEY leaked into plugin env: %q", envCB["OPENAI_API_KEY"])
	}
	if identity.IssuedCount("p-cb") != 1 {
		t.Fatalf("identity IssuedCount(p-cb) = %d, want 1", identity.IssuedCount("p-cb"))
	}

	// 验证无 callbacks 插件不调用 IdentityIssuer 且不泄漏宿主 AGENTRE_CTL_*。
	resNoCB, err := h.Call(ctx, "p-nocb", "env_dump", nil)
	if err != nil {
		t.Fatalf("Call env_dump p-nocb: %v", err)
	}
	var envNoCB map[string]string
	_ = json.Unmarshal(resNoCB.StructuredContent, &envNoCB)
	if envNoCB["AGENTRE_CTL_TOKEN"] != "" || envNoCB["AGENTRE_CTL_ENDPOINT"] != "" {
		t.Fatalf("parent AGENTRE_CTL_* leaked into no-callback plugin: %v", envNoCB)
	}
	if identity.IssuedCount("p-nocb") != 0 {
		t.Fatalf("identity IssuedCount(p-nocb) = %d, want 0", identity.IssuedCount("p-nocb"))
	}

	// 验证 Call 返回 content、structuredContent、isError 与 _meta.ui.resourceUri。
	echoRes, err := h.Call(ctx, "p-cb", "echo", json.RawMessage(`{"msg":"hello"}`))
	if err != nil {
		t.Fatalf("Call echo: %v", err)
	}
	if echoRes.IsError || echoRes.ResourceURI != "ui://echo/view" || len(echoRes.Content) != 1 {
		t.Fatalf("unexpected echo result: %+v", echoRes)
	}
	failRes, err := h.Call(ctx, "p-cb", "fail_tool", nil)
	if err != nil {
		t.Fatalf("Call fail_tool returned protocol error instead of Result.IsError: %v", err)
	}
	if !failRes.IsError {
		t.Fatalf("expected fail_tool IsError=true")
	}

	// 验证并发调用共用同一条连接（同一子进程 PID）。
	const concurrency = 8
	var wg sync.WaitGroup
	pids := make([]int, concurrency)
	errs := make([]error, concurrency)
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, callErr := h.Call(ctx, "p-cb", "echo", json.RawMessage(`{"msg":"concurrent"}`))
			if callErr != nil {
				errs[idx] = callErr
				return
			}
			var sc struct {
				PID int `json:"pid"`
			}
			_ = json.Unmarshal(r.StructuredContent, &sc)
			pids[idx] = sc.PID
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent call %d failed: %v", i, e)
		}
		if pids[i] == 0 || pids[i] != pids[0] {
			t.Fatalf("concurrent calls used different PIDs: %v", pids)
		}
	}

	// 验证 ReadResource：ui:// 正常读取 + CSP 域名；非 ui:// 被拒；超过 1 MiB 被拒。
	page, err := h.ReadResource(ctx, "p-cb", "ui://echo/view")
	if err != nil {
		t.Fatalf("ReadResource ui://echo/view: %v", err)
	}
	if !strings.Contains(page.HTML, "<h1>Echo</h1>") {
		t.Fatalf("unexpected HTML: %q", page.HTML)
	}
	if len(page.CSPDomains) != 2 {
		t.Fatalf("CSPDomains = %v, want 2 domains", page.CSPDomains)
	}
	if _, err := h.ReadResource(ctx, "p-cb", "file:///etc/passwd"); !errors.Is(err, ErrResourceInvalid) {
		t.Fatalf("non-ui URI err = %v, want ErrResourceInvalid", err)
	}
	if _, err := h.ReadResource(ctx, "p-cb", "ui://huge/page"); !errors.Is(err, ErrResourceTooLarge) {
		t.Fatalf("oversized ui resource err = %v, want ErrResourceTooLarge", err)
	}

	// 验证 Deliver 投递事件到隐藏工具 agentre_events。
	accepted, err := h.Deliver(ctx, "p-cb", EventBatch{Events: []Event{
		{ID: "ev-1", Kind: "turn.ended", At: 1700000000000},
		{ID: "ev-2", Kind: "session.waiting", At: 1700000001000},
	}})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if strings.Join(accepted, ",") != "ev-1,ev-2" {
		t.Fatalf("accepted = %v, want [ev-1 ev-2]", accepted)
	}

	// 验证 stderr 日志遮盖密钥与身份令牌。
	if _, err := h.Call(ctx, "p-cb", "secret_stderr", nil); err != nil {
		t.Fatalf("Call secret_stderr: %v", err)
	}
	waitForCondition(t, 3*time.Second, "redacted stderr in log", func() bool {
		return strings.Contains(h.Log("p-cb"), "leaked api=")
	})
	logText := h.Log("p-cb")
	if strings.Contains(logText, "super-secret-api-key-7777") || strings.Contains(logText, "issued-plugin-ctl-token-8888") {
		t.Fatalf("secret leaked into plugin log: %q", logText)
	}
	if !strings.Contains(logText, "••••") {
		t.Fatalf("expected redaction marker in log: %q", logText)
	}

	// 验证 tools/list_changed 自动刷新工具列表并触发 OnChange。
	changes.Delete("p-cb")
	if _, err := h.Call(ctx, "p-cb", "trigger_list_changed", nil); err != nil {
		t.Fatalf("Call trigger_list_changed: %v", err)
	}
	waitForCondition(t, 5*time.Second, "dynamic_added tool after list_changed", func() bool {
		for _, tl := range h.Tools("p-cb") {
			if tl.Name == "dynamic_added" {
				return true
			}
		}
		return false
	})
	if _, ok := changes.Load("p-cb"); !ok {
		t.Fatal("expected OnChange after tools/list_changed")
	}

	// 验证停用（Enabled=false）撤销身份凭据并置为 stopped，Deliver 返回 typed unavailable。
	defWithCB.Enabled = false
	applyAndWait(t, h, []Definition{defWithCB, defNoCB})
	if st := h.Status("p-cb"); st.State != StateStopped {
		t.Fatalf("disabled plugin State = %q, want stopped", st.State)
	}
	if identity.RevokedCount("p-cb") != 1 {
		t.Fatalf("expected identity revoked on disable, got %d", identity.RevokedCount("p-cb"))
	}
	if _, err := h.Deliver(ctx, "p-cb", EventBatch{Events: []Event{{ID: "ev-3", Kind: "turn.ended", At: 1700000002000}}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Deliver on stopped plugin err = %v, want ErrUnavailable", err)
	}

	// 验证 Statuses 按 SyncID 排序，以及从 Apply 移除后从列表消失。
	all := h.Statuses()
	if len(all) != 2 || all[0].SyncID != "p-cb" || all[1].SyncID != "p-nocb" {
		t.Fatalf("Statuses() = %+v, want [p-cb p-nocb]", all)
	}
	applyAndWait(t, h, []Definition{defNoCB})
	if st := h.Status("p-cb"); st.SyncID != "" || st.State != "" {
		t.Fatalf("removed plugin Status = %+v, want zero value", st)
	}
	if allAfter := h.Statuses(); len(allAfter) != 1 || allAfter[0].SyncID != "p-nocb" {
		t.Fatalf("Statuses() after removal = %+v, want [p-nocb]", allAfter)
	}
}

func TestHost_ApplyDiffInFlightDrainAndMultiServerNaming(t *testing.T) {
	t.Run("Given unchanged plugin When Apply runs again Then process is not restarted", func(t *testing.T) {
		stateDir := t.TempDir()
		h := New(Options{})
		defer func() { _ = h.Close(context.Background()) }()

		def := Definition{
			SyncID:   "p-same",
			Key:      "same",
			Name:     "Same",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Config:   map[string]string{"CONFIG_VAL": "v1"},
			Plugin: &pluginspec.Plugin{
				Name:    "same",
				Version: "1.0.0",
				Agentre: pluginspec.AgentreExtension{
					Config: []pluginspec.ConfigField{{Key: "CONFIG_VAL"}},
				},
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "same"),
				},
			},
		}

		applyAndWait(t, h, []Definition{def})
		pidsBefore := readStartPIDs(t, stateDir, "same")
		if len(pidsBefore) != 1 {
			t.Fatalf("starts before = %v, want 1", pidsBefore)
		}

		// 相同定义再次 Apply：不得重启。
		applyAndWait(t, h, []Definition{def})
		pidsAfter := readStartPIDs(t, stateDir, "same")
		if len(pidsAfter) != 1 || pidsAfter[0] != pidsBefore[0] {
			t.Fatalf("unchanged plugin was restarted: before=%v after=%v", pidsBefore, pidsAfter)
		}
	})

	t.Run("Given an in-flight call When Apply changes config Then in-flight finishes on old connection before reconnecting", func(t *testing.T) {
		stateDir := t.TempDir()
		h := New(Options{})
		defer func() { _ = h.Close(context.Background()) }()

		makeDef := func(val string) Definition {
			return Definition{
				SyncID:   "p-drain",
				Key:      "drain",
				Name:     "Drain",
				Version:  "1.0.0",
				Enabled:  true,
				Resident: true,
				Config:   map[string]string{"CONFIG_VAL": val},
				Plugin: &pluginspec.Plugin{
					Name:    "drain",
					Version: "1.0.0",
					Agentre: pluginspec.AgentreExtension{
						Config: []pluginspec.ConfigField{{Key: "CONFIG_VAL"}},
					},
					Servers: map[string]pluginspec.MCPServer{
						"main": helperStdioServer(t, "serve", stateDir, "drain"),
					},
				},
			}
		}

		applyAndWait(t, h, []Definition{makeDef("old")})
		if h.Status("p-drain").State != StateReady {
			t.Fatalf("initial status = %+v", h.Status("p-drain"))
		}

		// 发起阻塞在途调用。
		type callResult struct {
			res *Result
			err error
		}
		done := make(chan callResult, 1)
		go func() {
			r, err := h.Call(context.Background(), "p-drain", "slow", json.RawMessage(`{"id":"c1"}`))
			done <- callResult{r, err}
		}()
		waitForCondition(t, 5*time.Second, "slow call to enter server", func() bool {
			_, err := os.Stat(filepath.Join(stateDir, "entered-c1"))
			return err == nil
		})

		// 修改配置触发重连（不能杀死在途调用，也不能死锁）。
		h.Apply([]Definition{makeDef("new")})

		// 放行在途调用，验证它在旧连接上成功完成。
		if err := os.WriteFile(filepath.Join(stateDir, "release-c1"), []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		cr := <-done
		if cr.err != nil {
			t.Fatalf("in-flight call failed during config change: %v", cr.err)
		}
		if !strings.Contains(string(cr.res.Content[0]), "cfg=old") {
			t.Fatalf("in-flight call should have finished with old config, got %s", string(cr.res.Content[0]))
		}

		// 等新连接就绪并验证后续调用拿到新配置。
		waitForCondition(t, 5*time.Second, "reconnected plugin with new config", func() bool {
			r, err := h.Call(context.Background(), "p-drain", "echo", json.RawMessage(`{"msg":"after"}`))
			if err != nil || len(r.Content) == 0 {
				return false
			}
			return strings.Contains(string(r.Content[0]), "cfg=new")
		})
	})

	t.Run("Given multi-server plugin with colliding tool names When Tools and Call run Then colliding tools use server__tool and unique tools stay bare", func(t *testing.T) {
		stateDir := t.TempDir()
		h := New(Options{})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-multi",
			Key:      "multi",
			Name:     "Multi",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "multi",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"alpha": helperStdioServer(t, "serve", stateDir, "alpha"),
					"beta":  helperStdioServer(t, "serve_b", stateDir, "beta"),
				},
			},
		}})

		if st := h.Status("p-multi"); st.State != StateReady {
			t.Fatalf("State = %q, want ready (reason=%q)", st.State, st.Reason)
		}

		names := make(map[string]bool)
		for _, tl := range h.Tools("p-multi") {
			names[tl.Name] = true
		}
		if !names["alpha__echo"] || !names["beta__echo"] || names["echo"] {
			t.Fatalf("expected alpha__echo & beta__echo (no bare echo), got %v", names)
		}
		if !names["beta_only"] || names["beta__beta_only"] {
			t.Fatalf("expected bare beta_only for non-colliding tool, got %v", names)
		}

		resA, err := h.Call(context.Background(), "p-multi", "alpha__echo", json.RawMessage(`{"msg":"hi"}`))
		if err != nil || !strings.Contains(string(resA.Content[0]), "echo:hi") {
			t.Fatalf("alpha__echo failed: res=%+v err=%v", resA, err)
		}
		resB, err := h.Call(context.Background(), "p-multi", "beta__echo", nil)
		if err != nil || !strings.Contains(string(resB.Content[0]), "from-server-b") {
			t.Fatalf("beta__echo failed: res=%+v err=%v", resB, err)
		}
		resUnique, err := h.Call(context.Background(), "p-multi", "beta_only", nil)
		if err != nil || !strings.Contains(string(resUnique.Content[0]), "beta-only-ok") {
			t.Fatalf("beta_only failed: res=%+v err=%v", resUnique, err)
		}
	})
}

func TestHost_IdleStopLazyWakeupAndResident(t *testing.T) {
	t.Run("Given lazy non-resident plugin When Apply runs Then it probes tools, stops after 10m idle while staying ready, and wakes on Call", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		h := New(Options{Clock: clk})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-lazy",
			Key:      "lazy",
			Name:     "Lazy",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: false,
			Plugin: &pluginspec.Plugin{
				Name:    "lazy",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "lazy"),
				},
			},
		}})

		if st := h.Status("p-lazy"); st.State != StateReady || len(st.Tools) == 0 {
			t.Fatalf("lazy plugin should probe tools on Apply: %+v", st)
		}
		pids1 := readStartPIDs(t, stateDir, "lazy")
		if len(pids1) != 1 {
			t.Fatalf("expected 1 start on Apply, got %v", pids1)
		}

		// 等待空闲定时器注册后推进 10 分钟。
		waitForCondition(t, 2*time.Second, "idle timer registered", func() bool {
			return clk.PendingTimers() > 0
		})
		clk.Advance(10 * time.Minute)

		// 等后台停止进程完成：状态必须保持 ready 且工具列表保留。
		waitForCondition(t, 5*time.Second, "lazy plugin idle stopped", func() bool {
			return h.isIdleStopped("p-lazy")
		})
		stAfterIdle := h.Status("p-lazy")
		if stAfterIdle.State != StateReady || len(stAfterIdle.Tools) == 0 {
			t.Fatalf("lazy plugin after idle stop should stay ready with tools: %+v", stAfterIdle)
		}

		// 下一次调用自动唤醒新进程并成功返回。
		res, err := h.Call(context.Background(), "p-lazy", "echo", json.RawMessage(`{"msg":"wake"}`))
		if err != nil {
			t.Fatalf("Call after idle stop failed: %v", err)
		}
		if !strings.Contains(string(res.Content[0]), "echo:wake") {
			t.Fatalf("unexpected wake result: %+v", res)
		}
		pids2 := readStartPIDs(t, stateDir, "lazy")
		if len(pids2) != 2 || pids2[1] == pids2[0] {
			t.Fatalf("expected fresh process on wake, starts=%v", pids2)
		}
	})

	t.Run("Given resident plugin When 15m passes Then it stays running without stopping", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		h := New(Options{Clock: clk})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-res",
			Key:      "resident",
			Name:     "Resident",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "resident",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "res"),
				},
			},
		}})
		if h.Status("p-res").State != StateReady {
			t.Fatalf("Status = %+v", h.Status("p-res"))
		}
		clk.Advance(15 * time.Minute)
		time.Sleep(50 * time.Millisecond)

		if h.isIdleStopped("p-res") {
			t.Fatal("resident plugin should never idle-stop")
		}
		if _, err := h.Call(context.Background(), "p-res", "echo", json.RawMessage(`{"msg":"still-up"}`)); err != nil {
			t.Fatalf("Call resident: %v", err)
		}
		if pids := readStartPIDs(t, stateDir, "res"); len(pids) != 1 {
			t.Fatalf("resident plugin restarted unexpectedly: %v", pids)
		}
	})
}

func TestHost_RestartWaitTimeoutAndCrashGiveUp(t *testing.T) {
	t.Run("Given running plugin crashes When backoff finishes within 15s Then waiting call succeeds", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		h := New(Options{
			Clock: clk,
			Backoff: func(int) time.Duration {
				return 5 * time.Second
			},
		})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-restart",
			Key:      "restart",
			Name:     "Restart",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "restart",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "restart"),
				},
			},
		}})
		if h.Status("p-restart").State != StateReady {
			t.Fatalf("initial status = %+v", h.Status("p-restart"))
		}

		// 触发子进程崩溃。
		if _, err := h.Call(context.Background(), "p-restart", "crash_now", nil); err != nil {
			t.Fatalf("Call crash_now: %v", err)
		}

		// 等插件进入重启状态（supervise 挂在 5s 退避上）。
		waitForCondition(t, 5*time.Second, "plugin entering restarting state", func() bool {
			return h.isRestarting("p-restart") && clk.PendingTimers() >= 1
		})

		// 在重启期间发起 Call，它应该阻塞等待。
		type res struct {
			r   *Result
			err error
		}
		callCh := make(chan res, 1)
		go func() {
			r, err := h.Call(context.Background(), "p-restart", "echo", json.RawMessage(`{"msg":"recovered"}`))
			callCh <- res{r, err}
		}()

		// 推进 5 秒让 supervise 重启子进程（< 15s 等待上限）。
		waitForCondition(t, 2*time.Second, "call wait timer registered", func() bool {
			return clk.PendingTimers() >= 2
		})
		clk.Advance(5 * time.Second)

		got := <-callCh
		if got.err != nil {
			t.Fatalf("waiting call should succeed after respawn, got err: %v", got.err)
		}
		if !strings.Contains(string(got.r.Content[0]), "echo:recovered") {
			t.Fatalf("unexpected result: %+v", got.r)
		}
	})

	t.Run("Given plugin stays restarting past 15s When Call waits Then it fails with typed UnavailableError", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		h := New(Options{
			Clock: clk,
			Backoff: func(int) time.Duration {
				return 30 * time.Second
			},
		})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-wait-timeout",
			Key:      "waittimeout",
			Name:     "WaitTimeout",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "waittimeout",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "waittimeout"),
				},
			},
		}})

		if _, err := h.Call(context.Background(), "p-wait-timeout", "crash_now", nil); err != nil {
			t.Fatalf("Call crash_now: %v", err)
		}
		waitForCondition(t, 5*time.Second, "plugin entering restarting", func() bool {
			return h.isRestarting("p-wait-timeout") && clk.PendingTimers() >= 1
		})

		errCh := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-wait-timeout", "echo", json.RawMessage(`{"msg":"hi"}`))
			errCh <- err
		}()
		waitForCondition(t, 2*time.Second, "15s restart wait timer registered", func() bool {
			return clk.PendingTimers() >= 2
		})

		// 推进 15 秒（小于 30s 退避），Call 必须超时并返回 typed UnavailableError。
		clk.Advance(15 * time.Second)
		err := <-errCh
		var uerr *UnavailableError
		if !errors.Is(err, ErrUnavailable) || !errors.As(err, &uerr) {
			t.Fatalf("err = %v, want *UnavailableError wrapping ErrUnavailable", err)
		}
	})

	t.Run("Given plugin crashes 4 times in 10m When supervise gives up Then status becomes failed and Retry recovers", func(t *testing.T) {
		clk := newFakeClock()
		stateDir := t.TempDir()
		var failCount atomic.Int32

		h := New(Options{
			Clock: clk,
			Backoff: func(int) time.Duration {
				return time.Second
			},
			OnChange: func(syncID string) {
				if syncID == "p-crash4" {
					failCount.Add(1)
				}
			},
		})
		defer func() { _ = h.Close(context.Background()) }()

		applyAndWait(t, h, []Definition{{
			SyncID:   "p-crash4",
			Key:      "crash4",
			Name:     "Crash4",
			Version:  "1.0.0",
			Enabled:  true,
			Resident: true,
			Plugin: &pluginspec.Plugin{
				Name:    "crash4",
				Version: "1.0.0",
				Servers: map[string]pluginspec.MCPServer{
					"main": helperStdioServer(t, "serve", stateDir, "crash4"),
				},
			},
		}})
		if h.Status("p-crash4").State != StateReady {
			t.Fatalf("initial status = %+v", h.Status("p-crash4"))
		}

		// 连续触发 4 次崩溃：前 3 次退避重启，第 4 次 supervise 放弃并上报 failed。
		for i := 0; i < 4; i++ {
			if _, err := h.Call(context.Background(), "p-crash4", "crash_now", nil); err != nil {
				t.Fatalf("crash %d call failed: %v", i+1, err)
			}
			if i < 3 {
				waitForCondition(t, 5*time.Second, "restarting after crash", func() bool {
					return h.isRestarting("p-crash4") && clk.PendingTimers() > 0
				})
				clk.Advance(2 * time.Second)
				waitForCondition(t, 5*time.Second, "recovered ready after crash", func() bool {
					return h.Status("p-crash4").State == StateReady && !h.isRestarting("p-crash4")
				})
			}
		}

		waitForCondition(t, 5*time.Second, "failed after 4 crashes", func() bool {
			return h.Status("p-crash4").State == StateFailed
		})

		// Retry 清除崩溃计数并恢复到 ready。
		st := h.Retry(context.Background(), "p-crash4")
		if st.State != StateReady {
			t.Fatalf("Retry status = %+v, want ready", st)
		}
	})
}

func TestHost_StreamableHTTPHeadersAndSharedConnection(t *testing.T) {
	var authSeen sync.Map
	mcpHTTP := newTestStreamableMCPHandler(t, func(r *http.Request) {
		authSeen.Store(r.Header.Get("X-Custom-Key"), true)
	})
	ts := httptest.NewServer(mcpHTTP)
	defer ts.Close()

	secrets := newMemSecretStore()
	_ = secrets.Set("p-http", "API_KEY", "my-header-secret")

	h := New(Options{Secrets: secrets, HTTPClient: ts.Client()})
	defer func() { _ = h.Close(context.Background()) }()

	applyAndWait(t, h, []Definition{{
		SyncID:   "p-http",
		Key:      "http-srv",
		Name:     "HTTP Server",
		Version:  "1.0.0",
		Enabled:  true,
		Resident: true,
		Manifest: &syncwire.PluginManifest{
			Servers: []syncwire.PluginManifestServer{
				{Name: "remote", Type: pluginspec.ServerTypeHTTP, URL: ts.URL},
			},
			Config: []syncwire.PluginConfigItem{
				{
					Key:      "API_KEY",
					Secret:   true,
					Required: true,
					Header:   &syncwire.PluginConfigHeader{Name: "X-Custom-Key", Prefix: "Key "},
				},
			},
		},
	}})

	if st := h.Status("p-http"); st.State != StateReady {
		t.Fatalf("State = %q, want ready (reason=%q)", st.State, st.Reason)
	}
	if _, ok := authSeen.Load("Key my-header-secret"); !ok {
		t.Fatal("expected configured header X-Custom-Key to be sent on HTTP requests")
	}

	res, err := h.Call(context.Background(), "p-http", "ping", nil)
	if err != nil {
		t.Fatalf("Call ping: %v", err)
	}
	if !strings.Contains(string(res.Content[0]), "pong") {
		t.Fatalf("unexpected ping response: %+v", res)
	}

	// 未暴露 agentre_events 的插件调用 Deliver 必须返回 typed UnavailableError。
	var uerr *UnavailableError
	if _, err := h.Deliver(context.Background(), "p-http", EventBatch{Events: []Event{{ID: "e1", Kind: "turn.ended", At: 1}}}); !errors.Is(err, ErrUnavailable) || !errors.As(err, &uerr) {
		t.Fatalf("Deliver on plugin without agentre_events err = %v, want *UnavailableError", err)
	}
}

func TestToolVisibility_ModelAndAppHidden(t *testing.T) {
	cases := []struct {
		name          string
		tool          *mcp.Tool
		wantHidden    bool
		wantAppHidden bool
	}{
		{
			name:          "default omitted visibility",
			tool:          &mcp.Tool{Name: "normal"},
			wantHidden:    false,
			wantAppHidden: false,
		},
		{
			name:          "model and app",
			tool:          &mcp.Tool{Name: "both", Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"model", "app"}}}},
			wantHidden:    false,
			wantAppHidden: false,
		},
		{
			name:          "app only",
			tool:          &mcp.Tool{Name: "app_only", Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"app"}}}},
			wantHidden:    true,
			wantAppHidden: false,
		},
		{
			name:          "model only",
			tool:          &mcp.Tool{Name: "model_only", Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"model"}}}},
			wantHidden:    false,
			wantAppHidden: true,
		},
		{
			name:          "empty visibility",
			tool:          &mcp.Tool{Name: "none", Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{}}}},
			wantHidden:    true,
			wantAppHidden: true,
		},
		{
			name:          "event sink always hidden from both",
			tool:          &mcp.Tool{Name: EventToolName},
			wantHidden:    true,
			wantAppHidden: true,
		},
		{
			name:          "call receiver always hidden from both",
			tool:          &mcp.Tool{Name: ReceiveToolName, Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"model", "app"}}}},
			wantHidden:    true,
			wantAppHidden: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isToolHidden(tc.tool); got != tc.wantHidden {
				t.Fatalf("isToolHidden = %v, want %v", got, tc.wantHidden)
			}
			if got := isToolAppHidden(tc.tool); got != tc.wantAppHidden {
				t.Fatalf("isToolAppHidden = %v, want %v", got, tc.wantAppHidden)
			}
		})
	}
}
