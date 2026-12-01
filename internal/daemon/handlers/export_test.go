package handlers

import (
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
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

// EngineProfileCarriesSettings 透出生产判据本身:用例要钉死的正是「完整配置还是空壳」
// 这条判断 —— 抄一份进测试会让它变成恒真命题。
func EngineProfileCarriesSettings(be *agent_backend_entity.AgentBackend) bool {
	return engineProfileCarriesSettings(be)
}
