package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// FrameKey 定位一个持久帧在转录里的位置：它由哪条消息的哪个块的第几帧投影而来。
//
// BlockIdx = MessageDerivedBlockIdx 表示消息级派生帧（UsageUpdate / ErrorEvent /
// Done）；Ordinal 是该块（或该消息尾部）投影出的第几帧，一个块投影出不止一帧时它
// 才非零。
//
// 这三格合起来是**内容的身份**：它不随「这是转录里的第几帧」漂移，所以原地修补往
// 中间插入一帧时，后面那些帧的身份、进而它们的编号都不变。
type FrameKey struct {
	MessageID int64
	BlockIdx  int
	Ordinal   int
}

// MessageDerivedBlockIdx 是消息级派生帧的块下标 —— 它们不属于任何块。
const MessageDerivedBlockIdx = -1

// KeyedFrame 是一个持久帧连同它在转录里的位置与内容指纹。
type KeyedFrame struct {
	Key   FrameKey
	Frame wire.EventFrame
	// BlockType 是产生这一帧的块类型；消息级派生帧留空。轮内 checkpoint 靠它认出
	// 结尾那些**还会继续长**的正文块。
	BlockType string
	// Fingerprint 是帧内容的指纹。同一个位置指纹变了 = 这个块被原地修补过，修补后
	// 的那一帧要取一个新的末尾号（规格 2026-09-05「帧编号」）。
	Fingerprint string
	Createtime  int64
}

// ProjectKeyedMessage 把一条消息摊成带位置的持久帧。
//
// 位置不是本函数自己数出来的：它把每个块**单独**装进一条同角色的消息交给
// ProjectMessages，于是「这一帧来自哪个块、是该块投影出的第几帧」由投影器自己说了
// 算 —— 因此这里不持有第二份「块 → 帧」的分派表。
//
// 两个宿主（桌面端 chat_svc 的对端发布 / agentred 的补齐读侧）共用这一份：位置与
// 编号挂靠是「同一份内容在宿主重启前后是同一个 seq」的全部依据，复制一份就等于让
// 两台机器对同一段转录给出两套编号（规格「复用边界」的判据）。
func ProjectKeyedMessage(conversationID string, msg *transcript_entity.Message) ([]KeyedFrame, error) {
	if msg == nil {
		return nil, nil
	}
	raw, err := splitMessageBlocks(msg)
	if err != nil {
		return nil, err
	}
	// 目录记录与它所属的工具块是同一条消息里的两块,而下面每个块是单独投影的 ——
	// 先扫整条消息,再把目录补到单块投影出的工具帧上。
	stored := make([]cagoblocks.StoredBlock, len(raw))
	for idx, block := range raw {
		if err := json.Unmarshal(block, &stored[idx]); err != nil {
			return nil, fmt.Errorf("message %d block %d: %w", msg.ID, idx, err)
		}
	}
	toolCwds, err := toolCwdsOf(msg, stored)
	if err != nil {
		return nil, err
	}
	startsAt := startingImage(msg, len(stored), storedTypeAt(stored))
	out := make([]KeyedFrame, 0, len(raw)+1)
	for idx, block := range raw {
		frames, createtimes, err := projectSingleBlock(conversationID, msg, block)
		if err != nil {
			return nil, err
		}
		for ordinal := range frames {
			frames[ordinal].Event = withStartsMessage(withToolCwd(frames[ordinal].Event, toolCwds), idx == startsAt)
			out = append(out, KeyedFrame{
				Key:         FrameKey{MessageID: msg.ID, BlockIdx: idx, Ordinal: ordinal},
				Frame:       frames[ordinal],
				BlockType:   stored[idx].Type,
				Fingerprint: FrameFingerprint(frames[ordinal]),
				Createtime:  createtimes[ordinal],
			})
		}
	}
	derived, err := projectMessageDerived(conversationID, msg)
	if err != nil {
		return nil, err
	}
	return append(out, derived...), nil
}

// splitMessageBlocks 把正文切成逐块的原始字节(整条消息唯一的一次整份解析)。
func splitMessageBlocks(msg *transcript_entity.Message) ([]json.RawMessage, error) {
	blocksJSON := msg.BlocksJSON
	if blocksJSON == "" {
		blocksJSON = "[]"
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(blocksJSON), &raw); err != nil {
		return nil, fmt.Errorf("message %d blocks: %w", msg.ID, err)
	}
	return raw, nil
}

// projectSingleBlock 把消息里的一个块**单独**装进一条同角色的消息交给 ProjectMessages,
// 交回它投影出的帧(还没补目录、没标消息开头)与各帧的时刻。
//
// 单块投影读到的正文之外的输入只有 conversationID 与消息的 Role / Createtime:派生那几格
// 先清掉,尾部的 Done 再砍掉。keyedMemo 的作用域正是按这几格划的 —— 改这里读的东西,
// 要一并改 memoScope(keyed_memo_test.go 逐格枚举消息字段对照参照,漏了会红)。
func projectSingleBlock(conversationID string, msg *transcript_entity.Message, block json.RawMessage) ([]wire.EventFrame, []int64, error) {
	single := *msg
	single.BlocksJSON = "[" + string(block) + "]"
	clearMessageDerivedFields(&single)
	frames, createtimes, err := ProjectMessages(conversationID, []*transcript_entity.Message{&single})
	if err != nil {
		return nil, nil, err
	}
	// 清空派生那几格之后,单块消息的尾巴是固定的:assistant 恒剩一帧 Done,user 没有。
	n := len(frames) - messageDerivedFrameCount(&single)
	return frames[:n], createtimes[:n], nil
}

