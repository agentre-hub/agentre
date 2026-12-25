package portforward

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
)

// 本文件是**应用**的本机入口。应用监听的端口没有鉴权,同一台电脑上的任何程序都能访问;所以
// 桌面端只交出一个带一次性票据的地址,浏览器用它换到会话,没有会话的请求一律 403。
//
// 会话有两种,落在同一条监听上:
//
//   - 系统浏览器:HttpOnly Cookie。每个应用用自己的 *.localhost 主机名 —— Cookie 不分端口,共用
//     127.0.0.1 时浏览器会把这个应用的会话发给同一台电脑上任何别的端口。
//   - 内嵌框:随机主机名本身就是会话。WKWebView 把 wails:// 页面里的 127.0.0.1、*.localhost 都算
//     第三方,Cookie 一个也不带。代价是应用自己的脚本读得到这个主机名(location、跨源请求的
//     Origin 头),这一点接受;它不进日志与错误信息,也不交给设备和应用。
//
// 两种会话都不能单独当作「用户同意」:别的网站能让浏览器带着它发请求。所以还要看请求是谁发起
// 的,见 fromTheAppItself。

const (
	ticketLifetime = 30 * time.Second

	// 闲置上限从最后一个请求结束算起,开着的长连接不算闲置。内嵌会话在地址里,留得短一些,
	// 但要盖过面板离开画面后保留的 5 分钟。
	browserIdleLifetime  = 12 * time.Hour
	embeddedIdleLifetime = 2 * time.Hour

	// 这两个路径由入口自己应答,从不转发给应用。
	ticketPath  = "/__agentre/open"
	enterPath   = "/__agentre/enter"
	ticketParam = "ticket"

	// 一次种下的两个 Cookie 装的是同一个会话,带上任一个就行:Chromium 在跨站的内嵌框里只收
	// SameSite=None 加 Secure 的;WebKit 不收 http 地址上的 Secure。名字后面还接着应用的标识。
	sessionCookiePrefix = "agentre_app_"
	compatCookieSuffix  = "_compat"

	// SessionRequiredMessage 是 403 页面发给内嵌它的界面的消息类型:重新取一次地址就能恢复。
	SessionRequiredMessage = "agentre:app-session-required"

	secretBytes = 32
	// hostSecretBytes 是会话主机名的随机量。主机名一段最长 63 个字符。
	hostSecretBytes = 20
)

// ErrCannotEmbed:这台机器解析不了 *.localhost,应用放不进内嵌框,只能在系统浏览器里打开。
var ErrCannotEmbed = errors.New("portforward: *.localhost does not resolve on this machine")

// AppTarget 指名要打开的应用映射。
type AppTarget struct {
	Target
	// Key 在这台桌面端上唯一标识一个应用(设备 + 应用),系统浏览器里的主机名与首选端口由它算出,
	// 所以重启桌面端之后地址不变,应用存在浏览器里的数据还在。它不是秘密。
	Key string
	// Path 是打开后停在哪里,来自应用清单。
	Path string
	// Embedded 表示放进界面里的内嵌框,否则交给系统浏览器。
	Embedded bool
	// Loopback 只对系统浏览器有意义:用 127.0.0.1 打开,并作废之前没用掉的票据。给解析不了
	// *.localhost 的浏览器用。
	Loopback bool
	// SameProcess 报告应用是不是还在打开时的那个进程里,答否时内嵌会话结束。nil 表示不知道。
	SameProcess func() bool
	// OnRedeemed 在票据换到会话时调用一次:浏览器确实到了入口。
	OnRedeemed func()
}

type secretHash [sha256.Size]byte

func hashSecret(value string) secretHash { return sha256.Sum256([]byte(value)) }

func randomBytes(size int) ([]byte, error) {
	raw := make([]byte, size)
	_, err := rand.Read(raw)
	return raw, err
}

func newSecret() (string, error) {
	raw, err := randomBytes(secretBytes)
	return base64.RawURLEncoding.EncodeToString(raw), err
}

type appTicket struct {
	target AppTarget
	// host 是这张票据只能在哪个 host[:port] 上用。
	host    string
	expires time.Time
}

// appSession 是一个会话。host 是它只在哪个 host[:port] 上有效。
type appSession struct {
	host     string
	embedded bool
	// enterAt 是内嵌会话还没走过的入口页要去的路径,走过就清空。
	enterAt     string
	sameProcess func() bool
	active      int
	lastUsed    time.Time
}

func (s *appSession) expired(now time.Time) bool {
	limit := browserIdleLifetime
	if s.embedded {
		limit = embeddedIdleLifetime
	}
	return s.active == 0 && now.Sub(s.lastUsed) >= limit
}

