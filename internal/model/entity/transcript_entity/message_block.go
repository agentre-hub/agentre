package transcript_entity

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"

	"github.com/cago-frame/agents/agent/blocks"
)

// BlockCompressThreshold 是块正文的压缩阈值(字节)。低于等于它的正文原样存储。
//
// 4 KiB 来自实测:该阈值覆盖 74.7% 的字节而只需处理 10.4% 的块。全量压缩对均值
// 660 字节的小块收益有限,64 KiB 只覆盖 26.2% 的字节。
const BlockCompressThreshold = 4 * 1024

// 块正文的编码方式。codec 列存的就是这些取值。
const (
	// BlockCodecRaw 正文原样存储(未超阈值,或压缩后反而变大)。
	BlockCodecRaw = 0
	// BlockCodecDeflate 正文以 RFC 1951 deflate 流存储。
	BlockCodecDeflate = 1
)

// MessageBlock 是消息正文数组里的一个块,一块一行。
//
// (message_id, idx) 是自然键(唯一索引,不是主键):idx 是块在原数组中的下标,决定重组顺序。块集合与宿主
// 消息同生共死 —— 消息被物理删除时块行随之删除,任何时刻不允许存在没有宿主消息的块行。
//
// ToolCallID 是定位键,由仓储按块类型填充(subagent_state 填它的 parent_tool_call_id,
// 工具类块填它自身或它所应答的工具调用 id,其余类型留空);空值不进索引。
type MessageBlock struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	MessageID  int64  `gorm:"column:message_id;type:bigint;not null"`
	Idx        int    `gorm:"column:idx;type:int;not null"`
	Type       string `gorm:"column:type;type:text;not null;default:''"`
	ToolCallID string `gorm:"column:tool_call_id;type:text;not null;default:''"`
	Codec      int    `gorm:"column:codec;type:int;not null;default:0"`
	Data       []byte `gorm:"column:data;type:blob;not null"`
}

// TableName 绑定表名。
func (*MessageBlock) TableName() string { return "chat_message_blocks" }

// EncodeBlockData 把块正文编码成落库形态,返回 codec 与要写进 data 列的字节。
//
// 超过阈值时压缩;未超过、或压缩后反而变大时原样存储(压缩不是无条件更省 —— 已经是
// 高熵内容的块压完会变大)。调用方永远只需把返回的两个值原样落库。
func EncodeBlockData(raw []byte) (int, []byte) {
	if len(raw) <= BlockCompressThreshold {
		return BlockCodecRaw, raw
	}
	var buf bytes.Buffer
	d := deflaters.Get().(*deflater)
	d.sink.out = &buf
	d.w.Reset(&d.sink)
	_, werr := d.w.Write(raw)
	cerr := d.w.Close()
	d.sink.out = nil
	deflaters.Put(d)
	if werr != nil || cerr != nil {
		return BlockCodecRaw, raw
	}
	if buf.Len() >= len(raw) {
		return BlockCodecRaw, raw
	}
	return BlockCodecDeflate, buf.Bytes()
}

