package app_svc_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// ── 假仓储（纯内存，不触碰真实数据库） ──────────────────────────────────────

type memWebAppRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[int64]*app_entity.WebApp
}

func newMemWebAppRepo() *memWebAppRepo {
	return &memWebAppRepo{nextID: 1, rows: map[int64]*app_entity.WebApp{}}
}

func (r *memWebAppRepo) Create(_ context.Context, w *app_entity.WebApp) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *w
	cp.ID = r.nextID
	r.nextID++
	if cp.Status == 0 {
		cp.Status = consts.ACTIVE
	}
	cp.EnsureSyncID()
	for _, existing := range r.rows {
		if existing.SyncID != "" && existing.SyncID == cp.SyncID {
			return fmt.Errorf("UNIQUE constraint failed: web_apps.sync_id (%s)", cp.SyncID)
		}
	}
	now := time.Now().UnixMilli()
	if cp.Createtime == 0 {
		cp.Createtime = now
	}
	cp.Updatetime = now
	r.rows[cp.ID] = &cp
	*w = cp
	return nil
}

func (r *memWebAppRepo) Update(_ context.Context, w *app_entity.WebApp) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *w
	cp.Updatetime = time.Now().UnixMilli()
	r.rows[cp.ID] = &cp
	*w = cp
	return nil
}

func (r *memWebAppRepo) Find(_ context.Context, id int64) (*app_entity.WebApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row, ok := r.rows[id]; ok && row.Status == consts.ACTIVE {
		cp := *row
		return &cp, nil
	}
	return nil, nil
}

func (r *memWebAppRepo) FindBySyncID(_ context.Context, syncID string) (*app_entity.WebApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.SyncID == syncID && row.Status == consts.ACTIVE {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memWebAppRepo) FindBySyncIDIncludeDeleted(_ context.Context, syncID string) (*app_entity.WebApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.SyncID == syncID {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memWebAppRepo) List(_ context.Context) ([]*app_entity.WebApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*app_entity.WebApp, 0, len(r.rows))
	for _, row := range r.rows {
		if row.Status == consts.ACTIVE {
			cp := *row
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *memWebAppRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row, ok := r.rows[id]; ok {
		row.Status = consts.DELETE
	}
	return nil
}

type memDeviceAppRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[string]*app_entity.DeviceApp
}

func newMemDeviceAppRepo() *memDeviceAppRepo {
	return &memDeviceAppRepo{nextID: 1, rows: map[string]*app_entity.DeviceApp{}}
}

func (r *memDeviceAppRepo) Create(_ context.Context, d *app_entity.DeviceApp) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *d
	cp.ID = r.nextID
	r.nextID++
	r.rows[cp.AppID] = &cp
	*d = cp
	return nil
}

func (r *memDeviceAppRepo) Update(_ context.Context, d *app_entity.DeviceApp) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *d
	r.rows[cp.AppID] = &cp
	return nil
}

func (r *memDeviceAppRepo) Find(_ context.Context, id int64) (*app_entity.DeviceApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.ID == id {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memDeviceAppRepo) FindByAppID(_ context.Context, appID string) (*app_entity.DeviceApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if row, ok := r.rows[appID]; ok {
		cp := *row
		return &cp, nil
	}
	return nil, nil
}

func (r *memDeviceAppRepo) List(_ context.Context) ([]*app_entity.DeviceApp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*app_entity.DeviceApp, 0, len(r.rows))
	for _, row := range r.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memDeviceAppRepo) Delete(_ context.Context, appID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rows, appID)
	return nil
}

type memAppSessionRepo struct {
	mu   sync.Mutex
	rows []*app_entity.AppSession
}

func newMemAppSessionRepo() *memAppSessionRepo { return &memAppSessionRepo{} }

func (r *memAppSessionRepo) Record(_ context.Context, s *app_entity.AppSession) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ex := range r.rows {
		if ex.ConversationID == s.ConversationID && ex.SubjectKind == s.SubjectKind && ex.SubjectID == s.SubjectID && ex.Kind == s.Kind {
			return nil
		}
	}
	cp := *s
	if cp.CreatedAt == 0 {
		cp.CreatedAt = time.Now().UnixMilli()
	}
	r.rows = append(r.rows, &cp)
	return nil
}

func (r *memAppSessionRepo) Has(_ context.Context, convID, kind, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ex := range r.rows {
		if ex.ConversationID == convID && ex.SubjectKind == kind && ex.SubjectID == id {
			return true, nil
		}
	}
	return false, nil
}

func (r *memAppSessionRepo) CountRunningBySubject(_ context.Context, kind, id string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for _, ex := range r.rows {
		if ex.SubjectKind == kind && ex.SubjectID == id && ex.Kind == app_entity.SessionKindStarted {
			n++
		}
	}
	return n, nil
}

