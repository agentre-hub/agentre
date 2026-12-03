package transcript_repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/handlers"
)

// unfinishedCardStatuses 是启动清理要收尾的卡状态:没有结果的 running / waiting,以及旧值
// stopped(一律改为 canceled,见 handlers.SettleUnfinishedSubagent)。
var unfinishedCardStatuses = []string{"running", "waiting", "stopped"}

func (r *messageRepo) ListUnfinishedNativeCards(ctx context.Context, createdBefore time.Time) ([]UnfinishedCard, error) {
	// 与 ListOpenAgrctlCards 同一形态:判据都在 SQL 里收窄,压缩过的块(codec≠0)与正文不是合法
	// JSON 的块 SQL 判不了,放行到 Go 里解码再判。
	return scanUnfinishedNativeCards(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Joins("JOIN `chat_sessions` ON `chat_sessions`.`id` = `chat_messages`.`session_id`").
			Where("`chat_sessions`.`status` = ? AND (`chat_sessions`.`exec_device_id` <= ? OR `chat_sessions`.`exec_device_fingerprint` = ?)",
				consts.ACTIVE, int64(0), "").
			Where("`chat_messages`.`createtime` < ?", createdBefore.UnixMilli())
	})
}

// ListAllUnfinishedNativeCards 是 agentred 版:它的库没有 chat_sessions,库里的会话都是它自己
// 执行的,清单不带本机与启动时间界限。
func (r *messageRepo) ListAllUnfinishedNativeCards(ctx context.Context) ([]UnfinishedCard, error) {
	return scanUnfinishedNativeCards(ctx, func(q *gorm.DB) *gorm.DB { return q })
}

// ListSessionUnfinishedNativeCards 只列一条会话:agent 进程退出时宿主只收尾它那条会话的卡,
// 会话在 SQL 里收窄,不扫别的会话。不 JOIN chat_sessions,桌面端与 agentred 的库都能用。
func (r *messageRepo) ListSessionUnfinishedNativeCards(ctx context.Context, sessionID int64) ([]UnfinishedCard, error) {
	return scanUnfinishedNativeCards(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Where("`chat_messages`.`session_id` = ?", sessionID)
	})
}

// unfinishedCardRow 是清单的取材行:定位键(连同块自己的身份)+ 块正文(要解码确认)。
type unfinishedCardRow struct {
	SessionID  int64  `gorm:"column:session_id"`
	MessageID  int64  `gorm:"column:message_id"`
	Idx        int    `gorm:"column:idx"`
	ToolCallID string `gorm:"column:tool_call_id"`
	Codec      int    `gorm:"column:codec"`
	Data       []byte `gorm:"column:data"`
}

// scanUnfinishedNativeCards 取没有结果(或旧值 stopped)的原生卡;scope 补上各宿主自己的会话范围。
func scanUnfinishedNativeCards(ctx context.Context, scope func(*gorm.DB) *gorm.DB) ([]UnfinishedCard, error) {
	var rows []unfinishedCardRow
	q := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Select("`chat_messages`.`session_id` AS session_id, `chat_message_blocks`.`message_id` AS message_id, "+
			"`chat_message_blocks`.`idx` AS idx, `chat_message_blocks`.`tool_call_id` AS tool_call_id, "+
			"`chat_message_blocks`.`codec` AS codec, `chat_message_blocks`.`data` AS data").
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Where("`chat_message_blocks`.`type` = ? AND `chat_message_blocks`.`tool_call_id` <> ''",
			transcript_entity.BlockTypeSubagentState)
	// 正文不是合法 JSON 的块 json_extract 会让整条查询报错:先用 json_valid 把它放行到 Go 里,
	// 由下面按单张坏卡跳过(CASE 保证坏块不进 json_extract)。
	err := scope(q).
		Where("(`chat_message_blocks`.`codec` <> ? OR CASE WHEN json_valid(CAST(`chat_message_blocks`.`data` AS TEXT)) THEN ("+
			"json_extract(CAST(`chat_message_blocks`.`data` AS TEXT), '$.status') IN ? AND "+
			"COALESCE(json_extract(CAST(`chat_message_blocks`.`data` AS TEXT), '$.origin'), '') <> ?) ELSE 1 END)",
			transcript_entity.BlockCodecRaw, unfinishedCardStatuses, agentruntime.SubagentOriginAgrctl).
		Order("`chat_messages`.`session_id`, `chat_message_blocks`.`message_id`, `chat_message_blocks`.`idx`").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var out []UnfinishedCard
	for _, row := range rows {
		// 一块解不开只跳过它:这是一次清扫,不能因为一张坏卡让其余的卡永远停在运行中。
		data, err := transcript_entity.DecodeBlockData(row.Codec, row.Data)
		var decoded map[string]any
		if err == nil {
			decoded, err = decodeBlockObject(data)
		}
		if err != nil {
			logger.Ctx(ctx).Warn("transcript_repo.ListUnfinishedNativeCards: undecodable subagent_state block skipped",
				zap.Int64("sessionId", row.SessionID),
				zap.String("toolUseId", row.ToolCallID),
				zap.Error(err))
			continue
		}
		origin, _ := decoded["origin"].(string)
		status, _ := decoded["status"].(string)
		if origin == agentruntime.SubagentOriginAgrctl || !isUnfinishedCardStatus(status) {
			continue
		}
		taskID, _ := decoded["task_id"].(string)
		out = append(out, UnfinishedCard{
			SessionID: row.SessionID, MessageID: row.MessageID, BlockIdx: row.Idx,
			ToolCallID: row.ToolCallID, TaskID: taskID,
		})
	}
	return out, nil
}

