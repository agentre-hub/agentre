import {
  create,
  fromBinary,
  toBinary,
  type DescMessage,
  type MessageInitShape,
  type MessageShape,
} from "@bufbuild/protobuf";
import * as pb from "./gen/agentre/wire/wire_pb";

export interface RpcMethodDescriptor<
  Name extends string,
  Id extends number,
  Request extends DescMessage,
  Response extends DescMessage,
> {
  readonly name: Name;
  readonly id: Id;
  readonly request: Request;
  readonly response: Response;
}

function method<
  Name extends string,
  Id extends number,
  Request extends DescMessage,
  Response extends DescMessage,
>(
  name: Name,
  id: Id,
  request: Request,
  response: Response,
): RpcMethodDescriptor<Name, Id, Request, Response> {
  return { name, id, request, response };
}

export const rpcMethods = {
  cliModelsList: method(
    "cliModelsList",
    pb.RpcMethod.CLI_MODELS_LIST,
    pb.CLIModelsListRequestSchema,
    pb.CLIModelsListResponseSchema,
  ),
  authAccount: method(
    "authAccount",
    pb.RpcMethod.AUTH_ACCOUNT,
    pb.AuthAccountRequestSchema,
    pb.AuthAccountResponseSchema,
  ),
  sessionList: method(
    "sessionList",
    pb.RpcMethod.SESSION_LIST,
    pb.SessionListRequestSchema,
    pb.SessionListResponseSchema,
  ),
  sessionCounts: method(
    "sessionCounts",
    pb.RpcMethod.SESSION_COUNTS,
    pb.SessionCountsRequestSchema,
    pb.SessionCountsResponseSchema,
  ),
  sessionAttach: method(
    "sessionAttach",
    pb.RpcMethod.SESSION_ATTACH,
    pb.SessionAttachRequestSchema,
    pb.SessionAttachResponseSchema,
  ),
  sessionPull: method(
    "sessionPull",
    pb.RpcMethod.SESSION_PULL,
    pb.SessionPullRequestSchema,
    pb.SessionPullResponseSchema,
  ),
  sessionPendingWaiters: method(
    "sessionPendingWaiters",
    pb.RpcMethod.SESSION_PENDING_WAITERS,
    pb.SessionPendingWaitersRequestSchema,
    pb.SessionPendingWaitersResponseSchema,
  ),
  sessionDelete: method(
    "sessionDelete",
    pb.RpcMethod.SESSION_DELETE,
    pb.SessionDeleteRequestSchema,
    pb.SessionDeleteResponseSchema,
  ),
  setModelTarget: method(
    "setModelTarget",
    pb.RpcMethod.SET_MODEL_TARGET,
    pb.SetModelTargetRequestSchema,
    pb.SetModelTargetResponseSchema,
  ),
  runtimeCapabilities: method(
    "runtimeCapabilities",
    pb.RpcMethod.RUNTIME_CAPABILITIES,
    pb.RuntimeCapabilitiesRequestSchema,
    pb.RuntimeCapabilitiesResponseSchema,
  ),
  runtimeSteer: method(
    "runtimeSteer",
    pb.RpcMethod.RUNTIME_STEER,
    pb.RuntimeSteerRequestSchema,
    pb.RuntimeSteerResponseSchema,
  ),
  runtimeCancelSteer: method(
    "runtimeCancelSteer",
    pb.RpcMethod.RUNTIME_CANCEL_STEER,
    pb.RuntimeCancelSteerRequestSchema,
    pb.RuntimeCancelSteerResponseSchema,
  ),
  runtimeAbort: method(
    "runtimeAbort",
    pb.RpcMethod.RUNTIME_ABORT,
    pb.RuntimeAbortRequestSchema,
    pb.RuntimeAbortResponseSchema,
  ),
  runtimeStopBackgroundTask: method(
    "runtimeStopBackgroundTask",
    pb.RpcMethod.RUNTIME_STOP_BACKGROUND_TASK,
    pb.RuntimeStopBackgroundTaskRequestSchema,
    pb.EmptySchema,
  ),
  runtimeListSessionProcesses: method(
    "runtimeListSessionProcesses",
    pb.RpcMethod.RUNTIME_LIST_SESSION_PROCESSES,
    pb.RuntimeListSessionProcessesRequestSchema,
    pb.RuntimeListSessionProcessesResponseSchema,
  ),
  runtimeSetCLIModel: method(
    "runtimeSetCLIModel",
    pb.RpcMethod.RUNTIME_SET_CLI_MODEL,
    pb.RuntimeSetCLIModelRequestSchema,
    pb.EmptySchema,
  ),
  runtimeRenameSession: method(
    "runtimeRenameSession",
    pb.RpcMethod.RUNTIME_RENAME_SESSION,
    pb.RuntimeRenameSessionRequestSchema,
    pb.EmptySchema,
  ),
  runtimeGenerateSessionTitle: method(
    "runtimeGenerateSessionTitle",
    pb.RpcMethod.RUNTIME_GENERATE_SESSION_TITLE,
    pb.RuntimeGenerateSessionTitleRequestSchema,
    pb.RuntimeGenerateSessionTitleResponseSchema,
  ),
  setSessionCLIModel: method(
    "setSessionCLIModel",
    pb.RpcMethod.SET_SESSION_CLI_MODEL,
    pb.SetSessionCLIModelRequestSchema,
    pb.SetSessionCLIModelResponseSchema,
  ),
  runtimeSetPermissionMode: method(
    "runtimeSetPermissionMode",
    pb.RpcMethod.RUNTIME_SET_PERMISSION_MODE,
    pb.RuntimeSetPermissionModeRequestSchema,
    pb.EmptySchema,
  ),
  runtimeSubmitAnswer: method(
    "runtimeSubmitAnswer",
    pb.RpcMethod.RUNTIME_SUBMIT_ANSWER,
    pb.RuntimeSubmitAnswerRequestSchema,
    pb.PeerSessionControlResponseSchema,
  ),
  runtimeSubmitToolPermission: method(
    "runtimeSubmitToolPermission",
    pb.RpcMethod.RUNTIME_SUBMIT_TOOL_PERMISSION,
    pb.RuntimeSubmitToolPermissionRequestSchema,
    pb.PeerSessionControlResponseSchema,
  ),
  toolApprovalAnswer: method(
    "toolApprovalAnswer",
    pb.RpcMethod.TOOL_APPROVAL_ANSWER,
    pb.ToolApprovalAnswerRequestSchema,
    pb.ToolApprovalAnswerResponseSchema,
  ),
  runtimeRun: method(
    "runtimeRun",
    pb.RpcMethod.RUNTIME_RUN,
    pb.RuntimeRunRequestSchema,
    pb.RuntimeRunResponseSchema,
  ),
  runtimeGoalGet: method(
    "runtimeGoalGet",
    pb.RpcMethod.RUNTIME_GOAL_GET,
    pb.RuntimeGoalRequestSchema,
    pb.RuntimeGoalResponseSchema,
  ),
  runtimeGoalSet: method(
    "runtimeGoalSet",
    pb.RpcMethod.RUNTIME_GOAL_SET,
    pb.RuntimeGoalRequestSchema,
    pb.RuntimeGoalResponseSchema,
  ),
  runtimeGoalClear: method(
    "runtimeGoalClear",
    pb.RpcMethod.RUNTIME_GOAL_CLEAR,
    pb.RuntimeGoalRequestSchema,
    pb.RuntimeGoalClearResponseSchema,
  ),
  terminalOpen: method(
    "terminalOpen",
    pb.RpcMethod.TERMINAL_OPEN,
    pb.TerminalOpenRequestSchema,
    pb.TerminalOpenResponseSchema,
  ),
  terminalWrite: method(
    "terminalWrite",
    pb.RpcMethod.TERMINAL_WRITE,
    pb.TerminalWriteRequestSchema,
    pb.EmptySchema,
  ),
  terminalResize: method(
    "terminalResize",
    pb.RpcMethod.TERMINAL_RESIZE,
    pb.TerminalResizeRequestSchema,
    pb.EmptySchema,
  ),
  terminalClose: method(
    "terminalClose",
    pb.RpcMethod.TERMINAL_CLOSE,
    pb.TerminalCloseRequestSchema,
    pb.EmptySchema,
  ),
  mcpProxy: method(
    "mcpProxy",
    pb.RpcMethod.MCP_PROXY,
    pb.MCPProxyRequestSchema,
    pb.MCPProxyResponseSchema,
  ),
  projectSetLocalPath: method(
    "projectSetLocalPath",
    pb.RpcMethod.PROJECT_SET_LOCAL_PATH,
    pb.ProjectSetLocalPathRequestSchema,
    pb.ProjectLocalPathResponseSchema,
  ),
  projectClearLocalPath: method(
    "projectClearLocalPath",
    pb.RpcMethod.PROJECT_CLEAR_LOCAL_PATH,
    pb.ProjectClearLocalPathRequestSchema,
    pb.ProjectLocalPathResponseSchema,
  ),
  skillCatalog: method(
    "skillCatalog",
    pb.RpcMethod.SKILLS_CATALOG,
    pb.SkillCatalogRequestSchema,
    pb.SkillCatalogResponseSchema,
  ),
  skillCommands: method(
    "skillCommands",
    pb.RpcMethod.SKILLS_COMMANDS,
    pb.SkillCommandsRequestSchema,
    pb.SkillCommandsResponseSchema,
  ),
  // 端口转发的**声明族**。流族(open/write/close/ack)刻意不在这张表里:转发流由
  // 服务端那侧的 Go 代理与设备对接,浏览器发出的是普通 HTTP 请求,一个字节都不经
  // 这条 RPC 通道(转录导入与活动汇总也因为浏览器没有调用方而不在这张表里)。
  portForwardList: method(
    "portForwardList",
    pb.RpcMethod.PORT_FORWARD_LIST,
    pb.PortForwardListRequestSchema,
    pb.PortForwardListResponseSchema,
  ),
  portForwardCreate: method(
    "portForwardCreate",
    pb.RpcMethod.PORT_FORWARD_CREATE,
    pb.PortForwardCreateRequestSchema,
    pb.PortForwardCreateResponseSchema,
  ),
  portForwardSetEnabled: method(
    "portForwardSetEnabled",
    pb.RpcMethod.PORT_FORWARD_SET_ENABLED,
    pb.PortForwardSetEnabledRequestSchema,
    pb.PortForwardSetEnabledResponseSchema,
  ),
  portForwardDelete: method(
    "portForwardDelete",
    pb.RpcMethod.PORT_FORWARD_DELETE,
    pb.PortForwardDeleteRequestSchema,
    pb.PortForwardDeleteResponseSchema,
  ),
  // 设备本地后端凭据:凭据只存在后端绑定的那台设备上,控制台经中继把操作送到那台设备。
  // token 与密码只出现在请求里,应答从不带回凭据。
  backendCredentialStatus: method(
    "backendCredentialStatus",
    pb.RpcMethod.BACKEND_CREDENTIAL_STATUS,
    pb.BackendCredentialStatusRequestSchema,
    pb.BackendCredentialStatusResponseSchema,
  ),
  openClawTokenSet: method(
    "openClawTokenSet",
    pb.RpcMethod.OPENCLAW_TOKEN_SET,
    pb.OpenClawTokenSetRequestSchema,
    pb.OpenClawTokenSetResponseSchema,
  ),
  hermesAuthProviders: method(
    "hermesAuthProviders",
    pb.RpcMethod.HERMES_AUTH_PROVIDERS,
    pb.HermesAuthProvidersRequestSchema,
    pb.HermesAuthProvidersResponseSchema,
  ),
  hermesLogin: method(
    "hermesLogin",
    pb.RpcMethod.HERMES_LOGIN,
    pb.HermesLoginRequestSchema,
    pb.HermesLoginResponseSchema,
  ),
  hermesLogout: method(
    "hermesLogout",
    pb.RpcMethod.HERMES_LOGOUT,
    pb.HermesLogoutRequestSchema,
    pb.HermesLogoutResponseSchema,
  ),
  backendConnectionTest: method(
    "backendConnectionTest",
    pb.RpcMethod.BACKEND_CONNECTION_TEST,
    pb.BackendConnectionTestRequestSchema,
    pb.BackendConnectionTestResponseSchema,
  ),
  remoteFsListDir: method(
    "remoteFsListDir",
    pb.RpcMethod.REMOTE_FS_LIST_DIR,
    pb.RemoteFsListDirRequestSchema,
    pb.RemoteFsListDirResponseSchema,
  ),
  remoteFsMkdir: method(
    "remoteFsMkdir",
    pb.RpcMethod.REMOTE_FS_MKDIR,
    pb.RemoteFsMkdirRequestSchema,
    pb.RemoteFsMkdirResponseSchema,
  ),
  workspaceFsListDir: method(
    "workspaceFsListDir",
    pb.RpcMethod.WORKSPACE_FS_LIST_DIR,
    pb.WorkspaceFsListDirRequestSchema,
    pb.WorkspaceFsListDirResponseSchema,
  ),
  workspaceFsGitChanges: method(
    "workspaceFsGitChanges",
    pb.RpcMethod.WORKSPACE_FS_GIT_CHANGES,
    pb.WorkspaceFsGitChangesRequestSchema,
    pb.WorkspaceFsGitChangesResponseSchema,
  ),
  workspaceFsGitBranches: method(
    "workspaceFsGitBranches",
    pb.RpcMethod.WORKSPACE_FS_GIT_BRANCHES,
    pb.WorkspaceFsGitBranchesRequestSchema,
    pb.WorkspaceFsGitBranchesResponseSchema,
  ),
  workspaceFsReadFile: method(
    "workspaceFsReadFile",
    pb.RpcMethod.WORKSPACE_FS_READ_FILE,
    pb.WorkspaceFsReadFileRequestSchema,
    pb.WorkspaceFsReadFileResponseSchema,
  ),
  workspaceFsGitFileContent: method(
    "workspaceFsGitFileContent",
    pb.RpcMethod.WORKSPACE_FS_GIT_FILE_CONTENT,
    pb.WorkspaceFsGitFileContentRequestSchema,
    pb.WorkspaceFsGitFileContentResponseSchema,
  ),
  workspaceFsSearchFiles: method(
    "workspaceFsSearchFiles",
    pb.RpcMethod.WORKSPACE_FS_SEARCH_FILES,
    pb.WorkspaceFsSearchFilesRequestSchema,
    pb.WorkspaceFsSearchFilesResponseSchema,
  ),
  workspaceFsGitState: method(
    "workspaceFsGitState",
    pb.RpcMethod.WORKSPACE_FS_GIT_STATE,
    pb.WorkspaceFsGitStateRequestSchema,
    pb.WorkspaceFsGitStateResponseSchema,
  ),
  workspaceFsStat: method(
    "workspaceFsStat",
    pb.RpcMethod.WORKSPACE_FS_STAT,
    pb.WorkspaceFsStatRequestSchema,
    pb.WorkspaceFsStatResponseSchema,
  ),
  workspaceFsGitHeads: method(
    "workspaceFsGitHeads",
    pb.RpcMethod.WORKSPACE_FS_GIT_HEADS,
    pb.WorkspaceFsGitHeadsRequestSchema,
    pb.WorkspaceFsGitHeadsResponseSchema,
  ),
  workspaceFsGitRange: method(
    "workspaceFsGitRange",
    pb.RpcMethod.WORKSPACE_FS_GIT_RANGE,
    pb.WorkspaceFsGitRangeRequestSchema,
    pb.WorkspaceFsGitRangeResponseSchema,
  ),
  workspaceFsGitFileAt: method(
    "workspaceFsGitFileAt",
    pb.RpcMethod.WORKSPACE_FS_GIT_FILE_AT,
    pb.WorkspaceFsGitFileAtRequestSchema,
    pb.WorkspaceFsGitFileAtResponseSchema,
  ),
  workspaceFsGitMerge: method(
    "workspaceFsGitMerge",
    pb.RpcMethod.WORKSPACE_FS_GIT_MERGE,
    pb.WorkspaceFsGitMergeRequestSchema,
    pb.WorkspaceFsGitMergeResponseSchema,
  ),
  workspaceFsGitSyncRemote: method(
    "workspaceFsGitSyncRemote",
    pb.RpcMethod.WORKSPACE_FS_GIT_SYNC_REMOTE,
    pb.WorkspaceFsGitSyncRemoteRequestSchema,
    pb.WorkspaceFsGitSyncRemoteResponseSchema,
  ),
  authPair: method(
    "authPair",
    pb.RpcMethod.AUTH_PAIR,
    pb.AuthPairRequestSchema,
    pb.AuthPairResponseSchema,
  ),
  authConnect: method(
    "authConnect",
    pb.RpcMethod.AUTH_CONNECT,
    pb.AuthConnectRequestSchema,
    pb.AuthConnectResponseSchema,
  ),
  authRevoke: method(
    "authRevoke",
    pb.RpcMethod.AUTH_REVOKE,
    pb.AuthRevokeRequestSchema,
    pb.AuthRevokeResponseSchema,
  ),
  llmDelete: method(
    "llmDelete",
    pb.RpcMethod.LLM_DELETE,
    pb.LLMDeleteRequestSchema,
    pb.LLMDeleteResponseSchema,
  ),
  llmList: method(
    "llmList",
    pb.RpcMethod.LLM_LIST,
    pb.LLMListRequestSchema,
    pb.LLMListResponseSchema,
  ),
  engineTest: method(
    "engineTest",
    pb.RpcMethod.ENGINE_TEST,
    pb.EngineTestRequestSchema,
    pb.EngineTestResponseSchema,
  ),
  engineDiscover: method(
    "engineDiscover",
    pb.RpcMethod.ENGINE_DISCOVER,
    pb.EngineDiscoverRequestSchema,
    pb.EngineDiscoverResponseSchema,
  ),
  engineScan: method(
    "engineScan",
    pb.RpcMethod.ENGINE_SCAN,
    pb.EngineScanRequestSchema,
    pb.EngineScanResponseSchema,
  ),
  cliResolvePath: method(
    "cliResolvePath",
    pb.RpcMethod.CLI_RESOLVE_PATH,
    pb.CLIResolvePathRequestSchema,
    pb.CLIResolvePathResponseSchema,
  ),
  cliProbe: method(
    "cliProbe",
    pb.RpcMethod.CLI_PROBE,
    pb.CLIProbeRequestSchema,
    pb.CLIProbeResponseSchema,
  ),
  healthPing: method(
    "healthPing",
    pb.RpcMethod.HEALTH_PING,
    pb.HealthPingRequestSchema,
    pb.HealthPingResponseSchema,
  ),
  deviceFacts: method(
    "deviceFacts",
    pb.RpcMethod.DEVICE_FACTS,
    pb.DeviceFactsRequestSchema,
    pb.DeviceFactsResponseSchema,
  ),
  claudeCodeUsage: method(
    "claudeCodeUsage",
    pb.RpcMethod.CLAUDE_CODE_USAGE,
    pb.ClaudeCodeUsageRequestSchema,
    pb.ClaudeCodeUsageResponseSchema,
  ),
  skillsList: method(
    "skillsList",
    pb.RpcMethod.SKILLS_LIST,
    pb.SkillsListRequestSchema,
    pb.SkillsListResponseSchema,
  ),
  // 会话思考力度(spec 2026-09-01):与 setModelTarget 同族的「改这条会话下一轮的
  // spawn 参数」。空 reasoningEffort 是要写下去的值(改回跟随后端配置)。
  setSessionReasoningEffort: method(
    "setSessionReasoningEffort",
    pb.RpcMethod.SET_SESSION_REASONING_EFFORT,
    pb.SetSessionReasoningEffortRequestSchema,
    pb.SetSessionReasoningEffortResponseSchema,
  ),
  // agentred 自更新(spec 2026-09-03):应答只回受理结果,受理之后连接必然断开
  // (daemon 重启),升级结果由调用方从重连后读到的版本号推断。
  agentredSelfUpdate: method(
    "agentredSelfUpdate",
    pb.RpcMethod.AGENTRED_SELF_UPDATE,
    pb.AgentredSelfUpdateRequestSchema,
    pb.AgentredSelfUpdateResponseSchema,
  ),
  pluginSetSecrets: method(
    "pluginSetSecrets",
    pb.RpcMethod.PLUGIN_SET_SECRETS,
    pb.PluginSetSecretsRequestSchema,
    pb.PluginSetSecretsResponseSchema,
  ),
  pluginRetry: method(
    "pluginRetry",
    pb.RpcMethod.PLUGIN_RETRY,
    pb.PluginRetryRequestSchema,
    pb.PluginRetryResponseSchema,
  ),
  pluginLog: method(
    "pluginLog",
    pb.RpcMethod.PLUGIN_LOG,
    pb.PluginLogRequestSchema,
    pb.PluginLogResponseSchema,
  ),
  pluginOAuthStart: method(
    "pluginOAuthStart",
    pb.RpcMethod.PLUGIN_OAUTH_START,
    pb.PluginOAuthStartRequestSchema,
    pb.PluginOAuthStartResponseSchema,
  ),
  pluginOAuthFinish: method(
    "pluginOAuthFinish",
    pb.RpcMethod.PLUGIN_OAUTH_FINISH,
    pb.PluginOAuthFinishRequestSchema,
    pb.PluginOAuthFinishResponseSchema,
  ),
  pluginBindStart: method(
    "pluginBindStart",
    pb.RpcMethod.PLUGIN_BIND_START,
    pb.PluginBindStartRequestSchema,
    pb.PluginBindStartResponseSchema,
  ),
  pluginBindStatus: method(
    "pluginBindStatus",
    pb.RpcMethod.PLUGIN_BIND_STATUS,
    pb.PluginBindStatusRequestSchema,
    pb.PluginBindStatusResponseSchema,
  ),
  pluginEvents: method(
    "pluginEvents",
    pb.RpcMethod.PLUGIN_EVENTS,
    pb.PluginEventsRequestSchema,
    pb.PluginEventsResponseSchema,
  ),
  pluginCallTool: method(
    "pluginCallTool",
    pb.RpcMethod.PLUGIN_CALL_TOOL,
    pb.PluginCallToolRequestSchema,
    pb.PluginCallToolResponseSchema,
  ),
  pluginCallOpen: method(
    "pluginCallOpen",
    pb.RpcMethod.PLUGIN_CALL_OPEN,
    pb.PluginCallOpenRequestSchema,
    pb.PluginCallOpenResponseSchema,
  ),
  pluginCatalog: method(
    "pluginCatalog",
    pb.RpcMethod.PLUGIN_CATALOG,
    pb.PluginCatalogRequestSchema,
    pb.PluginCatalogResponseSchema,
  ),
  appList: method(
    "appList",
    pb.RpcMethod.APP_LIST,
    pb.AppListRequestSchema,
    pb.AppListResponseSchema,
  ),
  appInstall: method(
    "appInstall",
    pb.RpcMethod.APP_INSTALL,
    pb.AppInstallRequestSchema,
    pb.AppInstallResponseSchema,
  ),
  appControl: method(
    "appControl",
    pb.RpcMethod.APP_CONTROL,
    pb.AppControlRequestSchema,
    pb.AppControlResponseSchema,
  ),
  appUpdate: method(
    "appUpdate",
    pb.RpcMethod.APP_UPDATE,
    pb.AppUpdateRequestSchema,
    pb.AppUpdateResponseSchema,
  ),
  appLog: method(
    "appLog",
    pb.RpcMethod.APP_LOG,
    pb.AppLogRequestSchema,
    pb.AppLogResponseSchema,
  ),
  appOpen: method(
    "appOpen",
    pb.RpcMethod.APP_OPEN,
    pb.AppOpenRequestSchema,
    pb.AppOpenResponseSchema,
  ),
  appAgentAnswer: method(
    "appAgentAnswer",
    pb.RpcMethod.APP_AGENT_ANSWER,
    pb.AppAgentAnswerRequestSchema,
    pb.AppAgentAnswerResponseSchema,
  ),
  appSessions: method(
    "appSessions",
    pb.RpcMethod.APP_SESSIONS,
    pb.AppSessionsRequestSchema,
    pb.AppSessionsResponseSchema,
  ),
} as const;

