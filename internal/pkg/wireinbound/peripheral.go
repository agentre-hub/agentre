package wireinbound

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	runtimewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/remotefs/wire"
	importwire "github.com/agentre-hub/agentre/internal/pkg/transcriptimport/wire"
	workspacewire "github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func ConvertError(err error) error {
	if err == nil {
		return nil
	}
	var protobufErr *protorpc.Error
	if errors.As(err, &protobufErr) {
		return protobufErr
	}
	return &protorpc.Error{Code: protorpc.CodeInternal, Message: err.Error()}
}

func RegisterPeripheralMethods(registry *protorpc.Registry, deps PeripheralDeps) {
	registerOptionalProtobufPeripheralMethods(registry, deps)
	registerProtobufSkills(registry, deps.Skills)
	registerProtobufRemoteFS(registry, deps.RemoteFS)
	registerProtobufWorkspaceFS(registry, deps.WorkspaceFS)
	registerProtobufTranscriptImport(registry, deps.TranscriptImport)
	registerProtobufPortForward(registry, deps.PortForward)
	registerProtobufBackendCredentials(registry, deps.BackendCredentials)
	registerProtobufPlugins(registry, deps.Plugins)
	registerProtobufApps(registry, deps.Apps)
}

// methodNotSupported 是执行端未装配某项可选能力（如端口为 nil）时的统一应答。
func methodNotSupported[Req any, Resp any](_ context.Context, _ Req) (Resp, error) {
	var zero Resp
	return zero, &protorpc.Error{Code: protorpc.CodeMethodNotFound, Message: "method not found"}
}

// RequireAuthenticatedExecutor 要求对端不仅已鉴权，而且身份必须是执行端：
// 同账号桌面端("desktop")、同账号 agentred("agentred")，或局域网直连配对的
// 桌面端(Kind 为空)。浏览器控制台("relay_client")与服务端镜像("server_mirror")
// 等非执行端调用方一律以 CodeScopeDenied 拒绝。
func RequireAuthenticatedExecutor(ctx context.Context) error {
	if err := RequireAuthenticated(ctx); err != nil {
		return err
	}
	kind := protorpc.ConnFromContext(ctx).Auth().Kind
	switch kind {
	case "", "desktop", "agentred":
		return nil
	default:
		return &protorpc.Error{Code: rpcerror.CodeScopeDenied, Message: "only executor peers may call this method"}
	}
}

func AuthenticatedExecutor[Req any, Resp any](handler func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	return func(ctx context.Context, request Req) (Resp, error) {
		var zero Resp
		if err := RequireAuthenticatedExecutor(ctx); err != nil {
			return zero, err
		}
		return handler(ctx, request)
	}
}

func optionalConverted[Req any, Resp any](port func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	if port == nil {
		return methodNotSupported[Req, Resp]
	}
	return converted(port)
}

