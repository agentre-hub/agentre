package apphost

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func newTestManager(t *testing.T, mutate func(*Config)) (*Manager, *memRecords, *memSecrets, *fakeIdentity, *fakeMapper) {
	t.Helper()
	root := t.TempDir()
	recs := newMemRecords()
	secs := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:19999/ctl")
	mapper := newFakeMapper()
	cfg := Config{
		Records:       recs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps"),
		DataDir:       filepath.Join(root, "data"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
		Backoff:       func(int) time.Duration { return 10 * time.Millisecond },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	mgr, err := New(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = mgr.Close(context.Background())
	})
	return mgr, recs, secs, ident, mapper
}

// Given 市场程序应用目录，When 安装，Then 文件复制到受管目录、立即启动并就绪，删掉原始临时目录不影响运行；
// 重复安装同 ID 或安装 kind=web 应用时返回对应领域错误。
func TestManager_GivenMarketApp_WhenInstalled_ThenCopiesStartsAndEnforcesUniquenessAndKind(t *testing.T) {
	mgr, recs, _, _, _ := newTestManager(t, nil)

	srcDir := t.TempDir()
	writeAppManifest(t, srcDir, map[string]any{
		"id":           "status-board",
		"name":         "状态面板",
		"description":  "监控网址状态",
		"version":      "1.0.0",
		"kind":         "program",
		"run":          httpHelperRun("--flag", "hello world"),
		"entry":        "/ui",
		"autostart":    true,
		"usesAgents":   true,
		"visitorAware": true,
		"panel":        map[string]any{"defaultSlot": "bottomLeft", "follow": false, "permissions": []string{"fullscreen"}},
		"shareable":    false,
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "extra.txt"), []byte("asset"), 0o600))

	app, err := mgr.Install(context.Background(), InstallRequest{
		Dir:     srcDir,
		Source:  "https://market.example.com/index.json",
		Managed: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "status-board", app.ID)
	assert.Equal(t, "状态面板", app.Name)
	assert.Equal(t, StateRunning, app.State)
	assert.True(t, app.Managed)
	assert.True(t, app.Autostart)
	assert.True(t, app.UsesAgents)
	assert.True(t, app.VisitorAware)
	assert.Equal(t, syncwire.AppPanel{DefaultSlot: "bottomLeft", Permissions: []string{"fullscreen"}}, app.Panel)
	assert.False(t, app.Shareable)
	assert.Equal(t, "/ui", app.Entry)
	assert.NotEqual(t, srcDir, app.Dir)
	assert.Greater(t, app.Port, 0)

	// 原始拉取目录删除后，受管副本与记录依然完好。
	require.NoError(t, os.RemoveAll(srcDir))
	_, statErr := os.Stat(filepath.Join(app.Dir, "extra.txt"))
	require.NoError(t, statErr)

	rec, ok := recs.get("status-board")
	require.True(t, ok)
	assert.True(t, rec.Managed)
	assert.Equal(t, app.Dir, rec.Dir)
	assert.Greater(t, rec.CreatedAt, int64(1_000_000_000_000)) // 必须是 unix 毫秒

	// 校验 args 原样数组传参、cwd 是受管应用目录。
	probe := fetchProbe(t, app.Port, "/ui")
	assert.Equal(t, []string{"--flag", "hello world"}, probe.Args)
	realAppDir, _ := filepath.EvalSymlinks(app.Dir)
	realCwd, _ := filepath.EvalSymlinks(probe.Cwd)
	assert.Equal(t, realAppDir, realCwd)

	// 同 ID 再次安装应返回冲突错误。
	dupDir := t.TempDir()
	writeAppManifest(t, dupDir, map[string]any{
		"id":      "status-board",
		"name":    "重复",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
	})
	_, err = mgr.Install(context.Background(), InstallRequest{Dir: dupDir, Managed: false})
	require.ErrorIs(t, err, ErrAlreadyExists)

	// kind=web 不归 apphost 管，必须拒绝且不落库。
	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>hi</h1>"), 0o600))
	writeAppManifest(t, webDir, map[string]any{
		"id":      "web-calc",
		"name":    "网页计算器",
		"version": "1.0.0",
		"kind":    "web",
		"html":    "index.html",
	})
	_, err = mgr.Install(context.Background(), InstallRequest{Dir: webDir, Managed: false})
	require.ErrorIs(t, err, ErrUnsupportedKind)
	_, exists := recs.get("web-calc")
	assert.False(t, exists)
}

// Given 宿主进程带有敏感环境变量，When 启动应用，Then 子进程获得 PORT/HOST/AGENTRE_APP_DATA/
// 配置/密钥/专用身份与 agrctl PATH，且绝不继承宿主的 AGENTRE_CTL_* 或 API Key，日志遮盖密钥和令牌。
func TestManager_GivenSensitiveHostEnv_WhenStarted_ThenIsolatesEnvAndRedactsLogs(t *testing.T) {
	t.Setenv("AGENTRE_CTL_ENDPOINT", "http://127.0.0.1:9/real-host-ctl")
	t.Setenv("AGENTRE_CTL_TOKEN", "host-super-secret-token")
	t.Setenv("OPENAI_API_KEY", "sk-host-must-not-leak")

	agrctlDir := t.TempDir()
	mgr, _, _, ident, _ := newTestManager(t, func(c *Config) {
		c.AgrctlDir = agrctlDir
	})

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "env-check",
		"name":    "环境检测",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
			"GREETING":    map[string]any{"type": "string", "default": "hi-default"},
			"CUSTOM_OPT":  map[string]any{"type": "string"},
			"API_SECRET":  map[string]any{"type": "string", "secret": true, "required": true},
		},
	})

	// 密钥不得通过非密钥 Config 字段传入。
	_, err := mgr.Install(context.Background(), InstallRequest{
		Dir:    appDir,
		Config: map[string]string{"API_SECRET": "leaked"},
	})
	require.ErrorIs(t, err, ErrSecretInConfig)

	app, err := mgr.Install(context.Background(), InstallRequest{
		Dir:     appDir,
		Source:  "directory",
		Managed: false,
		Config:  map[string]string{"CUSTOM_OPT": "from-user"},
		Secrets: map[string]string{"API_SECRET": "sk-app-secret-987654"}, //nolint:gosec // G101: 测试用虚拟密钥
	})
	require.NoError(t, err)
	require.Equal(t, StateRunning, app.State)
	assert.Equal(t, []string{"API_SECRET"}, app.SecretsSet)
	assert.NotContains(t, app.Config, "API_SECRET")

	probe := fetchProbe(t, app.Port, "/")
	assert.Equal(t, "127.0.0.1", probe.Env["HOST"])
	assert.Equal(t, fmt.Sprintf("%d", app.Port), probe.Env["PORT"])
	assert.Equal(t, app.DataDir, probe.Env["AGENTRE_APP_DATA"])
	_, dataStatErr := os.Stat(app.DataDir)
	require.NoError(t, dataStatErr)

	assert.Equal(t, "hi-default", probe.Env["GREETING"])
	assert.Equal(t, "from-user", probe.Env["CUSTOM_OPT"])
	assert.Equal(t, "sk-app-secret-987654", probe.Env["API_SECRET"])

	// 专用身份来自 IdentityIssuer，而非宿主环境；宿主 API Key 未泄漏。
	assert.Equal(t, "http://127.0.0.1:19999/ctl", probe.Env["AGENTRE_CTL_ENDPOINT"])
	issuedTok := ident.currentToken("env-check")
	require.NotEmpty(t, issuedTok)
	assert.Equal(t, issuedTok, probe.Env["AGENTRE_CTL_TOKEN"])
	assert.NotContains(t, probe.Env, "OPENAI_API_KEY")
	assert.Contains(t, probe.Env["PATH"], agrctlDir)

	// 日志应包含普通输出，但绝不含密钥和专用身份令牌明文。
	var logText string
	require.Eventually(t, func() bool {
		var logErr error
		logText, logErr = mgr.Log("env-check")
		return logErr == nil && strings.Contains(logText, "ready on")
	}, 2*time.Second, 20*time.Millisecond)
	assert.NotContains(t, logText, "sk-app-secret-987654")
	assert.NotContains(t, logText, issuedTok)
	assert.Contains(t, logText, "••••")
}