func (r *memAppSessionRepo) ListBySubject(_ context.Context, kind, id string) ([]*app_entity.AppSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*app_entity.AppSession
	for _, ex := range r.rows {
		if ex.SubjectKind == kind && ex.SubjectID == id {
			cp := *ex
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *memAppSessionRepo) ListStartedByConversations(ctx context.Context, conversationIDs []string) (map[string]*app_entity.AppSession, error) {
	out := make(map[string]*app_entity.AppSession)
	for _, cid := range conversationIDs {
		rows, err := r.ListByConversation(ctx, cid)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Kind == app_entity.SessionKindStarted {
				out[cid] = row
				break
			}
		}
	}
	return out, nil
}

func (r *memAppSessionRepo) ListByConversation(_ context.Context, convID string) ([]*app_entity.AppSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*app_entity.AppSession
	for _, ex := range r.rows {
		if ex.ConversationID == convID {
			cp := *ex
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *memAppSessionRepo) DeleteBySubject(_ context.Context, kind, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var kept []*app_entity.AppSession
	for _, ex := range r.rows {
		if ex.SubjectKind != kind || ex.SubjectID != id {
			kept = append(kept, ex)
		}
	}
	r.rows = kept
	return nil
}

func (r *memAppSessionRepo) DeleteByConversation(_ context.Context, convID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var kept []*app_entity.AppSession
	for _, ex := range r.rows {
		if ex.ConversationID != convID {
			kept = append(kept, ex)
		}
	}
	r.rows = kept
	return nil
}

type fakeSyncNotify struct {
	mu      sync.Mutex
	creates []string
	updates []string
	deletes []string
}

func (f *fakeSyncNotify) NotifyCreate(_ context.Context, kind string, _ int64, meta syncmeta_entity.SyncMeta) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, kind+":"+meta.SyncID)
}
func (f *fakeSyncNotify) NotifyUpdate(_ context.Context, kind string, _ int64, meta syncmeta_entity.SyncMeta) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, kind+":"+meta.SyncID)
}
func (f *fakeSyncNotify) NotifyDelete(_ context.Context, kind string, _ int64, meta syncmeta_entity.SyncMeta) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, kind+":"+meta.SyncID)
}
func (f *fakeSyncNotify) NotifyConfigChanged(...string) {}

type stubRemoteDevices struct {
	selfFP  devicefp.Carrier
	devices []*app_svc.RemoteDeviceSummary
}

func (s stubRemoteDevices) DeviceFingerprint() (devicefp.Carrier, error) { return s.selfFP, nil }
func (s stubRemoteDevices) List(context.Context) ([]*app_svc.RemoteDeviceSummary, error) {
	return s.devices, nil
}

type stubAccountDevices struct {
	devices []app_svc.AccountDeviceSummary
}

func (s stubAccountDevices) ListDevices(context.Context) ([]app_svc.AccountDeviceSummary, error) {
	return s.devices, nil
}

type stubDeviceFacts struct {
	views []*device_facts_svc.DeviceFactsView
}

func (s stubDeviceFacts) List(context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	return s.views, nil
}

type stubSessionLookup struct {
	byConv map[string]*chat_entity.Session
}

func (s stubSessionLookup) FindByConversationID(_ context.Context, convID string) (*chat_entity.Session, error) {
	if s.byConv == nil {
		return nil, nil
	}
	return s.byConv[convID], nil
}

type stubAgentLookup struct {
	agents []*agent_entity.Agent
}

func (s stubAgentLookup) List(context.Context) ([]*agent_entity.Agent, error) { return s.agents, nil }

func newTestAppService(t *testing.T, deps app_svc.Deps) *app_svc.Service {
	t.Helper()
	if deps.DataDir == "" {
		deps.DataDir = t.TempDir()
	}
	if deps.WebApps == nil {
		deps.WebApps = newMemWebAppRepo()
	}
	if deps.DeviceApps == nil {
		deps.DeviceApps = newMemDeviceAppRepo()
	}
	if deps.AppSessions == nil {
		deps.AppSessions = newMemAppSessionRepo()
	}
	if deps.PortForwards == nil {
		deps.PortForwards = newMemPortForwardRepo()
	}
	if deps.Keychain == nil {
		deps.Keychain = keychain.NewMemory()
	}
	if deps.RemoteDevices == nil {
		deps.RemoteDevices = stubRemoteDevices{selfFP: "sha256:self-desktop"}
	}
	if deps.Hostname == nil {
		deps.Hostname = func() (string, error) { return "my-macbook", nil }
	}
	if deps.SyncNotify == nil {
		deps.SyncNotify = &fakeSyncNotify{}
	}
	svc, err := app_svc.New(context.Background(), deps)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	return svc
}

// appOwnURL 是应用自己监听的地址,只用来证明进程活着。
func appOwnURL(t *testing.T, svc *app_svc.Service, id string) string {
	t.Helper()
	running, ok := svc.RunningApp(id)
	require.True(t, ok)
	return fmt.Sprintf("http://127.0.0.1:%d/", running.Port)
}

// ── 真实子进程测试辅助（通过 TestHelperAppProcess 充当轻量 HTTP 应用） ────

func TestHelperAppProcess(t *testing.T) {
	mode := os.Getenv("AGENTRE_TEST_APP_MODE")
	if mode == "" {
		return
	}
	if pidFile := os.Getenv("AGENTRE_TEST_APP_PIDFILE"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // G703: 测试子进程自用临时 PID 文件
	}
	if mode == "crash" {
		os.Exit(1)
	}
	port := os.Getenv("PORT")
	if port == "" {
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(3)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok:" + mode))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	_ = srv.Serve(ln)
	os.Exit(0)
}

func writeHelperProgramAppDir(t *testing.T, id, name, mode string, autostart bool, pidFile string) string {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	var script string
	if mode == "crash" {
		// 立即以非零码退出，避免在 -race 下连续拉起 4 次大型测试二进制触发 StartTimeout 竞态。
		script = "#!/bin/sh\nexit 1\n"
	} else {
		// 用 sh 包装传递环境变量，确保子进程是当前测试二进制并由 supervise 进程组管理。
		script = fmt.Sprintf("#!/bin/sh\nexport AGENTRE_TEST_APP_MODE=%q\nexport AGENTRE_TEST_APP_PIDFILE=%q\nexec %q -test.run=^TestHelperAppProcess$\n", mode, pidFile, bin)
	}
	scriptPath := filepath.Join(dir, "run.sh")
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o755))

	manifest := map[string]any{
		"id":           id,
		"name":         name,
		"description":  "helper app",
		"version":      "1.0.0",
		"kind":         "program",
		"run":          []string{"/bin/sh", scriptPath},
		"entry":        "/",
		"autostart":    autostart,
		"usesAgents":   true,
		"visitorAware": false,
	}
	raw, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.json"), raw, 0o644))
	return dir
}

