package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

func httpPluginDef(syncID, rawURL, version string) Definition {
	return Definition{
		SyncID:   syncID,
		Key:      syncID,
		Name:     syncID,
		Version:  version,
		Enabled:  true,
		Resident: true,
		Plugin: &pluginspec.Plugin{
			Name:    syncID,
			Version: version,
			Servers: map[string]pluginspec.MCPServer{
				"default": {
					Type: pluginspec.ServerTypeHTTP,
					URL:  rawURL,
				},
			},
		},
	}
}

type blockingHTTPServer struct {
	srv         *httptest.Server
	callCount   atomic.Int32
	readCount   atomic.Int32
	deleteCount atomic.Int32

	callEntered   chan struct{}
	readEntered   chan struct{}
	deleteEntered chan struct{}

	releaseOnce    sync.Once
	release        chan struct{}
	releaseDelOnce sync.Once
	releaseDelete  chan struct{}

	mu          sync.Mutex
	interceptFn func(w http.ResponseWriter, r *http.Request) bool
}

func newBlockingHTTPServer(t *testing.T, blockDelete bool) *blockingHTTPServer {
	t.Helper()
	b := &blockingHTTPServer{
		callEntered:   make(chan struct{}, 8),
		readEntered:   make(chan struct{}, 8),
		deleteEntered: make(chan struct{}, 8),
		release:       make(chan struct{}),
		releaseDelete: make(chan struct{}),
	}

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "blocking-http-mcp", Version: "1.0.0"}, nil)
	mcpSrv.AddTool(&mcp.Tool{
		Name:        "hang",
		Description: "Blocks until released",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b.callCount.Add(1)
		select {
		case b.callEntered <- struct{}{}:
		default:
		}
		<-b.release
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "hang-done"}},
		}, nil
	})
	mcpSrv.AddTool(&mcp.Tool{
		Name:        "fast",
		Description: "Returns immediately",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "fast-ok"}},
		}, nil
	})
	mcpSrv.AddResource(&mcp.Resource{
		URI:      "ui://hang/page",
		Name:     "Hang Page",
		MIMEType: "text/html",
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b.readCount.Add(1)
		select {
		case b.readEntered <- struct{}{}:
		default:
		}
		<-b.release
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      "ui://hang/page",
					MIMEType: "text/html",
					Text:     "<html><body>ok</body></html>",
				},
			},
		}, nil
	})

	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, nil)

	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			b.deleteCount.Add(1)
			select {
			case b.deleteEntered <- struct{}{}:
			default:
			}
			if blockDelete {
				<-b.releaseDelete
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		b.mu.Lock()
		fn := b.interceptFn
		b.mu.Unlock()
		if fn != nil && fn(w, r) {
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))

	t.Cleanup(func() {
		b.ReleaseAll()
		b.srv.Close()
	})
	return b
}

func (b *blockingHTTPServer) SetIntercept(fn func(w http.ResponseWriter, r *http.Request) bool) {
	b.mu.Lock()
	b.interceptFn = fn
	b.mu.Unlock()
}

func (b *blockingHTTPServer) Release() {
	b.releaseOnce.Do(func() { close(b.release) })
}

func (b *blockingHTTPServer) ReleaseDelete() {
	b.releaseDelOnce.Do(func() { close(b.releaseDelete) })
}

func (b *blockingHTTPServer) ReleaseAll() {
	b.Release()
	b.ReleaseDelete()
}

func assertNoGoroutineLeak(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+4 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("possible goroutine leak: before=%d after=%d", before, runtime.NumGoroutine())
}

