export type RelationGroupKey =
  | "tasks"
  | "dispatchedBy"
  | "dispatched"
  | "sharing";

export interface RelationLinkedTask {
  id: string;
  /** 展示用编号（如 "12" → 渲染为 #12）；缺省或为空时不显示编号。 */
  displayNumber?: string;
  title: string;
  stage: string;
  otherSessionCount?: number;
}

export interface RelationTaskCandidate {
  id: string;
  displayNumber?: string;
  title: string;
  stage: string;
  linked: boolean;
}

export interface RelationDispatchedByItem {
  dispatchId: string;
  /** 未保存到账号时可缺省。 */
  sessionId?: string;
  title: string;
  agentName?: string;
  method: string;
  /** 与「我派发的」同一套取值；宿主不给时不显示状态图标。 */
  status?: string;
  durationMs?: number;
  createdAt: number;
  /** 为 false 时显示「未保存到账号」且不可点。缺省视为 true。 */
  savedToAccount?: boolean;
}

export interface RelationDispatchedItem {
  dispatchId: string;
  /** 未保存到账号或隔离会话时可缺省。 */
  sessionId?: string;
  /** 桌面端为任务原文，控制台为被派发会话标题。 */
  title: string;
  agentName?: string;
  method: string;
  status: string;
  durationMs?: number;
  isolated?: boolean;
  lastReply?: string;
  createdAt?: number;
  /** 为 false 时显示「未保存到账号」且不可点。缺省视为 true。 */
  savedToAccount?: boolean;
}

export interface RelationSharingItem {
  sessionId: string;
  title: string;
  agentName?: string;
  status: "running" | "waiting" | string;
  rootName?: string;
  /** 仅当端口声明 supportsFileOverlap 为 true 时才显示提醒。 */
  overlapFirst?: string;
  overlapCount?: number;
  /** 为 false 时显示「未保存到账号」且不可点。缺省视为 true。 */
  savedToAccount?: boolean;
}

interface RelationsCapabilities {
  /** 可选能力：「改了相同文件」提醒；未提供或为 false 时不出现提醒与空位。 */
  supportsFileOverlap?: boolean;
}

/** 读四组内容，`useRelations` 用。 */
export interface RelationsSource extends RelationsCapabilities {
  listTasks(): Promise<RelationLinkedTask[]>;
  listDispatchedBy(): Promise<RelationDispatchedByItem[]>;
  listDispatched(): Promise<RelationDispatchedItem[]>;
  listSharing(): Promise<RelationSharingItem[]>;
}

/** 面板上能做的事，`RelationsPanel` 用。 */
export interface RelationsActions extends RelationsCapabilities {
  openTask(taskId: string): void;
  openSession(sessionId: string): void;
  searchTasks(keyword: string): Promise<RelationTaskCandidate[]>;
  linkTask(taskId: string): Promise<void>;
  createLinkedTask(title: string): Promise<void>;
  unlinkTask(taskId: string): Promise<void>;
}

/** 两半由同一处实现的宿主用这一个。 */
export interface RelationsPort extends RelationsSource, RelationsActions {}

export interface RelationGroupState<T> {
  items: T[];
  loading: boolean;
  loaded: boolean;
  /** 最近一次加载失败（不透出机器英文原文）。 */
  error: boolean;
  retry: () => void;
}

export interface RelationsState {
  tasks: RelationGroupState<RelationLinkedTask>;
  dispatchedBy: RelationGroupState<RelationDispatchedByItem>;
  dispatched: RelationGroupState<RelationDispatchedItem>;
  sharing: RelationGroupState<RelationSharingItem>;
  /** 四组条目数之和。 */
  count: number;
  /** 仅当 supportsFileOverlap 为 true 且存在重叠文件时为 true。 */
  overlapAlert: boolean;
  reload: () => void;
  reloadGroup: (group: RelationGroupKey) => void;
}
