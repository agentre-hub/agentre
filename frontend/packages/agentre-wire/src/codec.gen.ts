/**
 * wire 协议帧类型与编解码:与 wire.go 的 JSON tag 逐字段同构。
 *
 * 本文件由 Go 生成器产出,**不要手改** —— 手改会被下一次重新生成覆盖,
 * 而且 TestGeneratedTSFresh 会立刻变红。
 *
 * 真理源:  internal/pkg/agentruntime/runtimes/remote/wire/wire.go
 * 生成器:  internal/pkg/agentruntime/runtimes/remote/wire/tsgen_test.go
 * 重新生成:
 *
 *   WIRE_TS_WRITE=1 go test ./internal/pkg/agentruntime/runtimes/remote/wire/ -run TestWriteTSCodec
 *
 * 边界:wire 包**之外**的类型一律映射成 unknown。它们大多没有 JSON tag
 * (按 Go 字段名裸序列化,如 agentruntime.MCPServerSpec 的 Name/URL),
 * TS 侧从未为它们建过类型;追进去等于凭空发明一份新契约。
 *
 * 格式:生成器直接输出 Prettier(printWidth 80,本仓默认配置)的形态,
 * 与手写代码同一套 ESLint 规则,没有整文件豁免。格式化是产物的一部分 ——
 * 若放到生成之后当外部工序,「重新生成 → 逐字节比对」的守卫会永久误报。
 */

import {
  type WireObject,
  decodeWire,
  encodeWire,
  optArr,
  optArrOf,
  optBool,
  optNum,
  optObj,
  optOf,
  optStr,
  reqArrOf,
  reqBool,
  reqNum,
  reqStr,
} from "./runtime";

/**
 * ModelSummary describes a single model configured for a daemon provider.
 * Non-sensitive：只含稳定 key / 实际 model id / 展示名 / 启用态，绝不含凭证。
 */
export interface ModelSummary extends WireObject {
  key: string;
  modelId: string;
  name?: string;
  enabled: boolean;
}

export function decodeModelSummary(v: unknown): ModelSummary {
  return decodeWire<ModelSummary>(v, "ModelSummary", (o) => {
    o.key = reqStr(o.key, "ModelSummary.key");
    o.modelId = reqStr(o.modelId, "ModelSummary.modelId");
    o.name = optStr(o.name, "ModelSummary.name");
    o.enabled = reqBool(o.enabled, "ModelSummary.enabled");
  });
}

export function encodeModelSummary(v: ModelSummary): string {
  return encodeWire(v);
}

/**
 * ProviderSummary describes a single LLM provider configured in the daemon
 * state. Returned by health.ping so desktop watcher can render sync status.
 * 只含非敏感字段：Provider/Model 的稳定 key + 展示名 + 实际 model id；
 * APIKey / BaseURL 永不进这条目录（凭证执行侧本地化）。
 */
export interface ProviderSummary extends WireObject {
  key: string;
  name: string;
  type: string;
  defaultModelKey?: string;
  models?: ModelSummary[];
}

export function decodeProviderSummary(v: unknown): ProviderSummary {
  return decodeWire<ProviderSummary>(v, "ProviderSummary", (o) => {
    o.key = reqStr(o.key, "ProviderSummary.key");
    o.name = reqStr(o.name, "ProviderSummary.name");
    o.type = reqStr(o.type, "ProviderSummary.type");
    o.defaultModelKey = optStr(
      o.defaultModelKey,
      "ProviderSummary.defaultModelKey",
    );
    o.models = optArrOf(o.models, "ProviderSummary.models", decodeModelSummary);
  });
}

export function encodeProviderSummary(v: ProviderSummary): string {
  return encodeWire(v);
}

/**
 * OK 大部分 mutating 方法不需要返回值,统一返这个空 struct 表示成功。
 * 是「成功无 payload」。
 */
export type OK = WireObject;

export function decodeOK(v: unknown): OK {
  return decodeWire<OK>(v, "OK", () => {});
}

export function encodeOK(v: OK): string {
  return encodeWire(v);
}

/**
 * PeerSessionControlResult reports that another endpoint won the race to answer
 * a pending ask or tool permission. The zero value means this answer was the
 * one that took effect.
 */
export interface PeerSessionControlResult extends WireObject {
  alreadyHandled?: boolean;
}

export function decodePeerSessionControlResult(
  v: unknown,
): PeerSessionControlResult {
  return decodeWire<PeerSessionControlResult>(
    v,
    "PeerSessionControlResult",
    (o) => {
      o.alreadyHandled = optBool(
        o.alreadyHandled,
        "PeerSessionControlResult.alreadyHandled",
      );
    },
  );
}

export function encodePeerSessionControlResult(
  v: PeerSessionControlResult,
): string {
  return encodeWire(v);
}

export interface GoalParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  agentId?: number;

  /**
   * AgentSyncID 与 RunParams.AgentSyncID 同形同义：对端在 cwd 为空时按它命名兜底
   * 工作目录。有它就不发 AgentID —— 那是发起端的本地自增主键，跨机会撞号。
   */
  agentSyncId?: string;
  providerSessionId: string;
  backend?: unknown;
  cwd?: string;
  objective?: string;
  status?: string;
  tokenBudget?: number;

  /**
   * LLMProviderKey / LLMModelKey 与 RunParams 同形（决策 11）：goal 与 turn 共用
   * 同一个 CLI 会话池，两边解析不一致会让启动期比对键反复翻转。daemon 按这组
   * key 从自家目录解析，wire 永不携带 APIKey / BaseURL / Provider 行正文。
   */
  llmProviderKey?: string;
  llmModelKey?: string;
}

export function decodeGoalParams(v: unknown): GoalParams {
  return decodeWire<GoalParams>(v, "GoalParams", (o) => {
    o.conversationId = reqStr(o.conversationId, "GoalParams.conversationId");
    o.peerFingerprint = optStr(o.peerFingerprint, "GoalParams.peerFingerprint");
    o.agentId = optNum(o.agentId, "GoalParams.agentId");
    o.agentSyncId = optStr(o.agentSyncId, "GoalParams.agentSyncId");
    o.providerSessionId = reqStr(
      o.providerSessionId,
      "GoalParams.providerSessionId",
    );
    o.cwd = optStr(o.cwd, "GoalParams.cwd");
    o.objective = optStr(o.objective, "GoalParams.objective");
    o.status = optStr(o.status, "GoalParams.status");
    o.tokenBudget = optNum(o.tokenBudget, "GoalParams.tokenBudget");
    o.llmProviderKey = optStr(o.llmProviderKey, "GoalParams.llmProviderKey");
    o.llmModelKey = optStr(o.llmModelKey, "GoalParams.llmModelKey");
  });
}

export function encodeGoalParams(v: GoalParams): string {
  return encodeWire(v);
}

export interface GoalResult extends WireObject {
  goal?: unknown;
}

export function decodeGoalResult(v: unknown): GoalResult {
  return decodeWire<GoalResult>(v, "GoalResult", () => {});
}

export function encodeGoalResult(v: GoalResult): string {
  return encodeWire(v);
}

export interface GoalClearResult extends WireObject {
  cleared: boolean;
}

export function decodeGoalClearResult(v: unknown): GoalClearResult {
  return decodeWire<GoalClearResult>(v, "GoalClearResult", (o) => {
    o.cleared = reqBool(o.cleared, "GoalClearResult.cleared");
  });
}

export function encodeGoalClearResult(v: GoalClearResult): string {
  return encodeWire(v);
}

/** CapabilitiesParams 按 BackendType 查 daemon 端 runtime 的能力矩阵。 */
export interface CapabilitiesParams extends WireObject {
  backendType: string;

  /**
   * ConversationID 非空时 CapabilitiesResult.Delivery 按这条会话答;执行端此刻不认识它,
   * 就按这个后端通常的情况答。
   */
  conversationId?: string;
}

export function decodeCapabilitiesParams(v: unknown): CapabilitiesParams {
  return decodeWire<CapabilitiesParams>(v, "CapabilitiesParams", (o) => {
    o.backendType = reqStr(o.backendType, "CapabilitiesParams.backendType");
    o.conversationId = optStr(
      o.conversationId,
      "CapabilitiesParams.conversationId",
    );
  });
}

export function encodeCapabilitiesParams(v: CapabilitiesParams): string {
  return encodeWire(v);
}

/** CapabilitiesResult 直接透传 capability.Capabilities — 含 Set 映射 + PermissionModeMeta。 */
export interface CapabilitiesResult extends WireObject {
  capabilities: unknown;

  /** Delivery 是运行中发的消息能用哪些送达方式。 */
  delivery: unknown;
}

export function decodeCapabilitiesResult(v: unknown): CapabilitiesResult {
  return decodeWire<CapabilitiesResult>(v, "CapabilitiesResult", () => {});
}

export function encodeCapabilitiesResult(v: CapabilitiesResult): string {
  return encodeWire(v);
}

/**
 * HistoryMessageWire 是 agentruntime.HistoryMessage 的 wire 镜像。blocks 字段
 * 走 blocks.StoredBlock(已经是 discriminated envelope)。
 */
export interface HistoryMessageWire extends WireObject {
  role: string;
  blocks?: unknown[];
}

export function decodeHistoryMessageWire(v: unknown): HistoryMessageWire {
  return decodeWire<HistoryMessageWire>(v, "HistoryMessageWire", (o) => {
    o.role = reqStr(o.role, "HistoryMessageWire.role");
    o.blocks = optArr(o.blocks, "HistoryMessageWire.blocks");
  });
}

export function encodeHistoryMessageWire(v: HistoryMessageWire): string {
  return encodeWire(v);
}

/**
 * RunParams 是 runtime.run 的请求体。镜像 agentruntime.RunRequest 跨进程需要的
 * 字段子集。Backend 用 json.RawMessage 透传,避免 wire 层硬依赖 entity 内部结构。
 *
 * 故意没有 Provider / GatewayURL / GatewayToken:
 *   - Provider 含明文 APIKey,desktop 不该每个 turn 越线漂移到远端 daemon;
 *   - GatewayURL/Token 来自 desktop 本机 127.0.0.1,在 daemon 主机上根本拨不到。
 *
 * daemon 端 handlers/runtime.go 在 Run 入口处自己用 ProviderLookup + 自家
 * Gateway 解出这三者,desktop 端 chat_svc.runTurn 检 be.IsRemote() 后也不再填。
 */
export interface RunParams extends WireObject {
  backend: unknown;
  agentId: number;
  conversationId: string;

  /**
   * PeerFingerprint 点名这一轮要落在**哪个对端**名下的那条会话上(R9)。会话键是
   * (发起端指纹, 会话 id),而清单(SessionSummary.PeerFingerprint)是客户端学 origin
   * 的唯一来源;省略 = 调用方自己的对端,与控制族(attach / pull / abort / submit)
   * 同一条 ResolveSessionPeer 约定 —— 点名别人的 origin 是账号级能力,配对身份点名
   * 一律被拒。不点名地给别人的会话开新一轮,会在调用方名下另建一条同号会话:上下文
   * (决策 8 的 provider_session_id)续不上,事件也落到另一条会话的转录里,发起端与
   * 它的其余订阅者一条都收不到(R6 / R18 的前提)。
   */
  peerFingerprint?: string;
  cwd?: string;

  /**
   * Title 是该会话此刻的标题(R7)。桌面端每轮携带当前值,daemon 幂等覆盖;调用方
   * 不带这一格时保持空串。改名后最多滞后一轮生效。
   */
  title?: string;

