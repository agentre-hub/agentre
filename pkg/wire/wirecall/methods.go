package wirecall

import (
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// gitNetworkCallTimeout 略大于被调端 2 分钟的网络操作预算，确保未显式设 deadline 的
// 调用方不会被连接的 DefaultCallTimeout（60s）提前掐断。
const gitNetworkCallTimeout = 2*time.Minute + 15*time.Second

// 本文件是配对表本身:一个方法一行。顺序按域分组,与 wire.proto 里 RpcMethod 的
// 分组一致。加一个 RPC 方法就在这里加一行 —— 漏了的话 wirecall 的完备性守卫判红。

// ── 握手与设备 ──────────────────────────────────────────────────

var AgentredSelfUpdate = Define[*agentrewire.AgentredSelfUpdateRequest](agentrewire.RpcMethod_RPC_METHOD_AGENTRED_SELF_UPDATE,
	func() *agentrewire.AgentredSelfUpdateResponse { return &agentrewire.AgentredSelfUpdateResponse{} })

var AuthAccount = Define[*agentrewire.AuthAccountRequest](agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT,
	func() *agentrewire.AuthAccountResponse { return &agentrewire.AuthAccountResponse{} })

var AuthConnect = Define[*agentrewire.AuthConnectRequest](agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT,
	func() *agentrewire.AuthConnectResponse { return &agentrewire.AuthConnectResponse{} })

var AuthDirect = Define[*agentrewire.AuthDirectRequest](agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT,
	func() *agentrewire.AuthDirectResponse { return &agentrewire.AuthDirectResponse{} })

var AuthPair = Define[*agentrewire.AuthPairRequest](agentrewire.RpcMethod_RPC_METHOD_AUTH_PAIR,
	func() *agentrewire.AuthPairResponse { return &agentrewire.AuthPairResponse{} })

var AuthRevoke = Define[*agentrewire.AuthRevokeRequest](agentrewire.RpcMethod_RPC_METHOD_AUTH_REVOKE,
	func() *agentrewire.AuthRevokeResponse { return &agentrewire.AuthRevokeResponse{} })

var HealthPing = Define[*agentrewire.HealthPingRequest](agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING,
	func() *agentrewire.HealthPingResponse { return &agentrewire.HealthPingResponse{} })

// ── 引擎与凭据 ──────────────────────────────────────────────────

var ClaudeCodeUsage = Define[*agentrewire.ClaudeCodeUsageRequest](agentrewire.RpcMethod_RPC_METHOD_CLAUDE_CODE_USAGE,
	func() *agentrewire.ClaudeCodeUsageResponse { return &agentrewire.ClaudeCodeUsageResponse{} })

var CLIModelsList = Define[*agentrewire.CLIModelsListRequest](agentrewire.RpcMethod_RPC_METHOD_CLI_MODELS_LIST,
	func() *agentrewire.CLIModelsListResponse { return &agentrewire.CLIModelsListResponse{} })

var CLIProbe = Define[*agentrewire.CLIProbeRequest](agentrewire.RpcMethod_RPC_METHOD_CLI_PROBE,
	func() *agentrewire.CLIProbeResponse { return &agentrewire.CLIProbeResponse{} })

var CLIResolvePath = Define[*agentrewire.CLIResolvePathRequest](agentrewire.RpcMethod_RPC_METHOD_CLI_RESOLVE_PATH,
	func() *agentrewire.CLIResolvePathResponse { return &agentrewire.CLIResolvePathResponse{} })

var LLMDelete = Define[*agentrewire.LLMDeleteRequest](agentrewire.RpcMethod_RPC_METHOD_LLM_DELETE,
	func() *agentrewire.LLMDeleteResponse { return &agentrewire.LLMDeleteResponse{} })

var LLMList = Define[*agentrewire.LLMListRequest](agentrewire.RpcMethod_RPC_METHOD_LLM_LIST,
	func() *agentrewire.LLMListResponse { return &agentrewire.LLMListResponse{} })

var SkillCatalog = Define[*agentrewire.SkillCatalogRequest](agentrewire.RpcMethod_RPC_METHOD_SKILLS_CATALOG,
	func() *agentrewire.SkillCatalogResponse { return &agentrewire.SkillCatalogResponse{} })

var SkillCommands = Define[*agentrewire.SkillCommandsRequest](agentrewire.RpcMethod_RPC_METHOD_SKILLS_COMMANDS,
	func() *agentrewire.SkillCommandsResponse { return &agentrewire.SkillCommandsResponse{} })

var SkillsList = Define[*agentrewire.SkillsListRequest](agentrewire.RpcMethod_RPC_METHOD_SKILLS_LIST,
	func() *agentrewire.SkillsListResponse { return &agentrewire.SkillsListResponse{} })

// ── 项目与文件系统 ──────────────────────────────────────────────

var ProjectClearLocalPath = Define[*agentrewire.ProjectClearLocalPathRequest](agentrewire.RpcMethod_RPC_METHOD_PROJECT_CLEAR_LOCAL_PATH,
	func() *agentrewire.ProjectLocalPathResponse { return &agentrewire.ProjectLocalPathResponse{} })

var ProjectSetLocalPath = Define[*agentrewire.ProjectSetLocalPathRequest](agentrewire.RpcMethod_RPC_METHOD_PROJECT_SET_LOCAL_PATH,
	func() *agentrewire.ProjectLocalPathResponse { return &agentrewire.ProjectLocalPathResponse{} })

var RemoteFsListDir = Define[*agentrewire.RemoteFsListDirRequest](agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_LIST_DIR,
	func() *agentrewire.RemoteFsListDirResponse { return &agentrewire.RemoteFsListDirResponse{} })

var RemoteFsMkdir = Define[*agentrewire.RemoteFsMkdirRequest](agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_MKDIR,
	func() *agentrewire.RemoteFsMkdirResponse { return &agentrewire.RemoteFsMkdirResponse{} })

var WorkspaceFsGitBranches = Define[*agentrewire.WorkspaceFsGitBranchesRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_BRANCHES,
	func() *agentrewire.WorkspaceFsGitBranchesResponse {
		return &agentrewire.WorkspaceFsGitBranchesResponse{}
	})

var WorkspaceFsGitChanges = Define[*agentrewire.WorkspaceFsGitChangesRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_CHANGES,
	func() *agentrewire.WorkspaceFsGitChangesResponse { return &agentrewire.WorkspaceFsGitChangesResponse{} })

var WorkspaceFsGitFileContent = Define[*agentrewire.WorkspaceFsGitFileContentRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_CONTENT,
	func() *agentrewire.WorkspaceFsGitFileContentResponse {
		return &agentrewire.WorkspaceFsGitFileContentResponse{}
	})

var WorkspaceFsGitState = Define[*agentrewire.WorkspaceFsGitStateRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_STATE,
	func() *agentrewire.WorkspaceFsGitStateResponse { return &agentrewire.WorkspaceFsGitStateResponse{} })

var WorkspaceFsListDir = Define[*agentrewire.WorkspaceFsListDirRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR,
	func() *agentrewire.WorkspaceFsListDirResponse { return &agentrewire.WorkspaceFsListDirResponse{} })

var WorkspaceFsReadFile = Define[*agentrewire.WorkspaceFsReadFileRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE,
	func() *agentrewire.WorkspaceFsReadFileResponse { return &agentrewire.WorkspaceFsReadFileResponse{} })

var WorkspaceFsSearchFiles = Define[*agentrewire.WorkspaceFsSearchFilesRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES,
	func() *agentrewire.WorkspaceFsSearchFilesResponse {
		return &agentrewire.WorkspaceFsSearchFilesResponse{}
	})

var WorkspaceFsStat = Define[*agentrewire.WorkspaceFsStatRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_STAT,
	func() *agentrewire.WorkspaceFsStatResponse { return &agentrewire.WorkspaceFsStatResponse{} })

var WorkspaceFsGitHeads = Define[*agentrewire.WorkspaceFsGitHeadsRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS,
	func() *agentrewire.WorkspaceFsGitHeadsResponse { return &agentrewire.WorkspaceFsGitHeadsResponse{} })

var WorkspaceFsGitRange = Define[*agentrewire.WorkspaceFsGitRangeRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE,
	func() *agentrewire.WorkspaceFsGitRangeResponse { return &agentrewire.WorkspaceFsGitRangeResponse{} })

var WorkspaceFsGitFileAt = Define[*agentrewire.WorkspaceFsGitFileAtRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT,
	func() *agentrewire.WorkspaceFsGitFileAtResponse { return &agentrewire.WorkspaceFsGitFileAtResponse{} })

var WorkspaceFsGitMerge = DefineWithMinTimeout[*agentrewire.WorkspaceFsGitMergeRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE, gitNetworkCallTimeout,
	func() *agentrewire.WorkspaceFsGitMergeResponse { return &agentrewire.WorkspaceFsGitMergeResponse{} })

var WorkspaceFsGitSyncRemote = DefineWithMinTimeout[*agentrewire.WorkspaceFsGitSyncRemoteRequest](agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_SYNC_REMOTE, gitNetworkCallTimeout,
	func() *agentrewire.WorkspaceFsGitSyncRemoteResponse {
		return &agentrewire.WorkspaceFsGitSyncRemoteResponse{}
	})

// ── 终端 ────────────────────────────────────────────────────────

var TerminalClose = Define[*agentrewire.TerminalCloseRequest](agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var TerminalOpen = Define[*agentrewire.TerminalOpenRequest](agentrewire.RpcMethod_RPC_METHOD_TERMINAL_OPEN,
	func() *agentrewire.TerminalOpenResponse { return &agentrewire.TerminalOpenResponse{} })

var TerminalResize = Define[*agentrewire.TerminalResizeRequest](agentrewire.RpcMethod_RPC_METHOD_TERMINAL_RESIZE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var TerminalWrite = Define[*agentrewire.TerminalWriteRequest](agentrewire.RpcMethod_RPC_METHOD_TERMINAL_WRITE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

// ── 端口转发 ────────────────────────────────────────────────────
//
// 声明族(list/create/set_enabled/delete)挂 daemon 级注册面,流族
// (open/write/close/ack)挂连接级 —— 一条转发流的生命周期跟着承载它的连接走。
// 这层薄壳看不出这个区别,它由两侧的装配点决定。

var PortForwardAck = Define[*agentrewire.PortForwardAckRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var PortForwardClose = Define[*agentrewire.PortForwardCloseRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var PortForwardCreate = Define[*agentrewire.PortForwardCreateRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CREATE,
	func() *agentrewire.PortForwardCreateResponse { return &agentrewire.PortForwardCreateResponse{} })

var PortForwardDelete = Define[*agentrewire.PortForwardDeleteRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_DELETE,
	func() *agentrewire.PortForwardDeleteResponse { return &agentrewire.PortForwardDeleteResponse{} })

var PortForwardList = Define[*agentrewire.PortForwardListRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_LIST,
	func() *agentrewire.PortForwardListResponse { return &agentrewire.PortForwardListResponse{} })

var PortForwardOpen = Define[*agentrewire.PortForwardOpenRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN,
	func() *agentrewire.PortForwardOpenResponse { return &agentrewire.PortForwardOpenResponse{} })

var PortForwardSetEnabled = Define[*agentrewire.PortForwardSetEnabledRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_SET_ENABLED,
	func() *agentrewire.PortForwardSetEnabledResponse {
		return &agentrewire.PortForwardSetEnabledResponse{}
	})

var PortForwardWrite = Define[*agentrewire.PortForwardWriteRequest](agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_WRITE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

// ── 会话 ────────────────────────────────────────────────────────

var SessionAttach = Define[*agentrewire.SessionAttachRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH,
	func() *agentrewire.SessionAttachResponse { return &agentrewire.SessionAttachResponse{} })

var SessionCounts = Define[*agentrewire.SessionCountsRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_COUNTS,
	func() *agentrewire.SessionCountsResponse { return &agentrewire.SessionCountsResponse{} })

var SessionDelete = Define[*agentrewire.SessionDeleteRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE,
	func() *agentrewire.SessionDeleteResponse { return &agentrewire.SessionDeleteResponse{} })

var SessionList = Define[*agentrewire.SessionListRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST,
	func() *agentrewire.SessionListResponse { return &agentrewire.SessionListResponse{} })

var SessionPendingWaiters = Define[*agentrewire.SessionPendingWaitersRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS,
	func() *agentrewire.SessionPendingWaitersResponse { return &agentrewire.SessionPendingWaitersResponse{} })

var SessionPull = Define[*agentrewire.SessionPullRequest](agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL,
	func() *agentrewire.SessionPullResponse { return &agentrewire.SessionPullResponse{} })

// ── 运行时 ──────────────────────────────────────────────────────

var RuntimeAbort = Define[*agentrewire.RuntimeAbortRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_ABORT,
	func() *agentrewire.RuntimeAbortResponse { return &agentrewire.RuntimeAbortResponse{} })

var RuntimeCancelSteer = Define[*agentrewire.RuntimeCancelSteerRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CANCEL_STEER,
	func() *agentrewire.RuntimeCancelSteerResponse { return &agentrewire.RuntimeCancelSteerResponse{} })

var RuntimeCapabilities = Define[*agentrewire.RuntimeCapabilitiesRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES,
	func() *agentrewire.RuntimeCapabilitiesResponse { return &agentrewire.RuntimeCapabilitiesResponse{} })

var RuntimeGoalClear = Define[*agentrewire.RuntimeGoalRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_CLEAR,
	func() *agentrewire.RuntimeGoalClearResponse { return &agentrewire.RuntimeGoalClearResponse{} })

var RuntimeGoalGet = Define[*agentrewire.RuntimeGoalRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_GET,
	func() *agentrewire.RuntimeGoalResponse { return &agentrewire.RuntimeGoalResponse{} })

var RuntimeGoalSet = Define[*agentrewire.RuntimeGoalRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GOAL_SET,
	func() *agentrewire.RuntimeGoalResponse { return &agentrewire.RuntimeGoalResponse{} })

var RuntimeInjectSubagentEvents = Define[*agentrewire.RuntimeInjectSubagentEventsRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_INJECT_SUBAGENT_EVENTS,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeKillSessionProcess = Define[*agentrewire.RuntimeKillSessionProcessRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_KILL_SESSION_PROCESS,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeListSessionProcesses = Define[*agentrewire.RuntimeListSessionProcessesRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_LIST_SESSION_PROCESSES,
	func() *agentrewire.RuntimeListSessionProcessesResponse {
		return &agentrewire.RuntimeListSessionProcessesResponse{}
	})

var RuntimeRun = Define[*agentrewire.RuntimeRunRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN,
	func() *agentrewire.RuntimeRunResponse { return &agentrewire.RuntimeRunResponse{} })

var RuntimeSetCLIModel = Define[*agentrewire.RuntimeSetCLIModelRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SET_CLI_MODEL,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeRenameSession = Define[*agentrewire.RuntimeRenameSessionRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RENAME_SESSION,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeGenerateSessionTitle = Define[*agentrewire.RuntimeGenerateSessionTitleRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_GENERATE_SESSION_TITLE,
	func() *agentrewire.RuntimeGenerateSessionTitleResponse {
		return &agentrewire.RuntimeGenerateSessionTitleResponse{}
	})

var SetSessionCLIModel = Define[*agentrewire.SetSessionCLIModelRequest](agentrewire.RpcMethod_RPC_METHOD_SET_SESSION_CLI_MODEL,
	func() *agentrewire.SetSessionCLIModelResponse { return &agentrewire.SetSessionCLIModelResponse{} })

var RuntimeSetPermissionMode = Define[*agentrewire.RuntimeSetPermissionModeRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SET_PERMISSION_MODE,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeSteer = Define[*agentrewire.RuntimeSteerRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER,
	func() *agentrewire.RuntimeSteerResponse { return &agentrewire.RuntimeSteerResponse{} })

var RuntimeStopBackgroundTask = Define[*agentrewire.RuntimeStopBackgroundTaskRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STOP_BACKGROUND_TASK,
	func() *agentrewire.Empty { return &agentrewire.Empty{} })

var RuntimeSubmitAnswer = Define[*agentrewire.RuntimeSubmitAnswerRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SUBMIT_ANSWER,
	func() *agentrewire.PeerSessionControlResponse { return &agentrewire.PeerSessionControlResponse{} })

var RuntimeSubmitToolPermission = Define[*agentrewire.RuntimeSubmitToolPermissionRequest](agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SUBMIT_TOOL_PERMISSION,
	func() *agentrewire.PeerSessionControlResponse { return &agentrewire.PeerSessionControlResponse{} })

var ToolApprovalAnswer = Define[*agentrewire.ToolApprovalAnswerRequest](agentrewire.RpcMethod_RPC_METHOD_TOOL_APPROVAL_ANSWER,
	func() *agentrewire.ToolApprovalAnswerResponse { return &agentrewire.ToolApprovalAnswerResponse{} })

// ── 转录导入与统计 ──────────────────────────────────────────────

var ActivityRollup = Define[*agentrewire.ActivityRollupRequest](agentrewire.RpcMethod_RPC_METHOD_ACTIVITY_ROLLUP,
	func() *agentrewire.ActivityRollupResponse { return &agentrewire.ActivityRollupResponse{} })

var UsageRollup = Define[*agentrewire.UsageRollupRequest](agentrewire.RpcMethod_RPC_METHOD_USAGE_ROLLUP,
	func() *agentrewire.UsageRollupResponse { return &agentrewire.UsageRollupResponse{} })

var TranscriptImportExecute = Define[*agentrewire.TranscriptImportExecuteRequest](agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_EXECUTE,
	func() *agentrewire.TranscriptImportExecuteResponse {
		return &agentrewire.TranscriptImportExecuteResponse{}
	})

var TranscriptImportOpen = Define[*agentrewire.TranscriptImportOpenRequest](agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_OPEN,
	func() *agentrewire.TranscriptImportOpenResponse { return &agentrewire.TranscriptImportOpenResponse{} })

var TranscriptImportScan = Define[*agentrewire.TranscriptImportScanRequest](agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_SCAN,
	func() *agentrewire.TranscriptImportScanResponse { return &agentrewire.TranscriptImportScanResponse{} })

var TranscriptImportTurns = Define[*agentrewire.TranscriptImportTurnsRequest](agentrewire.RpcMethod_RPC_METHOD_TRANSCRIPT_IMPORT_TURNS,
	func() *agentrewire.TranscriptImportTurnsResponse { return &agentrewire.TranscriptImportTurnsResponse{} })

// ── 其它 ────────────────────────────────────────────────────────

var EngineDiscover = Define[*agentrewire.EngineDiscoverRequest](agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER,
	func() *agentrewire.EngineDiscoverResponse { return &agentrewire.EngineDiscoverResponse{} })

var EngineScan = Define[*agentrewire.EngineScanRequest](agentrewire.RpcMethod_RPC_METHOD_ENGINE_SCAN,
	func() *agentrewire.EngineScanResponse { return &agentrewire.EngineScanResponse{} })

var EngineTest = Define[*agentrewire.EngineTestRequest](agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST,
	func() *agentrewire.EngineTestResponse { return &agentrewire.EngineTestResponse{} })

var MCPProxy = Define[*agentrewire.MCPProxyRequest](agentrewire.RpcMethod_RPC_METHOD_MCP_PROXY,
	func() *agentrewire.MCPProxyResponse { return &agentrewire.MCPProxyResponse{} })

var SetModelTarget = Define[*agentrewire.SetModelTargetRequest](agentrewire.RpcMethod_RPC_METHOD_SET_MODEL_TARGET,
	func() *agentrewire.SetModelTargetResponse { return &agentrewire.SetModelTargetResponse{} })

var SetSessionReasoningEffort = Define[*agentrewire.SetSessionReasoningEffortRequest](agentrewire.RpcMethod_RPC_METHOD_SET_SESSION_REASONING_EFFORT,
	func() *agentrewire.SetSessionReasoningEffortResponse {
		return &agentrewire.SetSessionReasoningEffortResponse{}
	})

// ── 设备本地后端凭据:由后端绑定的设备应答,凭据只朝设备一个方向走 ──

var BackendCredentialStatus = Define[*agentrewire.BackendCredentialStatusRequest](agentrewire.RpcMethod_RPC_METHOD_BACKEND_CREDENTIAL_STATUS,
	func() *agentrewire.BackendCredentialStatusResponse {
		return &agentrewire.BackendCredentialStatusResponse{}
	})

var OpenClawTokenSet = Define[*agentrewire.OpenClawTokenSetRequest](agentrewire.RpcMethod_RPC_METHOD_OPENCLAW_TOKEN_SET,
	func() *agentrewire.OpenClawTokenSetResponse { return &agentrewire.OpenClawTokenSetResponse{} })

var HermesAuthProviders = Define[*agentrewire.HermesAuthProvidersRequest](agentrewire.RpcMethod_RPC_METHOD_HERMES_AUTH_PROVIDERS,
	func() *agentrewire.HermesAuthProvidersResponse { return &agentrewire.HermesAuthProvidersResponse{} })

var HermesLogin = Define[*agentrewire.HermesLoginRequest](agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGIN,
	func() *agentrewire.HermesLoginResponse { return &agentrewire.HermesLoginResponse{} })

var HermesLogout = Define[*agentrewire.HermesLogoutRequest](agentrewire.RpcMethod_RPC_METHOD_HERMES_LOGOUT,
	func() *agentrewire.HermesLogoutResponse { return &agentrewire.HermesLogoutResponse{} })

var BackendConnectionTest = Define[*agentrewire.BackendConnectionTestRequest](agentrewire.RpcMethod_RPC_METHOD_BACKEND_CONNECTION_TEST,
	func() *agentrewire.BackendConnectionTestResponse { return &agentrewire.BackendConnectionTestResponse{} })

var DeviceFacts = Define[*agentrewire.DeviceFactsRequest](agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS,
	func() *agentrewire.DeviceFactsResponse { return &agentrewire.DeviceFactsResponse{} })

// ── 插件与应用:两种执行端共用这一套协议面,密钥只朝设备一个方向走 ──

var PluginSetSecrets = Define[*agentrewire.PluginSetSecretsRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_SET_SECRETS,
	func() *agentrewire.PluginSetSecretsResponse { return &agentrewire.PluginSetSecretsResponse{} })

var PluginRetry = Define[*agentrewire.PluginRetryRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_RETRY,
	func() *agentrewire.PluginRetryResponse { return &agentrewire.PluginRetryResponse{} })

var PluginLog = Define[*agentrewire.PluginLogRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_LOG,
	func() *agentrewire.PluginLogResponse { return &agentrewire.PluginLogResponse{} })

var PluginOAuthStart = Define[*agentrewire.PluginOAuthStartRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_START,
	func() *agentrewire.PluginOAuthStartResponse { return &agentrewire.PluginOAuthStartResponse{} })

var PluginOAuthFinish = Define[*agentrewire.PluginOAuthFinishRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_OAUTH_FINISH,
	func() *agentrewire.PluginOAuthFinishResponse { return &agentrewire.PluginOAuthFinishResponse{} })

var PluginBindStart = Define[*agentrewire.PluginBindStartRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_START,
	func() *agentrewire.PluginBindStartResponse { return &agentrewire.PluginBindStartResponse{} })

var PluginBindStatus = Define[*agentrewire.PluginBindStatusRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_BIND_STATUS,
	func() *agentrewire.PluginBindStatusResponse { return &agentrewire.PluginBindStatusResponse{} })

var PluginEvents = Define[*agentrewire.PluginEventsRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_EVENTS,
	func() *agentrewire.PluginEventsResponse { return &agentrewire.PluginEventsResponse{} })

var PluginCallTool = Define[*agentrewire.PluginCallToolRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL,
	func() *agentrewire.PluginCallToolResponse { return &agentrewire.PluginCallToolResponse{} })

var PluginPageCall = Define[*agentrewire.PluginPageCallRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_PAGE_CALL,
	func() *agentrewire.PluginPageCallResponse { return &agentrewire.PluginPageCallResponse{} })

var PluginCatalog = Define[*agentrewire.PluginCatalogRequest](agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CATALOG,
	func() *agentrewire.PluginCatalogResponse { return &agentrewire.PluginCatalogResponse{} })

var AppList = Define[*agentrewire.AppListRequest](agentrewire.RpcMethod_RPC_METHOD_APP_LIST,
	func() *agentrewire.AppListResponse { return &agentrewire.AppListResponse{} })

var AppInstall = Define[*agentrewire.AppInstallRequest](agentrewire.RpcMethod_RPC_METHOD_APP_INSTALL,
	func() *agentrewire.AppInstallResponse { return &agentrewire.AppInstallResponse{} })

var AppControl = Define[*agentrewire.AppControlRequest](agentrewire.RpcMethod_RPC_METHOD_APP_CONTROL,
	func() *agentrewire.AppControlResponse { return &agentrewire.AppControlResponse{} })

var AppUpdate = Define[*agentrewire.AppUpdateRequest](agentrewire.RpcMethod_RPC_METHOD_APP_UPDATE,
	func() *agentrewire.AppUpdateResponse { return &agentrewire.AppUpdateResponse{} })

var AppLog = Define[*agentrewire.AppLogRequest](agentrewire.RpcMethod_RPC_METHOD_APP_LOG,
	func() *agentrewire.AppLogResponse { return &agentrewire.AppLogResponse{} })

var AppOpen = Define[*agentrewire.AppOpenRequest](agentrewire.RpcMethod_RPC_METHOD_APP_OPEN,
	func() *agentrewire.AppOpenResponse { return &agentrewire.AppOpenResponse{} })

var AppAgentAnswer = Define[*agentrewire.AppAgentAnswerRequest](agentrewire.RpcMethod_RPC_METHOD_APP_AGENT_ANSWER,
	func() *agentrewire.AppAgentAnswerResponse { return &agentrewire.AppAgentAnswerResponse{} })

var AppSessions = Define[*agentrewire.AppSessionsRequest](agentrewire.RpcMethod_RPC_METHOD_APP_SESSIONS,
	func() *agentrewire.AppSessionsResponse { return &agentrewire.AppSessionsResponse{} })
