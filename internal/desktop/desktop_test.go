package desktop

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/agentre-hub/agentre/internal/app"
	"github.com/agentre-hub/agentre/internal/bootstrap"
	"github.com/agentre-hub/agentre/internal/pkg/paths"

	"github.com/wailsapp/wails/v2/pkg/options"
)

func swapBootSeams(t *testing.T) {
	t.Helper()
	originalBootstrap, originalWailsRun, originalQuit := bootstrapDesktop, runWails, quitApp
	t.Cleanup(func() {
		bootstrapDesktop, runWails, quitApp = originalBootstrap, originalWailsRun, originalQuit
	})
}

func TestRunOpensTheWindowBeforeBooting(t *testing.T) {
	swapBootSeams(t)
	var order []string
	bootstrapDesktop = func(context.Context, func(bootstrap.Step)) (*bootstrap.Runtime, error) {
		order = append(order, "bootstrap")
		return &bootstrap.Runtime{}, nil
	}
	runWails = func(opts *options.App) error {
		order = append(order, "window")
		if opts.OnStartup == nil || opts.OnShutdown == nil {
			t.Fatal("Startup / Shutdown must be wired: they run the boot and its cleanup")
		}
		return nil
	}

	a := app.NewApp(app.RuntimeModeHeadless)
	if err := Run(context.Background(), Options{App: a, Assets: fstest.MapFS{}, GOOS: "darwin"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// 窗口关闭前 OnStartup 没被调用：bootstrap 不能在 Run 里、窗口之前同步跑。
	if want := []string{"window"}; !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	if got := a.BootStatus().Phase; got != app.BootPhaseBooting {
		t.Fatalf("phase = %q, want booting (boot belongs to Startup)", got)
	}
}

func TestBootRunsBootstrapThenComposition(t *testing.T) {
	t.Run("Given every step succeeds Then bootstrap steps are forwarded and composition runs on the services step", func(t *testing.T) {
		swapBootSeams(t)
		runtime := &bootstrap.Runtime{}
		bootstrapDesktop = func(_ context.Context, progress func(bootstrap.Step)) (*bootstrap.Runtime, error) {
			progress(bootstrap.StepDataDir)
			progress(bootstrap.StepMigrate)
			return runtime, nil
		}
		var steps []string
		b := &bootRunner{opts: Options{AfterBootstrap: func(_ context.Context, got *bootstrap.Runtime) error {
			if got != runtime {
				t.Fatalf("AfterBootstrap runtime = %p, want %p", got, runtime)
			}
			steps = append(steps, "composition")
			return nil
		}}}

		if err := b.boot(context.Background(), func(s string) { steps = append(steps, s) }); err != nil {
			t.Fatalf("boot: %v", err)
		}
		if want := []string{"dataDir", "migrate", "services", "composition"}; !slices.Equal(steps, want) {
			t.Fatalf("steps = %v, want %v", steps, want)
		}
	})

	t.Run("Given bootstrap fails Then composition is skipped and the error is returned as is", func(t *testing.T) {
		swapBootSeams(t)
		migrateErr := errors.New("run migrations: SQL logic error: table llm_providers already exists (1)")
		bootstrapDesktop = func(context.Context, func(bootstrap.Step)) (*bootstrap.Runtime, error) {
			return nil, migrateErr
		}
		quitApp = func(context.Context) { t.Fatal("must not quit: the failure page waits for the user") }
		b := &bootRunner{opts: Options{AfterBootstrap: func(context.Context, *bootstrap.Runtime) error {
			t.Fatal("composition ran after a failed bootstrap")
			return nil
		}}}

		if err := b.boot(context.Background(), func(string) {}); err != migrateErr {
			t.Fatalf("boot error = %v, want %v", err, migrateErr)
		}
		if err := b.finish(app.NewApp()); err != nil {
			t.Fatalf("finish = %v, want nil", err)
		}
	})

	t.Run("Given bootstrap panics Then the panic becomes the boot error", func(t *testing.T) {
		swapBootSeams(t)
		bootstrapDesktop = func(context.Context, func(bootstrap.Step)) (*bootstrap.Runtime, error) {
			panic("database is locked")
		}
		err := (&bootRunner{}).boot(context.Background(), func(string) {})
		if err == nil || !strings.Contains(err.Error(), "database is locked") {
			t.Fatalf("boot error = %v, want the panic message", err)
		}
	})
}

func TestBootQuitsOnFailureWhenAsked(t *testing.T) {
	swapBootSeams(t)
	bootstrapDesktop = func(context.Context, func(bootstrap.Step)) (*bootstrap.Runtime, error) {
		return &bootstrap.Runtime{}, nil
	}
	var quits int
	quitApp = func(context.Context) { quits++ }
	isolationErr := errors.New("storage isolation")
	b := &bootRunner{opts: Options{
		QuitOnBootFailure: true,
		AfterBootstrap:    func(context.Context, *bootstrap.Runtime) error { return isolationErr },
	}}

	if err := b.boot(context.Background(), func(string) {}); !errors.Is(err, isolationErr) {
		t.Fatalf("boot error = %v, want it to wrap %v", err, isolationErr)
	}
	if quits != 1 {
		t.Fatalf("quit called %d times, want 1", quits)
	}
	if err := b.finish(app.NewApp()); !errors.Is(err, isolationErr) {
		t.Fatalf("Run's result = %v, want it to wrap %v", err, isolationErr)
	}
}

func TestRunBindsTheSuppliedAppInstance(t *testing.T) {
	originalBootstrap := bootstrapDesktop
	originalWailsRun := runWails
	t.Cleanup(func() {
		bootstrapDesktop = originalBootstrap
		runWails = originalWailsRun
	})

	supplied := app.NewApp(app.RuntimeModeHeadless)
	bootstrapDesktop = func(context.Context, func(bootstrap.Step)) (*bootstrap.Runtime, error) {
		return &bootstrap.Runtime{}, nil
	}
	runWails = func(opts *options.App) error {
		if len(opts.Bind) != 1 || opts.Bind[0] != supplied {
			t.Fatalf("Bind = %#v, want supplied app %p", opts.Bind, supplied)
		}
		return nil
	}

	if err := Run(context.Background(), Options{App: supplied, Assets: fstest.MapFS{}, GOOS: "darwin"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestNewWailsOptionsPreservesInteractiveDesktopBehavior(t *testing.T) {
	var assets fs.FS = fstest.MapFS{}

	t.Run("Given production mode Then single-instance locking is data-dir scoped", func(t *testing.T) {
		t.Setenv("devserver", "")
		opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "darwin", "/tmp/agentre-test")
		if opts.SingleInstanceLock == nil {
			t.Fatal("SingleInstanceLock is nil")
		}
		if opts.SingleInstanceLock.UniqueId != singleInstanceUniqueID("/tmp/agentre-test") {
			t.Fatalf("SingleInstanceLock.UniqueId = %q", opts.SingleInstanceLock.UniqueId)
		}
		if opts.OnBeforeClose == nil {
			t.Fatal("OnBeforeClose must be wired")
		}
		if !opts.StartHidden {
			t.Fatal("desktop must start hidden until the interactive frontend restores and shows it")
		}
		// The page loads only in the primary instance (on Linux Wails takes the lock after
		// OnStartup), so DomReady is what confirms primary for the startup card cleanup.
		if opts.OnDomReady == nil {
			t.Fatal("OnDomReady must be wired")
		}
	})

	t.Run("Given Wails dev Then the lock is omitted", func(t *testing.T) {
		t.Setenv("devserver", "localhost:34115")
		opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "darwin", "/tmp/agentre-test")
		if opts.SingleInstanceLock != nil {
			t.Fatal("SingleInstanceLock should be nil in Wails dev mode")
		}
	})
}

func TestNewWailsOptionsTitleComesFromChannelIdentity(t *testing.T) {
	var assets fs.FS = fstest.MapFS{}

	for _, tc := range []struct {
		channel   paths.Channel
		devserver string
		want      string
	}{
		{paths.ChannelStable, "", "Agentre"},
		{paths.ChannelBeta, "", "Agentre Beta"},
		{paths.ChannelNightly, "", "Agentre Nightly"},
		{paths.ChannelDev, "", "Agentre Dev"},
		// Wails dev is a run mode, not a channel: it must not rename a stable build.
		{paths.ChannelStable, "localhost:34115", "Agentre"},
	} {
		t.Run("Given channel "+string(tc.channel)+" and devserver "+tc.devserver+" Then title is "+tc.want, func(t *testing.T) {
			t.Setenv("devserver", tc.devserver)
			paths.SetBuildChannelForTest(t, string(tc.channel))
			opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "darwin", "/tmp/agentre-test")
			if opts.Title != tc.want {
				t.Fatalf("Title = %q, want %q", opts.Title, tc.want)
			}
		})
	}
}

func TestNewWailsOptionsSeparatesWebView2StoragePerChannel(t *testing.T) {
	var assets fs.FS = fstest.MapFS{}
	original := userConfigDir
	t.Cleanup(func() { userConfigDir = original })
	root := filepath.Join(t.TempDir(), "Roaming")
	userConfigDir = func() (string, error) { return root, nil }

	seen := map[string]paths.Channel{}
	for _, c := range paths.AllChannels() {
		t.Run("Given channel "+string(c)+" on windows Then WebView2 data lives under the channel data dir name", func(t *testing.T) {
			paths.SetBuildChannelForTest(t, string(c))
			// A data-dir override only moves the database, not the channel's other identity.
			opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "windows", "/tmp/override")
			if opts.Windows == nil {
				t.Fatal("Windows options are nil")
			}
			want := filepath.Join(root, c.Identity().DataDirName, "WebView2")
			if opts.Windows.WebviewUserDataPath != want {
				t.Fatalf("WebviewUserDataPath = %q, want %q", opts.Windows.WebviewUserDataPath, want)
			}
			if other, dup := seen[want]; dup {
				t.Fatalf("channels %s and %s share WebView2 storage %q", other, c, want)
			}
			seen[want] = c
		})
	}

	t.Run("Given the config root cannot be resolved Then Wails falls back to its default instead of a relative path", func(t *testing.T) {
		paths.SetBuildChannelForTest(t, string(paths.ChannelBeta))
		userConfigDir = func() (string, error) { return "", errors.New("no home") }
		opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "windows", "/tmp/x")
		if opts.Windows.WebviewUserDataPath != "" {
			t.Fatalf("WebviewUserDataPath = %q, want empty", opts.Windows.WebviewUserDataPath)
		}
	})

	t.Run("Given darwin Then no Windows options are set", func(t *testing.T) {
		opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), assets, "darwin", "/tmp/x")
		if opts.Windows != nil {
			t.Fatalf("Windows options = %#v, want nil", opts.Windows)
		}
	})
}

// Wails 在 macOS 上关闭默认右键菜单的办法，是往每个 iframe 里注入一行引用 window.wails 的脚本；
// 隔离框里没有 window.wails，脚本一执行就报错，界面插件的内容全部显示成「没能加载」。
// 主页面自己关闭右键菜单，见 frontend/src/lib/default-context-menu.ts。
func TestNewWailsOptionsKeepsWailsScriptsOutOfFramesOnDarwin(t *testing.T) {
	for goos, want := range map[string]bool{"darwin": true, "linux": false, "windows": false} {
		t.Run("Given "+goos, func(t *testing.T) {
			opts := newWailsOptions(app.NewApp(app.RuntimeModeInteractive), fstest.MapFS{}, goos, "/tmp/x")
			if opts.EnableDefaultContextMenu != want {
				t.Fatalf("EnableDefaultContextMenu = %v, want %v", opts.EnableDefaultContextMenu, want)
			}
		})
	}
}