// Given 应用目录内包含相对路径可执行文件，When 启动，Then 允许运行目录内命令并拒绝逃逸目录外的相对路径。
func TestManager_GivenRelativeCommand_WhenStarted_ThenAllowsInsideDirAndRejectsEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper script test")
	}
	mgr, _, _, _, _ := newTestManager(t, nil)

	appDir := t.TempDir()
	binDir := filepath.Join(appDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	scriptPath := filepath.Join(binDir, "serve.sh")
	script := fmt.Sprintf("#!/bin/sh\nexec %q \"$@\"\n", os.Args[0])
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o755)) //nolint:gosec // G703: 测试临时目录内脚本

	writeAppManifest(t, appDir, map[string]any{
		"id":      "rel-cmd",
		"name":    "相对命令",
		"version": "1.0.0",
		"kind":    "program",
		"run":     []string{"./bin/serve.sh", "arg1"},
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir, Managed: false})
	require.NoError(t, err)
	require.Equal(t, StateRunning, app.State)
	probe := fetchProbe(t, app.Port, "/")
	assert.Equal(t, []string{"arg1"}, probe.Args)

	// 逃逸到目录外的相对命令必须被拒绝。
	escapeDir := t.TempDir()
	writeAppManifest(t, escapeDir, map[string]any{
		"id":      "escape-cmd",
		"name":    "越界命令",
		"version": "1.0.0",
		"kind":    "program",
		"run":     []string{"../outside.sh"},
	})
	installed, err := mgr.Install(context.Background(), InstallRequest{Dir: escapeDir, Managed: false})
	require.NoError(t, err)
	assert.Equal(t, StateFailed, installed.State)
	assert.Equal(t, ReasonStartFailed, installed.Reason)

	_, startErr := mgr.Start(context.Background(), "escape-cmd")
	require.ErrorIs(t, startErr, ErrInvalidCommand)
}

