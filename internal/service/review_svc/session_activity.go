package review_svc

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// ConversationLookup 是审阅页跨会话实时状态映射所需的本机会话摘要。
type ConversationLookup struct {
	Conversation string
	SessionID    int64
	Exists       bool
	AgentStatus  string
	UpdatedAt    int64
	PendingAsk   string
	LatestStep   string
	// ActivitySince 是这条会话当前活动的起点（unix ms）：running 取这一轮开跑的时刻，
	// waiting 取这次提问 / 审批出现的那一刻。会话可能是十几小时前建的，活动却是刚刚
	// 开始的，所以活动行的「开始了多久」必须用它而不是 UpdatedAt；0 = 无从得知。
	ActivitySince int64
}

const reviewActivityTextMaxRunes = 120

// LookupConversations 批量把跨端 conversation UUID 解析为本机会话 ID、状态与单行活动摘要；
// 转录读取失败时仅记 warn 日志并降级省略 ask/step，不让整批查询失败。
func (s *reviewSvc) LookupConversations(ctx context.Context, conversations []string) ([]*ConversationLookup, error) {
	out := make([]*ConversationLookup, 0, len(conversations))
	repo := chat_repo.Session()
	if repo == nil || len(conversations) == 0 {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	seen := make(map[string]struct{}, len(conversations))
	for _, raw := range conversations {
		conv := strings.TrimSpace(raw)
		if conv == "" {
			continue
		}
		if _, ok := seen[conv]; ok {
			continue
		}
		seen[conv] = struct{}{}
		sess, err := repo.FindByConversationID(ctx, conv)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			out = append(out, &ConversationLookup{
				Conversation: conv,
				Exists:       false,
			})
			continue
		}
		item := &ConversationLookup{
			Conversation: conv,
			SessionID:    sess.ID,
			Exists:       true,
			AgentStatus:  sess.AgentStatus,
			UpdatedAt:    sess.Updatetime,
		}
		if sess.AgentStatus == "waiting" || sess.AgentStatus == "running" {
			detail := lookupSessionActivityDetail(ctx, sess.ID, sess.AgentStatus)
			item.PendingAsk, item.LatestStep = detail.ask, detail.step
			item.ActivitySince = detail.since
		}
		out = append(out, item)
	}
	return out, nil
}

// sessionActivityDetail 是未打开对话面板时审阅活动行要展示的一句话与它的起点。
type sessionActivityDetail struct {
	ask   string
	step  string
	since int64
}

// lookupSessionActivityDetail 从会话持久化转录的最后一条 assistant 消息里提取单行
// pendingAsk（waiting 态）或 latestStep（running 态），并给出这次活动的起点：
//   - 若最新消息是 user（新一轮刚由用户发起，assistant 尚未落库）→ 不借用上一轮的
//     assistant 块，起点即该条 user 消息落库的时刻；
//   - waiting 且当前轮 assistant 消息里还有待回答的块 → 提出问题的这一刻；
//   - 其余情形 → 这一轮开跑的时刻（见 sessionTurnStart）。
//
// 读取或解码失败时记一次 warn 并返回空串，让活动行按规格降级展示基础状态。
func lookupSessionActivityDetail(ctx context.Context, sessionID int64, agentStatus string) sessionActivityDetail {
	var out sessionActivityDetail
	msgRepo := transcript_repo.Message()
	if msgRepo == nil || sessionID <= 0 {
		return out
	}
	msg, err := msgRepo.LatestBeforeSeq(ctx, sessionID, "assistant", math.MaxInt32)
	if err != nil {
		logger.Ctx(ctx).Warn("review_svc.LookupConversations: failed to load latest assistant message",
			zap.Int64("sessionId", sessionID), zap.Error(err))
		return out
	}
	userMsg, userErr := msgRepo.LatestBeforeSeq(ctx, sessionID, "user", math.MaxInt32)
	if userErr != nil {
		logger.Ctx(ctx).Warn("review_svc.LookupConversations: failed to load turn start message",
			zap.Int64("sessionId", sessionID), zap.Error(userErr))
	}
	// 最新消息是 user（userMsg.Seq > msg.Seq）：上一轮 assistant 已结束，不借用它的步骤、提问或起点。
	if userMsg != nil && (msg == nil || userMsg.Seq > msg.Seq) {
		if userMsg.Createtime > 0 {
			out.since = userMsg.Createtime
		}
		return out
	}
	if msg != nil {
		if bs, derr := msg.GetBlocks(); derr != nil {
			logger.Ctx(ctx).Warn("review_svc.LookupConversations: failed to decode assistant blocks",
				zap.Int64("sessionId", sessionID), zap.Error(derr))
			return out
		} else if len(bs) > 0 {
			switch agentStatus {
			case "waiting":
				out.ask = extractPendingAskFromBlocks(bs)
			case "running":
				out.step = extractLatestStepFromBlocks(bs)
			}
		}
	}
	if agentStatus == "waiting" && out.ask != "" && msg != nil {
		// 提问 / 审批就写在这条消息里，消息落库的时刻即开始等待的时刻。
		out.since = msg.Createtime
		return out
	}
	out.since = sessionTurnStart(msg, userMsg)
	return out
}

