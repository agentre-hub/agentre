package portforward_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	daemonpf "github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo/mock_port_forward_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 本文件钉的是**应用入口**:一次性票据换会话,没有会话一律 403。设备侧、上游都是真的,
// 上游记下它收到的每一个请求 —— 「被拒」的判据是上游一个请求都没见到。

const appAccessKey = "current-access-key"

type appWorld struct {
	listeners *portforward.Listeners
	seen      chan *http.Request
	hits      atomic.Int64
	stopped   atomic.Bool // 应用被停掉,映射停用
	backoff   atomic.Bool // 应用崩溃后等待重启
	instance  atomic.Int64
	headers   http.Header // 应用自己加在应答上的头
}

// newAppWorld 起一台设备:映射 1、2 是应用,映射 3 是指着同一个端口的手动映射。
func newAppWorld(t *testing.T) *appWorld {
	t.Helper()
	w := &appWorld{seen: make(chan *http.Request, 256), headers: http.Header{}}
	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hits.Add(1)
		w.seen <- r.Clone(context.Background())
		for name, values := range w.headers {
			rw.Header()[name] = values
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, _, err := http.NewResponseController(rw).Hijack()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, switching+"hello")
			_, _ = io.Copy(io.Discard, conn)
			_ = conn.Close()
			return
		}
		_, _ = io.WriteString(rw, "app:"+r.URL.RequestURI())
	}))
	t.Cleanup(upstream.Close)
	port := targetPort(t, upstream)

	devices, far := newDevices(t, 7)
	repo := mock_port_forward_repo.NewMockPortForwardRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*port_forward_entity.PortForward, error) {
			row := &port_forward_entity.PortForward{ID: id, Port: port, Enabled: !w.stopped.Load()}
			if id == 3 {
				row.Target = "http://" + upstream.Listener.Addr().String()
			} else {
				row.Name, row.Target = daemonpf.AppPortForwardName("app"), daemonpf.AppTarget("app")
			}
			return row, nil
		}).AnyTimes()
	key := apphost.NewAccessKey(appAccessKey)
	gate := daemonpf.NewHandlers(daemonpf.Options{Repo: repo, Dial: daemonpf.DialTarget,
		Apps: func(string) (apphost.RunningApp, bool) {
			return apphost.RunningApp{Port: port, Key: key}, !w.backoff.Load()
		}})
	daemonpf.BindConn(far[7], gate, func(context.Context) error { return nil })

	w.listeners = portforward.NewListeners(devices)
	portforward.SetLookup(w.listeners, false, answers(nil, "127.0.0.1", "::1"))
	t.Cleanup(w.listeners.CloseAll)
	return w
}

func (w *appWorld) open(t *testing.T, mapping, path string) *url.URL {
	t.Helper()
	return w.openAs(t, mapping, path, false)
}

func (w *appWorld) openAs(t *testing.T, mapping, path string, embedded bool) *url.URL {
	t.Helper()
	at := w.instance.Load()
	raw, err := w.listeners.OpenApp(context.Background(), portforward.AppTarget{
		Target: target(7, mapping), Key: t.Name() + mapping, Path: path, Embedded: embedded,
		SameProcess: func() bool { return w.instance.Load() == at },
	})
	require.NoError(t, err)
	opened, err := url.Parse(raw)
	require.NoError(t, err)
	return opened
}

// reply 是一次应答里用得着的部分,正文已经读完。
type reply struct {
	StatusCode int
	Header     http.Header
}

func (r reply) Cookies() []*http.Cookie { return (&http.Response{Header: r.Header}).Cookies() }

// send 像浏览器那样发一个请求:连环回地址,Host 与地址栏一致;headers 里的 Host 覆盖它。
func send(t *testing.T, method string, u *url.URL, path string, headers http.Header, body string) (reply, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", u.Port()), 5*time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
	request, err := http.NewRequestWithContext(context.Background(), method, "http://"+u.Host+path, strings.NewReader(body))
	require.NoError(t, err)
	for name, values := range headers {
		request.Header[name] = values
	}
	if host := headers.Get("Host"); host != "" {
		request.Host = host
		request.Header.Del("Host")
	}
	require.NoError(t, request.Write(conn))
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	got := reply{StatusCode: response.StatusCode, Header: response.Header}
	if response.StatusCode == http.StatusSwitchingProtocols {
		return got, ""
	}
	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return got, string(raw)
}

func (w *appWorld) enter(t *testing.T, opened *url.URL) http.Header {
	t.Helper()
	response, body := send(t, http.MethodGet, opened, opened.RequestURI(), http.Header{"Sec-Fetch-Site": {"cross-site"}}, "")
	require.Equal(t, http.StatusOK, response.StatusCode, body)
	return sessionHeaders(t, response)
}

// sessionHeaders 把一次应答种下的 Cookie 变成同源请求该带的头。
func sessionHeaders(t *testing.T, response reply) http.Header {
	t.Helper()
	require.NotEmpty(t, response.Cookies())
	pairs := make([]string, 0, len(response.Cookies()))
	for _, cookie := range response.Cookies() {
		pairs = append(pairs, cookie.Name+"="+cookie.Value)
	}
	return http.Header{"Cookie": {strings.Join(pairs, "; ")}, "Sec-Fetch-Site": {"same-origin"}}
}

func with(headers http.Header, pairs ...string) http.Header {
	out := headers.Clone()
	if out == nil {
		out = http.Header{}
	}
	for pair := range slices.Chunk(pairs, 2) {
		if name, value := pair[0], pair[len(pair)-1]; value == "" {
			out.Del(name)
		} else {
			out.Set(name, value)
		}
	}
	return out
}

