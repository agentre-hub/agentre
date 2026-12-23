package pluginrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Handlers 是桌面端与 agentred 共用的 18 个插件/应用 RPC 处理器。
// 通过 PluginPort() 和 AppPort() 分别满足 wireinbound.PluginPort 与 wireinbound.AppPort，
// 避免两个接口同名方法 Log 的签名冲突。
type Handlers struct {
	// DeviceFingerprint 是本机的设备指纹，用于在 PLUGIN_CALL_TOOL / PLUGIN_EVENTS 时复核放置归属。
	DeviceFingerprint string

	Plugins          PluginHost
	PluginSecrets    pluginhost.SecretStore
	PluginDefs       PluginStore
	Apps             AppHost
	AppSessionLister AppSessionLister
	WebApps          WebAppInstaller
	Store            Store
	Bindings         Bindings
	BindPersister    BindPersister
	AccessRequests   AccessRequests
	PageGate         PageCaller
	Events           EventAcceptor

	// Now 允许测试注入时钟；为空时使用 time.Now。
	Now func() time.Time
}

// PluginPort 返回满足 wireinbound.PluginPort 的视图。
func (h *Handlers) PluginPort() wireinbound.PluginPort { return &pluginPortAdapter{h: h} }

// AppPort 返回满足 wireinbound.AppPort 的视图。
func (h *Handlers) AppPort() wireinbound.AppPort { return &appPortAdapter{h: h} }

type pluginPortAdapter struct{ h *Handlers }
type appPortAdapter struct{ h *Handlers }

func (a *pluginPortAdapter) SetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	return a.h.PluginSetSecrets(ctx, req)
}
func (a *pluginPortAdapter) Retry(ctx context.Context, req *agentrewire.PluginRetryRequest) (*agentrewire.PluginRetryResponse, error) {
	return a.h.PluginRetry(ctx, req)
}
func (a *pluginPortAdapter) Log(ctx context.Context, req *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error) {
	return a.h.PluginLog(ctx, req)
}
func (a *pluginPortAdapter) OAuthStart(ctx context.Context, req *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error) {
	return a.h.PluginOAuthStart(ctx, req)
}
func (a *pluginPortAdapter) OAuthFinish(ctx context.Context, req *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error) {
	return a.h.PluginOAuthFinish(ctx, req)
}
func (a *pluginPortAdapter) BindStart(ctx context.Context, req *agentrewire.PluginBindStartRequest) (*agentrewire.PluginBindStartResponse, error) {
	return a.h.PluginBindStart(ctx, req)
}
func (a *pluginPortAdapter) BindStatus(ctx context.Context, req *agentrewire.PluginBindStatusRequest) (*agentrewire.PluginBindStatusResponse, error) {
	return a.h.PluginBindStatus(ctx, req)
}
func (a *pluginPortAdapter) Events(ctx context.Context, req *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error) {
	return a.h.PluginEvents(ctx, req)
}
func (a *pluginPortAdapter) CallTool(ctx context.Context, req *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
	return a.h.PluginCallTool(ctx, req)
}
func (a *pluginPortAdapter) PageCall(ctx context.Context, req *agentrewire.PluginPageCallRequest) (*agentrewire.PluginPageCallResponse, error) {
	return a.h.PluginPageCall(ctx, req)
}
func (a *pluginPortAdapter) Catalog(ctx context.Context, req *agentrewire.PluginCatalogRequest) (*agentrewire.PluginCatalogResponse, error) {
	return a.h.PluginCatalog(ctx, req)
}

func (a *appPortAdapter) List(ctx context.Context, req *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
	return a.h.AppList(ctx, req)
}
func (a *appPortAdapter) Install(ctx context.Context, req *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error) {
	return a.h.AppInstall(ctx, req)
}
func (a *appPortAdapter) Control(ctx context.Context, req *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
	return a.h.AppControl(ctx, req)
}
func (a *appPortAdapter) Update(ctx context.Context, req *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error) {
	return a.h.AppUpdate(ctx, req)
}
func (a *appPortAdapter) Log(ctx context.Context, req *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error) {
	return a.h.AppLog(ctx, req)
}
func (a *appPortAdapter) Open(ctx context.Context, req *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
	return a.h.AppOpen(ctx, req)
}
func (a *appPortAdapter) AgentAnswer(ctx context.Context, req *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error) {
	return a.h.AppAgentAnswer(ctx, req)
}
func (a *appPortAdapter) Sessions(ctx context.Context, req *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error) {
	return a.h.AppSessions(ctx, req)
}

// ── Plugin RPCs (11) ─────────────────────────────────────────────────────────