// registerProtobufPlugins 挂上全部 11 个 PLUGIN_* 方法。
// 端口为 nil 时同样注册，在鉴权闸门之后统一答 method not found，使不带插件宿主的
// 执行端行为明确且不会暴露未鉴权状态。
func registerProtobufPlugins(registry *protorpc.Registry, plugins PluginPort) {
	var (
		setSecrets  func(context.Context, *agentrewire.PluginSetSecretsRequest) (*agentrewire.PluginSetSecretsResponse, error)
		retry       func(context.Context, *agentrewire.PluginRetryRequest) (*agentrewire.PluginRetryResponse, error)
		logFn       func(context.Context, *agentrewire.PluginLogRequest) (*agentrewire.PluginLogResponse, error)
		oauthStart  func(context.Context, *agentrewire.PluginOAuthStartRequest) (*agentrewire.PluginOAuthStartResponse, error)
		oauthFinish func(context.Context, *agentrewire.PluginOAuthFinishRequest) (*agentrewire.PluginOAuthFinishResponse, error)
		bindStart   func(context.Context, *agentrewire.PluginBindStartRequest) (*agentrewire.PluginBindStartResponse, error)
		bindStatus  func(context.Context, *agentrewire.PluginBindStatusRequest) (*agentrewire.PluginBindStatusResponse, error)
		events      func(context.Context, *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error)
		callTool    func(context.Context, *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error)
		callOpen    func(context.Context, *agentrewire.PluginCallOpenRequest) (*agentrewire.PluginCallOpenResponse, error)
		catalog     func(context.Context, *agentrewire.PluginCatalogRequest) (*agentrewire.PluginCatalogResponse, error)
	)
	if plugins != nil {
		setSecrets = plugins.SetSecrets
		retry = plugins.Retry
		logFn = plugins.Log
		oauthStart = plugins.OAuthStart
		oauthFinish = plugins.OAuthFinish
		bindStart = plugins.BindStart
		bindStatus = plugins.BindStatus
		events = plugins.Events
		callTool = plugins.CallTool
		callOpen = plugins.CallOpen
		catalog = plugins.Catalog
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS),
		func() *agentrewire.PluginSetSecretsRequest { return &agentrewire.PluginSetSecretsRequest{} },
		Authenticated(optionalConverted(setSecrets)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_RETRY),
		func() *agentrewire.PluginRetryRequest { return &agentrewire.PluginRetryRequest{} },
		Authenticated(optionalConverted(retry)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_LOG),
		func() *agentrewire.PluginLogRequest { return &agentrewire.PluginLogRequest{} },
		Authenticated(optionalConverted(logFn)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_START),
		func() *agentrewire.PluginOAuthStartRequest { return &agentrewire.PluginOAuthStartRequest{} },
		Authenticated(optionalConverted(oauthStart)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_FINISH),
		func() *agentrewire.PluginOAuthFinishRequest { return &agentrewire.PluginOAuthFinishRequest{} },
		Authenticated(optionalConverted(oauthFinish)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_START),
		func() *agentrewire.PluginBindStartRequest { return &agentrewire.PluginBindStartRequest{} },
		Authenticated(optionalConverted(bindStart)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_STATUS),
		func() *agentrewire.PluginBindStatusRequest { return &agentrewire.PluginBindStatusRequest{} },
		Authenticated(optionalConverted(bindStatus)))
	// PLUGIN_EVENTS 与 PLUGIN_CALL_TOOL 仅限执行端之间调用：闸门已在会话所在设备过完，
	// 浏览器控制台不得绕过闸门直接向固定设备转发工具调用或注入事件。
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_EVENTS),
		func() *agentrewire.PluginEventsRequest { return &agentrewire.PluginEventsRequest{} },
		AuthenticatedExecutor(optionalConverted(events)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL),
		func() *agentrewire.PluginCallToolRequest { return &agentrewire.PluginCallToolRequest{} },
		AuthenticatedExecutor(optionalConverted(callTool)))
	// PLUGIN_CALL_OPEN 对控制台开放；其中由执行端转给固定设备的那一种由端口按连接的身份核对。
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_OPEN),
		func() *agentrewire.PluginCallOpenRequest { return &agentrewire.PluginCallOpenRequest{} },
		Authenticated(optionalConverted(callOpen)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CATALOG),
		func() *agentrewire.PluginCatalogRequest { return &agentrewire.PluginCatalogRequest{} },
		Authenticated(optionalConverted(catalog)))
}

