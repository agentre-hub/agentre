/**
 * 共享「应用」页的领域契约（前端视图模型与宿主端口）。
 *
 * 词表对齐跨端同步/设备协议：字段采用前端 camelCase，蛇形/驼峰映射留在各自宿主适配层。
 * 本包零宿主耦合，所有读写与跨设备操作均经 `AppsPort` 异步注入。
 */

import type {
  PluginConfigFieldSpec,
  PluginDeviceOption,
} from "../plugins/types";
import type { SlotId } from "../tool-window";

export type AppKind = "program" | "web";

export type AppRuntimeState = "running" | "starting" | "stopped" | "failed";

export type AppEffectiveStatus = AppRuntimeState | "offline";

export type AppSourceKind =
  | "market"
  | "directory"
  | "agent"
  | "git"
  | "index"
  | "file";

export type AppControlAction = "start" | "stop" | "restart" | "retry";

export type AppShareExpiry = "1d" | "7d" | "30d" | "never";

export type AppShareUnavailableReason =
  | "not_logged_in"
  | "domain_not_configured";

export interface AppOriginView {
  type: AppSourceKind;
  /** 是否由市场托管安装；托管应用不提供「让 agent 修改」，且删除时会清理托管文件。 */
  managed?: boolean;
  /** 登记自用户本机目录的路径；删除应用时不删除该目录。 */
  directory?: string;
  url?: string;
  ref?: string;
  commit?: string;
  sourceName?: string;
  originConversationId?: string;
}

export interface AppAgentOption {
  syncId: string;
  name: string;
  avatarColor?: string;
  avatarDataUrl?: string;
  iconKey?: string;
}

export interface AppAgentAccessView {
  enabled: boolean;
  agentSyncIds: string[];
  /** 应用发起了尚未处理的使用 agent 请求。 */
  pending?: boolean;
  /** 所在设备未登录账号（如未登录的 agentred 无 agent 数据），不能开启授权。 */
  deviceUnauthenticated?: boolean;
}

export interface AppStartedSessionView {
  conversationId: string;
  title: string;
  agentName?: string;
  agentSyncId?: string;
  state?: "running" | "waiting" | "done" | "failed" | "stopped";
  updatedAt?: number;
}

export interface AppShareView {
  enabled: boolean;
  /** 固定分享地址（关闭后再次打开沿用原地址）。 */
  url?: string;
  hasPassword: boolean;
  expiry: AppShareExpiry;
  expiresAt?: number;
  openCount: number;
  /** 网页应用：内容更新后与已分享副本不一致。 */
  contentOutdated?: boolean;
  /** 无法分享的原因（未登录或 server 未配置应用域名）。 */
  unavailableReason?: AppShareUnavailableReason;
}

/**
 * 应用可以声明的浏览器权限；取值就是内嵌框 `allow` 属性里的名字。宿主拼 `allow` 时只放行
 * 这里列出的。
 */
export const APP_PANEL_PERMISSIONS = [
  "clipboard-read",
  "clipboard-write",
  "fullscreen",
] as const;

export type AppPanelPermission = (typeof APP_PANEL_PERMISSIONS)[number];

/** 应用放到对话右侧时的样子，来自清单的 `panel`；没写的项已填上默认值。 */
export interface AppPanelView {
  defaultSlot: SlotId;
  /** 默认是否跟随会话所在设备；对网页应用没有意义。 */
  follow: boolean;
  /** 缺省 = 不给额外权限。 */
  permissions?: AppPanelPermission[];
}

export interface AppView {
  id: string;
  name: string;
  description?: string;
  icon?: string;
  version?: string;
  kind: AppKind;
  state: AppRuntimeState;
  reason?: string;
  reasonCode?: string;
  /** 10 分钟内意外退出 4 次后宿主停止自动重启。 */
  crashLoopStopped?: boolean;
  deviceFingerprint?: string;
  deviceName?: string;
  deviceOnline?: boolean;
  deviceNeedsUpgrade?: boolean;
  source: AppOriginView;
  autostart?: boolean;
  entry?: string;
  /** 网页应用单文件 HTML（≤ 1 MiB）。 */
  html?: string;
  /** 清单配置项与密钥定义（与插件共用同一套声明结构）。 */
  configFields?: PluginConfigFieldSpec[];
  /** 仅含非密钥配置项，绝不包含 secret 值。 */
  config?: Record<string, string>;
  /** 所在设备上已保存的密钥键名列表。 */
  secretsSet?: string[];
  /** 缺失的必填配置键名。 */
  missingConfig?: string[];
  permissions?: string[];
  /** 清单声明应用会使用 agent。 */
  usesAgents?: boolean;
  /** 清单声明应用区分访客与本人。 */
  visitorAware?: boolean;
  panel?: AppPanelView;
  /** false = 应用不能分享，分享入口与「已分享」标记都不显示。 */
  shareable?: boolean;
  agentAccess?: AppAgentAccessView;
  share?: AppShareView;
  sessions?: AppStartedSessionView[];
  updatedAt?: number;
}

export interface AppUpdateInput {
  autostart?: boolean;
  config?: Record<string, string>;
  agentAccess?: {
    enabled: boolean;
    agentSyncIds: string[];
  };
}