// PluginSetSecrets 写入或清除本机插件或应用的密钥；只接受该主体清单声明为 secret 的键，
// 单个值不超过 64 KiB，返回值仅包含已存密钥键名。
func (h *Handlers) PluginSetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	if req == nil || req.Subject == nil || strings.TrimSpace(req.Subject.Id) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("subject with non-empty id is required"))
	}
	if err := validateSecretMapAndRemove(req.Values, req.Remove); err != nil {
		return nil, ToRPCError(err)
	}

	subjectID := req.Subject.Id
	secretVals := mapValues(req.Values)

	switch req.Subject.Kind {
	case string(extidentity.KindPlugin):
		if h.PluginSecrets == nil || h.PluginDefs == nil {
			return nil, rpcerror.ErrMethodNotFound
		}
		def, err := h.requirePluginDef(ctx, subjectID)
		if err != nil {
			return nil, err
		}
		declared := declaredPluginSecretKeys(def.Manifest.Config)
		// 登录凭据不是清单里声明的密钥：退出登录可以删它，但谁都不能从这里写它。
		declaredRemove := slices.DeleteFunc(slices.Clone(req.Remove), func(k string) bool {
			return k == pluginhost.OAuthSecretKey
		})
		if err := ensureDeclaredSecretKeys(declared, req.Values, declaredRemove); err != nil {
			return nil, ToRPCError(err)
		}
		for k, v := range req.Values {
			if v == "" {
				if err := h.PluginSecrets.Delete(subjectID, k); err != nil {
					return nil, mapDomainError(err, secretVals...)
				}
				continue
			}
			if err := h.PluginSecrets.Set(subjectID, k, v); err != nil {
				return nil, mapDomainError(err, secretVals...)
			}
		}
		for _, k := range req.Remove {
			if err := h.PluginSecrets.Delete(subjectID, k); err != nil {
				return nil, mapDomainError(err, secretVals...)
			}
		}
		if h.Plugins != nil && def.Enabled {
			_ = h.Plugins.Retry(ctx, subjectID)
		}
		return &agentrewire.PluginSetSecretsResponse{
			SecretsSet: filterPluginSecretKeyNames(h.PluginSecrets.Keys(subjectID)),
		}, nil

	case string(extidentity.KindApp):
		if h.Apps == nil {
			return nil, rpcerror.ErrMethodNotFound
		}
		app, err := h.Apps.Get(subjectID)
		if err != nil {
			return nil, mapDomainError(err, secretVals...)
		}
		declared := declaredAppSecretKeys(app.ConfigSchema)
		if err := ensureDeclaredSecretKeys(declared, req.Values, req.Remove); err != nil {
			return nil, ToRPCError(err)
		}
		updated, err := h.Apps.SetSecrets(ctx, subjectID, req.Values, req.Remove)
		if err != nil {
			return nil, mapDomainError(err, secretVals...)
		}
		keys := slices.Clone(updated.SecretsSet)
		sort.Strings(keys)
		return &agentrewire.PluginSetSecretsResponse{SecretsSet: keys}, nil

	default:
		return nil, ToRPCError(ErrUnknownEnum.WithMessage("unknown secret subject kind"))
	}
}

// PluginRetry 强制重连本机指定插件并返回最新设备状态。
func (h *Handlers) PluginRetry(ctx context.Context, req *agentrewire.PluginRetryRequest) (*agentrewire.PluginRetryResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id is required"))
	}
	def, err := h.requirePluginDef(ctx, req.PluginSyncId)
	if err != nil {
		return nil, err
	}
	if h.Plugins == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	st := h.Plugins.Retry(ctx, req.PluginSyncId)
	if st.SyncID == "" {
		st.SyncID = def.SyncID
		st.Key = def.Key
		st.State = pluginhost.StateStopped
	}
	return &agentrewire.PluginRetryResponse{Plugin: PluginStatusToProto(st)}, nil
}

// PluginLog 返回指定插件最近日志（上限 1 MiB，并在出口再次遮盖本机密钥）。
func (h *Handlers) PluginLog(ctx context.Context, req *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id is required"))
	}
	if _, err := h.requirePluginDef(ctx, req.PluginSyncId); err != nil {
		return nil, err
	}
	if h.Plugins == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	text := h.Plugins.Log(req.PluginSyncId)
	text = h.scrubPluginSecrets(req.PluginSyncId, text)
	text = capLogTail(text, MaxLogBytes)
	return &agentrewire.PluginLogResponse{Text: text}, nil
}

