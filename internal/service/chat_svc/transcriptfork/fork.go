// Package transcriptfork 持有「重发 / 编辑一轮时把转录回退到分叉点」这一套:
// 隐藏命名空间里的原行保全与恢复(Lifecycle)、失败回滚、成功收尾,以及各 backend
// 自家会话该从哪个锚点分叉(pi 的 fork anchor / codex 的 rollback anchor)。
//
// 它从 chat_svc 拆出来的判据是无状态:整套流程只读写仓储与传进来的实体,一个
// chatSvc 字段都不碰,因此这里全是包级函数,没有需要装配的宿主端口。
package transcriptfork

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/svcerr"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// Lifecycle owns one Pi replacement generation. Its marker-derived hidden
// namespace preserves the exact original rows until the prepared process
// acknowledges the prompt.
type Lifecycle struct {
	sessionID        int64
	fromSeq          int
	requestMessageID int64
	recovery         *chat_repo.ReplacementRecovery
}

// RecoveryTimeout 是恢复/清理这类收尾动作自带的上限：调用方的 ctx 此时往往已经取消。
const RecoveryTimeout = 5 * time.Second

// RecoveryState 报告这次替换的恢复记录此刻处于哪一态。宿主据此区分「还没被 prepared
// 进程认走(pending)→ 回滚原行」与「已认走 → 只把会话置错」两条收尾路径。
func (r *Lifecycle) RecoveryState() chat_repo.ReplacementRecoveryState {
	return r.recovery.State
}

func ReplaceTextPreserveImages(text string, old []blocks.ContentBlock) []blocks.ContentBlock {
	out := []blocks.ContentBlock{&blocks.TextBlock{Text: text}}
	for _, b := range old {
		switch img := b.(type) {
		case blocks.ImageBlock:
			out = append(out, img)
		case *blocks.ImageBlock:
			if img != nil {
				out = append(out, img)
			}
		}
	}
	return out
}

func NewLifecycle(sessionID int64, fromSeq int, requestMessageID int64) *Lifecycle {
	return &Lifecycle{
		sessionID:        sessionID,
		fromSeq:          fromSeq,
		requestMessageID: requestMessageID,
	}
}

func (r *Lifecycle) Activate(
	txCtx context.Context,
	sess *chat_entity.Session,
	providerSessionID string,
	userMsg, assistantMsg *chat_entity.Message,
) error {
	if r == nil || sess == nil {
		return nil
	}
	recovery := &chat_repo.ReplacementRecovery{
		SessionID:            r.sessionID,
		FromSeq:              r.fromSeq,
		RequestMessageID:     r.requestMessageID,
		OldProviderSessionID: sess.ProviderSessionID,
		NewProviderSessionID: providerSessionID,
		OldAgentStatus:       sess.AgentStatus,
		OldLastMessageAt:     sess.LastMessageAt,
		State:                chat_repo.ReplacementRecoveryPending,
	}
	recoverySessionID, err := chat_repo.ReplacementRecoverySessionID(r.sessionID)
	if err != nil {
		return err
	}
	recovery.RecoverySessionID = recoverySessionID
	if err := chat_repo.EnsureReplacementRecoveryNamespaceAvailable(txCtx, r.sessionID); err != nil {
		return err
	}
	if err := chat_repo.SaveReplacementRecovery(txCtx, recovery); err != nil {
		return err
	}
	if _, err := chat_repo.MoveMessagesFromSeq(txCtx, r.sessionID, recovery.RecoverySessionID, r.fromSeq); err != nil {
		return err
	}

	userMsg.SessionID = r.sessionID
	userMsg.Seq = r.fromSeq
	if err := transcript_repo.Message().Create(txCtx, userMsg); err != nil {
		return err
	}
	assistantMsg.SessionID = r.sessionID
	assistantMsg.Seq = r.fromSeq + 1
	if err := transcript_repo.Message().Create(txCtx, assistantMsg); err != nil {
		return err
	}
	recovery.UserMessageID = userMsg.ID
	recovery.AssistantMessageID = assistantMsg.ID
	if err := chat_repo.SaveReplacementRecovery(txCtx, recovery); err != nil {
		return err
	}
	r.recovery = recovery
	return nil
}

func RecoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := db.WithContextDB(context.Background(), db.Ctx(ctx))
	return context.WithTimeout(base, RecoveryTimeout)
}

func Restore(
	ctx context.Context,
	replacement *Lifecycle,
	sess *chat_entity.Session,
) error {
	if replacement == nil || replacement.recovery == nil {
		return nil
	}
	recoveryCtx, cancel := RecoveryContext(ctx)
	defer cancel()
	recovery := replacement.recovery
	if err := db.Ctx(recoveryCtx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(recoveryCtx, tx)
		if err := chat_repo.EnsureReplacementActiveTailOwned(txCtx, recovery); err != nil {
			return err
		}
		if err := chat_repo.RestoreReplacementSession(txCtx, recovery); err != nil {
			return err
		}
		deleted, err := chat_repo.DeleteOwnedReplacementMessages(
			txCtx, recovery.SessionID, recovery.UserMessageID, recovery.AssistantMessageID,
		)
		if err != nil {
			return err
		}
		if deleted != 2 {
			return chat_repo.ErrReplacementOwnershipLost
		}
		moved, err := chat_repo.MoveMessagesFromSeq(
			txCtx, recovery.RecoverySessionID, recovery.SessionID, recovery.FromSeq,
		)
		if err != nil {
			return err
		}
		if moved == 0 {
			return chat_repo.ErrReplacementOwnershipLost
		}
		deleted, err = chat_repo.DeleteReplacementRecovery(txCtx, recovery.SessionID)
		if err != nil {
			return err
		}
		if deleted != 1 {
			return chat_repo.ErrReplacementOwnershipLost
		}
		return nil
	}); err != nil {
		return err
	}
	sess.ProviderSessionID = recovery.OldProviderSessionID
	sess.AgentStatus = recovery.OldAgentStatus
	sess.LastMessageAt = recovery.OldLastMessageAt
	sess.ApplyDerivedFields()
	return nil
}

func cleanupRecovery(
	ctx context.Context,
	recovery *chat_repo.ReplacementRecovery,
) error {
	recoveryCtx, cancel := RecoveryContext(ctx)
	defer cancel()
	return db.Ctx(recoveryCtx).Transaction(func(tx *gorm.DB) error {
		deleted, err := chat_repo.DeleteReplacementRecovery(
			db.WithContextDB(recoveryCtx, tx), recovery.SessionID,
		)
		if err != nil {
			return err
		}
		if deleted == 0 {
			return chat_repo.ErrReplacementOwnershipLost
		}
		return nil
	})
}

// Reconcile is the single session-level recovery boundary
// for a session that may still own a Pi replacement marker. Pi activation writes
// AgentStatus=running and the new provider session atomically with the marker, so
// that durable state keeps the gate active even if the configured backend changes.
// Callers hold the session turn lock before entering it.
func Reconcile(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
) (bool, error) {
	if sess == nil || be == nil ||
		(!be.IsPiAgent() && (sess.AgentStatus != "running" || !sess.HasProviderSession())) {
		return false, nil
	}
	recovery, err := chat_repo.FindReplacementRecoveryForSession(ctx, sess.ID)
	if err != nil || recovery == nil {
		return false, err
	}
	if recovery.State == chat_repo.ReplacementRecoveryAcknowledged {
		if sess.ProviderSessionID != recovery.NewProviderSessionID {
			return false, chat_repo.ErrReplacementOwnershipLost
		}
		return true, cleanupRecovery(ctx, recovery)
	}
	replacement := &Lifecycle{
		sessionID:        recovery.SessionID,
		fromSeq:          recovery.FromSeq,
		requestMessageID: recovery.RequestMessageID,
		recovery:         recovery,
	}
	if err := Restore(ctx, replacement, sess); err != nil {
		return false, err
	}
	return true, nil
}

