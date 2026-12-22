// 审阅模块的共享视图契约（桌面端与 agentre-server 网页端共用）。
// 所有实体标识一律是跨端稳定的 sync id（string）；仅桌面端提供本机编号 `number`。
import type * as React from "react";

export type ReviewStatus =
  | "pending"
  | "changes"
  | "approved"
  | "merged"
  | "closed";

export const REVIEW_STATUSES: ReviewStatus[] = [
  "pending",
  "changes",
  "approved",
  "merged",
  "closed",
];

/** git 宿主：Agentre 托管 / 本机 / 配对的 agentred。 */
export type ReviewHost = {
  kind: "server" | "local" | "agentred";
  deviceName?: string;
  online: boolean;
};

/** 宿主不可用的原因分类（与 C6 契约一致）。 */
export type HostUnavailableReason =
  | "offline"
  | "outdated"
  | "hosting"
  | "missing"
  | "otherDesktop";

/** 写操作后把消息发到关联会话的投递结果。 */
export type DeliveryState = "sent" | "queued" | "failed";

export type DeliveryResult = {
  state: DeliveryState;
  error?: string;
};

export type ActionResult = {
  delivery?: DeliveryResult;
};

export type CreateReviewResult =
  | string
  | { id: string; delivery?: DeliveryResult };

/** 推送上游的已知错误码（未知码退回展示原始 reason）。 */
export type UpstreamErrorCode =
  | "diverged"
  | "authFailed"
  | "network"
  | "rejected";

export type UpstreamResult = {
  ok: boolean;
  code?: UpstreamErrorCode | (string & {});
  reason?: string;
};

export type ReviewAgent = {
  kind: "agent";
  id: string;
  name: string;
  color: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
};

export type Person = { kind: "me" } | ReviewAgent;

export type ReviewOrigin =
  | {
      kind: "session";
      sessionId: string;
      /** 会话在 liveSessions 中的键；缺省时回退到 sessionId。 */
      conversation?: string;
      title: string;
      agent: Person;
      /** 会话所在设备，由宿主自行解释（共享包不解析；缺省时按普通会话地址打开）。 */
      device?: string;
      /** 发起会话已被删除：提交「需修改」前需先选一个 agent 新开会话。 */
      gone?: boolean;
    }
  | { kind: "agent"; agent: Person }
  | { kind: "me" };

export type AttachmentUnavailableReason =
  | "uploading"
  | "offline"
  | "quotaFull"
  | "failed";

export type Attachment = {
  id: string;
  sha256?: string;
  name: string;
  size: number;
  mime: string;
  url?: string;
  width?: number;
  height?: number;
  /** 附件正在上传 / 尚未传到云端 / 空间已满 / 上传失败时的展示态。 */
  unavailable?: {
    reason: AttachmentUnavailableReason;
    hostName?: string;
    /** 0–100，仅 uploading 态使用。 */
    progress?: number;
  };
};

export type Commit = { sha: string; subject: string };

export type Round = {
  n: number;
  head?: string;
  /** 当时基线分支的提交（用于 side=original 对话串跨轮映射）。 */
  base?: string;
  at: number;
  commits: Commit[];
  /** 这一轮新增或更新的附件文件名。 */
  updatedFiles?: string[];
  /** 那一轮的交付说明（当前轮以 ReviewDetail.description 为准）。 */
  note?: string;
};

export type ThreadMessage = {
  id: string;
  author: Person;
  at: number;
  body: string;
  attachments?: Attachment[];
  /** 对方正忙，还没被取走。 */
  queued?: boolean;
  /** 投递到的会话键与队列项 ID（配合 liveSessions 计算是否仍在排队）。 */
  deliveredConversation?: string;
  deliveredQueueId?: string;
};

/** 完成清单项的依据（附件 / 改动文件 / 提交）。 */
export type ChecklistEvidence =
  | { kind: "attachment"; attachmentId: string; label: string }
  | { kind: "file"; path: string; label?: string }
  | { kind: "commit"; sha: string; label?: string };

