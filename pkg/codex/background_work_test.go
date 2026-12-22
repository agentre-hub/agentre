package codex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

// observeAgents 把一串通知交给协议层,交回观察者每次收到的子代理标题。
func observeAgents(t *testing.T, frames ...[2]string) (*appClient, *[][]string) {
	t.Helper()
	c := &appClient{pending: map[string]chan rpcResponse{}, queueSig: make(chan struct{}, 1), stop: make(chan struct{})}
	seen := &[][]string{}
	c.work.book.Observe(func(items []bgwork.Item) {
		cur := make([]string, 0, len(items))
		for _, it := range items {
			assert.Equal(t, bgwork.Agent, it.Kind)
			cur = append(cur, it.Title)
		}
		*seen = append(*seen, cur)
	})
	for _, f := range frames {
		assert.True(t, c.routeMessage(rpcMessage{Method: f[0], Params: json.RawMessage(f[1])}))
	}
	return c, seen
}

func activity(method, kind, thread, path string) [2]string {
	return [2]string{method, `{"threadId":"main","turnId":"turn-1","item":{"type":"subAgentActivity","id":"i-` + kind + thread + `","kind":"` + kind + `","agentThreadId":"` + thread + `","agentPath":"` + path + `"}}`}
}

func threadStatus(thread, status string) [2]string {
	return [2]string{"thread/status/changed", `{"threadId":"` + thread + `","status":{"type":"` + status + `"}}`}
}

// 0.172.0 实测顺序:子线程先报一次 idle 再 active;主轮结束后子代理继续跑,28 秒后才完成。
func TestBackgroundWork_ChildAgentOutlivesTheMainTurn(t *testing.T) {
	_, seen := observeAgents(t,
		activity("item/started", "started", "child", "/root/standards_review"),
		activity("item/completed", "started", "child", "/root/standards_review"),
		threadStatus("child", "idle"),
		threadStatus("child", "active"),
		threadStatus("main", "idle"),
		[2]string{"turn/completed", `{"threadId":"main","turn":{"id":"turn-1","status":"completed"}}`},
		threadStatus("child", "idle"),
		activity("item/started", "completed", "child", "/root/standards_review"),
		activity("item/completed", "completed", "child", "/root/standards_review"),
	)
	assert.Equal(t, [][]string{{}, {"standards_review"}, {}}, *seen)
}

// 完成过的子代理被再次叫起(interacted 之后子线程重新 active)要重新算在跑。
func TestBackgroundWork_ReinvokedAgentCountsAgain(t *testing.T) {
	_, seen := observeAgents(t,
		activity("item/started", "started", "child", "/root/audit"),
		threadStatus("child", "active"),
		activity("item/started", "completed", "child", "/root/audit"),
		activity("item/started", "interacted", "child", "/root/audit"),
		threadStatus("child", "active"),
		threadStatus("child", "idle"),
	)
	assert.Equal(t, [][]string{{}, {"audit"}, {}, {"audit"}, {}}, *seen)
}

func TestBackgroundWork_InterruptedAgentLeavesTheList(t *testing.T) {
	_, seen := observeAgents(t,
		activity("item/started", "started", "a", "/root/one"),
		activity("item/started", "started", "b", "/root/two"),
		activity("item/started", "interrupted", "a", "/root/one"),
	)
	assert.Equal(t, [][]string{{}, {"one"}, {"one", "two"}, {"two"}}, *seen)
}

// 主线程自己的状态、不认识的线程都不是后台工作;通知照常交给这一轮的流。
func TestBackgroundWork_OtherNotificationsPassThrough(t *testing.T) {
	c, seen := observeAgents(t, threadStatus("main", "active"), activity("item/started", "started", "a", "/root/one"))
	assert.Equal(t, [][]string{{}, {"one"}}, *seen)
	assert.Len(t, c.queue, 2)
}