// registerProtobufApps 挂上全部 8 个 APP_* 方法；端口为 nil 时同样在鉴权后答 method not found。
func registerProtobufApps(registry *protorpc.Registry, apps AppPort) {
	var (
		list        func(context.Context, *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error)
		install     func(context.Context, *agentrewire.AppInstallRequest) (*agentrewire.AppInstallResponse, error)
		control     func(context.Context, *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error)
		update      func(context.Context, *agentrewire.AppUpdateRequest) (*agentrewire.AppUpdateResponse, error)
		logFn       func(context.Context, *agentrewire.AppLogRequest) (*agentrewire.AppLogResponse, error)
		openFn      func(context.Context, *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error)
		agentAnswer func(context.Context, *agentrewire.AppAgentAnswerRequest) (*agentrewire.AppAgentAnswerResponse, error)
		sessions    func(context.Context, *agentrewire.AppSessionsRequest) (*agentrewire.AppSessionsResponse, error)
	)
	if apps != nil {
		list = apps.List
		install = apps.Install
		control = apps.Control
		update = apps.Update
		logFn = apps.Log
		openFn = apps.Open
		agentAnswer = apps.AgentAnswer
		sessions = apps.Sessions
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LIST),
		func() *agentrewire.AppListRequest { return &agentrewire.AppListRequest{} },
		Authenticated(optionalConverted(list)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL),
		func() *agentrewire.AppInstallRequest { return &agentrewire.AppInstallRequest{} },
		Authenticated(optionalConverted(install)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_CONTROL),
		func() *agentrewire.AppControlRequest { return &agentrewire.AppControlRequest{} },
		Authenticated(optionalConverted(control)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_UPDATE),
		func() *agentrewire.AppUpdateRequest { return &agentrewire.AppUpdateRequest{} },
		Authenticated(optionalConverted(update)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LOG),
		func() *agentrewire.AppLogRequest { return &agentrewire.AppLogRequest{} },
		Authenticated(optionalConverted(logFn)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_OPEN),
		func() *agentrewire.AppOpenRequest { return &agentrewire.AppOpenRequest{} },
		Authenticated(optionalConverted(openFn)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_AGENT_ANSWER),
		func() *agentrewire.AppAgentAnswerRequest { return &agentrewire.AppAgentAnswerRequest{} },
		Authenticated(optionalConverted(agentAnswer)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_APP_SESSIONS),
		func() *agentrewire.AppSessionsRequest { return &agentrewire.AppSessionsRequest{} },
		Authenticated(optionalConverted(sessions)))
}

// registerProtobufBackendCredentials 把设备本地后端凭据一族挂上。端口缺席就不注册。
func registerProtobufBackendCredentials(registry *protorpc.Registry, credentials BackendCredentialPort) {
	if credentials == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_BACKEND_CREDENTIAL_STATUS),
		func() *agentrewire.BackendCredentialStatusRequest {
			return &agentrewire.BackendCredentialStatusRequest{}
		},
		Authenticated(converted(credentials.Status)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_OPENCLAW_TOKEN_SET),
		func() *agentrewire.OpenClawTokenSetRequest { return &agentrewire.OpenClawTokenSetRequest{} },
		Authenticated(converted(credentials.SetOpenClawToken)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_HERMES_AUTH_PROVIDERS),
		func() *agentrewire.HermesAuthProvidersRequest { return &agentrewire.HermesAuthProvidersRequest{} },
		Authenticated(converted(credentials.HermesAuthProviders)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGIN),
		func() *agentrewire.HermesLoginRequest { return &agentrewire.HermesLoginRequest{} },
		Authenticated(converted(credentials.HermesLogin)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGOUT),
		func() *agentrewire.HermesLogoutRequest { return &agentrewire.HermesLogoutRequest{} },
		Authenticated(converted(credentials.HermesLogout)))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_BACKEND_CONNECTION_TEST),
		func() *agentrewire.BackendConnectionTestRequest { return &agentrewire.BackendConnectionTestRequest{} },
		Authenticated(converted(credentials.TestConnection)))
}

// converted 让端口的错误按 ConvertError 折上线:领域错误(*protorpc.Error)原样保留。
func converted[Req any, Resp any](port func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	return func(ctx context.Context, request Req) (Resp, error) {
		response, err := port(ctx, request)
		if err != nil {
			var zero Resp
			return zero, ConvertError(err)
		}
		return response, nil
	}
}

