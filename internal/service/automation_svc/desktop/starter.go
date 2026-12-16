package desktop

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

var (
	// startDispatchedSession 是 chat_svc 那件事本身：按派发规则开一个新会话并起一轮。
	startDispatchedSession = chat_svc.StartDispatchedSession
	// chatDispatchGateways 取控制 API 那两个窄端口（同一个 chat_svc 单例）。
	chatDispatchGateways = func() (chat_svc.CtlConversationGateway, chat_svc.HeadlessRunnerGateway) {
		return chat_svc.CtlConversationSvcGateway(), chat_svc.HeadlessRunnerSvcGateway()
	}
	// agentNameOf 取 agent 的名字（只用于给用户看的派发失败原因）。
	agentNameOf = func(ctx context.Context, agentID int64) (string, error) {
		a, err := agent_repo.Agent().Find(ctx, agentID)
		if err != nil || a == nil {
			return "", err
		}
		return a.Name, nil
	}
)

// SessionStarter 是 automation_svc.SessionStarter 的桌面端实现：把一次触发的执行归属换成
// chat_svc 的「按派发规则开新会话并起一轮」，交回会话身份与这一轮的相位通道。
//
// 开出来的会话是普通对话会话（侧栏可见、可停止），与 agrctl send 开出的会话同形。
type SessionStarter struct{}

// Start 见 automation_svc.SessionStarter。交回的错误就是给用户看的派发失败原因。
func (SessionStarter) Start(ctx context.Context, req automation_svc.StartRequest) (*automation_svc.StartedSession, error) {
	conv, runner := chatDispatchGateways()
	if conv == nil || runner == nil {
		return nil, errors.New("chat service is not ready")
	}
	name, err := agentNameOf(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	if name == "" {
		// agent 被删了：派发失败，原因可读（不是一句「未知错误」）。
		return nil, i18n.NewError(ctx, code.AutomationAgentNotFound)
	}
	started, err := startDispatchedSession(ctx, conv, runner, &chat_svc.DispatchedSessionRequest{
		Purpose:         chat_svc.SessionPurposeUserChat,
		AgentID:         req.AgentID,
		AgentName:       name,
		ProjectID:       req.ProjectID,
		EngineProfileID: req.EngineProfileID,
		Device:          req.DeviceFingerprint,
		Title:           req.Title,
		Text:            req.Prompt,
		Overrides:       overridesOf(req),
		Follow:          true,
	})
	if err != nil {
		// 运行记录里的原因给用户看：换成按界面语言渲染的那句（不含命令行写法与设备指纹）。
		return nil, chat_svc.DispatchFailure(ctx, err)
	}
	out := &automation_svc.StartedSession{
		SessionID:         started.SessionID,
		ConversationID:    started.Conversation.ConversationID,
		Title:             cmp.Or(started.Conversation.Title, req.Title),
		DeviceFingerprint: started.Device,
		DeviceName:        sessionDeviceName(started),
	}
	// 跟随不能挂在这通调用的 ctx 上：手动触发的 ctx 是那次 Wails 调用的，调用返回就取消了，
	// 而这一轮还要跑很久。通道在终态之后关闭，跟随方一直读到它为止。
	out.Outcome = followTurn(context.WithoutCancel(ctx), started.SessionID, started.Turn, started.CancelObserve)
	return out, nil
}

// sessionDeviceName 去掉 agrctl 专用的英文占位（"this desktop" / "undecided"）：
// 它们只给 CLI 展示，不能写进运行记录让中文界面显示英文；留空交由前端按当前语言显示本机。
func sessionDeviceName(started *chat_svc.DispatchedSession) string {
	for _, candidate := range []string{started.DeviceName, started.Conversation.Device} {
		name := strings.TrimSpace(candidate)
		if name == "" || name == chat_svc.CtlLocalDevice || name == chat_svc.CtlDeviceUndecided {
			continue
		}
		return name
	}
	return ""
}

// overridesOf 把自动化选定的模型与权限模式换成会话覆盖（与 agrctl --model / --permission-mode
// 同一组字段、同一条校验）。供应商是模型的归属：没选供应商时模型无处可放，按「跟随引擎配置」。
func overridesOf(req automation_svc.StartRequest) chat_svc.CtlOverrides {
	o := chat_svc.CtlOverrides{PermissionMode: strings.TrimSpace(req.PermissionMode)}
	if provider := strings.TrimSpace(req.LLMProviderKey); provider != "" {
		o.Model = provider
		if model := strings.TrimSpace(req.LLMModelKey); model != "" {
			o.Model = provider + "/" + model
		}
	}
	return o
}