// PluginOAuthStart 在本机启动 OAuth 授权，PKCE 校验值始终留在本机。
func (h *Handlers) PluginOAuthStart(ctx context.Context, req *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" || !isValidRedirectURI(req.RedirectUri) {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id and valid http(s) redirect_uri are required"))
	}
	if _, err := h.requirePluginDef(ctx, req.PluginSyncId); err != nil {
		return nil, err
	}
	if h.Plugins == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	authURL, state, expiresAt, err := h.Plugins.OAuthStart(ctx, req.PluginSyncId, req.RedirectUri)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return &agentrewire.PluginOAuthStartResponse{
		AuthorizeUrl: sanitizeUTF8(authURL),
		State:        sanitizeUTF8(state),
		ExpiresAt:    expiresAt.UnixMilli(),
	}, nil
}

// PluginOAuthFinish 把回调授权码交回目标设备换取令牌，返回值不含令牌或授权码。
func (h *Handlers) PluginOAuthFinish(ctx context.Context, req *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" || strings.TrimSpace(req.State) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id and state are required"))
	}
	if strings.TrimSpace(req.Code) == "" && strings.TrimSpace(req.Error) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("code or error is required"))
	}
	if _, err := h.requirePluginDef(ctx, req.PluginSyncId); err != nil {
		return nil, err
	}
	if h.Plugins == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	st, err := h.Plugins.OAuthFinish(ctx, req.PluginSyncId, req.State, req.Code, req.Error)
	if err != nil {
		return nil, mapDomainError(err, req.Code)
	}
	return &agentrewire.PluginOAuthFinishResponse{Plugin: PluginStatusToProto(st)}, nil
}

// PluginBindStart 为固定在本机的插件生成一次性 6 位绑定码。
func (h *Handlers) PluginBindStart(ctx context.Context, req *agentrewire.PluginBindStartRequest) (*agentrewire.PluginBindStartResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id is required"))
	}
	if _, err := h.requirePluginDef(ctx, req.PluginSyncId); err != nil {
		return nil, err
	}
	if h.Bindings == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	ch, err := h.Bindings.BindStart(req.PluginSyncId)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return &agentrewire.PluginBindStartResponse{
		Code:      ch.Code,
		ExpiresAt: ch.ExpiresAt,
	}, nil
}

// PluginBindStatus 查询、确认或取消绑定码；确认时通过 BindPersister 持久化绑定人员。
func (h *Handlers) PluginBindStatus(ctx context.Context, req *agentrewire.PluginBindStatusRequest) (*agentrewire.PluginBindStatusResponse, error) {
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" || strings.TrimSpace(req.Code) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id and code are required"))
	}
	if req.Confirm && req.Cancel {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("confirm and cancel cannot both be true"))
	}
	if _, err := h.requirePluginDef(ctx, req.PluginSyncId); err != nil {
		return nil, err
	}
	if h.Bindings == nil {
		return nil, rpcerror.ErrMethodNotFound
	}

	if req.Cancel {
		h.Bindings.Cancel(req.PluginSyncId, req.Code)
		return BindStatusToProto(h.Bindings.Status(req.PluginSyncId, req.Code)), nil
	}
	if req.Confirm {
		if h.BindPersister == nil {
			return nil, rpcerror.ErrMethodNotFound
		}
		st := h.Bindings.Status(req.PluginSyncId, req.Code)
		switch st.State {
		case extidentity.BindStateClaimed:
		case extidentity.BindStateWaiting:
			return nil, ToRPCError(ErrPluginBindInvalid)
		default:
			return nil, ToRPCError(ErrPluginBindExpired)
		}
		person := extidentity.Person{
			ExternalID: st.ExternalID,
			Name:       st.Name,
			BoundAt:    h.now().UnixMilli(),
		}
		// 先持久化绑定人员，再消费一次性绑定码；落盘失败时绑定码仍保持 claimed，用户可直接重试。
		if err := h.BindPersister.AddBoundPerson(ctx, req.PluginSyncId, person); err != nil {
			return nil, mapDomainError(err)
		}
		if confirmed, cerr := h.Bindings.Confirm(req.PluginSyncId, req.Code); cerr == nil {
			person = confirmed
		}
		return &agentrewire.PluginBindStatusResponse{
			State:      string(extidentity.BindStateConfirmed),
			ExternalId: sanitizeUTF8(person.ExternalID),
			Name:       sanitizeUTF8(person.Name),
		}, nil
	}
	return BindStatusToProto(h.Bindings.Status(req.PluginSyncId, req.Code)), nil
}