func isUnfinishedCardStatus(status string) bool {
	for _, s := range unfinishedCardStatuses {
		if status == s {
			return true
		}
	}
	return false
}

func (r *messageRepo) SettleSubagentState(ctx context.Context, sessionID int64, toolCallID string) (*blocks.SubagentStateBlock, error) {
	if toolCallID == "" {
		return nil, nil
	}
	var settled *blocks.SubagentStateBlock
	_, err := r.rewriteSubagentBlock(ctx, sessionID, toolCallID, "", settleInto(&settled))
	if err != nil {
		return nil, err
	}
	return settled, nil
}

func (r *messageRepo) SettleUnfinishedCard(ctx context.Context, card UnfinishedCard) (*blocks.SubagentStateBlock, error) {
	if card.ToolCallID == "" || card.MessageID <= 0 {
		return nil, nil
	}
	// 与 rewriteSubagentBlock 同一把会话锁:读-判-写之间别的写入不会丢。
	mu := lockForSession(card.SessionID)
	mu.Lock()
	defer mu.Unlock()

	var row transcript_entity.MessageBlock
	err := db.Ctx(ctx).
		Model(&transcript_entity.MessageBlock{}).
		Joins("JOIN `chat_messages` ON `chat_messages`.`id` = `chat_message_blocks`.`message_id`").
		Where("`chat_messages`.`session_id` = ? AND `chat_message_blocks`.`message_id` = ? AND `chat_message_blocks`.`idx` = ?"+
			" AND `chat_message_blocks`.`type` = ? AND `chat_message_blocks`.`tool_call_id` = ?",
			card.SessionID, card.MessageID, card.BlockIdx, transcript_entity.BlockTypeSubagentState, card.ToolCallID).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var settled *blocks.SubagentStateBlock
	if err := rewriteBlockRow(ctx, &row, settleInto(&settled)); err != nil {
		return nil, err
	}
	return settled, nil
}

// settleInto 是收尾的改写函数:块需要收尾时交回改写后的正文,并把收尾后的卡留在 *settled。
func settleInto(settled **blocks.SubagentStateBlock) func(data []byte) ([]byte, bool, error) {
	return func(data []byte) ([]byte, bool, error) {
		rewritten, card, err := settleSubagentInBlockData(data)
		if err != nil || card == nil {
			return data, false, err
		}
		*settled = card
		return rewritten, true, nil
	}
}

// settleSubagentInBlockData 按 handlers.SettleUnfinishedSubagent 判一个 subagent_state 块,
// 需要收尾时只把卡与各运行的 status 写回原始 JSON,其余字段(含本版本不认识的)原样保留。
// 交回改写后的正文与收尾后的卡;不需要改时卡为 nil。
func settleSubagentInBlockData(data []byte) ([]byte, *blocks.SubagentStateBlock, error) {
	var sb blocks.SubagentStateBlock
	if err := json.Unmarshal(data, &sb); err != nil {
		return data, nil, err
	}
	if !handlers.SettleUnfinishedSubagent(&sb) {
		return data, nil, nil
	}
	rewritten, _, err := patchSubagentStateData(data, func(decoded map[string]any) bool {
		decoded["status"] = sb.Status
		// typed 的 Runs 与原始数组一一对应(同一份 JSON 解出来的),按下标只写回 status。
		runs, _ := decoded["runs"].([]any)
		for i := range runs {
			if run, ok := runs[i].(map[string]any); ok && i < len(sb.Runs) {
				run["status"] = sb.Runs[i].Status
			}
		}
		return true
	})
	if err != nil {
		return data, nil, err
	}
	return rewritten, &sb, nil
}
