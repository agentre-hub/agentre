package plugin_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ToHostEvent 把 pluginevents.Event 映射为 pluginhost.Event，并通过 Raw JSON 完整保留
// owned、startedBy、pending、app、agent、device、body 等全部契约字段。
func ToHostEvent(ev pluginevents.Event) (pluginhost.Event, error) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return pluginhost.Event{}, err
	}
	return pluginhost.Event{
		ID:        ev.ID,
		Kind:      ev.Kind,
		At:        ev.At,
		Owned:     ev.Owned,
		StartedBy: ev.StartedBy,
		Raw:       raw,
	}, nil
}

// FromHostEvent 把 pluginhost.Event 还原为 pluginevents.Event；优先从 Raw 完整解出
// pending、app、owned、startedBy 等全部字段，并用顶层字段补齐缺省值。
func FromHostEvent(ev pluginhost.Event) (pluginevents.Event, error) {
	var out pluginevents.Event
	if trimmed := bytes.TrimSpace(ev.Raw); len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return pluginevents.Event{}, err
		}
	}
	if out.ID == "" {
		out.ID = ev.ID
	}
	if out.Kind == "" {
		out.Kind = ev.Kind
	}
	if out.At == 0 {
		out.At = ev.At
	}
	if ev.Owned {
		out.Owned = true
	}
	if out.StartedBy == "" && ev.StartedBy != "" {
		out.StartedBy = ev.StartedBy
	}
	return out, nil
}

// ToHostEvents 批量把 pluginevents.Event 映射为 pluginhost.Event。
func ToHostEvents(events []pluginevents.Event) ([]pluginhost.Event, error) {
	if len(events) == 0 {
		return nil, nil
	}
	out := make([]pluginhost.Event, len(events))
	for i, ev := range events {
		he, err := ToHostEvent(ev)
		if err != nil {
			return nil, err
		}
		out[i] = he
	}
	return out, nil
}

// FromHostEvents 批量把 pluginhost.Event 映射为 pluginevents.Event。
func FromHostEvents(events []pluginhost.Event) ([]pluginevents.Event, error) {
	if len(events) == 0 {
		return nil, nil
	}
	out := make([]pluginevents.Event, len(events))
	for i, ev := range events {
		pe, err := FromHostEvent(ev)
		if err != nil {
			return nil, err
		}
		out[i] = pe
	}
	return out, nil
}

func (s *Service) initEventPipeline() {
	s.inbox = pluginevents.NewInbox(pluginevents.InboxOptions{
		Deliver: func(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
			if s.host == nil {
				return nil, pluginhost.ErrUnavailable
			}
			hostEvents, err := ToHostEvents(env.Events)
			if err != nil {
				return nil, err
			}
			var ctxRaw json.RawMessage
			if env.Context != nil {
				raw, merr := json.Marshal(env.Context)
				if merr != nil {
					return nil, merr
				}
				ctxRaw = raw
			}
			return s.host.Deliver(ctx, pluginSyncID, pluginhost.EventBatch{
				Events:  hostEvents,
				Context: ctxRaw,
			})
		},
		ContextProvider: func(pluginSyncID string) (*pluginevents.Context, bool) {
			return s.buildPluginEventContext(context.Background(), pluginSyncID)
		},
		RecordNotified: func(pluginSyncID, conversationID string) {
			s.recordNotifiedConversation(pluginSyncID, conversationID)
		},
		ResolveOwnership: func(ctx context.Context, conversationID string) (*pluginevents.Origin, *pluginevents.Origin) {
			var sessionOrigin *pluginevents.Origin
			if s.sessionOrigin != nil {
				sessionOrigin = s.sessionOrigin(ctx, conversationID)
			}
			return sessionOrigin, s.turnOrigins.Lookup(conversationID)
		},
		Subscription: func(pluginSyncID string) (pluginevents.Subscription, bool) {
			return s.eventSubscriptionForPlugin(context.Background(), pluginSyncID)
		},
		OnTurnHandled: func(pluginSyncID, conversationID string) {
			s.turnOrigins.Complete(conversationID, pluginSyncID)
		},
	})

	s.publisher = pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: s.localFingerprint(),
		Subscriptions: func() []pluginevents.Subscription {
			return s.listEventSubscriptions(context.Background())
		},
		LocalDeliver: func(ctx context.Context, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			return s.inbox.Accept(ctx, pluginSyncID, events)
		},
		RemoteDeliver: func(ctx context.Context, deviceFingerprint, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			if s.deviceClient == nil {
				return nil, pluginhost.ErrUnavailable
			}
			hostEvents, err := ToHostEvents(events)
			if err != nil {
				return nil, err
			}
			return s.deviceClient.Events(ctx, deviceFingerprint, pluginSyncID, hostEvents)
		},
		PendingStillOpen: s.pendingStillOpen,
	})
}