// PluginEvents 接收来自另一台执行端的事件批次并交给事件接收口或插件宿主投递。
func (h *Handlers) PluginEvents(ctx context.Context, req *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error) {
	if err := requireExecutorPeer(ctx); err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id is required"))
	}
	totalBytes := 0
	for _, ev := range req.Events {
		if ev == nil || strings.TrimSpace(ev.Id) == "" {
			return nil, ToRPCError(ErrInvalidParams.WithMessage("event id is required"))
		}
		if !isKnownEventKind(ev.Kind) {
			return nil, ToRPCError(ErrUnknownEnum.WithMessage("unknown plugin event kind"))
		}
		if len(ev.Json) > 0 && !json.Valid(ev.Json) {
			return nil, ToRPCError(ErrInvalidParams.WithMessage("event json must be valid JSON"))
		}
		totalBytes += len(ev.Json) + len(ev.Id) + len(ev.Kind)
		if totalBytes > MaxWireJSONBytes {
			return nil, ToRPCError(ErrPayloadTooLarge.WithMessage("events batch exceeds wire size limit"))
		}
	}

	def, err := h.requirePluginDef(ctx, req.PluginSyncId)
	if err != nil {
		return nil, err
	}
	if !def.Enabled {
		return nil, ToRPCError(ErrPluginDisabled)
	}
	if def.Placement.Mode == syncwire.PluginPlacementDevice &&
		h.DeviceFingerprint != "" &&
		def.Placement.DeviceFingerprint != h.DeviceFingerprint {
		return nil, ToRPCError(ErrPluginWrongDevice)
	}

	events := PluginEventsFromProto(req.Events)
	var accepted []string
	if h.Events != nil {
		accepted, err = h.Events.Accept(ctx, req.PluginSyncId, events)
	} else if h.Plugins != nil {
		accepted, err = h.Plugins.Deliver(ctx, req.PluginSyncId, pluginhost.EventBatch{Events: events})
	} else {
		return nil, rpcerror.ErrMethodNotFound
	}
	if err != nil {
		return nil, mapDomainError(err)
	}
	return &agentrewire.PluginEventsResponse{AcceptedIds: accepted}, nil
}

// PluginCallTool 执行由会话所在执行端转发来的固定设备插件工具调用。
// 仅接受执行端调用方，并重新核对本机定义、固定放置归属、启用状态、agent 授权与工具非 off。
func (h *Handlers) PluginCallTool(ctx context.Context, req *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
	if err := requireExecutorPeer(ctx); err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.PluginSyncId) == "" || strings.TrimSpace(req.Tool) == "" || strings.TrimSpace(req.AgentSyncId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("plugin_sync_id, tool and agent_sync_id are required"))
	}
	if len(req.ArgumentsJson) > MaxWireJSONBytes {
		return nil, ToRPCError(ErrPayloadTooLarge.WithMessage("arguments_json exceeds wire size limit"))
	}
	if trimmed := bytes.TrimSpace(req.ArgumentsJson); len(trimmed) > 0 && !json.Valid(trimmed) {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("arguments_json must be valid JSON"))
	}

	def, err := h.requirePluginDef(ctx, req.PluginSyncId)
	if err != nil {
		return nil, err
	}
	if err := h.checkFixedDeviceCallPolicy(def, req.AgentSyncId, req.Tool); err != nil {
		return nil, ToRPCError(err)
	}
	if h.Plugins == nil {
		return nil, rpcerror.ErrMethodNotFound
	}

	res, err := h.Plugins.Call(ctx, req.PluginSyncId, req.Tool, req.ArgumentsJson)
	if err != nil {
		return nil, mapDomainError(err)
	}
	if res == nil {
		res = &pluginhost.Result{}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, mapDomainError(err)
	}
	if err := validateResultJSON(raw); err != nil {
		return nil, ToRPCError(err)
	}

	var (
		pageHTML    string
		pageDomains []string
	)
	if !res.IsError {
		if uri := plugingate.ExtractResultResourceURI(res); uri != "" {
			pageHTML, pageDomains = h.readCallToolPage(ctx, req.PluginSyncId, req.Tool, uri, len(raw))
		}
	}

	return &agentrewire.PluginCallToolResponse{
		ResultJson:  raw,
		IsError:     res.IsError,
		PageHtml:    pageHTML,
		PageDomains: pageDomains,
	}, nil
}

