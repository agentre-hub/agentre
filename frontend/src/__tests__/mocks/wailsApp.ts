import { vi, type Mock } from "vitest";

type AnyFn = (...args: unknown[]) => unknown;
type LocalCommandScope = { deviceId: string; cwd: string };
type ResolveLocalCommandScopeRequest = {
  agentId: number;
  projectId: number;
  sessionId: number;
};
type TerminalRunCommandResponse = {
  scope: LocalCommandScope;
  startError?: string;
};

function windowBackedMock(
  name: string,
  fallback: AnyFn,
): ReturnType<typeof vi.fn> {
  const mock: ReturnType<typeof vi.fn> = vi.fn((...args: unknown[]) => {
    const fn = window.go?.app?.App?.[name];
    if (typeof fn === "function" && fn !== mock) return fn(...args);
    return fallback(...args);
  });
  return mock;
}

function typedWindowBackedMock<TArgs extends unknown[], TResult>(
  name: string,
  fallback: (...args: TArgs) => TResult,
): Mock<(...args: TArgs) => TResult> {
  const mock = vi.fn((...args: TArgs) => {
    const fn = window.go?.app?.App?.[name];
    if (typeof fn === "function" && fn !== (mock as unknown as typeof fn)) {
      return fn(...args) as TResult;
    }
    return fallback(...args);
  }) as Mock<(...args: TArgs) => TResult>;
  return mock;
}

function missingWailsBinding(name: string): Promise<never> {
  return Promise.reject(new Error(`Wails binding ${name} not available`));
}

export const AnswerUserQuestion = vi.fn(() => Promise.resolve({}));
export const AnswerToolPermission = vi.fn(() => Promise.resolve({}));
export const AnswerToolApproval = vi.fn(() => Promise.resolve({}));
export const ResolvePlanAction = vi.fn(() => Promise.resolve({}));
// 桌面端全局审批弹窗（ExternalApprovalDialog 常驻挂载）：挂载时补拉一次当前队列。
export const PendingCtlApprovals = vi.fn(() => Promise.resolve([]));
export const AnswerCtlApproval = vi.fn(() => Promise.resolve());
export const CopyImageToClipboard = vi.fn((_pngBase64: string) =>
  Promise.resolve(),
);

export const Info = vi.fn(() =>
  Promise.resolve({
    version: "dev",
    commit: "dev",
    builtAt: "",
    runtimeMode: "interactive",
  }),
);

// 启动门：默认初始化已就绪，渲染主界面的用例不必等加载页。
export const BootStatus = windowBackedMock("BootStatus", () =>
  Promise.resolve({
    phase: "ready",
    step: "services",
    error: "",
    displayName: "Agentre",
    version: "dev",
    commit: "dev",
    platform: "darwin/arm64",
    logsDir: "",
    dataDir: "",
    dataDirExists: false,
  }),
);
export const OpenLogsDir = windowBackedMock("OpenLogsDir", () =>
  Promise.resolve(),
);
export const OpenDataDir = windowBackedMock("OpenDataDir", () =>
  Promise.resolve(),
);
export const RestartApp = windowBackedMock("RestartApp", () =>
  Promise.resolve(),
);
export const LogClient = windowBackedMock("LogClient", () => Promise.resolve());

