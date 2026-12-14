package pluginrpc

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// appInstallTimeout 是远端安装一个应用的上限：取文件、解包、启动并等到有响应。
const appInstallTimeout = 10 * time.Minute

// ConnLease 是按设备指纹拨号后得到的连接租约；调用方使用完必须调用 Close 归还。
type ConnLease struct {
	Caller  wirecall.Caller
	Release func()
}

// Close 归还租约（Release 为 nil 时安全空操作）。
func (l ConnLease) Close() {
	if l.Release != nil {
		l.Release()
	}
}

// Dialer 按目标设备指纹借出一条已鉴权的 wire 连接，供 plugingate.Router、
// pluginevents.RemoteDeliver 与桌面/daemon 服务按设备发起调用。
type Dialer interface {
	DialDevice(ctx context.Context, deviceFingerprint string) (ConnLease, error)
}

// DialerFunc 允许直接用函数实现 Dialer。
type DialerFunc func(ctx context.Context, deviceFingerprint string) (ConnLease, error)

func (f DialerFunc) DialDevice(ctx context.Context, deviceFingerprint string) (ConnLease, error) {
	return f(ctx, deviceFingerprint)
}

// Client 封装单条远端连接上的全部 18 个插件/应用类型化 RPC 调用，
// 负责发包前尺寸保护、错误反序列化为哨兵错误以及响应映射。
type Client struct {
	conn wirecall.Caller
}

// NewClient 在一条已建立的 wire 连接上构造类型化客户端。
func NewClient(conn wirecall.Caller) *Client {
	return &Client{conn: conn}
}

func (c *Client) requireConn() error {
	if c == nil || c.conn == nil {
		return ErrInvalidParams.WithMessage("nil wire caller")
	}
	return nil
}

// ── Plugin Client Methods (11) ───────────────────────────────────────────────

func (c *Client) SetSecrets(ctx context.Context, subjectKind, subjectID string, values map[string]string, remove []string) ([]string, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	if err := validateSetSecretsClientInput(subjectKind, subjectID, values, remove); err != nil {
		return nil, err
	}
	resp, err := wirecall.PluginSetSecrets(ctx, c.conn, &agentrewire.PluginSetSecretsRequest{
		Subject: &agentrewire.SecretSubject{Kind: subjectKind, Id: subjectID},
		Values:  maps.Clone(values),
		Remove:  slices.Clone(remove),
	})
	if err != nil {
		return nil, scrubClientError(FromRPCError(err), mapValues(values)...)
	}
	return slices.Clone(resp.SecretsSet), nil
}

func (c *Client) Retry(ctx context.Context, pluginSyncID string) (syncwire.DevicePlugin, error) {
	if err := c.requireConn(); err != nil {
		return syncwire.DevicePlugin{}, err
	}
	resp, err := wirecall.PluginRetry(ctx, c.conn, &agentrewire.PluginRetryRequest{PluginSyncId: pluginSyncID})
	if err != nil {
		return syncwire.DevicePlugin{}, FromRPCError(err)
	}
	return DevicePluginFromProto(resp.Plugin), nil
}

func (c *Client) PluginLog(ctx context.Context, pluginSyncID string) (string, error) {
	if err := c.requireConn(); err != nil {
		return "", err
	}
	resp, err := wirecall.PluginLog(ctx, c.conn, &agentrewire.PluginLogRequest{PluginSyncId: pluginSyncID})
	if err != nil {
		return "", FromRPCError(err)
	}
	return resp.Text, nil
}

func (c *Client) OAuthStart(ctx context.Context, pluginSyncID, redirectURI string) (OAuthStartResult, error) {
	if err := c.requireConn(); err != nil {
		return OAuthStartResult{}, err
	}
	resp, err := wirecall.PluginOAuthStart(ctx, c.conn, &agentrewire.PluginOAuthStartRequest{
		PluginSyncId: pluginSyncID,
		RedirectUri:  redirectURI,
	})
	if err != nil {
		return OAuthStartResult{}, FromRPCError(err)
	}
	return OAuthStartResult{
		AuthorizeURL: resp.AuthorizeUrl,
		State:        resp.State,
		ExpiresAt:    resp.ExpiresAt,
	}, nil
}

