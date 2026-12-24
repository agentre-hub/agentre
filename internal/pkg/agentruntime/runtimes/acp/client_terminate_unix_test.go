//go:build !windows

package acp

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// 关闭规则的时序(哪一步在第几秒)由 synctest 用例在虚拟时间里钉死;真实子进程的用例只验
// 「信号和 EOF 真的送到了」,不拿墙上时钟比快慢。
const (
	// processBackstop 只在真的卡死时才触发,正常路径都靠事件推进,与机器多忙无关。
	processBackstop = time.Minute
	// neverElapses 给「这一段不该等满」的时限用:等满了就会先撞上 processBackstop。
	neverElapses = time.Hour
	// shortStdinWait 是「agent 不理 EOF」的用例里 stdin 那一段的时限;脚本保证先记下 eof 才
	// 理会 SIGTERM,所以它长短不影响结果。
	shortStdinWait = 50 * time.Millisecond
)

// 假 agent 脚本:$1 是事件文件,stdin 读到 EOF 记一行 eof,每收到一次 SIGTERM 记一行 term;
// 后台读 stdin 的部分起好后记一行 ready(startFakeAgentProc 等到它才返回,免得信号赶在 trap 之前)。
// 后台子进程不接 stdout/stderr:只有主进程退出才算 agent 退出。
// stdin 先存到 fd 3 再交给后台的 cat:dash(Linux 的 /bin/sh)不开作业控制时会先把后台任务的
// stdin 换成 /dev/null,`<&0` 复制到的就是它,cat 一起来就读到 EOF。
const (
	fakeAgentIdleLoop = `while :; do sleep 1 >/dev/null 2>&1 & wait $!; done`
	// agentExitsOnTerm 收到 SIGTERM 记一笔后按 SIGTERM 退出。读 stdin 的后台任务与它同组,
	// 一起死于这次 SIGTERM,所以不关 stdin 就不会有 eof。
	agentExitsOnTerm = `trap 'echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; exec 3<&0; ` +
		`{ echo ready >> "$1"; cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & ` + fakeAgentIdleLoop
	// agentNotesEOFThenExitsOnTerm 收到 SIGTERM 后先等后台记下 eof 再收尾(后台不理 SIGTERM):
	// 机器再忙,关过 stdin 就一定是 eof、term;没关 stdin 则永远不退出。
	agentNotesEOFThenExitsOnTerm = `exec 3<&0; ` +
		`{ trap '' TERM; echo ready >> "$1"; cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & reader=$!; ` +
		`trap 'wait $reader; echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; ` + fakeAgentIdleLoop
	// agentExitsOnStdinEOF 关 stdin 后过一会儿再写一行,然后自己退出。
	agentExitsOnStdinEOF = `echo ready >> "$1"; cat >/dev/null; echo eof >> "$1"; sleep 0.3; echo after-stdin`
)

func setCloseWaitsForTest(t *testing.T, stdin, term time.Duration) {
	t.Helper()
	oldStdin, oldTerm := closeStdinWait, terminateWait
	closeStdinWait, terminateWait = stdin, term
	t.Cleanup(func() { closeStdinWait, terminateWait = oldStdin, oldTerm })
}

// startFakeAgentProc 起一个真实的 /bin/sh 子进程当 ACP agent,包成生产用的 procTransport。
func startFakeAgentProc(t *testing.T, script string) (*procTransport, string) {
	t.Helper()
	events := filepath.Join(t.TempDir(), "events")
	h, err := cliprocess.Start(context.Background(), cliprocess.Options{
		Binary: "/bin/sh",
		Args:   []string{"-c", script, "sh", events},
	}, errAgentBinaryNotFound)
	require.NoError(t, err)
	tr := newProcTransport(h)
	t.Cleanup(func() {
		_ = tr.Kill()
		<-tr.exited
	})
	deadline := time.Now().Add(processBackstop)
	for !strings.Contains(readFakeFile(t, events), "ready") {
		require.True(t, time.Now().Before(deadline), "假 agent 没有就绪")
		time.Sleep(5 * time.Millisecond)
	}
	return tr, events
}

func readFakeFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: 路径是本测试自己的临时目录。
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	require.NoError(t, err)
	return string(raw)
}

// fakeEvents 交回 ready 之后记下的事件。
func fakeEvents(t *testing.T, path string) []string {
	t.Helper()
	var got []string
	for _, e := range strings.Fields(readFakeFile(t, path)) {
		if e != "ready" {
			got = append(got, e)
		}
	}
	return got
}

// closeStep 是一次收尾里发生的一步,At 是它离收尾开始多久(虚拟时间)。
type closeStep struct {
	What string
	At   time.Duration
}

