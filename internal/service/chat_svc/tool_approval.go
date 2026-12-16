package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
)

// ErrToolApprovalExpired 表示等待中的工具审批因轮次收口、会话停止或调用取消而作废。
var ErrToolApprovalExpired = errors.New("tool approval expired")

type toolApprovalWaiter struct {
	ch     chan agenttool.Decision
	offers []string
}

// toolApprovalBlockToChatBlock 历史回放路径：持久化 block → 前端 ChatBlock。
func toolApprovalBlockToChatBlock(b blocks.ToolApprovalBlock) ChatBlock {
	return ChatBlock{
		Type: ChatBlockTypeToolApproval,
		ToolApproval: &ChatBlockToolApproval{
			ToolKey:      b.ToolKey,
			RequestID:    b.RequestID,
			ToolName:     b.ToolName,
			ToolInput:    b.ToolInput,
			Status:       b.Status,
			Result:       b.Result,
			PluginSyncID: b.PluginSyncID,
			PluginName:   b.PluginName,
			PluginIcon:   b.PluginIcon,
			Offers:       slices.Clone(b.Offers),
			Decision:     b.Decision,
			AnsweredBy:   b.AnsweredBy,
		},
	}
}

func pluginPageBlockToChatBlock(b blocks.PluginPageBlock) ChatBlock {
	return ChatBlock{
		Type: ChatBlockTypePluginPage,
		PluginPage: &ChatBlockPluginPage{
			PluginSyncID: b.PluginSyncID,
			PluginName:   b.PluginName,
			PluginIcon:   b.PluginIcon,
			Tool:         b.Tool,
			CallID:       b.CallID,
			HTML:         b.HTML,
			ResultJSON:   append(json.RawMessage(nil), b.ResultJSON...),
			Domains:      slices.Clone(b.Domains),
		},
	}
}

func pluginNoticeBlockToChatBlock(b blocks.PluginNoticeBlock) ChatBlock {
	return ChatBlock{
		Type: ChatBlockTypePluginNotice,
		PluginNotice: &ChatBlockPluginNotice{
			PluginSyncID: b.PluginSyncID,
			PluginName:   b.PluginName,
			State:        b.State,
			Reason:       b.Reason,
		},
	}
}

// BeginToolApproval 在 sessionID 当前活跃 turn 上登记一条 pending 审批:卡落进这一轮
// 的转录(checkpoint 落库 + 持久帧发给对端,控制台在挂起期间就看得到、答得了),
// 推桌面端流事件,并返回等待 channel(buffered=1)。工具服务 select 该 channel(decision)/
// ctx。无活跃 turn(或这一轮已收口)返回错误(工具 MCP handler 据此拒绝工具调用)。
func (s *chatSvc) BeginToolApproval(ctx context.Context, sessionID int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, error) {
	ch, _, err := s.beginToolApproval(ctx, sessionID, blk)
	return ch, err
}

func (s *chatSvc) beginToolApproval(ctx context.Context, sessionID int64, blk *blocks.ToolApprovalBlock) (<-chan agenttool.Decision, <-chan struct{}, error) {
	t := s.activeTurn(sessionID)
	if t == nil {
		return nil, nil, fmt.Errorf("chat_svc.BeginToolApproval: no active turn for session %d", sessionID)
	}
	// waiter 先于卡登记:卡一落库就已经发给对端,控制台可能在这一行之后立刻作答。
	w := toolApprovalWaiter{
		ch:     make(chan agenttool.Decision, 1),
		offers: slices.Clone(blk.Offers),
	}
	s.toolApprovalWaiters.Store(blk.RequestID, w)
	snapshot, ended, err := t.beginApproval(ctx, blk)
	if err != nil {
		s.toolApprovalWaiters.Delete(blk.RequestID)
		return nil, nil, fmt.Errorf("chat_svc.BeginToolApproval: session %d: %w", sessionID, err)
	}

	s.emitter.Emit(ctx, t.stream, toolApprovalEventPayload(snapshot))
	if sess, err := chat_repo.Session().Find(ctx, sessionID); err == nil && sess != nil {
		s.markSessionWaiting(ctx, sess, t.stream)
		s.emitToolApprovalWaitingEvent(ctx, sess, t.a, t.eventOrigin(), blk)
	} else if t.sess != nil {
		s.emitToolApprovalWaitingEvent(ctx, t.sess, t.a, t.eventOrigin(), blk)
	}
	return w.ch, ended, nil
}