  /**
   * AgentSyncID 是该会话所属 Agent 的账号级同步标识(块 1,决策 3 的 ULID,不是本地
   * 自增 agent_id)。会话列表按它解析 Agent 名与头像(R5)。
   */
  agentSyncId?: string;

  /**
   * ProjectSyncID 是该会话所属项目的账号级同步标识。它与 AgentSyncID 同批携带、
   * 由 daemon 幂等覆盖。
   *
   * 之所以要发起端报而不是让服务端从 cwd 推:日活跃统计按项目分组,而那条通道只
   * 上行计数、不上行任何路径 —— 推不出来。空串 = 这一轮不属于任何项目,不是
   * 「未知待推导」。
   */
  projectSyncId?: string;
  systemPrompt?: string;
  providerSessionId?: string;

  /**
   * FreshSession 声明这一轮**必须起全新会话**:即使 daemon 在自家落库里存了这条会话
   * 的 provider_session_id,也不许续(挂账修复,2026-08-11)。决策 8 之后「空
   * ProviderSessionID」的语义被重载成「用落库那份续话」,而 regenerate 与 provider 会话
   * 失效恢复这两条路径的空字段本意是「全新」—— 两者在 wire 上不可区分,daemon 拿旧 id
   * 顶掉:regenerate 退化成续旧上下文、gone 恢复永远撞同一个失效 id。本字段是那个
   * 「全新」意图的显式出口。三种取值:ProviderSessionID 非空 = resume;空 +
   * FreshSession=false(缺省)= 决策 8 续话(daemon 续落库那份);空 + FreshSession=true
   * = 全新,忽略落库。浏览器续话不置它;桌面端在本地 sess.ProviderSessionID 为空时置它。
   */
  freshSession?: boolean;
  userText?: string;
  userBlocks?: unknown[];
  history?: HistoryMessageWire[];
  compact?: boolean;
  forkAnchor?: string;

  /**
   * ForkSession = true 时这一轮从 ProviderSessionID 派生出一个**新的 provider 会话**，
   * 原会话不得被改写（与 agentruntime.RunRequest.ForkSession 同一语义）：ProviderSessionID
   * 在这一轮是**来源**会话，ForkAnchor 是分叉点，空 = 整段。只在分支对话的首轮置位；
   * 忽略这一格的执行端会把这一轮续写进原会话，所以协议版本随之抬升。
   */
  forkSession?: boolean;
  permissionMode?: string;
  collaborationMode?: string;

  /**
   * MCPServers 注入给 runtime 的 MCP tool server（org/subagent/hook 工具等）。漏传会让
   * 远程后端的 launch-time MCP 注入失效，故必须随 wire 过线。
   */
  mcpServers?: unknown[];

  /**
   * EnabledPlugins 注入给 runtime 的 per-agent plugin/skill-pack 覆盖。漏传会让
   * 远程 CapSkills 后端展示可配置但实际继承全局配置。
   */
  enabledPlugins?: Record<string, boolean>;

  /**
   * LLMProviderKey 是 desktop 端关联的 provider stable key（UUID）。
   * daemon 用它做 ProviderLookup（FindByKey），不需要 desktop 越线传 APIKey。
   * 决策 9 后它携带 effectiveProviderKey（会话 provider_key 优先），daemon 自解。
   */
  llmProviderKey?: string;

  /**
   * LLMModelKey 是执行侧目标的稳定 ModelKey（决策 11）：空 = provider-default
   * （daemon 解析该 Provider 当前默认模型），非空 = fixed-model（daemon 精确解析
   * 该模型，缺失或停用一律严格拒绝，绝不静默降级为默认模型）。
   */
  llmModelKey?: string;

  /**
   * ContextWindow 是桌面端给这一轮的供应商模型解析出的上下文窗口（用户填的，否则取自桌面端
   * 当前的模型资料）。执行端以它为准，用量条的上限与 CLI 自动压缩用的才是同一个数。0 = 没有
   * 绑供应商、桌面端不知道、或不是桌面端发起，由执行端照同一规则用自己的资料解析。
   */
  contextWindow?: number;

  /**
   * ReasoningEffort 是本轮的**有效**思考力度(会话覆盖 > 后端配置,由发起端的那一个
   * 边界函数合成),与 LLMProviderKey / LLMModelKey 同形单列过线。
   *
   * 它不塞进 Backend 负载:浏览器端派发时送出的负载只有一个 {type} 空壳,力度在那条
   * 路径上恒为空(spec 2026-09-01 决策 4)。
   *
   * 空串在这里是「调用方什么都没说」,**不是**「用户选了默认档」:执行侧取值时
   * run 参数非空优先、为空回落 backend 负载里的力度(硬不变量 6)。留空的是没有会话级
   * 覆盖的轮次,以及尚未接线该字段的浏览器派发。会话真的改回「跟随后端配置」时,
   * 发起端合成出来的仍是后端配置那个值,两者不冲突。
   */
  reasoningEffort?: string;

  /** CLIModelMode/CLIModel 原样承载会话三态；空值表示跟随 Agent，不补后端默认。 */
  cliModelMode?: string;
  cliModel?: string;

  /**
   * SourceDevice / SourceDeviceName 是「开新一轮」发起方的设备身份（R18/R19）。
   * 浏览器**每轮**随 runtime.run 声明自己的设备指纹与显示名（如「Chrome · macOS」）：
   * 握手（auth.account）只带指纹、不带显示名，而 R19 要的是「人能认出的名字」，所以
   * 名字走这里而不是握手。宿主据此把来源盖进**用户那一行**（transcript.StampUserMessageSource），
   * 它随该行的持久帧投影给同一条会话的其余订阅者，转录里因此看得出「这句话是谁发的」，
   * 补齐重放出来的那一份也一样。桌面端自己发消息不传这两个字段 → 不盖来源，单端界面
   * 零变化（R17 既有承诺不变）。
   */
  sourceDevice?: string;
  sourceDeviceName?: string;

  /**
   * OriginatorServerURL / OriginatorAccountID 是发起这一轮的桌面端此刻登录的服务器与账号,
   * 没登录时两格都空。执行端登录着就由它自己上报这一轮的用量,除非这里报出的是另一个账号;
   * 那时与执行端没登录时一样,由发起方代报。直连配对的连接上没有账号身份,所以要随请求带。只用来选谁上报,不是授权依据。
   */
  originatorServerUrl?: string;
  originatorAccountId?: string;

  /**
   * DesktopCtlToken / DesktopSessionID 是发起这一轮的桌面端签给本会话的 agrctl
   * 会话级 token(绑定 (agent, 桌面会话),用桌面进程级密钥签)与它绑定的桌面本地
   * 会话 id(spec 2026-09-22「Routing and approval」会话级 token)。两者成对:
   * token 为空时 id 为 0。agentred 不验它,只在它的 ctl 代理把 agrctl 调用经同一条
   * 连接转回拥有会话的桌面端时带上,由桌面端校验;空 = 这一轮不是会签 ctl token
   * 的桌面端发的(浏览器/控制台派发),会话在 agrctl 路由上不归桌面端。
   * token 是密钥:永远不进日志。
   */
  desktopCtlToken?: string;
  desktopSessionId?: number;

  /**
   * EngineProfileID 点名这一轮跑在哪份引擎配置上（spec 2026-11-25 决策 10：会话钉住的那份）。
   * 非零时 Backend 就是这份配置摊成的后端视图（设置是本轮的有效值，带着目标设备上这种运行时
   * 的 CLI 路径），线上据此另带一份不含设备的引擎配置与单列的 CLI 路径；0 = 这一轮只有
   * Backend（浏览器派发、钉在旧后端行上的会话）。
   */
  engineProfileId?: number;

  /**
   * EngineProfileSyncID 是桌面端派到另一台桌面端的新会话点名的「这次改用」引擎配置的账号级
   * 同步身份（两台机器的本地 ID 不同，只有同步身份能对上）。接收方复核自己对「成员 + 这份
   * 配置 + 项目」通过派发后照此钉住执行，绝不重挑；空 = 成员生效的那份。
   */
  engineProfileSyncId?: string;

  /** Origin 标记本轮由哪个应用或插件回调发起；nil 表示用户本人直接发起。 */
  origin?: unknown;

  /** SurfaceReplies 说明这条消息回答的是哪几段由界面插件显示的内容。 */
  surfaceReplies?: unknown[];
}

export function decodeRunParams(v: unknown): RunParams {
  return decodeWire<RunParams>(v, "RunParams", (o) => {
    o.agentId = reqNum(o.agentId, "RunParams.agentId");
    o.conversationId = reqStr(o.conversationId, "RunParams.conversationId");
    o.peerFingerprint = optStr(o.peerFingerprint, "RunParams.peerFingerprint");
    o.cwd = optStr(o.cwd, "RunParams.cwd");
    o.title = optStr(o.title, "RunParams.title");
    o.agentSyncId = optStr(o.agentSyncId, "RunParams.agentSyncId");
    o.projectSyncId = optStr(o.projectSyncId, "RunParams.projectSyncId");
    o.systemPrompt = optStr(o.systemPrompt, "RunParams.systemPrompt");
    o.providerSessionId = optStr(
      o.providerSessionId,
      "RunParams.providerSessionId",
    );
    o.freshSession = optBool(o.freshSession, "RunParams.freshSession");
    o.userText = optStr(o.userText, "RunParams.userText");
    o.userBlocks = optArr(o.userBlocks, "RunParams.userBlocks");
    o.history = optArrOf(
      o.history,
      "RunParams.history",
      decodeHistoryMessageWire,
    );
    o.compact = optBool(o.compact, "RunParams.compact");
    o.forkAnchor = optStr(o.forkAnchor, "RunParams.forkAnchor");
    o.forkSession = optBool(o.forkSession, "RunParams.forkSession");
    o.permissionMode = optStr(o.permissionMode, "RunParams.permissionMode");
    o.collaborationMode = optStr(
      o.collaborationMode,
      "RunParams.collaborationMode",
    );
    o.mcpServers = optArr(o.mcpServers, "RunParams.mcpServers");
    o.enabledPlugins = optObj(o.enabledPlugins, "RunParams.enabledPlugins");
    o.llmProviderKey = optStr(o.llmProviderKey, "RunParams.llmProviderKey");
    o.llmModelKey = optStr(o.llmModelKey, "RunParams.llmModelKey");
    o.contextWindow = optNum(o.contextWindow, "RunParams.contextWindow");
    o.reasoningEffort = optStr(o.reasoningEffort, "RunParams.reasoningEffort");
    o.cliModelMode = optStr(o.cliModelMode, "RunParams.cliModelMode");
    o.cliModel = optStr(o.cliModel, "RunParams.cliModel");
    o.sourceDevice = optStr(o.sourceDevice, "RunParams.sourceDevice");
    o.sourceDeviceName = optStr(
      o.sourceDeviceName,
      "RunParams.sourceDeviceName",
    );
    o.originatorServerUrl = optStr(
      o.originatorServerUrl,
      "RunParams.originatorServerUrl",
    );
    o.originatorAccountId = optStr(
      o.originatorAccountId,
      "RunParams.originatorAccountId",
    );
    o.desktopCtlToken = optStr(o.desktopCtlToken, "RunParams.desktopCtlToken");
    o.desktopSessionId = optNum(
      o.desktopSessionId,
      "RunParams.desktopSessionId",
    );
    o.engineProfileId = optNum(o.engineProfileId, "RunParams.engineProfileId");
    o.engineProfileSyncId = optStr(
      o.engineProfileSyncId,
      "RunParams.engineProfileSyncId",
    );
    o.surfaceReplies = optArr(o.surfaceReplies, "RunParams.surfaceReplies");
  });
}

