// Package desktop owns the production-neutral Wails desktop lifecycle shared by
// the production and dedicated E2E entrypoints. It must not import e2e packages.
package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/agentre-hub/agentre/internal/app"
	"github.com/agentre-hub/agentre/internal/bootstrap"
	"github.com/agentre-hub/agentre/internal/pkg/paths"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"go.uber.org/zap"
)

const (
	defaultWindowWidth  = 1024
	defaultWindowHeight = 768
	minWindowWidth      = 860
	minWindowHeight     = 640
)

// Options are supplied explicitly by an executable composition root.
type Options struct {
	App            *app.App
	Assets         fs.FS
	DataDir        string
	GOOS           string
	RuntimeMode    app.RuntimeMode
	AfterBootstrap func(context.Context, *bootstrap.Runtime) error
	// QuitOnBootFailure 让初始化失败时直接退出并由 Run 返回该错误，而不是停在失败页。
	// 给无人值守的入口（E2E 应用）用：它的存储隔离检查失败必须立刻终止。
	QuitOnBootFailure bool
}

var (
	bootstrapDesktop = bootstrap.InitWithProgress
	runWails         = wails.Run
	userConfigDir    = os.UserConfigDir
	quitApp          = wailsruntime.Quit
)

// Run 先开窗口，再由 App.Startup 在后台初始化（数据目录、数据库、迁移、服务），进度与
// 失败原因经 App.BootStatus 交给启动页。初始化失败时窗口停在失败页，进程不退出
// （QuitOnBootFailure 除外）。Callers that need preflight must run it before invoking
// Run, because bootstrap creates logs and opens the database.
func Run(ctx context.Context, opts Options) error {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	appInst := opts.App
	if appInst == nil {
		appInst = app.NewApp(opts.RuntimeMode)
	}
	// 单实例锁按数据目录区分，要在初始化之前就定下来；取不到时初始化会在第一步失败并显示出来。
	dataDir, _ := paths.AppDataDir()

	boot := &bootRunner{opts: opts}
	app.UseBoot(appInst, boot.boot)
	if err := runWails(newWailsOptions(appInst, opts.Assets, goos, dataDir)); err != nil {
		logger.Default().Error("desktop.Run: wails run failed", zap.Error(err))
		return fmt.Errorf("wails run: %w", err)
	}
	return boot.finish(appInst)
}

// bootRunner 是桌面端的初始化：bootstrap 加上入口自带的装配（AfterBootstrap）。
type bootRunner struct {
	opts Options

	mu      sync.Mutex
	runtime *bootstrap.Runtime
	failure error
}

// boot 是交给 App 的 BootFunc，在窗口打开后的后台协程里跑。
func (b *bootRunner) boot(ctx context.Context, report func(string)) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = b.failed(ctx, fmt.Errorf("panic: %v", r))
		}
	}()
	rt, err := bootstrapDesktop(ctx, func(s bootstrap.Step) { report(string(s)) })
	if err != nil {
		return b.failed(ctx, err)
	}
	b.mu.Lock()
	b.runtime = rt
	b.mu.Unlock()

	report(string(bootstrap.StepServices))
	if b.opts.AfterBootstrap != nil {
		if err := b.opts.AfterBootstrap(ctx, rt); err != nil {
			return b.failed(ctx, fmt.Errorf("install desktop composition: %w", err))
		}
	}
	return nil
}

func (b *bootRunner) failed(ctx context.Context, err error) error {
	if b.opts.QuitOnBootFailure {
		b.mu.Lock()
		b.failure = err
		b.mu.Unlock()
		quitApp(ctx)
	}
	return err
}

// finish 在窗口关闭后收尾：初始化已经结束时释放 runtime；仍在初始化时不去动它，进程随即退出。
func (b *bootRunner) finish(a *app.App) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runtime != nil && a.BootStatus().Phase != app.BootPhaseBooting {
		b.runtime.Close()
	}
	if b.failure != nil {
		return fmt.Errorf("boot: %w", b.failure)
	}
	return nil
}

func newWailsOptions(a *app.App, assets fs.FS, goos, dataDir string) *options.App {
	// 渠道标记非法时标题留空：初始化会在第一步拒绝这种构建，并显示在失败页上。
	channel, _ := paths.CurrentChannel()

	appOptions := &options.App{
		Title:            channel.Identity().DisplayName,
		Width:            defaultWindowWidth,
		Height:           defaultWindowHeight,
		MinWidth:         minWindowWidth,
		MinHeight:        minWindowHeight,
		StartHidden:      true,
		AssetServer:      &assetserver.Options{Assets: assets},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup:        a.Startup,
		OnDomReady:       a.DomReady,
		OnShutdown:       a.Shutdown,
		OnBeforeClose:    a.OnBeforeClose,
		Mac: &mac.Options{
			TitleBar: mac.TitleBarHiddenInset(),
		},
		Bind:        []interface{}{a},
		DragAndDrop: &options.DragAndDrop{EnableFileDrop: true},
	}

	if !paths.IsDevMode() {
		appOptions.SingleInstanceLock = &options.SingleInstanceLock{
			UniqueId: singleInstanceUniqueID(dataDir),
			OnSecondInstanceLaunch: func(secondInstanceData options.SecondInstanceData) {
				logger.Default().Info("desktop.Run: second instance launch",
					zap.Strings("args", secondInstanceData.Args),
					zap.String("workingDirectory", secondInstanceData.WorkingDirectory))
			},
		}
	} else {
		// Wails dev only: the asset proxy dials vite and can hit a burst of
		// `connection reset by peer` on first load (upstream wails#4556, unfixed
		// in v2). Retry GET 5xx so the webview never lands on a black shell.
		appOptions.AssetServer.Middleware = devProxyRetryMiddleware
	}

	configurePlatformWindowOptions(appOptions, goos, channel.Identity())
	return appOptions
}

func singleInstanceUniqueID(dataDir string) string {
	sum := sha256.Sum256([]byte(dataDir))
	return "agentre-" + hex.EncodeToString(sum[:8])
}

func configurePlatformWindowOptions(appOptions *options.App, goos string, id paths.Identity) {
	// 关着这个选项时，Wails 在 macOS 上会往每个 iframe 里注入一行引用 window.wails 的脚本。隔离框里
	// 没有 window.wails，脚本报错，界面插件的内容就全部显示失败。右键菜单改由主页面自己关闭，见
	// frontend/src/lib/default-context-menu.ts。
	appOptions.EnableDefaultContextMenu = goos == "darwin"
	if goos != "windows" {
		return
	}
	appOptions.Frameless = true
	appOptions.Windows = &windows.Options{
		Theme:                             windows.SystemDefault,
		DisableFramelessWindowDecorations: false,
		WebviewUserDataPath:               webviewUserDataPath(id),
	}
}

// webviewUserDataPath keeps each channel's WebView2 storage apart. Every channel's
// executable is Agentre.exe, so Wails' default (%AppData%\<exe name>) would be shared.
// It follows the channel identity, not AGENTRE_DATA_DIR: an override only moves the
// data dir. An unresolvable config root leaves the Wails default rather than a
// relative path.
func webviewUserDataPath(id paths.Identity) string {
	root, err := userConfigDir()
	if err != nil || root == "" {
		logger.Default().Warn("desktop.webviewUserDataPath: user config dir unavailable, using WebView2 default", zap.Error(err))
		return ""
	}
	return filepath.Join(root, id.DataDirName, "WebView2")
}