// RequestPluginApproval 供插件工具闸门使用的完整审批入口：登记带插件来源与四选可选项的
// 审批卡、切会话 waiting 态、阻塞等待回答直到回答到达 / 调用取消 / 本轮收口，并回写终态
// （approved / denied / expired）与恢复 running 态。
func (s *chatSvc) RequestPluginApproval(ctx context.Context, sessionID int64, req agenttool.PluginApprovalRequest) (agenttool.Decision, error) {
	requestID := req.RequestID
	if requestID == "" {
		requestID = uuid.NewString()
	}
	offers := slices.Clone(req.Offers)
	if len(offers) == 0 {
		offers = agenttool.PluginApprovalOffers()
	}
	blk := &blocks.ToolApprovalBlock{
		ToolKey:      agenttool.KeyPlugin,
		RequestID:    requestID,
		ToolName:     req.ToolName,
		ToolInput:    req.ToolInput,
		Status:       "pending",
		PluginSyncID: req.PluginSyncID,
		PluginName:   req.PluginName,
		PluginIcon:   req.PluginIcon,
		Offers:       offers,
	}
	ch, ended, err := s.beginToolApproval(ctx, sessionID, blk)
	if err != nil {
		return agenttool.Decision{}, err
	}

	resolveAnswer := func(dec agenttool.Decision) (agenttool.Decision, error) {
		dec.Kind = agenttool.ClampDecision(dec.Kind, offers)
		status := "denied"
		if dec.Allowed() {
			status = "approved"
		}
		if err := s.FinishToolApproval(context.WithoutCancel(ctx), sessionID, requestID, status, "", dec); err != nil {
			return agenttool.Decision{}, ErrToolApprovalExpired
		}
		return dec, nil
	}

	select {
	case dec := <-ch:
		return resolveAnswer(dec)
	case <-ended:
		// 本轮已收口（closeApprovals 已把卡标为 expired），清理 waiter 并返回作废错误。
		s.toolApprovalWaiters.Delete(requestID)
		return agenttool.Decision{}, ErrToolApprovalExpired
	case <-ctx.Done():
		// 撤下 waiter 后再非阻塞读一次，避免回答恰好先一步送进 channel 而被丢掉。
		s.toolApprovalWaiters.Delete(requestID)
		select {
		case dec := <-ch:
			return resolveAnswer(dec)
		default:
		}
		_ = s.FinishToolApproval(context.WithoutCancel(ctx), sessionID, requestID, "expired", "", agenttool.Decision{})
		return agenttool.Decision{}, ctx.Err()
	}
}

// AppendPluginPage 把插件工具返回的自带页面块追加到 sessionID 当前在跑的轮次转录并推流。
// 页面 HTML 超过 1 MiB 时返回 blocks.ErrPluginPageTooLarge，不落块也不发事件。
func (s *chatSvc) AppendPluginPage(ctx context.Context, sessionID int64, page blocks.PluginPageBlock) error {
	if err := page.Validate(); err != nil {
		return err
	}
	t := s.activeTurn(sessionID)
	if t == nil {
		return fmt.Errorf("chat_svc.AppendPluginPage: no active turn for session %d", sessionID)
	}
	snapshot, err := t.appendPluginPage(ctx, page)
	if err != nil {
		return fmt.Errorf("chat_svc.AppendPluginPage: session %d: %w", sessionID, err)
	}
	cb := pluginPageBlockToChatBlock(snapshot)
	s.emitter.Emit(ctx, t.stream, ChatStreamEvent{Kind: StreamPluginPage, PluginPage: cb.PluginPage})
	return nil
}

