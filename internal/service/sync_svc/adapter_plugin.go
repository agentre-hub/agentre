package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

var (
	errLocalOnlyPluginKeyConflict = errors.New("sync: plugin key is held by a local-only plugin")
	errPluginKeyTaken             = errors.New("sync: plugin key is held by another plugin")
)

// ── 自定义插件市场来源 ──────────────────────────────────────────────────────

type pluginSourceAdapter struct{ baseAdapter }

func (pluginSourceAdapter) kind() string { return syncwire.KindPluginSource }

func (pluginSourceAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &plugin_entity.PluginSource{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPluginSource, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.PluginSourcePayload{
		Name: row.Name,
		URL:  row.URL,
		Ref:  row.Ref,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{SyncID: row.SyncID, UpdatedAt: row.Updatetime, Payload: payload}, nil
}

func (pluginSourceAdapter) refs(*inbound) []ref { return nil }

func (pluginSourceAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	if err := syncwire.GuardPayload(syncwire.KindPluginSource, in.Payload); err != nil {
		return err
	}
	var p syncwire.PluginSourcePayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &plugin_entity.PluginSource{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPluginSource, in.SyncID, row)
	if err != nil {
		return err
	}
	row.Name, row.URL, row.Ref = p.Name, p.URL, p.Ref
	row.Status = consts.ACTIVE
	row.SyncID = in.SyncID
	if err := row.Check(); err != nil {
		return err
	}
	if !found {
		return plugin_repo.PluginSource().Create(ctx, row)
	}
	return plugin_repo.PluginSource().Update(ctx, row)
}

func (pluginSourceAdapter) remove(ctx context.Context, in *inbound) error {
	row := &plugin_entity.PluginSource{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPluginSource, in.SyncID, row)
	if err != nil || !found {
		return err
	}
	return plugin_repo.PluginSource().Delete(ctx, row.ID)
}

// ── 插件 ────────────────────────────────────────────────────────────────────

// pluginAdapter 同步已安装插件定义（不含任何密钥值）。
// local_only（仅此设备）行永不导出，也不被远端墓碑删掉。下行落地走 landPlugin。
type pluginAdapter struct{ baseAdapter }

func (pluginAdapter) kind() string { return syncwire.KindPlugin }

func (pluginAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &plugin_entity.Plugin{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPlugin, syncID, row)
	if err != nil || !found || row.LocalOnly {
		return nil, err
	}
	// 账号还不认识的界面插件从不上行，不论它怎样进了队列：server 只会拒绝。
	if row.SyncVersion == 0 && row.HasUI() {
		return nil, nil
	}
	return pluginOutbound(row)
}

func pluginOutbound(row *plugin_entity.Plugin) (*outbound, error) {
	if err := row.Check(); err != nil {
		return nil, err
	}
	src, err := row.GetSource()
	if err != nil {
		return nil, err
	}
	manifest, err := row.GetManifest()
	if err != nil {
		return nil, err
	}
	cfg, err := row.GetConfig()
	if err != nil {
		return nil, err
	}
	if len(cfg) == 0 {
		cfg = nil
	}
	placement, err := row.GetPlacement()
	if err != nil {
		return nil, err
	}
	modes, err := row.GetToolModes()
	if err != nil {
		return nil, err
	}
	agentSyncIDs, err := row.GetAgentSyncIDs()
	if err != nil {
		return nil, err
	}
	if len(agentSyncIDs) == 0 {
		agentSyncIDs = nil
	}
	excludedAgentSyncIDs, err := row.GetExcludedAgentSyncIDs()
	if err != nil {
		return nil, err
	}
	if len(excludedAgentSyncIDs) == 0 {
		excludedAgentSyncIDs = nil
	}
	link, err := row.GetLink()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.PluginPayload{
		Key:                  row.Key,
		Name:                 row.Name,
		Version:              row.Version,
		Description:          row.Description,
		Icon:                 row.Icon,
		Enabled:              row.Enabled,
		ClaimedAt:            row.ClaimedAt,
		Source:               src,
		Manifest:             manifest,
		Config:               cfg,
		Placement:            placement,
		ToolModes:            modes.ToWire(),
		AgentSyncIDs:         agentSyncIDs,
		AutoGrant:            row.AutoGrant,
		ExcludedAgentSyncIDs: excludedAgentSyncIDs,
		Link:                 link,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{SyncID: row.SyncID, UpdatedAt: row.Updatetime, Payload: payload}, nil
}

// refs 插件里的 source_sync_id 与 agent_sync_ids 全部直接以同步标识存储，不解析本地自增 ID，
// 避免已删除来源或成员卡住插件同步。
func (pluginAdapter) refs(*inbound) []ref { return nil }

func decodePlugin(in *inbound) (syncwire.PluginPayload, error) {
	var p syncwire.PluginPayload
	if err := syncwire.GuardPayload(syncwire.KindPlugin, in.Payload); err != nil {
		return p, err
	}
	return p, json.Unmarshal(in.Payload, &p)
}

// apply 落的是「没能同步的改动」里留着的一份，见 applyLocally。
func (pluginAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	p, err := decodePlugin(in)
	if err != nil {
		return err
	}
	row := &plugin_entity.Plugin{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPlugin, in.SyncID, row)
	if err != nil {
		return err
	}
	if !found {
		held, ferr := plugin_repo.Plugin().FindByKey(ctx, p.Key)
		if ferr != nil {
			return ferr
		}
		if held != nil {
			if held.LocalOnly {
				return fmt.Errorf("plugin key %q: %w", p.Key, errLocalOnlyPluginKeyConflict)
			}
			if held.HasUI() {
				// 它的来源与版本归 server 管，不能被一份旧记录换掉。
				return fmt.Errorf("plugin key %q: %w", p.Key, errPluginKeyTaken)
			}
			row = held
			found = true
		}
	}
	if err := fillPlugin(row, in.SyncID, p); err != nil {
		return err
	}
	if !found {
		return plugin_repo.Plugin().Create(ctx, row)
	}
	return plugin_repo.Plugin().Update(ctx, row)
}

// fillPlugin 把一份定义写进 row，本机状态不动。
func fillPlugin(row *plugin_entity.Plugin, syncID string, p syncwire.PluginPayload) error {
	row.Key = p.Key
	row.Name = p.Name
	row.Version = p.Version
	row.Description = p.Description
	row.Icon = p.Icon
	row.Enabled = p.Enabled
	row.ClaimedAt = p.ClaimedAt
	row.LocalOnly = false
	row.LocalDir = ""
	row.Status = consts.ACTIVE
	row.SyncID = syncID
	if err := row.SetSource(p.Source); err != nil {
		return err
	}
	if err := row.SetManifest(p.Manifest); err != nil {
		return err
	}
	if err := row.SetConfig(p.Config); err != nil {
		return err
	}
	if err := row.SetPlacement(p.Placement); err != nil {
		return err
	}
	if err := row.SetToolModes(plugin_entity.ToolModesFromWire(p.ToolModes)); err != nil {
		return err
	}
	if err := row.SetAgentSyncIDs(p.AgentSyncIDs); err != nil {
		return err
	}
	row.AutoGrant = p.AutoGrant
	if err := row.SetExcludedAgentSyncIDs(p.ExcludedAgentSyncIDs); err != nil {
		return err
	}
	if err := row.SetLink(p.Link); err != nil {
		return err
	}
	return row.Check()
}

func (pluginAdapter) remove(ctx context.Context, in *inbound) error {
	row := &plugin_entity.Plugin{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindPlugin, in.SyncID, row)
	if err != nil || !found || row.LocalOnly {
		return err
	}
	return plugin_repo.Plugin().Delete(ctx, row.ID)
}

// removeAgentFromPlugins 在 Agent 被同步墓碑删除时，从全部活跃插件的 agent_sync_ids、
// excluded_agent_sync_ids 与 link.create_agent_sync_ids 中摘除该 Agent，并为受影响且归属账号的同步插件排上行更新。
func removeAgentFromPlugins(ctx context.Context, agentSyncID string) error {
	if agentSyncID == "" {
		return nil
	}
	plugins, err := plugin_repo.Plugin().List(ctx)
	if err != nil || len(plugins) == 0 {
		return err
	}
	now := time.Now().UnixMilli()
	var queued []*syncqueue_entity.OutboundQueueItem
	for _, p := range plugins {
		changed, err := p.RemoveAgentSyncID(agentSyncID)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		if err := plugin_repo.Plugin().Update(ctx, p); err != nil {
			return err
		}
		if p.LocalOnly || p.SyncID == "" || p.SyncAccountID == 0 {
			continue
		}
		queued = append(queued, &syncqueue_entity.OutboundQueueItem{
			SyncAccountID: p.SyncAccountID,
			EntityType:    syncwire.KindPlugin,
			LocalID:       p.ID,
			EntitySyncID:  p.SyncID,
			Op:            OpUpdate,
			BaseVersion:   p.SyncVersion,
			QueuedAt:      now,
		})
	}
	if len(queued) == 0 {
		return nil
	}
	return syncqueue_repo.OutboundQueue().CreateMany(ctx, queued)
}

// ── 网页应用 ────────────────────────────────────────────────────────────────

type webAppAdapter struct{ baseAdapter }

func (webAppAdapter) kind() string { return syncwire.KindWebApp }

func (webAppAdapter) load(ctx context.Context, syncID string) (*outbound, error) {
	row := &app_entity.WebApp{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindWebApp, syncID, row)
	if err != nil || !found {
		return nil, err
	}
	panel, err := row.GetPanel()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(syncwire.WebAppPayload{
		Name:                 row.Name,
		Icon:                 row.Icon,
		HTML:                 row.HTML,
		OriginConversationID: row.OriginConversationID,
		Panel:                panel,
		Shareable:            row.Shareable,
	})
	if err != nil {
		return nil, err
	}
	return &outbound{SyncID: row.SyncID, UpdatedAt: row.Updatetime, Payload: payload}, nil
}

func (webAppAdapter) refs(*inbound) []ref { return nil }

func (webAppAdapter) apply(ctx context.Context, in *inbound, _ map[string]int64) error {
	if err := syncwire.GuardPayload(syncwire.KindWebApp, in.Payload); err != nil {
		return err
	}
	var p syncwire.WebAppPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return err
	}
	row := &app_entity.WebApp{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindWebApp, in.SyncID, row)
	if err != nil {
		return err
	}
	row.Name = p.Name
	row.Icon = p.Icon
	row.HTML = p.HTML
	row.OriginConversationID = p.OriginConversationID
	row.Shareable = p.Shareable
	if err := row.SetPanel(p.Panel); err != nil {
		return err
	}
	row.Status = consts.ACTIVE
	row.SyncID = in.SyncID
	if err := row.Check(); err != nil {
		return err
	}
	if !found {
		return app_repo.WebApp().Create(ctx, row)
	}
	return app_repo.WebApp().Update(ctx, row)
}

func (webAppAdapter) remove(ctx context.Context, in *inbound) error {
	row := &app_entity.WebApp{}
	found, err := syncstate_repo.SyncState().FindRow(ctx, syncwire.KindWebApp, in.SyncID, row)
	if err != nil || !found {
		return err
	}
	return app_repo.WebApp().Delete(ctx, row.ID)
}
