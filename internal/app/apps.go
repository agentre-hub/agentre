package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// AppErrorPrefix 是应用领域错误跨 Wails 桥时的稳定原因码前缀，
// 确保前端始终能解析出稳定 reasonCode（而不仅靠裸英文错误串）。
const AppErrorPrefix = "agentre-app:"

func appError(err error) error {
	if err == nil {
		return nil
	}
	if coded := codedError(err); coded != err {
		return coded
	}
	if reason := app_svc.ReasonCodeOf(err); reason != "" {
		return fmt.Errorf("%s%s %s", AppErrorPrefix, reason, err.Error())
	}
	return err
}

func (a *App) appContext() context.Context {
	if a != nil && a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func requireAppSvc() (app_svc.AppSvc, error) {
	svc := app_svc.App()
	if svc == nil {
		return nil, fmt.Errorf("%s%s app service not initialized", AppErrorPrefix, app_svc.ReasonAppFailed)
	}
	return svc, nil
}

// ListApps 列出全部网页应用、本机程序应用及来自设备情况的其他设备程序应用（含离线设备）。
func (a *App) ListApps() ([]app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListApps(a.appContext())
	return out, appError(err)
}

// GetApp 按 ID（及可选设备指纹）查询单个应用视图；不存在返回 nil。
func (a *App) GetApp(id, deviceFingerprint string) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.GetApp(a.appContext(), id, deviceFingerprint)
	return out, appError(err)
}

// ListAppDevices 列出可用于安装程序应用的全部设备（本机 + 配对/账号设备）。
func (a *App) ListAppDevices() ([]plugin_svc.PluginDeviceOption, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListDevices(a.appContext())
	return out, appError(err)
}

// ListAppAgents 列出可授权给应用使用的全部 agent。
func (a *App) ListAppAgents() ([]app_svc.AppAgentOption, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListAgents(a.appContext())
	return out, appError(err)
}

// CreateWebApp 创建一条单文件网页应用（≤ 1 MiB，未登录也可用）。
func (a *App) CreateWebApp(input app_svc.CreateWebAppInput) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.CreateWebApp(a.appContext(), input)
	return out, appError(err)
}

// UpdateWebApp 更新一条单文件网页应用。
func (a *App) UpdateWebApp(syncID string, input app_svc.UpdateWebAppInput) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.UpdateWebApp(a.appContext(), syncID, input)
	return out, appError(err)
}

// DeleteWebApp 软删一条单文件网页应用。
func (a *App) DeleteWebApp(syncID string) error {
	svc, err := requireAppSvc()
	if err != nil {
		return err
	}
	return appError(svc.DeleteWebApp(a.appContext(), syncID))
}

// RegisterDirectoryApp 登记一个本地（或远端）目录为应用（kind=web 自动创建/更新网页应用）。
func (a *App) RegisterDirectoryApp(input app_svc.AppRegisterDirectoryInput) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.RegisterDirectoryApp(a.appContext(), input)
	return out, appError(err)
}

// InstallAppFromMarket 从市场目录安装网页应用或程序应用到选定设备。
func (a *App) InstallAppFromMarket(input app_svc.InstallMarketAppInput) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.InstallFromMarket(a.appContext(), input)
	return out, appError(err)
}

// ControlApp 对程序应用执行启动、停止、重启或重试。
func (a *App) ControlApp(id, deviceFingerprint, action string) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ControlApp(a.appContext(), id, deviceFingerprint, action)
	return out, appError(err)
}

// DeleteApp 删除网页应用或程序应用。
func (a *App) DeleteApp(id, deviceFingerprint string) error {
	svc, err := requireAppSvc()
	if err != nil {
		return err
	}
	return appError(svc.DeleteApp(a.appContext(), id, deviceFingerprint))
}

// UpdateApp 更新程序应用的自启、非密钥配置或 agent 授权设置。
func (a *App) UpdateApp(id, deviceFingerprint string, input app_svc.AppUpdateInput) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.UpdateApp(a.appContext(), id, deviceFingerprint, input)
	return out, appError(err)
}

// SetAppSecrets 向指定设备的程序应用写入或清除密钥（返回值永不含密钥值）。
func (a *App) SetAppSecrets(id, deviceFingerprint string, secrets map[string]string, remove []string) error {
	svc, err := requireAppSvc()
	if err != nil {
		return err
	}
	return appError(svc.SetAppSecrets(a.appContext(), id, deviceFingerprint, secrets, remove))
}

// GetAppLog 读取程序应用的最近 1 MiB 诊断输出。
func (a *App) GetAppLog(id, deviceFingerprint string) (string, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return "", err
	}
	out, err := svc.GetAppLog(a.appContext(), id, deviceFingerprint)
	return out, appError(err)
}

// AnswerAppAgentAccess 回答应用首次请求使用 agent 的授权弹窗。
func (a *App) AnswerAppAgentAccess(id, deviceFingerprint string, allow bool, agentSyncIDs []string) (*app_svc.AppView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.AnswerAgentAccess(a.appContext(), id, deviceFingerprint, allow, agentSyncIDs)
	return out, appError(err)
}

// PendingAppAgentAccessRequests 返回当前等待用户回答的应用使用 agent 授权请求（供弹窗挂载补拉）。
func (a *App) PendingAppAgentAccessRequests() ([]app_svc.AppAgentAccessPrompt, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	return svc.PendingAgentAccessRequests(a.appContext()), nil
}

// ListAppSessions 列出指定应用发起过的会话列表。
func (a *App) ListAppSessions(appID, deviceFingerprint string) ([]app_svc.AppStartedSessionView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.ListAppSessions(a.appContext(), appID, deviceFingerprint)
	return out, appError(err)
}