export function encodeRunParams(v: RunParams): string {
  return encodeWire(v);
}

/**
 * MCPProxyRequest 是 daemon→desktop 隧道里一次 MCP HTTP 请求的封装。daemon 把 CLI 子进程
 * 打到 daemon 本地 /mcp/* 的请求原样装包发回 desktop;desktop 用本机真 gateway 重放。
 * MCP-over-HTTP 是纯请求/应答(server→client SSE 被 handler 405 掉),所以单帧封装即可。
 */
export interface MCPProxyRequest extends WireObject {
  /** 如 /mcp/org/ */
  path: string;

  /** HTTP 方法(POST/GET/...) */
  method: string;

  /** 含 Authorization: Bearer <token> */
  headers?: Record<string, string[]>;

  /** MCP JSON-RPC HTTP body */
  body?: string;
}

export function decodeMCPProxyRequest(v: unknown): MCPProxyRequest {
  return decodeWire<MCPProxyRequest>(v, "MCPProxyRequest", (o) => {
    o.path = reqStr(o.path, "MCPProxyRequest.path");
    o.method = reqStr(o.method, "MCPProxyRequest.method");
    o.headers = optObj(o.headers, "MCPProxyRequest.headers");
    o.body = optStr(o.body, "MCPProxyRequest.body");
  });
}

export function encodeMCPProxyRequest(v: MCPProxyRequest): string {
  return encodeWire(v);
}

/** MCPProxyResponse 是 desktop 重放 MCPProxyRequest 后的 HTTP 应答封装。 */
export interface MCPProxyResponse extends WireObject {
  status: number;
  headers?: Record<string, string[]>;
  body?: string;
}

export function decodeMCPProxyResponse(v: unknown): MCPProxyResponse {
  return decodeWire<MCPProxyResponse>(v, "MCPProxyResponse", (o) => {
    o.status = reqNum(o.status, "MCPProxyResponse.status");
    o.headers = optObj(o.headers, "MCPProxyResponse.headers");
    o.body = optStr(o.body, "MCPProxyResponse.body");
  });
}

export function encodeMCPProxyResponse(v: MCPProxyResponse): string {
  return encodeWire(v);
}

/**
 * RunAck 是 runtime.run 的同步返回,只回 echo 客户端传的 sessionID 供它确认。
 * 真实 events 走 NotifyEvent 异步推;终态 RunResult 走 NotifyRunResultDone。
 *
 * ProviderSessionID 是 runtime 在事件流开始前已经确认的 provider 原生
 * Session 身份（当前由 Pi Agent 使用），让 desktop 可在流结束前持久化。
 *
 * LaunchPermissionMode 是 daemon 端 runtime spawn CLI 子进程实际下发的
 * --permission-mode 值(claudecode 专用)。同步随 ack 回来,客户端立即写入
 * RunResult.LaunchPermissionMode,让 chat_svc 在主进程侧持久化到
 * session.PermissionModeAtLaunch。空串 = runtime 未指定(其它 backend / 复
 * 用现有 CLI 进程)。
 *
 * ProviderFallbackKey 是决策 9 的回退信号:wire 带 effectiveProviderKey(会话
 * provider_key 优先),daemon 自解时该 key 缺失/非 active → 回退 agent 绑定(或 CLI
 * 登录态)执行,并把被回退的 key 放进此字段回传。非空时桌面端据此追加一条持久
 * notice(与本地 Q3 一致);空串 = 未回退。
 */
export interface RunAck extends WireObject {
  conversationId: string;
  providerSessionId?: string;
  launchPermissionMode?: string;
  providerFallbackKey?: string;

  /**
   * UserMessageSeq 是本轮用户消息的**最高持久帧号**。发起方据它把游标推进到
   * 「我已经持有的内容」,补齐于是不再把这条它自己写下的用户消息交回来
   * (spec 2026-09-07 决策 1)。一条用户消息可能不止一个块,所以是最高的那个号。
   *
   * 0 = 宿主没给:拒绝该轮、落库前失败,或对端是不认这一格的旧构建。发起方此时
   * 不推进游标 —— 行为退回本轮之前,而不是推进到一个它并不持有的位置。
   */
  userMessageSeq?: number;

  /**
   * UserMessageMinSeq 是同一条用户消息的**最低持久帧号**。带附件的一条用户消息占
   * 不止一帧,只有最高号时闸门(「号正好接在游标之后才推进」)再也不成立 —— 带附件
   * 的那一轮于是退回补齐重放自己提问的老毛病。发起方拿这一格比闸门、拿
   * UserMessageSeq 定落点(spec 2026-09-07-host-transcript-user-input 决策 4)。
   *
   * 只占一帧时它等于 UserMessageSeq。0 与 UserMessageSeq 的 0 同一条处置:不推进。
   */
  userMessageMinSeq?: number;
}

export function decodeRunAck(v: unknown): RunAck {
  return decodeWire<RunAck>(v, "RunAck", (o) => {
    o.conversationId = reqStr(o.conversationId, "RunAck.conversationId");
    o.providerSessionId = optStr(
      o.providerSessionId,
      "RunAck.providerSessionId",
    );
    o.launchPermissionMode = optStr(
      o.launchPermissionMode,
      "RunAck.launchPermissionMode",
    );
    o.providerFallbackKey = optStr(
      o.providerFallbackKey,
      "RunAck.providerFallbackKey",
    );
    o.userMessageSeq = optNum(o.userMessageSeq, "RunAck.userMessageSeq");
    o.userMessageMinSeq = optNum(
      o.userMessageMinSeq,
      "RunAck.userMessageMinSeq",
    );
  });
}

export function encodeRunAck(v: RunAck): string {
  return encodeWire(v);
}

/**
 * SteerParams 等同 agentruntime.Steerer.Steer 的入参;ChangeMode 时等同
 * agentruntime.SteerModeChanger.ChangeSteerMode 的入参。
 */
export interface SteerParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  queuedId?: string;
  text: string;
  surfaceReplies?: unknown[];

  /** UserBlocks 是这条消息的附件,约定同 RunParams.UserBlocks(可以含着与 Text 同字的文本块)。 */
  userBlocks?: unknown[];

  /** Mode 空 = 执行端按这条会话的能力选。 */
  mode?: string;

  /** ChangeMode 把已经排着的 QueuedID 改成 Mode,而不是发一条新消息;内容字段不看。 */
  changeMode?: boolean;

  /**
   * SourceDevice / SourceDeviceName / Origin 是真正提交这条消息的一方,由转交它的一端填;都空
   * 就是这条连接的对端自己。
   */
  sourceDevice?: string;
  sourceDeviceName?: string;
  origin?: unknown;
}

export function decodeSteerParams(v: unknown): SteerParams {
  return decodeWire<SteerParams>(v, "SteerParams", (o) => {
    o.conversationId = reqStr(o.conversationId, "SteerParams.conversationId");
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SteerParams.peerFingerprint",
    );
    o.queuedId = optStr(o.queuedId, "SteerParams.queuedId");
    o.text = reqStr(o.text, "SteerParams.text");
    o.surfaceReplies = optArr(o.surfaceReplies, "SteerParams.surfaceReplies");
    o.userBlocks = optArr(o.userBlocks, "SteerParams.userBlocks");
    o.mode = optStr(o.mode, "SteerParams.mode");
    o.changeMode = optBool(o.changeMode, "SteerParams.changeMode");
    o.sourceDevice = optStr(o.sourceDevice, "SteerParams.sourceDevice");
    o.sourceDeviceName = optStr(
      o.sourceDeviceName,
      "SteerParams.sourceDeviceName",
    );
  });
}

export function encodeSteerParams(v: SteerParams): string {
  return encodeWire(v);
}

/**
 * SteerResult 把这条插话在**执行端**的句柄交回调用方。
 *
 * QueuedID 就是调用方传来的那个号,没传时由执行端生成;MessageQueueFrame 与 SteerConsumed 里认的都
 * 是它。
 *
 * 其余几格是引擎的回执,含义见 agentruntime.SteerReceipt。
 */
export interface SteerResult extends WireObject {
  queuedId?: string;
  mode?: string;
  state?: string;
  cancellable?: boolean;
  canSendNow?: boolean;

  /** QueueRevision 见 agentrewire.RuntimeSteerResponse.queue_revision。 */
  queueRevision?: number;
}

export function decodeSteerResult(v: unknown): SteerResult {
  return decodeWire<SteerResult>(v, "SteerResult", (o) => {
    o.queuedId = optStr(o.queuedId, "SteerResult.queuedId");
    o.mode = optStr(o.mode, "SteerResult.mode");
    o.state = optStr(o.state, "SteerResult.state");
    o.cancellable = optBool(o.cancellable, "SteerResult.cancellable");
    o.canSendNow = optBool(o.canSendNow, "SteerResult.canSendNow");
    o.queueRevision = optNum(o.queueRevision, "SteerResult.queueRevision");
  });
}

export function encodeSteerResult(v: SteerResult): string {
  return encodeWire(v);
}

/** CancelSteerParams 等同 agentruntime.SteerCanceler.CancelSteer 的入参。 */
export interface CancelSteerParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  queuedId?: string;
}

export function decodeCancelSteerParams(v: unknown): CancelSteerParams {
  return decodeWire<CancelSteerParams>(v, "CancelSteerParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "CancelSteerParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "CancelSteerParams.peerFingerprint",
    );
    o.queuedId = optStr(o.queuedId, "CancelSteerParams.queuedId");
  });
}

export function encodeCancelSteerParams(v: CancelSteerParams): string {
  return encodeWire(v);
}

/**
 * CancelSteerResult 返已撤销的 queuedID 列表(空 queuedID 表示「清空所有未消费」,
 * daemon 据此返若干 id)。
 */
export interface CancelSteerResult extends WireObject {
  removed?: string[];
}

export function decodeCancelSteerResult(v: unknown): CancelSteerResult {
  return decodeWire<CancelSteerResult>(v, "CancelSteerResult", (o) => {
    o.removed = optArr(o.removed, "CancelSteerResult.removed");
  });
}

export function encodeCancelSteerResult(v: CancelSteerResult): string {
  return encodeWire(v);
}

/**
 * AbortParams 等同 agentruntime.Aborter.Abort 的入参。
 * TurnToken 语义同 agentruntime:0 = 中断当前活跃轮;非 0 = 仅当该轮仍是当前活跃轮才中断。
 */
export interface AbortParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  turnToken?: number;
}

export function decodeAbortParams(v: unknown): AbortParams {
  return decodeWire<AbortParams>(v, "AbortParams", (o) => {
    o.conversationId = reqStr(o.conversationId, "AbortParams.conversationId");
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "AbortParams.peerFingerprint",
    );
    o.turnToken = optNum(o.turnToken, "AbortParams.turnToken");
  });
}

export function encodeAbortParams(v: AbortParams): string {
  return encodeWire(v);
}

/** AbortResult 是 MethodAbort 的应答,携带被中断轮的类型(agentruntime.AbortOutcome.TurnKind)。 */
export interface AbortResult extends WireObject {
  turnKind: string;

