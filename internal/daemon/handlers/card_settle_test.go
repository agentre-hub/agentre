package handlers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	transcripthandlers "github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
)

// cardSettler 是 SubagentCardSettlePort 的内存实现:按共用规则改 cardTranscript 里落库的卡
// (真实现是仓储的原始 JSON 写入,这里只关心「改了」这件事怎么被编号与发布)。
type cardSettler struct {
	store *cardTranscript
	err   error
	calls int
}

func (s *cardSettler) SettleSubagentCard(_ context.Context, _, toolCallID string) (bool, error) {
	s.calls++
	if s.err != nil {
		return false, s.err
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for id, body := range s.store.bodies {
		msg := &transcript_entity.Message{BlocksJSON: body}
		bs, err := msg.GetBlocks()
		if err != nil {
			return false, err
		}
		for i, b := range bs {
			var card *transcriptblocks.SubagentStateBlock
			switch v := b.(type) {
			case *transcriptblocks.SubagentStateBlock:
				card = v
			case transcriptblocks.SubagentStateBlock:
				card = &v
			}
			if card == nil || card.ParentToolCallID != toolCallID {
				continue
			}
			if !transcripthandlers.SettleUnfinishedSubagent(card) {
				return false, nil
			}
			bs[i] = card
			if err := msg.SetBlocks(bs); err != nil {
				return false, err
			}
			s.store.writeLocked("settle")
			s.store.bodies[id] = msg.BlocksJSON
			return true, nil
		}
	}
	return false, nil
}

func seedCard(t *testing.T, store *cardTranscript, status, kind string) int64 {
	t.Helper()
	msg := &transcript_entity.Message{}
	require.NoError(t, msg.SetBlocks([]blocks.ContentBlock{
		&transcriptblocks.SubagentStateBlock{ParentToolCallID: "tu1", Status: status, Kind: kind, TaskID: "t1"},
	}))
	store.mu.Lock()
	defer store.mu.Unlock()
	store.nextID++
	store.bodies[store.nextID] = msg.BlocksJSON
	return store.nextID
}

func TestFinishedCards_Settle(t *testing.T) {
	const conv = "conv-1"
	newCards := func(t *testing.T, status, kind string, publish func(wire.EventFrame)) (handlers.CardSettler, *cardTranscript, *cardSettler, int64) {
		store := newCardTranscript()
		id := seedCard(t, store, status, kind)
		settler := &cardSettler{store: store}
		return handlers.CardSettler{Cards: store, Settler: settler, Transcript: store, Publish: publish}, store, settler, id
	}

	t.Run("Given a running subagent and no peer online, When settled, Then the change is saved and still gets a durable seq", func(t *testing.T) {
		cards, store, _, id := newCards(t, "running", "local_agent", nil)

		changed, err := cards.Settle(context.Background(), conv, "tu1")

		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "canceled", store.card(t, id, "tu1").Status)
		assert.Positive(t, store.seq, "没有人在线也要取到持久序号,重连的桌面端才补得到")
	})

	t.Run("Given a running command and a connected peer, When settled, Then only the changed card frame is published as unknown", func(t *testing.T) {
		var published []wire.EventFrame
		cards, store, _, id := newCards(t, "running", "local_bash", func(f wire.EventFrame) { published = append(published, f) })

		changed, err := cards.Settle(context.Background(), conv, "tu1")

		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "unknown", store.card(t, id, "tu1").Status)
		require.Len(t, published, 1, "那条消息其余的帧收口时早发过了")
		done, ok := published[0].Event.(agentruntime.SubagentDone)
		require.True(t, ok, "got %T", published[0].Event)
		assert.Equal(t, "unknown", done.Info.Status)
		assert.Positive(t, published[0].Seq)
		store.assertNumberingHeld(t)
	})

	t.Run("Given a card that already has a result, When settled, Then nothing is numbered or published", func(t *testing.T) {
		published := 0
		cards, store, _, _ := newCards(t, "completed", "local_agent", func(wire.EventFrame) { published++ })

		changed, err := cards.Settle(context.Background(), conv, "tu1")

		require.NoError(t, err)
		assert.False(t, changed)
		assert.Zero(t, store.seq)
		assert.Zero(t, published)
	})

	t.Run("Given no such card, When settled, Then the settler is not asked", func(t *testing.T) {
		cards, store, settler, _ := newCards(t, "running", "local_agent", nil)

		changed, err := cards.Settle(context.Background(), conv, "tu-missing")

		require.NoError(t, err)
		assert.False(t, changed)
		assert.Zero(t, settler.calls)
		assert.Zero(t, store.seq)
	})

	t.Run("Given the save fails, When settled, Then the error comes back and nothing is numbered", func(t *testing.T) {
		cards, store, settler, _ := newCards(t, "running", "local_agent", nil)
		settler.err = errors.New("disk full")

		changed, err := cards.Settle(context.Background(), conv, "tu1")

		assert.ErrorContains(t, err, "disk full")
		assert.False(t, changed)
		assert.Zero(t, store.seq)
	})
}

