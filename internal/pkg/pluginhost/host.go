package pluginhost

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
)

const defaultMaxConcurrentReconciles = 8

// Host 管理一台设备上的全部插件连接与生命周期。
type Host struct {
	secrets            SecretStore
	identity           IdentityIssuer
	clock              Clock
	httpClient         *http.Client
	idleTimeout        time.Duration
	restartWaitTimeout time.Duration
	connectTimeout     time.Duration
	backoff            func(attempt int) time.Duration
	// openCallRestartGrace 是插件重启前留给界面普通调用的时间。
	openCallRestartGrace time.Duration

	hostCtx      context.Context
	hostCancel   context.CancelFunc
	reconcileSem chan struct{}

	mu       sync.RWMutex
	entries  map[string]*pluginEntry
	onChange func(syncID string)
	closed   atomic.Bool

	oauthMu      sync.Mutex
	oauthPending map[string]*oauthPending

	wgMu        sync.Mutex
	wgClosed    bool
	reconcileWG sync.WaitGroup
	drainWG     sync.WaitGroup
}

// New 构造一个新的插件宿主实例。
func New(opts Options) *Host {
	clk := opts.Clock
	if clk == nil {
		clk = realClock{}
	}
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}
	restartWait := opts.RestartWaitTimeout
	if restartWait <= 0 {
		restartWait = defaultRestartWaitTimeout
	}
	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = defaultConnectTimeout
	}
	openCallRestartGrace := opts.OpenCallRestartGrace
	if openCallRestartGrace <= 0 {
		openCallRestartGrace = defaultOpenCallRestartGrace
	}
	hostCtx, hostCancel := context.WithCancel(context.Background())
	return &Host{
		secrets:            opts.Secrets,
		identity:           opts.Identity,
		clock:              clk,
		httpClient:         opts.HTTPClient,
		idleTimeout:        idleTimeout,
		restartWaitTimeout: restartWait,
		connectTimeout:     connectTimeout,
		backoff:            opts.Backoff,
		hostCtx:            hostCtx,
		hostCancel:         hostCancel,
		reconcileSem:       make(chan struct{}, defaultMaxConcurrentReconciles),
		entries:            make(map[string]*pluginEntry),
		onChange:           opts.OnChange,
		oauthPending:       make(map[string]*oauthPending),

		openCallRestartGrace: openCallRestartGrace,
	}
}

// OnChange 注册插件状态或工具目录变化时的回调（替换之前注册的回调）。
func (h *Host) OnChange(fn func(syncID string)) {
	h.mu.Lock()
	h.onChange = fn
	h.mu.Unlock()
}

func (h *Host) notifyChange(syncID string) {
	h.mu.RLock()
	fn := h.onChange
	h.mu.RUnlock()
	if fn != nil {
		fn(syncID)
	}
}

func (h *Host) isClosed() bool {
	return h.closed.Load()
}

func (h *Host) getEntry(syncID string) *pluginEntry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.entries[syncID]
}

func (h *Host) goReconcile(fn func()) bool {
	h.wgMu.Lock()
	if h.wgClosed {
		h.wgMu.Unlock()
		return false
	}
	h.reconcileWG.Add(1)
	h.wgMu.Unlock()
	go func() {
		defer h.reconcileWG.Done()
		fn()
	}()
	return true
}

func (h *Host) goDrain(fn func()) bool {
	h.wgMu.Lock()
	if h.wgClosed {
		h.wgMu.Unlock()
		return false
	}
	h.drainWG.Add(1)
	h.wgMu.Unlock()
	go func() {
		defer h.drainWG.Done()
		fn()
	}()
	return true
}