func (s *Service) recordNotifiedConversation(pluginSyncID, conversationID string) {
	if pluginSyncID == "" || conversationID == "" {
		return
	}
	s.notifiedMu.Lock()
	set := s.notifiedConvs[pluginSyncID]
	if set == nil {
		set = make(map[string]struct{})
		s.notifiedConvs[pluginSyncID] = set
	}
	_, exists := set[conversationID]
	if !exists {
		set[conversationID] = struct{}{}
		order := append(s.notifiedOrder[pluginSyncID], conversationID)
		for len(order) > maxNotifiedConvsPerPlugin {
			oldest := order[0]
			order = order[1:]
			delete(set, oldest)
		}
		s.notifiedOrder[pluginSyncID] = order
	}
	onNotified := s.onNotified
	s.notifiedMu.Unlock()

	if !exists && onNotified != nil {
		onNotified(pluginSyncID, conversationID)
	}
}

// WasConversationNotified 报告指定插件是否收到过该会话的事件（供后续回调策略校验）。
func (s *Service) WasConversationNotified(pluginSyncID, conversationID string) bool {
	s.notifiedMu.RLock()
	defer s.notifiedMu.RUnlock()
	_, ok := s.notifiedConvs[pluginSyncID][conversationID]
	return ok
}

func (s *Service) buildPluginEventContext(ctx context.Context, pluginSyncID string) (*pluginevents.Context, bool) {
	if s.pluginsRepo == nil || strings.TrimSpace(pluginSyncID) == "" {
		return nil, false
	}
	row, err := s.pluginsRepo.FindBySyncID(ctx, pluginSyncID)
	if err != nil || row == nil || !row.Enabled {
		return nil, false
	}
	manifest, _ := row.GetManifest()
	link, _ := row.GetLink()
	if link == nil && len(manifest.Events) == 0 && len(manifest.Callbacks) == 0 {
		return nil, false
	}

	out := &pluginevents.Context{
		People: []pluginevents.ContextPerson{},
		Agents: []pluginevents.ContextAgent{},
	}
	if link == nil {
		return out, true
	}

	for _, p := range link.People {
		out.People = append(out.People, pluginevents.ContextPerson{
			ExternalID: p.ExternalID,
			Name:       p.Name,
		})
	}
	out.Can = pluginevents.ContextCan{
		Reply:   link.Can.Reply,
		Approve: link.Can.Approve,
		Create:  link.Can.Create,
	}

	agentNames := s.agentNameMap(ctx)
	for _, agentSyncID := range link.CreateAgentSyncIDs {
		name := agentNames[agentSyncID]
		if name == "" {
			name = agentSyncID
		}
		out.Agents = append(out.Agents, pluginevents.ContextAgent{
			SyncID: agentSyncID,
			Name:   name,
		})
	}
	if link.DefaultAgentSyncID != "" {
		name := agentNames[link.DefaultAgentSyncID]
		if name == "" {
			name = link.DefaultAgentSyncID
		}
		out.DefaultAgent = &pluginevents.ContextAgent{
			SyncID: link.DefaultAgentSyncID,
			Name:   name,
		}
	}
	return out, true
}

func (s *Service) agentNameMap(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if s.agentsRepo == nil {
		return out
	}
	agents, err := s.agentsRepo.List(ctx)
	if err != nil {
		return out
	}
	for _, a := range agents {
		if a != nil && a.SyncID != "" {
			out[a.SyncID] = a.Name
		}
	}
	return out
}

func (s *Service) listEventSubscriptions(ctx context.Context) []pluginevents.Subscription {
	if s.pluginsRepo == nil {
		return nil
	}
	rows, err := s.pluginsRepo.List(ctx)
	if err != nil {
		return nil
	}
	localFP := s.localFingerprint()
	subs := make([]pluginevents.Subscription, 0, len(rows))
	for _, row := range rows {
		if sub, ok := subscriptionFromPluginRow(row, localFP); ok {
			subs = append(subs, sub)
		}
	}
	return subs
}

