package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const callPluginID = "p-calls"

type callPluginArgs = pluginhosttest.CallArgs

var testCallLimits = CallLimits{
	ArgsBytes:      1 << 20,
	ResultBytes:    1 << 20,
	MessageBytes:   256 << 10,
	WindowBytes:    1 << 20,
	WindowMessages: 16,
}

type callEnv struct {
	h        *Host
	clk      *fakeClock
	stateDir string
	http     bool
	def      func(version string) Definition
	srv      *httptest.Server
	handler  *swapHandler
	plugins  []*pluginhosttest.CallPlugin
}

// swapHandler 让测试替换 HTTP 插件服务（模拟忘记会话）或在请求到达前插手。
type swapHandler struct {
	mu     sync.Mutex
	next   http.Handler
	before func(w http.ResponseWriter, r *http.Request) bool
}

func (s *swapHandler) set(next http.Handler) {
	s.mu.Lock()
	s.next = next
	s.mu.Unlock()
}

func (s *swapHandler) intercept(fn func(w http.ResponseWriter, r *http.Request) bool) {
	s.mu.Lock()
	s.before = fn
	s.mu.Unlock()
}

func (s *swapHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	next, before := s.next, s.before
	s.mu.Unlock()
	if before != nil && before(w, r) {
		return
	}
	next.ServeHTTP(w, r)
}

// newHandler 换上一个全新的插件服务，等同于服务重启后忘记了原有会话。
func (e *callEnv) newHandler() http.Handler {
	plugin, srv := pluginhosttest.NewCallPlugin(e.stateDir)
	e.plugins = append(e.plugins, plugin)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
}

func newCallEnv(t *testing.T, transport string, resident bool) *callEnv {
	t.Helper()
	env := &callEnv{clk: newFakeClock(), stateDir: t.TempDir(), http: transport == "http"}
	if env.http {
		env.handler = &swapHandler{next: env.newHandler()}
		env.srv = httptest.NewServer(env.handler)
		t.Cleanup(func() {
			for _, plugin := range env.plugins {
				plugin.Stop()
			}
			env.srv.CloseClientConnections()
			env.srv.Close()
		})
		env.def = func(version string) Definition {
			return Definition{
				SyncID: callPluginID, Key: "calls", Version: version, Enabled: true, Resident: resident,
				Manifest: &syncwire.PluginManifest{Servers: []syncwire.PluginManifestServer{
					{Name: "main", Type: pluginspec.ServerTypeHTTP, URL: env.srv.URL + "/mcp"},
				}},
			}
		}
	} else {
		server := helperStdioServer(t, "serve_calls", env.stateDir, "calls")
		env.def = func(version string) Definition {
			return Definition{
				SyncID: callPluginID, Key: "calls", Version: version, Enabled: true, Resident: resident,
				Plugin: &pluginspec.Plugin{Name: "calls", Version: version, Servers: map[string]pluginspec.MCPServer{"main": server}},
			}
		}
	}
	env.h = New(Options{Clock: env.clk})
	// 收尾时整个宿主不能留下任何一次调用的协程，也不能留下插件进程。
	t.Cleanup(func() {
		_ = env.h.Close(context.Background())
		assertNoCallGoroutines(t)
		if n := countAlivePIDs(t, env.stateDir, "calls"); n != 0 {
			t.Errorf("%d plugin processes outlived the host", n)
		}
	})
	applyAndWait(t, env.h, []Definition{env.def("1")})
	if st := env.h.Status(callPluginID); st.State != StateReady {
		t.Fatalf("plugin state = %+v, want ready", st)
	}
	return env
}

func onBothTransports(t *testing.T, fn func(t *testing.T, env *callEnv)) {
	t.Helper()
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) { fn(t, newCallEnv(t, transport, true)) })
	}
}

func assertNoCallGoroutines(t *testing.T) {
	t.Helper()
	buf := make([]byte, 4<<20)
	deadline := time.Now().Add(5 * time.Second)
	for {
		dump := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(dump, "pluginhost.(*openCallRun)") {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("leaked call goroutines:\n%s", dump)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *callEnv) open(t *testing.T, tool string, args callPluginArgs) *PluginCall {
	t.Helper()
	return e.openWith(t, context.Background(), tool, args, testCallLimits)
}

func (e *callEnv) openWith(t *testing.T, ctx context.Context, tool string, args callPluginArgs, limits CallLimits) *PluginCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.h.OpenCall(ctx, callPluginID, tool, raw, OpenCallOptions{Limits: limits})
	if err != nil {
		t.Fatalf("OpenCall(%s/%s): %v", tool, args.Mode, err)
	}
	return c
}

func (e *callEnv) waitNote(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(e.stateDir, name)
	waitForCondition(t, 10*time.Second, "plugin note "+name, func() bool {
		raw, err := os.ReadFile(path) //nolint:gosec // G304: 测试读临时目录
		return err == nil && strings.HasSuffix(string(raw), "\n")
	})
	raw, _ := os.ReadFile(path) //nolint:gosec // G304: 测试读临时目录
	return strings.TrimSpace(string(raw))
}

func (e *callEnv) noteCount(name string) int {
	raw, err := os.ReadFile(filepath.Join(e.stateDir, name)) //nolint:gosec // G304: 测试读临时目录
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "\n")
}