// ended 报告会话不再有效。
func (s *appSession) ended(now time.Time) bool {
	return s.expired(now) || s.embedded && s.sameProcess != nil && !s.sameProcess()
}

// appEntry 挡在转发前面。票据与会话只存散列,只在内存里,随入口一起消失。
type appEntry struct {
	port string
	// host 是推算出来的固定主机名,系统浏览器用它;loopback 是它解析不了时的退路。
	host, loopback string
	cookie         string
	next           http.Handler
	now            func() time.Time

	mu       sync.Mutex
	tickets  map[secretHash]appTicket
	sessions map[secretHash]*appSession
}

func newAppEntry(hostname string, port int, next http.Handler, now func() time.Time) *appEntry {
	text := strconv.Itoa(port)
	label, _, _ := strings.Cut(hostname, ".")
	return &appEntry{
		port: text, host: net.JoinHostPort(hostname, text), loopback: net.JoinHostPort("127.0.0.1", text),
		cookie: sessionCookiePrefix + strings.TrimPrefix(label, appHostPrefix),
		next:   next, now: now,
		tickets: make(map[secretHash]appTicket), sessions: make(map[secretHash]*appSession),
	}
}

// issue 开出一张票据,交回浏览器要打开的地址。
func (e *appEntry) issue(target AppTarget) (string, error) {
	value, err := newSecret()
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(target.Path, "/") {
		target.Path = "/" + target.Path
	}
	host := e.host
	if target.Loopback && !target.Embedded {
		host = e.loopback
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	for hash, ticket := range e.tickets {
		if !now.Before(ticket.expires) || target.Loopback && !ticket.target.Embedded {
			delete(e.tickets, hash)
		}
	}
	for hash, session := range e.sessions {
		if session.ended(now) {
			delete(e.sessions, hash)
		}
	}
	e.tickets[hashSecret(value)] = appTicket{target: target, host: host, expires: now.Add(ticketLifetime)}
	return "http://" + host + ticketPath + "?" + url.Values{ticketParam: {value}}.Encode(), nil
}

func (e *appEntry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	embedded := e.embeddedSession(host)
	switch {
	case embedded != nil:
		e.serveEmbedded(w, r, host, embedded)
	case host != e.host && host != e.loopback:
		// 有人把自己的域名指到了环回地址(DNS 重绑定),或者主机名对应的会话已经结束。
		refuseApp(w, r)
	case r.URL.Path == ticketPath:
		e.redeem(w, r, host)
	default:
		session := e.cookieSession(r, host)
		if session == nil || !fromTheAppItself(r, host, false) {
			refuseApp(w, r)
			return
		}
		e.forward(w, r, session)
	}
}

// redeem 用票据换会话。取出票据与删掉它是同一步,并发使用时只有一个请求拿得到。
func (e *appEntry) redeem(w http.ResponseWriter, r *http.Request, host string) {
	if r.Method != http.MethodGet {
		refuseApp(w, r)
		return
	}
	hash := hashSecret(r.URL.Query().Get(ticketParam))
	e.mu.Lock()
	ticket, ok := e.tickets[hash]
	if ok && ticket.host == host {
		delete(e.tickets, hash)
	}
	now := e.now()
	e.mu.Unlock()
	target := ticket.target
	switch {
	case !ok, ticket.host != host, !now.Before(ticket.expires),
		target.Embedded && topLevel(r),
		target.Embedded && target.SameProcess != nil && !target.SameProcess():
		refuseApp(w, r)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	var err error
	if target.Embedded {
		err = e.beginEmbedded(w, target, now)
	} else {
		err = e.beginBrowser(w, target, host, now)
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if target.OnRedeemed != nil {
		target.OnRedeemed()
	}
}

func (e *appEntry) beginBrowser(w http.ResponseWriter, target AppTarget, host string, now time.Time) error {
	value, err := newSecret()
	if err != nil {
		return err
	}
	nonce, err := newSecret()
	if err != nil {
		return err
	}
	e.addSession(value, &appSession{host: host, lastUsed: now})
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: 内嵌在别的网站里的 Chromium 只收 SameSite=None;来源由 fromTheAppItself 把关
		Name: e.cookie, Value: value, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteNoneMode, Partitioned: true,
	})
	// 退到 127.0.0.1 时,别的本机端口也可能收到这两个 Cookie:只能做到名字按应用区分、会话会过期。
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: WebKit 不收 http 上的 Secure;来源由 fromTheAppItself 把关
		Name: e.cookie + compatCookieSuffix, Value: value, Path: "/", HttpOnly: true,
	})
	writeEntryScript(w, nonce, host, target.Path)
	return nil
}