func (s *Service) eventSubscriptionForPlugin(ctx context.Context, pluginSyncID string) (pluginevents.Subscription, bool) {
	if s.pluginsRepo == nil || strings.TrimSpace(pluginSyncID) == "" {
		return pluginevents.Subscription{}, false
	}
	row, err := s.pluginsRepo.FindBySyncID(ctx, pluginSyncID)
	if err != nil {
		return pluginevents.Subscription{}, false
	}
	return subscriptionFromPluginRow(row, s.localFingerprint())
}

func subscriptionFromPluginRow(row *plugin_entity.Plugin, localFP string) (pluginevents.Subscription, bool) {
	if row == nil || !row.Enabled {
		return pluginevents.Subscription{}, false
	}
	manifest, _ := row.GetManifest()
	if len(manifest.Events) == 0 && len(manifest.Callbacks) == 0 {
		return pluginevents.Subscription{}, false
	}
	link, _ := row.GetLink()
	declared := make(map[string]struct{}, len(manifest.Events))
	for _, k := range manifest.Events {
		declared[k] = struct{}{}
	}
	kinds := make(map[string]bool)
	includeBody := false
	if link != nil {
		for k, on := range link.Events {
			if on {
				if _, ok := declared[k]; ok {
					kinds[k] = true
				}
			}
		}
		includeBody = manifest.EventBody && link.IncludeBody
	}
	placement, _ := row.GetPlacement()
	deviceFP := localFP
	if placement.Mode == syncwire.PluginPlacementDevice && strings.TrimSpace(placement.DeviceFingerprint) != "" {
		deviceFP = strings.TrimSpace(placement.DeviceFingerprint)
	}
	return pluginevents.Subscription{
		PluginSyncID:      row.SyncID,
		Kinds:             kinds,
		IncludeBody:       includeBody,
		HasCallbacks:      len(manifest.Callbacks) > 0,
		DeviceFingerprint: deviceFP,
	}, true
}

// notifyPluginReadyOrChanged 在插件进入 ready 或其 link/people/agents 变更时，
// 异步向插件推送最新上下文并唤醒发布器补送积压事件；停用/删除时只唤醒发布器清理队列。
func (s *Service) notifyPluginReadyOrChanged(pluginSyncID string, enabled bool) {
	if pluginSyncID == "" {
		return
	}
	if s.publisher != nil {
		s.publisher.Kick(pluginSyncID)
	}
	if !enabled || s.inbox == nil || s.host == nil {
		return
	}
	st := s.host.Status(pluginSyncID)
	if st.State != pluginhost.StateReady {
		return
	}
	s.spawnBG(func() {
		ctx, cancel := context.WithTimeout(s.bgCtx, pluginevents.DefaultDeliverTimeout)
		defer cancel()
		_ = s.inbox.PushContext(ctx, pluginSyncID)
	})
}

// Publisher 返回插件事件发布器实例（供事件埋点任务直接发布宿主事件）。
func (s *Service) Publisher() *pluginevents.Publisher { return s.publisher }

// Inbox 返回插件事件接收器实例。
func (s *Service) Inbox() *pluginevents.Inbox { return s.inbox }

// ShouldPublishSessionEvents 判断桌面端是否应为该会话发布插件事件：
// 本机会话与未登录账号的 agentred 会话返回 true；已登录账号的 agentred 会话由它自己发布，
// 桌面端返回 false，避免重复投递。
func (s *Service) ShouldPublishSessionEvents(ctx context.Context, sess *chat_entity.Session) bool {
	return s.ShouldInjectPluginsForSession(ctx, sess)
}

