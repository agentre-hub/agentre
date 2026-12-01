package piagent

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
	pkgpiagent "github.com/agentre-hub/agentre/pkg/piagent"
)

// rpcProcessLedger 是记账的进程启动器:起过几个、还有几个没人收。
type rpcProcessLedger struct {
	mu      sync.Mutex
	started []*ledgerProcess
}

func (l *rpcProcessLedger) Start(context.Context, cliprocess.Options) (cliprocess.Handle, error) {
	lines := []string{
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"pi-session"}}`,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[],"leafId":null}}`,
		`{"type":"response","command":"compact","success":true}`,
	}
	proc := &ledgerProcess{runtimeRPCProcess: &runtimeRPCProcess{
		stdin:  &cliprocess.LockedBuffer{},
		stdout: io.Reader(strings.NewReader(strings.Join(lines, "\n") + "\n")),
		done:   make(chan error, 1),
	}}
	l.mu.Lock()
	l.started = append(l.started, proc)
	l.mu.Unlock()
	return proc, nil
}

func (l *rpcProcessLedger) counts() (started, live int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, proc := range l.started {
		if !proc.terminated.Load() {
			live++
		}
	}
	return len(l.started), live
}

type ledgerProcess struct {
	*runtimeRPCProcess
	terminated atomic.Bool
}

func (p *ledgerProcess) Kill() error {
	p.terminated.Store(true)
	return p.runtimeRPCProcess.Kill()
}

func (p *ledgerProcess) Signal(sig os.Signal) error {
	p.terminated.Store(true)
	return p.runtimeRPCProcess.Signal(sig)
}

// releasedBeforeSpawn 是真适配器,只在它开出 RPC 进程的前一刻插进一次释放。
type releasedBeforeSpawn struct {
	*clientAdapter
	release func()
}

func (s *releasedBeforeSpawn) Compact(ctx context.Context) (stream, error) {
	s.release()
	return s.clientAdapter.Compact(ctx)
}

func (s *releasedBeforeSpawn) PrepareStreamTurn(ctx context.Context, prompt, mode string, images []pkgpiagent.Image, turn turnSpec) (preparedTurnStream, error) {
	s.release()
	return s.clientAdapter.PrepareStreamTurn(ctx, prompt, mode, images, turn)
}

// Given 一轮已经登记、RPC 进程还没开出来, When 会话被删除 / 宿主关机先把它关掉, Then 不再
// 开进程:关闭只做一次,之后才开出来的进程没有人会再收它。
func TestRun_GivenSessionReleasedBeforeItSpawns_ThenNoProcessIsLeftBehind(t *testing.T) {
	const sessionID = int64(61)
	for _, tc := range []struct {
		name    string
		compact bool
		release func(*Runtime)
	}{
		{"compact turn and deleted session", true, func(r *Runtime) { r.CloseSession(context.Background(), sessionID) }},
		{"compact turn and host shutdown", true, func(r *Runtime) { r.CloseAllSessions(context.Background()) }},
		{"prepared turn and deleted session", false, func(r *Runtime) { r.CloseSession(context.Background(), sessionID) }},
		{"prepared turn and host shutdown", false, func(r *Runtime) { r.CloseAllSessions(context.Background()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := &rpcProcessLedger{}
			r := NewWithPool(agentruntime.NewCLISessionPool(8))
			restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (sessionHandle, error) {
				client := pkgpiagent.New(pkgpiagent.WithRPCProcessRunnerForTesting(ledger))
				return &releasedBeforeSpawn{
					clientAdapter: &clientAdapter{client: client},
					release:       func() { tc.release(r) },
				}, nil
			})
			defer restore()

			events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
				Backend: piBackend(""), SessionID: sessionID, Cwd: t.TempDir(), UserText: "hi", Compact: tc.compact,
			})
			if err == nil {
				for range events {
				}
			}

			started, live := ledger.counts()
			assert.Zero(t, live, "会话已经释放,却留下没人会收的 RPC 进程")
			assert.Zero(t, started, "会话关掉之后不得再开 RPC 进程")
			assert.Error(t, err)
		})
	}
}

// closablePreparedTurn 记下这一轮准备好的流有没有被收掉。
type closablePreparedTurn struct{ closed atomic.Bool }

func (*closablePreparedTurn) Start(context.Context) (stream, error) { return &emptyStream{}, nil }
func (*closablePreparedTurn) SessionID() string                     { return "pi-session" }
func (p *closablePreparedTurn) Close(context.Context) error {
	p.closed.Store(true)
	return nil
}

// releasedWhilePreparing 在准备好流、还没交回给 PrepareRun 的那一刻插进一次释放。
type releasedWhilePreparing struct {
	fakeSession
	turn    *closablePreparedTurn
	release func()
}