// DecodeBlockData 是 EncodeBlockData 的逆运算:按 codec 还原块正文。
// 未知 codec 报错而不是把字节原样交出去 —— 静默返回压缩流会让上层拿到无法解析的正文。
func DecodeBlockData(codec int, data []byte) ([]byte, error) {
	switch codec {
	case BlockCodecRaw:
		return data, nil
	case BlockCodecDeflate:
		i := inflaters.Get().(*inflater)
		i.src.Reset(data)
		_ = i.r.(flate.Resetter).Reset(&i.src, nil) // 无预置字典时 Reset 恒返回 nil
		out, err := io.ReadAll(i.r)
		i.src.Reset(nil)
		inflaters.Put(i)
		if err != nil {
			return nil, fmt.Errorf("decode message block: %w", err)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown message block codec %d", codec)
	}
}

// deflater 是可复用的 DefaultCompression 压缩器。一台 compressor 自带几百 KB 的哈希表与窗口,
// 逐块新建会让一次 checkpoint 的分配量随块数线性增长,所以经 deflaters 复用。
//
// 压缩器只经 sink 往外写:sink.out 在一次编码期间指向调用方自己的 buffer,用完即置空,
// 池里的压缩器既不持有、也不共享任何交出去的字节。Reset 会清空上一块的全部状态,
// 复用编出的字节与全新 writer 逐字节相同。
type deflater struct {
	w    *flate.Writer
	sink bufferSink
}

// bufferSink 把压缩器的输出转发到当前这次编码的 buffer。
type bufferSink struct{ out *bytes.Buffer }

func (s *bufferSink) Write(p []byte) (int, error) { return s.out.Write(p) }

var deflaters = sync.Pool{New: func() any {
	d := &deflater{}
	// DefaultCompression 是合法级别,NewWriter 不会报错。
	d.w, _ = flate.NewWriter(&d.sink, flate.DefaultCompression)
	return d
}}

// inflater 是可复用的解压器。src 在一次解码期间指向调用方的 data,用完即置空;
// io.ReadAll 交出的是新分配的切片,不与池里的窗口共享内存。
type inflater struct {
	r   io.ReadCloser
	src bytes.Reader
}

var inflaters = sync.Pool{New: func() any {
	i := &inflater{}
	i.r = flate.NewReader(&i.src)
	return i
}}

// 定位键取法不同的三种块类型。
const (
	// BlockTypeSubagentState 是后台子代理的状态卡,定位键取它的 parent_tool_call_id。
	BlockTypeSubagentState = "subagent_state"
	blockTypeToolUse       = "tool_use"
	blockTypeToolResult    = "tool_result"
)

// blockLocatorProbe 只解出定位键涉及的几个字段;块的其余字段原样留在 data 里。
type blockLocatorProbe struct {
	ID string `json:"id"`
	// ToolUseID 是**工具结果块自己的载荷键** tool_use_id(它应答的那次调用),与下面
	// 那个 tool_call_id 是两个不同的载荷字段,不是同一个名字的两种写法。载荷键不在
	// 本轮改名范围内(决策 21)。
	ToolUseID        string `json:"tool_use_id"`
	ToolCallID       string `json:"tool_call_id"`
	ParentToolCallID string `json:"parent_tool_call_id"`
}

// blockToolCallID 按块类型推出定位键:subagent_state 用它的 parent_tool_call_id,
// 工具调用用它自身的 id,工具结果用它所应答的 tool_use_id,其余类型看有没有
// tool_call_id 字段(审批 / 嵌套工具这类块有),都没有就留空。
//
// 正文不是 JSON 对象时留空:定位键只是索引,取不到不影响正文照常存储。
func blockToolCallID(typ string, data []byte) string {
	var probe blockLocatorProbe
	if err := json.Unmarshal(data, &probe); err != nil {
		return ""
	}
	switch typ {
	case BlockTypeSubagentState:
		return probe.ParentToolCallID
	case blockTypeToolUse:
		return probe.ID
	case blockTypeToolResult:
		return probe.ToolUseID
	default:
		return probe.ToolCallID
	}
}

// SplitBlocksJSON 把一条消息的正文拆成块行:idx 就是块在数组里的下标,
// data 按阈值压缩存储。
func SplitBlocksJSON(messageID int64, blocksJSON string) ([]*MessageBlock, error) {
	if blocksJSON == "" {
		return nil, nil
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return nil, err
	}
	rows := make([]*MessageBlock, 0, len(stored))
	for i := range stored {
		rows = append(rows, BlockRow(messageID, i, stored[i]))
	}
	return rows, nil
}

// BlockRow 把正文数组第 idx 个块编成它的块行:type 原样、定位键按块类型推出、data 按
// 阈值压缩。SplitBlocksJSON / DiffBlocks 与增量 checkpoint 都经它编行,同一个块永远编出
// 同一行。
func BlockRow(messageID int64, idx int, sb blocks.StoredBlock) *MessageBlock {
	codec, data := EncodeBlockData(sb.Data)
	return &MessageBlock{
		MessageID:  messageID,
		Idx:        idx,
		Type:       sb.Type,
		ToolCallID: blockToolCallID(sb.Type, sb.Data),
		Codec:      codec,
		Data:       data,
	}
}

// JoinBlocks 把块行按 idx 升序重组成正文 —— 与拆解前逐块字节等价。
func JoinBlocks(rows []*MessageBlock) (string, error) {
	_, body, err := joinStoredBlocks(rows)
	return body, err
}

// joinStoredBlocks 是 JoinBlocks 的实现,同时交出重组途中解好的块数组(Message.FillBlocksFromRows
// 把它附在实体上)。
func joinStoredBlocks(rows []*MessageBlock) ([]blocks.StoredBlock, string, error) {
	if len(rows) == 0 {
		return nil, "[]", nil
	}
	sorted := make([]*MessageBlock, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Idx < sorted[j].Idx })

	stored := make([]blocks.StoredBlock, 0, len(sorted))
	for _, row := range sorted {
		data, err := DecodeBlockData(row.Codec, row.Data)
		if err != nil {
			return nil, "", err
		}
		stored = append(stored, blocks.StoredBlock{Type: row.Type, Data: data})
	}
	buf, err := json.Marshal(stored)
	if err != nil {
		return nil, "", err
	}
	return stored, string(buf), nil
}

