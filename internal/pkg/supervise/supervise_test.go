package supervise

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	helperRoleEnv = "SUPERVISE_TEST_ROLE"
	helperPIDEnv  = "SUPERVISE_TEST_PID_DIR"

	roleGrandchild  = "grandchild"
	roleSpawn       = "spawn"
	roleSpawnExit   = "spawn-exit"
	roleEcho        = "echo"
	roleShout       = "shout"
	roleEnv         = "env"
	roleCrashStderr = "crash-stderr"

	// shoutSecret 是被守护进程写进输出的密钥形状的值,日志里不该原样出现。
	shoutSecret = "sk-live-abcdef"
)

// TestMain 让测试二进制兼任被守护的子进程:角色由环境变量指定。子进程还会自己再派生
// 一个孙进程 —— 收尾必须把两个都带走,否则跑一次测试就在这台机器上留下孤儿。
func TestMain(m *testing.M) {
	if role := os.Getenv(helperRoleEnv); role != "" {
		runHelper(role)
		return
	}
	os.Exit(m.Run())
}

func runHelper(role string) {
	switch {
	case strings.HasPrefix(role, "exit:"):
		code, err := strconv.Atoi(strings.TrimPrefix(role, "exit:"))
		if err != nil {
			os.Exit(2)
		}
		os.Exit(code)
	case role == roleEcho:
		// MCP stdio 的形状:读一行、回一行,再从 stderr 写一行诊断。
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		_, _ = fmt.Fprintf(os.Stdout, "out:%s", line)
		_, _ = fmt.Fprintf(os.Stderr, "err:%s", line)
		sleepForever()
	case role == roleShout:
		_, _ = fmt.Fprintf(os.Stdout, "stdout %s\n", shoutSecret)
		_, _ = fmt.Fprintf(os.Stderr, "stderr %s\n", shoutSecret)
		os.Exit(0)
	case role == roleEnv:
		for _, item := range os.Environ() {
			_, _ = fmt.Fprintln(os.Stdout, item)
		}
		os.Exit(0)
	case role == roleCrashStderr:
		_, _ = fmt.Fprintln(os.Stderr, "fatal: boom-before-exit")
		os.Exit(1)
	case role == roleGrandchild:
		writeHelperPID("grandchild.pid")
		sleepForever()
	case role == roleSpawn:
		// 孙进程还是这个测试二进制,靠角色环境变量走孙进程那条分支。
		grandchild := exec.Command(os.Args[0]) //nolint:gosec // G204: 孙进程就是测试二进制本身。
		grandchild.Env = withRole(roleGrandchild)
		if err := grandchild.Start(); err != nil {
			os.Exit(2)
		}
		writeHelperPID("child.pid")
		sleepForever()
	case role == roleSpawnExit:
		// 孙进程继承 stdout/stderr 管道写端,然后直接子进程立刻非零退出。
		grandchild := exec.Command(os.Args[0]) //nolint:gosec // G204: 孙进程就是测试二进制本身。
		grandchild.Env = withRole(roleGrandchild)
		grandchild.Stdout = os.Stdout
		grandchild.Stderr = os.Stderr
		if err := grandchild.Start(); err != nil {
			os.Exit(2)
		}
		appendHelperPID("grandchild.pids", grandchild.Process.Pid)
		os.Exit(1)
	default:
		os.Exit(2)
	}
}

func sleepForever() {
	for {
		time.Sleep(time.Hour)
	}
}

// withRole 换掉继承来的角色而不是再追加一个:同名两份环境变量谁生效是实现细节。
func withRole(role string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, item := range os.Environ() {
		if strings.HasPrefix(item, helperRoleEnv+"=") {
			continue
		}
		env = append(env, item)
	}
	return append(env, helperRoleEnv+"="+role)
}

func writeHelperPID(name string) {
	dir := os.Getenv(helperPIDEnv)
	if dir == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // G703: 目录来自测试自己的临时目录。
}

func appendHelperPID(name string, pid int) {
	dir := os.Getenv(helperPIDEnv)
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: 目录来自测试自己的临时目录。
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%d\n", pid)
	_ = f.Close()
}

// stateLog 记下守护进程报告的每一次状态变化。
type stateLog struct {
	mu     sync.Mutex
	states []State
}

func (l *stateLog) on(s State) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.states = append(l.states, s)
}

func (l *stateLog) count(kind StateKind) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.states {
		if s.Kind == kind {
			n++
		}
	}
	return n
}