  /** Undelivered 是这一次停止让多少条排队的消息没有送到。 */
  undelivered?: number;
}

export function decodeAbortResult(v: unknown): AbortResult {
  return decodeWire<AbortResult>(v, "AbortResult", (o) => {
    o.turnKind = reqStr(o.turnKind, "AbortResult.turnKind");
    o.undelivered = optNum(o.undelivered, "AbortResult.undelivered");
  });
}

export function encodeAbortResult(v: AbortResult): string {
  return encodeWire(v);
}

/** StopBackgroundTaskParams 等同 agentruntime.BackgroundTaskStopper.StopBackgroundTask 的入参。 */
export interface StopBackgroundTaskParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  taskId: string;
}

export function decodeStopBackgroundTaskParams(
  v: unknown,
): StopBackgroundTaskParams {
  return decodeWire<StopBackgroundTaskParams>(
    v,
    "StopBackgroundTaskParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "StopBackgroundTaskParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "StopBackgroundTaskParams.peerFingerprint",
      );
      o.taskId = reqStr(o.taskId, "StopBackgroundTaskParams.taskId");
    },
  );
}

export function encodeStopBackgroundTaskParams(
  v: StopBackgroundTaskParams,
): string {
  return encodeWire(v);
}

/** SetPermissionModeParams 等同 agentruntime.PermissionModeSetter.SetPermissionMode 的入参。 */
export interface SetPermissionModeParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  mode: string;
}

export function decodeSetPermissionModeParams(
  v: unknown,
): SetPermissionModeParams {
  return decodeWire<SetPermissionModeParams>(
    v,
    "SetPermissionModeParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "SetPermissionModeParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "SetPermissionModeParams.peerFingerprint",
      );
      o.mode = reqStr(o.mode, "SetPermissionModeParams.mode");
    },
  );
}

export function encodeSetPermissionModeParams(
  v: SetPermissionModeParams,
): string {
  return encodeWire(v);
}

/** SetCLIModelParams 切换已附着进程，空值回到 CLI 默认。 */
export interface SetCLIModelParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  value: string;
}

export function decodeSetCLIModelParams(v: unknown): SetCLIModelParams {
  return decodeWire<SetCLIModelParams>(v, "SetCLIModelParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SetCLIModelParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SetCLIModelParams.peerFingerprint",
    );
    o.value = reqStr(o.value, "SetCLIModelParams.value");
  });
}

export function encodeSetCLIModelParams(v: SetCLIModelParams): string {
  return encodeWire(v);
}

/** SetSessionCLIModelParams 保存会话三态；空 mode/value 也是要写入的重置。 */
export interface SetSessionCLIModelParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  mode: string;
  value: string;
}

export function decodeSetSessionCLIModelParams(
  v: unknown,
): SetSessionCLIModelParams {
  return decodeWire<SetSessionCLIModelParams>(
    v,
    "SetSessionCLIModelParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "SetSessionCLIModelParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "SetSessionCLIModelParams.peerFingerprint",
      );
      o.mode = reqStr(o.mode, "SetSessionCLIModelParams.mode");
      o.value = reqStr(o.value, "SetSessionCLIModelParams.value");
    },
  );
}

export function encodeSetSessionCLIModelParams(
  v: SetSessionCLIModelParams,
): string {
  return encodeWire(v);
}

/**
 * SetModelTargetParams 改这条会话钉的 LLM ModelTarget,语义等同桌面端的
 * chat_svc.SetChatSessionModelTarget:
 *   - ProviderKey 空 + ModelKey 空 = 改回「跟随 Agent 绑定」(CLI 后端即回到自身
 *     登录态)。这是一个**要写下去的值**,不是「不改」—— 用户从固定模型改回跟随
 *     绑定时不清空,就等于这次改动没发生;
 *   - ProviderKey 非空 + ModelKey 空 = 该供应商当前的默认模型;
 *   - 两者都非空 = 固定模型。
 *
 * 新目标自**下一轮**生效,正在跑的那一轮不受影响。会话不存在时报错而不是折成
 * 成功:那会让调用方以为下一轮会用新模型,而实际上一行都没写。
 */
export interface SetModelTargetParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  providerKey?: string;
  modelKey?: string;
}

export function decodeSetModelTargetParams(v: unknown): SetModelTargetParams {
  return decodeWire<SetModelTargetParams>(v, "SetModelTargetParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SetModelTargetParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SetModelTargetParams.peerFingerprint",
    );
    o.providerKey = optStr(o.providerKey, "SetModelTargetParams.providerKey");
    o.modelKey = optStr(o.modelKey, "SetModelTargetParams.modelKey");
  });
}

export function encodeSetModelTargetParams(v: SetModelTargetParams): string {
  return encodeWire(v);
}

/**
 * SetSessionReasoningEffortParams 改这条会话钉的思考力度,语义与 SetModelTargetParams
 * 逐条对齐:
 *   - ReasoningEffort 空串 = 改回「跟随后端配置」。这是一个**要写下去的值**,不是
 *     「不改」—— 用户从固定档改回跟随配置时不清空,就等于这次改动没发生;
 *   - 非空 = 六档词表里的那一档(low / medium / high / xhigh / max)。
 *
 * 新档位自**下一轮**生效,正在跑的那一轮不受影响。会话不存在时报错而不是折成成功:
 * 那会让调用方以为下一轮会用新档位,而实际上一行都没写。
 */
export interface SetSessionReasoningEffortParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  reasoningEffort?: string;
}

export function decodeSetSessionReasoningEffortParams(
  v: unknown,
): SetSessionReasoningEffortParams {
  return decodeWire<SetSessionReasoningEffortParams>(
    v,
    "SetSessionReasoningEffortParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "SetSessionReasoningEffortParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "SetSessionReasoningEffortParams.peerFingerprint",
      );
      o.reasoningEffort = optStr(
        o.reasoningEffort,
        "SetSessionReasoningEffortParams.reasoningEffort",
      );
    },
  );
}

export function encodeSetSessionReasoningEffortParams(
  v: SetSessionReasoningEffortParams,
): string {
  return encodeWire(v);
}

/** SubmitAnswerParams 等同 agentruntime.AskAnswerSink.SubmitAnswer 的入参。 */
export interface SubmitAnswerParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  requestId: string;
  questions?: unknown[];
  answers?: unknown[];
  skipped?: boolean;
}

export function decodeSubmitAnswerParams(v: unknown): SubmitAnswerParams {
  return decodeWire<SubmitAnswerParams>(v, "SubmitAnswerParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SubmitAnswerParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SubmitAnswerParams.peerFingerprint",
    );
    o.requestId = reqStr(o.requestId, "SubmitAnswerParams.requestId");
    o.questions = optArr(o.questions, "SubmitAnswerParams.questions");
    o.answers = optArr(o.answers, "SubmitAnswerParams.answers");
    o.skipped = optBool(o.skipped, "SubmitAnswerParams.skipped");
  });
}

export function encodeSubmitAnswerParams(v: SubmitAnswerParams): string {
  return encodeWire(v);
}

/** SubmitToolPermissionParams 等同 agentruntime.ToolPermissionSink.SubmitToolPermission 的入参。 */
export interface SubmitToolPermissionParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  requestId: string;
  allow: boolean;
  alwaysAllowSession?: boolean;
  denyReason?: string;
}

export function decodeSubmitToolPermissionParams(
  v: unknown,
): SubmitToolPermissionParams {
  return decodeWire<SubmitToolPermissionParams>(
    v,
    "SubmitToolPermissionParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "SubmitToolPermissionParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "SubmitToolPermissionParams.peerFingerprint",
      );
      o.requestId = reqStr(o.requestId, "SubmitToolPermissionParams.requestId");
      o.allow = reqBool(o.allow, "SubmitToolPermissionParams.allow");
      o.alwaysAllowSession = optBool(
        o.alwaysAllowSession,
        "SubmitToolPermissionParams.alwaysAllowSession",
      );
      o.denyReason = optStr(
        o.denyReason,
        "SubmitToolPermissionParams.denyReason",
      );
    },
  );
}

export function encodeSubmitToolPermissionParams(
  v: SubmitToolPermissionParams,
): string {
  return encodeWire(v);
}

/** TurnOrigin 标记一条会话由哪个应用或插件发起。 */
export interface TurnOrigin extends WireObject {
  kind: string;
  name: string;
  person?: string;
}

export function decodeTurnOrigin(v: unknown): TurnOrigin {
  return decodeWire<TurnOrigin>(v, "TurnOrigin", (o) => {
    o.kind = reqStr(o.kind, "TurnOrigin.kind");
    o.name = reqStr(o.name, "TurnOrigin.name");
    o.person = optStr(o.person, "TurnOrigin.person");
  });
}

export function encodeTurnOrigin(v: TurnOrigin): string {
  return encodeWire(v);
}

/**
 * SessionSummary 是会话清单里的一条:标识 + 生命周期状态 + 是否正在等待输入 + 最新 seq。
 *
 * LatestSeq 是 daemon 帧编号台账里该会话的末尾,客户端拿它与自己
 * 存的游标一比就知道断连期间落下了多少条。
 */
export interface SessionSummary extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  agentId?: number;

  /**
   * Title / AgentSyncID / ProviderSessionID 是 R7 + 决策 8 的新列:会话标题、所属
   * Agent 的账号级同步标识、以及续话要用的 provider 原生会话身份。三者每轮由调用
   * 方携带、幂等覆盖,所以还没跑过第一轮的会话这几格就是空的(标题由首条消息派生)。
   * 缺这些字段时如实留空(空串,不猜、不填占位名)。
   */
  title?: string;
  agentSyncId?: string;
  providerSessionId?: string;

  /**
   * Cwd 是会话目录,**应答方这台机器上**的路径。agentred 报落库的那一列;桌面端按此刻的
   * 项目本机路径现算,只报在自己这台上执行、目录存在的会话,其余留空。
   */
  cwd?: string;

  /**
   * ProjectSyncID 是这条会话所属项目的**账号级同步标识**,由**桌面端**交出。
   *
   * 这一维在两种执行端上不是同一件事:agentred 的会话靠 cwd,账号那边拿 (指纹, cwd)
   * 去比它给每台机器配的项目路径就判得出归属;桌面端的本机路径不流动、只存在账号的
   * 上报组里,压根不在那份名单中,拿它的 cwd 去比恒配不上,每一条对话都会落进「随手
   * 对话」。真正流动的事实是项目同步标识本身,所以它自己说出来。
   *
   * 交出的是同步标识而不是本地自增主键:那是账号里跨机通用的那个名字。项目还没
   * 认领同步标识时(未登录期间建的行,R12a 之前)如实留空 —— 拿本地主键凑一个,
   * 账号那边会照它建出一个永远配不上真项目的组。自由会话同样留空。
   */
  projectSyncId?: string;
  backendType?: string;
  lifecycleState: string;
  waitingForInput?: boolean;
  latestSeq: number;

  /**
   * LastMessageAt 是这条会话最后一次活动的时刻(Unix 毫秒),取自 daemon_sessions 的
   * last_message_at —— 每轮起手幂等覆盖时一并推进。会话清单要显示「最后活动时间」
   * (R5),而它的唯一真相源在执行端这台机器上。还没记过活动时间的会话报 0,由
   * 客户端如实表达为「未知」而不是猜一个时刻。
   */
  lastMessageAt?: number;

  /**
   * ProviderKey / ModelKey 是这条会话**自己**钉的 LLM ModelTarget,与桌面端
   * chat_sessions.provider_key / model_key 逐字同义(chat_entity/session.go):
   *   - 两者皆空 = 跟随 Agent 绑定(inherit-agent),每轮从 agent 的后端绑定解析;
   *   - ProviderKey 非空 + ModelKey 空 = 该供应商当前的默认模型;
   *   - 两者都非空 = 固定模型。
   *
   * 空**是一个有含义的取值**:它表示这条对话跟随 Agent 绑定。
   */
  providerKey?: string;
  modelKey?: string;

  /**
   * ReasoningEffort 是这条会话在执行端记下的思考力度(六档词表,空 = 跟随后端配置)。
   * 与上面两格一样**只供显示**:执行路径的力度取自 RunParams.ReasoningEffort,不读
   * 这一列。老执行端不发这个字段,解出来是空串。
   */
  reasoningEffort?: string;

  /** CLIModelMode/CLIModel 是执行端记下的会话选择，供镜像原样保存。 */
  cliModelMode?: string;
  cliModel?: string;

  /**
   * CarrierFingerprint 是实际执行这条会话的 agentred 的承载者指纹。只有桌面端上报
   * 远端执行的会话时才填;本机执行的会话留空。
   */
  carrierFingerprint?: string;

  /** Origin 标记发起这条会话的应用或插件；nil 表示由人直接发起。 */
  origin?: TurnOrigin | null;

  /**
   * BackgroundWork 是主对话之外还在跑的工作,与 WaitingForInput 一样应答时现算、永不落库。
   * nil = 没有。
   */
  backgroundWork?: BackgroundWork | null;

  /** QueuedMessages 是排队中与未发送的消息合计几条(见 MessageQueueFrame),同样应答时现算。 */
  queuedMessages?: number;
}

