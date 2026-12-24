package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/daemon/connection"
	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/acp"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// ── fake Runtimes ───────────────────────────────────────────────────────────
//
// fullRT implements agentruntime.Runtime + ALL 8 optional sub-interfaces.
// Use for happy-path tests. bareRT implements only Runtime so the handler
// hits its "type assert failed → ErrUnsupported" branch.

type runCall struct {
	req agentruntime.RunRequest
}

type fullRT struct {
	mu sync.Mutex

	cap capability.Capabilities

	runFn   func(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error)
	runReqs []runCall

	// autoFn 提供 AutonomousTurns(sid) 的返回 channel;nil → 立即 close(不转发)。
	autoFn func(sid int64) <-chan agentruntime.AutonomousTurn

	// workFn 是 ObserveBackgroundWork 的实现;nil → 这个会话没有报后台工作的进程。
	workFn func(sid int64, onChange func(agentruntime.BackgroundWork)) bool

	steerErr error
	// steerFn 在 Steer 返回之前跑:模拟 backend 当场消费这条插话。
	steerFn    func(queuedID string)
	steerCalls []steerCall

	cancelSteerFn   func(int64, string) ([]string, error)
	cancelSteerArgs []cancelSteerCall

	drainFn   func(int64) []agentruntime.ConsumedSteer
	drainArgs []int64

	abortErr     error
	abortCalls   []int64
	abortTokens  []uint64
	abortOutcome agentruntime.AbortOutcome
	// abortFn 在 Abort 回执之前跑(不持 r.mu):模拟 backend 的收尾帧抢在中断回执之前到。
	abortFn func()

	stopBgErr   error
	stopBgCalls []stopBgCall

	setModeErr   error
	setModeCalls []setModeCall

	submitAnswerErr   error
	submitAnswerCalls []submitAnswerCall

	submitToolPermErr   error
	submitToolPermCalls []submitToolPermCall

	pendingWaiters agentruntime.WaiterSnapshot

	goalErr        error
	getGoalCalls   []goalCall
	setGoalCalls   []goalCall
	setGoalFn      func(agentruntime.GoalRequest) (*agentruntime.Goal, error)
	clearGoalCalls []goalCall
}

type steerCall struct {
	sid      int64
	queuedID string
	text     string
}

type cancelSteerCall struct {
	sid      int64
	queuedID string
}

type setModeCall struct {
	sid  int64
	mode string
}

type stopBgCall struct {
	sid    int64
	taskID string
}

type submitAnswerCall struct {
	sid       int64
	requestID string
	questions []agentruntime.AskQuestion
	answers   []agentruntime.AskAnswer
	skipped   bool
}

type submitToolPermCall struct {
	sid                int64
	requestID          string
	allow              bool
	alwaysAllowSession bool
	denyReason         string
}

type goalCall struct {
	req agentruntime.GoalRequest
}

// eventText 把一条密封事件还原成它在 wire 上的 JSON 文本 —— 这些用例断言的是
// 「转发出去的整串内容」,不关心具体事件类型。
func eventText(t *testing.T, event agentruntime.Event) string {
	t.Helper()
	raw, err := json.Marshal(event)
	require.NoError(t, err)
	return string(raw)
}

func (r *fullRT) Capabilities() capability.Capabilities { return r.cap }

func (r *fullRT) AutonomousTurns(sid int64) <-chan agentruntime.AutonomousTurn {
	r.mu.Lock()
	fn := r.autoFn
	r.mu.Unlock()
	if fn == nil {
		ch := make(chan agentruntime.AutonomousTurn)
		close(ch)
		return ch
	}
	return fn(sid)
}

func (r *fullRT) ObserveBackgroundWork(sid int64, onChange func(agentruntime.BackgroundWork)) bool {
	return r.workFn != nil && r.workFn(sid, onChange)
}

func (r *fullRT) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.runReqs = append(r.runReqs, runCall{req: req})
	fn := r.runFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	ch := make(chan agentruntime.Event)
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

func (r *fullRT) Steer(_ context.Context, sid int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steerCalls = append(r.steerCalls, steerCall{sid, req.QueuedID, req.Text})
	if r.steerFn != nil {
		r.steerFn(req.QueuedID)
	}
	return agentruntime.SteerReceipt{Cancellable: true}, r.steerErr
}

func (r *fullRT) CancelSteer(_ context.Context, sid int64, queuedID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelSteerArgs = append(r.cancelSteerArgs, cancelSteerCall{sid, queuedID})
	if r.cancelSteerFn != nil {
		return r.cancelSteerFn(sid, queuedID)
	}
	return nil, nil
}

func (r *fullRT) DrainPending(_ context.Context, sid int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drainArgs = append(r.drainArgs, sid)
	if r.drainFn != nil {
		return r.drainFn(sid)
	}
	return nil
}

func (r *fullRT) Abort(_ context.Context, sid int64, turnToken uint64) (agentruntime.AbortOutcome, error) {
	if r.abortFn != nil {
		r.abortFn()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.abortCalls = append(r.abortCalls, sid)
	r.abortTokens = append(r.abortTokens, turnToken)
	return r.abortOutcome, r.abortErr
}

func (r *fullRT) StopBackgroundTask(_ context.Context, sid int64, taskID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopBgCalls = append(r.stopBgCalls, stopBgCall{sid, taskID})
	return r.stopBgErr
}

func (r *fullRT) SetPermissionMode(_ context.Context, sid int64, mode string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setModeCalls = append(r.setModeCalls, setModeCall{sid, mode})
	return r.setModeErr
}

func (r *fullRT) SubmitAnswer(_ context.Context, sid int64, requestID string, questions []agentruntime.AskQuestion, answers []agentruntime.AskAnswer, skipped bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitAnswerCalls = append(r.submitAnswerCalls, submitAnswerCall{sid, requestID, questions, answers, skipped})
	return r.submitAnswerErr
}

func (r *fullRT) SubmitToolPermission(_ context.Context, sid int64, requestID string, allow, always bool, deny string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitToolPermCalls = append(r.submitToolPermCalls, submitToolPermCall{sid, requestID, allow, always, deny})
	return r.submitToolPermErr
}

func (r *fullRT) PendingWaiters(_ context.Context, _ int64) agentruntime.WaiterSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pendingWaiters
}

func (r *fullRT) GetGoal(_ context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getGoalCalls = append(r.getGoalCalls, goalCall{req: req})
	return &agentruntime.Goal{ThreadID: req.ProviderSessionID, Objective: "ship goal rpc", Status: "active"}, r.goalErr
}

func (r *fullRT) SetGoal(_ context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setGoalCalls = append(r.setGoalCalls, goalCall{req: req})
	if r.setGoalFn != nil {
		return r.setGoalFn(req)
	}
	return &agentruntime.Goal{ThreadID: req.ProviderSessionID, Objective: "ship goal rpc", Status: "active"}, r.goalErr
}

func (r *fullRT) ClearGoal(_ context.Context, req agentruntime.GoalRequest) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearGoalCalls = append(r.clearGoalCalls, goalCall{req: req})
	return true, r.goalErr
}

// bareRT only implements Runtime — type-asserting any sub-interface fails.
type bareRT struct{}

func (bareRT) Capabilities() capability.Capabilities { return capability.Capabilities{} }
func (bareRT) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event)
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

// recordingOutbound 扮演会话通知的推送端口(handlers.NotifierPort),并按到达顺序
// 记下每一帧。出口只有推送这一件事。
type recordingOutbound struct {
	mu      sync.Mutex
	frames  []notifyFrame
	resolve []devicefp.Initiator // NotifyFor 每次解析推送目标时收到的对端指纹

	// notifyFail 返回非 nil 时该条通知推送失败(连接已死 / 写超时)。
	notifyFail func(method string) error
	// offline 为真时解析不到活连接(对端不在线),推送无目标。
	offline bool

	notifyC chan struct{}
}

// notifyFrame 是推出去的一条通知。notification 是端口实际收到的那条 Protobuf 消息;
// params 是把它翻回 wire 形状之后的帧,断言读起来仍是领域语言(而且顺带证明推出去的
// 那条消息本身是完整、可解的)。
type notifyFrame struct {
	method       string
	params       any
	notification *agentrewire.RpcNotification
}

func newRecordingOutbound() *recordingOutbound {
	return &recordingOutbound{notifyC: make(chan struct{}, 64)}
}

// notifierFor 是注入给 handlers.RuntimeDeps.NotifyFor 的解析函数。
func (n *recordingOutbound) notifierFor(peer devicefp.Initiator) handlers.NotifierPort {
	n.mu.Lock()
	defer n.unlockAndSignal()
	n.resolve = append(n.resolve, peer)
	if n.offline {
		return nil
	}
	return n
}

// resolvedPeers 返回 NotifyFor 每次被调用时收到的对端指纹,按调用顺序。
func (n *recordingOutbound) resolvedPeers() []devicefp.Initiator {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]devicefp.Initiator(nil), n.resolve...)
}

// waitResolves 等到出口至少解析过 want 次推送目标。对端不在线时推不出帧,解析次数是
// 「这一帧已经走到出口了」唯一的观察点 —— 少了它,断言会跑在事件还排在 channel 里的
// 那一刻,离线那几帧于是随机地被算到重连之后。
func (n *recordingOutbound) waitResolves(t *testing.T, want int) {
	t.Helper()
	n.waitFor(t, func() bool { return len(n.resolvedPeers()) >= want },
		func() string { return fmt.Sprintf("%d resolves; got %v", want, n.resolvedPeers()) })
}

func (n *recordingOutbound) setOffline(off bool) {
	n.mu.Lock()
	n.offline = off
	n.mu.Unlock()
}

func (n *recordingOutbound) Notify(notification *agentrewire.RpcNotification) error {
	method, value, err := protowire.ProtoNotificationToWire(notification)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.unlockAndSignal()
	if n.notifyFail != nil {
		if err := n.notifyFail(method); err != nil {
			return err
		}
	}
	n.frames = append(n.frames, notifyFrame{method: method, params: framePointer(value), notification: notification})
	return nil
}

func (*recordingOutbound) Request(_ context.Context, _ string, _ any, _ any) error { return nil }

// unlockAndSignal 解锁并唤醒 waitFrames 的等待者(非阻塞)。
func (n *recordingOutbound) unlockAndSignal() {
	n.mu.Unlock()
	select {
	case n.notifyC <- struct{}{}:
	default:
	}
}

// framePointer 把 ProtoNotificationToWire 交回的值形帧换成指针形 —— 用例一律按指针
// 断言(生产上推的也是指针帧)。
func framePointer(value any) any {
	switch v := value.(type) {
	case wire.EventFrame:
		return &v
	case wire.RunResultDoneFrame:
		return &v
	case wire.AutonomousTurnStartedFrame:
		return &v
	}
	return value
}

func (n *recordingOutbound) snapshot() []notifyFrame {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]notifyFrame, len(n.frames))
	copy(out, n.frames)
	return out
}

// waitFrames blocks until n.snapshot() yields at least want frames, or test fails.
func (n *recordingOutbound) waitFrames(t *testing.T, want int) []notifyFrame {
	t.Helper()
	n.waitFor(t, func() bool { return len(n.snapshot()) >= want },
		func() string { return fmt.Sprintf("%d notify frames; got %d", want, len(n.snapshot())) })
	return n.snapshot()
}

// waitFramesUntil 等到快照满足 done 为止 —— 用于目标帧来自多个并发源、到达次序不固定
// 的场景。这类用例不能用 waitFrames 数条数:只要 want 小于总帧数,快照就可能在目标帧
// 到达之前被取走,断言随机落空。
func (n *recordingOutbound) waitFramesUntil(t *testing.T, done func([]notifyFrame) bool, describe func() string) []notifyFrame {
	t.Helper()
	n.waitFor(t, func() bool { return done(n.snapshot()) }, describe)
	return n.snapshot()
}

// waitTurnsDone 等到第 want 轮的终态帧。接着要再开一轮的用例必须等它：会话在终态帧之前才
// 落回空闲，按帧数等可能停在上一轮还没收尾的时候，下一轮就会被拒（ErrSessionRunning）。
func (n *recordingOutbound) waitTurnsDone(t *testing.T, want int) {
	t.Helper()
	count := func() int {
		done := 0
		for _, frame := range n.snapshot() {
			if frame.method == wire.NotifyRunResultDone {
				done++
			}
		}
		return done
	}
	n.waitFor(t, func() bool { return count() >= want },
		func() string { return fmt.Sprintf("%d finished turns; got %d", want, count()) })
}

func (n *recordingOutbound) waitFor(t *testing.T, done func() bool, describe func() string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for !done() {
		select {
		case <-n.notifyC:
		case <-deadline:
			t.Fatalf("timed out waiting for %s", describe())
		}
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

type sessionKey struct{ peer, session string }

// recordingSessions 扮演会话生命周期的写入口(handlers.SessionLifecyclePort)与读出口
// (handlers.SessionQueryPort)—— 生产上也是同一个仓储的两侧(daemon.daemonSessionStore)。
// 它记一条有序 steps,因为生命周期的价值全在**次序**上:起手 running、轮末 idle,顺序
// 颠倒的实现会让清单永远报错状态;同一批会话行也按这个次序推进,供读侧查。
type recordingSessions struct {
	mu      sync.Mutex
	starts  []handlers.SessionRecord
	log     []string
	stepC   chan struct{}
	rows    map[sessionKey]handlers.SessionRecord
	findErr error
	// finishEntered / finishHold 让用例把 fanout 卡在轮末收尾里,见 holdFinish。
	finishEntered chan struct{}
	finishHold    chan struct{}
}

func newRecordingSessions() *recordingSessions {
	return &recordingSessions{stepC: make(chan struct{}, 64), rows: map[sessionKey]handlers.SessionRecord{}}
}

func (s *recordingSessions) Start(_ context.Context, rec handlers.SessionRecord) error {
	s.mu.Lock()
	defer s.unlockAndSignal()
	s.starts = append(s.starts, rec)
	s.log = append(s.log, "start:"+rec.PeerSessionID)
	s.rows[sessionKey{peer: string(rec.PeerFingerprint), session: rec.PeerSessionID}] = rec
	return nil
}

func (s *recordingSessions) Running(_ context.Context, peer devicefp.Initiator, session string) error {
	s.mu.Lock()
	defer s.unlockAndSignal()
	s.log = append(s.log, "running:"+session)
	s.setLifecycleLocked(peer, session, wire.SessionLifecycleRunning)
	return nil
}

func (s *recordingSessions) Finish(_ context.Context, peer devicefp.Initiator, session string) error {
	s.awaitFinishRelease()
	s.mu.Lock()
	defer s.unlockAndSignal()
	s.log = append(s.log, "finish:"+session)
	s.setLifecycleLocked(peer, session, wire.SessionLifecycleIdle)
	return nil
}

// Fail 与 Finish 走同一道闸(holdFinish):对用例而言两者是同一个「轮末收尾」瞬间,
// 只是落的状态不同 —— 卡住收尾的那些用例不该因为这一轮恰好跑挂就漏掉闸。
func (s *recordingSessions) Fail(_ context.Context, peer devicefp.Initiator, session string) error {
	s.awaitFinishRelease()
	s.mu.Lock()
	defer s.unlockAndSignal()
	s.log = append(s.log, "fail:"+session)
	s.setLifecycleLocked(peer, session, wire.SessionLifecycleFailed)
	return nil
}

// holdFinish 把 fanout 卡在**轮末收尾**那一瞬间(这一轮已经结束,而生命周期行还没落回
// idle)。这一瞬间在生产上不是一闪而过:Finish 是一次同步的 SQLite 写,与流式落库抢锁
// 时能拖到几十毫秒以上。返回「已进入 Finish」的信号与放行函数。
func (s *recordingSessions) holdFinish() (<-chan struct{}, func()) {
	entered, hold := make(chan struct{}, 1), make(chan struct{})
	s.mu.Lock()
	s.finishEntered, s.finishHold = entered, hold
	s.mu.Unlock()
	return entered, sync.OnceFunc(func() { close(hold) })
}

// awaitFinishRelease 是 holdFinish 的受理侧:先报「进来了」,再等放行。没装闸时直接过。
func (s *recordingSessions) awaitFinishRelease() {
	s.mu.Lock()
	entered, hold := s.finishEntered, s.finishHold
	s.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if hold != nil {
		<-hold
	}
}

// Find / List 让 recordingSessions 同时充当**查询出口**(生产上是同一个仓储的两侧,
// 见 daemon.daemonSessionStore):Start / Running / Finish 按同样的语义推进这批行,
// 提交决策解不出会话时读的就是它们。
func (s *recordingSessions) Find(_ context.Context, peer devicefp.Initiator, session string) (*handlers.SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findErr != nil {
		return nil, s.findErr
	}
	row, ok := s.rows[sessionKey{peer: string(peer), session: session}]
	if !ok {
		return nil, nil
	}
	return &row, nil
}

func (s *recordingSessions) List(_ context.Context, peer devicefp.Initiator, _ handlers.SessionListFilter, offset, limit int) ([]handlers.SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []handlers.SessionRecord
	for k, row := range s.rows {
		if k.peer == string(peer) {
			out = append(out, row)
		}
	}
	if offset >= len(out) {
		return nil, nil
	}
	out = out[offset:]
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}

func (s *recordingSessions) ListByLifecycle(_ context.Context, peer devicefp.Initiator, state string, limit int) ([]handlers.SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []handlers.SessionRecord
	for k, row := range s.rows {
		if k.peer == string(peer) && row.LifecycleState == state {
			out = append(out, row)
		}
	}
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}

func (s *recordingSessions) ListCreatedSince(_ context.Context, createdFromMs int64) ([]handlers.SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []handlers.SessionRecord
	for _, row := range s.rows {
		if row.Createtime >= createdFromMs {
			out = append(out, row)
		}
	}
	return out, nil
}

func (s *recordingSessions) Count(_ context.Context, peer devicefp.Initiator, _ handlers.SessionListFilter) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for k := range s.rows {
		if k.peer == string(peer) {
			n++
		}
	}
	return n, nil
}

// setLifecycle 直接摆一条会话行的生命周期状态。interrupted 只由 daemon 启动清扫
// 写(R10),进程内没有触发点,只能这么造。
func (s *recordingSessions) setLifecycle(peer devicefp.Initiator, session, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setLifecycleLocked(peer, session, state)
}

func (s *recordingSessions) setLifecycleLocked(peer devicefp.Initiator, session, state string) {
	k := sessionKey{peer: string(peer), session: session}
	row := s.rows[k]
	row.PeerFingerprint, row.PeerSessionID, row.LifecycleState = peer, session, state
	s.rows[k] = row
}

func (s *recordingSessions) unlockAndSignal() {
	s.mu.Unlock()
	select {
	case s.stepC <- struct{}{}:
	default:
	}
}

func (s *recordingSessions) steps() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.log...)
}

func (s *recordingSessions) started() []handlers.SessionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]handlers.SessionRecord(nil), s.starts...)
}

func (s *recordingSessions) waitSteps(t *testing.T, want int) []string {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for len(s.steps()) < want {
		select {
		case <-s.stepC:
		case <-deadline:
			t.Fatalf("timed out waiting for %d lifecycle steps; got %v", want, s.steps())
		}
	}
	return s.steps()
}

func countStep(steps []string, want string) int {
	n := 0
	for _, s := range steps {
		if s == want {
			n++
		}
	}
	return n
}

type lockedLogBuffer struct {
	mu   sync.Mutex
	b    bytes.Buffer
	logs *observer.ObservedLogs
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var combined strings.Builder
	combined.WriteString(b.b.String())
	if b.logs != nil {
		for _, entry := range b.logs.All() {
			combined.WriteString(entry.Message)
			_, _ = fmt.Fprint(&combined, entry.ContextMap())
		}
	}
	return combined.String()
}

func captureRuntimeLogs(t *testing.T) *lockedLogBuffer {
	t.Helper()
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()
	core, observed := observer.New(zapcore.DebugLevel)
	oldLogger := logger.Default()
	logger.SetLogger(zap.New(core))
	captured := &lockedLogBuffer{logs: observed}
	log.SetOutput(captured)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		logger.SetLogger(oldLogger)
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})
	return captured
}

func setupRuntimeTest(t *testing.T, rt agentruntime.Runtime) (
	context.Context,
	*recordingOutbound,
	*mock_handlers.MockGatewayPort,
	*mock_handlers.MockLLMProviderLookupPort,
	*handlers.RuntimeHandlers,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	gw.EXPECT().MeterUsage(gomock.Any(), gomock.Any()).Return(true).AnyTimes()
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:    notif.notifierFor,
		Sessions:     sess,
		SessionQuery: sess,
		Gateway:      gw,
		Lookup:       lookup,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	return context.Background(), notif, gw, lookup, h
}

func setupRuntimeTestWithCLIOverlay(t *testing.T, rt agentruntime.Runtime,
	resolve func(string) (string, bool),
) (context.Context, *recordingOutbound, *handlers.RuntimeHandlers) {
	t.Helper()
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor:        func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		CLIPathForRuntime: resolve,
	})
	return context.Background(), notif, h
}

func setupRuntimeTestWithBackendConfig(t *testing.T, rt agentruntime.Runtime,
	resolve func(string) (enginesnapshot.Profile, bool),
) (context.Context, *recordingOutbound, *handlers.RuntimeHandlers) {
	t.Helper()
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: resolve,
	})
	return context.Background(), notif, h
}