func (c *Client) OAuthFinish(ctx context.Context, pluginSyncID, state, code, errText string) (syncwire.DevicePlugin, error) {
	if err := c.requireConn(); err != nil {
		return syncwire.DevicePlugin{}, err
	}
	resp, err := wirecall.PluginOAuthFinish(ctx, c.conn, &agentrewire.PluginOAuthFinishRequest{
		PluginSyncId: pluginSyncID,
		State:        state,
		Code:         code,
		Error:        errText,
	})
	if err != nil {
		return syncwire.DevicePlugin{}, scrubClientError(FromRPCError(err), code)
	}
	return DevicePluginFromProto(resp.Plugin), nil
}

func (c *Client) BindStart(ctx context.Context, pluginSyncID string) (extidentity.BindChallenge, error) {
	if err := c.requireConn(); err != nil {
		return extidentity.BindChallenge{}, err
	}
	resp, err := wirecall.PluginBindStart(ctx, c.conn, &agentrewire.PluginBindStartRequest{PluginSyncId: pluginSyncID})
	if err != nil {
		return extidentity.BindChallenge{}, FromRPCError(err)
	}
	return extidentity.BindChallenge{Code: resp.Code, ExpiresAt: resp.ExpiresAt}, nil
}

func (c *Client) BindStatus(ctx context.Context, pluginSyncID, code string, confirm, cancel bool) (extidentity.BindStatus, error) {
	if err := c.requireConn(); err != nil {
		return extidentity.BindStatus{}, err
	}
	resp, err := wirecall.PluginBindStatus(ctx, c.conn, &agentrewire.PluginBindStatusRequest{
		PluginSyncId: pluginSyncID,
		Code:         code,
		Confirm:      confirm,
		Cancel:       cancel,
	})
	if err != nil {
		return extidentity.BindStatus{}, FromRPCError(err)
	}
	return BindStatusFromProto(resp), nil
}

func (c *Client) Events(ctx context.Context, pluginSyncID string, events []pluginhost.Event) ([]string, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	if err := validateEventsClientSize(events); err != nil {
		return nil, err
	}
	resp, err := wirecall.PluginEvents(ctx, c.conn, &agentrewire.PluginEventsRequest{
		PluginSyncId: pluginSyncID,
		Events:       PluginEventsToProto(events),
	})
	if err != nil {
		return nil, FromRPCError(err)
	}
	return slices.Clone(resp.AcceptedIds), nil
}

func (c *Client) CallTool(ctx context.Context, req ToolCallRequest) (*ToolCallResult, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	if len(req.Arguments) > MaxWireJSONBytes {
		return nil, ErrPayloadTooLarge
	}
	// 工具可能跑得比默认请求预算久；断连仍由传输层收口。
	ctx = protorpc.WithoutCallTimeout(ctx)
	resp, err := wirecall.PluginCallTool(ctx, c.conn, &agentrewire.PluginCallToolRequest{
		PluginSyncId:   req.PluginSyncID,
		Tool:           req.Tool,
		ArgumentsJson:  slices.Clone(req.Arguments),
		ConversationId: req.ConversationID,
		AgentSyncId:    req.AgentSyncID,
	})
	if err != nil {
		return nil, FromRPCError(err)
	}
	var page *pluginhost.PageResource
	if resp.PageHtml != "" && len(resp.PageHtml) <= MaxHTMLBytes {
		page = &pluginhost.PageResource{
			HTML:       resp.PageHtml,
			CSPDomains: slices.Clone(resp.PageDomains),
		}
	}
	return &ToolCallResult{
		ResultJSON: slices.Clone(resp.ResultJson),
		IsError:    resp.IsError,
		Page:       page,
	}, nil
}

func (c *Client) PageCall(ctx context.Context, req PageCallRequest) (*ToolCallResult, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	if len(req.Arguments) > MaxWireJSONBytes {
		return nil, ErrPayloadTooLarge
	}
	// 页面调用还要等人审批，审批没有时限；断连仍由传输层收口。
	ctx = protorpc.WithoutCallTimeout(ctx)
	resp, err := wirecall.PluginPageCall(ctx, c.conn, &agentrewire.PluginPageCallRequest{
		ConversationId: req.ConversationID,
		PluginSyncId:   req.PluginSyncID,
		CallId:         req.CallID,
		Tool:           req.Tool,
		ArgumentsJson:  slices.Clone(req.Arguments),
	})
	if err != nil {
		return nil, FromRPCError(err)
	}
	return &ToolCallResult{
		ResultJSON: slices.Clone(resp.ResultJson),
		IsError:    resp.IsError,
	}, nil
}