func writeWebAppDir(t *testing.T, id, name, htmlContent string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte(htmlContent), 0o644))
	manifest := map[string]any{
		"id":      id,
		"name":    name,
		"version": "1.0.0",
		"kind":    "web",
		"html":    "index.html",
	}
	raw, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.json"), raw, 0o644))
	return dir
}

// ── 1. 网页应用 CRUD + 未登录可用 + 1 MiB 守卫 + kind=web 目录登记 ───────────

func TestWebAppCRUD_SizeGuardAndDirectoryRegistration(t *testing.T) {
	ctx := context.Background()
	syncNotify := &fakeSyncNotify{}
	var changedCount atomic.Int32
	svc := newTestAppService(t, app_svc.Deps{
		SyncNotify:  syncNotify,
		EmitChanged: func() { changedCount.Add(1) },
	})

	// 超过 1 MiB 拒绝并返回稳定原因码。
	_, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{
		Name: "TooBig",
		HTML: strings.Repeat("a", syncwire.MaxWebAppHTMLBytes+1),
	})
	require.Error(t, err)
	assert.Equal(t, app_svc.ReasonWebAppTooLarge, app_svc.ReasonCodeOf(err))

	// 未登录也正常创建、更新、列举、删除并通知同步。
	created, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{
		Name: "Budget", HTML: "<h1>v1</h1>", OriginConversationID: "conv-1",
	})
	require.NoError(t, err)
	assert.Equal(t, "web", created.Kind)
	assert.Equal(t, "running", created.State)
	assert.Equal(t, "<h1>v1</h1>", created.HTML)
	assert.Equal(t, "conv-1", created.Source.OriginConversationID)

	updated, err := svc.UpdateWebApp(ctx, created.ID, app_svc.UpdateWebAppInput{HTML: strPtr("<h1>v2</h1>")})
	require.NoError(t, err)
	assert.Equal(t, "<h1>v2</h1>", updated.HTML)

	// 登记 kind=web 目录：首次创建，二次登记就地更新同一条。
	webDir := writeWebAppDir(t, "mini-calc", "Mini Calc", "<div>1</div>")
	reg1, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, "web", reg1.Kind)
	assert.Equal(t, "mini-calc", reg1.ID)
	assert.Equal(t, "<div>1</div>", reg1.HTML)

	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<div>2</div>"), 0o644))
	reg2, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: webDir})
	require.NoError(t, err)
	assert.Equal(t, reg1.ID, reg2.ID)
	assert.Equal(t, "<div>2</div>", reg2.HTML)

	// 删除网页应用。
	require.NoError(t, svc.DeleteApp(ctx, created.ID, ""))
	got, err := svc.GetApp(ctx, created.ID, "")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.Greater(t, changedCount.Load(), int32(0))
}

// ── 2. 真实子进程：启动、打开本机地址、开机自启不阻塞、退出不留子进程 ────────

func TestProgramApp_RealChildProcessAutostartAndCleanShutdown(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	deviceApps := newMemDeviceAppRepo()
	pidFile := filepath.Join(t.TempDir(), "app.pid")
	appDir := writeHelperProgramAppDir(t, "live-tool", "Live Tool", "serve", true, pidFile)

	// 第一次安装并运行，再停止以模拟已登记的开机自启应用。
	svc1, err := app_svc.New(ctx, app_svc.Deps{
		DataDir:       dataDir,
		DeviceApps:    deviceApps,
		WebApps:       newMemWebAppRepo(),
		AppSessions:   newMemAppSessionRepo(),
		PortForwards:  newMemPortForwardRepo(),
		Keychain:      keychain.NewMemory(),
		RemoteDevices: stubRemoteDevices{selfFP: "sha256:self"},
		Hostname:      func() (string, error) { return "workstation", nil },
	})
	require.NoError(t, err)

	installed, err := svc1.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)
	assert.Equal(t, "running", installed.State)
	assert.Equal(t, "workstation", installed.DeviceName)

	resp, err := http.Get(appOwnURL(t, svc1, "live-tool"))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.NoError(t, svc1.Close(ctx))

	// 模拟重启：新实例 Start(ctx) 必须立即返回不阻塞，并在后台把 autostart=true 的应用拉起来。
	_ = os.Remove(pidFile)
	svc2, err := app_svc.New(ctx, app_svc.Deps{
		DataDir:       dataDir,
		DeviceApps:    deviceApps,
		WebApps:       newMemWebAppRepo(),
		AppSessions:   newMemAppSessionRepo(),
		PortForwards:  newMemPortForwardRepo(),
		Keychain:      keychain.NewMemory(),
		RemoteDevices: stubRemoteDevices{selfFP: "sha256:self"},
		Hostname:      func() (string, error) { return "workstation", nil },
	})
	require.NoError(t, err)

	startAt := time.Now()
	svc2.Start(ctx)
	assert.Less(t, time.Since(startAt), 200*time.Millisecond, "Start(ctx) 开机自启绝不能阻塞调用方")

	require.Eventually(t, func() bool {
		v, gerr := svc2.GetApp(ctx, "live-tool", "sha256:self")
		return gerr == nil && v != nil && v.State == "running"
	}, 5*time.Second, 50*time.Millisecond, "后台 autostart 应拉起应用")

	rawPID, err := os.ReadFile(pidFile) //nolint:gosec // G304: 测试临时目录 PID 文件
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	require.NoError(t, err)
	require.Greater(t, pid, 0)

	// 退出清理必须杀掉子进程，不留孤儿进程。
	require.NoError(t, svc2.Close(ctx))
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) != nil
	}, 3*time.Second, 30*time.Millisecond, "Close 后真实子进程必须已退出，不能残留")
}