// AppendPluginNotice 把已授权插件不可用的行内提示块追加到 sessionID 当前在跑的轮次转录并推流。
func (s *chatSvc) AppendPluginNotice(ctx context.Context, sessionID int64, notice blocks.PluginNoticeBlock) error {
	t := s.activeTurn(sessionID)
	if t == nil {
		return fmt.Errorf("chat_svc.AppendPluginNotice: no active turn for session %d", sessionID)
	}
	snapshot, err := t.appendPluginNotice(ctx, notice)
	if err != nil {
		return fmt.Errorf("chat_svc.AppendPluginNotice: session %d: %w", sessionID, err)
	}
	cb := pluginNoticeBlockToChatBlock(snapshot)
	s.emitter.Emit(ctx, t.stream, ChatStreamEvent{Kind: StreamPluginNotice, PluginNotice: cb.PluginNotice})
	return nil
}

// activeTurn 交回 sessionID 此刻在跑的那一轮,没有时为 nil。
func (s *chatSvc) activeTurn(sessionID int64) *turnRun {
	v, ok := s.activeTurns.Load(sessionID)
	if !ok {
		return nil
	}
	return v.(*turnRun)
}

// AnswerToolApprovalRequest 前端审批入口(wails binding)。org / hook / 插件工具的
// 审批决策统一走此请求(按 requestID 路由,SessionID 仅作前端上下文)。
// 旧前端只传 Allow（Decision 为空时 true → once，false → deny）；新前端传四选 Decision。
type AnswerToolApprovalRequest struct {
	SessionID  int64  `json:"sessionId"`
	RequestID  string `json:"requestId"`
	Allow      bool   `json:"allow"`
	Decision   string `json:"decision,omitempty"`
	AnsweredBy string `json:"answeredBy,omitempty"`
}

// AnswerToolApprovalResponse 应答返回(无字段)。
type AnswerToolApprovalResponse struct{}

// AnswerToolApproval 按 requestID 唤醒挂起的工具审批(前端审批入口、控制台 relay 与外部回调共用)。
// 未知/重复/已超时 → error;sessionID > 0 时这张卡还必须挂在该会话上,否则同样 error ——
// 控制台经某条会话作答,不能答到别的会话的卡上。未开放 session/always 的卡自动收敛为 once。
func (s *chatSvc) AnswerToolApproval(_ context.Context, sessionID int64, requestID string, decision agenttool.Decision) error {
	if requestID == "" {
		return fmt.Errorf("chat_svc.AnswerToolApproval: empty requestID")
	}
	kind, err := agenttool.ParseDecision(string(decision.Kind), false)
	if err != nil || decision.Kind == "" {
		return fmt.Errorf("chat_svc.AnswerToolApproval: invalid decision %q", decision.Kind)
	}
	if sessionID > 0 && !s.toolApprovalInSession(sessionID, requestID) {
		return fmt.Errorf("chat_svc.AnswerToolApproval: request %s not pending in session %d", requestID, sessionID)
	}
	wAny, ok := s.toolApprovalWaiters.LoadAndDelete(requestID)
	if !ok {
		return fmt.Errorf("chat_svc.AnswerToolApproval: request %s not found", requestID)
	}
	w := wAny.(toolApprovalWaiter)
	decision.Kind = agenttool.ClampDecision(kind, w.offers)
	w.ch <- decision
	return nil
}

// toolApprovalInSession 报告 requestID 是否是 sessionID 在跑那一轮上仍可决的审批。
func (s *chatSvc) toolApprovalInSession(sessionID int64, requestID string) bool {
	t := s.activeTurn(sessionID)
	return t != nil && t.hasApproval(requestID)
}

