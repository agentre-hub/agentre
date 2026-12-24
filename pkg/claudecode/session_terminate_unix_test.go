//go:build !windows

package claudecode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 假 CLI 脚本:$1 是事件文件,stdin 读到 EOF 记一行 eof,每收到一次 SIGTERM 记一行 term;
// 后台部分起好后记一行 ready(startFakeCLI 等到它才返回,免得信号赶在 trap 之前)。
// 读 stdin 的是后台的 cat,主循环不因 stdin 关闭而退出 —— 正是真实 Claude 的样子
// (只关 stdin,15 秒内都不退出)。后台子进程不接 stdout/stderr:只有主进程退出才算 CLI 退出。
// stdin 先存到 fd 3 再交给后台的 cat:dash(Linux 的 /bin/sh)不开作业控制时会先把后台任务的
// stdin 换成 /dev/null,`<&0` 复制到的就是它,cat 一起来就读到 EOF。
const (
	fakeCLIStdinReader = `exec 3<&0; { cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & echo ready >> "$1"; `
	fakeCLIIdleLoop    = `while :; do sleep 1 >/dev/null 2>&1 & wait $!; done`
	// cliExitsOnTerm 收到 SIGTERM 记一笔后按 SIGTERM 退出。
	cliExitsOnTerm = `trap 'echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; ` + fakeCLIStdinReader + fakeCLIIdleLoop
	// cliIgnoresTerm 收到 SIGTERM 只记一笔,不退出,只能被强杀。
	cliIgnoresTerm = `trap 'echo term >> "$1"' TERM; ` + fakeCLIStdinReader + fakeCLIIdleLoop
	// cliExitsOnStdinEOF 关 stdin 后过一会儿再写一帧,然后自己退出。
	cliExitsOnStdinEOF = `echo ready >> "$1"; cat >/dev/null; echo eof >> "$1"; sleep 0.3; ` +
		`printf '%s\n' '{"type":"system","subtype":"after-stdin"}'`
)

func setCloseWaitsForTest(t *testing.T, stdin, term time.Duration) {
	t.Helper()
	oldStdin, oldTerm := closeStdinWait, terminateWait
	closeStdinWait, terminateWait = stdin, term
	t.Cleanup(func() { closeStdinWait, terminateWait = oldStdin, oldTerm })
}

// startFakeCLI 起一个真实的 /bin/sh 子进程当 CLI,返回进程和它的事件文件。
func startFakeCLI(t *testing.T, script string) (*process, string) {
	t.Helper()
	events := filepath.Join(t.TempDir(), "events")
	p, err := startProcess(context.Background(), processSpec{
		binary: "/bin/sh",
		args:   []string{"-c", script, "sh", events},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		p.kill()
		<-p.exit
	})
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(readFile(t, events), "ready") {
		require.True(t, time.Now().Before(deadline), "假 CLI 没有就绪")
		time.Sleep(5 * time.Millisecond)
	}
	return p, events
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: 路径是本测试自己的临时目录。
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	require.NoError(t, err)
	return string(raw)
}

// readEvents 交回 ready 之后记下的事件。
func readEvents(t *testing.T, path string) []string {
	t.Helper()
	var got []string
	for _, e := range strings.Fields(readFile(t, path)) {
		if e != "ready" {
			got = append(got, e)
		}
	}
	return got
}

func waitExited(t *testing.T, p *process, within time.Duration) {
	t.Helper()
	select {
	case <-p.exit:
	case <-time.After(within):
		t.Fatalf("子进程 %s 内没有退出", within)
	}
}