export type ChecklistMark = "approved" | "changes";

/** 完成清单的一条：每轮一份，可逐条标「认可 / 要改」，已更新条目可看上一轮说法。 */
export type ChecklistItem = {
  id: string;
  title: string;
  note?: string;
  state: "done" | "partial" | "skipped";
  reason?: string;
  evidence?: ChecklistEvidence[];
  changed?: "added" | "updated" | "removed";
  previous?: {
    title?: string;
    note?: string;
    state?: "done" | "partial" | "skipped";
    reason?: string;
  };
  /** 上一轮保留的标记（如认可过且没变）。 */
  mark?: ChecklistMark;
  /** 本轮草稿标记（随「提交意见」发出，再点取消）。 */
  draftMark?: ChecklistMark;
  /** 上一轮认可过且没变，默认折叠成一行保持认可。 */
  keptApproved?: boolean;
};

/** 讨论锚点（可辨识联合）：代码行 / 文本附件行 / 图片标点 / 整个附件 / 清单项。 */
export type ThreadAnchor =
  | {
      kind: "codeLine";
      path: string;
      side?: "original";
      startLine: number;
      endLine: number;
    }
  | {
      kind: "attachmentLine";
      attachmentId: string;
      name: string;
      side?: "original";
      startLine: number;
      endLine: number;
    }
  | {
      kind: "imagePin";
      attachmentId: string;
      name: string;
      x: number;
      y: number;
      pin: number;
    }
  | { kind: "attachmentFile"; attachmentId: string; name: string }
  | { kind: "checklistItem"; itemId: string; title: string };

/** 一条讨论：锚在代码行、文本附件行、图片标点、整个附件或清单项上，开题那条 + 回复；可标记已解决。 */
export type ReviewThread = {
  id: string;
  /** 开在第几轮上（行号 / 标点是那一轮的）。 */
  round: number;
  anchor: ThreadAnchor;
  /** 开题时保存的原始代码片段（跨轮拿不到历史正文时用作过时片段回退）。 */
  snippet?: string;
  /** [0] 是开题那条，其后为回复。 */
  messages: ThreadMessage[];
  resolved: boolean;
  /** 开题之后这几行又被改过：保留当时被评论的原代码片段。 */
  outdated?: { startLine: number; lines: string[] };
  /** 草稿：尚未随一轮提交发出，仅自己可见。 */
  draft?: boolean;
  /** agent 只在对话里回复、未写回讨论串时的指向。 */
  chatReplyRef?: {
    sessionId: string;
    messageId?: string;
    agent: Person;
    at: number;
  };
};

/** 审阅关联的看板任务（至多一个）。 */
export type ReviewTaskLink = {
  id: string;
  /** 本机任务编号（仅桌面端提供，网页端省略）。 */
  number?: number;
  title: string;
  stage: string;
};

/** 「关联任务」选择器的一项：附带所属项目 sync id。 */
export type ReviewTaskOption = ReviewTaskLink & { projectId: string };

export type MergeMethod = "squash" | "merge";

export type TimelineEvent =
  | { id: string; at: number; actor: Person; kind: "created" }
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "pushed";
      round: number;
      commits?: Commit[];
      updatedFiles?: string[];
    }
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "submitted";
      round: number;
      verdict: "changes" | "approve";
      count: number;
      summary?: string;
      attachments?: Attachment[];
      /** 随本次提交一起发布的对话串 ID（后端记录，时间线唯一归并依据）。 */
      threadIds?: string[];
      fixAgent?: Person;
    }
  /** 时间线上的普通评论：立即发出，不改审阅状态。 */
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "commented";
      body: string;
      attachments?: Attachment[];
      /** 对方正忙，还没被取走。 */
      queued?: boolean;
      deliveredConversation?: string;
      deliveredQueueId?: string;
    }
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "requested";
      to: ReviewAgent;
    }
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "merged";
      method: MergeMethod;
      sha: string;
    }
  | {
      id: string;
      at: number;
      actor: Person;
      kind: "upstream";
      ok: boolean;
      code?: UpstreamErrorCode | (string & {});
      reason?: string;
    }
  | { id: string; at: number; actor: Person; kind: "closed" }
  | { id: string; at: number; actor: Person; kind: "reopened" };

