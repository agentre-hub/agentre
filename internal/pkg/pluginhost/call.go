package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

// Call 在指定插件的共享连接上调用工具；若插件正在连接或重启则最多等待 RestartWaitTimeout，超时返回 typed UnavailableError。
func (h *Host) Call(ctx context.Context, syncID, tool string, args json.RawMessage) (*Result, error) {
	argObj, err := parseToolArguments(args)
	if err != nil {
		return nil, err
	}
	cg, entry, err := h.acquireConnGroup(ctx, syncID)
	if err != nil {
		return nil, err
	}
	defer h.releaseConnGroup(entry, cg)

	entry.mu.Lock()
	route, ok := entry.routes[tool]
	entry.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrToolNotFound, tool)
	}

	sc, ok := cg.servers[route.serverName]
	if !ok {
		return nil, &UnavailableError{SyncID: syncID, State: StateFailed, Reason: "server not connected"}
	}

	callRes, err := h.callServerTool(ctx, entry, cg, sc, route.originalName, argObj)
	if err != nil {
		return nil, redactCallError(entry, err)
	}
	return convertCallToolResult(callRes, route.resourceURI)
}

func (h *Host) callServerTool(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, toolName string, argObj any) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{
		Name:      toolName,
		Arguments: argObj,
	}
	return h.callServerToolParams(ctx, entry, cg, sc, params, newToolCallTrace(nil))
}

// callServerToolParams 发出一次 tools/call，并把它经过的会话与请求记在 trace 上。
func (h *Host) callServerToolParams(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, params *mcp.CallToolParams, trace *toolCallTrace) (*mcp.CallToolResult, error) {
	return untilGroupCloses(ctx, entry, cg, func(ctx context.Context) (*mcp.CallToolResult, error) {
		return h.sendToolCall(ctx, entry, cg, sc, params, trace)
	})
}

// untilGroupCloses 执行一次对插件的请求；连接关闭时立即中断它并返回 UnavailableError，不重发。
func untilGroupCloses[T any](ctx context.Context, entry *pluginEntry, cg *connGroup, send func(context.Context) (*T, error)) (*T, error) {
	callCtx, cancel := cg.callContext(ctx)
	defer cancel()
	res, err := send(callCtx)
	if err != nil && ctx.Err() == nil && callCtx.Err() != nil {
		return nil, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "plugin connection closed"}
	}
	return res, err
}

func (h *Host) sendToolCall(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, params *mcp.CallToolParams, trace *toolCallTrace) (*mcp.CallToolResult, error) {
	if sc.typ != pluginspec.ServerTypeHTTP {
		sess, _ := sc.currentSession()
		if sess == nil {
			return nil, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "session unavailable"}
		}
		trace.setSession(sess)
		return sess.CallTool(ctx, params)
	}

	sess, gen, err := h.ensureHTTPSession(ctx, entry, cg, sc)
	if err != nil {
		return nil, err
	}
	trace.setSession(sess)
	ctx = context.WithValue(ctx, toolCallTraceKey{}, trace)
	res, err := sess.CallTool(ctx, params)
	if err == nil {
		return res, nil
	}

	// 仅在服务端以 404 会话未知拒收了本次请求（必然未被执行）时单飞重建并重试一次。
	if isHTTPSessionUnknownError(err) {
		sc.markHTTPSessionLost(gen)
		if trace.mayHaveRun.Load() {
			return nil, err
		}
		newSess, rerr := h.reconnectHTTPSessionSingleFlight(ctx, entry, cg, sc, gen)
		if rerr != nil {
			return nil, rerr
		}
		trace.setSession(newSess)
		return newSess.CallTool(ctx, params)
	}

	// 连接重置或断开时请求可能已执行：绝不重试本次调用，仅标记会话失效供下一次调用重建。
	if isHTTPConnectionBrokenError(err) {
		sc.markHTTPSessionLost(gen)
	}
	return nil, err
}