func Finalize(
	ctx context.Context,
	replacement *Lifecycle,
) error {
	if replacement == nil || replacement.recovery == nil {
		return nil
	}
	recoveryCtx, cancel := RecoveryContext(ctx)
	defer cancel()
	recovery := replacement.recovery
	var acknowledgeErr error
	for range 2 {
		candidate := *recovery
		acknowledgeErr = db.Ctx(recoveryCtx).Transaction(func(tx *gorm.DB) error {
			return chat_repo.AcknowledgeReplacementRecovery(db.WithContextDB(recoveryCtx, tx), &candidate)
		})
		if acknowledgeErr == nil {
			recovery.State = chat_repo.ReplacementRecoveryAcknowledged
			break
		}
	}
	if acknowledgeErr != nil {
		return fmt.Errorf("acknowledge Pi transcript recovery: %w", acknowledgeErr)
	}
	if err := db.Ctx(recoveryCtx).Transaction(func(tx *gorm.DB) error {
		deleted, err := chat_repo.DeleteReplacementRecovery(
			db.WithContextDB(recoveryCtx, tx), recovery.SessionID,
		)
		if err != nil {
			return err
		}
		if deleted == 0 {
			return chat_repo.ErrReplacementOwnershipLost
		}
		return nil
	}); err != nil {
		return fmt.Errorf("cleanup Pi transcript recovery: %w", err)
	}
	return nil
}

func MessageHasImage(m *chat_entity.Message) bool {
	bs, err := m.GetBlocks()
	if err != nil {
		return false
	}
	for _, b := range bs {
		switch img := b.(type) {
		case blocks.ImageBlock:
			return true
		case *blocks.ImageBlock:
			if img != nil {
				return true
			}
		}
	}
	return false
}

// BackendForkAnchor 是 Regenerate / Edit 共享的"按后端类型决定 fork 锚点"分流逻辑。
// claudecode 首轮 user msg 没有 anchor 时会清空 sess.ProviderSessionID，让上层
// startTurn → runner 当作新建会话发起；Pi 只有明确失败且从未建立原生会话的首轮
// 才能无 fork 重试，已经建立过上下文的会话丢失 provider ID 后必须 fail closed。
func BackendForkAnchor(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	userMsg *chat_entity.Message,
) (string, error) {
	if sess.HasPendingFork() {
		return pendingBranchRewindAnchor(ctx, sess, be, userMsg)
	}
	if !sess.HasProviderSession() {
		if be.IsPiAgent() {
			failedFirstTurn, err := isFailedFirstPiTurn(ctx, sess, userMsg)
			if err != nil {
				return "", err
			}
			if !failedFirstTurn {
				return "", i18n.NewError(ctx, code.ChatProviderSessionGone)
			}
		}
		return "", nil
	}
	switch engine_profile_entity.BackendType(be.Type) {
	case engine_profile_entity.TypeBuiltin:
		return "", nil
	case engine_profile_entity.TypeClaudeCode:
		anchor := userMsg.ForkAnchor
		if anchor == "" {
			sess.SetProviderSession("")
		}
		return anchor, nil
	case engine_profile_entity.TypeCodex:
		return codexRollbackAnchor(ctx, sess, userMsg)
	case engine_profile_entity.TypePiAgent:
		anchor, ok := normalizedPiForkAnchor(userMsg)
		if !ok {
			return "", i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
		}
		return anchor, nil
	default:
		runner := agentruntime.RuntimeFor(engine_profile_entity.BackendType(be.Type))
		if _, ok := runner.(agentruntime.Rewinder); !ok {
			return "", i18n.NewError(ctx, code.ChatRegenerateUnsupported)
		}
		return "", nil
	}
}

