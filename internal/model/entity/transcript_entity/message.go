// Package transcript_entity 维护转录（消息 + 块）的充血实体：块拆分、CheckpointBlocks
// 差分、正文编解码。两个宿主（桌面端 / agentred）各自一个 SQLite 库，共用同一份实体与
// 仓储代码（决策 8）；会话行不在这里，仍归各宿主自己的域（桌面端见 chat_entity）。
package transcript_entity

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// MessageTextMaxBytes — defensive ceiling on a single user message body.
// 字节而非 rune 是兜底，token 上限由 provider 自己再算；这里只防异常的
// 超大 blob（整个多 MB 文件误粘）撑爆 DB / UI。256 KiB ≈ 8.7 万汉字，
// 足够粘贴大段日志 / 文件。
const MessageTextMaxBytes = 256 * 1024

var allowedMessageRoles = map[string]struct{}{
	"user":      {},
	"assistant": {},
}

// Message is a single chat message (user or assistant).
type Message struct {
	ID        int64 `gorm:"column:id;primaryKey;autoIncrement"`
	SessionID int64 `gorm:"column:session_id;type:bigint;not null;default:0"`
	// DeviceFingerprint 空串 = 本地；非空 = 执行这条消息那台机器的规范设备指纹
	// （与会话行 exec_device_fingerprint 同一套词汇）。给 chat 历史保留"这条消息当时跑在哪台机器"。
	DeviceFingerprint devicefp.Carrier `gorm:"column:device_fingerprint;type:text;not null;default:''"`
	Role              string           `gorm:"column:role;type:text;not null"`
	// BlocksJSON 是消息正文的内存形态(StoredBlock 数组的 JSON)。它**不是一列**:
	// 正文按「一块一行」存在 chat_message_blocks,由仓储在读时重组、写时拆解,
	// 使服务层照旧只与 GetBlocks() / SetBlocks() 打交道。
	BlocksJSON          string `gorm:"-"`
	Model               string `gorm:"column:model;type:text;not null;default:''"`
	PromptTokens        int    `gorm:"column:prompt_tokens;type:int;not null;default:0"`
	CompletionTokens    int    `gorm:"column:completion_tokens;type:int;not null;default:0"`
	CachedTokens        int    `gorm:"column:cached_tokens;type:int;not null;default:0"`
	CacheCreationTokens int    `gorm:"column:cache_creation_tokens;type:int;not null;default:0"`
	ReasoningTokens     int    `gorm:"column:reasoning_tokens;type:int;not null;default:0"`
	// TotalInputTokens runtime translator 按 family 聚合的本次 API call 输入大小;
	// Anthropic = prompt+cached+cacheCreation;OpenAI = prompt(cached 是 prompt 子集)。
	// 替代前端"自行家族判断"硬编码;chat_svc UsageUpdate handler 直接写。
	TotalInputTokens int     `gorm:"column:total_input_tokens;type:int;not null;default:0"`
	DurationMs       int     `gorm:"column:duration_ms;type:int;not null;default:0"`
	FirstTokenMs     int     `gorm:"column:first_token_ms;type:int;not null;default:0"`
	TokensPerSec     float64 `gorm:"column:tokens_per_sec;type:real;not null;default:0"`
	ForkAnchor       string  `gorm:"column:fork_anchor;type:text;not null;default:''"`
	ErrorText        string  `gorm:"column:error_text;type:text;not null;default:''"`
	// TurnTrigger 这条 assistant 消息所属的那一轮是被什么起的:空串 = 用户发起;
	// 其余取值即 agentruntime.AutonomousTurn.Trigger ——
	// "background_task"(后台任务完成续轮)、"catchup"(断线补齐重放)、"external"
	// (子进程被 agentre 之外的东西叫醒、自己起的一轮)。
	//
	// 为什么不能由结构推出来:前端判「非用户发起」看的是这条 assistant 前面有没有
	// user 消息,那判得出**有没有**、判不出**为什么**,而不同来源要给用户看不同的
	// 交代(sess-3797)。
	TurnTrigger string `gorm:"column:turn_trigger;type:text;not null;default:''"`
	Seq         int    `gorm:"column:seq;type:int;not null;default:0"`
	Createtime  int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime  int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`

	// decoded 是 decodedFor 那份正文已经解好的块数组,省掉 GetBlocks 对整份正文的再解析。
	// 只在 BlocksJSON 仍是 decodedFor 那个字符串时才作数(见 decodedBlocks)。
	decoded    []blocks.StoredBlock
	decodedFor string
}

func (*Message) TableName() string { return "chat_messages" }

func (m *Message) Check(ctx context.Context) error {
	if m == nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if m.SessionID <= 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, ok := allowedMessageRoles[m.Role]; !ok {
		return i18n.NewError(ctx, code.ChatInvalidRole)
	}
	if m.BlocksJSON == "" {
		return i18n.NewError(ctx, code.ChatBlocksMalformed)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(m.BlocksJSON), &raw); err != nil {
		return i18n.NewError(ctx, code.ChatBlocksMalformed)
	}
	return nil
}

// GetBlocks decodes blocks_json through the cago/agents block registry.
//
// 每次都经注册表交出全新的块:调用方会改它拿到的块,所以缓存只到 StoredBlock 这一层。
// 正文仍是仓储填进来(或 SetBlocks 写进来)的那一份时,直接用附带的解码,不再整份解析。
func (m *Message) GetBlocks() ([]blocks.ContentBlock, error) {
	if m == nil || m.BlocksJSON == "" {
		return nil, nil
	}
	stored, ok := m.decodedBlocks()
	if !ok {
		if err := json.Unmarshal([]byte(m.BlocksJSON), &stored); err != nil {
			return nil, err
		}
	}
	return blocks.DecodeAll(stored)
}

// FillBlocksFromRows 用块行重组出正文(与 JoinBlocks 逐字节相同),并把重组时已经解好的
// 块数组附在实体上,省掉 GetBlocks 对整份正文的再解析。出错时实体不变。
func (m *Message) FillBlocksFromRows(rows []*MessageBlock) error {
	stored, body, err := joinStoredBlocks(rows)
	if err != nil {
		return err
	}
	m.BlocksJSON = body
	m.decoded, m.decodedFor = stored, body
	return nil
}

// decodedBlocks 交出附带的解码,只在 BlocksJSON 仍是它对应的那个字符串时作数。
//
// BlocksJSON 是公开字段,到处被直接赋值(checkpoint、编辑、分叉、`single := *msg` 拷贝),
// 所以守卫比的是字符串本身而不是某个「脏」标记,没有哪次赋值能绕过它:长度不同立刻判否;
// 长度相同时 runtime 的 memequal 先比数据指针,同一个串(填进来后没动过)常数时间命中,
// 换成别的串才逐字节比、不同就回落解析。值拷贝带着缓存走也一样安全。
//
// 附带的 Data 是块行里的原始字节,BlocksJSON 里同一块是它经 json.Marshal 压缩、转义后的
// 形态;两者解出的块相同 —— 注册表里每个工厂都把 Data json.Unmarshal 进类型化结构体。
// 附带的块数组只读:DecodeAll 与各工厂都不改 Data。
func (m *Message) decodedBlocks() ([]blocks.StoredBlock, bool) {
	if m.decodedFor == "" || m.BlocksJSON != m.decodedFor {
		return nil, false
	}
	return m.decoded, true
}

// SetBlocks encodes through the registry and stores as blocks_json.
func (m *Message) SetBlocks(bs []blocks.ContentBlock) error {
	stored, err := blocks.EncodeAll(bs)
	if err != nil {
		return err
	}
	buf, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	m.BlocksJSON = string(buf)
	// stored 的每块 Data 就是 json.Marshal 的产物,与 buf 里那一段逐字节相同。
	m.decoded, m.decodedFor = stored, m.BlocksJSON
	return nil
}
