package transcript_entity_test

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"fmt"
	mrand "math/rand"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
)

// TestEncodeBlockData 覆盖块正文编码的三条分支(决策 3/4):未超阈值原样存、超阈值压缩存、
// 压缩后反而变大时回落原样存。三条分支的解码结果都必须与入参逐字节相等。
func TestEncodeBlockData(t *testing.T) {
	t.Run("未超阈值原样存储", func(t *testing.T) {
		raw := []byte(`{"text":"hi"}`)

		codec, data := transcript_entity.EncodeBlockData(raw)

		assert.Equal(t, transcript_entity.BlockCodecRaw, codec)
		assert.True(t, bytes.Equal(raw, data), "raw codec 必须原样存储正文")
	})

	t.Run("超阈值且可压缩时压缩存储", func(t *testing.T) {
		raw := []byte(`{"text":"` + strings.Repeat("agentre", 2000) + `"}`)
		require.Greater(t, len(raw), transcript_entity.BlockCompressThreshold)

		codec, data := transcript_entity.EncodeBlockData(raw)

		assert.Equal(t, transcript_entity.BlockCodecDeflate, codec)
		assert.Less(t, len(data), len(raw), "压缩后必须比原文小")

		got, err := transcript_entity.DecodeBlockData(codec, data)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(raw, got), "解压必须逐字节还原")
	})

	t.Run("超阈值但压缩后变大时回落原样存储", func(t *testing.T) {
		raw := make([]byte, transcript_entity.BlockCompressThreshold+1)
		_, err := rand.Read(raw)
		require.NoError(t, err)

		codec, data := transcript_entity.EncodeBlockData(raw)

		assert.Equal(t, transcript_entity.BlockCodecRaw, codec)
		assert.True(t, bytes.Equal(raw, data))
	})

	t.Run("恰好等于阈值不压缩", func(t *testing.T) {
		raw := bytes.Repeat([]byte("a"), transcript_entity.BlockCompressThreshold)

		codec, _ := transcript_entity.EncodeBlockData(raw)

		assert.Equal(t, transcript_entity.BlockCodecRaw, codec)
	})

	t.Run("未知 codec 报错而不是静默返回原始字节", func(t *testing.T) {
		_, err := transcript_entity.DecodeBlockData(99, []byte("x"))
		assert.Error(t, err)
	})
}

// blockPayload 造一段 size 字节左右的 JSON 风格块正文:工具结果里常见的「源码 + 少量随机标识」,
// 可压缩但不是单一重复串。seed 固定,同一组参数永远造出同一段字节。
func blockPayload(size int, seed int64) []byte {
	r := mrand.New(mrand.NewSource(seed))
	words := []string{"func", "return", "err", "nil", "if", "for", "range", "ctx", "session", "message",
		"block", "turn", "agent", "tool_use", "tool_result", "\\n", "\\t", "{", "}", "(", ")", ":=", "=="}
	var b bytes.Buffer
	b.WriteString(`{"type":"tool_result","tool_use_id":"toolu_`)
	fmt.Fprintf(&b, "%016x", r.Uint64())
	b.WriteString(`","content":"`)
	for b.Len() < size-2 {
		if r.Intn(8) == 0 {
			fmt.Fprintf(&b, "id_%08x ", r.Uint32())
			continue
		}
		b.WriteString(words[r.Intn(len(words))])
		b.WriteByte(' ')
	}
	b.WriteString(`"}`)
	return b.Bytes()
}

