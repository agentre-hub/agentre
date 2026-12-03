package transcript_repo

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
)

// insertBlocks 写入一条消息的全部块行。空块集合不产生任何语句。
func insertBlocks(ctx context.Context, messageID int64, blocksJSON string) error {
	rows, err := transcript_entity.SplitBlocksJSON(messageID, blocksJSON)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return db.Ctx(ctx).Create(&rows).Error
}

// replaceBlocks 用新正文整体替换一条消息的块行 —— 先清旧行再写新行,避免上一版
// 更长的正文在高位 idx 上留下残块。
func replaceBlocks(ctx context.Context, messageID int64, blocksJSON string) error {
	if err := db.Ctx(ctx).
		Exec("DELETE FROM `chat_message_blocks` WHERE message_id = ?", messageID).Error; err != nil {
		return err
	}
	return insertBlocks(ctx, messageID, blocksJSON)
}

// syncBlocks 把一条消息的块行按差分推到新版正文:变化的块 upsert,新版更短时截断残块。
//
// 与 replaceBlocks 的关系是「同一件事的两种代价」。replaceBlocks 无条件重写整份正文,
// 用在一轮一次的收尾上代价可以接受;而轮内每个 ToolResult 之后都要 checkpoint 一次,
// 那里整表替换就是 O(N²) —— 第 k 次 checkpoint 重写当时已有的全部 k 个块。实测用户库
// 里一条最终 1723 块 / 2 MB 的消息被 checkpoint 840 次,DELETE 侧就重写了 723,550 行 /
// 910 MB,WAL 因此涨到 1.4 GB、无关的单行读被拖到几十秒。
//
// upsert 走 (message_id, idx) 唯一索引:同一条语句既覆盖「就地改写」也覆盖「末尾新增」,
// 不必先查再分流。
func syncBlocks(ctx context.Context, messageID int64, prev, next string) error {
	diff, err := transcript_entity.DiffBlocks(messageID, prev, next)
	if err != nil {
		return err
	}
	return writeBlockRows(ctx, messageID, diff.Upserts, diff.TruncateFrom)
}

// writeBlockRows 是差分写的落库半边:truncateFrom >= 0 时先删 idx >= truncateFrom 的残块,
// 再把 rows 按 (message_id, idx) upsert。syncBlocks(自己算差分)与 UpsertBlocks(调用方
// 交来差分)共用它,两条路径写出的语句一致。
func writeBlockRows(ctx context.Context, messageID int64, rows []*transcript_entity.MessageBlock, truncateFrom int) error {
	if truncateFrom >= 0 {
		if err := db.Ctx(ctx).Exec(
			"DELETE FROM `chat_message_blocks` WHERE message_id = ? AND idx >= ?",
			messageID, truncateFrom,
		).Error; err != nil {
			return err
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "message_id"}, {Name: "idx"}},
		DoUpdates: clause.AssignmentColumns([]string{"type", "tool_call_id", "codec", "data"}),
	}).Create(&rows).Error
}

// loadBlocksBatch 是一次 IN 查询里最多带几个 message id。SQLite 的绑定变量有上限
// (默认 32766),长会话按整段 id 展开会直接撞上它。
const loadBlocksBatch = 500

// loadBlocks 取回若干条消息的块行,按 message_id 归组。types 非空时只取这几类块 ——
// 派生视图要的就是「按类型点查」,筛选留在 SQL 里,整条转录不必读回内存再过一遍。
func loadBlocks(ctx context.Context, messageIDs []int64, types []string) (map[int64][]*transcript_entity.MessageBlock, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}
	grouped := make(map[int64][]*transcript_entity.MessageBlock, len(messageIDs))
	for start := 0; start < len(messageIDs); start += loadBlocksBatch {
		end := min(start+loadBlocksBatch, len(messageIDs))
		q := db.Ctx(ctx).Where("message_id IN ?", messageIDs[start:end])
		if len(types) > 0 {
			q = q.Where("`type` IN ?", types)
		}
		var rows []*transcript_entity.MessageBlock
		if err := q.Order("message_id ASC, idx ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			grouped[row.MessageID] = append(grouped[row.MessageID], row)
		}
	}
	return grouped, nil
}

