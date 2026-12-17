package scriptexec

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestOSRunner_EchoJSON(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter:    "sh",
		Command:        `printf '{"items":[],"state":{"k":"%s"}}' "$SCRIPT_STATE"`,
		Env:            map[string]string{"SCRIPT_STATE": "v1"},
		Timeout:        5 * time.Second,
		MaxOutputBytes: 64 * 1024,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(string(res.Stdout), `"k":"v1"`) {
		t.Fatalf("unexpected result: code=%d out=%s", res.ExitCode, res.Stdout)
	}
}

func TestOSRunner_NonZeroExit(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "echo oops 1>&2; exit 3", Timeout: 5 * time.Second, MaxOutputBytes: 1024,
	})
	if err != nil {
		t.Fatalf("non-zero exit should be reported in result, not err: %v", err)
	}
	if res.ExitCode != 3 || !strings.Contains(string(res.Stderr), "oops") {
		t.Fatalf("unexpected: code=%d stderr=%s", res.ExitCode, res.Stderr)
	}
}

func TestOSRunner_StdinIsPassedToScript(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "cat", Stdin: []byte(`[{"id":"e1"}]`),
		Timeout: 5 * time.Second, MaxOutputBytes: 1024,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != `[{"id":"e1"}]` {
		t.Fatalf("stdout = %q, want the stdin payload echoed back", got)
	}
}

// 空 stdin 与改动前一致：脚本读到 EOF，而不是挂住等输入。
func TestOSRunner_GivenNoStdin_ThenScriptReadsEOF(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "cat", Timeout: 5 * time.Second, MaxOutputBytes: 1024,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || len(res.Stdout) != 0 {
		t.Fatalf("unexpected: code=%d out=%q", res.ExitCode, res.Stdout)
	}
}

// 大 stdin + 从不读它的脚本：既不能失败（断管不是错误），也不能挂住。
func TestOSRunner_GivenScriptIgnoresLargeStdin_ThenCompletesWithoutError(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "echo done", Stdin: bytes.Repeat([]byte("x"), 8<<20),
		Timeout: 10 * time.Second, MaxOutputBytes: 1024,
	})
	if err != nil {
		t.Fatalf("ignored stdin must not fail the run: %v", err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) != "done" {
		t.Fatalf("unexpected: code=%d out=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

// 输出超上限必须能被调用方看出来：截断后的 stdout 不再是完整结果。
func TestOSRunner_GivenOutputOverCap_ThenTruncationIsReported(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "printf 'AAAAAAAAAAAAAAAAAAAA'",
		Timeout: 5 * time.Second, MaxOutputBytes: 10,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Stdout) != 10 || !res.StdoutTruncated {
		t.Fatalf("expected a capped + flagged stdout, got len=%d truncated=%v", len(res.Stdout), res.StdoutTruncated)
	}
}

func TestOSRunner_Timeout(t *testing.T) {
	if _, err := resolve("sh", ""); err != nil {
		t.Skip("sh unavailable")
	}
	r := NewOSRunner()
	res, err := r.Run(context.Background(), RunSpec{
		Interpreter: "sh", Command: "sleep 5", Timeout: 200 * time.Millisecond, MaxOutputBytes: 1024,
	})
	if err != nil {
		t.Fatalf("Run returned err (timeout should be in result, not err): %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut, got %+v", res)
	}
}
