package transcript_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// StampUserMessageSource 是两个宿主共用的那一份:同一句「别人发过来的话」在 agentred
// 与桌面端上必须落成逐字节相同的块,否则同一条对话换台机器托管就渲染出不同的来源。
// 这几条钉的正是那份字节。
func TestStampUserMessageSource(t *testing.T) {
	t.Parallel()

	const plain = `[{"type":"text","data":{"text":"follow-up"}}]`

	for _, tc := range []struct {
		name   string
		in     string
		device string
		who    string
		want   string
		reason string
	}{
		{
			name: "本机发的:原样交回", in: plain, device: "", who: "",
			want:   plain,
			reason: "空来源与「没有来源」必须是同一种字节,否则两台宿主投影出不同的帧",
		},
		{
			name: "带设备与名字", in: plain, device: "sha256:peer", who: "test-mac",
			want: `[{"type":"text","data":{"sourceDevice":"sha256:peer",` +
				`"sourceDeviceName":"test-mac","text":"follow-up"}}]`,
		},
		{
			name: "只有设备指纹", in: plain, device: "sha256:peer", who: "",
			want:   `[{"type":"text","data":{"sourceDevice":"sha256:peer","text":"follow-up"}}]`,
			reason: "名字拿不到时只盖指纹,消费方回退成指纹显示",
		},
		{
			name: "附件在前:盖的仍是第一个**文本**块",
			in: `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"}}},` +
				`{"type":"text","data":{"text":"look"}}]`,
			device: "sha256:peer", who: "test-mac",
			want: `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"}}},` +
				`{"type":"text","data":{"sourceDevice":"sha256:peer","sourceDeviceName":"test-mac","text":"look"}}]`,
			reason: "来源是整条消息的属性,盖在文本块上;附件块一个字节都不该动",
		},
		{
			name:   "只有图片:盖在第一张图上",
			in:     `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"}}}]`,
			device: "sha256:peer", who: "test-mac",
			want: `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"},` +
				`"sourceDevice":"sha256:peer","sourceDeviceName":"test-mac"}}]`,
		},
		{
			name: "没有可盖的块:原样交回", in: `[]`, device: "sha256:peer", who: "test-mac",
			want:   `[]`,
			reason: "不得凭空造一个块",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := transcript.StampUserMessageSource(tc.in, devicefp.Initiator(tc.device), tc.who)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got, tc.reason)
		})
	}
}

// 正文解不开时报错而不是静默交回原样:静默会让这条消息带着「没有来源」上线,而
// 来源正是消费方区分「我发的」与「别人发的」的唯一依据。
func TestStampUserMessageSource_GivenUndecodableBlocks_ThenErrors(t *testing.T) {
	t.Parallel()

	_, err := transcript.StampUserMessageSource(`not json`, "sha256:peer", "test-mac")
	require.Error(t, err)
}

func TestStampUserMessageCardAnswer(t *testing.T) {
	t.Parallel()

	const plain = `[{"type":"text","data":{"text":"存储换算：每月读取 8 TB"}}]`

	unchanged, err := transcript.StampUserMessageCardAnswer(plain, nil)
	require.NoError(t, err)
	assert.Equal(t, plain, unchanged)
	assert.Nil(t, transcript.UserMessageCardAnswer(unchanged))

	ans := &agentruntime.CardAnswer{
		Digest:     "sha256:abc",
		Index:      1,
		Action:     "submit",
		ButtonText: "确认发送",
		ValuesJSON: json.RawMessage(`{"readTb":8}`),
	}
	stamped, err := transcript.StampUserMessageCardAnswer(plain, ans)
	require.NoError(t, err)
	stamped, err = transcript.StampUserMessageSource(stamped, "sha256:peer", "Web")
	require.NoError(t, err)

	assert.Contains(t, stamped, `"card_answer"`)
	assert.Contains(t, stamped, `"button_text":"确认发送"`)
	assert.Contains(t, stamped, `"values_json":{"readTb":8}`)
	got := transcript.UserMessageCardAnswer(stamped)
	require.NotNil(t, got)
	assert.Equal(t, ans.Digest, got.Digest)
	assert.Equal(t, ans.Index, got.Index)
	assert.Equal(t, ans.Action, got.Action)
	assert.Equal(t, ans.ButtonText, got.ButtonText)
	assert.JSONEq(t, string(ans.ValuesJSON), string(got.ValuesJSON))
}

func TestStampUserMessageOrigin(t *testing.T) {
	plain := `[{"type":"text","data":{"text":"hello"}}]`

	unchanged, err := transcript.StampUserMessageOrigin(plain, nil)
	require.NoError(t, err)
	assert.Equal(t, plain, unchanged)

	origin := &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}
	stamped, err := transcript.StampUserMessageOrigin(plain, origin)
	require.NoError(t, err)
	assert.Contains(t, stamped, `"origin":{"kind":"plugin","name":"Telegram","person":"Alice"}`)
}

// Given 两台宿主各自落下一条带注记的插话（有文字的、只有图片的），When 再读回来，
// Then 来源、注记、卡片回话原样都在；确认读到的那条一个字节都不多。
func TestStampUserMessage_RoundTrips(t *testing.T) {
	const (
		text  = `[{"type":"text","data":{"text":"look"}},{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"}}}]`
		image = `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5H"}}},{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5I"}}}]`
	)
	source := transcript.UserSource{
		Device: "sha256:peer", Name: "iPhone", Note: agentruntime.SteerNoteSentBeforeStop,
		Origin: &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram"},
	}
	for _, plain := range []string{text, image} {
		stamped, err := transcript.StampUserMessage(plain, source)
		require.NoError(t, err)
		assert.Contains(t, stamped, `"note":"sent_before_stop"`)
		assert.Equal(t, source, transcript.UserMessageSource(stamped))

		unchanged, err := transcript.StampUserMessage(plain, transcript.UserSource{})
		require.NoError(t, err)
		assert.Equal(t, plain, unchanged)
		assert.Zero(t, transcript.UserMessageSource(unchanged))
	}
}
