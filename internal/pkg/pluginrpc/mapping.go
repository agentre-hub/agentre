package pluginrpc

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 本文件集中维护 syncwire.DevicePlugin / DeviceApp、本仓内部类型（pluginhost / apphost /
// pluginstore / extidentity）与 wire Protobuf 消息之间的全部映射，防止两处各自转换后
// 出现字段遗漏或把密钥带进出站结构。

// PluginStatusToSync 把 pluginhost.Status 翻成 syncwire.DevicePlugin（只含密钥键名，不含值）。
func PluginStatusToSync(st pluginhost.Status) syncwire.DevicePlugin {
	return syncwire.DevicePlugin{
		SyncID:        st.SyncID,
		Key:           st.Key,
		Version:       st.Version,
		State:         string(st.State),
		Reason:        st.Reason,
		MissingConfig: slices.Clone(st.MissingConfig),
		SecretsSet:    slices.Clone(st.SecretsSet),
		Account:       st.Account,
		Tools:         PluginToolsToSync(st.Tools),
	}
}

// PluginStatusToProto 把 pluginhost.Status 翻成线上的 DevicePluginState。
func PluginStatusToProto(st pluginhost.Status) *agentrewire.DevicePluginState {
	return DevicePluginToProto(PluginStatusToSync(st))
}

// PluginToolsToSync 把 pluginhost.Tool 切片翻成 syncwire.DevicePluginTool 切片。
func PluginToolsToSync(tools []pluginhost.Tool) []syncwire.DevicePluginTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]syncwire.DevicePluginTool, len(tools))
	for i, t := range tools {
		out[i] = syncwire.DevicePluginTool{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
			ReadOnly:    t.ReadOnly,
			Hidden:      t.Hidden,
			HoldOpen:    t.HoldOpen,
		}
	}
	return out
}

// sanitizeUTF8 把来自子进程、插件或外部网络的非合法 UTF-8 字节替换为 U+FFFD，
// 防止 proto3 编码因非法 UTF-8 整体失败。
func sanitizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func sanitizeUTF8Slice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = sanitizeUTF8(s)
	}
	return out
}

// DevicePluginToProto 把 syncwire.DevicePlugin 翻成线上的 DevicePluginState。
func DevicePluginToProto(p syncwire.DevicePlugin) *agentrewire.DevicePluginState {
	return &agentrewire.DevicePluginState{
		SyncId:        sanitizeUTF8(p.SyncID),
		Key:           sanitizeUTF8(p.Key),
		Version:       sanitizeUTF8(p.Version),
		State:         sanitizeUTF8(p.State),
		Reason:        sanitizeUTF8(p.Reason),
		MissingConfig: sanitizeUTF8Slice(p.MissingConfig),
		SecretsSet:    sanitizeUTF8Slice(p.SecretsSet),
		Account:       sanitizeUTF8(p.Account),
		Tools:         DevicePluginToolsToProto(p.Tools),
	}
}

// DevicePluginFromProto 把线上的 DevicePluginState 翻回 syncwire.DevicePlugin。
func DevicePluginFromProto(p *agentrewire.DevicePluginState) syncwire.DevicePlugin {
	if p == nil {
		return syncwire.DevicePlugin{}
	}
	return syncwire.DevicePlugin{
		SyncID:        p.SyncId,
		Key:           p.Key,
		Version:       p.Version,
		State:         p.State,
		Reason:        p.Reason,
		MissingConfig: slices.Clone(p.MissingConfig),
		SecretsSet:    slices.Clone(p.SecretsSet),
		Account:       p.Account,
		Tools:         DevicePluginToolsFromProto(p.Tools),
	}
}

// DevicePluginToolsToProto 把 syncwire.DevicePluginTool 切片翻成 Protobuf 切片。
func DevicePluginToolsToProto(tools []syncwire.DevicePluginTool) []*agentrewire.DevicePluginTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]*agentrewire.DevicePluginTool, len(tools))
	for i, t := range tools {
		out[i] = &agentrewire.DevicePluginTool{
			Name:        sanitizeUTF8(t.Name),
			Title:       sanitizeUTF8(t.Title),
			Description: sanitizeUTF8(t.Description),
			ReadOnly:    t.ReadOnly,
			Hidden:      t.Hidden,
			HoldOpen:    t.HoldOpen,
		}
	}
	return out
}