// PluginPageCall 受理前端插件页面发起的同插件工具调用，交给会话工具闸门（含审批）执行。
func (h *Handlers) PluginPageCall(ctx context.Context, req *agentrewire.PluginPageCallRequest) (*agentrewire.PluginPageCallResponse, error) {
	if req == nil ||
		strings.TrimSpace(req.ConversationId) == "" ||
		strings.TrimSpace(req.PluginSyncId) == "" ||
		strings.TrimSpace(req.CallId) == "" ||
		strings.TrimSpace(req.Tool) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("conversation_id, plugin_sync_id, call_id and tool are required"))
	}
	if len(req.ArgumentsJson) > MaxWireJSONBytes {
		return nil, ToRPCError(ErrPayloadTooLarge.WithMessage("arguments_json exceeds wire size limit"))
	}
	if trimmed := bytes.TrimSpace(req.ArgumentsJson); len(trimmed) > 0 && !json.Valid(trimmed) {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("arguments_json must be valid JSON"))
	}

	def, err := h.requirePluginDef(ctx, req.PluginSyncId)
	if err != nil {
		return nil, err
	}
	if !def.Enabled {
		return nil, ToRPCError(ErrPluginDisabled)
	}
	if h.PageGate == nil {
		return nil, rpcerror.ErrMethodNotFound
	}

	res, err := h.PageGate.CallFromPage(ctx, PageCallRequest{
		ConversationID: req.ConversationId,
		PluginSyncID:   req.PluginSyncId,
		CallID:         req.CallId,
		Tool:           req.Tool,
		Arguments:      slices.Clone(req.ArgumentsJson),
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	if res == nil {
		res = &ToolCallResult{}
	}
	if res.HTML != "" {
		if err := ValidateHTMLSize(res.HTML); err != nil {
			return nil, ToRPCError(err)
		}
	}
	if err := validateResultJSON(res.ResultJSON); err != nil {
		return nil, ToRPCError(err)
	}
	return &agentrewire.PluginPageCallResponse{
		ResultJson: slices.Clone(res.ResultJSON),
		IsError:    res.IsError,
	}, nil
}

// PluginCatalog 读取指定市场来源目录；刷新失败但命中旧缓存时一并返回旧缓存与错误信息。
func (h *Handlers) PluginCatalog(ctx context.Context, req *agentrewire.PluginCatalogRequest) (*agentrewire.PluginCatalogResponse, error) {
	if req == nil || strings.TrimSpace(req.Url) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("url is required"))
	}
	if h.Store == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	cat, err := h.Store.Catalog(ctx, pluginstore.SourceRef{URL: req.Url, Ref: req.Ref}, req.Refresh)
	if cat == nil {
		if err != nil {
			return nil, mapDomainError(err)
		}
		return &agentrewire.PluginCatalogResponse{}, nil
	}
	raw, merr := json.Marshal(cat)
	if merr != nil {
		return nil, mapDomainError(merr)
	}
	if len(raw) > MaxWireJSONBytes {
		return nil, ToRPCError(ErrPayloadTooLarge.WithMessage("catalog_json exceeds wire size limit"))
	}
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	return &agentrewire.PluginCatalogResponse{
		CatalogJson: raw,
		FetchedAt:   cat.FetchedAt,
		Error:       sanitizeUTF8(errText),
	}, nil
}

// ── App RPCs (7) ─────────────────────────────────────────────────────────────

// AppList 列举本机已安装的程序应用状态。
func (h *Handlers) AppList(_ context.Context, _ *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	apps := h.Apps.List()
	out := make([]*agentrewire.DeviceAppState, 0, len(apps))
	for _, a := range apps {
		out = append(out, AppToProto(a, h.isAccessPending(a.ID)))
	}
	return &agentrewire.AppListResponse{Apps: out}, nil
}

