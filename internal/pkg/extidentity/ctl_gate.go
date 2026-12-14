package extidentity

import (
	"errors"
	"net/http"
	"strings"
)

// CtlGate 将桌面端 ctl_svc 与 agentred ctlproxy 的控制请求统一映射到 Policy 判定，
// 并提供一致的路由白名单、HTTP 状态码、错误文案与审批署名格式。
type CtlGate struct {
	policy *Policy
}

// NewCtlGate 创建绑定到指定 Policy 的控制网关策略适配器。
func NewCtlGate(policy *Policy) *CtlGate {
	return &CtlGate{policy: policy}
}

// Policy 返回底层策略判定器（供宿主调用 BoundPerson / Reserve）。
func (g *CtlGate) Policy() *Policy {
	if g == nil {
		return nil
	}
	return g.policy
}

var appAllowedRoutes = map[string]bool{
	"agents":        true,
	"resources":     true,
	"conversations": true,
	"conversation":  true,
	"messages":      true,
	"wait":          true,
	"tail":          true,
	"send":          true,
	"stop":          true,
	"pending":       true,
	"answer":        true,
}

var pluginAllowedRoutes = map[string]bool{
	"resources": true,
	"send":      true,
	"stop":      true,
	"pending":   true,
	"answer":    true,
}

// AllowRoute 按主体类型检查控制路由白名单（不含 /ctl/v1/ 前缀）。
// 路由白名单只是第一道门：resources / send / pending / answer / stop 仍须通过对应的细粒度方法。
func (g *CtlGate) AllowRoute(kind SubjectKind, route string) error {
	switch kind {
	case KindApp:
		if route == "answer-permission" {
			return ErrApprovalForbidden
		}
		if appAllowedRoutes[route] {
			return nil
		}
		return ErrNotAllowed
	case KindPlugin:
		if pluginAllowedRoutes[route] {
			return nil
		}
		return ErrNotAllowed
	default:
		return ErrNotAllowed
	}
}

// AllowBind 校验专用身份是否允许兑换绑定码（仅插件允许）。
func (g *CtlGate) AllowBind(sub Subject) error {
	if !sub.Valid() || sub.Kind != KindPlugin {
		return ErrNotAllowed
	}
	return nil
}

// AllowResourceList 校验专用身份是否允许列出指定资源。
func (g *CtlGate) AllowResourceList(sub Subject, resource string) error {
	if g == nil || g.policy == nil {
		return ErrNotAllowed
	}
	return g.policy.AllowList(sub, resource)
}

// SendOptions 是一次 send 里会改会话设置、或让会话脱离用户视线的选项。
type SendOptions struct {
	Isolated        bool // 不进侧栏的一次性会话
	ProjectID       int64
	Engine          string
	Model, CLIModel string
	Effort          string
}

// CheckSendOptions 拒绝专用身份不该带的 send 选项：会话必须让用户看得见，因此都不得开隔离
// 会话；插件能发到别人的会话，所以连模型、力度、引擎与项目也不得指定（这些设置会留在会话上）。
func (g *CtlGate) CheckSendOptions(sub Subject, o SendOptions) error {
	if o.Isolated {
		return ErrNotAllowed
	}
	if sub.Kind == KindPlugin && (o.ProjectID != 0 || o.Engine != "" || o.Model != "" || o.CLIModel != "" || o.Effort != "") {
		return ErrNotAllowed
	}
	return nil
}

// ValidateCreateInputs 在解析 agent 或等待应用首次授权前，先校验与目标 agent 无关的硬规则：
// 应用不得带 --as；应用与插件均不得修改 permissionMode；插件不得指定 device，且须已绑定并开启开新会话。
func (g *CtlGate) ValidateCreateInputs(sub Subject, as, permissionMode, device string) error {
	if !sub.Valid() || g == nil || g.policy == nil || g.policy.grants == nil {
		return ErrNotAllowed
	}
	if strings.TrimSpace(permissionMode) != "" {
		return ErrNotAllowed
	}
	switch sub.Kind {
	case KindApp:
		if strings.TrimSpace(as) != "" {
			return ErrNotAllowed
		}
		return nil
	case KindPlugin:
		if strings.TrimSpace(device) != "" {
			return ErrNotAllowed
		}
		grant, ok := g.policy.grants.Plugin(sub.ID)
		if !ok || !grant.Enabled {
			return ErrNotAllowed
		}
		if _, bound := findBoundPerson(grant.People, as); !bound {
			return ErrNotBound
		}
		if !grant.CanCreate {
			return ErrNotAllowed
		}
		return nil
	default:
		return ErrNotAllowed
	}
}

// CheckCreate 校验专用身份是否允许使用指定 agent 开启新会话。
func (g *CtlGate) CheckCreate(sub Subject, agentSyncID, as, permissionMode, device string) error {
	if err := g.ValidateCreateInputs(sub, as, permissionMode, device); err != nil {
		return err
	}
	return g.policy.AllowCreate(sub, agentSyncID, as)
}

