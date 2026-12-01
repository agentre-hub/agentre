package handlers

import (
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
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

// EngineProfileCarriesSettings 透出生产判据本身:用例要钉死的正是「完整配置还是空壳」
// 这条判断 —— 抄一份进测试会让它变成恒真命题。
func EngineProfileCarriesSettings(be *engine_profile_entity.Backend) bool {
	return engineProfileCarriesSettings(be)
}