export function decodeSessionSummary(v: unknown): SessionSummary {
  return decodeWire<SessionSummary>(v, "SessionSummary", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionSummary.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SessionSummary.peerFingerprint",
    );
    o.agentId = optNum(o.agentId, "SessionSummary.agentId");
    o.title = optStr(o.title, "SessionSummary.title");
    o.agentSyncId = optStr(o.agentSyncId, "SessionSummary.agentSyncId");
    o.providerSessionId = optStr(
      o.providerSessionId,
      "SessionSummary.providerSessionId",
    );
    o.cwd = optStr(o.cwd, "SessionSummary.cwd");
    o.projectSyncId = optStr(o.projectSyncId, "SessionSummary.projectSyncId");
    o.backendType = optStr(o.backendType, "SessionSummary.backendType");
    o.lifecycleState = reqStr(
      o.lifecycleState,
      "SessionSummary.lifecycleState",
    );
    o.waitingForInput = optBool(
      o.waitingForInput,
      "SessionSummary.waitingForInput",
    );
    o.latestSeq = reqNum(o.latestSeq, "SessionSummary.latestSeq");
    o.lastMessageAt = optNum(o.lastMessageAt, "SessionSummary.lastMessageAt");
    o.providerKey = optStr(o.providerKey, "SessionSummary.providerKey");
    o.modelKey = optStr(o.modelKey, "SessionSummary.modelKey");
    o.reasoningEffort = optStr(
      o.reasoningEffort,
      "SessionSummary.reasoningEffort",
    );
    o.cliModelMode = optStr(o.cliModelMode, "SessionSummary.cliModelMode");
    o.cliModel = optStr(o.cliModel, "SessionSummary.cliModel");
    o.carrierFingerprint = optStr(
      o.carrierFingerprint,
      "SessionSummary.carrierFingerprint",
    );
    o.origin = optOf(o.origin, decodeTurnOrigin);
    o.backgroundWork = optOf(o.backgroundWork, decodeBackgroundWork);
    o.queuedMessages = optNum(
      o.queuedMessages,
      "SessionSummary.queuedMessages",
    );
  });
}

export function encodeSessionSummary(v: SessionSummary): string {
  return encodeWire(v);
}

/**
 * SessionListParams 是 MethodSessionList 的请求:一页会话。
 *
 * 三个字段都可以缺省,缺省即「整份、从头、不收窄」—— 不传这几个字段要的就是这个形态。
 */
export interface SessionListParams extends WireObject {
  /** Keyword 按标题的大小写不敏感子串收窄(宿主可以再宽一格,见 proto 的注释)。 */
  keyword?: string;

  /**
   * Cursor 上一页应答里的那个值;空 = 从最新那条开始。对调用方不透明,只经
   * EncodeSessionListCursor / DecodeSessionListCursor 进出。
   */
  cursor?: string;

  /** Limit 一页最多几条。0 = 不分页(整份),上限见 SessionListMaxLimit。 */
  limit?: number;

  /**
   * ConversationIDs 收窄到指定的这几条对话;空 = 不收窄。调用方已经知道自己要哪
   * 几条时(详情页要一条摘要、账号要它保存过的那些),这比翻整台机器的清单去找
   * 它们便宜一个数量级。
   *
   * 超过 SessionListMaxIDs 条时对端**报错**而不是截断:少给一条,在调用方那里读起来
   * 是「这条对话不在那台机器上了」。
   */
  conversationIds?: string[];
}

export function decodeSessionListParams(v: unknown): SessionListParams {
  return decodeWire<SessionListParams>(v, "SessionListParams", (o) => {
    o.keyword = optStr(o.keyword, "SessionListParams.keyword");
    o.cursor = optStr(o.cursor, "SessionListParams.cursor");
    o.limit = optNum(o.limit, "SessionListParams.limit");
    o.conversationIds = optArr(
      o.conversationIds,
      "SessionListParams.conversationIds",
    );
  });
}

export function encodeSessionListParams(v: SessionListParams): string {
  return encodeWire(v);
}

/**
 * SessionListResult 是 MethodSessionList 的应答:这台 daemon 上的**一页**会话。调用方
 * 自己的对端永远在范围内;daemon 已登录账号时 ListAll 会把全部对端的会话一并列出(账号
 * 可见性,见 handlers/session_catchup.go 的 List),范围不再只有「调用这条连接的对端」。
 */
export interface SessionListResult extends WireObject {
  sessions: SessionSummary[];

  /**
   * Cursor 交给下一次请求;空 = 这是最后一页。不分页的应答同样是空 —— 那时整份
   * 已经在手里,没有「下一页」这回事。
   */
  cursor?: string;

  /** HasMore 与 Cursor 同生共死,单独留一格是为了让调用方不必判断空串的含义。 */
  hasMore?: boolean;

  /**
   * Total 是该 Keyword 下这台机器上的总数(不是这一页有几条):调用方拿它写
   * 「查看全部 N」。不分页时它就是这一份的条数。
   */
  total?: number;
}

export function decodeSessionListResult(v: unknown): SessionListResult {
  return decodeWire<SessionListResult>(v, "SessionListResult", (o) => {
    o.sessions = reqArrOf(
      o.sessions,
      "SessionListResult.sessions",
      decodeSessionSummary,
    );
    o.cursor = optStr(o.cursor, "SessionListResult.cursor");
    o.hasMore = optBool(o.hasMore, "SessionListResult.hasMore");
    o.total = optNum(o.total, "SessionListResult.total");
  });
}

export function encodeSessionListResult(v: SessionListResult): string {
  return encodeWire(v);
}

/**
 * SessionCountsResult 是 MethodSessionCounts 的应答:这台机器此刻忙不忙。
 *
 * Waiting 是**实时**判断(有没有阻塞中的 waiter),不是某一列的取值 —— 只有对端答得
 * 出;Running 取生命周期列。两者都在 Total 之内,彼此可以重叠。
 */
export interface SessionCountsResult extends WireObject {
  total: number;
  running: number;
  waiting: number;
}

export function decodeSessionCountsResult(v: unknown): SessionCountsResult {
  return decodeWire<SessionCountsResult>(v, "SessionCountsResult", (o) => {
    o.total = reqNum(o.total, "SessionCountsResult.total");
    o.running = reqNum(o.running, "SessionCountsResult.running");
    o.waiting = reqNum(o.waiting, "SessionCountsResult.waiting");
  });
}

export function encodeSessionCountsResult(v: SessionCountsResult): string {
  return encodeWire(v);
}

/**
 * SessionPullParams 是 MethodSessionPull 的请求:给定会话与起始游标,取其后的通知。
 * Cursor 是**已经收到的**最后一个 seq(独占),所以首次补齐传 0。
 */
export interface SessionPullParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
  cursor: number;
  limit?: number;
}

export function decodeSessionPullParams(v: unknown): SessionPullParams {
  return decodeWire<SessionPullParams>(v, "SessionPullParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionPullParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SessionPullParams.peerFingerprint",
    );
    o.cursor = reqNum(o.cursor, "SessionPullParams.cursor");
    o.limit = optNum(o.limit, "SessionPullParams.limit");
  });
}

export function encodeSessionPullParams(v: SessionPullParams): string {
  return encodeWire(v);
}

/**
 * DurableNotification 是补齐页里的一条持久帧:那条通知的原样 (method, params)。
 *
 * Params **不含 seq** —— seq 是这一条上另记的一格,发送时才盖上去。补齐的客户端必须
 * 按 method 把 Params 解成对应的帧、把这里的 Seq 盖上去、再喂进与实时同一套 handler,
 * 否则每一帧都解出 seq=0,会被「不大于游标就丢弃」的规则整段吞掉(R6)。
 * Params 装的是**帧本身**(EventFrame / RunResultDoneFrame /
 * AutonomousTurnStartedFrame 之一),不是它的 JSON 字节。这一页补齐从头到尾在
 * Protobuf 与密封值之间走,中间摆一个 json.RawMessage 只会让每一行在服务端与
 * 客户端各自多走一轮 marshal→unmarshal —— 而补齐页本身就是 Protobuf 字节
 * (见 protowire.EncodeNotification),那次 JSON 连线上格式都不是。
 *
 * json tag 在这里不驱动序列化(下面的 MarshalJSON / UnmarshalJSON 才是),但必须
 * 与 durableNotificationWire 一字不差:TS 编解码生成器读的是 tag,读不到自定义
 * marshaler。TestDurableNotificationWireTagsMatchMarshaler 守住这一致性。
 */
export interface DurableNotification extends WireObject {
  seq: number;
  method: string;
  params: unknown;

  /**
   * Createtime 是这一帧在**原点**发生的时刻(Unix 毫秒),取自这一帧所在的转录行。
   * 0 = 那一端没报它,读者据此退回自己的收帧时刻,而不是把 0 当 1970。
   *
   * **没有 omitempty**:这一族结构的 json tag 就是 TS 编解码生成器读的那份契约
   * (TestDurableNotificationWireTagsMatchMarshaler 守着「tag 列表 == 实际发出的
   * 键」)。省掉零值会让「报了 0」与「这一版根本没有这个字段」在线上长得一模一样。
   */
  createtime: number;
}

export function decodeDurableNotification(v: unknown): DurableNotification {
  return decodeWire<DurableNotification>(v, "DurableNotification", (o) => {
    o.seq = reqNum(o.seq, "DurableNotification.seq");
    o.method = reqStr(o.method, "DurableNotification.method");
    o.createtime = reqNum(o.createtime, "DurableNotification.createtime");
  });
}

