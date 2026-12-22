package chat_svc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/view"
)

// live_snapshot.go:中途打开一条正在跑的会话时,把这一轮已有的内容补给界面。
//
// 库里只有上一次 checkpoint 之前的部分,之后说的话、正在跑的命令只在这一轮的累加器里。
// 它们不能随 LoadSession 交回:界面要等响应回来才订阅得上这条流,而 Wails 不给迟到的订阅者
// 重放,响应与订阅之间的输出就丢了。于是反过来 —— 界面先订阅,再请求;快照与增量走同一条
// 流,由同一条事件循环发出,次序天然正确,不需要编号对账。
//
// 请求因此交给事件循环去答,而不是在调用方的 goroutine 上抓锁取:
//   - 自主续轮的可变状态只有它自己的事件循环在碰,没有锁可抓;
//   - 远端那一路的预览帧先进一条队列。在队列之外取快照,持久帧可能已把还没呈现的那几帧
//     含进去,它们随后再呈现一遍就重复了。只有事件循环能先把队列呈现完。

// liveStream 是一条有轮次在跑的 per-turn 流的登记。收尾时接着跑的下一轮沿用同一条流、共用
// 同一份登记,所以两轮之间到的请求由下一轮来答。
type liveStream struct {
	sessionID int64
	name      string
	// snapshots 容量为 1:还没答的请求只需要一个,那一份快照对此前订阅上的界面都成立。
	snapshots chan struct{}

	// 以下由 liveStreamRegistry.mu 守。
	refs int
	// messageIDs 是这条流写过的 assistant 行:中途插话会换到新的一行,流名不变。
	messageIDs map[int64]struct{}
	registry   *liveStreamRegistry
}

type liveStreamRegistry struct {
	mu      sync.Mutex
	streams map[string]*liveStream
}

// openLiveStream 登记 stream 上有一轮在跑,messageID 是它此刻写的 assistant 行。交回的函数
// 撤销这一次登记,可重复调用。
func (s *chatSvc) openLiveStream(sessionID int64, stream string, messageID int64) (*liveStream, func()) {
	r := &s.liveStreams
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.streams[stream]
	if l == nil {
		l = &liveStream{
			sessionID: sessionID, name: stream, registry: r,
			snapshots: make(chan struct{}, 1), messageIDs: map[int64]struct{}{},
		}
		if r.streams == nil {
			r.streams = map[string]*liveStream{}
		}
		r.streams[stream] = l
	}
	l.refs++
	l.messageIDs[messageID] = struct{}{}
	var once sync.Once
	return l, func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if l.refs--; l.refs == 0 {
				delete(r.streams, stream)
			}
		})
	}
}

// moveTo 记下这条流换到了新的 assistant 行。
func (l *liveStream) moveTo(messageID int64) {
	if l == nil {
		return
	}
	l.registry.mu.Lock()
	defer l.registry.mu.Unlock()
	l.messageIDs[messageID] = struct{}{}
}

// requests 是待答的快照请求;还没登记时交回 nil(select 里永远等不到)。
func (l *liveStream) requests() <-chan struct{} {
	if l == nil {
		return nil
	}
	return l.snapshots
}

// activeStream 是 LoadSession 交给界面去订阅的流名,没有轮次在跑时为空。
//
// 流名取自登记而不是由末条 assistant 拼出来:中途插过话的一轮已经换了行、流名却还是开头那
// 一条,拼出来的名字上没有人发事件。登记里没有(这一轮还没起跑)时两者一致。
func (s *chatSvc) activeStream(activeTurn bool, sessionID int64, msgs []*chat_entity.Message) string {
	fallback := activeStreamName(activeTurn, sessionID, msgs)
	if fallback == "" {
		return ""
	}
	messageID := msgs[view.LastTurnAssistantIndex(msgs)].ID
	r := &s.liveStreams
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, l := range r.streams {
		if _, ok := l.messageIDs[messageID]; ok && l.sessionID == sessionID {
			return name
		}
	}
	return fallback
}

