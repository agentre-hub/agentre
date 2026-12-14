package bootstrap

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	ctlEndpointEnvName = "AGENTRE_CTL_ENDPOINT"
	ctlTokenEnvName    = "AGENTRE_CTL_TOKEN" //nolint:gosec // G101: 环境变量名，不是凭据值
)

// ── 桌面端应用服务适配端口 ───────────────────────────────────────────────────

type appRemoteDevicesAdapter struct{}

func (appRemoteDevicesAdapter) DeviceFingerprint() (devicefp.Carrier, error) {
	rd := remote_device_svc.Default()
	if rd == nil {
		return "", nil
	}
	return rd.DeviceFingerprint()
}

func (appRemoteDevicesAdapter) List(ctx context.Context) ([]*app_svc.RemoteDeviceSummary, error) {
	rd := remote_device_svc.Default()
	if rd == nil {
		return nil, nil
	}
	views, err := rd.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*app_svc.RemoteDeviceSummary, 0, len(views))
	for _, v := range views {
		if v == nil {
			continue
		}
		out = append(out, &app_svc.RemoteDeviceSummary{
			ID:                v.ID,
			Name:              v.Name,
			DaemonFingerprint: v.DaemonFingerprint,
			Online:            v.Online,
			LeftAccount:       v.LeftAccount,
			RevokesOnRemove:   v.RevokesOnRemove,
		})
	}
	return out, nil
}

type appDeviceFactsAdapter struct{}

func (appDeviceFactsAdapter) List(ctx context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	svc := device_facts_svc.Default()
	if svc == nil {
		return nil, nil
	}
	return svc.List(ctx)
}

type appAccountDevicesAdapter struct{}

func (appAccountDevicesAdapter) ListDevices(ctx context.Context) ([]app_svc.AccountDeviceSummary, error) {
	svc := server_svc.Server()
	if svc == nil {
		return nil, nil
	}
	devs, err := svc.ListDevices(ctx)
	if err != nil {
		if errors.Is(err, server_svc.ErrNotLoggedIn) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]app_svc.AccountDeviceSummary, 0, len(devs))
	for _, d := range devs {
		out = append(out, app_svc.AccountDeviceSummary{
			Fingerprint:  d.Fingerprint,
			Name:         d.Name,
			Kind:         d.Kind,
			Online:       d.Online,
			IsThisDevice: d.IsThisDevice,
		})
	}
	return out, nil
}

// ── 专用身份（插件与应用共用同一 Issuer、Bindings 与 Policy） ─────────────────

type pluginIdentityAdapter struct {
	issuer   *extidentity.Issuer
	endpoint func() string
}

func newPluginIdentityAdapter(issuer *extidentity.Issuer, endpoint func() string) pluginhost.IdentityIssuer {
	return &pluginIdentityAdapter{issuer: issuer, endpoint: endpoint}
}

func (a *pluginIdentityAdapter) Issue(syncID string) (pluginhost.IdentityLease, error) {
	sub := extidentity.Subject{Kind: extidentity.KindPlugin, ID: syncID}
	tok, err := a.issuer.Issue(sub)
	if err != nil {
		return pluginhost.IdentityLease{}, err
	}
	env := []string{ctlTokenEnvName + "=" + tok}
	if a.endpoint != nil {
		if ep := strings.TrimSpace(a.endpoint()); ep != "" {
			env = append(env, ctlEndpointEnvName+"="+ep)
		}
	}
	return pluginhost.IdentityLease{
		Env:     env,
		Secrets: []string{tok},
		Revoke:  func() { a.issuer.Revoke(sub) },
	}, nil
}

type appIdentityAdapter struct {
	issuer   *extidentity.Issuer
	endpoint func() string
}

func newAppIdentityAdapter(issuer *extidentity.Issuer, endpoint func() string) apphost.IdentityIssuer {
	return &appIdentityAdapter{issuer: issuer, endpoint: endpoint}
}