// DevicePluginToolsFromProto 把 Protobuf 工具切片翻回 syncwire.DevicePluginTool 切片。
func DevicePluginToolsFromProto(tools []*agentrewire.DevicePluginTool) []syncwire.DevicePluginTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]syncwire.DevicePluginTool, len(tools))
	for i, t := range tools {
		if t == nil {
			continue
		}
		out[i] = syncwire.DevicePluginTool{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
			ReadOnly:    t.ReadOnly,
			Hidden:      t.Hidden,
			HoldOpen:    t.HoldOpen,
		}
	}
	return out
}

// LiveApp 是通过实时 App RPC（APP_LIST / APP_INSTALL / APP_CONTROL / APP_UPDATE / APP_AGENT_ANSWER）
// 读到的远端程序应用状态：除设备情况里的基本字段外，还附带配置项声明、非密钥配置值、
// 已保存密钥的键名列表（绝不含明文）与缺失必填配置键名。
type LiveApp struct {
	syncwire.DeviceApp
	ConfigFields  []pluginspec.ConfigField
	Config        map[string]string
	SecretsSet    []string
	MissingConfig []string
}

// AppToSync 把 apphost.App 翻成 syncwire.DeviceApp，并附带当前授权待确认标记。
func AppToSync(app apphost.App, pendingAccess bool) syncwire.DeviceApp {
	kind := app.Kind
	if kind == "" {
		kind = pluginspec.AppKindProgram
	}
	icon := app.Icon
	if !pluginspec.IsValidIconDataURI(icon) {
		icon = ""
	}
	return syncwire.DeviceApp{
		ID:           app.ID,
		Name:         app.Name,
		Description:  app.Description,
		Icon:         icon,
		Version:      app.Version,
		Kind:         kind,
		State:        string(app.State),
		Reason:       string(app.Reason),
		Source:       app.Source,
		Autostart:    app.Autostart,
		UsesAgents:   app.UsesAgents,
		VisitorAware: app.VisitorAware,
		Panel:        app.Panel,
		Shareable:    app.Shareable,
		Entry:        app.Entry,
		AgentAccess: &syncwire.DeviceAppAgentAccess{
			Enabled:      app.AgentAccess.Enabled,
			AgentSyncIDs: slices.Clone(app.AgentAccess.AgentSyncIDs),
			Pending:      pendingAccess,
		},
	}
}

// AppToProto 把 apphost.App 翻成实时 App RPC 响应使用的 DeviceAppState，
// 附带清单配置声明、过滤掉密钥键后的普通配置值、已保存密钥键名与缺失必填配置键名。
func AppToProto(app apphost.App, pendingAccess bool) *agentrewire.DeviceAppState {
	out := DeviceAppToProto(AppToSync(app, pendingAccess))
	if len(app.ConfigSchema) > 0 {
		out.ConfigFields = make([]*agentrewire.DeviceAppConfigField, len(app.ConfigSchema))
		for i, f := range app.ConfigSchema {
			out.ConfigFields[i] = &agentrewire.DeviceAppConfigField{
				Key:          sanitizeUTF8(f.Key),
				Title:        sanitizeUTF8(f.Title),
				Description:  sanitizeUTF8(f.Description),
				Type:         sanitizeUTF8(f.Type),
				Options:      sanitizeUTF8Slice(f.Options),
				Secret:       f.Secret,
				Required:     f.Required,
				DefaultValue: sanitizeUTF8(f.Default),
			}
		}
	}
	secretKeys := declaredAppSecretKeys(app.ConfigSchema)
	if len(app.Config) > 0 {
		plain := make(map[string]string, len(app.Config))
		for k, v := range app.Config {
			if secretKeys[k] {
				continue
			}
			plain[sanitizeUTF8(k)] = sanitizeUTF8(v)
		}
		if len(plain) > 0 {
			out.Config = plain
		}
	}
	out.SecretsSet = sanitizeUTF8Slice(app.SecretsSet)
	out.MissingConfig = sanitizeUTF8Slice(app.MissingConfig)
	return out
}