// RequestLiveSnapshot 见 ChatSvc。那条流上没有轮次在跑时什么都不做:还没起跑的,内容会作为
// 增量全部到达;已经结束的,界面收到终态后会取回完整内容。
func (s *chatSvc) RequestLiveSnapshot(ctx context.Context, req *RequestLiveSnapshotRequest) (*RequestLiveSnapshotResponse, error) {
	if req == nil || req.SessionID <= 0 || req.Stream == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	s.liveStreams.mu.Lock()
	l := s.liveStreams.streams[req.Stream]
	s.liveStreams.mu.Unlock()
	if l == nil || l.sessionID != req.SessionID {
		return &RequestLiveSnapshotResponse{}, nil
	}
	select {
	case l.snapshots <- struct{}{}:
	default: // 已有一个没答,它对这次也成立
	}
	return &RequestLiveSnapshotResponse{}, nil
}

// emitLiveSnapshot 在本轮的流上发一份快照。由事件循环在 mu 下调用。
func (t *turnRun) emitLiveSnapshot(ctx context.Context) {
	if t.previews != nil {
		t.drainPreviews(ctx)
	}
	t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc)
}

// emitLiveSnapshot 同 turnRun 的那一个。懒开的一轮还没落行时没有流,也就没有请求会到这里。
func (t *autonomousTurnRun) emitLiveSnapshot(ctx context.Context) {
	if t.previews != nil {
		t.drainPreviews(ctx)
	}
	t.svc.emitLiveSnapshot(ctx, t.sess, t.stream, t.assistantMsg, t.acc, t.previewAcc)
}

// emitLiveSnapshot 发一份快照。preview 是远端执行时用于呈现的那只累加器,本机为 nil。
func (s *chatSvc) emitLiveSnapshot(
	ctx context.Context, sess *chat_entity.Session, stream string, msg *chat_entity.Message, acc, preview *turn.Accumulator,
) {
	settled, thinking, text := acc.Parts()
	if preview != nil {
		settled, thinking, text = presentedParts(preview, settled, thinking, text)
	}
	encoded, err := json.Marshal(ProjectBlocks(settled))
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.emitLiveSnapshot: encode blocks failed",
			zap.Int64("sessionId", sess.ID), zap.String("stream", stream), zap.Error(err))
		return
	}
	row := chatMessageForEvent(sess, msg)
	if row != nil {
		row.Blocks = []ChatBlock{}
	}
	s.emitter.Emit(ctx, stream, ChatStreamEvent{
		Kind:             StreamLiveSnapshot,
		AssistantMessage: row,
		LiveSnapshot:     &ChatLiveSnapshot{Blocks: encoded, Thinking: thinking, Text: text},
	})
}

// presentedParts 从远端一轮的两份内容里取界面该看到的那一份。
//
// 呈现用的 preview 逐字最全,一直连着时它就是答案。但预览帧丢了不补(断线、队列满、续接一轮
// 早已开跑的),那时它中间缺一段,而持久帧攒成的 durable 会把那一段补齐:以 durable 为主,
// 再接上 preview 里还没定稿的部分。两者都有的块认 id;没有 id 的正文只取最后一个共有块之后
// 的,并去掉 durable 已经含有的。
func presentedParts(
	preview *turn.Accumulator, durable []cagoblocks.ContentBlock, durableThinking, durableText string,
) (settled []cagoblocks.ContentBlock, thinking, text string) {
	shown, thinking, text := preview.Parts()
	if durableThinking != "" {
		durable = append(durable, &cagoblocks.ThinkingBlock{Text: durableThinking})
	}
	if durableText != "" {
		durable = append(durable, &cagoblocks.TextBlock{Text: durableText})
	}
	if presentsAll(shown, thinking, text, durable) {
		return shown, thinking, text
	}

	durableAt := make(map[string]int, len(durable))
	for i, b := range durable {
		if key := blockIdentity(b); key != "" {
			durableAt[key] = i
		}
	}
	lastShared, durableTailFrom := -1, 0
	for i, b := range shown {
		if at, ok := durableAt[blockIdentity(b)]; ok {
			lastShared, durableTailFrom = i, at+1
		}
	}
	knownThinking, knownText := proseOf(durable[durableTailFrom:])

	settled = durable
	for i, b := range shown {
		if key := blockIdentity(b); key != "" {
			if _, ok := durableAt[key]; !ok {
				settled = append(settled, b)
			}
			continue
		}
		if i <= lastShared {
			continue
		}
		blockThinking, blockText := proseOf([]cagoblocks.ContentBlock{b})
		if blockThinking == "" && blockText == "" {
			if !hasType(durable[durableTailFrom:], b.Type()) {
				settled = append(settled, b)
			}
			continue
		}
		if rest := unseen(knownThinking, blockThinking); rest != "" {
			settled = append(settled, &cagoblocks.ThinkingBlock{Text: rest})
		}
		if rest := unseen(knownText, blockText); rest != "" {
			settled = append(settled, &cagoblocks.TextBlock{Text: rest})
		}
	}
	return settled, unseen(knownThinking, thinking), unseen(knownText, text)
}