// OpenApp 打开网页应用或程序应用（本机返回 http://127.0.0.1:<port><entry>，远端走端口转发打开路径）。
func (a *App) OpenApp(id, deviceFingerprint string) (*app_svc.OpenAppResult, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.OpenApp(a.appContext(), id, deviceFingerprint)
	return out, appError(err)
}

// GetAppShare 查询应用的当前分享状态。
func (a *App) GetAppShare(id, deviceFingerprint string) (*app_svc.AppShareView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.GetAppShare(a.appContext(), id, deviceFingerprint)
	return out, appError(err)
}

// UpdateAppShare 开启、关闭或修改应用分享设置。
func (a *App) UpdateAppShare(id, deviceFingerprint string, input app_svc.AppShareUpdateInput) (*app_svc.AppShareView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.UpdateAppShare(a.appContext(), id, deviceFingerprint, input)
	return out, appError(err)
}

// RotateAppShare 换一个新的分享地址（旧地址永久失效）。
func (a *App) RotateAppShare(id, deviceFingerprint string) (*app_svc.AppShareView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.RotateAppShare(a.appContext(), id, deviceFingerprint)
	return out, appError(err)
}

// RefreshWebAppShare 把当前最新网页应用内容推送到已分享副本（地址不变）。
func (a *App) RefreshWebAppShare(id string) (*app_svc.AppShareView, error) {
	svc, err := requireAppSvc()
	if err != nil {
		return nil, err
	}
	out, err := svc.RefreshWebAppShare(a.appContext(), id)
	return out, appError(err)
}

// openRemoteAppForward 复用桌面端既有端口转发打开路径（PortForwardOpen）为远端应用映射绑定本机监听；
// 若目标是不在 paired_agentred 表中的另一台账号桌面端，则经账号中继借出长活监听（随 Shutdown 一起关闭）。
func (a *App) openRemoteAppForward(ctx context.Context, deviceFingerprint string, remoteDeviceID int64, mappingID int64) (string, error) {
	if remoteDeviceID > 0 {
		return a.PortForwardOpen(strconv.FormatInt(remoteDeviceID, 10), strconv.FormatInt(mappingID, 10))
	}
	key := strings.TrimSpace(deviceFingerprint)
	if key == "" {
		return "", app_svc.ErrDeviceOffline
	}
	a.relayForwardsMu.Lock()
	if a.relayForwards == nil {
		a.relayForwards = make(map[string]*portforward.Listeners)
	}
	listeners, ok := a.relayForwards[key]
	if !ok {
		listeners = portforward.NewListeners(relayDesktopForwardDevices{fingerprint: devicefp.Carrier(key)})
		a.relayForwards[key] = listeners
	}
	a.relayForwardsMu.Unlock()

	addr, err := listeners.Open(ctx, portforward.Target{
		DeviceID:  1,
		MappingID: strconv.FormatInt(mappingID, 10),
	})
	if err != nil {
		return "", app_svc.ErrDeviceOffline
	}
	return addr, nil
}

func (a *App) closeAllRelayAppForwards() {
	a.relayForwardsMu.Lock()
	all := a.relayForwards
	a.relayForwards = nil
	a.relayForwardsMu.Unlock()
	for _, l := range all {
		l.CloseAll()
	}
}

type relayDesktopForwardDevices struct {
	fingerprint devicefp.Carrier
}

func (d relayDesktopForwardDevices) Borrow(ctx context.Context, _ int64) (portforward.DeviceConn, error) {
	srv := server_svc.Server()
	rd := remote_device_svc.Default()
	if srv == nil || rd == nil {
		return nil, app_svc.ErrDeviceOffline
	}
	selfFP, err := rd.DeviceFingerprint()
	if err != nil || selfFP == "" {
		return nil, app_svc.ErrDeviceOffline
	}
	kind := string(dispatch.KindDesktop)
	if svc := app_svc.App(); svc != nil {
		kind = svc.DeviceKind(ctx, string(d.fingerprint))
	}
	dial := srv.DialDaemonRelay
	if kind == string(dispatch.KindDesktop) {
		dial = srv.DialDesktopRelay
	}
	conn, err := dial(ctx, d.fingerprint, devicefp.Initiator(selfFP))
	if err != nil {
		return nil, err
	}
	return &relayForwardConn{conn: conn}, nil
}

type relayForwardConn struct {
	conn interface {
		Conn() *protorpc.Conn
		Closed() <-chan struct{}
		Close() error
	}
}

func (c *relayForwardConn) Conn() *protorpc.Conn    { return c.conn.Conn() }
func (c *relayForwardConn) Closed() <-chan struct{} { return c.conn.Closed() }
func (c *relayForwardConn) Release()                { _ = c.conn.Close() }

func marketItemToAppSource(item plugin_svc.MarketCatalogItemView) pluginstore.Source {
	srcType := item.SourceSpec.Type
	if srcType == "" {
		if item.SourceSpec.Archive != "" {
			srcType = pluginstore.SourceTypeIndex
		} else {
			srcType = pluginstore.SourceTypeGit
		}
	}
	return pluginstore.Source{
		ID:      item.Key,
		Kind:    pluginstore.KindApp,
		Type:    srcType,
		URL:     item.SourceSpec.URL,
		Ref:     item.SourceSpec.Ref,
		Commit:  item.SourceSpec.Commit,
		Path:    item.SourceSpec.Path,
		Archive: item.SourceSpec.Archive,
		SHA256:  item.SourceSpec.SHA256,
	}
}
