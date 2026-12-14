package scriptexec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

type osScriptRunner struct{}

// NewOSRunner 返回真起子进程的生产实现。
func NewOSRunner() ScriptRunner { return &osScriptRunner{} }

func (osScriptRunner) Run(ctx context.Context, spec RunSpec) (*RunResult, error) {
	in, err := resolve(spec.Interpreter, spec.InterpreterPath)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "agentre-script-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "script"+in.Ext)
	if err := os.WriteFile(file, []byte(spec.Command), 0o600); err != nil {
		return nil, err
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := append(append([]string{}, in.Args...), file)
	//nolint:gosec // G204: 按设计执行用户自定义脚本；解释器经 Resolve allowlist 校验,脚本本就是自动化的功能本体。
	cmd := exec.CommandContext(runCtx, in.Bin, args...)
	cmd.Env = append(os.Environ(), envSlice(spec.Env)...)
	cliprocess.ApplyProcessGroup(cmd) // 平台钩子：独立进程组

	limit := spec.MaxOutputBytes
	if limit <= 0 {
		limit = 256 * 1024
	}
	var outBuf, errBuf bytes.Buffer
	outW := &cappedWriter{w: &outBuf, max: limit}
	errW := &cappedWriter{w: &errBuf, max: limit}
	cmd.Stdout = outW
	cmd.Stderr = errW

	// stdin 走临时文件而不是管道：脚本不读 stdin 时管道写端会 EPIPE，os/exec 在
	// Unix 上会把它当成 Wait 的错误。文件既不会断管也不会阻塞，脚本读不读都行。
	if len(spec.Stdin) > 0 {
		stdinPath := filepath.Join(dir, "stdin.json")
		if err := os.WriteFile(stdinPath, spec.Stdin, 0o600); err != nil {
			return nil, err
		}
		f, ferr := os.Open(stdinPath) //nolint:gosec // G304: 路径由本函数刚在私有临时目录里创建
		if ferr != nil {
			return nil, ferr
		}
		defer func() { _ = f.Close() }()
		cmd.Stdin = f
	}

	start := time.Now()
	cmd.Cancel = func() error { return cliprocess.KillProcessTree(cmd.Process) } // 超时/取消时杀整组
	runErr := cmd.Run()
	dur := time.Since(start)

	res := &RunResult{
		Stdout:          outBuf.Bytes(),
		Stderr:          errBuf.Bytes(),
		Duration:        dur,
		TimedOut:        errors.Is(runCtx.Err(), context.DeadlineExceeded),
		StdoutTruncated: outW.truncated,
		StderrTruncated: errW.truncated,
	}
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
		res.ExitCode = 0
	case errors.As(runErr, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	default:
		res.ExitCode = -1
		if !res.TimedOut {
			return res, runErr // 真正的起进程失败（非退出码/非超时）
		}
	}
	return res, nil
}

func envSlice(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// cappedWriter 截断超限输出但继续吞剩余字节避免子进程阻塞，并记下发生过截断。
type cappedWriter struct {
	w         io.Writer
	max       int
	written   int
	truncated bool
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.written >= c.max {
		c.truncated = true
		return len(p), nil
	}
	room := c.max - c.written
	if len(p) > room {
		_, _ = c.w.Write(p[:room])
		c.written = c.max
		c.truncated = true
		return len(p), nil
	}
	n, err := c.w.Write(p)
	c.written += n
	return n, err
}
