package daemon

import (
	"context"
	"errors"
	"fmt"

	dbpkg "github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// usageBook 是 handlers.UsagePort 的 daemon 级实现:先把用量记进本实例的账本(与桌面端共用
// usage_svc),再把由此新入账的各笔取号、发给会话的对端。
//
// 转发的是账本行,不是后端报出的读数:累计读数只在这里结算一次,两边的条目、时刻因此逐笔相同。
// 帧由账本行投影(usageFrames),与转录帧同一本编号台账 —— 断线、重启、取号失败都由补齐接住,
// 不需要另一条补发的路。
type usageBook struct {
	db      *gorm.DB
	backlog *backlogMemo
	// self 是这台 agentred 的指纹:由它自己上报的那几笔,帧上写的就是它。
	self devicefp.Carrier
}

var _ handlers.UsagePort = usageBook{}

// Book 实现 handlers.UsagePort。
func (b usageBook) Book(
	ctx context.Context, by usage_svc.Attribution, entries []usage.Entry, publish func(frame wire.EventFrame),
) error {
	ctx = dbpkg.WithContextDB(ctx, b.db)
	sessionID, err := session_repo.Session().LocalID(ctx, by.ConversationID)
	if err != nil || sessionID == 0 {
		// 会话行读不出或还没建成:照样入账,帧留给下一次补齐编号。
		return errors.Join(err, usage_svc.Ledger().Record(ctx, by, entries))
	}
	frames, err := b.bookAndNumber(ctx, sessionID, by, entries)
	for _, frame := range frames {
		publish(frame.Frame)
	}
	return err
}

// bookAndNumber 在这条会话的取号锁下入账并取号:锁外的补齐读侧看不到「入了账还没取号」的行,
// 同一笔因此不会被编两次号。
func (b usageBook) bookAndNumber(
	ctx context.Context, sessionID int64, by usage_svc.Attribution, entries []usage.Entry,
) ([]transcript.KeyedFrame, error) {
	defer lockFrameNumbering(sessionID)()
	ledger := usage_svc.Ledger()
	last, err := ledger.LastBookedID(ctx, by.ConversationID)
	if err != nil {
		b.backlog.forget(sessionID)
		return nil, errors.Join(err, ledger.Record(ctx, by, entries))
	}
	// 一批里有几笔不合格时其余的已经入账,所以不论成败都往下读。
	booked := ledger.Record(ctx, by, entries)
	frames, err := usageFrames(ctx, by.ConversationID, last, b.self)
	if err != nil || len(frames) == 0 {
		if err != nil {
			b.backlog.forget(sessionID)
		}
		return nil, errors.Join(booked, err)
	}
	keys := make([]transcript.FrameKey, len(frames))
	for i := range frames {
		keys[i] = frames[i].Key
	}
	seqs, err := transcript_repo.FrameSeq().Allocate(ctx, sessionID, keys)
	if err != nil || len(seqs) != len(frames) {
		b.backlog.forget(sessionID)
		return nil, errors.Join(booked, fmt.Errorf("number %d usage frames, got %d: %w", len(frames), len(seqs), err))
	}
	for i := range frames {
		frames[i].Frame.Seq = seqs[i]
	}
	return frames, booked
}

// usageFrames 把一条会话里主键大于 afterID 的账本行投影成持久帧(不取号)。
func usageFrames(ctx context.Context, conversationID string, afterID int64, self devicefp.Carrier) ([]transcript.KeyedFrame, error) {
	rows, err := usage_svc.Ledger().BookedAfter(ctx, conversationID, afterID)
	if err != nil {
		return nil, err
	}
	frames := make([]transcript.KeyedFrame, 0, len(rows))
	for _, row := range rows {
		frames = append(frames, transcript.KeyedUsage(conversationID, row.ID, row.Recorded(self)))
	}
	return frames, nil
}