// 1a. Host.Close with an unanswered HTTP tool call in flight.
func TestHostClose_GivenUnansweredHTTPToolCallInFlight_ThenClosesPromptlyAndErrorsCaller(t *testing.T) {
	b := newBlockingHTTPServer(t, false)
	h := New(Options{ConnectTimeout: 3 * time.Second})
	applyAndWait(t, h, []Definition{httpPluginDef("p-hang-call", b.srv.URL, "1.0.0")})

	beforeGoroutines := runtime.NumGoroutine()

	type callOutcome struct {
		res *Result
		err error
	}
	callDone := make(chan callOutcome, 1)
	go func() {
		res, err := h.Call(context.Background(), "p-hang-call", "hang", nil)
		callDone <- callOutcome{res: res, err: err}
	}()

	select {
	case <-b.callEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hang tool call to reach server")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		closeDone <- h.Close(closeCtx)
	}()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Host.Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		b.ReleaseAll()
		t.Fatal("Host.Close hung with unanswered HTTP tool call in flight")
	}

	select {
	case out := <-callDone:
		if out.err == nil {
			t.Fatalf("interrupted Call succeeded unexpectedly: %+v", out.res)
		}
		if out.res != nil {
			t.Fatalf("interrupted Call returned non-nil result: %+v", out.res)
		}
	case <-time.After(2 * time.Second):
		b.ReleaseAll()
		t.Fatal("interrupted Call did not return promptly after Host.Close")
	}

	if got := b.callCount.Load(); got != 1 {
		t.Fatalf("hang tool call count = %d, want 1 (must not resend)", got)
	}

	b.ReleaseAll()
	assertNoGoroutineLeak(t, beforeGoroutines)
}

// 1b. Host.Close with an unanswered HTTP ReadResource in flight.
func TestHostClose_GivenUnansweredHTTPReadResourceInFlight_ThenClosesPromptlyAndErrorsCaller(t *testing.T) {
	b := newBlockingHTTPServer(t, false)
	h := New(Options{ConnectTimeout: 3 * time.Second})
	applyAndWait(t, h, []Definition{httpPluginDef("p-hang-res", b.srv.URL, "1.0.0")})

	beforeGoroutines := runtime.NumGoroutine()

	type readOutcome struct {
		res *PageResource
		err error
	}
	readDone := make(chan readOutcome, 1)
	go func() {
		res, err := h.ReadResource(context.Background(), "p-hang-res", "ui://hang/page")
		readDone <- readOutcome{res: res, err: err}
	}()

	select {
	case <-b.readEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReadResource to reach server")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		closeDone <- h.Close(closeCtx)
	}()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Host.Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		b.ReleaseAll()
		t.Fatal("Host.Close hung with unanswered HTTP ReadResource in flight")
	}

	select {
	case out := <-readDone:
		if out.err == nil {
			t.Fatalf("interrupted ReadResource succeeded unexpectedly: %+v", out.res)
		}
		if out.res != nil {
			t.Fatalf("interrupted ReadResource returned non-nil result: %+v", out.res)
		}
	case <-time.After(2 * time.Second):
		b.ReleaseAll()
		t.Fatal("interrupted ReadResource did not return promptly after Host.Close")
	}

	if got := b.readCount.Load(); got != 1 {
		t.Fatalf("ReadResource count = %d, want 1 (must not resend)", got)
	}

	b.ReleaseAll()
	assertNoGoroutineLeak(t, beforeGoroutines)
}