// FinishToolApproval 把审批置为终态(approved/denied/expired):决议落库、发持久帧,
// 并推 resolved 流事件。这一轮已收口(卡已由 finalize 置为 expired)→ error。
func (s *chatSvc) FinishToolApproval(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error {
	s.toolApprovalWaiters.Delete(requestID) // 终态兜底清 waiter(超时/拒绝/ctx 死路径)
	t := s.activeTurn(sessionID)
	if t == nil {
		return fmt.Errorf("chat_svc.FinishToolApproval: request %s not found (turn finalized?)", requestID)
	}
	snapshot, ok := t.resolveApproval(ctx, requestID, status, result, decision)
	if !ok {
		return fmt.Errorf("chat_svc.FinishToolApproval: request %s not found (turn finalized?)", requestID)
	}
	if t.sess != nil {
		s.markPendingClosed(t.sess.ConversationID, requestID)
	}
	s.emitter.Emit(ctx, t.stream, toolApprovalEventPayload(snapshot))
	if sess, err := chat_repo.Session().Find(ctx, sessionID); err == nil && sess != nil {
		s.markPendingClosed(sess.ConversationID, requestID)
		s.markSessionRunning(ctx, sess, t.stream)
	}
	return nil
}

func toolApprovalEventPayload(b blocks.ToolApprovalBlock) map[string]any {
	m := map[string]any{
		"kind":      "tool_approval",
		"toolKey":   b.ToolKey,
		"requestId": b.RequestID,
		"toolName":  b.ToolName,
		"toolInput": b.ToolInput,
		"status":    b.Status,
		"result":    b.Result,
	}
	if b.PluginSyncID != "" {
		m["pluginSyncId"] = b.PluginSyncID
	}
	if b.PluginName != "" {
		m["pluginName"] = b.PluginName
	}
	if b.PluginIcon != "" {
		m["pluginIcon"] = b.PluginIcon
	}
	if len(b.Offers) > 0 {
		m["offers"] = slices.Clone(b.Offers)
	}
	if b.Decision != "" {
		m["decision"] = b.Decision
	}
	if b.AnsweredBy != "" {
		m["answeredBy"] = b.AnsweredBy
	}
	return m
}

// errTurnFinished:这一轮已经收口,审批卡无处可落、也不再可决。
var errTurnFinished = errors.New("the turn has finished")

// turnApproval 是这一轮上登记的一张审批卡,连同它落进的那条 assistant 消息与累加器:
// 插话分段会换掉 turnRun 的当前消息,卡却留在它发生的那一条里,决议要回写那一条。
type turnApproval struct {
	blk *blocks.ToolApprovalBlock
	msg *chat_entity.Message
	acc *turn.Accumulator
	// at 是出卡时刻(毫秒 epoch,与桌面库里的时间一致)。
	at int64
}

func (t *turnRun) approvalDoneLocked() chan struct{} {
	if t.approvalDone == nil {
		t.approvalDone = make(chan struct{})
	}
	return t.approvalDone
}

// beginApproval 把一张 pending 的审批卡落进这一轮的转录:追加进累加器(停在命令发生处)、
// checkpoint 落库,并随之作为持久帧推出(投影成 tool_approval_requested)。
// agentred 做宿主时是同一形态(turnTranscript.beginApproval)。
func (t *turnRun) beginApproval(ctx context.Context, blk *blocks.ToolApprovalBlock) (blocks.ToolApprovalBlock, <-chan struct{}, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return blocks.ToolApprovalBlock{}, nil, errTurnFinished
	}
	ended := t.approvalDoneLocked()
	t.acc.AddBlock(blk, "")
	t.approvals = append(t.approvals, &turnApproval{blk: blk, msg: t.assistantMsg, acc: t.acc, at: time.Now().UnixMilli()})
	t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	return *blk, ended, nil
}