/** 列表 / 详情 / 选择器共用的轻量项目信息（不含分支与宿主，避免全量探测每台机器）。 */
export type ReviewProject = {
  id: string;
  name: string;
  color: string;
  icon: string;
  depth?: number;
  parentId?: string;
};

/** 选中单个项目后再按需拉取的分支列表与宿主信息。 */
export type ProjectBranchesResult =
  | {
      ok: true;
      branches: string[];
      defaultBase: string;
      host: ReviewHost;
      hosted: boolean;
    }
  | {
      ok: false;
      reason: HostUnavailableReason;
      host?: ReviewHost;
      detail?: string;
    };

export type DeliverableSummary = {
  hasNote: boolean;
  fileCount: number;
  imageCount: number;
  totalAttachments: number;
  checklistCount?: number;
};

/** 某个 agent 在这份审阅上的会话现状。修改（交付人）与审阅各一种角色；没有活动就没有这一条。 */
export type AgentWork = {
  agent: ReviewAgent;
  role: "fix" | "review";
  state: "queued" | "running" | "waiting" | "stopped";
  since: number;
  /** 正在做的那一步（会话里最近一次工具调用的说明）。 */
  step?: string;
  /** 在等我回答的问题。 */
  ask?: string;
  sessionId?: string;
};

/** 宿主通过 liveSessions 端口上报的单条会话实时状态。 */
export type LiveSessionState = {
  state: "running" | "waiting" | "queued" | "idle" | "unknown";
  since: number;
  step?: string;
  ask?: string;
  sessionId?: string;
  queuedIds: string[];
};

export type LiveSessionsMap = Record<string, LiveSessionState>;

export type ReviewSummary = {
  id: string;
  /** 本机编号 `#N`（仅桌面端提供，网页端省略）。 */
  number?: number;
  title: string;
  project: ReviewProject;
  /** 代码分支（可选；无代码审阅不带此项）。 */
  code?: { source: string; base: string };
  deliverable?: DeliverableSummary;
  status: ReviewStatus;
  round: number;
  unresolved: number;
  /** 尚未标记的完成清单条数（用于列表行概要）。 */
  unreviewedChecklist?: number;
  /** 全部审阅人（至少一位）。 */
  reviewers: Person[];
  /** agent 审阅者 id → 会话键，供 deriveWork 查 liveSessions。 */
  reviewerConversations?: Record<string, string>;
  /** 后端已算好的审阅者结论（列表页无 timeline 时供 deriveWork 判定是否已给结论）。 */
  reviewerVerdicts?: Record<
    string,
    { verdict: "changes" | "approve"; round: number }
  >;
  /** 直接提供的活动状态（未接 liveSessions 时回退使用）。 */
  work?: AgentWork[];
  origin: ReviewOrigin;
  /** 代码宿主（无代码审阅省略）。 */
  host?: ReviewHost;
  updatedAt: number;
  /** 后端判定的「轮到我处理」（前端还会结合 waiting 工作态计算最终 needsMe）。 */
  needsMe: boolean;
  task?: ReviewTaskLink;
};

export type ReviewDetail = ReviewSummary & {
  description: string;
  descriptionAttachments?: Attachment[];
  checklist?: ChecklistItem[];
  rounds: Round[];
  threads: ReviewThread[];
  timeline: TimelineEvent[];
  /** 源分支相对当前轮次头提交的新提交数（> 0 时可请求重审；已通过时合并前须先请求重审）。 */
  newCommitsCount?: number;
  /**
   * 合并后还会推送到哪个远端（上游地址，或机器仓库的 `origin`）；空串 = 确知不会推送，
   * 省略 = 不知道。省略时看 `upstream.url`。
   */
  mergePushTarget?: string;
  upstream?: {
    url: string;
    lastSync?: {
      ok: boolean;
      at: number;
      code?: UpstreamErrorCode | (string & {});
      reason?: string;
    };
  };
};