func (c *Client) Catalog(ctx context.Context, ref pluginstore.SourceRef, refresh bool) (CatalogResult, error) {
	if err := c.requireConn(); err != nil {
		return CatalogResult{}, err
	}
	resp, err := wirecall.PluginCatalog(ctx, c.conn, &agentrewire.PluginCatalogRequest{
		Url:     ref.URL,
		Ref:     ref.Ref,
		Refresh: refresh,
	})
	if err != nil {
		return CatalogResult{}, FromRPCError(err)
	}
	return CatalogResult{
		CatalogJSON: slices.Clone(resp.CatalogJson),
		FetchedAt:   resp.FetchedAt,
		Error:       resp.Error,
	}, nil
}

// ── App Client Methods (7) ───────────────────────────────────────────────────

func (c *Client) AppList(ctx context.Context) ([]LiveApp, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	resp, err := wirecall.AppList(ctx, c.conn, &agentrewire.AppListRequest{})
	if err != nil {
		return nil, FromRPCError(err)
	}
	out := make([]LiveApp, 0, len(resp.Apps))
	for _, a := range resp.Apps {
		out = append(out, AppFromProto(a))
	}
	return out, nil
}

func (c *Client) AppInstall(ctx context.Context, src pluginstore.Source, config, secrets map[string]string) (LiveApp, error) {
	if err := c.requireConn(); err != nil {
		return LiveApp{}, err
	}
	if err := validateSecretMapAndRemove(secrets, nil); err != nil {
		return LiveApp{}, err
	}
	// 安装要在对端取文件再等程序启动，默认请求预算不够。
	ctx, cancel := context.WithTimeout(ctx, appInstallTimeout)
	defer cancel()
	resp, err := wirecall.AppInstall(ctx, c.conn, &agentrewire.AppInstallRequest{
		Source:  AppInstallSourceFromStore(src),
		Config:  maps.Clone(config),
		Secrets: maps.Clone(secrets),
	})
	if err != nil {
		return LiveApp{}, scrubClientError(FromRPCError(err), mapValues(secrets)...)
	}
	return AppFromProto(resp.App), nil
}

func (c *Client) AppControl(ctx context.Context, appID string, action apphost.Action) (LiveApp, error) {
	if err := c.requireConn(); err != nil {
		return LiveApp{}, err
	}
	resp, err := wirecall.AppControl(ctx, c.conn, &agentrewire.AppControlRequest{
		AppId:  appID,
		Action: string(action),
	})
	if err != nil {
		return LiveApp{}, FromRPCError(err)
	}
	return AppFromProto(resp.App), nil
}

func (c *Client) AppUpdate(ctx context.Context, appID string, req apphost.UpdateRequest) (LiveApp, error) {
	if err := c.requireConn(); err != nil {
		return LiveApp{}, err
	}
	pbReq := &agentrewire.AppUpdateRequest{
		AppId: appID,
	}
	if req.Autostart != nil {
		v := *req.Autostart
		pbReq.Autostart = &v
	}
	if req.Config != nil {
		pbReq.ConfigSet = true
		pbReq.Config = maps.Clone(req.Config)
	}
	if req.AgentAccess != nil {
		pbReq.Access = &agentrewire.AppAgentAccess{
			Enabled:      req.AgentAccess.Enabled,
			AgentSyncIds: slices.Clone(req.AgentAccess.AgentSyncIDs),
		}
	}
	resp, err := wirecall.AppUpdate(ctx, c.conn, pbReq)
	if err != nil {
		return LiveApp{}, FromRPCError(err)
	}
	return AppFromProto(resp.App), nil
}

func (c *Client) AppLog(ctx context.Context, appID string) (string, error) {
	if err := c.requireConn(); err != nil {
		return "", err
	}
	resp, err := wirecall.AppLog(ctx, c.conn, &agentrewire.AppLogRequest{AppId: appID})
	if err != nil {
		return "", FromRPCError(err)
	}
	return resp.Text, nil
}

