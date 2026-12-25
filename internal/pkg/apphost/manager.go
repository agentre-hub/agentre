package apphost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	defaultStartTimeout  = 30 * time.Second
	defaultProbeInterval = 25 * time.Millisecond
	probeRequestTimeout  = 2 * time.Second
	ctlTokenEnvName      = "AGENTRE_CTL_TOKEN" //nolint:gosec // G101: 环境变量名，不是凭据值
)

// Config 构造 Manager 所需的端口与运行参数。
type Config struct {
	Records  Records
	Secrets  SecretStore
	Identity IdentityIssuer
	Mapper   Mapper

	// AppsDir 是市场安装应用的受管文件根目录；安装 Managed=true 的应用时必填。
	AppsDir string
	// DataDir 是所有应用独立数据目录（AGENTRE_APP_DATA）的根目录，必填。
	DataDir string
	// AgrctlDir 是可选的 agrctl 所在目录，启动应用时排入子进程 PATH 前部。
	AgrctlDir string

	// OnChange 在应用状态、设置或安装/删除变化后调用（不持锁）。
	OnChange func(App)
	// OnGaveUp 在应用 10 分钟内崩溃 4 次停止重启时调用（不持锁），供宿主发出 app.stopped 事件。
	OnGaveUp func(App)

	// StartTimeout 覆盖默认的 30 秒 HTTP 启动判定超时。
	StartTimeout time.Duration
	// ProbeInterval 覆盖默认的启动轮询间隔。
	ProbeInterval time.Duration
	// Clock 覆盖守护进程与时间戳所用的时钟（测试用）。
	Clock supervise.Clock
	// Backoff 覆盖守护进程的退避策略（测试用）。
	Backoff func(attempt int) time.Duration
}

// Manager 负责单台设备上全部程序应用的安装、运行、守护、设置与清理。
type Manager struct {
	records       Records
	secrets       SecretStore
	identity      IdentityIssuer
	mapper        Mapper
	appsDir       string
	dataDir       string
	agrctlDir     string
	onChange      func(App)
	onGaveUp      func(App)
	startTimeout  time.Duration
	probeInterval time.Duration
	clock         supervise.Clock
	backoff       func(int) time.Duration
	httpClient    *http.Client
	newAccessKey  func() (string, error)

	mu            sync.Mutex
	closed        bool
	apps          map[string]*appEntry
	installing    map[string]struct{}
	reservedPorts map[int]string
	opLocks       map[string]*appOpLock
}

// appOpLock 串行化同一应用的启停、重启、升级、设置更新与删除操作，防止状态与文件交错。
type appOpLock struct {
	mu               sync.Mutex
	cancelStartCount int // 受 Manager.mu 保护，用于 Stop/Delete 及时中断进行中的 Start
}

type appEntry struct {
	rec           Record
	manifest      *pluginspec.App
	state         State
	reason        Reason
	detail        string
	missingConfig []string
	secretsSet    []string

	port     int
	lastPort int
	gen      uint64
	proc     *supervise.Process
	attempt  *runAttempt
}

type runAttempt struct {
	gen               uint64
	proc              *supervise.Process
	port              int
	cancel            context.CancelFunc
	cancellableByStop bool
	ready             atomic.Bool
	failedCh          chan supervise.State
	failOnce          sync.Once
	gaveUpOnce        sync.Once
	// accessKey 是当前这个子进程的访问凭据；nil 表示还没启动过，或启动前端口就被别人占着。
	accessKey atomic.Pointer[string]

	// procMu 序列化首次 Start 与并发 Stop，杜绝 Stop 抢先返回后 Start 仍拉起孤儿进程的窗口。
	procMu  sync.Mutex
	stopped bool
}

// New 构造 Manager 并从 Records 恢复已登记的应用记录。
// 若某个已登记应用的目录在关机期间被删除或 app.json 损坏，New 不会失败，而是将该应用
// 以 failed/invalid_manifest 状态保留在列表中，方便用户查看原因或删除。
func New(ctx context.Context, cfg Config) (*Manager, error) {
	if cfg.Records == nil {
		return nil, errors.New("apphost: Records port is required")
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("apphost: DataDir is required")
	}
	startTimeout := cfg.StartTimeout
	if startTimeout <= 0 {
		startTimeout = defaultStartTimeout
	}
	probeInterval := cfg.ProbeInterval
	if probeInterval <= 0 {
		probeInterval = defaultProbeInterval
	}

	m := &Manager{
		records:       cfg.Records,
		secrets:       cfg.Secrets,
		identity:      cfg.Identity,
		mapper:        cfg.Mapper,
		appsDir:       cfg.AppsDir,
		dataDir:       cfg.DataDir,
		agrctlDir:     cfg.AgrctlDir,
		onChange:      cfg.OnChange,
		onGaveUp:      cfg.OnGaveUp,
		startTimeout:  startTimeout,
		probeInterval: probeInterval,
		clock:         cfg.Clock,
		backoff:       cfg.Backoff,
		httpClient: &http.Client{
			Timeout: probeRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				// 任何 HTTP 响应（包括 3xx 重定向）都表示服务已就绪，不必跟随跳转。
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				Proxy:             nil,
				DisableKeepAlives: true,
			},
		},
		newAccessKey:  generateAccessKey,
		apps:          make(map[string]*appEntry),
		installing:    make(map[string]struct{}),
		reservedPorts: make(map[int]string),
		opLocks:       make(map[string]*appOpLock),
	}

	recs, err := cfg.Records.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		entry := &appEntry{
			rec:      cloneRecord(rec),
			state:    StateStopped,
			lastPort: rec.LastPort,
		}
		m.refreshManifestAndConfig(entry)
		m.apps[rec.ID] = entry
		// 宿主上次可能异常退出，启动时先把所有已登记应用的端口映射泊位，防止旧端口被其他程序复用后对外暴露。
		m.suspendMapping(ctx, rec.ID)
	}
	return m, nil
}

