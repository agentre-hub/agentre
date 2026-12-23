/**
 * 对话流的**动作端口** —— 本包与宿主之间唯一的副作用边界。
 *
 * 为什么需要它：转录里的交互卡片（工具审批、回答提问、计划审批、exec 审批）
 * 原本各自直接 import Wails 绑定。桌面端那套接线 agentre-server 永远用不了 ——
 * 它的同一批动作要走 relay RPC 打到远端设备上。所以「渲染什么」进包，
 * 「按下去会发生什么」由宿主注入。
 *
 * 契约约定：
 *   - 所有方法都可能失败。包内只负责把 reject 冒泡给卡片自己的错误态，
 *     不吞异常、不做 toast——提示文案属于宿主的产品决策。
 *   - 形状对齐桌面端 Wails 绑定的 request/response，宿主零转换即可接上；
 *     server 侧则把它们映射成自己的 relay 请求。
 */

import type { MentionRef } from "../chat-input/mentions/xml";
import type { PreviewAnchor } from "../file-preview/anchor";
import type { LinkRoot } from "../lib/link-classify";
import type {
  MemoryDraft,
  MemoryEntryView,
  MemoryWriteResult,
} from "../memory/types";
import type { SurfacesPort } from "../surfaces/port";

export interface AnswerToolPermissionInput {
  sessionId: number;
  requestId: string;
  allow: boolean;
  alwaysAllowSession?: boolean;
  denyReason?: string;
  targetPermissionMode?: string;
}

export interface AnswerUserQuestionInput {
  sessionId: number;
  requestId: string;
  answers?: { questionIndex: number; labels: string[]; otherText?: string }[];
  skipped?: boolean;
}

export type ToolApprovalDecision = "once" | "session" | "always" | "deny";

export interface AnswerToolApprovalInput {
  sessionId: number;
  requestId: string;
  allow: boolean;
  /** 四选审批的明确决议；缺省时由旧端按 allow 视作 once / deny。 */
  decision?: ToolApprovalDecision;
}

export interface SendCardAnswerInput {
  sessionId?: number;
  digest: string;
  index: number;
  action: string;
  values: Record<string, unknown>;
  text: string;
  buttonText?: string;
}

export interface FillComposerInput {
  text: string;
  source?: string;
}

export interface CallPluginPageInput {
  sessionId: number;
  pluginSyncId: string;
  callId: string;
  tool: string;
  arguments: Record<string, unknown>;
}

export interface CallPluginPageResult {
  resultJson?: unknown;
  isError?: boolean;
}

export interface ResolveExecApprovalInput {
  sessionId: number;
  approvalId: string;
  decision: string;
}

export interface ResolveExecApprovalResult {
  status: string;
  decision?: string;
}

export interface ResolvePlanActionInput {
  sessionId: number;
  requestId?: string;
  actionId: string;
  feedback?: string;
}

/**
 * 解析计划动作会**开一轮新的对话**，因此回包带着新轮次的坐标。宿主据此接上
 * 自己的流式订阅（桌面端是 Wails 事件流，server 是 relay 帧流），包内不解释。
 */
export interface ResolvePlanActionResult {
  sessionId?: number;
  userMessageId?: number;
  assistantMessageId?: number;
  stream?: string;
}

/** 预览一个工作根里的文件：`root` 是根的绝对路径，`path` 相对它。 */
export interface PreviewFileTarget {
  root: string;
  path: string;
}

export interface ReadFileResult {
  content: string;
  contentType?: string;
  binary?: boolean;
  tooLarge?: boolean;
}

/** 对话卡片代表的那次 AI 写入（agrctl 结果行的动词）。 */
export type MemoryCardWriteAction = "created" | "updated" | "archived";

/**
 * 一次撤销的结局：`changed` 是条目在这次写入之后又被改过（没有动它）；`gone` 是条目已
 * 不存在；`failed` 的 `reason` 是宿主翻好的业务事实，拿不到可读原因就不给。
 */
export type MemoryUndoResult =
  | { status: "undone" }
  | { status: "changed" }
  | { status: "gone" }
  | { status: "failed"; reason?: string };

export type ResolvedWorkspacePath = {
  exists: boolean;
  relPath?: string;
  isDir?: boolean;
};

/**
 * 对话里记忆卡片的宿主端口（spec 2026-11-11「对话里」）。可选：宿主不提供时，记忆写入
 * 退回通用的命令呈现（agentre-server 今天就是这样）。
 */
