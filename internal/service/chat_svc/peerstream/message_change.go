package peerstream

import (
	"context"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// PublishMessageChange 把一条已落库的消息被**轮外改写**之后变了的持久帧,以新的持久序号重新发出。
//
// 轮外改写指不随任何一轮发布的那些写入:更早消息里的派遣卡被迟到的完成翻转、被恢复推回运行、
// 被停止或进程退出收尾、写回空闲期的进度与步骤。编号台账只按位置记号,不在这里取号的话,
// 内容变了号却还是旧的 —— server 的会话副本只取游标之后的号、网页丢弃已有的号,两边都看不到
// 这次改动(规格 2026-12-01「同步到网页」,决策 11)。
//
// before 是改写之前读出的那一份,after 是改写落库之后的那一份。两份按帧位置比内容指纹,只有
// 变了的帧(以及新增的位置)取号;内容没变就一个号都不取。
//   - 有对端 attach 着:这批帧随即排给它们,号接在宇宙末尾。
//   - 没人 attach:号照样落进台账。下一次 attach 装前缀时按位置取回的就是这个新号,它排在
//     对端游标之后,所以重连的网页与 server 的会话副本都拉得到。
//
// 帧仍按原位置投影(同一张卡还是那条 SubagentDone),对端据此原地更新原消息里的那张卡,不另起
// 一行。只比定稿的帧(轮内 checkpoint 的口径):原消息若恰是还在长的那一行,结尾的正文块与
// 消息级派生帧留给那一轮自己的收口去发,在这里提前取号会让对端收到两份同一段内容。
func (s *Publisher) PublishMessageChange(ctx context.Context, sessionID int64, before, after *chat_entity.Message) {
	if sessionID <= 0 || before == nil || after == nil {
		return
	}
	if s.publishChangeLive(ctx, sessionID, before, after, nil) {
		return
	}
	// 投影只为比内容、取位置,这批帧不发出去,对话身份用不上。
	changed := changedFrames(ctx, "", before, after)
	if len(changed) == 0 {
		return
	}
	seqs, ok := allocateFrameSeqs(ctx, sessionID, after.ID, changed)
	if !ok {
		return
	}
	// 取号期间可能有人 attach:它装前缀时若已读到这些号,就什么都不用做;若在取号落库之前就
	// 装完了,它手里是新内容配旧号 —— 游标已过旧号的对端看不到,得在它的宇宙里再发一次。
	s.publishChangeLive(ctx, sessionID, before, after, seqs)
}

// publishChangeLive 在这条会话已有一份装好前缀的宇宙时,把 before → after 变了的帧取号并排给
// 订阅者,交回是否由它处理了(没有这样一份宇宙时交回 false)。numbered 是调用方已在台账里取到
// 的号:宇宙的日志里已有它们,说明装前缀时已经读到,不再重发。
func (s *Publisher) publishChangeLive(
	ctx context.Context, sessionID int64, before, after *chat_entity.Message, numbered []int64,
) bool {
	value, ok := s.peerPublications.Load(sessionID)
	if !ok {
		return false
	}
	publication := value.(*peerSessionPublication)
	publication.publishMu.Lock()
	defer publication.publishMu.Unlock()

	publication.mu.Lock()
	live := publication.initialized && !publication.closed
	installed := live && len(numbered) > 0 && historyHolds(publication, numbered)
	publication.mu.Unlock()
	if !live {
		return false
	}
	if installed {
		return true
	}
	changed := changedFrames(ctx, publication.conversationID, before, after)
	if len(changed) == 0 {
		return true
	}
	if seqs, ok := allocateFrameSeqs(ctx, sessionID, after.ID, changed); ok {
		s.appendDurable(publication, changed, seqs)
	}
	return true
}

// historyHolds 报告 seqs 是否都已在这份宇宙的日志里。调用方持 publication.mu。
func historyHolds(publication *peerSessionPublication, seqs []int64) bool {
	held := 0
	for _, frame := range publication.history {
		if slices.Contains(seqs, frame.Seq) {
			held++
		}
	}
	return held == len(seqs)
}

// changedFrames 交回 after 里相对 before 内容变了的定稿帧(含新增的位置)。
func changedFrames(ctx context.Context, conversationID string, before, after *chat_entity.Message) []transcript.KeyedFrame {
	previous, err := transcript.ProjectKeyedMessage(conversationID, before)
	if err == nil {
		var current []transcript.KeyedFrame
		current, err = transcript.ProjectKeyedMessage(conversationID, after)
		if err == nil {
			// 台账种成「改写前的那一份已经全部发过」:它确实发过,或在下一次 attach 时按位置取回旧号。
			seeded := transcript.NewFramePublisher()
			seeded.Commit(previous)
			return seeded.Pending(current, false)
		}
	}
	logger.Ctx(ctx).Warn("chat_svc: project changed message failed; frames withheld",
		zap.Int64("messageId", after.ID), zap.Error(err))
	return nil
}