// resolveApproval 把卡原地改成终态并 checkpoint 它所在的那条消息:决议随之作为持久帧
// 推出(tool_approval_resolved)。这一轮已收口或没有这张卡时交回 false。
func (t *turnRun) resolveApproval(ctx context.Context, requestID, status, result string, decision agenttool.Decision) (blocks.ToolApprovalBlock, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return blocks.ToolApprovalBlock{}, false
	}
	for _, a := range t.approvals {
		if a.blk.RequestID == requestID {
			// 经累加器改:卡被记为已改动,增量 checkpoint 才会重新编码这一块。
			a.acc.MutateBlock(a.blk, func() {
				a.blk.Status = status
				a.blk.Result = result
				if decision.Kind != "" {
					a.blk.Decision = string(decision.Kind)
				}
				if decision.AnsweredBy != "" {
					a.blk.AnsweredBy = decision.AnsweredBy
				}
			})
			t.svc.checkpointAssistantNew(ctx, a.msg, a.acc)
			return *a.blk, true
		}
	}
	return blocks.ToolApprovalBlock{}, false
}

// appendPluginPage 把一张插件自带页面块追加到本轮当前 assistant 消息并 checkpoint 推出持久帧。
func (t *turnRun) appendPluginPage(ctx context.Context, page blocks.PluginPageBlock) (blocks.PluginPageBlock, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return blocks.PluginPageBlock{}, errTurnFinished
	}
	cp := page
	cp.ResultJSON = append(json.RawMessage(nil), page.ResultJSON...)
	cp.Domains = slices.Clone(page.Domains)
	t.acc.AddBlock(&cp, "")
	t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	return cp, nil
}

// appendPluginNotice 把一条已授权插件不可用提示追加到本轮当前 assistant 消息并 checkpoint 推出持久帧。
func (t *turnRun) appendPluginNotice(ctx context.Context, notice blocks.PluginNoticeBlock) (blocks.PluginNoticeBlock, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return blocks.PluginNoticeBlock{}, errTurnFinished
	}
	cp := notice
	t.acc.AddBlock(&cp, "")
	t.svc.checkpointAssistantNew(ctx, t.assistantMsg, t.acc)
	return cp, nil
}

// pendingApprovals 列出这一轮上仍待决的审批卡(出卡顺序);这一轮已收口时为空。
func (t *turnRun) pendingApprovals() []CtlPendingApproval {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return nil
	}
	var out []CtlPendingApproval
	for _, a := range t.approvals {
		if a.blk.Status != "pending" {
			continue
		}
		summary, _ := json.Marshal(a.blk.ToolInput)
		out = append(out, CtlPendingApproval{RequestID: a.blk.RequestID, Kind: a.blk.ToolKey, Title: a.blk.ToolName,
			Summary: summary, Createtime: a.at / 1000}) // createtime 与 agentred 的审批卡同为 unix 秒
	}
	return out
}

// hasApproval 报告 requestID 是否登记在这一轮上且这一轮尚未收口。
func (t *turnRun) hasApproval(requestID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcriptClosed {
		return false
	}
	for _, a := range t.approvals {
		if a.blk.RequestID == requestID {
			return true
		}
	}
	return false
}

// closeApprovals 在收口时关上这一轮的审批:仍 pending 的卡原地标 expired(turn 被
// abort / 子进程死亡 / 正常结束时挂起审批都不再可决)，并关闭 approvalDone 唤醒等待方。
// 卡在当前 assistant 里的,随 finalize 的落库与 publishPeerTurnDone 出去;早先分段留在
// 旧消息里的,就地回写那一条。
func (t *turnRun) closeApprovals(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.transcriptClosed && t.approvalDone != nil {
		close(t.approvalDone)
	}
	t.transcriptClosed = true
	for _, a := range t.approvals {
		if a.blk.Status != "pending" {
			continue
		}
		if t.sess != nil {
			t.svc.markPendingClosed(t.sess.ConversationID, a.blk.RequestID)
		}
		a.acc.MutateBlock(a.blk, func() { a.blk.Status = "expired" })
		if a.msg != t.assistantMsg {
			t.svc.checkpointAssistantNew(ctx, a.msg, a.acc)
		}
	}
}