// Given CLI 不因 stdin 关闭而退出、收到 SIGTERM 会自己退出, When 平时关闭会话,
// Then 先关 stdin,等满 stdin 时限后发 SIGTERM,进程一退出 Close 立刻返回,且不算出错。
func TestSessionClose_GivenCLIIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, 300*time.Millisecond, 3*time.Second)
	p, events := startFakeCLI(t, cliExitsOnTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := s.Close(ctx)
	elapsed := time.Since(start)

	require.NoError(t, err, "我们自己发的 SIGTERM 让进程退出,不是失败")
	assert.GreaterOrEqual(t, elapsed, 300*time.Millisecond, "SIGTERM 不能早于 stdin 时限")
	assert.Less(t, elapsed, 1500*time.Millisecond, "进程退出后不该再等满 SIGTERM 时限")
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given CLI 既不理 stdin 关闭也不理 SIGTERM, When 平时关闭, Then 两段时限都等满后强杀。
func TestSessionClose_GivenCLIIgnoresTerm_WhenBothWaitsElapse_ThenItIsForceKilled(t *testing.T) {
	setCloseWaitsForTest(t, 200*time.Millisecond, 300*time.Millisecond)
	p, events := startFakeCLI(t, cliIgnoresTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	_ = s.Close(ctx)
	elapsed := time.Since(start)

	assert.True(t, p.hasExited(), "Close 返回时进程应当已经被强杀")
	assert.GreaterOrEqual(t, elapsed, 500*time.Millisecond, "强杀不能早于 stdin + SIGTERM 两段时限")
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given CLI 关 stdin 后自己退出、退出前还写了一帧, When 平时关闭, Then 不发 SIGTERM、
// 不等满时限,退出前写出的那一帧照常送到读取方。
func TestSessionClose_GivenCLIExitsAfterStdinEOF_WhenClosing_ThenNoSignalAndLateOutputIsDelivered(t *testing.T) {
	setCloseWaitsForTest(t, 2*time.Second, 2*time.Second)
	p, events := startFakeCLI(t, cliExitsOnStdinEOF)
	var mu sync.Mutex
	var lines []string
	s := newSession(p, func(line []byte) {
		mu.Lock()
		lines = append(lines, string(line))
		mu.Unlock()
	}, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, s.Close(ctx))
	assert.Less(t, time.Since(start), 1500*time.Millisecond, "进程提前退出就该结束等待")

	select {
	case <-s.readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("读循环没有收尾")
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{`{"type":"system","subtype":"after-stdin"}`}, lines, "退出前写出的输出不能丢")
	assert.Equal(t, []string{"eof"}, readEvents(t, events), "已经退出的进程不该再收到信号")
}

// Given 一个常驻会话, When 直接 Terminate(给退出流程用), Then 不经 stdin 那一步,
// 立刻发 SIGTERM,进程退出就返回。
func TestSessionTerminate_GivenIdleSession_WhenTerminating_ThenSIGTERMIsSentWithoutTheStdinStep(t *testing.T) {
	setCloseWaitsForTest(t, 5*time.Second, 3*time.Second)
	p, events := startFakeCLI(t, cliExitsOnTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, s.Terminate(ctx))

	assert.Less(t, time.Since(start), 1500*time.Millisecond, "Terminate 不该先等 stdin 时限")
	assert.Equal(t, []string{"term"}, readEvents(t, events))
	_, err := s.Turn(context.Background(), "after terminate")
	assert.Error(t, err, "Terminate 之后会话不能再开新轮")
}

// Given 关闭已经开始, When 同时又 Close / Terminate 多次, Then SIGTERM 只发一次,
// 每个调用都等到进程结束才返回。
func TestSessionClose_GivenRepeatedCloseAndTerminate_WhenClosing_ThenSIGTERMIsSentOnce(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 400*time.Millisecond)
	p, events := startFakeCLI(t, cliIgnoresTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, op := range []func(context.Context) error{s.Close, s.Terminate, s.Close, s.Terminate} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = op(ctx)
		}()
	}
	wg.Wait()

	assert.True(t, p.hasExited())
	got := readEvents(t, events)
	terms := 0
	for _, e := range got {
		if e == "term" {
			terms++
		}
	}
	assert.Equal(t, 1, terms, "重复关闭只能生效一次: %v", got)
}

// Given 启动健康检查期间调用方取消, When OpenSession 返回, Then 已经起来的进程照同样的
// 规则收尾(关 stdin → 时限 → SIGTERM),不会只关 stdin 就被留下。
func TestOpenSession_GivenStartupCancelled_WhenReturning_ThenProcessFollowsTheCloseRule(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 2*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		spawned, events = startFakeCLI(t, cliExitsOnTerm)
		cancel()
		return spawned, nil
	}

	_, err := c.OpenSession(ctx)

	require.ErrorIs(t, err, context.Canceled)
	waitExited(t, spawned, 2*time.Second)
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given 一次性 Stream 的 CLI 不因 stdin 关闭而退出, When Close, Then 同样在 stdin 时限后
// 发 SIGTERM,自己发的 SIGTERM 不算出错。
func TestStreamClose_GivenCLIIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 2*time.Second)
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		spawned, events = startFakeCLI(t, cliExitsOnTerm)
		return spawned, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := c.Stream(ctx, "hello")
	require.NoError(t, err)

	require.NoError(t, st.Close(ctx))

	assert.True(t, spawned.hasExited())
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given 模型查询在启动期间被取消, When QueryModels 返回, Then 查询进程同样先关 stdin、
// 再 SIGTERM,而不是直接被强杀。
func TestQueryModels_GivenStartupCancelled_WhenReturning_ThenProcessIsClosedByStdinThenSIGTERM(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 2*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		// 固定 shell 只模拟卡住的 CLI，不调用真实 Claude。
		spawned, events = startFakeCLI(t, cliExitsOnTerm)
		cancel()
		return spawned, nil
	}

	_, err := c.QueryModels(ctx)

	require.ErrorIs(t, err, context.Canceled)
	waitExited(t, spawned, 2*time.Second)
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given CLI 写出一行超过读循环上限(maxFrameBytes)的输出,读循环因此提前收场、此后没人再读
// stdout, When 平时关闭, Then 进程照常被 SIGTERM 收掉、被回收,Close 返回 —— stdout 转发不能
// 卡在没人读的管道上,把回收、Exited 和 Close 一起挂住。
func TestSessionClose_GivenReadLoopStoppedOnAnOversizedFrame_WhenClosing_ThenTheProcessIsStillReaped(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 2*time.Second)
	oversized := `head -c ` + strconv.Itoa(maxFrameBytes+(1<<20)) + ` /dev/zero | tr '\0' x; echo; `
	p, events := startFakeCLI(t, `trap 'echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; `+
		fakeCLIStdinReader+oversized+fakeCLIIdleLoop)
	// 用例失败时也别让 startFakeCLI 的清理(强杀后等回收)挂住:先把剩下的输出读空。
	t.Cleanup(p.discardStdout)
	s := newSession(p, nil, "")
	go s.readLoop()
	select {
	case <-s.readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("读循环没有因超长的一行收场")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, s.Close(ctx), "进程退出后 Close 应当返回,而不是等到 ctx 到期")
	select {
	case <-s.Exited():
	default:
		t.Fatal("Close 返回时进程应当已被回收")
	}
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given CLI 先关了自己的输出、过一会儿才退出,When 正在跑的一轮因此收尾,
// Then 那时已经知道它是怎么没的:调用方一见事件流关闭就要问 ExitErr。
func TestSession_TheExitErrorIsKnownBeforeTheTurnEnds(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\nread -r _\nexec >&-\nsleep 0.3\necho '"+resumeMissingStderr+"' >&2\nexit 1\n"), 0o755))
	s, err := New(WithBinary(binary)).OpenSession(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	events, err := s.Turn(context.Background(), "hello")
	require.NoError(t, err)
	for range events { //nolint:revive // 只等它关闭
	}
	require.ErrorIs(t, s.ExitErr(), ErrSessionNotFound)
}