// setupRuntimeTestWithSessions 同 setupRuntimeTest,但把会话生命周期出口也交回来
// 供断言用(其余用例不关心它,免得每个都多接一个返回值)。
func setupRuntimeTestWithSessions(t *testing.T, rt agentruntime.Runtime) (
	context.Context,
	*recordingOutbound,
	*recordingSessions,
	*handlers.RuntimeHandlers,
) {
	t.Helper()
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := newRuntimeHandlersOn(t, rt, sess, notif)
	return context.Background(), notif, sess, h
}

// newRuntimeHandlersOn 造一个共用**同一批会话行**、但内存会话表各自独立的 handler ——
// 生产上每条连接的 bindConn 都这么造一个(见 daemon.bindConn),而它们背后是同一个
// Daemon 级的会话仓储。判别「轮次真的结束了」与「这个 handler 从没拥有过它」需要的
// 正是这个形状。
func newRuntimeHandlersOn(t *testing.T, rt agentruntime.Runtime, sess *recordingSessions, notif *recordingOutbound) *handlers.RuntimeHandlers {
	return handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:    notif.notifierFor,
		Sessions:     sess,
		SessionQuery: sess,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
}

// engineProfileProto 把一份后端视图翻成线上的引擎配置(与桌面端发起时同一条转换);CLI 路径
// 不在其中,由调用方单列在 cli_path 上。
//
// 桌面端交来的永远是**完整配置**:它的后端视图来自库里那一行,名称经实体校验不会为空
// (见 handlers.engineProfileCarriesSettings)。用例只关心某一格设置时名称可以省,这里补上
// 类型名 —— 不补的话它就成了一条「只点名、不带设置」的空壳,而空壳必须能解析出账号配置
// (见 resolveTurnEngineProfile)。要造空壳用 engineProfileStub。
func engineProfileProto(t *testing.T, be engine_profile_entity.Backend) *agentrewire.EngineProfile {
	t.Helper()
	if strings.TrimSpace(be.Name) == "" {
		be.Name = be.Type
	}
	raw, err := json.Marshal(be)
	require.NoError(t, err)
	request, err := protowire.RunRequestToProto(wire.RunParams{Backend: raw})
	require.NoError(t, err)
	return request.GetEngineProfile()
}

// engineProfileStub 是账号侧派发的形状:只有运行时类型与已知的同步身份,没有任何设置
// (控制台 / agrctl 的新会话派发、以及只带 {type} 的续聊 / compact)。
func engineProfileStub(typ, syncID string) *agentrewire.EngineProfile {
	return &agentrewire.EngineProfile{Type: typ, SyncId: syncID}
}

// ── Capabilities ────────────────────────────────────────────────────────────

func TestRuntime_Run_GivenAccountCLIOverlay_WhenExecuting_ThenUsesOverlayWithoutPersistingItInBackendIdentity(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(runtimeType string) (string, bool) {
		assert.Equal(t, "claudecode", runtimeType, "the device's CLI path override is per runtime type")
		return "/private/bin/claude", true
	})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
		CLIPath: "/desktop/bin/claude",
	}
	be.SyncID = "backend-sync-1"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(71)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	assert.Equal(t, "/private/bin/claude", runReqs[0].req.Backend.CLIPath)
	assert.Equal(t, "/desktop/bin/claude", be.CLIPath, "the overlay is applied to the execution copy only")
}

func TestRuntime_Run_GivenNoSuccessfulAccountSnapshot_WhenExecuting_ThenKeepsPairedDesktopCLIPath(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
		CLIPath: "/paired/bin/claude",
	}

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(72)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	assert.Equal(t, "/paired/bin/claude", runReqs[0].req.Backend.CLIPath,
		"logged-out daemons and pre-snapshot paired desktop calls keep their existing execution path")
}

// Given 一轮 runtime.run 带了引擎配置（以及单列的 CLI 路径），When 执行，Then 交给 runtime 的
// 后端按引擎配置建（设置、同步身份、单列的 CLI 路径）—— spec 2026-11-25「开一轮的请求带引擎
// 配置（而不是后端）」。
func TestRuntime_Run_GivenEngineProfile_WhenExecuting_ThenBuildsTheTurnFromIt(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: &agentrewire.EngineProfile{
			Id: 31, SyncId: "profile-31", Type: string(engine_profile_entity.TypeClaudeCode), Name: "desktop claude",
			LlmModelKey: "model-x", DefaultPermissionMode: "acceptEdits",
		},
		CliPath:        "/engine/claude",
		ConversationId: convID(73),
	})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	got := runReqs[0].req.Backend
	require.NotNil(t, got)
	assert.Equal(t, "profile-31", got.SyncID)
	assert.Equal(t, "model-x", got.LLMModelKey)
	assert.Equal(t, "acceptEdits", got.DefaultPermissionMode)
	assert.Equal(t, "/engine/claude", got.CLIPath)
}

// Given runtime.run 只有引擎配置这一条路(没有别的执行目标字段),
// When 一条请求不带引擎配置,Then 执行端读不出运行时类型,拒绝这一轮,不开任何 runtime。
func TestRuntime_Run_GivenNoEngineProfile_WhenExecuting_ThenRefusedWithoutStartingATurn(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h := setupRuntimeTestWithCLIOverlay(t, rt, func(string) (string, bool) { return "", false })

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: convID(74), UserText: "hi"})
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
	assert.Contains(t, rpcErr.Message, "engine profile")
	rt.mu.Lock()
	defer rt.mu.Unlock()
	assert.Empty(t, rt.runReqs)
}

func TestRuntime_Run_GivenBrowserDispatchBySyncID_WhenSnapshotHasACPConfig_ThenAppliesConfigBeforeRuntimeStarts(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithBackendConfig(t, rt, func(syncID string) (enginesnapshot.Profile, bool) {
		assert.Equal(t, "be-acp", syncID)
		return enginesnapshot.Profile{EngineProfileConfig: syncwire.EngineProfileConfig{
			ACPCommand: "npx",
			ACPArgs:    []string{"-y", "@agentclientprotocol/codex-acp"},
		}}, true
	})
	// 浏览器/云派发只带 type + sync_id:身份在,启动配置不在。
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeACP),
		},
	}
	be.SyncID = "be-acp"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(81)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	require.NotNil(t, runReqs[0].req.Backend)
	assert.Equal(t, "npx", runReqs[0].req.Backend.ACPCommand)
	assert.Equal(t, []string{"-y", "@agentclientprotocol/codex-acp"}, runReqs[0].req.Backend.ACPArgs)
}

// TestRuntime_Run_GivenSnapshotConfig_WhenApplying_ThenReplacesWholeConfigNotOneField
// 快照里的 config 是「整份替换」而不是逐字段补空:缺席的独占键必须变空,否则
// 直接桌面调用残留在本轮副本上的旧值会把账号配置盖回去。
func TestRuntime_Run_GivenSnapshotConfig_WhenApplying_ThenReplacesWholeConfigNotOneField(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithBackendConfig(t, rt, func(string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{EngineProfileConfig: syncwire.EngineProfileConfig{Sandbox: "read-only"}}, true
	})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:     string(engine_profile_entity.TypeCodex),
			Approval: "never",
		},
	}
	be.SyncID = "be-codex"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(82)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	require.NotNil(t, runReqs[0].req.Backend)
	assert.Equal(t, "read-only", runReqs[0].req.Backend.Sandbox)
	assert.Empty(t, runReqs[0].req.Backend.Approval, "fields absent from the snapshot config must be cleared")
}

func TestRuntime_Run_GivenNoSnapshotEntry_WhenRequestAlreadyHasBackendConfig_ThenLeavesItUnchanged(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, h := setupRuntimeTestWithBackendConfig(t, rt, func(string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{}, false
	})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:       string(engine_profile_entity.TypeACP),
			ACPCommand: "desktop-agent",
			ACPArgs:    []string{"--desktop"},
		},
	}
	be.SyncID = "be-acp"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(83)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	require.NotNil(t, runReqs[0].req.Backend)
	assert.Equal(t, "desktop-agent", runReqs[0].req.Backend.ACPCommand)
	assert.Equal(t, []string{"--desktop"}, runReqs[0].req.Backend.ACPArgs)
}

// TestRuntime_Run_GivenNoSnapshotEntryAndNoCommand_WhenDispatchingACP_ThenReturnsReadableMissingCommandError
// 空快照条目不是崩溃条件:空壳请求交给真实 ACP runtime,得到的是既有的可读错误。
func TestRuntime_Run_GivenNoSnapshotEntryAndNoCommand_WhenDispatchingACP_ThenReturnsReadableMissingCommandError(t *testing.T) {
	ctx, _, h := setupRuntimeTestWithBackendConfig(t, acp.New(), func(string) (enginesnapshot.Profile, bool) {
		return enginesnapshot.Profile{}, false
	})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeACP),
		},
	}
	be.SyncID = "be-acp"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(84)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no acpCommand configured")
}

func TestRuntime_Run_GivenBackendConfigAndCLIPathOverlay_WhenExecuting_ThenKeepsOverlaySeparate(t *testing.T) {
	rt := &fullRT{}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(string) (enginesnapshot.Profile, bool) {
			return enginesnapshot.Profile{EngineProfileConfig: syncwire.EngineProfileConfig{DefaultPermissionMode: "plan"}}, true
		},
		CLIPathForRuntime: func(string) (string, bool) { return "/private/bin/claude", true },
	})
	ctx := context.Background()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
		CLIPath: "/desktop/bin/claude",
	}
	be.SyncID = "be-1"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(85)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	rt.mu.Lock()
	runReqs := append([]runCall(nil), rt.runReqs...)
	rt.mu.Unlock()
	require.Len(t, runReqs, 1)
	require.NotNil(t, runReqs[0].req.Backend)
	assert.Equal(t, "plan", runReqs[0].req.Backend.DefaultPermissionMode)
	assert.Equal(t, "/private/bin/claude", runReqs[0].req.Backend.CLIPath)
}

func TestRuntime_Capabilities_Found(t *testing.T) {
	rt := &fullRT{cap: capability.Capabilities{}}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)

	out, err := h.Capabilities(ctx, &agentrewire.RuntimeCapabilitiesRequest{BackendType: string(engine_profile_entity.TypeClaudeCode)})
	require.NoError(t, err)
	assert.Empty(t, out.GetCapabilities())
	assert.Equal(t, &agentrewire.PermissionModeMeta{}, out.GetPermissionMode())
}

func TestRuntime_Capabilities_Unknown(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, nil)
	_, err := h.Capabilities(ctx, &agentrewire.RuntimeCapabilitiesRequest{BackendType: "nope"})
	require.Error(t, err)
}

func TestRuntime_GoalRoutesWithoutActiveTurn(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	objective := "ship goal rpc"
	status := "active"
	budget := 123
	tokenBudget := int32(budget)
	params := &agentrewire.RuntimeGoalRequest{
		ConversationId:    convID(42),
		AgentId:           7,
		ProviderSessionId: "thread-goal",
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeCodex),
				Name: "codex",
			},
		}),
		Cwd:         "/tmp/work",
		Objective:   &objective,
		Status:      &status,
		TokenBudget: &tokenBudget,
	}

	setOut, err := h.SetGoal(ctx, params)
	require.NoError(t, err)
	require.NotNil(t, setOut.GetGoal())
	assert.Equal(t, "thread-goal", setOut.GetGoal().GetThreadId())
	require.Len(t, rt.setGoalCalls, 1)
	setReq := rt.setGoalCalls[0].req
	assert.Equal(t, handlers.RuntimeSessionKey(convID(42)), setReq.SessionID)
	assert.Equal(t, int64(7), setReq.AgentID)
	assert.Equal(t, "thread-goal", setReq.ProviderSessionID)
	assert.Equal(t, "/tmp/work", setReq.Cwd)
	require.NotNil(t, setReq.Backend)
	assert.Equal(t, string(engine_profile_entity.TypeCodex), setReq.Backend.Type)
	require.NotNil(t, setReq.Objective)
	assert.Equal(t, "ship goal rpc", *setReq.Objective)
	require.NotNil(t, setReq.Status)
	assert.Equal(t, "active", *setReq.Status)
	require.NotNil(t, setReq.TokenBudget)
	assert.Equal(t, 123, *setReq.TokenBudget)

	getOut, err := h.GetGoal(ctx, params)
	require.NoError(t, err)
	require.NotNil(t, getOut.GetGoal())
	assert.Equal(t, "thread-goal", getOut.GetGoal().GetThreadId())
	require.Len(t, rt.getGoalCalls, 1)
	require.NotNil(t, rt.getGoalCalls[0].req.Backend)
	assert.Equal(t, string(engine_profile_entity.TypeCodex), rt.getGoalCalls[0].req.Backend.Type)

	clearOut, err := h.ClearGoal(ctx, params)
	require.NoError(t, err)
	assert.True(t, clearOut.GetCleared())
	require.Len(t, rt.clearGoalCalls, 1)
	require.NotNil(t, rt.clearGoalCalls[0].req.Backend)
	assert.Equal(t, string(engine_profile_entity.TypeCodex), rt.clearGoalCalls[0].req.Backend.Type)
}

func TestRuntime_GoalWithProviderUsesDaemonProviderAndGateway(t *testing.T) {
	rt := &fullRT{}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             3,
			Type:           string(engine_profile_entity.TypeCodex),
			Name:           "codex",
			LLMProviderKey: "provider-key",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "provider-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "provider-key",
		Type:        string(llm_provider_entity.TypeOpenAIResponse),
		Status:      consts.ACTIVE,
	}, nil).Times(2)
	lookup.EXPECT().ResolveModel(ctx, "provider-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "gpt-5-codex"}, nil).Times(2)
	gw.EXPECT().URL().Return("http://127.0.0.1:12345").Times(2)
	// 会话的常驻 token(ttl=0),与 turn 共用:goal 起的进程会留给后面的轮次,token 不能随这次调用
	// 作废 —— 没有 RevokeToken 期望,撤销即失败。
	gw.EXPECT().IssueTokenFor(ctx, gomock.Any(), "provider-key", "", time.Duration(0)).Return("session-token", nil).Times(1)
	gw.EXPECT().SetTokenTarget("session-token", "provider-key", "").Return("provider-key", true).AnyTimes()

	for range 2 {
		_, err := h.GetGoal(ctx, &agentrewire.RuntimeGoalRequest{
			ConversationId:    convID(42),
			AgentId:           7,
			ProviderSessionId: "thread-goal",
			EngineProfile:     engineProfileProto(t, be), CliPath: be.CLIPath,
		})
		require.NoError(t, err)
	}
	require.Len(t, rt.getGoalCalls, 2)
	assert.Equal(t, "session-token", rt.getGoalCalls[1].req.GatewayToken)
	req := rt.getGoalCalls[0].req
	require.NotNil(t, req.Provider)
	assert.Equal(t, "provider-key", req.Provider.ProviderKey)
	require.NotNil(t, req.Effective)
	assert.Equal(t, "gpt-5-codex", req.Effective.ModelID)
	assert.Equal(t, "http://127.0.0.1:12345", req.GatewayURL)
	assert.Equal(t, "session-token", req.GatewayToken)
}

func TestRuntime_GoalMissingBackendReturnsNoActiveTurn(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)

	_, err := h.GetGoal(ctx, &agentrewire.RuntimeGoalRequest{ConversationId: convID(42), ProviderSessionId: "thread-goal"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// ── Run ─────────────────────────────────────────────────────────────────────

func TestRuntime_Run_DefaultAgentreSkillPackForClaudeCode(t *testing.T) {
	cases := []struct {
		name      string
		backend   engine_profile_entity.BackendType
		requested map[string]bool
		want      map[string]bool
	}{
		{
			name:      "console-started Claude Code run without EnabledPlugins enables agentre@agentre",
			backend:   engine_profile_entity.TypeClaudeCode,
			requested: nil,
			want:      map[string]bool{"agentre@agentre": true},
		},
		{
			name:      "explicitly disabled agentre@agentre stays off",
			backend:   engine_profile_entity.TypeClaudeCode,
			requested: map[string]bool{"agentre@agentre": false},
			want:      map[string]bool{"agentre@agentre": false},
		},
		{
			name:      "legacy agrctl@agentre=false turns off agentre@agentre",
			backend:   engine_profile_entity.TypeClaudeCode,
			requested: map[string]bool{"agrctl@agentre": false},
			want:      map[string]bool{"agentre@agentre": false},
		},
		{
			name:      "non-Claude backend does not inject agentre@agentre",
			backend:   engine_profile_entity.TypeCodex,
			requested: nil,
			want:      nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &fullRT{}
			rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				ch := make(chan agentruntime.Event, 1)
				ch <- agentruntime.Done{}
				close(ch)
				return ch, &agentruntime.RunResult{ProviderSessionID: "psid-1"}, nil
			}
			ctx, notif, _, _, h := setupRuntimeTest(t, rt)
			be := engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					ID:   1,
					Type: string(tc.backend),
					Name: "x",
				},
			}
			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
				EngineProfile:  engineProfileProto(t, be),
				CliPath:        be.CLIPath,
				ConversationId: convID(42),
				AgentId:        7,
				Cwd:            "/tmp",
				UserText:       "hello",
				EnabledPlugins: tc.requested,
			})
			require.NoError(t, err)
			require.Len(t, rt.runReqs, 1)
			assert.Equal(t, tc.want, rt.runReqs[0].req.EnabledPlugins)
			_ = notif.waitFrames(t, 2)
		})
	}
}

func TestRuntime_Run_NoProvider_EmitsEventsAndDone(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 3)
		ch <- agentruntime.TextDelta{Text: "hi"}
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{
			ProviderSessionID: "psid-1",
			Model:             "claude-sonnet-4-6",
			ContextWindow:     200000,
		}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypePiAgent),
			Name: "x",
		},
	}
	ack, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		AgentId:        7,
		Cwd:            "/tmp",
		UserText:       "hello",
		Compact:        true,
		EnabledPlugins: map[string]bool{"browser@openai-bundled": true},
	})
	require.NoError(t, err)
	assert.Equal(t, convID(42), ack.GetConversationId())
	assert.Equal(t, "psid-1", ack.GetProviderSessionId())
	require.Len(t, rt.runReqs, 1)
	assert.True(t, rt.runReqs[0].req.Compact)
	assert.Equal(t, map[string]bool{"browser@openai-bundled": true}, rt.runReqs[0].req.EnabledPlugins)

	// 1 turnStarted + 2 events + 1 runResultDone = 4 frames expected.
	frames := notif.waitFrames(t, 4)

	assert.Equal(t, wire.NotifyTurnStarted, frames[0].method)
	assert.Equal(t, wire.NotifyEvent, frames[1].method)
	assert.Equal(t, wire.NotifyEvent, frames[2].method)
	assert.Equal(t, wire.NotifyRunResultDone, frames[3].method)

	// First event frame must carry sessionId 42 and a text_delta event payload.
	ef0, ok := frames[1].params.(*wire.EventFrame)
	require.True(t, ok, "expected wire.EventFrame, got %T", frames[1].params)
	assert.Equal(t, convID(42), ef0.ConversationID)
	assert.Equal(t, agentruntime.TextDelta{Text: "hi"}, ef0.Event)

	// Final frame carries the RunResult fields.
	done, ok := frames[3].params.(*wire.RunResultDoneFrame)
	require.True(t, ok, "expected wire.RunResultDoneFrame, got %T", frames[3].params)
	assert.Equal(t, convID(42), done.ConversationID)
	assert.Equal(t, "psid-1", done.ProviderSessionID)
	assert.Equal(t, "claude-sonnet-4-6", done.Model)
	assert.Equal(t, 200000, done.ContextWindow)
	assert.Empty(t, done.StopErrMsg)
	assert.Zero(t, done.StopErrCode)

	// Session must be cleared after fanout finishes so subsequent Steer
	// returns ErrNoActiveTurn — exercised by a follow-up call.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, err = h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(42), Text: "late"})
		assert.Error(c, err)
	}, time.Second, 10*time.Millisecond)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRuntime_Run_GivenRPCContextEndsAfterAck_ThenNonPiTurnKeepsDelivering(t *testing.T) {
	events := make(chan agentruntime.Event, 2)
	var runCtx context.Context
	rt := &fullRT{}
	rt.runFn = func(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		runCtx = ctx
		return events, &agentruntime.RunResult{}, nil
	}
	baseCtx, notif, _, _, h := setupRuntimeTest(t, rt)
	rpcCtx, cancelRPC := context.WithCancel(baseCtx)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(rpcCtx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(43),
		UserText:       "hello",
	})
	require.NoError(t, err)
	cancelRPC() // Protobuf writes the ACK, then ends the per-request context.

	select {
	case <-runCtx.Done():
		t.Fatal("runtime turn context ended with the acknowledged RPC")
	default:
	}
	events <- agentruntime.TextDelta{Text: "assistant reply"}
	events <- agentruntime.Done{}
	close(events)

	frames := notif.waitFrames(t, 4) // turnStarted + assistant + done + terminal result
	assert.Equal(t, agentruntime.TextDelta{Text: "assistant reply"}, frames[1].params.(*wire.EventFrame).Event)
	assert.Equal(t, wire.NotifyRunResultDone, frames[3].method)
}

