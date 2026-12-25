package chat_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// delivered_steer.go:一条送达的插话怎么变成转录里的一行。在哪里断开这一轮由两个宿主共用的
// transcript.SplitsBefore 判定。

// steerUserMessage 把一条送达的插话编成还没落库的 user 行:文字、图片、来源、注记都在里面。
func steerUserMessage(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, steer agentruntime.ConsumedSteer, origin *agentruntime.TurnOrigin,
) (*chat_entity.Message, error) {
	msg := &chat_entity.Message{SessionID: sess.ID, DeviceFingerprint: be.DeviceFingerprint, Role: "user"}
	if err := msg.SetBlocks(userBlocksForSend(steer.Text, steerAttachments(steer))); err != nil {
		return nil, fmt.Errorf("set delivered message blocks: %w", err)
	}
	source := transcript.SourceOf(steer)
	source.Origin = origin
	stamped, err := transcript.StampUserMessage(msg.BlocksJSON, source)
	if err != nil {
		return nil, err
	}
	msg.BlocksJSON = stamped
	return msg, nil
}

// createSteerRows 从 seq 起给每条插话落一行。调用方在事务里。
func (s *chatSvc) createSteerRows(
	txCtx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, seq int, steers []agentruntime.ConsumedSteer,
) ([]*chat_entity.Message, error) {
	rows := make([]*chat_entity.Message, 0, len(steers))
	for i, steer := range steers {
		msg, err := steerUserMessage(sess, be, steer, s.queuedDisplayOrigin(sess.ID, steer.QueuedID))
		if err != nil {
			return nil, err
		}
		msg.Seq = seq + i
		if err := transcript_repo.Message().Create(txCtx, msg); err != nil {
			return nil, err
		}
		rows = append(rows, msg)
	}
	return rows, nil
}

func chatMessagesForEvent(sess *chat_entity.Session, msgs []*chat_entity.Message) []ChatMessage {
	out := make([]ChatMessage, 0, len(msgs))
	for _, msg := range msgs {
		if cm := chatMessageForEvent(sess, msg); cm != nil {
			out = append(out, *cm)
		}
	}
	return out
}

// precedeReply 把插话记在 reply 前面：reply 还没开口，在它这里断开只会留下一条空回复。reply 挪到
// 末尾接着用，已经记在它上面的用量与计时都还在。交回发给界面的事件；没有可记的插话时为 nil。
func (s *chatSvc) precedeReply(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend,
	reply *chat_entity.Message, steers []agentruntime.ConsumedSteer,
) (*ChatStreamEvent, error) {
	steers = s.withQueuedDetails(sess.ID, nonEmptyConsumedSteers(steers))
	if len(steers) == 0 {
		return nil, nil
	}
	var rows []*chat_entity.Message
	seq := reply.Seq
	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		next, err := transcript_repo.Message().NextSeq(txCtx, sess.ID)
		if err != nil {
			return err
		}
		if rows, err = s.createSteerRows(txCtx, sess, be, next, steers); err != nil {
			return err
		}
		reply.Seq = next + len(rows)
		if err := transcript_repo.Message().UpsertBlocks(txCtx, reply, nil, -1); err != nil {
			return err
		}
		sess.LastMessageAt = time.Now().UnixMilli()
		return chat_repo.Session().Update(txCtx, sess)
	}); err != nil {
		reply.Seq = seq
		return nil, err
	}
	s.takeSteers(sess.ID, steers)
	for _, msg := range rows {
		_, _ = s.publishPeerMessageFrames(ctx, sess.ID, msg, true)
	}
	return &ChatStreamEvent{
		Kind:             StreamSteerConsumed,
		QueuedIDs:        consumedSteerIDs(steers),
		UserMessages:     chatMessagesForEvent(sess, rows),
		AssistantMessage: chatMessageForEvent(sess, reply),
	}, nil
}

// persistTrailingSteers 记下到这一轮收口才报告、之后再没有内容的插话:排在收口的 closed 之后,
// 不为它们另开一条空回复。交回写给界面的那几行。
//
// 写不进去只能记下来:它们已经从引擎的队列里取走了。用户打的字见 steersNotWritten。
func (s *chatSvc) persistTrailingSteers(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, stream string,
	closed *chat_entity.Message, steers []agentruntime.ConsumedSteer,
) []ChatMessage {
	steers = s.withQueuedDetails(sess.ID, nonEmptyConsumedSteers(steers))
	if len(steers) == 0 {
		return nil
	}
	var rows []*chat_entity.Message
	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		seq, err := transcript_repo.Message().NextSeq(txCtx, sess.ID)
		if err != nil {
			return err
		}
		rows, err = s.createSteerRows(txCtx, sess, be, seq, steers)
		return err
	}); err != nil {
		logger.Ctx(ctx).Error("chat_svc.persistTrailingSteers: persist failed; delivered messages missing from the transcript",
			zap.Int64("sessionId", sess.ID), zap.Int64("assistantMsgId", closed.ID), zap.Int("count", len(steers)), zap.Error(err))
		s.steersNotWritten(sess.ID, steers)
		return nil
	}
	s.takeSteers(sess.ID, steers)
	for _, msg := range rows {
		_, _ = s.publishPeerMessageFrames(ctx, sess.ID, msg, true)
	}
	events := chatMessagesForEvent(sess, rows)
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:                     StreamSteerConsumed,
		QueuedIDs:                consumedSteerIDs(steers),
		PreviousAssistantMessage: chatMessageForEvent(sess, closed),
		UserMessages:             events,
	})
	return events
}