func (a *appIdentityAdapter) Issue(appID string) ([]string, error) {
	sub := extidentity.Subject{Kind: extidentity.KindApp, ID: appID}
	tok, err := a.issuer.Issue(sub)
	if err != nil {
		return nil, err
	}
	env := []string{ctlTokenEnvName + "=" + tok}
	if a.endpoint != nil {
		if ep := strings.TrimSpace(a.endpoint()); ep != "" {
			env = append(env, ctlEndpointEnvName+"="+ep)
		}
	}
	return env, nil
}

func (a *appIdentityAdapter) Revoke(appID string) {
	a.issuer.Revoke(extidentity.Subject{Kind: extidentity.KindApp, ID: appID})
}

type desktopExtGrants struct{}

func (desktopExtGrants) App(id string) (extidentity.AppGrant, bool) {
	svc := app_svc.App()
	if svc == nil {
		return extidentity.AppGrant{}, false
	}
	return svc.GetAppGrant(id)
}

func (desktopExtGrants) Plugin(syncID string) (extidentity.PluginGrant, bool) {
	repo := plugin_repo.Plugin()
	if repo == nil || strings.TrimSpace(syncID) == "" {
		return extidentity.PluginGrant{}, false
	}
	row, err := repo.FindBySyncID(context.Background(), syncID)
	if err != nil || row == nil || !row.Enabled {
		return extidentity.PluginGrant{}, false
	}
	link, _ := row.GetLink()
	grant := extidentity.PluginGrant{Enabled: true}
	if link != nil {
		grant.CanReply = link.Can.Reply
		grant.CanApprove = link.Can.Approve
		grant.CanCreate = link.Can.Create
		grant.CreateAgentSyncIDs = slices.Clone(link.CreateAgentSyncIDs)
		for _, p := range link.People {
			grant.People = append(grant.People, extidentity.Person{
				ExternalID: p.ExternalID,
				Name:       p.Name,
				BoundAt:    p.BoundAt,
			})
		}
	}
	return grant, true
}

type desktopExtSessions struct{}

func (desktopExtSessions) Owner(conversationID string) (extidentity.Subject, bool) {
	repo := app_repo.AppSession()
	if repo == nil || strings.TrimSpace(conversationID) == "" {
		return extidentity.Subject{}, false
	}
	rows, err := repo.ListByConversation(context.Background(), conversationID)
	if err != nil {
		return extidentity.Subject{}, false
	}
	for _, r := range rows {
		if r == nil || r.Kind != app_entity.SessionKindStarted {
			continue
		}
		sub := extidentity.Subject{Kind: extidentity.SubjectKind(r.SubjectKind), ID: r.SubjectID}
		if sub.Valid() {
			return sub, true
		}
	}
	return extidentity.Subject{}, false
}

func (desktopExtSessions) Running(subject extidentity.Subject) int {
	asRepo := app_repo.AppSession()
	if asRepo == nil || !subject.Valid() {
		return 0
	}
	n, err := asRepo.CountRunningBySubject(context.Background(), string(subject.Kind), subject.ID)
	if err != nil {
		return 0
	}
	return int(n)
}

type notifiedChecker interface {
	WasConversationNotified(pluginSyncID, conversationID string) bool
}

func (desktopExtSessions) Notified(pluginSyncID, conversationID string) bool {
	if strings.TrimSpace(pluginSyncID) == "" || strings.TrimSpace(conversationID) == "" {
		return false
	}
	if p := plugin_svc.Plugin(); p != nil {
		if checker, ok := p.(notifiedChecker); ok && checker.WasConversationNotified(pluginSyncID, conversationID) {
			return true
		}
	}
	repo := app_repo.AppSession()
	if repo == nil {
		return false
	}
	rows, err := repo.ListByConversation(context.Background(), conversationID)
	if err != nil {
		return false
	}
	for _, r := range rows {
		if r != nil &&
			r.SubjectKind == app_entity.SubjectKindPlugin &&
			r.SubjectID == pluginSyncID &&
			r.Kind == app_entity.SessionKindNotified {
			return true
		}
	}
	return false
}

