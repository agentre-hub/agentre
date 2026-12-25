package transcript

import (
	"encoding/json"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func userRowJSON(t *testing.T, source UserSource, bs ...blocks.ContentBlock) string {
	t.Helper()
	msg := &transcript_entity.Message{Role: "user"}
	require.NoError(t, msg.SetBlocks(bs))
	stamped, err := StampUserMessage(msg.BlocksJSON, source)
	require.NoError(t, err)
	return stamped
}

// 已经发给对端的那几帧一帧都不变：重发的用户消息在对端是另一条消息。
func TestAppendToUserRow_KeepsWhatPeersAlreadyHave(t *testing.T) {
	image := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}}
	opening := agentruntime.SurfaceReply{Surface: "tag:card", Digest: "a"}
	base := userRowJSON(t, UserSource{Device: "sha256:phone", Name: "iPhone", SurfaceReplies: []agentruntime.SurfaceReply{opening}}, blocks.TextBlock{Text: "一"}, image)
	replies := []agentruntime.SurfaceReply{{Surface: "tag:card", Digest: "d", Index: 1}}
	more := userRowJSON(t, UserSource{Device: "sha256:web", SurfaceReplies: replies}, blocks.TextBlock{Text: "二"}, image)

	joined, rows, err := AppendToUserRow(41, base, more)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []int{2, 3}, []int{rows[0].Idx, rows[1].Idx})
	assert.Equal(t, int64(41), rows[0].MessageID)

	var before, after []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(base), &before))
	require.NoError(t, json.Unmarshal([]byte(joined), &after))
	require.Len(t, after, 4)
	assert.Equal(t, before, after[:2])
	assert.Equal(t, append([]agentruntime.SurfaceReply{opening}, replies...), UserMessageSource(joined).SurfaceReplies,
		"整行的来源带上每一条的答复")

	msg := &transcript_entity.Message{ID: 41, SessionID: 1, Role: "user", BlocksJSON: base}
	publisher := NewFramePublisher()
	first, err := publisher.Project("conv", msg)
	require.NoError(t, err)
	publisher.Commit(publisher.Pending(first, true))
	msg.BlocksJSON = joined
	second, err := publisher.Project("conv", msg)
	require.NoError(t, err)
	pending := publisher.Pending(second, true)
	require.Len(t, pending, 2, "只发新接上的")
	steer, ok := DurableUserMessage(pending[0].Frame.Event)
	require.True(t, ok)
	assert.Equal(t, "二", steer.Text)
	assert.Equal(t, replies, steer.SurfaceReplies)
	_, attached := DurableAttachment(pending[1].Frame.Event)
	assert.True(t, attached)
}

// Given 开头那条只有图片，When 接上一条有文字的，Then 图片那一帧原样留着（仍标着消息从它开始）、
// 不重发 —— 重发一次，对端就把同一张图画两遍。
func TestAppendToUserRow_TextBehindAnImageOnlyMessage(t *testing.T) {
	image := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}}
	msg := &transcript_entity.Message{
		ID: 41, SessionID: 1, Role: "user", BlocksJSON: userRowJSON(t, UserSource{Device: "sha256:phone"}, image),
	}
	publisher := NewFramePublisher()
	first, err := publisher.Project("conv", msg)
	require.NoError(t, err)
	require.Len(t, first, 1)
	publisher.Commit(publisher.Pending(first, true))

	joined, _, err := AppendToUserRow(41, msg.BlocksJSON, userRowJSON(t, UserSource{}, blocks.TextBlock{Text: "二"}))
	require.NoError(t, err)
	msg.BlocksJSON = joined
	second, err := publisher.Project("conv", msg)
	require.NoError(t, err)
	assert.Equal(t, first[0].Frame, second[0].Frame)
	assert.Len(t, publisher.Pending(second, true), 1, "只发新接上的那条")
	whole, err := ProjectKeyedMessage("conv", msg)
	require.NoError(t, err)
	assert.Equal(t, first[0].Frame, whole[0].Frame)
}

func TestAppendToUserRow_RejectsAnUnreadableRow(t *testing.T) {
	_, _, err := AppendToUserRow(1, "{", "[]")
	assert.Error(t, err)
	_, _, err = AppendToUserRow(1, "[]", "{")
	assert.Error(t, err)
}
