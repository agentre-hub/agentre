package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/singleflight"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// httpAuthError 在 HTTP MCP 请求收到 401 时由自定义 RoundTripper 返回，用来区分 needs_login 与 needs_config。
type httpAuthError struct {
	statusCode           int
	hasConfiguredHeaders bool
	wwwAuth              []string
	reason               string
}

func (e *httpAuthError) Error() string {
	if e.reason != "" {
		return e.reason
	}
	return fmt.Sprintf("HTTP %d unauthorized", e.statusCode)
}

// httpCloseTimeout 是关闭连接时仍要发出的 HTTP 请求（会话 DELETE、取消通知）的时限；
// SDK 的 DELETE 只有它自己的 5 秒时限，不看调用方的 ctx。
const httpCloseTimeout = time.Second

// serverConn 表示插件中单个 MCP server 的共享连接（stdio 或 Streamable HTTP）。
type serverConn struct {
	name                 string
	typ                  string
	command              string
	hasConfiguredHeaders bool
	headerConfigKeys     []string
	cg                   *connGroup
	openCalls            *openCallSet // 与所属 connGroup 共用

	proc *supervise.Process // 仅 stdio 使用

	httpURL         string       // 仅 HTTP 使用
	httpClient      *http.Client // 仅 HTTP 使用
	httpReconnectSF singleflight.Group

	mu          sync.Mutex
	session     *mcp.ClientSession
	sessionGen  uint64
	tools       []*mcp.Tool
	restarting  bool
	sessionLost bool
	closed      bool
}

func (sc *serverConn) markHTTPSessionLost(gen uint64) {
	sc.mu.Lock()
	if sc.closed || sc.sessionGen != gen {
		sc.mu.Unlock()
		return
	}
	old := sc.session
	sc.session = nil
	sc.sessionLost = true
	sc.mu.Unlock()
	if old != nil {
		// 关闭会话要等其上的请求全部结束，保持打开的调用会让它一直等下去。
		sc.openCalls.endSession(old, sc.typ)
		sc.cg.closeSessionAsync(old)
	}
}

func (sc *serverConn) currentSession() (*mcp.ClientSession, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.closed || sc.restarting || sc.session == nil {
		return nil, sc.restarting
	}
	return sc.session, false
}

// connGroup 是插件某一代运行实例持有的全部连接、身份凭据与在途调用计数器。
type connGroup struct {
	gen          uint64
	servers      map[string]*serverConn
	identity     *IdentityLease
	secrets      []string
	openCalls    *openCallSet
	inFlight     sync.WaitGroup
	bgMu         sync.Mutex
	bgClosed     bool
	bgWG         sync.WaitGroup
	closeOnce    sync.Once
	closing      atomic.Bool
	cancelBG     context.CancelFunc
	bgCtx        context.Context
	closeHTTPMu  sync.Mutex
	closeHTTPCtx context.Context
	idleStop     chan struct{}
	idleOnce     sync.Once
}

func (cg *connGroup) goBG(fn func()) bool {
	cg.bgMu.Lock()
	if cg.bgClosed {
		cg.bgMu.Unlock()
		return false
	}
	cg.bgWG.Add(1)
	cg.bgMu.Unlock()
	go func() {
		defer cg.bgWG.Done()
		fn()
	}()
	return true
}

// callContext 返回随连接关闭而取消的 ctx。
func (cg *connGroup) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(cg.bgCtx, cancel)
	return callCtx, func() {
		stop()
		cancel()
	}
}

// closeSessionAsync 在后台关闭失效的会话：会话要等其上其他仍在进行的请求结束，不能让调用方陪着等。
func (cg *connGroup) closeSessionAsync(sess *mcp.ClientSession) {
	if !cg.goBG(func() { _ = sess.Close() }) {
		// 后台任务停收时，close 已取消在途请求并给 HTTP 请求加了时限，这里不会久等。
		_ = sess.Close()
	}
}

func (cg *connGroup) setCloseHTTPCtx(ctx context.Context) {
	cg.closeHTTPMu.Lock()
	cg.closeHTTPCtx = ctx
	cg.closeHTTPMu.Unlock()
}

func (cg *connGroup) getCloseHTTPCtx() context.Context {
	cg.closeHTTPMu.Lock()
	defer cg.closeHTTPMu.Unlock()
	return cg.closeHTTPCtx
}

func newConnGroup(gen uint64, secrets []string) *connGroup {
	bgCtx, cancel := context.WithCancel(context.Background())
	return &connGroup{
		gen:       gen,
		servers:   make(map[string]*serverConn),
		secrets:   secrets,
		openCalls: newOpenCallSet(),
		cancelBG:  cancel,
		bgCtx:     bgCtx,
		idleStop:  make(chan struct{}),
	}
}

func (cg *connGroup) stopIdleTimer() {
	cg.idleOnce.Do(func() { close(cg.idleStop) })
}

func (cg *connGroup) close(ctx context.Context) {
	cg.closeOnce.Do(func() {
		cg.closing.Store(true)
		// 趁连接还在，让仍打开的调用把结束告诉插件；关闭 HTTP 会话也要等其上的请求结束。
		cg.openCalls.retire(retireStop, "plugin connection closed")
		cg.openCalls.waitEmpty(ctx)

		deleteCtx, cancelDelete := context.WithTimeout(ctx, httpCloseTimeout)
		defer cancelDelete()
		cg.setCloseHTTPCtx(deleteCtx)

		cg.stopIdleTimer()
		cg.cancelBG()

		// 先停子进程（释放 stdout 避免 IOTransport.Read 阻塞），再关闭 MCP 会话。
		var sessions []*mcp.ClientSession
		for _, sc := range cg.servers {
			sc.mu.Lock()
			sc.closed = true
			sess := sc.session
			sc.session = nil
			sc.mu.Unlock()

			if sc.proc != nil {
				_ = sc.proc.Stop(ctx)
			}
			if sess != nil {
				sessions = append(sessions, sess)
			}
		}

		cg.bgMu.Lock()
		cg.bgClosed = true
		cg.bgMu.Unlock()

		for _, sess := range sessions {
			_ = sess.Close()
		}
		if cg.identity != nil && cg.identity.Revoke != nil {
			cg.identity.Revoke()
		}
		cg.bgWG.Wait()
	})
}