func TestRuntime_Run_ForwardsContentBearingEventsWithoutLoggingPayload(t *testing.T) {
	const (
		inputSentinel   = "SENTINEL_DAEMON_TOOL_INPUT"
		resultSentinel  = "SENTINEL_DAEMON_TOOL_RESULT"
		metaSentinel    = "SENTINEL_DAEMON_TOOL_META"
		taskSentinel    = "SENTINEL_DAEMON_SUBAGENT_TASK"
		summarySentinel = "SENTINEL_DAEMON_SUBAGENT_SUMMARY"
		runErrSentinel  = "SENTINEL_DAEMON_SUBAGENT_RUN_ERROR"
		stopErrSentinel = "SENTINEL_DAEMON_STOP_ERROR"
	)
	events := []agentruntime.Event{
		agentruntime.ToolCall{ID: "outer-safe-id", Name: "subagent", Input: json.RawMessage(`{"task":"` + inputSentinel + `"}`)},
		agentruntime.ToolResult{ToolCallID: "outer-safe-id", Content: resultSentinel, Meta: json.RawMessage(`{"detail":"` + metaSentinel + `"}`)},
		agentruntime.SubagentStarted{ToolCallID: "outer-safe-id", Info: agentruntime.SubagentInfo{
			Mode: "parallel", Runs: []agentruntime.SubagentRun{{ID: "run-safe-1", Task: taskSentinel, Status: "running"}},
		}},
		agentruntime.SubagentProgress{ToolCallID: "outer-safe-id", Info: agentruntime.SubagentInfo{
			Mode: "parallel", Runs: []agentruntime.SubagentRun{{ID: "run-safe-1", Task: taskSentinel, Status: "completed", Summary: summarySentinel}},
		}},
		agentruntime.SubagentDone{ToolCallID: "outer-safe-id", Info: agentruntime.SubagentInfo{
			Mode: "parallel", Runs: []agentruntime.SubagentRun{{ID: "run-safe-1", Task: taskSentinel, Status: "failed", Summary: summarySentinel, ErrorMessage: runErrSentinel}},
		}},
	}
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, len(events))
		for _, event := range events {
			ch <- event
		}
		close(ch)
		return ch, &agentruntime.RunResult{StopErr: errors.New(stopErrSentinel)}, nil
	}
	captured := captureRuntimeLogs(t)
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(142)})
	require.NoError(t, err)
	frames := notif.waitFrames(t, len(events)+2) // +1 turnStarted, +1 runResultDone

	var forwarded strings.Builder
	for _, frame := range frames {
		switch params := frame.params.(type) {
		case wire.EventFrame:
			forwarded.WriteString(eventText(t, params.Event))
		case *wire.EventFrame:
			forwarded.WriteString(eventText(t, params.Event))
		case wire.RunResultDoneFrame:
			forwarded.WriteString(params.StopErrMsg)
		case *wire.RunResultDoneFrame:
			forwarded.WriteString(params.StopErrMsg)
		}
	}
	for _, sentinel := range []string{inputSentinel, resultSentinel, metaSentinel, taskSentinel, summarySentinel, runErrSentinel, stopErrSentinel} {
		assert.Contains(t, forwarded.String(), sentinel, "wire forwarding must remain lossless")
	}
	require.Eventually(t, func() bool {
		logs := captured.String()
		return strings.Contains(logs, "handlers.RuntimeHandlers.fanout: session ended") &&
			strings.Contains(logs, "runtime.autonomousTurn: source closed")
	}, time.Second, 10*time.Millisecond)
	for _, sentinel := range []string{inputSentinel, resultSentinel, metaSentinel, taskSentinel, summarySentinel, runErrSentinel, stopErrSentinel} {
		assert.NotContains(t, captured.String(), sentinel)
	}
}

func TestRuntime_Run_AutonomousPayloadAndStopErrorRemainForwardedButNotLogged(t *testing.T) {
	const (
		resultSentinel  = "SENTINEL_DAEMON_AUTONOMOUS_RESULT"
		metaSentinel    = "SENTINEL_DAEMON_AUTONOMOUS_META"
		stopErrSentinel = "SENTINEL_DAEMON_AUTONOMOUS_STOP_ERROR"
	)
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	rt.autoFn = func(_ int64) <-chan agentruntime.AutonomousTurn {
		out := make(chan agentruntime.AutonomousTurn, 1)
		events := make(chan agentruntime.Event, 1)
		events <- agentruntime.ToolResult{
			ToolCallID: "autonomous-safe-id",
			Content:    resultSentinel,
			Meta:       json.RawMessage(`{"detail":"` + metaSentinel + `"}`),
		}
		close(events)
		out <- agentruntime.AutonomousTurn{
			Events:  events,
			Result:  &agentruntime.RunResult{StopErr: errors.New(stopErrSentinel)},
			Trigger: "background_task",
		}
		close(out)
		return out
	}
	captured := captureRuntimeLogs(t)
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(143)})
	require.NoError(t, err)
	// 主轮 fanout 与自主轮是两个并发源,帧序不固定(带 StopErrMsg 的自主轮 done 帧可能
	// 排在最后)。屏障必须等到三个哨兵都转发到位,数固定条数会在它到达前就取走快照。
	sentinels := []string{resultSentinel, metaSentinel, stopErrSentinel}
	forwardedText := func(frames []notifyFrame) string {
		var forwarded strings.Builder
		for _, frame := range frames {
			switch params := frame.params.(type) {
			case wire.EventFrame:
				forwarded.WriteString(eventText(t, params.Event))
			case *wire.EventFrame:
				forwarded.WriteString(eventText(t, params.Event))
			case wire.RunResultDoneFrame:
				forwarded.WriteString(params.StopErrMsg)
			case *wire.RunResultDoneFrame:
				forwarded.WriteString(params.StopErrMsg)
			}
		}
		return forwarded.String()
	}
	missing := func(frames []notifyFrame) []string {
		text := forwardedText(frames)
		var out []string
		for _, sentinel := range sentinels {
			if !strings.Contains(text, sentinel) {
				out = append(out, sentinel)
			}
		}
		return out
	}
	frames := notif.waitFramesUntil(t,
		func(frames []notifyFrame) bool { return len(missing(frames)) == 0 },
		func() string {
			snapshot := notif.snapshot()
			return fmt.Sprintf("autonomous sentinels %v to be forwarded; still missing %v after %d frames",
				sentinels, missing(snapshot), len(snapshot))
		})

	forwarded := forwardedText(frames)
	for _, sentinel := range sentinels {
		assert.Contains(t, forwarded, sentinel, "autonomous wire forwarding must remain lossless")
	}
	require.Eventually(t, func() bool {
		logs := captured.String()
		return strings.Contains(logs, "runtime.autonomousTurn: forwarded") &&
			strings.Contains(logs, "runtime.autonomousTurn: source closed") &&
			strings.Contains(logs, "handlers.RuntimeHandlers.fanout: session ended")
	}, time.Second, 10*time.Millisecond)
	for _, sentinel := range []string{resultSentinel, metaSentinel, stopErrSentinel} {
		assert.NotContains(t, captured.String(), sentinel)
	}
}

func TestRuntime_Run_ForwardsAutonomousTurn(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "psid-1"}, nil
	}
	rt.autoFn = func(_ int64) <-chan agentruntime.AutonomousTurn {
		out := make(chan agentruntime.AutonomousTurn, 1)
		evs := make(chan agentruntime.Event, 1)
		evs <- agentruntime.TextDelta{Text: "autonomous:listing"}
		close(evs)
		out <- agentruntime.AutonomousTurn{
			Events:  evs,
			Result:  &agentruntime.RunResult{ProviderSessionID: "psid-1", Model: "claude-sonnet-4-6"},
			Trigger: "background_task",
		}
		close(out)
		return out
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), AgentId: 7, Cwd: "/tmp", UserText: "hi",
	})
	require.NoError(t, err)

	// run fanout: turnStarted + Done + runResultDone = 3;autonomous: Started + Event +
	// Done = 3 → 6 total。少等一帧就是把「第 6 帧赶没赶上」交给调度:两条 goroutine
	// 交错着发,等够 5 就取快照时缺的那一条是谁全看运气。
	frames := notif.waitFrames(t, 6)

	// 只挑自主续轮三类帧,断言顺序 + 内容(与 run 帧的交错无关)。
	var (
		started   *wire.AutonomousTurnStartedFrame
		autoEvent *wire.EventFrame
		autoDone  *wire.RunResultDoneFrame
		order     []string
	)
	for _, f := range frames {
		switch f.method {
		case wire.NotifyAutonomousTurnStarted:
			order = append(order, "started")
			started = f.params.(*wire.AutonomousTurnStartedFrame)
		case wire.NotifyAutonomousTurnEvent:
			order = append(order, "event")
			autoEvent = f.params.(*wire.EventFrame)
		case wire.NotifyAutonomousTurnDone:
			order = append(order, "done")
			autoDone = f.params.(*wire.RunResultDoneFrame)
		}
	}
	require.NotNil(t, started)
	require.NotNil(t, autoEvent)
	require.NotNil(t, autoDone)
	assert.Equal(t, []string{"started", "event", "done"}, order)
	assert.Equal(t, convID(42), started.ConversationID)
	assert.Equal(t, "background_task", started.Trigger)
	assert.Equal(t, convID(42), autoEvent.ConversationID)
	assert.Equal(t, agentruntime.TextDelta{Text: "autonomous:listing"}, autoEvent.Event)
	assert.Equal(t, convID(42), autoDone.ConversationID)
	assert.Equal(t, "claude-sonnet-4-6", autoDone.Model)
}

// R18 的「发起方标记」已经撤掉:用户那一句现在只以**持久帧**的身份出去一次
// (见 TestRuntime_Run_GivenPeerSubmittedTurn_ThenTheUserMessageGoesOutExactlyOnce),
// 提交方身份骑在那一行的正文里。所以带设备身份的一轮也不再往事件流开头插一条
// user_message —— 没接转录出口的这一档因此一条 user_message 都不发,事件流与本机
// 发送逐帧一致。
func TestRuntime_Run_GivenPeerSource_ThenNoUserMessageMarkerIsInjected(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 3)
		ch <- agentruntime.TextDelta{Text: "reply"}
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "psid-1"}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId:   convID(42),
		AgentId:          7,
		Cwd:              "/tmp",
		UserText:         "浏览器发来的消息",
		SourceDevice:     "sha256:web-device",
		SourceDeviceName: "Chrome · macOS",
	})
	require.NoError(t, err)

	// 开始 + 后端事件 + 终态 = 3 帧;标记那一格没有了。
	frames := notif.waitFrames(t, 3)

	require.Equal(t, wire.NotifyTurnStarted, frames[0].method)
	require.Equal(t, wire.NotifyEvent, frames[1].method)
	ef0, ok := frames[1].params.(*wire.EventFrame)
	require.True(t, ok, "expected EventFrame, got %T", frames[1].params)
	assert.Equal(t, convID(42), ef0.ConversationID)
	assert.IsType(t, agentruntime.TextDelta{}, ef0.Event,
		"开轮之后紧接着的该是后端第一条事件,不是另插的一条 user_message")
}

// 桌面端自己发消息不带 SourceDevice。它与上一条是同一条不变量的两面:带不带设备身份,
// 事件流里都不该多出一条 user_message 标记。
func TestRuntime_Run_NoUserMessageMarkerWhenNoSource(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 2)
		ch <- agentruntime.TextDelta{Text: "hi"}
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "psid-1"}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), AgentId: 7, Cwd: "/tmp", UserText: "hi",
	})
	require.NoError(t, err)

	frames := notif.waitFrames(t, 4)
	ef0, ok := frames[1].params.(*wire.EventFrame)
	require.True(t, ok)
	assert.IsType(t, agentruntime.TextDelta{}, ef0.Event, "没有 SourceDevice 就不该注入 user_message 标记")
}

// TestRuntime_Run_GivenDesktopCtlToken_ThenItIsNeverLogged 钉死桌面端交来的 agrctl 会话
// token 是密钥:整轮(含 fanout 收尾的汇总日志)都不进日志。归属本身由 CtlSessions 的
// 用例与 ctlproxy_run_test 钉住。
func TestRuntime_Run_GivenDesktopCtlToken_ThenItIsNeverLogged(t *testing.T) {
	const token = "SENTINEL_DESKTOP_CTL_TOKEN"
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	captured := captureRuntimeLogs(t)
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(61), UserText: "hi",
		DesktopCtlToken: token, DesktopSessionId: 55,
	})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 3)
	// fanout 在 runResultDone 之后还会记一条汇总:等它落下再断言、再让 cleanup 换回全局
	// logger(否则断言看不到它,cleanup 也会与它读全局 logger 竞争)。
	require.Eventually(t, func() bool {
		return strings.Contains(captured.String(), "fanout: session ended")
	}, 5*time.Second, 5*time.Millisecond)
	assert.NotContains(t, captured.String(), token, "the desktop ctl token must never be logged")
}

func TestRuntime_Run_BuiltinBackend_Rejected(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeBuiltin),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath})
	require.Error(t, err)
}

// agentred 能存 Hermes 的登录并测连接,但不跑 hermes runtime:即使注册表能解出一个
// runtime(这里的 fullRT 对任何类型都应答),Run 也要在边界上明确拒掉,而不是开起一轮。
func TestRuntime_Run_HermesBackend_Rejected(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   9,
			Type: string(engine_profile_entity.TypeHermes),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(92), UserText: "hi",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hermes backend not supported in agentred")
}

func TestRuntime_Run_OpenClawRemoteSecretUnavailable(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, nil)
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   9,
				Type: string(engine_profile_entity.TypeOpenClaw),
			},
			DeviceFingerprint: "7",
		}),
		ConversationId: convID(91),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remote secret enrollment is unavailable")
}

func TestRuntime_Run_UnknownBackendType_Errors(t *testing.T) {
	// runtimeFor returns nil for unknown type.
	ctx, _, _, _, h := setupRuntimeTest(t, nil)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: "ghost",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath})
	require.Error(t, err)
}

// TestRuntime_Run_EffectiveKeyPreferredOverAgentBinding 钉死决策 9:wire 带的
// effectiveProviderKey(会话 provider_key 优先,chat_svc 组装)优先于 agent 绑定 ——
// daemon 必须按 wire 的 key 自解,而不是只认 be.LLMProviderKey。
func TestRuntime_Run_EffectiveKeyPreferredOverAgentBinding(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "agent-bound-key",
		},
	}
	// 会话所选供应商在 daemon 上也存在 → 用它,不用 agent 绑定。
	lookup.EXPECT().FindByKey(ctx, "session-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "session-key", Type: string(llm_provider_entity.TypeAnthropic),
		Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "session-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "session-key",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "session-key", rt.runReqs[0].req.Provider.ProviderKey, "远端必须按 wire effectiveProviderKey 自解")
}

// TestRuntime_Run_EffectiveKeyMissing_FallsBackToAgentBinding 钉死决策 9 回退:会话
// provider_key 在 daemon 缺失 → 回退 agent 绑定执行,并在 ack 回传 providerFallbackKey
// 信号,桌面端据此追加一条持久 notice(与本地 Q3 一致)。
func TestRuntime_Run_EffectiveKeyMissing_FallsBackToAgentBinding(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "agent-bound-key",
		},
	}
	// 会话所选供应商在 daemon 缺失 → 查 agent 绑定。
	lookup.EXPECT().FindByKey(ctx, "session-key").Return(nil, errors.New("provider session-key not configured"))
	lookup.EXPECT().FindByKey(ctx, "agent-bound-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "agent-bound-key", Type: string(llm_provider_entity.TypeAnthropic),
		Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "agent-bound-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	ack, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "session-key",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "agent-bound-key", rt.runReqs[0].req.Provider.ProviderKey, "缺会话 key 时应回退 agent 绑定")
	assert.Equal(t, "session-key", ack.GetProviderFallbackKey(), "回退必须回传信号供桌面端追加 notice")
}

// TestRuntime_Run_EffectiveKeyInactive_FallsBackToAgentBinding 钉死决策 9 回退的非
// active 分支:会话 provider_key 指向的供应商停用(IsActive=false)同样回退 agent 绑定
// 并回传信号。
func TestRuntime_Run_EffectiveKeyInactive_FallsBackToAgentBinding(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "agent-bound-key",
		},
	}
	// 会话所选供应商已停用(Status=0) → 回退 agent 绑定。
	lookup.EXPECT().FindByKey(ctx, "session-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "session-key", Type: string(llm_provider_entity.TypeAnthropic),
		Status: 0,
	}, nil)
	lookup.EXPECT().FindByKey(ctx, "agent-bound-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "agent-bound-key", Type: string(llm_provider_entity.TypeAnthropic),
		Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "agent-bound-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	ack, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "session-key",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "agent-bound-key", rt.runReqs[0].req.Provider.ProviderKey, "非 active 会话 key 应回退 agent 绑定")
	assert.Equal(t, "session-key", ack.GetProviderFallbackKey())
}

// TestRuntime_Run_EffectiveKeyMissing_NoAgentBinding_FallsBackToCLILogin 钉死决策 9
// 边界:会话 provider_key 在 daemon 缺失且 agent 未绑定任何供应商(CLI 登录态) →
// 回退 CLI 登录态(provider=nil)并回传信号,不报错。
func TestRuntime_Run_EffectiveKeyMissing_NoAgentBinding_FallsBackToCLILogin(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, _, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "session-key").Return(nil, errors.New("provider session-key not configured"))

	ack, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "session-key",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	assert.Nil(t, rt.runReqs[0].req.Provider, "无 agent 绑定回退 CLI 登录态(provider=nil)")
	assert.Equal(t, "session-key", ack.GetProviderFallbackKey(), "回退必须回传信号")
}

func TestRuntime_Run_ProviderLookupMissing_ReturnsProviderMissingCode(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "missing-key",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "missing-key").Return(nil, errors.New("provider missing-key not configured"))

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(73)})
	require.Error(t, err)

	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.ErrProviderMissing.Code, rpcErr.Code)
	assert.Contains(t, rpcErr.Message, "missing-key")
}

// TestRuntime_Run_EffectiveConfig_MatchesDesktopFieldForField 钉死 spec 的收敛判据：
// 相同输入下 daemon 与桌面构造出的 EffectiveLLMConfig **逐字段相同**。两端从此共用
// agentruntime.NewEffectiveLLMConfig，桌面喂的是 llm_provider_svc.ResolveTarget 的解析
// 结果、daemon 喂的是自家目录的解析结果，装配规则只有那一份 —— daemon 手写那份曾漏填
// ContextWindow 与 MaxOutput。
func TestRuntime_Run_EffectiveConfig_MatchesDesktopFieldForField(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
			LLMModelKey:    "model-opus",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk",
		Type:        string(llm_provider_entity.TypeAnthropic),
		Name:        "Anthropic 主号",
		BaseURL:     "https://api.example.com",
		APIKey:      "sk-fixture",
		Status:      consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "model-opus").Return(handlers.EffectiveModel{
		ModelKey:      "model-opus",
		ModelID:       "claude-opus-4-5",
		ContextWindow: 500000,
		MaxOutput:     64000,
		TextOnly:      true,
	}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
		LlmModelKey:    "model-opus",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)

	// 桌面同一套输入下会构造的那一份（同一个构造口，喂桌面解析口的等价字段）。
	desktop := agentruntime.NewEffectiveLLMConfig(agentruntime.EffectiveLLMConfigInput{
		ProviderKey:      "pk",
		ProviderType:     string(llm_provider_entity.TypeAnthropic),
		ProviderName:     "Anthropic 主号",
		TargetModelKey:   "model-opus",
		ResolvedModelKey: "model-opus",
		ResolvedModelID:  "claude-opus-4-5",
		ContextWindow:    500000,
		MaxOutput:        64000,
		TextOnly:         true,
		BaseURL:          "https://api.example.com",
		APIKey:           "sk-fixture",
		HasAPIKey:        true,
	})
	assert.Equal(t, desktop, rt.runReqs[0].req.Effective, "daemon 与桌面必须逐字段相同")
}

// 桌面端派来的一轮:桌面端解析出的上下文长度优先于这台机器自己目录里的那个 —— 两台机器的模型
// 资料可以不是同一份。没带数字(别的对端)就用自己的;改按 agent 绑定执行时,桌面端那个数字说的
// 是另一家的模型,同样用自己的。
func TestRuntime_Run_ContextWindowTheDesktopResolvedWins(t *testing.T) {
	for name, tc := range map[string]struct {
		sent, want  int
		sessionGone bool
	}{
		"桌面端带了数字":       {sent: 1_000_000, want: 1_000_000},
		"没带就用自己的":       {want: 200_000},
		"供应商回退后不套用那个数字": {sent: 1_000_000, sessionGone: true, want: 200_000},
	} {
		t.Run(name, func(t *testing.T) {
			rt := &fullRT{}
			rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				ch := make(chan agentruntime.Event)
				close(ch)
				return ch, &agentruntime.RunResult{}, nil
			}
			ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
			key := "pk"
			if tc.sessionGone {
				key = "gone"
				lookup.EXPECT().FindByKey(ctx, "gone").Return(nil, errors.New("not configured"))
			}
			lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
				ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
			}, nil)
			lookup.EXPECT().ResolveModel(ctx, "pk", "").Return(handlers.EffectiveModel{
				ModelKey: "m", ModelID: "glm-5.4", ContextWindow: 200_000, ContextWindowFollowsCatalog: true,
			}, nil)
			gw.EXPECT().URL().Return("").AnyTimes()
			be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode), LLMProviderKey: "pk",
			}}

			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
				EngineProfile: engineProfileProto(t, be), ConversationId: convID(42),
				LlmProviderKey: key, ContextWindow: int32(tc.sent),
			})
			require.NoError(t, err)
			require.Len(t, rt.runReqs, 1)
			assert.Equal(t, tc.want, rt.runReqs[0].req.Effective.ContextWindow)
			assert.True(t, rt.runReqs[0].req.Effective.ContextWindowFollowsCatalog)
		})
	}
}

func TestRuntime_Run_RuntimeReturnsErr_RevokesToken(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return nil, nil, errors.New("boom")
	}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath})
	require.Error(t, err)
}