// AppInstall 从 git / index / directory 来源获取并安装启动一个程序应用；密钥仅落本机密钥存储。
func (h *Handlers) AppInstall(ctx context.Context, req *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error) {
	if req == nil || req.Source == nil {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("source is required"))
	}
	switch req.Source.Type {
	case pluginstore.SourceTypeGit, pluginstore.SourceTypeIndex, pluginstore.SourceTypeDirectory:
	default:
		return nil, ToRPCError(ErrUnknownEnum.WithMessage("unknown app install source type"))
	}
	if err := validateSecretMapAndRemove(req.Secrets, nil); err != nil {
		return nil, ToRPCError(err)
	}
	for k := range req.Config {
		if strings.TrimSpace(k) == "" {
			return nil, ToRPCError(ErrInvalidParams.WithMessage("config key must not be empty"))
		}
	}
	if h.Apps == nil || h.Store == nil {
		return nil, rpcerror.ErrMethodNotFound
	}

	secretVals := mapValues(req.Secrets)
	fetched, err := h.Store.Fetch(ctx, AppInstallSourceToStore(req.Source))
	if err != nil {
		return nil, mapDomainError(err, secretVals...)
	}
	if req.Source.Type != pluginstore.SourceTypeDirectory {
		// 市场/归档拉取落在 apps/store/<id>/<rev>，无论安装、升级还是失败，结束后都清理整个 <id> 副本；用户目录绝不动。
		defer func() {
			if remover, ok := h.Store.(interface{ Remove(string) error }); ok && fetched.App != nil && fetched.App.ID != "" {
				_ = remover.Remove(fetched.App.ID)
				return
			}
			if fetched.Dir != "" {
				_ = os.RemoveAll(fetched.Dir)
			}
		}()
	}
	if fetched.App == nil {
		return nil, ToRPCError(ErrAppInvalidManifest.WithMessage("fetched item does not contain valid app.json"))
	}
	if fetched.App.Kind == pluginspec.AppKindWeb {
		if h.WebApps == nil {
			return nil, ToRPCError(ErrAppInvalidManifest.WithMessage("only program apps can be installed on a device"))
		}
		webApp, werr := h.WebApps.InstallWebApp(ctx, fetched.Dir, fetched.App)
		if werr != nil {
			return nil, mapDomainError(werr, secretVals...)
		}
		return &agentrewire.AppInstallResponse{App: AppToProto(webApp, false)}, nil
	}
	if fetched.App.Kind != pluginspec.AppKindProgram {
		return nil, ToRPCError(ErrAppInvalidManifest.WithMessage("only program apps can be installed on a device"))
	}
	declaredSecrets := declaredAppSecretKeys(fetched.App.Config)
	if err := ensureDeclaredSecretKeys(declaredSecrets, req.Secrets, nil); err != nil {
		return nil, ToRPCError(err)
	}
	for k := range req.Config {
		if declaredSecrets[k] {
			return nil, ToRPCError(ErrSecretInConfig)
		}
	}

	managed := req.Source.Type != pluginstore.SourceTypeDirectory
	sourceLabel := req.Source.Url
	if req.Source.Type == pluginstore.SourceTypeDirectory {
		sourceLabel = pluginstore.SourceTypeDirectory
	} else if sourceLabel == "" {
		sourceLabel = req.Source.Archive
	}

	if managed {
		if existing, gerr := h.Apps.Get(fetched.App.ID); gerr == nil {
			if !existing.Managed {
				return nil, mapDomainError(apphost.ErrAlreadyExists, secretVals...)
			}
			if upgrader, ok := h.Apps.(AppUpgrader); ok {
				upgraded, uerr := upgrader.Upgrade(ctx, existing.ID, apphost.UpgradeRequest{
					Dir:    fetched.Dir,
					Source: sourceLabel,
				})
				if uerr != nil {
					return nil, mapDomainError(uerr, secretVals...)
				}
				return &agentrewire.AppInstallResponse{App: AppToProto(upgraded, h.isAccessPending(upgraded.ID))}, nil
			}
		}
	}

	app, err := h.Apps.Install(ctx, apphost.InstallRequest{
		Dir:     fetched.Dir,
		Source:  sourceLabel,
		Managed: managed,
		Config:  maps.Clone(req.Config),
		Secrets: maps.Clone(req.Secrets),
	})
	if err != nil {
		return nil, mapDomainError(err, secretVals...)
	}
	return &agentrewire.AppInstallResponse{App: AppToProto(app, h.isAccessPending(app.ID))}, nil
}

// AppControl 执行程序应用的启停、重启、重试或删除；删除成功后返回空 App。
func (h *Handlers) AppControl(ctx context.Context, req *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	action := apphost.Action(req.Action)
	switch action {
	case apphost.ActionStart, apphost.ActionStop, apphost.ActionRestart, apphost.ActionDelete, apphost.ActionRetry:
	default:
		return nil, ToRPCError(ErrUnknownEnum.WithMessage("unknown app control action"))
	}
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	app, err := h.Apps.Control(ctx, req.AppId, action)
	if err != nil {
		return nil, mapDomainError(err)
	}
	if action == apphost.ActionDelete {
		return &agentrewire.AppControlResponse{}, nil
	}
	return &agentrewire.AppControlResponse{App: AppToProto(app, h.isAccessPending(app.ID))}, nil
}

// AppUpdate 修改程序应用的自启、非密钥配置或 agent 授权设置。
func (h *Handlers) AppUpdate(ctx context.Context, req *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}

	update := apphost.UpdateRequest{}
	if req.Autostart != nil {
		v := *req.Autostart
		update.Autostart = &v
	}
	if req.ConfigSet {
		cfg := make(map[string]string, len(req.Config))
		for k, v := range req.Config {
			if strings.TrimSpace(k) == "" {
				return nil, ToRPCError(ErrInvalidParams.WithMessage("config key must not be empty"))
			}
			cfg[k] = v
		}
		update.Config = cfg
	}
	if req.Access != nil {
		update.AgentAccess = &apphost.AgentAccess{
			Enabled:      req.Access.Enabled,
			AgentSyncIDs: slices.Clone(req.Access.AgentSyncIds),
			Decided:      true,
		}
	}

	app, err := h.Apps.Update(ctx, req.AppId, update)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return &agentrewire.AppUpdateResponse{App: AppToProto(app, h.isAccessPending(app.ID))}, nil
}