// waitFor 等到指定状态出现并把它交回来。
func (l *stateLog) waitFor(t *testing.T, kind StateKind) State {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		for _, s := range l.states {
			if s.Kind == kind {
				l.mu.Unlock()
				return s
			}
		}
		l.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等了 10 秒也没等到状态 %s", kind)
	return State{}
}

// waitRunning 等到第 n 次进入 running。
func (l *stateLog) waitRunning(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for l.count(StateRunning) < n {
		if time.Now().After(deadline) {
			t.Fatalf("等了 10 秒也只看到 %d 次 running,想要 %d 次", l.count(StateRunning), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func helperSpec(role string) Spec {
	return Spec{Command: os.Args[0], Env: []string{helperRoleEnv + "=" + role}}
}

// Given 守护方自己要记一条说明, When 追加到日志, Then 它和子进程输出一样会被遮盖,
// 并补上换行。
func TestProcess_GivenASupervisorNote_WhenAppending_ThenItLandsInTheRedactedLog(t *testing.T) {
	p := New(Spec{Command: "agentre-supervise-unused", Secrets: []string{shoutSecret}})

	p.AppendLog("retry with token " + shoutSecret)

	assert.Equal(t, "retry with token "+string(redactedMark)+"\n", p.Log())
}

// Given 一个找不到的命令, When 启动, Then 立刻报 ErrCommandNotFound 且不重试。
//
// 缺运行环境(没装 Node.js)重试多少次都一样,只会把状态刷成一串没有信息量的重试;
// 调用方要能据此直接显示「缺少运行环境」。
func TestProcess_GivenAMissingCommand_WhenStarting_ThenItFailsWithoutRetrying(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("exit:0")
	spec.Command = "agentre-supervise-no-such-binary"
	spec.Restart = true
	spec.Backoff = func(int) time.Duration { return 0 }
	spec.OnState = states.on
	p := New(spec)

	err := p.Start(context.Background())

	require.ErrorIs(t, err, ErrCommandNotFound)
	assert.Contains(t, err.Error(), spec.Command)
	assert.Equal(t, StateFailed, p.State().Kind)
	assert.Equal(t, CauseCommandNotFound, p.State().Cause)
	assert.Contains(t, p.State().Detail, spec.Command)
	time.Sleep(50 * time.Millisecond)
	assert.Zero(t, states.count(StateRunning), "找不到命令不该重试")
}

// Given 一个无法执行的命令文件(权限不足), When 启动, Then 失败原因是 start_failed 并带原始错误。
func TestProcess_GivenANonExecutableFile_WhenStarting_ThenCauseIsStartFailed(t *testing.T) {
	nonExec := filepath.Join(t.TempDir(), "not-exec")
	require.NoError(t, os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o600))
	states := &stateLog{}
	p := New(Spec{Command: nonExec, OnState: states.on})

	err := p.Start(context.Background())

	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrCommandNotFound)
	assert.Equal(t, StateFailed, p.State().Kind)
	assert.Equal(t, CauseStartFailed, p.State().Cause)
	assert.NotEmpty(t, p.State().Detail)
}

// Given 宿主环境里带着敏感变量, When 启动子进程, Then 敏感变量不会泄露给子进程,
// 而白名单变量与 Spec.Env 会传进去。
func TestProcess_GivenHostSecretsInEnv_WhenStarting_ThenOnlyAllowListedAndSpecEnvReachChild(t *testing.T) {
	t.Setenv("AGENTRE_CTL_TOKEN", "host-ctl-secret-value")
	t.Setenv("OPENAI_API_KEY", "sk-host-secret-value")
	t.Setenv("LC_ALL", "C")

	states := &stateLog{}
	spec := helperSpec(roleEnv)
	spec.Env = append(spec.Env, "PLUGIN_CUSTOM=present")
	spec.OnState = states.on
	p := New(spec)

	require.NoError(t, p.Start(context.Background()))
	states.waitFor(t, StateStopped)

	out := p.Log()
	assert.NotContains(t, out, "AGENTRE_CTL_TOKEN")
	assert.NotContains(t, out, "host-ctl-secret-value")
	assert.NotContains(t, out, "OPENAI_API_KEY")
	assert.NotContains(t, out, "sk-host-secret-value")
	assert.Contains(t, out, "PLUGIN_CUSTOM=present")
	assert.Contains(t, out, "LC_ALL=C")
	assert.Contains(t, out, "PATH=")
}

// Given 一个一启动就退出的进程, When 10 分钟里第 4 次退出, Then 停在 failed 不再重启。
func TestProcess_GivenAChildThatKeepsExiting_WhenTheFourthExitFallsInsideTheWindow_ThenItStopsRetrying(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("exit:7")
	spec.Restart = true
	spec.Backoff = func(int) time.Duration { return 0 }
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	failed := states.waitFor(t, StateFailed)

	assert.Equal(t, 7, failed.ExitCode)
	assert.Equal(t, CauseGaveUp, failed.Cause)
	assert.NotEmpty(t, failed.Detail)
	assert.Equal(t, maxExits, states.count(StateRunning), "崩溃窗口满了就不再重启")
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, maxExits, states.count(StateRunning), "停下之后不能再自己起来")
}

// Given 一个「应该一直在」的进程干净退出(退出码 0), When 它退出, Then 也算意外并重连:
// 自己退出就等于悄悄消失,不重连没人会知道。
func TestProcess_GivenARestartProcessExitingCleanly_WhenItExits_ThenItRestarts(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("exit:0")
	spec.Restart = true
	spec.Backoff = func(int) time.Duration { return 0 }
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))

	states.waitRunning(t, 2)
}