func (e *appEntry) beginEmbedded(w http.ResponseWriter, target AppTarget, now time.Time) error {
	raw, err := randomBytes(hostSecretBytes)
	if err != nil {
		return err
	}
	host := net.JoinHostPort(hex.EncodeToString(raw)+".localhost", e.port)
	e.addSession(host, &appSession{
		host: host, embedded: true, enterAt: target.Path, sameProcess: target.SameProcess, lastUsed: now,
	})
	w.Header().Set("Location", "http://"+host+enterPath)
	w.WriteHeader(http.StatusSeeOther)
	return nil
}

func (e *appEntry) addSession(secret string, session *appSession) {
	e.mu.Lock()
	e.sessions[hashSecret(secret)] = session
	e.mu.Unlock()
}

// embeddedSession 按主机名认出还有效的内嵌会话。
func (e *appEntry) embeddedSession(host string) *appSession {
	return e.sessionOf(host, host)
}

// cookieSession 认出请求的 Cookie 带着的会话。
func (e *appEntry) cookieSession(r *http.Request, host string) *appSession {
	for _, cookie := range r.Cookies() {
		if !e.isSessionCookie(cookie.Name) {
			continue
		}
		if session := e.sessionOf(cookie.Value, host); session != nil && !session.embedded {
			return session
		}
	}
	return nil
}

func (e *appEntry) sessionOf(secret, host string) *appSession {
	hash := hashSecret(secret)
	e.mu.Lock()
	defer e.mu.Unlock()
	session := e.sessions[hash]
	if session == nil || session.host != host {
		return nil
	}
	if session.ended(e.now()) {
		delete(e.sessions, hash)
		return nil
	}
	return session
}

func (e *appEntry) serveEmbedded(w http.ResponseWriter, r *http.Request, host string, session *appSession) {
	if topLevel(r) {
		refuseApp(w, r)
		return
	}
	if r.URL.Path == enterPath {
		e.enterEmbedded(w, r, host, session)
		return
	}
	if !fromTheAppItself(r, host, true) {
		refuseApp(w, r)
		return
	}
	// 设备和应用看到的是固定主机名:会话主机名到此为止。
	replaceOwnOrigin(r, host, e.host)
	e.forward(w, r, session)
}

// enterEmbedded 是内嵌会话的第一页,只能打开一次。跟着跳转过来的请求仍算是界面发起的,与真正的跨站
// 请求分不开;由这一页自己离开,之后的请求才是同源的,刷新也是。
func (e *appEntry) enterEmbedded(w http.ResponseWriter, r *http.Request, host string, session *appSession) {
	if r.Method != http.MethodGet {
		refuseApp(w, r)
		return
	}
	e.mu.Lock()
	path := session.enterAt
	session.enterAt = ""
	e.mu.Unlock()
	nonce, err := newSecret()
	if path == "" || err != nil {
		refuseApp(w, r)
		return
	}
	w.Header().Set("Referrer-Policy", embeddedReferrerPolicy)
	writeEntryScript(w, nonce, host, path)
}

// forward 把请求交给应用。会话在请求(含升级后的长连接)结束之前不算闲置。
func (e *appEntry) forward(w http.ResponseWriter, r *http.Request, session *appSession) {
	e.mu.Lock()
	session.active++
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		session.active--
		session.lastUsed = e.now()
		e.mu.Unlock()
	}()
	e.dropSessionCookies(r.Header)
	e.next.ServeHTTP(&entryWriter{ResponseWriter: w, entry: e, embedded: session.embedded}, r)
}

func (e *appEntry) endSessions(browserToo bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for hash, session := range e.sessions {
		if session.embedded || browserToo {
			delete(e.sessions, hash)
		}
	}
}

// topLevel 报告请求是不是要在一个标签页里打开。没有 Sec-Fetch-Dest 时答否:实测 WKWebView(macOS 27)、
// WebKitGTK 2.50 与 Chromium 在导航时都带它,不带的是更旧的 WebKit,在那里拒绝就等于内嵌框打不开。
func topLevel(r *http.Request) bool {
	return r.Header.Get("Sec-Fetch-Dest") == "document" || r.Header.Get("Sec-Fetch-Site") == "none"
}