// toolRoute 把对外暴露的工具名映射回具体 server 与上游原始工具名。
type toolRoute struct {
	serverName   string
	originalName string
	resourceURI  string
	holdOpen     bool
}

// connectGroup 建立该插件全部 MCP server 的连接并拉取工具目录。
func (h *Host) connectGroup(ctx context.Context, entry *pluginEntry, gen uint64, def Definition, resolved *pluginspec.Plugin, configVals map[string]string, secrets []string) (*connGroup, []Tool, map[string]toolRoute, State, string, []string) {
	cg := newConnGroup(gen, secrets)
	success := false
	defer func() {
		if !success {
			cg.close(context.Background())
		}
	}()

	// 仅对声明了回调能力的插件向 IdentityIssuer 申请本机专用身份凭据。
	var identityEnv []string
	if len(resolved.Agentre.Callbacks) > 0 && h.identity != nil {
		lease, err := h.identity.Issue(def.SyncID)
		if err != nil {
			reason := redactString("issue plugin identity failed: "+err.Error(), secrets)
			entry.appendLog(reason)
			return nil, nil, nil, StateFailed, reason, nil
		}
		cg.identity = &lease
		identityEnv = append(identityEnv, lease.Env...)
		secrets = appendUniqueSecrets(secrets, lease.Secrets...)
		for _, kv := range lease.Env {
			if k, v, ok := strings.Cut(kv, "="); ok && strings.HasSuffix(strings.ToUpper(k), "_TOKEN") && v != "" {
				secrets = appendUniqueSecrets(secrets, v)
			}
		}
		cg.secrets = secrets
		entry.addSecrets(secrets...)
	}

	serverNames := sortedKeys(resolved.Servers)
	for _, name := range serverNames {
		srv := resolved.Servers[name]
		switch srv.Type {
		case pluginspec.ServerTypeStdio:
			sc, st, reason := h.connectStdioServer(ctx, entry, cg, name, srv, def, resolved, configVals, identityEnv, secrets)
			if st != StateReady {
				return nil, nil, nil, st, reason, nil
			}
			cg.servers[name] = sc
		case pluginspec.ServerTypeHTTP:
			sc, st, reason, missing := h.connectHTTPServer(ctx, entry, cg, name, srv, resolved, configVals, secrets)
			if st != StateReady {
				return nil, nil, nil, st, reason, missing
			}
			cg.servers[name] = sc
		default:
			reason := fmt.Sprintf("unsupported mcp server type %q", srv.Type)
			entry.appendLog(reason)
			return nil, nil, nil, StateFailed, reason, nil
		}
	}

	tools, routes := mergeServerTools(cg.servers)
	success = true
	return cg, tools, routes, StateReady, "", nil
}

func (h *Host) connectStdioServer(
	ctx context.Context,
	entry *pluginEntry,
	cg *connGroup,
	name string,
	srv pluginspec.MCPServer,
	def Definition,
	resolved *pluginspec.Plugin,
	configVals map[string]string,
	identityEnv []string,
	secrets []string,
) (*serverConn, State, string) {
	if def.Dir == "" && serverUsesPluginRoot(srv) {
		reason := "plugin directory missing for ${PLUGIN_ROOT}"
		entry.appendLog(reason)
		return nil, StateFailed, reason
	}
	expanded, err := pluginspec.Expand(srv, def.Dir, def.DataDir)
	if err != nil {
		reason := redactString(err.Error(), secrets)
		entry.appendLog(reason)
		return nil, StateFailed, reason
	}
	if def.DataDir != "" {
		if err := os.MkdirAll(def.DataDir, 0o700); err != nil {
			reason := fmt.Sprintf("create plugin data dir failed: %v", err)
			entry.appendLog(reason)
			return nil, StateFailed, reason
		}
	}

	childEnv := buildStdioChildEnv(def, expanded.Env, resolved.Agentre.Config, configVals, identityEnv)

	sc := &serverConn{
		name:      name,
		typ:       pluginspec.ServerTypeStdio,
		command:   expanded.Command,
		cg:        cg,
		openCalls: cg.openCalls,
	}

	var initialStarted atomic.Bool
	proc := supervise.New(supervise.Spec{
		Command:   expanded.Command,
		Args:      expanded.Args,
		Dir:       expanded.Cwd,
		Env:       childEnv,
		Restart:   true,
		Secrets:   secrets,
		PipeStdio: true,
		Clock:     h.clock,
		Backoff:   h.backoff,
		OnState: func(st supervise.State) {
			if cg.closing.Load() || !initialStarted.Load() {
				return
			}
			h.onStdioSuperviseState(entry, cg, sc, st)
		},
	})
	sc.proc = proc
	entry.attachProcLog(name, proc)

	if err := proc.Start(ctx); err != nil {
		if errors.Is(err, supervise.ErrCommandNotFound) {
			reason := fmt.Sprintf("command not found: %s", expanded.Command)
			proc.AppendLog(reason)
			return nil, StateMissingRuntime, reason
		}
		reason := redactString(fmt.Sprintf("start %s failed: %v", expanded.Command, err), secrets)
		proc.AppendLog(reason)
		return nil, StateFailed, reason
	}

	stdin := proc.Stdin()
	stdout := proc.Stdout()
	if stdin == nil || stdout == nil {
		_ = proc.Stop(context.Background())
		reason := fmt.Sprintf("stdio pipes unavailable for %s", expanded.Command)
		proc.AppendLog(reason)
		return nil, StateFailed, reason
	}

	session, tools, err := h.dialStdioMCP(ctx, entry, cg, sc, stdin, stdout)
	if err != nil {
		_ = proc.Stop(context.Background())
		reason := redactString(fmt.Sprintf("mcp handshake failed for %s: %v", name, err), secrets)
		proc.AppendLog(reason)
		return nil, StateFailed, reason
	}

	sc.mu.Lock()
	sc.session = session
	sc.sessionGen = 1
	sc.tools = tools
	sc.mu.Unlock()
	initialStarted.Store(true)

	cg.goBG(func() {
		h.watchStdioSession(entry, cg, sc, session, 1)
	})

	return sc, StateReady, ""
}