// registerProtobufPortForward 挂上 portforward.* 的**声明族**四个方法。流族
// (open/write/close/ack)不在这里:一条转发流的生命周期跟着承载它的那条连接走,
// 挂在连接级注册面上。
//
// 四个方法都在 Authenticated 里:一台机器上开着哪些端口、叫什么名字,是这台机器的
// 配置,没配对的对端不该问得出来。
//
// 端口缺席就整族不挂 —— 与另外四族同一条判据。少了这道守卫,不带这个能力的宿主会
// 挂上四个持有 nil 的 handler,进去就解空指针,对端拿到的是 -32603 internal(照着
// transcriptimport 那次的原样再来一遍),而调用方要的答复是「这台机器办不到」。
func registerProtobufPortForward(registry *protorpc.Registry, declarations PortForwardPort) {
	if declarations == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_LIST), func() *agentrewire.PortForwardListRequest {
		return &agentrewire.PortForwardListRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.PortForwardListRequest) (*agentrewire.PortForwardListResponse, error) {
		response, err := declarations.List(ctx, request)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CREATE), func() *agentrewire.PortForwardCreateRequest {
		return &agentrewire.PortForwardCreateRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.PortForwardCreateRequest) (*agentrewire.PortForwardCreateResponse, error) {
		response, err := declarations.Create(ctx, request)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_SET_ENABLED), func() *agentrewire.PortForwardSetEnabledRequest {
		return &agentrewire.PortForwardSetEnabledRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.PortForwardSetEnabledRequest) (*agentrewire.PortForwardSetEnabledResponse, error) {
		response, err := declarations.SetEnabled(ctx, request)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_DELETE), func() *agentrewire.PortForwardDeleteRequest {
		return &agentrewire.PortForwardDeleteRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.PortForwardDeleteRequest) (*agentrewire.PortForwardDeleteResponse, error) {
		response, err := declarations.Delete(ctx, request)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
}

func registerOptionalProtobufPeripheralMethods(registry *protorpc.Registry, deps PeripheralDeps) {
	if deps.MCPProxy != nil {
		protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_MCP_PROXY), func() *agentrewire.MCPProxyRequest { return &agentrewire.MCPProxyRequest{} }, Authenticated(deps.MCPProxy))
	}
	if deps.ProjectSetPath != nil {
		protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PROJECT_SET_LOCAL_PATH), func() *agentrewire.ProjectSetLocalPathRequest { return &agentrewire.ProjectSetLocalPathRequest{} }, Authenticated(deps.ProjectSetPath))
	}
	if deps.ProjectClearPath != nil {
		protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PROJECT_CLEAR_LOCAL_PATH), func() *agentrewire.ProjectClearLocalPathRequest { return &agentrewire.ProjectClearLocalPathRequest{} }, Authenticated(deps.ProjectClearPath))
	}
}

// RequireAuthenticated 是这道闸门本身。它单独露出来,是因为会话族的闸门必须是**端口**
// (两种执行端的拒绝语在线上不是同一句:agentred 答大写 "Unauthorized",桌面端答小写
// "unauthorized"),而桌面端那一份用的正是这里这一句 —— 不该再抄一遍。
func RequireAuthenticated(ctx context.Context) error {
	conn := protorpc.ConnFromContext(ctx)
	if conn == nil || !conn.Auth().Authenticated {
		return &protorpc.Error{Code: -32001, Message: "unauthorized"}
	}
	return nil
}

func Authenticated[Req any, Resp any](handler func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	return func(ctx context.Context, request Req) (Resp, error) {
		var zero Resp
		if err := RequireAuthenticated(ctx); err != nil {
			return zero, err
		}
		return handler(ctx, request)
	}
}

