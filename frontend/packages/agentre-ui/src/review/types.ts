// 审阅模块的共享视图契约（桌面端与 agentre-server 网页端共用）。
// 所有实体标识一律是跨端稳定的 sync id（string）；仅桌面端提供本机编号 `number`。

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
      title: string;
      agent: Person;
      /** 发起会话已被删除：提交「需修改」前需先选一个 agent 新开会话。 */
      gone?: boolean;
    }
  | { kind: "agent"; agent: Person }
  | { kind: "me" };

export type Commit = { sha: string; subject: string };

export type Round = {
  n: number;
  head: string;
  /** 当时基线分支的提交（用于 side=original 对话串跨轮映射）。 */
  base?: string;
  at: number;
  commits: Commit[];
};

export type ThreadMessage = {
  id: string;
  author: Person;
  at: number;
  body: string;
};

/** 一条行间讨论：锚在某几行上，开题那条 + 回复；可标记已解决。 */
export type ReviewThread = {
  id: string;
  /** 开在第几轮上（行号是那一轮头上的行号）。 */
  round: number;
  path: string;
  /** 锚在左侧（基线 / 上一轮）；缺省表示右侧（源分支）。 */
  side?: "original";
  startLine: number;
  endLine: number;
  /** 开题时保存的原始代码片段（跨轮拿不到历史正文时用作过时片段回退）。 */
  snippet?: string;
  /** [0] 是开题那条，其后为回复。 */
  messages: ThreadMessage[];
  resolved: boolean;
  /** 开题之后这几行又被改过：保留当时被评论的原代码片段。 */
  outdated?: { startLine: number; lines: string[] };
  /** 草稿：尚未随一轮提交发出，仅自己可见。 */
  draft?: boolean;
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
      commits: Commit[];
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
      /** 就整体意见的往来回复。 */
      replies?: ThreadMessage[];
      fixAgent?: Person;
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

export type ReviewSummary = {
  id: string;
  /** 本机编号 `#N`（仅桌面端提供，网页端省略）。 */
  number?: number;
  title: string;
  project: ReviewProject;
  source: string;
  base: string;
  status: ReviewStatus;
  round: number;
  unresolved: number;
  reviewer: Person;
  origin: ReviewOrigin;
  host: ReviewHost;
  updatedAt: number;
  /** 轮到我处理（待审且审阅人是我，或我参与过且已通过未合并）。 */
  needsMe: boolean;
  task?: ReviewTaskLink;
};

export type ReviewDetail = ReviewSummary & {
  description: string;
  rounds: Round[];
  threads: ReviewThread[];
  timeline: TimelineEvent[];
  /** 源分支相对当前轮次头提交的新提交数（> 0 时可请求重审；已通过时合并前须先请求重审）。 */
  newCommitsCount?: number;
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
  | "pushRejected"
  | "authFailed"
  | "network"
  | "notApproved";

export type MergeResult =
  | { ok: true; upstream?: UpstreamResult; delivery?: DeliveryResult }
  | { ok: false; reason: MergeRefusal; detail?: string; files?: string[] };

export type NewReviewInput = {
  projectId: string;
  source: string;
  base: string;
  title: string;
  description: string;
  reviewer: Person;
  taskId?: string;
  originSessionId?: string;
};

export interface ReviewPorts {
  list(): Promise<ReviewSummary[]>;
  get(id: string): Promise<ReviewDetail>;
  files(id: string, range: DiffRange): Promise<FilesResult>;
  /** 按提交和路径按需取单侧文件内容（懒加载 diff 与跨轮过时检测）。 */
  fileAt?(id: string, commit: string, path: string): Promise<FileAtResult>;
  /** 开一条新讨论（先是草稿，随下一次提交发出）。 */
  addThread(
    id: string,
    t: {
      path: string;
      side?: "original";
      startLine: number;
      endLine: number;
      body: string;
      /** 锚定轮次；缺省为当前轮（例如在「自上一轮以来」左侧行开评论时传上一轮）。 */
      round?: number;
    },
  ): Promise<void>;
  updateDraft(id: string, threadId: string, body: string): Promise<void>;
  deleteDraft(id: string, threadId: string): Promise<void>;
  /** 回复立即发出。 */
  reply(
    id: string,
    threadId: string,
    body: string,
  ): Promise<void | ActionResult>;
  /** 就某次提交的整体意见回复（立即发出）。 */
  replySummary(
    id: string,
    eventId: string,
    body: string,
  ): Promise<void | ActionResult>;
  resolveThread(id: string, threadId: string, resolved: boolean): Promise<void>;
  submit(
    id: string,
    verdict: "changes" | "approve",
    summary: string,
    fixAgentId?: string,
  ): Promise<void | ActionResult>;
  /** 请求重审（源分支有新提交时创建下一轮并回到待审）。 */
  ready(id: string): Promise<void | ActionResult>;
  merge(id: string, method: MergeMethod): Promise<MergeResult>;
  retryUpstream(id: string): Promise<UpstreamResult>;
  setClosed(id: string, closed: boolean): Promise<void>;
  create(input: NewReviewInput): Promise<CreateReviewResult>;
  projects(): Promise<ReviewProject[]>;
  branches(projectId: string): Promise<ProjectBranchesResult>;
  agents(): Promise<ReviewAgent[]>;
  tasks(): Promise<ReviewTaskOption[]>;
  /** 数据变化时回调。 */
  subscribe(cb: () => void): () => void;
}

/** 宿主的导航与平台能力（路由、打开会话 / 看板任务）。 */
export interface ReviewNav {
  toList(): void;
  toDetail(id: string): void;
  openSession?(sessionId: string): void;
  openTask?(taskId: string): void;
}