// Install 安装市场应用（Managed=true，复制到受管目录）或原地登记本地目录应用（Managed=false），
// 持久化记录并立即启动。安装本身失败（清单错误、kind=web、ID 冲突、配置含密钥、写盘失败）时
// 不留残余并返回错误；记录已落盘但启动失败（如缺必填配置或超时）时返回已安装应用的 failed 快照。
func (m *Manager) Install(ctx context.Context, req InstallRequest) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	if strings.TrimSpace(req.Dir) == "" {
		return App{}, errors.New("apphost: app directory is required")
	}
	manifest, err := pluginspec.ParseApp(req.Dir)
	if err != nil {
		return App{}, err
	}
	if manifest.Kind != pluginspec.AppKindProgram {
		return App{}, fmt.Errorf("%w: %s", ErrUnsupportedKind, manifest.Kind)
	}
	if err := rejectSecretsInConfig(manifest.Config, req.Config); err != nil {
		return App{}, err
	}
	if req.Managed && strings.TrimSpace(m.appsDir) == "" {
		return App{}, errors.New("apphost: AppsDir is required for managed app install")
	}

	// 占位防并发安装同一 ID。
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return App{}, ErrClosed
	}
	if _, exists := m.apps[manifest.ID]; exists {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrAlreadyExists, manifest.ID)
	}
	if _, busy := m.installing[manifest.ID]; busy {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrAlreadyExists, manifest.ID)
	}
	m.installing[manifest.ID] = struct{}{}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.installing, manifest.ID)
		m.mu.Unlock()
	}()

	unlock := m.lockOp(manifest.ID)
	defer unlock()

	var targetDir string
	var createdManagedDir bool
	if req.Managed {
		targetDir = filepath.Join(m.appsDir, manifest.ID)
		if err := copyDirTree(req.Dir, targetDir); err != nil {
			return App{}, err
		}
		createdManagedDir = true
	} else {
		absDir, err := filepath.Abs(req.Dir)
		if err != nil {
			return App{}, err
		}
		targetDir = absDir
	}

	writtenSecrets := make([]string, 0, len(req.Secrets))
	rollback := func() {
		for _, k := range writtenSecrets {
			if m.secrets != nil {
				_ = m.secrets.Delete(manifest.ID, k)
			}
		}
		if createdManagedDir {
			_ = os.RemoveAll(targetDir)
		}
	}

	if len(req.Secrets) > 0 {
		if m.secrets == nil {
			rollback()
			return App{}, errors.New("apphost: SecretStore is required to save secrets")
		}
		for k, v := range req.Secrets {
			if v == "" {
				continue
			}
			if err := m.secrets.Set(manifest.ID, k, v); err != nil {
				rollback()
				return App{}, err
			}
			writtenSecrets = append(writtenSecrets, k)
		}
	}

	autostart := manifest.Autostart
	if req.Autostart != nil {
		autostart = *req.Autostart
	}
	var cfgCopy map[string]string
	if len(req.Config) > 0 {
		cfgCopy = maps.Clone(req.Config)
	}
	rec := Record{
		ID:          manifest.ID,
		Source:      req.Source,
		Dir:         targetDir,
		Managed:     req.Managed,
		Name:        manifest.Name,
		Description: manifest.Description,
		Icon:        resolveAppIconDataURI(targetDir, manifest.Icon),
		Version:     manifest.Version,
		Autostart:   autostart,
		Config:      cfgCopy,
		CreatedAt:   m.now().UnixMilli(),
	}

	if err := m.records.Save(ctx, rec); err != nil {
		rollback()
		return App{}, err
	}

	entry := &appEntry{
		rec:      cloneRecord(rec),
		manifest: manifest,
		state:    StateStopped,
	}
	entry.secretsSet = m.readSecretKeys(manifest.ID)
	_, entry.missingConfig = m.resolveConfigEnv(manifest.Config, entry.rec.Config, manifest.ID)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = m.records.Delete(context.Background(), manifest.ID)
		rollback()
		return App{}, ErrClosed
	}
	m.apps[manifest.ID] = entry
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	m.emitChange(snap)

	// 规格要求安装后立即启动；启动结果（运行中或失败原因）反映在返回的应用快照上。
	started, startErr := m.startLocked(ctx, manifest.ID, true)
	if startErr != nil && ctx.Err() != nil {
		return started, ctx.Err()
	}
	return started, nil
}

// List 返回设备上全部程序应用的当前快照，按创建时间与 ID 稳定排序。
func (m *Manager) List() []App {
	m.mu.Lock()
	out := make([]App, 0, len(m.apps))
	for _, entry := range m.apps {
		out = append(out, m.snapshotLocked(entry))
	}
	m.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get 返回单个应用的当前快照。
func (m *Manager) Get(appID string) (App, error) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	return snap, nil
}

// Start 启动指定应用并等待入口路径返回任意 HTTP 响应（默认 30 秒超时）。
func (m *Manager) Start(ctx context.Context, appID string) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	unlock := m.lockOp(appID)
	defer unlock()
	return m.startLocked(ctx, appID, true)
}