func (w *appWorld) requireRefused(t *testing.T, method string, u *url.URL, path string, headers http.Header) {
	t.Helper()
	before := w.hits.Load()
	response, body := send(t, method, u, path, headers, "")
	assert.Equal(t, http.StatusForbidden, response.StatusCode, "%s %s %v", method, path, headers)
	assert.Empty(t, response.Cookies())
	assert.NotContains(t, body, "app:")
	assert.Equal(t, before, w.hits.Load(), "被拒的请求到了应用: %s %s %v", method, path, headers)
}

// Given 桌面端打开一个应用,When 浏览器用交回的地址进去,Then 它先拿票据换到会话,再离开带票据的
// 地址;此后页面、接口、WebSocket 都到得了应用,应用收到的是真凭据,看不到会话。
func TestOpenApp_GivenATicket_WhenTheBrowserEnters_ThenItGetsASessionAndLeavesTheTicketURL(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/ui/?tab=1")

	assert.Equal(t, "http", opened.Scheme)
	assert.True(t, strings.HasSuffix(opened.Hostname(), ".localhost"), opened.Hostname())
	response, body := send(t, http.MethodGet, opened, opened.RequestURI(), http.Header{"Sec-Fetch-Site": {"cross-site"}}, "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, body, `location.replace("http://`+opened.Host+`/ui/?tab=1")`)
	assert.Equal(t, "no-referrer", response.Header.Get("Referrer-Policy"))
	assert.Equal(t, "no-store", response.Header.Get("Cache-Control"))
	ticket := opened.Query().Get("ticket")
	require.GreaterOrEqual(t, len(ticket), 43)
	assert.NotContains(t, body, ticket)
	assert.Zero(t, w.hits.Load(), "带票据的请求不该到应用")

	session := sessionHeaders(t, response)
	page, body := send(t, http.MethodGet, opened, "/ui/?tab=1", with(session, "Cookie", "theme=dark; "+session.Get("Cookie")+"; lang=zh"), "")
	require.Equal(t, http.StatusOK, page.StatusCode)
	assert.Equal(t, "app:/ui/?tab=1", body)
	got := <-w.seen
	assert.Equal(t, appAccessKey, got.Header.Get("X-Agentre-App-Access"))
	assert.Equal(t, "theme=dark; lang=zh", got.Header.Get("Cookie"), "应用只该看到自己的 Cookie")

	posted, _ := send(t, http.MethodPost, opened, "/api", with(session, "Origin", "http://"+opened.Host), "x")
	assert.Equal(t, http.StatusOK, posted.StatusCode)
	assert.Empty(t, (<-w.seen).Header.Get("Cookie"))
	upgraded, _ := send(t, http.MethodGet, opened, "/ws", with(session, "Sec-Fetch-Site", "", "Origin", "http://"+opened.Host,
		"Connection", "Upgrade", "Upgrade", "websocket"), "")
	assert.Equal(t, http.StatusSwitchingProtocols, upgraded.StatusCode)
}

// 会话 Cookie 的属性。两个名字装同一个会话:Chromium 的跨站内嵌框只收 SameSite=None + Secure,
// WebKit 不收 http 上的 Secure。
func TestOpenApp_SessionCookieAttributes(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/")
	response, _ := send(t, http.MethodGet, opened, opened.RequestURI(), nil, "")
	raw := response.Header.Values("Set-Cookie")
	require.Len(t, raw, 2)
	for _, line := range raw {
		assert.Contains(t, line, "HttpOnly")
		assert.Contains(t, line, "Path=/")
		assert.NotContains(t, line, "Domain=")
	}
	assert.Contains(t, raw[0], "SameSite=None")
	assert.Contains(t, raw[0], "Secure")
	assert.Contains(t, raw[0], "Partitioned")
	assert.NotContains(t, raw[1], "SameSite")
	assert.NotContains(t, raw[1], "Secure")

	for _, cookie := range response.Cookies() {
		page, _ := send(t, http.MethodGet, opened, "/", http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}, "Sec-Fetch-Site": {"same-origin"}}, "")
		assert.Equal(t, http.StatusOK, page.StatusCode, "任一个 Cookie 都够用: "+cookie.Name)
	}
}

func TestOpenApp_GivenNoSession_ThenEveryRequestIs403(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	entered, _ := send(t, http.MethodGet, w.open(t, "1", "/"), w.open(t, "1", "/").RequestURI(), nil, "")
	names := make([]string, 0, len(entered.Cookies()))
	for _, cookie := range entered.Cookies() {
		names = append(names, cookie.Name)
	}
	opened := w.open(t, "1", "/")
	for name, headers := range map[string]http.Header{
		"no cookie":     {"Sec-Fetch-Site": {"same-origin"}},
		"made-up value": {"Sec-Fetch-Site": {"same-origin"}, "Cookie": {strings.Join(names, "=x; ") + "=x"}},
		"empty value":   {"Sec-Fetch-Site": {"same-origin"}, "Cookie": {strings.Join(names, "=; ") + "="}},
		"typed address": {"Sec-Fetch-Site": {"none"}},
		"local program": {},
	} {
		t.Run(name, func(t *testing.T) {
			w.requireRefused(t, http.MethodGet, opened, "/", with(headers, "Sec-Fetch-Dest", "document"))
			w.requireRefused(t, http.MethodGet, opened, "/assets/app.js", headers)
			w.requireRefused(t, http.MethodPost, opened, "/api", headers)
			w.requireRefused(t, http.MethodOptions, opened, "/api", headers)
			w.requireRefused(t, http.MethodGet, opened, "/ws", with(headers, "Origin", "http://"+opened.Host,
				"Connection", "Upgrade", "Upgrade", "websocket"))
		})
	}
}