// fillBlocks 给一批消息填上它们的正文,使实体在内存里照旧携带块(决策 7)。
// types 非空时只填这几类块,其余块不进内存。
func fillBlocks(ctx context.Context, msgs []*transcript_entity.Message, types []string) error {
	ids := make([]int64, 0, len(msgs))
	for _, m := range msgs {
		if m != nil && m.ID > 0 {
			ids = append(ids, m.ID)
		}
	}
	grouped, err := loadBlocks(ctx, ids, types)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		blocksJSON, err := transcript_entity.JoinBlocks(grouped[m.ID])
		if err != nil {
			return err
		}
		m.BlocksJSON = blocksJSON
	}
	return nil
}

// DeleteBlocksOfMessages 按宿主消息的筛选条件删块行。where 是作用在 chat_messages
// 上的条件片段,必须与随后删消息的条件完全一致,块行才不会变成孤儿。
//
// 供仓外调用方(如 chat_repo 的会话级恢复流程 replacement_recovery.go)按同一条筛选
// 条件删块行,不必各自重写一份「先删块再删消息」的顺序(块行必须先于宿主消息删除，
// 否则会在两条语句之间短暂变成孤儿)。
func DeleteBlocksOfMessages(ctx context.Context, where string, args ...any) error {
	return db.Ctx(ctx).Exec(
		"DELETE FROM `chat_message_blocks` WHERE message_id IN (SELECT id FROM `chat_messages` WHERE "+where+")",
		args...,
	).Error
}

// findSubagentStateBlock 按定位键点查本会话里的 subagent_state 块:不带结果的读写
// (findRoutedSubagentStateBlock 的 update 为空)落到的那一张 —— 通常就是 message_id 最大的
// 那条(后台任务的发起消息)。无命中返回 (nil, nil)。
func findSubagentStateBlock(ctx context.Context, sessionID int64, toolCallID string) (*transcript_entity.MessageBlock, error) {
	row, _, err := findRoutedSubagentStateBlock(ctx, sessionID, toolCallID, "")
	return row, err
}

// findRoutedSubagentStateBlock 找出一次状态为 update 的改写(update 为空 = 不带结果的读写)该落到
// 的那张 tool_call_id 为 toolCallID 的卡。同一会话里几张卡可能共用一个 tool_call_id(常见的是新的
// 那张已完成、旧的那张仍在运行),按 handlers.RouteSharedCard 挑:优先最新的还没有结果的卡,收尾
// 一类的结果不改写已有结果的卡 —— 与前端 pickSharedCard 同一规则,界面与库改的是同一张。
//
// 交回 (那张卡, 是否有这个 tool_call_id 的卡, error):located 为 true 而 row 为 nil 表示卡在,
// 但没有一张能合法接住这次改写。最新那张还没有结果时直接是它;否则再列一次共用这个 id 的卡,
// 只有一张时仍是它。
func findRoutedSubagentStateBlock(
	ctx context.Context, sessionID int64, toolCallID, update string,
) (row *transcript_entity.MessageBlock, located bool, err error) {
	newest, err := findNewestSubagentStateBlock(ctx, sessionID, toolCallID)
	if err != nil || newest == nil {
		return nil, false, err
	}
	// 最新那张还没有结果:它就是最新的还没有结果的卡。正文解不开时照旧交回它,由调用方报错。
	if status, ok := blockRowStatus(newest); !ok || status == "running" || status == "waiting" {
		return newest, true, nil
	}
	var rows []transcript_entity.MessageBlock
	if err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Where("`chat_messages`.`session_id` = ? AND `chat_message_blocks`.`type` = ?"+
			" AND `chat_message_blocks`.`tool_call_id` = ? AND `chat_message_blocks`.`tool_call_id` <> ''",
			sessionID, transcript_entity.BlockTypeSubagentState, toolCallID).
		Order("`chat_message_blocks`.`message_id` DESC").
		Order("`chat_message_blocks`.`idx` DESC").
		Find(&rows).Error; err != nil {
		return nil, true, err
	}
	if len(rows) < 2 {
		return newest, true, nil
	}
	statuses := make([]string, len(rows))
	for i := range rows {
		statuses[i], _ = blockRowStatus(&rows[i])
	}
	i := handlers.RouteSharedCard(statuses, update)
	if i < 0 {
		return nil, true, nil
	}
	return &rows[i], true, nil
}

// blockRowStatus 读出一个 subagent_state 块行的 status;正文解不开时 ok=false。
func blockRowStatus(row *transcript_entity.MessageBlock) (string, bool) {
	data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
	if err != nil {
		return "", false
	}
	_, status, err := SubagentStateFromBlockData(data)
	return status, err == nil
}