// AppLog 读取本机程序应用最近 1 MiB 日志。
func (h *Handlers) AppLog(_ context.Context, req *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	text, err := h.Apps.Log(req.AppId)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return &agentrewire.AppLogResponse{Text: capLogTail(text, MaxLogBytes)}, nil
}

// AppOpen 获取正在运行应用的端口转发映射；绝不隐式启动未运行的应用，未运行时返回类型化错误 ErrAppNotRunning。
func (h *Handlers) AppOpen(ctx context.Context, req *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	info, err := h.Apps.Open(ctx, req.AppId)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return AppOpenInfoToProto(info), nil
}

// AppAgentAnswer 回答应用首次请求使用 agent 的授权弹窗并持久化授权或 24 小时冷却。
func (h *Handlers) AppAgentAnswer(ctx context.Context, req *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	if h.Apps == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	if _, err := h.Apps.Get(req.AppId); err != nil {
		return nil, mapDomainError(err)
	}

	var deniedUntil int64
	agentIDs := slices.Clone(req.AgentSyncIds)
	if !req.Allow {
		agentIDs = nil
		deniedUntil = h.now().Add(extidentity.AccessDenyCooldown).UnixMilli()
	}

	// 先持久化授权或冷却期，再唤醒等待者，确保等待者醒来复查时立即可见已落盘状态；
	// 持久化失败时等待者保持 pending，由调用方收到错误。
	updated, err := h.Apps.Update(ctx, req.AppId, apphost.UpdateRequest{
		AgentAccess: &apphost.AgentAccess{
			Enabled:      req.Allow,
			AgentSyncIDs: agentIDs,
			DeniedUntil:  deniedUntil,
			Decided:      true,
		},
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	if h.AccessRequests != nil {
		_, _ = h.AccessRequests.Answer(req.AppId, req.Allow, agentIDs)
	}
	return &agentrewire.AppAgentAnswerResponse{
		App: AppToProto(updated, h.isAccessPending(updated.ID)),
	}, nil
}

// AppSessions 列出指定程序应用在本机发起过的会话。
func (h *Handlers) AppSessions(ctx context.Context, req *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error) {
	if req == nil || strings.TrimSpace(req.AppId) == "" {
		return nil, ToRPCError(ErrInvalidParams.WithMessage("app_id is required"))
	}
	if h.AppSessionLister == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	sessions, err := h.AppSessionLister.ListAppSessions(ctx, strings.TrimSpace(req.AppId))
	if err != nil {
		return nil, mapDomainError(err)
	}
	out := make([]*agentrewire.AppStartedSession, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, AppStartedSessionToProto(s))
	}
	return &agentrewire.AppSessionsResponse{Sessions: out}, nil
}

// ── Internal helpers ─────────────────────────────────────────────────────────

func (h *Handlers) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handlers) isAccessPending(appID string) bool {
	return h.AccessRequests != nil && h.AccessRequests.Pending(appID)
}

func (h *Handlers) requirePluginDef(ctx context.Context, syncID string) (*PluginDefinition, error) {
	if h.PluginDefs == nil {
		return nil, rpcerror.ErrMethodNotFound
	}
	def, found, err := h.PluginDefs.LookupPlugin(ctx, syncID)
	if err != nil {
		return nil, mapDomainError(err)
	}
	if !found || def == nil {
		return nil, ToRPCError(ErrPluginNotFound)
	}
	return def, nil
}

func (h *Handlers) checkFixedDeviceCallPolicy(def *PluginDefinition, agentSyncID, tool string) error {
	if def.Placement.Mode != syncwire.PluginPlacementDevice || def.Placement.DeviceFingerprint == "" {
		return ErrPluginWrongDevice
	}
	if h.DeviceFingerprint != "" && def.Placement.DeviceFingerprint != h.DeviceFingerprint {
		return ErrPluginWrongDevice
	}
	if !def.Enabled {
		return ErrPluginDisabled
	}
	if !syncwire.IsPluginGrantedToAgent(def.AutoGrant, def.AgentSyncIDs, def.ExcludedAgentSyncIDs, agentSyncID) {
		return ErrPluginAgentNotGranted
	}
	if mode, ok := def.ToolModes[tool]; ok && mode != "" {
		switch mode {
		case "allow", "ask":
		case "off":
			return ErrPluginToolOff
		default:
			return ErrUnknownEnum.WithMessage("unknown tool mode")
		}
	}
	return nil
}

