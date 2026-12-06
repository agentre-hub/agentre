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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// 假 agent 脚本:$1 是事件文件,stdin 读到 EOF 记一行 eof,每收到一次 SIGTERM 记一行 term;
// 后台部分起好后记一行 ready(startFakeAgentProc 等到它才返回,免得信号赶在 trap 之前)。
// 后台子进程不接 stdout/stderr:只有主进程退出才算 agent 退出。
// stdin 先存到 fd 3 再交给后台的 cat:dash(Linux 的 /bin/sh)不开作业控制时会先把后台任务的
// stdin 换成 /dev/null,`<&0` 复制到的就是它,cat 一起来就读到 EOF。
const (
	fakeAgentStdinReader = `exec 3<&0; { cat <&3 >/dev/null; echo eof >> "$1"; } >/dev/null 2>&1 & echo ready >> "$1"; `
	fakeAgentIdleLoop    = `while :; do sleep 1 >/dev/null 2>&1 & wait $!; done`
	// agentExitsOnTerm 不因 stdin 关闭而退出,收到 SIGTERM 记一笔后按 SIGTERM 退出。
	agentExitsOnTerm = `trap 'echo term >> "$1"; trap - TERM; kill -TERM $$' TERM; ` + fakeAgentStdinReader + fakeAgentIdleLoop
	// agentIgnoresTerm 收到 SIGTERM 只记一笔,不退出,只能被强杀。
	agentIgnoresTerm = `trap 'echo term >> "$1"' TERM; ` + fakeAgentStdinReader + fakeAgentIdleLoop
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
	deadline := time.Now().Add(2 * time.Second)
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

// timed 在 limit 内跑完 op 并交回它的错误和耗时;超时直接判失败,不让回归把测试挂住。
func timed(t *testing.T, limit time.Duration, op func() error) (time.Duration, error) {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- op() }()
	select {
	case err := <-done:
		return time.Since(start), err
	case <-time.After(limit):
		t.Fatalf("关闭 %s 内没有返回", limit)
		return 0, nil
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

// Given agent 不因 stdin 关闭而退出、收到 SIGTERM 会退出, When 平时关闭, Then 先关 stdin,
// 等满 stdin 时限后发 SIGTERM,进程一退出就返回,且不算出错。
func TestProcTransportClose_GivenAgentIgnoresStdinEOF_WhenClosing_ThenSIGTERMFollowsTheStdinWait(t *testing.T) {
	setCloseWaitsForTest(t, 300*time.Millisecond, 3*time.Second)
	tr, events := startFakeAgentProc(t, agentExitsOnTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	elapsed, err := timed(t, 2500*time.Millisecond, func() error { return tr.Close(ctx) })

	require.NoError(t, err, "我们自己发的 SIGTERM 让进程退出,不是失败")
	assert.GreaterOrEqual(t, elapsed, 300*time.Millisecond, "SIGTERM 不能早于 stdin 时限")
	assert.Less(t, elapsed, 1500*time.Millisecond, "进程退出后不该再等满 SIGTERM 时限")
	assert.Equal(t, []string{"eof", "term"}, fakeEvents(t, events))
}

// Given agent 既不理 stdin 关闭也不理 SIGTERM, When 平时关闭, Then 两段时限都等满后强杀。
func TestProcTransportClose_GivenAgentIgnoresTerm_WhenBothWaitsElapse_ThenItIsForceKilled(t *testing.T) {
	setCloseWaitsForTest(t, 200*time.Millisecond, 300*time.Millisecond)
	tr, events := startFakeAgentProc(t, agentIgnoresTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	elapsed, _ := timed(t, 3500*time.Millisecond, func() error { return tr.Close(ctx) })

	select {
	case <-tr.exited:
	default:
		t.Fatal("Close 返回时进程应当已经被强杀")
	}
	assert.GreaterOrEqual(t, elapsed, 500*time.Millisecond, "强杀不能早于 stdin + SIGTERM 两段时限")
	assert.Equal(t, []string{"eof", "term"}, fakeEvents(t, events))
}

// Given agent 关 stdin 后自己退出、退出前还写了一行,而读取方暂时没顾上读, When 平时关闭,
// Then 不发 SIGTERM、不等满时限,那一行照常读到。
func TestProcTransportClose_GivenAgentExitsAfterStdinEOF_WhenClosing_ThenNoSignalAndLateOutputIsKept(t *testing.T) {
	setCloseWaitsForTest(t, 2*time.Second, 2*time.Second)
	tr, events := startFakeAgentProc(t, agentExitsOnStdinEOF)
	read := drainTransport(tr, 600*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	elapsed, err := timed(t, 3500*time.Millisecond, func() error { return tr.Close(ctx) })
	require.NoError(t, err)
	assert.Less(t, elapsed, 1500*time.Millisecond, "进程提前退出就该结束等待")

	select {
	case got := <-read:
		assert.Equal(t, "after-stdin\n", got, "退出前写出的输出不能丢")
	case <-time.After(2 * time.Second):
		t.Fatal("读取方没有读到 EOF")
	}
	assert.Equal(t, []string{"eof"}, fakeEvents(t, events), "已经退出的进程不该再收到信号")
}

// Given 一个常驻 agent, When 直接 Terminate(给退出流程用), Then 不经 stdin 那一步,
// 立刻发 SIGTERM,进程退出就返回。
func TestProcTransportTerminate_GivenIdleAgent_WhenTerminating_ThenSIGTERMIsSentWithoutTheStdinStep(t *testing.T) {
	setCloseWaitsForTest(t, 5*time.Second, 3*time.Second)
	tr, events := startFakeAgentProc(t, agentExitsOnTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	elapsed, err := timed(t, 4500*time.Millisecond, func() error { return tr.Terminate(ctx) })
	require.NoError(t, err)

	assert.Less(t, elapsed, 1500*time.Millisecond, "Terminate 不该先等 stdin 时限")
	assert.Equal(t, []string{"term"}, fakeEvents(t, events))
}

// Given 关闭已经开始, When 同时又 Close / Terminate 多次, Then SIGTERM 只发一次,
// 每个调用都等到进程结束才返回。
func TestProcTransportClose_GivenRepeatedCloseAndTerminate_WhenClosing_ThenSIGTERMIsSentOnce(t *testing.T) {
	setCloseWaitsForTest(t, 100*time.Millisecond, 400*time.Millisecond)
	tr, events := startFakeAgentProc(t, agentIgnoresTerm)
	drainTransport(tr, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = timed(t, 4500*time.Millisecond, func() error {
		var wg sync.WaitGroup
		for _, op := range []func(context.Context) error{tr.Close, tr.Terminate, tr.Close, tr.Terminate} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = op(ctx)
			}()
		}
		wg.Wait()
		return nil
	})

	select {
	case <-tr.exited:
	default:
		t.Fatal("所有调用返回时进程应当已经结束")
	}
	terms := 0
	for _, e := range fakeEvents(t, events) {
		if e == "term" {
			terms++
		}
	}
	assert.Equal(t, 1, terms, "重复关闭只能生效一次")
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
