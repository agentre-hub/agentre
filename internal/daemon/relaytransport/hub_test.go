package relaytransport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// record 记一条，满了就丢，绝不等。链路的回调跑在 Run 自己的 goroutine 上（见 HubLinkOptions），
// 在那里等 channel 会把 Run 卡死；用例只断言最先几条。
func record[T any](ch chan<- T, v T) {
	select {
	case ch <- v:
	default:
	}
}

// TestHubLink_GivenRelayDropsAndRecovers_WhenRunning_ThenReconnectsRenewsAndExchangesFrames
// covers the daemon-owned part of R14/R20: a failed dial and a dropped outbound
// connection retry with backoff, the replacement sends pings that renew the server
// TTL, and the raw frame seam remains available to the future multiplexer.
func TestHubLink_GivenRelayDropsAndRecovers_WhenRunning_ThenReconnectsRenewsAndExchangesFrames(t *testing.T) {
	var attempts atomic.Int32
	connected := make(chan int, 2)
	pings := make(chan struct{}, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/relay/daemon", r.URL.Path)
		if got := r.Header.Get("Authorization"); got != "Bearer device-access-token" {
			t.Errorf("Authorization = %q, want device bearer token", got)
		}

		attempt := int(attempts.Add(1))
		if attempt == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}

		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		record(connected, attempt)
		if attempt == 2 {
			return // force a post-dial disconnect; the next connection must re-register.
		}

		ws.SetPingHandler(func(appData string) error {
			record(pings, struct{}{})
			return ws.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
		})
		for {
			messageType, payload, readErr := ws.ReadMessage()
			if readErr != nil {
				return
			}
			if messageType == websocket.BinaryMessage && string(payload) == "outbound" {
				if err := ws.WriteMessage(websocket.BinaryMessage, []byte("inbound")); err != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(server.Close)

	retryDelays := make(chan time.Duration, 2)
	dialed := make(chan struct{}, 2)
	disconnected := make(chan error, 1)
	link := NewHubLink(HubLinkOptions{
		ServerURL:         server.URL,
		AccessToken:       "device-access-token",
		HeartbeatInterval: 10 * time.Millisecond,
		RetryInitial:      time.Second,
		RetryMax:          4 * time.Second,
		RetryWait: func(_ context.Context, delay time.Duration) error {
			record(retryDelays, delay)
			return nil // deterministic test clock: advance every retry immediately.
		},
		Random: func() float64 { return 1 },
		OnDial: func() {
			record(dialed, struct{}{})
		},
		OnDisconnect: func(err error) {
			record(disconnected, err)
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-runDone)
	})

	require.Equal(t, 2, <-connected, "the first successful dial must be registered")
	require.Equal(t, 3, <-connected, "a dropped connection must be re-established")
	assert.Equal(t, time.Second, <-retryDelays, "failed dials begin at the configured backoff")
	assert.Equal(t, 2*time.Second, <-retryDelays, "an immediately dropped connection compounds the reconnect backoff")
	<-dialed
	<-dialed
	require.Error(t, <-disconnected, "the drop must be observable to the multiplexer seam")

	// 读期限只有 20ms，pong 晚到就会再断线重连一次，这是产品的正常行为。Send 断线时不排队，
	// 按约定（见 ErrHubUnavailable）等下一次 OnDial 再发。
	sendOutbound := func() { _ = link.Send(websocket.BinaryMessage, []byte("outbound")) }
	sendOutbound()
	deadline := time.After(time.Second)
	for received := false; !received; {
		select {
		case frame := <-link.Receive():
			assert.Equal(t, websocket.BinaryMessage, frame.MessageType)
			assert.Equal(t, []byte("inbound"), frame.Payload)
			received = true
		case <-dialed:
			sendOutbound()
		case <-deadline:
			t.Fatal("relay response did not reach the hub frame seam")
		}
	}
	select {
	case <-pings:
	case <-time.After(time.Second):
		t.Fatal("hub link did not send a heartbeat to renew the relay registration")
	}
}

// TestHubLink_GivenRetryClockFailsOutsideShutdown_WhenTheRelayDialFails_ThenRunReportsIt
// pins the one way the reconnect loop is allowed to end without a shutdown: the
// retry clock itself failed. Returning nil there would leave the relay
// permanently down while the daemon believes Run finished normally — the
// silently-dead reconnect loop this transport exists to avoid.
func TestHubLink_GivenRetryClockFailsOutsideShutdown_WhenTheRelayDialFails_ThenRunReportsIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	brokenClock := errors.New("retry clock stopped")
	link := NewHubLink(HubLinkOptions{
		ServerURL:   server.URL,
		AccessToken: "device-access-token",
		RetryWait: func(context.Context, time.Duration) error {
			return brokenClock // not a cancellation: the clock seam itself is broken.
		},
	})

	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(context.Background()) }()
	select {
	case err := <-runDone:
		require.ErrorIs(t, err, brokenClock,
			"a retry wait that failed for a reason other than shutdown must reach the daemon, not look like a clean exit")
	case <-time.After(2 * time.Second):
		t.Fatal("Run never returned after the retry clock failed")
	}
}