// BlockDiff 是「把一条消息的正文从上一版推到新版」所需的最小写集合。
//
// Upserts 是内容真的变了(或新增)的块行,按 (message_id, idx) 覆写;
// TruncateFrom >= 0 表示新版更短,idx >= TruncateFrom 的残块要删掉,-1 表示不必截断。
type BlockDiff struct {
	Upserts      []*MessageBlock
	TruncateFrom int
}

// DiffBlocks 算出从 prev 推到 next 的最小写集合。
//
// 存在的理由是写放大:turn 里每个 ToolResult 都会 checkpoint 一次,而整表替换
// (replaceBlocks)让第 k 次 checkpoint 重写当时已有的全部 k 个块 —— 单条消息 O(N²)。
// 相邻两次 checkpoint 之间通常只有末尾几个块变化,按差分写就把每次 checkpoint 从
// O(N) 降到 O(变化量)。
//
// 比较用的是**解码后**的正文(Type + 原始字节),不是落库形态:一来避免为了比较把
// 每个未变化的块都重新 deflate 一遍(那正是要省掉的开销),二来编码是纯函数,
// 逐字节相等的正文必然编出逐字节相等的行。
func DiffBlocks(messageID int64, prev, next string) (BlockDiff, error) {
	prevBlocks, err := decodeStoredBlocks(prev)
	if err != nil {
		return BlockDiff{}, err
	}
	nextBlocks, err := decodeStoredBlocks(next)
	if err != nil {
		return BlockDiff{}, err
	}
	diff := BlockDiff{TruncateFrom: -1}
	for i := range nextBlocks {
		if i < len(prevBlocks) && sameStoredBlock(prevBlocks[i], nextBlocks[i]) {
			continue
		}
		diff.Upserts = append(diff.Upserts, BlockRow(messageID, i, nextBlocks[i]))
	}
	if len(nextBlocks) < len(prevBlocks) {
		diff.TruncateFrom = len(nextBlocks)
	}
	return diff, nil
}

// decodeStoredBlocks 把正文 JSON 解成块数组;空串按空数组处理(消息刚建时就是这样)。
func decodeStoredBlocks(blocksJSON string) ([]blocks.StoredBlock, error) {
	if blocksJSON == "" {
		return nil, nil
	}
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return nil, err
	}
	return stored, nil
}

func sameStoredBlock(a, b blocks.StoredBlock) bool {
	return a.Type == b.Type && bytes.Equal(a.Data, b.Data)
}
