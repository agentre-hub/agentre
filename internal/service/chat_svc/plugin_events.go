package chat_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/google/uuid"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

const maxPendingSummaryBytes = 2048

// PluginEventSink 是 chat_svc 向宿主事件发布器上报轮次终态、拒跑与等待状态的窄端口。
// 由 bootstrap 接线到 plugin_svc；未注册时为空操作，纯对话单测不依赖插件子系统。
type PluginEventSink interface {
	// ShouldPublishSessionEvents 判断桌面端是否负责为该会话发布插件事件：
	// 本机会话与未登录账号的 agentred 会话返回 true；已登录账号的 agentred 会话由它自己发布，
	// 桌面端返回 false 以避免重复投递。
	ShouldPublishSessionEvents(ctx context.Context, sess *chat_entity.Session) bool
	// Publish 发布一条桌面端会话事件（由实现方补齐设备名、agent 名、会话链接与会话归属）。
	Publish(ctx context.Context, sess *chat_entity.Session, ev pluginevents.Event)
}

var (
	pluginEventSinkMu sync.RWMutex
	pluginEventSink   PluginEventSink
)

// RegisterPluginEventSink 注册或清除 chat_svc 的插件事件出口（由 bootstrap 接线）。
func RegisterPluginEventSink(sink PluginEventSink) {
	pluginEventSinkMu.Lock()
	pluginEventSink = sink
	pluginEventSinkMu.Unlock()
}

func currentPluginEventSink() PluginEventSink {
	pluginEventSinkMu.RLock()
	defer pluginEventSinkMu.RUnlock()
	return pluginEventSink
}

func cloneTurnOrigin(o *agentruntime.TurnOrigin) *agentruntime.TurnOrigin {
	if o == nil || (strings.TrimSpace(o.Kind) == "" && strings.TrimSpace(o.Name) == "") {
		return nil
	}
	cp := *o
	return &cp
}

func clonePluginOrigin(o *pluginevents.Origin) *pluginevents.Origin {
	if o == nil || strings.TrimSpace(o.PluginSyncID) == "" {
		return nil
	}
	cp := *o
	return &cp
}

func (s *chatSvc) consumeSteerDisplayOrigin(queuedID string) *agentruntime.TurnOrigin {
	if s == nil || queuedID == "" {
		return nil
	}
	if v, ok := s.steerOrigins.LoadAndDelete(queuedID); ok {
		if o, ok := v.(*agentruntime.TurnOrigin); ok {
			return cloneTurnOrigin(o)
		}
	}
	return nil
}

func (s *chatSvc) consumeSteerEventOrigin(steers []agentruntime.ConsumedSteer) *pluginevents.Origin {
	if s == nil || len(steers) == 0 {
		return nil
	}
	var last *pluginevents.Origin
	for _, st := range steers {
		if st.QueuedID == "" {
			continue
		}
		if v, ok := s.steerEventOrigins.LoadAndDelete(st.QueuedID); ok {
			if o, ok := v.(*pluginevents.Origin); ok && o != nil {
				last = clonePluginOrigin(o)
			}
		}
	}
	return last
}

// persistUserOrigin 把应用/插件外部发起来源盖进用户消息第一个文本块的 data.origin，
// 与 transcript.EventForStoredBlock（wire 投影）共用同一键名。origin 为空时零改动。
func persistUserOrigin(message *chat_entity.Message, origin *agentruntime.TurnOrigin) error {
	origin = cloneTurnOrigin(origin)
	if message == nil || origin == nil {
		return nil
	}
	var stored []cagoblocks.StoredBlock
	if err := json.Unmarshal([]byte(message.BlocksJSON), &stored); err != nil {
		return fmt.Errorf("decode user message origin: %w", err)
	}
	for index := range stored {
		if stored[index].Type != "text" && stored[index].Type != "display_text" {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(stored[index].Data, &data); err != nil {
			return fmt.Errorf("decode user text origin: %w", err)
		}
		encodedOrigin, err := json.Marshal(origin)
		if err != nil {
			return fmt.Errorf("encode user origin: %w", err)
		}
		data["origin"] = encodedOrigin
		encoded, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encode user text origin: %w", err)
		}
		stored[index].Data = encoded
		all, err := json.Marshal(stored)
		if err != nil {
			return fmt.Errorf("encode user message origin: %w", err)
		}
		message.BlocksJSON = string(all)
		return nil
	}
	return nil
}