// TestHubLink_GivenShutdown_WhenItArrivesBeforeDuringOrBetweenDials_ThenRunExitsCleanly
// covers the degraded outcome each //nolint:nilerr in Run preserves: once ctx is
// canceled the swallowed error is only the shutdown surfacing through the dialer
// or the retry clock, so Run reports success and stops — it must not retry, and
// the daemon must not see shutdown as a relay failure.
func TestHubLink_GivenShutdown_WhenItArrivesBeforeDuringOrBetweenDials_ThenRunExitsCleanly(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	t.Run("already canceled before the first dial", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		link := NewHubLink(HubLinkOptions{
			ServerURL: server.URL,
			RetryWait: func(context.Context, time.Duration) error { return nil },
			OnDial:    func() { t.Error("a canceled link must not dial the relay") },
		})
		before := requests.Load()
		require.NoError(t, link.Run(ctx))
		assert.Equal(t, before, requests.Load(), "a canceled link must not reach the relay at all")
	})

	t.Run("canceled while the dial is in flight", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		var retries atomic.Int32
		link := NewHubLink(HubLinkOptions{
			ServerURL: server.URL,
			// The provider runs at the start of every dial (see HubLinkOptions):
			// canceling here lands the shutdown inside the dial deterministically.
			AccessTokenProvider: func() string {
				cancel()
				return "device-access-token"
			},
			RetryWait: func(context.Context, time.Duration) error {
				retries.Add(1)
				return nil
			},
			OnDial: func() { t.Error("a dial aborted by shutdown must not count as connected") },
		})
		runDone := make(chan error, 1)
		go func() { runDone <- link.Run(ctx) }()
		select {
		case err := <-runDone:
			require.NoError(t, err, "a dial aborted by our own shutdown is not a relay failure")
		case <-time.After(2 * time.Second):
			t.Fatal("Run never returned after the dial was aborted by shutdown")
		}
		assert.Zero(t, retries.Load(), "a dial aborted by shutdown must not be backed off and retried")
	})

	t.Run("canceled while backing off between dials", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		link := NewHubLink(HubLinkOptions{
			ServerURL: server.URL,
			// Production's waitForHubRetry reports cancellation exactly this way.
			RetryWait: func(waitCtx context.Context, _ time.Duration) error {
				cancel()
				<-waitCtx.Done()
				return waitCtx.Err()
			},
		})
		runDone := make(chan error, 1)
		go func() { runDone <- link.Run(ctx) }()
		select {
		case err := <-runDone:
			require.NoError(t, err, "a backoff ended by shutdown is not a relay failure")
		case <-time.After(2 * time.Second):
			t.Fatal("Run never returned after the backoff was canceled")
		}
	})
}

