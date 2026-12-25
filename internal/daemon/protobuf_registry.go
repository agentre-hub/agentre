package daemon

import (
	"context"
	"errors"
	goruntime "runtime"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/notifier"
	"github.com/agentre-hub/agentre/internal/daemon/remotefs"
	"github.com/agentre-hub/agentre/internal/daemon/transcriptimport"
	"github.com/agentre-hub/agentre/internal/daemon/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/ccoauth"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func protobufError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return &protorpc.Error{Code: int32(rpcErr.Code), Message: rpcErr.Message, Details: rpcErr.Details}
	}
	return &protorpc.Error{Code: protorpc.CodeInternal, Message: err.Error()}
}

// requireProtocolVersion gates every handshake on the caller's advertised wire
// protocol version before any credential is looked at.
//
// It runs first on purpose: a version-skewed peer that fails on "device
// fingerprint required" or "unauthorized" sends the operator after credentials
// when the real problem is that the two sides run different versions.
func requireProtocolVersion(ctx context.Context, peerProtocol string) error {
	reason := wireversion.Reject(peerProtocol)
	if reason == "" {
		return nil
	}
	logger.Ctx(ctx).Warn("daemon.requireProtocolVersion: rejected handshake",
		zap.String("peerProtocolVersion", peerProtocol), zap.String("daemonProtocolVersion", wireversion.Protocol))
	return &protorpc.Error{Code: rpcerror.CodeProtocolVersion, Message: reason}
}

func requireProtobufAuth(ctx context.Context) error {
	conn := protorpc.ConnFromContext(ctx)
	if conn == nil || !conn.Auth().Authenticated {
		return &protorpc.Error{Code: int32(rpcerror.ErrUnauthorized.Code), Message: rpcerror.ErrUnauthorized.Message}
	}
	return nil
}