export type AnyRpcMethod = (typeof rpcMethods)[keyof typeof rpcMethods];
export interface TypedMethodRequestFrame {
  id: bigint;
  body: {
    case: "typedMethodRequest";
    methodId: number;
    method: AnyRpcMethod["name"];
    value: object;
  };
}
export interface TypedMethodResponseFrame {
  id: bigint;
  body: {
    case: "typedMethodResponse";
    methodId: number;
    method: AnyRpcMethod["name"];
    value: object;
  };
}
export type TypedMethodFrame =
  | TypedMethodRequestFrame
  | TypedMethodResponseFrame;
const methodsById = new Map<number, AnyRpcMethod>(
  Object.values(rpcMethods).map((value) => [value.id, value]),
);

export function encodeRpcMethodRequest<M extends AnyRpcMethod>(
  id: bigint,
  descriptor: M,
  value: MessageInitShape<M["request"]>,
): Uint8Array {
  const payload = toBinary(
    descriptor.request,
    create(descriptor.request, value),
  );
  return toBinary(
    pb.RpcFrameSchema,
    create(pb.RpcFrameSchema, {
      id,
      body: {
        case: "request",
        value: create(pb.RequestSchema, {
          methodId: descriptor.id,
          encodedPayload: payload,
        }),
      },
    }),
  );
}