func (e *callEnv) release(t *testing.T, key string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.stateDir, "release-"+key), []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// drain 取完全部消息直到结束；结束必须只有一个，之后再取仍是同一个。
func drain(t *testing.T, c *PluginCall) ([]string, CallEnd) {
	t.Helper()
	ctx := testCtx(t)
	var msgs []string
	for {
		ev, err := c.Next(ctx)
		if err != nil {
			t.Fatalf("Next after %d messages: %v", len(msgs), err)
		}
		if ev.End == nil {
			msgs = append(msgs, ev.Message)
			continue
		}
		again, err := c.Next(ctx)
		if err != nil || again.End == nil || again.End.Reason != ev.End.Reason {
			t.Fatalf("second end = %+v, %v; want the same %+v", again, err, *ev.End)
		}
		return msgs, *ev.End
	}
}

func nextMessage(t *testing.T, c *PluginCall) string {
	t.Helper()
	ev, err := c.Next(testCtx(t))
	if err != nil || ev.End != nil {
		t.Fatalf("Next = %+v (end %+v), %v; want a message", ev, ev.End, err)
	}
	return ev.Message
}

func wantEnd(t *testing.T, got CallEnd, want CallEndReason) {
	t.Helper()
	if got.Reason != want {
		t.Fatalf("end = %+v, want reason %q", got, want)
	}
	if (got.Result != nil) != (want == CallEndResult) {
		t.Fatalf("end %q carries result %+v", got.Reason, got.Result)
	}
}

func resultText(t *testing.T, end CallEnd) string {
	t.Helper()
	wantEnd(t, end, CallEndResult)
	var block struct {
		Text string `json:"text"`
	}
	if len(end.Result.Content) != 1 || json.Unmarshal(end.Result.Content[0], &block) != nil {
		t.Fatalf("unexpected result %+v", end.Result)
	}
	return block.Text
}

func TestOpenCall_GivenAnOrdinaryTool_ThenItJustEnds(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		c := env.open(t, "plain", callPluginArgs{Payload: "hi"})
		if c.HeldOpen() {
			t.Fatal("undeclared tool must not be held open")
		}
		if err := c.Send(testCtx(t), "x"); !errors.Is(err, ErrCallNotHeldOpen) {
			t.Fatalf("Send = %v, want ErrCallNotHeldOpen", err)
		}
		msgs, end := drain(t, c)
		if len(msgs) != 0 || resultText(t, end) != "plain:hi:held=false:token=false" {
			t.Fatalf("msgs=%v end=%+v", msgs, end)
		}

		_, end = drain(t, env.open(t, "plain", callPluginArgs{Mode: "tool_error"}))
		wantEnd(t, end, CallEndResult)
		if !end.Result.IsError {
			t.Fatal("tool error must keep isError")
		}
		_, end = drain(t, env.open(t, "plain", callPluginArgs{Mode: "rpc_error"}))
		wantEnd(t, end, CallEndPluginError)
		if !strings.Contains(end.Message, "plugin broke") {
			t.Fatalf("message = %q", end.Message)
		}
	})
}

func TestOpenCall_GivenAHeldOpenTool_ThenBothDirectionsKeepOrder(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		c := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "k"})
		if !c.HeldOpen() {
			t.Fatal("declared tool must be held open")
		}
		const total = 150
		ctx := testCtx(t)
		sendErr := make(chan error, 1)
		go func() {
			for i := range total {
				if err := c.Send(ctx, fmt.Sprintf("m%d", i)); err != nil {
					sendErr <- err
					return
				}
			}
			sendErr <- c.Send(ctx, "bye")
		}()
		msgs, end := drain(t, c)
		if err := <-sendErr; err != nil {
			t.Fatalf("Send: %v", err)
		}
		if resultText(t, end) != "done" {
			t.Fatalf("end = %+v", end)
		}
		if len(msgs) != total {
			t.Fatalf("got %d messages, want %d", len(msgs), total)
		}
		for i, m := range msgs {
			if m != fmt.Sprintf("echo:m%d", i) {
				t.Fatalf("message %d = %q", i, m)
			}
		}
		if err := c.Send(ctx, "late"); !errors.Is(err, ErrCallEnded) {
			t.Fatalf("Send after end = %v, want ErrCallEnded", err)
		}
		opened := env.waitNote(t, "opened-k")
		for _, want := range []string{`"maxMessageBytes":262144`, `"windowBytes":1048576`, `"windowMessages":16`, `"maxResultBytes":1048576`} {
			if !strings.Contains(opened, want) {
				t.Fatalf("open meta %s lacks %s", opened, want)
			}
		}
	})
}

