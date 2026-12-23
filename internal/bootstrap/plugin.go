package bootstrap

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

var (
	pluginLogoutHookMu sync.Mutex
	pluginLogoutUnreg  func()
	pluginLoginUnreg   func()
)

type pluginRemoteDevicesAdapter struct{}

func (pluginRemoteDevicesAdapter) DeviceFingerprint() (devicefp.Carrier, error) {
	rd := remote_device_svc.Default()
	if rd == nil {
		return "", nil
	}
	return rd.DeviceFingerprint()
}

func (pluginRemoteDevicesAdapter) List(ctx context.Context) ([]*plugin_svc.RemoteDeviceSummary, error) {
	rd := remote_device_svc.Default()
	if rd == nil {
		return nil, nil
	}
	views, err := rd.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*plugin_svc.RemoteDeviceSummary, 0, len(views))
	for _, v := range views {
		if v == nil {
			continue
		}
		out = append(out, &plugin_svc.RemoteDeviceSummary{
			ID:                v.ID,
			Name:              v.Name,
			DaemonFingerprint: v.DaemonFingerprint,
			Online:            v.Online,
			RevokesOnRemove:   v.RevokesOnRemove,
			LeftAccount:       v.LeftAccount,
			LastError:         v.LastError,
		})
	}
	return out, nil
}

type pluginDeviceFactsAdapter struct{}

func (pluginDeviceFactsAdapter) List(ctx context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	svc := device_facts_svc.Default()
	if svc == nil {
		return nil, nil
	}
	return svc.List(ctx)
}

type pluginAccountDevicesAdapter struct{}

func (pluginAccountDevicesAdapter) ListDevices(ctx context.Context) ([]plugin_svc.AccountDeviceSummary, error) {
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
	out := make([]plugin_svc.AccountDeviceSummary, 0, len(devs))
	for _, d := range devs {
		out = append(out, plugin_svc.AccountDeviceSummary{
			Fingerprint:  d.Fingerprint,
			Name:         d.Name,
			Kind:         d.Kind,
			Online:       d.Online,
			IsThisDevice: d.IsThisDevice,
		})
	}
	return out, nil
}

// pluginAccountClientAdapter 把界面插件的账号端点委托给当前的 server 服务。
type pluginAccountClientAdapter struct{}

func (pluginAccountClientAdapter) client() (server_svc.PluginUIClient, error) {
	client, ok := server_svc.Server().(server_svc.PluginUIClient)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return client, nil
}

func (a pluginAccountClientAdapter) PreviewPlugin(ctx context.Context, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	return client.PreviewPlugin(ctx, req)
}

func (a pluginAccountClientAdapter) InstallPlugin(ctx context.Context, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	return client.InstallPlugin(ctx, req)
}

func (a pluginAccountClientAdapter) EnablePlugin(ctx context.Context, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	return client.EnablePlugin(ctx, req)
}

func (a pluginAccountClientAdapter) GetPluginFile(ctx context.Context, sha256Hex string, maxBytes int64) ([]byte, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	return client.GetPluginFile(ctx, sha256Hex, maxBytes)
}

// pluginAccountSyncAdapter 把界面插件的账号侧落地委托给当前的同步引擎。引擎不在或不支持时报错：
// 交回「没有登录」会让插件服务悄悄改在本机安装。
type pluginAccountSyncAdapter struct{}

func (pluginAccountSyncAdapter) engine() (plugin_svc.AccountSyncPort, error) {
	engine, ok := sync_svc.Default().(plugin_svc.AccountSyncPort)
	if !ok {
		return nil, errServerCapabilityUnavailable
	}
	return engine, nil
}

func (a pluginAccountSyncAdapter) CurrentAccount(ctx context.Context) (int64, error) {
	engine, err := a.engine()
	if err != nil {
		return 0, err
	}
	return engine.CurrentAccount(ctx)
}

func (a pluginAccountSyncAdapter) SyncOnce(ctx context.Context) error {
	engine, err := a.engine()
	if err != nil {
		return err
	}
	return engine.SyncOnce(ctx)
}