// LLM provider bindings — used by llm-providers.tsx and engine-profiles.tsx.
// Tests override these via window.go.app.App.* or vi.mock at test level.
export const ListLLMProviders = windowBackedMock("ListLLMProviders", () =>
  Promise.resolve({ items: [] }),
);
export const CreateLLMProvider = windowBackedMock("CreateLLMProvider", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const UpdateLLMProvider = windowBackedMock("UpdateLLMProvider", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const DeleteLLMProvider = windowBackedMock("DeleteLLMProvider", () =>
  Promise.resolve({}),
);
export const ListLLMModels = windowBackedMock("ListLLMModels", () =>
  Promise.resolve({ items: [] }),
);
export const PreviewLLMModels = windowBackedMock("PreviewLLMModels", () =>
  Promise.resolve({ items: [] }),
);
export const TestLLMProvider = windowBackedMock("TestLLMProvider", () =>
  Promise.resolve({ ok: true, message: "", modelCount: 0 }),
);
export const LookupLLMModel = windowBackedMock("LookupLLMModel", () =>
  Promise.resolve({ known: false, vendor: "", contextWindow: 0, maxOutput: 0 }),
);

// Org page engine settings (成员「执行」栏 / 部门「成员默认引擎」) and the dispatch reads.
const emptyMemberEngine = () =>
  Promise.resolve({
    agentId: 0,
    engineProfileId: 0,
    constraint: { mode: "any", labels: [], devices: [] },
    skillGrants: [],
    invalidSkillGrants: [],
    // 成员的模型 / 力度覆盖（spec 2026-12-10）：缺省 = 都跟随引擎配置。
    modelOverride: null,
    modelOverrideApplicable: false,
    reasoningEffortOverride: "",
    reasoningEffortOverrideApplicable: false,
    effectiveModel: { providerKey: "", modelKey: "", cliModel: "" },
    effectiveReasoningEffort: "",
    modelOverrideUnavailable: false,
    modelOverrideSupported: false,
    reasoningEffortOverrideSupported: false,
  });
export const GetMemberEngine = windowBackedMock(
  "GetMemberEngine",
  emptyMemberEngine,
);
export const SetMemberEngine = windowBackedMock(
  "SetMemberEngine",
  emptyMemberEngine,
);
export const SetMemberExecConstraint = windowBackedMock(
  "SetMemberExecConstraint",
  emptyMemberEngine,
);
export const SetMemberSkillGrants = windowBackedMock(
  "SetMemberSkillGrants",
  emptyMemberEngine,
);
export const SetMemberModelOverride = windowBackedMock(
  "SetMemberModelOverride",
  emptyMemberEngine,
);
export const SetMemberReasoningEffortOverride = windowBackedMock(
  "SetMemberReasoningEffortOverride",
  emptyMemberEngine,
);
export const GetDepartmentEngine = windowBackedMock("GetDepartmentEngine", () =>
  Promise.resolve({ departmentId: 0, engineProfileId: 0 }),
);
export const SetDepartmentEngine = windowBackedMock("SetDepartmentEngine", () =>
  Promise.resolve({ departmentId: 0, engineProfileId: 0 }),
);
export const ListMemberAvailability = windowBackedMock(
  "ListMemberAvailability",
  () => Promise.resolve({ found: false, devices: [] }),
);
// 新会话「在哪台设备上跑」：派发方案与项目默认设备。
export const ListNewSessionCandidates = windowBackedMock(
  "ListNewSessionCandidates",
  // 缺省：本机能跑（引擎配置留空，宿主回落到成员行上的后端类型）。
  () =>
    Promise.resolve({
      found: true,
      chosen: "sha256:local",
      chosenBy: "account_order",
      manualUnavailable: false,
      engine: { id: 0, name: "", runtime: "" },
      devices: [
        {
          fingerprint: "sha256:local",
          name: "",
          kind: "desktop",
          isSelf: true,
          eligible: true,
          chosen: true,
          projectPath: "",
        },
      ],
    }),
);
export const GetProjectDefaultDevice = windowBackedMock(
  "GetProjectDefaultDevice",
  () => Promise.resolve(""),
);
export const SetProjectDefaultDevice = windowBackedMock(
  "SetProjectDefaultDevice",
  () => Promise.resolve(),
);
export const GetMemberSkillCatalog = windowBackedMock(
  "GetMemberSkillCatalog",
  () =>
    Promise.resolve({
      runtime: "",
      supported: false,
      packs: [],
      invalidGrants: [],
      missingPacks: [],
    }),
);
export const ListDevicePrefs = windowBackedMock("ListDevicePrefs", () =>
  Promise.resolve({ items: [], localFirst: true }),
);
// Engine profile bindings (settings › 引擎配置) and the per-device / reach reads.
export const ListEngineProfiles = windowBackedMock("ListEngineProfiles", () =>
  Promise.resolve({ items: [] }),
);
export const GetEngineProfile = windowBackedMock("GetEngineProfile", () =>
  Promise.resolve({ item: undefined }),
);
export const CreateEngineProfile = windowBackedMock("CreateEngineProfile", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const UpdateEngineProfile = windowBackedMock("UpdateEngineProfile", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const DeleteEngineProfile = windowBackedMock("DeleteEngineProfile", () =>
  Promise.resolve({ references: { agents: [], departments: [] } }),
);
export const ListEngineProfileReferences = windowBackedMock(
  "ListEngineProfileReferences",
  () => Promise.resolve({ agents: [], departments: [] }),
);
export const SetAccountDefaultEngineProfile = windowBackedMock(
  "SetAccountDefaultEngineProfile",
  () => Promise.resolve({ item: { id: 1 } }),
);
export const CreateOpenClawEngineProfile = windowBackedMock(
  "CreateOpenClawEngineProfile",
  () => Promise.resolve({ item: { id: 1 } }),
);
export const UpdateOpenClawEngineProfile = windowBackedMock(
  "UpdateOpenClawEngineProfile",
  () => Promise.resolve({ item: { id: 1 } }),
);
export const TestOpenClawEngineProfile = windowBackedMock(
  "TestOpenClawEngineProfile",
  () => Promise.resolve({ ok: true, message: "" }),
);
export const ListEngineProfileCLIModels = windowBackedMock(
  "ListEngineProfileCLIModels",
  () =>
    Promise.resolve({
      models: [],
      effectiveValue: "",
      effectiveModelId: "",
      error: "",
    }),
);
export const ListEngineProfileAvailability = windowBackedMock(
  "ListEngineProfileAvailability",
  () => Promise.resolve({ found: false, devices: [] }),
);
export const GetLLMProviderReach = windowBackedMock("GetLLMProviderReach", () =>
  Promise.resolve({ mode: "any", devices: [] }),
);
export const SetLLMProviderReach = windowBackedMock("SetLLMProviderReach", () =>
  Promise.resolve({ mode: "any", devices: [] }),
);
export const ListDeviceFacts = windowBackedMock("ListDeviceFacts", () =>
  Promise.resolve([]),
);
export const TestEngineProfile = windowBackedMock("TestEngineProfile", () =>
  Promise.resolve({ ok: true, latencyMs: 0, message: "" }),
);
export const CancelTestEngineProfile = windowBackedMock(
  "CancelTestEngineProfile",
  () => Promise.resolve({ canceled: true }),
);
export const ResolveEngineProfileCLIPath = windowBackedMock(
  "ResolveEngineProfileCLIPath",
  () => Promise.resolve({ path: "", found: false }),
);
export const ListHermesAuthProviders = windowBackedMock(
  "ListHermesAuthProviders",
  () => Promise.resolve({ providers: [] }),
);
export const LoginHermes = windowBackedMock("LoginHermes", () =>
  Promise.resolve({ provider: "", userId: "" }),
);
export const LogoutHermes = windowBackedMock("LogoutHermes", () =>
  Promise.resolve({}),
);
export const GetEngineProfileCredentialStatus = windowBackedMock(
  "GetEngineProfileCredentialStatus",
  () =>
    Promise.resolve({
      openClawTokenSaved: false,
      hermesLoggedIn: false,
      hermesProvider: "",
      hermesUserId: "",
    }),
);
export const GetGatewayStatus = windowBackedMock("GetGatewayStatus", () =>
  Promise.resolve({ status: "stopped", listenURL: "", reason: "", routes: [] }),
);

// Organization bindings
export const LoadOrg = windowBackedMock("LoadOrg", () =>
  Promise.resolve({ departments: [], agents: [] }),
);
export const CreateDepartment = windowBackedMock("CreateDepartment", () =>
  Promise.resolve({ item: {} }),
);
export const UpdateDepartment = windowBackedMock("UpdateDepartment", () =>
  Promise.resolve({ item: {} }),
);
export const MoveDepartment = windowBackedMock("MoveDepartment", () =>
  Promise.resolve({ item: {} }),
);
export const DeleteDepartment = windowBackedMock("DeleteDepartment", () =>
  Promise.resolve({}),
);
export const CreateAgent = windowBackedMock("CreateAgent", () =>
  Promise.resolve({ item: {} }),
);
export const UpdateAgent = windowBackedMock("UpdateAgent", () =>
  Promise.resolve({ item: {} }),
);
export const MoveAgent = windowBackedMock("MoveAgent", () =>
  Promise.resolve({ item: {} }),
);
export const DeleteAgent = windowBackedMock("DeleteAgent", () =>
  Promise.resolve({}),
);
export const UploadAgentAvatar = windowBackedMock("UploadAgentAvatar", () =>
  Promise.resolve({ item: {} }),
);
export const DeleteAgentAvatar = windowBackedMock("DeleteAgentAvatar", () =>
  Promise.resolve({}),
);
export const ListAgentSkillPacks = windowBackedMock("ListAgentSkillPacks", () =>
  Promise.resolve({ packs: [] }),
);

// Chat and project bindings
export const ListChatAgents = windowBackedMock("ListChatAgents", () =>
  Promise.resolve({ agents: [] }),
);
export const ListChatAgentSessions = windowBackedMock(
  "ListChatAgentSessions",
  () => Promise.resolve({ sessions: [] }),
);
export const LoadChatSession = windowBackedMock("LoadChatSession", () =>
  Promise.resolve({ session: null, messages: [] }),
);
// 待处理卡片读取一条会话当前挂着的工具审批与提问。
export const PendingSessionWaiters = windowBackedMock(
  "PendingSessionWaiters",
  () => Promise.resolve({ toolPermissions: [], askUserQuestions: [] }),
);
export const MarkChatSessionRead = windowBackedMock("MarkChatSessionRead", () =>
  Promise.resolve({}),
);
export const ListSessionProcesses = windowBackedMock(
  "ListSessionProcesses",
  () => Promise.resolve({ processes: [] }),
);
export const KillSessionProcess = windowBackedMock("KillSessionProcess", () =>
  Promise.resolve(),
);
export const OpenSessionProcessPort = windowBackedMock(
  "OpenSessionProcessPort",
  () => Promise.resolve(""),
);
export const ProbeSessionWebPreview = windowBackedMock(
  "ProbeSessionWebPreview",
  (_sessionId: unknown, url: unknown) =>
    Promise.resolve({
      url,
      forwarded: false,
      embeddable: true,
      reason: "",
      detail: "",
    }),
);
export const ResolveLocalCommandScope = typedWindowBackedMock<
  [request: ResolveLocalCommandScopeRequest],
  Promise<LocalCommandScope>
>("ResolveLocalCommandScope", () =>
  missingWailsBinding("ResolveLocalCommandScope"),
);
export const EnsureChatSession = typedWindowBackedMock<
  [agentId: number, projectId: number],
  Promise<number>
>("EnsureChatSession", () => Promise.resolve(0));
export const TerminalRunCommand = typedWindowBackedMock<
  [
    terminalId: string,
    sessionId: number,
    command: string,
    cols: number,
    rows: number,
  ],
  Promise<TerminalRunCommandResponse>
>("TerminalRunCommand", () => missingWailsBinding("TerminalRunCommand"));
// Memory bindings (internal/app/memory.go) + the agent memory switch.
export const MemoryListByOwner = windowBackedMock(
  "MemoryListByOwner",
  (owner: unknown) =>
    Promise.resolve({
      owner,
      budget: 2000,
      usedChars: 0,
      carried: [],
      overBudget: [],
      archived: [],
      memoryEnabled: true,
    }),
);
export const MemoryCountsByOwner = windowBackedMock("MemoryCountsByOwner", () =>
  Promise.resolve([]),
);
export const MemoryCountOwned = windowBackedMock("MemoryCountOwned", () =>
  Promise.resolve(0),
);
export const MemoryRecentChanges = windowBackedMock("MemoryRecentChanges", () =>
  Promise.resolve([]),
);
export const MemorySearch = windowBackedMock("MemorySearch", () =>
  Promise.resolve([]),
);
export const MemoryVisible = windowBackedMock("MemoryVisible", () =>
  Promise.resolve({ layers: [] }),
);
export const MemoryCreate = windowBackedMock("MemoryCreate", () =>
  missingWailsBinding("MemoryCreate"),
);
export const MemoryUpdate = windowBackedMock("MemoryUpdate", () =>
  missingWailsBinding("MemoryUpdate"),
);
export const MemorySetPinned = windowBackedMock("MemorySetPinned", () =>
  missingWailsBinding("MemorySetPinned"),
);
export const MemoryArchive = windowBackedMock("MemoryArchive", () =>
  missingWailsBinding("MemoryArchive"),
);
export const MemoryUnarchive = windowBackedMock("MemoryUnarchive", () =>
  missingWailsBinding("MemoryUnarchive"),
);
export const MemoryRestorePrevious = windowBackedMock(
  "MemoryRestorePrevious",
  () => missingWailsBinding("MemoryRestorePrevious"),
);
export const MemoryMove = windowBackedMock("MemoryMove", () =>
  missingWailsBinding("MemoryMove"),
);
export const MemoryDelete = windowBackedMock("MemoryDelete", () =>
  missingWailsBinding("MemoryDelete"),
);
export const MemoryGet = windowBackedMock("MemoryGet", () =>
  Promise.resolve(null),
);
export const MemoryUndoWrite = windowBackedMock("MemoryUndoWrite", () =>
  missingWailsBinding("MemoryUndoWrite"),
);
export const MemoryEngineRestriction = windowBackedMock(
  "MemoryEngineRestriction",
  () => Promise.resolve(null),
);
export const SetAgentMemoryEnabled = windowBackedMock(
  "SetAgentMemoryEnabled",
  () => missingWailsBinding("SetAgentMemoryEnabled"),
);
export const ProjectListTree = windowBackedMock("ProjectListTree", () =>
  Promise.resolve([]),
);
export const ProjectGet = windowBackedMock("ProjectGet", () =>
  Promise.resolve({ item: null }),
);
export const ProjectLocationList = windowBackedMock("ProjectLocationList", () =>
  Promise.resolve([]),
);
export const ProjectCreate = windowBackedMock("ProjectCreate", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const ProjectUpdate = windowBackedMock("ProjectUpdate", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const ProjectDelete = windowBackedMock("ProjectDelete", () =>
  Promise.resolve({}),
);
export const ProjectReorder = windowBackedMock("ProjectReorder", () =>
  Promise.resolve({}),
);
export const ProjectAddMember = windowBackedMock("ProjectAddMember", () =>
  Promise.resolve({}),
);
export const ProjectRemoveMember = windowBackedMock("ProjectRemoveMember", () =>
  Promise.resolve({}),
);
export const ProjectMove = windowBackedMock("ProjectMove", () =>
  Promise.resolve({ item: { id: 1 } }),
);
export const ProjectSetLocalPath = windowBackedMock("ProjectSetLocalPath", () =>
  Promise.resolve({ id: 1 }),
);
export const ProjectClearLocalPath = windowBackedMock(
  "ProjectClearLocalPath",
  () => Promise.resolve({ id: 1 }),
);
export const ProjectMerge = windowBackedMock("ProjectMerge", () =>
  Promise.resolve({ id: 1 }),
);
export const ProjectMergePreview = windowBackedMock(
  "ProjectMergePreview",
  (sourceID, targetID) =>
    Promise.resolve({
      keep: { id: sourceID, name: "", parentPath: [], claimed: false },
      drop: { id: targetID, name: "", parentPath: [], claimed: false },
    }),
);

// Issue bindings
const emptyIssue = {
  id: 0,
  title: "",
  stage: "todo",
  labels: [],
  assigneeAgentID: 0,
  engineProfileId: 0,
  llmProviderKey: "",
  llmModelKey: "",
};
export const IssueList = windowBackedMock("IssueList", () =>
  Promise.resolve({
    issues: [],
    stageCounts: {},
    stageTotals: {},
    projectCounts: [],
  }),
);
export const IssueListLabels = windowBackedMock("IssueListLabels", () =>
  Promise.resolve([]),
);
export const IssueCreate = windowBackedMock("IssueCreate", () =>
  Promise.resolve({ ...emptyIssue }),
);
export const IssueUpdate = windowBackedMock("IssueUpdate", () =>
  Promise.resolve({ ...emptyIssue }),
);
export const IssueMove = windowBackedMock("IssueMove", () =>
  Promise.resolve({ ...emptyIssue }),
);
export const IssueDelete = windowBackedMock("IssueDelete", () =>
  Promise.resolve(undefined),
);
export const IssueCreateLabel = windowBackedMock("IssueCreateLabel", () =>
  Promise.resolve({ id: 0, name: "", tone: "gray", usageCount: 0 }),
);
export const IssueUpdateLabel = windowBackedMock("IssueUpdateLabel", () =>
  Promise.resolve({ id: 0, name: "", tone: "gray", usageCount: 0 }),
);
export const IssueDeleteLabel = windowBackedMock("IssueDeleteLabel", () =>
  Promise.resolve(undefined),
);

// 看板并入同步组的那条一次性说明：默认「不欠着」，要它出现的用例自己改返回。
export const SyncStatus = windowBackedMock("SyncStatus", () =>
  Promise.resolve({
    enabled: false,
    boardJoinNoticePending: false,
    versionMismatch: null,
  }),
);
export const SyncNow = windowBackedMock("SyncNow", () => Promise.resolve());
export const SyncAcknowledgeBoardJoinNotice = windowBackedMock(
  "SyncAcknowledgeBoardJoinNotice",
  () => Promise.resolve(undefined),
);

export const GetSessionCapabilities = windowBackedMock(
  "GetSessionCapabilities",
  () => Promise.resolve({ capabilities: [], permissionModeMeta: null }),
);
export const GetBackendCapabilities = windowBackedMock(
  "GetBackendCapabilities",
  () => Promise.resolve({ capabilities: [], permissionModeMeta: null }),
);
export const SetChatPermissionMode = windowBackedMock(
  "SetChatPermissionMode",
  () => Promise.resolve({}),
);

export const RemoteDeviceList = windowBackedMock("RemoteDeviceList", () =>
  Promise.resolve([]),
);
// R17 本机指纹判定:测试默认给一个非空指纹,用例可改返回以验证本机/他端两种分支。
export const RemoteDeviceFingerprint = windowBackedMock(
  "RemoteDeviceFingerprint",
  () => Promise.resolve("sha256:test-local-device"),
);
export const RemoteFsListDir = windowBackedMock("RemoteFsListDir", () =>
  Promise.resolve({ entries: [] }),
);
export const RemoteFsMkdir = windowBackedMock("RemoteFsMkdir", () =>
  Promise.resolve({}),
);

// Account login (internal/app/server.go) — used by RemoteDevicesPanel's
// login entry point / identity card via use-server-login.ts + login-dialog.tsx.
// Default is the fresh-install logged-out row; tests that exercise the login
// flow override these directly.
export const ServerGetState = windowBackedMock("ServerGetState", () =>
  Promise.resolve({
    ID: 1,
    ServerURL: "",
    DeviceID: 0,
    DeviceFingerprint: "",
    ServerUserID: 0,
    KeychainAccount: "",
    Updatetime: 0,
  }),
);
export const ServerOffline = windowBackedMock("ServerOffline", () =>
  Promise.resolve(false),
);
export const ServerCheckURL = windowBackedMock("ServerCheckURL", () =>
  Promise.resolve("dev"),
);
export const ServerStartLogin = windowBackedMock("ServerStartLogin", () =>
  missingWailsBinding("ServerStartLogin"),
);
export const ServerPollLoginToken = windowBackedMock(
  "ServerPollLoginToken",
  () => Promise.resolve(false),
);
export const ServerCancelLogin = windowBackedMock("ServerCancelLogin", () =>
  Promise.resolve(),
);
export const ServerLogout = windowBackedMock("ServerLogout", () =>
  Promise.resolve(),
);
// use-remote-devices.ts reads the account device list to decide which rows are
// 未登录账号. The default rejects like ServerStartLogin because ServerGetState's
// default is the logged-out row: a logged-out desktop cannot know the account
// list, and the hook treats that as known=false rather than marking every
// machine signed out.
export const ServerListDevices = windowBackedMock("ServerListDevices", () =>
  missingWailsBinding("ServerListDevices"),
);

// Data backup bindings
export const ExportData = windowBackedMock("ExportData", () =>
  Promise.resolve({ path: "", canceled: true, summary: {} }),
);
export const PreviewImportData = windowBackedMock("PreviewImportData", () =>
  Promise.resolve({
    format: "",
    version: 0,
    secretsIncluded: false,
    items: [],
  }),
);
export const ApplyImportData = windowBackedMock("ApplyImportData", () =>
  Promise.resolve({ counts: {} }),
);

// Quit confirmation — called when the user confirms quitting with active sessions.
export const ConfirmQuit = windowBackedMock("ConfirmQuit", () =>
  Promise.resolve(),
);

// Automation bindings（自动化页与侧栏监听）。默认返回空数据，测试按需经
// window.go.app.App.* 覆盖。
export const ListAutomations = windowBackedMock("ListAutomations", () =>
  Promise.resolve([]),
);
export const GetAutomation = windowBackedMock("GetAutomation", () =>
  Promise.resolve({ id: 0 }),
);
export const CreateAutomation = windowBackedMock("CreateAutomation", () =>
  Promise.resolve({ id: 0 }),
);
export const UpdateAutomation = windowBackedMock("UpdateAutomation", () =>
  Promise.resolve({ id: 0 }),
);
export const DeleteAutomation = windowBackedMock("DeleteAutomation", () =>
  Promise.resolve(),
);
export const SetAutomationEnabled = windowBackedMock(
  "SetAutomationEnabled",
  () => Promise.resolve({ id: 0 }),
);
export const RunAutomationNow = windowBackedMock("RunAutomationNow", () =>
  Promise.resolve({
    outcome: "started",
    runId: 0,
    status: "running",
    reason: "",
  }),
);
export const DryRunAutomation = windowBackedMock("DryRunAutomation", () =>
  Promise.resolve({
    exitCode: 0,
    durationMs: 0,
    timedOut: false,
    failed: false,
    reason: "",
    stdout: "",
    stderr: "",
    parseError: "",
    truncated: false,
    items: [],
    newCount: 0,
    prompt: "",
  }),
);
export const ListAutomationRuns = windowBackedMock("ListAutomationRuns", () =>
  Promise.resolve([]),
);
export const ProbeInterpreters = windowBackedMock("ProbeInterpreters", () =>
  Promise.resolve([]),
);
export const ListAutomationExecDevices = windowBackedMock(
  "ListAutomationExecDevices",
  () => Promise.resolve(null),
);
export const GetAutomationWebhook = windowBackedMock(
  "GetAutomationWebhook",
  () => Promise.resolve({ url: "", hasSecret: false }),
);
export const RotateAutomationWebhook = windowBackedMock(
  "RotateAutomationWebhook",
  () => Promise.resolve({ url: "", hasSecret: false }),
);
export const SetAutomationWebhookSecret = windowBackedMock(
  "SetAutomationWebhookSecret",
  () => Promise.resolve({ url: "", hasSecret: false }),
);

// File drop bindings
export const ChatReadDroppedImages = windowBackedMock(
  "ChatReadDroppedImages",
  () => Promise.resolve({ items: [] }),
);

// ctl skill bindings (Claude Code plugin + universal ~/.agents/skills directory
// for the ctl control channel). Default fallback mirrors the not-installed DTO
// shape; settings-page tests override GetCtlSkillStatus/InstallCtlSkill/
// UninstallCtlSkill via window.go.app.App.*.
const CTL_SKILL_NOT_INSTALLED = {
  pluginId: "agentre@agentre",
  pluginInstalled: false,
  pluginPath: "",
  universalInstalled: false,
  universalPath: "",
};
export const GetCtlSkillStatus = windowBackedMock("GetCtlSkillStatus", () =>
  Promise.resolve(CTL_SKILL_NOT_INSTALLED),
);
export const InstallCtlSkill = windowBackedMock("InstallCtlSkill", () =>
  Promise.resolve(CTL_SKILL_NOT_INSTALLED),
);
export const UninstallCtlSkill = windowBackedMock("UninstallCtlSkill", () =>
  Promise.resolve(CTL_SKILL_NOT_INSTALLED),
);

// Plugin & market bindings (PluginsPort + plugin page tool calls).
export const ListPlugins = windowBackedMock("ListPlugins", () =>
  Promise.resolve([]),
);
export const GetPlugin = windowBackedMock("GetPlugin", () =>
  Promise.resolve(null),
);
export const ListPluginDevices = windowBackedMock("ListPluginDevices", () =>
  Promise.resolve([]),
);
export const ListPluginAgents = windowBackedMock("ListPluginAgents", () =>
  Promise.resolve([]),
);
export const InspectPluginSource = windowBackedMock("InspectPluginSource", () =>
  Promise.resolve({
    key: "",
    name: "",
    version: "",
    needsConfig: [],
    permissions: [],
    source: { type: "git" },
  }),
);
export const AddPlugin = windowBackedMock("AddPlugin", () =>
  Promise.resolve({
    syncId: "",
    key: "",
    name: "",
    version: "",
    enabled: true,
    source: { type: "remote" },
    manifest: {},
    config: {},
    placement: { mode: "session" },
    toolModes: {},
    agentSyncIds: [],
    autoGrant: false,
    excludedAgentSyncIds: [],
    devices: [],
  }),
);
export const InstallFromMarket = windowBackedMock("InstallFromMarket", () =>
  Promise.resolve({}),
);
export const PreviewPluginUpdate = windowBackedMock("PreviewPluginUpdate", () =>
  Promise.resolve({ hasUpdate: false, changes: [] }),
);
export const UpdatePlugin = windowBackedMock("UpdatePlugin", () =>
  Promise.resolve({
    syncId: "",
    key: "",
    name: "",
    version: "",
    enabled: true,
    source: { type: "git" },
    manifest: {},
    config: {},
    placement: { mode: "session" },
    toolModes: {},
    agentSyncIds: [],
    autoGrant: false,
    excludedAgentSyncIds: [],
    devices: [],
  }),
);
export const UninstallPlugin = windowBackedMock("UninstallPlugin", () =>
  Promise.resolve(),
);
export const PatchPlugin = windowBackedMock("PatchPlugin", () =>
  Promise.resolve({
    syncId: "",
    key: "",
    name: "",
    version: "",
    enabled: true,
    source: { type: "remote" },
    manifest: {},
    config: {},
    placement: { mode: "session" },
    toolModes: {},
    agentSyncIds: [],
    autoGrant: false,
    excludedAgentSyncIds: [],
    devices: [],
  }),
);
export const RetryPluginAccountInstall = windowBackedMock(
  "RetryPluginAccountInstall",
  () =>
    Promise.resolve({
      syncId: "",
      key: "",
      name: "",
      version: "",
      enabled: true,
      source: { type: "remote" },
      manifest: {},
      config: {},
      placement: { mode: "session" },
      toolModes: {},
      agentSyncIds: [],
      autoGrant: false,
      excludedAgentSyncIds: [],
      devices: [],
    }),
);
export const SetPluginSecrets = windowBackedMock("SetPluginSecrets", () =>
  Promise.resolve(),
);
export const StartPluginOAuth = windowBackedMock("StartPluginOAuth", () =>
  Promise.resolve({}),
);
export const LogoutPluginOAuth = windowBackedMock("LogoutPluginOAuth", () =>
  Promise.resolve(),
);
export const RetryPluginDevice = windowBackedMock("RetryPluginDevice", () =>
  Promise.resolve(),
);
export const GetPluginDeviceLog = windowBackedMock("GetPluginDeviceLog", () =>
  Promise.resolve(""),
);
export const StartPluginBind = windowBackedMock("StartPluginBind", () =>
  Promise.resolve({ code: "", expiresAt: 0 }),
);
export const PollPluginBindStatus = windowBackedMock(
  "PollPluginBindStatus",
  () => Promise.resolve({ state: "waiting" }),
);
export const UnbindPluginPerson = windowBackedMock("UnbindPluginPerson", () =>
  Promise.resolve(),
);
export const ListPluginSources = windowBackedMock("ListPluginSources", () =>
  Promise.resolve([]),
);
export const AddPluginSource = windowBackedMock("AddPluginSource", () =>
  Promise.resolve({ syncId: "", name: "", url: "" }),
);
export const RemovePluginSource = windowBackedMock("RemovePluginSource", () =>
  Promise.resolve(),
);
export const GetPluginCatalog = windowBackedMock("GetPluginCatalog", () =>
  Promise.resolve({ items: [] }),
);
export const GetPluginCatalogItem = windowBackedMock(
  "GetPluginCatalogItem",
  () => Promise.resolve(null),
);
export const CallPluginPage = windowBackedMock("CallPluginPage", () =>
  Promise.resolve({ isError: false }),
);
export const ListPluginSurfaces = windowBackedMock("ListPluginSurfaces", () =>
  Promise.resolve([]),
);
export const ReadPluginUIFile = windowBackedMock("ReadPluginUIFile", () =>
  missingWailsBinding("ReadPluginUIFile"),
);
export const AttachPluginCallPage = windowBackedMock(
  "AttachPluginCallPage",
  () => Promise.resolve("test-page-id"),
);
export const OpenPluginCall = windowBackedMock("OpenPluginCall", () =>
  Promise.resolve({ heldOpen: false, maxMessageBytes: 256 * 1024 }),
);
export const SendPluginCall = windowBackedMock("SendPluginCall", () =>
  Promise.resolve(),
);
export const AckPluginCall = windowBackedMock("AckPluginCall", () =>
  Promise.resolve(),
);
export const CancelPluginCall = windowBackedMock("CancelPluginCall", () =>
  Promise.resolve(),
);

// App bindings (网页应用与程序应用管理、打开、授权与分享)
export const ListApps = windowBackedMock("ListApps", () => Promise.resolve([]));
export const GetApp = windowBackedMock("GetApp", () => Promise.resolve(null));
export const ListAppDevices = windowBackedMock("ListAppDevices", () =>
  Promise.resolve([]),
);
export const ListAppAgents = windowBackedMock("ListAppAgents", () =>
  Promise.resolve([]),
);
export const CreateWebApp = windowBackedMock("CreateWebApp", () =>
  Promise.resolve({
    id: "",
    name: "",
    kind: "web",
    state: "running",
    source: { type: "file" },
  }),
);
export const UpdateWebApp = windowBackedMock("UpdateWebApp", () =>
  Promise.resolve({
    id: "",
    name: "",
    kind: "web",
    state: "running",
    source: { type: "file" },
  }),
);
export const DeleteWebApp = windowBackedMock("DeleteWebApp", () =>
  Promise.resolve(),
);
export const RegisterDirectoryApp = windowBackedMock(
  "RegisterDirectoryApp",
  () =>
    Promise.resolve({
      id: "",
      name: "",
      kind: "program",
      state: "running",
      source: { type: "directory" },
    }),
);
export const InstallAppFromMarket = windowBackedMock(
  "InstallAppFromMarket",
  () =>
    Promise.resolve({
      id: "",
      name: "",
      kind: "program",
      state: "running",
      source: { type: "market", managed: true },
    }),
);
export const ControlApp = windowBackedMock("ControlApp", () =>
  Promise.resolve({
    id: "",
    name: "",
    kind: "program",
    state: "running",
    source: { type: "directory" },
  }),
);
export const DeleteApp = windowBackedMock("DeleteApp", () => Promise.resolve());
export const UpdateApp = windowBackedMock("UpdateApp", () =>
  Promise.resolve({
    id: "",
    name: "",
    kind: "program",
    state: "running",
    source: { type: "directory" },
  }),
);
export const SetAppSecrets = windowBackedMock("SetAppSecrets", () =>
  Promise.resolve(),
);
export const GetAppLog = windowBackedMock("GetAppLog", () =>
  Promise.resolve(""),
);
export const AnswerAppAgentAccess = windowBackedMock(
  "AnswerAppAgentAccess",
  () =>
    Promise.resolve({
      id: "",
      name: "",
      kind: "program",
      state: "running",
      source: { type: "directory" },
    }),
);
export const PendingAppAgentAccessRequests = windowBackedMock(
  "PendingAppAgentAccessRequests",
  () => Promise.resolve([]),
);
export const ListAppSessions = windowBackedMock("ListAppSessions", () =>
  Promise.resolve([]),
);
export const OpenApp = windowBackedMock("OpenApp", () =>
  Promise.resolve({ kind: "program", url: "" }),
);
export const GetAppShare = windowBackedMock("GetAppShare", () =>
  Promise.resolve({
    enabled: false,
    hasPassword: false,
    expiry: "never",
    openCount: 0,
  }),
);
export const UpdateAppShare = windowBackedMock("UpdateAppShare", () =>
  Promise.resolve({
    enabled: false,
    hasPassword: false,
    expiry: "never",
    openCount: 0,
  }),
);
export const RotateAppShare = windowBackedMock("RotateAppShare", () =>
  Promise.resolve({
    enabled: false,
    hasPassword: false,
    expiry: "never",
    openCount: 0,
  }),
);
export const RefreshWebAppShare = windowBackedMock("RefreshWebAppShare", () =>
  Promise.resolve({
    enabled: false,
    hasPassword: false,
    expiry: "never",
    openCount: 0,
  }),
);
export const UsageOverview = windowBackedMock("UsageOverview", () =>
  missingWailsBinding("UsageOverview"),
);
export const UsageBill = windowBackedMock("UsageBill", () =>
  missingWailsBinding("UsageBill"),
);
export const AccountUsageOverview = windowBackedMock(
  "AccountUsageOverview",
  () => missingWailsBinding("AccountUsageOverview"),
);
export const AccountUsageBill = windowBackedMock("AccountUsageBill", () =>
  missingWailsBinding("AccountUsageBill"),
);
export const RefreshModelCatalog = windowBackedMock("RefreshModelCatalog", () =>
  Promise.resolve(),
);
export const UsagePrices = windowBackedMock("UsagePrices", () =>
  missingWailsBinding("UsagePrices"),
);
export const PreviewPriceSeries = windowBackedMock("PreviewPriceSeries", () =>
  missingWailsBinding("PreviewPriceSeries"),
);
export const SetModelPrice = windowBackedMock("SetModelPrice", () =>
  missingWailsBinding("SetModelPrice"),
);
export const ClearModelPrice = windowBackedMock("ClearModelPrice", () =>
  missingWailsBinding("ClearModelPrice"),
);
