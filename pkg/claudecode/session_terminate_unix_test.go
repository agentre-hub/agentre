//go:build !windows

package claudecode

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 关闭规则的时序(哪一步在第几秒)由 synctest 用例在虚拟时间里钉死;真实子进程的用例只验
// 「信号和 EOF 真的送到了」,不拿墙上时钟比快慢。
const (
	// processBackstop 只在真的卡死时才触发,正常路径都靠事件推进,与机器多忙无关。
	processBackstop = time.Minute
	// neverElapses 给「这一段不该等满」的时限用:等满了就会先撞上 processBackstop。
	neverElapses = time.Hour
	// shortStdinWait 是「CLI 不理 EOF」的用例里 stdin 那一段的时限;脚本保证先记下 eof 才理会
	// SIGTERM,所以它长短不影响结果。
	shortStdinWait = 50 * time.Millisecond
)

// 假 CLI 脚本:$1 是事件文件,stdin 读到 EOF 记一行 eof,每收到一次 SIGTERM 记一行 term;
// 后台读 stdin 的部分起好后记一行 ready(startFakeCLI 等到它才返回,免得信号赶在 trap 之前)。
// 读 stdin 的是后台的 cat,主循环不因 stdin 关闭而退出 —— 正是真实 Claude 的样子
// (只关 stdin,15 秒内都不退出)。后台子进程不接 stdout/stderr:只有主进程退出才算 CLI 退出。
// stdin 先存到 fd 3 再交给后台的 cat:dash(Linux 的 /bin/sh)不开作业控制时会先把后台任务的
// stdin 换成 /dev/null,`<&0` 复制到的就是它,cat 一起来就读到 EOF。
const (
	fakeCLIIdleLoop = `while :; do sleep 1 >/dev/null 2>&1 & wait $!; done`
	// cliExitsOnTerm 收到 SIGTERM 记一笔后按 SIGTERM 退出。读 stdin 的后台任务与它同组,
	// 一起死于这次 SIGTERM,所以不关 stdin 就不会有 eof。
	cliExitsOnTerm = `trap 'echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; exec 3<&0; ` +
		`{ echo ready >> "$1"; cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & ` + fakeCLIIdleLoop
	// cliNotesEOFThenExitsOnTerm 收到 SIGTERM 后先等后台记下 eof 再收尾(后台不理 SIGTERM):
	// 机器再忙,关过 stdin 就一定是 eof、term;没关 stdin 则永远不退出。
	cliNotesEOFThenExitsOnTerm = `exec 3<&0; ` +
		`{ trap '' TERM; echo ready >> "$1"; cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & reader=$!; ` +
		`trap 'wait $reader; echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; ` + fakeCLIIdleLoop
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
	deadline := time.Now().Add(processBackstop)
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

func waitExited(t *testing.T, p *process) {
	t.Helper()
	select {
	case <-p.exit:
	case <-time.After(processBackstop):
		t.Fatal("子进程没有退出")
	}
}

// closeStep 是一次收尾里发生的一步,At 是它离收尾开始多久(虚拟时间)。
type closeStep struct {
	What string
	At   time.Duration
}

// fakeProcessTree 是不碰真实进程的 process:记下每一步在第几秒发生,由用例决定哪一步让它退出。
type fakeProcessTree struct {
	p      *process
	start  time.Time
	exitOn string // "stdin" / "term";"kill" 总会退出

	mu    sync.Mutex
	steps []closeStep
}

func newFakeProcessTree(exitOn string) *fakeProcessTree {
	f := &fakeProcessTree{start: time.Now(), exitOn: exitOn}
	f.p = &process{tree: f, stdin: fakeTreeStdin{f}, exit: make(chan struct{})}
	return f
}

func (f *fakeProcessTree) step(what string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, closeStep{what, time.Since(f.start)})
	if (what == f.exitOn || what == "kill") && !f.p.hasExited() {
		close(f.p.exit)
	}
}

func (f *fakeProcessTree) recorded() []closeStep {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]closeStep(nil), f.steps...)
}

func (f *fakeProcessTree) Signal(sig os.Signal) error {
	if sig != syscall.SIGTERM {
		f.step(sig.String())
		return nil
	}
	f.step("term")
	return nil
}
func (f *fakeProcessTree) Kill() error { f.step("kill"); return nil }