func (a pluginAccountSyncAdapter) LandServerRow(
	ctx context.Context, row sync_svc.ServerRow, lock sync.Locker, also func(ctx context.Context, landed bool) error,
) error {
	engine, err := a.engine()
	if err != nil {
		return err
	}
	return engine.LandServerRow(ctx, row, lock, also)
}

func (a pluginAccountSyncAdapter) SyncAround(ctx context.Context, accountID int64, call func(ctx context.Context) error) error {
	engine, err := a.engine()
	if err != nil {
		return err
	}
	return engine.SyncAround(ctx, accountID, call)
}

// desktopPendingStillOpen 把插件事件发布器的断线补送等待检查委托给 chat_svc 单例；
// chat_svc 在窗口启动阶段懒注册，未就绪时安全返回 false。
func desktopPendingStillOpen(conversationID, requestID string) bool {
	c := chat_svc.Chat()
	if c == nil {
		return false
	}
	return c.PendingStillOpen(conversationID, requestID)
}

// desktopConsoleURL 在已登录账号时返回控制台根地址，供事件拼出 /chat/<conversationId> 链接；
// 未登录时返回空串（桌面端无注册 URL scheme，不造假链接）。
func desktopConsoleURL(ctx context.Context) string {
	repo := server_state_repo.ServerState()
	if repo == nil {
		return ""
	}
	row, err := repo.Get(ctx)
	if err != nil || row == nil || !row.IsLoggedIn() {
		return ""
	}
	return strings.TrimSpace(row.ServerURL)
}

// desktopSessionOrigin 从 app_sessions 查询发起该会话的插件与外部用户，
// 让聊天插件发起的会话在后续轮次与重启后仍保持 owned / startedBy 归属。
func desktopSessionOrigin(ctx context.Context, conversationID string) *pluginevents.Origin {
	repo := app_repo.AppSession()
	if repo == nil || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	rows, err := repo.ListByConversation(ctx, conversationID)
	if err != nil {
		return nil
	}
	for _, r := range rows {
		if r == nil || r.Kind != app_entity.SessionKindStarted || r.SubjectKind != app_entity.SubjectKindPlugin {
			continue
		}
		if strings.TrimSpace(r.SubjectID) == "" {
			continue
		}
		return &pluginevents.Origin{
			PluginSyncID: r.SubjectID,
			ExternalID:   r.Person,
		}
	}
	return nil
}

type pluginSessionEventSink struct{}

func (pluginSessionEventSink) ShouldPublishSessionEvents(ctx context.Context, sess *chat_entity.Session) bool {
	svc := plugin_svc.Plugin()
	if svc == nil {
		return false
	}
	return svc.ShouldPublishSessionEvents(ctx, sess)
}

func (pluginSessionEventSink) Publish(ctx context.Context, sess *chat_entity.Session, ev pluginevents.Event) {
	if svc := plugin_svc.Plugin(); svc != nil {
		svc.PublishSessionEvent(ctx, sess, ev)
	}
}

func desktopTurnPluginProvider(svc *plugin_svc.Service) chat_svc.TurnPluginProvider {
	return func(ctx context.Context, in chat_svc.TurnPluginInput) chat_svc.TurnPluginResult {
		specs, skillsPrompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:            in.Agent,
			Session:          in.Session,
			Capabilities:     in.Capabilities,
			SuppressUISkills: in.SuppressUISkills,
		})
		return chat_svc.TurnPluginResult{
			MCPServers:   specs,
			SkillsPrompt: skillsPrompt,
		}
	}
}