func (m *Manager) startLocked(ctx context.Context, appID string, cancellableByStop bool) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}

	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	if entry.state == StateRunning || entry.state == StateStarting {
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		return snap, nil
	}
	dir := entry.rec.Dir
	cfgMap := maps.Clone(entry.rec.Config)
	prevPort := entry.lastPort
	m.mu.Unlock()

	manifest, err := pluginspec.ParseApp(dir)
	if err != nil {
		return m.failStart(appID, ReasonInvalidManifest, err.Error(), nil), err
	}
	if manifest.Kind != pluginspec.AppKindProgram {
		kindErr := fmt.Errorf("%w: %s", ErrUnsupportedKind, manifest.Kind)
		return m.failStart(appID, ReasonInvalidManifest, kindErr.Error(), nil), kindErr
	}

	resolvedCmd, err := resolveCommand(dir, manifest.Run[0])
	if err != nil {
		return m.failStart(appID, ReasonStartFailed, err.Error(), manifest), err
	}

	configEnv, missing := m.resolveConfigEnv(manifest.Config, cfgMap, appID)
	if len(missing) > 0 {
		detail := "missing required config: " + strings.Join(missing, ", ")
		snap := m.failMissingConfig(appID, manifest, missing, detail)
		return snap, fmt.Errorf("%w: %s", ErrMissingConfig, strings.Join(missing, ", "))
	}

	appDataDir := m.appDataDir(appID)
	if err := os.MkdirAll(appDataDir, 0o755); err != nil {
		return m.failStart(appID, ReasonStartFailed, err.Error(), manifest), err
	}

	secretValues := m.readSecretValues(manifest.Config, appID)
	var identEnv []string
	if m.identity != nil {
		identEnv, err = m.identity.Issue(appID)
		if err != nil {
			return m.failStart(appID, ReasonStartFailed, err.Error(), manifest), err
		}
		for _, item := range identEnv {
			if k, v, ok := strings.Cut(item, "="); ok && k == ctlTokenEnvName && v != "" {
				secretValues = append(secretValues, v)
			}
		}
	}

	port, err := m.reservePort(appID, prevPort)
	if err != nil {
		m.revokeIdentity(appID)
		return m.failStart(appID, ReasonStartFailed, err.Error(), manifest), err
	}

	childEnv := m.buildAppEnv(configEnv, identEnv, port, appDataDir)

	attemptCtx, cancel := context.WithCancel(ctx)
	attempt := &runAttempt{
		port:              port,
		cancel:            cancel,
		cancellableByStop: cancellableByStop,
		failedCh:          make(chan supervise.State, 1),
	}

	m.mu.Lock()
	if m.closed {
		m.releasePortLocked(appID, port)
		m.mu.Unlock()
		cancel()
		m.revokeIdentity(appID)
		return App{}, ErrClosed
	}
	entry, ok = m.apps[appID]
	if !ok {
		m.releasePortLocked(appID, port)
		m.mu.Unlock()
		cancel()
		m.revokeIdentity(appID)
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	if entry.state == StateRunning || entry.state == StateStarting {
		m.releasePortLocked(appID, port)
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		cancel()
		return snap, nil
	}
	if cancellableByStop && m.getOpLockLocked(appID).cancelStartCount > 0 {
		m.releasePortLocked(appID, port)
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		cancel()
		m.revokeIdentity(appID)
		return snap, context.Canceled
	}
	iconURI := resolveAppIconDataURI(dir, manifest.Icon)
	entry.gen++
	attempt.gen = entry.gen
	entry.manifest = manifest
	metaChanged := entry.rec.Name != manifest.Name ||
		entry.rec.Description != manifest.Description ||
		entry.rec.Icon != iconURI ||
		entry.rec.Version != manifest.Version
	entry.rec.Name = manifest.Name
	entry.rec.Description = manifest.Description
	entry.rec.Icon = iconURI
	entry.rec.Version = manifest.Version
	var updatedRec Record
	if metaChanged {
		updatedRec = cloneRecord(entry.rec)
	}
	entry.missingConfig = nil
	entry.secretsSet = m.readSecretKeys(appID)
	entry.state = StateStarting
	entry.reason = ""
	entry.detail = ""
	entry.port = port
	entry.lastPort = port
	entry.attempt = attempt

	proc := supervise.New(supervise.Spec{
		Command: resolvedCmd,
		Args:    slices.Clone(manifest.Run[1:]),
		Dir:     dir,
		Env:     childEnv,
		Restart: true,
		Secrets: secretValues,
		PerStart: func() (supervise.StartVars, error) {
			return m.perStart(attempt)
		},
		Clock:   m.clock,
		Backoff: m.backoff,
		OnState: func(s supervise.State) {
			m.handleSuperviseState(appID, attempt, s)
		},
	})
	attempt.proc = proc
	entry.proc = proc
	startingSnap := m.snapshotLocked(entry)
	m.mu.Unlock()
	if metaChanged {
		_ = m.records.Save(ctx, updatedRec)
	}
	m.emitChange(startingSnap)

	// 在 attempt.procMu 保护下启动子进程，避免并发 Stop 先返回导致孤儿进程。
	attempt.procMu.Lock()
	if attempt.stopped {
		attempt.procMu.Unlock()
		cancel()
		snap, _ := m.Get(appID)
		return snap, context.Canceled
	}
	startErr := proc.Start(attemptCtx)
	attempt.procMu.Unlock()

	if startErr != nil {
		cancel()
		m.revokeIdentity(appID)
		m.mu.Lock()
		if cur, exists := m.apps[appID]; exists && cur.gen == attempt.gen && cur.attempt == attempt {
			cur.gen++
			cur.attempt = nil
			m.releasePortLocked(appID, attempt.port)
			cur.port = 0
			if errors.Is(startErr, context.Canceled) || errors.Is(startErr, context.DeadlineExceeded) {
				cur.state = StateStopped
				cur.reason = ""
				cur.detail = ""
			} else {
				cur.state = StateFailed
				cur.reason = ReasonStartFailed
				cur.detail = startErr.Error()
			}
			snap := m.snapshotLocked(cur)
			m.mu.Unlock()
			m.suspendMapping(context.Background(), appID)
			m.emitChange(snap)
			return snap, startErr
		}
		m.mu.Unlock()
		snap, _ := m.Get(appID)
		return snap, startErr
	}

	return m.waitHTTPReady(ctx, attemptCtx, appID, attempt, manifest.Entry)
}

// Stop 停止正在运行或启动中的应用，并等待整棵进程树退出。
func (m *Manager) Stop(ctx context.Context, appID string) (App, error) {
	unlock := m.lockOpCancelStart(appID)
	defer unlock()
	return m.stopLocked(ctx, appID)
}

func (m *Manager) stopLocked(ctx context.Context, appID string) (App, error) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	attempt := entry.attempt
	entry.gen++
	stopGen := entry.gen
	entry.attempt = nil
	if entry.port > 0 {
		m.releasePortLocked(appID, entry.port)
		entry.port = 0
	}
	if attempt == nil {
		if entry.state != StateFailed {
			entry.state = StateStopped
			entry.reason = ""
			entry.detail = ""
		}
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		m.suspendMapping(ctx, appID)
		return snap, nil
	}
	m.mu.Unlock()

	m.stopAttempt(ctx, appID, attempt)
	m.suspendMapping(ctx, appID)

	m.mu.Lock()
	entry, ok = m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, nil
	}
	if entry.gen == stopGen {
		entry.state = StateStopped
		entry.reason = ""
		entry.detail = ""
		entry.port = 0
	}
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	m.emitChange(snap)
	return snap, nil
}

// Restart 停止应用（若在运行）并以重置后的崩溃计数重新启动；原端口空闲时优先复用。
func (m *Manager) Restart(ctx context.Context, appID string) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	unlock := m.lockOpCancelStart(appID)
	defer unlock()
	return m.restartLocked(ctx, appID)
}

func (m *Manager) restartLocked(ctx context.Context, appID string) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	if _, err := m.stopLocked(ctx, appID); err != nil {
		return App{}, err
	}
	return m.startLocked(ctx, appID, true)
}

// Control 按契约动作字符串分派启停、重启、重试或删除操作。
func (m *Manager) Control(ctx context.Context, appID string, action Action) (App, error) {
	switch action {
	case ActionStart:
		return m.Start(ctx, appID)
	case ActionStop:
		return m.Stop(ctx, appID)
	case ActionRestart, ActionRetry:
		return m.Restart(ctx, appID)
	case ActionDelete:
		return App{}, m.Delete(ctx, appID)
	default:
		return App{}, fmt.Errorf("%w: %s", ErrInvalidAction, action)
	}
}

