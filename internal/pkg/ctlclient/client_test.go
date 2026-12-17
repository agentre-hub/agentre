package ctlclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/internal/pkg/ctlendpoint"
)

// unreachableAddr 保留一个没有任何进程会监听的 TCP 地址：绑定后立刻关掉监听，
// 后续对它的拨号必然失败(connection refused)，且不依赖真的把 desktop 跑起来又停掉。
func unreachableAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func envOf(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestResolve_FlagWinsOverEnv(t *testing.T) {
	got, err := Resolve("http://flag", "flag-token", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT": "http://env",
		"AGENTRE_CTL_TOKEN":    "env-token",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "http://flag" || got.Token != "flag-token" {
		t.Fatalf("got %+v, want flag values", got)
	}
}

func TestResolve_EnvUsedWhenNoFlag(t *testing.T) {
	got, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT": "http://env/", // trailing slash trimmed
		"AGENTRE_CTL_TOKEN":    "env-token",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "http://env" || got.Token != "env-token" {
		t.Fatalf("got %+v, want env values", got)
	}
}

func TestResolve_FallsBackToHandshakeFile(t *testing.T) {
	dir := t.TempDir()
	if err := ctlendpoint.Write(dir, ctlendpoint.Endpoint{URL: "http://handshake", Token: "hs-token"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dir)

	got, err := Resolve("", "", envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "http://handshake" || got.Token != "hs-token" {
		t.Fatalf("got %+v, want handshake values", got)
	}
}

func TestResolve_MissingEverythingIsReadableError(t *testing.T) {
	// 既不是 agentred 主机(无 state.json)，桌面握手文件也不在 → 老提示：桌面端没跑起来。
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())
	_, err := Resolve("", "", envOf(nil))
	if err == nil {
		t.Fatal("want an error when no endpoint is configured")
	}
	if !strings.Contains(err.Error(), "is the desktop app running?") {
		t.Fatalf("err = %q, want the desktop-not-running message", err.Error())
	}
	if strings.Contains(strings.ToLower(err.Error()), "agentred") {
		t.Fatalf("err = %q, must not mention agentred when there is no agentred marker", err.Error())
	}
}

// TestResolve_AgentredHostWithoutSessionToken 复现 spec「Routing and approval」表最后一行：
// agentred 主机上没有会话 token、也没有桌面握手文件时，报的是「只有 Agentre 派发的会话能用
// agrctl」，而不是桌面端未运行那句话。
func TestResolve_AgentredHostWithoutSessionToken(t *testing.T) {
	agentredDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentredDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRED_DATA_DIR", agentredDir)
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir()) // 无桌面握手文件

	_, err := Resolve("", "", envOf(nil))
	if err == nil {
		t.Fatal("want an error when there is no session token on an agentred host")
	}
	if strings.Contains(err.Error(), "is the desktop app running?") {
		t.Fatalf("err = %q, must not use the desktop-not-running message on an agentred host", err.Error())
	}
	if !strings.Contains(err.Error(), "agentred") {
		t.Fatalf("err = %q, want it to say this is an agentred host", err.Error())
	}
	if !strings.Contains(strings.ToLower(err.Error()), "session") {
		t.Fatalf("err = %q, want it to say only an Agentre-dispatched session can use agrctl here", err.Error())
	}
}

// TestResolve_HandshakeFileWinsEvenOnAgentredHost 覆盖三种标志同时具备的场景：即使这台机器
// 也留有 agentred 的 state.json(比如同机既跑 agentred 又跑桌面端做联调)，握手文件仍然优先。
func TestResolve_HandshakeFileWinsEvenOnAgentredHost(t *testing.T) {
	agentredDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentredDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRED_DATA_DIR", agentredDir)

	desktopDir := t.TempDir()
	if err := ctlendpoint.Write(desktopDir, ctlendpoint.Endpoint{URL: "http://handshake", Token: "hs-token"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", desktopDir)

	got, err := Resolve("", "", envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "http://handshake" || got.Token != "hs-token" {
		t.Fatalf("got %+v, want handshake values", got)
	}
}

// TestGet_StaleHandshakeFileOnAgentredHostGivesAgentredHint 复现桌面端曾经跑过、
// 留下了握手文件、但现在没跑的 agentred 主机：Resolve 单靠读文件解析成功
// (TestResolve_HandshakeFileWinsEvenOnAgentredHost 证明的正是这一步不该在这里就报错)，
// 真正的连接尝试才会失败;这时应该给出与「压根没有握手文件」时一样的 agentred 主机提示，
// 而不是把 net/http 的原始拨号错误（connection refused）甩给用户。
func TestGet_StaleHandshakeFileOnAgentredHostGivesAgentredHint(t *testing.T) {
	agentredDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentredDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRED_DATA_DIR", agentredDir)

	desktopDir := t.TempDir()
	staleURL := "http://" + unreachableAddr(t)
	if err := ctlendpoint.Write(desktopDir, ctlendpoint.Endpoint{URL: staleURL, Token: "stale-token"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", desktopDir)

	ep, err := Resolve("", "", envOf(nil))
	if err != nil {
		t.Fatalf("Resolve must still succeed off the stale file, got err: %v", err)
	}
	if ep.Base != staleURL {
		t.Fatalf("got base %q, want the stale handshake url %q", ep.Base, staleURL)
	}

	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the stale handshake endpoint can't be reached")
	}
	if strings.Contains(err.Error(), "connect to desktop") {
		t.Fatalf("err = %q, must not leak the raw dial error on an agentred host", err.Error())
	}
	if !strings.Contains(strings.ToLower(err.Error()), "agentred") || !strings.Contains(strings.ToLower(err.Error()), "session") {
		t.Fatalf("err = %q, want the same agentred-host/session hint Resolve gives when there is no handshake file", err.Error())
	}
}

// TestGet_SessionEndpointUnreachableOnAgentredHostKeepsDialError：agentred 主机上的
// Agentre 派发会话带着会话级 token 与 agentred ctl 代理的端点，那个端点一时拨不通（比如
// agentred 正在重启）时，不能套用「没有会话 token」那句 agentred 主机提示——那句话对这个
// 调用方是假的。只有从桌面握手文件解析出来的端点拨不通时才回落到那句提示（plan T27）。
func TestGet_SessionEndpointUnreachableOnAgentredHostKeepsDialError(t *testing.T) {
	agentredDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentredDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRED_DATA_DIR", agentredDir)
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())

	ep, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT": "http://" + unreachableAddr(t),
		"AGENTRE_CTL_TOKEN":    "session-token",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the session endpoint can't be reached")
	}
	if strings.Contains(err.Error(), "no session token found") {
		t.Fatalf("err = %q, must not claim there is no session token for a session caller", err.Error())
	}
	if !strings.Contains(err.Error(), "connect to") {
		t.Fatalf("err = %q, want the dial error kept", err.Error())
	}
}

// TestPostRaw_CancelledRequestToLiveHandshakeEndpointOnAgentredHostKeepsCancellation：握手端点
// 是活的（桌面在跑，机器上同时装着 agentred），请求在等答复时被调用方取消。那不是「拨不通」，
// 不能套「这台 agentred 上没有会话」那句提示——只有真正的拨号失败才说明握手文件是陈旧的。
func TestPostRaw_CancelledRequestToLiveHandshakeEndpointOnAgentredHostKeepsCancellation(t *testing.T) {
	agentredDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentredDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRED_DATA_DIR", agentredDir)

	arrived, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // 先于 srv.Close 跑：别让挂着的处理器把关服务卡住
	desktopDir := t.TempDir()
	if err := ctlendpoint.Write(desktopDir, ctlendpoint.Endpoint{URL: srv.URL, Token: "live-token"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", desktopDir)

	ep, err := Resolve("", "", envOf(nil))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-arrived; cancel() }()
	_, err = ep.PostRaw(ctx, "/ctl/v1/resources", []byte(`{}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation kept", err)
	}
	if strings.Contains(err.Error(), "no session token found") {
		t.Fatalf("err = %q, a canceled request to a live desktop is not a stale handshake file", err.Error())
	}
}

// TestGet_DialFailureUnderNetworkOpenCodexSandboxKeepsPlainMessage：spec 决策 21 下默认/
// workspace-write 沙箱的网络是开的，codex 在 macOS 仍注入 CODEX_SANDBOX=seatbelt、但不注入
// CODEX_SANDBOX_NETWORK_DISABLED（codex-cli 0.166 实测）。这时拨不通是网关本身的问题，
// 报错不能把锅推给沙箱。
func TestGet_DialFailureUnderNetworkOpenCodexSandboxKeepsPlainMessage(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())

	ep, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT": "http://" + unreachableAddr(t),
		"AGENTRE_CTL_TOKEN":    "session-token",
		"CODEX_SANDBOX":        "seatbelt",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the endpoint can't be reached")
	}
	if !strings.Contains(err.Error(), "connect to") {
		t.Fatalf("err = %q, want the dial error kept", err.Error())
	}
	if strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("err = %q, a network-open Codex sandbox does not block the gateway", err.Error())
	}
}

// TestGet_DialFailureUnderNetworkDisabledCodexSandboxNamesTheSandbox：codex 给每个断网的沙箱
// 都注入 CODEX_SANDBOX_NETWORK_DISABLED=1，而 CODEX_SANDBOX=seatbelt 只有 macOS 的 seatbelt
// 才注入（Linux 的 agentred 主机上没有它）。只有前者时拨号失败同样要说明是 Codex 沙箱
// （spec「Agent 读写记忆」Codex 沙箱：read-only 时命令失败并说明是沙箱挡住了本机网关）；
// 按决策 21，workspace-write 就会放行，出口指向它而不是 danger-full-access。
func TestGet_DialFailureUnderNetworkDisabledCodexSandboxNamesTheSandbox(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())

	ep, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT":           "http://" + unreachableAddr(t),
		"AGENTRE_CTL_TOKEN":              "session-token",
		"CODEX_SANDBOX_NETWORK_DISABLED": "1",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the endpoint can't be reached")
	}
	for _, want := range []string{"connect to", "Codex sandbox", "set the sandbox of this Agentre engine profile to workspace-write"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %q, want it to contain %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "danger-full-access") {
		t.Fatalf("err = %q, workspace-write already reaches the gateway (decision 21)", err.Error())
	}
}

// TestGet_DialFailureUnderNetworkDisabledCodexSandboxWithoutSessionTokenGivesNoBackendAdvice：
// 没有会话注入的 AGENTRE_CTL_TOKEN（凭证取自桌面握手文件）说明这个 Codex 不是 Agentre 带着会话
// 凭证启动的，决策 21 不会为它打开沙箱网络，「把后端沙箱设为 workspace-write」帮不上忙。
// 仍说明是 Codex 沙箱挡住了本机网关，但不给这条出口。
func TestGet_DialFailureUnderNetworkDisabledCodexSandboxWithoutSessionTokenGivesNoBackendAdvice(t *testing.T) {
	desktopDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", desktopDir)
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())
	if err := ctlendpoint.Write(desktopDir, ctlendpoint.Endpoint{URL: "http://" + unreachableAddr(t), Token: "hs-token"}); err != nil {
		t.Fatalf("write handshake: %v", err)
	}

	ep, err := Resolve("", "", envOf(map[string]string{"CODEX_SANDBOX_NETWORK_DISABLED": "1"}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the endpoint can't be reached")
	}
	for _, want := range []string{"connect to", "Codex sandbox"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %q, want it to contain %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "workspace-write") {
		t.Fatalf("err = %q, workspace-write opens the network only for Agentre sessions with injected credentials", err.Error())
	}
}

// TestGet_DialFailureWithoutCodexSandboxKeepsPlainMessage：没有 CODEX_SANDBOX 时拨号失败的
// 报错不变，不提 Codex 沙箱。
func TestGet_DialFailureWithoutCodexSandboxKeepsPlainMessage(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())

	ep, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT": "http://" + unreachableAddr(t),
		"AGENTRE_CTL_TOKEN":    "session-token",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	err = ep.Get("/ctl/v1/resources", nil)
	if err == nil {
		t.Fatal("want an error when the endpoint can't be reached")
	}
	if !strings.Contains(err.Error(), "connect to") {
		t.Fatalf("err = %q, want the dial error kept", err.Error())
	}
	if strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("err = %q, must not mention a sandbox when CODEX_SANDBOX is unset", err.Error())
	}
}

// TestPostRaw_CancelledUnderCodexSandboxHasNoSandboxHint：取消不是拨号失败，即使在 Codex 沙箱
// 里也不套沙箱提示。
func TestPostRaw_CancelledUnderCodexSandboxHasNoSandboxHint(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())

	ep, err := Resolve("", "", envOf(map[string]string{
		"AGENTRE_CTL_ENDPOINT":           "http://" + unreachableAddr(t),
		"AGENTRE_CTL_TOKEN":              "session-token",
		"CODEX_SANDBOX_NETWORK_DISABLED": "1",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ep.PostRaw(ctx, "/ctl/v1/send", []byte(`{}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation kept", err)
	}
	if strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("err = %q, a cancellation is not a dial failure", err.Error())
	}
}

// TestResolveDesktop_GivenNoHandshakeFileThenTheDesktopIsNotRunning：显式 --desktop 时没有
// 握手文件就是「桌面端未运行」，不回落到别的执行者。
func TestResolveDesktop_GivenNoHandshakeFileThenTheDesktopIsNotRunning(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	t.Setenv("AGENTRED_DATA_DIR", t.TempDir())
	if _, err := ResolveDesktop(); !errors.Is(err, ErrDesktopNotRunning) {
		t.Fatalf("ResolveDesktop without a handshake file = %v, want ErrDesktopNotRunning", err)
	}
}

// TestResolveDesktop_GivenAStaleHandshakeFileThenDialingSaysTheDesktopIsNotRunning：桌面停掉后
// 留下的握手文件拨不通，同样是「桌面端未运行」。
func TestResolveDesktop_GivenAStaleHandshakeFileThenDialingSaysTheDesktopIsNotRunning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stale := "http://" + ln.Addr().String()
	_ = ln.Close()
	dir := t.TempDir()
	if err := ctlendpoint.Write(dir, ctlendpoint.Endpoint{URL: stale, Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTRE_DATA_DIR", dir)
	ep, err := ResolveDesktop()
	if err != nil {
		t.Fatalf("ResolveDesktop: %v", err)
	}
	if ep.Base != stale || ep.Token != "tok" || ep.TokenFromEnv {
		t.Fatalf("endpoint = %+v, want the handshake file's", ep)
	}
	if _, err := ep.PostRaw(context.Background(), "/ctl/v1/resources", []byte(`{}`)); !errors.Is(err, ErrDesktopNotRunning) {
		t.Fatalf("PostRaw to a stale handshake = %v, want ErrDesktopNotRunning", err)
	}
}

func TestPostContext_PreservesServerErrorCodeAndAllowsLongWaitWithCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ctl/v1/busy":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"busy: too many concurrent sessions (max 3)","code":"busy"}`))
		case "/ctl/v1/plain":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"plain error"}`))
		}
	}))
	t.Cleanup(srv.Close)

	ep := Endpoint{Base: srv.URL, Token: "agx_test"}
	err := ep.PostContext(context.Background(), "/ctl/v1/busy", map[string]any{}, nil)
	var se *ServerError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *ServerError", err)
	}
	if se.Status != http.StatusTooManyRequests || se.Code != "busy" || se.Message != "busy: too many concurrent sessions (max 3)" {
		t.Fatalf("ServerError = %+v", se)
	}

	err = ep.PostContext(context.Background(), "/ctl/v1/plain", map[string]any{}, nil)
	se = nil
	if !errors.As(err, &se) || se.Code != "" || se.Message != "plain error" {
		t.Fatalf("plain ServerError = %+v (err=%v)", se, err)
	}
	if ctlHTTPClient.Timeout != 0 {
		t.Fatalf("ctlHTTPClient.Timeout = %v, want 0 (no short timeout for 10m access waits)", ctlHTTPClient.Timeout)
	}
}