/** 交付物里的一个附件（文档 / 纯文本 / 图片 / 其他文件）。 */
export type DeliverableAttachment = {
  id: string;
  sha256?: string;
  /** 上一版本的内容标识 / sha256（供跨轮判断 prevUrl / original 对应哪一版）。 */
  prevId?: string;
  name: string;
  kind: "markdown" | "text" | "image" | "file";
  mime: string;
  size: number;
  status: "added" | "modified" | "deleted" | "unchanged";
  /** Markdown / 纯文本：当前轮与上一轮内容。 */
  original?: string;
  modified?: string;
  /** 图片：当前版与上一版 URL。 */
  url?: string;
  prevUrl?: string;
  width?: number;
  height?: number;
  /** 取不到内容时的状态。 */
  unavailable?: {
    reason: AttachmentUnavailableReason;
    hostName?: string;
    progress?: number;
  };
};

export type DeliverablesResult = {
  note: string;
  noteAttachments: Attachment[];
  /** 增量视图下若后端明确标出说明未变，则隐藏。 */
  noteChanged?: boolean;
  checklist: ChecklistItem[];
  /** 增量视图下若后端明确标出清单未变，则隐藏。 */
  checklistChanged?: boolean;
  items: DeliverableAttachment[];
};

/** 文件页查看范围：全部改动 / 自上一轮以来 / 历史某一轮。 */
export type DiffRange =
  | { kind: "all" }
  | { kind: "incremental" }
  | { kind: "round"; n: number };

export type DiffViewMode = "unified" | "split";

/** 锚点：side 缺省 = 右侧（源分支）；"original" = 左侧（基线 / 上一轮）。行号 1 起、闭区间。 */
export type LineAnchor = {
  side?: "original";
  startLine: number;
  endLine: number;
};

export type AnchoredItem = {
  key: string;
  anchor: LineAnchor;
  tone: "open" | "draft" | "resolved" | "outdated";
};

export type RenderFileIcon = (path: string) => React.ReactNode;

/** 宿主提供的文件动作（没有就不出现在 … 菜单里）。 */
export type ReviewFileActions = {
  openWith?: (path: string) => void;
};

export type FileAtResult = {
  content: string;
  exists: boolean;
  tooLarge?: boolean;
};

export type ReviewFileChange = {
  path: string;
  oldPath?: string;
  status: "modified" | "added" | "deleted" | "renamed";
  /** 预加载的文件正文；按需懒加载模式下可省略，由 ports.fileAt 取回。 */
  original?: string;
  modified?: string;
  added?: number;
  deleted?: number;
  binary?: boolean;
  tooLarge?: boolean;
  oldSize?: number;
  newSize?: number;
  /** 左右两列对应的提交 SHA（缺省回退到 FilesResult.baseCommit / headCommit）。 */
  leftCommit?: string;
  rightCommit?: string;
  /** 左右两列分别对应的版本标签。 */
  leftLabel?: string;
  rightLabel?: string;
};

export type FilesResult =
  | {
      ok: true;
      files: ReviewFileChange[];
      /** 本范围左侧（基线 / 上一轮）与右侧（源头）提交 SHA。 */
      baseCommit?: string;
      headCommit?: string;
      /** 自上一轮以来基线分支是否也前进了。 */
      baseUpdated?: boolean;
      truncated?: boolean;
    }
  | {
      ok: false;
      reason: HostUnavailableReason;
      host: ReviewHost;
      detail?: string;
    };

