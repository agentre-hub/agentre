package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// pluginEventToHost 将 pluginevents.Event 映射为 pluginhost.Event，保留完整 JSON 载荷
// （包含 owned / startedBy / pending / app / agent / device / body 等全部字段）。
func pluginEventToHost(ev pluginevents.Event) (pluginhost.Event, error) {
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

// pluginEventFromHost 将 pluginhost.Event 还原为 pluginevents.Event；优先解码 Raw 中的
// 完整契约 JSON，并补齐信封层字段，确保 owned / startedBy / pending / app 跨线不丢失。
func pluginEventFromHost(ev pluginhost.Event) (pluginevents.Event, error) {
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
	if out.StartedBy == "" {
		out.StartedBy = ev.StartedBy
	}
	return out, nil
}

func pluginEventsToHost(events []pluginevents.Event) ([]pluginhost.Event, error) {
	if len(events) == 0 {
		return nil, nil
	}
	out := make([]pluginhost.Event, len(events))
	for i, ev := range events {
		mapped, err := pluginEventToHost(ev)
		if err != nil {
			return nil, err
		}
		out[i] = mapped
	}
	return out, nil
}

func pluginEventsFromHost(events []pluginhost.Event) ([]pluginevents.Event, error) {
	if len(events) == 0 {
		return nil, nil
	}
	out := make([]pluginevents.Event, len(events))
	for i, ev := range events {
		mapped, err := pluginEventFromHost(ev)
		if err != nil {
			return nil, err
		}
		out[i] = mapped
	}
	return out, nil
}

// newRemotePluginDeliver 构造 pluginevents.Publisher 的跨设备投递端口，经由
// pluginrpc.DeviceClient 把事件批次转发到插件固定所在的远端执行端。
func newRemotePluginDeliver(client *pluginrpc.DeviceClient) func(ctx context.Context, deviceFingerprint, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
	return func(ctx context.Context, deviceFingerprint, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
		hostEvents, err := pluginEventsToHost(events)
		if err != nil {
			return nil, err
		}
		return client.Events(ctx, deviceFingerprint, pluginSyncID, hostEvents)
	}
}

// pluginSubscriptionsFromSnapshot 根据当前快照生成全部已启用插件的事件订阅视图。
// 声明了事件或回调能力的已启用插件都会进入订阅表（即使未勾选非自管事件开关，
// 自管会话的事件仍需按 owned 规则投递）。
func pluginSubscriptionsFromSnapshot(plugins []syncwire.SnapshotPlugin) []pluginevents.Subscription {
	if len(plugins) == 0 {
		return nil
	}
	out := make([]pluginevents.Subscription, 0, len(plugins))
	for _, p := range plugins {
		if !p.Enabled || p.SyncID == "" {
			continue
		}
		if len(p.Manifest.Events) == 0 && len(p.Manifest.Callbacks) == 0 {
			continue
		}
		declared := make(map[string]bool, len(p.Manifest.Events))
		for _, kind := range p.Manifest.Events {
			declared[kind] = true
		}
		kinds := make(map[string]bool)
		var includeBody bool
		if p.Link != nil {
			for kind, enabled := range p.Link.Events {
				if enabled && declared[kind] {
					kinds[kind] = true
				}
			}
			includeBody = p.Link.IncludeBody && p.Manifest.EventBody
		}
		var targetFP string
		if p.Placement.Mode == syncwire.PluginPlacementDevice {
			targetFP = strings.TrimSpace(p.Placement.DeviceFingerprint)
		}
		out = append(out, pluginevents.Subscription{
			PluginSyncID:      p.SyncID,
			Kinds:             kinds,
			IncludeBody:       includeBody,
			HasCallbacks:      len(p.Manifest.Callbacks) > 0,
			DeviceFingerprint: targetFP,
		})
	}
	return out
}

// pluginContextFromSnapshot 为单个插件构造投递 agentre_events 时附带的当前事实上下文。
// memberName 从引擎快照解析成员显示名；未知时保持空串，不把内部 syncID 冒充名字。
func pluginContextFromSnapshot(p syncwire.SnapshotPlugin, memberName func(syncID string) string) *pluginevents.Context {
	ctx := &pluginevents.Context{
		People: []pluginevents.ContextPerson{},
		Agents: []pluginevents.ContextAgent{},
	}
	if p.Link == nil {
		return ctx
	}
	resolveName := func(syncID string) string {
		if memberName == nil {
			return ""
		}
		return strings.TrimSpace(memberName(syncID))
	}
	if len(p.Link.People) > 0 {
		ctx.People = make([]pluginevents.ContextPerson, len(p.Link.People))
		for i, person := range p.Link.People {
			ctx.People[i] = pluginevents.ContextPerson{
				ExternalID: person.ExternalID,
				Name:       person.Name,
			}
		}
	}
	if len(p.Link.CreateAgentSyncIDs) > 0 {
		ctx.Agents = make([]pluginevents.ContextAgent, len(p.Link.CreateAgentSyncIDs))
		for i, agentSyncID := range p.Link.CreateAgentSyncIDs {
			ctx.Agents[i] = pluginevents.ContextAgent{
				SyncID: agentSyncID,
				Name:   resolveName(agentSyncID),
			}
		}
	}
	if defID := strings.TrimSpace(p.Link.DefaultAgentSyncID); defID != "" {
		ctx.DefaultAgent = &pluginevents.ContextAgent{
			SyncID: defID,
			Name:   resolveName(defID),
		}
	}
	ctx.Can = pluginevents.ContextCan{
		Reply:   p.Link.Can.Reply,
		Approve: p.Link.Can.Approve,
		Create:  p.Link.Can.Create,
	}
	return ctx
}