// pendingBranchRewindAnchor 是「分支还没派生出自己的 CLI 会话时,重新生成 / 编辑其中一轮」
// 的锚点(spec 2026-12-04「分叉流程」第 6 步:分支里的回复同样可以重新生成和编辑)。
//
// 此刻分支的 CLI 上下文就是**源会话**到分叉点为止的那一段,所以派生点按源会话算,分两种:
//
//   - 被重写的是**复制过来**的那一段:复制时原样留着 user 消息在源会话里的锚点,由首轮
//     派生(ForkSession)从源会话在那一轮之前派生出新会话。不能沿用分叉点:那样转录截掉了
//     这一轮,agent 却还记得它。
//   - 被重写的是**分叉之后才有的**那一轮(分支自己跑出来的、失败的那一轮):这一轮从没
//     进过源会话,派生点和分支发出第一条消息时是同一个位置 —— 沿用 ResolvePendingForkAnchor,
//     待派生列原样保留。
//
// 被重写的是分支的**第一轮**时没有任何源内容要带过去:与普通会话首轮重新生成一样开一个
// 全新 CLI 会话,并清掉内存里的待派生(调用方在截断转录的同一个事务里把这两列落库清空)。
func pendingBranchRewindAnchor(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	userMsg *chat_entity.Message,
) (string, error) {
	if userMsg == nil {
		return "", i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
	}
	backendType := engine_profile_entity.BackendType(be.Type)
	switch backendType {
	case engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypePiAgent, engine_profile_entity.TypeCodex:
	default:
		return "", i18n.NewError(ctx, code.ChatRegenerateUnsupported)
	}

	// 先回答「它是不是分叉之后才有的那一轮」,再看消息身上的锚点:分支首轮派生过、却以错误
	// 收场时,CLI 照样给那一轮 user 消息记下了锚点 —— 那是**没被认领的**派生会话里的位置,
	// 源会话里没有,拿它从源会话派生每一次都必然失败。只有复制过来的消息,锚点才是源会话的。
	msgs, err := transcript_repo.Message().ListMeta(ctx, sess.ID)
	if err != nil {
		return "", operationFailedWithCause(ctx, err)
	}
	copiedEnd := branchCopiedPrefixEnd(sess, msgs)
	if userMsg.Seq > copiedEnd {
		// 这一轮只在分支里存在:从分叉点派生,待派生保留。
		return ResolvePendingForkAnchor(ctx, sess, be)
	}

	// 复制过来的那一轮:claudecode / piagent 的锚点就记在这条 user 消息上(源会话里的位置)。
	switch backendType {
	case engine_profile_entity.TypeClaudeCode:
		if userMsg.ForkAnchor != "" {
			return userMsg.ForkAnchor, nil
		}
		// 复制过来的源会话首轮:没有更早的源内容要带过去。
		sess.PendingForkProviderSessionID, sess.PendingForkAnchor = "", ""
		return "", nil
	case engine_profile_entity.TypePiAgent:
		if anchor, ok := normalizedPiForkAnchor(userMsg); ok {
			return anchor, nil
		}
		return "", i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
	}

	// codex 的派生位置是「源 thread 末尾往回丢掉几轮」:复制过来的 user 轮里从被重写那一轮
	// 起的轮数,再加上分叉那一刻源 thread 末尾之后还有的轮数(待派生锚点)。分叉之后才有
	// 的轮不在源 thread 里,一条都不能算进去 —— 算进去就会从源 thread 的分叉点之后再往回
	// 丢,派生越界(实机:源 thread 两轮、分叉点后一轮,重写分支那一轮时算出 2 > 2)。
	dropped, copied := 0, 0
	for _, m := range msgs {
		if m.Role != "user" || m.Seq > copiedEnd {
			continue
		}
		copied++
		if m.Seq >= userMsg.Seq {
			dropped++
		}
	}
	if dropped <= 0 {
		return "", i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
	}
	if dropped == copied {
		// 分支的第一轮:全新 thread。
		sess.PendingForkProviderSessionID, sess.PendingForkAnchor = "", ""
		return "", nil
	}
	pending, err := ResolvePendingForkAnchor(ctx, sess, be)
	if err != nil {
		return "", err
	}
	afterFork, err := strconv.Atoi(strings.TrimSpace(pending))
	if err != nil || afterFork < 0 {
		return "", i18n.NewError(ctx, code.ChatForkNoAnchor)
	}
	return strconv.Itoa(dropped + afterFork), nil
}