// AppFromProto 把实时 App RPC 响应中的 DeviceAppState 翻成 LiveApp，
// 同时按清单配置声明剔除普通配置 map 中任何标为 secret 的键作为消费侧防线。
func AppFromProto(a *agentrewire.DeviceAppState) LiveApp {
	if a == nil {
		return LiveApp{}
	}
	out := LiveApp{
		DeviceApp:     DeviceAppFromProto(a),
		SecretsSet:    slices.Clone(a.SecretsSet),
		MissingConfig: slices.Clone(a.MissingConfig),
	}
	if len(a.ConfigFields) > 0 {
		out.ConfigFields = make([]pluginspec.ConfigField, 0, len(a.ConfigFields))
		for _, f := range a.ConfigFields {
			if f == nil {
				continue
			}
			out.ConfigFields = append(out.ConfigFields, pluginspec.ConfigField{
				Key:         f.Key,
				Title:       f.Title,
				Description: f.Description,
				Type:        f.Type,
				Options:     slices.Clone(f.Options),
				Secret:      f.Secret,
				Required:    f.Required,
				Default:     f.DefaultValue,
			})
		}
	}
	secretKeys := declaredAppSecretKeys(out.ConfigFields)
	if len(a.Config) > 0 {
		plain := make(map[string]string, len(a.Config))
		for k, v := range a.Config {
			if secretKeys[k] {
				continue
			}
			plain[k] = v
		}
		if len(plain) > 0 {
			out.Config = plain
		}
	}
	return out
}

// DeviceAppToProto 把 syncwire.DeviceApp 翻成线上的 DeviceAppState。
func DeviceAppToProto(a syncwire.DeviceApp) *agentrewire.DeviceAppState {
	var access *agentrewire.DeviceAppAgentAccess
	if a.AgentAccess != nil {
		access = &agentrewire.DeviceAppAgentAccess{
			Enabled:      a.AgentAccess.Enabled,
			AgentSyncIds: sanitizeUTF8Slice(a.AgentAccess.AgentSyncIDs),
			Pending:      a.AgentAccess.Pending,
		}
	}
	return &agentrewire.DeviceAppState{
		Id:           sanitizeUTF8(a.ID),
		Name:         sanitizeUTF8(a.Name),
		Description:  sanitizeUTF8(a.Description),
		Icon:         sanitizeUTF8(a.Icon),
		Version:      sanitizeUTF8(a.Version),
		Kind:         sanitizeUTF8(a.Kind),
		State:        sanitizeUTF8(a.State),
		Reason:       sanitizeUTF8(a.Reason),
		Source:       sanitizeUTF8(a.Source),
		Autostart:    a.Autostart,
		UsesAgents:   a.UsesAgents,
		VisitorAware: a.VisitorAware,
		AgentAccess:  access,
		Entry:        sanitizeUTF8(a.Entry),
		Panel: &agentrewire.DeviceAppPanel{
			DefaultSlot: sanitizeUTF8(a.Panel.DefaultSlot),
			Follow:      a.Panel.Follow,
			Permissions: sanitizeUTF8Slice(a.Panel.Permissions),
		},
		Shareable: a.Shareable,
	}
}

// DeviceAppFromProto 把线上的 DeviceAppState 翻回 syncwire.DeviceApp。
func DeviceAppFromProto(a *agentrewire.DeviceAppState) syncwire.DeviceApp {
	if a == nil {
		return syncwire.DeviceApp{}
	}
	var access *syncwire.DeviceAppAgentAccess
	if a.AgentAccess != nil {
		access = &syncwire.DeviceAppAgentAccess{
			Enabled:      a.AgentAccess.Enabled,
			AgentSyncIDs: slices.Clone(a.AgentAccess.AgentSyncIds),
			Pending:      a.AgentAccess.Pending,
		}
	}
	return syncwire.DeviceApp{
		ID:           a.Id,
		Name:         a.Name,
		Description:  a.Description,
		Icon:         a.Icon,
		Version:      a.Version,
		Kind:         a.Kind,
		State:        a.State,
		Reason:       a.Reason,
		Source:       a.Source,
		Autostart:    a.Autostart,
		UsesAgents:   a.UsesAgents,
		VisitorAware: a.VisitorAware,
		AgentAccess:  access,
		Entry:        a.Entry,
		Panel: syncwire.AppPanel{
			DefaultSlot: a.GetPanel().GetDefaultSlot(),
			Follow:      a.GetPanel().GetFollow(),
			Permissions: slices.Clone(a.GetPanel().GetPermissions()),
		},
		Shareable: a.Shareable,
	}
}

// AppInstallSourceToStore 把线上的 AppInstallSource 翻成 pluginstore.Source（Kind 固定为 app）。
func AppInstallSourceToStore(src *agentrewire.AppInstallSource) pluginstore.Source {
	if src == nil {
		return pluginstore.Source{Kind: pluginstore.KindApp}
	}
	return pluginstore.Source{
		Kind:    pluginstore.KindApp,
		Type:    src.Type,
		URL:     src.Url,
		Ref:     src.Ref,
		Commit:  src.Commit,
		Path:    src.Path,
		Archive: src.Archive,
		SHA256:  src.Sha256,
	}
}