// 结果不经过通知队列，可能先于排在前面的消息被处理；多轮重复以暴露这种次序。
func TestOpenCall_GivenTheResultFollowsImmediately_ThenEveryMessageStillComesFirst(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		for round := range 60 {
			msgs, end := drain(t, env.open(t, "live", callPluginArgs{Mode: "burst", Count: 16, Size: 64}))
			if resultText(t, end) != "burst done" || len(msgs) != 16 {
				t.Fatalf("round %d: %d messages, end %+v", round, len(msgs), end)
			}
			for i, m := range msgs {
				if m != pluginhosttest.Numbered(i, 64) {
					t.Fatalf("round %d: message %d = %q", round, i, m)
				}
			}
		}
	})
}

func TestOpenCall_GivenACallerThatStopsReading_ThenThePluginPausesAndOthersGoOn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		size, want int
	}{
		{"by messages", 32, 16},
		{"by bytes", 200 << 10, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onBothTransports(t, func(t *testing.T, env *callEnv) {
				c := env.open(t, "live", callPluginArgs{Mode: "burst", Key: "k", Count: 40, Size: tc.size})
				waitForCondition(t, 10*time.Second, "plugin to fill the window", func() bool {
					return env.noteCount("sent-k") == tc.want
				})
				if _, end := drain(t, env.open(t, "plain", callPluginArgs{Payload: "other"})); resultText(t, end) == "" {
					t.Fatal("other call must keep working")
				}
				time.Sleep(50 * time.Millisecond)
				if got := env.noteCount("sent-k"); got != tc.want {
					t.Fatalf("plugin sent %d messages without receipts, want %d", got, tc.want)
				}
				if got := nextMessage(t, c); got != pluginhosttest.Numbered(0, tc.size) {
					t.Fatalf("first message = %.20q", got)
				}
				waitForCondition(t, 10*time.Second, "one receipt to let one more through", func() bool {
					return env.noteCount("sent-k") == tc.want+1
				})
				msgs, end := drain(t, c)
				if len(msgs) != 39 || resultText(t, end) != "burst done" {
					t.Fatalf("got %d more messages, end %+v", len(msgs), end)
				}
			})
		})
	}
}

func TestOpenCall_GivenAPluginThatIgnoresReceipts_ThenItEndsAsOverflow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		size, want int
	}{
		{"by messages", 8, 16},
		{"by bytes", 200 << 10, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onBothTransports(t, func(t *testing.T, env *callEnv) {
				c := env.open(t, "live", callPluginArgs{Mode: "flood", Key: "k", Count: 30, Size: tc.size})
				// 等插件得知结束后再取，使消费不会腾出空间。
				if got := env.waitNote(t, "end-k"); got != string(CallEndOverflow) {
					t.Fatalf("plugin saw end reason %q", got)
				}
				msgs, end := drain(t, c)
				wantEnd(t, end, CallEndOverflow)
				if len(msgs) != tc.want {
					t.Fatalf("got %d messages before overflow, want %d", len(msgs), tc.want)
				}
				if _, end := drain(t, env.open(t, "plain", callPluginArgs{})); end.Reason != CallEndResult {
					t.Fatalf("connection unusable after overflow: %+v", end)
				}
			})
		})
	}
}

func TestOpenCall_GivenCancel_ThenBothSidesLearnTheReason(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		c := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "a"})
		if err := c.Send(testCtx(t), "x"); err != nil {
			t.Fatal(err)
		}
		if got := nextMessage(t, c); got != "echo:x" {
			t.Fatalf("got %q", got)
		}
		c.Cancel()
		_, end := drain(t, c)
		wantEnd(t, end, CallEndCanceled)
		if got := env.waitNote(t, "end-a"); got != string(CallEndCanceled) {
			t.Fatalf("plugin saw end reason %q", got)
		}
		env.waitNote(t, "canceled-a")

		// 打开时传入的 ctx 管整个调用。
		ctx, cancel := context.WithCancel(context.Background())
		plain := env.openWith(t, ctx, "plain", callPluginArgs{Mode: "wait", Key: "b"}, testCallLimits)
		env.waitNote(t, "runs-b")
		cancel()
		_, end = drain(t, plain)
		wantEnd(t, end, CallEndCanceled)
		env.waitNote(t, "canceled-b")
		assertNoCallGoroutines(t)
	})
}

func TestOpenCall_GivenTheCallerEndsItForAReason_ThenBothSidesLearnThatReason(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		c := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "off"})
		env.waitNote(t, "ready-off")
		if _, ended := c.Outcome(); ended {
			t.Fatal("an open call reports an outcome")
		}
		c.End(CallEndToolOff)
		c.End(CallEndUIClosed)
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the call did not end")
		}
		if end, ended := c.Outcome(); !ended || end.Reason != CallEndToolOff {
			t.Fatalf("outcome = %+v, %v", end, ended)
		}
		_, end := drain(t, c)
		wantEnd(t, end, CallEndToolOff)
		if got := env.waitNote(t, "end-off"); got != string(CallEndToolOff) {
			t.Fatalf("plugin saw end reason %q", got)
		}
	})
}