// ── 3. 应用连续崩溃放弃重启 → 通过 pluginevents 发布 app.stopped ─────────────

func TestProgramApp_GaveUpPublishesAppStoppedEvent(t *testing.T) {
	ctx := context.Background()
	var (
		evMu      sync.Mutex
		delivered []pluginevents.Event
	)
	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "sha256:self",
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{{
				PluginSyncID:      "plg-notify",
				Kinds:             map[string]bool{pluginevents.KindAppStopped: true},
				DeviceFingerprint: "sha256:self",
			}}
		},
		LocalDeliver: func(_ context.Context, _ string, events []pluginevents.Event) ([]string, error) {
			evMu.Lock()
			delivered = append(delivered, events...)
			evMu.Unlock()
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})
	defer pub.Close()

	crashDir := writeHelperProgramAppDir(t, "crashy", "Crashy App", "crash", false, "")
	svc := newTestAppService(t, app_svc.Deps{
		Events:       pub,
		StartTimeout: 5 * time.Second,
		Backoff:      func(int) time.Duration { return 5 * time.Millisecond },
	})

	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: crashDir})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		for _, ev := range delivered {
			if ev.Kind == pluginevents.KindAppStopped && ev.App != nil && ev.App.ID == "crashy" {
				return true
			}
		}
		return false
	}, 5*time.Second, 30*time.Millisecond, "应用 4 次崩溃停止重启后必须通过 pluginevents 发出 app.stopped 事件")
}

// ── 4. 多设备聚合列表 + 远端控制 + 远端端口转发打开 ──────────────────────────

func TestAggregatedListAndRemoteOperations(t *testing.T) {
	ctx := context.Background()

	// 远端假设备上的 apphost.Manager + pluginrpc.Handlers。
	remoteDir := writeHelperProgramAppDir(t, "remote-board", "Remote Board", "serve", false, "")
	remoteMgr, err := apphost.New(ctx, apphost.Config{
		Records: newInMemHostRecords(),
		Secrets: app_svc.NewKeychainSecretStore(keychain.NewMemory(), t.TempDir()),
		Mapper:  portforward.NewAppMapper(newMemPortForwardRepo()),
		AppsDir: filepath.Join(t.TempDir(), "apps"),
		DataDir: filepath.Join(t.TempDir(), "data"),
	})
	require.NoError(t, err)
	defer func() { _ = remoteMgr.Close(ctx) }()
	_, err = remoteMgr.Install(ctx, apphost.InstallRequest{Dir: remoteDir, Source: "directory", Managed: false})
	require.NoError(t, err)

	remoteHandlers := &pluginrpc.Handlers{
		DeviceFingerprint: "sha256:remote-online",
		Apps:              remoteMgr,
		Store:             pluginstore.New(t.TempDir()),
	}
	dialer := newInProcAppDialer(t, "sha256:remote-online", remoteHandlers)

	forwarder := &fakeForwarder{}
	svc := newTestAppService(t, app_svc.Deps{
		Dialer: dialer,
		RemoteDevices: stubRemoteDevices{
			selfFP: "sha256:self",
			devices: []*app_svc.RemoteDeviceSummary{
				{ID: 7, Name: "Office Box", DaemonFingerprint: "sha256:remote-online", Online: false},
			},
		},
		// 账号设备清单显示 remote-online 在线（即使直连未在线），remote-offline 离线。
		AccountDevices: stubAccountDevices{
			devices: []app_svc.AccountDeviceSummary{
				{Fingerprint: "sha256:self", Name: "my-macbook", Kind: "desktop", Online: true, IsThisDevice: true},
				{Fingerprint: "sha256:remote-online", Name: "Office Box", Kind: "agentred", Online: true},
				{Fingerprint: "sha256:remote-offline", Name: "Home Server", Kind: "agentred", Online: false},
			},
		},
		DeviceFacts: stubDeviceFacts{
			views: []*device_facts_svc.DeviceFactsView{
				{
					Fingerprint: "sha256:remote-online",
					Name:        "Office Box",
					Kind:        "agentred",
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{{
							ID: "remote-board", Name: "Remote Board", Kind: "program", State: "running", Entry: "/ui",
						}},
					},
				},
				{
					Fingerprint: "sha256:remote-offline",
					Name:        "Home Server",
					Kind:        "agentred",
					Facts: &syncwire.DeviceFactsReport{
						Apps: []syncwire.DeviceApp{{
							ID: "offline-app", Name: "Offline App", Kind: "program", State: "running", Entry: "/",
						}},
					},
				},
			},
		},
		Forwarder: forwarder,
	})

	// 聚合列表含在线远端应用（在线态来自账号设备清单）与离线设备应用。
	list, err := svc.ListApps(ctx)
	require.NoError(t, err)
	byKey := map[string]app_svc.AppView{}
	for _, a := range list {
		byKey[a.DeviceFingerprint+"/"+a.ID] = a
	}
	onlineApp := byKey["sha256:remote-online/remote-board"]
	assert.Equal(t, "Remote Board", onlineApp.Name)
	assert.True(t, onlineApp.DeviceOnline, "在线态应综合账号设备清单")

	offlineApp := byKey["sha256:remote-offline/offline-app"]
	assert.Equal(t, "Offline App", offlineApp.Name)
	assert.False(t, offlineApp.DeviceOnline, "离线设备的应用仍应列出并标为离线")

	// 打开远端应用：调 APP_OPEN 取映射号，再走桌面端既有端口转发打开路径。
	opened, err := svc.OpenApp(ctx, "remote-board", "sha256:remote-online", app_svc.OpenModeEmbed)
	require.NoError(t, err)
	assert.Equal(t, "http://app-x.localhost:20001/__agentre/open?ticket=t", opened.URL)
	require.Len(t, forwarder.opened, 1)
	assert.Greater(t, forwarder.opened[0].MappingID, int64(0))
	assert.Equal(t, app_svc.AppForward{
		AppID: "remote-board", DeviceFingerprint: "sha256:remote-online", RemoteDeviceID: 7,
		MappingID: forwarder.opened[0].MappingID, Path: "/", Embedded: true,
	}, forwarder.opened[0])
	forwarder.takeClosed()

	// 远端控制（停止再启动）与日志读取。
	stopped, err := svc.ControlApp(ctx, "remote-board", "sha256:remote-online", "stop")
	require.NoError(t, err)
	assert.Equal(t, "stopped", stopped.State)
	assert.Equal(t, []string{"sha256:remote-online/remote-board"}, forwarder.takeClosed(), "停掉远端应用要关掉它在本机的入口")

	_, err = svc.GetAppLog(ctx, "remote-board", "sha256:remote-online")
	require.NoError(t, err)
}