// userOriginOf 从用户消息的第一个文本块读取持久化落库的 TurnOrigin。
func userOriginOf(message *chat_entity.Message) *agentruntime.TurnOrigin {
	if message == nil || message.Role != "user" || message.BlocksJSON == "" {
		return nil
	}
	var stored []cagoblocks.StoredBlock
	if json.Unmarshal([]byte(message.BlocksJSON), &stored) != nil {
		return nil
	}
	for _, block := range stored {
		if block.Type != "text" && block.Type != "display_text" {
			continue
		}
		var data struct {
			Origin *agentruntime.TurnOrigin `json:"origin"`
		}
		if json.Unmarshal(block.Data, &data) == nil && data.Origin != nil {
			return cloneTurnOrigin(data.Origin)
		}
	}
	return nil
}

// attachUserOriginToBlocks 把用户消息的外部来源挂到首条文本块上，供 agentre-ui 的
// messageTurnOrigin / sessionTurnOrigin 直接读取。
func attachUserOriginToBlocks(bs []ChatBlock, origin *agentruntime.TurnOrigin) {
	if origin == nil || len(bs) == 0 {
		return
	}
	for i := range bs {
		if bs[i].Type == ChatBlockTypeText {
			bs[i].Origin = cloneTurnOrigin(origin)
			return
		}
	}
}

// PendingStillOpen 报告 conversationID 下的审批或提问 requestID 此刻是否仍在等待回答，
// 供插件事件发布器在断线补送 session.waiting 前过滤已处理或已作废的等待项。
func (s *chatSvc) PendingStillOpen(conversationID, requestID string) bool {
	if s == nil || conversationID == "" || requestID == "" {
		return false
	}
	s.pendingOpenMu.RLock()
	defer s.pendingOpenMu.RUnlock()
	bucket := s.pendingOpen[conversationID]
	if bucket == nil {
		return false
	}
	_, ok := bucket[requestID]
	return ok
}

func (s *chatSvc) markPendingOpen(conversationID, requestID string) {
	if s == nil || conversationID == "" || requestID == "" {
		return
	}
	s.pendingOpenMu.Lock()
	if s.pendingOpen == nil {
		s.pendingOpen = make(map[string]map[string]struct{})
	}
	if s.pendingOpen[conversationID] == nil {
		s.pendingOpen[conversationID] = make(map[string]struct{})
	}
	s.pendingOpen[conversationID][requestID] = struct{}{}
	s.pendingOpenMu.Unlock()
}

func (s *chatSvc) markPendingClosed(conversationID, requestID string) {
	if s == nil || conversationID == "" || requestID == "" {
		return
	}
	s.pendingOpenMu.Lock()
	if bucket := s.pendingOpen[conversationID]; bucket != nil {
		delete(bucket, requestID)
		if len(bucket) == 0 {
			delete(s.pendingOpen, conversationID)
		}
	}
	s.pendingOpenMu.Unlock()
}

func (s *chatSvc) clearConversationPending(conversationID string) {
	if s == nil || conversationID == "" {
		return
	}
	s.pendingOpenMu.Lock()
	delete(s.pendingOpen, conversationID)
	s.pendingOpenMu.Unlock()
}

func (s *chatSvc) publishSessionEvent(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	ev pluginevents.Event,
) {
	sink := currentPluginEventSink()
	if sink == nil || sess == nil || !sink.ShouldPublishSessionEvents(ctx, sess) {
		return
	}
	if ev.ConversationID == "" {
		ev.ConversationID = sess.ConversationID
	}
	if ev.Title == "" {
		ev.Title = sess.Title
	}
	if ev.Agent == nil && a != nil && (a.SyncID != "" || a.Name != "") {
		ev.Agent = &pluginevents.AgentRef{SyncID: a.SyncID, Name: a.Name}
	}
	sink.Publish(ctx, sess, ev)
}

func (s *chatSvc) observeRuntimePendingEvent(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	turnOrigin *pluginevents.Origin,
	ev agentruntime.Event,
) {
	if sess == nil {
		return
	}
	cid := sess.ConversationID
	switch e := ev.(type) {
	case agentruntime.ToolPermissionRequest:
		s.markPendingOpen(cid, e.RequestID)
		s.publishSessionEvent(ctx, sess, a, pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			ConversationID: cid,
			TurnOrigin:     clonePluginOrigin(turnOrigin),
			Pending: &pluginevents.PendingInfo{
				RequestID: e.RequestID,
				Type:      pluginevents.PendingTypeApproval,
				Tool:      e.ToolName,
				Summary:   truncateUTF8Bytes(string(e.Input), maxPendingSummaryBytes),
			},
		})
	case agentruntime.ToolPermissionResolved:
		s.markPendingClosed(cid, e.RequestID)
	case agentruntime.UserAskRequest:
		s.markPendingOpen(cid, e.RequestID)
		s.publishSessionEvent(ctx, sess, a, pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			ConversationID: cid,
			TurnOrigin:     clonePluginOrigin(turnOrigin),
			Pending: &pluginevents.PendingInfo{
				RequestID: e.RequestID,
				Type:      pluginevents.PendingTypeQuestion,
				Summary:   truncateUTF8Bytes(summarizeAskQuestions(e.Questions), maxPendingSummaryBytes),
				Options:   askQuestionOptions(e.Questions),
			},
		})
	case agentruntime.UserAskResolved:
		s.markPendingClosed(cid, e.RequestID)
	}
}