func (s *releasedWhilePreparing) PrepareStreamTurn(context.Context, string, string, []pkgpiagent.Image, turnSpec) (preparedTurnStream, error) {
	s.release()
	return s.turn, nil
}

// Given 这一轮正在准备流, When 会话在流交回之前被释放, Then 开轮失败,准备好的流也收掉。
func TestPrepareRun_GivenSessionReleasedWhilePreparing_ThenThePreparedStreamIsClosed(t *testing.T) {
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	turn := &closablePreparedTurn{}
	restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (sessionHandle, error) {
		return &releasedWhilePreparing{turn: turn, release: func() { r.CloseSession(context.Background(), 62) }}, nil
	})
	defer restore()

	_, err := r.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: piBackend(""), SessionID: 62, Cwd: t.TempDir(), UserText: "hi",
	})

	require.Error(t, err, "已经释放的一轮不得当成准备好了交回去")
	assert.True(t, turn.closed.Load(), "释放时还没登记的流没有人收")
}

// hookedIDSession 在开轮的固定位置插进一次动作:复用会话时,PrepareRun 第 1 次读 ID 在刚从
// 池里取出它之后,第 2 次在登记之前。
type hookedIDSession struct {
	fakeSession
	calls    int
	at       int
	hook     func()
	switches int
	// switchErr 非 nil 时模型切换失败。
	switchErr error
}

func (s *hookedIDSession) SetModel(_ context.Context, value string) (string, error) {
	s.switches++
	return value, s.switchErr
}

func (s *hookedIDSession) ID() string {
	if s.hook != nil {
		if s.calls++; s.calls == s.at {
			hook := s.hook
			s.hook = nil
			hook()
		}
	}
	return s.sid
}

func (s *hookedIDSession) arm(at int, hook func()) { s.calls, s.at, s.hook = 0, at, hook }

const (
	afterTaking    = 1
	beforeRegister = 2
)

type ownershipFixture struct {
	r       *Runtime
	pool    *agentruntime.CLISessionPool
	created []*hookedIDSession
	req     agentruntime.RunRequest
}

func newOwnershipFixture(t *testing.T, streams ...stream) *ownershipFixture {
	t.Helper()
	pool := agentruntime.NewCLISessionPool(8)
	f := &ownershipFixture{pool: pool, r: NewWithPool(pool), req: agentruntime.RunRequest{
		Backend: piBackend(""), SessionID: 63, ProviderSessionID: "pi-session", Cwd: t.TempDir(), UserText: "hi",
	}}
	t.Cleanup(SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (sessionHandle, error) {
		sess := &hookedIDSession{fakeSession: fakeSession{sid: "pi-session", stream: &emptyStream{}}}
		if len(f.created) < len(streams) {
			sess.stream = streams[len(f.created)]
		}
		f.created = append(f.created, sess)
		return sess, nil
	}))
	return f
}

func (f *ownershipFixture) run(t *testing.T) <-chan agentruntime.Event {
	t.Helper()
	events, _, err := f.r.Run(context.Background(), f.req)
	require.NoError(t, err)
	return events
}

func drain(events <-chan agentruntime.Event) {
	for range events { //nolint:revive // drain
	}
}

// Given 会话闲置在池里、还挂着一次模型切换, When 下一轮刚取出它就来了一次闲置清扫, Then 清扫
// 不碰它,这一轮(连同切换)就跑在它上面。
func TestRun_GivenIdleSweepRightAfterTaking_ThenTheTurnKeepsTheSession(t *testing.T) {
	f := newOwnershipFixture(t)
	drain(f.run(t))
	require.Equal(t, 1, f.pool.IdleLen())
	swept := -1
	f.created[0].arm(afterTaking, func() { swept = f.pool.PruneIdleOlderThan(0) })
	f.req.CLIModelMode, f.req.CLIModel = agentruntime.CLIModelModeFixed, "zhipu/glm-5.4"

	prepared, err := f.r.PrepareRun(context.Background(), f.req)
	require.NoError(t, err)

	assert.Zero(t, swept, "正要开轮的会话被闲置清扫关掉了")
	require.Len(t, f.created, 1)
	assert.Same(t, f.created[0], prepared.(*preparedRun).sess)
	assert.Equal(t, 1, f.created[0].switches)
	require.NoError(t, prepared.Close(context.Background()))
	assert.False(t, f.r.turnInFlight(f.req.SessionID))
}