func (h *Host) dialStdioMCP(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, stdin io.WriteCloser, stdout io.Reader) (*mcp.ClientSession, []*mcp.Tool, error) {
	connectCtx, cancel := context.WithTimeout(ctx, h.connectTimeout)
	defer cancel()

	client := h.newMCPClient(entry, cg, sc)
	transport := &mcp.IOTransport{
		Reader: io.NopCloser(stdout),
		Writer: newOnceWriteCloser(stdin),
	}
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, nil, err
	}
	tools, err := listAllTools(connectCtx, session)
	if err != nil {
		_ = session.Close()
		return nil, nil, err
	}
	return session, tools, nil
}

func (h *Host) watchStdioSession(entry *pluginEntry, cg *connGroup, sc *serverConn, session *mcp.ClientSession, gen uint64) {
	err := session.Wait()
	if cg.closing.Load() {
		return
	}

	sc.mu.Lock()
	if sc.closed || sc.sessionGen != gen {
		sc.mu.Unlock()
		return
	}
	sc.session = nil
	procState := sc.proc.State()
	if procState.Kind != supervise.StateFailed {
		sc.restarting = true
	}
	sc.mu.Unlock()

	if err != nil {
		sc.proc.AppendLog(redactString("stdio session disconnected: "+err.Error(), cg.secrets))
	}
	if procState.Kind == supervise.StateFailed {
		h.onStdioSuperviseState(entry, cg, sc, procState)
		return
	}
	entry.broadcast()
}

func (h *Host) onStdioSuperviseState(entry *pluginEntry, cg *connGroup, sc *serverConn, st supervise.State) {
	switch st.Kind {
	case supervise.StateStarting:
		sc.mu.Lock()
		if !sc.closed {
			sc.restarting = true
		}
		sc.mu.Unlock()
		entry.broadcast()

	case supervise.StateRunning:
		// 退避重连拉起了新子进程：在新管道上重新做 MCP 握手并拉取工具列表。
		cg.goBG(func() {
			if cg.closing.Load() {
				return
			}
			stdin := sc.proc.Stdin()
			stdout := sc.proc.Stdout()
			if stdin == nil || stdout == nil {
				return
			}
			session, tools, err := h.dialStdioMCP(cg.bgCtx, entry, cg, sc, stdin, stdout)
			if err != nil {
				if cg.closing.Load() {
					return
				}
				reason := redactString(fmt.Sprintf("mcp reconnect failed for %s: %v", sc.name, err), cg.secrets)
				sc.proc.AppendLog(reason)
				_ = sc.proc.Stop(context.Background())
				sc.mu.Lock()
				sc.restarting = false
				sc.mu.Unlock()
				entry.setFailedIfCurrent(cg, StateFailed, reason)
				h.notifyChange(entry.syncID)
				return
			}

			sc.mu.Lock()
			if sc.closed || cg.closing.Load() {
				sc.mu.Unlock()
				_ = session.Close()
				return
			}
			sc.sessionGen++
			newGen := sc.sessionGen
			sc.session = session
			sc.tools = tools
			sc.restarting = false
			sc.mu.Unlock()

			entry.refreshToolsIfCurrent(cg)
			h.notifyChange(entry.syncID)

			cg.goBG(func() {
				h.watchStdioSession(entry, cg, sc, session, newGen)
			})
		})

	case supervise.StateFailed:
		sc.mu.Lock()
		sc.restarting = false
		sc.session = nil
		sc.mu.Unlock()

		nextState := StateFailed
		reason := redactString(st.Detail, cg.secrets)
		if st.Cause == supervise.CauseCommandNotFound {
			nextState = StateMissingRuntime
			reason = fmt.Sprintf("command not found: %s", sc.command)
		} else if reason == "" {
			reason = fmt.Sprintf("process exited (%s)", st.Cause)
		}
		sc.proc.AppendLog(reason)
		entry.setFailedIfCurrent(cg, nextState, reason)
		h.notifyChange(entry.syncID)
	}
}

