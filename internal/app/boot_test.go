package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newBootTestApp 是装了启动函数的 App：服务启动与收尾都换成计数，不碰真实服务。
func newBootTestApp(t *testing.T, boot BootFunc) (*App, *quitRecorder, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	a, rec := newQuitTestApp(t)
	var started, cleanups atomic.Int32
	a.startServicesHook = func(context.Context) { started.Add(1) }
	a.shutdownCleanup = func(context.Context) { cleanups.Add(1) }
	UseBoot(a, boot)
	return a, rec, &started, &cleanups
}

func waitBootSettled(t *testing.T, a *App) BootStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := a.BootStatus()
		if got.Phase != BootPhaseBooting {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("boot never settled: %+v", got)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStartupRunsTheInstalledBootBehindTheWindow(t *testing.T) {
	t.Run("Given nothing has started Then the status is booting with no step", func(t *testing.T) {
		got := (&App{}).BootStatus()
		if got.Phase != BootPhaseBooting || got.Step != "" || got.Error != "" {
			t.Fatalf("BootStatus() = %+v, want booting with no step", got)
		}
	})

	t.Run("Given every step succeeds When Startup runs Then steps are visible while booting and services start once boot is done", func(t *testing.T) {
		release := make(chan struct{})
		var a *App
		a, _, started, _ := newBootTestApp(t, func(_ context.Context, report func(string)) error {
			report("dataDir")
			report("migrate")
			<-release
			return nil
		})

		a.Startup(context.Background())
		deadline := time.Now().Add(5 * time.Second)
		for a.BootStatus().Step != "migrate" {
			if time.Now().After(deadline) {
				t.Fatalf("step never reached migrate: %+v", a.BootStatus())
			}
			time.Sleep(time.Millisecond)
		}
		if got := a.BootStatus(); got.Phase != BootPhaseBooting {
			t.Fatalf("while migrating: %+v, want booting", got)
		}
		if started.Load() != 0 {
			t.Fatal("services started before boot finished")
		}
		close(release)

		if got := waitBootSettled(t, a); got.Phase != BootPhaseReady {
			t.Fatalf("BootStatus = %+v, want ready", got)
		}
		if started.Load() != 1 {
			t.Fatalf("services started %d times, want 1", started.Load())
		}
	})

	failures := []struct {
		name      string
		boot      BootFunc
		services  func(context.Context)
		wantStep  string
		wantError string
	}{
		{
			name: "Given the migration fails Then the failure names that step and the error text",
			boot: func(_ context.Context, report func(string)) error {
				report("dataDir")
				report("migrate")
				return errors.New("run migrations: SQL logic error: table llm_providers already exists (1)")
			},
			wantStep:  "migrate",
			wantError: "run migrations: SQL logic error: table llm_providers already exists (1)",
		},
		{
			name: "Given opening the database panics Then the panic is reported on that step",
			boot: func(_ context.Context, report func(string)) error {
				report("database")
				panic("database is locked")
			},
			wantStep:  "database",
			wantError: "database is locked",
		},
		{
			name: "Given starting the services panics Then the panic is reported on the last step",
			boot: func(_ context.Context, report func(string)) error {
				report("services")
				return nil
			},
			services:  func(context.Context) { panic("chat service missing") },
			wantStep:  "services",
			wantError: "chat service missing",
		},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			a, _, started, cleanups := newBootTestApp(t, tc.boot)
			if tc.services != nil {
				a.startServicesHook = tc.services
			}

			a.Startup(context.Background())
			got := waitBootSettled(t, a)
			if got.Phase != BootPhaseFailed || got.Step != tc.wantStep {
				t.Fatalf("BootStatus = %+v, want failed on %q", got, tc.wantStep)
			}
			if !strings.Contains(got.Error, tc.wantError) {
				t.Fatalf("Error = %q, want it to contain %q", got.Error, tc.wantError)
			}
			if tc.services == nil && started.Load() != 0 {
				t.Fatal("services started after a failed boot")
			}

			a.Shutdown(context.Background())
			if cleanups.Load() != 0 {
				t.Fatal("shutdown cleaned up services that never started")
			}
		})
	}
}

func TestBootStatusDescribesTheBuildAndLocations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dataDir := filepath.Join(home, "Library", "agentre-test")
	t.Setenv("AGENTRE_DATA_DIR", dataDir)

	t.Run("Given the data dir is missing Then its path is shown under ~ and marked missing", func(t *testing.T) {
		got := (&App{}).BootStatus()
		wantData := filepath.Join("~", "Library", "agentre-test")
		if got.DataDir != wantData {
			t.Fatalf("DataDir = %q, want %q", got.DataDir, wantData)
		}
		if got.LogsDir != filepath.Join(wantData, "logs") {
			t.Fatalf("LogsDir = %q", got.LogsDir)
		}
		if got.DataDirExists {
			t.Fatal("DataDirExists = true for a missing directory")
		}
		if got.Platform != runtime.GOOS+"/"+runtime.GOARCH {
			t.Fatalf("Platform = %q", got.Platform)
		}
		if got.DisplayName == "" || got.Version == "" {
			t.Fatalf("DisplayName/Version empty: %+v", got)
		}
	})

	t.Run("Given the data dir exists Then it is marked present", func(t *testing.T) {
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if !(&App{}).BootStatus().DataDirExists {
			t.Fatal("DataDirExists = false for an existing directory")
		}
	})
}

func TestOpenDataDir(t *testing.T) {
	var opened []string
	prev := runOpenCmd
	runOpenCmd = func(_ string, args ...string) error {
		opened = append(opened, args[len(args)-1])
		return nil
	}
	t.Cleanup(func() { runOpenCmd = prev })

	t.Run("Given the data dir is missing When opening it Then it fails without creating it", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "absent")
		t.Setenv("AGENTRE_DATA_DIR", dataDir)
		if err := (&App{}).OpenDataDir(); err == nil {
			t.Fatal("OpenDataDir() = nil for a missing directory")
		}
		if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
			t.Fatalf("data dir was created: %v", err)
		}
		if len(opened) != 0 {
			t.Fatalf("opened %v, want nothing", opened)
		}
	})

	t.Run("Given the data dir exists When opening it Then the file manager opens it", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("AGENTRE_DATA_DIR", dataDir)
		if err := (&App{}).OpenDataDir(); err != nil {
			t.Fatalf("OpenDataDir() error = %v", err)
		}
		if len(opened) != 1 || opened[0] != dataDir {
			t.Fatalf("opened %v, want [%s]", opened, dataDir)
		}
	})
}

func TestConfirmQuitWorksAfterAFailedBoot(t *testing.T) {
	a, rec, _, _ := newBootTestApp(t, func(context.Context, func(string)) error {
		return errors.New("init keychain: denied")
	})
	a.forcedExitDelay = time.Hour
	ctx := context.WithValue(context.Background(), quitCtxKey{}, "wails")
	var quitCtx atomic.Value
	a.finalQuit = func(ctx context.Context) {
		quitCtx.Store(ctx)
		rec.quitOnce.Do(func() { close(rec.nativeQuit) })
	}

	// 失败页上的「退出」「重试」都走 ConfirmQuit：服务没启动过，也要经窗口上下文退出。
	a.Startup(ctx)
	waitBootSettled(t, a)
	a.ConfirmQuit()

	select {
	case <-rec.nativeQuit:
	case <-time.After(time.Second):
		t.Fatal("native quit was never requested")
	}
	if got, _ := quitCtx.Load().(context.Context); got == nil || got.Value(quitCtxKey{}) != "wails" {
		t.Fatal("native quit must go through the window context Startup received")
	}
}