// Given 同一应用重启，When 原端口空闲，Then 复用原端口；When 原端口被占用，Then 自动改派新空闲端口。
func TestManager_GivenAppRestarts_WhenPortFreeOrOccupied_ThenReusesOrReallocatesPort(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "port-stable",
		"name":    "稳定端口",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)
	require.Equal(t, StateRunning, app.State)
	firstPort := app.Port

	// 重启且原端口空闲 -> 保持原端口。
	restarted, err := mgr.Restart(context.Background(), "port-stable")
	require.NoError(t, err)
	assert.Equal(t, StateRunning, restarted.State)
	assert.Equal(t, firstPort, restarted.Port)

	// 停掉后人为占住原端口 -> 再启动应切到新的空闲端口。
	stopped, err := mgr.Stop(context.Background(), "port-stable")
	require.NoError(t, err)
	assert.Equal(t, StateStopped, stopped.State)

	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", firstPort))
	require.NoError(t, err)
	defer func() { _ = blocker.Close() }()

	restarted2, err := mgr.Start(context.Background(), "port-stable")
	require.NoError(t, err)
	assert.Equal(t, StateRunning, restarted2.State)
	assert.NotEqual(t, firstPort, restarted2.Port)
	assert.Greater(t, restarted2.Port, 0)
}

// Given 启动判定：任意 HTTP 响应（如 302/404）即算就绪；超时无响应则停止进程（不留孙进程）并报启动超时；
// 启动中调用 Stop 立即中止而不等完整超时。
func TestManager_GivenStartupProbe_WhenNon200OrTimeoutOrCanceled_ThenHandlesAllPaths(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.StartTimeout = 300 * time.Millisecond
	})

	// 1. 返回 302 重定向（非 200）也算 HTTP 就绪，且不跟随重定向。
	redirectDir := t.TempDir()
	writeAppManifest(t, redirectDir, map[string]any{
		"id":      "redirect-app",
		"name":    "重定向应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"entry":   "/login",
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperStatusEnv: map[string]any{"type": "string", "default": fmt.Sprintf("%d", http.StatusFound)},
		},
	})
	app, err := mgr.Install(context.Background(), InstallRequest{Dir: redirectDir})
	require.NoError(t, err)
	assert.Equal(t, StateRunning, app.State)

	// 2. 启动挂死不监听端口 -> 超时后停掉整棵进程树并标记 start_timeout。
	pidDir := t.TempDir()
	hangDir := t.TempDir()
	writeAppManifest(t, hangDir, map[string]any{
		"id":      "hang-app",
		"name":    "无响应应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHang},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir},
		},
	})
	hung, err := mgr.Install(context.Background(), InstallRequest{Dir: hangDir})
	require.NoError(t, err)
	assert.Equal(t, StateFailed, hung.State)
	assert.Equal(t, ReasonStartTimeout, hung.Reason)

	childPID := readPIDFile(t, filepath.Join(pidDir, "child.pid"))
	gcPID := readPIDFile(t, filepath.Join(pidDir, "grandchild.pid"))
	assertProcessGone(t, childPID)
	assertProcessGone(t, gcPID)

	_, retryErr := mgr.Start(context.Background(), "hang-app")
	require.ErrorIs(t, retryErr, ErrStartTimeout)

	// 3. 长超时启动过程中调用 Stop -> 立即中止。
	slowMgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.StartTimeout = 10 * time.Second
	})
	pidDir2 := t.TempDir()
	hangDir2 := t.TempDir()
	writeAppManifest(t, hangDir2, map[string]any{
		"id":      "cancel-during-start",
		"name":    "取消启动",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHang},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir2},
		},
	})
	done := make(chan error, 1)
	go func() {
		_, installErr := slowMgr.Install(context.Background(), InstallRequest{Dir: hangDir2})
		done <- installErr
	}()
	cPID := readPIDFile(t, filepath.Join(pidDir2, "child.pid"))
	gPID := readPIDFile(t, filepath.Join(pidDir2, "grandchild.pid"))

	stopStart := time.Now()
	stopped, err := slowMgr.Stop(context.Background(), "cancel-during-start")
	require.NoError(t, err)
	assert.Equal(t, StateStopped, stopped.State)
	assert.Less(t, time.Since(stopStart), 3*time.Second)
	assertProcessGone(t, cPID)
	assertProcessGone(t, gPID)
	require.NoError(t, <-done)
}