// freshDeflate 是今天的编码基准:每块一台全新的 DefaultCompression writer。
func freshDeflate(t testing.TB, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	require.NoError(t, err)
	_, err = w.Write(raw)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// TestEncodeBlockData_ByteIdenticalToFreshWriter 钉住落库字节:不论 writer 怎么复用,
// 编出来的字节必须与一台全新的 DefaultCompression writer 逐字节相同 —— 换压缩级别、
// 复用时没清干净上一块的字典状态,都会让这里变红。
func TestEncodeBlockData_ByteIdenticalToFreshWriter(t *testing.T) {
	inputs := map[string][]byte{
		"8KiB":     blockPayload(8<<10, 1),
		"16KiB":    blockPayload(16<<10, 2),
		"64KiB":    blockPayload(64<<10, 3),
		"重复串":      []byte(`{"text":"` + strings.Repeat("agentre", 2000) + `"}`),
		"阈值+1":     bytes.Repeat([]byte("b"), transcript_entity.BlockCompressThreshold+1),
		"再来一次8KiB": blockPayload(8<<10, 1),
	}
	// 同一组输入编两遍:第二遍走的是被上一块用过的 writer。
	for pass := 0; pass < 2; pass++ {
		for name, raw := range inputs {
			codec, data := transcript_entity.EncodeBlockData(raw)
			require.Equal(t, transcript_entity.BlockCodecDeflate, codec, "pass %d %s", pass, name)
			assert.True(t, bytes.Equal(freshDeflate(t, raw), data), "pass %d %s: 字节必须与全新 writer 一致", pass, name)
		}
	}
}

// TestEncodeBlockData_IncompressibleFallsBackToRaw 钉住高熵正文回落原样存储,且交出的就是入参本身。
func TestEncodeBlockData_IncompressibleFallsBackToRaw(t *testing.T) {
	for _, n := range []int{transcript_entity.BlockCompressThreshold + 1, 32 << 10} {
		raw := make([]byte, n)
		_, err := rand.Read(raw)
		require.NoError(t, err)

		codec, data := transcript_entity.EncodeBlockData(raw)

		assert.Equal(t, transcript_entity.BlockCodecRaw, codec)
		assert.True(t, bytes.Equal(raw, data))
	}
}

// TestBlockData_ResultsDoNotAliasEachOther 钉住交出的切片是调用方独占的:后续编解码
// (复用同一份内部缓冲时)不得改写之前交出去的字节。
func TestBlockData_ResultsDoNotAliasEachOther(t *testing.T) {
	a := blockPayload(16<<10, 10)
	b := blockPayload(16<<10, 11)

	codecA, encA := transcript_entity.EncodeBlockData(a)
	snapEncA := append([]byte(nil), encA...)
	decA, err := transcript_entity.DecodeBlockData(codecA, encA)
	require.NoError(t, err)
	snapDecA := append([]byte(nil), decA...)

	codecB, encB := transcript_entity.EncodeBlockData(b)
	decB, err := transcript_entity.DecodeBlockData(codecB, encB)
	require.NoError(t, err)
	require.True(t, bytes.Equal(b, decB))

	assert.True(t, bytes.Equal(snapEncA, encA), "之前交出的压缩字节被后续编码改写")
	assert.True(t, bytes.Equal(snapDecA, decA), "之前交出的解压字节被后续解码改写")
	assert.True(t, bytes.Equal(a, decA))
}

// TestDecodeBlockData_CorruptStreamErrorsAndRecovers 钉住坏流报错,且报错之后的解码照常正确
// (被复用的 reader 不能带着上一次的错误状态)。
func TestDecodeBlockData_CorruptStreamErrorsAndRecovers(t *testing.T) {
	raw := blockPayload(16<<10, 20)
	codec, data := transcript_entity.EncodeBlockData(raw)
	require.Equal(t, transcript_entity.BlockCodecDeflate, codec)

	for i := 0; i < 4; i++ {
		_, err := transcript_entity.DecodeBlockData(transcript_entity.BlockCodecDeflate, data[:len(data)/2])
		assert.Error(t, err, "截断的压缩流必须报错")
		_, err = transcript_entity.DecodeBlockData(transcript_entity.BlockCodecDeflate, []byte{0xff, 0xff, 0xff})
		assert.Error(t, err, "非法的压缩流必须报错")

		got, err := transcript_entity.DecodeBlockData(codec, data)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(raw, got))
	}
}