// 打开者按执行时那一版的工具决定放不放行；拒绝时插件什么都收不到。
func TestOpenCall_GivenTheCallerRefusesTheTool_ThenNothingReachesThePlugin(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		refused := errors.New("not this one")
		var seen Tool
		_, err := env.h.OpenCall(testCtx(t), callPluginID, "read_only", json.RawMessage(`{"key":"no"}`), OpenCallOptions{
			Limits: testCallLimits,
			Admit:  func(tool Tool) error { seen = tool; return refused },
		})
		if !errors.Is(err, refused) {
			t.Fatalf("err = %v", err)
		}
		if seen.Name != "read_only" || !seen.ReadOnly {
			t.Fatalf("tool = %+v", seen)
		}
		_, end := drain(t, env.open(t, "plain", callPluginArgs{Payload: "after"}))
		wantEnd(t, end, CallEndResult)
		if got := env.noteCount("runs-no"); got != 0 {
			t.Fatalf("the refused tool ran %d times", got)
		}
	})
}

func TestOpenCall_GivenAPluginUpdate_ThenHeldOpenEndsAtOnceWhileAgentCallsFinish(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		held := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "held"})
		env.waitNote(t, "ready-held")
		agent := make(chan error, 1)
		agentCtx := testCtx(t)
		go func() {
			_, err := env.h.Call(agentCtx, callPluginID, "plain", json.RawMessage(`{"mode":"wait","key":"agent"}`))
			agent <- err
		}()
		env.waitNote(t, "runs-agent")

		env.h.Apply([]Definition{env.def("2")})
		_, end := drain(t, held)
		wantEnd(t, end, CallEndRestarted)
		if got := env.waitNote(t, "end-held"); got != string(CallEndRestarted) {
			t.Fatalf("plugin saw end reason %q", got)
		}

		// agent 自己的调用不受 30 秒限制，更新一直等它完成。
		env.clk.Advance(10 * time.Minute)
		select {
		case err := <-agent:
			t.Fatalf("agent call must keep running, got %v", err)
		case <-time.After(150 * time.Millisecond):
		}
		env.release(t, "agent")
		if err := <-agent; err != nil {
			t.Fatalf("agent call: %v", err)
		}
		if err := env.h.WaitSettled(testCtx(t)); err != nil {
			t.Fatal(err)
		}
		if st := env.h.Status(callPluginID); st.State != StateReady || st.Version != "2" {
			t.Fatalf("status = %+v", st)
		}
	})
}

func TestOpenCall_GivenAPluginUpdate_ThenOrdinaryCallsGetThirtySeconds(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		quick := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "quick", Payload: "q"})
		slow := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "slow"})
		env.waitNote(t, "runs-quick")
		env.waitNote(t, "runs-slow")
		before := env.clk.PendingTimers()
		env.h.Apply([]Definition{env.def("2")})
		waitForCondition(t, 5*time.Second, "restart deadlines", func() bool { return env.clk.PendingTimers() >= before+2 })

		env.clk.Advance(29 * time.Second)
		env.release(t, "quick")
		if _, end := drain(t, quick); resultText(t, end) != "plain:q:held=false:token=false" {
			t.Fatalf("quick end = %+v", end)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if ev, err := slow.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow call ended before 30s: %+v %v", ev.End, err)
		}
		env.clk.Advance(time.Second)
		_, end := drain(t, slow)
		wantEnd(t, end, CallEndOutcomeUnknown)
		if env.http { // stdio 的插件进程随重启停止，不一定来得及留下记录
			env.waitNote(t, "canceled-slow")
		}
		if err := env.h.WaitSettled(testCtx(t)); err != nil {
			t.Fatal(err)
		}
		if st := env.h.Status(callPluginID); st.State != StateReady || st.Version != "2" {
			t.Fatalf("status = %+v", st)
		}
		if got := env.noteCount("runs-slow"); got != 1 {
			t.Fatalf("slow call ran %d times", got)
		}
	})
}

func TestOpenCall_GivenDisableOrUninstall_ThenEveryCallEndsAtOnce(t *testing.T) {
	disabled := func(env *callEnv) []Definition {
		def := env.def("1")
		def.Enabled = false
		return []Definition{def}
	}
	for _, tc := range []struct {
		name        string
		defs        func(env *callEnv) []Definition
		whileUpdate bool
	}{
		{name: "disable", defs: disabled},
		{name: "uninstall", defs: func(*callEnv) []Definition { return nil }},
		{name: "disable during an update", defs: disabled, whileUpdate: true},
		{name: "uninstall during an update", defs: func(*callEnv) []Definition { return nil }, whileUpdate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onBothTransports(t, func(t *testing.T, env *callEnv) {
				ordinary := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "o"})
				env.waitNote(t, "runs-o")
				if tc.whileUpdate {
					before := env.clk.PendingTimers()
					env.h.Apply([]Definition{env.def("2")})
					waitForCondition(t, 5*time.Second, "restart deadline", func() bool { return env.clk.PendingTimers() > before })
				} else {
					held := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "h"})
					env.waitNote(t, "ready-h")
					defer func() {
						_, end := drain(t, held)
						wantEnd(t, end, CallEndDisabled)
						if got := env.waitNote(t, "end-h"); got != string(CallEndDisabled) {
							t.Fatalf("plugin saw end reason %q", got)
						}
					}()
				}
				env.h.Apply(tc.defs(env))
				_, end := drain(t, ordinary)
				wantEnd(t, end, CallEndDisabled)
			})
		})
	}
}