// Given 应用 10 分钟内连续崩溃 4 次，When 第 4 次退出，Then 停止重启、状态为 failed/gave_up、
// 触发 OnGaveUp 回调；之后手动重试重新计数并可正常启动。
func TestManager_GivenCrashingApp_WhenFourExits_ThenGaveUpCallbackAndRetryResets(t *testing.T) {
	var (
		mu       sync.Mutex
		gaveUps  []App
		changes  []App
		gaveUpCh = make(chan App, 4)
	)
	clock := newFakeClock()
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.Clock = clock
		c.StartTimeout = 5 * time.Second
		c.Backoff = func(int) time.Duration { return 5 * time.Millisecond }
		c.OnChange = func(a App) {
			mu.Lock()
			changes = append(changes, a)
			mu.Unlock()
		}
		c.OnGaveUp = func(a App) {
			mu.Lock()
			gaveUps = append(gaveUps, a)
			mu.Unlock()
			gaveUpCh <- a
		}
	})

	crashFile := filepath.Join(t.TempDir(), "crashes.log")
	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "flaky-app",
		"name":    "易崩应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:       map[string]any{"type": "string", "default": modeCrash},
			helperCrashCountEnv: map[string]any{"type": "string", "default": crashFile},
		},
	})

	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)
	assert.Equal(t, StateFailed, app.State)
	assert.Equal(t, ReasonGaveUp, app.Reason)

	select {
	case gu := <-gaveUpCh:
		assert.Equal(t, "flaky-app", gu.ID)
		assert.Equal(t, "易崩应用", gu.Name)
		assert.Equal(t, ReasonGaveUp, gu.Reason)
	case <-time.After(3 * time.Second):
		t.Fatal("expected OnGaveUp callback")
	}

	mu.Lock()
	assert.Len(t, gaveUps, 1)
	assert.NotEmpty(t, changes)
	mu.Unlock()

	rawCrashes, err := os.ReadFile(crashFile) //nolint:gosec // G304: 测试自有路径
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(rawCrashes)), "\n")
	assert.Len(t, lines, 4)

	// 修复为正常模式后通过 Control(retry) 重新启动，计数重置并正常运行。
	_, err = mgr.Update(context.Background(), "flaky-app", UpdateRequest{
		Config: map[string]string{helperModeEnv: modeHTTPServer},
	})
	require.NoError(t, err)

	retried, err := mgr.Control(context.Background(), "flaky-app", ActionRetry)
	require.NoError(t, err)
	assert.Equal(t, StateRunning, retried.State)
	assert.Empty(t, retried.Reason)
}

// Given 应用缺少必填配置，When 安装与启动，Then 不启动进程并返回 needs_config；
// 运行中修改 Config 会重启应用，而仅修改 Autostart / AgentAccess 不重启。
func TestManager_GivenConfigAndSettings_WhenUpdated_ThenValidatesRequiredAndRestartsOnlyOnConfigChange(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, nil)

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "cfg-app",
		"name":    "配置应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
			"TARGET_URL":  map[string]any{"type": "string", "required": true},
			"API_SECRET":  map[string]any{"type": "string", "secret": true, "required": true},
		},
	})

	// 安装时未填必填项 -> 不启动，标记 needs_config。
	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)
	assert.Equal(t, StateFailed, app.State)
	assert.Equal(t, ReasonNeedsConfig, app.Reason)
	assert.ElementsMatch(t, []string{"TARGET_URL", "API_SECRET"}, app.MissingConfig)
	assert.Equal(t, 0, app.Port)

	_, startErr := mgr.Start(context.Background(), "cfg-app")
	require.ErrorIs(t, startErr, ErrMissingConfig)

	// 补齐配置和密钥后可正常启动。
	_, err = mgr.Update(context.Background(), "cfg-app", UpdateRequest{
		Config: map[string]string{"TARGET_URL": "https://a.example.com"},
	})
	require.NoError(t, err)
	_, err = mgr.SetSecrets(context.Background(), "cfg-app", map[string]string{"API_SECRET": "sec-value-1111"}, nil)
	require.NoError(t, err)

	started, err := mgr.Start(context.Background(), "cfg-app")
	require.NoError(t, err)
	require.Equal(t, StateRunning, started.State)
	pid1 := fetchProbe(t, started.Port, "/").PID

	// 仅改 Autostart 和 AgentAccess 不应重启进程。
	autostartTrue := true
	updatedMeta, err := mgr.Update(context.Background(), "cfg-app", UpdateRequest{
		Autostart: &autostartTrue,
		AgentAccess: &AgentAccess{
			Enabled:      true,
			AgentSyncIDs: []string{"agent-sync-1"},
			Decided:      true,
		},
	})
	require.NoError(t, err)
	assert.True(t, updatedMeta.Autostart)
	assert.True(t, updatedMeta.AgentAccess.Enabled)
	assert.Equal(t, []string{"agent-sync-1"}, updatedMeta.AgentAccess.AgentSyncIDs)
	assert.Equal(t, pid1, fetchProbe(t, updatedMeta.Port, "/").PID)

	// 修改 Config 必须重启运行中的应用并生效新值。
	updatedCfg, err := mgr.Update(context.Background(), "cfg-app", UpdateRequest{
		Config: map[string]string{"TARGET_URL": "https://b.example.com"},
	})
	require.NoError(t, err)
	require.Equal(t, StateRunning, updatedCfg.State)
	probe2 := fetchProbe(t, updatedCfg.Port, "/")
	assert.NotEqual(t, pid1, probe2.PID)
	assert.Equal(t, "https://b.example.com", probe2.Env["TARGET_URL"])

	// 修改密钥也会重启运行中的应用并生效新密钥。
	updatedSec, err := mgr.SetSecrets(context.Background(), "cfg-app", map[string]string{"API_SECRET": "sec-value-2222"}, nil)
	require.NoError(t, err)
	require.Equal(t, StateRunning, updatedSec.State)
	probe3 := fetchProbe(t, updatedSec.Port, "/")
	assert.NotEqual(t, probe2.PID, probe3.PID)
	assert.Equal(t, "sec-value-2222", probe3.Env["API_SECRET"])

	// 运行中移除必填密钥 -> 停止进程并进入 failed/needs_config，不再启动。
	removedSec, err := mgr.SetSecrets(context.Background(), "cfg-app", nil, []string{"API_SECRET"})
	require.NoError(t, err)
	assert.Equal(t, StateFailed, removedSec.State)
	assert.Equal(t, ReasonNeedsConfig, removedSec.Reason)
	assert.Equal(t, []string{"API_SECRET"}, removedSec.MissingConfig)
	assert.Equal(t, 0, removedSec.Port)
}