type fakeTreeStdin struct{ f *fakeProcessTree }

func (s fakeTreeStdin) Write(b []byte) (int, error) { return len(b), nil }
func (s fakeTreeStdin) Close() error                { s.f.step("stdin"); return nil }

// Given CLI 在不同的一步退出, When 收尾, Then 每一步都落在规定的那一秒:平时关闭先关 stdin、
// 3 秒后 SIGTERM、再 5 秒后强杀;直接收尾不碰 stdin、立刻 SIGTERM;一退出就返回,不再有后续动作。
func TestProcessShutdown_GivenWhenTheCLIExits_ThenEachStepHappensAtItsDeadline(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitOn   string
		viaStdin bool
		want     []closeStep
	}{
		{"close, exits on stdin EOF", "stdin", true, []closeStep{{"stdin", 0}}},
		{"close, exits on SIGTERM", "term", true, []closeStep{{"stdin", 0}, {"term", 3 * time.Second}}},
		{"close, ignores both", "kill", true, []closeStep{{"stdin", 0}, {"term", 3 * time.Second}, {"kill", 8 * time.Second}}},
		{"terminate, exits on SIGTERM", "term", false, []closeStep{{"term", 0}}},
		{"terminate, ignores SIGTERM", "kill", false, []closeStep{{"term", 0}, {"kill", 5 * time.Second}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeProcessTree(tc.exitOn)

				require.NoError(t, f.p.shutdown(t.Context(), tc.viaStdin))

				assert.Equal(t, tc.want, f.recorded())
				assert.Equal(t, tc.want[len(tc.want)-1].At, time.Since(f.start), "进程一退出就该返回")
			})
		})
	}
}

// Given 真实 CLI 不因 stdin 关闭而退出、收到 SIGTERM 会自己退出, When 平时关闭会话,
// Then stdin 的 EOF 和随后的 SIGTERM 都送到了它那里,进程退出后 Close 返回,且不算出错。
func TestSessionClose_GivenCLIIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	p, events := startFakeCLI(t, cliNotesEOFThenExitsOnTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, s.Close(ctx), "我们自己发的 SIGTERM 让进程退出,不是失败")

	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given 真实 CLI 既不理 stdin 关闭也不理 SIGTERM, When 平时关闭, Then 它被强杀,Close 返回时
// 已经回收。两段时限各多长由上面的虚拟时间用例验。
func TestSessionClose_GivenCLIIgnoresTerm_WhenBothWaitsElapse_ThenItIsForceKilled(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, shortStdinWait)
	p, _ := startFakeCLI(t, `trap '' TERM; echo ready >> "$1"; `+fakeCLIIdleLoop)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	_ = s.Close(ctx)

	require.NoError(t, ctx.Err(), "强杀后 Close 应当返回,而不是等到 ctx 到期")
	assert.True(t, p.hasExited(), "Close 返回时进程应当已经被强杀")
}

// Given CLI 关 stdin 后自己退出、退出前还写了一帧, When 平时关闭, Then 不发 SIGTERM、
// 不等满时限,退出前写出的那一帧照常送到读取方。
func TestSessionClose_GivenCLIExitsAfterStdinEOF_WhenClosing_ThenNoSignalAndLateOutputIsDelivered(t *testing.T) {
	setCloseWaitsForTest(t, neverElapses, neverElapses)
	p, events := startFakeCLI(t, cliExitsOnStdinEOF)
	var mu sync.Mutex
	var lines []string
	s := newSession(p, func(line []byte) {
		mu.Lock()
		lines = append(lines, string(line))
		mu.Unlock()
	}, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, s.Close(ctx), "进程提前退出就该结束等待")

	select {
	case <-s.readerDone:
	case <-time.After(processBackstop):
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
	setCloseWaitsForTest(t, neverElapses, neverElapses)
	p, events := startFakeCLI(t, cliExitsOnTerm)
	s := newSession(p, nil, "")
	go s.readLoop()

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, s.Terminate(ctx), "Terminate 不该先等 stdin 时限")

	assert.Equal(t, []string{"term"}, readEvents(t, events))
	_, err := s.Turn(context.Background(), "after terminate")
	assert.Error(t, err, "Terminate 之后会话不能再开新轮")
}