// ── 5. 应用授权使用 agent 弹窗事件、回答、冷却与会话列表 ─────────────────────

func TestAppAgentAccessRequest_PromptAnswerCooldownAndSessions(t *testing.T) {
	ctx := context.Background()
	appDir := writeHelperProgramAppDir(t, "agent-caller", "Agent Caller", "serve", false, "")
	appSessions := newMemAppSessionRepo()
	require.NoError(t, appSessions.Record(ctx, &app_entity.AppSession{
		ConversationID: "conv-app-1",
		SubjectKind:    app_entity.SubjectKindApp,
		SubjectID:      "agent-caller",
		Kind:           app_entity.SessionKindStarted,
	}))

	promptCh := make(chan app_svc.AppAgentAccessPrompt, 2)
	svc := newTestAppService(t, app_svc.Deps{
		AppSessions: appSessions,
		Sessions: stubSessionLookup{
			byConv: map[string]*chat_entity.Session{
				"conv-app-1": {ID: 1, ConversationID: "conv-app-1", Title: "Check status", AgentID: 9, AgentStatus: "idle", Updatetime: 12345},
			},
		},
		Agents: stubAgentLookup{
			agents: []*agent_entity.Agent{{ID: 9, Name: "Ops", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-ops"}}},
		},
		EmitAccessPrompt: func(p app_svc.AppAgentAccessPrompt) { promptCh <- p },
	})

	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)

	// 首次请求触发弹窗事件并阻塞等待回答。
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.RequestAppAccess(ctx, "agent-caller")
	}()

	select {
	case prompt := <-promptCh:
		assert.Equal(t, "agent-caller", prompt.AppID)
		assert.Equal(t, "Agent Caller", prompt.AppName)
	case <-time.After(2 * time.Second):
		t.Fatal("未收到应用使用 agent 授权弹窗事件")
	}

	pending := svc.PendingAgentAccessRequests(ctx)
	require.Len(t, pending, 1)

	// 用户允许并勾选 ag-ops。
	answered, err := svc.AnswerAgentAccess(ctx, "agent-caller", "", true, []string{"ag-ops"})
	require.NoError(t, err)
	assert.True(t, answered.AgentAccess.Enabled)
	assert.Equal(t, []string{"ag-ops"}, answered.AgentAccess.AgentSyncIDs)
	require.NoError(t, <-errCh)

	// 列举该应用发起过的会话。
	sessions, err := svc.ListAppSessions(ctx, "agent-caller", "")
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	assert.Equal(t, "conv-app-1", sessions[0].ConversationID)
	assert.Equal(t, int64(1), sessions[0].SessionID)
	assert.Equal(t, "Ops", sessions[0].AgentName)
	assert.Equal(t, "ag-ops", sessions[0].AgentSyncID)
}

type stubAppSessionLister struct {
	sessions []pluginrpc.AppStartedSession
	calledID string
}

func (s *stubAppSessionLister) ListAppSessions(_ context.Context, appID string) ([]pluginrpc.AppStartedSession, error) {
	s.calledID = appID
	return s.sessions, nil
}

