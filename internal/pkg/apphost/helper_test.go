package apphost

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	helperModeEnv       = "APPHOST_TEST_HELPER"
	helperPIDDirEnv     = "APPHOST_TEST_PID_DIR"
	helperStatusEnv     = "APPHOST_TEST_STATUS"
	helperCrashCountEnv = "APPHOST_TEST_CRASH_FILE"

	modeHTTPServer       = "http"
	modeHTTPTriggerCrash = "http-trigger-crash"
	modeHang             = "hang"
	modeCrash            = "crash"
	modeHTTPThenHang     = "http-then-hang"
	modePrintKey         = "print-key"
	modeGrandchild       = "grandchild"
)

type probeResponse struct {
	PID           int               `json:"pid"`
	GrandchildPID int               `json:"grandchild_pid,omitempty"`
	Cwd           string            `json:"cwd"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	Entry         string            `json:"entry"`
}

// TestMain 让测试二进制兼任被托管的应用进程：根据环境变量扮演 HTTP 应用、卡死启动、
// 立即崩溃或派生孙进程等角色，不依赖外部解释器，跨平台且快速。
func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		runHelperProcess(mode)
		return
	}
	os.Exit(m.Run())
}

func runHelperProcess(mode string) {
	switch mode {
	case modeGrandchild:
		for {
			time.Sleep(time.Hour)
		}
	case modeHang:
		gcPID := maybeSpawnGrandchild()
		writeHelperPID("child.pid", os.Getpid())
		if gcPID > 0 {
			writeHelperPID("grandchild.pid", gcPID)
		}
		_, _ = fmt.Fprintln(os.Stderr, "booting forever without listening")
		for {
			time.Sleep(time.Hour)
		}
	case modeCrash:
		if path := os.Getenv(helperCrashCountEnv); path != "" {
			if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil { //nolint:gosec // G304: 测试自有路径
				_, _ = fmt.Fprintln(f, os.Getpid())
				_ = f.Close()
			}
		}
		_, _ = fmt.Fprintln(os.Stderr, "fatal crash")
		os.Exit(1)
	case modeHTTPServer:
		runHTTPHelper()
	case modeHTTPThenHang:
		// 崩溃一次之后，再启动时活着但不监听。
		if _, err := os.Stat(os.Getenv(helperCrashCountEnv)); err == nil { //nolint:gosec // G703: 测试自有临时路径
			for {
				time.Sleep(time.Hour)
			}
		}
		runHTTPHelper()
	case modePrintKey:
		key := os.Getenv("AGENTRE_APP_ACCESS_KEY")
		half := len(key) / 2
		_, _ = fmt.Fprintf(os.Stdout, "out=%s\n", key)
		_, _ = fmt.Fprintf(os.Stderr, "err=%s\n", key)
		_, _ = fmt.Fprintf(os.Stdout, "wrapped=%s\n%s\n", key[:half], key[half:])
		_, _ = fmt.Fprintf(os.Stderr, "split=%s", key[:half])
		time.Sleep(20 * time.Millisecond)
		_, _ = fmt.Fprintf(os.Stderr, "%s\n", key[half:])
		_, _ = fmt.Fprintf(os.Stderr, "panic: env AGENTRE_APP_ACCESS_KEY=%q", key)
		os.Exit(1)
	case modeHTTPTriggerCrash:
		// 若已有崩溃触发标记文件，则直接模拟崩坏后继续崩溃（用于验证运行后连续崩溃 4 次）。
		if marker := os.Getenv(helperCrashCountEnv); marker != "" {
			if _, err := os.Stat(marker); err == nil { //nolint:gosec // G703: 测试自有临时路径
				if f, openErr := os.OpenFile(marker, os.O_WRONLY|os.O_APPEND, 0o600); openErr == nil { //nolint:gosec // G304,G703: 测试自有路径
					_, _ = fmt.Fprintln(f, os.Getpid())
					_ = f.Close()
				}
				_, _ = fmt.Fprintln(os.Stderr, "post-ready crash")
				os.Exit(1)
			}
		}
		runHTTPHelper()
	default:
		os.Exit(2)
	}
}

func runHTTPHelper() {
	host := os.Getenv("HOST")
	port := os.Getenv("PORT")
	if host == "" || port == "" {
		_, _ = fmt.Fprintln(os.Stderr, "missing HOST or PORT")
		os.Exit(2)
	}

	gcPID := maybeSpawnGrandchild()
	writeHelperPID("child.pid", os.Getpid())
	if gcPID > 0 {
		writeHelperPID("grandchild.pid", gcPID)
	}

	// 把收到的密钥与 ctl token 写到日志，验证 supervise 遮盖不会漏出明文。
	if secret := os.Getenv("API_SECRET"); secret != "" {
		_, _ = fmt.Fprintf(os.Stdout, "loaded secret=%s\n", secret)
	}
	if tok := os.Getenv("AGENTRE_CTL_TOKEN"); tok != "" {
		_, _ = fmt.Fprintf(os.Stderr, "loaded token=%s\n", tok)
	}
	_, _ = fmt.Fprintf(os.Stdout, "ready on %s:%s\n", host, port)

	statusCode := http.StatusOK
	if raw := os.Getenv(helperStatusEnv); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			statusCode = n
		}
	}

	envMap := make(map[string]string)
	for _, item := range os.Environ() {
		if k, v, ok := strings.Cut(item, "="); ok {
			envMap[k] = v
		}
	}
	cwd, _ := os.Getwd()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/crash" {
			if marker := os.Getenv(helperCrashCountEnv); marker != "" {
				_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600) //nolint:gosec // G703: 测试自有临时路径
			}
			w.WriteHeader(http.StatusOK)
			go func() {
				time.Sleep(10 * time.Millisecond)
				os.Exit(1)
			}()
			return
		}
		if statusCode >= 300 && statusCode < 400 {
			w.Header().Set("Location", "/redirected")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(probeResponse{
			PID:           os.Getpid(),
			GrandchildPID: gcPID,
			Cwd:           cwd,
			Args:          os.Args[1:],
			Env:           envMap,
			Entry:         r.URL.Path,
		})
	})

	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
		os.Exit(3)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	_ = srv.Serve(ln)
	os.Exit(1)
}

func maybeSpawnGrandchild() int {
	if os.Getenv(helperPIDDirEnv) == "" {
		return 0
	}
	cmd := exec.Command(os.Args[0]) //nolint:gosec // G204: 孙进程就是测试二进制本身
	cmd.Env = []string{helperModeEnv + "=" + modeGrandchild}
	if err := cmd.Start(); err != nil {
		return 0
	}
	return cmd.Process.Pid
}

func writeHelperPID(name string, pid int) {
	dir := os.Getenv(helperPIDDirEnv)
	if dir == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(pid)), 0o600) //nolint:gosec // G703: 测试自有临时路径
}

// ── 测试用内存端口实现 ──

type memRecords struct {
	mu   sync.Mutex
	rows map[string]Record
}

func newMemRecords() *memRecords {
	return &memRecords{rows: make(map[string]Record)}
}

func (r *memRecords) List(context.Context) ([]Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, 0, len(r.rows))
	for _, rec := range r.rows {
		out = append(out, cloneRecord(rec))
	}
	return out, nil
}

func (r *memRecords) Save(_ context.Context, rec Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[rec.ID] = cloneRecord(rec)
	return nil
}

func (r *memRecords) Delete(_ context.Context, appID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rows, appID)
	return nil
}

func (r *memRecords) get(appID string) (Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.rows[appID]
	return cloneRecord(rec), ok
}

type memSecrets struct {
	mu   sync.Mutex
	data map[string]map[string]string
}

func newMemSecrets() *memSecrets {
	return &memSecrets{data: make(map[string]map[string]string)}
}

func (s *memSecrets) Get(appID, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[appID][key]
	return v, ok, nil
}

func (s *memSecrets) Set(appID, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data[appID] == nil {
		s.data[appID] = make(map[string]string)
	}
	s.data[appID][key] = value
	return nil
}

func (s *memSecrets) Delete(appID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.data[appID]; m != nil {
		delete(m, key)
		if len(m) == 0 {
			delete(s.data, appID)
		}
	}
	return nil
}

func (s *memSecrets) Keys(appID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data[appID]
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

type fakeIdentity struct {
	mu       sync.Mutex
	endpoint string
	seq      int
	issued   map[string]string
	revoked  []string
}

func newFakeIdentity(endpoint string) *fakeIdentity {
	return &fakeIdentity{
		endpoint: endpoint,
		issued:   make(map[string]string),
	}
}

func (f *fakeIdentity) Issue(appID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	tok := fmt.Sprintf("agx_testtoken_%s_%d", appID, f.seq)
	f.issued[appID] = tok
	return []string{
		"AGENTRE_CTL_ENDPOINT=" + f.endpoint,
		"AGENTRE_CTL_TOKEN=" + tok,
	}, nil
}

func (f *fakeIdentity) Revoke(appID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.issued, appID)
	f.revoked = append(f.revoked, appID)
}

func (f *fakeIdentity) currentToken(appID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued[appID]
}

type fakeMapper struct {
	mu        sync.Mutex
	nextID    int64
	active    map[string]int
	ids       map[string]int64
	suspended map[string]int
	syncCount map[string]int
	removed   []string
}

func newFakeMapper() *fakeMapper {
	return &fakeMapper{
		nextID:    100,
		active:    make(map[string]int),
		ids:       make(map[string]int64),
		suspended: make(map[string]int),
		syncCount: make(map[string]int),
	}
}

func (m *fakeMapper) Ensure(_ context.Context, appID string, port int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.ids[appID]
	if !ok {
		m.nextID++
		id = m.nextID
		m.ids[appID] = id
	}
	m.active[appID] = port
	return id, nil
}

func (m *fakeMapper) Sync(_ context.Context, appID string, port int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncCount[appID]++
	if _, exists := m.ids[appID]; !exists {
		return nil
	}
	m.active[appID] = port
	return nil
}

func (m *fakeMapper) Suspend(_ context.Context, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, appID)
	m.suspended[appID]++
	return nil
}

func (m *fakeMapper) suspendCount(appID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.suspended[appID]
}

func (m *fakeMapper) isActive(appID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.active[appID]
	return ok
}

func (m *fakeMapper) Remove(_ context.Context, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, appID)
	delete(m.ids, appID)
	m.removed = append(m.removed, appID)
	return nil
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1_700_000_000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	go func() {
		if d > 0 {
			time.Sleep(d)
		}
		ch <- c.Now()
	}()
	return ch
}

// ── 辅助构造 app.json 与进程检测 ──

func writeAppManifest(t *testing.T, dir string, doc map[string]any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func httpHelperRun(extraArgs ...string) []string {
	run := make([]string, 0, 1+len(extraArgs))
	run = append(run, os.Args[0])
	run = append(run, extraArgs...)
	return run
}

func fetchProbe(t *testing.T, port int, path string) probeResponse {
	t.Helper()
	client := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
	if err != nil {
		t.Fatalf("GET http://127.0.0.1:%d%s failed: %v", port, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out probeResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode probe response: %v", err)
	}
	return out
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path) //nolint:gosec // G304: 测试自有路径
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s was never written", path)
	return 0
}

func assertProcessGone(t *testing.T, pid int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d is still alive after stop/delete/close", pid)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // G204: 固定命令 + 测试自有 PID
	if err != nil {
		return false
	}
	state := strings.TrimSpace(string(out))
	return state != "" && !strings.HasPrefix(state, "Z")
}