// persistPluginNotified 把插件收到过事件的会话落进 app_sessions（kind=notified），
// 保证桌面端重启后插件仍可回复重启前收到过通知的会话。
func persistPluginNotified(pluginSyncID, conversationID string) {
	repo := app_repo.AppSession()
	if repo == nil || strings.TrimSpace(pluginSyncID) == "" || strings.TrimSpace(conversationID) == "" {
		return
	}
	if err := repo.Record(context.Background(), &app_entity.AppSession{
		ConversationID: conversationID,
		SubjectKind:    app_entity.SubjectKindPlugin,
		SubjectID:      pluginSyncID,
		Kind:           app_entity.SessionKindNotified,
	}); err != nil {
		logger.Default().Warn("bootstrap.persistPluginNotified: record failed",
			zap.String("pluginSyncId", pluginSyncID), zap.Error(err))
	}
}

type desktopExtHost struct {
	bindings *extidentity.Bindings
}

func (h desktopExtHost) SubjectName(ctx context.Context, sub extidentity.Subject) string {
	switch sub.Kind {
	case extidentity.KindApp:
		if svc := app_svc.App(); svc != nil {
			return svc.AppDisplayName(sub.ID)
		}
	case extidentity.KindPlugin:
		if repo := plugin_repo.Plugin(); repo != nil {
			if row, err := repo.FindBySyncID(ctx, sub.ID); err == nil && row != nil {
				return row.Name
			}
		}
	}
	return ""
}

func (h desktopExtHost) RequestAppAccess(ctx context.Context, appID string) error {
	svc := app_svc.App()
	if svc == nil {
		return extidentity.ErrNotGranted
	}
	return svc.RequestAppAccess(ctx, appID)
}

func (h desktopExtHost) RecordSessionOwner(ctx context.Context, conversationID string, sub extidentity.Subject, person string) error {
	repo := app_repo.AppSession()
	if repo == nil {
		return nil
	}
	return repo.Record(ctx, &app_entity.AppSession{
		ConversationID: conversationID,
		SubjectKind:    string(sub.Kind),
		SubjectID:      sub.ID,
		Kind:           app_entity.SessionKindStarted,
		Person:         person,
	})
}

func (h desktopExtHost) RedeemBind(_ context.Context, pluginSyncID, code, externalID, name string) error {
	if h.bindings == nil {
		return extidentity.ErrCodeInvalid
	}
	return h.bindings.Redeem(pluginSyncID, code, externalID, name)
}

func (h desktopExtHost) NotePluginTurn(conversationID, pluginSyncID, externalID string) func() {
	if p := plugin_svc.Plugin(); p != nil {
		return p.NotePluginTurn(conversationID, pluginSyncID, externalID)
	}
	return func() {}
}