// 1c. One request on an HTTP session fails with broken connection or 404 session-unknown
// while another request on the same session is still unanswered.
func TestHTTPSessionLost_GivenAnotherRequestInFlight_ThenFailingCallerReturnsPromptly(t *testing.T) {
	t.Run("broken connection does not block caller or cancel sibling request", func(t *testing.T) {
		b := newBlockingHTTPServer(t, false)
		h := New(Options{ConnectTimeout: 3 * time.Second})
		defer func() {
			b.ReleaseAll()
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = h.Close(closeCtx)
		}()
		applyAndWait(t, h, []Definition{httpPluginDef("p-broken", b.srv.URL, "1.0.0")})

		beforeGoroutines := runtime.NumGoroutine()

		// Start sibling request that legitimately stays in flight.
		type callOutcome struct {
			res *Result
			err error
		}
		siblingDone := make(chan callOutcome, 1)
		go func() {
			res, err := h.Call(context.Background(), "p-broken", "hang", nil)
			siblingDone <- callOutcome{res: res, err: err}
		}()

		select {
		case <-b.callEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sibling request to reach server")
		}

		// Break the next POST connection (the second caller).
		var broke atomic.Bool
		b.SetIntercept(func(w http.ResponseWriter, r *http.Request) bool {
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

		failingDone := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-broken", "fast", nil)
			failingDone <- err
		}()

		select {
		case err := <-failingDone:
			if err == nil {
				t.Fatal("expected broken connection call to return error")
			}
		case <-time.After(1500 * time.Millisecond):
			b.ReleaseAll()
			t.Fatal("broken connection caller hung waiting for sibling request on old session")
		}

		// Sibling request must still be running (not canceled by lost session).
		select {
		case out := <-siblingDone:
			t.Fatalf("sibling request ended prematurely on lost session: res=%+v err=%v", out.res, out.err)
		case <-time.After(120 * time.Millisecond):
		}

		// Release sibling request and verify it succeeds normally.
		b.Release()
		select {
		case out := <-siblingDone:
			if out.err != nil {
				t.Fatalf("sibling request failed after release: %v", out.err)
			}
			if out.res == nil || len(out.res.Content) == 0 {
				t.Fatalf("sibling request returned empty result: %+v", out.res)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("sibling request did not complete after release")
		}

		// Subsequent call must reconnect on a fresh session and succeed.
		res, err := h.Call(context.Background(), "p-broken", "fast", nil)
		if err != nil {
			t.Fatalf("follow-up fast call after reconnect failed: %v", err)
		}
		if res == nil || len(res.Content) == 0 {
			t.Fatalf("follow-up fast call returned empty result: %+v", res)
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := h.Close(closeCtx); err != nil {
			t.Fatalf("Host.Close: %v", err)
		}
		assertNoGoroutineLeak(t, beforeGoroutines)
	})

	t.Run("session unknown 404 returns promptly and Host.Close cleans up background close", func(t *testing.T) {
		b := newBlockingHTTPServer(t, false)
		h := New(Options{ConnectTimeout: 3 * time.Second})
		applyAndWait(t, h, []Definition{httpPluginDef("p-404", b.srv.URL, "1.0.0")})

		beforeGoroutines := runtime.NumGoroutine()

		siblingDone := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-404", "hang", nil)
			siblingDone <- err
		}()

		select {
		case <-b.callEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sibling request to reach server")
		}

		var sent404 atomic.Bool
		b.SetIntercept(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost || r.Header.Get("Mcp-Session-Id") == "" {
				return false
			}
			if !sent404.CompareAndSwap(false, true) {
				return false
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("session not found"))
			return true
		})

		retryDone := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-404", "fast", nil)
			retryDone <- err
		}()

		select {
		case err := <-retryDone:
			if err != nil {
				t.Fatalf("404 retry call failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			b.ReleaseAll()
			t.Fatal("404 caller hung waiting for sibling request on old session")
		}

		// Close host while sibling on the old retired session is still unanswered:
		// must cancel sibling, end background old.Close(), and return promptly.
		closeDone := make(chan error, 1)
		go func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			closeDone <- h.Close(closeCtx)
		}()

		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("Host.Close: %v", err)
			}
		case <-time.After(2 * time.Second):
			b.ReleaseAll()
			t.Fatal("Host.Close hung waiting for retired session close")
		}

		select {
		case err := <-siblingDone:
			if err == nil {
				t.Fatal("expected unanswered sibling to error on Host.Close")
			}
		case <-time.After(2 * time.Second):
			b.ReleaseAll()
			t.Fatal("sibling call did not return after Host.Close")
		}

		b.ReleaseAll()
		assertNoGoroutineLeak(t, beforeGoroutines)
	})
}