// CheckContinue 校验专用身份是否允许继续已有会话（不得覆盖 permissionMode）。
func (g *CtlGate) CheckContinue(sub Subject, conversationID, as, permissionMode string) error {
	if g == nil || g.policy == nil {
		return ErrNotAllowed
	}
	if strings.TrimSpace(permissionMode) != "" {
		return ErrNotAllowed
	}
	return g.policy.AllowSession(sub, conversationID, as, OpSend)
}

// CheckSession 校验专用身份是否允许对已有会话执行指定操作。
func (g *CtlGate) CheckSession(sub Subject, conversationID, as string, op SessionOp) error {
	if g == nil || g.policy == nil {
		return ErrNotAllowed
	}
	return g.policy.AllowSession(sub, conversationID, as, op)
}

// CheckPendingAll 校验专用身份是否允许不指定会话地列出待处理项（宿主须再按归属/已通知过滤结果）。
func (g *CtlGate) CheckPendingAll(sub Subject, as string) error {
	if !sub.Valid() || g == nil || g.policy == nil || g.policy.grants == nil {
		return ErrNotAllowed
	}
	switch sub.Kind {
	case KindApp:
		if strings.TrimSpace(as) != "" {
			return ErrNotAllowed
		}
		grant, ok := g.policy.grants.App(sub.ID)
		if !ok || !grant.Enabled {
			return ErrNotGranted
		}
		return nil
	case KindPlugin:
		grant, ok := g.policy.grants.Plugin(sub.ID)
		if !ok || !grant.Enabled {
			return ErrNotAllowed
		}
		if _, bound := findBoundPerson(grant.People, as); !bound {
			return ErrNotBound
		}
		if !grant.CanReply && !grant.CanApprove {
			return ErrNotAllowed
		}
		return nil
	default:
		return ErrNotAllowed
	}
}

// CheckAnswer 校验专用身份回答一条待处理项（提问或审批）；审批禁止应用且插件仅限 once / deny。
func (g *CtlGate) CheckAnswer(sub Subject, conversationID, as string, isApproval bool, decision ApprovalDecision) error {
	if g == nil || g.policy == nil {
		return ErrNotAllowed
	}
	if !isApproval {
		return g.policy.AllowSession(sub, conversationID, as, OpAnswerQuestion)
	}
	if err := g.policy.AllowSession(sub, conversationID, as, OpApprove); err != nil {
		return err
	}
	return g.policy.AllowApprovalDecision(sub, decision)
}

// HTTPStatus 将专用身份领域错误映射为控制网关的 HTTP 状态码。
func HTTPStatus(err error) int {
	switch {
	case errors.Is(err, ErrBusy):
		return http.StatusTooManyRequests
	case errors.Is(err, ErrCodeInvalid):
		return http.StatusBadRequest
	case errors.Is(err, ErrCodeExpired):
		return http.StatusGone
	case errors.Is(err, ErrNotBound),
		errors.Is(err, ErrNotGranted),
		errors.Is(err, ErrAgentNotAllowed),
		errors.Is(err, ErrNotAllowed),
		errors.Is(err, ErrNotYourSession),
		errors.Is(err, ErrApprovalForbidden):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

// ErrorMessage 返回面向调用方的稳定、可区分错误文案，不含令牌、验证码或外部账号。
func ErrorMessage(err error) string {
	switch {
	case errors.Is(err, ErrNotBound):
		return "external account is not bound (pass --as <external_id> after binding)"
	case errors.Is(err, ErrNotGranted):
		return "agent access is not granted for this app"
	case errors.Is(err, ErrAgentNotAllowed):
		return "agent is not allowed for this caller"
	case errors.Is(err, ErrBusy):
		return "busy: too many concurrent sessions (max 3)"
	case errors.Is(err, ErrNotAllowed):
		return "operation not allowed for this caller"
	case errors.Is(err, ErrNotYourSession):
		return "session does not belong to caller (not allowed)"
	case errors.Is(err, ErrApprovalForbidden):
		return "approval is not allowed for this caller"
	case errors.Is(err, ErrCodeInvalid):
		return "invalid binding code"
	case errors.Is(err, ErrCodeExpired):
		return "binding code has expired"
	default:
		if err == nil {
			return ""
		}
		return err.Error()
	}
}

// FormatAnsweredBy 按 "<插件> · <人>" 格式生成审批回答者展示名。
func FormatAnsweredBy(pluginName, personName, externalID string) string {
	pluginName = strings.TrimSpace(pluginName)
	person := strings.TrimSpace(personName)
	if person == "" {
		person = strings.TrimSpace(externalID)
	}
	switch {
	case pluginName != "" && person != "":
		return pluginName + " · " + person
	case pluginName != "":
		return pluginName
	default:
		return person
	}
}