// branchCopiedPrefixEnd 交回分支转录里「分叉那一刻从源会话复制过来的那一段」的最后一条
// 消息 seq;之后的都是分叉之后分支自己跑出来的轮。判定不出复制段时交回 0。
//
// 判据是创建时间,不看源对话:复制过来的消息原样保留它们在**源会话**里的 createtime
// (chat_svc.copyMessageForFork),而分支行是分叉那一刻新建的,chat_repo.Session().Create
// 写下的 createtime 就是分叉那一刻。于是「创建时间不晚于分支行」= 分叉时就已经存在的那
// 一段,晚于它的都是分叉之后才写进来的轮。分支自己的轮至少要等用户看到分支、输入、发出,
// 不可能与分叉落在同一毫秒,所以比较取 <=,把同一毫秒判给复制段。
//
// 复用这两列是刻意的:复制段与分支自己的轮在 seq 上首尾相接,没有别的界线;按
// forked_from_message_id 回源对话查分叉点那条消息的 seq 则不行 —— 源对话一删,它的消息
// 一起没了,而这条判据只用分支自己的数据,删了照样成立。分支行只由 chat_svc.Fork 建
// (forked_from_session_id 没有第二个写入口),createtime 因此总是有值。
func branchCopiedPrefixEnd(branch *chat_entity.Session, msgs []*chat_entity.Message) int {
	if branch == nil || branch.Createtime <= 0 {
		return 0
	}
	end := 0
	for _, m := range msgs {
		if m.Seq > end && m.Createtime > 0 && m.Createtime <= branch.Createtime {
			end = m.Seq
		}
	}
	return end
}

// ResolvePendingForkAnchor 交回一条待派生的分支此刻该从源 CLI 会话的哪个位置派生。
//
// 分叉时记下的锚点只对**分叉那一刻**的源会话成立:「整段派生」(claudecode / piagent 分叉
// 最后一条回复记的空锚点)与 codex 的「分叉点之后还有几轮」都是相对源会话末尾的位置。分叉
// 之后原对话照常续聊,源会话末尾随之后移 —— 照旧派生,分支的 agent 会记得分叉点之后原对话里
// 的内容,而分支转录里没有。所以只要源对话还在、仍住在同一个 CLI 会话上,就按它此刻的转录把
// 分叉点重新定位一次(与 Fork 用同一份判据):之后若有 user 消息,位置就是它记下的锚点。
//
//   - 源对话已删,或已换到别的 CLI 会话(重新生成 / 编辑 / 会话重置):此刻的转录描述的不是
//     待派生的那个会话,只能用分叉时记下的锚点;
//   - 源对话还在同一个会话上、分叉点却已不在它的转录里(codex 原地回退掉了那一轮):那个
//     会话里已没有分叉点,派生不出分支要的上下文。
func ResolvePendingForkAnchor(
	ctx context.Context,
	branch *chat_entity.Session,
	be *engine_profile_entity.Backend,
) (string, error) {
	if !branch.HasPendingFork() {
		return "", nil
	}
	source, err := chat_repo.Session().Find(ctx, branch.ForkedFromSessionID)
	if err != nil {
		return "", operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", branch.ID), zap.Int64("forkedFromSessionId", branch.ForkedFromSessionID))
	}
	if source == nil || source.ProviderSessionID != branch.PendingForkProviderSessionID {
		return branch.PendingForkAnchor, nil
	}
	msgs, err := transcript_repo.Message().ListMeta(ctx, source.ID)
	if err != nil {
		return "", operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", branch.ID), zap.Int64("forkedFromSessionId", source.ID))
	}
	for _, m := range msgs {
		if m.ID == branch.ForkedFromMessageID {
			// 分叉点是一条早已完成的回复;源对话此刻若有一轮在跑,它在分叉点之后,由「其后
			// 第一条 user 消息的锚点还没落库」那条拒绝兜住,所以这里不需要在跑登记。
			return BranchForkAnchor(ctx, source, be, msgs, false, m)
		}
	}
	return "", i18n.NewError(ctx, code.ChatForkSourceGone)
}

func normalizedPiForkAnchor(userMsg *chat_entity.Message) (string, bool) {
	if userMsg == nil || userMsg.ForkAnchor == "" || strings.TrimSpace(userMsg.ForkAnchor) != userMsg.ForkAnchor {
		return "", false
	}
	// Entry IDs are opaque native Pi identities. Reject malformed persisted values
	// instead of trimming them into a different provider identity.
	return userMsg.ForkAnchor, true
}

