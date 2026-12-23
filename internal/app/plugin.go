package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
)

// PluginErrorPrefix 是插件领域错误跨 Wails 桥时的稳定原因码前缀，
// 确保前端始终能解析出稳定 reasonCode（而不仅靠裸英文错误串）。
const PluginErrorPrefix = "agentre-plugin:"

func pluginError(err error) error {
	if err == nil {
		return nil
	}
	var confirmErr *plugin_svc.UpdateConfirmRequiredError
	if errors.As(err, &confirmErr) {
		raw, merr := json.Marshal(confirmErr)
		if merr == nil {
			return fmt.Errorf("%s%s %s", PluginErrorPrefix, plugin_svc.ReasonUpdateConfirmRequired, string(raw))
		}
	}
	var conflictErr *plugin_svc.ClaimConflictError
	if errors.As(err, &conflictErr) {
		raw, merr := json.Marshal(conflictErr)
		if merr == nil {
			return fmt.Errorf("%s%s %s", PluginErrorPrefix, plugin_svc.ReasonClaimConflict, string(raw))
		}
	}
	if coded := codedError(err); coded != err {
		return coded
	}
	if reason := plugin_svc.ReasonCodeOf(err); reason != "" {
		return fmt.Errorf("%s%s %s", PluginErrorPrefix, reason, err.Error())
	}
	return err
}

func (a *App) pluginContext() context.Context {
	if a != nil && a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func requirePluginSvc() (plugin_svc.PluginSvc, error) {
	svc := plugin_svc.Plugin()
	if svc == nil {
		return nil, fmt.Errorf("%s%s plugin service not initialized", PluginErrorPrefix, plugin_svc.ReasonPluginFailed)
	}
	return svc, nil
}

// ListPlugins 列出全部已安装插件及各设备状态。
func (a *App) ListPlugins() ([]plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListPlugins(a.pluginContext())
	return out, pluginError(err)
}

// GetPlugin 按 syncID 查询单个插件详情；不存在返回 nil。
func (a *App) GetPlugin(syncID string) (*plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.GetPlugin(a.pluginContext(), syncID)
	return out, pluginError(err)
}

// ListPluginDevices 列出可用于插件固定放置与密钥分发的全部设备。
func (a *App) ListPluginDevices() ([]plugin_svc.PluginDeviceOption, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListDevices(a.pluginContext())
	return out, pluginError(err)
}

// ListPluginAgents 列出可授权插件的全部 agent 及其后端支持状态。
func (a *App) ListPluginAgents() ([]plugin_svc.PluginAgentOption, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListAgents(a.pluginContext())
	return out, pluginError(err)
}

// InspectPluginSource 预检 git 或本地目录插件来源，不落库。
func (a *App) InspectPluginSource(req plugin_svc.InspectPluginSourceInput) (*plugin_svc.PluginInspectPreview, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.InspectPluginSource(a.pluginContext(), req)
	return out, pluginError(err)
}

// AddPlugin 安装插件（remote / command / git / directory）。
func (a *App) AddPlugin(req plugin_svc.AddPluginInput) (*plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.AddPlugin(a.pluginContext(), req)
	return out, pluginError(err)
}

// InstallFromMarket 从市场目录安装插件或应用。
func (a *App) InstallFromMarket(req plugin_svc.InstallMarketInput) (*plugin_svc.InstallMarketResult, error) {
	if req.Item.Kind == pluginstore.KindApp {
		appSvc, err := requireAppSvc()
		if err != nil {
			return nil, err
		}
		installed, err := appSvc.InstallFromMarket(a.appContext(), app_svc.InstallMarketAppInput{
			AppID:             req.Item.Key,
			Kind:              req.Item.AppKind,
			Source:            marketItemToAppSource(req.Item),
			DeviceFingerprint: req.DeviceFingerprint,
		})
		if err != nil {
			return nil, appError(err)
		}
		return &plugin_svc.InstallMarketResult{AppID: installed.ID}, nil
	}
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.InstallFromMarket(a.pluginContext(), req)
	return out, pluginError(err)
}

// PreviewPluginUpdate 预览插件新版本的能力差异并签发确认令牌。
func (a *App) PreviewPluginUpdate(syncID string) (*plugin_svc.PluginUpdatePreview, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.PreviewUpdate(a.pluginContext(), syncID)
	return out, pluginError(err)
}

// UpdatePlugin 更新插件到最新版本（有权限/能力差异时需传入 confirmToken；撞上接管内容时传入 replaceSyncIDs）。
func (a *App) UpdatePlugin(syncID, confirmToken string, replaceSyncIDs []string) (*plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.UpdatePlugin(a.pluginContext(), syncID, confirmToken, replaceSyncIDs...)
	return out, pluginError(err)
}

// RetryPluginAccountInstall 再请账号的 server 安装一次只在这台设备上的插件；仍然装不了时原因在返回的视图里。
func (a *App) RetryPluginAccountInstall(syncID string) (*plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.RetryAccountInstall(a.pluginContext(), syncID)
	return out, pluginError(err)
}

// ListPluginSurfaces 返回当前生效的界面插件接管登记表（仅已启用且接口版本受支持的插件）。
func (a *App) ListPluginSurfaces() ([]plugin_svc.PluginSurfaceView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListEffectiveSurfaces(a.pluginContext())
	return out, pluginError(err)
}

// ReadPluginUIFile 按插件与内容哈希读取单个界面文件字节（经 ReadUIFile 核对哈希，不接受前端路径）。
func (a *App) ReadPluginUIFile(pluginKey, sha256Hex string) ([]byte, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ReadPluginUIFile(a.pluginContext(), pluginKey, sha256Hex)
	return out, pluginError(err)
}

// UninstallPlugin 卸载插件并清除定义、本机文件、数据目录与密钥。
func (a *App) UninstallPlugin(syncID string) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.UninstallPlugin(a.pluginContext(), syncID))
}