// sessionTurnStart 求当前这一轮开跑的时刻（unix ms）。自主续轮（后台任务、断线补齐、
// 外部唤醒）从这一轮的 assistant 消息算起；用户发起的一轮从触发它的那条 user 消息算起。
// 两者都拿不到时返回 0，交给调用方回退。
//
// 注意消息的 Updatetime 是块版本号而不是时间，只有 Createtime 能当时间用。
func sessionTurnStart(msg, userMsg *transcript_entity.Message) int64 {
	if msg != nil && strings.TrimSpace(msg.TurnTrigger) != "" {
		return msg.Createtime
	}
	if userMsg != nil && userMsg.Createtime > 0 {
		return userMsg.Createtime
	}
	if msg == nil {
		return 0
	}
	return msg.Createtime
}

func extractPendingAskFromBlocks(bs []cagoblocks.ContentBlock) string {
	for i := len(bs) - 1; i >= 0; i-- {
		switch b := bs[i].(type) {
		case transcriptblocks.UserAskBlock:
			if text := formatUserAskBlock(b); text != "" {
				return boundOneLine(text, reviewActivityTextMaxRunes)
			}
		case *transcriptblocks.UserAskBlock:
			if b != nil {
				if text := formatUserAskBlock(*b); text != "" {
					return boundOneLine(text, reviewActivityTextMaxRunes)
				}
			}
		case transcriptblocks.ToolPermissionBlock:
			if text := formatToolPermissionBlock(b); text != "" {
				return boundOneLine(text, reviewActivityTextMaxRunes)
			}
		case *transcriptblocks.ToolPermissionBlock:
			if b != nil {
				if text := formatToolPermissionBlock(*b); text != "" {
					return boundOneLine(text, reviewActivityTextMaxRunes)
				}
			}
		case transcriptblocks.ToolApprovalBlock:
			if text := formatToolApprovalBlock(b); text != "" {
				return boundOneLine(text, reviewActivityTextMaxRunes)
			}
		case *transcriptblocks.ToolApprovalBlock:
			if b != nil {
				if text := formatToolApprovalBlock(*b); text != "" {
					return boundOneLine(text, reviewActivityTextMaxRunes)
				}
			}
		case transcriptblocks.ExecApprovalBlock:
			if text := formatExecApprovalBlock(b); text != "" {
				return boundOneLine(text, reviewActivityTextMaxRunes)
			}
		case *transcriptblocks.ExecApprovalBlock:
			if b != nil {
				if text := formatExecApprovalBlock(*b); text != "" {
					return boundOneLine(text, reviewActivityTextMaxRunes)
				}
			}
		}
	}
	return ""
}

func formatUserAskBlock(b transcriptblocks.UserAskBlock) string {
	if b.Answered || b.Skipped || b.Expired {
		return ""
	}
	for _, q := range b.Questions {
		if s := strings.TrimSpace(q.Question); s != "" {
			return s
		}
		if s := strings.TrimSpace(q.Header); s != "" {
			return s
		}
	}
	return ""
}

func formatToolPermissionBlock(b transcriptblocks.ToolPermissionBlock) string {
	if b.Resolved {
		return ""
	}
	return formatToolSummary(b.ToolName, summarizeToolInput(b.ToolInput))
}

func formatToolApprovalBlock(b transcriptblocks.ToolApprovalBlock) string {
	if b.Status != "pending" {
		return ""
	}
	name := strings.TrimSpace(b.ToolName)
	if name == "" {
		name = strings.TrimSpace(b.ToolKey)
	}
	return formatToolSummary(name, summarizeToolInput(b.ToolInput))
}

func formatExecApprovalBlock(b transcriptblocks.ExecApprovalBlock) string {
	if b.Status != "pending" {
		return ""
	}
	for _, s := range []string{b.Description, b.CommandPreview, b.CommandText, b.ToolName} {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func extractLatestStepFromBlocks(bs []cagoblocks.ContentBlock) string {
	for i := len(bs) - 1; i >= 0; i-- {
		switch b := bs[i].(type) {
		case cagoblocks.ToolUseBlock:
			if text := formatToolSummary(b.Name, summarizeToolInput(b.Input)); text != "" {
				return boundOneLine(text, reviewActivityTextMaxRunes)
			}
		case *cagoblocks.ToolUseBlock:
			if b != nil {
				if text := formatToolSummary(b.Name, summarizeToolInput(b.Input)); text != "" {
					return boundOneLine(text, reviewActivityTextMaxRunes)
				}
			}
		}
	}
	return ""
}

func formatToolSummary(name, detail string) string {
	n := strings.TrimSpace(name)
	d := strings.TrimSpace(detail)
	if n != "" && d != "" {
		return n + ": " + d
	}
	if n != "" {
		return n
	}
	return d
}

var toolInputSummaryKeys = []string{
	"description",
	"command",
	"file_path",
	"path",
	"pattern",
	"url",
	"query",
	"prompt",
}

func summarizeToolInput(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	for _, k := range toolInputSummaryKeys {
		if raw, ok := input[k]; ok {
			if s, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func boundOneLine(s string, maxRunes int) string {
	joined := strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(joined) <= maxRunes {
		return joined
	}
	runes := []rune(joined)
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}