// fromTheAppItself 判断请求是不是应用自己的页面发出的,或用户直接打开的。
//
// Sec-Fetch-Site 由浏览器填写,网页改不了。没有它的(旧浏览器,以及 Chromium 的 WebSocket 升级)
// 看 Origin 与 Referer。都没有时只放行读请求:浏览器的写请求与升级一定带 Origin。proof 为真时
// 连读请求也要求拿得出其中一样。
func fromTheAppItself(r *http.Request, host string, proof bool) bool {
	own := "http://" + host
	origin := r.Header.Get("Origin")
	site := r.Header.Get("Sec-Fetch-Site")
	if origin != "" && !strings.EqualFold(origin, own) && (origin != "null" || site != "same-origin") {
		return false
	}
	reading := (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Upgrade") == ""
	switch site {
	case "same-origin":
		return true
	case "none":
		return reading && !proof
	case "":
		if origin != "" {
			return true
		}
		referer := strings.ToLower(r.Header.Get("Referer"))
		if referer == "" {
			return reading && !proof
		}
		return reading && strings.HasPrefix(referer, own+"/")
	}
	return false
}

// replaceOwnOrigin 把请求里自己的主机名换掉。
func replaceOwnOrigin(r *http.Request, from, to string) {
	r.Host = to
	if strings.EqualFold(r.Header.Get("Origin"), "http://"+from) {
		r.Header.Set("Origin", "http://"+to)
	}
	own := "http://" + from + "/"
	if referer := r.Header.Get("Referer"); len(referer) >= len(own) && strings.EqualFold(referer[:len(own)], own) {
		r.Header.Set("Referer", "http://"+to+"/"+referer[len(own):])
	}
}

// embeddedReferrerPolicy 不让会话主机名随 Referer 去到别的网站;同源的仍带,应用自己的防跨站检查用得到。
const embeddedReferrerPolicy = "same-origin"

// entryWriter 在应答送出去之前做两件事。
type entryWriter struct {
	http.ResponseWriter
	entry    *appEntry
	embedded bool
}

func (w *entryWriter) WriteHeader(status int) {
	// 别处停掉的远端应用只有从设备的答复里知道:再启动之后要重新打开。
	switch w.Header().Get(portforwardhost.FailureKindHeader) {
	case portforwardhost.FailureDisabled.Token(), portforwardhost.FailureNotDeclared.Token():
		w.entry.endSessions(true)
	case portforwardhost.FailureNoListener.Token():
		w.entry.endSessions(false) // 进程没了,多半在等自动重启
	}
	if w.embedded {
		// 盖过应用自己设的值。应用写在页面里的 <meta name="referrer"> 拦不住,那是应用自己把主机名
		// 交出去。
		w.Header().Set("Referrer-Policy", embeddedReferrerPolicy)
	}
	w.ResponseWriter.WriteHeader(status)
}

// Unwrap 让 http.ResponseController 仍然够得着刷新、全双工与接管连接。
func (w *entryWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (e *appEntry) isSessionCookie(name string) bool {
	return name == e.cookie || name == e.cookie+compatCookieSuffix
}

// dropSessionCookies 不让应用看到会话。按字面拆,应用自己的 Cookie 原样保留。
func (e *appEntry) dropSessionCookies(header http.Header) {
	lines := header.Values("Cookie")
	header.Del("Cookie")
	for _, line := range lines {
		var kept []string
		for _, pair := range strings.Split(line, ";") {
			name, _, _ := strings.Cut(pair, "=")
			if pair = strings.TrimSpace(pair); pair != "" && !e.isSessionCookie(strings.TrimSpace(name)) {
				kept = append(kept, pair)
			}
		}
		if len(kept) > 0 {
			header.Add("Cookie", strings.Join(kept, "; "))
		}
	}
}

// refuseApp 答 403。页面形式的那一份会告诉内嵌它的界面重新取地址。
func refuseApp(w http.ResponseWriter, r *http.Request) {
	message := "Open this app from Agentre."
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "zh") {
		message = "请从 Agentre 打开这个应用。"
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "iframe", "frame":
		writeEntryPage(w, http.StatusForbidden, "text/html; charset=utf-8",
			`<!doctype html><meta charset="utf-8"><title>Agentre</title><p>`+message+`</p>`+
				`<script>if(parent!==window)parent.postMessage({type:"`+SessionRequiredMessage+`"},"*")</script>`)
	default:
		writeEntryPage(w, http.StatusForbidden, "text/plain; charset=utf-8", message+"\n")
	}
}

// writeEntryScript 写出自己离开的那一页。replace 不在标签页的历史里留下入口地址。
func writeEntryScript(w http.ResponseWriter, nonce, host, path string) {
	destination, _ := json.Marshal("http://" + host + path) // json 会转义 < > &,放进脚本是安全的
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'")
	writeEntryPage(w, http.StatusOK, "text/html; charset=utf-8",
		`<!doctype html><meta charset="utf-8"><title>Agentre</title><script nonce="`+nonce+`">location.replace(`+string(destination)+`)</script>`)
}

func writeEntryPage(w http.ResponseWriter, status int, contentType, body string) {
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.Copy(w, bytes.NewBufferString(body))
}

// ---------- 地址 ----------

const (
	// 首选端口避开各系统自动分配的区间(Linux 从 32768 起,macOS 与 Windows 从 49152 起)。
	appPortBase  = 20000
	appPortRange = 12000
	appPortTries = 20
)

var errNoAppPort = errors.New("portforward: no free loopback port for the app")

const appHostPrefix = "app-"

// appAddress 由应用的 Key 算出它的主机名与首选端口。
func appAddress(key string) (hostname string, port int) {
	sum := sha256.Sum256([]byte(key))
	return appHostPrefix + hex.EncodeToString(sum[:10]) + ".localhost",
		appPortBase + (int(sum[30])<<8|int(sum[31]))%appPortRange
}

// hasIPv6Loopback 报告这台机器有没有 ::1。
func hasIPv6Loopback() bool {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = probe.Close()
	return true
}

// listenLoopback 在两个环回地址上占住同一个端口,任一个被占就换端口。localhost 会先解析到 ::1,
// 只占 127.0.0.1 的话,别的程序占住 ::1 就能收到带票据的请求。没有 ::1 的机器只占前者。
func listenLoopback(preferred int, ipv6 bool) ([]net.Listener, int, error) {
	port := preferred
	var lastErr error
	for range appPortTries {
		v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		port = 0
		if err != nil {
			lastErr = err
			continue
		}
		bound := v4.Addr().(*net.TCPAddr).Port
		if !ipv6 {
			return []net.Listener{v4}, bound, nil
		}
		v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(bound)))
		if err != nil {
			_ = v4.Close()
			lastErr = err
			continue
		}
		return []net.Listener{v4, v6}, bound, nil
	}
	return nil, 0, fmt.Errorf("%w: %w", errNoAppPort, lastErr)
}