export function encodeDurableNotification(v: DurableNotification): string {
  return encodeWire(v);
}

/**
 * SessionPullResult 是一页补齐:按 seq 升序的通知、翻页用的新游标、以及是否还有更多。
 * Cursor 在空页上**保持不变**(不回退到 0),否则客户端会把整段转录重放一遍。
 *
 * OldestSeq 是该会话此刻**现存最老的那一行**的 seq(一帧都没有时为 0)。它存在的
 * 唯一理由是转录的老前缀可能不在了 —— agentred 自己不回收(规格 2026-08-18
 * 决策 8),但库可能被从外部恢复或截断:
 * 客户端的游标会落在那段已经不存在的区间里,补洞拉取因此
 * 永远拉不到 游标+1 那一条 —— 每一页的第一条都被判成跳号丢弃,游标原地不动,此后连
 * 实时通知也全被当成跳号,会话没有错误、没有跳号地冻住(与 8496c291 修的越界冻结同类)。
 * 客户端据它把游标复位到 OldestSeq-1(那截尾巴是真的没有了),照 dropCursorAboveHighWater
 * 的样子留一条 Warn,然后从现存最老的一行接着补。
 */
export interface SessionPullResult extends WireObject {
  notifications?: DurableNotification[];
  cursor: number;
  hasMore: boolean;
  oldestSeq?: number;
}

export function decodeSessionPullResult(v: unknown): SessionPullResult {
  return decodeWire<SessionPullResult>(v, "SessionPullResult", (o) => {
    o.notifications = optArrOf(
      o.notifications,
      "SessionPullResult.notifications",
      decodeDurableNotification,
    );
    o.cursor = reqNum(o.cursor, "SessionPullResult.cursor");
    o.hasMore = reqBool(o.hasMore, "SessionPullResult.hasMore");
    o.oldestSeq = optNum(o.oldestSeq, "SessionPullResult.oldestSeq");
  });
}

export function encodeSessionPullResult(v: SessionPullResult): string {
  return encodeWire(v);
}

/** SessionPendingWaitersParams 是 MethodSessionPendingWaiters 的请求。 */
export interface SessionPendingWaitersParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
}

export function decodeSessionPendingWaitersParams(
  v: unknown,
): SessionPendingWaitersParams {
  return decodeWire<SessionPendingWaitersParams>(
    v,
    "SessionPendingWaitersParams",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "SessionPendingWaitersParams.conversationId",
      );
      o.peerFingerprint = optStr(
        o.peerFingerprint,
        "SessionPendingWaitersParams.peerFingerprint",
      );
    },
  );
}

export function encodeSessionPendingWaitersParams(
  v: SessionPendingWaitersParams,
): string {
  return encodeWire(v);
}

/**
 * SessionPendingWaitersResult 是某会话此刻仍在阻塞的全部待决策,载荷足以重建审批 /
 * 提问卡片。两个列表都可能为空:未实现审批协议的 backend、以及不属于调用方的会话,
 * 都回空列表而不是报错(R7)。
 */
export interface SessionPendingWaitersResult extends WireObject {
  toolPermissions?: unknown[];
  askUserQuestions?: unknown[];
}

export function decodeSessionPendingWaitersResult(
  v: unknown,
): SessionPendingWaitersResult {
  return decodeWire<SessionPendingWaitersResult>(
    v,
    "SessionPendingWaitersResult",
    (o) => {
      o.toolPermissions = optArr(
        o.toolPermissions,
        "SessionPendingWaitersResult.toolPermissions",
      );
      o.askUserQuestions = optArr(
        o.askUserQuestions,
        "SessionPendingWaitersResult.askUserQuestions",
      );
    },
  );
}

export function encodeSessionPendingWaitersResult(
  v: SessionPendingWaitersResult,
): string {
  return encodeWire(v);
}

/** SessionAttachParams 是 MethodSessionAttach 的请求。 */
export interface SessionAttachParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
}

export function decodeSessionAttachParams(v: unknown): SessionAttachParams {
  return decodeWire<SessionAttachParams>(v, "SessionAttachParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionAttachParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SessionAttachParams.peerFingerprint",
    );
  });
}

export function encodeSessionAttachParams(v: SessionAttachParams): string {
  return encodeWire(v);
}

/**
 * SessionAttachResult 交回客户端接着补齐需要的东西:会话此刻的生命周期状态、backend
 * 类型,以及此刻的最新 seq(高水位)。
 *
 * 接管成功后该会话的实时通知就推给这条连接;客户端随后按自己的游标 pull 到拉平即可,
 * 接管与读高水位之间落库的那几条会在同一轮 pull 里被带出来。
 */
export interface SessionAttachResult extends WireObject {
  conversationId: string;
  backendType?: string;
  lifecycleState: string;
  latestSeq: number;
}

export function decodeSessionAttachResult(v: unknown): SessionAttachResult {
  return decodeWire<SessionAttachResult>(v, "SessionAttachResult", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionAttachResult.conversationId",
    );
    o.backendType = optStr(o.backendType, "SessionAttachResult.backendType");
    o.lifecycleState = reqStr(
      o.lifecycleState,
      "SessionAttachResult.lifecycleState",
    );
    o.latestSeq = reqNum(o.latestSeq, "SessionAttachResult.latestSeq");
  });
}

export function encodeSessionAttachResult(v: SessionAttachResult): string {
  return encodeWire(v);
}

/**
 * SessionDeleteParams 是 MethodSessionDelete 的请求。点名 PeerFingerprint 的语义与补齐族
 * 完全一致:点名别人是账号级能力(见 handlers.ResolveSessionPeer)。省略时分两种:局域网
 * 配对的调用方 = 调用方自己的对端;账号鉴权的调用方(server)按 conversation_id 删这条
 * 对话,不论它由哪个对端发起。
 * 这是本 wire 上第一个破坏性方法,越界的代价不再是「读到了不该读的」而是「删掉了
 * 别人的对话」,所以放宽只给账号调用方,配对调用方的范围一点不放。
 */
export interface SessionDeleteParams extends WireObject {
  conversationId: string;
  peerFingerprint?: string;
}

export function decodeSessionDeleteParams(v: unknown): SessionDeleteParams {
  return decodeWire<SessionDeleteParams>(v, "SessionDeleteParams", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionDeleteParams.conversationId",
    );
    o.peerFingerprint = optStr(
      o.peerFingerprint,
      "SessionDeleteParams.peerFingerprint",
    );
  });
}

export function encodeSessionDeleteParams(v: SessionDeleteParams): string {
  return encodeWire(v);
}

/**
 * SessionDeleteResult 交回删除的**后置条件**:应答返回时,这一端已经没有这条会话了。
 *
 * 它有意不是「删了几行」:删除必须幂等 —— server 那份先删、执行端离线时留一条待办,
 * 待办会重放,而且上一次可能删到一半(会话行没了、日志还剩着)。已经不在的会话回
 * Deleted=false 会让调用方把它当成没删干净并永远重放下去,回错误更糟。两种端存的
 * 东西也不一样(agentred 是会话行 + 日志,桌面端是 chat_sessions 与它的消息),
 * 只有后置条件才是两边都答得准的同一件事。
 */
export interface SessionDeleteResult extends WireObject {
  deleted: boolean;
}

export function decodeSessionDeleteResult(v: unknown): SessionDeleteResult {
  return decodeWire<SessionDeleteResult>(v, "SessionDeleteResult", (o) => {
    o.deleted = reqBool(o.deleted, "SessionDeleteResult.deleted");
  });
}

export function encodeSessionDeleteResult(v: SessionDeleteResult): string {
  return encodeWire(v);
}

/**
 * SkillAuthorization 是成员的一条技能授权(桌面端 agents.skill_grants_json 里的一项,字段名
 * 逐字相同,好让调用方原样搬运)。
 */
export interface SkillAuthorization extends WireObject {
  id: string;
  enabled: boolean;
}

export function decodeSkillAuthorization(v: unknown): SkillAuthorization {
  return decodeWire<SkillAuthorization>(v, "SkillAuthorization", (o) => {
    o.id = reqStr(o.id, "SkillAuthorization.id");
    o.enabled = reqBool(o.enabled, "SkillAuthorization.enabled");
  });
}

export function encodeSkillAuthorization(v: SkillAuthorization): string {
  return encodeWire(v);
}

/**
 * SkillCatalogParams 是 MethodSkillsCatalog 的请求。
 *
 * 请求里没有 agentId:执行端上没有组织架构库,它在那里什么都指不到。要答的范围由
 * **调用方**限定:它连的这台机器 + 这里的运行时 + 它带上来的这份授权集。
 */
export interface SkillCatalogParams extends WireObject {
  /** BackendType 决定用哪个发现器、以及推荐包那半边取哪一张表。 */
  backendType: string;

  /**
   * Authorized 是这一档已经授权的包(可为空 = 一个都没授权)。它只用来给目录的每
   * 一行盖上 Enabled,不会被写到任何地方 —— 执行端不持有授权,只是照着标注。
   */
  authorized?: SkillAuthorization[];

  /** CLIPath 一般留空,由执行端自己解析本机 CLI 路径(调用方不知道对面的 claude 在哪)。 */
  cliPath?: string;
}

export function decodeSkillCatalogParams(v: unknown): SkillCatalogParams {
  return decodeWire<SkillCatalogParams>(v, "SkillCatalogParams", (o) => {
    o.backendType = reqStr(o.backendType, "SkillCatalogParams.backendType");
    o.authorized = optArrOf(
      o.authorized,
      "SkillCatalogParams.authorized",
      decodeSkillAuthorization,
    );
    o.cliPath = optStr(o.cliPath, "SkillCatalogParams.cliPath");
  });
}

export function encodeSkillCatalogParams(v: SkillCatalogParams): string {
  return encodeWire(v);
}

/**
 * SkillPackSummary 是目录里的一行 —— 恰好是画一行要读的那几格(桌面端
 * skillPacksToCatalog → CapabilityPicker 的 CatalogItem)。
 *
 * 它刻意**不是** skill_svc.SkillPackDTO 的照搬:source / recommended /
 * effectiveEnabled 都是桌面端内部口径,浏览器一格也没读,搬过来只会变成两份要同步
 * 的真相。
 */
export interface SkillPackSummary extends WireObject {
  id: string;
  name: string;

  /** Description 是包的一句话说明。 */
  description?: string;

  /** Skills 是包内的 skill 名 —— 界面用它给出条数、展开时列出内容。 */
  skills?: string[];

  /**
   * Installed 这台机器上装了没有。没装的行只能看不能授权(要先去装),这是分组
   * 「可安装 / 可启用 / 已继承」的第一根轴。
   */
  installed?: boolean;

  /** Enabled 这一档显式授权了没有(= 请求里 Authorized 带的那份)。 */
  enabled?: boolean;

  /**
   * GloballyEnabled CLI 全局启用态(claude plugin list --json 的 enabled)。三态
   * 「继承全局 / 强制开 / 强制关」里的「继承」指的就是它。
   */
  globallyEnabled?: boolean;
}

export function decodeSkillPackSummary(v: unknown): SkillPackSummary {
  return decodeWire<SkillPackSummary>(v, "SkillPackSummary", (o) => {
    o.id = reqStr(o.id, "SkillPackSummary.id");
    o.name = reqStr(o.name, "SkillPackSummary.name");
    o.description = optStr(o.description, "SkillPackSummary.description");
    o.skills = optArr(o.skills, "SkillPackSummary.skills");
    o.installed = optBool(o.installed, "SkillPackSummary.installed");
    o.enabled = optBool(o.enabled, "SkillPackSummary.enabled");
    o.globallyEnabled = optBool(
      o.globallyEnabled,
      "SkillPackSummary.globallyEnabled",
    );
  });
}