// Given 应用先正常进入 running 状态，When 运行期间连续崩溃 4 次，Then 停止重启、进入 failed/gave_up、
// 触发一次 OnGaveUp，且崩溃前后的日志仍可读。
func TestManager_GivenRunningApp_WhenItCrashLoopsAfterReady_ThenGaveUpFiresOnceAndLogRemains(t *testing.T) {
	gaveUpCh := make(chan App, 2)
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.Backoff = func(int) time.Duration { return 5 * time.Millisecond }
		c.OnGaveUp = func(a App) {
			gaveUpCh <- a
		}
	})

	marker := filepath.Join(t.TempDir(), "post-ready-crashes.log")
	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "post-ready-crash",
		"name":    "运行后崩溃",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:       map[string]any{"type": "string", "default": modeHTTPTriggerCrash},
			helperCrashCountEnv: map[string]any{"type": "string", "default": marker},
		},
	})

	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)
	require.Equal(t, StateRunning, app.State)

	// 触发第一次崩溃，之后 supervise 重启 3 次再崩溃，累计 4 次后停止重启。
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/crash", app.Port))
	require.NoError(t, err)
	_ = resp.Body.Close()

	select {
	case gu := <-gaveUpCh:
		assert.Equal(t, "post-ready-crash", gu.ID)
		assert.Equal(t, "运行后崩溃", gu.Name)
		assert.Equal(t, StateFailed, gu.State)
		assert.Equal(t, ReasonGaveUp, gu.Reason)
	case <-time.After(5 * time.Second):
		t.Fatal("expected OnGaveUp after 4 post-ready crashes")
	}

	got, err := mgr.Get("post-ready-crash")
	require.NoError(t, err)
	assert.Equal(t, StateFailed, got.State)
	assert.Equal(t, ReasonGaveUp, got.Reason)

	logText, err := mgr.Log("post-ready-crash")
	require.NoError(t, err)
	assert.Contains(t, logText, "post-ready crash")
}

// Given 找不到可执行命令的应用以及无效操作，When 启动或控制，Then 立即失败并给出准确原因码与错误。
func TestManager_GivenMissingBinaryAndInvalidCalls_WhenInvoked_ThenReturnsTypedErrors(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.StartTimeout = 10 * time.Second
	})

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "missing-bin",
		"name":    "缺运行环境",
		"version": "1.0.0",
		"kind":    "program",
		"run":     []string{"definitely-not-a-real-agentre-binary-xyz"},
	})

	start := time.Now()
	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 3*time.Second, "missing binary must fail immediately without waiting StartTimeout")
	assert.Equal(t, StateFailed, app.State)
	assert.Equal(t, ReasonCommandNotFound, app.Reason)

	_, err = mgr.Control(context.Background(), "missing-bin", Action("bogus"))
	require.ErrorIs(t, err, ErrInvalidAction)

	_, err = mgr.Get("does-not-exist")
	require.ErrorIs(t, err, ErrNotFound)

	_, err = mgr.Log("does-not-exist")
	require.ErrorIs(t, err, ErrNotFound)
}

// Given 运行中与已停止的应用，When 调用 Open，Then 运行中创建端口映射并返回地址信息，已停止返回 ErrNotRunning。
func TestManager_GivenRunningAndStoppedApp_WhenOpenCalled_ThenEnsuresMappingOnlyWhenRunning(t *testing.T) {
	mgr, _, _, _, mapper := newTestManager(t, nil)

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "open-app",
		"name":    "打开测试",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"entry":   "/dashboard",
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	app, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir})
	require.NoError(t, err)

	info, err := mgr.Open(context.Background(), "open-app")
	require.NoError(t, err)
	assert.Greater(t, info.MappingID, int64(0))
	assert.Equal(t, app.Port, info.LocalPort)
	assert.Equal(t, "/dashboard", info.Path)
	assert.Equal(t, app.Port, mapper.active["open-app"])

	_, err = mgr.Stop(context.Background(), "open-app")
	require.NoError(t, err)

	_, err = mgr.Open(context.Background(), "open-app")
	require.ErrorIs(t, err, ErrNotRunning)
}