// ---------- *.localhost 解析得了吗 ----------

const (
	localhostLookupTimeout = 500 * time.Millisecond
	localhostLookupReuse   = time.Minute
)

// localhostLookup 回答「要打开地址的那一方解析得了 *.localhost 吗」。
//
// macOS 上 WKWebView 与 Safari 用系统解析器,所以以系统的答复为准;Chrome 自己解析,系统答不了时会
// 跟着一起退到 127.0.0.1。其他系统上 Chromium 自己解析,WebKitGTK 在系统答不了时也打得开(2.50 实测),
// 所以答不了算作可以(selfResolving)。
//
// 不论哪个系统,答复里只要有一个不是环回地址就不能用:票据会被送到那台外部机器上。
//
// 只记住「解析得了」,而且只记一分钟;其余的每次都重新问。
type localhostLookup struct {
	addresses     func(ctx context.Context, host string) ([]netip.Addr, error)
	selfResolving bool
	now           func() time.Time

	mu    sync.Mutex
	until time.Time
}

func newLocalhostLookup() *localhostLookup {
	return &localhostLookup{
		addresses: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		selfResolving: runtime.GOOS != "darwin",
		now:           time.Now,
	}
}

// resolves 最多等 localhostLookupTimeout;err 非空表示没答上来。
func (l *localhostLookup) resolves(ctx context.Context, host string) (bool, error) {
	l.mu.Lock()
	known := l.now().Before(l.until)
	l.mu.Unlock()
	if known {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, localhostLookupTimeout)
	defer cancel()
	type answer struct {
		addresses []netip.Addr
		err       error
	}
	answered, ask := make(chan answer, 1), l.addresses
	go func() {
		addresses, err := ask(ctx, host)
		answered <- answer{addresses, err}
	}()
	var got answer
	select {
	case got = <-answered:
	case <-ctx.Done():
		got.err = ctx.Err()
	}
	if got.err != nil {
		var dnsErr *net.DNSError
		if errors.As(got.err, &dnsErr) && dnsErr.IsNotFound {
			return l.selfResolving, nil
		}
		return l.selfResolving, got.err
	}
	for _, address := range got.addresses {
		if !address.Unmap().IsLoopback() {
			return false, nil
		}
	}
	if len(got.addresses) == 0 {
		return l.selfResolving, nil
	}
	l.mu.Lock()
	l.until = l.now().Add(localhostLookupReuse)
	l.mu.Unlock()
	return true, nil
}

func (l *localhostLookup) forget() {
	l.mu.Lock()
	l.until = time.Time{}
	l.mu.Unlock()
}