func TestOpenApp_TicketsAreSingleUseShortLivedAndBoundToOneApp(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	now := time.Now()
	var mu sync.Mutex
	portforward.SetClock(w.listeners, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	advance := func(d time.Duration) {
		require.Eventually(t, func() bool { return portforward.Settled(w.listeners) }, 3*time.Second, time.Millisecond)
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	used := w.open(t, "1", "/")
	// 不是导航的请求(链接预览的 HEAD)不消耗票据。
	w.requireRefused(t, http.MethodHead, used, used.RequestURI(), nil)
	w.enter(t, used)
	w.requireRefused(t, http.MethodGet, used, used.RequestURI(), nil)

	fresh := w.open(t, "1", "/")
	advance(29 * time.Second)
	w.enter(t, fresh)
	stale := w.open(t, "1", "/")
	advance(30 * time.Second)
	w.requireRefused(t, http.MethodGet, stale, stale.RequestURI(), nil)

	other := w.open(t, "2", "/")
	mine := w.open(t, "1", "/")
	assert.NotEqual(t, other.Hostname(), mine.Hostname(), "Cookie 不分端口,应用之间只能靠主机名隔开")
	w.requireRefused(t, http.MethodGet, other, mine.RequestURI(), nil)
	session := w.enter(t, mine)
	w.requireRefused(t, http.MethodGet, other, "/", session)
	w.requireRefused(t, http.MethodGet, mine, "/__agentre/open", session)
}

func TestOpenApp_GivenOneTicketUsedConcurrently_ThenExactlyOneWins(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/")
	var wins, refused atomic.Int64
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			response, err := rawGet(opened)
			if err != nil {
				return
			}
			switch response {
			case http.StatusOK:
				wins.Add(1)
			case http.StatusForbidden:
				refused.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, wins.Load())
	assert.EqualValues(t, 15, refused.Load())
}

func rawGet(u *url.URL) (int, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", u.Port()), 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET "+u.RequestURI()+" HTTP/1.1\r\nHost: "+u.Host+"\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return 0, err
	}
	_ = response.Body.Close()
	return response.StatusCode, nil
}

// Given 用户的浏览器已经有会话,When 请求来自别的网站或主机名对不上(DNS 重绑定),Then 一律 403,
// GET 也不例外 —— 应用的 GET 也可能有副作用。
func TestOpenApp_GivenALiveSession_WhenAnotherSiteUsesIt_ThenItIsRefused(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/")
	session := w.enter(t, opened)
	own := "http://" + opened.Host

	for name, headers := range map[string]http.Header{
		"cross-site":                with(session, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.test"),
		"cross-site without origin": with(session, "Sec-Fetch-Site", "cross-site"),
		"same host, another port":   with(session, "Sec-Fetch-Site", "same-site", "Origin", "http://"+opened.Hostname()+":1"),
		"unknown fetch site":        with(session, "Sec-Fetch-Site", "whatever"),
		"old browser, foreign":      with(session, "Sec-Fetch-Site", "", "Origin", "https://evil.test"),
		"old browser, opaque":       with(session, "Sec-Fetch-Site", "", "Origin", "null"),
		"old browser, referer":      with(session, "Sec-Fetch-Site", "", "Referer", "https://evil.test/"),
		"origin contradicts":        with(session, "Origin", "https://evil.test"),
		"rebound host":              with(session, "Host", "evil.test:"+opened.Port()),
		"loopback address":          with(session, "Host", "127.0.0.1:"+opened.Port()),
		"bare localhost":            with(session, "Host", "localhost:"+opened.Port()),
		"right name, wrong port":    with(session, "Host", opened.Hostname()+":1"),
	} {
		t.Run(name, func(t *testing.T) {
			w.requireRefused(t, http.MethodGet, opened, "/", headers)
			w.requireRefused(t, http.MethodPost, opened, "/api", headers)
			w.requireRefused(t, http.MethodGet, opened, "/ws", with(headers, "Connection", "Upgrade", "Upgrade", "websocket"))
		})
	}
	// 判不出来源的写请求与升级也拒,读请求放行(不带来源头的旧浏览器)。
	unknown := with(session, "Sec-Fetch-Site", "")
	w.requireRefused(t, http.MethodPost, opened, "/api", unknown)
	w.requireRefused(t, http.MethodGet, opened, "/ws", with(unknown, "Connection", "Upgrade", "Upgrade", "websocket"))
	w.requireRefused(t, http.MethodPost, opened, "/api", with(session, "Sec-Fetch-Site", "none"))
	for _, headers := range []http.Header{unknown, with(session, "Sec-Fetch-Site", "none"), with(unknown, "Origin", own), with(session, "Origin", "null")} {
		response, _ := send(t, http.MethodGet, opened, "/", headers, "")
		assert.Equal(t, http.StatusOK, response.StatusCode, "%v", headers)
	}

	stale := w.open(t, "1", "/")
	w.requireRefused(t, http.MethodGet, stale, stale.RequestURI(), http.Header{"Host": {"evil.test:" + stale.Port()}})
}

// 会话随入口一起结束:停掉应用、关掉转发、设备离线、退出桌面端走的都是关掉入口。重新打开后旧会话无效,
// 地址不变(应用存在浏览器里的数据还在)。闲置 12 小时也结束。
func TestOpenApp_SessionsEndWithTheEntryOrAfterBeingIdle(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	now := time.Now()
	var mu sync.Mutex
	portforward.SetClock(w.listeners, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	advance := func(d time.Duration) {
		require.Eventually(t, func() bool { return portforward.Settled(w.listeners) }, 3*time.Second, time.Millisecond)
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	ok := func(u *url.URL, session http.Header) bool {
		response, _ := send(t, http.MethodGet, u, "/", session, "")
		return response.StatusCode == http.StatusOK
	}

	first := w.open(t, "1", "/")
	session := w.enter(t, first)
	advance(11 * time.Hour)
	assert.True(t, ok(first, session))
	advance(11 * time.Hour)
	assert.True(t, ok(first, session), "用着的会话不过期")
	advance(12 * time.Hour)
	assert.False(t, ok(first, session))

	session = w.enter(t, w.open(t, "1", "/"))
	w.listeners.CloseMapping(7, "1")
	requireGone(t, "http://127.0.0.1:"+first.Port())
	again := w.open(t, "1", "/")
	assert.Equal(t, first.Host, again.Host)
	assert.False(t, ok(again, session))
	assert.True(t, ok(again, w.enter(t, again)))
}

// localhost 先解析到 ::1:同一个端口的 IPv6 环回留给别的程序,票据就会交到它手上。
func TestOpenApp_HoldsBothLoopbackAddresses(t *testing.T) {
	// 不并行:优先端口由应用算出,同包并行的测试会在放开的那一刻抢走它。
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("这台机器没有 IPv6 环回")
	}
	_ = probe.Close()
	w := newAppWorld(t)
	first := w.open(t, "1", "/")
	taken, err := net.Listen("tcp6", net.JoinHostPort("::1", first.Port()))
	if err == nil {
		_ = taken.Close()
	}
	require.Error(t, err, "::1 上的同一个端口没有占住")

	w.listeners.CloseMapping(7, "1")
	requireGone(t, "http://127.0.0.1:"+first.Port())
	squatter, err := net.Listen("tcp6", net.JoinHostPort("::1", first.Port()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = squatter.Close() })
	assert.NotEqual(t, first.Port(), w.open(t, "1", "/").Port())
}

// Given 同一个端口还有一条手动映射,Then 它照旧:不要票据、不种 Cookie、不带凭据;而应用映射不能当
// 手动映射打开 —— 那样就绕过了会话。
func TestOpenApp_LeavesManualForwardsAlone(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	app := w.open(t, "1", "/")
	w.enter(t, w.openAs(t, "1", "/", false))
	address, err := w.listeners.Open(context.Background(), target(7, "3"))
	require.NoError(t, err)
	manual, err := url.Parse(address)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", manual.Hostname())
	response, body := send(t, http.MethodGet, manual, "/__agentre/open?ticket=x", http.Header{
		"Cookie": {"agentre_app_x=mine"}, "Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://elsewhere.test"}}, "")
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "app:/__agentre/open?ticket=x", body)
	assert.Empty(t, response.Cookies())
	got := <-w.seen
	assert.Empty(t, got.Header.Get("X-Agentre-App-Access"))
	assert.Equal(t, "agentre_app_x=mine", got.Header.Get("Cookie"))

	_, err = w.listeners.Open(context.Background(), target(7, "1"))
	require.ErrorIs(t, err, portforward.ErrAppMapping)
	w.requireRefused(t, http.MethodGet, app, "/", nil)
}

// 403 页面告诉内嵌它的界面去重新取地址,内容里没有任何秘密;接口请求得到纯文本。
func TestOpenApp_RefusalPageTellsTheEmbedderToReopen(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/")
	page, body := send(t, http.MethodGet, opened, "/", http.Header{"Sec-Fetch-Dest": {"iframe"}, "Accept-Language": {"en-US,en"}}, "")
	assert.Equal(t, http.StatusForbidden, page.StatusCode)
	assert.Contains(t, page.Header.Get("Content-Type"), "text/html")
	assert.Contains(t, body, portforward.SessionRequiredMessage)
	assert.Contains(t, body, "Open this app from Agentre")
	assert.Equal(t, "no-store", page.Header.Get("Cache-Control"))
	assert.NotContains(t, body, opened.Query().Get("ticket"))
	_, body = send(t, http.MethodGet, opened, "/", http.Header{"Sec-Fetch-Dest": {"document"}, "Accept-Language": {"zh-CN,zh;q=0.9"}}, "")
	assert.Contains(t, body, "请从 Agentre 打开这个应用")
	api, body := send(t, http.MethodGet, opened, "/api", nil, "")
	assert.Contains(t, api.Header.Get("Content-Type"), "text/plain")
	assert.NotContains(t, body, "<")
}

// 入口路径来自应用清单,写成什么样都只能去应用自己的入口。
func TestOpenApp_EntryPathCannotLeaveTheApp(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	for _, path := range []string{"//evil.test/x", `/\evil.test`, "https://evil.test/", "/a\"</script><script>alert(1)</script>"} {
		opened := w.open(t, "1", path)
		response, body := send(t, http.MethodGet, opened, opened.RequestURI(), nil, "")
		require.Equal(t, http.StatusOK, response.StatusCode)
		assert.Contains(t, body, `location.replace("http://`+opened.Host+`/`, path)
		assert.NotContains(t, body, "</script><script>")
	}
}

// Given 远端应用在别处被停掉又启动,When 浏览器在停着的时候访问过,Then 旧会话不再有效。
func TestOpenApp_GivenTheDeviceSaysTheAppStopped_ThenSessionsEnd(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.open(t, "1", "/")
	session := w.enter(t, opened)
	w.stopped.Store(true)
	w.requireRefused(t, http.MethodGet, opened, "/", session)
	w.stopped.Store(false)
	w.requireRefused(t, http.MethodGet, opened, "/", session)
	response, _ := send(t, http.MethodGet, opened, "/", w.enter(t, w.open(t, "1", "/")), "")
	assert.Equal(t, http.StatusOK, response.StatusCode)
}

// 本机应用走进程内的连接:大响应、大上传都一个字节不少,放手之后两端都收掉。
func TestNewLocalConn_CarriesAForward(t *testing.T) {
	t.Parallel()
	want := randomBytes(9 << 20)
	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(rw, r.Body)
	}))
	t.Cleanup(upstream.Close)
	repo := mock_port_forward_repo.NewMockPortForwardRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any(), int64(1)).Return(&port_forward_entity.PortForward{
		ID: 1, Target: "http://" + upstream.Listener.Addr().String(), Enabled: true}, nil).AnyTimes()
	gate := daemonpf.NewHandlers(daemonpf.Options{Repo: repo, Dial: daemonpf.DialTarget})
	var device *protorpc.Conn
	devices := localDevices(func() portforward.DeviceConn {
		return portforward.NewLocalConn(func(conn *protorpc.Conn) {
			device = conn
			daemonpf.BindConn(conn, gate, func(context.Context) error { return nil })
		})
	})
	listeners := portforward.NewListeners(devices)
	t.Cleanup(listeners.CloseAll)
	address, err := listeners.Open(context.Background(), target(1, "1"))
	require.NoError(t, err)
	response, err := http.Post(address+"/", "application/octet-stream", bytes.NewReader(want)) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	got, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	_ = response.Body.Close()
	assert.True(t, bytes.Equal(want, got))
	listeners.CloseMapping(1, "1")
	select {
	case <-device.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("放手之后设备那一端还开着")
	}
}

