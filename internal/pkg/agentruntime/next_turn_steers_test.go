package agentruntime_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func texts(items []agentruntime.ConsumedSteer) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

func TestNextTurnSteers_CompactTakesItsOwnTurn(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeCodex)
	q.Hold(1, "a", "先做这个")
	assert.False(t, q.Blocked(1), "只有普通消息时,后来的不必等")
	q.Hold(1, "b", "/compact")
	assert.True(t, q.Blocked(1), "前面排着压缩,后来的必须等它")
	q.Hold(1, "c", "压缩完再说")
	q.Hold(2, "z", "别的会话")

	assert.Equal(t, []string{"先做这个"}, texts(q.Take(1)))
	assert.True(t, q.HandedOff(1))
	q.EndHandoff(1)
	assert.Equal(t, []string{"/compact"}, texts(q.Take(1)))
	q.EndHandoff(1)
	assert.False(t, q.HandedOff(1))
	assert.Equal(t, []string{"压缩完再说"}, texts(q.Take(1)))
	assert.Equal(t, []string{"别的会话"}, texts(q.Take(2)))
}

func TestNextTurnSteers_Withdraw(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypePiAgent)
	q.Hold(1, "a", "A")
	q.Hold(1, "b", "B")
	q.Hold(1, "c", "C")

	assert.True(t, q.Holds(1, "b"))
	removed, ok := q.Withdraw(1, "b")
	assert.True(t, ok)
	assert.Equal(t, []string{"b"}, removed)
	_, ok = q.Withdraw(1, "b")
	assert.False(t, ok, "已经撤回的再撤一次要说没找到")
	removed, ok = q.Withdraw(1, "")
	assert.True(t, ok)
	assert.Equal(t, []string{"a", "c"}, removed)
	assert.Empty(t, q.Take(1))
	assert.False(t, q.HandedOff(1), "没取到东西就没有下一轮要等")
}