// TestHubLink_GivenAccessTokenProvider_WhenRunning_ThenEachDialReResolvesTheToken
// pins the R4/R14 seam that lets the daemon own state while HubLink stays
// transport-only: the provider is consulted at every dial, so an access token
// that expires mid-connection is replaced by the fresh one on the next reconnect.
func TestHubLink_GivenAccessTokenProvider_WhenRunning_ThenEachDialReResolvesTheToken(t *testing.T) {
	var (
		mu          sync.Mutex
		authHeaders []string
	)
	upgrader := websocket.Upgrader{}
	conns := make(chan *websocket.Conn, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()

		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conns <- ws
		// Keep the connection open until the test (or the peer) closes it.
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	var token atomic.Value
	token.Store("token-1")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessToken:         "token-0", // stale static fallback; the provider must win
		AccessTokenProvider: func() string { return token.Load().(string) },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Second,
		RetryMax:            4 * time.Second,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-runDone)
	})

	var first *websocket.Conn
	select {
	case first = <-conns:
	case <-time.After(2 * time.Second):
		t.Fatal("first relay dial never happened")
	}
	mu.Lock()
	assert.Equal(t, "Bearer token-1", authHeaders[0], "the provider value is used for the first dial")
	mu.Unlock()

	// Rotate the token while the first connection is still up, then drop it:
	// the reconnect must re-resolve the provider and dial with the fresh token.
	token.Store("token-2")
	_ = first.Close()
	select {
	case <-conns:
	case <-time.After(2 * time.Second):
		t.Fatal("relay did not reconnect after the connection was dropped")
	}
	mu.Lock()
	assert.Equal(t, "Bearer token-2", authHeaders[1], "each dial must re-resolve the token provider")
	mu.Unlock()
}

// TestHubLink_GivenServerURLProvider_WhenTheDaemonIsNotLoggedInYet_ThenItWaitsAndConnectsAfterLogin
// 覆盖「先起服务、后 agentred login」这条路径：daemon 启动时还没登录，链路必须留在
// 重试循环里等，而不是当作「不存在」——login 是另一个进程，它写完 state.json 就退出，
// 没有任何东西会回来把链路建起来。
func TestHubLink_GivenServerURLProvider_WhenTheDaemonIsNotLoggedInYet_ThenItWaitsAndConnectsAfterLogin(t *testing.T) {
	upgrader := websocket.Upgrader{}
	conns := make(chan *websocket.Conn, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conns <- ws
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	var serverURL atomic.Value
	serverURL.Store("") // 还没登录：解析不出端点
	var resolved atomic.Int64

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURLProvider: func() string {
			resolved.Add(1)
			return serverURL.Load().(string)
		},
		AccessTokenProvider: func() string { return "token-1" },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Second,
		RetryMax:            4 * time.Second,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-runDone)
	})

	// 未登录期间：Run 必须还活着并反复重新解析，而不是退出或空连一气。
	require.Eventually(t, func() bool { return resolved.Load() >= 3 }, 2*time.Second, 10*time.Millisecond,
		"未登录时 Run 应当留在重试循环里反复重新解析端点")
	select {
	case <-conns:
		t.Fatal("端点解析不出来时不该发起连接")
	default:
	}

	// 另一个进程完成了 login。
	serverURL.Store(server.URL)
	select {
	case <-conns:
	case <-time.After(2 * time.Second):
		t.Fatal("登录之后同一个 Run 循环应当连上去，不需要重启进程")
	}
}

// 未登录是稳态,不是反复发生的故障:LAN-only 的 daemon 可以一直不登录,而重试退避
// 封顶 60s —— 每轮都记一行就是每天一千多行噪声,还会把真正的失败淹掉。只在进入这个
// 状态时记一次。
func TestHubLink_GivenNoAccount_WhenRetryingForever_ThenSaysSoOnceNotEveryRound(t *testing.T) {
	var (
		mu    sync.Mutex
		lines []string
	)
	var rounds atomic.Int64

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURLProvider: func() string {
			rounds.Add(1)
			return "" // 一直没有账号
		},
		AccessTokenProvider: func() string { return "" },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Second,
		RetryMax:            4 * time.Second,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, fmt.Sprintf(format, args...))
		},
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	require.Eventually(t, func() bool { return rounds.Load() >= 5 }, 2*time.Second, 10*time.Millisecond,
		"重试循环应当一直在跑")
	cancel()
	require.NoError(t, <-runDone)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, lines, 1, "转了 %d 轮，只该说一次「还没有账号可连」，实际记了 %d 行", rounds.Load(), len(lines))
	assert.Contains(t, lines[0], "no account")
}

