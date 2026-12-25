package app_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func (s *Service) initInboundHandlers() {
	s.rpcHandlers = &pluginrpc.Handlers{
		DeviceFingerprint: s.localFingerprint(),
		Apps:              &rpcAppHostAdapter{Manager: s.manager, svc: s},
		AppSessionLister:  &rpcAppSessionLister{svc: s},
		WebApps:           &rpcWebAppInstaller{svc: s},
		Store:             s.store,
		AccessRequests:    s.access,
		Now:               s.now,
	}
}

// InboundAppPort 返回供桌面端入站 RPC 注册面（internal/peer）挂载的 wireinbound.AppPort。
func (s *Service) InboundAppPort() wireinbound.AppPort {
	if s == nil || s.rpcHandlers == nil {
		return nil
	}
	return s.rpcHandlers.AppPort()
}

// InboundSetSecrets 处理 subject.kind=="app" 的入站 PLUGIN_SET_SECRETS 请求。
func (s *Service) InboundSetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	if s == nil || s.rpcHandlers == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	return s.rpcHandlers.PluginSetSecrets(ctx, req)
}

type rpcAppHostAdapter struct {
	*apphost.Manager
	svc *Service
}

func (a *rpcAppHostAdapter) Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error) {
	out, err := a.Manager.Install(ctx, req)
	if err == nil {
		a.svc.notifyChanged()
	}
	return out, err
}

func (a *rpcAppHostAdapter) Upgrade(ctx context.Context, appID string, req apphost.UpgradeRequest) (apphost.App, error) {
	out, err := a.Manager.Upgrade(ctx, appID, req)
	if err == nil {
		a.svc.notifyChanged()
	}
	return out, err
}

func (a *rpcAppHostAdapter) Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error) {
	out, err := a.Manager.Control(ctx, appID, action)
	if err == nil {
		if action == apphost.ActionDelete {
			if a.svc.appSessionsRepo != nil {
				_ = a.svc.appSessionsRepo.DeleteBySubject(ctx, app_entity.SubjectKindApp, appID)
			}
			a.svc.deleteProgramAppShareBestEffort(appID, a.svc.localFingerprint())
		}
		a.svc.notifyChanged()
	}
	return out, err
}

func (a *rpcAppHostAdapter) Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error) {
	out, err := a.Manager.Update(ctx, appID, req)
	if err == nil {
		a.svc.notifyChanged()
	}
	return out, err
}

func (a *rpcAppHostAdapter) SetSecrets(ctx context.Context, appID string, values map[string]string, remove []string) (apphost.App, error) {
	out, err := a.Manager.SetSecrets(ctx, appID, values, remove)
	if err == nil {
		a.svc.notifyChanged()
	}
	return out, err
}

type rpcAppSessionLister struct {
	svc *Service
}

func (l *rpcAppSessionLister) ListAppSessions(ctx context.Context, appID string) ([]pluginrpc.AppStartedSession, error) {
	views, err := l.svc.listLocalAppSessions(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]pluginrpc.AppStartedSession, 0, len(views))
	for _, v := range views {
		out = append(out, pluginrpc.AppStartedSession{
			ConversationID: v.ConversationID,
			Title:          v.Title,
			AgentSyncID:    v.AgentSyncID,
			AgentName:      v.AgentName,
			State:          v.State,
			CreatedAt:      v.UpdatedAt,
		})
	}
	return out, nil
}

type rpcWebAppInstaller struct {
	svc *Service
}

func (w *rpcWebAppInstaller) InstallWebApp(ctx context.Context, dir string, manifest *pluginspec.App) (apphost.App, error) {
	view, err := w.svc.upsertWebAppFromDirectory(ctx, dir, manifest)
	if err != nil {
		return apphost.App{}, err
	}
	return apphost.App{
		ID:        view.ID,
		Name:      view.Name,
		Icon:      view.Icon,
		Kind:      syncwire.AppKindWeb,
		State:     apphost.StateRunning,
		Dir:       dir,
		Panel:     manifest.Panel,
		Shareable: manifest.Shareable,
	}, nil
}