func (h *Handlers) scrubPluginSecrets(syncID, text string) string {
	if text == "" || h.PluginSecrets == nil {
		return text
	}
	keys := h.PluginSecrets.Keys(syncID)
	if len(keys) == 0 {
		return text
	}
	secrets := make([]string, 0, len(keys))
	add := func(v string) {
		if v != "" {
			secrets = append(secrets, v)
		}
	}
	for _, k := range keys {
		v, ok, err := h.PluginSecrets.Get(syncID, k)
		if err != nil || !ok || v == "" {
			continue
		}
		if k == pluginhost.OAuthSecretKey {
			var rec struct {
				AccessToken  string `json:"access_token"`
				RefreshToken string `json:"refresh_token"`
				ClientSecret string `json:"client_secret"`
				IDToken      string `json:"id_token"`
			}
			if json.Unmarshal([]byte(v), &rec) == nil {
				add(rec.AccessToken)
				add(rec.RefreshToken)
				add(rec.ClientSecret)
				add(rec.IDToken)
				continue
			}
		}
		add(v)
	}
	return redactString(text, secrets)
}

func requireExecutorPeer(ctx context.Context) error {
	conn := protorpc.ConnFromContext(ctx)
	if conn == nil {
		return nil
	}
	auth := conn.Auth()
	if !auth.Authenticated {
		return rpcerror.ErrUnauthorized
	}
	switch auth.Kind {
	case "", "desktop", "agentred":
		return nil
	default:
		return ToRPCError(ErrExecutorOnly)
	}
}

func validateSecretMapAndRemove(values map[string]string, remove []string) error {
	for k, v := range values {
		if strings.TrimSpace(k) == "" {
			return ErrInvalidParams.WithMessage("secret key must not be empty")
		}
		if len(v) > MaxSecretBytes {
			return ErrSecretTooLarge
		}
	}
	for _, k := range remove {
		if strings.TrimSpace(k) == "" {
			return ErrInvalidParams.WithMessage("remove key must not be empty")
		}
	}
	return nil
}

func declaredPluginSecretKeys(items []syncwire.PluginConfigItem) map[string]bool {
	out := make(map[string]bool)
	for _, item := range items {
		if item.Secret && item.Key != "" {
			out[item.Key] = true
		}
	}
	return out
}

func declaredAppSecretKeys(fields []pluginspec.ConfigField) map[string]bool {
	out := make(map[string]bool)
	for _, field := range fields {
		if field.Secret && field.Key != "" {
			out[field.Key] = true
		}
	}
	return out
}

func ensureDeclaredSecretKeys(declared map[string]bool, values map[string]string, remove []string) error {
	for k := range values {
		if !declared[k] {
			return ErrSecretNotDeclared
		}
	}
	for _, k := range remove {
		if !declared[k] {
			return ErrSecretNotDeclared
		}
	}
	return nil
}

func filterPluginSecretKeyNames(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" || k == pluginhost.OAuthSecretKey {
			continue
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isValidRedirectURI(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
}

func isKnownEventKind(kind string) bool {
	switch kind {
	case "turn.ended", "session.waiting", "session.failed", "app.stopped":
		return true
	default:
		return false
	}
}

func (h *Handlers) readCallToolPage(ctx context.Context, pluginSyncID, tool, uri string, resultBytes int) (string, []string) {
	page, err := h.Plugins.ReadResource(ctx, pluginSyncID, uri)
	if err != nil || page == nil || page.HTML == "" {
		logger.Ctx(ctx).Warn("pluginrpc.PluginCallTool: dropped plugin page",
			zap.String("pluginSyncId", pluginSyncID),
			zap.String("tool", tool),
			zap.Error(err))
		return "", nil
	}
	if len(page.HTML) > MaxHTMLBytes {
		logger.Ctx(ctx).Warn("pluginrpc.PluginCallTool: dropped oversized plugin page",
			zap.String("pluginSyncId", pluginSyncID),
			zap.String("tool", tool),
			zap.Int("htmlBytes", len(page.HTML)))
		return "", nil
	}
	if !utf8.ValidString(page.HTML) {
		logger.Ctx(ctx).Warn("pluginrpc.PluginCallTool: dropped invalid utf8 plugin page",
			zap.String("pluginSyncId", pluginSyncID),
			zap.String("tool", tool))
		return "", nil
	}
	domains := sanitizeUTF8Slice(page.CSPDomains)
	domainsBytes := 0
	for _, d := range domains {
		domainsBytes += len(d)
	}
	if resultBytes+len(page.HTML)+domainsBytes > MaxWireJSONBytes {
		logger.Ctx(ctx).Warn("pluginrpc.PluginCallTool: dropped plugin page exceeding wire limit",
			zap.String("pluginSyncId", pluginSyncID),
			zap.String("tool", tool),
			zap.Int("resultBytes", resultBytes),
			zap.Int("htmlBytes", len(page.HTML)))
		return "", nil
	}
	return page.HTML, domains
}

func capLogTail(text string, maxBytes int) string {
	text = sanitizeUTF8(text)
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	start := len(text) - maxBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}