// 1d. HTTP server never answers the session DELETE sent by Close.
func TestHostClose_GivenUnansweredHTTPSessionDelete_ThenClosesWithinBound(t *testing.T) {
	t.Run("respects close ctx deadline shorter than SDK closeDeleteTimeout", func(t *testing.T) {
		b := newBlockingHTTPServer(t, true)
		h := New(Options{ConnectTimeout: 3 * time.Second})
		applyAndWait(t, h, []Definition{httpPluginDef("p-del-ctx", b.srv.URL, "1.0.0")})

		beforeGoroutines := runtime.NumGoroutine()

		callDone := make(chan error, 1)
		go func() {
			_, err := h.Call(context.Background(), "p-del-ctx", "hang", nil)
			callDone <- err
		}()

		select {
		case <-b.callEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for hang tool call to reach server")
		}

		start := time.Now()
		closeDone := make(chan error, 1)
		go func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			closeDone <- h.Close(closeCtx)
		}()

		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("Host.Close: %v", err)
			}
		case <-time.After(1500 * time.Millisecond):
			b.ReleaseAll()
			t.Fatalf("Host.Close took >1.5s despite 400ms closeCtx deadline (elapsed=%v)", time.Since(start))
		}

		select {
		case err := <-callDone:
			if err == nil {
				t.Fatal("expected in-flight call to fail on Host.Close")
			}
		case <-time.After(1 * time.Second):
			b.ReleaseAll()
			t.Fatal("in-flight call did not return promptly")
		}

		if b.deleteCount.Load() == 0 {
			t.Fatal("expected session DELETE to be attempted")
		}

		b.ReleaseAll()
		assertNoGoroutineLeak(t, beforeGoroutines)
	})

	t.Run("bounds session DELETE even with context.Background", func(t *testing.T) {
		b := newBlockingHTTPServer(t, true)
		h := New(Options{ConnectTimeout: 3 * time.Second})
		applyAndWait(t, h, []Definition{httpPluginDef("p-del-bg", b.srv.URL, "1.0.0")})

		beforeGoroutines := runtime.NumGoroutine()

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- h.Close(context.Background())
		}()

		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("Host.Close: %v", err)
			}
		case <-time.After(2500 * time.Millisecond):
			b.ReleaseAll()
			t.Fatal("Host.Close(context.Background()) took >2.5s on unanswered DELETE")
		}

		if b.deleteCount.Load() == 0 {
			t.Fatal("expected session DELETE to be attempted")
		}

		b.ReleaseAll()
		assertNoGoroutineLeak(t, beforeGoroutines)
	})
}

// 1e. Removing / updating / disabling through the normal reconcile path keeps draining rules.
func TestReconcile_GivenInFlightHTTPCall_ThenUpdateDisableRemoveKeepDraining(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(base Definition) []Definition
	}{
		{
			name: "update",
			mutate: func(base Definition) []Definition {
				updated := base
				updated.Version = "2.0.0"
				updated.Plugin = &pluginspec.Plugin{
					Name:    base.SyncID,
					Version: "2.0.0",
					Servers: base.Plugin.Servers,
				}
				return []Definition{updated}
			},
		},
		{
			name: "disable",
			mutate: func(base Definition) []Definition {
				disabled := base
				disabled.Enabled = false
				return []Definition{disabled}
			},
		},
		{
			name: "remove",
			mutate: func(_ Definition) []Definition {
				return nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newBlockingHTTPServer(t, false)
			h := New(Options{ConnectTimeout: 3 * time.Second})
			defer func() {
				b.ReleaseAll()
				closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = h.Close(closeCtx)
			}()

			def := httpPluginDef("p-drain-"+tc.name, b.srv.URL, "1.0.0")
			applyAndWait(t, h, []Definition{def})

			type callOutcome struct {
				res *Result
				err error
			}
			callDone := make(chan callOutcome, 1)
			go func() {
				res, err := h.Call(context.Background(), def.SyncID, "hang", nil)
				callDone <- callOutcome{res: res, err: err}
			}()

			select {
			case <-b.callEntered:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for hang call to reach server")
			}

			h.Apply(tc.mutate(def))

			// Normal reconcile must drain, not cancel the in-flight call.
			select {
			case out := <-callDone:
				t.Fatalf("%s canceled in-flight call instead of draining: res=%+v err=%v", tc.name, out.res, out.err)
			case <-time.After(150 * time.Millisecond):
			}

			b.Release()

			select {
			case out := <-callDone:
				if out.err != nil {
					t.Fatalf("in-flight call failed during %s drain: %v", tc.name, out.err)
				}
				if out.res == nil || len(out.res.Content) == 0 {
					t.Fatalf("in-flight call returned empty result during %s drain: %+v", tc.name, out.res)
				}
				var txt struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(out.res.Content[0], &txt)
				if txt.Text != "hang-done" {
					t.Fatalf("unexpected call result text %q, want hang-done", txt.Text)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("in-flight call did not finish after release during %s", tc.name)
			}

			waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := h.WaitSettled(waitCtx); err != nil {
				t.Fatalf("WaitSettled after %s: %v", tc.name, err)
			}
			if tc.name == "disable" {
				if st := h.Status(def.SyncID); st.State != StateStopped {
					t.Fatalf("status after disable = %s, want stopped", st.State)
				}
			}
			if tc.name == "remove" {
				_, err := h.Call(context.Background(), def.SyncID, "fast", nil)
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("call after remove err = %v, want ErrNotFound", err)
				}
			}
		})
	}
}
