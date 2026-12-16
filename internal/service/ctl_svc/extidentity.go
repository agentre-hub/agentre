package ctl_svc

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// ExtIdentityVerifier 校验 agx_… 专用身份令牌（*extidentity.Issuer 直接满足）。
type ExtIdentityVerifier interface {
	Verify(token string) (extidentity.Subject, bool)
}

// ExtIdentityHost 是桌面端为专用身份提供的宿主端口：
// 展示名、应用首次授权等待（AccessRequests）、会话归属登记（app_sessions）与插件绑定码兑换（Bindings）。
type ExtIdentityHost interface {
	// SubjectName 返回应用或插件的展示名（用于 TurnOrigin 与 answered_by）；查不到返回空串。
	SubjectName(ctx context.Context, sub extidentity.Subject) string
	// RequestAppAccess 在应用尚未授权时按 AccessRequests 等待用户确认（最长 10 分钟，ctx 取消即退出）；
	// 用户允许后宿主应更新授权状态使 Policy 立即生效；拒绝、冷却中或超时返回 extidentity.ErrNotGranted。
	RequestAppAccess(ctx context.Context, appID string) error
	// RecordSessionOwner 把经专用身份新建的会话记进 app_sessions（kind="started"）。
	RecordSessionOwner(ctx context.Context, conversationID string, sub extidentity.Subject, person string) error
	// RedeemBind 为插件兑换 6 位绑定码（委托给 extidentity.Bindings.Redeem）。
	RedeemBind(ctx context.Context, pluginSyncID, code, externalID, name string) error
	// NotePluginTurn 记录当前轮次由插件触发，供跨设备事件到达本机 Inbox 时补齐 owned/startedBy；
	// 返回的撤销函数在发送失败时调用，立即撤回标记。
	NotePluginTurn(conversationID, pluginSyncID, externalID string) func()
}

// ExtIdentityConfig 装配控制网关所需的专用身份验签、策略与宿主端口。
type ExtIdentityConfig struct {
	Verifier ExtIdentityVerifier
	Policy   *extidentity.Policy
	Grants   extidentity.Grants
	Sessions extidentity.Sessions
	Host     ExtIdentityHost
}

type ctlExtIdentity struct {
	verifier ExtIdentityVerifier
	gate     *extidentity.CtlGate
	grants   extidentity.Grants
	sessions extidentity.Sessions
	host     ExtIdentityHost
}

func newCtlExtIdentity(cfg ExtIdentityConfig) *ctlExtIdentity {
	return &ctlExtIdentity{
		verifier: cfg.Verifier,
		gate:     extidentity.NewCtlGate(cfg.Policy),
		grants:   cfg.Grants,
		sessions: cfg.Sessions,
		host:     cfg.Host,
	}
}

func writeExtErr(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		writeErr(w, http.StatusRequestTimeout, "canceled")
		return
	}
	writeErrCode(w, extidentity.HTTPStatus(err), extidentity.CodeOf(err), extidentity.ErrorMessage(err))
}

// extOrigin 构造专用身份本轮的 TurnOrigin {kind, name, person}。
func (h *ctlHandler) extOrigin(ctx context.Context, cred credential, as string) *agentruntime.TurnOrigin {
	if !cred.ext {
		return nil
	}
	name := cred.subject.ID
	if h.ext != nil && h.ext.host != nil {
		if n := strings.TrimSpace(h.ext.host.SubjectName(ctx, cred.subject)); n != "" {
			name = n
		}
	}
	origin := &agentruntime.TurnOrigin{Kind: string(cred.subject.Kind), Name: name}
	if cred.subject.Kind == extidentity.KindPlugin {
		person := strings.TrimSpace(as)
		if h.ext != nil && h.ext.gate != nil && h.ext.gate.Policy() != nil {
			if bound, ok := h.ext.gate.Policy().BoundPerson(cred.subject.ID, as); ok && strings.TrimSpace(bound.Name) != "" {
				person = bound.Name
			}
		}
		origin.Person = person
	}
	return origin
}

// extEventOrigin 构造插件回调本轮的事件归属 {PluginSyncID, ExternalID}（仅插件回调携带）。
func (h *ctlHandler) extEventOrigin(cred credential, as string) *pluginevents.Origin {
	if !cred.ext || cred.subject.Kind != extidentity.KindPlugin {
		return nil
	}
	extID := strings.TrimSpace(as)
	if cred.subject.ID == "" || extID == "" {
		return nil
	}
	return &pluginevents.Origin{PluginSyncID: cred.subject.ID, ExternalID: extID}
}

func (h *ctlHandler) noteExtPluginTurn(cred credential, conversationID, as string) func() {
	if !cred.ext || cred.subject.Kind != extidentity.KindPlugin || h.ext == nil || h.ext.host == nil {
		return func() {}
	}
	if undo := h.ext.host.NotePluginTurn(conversationID, cred.subject.ID, strings.TrimSpace(as)); undo != nil {
		return undo
	}
	return func() {}
}