// fakeProcHandle 是不碰真实进程的 cliprocess.Handle:记下每一步在第几秒发生,由用例决定
// 哪一步让它退出。
type fakeProcHandle struct {
	start   time.Time
	exitOn  string // "stdin" / "term";"kill" 总会退出
	stdout  *io.PipeReader
	stdoutW *io.PipeWriter
	exited  chan struct{}

	mu    sync.Mutex
	steps []closeStep
}

func newFakeProcHandle(exitOn string) *fakeProcHandle {
	r, w := io.Pipe()
	return &fakeProcHandle{start: time.Now(), exitOn: exitOn, stdout: r, stdoutW: w, exited: make(chan struct{})}
}

func (h *fakeProcHandle) step(what string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.steps = append(h.steps, closeStep{what, time.Since(h.start)})
	if what != h.exitOn && what != "kill" {
		return
	}
	select {
	case <-h.exited:
	default:
		close(h.exited)
		_ = h.stdoutW.Close()
	}
}

func (h *fakeProcHandle) recorded() []closeStep {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]closeStep(nil), h.steps...)
}

func (h *fakeProcHandle) Stdin() io.Writer  { return fakeProcStdin{h} }
func (h *fakeProcHandle) Stdout() io.Reader { return h.stdout }
func (h *fakeProcHandle) Stderr() io.Reader { return strings.NewReader("") }
func (h *fakeProcHandle) Wait() error       { <-h.exited; return nil }
func (h *fakeProcHandle) Kill() error       { h.step("kill"); return nil }
func (h *fakeProcHandle) Signal(sig os.Signal) error {
	if sig != syscall.SIGTERM {
		h.step(sig.String())
		return nil
	}
	h.step("term")
	return nil
}

type fakeProcStdin struct{ h *fakeProcHandle }

func (s fakeProcStdin) Write(b []byte) (int, error) { return len(b), nil }
func (s fakeProcStdin) Close() error                { s.h.step("stdin"); return nil }

// Given agent 在不同的一步退出, When 收尾, Then 每一步都落在规定的那一秒:平时关闭先关 stdin、
// 3 秒后 SIGTERM、再 5 秒后强杀;直接收尾不碰 stdin、立刻 SIGTERM;一退出就返回,不再有后续动作。
func TestProcTransport_GivenWhenTheAgentExits_ThenEachStepHappensAtItsDeadline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exitOn string
		op     func(*procTransport, context.Context) error
		want   []closeStep
	}{
		{"close, exits on stdin EOF", "stdin", (*procTransport).Close, []closeStep{{"stdin", 0}}},
		{"close, exits on SIGTERM", "term", (*procTransport).Close, []closeStep{{"stdin", 0}, {"term", 3 * time.Second}}},
		{"close, ignores both", "kill", (*procTransport).Close, []closeStep{{"stdin", 0}, {"term", 3 * time.Second}, {"kill", 8 * time.Second}}},
		{"terminate, exits on SIGTERM", "term", (*procTransport).Terminate, []closeStep{{"term", 0}}},
		{"terminate, ignores SIGTERM", "kill", (*procTransport).Terminate, []closeStep{{"term", 0}, {"kill", 5 * time.Second}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newFakeProcHandle(tc.exitOn)
				tr := newProcTransport(h)
				drainTransport(tr, 0)

				require.NoError(t, tc.op(tr, t.Context()))

				assert.Equal(t, tc.want, h.recorded())
				assert.Equal(t, tc.want[len(tc.want)-1].At, time.Since(h.start), "进程一退出就该返回")
			})
		})
	}
}

// drainTransport 像 SDK 的读循环一样一直读到 EOF;delay 模拟读取方暂时没顾上读。
func drainTransport(tr io.Reader, delay time.Duration) <-chan string {
	out := make(chan string, 1)
	go func() {
		time.Sleep(delay)
		raw, _ := io.ReadAll(tr)
		out <- string(raw)
	}()
	return out
}

// Given 真实 agent 不因 stdin 关闭而退出、收到 SIGTERM 会退出, When 平时关闭, Then stdin 的 EOF
// 和随后的 SIGTERM 都送到了它那里,进程退出后 Close 返回,且不算出错。
func TestProcTransportClose_GivenAgentIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, neverElapses)
	tr, events := startFakeAgentProc(t, agentNotesEOFThenExitsOnTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, tr.Close(ctx), "我们自己发的 SIGTERM 让进程退出,不是失败")

	assert.Equal(t, []string{"eof", "term"}, fakeEvents(t, events))
}