// registerProtobufSkills 把 skills.* 两个方法一起挂上。
//
// 两种执行端共用这一处注册(agentred 经 daemon、桌面端经 peer),所以「浏览器 / 另一台
// 桌面端连过来时对面认不认识这个方法」不取决于对面是哪一种 —— 调用方不必先猜。
func registerProtobufSkills(registry *protorpc.Registry, skillHandlers SkillsPort) {
	if skillHandlers == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_COMMANDS), func() *agentrewire.SkillCommandsRequest { return &agentrewire.SkillCommandsRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.SkillCommandsRequest) (*agentrewire.SkillCommandsResponse, error) {
		if request.BackendType == "" {
			return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "backend type required"}
		}
		authorized := make([]runtimewire.SkillAuthorization, 0, len(request.Authorized))
		for _, item := range request.Authorized {
			authorized = append(authorized, runtimewire.SkillAuthorization{ID: item.GetId(), Enabled: item.GetEnabled()})
		}
		result, err := skillHandlers.Commands(ctx, runtimewire.SkillCommandsParams{
			BackendType: request.GetBackendType(),
			Authorized:  authorized,
			CLIPath:     request.GetCliPath(),
			Cwd:         request.GetCwd(),
		})
		if err != nil {
			return nil, ConvertError(err)
		}
		return protowire.SkillCommandsResponseToProto(result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_CATALOG), func() *agentrewire.SkillCatalogRequest { return &agentrewire.SkillCatalogRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.SkillCatalogRequest) (*agentrewire.SkillCatalogResponse, error) {
		if request.GetBackendType() == "" {
			return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "backend type required"}
		}
		response, err := skillHandlers.Catalog(ctx, request)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
}

func registerProtobufRemoteFS(registry *protorpc.Registry, fs RemoteFSPort) {
	if fs == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_LIST_DIR), func() *agentrewire.RemoteFsListDirRequest { return &agentrewire.RemoteFsListDirRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.RemoteFsListDirRequest) (*agentrewire.RemoteFsListDirResponse, error) {
		result, err := fs.ListDir(ctx, remotewire.ListDirReq{Path: request.Path})
		if err != nil {
			return nil, remoteFSError(err)
		}
		return protowire.RemoteFsListResponseToProto(*result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_MKDIR), func() *agentrewire.RemoteFsMkdirRequest { return &agentrewire.RemoteFsMkdirRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.RemoteFsMkdirRequest) (*agentrewire.RemoteFsMkdirResponse, error) {
		result, err := fs.Mkdir(ctx, remotewire.MkdirReq{Parent: request.Parent, Name: request.Name})
		if err != nil {
			return nil, remoteFSError(err)
		}
		return &agentrewire.RemoteFsMkdirResponse{Path: result.Path}, nil
	}))
}

func remoteFSError(err error) error {
	if mapped := remotewire.ToRPCError(err); mapped != nil {
		return ConvertError(mapped)
	}
	return ConvertError(err)
}

func workspaceFSError(err error) error {
	if mapped := workspacewire.ToRPCError(err); mapped != nil {
		return ConvertError(mapped)
	}
	return ConvertError(err)
}