// initAppsAndExtIdentity 装配桌面端应用域服务，并用同一套 Issuer / Bindings / Policy
// 向 ctl_svc 接线插件与应用的专用身份以及 agrctl 应用管理网关。
func initAppsAndExtIdentity(
	ctx context.Context,
	dataDir, agrctlPath string,
	gw *httpgateway.Gateway,
	issuer *extidentity.Issuer,
	bindings *extidentity.Bindings,
) {
	if prev := app_svc.App(); prev != nil {
		_ = prev.Close(context.Background())
	}

	endpointFn := func() string {
		if gw != nil {
			return gw.URL()
		}
		return ""
	}

	var eventsPub app_svc.EventPublisher
	if p := plugin_svc.Plugin(); p != nil {
		eventsPub = p.Publisher()
	}

	var shareClient server_svc.AppShareClient
	if srv := server_svc.Server(); srv != nil {
		if c, ok := srv.(server_svc.AppShareClient); ok {
			shareClient = c
		}
	}

	agrctlDir := ""
	if strings.TrimSpace(agrctlPath) != "" {
		agrctlDir = filepath.Dir(agrctlPath)
	}

	svc, err := app_svc.New(ctx, app_svc.Deps{
		WebApps:        app_repo.WebApp(),
		DeviceApps:     app_repo.DeviceApp(),
		AppSessions:    app_repo.AppSession(),
		PortForwards:   port_forward_repo.NewPortForward(),
		Sessions:       chat_repo.Session(),
		Agents:         agent_repo.Agent(),
		Keychain:       keychain.Default(),
		Identity:       newAppIdentityAdapter(issuer, endpointFn),
		DeviceFacts:    appDeviceFactsAdapter{},
		RemoteDevices:  appRemoteDevicesAdapter{},
		AccountDevices: appAccountDevicesAdapter{},
		ShareClient:    shareClient,
		Events:         eventsPub,
		OnFactsChanged: notifyDeviceFactsFastChange,
		DataDir:        dataDir,
		AgrctlDir:      agrctlDir,
	})
	if err != nil {
		logger.Ctx(ctx).Warn("bootstrap.initAppsAndExtIdentity: init app service failed", zap.Error(err))
		return
	}
	app_svc.RegisterApp(svc)

	grants := desktopExtGrants{}
	sessions := desktopExtSessions{}
	policy := extidentity.NewPolicy(grants, sessions)
	ctl_svc.Default().RegisterExtIdentity(ctl_svc.ExtIdentityConfig{
		Verifier: issuer,
		Policy:   policy,
		Grants:   grants,
		Sessions: sessions,
		Host:     desktopExtHost{bindings: bindings},
	})
	ctl_svc.Default().RegisterApps(svc.CtlAppGateway())
	chat_svc.RegisterSessionOriginLookup(lookupSessionOrigins)
}

// lookupSessionOrigins 从 app_sessions 批量反查会话发起方（应用或插件），供对话列表展示来源标记。
func lookupSessionOrigins(ctx context.Context, conversationIDs []string) map[string]*agentruntime.TurnOrigin {
	repo := app_repo.AppSession()
	if repo == nil || len(conversationIDs) == 0 {
		return nil
	}
	host := desktopExtHost{}
	out := make(map[string]*agentruntime.TurnOrigin)
	for _, cid := range conversationIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		rows, err := repo.ListByConversation(ctx, cid)
		if err != nil {
			continue
		}
		for _, row := range rows {
			if row == nil || row.Kind != app_entity.SessionKindStarted {
				continue
			}
			sub := extidentity.Subject{
				Kind: extidentity.SubjectKind(row.SubjectKind),
				ID:   row.SubjectID,
			}
			if !sub.Valid() {
				continue
			}
			name := strings.TrimSpace(host.SubjectName(ctx, sub))
			if name == "" {
				name = row.SubjectID
			}
			origin := &agentruntime.TurnOrigin{
				Kind: row.SubjectKind,
				Name: name,
			}
			if row.SubjectKind == app_entity.SubjectKindPlugin && strings.TrimSpace(row.Person) != "" {
				origin.Person = strings.TrimSpace(row.Person)
			}
			out[cid] = origin
			break
		}
	}
	return out
}

// AppBoot 在 App.Startup 阶段后台启动开机自启的程序应用（不阻塞窗口启动）。
func AppBoot(ctx context.Context) {
	if svc := app_svc.App(); svc != nil {
		logger.Ctx(ctx).Debug("bootstrap.AppBoot: starting app service autostart")
		svc.Start(ctx)
	}
}

// AppShutdown 在桌面端退出时优雅停止所有本机程序应用子进程，不留孤儿进程。
func AppShutdown(ctx context.Context) error {
	if svc := app_svc.App(); svc != nil {
		logger.Ctx(ctx).Debug("bootstrap.AppShutdown: closing app service")
		if err := svc.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("bootstrap.AppShutdown: close failed", zap.Error(err))
			return err
		}
	}
	return nil
}