export type MergeRefusal =
  | "conflict"
  | "baseCheckedOut"
  | "sourceMoved"
  | "hostUnavailable"
  /** 宿主机器上的 agentred / 桌面端版本过旧，要先升级。 */
  | "hostOutdated"
  | "pushRejected"
  | "authFailed"
  | "network"
  | "notApproved";

export type MergeResult =
  | { ok: true; upstream?: UpstreamResult; delivery?: DeliveryResult }
  | { ok: false; reason: MergeRefusal; detail?: string; files?: string[] };

export type NewReviewInput = {
  projectId: string;
  code?: { source: string; base: string };
  title: string;
  description: string;
  descriptionAttachments?: Attachment[];
  deliverables?: Attachment[];
  reviewer: Person;
  taskId?: string;
  originSessionId?: string;
};

/** 回复对话串的输入对象。 */
export type ReplyThreadInput = {
  body: string;
  attachments?: Attachment[];
  toAgentIds?: string[];
};

/** 概览末尾普通评论的输入对象。 */
export type CommentReviewInput = {
  body: string;
  attachments?: Attachment[];
  toAgentIds?: string[];
  /**
   * 连同我还没提交的行评论与清单标记一起发出，不给结论、不改审阅状态；此时 body 可以为空。
   * 只有宿主声明了 `commentPublishesDrafts` 才会带上。
   */
  publishDrafts?: boolean;
};

/** 提交意见的输入对象。 */
export type SubmitReviewInput = {
  verdict: "changes" | "approve";
  summary: string;
  fixAgentId?: string;
  attachments?: Attachment[];
  toAgentIds?: string[];
  viewedRound: number;
};

/** 一次失败怎么对用户说：message 是本地化的事实，detail 是只供排查的原文（默认收起）。 */
export type ReviewFailure = { message: string; detail?: string };

/** 撤回排队消息的返回值：纯正文，或正文 + 附件。 */
export type WithdrawResult =
  | string
  | { body: string; attachments?: Attachment[] };