// 停用后立刻重新启用会被合并成一次收敛；此后打开的调用不能继承上一次停用。
func TestOpenCall_GivenDisableThenEnableBackToBack_ThenNewCallsWork(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		off := env.def("1")
		off.Enabled = false
		for range 10 {
			env.h.Apply([]Definition{off})
			env.h.Apply([]Definition{env.def("1")})
			if err := env.h.WaitSettled(testCtx(t)); err != nil {
				t.Fatal(err)
			}
			_, end := drain(t, env.open(t, "plain", callPluginArgs{}))
			wantEnd(t, end, CallEndResult)
		}
	})
}

func TestOpenCall_GivenACallIsOpen_ThenThePluginIsNotIdleStopped(t *testing.T) {
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			env := newCallEnv(t, transport, false)
			c := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "k"})
			env.waitNote(t, "ready-k")
			for range 3 {
				waitForCondition(t, 5*time.Second, "idle timer", func() bool { return env.clk.PendingTimers() > 0 })
				env.clk.Advance(defaultIdleTimeout)
				time.Sleep(30 * time.Millisecond)
			}
			if env.h.isIdleStopped(callPluginID) {
				t.Fatal("plugin idle-stopped while a call is open")
			}
			if err := c.Send(testCtx(t), "still"); err != nil {
				t.Fatal(err)
			}
			if got := nextMessage(t, c); got != "echo:still" {
				t.Fatalf("got %q", got)
			}
			c.Cancel()
			env.waitNote(t, "canceled-k")
			assertNoCallGoroutines(t)
			waitForCondition(t, 10*time.Second, "idle stop after the call", func() bool {
				env.clk.Advance(defaultIdleTimeout)
				return env.h.isIdleStopped(callPluginID)
			})
		})
	}
}

func TestOpenCall_GivenOversizedContent_ThenItIsRefusedNotTruncated(t *testing.T) {
	limits := CallLimits{ArgsBytes: 256, ResultBytes: 2048, MessageBytes: 100, WindowBytes: 400, WindowMessages: 16}
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		ctx := testCtx(t)
		openRaw := func(raw string, l CallLimits) error {
			_, err := env.h.OpenCall(ctx, callPluginID, "plain", json.RawMessage(raw), OpenCallOptions{Limits: l})
			return err
		}
		if err := openRaw(`{"payload":"`+strings.Repeat("a", 256)+`"}`, limits); !errors.Is(err, ErrCallArgsTooLarge) {
			t.Fatalf("oversized args = %v", err)
		}
		if err := openRaw(`{"payload"`, limits); !errors.Is(err, ErrCallArgsInvalid) {
			t.Fatalf("broken args = %v", err)
		}
		if err := openRaw(`{}`, CallLimits{}); err == nil {
			t.Fatal("missing limits must be refused")
		}

		c := env.openWith(t, ctx, "live", callPluginArgs{Mode: "echo"}, limits)
		if err := c.Send(ctx, strings.Repeat("a", 101)); !errors.Is(err, ErrCallMessageTooLarge) {
			t.Fatalf("oversized message = %v", err)
		}
		if err := c.Send(ctx, "\xff"); !errors.Is(err, ErrCallMessageNotText) {
			t.Fatalf("binary message = %v", err)
		}
		// 恰好到上限的可以收发；插件回显时多出前缀，因而超限结束。
		fits := strings.Repeat("a", 100-len("echo:"))
		if err := c.Send(ctx, fits); err != nil {
			t.Fatal(err)
		}
		if got := nextMessage(t, c); got != "echo:"+fits {
			t.Fatalf("got %q", got)
		}
		if err := c.Send(ctx, strings.Repeat("a", 100)); err != nil {
			t.Fatal(err)
		}
		msgs, end := drain(t, c)
		wantEnd(t, end, CallEndPluginError)
		if len(msgs) != 0 || !strings.Contains(end.Message, "size limit") {
			t.Fatalf("msgs=%d end=%+v", len(msgs), end)
		}

		for _, tool := range []string{"live", "plain"} {
			_, end := drain(t, env.openWith(t, ctx, tool, callPluginArgs{Mode: "big_result", Size: 2049}, limits))
			wantEnd(t, end, CallEndPluginError)
			if !strings.Contains(end.Message, "size limit") {
				t.Fatalf("%s end = %+v", tool, end)
			}
			_, end = drain(t, env.openWith(t, ctx, tool, callPluginArgs{Mode: "big_result", Size: 1024}, limits))
			if len(resultText(t, end)) != 1024 {
				t.Fatalf("%s result was altered", tool)
			}
		}
	})
}