export interface AppShareUpdateInput {
  enabled: boolean;
  /** 仅修改密码时传：空串清除密码，undefined 保持原密码不变。 */
  password?: string;
  expiry?: AppShareExpiry;
  visitorRiskAcknowledged?: boolean;
}

export interface AppRegisterDirectoryInput {
  path: string;
  deviceFingerprint?: string;
}

export interface AppsPort {
  listApps(): Promise<AppView[]>;
  getApp?(id: string): Promise<AppView | null>;
  listDevices(): Promise<PluginDeviceOption[]>;
  listAgents(): Promise<AppAgentOption[]>;

  controlApp(id: string, action: AppControlAction): Promise<AppView>;
  deleteApp(id: string): Promise<void>;
  updateApp(id: string, patch: AppUpdateInput): Promise<AppView>;
  setAppSecrets(
    id: string,
    input: { secrets: Record<string, string> },
  ): Promise<void>;
  getAppLog(id: string): Promise<string>;
  answerAgentAccess(
    id: string,
    input: { allow: boolean; agentSyncIds: string[] },
  ): Promise<AppView>;
  listAppSessions?(id: string): Promise<AppStartedSessionView[]>;

  getAppShare?(id: string): Promise<AppShareView>;
  updateAppShare(id: string, input: AppShareUpdateInput): Promise<AppShareView>;
  rotateAppShare(id: string): Promise<AppShareView>;
  refreshWebAppShare?(id: string): Promise<AppShareView>;

  /** 缺省时隐藏「登记本地目录」入口（如网页控制台无本机目录）。 */
  registerDirectoryApp?(input: AppRegisterDirectoryInput): Promise<AppView>;
  pickDirectory?: () => Promise<string | null>;

  openMarket?: () => void;
  createWithAgent?: () => void;
  editWithAgent?: (app: AppView) => void;
  openSession?: (conversationId: string) => void;
  fillComposerFromApp?: (input: {
    appId: string;
    appName: string;
    text: string;
  }) => void;
  openExternalUrl?: (url: string) => void;
}

/** 推导出应用当前的展示状态：网页应用恒为 running，程序应用先看设备在线状态。 */
export function effectiveAppStatus(app: AppView): AppEffectiveStatus {
  if (app.kind === "web") return "running";
  if (app.deviceOnline === false) return "offline";
  return app.state;
}

/** 是否登记自用户本地目录（删除时不删除该目录）。 */
export function isDirectoryApp(app: AppView): boolean {
  if (app.kind !== "program") return false;
  if (app.source.managed) return false;
  return app.source.type === "directory" || Boolean(app.source.directory);
}

/** 是否由市场安装托管（不提供「让 agent 修改」，因更新会覆盖改动）。 */
export function isMarketManagedApp(app: AppView): boolean {
  return (
    app.source.managed === true ||
    app.source.type === "market" ||
    app.source.type === "index"
  );
}

/** 是否因 10 分钟内多次意外退出而停止自动重启。 */
export function isCrashLoopStopped(app: AppView): boolean {
  if (app.crashLoopStopped) return true;
  return (app.reasonCode ?? "").trim().toLowerCase() === "crash_loop";
}

/**
 * 判断分享链接是否已过期（`expiresAt` 统一采用 unix 毫秒）。
 * 未开启、有效期为 `never` 或缺少到期时间时视为未过期。
 */
export function isShareExpired(
  share?: AppShareView | null,
  now: number = Date.now(),
): boolean {
  if (!share || !share.enabled) return false;
  if (share.expiry === "never") return false;
  if (
    typeof share.expiresAt !== "number" ||
    !Number.isFinite(share.expiresAt) ||
    share.expiresAt <= 0
  ) {
    return false;
  }
  return share.expiresAt <= now;
}

/**
 * 未声明区分访客且会使用 agent 的程序应用，开启分享前必须由用户勾选确认风险。
 */
export function requiresShareVisitorAck(app: AppView): boolean {
  if (app.kind !== "program") return false;
  if (app.visitorAware) return false;
  return Boolean(app.usesAgents || app.agentAccess?.enabled);
}

/** 程序应用在等用户答复「能不能用 Agent」，而且此刻答得了（设备在线、已登录）。 */
export function awaitsAgentAccess(app: AppView): boolean {
  return (
    app.kind === "program" &&
    app.deviceOnline !== false &&
    Boolean(app.agentAccess?.pending) &&
    !app.agentAccess?.deviceUnauthenticated
  );
}

/**
 * 按桌面端同一规则把设备上报/RPC 返回的 `source` 字符串解析为 `AppOriginView`：
 * - 空串或 `"directory"` → 本地目录（非托管）
 * - `"agent"` → agent 创建（非托管）
 * - `http://` 或 `https://` 链接 → 市场托管并附带仓库链接
 * - 其他非空值 → 市场托管（不附带链接）
 */
export function appOriginFromDevice(source: string | undefined): AppOriginView {
  const trimmed = (source ?? "").trim();
  if (!trimmed || trimmed === "directory") {
    return { type: "directory", managed: false };
  }
  if (trimmed === "agent") {
    return { type: "agent", managed: false };
  }
  if (/^https?:\/\//i.test(trimmed)) {
    return { type: "market", managed: true, url: trimmed };
  }
  return { type: "market", managed: true };
}
