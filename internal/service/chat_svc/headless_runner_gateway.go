package chat_svc

import "context"

// HeadlessRunnerGateway 是无头运行方(ctl_svc 的控制 API、subagent_svc 的子 agent 工具)对
// 本服务的窄依赖:建会话 → 起轮 →(可选)读最终文本 → 停止,外加子 agent 工具继承调用方
// 项目所需的 SessionProjectID。方法是 ctl_svc/subagent_svc 两个消费方需求的并集
// (ctl_svc 不需要 SessionProjectID,但 ChatSvc 结构性地满足这个超集接口)。
type HeadlessRunnerGateway interface {
	EnsureSession(ctx context.Context, req *EnsureSessionRequest) (*EnsureSessionResponse, error)
	Send(ctx context.Context, req *SendRequest) (*SendResponse, error)
	ObserveTurn(sessionID int64) (<-chan TurnResult, func())
	// SubscribeSessionEvents 订阅某会话的流事件(进程内扇出);ctl_svc 的 SSE 端点用它。
	SubscribeSessionEvents(sessionID int64) (<-chan ChatStreamEvent, func())
	Stop(ctx context.Context, req *StopRequest) (*StopResponse, error)
	// AnswerToolPermission 把一次工具审批决策投回正在等审批的目标 agent;
	// ctl_svc 的 /ctl/v1/answer-permission 端点用它接 agrctl acp 的 ACP 权限往返。
	AnswerToolPermission(ctx context.Context, req *AnswerToolPermissionRequest) (*AnswerToolPermissionResponse, error)
	FinalAssistantText(ctx context.Context, messageID int64) (string, error)
	// SessionProjectID 返回某会话所属的 project id(0=未挂项目);子 agent 工具用它继承调用方项目/cwd。
	SessionProjectID(ctx context.Context, sessionID int64) (int64, error)
}

// headlessRunner 是交给无头运行方的实现:它们起的轮没有界面在看 —— 界面只能从会话级旁路拿到
// 这一轮(见 SendRequest.EmitTurnStartedBypass)。这件事由端口决定,不看调用方怎么填。
type headlessRunner struct{ ChatSvc }

func (r headlessRunner) Send(ctx context.Context, req *SendRequest) (*SendResponse, error) {
	if req != nil {
		out := *req
		out.EmitTurnStartedBypass = true
		req = &out
	}
	return r.ChatSvc.Send(ctx, req)
}

// HeadlessRunnerSvcGateway 生产用无头运行端口实现(供 ctl_svc / subagent_svc bootstrap
// 接线),取的是当前单例。
//
// 调用方必须把接线放在 RegisterChat 之后(app.go registerChatService):在那之前 Chat() 为
// nil,交回的端口也是 nil。
func HeadlessRunnerSvcGateway() HeadlessRunnerGateway {
	chat := Chat()
	if chat == nil {
		return nil
	}
	return headlessRunner{ChatSvc: chat}
}