func registerProtobufWorkspaceFS(registry *protorpc.Registry, fs WorkspaceFSPort) {
	if fs == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR), func() *agentrewire.WorkspaceFsListDirRequest { return &agentrewire.WorkspaceFsListDirRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsListDirRequest) (*agentrewire.WorkspaceFsListDirResponse, error) {
		result, err := fs.ListDir(ctx, workspacewire.ListDirReq{Root: request.Root, RelPath: request.RelPath, IncludeIgnored: request.IncludeIgnored})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		response := &agentrewire.WorkspaceFsListDirResponse{Path: result.Path, Truncated: result.Truncated}
		for _, entry := range result.Entries {
			response.Entries = append(response.Entries, &agentrewire.WorkspaceFsEntry{Name: entry.Name, IsDir: entry.IsDir, Size: entry.Size, ModTime: entry.ModTime, Symlink: entry.Symlink, GitIgnored: entry.GitIgnored})
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_CHANGES), func() *agentrewire.WorkspaceFsGitChangesRequest { return &agentrewire.WorkspaceFsGitChangesRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitChangesRequest) (*agentrewire.WorkspaceFsGitChangesResponse, error) {
		result, err := fs.GitChanges(ctx, workspacewire.GitChangesReq{Root: request.Root, Scope: request.Scope, BaseRef: request.BaseRef})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return protowire.WorkspaceGitChangesResponseToProto(*result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_BRANCHES), func() *agentrewire.WorkspaceFsGitBranchesRequest { return &agentrewire.WorkspaceFsGitBranchesRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitBranchesRequest) (*agentrewire.WorkspaceFsGitBranchesResponse, error) {
		result, err := fs.GitBranches(ctx, workspacewire.GitBranchesReq{Root: request.Root})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		response := &agentrewire.WorkspaceFsGitBranchesResponse{NotARepo: result.NotARepo, CurrentBranch: result.CurrentBranch, DefaultBaseline: result.DefaultBaseline}
		for _, branch := range result.Branches {
			response.Branches = append(response.Branches, &agentrewire.WorkspaceFsBranch{Name: branch.Name, Remote: branch.Remote})
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE), func() *agentrewire.WorkspaceFsReadFileRequest { return &agentrewire.WorkspaceFsReadFileRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsReadFileRequest) (*agentrewire.WorkspaceFsReadFileResponse, error) {
		result, err := fs.ReadFile(ctx, workspacewire.ReadFileReq{Root: request.Root, RelPath: request.RelPath})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		response, err := protowire.WorkspaceReadFileResponseToProto(*result)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_CONTENT), func() *agentrewire.WorkspaceFsGitFileContentRequest {
		return &agentrewire.WorkspaceFsGitFileContentRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitFileContentRequest) (*agentrewire.WorkspaceFsGitFileContentResponse, error) {
		result, err := fs.GitFileContent(ctx, workspacewire.GitFileContentReq{Root: request.Root, RelPath: request.RelPath})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return &agentrewire.WorkspaceFsGitFileContentResponse{Content: []byte(result.Content), NotARepo: result.NotARepo, HasHead: result.HasHead}, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES), func() *agentrewire.WorkspaceFsSearchFilesRequest { return &agentrewire.WorkspaceFsSearchFilesRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsSearchFilesRequest) (*agentrewire.WorkspaceFsSearchFilesResponse, error) {
		result, err := fs.SearchFiles(ctx, workspacewire.SearchFilesReq{Root: request.Root, Query: request.Query, IncludeIgnored: request.IncludeIgnored})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		response := &agentrewire.WorkspaceFsSearchFilesResponse{Truncated: result.Truncated}
		for _, hit := range result.Hits {
			response.Hits = append(response.Hits, &agentrewire.WorkspaceFsSearchHit{Path: hit.Path, IsDir: hit.IsDir})
		}
		return response, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_STATE), func() *agentrewire.WorkspaceFsGitStateRequest { return &agentrewire.WorkspaceFsGitStateRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitStateRequest) (*agentrewire.WorkspaceFsGitStateResponse, error) {
		result, err := fs.GitState(ctx, workspacewire.GitStateReq{Root: request.Root})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return protowire.WorkspaceGitStateResponseToProto(*result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_STAT), func() *agentrewire.WorkspaceFsStatRequest { return &agentrewire.WorkspaceFsStatRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsStatRequest) (*agentrewire.WorkspaceFsStatResponse, error) {
		result, err := fs.Stat(ctx, workspacewire.StatReq{Root: request.Root, RelPaths: request.RelPaths})
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return &agentrewire.WorkspaceFsStatResponse{Exists: result.Exists, RelPath: result.RelPath, IsDir: result.IsDir}, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS), func() *agentrewire.WorkspaceFsGitHeadsRequest { return &agentrewire.WorkspaceFsGitHeadsRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
		resp, err := fs.GitHeads(ctx, request)
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return resp, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE), func() *agentrewire.WorkspaceFsGitRangeRequest { return &agentrewire.WorkspaceFsGitRangeRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
		resp, err := fs.GitRange(ctx, request)
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return resp, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT), func() *agentrewire.WorkspaceFsGitFileAtRequest { return &agentrewire.WorkspaceFsGitFileAtRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
		resp, err := fs.GitFileAt(ctx, request)
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return resp, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE), func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} }, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
		resp, err := fs.GitMerge(ctx, request)
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return resp, nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_SYNC_REMOTE), func() *agentrewire.WorkspaceFsGitSyncRemoteRequest {
		return &agentrewire.WorkspaceFsGitSyncRemoteRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.WorkspaceFsGitSyncRemoteRequest) (*agentrewire.WorkspaceFsGitSyncRemoteResponse, error) {
		resp, err := fs.GitSyncRemote(ctx, request)
		if err != nil {
			return nil, workspaceFSError(err)
		}
		return resp, nil
	}))
}