// projectMessageDerived 投影消息级派生帧:同一条消息去掉全部块之后剩下的就是它们,顺序仍由
// 投影器决定。
func projectMessageDerived(conversationID string, msg *transcript_entity.Message) ([]KeyedFrame, error) {
	derived := *msg
	derived.BlocksJSON = "[]"
	frames, createtimes, err := ProjectMessages(conversationID, []*transcript_entity.Message{&derived})
	if err != nil {
		return nil, err
	}
	out := make([]KeyedFrame, 0, len(frames))
	for ordinal := range frames {
		out = append(out, KeyedFrame{
			Key:         FrameKey{MessageID: msg.ID, BlockIdx: MessageDerivedBlockIdx, Ordinal: ordinal},
			Frame:       frames[ordinal],
			Fingerprint: FrameFingerprint(frames[ordinal]),
			Createtime:  createtimes[ordinal],
		})
	}
	return out, nil
}

// Project 是 ProjectKeyedMessage 的记忆版,结果与它逐格相同(位置、块类型、帧、指纹、时刻)。
//
// 轮内每个 ToolResult 都要 checkpoint 并发布一次,而每次都把整条消息重新摊开 —— 每块再
// 解析一遍、每帧再编码一遍算指纹 —— 一轮就是 O(N²)(实测一条消息 1723 块 / 2 MB、
// checkpoint 840 次)。这里记住上一次投影的那条消息每个块投影出的帧:字节没变的块原样
// 复用,只有新增 / 被原地修补的块重新投影。
//
// 工具帧的内容不只取决于自己的块:withToolCwd 会把同一条消息里**别处**那块目录记录盖到
// 它上面。所以复用的帧每次都按当前整条消息的目录记录复查一遍它该带的目录,变了就重盖、
// 重算指纹 —— 只按「哪些块变了」复用会漏掉这些帧。
//
// 记忆只跨一条消息:换了消息(或对话、角色、时刻)就从头来过。桌面端的 publisher 跟会话
// 同寿,记全部消息会让它随转录一起长。
//
// 与 Pending / Commit 一样不自带锁:同一只 publisher 上的 Project 由调用方串行化(桌面端
// publication.publishMu,agentred 一轮的 turnTranscript.mu)。
func (p *FramePublisher) Project(conversationID string, msg *transcript_entity.Message) ([]KeyedFrame, error) {
	if p == nil {
		return ProjectKeyedMessage(conversationID, msg)
	}
	return p.memo.project(conversationID, msg)
}

// keyedMemo 是 FramePublisher.Project 的记忆:上一条投影过的消息里每个块投影出的帧。
type keyedMemo struct {
	scope  memoScope
	blocks []memoBlock
	// projectedBlocks 数真正重新投影过的块,只给测试看复用是否成立。
	projectedBlocks int
}

// memoScope 是单块投影在块字节之外读到的全部输入(见 projectSingleBlock)。任何一格变了,
// 记下的帧就都不作数。
type memoScope struct {
	valid          bool
	conversationID string
	messageID      int64
	role           string
	createtime     int64
}

type memoBlock struct {
	// raw 是这一块的原始字节:逐字节相同才复用。
	raw       string
	blockType string
	// cwd 是这一块作为目录记录的内容;不是目录记录(或不是 assistant 消息)时为 nil。
	cwd    *transcriptblocks.ToolCwdBlock
	frames []memoFrame
}

type memoFrame struct {
	// base 是单块投影出的、还没补目录的帧。
	base       wire.EventFrame
	createtime int64
	// stamped / cwd / starts 是 frame 上一次按整条消息补上的结果;ready 为假时 frame 还没算过。
	ready       bool
	stamped     bool
	cwd         string
	starts      bool
	frame       wire.EventFrame
	fingerprint string
}

func (m *keyedMemo) project(conversationID string, msg *transcript_entity.Message) ([]KeyedFrame, error) {
	if msg == nil {
		return nil, nil
	}
	scope := memoScope{valid: true, conversationID: conversationID, messageID: msg.ID, role: msg.Role, createtime: msg.Createtime}
	if scope != m.scope {
		m.scope, m.blocks = scope, nil
	}
	out, err := m.projectInScope(conversationID, msg)
	if err != nil {
		// 坏正文不进记忆,错误交给参照实现报 —— 与它逐字相同。
		m.scope, m.blocks = memoScope{}, nil
		return ProjectKeyedMessage(conversationID, msg)
	}
	return out, nil
}