func isFailedFirstPiTurn(
	ctx context.Context,
	sess *chat_entity.Session,
	userMsg *chat_entity.Message,
) (bool, error) {
	_, hasForkAnchor := normalizedPiForkAnchor(userMsg)
	if sess == nil || userMsg == nil || hasForkAnchor {
		return false, nil
	}
	// 判定只看元数据;唯一要看正文的是那条失败的 assistant,下面单独补。
	messages, err := transcript_repo.Message().ListMeta(ctx, sess.ID)
	if err != nil {
		return false, operationFailedWithCause(ctx, err)
	}
	if len(messages) != 2 {
		return false, nil
	}
	var firstUser, failedAssistant *chat_entity.Message
	for _, message := range messages {
		switch message.Role {
		case "user":
			if firstUser != nil {
				return false, nil
			}
			firstUser = message
		case "assistant":
			if failedAssistant != nil {
				return false, nil
			}
			failedAssistant = message
		default:
			return false, nil
		}
	}
	if firstUser == nil || failedAssistant == nil || firstUser.ID != userMsg.ID ||
		firstUser.Seq >= failedAssistant.Seq || strings.TrimSpace(failedAssistant.ErrorText) == "" {
		return false, nil
	}
	if err := transcript_repo.Message().FillBlocks(ctx, []*chat_entity.Message{failedAssistant}); err != nil {
		return false, operationFailedWithCause(ctx, err)
	}
	assistantBlocks, err := failedAssistant.GetBlocks()
	if err != nil {
		return false, i18n.NewError(ctx, code.ChatBlocksMalformed)
	}
	if len(assistantBlocks) != 0 {
		return false, nil
	}
	return true, nil
}

func codexRollbackAnchor(ctx context.Context, sess *chat_entity.Session, userMsg *chat_entity.Message) (string, error) {
	// 只数 user 轮次,元数据就够,不补正文。
	msgs, err := transcript_repo.Message().ListMeta(ctx, sess.ID)
	if err != nil {
		return "", operationFailedWithCause(ctx, err)
	}
	numTurns := 0
	for _, m := range msgs {
		if m.Seq >= userMsg.Seq && m.Role == "user" {
			numTurns++
		}
	}
	if numTurns <= 0 {
		return "", i18n.NewError(ctx, code.ChatRegenerateNoUserAnchor)
	}
	return strconv.Itoa(numTurns), nil
}

// forkErrors 是本包的错误报告口。CallerSkip=1 抵消下面那层薄 wrapper,
// 让日志的 caller 字段仍然指向真正的业务调用点。
var forkErrors = svcerr.Reporter{LogMessage: "chat_svc.transcriptfork: operation failed", CallerSkip: 1}

func operationFailedWithCause(ctx context.Context, cause error, fields ...zap.Field) error {
	return forkErrors.OperationFailedWithCause(ctx, cause, fields...)
}

// BranchForkPoint 是一条消息作为「分叉点」时的资格与锚点(spec 2026-12-04「分叉入口与
// 可见性」):chat_svc.Fork 用它决定能不能分叉、首轮从哪儿派生;LoadSession 用它给每条
// 回复打 Forkable,让分叉图标只在 Fork 会接受的那些回复上出现 —— 两处是同一个答案,
// 不是两份判据。
type BranchForkPoint struct {
	// Forkable 为真时 Anchor 是首轮派生要用的位置:空串 = 整段 provider 会话派生
	// (claudecode / piagent 分叉最后一条回复),builtin 恒为空(直接用复制过来的转录)。
	Forkable bool
	Anchor   string
	// UntilNextTurn 为真表示这份资格只到下一轮开始为止:位置是「CLI 会话的末尾」(claudecode /
	// piagent 整段派生)。新一轮一开始末尾就后移,而那一轮 user 消息上的锚点要等它收尾才落库,
	// 其间这条回复定不下位置。前端在有轮在跑时据此收起图标(它的列表轮中不重拉)。
	UntilNextTurn bool
	// Code 是 Forkable 为假时的业务错误码,Fork 直接把它翻成 i18n 错误。
	Code int
}

