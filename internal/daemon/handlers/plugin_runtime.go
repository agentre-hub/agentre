package handlers

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// sessionSuppressesUISkills 判定本轮会话是否由消息类插件或应用发起（无界面显示）：
// 既有会话以持久归属为准；首轮创建（尚未落库或 RecordSessionOwner 尚未返回）看请求自带的 Origin。
func (h *RuntimeHandlers) sessionSuppressesUISkills(ctx context.Context, em *sessionEmitter, request *agentrewire.RuntimeRunRequest) bool {
	if h.deps.SessionSuppressesUISkills != nil && h.deps.SessionSuppressesUISkills(ctx, em.conversationID) {
		return true
	}
	o := request.GetOrigin()
	if o == nil || !agentruntime.IsNonUIOriginKind(o.GetKind()) {
		return false
	}
	if h.deps.ConversationExists != nil {
		existed, err := h.deps.ConversationExists(ctx, em.conversationID)
		return err == nil && !existed
	}
	if h.deps.SessionQuery != nil {
		row, err := h.deps.SessionQuery.Find(ctx, em.peer, em.peerSessionID)
		return err == nil && row == nil
	}
	return strings.TrimSpace(request.GetProviderSessionId()) == ""
}

// PluginEventSink 是 RuntimeHandlers 向插件事件发布器上报轮次终态与等待状态的窄端口。
type PluginEventSink interface {
	Publish(ev pluginevents.Event)
	MarkPendingOpen(conversationID, requestID string)
	MarkPendingClosed(conversationID, requestID string)
	ClearConversationPending(conversationID string)
}

// mergeDaemonPluginMCPServers 把 agentred 本机插件网关的 MCP 服务追加到请求自带的
// 服务列表之后（不做桌面隧道 URL 改写）；若存在同名服务则由本机插件网关的条目覆盖。
func mergeDaemonPluginMCPServers(base, localPlugins []agentruntime.MCPServerSpec) []agentruntime.MCPServerSpec {
	if len(localPlugins) == 0 {
		return base
	}
	localNames := make(map[string]struct{}, len(localPlugins))
	for _, s := range localPlugins {
		if s.Name != "" {
			localNames[s.Name] = struct{}{}
		}
	}
	out := make([]agentruntime.MCPServerSpec, 0, len(base)+len(localPlugins))
	for _, s := range base {
		if _, dup := localNames[s.Name]; dup {
			continue
		}
		out = append(out, s)
	}
	return append(out, localPlugins...)
}

func (h *RuntimeHandlers) appendPluginNotices(ctx context.Context, conversationID string, notices []plugingate.Notice) {
	if h.deps.Ctl == nil || len(notices) == 0 {
		return
	}
	for _, n := range notices {
		name := strings.TrimSpace(n.PluginName)
		if name == "" {
			name = strings.TrimSpace(n.PluginKey)
		}
		if name == "" {
			name = n.PluginSyncID
		}
		if err := h.deps.Ctl.AppendPluginNotice(ctx, conversationID, transcriptblocks.PluginNoticeBlock{
			PluginSyncID: n.PluginSyncID,
			PluginName:   name,
			State:        n.State,
			Reason:       n.Reason,
		}); err != nil {
			logger.Ctx(ctx).Debug("handlers.RuntimeHandlers.appendPluginNotices: failed",
				zap.String("conversationId", conversationID),
				zap.String("pluginSyncId", n.PluginSyncID),
				zap.Error(err))
		}
	}
}

// turnBodyCollector 在 fanout 中收集本轮助手文本（有界上限，插话分段时重置为最新一段）。
type turnBodyCollector struct {
	buf strings.Builder
}

const (
	maxCollectedTurnBodyBytes = pluginevents.DefaultMaxBodyBytes + 1024
	maxPendingSummaryBytes    = 2048
)

func (c *turnBodyCollector) observe(ev agentruntime.Event) {
	switch e := ev.(type) {
	case agentruntime.SteerConsumed:
		c.buf.Reset()
	case agentruntime.TextDelta:
		if c.buf.Len() < maxCollectedTurnBodyBytes && e.Text != "" {
			rem := maxCollectedTurnBodyBytes - c.buf.Len()
			if len(e.Text) > rem {
				c.buf.WriteString(e.Text[:rem])
			} else {
				c.buf.WriteString(e.Text)
			}
		}
	}
}