func (c *Client) AppOpen(ctx context.Context, appID string) (apphost.OpenInfo, error) {
	if err := c.requireConn(); err != nil {
		return apphost.OpenInfo{}, err
	}
	resp, err := wirecall.AppOpen(ctx, c.conn, &agentrewire.AppOpenRequest{AppId: appID})
	if err != nil {
		return apphost.OpenInfo{}, FromRPCError(err)
	}
	return AppOpenInfoFromProto(resp), nil
}

func (c *Client) AppAgentAnswer(ctx context.Context, appID string, allow bool, agentSyncIDs []string) (LiveApp, error) {
	if err := c.requireConn(); err != nil {
		return LiveApp{}, err
	}
	resp, err := wirecall.AppAgentAnswer(ctx, c.conn, &agentrewire.AppAgentAnswerRequest{
		AppId:        appID,
		Allow:        allow,
		AgentSyncIds: slices.Clone(agentSyncIDs),
	})
	if err != nil {
		return LiveApp{}, FromRPCError(err)
	}
	return AppFromProto(resp.App), nil
}

func (c *Client) AppSessions(ctx context.Context, appID string) ([]AppStartedSession, error) {
	if err := c.requireConn(); err != nil {
		return nil, err
	}
	resp, err := wirecall.AppSessions(ctx, c.conn, &agentrewire.AppSessionsRequest{AppId: appID})
	if err != nil {
		return nil, FromRPCError(err)
	}
	out := make([]AppStartedSession, 0, len(resp.Sessions))
	for _, s := range resp.Sessions {
		out = append(out, AppStartedSessionFromProto(s))
	}
	return out, nil
}

// ── DeviceClient (by device fingerprint) ────────────────────────────────────

// DeviceClient 基于 Dialer 按设备指纹借用连接、发起调用并在返回时自动归还租约。
type DeviceClient struct {
	dialer Dialer
}

// NewDeviceClient 构造按设备指纹发起调用的客户端。
func NewDeviceClient(dialer Dialer) *DeviceClient {
	return &DeviceClient{dialer: dialer}
}

// WithDevice 按设备指纹借出连接执行 fn，并在退出时始终归还租约。
func (d *DeviceClient) WithDevice(ctx context.Context, deviceFingerprint string, fn func(*Client) error) error {
	if d == nil || d.dialer == nil {
		return ErrInvalidParams.WithMessage("nil dialer")
	}
	if strings.TrimSpace(deviceFingerprint) == "" {
		return ErrInvalidParams.WithMessage("device_fingerprint is required")
	}
	lease, err := d.dialer.DialDevice(ctx, deviceFingerprint)
	if err != nil {
		return err
	}
	defer lease.Close()
	return fn(NewClient(lease.Caller))
}

