package agentruntime_test

import (
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func afterTurn(id, text string) agentruntime.SteerRequest {
	return agentruntime.SteerRequest{QueuedID: id, Text: text, Mode: agentruntime.DeliverAfterTurn}
}

func TestNextTurnSteers_CompactTakesItsOwnTurn(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeCodex)
	q.Hold(1, afterTurn("a", "先做这个"))
	q.Hold(1, afterTurn("a2", "再做这个"))
	assert.False(t, q.Blocked(1), "只有普通消息时,后来的不必等")
	q.Hold(1, afterTurn("b", "/compact"))
	assert.True(t, q.Blocked(1), "前面排着压缩,后来的必须等它")
	q.Hold(1, afterTurn("b2", "/compact"))
	q.Hold(1, afterTurn("c", "压缩完再说"))
	q.Hold(2, afterTurn("z", "别的会话"))

	assert.Equal(t, []string{"先做这个", "再做这个"}, texts(q.Take(1)))
	assert.True(t, q.HandedOff(1))
	q.EndHandoff(1)
	assert.Equal(t, []string{"/compact"}, texts(q.Take(1)))
	q.EndHandoff(1)
	assert.Equal(t, []string{"/compact"}, texts(q.Take(1)))
	q.EndHandoff(1)
	assert.False(t, q.HandedOff(1))
	assert.Equal(t, []string{"压缩完再说"}, texts(q.Take(1)))
	assert.Equal(t, []string{"别的会话"}, texts(q.Take(2)))
}

func TestNextTurnSteers_Withdraw(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypePiAgent)
	q.Hold(1, afterTurn("a", "A"))
	q.Hold(1, afterTurn("b", "B"))
	q.Hold(1, afterTurn("c", "C"))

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

// 图片与界面答复跟着消息一起留在队里，轮末原样交回。
func TestNextTurnSteers_KeepsTheWholeMessage(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeACP)
	img := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}}
	replies := []agentruntime.SurfaceReply{{Digest: "d"}}
	q.Hold(1, agentruntime.SteerRequest{QueuedID: "a", Blocks: []blocks.ContentBlock{img}, SurfaceReplies: replies})

	got := q.Take(1)
	require.Len(t, got, 1)
	assert.Equal(t, []blocks.ContentBlock{img}, got[0].Blocks)
	assert.Equal(t, replies, got[0].SurfaceReplies)
}

// 「立即」的自己先走：用户要「完成后发送」的那些等它那一轮结束，也不会被它带进同一轮。
func TestNextTurnSteers_NowGoesFirstAndAlone(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeCodex)
	q.Hold(1, afterTurn("a", "A"))
	q.Hold(1, afterTurn("c", "/compact"))
	q.HoldNow(1, agentruntime.SteerRequest{QueuedID: "n1", Text: "N1"})
	q.HoldNow(1, agentruntime.SteerRequest{QueuedID: "n2", Text: "N2"})
	// 已送进引擎、停下来时还没被读走的，比「立即」那条更早发出。
	q.HoldFront(1,
		agentruntime.SteerRequest{QueuedID: "u1", Text: "U1", Mode: agentruntime.DeliverInsert},
		agentruntime.SteerRequest{QueuedID: "u2", Text: "U2", Mode: agentruntime.DeliverInsert})

	assert.Equal(t, []string{"U1", "U2", "N1", "N2"}, texts(q.Take(1)))
	assert.Equal(t, []string{"A"}, texts(q.Take(1)))
	assert.Equal(t, []string{"/compact"}, texts(q.Take(1)))
}

func TestNextTurnSteers_PromoteAndUndo(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeACP)
	for _, id := range []string{"a", "b", "c"} {
		q.Hold(1, afterTurn(id, id))
	}
	undo, ok := q.Promote(1, "b")
	require.True(t, ok)
	req, held := q.Find(1, "b")
	require.True(t, held)
	assert.Equal(t, agentruntime.DeliverNow, req.Mode)
	undo()
	req, _ = q.Find(1, "b")
	assert.Equal(t, agentruntime.DeliverAfterTurn, req.Mode)
	assert.Equal(t, []string{"a", "b", "c"}, texts(q.Take(1)), "停不下来时回到原来的位置")

	_, ok = q.Promote(1, "b")
	assert.False(t, ok, "已经交回去的不能再改")
}

func TestNextTurnSteers_UndoLeavesAWithdrawnMessageWithdrawn(t *testing.T) {
	q := agentruntime.NewNextTurnSteers(engine_profile_entity.TypeACP)
	q.Hold(1, afterTurn("a", "A"))
	undo, _ := q.Promote(1, "a")
	q.Withdraw(1, "a")
	undo()
	assert.Empty(t, q.Take(1))
}