export interface MemoryTranscriptPorts {
  /** 条目现在的样子；条目不存在时为 null。 */
  get(id: number): Promise<MemoryEntryView | null>;
  /** 撤销会话 `sessionId` 里对条目做的那次 `action` 写入；条目之后又被改过时回 `changed`。 */
  undoWrite(input: {
    id: number;
    sessionId: number;
    action: MemoryCardWriteAction;
  }): Promise<MemoryUndoResult>;
  /** 卡片就地编辑的保存，以用户身份写。 */
  save(id: number, draft: MemoryDraft): Promise<MemoryWriteResult>;
}

/** 可订阅的「插件键 → 显示名」表；`getSnapshot` 在内容没变时要返回同一个对象。 */
export interface PluginNameSource {
  getSnapshot(): ReadonlyMap<string, string>;
  subscribe(listener: () => void): () => void;
}

export interface TranscriptPorts {
  // ─── 审批与回答：都是「用户对 agent 的一次答复」 ───────────────────────
  answerToolPermission(input: AnswerToolPermissionInput): Promise<void>;
  answerUserQuestion(input: AnswerUserQuestionInput): Promise<void>;
  answerToolApproval(input: AnswerToolApprovalInput): Promise<void>;
  resolveExecApproval(
    input: ResolveExecApprovalInput,
  ): Promise<ResolveExecApprovalResult>;
  resolvePlanAction(
    input: ResolvePlanActionInput,
  ): Promise<ResolvePlanActionResult>;

  // ─── 外壳能力：宿主环境差异最大的一批 ─────────────────────────────────
  /**
   * 在宿主的文件管理器/编辑器里打开一个本地路径。浏览器端可不实现（见下）。
   *
   * 路径在本机不存在（远端会话的文件通常如此）时 reject 一个带
   * `kind: "notFound"` 的失败（与 `FilePreviewFailure` 同一种标记），调用方据此说
   * 事实并给出预览出口；其余失败 reject 宿主自己那句话。
   */
  openPath?(path: string): Promise<void>;
  /**
   * 两条路都在时，点击链接默认走哪一条。浮窗据此给出**相反**的那条（spec
   * 「文件链接浮窗」）。设置仍归宿主：包只读这个答案，不知道设置怎么存。宿主不
   * 提供时浮窗不出相反按钮，点击按今天的 previewFile 握手分流。
   */
  fileOpenDefault?(): "preview" | "external";
  /**
   * 在外部浏览器打开 URL。桌面端走 Wails runtime，浏览器端就是 window.open。
   * 带 sessionId 时宿主可按会话改写目标（远端会话里的 localhost 链接要经端口转发
   * 才够得到执行设备上的服务）；宿主不认这个参数时照旧直接打开。
   */
  openExternalURL?(
    url: string,
    opts?: { sessionId?: number },
  ): void | Promise<void>;
  /**
   * 在宿主的应用内网页预览里打开这条 URL（桌面端的「网页预览」工具窗）。只对指向 localhost
   * 的链接提供入口；宿主不提供时（agentre-server）浮窗里不渲染「应用内预览」。
   */
  previewURL?(sessionId: number, url: string): void;
  /** 读工作区文件（转录里内联图片需要）。 */
  readWorkspaceFile?(sessionId: number, path: string): Promise<ReadFileResult>;
  /** 把一条本地命令挂到终端标签上。纯桌面能力。 */
  attachTerminal?(input: { terminalId: string; command: string }): void;
  /**
   * 转录里 @提及 chip 的点击去向。宿主不提供时 chip 渲染成非交互文本。
   *
   * 「去哪」是宿主的路由问题：桌面端跳 /org 或 /chat 里的会话索引，server 侧的
   * URL 结构完全不同，而 react-router 刻意不在本包的依赖里（见 boundary.test.ts）。
   */
  openMention?(ref: MentionRef): void;
  /**
   * 切到某个会话（子代理卡展开区的「打开会话」）。宿主不提供时入口不渲染：
   * 「会话在宿主里长什么样、怎么导航」是宿主的路由与标签页状态，包内不知道。
   */
  openSession?(sessionId: number): void;
  /**
   * 停掉某个会话正在跑的这一轮(异步 agrctl 卡的停止键)。宿主不提供时停止键不渲染：
   * 「会话能不能被停」是宿主的能力，例如 agentre-server 网页端没有接这条路径。
   *
   * 失败一律 reject：卡片据此把停止键复原。resolve 只表示请求已被接受，卡片继续
   * 显示进行态直到会话状态真的变化。
   */
  stopSession?(sessionId: number): Promise<void>;
  /**
   * 请宿主接手预览这个文件（`path` 是会话级 relPath，与 `readWorkspaceFile`
   * 同一种形状）。返回 `true` 表示宿主已接手（例如桌面端开/复用了右侧栏预览
   * 标签）；返回 `false` 表示宿主眼下谢绝接手（例如设置为「用外部应用打开」），
   * 调用方据此退回今天既有的外部打开路线。
   *
   * 设置读取留在宿主一侧：桌面端的实现自己看 `files.open_action`，包内不需要、
   * 也拿不到这个设置——它是宿主的产品决策。宿主不提供这个端口时（例如未来的
   * 其他宿主），入口按能力探测的老规矩不渲染，而不是渲染出来点了没反应。
   */
  previewFile?(
    sessionId: number,
    /**
     * 字符串 = 会话级 relPath（今天的形状）。`{ root, path }` 只在宿主给了工作根
     * （`SessionLocationProvider` 的 `roots`）时出现：`root` 是链接归属的那个根的
     * 绝对路径，`path` 相对它。
     */
    path: string | PreviewFileTarget,
    anchor?: PreviewAnchor,
    /**
     * `force`：用户在浮窗 / 失败提示里**明确**选了「预览」，宿主忽略
     * 「用外部应用打开」的设置照样接手。
     */
    opts?: { force?: boolean },
  ): boolean;