export function encodeRpcMethodResponse<M extends AnyRpcMethod>(
  id: bigint,
  descriptor: M,
  value: MessageInitShape<M["response"]>,
): Uint8Array {
  const payload = toBinary(
    descriptor.response,
    create(descriptor.response, value),
  );
  return toBinary(
    pb.RpcFrameSchema,
    create(pb.RpcFrameSchema, {
      id,
      body: {
        case: "response",
        value: create(pb.ResponseSchema, {
          methodId: descriptor.id,
          encodedPayload: payload,
        }),
      },
    }),
  );
}

export function decodeRpcMethodResponse<M extends AnyRpcMethod>(
  payload: Uint8Array,
  descriptor: M,
): MessageShape<M["response"]> {
  const frame = fromBinary(pb.RpcFrameSchema, payload);
  if (
    frame.body.case !== "response" ||
    frame.body.value.methodId !== descriptor.id
  )
    throw new TypeError("wire: RPC response method ID 不匹配");
  return fromBinary(
    descriptor.response,
    frame.body.value.encodedPayload,
  ) as MessageShape<M["response"]>;
}

export function decodeTypedMethodFrame(
  frame: pb.RpcFrame,
): TypedMethodFrame | undefined {
  if (frame.body.case !== "request" && frame.body.case !== "response")
    return undefined;
  if (frame.body.value.methodId === 0) return undefined;
  const descriptor = methodsById.get(frame.body.value.methodId);
  if (descriptor === undefined)
    throw new TypeError(
      `wire: 未知 RPC method ID ${frame.body.value.methodId}`,
    );
  if (frame.body.case === "request") {
    return {
      id: frame.id,
      body: {
        case: "typedMethodRequest",
        methodId: descriptor.id,
        method: descriptor.name,
        value: fromBinary(descriptor.request, frame.body.value.encodedPayload),
      },
    };
  }
  return {
    id: frame.id,
    body: {
      case: "typedMethodResponse",
      methodId: descriptor.id,
      method: descriptor.name,
      value: fromBinary(descriptor.response, frame.body.value.encodedPayload),
    },
  };
}