// TestRuntime_Run_WithProvider_ReusesPermanentTokenAcrossTurns pins the daemon
// analog of the local "long session steer dies" fix: the gateway token is baked
// into the persistent claude subprocess at spawn and reused across turns, so it
// must be minted ONCE per session, be PERMANENT (ttl=0), and NEVER be revoked at
// turn end. The old code minted a fresh time.Hour token every turn and revoked
// it in fanout, leaving the reused subprocess holding a dead token from turn 2.
func TestRuntime_Run_WithProvider_ReusesPermanentTokenAcrossTurns(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "psid"}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             3,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		Status: consts.ACTIVE,
	}, nil).Times(2)
	lookup.EXPECT().ResolveModel(ctx, "pk", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil).Times(2)
	gw.EXPECT().URL().Return("http://gw").AnyTimes()
	// ttl=0 (permanent), minted exactly once; NO RevokeToken EXPECT → gomock
	// fails if anything revokes it (e.g. a leftover turn-end revoke).
	gw.EXPECT().IssueTokenFor(ctx, gomock.Any(), "pk", "", time.Duration(0)).Return("sess-token", nil).Times(1)
	// 后续轮只把既有 token 的路由目标对齐到同一家（没换供应商 → 原地不动）。
	gw.EXPECT().SetTokenTarget("sess-token", "pk", "").Return("pk", true).Times(1)

	runOnce := func() {
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), UserText: "hi"})
		require.NoError(t, err)
		// Let the async fanout settle (session unregisters) before the next turn.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			_, serr := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(42), Text: "x"})
			assert.ErrorIs(c, serr, agentruntime.ErrNoActiveTurn)
		}, time.Second, 10*time.Millisecond)
	}
	runOnce() // turn 1 mints sess-token
	runOnce() // turn 2 must reuse it

	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "sess-token", rt.runReqs[0].req.GatewayToken)
	assert.Equal(t, "sess-token", rt.runReqs[1].req.GatewayToken, "turn 2 must reuse the same permanent token")
}

// TestRuntime_Run_SessionTokenFollowsEffectiveProvider 钉死决策 3 + 12 的 daemon 侧：
// daemon 自家网关的会话常驻 token 同样按 effective provider 签发；桌面端中途换了供应商
// （下一轮 wire 带新的 effectiveProviderKey）时，只改这条既有 token 的路由目标 ——
// token 字符串必须不变（它已烤进 daemon 本机 spawn 的 CLI 子进程 env）。
func TestRuntime_Run_SessionTokenFollowsEffectiveProvider(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "psid"}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             3,
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "agent-bound-key",
		},
	}
	activeProvider := func(key string) *llm_provider_entity.LLMProvider {
		return &llm_provider_entity.LLMProvider{
			ProviderKey: key, Type: string(llm_provider_entity.TypeAnthropic),
			Status: consts.ACTIVE,
		}
	}
	lookup.EXPECT().FindByKey(ctx, "first-key").Return(activeProvider("first-key"), nil)
	lookup.EXPECT().FindByKey(ctx, "switched-key").Return(activeProvider("switched-key"), nil)
	lookup.EXPECT().ResolveModel(ctx, "first-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil)
	lookup.EXPECT().ResolveModel(ctx, "switched-key", "").Return(handlers.EffectiveModel{ModelKey: "", ModelID: "claude-x"}, nil)
	gw.EXPECT().URL().Return("http://gw").AnyTimes()
	// 首轮按 effective key 签一个永久 token；换供应商后**不得**再签第二个。
	gw.EXPECT().IssueTokenFor(ctx, gomock.Any(), "first-key", "", time.Duration(0)).
		Return("sess-token", nil).Times(1)
	gw.EXPECT().SetTokenTarget("sess-token", "switched-key", "").Return("first-key", true).Times(1)

	runOnce := func(providerKey string) {
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
			EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), UserText: "hi", LlmProviderKey: providerKey,
		})
		require.NoError(t, err)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			_, serr := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(42), Text: "x"})
			assert.ErrorIs(c, serr, agentruntime.ErrNoActiveTurn)
		}, time.Second, 10*time.Millisecond)
	}
	runOnce("first-key")
	runOnce("switched-key")

	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "sess-token", rt.runReqs[0].req.GatewayToken)
	assert.Equal(t, "sess-token", rt.runReqs[1].req.GatewayToken, "换供应商不换 token 字符串")
	assert.Equal(t, "switched-key", rt.runReqs[1].req.Provider.ProviderKey)
}

func TestRuntime_Run_StopErrAborted_RehydratesCode(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{StopErr: agentruntime.ErrAborted}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(1)})
	require.NoError(t, err)

	frames := notif.waitFrames(t, 2)
	done, ok := frames[1].params.(*wire.RunResultDoneFrame)
	require.True(t, ok)
	assert.Equal(t, wire.ErrCodeAborted, done.StopErrCode)
	assert.Equal(t, agentruntime.ErrAborted.Error(), done.StopErrMsg)
}

// ── Steer / CancelSteer / Abort / SetPermissionMode ───────────────────────

// runWithRT registers a session by calling Run with a runtime whose Run
// returns a never-closing channel — the goroutine stays alive so the
// session row remains registered for subsequent control RPCs.
func runWithRT(t *testing.T, h *handlers.RuntimeHandlers, ctx context.Context, conversationID string) {
	t.Helper()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	ack, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: conversationID})
	require.NoError(t, err)
	require.Equal(t, conversationID, ack.GetConversationId())
}

// runtimeWithLiveSession installs the fake RT and starts a session with the
// given sid; the runtime's events channel stays open so the row stays alive.
func runtimeWithLiveSession(t *testing.T, rt *fullRT, sid int64) (
	context.Context,
	*recordingOutbound,
	*handlers.RuntimeHandlers,
	chan agentruntime.Event,
) {
	t.Helper()
	live := make(chan agentruntime.Event)
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return live, &agentruntime.RunResult{}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	runWithRT(t, h, ctx, convID(sid))
	return ctx, notif, h, live
}

func TestRuntime_Steer_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 9)
	defer close(live)

	_, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(9), QueuedId: "q-1", Text: "stop"})
	require.NoError(t, err)
	assert.Equal(t, []steerCall{{sid: handlers.RuntimeSessionKey(convID(9)), queuedID: "q-1", text: "stop"}}, rt.steerCalls)
}

// backend 可能在 Steer 返回之前就消费这条插话(SteerConsumed 由另一条 goroutine 盖来源):
// 来源必须在交给 backend 之前记好。
func TestRuntime_Steer_GivenTheBackendConsumesItAtOnce_ThenTheSubmitterIsAlreadyRecorded(t *testing.T) {
	src := newFakeSteerSource()
	var recorded bool
	rt := &fullRT{steerFn: func(id string) { _, recorded = src.Consume(id) }}
	ctx, _, h, live := newRuntimeHandlersOnWithSource(t, rt, src)
	defer close(live)

	_, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(2), QueuedId: "q-1", Text: "more"})
	require.NoError(t, err)
	assert.True(t, recorded, "the submitter must be recorded before the backend gets the steer")
	_, left := src.Consume("q-1")
	assert.False(t, left, "a consumed steer must not be recorded again")
}

// 没交出去的插话不会再被消费:不留下它的来源。
func TestRuntime_Steer_GivenTheBackendRefuses_ThenNoSubmitterIsLeft(t *testing.T) {
	src := newFakeSteerSource()
	rt := &fullRT{steerErr: errors.New("refused")}
	ctx, _, h, live := newRuntimeHandlersOnWithSource(t, rt, src)
	defer close(live)

	_, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(2), QueuedId: "q-1", Text: "more"})
	require.EqualError(t, err, "refused")
	_, left := src.Consume("q-1")
	assert.False(t, left)
}

// steerOnlyRT 实现 Runtime + Steerer,但**没有** SteerCanceler
// (CapCancelSteer=false)。用来验应答里的 cancellable 说的是「这个 runner
// 撤不撤得掉」,而不是「插话成功了没有」。
type steerOnlyRT struct{ bareRT }

func (steerOnlyRT) Steer(context.Context, int64, agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{}, nil
}

// R: 插话的应答要把这条消息在执行端的句柄交回调用方 —— 调用方(浏览器)据此管理自己
// 那份排队清单,并按 SteerConsumed.queuedId 把它清掉。此前应答是 wire.OK,调用方只能
// 拿自己造的号去对,而桌面端托管的那条路上两个号根本不是同一个。
func TestRuntime_Steer_ReturnsQueuedHandle(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 9)
	defer close(live)

	res, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(9), QueuedId: "q-1", Text: "stop"})
	require.NoError(t, err)
	// agentred 这一侧的句柄就是调用方传来的那个:它被原样交给了 runner。
	assert.Equal(t, "q-1", res.GetQueuedId())
	// fullRT 的回执说撤得掉。
	assert.True(t, res.GetCancellable())
}

// R: runner 撤不掉时应答如实说不可撤 —— 界面据此把撤回键换成锁,而不是摆一颗按下去
// 必然失败的键。
func TestRuntime_Steer_RunnerWithoutCanceler_ReportsNotCancellable(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 11)
	defer close(live)

	// 会话登记完再换 runtime:与 TestRuntime_Steer_BackendUnsupported 同一个手法。
	h.SwapRuntimeFor(func(_ engine_profile_entity.BackendType) agentruntime.Runtime { return steerOnlyRT{} })

	res, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(11), QueuedId: "q-2", Text: "stop"})
	require.NoError(t, err)
	assert.Equal(t, "q-2", res.GetQueuedId())
	assert.False(t, res.GetCancellable())
}

func TestRuntime_Steer_NoSession_ErrNoActiveTurn(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	_, err := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(99), Text: "x"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRuntime_Steer_BackendUnsupported_ErrUnsupported(t *testing.T) {
	// bareRT implements only Runtime — Steerer assertion fails.
	rt := &fullRT{} // start session via fullRT so registration succeeds
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	live := make(chan agentruntime.Event)
	defer close(live)
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return live, &agentruntime.RunResult{}, nil
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5)})
	require.NoError(t, err)

	// Swap in a bare runtime *after* the session is registered, so the
	// Steer handler resolves via runtimeFor and finds bareRT (no Steerer).
	h.SwapRuntimeFor(func(_ engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} })

	_, err = h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(5), Text: "x"})
	require.ErrorIs(t, err, agentruntime.ErrUnsupported)
}

func TestRuntime_ControlRPCs_BackendUnsupported_ErrUnsupported(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 5)
	defer close(live)

	h.SwapRuntimeFor(func(_ engine_profile_entity.BackendType) agentruntime.Runtime { return bareRT{} })

	tests := []struct {
		name string
		call func() error
	}{
		{
			name: "cancel steer",
			call: func() error {
				_, err := h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(5), QueuedId: "q-1"})
				return err
			},
		},
		{
			name: "abort",
			call: func() error {
				_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(5)})
				return err
			},
		},
		{
			name: "stop background task",
			call: func() error {
				_, err := h.StopBackgroundTask(ctx, &agentrewire.RuntimeStopBackgroundTaskRequest{ConversationId: convID(5), TaskId: "b0"})
				return err
			},
		},
		{
			name: "set permission mode",
			call: func() error {
				_, err := h.SetPermissionMode(ctx, &agentrewire.RuntimeSetPermissionModeRequest{ConversationId: convID(5), Mode: "plan"})
				return err
			},
		},
		{
			name: "submit answer",
			call: func() error {
				_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(5), RequestId: "r-1"})
				return err
			},
		},
		{
			name: "submit tool permission",
			call: func() error {
				_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(5), RequestId: "p-1"})
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorIs(t, tt.call(), agentruntime.ErrUnsupported)
		})
	}
}

func TestRuntime_CancelSteer_ReturnsRemoved(t *testing.T) {
	rt := &fullRT{
		cancelSteerFn: func(_ int64, _ string) ([]string, error) {
			return []string{"a", "b"}, nil
		},
	}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 1)
	defer close(live)

	out, err := h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(1), QueuedId: "q-1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, out.Removed)
}

func TestRuntime_CancelSteer_NotFound_RehydrateSentinel(t *testing.T) {
	rt := &fullRT{
		cancelSteerFn: func(_ int64, _ string) ([]string, error) {
			return nil, agentruntime.ErrSteerNotFound
		},
	}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 1)
	defer close(live)

	_, err := h.CancelSteer(ctx, &agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(1), QueuedId: "q-x"})
	require.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
}

// fakeSteerSource 是 handlers.SteerSourcePort 的内存实现,供单元测试直接注入来源映射。
type fakeSteerSource struct {
	mu sync.Mutex
	m  map[string]handlers.SteerSourceEntry
}

func newFakeSteerSource() *fakeSteerSource {
	return &fakeSteerSource{m: map[string]handlers.SteerSourceEntry{}}
}

func (f *fakeSteerSource) Record(id string, e handlers.SteerSourceEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[id] = e
}

func (f *fakeSteerSource) Consume(id string) (handlers.SteerSourceEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.m[id]
	if ok {
		delete(f.m, id)
	}
	return e, ok
}

func (f *fakeSteerSource) Forget(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, id)
}

func newRuntimeHandlersOnWithSource(t *testing.T, rt agentruntime.Runtime, src handlers.SteerSourcePort) (
	context.Context,
	*recordingOutbound,
	*handlers.RuntimeHandlers,
	chan agentruntime.Event,
) {
	t.Helper()
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:    notif.notifierFor,
		Sessions:     sess,
		SessionQuery: sess,
		SteerSource:  src,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	live := make(chan agentruntime.Event)
	rt.(*fullRT).runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return live, &agentruntime.RunResult{}, nil
	}
	runWithRT(t, h, context.Background(), convID(2))
	return context.Background(), notif, h, live
}

// TestRuntime_Fanout_StampsSteerConsumedSource (R17):实时消费路径 —— fanout 把
// Steer RPC 记下的提交方盖到 SteerConsumed 的每条 steer 上,并随密封 EventFrame 流出。
func TestRuntime_Fanout_StampsSteerConsumedSource(t *testing.T) {
	rt := &fullRT{}
	src := newFakeSteerSource()
	src.Record("q-live", handlers.SteerSourceEntry{Peer: "sha256:other-device", Name: "iPad"})
	_, notif, _, live := newRuntimeHandlersOnWithSource(t, rt, src)

	live <- agentruntime.SteerConsumed{
		Steers: []agentruntime.ConsumedSteer{{QueuedID: "q-live", Text: "go on"}},
	}
	close(live)

	frames := notif.waitFrames(t, 2) // SteerConsumed + runResultDone
	var ef *wire.EventFrame
	for _, f := range frames {
		if f.method == wire.NotifyEvent {
			ef = f.params.(*wire.EventFrame)
		}
	}
	require.NotNil(t, ef, "fanout must emit the SteerConsumed event frame")
	sc, ok := ef.Event.(agentruntime.SteerConsumed)
	require.True(t, ok)
	require.Len(t, sc.Steers, 1)
	assert.Equal(t, "q-live", sc.Steers[0].QueuedID)
	assert.Equal(t, devicefp.Initiator("sha256:other-device"), sc.Steers[0].SourcePeer)
	assert.Equal(t, "iPad", sc.Steers[0].SourceName)
}

func TestRuntime_Abort_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 3)
	defer close(live)

	_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(3)})
	require.NoError(t, err)
	assert.Equal(t, []int64{handlers.RuntimeSessionKey(convID(3))}, rt.abortCalls)
}

// TestRuntime_Abort_PassesTokenAndReturnsInterruptedTurnKind 钉死决策 1 的 daemon 侧:
// RuntimeHandlers.Abort 把 RuntimeAbortRequest.TurnToken 透传给 runtime 的 Abort,并把
// 被中断轮的类型经 RuntimeAbortResponse.TurnKind 返给对端 —— spec 测试接缝「remote wire
// + daemon handler:中断请求携带 token,daemon 侧透传并返回轮类型」。
func TestRuntime_Abort_PassesTokenAndReturnsInterruptedTurnKind(t *testing.T) {
	rt := &fullRT{abortOutcome: agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindSubagentActivity}}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 3)
	defer close(live)

	res, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(3), TurnToken: 42})
	require.NoError(t, err)
	assert.Equal(t, []int64{handlers.RuntimeSessionKey(convID(3))}, rt.abortCalls)
	assert.Equal(t, []uint64{42}, rt.abortTokens, "daemon 侧必须把 turnToken 原样透传给 runtime")
	assert.Equal(t, string(agentruntime.TurnKindSubagentActivity), res.GetTurnKind())
}

func TestRuntime_Abort_NoSession_ErrNoActiveTurn(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(7)})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRuntime_StopBackgroundTask_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 3)
	defer close(live)

	_, err := h.StopBackgroundTask(ctx, &agentrewire.RuntimeStopBackgroundTaskRequest{ConversationId: convID(3), TaskId: "b0n82mqaj"})
	require.NoError(t, err)
	assert.Equal(t, []stopBgCall{{sid: handlers.RuntimeSessionKey(convID(3)), taskID: "b0n82mqaj"}}, rt.stopBgCalls)
}

func TestRuntime_StopBackgroundTask_NoSession_ErrNoActiveTurn(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	_, err := h.StopBackgroundTask(ctx, &agentrewire.RuntimeStopBackgroundTaskRequest{ConversationId: convID(7), TaskId: "b0"})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRuntime_SetPermissionMode_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 4)
	defer close(live)

	_, err := h.SetPermissionMode(ctx, &agentrewire.RuntimeSetPermissionModeRequest{ConversationId: convID(4), Mode: "plan"})
	require.NoError(t, err)
	assert.Equal(t, []setModeCall{{sid: handlers.RuntimeSessionKey(convID(4)), mode: "plan"}}, rt.setModeCalls)
}

func TestRuntime_SubmitAnswer_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 5)
	defer close(live)

	qs := []*agentrewire.AskQuestion{{Question: "ok?"}}
	as := []*agentrewire.AskAnswer{{QuestionIndex: 0, Labels: []string{"yes"}}}
	_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{
		ConversationId: convID(5), RequestId: "r-1", Questions: qs, Answers: as, Skipped: false,
	})
	require.NoError(t, err)
	require.Len(t, rt.submitAnswerCalls, 1)
	assert.Equal(t, "r-1", rt.submitAnswerCalls[0].requestID)
	assert.Equal(t, []agentruntime.AskAnswer{{QuestionIndex: 0, Labels: []string{"yes"}}}, rt.submitAnswerCalls[0].answers)
}

func TestRuntime_SubmitToolPermission_Success(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 6)
	defer close(live)

	_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{
		ConversationId: convID(6), RequestId: "p-1", Allow: false, DenyReason: "nope",
	})
	require.NoError(t, err)
	require.Len(t, rt.submitToolPermCalls, 1)
	assert.Equal(t, "p-1", rt.submitToolPermCalls[0].requestID)
	assert.Equal(t, "nope", rt.submitToolPermCalls[0].denyReason)
	assert.False(t, rt.submitToolPermCalls[0].allow)
}

// ── 会话生命周期落库 ────────────────────────────────────────────────────────
//
// daemon_sessions 的一行 = 「这条会话是谁的、在跑什么、处于哪一步」。没有它,重连的
// 客户端拿到的会话清单永远是空的,R10 的启动清扫也没有可扫的对象。

// TestRuntime_Run_RecordsSessionRowThenMovesItToIdleAtTurnEnd 覆盖生命周期的主链:
// runtime.run 起手时按 (对端, 会话) 建行并置 running(带上客户端展示要用的 agent id /
// cwd / backend 类型),轮末事件流关闭后置 idle,等待下一轮。
func TestRuntime_Run_RecordsSessionRowThenMovesItToIdleAtTurnEnd(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work",
	})
	require.NoError(t, err)

	notif.waitFrames(t, 2) // Done + runResultDone
	assert.Equal(t, []string{"start:" + convID(5), "finish:" + convID(5)}, sess.waitSteps(t, 2))
	assert.Equal(t, []handlers.SessionRecord{{
		PeerSessionID: convID(5), AgentID: 7, Cwd: "/work",
		BackendType:    string(engine_profile_entity.TypeClaudeCode),
		LifecycleState: wire.SessionLifecycleRunning,
	}}, sess.started(), "起手必须建行并置 running,带上客户端展示要用的元数据")
}

// TestRuntime_Run_PersistsTitleAgentSyncIDAndProviderSessionID 覆盖 R7 + 决策 8 的
// 落库:每轮 runtime.run 起手时把会话标题、Agent 同步标识与 daemon 从 result 收回的
// provider_session_id 一并写进那一行。
func TestRuntime_Run_PersistsTitleAgentSyncIDAndProviderSessionID(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "claude-abc123"}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work",
		Title: "fix the bug", AgentSyncId: "01HXsync000000000000000000",
	})
	require.NoError(t, err)

	notif.waitFrames(t, 2) // Done + runResultDone
	assert.Equal(t, []handlers.SessionRecord{{
		PeerSessionID:     convID(5),
		AgentID:           7,
		Cwd:               "/work",
		BackendType:       string(engine_profile_entity.TypeClaudeCode),
		LifecycleState:    wire.SessionLifecycleRunning,
		Title:             "fix the bug",
		AgentSyncID:       "01HXsync000000000000000000",
		ProviderSessionID: "claude-abc123",
	}}, sess.started(), "起手建行必须带上标题、Agent 同步标识与 daemon 收回的 provider_session_id")
}