// steerIdle 在攒着的插话该断开、却一直没有下一帧时到点,见 transcript.SteerSettleDelay;不该断开时
// 为 nil(select 里永远等不到)。
func steerIdle(pending []agentruntime.ConsumedSteer, acc *turn.Accumulator) <-chan time.Time {
	if !transcript.SplitsWhenIdle(pending, acc.HasOpenToolUse()) {
		return nil
	}
	return time.After(transcript.SteerSettleDelay)
}

// durableUserRow 记着持久帧里最近那条用户消息认领成了什么,它的图片跟在后面单独到。
type durableUserRow struct {
	// claimed 为假:后面到的图不属于我们要落的消息(这一轮自己那条提问,派发时已经落过)。
	claimed bool
	// messageID 是它落成的那一行;还攒着没落时为 0。
	messageID int64
	// msg 是这一轮手上的那一行(有的话):图片补进库里之后它也要跟上,收尾还会整行写回。
	msg *chat_entity.Message
}

// landed 记下认领的那条消息落成了 payload 里的最后一行。
func (r *durableUserRow) landed(payload *ChatStreamEvent) {
	if r.claimed && len(payload.UserMessages) > 0 {
		r.messageID = payload.UserMessages[len(payload.UserMessages)-1].ID
	}
}

// attachDurableImage 把一张随后才到的图片接到它自己那条消息上:还攒着就补进去,已经落成一行就
// 补进那一行 —— 图片大、线路慢时,模型开口会先到。current 是此刻在写的 assistant 行。
func (s *chatSvc) attachDurableImage(
	ctx context.Context, sess *chat_entity.Session, stream string, current *chat_entity.Message,
	pending []agentruntime.ConsumedSteer, row durableUserRow, image blocks.ImageBlock,
) {
	switch {
	case !row.claimed:
	case row.messageID == 0:
		if len(pending) > 0 {
			last := &pending[len(pending)-1]
			last.Blocks = agentruntime.SteerBlocks(last.Text, append(last.Images(), image))
		}
	default:
		if err := s.appendUserImage(ctx, sess, stream, current, row, image); err != nil {
			logger.Ctx(ctx).Error("chat_svc.attachDurableImage: persist failed; image missing from the transcript",
				zap.Int64("sessionId", sess.ID), zap.Int64("messageId", row.messageID), zap.Error(err))
		}
	}
}

func (s *chatSvc) appendUserImage(
	ctx context.Context, sess *chat_entity.Session, stream string, current *chat_entity.Message, row durableUserRow, image blocks.ImageBlock,
) error {
	msg, err := transcript_repo.Message().Find(ctx, row.messageID)
	if err != nil {
		return err
	}
	if msg == nil {
		return fmt.Errorf("message %d not found", row.messageID)
	}
	// 直接改落库的块,不解码重编:盖在第一块里的来源与注记不在块类型的字段里。
	var stored []blocks.StoredBlock
	if err := json.Unmarshal([]byte(msg.BlocksJSON), &stored); err != nil {
		return err
	}
	encoded, err := blocks.Encode(image)
	if err != nil {
		return err
	}
	body, err := json.Marshal(append(stored, encoded))
	if err != nil {
		return err
	}
	msg.BlocksJSON = string(body)
	rows := []*transcript_entity.MessageBlock{transcript_entity.BlockRow(msg.ID, len(stored), encoded)}
	if err := transcript_repo.Message().UpsertBlocks(ctx, msg, rows, -1); err != nil {
		return err
	}
	if row.msg != nil {
		row.msg.BlocksJSON, row.msg.Updatetime = msg.BlocksJSON, msg.Updatetime
	}
	_, _ = s.publishPeerMessageFrames(ctx, sess.ID, msg, true)
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:             StreamSteerConsumed,
		UserMessages:     chatMessagesForEvent(sess, []*chat_entity.Message{msg}),
		AssistantMessage: chatMessageForEvent(sess, current),
	})
	return nil
}