export interface ReviewPorts {
  list(): Promise<ReviewSummary[]>;
  get(id: string): Promise<ReviewDetail>;
  files(id: string, range: DiffRange): Promise<FilesResult>;
  /** 按提交和路径按需取单侧文件内容（懒加载 diff 与跨轮过时检测）。 */
  fileAt?(id: string, commit: string, path: string): Promise<FileAtResult>;
  /** 取当前范围的交付物（交付说明、清单、附件）。 */
  deliverables?(id: string, range: DiffRange): Promise<DeliverablesResult>;
  /** 开一条新讨论（先是草稿，随下一次提交发出）。 */
  addThread(
    id: string,
    t: {
      anchor: ThreadAnchor;
      body: string;
      /** 被评论的原代码/文档片段（UTF-8 ≤ 16384 字节，按行尾截断），供发给 agent 与已过时回退。 */
      snippet?: string;
      attachments?: Attachment[];
      /** 锚定轮次；缺省为当前轮（例如在「自上一轮以来」左侧行开评论时传上一轮）。 */
      round?: number;
    },
  ): Promise<void>;
  updateDraft(
    id: string,
    threadId: string,
    body: string,
    attachments?: Attachment[],
  ): Promise<void>;
  deleteDraft(id: string, threadId: string): Promise<void>;
  /** 回复立即发出。 */
  reply(
    id: string,
    threadId: string,
    input: ReplyThreadInput,
  ): Promise<void | ActionResult>;
  /** 在概览末尾发一条普通评论，立即发出，不改审阅状态。 */
  comment(id: string, input: CommentReviewInput): Promise<void | ActionResult>;
  /** 宿主的 comment 认得 `publishDrafts`；不声明时只写了行评论就不能点「评论」。 */
  commentPublishesDrafts?: boolean;
  /**
   * 请某个 agent 来审 / 不再请它审。人已经加上或移开、只是消息没送到时，用返回的投递结果
   * 说明，不要拒绝：拒绝会被说成「没能移开审阅者」。
   */
  setReviewer(
    id: string,
    agentId: string,
    on: boolean,
  ): Promise<void | ActionResult>;
  /** 撤回一条还在排队的评论或回复，返回原文（及可选附件）放回输入框。 */
  withdraw(id: string, messageId: string): Promise<WithdrawResult>;
  stopWork(id: string, agentId: string): Promise<void>;
  resumeWork(id: string, agentId: string): Promise<void>;
  resolveThread(id: string, threadId: string, resolved: boolean): Promise<void>;
  /** 标某条清单项为「认可 / 要改」（null 取消）；标记是草稿，随「提交意见」发出。 */
  setChecklistMark?(
    id: string,
    itemId: string,
    mark: ChecklistMark | null,
  ): Promise<void>;
  /** 全部认可（只作用于未标记的「已完成」项）。 */
  approveAllChecklist?(id: string): Promise<void>;
  submit(id: string, input: SubmitReviewInput): Promise<void | ActionResult>;
  /** 请求重审（源分支有新提交或交付物有变化时创建下一轮并回到待审）。 */
  ready(id: string): Promise<void | ActionResult>;
  merge(id: string, method: MergeMethod): Promise<MergeResult>;
  retryUpstream(id: string): Promise<UpstreamResult>;
  setClosed(id: string, closed: boolean): Promise<void>;
  create(input: NewReviewInput): Promise<CreateReviewResult>;
  projects(): Promise<ReviewProject[]>;
  branches(projectId: string): Promise<ProjectBranchesResult>;
  agents(): Promise<ReviewAgent[]>;
  tasks(): Promise<ReviewTaskOption[]>;
  /**
   * 上传附件并回传最终 Attachment（带 sha256 / url）。超出托管配额时以带
   * `reason: "quotaFull"` 的错误拒绝，界面就地显示「托管空间已满」。
   */
  uploadAttachment?(
    file: File,
    onProgress?: (progress: number) => void,
  ): Promise<Attachment>;
  /** 按需获取附件的可访问 URL（图片预览等）。 */
  attachmentUrl?(a: Attachment): Promise<string>;
  /**
   * 没发出去的内容（意见、回复、行评论）存在本机哪里：同步读写，值可 JSON 序列化，
   * 传 null 即删除。宿主不提供时只在本次运行内保留；存不下时静默放弃，不得抛错。
   */
  loadInputDraft?(key: string): Record<string, unknown> | undefined;
  saveInputDraft?(key: string, values: Record<string, unknown> | null): void;
  /**
   * 把一次失败翻译成用户看得懂的一句话。`what` 是已翻译的「什么没成」（如「回复没发出去」，
   * 不带句末标点），认得出原因时由宿主拼上原因。不提供、或返回 undefined 时，
   * 只说 `what`，错误原文进折叠的详情。
   */
  describeFailure?(err: unknown, what: string): ReviewFailure | undefined;
  /** 触发下载附件。 */
  downloadAttachment?(a: Attachment): Promise<void> | void;
  /** 读取文本类附件内容。 */
  attachmentText?(a: Attachment): Promise<string>;
  /** 查询一组会话的实时状态，由 deriveWork 映射为 AgentWork[]。 */
  liveSessions?(
    conversations: string[],
  ): Promise<LiveSessionsMap> | LiveSessionsMap;
  /** 仅在给定会话的实时状态投影发生变化时回调，只刷新 liveSessions，不重拉列表/详情/diff。 */
  subscribeLive?(conversations: string[], cb: () => void): () => void;
  /** 数据变化时回调。 */
  subscribe(cb: () => void): () => void;
}

/** 宿主的导航与平台能力（路由、打开会话 / 看板任务）。 */
export interface ReviewNav {
  toList(): void;
  toDetail(id: string): void;
  /** 打开会话；把整份 origin 一起交给宿主，宿主据此决定要不要带上它所在设备的寻址。 */
  openSession?(sessionId: string, origin?: ReviewOrigin): void;
  openTask?(taskId: string): void;
}