// ReadResource 读取插件提供的 ui:// 页面资源（≤ 1 MiB），返回 HTML 与经 manifest.domains 过滤后的 CSP 域名列表。
func (h *Host) ReadResource(ctx context.Context, syncID, uri string) (*PageResource, error) {
	if err := validateUIResourceURI(uri); err != nil {
		return nil, err
	}
	cg, entry, err := h.acquireConnGroup(ctx, syncID)
	if err != nil {
		return nil, err
	}
	defer h.releaseConnGroup(entry, cg)

	preferred := ""
	entry.mu.Lock()
	for _, r := range entry.routes {
		if r.resourceURI == uri {
			preferred = r.serverName
			break
		}
	}
	entry.mu.Unlock()

	order := sortedKeys(cg.servers)
	if preferred != "" {
		ordered := make([]string, 0, len(order))
		ordered = append(ordered, preferred)
		for _, s := range order {
			if s != preferred {
				ordered = append(ordered, s)
			}
		}
		order = ordered
	}

	var lastErr error
	for _, sname := range order {
		sc := cg.servers[sname]
		res, err := h.readServerResource(ctx, entry, cg, sc, uri)
		if err != nil {
			lastErr = err
			if cg.closing.Load() || ctx.Err() != nil {
				break
			}
			continue
		}
		if res == nil || len(res.Contents) == 0 {
			lastErr = errors.New("pluginhost: resource returned empty contents")
			continue
		}
		chosen := res.Contents[0]
		for _, c := range res.Contents {
			if c.URI == uri {
				chosen = c
				break
			}
		}
		var html string
		var size int
		if chosen.Text != "" {
			html = chosen.Text
			size = len(chosen.Text)
		} else if len(chosen.Blob) > 0 {
			size = len(chosen.Blob)
			html = string(chosen.Blob)
		}
		if size > MaxResourceBytes {
			return nil, ErrResourceTooLarge
		}
		rawCSP := extractUICSPDomains(chosen.Meta, res.Meta)
		return &PageResource{
			URI:        firstNonEmpty(chosen.URI, uri),
			MIMEType:   chosen.MIMEType,
			HTML:       html,
			CSPDomains: filterDeclaredCSPDomains(entry, uri, rawCSP),
		}, nil
	}
	if lastErr != nil {
		return nil, redactCallError(entry, lastErr)
	}
	return nil, &UnavailableError{SyncID: syncID, State: entry.snapshotStatus().State, Reason: "no connected server"}
}

func (h *Host) readServerResource(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, uri string) (*mcp.ReadResourceResult, error) {
	return untilGroupCloses(ctx, entry, cg, func(ctx context.Context) (*mcp.ReadResourceResult, error) {
		return h.sendReadResource(ctx, entry, cg, sc, uri)
	})
}

func (h *Host) sendReadResource(ctx context.Context, entry *pluginEntry, cg *connGroup, sc *serverConn, uri string) (*mcp.ReadResourceResult, error) {
	params := &mcp.ReadResourceParams{URI: uri}
	if sc.typ != pluginspec.ServerTypeHTTP {
		sess, _ := sc.currentSession()
		if sess == nil {
			return nil, &UnavailableError{SyncID: entry.syncID, State: entry.snapshotStatus().State, Reason: "session unavailable"}
		}
		return sess.ReadResource(ctx, params)
	}

	sess, gen, err := h.ensureHTTPSession(ctx, entry, cg, sc)
	if err != nil {
		return nil, err
	}
	res, err := sess.ReadResource(ctx, params)
	if err == nil {
		return res, nil
	}
	if isHTTPSessionUnknownError(err) {
		sc.markHTTPSessionLost(gen)
		newSess, rerr := h.reconnectHTTPSessionSingleFlight(ctx, entry, cg, sc, gen)
		if rerr != nil {
			return nil, rerr
		}
		return newSess.ReadResource(ctx, params)
	}
	if isHTTPConnectionBrokenError(err) {
		sc.markHTTPSessionLost(gen)
	}
	return nil, err
}