type localDevices func() portforward.DeviceConn

func (d localDevices) Borrow(context.Context, int64) (portforward.DeviceConn, error) { return d(), nil }

// ---------- 内嵌框 ----------

// enterEmbed 像内嵌框那样打开一个地址,换到会话;会话就在这个地址自己的源上。
func (w *appWorld) enterEmbed(t *testing.T, opened *url.URL) *url.URL {
	t.Helper()
	response, body := send(t, http.MethodGet, opened, opened.RequestURI(), fromEmbedder(), "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Contains(t, body, `location.replace("http://`+opened.Host+`/`)
	assert.NotContains(t, body, opened.Query().Get("ticket"))
	assert.Empty(t, response.Cookies(), "内嵌框里不靠 Cookie")
	assert.Equal(t, "origin", response.Header.Get("Referrer-Policy"), "票据不进 Referer")
	assert.Equal(t, "no-store", response.Header.Get("Cache-Control"))
	return &url.URL{Scheme: opened.Scheme, Host: opened.Host, Path: "/"}
}

func fromEmbedder() http.Header {
	return http.Header{"Sec-Fetch-Site": {"cross-site"}, "Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Dest": {"iframe"}}
}

func fromPage() http.Header { return http.Header{"Sec-Fetch-Site": {"same-origin"}} }

func (w *appWorld) loads(t *testing.T, u *url.URL, headers http.Header) bool {
	t.Helper()
	response, _ := send(t, http.MethodGet, u, "/", headers, "")
	return response.StatusCode == http.StatusOK
}

// Given 应用要放进内嵌框,When 用交回的地址进去,Then 从头到尾在同一个源上(iframe 的 allow 只对 src 那个源
// 有效),这个随机主机名就是会话;页面、接口、WebSocket 都到得了应用,而设备与应用都看不到它。
func TestOpenApp_Embedded_GivenATicket_ThenTheHostnameIsTheSession(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	w.headers.Set("Referrer-Policy", "unsafe-url")
	opened := w.openAs(t, "1", "/ui/?tab=1", true)
	label := strings.TrimSuffix(opened.Hostname(), ".localhost")
	require.Regexp(t, "^[0-9a-f]{32,}$", label, "至少 128 位")
	page, body := send(t, http.MethodGet, opened, opened.RequestURI(), fromEmbedder(), "")
	require.Equal(t, http.StatusOK, page.StatusCode)
	assert.Contains(t, body, `location.replace("http://`+opened.Host+`/ui/?tab=1")`)
	assert.NotContains(t, body, "postMessage")
	assert.Zero(t, w.hits.Load())
	session := &url.URL{Scheme: "http", Host: opened.Host}

	own := "http://" + session.Host
	got := func() *http.Request {
		request := <-w.seen
		raw, err := httputil.DumpRequest(request, false)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), label)
		assert.Equal(t, appAccessKey, request.Header.Get("X-Agentre-App-Access"))
		return request
	}
	response, body := send(t, http.MethodGet, session, "/ui/?tab=1", with(fromPage(), "Referer", own+"/x?y"), "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "app:/ui/?tab=1", body)
	assert.Equal(t, []string{"same-origin"}, response.Header.Values("Referrer-Policy"), "应用设的更松的值不算")
	assert.True(t, strings.HasSuffix(got().Referer(), "/x?y"))
	posted, _ := send(t, http.MethodPost, session, "/api", with(fromPage(), "Origin", own), "x")
	assert.Equal(t, http.StatusOK, posted.StatusCode)
	request := got()
	assert.Equal(t, "http://"+request.Host, request.Header.Get("Origin"), "应用自己的防跨站检查仍然通得过")
	upgraded, _ := send(t, http.MethodGet, session, "/ws", http.Header{"Origin": {own}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}}, "")
	assert.Equal(t, http.StatusSwitchingProtocols, upgraded.StatusCode)
	got()
}