// presentsAll 报 shown(连同还没落块的尾巴)是否已含 durable 的全部内容。
func presentsAll(shown []cagoblocks.ContentBlock, thinking, text string, durable []cagoblocks.ContentBlock) bool {
	ids := make(map[string]struct{}, len(shown))
	for _, b := range shown {
		ids[blockIdentity(b)] = struct{}{}
	}
	for _, b := range durable {
		if key := blockIdentity(b); key != "" {
			if _, ok := ids[key]; !ok {
				return false
			}
		}
	}
	shownThinking, shownText := proseOf(shown)
	durableThinking, durableText := proseOf(durable)
	return strings.HasPrefix(shownThinking+thinking, durableThinking) &&
		strings.HasPrefix(shownText+text, durableText)
}

func hasType(bs []cagoblocks.ContentBlock, kind string) bool {
	return slices.ContainsFunc(bs, func(b cagoblocks.ContentBlock) bool { return b.Type() == kind })
}

// unseen 交回 shown 里 known 还没有的部分。
func unseen(known, shown string) string {
	if strings.Contains(known, shown) {
		return ""
	}
	return strings.TrimPrefix(shown, known)
}

// proseOf 依次拼出 bs 里的思考与正文。
func proseOf(bs []cagoblocks.ContentBlock) (thinking, text string) {
	var th, tx strings.Builder
	for _, b := range bs {
		switch v := b.(type) {
		case *cagoblocks.ThinkingBlock:
			th.WriteString(v.Text)
		case cagoblocks.ThinkingBlock:
			th.WriteString(v.Text)
		case *cagoblocks.TextBlock:
			tx.WriteString(v.Text)
		case cagoblocks.TextBlock:
			tx.WriteString(v.Text)
		}
	}
	return th.String(), tx.String()
}

// blockIdentity 是一个块跨两只累加器的身份(都由事件经同一套 handler 落成,形态一致);正文、
// 思考与计划这类没有 id 的块为空。
func blockIdentity(b cagoblocks.ContentBlock) string {
	var id string
	switch v := b.(type) {
	case *cagoblocks.ToolUseBlock:
		id = v.ID
	case cagoblocks.ToolUseBlock:
		id = v.ID
	case *cagoblocks.ToolResultBlock:
		id = v.ToolUseID
	case cagoblocks.ToolResultBlock:
		id = v.ToolUseID
	case *blocks.NestedToolUseBlock:
		id = v.ID
	case *blocks.NestedToolResultBlock:
		id = v.ToolCallID
	case *blocks.SubagentStateBlock:
		id = v.ParentToolCallID
	case *blocks.ToolCwdBlock:
		id = v.ToolCallID
	case *blocks.UserAskBlock:
		id = v.RequestID
	case *blocks.ToolPermissionBlock:
		id = v.RequestID
	case *blocks.ExecApprovalBlock:
		id = v.ID
	case *blocks.ToolApprovalBlock:
		id = v.RequestID
	}
	if id == "" {
		return ""
	}
	return b.Type() + ":" + id
}