func (s *chatSvc) emitToolApprovalWaitingEvent(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	turnOrigin *pluginevents.Origin,
	blk *transcriptblocks.ToolApprovalBlock,
) {
	if sess == nil || blk == nil {
		return
	}
	s.markPendingOpen(sess.ConversationID, blk.RequestID)
	s.publishSessionEvent(ctx, sess, a, pluginevents.Event{
		Kind:           pluginevents.KindSessionWaiting,
		ConversationID: sess.ConversationID,
		TurnOrigin:     clonePluginOrigin(turnOrigin),
		Pending: &pluginevents.PendingInfo{
			RequestID: blk.RequestID,
			Type:      pluginevents.PendingTypeApproval,
			Tool:      blk.ToolName,
			Summary:   truncateUTF8Bytes(marshalToolInputSummary(blk.ToolInput), maxPendingSummaryBytes),
		},
	})
}

func (s *chatSvc) emitTurnSettledEvent(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	assistantMsg *chat_entity.Message,
	finalBlocks []cagoblocks.ContentBlock,
	stopErr error,
	aborted bool,
	anchorPersistErr error,
	turnOrigin *pluginevents.Origin,
) {
	if sess == nil {
		return
	}
	s.clearConversationPending(sess.ConversationID)
	turnID := turnEventID(assistantMsg)
	ev := pluginevents.Event{
		ConversationID: sess.ConversationID,
		TurnID:         turnID,
		Body:           assistantTextOfBlocks(finalBlocks),
		TurnOrigin:     clonePluginOrigin(turnOrigin),
	}
	if stopErr != nil && (!aborted || anchorPersistErr != nil) {
		ev.Kind = pluginevents.KindSessionFailed
		ev.Error = stopErr.Error()
	} else {
		ev.Kind = pluginevents.KindTurnEnded
	}
	s.publishSessionEvent(ctx, sess, a, ev)
}

func (s *chatSvc) emitTurnFailedEvent(
	ctx context.Context,
	sess *chat_entity.Session,
	a *agent_entity.Agent,
	assistantMsg *chat_entity.Message,
	errText string,
	turnOrigin *pluginevents.Origin,
) {
	if sess == nil {
		return
	}
	s.clearConversationPending(sess.ConversationID)
	ev := pluginevents.Event{
		Kind:           pluginevents.KindSessionFailed,
		ConversationID: sess.ConversationID,
		TurnID:         turnEventID(assistantMsg),
		Error:          errText,
		TurnOrigin:     clonePluginOrigin(turnOrigin),
	}
	s.publishSessionEvent(ctx, sess, a, ev)
}

func turnEventID(msg *chat_entity.Message) string {
	if msg != nil && msg.ID > 0 {
		return strconv.FormatInt(msg.ID, 10)
	}
	return uuid.NewString()
}

func assistantTextOfBlocks(bs []cagoblocks.ContentBlock) string {
	if len(bs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, blk := range bs {
		switch t := blk.(type) {
		case cagoblocks.TextBlock:
			b.WriteString(t.Text)
		case *cagoblocks.TextBlock:
			if t != nil {
				b.WriteString(t.Text)
			}
		case cagoblocks.DisplayTextBlock:
			b.WriteString(t.Text)
		case *cagoblocks.DisplayTextBlock:
			if t != nil {
				b.WriteString(t.Text)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func marshalToolInputSummary(input any) string {
	if input == nil {
		return ""
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	return string(raw)
}

func summarizeAskQuestions(questions []agentruntime.AskQuestion) string {
	if len(questions) == 0 {
		return ""
	}
	parts := make([]string, 0, len(questions))
	for _, q := range questions {
		if text := strings.TrimSpace(q.Question); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func askQuestionOptions(questions []agentruntime.AskQuestion) []string {
	if len(questions) == 0 {
		return nil
	}
	var out []string
	for _, q := range questions {
		for _, opt := range q.Options {
			if label := strings.TrimSpace(opt.Label); label != "" {
				out = append(out, label)
			}
		}
	}
	return out
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