func TestOpenCall_GivenAPluginBreakingTheConvention_ThenItEndsAsPluginError(t *testing.T) {
	for _, tc := range []struct {
		mode string
		text string
		// delivered 表示此前的消息一定先于结束到达；拿到答复就出错的情形不作此保证。
		delivered bool
	}{
		{"gap", "out of order", true},
		{"short_count", "2", true},
		{"no_count", "agentre/call", false},
		{"fail_after_message", "plugin broke", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			onBothTransports(t, func(t *testing.T, env *callEnv) {
				before := env.clk.PendingTimers()
				c := env.open(t, "live", callPluginArgs{Mode: tc.mode})
				if tc.mode == "short_count" {
					waitForCondition(t, 5*time.Second, "wait for the missing message", func() bool { return env.clk.PendingTimers() > before })
					env.clk.Advance(time.Minute)
				}
				msgs, end := drain(t, c)
				wantEnd(t, end, CallEndPluginError)
				if !strings.Contains(end.Message, tc.text) {
					t.Fatalf("message = %q, want it to mention %q", end.Message, tc.text)
				}
				if got := strings.Join(msgs, ","); got != "one" && (tc.delivered || got != "") {
					t.Fatalf("messages = %v, want [one]", msgs)
				}
			})
		})
	}
}

func TestOpenCall_GivenAReceiveToolThatHangs_ThenSendingPausesAndReceiptsStillFlow(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		c := env.open(t, "live", callPluginArgs{Mode: "stuck_receive", Count: 40, Size: 8})
		for i := range 16 {
			if err := c.Send(testCtx(t), pluginhosttest.Numbered(i, 8)); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := c.Send(ctx, "one too many"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Send beyond the window = %v, want it to wait", err)
		}
		for i := range 40 {
			if got := nextMessage(t, c); got != pluginhosttest.Numbered(i, 8) {
				t.Fatalf("message %d = %q", i, got)
			}
		}
		c.Cancel()
		_, end := drain(t, c)
		wantEnd(t, end, CallEndCanceled)
		assertNoCallGoroutines(t)

		c = env.open(t, "live", callPluginArgs{Mode: "refuse_receive"})
		if err := c.Send(testCtx(t), "x"); err != nil {
			t.Fatal(err)
		}
		_, end = drain(t, c)
		wantEnd(t, end, CallEndPluginError)
	})
}

// 结束原因必须是插件收到的最后一样东西：正在途中的消息与回执先等它收下，排队的不再送出。
func TestOpenCall_GivenASlowReceiver_ThenTheEndIsTheLastThingItGets(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(env *callEnv, c *PluginCall)
		want CallEndReason
	}{
		{"user cancel", func(_ *callEnv, c *PluginCall) { c.Cancel() }, CallEndCanceled},
		{"plugin restart", func(env *callEnv, _ *PluginCall) { env.h.Apply([]Definition{env.def("2")}) }, CallEndRestarted},
	} {
		for _, answers := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, answers=%v", tc.name, answers), func(t *testing.T) {
				onBothTransports(t, func(t *testing.T, env *callEnv) {
					order := func() string {
						raw, _ := os.ReadFile(filepath.Join(env.stateDir, "order-k"))
						return string(raw)
					}
					c := env.open(t, "live", callPluginArgs{Mode: "slow_receive", Key: "k", Count: 2, Size: 8})
					if err := c.Send(testCtx(t), "in flight"); err != nil {
						t.Fatal(err)
					}
					nextMessage(t, c)
					waitForCondition(t, 10*time.Second, "both deliveries to be in flight", func() bool {
						return strings.Contains(order(), "begin in flight\n") && strings.Contains(order(), "begin receipt\n")
					})
					if err := c.Send(testCtx(t), "queued"); err != nil {
						t.Fatal(err)
					}
					nextMessage(t, c)

					tc.act(env, c)
					_, end := drain(t, c)
					wantEnd(t, end, tc.want)
					if answers {
						time.Sleep(100 * time.Millisecond)
						if got := order(); strings.Contains(got, "end") {
							t.Fatalf("end overtook deliveries in flight:\n%s", got)
						}
						env.release(t, "k")
					}
					if got := env.waitNote(t, "end-k"); got != string(tc.want) {
						t.Fatalf("plugin saw end reason %q", got)
					}
					if err := env.h.WaitSettled(testCtx(t)); err != nil {
						t.Fatalf("update is stuck: %v", err)
					}
					got := order()
					if strings.Contains(got, "queued") || strings.Count(got, "begin") != 2 || !strings.HasSuffix(got, "\nend\n") {
						t.Fatalf("plugin received:\n%s", got)
					}
					if answers && strings.Count(got, "took") != 2 {
						t.Fatalf("deliveries in flight were dropped:\n%s", got)
					}
				})
			})
		}
	}
}