func TestOpenApp_Embedded_EveryOpenIsANewSessionAndTicketsAreSingleUse(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	opened := w.openAs(t, "1", "/", true)
	first := w.enterEmbed(t, opened)
	w.requireRefused(t, http.MethodGet, opened, opened.RequestURI(), fromEmbedder())
	second := w.enterEmbed(t, w.openAs(t, "1", "/", true))
	assert.NotEqual(t, first.Host, second.Host)
	assert.True(t, w.loads(t, first, fromPage()))
	assert.True(t, w.loads(t, second, fromPage()))

	// 编造的主机名、推算得出的主机名、别的应用的端口都不行。
	other := w.openAs(t, "2", "/", true)
	w.requireRefused(t, http.MethodGet, other, "/", with(fromPage(), "Host", first.Hostname()+":"+other.Port()))
	w.requireRefused(t, http.MethodGet, first, "/", with(fromPage(), "Host", strings.Repeat("0", 40)+".localhost:"+first.Port()))
	w.requireRefused(t, http.MethodGet, w.open(t, "1", "/"), "/", fromPage())
}

// 地址里的主机名在票据兑换之前什么都不是:没兑换、过期、换错主机名都进不去,知道它也绕不过票据。
func TestOpenApp_Embedded_TheHostnameMeansNothingUntilTheTicketIsRedeemed(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	now := time.Now()
	var mu sync.Mutex
	portforward.SetClock(w.listeners, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	refusedEverywhere := func(u *url.URL) {
		t.Helper()
		own := "http://" + u.Host
		w.requireRefused(t, http.MethodGet, u, "/", with(fromPage(), "Referer", own+"/"))
		w.requireRefused(t, http.MethodGet, u, "/assets/app.js", fromPage())
		w.requireRefused(t, http.MethodPost, u, "/api", with(fromPage(), "Origin", own))
		w.requireRefused(t, http.MethodGet, u, "/ws", http.Header{"Origin": {own}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}})
		w.requireRefused(t, http.MethodGet, u, u.Path, fromEmbedder())
		w.requireRefused(t, http.MethodGet, u, u.Path+"?ticket=guess", fromEmbedder())
	}

	pending, another := w.openAs(t, "1", "/", true), w.openAs(t, "1", "/", true)
	assert.NotEqual(t, pending.Host, another.Host)
	refusedEverywhere(pending)
	// 票据只在自己的主机名上有用;拿到别处试过不算用掉。
	w.requireRefused(t, http.MethodGet, pending, another.RequestURI(), fromEmbedder())
	stable := w.open(t, "1", "/")
	w.requireRefused(t, http.MethodGet, stable, another.RequestURI(), fromEmbedder())
	w.requireRefused(t, http.MethodGet, pending, stable.RequestURI(), fromEmbedder())
	browser := w.enter(t, stable)
	w.requireRefused(t, http.MethodGet, pending, "/", browser)
	assert.True(t, w.loads(t, w.enterEmbed(t, another), fromPage()))
	refusedEverywhere(pending)

	advance(30 * time.Second)
	w.requireRefused(t, http.MethodGet, pending, pending.RequestURI(), fromEmbedder())
	refusedEverywhere(pending)

	// 没人来换的地址随票据过期清掉,不积累。
	for range 20 {
		w.openAs(t, "1", "/", true)
	}
	assert.Equal(t, 20, portforward.PendingTickets(w.listeners))
	advance(30 * time.Second)
	w.openAs(t, "1", "/", true)
	assert.Equal(t, 1, portforward.PendingTickets(w.listeners))
}