// Update 更新应用的开机自启、非密钥配置或 agent 使用权限。
// 非密钥配置变化时会重启正在运行的应用；仅修改自启或权限不重启运行中的进程。
func (m *Manager) Update(ctx context.Context, appID string, req UpdateRequest) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	unlock := m.lockOp(appID)
	defer unlock()
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}

	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	var fields []pluginspec.ConfigField
	if entry.manifest != nil {
		fields = entry.manifest.Config
	}
	dir := entry.rec.Dir
	nextRec := cloneRecord(entry.rec)
	m.mu.Unlock()

	// 目录内清单或图标可能已更新，Update 时顺带刷新元数据与图标 data URI。
	var refreshedManifest *pluginspec.App
	if parsed, perr := pluginspec.ParseApp(dir); perr == nil && parsed.Kind == pluginspec.AppKindProgram {
		refreshedManifest = parsed
		fields = parsed.Config
		nextRec.Name = parsed.Name
		nextRec.Description = parsed.Description
		nextRec.Icon = resolveAppIconDataURI(dir, parsed.Icon)
		nextRec.Version = parsed.Version
	} else {
		nextRec.Icon = sanitizeAppIconDataURI(nextRec.Icon)
	}

	if req.Config != nil {
		if err := rejectSecretsInConfig(fields, req.Config); err != nil {
			return App{}, err
		}
	}

	if req.Autostart != nil {
		nextRec.Autostart = *req.Autostart
	}
	configChanged := false
	if req.Config != nil {
		if !maps.Equal(nextRec.Config, req.Config) {
			configChanged = true
		}
		if len(req.Config) == 0 {
			nextRec.Config = nil
		} else {
			nextRec.Config = maps.Clone(req.Config)
		}
	}
	if req.AgentAccess != nil {
		nextRec.AgentAccess = cloneAgentAccess(*req.AgentAccess)
	}

	if err := m.records.Save(ctx, nextRec); err != nil {
		return App{}, err
	}

	m.mu.Lock()
	entry, ok = m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	if refreshedManifest != nil {
		entry.manifest = refreshedManifest
	}
	entry.rec = cloneRecord(nextRec)
	if entry.manifest != nil {
		_, entry.missingConfig = m.resolveConfigEnv(entry.manifest.Config, entry.rec.Config, appID)
	}
	wasActive := entry.state == StateRunning || entry.state == StateStarting
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	m.emitChange(snap)

	if configChanged && wasActive {
		restarted, err := m.restartLocked(ctx, appID)
		if err != nil && errors.Is(err, ErrMissingConfig) {
			return restarted, nil
		}
		return restarted, err
	}
	return snap, nil
}

// SetSecrets 写入或移除应用的密钥项（仅存 SecretStore）；若应用正在运行则重启使新密钥生效。
func (m *Manager) SetSecrets(ctx context.Context, appID string, values map[string]string, remove []string) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	if m.secrets == nil {
		return App{}, errors.New("apphost: SecretStore is not configured")
	}
	unlock := m.lockOp(appID)
	defer unlock()
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}

	m.mu.Lock()
	_, ok := m.apps[appID]
	m.mu.Unlock()
	if !ok {
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}

	changed := false
	for k, v := range values {
		if k == "" {
			continue
		}
		changed = true
		if v == "" {
			if err := m.secrets.Delete(appID, k); err != nil {
				return App{}, err
			}
			continue
		}
		if err := m.secrets.Set(appID, k, v); err != nil {
			return App{}, err
		}
	}
	for _, k := range remove {
		if k == "" {
			continue
		}
		changed = true
		if err := m.secrets.Delete(appID, k); err != nil {
			return App{}, err
		}
	}

	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	entry.secretsSet = m.readSecretKeys(appID)
	if entry.manifest != nil {
		_, entry.missingConfig = m.resolveConfigEnv(entry.manifest.Config, entry.rec.Config, appID)
	}
	wasActive := entry.state == StateRunning || entry.state == StateStarting
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	if changed {
		m.emitChange(snap)
	}

	if changed && wasActive {
		restarted, err := m.restartLocked(ctx, appID)
		if err != nil && errors.Is(err, ErrMissingConfig) {
			return restarted, nil
		}
		return restarted, err
	}
	return snap, nil
}

// Upgrade 将已安装的受管市场应用原子升级到新目录中的版本：
// 先校验新清单并复制到同级暂存目录，停掉旧进程后原子换目录，保留配置/密钥/数据/自启/权限并清理已移除的配置键；
// 若原先处于活跃状态则重新启动，启动失败（除缺必填配置 needs_config 外）自动回滚旧版本并返回包装原因的 ErrUpgradeRolledBack。
func (m *Manager) Upgrade(ctx context.Context, appID string, req UpgradeRequest) (App, error) {
	if err := m.checkOpen(); err != nil {
		return App{}, err
	}
	if strings.TrimSpace(req.Dir) == "" {
		return App{}, errors.New("apphost: app directory is required")
	}
	newManifest, err := pluginspec.ParseApp(req.Dir)
	if err != nil {
		return App{}, err
	}
	if newManifest.Kind != pluginspec.AppKindProgram {
		return App{}, fmt.Errorf("%w: %s", ErrUnsupportedKind, newManifest.Kind)
	}
	if newManifest.ID != appID {
		return App{}, fmt.Errorf("%w: expected %s, got %s", ErrIDMismatch, appID, newManifest.ID)
	}

	unlock := m.lockOp(appID)
	defer unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return App{}, ErrClosed
	}
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	if !entry.rec.Managed {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotManaged, appID)
	}
	if !isStrictlyInsideRoot(m.appsDir, entry.rec.Dir) {
		m.mu.Unlock()
		return App{}, fmt.Errorf("%w: %s", ErrNotManaged, appID)
	}
	oldRec := cloneRecord(entry.rec)
	oldManifest := entry.manifest
	wasActive := entry.state == StateRunning || entry.state == StateStarting
	m.mu.Unlock()

	parentDir := filepath.Dir(oldRec.Dir)
	stageDir, err := os.MkdirTemp(parentDir, "."+appID+".stage-*")
	if err != nil {
		return App{}, err
	}
	if err := copyDirTree(req.Dir, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return App{}, err
	}

	newRec := cloneRecord(oldRec)
	if req.Source != "" {
		newRec.Source = req.Source
	}
	newRec.Name = newManifest.Name
	newRec.Description = newManifest.Description
	newRec.Icon = resolveAppIconDataURI(stageDir, newManifest.Icon)
	newRec.Version = newManifest.Version
	newRec.Config = filterDeclaredConfig(newManifest.Config, oldRec.Config)

	if wasActive {
		if _, stopErr := m.stopLocked(ctx, appID); stopErr != nil {
			_ = os.RemoveAll(stageDir)
			return App{}, stopErr
		}
	}

	backupDir, err := reserveSiblingTempPath(parentDir, "."+appID+".backup-*")
	if err != nil {
		_ = os.RemoveAll(stageDir)
		if wasActive {
			_, _ = m.startLocked(context.Background(), appID, false)
		}
		return App{}, err
	}

	if err := os.Rename(oldRec.Dir, backupDir); err != nil {
		_ = os.RemoveAll(stageDir)
		if wasActive {
			_, _ = m.startLocked(context.Background(), appID, false)
		}
		return App{}, err
	}
	if err := os.Rename(stageDir, oldRec.Dir); err != nil {
		_ = os.Rename(backupDir, oldRec.Dir)
		_ = os.RemoveAll(stageDir)
		if wasActive {
			_, _ = m.startLocked(context.Background(), appID, false)
		}
		return App{}, err
	}

	if err := m.records.Save(ctx, newRec); err != nil {
		restoreDirSwap(oldRec.Dir, backupDir, parentDir, appID)
		if wasActive {
			_, _ = m.startLocked(context.Background(), appID, false)
		}
		return App{}, err
	}

	m.mu.Lock()
	entry, ok = m.apps[appID]
	if !ok {
		m.mu.Unlock()
		_ = os.RemoveAll(backupDir)
		return App{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	entry.rec = cloneRecord(newRec)
	entry.manifest = newManifest
	entry.secretsSet = m.readSecretKeys(appID)
	_, entry.missingConfig = m.resolveConfigEnv(newManifest.Config, entry.rec.Config, appID)
	if !wasActive {
		entry.state = StateStopped
		entry.reason = ""
		entry.detail = ""
		entry.port = 0
	}
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()

	if !wasActive {
		_ = os.RemoveAll(backupDir)
		m.emitChange(snap)
		return snap, nil
	}

	started, startErr := m.startLocked(ctx, appID, false)
	if startErr == nil || errors.Is(startErr, ErrMissingConfig) {
		_ = os.RemoveAll(backupDir)
		return started, nil
	}

	// 新版本启动失败，回滚目录与持久化记录并重新拉起旧版本。
	_, _ = m.stopLocked(context.Background(), appID)
	restoreDirSwap(oldRec.Dir, backupDir, parentDir, appID)
	_ = m.records.Save(context.Background(), oldRec)

	m.mu.Lock()
	if cur, exists := m.apps[appID]; exists {
		cur.rec = cloneRecord(oldRec)
		cur.manifest = oldManifest
		cur.lastPort = oldRec.LastPort
		cur.secretsSet = m.readSecretKeys(appID)
		if oldManifest != nil {
			_, cur.missingConfig = m.resolveConfigEnv(oldManifest.Config, cur.rec.Config, appID)
		} else {
			cur.missingConfig = nil
		}
		cur.state = StateStopped
		cur.reason = ""
		cur.detail = ""
		cur.port = 0
	}
	m.mu.Unlock()

	rolledBack, _ := m.startLocked(context.Background(), appID, false)
	return rolledBack, fmt.Errorf("%w: %w", ErrUpgradeRolledBack, startErr)
}

// Log 返回应用最近 1 MiB 输出（密钥与专用身份令牌已被遮盖）。
func (m *Manager) Log(appID string) (string, error) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return "", fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	proc := entry.proc
	m.mu.Unlock()
	if proc == nil {
		return "", nil
	}
	return proc.Log(), nil
}