// 401 与「连不上」是两种完全不同的处境，退避重试却长得一模一样。凭据被服务端拒绝时
// 重试永远不会成功——机器要么已被解除授权，要么它登录的那个账号在服务端已经不存在
// （例如库被重建）。这两种都只能靠人 logout 后重新 login，所以这一行必须把话说清楚，
// 而不是混在一串 "relay dial failed" 里让人对着一台恒离线的机器猜。
func TestHubLink_GivenServerRejectsTheCredential_ThenSaysItNeedsAFreshLoginNotJustRetrying(t *testing.T) {
	var (
		mu    sync.Mutex
		lines []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":30304}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessTokenProvider: func() string { return "stale-token" },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Millisecond,
		RetryMax:            2 * time.Millisecond,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, fmt.Sprintf(format, args...))
		},
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range lines {
			if strings.Contains(l, "agentred login") {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "401 必须给出可执行的下一步，实际记了: %v", lines)

	cancel()
	require.NoError(t, <-runDone)
}

// TestHubLink_Given401_WhenRefreshSucceeds_ThenRedialsImmediatelyWithTheFreshCredential
// covers the P2 upgrade behavior: an upgraded daemon's first 401 on the relay
// dial must not be treated as permanent right away. Run must call
// RefreshCredential exactly once, and — on success — redial at once (no
// backoff wait) using whatever AccessTokenProvider now returns.
func TestHubLink_Given401_WhenRefreshSucceeds_ThenRedialsImmediatelyWithTheFreshCredential(t *testing.T) {
	var attempts atomic.Int32
	upgrader := websocket.Upgrader{}
	dialed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		auth := r.Header.Get("Authorization")
		if attempt == 1 {
			assert.Equal(t, "Bearer stale-token", auth, "the first dial presents the token on hand before any refresh")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		assert.Equal(t, "Bearer fresh-token", auth, "the redial must present the token RefreshCredential rotated in")
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		dialed <- struct{}{}
		for {
			if _, _, readErr := ws.ReadMessage(); readErr != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	var token atomic.Value
	token.Store("stale-token")
	var refreshCalls, backoffCalls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessTokenProvider: func() string { return token.Load().(string) },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Millisecond,
		RetryMax:            2 * time.Millisecond,
		RetryWait: func(context.Context, time.Duration) error {
			backoffCalls.Add(1)
			return nil
		},
		Random: func() float64 { return 1 },
		RefreshCredential: func(context.Context) error {
			refreshCalls.Add(1)
			token.Store("fresh-token")
			return nil
		},
		Logf: t.Logf,
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("link never connected using the refreshed credential")
	}
	assert.Equal(t, int32(1), refreshCalls.Load(), "exactly one refresh for the first 401")
	assert.Equal(t, int32(2), attempts.Load(), "one rejected dial plus one successful redial")
	assert.Zero(t, backoffCalls.Load(), "the redial after a successful refresh must not wait for backoff")

	cancel()
	require.NoError(t, <-runDone)
}

// TestHubLink_Given401AfterARefreshAndAnOutage_ThenRefreshesAgain covers a
// rejection period that ended without a connection: a 401 fixed by a refresh,
// then an outage (non-401 dial failures) long enough for that fresh token to
// lapse, then another 401. That second 401 starts a new rejection period and
// earns its own refresh — not the permanent "run agentred logout" state.
func TestHubLink_Given401AfterARefreshAndAnOutage_ThenRefreshesAgain(t *testing.T) {
	var attempts atomic.Int32
	var token atomic.Value
	token.Store("stale-token")
	upgrader := websocket.Upgrader{}
	dialed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempt := attempts.Add(1); {
		case attempt == 1:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		case attempt == 2:
			http.Error(w, "outage", http.StatusServiceUnavailable)
			return
		case r.Header.Get("Authorization") != "Bearer fresh-2":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		dialed <- struct{}{}
		for {
			if _, _, readErr := ws.ReadMessage(); readErr != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	var (
		refreshCalls atomic.Int32
		mu           sync.Mutex
		lines        []string
	)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessTokenProvider: func() string { return token.Load().(string) },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Millisecond,
		RetryMax:            2 * time.Millisecond,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
		RefreshCredential: func(context.Context) error {
			token.Store(fmt.Sprintf("fresh-%d", refreshCalls.Add(1)))
			return nil
		},
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, fmt.Sprintf(format, args...))
		},
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("the second 401 was never refreshed, so the link never connected")
	}
	assert.Equal(t, int32(2), refreshCalls.Load(), "each rejection period gets its own refresh")
	mu.Lock()
	for _, l := range lines {
		assert.NotContains(t, l, "agentred login", "a refreshable 401 must not be reported as needing a fresh login")
	}
	mu.Unlock()

	cancel()
	require.NoError(t, <-runDone)
}