// TestRuntime_Run_ForwardsAgentSyncIDToRuntime 覆盖 web 发起的随手对话:浏览器没有
// daemon 本地自增 agentID,没选项目时 cwd 也为空,runtime 只能用账号级同步标识解析
// Agent 工作目录。协议边界收到的 AgentSyncID 必须原样进入 RunRequest。
func TestRuntime_Run_ForwardsAgentSyncIDToRuntime(t *testing.T) {
	rt := &fullRT{}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 0, Cwd: "",
		AgentSyncId: "01KZNE7YKJQ6A79YVDCMW1A63R",
	})
	require.NoError(t, err)
	notif.waitFrames(t, 1) // runResultDone
	require.Len(t, rt.runReqs, 1)
	assert.Equal(t, "01KZNE7YKJQ6A79YVDCMW1A63R", rt.runReqs[0].req.AgentSyncID,
		"web 随手对话必须把协议里的 AgentSyncID 交给 runtime 解析兜底 cwd")
}

// TestRuntime_Run_ContinuationResolvesStoredProviderSessionID 覆盖决策 8:provider_session_id
// 落库之后,续话不再需要调用方提供 —— 调用方空着字段发下一轮时,daemon 用自己落库的那
// 份把它续上。
func TestRuntime_Run_ContinuationResolvesStoredProviderSessionID(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "claude-abc123"}, nil
	}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	// 第一轮:daemon 从 result 收回 providerSessionID 并落库。
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work"})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 1)
	require.Len(t, rt.runReqs, 1)

	// 第二轮:调用方不再提供 providerSessionID(决策 8)。
	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work"})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 2)
	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "claude-abc123", rt.runReqs[1].req.ProviderSessionID,
		"续话不需要调用方提供 providerSessionID,daemon 拿自己落库的那份续上")
}

// TestRuntime_Run_FreshSessionSkipsStoredProviderSessionID 覆盖挂账修复:决策 8 把「空
// RunParams.ProviderSessionID」重载成「用落库那份续话」,但 regenerate 与 provider 会话
// 失效恢复这两条路径的空字段本意是「起全新会话」。freshSession=true 显式声明这一轮不续
// 任何落库的 provider_session_id —— daemon 必须把 ProviderSessionID 保持为空让 runtime
// 新建,而不是拿落库的旧 id 顶掉(否则 regenerate 退化成续旧上下文、gone 恢复永远撞同
// 一个失效 id)。
func TestRuntime_Run_FreshSessionSkipsStoredProviderSessionID(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "claude-abc123"}, nil
	}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	// 第一轮:daemon 从 result 收回 providerSessionID 并落库。
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work"})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 1)
	require.Len(t, rt.runReqs, 1)

	// 第二轮:调用方显式声明 freshSession —— 落库已有旧 id,也必须起全新会话。
	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work", FreshSession: true})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 2)
	require.Len(t, rt.runReqs, 2)
	assert.Equal(t, "", rt.runReqs[1].req.ProviderSessionID,
		"freshSession=true 时 daemon 不得用落库的 provider_session_id 续话,必须保持为空起全新会话")
}

// TestRuntime_Run_ForkSessionPassesTheRequestProviderSessionAsTheSource covers
// 分叉的首轮：daemon 落库的 provider_session_id 属于**分支自己**，而这一轮要的是
// 请求里那个**来源**会话。fork_session=true 时 daemon 不得拿落库那份顶掉它，
// 也不得把这一轮当成全新会话（fresh_session 不动）；分叉点随 ForkAnchor 一起交给 runtime。
func TestRuntime_Run_ForkSessionPassesTheRequestProviderSessionAsTheSource(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "claude-stored"}, nil
	}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	// 第一轮：分支自己的 provider_session_id 落库。
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work"})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 1)

	// 分叉首轮：请求点名来源会话，落库里那条是本分支自己的新会话。
	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work",
		ProviderSessionId: "claude-source", ForkSession: true, ForkAnchor: "anchor-1",
	})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 2)
	require.Len(t, rt.runReqs, 2)
	source := rt.runReqs[1].req
	assert.Equal(t, "claude-source", source.ProviderSessionID, "分叉轮的 provider_session_id 是请求里的来源会话，不是落库的分支自己")
	assert.True(t, source.ForkSession, "fork_session 必须原样交给 runtime")
	assert.Equal(t, "anchor-1", source.ForkAnchor, "分叉点随 ForkAnchor 一起过线")
	assert.False(t, source.FreshSession, "分叉不是全新会话：它从来源会话派生")
}

// TestRuntime_Run_ForkSessionDoesNotFallBackToTheStoredProviderSession covers.
// 分叉轮没有指明来源会话时，daemon 绝不能拿自己落库那份顶上去：那是分支自己的会话，
// 拿它派生等于把新一轮挂回分支上。保持为空，让这一轮明确失败。
func TestRuntime_Run_ForkSessionDoesNotFallBackToTheStoredProviderSession(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{ProviderSessionID: "claude-stored"}, nil
	}
	ctx, notif, _, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work"})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 1)

	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work",
		ForkSession: true,
	})
	require.NoError(t, err)
	notif.waitTurnsDone(t, 2)
	require.Len(t, rt.runReqs, 2)
	assert.Empty(t, rt.runReqs[1].req.ProviderSessionID,
		"分叉轮没给来源会话时必须保持为空，不得用落库的分支会话顶替")
	assert.True(t, rt.runReqs[1].req.ForkSession)
}

// TestRuntime_Run_AutonomousTurnMovesLifecycleBackToRunning 覆盖自主续轮:backend
// 自发跑的一轮同样是「一轮执行中」,会话必须在这段时间报 running 而不是停在 idle ——
// 否则重连的客户端会把一条正在产出事件的会话显示成闲置。
func TestRuntime_Run_AutonomousTurnMovesLifecycleBackToRunning(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	rt.autoFn = func(_ int64) <-chan agentruntime.AutonomousTurn {
		out := make(chan agentruntime.AutonomousTurn, 1)
		evs := make(chan agentruntime.Event)
		close(evs)
		out <- agentruntime.AutonomousTurn{Trigger: "hook", Events: evs, Result: &agentruntime.RunResult{}}
		close(out)
		return out
	}
	ctx, _, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5)})
	require.NoError(t, err)

	// 主轮 start + 主轮 finish + 自主续轮 running + 自主续轮 finish;两条 fanout
	// goroutine 交错,所以断言内容与条数而不是顺序。
	steps := sess.waitSteps(t, 4)
	assert.Contains(t, steps, "running:"+convID(5), "自主续轮开始时会话必须回到 running")
	assert.Equal(t, 2, countStep(steps, "finish:"+convID(5)), "自主续轮结束同样要落回 idle")
}

// ── SubmitAnswer / SubmitToolPermission idempotency (R8) ────────────────────
//
// Neither call may ever surface an error for "already answered" or "session
// gone" — a reconnected client cannot tell whether its previous submission
// arrived, so an error would make it misreport to the user.

func TestRuntime_SubmitAnswer_SameRequestIDTwice_SecondCallStillSucceeds(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 5)
	defer close(live)

	_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(5), RequestId: "r-1"})
	require.NoError(t, err)

	// Real backends take-and-delete the waiter on first submit; simulate
	// the second call landing on an already-taken requestID.
	rt.submitAnswerErr = agentruntime.ErrWaiterNotFound
	_, err = h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(5), RequestId: "r-1"})
	require.NoError(t, err)
	assert.Len(t, rt.submitAnswerCalls, 2)
}

func TestRuntime_SubmitAnswer_WaiterAlreadyGone_IdempotentSuccess(t *testing.T) {
	rt := &fullRT{submitAnswerErr: agentruntime.ErrWaiterNotFound}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 5)
	defer close(live)

	_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(5), RequestId: "vanished"})
	require.NoError(t, err)
}

func TestRuntime_SubmitAnswer_SessionGone_IdempotentSuccess(t *testing.T) {
	// No live session ever registered for this sid — the R10 "daemon
	// restarted, session marked interrupted" case reduces to this same
	// resolveSession failure at the current (non-persistent) daemon.
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(999), RequestId: "r-1"})
	require.NoError(t, err)
}

func TestRuntime_SubmitToolPermission_SameRequestIDTwice_SecondCallStillSucceeds(t *testing.T) {
	rt := &fullRT{}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 6)
	defer close(live)

	_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(6), RequestId: "p-1", Allow: true})
	require.NoError(t, err)

	rt.submitToolPermErr = agentruntime.ErrWaiterNotFound
	_, err = h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(6), RequestId: "p-1", Allow: true})
	require.NoError(t, err)
	assert.Len(t, rt.submitToolPermCalls, 2)
}

func TestRuntime_SubmitToolPermission_WaiterAlreadyGone_IdempotentSuccess(t *testing.T) {
	rt := &fullRT{submitToolPermErr: agentruntime.ErrWaiterNotFound}
	ctx, _, h, live := runtimeWithLiveSession(t, rt, 6)
	defer close(live)

	_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(6), RequestId: "vanished"})
	require.NoError(t, err)
}

func TestRuntime_SubmitToolPermission_SessionGone_IdempotentSuccess(t *testing.T) {
	ctx, _, _, _, h := setupRuntimeTest(t, &fullRT{})
	_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(999), RequestId: "p-1"})
	require.NoError(t, err)
}

// TestRuntime_Submit_BackendNotRegistered_IsNotFoldedIntoSuccess 覆盖 R8 幂等的
// **边界**:会话是活的,但它的 backend 在本 daemon 上根本没注册(接线故障)。今天这条
// 路径与「会话不在 / 已结束」共用 ErrNoActiveTurn,于是被一并折成成功 —— 一台接错线的
// daemon 会把每一次决策提交都报成 OK,而没有任何 waiter 被回答,叠加 R9 的不设过期
// = 会话永久挂死,且客户端与运维两边都看不到任何异常。
//
// 收窄必须**不改过线错误码**:另外 7 个控制 RPC(steer / abort / setPermissionMode
// / goal.* …)在同一条 resolveSession 上返回同一个 sentinel,换码会让桌面端的
// errors.Is(err, ErrNoActiveTurn) 集体失效。所以这里同时钉住「报错」与「码不变」。
func TestRuntime_Submit_BackendNotRegistered_IsNotFoldedIntoSuccess(t *testing.T) {
	unwire := func(h *handlers.RuntimeHandlers) {
		h.SwapRuntimeFor(func(_ engine_profile_entity.BackendType) agentruntime.Runtime { return nil })
	}

	t.Run("submitAnswer", func(t *testing.T) {
		ctx, _, h, live := runtimeWithLiveSession(t, &fullRT{}, 5)
		defer close(live)
		unwire(h)

		_, err := h.SubmitAnswer(ctx, &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(5), RequestId: "r-1"})
		require.Error(t, err, "接线故障不是 R8 的幂等场景,不能报成 OK")
		code, ok := wire.CodeForSentinel(err)
		require.True(t, ok, "过线错误码必须仍然是既有 sentinel")
		assert.Equal(t, wire.ErrCodeNoActiveTurn, code, "其它 7 个控制 RPC 的错误码一字未改")
	})

	t.Run("submitToolPermission", func(t *testing.T) {
		ctx, _, h, live := runtimeWithLiveSession(t, &fullRT{}, 6)
		defer close(live)
		unwire(h)

		_, err := h.SubmitToolPermission(ctx, &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(6), RequestId: "p-1"})
		require.Error(t, err)
		code, ok := wire.CodeForSentinel(err)
		require.True(t, ok)
		assert.Equal(t, wire.ErrCodeNoActiveTurn, code)
	})
}

// TestRuntime_Submit_SessionOwnedByAnotherHandler 覆盖 R8 幂等的另一条**边界**:
// 会话在本 daemon 上还在跑,但提交落到了一个从没拥有过它的 RuntimeHandlers 上。
//
// 生产上这不是「多客户端」才有的事:registry 是全局一份,每条新接入的连接都把 13 个
// runtime.* 重新 Register 一遍(覆盖),而一台桌面端本来就同时握着 2-3 条连接(连接池
// 租约 / 设备监视心跳 / 刷新探测)。折成成功的话,桌面端 callSession 的「重挂后重试」
// 永不触发,客户端把「已送达」报给前端而没有任何 waiter 被回答 —— 叠加 R9 的不设过期
// 就是永久挂死。所以这一条必须如实报错,且错误码不变(callSession 只认 ErrNoActiveTurn)。
func TestRuntime_Submit_SessionOwnedByAnotherHandler_IsNotFoldedIntoSuccess(t *testing.T) {
	// live 会话:owner 起的那一轮不结束,会话行停在 running。
	newPair := func(t *testing.T, sid int64) (*fullRT, *handlers.RuntimeHandlers, *recordingSessions) {
		t.Helper()
		rt := &fullRT{}
		live := make(chan agentruntime.Event)
		rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
			return live, &agentruntime.RunResult{}, nil
		}
		sess := newRecordingSessions()
		owner := newRuntimeHandlersOn(t, rt, sess, newRecordingOutbound())
		t.Cleanup(func() { close(live) }) // 先收掉这一轮，owner 才等得到它退出
		runWithRT(t, owner, context.Background(), convID(sid))
		// 后接入那条连接的 handler:同一批会话行,自己的内存会话表是空的。
		return rt, newRuntimeHandlersOn(t, rt, sess, newRecordingOutbound()), sess
	}

	t.Run("submitAnswer", func(t *testing.T) {
		rt, other, _ := newPair(t, 11)
		_, err := other.SubmitAnswer(context.Background(), &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(11), RequestId: "r-1"})
		require.Error(t, err, "会话还在跑,提交没送达就不能报成 OK")
		code, ok := wire.CodeForSentinel(err)
		require.True(t, ok, "过线错误码必须仍然是既有 sentinel")
		assert.Equal(t, wire.ErrCodeNoActiveTurn, code, "桌面端 callSession 只认它才会重挂重试")
		assert.Empty(t, rt.submitAnswerCalls, "没有任何 waiter 被回答")
	})

	t.Run("submitToolPermission", func(t *testing.T) {
		rt, other, _ := newPair(t, 12)
		_, err := other.SubmitToolPermission(context.Background(), &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(12), RequestId: "p-1"})
		require.Error(t, err)
		code, ok := wire.CodeForSentinel(err)
		require.True(t, ok)
		assert.Equal(t, wire.ErrCodeNoActiveTurn, code)
		assert.Empty(t, rt.submitToolPermCalls)
	})

	// 接管之后就解得出会话了 —— 这正是客户端收到错误后走的那条路,证明报错是可行动的。
	t.Run("adopt then retry succeeds", func(t *testing.T) {
		rt, other, _ := newPair(t, 13)
		other.Adopt(context.Background(), convID(13), engine_profile_entity.TypeClaudeCode)
		_, err := other.SubmitToolPermission(context.Background(), &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(13), RequestId: "p-1"})
		require.NoError(t, err)
		require.Len(t, rt.submitToolPermCalls, 1)
	})

	// 判别依据读不出来时维持 R8 的幂等:证不了会话还在跑,就不拿一个坏掉的库去换
	// 用户面前一个假失败。
	t.Run("lifecycle unreadable stays idempotent", func(t *testing.T) {
		_, other, sess := newPair(t, 14)
		sess.mu.Lock()
		sess.findErr = errors.New("database is locked")
		sess.mu.Unlock()
		_, err := other.SubmitToolPermission(context.Background(), &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(14), RequestId: "p-1"})
		require.NoError(t, err)
	})
}

// TestRuntime_Submit_SessionNoLongerRunning_StaysIdempotent 钉住 R8 本身:轮次确已
// 结束(idle)、或那一轮的子进程随上一个 daemon 进程消亡(interrupted)、或这条会话
// 根本不在本 daemon 上(查无此行),提交一律照旧幂等返回成功 —— 重连的客户端分不清
// 自己上一次提交到没到,报错会让它对着用户误报失败。
func TestRuntime_Submit_SessionNoLongerRunning_StaysIdempotent(t *testing.T) {
	states := map[string]string{
		"idle":        wire.SessionLifecycleIdle,
		"interrupted": wire.SessionLifecycleInterrupted,
	}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			rt := &fullRT{}
			sess := newRecordingSessions()
			other := newRuntimeHandlersOn(t, rt, sess, newRecordingOutbound())
			// 会话行在库里,但已经不是 running。
			sess.setLifecycle("", "21", state)

			_, err := other.SubmitAnswer(context.Background(), &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(21), RequestId: "r-1"})
			require.NoError(t, err)
			_, err = other.SubmitToolPermission(context.Background(), &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(21), RequestId: "p-1"})
			require.NoError(t, err)
		})
	}

	t.Run("no such session", func(t *testing.T) {
		rt := &fullRT{}
		sess := newRecordingSessions()
		other := newRuntimeHandlersOn(t, rt, sess, newRecordingOutbound())

		_, err := other.SubmitAnswer(context.Background(), &agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(22), RequestId: "r-1"})
		require.NoError(t, err)
		_, err = other.SubmitToolPermission(context.Background(), &agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(22), RequestId: "p-1"})
		require.NoError(t, err)
	})
}

// TestRuntime_Submit_DuringTurnTeardown_StaysIdempotent 钉住轮末那一瞬间:fanout 正在
// 收尾 —— 这一轮已经结束,而生命周期行还没落回 idle —— 而一条决策提交恰好落在这里。
//
// 它必须仍按 R8 幂等成功。这一瞬间的「解不出会话」是本 daemon 自己的收尾顺序造成的,
// 不是「提交落到了一个从没拥有过这条会话的 handler」;报错等于给用户一个假失败。窗口
// 也不是一闪而过:Finish 是一次同步的 SQLite 写,与流式落库抢锁时能拖到几十毫秒以上。
//
// 收尾顺序因此是:先把行落回 idle,再摘掉内存会话表 —— 两者之间落进来的提交解得出会话,
// 照旧走到 backend,由「waiter 已经不在了」按 R8 折成成功。反过来(先摘表)那一瞬间的
// 提交会看到「表里没有 + 行还在跑」,正是本轮新加的那条判别器判成真错误的形状。
func TestRuntime_Submit_DuringTurnTeardown_StaysIdempotent(t *testing.T) {
	rt := &fullRT{}
	live := make(chan agentruntime.Event)
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return live, &agentruntime.RunResult{}, nil
	}
	sess := newRecordingSessions()
	h := newRuntimeHandlersOn(t, rt, sess, newRecordingOutbound())
	runWithRT(t, h, context.Background(), convID(31))

	entered, release := sess.holdFinish()
	close(live) // 一轮结束 → fanout 开始收尾
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("fanout 没有走到轮末收尾")
	}
	defer release()

	_, err := h.SubmitToolPermission(context.Background(),
		&agentrewire.RuntimeSubmitToolPermissionRequest{ConversationId: convID(31), RequestId: "p-1"})
	assert.NoError(t, err, "轮末收尾中的提交按 R8 幂等成功,不能变成假失败")
	_, err = h.SubmitAnswer(context.Background(),
		&agentrewire.RuntimeSubmitAnswerRequest{ConversationId: convID(31), RequestId: "r-1"})
	assert.NoError(t, err, "轮末收尾中的提交按 R8 幂等成功,不能变成假失败")
}

// TestRuntime_AllEventsRoundTripThroughNotify proves every sealed Event type
// can be pumped through the notify fanout (i.e. the JSON marshal step in
// the Run handler tolerates all 19 kinds without panic / silent drop).
func TestRuntime_AllEventsRoundTripThroughNotify(t *testing.T) {
	events := []agentruntime.Event{
		agentruntime.TextDelta{Text: "t"},
		agentruntime.ThinkingDelta{Text: "th"},
		agentruntime.PermissionModeChanged{Mode: "plan"},
		agentruntime.ContextWindowUpdated{Tokens: 200000},
		agentruntime.PlanUpdated{},
		agentruntime.UsageUpdate{},
		agentruntime.Retry{Message: "rate limited"},
		agentruntime.SteerConsumed{},
		agentruntime.Done{},
	}
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, len(events))
		for _, e := range events {
			ch <- e
		}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(100)})
	require.NoError(t, err)

	frames := notif.waitFrames(t, len(events)+2) // +1 turnStarted, +1 runResultDone

	// Every event frame must carry ConversationID + a non-empty Event RawMessage
	// whose top-level "kind" is non-empty.
	for i := range events {
		f := frames[i+1] // frames[0] 是这一轮的开始通知
		assert.Equal(t, wire.NotifyEvent, f.method)
		ef, ok := f.params.(*wire.EventFrame)
		require.True(t, ok, "frame %d: expected EventFrame, got %T", i, f.params)
		assert.Equal(t, convID(100), ef.ConversationID)
		assert.NotNil(t, ef.Event, "frame %d must carry an event", i)
	}
}

// ── 会话通知出口:推送目标每次现解析 ────────────────────────────────────────

// TestRuntime_Run_OfflinePeerResumesPushingOnReconnect 覆盖断连场景下的出口行为:
// 推送目标是**发送那一刻**才解析的 —— 对端回来之后,同一轮里后续的通知立刻又推得出去。
// 会拒绝的错误实现:把推送端口在 runtime.run 期间静态捕获(重连后所有通知永远发往那条
// 死连接)。
//
// 离线期间那几帧就此丢失,这是预览帧的定义(决策 4):同一段内容的事实此刻正被写进块表,
// 对端重连后补齐读的是那一份,而不是这几帧。
func TestRuntime_Run_OfflinePeerResumesPushingOnReconnect(t *testing.T) {
	rt := &fullRT{}
	live := make(chan agentruntime.Event)
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return live, &agentruntime.RunResult{}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	notif.setOffline(true) // 客户端此刻断开着

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypePiAgent),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42)})
	require.NoError(t, err)

	live <- agentruntime.TextDelta{Text: "while-offline"}
	// turnStarted 那条也落在离线期间(它排在这一轮任何一条事件之前)。
	notif.waitResolves(t, 2)
	assert.Empty(t, notif.snapshot(), "没有活连接时不推送")

	notif.setOffline(false) // 客户端重连
	live <- agentruntime.TextDelta{Text: "after-reconnect"}
	frames := notif.waitFrames(t, 1)
	require.Len(t, frames, 1)
	assert.Equal(t, wire.NotifyEvent, frames[0].method)

	close(live)
	frames = notif.waitFrames(t, 2)
	assert.Equal(t, wire.NotifyRunResultDone, frames[1].method)
	assert.GreaterOrEqual(t, len(notif.resolvedPeers()), 4,
		"每条通知都要重新解析一次推送目标(解析一次就缓存下来的实现会一直推给旧连接)")
}