// Given 关闭已经开始, When 同时又关闭 / 直接收尾多次, Then SIGTERM 只发一次,
// 每个调用都等到进程结束才返回。
func TestProcessShutdown_GivenRepeatedCalls_WhenClosing_ThenSIGTERMIsSentOnce(t *testing.T) {
	setCloseWaitsForTest(t, time.Millisecond, neverElapses)
	f := newFakeProcessTree("kill")
	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	var wg sync.WaitGroup
	for _, viaStdin := range []bool{true, false, true, false} {
		wg.Go(func() { assert.NoError(t, f.p.shutdown(ctx, viaStdin)) })
	}
	terms := func() (n int) {
		for _, step := range f.recorded() {
			if step.What == "term" {
				n++
			}
		}
		return n
	}
	require.Eventually(t, func() bool { return terms() > 0 }, processBackstop, time.Millisecond)
	// 给多发的 SIGTERM 一点露头的时间;它只影响抓不抓得到回归,不会误报。
	time.Sleep(50 * time.Millisecond)
	f.p.kill()
	wg.Wait()

	assert.Equal(t, 1, terms(), "重复关闭只能生效一次: %v", f.recorded())
}

// Given 启动健康检查期间调用方取消, When OpenSession 返回, Then 已经起来的进程照同样的
// 规则收尾(关 stdin → 时限 → SIGTERM),不会只关 stdin 就被留下。
func TestOpenSession_GivenStartupCancelled_WhenReturning_ThenProcessFollowsTheCloseRule(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		spawned, events = startFakeCLI(t, cliNotesEOFThenExitsOnTerm)
		cancel()
		return spawned, nil
	}

	_, err := c.OpenSession(ctx)

	require.ErrorIs(t, err, context.Canceled)
	waitExited(t, spawned)
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given 一次性 Stream 的 CLI 不因 stdin 关闭而退出, When Close, Then 同样在 stdin 时限后
// 发 SIGTERM,自己发的 SIGTERM 不算出错。
func TestStreamClose_GivenCLIIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		spawned, events = startFakeCLI(t, cliNotesEOFThenExitsOnTerm)
		return spawned, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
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
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var spawned *process
	var events string
	c := New()
	c.spawner = func(context.Context, processSpec) (*process, error) {
		// 固定 shell 只模拟卡住的 CLI，不调用真实 Claude。
		spawned, events = startFakeCLI(t, cliNotesEOFThenExitsOnTerm)
		cancel()
		return spawned, nil
	}

	_, err := c.QueryModels(ctx)

	require.ErrorIs(t, err, context.Canceled)
	waitExited(t, spawned)
	assert.Equal(t, []string{"eof", "term"}, readEvents(t, events))
}

// Given CLI 写出一行超过读循环上限的输出,读循环因此提前收场、此后没人再读 stdout,
// When 平时关闭, Then 进程照常被 SIGTERM 收掉、被回收,Close 返回 —— stdout 转发不能
// 卡在没人读的管道上,把回收、Exited 和 Close 一起挂住。
func TestSessionClose_GivenReadLoopStoppedOnAnOversizedFrame_WhenClosing_ThenTheProcessIsStillReaped(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	// 上限调小到 64 KiB:走的是同一条「行太长」的路,不必真造、真读十几 MB。超出的 1 MiB
	// 远大于系统管道的缓冲,没人读就一定会卡住。
	const frameLimit = 64 << 10
	oversized := `head -c ` + strconv.Itoa(frameLimit+(1<<20)) + ` /dev/zero | tr '\0' x; echo; `
	p, events := startFakeCLI(t, strings.Replace(cliNotesEOFThenExitsOnTerm, fakeCLIIdleLoop, oversized+fakeCLIIdleLoop, 1))
	// 用例失败时也别让 startFakeCLI 的清理(强杀后等回收)挂住:先把剩下的输出读空。
	t.Cleanup(p.discardStdout)
	s := newSession(p, nil, "")
	s.scanner.Buffer(make([]byte, 0, 4<<10), frameLimit)
	go s.readLoop()
	select {
	case <-s.readerDone:
	case <-time.After(processBackstop):
		t.Fatal("读循环没有因超长的一行收场")
	}
	require.ErrorIs(t, s.scanner.Err(), bufio.ErrTooLong)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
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