// Given 桌面端查看远端设备上的应用（在线、离线、旧版不支持）、以及作为被调端接收入站 APP_SESSIONS，
// When  调用 ListAppSessions 或 InboundAppPort().Sessions，
// Then  远端走 RPC 而非读本机表；离线返 ErrDeviceOffline；旧版返 CodeMethodNotFound；入站复用本机会话查询。
func TestAppSessions_RemoteRoutingAndInboundReuse(t *testing.T) {
	ctx := context.Background()

	// 1. 远端在线设备通过 APP_SESSIONS 返回会话，不读桌面端本地表。
	lister := &stubAppSessionLister{
		sessions: []pluginrpc.AppStartedSession{
			{
				ConversationID: "conv-remote-1",
				Title:          "Remote status check",
				AgentSyncID:    "ag-ops",
				AgentName:      "Ops",
				State:          "running",
				CreatedAt:      1700000123000,
			},
		},
	}
	remoteHandlers := &pluginrpc.Handlers{
		AppSessionLister: lister,
	}
	localSessions := newMemAppSessionRepo()
	require.NoError(t, localSessions.Record(ctx, &app_entity.AppSession{
		ConversationID: "conv-local-only",
		SubjectKind:    app_entity.SubjectKindApp,
		SubjectID:      "status-panel",
		Kind:           app_entity.SessionKindStarted,
		CreatedAt:      1700000000000,
	}))

	svc := newTestAppService(t, app_svc.Deps{
		AppSessions: localSessions,
		Sessions: stubSessionLookup{
			byConv: map[string]*chat_entity.Session{
				"conv-local-only": {ID: 7, ConversationID: "conv-local-only", Title: "Local run", AgentID: 9, AgentStatus: "idle", Updatetime: 1700000000000},
			},
		},
		Agents: stubAgentLookup{
			agents: []*agent_entity.Agent{{ID: 9, Name: "LocalOps", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-local"}}},
		},
		Dialer: newInProcAppDialer(t, "sha256:remote-online", remoteHandlers),
		AccountDevices: stubAccountDevices{devices: []app_svc.AccountDeviceSummary{
			{Fingerprint: "sha256:self", Name: "my-macbook", Kind: "desktop", Online: true, IsThisDevice: true},
			{Fingerprint: "sha256:remote-online", Name: "Build Box", Kind: "agentred", Online: true},
			{Fingerprint: "sha256:remote-offline", Name: "Sleeping Box", Kind: "agentred", Online: false},
		}},
	})

	gotRemote, err := svc.ListAppSessions(ctx, "status-panel", "sha256:remote-online")
	require.NoError(t, err)
	assert.Equal(t, "status-panel", lister.calledID)
	require.Len(t, gotRemote, 1)
	assert.Equal(t, "conv-remote-1", gotRemote[0].ConversationID)
	assert.Equal(t, "Remote status check", gotRemote[0].Title)
	assert.Equal(t, "ag-ops", gotRemote[0].AgentSyncID)
	assert.Equal(t, "Ops", gotRemote[0].AgentName)
	assert.Equal(t, "running", gotRemote[0].State)
	assert.Equal(t, int64(1700000123000), gotRemote[0].UpdatedAt)

	// 2. 远端设备离线 -> 返回 ErrDeviceOffline。
	_, err = svc.ListAppSessions(ctx, "status-panel", "sha256:remote-offline")
	require.ErrorIs(t, err, app_svc.ErrDeviceOffline)

	// 3. 远端旧版本未实现 APP_SESSIONS -> 返回编码错误 CodeMethodNotFound。
	oldHandlers := &pluginrpc.Handlers{}
	svcOld := newTestAppService(t, app_svc.Deps{
		Dialer: newInProcAppDialer(t, "sha256:remote-old", oldHandlers),
		AccountDevices: stubAccountDevices{devices: []app_svc.AccountDeviceSummary{
			{Fingerprint: "sha256:self", Name: "my-macbook", Kind: "desktop", Online: true, IsThisDevice: true},
			{Fingerprint: "sha256:remote-old", Name: "Old Box", Kind: "agentred", Online: true},
		}},
	})
	_, err = svcOld.ListAppSessions(ctx, "status-panel", "sha256:remote-old")
	require.Error(t, err)
	assert.Equal(t, int32(rpcerror.CodeMethodNotFound), pluginrpc.CodeOf(err))

	// 4. 桌面端作为被调端，入站 APP_SESSIONS 复用本机 ListAppSessions。
	inboundResp, err := svc.InboundAppPort().Sessions(ctx, &agentrewire.AppSessionsRequest{AppId: "status-panel"})
	require.NoError(t, err)
	require.Len(t, inboundResp.Sessions, 1)
	assert.Equal(t, "conv-local-only", inboundResp.Sessions[0].ConversationId)
	assert.Equal(t, "Local run", inboundResp.Sessions[0].Title)
	assert.Equal(t, "ag-local", inboundResp.Sessions[0].AgentSyncId)
	assert.Equal(t, "LocalOps", inboundResp.Sessions[0].AgentName)
	assert.Equal(t, "done", inboundResp.Sessions[0].State)
}

func TestAppAgentAccessRequest_DenyEnforces24hCooldownWithoutReprompt(t *testing.T) {
	ctx := context.Background()
	appDir := writeHelperProgramAppDir(t, "deny-app", "Deny App", "serve", false, "")
	var promptCount atomic.Int32
	promptCh := make(chan struct{}, 4)

	svc := newTestAppService(t, app_svc.Deps{
		EmitAccessPrompt: func(app_svc.AppAgentAccessPrompt) {
			promptCount.Add(1)
			promptCh <- struct{}{}
		},
	})
	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)

	errCh := make(chan error, 1)
	go func() { errCh <- svc.RequestAppAccess(ctx, "deny-app") }()
	<-promptCh

	_, err = svc.AnswerAgentAccess(ctx, "deny-app", "", false, nil)
	require.NoError(t, err)
	require.Error(t, <-errCh)

	// 拒绝后 24 小时内再次请求直接失败，不再弹窗。
	err = svc.RequestAppAccess(ctx, "deny-app")
	require.Error(t, err)
	assert.Equal(t, int32(1), promptCount.Load(), "冷却期内不得再次弹出授权窗口")
}

func TestUpgradeApp_KeepsOldVersionRunningWhenDownloadFailsAndUpgradesOnSuccess(t *testing.T) {
	ctx := context.Background()
	v1Dir := writeHelperProgramAppDir(t, "upg-app", "Upgrade App", "v1", false, "")
	v2Dir := writeHelperProgramAppDir(t, "upg-app", "Upgrade App v2", "v2", false, "")

	svc := newTestAppService(t, app_svc.Deps{})
	_, err := svc.InstallFromMarket(ctx, app_svc.InstallMarketAppInput{
		AppID: "upg-app",
		Kind:  "program",
		Source: pluginstore.Source{
			ID:   "upg-app",
			Kind: pluginstore.KindApp,
			Type: pluginstore.SourceTypeDirectory,
			Path: v1Dir,
		},
	})
	require.NoError(t, err)

	v1URL := appOwnURL(t, svc, "upg-app")

	// 新版下载失败时，旧版本仍保持 running 并继续响应。
	_, err = svc.UpgradeApp(ctx, "upg-app", pluginstore.Source{
		ID:   "upg-app",
		Kind: pluginstore.KindApp,
		Type: pluginstore.SourceTypeDirectory,
		Path: filepath.Join(t.TempDir(), "does-not-exist"),
	})
	require.Error(t, err)

	resp, err := http.Get(v1URL) //nolint:gosec // G107: 测试自有本机端口
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "新版下载失败期间旧版本必须保持运行")

	// 新版下载成功后原子升级到 v2。
	upgraded, err := svc.UpgradeApp(ctx, "upg-app", pluginstore.Source{
		ID:   "upg-app",
		Kind: pluginstore.KindApp,
		Type: pluginstore.SourceTypeDirectory,
		Path: v2Dir,
	})
	require.NoError(t, err)
	assert.Equal(t, "Upgrade App v2", upgraded.Name)
	assert.Equal(t, "running", upgraded.State)
}