// BranchForkAnchor 回答「按 at 这条回复分叉时,首轮要从 CLI 会话的哪个位置派生」。
// msgs 必须是按 seq 升序的消息元数据(transcript_repo.Message().ListMeta 的形状);
// turnRunning 报告这条会话此刻有没有一轮在跑,由宿主从它的轮次登记表给出 —— 不能拿
// agent_status 或耗时代替:导入的历史消息没有写耗时,而崩溃后没清掉的 running 会一直
// 留在会话行上。
func BranchForkAnchor(
	ctx context.Context,
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	msgs []*chat_entity.Message,
	turnRunning bool,
	at *chat_entity.Message,
) (string, error) {
	if at == nil {
		return "", i18n.NewError(ctx, code.ChatForkNoAnchor)
	}
	for i, point := range BranchForkPoints(sess, be, msgs, turnRunning) {
		if msgs[i] != at && (at.ID <= 0 || msgs[i].ID != at.ID) {
			continue
		}
		if !point.Forkable {
			return "", i18n.NewError(ctx, point.Code)
		}
		return point.Anchor, nil
	}
	return "", i18n.NewError(ctx, code.ChatForkNoAnchor)
}

// BranchForkPoints 一次过判定整条会话里每条消息作为分叉点的资格,结果与 msgs 对齐。
// 它只读传进来的元数据:不查库、不碰块表,所以 LoadSession 给一整条转录打 Forkable
// 是一次从尾向头的扫描(O(消息数)),而不是每条回复再扫一遍。
func BranchForkPoints(
	sess *chat_entity.Session,
	be *engine_profile_entity.Backend,
	msgs []*chat_entity.Message,
	turnRunning bool,
) []BranchForkPoint {
	points := make([]BranchForkPoint, len(msgs))
	if len(msgs) == 0 {
		return points
	}
	var backendType engine_profile_entity.BackendType
	if be != nil {
		backendType = engine_profile_entity.BackendType(be.Type)
	}
	// 从尾向头一次扫出「其后第一条 user 消息上记的锚点」与「其后的 user 消息条数」。
	// 锚点只在下一条 user 消息上:它记的正是「到它前面那条回复为止」在 CLI 会话里的位置。
	// 同一趟再记「到下一条 user 消息之前有没有自主续轮」:自主续轮(TurnTrigger 非空,CLI
	// 自己起的一轮)不经过 user 消息,它的内容落在分叉点与下一条 user 的锚点之间 —— 从那个
	// 锚点派生会把分叉点之后的这一轮带进分支。供应商切换 notice 这类旁白行是用户发起的
	// (TurnTrigger 为空)、不进 CLI 会话,不算。
	//
	// 挨在一起的几条 user 消息合起来算一轮,锚点取其中第一个有的:前面没有锚点的是上一轮收尾时
	// 才报告的插话(chat_svc.persistTrailingSteers),它们在 CLI 会话里属于上一轮。同理,末尾
	// 那几条后面没有回复、自己也没有锚点的不算「之后的一轮」。
	nextUserAnchor := make([]string, len(msgs))
	usersAfter := make([]int, len(msgs))
	autoTurnBeforeNextUser := make([]bool, len(msgs))
	nextAnchor, users, autoTurn := "", 0, false
	replied, counted := false, false
	for i := len(msgs) - 1; i >= 0; i-- {
		nextUserAnchor[i], usersAfter[i], autoTurnBeforeNextUser[i] = nextAnchor, users, autoTurn
		switch {
		case msgs[i].Role != "user":
			replied, counted = true, false
			autoTurn = autoTurn || msgs[i].TurnTrigger != ""
		case !counted && (replied || msgs[i].ForkAnchor != ""):
			nextAnchor, users, autoTurn, counted = msgs[i].ForkAnchor, users+1, false, true
		case counted && msgs[i].ForkAnchor != "":
			nextAnchor = msgs[i].ForkAnchor
		}
	}
	for i, m := range msgs {
		points[i] = branchForkPointAt(sess, backendType, m, turnRunning,
			nextUserAnchor[i], usersAfter[i], autoTurnBeforeNextUser[i])
	}
	return points
}

// ReportedRows 交回 run(紧跟在某条回复之后、下一条回复之前的那几条 user 消息)里属于这条回复
// 那一轮的:收尾时才报告的插话,分叉时跟着回复一起复制。last 为真时后面再没有回复。run 的正文
// 要先补齐:后面还有回复、又都没记锚点时(codex 与内置后端),只认得出带注记的。
func ReportedRows(run []*chat_entity.Message, last bool) []*chat_entity.Message {
	if opener := slices.IndexFunc(run, func(m *chat_entity.Message) bool { return m.ForkAnchor != "" }); opener >= 0 {
		return run[:opener]
	}
	if last {
		return run
	}
	for i, m := range run {
		if transcript.UserMessageSource(m.BlocksJSON).Note == "" {
			return run[:i]
		}
	}
	return run
}

