package agentruntime_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func ids(reqs []agentruntime.SteerRequest) []string {
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, r.QueuedID)
	}
	return out
}

func TestSteerLedger_ReceiptCountsOnce(t *testing.T) {
	l := agentruntime.NewSteerLedger()
	// 两条文字相同：只有编号能分开它们。
	l.Add(1, agentruntime.SteerRequest{QueuedID: "a", Text: "same"})
	l.Add(1, agentruntime.SteerRequest{QueuedID: "b", Text: "same"})
	require.True(t, l.Sent(1, "a"))
	require.True(t, l.Sent(1, "b"))

	st, ok := l.Consume(1, "b")
	require.True(t, ok)
	assert.Equal(t, agentruntime.ConsumedSteer{QueuedID: "b", Text: "same"}, st)
	_, ok = l.Consume(1, "b")
	assert.False(t, ok, "同一条的第二份回执不算数")
	assert.Equal(t, []string{"a"}, ids(l.Unread(1)))
}

// 引擎可能在我们收到「已接收」之前就回了送达回执。
func TestSteerLedger_ReceiptMayArriveBeforeTheAcknowledgement(t *testing.T) {
	l := agentruntime.NewSteerLedger()
	l.Add(1, agentruntime.SteerRequest{QueuedID: "a"})
	_, ok := l.Consume(1, "a")
	require.True(t, ok)
	assert.False(t, l.Sent(1, "a"), "已经读走的不再是「已送出，等待读取」")
	assert.Empty(t, l.Unread(1))
}

// 引擎还没答应接收的不算未读：那次调用会以错误告诉用户，再替他重发就成了两份。
func TestSteerLedger_TakeUnreadLeavesUnacknowledgedOnes(t *testing.T) {
	l := agentruntime.NewSteerLedger()
	for _, id := range []string{"a", "b", "c"} {
		l.Add(1, agentruntime.SteerRequest{QueuedID: id})
	}
	l.Sent(1, "a")
	l.Sent(1, "c")
	assert.Equal(t, []string{"a", "c"}, ids(l.TakeUnread(1)))
	assert.Empty(t, l.TakeUnread(1))
	_, ok := l.Consume(1, "a")
	assert.False(t, ok, "拿去重发之后，迟到的回执不能再记一次送达")
	assert.True(t, l.Withdraw(1, "b"))
	assert.False(t, l.Withdraw(1, "b"))
}

func TestSteerLedger_ForgetIsPerSession(t *testing.T) {
	l := agentruntime.NewSteerLedger()
	l.Add(1, agentruntime.SteerRequest{QueuedID: "a"})
	l.Add(2, agentruntime.SteerRequest{QueuedID: "b"})
	l.Sent(2, "b")
	l.Forget(1)
	_, _, ok := l.Find(1, "a")
	assert.False(t, ok)
	req, sent, ok := l.Find(2, "b")
	assert.True(t, ok)
	assert.True(t, sent)
	assert.Equal(t, "b", req.QueuedID)
}