// ── 6. 设备情况上报截断（契约 §3：按 UTF-8 字符边界截断、超 8 KiB 省略图标、上限 100）──

func TestDeviceFactsApps_EnforcesContractSection3LimitsOnRuneBoundary(t *testing.T) {
	ctx := context.Background()
	longChinese := strings.Repeat("中", 500) // 1500 字节，多字节 UTF-8
	oversizeIcon := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 7000)))
	exactIcon := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("y", 6123))) // 26 + 8164 = 8190 <= 8192

	deviceApps := newMemDeviceAppRepo()
	for i := 0; i < 105; i++ {
		name := fmt.Sprintf("app-%03d", i)
		icon := exactIcon
		if i == 0 {
			name = longChinese
			icon = oversizeIcon
		}
		require.NoError(t, deviceApps.Create(ctx, &app_entity.DeviceApp{
			AppID: fmt.Sprintf("app-%03d", i),
			Name:  name,
			Icon:  icon,
			Kind:  syncwire.AppKindProgram,
			Dir:   filepath.Join(t.TempDir(), "missing-manifest-"+strconv.Itoa(i)),
		}))
	}

	svc := newTestAppService(t, app_svc.Deps{DeviceApps: deviceApps})
	facts := svc.DeviceFactsApps(ctx)
	require.Len(t, facts, 100, "应用上报条数上限 100")

	var found0, found1 bool
	for _, f := range facts {
		assert.LessOrEqual(t, len(f.Name), 256)
		assert.True(t, utf8.ValidString(f.Name), "Name 截断必须落在 UTF-8 字符边界")
		assert.LessOrEqual(t, len(f.Reason), 1024)
		assert.True(t, utf8.ValidString(f.Reason), "Reason 截断必须落在 UTF-8 字符边界")
		assert.LessOrEqual(t, len(f.Icon), 8192)
		assert.Equal(t, syncwire.DefaultAppPanel(), f.Panel)
		assert.False(t, f.Shareable, "读不到清单就不知道作者允不允许分享")
		if f.ID == "app-000" {
			found0 = true
			assert.Empty(t, f.Icon, "超过 8 KiB 的图标必须整体省略")
		}
		if f.ID == "app-001" {
			found1 = true
			assert.Equal(t, exactIcon, f.Icon, "恰好 8 KiB 的图标应保留")
		}
	}
	assert.True(t, found0)
	assert.True(t, found1)
}

// ── 7. CtlAppGateway：支持 kind=web 目录，升级时旧版保持运行，且 plugin_svc 清扫不误删应用 ──