// TestBlockData_ConcurrentUse 钉住编解码可被并发调用(-race 下跑):每个 goroutine 的结果
// 都与全新 writer 逐字节一致、并能还原自己的正文。
func TestBlockData_ConcurrentUse(t *testing.T) {
	const workers, rounds = 8, 20
	payloads := make([][]byte, workers)
	want := make([][]byte, workers)
	for i := range payloads {
		payloads[i] = blockPayload((8+i*7)<<10, int64(100+i))
		want[i] = freshDeflate(t, payloads[i])
	}

	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				codec, data := transcript_entity.EncodeBlockData(payloads[i])
				if codec != transcript_entity.BlockCodecDeflate || !bytes.Equal(want[i], data) {
					errs <- fmt.Errorf("worker %d round %d: 编码结果不一致", i, r)
					return
				}
				got, err := transcript_entity.DecodeBlockData(codec, data)
				if err != nil || !bytes.Equal(payloads[i], got) {
					errs <- fmt.Errorf("worker %d round %d: 解码结果不一致: %v", i, r, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// allocatedBytes 量 fn 跑 n 次平均每次分配的堆字节数。
func allocatedBytes(n int, fn func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < n; i++ {
		fn()
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / uint64(n)
}

// TestEncodeBlockData_DoesNotAllocateACompressorPerBlock 钉住编码的分配量:一台 deflate
// compressor 本身就有几百 KB(哈希表 + 窗口),逐块新建会让一次 checkpoint 的分配量按块数
// 线性涨。平均每块的分配必须明显少于新建一台 writer 的开销(留了一半的余量:-race 下
// sync.Pool 会随机丢弃 1/4 的归还)。
func TestEncodeBlockData_DoesNotAllocateACompressorPerBlock(t *testing.T) {
	raw := blockPayload(16<<10, 30)
	transcript_entity.EncodeBlockData(raw) // 预热

	fresh := allocatedBytes(20, func() { freshDeflate(t, raw) })
	pooled := allocatedBytes(200, func() { transcript_entity.EncodeBlockData(raw) })

	t.Logf("fresh writer %d B/op, EncodeBlockData %d B/op", fresh, pooled)
	assert.Less(t, pooled, fresh/2, "EncodeBlockData 每块仍在新建 compressor")
}

func BenchmarkEncodeBlockData(b *testing.B) {
	for _, size := range []int{8 << 10, 16 << 10, 64 << 10} {
		raw := blockPayload(size, int64(size))
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			for i := 0; i < b.N; i++ {
				transcript_entity.EncodeBlockData(raw)
			}
		})
	}
}

func BenchmarkDecodeBlockData(b *testing.B) {
	for _, size := range []int{8 << 10, 16 << 10, 64 << 10} {
		codec, data := transcript_entity.EncodeBlockData(blockPayload(size, int64(size)))
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for i := 0; i < b.N; i++ {
				if _, err := transcript_entity.DecodeBlockData(codec, data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestMessageBlockTableName 钉住块表名——迁移 DDL 与实体必须落在同一张表上。
func TestMessageBlockTableName(t *testing.T) {
	assert.Equal(t, "chat_message_blocks", (&transcript_entity.MessageBlock{}).TableName())
}

// TestDiffBlocks 覆盖「按差分落块」的四种形态。
//
// 它存在的理由是一次实测事故:turn 每收到一个 ToolResult 就 checkpoint 一次,而
// checkpoint 走的是「DELETE 全部块 + INSERT 全部块」,于是第 k 次 checkpoint 重写
// 当时已有的全部 k 个块 —— 单条消息 O(N²)。用户库里消息 26382 最终只有 1723 块 /
// 2 MB,却被 checkpoint 了 840 次、重写了 723,550 行 / 910 MB(DELETE 侧),
// WAL 涨到 1.4 GB、无关的单行读被拖到几十秒。
func TestDiffBlocks(t *testing.T) {
	block := func(typ, text string) string {
		return `{"type":"` + typ + `","data":{"text":"` + text + `"}}`
	}
	doc := func(parts ...string) string { return "[" + strings.Join(parts, ",") + "]" }

	t.Run("末尾追加一个块时只产出那一个 upsert", func(t *testing.T) {
		prev := doc(block("text", "a"), block("tool_use", "b"))
		next := doc(block("text", "a"), block("tool_use", "b"), block("tool_result", "c"))

		diff, err := transcript_entity.DiffBlocks(7, prev, next)

		require.NoError(t, err)
		require.Len(t, diff.Upserts, 1, "未变化的块一个都不许重写")
		assert.Equal(t, 2, diff.Upserts[0].Idx)
		assert.Equal(t, "tool_result", diff.Upserts[0].Type)
		assert.EqualValues(t, 7, diff.Upserts[0].MessageID)
		assert.Equal(t, -1, diff.TruncateFrom, "只追加不截断")
	})

	t.Run("中间某块就地改写时只产出那一个 upsert", func(t *testing.T) {
		prev := doc(block("text", "a"), block("subagent_state", "running"))
		next := doc(block("text", "a"), block("subagent_state", "done"))

		diff, err := transcript_entity.DiffBlocks(7, prev, next)

		require.NoError(t, err)
		require.Len(t, diff.Upserts, 1)
		assert.Equal(t, 1, diff.Upserts[0].Idx)
		assert.Equal(t, -1, diff.TruncateFrom)
	})

	t.Run("完全没变化时不产出任何语句", func(t *testing.T) {
		same := doc(block("text", "a"), block("tool_use", "b"))

		diff, err := transcript_entity.DiffBlocks(7, same, same)

		require.NoError(t, err)
		assert.Empty(t, diff.Upserts)
		assert.Equal(t, -1, diff.TruncateFrom)
	})

	t.Run("新版更短时截断掉高位残块", func(t *testing.T) {
		prev := doc(block("text", "a"), block("tool_use", "b"), block("tool_result", "c"))
		next := doc(block("text", "a"))

		diff, err := transcript_entity.DiffBlocks(7, prev, next)

		require.NoError(t, err)
		assert.Empty(t, diff.Upserts, "留下的那块没变,不必重写")
		assert.Equal(t, 1, diff.TruncateFrom, "idx >= 1 的残块必须删掉")
	})

	t.Run("上一版为空(首次 checkpoint)时整份都是 upsert", func(t *testing.T) {
		next := doc(block("text", "a"), block("tool_use", "b"))

		diff, err := transcript_entity.DiffBlocks(7, "[]", next)

		require.NoError(t, err)
		assert.Len(t, diff.Upserts, 2)
		assert.Equal(t, -1, diff.TruncateFrom)
	})

	t.Run("upsert 的正文按阈值编码,与整表落库口径一致", func(t *testing.T) {
		big := strings.Repeat("agentre", 2000)
		next := doc(block("text", big))

		diff, err := transcript_entity.DiffBlocks(7, "[]", next)

		require.NoError(t, err)
		require.Len(t, diff.Upserts, 1)
		assert.Equal(t, transcript_entity.BlockCodecDeflate, diff.Upserts[0].Codec)
	})
}