// initPlugins 装配桌面端插件应用服务、挂载 /mcp/plugin/ 网关处理、注册 TurnPluginProvider
// 与账号退出密钥清理钩子。启动收敛延迟到 App.Startup 调 PluginBoot，不阻塞窗口启动。
func initPlugins(dataDir string, gw *httpgateway.Gateway, issuer *extidentity.Issuer, bindings *extidentity.Bindings) {
	// 重复 Init（例如单测）时先关闭旧实例并撤销旧登出钩子，避免泄露 goroutine。
	if prev := plugin_svc.Plugin(); prev != nil {
		_ = prev.Close(context.Background())
	}

	endpointFn := func() string {
		if gw != nil {
			return gw.URL()
		}
		return ""
	}

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:          plugin_repo.Plugin(),
		Sources:          plugin_repo.PluginSource(),
		Bundled:          bundled.Plugins(),
		Preinstalls:      plugin_repo.Preinstall(),
		Agents:           agent_repo.Agent(),
		Sessions:         chat_repo.Session(),
		Messages:         transcript_repo.Message(),
		Keychain:         keychain.Default(),
		Identity:         newPluginIdentityAdapter(issuer, endpointFn),
		Bindings:         bindings,
		DeviceFacts:      pluginDeviceFactsAdapter{},
		RemoteDevices:    pluginRemoteDevicesAdapter{},
		OnFactsChanged:   notifyDeviceFactsFastChange,
		AccountDevices:   pluginAccountDevicesAdapter{},
		AccountPlugins:   pluginAccountClientAdapter{},
		AccountSync:      pluginAccountSyncAdapter{},
		PendingStillOpen: desktopPendingStillOpen,
		ConsoleURL:       desktopConsoleURL,
		SessionOrigin:    desktopSessionOrigin,
		DataDir:          dataDir,
		OnNotified:       persistPluginNotified,
		ExtraStoreKeysInUse: func(ctx context.Context) (map[string]struct{}, error) {
			if a := app_svc.App(); a != nil {
				return a.StoreKeysInUse(ctx)
			}
			return nil, nil
		},
		AgentBackendType: func(ctx context.Context, a *agent_entity.Agent) string {
			if a == nil {
				return ""
			}
			if ep, err := sessionengine.Effective(ctx, a); err == nil && ep != nil {
				return ep.Type
			}
			return ""
		},
	})
	plugin_svc.RegisterPlugin(svc)

	if gw != nil {
		gw.RegisterMCP(plugingate.MCPPathPrefix, svc.MCPHandler())
		svc.SetGatewayBaseURL(gw.URL())
	}
	chat_svc.RegisterTurnPluginProvider(desktopTurnPluginProvider(svc))
	chat_svc.RegisterPluginEventSink(pluginSessionEventSink{})

	pluginLogoutHookMu.Lock()
	if pluginLogoutUnreg != nil {
		pluginLogoutUnreg()
	}
	if pluginLoginUnreg != nil {
		pluginLoginUnreg()
	}
	pluginLogoutUnreg = server_svc.RegisterLogoutHook(svc.OnAccountLogout)
	pluginLoginUnreg = server_svc.RegisterLoginHook(svc.OnAccountLogin)
	pluginLogoutHookMu.Unlock()
}

// initPluginAccount 让插件服务在账号的数据全部取回之后，把这台设备上的界面插件并进账号。同步引擎
// 先于插件服务装配，所以每次都取当时在场的那个。
func initPluginAccount(syncSvc sync_svc.SyncSvc) {
	observer, ok := syncSvc.(sync_svc.AccountCaughtUpObserver)
	if !ok {
		return
	}
	observer.OnAccountCaughtUp(func(ctx context.Context, accountID int64) {
		if svc := plugin_svc.Plugin(); svc != nil {
			svc.OnAccountCaughtUp(ctx, accountID)
		}
	})
}

// PluginBoot 在 App.Startup 阶段后台启动插件收敛与每日更新检查（不阻塞启动）。
func PluginBoot(ctx context.Context) {
	if svc := plugin_svc.Plugin(); svc != nil {
		logger.Ctx(ctx).Debug("bootstrap.PluginBoot: starting plugin service")
		if repo := server_state_repo.ServerState(); repo != nil {
			if row, err := repo.Get(ctx); err == nil && row != nil && row.IsLoggedIn() {
				if acctID := server_svc.AccountKey(row.ServerURL, row.ServerUserID); acctID != "" {
					svc.OnAccountLogin(ctx, acctID)
				}
			}
		}
		svc.Start(ctx)
	}
}

// PluginShutdown 在桌面端退出时优雅停止所有插件进程、事件发布器与回环监听。
func PluginShutdown(ctx context.Context) error {
	if svc := plugin_svc.Plugin(); svc != nil {
		logger.Ctx(ctx).Debug("bootstrap.PluginShutdown: closing plugin service")
		if err := svc.Close(ctx); err != nil {
			logger.Ctx(ctx).Warn("bootstrap.PluginShutdown: close failed", zap.Error(err))
			return err
		}
	}
	return nil
}