func transcriptImportError(err error) error {
	if mapped := importwire.ToRPCError(err); mapped != nil {
		return ConvertError(mapped)
	}
	return ConvertError(err)
}

// registerProtobufTranscriptImport 挂上 transcriptimport.* 方法族。四个方法都在
// Authenticated 里:磁盘上的转录是会话正文,没配对的对端不该问得出来。
//
// 端口缺席就整族不挂 —— 与另外三族同一条判据。少了这道闸门,不带这个端口的宿主会
// 照样注册四个方法,handler 手里是个 nil,进去就在 h.sources() 上解空指针,对端拿到
// -32603 internal(execute 那条更甚,它是这族唯一写库的)。缺席与"办不到"必须是同一句话:
// method not found。
func registerProtobufTranscriptImport(registry *protorpc.Registry, handlers TranscriptImportPort) {
	if handlers == nil {
		return
	}
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_SCAN), func() *agentrewire.TranscriptImportScanRequest {
		return &agentrewire.TranscriptImportScanRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.TranscriptImportScanRequest) (*agentrewire.TranscriptImportScanResponse, error) {
		result, err := handlers.Scan(ctx, protowire.TranscriptScanParamsFromProto(request))
		if err != nil {
			return nil, transcriptImportError(err)
		}
		return protowire.TranscriptScanResultToProto(*result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_OPEN), func() *agentrewire.TranscriptImportOpenRequest {
		return &agentrewire.TranscriptImportOpenRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.TranscriptImportOpenRequest) (*agentrewire.TranscriptImportOpenResponse, error) {
		result, err := handlers.Open(ctx, protowire.TranscriptOpenParamsFromProto(request))
		if err != nil {
			return nil, transcriptImportError(err)
		}
		return protowire.TranscriptOpenResultToProto(*result), nil
	}))
	// execute 与前三个只读方法同在 Authenticated 里,但它是这一族唯一写库的:
	// 归属由 handler 自己按调用连接的对端解(点名 origin 是账号级能力)。
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_EXECUTE), func() *agentrewire.TranscriptImportExecuteRequest {
		return &agentrewire.TranscriptImportExecuteRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.TranscriptImportExecuteRequest) (*agentrewire.TranscriptImportExecuteResponse, error) {
		result, err := handlers.Execute(ctx, protowire.TranscriptExecuteParamsFromProto(request))
		if err != nil {
			return nil, transcriptImportError(err)
		}
		return protowire.TranscriptExecuteResultToProto(*result), nil
	}))
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_TURNS), func() *agentrewire.TranscriptImportTurnsRequest {
		return &agentrewire.TranscriptImportTurnsRequest{}
	}, Authenticated(func(ctx context.Context, request *agentrewire.TranscriptImportTurnsRequest) (*agentrewire.TranscriptImportTurnsResponse, error) {
		result, err := handlers.Turns(ctx, protowire.TranscriptTurnsParamsFromProto(request))
		if err != nil {
			return nil, transcriptImportError(err)
		}
		response, err := protowire.TranscriptTurnsResultToProto(*result)
		if err != nil {
			return nil, ConvertError(err)
		}
		return response, nil
	}))
}