// TestHubLink_Given401_WhenRefreshIsRejected_ThenEntersThePermanentNeedsLoginState
// covers the other half of P2: when the refresh itself is rejected by the
// server, Run must fall into exactly today's permanent "needs re-login" state
// — and must not keep hammering the refresh endpoint on every subsequent 401
// once that rejection is confirmed.
func TestHubLink_Given401_WhenRefreshIsRejected_ThenEntersThePermanentNeedsLoginState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":30304}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	var (
		refreshCalls atomic.Int32
		mu           sync.Mutex
		lines        []string
	)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessTokenProvider: func() string { return "stale-token" },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Millisecond,
		RetryMax:            2 * time.Millisecond,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
		RefreshCredential: func(context.Context) error {
			refreshCalls.Add(1)
			return fmt.Errorf("%w: invalid_grant", ErrRelayCredentialRejected)
		},
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, fmt.Sprintf(format, args...))
		},
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range lines {
			if strings.Contains(l, "agentred login") {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "a refresh that is itself rejected must still fall into today's permanent state")

	// Give the fast retry loop (1-2ms backoff) many more rounds; a confirmed
	// rejection must not send another refresh on every one of them.
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, int32(1), refreshCalls.Load(),
		"a confirmed permanent rejection must not be retried on every subsequent 401")

	cancel()
	require.NoError(t, <-runDone)
}

// TestHubLink_Given401_WhenCredentialRefreshFailsTransiently_ThenKeepsRetryingWithoutClaimingPermanentRejection
// covers the boundary the other two tests do not: a refresh attempt that
// fails for a transient reason (network blip, 5xx) is not evidence the
// account was deauthorized. It must not be reported as the permanent
// needs-re-login state, and must be retried on the next 401 rather than
// given up on after one try.
func TestHubLink_Given401_WhenCredentialRefreshFailsTransiently_ThenKeepsRetryingWithoutClaimingPermanentRejection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":30304}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	var (
		refreshCalls atomic.Int32
		mu           sync.Mutex
		lines        []string
	)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	link := NewHubLink(HubLinkOptions{
		ServerURL:           server.URL,
		AccessTokenProvider: func() string { return "stale-token" },
		HeartbeatInterval:   100 * time.Millisecond,
		RetryInitial:        time.Millisecond,
		RetryMax:            2 * time.Millisecond,
		RetryWait:           func(context.Context, time.Duration) error { return nil },
		Random:              func() float64 { return 1 },
		RefreshCredential: func(context.Context) error {
			refreshCalls.Add(1)
			return errors.New("refresh endpoint unreachable")
		},
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, fmt.Sprintf(format, args...))
		},
	})
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	require.Eventually(t, func() bool { return refreshCalls.Load() >= 3 }, 2*time.Second, 10*time.Millisecond,
		"a transient refresh failure must keep being retried, not attempted once and given up on")

	mu.Lock()
	for _, l := range lines {
		assert.NotContains(t, l, "agentred login",
			"a transient refresh failure must never be reported as the permanent needs-re-login state")
	}
	mu.Unlock()

	cancel()
	require.NoError(t, <-runDone)
}