export function encodeSkillPackSummary(v: SkillPackSummary): string {
  return encodeWire(v);
}

/**
 * SkillCatalogResult 是 MethodSkillsCatalog 的应答。
 *
 * Discovery **没有 omitempty**:它必须每次都在字节流里。可选字段缺席时解出零值,
 * 而这里的零值是空串 —— 调用方就得替它猜一个含义,猜错的方向恰恰是最危险的那个
 * (把「问不出来」当成「没有包」)。
 */
export interface SkillCatalogResult extends WireObject {
  packs: SkillPackSummary[];
  discovery: string;
}

export function decodeSkillCatalogResult(v: unknown): SkillCatalogResult {
  return decodeWire<SkillCatalogResult>(v, "SkillCatalogResult", (o) => {
    o.packs = reqArrOf(
      o.packs,
      "SkillCatalogResult.packs",
      decodeSkillPackSummary,
    );
    o.discovery = reqStr(o.discovery, "SkillCatalogResult.discovery");
  });
}

export function encodeSkillCatalogResult(v: SkillCatalogResult): string {
  return encodeWire(v);
}

/**
 * SkillCommandsParams 是 MethodSkillsCommands 的请求。
 *
 * 它比 SkillCatalogParams 多一格 Cwd:项目级 skill 只在那个目录下才解析得出来。
 */
export interface SkillCommandsParams extends WireObject {
  /** BackendType 决定用哪个发现器,以及命令的输入前缀该是 $ 还是 /(前缀由调用方加)。 */
  backendType: string;

  /**
   * Authorized 是这一档已经授权的包。它有两个用处:算出哪些包这一轮真的生效,
   * 以及原样交给 CLI 让它按同一份表解析 plugin skill。
   */
  authorized?: SkillAuthorization[];

  /** CLIPath 一般留空,由执行端自己解析本机 CLI 路径。 */
  cliPath?: string;

  /** Cwd 是这一轮的工作目录。留空 = 只解析 user / system 那两档作用域。 */
  cwd?: string;
}

export function decodeSkillCommandsParams(v: unknown): SkillCommandsParams {
  return decodeWire<SkillCommandsParams>(v, "SkillCommandsParams", (o) => {
    o.backendType = reqStr(o.backendType, "SkillCommandsParams.backendType");
    o.authorized = optArrOf(
      o.authorized,
      "SkillCommandsParams.authorized",
      decodeSkillAuthorization,
    );
    o.cliPath = optStr(o.cliPath, "SkillCommandsParams.cliPath");
    o.cwd = optStr(o.cwd, "SkillCommandsParams.cwd");
  });
}

export function encodeSkillCommandsParams(v: SkillCommandsParams): string {
  return encodeWire(v);
}

/**
 * SkillCommand 是一条叫得动的 skill,名字**不带输入前缀** —— Codex 是 `$`,
 * Claude Code / Pi 是 `/`,前缀属于输入法层面,由调用方按 backend 加。
 */
export interface SkillCommand extends WireObject {
  name: string;

  /** Description 是一句话说明,下拉里显示在名字右侧。可以为空。 */
  description?: string;
}

export function decodeSkillCommand(v: unknown): SkillCommand {
  return decodeWire<SkillCommand>(v, "SkillCommand", (o) => {
    o.name = reqStr(o.name, "SkillCommand.name");
    o.description = optStr(o.description, "SkillCommand.description");
  });
}

export function encodeSkillCommand(v: SkillCommand): string {
  return encodeWire(v);
}

/**
 * SkillCommandsResult 是 MethodSkillsCommands 的应答。
 *
 * Discovery 与 SkillCatalogResult 同一套三态、同样**没有 omitempty**,理由也一样:
 * 空清单必须自带理由,否则「这台机器此刻答不出」会被当成「这台机器没有 skill」——
 * 而在输入框这个场景里,后者意味着菜单里空空如也,用户连问题出在哪都看不出来。
 */
export interface SkillCommandsResult extends WireObject {
  commands: SkillCommand[];
  discovery: string;
}

export function decodeSkillCommandsResult(v: unknown): SkillCommandsResult {
  return decodeWire<SkillCommandsResult>(v, "SkillCommandsResult", (o) => {
    o.commands = reqArrOf(
      o.commands,
      "SkillCommandsResult.commands",
      decodeSkillCommand,
    );
    o.discovery = reqStr(o.discovery, "SkillCommandsResult.discovery");
  });
}

export function encodeSkillCommandsResult(v: SkillCommandsResult): string {
  return encodeWire(v);
}

/** ProjectSetLocalPathParams 指定某个项目在**这台机器上**的本机路径。 */
export interface ProjectSetLocalPathParams extends WireObject {
  projectSyncId: string;
  path: string;
}

export function decodeProjectSetLocalPathParams(
  v: unknown,
): ProjectSetLocalPathParams {
  return decodeWire<ProjectSetLocalPathParams>(
    v,
    "ProjectSetLocalPathParams",
    (o) => {
      o.projectSyncId = reqStr(
        o.projectSyncId,
        "ProjectSetLocalPathParams.projectSyncId",
      );
      o.path = reqStr(o.path, "ProjectSetLocalPathParams.path");
    },
  );
}

export function encodeProjectSetLocalPathParams(
  v: ProjectSetLocalPathParams,
): string {
  return encodeWire(v);
}

/**
 * ProjectClearLocalPathParams 把某个项目在这台机器上打回「本机未配置路径」。
 *
 * **机器上的目录一个字节都不动**,去掉的只是「这个项目在本机落在哪」这条记录。
 */
export interface ProjectClearLocalPathParams extends WireObject {
  projectSyncId: string;
}

export function decodeProjectClearLocalPathParams(
  v: unknown,
): ProjectClearLocalPathParams {
  return decodeWire<ProjectClearLocalPathParams>(
    v,
    "ProjectClearLocalPathParams",
    (o) => {
      o.projectSyncId = reqStr(
        o.projectSyncId,
        "ProjectClearLocalPathParams.projectSyncId",
      );
    },
  );
}

export function encodeProjectClearLocalPathParams(
  v: ProjectClearLocalPathParams,
): string {
  return encodeWire(v);
}

/**
 * ProjectLocalPathResult 是两个写方法共同的应答:生效之后的状态。
 *
 * 带回路径正文是刻意的:上报是 30 秒轮询,浏览器重新去 server 拉只会拿到旧快照。
 * 调用方据此就地更新那一行,不必等下一轮。
 */
export interface ProjectLocalPathResult extends WireObject {
  /** Path 是生效后的本机路径;清除之后为空。 */
  path: string;

  /** Configured 为假即这个项目在这台机器上处于「本机未配置路径」。 */
  configured: boolean;
}

export function decodeProjectLocalPathResult(
  v: unknown,
): ProjectLocalPathResult {
  return decodeWire<ProjectLocalPathResult>(
    v,
    "ProjectLocalPathResult",
    (o) => {
      o.path = reqStr(o.path, "ProjectLocalPathResult.path");
      o.configured = reqBool(o.configured, "ProjectLocalPathResult.configured");
    },
  );
}

export function encodeProjectLocalPathResult(
  v: ProjectLocalPathResult,
): string {
  return encodeWire(v);
}

/**
 * EventFrame wraps a single agentruntime.Event for delivery over NotifyEvent.
 * ConversationID is transport metadata so the receiving end can route by
 * conversation.
 *
 * Event 是**密封事件本身**,不是它的 JSON 字节。这条帧在进程内只被 protowire 读,
 * 而 protowire 要的就是 Event —— 中间摆一个 json.RawMessage 的后果是每帧在两端
 * 各自多走一轮 Event → JSON → Event(生产者 marshal、协议层 unmarshal 再 marshal
 * 成 proto,接收端反过来再来一遍),而这条链路上根本没有第二种载荷形态需要它当
 * 通用容器。
 *
 * 线上形态一个字节都没变:下面的 MarshalJSON / UnmarshalJSON 仍旧落
 * {"conversationId":…,"event":{"kind":…},"seq":…},由各 Event 自己的 MarshalJSON 与
 * agentruntime.UnmarshalEvent 负责 —— 黄金样本照常读得出来。
 * json tag 在这里**不驱动序列化**(下面的 MarshalJSON / UnmarshalJSON 才是),
 * 但必须与 eventFrameWire 一字不差:TS 编解码生成器读的是 tag,读不到自定义
 * marshaler。两处一旦分家,生成出来的 decodeEventFrame 会去找 `ConversationID` 这样
 * 根本不存在的键 —— 编译期无声,浏览器侧全线解码失败。
 * TestEventFrameWireTagsMatchMarshaler 守住这一致性。
 */
export interface EventFrame extends WireObject {
  conversationId: string;
  event: unknown;
  seq?: number;

  /**
   * Preview 标出这是一条**预览帧**:即时呈现用,不带 seq、不落库、不参与游标
   * 推进与去重(见上面「帧分两级」)。持久帧上不落这一格。
   */
  preview?: boolean;
}

export function decodeEventFrame(v: unknown): EventFrame {
  return decodeWire<EventFrame>(v, "EventFrame", (o) => {
    o.conversationId = reqStr(o.conversationId, "EventFrame.conversationId");
    o.seq = optNum(o.seq, "EventFrame.seq");
    o.preview = optBool(o.preview, "EventFrame.preview");
  });
}

export function encodeEventFrame(v: EventFrame): string {
  return encodeWire(v);
}

/**
 * RunResultDoneFrame 在 daemon 端 events channel close 之后发一次,带完整 RunResult。
 * 客户端拿到后填回 *remote.Runtime 持有的 *RunResult 指针,然后才 close 客户端的
 * events channel,匹配 chat_svc 的契约(chat.go:1683-1722 在 channel close 后才读 result)。
 *
 * StopErrMsg / StopErrCode 用来在客户端把 RunResult.StopErr 重新 hydrate 成正确的
 * sentinel(ErrAborted 等)。StopErrCode = 0 表示无 sentinel,StopErrMsg 仅作显示;
 * = -32013 表示 ErrAborted;等等。
 */
export interface RunResultDoneFrame extends WireObject {
  conversationId: string;
  providerSessionId?: string;
  usage?: UsageWire | null;
  userAnchor?: string;
  model?: string;
  contextWindow?: number;
  turnToken?: number;
  stopErrMsg?: string;
  stopErrCode?: number;

  /** Preempted 见 agentruntime.RunResult.Preempted:停下是为了马上发出排着的消息,不是出错。 */
  preempted?: boolean;
  seq?: number;

  /**
   * 本轮的计时,由 daemon 就着它自己扇出的那条事件流量出来(口径与映射见
   * internal/pkg/turnstats)。按帧重建转录的消费方(浏览器控制台 / peer 视图)
   * 没有第二个来源:桌面端本机会话上那三个数是 chat_svc 在 runtime 之上算完落
   * 自己库的,过不了 wire。
   *
   * DurationMs 是墙上时间、**含**工具空档;TokensPerSec 的分母只数生成段。
   */
  durationMs?: number;
  firstTokenMs?: number;
  tokensPerSec?: number;
}