// findNewestSubagentStateBlock 按定位键点查本会话里的 subagent_state 块,取 message_id 最大的
// 一条。无命中返回 (nil, nil)。
//
// WHERE 里那句 `tool_call_id` <> ” 不是多余的守卫,它是这条查询能走定位索引的**前提**:
// idx_chat_message_blocks_tool_call 是部分索引(... WHERE tool_call_id != ”),而 SQLite
// 只在能证明查询蕴含索引的 WHERE 子句时才肯用部分索引 —— `tool_call_id = ?` 里的绑定
// 变量证不出 `? != ”`。少了这一句,EXPLAIN QUERY PLAN 退回 `SCAN chat_message_blocks
// USING INDEX ux_chat_message_blocks_message_idx`(全表串扫)/ 按 type 扫遍全库的
// subagent_state 块,正是拆块表要消灭的那个形态。它不改变结果集:上面已经把
// toolCallID 为空的调用挡掉了。
func findNewestSubagentStateBlock(ctx context.Context, sessionID int64, toolCallID string) (*transcript_entity.MessageBlock, error) {
	if toolCallID == "" {
		return nil, nil
	}
	var row transcript_entity.MessageBlock
	err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Where("`chat_messages`.`session_id` = ? AND `chat_message_blocks`.`type` = ?"+
			" AND `chat_message_blocks`.`tool_call_id` = ? AND `chat_message_blocks`.`tool_call_id` <> ''",
			sessionID, transcript_entity.BlockTypeSubagentState, toolCallID).
		Order("`chat_message_blocks`.`message_id` DESC").
		Limit(1).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// findSubagentStateBlockIn 同 findSubagentStateBlock,但只在 messageID 那条消息里找:同一会话里
// 几张卡可能共用一个 tool_call_id。没有时 nil。
func findSubagentStateBlockIn(ctx context.Context, sessionID, messageID int64, toolCallID string) (*transcript_entity.MessageBlock, error) {
	var row transcript_entity.MessageBlock
	err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Where("`chat_messages`.`session_id` = ? AND `chat_message_blocks`.`message_id` = ?"+
			" AND `chat_message_blocks`.`type` = ? AND `chat_message_blocks`.`tool_call_id` = ?",
			sessionID, messageID, transcript_entity.BlockTypeSubagentState, toolCallID).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// findSubagentStateBlocks 取本会话全部 subagent_state 块行,新消息在前。
//
// 按 task_id 找只能这样:task_id 不是列,它在块正文的 JSON 里(而且大块还是 deflate
// 的),没有索引可用。先按会话收窄成一个 message id 子查询(走
// idx_chat_messages_session_seq),再用 (type, message_id) 索引点查块表 —— 不再 JOIN
// chat_messages 后扫全库同类型块;720k 块的合成库上从 1.58ms 降到 0.12ms。
// 一次派遣一条,量级是个位数到几十,不是全表扫。
func findSubagentStateBlocks(ctx context.Context, sessionID int64) ([]transcript_entity.MessageBlock, error) {
	sessionMessages := db.Ctx(ctx).
		Model(&transcript_entity.Message{}).
		Select("id").
		Where("session_id = ?", sessionID)
	var rows []transcript_entity.MessageBlock
	err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Where("`type` = ?", transcript_entity.BlockTypeSubagentState).
		Where("message_id IN (?)", sessionMessages).
		Order("message_id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// updateBlockData 就地改写一个块行的正文(重新按阈值编码)。
func updateBlockData(ctx context.Context, row *transcript_entity.MessageBlock, data []byte) error {
	codec, encoded := transcript_entity.EncodeBlockData(data)
	return db.Ctx(ctx).Exec(
		"UPDATE `chat_message_blocks` SET `codec`=?,`data`=? WHERE message_id = ? AND idx = ?",
		codec, encoded, row.MessageID, row.Idx,
	).Error
}

// appendBlocks 把若干块追加到一条消息正文的末尾。
func appendBlocks(ctx context.Context, messageID int64, blocksJSON string) error {
	if blocksJSON == "" || blocksJSON == "[]" {
		return nil
	}
	rows, err := transcript_entity.SplitBlocksJSON(messageID, blocksJSON)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	var next int
	if err := db.Ctx(ctx).
		Table("chat_message_blocks").
		Select("COALESCE(MAX(idx), -1) + 1").
		Where("message_id = ?", messageID).
		Row().Scan(&next); err != nil {
		return err
	}
	for i, row := range rows {
		row.Idx = next + i
	}
	return db.Ctx(ctx).Create(&rows).Error
}
