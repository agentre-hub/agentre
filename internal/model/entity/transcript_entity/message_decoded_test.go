package transcript_entity

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rowsOf 把块数组编成块行(与落库同一条路径),倒序交出,证明重组顺序来自 idx。
func rowsOf(t testing.TB, bs ...blocks.StoredBlock) []*MessageBlock {
	t.Helper()
	rows := make([]*MessageBlock, 0, len(bs))
	for i := len(bs) - 1; i >= 0; i-- {
		rows = append(rows, BlockRow(1, i, bs[i]))
	}
	return rows
}

func textStored(text string) blocks.StoredBlock {
	data, _ := json.Marshal(blocks.TextBlock{Text: text})
	return blocks.StoredBlock{Type: "text", Data: data}
}

// parsedBlocks 是参照:不带任何解码缓存、照字面解析同一份正文。
func parsedBlocks(t *testing.T, body string) []blocks.ContentBlock {
	t.Helper()
	got, err := (&Message{BlocksJSON: strings.Clone(body)}).GetBlocks()
	require.NoError(t, err)
	return got
}

// poison 把附带的解码换成一份内容不同的块数组(只有测试这么做):之后 GetBlocks
// 若交出 "poisoned",说明它用的是附带的解码而不是重新解析正文。
func poison(m *Message) {
	m.decoded = []blocks.StoredBlock{textStored("poisoned")}
}

func firstText(t *testing.T, bs []blocks.ContentBlock) string {
	t.Helper()
	require.NotEmpty(t, bs)
	tb, ok := bs[0].(blocks.TextBlock)
	require.True(t, ok, "first block is %T", bs[0])
	return tb.Text
}

func TestMessage_FillBlocksFromRows(t *testing.T) {
	// 块正文不是规范形态(带空白、未转义的 <),证明附带的解码与解析正文得到的块相同。
	loose := blocks.StoredBlock{Type: "text", Data: json.RawMessage(`{ "text" : "a <b> & c" }`)}
	tool := blocks.StoredBlock{Type: "tool_use", Data: json.RawMessage(`{"id":"t1","name":"Bash","input":{"command":"ls"}}`)}
	rows := rowsOf(t, loose, textStored("second"), tool)

	t.Run("Given 块行 When 填正文 Then 正文与 JoinBlocks 逐字节相同、块与解析正文相同", func(t *testing.T) {
		want, err := JoinBlocks(rows)
		require.NoError(t, err)
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		assert.Equal(t, want, m.BlocksJSON)

		got, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, parsedBlocks(t, m.BlocksJSON), got)
		assert.Equal(t, "a <b> & c", firstText(t, got))
	})

	t.Run("Given 填过的正文 When GetBlocks Then 用附带的解码,不再解析正文", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		poison(&m)
		got, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, "poisoned", firstText(t, got))
	})

	t.Run("Given 填过的正文 When 换成等长的另一份正文 Then 交出新正文的块", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rowsOf(t, textStored("aaaa"))))
		poison(&m)
		next, err := JoinBlocks(rowsOf(t, textStored("bbbb")))
		require.NoError(t, err)
		require.Len(t, next, len(m.BlocksJSON))
		m.BlocksJSON = next
		got, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, "bbbb", firstText(t, got))
	})

	t.Run("Given 填过的正文 When 换成不等长的正文 Then 交出新正文的块", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		poison(&m)
		m.BlocksJSON = `[{"type":"text","data":{"text":"short"}}]`
		got, err := m.GetBlocks()
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "short", firstText(t, got))
	})

	t.Run("Given 填过的正文 When 值拷贝后改拷贝的正文 Then 拷贝交新块、原消息不受影响", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		want := parsedBlocks(t, m.BlocksJSON)

		single := m
		poison(&single)
		single.BlocksJSON = `[{"type":"text","data":{"text":"only"}}]`
		got, err := single.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, "only", firstText(t, got))

		orig, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, want, orig)
	})

	t.Run("Given 填过的正文 When SetBlocks Then 交出新设的块", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		require.NoError(t, m.SetBlocks([]blocks.ContentBlock{blocks.TextBlock{Text: "set"}}))
		got, err := m.GetBlocks()
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "set", firstText(t, got))
		assert.Equal(t, parsedBlocks(t, m.BlocksJSON), got)
	})

	t.Run("Given SetBlocks 过 When GetBlocks Then 用 SetBlocks 留下的解码", func(t *testing.T) {
		var m Message
		require.NoError(t, m.SetBlocks([]blocks.ContentBlock{blocks.TextBlock{Text: "set"}}))
		poison(&m)
		got, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, "poisoned", firstText(t, got))
	})

	t.Run("Given 没有块行 When 填正文 Then 正文是空数组、块为空", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(nil))
		assert.Equal(t, "[]", m.BlocksJSON)
		got, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("Given 坏块行 When 填正文 Then 报错且不留正文", func(t *testing.T) {
		m := Message{BlocksJSON: "keep"}
		err := m.FillBlocksFromRows([]*MessageBlock{{Idx: 0, Type: "text", Codec: 9}})
		require.Error(t, err)
		assert.Equal(t, "keep", m.BlocksJSON)
	})

	t.Run("Given 填过的正文 When 改掉一次交出的块 Then 下一次交出的块不受影响", func(t *testing.T) {
		var m Message
		require.NoError(t, m.FillBlocksFromRows(rows))
		first, err := m.GetBlocks()
		require.NoError(t, err)
		first[2].(blocks.ToolUseBlock).Input["command"] = "rm -rf /"
		first[0] = blocks.TextBlock{Text: "mutated"}

		second, err := m.GetBlocks()
		require.NoError(t, err)
		assert.Equal(t, parsedBlocks(t, m.BlocksJSON), second)
		assert.Equal(t, "ls", second[2].(blocks.ToolUseBlock).Input["command"])
	})
}