func (d *Daemon) registerProtobufMethods() {
	// 每个方法(含之后挂到连接级 registry 上的那一半)先过这一道:个人 token 每次调用
	// 都重新核验一次凭据(自省缓存 60 秒,吊销因此 60 秒内在已建立的连接上生效),再按
	// auth.methodScopes 那张表判范围;其它身份原样放行。表只有那一处。
	scopeGuard := auth.NewMethodGuard(d.auth.VerifyAccount)
	d.protobufRegistry.SetMethodGuard(scopeGuard.Guard)
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR),
		func() *agentrewire.AuthPairRequest { return &agentrewire.AuthPairRequest{} },
		func(ctx context.Context, request *agentrewire.AuthPairRequest) (*agentrewire.AuthPairResponse, error) {
			if err := requireProtocolVersion(ctx, request.ProtocolVersion); err != nil {
				return nil, err
			}
			if request.DeviceFingerprint == "" {
				return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "device fingerprint required"}
			}
			result, err := d.auth.HandlePair(ctx, ipFromContext(ctx), auth.PairParams{
				Code: request.Code, DeviceName: request.DeviceName, DeviceFingerprint: request.DeviceFingerprint,
			})
			if err != nil {
				return nil, protobufError(err)
			}
			// 重新配对换掉了这台桌面端的设备 token:旧配对担保的、它随各轮附带的租约一并作废。
			d.leases.RevokeAttachedBy(request.DeviceFingerprint)
			if conn := protorpc.ConnFromContext(ctx); conn != nil {
				conn.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: request.DeviceFingerprint, DeviceName: request.DeviceName})
				d.conns.add(conn, notifier.NewProtobuf(conn))
			}
			return &agentrewire.AuthPairResponse{
				DeviceToken: result.DeviceToken, DaemonFingerprint: result.DaemonFingerprint,
				InstanceUuid: result.InstanceUUID, ProtocolVersion: wireversion.Protocol,
				HostRunId: turnhandover.HostRunID(),
			}, nil
		})

	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT),
		func() *agentrewire.AuthConnectRequest { return &agentrewire.AuthConnectRequest{} },
		func(ctx context.Context, request *agentrewire.AuthConnectRequest) (*agentrewire.AuthConnectResponse, error) {
			if err := requireProtocolVersion(ctx, request.ProtocolVersion); err != nil {
				return nil, err
			}
			if request.DeviceFingerprint == "" {
				return nil, &protorpc.Error{Code: protorpc.CodeInvalidParams, Message: "device fingerprint required"}
			}
			result, err := d.auth.HandleConnect(ctx, auth.ConnectParams{
				DeviceFingerprint: request.DeviceFingerprint, DeviceToken: request.DeviceToken,
				ExpectedDaemonFingerprint: request.ExpectedDaemonFingerprint,
			})
			if err != nil {
				return nil, protobufError(err)
			}
			if conn := protorpc.ConnFromContext(ctx); conn != nil {
				peer := d.state.Snapshot().PairedPeers[request.DeviceFingerprint]
				conn.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: request.DeviceFingerprint, DeviceName: peer.DeviceName})
				d.conns.add(conn, notifier.NewProtobuf(conn))
			}
			return &agentrewire.AuthConnectResponse{
				Ok: result.OK, InstanceUuid: result.InstanceUUID, ProtocolVersion: wireversion.Protocol,
				HostRunId: turnhandover.HostRunID(),
			}, nil
		})

	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(ctx context.Context, request *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			if err := requireProtocolVersion(ctx, request.ProtocolVersion); err != nil {
				return nil, err
			}
			// 对端身份不从请求体读(决策 8):HandleAccount 经 server 在线核验后交出
			// 核验结论里的对端身份,这里只是把它记进连接。
			result, err := d.auth.HandleAccount(ctx, auth.AccountParams{Credential: request.Credential})
			if err != nil {
				return nil, protobufError(err)
			}
			d.authenticateAccountConn(ctx, protorpc.AuthState{
				DeviceFingerprint: result.PeerFingerprint,
				Kind:              result.Kind,
				Scopes:            result.Scopes,
				TokenName:         result.TokenName,
			})
			if conn := protorpc.ConnFromContext(ctx); conn != nil {
				if result.Kind == auth.KindPersonalToken {
					scopeGuard.Bind(conn, request.Credential)
				} else {
					scopeGuard.Forget(conn)
				}
			}
			return protobufAuthAccountResponse(result), nil
		})

	// auth.direct(D8):出示 auth.account 下发过的本地直连凭据,不访问 server。连接得到
	// 与 auth.account 完全相同的身份,扇出与账号级操作因此无从区分两条路。
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT),
		func() *agentrewire.AuthDirectRequest { return &agentrewire.AuthDirectRequest{} },
		func(ctx context.Context, request *agentrewire.AuthDirectRequest) (*agentrewire.AuthDirectResponse, error) {
			if err := requireProtocolVersion(ctx, request.ProtocolVersion); err != nil {
				return nil, err
			}
			result, err := d.auth.HandleDirect(ctx, auth.DirectParams{Credential: request.Credential})
			if err != nil {
				return nil, protobufError(err)
			}
			d.authenticateAccountConn(ctx, protorpc.AuthState{DeviceFingerprint: result.PeerFingerprint})
			return &agentrewire.AuthDirectResponse{
				Ok: result.OK, InstanceUuid: result.InstanceUUID, PeerFingerprint: result.PeerFingerprint,
				ProtocolVersion: wireversion.Protocol, HostRunId: turnhandover.HostRunID(),
			}, nil
		})

	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_REVOKE),
		func() *agentrewire.AuthRevokeRequest { return &agentrewire.AuthRevokeRequest{} },
		func(ctx context.Context, request *agentrewire.AuthRevokeRequest) (*agentrewire.AuthRevokeResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			// 只能解除自己的配对;拒绝时配对与租约都不动。
			if self := protorpc.ConnFromContext(ctx).Auth().DeviceFingerprint; self == "" || request.DeviceFingerprint != self {
				logger.Ctx(ctx).Warn("daemon.authRevoke: refused, a device may only revoke its own pairing",
					zap.String("peerFingerprint", self), zap.String("targetFingerprint", request.DeviceFingerprint))
				return nil, protobufError(auth.ErrRevokeNotSelf)
			}
			err := d.auth.HandleRevoke(ctx, request.DeviceFingerprint)
			// 配对没了:这台桌面端随各轮附带的租约立即作废,不论此刻被哪条会话进程持着。
			// 先于错误返回:写盘失败时内存里的配对已经删了,租约不能比它活得久。
			d.leases.RevokeAttachedBy(request.DeviceFingerprint)
			if err != nil {
				return nil, protobufError(err)
			}
			return &agentrewire.AuthRevokeResponse{Ok: true}, nil
		})

	llmHandlers := handlers.NewLLMHandlers(d.state)
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_LLM_DELETE),
		func() *agentrewire.LLMDeleteRequest { return &agentrewire.LLMDeleteRequest{} },
		func(ctx context.Context, request *agentrewire.LLMDeleteRequest) (*agentrewire.LLMDeleteResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := llmHandlers.Delete(ctx, handlers.LLMDeleteParams{ProviderKey: request.ProviderKey})
			if err != nil {
				return nil, protobufError(err)
			}
			return &agentrewire.LLMDeleteResponse{Ok: result.OK}, nil
		})
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_LLM_LIST),
		func() *agentrewire.LLMListRequest { return &agentrewire.LLMListRequest{} },
		func(ctx context.Context, _ *agentrewire.LLMListRequest) (*agentrewire.LLMListResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := llmHandlers.List(ctx)
			if err != nil {
				return nil, protobufError(err)
			}
			response := &agentrewire.LLMListResponse{Providers: make([]*agentrewire.LLMProvider, 0, len(result.Providers))}
			for _, provider := range result.Providers {
				models := make([]*agentrewire.LLMModel, 0, len(provider.Models))
				for _, model := range provider.Models {
					models = append(models, &agentrewire.LLMModel{ModelKey: model.ModelKey, ModelId: model.ModelID, Name: model.Name, Enabled: model.Enabled, ContextWindow: model.ContextWindow, MaxOutput: model.MaxOutput, TextOnly: model.TextOnly})
				}
				response.Providers = append(response.Providers, &agentrewire.LLMProvider{ProviderKey: provider.ProviderKey, Name: provider.Name, Type: provider.Type, BaseUrl: provider.BaseURL, Model: provider.Model, DefaultModelKey: provider.DefaultModelKey, Models: models, MaskedTail: provider.MaskedTail, UpdatedAt: provider.UpdatedAt, ModelRoutes: provider.ModelRoutes})
			}
			return response, nil
		})

	engineHandlers := handlers.NewEngineHandlers(handlers.EngineDeps{
		State: d.state, Credentials: leaseCredentials{leases: d.leases}, AccountRefusal: d.syncGate.Refusal,
	})
	cliHandlers := handlers.NewCLIHandlers(d.gateway, d.providerLookup().ForPurpose(syncwire.LeasePurposeTest))
	// 引擎探测一族走共用注册面(wireinbound):方法号↔类型的配对因此只有一处,
	// 两种执行端不会再一边有、一边没有 —— 这正是控制台对桌面机器空转过的那一族。
	//
	// **族闸门取 requireProtobufAuth,而 engine.scan / engine.test 在各自端口里
	// 再过一次 requireProtobufLoggedIn。** 这不是放宽:requireProtobufLoggedIn 第一步
	// 就是 requireProtobufAuth,失败时返回的还是同一个错误值,所以先后顺序与错误
	// 原文都不变。cli.resolvePath 本来就只要求已鉴权。
	wireinbound.RegisterEngineMethods(d.protobufRegistry, wireinbound.EngineDeps{
		Auth: requireProtobufAuth,
		Scan: func(ctx context.Context, _ *agentrewire.EngineScanRequest) (*agentrewire.EngineScanResponse, error) {
			if err := d.requireProtobufLoggedIn(ctx); err != nil {
				return nil, err
			}
			result, err := engineHandlers.Scan(ctx)
			if err != nil {
				return nil, protobufError(err)
			}
			response := &agentrewire.EngineScanResponse{Items: make([]*agentrewire.EngineScanItem, 0, len(result.Items))}
			for _, item := range result.Items {
				response.Items = append(response.Items, &agentrewire.EngineScanItem{BackendType: item.BackendType, Status: item.Status})
			}
			return response, nil
		},
		Test: func(ctx context.Context, request *agentrewire.EngineTestRequest) (*agentrewire.EngineTestResponse, error) {
			if err := d.requireProtobufLoggedIn(ctx); err != nil {
				return nil, err
			}
			result, err := engineHandlers.Test(ctx, handlers.EngineTestParams{ProviderKey: request.ProviderKey, ModelKey: request.ModelKey})
			if err != nil {
				return nil, protobufError(err)
			}
			return &agentrewire.EngineTestResponse{Ok: result.OK, Message: result.Message, LatencyMs: result.LatencyMs}, nil
		},
		ResolveCLIPath: func(ctx context.Context, request *agentrewire.CLIResolvePathRequest) (*agentrewire.CLIResolvePathResponse, error) {
			result, err := cliHandlers.ResolvePath(ctx, handlers.CLIResolvePathParams{Type: request.Type})
			if err != nil {
				return nil, protobufError(err)
			}
			return &agentrewire.CLIResolvePathResponse{Path: result.Path, Found: result.Found}, nil
		},
	})
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER),
		func() *agentrewire.EngineDiscoverRequest { return &agentrewire.EngineDiscoverRequest{} },
		func(ctx context.Context, request *agentrewire.EngineDiscoverRequest) (*agentrewire.EngineDiscoverResponse, error) {
			if err := d.requireProtobufLoggedIn(ctx); err != nil {
				return nil, err
			}
			result, err := engineHandlers.Discover(ctx, handlers.EngineDiscoverParams{ProviderKey: request.ProviderKey})
			if err != nil {
				return nil, protobufError(err)
			}
			response := &agentrewire.EngineDiscoverResponse{Models: make([]*agentrewire.EngineModel, 0, len(result.Models))}
			for _, model := range result.Models {
				response.Models = append(response.Models, &agentrewire.EngineModel{ModelId: model.ModelID, Name: model.Name})
			}
			return response, nil
		})
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_CLI_PROBE),
		func() *agentrewire.CLIProbeRequest { return &agentrewire.CLIProbeRequest{} },
		func(ctx context.Context, request *agentrewire.CLIProbeRequest) (*agentrewire.CLIProbeResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := cliHandlers.Probe(ctx, handlers.CLIProbeParams{BackendType: request.BackendType, LLMProviderKey: request.LlmProviderKey, CLIPath: request.CliPath, Sandbox: request.Sandbox, Approval: request.Approval, Model: request.Model})
			if err != nil {
				return nil, protobufError(err)
			}
			return &agentrewire.CLIProbeResponse{Text: result.Text}, nil
		})

	healthHandlers := handlers.NewHealthHandlers(d.state.InstanceUUID(), d.state, d)
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING),
		func() *agentrewire.HealthPingRequest { return &agentrewire.HealthPingRequest{} },
		func(ctx context.Context, _ *agentrewire.HealthPingRequest) (*agentrewire.HealthPingResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := healthHandlers.Ping(ctx)
			if err != nil {
				return nil, protobufError(err)
			}
			return protobufHealthPingResponse(&result), nil
		})

	deviceFactsHandlers := handlers.NewDeviceFactsHandlers(d.deviceFacts)
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
		func() *agentrewire.DeviceFactsRequest { return &agentrewire.DeviceFactsRequest{} },
		func(ctx context.Context, request *agentrewire.DeviceFactsRequest) (*agentrewire.DeviceFactsResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			response, err := deviceFactsHandlers.Facts(ctx, request)
			if err != nil {
				return nil, protobufError(err)
			}
			return response, nil
		})

	ccFetcher := d.opts.CCUsageFetcher
	if ccFetcher == nil {
		ccFetcher = ccoauth.NewLocalFetcher()
	}
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_CLAUDE_CODE_USAGE),
		func() *agentrewire.ClaudeCodeUsageRequest { return &agentrewire.ClaudeCodeUsageRequest{} },
		func(ctx context.Context, _ *agentrewire.ClaudeCodeUsageRequest) (*agentrewire.ClaudeCodeUsageResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result := handlers.CCUsage(ctx, ccFetcher)
			return &agentrewire.ClaudeCodeUsageResponse{Reason: result.Reason, Data: ccoauth.RateLimitsToProto(result.Data)}, nil
		})

	wireinbound.RegisterCLIModelsList(d.protobufRegistry, handlers.NewCLIModelsHandlers().List)

	skillsHandlers := handlers.NewSkillsHandlers()
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_LIST),
		func() *agentrewire.SkillsListRequest { return &agentrewire.SkillsListRequest{} },
		func(ctx context.Context, request *agentrewire.SkillsListRequest) (*agentrewire.SkillsListResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := skillsHandlers.List(ctx, handlers.SkillsListParams{BackendType: request.BackendType, CLIPath: request.CliPath})
			if err != nil {
				return nil, protobufError(err)
			}
			response := &agentrewire.SkillsListResponse{Packs: make([]*agentrewire.InstalledSkillPack, 0, len(result.Packs))}
			for _, pack := range result.Packs {
				response.Packs = append(response.Packs, &agentrewire.InstalledSkillPack{Id: pack.ID, Name: pack.Name, Description: pack.Description, Skills: append([]string(nil), pack.Skills...), Source: string(pack.Source), Recommended: pack.Recommended, Installed: pack.Installed, GloballyEnabled: pack.GloballyEnabled})
			}
			return response, nil
		})

	selfUpdateHandlers := handlers.NewSelfUpdateHandlers(handlers.SelfUpdateDeps{
		ActiveTurns: d.sessionStore,
		Resolve:     handlers.DefaultSelfUpdateResolve,
		Apply:       handlers.DefaultSelfUpdateApply,
		Restart:     handlers.DefaultSelfUpdateRestart,
	})
	protorpc.RegisterMethod(d.protobufRegistry, uint32(agentrewire.RpcMethod_RPC_METHOD_AGENTRED_SELF_UPDATE),
		func() *agentrewire.AgentredSelfUpdateRequest { return &agentrewire.AgentredSelfUpdateRequest{} },
		func(ctx context.Context, request *agentrewire.AgentredSelfUpdateRequest) (*agentrewire.AgentredSelfUpdateResponse, error) {
			if err := requireProtobufAuth(ctx); err != nil {
				return nil, err
			}
			result, err := selfUpdateHandlers.Update(ctx, handlers.SelfUpdateParams{Channel: request.Channel, Force: request.Force})
			if err != nil {
				return nil, protobufError(err)
			}
			return protobufAgentredSelfUpdateResponse(&result), nil
		})

	// 会话族的线形状收在 internal/pkg/wireinbound,两种执行端共用同一份。这里挂的是
	// **不依赖某一条连接**的那一半(清单 / 统计 / 补齐 / 改档);runtime 族与 attach 要
	// 认领这条连接、要按连接持有 runtime handler,挂在连接级 registry 上
	// (见 protobuf_runtime.go 的 connSessionPorts)。
	wireinbound.RegisterSessionMethods(d.protobufRegistry, d.daemonSessionPorts())

	wireinbound.RegisterPeripheralMethods(d.protobufRegistry, wireinbound.PeripheralDeps{
		Skills:   handlers.NewSkillsHandlers(),
		RemoteFS: remotefs.NewHandlers(remotefs.Options{}),
		WorkspaceFS: workspacefs.NewHandlers(workspacefs.Options{
			MintGitCredential: d.mintGitCredential,
			ServerURL:         d.relayServerURL,
		}),
		// 读取器由 runtime_imports.go 里那几个 blank import 在 init() 时注册进
		// internal/pkg/transcriptimport 的注册表 —— daemon 侧不写第二套解析。
		//
		// 执行侧接的是与跑一轮**同一份**存储:会话身份行落进 daemon_sessions、
		// 回放出的转录落成消息行 + 块行,导入的会话因此和别的会话一样被
		// SESSION_LIST / SESSION_PULL 服务出去,不需要第二条镜像通路。
		TranscriptImport: transcriptimport.NewHandlers(transcriptimport.Options{
			Sessions:          d.sessionStore,
			Transcript:        d.transcript,
			TranscriptPurge:   transcriptPurger{db: d.db},
			SessionDelete:     d.sessionStore,
			LoggedInAccountID: d.loggedInAccountID,
		}),
		// 端口转发的声明族。判定与线形状都收在 internal/daemon/portforward,桌面端
		// 挂的是同一份(规格「设备侧的目标限制」:两类设备都可能是被访问的一方)。
		// 流族不在这里:它挂在每条连接上(bindProtobufConn),用的是**同一个** d.portForward
		// —— 声明表与闸门只有一个答复处。
		PortForward: d.portForward,
		// 设备本地后端凭据:绑到本机的 Hermes / OpenClaw 后端的凭据写 state.json。闸门与
		// 发起对话同一道(已鉴权的连接:同账号认证的对端,或配对过的桌面端)。本机并不
		// 注册这两种 runtime,这一族只登记凭据、实际连一次做测试。
		BackendCredentials: d.backendCredentials,
		// 插件宿主与目录面（11 个 PLUGIN_* RPC），其中 subject.kind=="app" 的密钥写入转交 daemonApps。
		Plugins: daemonCombinedPluginPort{PluginPort: d.plugins.PluginPort(), apps: d.apps},
		// 程序应用宿主与控制面（7 个 APP_* RPC）。
		Apps: d.apps.AppPort(),
	})
}