func (h *Host) connectHTTPServer(
	ctx context.Context,
	entry *pluginEntry,
	cg *connGroup,
	name string,
	srv pluginspec.MCPServer,
	resolved *pluginspec.Plugin,
	configVals map[string]string,
	secrets []string,
) (*serverConn, State, string, []string) {
	headers, headerKeys := buildHTTPHeaders(srv.Headers, resolved.Agentre.Config, configVals)
	hasConfiguredHeaders := len(headers) > 0
	hasConfiguredAuth := hasHeaderCaseInsensitive(headers, "Authorization")

	baseClient := h.httpClient
	if baseClient == nil {
		baseClient = http.DefaultClient
	}
	baseRT := baseClient.Transport
	if baseRT == nil {
		baseRT = http.DefaultTransport
	}

	endpointOrigin := normalizedOrigin(srv.URL)
	rt := &pluginHTTPTransport{
		host:                 h,
		entry:                entry,
		cg:                   cg,
		base:                 baseRT,
		endpointURL:          srv.URL,
		endpointOrigin:       endpointOrigin,
		headers:              headers,
		headerConfigKeys:     headerKeys,
		hasConfiguredHeaders: hasConfiguredHeaders,
		hasConfiguredAuth:    hasConfiguredAuth,
		secrets:              secrets,
	}
	httpClient := &http.Client{
		Transport:     rt,
		CheckRedirect: baseClient.CheckRedirect,
		Jar:           baseClient.Jar,
		Timeout:       baseClient.Timeout,
	}

	sc := &serverConn{
		name:                 name,
		typ:                  pluginspec.ServerTypeHTTP,
		hasConfiguredHeaders: hasConfiguredHeaders,
		headerConfigKeys:     headerKeys,
		cg:                   cg,
		openCalls:            cg.openCalls,
		httpURL:              srv.URL,
		httpClient:           httpClient,
	}

	connectCtx, cancel := context.WithTimeout(ctx, h.connectTimeout)
	defer cancel()

	client := h.newMCPClient(entry, cg, sc)
	transport := &mcp.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: httpClient,
	}

	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		var authErr *httpAuthError
		if errors.As(err, &authErr) {
			if authErr.hasConfiguredHeaders {
				reason := "HTTP 401 unauthorized: check configured headers"
				entry.appendLog(reason)
				return nil, StateNeedsConfig, reason, headerKeys
			}
			reason := redactString(authErr.Error(), secrets)
			entry.appendLog(reason)
			return nil, StateNeedsLogin, reason, nil
		}
		reason := redactString(fmt.Sprintf("http mcp connect failed for %s: %v", name, err), secrets)
		entry.appendLog(reason)
		return nil, StateFailed, reason, nil
	}

	tools, err := listAllTools(connectCtx, session)
	if err != nil {
		_ = session.Close()
		var authErr *httpAuthError
		if errors.As(err, &authErr) {
			if authErr.hasConfiguredHeaders {
				reason := "HTTP 401 unauthorized: check configured headers"
				entry.appendLog(reason)
				return nil, StateNeedsConfig, reason, headerKeys
			}
			reason := redactString(authErr.Error(), secrets)
			entry.appendLog(reason)
			return nil, StateNeedsLogin, reason, nil
		}
		reason := redactString(fmt.Sprintf("list tools failed for %s: %v", name, err), secrets)
		entry.appendLog(reason)
		return nil, StateFailed, reason, nil
	}

	// 读取 OAuth 已登录账号信息（仅当登录 origin 与当前服务端一致时）。
	if !hasConfiguredAuth {
		if rec, ok, _ := h.loadOAuthRecord(entry.syncID); ok && rec.Account != "" && rec.EndpointOrigin == endpointOrigin {
			entry.setAccount(rec.Account)
		}
	}

	sc.mu.Lock()
	sc.session = session
	sc.sessionGen = 1
	sc.tools = tools
	sc.sessionLost = false
	sc.mu.Unlock()

	cg.goBG(func() {
		h.watchHTTPSession(entry, cg, sc, session, 1)
	})
	return sc, StateReady, "", nil
}

func (h *Host) watchHTTPSession(entry *pluginEntry, cg *connGroup, sc *serverConn, session *mcp.ClientSession, gen uint64) {
	err := session.Wait()
	if cg.closing.Load() {
		return
	}
	sc.mu.Lock()
	if sc.closed || sc.sessionGen != gen {
		sc.mu.Unlock()
		return
	}
	sc.session = nil
	sc.sessionLost = true
	sc.mu.Unlock()
	sc.openCalls.endSession(session, sc.typ)
	if err != nil {
		entry.appendLog("http session disconnected: " + entry.redact(err.Error()))
	}
}

func (h *Host) ensureHTTPSession(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn) (*mcp.ClientSession, uint64, error) {
	sc.mu.Lock()
	if sc.closed || cg.closing.Load() {
		sc.mu.Unlock()
		return nil, 0, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "server closed"}
	}
	if sc.session != nil && !sc.sessionLost {
		sess, gen := sc.session, sc.sessionGen
		sc.mu.Unlock()
		return sess, gen, nil
	}
	staleGen := sc.sessionGen
	sc.mu.Unlock()

	newSess, err := h.reconnectHTTPSessionSingleFlight(ctx, entry, cg, sc, staleGen)
	if err != nil {
		return nil, 0, err
	}
	sc.mu.Lock()
	gen := sc.sessionGen
	sc.mu.Unlock()
	return newSess, gen, nil
}