export function decodeRunResultDoneFrame(v: unknown): RunResultDoneFrame {
  return decodeWire<RunResultDoneFrame>(v, "RunResultDoneFrame", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "RunResultDoneFrame.conversationId",
    );
    o.providerSessionId = optStr(
      o.providerSessionId,
      "RunResultDoneFrame.providerSessionId",
    );
    o.usage = optOf(o.usage, decodeUsageWire);
    o.userAnchor = optStr(o.userAnchor, "RunResultDoneFrame.userAnchor");
    o.model = optStr(o.model, "RunResultDoneFrame.model");
    o.contextWindow = optNum(
      o.contextWindow,
      "RunResultDoneFrame.contextWindow",
    );
    o.turnToken = optNum(o.turnToken, "RunResultDoneFrame.turnToken");
    o.stopErrMsg = optStr(o.stopErrMsg, "RunResultDoneFrame.stopErrMsg");
    o.stopErrCode = optNum(o.stopErrCode, "RunResultDoneFrame.stopErrCode");
    o.preempted = optBool(o.preempted, "RunResultDoneFrame.preempted");
    o.seq = optNum(o.seq, "RunResultDoneFrame.seq");
    o.durationMs = optNum(o.durationMs, "RunResultDoneFrame.durationMs");
    o.firstTokenMs = optNum(o.firstTokenMs, "RunResultDoneFrame.firstTokenMs");
    o.tokensPerSec = optNum(o.tokensPerSec, "RunResultDoneFrame.tokensPerSec");
  });
}

export function encodeRunResultDoneFrame(v: RunResultDoneFrame): string {
  return encodeWire(v);
}

/**
 * AutonomousTurnStartedFrame 在一轮自主续轮开始时由 daemon 发一次。客户端据此
 * 新建一个 agentruntime.AutonomousTurn 推给 AutonomousTurns() 的消费方,并把随后
 * 的 NotifyAutonomousTurnEvent(EventFrame)路由进它的 Events,直到 NotifyAutonomousTurnDone
 * (RunResultDoneFrame)填回该轮 RunResult 并 close。
 */
export interface AutonomousTurnStartedFrame extends WireObject {
  conversationId: string;
  trigger?: string;
  turnToken?: number;
  seq?: number;

  /**
   * Queued 是这一轮回应的排队消息,见 agentruntime.AutonomousTurn.Queued。它们的持久形态是
   * 这一轮开头的用户行。
   */
  queued?: unknown[];
}

export function decodeAutonomousTurnStartedFrame(
  v: unknown,
): AutonomousTurnStartedFrame {
  return decodeWire<AutonomousTurnStartedFrame>(
    v,
    "AutonomousTurnStartedFrame",
    (o) => {
      o.conversationId = reqStr(
        o.conversationId,
        "AutonomousTurnStartedFrame.conversationId",
      );
      o.trigger = optStr(o.trigger, "AutonomousTurnStartedFrame.trigger");
      o.turnToken = optNum(o.turnToken, "AutonomousTurnStartedFrame.turnToken");
      o.seq = optNum(o.seq, "AutonomousTurnStartedFrame.seq");
      o.queued = optArr(o.queued, "AutonomousTurnStartedFrame.queued");
    },
  );
}

export function encodeAutonomousTurnStartedFrame(
  v: AutonomousTurnStartedFrame,
): string {
  return encodeWire(v);
}

/**
 * TurnStartedFrame 在客户端要的一轮开始时由 daemon 发一次,见 NotifyTurnStarted。
 *
 * 它只带会话身份:「开始了」本身就是全部内容,这一轮的模型 / 用量 / 计时都要到终态帧
 * 才知道,而用户那句话紧接着就作为本轮第一条事件到达(fanout 的 prelude)。
 */
export interface TurnStartedFrame extends WireObject {
  conversationId: string;
  seq?: number;
}

export function decodeTurnStartedFrame(v: unknown): TurnStartedFrame {
  return decodeWire<TurnStartedFrame>(v, "TurnStartedFrame", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "TurnStartedFrame.conversationId",
    );
    o.seq = optNum(o.seq, "TurnStartedFrame.seq");
  });
}

export function encodeTurnStartedFrame(v: TurnStartedFrame): string {
  return encodeWire(v);
}

/** BackgroundWork 是 bgwork.Counts 的线上形状。 */
export interface BackgroundWork extends WireObject {
  /** Agents 是还在干活的 AI(子代理、agrctl send 派出的任务):大于 0 时会话算在运行。 */
  agents?: number;

  /** Commands 是还开着的后台命令,不算运行。 */
  commands?: number;
}

export function decodeBackgroundWork(v: unknown): BackgroundWork {
  return decodeWire<BackgroundWork>(v, "BackgroundWork", (o) => {
    o.agents = optNum(o.agents, "BackgroundWork.agents");
    o.commands = optNum(o.commands, "BackgroundWork.commands");
  });
}

export function encodeBackgroundWork(v: BackgroundWork): string {
  return encodeWire(v);
}

/** BackgroundWorkFrame 见 NotifyBackgroundWork。 */
export interface BackgroundWorkFrame extends WireObject {
  conversationId: string;
  work: BackgroundWork;
}

export function decodeBackgroundWorkFrame(v: unknown): BackgroundWorkFrame {
  return decodeWire<BackgroundWorkFrame>(v, "BackgroundWorkFrame", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "BackgroundWorkFrame.conversationId",
    );
    o.work = decodeBackgroundWork(o.work);
  });
}

export function encodeBackgroundWorkFrame(v: BackgroundWorkFrame): string {
  return encodeWire(v);
}

/** MessageQueueFrame 见 NotifyMessageQueue。由 protowire.MessageQueueFrameOf 造,尺寸有界。 */
export interface MessageQueueFrame extends WireObject {
  conversationId: string;

  /** HostRunID 是队列所在的那个执行端进程;换了就是进程重启过,原来那份已经没有了。 */
  hostRunId: string;

  /** Revision 在同一个 HostRunID 内只增不减。 */
  revision: number;
  queued?: QueuedMessage[];
  undelivered?: QueuedMessage[];
}

export function decodeMessageQueueFrame(v: unknown): MessageQueueFrame {
  return decodeWire<MessageQueueFrame>(v, "MessageQueueFrame", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "MessageQueueFrame.conversationId",
    );
    o.hostRunId = reqStr(o.hostRunId, "MessageQueueFrame.hostRunId");
    o.revision = reqNum(o.revision, "MessageQueueFrame.revision");
    o.queued = optArrOf(
      o.queued,
      "MessageQueueFrame.queued",
      decodeQueuedMessage,
    );
    o.undelivered = optArrOf(
      o.undelivered,
      "MessageQueueFrame.undelivered",
      decodeQueuedMessage,
    );
  });
}

export function encodeMessageQueueFrame(v: MessageQueueFrame): string {
  return encodeWire(v);
}

/** QueuedMessage 是 turnhandover.Entry 的线上形状。 */
export interface QueuedMessage extends WireObject {
  queuedId: string;

  /** Text 在 TextTruncated 时只有开头一段。 */
  text: string;
  textTruncated?: boolean;
  imageCount?: number;
  sourceDevice?: string;
  sourceDeviceName?: string;
  origin?: unknown;
  mode?: string;
  state?: string;
  cancellable?: boolean;
  canSendNow?: boolean;
  canSwitchMode?: boolean;
  nowKeepsCommands?: boolean;
  imagesBlockInsert?: boolean;

  /** SurfaceReplies 里放不下的值留空,认得出是哪一段内容的几格总在。 */
  surfaceReplies?: unknown[];
}

export function decodeQueuedMessage(v: unknown): QueuedMessage {
  return decodeWire<QueuedMessage>(v, "QueuedMessage", (o) => {
    o.queuedId = reqStr(o.queuedId, "QueuedMessage.queuedId");
    o.text = reqStr(o.text, "QueuedMessage.text");
    o.textTruncated = optBool(o.textTruncated, "QueuedMessage.textTruncated");
    o.imageCount = optNum(o.imageCount, "QueuedMessage.imageCount");
    o.sourceDevice = optStr(o.sourceDevice, "QueuedMessage.sourceDevice");
    o.sourceDeviceName = optStr(
      o.sourceDeviceName,
      "QueuedMessage.sourceDeviceName",
    );
    o.mode = optStr(o.mode, "QueuedMessage.mode");
    o.state = optStr(o.state, "QueuedMessage.state");
    o.cancellable = optBool(o.cancellable, "QueuedMessage.cancellable");
    o.canSendNow = optBool(o.canSendNow, "QueuedMessage.canSendNow");
    o.canSwitchMode = optBool(o.canSwitchMode, "QueuedMessage.canSwitchMode");
    o.nowKeepsCommands = optBool(
      o.nowKeepsCommands,
      "QueuedMessage.nowKeepsCommands",
    );
    o.imagesBlockInsert = optBool(
      o.imagesBlockInsert,
      "QueuedMessage.imagesBlockInsert",
    );
    o.surfaceReplies = optArr(o.surfaceReplies, "QueuedMessage.surfaceReplies");
  });
}

export function encodeQueuedMessage(v: QueuedMessage): string {
  return encodeWire(v);
}

/** SessionHintFrame 见 NotifySessionHint。两格恰有一格非空。 */
export interface SessionHintFrame extends WireObject {
  conversationId: string;

  /** PromptSuggestion 是 CLI 预测的用户下一句输入。 */
  promptSuggestion?: string;

  /** Title 是 CLI 此刻显示的会话名;经 runtime.renameSession 写进去的也会这样报回来。 */
  title?: string;
}

export function decodeSessionHintFrame(v: unknown): SessionHintFrame {
  return decodeWire<SessionHintFrame>(v, "SessionHintFrame", (o) => {
    o.conversationId = reqStr(
      o.conversationId,
      "SessionHintFrame.conversationId",
    );
    o.promptSuggestion = optStr(
      o.promptSuggestion,
      "SessionHintFrame.promptSuggestion",
    );
    o.title = optStr(o.title, "SessionHintFrame.title");
  });
}

export function encodeSessionHintFrame(v: SessionHintFrame): string {
  return encodeWire(v);
}

/**
 * UsageWire mirrors provider.Usage with stable lowerCamelCase tags. provider.Usage
 * has no JSON tags so we wrap it for wire stability(同 event_wire.go 里同名 helper)。
 */
export interface UsageWire extends WireObject {
  promptTokens: number;
  completionTokens: number;
  reasoningTokens: number;
  cachedTokens: number;
  cacheCreationTokens: number;
  totalTokens: number;
}

export function decodeUsageWire(v: unknown): UsageWire {
  return decodeWire<UsageWire>(v, "UsageWire", (o) => {
    o.promptTokens = reqNum(o.promptTokens, "UsageWire.promptTokens");
    o.completionTokens = reqNum(
      o.completionTokens,
      "UsageWire.completionTokens",
    );
    o.reasoningTokens = reqNum(o.reasoningTokens, "UsageWire.reasoningTokens");
    o.cachedTokens = reqNum(o.cachedTokens, "UsageWire.cachedTokens");
    o.cacheCreationTokens = reqNum(
      o.cacheCreationTokens,
      "UsageWire.cacheCreationTokens",
    );
    o.totalTokens = reqNum(o.totalTokens, "UsageWire.totalTokens");
  });
}

export function encodeUsageWire(v: UsageWire): string {
  return encodeWire(v);
}
