package agentruntime

import (
	"encoding/json"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pngBlock(data ...byte) blocks.ImageBlock {
	return blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: data}}
}

// Given 一批送达的消息：带文字和图片的、只有图片的、只有文字的，并带注记，
// When  事件帧经 JSON 往返，
// Then  图片、文字与注记都在，只有文字的那条不凭空多出内容块。
func TestSteerConsumedJSON_GivenImagesAndNotes_ThenNothingIsDropped(t *testing.T) {
	want := SteerConsumed{Steers: []ConsumedSteer{
		{
			QueuedID: "q1", Text: "看这张图", Note: SteerNoteUnconfirmed,
			Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看这张图"}, pngBlock(1, 2), blocks.ImageBlock{MediaType: "image/webp", Source: blocks.BlobSource{URL: "https://example.test/a.webp"}}},
		},
		{QueuedID: "q2", Blocks: []blocks.ContentBlock{pngBlock(3)}, Note: SteerNoteSentBeforeStop},
		{QueuedID: "q3", Text: "只有文字", SourcePeer: "sha256:web", SourceName: "Chrome"},
	}}
	data, err := json.Marshal(want)
	require.NoError(t, err)
	got, err := UnmarshalEvent(data)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	// 文字块的指针写法（chat_svc 自己组的）与值写法是同一条消息。
	pointer := SteerConsumed{Steers: []ConsumedSteer{{QueuedID: "q1", Text: "t", Blocks: []blocks.ContentBlock{&blocks.TextBlock{Text: "t"}, &blocks.ImageBlock{MediaType: "image/png"}}}}}
	data, err = json.Marshal(pointer)
	require.NoError(t, err)
	got, err = UnmarshalEvent(data)
	require.NoError(t, err)
	assert.Equal(t, []blocks.ContentBlock{blocks.TextBlock{Text: "t"}, blocks.ImageBlock{MediaType: "image/png"}}, got.(SteerConsumed).Steers[0].Blocks)
}

// Given 一条带注记的用户消息，与一条只有图片、因此由首张图携带来源与注记的消息，
// When  经 JSON 往返，Then 每一格都在。
func TestUserRowJSON_GivenNoteAndImageOnlyRow_ThenEveryFieldSurvives(t *testing.T) {
	for _, want := range []Event{
		UserMessageEvent{Text: "停之前说的", Note: SteerNoteSentBeforeStop},
		ImageBlockEvent{
			MediaType: "image/png", Inline: []byte{1}, StartsMessage: true,
			SourceDevice: "sha256:web", SourceDeviceName: "Chrome", Note: SteerNoteUnconfirmed,
		},
	} {
		data, err := json.Marshal(want)
		require.NoError(t, err)
		got, err := UnmarshalEvent(data)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}