// 插件不再读取时，写往它的内容会堵在管道里，SDK 的写入无法取消；更新与停用不能因此卡住，
// 旧进程也必须真的停下。
func TestOpenCall_GivenAPluginThatStopsReading_ThenItsProcessIsStillReplacedOrStopped(t *testing.T) {
	disabled := func(env *callEnv) {
		def := env.def("1")
		def.Enabled = false
		env.h.Apply([]Definition{def})
	}
	for _, tc := range []struct {
		name  string
		act   func(env *callEnv)
		want  CallEndReason
		alive int
	}{
		{"update", func(env *callEnv) { env.h.Apply([]Definition{env.def("2")}) }, CallEndRestarted, 1},
		{"disable", disabled, CallEndDisabled, 0},
		{"uninstall", func(env *callEnv) { env.h.Apply(nil) }, CallEndDisabled, 0},
		{"host close", func(env *callEnv) { _ = env.h.Close(context.Background()) }, CallEndUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCallEnv(t, "stdio", true)
			c := env.open(t, "live", callPluginArgs{Mode: "deaf"})
			for range 4 {
				if err := c.Send(testCtx(t), strings.Repeat("x", 200<<10)); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(200 * time.Millisecond)
			old := readStartPIDs(t, env.stateDir, "calls")[0]
			tc.act(env)
			_, end := drain(t, c)
			wantEnd(t, end, tc.want)
			if err := env.h.WaitSettled(testCtx(t)); err != nil {
				t.Fatalf("plugin is stuck: %v", err)
			}
			waitForCondition(t, 15*time.Second, "old process to stop", func() bool {
				return countAlivePIDs(t, env.stateDir, "calls") == tc.alive
			})
			pids := readStartPIDs(t, env.stateDir, "calls")
			if len(pids) != 1+tc.alive || (tc.alive == 1 && pids[1] == old) {
				t.Fatalf("started processes = %v", pids)
			}
		})
	}
}

func TestOpenCall_GivenThePluginProcessExits_ThenHeldAndOrdinaryEndDifferently(t *testing.T) {
	env := newCallEnv(t, "stdio", true)
	c := env.open(t, "live", callPluginArgs{Mode: "exit_on_bye", Key: "h"})
	if err := c.Send(testCtx(t), "bye"); err != nil {
		t.Fatal(err)
	}
	_, end := drain(t, c)
	wantEnd(t, end, CallEndPluginExited)

	waitForCondition(t, 10*time.Second, "plugin restart", func() bool {
		env.clk.Advance(time.Minute)
		// 刚退出、还没被发现时状态仍是就绪，所以要先看到第二个进程。
		return len(readStartPIDs(t, env.stateDir, "calls")) == 2 &&
			env.h.Status(callPluginID).State == StateReady && !env.h.isRestarting(callPluginID)
	})
	_, end = drain(t, env.open(t, "plain", callPluginArgs{Mode: "exit", Key: "o"}))
	wantEnd(t, end, CallEndOutcomeUnknown)
	if got := env.noteCount("runs-o"); got != 1 {
		t.Fatalf("ordinary call ran %d times, must not be retried", got)
	}
}

func TestOpenCall_GivenTheHTTPConnectionBreaks_ThenHeldAndOrdinaryEndDifferently(t *testing.T) {
	env := newCallEnv(t, "http", true)
	held := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "h"})
	ordinary := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "o"})
	env.waitNote(t, "ready-h")
	env.waitNote(t, "runs-o")
	env.srv.CloseClientConnections()

	_, end := drain(t, held)
	wantEnd(t, end, CallEndConnectionLost)
	_, end = drain(t, ordinary)
	wantEnd(t, end, CallEndOutcomeUnknown)
	if strings.Contains(end.Message, env.srv.URL) || strings.Contains(end.Message, "127.0.0.1") {
		t.Fatalf("message exposes the address: %q", end.Message)
	}

	_, end = drain(t, env.open(t, "plain", callPluginArgs{Key: "next"}))
	wantEnd(t, end, CallEndResult)
	if got := env.noteCount("runs-o"); got != 1 {
		t.Fatalf("ordinary call ran %d times, must not be retried", got)
	}
}

func TestOpenCall_GivenTheServerForgotTheSession_ThenOpeningIsResentOnceOnly(t *testing.T) {
	env := newCallEnv(t, "http", true)
	env.handler.set(env.newHandler())
	c := env.open(t, "live", callPluginArgs{Mode: "burst", Key: "k", Count: 3, Size: 4})
	msgs, end := drain(t, c)
	if len(msgs) != 3 || resultText(t, end) != "burst done" {
		t.Fatalf("msgs=%v end=%+v", msgs, end)
	}
	if got := env.noteCount("runs-k"); got != 1 {
		t.Fatalf("call ran %d times", got)
	}
}