// Given 受管应用与用户目录应用，When 删除，Then 两者均停进程、清数据/密钥/映射/记录，
// 受管文件被删，但用户目录原封不动保留。
func TestManager_GivenManagedAndDirectoryApps_WhenDeleted_ThenCleansManagedOnlyAndLeavesUserDirIntact(t *testing.T) {
	mgr, recs, secs, ident, mapper := newTestManager(t, nil)

	// 1. 受管应用（带孙进程、数据、密钥、端口映射）
	managedSrc := t.TempDir()
	pidDir1 := t.TempDir()
	writeAppManifest(t, managedSrc, map[string]any{
		"id":      "managed-app",
		"name":    "受管应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir1},
			"API_SECRET":    map[string]any{"type": "string", "secret": true},
		},
	})
	mApp, err := mgr.Install(context.Background(), InstallRequest{
		Dir:     managedSrc,
		Managed: true,
		Secrets: map[string]string{"API_SECRET": "secret-for-delete"},
	})
	require.NoError(t, err)
	_, err = mgr.Open(context.Background(), "managed-app")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(mApp.DataDir, "state.db"), []byte("data"), 0o600))
	mChildPID := readPIDFile(t, filepath.Join(pidDir1, "child.pid"))
	mGCPID := readPIDFile(t, filepath.Join(pidDir1, "grandchild.pid"))

	require.NoError(t, mgr.Delete(context.Background(), "managed-app"))
	assertProcessGone(t, mChildPID)
	assertProcessGone(t, mGCPID)
	_, err = os.Stat(mApp.Dir)
	assert.True(t, os.IsNotExist(err), "managed app dir must be removed")
	_, err = os.Stat(mApp.DataDir)
	assert.True(t, os.IsNotExist(err), "managed app data dir must be removed")
	keys, _ := secs.Keys("managed-app")
	assert.Empty(t, keys)
	assert.Empty(t, ident.currentToken("managed-app"))
	assert.Contains(t, mapper.removed, "managed-app")
	_, ok := recs.get("managed-app")
	assert.False(t, ok)

	// 2. 用户目录应用：删除后用户目录及其文件必须还在！
	userDir := t.TempDir()
	pidDir2 := t.TempDir()
	writeAppManifest(t, userDir, map[string]any{
		"id":      "user-dir-app",
		"name":    "用户目录应用",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir2},
		},
	})
	userFile := filepath.Join(userDir, "precious.txt")
	require.NoError(t, os.WriteFile(userFile, []byte("keep me"), 0o600))

	uApp, err := mgr.Install(context.Background(), InstallRequest{Dir: userDir, Managed: false})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(uApp.DataDir, "cache.bin"), []byte("tmp"), 0o600))
	uChildPID := readPIDFile(t, filepath.Join(pidDir2, "child.pid"))
	uGCPID := readPIDFile(t, filepath.Join(pidDir2, "grandchild.pid"))

	require.NoError(t, mgr.Delete(context.Background(), "user-dir-app"))
	assertProcessGone(t, uChildPID)
	assertProcessGone(t, uGCPID)
	_, err = os.Stat(uApp.DataDir)
	assert.True(t, os.IsNotExist(err), "data dir of directory app must be removed")
	raw, err := os.ReadFile(userFile) //nolint:gosec // G304: 测试自有路径
	require.NoError(t, err, "user directory must never be deleted")
	assert.Equal(t, "keep me", string(raw))
}

// Given 宿主重启后恢复记录，When 构造新 Manager 并执行 StartAutostart 与 Close，
// Then 仅 autostart 应用启动、损坏目录的应用可见但标记失败，Close 后不留任何子/孙进程。
func TestManager_GivenPersistedApps_WhenRestoredBootedAndClosed_ThenRecoversAutostartAndLeavesNoOrphans(t *testing.T) {
	root := t.TempDir()
	recs := newMemRecords()
	secs := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:19999/ctl")
	mapper := newFakeMapper()

	makeCfg := func() Config {
		return Config{
			Records:       recs,
			Secrets:       secs,
			Identity:      ident,
			Mapper:        mapper,
			AppsDir:       filepath.Join(root, "apps"),
			DataDir:       filepath.Join(root, "data"),
			StartTimeout:  5 * time.Second,
			ProbeInterval: 15 * time.Millisecond,
		}
	}

	// 第一次运行：安装两个应用（一个 autostart=true，一个 autostart=false）和一个后来目录丢失的应用。
	mgr1, err := New(context.Background(), makeCfg())
	require.NoError(t, err)

	pidDir := t.TempDir()
	autoDir := t.TempDir()
	writeAppManifest(t, autoDir, map[string]any{
		"id":        "auto-app",
		"name":      "开机自启",
		"version":   "1.0.0",
		"kind":      "program",
		"run":       httpHelperRun(),
		"autostart": true,
		"config": map[string]any{
			helperModeEnv:   map[string]any{"type": "string", "default": modeHTTPServer},
			helperPIDDirEnv: map[string]any{"type": "string", "default": pidDir},
		},
	})
	manualDir := t.TempDir()
	writeAppManifest(t, manualDir, map[string]any{
		"id":        "manual-app",
		"name":      "手动启动",
		"version":   "1.0.0",
		"kind":      "program",
		"run":       httpHelperRun(),
		"autostart": false,
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})
	vanishDir := t.TempDir()
	writeAppManifest(t, vanishDir, map[string]any{
		"id":      "vanish-app",
		"name":    "目录消失",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	_, err = mgr1.Install(context.Background(), InstallRequest{Dir: autoDir, Managed: true})
	require.NoError(t, err)
	_, err = mgr1.Install(context.Background(), InstallRequest{Dir: manualDir, Managed: false})
	require.NoError(t, err)
	_, err = mgr1.Install(context.Background(), InstallRequest{Dir: vanishDir, Managed: false})
	require.NoError(t, err)

	// 关闭第一次运行的宿主。
	require.NoError(t, mgr1.Close(context.Background()))
	// 关闭后拒绝新操作。
	_, err = mgr1.Start(context.Background(), "auto-app")
	require.ErrorIs(t, err, ErrClosed)

	// 模拟关机期间一个用户目录被删掉了，并清理 pid 文件以便检测第二次运行的 PID。
	require.NoError(t, os.RemoveAll(vanishDir))
	_ = os.Remove(filepath.Join(pidDir, "child.pid"))
	_ = os.Remove(filepath.Join(pidDir, "grandchild.pid"))

	// 第二次启动（重启恢复）：
	mgr2, err := New(context.Background(), makeCfg())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr2.Close(context.Background()) })

	restored := mgr2.List()
	require.Len(t, restored, 3)

	vanish, err := mgr2.Get("vanish-app")
	require.NoError(t, err)
	assert.Equal(t, StateFailed, vanish.State)
	assert.Equal(t, ReasonInvalidManifest, vanish.Reason)

	mgr2.StartAutostart(context.Background())

	autoApp, err := mgr2.Get("auto-app")
	require.NoError(t, err)
	assert.Equal(t, StateRunning, autoApp.State)

	manualApp, err := mgr2.Get("manual-app")
	require.NoError(t, err)
	assert.Equal(t, StateStopped, manualApp.State)

	childPID := readPIDFile(t, filepath.Join(pidDir, "child.pid"))
	gcPID := readPIDFile(t, filepath.Join(pidDir, "grandchild.pid"))

	require.NoError(t, mgr2.Close(context.Background()))
	assertProcessGone(t, childPID)
	assertProcessGone(t, gcPID)
}

