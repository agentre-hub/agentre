package turnhandover_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

// 并发的领取数不超过留着的结果数，赢家的那份一定还在。
const keptClaims = 8

// Given 一条排着、两条未发送，When 领取未发送的，Then 只交回未发送的，排着的原样留着。
func TestTakeUndelivered_LeavesQueuedMessages(t *testing.T) {
	table := &turnhandover.Table[int]{}
	for _, id := range []string{"a", "b", "c"} {
		require.True(t, table.Accept(1, turnhandover.Message{ID: id}))
	}
	table.Abandon(1, "a", "b")

	assert.Empty(t, table.TakeUndelivered(1, "c"), "排着的不算未发送")
	assert.Equal(t, []string{"b"}, turnhandover.MessageIDs(table.TakeUndelivered(1, "b")))
	assert.Equal(t, []string{"a"}, turnhandover.MessageIDs(table.TakeUndelivered(1)))
	assert.True(t, table.Queued(1))
}

// Given 多处同时领取同一批，Then 只有一处拿到；同一领取号重试拿到同一份，只留最近 8 次。
func TestClaim_OnlyOneWinsAndRetryReturnsTheSame(t *testing.T) {
	table := &turnhandover.Table[int]{}
	require.True(t, table.Accept(1, turnhandover.Message{ID: "a", Text: "x"}))
	table.Abandon(1, "a")
	take := func() ([]turnhandover.Message, error) { return table.TakeUndelivered(1), nil }

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins []string
	)
	for i := range keptClaims {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claim := fmt.Sprintf("c%d", i)
			got, err := table.Claim(1, claim, take)
			assert.NoError(t, err)
			if len(got) > 0 {
				mu.Lock()
				wins = append(wins, claim)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Len(t, wins, 1)

	// 重试不再执行 take。
	fail := func() ([]turnhandover.Message, error) { return nil, errors.New("不该再取") }
	got, err := table.Claim(1, wins[0], fail)
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, turnhandover.MessageIDs(got))
	assert.Equal(t, "x", got[0].Text)
}

func TestClaim_KeepsTheLastEightAndForgetDropsThem(t *testing.T) {
	table := &turnhandover.Table[int]{}
	msg := func(id string) func() ([]turnhandover.Message, error) {
		return func() ([]turnhandover.Message, error) { return []turnhandover.Message{{ID: id}}, nil }
	}
	none := func() ([]turnhandover.Message, error) { return nil, nil }
	for i := range 9 {
		id := fmt.Sprintf("c%d", i)
		_, err := table.Claim(1, id, msg(id))
		require.NoError(t, err)
	}
	got, err := table.Claim(1, "c1", none)
	require.NoError(t, err)
	assert.Equal(t, []string{"c1"}, turnhandover.MessageIDs(got), "最近 8 次都在")
	got, err = table.Claim(1, "c0", none)
	require.NoError(t, err)
	assert.Empty(t, got, "第 9 次之前的丢了")

	table.Forget(1)
	got, err = table.Claim(1, "c8", none)
	require.NoError(t, err)
	assert.Empty(t, got)

	// 失败的领取不记下，重试重新取。
	_, err = table.Claim(1, "d", func() ([]turnhandover.Message, error) { return nil, errors.New("boom") })
	require.Error(t, err)
	got, err = table.Claim(1, "d", msg("d"))
	require.NoError(t, err)
	assert.Equal(t, []string{"d"}, turnhandover.MessageIDs(got))
}

// Given 一个编号用过，Then 排着、未发送、刚了结时都算用过；没收下就撤掉的不算。
func TestUsed(t *testing.T) {
	table := &turnhandover.Table[int]{}
	require.True(t, table.Accept(1, turnhandover.Message{ID: "refused"}))
	table.Take(1, "refused")
	assert.False(t, table.Used(1, "refused"))

	require.True(t, table.Accept(1, turnhandover.Message{ID: "a"}))
	table.Update(1, "a", agentruntime.DeliveryProfile{}, "", agentruntime.SteerReceipt{})
	assert.True(t, table.Used(1, "a"))
	assert.False(t, table.Used(2, "a"))
	table.Abandon(1, "a")
	assert.True(t, table.Used(1, "a"))
	table.TakeUndelivered(1)
	assert.True(t, table.Used(1, "a"), "刚了结")
	table.Forget(1)
	assert.False(t, table.Used(1, "a"))
}

// Given 排着的里有一条引擎还没收下，When 列出能领的，Then 按收下的先后、只列点了名的，两类互不混；没收下的不列。
func TestClaimable(t *testing.T) {
	table := &turnhandover.Table[int]{}
	for _, id := range []string{"lost", "a", "b", "unanswered"} {
		require.True(t, table.Accept(1, turnhandover.Message{ID: id, Text: "text of " + id}))
		if id != "unanswered" {
			table.Update(1, id, agentruntime.DeliveryProfile{}, "", agentruntime.SteerReceipt{})
		}
	}
	table.Abandon(1, "lost")

	assert.Equal(t, []string{"a", "b"}, turnhandover.MessageIDs(table.Claimable(1, turnhandover.ScopeQueued, nil)))
	assert.Equal(t, []string{"b"}, turnhandover.MessageIDs(table.Claimable(1, turnhandover.ScopeQueued, []string{"b", "lost", "gone"})))
	undelivered := table.Claimable(1, turnhandover.ScopeUndelivered, nil)
	require.Equal(t, []string{"lost"}, turnhandover.MessageIDs(undelivered))
	assert.Equal(t, "text of lost", undelivered[0].Text)
}