// Given 中继送来一帧超出上限的载荷,When 读循环收它,Then 这一帧不投递、链路重连,
// 重连后的正常帧照常送达。
//
// 直连那条 WebSocket 早就封了顶(protorpc/transport.go 的 SetReadLimit),中继这条
// 一直没有 —— 对端说多大就分配多大。中继帧来自账号服务器转发的另一台设备,不是
// 本机可信输入,所以两条路必须同样有界。
//
// 断开而不是「跳过这一帧」是 WebSocket 的既定语义(gorilla 超限即回 1009 关闭),
// 也正确:超限说明对面要么坏了要么不怀好意,继续按帧边界读下去没有意义。
func TestHubLink_GivenAnOversizedRelayFrame_WhenReading_ThenItIsRejectedAndTheLinkRecovers(t *testing.T) {
	const limit = 1 << 10

	var attempts atomic.Int32
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		if attempts.Add(1) == 1 {
			// 超限帧:发完就等对面按 1009 关连接。
			_ = ws.WriteMessage(websocket.BinaryMessage, make([]byte, limit*4))
			_, _, _ = ws.ReadMessage()
			return
		}
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte("small"))
		_, _, _ = ws.ReadMessage()
	}))
	defer server.Close()

	link := NewHubLink(HubLinkOptions{
		ServerURL:     server.URL,
		AccessToken:   "device-access-token",
		MaxFrameBytes: limit,
		RetryInitial:  time.Millisecond,
		RetryMax:      time.Millisecond,
		Random:        func() float64 { return 0 },
		Logf:          func(string, ...any) {},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = link.Run(ctx) }()

	select {
	case frame := <-link.Receive():
		// 超限帧一旦被投递,说明上限没生效 —— 它比 limit 大得多,一眼可辨。
		require.Equal(t, []byte("small"), frame.Payload,
			"超限帧不得投递;拿到的必须是重连之后那条正常帧")
	case <-time.After(3 * time.Second):
		t.Fatal("重连后的正常帧没有送达 —— 链路没能从超限帧里恢复")
	}
	assert.GreaterOrEqual(t, int(attempts.Load()), 2, "超限必须断连重拨")
}

// Given 装配方没传 MaxFrameBytes,When 建连,Then 仍有一个有界的默认值 ——
// 「忘了配」不能等于「不限」。
//
// 默认值必须是直连那条 WebSocket 的载荷预算(protorpc.MaxFrameBytes)加一个信封头 ——
// 中继这条收的是服务端套过信封的载荷,不是裸载荷。这条用例只守住「有界且是那个数」;
// 两处同源由 daemon 侧的装配用例守(本包不 import protorpc)。
func TestHubLink_GivenNoConfiguredLimit_ThenFallsBackToTheSharedBound(t *testing.T) {
	link := NewHubLink(HubLinkOptions{})
	assert.Equal(t, int64(10<<20)+MaxEnvelopeBytes, link.maxFrameBytes())

	configured := NewHubLink(HubLinkOptions{MaxFrameBytes: 4096})
	assert.Equal(t, int64(4096), configured.maxFrameBytes())
}

