package protowire

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// queueOverWire 把一份快照编上线再解回来，交回收到的那一份与它的字节数。
func queueOverWire(t *testing.T, snap turnhandover.Snapshot) (*wire.MessageQueueFrame, int) {
	t.Helper()
	n, err := WireNotificationToProto(wire.NotifyMessageQueue, MessageQueueFrameOf(convID(42), snap))
	require.NoError(t, err)
	require.Equal(t, wire.NotifyMessageQueue, NotificationMethod(n))
	require.Equal(t, convID(42), NotificationConversationID(n))
	require.Zero(t, NotificationSeq(n))
	require.False(t, SetNotificationSeq(n, 7), "实时状态不编号")
	raw, err := EncodeNotification(n)
	require.NoError(t, err)
	back, err := DecodeNotification(raw)
	require.NoError(t, err)
	method, got, err := ProtoNotificationToWire(back)
	require.NoError(t, err)
	require.Equal(t, wire.NotifyMessageQueue, method)
	return got.(*wire.MessageQueueFrame), proto.Size(n)
}

func entry(id, text string, replies ...agentruntime.SurfaceReply) turnhandover.Entry {
	return turnhandover.Entry{ID: id, Text: text, SurfaceReplies: replies}
}

func TestMessageQueue_EveryFieldCrossesTheWire(t *testing.T) {
	reply := agentruntime.SurfaceReply{Message: 1, Surface: "tag:choice", Index: 2, Digest: "d", Values: json.RawMessage(`{"a":1}`), Text: "好"}
	sent := turnhandover.Snapshot{
		HostRunID: "run-1", Revision: 9,
		Queued: []turnhandover.Entry{{
			ID: "q1", Text: "看这张图", ImageCount: 2,
			Source: turnhandover.Source{Device: "sha256:phone", Name: "iPhone", Origin: &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}},
			Delivery: turnhandover.Delivery{
				Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn,
				Cancellable: true, CanSendNow: true, CanSwitchMode: true, NowKeepsCommands: true, ImagesBlockInsert: true,
			},
			SurfaceReplies: []agentruntime.SurfaceReply{reply},
		}},
		Undelivered: []turnhandover.Entry{entry("q0", "没送到")},
	}
	got, _ := queueOverWire(t, sent)
	assert.Equal(t, &wire.MessageQueueFrame{
		ConversationID: convID(42), HostRunID: "run-1", Revision: 9,
		Queued: []wire.QueuedMessage{{
			QueuedID: "q1", Text: "看这张图", ImageCount: 2, SourceDevice: "sha256:phone", SourceDeviceName: "iPhone",
			Origin: &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"},
			Mode:   agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn,
			Cancellable: true, CanSendNow: true, CanSwitchMode: true, NowKeepsCommands: true, ImagesBlockInsert: true,
			SurfaceReplies: []agentruntime.SurfaceReply{reply},
		}},
		Undelivered: []wire.QueuedMessage{{QueuedID: "q0", Text: "没送到"}},
	}, got)
	assert.Equal(t, sent, MessageQueueSnapshotOf(got), "观看的一端得到与执行端自己的界面一样的形状")
}

// 长文字只广播开头一段并标明；刚好放得下的原样过线。
func TestMessageQueue_LongTextIsCut(t *testing.T) {
	fits := strings.Repeat("a", maxQueuedTextBytes)
	got, _ := queueOverWire(t, turnhandover.Snapshot{Queued: []turnhandover.Entry{
		entry("fits", fits), entry("long", fits[1:]+"中文"),
	}})
	assert.Equal(t, fits, got.Queued[0].Text)
	assert.False(t, got.Queued[0].TextTruncated)
	assert.True(t, got.Queued[1].TextTruncated)
	assert.Equal(t, fits[1:], got.Queued[1].Text, "不从一个字的中间断开")
}

// 对界面内容的回答：值放不下时仍认得出回答的是哪一段。
func TestMessageQueue_ReplyValuesShareOneBudget(t *testing.T) {
	const each = 64 << 10
	big := json.RawMessage(`"` + strings.Repeat("v", each-2) + `"`)
	const count = 2 * maxQueueReplyBytes / each
	entries := make([]turnhandover.Entry, 0, count)
	for i := range count {
		entries = append(entries, entry(fmt.Sprint(i), "x", agentruntime.SurfaceReply{
			Surface: "tag:form", Index: i, Digest: fmt.Sprint("d", i), Values: big, Text: "x",
		}))
	}
	got, _ := queueOverWire(t, turnhandover.Snapshot{Queued: entries})
	require.Len(t, got.Queued, len(entries))
	kept := 0
	for i, m := range got.Queued {
		require.Len(t, m.SurfaceReplies, 1)
		r := m.SurfaceReplies[0]
		assert.Equal(t, []any{"tag:form", i, fmt.Sprint("d", i)}, []any{r.Surface, r.Index, r.Digest})
		if len(r.Values) > 0 {
			assert.JSONEq(t, string(big), string(r.Values), "要么完整，要么没有")
			kept += len(r.Values)
		}
	}
	assert.Positive(t, kept)
	assert.LessOrEqual(t, kept, maxQueueReplyBytes)
}

// 不论里面有什么，一份快照都远小于载荷上限：超限拆掉的是整条物理连接。
func TestMessageQueue_NeverNearsThePayloadLimit(t *testing.T) {
	huge := strings.Repeat("中", 4<<20)
	replies := make([]agentruntime.SurfaceReply, 2000)
	for i := range replies {
		replies[i] = agentruntime.SurfaceReply{Surface: huge[:3000], Digest: huge[:3000], Text: "x"}
	}
	many := make([]turnhandover.Entry, 20_000)
	for i := range many {
		many[i] = entry(fmt.Sprint(i), strings.Repeat("字", 2000))
	}
	for name, snap := range map[string]turnhandover.Snapshot{
		"每一格都很长": {Queued: []turnhandover.Entry{{
			ID: "q", Text: huge, Source: turnhandover.Source{Name: huge, Origin: &agentruntime.TurnOrigin{Kind: "app", Name: huge, Person: huge}},
		}}},
		"回答很多": {Queued: []turnhandover.Entry{entry("q", "x", replies...)}},
		"条数很多": {Queued: many, Undelivered: many},
	} {
		t.Run(name, func(t *testing.T) {
			got, size := queueOverWire(t, snap)
			assert.LessOrEqual(t, int64(size), wirelimits.MaxPayloadBytes/2)
			require.NotEmpty(t, got.Queued)
			assert.Equal(t, snap.Queued[0].ID, got.Queued[0].QueuedID)
			assert.True(t, utf8.ValidString(got.Queued[0].Text))
		})
	}
}