func TestManager_SuspendsMappingWhenLeavingRunningAndOnBoot(t *testing.T) {
	root := t.TempDir()
	recs := newMemRecords()
	secs := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:19999/ctl")
	mapper := newFakeMapper()

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "suspend-app",
		"name":    "Suspend App",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	mgr, err := New(context.Background(), Config{
		Records:       recs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps"),
		DataDir:       filepath.Join(root, "data"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
	})
	require.NoError(t, err)

	installed, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir, Managed: false})
	require.NoError(t, err)
	require.Equal(t, StateRunning, installed.State)

	// Open creates mapping.
	info, err := mgr.Open(context.Background(), "suspend-app")
	require.NoError(t, err)
	require.NotZero(t, info.MappingID)
	require.True(t, mapper.isActive("suspend-app"))

	// Stop must suspend the mapping.
	_, err = mgr.Stop(context.Background(), "suspend-app")
	require.NoError(t, err)
	assert.False(t, mapper.isActive("suspend-app"), "Stop must suspend mapping")
	assert.GreaterOrEqual(t, mapper.suspendCount("suspend-app"), 1)

	// Start restores the mapping via Sync.
	_, err = mgr.Start(context.Background(), "suspend-app")
	require.NoError(t, err)
	assert.True(t, mapper.isActive("suspend-app"), "Start must restore mapping via Sync")

	// Close must suspend the mapping.
	beforeClose := mapper.suspendCount("suspend-app")
	require.NoError(t, mgr.Close(context.Background()))
	assert.False(t, mapper.isActive("suspend-app"), "Close must suspend mapping")
	assert.Greater(t, mapper.suspendCount("suspend-app"), beforeClose)

	// Simulate stale active mapping left by a desktop crash; New must suspend all recorded apps.
	_, err = mapper.Ensure(context.Background(), "suspend-app", 49999)
	require.NoError(t, err)
	require.True(t, mapper.isActive("suspend-app"))

	mgr2, err := New(context.Background(), Config{
		Records:       recs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps"),
		DataDir:       filepath.Join(root, "data"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
	})
	require.NoError(t, err)
	defer func() { _ = mgr2.Close(context.Background()) }()
	assert.False(t, mapper.isActive("suspend-app"), "New must suspend stale mappings for all recorded apps")
}

func TestManager_IconDataURI_InstallUpdateRetryAndLegacyRecord(t *testing.T) {
	root := t.TempDir()
	recs := newMemRecords()
	secs := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:19999/ctl")
	mapper := newFakeMapper()

	appDir := t.TempDir()
	svgV1 := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`
	svgV2 := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="12" height="12"/></svg>`
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "icon.svg"), []byte(svgV1), 0o644))
	writeAppManifest(t, appDir, map[string]any{
		"id":      "icon-app",
		"name":    "Icon App",
		"icon":    "./icon.svg",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	mgr, err := New(context.Background(), Config{
		Records:       recs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps"),
		DataDir:       filepath.Join(root, "data"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
	})
	require.NoError(t, err)
	defer func() { _ = mgr.Close(context.Background()) }()

	installed, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir, Managed: false})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(installed.Icon, "data:image/svg+xml;base64,"), "installed icon must be a data URI, got %q", installed.Icon)

	// 修改目录内图标文件后，Update 应刷新为最新图标 data URI。
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "icon.svg"), []byte(svgV2), 0o644))
	auto := true
	updated, err := mgr.Update(context.Background(), "icon-app", UpdateRequest{Autostart: &auto})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(updated.Icon, "data:image/svg+xml;base64,"), "updated icon must be a data URI")
	assert.NotEqual(t, installed.Icon, updated.Icon, "Update must refresh icon after app directory changed")

	// 再改一次图标并在停用状态下 Retry，Retry 后也应拿到最新图标。
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "icon.svg"), []byte(svgV1), 0o644))
	_, err = mgr.Stop(context.Background(), "icon-app")
	require.NoError(t, err)
	retried, err := mgr.Control(context.Background(), "icon-app", ActionRetry)
	require.NoError(t, err)
	assert.Equal(t, installed.Icon, retried.Icon, "Retry must refresh icon from directory")

	// 旧记录中残留相对路径且目录已失效时，快照必须暴露空串而非相对路径。
	brokenRecs := newMemRecords()
	require.NoError(t, brokenRecs.Save(context.Background(), Record{
		ID:   "legacy-broken",
		Dir:  filepath.Join(root, "does-not-exist"),
		Name: "Legacy",
		Icon: "./icon.svg",
	}))
	mgrBroken, err := New(context.Background(), Config{
		Records:       brokenRecs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps2"),
		DataDir:       filepath.Join(root, "data2"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
	})
	require.NoError(t, err)
	defer func() { _ = mgrBroken.Close(context.Background()) }()
	gotBroken, err := mgrBroken.Get("legacy-broken")
	require.NoError(t, err)
	assert.Empty(t, gotBroken.Icon, "broken legacy record must never expose relative path as icon")
}