// authenticateAccountConn 把一次账号身份的握手(auth.account 或 auth.direct)记进连接:
// 对端指纹与凭据类型 / 范围 / token 名取握手认定的那份(identity),账号取 daemon 此刻
// 的归属账号 —— 订阅资格(connRegistry.subscribersLocked)、账号级可见性与
// auth.GuardMethod 的范围判定都拿它比对,两条握手共用这一处,身份就不会一条路一个样。
func (d *Daemon) authenticateAccountConn(ctx context.Context, identity protorpc.AuthState) {
	conn := protorpc.ConnFromContext(ctx)
	if conn == nil {
		return
	}
	identity.Authenticated = true
	identity.AccountID = d.loggedInAccountID()
	conn.SetAuth(identity)
	d.conns.add(conn, notifier.NewProtobuf(conn))
}

// answerToolApproval 在 CtlSessions 之前补上个人 token 的归属判定:toolApproval.answer
// 只点名对话、不点名发起方,ResolveSessionPeer 那道闸因此管不到它 —— 个人 token 只能
// 答**以它自己的指纹记着**的那条会话里的卡(「这枚 token 自己发起的会话」)。
func (d *Daemon) answerToolApproval(ctx context.Context, request *agentrewire.ToolApprovalAnswerRequest) (*agentrewire.ToolApprovalAnswerResponse, error) {
	if own, ok := auth.IsPersonalToken(ctx); ok {
		row, err := d.sessionStore.Find(ctx, devicefp.Initiator(own), request.GetConversationId())
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, auth.ErrForeignSession
		}
	}
	return d.ctl.AnswerToolApproval(ctx, request)
}

