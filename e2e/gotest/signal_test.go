//go:build !windows

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Given 一个用例把信号发给了整个进程组（gotest 自己也在里面），When go test 因此退出，
// Then gotest 不跟着死：仍给出摘要，写明信号与没跑完的用例，退出码非零。
func TestGotestSurvivesASignalSentToItsProcessGroup(t *testing.T) {
	out, code := runBuiltGotest(t, `echo '{"Action":"start","Package":"example.com/p"}'
echo '{"Action":"run","Package":"example.com/p","Test":"TestKillsTheGroup"}'
echo '{"Action":"output","Package":"example.com/p","Test":"TestKillsTheGroup","Output":"about to kill\n"}'
kill -INT 0
sleep 5
`, nil)
	if code <= 0 {
		t.Fatalf("exit code = %d, want a non-zero exit (not killed by the signal)\n%s", code, out)
	}
	for _, want := range []string{summaryHeader, "signal: interrupt", "package never reported a result", "TestKillsTheGroup", "about to kill"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not contain %q:\n%s", want, out)
		}
	}
}

// Given 信号只发给了 gotest，When 收到它，Then 转给 go test，由 go test 收尾并决定退出码。
func TestGotestForwardsASignalToGoTest(t *testing.T) {
	out, code := runBuiltGotest(t, `trap 'echo "stopped by TERM" >&2; exit 7' TERM
echo '{"Action":"start","Package":"example.com/p"}'
echo ready >&2
while kill -0 "$PPID" 2>/dev/null; do sleep 0.05; done
`, func(p *os.Process, _ *syncBuffer) { _ = p.Signal(syscall.SIGTERM) })
	if code != 7 {
		t.Fatalf("exit code = %d, want the child's 7\n%s", code, out)
	}
	if !strings.Contains(out, "received signal: terminated") || !strings.Contains(out, "stopped by TERM") {
		t.Errorf("output does not name the signal or lost the child's output:\n%s", out)
	}
}

// Given go test 不理会第一个信号，When 再来一个，Then 直接杀掉它，gotest 不会停不下来。
func TestGotestKillsAChildThatIgnoresTheFirstSignal(t *testing.T) {
	out, code := runBuiltGotest(t, `trap 'echo ignored >&2' INT
echo ready >&2
while kill -0 "$PPID" 2>/dev/null; do sleep 0.05; done
`, func(p *os.Process, out *syncBuffer) {
		_ = p.Signal(os.Interrupt)
		out.waitFor(t, "ignored\n")
		_ = p.Signal(os.Interrupt)
	})
	if code != 1 || !strings.Contains(out, "killed by a signal: signal: killed") {
		t.Fatalf("exit code = %d, want 1 and the kill named\n%s", code, out)
	}
}

// Given go 还没跑任何包就失败，只在 stderr 说了原因，When 它退出，Then 摘要里有那段原因。
func TestGotestSummaryKeepsStderrWhenNoPackageReported(t *testing.T) {
	out, code := runBuiltGotest(t, "echo 'go: no go.mod here' >&2\nexit 2\n", nil)
	_, summary, found := strings.Cut(out, summaryHeader)
	if code != 2 || !found || !strings.Contains(summary, "go: no go.mod here") {
		t.Fatalf("exit code = %d, want 2 and the reason in the summary\n%s", code, out)
	}
}

// runBuiltGotest 编译出真正的 gotest，在它自己的进程组里用假的 go 跑；onReady 在假 go 打出 ready
// 之后被调用一次。
// 一直等信号的假 go 用 kill -0 "$PPID" 当循环条件：gotest 先退出、没有管它时，它自己结束，不会一直空转。
func runBuiltGotest(t *testing.T, script string, onReady func(*os.Process, *syncBuffer)) (string, int) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "gotest")
	//nolint:gosec // G204: 只编译本包，输出到测试自己的临时目录。
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build gotest: %v\n%s", err, out)
	}
	fake := filepath.Join(dir, "bin")
	if err := os.Mkdir(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "go"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	//nolint:gosec // G204: 跑的是上面刚编译出来的 gotest。
	cmd := exec.Command(bin, "./...")
	cmd.Env = append(os.Environ(), "PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid // 刚建的进程组，只有 gotest 和假 go
	var waitErr error
	done := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	reaped := false
	t.Cleanup(func() {
		if !reaped { // 中途失败也不留下进程；已经回收的不再按组号杀，那个号可能已经是别人的
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-done
		}
	})
	if onReady != nil {
		out.waitFor(t, "ready\n")
		onReady(cmd.Process, out)
	}
	select {
	case <-done:
		reaped = true
		var exitErr *exec.ExitError
		if waitErr != nil && !errors.As(waitErr, &exitErr) {
			t.Fatal(waitErr)
		}
		return out.String(), cmd.ProcessState.ExitCode()
	case <-time.After(20 * time.Second):
		t.Fatalf("gotest did not stop:\n%s", out.String())
		return "", 0
	}
}

// syncBuffer 收集子进程的输出，可以等某段文字出现。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("%q never appeared:\n%s", text, b.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
