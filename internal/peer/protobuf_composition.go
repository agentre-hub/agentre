package peer

import (
	"context"
	"errors"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/daemon/remotefs"
	"github.com/agentre-hub/agentre/internal/daemon/workspacefs"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// desktopInboundPlugins 懒委托到桌面端 plugin_svc 单例的入站插件 RPC 端口；
// 单测或未装配时返回 ErrMethodNotFound，避免构造入站注册表时反向耦合初始化顺序。
type desktopInboundPlugins struct{}

func (desktopInboundPlugins) port() wireinbound.PluginPort {
	svc := plugin_svc.Plugin()
	if svc == nil {
		return nil
	}
	return svc.InboundPluginPort()
}

func (p desktopInboundPlugins) SetSecrets(ctx context.Context, req *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error) {
	if req != nil && req.Subject != nil && req.Subject.Kind == string(extidentity.KindApp) {
		if svc := app_svc.App(); svc != nil {
			return svc.InboundSetSecrets(ctx, req)
		}
		return nil, rpcerror.ErrMethodNotFound
	}
	if inner := p.port(); inner != nil {
		return inner.SetSecrets(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) Retry(ctx context.Context, req *agentrewire.PluginRetryRequest) (*agentrewire.PluginRetryResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.Retry(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) Log(ctx context.Context, req *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.Log(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) OAuthStart(ctx context.Context, req *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.OAuthStart(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) OAuthFinish(ctx context.Context, req *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.OAuthFinish(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) BindStart(ctx context.Context, req *agentrewire.PluginBindStartRequest) (*agentrewire.PluginBindStartResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.BindStart(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) BindStatus(ctx context.Context, req *agentrewire.PluginBindStatusRequest) (*agentrewire.PluginBindStatusResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.BindStatus(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) Events(ctx context.Context, req *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.Events(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) CallTool(ctx context.Context, req *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.CallTool(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) CallOpen(ctx context.Context, req *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.CallOpen(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (p desktopInboundPlugins) Catalog(ctx context.Context, req *agentrewire.PluginCatalogRequest) (*agentrewire.PluginCatalogResponse, error) {
	if inner := p.port(); inner != nil {
		return inner.Catalog(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}

// desktopInboundApps 懒委托到桌面端 app_svc 单例的入站程序应用 RPC 端口。
type desktopInboundApps struct{}

func (desktopInboundApps) port() wireinbound.AppPort {
	svc := app_svc.App()
	if svc == nil {
		return nil
	}
	return svc.InboundAppPort()
}

// running 供端口转发打开应用映射时查应用此刻的进程、端口与访问凭据。
func (desktopInboundApps) running(appID string) (apphost.RunningApp, bool) {
	if svc := app_svc.App(); svc != nil {
		return svc.RunningApp(appID)
	}
	return apphost.RunningApp{}, false
}

func (a desktopInboundApps) List(ctx context.Context, req *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.List(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Install(ctx context.Context, req *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Install(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Control(ctx context.Context, req *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Control(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Update(ctx context.Context, req *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Update(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Log(ctx context.Context, req *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Log(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Open(ctx context.Context, req *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Open(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) AgentAnswer(ctx context.Context, req *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.AgentAnswer(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}
func (a desktopInboundApps) Sessions(ctx context.Context, req *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error) {
	if inner := a.port(); inner != nil {
		return inner.Sessions(ctx, req)
	}
	return nil, rpcerror.ErrMethodNotFound
}

// desktopSelfFacts 把 device_facts_svc 的本机那一行交给 device.facts 的 handler。装配时
// device_facts_svc 可能还没注入,所以每次调用时才取。
type desktopSelfFacts struct{}

var errSelfFactsUnavailable = errors.New("this desktop's device facts are not available")

func (desktopSelfFacts) Current(ctx context.Context) (syncwire.DeviceFactsReport, error) {
	svc := device_facts_svc.Default()
	if svc == nil {
		return syncwire.DeviceFactsReport{}, errSelfFactsUnavailable
	}
	views, err := svc.List(ctx)
	if err != nil {
		return syncwire.DeviceFactsReport{}, err
	}
	if len(views) == 0 || !views[0].IsSelf || views[0].Facts == nil {
		return syncwire.DeviceFactsReport{}, errSelfFactsUnavailable
	}
	return *views[0].Facts, nil
}

func (desktopSelfFacts) Refresh(ctx context.Context) (syncwire.DeviceFactsReport, error) {
	svc := device_facts_svc.Default()
	if svc == nil {
		return syncwire.DeviceFactsReport{}, errSelfFactsUnavailable
	}
	view, err := svc.Refresh(ctx, "")
	if err != nil {
		return syncwire.DeviceFactsReport{}, err
	}
	if view == nil || view.Facts == nil {
		return syncwire.DeviceFactsReport{}, errSelfFactsUnavailable
	}
	return *view.Facts, nil
}

// portForward 由调用方传进来而不是在这里建:声明族挂 daemon 级注册面、流族挂每条
// 连接的注册面,两边问的必须是同一张声明表、同一个闸门。各建一份不会立刻出错,但那时
// 「这个端口声明过没有」就有了两个答复处。
func productionProtobufInboundDeps(portForward *portforward.Handlers) ProtobufInboundDeps {
	adapter := func() inboundSessionAdapter { value, _ := chat_svc.Chat().(inboundSessionAdapter); return value }
	return ProtobufInboundDeps{
		// H1/决策 8:入站对端的身份从 server 已核验的凭据取,而不是它自己说的那个。
		VerifyAccountCredential: verifyInboundAccountCredential,
		// 设备页「刷新」:另一台桌面端经中继让这台电脑立即重探并上报。
		DeviceFacts: desktopSelfFacts{},
		// 答「这台机器上这个 backend 的能力矩阵是什么」;带了会话时,送达能力按那条会话答。折成线格式那一步与
		// agentred 逐字相同,已经收进 wireinbound —— 这里不再手抄一份。
		Capabilities: func(ctx context.Context, params remotewire.CapabilitiesParams) (remotewire.CapabilitiesResult, error) {
			backendType := engine_profile_entity.BackendType(params.BackendType)
			runtime := agentruntime.RuntimeFor(backendType)
			if runtime == nil {
				// 没注册的 backend 如实报错,而不是回一份空矩阵成功:空矩阵会被
				// 界面读成「这个 backend 没有权限档位」。
				return remotewire.CapabilitiesResult{}, fmt.Errorf("no runtime registered for backend type %q", params.BackendType)
			}
			result := remotewire.CapabilitiesResult{Capabilities: runtime.Capabilities()}
			if params.ConversationID == "" {
				result.Delivery = agentruntime.DeliveryProfileOf(runtime, 0)
				return result, nil
			}
			profile, err := adapter().PeerSessionDelivery(ctx, params.ConversationID, backendType)
			if err != nil {
				return remotewire.CapabilitiesResult{}, err
			}
			result.Delivery = profile
			return result, nil
		},
		// 引擎探测一族的族闸门就是「这条连接已鉴权」——— 与桌面端其余入站方法同一道。
		// agentred 那一侧 engine.* 另外要求账号已登录,那是它自己的端口说的话。
		Engine: wireinbound.EngineDeps{
			Auth:           wireinbound.RequireAuthenticated,
			Scan:           desktopEngineScan,
			Test:           newDesktopEngineTest(desktopEngineProviders{}),
			ResolveCLIPath: desktopResolveCLIPath,
		},
		CLIModelsList: handlers.NewCLIModelsHandlers().List,
		Peripheral: wireinbound.PeripheralDeps{
			Skills: handlers.NewSkillsHandlers(), RemoteFS: remotefs.NewHandlers(remotefs.Options{}),
			// WorkspaceFS 与 RemoteFS 同一形状:零配置构造,与 agentred 那一侧
			// (internal/daemon/protobuf_registry.go)供的是**同一份** handler ——
			// 「这台机器上那个工作目录里有什么」两种执行端答话逐字相同,不该有两套。
			//
			// 挂的是整族七个而不是控制台要的那两个:注册面的闸门单位就是端口
			// (端口缺席 ⇒ 整族不注册 ⇒ 调用方收到 method not found),按方法拆会
			// 给两种执行端共用的那份注册面新开一条「哪几个」的轴,而没有任何调用方
			// 在要它。多出来的五个(listDir / searchFiles / gitBranches / gitState /
			// gitChanges)全是只读的目录与 git 视图,权限上严格弱于同族的 readFile —— 后者
			// 是控制台必须要的,已经能读出正文;少挂那五个换不来任何收窄。
			WorkspaceFS:      workspacefs.NewHandlers(workspacefs.Options{}),
			TranscriptImport: newDesktopTranscriptImport(),
			ProjectSetPath:   protobufProjectSetPath, ProjectClearPath: protobufProjectClearPath,
			// 桌面端也可能是**被访问的一方**(浏览器控制台按设备指纹拨过来,或另一台
			// 桌面端经中继),所以它同样持有自己那份声明,挂的是与 agentred 逐字
			// 相同的那一份实现。
			PortForward: portForward,
			// 设备本地后端凭据:凭据只存在后端绑定的那台设备上,而这台桌面端也可能
			// 就是那台设备(控制台按指纹拨过来,设备表里 desktop 与 agentred 混在
			// 一起)。答话的依据是本机 keychain —— 与桌面端自己点这几个按钮时走的是
			// 同一份存储、同一套结果码。
			BackendCredentials: engine_profile_svc.BackendCredentials(),
			// 插件与应用入站 RPC：按次懒取 plugin_svc.Plugin() / app_svc.App()，与 desktopSelfFacts 同一模式。
			Plugins: desktopInboundPlugins{},
			Apps:    desktopInboundApps{},
		},
		ListSessions: func(ctx context.Context, params remotewire.SessionListParams) (*remotewire.SessionListResult, error) {
			return adapter().ListPeerSessions(ctx, params)
		},
		CountSessions: func(ctx context.Context) (*remotewire.SessionCountsResult, error) {
			return adapter().CountPeerSessions(ctx)
		},
		ActivityRollup: func(ctx context.Context, sinceDay, timeZone string) ([]activityrollup.Bucket, error) {
			return adapter().ActivityRollup(ctx, sinceDay, timeZone)
		},
		UsageRollup: usage_svc.Report().DailyUsage,
		AttachSession: func(ctx context.Context, params remotewire.SessionAttachParams, subscriber chat_svc.PeerSessionSubscriber) (remotewire.SessionAttachResult, error) {
			return adapter().AttachPeerSession(ctx, params, subscriber)
		},
		PullSession: func(ctx context.Context, params remotewire.SessionPullParams, subscriber chat_svc.PeerSessionSubscriber) (remotewire.SessionPullResult, error) {
			return adapter().PullPeerSession(ctx, params, subscriber)
		},
		PendingWaiters: func(ctx context.Context, params remotewire.SessionPendingWaitersParams) (remotewire.SessionPendingWaitersResult, error) {
			return adapter().PendingPeerSessionWaiters(ctx, params)
		},
		DeleteSession: func(ctx context.Context, conversationID string, peerFingerprint devicefp.Initiator) error {
			if err := requireOwnOrigin(peerFingerprint); err != nil {
				return err
			}
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if errors.Is(err, chat_svc.ErrPeerSessionNotFound) {
				// 这一端本就没有这条会话:删除的后置条件已经成立,按成功返回(与 agentred 一致)。
				return nil
			}
			if err != nil {
				return err
			}
			_, err = adapter().Delete(ctx, &chat_svc.DeleteRequest{SessionID: sessionID})
			return err
		},
		// 与 pull 同一口径:只读,不限发起端。
		ListProcesses: func(ctx context.Context, conversationID string) ([]chat_svc.SessionProcessView, error) {
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if err != nil {
				return nil, err
			}
			svc := chat_svc.SessionProcesses()
			if svc == nil {
				return nil, rpcerror.ErrMethodNotFound
			}
			response, err := svc.ListSessionProcesses(ctx, &chat_svc.ListSessionProcessesRequest{SessionID: sessionID})
			if err != nil {
				return nil, err
			}
			return response.Processes, nil
		},
		// AbortSession 停掉这一条会话正在跑的那一轮。
		//
		// **不设 requireOwnOrigin**,与同族的 run / steer / 回答提问一致:停一轮是轮内
		// 控制,谁在看这条会话谁就该停得下来。Delete 那一条要求自己是发起端,是因为
		// 它销毁数据 —— 两者不是同一类动作(agentred 那一侧同样只解析对端、不限发起端)。
		AbortSession: func(ctx context.Context, conversationID string) (int, error) {
			return adapter().StopPeerSession(ctx, conversationID)
		},
		SetModelTarget: func(ctx context.Context, conversationID string, providerKey, modelKey string) error {
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if err != nil {
				return err
			}
			_, err = adapter().SetChatSessionModelTarget(ctx, &chat_svc.SetChatSessionModelTargetRequest{SessionID: sessionID, ProviderKey: providerKey, ModelKey: modelKey})
			return err
		},
		SetSessionCLIModel: func(ctx context.Context, conversationID, mode, value string) error {
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if err != nil {
				return err
			}
			_, err = adapter().SetChatSessionCLIModel(ctx, &chat_svc.SetChatSessionCLIModelRequest{SessionID: sessionID, Mode: mode, Value: value})
			return err
		},
		SetReasoningEffort: func(ctx context.Context, conversationID string, reasoningEffort string) error {
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if err != nil {
				return err
			}
			_, err = adapter().SetChatSessionReasoningEffort(ctx, &chat_svc.SetChatSessionReasoningEffortRequest{SessionID: sessionID, ReasoningEffort: reasoningEffort})
			return err
		},
		SetPermissionMode: func(ctx context.Context, conversationID string, mode string) error {
			sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
			if err != nil {
				return err
			}
			_, err = adapter().SetPermissionMode(ctx, &chat_svc.SetPermissionModeRequest{SessionID: sessionID, Mode: mode})
			return err
		},
		RunSession: func(ctx context.Context, params remotewire.RunParams, source chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error) {
			return adapter().RunPeerSession(ctx, params, source)
		},
		SteerSession: func(ctx context.Context, params remotewire.SteerParams, source chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return adapter().EnqueuePeerSession(ctx, params, source)
		},
		CancelSteerSession: func(ctx context.Context, params remotewire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
			return adapter().CancelPeerSessionQueued(ctx, params)
		},
		ClaimQueued: func(ctx context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			return adapter().ClaimPeerSessionQueued(ctx, conversationID, req)
		},
		SubmitAnswer: func(ctx context.Context, params remotewire.SubmitAnswerParams) (chat_svc.PeerSessionControlResult, error) {
			return adapter().AnswerPeerUserQuestion(ctx, params)
		},
		SubmitToolPermission: func(ctx context.Context, params remotewire.SubmitToolPermissionParams) (chat_svc.PeerSessionControlResult, error) {
			return adapter().AnswerPeerToolPermission(ctx, params)
		},
		AnswerToolApproval: answerToolApproval,
	}
}

// answerToolApproval 把控制台的作答交给本机 UI 批准时走的**同一个入口**
// (chat_svc.Chat().AnswerToolApproval,Wails 的 AnswerToolApproval 绑定调的就是它),
// 唤醒的因此是同一个挂起的写工具调用 —— 不另起一套审批存储。
//
// 不设 requireOwnOrigin,与同族的回答提问 / 工具授权一致:答审批是轮内控制,谁在看
// 这条会话谁就答得了。
func answerToolApproval(ctx context.Context, conversationID, requestID string, decision agenttool.Decision) error {
	sessionID, err := chat_svc.ResolvePeerConversation(ctx, conversationID)
	if err != nil {
		return err
	}
	// 本机入口只有一种失败:这张卡此刻不挂起(答过、超时、那一轮已结束、从没有过)。
	// 折成两种执行端共用的那一句,控制台才读得懂;原因留在日志里。
	if err := chat_svc.Chat().AnswerToolApproval(ctx, sessionID, requestID, decision); err != nil {
		logger.Ctx(ctx).Warn("peer.answerToolApproval: no pending approval",
			zap.Int64("sessionId", sessionID), zap.String("requestId", requestID), zap.Error(err))
		return wireinbound.NoPendingToolApprovalError(requestID)
	}
	return nil
}

func protobufProjectSetPath(ctx context.Context, request *agentrewire.ProjectSetLocalPathRequest) (*agentrewire.ProjectLocalPathResponse, error) {
	if request.ProjectSyncId == "" {
		return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "project sync id required"}
	}
	id, err := localProjectID(ctx, request.ProjectSyncId)
	if err != nil {
		return nil, wireinbound.ConvertError(err)
	}
	value, err := project_svc.Default().SetLocalPath(ctx, id, request.Path)
	if err != nil {
		return nil, wireinbound.ConvertError(projectPathError(err))
	}
	reportLocalPaths(ctx)
	return &agentrewire.ProjectLocalPathResponse{Path: value.Path, Configured: !value.LocalPathMissing}, nil
}

func protobufProjectClearPath(ctx context.Context, request *agentrewire.ProjectClearLocalPathRequest) (*agentrewire.ProjectLocalPathResponse, error) {
	if request.ProjectSyncId == "" {
		return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "project sync id required"}
	}
	id, err := localProjectID(ctx, request.ProjectSyncId)
	if err != nil {
		return nil, wireinbound.ConvertError(err)
	}
	value, err := project_svc.Default().ClearLocalPath(ctx, id)
	if err != nil {
		return nil, wireinbound.ConvertError(projectPathError(err))
	}
	reportLocalPaths(ctx)
	return &agentrewire.ProjectLocalPathResponse{Path: value.Path, Configured: !value.LocalPathMissing}, nil
}
