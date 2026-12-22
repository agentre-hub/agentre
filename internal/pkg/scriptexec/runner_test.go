package scriptexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolve_UnknownInterpreter(t *testing.T) {
	if _, err := resolve("ruby", ""); !errors.Is(err, errUnknownInterpreter) {
		t.Fatalf("expected errUnknownInterpreter, got %v", err)
	}
}

func TestResolve_KnownInterpreterShape(t *testing.T) {
	// sh 在类 Unix CI 一定在；不在则跳过（Windows）。
	in, err := resolve("sh", "")
	if errors.Is(err, errInterpreterNotInstalled) {
		t.Skip("sh not installed on this platform")
	}
	if err != nil {
		t.Fatalf("Resolve sh: %v", err)
	}
	if in.Bin == "" || in.Ext != ".sh" {
		t.Fatalf("unexpected interp: %+v", in)
	}
}

func TestResolve_PwshArgs(t *testing.T) {
	in, err := resolve("pwsh", "")
	if errors.Is(err, errInterpreterNotInstalled) {
		t.Skip("pwsh not installed")
	}
	if err != nil {
		t.Fatalf("Resolve pwsh: %v", err)
	}
	if len(in.Args) == 0 || in.Args[len(in.Args)-1] != "-File" {
		t.Fatalf("pwsh should pass -File before script path: %+v", in.Args)
	}
}

func TestProbe_DarwinHidesWindowsOnly(t *testing.T) {
	got := Probe("darwin")
	keys := map[string]Available{}
	for _, a := range got {
		keys[a.Key] = a
	}
	for _, win := range []string{"cmd", "powershell"} {
		if _, ok := keys[win]; ok {
			t.Errorf("Probe(darwin) should hide windows-only %q", win)
		}
	}
	if _, ok := keys["sh"]; !ok {
		t.Fatal("Probe(darwin) should list sh")
	}
	if runtime.GOOS != "windows" && (!keys["sh"].Installed || keys["sh"].Path == "") {
		t.Errorf("sh should resolve on unix CI, got %+v", keys["sh"])
	}
}

func TestProbe_WindowsListsCmd(t *testing.T) {
	got := Probe("windows")
	var hasCmd bool
	for _, a := range got {
		if a.Key == "cmd" {
			hasCmd = true
		}
	}
	if !hasCmd {
		t.Error("Probe(windows) should list cmd")
	}
}

func TestResolve_PathOverrideUsesGivenBinary(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not on PATH")
	}
	in, err := resolve("python", sh) // 借 sh 当 python 二进制,验证「路径覆盖」生效
	if err != nil {
		t.Fatalf("Resolve override: %v", err)
	}
	if in.Bin != sh {
		t.Errorf("Bin = %q, want override %q", in.Bin, sh)
	}
	if in.Ext != ".py" {
		t.Errorf("Ext = %q, want preset .py", in.Ext) // args/ext 仍取自预设
	}
}

func TestResolve_PathOverrideMissingFile(t *testing.T) {
	_, err := resolve("python", "/no/such/bin")
	if !errors.Is(err, errInterpreterNotInstalled) {
		t.Errorf("err = %v, want errInterpreterNotInstalled", err)
	}
}

// 从 Dock / Finder 启动的桌面端只继承 launchd 的最小 PATH，解释器却常装在 ~/.local/bin、
// Homebrew 一类目录里：探测与执行都要用补全后的 PATH。
func TestInterpreters_GivenMinimalLaunchdPATH_ThenUserToolDirsAreSearched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("launchd-style PATH is a Unix concern")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	pwsh := filepath.Join(bin, "pwsh")
	if err := os.WriteFile(pwsh, []byte("#!/bin/sh\necho from-user-bin\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")

	var got Available
	for _, a := range Probe(runtime.GOOS) {
		if a.Key == "pwsh" {
			got = a
		}
	}
	if !got.Installed {
		t.Errorf("Probe pwsh = %+v, want installed", got)
	}
	if _, err := resolve("pwsh", ""); err != nil {
		t.Errorf("resolve pwsh: %v", err)
	}

	res, err := NewOSRunner().Run(context.Background(), RunSpec{Interpreter: "sh", Command: `echo "$PATH"`})
	if err != nil {
		t.Fatal(err)
	}
	dirs := filepath.SplitList(strings.TrimSpace(string(res.Stdout)))
	if dirs[0] != "/usr/bin" {
		t.Errorf("script PATH starts with %q, want the inherited order kept", dirs[0])
	}
	found := false
	for _, d := range dirs {
		found = found || d == bin
	}
	if !found {
		t.Errorf("script PATH %v misses %s", dirs, bin)
	}
}
