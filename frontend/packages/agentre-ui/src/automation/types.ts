import type * as React from "react";

/** 自动化运行记录的全部状态（与规格「一次运行」对齐）。 */
export const AUTOMATION_RUN_STATUSES = [
  "queued",
  "running",
  "waiting",
  "completed",
  "failed",
  "stopped",
  "skipped",
  "no_items",
  "script_failed",
  "dispatch_failed",
  "expired",
] as const;

export type AutomationRunStatus = (typeof AUTOMATION_RUN_STATUSES)[number];

/** 自动化触发来源。 */
export const AUTOMATION_TRIGGERS = [
  "schedule",
  "manual",
  "remote",
  "webhook",
] as const;

export type AutomationTrigger = (typeof AUTOMATION_TRIGGERS)[number];

/** 执行设备摘要（未登录时为 null）。 */
export interface AutomationExecDeviceView {
  fingerprint: string;
  name: string;
  online: boolean;
  isCurrent: boolean;
}

/** 定时配置摘要。 */
export interface AutomationScheduleView {
  enabled: boolean;
  cron: string;
  timezone: string;
  /** 下次触发时间（unix ms，0 表示无）。 */
  nextRunAt: number;
}

/** 数据源脚本摘要。 */
export interface AutomationSourceSummary {
  enabled: boolean;
  interpreter?: string;
  /** 上次检查时间（unix ms，0 表示从未）。 */
  lastCheckedAt?: number;
}

/** 自动化调用的 Agent 身份。 */
export interface AutomationAgentIdentity {
  id: string;
  name: string;
  color?: string;
  iconKey?: string;
  avatarDataUrl?: string;
}

/** 最近一次运行摘要。 */
export interface AutomationLastRunView {
  status: AutomationRunStatus;
  /** 触发时间（unix ms）。 */
  at: number;
}

/**
 * 自动化列表项与头部消费的纯数据视图契约（无 Wails、无 HTTP）。
 * 未保存标记由页面级 `dirty` 状态表达，不挂在数据对象上。
 */
export interface AutomationView {
  id: string;
  name: string;
  enabled: boolean;
  execDevice: AutomationExecDeviceView | null;
  schedule: AutomationScheduleView;
  webhookEnabled: boolean;
  source: AutomationSourceSummary | null;
  agent: AutomationAgentIdentity | null;
  lastRun: AutomationLastRunView | null;
}

/** 单次运行产出的新条目。 */
export interface AutomationRunItemView {
  title: string;
  dedupeKey: string;
}

/** 运行记录关联的会话摘要。 */
export interface AutomationRunSessionView {
  title: string;
  deviceName: string;
  /** 会话是否跑在本机（无设备名时按当前界面语言展示「本机」/ "This device"）。 */
  isLocalDevice?: boolean;
  openable: boolean;
}

/** 单条运行记录的纯数据视图契约。 */
export interface AutomationRunView {
  id: string;
  status: AutomationRunStatus;
  trigger: AutomationTrigger;
  /** 触发时间（unix ms）。 */
  firedAt: number;
  /** 耗时（ms，0 表示无或尚未结束）。 */
  durationMs: number;
  itemCount: number;
  items: AutomationRunItemView[];
  prompt: string;
  reason: string;
  session: AutomationRunSessionView | null;
}

export type AutomationLoadState = "loading" | "failed" | "ready";

export interface AutomationLoadError {
  message: string;
  detail?: string;
}

export type AutomationTab = "settings" | "runs";

/** 运行记录页签的数据与加载态。 */
export interface AutomationRunsState {
  status: AutomationLoadState;
  items: AutomationRunView[];
  error?: AutomationLoadError | null;
  onRetry?: () => void;
}

/** 放弃未保存修改的确认弹窗状态（由宿主在切页 / 切条时控制）。 */
export interface AutomationDiscardConfirm {
  open: boolean;
  name?: string;
  onConfirm: () => void;
  onCancel: () => void;
}

/** 共享自动化页外壳的 props / ports 契约。 */
export interface AutomationPageProps {
  loadState: AutomationLoadState;
  loadError?: AutomationLoadError | null;
  onRetryLoad?: () => void;

  automations: AutomationView[];
  selectedId: string | null;
  /**
   * 覆盖当前详情区展示的对象（例如新建尚未落库、不在 `automations` 里的草稿）。
   * 不传时按 `selectedId` 从 `automations` 中查找。
   */
  activeAutomation?: AutomationView | null;

  query: string;
  onQueryChange: (query: string) => void;
  onCreate: () => void;
  onSelect: (id: string) => void;
  onRunNow: () => void;
  /** 传了才在头部显示「保存」：有未保存修改或尚未落库时它是主按钮，运行降为次按钮。 */
  onSave?: () => void;
  onToggle: (id: string, nextEnabled: boolean) => void;
  onDelete: (id: string) => void;
  onOpenSession?: (run: AutomationRunView) => void;

  tab: AutomationTab;
  onTabChange: (tab: AutomationTab) => void;
  runs: AutomationRunsState;
  /** 设置页签插槽（由宿主填入自动化设置编辑器）。 */
  renderSettings: (automation: AutomationView) => React.ReactNode;

  /**
   * 正在看哪条运行记录（null = 没有打开任何一条）。窄容器一次只放得下列表或详情，由它决定；
   * 宽容器两栏并排，没有打开时仍显示第一条。
   * 传了就听宿主的（宿主要把它挂到系统返回上），不传时自己管。
   */
  runId?: string | null;
  /** 点开一条记录或点「‹ 运行记录」时报出意图，受控与否都会调用。 */
  onRunIdChange?: (runId: string | null) => void;
  /** 宿主页头已有返回键：窄容器里的运行详情不再画「‹ 运行记录」。 */
  hideRunBack?: boolean;
  /** 宿主页头已写着「自动化」并带新建键：左栏不再画标题、数量与「＋」。 */
  hideListHeader?: boolean;
  /** 宿主页头已写着这条自动化的名称：详情头部不再重复头像与名称。 */
  hideDetailTitle?: boolean;

  dirty?: boolean;
  /** 正在保存：头部的保存与运行都不可按。 */
  saving?: boolean;
  running?: boolean;
  busy?: boolean;
  /** 覆盖「立即运行」按钮是否可用；不传时按 running/busy/dirty 与名称推断。 */
  canRunNow?: boolean;
  discardConfirm?: AutomationDiscardConfirm | null;
  /** 当前时间戳（unix ms），用于相对时间格式化；测试可固定传入。 */
  now?: number;
}
