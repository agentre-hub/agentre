// fork.go 实现「从一条已完成的回复分叉出一个新对话」(spec
// docs/specs/2026-12-04-chat-fork-branch.md)。
//
// 硬不变量:分叉绝不改写原对话 —— 原转录、原 CLI 会话都保持原样,原对话之后照常续聊。
// 因此这里只读原对话:复制到分叉点为止的消息,把「首轮要从原 CLI 会话的哪个位置派生」
// 记在两个待派生列上(派生交给首轮),自己一行原对话的写都不发。
package chat_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/transcriptfork"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
)

// forkTitleSuffix 是分支会话的标题后缀。标题是**数据**(会话标题从不翻译),所以后缀写
// 在这里而不是走 i18n;与其它后端写入的标题一样原样落库。
const forkTitleSuffix = " · 分支"

// Fork 从 req.MessageID 这条已完成的回复分叉出一条新会话。
//
// 顺序是刻意的:先把「能不能分叉」全部判在写事务之前(不支持的、失败的、生成中的、
// 定不下位置的回复都不建任何东西),再把分叉点之前的转录正文补齐(慢 IO 不占写者锁),
// 最后用一个短事务把新会话与它的整段转录一次写入 —— 整条落地,或者一条都不留
// (spec「失败处理」第一条)。
func (s *chatSvc) Fork(ctx context.Context, req *ForkRequest) (*ForkResponse, error) {
	if req == nil || req.SessionID <= 0 || req.MessageID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := chat_repo.Session().Find(ctx, req.SessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", req.SessionID))
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	at, err := transcript_repo.Message().Find(ctx, req.MessageID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID), zap.Int64("messageId", req.MessageID))
	}
	if at == nil || at.SessionID != sess.ID {
		return nil, i18n.NewError(ctx, code.ChatMessageNotFound)
	}
	// 整条转录的元数据:分叉点判定、复制范围、锚点都只看它,不读正文。
	msgs, err := transcript_repo.Message().ListMeta(ctx, sess.ID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
	}
	be, err := s.forkBackend(ctx, sess)
	if err != nil {
		return nil, err
	}
	anchor, err := transcriptfork.BranchForkAnchor(ctx, sess, be, msgs, s.liveForkAssistantID(sess.ID, msgs), at)
	if err != nil {
		return nil, err
	}

	// 只复制到分叉点为止(含):这之后的轮属于原对话的分支之外,新对话不继承。
	var prefix []*chat_entity.Message
	for _, m := range msgs {
		if m.Seq <= at.Seq {
			prefix = append(prefix, m)
		}
	}
	if err := transcript_repo.Message().FillBlocks(ctx, prefix); err != nil {
		return nil, operationFailedWithCause(ctx, err, zap.Int64("sessionId", sess.ID))
	}

	branch := forkedSession(sess, at, be, anchor)
	if err := copyForkedTranscript(ctx, branch, prefix); err != nil {
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID), zap.Int64("messageId", at.ID))
	}
	// 新会话不是本机界面在一轮对话里建的(没有 Send 的回调路径),侧栏只能靠这条事件
	// 重拉才知道多了它 —— 与别的设备把新对话派到这台机器上时同一条出口。
	s.emitter.Emit(ctx, SessionsChangedEvent, branch.ID)
	logger.Ctx(ctx).Info("chat_svc.Fork: session forked",
		zap.Int64("sessionId", sess.ID),
		zap.Int64("newSessionId", branch.ID),
		zap.Int64("messageId", at.ID),
		zap.String("backendType", be.Type),
		zap.Int("copiedMessages", len(prefix)))
	return &ForkResponse{SessionID: branch.ID}, nil
}

// forkBackend 交回这条会话此刻用哪一档后端执行,只回答类型(不派发、不校验供应商):
// 分叉要判「这个后端支不支持分叉」以及从哪儿派生,不需要第二个派发结果。
func (s *chatSvc) forkBackend(ctx context.Context, sess *chat_entity.Session) (*engine_profile_entity.Backend, error) {
	a, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID), zap.Int64("agentId", sess.AgentID))
	}
	profile, err := sessionengine.ForSession(ctx, sess, a)
	if err != nil {
		// 已钉住的配置读不出来时 sessionengine 给的是既有的定型错误(配置不存在),
		// 直接透出比包成「操作失败」更好交代。
		return nil, err
	}
	return engine_profile_entity.NewBackend(profile, ""), nil
}

// liveForkAssistantID 交回此刻正在生成的那条 assistant 消息 id(0 = 没有在跑的轮)。
// 判据是内存里的在跑轮次登记表,不拿库里的 agent_status 或消息耗时代替:导入的历史消息
// 没写耗时,崩溃后没清掉的状态还会一直留着 running,两者都会把可分叉的回复判错。
// 自主轮(CLI 自己起的一轮、后台任务续轮)不走 activeCancels,但它同样在往最后那条
// assistant 上写内容,所以再看自主轮的在跑登记(autoTurnsInFlight)。不能看 autoWatchers:
// 监听器在 Claude Code 会话起过一轮后整段生命周期都挂着,挂着 ≠ 有轮在跑,拿它当判据
// 会让最新那条回复永远「还在生成中」。
func (s *chatSvc) liveForkAssistantID(sessionID int64, msgs []*chat_entity.Message) int64 {
	_, running := s.activeCancels.Load(sessionID)
	if !running {
		running = s.autonomousTurnInFlight(sessionID)
	}
	return liveAssistantMessageID(running, msgs)
}

