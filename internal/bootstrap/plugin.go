package bootstrap

import (
	"context"
	"errors"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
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

// initPlugins 装配桌面端插件应用服务、挂载 /mcp/plugin/ 网关处理、注册 TurnMCPProvider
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
		Plugins:        plugin_repo.Plugin(),
		Sources:        plugin_repo.PluginSource(),
		Agents:         agent_repo.Agent(),
		Sessions:       chat_repo.Session(),
		Messages:       transcript_repo.Message(),
		Keychain:       keychain.Default(),
		Identity:       newPluginIdentityAdapter(issuer, endpointFn),
		Bindings:       bindings,
		DeviceFacts:    pluginDeviceFactsAdapter{},
		RemoteDevices:  pluginRemoteDevicesAdapter{},
		OnFactsChanged: notifyDeviceFactsFastChange,
		AccountDevices: pluginAccountDevicesAdapter{},
		DataDir:        dataDir,
		OnNotified:     persistPluginNotified,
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
	chat_svc.RegisterTurnMCPProvider(svc.BuildTurnMCP)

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