type blockingPreparedPiRT struct {
	entered chan struct{}
	once    sync.Once
}

func (r *blockingPreparedPiRT) Run(ctx context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.once.Do(func() { close(r.entered) })
	<-ctx.Done()
	return nil, nil, ctx.Err()
}

func (r *blockingPreparedPiRT) PrepareRun(ctx context.Context, _ agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	r.once.Do(func() { close(r.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

type blockingStartPreparedPiRT struct {
	prepared *blockingStartPreparedPiRun
}

func newBlockingStartPreparedPiRT() *blockingStartPreparedPiRT {
	return &blockingStartPreparedPiRT{prepared: &blockingStartPreparedPiRun{
		entered: make(chan struct{}),
		closed:  make(chan struct{}),
	}}
}

func (r *blockingStartPreparedPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	return r.prepared, nil
}

type blockingStartPreparedPiRun struct {
	entered   chan struct{}
	closed    chan struct{}
	enterOnce sync.Once
	closeOnce sync.Once
}

func (p *blockingStartPreparedPiRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	p.enterOnce.Do(func() { close(p.entered) })
	<-ctx.Done()
	return nil, nil, ctx.Err()
}

func (*blockingStartPreparedPiRun) ProviderSessionID() string { return "pi-session-new" }

func (p *blockingStartPreparedPiRun) Close(context.Context) error {
	p.closeOnce.Do(func() { close(p.closed) })
	return nil
}

type cancelReturningStartPiRT struct {
	prepared *cancelReturningStartPiRun
}

func newCancelReturningStartPiRT() *cancelReturningStartPiRT {
	return &cancelReturningStartPiRT{prepared: &cancelReturningStartPiRun{
		started:  make(chan struct{}),
		closeErr: errors.New("prepared close failed"),
	}}
}

func (r *cancelReturningStartPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	return r.prepared, nil
}

type cancelReturningStartPiRun struct {
	mu        sync.Mutex
	started   chan struct{}
	startOnce sync.Once
	closeErr  error
	closes    int
}

func (p *cancelReturningStartPiRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	p.startOnce.Do(func() { close(p.started) })
	<-ctx.Done()
	events := make(chan agentruntime.Event)
	close(events)
	return events, &agentruntime.RunResult{ProviderSessionID: p.ProviderSessionID()}, nil
}

func (*cancelReturningStartPiRun) ProviderSessionID() string { return "pi-session-cancel-race" }

func (p *cancelReturningStartPiRun) Close(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closes++
	return p.closeErr
}

func (p *cancelReturningStartPiRun) closeCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closes
}

type settlingAcceptedPiRT struct {
	prepared *settlingAcceptedPiRun
}

func newSettlingAcceptedPiRT() *settlingAcceptedPiRT {
	return &settlingAcceptedPiRT{prepared: &settlingAcceptedPiRun{
		events:       make(chan agentruntime.Event),
		result:       &agentruntime.RunResult{ProviderSessionID: "pi-session-accepted"},
		closeEntered: make(chan struct{}),
	}}
}

func (r *settlingAcceptedPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	return r.prepared, nil
}

func (r *settlingAcceptedPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	r.prepared.result.UserAnchor = "pi-user-anchor-after-stop"
	r.prepared.result.StopErr = agentruntime.ErrAborted
	r.prepared.finish()
	return agentruntime.AbortOutcome{}, nil
}

type settlingAcceptedPiRun struct {
	mu           sync.Mutex
	events       chan agentruntime.Event
	result       *agentruntime.RunResult
	closeEntered chan struct{}
	finishOnce   sync.Once
	closeOnce    sync.Once
	closeCalls   int
}

type blockingAbortAcceptedPiRT struct {
	prepared     *settlingAcceptedPiRun
	abortEntered chan struct{}
	allowAbort   chan struct{}
	abortOnce    sync.Once
}

func newBlockingAbortAcceptedPiRT() *blockingAbortAcceptedPiRT {
	return &blockingAbortAcceptedPiRT{
		prepared: &settlingAcceptedPiRun{
			events:       make(chan agentruntime.Event),
			result:       &agentruntime.RunResult{ProviderSessionID: "pi-session-concurrent"},
			closeEntered: make(chan struct{}),
		},
		abortEntered: make(chan struct{}),
		allowAbort:   make(chan struct{}),
	}
}

func (r *blockingAbortAcceptedPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	return r.prepared, nil
}

func (r *blockingAbortAcceptedPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	r.abortOnce.Do(func() { close(r.abortEntered) })
	<-r.allowAbort
	r.prepared.finish()
	return agentruntime.AbortOutcome{}, nil
}

func (p *settlingAcceptedPiRun) Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return p.events, p.result, nil
}

func (*settlingAcceptedPiRun) ProviderSessionID() string { return "pi-session-accepted" }

func (p *settlingAcceptedPiRun) Close(context.Context) error {
	p.mu.Lock()
	p.closeCalls++
	p.mu.Unlock()
	p.closeOnce.Do(func() { close(p.closeEntered) })
	p.finish()
	return nil
}

func (p *settlingAcceptedPiRun) finish() {
	p.finishOnce.Do(func() { close(p.events) })
}

func (p *settlingAcceptedPiRun) closes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closeCalls
}

type scriptedPreparedPiRT struct {
	mu       sync.Mutex
	prepared []*scriptedPreparedPiRun
	requests []agentruntime.RunRequest
	active   *scriptedPreparedPiRun
}

func newScriptedPreparedPiRT(ids ...string) *scriptedPreparedPiRT {
	r := &scriptedPreparedPiRT{}
	for _, id := range ids {
		r.prepared = append(r.prepared, &scriptedPreparedPiRun{
			owner:             r,
			providerSessionID: id,
			events:            make(chan agentruntime.Event),
			result:            &agentruntime.RunResult{ProviderSessionID: id},
			closed:            make(chan struct{}),
		})
	}
	return r
}

func (r *scriptedPreparedPiRT) PrepareRun(_ context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	idx := len(r.requests) - 1
	if idx >= len(r.prepared) {
		return nil, errors.New("unexpected Pi preparation")
	}
	return r.prepared[idx], nil
}

// gatedPreparedPiRT 把 PrepareRun 停在中途直到测试放行,用于制造「准备期间这条会话
// 被别人接管」的时序。
type gatedPreparedPiRT struct {
	*scriptedPreparedPiRT
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGatedPreparedPiRT(id string) *gatedPreparedPiRT {
	return &gatedPreparedPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT(id),
		entered:              make(chan struct{}),
		release:              make(chan struct{}),
	}
}

func (r *gatedPreparedPiRT) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return r.scriptedPreparedPiRT.PrepareRun(ctx, req)
}

func (r *scriptedPreparedPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	r.mu.Lock()
	active := r.active
	r.mu.Unlock()
	if active == nil {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	active.result.StopErr = agentruntime.ErrAborted
	active.finish()
	return agentruntime.AbortOutcome{}, nil
}

type scriptedPreparedPiRun struct {
	mu                sync.Mutex
	owner             *scriptedPreparedPiRT
	providerSessionID string
	events            chan agentruntime.Event
	result            *agentruntime.RunResult
	closed            chan struct{}
	finishOnce        sync.Once
	closeOnce         sync.Once
	startCalls        int
	closeCalls        int
}

func (p *scriptedPreparedPiRun) ProviderSessionID() string { return p.providerSessionID }

func (p *scriptedPreparedPiRun) Start(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	p.mu.Lock()
	p.startCalls++
	p.mu.Unlock()
	p.owner.mu.Lock()
	p.owner.active = p
	p.owner.mu.Unlock()
	return p.events, p.result, nil
}

func (p *scriptedPreparedPiRun) Close(context.Context) error {
	p.mu.Lock()
	p.closeCalls++
	p.mu.Unlock()
	p.closeOnce.Do(func() { close(p.closed) })
	p.finish()
	return nil
}

func (p *scriptedPreparedPiRun) counts() (start, closed int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.startCalls, p.closeCalls
}

func (p *scriptedPreparedPiRun) finish() {
	p.finishOnce.Do(func() { close(p.events) })
}

type trackingGenerationRegistry struct {
	mu       sync.Mutex
	owners   map[int64]string
	releases map[string]int
}

func newTrackingGenerationRegistry() *trackingGenerationRegistry {
	return &trackingGenerationRegistry{
		owners:   map[int64]string{},
		releases: map[string]int{},
	}
}

func (r *trackingGenerationRegistry) ClaimConnection(_ connection.Conn, sessionID int64, generation string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owners[sessionID] != "" {
		return false
	}
	r.owners[sessionID] = generation
	return true
}

func (r *trackingGenerationRegistry) ReleaseConnection(_ connection.Conn, sessionID int64, generation string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owners[sessionID] != generation {
		return false
	}
	delete(r.owners, sessionID)
	r.releases[generation]++
	return true
}

func (r *trackingGenerationRegistry) owner(sessionID int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.owners[sessionID]
}

func (r *trackingGenerationRegistry) releaseCount(generation string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.releases[generation]
}

type blockingTerminalNotifier struct {
	recording *recordingOutbound
	entered   chan struct{}
	allow     chan struct{}
	once      sync.Once
}

type doneObservingContext struct {
	context.Context
	observed chan struct{}
	done     chan struct{}
	once     sync.Once
}

func newDoneObservingContext() *doneObservingContext {
	return &doneObservingContext{
		Context:  context.Background(),
		observed: make(chan struct{}),
		done:     make(chan struct{}),
	}
}

func (c *doneObservingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.observed) })
	return c.done
}

func (n *blockingTerminalNotifier) Notify(notification *agentrewire.RpcNotification) error {
	if protowire.NotificationMethod(notification) == wire.NotifyRunResultDone {
		n.once.Do(func() { close(n.entered) })
		<-n.allow
	}
	return n.recording.Notify(notification)
}

func TestRuntime_PiPendingGenerationIsAbortableBeforePreparationReturns(t *testing.T) {
	rt := &blockingPreparedPiRT{entered: make(chan struct{})}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(41), PermissionMode: "generation-41"}
	_, err := h.Run(runCtx, params)
	require.NoError(t, err)
	errC := make(chan error, 1)
	go func() {
		_, err := h.Run(runCtx, params)
		errC <- err
	}()
	<-rt.entered

	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(41)})
	require.NoError(t, err)
	require.ErrorIs(t, <-errC, context.Canceled)
}

func TestRuntime_ConnectionCloseCancelsPendingPiPreparation(t *testing.T) {
	rt := &blockingPreparedPiRT{entered: make(chan struct{})}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(141), PermissionMode: "generation-141"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	prepareErrC := make(chan error, 1)
	go func() {
		_, prepareErr := h.Run(ctx, params)
		prepareErrC <- prepareErr
	}()
	<-rt.entered

	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
	defer cancelCleanup()
	require.NoError(t, h.Close(cleanupCtx))
	require.ErrorIs(t, <-prepareErrC, context.Canceled)
	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(141)})
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRuntime_ConnectionCloseClosesPreparedPiResourcesBeforeStart(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-session-prepared")
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(142), PermissionMode: "generation-142"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
	defer cancelCleanup()
	require.NoError(t, h.Close(cleanupCtx))
	started, closed := rt.prepared[0].counts()
	assert.Zero(t, started)
	assert.Equal(t, 1, closed, "disconnect must close the exact prepared Pi process")
	assert.Empty(t, notif.snapshot(), "prepared cleanup must not emit terminal frames to the closed connection")
}

func TestRuntime_ConnectionCloseLeavesRunningPiTurnToSettle(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-session-running")
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(143), PermissionMode: "generation-143"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
	defer cancelCleanup()
	require.NoError(t, h.Close(cleanupCtx))
	started, closed := rt.prepared[0].counts()
	assert.Equal(t, 1, started)
	assert.Zero(t, closed, "普通断连不得中止已经开始运行的 Pi 轮次")

	rt.prepared[0].finish()
	frames := notif.waitFrames(t, 1)
	assert.Equal(t, wire.NotifyRunResultDone, frames[0].method)
	_, closed = rt.prepared[0].counts()
	assert.Equal(t, 1, closed, "轮次自然结束后仍须释放 Pi 资源")
}

func TestRuntime_ConnectionCloseWithConcurrentExplicitAbortSettlesWithoutDeadlock(t *testing.T) {
	rt := newBlockingAbortAcceptedPiRT()
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(144), PermissionMode: "generation-144"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	abortErrC := make(chan error, 1)
	go func() {
		_, abortErr := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(144)})
		abortErrC <- abortErr
	}()
	<-rt.abortEntered

	cleanupErrC := make(chan error, 1)
	go func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
		defer cancelCleanup()
		cleanupErrC <- h.Close(cleanupCtx)
	}()
	require.NoError(t, <-cleanupErrC)
	close(rt.allowAbort)

	require.NoError(t, <-abortErrC)
	assert.Equal(t, 1, rt.prepared.closes())
	frames := notif.waitFrames(t, 1)
	assert.Equal(t, wire.NotifyRunResultDone, frames[0].method)
}

func TestRuntime_PiAbortStartRaceFinalizesOwnerAndAllowsRetry(t *testing.T) {
	for iteration := 0; iteration < 25; iteration++ {
		t.Run(fmt.Sprintf("iteration-%d", iteration), func(t *testing.T) {
			rt := newCancelReturningStartPiRT()
			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)
			registry := newTrackingGenerationRegistry()
			outbound := newRecordingOutbound()
			sessions := newRecordingSessions()
			h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
				NotifyFor:          outbound.notifierFor,
				Sessions:           sessions,
				SessionQuery:       sessions,
				Gateway:            mock_handlers.NewMockGatewayPort(ctrl),
				Lookup:             mock_handlers.NewMockLLMProviderLookupPort(ctrl),
				GenerationRegistry: registry,
				RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
					return rt
				},
			})
			ctx := context.Background()
			be := engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			}
			params := &agentrewire.RuntimeRunRequest{
				EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(244), PermissionMode: "generation-racing",
			}

			_, err := h.Run(ctx, params)
			require.NoError(t, err)
			ack, err := h.Run(ctx, params)
			require.NoError(t, err)
			params.ProviderSessionId = ack.GetProviderSessionId()
			startErrC := make(chan error, 1)
			go func() {
				_, startErr := h.Run(ctx, params)
				startErrC <- startErr
			}()
			<-rt.prepared.started

			_, abortErr := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: params.ConversationId})
			require.ErrorContains(t, abortErr, "prepared close failed")
			require.ErrorIs(t, <-startErrC, context.Canceled)
			assert.Equal(t, 1, rt.prepared.closeCalls(), "the exact prepared owner must close once")
			assert.Equal(t, 1, registry.releaseCount("generation-racing"))

			retry := params
			retry.ProviderSessionId = ""
			retry.PermissionMode = "generation-retry"
			_, err = h.Run(ctx, retry)
			require.NoError(t, err, "cancel completion must release registration for an exact retry")
			assert.Equal(t, "generation-retry", registry.owner(handlers.RuntimeSessionKey(retry.ConversationId)))
			_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: retry.ConversationId})
			require.NoError(t, err)
			assert.Empty(t, registry.owner(handlers.RuntimeSessionKey(retry.ConversationId)))
		})
	}
}

func TestRuntime_PiAbortDuringPromptAcknowledgementClosesExactPreparedProcess(t *testing.T) {
	rt := newBlockingStartPreparedPiRT()
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(44), ProviderSessionId: "pi-session-old", PermissionMode: "generation-44",
	}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	startErrC := make(chan error, 1)
	go func() {
		_, err := h.Run(ctx, params)
		startErrC <- err
	}()
	<-rt.prepared.entered

	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(44)})
	require.NoError(t, err)
	require.ErrorIs(t, <-startErrC, context.Canceled)
	<-rt.prepared.closed
}

func TestRuntime_PiPrepareReturnsIdentityBeforeSecondRunStartsPrompt(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-session-new")
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId:    convID(42),
		ProviderSessionId: "pi-session-old",
		ForkAnchor:        "pi-entry-1",
		UserText:          "replacement",
		PermissionMode:    "generation-42",
	}

	registrationAck, err := h.Run(ctx, params)
	require.NoError(t, err)
	assert.Empty(t, registrationAck.ProviderSessionId)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, "pi-session-new", ack.GetProviderSessionId())
	require.Len(t, rt.requests, 1)
	assert.Empty(t, rt.requests[0].PermissionMode, "transport generation ownership must not reach Pi runtime")
	assert.Equal(t, "pi-session-old", rt.requests[0].ProviderSessionID)
	assert.Equal(t, "pi-entry-1", rt.requests[0].ForkAnchor)
	startCalls, _ := rt.prepared[0].counts()
	assert.Zero(t, startCalls, "the preparation response must precede prompt Start")
	assert.Empty(t, notif.snapshot(), "registration and preparation must not emit turn events")

	params.ProviderSessionId = ack.GetProviderSessionId()
	startAck, err := h.Run(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, "pi-session-new", startAck.ProviderSessionId)
	startCalls, _ = rt.prepared[0].counts()
	assert.Equal(t, 1, startCalls)

	rt.prepared[0].finish()
	frames := notif.waitFrames(t, 1)
	assert.Equal(t, wire.NotifyRunResultDone, frames[0].method)
}

func TestRuntime_PiAbortSettlesAcceptedTurnBeforeClosingPreparedProcess(t *testing.T) {
	rt := newSettlingAcceptedPiRT()
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(53), PermissionMode: "generation-53",
	}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(53)})
	require.NoError(t, err)
	frames := notif.waitFrames(t, 1)
	require.Len(t, frames, 1)
	assert.Equal(t, wire.NotifyRunResultDone, frames[0].method)
	done := frames[0].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, "pi-session-accepted", done.ProviderSessionID)
	assert.Equal(t, "pi-user-anchor-after-stop", done.UserAnchor)
	assert.Equal(t, wire.ErrCodeAborted, done.StopErrCode)
	assert.Equal(t, 1, rt.prepared.closes(),
		"exact-owner finalization closes the accepted prepared process after runtime settlement")
}

func TestRuntime_PiAbortBoundsWaitForClaimedTerminalNotification(t *testing.T) {
	rt := newScriptedPreparedPiRT("shared-native-session")
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := &blockingTerminalNotifier{
		recording: newRecordingOutbound(),
		entered:   make(chan struct{}),
		allow:     make(chan struct{}),
	}
	sessions := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:    func(devicefp.Initiator) handlers.NotifierPort { return notif },
		Sessions:     sessions,
		SessionQuery: sessions,
		Gateway:      mock_handlers.NewMockGatewayPort(ctrl),
		Lookup:       mock_handlers.NewMockLLMProviderLookupPort(ctrl),
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	ctx := context.Background()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(154), PermissionMode: "generation-154",
	}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)
	rt.prepared[0].finish()
	<-notif.entered

	abortErrC := make(chan error, 1)
	go func() {
		_, abortErr := h.Abort(context.Background(), &agentrewire.RuntimeAbortRequest{ConversationId: params.ConversationId})
		abortErrC <- abortErr
	}()
	select {
	case abortErr := <-abortErrC:
		require.ErrorIs(t, abortErr, context.DeadlineExceeded,
			"terminal delivery already owns finalization, but Abort must still have an internal bound")
	case <-time.After(3 * time.Second):
		close(notif.allow)
		err := <-abortErrC
		_ = err
		t.Fatal("Abort waited without an internal bound for the claimed terminal notification")
	}
	close(notif.allow)
	_ = notif.recording.waitFrames(t, 1)
	select {
	case <-rt.prepared[0].closed:
	case <-time.After(time.Second):
		t.Fatal("claimed terminal delivery did not complete exact-owner finalization")
	}
}

func TestRuntime_PiAbortWaitsForClaimedTerminalNotification(t *testing.T) {
	rt := newScriptedPreparedPiRT("shared-native-session")
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := &blockingTerminalNotifier{
		recording: newRecordingOutbound(),
		entered:   make(chan struct{}),
		allow:     make(chan struct{}),
	}
	generationRegistry := newTrackingGenerationRegistry()
	sessions := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:          func(devicefp.Initiator) handlers.NotifierPort { return notif },
		Sessions:           sessions,
		SessionQuery:       sessions,
		Gateway:            mock_handlers.NewMockGatewayPort(ctrl),
		Lookup:             mock_handlers.NewMockLLMProviderLookupPort(ctrl),
		GenerationRegistry: generationRegistry,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	ctx := context.Background()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(54), PermissionMode: "generation-54",
	}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)
	rt.prepared[0].finish()
	<-notif.entered

	abortCtx := newDoneObservingContext()
	abortErrC := make(chan error, 1)
	go func() {
		_, abortErr := h.Abort(abortCtx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(54)})
		abortErrC <- abortErr
	}()
	<-abortCtx.observed
	close(notif.allow)
	require.NoError(t, <-abortErrC)
	frames := notif.recording.waitFrames(t, 1)
	require.Len(t, frames, 1)
	assert.Equal(t, wire.NotifyRunResultDone, frames[0].method)
	assert.Equal(t, 1, generationRegistry.releaseCount("generation-54"))

	retry := params
	retry.ProviderSessionId = ""
	retry.PermissionMode = "generation-54-retry"
	_, err = h.Run(ctx, retry)
	require.NoError(t, err, "terminal completion must release registration before Abort returns")
	assert.Equal(t, "generation-54-retry", generationRegistry.owner(handlers.RuntimeSessionKey(retry.ConversationId)))
	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: retry.ConversationId})
	require.NoError(t, err)
}