// AppInstallSourceFromStore 把 pluginstore.Source 翻成线上的 AppInstallSource。
func AppInstallSourceFromStore(src pluginstore.Source) *agentrewire.AppInstallSource {
	return &agentrewire.AppInstallSource{
		Type:    src.Type,
		Url:     src.URL,
		Ref:     src.Ref,
		Commit:  src.Commit,
		Path:    src.Path,
		Archive: src.Archive,
		Sha256:  src.SHA256,
	}
}

// AppOpenInfoToProto 把 apphost.OpenInfo 翻成线上的 AppOpenResponse。
func AppOpenInfoToProto(info apphost.OpenInfo) *agentrewire.AppOpenResponse {
	return &agentrewire.AppOpenResponse{
		MappingId: info.MappingID,
		LocalPort: int32(info.LocalPort),
		Path:      sanitizeUTF8(info.Path),
	}
}

// AppOpenInfoFromProto 把线上的 AppOpenResponse 翻回 apphost.OpenInfo。
func AppOpenInfoFromProto(resp *agentrewire.AppOpenResponse) apphost.OpenInfo {
	if resp == nil {
		return apphost.OpenInfo{}
	}
	return apphost.OpenInfo{
		MappingID: resp.MappingId,
		LocalPort: int(resp.LocalPort),
		Path:      resp.Path,
	}
}

// AppStartedSessionToProto 把 AppStartedSession 翻成线上的 AppStartedSession。
func AppStartedSessionToProto(s AppStartedSession) *agentrewire.AppStartedSession {
	return &agentrewire.AppStartedSession{
		ConversationId: sanitizeUTF8(s.ConversationID),
		Title:          sanitizeUTF8(s.Title),
		AgentSyncId:    sanitizeUTF8(s.AgentSyncID),
		AgentName:      sanitizeUTF8(s.AgentName),
		State:          sanitizeUTF8(s.State),
		CreatedAt:      s.CreatedAt,
	}
}

// AppStartedSessionFromProto 把线上的 AppStartedSession 翻回 AppStartedSession。
func AppStartedSessionFromProto(p *agentrewire.AppStartedSession) AppStartedSession {
	if p == nil {
		return AppStartedSession{}
	}
	return AppStartedSession{
		ConversationID: p.ConversationId,
		Title:          p.Title,
		AgentSyncID:    p.AgentSyncId,
		AgentName:      p.AgentName,
		State:          p.State,
		CreatedAt:      p.CreatedAt,
	}
}

// BindStatusToProto 把 extidentity.BindStatus 翻成线上的 PluginBindStatusResponse。
func BindStatusToProto(st extidentity.BindStatus) *agentrewire.PluginBindStatusResponse {
	return &agentrewire.PluginBindStatusResponse{
		State:      sanitizeUTF8(string(st.State)),
		ExternalId: sanitizeUTF8(st.ExternalID),
		Name:       sanitizeUTF8(st.Name),
	}
}

// BindStatusFromProto 把线上的 PluginBindStatusResponse 翻回 extidentity.BindStatus。
func BindStatusFromProto(resp *agentrewire.PluginBindStatusResponse) extidentity.BindStatus {
	if resp == nil {
		return extidentity.BindStatus{}
	}
	return extidentity.BindStatus{
		State:      extidentity.BindState(resp.State),
		ExternalID: resp.ExternalId,
		Name:       resp.Name,
	}
}

// PluginEventsFromProto 把线上的事件信封列表翻成 pluginhost.Event 列表。
func PluginEventsFromProto(events []*agentrewire.PluginEvent) []pluginhost.Event {
	if len(events) == 0 {
		return nil
	}
	out := make([]pluginhost.Event, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		out = append(out, pluginhost.Event{
			ID:   ev.Id,
			Kind: ev.Kind,
			At:   ev.At,
			Raw:  slices.Clone(ev.Json),
		})
	}
	return out
}

// PluginEventsToProto 把 pluginhost.Event 列表翻成线上的事件信封列表。
func PluginEventsToProto(events []pluginhost.Event) []*agentrewire.PluginEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]*agentrewire.PluginEvent, 0, len(events))
	for _, ev := range events {
		out = append(out, &agentrewire.PluginEvent{
			Id:   sanitizeUTF8(ev.ID),
			Kind: sanitizeUTF8(ev.Kind),
			At:   ev.At,
			Json: slices.Clone(ev.Raw),
		})
	}
	return out
}