// 会话主机名等于秘密,所以比 Cookie 那一种多几条:顶层页面打不开,来源要有凭据。
func TestOpenApp_Embedded_GivenALeakedHostname_ThenOtherPagesCannotUseIt(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	session := w.enterEmbed(t, w.openAs(t, "1", "/", true))
	own := "http://" + session.Host
	for name, headers := range map[string]http.Header{
		"copied into a browser":     {"Sec-Fetch-Site": {"none"}, "Sec-Fetch-Dest": {"document"}},
		"top level, own link":       {"Sec-Fetch-Site": {"same-origin"}, "Sec-Fetch-Dest": {"document"}},
		"typed without a dest":      {"Sec-Fetch-Site": {"none"}},
		"embedded by another site":  fromEmbedder(),
		"cross-site":                {"Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://evil.test"}},
		"same host, another port":   {"Sec-Fetch-Site": {"same-site"}, "Origin": {"http://" + session.Hostname() + ":1"}},
		"old browser, foreign":      {"Origin": {"https://evil.test"}},
		"old browser, foreign page": {"Referer": {"https://evil.test/"}},
		"nothing says who asks":     {},
	} {
		t.Run(name, func(t *testing.T) {
			w.requireRefused(t, http.MethodGet, session, "/", headers)
			w.requireRefused(t, http.MethodPost, session, "/api", headers)
			w.requireRefused(t, http.MethodGet, session, "/ws", with(headers, "Connection", "Upgrade", "Upgrade", "websocket"))
		})
	}
	// 没有 Sec-Fetch 的旧 WebKit:同源请求带着自己的 Origin 或 Referer。
	assert.True(t, w.loads(t, session, http.Header{"Referer": {own + "/"}}))
	assert.True(t, w.loads(t, session, http.Header{"Origin": {own}}))

	// 内嵌框的地址贴到浏览器里也换不到会话,而且票据就此作废。
	pasted := w.openAs(t, "1", "/", true)
	w.requireRefused(t, http.MethodGet, pasted, pasted.RequestURI(), http.Header{"Sec-Fetch-Site": {"none"}, "Sec-Fetch-Dest": {"document"}})
	w.requireRefused(t, http.MethodGet, pasted, pasted.RequestURI(), fromEmbedder())
}