func TestRuntime_PiAbortSettlementCannotTerminateOrNotifyForNewerGeneration(t *testing.T) {
	rt := newScriptedPreparedPiRT("shared-native-session", "shared-native-session")
	rt.prepared[0].result.Model = "stale-model"
	rt.prepared[1].result.Model = "current-model"
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(55), PermissionMode: "generation-55-1"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	firstAck, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = firstAck.ProviderSessionId
	_, err = h.Run(ctx, params)
	require.NoError(t, err)
	_, err = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: convID(55)})
	require.NoError(t, err)
	firstFrames := notif.waitFrames(t, 1)
	require.Len(t, firstFrames, 1)
	firstDone := firstFrames[0].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, "stale-model", firstDone.Model)
	assert.Equal(t, wire.ErrCodeAborted, firstDone.StopErrCode)

	params.ProviderSessionId = firstAck.ProviderSessionId
	params.PermissionMode = "generation-55-2"
	_, err = h.Run(ctx, params)
	require.NoError(t, err)
	// 同一条请求,只把 generation 换回旧的那个 —— 单独造一条而不是改 params:
	// 请求现在是一条 protobuf 消息(指针),就地改会把 params 一起改掉。
	staleParams := &agentrewire.RuntimeRunRequest{
		EngineProfile:     params.GetEngineProfile(),
		CliPath:           params.GetCliPath(),
		ConversationId:    params.GetConversationId(),
		ProviderSessionId: params.GetProviderSessionId(),
		PermissionMode:    "generation-55-1",
	}
	_, err = h.Run(ctx, staleParams)
	require.ErrorContains(t, err, "stale Pi generation")
	rt.mu.Lock()
	assert.Len(t, rt.requests, 1, "a delayed old preparation request must not prepare the retry")
	rt.mu.Unlock()
	secondAck, err := h.Run(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, "shared-native-session", secondAck.ProviderSessionId)
	params.ProviderSessionId = secondAck.ProviderSessionId
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	rt.prepared[1].finish()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, steerErr := h.Steer(ctx, &agentrewire.RuntimeSteerRequest{ConversationId: convID(55), Text: "after completion"})
		assert.ErrorIs(c, steerErr, agentruntime.ErrNoActiveTurn)
	}, time.Second, 10*time.Millisecond)

	frames := notif.waitFrames(t, 2)
	require.Len(t, frames, 2, "each exact generation may emit one terminal result")
	assert.Equal(t, wire.NotifyRunResultDone, frames[1].method)
	done := frames[1].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, "current-model", done.Model)

	_, firstClosed := rt.prepared[0].counts()
	_, secondClosed := rt.prepared[1].counts()
	assert.Equal(t, 1, firstClosed, "the stale generation must finalize its own resource exactly once")
	assert.Equal(t, 1, secondClosed, "natural completion must finalize the retry resource exactly once")
}

// 断连重连后的 runtime.session.attach(Adopt)会把内存会话表里那一格换成一条新行,
// 而 Daemon 级 generation 属主表里的预约仍然记在**被顶替的** owner 名下。preparePi
// 返回时发现自己已经不是当前行,按 canceled 收尾 —— 这条收尾路径必须照样交还预约,
// 否则这条会话的 generation 永久被占,之后谁都开不出新一轮。
func TestRuntime_ReadoptedPiSessionStillReleasesTheOverwrittenGeneration(t *testing.T) {
	rt := newGatedPreparedPiRT("pi-session-readopted")
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	sessions := newRecordingSessions()
	registry := newTrackingGenerationRegistry()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor:          notif.notifierFor,
		Sessions:           sessions,
		SessionQuery:       sessions,
		Gateway:            mock_handlers.NewMockGatewayPort(ctrl),
		Lookup:             mock_handlers.NewMockLLMProviderLookupPort(ctrl),
		GenerationRegistry: registry,
		RuntimeFor: func(_ engine_profile_entity.BackendType) agentruntime.Runtime {
			return rt
		},
	})
	ctx := context.Background()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(57), PermissionMode: "generation-57"}

	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	require.Equal(t, "generation-57", registry.owner(handlers.RuntimeSessionKey(convID(57))))

	prepareErrC := make(chan error, 1)
	go func() {
		_, prepareErr := h.Run(ctx, params)
		prepareErrC <- prepareErr
	}()
	<-rt.entered
	h.Adopt(ctx, convID(57), engine_profile_entity.TypePiAgent)
	close(rt.release)

	require.ErrorIs(t, <-prepareErrC, context.Canceled)
	assert.Equal(t, 1, registry.releaseCount("generation-57"))
	assert.Empty(t, registry.owner(handlers.RuntimeSessionKey(convID(57))), "被顶替的 owner 也必须交还 generation 预约")
	_, closed := rt.prepared[0].counts()
	assert.Equal(t, 1, closed, "被顶替的这一轮仍要关掉自己那个 Pi 进程")

	retry := params
	retry.PermissionMode = "generation-57-retry"
	_, err = h.Run(ctx, retry)
	require.NoError(t, err, "预约交还后这条会话必须还能开新一轮")
	assert.Equal(t, "generation-57-retry", registry.owner(handlers.RuntimeSessionKey(convID(57))))
}

func TestRuntime_FanoutLogsEventClassificationWithoutSerializedPayload(t *testing.T) {
	const secret = "secret-tool-input-and-private-prompt"
	logs := captureRuntimeLogs(t)

	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.ErrorEvent{Err: errors.New(secret)}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(66)})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 2)
	// 「event delivered」那一行在 emit 返回**之后**才写:等帧不等于等日志,满载时断言会
	// 跑在它前面。等这一轮 fanout 的最后一行(本会话的 session ended)—— 同一个协程里
	// 它排在所有逐事件日志之后,等到它,这一轮要写的日志就都写完了。
	require.Eventually(t, func() bool {
		return logs.logs.FilterMessage("handlers.RuntimeHandlers.fanout: session ended").
			FilterField(zap.String("conversationId", convID(66))).Len() > 0
	}, 5*time.Second, time.Millisecond)

	assert.Contains(t, logs.String(), "eventKind:ErrorEvent")
	assert.NotContains(t, logs.String(), secret)
	assert.NotContains(t, logs.String(), "payload=")
}

func (*blockingPreparedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*blockingStartPreparedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*blockingStartPreparedPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("blocking-start Pi runtime must use PrepareRun")
}

func (*cancelReturningStartPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*cancelReturningStartPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("cancel-returning Pi runtime must use PrepareRun")
}

func (*settlingAcceptedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*settlingAcceptedPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("settling accepted Pi runtime must use PrepareRun")
}

func (*blockingAbortAcceptedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*blockingAbortAcceptedPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("blocking-abort Pi runtime must use PrepareRun")
}

func (*scriptedPreparedPiRT) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapAbort:       true,
		capability.CapForkSession: true,
	}}
}

func (*scriptedPreparedPiRT) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, errors.New("scripted Pi runtime must use PrepareRun")
}

func (*blockingTerminalNotifier) Request(context.Context, string, any, any) error { return nil }

// ── fixed-model（决策 11）────────────────────────────────────────────────────

// TestRuntime_Run_FixedModel_ResolvesSpecificModel 钉死决策 11 的 Run 侧 fixed-model：
// wire 同时携带 LLMProviderKey + LLMModelKey，daemon 必须精确解析该模型并装进
// req.Effective（ModelID = 指定模型的 model id），而不是回落 Provider 默认模型。
func TestRuntime_Run_FixedModel_ResolvesSpecificModel(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		DefaultModelKey: "model-default", Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "model-fixed").Return(
		handlers.EffectiveModel{ModelKey: "model-fixed", ModelID: "claude-opus-4-5"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
		LlmModelKey:    "model-fixed",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	require.NotNil(t, req.Effective, "fixed-model 必须产出执行侧配置")
	assert.Equal(t, agentruntime.EffectiveModeFixedModel, req.Effective.Mode)
	assert.Equal(t, "model-fixed", req.Effective.ModelKey)
	assert.Equal(t, "claude-opus-4-5", req.Effective.ModelID)
	assert.Equal(t, "pk", req.Effective.ProviderKey)
}

// TestRuntime_Run_FixedModel_BackendPinned 钉死 backend 固定模型在远端生效：inherit-agent
// 会话（未钉 provider）时，桌面端把 backend 固定模型作为执行侧 ModelKey 透传过来
// （remoteKeysOnlyEffective → be.LLMModelKey），daemon 按 wire 的 model key 精确解析。
func TestRuntime_Run_FixedModel_BackendPinned(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
			LLMModelKey:    "model-fixed",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "model-fixed").Return(
		handlers.EffectiveModel{ModelKey: "model-fixed", ModelID: "claude-opus-4-5"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	// 未钉会话：桌面端透传 backend 固定模型作为 wire model key。
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
		LlmModelKey:    "model-fixed",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	require.NotNil(t, req.Effective)
	assert.Equal(t, "model-fixed", req.Effective.ModelKey)
	assert.Equal(t, "claude-opus-4-5", req.Effective.ModelID)
}

// TestRuntime_Run_FixedModel_ModelMissing_Blocks 钉死「fixed-model 缺失/停用 → 下一轮
// 严格阻止，绝不静默降级为 Provider 默认模型」（决策 7/11）。
func TestRuntime_Run_FixedModel_ModelMissing_Blocks(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "model-gone").Return(
		handlers.EffectiveModel{}, errors.New("model model-gone not configured on provider pk"))

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
		LlmModelKey:    "model-gone",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model-gone", "必须点出缺失的模型，而不是静默换默认")
	require.Len(t, rt.runReqs, 0, "被阻止的轮次不得触碰 runtime")
}

// TestRuntime_Run_FixedModel_ProviderMissing_Blocks 钉死 fixed-model 的 Provider
// 缺失 → 严格阻止（不回退 agent 绑定、不降级）。与 provider-default 的 #39 回退形成
// 对比：固定目标承载能力/成本/合规预期，静默换 Provider 同样危险。
func TestRuntime_Run_FixedModel_ProviderMissing_Blocks(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "agent-bound-key",
		},
	}
	// 会话钉的 provider 在 daemon 缺失，且带 fixed model → 阻止，不回退。
	lookup.EXPECT().FindByKey(ctx, "session-key").Return(nil, errors.New("provider session-key not configured"))

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "session-key",
		LlmModelKey:    "model-fixed",
	})
	require.Error(t, err)
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.ErrProviderMissing.Code, rpcErr.Code)
	require.Len(t, rt.runReqs, 0)
}

// TestRuntime_Goal_FixedModel_Resolves 钉死 Goal 侧 fixed-model：GoalParams 携带
// ProviderKey + ModelKey，daemon 精确解析并装进 req.Effective。
func TestRuntime_Goal_FixedModel_Resolves(t *testing.T) {
	rt := &fullRT{}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:             3,
			Type:           string(engine_profile_entity.TypeCodex),
			Name:           "codex",
			LLMProviderKey: "provider-key",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "provider-key").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "provider-key",
		Type:        string(llm_provider_entity.TypeOpenAIResponse),
		Status:      consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "provider-key", "model-fixed").Return(
		handlers.EffectiveModel{ModelKey: "model-fixed", ModelID: "gpt-5-codex"}, nil)
	gw.EXPECT().URL().Return("http://127.0.0.1:12345")
	gw.EXPECT().IssueTokenFor(ctx, gomock.Any(), "provider-key", "model-fixed", time.Duration(0)).Return("session-token", nil)

	_, err := h.GetGoal(ctx, &agentrewire.RuntimeGoalRequest{
		ConversationId:    convID(42),
		AgentId:           7,
		ProviderSessionId: "thread-goal",
		EngineProfile:     engineProfileProto(t, be), CliPath: be.CLIPath,
		LlmProviderKey: "provider-key",
		LlmModelKey:    "model-fixed",
	})
	require.NoError(t, err)
	require.Len(t, rt.getGoalCalls, 1)
	req := rt.getGoalCalls[0].req
	require.NotNil(t, req.Effective)
	assert.Equal(t, agentruntime.EffectiveModeFixedModel, req.Effective.Mode)
	assert.Equal(t, "model-fixed", req.Effective.ModelKey)
	assert.Equal(t, "gpt-5-codex", req.Effective.ModelID)
}

// TestRuntime_Run_PinnedProviderDefault_NotDraggedByBackendFixedModel 钉死 spec 决策 1
// 的远端半边：会话钉了 Provider 且选 provider-default（wire model key 为空）时，即使
// backend 主绑定同家并固定了模型（be.LLMModelKey 非空），daemon 也必须解析 Provider
// 当前默认模型（provider-default），绝不能被 backend 固定模型带偏成 fixed-model。
// 会话是否钉住只有桌面端知道，wire 的 model key 已是解析结果，daemon 不得再自行派生。
func TestRuntime_Run_PinnedProviderDefault_NotDraggedByBackendFixedModel(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
			LLMModelKey:    "model-fixed",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		DefaultModelKey: "model-default", Status: consts.ACTIVE,
	}, nil)
	// 必须按 provider-default（空 model key）解析，而不是 be.LLMModelKey="model-fixed"。
	lookup.EXPECT().ResolveModel(ctx, "pk", "").Return(
		handlers.EffectiveModel{ModelKey: "model-default", ModelID: "claude-sonnet-4-6"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	require.NotNil(t, req.Effective)
	assert.Equal(t, agentruntime.EffectiveModeProviderDefault, req.Effective.Mode)
	assert.Equal(t, "model-default", req.Effective.ModelKey)
	assert.Equal(t, "claude-sonnet-4-6", req.Effective.ModelID)
}

// setupRuntimeTestWithAccountBackend 同 setupRuntimeTest，再接上账号快照的后端条目。
func setupRuntimeTestWithAccountBackend(t *testing.T, rt agentruntime.Runtime, account enginesnapshot.Profile) (
	context.Context, *mock_handlers.MockGatewayPort, *mock_handlers.MockLLMProviderLookupPort, *handlers.RuntimeHandlers,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	gw.EXPECT().MeterUsage(gomock.Any(), gomock.Any()).Return(true).AnyTimes()
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(string) (enginesnapshot.Profile, bool) { return account, true },
	})
	return context.Background(), gw, lookup, h
}

// Given 账号侧的派发（控制台 / agrctl）只带 {type, sync_id}、不带模型目标，快照里这个后端绑了
// 供应商 pk 与固定模型 model-fixed When Run Then 这一轮按后端的固定模型跑（与桌面端
// 「跟随后端配置」同义），而不是落到 CLI 登录态或供应商默认模型上。
func TestRuntime_Run_GivenAccountDispatchWithoutModelTarget_WhenSnapshotBindsAFixedModel_ThenRunsOnIt(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, gw, lookup, h := setupRuntimeTestWithAccountBackend(t, rt, enginesnapshot.Profile{ProviderKey: "pk", ModelKey: "model-fixed"})
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		DefaultModelKey: "model-default", Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "model-fixed").Return(
		handlers.EffectiveModel{ModelKey: "model-fixed", ModelID: "claude-sonnet-5-5"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileStub(string(engine_profile_entity.TypeClaudeCode), "be-cc"), ConversationId: convID(43)})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	require.NotNil(t, req.Effective, "the backend's provider binding must govern the turn")
	assert.Equal(t, agentruntime.EffectiveModeFixedModel, req.Effective.Mode)
	assert.Equal(t, "claude-sonnet-5-5", req.Effective.ModelID)
	assert.Equal(t, "pk", req.Backend.LLMProviderKey)
}

// Given 账号侧的派发（控制台 / agrctl）只带 {type, sync_id}，快照里这个后端配了思考力度 high 与
// 透传环境变量 When Run Then 没有会话级覆盖时这一轮按后端自己的力度与环境跑；会话级力度（run
// 参数）仍胜过它；桌面端交来的整份后端带了自己的值就不动。
func TestRuntime_Run_GivenAccountDispatch_WhenSnapshotCarriesEffortAndEnv_ThenTheBackendGovernsUnlessOverridden(t *testing.T) {
	account := enginesnapshot.Profile{ReasoningEffort: "high", EnvJSON: `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`}
	cases := []struct {
		name                string
		stub                bool
		payload             engine_profile_entity.Backend
		runEffort           string
		wantEffort, wantEnv string
	}{
		{"empty shell follows the backend", true, engine_profile_entity.Backend{}, "", "high", account.EnvJSON},
		{"session effort overrides", true, engine_profile_entity.Backend{}, "low", "low", account.EnvJSON},
		{"desktop payload keeps its own", false, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ReasoningEffort: "medium",
				EnvJSON:         `{"B":"2"}`,
			},
		}, "", "medium", `{"B":"2"}`},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &fullRT{}
			rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				ch := make(chan agentruntime.Event)
				close(ch)
				return ch, &agentruntime.RunResult{}, nil
			}
			ctx, gw, _, h := setupRuntimeTestWithAccountBackend(t, rt, account)
			gw.EXPECT().URL().Return("").AnyTimes()
			typ := string(engine_profile_entity.TypeClaudeCode)
			var profile *agentrewire.EngineProfile
			if tc.stub {
				profile = engineProfileStub(typ, "be-cc")
			} else {
				be := tc.payload
				be.Type = typ
				profile = engineProfileProto(t, be)
				profile.SyncId = "be-cc"
			}

			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: profile, ConversationId: convID(int64(60 + i)), ReasoningEffort: tc.runEffort})
			require.NoError(t, err)
			require.Len(t, rt.runReqs, 1)
			require.NotNil(t, rt.runReqs[0].req.Backend)
			assert.Equal(t, tc.wantEffort, rt.runReqs[0].req.Backend.ReasoningEffort)
			assert.Equal(t, tc.wantEnv, rt.runReqs[0].req.Backend.EnvJSON)
		})
	}
}

// Given 同一个绑了固定模型的后端，但会话钉了同家供应商的默认模型（wire 带 provider、不带
// model）When Run Then 仍按供应商默认模型跑 —— 快照里的后端固定模型只在「跟随后端配置」时生效。
func TestRuntime_Run_GivenSnapshotFixedModel_WhenSessionPinsProviderDefault_ThenItIsNotDraggedToTheFixedModel(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, gw, lookup, h := setupRuntimeTestWithAccountBackend(t, rt, enginesnapshot.Profile{ProviderKey: "pk", ModelKey: "model-fixed"})
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		DefaultModelKey: "model-default", Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "").Return(
		handlers.EffectiveModel{ModelKey: "model-default", ModelID: "claude-opus-5-5"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	be.SyncID = "be-cc"

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(44), LlmProviderKey: "pk"})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	require.NotNil(t, rt.runReqs[0].req.Effective)
	assert.Equal(t, agentruntime.EffectiveModeProviderDefault, rt.runReqs[0].req.Effective.Mode)
	assert.Equal(t, "claude-opus-5-5", rt.runReqs[0].req.Effective.ModelID)
}

// TestRuntime_Run_ProviderDefault_ResolvesDefaultModel 钉死 provider-default 在 daemon
// 侧解析当前默认模型并装进 req.Effective（决策 8/11）：wire 不带 model key → 用
// Provider 的 DefaultModelKey 解析出默认模型 id。
func TestRuntime_Run_ProviderDefault_ResolvesDefaultModel(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, gw, lookup, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk",
		},
	}
	lookup.EXPECT().FindByKey(ctx, "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeAnthropic),
		DefaultModelKey: "model-default", Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(ctx, "pk", "").Return(
		handlers.EffectiveModel{ModelKey: "model-default", ModelID: "claude-sonnet-4-6"}, nil)
	gw.EXPECT().URL().Return("").AnyTimes()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		LlmProviderKey: "pk",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	req := rt.runReqs[0].req
	require.NotNil(t, req.Effective)
	assert.Equal(t, agentruntime.EffectiveModeProviderDefault, req.Effective.Mode)
	assert.Equal(t, "model-default", req.Effective.ModelKey)
	assert.Equal(t, "claude-sonnet-4-6", req.Effective.ModelID)
}

// TestRuntime_Run_PersistsProjectSyncID 覆盖「项目在会话发起那一刻就落库」。
//
// 此前 agentred 只存 cwd,服务端按 (指纹, cwd) 反推项目。日活跃统计走的是一条不上行
// 任何路径的纯计数通道,反推那条路在那里用不了 —— 项目必须随起手的这一轮记下来,而
// 且和 Title / AgentSyncID 同批幂等覆盖(会话可以换项目)。
func TestRuntime_Run_PersistsProjectSyncID(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 1)
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(5), AgentId: 7, Cwd: "/work",
		ProjectSyncId: "01HXproj00000000000000000",
	})
	require.NoError(t, err)

	notif.waitFrames(t, 2)
	started := sess.started()
	require.Len(t, started, 1)
	assert.Equal(t, "01HXproj00000000000000000", started[0].ProjectSyncID,
		"起手建行必须带上发起方报的项目同步标识")
}