func (c *turnBodyCollector) text() string {
	return strings.TrimSpace(c.buf.String())
}

func (h *RuntimeHandlers) observePluginTurnEvent(em *sessionEmitter, origin *turnOrigin, ev agentruntime.Event) {
	if h.deps.PluginEvents == nil {
		return
	}
	cid := em.conversationID
	switch e := ev.(type) {
	case agentruntime.ToolPermissionRequest:
		h.deps.PluginEvents.MarkPendingOpen(cid, e.RequestID)
		h.publishPluginEvent(em, origin, pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			ConversationID: cid,
			Pending: &pluginevents.PendingInfo{
				RequestID: e.RequestID,
				Type:      pluginevents.PendingTypeApproval,
				Tool:      e.ToolName,
				Summary:   truncateUTF8Bytes(string(e.Input), maxPendingSummaryBytes),
			},
		})
	case agentruntime.ToolPermissionResolved:
		h.deps.PluginEvents.MarkPendingClosed(cid, e.RequestID)
	case agentruntime.UserAskRequest:
		h.deps.PluginEvents.MarkPendingOpen(cid, e.RequestID)
		h.publishPluginEvent(em, origin, pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			ConversationID: cid,
			Pending: &pluginevents.PendingInfo{
				RequestID: e.RequestID,
				Type:      pluginevents.PendingTypeQuestion,
				Summary:   truncateUTF8Bytes(summarizeAskQuestions(e.Questions), maxPendingSummaryBytes),
				Options:   askQuestionOptions(e.Questions),
			},
		})
	case agentruntime.UserAskResolved:
		h.deps.PluginEvents.MarkPendingClosed(cid, e.RequestID)
	}
}

func (h *RuntimeHandlers) emitPluginTurnSettled(em *sessionEmitter, origin *turnOrigin, scribe *turnTranscript, frame wire.RunResultDoneFrame, body string) {
	if h.deps.PluginEvents == nil {
		return
	}
	h.deps.PluginEvents.ClearConversationPending(em.conversationID)

	turnID := ""
	if scribe != nil {
		scribe.mu.Lock()
		if scribe.msg != nil && scribe.msg.ID > 0 {
			turnID = strconv.FormatInt(scribe.msg.ID, 10)
		}
		scribe.mu.Unlock()
	}
	if turnID == "" {
		turnID = uuid.NewString()
	}

	ev := pluginevents.Event{
		ConversationID: em.conversationID,
		TurnID:         turnID,
		Body:           body,
	}
	if wire.IsTurnFailure(frame) {
		ev.Kind = pluginevents.KindSessionFailed
		ev.Error = frame.StopErrMsg
	} else {
		ev.Kind = pluginevents.KindTurnEnded
	}
	h.publishPluginEvent(em, origin, ev)
}

func (h *RuntimeHandlers) publishPluginEvent(em *sessionEmitter, origin *turnOrigin, ev pluginevents.Event) {
	if h.deps.PluginEvents == nil {
		return
	}
	var agentSyncID, title string
	if origin != nil {
		agentSyncID = origin.req.AgentSyncID
		title = origin.title
	}
	if (agentSyncID == "" || title == "") && h.deps.SessionQuery != nil {
		if row, err := h.deps.SessionQuery.Find(em.ctx, em.peer, em.peerSessionID); err == nil && row != nil {
			if agentSyncID == "" {
				agentSyncID = row.AgentSyncID
			}
			if title == "" {
				title = row.Title
			}
		}
	}
	if ev.Title == "" {
		ev.Title = title
	}
	if ev.Agent == nil && agentSyncID != "" {
		ev.Agent = &pluginevents.AgentRef{SyncID: agentSyncID}
	}
	h.deps.PluginEvents.Publish(ev)
}

func summarizeAskQuestions(questions []agentruntime.AskQuestion) string {
	if len(questions) == 0 {
		return ""
	}
	parts := make([]string, 0, len(questions))
	for _, q := range questions {
		if s := strings.TrimSpace(q.Question); s != "" {
			parts = append(parts, s)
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