// protobufAuthAccountResponse 把握手结果折成线格式,并**回写对端身份**:调用方在
// 请求体里已经给不出自己的身份了,它在这条连接上的身份只能由这里认定的这个值说了算
// (conversation_id 的派生输入,见 client.ProtobufClient.SelfFingerprint)。
// 桌面端的握手另带自动直连的下发内容(D3);没有下发时三格留空。
func protobufAuthAccountResponse(result *auth.AccountResult) *agentrewire.AuthAccountResponse {
	response := &agentrewire.AuthAccountResponse{
		Ok: result.OK, InstanceUuid: result.InstanceUUID,
		PeerFingerprint: result.PeerFingerprint,
		ProtocolVersion: wireversion.Protocol,
		HostRunId:       turnhandover.HostRunID(),
		DaemonVersion:   configs.Version,
		DaemonCommit:    buildinfo.ShortCommitID(),
	}
	if result.Direct != nil {
		response.DirectUrls = result.Direct.URLs
		response.TlsCertPem = result.Direct.CertPEM
		response.DirectCredential = result.Direct.Credential
	}
	return response
}

// selfUpdateRejectReasons 把 handlers.SelfUpdateRejectReason 翻成 wire 枚举。
// 翻译收在这一张表里,而不是让 handlers 包直接依赖协议编号 —— handlers.Update 的
// 拒绝原因需要可以脱离 wire 单独断言(见 selfupdate_test.go)。
var selfUpdateRejectReasons = map[handlers.SelfUpdateRejectReason]agentrewire.AgentredSelfUpdateRejectReason{
	handlers.SelfUpdateRejectNone:           agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_UNSPECIFIED,
	handlers.SelfUpdateRejectActiveTurns:    agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_ACTIVE_TURNS,
	handlers.SelfUpdateRejectInProgress:     agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_IN_PROGRESS,
	handlers.SelfUpdateRejectNotWritable:    agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_NOT_WRITABLE,
	handlers.SelfUpdateRejectAlreadyLatest:  agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_ALREADY_LATEST,
	handlers.SelfUpdateRejectDownloadFailed: agentrewire.AgentredSelfUpdateRejectReason_AGENTRED_SELF_UPDATE_REJECT_REASON_DOWNLOAD_FAILED,
}