// Given 一条对话里两张没有结果的卡共用同一个 tool_call_id(在两条消息里);When 按清单逐张收尾;
// Then 两张都按自己的块收尾、各自取号发布 —— 按 tool_call_id 找卡只认得其中一张。
func TestCardSettler_SettleListed(t *testing.T) {
	const conv = "conv-1"
	newListed := func(t *testing.T, publish func(wire.EventFrame)) (handlers.CardSettler, *cardTranscript, *openCards) {
		store := newCardTranscript()
		open := &openCards{store: store}
		return handlers.CardSettler{Transcript: store, Open: open, Publish: publish}, store, open
	}

	t.Run("Given two unfinished cards sharing a tool_call_id, When each listed card is settled, Then both are settled and published", func(t *testing.T) {
		var published []wire.EventFrame
		cards, store, open := newListed(t, func(f wire.EventFrame) { published = append(published, f) })
		older := seedCard(t, store, "running", "local_bash")
		newer := seedCard(t, store, "waiting", "local_agent")
		listed, err := open.ListUnfinishedSubagentCards(context.Background(), conv)
		require.NoError(t, err)
		require.Len(t, listed, 2)

		settled := 0
		for _, c := range listed {
			changed, err := cards.SettleListed(context.Background(), conv, c)
			require.NoError(t, err)
			if changed {
				settled++
			}
		}

		assert.Equal(t, 2, settled, "收尾的张数等于清单里的张数")
		assert.Equal(t, "unknown", store.card(t, older, "tu1").Status)
		assert.Equal(t, "canceled", store.card(t, newer, "tu1").Status)
		assert.Len(t, published, 2)
	})

	t.Run("Given the listed card already has a result, When settled, Then nothing is numbered or published", func(t *testing.T) {
		published := 0
		cards, store, _ := newListed(t, func(wire.EventFrame) { published++ })
		id := seedCard(t, store, "completed", "local_agent")

		changed, err := cards.SettleListed(context.Background(), conv, handlers.UnfinishedSubagentCard{MessageID: id, ToolCallID: "tu1"})

		require.NoError(t, err)
		assert.False(t, changed)
		assert.Zero(t, store.seq)
		assert.Zero(t, published)
	})

	t.Run("Given the listed card's message is gone, When settled, Then the settler is not asked", func(t *testing.T) {
		cards, store, open := newListed(t, nil)

		changed, err := cards.SettleListed(context.Background(), conv, handlers.UnfinishedSubagentCard{MessageID: 404, ToolCallID: "tu1"})

		require.NoError(t, err)
		assert.False(t, changed)
		assert.Zero(t, open.settleCalls())
		assert.Zero(t, store.seq)
	})

	t.Run("Given the save fails, When settled, Then the error comes back and nothing is numbered", func(t *testing.T) {
		cards, store, open := newListed(t, nil)
		id := seedCard(t, store, "running", "local_agent")
		open.settleErr = errors.New("disk full")

		changed, err := cards.SettleListed(context.Background(), conv, handlers.UnfinishedSubagentCard{MessageID: id, ToolCallID: "tu1"})

		assert.ErrorContains(t, err, "disk full")
		assert.False(t, changed)
		assert.Zero(t, store.seq)
	})
}