// PublishSessionEvent 补齐桌面端会话事件的 agent 名、执行设备名、控制台深链（未登录留空）
// 与会话归属后，送入事件发布器。若该会话由已登录账号的 agentred 执行，直接忽略。
func (s *Service) PublishSessionEvent(ctx context.Context, sess *chat_entity.Session, ev pluginevents.Event) {
	if s == nil || s.publisher == nil || !s.ShouldPublishSessionEvents(ctx, sess) {
		return
	}
	if sess != nil {
		if ev.ConversationID == "" {
			ev.ConversationID = sess.ConversationID
		}
		if ev.Title == "" {
			ev.Title = sess.Title
		}
	}

	s.enrichEventAgent(ctx, sess, &ev)
	s.enrichEventDevice(ctx, sess, &ev)

	if ev.URL == "" && ev.ConversationID != "" && s.consoleURL != nil {
		if base := strings.TrimRight(strings.TrimSpace(s.consoleURL(ctx)), "/"); base != "" {
			ev.URL = base + "/chat/" + url.PathEscape(ev.ConversationID)
		}
	}
	if ev.ConversationID != "" {
		if ev.SessionOrigin == nil && s.sessionOrigin != nil {
			ev.SessionOrigin = s.sessionOrigin(ctx, ev.ConversationID)
		}
		if ev.TurnOrigin == nil && s.turnOrigins != nil {
			ev.TurnOrigin = s.turnOrigins.Lookup(ev.ConversationID)
		}
	}

	s.publisher.Publish(ev)
}

// NotePluginTurn 记录当前这一轮由哪个插件与绑定账号触发，供发布侧与接收侧补齐 owned / startedBy；
// 返回的撤销函数在发送失败时调用，立即撤回该轮标记。
func (s *Service) NotePluginTurn(conversationID, pluginSyncID, externalID string) func() {
	if s == nil || s.turnOrigins == nil || conversationID == "" || pluginSyncID == "" {
		return func() {}
	}
	return s.turnOrigins.Note(conversationID, pluginevents.Origin{
		PluginSyncID: pluginSyncID,
		ExternalID:   externalID,
	})
}

func (s *Service) enrichEventAgent(ctx context.Context, sess *chat_entity.Session, ev *pluginevents.Event) {
	if s.agentsRepo == nil {
		return
	}
	if ev.Agent == nil && sess != nil && sess.AgentID > 0 {
		if a, err := s.agentsRepo.Find(ctx, sess.AgentID); err == nil && a != nil {
			ev.Agent = &pluginevents.AgentRef{SyncID: a.SyncID, Name: a.Name}
		}
		return
	}
	if ev.Agent != nil && ev.Agent.Name == "" && ev.Agent.SyncID != "" {
		names := s.agentNameMap(ctx)
		if name := strings.TrimSpace(names[ev.Agent.SyncID]); name != "" {
			cp := *ev.Agent
			cp.Name = name
			ev.Agent = &cp
		}
	}
}

func (s *Service) enrichEventDevice(ctx context.Context, sess *chat_entity.Session, ev *pluginevents.Event) {
	if ev.Device != nil && ev.Device.Fingerprint != "" && ev.Device.Name != "" {
		return
	}
	var fp string
	if ev.Device != nil && ev.Device.Fingerprint != "" {
		fp = ev.Device.Fingerprint
	} else if sess != nil {
		fp = strings.TrimSpace(string(sess.ExecDeviceFingerprint))
	}
	if fp == "" || s.isLocalDevice(fp) {
		selfFP := s.localFingerprint()
		if selfFP == "" {
			selfFP = fp
		}
		if selfFP == "" {
			return
		}
		ev.Device = &pluginevents.DeviceRef{
			Fingerprint: selfFP,
			Name:        s.localDeviceName(),
		}
		return
	}
	name := ""
	if ev.Device != nil {
		name = ev.Device.Name
	}
	if name == "" {
		name = s.deviceNameForFingerprint(ctx, fp)
	}
	ev.Device = &pluginevents.DeviceRef{
		Fingerprint: fp,
		Name:        name,
	}
}

func (s *Service) deviceNameForFingerprint(ctx context.Context, fp string) string {
	if s.remoteDevices != nil {
		if devs, err := s.remoteDevices.List(ctx); err == nil {
			for _, d := range devs {
				if d != nil && string(d.DaemonFingerprint) == fp && strings.TrimSpace(d.Name) != "" {
					return strings.TrimSpace(d.Name)
				}
			}
		}
	}
	if s.deviceFacts != nil {
		if views, err := s.deviceFacts.List(ctx); err == nil {
			for _, v := range views {
				if v != nil && string(v.Fingerprint) == fp && strings.TrimSpace(v.Name) != "" {
					return strings.TrimSpace(v.Name)
				}
			}
		}
	}
	return ""
}