// protobufAgentredSelfUpdateResponse 把远程自更新 RPC 的受理判定折成线格式。
func protobufAgentredSelfUpdateResponse(result *handlers.SelfUpdateResult) *agentrewire.AgentredSelfUpdateResponse {
	return &agentrewire.AgentredSelfUpdateResponse{
		Accepted:      result.Accepted,
		RejectReason:  selfUpdateRejectReasons[result.RejectReason],
		Message:       result.Message,
		ActiveTurns:   int32(result.ActiveTurns),
		TargetVersion: result.TargetVersion,
	}
}

// protobufHealthPingResponse 把 health.ping 的处理结果折成线格式。DaemonVersion /
// DaemonCommit 取自构建注入的 configs.Version / buildinfo.ShortCommitID(),
// 与 protobufAuthAccountResponse 同源(决策 4):两处应答语义相同、取值同源,
// 消费端据此得到「这台机器现在跑的是哪一版」。commit 未注入时是空串,
// 消费端据此判定为开发构建(决策 5),不参与「可升级」判定。
func protobufHealthPingResponse(result *handlers.HealthPingResult) *agentrewire.HealthPingResponse {
	response := &agentrewire.HealthPingResponse{
		InstanceUuid: result.InstanceUUID, ServerTimeMs: result.ServerTimeMs,
		DbSizeBytes:   result.DBSizeBytes,
		DaemonVersion: configs.Version,
		DaemonCommit:  buildinfo.ShortCommitID(),
		// 与桌面端登录时报给 server 的 platform 同一种写法(server_svc.runtimePlatform)。
		Os: goruntime.GOOS + "/" + goruntime.GOARCH,
	}
	for _, provider := range result.Providers {
		out := &agentrewire.HealthProvider{Key: provider.Key, Name: provider.Name, Type: provider.Type, DefaultModelKey: provider.DefaultModelKey}
		for _, model := range provider.Models {
			out.Models = append(out.Models, &agentrewire.HealthModel{Key: model.Key, ModelId: model.ModelID, Name: model.Name, Enabled: model.Enabled})
		}
		response.Providers = append(response.Providers, out)
	}
	return response
}