// 会话失效的答复只证明被拒的那次请求没有执行；同一会话上已经在执行的调用不能跟着补发。
func TestHTTP_GivenAnotherRequestLearnsTheSessionIsGone_ThenARunningCallIsNotResent(t *testing.T) {
	for _, viaAgent := range []bool{false, true} {
		t.Run(fmt.Sprintf("agent=%v", viaAgent), func(t *testing.T) {
			env := newCallEnv(t, "http", true)
			ended := make(chan CallEnd, 1)
			ctx := testCtx(t)
			if viaAgent {
				go func() {
					_, err := env.h.Call(ctx, callPluginID, "plain", json.RawMessage(`{"mode":"wait","key":"r"}`))
					if err != nil {
						ended <- CallEnd{Reason: CallEndOutcomeUnknown}
						return
					}
					ended <- CallEnd{Reason: CallEndResult, Result: &Result{}}
				}()
			} else {
				c := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "r"})
				go func() {
					ev, _ := c.Next(context.Background())
					ended <- *ev.End
				}()
			}
			env.waitNote(t, "runs-r")
			env.handler.set(env.newHandler())
			_, end := drain(t, env.open(t, "plain", callPluginArgs{}))
			wantEnd(t, end, CallEndResult)
			if !viaAgent {
				wantEnd(t, <-ended, CallEndOutcomeUnknown)
			}
			env.release(t, "r")
			if viaAgent {
				wantEnd(t, <-ended, CallEndOutcomeUnknown)
			}
			if got := env.noteCount("runs-r"); got != 1 {
				t.Fatalf("running call ran %d times", got)
			}
		})
	}
}

// 一次请求断线会让宿主换掉整个会话，关闭旧会话要等上面的请求结束；保持打开的调用不能把它卡住。
func TestOpenCall_GivenAnotherHTTPRequestBreaks_ThenItDoesNotWaitForTheHeldOpenCall(t *testing.T) {
	env := newCallEnv(t, "http", true)
	held := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "h"})
	env.waitNote(t, "ready-h")
	var broke atomic.Bool
	env.handler.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || !broke.CompareAndSwap(false, true) {
			return false
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return false
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
		return true
	})
	done := make(chan error, 1)
	ctx := testCtx(t)
	go func() {
		_, err := env.h.Call(ctx, callPluginID, "plain", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("broken request must fail")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("broken request waits for the held-open call")
	}
	_, end := drain(t, held)
	wantEnd(t, end, CallEndConnectionLost)
}

func TestOpenCall_GivenNothingToCall_ThenOpeningFails(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		opts := OpenCallOptions{Limits: testCallLimits}
		ctx := testCtx(t)
		for _, tool := range []string{"missing", ReceiveToolName, EventToolName} {
			if _, err := env.h.OpenCall(ctx, callPluginID, tool, nil, opts); !errors.Is(err, ErrToolNotFound) {
				t.Fatalf("OpenCall(%s) = %v, want ErrToolNotFound", tool, err)
			}
		}
		if _, err := env.h.OpenCall(ctx, "unknown", "plain", nil, opts); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("unknown plugin = %v, want ErrUnavailable", err)
		}

		var live, receive *Tool
		for _, tl := range env.h.Tools(callPluginID) {
			switch tl.Name {
			case "live":
				live = &tl
			case ReceiveToolName:
				receive = &tl
			case "plain":
				if tl.HoldOpen {
					t.Fatal("undeclared tool reported as hold-open")
				}
			}
		}
		if live == nil || !live.HoldOpen {
			t.Fatalf("live = %+v, want HoldOpen", live)
		}
		if receive == nil || !receive.Hidden || !receive.AppHidden {
			t.Fatalf("receive tool = %+v, want hidden from agents and pages", receive)
		}
	})
}

// agent 直接调用同一个工具时，插件看不到打开信息，按普通工具返回。
func TestCall_GivenAHeldOpenToolUsedByAnAgent_ThenItIsAnOrdinaryCall(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		res, err := env.h.Call(testCtx(t), callPluginID, "live", nil)
		if err != nil || !strings.Contains(string(res.Content[0]), "not opened") {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}

func TestOpenCall_GivenTheHostCloses_ThenCallsEndAndNothingIsLeft(t *testing.T) {
	onBothTransports(t, func(t *testing.T, env *callEnv) {
		held := env.open(t, "live", callPluginArgs{Mode: "echo", Key: "h"})
		ordinary := env.open(t, "plain", callPluginArgs{Mode: "wait", Key: "o"})
		env.waitNote(t, "ready-h")
		env.waitNote(t, "runs-o")
		_ = env.h.Close(context.Background())
		for _, c := range []*PluginCall{held, ordinary} {
			_, end := drain(t, c)
			wantEnd(t, end, CallEndUnavailable)
		}
		if got := env.waitNote(t, "end-h"); got != string(CallEndUnavailable) {
			t.Fatalf("plugin saw end reason %q", got)
		}
		if env.http {
			env.waitNote(t, "canceled-o")
		}
		assertNoCallGoroutines(t)
	})
}