// PatchPlugin 更新插件的启停、配置、放置、工具档位、agent 授权或通知与回复设置。
func (a *App) PatchPlugin(syncID string, patch plugin_svc.PluginPatchInput) (*plugin_svc.PluginView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.PatchPlugin(a.pluginContext(), syncID, patch)
	return out, pluginError(err)
}

// SetPluginSecrets 把密钥直接发往勾选的一台或多台设备。
func (a *App) SetPluginSecrets(syncID string, req plugin_svc.SetPluginSecretsInput) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.SetSecrets(a.pluginContext(), syncID, req))
}

// StartPluginOAuth 在桌面端开回环回调监听并在目标设备上启动 OAuth 授权，
// 返回授权地址交由前端统一经外部浏览器打开，避免前后端重复弹出两个标签页。
func (a *App) StartPluginOAuth(syncID, deviceFingerprint string) (*plugin_svc.PluginOAuthStartResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	res, err := svc.StartOAuth(a.pluginContext(), syncID, deviceFingerprint)
	if err != nil {
		return nil, pluginError(err)
	}
	return res, nil
}

// LogoutPluginOAuth 清除目标设备上该插件的 OAuth 令牌。
func (a *App) LogoutPluginOAuth(syncID, deviceFingerprint string) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.LogoutOAuth(a.pluginContext(), syncID, deviceFingerprint))
}

// RetryPluginDevice 强制重连指定设备上的插件。
func (a *App) RetryPluginDevice(syncID, deviceFingerprint string) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.RetryDevice(a.pluginContext(), syncID, deviceFingerprint))
}

// GetPluginDeviceLog 读取指定设备上该插件的最近诊断日志（已遮盖密钥）。
func (a *App) GetPluginDeviceLog(syncID, deviceFingerprint string) (string, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return "", err
	}
	out, err := svc.GetDeviceLog(a.pluginContext(), syncID, deviceFingerprint)
	return out, pluginError(err)
}

// StartPluginBind 为消息/回调插件签发 6 位一次性绑定码。
func (a *App) StartPluginBind(syncID string) (*plugin_svc.PluginBindStartResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.StartBind(a.pluginContext(), syncID)
	return out, pluginError(err)
}

// PollPluginBindStatus 轮询、确认或取消插件绑定码。
func (a *App) PollPluginBindStatus(syncID, code string, confirm, cancel bool) (*plugin_svc.PluginBindStatusResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.PollBindStatus(a.pluginContext(), syncID, code, confirm, cancel)
	return out, pluginError(err)
}

// UnbindPluginPerson 解除单个已绑定的外部账号。
func (a *App) UnbindPluginPerson(syncID, externalID string) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.UnbindPerson(a.pluginContext(), syncID, externalID))
}

// ListPluginSources 列出内置官方来源及全部自定义市场来源。
func (a *App) ListPluginSources() ([]plugin_svc.MarketSourceView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListSources(a.pluginContext())
	return out, pluginError(err)
}

// AddPluginSource 添加一条自定义市场来源。
func (a *App) AddPluginSource(req plugin_svc.AddSourceInput) (*plugin_svc.MarketSourceView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.AddSource(a.pluginContext(), req)
	return out, pluginError(err)
}

// RemovePluginSource 删除一条自定义市场来源（官方来源不可删除）。
func (a *App) RemovePluginSource(syncID string) error {
	svc, err := requirePluginSvc()
	if err != nil {
		return err
	}
	return pluginError(svc.RemoveSource(a.pluginContext(), syncID))
}

// GetPluginCatalog 读取所有来源合并后的市场目录。
func (a *App) GetPluginCatalog(refresh bool) (*plugin_svc.MarketCatalogResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.GetCatalog(a.pluginContext(), refresh)
	return out, pluginError(err)
}

// GetPluginCatalogItem 从市场目录查找单条插件或应用详情。
func (a *App) GetPluginCatalogItem(id string) (*plugin_svc.MarketCatalogItemView, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.GetCatalogItem(a.pluginContext(), id)
	return out, pluginError(err)
}

// CallPluginPage 受理会话内插件隔离框页面发起的同插件工具调用。
func (a *App) CallPluginPage(req plugin_svc.CallPluginPageInput) (*plugin_svc.CallPluginPageResult, error) {
	svc, err := requirePluginSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.CallPluginPage(a.pluginContext(), req)
	return out, pluginError(err)
}