/*
服务端优雅下线（1001 Going Away）不是一次故障，退避必须清零。

副本被缩掉 / 滚动更新时，服务端会先写一个 1001 关闭帧再关连接（agentre-server
的 relayws.Drain）。那一刻这台机器**该立刻重连** —— LB 已经把那个 Pod 摘出去了，
重拨会落到另一个还活着的副本上。

把它算成一次失败的后果：退避照着 1s → 2s → 4s … 一路涨到封顶 60s，而对面其实
一秒钟都没坏。一次滚动更新（副本逐个走）会让每台 agentred 把退避踩满，于是
「更新完成」到「机器重新在线」之间凭空多出一分钟，用户看到的是一片离线。

1006（网线被拔）不在此列：那是真的网络故障，退避该照常涨。两者能分开，正是
服务端多写那一个关闭帧的全部意义。
*/
func TestHubLink_GivenServerGoingAway_ThenResetsBackoffInsteadOfCompounding(t *testing.T) {
	var closeCode atomic.Int64
	closeCode.Store(websocket.CloseGoingAway)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// 立刻礼貌关闭：这正是排空那一步在线上的样子。
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(int(closeCode.Load()), "server draining"),
			time.Now().Add(time.Second))
		_ = ws.Close()
	}))
	t.Cleanup(server.Close)

	retryDelays := make(chan time.Duration, 4)
	link := NewHubLink(HubLinkOptions{
		ServerURL:         server.URL,
		AccessToken:       "device-access-token",
		HeartbeatInterval: time.Hour, // 不让心跳的 pong 干扰「退避有没有清零」的判定
		RetryInitial:      time.Second,
		RetryMax:          16 * time.Second,
		RetryWait: func(_ context.Context, delay time.Duration) error {
			select {
			case retryDelays <- delay:
			default:
			}
			return nil
		},
		Random: func() float64 { return 1 },
		Logf:   func(string, ...any) {},
	})
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		err := <-runDone
		_ = err
	})

	// 连上、被礼貌关掉、重连、又被礼貌关掉……每一次都该从头开始退避。
	for i := range 3 {
		select {
		case delay := <-retryDelays:
			assert.Equal(t, time.Second, delay,
				"第 %d 次:1001 是服务端要走了,不是故障,退避必须从头开始", i+1)
		case <-time.After(3 * time.Second):
			t.Fatal("relay never retried after the server said it was going away")
		}
	}
}

// 对照组：1006（真的断了）照常把退避叠上去。两者要是不分开，上面那条清零就成了
// 「任何断连都不退避」——一台连不上的服务器会被以最高频率反复重拨。
func TestHubLink_GivenAbnormalClosure_ThenStillCompoundsBackoff(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// 不写关闭帧，直接断：对端读到的是 1006。
		_ = ws.UnderlyingConn().Close()
	}))
	t.Cleanup(server.Close)

	retryDelays := make(chan time.Duration, 4)
	link := NewHubLink(HubLinkOptions{
		ServerURL:         server.URL,
		AccessToken:       "device-access-token",
		HeartbeatInterval: time.Hour,
		RetryInitial:      time.Second,
		RetryMax:          16 * time.Second,
		RetryWait: func(_ context.Context, delay time.Duration) error {
			select {
			case retryDelays <- delay:
			default:
			}
			return nil
		},
		Random: func() float64 { return 1 },
		Logf:   func(string, ...any) {},
	})
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		err := <-runDone
		_ = err
	})

	require.Equal(t, time.Second, <-retryDelays)
	assert.Equal(t, 2*time.Second, <-retryDelays, "真的断连必须照常叠加退避")
}

type deadlineWriterStub struct {
	deadlines []time.Time
	writes    int
	err       error
}

func (s *deadlineWriterStub) SetWriteDeadline(t time.Time) error {
	s.deadlines = append(s.deadlines, t)
	return nil
}

func (s *deadlineWriterStub) WriteMessage(int, []byte) error {
	s.writes++
	return s.err
}

// 中继链路上跑着这台机器全部会话的虚拟通道。对端(中继服务)不再读时,没有期限的
// WriteMessage 会永久阻塞,而它持着 writeMu —— 连心跳 ping 都发不出去,这条链路上
// 所有会话一起卡死且谁也发现不了。Given 一帧待发的中继帧,When 写出去,Then 这次写
// 必须带期限。
func TestHubLink_GivenAnOutboundRelayFrame_WhenWritten_ThenTheWriteIsBounded(t *testing.T) {
	link := NewHubLink(HubLinkOptions{HeartbeatInterval: 15 * time.Second})
	stub := &deadlineWriterStub{}

	require.NoError(t, link.writeMessage(stub, websocket.BinaryMessage, []byte{1}))

	require.Len(t, stub.deadlines, 1)
	require.WithinDuration(t, time.Now().Add(30*time.Second), stub.deadlines[0], 2*time.Second)
	require.Equal(t, 1, stub.writes)
}