// Given 取出会话后模型切换失败, When 这一轮没能开始, Then 会话还给池;但上一代还在飞时会话
// 归它用,不能被这次失败标成闲置。
func TestPrepareRun_WhenTheModelSwitchFails_ThenOnlyAnUnownedSessionIsReturned(t *testing.T) {
	for name, inFlight := range map[string]bool{"no turn in flight": false, "older turn in flight": true} {
		t.Run(name, func(t *testing.T) {
			f := newOwnershipFixture(t)
			if inFlight {
				_, err := f.r.PrepareRun(context.Background(), f.req)
				require.NoError(t, err)
			} else {
				drain(f.run(t))
			}
			f.created[0].switchErr = errors.New("model not found")
			f.req.CLIModelMode, f.req.CLIModel = agentruntime.CLIModelModeFixed, "bad"

			_, err := f.r.PrepareRun(context.Background(), f.req)

			require.ErrorContains(t, err, "model not found")
			want := 1
			if inFlight {
				want = 0
			}
			assert.Equal(t, want, f.pool.IdleLen())
		})
	}
}

// Given 上一代还登记着, When 新一代已经取出同一个会话、还没登记,上一代才收尾, Then 新一代
// 换一个新会话,不能拿着上一代刚关掉的那个。
func TestPrepareRun_GivenOlderGenerationClosesBeforeRegistration_ThenTheNewerOneTakesAnotherSession(t *testing.T) {
	for name, at := range map[string]int{"after taking": afterTaking, "before register": beforeRegister} {
		t.Run(name, func(t *testing.T) {
			f := newOwnershipFixture(t)
			stale, err := f.r.PrepareRun(context.Background(), f.req)
			require.NoError(t, err)
			f.created[0].arm(at, func() { require.NoError(t, stale.Close(context.Background())) })

			current, err := f.r.PrepareRun(context.Background(), f.req)
			require.NoError(t, err)

			require.True(t, f.created[0].closed.Load())
			require.Len(t, f.created, 2)
			assert.Same(t, f.created[1], current.(*preparedRun).sess)
			assert.False(t, f.created[1].closed.Load())
			assert.Equal(t, 1, f.pool.Len())
		})
	}
}

// Given 上一代干净跑完, When 它收尾还会话时新一代已经把同一个会话标成在用、还没登记, Then
// 登记之后会话仍算在用:标回空闲的话,一次清扫或数量上限就能把在飞的这一轮杀掉。
func TestPrepareRun_GivenOlderGenerationReturnsTheSessionBeforeRegistration_ThenItStaysActive(t *testing.T) {
	release := make(chan struct{})
	f := newOwnershipFixture(t, &blockingStream{release: release})
	events := f.run(t)
	f.created[0].arm(beforeRegister, func() {
		close(release)
		drain(events)
	})

	prepared, err := f.r.PrepareRun(context.Background(), f.req)
	require.NoError(t, err)

	require.Len(t, f.created, 1)
	assert.Same(t, f.created[0], prepared.(*preparedRun).sess)
	assert.Zero(t, f.pool.IdleLen(), "在飞的一轮手上的会话被标成了空闲")
	assert.Zero(t, f.pool.PruneIdleOlderThan(0))
	assert.False(t, f.created[0].closed.Load())
}

// pruneProbe 是池里的另一条空闲会话:池在 MarkIdle 里按上限挑淘汰对象时会问它忙不忙。
type pruneProbe struct{ onBusy func() }

func (*pruneProbe) Close(context.Context) error { return nil }
func (p *pruneProbe) Busy() bool {
	p.onBusy()
	return true
}

// Given 一轮干净收尾, When 它把会话标回空闲, Then 注销与标记是一步:中间放开锁的话,新一轮
// 能在这一格里登记并标成在用,随后被这次迟到的标记改成空闲。
func TestRun_WhenACleanTurnEnds_ThenUnregisteringAndReturningTheSessionAreOneStep(t *testing.T) {
	pool := agentruntime.NewCLISessionPool(1)
	r := NewWithPool(pool)
	var probed, unlocked atomic.Bool
	pool.Put("probe", &pruneProbe{onBusy: func() {
		probed.Store(true)
		if r.mu.TryLock() {
			unlocked.Store(true)
			r.mu.Unlock()
		}
	}})
	pool.MarkIdle("probe")
	restore := SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (sessionHandle, error) {
		return &fakeSession{sid: "pi-session", stream: &emptyStream{}}, nil
	})
	defer restore()

	events, _, err := r.Run(context.Background(), agentruntime.RunRequest{
		Backend: piBackend(""), SessionID: 64, Cwd: t.TempDir(), UserText: "hi",
	})
	require.NoError(t, err)
	drain(events)

	require.True(t, probed.Load())
	assert.False(t, unlocked.Load(), "会话还没标回空闲,新一轮就已经能登记了")
}
