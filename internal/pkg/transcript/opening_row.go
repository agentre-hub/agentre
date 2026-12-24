package transcript

import (
	"encoding/json"
	"fmt"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
)

// AppendToUserRow 把另一条送达的消息接到一轮开头的那一行用户消息后面：引擎为排队消息自己开的
// 一轮里，有几条要到它开口之前才报告读走，它们与已经写下的那条是同一次提问。
//
// 是接上新的块，而不是合并进原来那段文字：原来那几块已经作为持久帧发给了对端，改写它们会让同一
// 条消息在对端多出一份。added 是编好的那一行，连同它自己的来源与卡片答案。交回整行正文，以及
// 要落库的新增块行。
func AppendToUserRow(messageID int64, blocksJSON, added string) (string, []*transcript_entity.MessageBlock, error) {
	var stored, more []blocks.StoredBlock
	if err := json.Unmarshal([]byte(blocksJSON), &stored); err != nil {
		return "", nil, fmt.Errorf("decode opening user message: %w", err)
	}
	if err := json.Unmarshal([]byte(added), &more); err != nil {
		return "", nil, fmt.Errorf("decode delivered message: %w", err)
	}
	rows := make([]*transcript_entity.MessageBlock, 0, len(more))
	for i, block := range more {
		rows = append(rows, transcript_entity.BlockRow(messageID, len(stored)+i, block))
	}
	joined, err := json.Marshal(append(stored, more...))
	if err != nil {
		return "", nil, fmt.Errorf("encode opening user message: %w", err)
	}
	return string(joined), rows, nil
}