// Given 三次退出都落在崩溃窗口之前, When 下一次退出才落进窗口, Then 继续重连。
//
// 窗口是滑动的:很久以前的那几次不该算到这次头上,否则一个每天早上崩一次的插件会在
// 第四天被永久停掉。
func TestProcess_GivenThreeExitsOlderThanTheWindow_WhenTheNextExitArrives_ThenItKeepsRestarting(t *testing.T) {
	clock := newFakeClock(t)
	states := &stateLog{}
	spec := helperSpec("exit:1")
	spec.Restart = true
	spec.Clock = clock
	var mu sync.Mutex
	var attempts []int
	spec.Backoff = func(attempt int) time.Duration {
		mu.Lock()
		attempts = append(attempts, attempt)
		n := len(attempts)
		mu.Unlock()
		if n < 3 {
			return 0
		}
		return time.Minute
	}
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	states.waitRunning(t, 3)

	clock.waitTimer(t)
	clock.advance(11 * time.Minute)
	clock.release(t)
	states.waitRunning(t, 4)

	clock.waitTimer(t)
	clock.release(t)
	states.waitRunning(t, 5)

	assert.Zero(t, states.count(StateFailed), "窗口之外的旧退出不该把进程停掉")
	mu.Lock()
	got := append([]int(nil), attempts...)
	mu.Unlock()
	// 窗口滑过之后,第 4 次退出的退避档位必须回到 1,而不是一直累加到 60 秒。
	assert.Equal(t, []int{1, 2, 3, 1}, got[:4])
}

// Given 进程正在退避等待重连, When 用户停止, Then 退避被取消、不再重启,只报一次 stopped 且绝不报 failed。
func TestProcess_GivenABackoffWait_WhenStopping_ThenItDoesNotRestart(t *testing.T) {
	clock := newFakeClock(t)
	states := &stateLog{}
	spec := helperSpec("exit:1")
	spec.Restart = true
	spec.Clock = clock
	spec.Backoff = func(int) time.Duration { return time.Minute }
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	states.waitRunning(t, 1)
	clock.waitTimer(t)

	require.NoError(t, p.Stop(context.Background()))

	assert.Equal(t, StateStopped, p.State().Kind)
	assert.Equal(t, 1, states.count(StateStopped))
	assert.Zero(t, states.count(StateFailed))
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, states.count(StateRunning), "停止之后不该再起一次")
}

// Given Start 与 Stop 并发竞态, When 循环反复触发, Then 始终只报一次 stopped、从不报 failed 且无数据竞态。
func TestProcess_GivenConcurrentStartAndStop_WhenRacedInALoop_ThenStoppedOnceAndNeverFailed(t *testing.T) {
	for range 30 {
		states := &stateLog{}
		spec := helperSpec(roleEcho)
		spec.PipeStdio = true
		spec.OnState = states.on
		p := New(spec)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = p.Start(context.Background())
		}()
		go func() {
			defer wg.Done()
			_ = p.Stop(context.Background())
		}()
		wg.Wait()

		// 如果 Stop 抢在 Start 拿锁之前返回了,这里兜底停掉已经起来的进程。
		require.NoError(t, p.Stop(context.Background()))
		assert.Equal(t, StateStopped, p.State().Kind)
		assert.Zero(t, states.count(StateFailed))
		assert.Equal(t, 1, states.count(StateStopped))
	}
}