func (m *keyedMemo) projectInScope(conversationID string, msg *transcript_entity.Message) ([]KeyedFrame, error) {
	raw, err := splitMessageBlocks(msg)
	if err != nil {
		return nil, err
	}
	if len(raw) < len(m.blocks) {
		clear(m.blocks[len(raw):])
		m.blocks = m.blocks[:len(raw)]
	}
	for idx, block := range raw {
		if idx < len(m.blocks) && m.blocks[idx].raw == string(block) {
			continue
		}
		entry, err := m.projectBlock(conversationID, msg, block)
		if err != nil {
			return nil, err
		}
		if idx < len(m.blocks) {
			m.blocks[idx] = entry
		} else {
			m.blocks = append(m.blocks, entry)
		}
	}
	// 与 toolCwdsOf 同一口径:按块序扫,同一个调用的后一条记录盖掉前一条。
	var toolCwds map[string]transcriptblocks.ToolCwdBlock
	for idx := range m.blocks {
		if rec := m.blocks[idx].cwd; rec != nil {
			if toolCwds == nil {
				toolCwds = map[string]transcriptblocks.ToolCwdBlock{}
			}
			toolCwds[rec.ToolCallID] = *rec
		}
	}
	startsAt := startingImage(msg, len(m.blocks), func(i int) string { return m.blocks[i].blockType })
	out := make([]KeyedFrame, 0, len(raw)+1)
	for idx := range m.blocks {
		entry := &m.blocks[idx]
		starts := idx == startsAt
		for ordinal := range entry.frames {
			frame := &entry.frames[ordinal]
			cwd, stamped := stampedToolCwd(frame.base.Event, toolCwds)
			if !frame.ready || cwd != frame.cwd || stamped != frame.stamped || starts != frame.starts {
				frame.frame = frame.base
				frame.frame.Event = withStartsMessage(withToolCwd(frame.base.Event, toolCwds), starts)
				frame.fingerprint = FrameFingerprint(frame.frame)
				frame.ready, frame.cwd, frame.stamped, frame.starts = true, cwd, stamped, starts
			}
			out = append(out, KeyedFrame{
				Key:         FrameKey{MessageID: msg.ID, BlockIdx: idx, Ordinal: ordinal},
				Frame:       frame.frame,
				BlockType:   entry.blockType,
				Fingerprint: frame.fingerprint,
				Createtime:  frame.createtime,
			})
		}
	}
	derived, err := projectMessageDerived(conversationID, msg)
	if err != nil {
		return nil, err
	}
	return append(out, derived...), nil
}

func (m *keyedMemo) projectBlock(conversationID string, msg *transcript_entity.Message, block json.RawMessage) (memoBlock, error) {
	var stored cagoblocks.StoredBlock
	if err := json.Unmarshal(block, &stored); err != nil {
		return memoBlock{}, err
	}
	rec, err := toolCwdRecordOf(msg, stored)
	if err != nil {
		return memoBlock{}, err
	}
	frames, createtimes, err := projectSingleBlock(conversationID, msg, block)
	if err != nil {
		return memoBlock{}, err
	}
	m.projectedBlocks++
	entry := memoBlock{raw: string(block), blockType: stored.Type, cwd: rec, frames: make([]memoFrame, len(frames))}
	for ordinal := range frames {
		entry.frames[ordinal] = memoFrame{base: frames[ordinal], createtime: createtimes[ordinal]}
	}
	return entry, nil
}

// ProjectKeyedMessages 把整条转录摊成带位置的持久帧,顺序与 ProjectMessages 一致
// (按消息 seq,稳定)。
func ProjectKeyedMessages(conversationID string, messages []*transcript_entity.Message) ([]KeyedFrame, error) {
	sorted := append([]*transcript_entity.Message(nil), messages...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i] == nil {
			return false
		}
		if sorted[j] == nil {
			return true
		}
		return sorted[i].Seq < sorted[j].Seq
	})
	out := make([]KeyedFrame, 0, len(sorted))
	for _, message := range sorted {
		if message == nil {
			continue
		}
		frames, err := ProjectKeyedMessage(conversationID, message)
		if err != nil {
			return nil, err
		}
		out = append(out, frames...)
	}
	return out, nil
}

// clearMessageDerivedFields 清掉「消息级派生帧」读的那几格,只留 Done 那一帧。
func clearMessageDerivedFields(m *transcript_entity.Message) {
	m.PromptTokens, m.CompletionTokens, m.CachedTokens = 0, 0, 0
	m.CacheCreationTokens, m.ReasoningTokens, m.TotalInputTokens = 0, 0, 0
	m.ErrorText = ""
}

// messageDerivedFrameCount 是被 clearMessageDerivedFields 清空后的消息尾部帧数。
func messageDerivedFrameCount(m *transcript_entity.Message) int {
	if m.Role == "assistant" {
		return 1 // Done
	}
	return 0
}

// FrameFingerprint 是一帧内容的指纹。编不出来时交回空串,调用方把它当作「与任何东西
// 都不同」—— 宁可多发一帧,也不要把一次真实的原地修补当成没变过。
func FrameFingerprint(frame wire.EventFrame) string {
	payload, err := json.Marshal(frame.Event)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