// fillBenchRows 造一条 2000 块、约 2 MB 的消息的块行:大多是小文本块,夹着超阈值会被压缩的大块。
func fillBenchRows(b *testing.B) []*MessageBlock {
	b.Helper()
	stored := make([]blocks.StoredBlock, 0, 2000)
	for i := range 2000 {
		text := fmt.Sprintf("block %d %s", i, strings.Repeat("lorem ipsum dolor ", 30))
		if i%20 == 0 {
			text = strings.Repeat(fmt.Sprintf("line %d of a big tool output\n", i), 400)
		}
		stored = append(stored, textStored(text))
	}
	return rowsOf(b, stored...)
}

// BenchmarkMessageGetBlocks 对照两条读法:parse 是只带正文串(没有附带解码)的旧路径,
// filled 是仓储经 FillBlocksFromRows 填过的消息。
func BenchmarkMessageGetBlocks(b *testing.B) {
	rows := fillBenchRows(b)
	var filled Message
	if err := filled.FillBlocksFromRows(rows); err != nil {
		b.Fatal(err)
	}
	b.Logf("body %d bytes", len(filled.BlocksJSON))
	b.Run("parse", func(b *testing.B) {
		m := Message{BlocksJSON: filled.BlocksJSON}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := m.GetBlocks(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("filled", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := filled.GetBlocks(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkMessageDecodedGuard 量的是附带解码的守卫本身:same 是仓储刚填过的那个串
// (命中,应是常数时间,与正文大小无关);clone 是内容相同、底层另一份内存的串,
// 只有这时才会真的逐字节比。
func BenchmarkMessageDecodedGuard(b *testing.B) {
	for _, size := range []int{1 << 10, 2 << 20} {
		body := `[{"type":"text","data":{"text":"` + strings.Repeat("x", size) + `"}}]`
		m := Message{BlocksJSON: body, decoded: []blocks.StoredBlock{}, decodedFor: body}
		b.Run(fmt.Sprintf("same/%d", size), func(b *testing.B) {
			for b.Loop() {
				if _, ok := m.decodedBlocks(); !ok {
					b.Fatal("miss")
				}
			}
		})
		clone := m
		clone.BlocksJSON = strings.Clone(body)
		b.Run(fmt.Sprintf("clone/%d", size), func(b *testing.B) {
			for b.Loop() {
				if _, ok := clone.decodedBlocks(); !ok {
					b.Fatal("miss")
				}
			}
		})
	}
}