func TestCtlAppGateway_WebDirAndPluginSweepIsolation(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	svc := newTestAppService(t, app_svc.Deps{DataDir: dataDir})

	webDir := writeWebAppDir(t, "ctl-web", "CTL Web", "<p>hello</p>")
	gw := svc.CtlAppGateway()
	got, err := gw.Install(ctx, apphost.InstallRequest{Dir: webDir, Source: "directory", Managed: false})
	require.NoError(t, err)
	assert.Equal(t, "web", got.Kind)
	assert.Equal(t, "ctl-web", got.ID)

	// 验证在相同 dataDir 下 plugin_svc 执行 ApplyFromRepo 清扫时不会删掉已安装应用的文件。
	appDir := writeHelperProgramAppDir(t, "keep-me", "Keep Me", "serve", false, "")
	_, err = svc.InstallFromMarket(ctx, app_svc.InstallMarketAppInput{
		AppID: "keep-me",
		Kind:  "program",
		Source: pluginstore.Source{
			ID:   "keep-me",
			Kind: pluginstore.KindApp,
			Type: pluginstore.SourceTypeDirectory,
			Path: appDir,
		},
	})
	require.NoError(t, err)

	installedDir := filepath.Join(dataDir, "apps", "installed", "keep-me")
	require.DirExists(t, installedDir)

	pSvc := plugin_svc.New(plugin_svc.Deps{
		DataDir: dataDir,
		ExtraStoreKeysInUse: func(ctx context.Context) (map[string]struct{}, error) {
			return svc.StoreKeysInUse(ctx)
		},
	})
	defer func() { _ = pSvc.Close(ctx) }()
	require.NoError(t, pSvc.ApplyFromRepo(ctx))
	assert.DirExists(t, installedDir, "plugin_svc 清扫绝不能删除已安装应用的文件")
}

// ── 辅助类型 ────────────────────────────────────────────────────────────────

type inMemHostRecords struct {
	mu   sync.Mutex
	recs map[string]apphost.Record
}

func newInMemHostRecords() *inMemHostRecords {
	return &inMemHostRecords{recs: map[string]apphost.Record{}}
}
func (r *inMemHostRecords) List(context.Context) ([]apphost.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]apphost.Record, 0, len(r.recs))
	for _, rec := range r.recs {
		out = append(out, rec)
	}
	return out, nil
}
func (r *inMemHostRecords) Save(_ context.Context, rec apphost.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs[rec.ID] = rec
	return nil
}
func (r *inMemHostRecords) Delete(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.recs, id)
	return nil
}

type memFramePipe struct {
	in, out chan []byte
	done    chan struct{}
	once    *sync.Once
}

func newMemFramePipePair() (*memFramePipe, *memFramePipe) {
	a, b := make(chan []byte, 64), make(chan []byte, 64)
	done := make(chan struct{})
	once := &sync.Once{}
	return &memFramePipe{a, b, done, once}, &memFramePipe{b, a, done, once}
}
func (p *memFramePipe) ReadFrame() ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		return nil, io.EOF
	}
}
func (p *memFramePipe) WriteFrame(b []byte) error {
	select {
	case p.out <- append([]byte(nil), b...):
		return nil
	case <-p.done:
		return io.EOF
	}
}
func (p *memFramePipe) Close() error          { p.once.Do(func() { close(p.done) }); return nil }
func (p *memFramePipe) Done() <-chan struct{} { return p.done }

func newInProcAppDialer(t *testing.T, fp string, h *pluginrpc.Handlers) pluginrpc.Dialer {
	t.Helper()
	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LIST), func() *agentrewire.AppListRequest { return &agentrewire.AppListRequest{} }, h.AppList)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL), func() *agentrewire.AppInstallRequest { return &agentrewire.AppInstallRequest{} }, h.AppInstall)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_CONTROL), func() *agentrewire.AppControlRequest { return &agentrewire.AppControlRequest{} }, h.AppControl)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_UPDATE), func() *agentrewire.AppUpdateRequest { return &agentrewire.AppUpdateRequest{} }, h.AppUpdate)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LOG), func() *agentrewire.AppLogRequest { return &agentrewire.AppLogRequest{} }, h.AppLog)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_OPEN), func() *agentrewire.AppOpenRequest { return &agentrewire.AppOpenRequest{} }, h.AppOpen)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_AGENT_ANSWER), func() *agentrewire.AppAgentAnswerRequest { return &agentrewire.AppAgentAnswerRequest{} }, h.AppAgentAnswer)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_SESSIONS), func() *agentrewire.AppSessionsRequest { return &agentrewire.AppSessionsRequest{} }, h.AppSessions)
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS), func() *agentrewire.PluginSetSecretsRequest { return &agentrewire.PluginSetSecretsRequest{} }, h.PluginSetSecrets)
	return newRegistryDialer(fp, reg)
}

func newRegistryDialer(fp string, reg *protorpc.Registry) pluginrpc.Dialer {
	return pluginrpc.DialerFunc(func(ctx context.Context, targetFP string) (pluginrpc.ConnLease, error) {
		if targetFP != fp {
			return pluginrpc.ConnLease{}, fmt.Errorf("device %s offline", targetFP)
		}
		p1, p2 := newMemFramePipePair()
		clientConn := protorpc.NewConn(p1, protorpc.NewRegistry())
		serverConn := protorpc.NewConn(p2, reg.Clone())
		serveCtx, cancel := context.WithCancel(context.Background())
		go clientConn.Serve(serveCtx)
		go serverConn.Serve(serveCtx)
		return pluginrpc.ConnLease{
			Caller: wirecall.On(clientConn),
			Release: func() {
				cancel()
				_ = p1.Close()
				_ = p2.Close()
			},
		}, nil
	})
}
