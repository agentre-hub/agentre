package chat_svc

import (
	"context"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	chatblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// TranscriptBlockWindow 是一次下发多少条消息的完整正文。
//
// 实测的重尾会话单条 26.2 MB / 8733 块,整条搬到前端既撑爆 Wails 桥也让首屏等在
// 解码上;而用户打开会话时看的永远是末尾这几轮。窗口按**消息条数**而不是块数算 ——
// 前端要的是「渲染得出来的完整消息」,半条消息渲染出来就是缺了工具结果的假转录。
const TranscriptBlockWindow = 30

// transcriptWindow 取消息表末尾的一个窗口(不足一窗时就是全部)。
func transcriptWindow(msgs []*chat_entity.Message) []*chat_entity.Message {
	if len(msgs) <= TranscriptBlockWindow {
		return msgs
	}
	return msgs[len(msgs)-TranscriptBlockWindow:]
}

// LoadMessageBlocks 取回 BeforeSeq 之前那一段消息的正文,供前端向上滚动时续接转录。
func (s *chatSvc) LoadMessageBlocks(ctx context.Context, req *LoadMessageBlocksRequest) (*LoadMessageBlocksResponse, error) {
	if req == nil || req.SessionID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	// 上界钉死在一个窗口:有界是这条接口的性质,不能靠调用方自觉。放开它,前端一次
	// limit=1e9 就把整条转录又要回去了,正是本轮要消灭的形态。
	limit := req.Limit
	if limit <= 0 || limit > TranscriptBlockWindow {
		limit = TranscriptBlockWindow
	}
	// 只读 seq < BeforeSeq 的末尾 limit+1 条元数据(要求 12):多取一条用来探测「是否
	// 还有更早的」,SQL 层面就把窗口收窄到 (session_id, seq) 索引能命中的一段 ——
	// 不再靠 ListMeta 把整条会话的元数据读回内存再切片。
	msgs, err := transcript_repo.Message().ListMetaBefore(ctx, req.SessionID, req.BeforeSeq, limit+1)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	// ListMetaBefore 按 seq 降序返回;多出的那一条(第 limit+1 条)只用来判断
	// HasMore,不进窗口——丢掉它之后再反转成 seq 升序,与切片时代的窗口顺序一致。
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	window := msgs
	resp := &LoadMessageBlocksResponse{
		Messages: make([]ChatMessage, 0, len(window)),
		HasMore:  hasMore,
	}
	if len(window) == 0 {
		return resp, nil
	}
	if err := transcript_repo.Message().FillBlocks(ctx, window); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	for _, m := range window {
		cm, err := toChatMessage(m)
		if err != nil {
			return nil, i18n.NewError(ctx, code.ChatBlocksMalformed)
		}
		resp.Messages = append(resp.Messages, cm)
	}
	if hasUnresolvedAsk(resp.Messages) {
		if sess, err := chat_repo.Session().Find(ctx, req.SessionID); err == nil && sess != nil {
			_, activeTurn := s.activeCancels.Load(sess.ID)
			activeTurn = activeTurn || s.anyTurnOpen(sess.ID)
			s.reconcilePendingAskBlocks(ctx, sess, activeTurn, resp.Messages)
		}
	}
	logger.Ctx(ctx).Debug("chat_svc: LoadMessageBlocks served",
		zap.Int64("sessionId", req.SessionID),
		zap.Int("beforeSeq", req.BeforeSeq),
		zap.Int("count", len(resp.Messages)),
		zap.Bool("hasMore", resp.HasMore))
	return resp, nil
}

// blockTypeSources 把前端点名的**投影后**块类型翻译成它在块表里的存储类型。
//
// 一张 tool_use 卡在库里可能由四种块拼出来(见 projection.go):
//   - tool_use 本身;
//   - subagent_state —— 后台任务的累计态,预扫后合入对应 tool_use 卡的 .subagent。
//     少取它,后台任务面板会把所有后台任务判成不存在;
//   - nested_tool_use —— subagent 内层的工具调用,同样投影成 tool_use 卡。少取它,
//     大纲那一轮的「编辑次数」会漏掉子代理改的文件;
//   - tool_cwd —— 外层调用旁记下的「AI 当时所在目录」,预扫后合入卡的 .cwd。少取它,
//     派生视图里每张卡都退回会话工作目录。
//
// 这几处都是决策 6 说的「静默算错」:视图看着正常,数字是错的。
var blockTypeSources = map[string][]string{
	ChatBlockTypeToolUse: {
		blocks.ToolUseBlock{}.Type(),
		chat_entity.BlockTypeSubagentState,
		chatblocks.NestedToolUseBlock{}.Type(),
		chatblocks.ToolCwdBlock{}.Type(),
	},
}

// storedBlockTypes 展开点名类型对应的存储类型,保序去重。
func storedBlockTypes(types []string) []string {
	out := make([]string, 0, len(types)+1)
	seen := make(map[string]struct{}, len(types)+1)
	for _, t := range types {
		sources, ok := blockTypeSources[t]
		if !ok {
			sources = []string{t}
		}
		for _, src := range sources {
			if _, dup := seen[src]; dup {
				continue
			}
			seen[src] = struct{}{}
			out = append(out, src)
		}
	}
	return out
}

// LoadSessionBlocksByType 给派生视图供数:整条会话的消息元数据,每条只带点名类型的块。
//
// 后台任务面板 / 大纲 / 变更这三处由后端按块表的 type 列点查,前端不需要持有整条
// 会话的全部正文(决策 6)。
func (s *chatSvc) LoadSessionBlocksByType(ctx context.Context, req *LoadSessionBlocksByTypeRequest) (*LoadSessionBlocksByTypeResponse, error) {
	if req == nil || req.SessionID <= 0 || len(req.Types) == 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	msgs, version, ids, err := blocksByTypeMessages(ctx, req.SessionID, req.SinceVersion)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if err := transcript_repo.Message().FillBlocksByType(ctx, msgs, storedBlockTypes(req.Types)); err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	wanted := make(map[string]struct{}, len(req.Types))
	for _, t := range req.Types {
		wanted[t] = struct{}{}
	}
	resp := &LoadSessionBlocksByTypeResponse{
		Messages:   make([]ChatMessage, 0, len(msgs)),
		Version:    version,
		MessageIDs: ids,
	}
	for _, m := range msgs {
		cm, err := toChatMessage(m)
		if err != nil {
			return nil, i18n.NewError(ctx, code.ChatBlocksMalformed)
		}
		// 投影侧再筛一次:仓储按存储类型取,而存储类型与投影后的类型不是一一对应
		// (subagent_state 合进 tool_use、嵌套块折叠)。两道筛子同一口径,派生视图
		// 拿到的就正好是它点名的那些卡。
		kept := cm.Blocks[:0]
		for _, b := range cm.Blocks {
			if _, ok := wanted[b.Type]; ok {
				kept = append(kept, b)
			}
		}
		cm.Blocks = kept
		// 这是派生视图的取数,不是转录正文:即便某条消息的全部块都被点名取到了,
		// 它也不该被当成「正文已就绪」去渲染。
		cm.BlocksLoaded = false
		resp.Messages = append(resp.Messages, cm)
	}
	logger.Ctx(ctx).Debug("chat_svc: LoadSessionBlocksByType served",
		zap.Int64("sessionId", req.SessionID),
		zap.Strings("blockTypes", req.Types),
		zap.Int64("sinceVersion", req.SinceVersion),
		zap.Int("messageCount", len(resp.Messages)))
	return resp, nil
}

// blocksByTypeMessages 取派生视图要补块的那批消息元数据,连同本会话当前的游标与 id 列表。
//
// 全量(sinceVersion<=0)时一次 ListMeta 全都有。增量时版本筛选交给 SQL(ListMetaSince),
// 游标与 id 列表另由 ListVersions 取,而且**先**取:两次查询之间落库的消息版本必然大于
// 这次交出去的游标,下一次增量读照样拿得到;它此刻不在 id 列表里,本次就不交回,免得
// 交出一条「id 列表里没有」的消息。
func blocksByTypeMessages(
	ctx context.Context, sessionID, sinceVersion int64,
) ([]*chat_entity.Message, int64, []int64, error) {
	repo := transcript_repo.Message()
	if sinceVersion <= 0 {
		msgs, err := repo.ListMeta(ctx, sessionID)
		if err != nil {
			return nil, 0, nil, err
		}
		version, ids := transcriptCursor(msgs)
		return msgs, version, ids, nil
	}
	versions, err := repo.ListVersions(ctx, sessionID)
	if err != nil {
		return nil, 0, nil, err
	}
	changed, err := repo.ListMetaSince(ctx, sessionID, sinceVersion)
	if err != nil {
		return nil, 0, nil, err
	}
	version := sinceVersion
	ids := make([]int64, 0, len(versions))
	present := make(map[int64]struct{}, len(versions))
	for _, v := range versions {
		ids = append(ids, v.ID)
		present[v.ID] = struct{}{}
		version = max(version, v.Version)
	}
	kept := changed[:0]
	for _, m := range changed {
		if _, ok := present[m.ID]; ok {
			kept = append(kept, m)
		}
	}
	return kept, version, ids, nil
}

// changedSince 挑出版本大于 sinceVersion 的消息;sinceVersion<=0 时原样交回(全量读)。
func changedSince(msgs []*chat_entity.Message, sinceVersion int64) []*chat_entity.Message {
	if sinceVersion <= 0 {
		return msgs
	}
	out := make([]*chat_entity.Message, 0, 4)
	for _, m := range msgs {
		if m.Updatetime > sinceVersion {
			out = append(out, m)
		}
	}
	return out
}

// transcriptCursor 给出一批(整条会话的)消息元数据对应的游标:最大版本 + 全部 id(按 seq)。
func transcriptCursor(msgs []*chat_entity.Message) (int64, []int64) {
	var version int64
	ids := make([]int64, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
		version = max(version, m.Updatetime)
	}
	return version, ids
}