// branchForkPointAt 是单条消息的判据。nextUserAnchor / usersAfter / autoTurnBeforeNextUser
// 是 BranchForkPoints 扫出来的预计算值,免得每条消息再扫一遍整条转录。
//
// 「之后没有 user 消息」(usersAfter == 0)是这条回复在 CLI 会话末尾的判据,而不是「它是
// 转录最后一行」:两轮之间 / 轮中切换模型会在末尾追加旁白行(assistant 角色、只有 notice
// 块,元数据上认不出来),它们不进 CLI 会话。同理,有一轮在跑时最后一条 user 之后的回复都
// 属于这一轮 —— 旁白行混在其中也一样,不必从元数据里认出「哪一条在生成」。
func branchForkPointAt(
	sess *chat_entity.Session,
	backendType engine_profile_entity.BackendType,
	m *chat_entity.Message,
	turnRunning bool,
	nextUserAnchor string,
	usersAfter int,
	autoTurnBeforeNextUser bool,
) BranchForkPoint {
	switch {
	case m.Role != "assistant":
		return BranchForkPoint{Code: code.ChatForkNotAssistant}
	case strings.TrimSpace(m.ErrorText) != "":
		return BranchForkPoint{Code: code.ChatForkMessageFailed}
	case turnRunning && usersAfter == 0:
		return BranchForkPoint{Code: code.ChatForkTurnRunning}
	case !branchForkSupported(backendType):
		return BranchForkPoint{Code: code.ChatForkUnsupported}
	case backendType == engine_profile_entity.TypeBuiltin:
		// 内置后端没有 provider 会话可派生:新对话直接用复制过来的转录当历史。
		return BranchForkPoint{Forkable: true}
	case !sess.HasProviderSession():
		// 没有原 CLI 会话就没有可派生的来源。
		return BranchForkPoint{Code: code.ChatForkNoAnchor}
	case autoTurnBeforeNextUser:
		// 分叉点之后、下一条 user 之前还有一轮自主续轮:CLI 会话里没有「刚好到这条回复为止」
		// 的位置可派生(spec「分叉入口与可见性」:定不下锚点就不给分叉)。
		return BranchForkPoint{Code: code.ChatForkNoAnchor}
	case usersAfter == 0 && backendType != engine_profile_entity.TypeCodex:
		// claudecode / piagent 分叉最后一条回复 = 整段派生,不需要位置。codex 不用这个
		// 约简:它的位置是一个「之后还有几轮」的十进制数,整段派生就是 "0"(runtime 那侧
		// 把 0 当成没带 lastTurnId)。
		return BranchForkPoint{Forkable: true, UntilNextTurn: true}
	case backendType == engine_profile_entity.TypeCodex:
		// codex 的派生位置按「分叉点之后的轮数」表达(runtime 那边翻成 thread/fork 的
		// lastTurnId),所以这里只数 user 消息。
		return BranchForkPoint{Forkable: true, Anchor: strconv.Itoa(usersAfter)}
	}
	// claudecode / piagent:位置取分叉点之后第一条 user 消息上的锚点。
	anchor := nextUserAnchor
	if backendType == engine_profile_entity.TypePiAgent && (anchor == "" || strings.TrimSpace(anchor) != anchor) {
		// Pi 的 entry id 是不透明的原生身份,不接受脏值(与 Regenerate 同一道)。
		anchor = ""
	}
	if anchor == "" {
		return BranchForkPoint{Code: code.ChatForkNoAnchor}
	}
	return BranchForkPoint{Forkable: true, Anchor: anchor}
}

// branchForkSupported 是「这个后端能不能分叉」的唯一一处判据(spec 决策 5:
// Claude Code、Codex、Pi、内置;ACP / Hermes / OpenClaw 不出现分叉入口)。
func branchForkSupported(backendType engine_profile_entity.BackendType) bool {
	switch backendType {
	case engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex,
		engine_profile_entity.TypePiAgent, engine_profile_entity.TypeBuiltin:
		return true
	default:
		return false
	}
}