// Close 停止全部插件连接与后台收敛/排空协程，不留子进程与孤儿。
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed.Store(true)
	entries := make([]*pluginEntry, 0, len(h.entries))
	for _, e := range h.entries {
		entries = append(entries, e)
	}
	h.entries = make(map[string]*pluginEntry)
	h.mu.Unlock()

	h.wgMu.Lock()
	h.wgClosed = true
	h.wgMu.Unlock()

	// 先取消宿主级上下文，立刻中断所有在途连接与刷新。
	h.hostCancel()

	for _, e := range entries {
		e.mu.Lock()
		e.removed = true
		e.desiredGen++
		cancel := e.connectCancel
		cg := e.active
		drainCG := e.drainingCG
		e.active = nil
		e.drainingCG = nil
		e.draining = false
		e.idleStopped = false
		e.broadcastLocked()
		e.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		if cg != nil {
			cg.close(ctx)
		}
		if drainCG != nil && drainCG != cg {
			drainCG.close(ctx)
		}
	}

	h.reconcileWG.Wait()
	h.drainWG.Wait()
	return nil
}

// WaitSettled 等待当前所有已注册插件的后台收敛任务完成，或调用方 ctx 取消。
func (h *Host) WaitSettled(ctx context.Context) error {
	for {
		var waitCh <-chan struct{}
		h.mu.RLock()
		for _, entry := range h.entries {
			entry.mu.Lock()
			if entry.reconciling || entry.reconcilePending || entry.draining || entry.connecting {
				waitCh = entry.stateCh
			}
			entry.mu.Unlock()
			if waitCh != nil {
				break
			}
		}
		h.mu.RUnlock()
		if waitCh == nil {
			return nil
		}
		select {
		case <-waitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Status 返回单个插件的当前状态快照；不存在时返回零值 Status。
func (h *Host) Status(syncID string) Status {
	entry := h.getEntry(syncID)
	if entry == nil {
		return Status{}
	}
	return entry.snapshotStatus()
}

// Statuses 返回宿主管理的全部插件状态快照（按 SyncID 排序）。
func (h *Host) Statuses() []Status {
	h.mu.RLock()
	entries := make([]*pluginEntry, 0, len(h.entries))
	for _, e := range h.entries {
		entries = append(entries, e)
	}
	h.mu.RUnlock()

	sort.Slice(entries, func(i, j int) bool { return entries[i].syncID < entries[j].syncID })
	out := make([]Status, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.snapshotStatus())
	}
	return out
}

// Tools 返回指定插件当前已发现的工具列表副本。
func (h *Host) Tools(syncID string) []Tool {
	return h.Status(syncID).Tools
}

// Log 返回指定插件合并后的最近日志（已遮盖所有配置密钥、身份凭据与刷新后的 OAuth 令牌）。
func (h *Host) Log(syncID string) string {
	entry := h.getEntry(syncID)
	if entry == nil {
		return ""
	}
	entry.mu.Lock()
	hostLog := entry.hostLog
	procLogs := make(map[string]*supervise.Process, len(entry.procLogs))
	for k, v := range entry.procLogs {
		procLogs[k] = v
	}
	entry.mu.Unlock()

	var parts []string
	if hostLog != nil {
		if s := hostLog.Log(); s != "" {
			parts = append(parts, s)
		}
	}
	for _, name := range sortedKeys(procLogs) {
		if s := procLogs[name].Log(); s != "" {
			parts = append(parts, s)
		}
	}
	return entry.redact(strings.Join(parts, ""))
}

// Retry 清除崩溃计数并按当前定义在宿主上下文中触发强制重连；调用方取消 ctx 不会中断后台重连。
func (h *Host) Retry(ctx context.Context, syncID string) Status {
	entry := h.getEntry(syncID)
	if entry == nil {
		return Status{}
	}
	entry.mu.Lock()
	if !entry.def.Enabled || entry.removed {
		entry.mu.Unlock()
		return entry.snapshotStatus()
	}
	entry.desiredGen++
	targetGen := entry.desiredGen
	entry.forcePending = true
	entry.reconcilePending = true
	entry.mu.Unlock()

	h.scheduleReconcile(entry)
	_ = entry.waitSettledForGen(ctx, targetGen)
	return entry.snapshotStatus()
}

// isIdleStopped / isRestarting 供包内测试观察空闲停机与重启等待状态。
func (h *Host) isIdleStopped(syncID string) bool {
	entry := h.getEntry(syncID)
	if entry == nil {
		return false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.idleStopped
}

func (h *Host) isRestarting(syncID string) bool {
	entry := h.getEntry(syncID)
	if entry == nil {
		return false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.anyServerRestartingLocked()
}