func (d *DeviceClient) SetSecrets(ctx context.Context, deviceFingerprint, subjectKind, subjectID string, values map[string]string, remove []string) ([]string, error) {
	// 发送前先校验大小与参数，避免无效请求触发拨号或超限打断连接。
	if err := validateSetSecretsClientInput(subjectKind, subjectID, values, remove); err != nil {
		return nil, err
	}
	var out []string
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.SetSecrets(ctx, subjectKind, subjectID, values, remove)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) Retry(ctx context.Context, deviceFingerprint, pluginSyncID string) (syncwire.DevicePlugin, error) {
	var out syncwire.DevicePlugin
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.Retry(ctx, pluginSyncID)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) PluginLog(ctx context.Context, deviceFingerprint, pluginSyncID string) (string, error) {
	var out string
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.PluginLog(ctx, pluginSyncID)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) OAuthStart(ctx context.Context, deviceFingerprint, pluginSyncID, redirectURI string) (OAuthStartResult, error) {
	var out OAuthStartResult
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.OAuthStart(ctx, pluginSyncID, redirectURI)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) OAuthFinish(ctx context.Context, deviceFingerprint, pluginSyncID, state, code, errText string) (syncwire.DevicePlugin, error) {
	var out syncwire.DevicePlugin
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.OAuthFinish(ctx, pluginSyncID, state, code, errText)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) BindStart(ctx context.Context, deviceFingerprint, pluginSyncID string) (extidentity.BindChallenge, error) {
	var out extidentity.BindChallenge
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.BindStart(ctx, pluginSyncID)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) BindStatus(ctx context.Context, deviceFingerprint, pluginSyncID, code string, confirm, cancel bool) (extidentity.BindStatus, error) {
	var out extidentity.BindStatus
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.BindStatus(ctx, pluginSyncID, code, confirm, cancel)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) Events(ctx context.Context, deviceFingerprint, pluginSyncID string, events []pluginhost.Event) ([]string, error) {
	if err := validateEventsClientSize(events); err != nil {
		return nil, err
	}
	var out []string
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.Events(ctx, pluginSyncID, events)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) CallTool(ctx context.Context, deviceFingerprint string, req ToolCallRequest) (*ToolCallResult, error) {
	if len(req.Arguments) > MaxWireJSONBytes {
		return nil, ErrPayloadTooLarge
	}
	var out *ToolCallResult
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.CallTool(ctx, req)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) PageCall(ctx context.Context, deviceFingerprint string, req PageCallRequest) (*ToolCallResult, error) {
	if len(req.Arguments) > MaxWireJSONBytes {
		return nil, ErrPayloadTooLarge
	}
	var out *ToolCallResult
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.PageCall(ctx, req)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) Catalog(ctx context.Context, deviceFingerprint string, ref pluginstore.SourceRef, refresh bool) (CatalogResult, error) {
	var out CatalogResult
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.Catalog(ctx, ref, refresh)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppList(ctx context.Context, deviceFingerprint string) ([]LiveApp, error) {
	var out []LiveApp
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppList(ctx)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppInstall(ctx context.Context, deviceFingerprint string, src pluginstore.Source, config, secrets map[string]string) (LiveApp, error) {
	if err := validateSecretMapAndRemove(secrets, nil); err != nil {
		return LiveApp{}, err
	}
	var out LiveApp
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppInstall(ctx, src, config, secrets)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppControl(ctx context.Context, deviceFingerprint, appID string, action apphost.Action) (LiveApp, error) {
	var out LiveApp
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppControl(ctx, appID, action)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppUpdate(ctx context.Context, deviceFingerprint, appID string, req apphost.UpdateRequest) (LiveApp, error) {
	var out LiveApp
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppUpdate(ctx, appID, req)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppLog(ctx context.Context, deviceFingerprint, appID string) (string, error) {
	var out string
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppLog(ctx, appID)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppOpen(ctx context.Context, deviceFingerprint, appID string) (apphost.OpenInfo, error) {
	var out apphost.OpenInfo
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppOpen(ctx, appID)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppAgentAnswer(ctx context.Context, deviceFingerprint, appID string, allow bool, agentSyncIDs []string) (LiveApp, error) {
	var out LiveApp
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppAgentAnswer(ctx, appID, allow, agentSyncIDs)
		return callErr
	})
	return out, err
}

func (d *DeviceClient) AppSessions(ctx context.Context, deviceFingerprint, appID string) ([]AppStartedSession, error) {
	var out []AppStartedSession
	err := d.WithDevice(ctx, deviceFingerprint, func(c *Client) error {
		var callErr error
		out, callErr = c.AppSessions(ctx, appID)
		return callErr
	})
	return out, err
}

func validateSetSecretsClientInput(subjectKind, subjectID string, values map[string]string, remove []string) error {
	if strings.TrimSpace(subjectID) == "" {
		return ErrInvalidParams.WithMessage("subject id is required")
	}
	switch subjectKind {
	case string(extidentity.KindPlugin), string(extidentity.KindApp):
	default:
		return ErrUnknownEnum.WithMessage("unknown secret subject kind")
	}
	return validateSecretMapAndRemove(values, remove)
}

func validateEventsClientSize(events []pluginhost.Event) error {
	total := 0
	for _, ev := range events {
		total += len(ev.Raw) + len(ev.ID) + len(ev.Kind)
		if total > MaxWireJSONBytes {
			return ErrPayloadTooLarge
		}
	}
	return nil
}

func scrubClientError(err error, secrets ...string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	var pe *Error
	if errors.As(err, &pe) {
		cp := *pe
		cp.Message = redactString(pe.Error(), secrets)
		if pe.cause != nil {
			causeCopy := *pe.cause
			causeCopy.Message = redactString(causeCopy.Message, secrets)
			cp.cause = &causeCopy
		}
		return &cp
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		cp := *rpcErr
		cp.Message = redactString(cp.Message, secrets)
		return &cp
	}
	scrubbed := redactString(err.Error(), secrets)
	if scrubbed != err.Error() {
		return errors.New(scrubbed)
	}
	return err
}
