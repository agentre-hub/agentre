package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/bootstrap"
	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/pkg/paths"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

// BootPhase 是启动初始化所处的阶段。
type BootPhase string

const (
	BootPhaseBooting BootPhase = "booting"
	BootPhaseReady   BootPhase = "ready"
	BootPhaseFailed  BootPhase = "failed"
)

// BootStatus 是启动页要显示的全部内容。它只读进程内状态、路径与构建信息，
// 初始化失败（数据库、服务都没装好）时照样可以调用。
type BootStatus struct {
	Phase BootPhase `json:"phase"`
	// Step 是当前（失败时为出错）的初始化步骤，取值见 bootstrap.Step；还没开始时为空。
	Step  string `json:"step"`
	Error string `json:"error"`

	DisplayName string `json:"displayName"`
	Version     string `json:"version"`
	Commit      string `json:"commit"`
	Platform    string `json:"platform"`
	// LogsDir / DataDir 用于显示：主目录缩写为 ~。打开目录走 OpenLogsDir / OpenDataDir。
	LogsDir       string `json:"logsDir"`
	DataDir       string `json:"dataDir"`
	DataDirExists bool   `json:"dataDirExists"`
}

// bootState 由桌面端启动流程写、启动页读。
type bootState struct {
	mu    sync.Mutex
	phase BootPhase
	step  string
	err   string
}

// BootFunc 是桌面端的初始化（数据目录、数据库、迁移、服务装配）。它在进入每一步时调用
// report；返回错误或 panic 都算失败，最后一次上报的步骤就是出错的那一步。
type BootFunc func(ctx context.Context, report func(step string)) error

// UseBoot 让 Startup 先在后台跑 boot、成功后才启动服务，失败时停在失败页。
// 是包级函数而不是方法：App 的导出方法都会被 Wails 生成为前端绑定。
func UseBoot(a *App, boot BootFunc) {
	a.bootFn = boot
}

// runBoot 在窗口已经打开时跑初始化，再启动服务；进度与失败原因记在 a.boot 里。
func (a *App) runBoot(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			a.bootFailed(fmt.Errorf("panic: %v", r))
		}
	}()
	if err := a.bootFn(ctx, a.bootStep); err != nil {
		a.bootFailed(err)
		return
	}
	a.startServicesNow(ctx)
	a.boot.mu.Lock()
	a.boot.phase = BootPhaseReady
	a.boot.mu.Unlock()
	logger.Default().Info("app.Startup: boot ready")
}

func (a *App) bootStep(step string) {
	a.boot.mu.Lock()
	defer a.boot.mu.Unlock()
	a.boot.phase = BootPhaseBooting
	a.boot.step = step
}

func (a *App) bootFailed(err error) {
	a.boot.mu.Lock()
	a.boot.phase = BootPhaseFailed
	a.boot.err = err.Error()
	step := a.boot.step
	a.boot.mu.Unlock()
	logger.Default().Error("app.Startup: boot failed", zap.String("step", step), zap.Error(err))
	// 失败可能发生在日志初始化之前：标准错误里也留一份，与过去 log.Fatalf 的输出位置相同。
	fmt.Fprintf(os.Stderr, "boot failed at %s: %v\n", step, err)
}

// servicesStarted 报告 Startup 是否已经把服务启动起来（没装 boot 时 Startup 直接启动）。
func (a *App) servicesStarted() bool {
	if a.bootFn == nil {
		return true
	}
	a.boot.mu.Lock()
	defer a.boot.mu.Unlock()
	return a.boot.phase == BootPhaseReady
}

// startServicesNow 启动服务；测试经 startServicesHook 换掉真实服务。
func (a *App) startServicesNow(ctx context.Context) {
	if a.startServicesHook != nil {
		a.startServicesHook(ctx)
		return
	}
	a.startServices(ctx)
}

// BootStatus 返回启动初始化的进度与失败原因（Wails 绑定，启动页轮询）。
func (a *App) BootStatus() BootStatus {
	a.boot.mu.Lock()
	status := BootStatus{Phase: a.boot.phase, Step: a.boot.step, Error: a.boot.err}
	a.boot.mu.Unlock()
	if status.Phase == "" {
		status.Phase = BootPhaseBooting
	}

	status.DisplayName = "Agentre"
	if channel, err := paths.CurrentChannel(); err == nil {
		status.DisplayName = channel.Identity().DisplayName
	}
	status.Version = configs.Version
	status.Commit = buildinfo.ShortCommitID()
	status.Platform = runtime.GOOS + "/" + runtime.GOARCH

	if dataDir, err := bootstrap.AppDataDir(); err == nil {
		home, _ := os.UserHomeDir()
		status.DataDir = abbreviateHome(dataDir, home)
		status.LogsDir = abbreviateHome(filepath.Join(dataDir, "logs"), home)
		if info, err := os.Stat(dataDir); err == nil && info.IsDir() {
			status.DataDirExists = true
		}
	}
	return status
}

// abbreviateHome 把 path 开头的主目录换成 ~，只用于显示。
func abbreviateHome(path, home string) string {
	if home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return filepath.Join("~", rest)
	}
	return path
}

// OpenDataDir 在系统文件管理器中打开数据目录；目录不存在时报错，不创建。
func (a *App) OpenDataDir() error {
	dir, err := bootstrap.AppDataDir()
	if err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("OpenDataDir: %w", err)
	}
	if !info.IsDir() {
		return errors.New("OpenDataDir: data dir is not a directory")
	}
	return runOpenPlatform(runtime.GOOS, dir)
}