// 内嵌会话随应用停止、崩溃后换进程、入口关闭而结束;闲置 2 小时也结束,开着的长连接不算闲置。
func TestOpenApp_Embedded_SessionsEndWithTheProcess(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	now := time.Now()
	var mu sync.Mutex
	portforward.SetClock(w.listeners, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	advance := func(d time.Duration) {
		require.Eventually(t, func() bool { return portforward.Settled(w.listeners) }, 3*time.Second, time.Millisecond)
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	fresh := func() *url.URL { return w.enterEmbed(t, w.openAs(t, "1", "/", true)) }

	session, pending := fresh(), w.openAs(t, "1", "/", true)
	tab := w.open(t, "1", "/")
	browser := w.enter(t, tab)
	w.instance.Add(1)
	w.requireRefused(t, http.MethodGet, session, "/", fromPage())
	w.requireRefused(t, http.MethodGet, pending, pending.RequestURI(), fromEmbedder())
	assert.True(t, w.loads(t, tab, browser), "浏览器标签页里的会话不因为崩溃重启而失效")

	for name, down := range map[string]*atomic.Bool{"stopped": &w.stopped, "backing off": &w.backoff} {
		session = fresh()
		down.Store(true)
		assert.False(t, w.loads(t, session, fromPage()), name)
		down.Store(false)
		w.requireRefused(t, http.MethodGet, session, "/", fromPage())
	}

	session = fresh()
	advance(119 * time.Minute)
	assert.True(t, w.loads(t, session, fromPage()))
	advance(2 * time.Hour)
	w.requireRefused(t, http.MethodGet, session, "/", fromPage())

	session = fresh()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", session.Port())) //nolint:noctx // 用例自己的环回连接
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: "+session.Host+"\r\nOrigin: http://"+session.Host+
		"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
	mu.Lock()
	now = now.Add(3 * time.Hour)
	mu.Unlock()
	assert.True(t, w.loads(t, session, fromPage()), "开着 WebSocket 的会话不算闲置")

	w.listeners.CloseMapping(7, "1")
	requireGone(t, "http://127.0.0.1:"+session.Port())
	again := w.openAs(t, "1", "/", true)
	w.requireRefused(t, http.MethodGet, again, "/", with(fromPage(), "Host", session.Host))
}

// Given 系统解析不了 *.localhost(旧版 macOS),When 在系统浏览器打开,Then 退回 127.0.0.1 加 Cookie,
// Cookie 名仍按应用区分;放进内嵌框则得到认得出来的错误。
func TestOpenApp_GivenLocalhostNamesDoNotResolve(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	stable := w.open(t, "1", "/")
	w.requireRefused(t, http.MethodGet, stable, "/", http.Header{"Host": {"127.0.0.1:" + stable.Port()}})
	portforward.SetLookup(w.listeners, false, answers(notFound))

	_, err := w.listeners.OpenApp(context.Background(), portforward.AppTarget{Target: target(7, "1"), Key: t.Name() + "1", Path: "/", Embedded: true})
	require.ErrorIs(t, err, portforward.ErrCannotEmbed)

	first, second := w.open(t, "1", "/"), w.open(t, "2", "/")
	assert.Equal(t, "127.0.0.1", first.Hostname())
	one, two := w.enter(t, first), w.enter(t, second)
	assert.True(t, w.loads(t, first, one))
	// 浏览器会把两个应用的 Cookie 都发给两个端口,各认各的。
	both := with(one, "Cookie", two.Get("Cookie")+"; "+one.Get("Cookie"))
	assert.True(t, w.loads(t, first, both))
	assert.True(t, w.loads(t, second, both))
	w.requireRefused(t, http.MethodGet, second, "/", one)
	assert.NotEqual(t, strings.SplitN(one.Get("Cookie"), "=", 2)[0], strings.SplitN(two.Get("Cookie"), "=", 2)[0])
	w.requireRefused(t, http.MethodGet, first, "/", with(one, "Host", stable.Host))
	w.requireRefused(t, http.MethodPost, first, "/api", with(one, "Sec-Fetch-Site", "same-site", "Origin", "http://"+second.Host))
}

// Given 浏览器其实解析不了、停在「找不到服务器」,When 改用 127.0.0.1 再打开一次,Then 没用掉的旧票据立即作废。
func TestOpenApp_LoopbackRetryRevokesUnusedTickets(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	unused, embedded := w.open(t, "1", "/"), w.openAs(t, "1", "/", true)
	raw, err := w.listeners.OpenApp(context.Background(), portforward.AppTarget{
		Target: target(7, "1"), Key: t.Name() + "1", Path: "/", Loopback: true,
	})
	require.NoError(t, err)
	retry, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", retry.Hostname())
	w.requireRefused(t, http.MethodGet, unused, unused.RequestURI(), nil)
	assert.True(t, w.loads(t, retry, w.enter(t, retry)))
	w.enterEmbed(t, embedded)
}

// 解析查询卡住时最多等半秒:系统浏览器退到 127.0.0.1,内嵌框照常打开。答得了的结果记一分钟,答不了的每次重问。
func TestOpenApp_LocalhostLookupIsBoundedAndRechecked(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	now := time.Now()
	var mu sync.Mutex
	portforward.SetClock(w.listeners, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	release := make(chan struct{})
	defer close(release)
	portforward.SetLookup(w.listeners, false, func(context.Context, string) ([]netip.Addr, error) { <-release; return nil, nil })
	started := time.Now()
	assert.Equal(t, "127.0.0.1", w.open(t, "1", "/").Hostname())
	assert.NotEqual(t, "127.0.0.1", w.openAs(t, "1", "/", true).Hostname())
	assert.Less(t, time.Since(started), 5*time.Second)

	var asked atomic.Int64
	var ok atomic.Bool
	portforward.SetLookup(w.listeners, false, func(ctx context.Context, host string) ([]netip.Addr, error) {
		asked.Add(1)
		if !ok.Load() {
			return nil, notFound
		}
		return answers(nil, "127.0.0.1")(ctx, host)
	})
	assert.Equal(t, "127.0.0.1", w.open(t, "1", "/").Hostname())
	ok.Store(true)
	assert.NotEqual(t, "127.0.0.1", w.open(t, "1", "/").Hostname())
	assert.NotEqual(t, "127.0.0.1", w.open(t, "1", "/").Hostname())
	assert.EqualValues(t, 2, asked.Load())
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	w.open(t, "1", "/")
	assert.EqualValues(t, 3, asked.Load())
}

var notFound = &net.DNSError{Err: "no such host", IsNotFound: true}

func answers(err error, addresses ...string) func(context.Context, string) ([]netip.Addr, error) {
	return func(context.Context, string) ([]netip.Addr, error) {
		out := make([]netip.Addr, 0, len(addresses))
		for _, address := range addresses {
			out = append(out, netip.MustParseAddr(address))
		}
		return out, err
	}
}

// Given DNS 把 *.localhost 指到外部机器,Then 一律当作不能用,票据不会送过去;答不了时看打开的那一方
// 自己解析不解析。
func TestOpenApp_OnlyTrustsLoopbackAnswers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		selfResolving bool
		err           error
		addresses     []string
		usable        bool
	}{
		"macOS, loopback":           {addresses: []string{"::1", "127.0.0.1"}, usable: true},
		"macOS, mapped loopback":    {addresses: []string{"::ffff:127.0.0.1"}, usable: true},
		"macOS, outside":            {addresses: []string{"203.0.113.7"}},
		"macOS, one outside":        {addresses: []string{"127.0.0.1", "203.0.113.7"}},
		"macOS, lan":                {addresses: []string{"192.168.1.9"}},
		"macOS, unspecified":        {addresses: []string{"0.0.0.0"}},
		"macOS, empty":              {},
		"macOS, unknown name":       {err: notFound},
		"elsewhere, unknown name":   {selfResolving: true, err: notFound, usable: true},
		"elsewhere, outside":        {selfResolving: true, addresses: []string{"203.0.113.7"}},
		"elsewhere, one outside v6": {selfResolving: true, addresses: []string{"::1", "2001:db8::1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newAppWorld(t)
			portforward.SetLookup(w.listeners, tc.selfResolving, answers(tc.err, tc.addresses...))
			hostname := w.open(t, "1", "/").Hostname()
			_, err := w.listeners.OpenApp(context.Background(), portforward.AppTarget{Target: target(7, "1"), Key: t.Name() + "1", Embedded: true})
			if tc.usable {
				assert.NotEqual(t, "127.0.0.1", hostname)
				assert.NoError(t, err)
			} else {
				assert.Equal(t, "127.0.0.1", hostname)
				assert.ErrorIs(t, err, portforward.ErrCannotEmbed)
			}
		})
	}
}

// 票据换到会话时入口告诉界面一次;没换成的、重复用的都不算。
func TestOpenApp_ReportsRedemptionOnce(t *testing.T) {
	t.Parallel()
	w := newAppWorld(t)
	for _, embedded := range []bool{false, true} {
		var redeemed atomic.Int64
		raw, err := w.listeners.OpenApp(context.Background(), portforward.AppTarget{
			Target: target(7, "1"), Key: t.Name(), Path: "/", Embedded: embedded, OnRedeemed: func() { redeemed.Add(1) },
		})
		require.NoError(t, err)
		opened, err := url.Parse(raw)
		require.NoError(t, err)
		w.requireRefused(t, http.MethodHead, opened, opened.RequestURI(), nil)
		assert.Zero(t, redeemed.Load())
		_, _ = send(t, http.MethodGet, opened, opened.RequestURI(), fromEmbedder(), "")
		w.requireRefused(t, http.MethodGet, opened, opened.RequestURI(), fromEmbedder())
		assert.EqualValues(t, 1, redeemed.Load())
	}
	assert.Zero(t, w.hits.Load(), "应用还没收到任何请求就已经算到了入口")
}

// 首选端口被占就换一个;没有 IPv6 环回的机器只用 IPv4 也能工作。
func TestListenLoopback_PortsAndMissingIPv6(t *testing.T) {
	t.Parallel()
	listeners, port, err := portforward.ListenLoopback(0, false)
	require.NoError(t, err)
	require.Len(t, listeners, 1)
	t.Cleanup(func() { _ = listeners[0].Close() })
	assert.NotZero(t, port)

	others, moved, err := portforward.ListenLoopback(port, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = others[0].Close() })
	assert.NotEqual(t, port, moved)
}