// Open 为正在运行的应用确保端口转发映射并返回访问信息；应用未运行时返回 ErrNotRunning。
func (m *Manager) Open(ctx context.Context, appID string) (OpenInfo, error) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return OpenInfo{}, fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	state := entry.state
	port := entry.port
	entryPath := "/"
	if entry.manifest != nil && entry.manifest.Entry != "" {
		entryPath = entry.manifest.Entry
	}
	m.mu.Unlock()

	if state != StateRunning || port <= 0 {
		return OpenInfo{}, fmt.Errorf("%w: %s", ErrNotRunning, appID)
	}

	var mappingID int64
	if m.mapper != nil {
		var err error
		mappingID, err = m.mapper.Ensure(ctx, appID, port)
		if err != nil {
			return OpenInfo{}, err
		}
	}
	return OpenInfo{
		MappingID: mappingID,
		LocalPort: port,
		Path:      entryPath,
	}, nil
}

// Delete 停止应用并清理受管文件、数据目录、密钥、端口映射与记录。
// 登记自用户目录的应用（Managed=false）绝不删除用户目录本身。
func (m *Manager) Delete(ctx context.Context, appID string) error {
	unlock := m.lockOpCancelStart(appID)
	defer unlock()

	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotFound, appID)
	}
	attempt := entry.attempt
	entry.gen++
	entry.attempt = nil
	if entry.port > 0 {
		m.releasePortLocked(appID, entry.port)
		entry.port = 0
	}
	rec := cloneRecord(entry.rec)
	manifest := entry.manifest
	m.mu.Unlock()

	if attempt != nil {
		m.stopAttempt(ctx, appID, attempt)
	} else {
		m.revokeIdentity(appID)
	}

	var firstErr error
	if m.mapper != nil {
		if err := m.mapper.Remove(ctx, appID); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if m.secrets != nil {
		secretKeys := make(map[string]struct{})
		if keys, err := m.secrets.Keys(appID); err == nil {
			for _, k := range keys {
				secretKeys[k] = struct{}{}
			}
		}
		if manifest != nil {
			for _, f := range manifest.Config {
				if f.Secret {
					secretKeys[f.Key] = struct{}{}
				}
			}
		}
		for k := range secretKeys {
			if err := m.secrets.Delete(appID, k); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}

	if err := os.RemoveAll(m.appDataDir(appID)); err != nil && firstErr == nil {
		firstErr = err
	}

	// 仅删除 Agentre 托管的应用目录；用户原地登记的目录绝不动。
	if rec.Managed && isStrictlyInsideRoot(m.appsDir, rec.Dir) {
		if err := os.RemoveAll(rec.Dir); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if err := m.records.Delete(ctx, appID); err != nil && firstErr == nil {
		firstErr = err
	}

	m.mu.Lock()
	var snap App
	if cur, exists := m.apps[appID]; exists {
		cur.state = StateStopped
		cur.port = 0
		snap = m.snapshotLocked(cur)
		delete(m.apps, appID)
	}
	m.mu.Unlock()

	if snap.ID != "" {
		m.emitChange(snap)
	}
	return firstErr
}

// StartAutostart 在宿主启动时并行拉起所有开启了 autostart 的应用；单个应用失败不影响其余应用。
func (m *Manager) StartAutostart(ctx context.Context) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	var ids []string
	for id, entry := range m.apps {
		if entry.rec.Autostart && entry.state != StateRunning && entry.state != StateStarting {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(appID string) {
			defer wg.Done()
			_, _ = m.Start(ctx, appID)
		}(id)
	}
	wg.Wait()
}

// Close 停止全部运行或启动中的应用并等待所有子进程组退出，确保宿主退出时不留孤儿进程。
func (m *Manager) Close(ctx context.Context) error {
	type activeItem struct {
		id      string
		attempt *runAttempt
	}

	m.mu.Lock()
	m.closed = true
	items := make([]activeItem, 0, len(m.apps))
	allIDs := make([]string, 0, len(m.apps))
	for id, entry := range m.apps {
		allIDs = append(allIDs, id)
		entry.gen++
		if entry.attempt != nil {
			items = append(items, activeItem{id: id, attempt: entry.attempt})
			entry.attempt = nil
		}
		if entry.port > 0 {
			m.releasePortLocked(id, entry.port)
			entry.port = 0
		}
		if entry.state == StateRunning || entry.state == StateStarting {
			entry.state = StateStopped
		}
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, item := range items {
		wg.Add(1)
		go func(it activeItem) {
			defer wg.Done()
			m.stopAttempt(ctx, it.id, it.attempt)
		}(item)
	}
	wg.Wait()
	for _, id := range allIDs {
		m.suspendMapping(ctx, id)
	}
	m.httpClient.CloseIdleConnections()
	return nil
}

// ── 内部辅助 ──

func (m *Manager) waitHTTPReady(parentCtx, attemptCtx context.Context, appID string, attempt *runAttempt, entryPath string) (App, error) {
	defer attempt.cancel()
	if entryPath == "" {
		entryPath = "/"
	}
	probeURL := fmt.Sprintf("http://127.0.0.1:%d%s", attempt.port, entryPath)

	startTimer := time.NewTimer(m.startTimeout)
	defer startTimer.Stop()

	ticker := time.NewTicker(m.probeInterval)
	defer ticker.Stop()

	for {
		select {
		case failedState := <-attempt.failedCh:
			snap, _ := m.Get(appID)
			return snap, errorFromSuperviseState(failedState)
		default:
		}

		if m.probeOnce(attemptCtx, probeURL) {
			m.mu.Lock()
			entry, ok := m.apps[appID]
			if !ok || m.closed || entry.gen != attempt.gen || entry.attempt != attempt {
				m.mu.Unlock()
				snap, _ := m.Get(appID)
				return snap, context.Canceled
			}
			attempt.ready.Store(true)
			entry.state = StateRunning
			entry.reason = ""
			entry.detail = ""
			portChanged := entry.rec.LastPort != attempt.port
			var updatedRec Record
			if portChanged {
				entry.rec.LastPort = attempt.port
				entry.lastPort = attempt.port
				updatedRec = cloneRecord(entry.rec)
			}
			snap := m.snapshotLocked(entry)
			m.mu.Unlock()
			if portChanged {
				_ = m.records.Save(parentCtx, updatedRec)
			}
			if m.mapper != nil {
				_ = m.mapper.Sync(parentCtx, appID, attempt.port)
			}
			m.emitChange(snap)
			return snap, nil
		}

		select {
		case failedState := <-attempt.failedCh:
			snap, _ := m.Get(appID)
			return snap, errorFromSuperviseState(failedState)
		case <-attemptCtx.Done():
			// Stop / Delete / Close 已经推进 gen 并接管了停止，此处不重复修改状态。
			m.mu.Lock()
			entry, ok := m.apps[appID]
			stillMine := ok && entry.gen == attempt.gen && entry.attempt == attempt
			var cancelGen uint64
			if stillMine {
				entry.gen++
				cancelGen = entry.gen
				entry.attempt = nil
				m.releasePortLocked(appID, attempt.port)
				entry.port = 0
			}
			m.mu.Unlock()

			if stillMine {
				m.stopAttempt(context.Background(), appID, attempt)
				m.suspendMapping(context.Background(), appID)
				m.mu.Lock()
				if cur, exists := m.apps[appID]; exists && cur.gen == cancelGen {
					cur.state = StateStopped
					cur.reason = ""
					cur.detail = ""
					cur.port = 0
					snap := m.snapshotLocked(cur)
					m.mu.Unlock()
					m.emitChange(snap)
					return snap, parentCtx.Err()
				}
				m.mu.Unlock()
			}
			snap, _ := m.Get(appID)
			if parentCtx.Err() != nil {
				return snap, parentCtx.Err()
			}
			return snap, context.Canceled
		case <-startTimer.C:
			return m.handleStartTimeout(appID, attempt, entryPath)
		case <-ticker.C:
		}
	}
}

func (m *Manager) probeOnce(ctx context.Context, probeURL string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, probeRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return false
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

func (m *Manager) handleStartTimeout(appID string, attempt *runAttempt, entryPath string) (App, error) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok || entry.gen != attempt.gen || entry.attempt != attempt {
		m.mu.Unlock()
		snap, _ := m.Get(appID)
		return snap, context.Canceled
	}
	entry.gen++
	timeoutGen := entry.gen
	entry.attempt = nil
	m.releasePortLocked(appID, attempt.port)
	entry.port = 0
	m.mu.Unlock()

	attempt.proc.AppendLog(fmt.Sprintf("startup timeout: no HTTP response on %s within %s", entryPath, m.startTimeout))
	m.stopAttempt(context.Background(), appID, attempt)
	m.suspendMapping(context.Background(), appID)

	m.mu.Lock()
	entry, ok = m.apps[appID]
	if !ok || entry.gen != timeoutGen {
		m.mu.Unlock()
		snap, _ := m.Get(appID)
		return snap, ErrStartTimeout
	}
	entry.state = StateFailed
	entry.reason = ReasonStartTimeout
	entry.detail = fmt.Sprintf("no HTTP response on %s within %s", entryPath, m.startTimeout)
	entry.port = 0
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()

	m.emitChange(snap)
	return snap, ErrStartTimeout
}

func (m *Manager) stopAttempt(ctx context.Context, appID string, attempt *runAttempt) {
	if attempt == nil {
		return
	}
	attempt.cancel()
	attempt.procMu.Lock()
	attempt.stopped = true
	attempt.procMu.Unlock()

	if attempt.proc != nil {
		_ = attempt.proc.Stop(ctx)
	}
	m.revokeIdentity(appID)
}

func (m *Manager) handleSuperviseState(appID string, attempt *runAttempt, s supervise.State) {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok || entry.gen != attempt.gen || entry.attempt != attempt {
		m.mu.Unlock()
		return
	}

	switch s.Kind {
	case supervise.StateStarting:
		wasRunning := entry.state == StateRunning
		entry.state = StateStarting
		entry.reason = ""
		entry.detail = ""
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		if wasRunning {
			// 应用运行中崩溃等待退避重启期间先泊位映射，防止短暂端口空窗被其他进程顶替。
			m.suspendMapping(context.Background(), appID)
		}
		m.emitChange(snap)
		return
	case supervise.StateRunning:
		// 首次启动尚未通过 HTTP 就绪判定前，对外仍保持 starting，不提前报 running。
		if !attempt.ready.Load() {
			m.mu.Unlock()
			return
		}
		port := entry.port
		entry.state = StateRunning
		entry.reason = ""
		entry.detail = ""
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		if m.mapper != nil && port > 0 {
			_ = m.mapper.Sync(context.Background(), appID, port)
		}
		m.emitChange(snap)
		return
	case supervise.StateFailed:
		reason := reasonFromSuperviseCause(s.Cause)
		entry.state = StateFailed
		entry.reason = reason
		entry.detail = s.Detail
		entry.attempt = nil
		if entry.port > 0 {
			m.releasePortLocked(appID, entry.port)
			entry.port = 0
		}
		snap := m.snapshotLocked(entry)
		isGaveUp := s.Cause == supervise.CauseGaveUp
		m.mu.Unlock()

		m.revokeIdentity(appID)
		m.suspendMapping(context.Background(), appID)
		attempt.failOnce.Do(func() {
			attempt.failedCh <- s
			close(attempt.failedCh)
		})
		m.emitChange(snap)
		if isGaveUp {
			attempt.gaveUpOnce.Do(func() {
				m.emitGaveUp(snap)
			})
		}
		return
	case supervise.StateStopped:
		entry.state = StateStopped
		entry.reason = ""
		entry.detail = ""
		entry.attempt = nil
		if entry.port > 0 {
			m.releasePortLocked(appID, entry.port)
			entry.port = 0
		}
		snap := m.snapshotLocked(entry)
		m.mu.Unlock()
		m.suspendMapping(context.Background(), appID)
		m.emitChange(snap)
		return
	default:
		m.mu.Unlock()
	}
}

func (m *Manager) refreshManifestAndConfig(entry *appEntry) {
	manifest, err := pluginspec.ParseApp(entry.rec.Dir)
	if err != nil {
		entry.manifest = nil
		entry.state = StateFailed
		entry.reason = ReasonInvalidManifest
		entry.detail = err.Error()
		entry.secretsSet = m.readSecretKeys(entry.rec.ID)
		return
	}
	if manifest.Kind != pluginspec.AppKindProgram {
		entry.manifest = nil
		entry.state = StateFailed
		entry.reason = ReasonInvalidManifest
		entry.detail = fmt.Sprintf("unsupported kind: %s", manifest.Kind)
		entry.secretsSet = m.readSecretKeys(entry.rec.ID)
		return
	}
	entry.manifest = manifest
	entry.rec.Name = manifest.Name
	entry.rec.Description = manifest.Description
	entry.rec.Icon = resolveAppIconDataURI(entry.rec.Dir, manifest.Icon)
	entry.rec.Version = manifest.Version
	entry.secretsSet = m.readSecretKeys(entry.rec.ID)
	_, entry.missingConfig = m.resolveConfigEnv(manifest.Config, entry.rec.Config, entry.rec.ID)
}

func (m *Manager) suspendMapping(ctx context.Context, appID string) {
	if m.mapper == nil || strings.TrimSpace(appID) == "" {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	_ = m.mapper.Suspend(ctx, appID)
}

func (m *Manager) failStart(appID string, reason Reason, detail string, manifest *pluginspec.App) App {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}
	}
	if manifest != nil {
		entry.manifest = manifest
	}
	entry.state = StateFailed
	entry.reason = reason
	entry.detail = detail
	entry.port = 0
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	m.suspendMapping(context.Background(), appID)
	m.emitChange(snap)
	return snap
}

func (m *Manager) failMissingConfig(appID string, manifest *pluginspec.App, missing []string, detail string) App {
	m.mu.Lock()
	entry, ok := m.apps[appID]
	if !ok {
		m.mu.Unlock()
		return App{}
	}
	entry.manifest = manifest
	entry.missingConfig = slices.Clone(missing)
	entry.secretsSet = m.readSecretKeys(appID)
	entry.state = StateFailed
	entry.reason = ReasonNeedsConfig
	entry.detail = detail
	entry.port = 0
	snap := m.snapshotLocked(entry)
	m.mu.Unlock()
	m.suspendMapping(context.Background(), appID)
	m.emitChange(snap)
	return snap
}

func (m *Manager) resolveConfigEnv(fields []pluginspec.ConfigField, cfg map[string]string, appID string) ([]string, []string) {
	var env []string
	var missing []string
	for _, f := range fields {
		if f.Secret {
			var val string
			var found bool
			if m.secrets != nil {
				v, ok, err := m.secrets.Get(appID, f.Key)
				if err == nil && ok && v != "" {
					val = v
					found = true
				}
			}
			if !found {
				if f.Required {
					missing = append(missing, f.Key)
				}
				continue
			}
			env = append(env, f.Key+"="+val)
			continue
		}

		val, ok := cfg[f.Key]
		if (!ok || val == "") && f.Default != "" {
			val = f.Default
			ok = true
		}
		if !ok || val == "" {
			if f.Required {
				missing = append(missing, f.Key)
			}
			continue
		}
		env = append(env, f.Key+"="+val)
	}
	return env, missing
}

func (m *Manager) readSecretKeys(appID string) []string {
	if m.secrets == nil {
		return nil
	}
	keys, err := m.secrets.Keys(appID)
	if err != nil || len(keys) == 0 {
		return nil
	}
	out := slices.Clone(keys)
	sort.Strings(out)
	return out
}

func (m *Manager) readSecretValues(fields []pluginspec.ConfigField, appID string) []string {
	if m.secrets == nil {
		return nil
	}
	var vals []string
	for _, f := range fields {
		if !f.Secret {
			continue
		}
		if v, ok, err := m.secrets.Get(appID, f.Key); err == nil && ok && v != "" {
			vals = append(vals, v)
		}
	}
	return vals
}

func (m *Manager) buildAppEnv(configEnv, identEnv []string, port int, appDataDir string) []string {
	env := make([]string, 0, len(configEnv)+len(identEnv)+4)
	env = append(env, configEnv...)

	var extraPathParts []string
	if m.agrctlDir != "" {
		extraPathParts = append(extraPathParts, m.agrctlDir)
	}
	for _, item := range identEnv {
		k, v, ok := strings.Cut(item, "=")
		if !ok || k == "" {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			if v != "" {
				extraPathParts = append(extraPathParts, v)
			}
			continue
		}
		env = append(env, item)
	}
	if len(extraPathParts) > 0 {
		// 保留宿主 PATH 并在最前叠加 agrctl 目录，避免 supervise 因 specEnv 含 PATH 而丢掉宿主 PATH。
		if hostPath := os.Getenv("PATH"); hostPath != "" {
			extraPathParts = append(extraPathParts, hostPath)
		}
		env = append(env, "PATH="+strings.Join(extraPathParts, string(os.PathListSeparator)))
	}

	env = append(env,
		"HOST=127.0.0.1",
		"PORT="+strconv.Itoa(port),
		"AGENTRE_APP_DATA="+appDataDir,
	)
	return env
}

func (m *Manager) reservePort(appID string, preferred int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	port, err := allocateLoopbackPort(preferred, func(p int) bool {
		owner, taken := m.reservedPorts[p]
		return taken && owner != appID
	})
	if err != nil {
		return 0, err
	}
	m.reservedPorts[port] = appID
	return port, nil
}

func (m *Manager) releasePortLocked(appID string, port int) {
	if owner, ok := m.reservedPorts[port]; ok && owner == appID {
		delete(m.reservedPorts, port)
	}
}

// shareable 读不到清单就不知道作者允不允许分享，按不允许处理。
func (e *appEntry) shareable() bool { return e.manifest != nil && e.manifest.Shareable }

func (m *Manager) snapshotLocked(entry *appEntry) App {
	entryPath := "/"
	var usesAgents, visitorAware bool
	panel := syncwire.DefaultAppPanel()
	var schema []pluginspec.ConfigField
	if entry.manifest != nil {
		if entry.manifest.Entry != "" {
			entryPath = entry.manifest.Entry
		}
		usesAgents = entry.manifest.UsesAgents
		visitorAware = entry.manifest.VisitorAware
		panel = cloneAppPanel(entry.manifest.Panel)
		schema = cloneConfigSchema(entry.manifest.Config)
	}

	var cfgCopy map[string]string
	if len(entry.rec.Config) > 0 {
		cfgCopy = maps.Clone(entry.rec.Config)
	}

	return App{
		ID:            entry.rec.ID,
		Name:          entry.rec.Name,
		Description:   entry.rec.Description,
		Icon:          sanitizeAppIconDataURI(entry.rec.Icon),
		Version:       entry.rec.Version,
		Kind:          pluginspec.AppKindProgram,
		Source:        entry.rec.Source,
		Dir:           entry.rec.Dir,
		DataDir:       m.appDataDir(entry.rec.ID),
		Managed:       entry.rec.Managed,
		Entry:         entryPath,
		Autostart:     entry.rec.Autostart,
		UsesAgents:    usesAgents,
		VisitorAware:  visitorAware,
		Panel:         panel,
		Shareable:     entry.shareable(),
		ConfigSchema:  schema,
		Config:        cfgCopy,
		SecretsSet:    slices.Clone(entry.secretsSet),
		MissingConfig: slices.Clone(entry.missingConfig),
		AgentAccess:   cloneAgentAccess(entry.rec.AgentAccess),
		State:         entry.state,
		Reason:        entry.reason,
		Detail:        entry.detail,
		Port:          entry.port,
		CreatedAt:     entry.rec.CreatedAt,
	}
}

func (m *Manager) appDataDir(appID string) string {
	return filepath.Join(m.dataDir, appID)
}

func (m *Manager) getOpLockLocked(appID string) *appOpLock {
	l, ok := m.opLocks[appID]
	if !ok {
		l = &appOpLock{}
		m.opLocks[appID] = l
	}
	return l
}

func (m *Manager) lockOp(appID string) func() {
	m.mu.Lock()
	l := m.getOpLockLocked(appID)
	m.mu.Unlock()
	l.mu.Lock()
	return l.mu.Unlock
}

// lockOpCancelStart 在获取单应用操作锁前先中断可能正在等待就绪的 Start，
// 避免 Stop/Restart/Delete 被最长 30 秒的 HTTP 启动探测阻塞。
func (m *Manager) lockOpCancelStart(appID string) func() {
	m.mu.Lock()
	l := m.getOpLockLocked(appID)
	l.cancelStartCount++
	if entry, ok := m.apps[appID]; ok && entry.attempt != nil && !entry.attempt.ready.Load() && entry.attempt.cancellableByStop {
		entry.attempt.cancel()
	}
	m.mu.Unlock()

	l.mu.Lock()

	m.mu.Lock()
	l.cancelStartCount--
	m.mu.Unlock()

	return l.mu.Unlock
}

// filterDeclaredConfig 只保留新清单中仍声明的非密钥配置键，丢弃已删除或改为 secret 的旧键。
func filterDeclaredConfig(fields []pluginspec.ConfigField, oldCfg map[string]string) map[string]string {
	if len(oldCfg) == 0 || len(fields) == 0 {
		return nil
	}
	declared := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if !f.Secret {
			declared[f.Key] = struct{}{}
		}
	}
	out := make(map[string]string, len(oldCfg))
	for k, v := range oldCfg {
		if _, ok := declared[k]; ok {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// reserveSiblingTempPath 在同级目录下生成一个唯一临时路径并移除占位目录，供 os.Rename 原子挪位。
func reserveSiblingTempPath(parentDir, pattern string) (string, error) {
	path, err := os.MkdirTemp(parentDir, pattern)
	if err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

// restoreDirSwap 将已替换的目录原子换回备份目录，并清理失败的新版本目录。
func restoreDirSwap(targetDir, backupDir, parentDir, appID string) {
	failedDir, err := reserveSiblingTempPath(parentDir, "."+appID+".failed-*")
	if err == nil {
		if renameErr := os.Rename(targetDir, failedDir); renameErr == nil {
			_ = os.Rename(backupDir, targetDir)
			_ = os.RemoveAll(failedDir)
			return
		}
	}
	_ = os.RemoveAll(targetDir)
	_ = os.Rename(backupDir, targetDir)
}

func (m *Manager) checkOpen() error {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	return nil
}

func (m *Manager) now() time.Time {
	if m.clock != nil {
		return m.clock.Now()
	}
	return time.Now()
}

func (m *Manager) revokeIdentity(appID string) {
	if m.identity != nil {
		m.identity.Revoke(appID)
	}
}

func (m *Manager) emitChange(app App) {
	if m.onChange != nil {
		m.onChange(app)
	}
}

func (m *Manager) emitGaveUp(app App) {
	if m.onGaveUp != nil {
		m.onGaveUp(app)
	}
}

func rejectSecretsInConfig(fields []pluginspec.ConfigField, cfg map[string]string) error {
	if len(cfg) == 0 || len(fields) == 0 {
		return nil
	}
	secretKeys := make(map[string]struct{})
	for _, f := range fields {
		if f.Secret {
			secretKeys[f.Key] = struct{}{}
		}
	}
	for k := range cfg {
		if _, isSecret := secretKeys[k]; isSecret {
			return fmt.Errorf("%w: %s", ErrSecretInConfig, k)
		}
	}
	return nil
}

func reasonFromSuperviseCause(cause supervise.Cause) Reason {
	switch cause {
	case supervise.CauseCommandNotFound:
		return ReasonCommandNotFound
	case supervise.CauseStartFailed:
		return ReasonStartFailed
	case supervise.CauseGaveUp:
		return ReasonGaveUp
	default:
		return ReasonExited
	}
}

func errorFromSuperviseState(s supervise.State) error {
	switch s.Cause {
	case supervise.CauseCommandNotFound:
		return fmt.Errorf("%w: %s", supervise.ErrCommandNotFound, s.Detail)
	case supervise.CauseGaveUp:
		return fmt.Errorf("%w: %s", ErrGaveUp, s.Detail)
	default:
		if s.Detail != "" {
			return errors.New(s.Detail)
		}
		return errors.New("apphost: process failed during startup")
	}
}

// resolveAppIconDataURI 把清单中声明的相对图标路径读取为不超过 64 KiB 的 data URI；
// 失败或空路径时返回空串，绝不把相对路径泄露到视图或线上消息。
func resolveAppIconDataURI(dir, rel string) string {
	if rel == "" {
		return ""
	}
	if pluginspec.IsValidIconDataURI(rel) {
		return rel
	}
	uri, err := pluginspec.LoadIconDataURI(dir, rel)
	if err != nil {
		return ""
	}
	return uri
}

func sanitizeAppIconDataURI(icon string) string {
	if pluginspec.IsValidIconDataURI(icon) {
		return icon
	}
	return ""
}