// acquireConnGroup 获取可用连接代：若空闲停机则单飞唤醒；若正在首次连接/重启/排空重连则等待至多 RestartWaitTimeout。
func (h *Host) acquireConnGroup(ctx context.Context, syncID string) (*connGroup, *pluginEntry, error) {
	entry := h.getEntry(syncID)
	if entry == nil {
		return nil, nil, &UnavailableError{SyncID: syncID, State: StateStopped, Reason: "plugin not found", Cause: ErrNotFound}
	}

	var waitTimer <-chan time.Time
	for {
		entry.mu.Lock()
		if entry.removed {
			entry.mu.Unlock()
			return nil, nil, &UnavailableError{SyncID: syncID, State: StateStopped, Reason: "plugin removed"}
		}

		// 空闲停止的懒加载插件保持 ready，收到调用时按需单飞唤醒。
		if entry.idleStopped && entry.status.State == StateReady && !entry.draining && !entry.reconciling && !entry.reconcilePending {
			entry.mu.Unlock()
			if err := h.wakeIdleEntry(ctx, entry); err != nil {
				return nil, nil, err
			}
			continue
		}

		// 正常已连接且无重启/排空/重连。
		if entry.status.State == StateReady && entry.active != nil &&
			!entry.draining && !entry.connecting && !entry.reconcilePending && !entry.anyServerRestartingLocked() {
			cg := entry.active
			cg.inFlight.Add(1)
			entry.activeCalls++
			entry.lastActivity = h.clock.Now()
			entry.mu.Unlock()
			return cg, entry, nil
		}

		// 正在首次连接、配置变更排空或崩溃重启中：等待恢复或超时。
		if entry.isTransitioningLocked() {
			ch := entry.stateCh
			entry.mu.Unlock()
			if waitTimer == nil {
				waitTimer = h.clock.After(h.restartWaitTimeout)
			}
			select {
			case <-ch:
				continue
			case <-waitTimer:
				st := entry.snapshotStatus()
				return nil, nil, &UnavailableError{
					SyncID: syncID,
					State:  st.State,
					Reason: "timed out waiting for plugin reconnect",
				}
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}

		st := entry.status
		entry.mu.Unlock()
		return nil, nil, &UnavailableError{
			SyncID: syncID,
			State:  st.State,
			Reason: st.Reason,
		}
	}
}

func (h *Host) releaseConnGroup(entry *pluginEntry, cg *connGroup) {
	entry.mu.Lock()
	if entry.activeCalls > 0 {
		entry.activeCalls--
	}
	entry.lastActivity = h.clock.Now()
	entry.mu.Unlock()
	cg.inFlight.Done()
}

// wakeIdleEntry 在宿主上下文上单飞唤醒空闲停机的插件，单个调用方取消 ctx 不会中断唤醒。
func (h *Host) wakeIdleEntry(ctx context.Context, entry *pluginEntry) error {
	ch := entry.wakeSF.DoChan("wake", func() (any, error) {
		entry.mu.Lock()
		if !entry.idleStopped || entry.removed || !entry.def.Enabled {
			entry.mu.Unlock()
			return nil, nil
		}
		entry.desiredGen++
		targetGen := entry.desiredGen
		entry.forcePending = true
		entry.reconcilePending = true
		entry.mu.Unlock()

		h.scheduleReconcile(entry)
		if err := entry.waitSettledForGen(h.hostCtx, targetGen); err != nil {
			return nil, err
		}
		st := entry.snapshotStatus()
		if st.State != StateReady {
			return nil, &UnavailableError{
				SyncID: entry.syncID,
				State:  st.State,
				Reason: st.Reason,
			}
		}
		return nil, nil
	})
	select {
	case res := <-ch:
		return res.Err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func redactCallError(entry *pluginEntry, err error) error {
	if err == nil {
		return nil
	}
	var uerr *UnavailableError
	if errors.As(err, &uerr) {
		return &UnavailableError{
			SyncID: uerr.SyncID,
			State:  uerr.State,
			Reason: entry.redact(uerr.Reason),
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%s", entry.redact(err.Error()))
}

func isHTTPSessionUnknownError(err error) bool {
	return errors.Is(err, mcp.ErrSessionMissing)
}

func isHTTPConnectionBrokenError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, mcp.ErrConnectionClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// filterDeclaredCSPDomains 将页面声明的 CSP 域名与 manifest.agentre.domains 求交集（按主机名比较，忽略协议）；
// 未声明的域名会被丢弃并在插件日志中记录一次。
func filterDeclaredCSPDomains(entry *pluginEntry, uri string, candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	declared := entry.declaredDomains()
	declaredHosts := make([]string, 0, len(declared))
	for _, d := range declared {
		if h := extractDomainHost(d); h != "" {
			declaredHosts = append(declaredHosts, h)
		}
	}

	var allowed []string
	for _, cand := range candidates {
		candHost := extractDomainHost(cand)
		if domainAllowedByDeclared(candHost, declaredHosts) {
			if origin := httpsOrigin(cand); origin != "" {
				allowed = append(allowed, origin)
				continue
			}
		}
		entry.noteDroppedCSPDomain(cand, uri)
	}
	return allowed
}

// httpsOrigin 把页面写的域名归一成隔离框接受的裸 https origin（https://主机[:端口]）；
// 明文 http、带用户信息或含其他字符的写法返回空串，避免把任意文本带进 CSP。
func httpsOrigin(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Host, "."))
	for _, r := range host {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != ':' {
			return ""
		}
	}
	return "https://" + host
}

func extractDomainHost(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndexByte(s, '@'); idx >= 0 {
		s = s[idx+1:]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	return strings.TrimSuffix(s, ".")
}

func domainAllowedByDeclared(candHost string, declaredHosts []string) bool {
	if candHost == "" {
		return false
	}
	for _, decl := range declaredHosts {
		if decl == "" {
			continue
		}
		if candHost == decl {
			return true
		}
		if strings.HasPrefix(decl, "*.") {
			suffix := decl[1:] // ".example.com"
			if strings.HasSuffix(candHost, suffix) && len(candHost) > len(suffix) {
				return true
			}
		}
	}
	return false
}