// 终态帧带上本轮的计时(耗时 / 首 token / tok/s)。
//
// 为什么这三个数必须由 daemon 量:按帧重建转录的消费方 —— 浏览器控制台、peer
// 视图 —— 手里只有事件流。桌面端本机会话上那三个数是 chat_svc 在 runtime 之上
// 算完落进自己库的,一格都过不了 wire,于是那边的 meta 只剩「模型 —、耗时 0.0s」。
// 口径与「哪条事件动哪一下表」两边共用 internal/pkg/turnstats。
func TestRuntime_Run_DoneFrameCarriesTurnStats(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		go func() {
			defer close(ch)
			ch <- agentruntime.TextDelta{Text: "hi"}
			// 让墙上时间真的走过几毫秒:三个数都以 ms 为单位,同一纳秒内跑完的
			// 一轮量出 0 是对的,但那样这条用例就证不出接线。
			time.Sleep(8 * time.Millisecond)
			ch <- agentruntime.UsageUpdate{Usage: &provider.Usage{CompletionTokens: 60}}
			ch <- agentruntime.Done{}
		}()
		return ch, &agentruntime.RunResult{Model: "claude-sonnet-4-6"}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypePiAgent),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), AgentId: 7, Cwd: "/tmp", UserText: "hello",
	})
	require.NoError(t, err)

	frames := notif.waitFrames(t, 5)
	done, ok := frames[4].params.(*wire.RunResultDoneFrame)
	require.True(t, ok, "expected wire.RunResultDoneFrame, got %T", frames[4].params)
	assert.GreaterOrEqual(t, done.DurationMs, 8, "耗时是墙上时间")
	assert.Greater(t, done.TokensPerSec, 0.0, "分子是本轮累加的 completion token")
	// 首 token 由第一条 TextDelta 记下,必然早于收口。
	assert.LessOrEqual(t, done.FirstTokenMs, done.DurationMs)
}

// convID 把一个短会话号折成一条**格式合法**的 conversation_id,只在测试里用:
// 线上身份是 uuid,而这些用例真正要断言的是"同一个值原样往返"与"两条不同的对话
// 互不并轨",一个可读、可复现的映射比随机 uuid 更好读。
func convID(n int64) string {
	return fmt.Sprintf("00000000-0000-7000-8000-%012d", n)
}

// Given 线上给来的 conversation_id 不是一条对话身份（空串 / 旧的整数会话号），
// When 对端起一轮，Then runtime.run 与它的八个兄弟处理器一样在边界上拒掉。
//
// 只有 Run 漏了这道校验。放行的后果不是「这一轮失败」而是**串账**：身份键收缩到
// conversation_id 之后，daemon_sessions 的主键就是它，空串于是成了一个人人都能写的
// 合法主键——每个这么发的对端都落在同一行上，转录也共用同一串帧编号，
// 谁也读不回自己的转录。
func TestRuntime_Run_GivenAConversationIDThatIsNotOne_ThenItIsRejectedAtTheBoundary(t *testing.T) {
	for _, conversationID := range []string{"", "42", "not-a-uuid"} {
		t.Run(conversationID, func(t *testing.T) {
			rt := &fullRT{}
			ctx, _, _, _, h := setupRuntimeTest(t, rt)
			be := engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypeClaudeCode),
				},
			}

			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: conversationID})
			require.Error(t, err)
			var rpcErr *rpcerror.Error
			require.ErrorAs(t, err, &rpcErr)
			assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
		})
	}
}

// TestRuntime_Run_ReasoningEffortRunParamWinsOverBackendPayload 钉死规格决策 5 的
// 取值优先级:本轮有效思考力度作为**独立 run 参数**过线(浏览器发的是空壳引擎配置,
// 塞进负载里那条路上恒为空),非空即胜过 backend 负载上那一格。
//
// 落点是本轮 backend 副本:decision 3 把「有效力度」合成在唯一那个边界上,下游
// launchIdentity / 各 runtime 的 session 构造一字不改就同时拿到它。
func TestRuntime_Run_ReasoningEffortRunParamWinsOverBackendPayload(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, _, _, _, h := setupRuntimeTest(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:            string(engine_profile_entity.TypeClaudeCode),
			ReasoningEffort: "low",
		},
	}

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId:  convID(42),
		ReasoningEffort: "max",
	})
	require.NoError(t, err)
	require.Len(t, rt.runReqs, 1)
	require.NotNil(t, rt.runReqs[0].req.Backend)
	assert.Equal(t, "max", rt.runReqs[0].req.Backend.ReasoningEffort,
		"run 参数非空必须胜过 backend 负载上那一格")
}

// TestRuntime_Run_ReasoningEffortFallsBackToBackendPayload 钉死同一条决策的另一半
// (硬不变量 6):run 参数**缺省不等于「用户选了默认」**。缺省(空串 / 全空白)时回落
// backend 负载上那一格,不能把这一轮拍成空档。
func TestRuntime_Run_ReasoningEffortFallsBackToBackendPayload(t *testing.T) {
	for _, runParam := range []string{"", "   "} {
		t.Run("runParam="+runParam, func(t *testing.T) {
			rt := &fullRT{}
			rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				ch := make(chan agentruntime.Event)
				close(ch)
				return ch, &agentruntime.RunResult{}, nil
			}
			ctx, _, _, _, h := setupRuntimeTest(t, rt)
			be := engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type:            string(engine_profile_entity.TypeClaudeCode),
					ReasoningEffort: "medium",
				},
			}

			_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
				EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
				ConversationId:  convID(42),
				ReasoningEffort: runParam,
			})
			require.NoError(t, err)
			require.Len(t, rt.runReqs, 1)
			require.NotNil(t, rt.runReqs[0].req.Backend)
			assert.Equal(t, "medium", rt.runReqs[0].req.Backend.ReasoningEffort,
				"run 参数缺省时回落后端配置,不能把这一轮拍成空档")
		})
	}
}

// TestRuntime_Run_AnnouncesTheTurnStart: 客户端要的这一轮开始时,daemon 发一条
// runtime.turnStarted,而且它排在这一轮任何一条事件之前。
//
// 自主续轮那一路一直有开始通知,客户端发起的这一路此前没有。缺的这一半是看得见的:
// 不是自己发起这一轮的订阅者(账号镜像、第二台桌面端、手机)只看得到轮次**结束**,
// 于是整轮里都把这条对话显示成闲着,等它跑完了才承认它刚才忙过。
//
// 次序与自主续轮那一路同规:先把会话行标成 running(startSession),再发这一帧 ——
// 收到它的一方立刻去查清单必须已经看到 running。
func TestRuntime_Run_AnnouncesTheTurnStart(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 2)
		ch <- agentruntime.TextDelta{Text: "reply"}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	ctx, notif, _, _, h := setupRuntimeTest(t, rt)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), AgentId: 7, Cwd: "/tmp", UserText: "hi",
	})
	require.NoError(t, err)

	// 开始 + 后端事件 + 终态 = 3 帧。
	frames := notif.waitFrames(t, 3)

	require.Equal(t, wire.NotifyTurnStarted, frames[0].method, "开始通知必须是这一轮的第一帧")
	started, ok := frames[0].params.(*wire.TurnStartedFrame)
	require.True(t, ok, "expected TurnStartedFrame, got %T", frames[0].params)
	assert.Equal(t, convID(42), started.ConversationID)
	assert.Zero(t, started.Seq,
		"开始通知不带编号:它协议上没有 preview 那一格,对端按「这一帧没有序号」直接消费")
}

// ── 跑挂的那一轮落 failed,而不是和跑成功的那一轮长一个样 ────────────────────

// Given 一轮执行以故障收场;When 它扇出终态帧;Then 会话行落的是 failed 而不是 idle。
//
// 此前无论 StopErr 有没有值,轮末一律 Finish 落 idle:agentred 从**不记录**「上一轮
// 跑挂了」这件事。于是控制台的会话列表里,一条报错收场的对话和一条正常跑完的对话
// 长得一模一样 —— 转录里画得出错误卡(那是从终态帧上现翻的),列表里一点都看不出来。
//
// 桌面端一侧一直是记的(chat_svc 的 AgentStatus = "error"),两端因此各说各的。
func TestRuntime_Run_TurnFailure_LandsFailedLifecycle(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{StopErr: errors.New("exit status 1")}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(1)})
	require.NoError(t, err)
	notif.waitFrames(t, 2)

	row, err := sess.Find(ctx, "", convID(1))
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, wire.SessionLifecycleFailed, row.LifecycleState,
		"跑挂的那一轮必须在会话行上留下痕迹")
}

// Given 用户自己按了停止;When 那一轮收场;Then 会话行照旧落 idle。
//
// 中断在线上同样带 StopErrMsg(ErrAborted 的文案),只有 StopErrCode 分得开两者。
// 不认这一格的话,每点一次「停止」都会把那条对话标成失败。
func TestRuntime_Run_UserAbort_StaysIdle(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{StopErr: agentruntime.ErrAborted}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(2)})
	require.NoError(t, err)
	notif.waitFrames(t, 2)

	row, err := sess.Find(ctx, "", convID(2))
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, wire.SessionLifecycleIdle, row.LifecycleState,
		"用户按的停止不是故障")
}

// Given 一条上一轮跑挂(failed)的会话;When 用户再发一轮;Then 它照旧起得来。
//
// 这是 failed 与 interrupted 的分界线本身:interrupted 是自锁的(attach 一律拒),
// failed 只是一个关于上一轮的事实,不挡任何事。
func TestRuntime_Run_AfterFailure_SessionRunsAgain(t *testing.T) {
	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{StopErr: errors.New("boom")}, nil
	}
	ctx, notif, sess, h := setupRuntimeTestWithSessions(t, rt)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(3)})
	require.NoError(t, err)
	notif.waitFrames(t, 2)

	// 第二轮正常收场,行回到 idle —— failed 不是终点。
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	_, err = h.Run(ctx, &agentrewire.RuntimeRunRequest{EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(3)})
	require.NoError(t, err)
	notif.waitFrames(t, 4)

	row, err := sess.Find(ctx, "", convID(3))
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, wire.SessionLifecycleIdle, row.LifecycleState)
}

// TestRuntime_Run_GivenTranscriptStarted_ThenAckCarriesUserMessageHighestFrameSeq
// —— agentred 接受一轮时必须把「这一轮用户消息的最高持久帧号」放进应答:发起方据它
// 把游标推进到「我已经持有的内容」,补齐于是不再重放它自己写下的那条用户消息
// (spec 2026-09-07 决策 1)。
//
// 这条同时钉住一个时序:今天用户行的落库与取号发生在 `go h.fanout(...)` 里,而 ack
// 在那之前就返回了 —— 应答要带上这个号,取号就必须提前到 Run 的同步段。
func TestRuntime_Run_GivenTranscriptStarted_ThenAckCarriesUserMessageHighestFrameSeq(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	acc := turn.New()
	acc.AddText("hello")
	user := &transcript_entity.Message{ID: 11, SessionID: 5, Role: "user", Seq: 1}
	require.NoError(t, user.SetBlocks(acc.Finalize()))
	assistant := &transcript_entity.Message{ID: 12, SessionID: 5, Role: "assistant", Seq: 2, BlocksJSON: "[]"}

	tp := mock_handlers.NewMockTranscriptPort(ctrl)
	tp.EXPECT().ReleaseFrames(gomock.Any()).AnyTimes()
	tp.EXPECT().StartTurn(gomock.Any(), gomock.Any(), "hello", gomock.Any(), gomock.Any()).Return(user, assistant, nil).Times(1)
	// 用户那一行只有一个文本块 → 一帧,取到 7 号。
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), int64(5), gomock.Len(1)).
		Return([]int64{7}, nil).Times(1)
	tp.EXPECT().Checkpoint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().FinishTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("assistant frames not under test")).AnyTimes()

	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: tp,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	ack, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		AgentId:        7,
		Cwd:            "/tmp",
		UserText:       "hello",
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), ack.GetUserMessageSeq(),
		"应答必须带回用户消息的最高持久帧号,否则发起方的游标停在它已经持有的内容之前")
	require.Equal(t, int64(7), ack.GetUserMessageMinSeq(),
		"只占一帧时最低号等于最高号")
}

// 带附件的一条用户消息占不止一帧。应答要把这一段的**闭区间**都交回去:发起方拿最低号
// 比闸门(它与游标之间不许有洞)、拿最高号定落点。只回最高号时闸门再也不成立,带附件
// 的那一轮于是退回补齐重放自己提问的老毛病
// (spec 2026-09-07-host-transcript-user-input 决策 4)。
func TestRuntime_Run_GivenUserMessageSpansSeveralFrames_ThenAckCarriesBothEndsOfTheRange(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	acc := turn.New()
	acc.AddText("look at this")
	acc.AddBlock(blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("PNGDATA")}}, "")
	user := &transcript_entity.Message{ID: 11, SessionID: 5, Role: "user", Seq: 1}
	require.NoError(t, user.SetBlocks(acc.Finalize()))
	assistant := &transcript_entity.Message{ID: 12, SessionID: 5, Role: "assistant", Seq: 2, BlocksJSON: "[]"}

	tp := mock_handlers.NewMockTranscriptPort(ctrl)
	tp.EXPECT().ReleaseFrames(gomock.Any()).AnyTimes()
	tp.EXPECT().StartTurn(gomock.Any(), gomock.Any(), "look at this", gomock.Any(), gomock.Any()).Return(user, assistant, nil).Times(1)
	// 文本块 + 附件块 → 两帧,取到 7、8。
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), int64(5), gomock.Len(2)).
		Return([]int64{7, 8}, nil).Times(1)
	tp.EXPECT().Checkpoint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().FinishTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("assistant frames not under test")).AnyTimes()

	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: tp,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	ack, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId: convID(42),
		AgentId:        7,
		Cwd:            "/tmp",
		UserText:       "look at this",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(7), ack.GetUserMessageMinSeq(), "闸门要比的是这一段的最低号")
	assert.Equal(t, int64(8), ack.GetUserMessageSeq(), "游标的落点是这一段的最高号")
}

// Given 带设备身份的对端(浏览器控制台 / 手机)发起一轮;
// When  数一数这条会话上出去的事件帧里有几条 user_message;
// Then  只该有一条 —— 用户那句话在这条会话上只说了一次。
//
// 从 3e6f2ced 起 agentred 把用户那一行作为**持久帧**当场发布(beginTranscript →
// publishDurable),而 R18 的发起方标记(fanout → emitPrelude)照旧又发了一条同样内容的
// **预览帧**。拿帧重建转录的那两个面(浏览器控制台、桌面端 Peer Tab)对 user_message
// 一律 pushUserMessage、没有去重,于是同一句话画出两条:持久那条进转录,预览那条进
// 预览尾巴,而尾巴要等下一个持久帧才清 —— 整个思考阶段它就那么并排挂着。
func TestRuntime_Run_GivenPeerSubmittedTurn_ThenTheUserMessageGoesOutExactlyOnce(t *testing.T) {
	// fanout 的收尾日志落在终态帧**之后**。不等它,这条 goroutine 会活过本用例,与下一条
	// 用例换全局 logger 的那一下撞上(与 runtime_adopt_test.go 同一条纪律)。
	captured := captureRuntimeLogs(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	acc := turn.New()
	acc.AddText("看看目录")
	user := &transcript_entity.Message{ID: 11, SessionID: 5, Role: "user", Seq: 1}
	require.NoError(t, user.SetBlocks(acc.Finalize()))
	assistant := &transcript_entity.Message{ID: 12, SessionID: 5, Role: "assistant", Seq: 2, BlocksJSON: "[]"}

	tp := mock_handlers.NewMockTranscriptPort(ctrl)
	tp.EXPECT().ReleaseFrames(gomock.Any()).AnyTimes()
	tp.EXPECT().StartTurn(gomock.Any(), gomock.Any(), "看看目录", gomock.Any(),
		transcript.UserSource{Device: "sha256:browser", Name: "Edge · macOS"}).Return(user, assistant, nil).Times(1)
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), int64(5), gomock.Len(1)).
		Return([]int64{7}, nil).Times(1)
	tp.EXPECT().Checkpoint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().FinishTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("assistant frames not under test")).AnyTimes()

	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event)
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: tp,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath,
		ConversationId:   convID(42),
		AgentId:          7,
		Cwd:              "/tmp",
		UserText:         "看看目录",
		SourceDevice:     "sha256:browser",
		SourceDeviceName: "Edge · macOS",
	})
	require.NoError(t, err)

	userFrames := func() []*wire.EventFrame {
		var out []*wire.EventFrame
		for _, f := range notif.snapshot() {
			ef, ok := f.params.(*wire.EventFrame)
			if !ok {
				continue
			}
			if _, isUser := ef.Event.(agentruntime.UserMessageEvent); isUser {
				out = append(out, ef)
			}
		}
		return out
	}
	// 等 fanout 自己收工 = 这一轮的帧全发完了,此刻数才不会漏掉后到的那条。
	require.Eventually(t, func() bool {
		return strings.Contains(captured.String(), "handlers.RuntimeHandlers.fanout: session ended")
	}, 2*time.Second, 10*time.Millisecond)

	got := userFrames()
	require.Len(t, got, 1, "同一句话只该发一条 user_message 帧,得到 %d 条", len(got))
	assert.False(t, got[0].Preview, "留下的那条必须是持久帧:预览帧不进转录,也不参与补齐")
	// 「谁发的」现在骑在用户那一行里,由上面 StartTurn 那条 EXPECT 钉住转发;真的盖进
	// 块正文由 TestDaemon_StartTurn_StampsTheSubmittingPeerOntoTheUserRow 在真库上验。
}

// Given 分段那一次落库失败(SegmentTurn 报错);
// When  这一轮继续跑;
// Then  那条插话要留在待分段队列里、下一个时机重试 —— 落库失败不该把用户打的字吃掉。
//
// 此前 flushPendingSteers 在调 SegmentTurn **之前**就把 pendingSteers 清空了,失败分支
// 只记一条日志:那一段插话此后既不在库里、也不在队列里,谁也找不回来。它与
// 「轮末不落」是同一类漏(2026-09-05 不变量 1),只是触发条件是一次写失败。
func TestRuntime_Run_GivenSegmentTurnFails_ThenTheSteerIsRetriedNotDropped(t *testing.T) {
	captured := captureRuntimeLogs(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	acc := turn.New()
	acc.AddText("hello")
	user := &transcript_entity.Message{ID: 11, SessionID: 5, Role: "user", Seq: 1}
	require.NoError(t, user.SetBlocks(acc.Finalize()))
	assistant := &transcript_entity.Message{ID: 12, SessionID: 5, Role: "assistant", Seq: 2, BlocksJSON: "[]"}

	tp := mock_handlers.NewMockTranscriptPort(ctrl)
	tp.EXPECT().ReleaseFrames(gomock.Any()).AnyTimes()
	tp.EXPECT().StartTurn(gomock.Any(), gomock.Any(), "hello", gomock.Any(), gomock.Any()).
		Return(user, assistant, nil).Times(1)
	tp.EXPECT().Checkpoint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tp.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	// 收口是本用例唯一确定属于**自己**这一轮的信号:等日志里那句 "session ended" 会
	// 撞上前面用例泄漏出来的 fanout 协程(全局 logger 是共用的),一撞就在插话还没进
	// SegmentTurn 时提前收工,断言于是随机判红。FinishTurn 在 flushPendingSteers 之后
	// 才调,等到它就等到了两次尝试都已发生。
	finished := make(chan struct{})
	var finishOnce sync.Once
	tp.EXPECT().FinishTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *transcript_entity.Message, []*transcript_entity.MessageBlock, int) error {
			finishOnce.Do(func() { close(finished) })
			return nil
		}).AnyTimes()
	tp.EXPECT().AllocateFrameSeqs(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("frame numbering not under test")).AnyTimes()

	var (
		segmentMu    sync.Mutex
		segmentTexts []string
	)
	tp.EXPECT().SegmentTurn(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *transcript_entity.Message, _ []*transcript_entity.MessageBlock, _ int, steers []agentruntime.ConsumedSteer) ([]*transcript_entity.Message, *transcript_entity.Message, error) {
			segmentMu.Lock()
			defer segmentMu.Unlock()
			for _, s := range steers {
				segmentTexts = append(segmentTexts, s.Text)
			}
			if len(segmentTexts) == 1 {
				return nil, nil, errors.New("segment write failed")
			}
			return []*transcript_entity.Message{{ID: 13, SessionID: 5, Role: "user", Seq: 3}},
				&transcript_entity.Message{ID: 14, SessionID: 5, Role: "assistant", Seq: 4, BlocksJSON: "[]"},
				nil
		}).AnyTimes()

	rt := &fullRT{}
	rt.runFn = func(_ context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		ch := make(chan agentruntime.Event, 8)
		ch <- agentruntime.TextDelta{Text: "before"}
		ch <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: "q-1", Text: "插一句"}}}
		ch <- agentruntime.TextDelta{Text: "after"}
		ch <- agentruntime.TextDelta{Text: "more"}
		ch <- agentruntime.Done{}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		Transcript: tp,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   1,
			Type: string(engine_profile_entity.TypeClaudeCode),
			Name: "x",
		},
	}
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(42), AgentId: 7,
		Cwd: "/tmp", UserText: "hello",
	})
	require.NoError(t, err)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("这一轮没有收口:FinishTurn 一直没被调到")
	}
	// 收工日志落在终态帧之后。不等它,这条 goroutine 会活过本用例,与下一条用例换全局
	// logger 的那一下撞上(与 runtime_adopt_test.go 同一条纪律)。
	require.Eventually(t, func() bool {
		return strings.Contains(captured.String(), "handlers.RuntimeHandlers.fanout: session ended")
	}, 2*time.Second, 10*time.Millisecond)

	segmentMu.Lock()
	defer segmentMu.Unlock()
	require.Equal(t, []string{"插一句", "插一句"}, segmentTexts,
		"落库失败之后这条插话必须还在队列里等下一个时机,而不是被丢掉")
}