func (d *Daemon) requireProtobufLoggedIn(ctx context.Context) error {
	if err := requireProtobufAuth(ctx); err != nil {
		return err
	}
	if !d.state.IsLoggedIn() {
		return &protorpc.Error{Code: int32(rpcerror.ErrUnauthorized.Code), Message: rpcerror.ErrUnauthorized.Message}
	}
	return nil
}

// daemonSessionPorts 是会话族里**不依赖某一条连接**的那一半端口。
//
// 留在这里的只有 agentred 自己的事:账号可见性与归属判定住在各个 handler 里
// (ResolveSessionPeer + LoggedInAccountID),哪些方法存在、闸门怎么套、缺席怎么办
// 住在 wireinbound。
//
// 这一侧的 handler 自己就说 agentrewire,所以每一格都是**直接绑**,中间一次转换都
// 没有:补齐那一族交出的本来就是这一帧的 protobuf 编码,翻成领域词表再翻
// 回来是每拉一行白走一个来回。
//
// Auth / Error 是端口而不是共用的一句话:agentred 的拒绝语是 rpcerror.ErrUnauthorized
// (大写 U),桌面端答小写的 "unauthorized";错误映射这一侧认 *rpcerror.Error,桌面端
// 还多认一种会话哨兵。两者都在线上,统一掉就是一次没人点头的协议改动。
func (d *Daemon) daemonSessionPorts() wireinbound.SessionPorts {
	return wireinbound.SessionPorts{
		Auth:               requireProtobufAuth,
		Error:              protobufError,
		List:               d.catchup.List,
		Counts:             d.catchup.Counts,
		ActivityRollup:     d.activity.ActivityRollup,
		UsageRollup:        usageReport{db: d.db}.DailyUsage,
		Pull:               d.catchup.Pull,
		PendingWaiters:     d.catchup.PendingWaiters,
		Delete:             d.sessionDelete.Delete,
		SetModelTarget:     d.sessionModelTarget.SetModelTarget,
		SetReasoningEffort: d.sessionReasoningEffort.SetReasoningEffort,
		SetSessionCLIModel: d.sessionCLIModel.SetCLIModel,
		AnswerToolApproval: d.answerToolApproval,
	}
}

// mintGitCredential 用 agentred 自己的设备凭据向账号服务端换取 1 小时有效的短期 git 凭据；
// 未登录账号时返回 ErrCtlServerUnavailable，由 workspacefs.GitSyncRemote 回落到桌面端传入的凭据。
func (d *Daemon) mintGitCredential(ctx context.Context) (string, error) {
	srv := &handlers.CtlServerClient{
		ServerURL:   d.relayServerURL,
		AccessToken: d.currentAccessToken,
		Refresh:     d.credRefresher.refreshNow,
	}
	_, password, _, err := handlers.MintGitCredentialUsingServer(ctx, srv)
	return password, err
}