  /**
   * 用户点了一条不在任何已认领根内的绝对路径：请宿主按自动认领的同一套规则当场
   * 认领（同一仓库的 worktree 才成立），回认领后的**完整**根集合。认领不成立时
   * 照样回集合（不含它）或 reject，调用方都按今天的外部文件处理。宿主不提供时
   * 不认领。
   */
  claimPath?(sessionId: number, absPath: string): Promise<readonly LinkRoot[]>;

  /**
   * 在会话的某个工作根下按顺序探测候选相对路径，返回第一个存在的条目及其是否目录。
   * 用于「AI 在子目录里执行过 `cd`，正文却写了相对仓库根的路径」时的悬浮与点击消歧；
   * 宿主不提供时不探测。
   */
  statWorkspacePath?(
    sessionId: number,
    root: string,
    relPaths: readonly string[],
  ): Promise<ResolvedWorkspacePath | null>;

  /** 记忆卡片（见 `MemoryTranscriptPorts`）。宿主不提供时记忆写入按通用命令呈现。 */
  memory?: MemoryTranscriptPorts;

  /** 对话卡片按钮提交：把卡片值与可读正文发回当前会话。宿主不提供时卡片按钮不可提交。 */
  sendCardAnswer?(input: SendCardAnswerInput): Promise<void>;
  /** 把插件页面或卡片生成的消息填入输入框（永不直接发送）。 */
  fillComposer?(input: FillComposerInput): void;
  /** 读取对话卡片未发送的本机草稿。 */
  loadCardDraft?(
    key: string,
  ):
    | Record<string, unknown>
    | null
    | undefined
    | Promise<Record<string, unknown> | null | undefined>;
  /** 保存对话卡片未发送的本机草稿；传 null 表示清除。 */
  saveCardDraft?(
    key: string,
    values: Record<string, unknown> | null,
  ): void | Promise<void>;
  /** 插件页面发起的 tools/call：由宿主发往会话所在执行端并走同一套工具闸门与审批。 */
  callPluginPage?(input: CallPluginPageInput): Promise<CallPluginPageResult>;
  /**
   * 工具行把插件工具写成「插件名 · 工具名」要用的显示名。宿主不提供，或表里没有这个
   * 插件（已卸载）时写插件键。
   */
  pluginNames?: PluginNameSource;
  /** 打开指定插件的设置页（没接上提示条的处理入口）。宿主不提供时不渲染入口按钮。 */
  openPluginSettings?(pluginSyncId: string): void;
  /**
   * 界面插件：接管 agent 回答里某些标签与代码块的显示。宿主不提供，或登记表是空的时，
   * 回答照常按正文显示。
   */
  surfaces?: SurfacesPort;
}

/**
 * 可选端口的语义是**能力探测**而不是「静默失败」：卡片按 `ports.openPath` 是否
 * 存在来决定渲不渲染那个按钮，而不是渲染出来点了没反应。必填的那五个是
 * 「转录只要含这类卡片就必须能答」——缺了应当在装配期就炸，不该拖到用户点下去。
 */
export type RequiredPortName =
  | "answerToolPermission"
  | "answerUserQuestion"
  | "answerToolApproval"
  | "resolveExecApproval"
  | "resolvePlanAction";
