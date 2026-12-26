package handlers

import (
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

// NewRuntimeHandlersForTest 造一个 handler，并让用例在结束前等它起的轮次 goroutine 全部退出。
// 那些 goroutine 在最后一帧**之后**还要记日志，等帧等不到它们：活过用例的会撞上下一条用例
// 换全局 logger，它那句 "session ended" 也会让下一条用例误以为自己的轮次已经结束。
func NewRuntimeHandlersForTest(t testing.TB, deps RuntimeDeps) *RuntimeHandlers {
	t.Helper()
	h := NewRuntimeHandlers(deps)
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() {
			h.background.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("a turn started by this test is still running at its end")
		}
	})
	return h
}

// RunLeasesSettled 报告这条会话上认领过的租约是否都已经交出去(留给会话进程,或丢掉):
// 那是认领它们的那一轮 fanout 返回后的 defer 里做的,而终态帧在它之前就发出去了 —— 等帧
// 等不到这一刻,睡眠只是在猜。用例据此等到「这一轮真的收尾了」再断言租约的下场。
func RunLeasesSettled(h *RuntimeHandlers, conversationID string) bool {
	h.runLeasesMu.Lock()
	defer h.runLeasesMu.Unlock()
	for _, hold := range h.runLeases[runtimeSessionID(conversationID)] {
		if hold.claimed && !hold.parked {
			return false
		}
	}
	return true
}

// RuntimeSessionKey 把线上的 conversation_id 折成 backend 会话键,只给同目录的
// handlers_test 外部测试包用:那些用例断言的正是"daemon 交给 backend 的是折算过的键"。
// 把折算算法抄一份进测试会让它变成恒真命题,所以这里透出生产实现本身。
func RuntimeSessionKey(conversationID string) int64 { return runtimeSessionID(conversationID) }

// RecordTurnOriginForTest 照开轮那一步登记这条对话最近一次的请求。
func RecordTurnOriginForTest(conversationID string, req agentruntime.RunRequest) {
	latestTurnOrigins.record(runtimeSessionID(conversationID), &turnOrigin{req: req})
}

// HasTurnOrigin 报告这条对话最近一次的请求是不是还留着。
func HasTurnOrigin(conversationID string) bool {
	return latestTurnOrigins.get(runtimeSessionID(conversationID)) != nil
}

// HasLiveTurnStop 报告这条对话在 liveTurnStops 里是不是还挂着未清理的停止记号。
func HasLiveTurnStop(conversationID string) bool {
	liveTurnStops.mu.Lock()
	defer liveTurnStops.mu.Unlock()
	return liveTurnStops.live[runtimeSessionID(conversationID)] != nil
}

// EngineProfileCarriesSettings 透出生产判据本身:用例要钉死的正是「完整配置还是空壳」
// 这条判断 —— 抄一份进测试会让它变成恒真命题。
func EngineProfileCarriesSettings(be *engine_profile_entity.Backend) bool {
	return engineProfileCarriesSettings(be)
}

// WaitProcessExitWatchers 等 p 上所有「等进程退出 → 收尾」的协程收场(它们的进程都已退出时)。
// 用例在结束前调它:收尾协程会写日志,而别的用例会换掉全局 logger。
func WaitProcessExitWatchers(p *AgentProcesses) { p.watchers.Wait() }

// PiHandoverHooksForTest 供回归测试在 Pi 交棒竞态点确定性停放协程，不改变生产逻辑。
type PiHandoverHooksForTest struct {
	BeforeSucceedHandover        func()
	BeforeClaimedAbort           func()
	BeforeHandoverAbort          func()
	BeforeFinalizationWait       func()
	BeforeMalformedStartFinalize func()
}

// SetPiHandoverHooksForTest 装入单测用的 Pi 交棒钩子。
func (h *RuntimeHandlers) SetPiHandoverHooksForTest(hooks PiHandoverHooksForTest) {
	h.mu.Lock()
	h.piHooks = piHandoverHooks{
		beforeSucceedHandover:        hooks.BeforeSucceedHandover,
		beforeClaimedAbort:           hooks.BeforeClaimedAbort,
		beforeHandoverAbort:          hooks.BeforeHandoverAbort,
		beforeFinalizationWait:       hooks.BeforeFinalizationWait,
		beforeMalformedStartFinalize: hooks.BeforeMalformedStartFinalize,
	}
	h.mu.Unlock()
}

// AwaitingQueuedTurnForTest 报告这条对话是否有一轮已经结束、正等引擎为排着的插话开下一轮。
func (h *RuntimeHandlers) AwaitingQueuedTurnForTest(conversationID string) bool {
	return h.queue.table.Waiting(runtimeSessionID(conversationID))
}

// AcceptSteerForTest 照 Steer 那一步登记一条引擎收下的插话:后台任务的续轮不在会话表里,从 RPC
// 那一侧排不进去。
func (h *RuntimeHandlers) AcceptSteerForTest(conversationID, queuedID string) {
	h.queue.AcceptForTest(conversationID, turnhandover.Message{ID: queuedID, Text: queuedID})
}

// AcceptForTest 登记一条引擎已经收下的插话。
func (q *SessionQueue) AcceptForTest(conversationID string, msg turnhandover.Message) {
	rid := runtimeSessionID(conversationID)
	q.bindIfUnknown("", conversationID)
	q.table.Accept(rid, msg)
	q.table.Update(rid, msg.ID, agentruntime.DeliveryProfile{}, "", agentruntime.SteerReceipt{State: agentruntime.SteerAfterTurn})
}

// SnapshotForTest 交回这条对话此刻的排队消息。
func (q *SessionQueue) SnapshotForTest(conversationID string) turnhandover.Snapshot {
	return q.table.Snapshot(runtimeSessionID(conversationID))
}

// WithdrawForTest 撤回一条排着的插话。
func (q *SessionQueue) WithdrawForTest(conversationID, queuedID string) {
	q.table.Take(runtimeSessionID(conversationID), queuedID)
}

// ClaimAtOnceForTest 让消息在变成「未发送」的当下就被领走。
func (q *SessionQueue) ClaimAtOnceForTest(conversationID string) {
	q.table.Observe(func(rid int64, snap turnhandover.Snapshot) {
		if rid == runtimeSessionID(conversationID) && len(snap.Undelivered) > 0 {
			q.table.TakeUndelivered(rid)
		}
	})
}
