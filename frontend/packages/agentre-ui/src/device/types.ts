// 设置 › 设备页的视图契约（spec 2026-11-25「设备页」「上报的内容」）。
//
// 设备情况的形状就是 pkg/syncwire.DeviceFactsReport 的 JSON：桌面端经 Wails 拿到的是 Go
// 结构体序列化的那一份，控制台从 server 读到的是 server 持久化的同一份上报，两个宿主都
// 不必再各自翻译一遍。其余字段（在线、名称、标签、顺序）由宿主从各自的来源拼出来。
import type * as React from "react";

/** 参与派发的设备种类；cli 设备（agrctl login）不进设备页。 */
export type DeviceKind = "desktop" | "agentred";

export type DeviceRuntimeFactDTO = {
  /** 运行时类型，与引擎配置的 type 同一套词（claudecode / codex / piagent / antigravity）。 */
  runtime: string;
  found: boolean;
  version?: string;
  path?: string;
  minimum_version?: string;
  below_minimum: boolean;
  /** NATIVE_LOGIN_STATES 之一；只有 Claude Code 与 Codex 报。 */
  native_login?: string;
  /** 已登录时用的哪种账号：NATIVE_LOGIN_METHODS 之一；分不清时没有。 */
  native_login_method?: string;
};

export type DeviceACPEngineFactDTO = {
  engine_sync_id: string;
  resolvable: boolean;
};

export type DeviceServiceEngineFactDTO = {
  engine_sync_id: string;
  runtime: string;
  credential_present: boolean;
  /** 没有凭据也能跑（本机回环地址上的 Hermes serve）。 */
  credential_optional?: boolean;
  /** succeeded / failed / never。 */
  last_connection: string;
  last_connection_at?: number;
};

export type DeviceSkillPacksDTO = {
  runtime: string;
  pack_ids: string[] | null;
};

export type DeviceLocalPathDTO = {
  project_sync_id: string;
  path: string;
};

export type DeviceFactsReportDTO = {
  collected_at: number;
  runtimes: DeviceRuntimeFactDTO[] | null;
  acp_engines: DeviceACPEngineFactDTO[] | null;
  service_engines: DeviceServiceEngineFactDTO[] | null;
  skill_packs: DeviceSkillPacksDTO[] | null;
  local_paths: DeviceLocalPathDTO[] | null;
};

/** 设备页的一行。 */
export type DeviceListItemView = {
  fingerprint: string;
  /** 显示名；宿主负责给本机一个名字。 */
  name: string;
  kind: DeviceKind;
  /** 这台电脑（只有桌面端宿主会有）。 */
  isSelf: boolean;
  /**
   * 此刻够得着。桌面端行为 false 时说的是「那台电脑上的 Agentre 没开」，agentred 为
   * false 时是离线。
   */
  online: boolean;
  /** 上次在线（Unix 毫秒）；0 = 不知道。 */
  lastSeenAt: number;
  labels: string[];
  /** Agentre / agentred 的版本展示串；空 = 不知道。 */
  version?: string;
  /** 系统（server 设备清单里的 platform）；空 = 不知道。 */
  platform?: string;
  /** 最后一份上报；从没收到过为 null。 */
  facts?: DeviceFactsReportDTO | null;
  /** 这份上报的时间（Unix 毫秒）；0 = 没有。 */
  reportedAt?: number;
};

/**
 * 展开区的写入口。每一项都是可选的：没给就是这个宿主（或这台设备）不能做这件事，
 * 界面上也就不出现对应的控件。
 */
export type DeviceDetailPorts = {
  /** 让这台设备立即重探并上报。 */
  refresh?: () => Promise<void>;
  /** 整体替换这台设备的标签。 */
  saveLabels?: (labels: string[]) => Promise<void>;
  /** 仅此设备的覆盖：各运行时的 CLI 路径，空串 = 自动探测。 */
  cliPaths?: {
    get: (runtime: string) => Promise<string>;
    set: (runtime: string, path: string) => Promise<void>;
  };
  /** 引擎配置 sync_id → 名称；认不出时界面写「已删除的引擎配置」。 */
  engineName?: (syncId: string) => string | undefined;
  /** 项目 sync_id → 名称；认不出时只显示路径。 */
  projectName?: (syncId: string) => string | undefined;
  /**
   * 改这台设备上某个项目的路径（与项目设置里同一份数据）；空串 = 清掉。只对 projectName
   * 认得出的项目给输入框——认不出的那一行宿主也没法写。
   */
  projectPaths?: {
    set: (projectSyncId: string, path: string) => Promise<void>;
    /**
     * 宿主自己持有、不来自这台设备上报的路径（桌面端：配对的 agentred 的路径住在这台
     * 桌面端的项目位置表里，agentred 不上报路径）。与上报的路径按项目合并，同一个项目
     * 以这一份为准——它就是 `set` 写的那一份。
     */
    rows?: readonly DeviceLocalPathDTO[];
    /**
     * 能在这台设备上配路径的项目；还没有路径的那些出现在「添加项目路径」里。缺席 = 不画
     * 添加入口。
     */
    projects?: readonly DeviceProjectOptionView[];
  };
};

/** 「添加项目路径」里的一个项目。 */
export type DeviceProjectOptionView = { syncId: string; name: string };

/** 拖动排序的宿主缝：传感器与 useSortable 都在宿主，包里没有 dnd-kit。 */
export type DeviceRowDragBinding = {
  setNodeRef?: (node: HTMLElement | null) => void;
  handle?: {
    ref?: (node: HTMLElement | null) => void;
    attributes?: React.HTMLAttributes<HTMLElement>;
    listeners?: React.DOMAttributes<HTMLElement>;
  };
  style?: React.CSSProperties;
  isDragging?: boolean;
};