// Given 已停止的应用，When 用已取消的 ctx 调用 Start，
// Then 状态回退为 stopped 且释放端口，随后用正常 ctx 调用 Start 可以成功启动。
func TestStart_CanceledContextDoesNotStickInStartingOrLeakPort(t *testing.T) {
	root := t.TempDir()
	recs := newMemRecords()
	secs := newMemSecrets()
	ident := newFakeIdentity("http://127.0.0.1:1")
	mapper := newFakeMapper()

	appDir := t.TempDir()
	writeAppManifest(t, appDir, map[string]any{
		"id":      "cancel-start-app",
		"name":    "Cancel Start App",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHTTPServer},
		},
	})

	mgr, err := New(context.Background(), Config{
		Records:       recs,
		Secrets:       secs,
		Identity:      ident,
		Mapper:        mapper,
		AppsDir:       filepath.Join(root, "apps"),
		DataDir:       filepath.Join(root, "data"),
		StartTimeout:  5 * time.Second,
		ProbeInterval: 15 * time.Millisecond,
	})
	require.NoError(t, err)
	defer func() { _ = mgr.Close(context.Background()) }()

	installed, err := mgr.Install(context.Background(), InstallRequest{Dir: appDir, Managed: false})
	require.NoError(t, err)
	require.Equal(t, StateRunning, installed.State)

	_, err = mgr.Stop(context.Background(), "cancel-start-app")
	require.NoError(t, err)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	snap, startErr := mgr.Start(canceledCtx, "cancel-start-app")
	require.ErrorIs(t, startErr, context.Canceled)
	assert.Equal(t, StateStopped, snap.State, "canceled Start must not leave app stuck in starting")
	assert.Zero(t, snap.Port, "canceled Start must release reserved port")

	restarted, err := mgr.Start(context.Background(), "cancel-start-app")
	require.NoError(t, err)
	assert.Equal(t, StateRunning, restarted.State)
	assert.NotZero(t, restarted.Port)
}

// Given 启动探测等待中（远未达到 StartTimeout），When 并发调用 Stop 取消启动，
// Then 每次都稳定落到 StateStopped，绝不会因 deadlineCtx 继承 attemptCtx 被误判为 StateFailed/start_timeout。
func TestWaitHTTPReady_StopNeverMisclassifiedAsStartTimeout(t *testing.T) {
	mgr, _, _, _, _ := newTestManager(t, func(c *Config) {
		c.StartTimeout = 10 * time.Second
		c.ProbeInterval = 50 * time.Millisecond
	})
	hangDir := t.TempDir()
	writeAppManifest(t, hangDir, map[string]any{
		"id":      "stop-not-timeout",
		"name":    "Stop Not Timeout",
		"version": "1.0.0",
		"kind":    "program",
		"run":     httpHelperRun(),
		"config": map[string]any{
			helperModeEnv: map[string]any{"type": "string", "default": modeHang},
		},
	})

	// 安装时用立即取消，或者先安装再反复 Start + Stop。
	// 先安装一次（用短取消让记录入库），再连续 8 次 Start+Stop 压测 select 竞争。
	ctxInstall, cancelInstall := context.WithTimeout(context.Background(), 150*time.Millisecond)
	_, _ = mgr.Install(ctxInstall, InstallRequest{Dir: hangDir})
	cancelInstall()

	for i := range 8 {
		startDone := make(chan error, 1)
		go func() {
			_, err := mgr.Start(context.Background(), "stop-not-timeout")
			startDone <- err
		}()
		require.Eventually(t, func() bool {
			a, err := mgr.Get("stop-not-timeout")
			return err == nil && a.State == StateStarting
		}, 2*time.Second, 5*time.Millisecond)

		stopped, err := mgr.Stop(context.Background(), "stop-not-timeout")
		require.NoError(t, err)
		require.Equal(t, StateStopped, stopped.State, "iteration %d: Stop during starting was misclassified as %s (%s)", i, stopped.State, stopped.Reason)
		assert.NotErrorIs(t, <-startDone, ErrStartTimeout)
	}
}