// 会话主机名连设备也不给:发给设备的请求里,主机与来源都换成了固定主机名。
func TestOpenApp_Embedded_TheHostnameIsNotSentToTheDevice(t *testing.T) {
	t.Parallel()
	devices, far := newDevices(t, 7)
	requests := make(chan *agentrewire.PortForwardOpenRequest, 1)
	protorpc.RegisterMethod(far[7].Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			requests <- request
			return nil, daemonpf.ErrNotDeclared
		})
	w := &appWorld{listeners: portforward.NewListeners(devices)}
	portforward.SetLookup(w.listeners, false, answers(nil, "127.0.0.1"))
	t.Cleanup(w.listeners.CloseAll)
	stable := w.open(t, "1", "/").Host
	session := w.enterEmbed(t, w.openAs(t, "1", "/", true))
	own := "http://" + session.Host
	_, _ = send(t, http.MethodPost, session, "/api", with(fromPage(), "Origin", own, "Referer", own+"/x"), "x")

	request := <-requests
	assert.Equal(t, stable, request.GetPublicHost())
	assert.Equal(t, []string{"http://" + stable}, request.GetHeaders()["Origin"].GetValues())
	assert.Equal(t, []string{"http://" + stable + "/x"}, request.GetHeaders()["Referer"].GetValues())
	assert.NotContains(t, request.String(), strings.TrimSuffix(session.Hostname(), ".localhost"))
}
