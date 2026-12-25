package plugin_svc

import (
	"context"
	"slices"

	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
)

func (s *Service) initInboundHandlers() {
	s.rpcHandlers = &pluginrpc.Handlers{
		DeviceFingerprint: s.localFingerprint(),
		Plugins:           &rpcPluginHostAdapter{Host: s.host, svc: s},
		PluginSecrets:     s.secretStore,
		PluginDefs:        &rpcPluginStoreAdapter{svc: s},
		Store:             s.store,
		Bindings:          s.bindings,
		BindPersister:     &rpcBindPersisterAdapter{svc: s},
		Calls:             &rpcCallOpenerAdapter{svc: s},
		Events:            &rpcEventAcceptorAdapter{svc: s},
		Now:               s.now,
	}
}

type rpcPluginHostAdapter struct {
	*pluginhost.Host
	svc *Service
}

func (a *rpcPluginHostAdapter) Retry(ctx context.Context, syncID string) pluginhost.Status {
	return a.svc.retryLocalPlugin(ctx, syncID)
}

// InboundPluginPort 返回供桌面端入站 RPC 注册面（internal/peer）挂载的 wireinbound.PluginPort。
func (s *Service) InboundPluginPort() wireinbound.PluginPort {
	if s == nil || s.rpcHandlers == nil {
		return nil
	}
	return s.rpcHandlers.PluginPort()
}

type rpcPluginStoreAdapter struct{ svc *Service }

func (a *rpcPluginStoreAdapter) LookupPlugin(ctx context.Context, syncID string) (*pluginrpc.PluginDefinition, bool, error) {
	if a.svc.pluginsRepo == nil || syncID == "" {
		return nil, false, nil
	}
	row, err := a.svc.pluginsRepo.FindBySyncID(ctx, syncID)
	if err != nil || row == nil {
		return nil, false, err
	}
	manifest, _ := row.GetManifest()
	placement, _ := row.GetPlacement()
	modes, _ := row.GetToolModes()
	agents, _ := row.GetAgentSyncIDs()
	excluded, _ := row.GetExcludedAgentSyncIDs()
	return &pluginrpc.PluginDefinition{
		SyncID:               row.SyncID,
		Key:                  row.Key,
		Enabled:              row.Enabled,
		Placement:            placement,
		Manifest:             manifest,
		ToolModes:            modes.ToWire(),
		AgentSyncIDs:         slices.Clone(agents),
		AutoGrant:            row.AutoGrant,
		ExcludedAgentSyncIDs: slices.Clone(excluded),
	}, true, nil
}

type rpcBindPersisterAdapter struct{ svc *Service }

func (a *rpcBindPersisterAdapter) AddBoundPerson(ctx context.Context, pluginSyncID string, person extidentity.Person) error {
	return a.svc.addBoundPerson(ctx, pluginSyncID, person)
}

type rpcCallOpenerAdapter struct{ svc *Service }

// OpenCall 处理别的设备打开的调用。会话不由本机处理的一律拒绝，绝不再向外转发，避免跨设备环路。
func (a *rpcCallOpenerAdapter) OpenCall(ctx context.Context, req plugingate.OpenCallRequest) (plugingate.Call, error) {
	if req.Pinned == nil {
		target, _, err := a.svc.callTarget(ctx, req.ConversationID, "")
		if err != nil {
			return nil, sessionUnavailable()
		}
		if target != "" {
			return nil, &plugingate.CallError{Code: plugingate.CallSessionReadOnly, Message: "当前会话不在这台设备上运行"}
		}
	}
	if req.Page != nil {
		page, err := a.svc.verifyStoredPage(ctx, req.ConversationID, req.Page.CallID, req.PluginSyncID)
		if err != nil {
			return nil, err
		}
		a.svc.gate.RegisterPageCallWithVersion(req.ConversationID, req.Page.CallID, page.pluginSyncID, page.pluginVersion)
	}
	return a.svc.gate.OpenCall(ctx, req)
}

type rpcEventAcceptorAdapter struct{ svc *Service }

func (a *rpcEventAcceptorAdapter) Accept(ctx context.Context, pluginSyncID string, events []pluginhost.Event) ([]string, error) {
	if a.svc.inbox == nil {
		return nil, pluginhost.ErrUnavailable
	}
	pe, err := FromHostEvents(events)
	if err != nil {
		return nil, err
	}
	return a.svc.inbox.Accept(ctx, pluginSyncID, pe)
}