// Given PipeStdio 子进程在崩溃前立刻往 stderr 写一行, When 它退出, Then 这行日志一定在 Log() 里不丢失。
func TestProcess_GivenPipeStdioChildCrashing_WhenWritingStderrBeforeExit_ThenLastLineIsAlwaysInLog(t *testing.T) {
	for range 15 {
		states := &stateLog{}
		spec := helperSpec(roleCrashStderr)
		spec.PipeStdio = true
		spec.OnState = states.on
		p := New(spec)

		require.NoError(t, p.Start(context.Background()))
		failed := states.waitFor(t, StateFailed)
		assert.Equal(t, CauseExited, failed.Cause)
		assert.Equal(t, 1, failed.ExitCode)
		assert.Contains(t, p.Log(), "fatal: boom-before-exit")
	}
}

// Given 崩溃窗口已经满了, When 用户点重试, Then 计数清零、重新启动。
func TestProcess_GivenAFilledCrashWindow_WhenRetrying_ThenItStartsAgain(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("exit:1")
	spec.Restart = true
	spec.Backoff = func(int) time.Duration { return 0 }
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	states.waitFor(t, StateFailed)
	require.Equal(t, maxExits, states.count(StateRunning))

	p.Retry()

	states.waitRunning(t, maxExits+1)
}

// Given 一个 MCP stdio 形状的插件进程, When 调用方写一行读一行, Then stdin/stdout 归
// 调用方,只有 stderr 进日志,日志里的密钥被遮盖。
func TestProcess_GivenAPipeStdioChild_WhenExchangingALine_ThenOnlyStderrReachesTheLog(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("echo")
	spec.PipeStdio = true
	spec.Secrets = []string{shoutSecret}
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	require.NotNil(t, p.Stdin())
	require.NotNil(t, p.Stdout())

	_, err := io.WriteString(p.Stdin(), shoutSecret+"\n")
	require.NoError(t, err)
	line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "out:"+shoutSecret+"\n", line, "stdout 是协议流,不经过日志")

	require.Eventually(t, func() bool {
		return strings.Contains(p.Log(), "err:")
	}, 5*time.Second, 5*time.Millisecond)
	assert.NotContains(t, p.Log(), shoutSecret)
	assert.NotContains(t, p.Log(), "out:", "stdout 不该被记进日志")
}

// Given 一个应用(不接管 stdio), When 子进程往两个流都写, Then 两行都进日志、密钥被
// 遮盖,退出码 0 让它停在 stopped。
func TestProcess_GivenAnAppWritingBothStreams_WhenItExitsCleanly_ThenBothReachTheRedactedLog(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("shout")
	spec.Secrets = []string{shoutSecret}
	spec.OnState = states.on
	p := New(spec)

	require.NoError(t, p.Start(context.Background()))
	stopped := states.waitFor(t, StateStopped)

	assert.Equal(t, StateStopped, stopped.Kind)
	assert.Equal(t, 0, stopped.ExitCode)
	assert.Contains(t, p.Log(), "stdout ")
	assert.Contains(t, p.Log(), "stderr ")
	assert.NotContains(t, p.Log(), shoutSecret)
	assert.Nil(t, p.Stdin(), "应用不接管 stdio")
}

// Given 一个不重连的进程以非零退出码结束, When 它退出, Then 状态是 failed 并带上原因
// 与退出码 —— 调用方靠这两个字段说明「连接失败」。
func TestProcess_GivenANonRestartProcessExitingWithAnError_WhenItExits_ThenTheStateCarriesTheReason(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("exit:3")
	spec.OnState = states.on
	p := New(spec)

	require.NoError(t, p.Start(context.Background()))
	failed := states.waitFor(t, StateFailed)

	assert.Equal(t, 3, failed.ExitCode)
	assert.Equal(t, CauseExited, failed.Cause)
	assert.Contains(t, failed.Detail, "exit status 3")
}

// Given 已经启动的进程, When 再启动一次, Then 什么都不做(幂等),不会多出一个子进程。
func TestProcess_GivenARunningProcess_WhenStartingAgain_ThenItStaysTheSingleChild(t *testing.T) {
	states := &stateLog{}
	spec := helperSpec("echo")
	spec.PipeStdio = true
	spec.OnState = states.on
	p := New(spec)
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	require.NoError(t, p.Start(context.Background()))
	first := p.Stdin()
	require.NoError(t, p.Start(context.Background()))

	assert.Same(t, first, p.Stdin())
	assert.Equal(t, 1, states.count(StateRunning))
}

