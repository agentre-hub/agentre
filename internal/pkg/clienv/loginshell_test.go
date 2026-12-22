package clienv

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeShell(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("login shells are a Unix concept")
	}
	p := filepath.Join(t.TempDir(), "sh")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return p
}

// 假 shell：最后一个参数是要执行的命令。
const runLastArg = `for last; do :; done; eval "$last"`

func TestReadShellPath(t *testing.T) {
	t.Run("启动文件打印的内容不混进 PATH", func(t *testing.T) {
		shell := writeShell(t, `echo "Welcome back!"; PATH=/from/rc:/bin; `+runLastArg+`; echo bye`)
		assert.Equal(t, "/from/rc:/bin", readShellPath(shell, true, 5*time.Second))
	})
	t.Run("启动文件留下占着标准输出的后台进程，仍及时返回", func(t *testing.T) {
		shell := writeShell(t, `PATH=/from/rc:/bin; sleep 20 & `+runLastArg)
		start := time.Now()
		assert.Equal(t, "/from/rc:/bin", readShellPath(shell, true, 10*time.Second))
		assert.Less(t, time.Since(start), 8*time.Second)
	})
	t.Run("超时回空，不等 shell 起的子进程", func(t *testing.T) {
		shell := writeShell(t, `sleep 20; `+runLastArg)
		start := time.Now()
		assert.Empty(t, readShellPath(shell, true, 200*time.Millisecond))
		assert.Less(t, time.Since(start), 8*time.Second)
	})
}

func TestProbeShells(t *testing.T) {
	// 只在交互模式（-i）下才加目录，与只写在 .zshrc / .bashrc 里的 PATH 同形。
	rcOnly := `case " $* " in *" -i "*) PATH=/from/rc:/bin;; *) PATH=/login/only:/bin;; esac; ` + runLastArg

	t.Run("读得到只写在交互启动文件里的 PATH", func(t *testing.T) {
		path, final := probeShells([]string{writeShell(t, rcOnly)})
		assert.Equal(t, "/from/rc:/bin", path)
		assert.True(t, final)
	})
	t.Run("交互模式失败时退回登录模式，结果不算最终", func(t *testing.T) {
		shell := writeShell(t, `case " $* " in *" -i "*) exit 1;; esac; PATH=/login/only:/bin; `+runLastArg)
		path, final := probeShells([]string{shell})
		assert.Equal(t, "/login/only:/bin", path)
		assert.False(t, final)
	})
	t.Run("用户的 shell 答不出时用后备 shell，结果不算最终", func(t *testing.T) {
		path, final := probeShells([]string{writeShell(t, "exit 1"), writeShell(t, "PATH=/fallback; "+runLastArg)})
		assert.Equal(t, "/fallback", path)
		assert.False(t, final)
	})
	t.Run("没有可用的 shell（Windows）不再重试", func(t *testing.T) {
		path, final := probeShells(nil)
		assert.Empty(t, path)
		assert.True(t, final)
	})
}

func TestShellPathCache(t *testing.T) {
	newCache := func(answers ...struct {
		path  string
		final bool
	}) (*shellPathCache, *atomic.Int64, *atomic.Int64) {
		var calls, clock atomic.Int64
		return &shellPathCache{
			now: func() time.Time { return time.Unix(clock.Load(), 0) },
			probe: func() (string, bool) {
				a := answers[min(int(calls.Add(1)), len(answers))-1]
				return a.path, a.final
			},
		}, &calls, &clock
	}
	type answer = struct {
		path  string
		final bool
	}
	retrySeconds := int64(shellPathRetryInterval/time.Second) + 1

	t.Run("拿到最终结果后不再起 shell", func(t *testing.T) {
		c, calls, clock := newCache(answer{"/a", true})
		assert.Equal(t, "/a", c.get())
		clock.Add(retrySeconds)
		assert.Equal(t, "/a", c.get())
		assert.EqualValues(t, 1, calls.Load())
	})
	t.Run("第一次没读到，过了间隔会在后台补上", func(t *testing.T) {
		c, calls, clock := newCache(answer{"", false}, answer{"/late", true})
		assert.Empty(t, c.get())
		assert.Empty(t, c.get())
		assert.EqualValues(t, 1, calls.Load(), "间隔内不重试")
		clock.Add(retrySeconds)
		assert.Eventually(t, func() bool { return c.get() == "/late" }, 5*time.Second, 5*time.Millisecond)
	})
	t.Run("重试答空时保留已有结果，且次数有上限", func(t *testing.T) {
		c, calls, clock := newCache(answer{"/login", false}, answer{"", false})
		assert.Equal(t, "/login", c.get())
		for range shellPathMaxRetries + 3 {
			clock.Add(retrySeconds)
			before := calls.Load()
			assert.Equal(t, "/login", c.get())
			if before <= shellPathMaxRetries {
				require.Eventually(t, func() bool { return calls.Load() == before+1 && !c.busy() }, 5*time.Second, time.Millisecond)
			}
		}
		assert.EqualValues(t, 1+shellPathMaxRetries, calls.Load())
	})
}