// reconnectHTTPSessionSingleFlight 在宿主上下文上单飞重建 HTTP MCP 会话；失败时更新插件状态为 failed / needs_login / needs_config。
func (h *Host) reconnectHTTPSessionSingleFlight(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, staleGen uint64) (*mcp.ClientSession, error) {
	ch := sc.httpReconnectSF.DoChan("reconnect", func() (any, error) {
		sc.mu.Lock()
		if sc.closed || cg.closing.Load() {
			sc.mu.Unlock()
			return nil, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "server closed"}
		}
		if sc.session != nil && !sc.sessionLost && sc.sessionGen != staleGen {
			sess := sc.session
			sc.mu.Unlock()
			return sess, nil
		}
		sc.mu.Unlock()

		opCtx, cancel := context.WithTimeout(cg.bgCtx, h.connectTimeout)
		defer cancel()

		client := h.newMCPClient(entry, cg, sc)
		transport := &mcp.StreamableClientTransport{
			Endpoint:   sc.httpURL,
			HTTPClient: sc.httpClient,
		}
		newSess, err := client.Connect(opCtx, transport, nil)
		var tools []*mcp.Tool
		if err == nil {
			tools, err = listAllTools(opCtx, newSess)
			if err != nil {
				_ = newSess.Close()
			}
		}
		if err != nil {
			var uerr *UnavailableError
			if errors.As(err, &uerr) {
				return nil, uerr
			}
			var authErr *httpAuthError
			if errors.As(err, &authErr) {
				if authErr.hasConfiguredHeaders {
					reason := "HTTP 401 unauthorized: check configured headers"
					entry.appendLog(reason)
					entry.setFailedIfCurrent(cg, StateNeedsConfig, reason, sc.headerConfigKeys)
					h.notifyChange(entry.syncID)
					return nil, &UnavailableError{SyncID: entry.syncID, State: StateNeedsConfig, Reason: reason}
				}
				reason := entry.redact(authErr.Error())
				entry.appendLog(reason)
				entry.setFailedIfCurrent(cg, StateNeedsLogin, reason)
				h.notifyChange(entry.syncID)
				return nil, &UnavailableError{SyncID: entry.syncID, State: StateNeedsLogin, Reason: reason}
			}
			reason := entry.redact(fmt.Sprintf("http mcp reconnect failed for %s: %v", sc.name, err))
			entry.appendLog(reason)
			entry.setFailedIfCurrent(cg, StateFailed, reason)
			h.notifyChange(entry.syncID)
			return nil, &UnavailableError{SyncID: entry.syncID, State: StateFailed, Reason: reason}
		}

		sc.mu.Lock()
		if sc.closed || cg.closing.Load() {
			sc.mu.Unlock()
			_ = newSess.Close()
			return nil, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "server closed"}
		}
		oldSess := sc.session
		sc.sessionGen++
		newGen := sc.sessionGen
		sc.session = newSess
		sc.tools = tools
		sc.sessionLost = false
		sc.mu.Unlock()
		if oldSess != nil {
			cg.closeSessionAsync(oldSess)
		}

		entry.refreshToolsIfCurrent(cg)
		h.notifyChange(entry.syncID)

		cg.goBG(func() {
			h.watchHTTPSession(entry, cg, sc, newSess, newGen)
		})
		return newSess, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		sess, _ := res.Val.(*mcp.ClientSession)
		return sess, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pluginHTTPTransport 负责为 Streamable HTTP 按 origin 隔离注入配置请求头与 OAuth Bearer 令牌、提前单飞刷新与 401 识别。
type pluginHTTPTransport struct {
	host                 *Host
	entry                *pluginEntry
	cg                   *connGroup
	base                 http.RoundTripper
	endpointURL          string
	endpointOrigin       string
	headers              map[string]string
	headerConfigKeys     []string
	hasConfiguredHeaders bool
	hasConfiguredAuth    bool
	secrets              []string
}

func (t *pluginHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.roundTrip(req)
	traceHTTPSend(req, resp, err)
	return resp, err
}

func (t *pluginHTTPTransport) roundTrip(req *http.Request) (*http.Response, error) {
	reqCtx := req.Context()
	if closeCtx := t.cg.getCloseHTTPCtx(); closeCtx != nil {
		if err := closeCtx.Err(); err != nil {
			return nil, err
		}
		var cancelReq context.CancelFunc
		reqCtx, cancelReq = context.WithCancel(reqCtx)
		defer cancelReq()
		stopWatch := context.AfterFunc(closeCtx, cancelReq)
		defer stopWatch()
	}
	clone := req.Clone(reqCtx)
	reqOrigin := normalizedOrigin(req.URL.String())

	// 请求指向与配置端点不同的 origin（例如跨站 307 重定向）：绝不附带配置请求头或 OAuth Bearer 令牌。
	if t.endpointOrigin != "" && reqOrigin != t.endpointOrigin {
		clone.Header.Del("Authorization")
		for k := range t.headers {
			clone.Header.Del(k)
		}
		return t.base.RoundTrip(clone)
	}

	for k, v := range t.headers {
		clone.Header.Set(k, v)
	}

	var sentToken string
	var hasOAuth bool
	if !t.hasConfiguredAuth {
		tok, ok, err := t.resolveBearerToken(reqCtx)
		if err != nil {
			if errors.Is(err, ErrUnavailable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			var authErr *httpAuthError
			if errors.As(err, &authErr) {
				return nil, authErr
			}
			return nil, &httpAuthError{
				statusCode:           http.StatusUnauthorized,
				hasConfiguredHeaders: t.hasConfiguredHeaders,
				reason:               err.Error(),
			}
		}
		if ok && tok != "" {
			sentToken = tok
			hasOAuth = true
			clone.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := t.base.RoundTrip(clone)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	wwwAuth := resp.Header.Values("WWW-Authenticate")
	if len(wwwAuth) > 0 {
		t.entry.setLastWWWAuth(t.endpointURL, wwwAuth)
	}

	// 若使用了 OAuth 令牌且服务端返回 401，尝试单飞刷新一次并重试请求。
	if !t.hasConfiguredHeaders && !t.hasConfiguredAuth && hasOAuth && (req.Body == nil || req.GetBody != nil) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		newTok, refreshErr := t.host.refreshOAuthTokenSingleFlight(reqCtx, t.entry, sentToken)
		if refreshErr == nil && newTok != "" {
			retryReq := req.Clone(reqCtx)
			if req.Body != nil && req.GetBody != nil {
				body, berr := req.GetBody()
				if berr != nil {
					return nil, berr
				}
				retryReq.Body = body
			}
			for k, v := range t.headers {
				retryReq.Header.Set(k, v)
			}
			retryReq.Header.Set("Authorization", "Bearer "+newTok)

			retryResp, rerr := t.base.RoundTrip(retryReq)
			if rerr != nil {
				return nil, rerr
			}
			if retryResp.StatusCode != http.StatusUnauthorized {
				return retryResp, nil
			}
			wwwAuth = retryResp.Header.Values("WWW-Authenticate")
			if len(wwwAuth) > 0 {
				t.entry.setLastWWWAuth(t.endpointURL, wwwAuth)
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(retryResp.Body, 4096))
			_ = retryResp.Body.Close()
		} else {
			if errors.Is(refreshErr, ErrUnavailable) || errors.Is(refreshErr, context.Canceled) || errors.Is(refreshErr, context.DeadlineExceeded) {
				return nil, refreshErr
			}
			return nil, &httpAuthError{
				statusCode:           http.StatusUnauthorized,
				hasConfiguredHeaders: false,
				wwwAuth:              wwwAuth,
				reason:               "oauth token refresh failed",
			}
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}

	if t.hasConfiguredHeaders {
		t.entry.setNeedsConfig("HTTP 401 unauthorized: check configured headers", t.headerConfigKeys)
		t.host.notifyChange(t.entry.syncID)
	} else {
		t.entry.setNeedsLogin("HTTP 401 unauthorized")
		t.host.notifyChange(t.entry.syncID)
	}
	return nil, &httpAuthError{
		statusCode:           http.StatusUnauthorized,
		hasConfiguredHeaders: t.hasConfiguredHeaders,
		wwwAuth:              wwwAuth,
		reason:               "HTTP 401 unauthorized",
	}
}

func (t *pluginHTTPTransport) resolveBearerToken(ctx context.Context) (string, bool, error) {
	rec, ok, err := t.host.loadOAuthRecord(t.entry.syncID)
	if err != nil {
		return "", false, &UnavailableError{SyncID: t.entry.syncID, State: t.entry.snapshotStatus().State, Reason: "failed to read oauth credentials"}
	}
	if !ok || (rec.AccessToken == "" && rec.RefreshToken == "") {
		return "", false, nil
	}
	// 仅当该 OAuth 记录属于当前端点的 origin 时才发送令牌，防止令牌泄露到其他 server 或变更后的 URL。
	recOrigin := rec.EndpointOrigin
	if recOrigin == "" && rec.Resource != "" {
		recOrigin = normalizedOrigin(rec.Resource)
	}
	if t.endpointOrigin != "" && recOrigin != t.endpointOrigin {
		return "", false, nil
	}
	if rec.AccessToken == "" || t.host.isTokenNearExpiry(rec) {
		refreshed, rerr := t.host.refreshOAuthTokenSingleFlight(ctx, t.entry, rec.AccessToken)
		if rerr != nil {
			// 提前刷新遇到临时错误且当前 access token 尚未过期时，继续使用当前令牌。
			var authErr *httpAuthError
			if rec.AccessToken != "" && !errors.As(rerr, &authErr) && !t.host.isTokenExpired(rec) {
				return rec.AccessToken, true, nil
			}
			return "", false, rerr
		}
		return refreshed, true, nil
	}
	return rec.AccessToken, true, nil
}

func (h *Host) newMCPClient(entry *pluginEntry, cg *connGroup, sc *serverConn) *mcp.Client {
	return mcp.NewClient(
		&mcp.Implementation{Name: "agentre", Version: "1.0.0"},
		&mcp.ClientOptions{
			Capabilities: &mcp.ClientCapabilities{},
			ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
				cg.openCalls.dispatchProgress(req.Params)
			},
			ToolListChangedHandler: func(_ context.Context, _ *mcp.ToolListChangedRequest) {
				if cg.closing.Load() {
					return
				}
				cg.goBG(func() {
					sess, _ := sc.currentSession()
					if sess == nil || cg.closing.Load() {
						return
					}
					listCtx, cancel := context.WithTimeout(cg.bgCtx, h.connectTimeout)
					defer cancel()
					tools, err := listAllTools(listCtx, sess)
					if err != nil {
						return
					}
					sc.mu.Lock()
					if sc.closed || sc.session != sess {
						sc.mu.Unlock()
						return
					}
					sc.tools = tools
					sc.mu.Unlock()
					entry.refreshToolsIfCurrent(cg)
					h.notifyChange(entry.syncID)
				})
			},
		},
	)
}

func listAllTools(ctx context.Context, session *mcp.ClientSession) ([]*mcp.Tool, error) {
	var all []*mcp.Tool
	var cursor string
	for {
		res, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// mergeServerTools 合并多 server 工具：不重名用 <tool>，重名用 <server>__<tool>。
func mergeServerTools(servers map[string]*serverConn) ([]Tool, map[string]toolRoute) {
	serverNames := sortedKeys(servers)
	rawCounts := make(map[string]int)
	perServer := make(map[string][]*mcp.Tool, len(serverNames))

	for _, sname := range serverNames {
		sc := servers[sname]
		sc.mu.Lock()
		copied := make([]*mcp.Tool, len(sc.tools))
		copy(copied, sc.tools)
		sc.mu.Unlock()
		perServer[sname] = copied
		for _, t := range copied {
			if t != nil {
				rawCounts[t.Name]++
			}
		}
	}

	var tools []Tool
	routes := make(map[string]toolRoute)
	for _, sname := range serverNames {
		for _, t := range perServer[sname] {
			if t == nil {
				continue
			}
			exposed := t.Name
			if rawCounts[t.Name] > 1 {
				exposed = sname + "__" + t.Name
			}
			title := t.Title
			if title == "" && t.Annotations != nil {
				title = t.Annotations.Title
			}
			readOnly := t.Annotations != nil && t.Annotations.ReadOnlyHint
			hidden := isToolHidden(t)
			appHidden := isToolAppHidden(t)
			resourceURI := extractUIResourceURI(t.Meta)
			holdOpen := isToolHoldOpen(t)

			var schemaRaw json.RawMessage
			if t.InputSchema != nil {
				if raw, err := json.Marshal(t.InputSchema); err == nil {
					schemaRaw = raw
				}
			}

			tools = append(tools, Tool{
				Name:        exposed,
				Title:       title,
				Description: t.Description,
				InputSchema: schemaRaw,
				ReadOnly:    readOnly,
				Hidden:      hidden,
				AppHidden:   appHidden,
				HoldOpen:    holdOpen,
				ResourceURI: resourceURI,
			})
			routes[exposed] = toolRoute{
				serverName:   sname,
				originalName: t.Name,
				resourceURI:  resourceURI,
				holdOpen:     holdOpen,
			}
		}
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools, routes
}

func isToolHidden(t *mcp.Tool) bool {
	return isToolHiddenFor(t, "model")
}

func isToolAppHidden(t *mcp.Tool) bool {
	return isToolHiddenFor(t, "app")
}

// isHostOnlyTool 报告工具名是否是只由宿主调用的约定工具。
func isHostOnlyTool(name string) bool {
	return name == EventToolName || name == ReceiveToolName
}

func isToolHoldOpen(t *mcp.Tool) bool {
	fields, _ := t.Meta[callMetaKey].(map[string]any)
	declared, _ := fields["holdOpen"].(bool)
	return declared
}

// isToolHiddenFor 检查工具对指定可见目标（"model" 或 "app"）是否隐藏：
// 只由宿主调用的约定工具始终对两者隐藏；未声明 _meta.ui.visibility 时默认均可见；
// 声明了列表且不含目标时隐藏。
func isToolHiddenFor(t *mcp.Tool, target string) bool {
	if t == nil {
		return false
	}
	if isHostOnlyTool(t.Name) {
		return true
	}
	uiMap, ok := metaUIMap(t.Meta)
	if !ok {
		return false
	}
	visRaw, hasVis := uiMap["visibility"]
	if !hasVis {
		return false
	}
	switch vis := visRaw.(type) {
	case []any:
		for _, item := range vis {
			if s, ok := item.(string); ok && s == target {
				return false
			}
		}
		return true
	case []string:
		for _, s := range vis {
			if s == target {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func extractUIResourceURI(meta mcp.Meta) string {
	if meta == nil {
		return ""
	}
	if uiMap, ok := metaUIMap(meta); ok {
		if uri, ok := uiMap["resourceUri"].(string); ok && uri != "" {
			return uri
		}
	}
	if uri, ok := meta["ui/resourceUri"].(string); ok && uri != "" {
		return uri
	}
	return ""
}

func extractUICSPDomains(metas ...mcp.Meta) []string {
	seen := make(map[string]struct{})
	var domains []string
	addDomain := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		domains = append(domains, s)
	}
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case string:
			addDomain(x)
		case []string:
			for _, s := range x {
				addDomain(s)
			}
		case []any:
			for _, item := range x {
				collect(item)
			}
		case map[string]any:
			keys := sortedKeys(x)
			for _, k := range keys {
				collect(x[k])
			}
		}
	}
	for _, meta := range metas {
		uiMap, ok := metaUIMap(meta)
		if !ok {
			continue
		}
		if csp, ok := uiMap["csp"]; ok {
			collect(csp)
		}
	}
	return domains
}

func metaUIMap(meta mcp.Meta) (map[string]any, bool) {
	if meta == nil {
		return nil, false
	}
	raw, ok := meta["ui"]
	if !ok || raw == nil {
		return nil, false
	}
	m, ok := raw.(map[string]any)
	return m, ok
}

func buildStdioChildEnv(def Definition, serverEnv map[string]string, configFields []pluginspec.ConfigField, configVals map[string]string, identityEnv []string) []string {
	kv := make(map[string]string, len(serverEnv)+len(configFields)+len(identityEnv)+2)
	if def.Dir != "" {
		kv["PLUGIN_ROOT"] = def.Dir
	}
	if def.DataDir != "" {
		kv["PLUGIN_DATA"] = def.DataDir
	}
	for _, k := range sortedKeys(serverEnv) {
		kv[k] = serverEnv[k]
	}
	for _, cf := range configFields {
		if val, ok := configVals[cf.Key]; ok && val != "" {
			kv[cf.Key] = val
		}
	}
	for _, item := range identityEnv {
		if k, v, ok := strings.Cut(item, "="); ok && k != "" {
			kv[k] = v
		}
	}
	out := make([]string, 0, len(kv))
	for _, k := range sortedKeys(kv) {
		out = append(out, k+"="+kv[k])
	}
	return out
}

func buildHTTPHeaders(staticHeaders map[string]string, configFields []pluginspec.ConfigField, configVals map[string]string) (map[string]string, []string) {
	headers := make(map[string]string, len(staticHeaders)+len(configFields))
	for k, v := range staticHeaders {
		headers[k] = v
	}
	var headerConfigKeys []string
	for _, cf := range configFields {
		if cf.Header == nil || cf.Header.Name == "" {
			continue
		}
		headerConfigKeys = append(headerConfigKeys, cf.Key)
		if val := configVals[cf.Key]; val != "" {
			headers[cf.Header.Name] = cf.Header.Prefix + val
		}
	}
	return headers, headerConfigKeys
}

func hasHeaderCaseInsensitive(headers map[string]string, name string) bool {
	for k := range headers {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

func serverUsesPluginRoot(srv pluginspec.MCPServer) bool {
	if strings.Contains(srv.Cwd, "${PLUGIN_ROOT}") {
		return true
	}
	for _, a := range srv.Args {
		if strings.Contains(a, "${PLUGIN_ROOT}") {
			return true
		}
	}
	for _, v := range srv.Env {
		if strings.Contains(v, "${PLUGIN_ROOT}") {
			return true
		}
	}
	return false
}

// pluginFromManifest 将无本地目录的 remote/command 来源清单转为统一的 *pluginspec.Plugin。
func pluginFromManifest(def Definition) *pluginspec.Plugin {
	m := def.Manifest
	if m == nil {
		return nil
	}
	p := &pluginspec.Plugin{
		Name:     firstNonEmpty(def.Name, def.Key),
		Version:  def.Version,
		Homepage: m.Homepage,
		Agentre: pluginspec.AgentreExtension{
			DisplayName: m.DisplayName,
			Publisher:   m.Publisher,
			Categories:  append([]string(nil), m.Categories...),
			Placement:   m.Placement,
			Permissions: append([]string(nil), m.Permissions...),
			Domains:     append([]string(nil), m.Domains...),
			Events:      append([]string(nil), m.Events...),
			EventBody:   m.EventBody,
			Callbacks:   append([]string(nil), m.Callbacks...),
			UI:          m.UI.Clone(),
		},
	}
	if len(m.Config) > 0 {
		p.Agentre.Config = make([]pluginspec.ConfigField, 0, len(m.Config))
		for _, item := range m.Config {
			cf := pluginspec.ConfigField{
				Key:         item.Key,
				Title:       item.Title,
				Description: item.Description,
				Type:        item.Type,
				Options:     append([]string(nil), item.Options...),
				Secret:      item.Secret,
				Required:    item.Required,
				Default:     item.Default,
			}
			if item.Header != nil {
				cf.Header = &pluginspec.ConfigHeader{
					Name:   item.Header.Name,
					Prefix: item.Header.Prefix,
				}
			}
			p.Agentre.Config = append(p.Agentre.Config, cf)
		}
	}
	if len(m.Servers) > 0 {
		p.Servers = make(map[string]pluginspec.MCPServer, len(m.Servers))
		for _, s := range m.Servers {
			sname := s.Name
			if sname == "" {
				sname = "default"
			}
			p.Servers[sname] = pluginspec.MCPServer{
				Type:    s.Type,
				Command: s.Command,
				Args:    append([]string(nil), s.Args...),
				URL:     s.URL,
			}
		}
	}
	return p
}

// validateUIResourceURI 校验 ReadResource 仅接受合法的 ui:// 页面 URI。
func validateUIResourceURI(rawURI string) error {
	if !strings.HasPrefix(rawURI, "ui://") {
		return ErrResourceInvalid
	}
	u, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(u.Scheme, "ui") || u.Host == "" {
		return ErrResourceInvalid
	}
	return nil
}

// convertCallToolResult 把 SDK 返回的 CallToolResult 转为对外 Result，保留内容块、结构化输出与 UI URI。
func convertCallToolResult(res *mcp.CallToolResult, fallbackURI string) (*Result, error) {
	if res == nil {
		return &Result{ResourceURI: fallbackURI}, nil
	}
	out := &Result{
		IsError:     res.IsError,
		ResourceURI: firstNonEmpty(extractUIResourceURI(res.Meta), fallbackURI),
	}
	if len(res.Content) > 0 {
		out.Content = make([]json.RawMessage, 0, len(res.Content))
		for _, c := range res.Content {
			raw, err := json.Marshal(c)
			if err != nil {
				return nil, err
			}
			out.Content = append(out.Content, raw)
		}
	}
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return nil, err
		}
		out.StructuredContent = raw
	}
	if len(res.Meta) > 0 {
		raw, err := json.Marshal(res.Meta)
		if err != nil {
			return nil, err
		}
		out.Meta = raw
	}
	return out, nil
}

func parseToolArguments(args json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	if !json.Valid(trimmed) {
		return nil, errors.New("pluginhost: invalid JSON tool arguments")
	}
	var obj any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// onceWriteCloser 防止 IOTransport.Close 与 supervise.Stop 重复关闭同一个 stdin 管道。
type onceWriteCloser struct {
	w    io.WriteCloser
	once sync.Once
}

func newOnceWriteCloser(w io.WriteCloser) *onceWriteCloser {
	return &onceWriteCloser{w: w}
}

func (o *onceWriteCloser) Write(p []byte) (int, error) {
	return o.w.Write(p)
}

func (o *onceWriteCloser) Close() error {
	var err error
	o.once.Do(func() {
		err = o.w.Close()
	})
	return err
}

func redactString(s string, secrets []string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}
	// 按长度降序替换，防止短密钥先吃掉长密钥前缀漏出后半截。
	sorted := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		if len(sec) >= 4 {
			sorted = append(sorted, sec)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, sec := range sorted {
		s = strings.ReplaceAll(s, sec, "••••")
	}
	return s
}

func appendUniqueSecrets(base []string, extra ...string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		if len(s) < 4 {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if len(s) < 4 {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