// Given 进程启动中（可能正在 spawn 写入 r.cmd），When 并发调用 Stop，
// Then Stop 在合理时间内稳定返回、子进程被回收且最终状态为 stopped，不发生死锁。
func TestProcess_GivenConcurrentStartAndStop_ThenStopNeverDeadlocks(t *testing.T) {
	for range 8 {
		spec := helperSpec("echo")
		spec.PipeStdio = true
		spec.Restart = true
		p := New(spec)

		startDone := make(chan error, 1)
		go func() {
			startDone <- p.Start(context.Background())
		}()

		stopDone := make(chan error, 1)
		go func() {
			stopDone <- p.Stop(context.Background())
		}()

		select {
		case err := <-startDone:
			_ = err
		case <-time.After(5 * time.Second):
			t.Fatal("Start deadlocked under concurrent Stop")
		}
		select {
		case err := <-stopDone:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Stop deadlocked under concurrent Start")
		}
		// 如果 Stop 抢在 Start 写 p.run 之前返回，再补停一次回收已启动的子进程。
		require.NoError(t, p.Stop(context.Background()))
		assert.Equal(t, StateStopped, p.State().Kind)
	}
}

// Given 每次启动都要换一份环境变量与密钥，When 进程崩溃后被自动拉起，Then 每一次启动拿到的都是新的
// 一份，两次的值都不出现在日志里。
func TestProcess_GivenPerStart_WhenItCrashesAndRestarts_ThenEachStartGetsItsOwnValues(t *testing.T) {
	clock := newFakeClock(t)
	var mu sync.Mutex
	var given []string
	spec := helperSpec(roleEnv)
	spec.Restart = true
	spec.Clock = clock
	spec.Env = append(spec.Env, "ONE_TIME=stale")
	spec.PerStart = func() (StartVars, error) {
		mu.Lock()
		defer mu.Unlock()
		key := fmt.Sprintf("one-time-key-%d", len(given))
		given = append(given, key)
		return StartVars{Env: []string{"ONE_TIME=" + key}, Secrets: []string{key}}, nil
	}
	states := &stateLog{}
	spec.OnState = states.on
	p := New(spec)
	require.NoError(t, p.Start(context.Background()))
	clock.waitTimer(t)
	clock.release(t)
	states.waitRunning(t, 2)
	require.NoError(t, p.Stop(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, len(given), 2)
	log := p.Log()
	assert.Contains(t, log, "ONE_TIME=••••")
	assert.NotContains(t, log, "ONE_TIME=stale")
	for _, key := range given {
		assert.NotContains(t, log, key)
	}
}

// Given 取不到这一次启动要用的值，When 启动或自动拉起，Then 子进程不会起来，状态是启动失败。
func TestProcess_GivenPerStartFails_WhenStarting_ThenTheChildNeverRuns(t *testing.T) {
	spec := helperSpec(roleEnv)
	spec.PerStart = func() (StartVars, error) { return StartVars{}, errors.New("no randomness") }
	p := New(spec)
	require.ErrorContains(t, p.Start(context.Background()), "no randomness")
	assert.Equal(t, StateFailed, p.State().Kind)
	assert.Equal(t, CauseStartFailed, p.State().Cause)
	assert.Empty(t, p.Log())

	clock := newFakeClock(t)
	calls := 0
	spec = helperSpec("exit:1")
	spec.Restart = true
	spec.Clock = clock
	states := &stateLog{}
	spec.OnState = states.on
	spec.PerStart = func() (StartVars, error) {
		calls++
		if calls > 1 {
			return StartVars{}, errors.New("no randomness")
		}
		return StartVars{}, nil
	}
	p = New(spec)
	require.NoError(t, p.Start(context.Background()))
	clock.waitTimer(t)
	clock.release(t)
	assert.Equal(t, CauseStartFailed, states.waitFor(t, StateFailed).Cause)
	assert.Equal(t, 1, states.count(StateRunning))
}

// Given 子进程崩溃后正在退避，When 问它还活着吗，Then 答没有，尽管对外状态还没变；重新拉起后又活着。
func TestProcess_GivenABackoffWait_WhenAskingAlive_ThenItIsNot(t *testing.T) {
	clock := newFakeClock(t)
	spec := helperSpec(roleGrandchild)
	spec.Restart = true
	spec.Clock = clock
	states := &stateLog{}
	spec.OnState = states.on
	p := New(spec)
	assert.False(t, p.Alive())
	require.NoError(t, p.Start(context.Background()))
	assert.True(t, p.Alive())

	p.mu.Lock()
	child := p.run.cmd.Process
	p.mu.Unlock()
	require.NoError(t, child.Kill())
	clock.waitTimer(t)
	assert.False(t, p.Alive())
	clock.release(t)
	states.waitRunning(t, 2)
	assert.True(t, p.Alive())
	require.NoError(t, p.Stop(context.Background()))
	assert.False(t, p.Alive())
}