// extSessionTitle 为应用或插件发起的新会话生成可读标题：优先取首条消息的首行（截断到 60 字符），
// 为空时回落为 agent 名。
func extSessionTitle(text, agentName string) string {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > 60 {
			return string(runes[:60])
		}
		return trimmed
	}
	if name := strings.TrimSpace(agentName); name != "" {
		return name
	}
	return ""
}

// extAnsweredBy 构造插件审批回答者署名 "<插件> · <人>"。
func (h *ctlHandler) extAnsweredBy(ctx context.Context, cred credential, as string) string {
	if !cred.ext || cred.subject.Kind != extidentity.KindPlugin {
		return ""
	}
	pluginName := cred.subject.ID
	if h.ext != nil && h.ext.host != nil {
		if n := strings.TrimSpace(h.ext.host.SubjectName(ctx, cred.subject)); n != "" {
			pluginName = n
		}
	}
	personName := ""
	if h.ext != nil && h.ext.gate != nil && h.ext.gate.Policy() != nil {
		if bound, ok := h.ext.gate.Policy().BoundPerson(cred.subject.ID, as); ok {
			personName = bound.Name
		}
	}
	return extidentity.FormatAnsweredBy(pluginName, personName, as)
}

// allowedAgentSyncIDs 返回应用当前被授权的 agent sync_id 集合；非应用或未授权时返回空集。
func (h *ctlHandler) allowedAgentSyncIDs(sub extidentity.Subject) map[string]bool {
	if h.ext == nil || h.ext.grants == nil || sub.Kind != extidentity.KindApp {
		return nil
	}
	grant, ok := h.ext.grants.App(sub.ID)
	if !ok || !grant.Enabled {
		return nil
	}
	out := make(map[string]bool, len(grant.AgentSyncIDs))
	for _, id := range grant.AgentSyncIDs {
		if id != "" {
			out[id] = true
		}
	}
	return out
}

// extCanSeeSession 报告专用身份在列表过滤中能否看到指定会话。
func (h *ctlHandler) extCanSeeSession(sub extidentity.Subject, conversationID string, includeNotified bool) bool {
	if h.ext == nil || h.ext.sessions == nil || conversationID == "" {
		return false
	}
	if owner, ok := h.ext.sessions.Owner(conversationID); ok && owner == sub {
		return true
	}
	if includeNotified && sub.Kind == extidentity.KindPlugin {
		return h.ext.sessions.Notified(sub.ID, conversationID)
	}
	return false
}

// ensureExtAppAccess 在应用未授权时调用宿主的 AccessRequests 等待用户确认（最长 10 分钟，ctx 取消即退出）。
func (h *ctlHandler) ensureExtAppAccess(ctx context.Context, sub extidentity.Subject) error {
	if sub.Kind != extidentity.KindApp {
		return nil
	}
	if h.ext == nil || h.ext.grants == nil {
		return extidentity.ErrNotGranted
	}
	if grant, ok := h.ext.grants.App(sub.ID); ok && grant.Enabled {
		return nil
	}
	if h.ext.host == nil {
		return extidentity.ErrNotGranted
	}
	return h.ext.host.RequestAppAccess(ctx, sub.ID)
}

// serveBind 处理插件经 agrctl bind 提交的 6 位绑定码兑换。
func (h *ctlHandler) serveBind(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlBindRequest) {
	if !cred.ext || h.ext == nil || h.ext.gate == nil {
		writeErrCode(w, http.StatusForbidden, extidentity.ErrNotAllowed.Code, extidentity.ErrorMessage(extidentity.ErrNotAllowed))
		return
	}
	if err := h.ext.gate.AllowBind(cred.subject); err != nil {
		writeExtErr(w, err)
		return
	}
	if h.ext.host == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	code := strings.TrimSpace(req.GetCode())
	extID := strings.TrimSpace(req.GetExternalId())
	name := strings.TrimSpace(req.GetName())
	if code == "" {
		writeErrCode(w, http.StatusBadRequest, extidentity.ErrCodeInvalid.Code, extidentity.ErrorMessage(extidentity.ErrCodeInvalid))
		return
	}
	if extID == "" {
		writeErrCode(w, http.StatusForbidden, extidentity.ErrNotBound.Code, extidentity.ErrorMessage(extidentity.ErrNotBound))
		return
	}
	if name == "" {
		name = extID
	}
	if err := h.ext.host.RedeemBind(r.Context(), cred.subject.ID, code, extID, name); err != nil {
		writeExtErr(w, err)
		return
	}
	writeCtl(w, &agentrewire.CtlResponse{
		Result: &agentrewire.CtlResponse_Bind{Bind: &agentrewire.CtlBindResponse{
			State:      string(extidentity.BindStateClaimed),
			ExternalId: extID,
			Name:       name,
		}},
	})
}