// liveAssistantMessageID 是「在跑的那一轮的 assistant 消息」的唯一一处判据。
func liveAssistantMessageID(activeTurn bool, msgs []*chat_entity.Message) int64 {
	if !activeTurn {
		return 0
	}
	if i := view.LastTurnAssistantIndex(msgs); i >= 0 {
		return msgs[i].ID
	}
	return 0
}

// forkedSession 按原会话造出新会话行:归属与执行配置整份继承(决策 8:CLI 会话只在执行
// 它的那台机器、那个目录上),身份与运行态则是新的 —— 不复制 id / conversation_id /
// provider_session_id(留待首轮派生)/ event_cursor / 已读 / 最后活动时间。
func forkedSession(
	sess *chat_entity.Session,
	at *chat_entity.Message,
	be *engine_profile_entity.Backend,
	anchor string,
) *chat_entity.Session {
	// 分叉那一刻就是分支的最后活动：侧栏按它倒序，分支要排在最上面；复制来的历史
	// 用户都看过，所以同时标为已读。
	now := time.Now().UnixMilli()
	branch := &chat_entity.Session{
		LastMessageAt:          now,
		LastReadAt:             now,
		AgentID:                sess.AgentID,
		ProjectID:              sess.ProjectID,
		Purpose:                sess.Purpose,
		Title:                  sess.Title + forkTitleSuffix,
		AgentStatus:            "idle",
		Status:                 consts.ACTIVE,
		Cwd:                    sess.Cwd,
		PermissionMode:         sess.PermissionMode,
		PermissionModeAtLaunch: sess.PermissionModeAtLaunch,
		ProviderKey:            sess.ProviderKey,
		ModelKey:               sess.ModelKey,
		CLIModelMode:           sess.CLIModelMode,
		CLIModel:               sess.CLIModel,
		ReasoningEffort:        sess.ReasoningEffort,
		ExecDeviceID:           sess.ExecDeviceID,
		ExecDeviceFingerprint:  sess.ExecDeviceFingerprint,
		EngineProfileID:        sess.EngineProfileID,
		ForkedFromSessionID:    sess.ID,
		ForkedFromMessageID:    at.ID,
		// 来源标题存分叉那一刻的:来源改名后读路径取来源的当前标题,来源删了才用这一列。
		ForkedFromTitle: sess.Title,
	}
	// CLI 后端的第一轮要从原 provider 会话的锚点派生(空锚点 = 整段派生);builtin 没有
	// provider 会话可派生,直接用复制过来的转录当历史。
	if be != nil && engine_profile_entity.BackendType(be.Type) != engine_profile_entity.TypeBuiltin {
		branch.PendingForkProviderSessionID = sess.ProviderSessionID
		branch.PendingForkAnchor = anchor
	}
	return branch
}

// copyForkedTranscript 在一个事务里建新会话并逐条写入复制过来的消息(连同正文块):
// 中途任何一步失败整条回滚,不留半成品对话。
func copyForkedTranscript(ctx context.Context, branch *chat_entity.Session, prefix []*chat_entity.Message) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := chat_repo.Session().Create(txCtx, branch); err != nil {
			return err
		}
		for _, m := range prefix {
			if err := transcript_repo.Message().Create(txCtx, copyMessageForFork(m, branch.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}

// copyMessageForFork 造出一条属于新会话的消息:新 id、新会话,其它字段(正文块、统计、
// 错误、分叉点位置、来源轮次、时间)原样保留 —— 转录要逐字是原来那一段。
func copyMessageForFork(m *chat_entity.Message, sessionID int64) *chat_entity.Message {
	return &chat_entity.Message{
		SessionID:           sessionID,
		DeviceFingerprint:   m.DeviceFingerprint,
		Role:                m.Role,
		BlocksJSON:          m.BlocksJSON,
		Model:               m.Model,
		PromptTokens:        m.PromptTokens,
		CompletionTokens:    m.CompletionTokens,
		CachedTokens:        m.CachedTokens,
		CacheCreationTokens: m.CacheCreationTokens,
		ReasoningTokens:     m.ReasoningTokens,
		TotalInputTokens:    m.TotalInputTokens,
		DurationMs:          m.DurationMs,
		FirstTokenMs:        m.FirstTokenMs,
		TokensPerSec:        m.TokensPerSec,
		ForkAnchor:          m.ForkAnchor,
		ErrorText:           m.ErrorText,
		TurnTrigger:         m.TurnTrigger,
		// seq 原样保留:它就是转录顺序,也是「分叉点之前」这一段的同一种编号。
		Seq:        m.Seq,
		Createtime: m.Createtime,
	}
}