// Given 真实 agent 既不理 stdin 关闭也不理 SIGTERM, When 平时关闭, Then 它被强杀,Close 返回时
// 已经回收。两段时限各多长由上面的虚拟时间用例验。
func TestProcTransportClose_GivenAgentIgnoresTerm_WhenBothWaitsElapse_ThenItIsForceKilled(t *testing.T) {
	setCloseWaitsForTest(t, shortStdinWait, shortStdinWait)
	tr, _ := startFakeAgentProc(t, `trap '' TERM; echo ready >> "$1"; `+fakeAgentIdleLoop)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	_ = tr.Close(ctx)

	require.NoError(t, ctx.Err(), "强杀后 Close 应当返回,而不是等到 ctx 到期")
	select {
	case <-tr.exited:
	default:
		t.Fatal("Close 返回时进程应当已经被强杀")
	}
}

// Given agent 关 stdin 后自己退出、退出前还写了一行,而读取方暂时没顾上读, When 平时关闭,
// Then 不发 SIGTERM、不等满时限,那一行照常读到。
func TestProcTransportClose_GivenAgentExitsAfterStdinEOF_WhenClosing_ThenNoSignalAndLateOutputIsKept(t *testing.T) {
	setCloseWaitsForTest(t, neverElapses, neverElapses)
	tr, events := startFakeAgentProc(t, agentExitsOnStdinEOF)
	read := drainTransport(tr, 600*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, tr.Close(ctx), "进程提前退出就该结束等待")

	select {
	case got := <-read:
		assert.Equal(t, "after-stdin\n", got, "退出前写出的输出不能丢")
	case <-time.After(processBackstop):
		t.Fatal("读取方没有读到 EOF")
	}
	assert.Equal(t, []string{"eof"}, fakeEvents(t, events), "已经退出的进程不该再收到信号")
}

// Given 一个常驻 agent, When 直接 Terminate(给退出流程用), Then 不经 stdin 那一步,
// 立刻发 SIGTERM,进程退出就返回。
func TestProcTransportTerminate_GivenIdleAgent_WhenTerminating_ThenSIGTERMIsSentWithoutTheStdinStep(t *testing.T) {
	setCloseWaitsForTest(t, neverElapses, neverElapses)
	tr, events := startFakeAgentProc(t, agentExitsOnTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	require.NoError(t, tr.Terminate(ctx), "Terminate 不该先等 stdin 时限")

	assert.Equal(t, []string{"term"}, fakeEvents(t, events))
}

// Given 关闭已经开始, When 同时又 Close / Terminate 多次, Then SIGTERM 只发一次,
// 每个调用都等到进程结束才返回。
func TestProcTransportClose_GivenRepeatedCloseAndTerminate_WhenClosing_ThenSIGTERMIsSentOnce(t *testing.T) {
	setCloseWaitsForTest(t, time.Millisecond, neverElapses)
	h := newFakeProcHandle("kill")
	tr := newProcTransport(h)
	drainTransport(tr, 0)
	ctx, cancel := context.WithTimeout(context.Background(), processBackstop)
	defer cancel()
	var wg sync.WaitGroup
	for _, op := range []func(context.Context) error{tr.Close, tr.Terminate, tr.Close, tr.Terminate} {
		wg.Go(func() { assert.NoError(t, op(ctx)) })
	}
	terms := func() (n int) {
		for _, step := range h.recorded() {
			if step.What == "term" {
				n++
			}
		}
		return n
	}
	require.Eventually(t, func() bool { return terms() > 0 }, processBackstop, time.Millisecond)
	// 给多发的 SIGTERM 一点露头的时间;它只影响抓不抓得到回归,不会误报。
	time.Sleep(50 * time.Millisecond)
	_ = tr.Kill()
	wg.Wait()

	assert.Equal(t, 1, terms(), "重复关闭只能生效一次: %v", h.recorded())
}

// Given 池里一条正等审批的 ACP 会话, When 退出流程直接 Terminate, Then 走 transport 的
// 直接收尾(不是平时关闭),挂起的审批答成取消。
func TestAgentSessionTerminate_GivenPendingApproval_WhenTerminating_ThenTransportTerminatesAndApprovalIsCancelled(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	tr := &fakeTransport{r: r, w: w}
	reply := make(chan permDecision, 1)
	s := &agentSession{tr: tr, permWaiters: map[string]*permWaiter{"perm-1": {reply: reply}}}

	require.NoError(t, s.Terminate(context.Background()))

	assert.EqualValues(t, 1, tr.terminateCalls.Load())
	select {
	case d := <-reply:
		assert.True(t, d.canceled)
	default:
		t.Fatal("挂起的审批没有被答成取消")
	}
}
