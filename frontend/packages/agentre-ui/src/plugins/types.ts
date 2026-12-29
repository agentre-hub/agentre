/**
 * 插件页与市场视图共用的领域契约（前端视图模型与宿主端口）。
 *
 * 词表对齐跨端同步/设备协议：字段采用前端 camelCase，蛇形/驼峰映射留在各自宿主适配层。
 * 本包零宿主耦合，所有读写均经 `PluginsPort` 异步注入。
 */

import type { AppView } from "../apps/types";

export type PluginToolMode = "allow" | "ask" | "off";

export type PluginDeviceStatus =
  | "ready"
  | "needs_config"
  | "needs_login"
  | "missing_runtime"
  | "failed"
  | "stopped"
  | "offline";

export type PluginPlacementMode = "session" | "device";

export type PluginEventKind =
  | "turn.ended"
  | "session.waiting"
  | "session.failed"
  | "app.stopped";

export type PluginCallbackCapability = "reply" | "approve" | "create";

export type PluginSourceType =
  | "remote"
  | "command"
  | "git"
  | "index"
  | "directory";

export type PluginConfigFieldType = "string" | "number" | "boolean" | "select";

export type PluginBindState = "waiting" | "claimed" | "confirmed" | "expired";

export type MarketItemKind = "plugin" | "app";

export interface PluginConfigHeaderSpec {
  name: string;
  prefix?: string;
}

export interface PluginConfigFieldSpec {
  key: string;
  title: string;
  description?: string;
  type: PluginConfigFieldType;
  options?: string[];
  secret?: boolean;
  required?: boolean;
  default?: string;
  header?: PluginConfigHeaderSpec;
}

export interface PluginServerSummary {
  name: string;
  type: "stdio" | "http";
  command?: string;
  args?: string[];
  url?: string;
}

export interface PluginUIClaimView {
  placement: string;
  name: string;
}

export interface PluginManifestUIView {
  api: number;
  supported: boolean;
  claims?: PluginUIClaimView[];
  actions?: string[];
  domains?: string[];
  unsupportedPlacements?: string[];
}

/** 由插件 `name` 显示的几项内容。 */
export interface PluginTakeoverView {
  syncId: string;
  name: string;
  claims: PluginUIClaimView[];
  /** 它装自这台设备上的目录，因此在这台设备上总是优先于让出内容的那个插件。 */
  localOnly?: boolean;
}

export interface PluginManifestView {
  displayName?: string;
  icon?: string;
  publisher?: string;
  categories?: string[];
  placement?: PluginPlacementMode;
  permissions?: string[];
  domains?: string[];
  config?: PluginConfigFieldSpec[];
  events?: PluginEventKind[];
  eventBody?: boolean;
  callbacks?: PluginCallbackCapability[];
  servers?: PluginServerSummary[];
  skills?: string[];
  oauth?: boolean;
  homepage?: string;
  botHandle?: string;
  ui?: PluginManifestUIView;
}

export interface PluginOriginView {
  type: PluginSourceType;
  url?: string;
  ref?: string;
  commit?: string;
  path?: string;
  archive?: string;
  sha256?: string;
  sourceSyncId?: string;
  sourceName?: string;
  localOnly?: boolean;
  official?: boolean;
}

export interface PluginToolView {
  name: string;
  title?: string;
  description?: string;
  readOnly?: boolean;
  hidden?: boolean;
}

export interface PluginDeviceStateView {
  fingerprint: string;
  name: string;
  kind?: string;
  online: boolean;
  state: PluginDeviceStatus;
  reason?: string;
  reasonCode?: string;
  missingConfig?: string[];
  missingCommand?: string;
  secretsSet?: string[];
  account?: string;
  version?: string;
  tools?: PluginToolView[];
  needsUpgrade?: boolean;
}

export interface PluginBoundPersonView {
  externalId: string;
  name: string;
  boundAt: number;
}

export interface PluginLinkView {
  events: Partial<Record<PluginEventKind, boolean>>;
  includeBody: boolean;
  can: {
    reply: boolean;
    approve: boolean;
    create: boolean;
  };
  createAgentSyncIds: string[];
  defaultAgentSyncId?: string;
  people: PluginBoundPersonView[];
}

export interface PluginPlacementView {
  mode: PluginPlacementMode;
  deviceFingerprint?: string;
}

export interface PluginUpdateDiffChange {
  kind:
    | "permission"
    | "tool"
    | "command"
    | "url"
    | "callback"
    | "domain"
    | "claim"
    | "action";
  action: "added" | "removed" | "changed";
  label: string;
  detail?: string;
}

export interface PluginUpdateAvailableView {
  version: string;
  commit?: string;
  changes: PluginUpdateDiffChange[];
  /** 更新后改由这个插件显示、现在由别的插件显示的内容。 */
  takeovers?: PluginTakeoverView[];
}

export interface PluginView {
  syncId: string;
  key: string;
  name: string;
  version: string;
  description?: string;
  icon?: string;
  enabled: boolean;
  localOnly?: boolean;
  /** 账号服务器装不了它、因而只在这台设备上使用的原因（`PluginErrorCode`）。 */
  deviceOnlyReason?: string;
  /** 它启用着，但此刻由别的插件显示的内容。 */
  shownByOthers?: PluginTakeoverView[];
  source: PluginOriginView;
  manifest: PluginManifestView;
  /** 仅含非密钥配置项，绝不包含 secret 值。 */
  config: Record<string, string>;
  placement: PluginPlacementView;
  toolModes: Record<string, PluginToolMode>;
  agentSyncIds: string[];
  autoGrant?: boolean;
  excludedAgentSyncIds?: string[];
  link?: PluginLinkView;
  devices: PluginDeviceStateView[];
  updateAvailable?: PluginUpdateAvailableView;
  updatedAt?: number;
}

export interface PluginDeviceOption {
  fingerprint: string;
  name: string;
  kind?: string;
  online: boolean;
  isCurrent?: boolean;
  needsUpgrade?: boolean;
}

export interface PluginAgentOption {
  syncId: string;
  name: string;
  avatarColor?: string;
  avatarDataUrl?: string;
  iconKey?: string;
  backendSupported: boolean;
  backendName?: string;
}

export interface MarketSourceView {
  syncId: string;
  name: string;
  url: string;
  ref?: string;
  official?: boolean;
  error?: string;
  errorCode?: string;
  fetchedAt?: number;
  stale?: boolean;
}

export interface MarketCatalogItemView {
  id: string;
  kind: MarketItemKind;
  key: string;
  name: string;
  version: string;
  description: string;
  icon?: string;
  publisher?: string;
  categories: string[];
  sourceSyncId: string;
  sourceName: string;
  official: boolean;
  homepage?: string;
  runsSummary?: string;
  runsSubprocess?: boolean;
  usesAgents?: boolean;
  needsConfigSummary?: string;
  permissions: string[];
  domains?: string[];
  callbacks?: PluginCallbackCapability[];
  events?: PluginEventKind[];
  tools?: PluginToolView[];
  placementRequired?: PluginPlacementMode;
  appKind?: "program" | "web";
  installedSyncId?: string;
  installedVersion?: string;
  updateAvailable?: PluginUpdateAvailableView;
  ui?: PluginManifestUIView;
  /** 装好后改由这个插件显示、现在由别的插件显示的内容。 */
  takeovers?: PluginTakeoverView[];
  sourceSpec: PluginOriginView;
}

export interface MarketCatalogResult {
  items: MarketCatalogItemView[];
  fetchedAt?: number;
  stale?: boolean;
  error?: string;
  errorCode?: string;
  offlineOnly?: boolean;
}

export type AddPluginInput =
  | {
      type: "remote";
      name: string;
      url: string;
      headers?: Record<string, string>;
    }
  | {
      type: "command";
      name: string;
      command: string;
      env?: Record<string, string>;
    }
  | {
      type: "git";
      url: string;
      ref?: string;
      /** 预览时看到的提交；给出时安装的就是它。 */
      commit?: string;
      path?: string;
      placement?: PluginPlacementView;
    }
  | {
      type: "directory";
      path: string;
      placement?: PluginPlacementView;
    };

export interface PluginInspectPreview {
  key: string;
  name: string;
  version: string;
  commit?: string;
  description?: string;
  publisher?: string;
  official?: boolean;
  runsSummary?: string;
  runsSubprocess?: boolean;
  needsConfig: string[];
  permissions: string[];
  domains?: string[];
  callbacks?: PluginCallbackCapability[];
  events?: PluginEventKind[];
  placementRequired?: PluginPlacementMode;
  ui?: PluginManifestUIView;
  /** 装好后改由这个插件显示、现在由别的插件显示的内容。 */
  takeovers?: PluginTakeoverView[];
  source: PluginOriginView;
}

export interface PluginBindStartResult {
  code: string;
  expiresAt: number;
  botHandle?: string;
}

export interface PluginBindStatusResult {
  state: PluginBindState;
  externalId?: string;
  name?: string;
}

export interface PluginOAuthStartResult {
  authorizeUrl?: string;
  state?: string;
  expiresAt?: number;
}

export interface PluginInstallMarketInput {
  item: MarketCatalogItemView;
  deviceFingerprint?: string;
}

export interface PluginPatchInput {
  enabled?: boolean;
  config?: Record<string, string>;
  placement?: PluginPlacementView;
  toolModes?: Record<string, PluginToolMode>;
  agentSyncIds?: string[];
  autoGrant?: boolean;
  excludedAgentSyncIds?: string[];
  link?: PluginLinkView;
}

export interface PluginsPort {
  listPlugins(): Promise<PluginView[]>;
  getPlugin(syncId: string): Promise<PluginView | null>;
  listDevices(): Promise<PluginDeviceOption[]>;
  listAgents(): Promise<PluginAgentOption[]>;

  inspectPluginSource?(
    input: Extract<AddPluginInput, { type: "git" | "directory" }>,
  ): Promise<PluginInspectPreview>;
  addPlugin(input: AddPluginInput): Promise<PluginView>;
  installFromMarket(
    input: PluginInstallMarketInput,
  ): Promise<{ syncId?: string; appId?: string }>;
  /**
   * 已经装着的应用，市场据此认出装过的条目。给了设备就只问那一台，要它此刻的实情，
   * 联系不上时抛 `device_offline`。
   */
  listInstalledApps?(deviceFingerprint?: string): Promise<AppView[]>;
  updatePlugin(syncId: string): Promise<PluginView>;
  uninstallPlugin(syncId: string): Promise<void>;
  /** 再请账号服务器安装一次只在这台设备上的插件；缺省时不提供重试。返回的 syncId 可能是账号里那一份的。 */
  retryAccountInstall?(syncId: string): Promise<PluginView>;

  patchPlugin(syncId: string, patch: PluginPatchInput): Promise<PluginView>;
  setSecrets(
    syncId: string,
    input: { secrets: Record<string, string>; deviceFingerprints: string[] },
  ): Promise<void>;
  startOAuth(
    syncId: string,
    deviceFingerprint: string,
  ): Promise<PluginOAuthStartResult | void>;
  logoutOAuth?(syncId: string, deviceFingerprint: string): Promise<void>;
  retryDevice(syncId: string, deviceFingerprint: string): Promise<void>;
  getDeviceLog(syncId: string, deviceFingerprint: string): Promise<string>;

  startBind(syncId: string): Promise<PluginBindStartResult>;
  pollBindStatus(
    syncId: string,
    code: string,
    options?: { confirm?: boolean; cancel?: boolean },
  ): Promise<PluginBindStatusResult>;
  unbindPerson(syncId: string, externalId: string): Promise<void>;

  listSources(): Promise<MarketSourceView[]>;
  addSource(input: {
    name?: string;
    url: string;
    ref?: string;
  }): Promise<MarketSourceView>;
  removeSource(syncId: string): Promise<void>;
  getCatalog(options?: { refresh?: boolean }): Promise<MarketCatalogResult>;
  getCatalogItem?(id: string): Promise<MarketCatalogItemView | null>;

  /** 缺省时隐藏「本地目录」添加入口（网页控制台无本机目录）。 */
  pickDirectory?: () => Promise<string | null>;
  openApp?: (appId: string) => void;
  openExternalUrl?: (url: string) => void;
}

/** 供视图路由控制的选中目标：`"market"` 为市场，其余非空串为插件 syncId，`null` 表示列表态。 */
export type PluginsSelection = "market" | string | null;

/** 事件或回调类插件必须固定在一台设备，不允许「跟随会话所在设备」。 */
export function requiresDevicePlacement(manifest: PluginManifestView): boolean {
  return (
    manifest.placement === "device" ||
    Boolean(manifest.events && manifest.events.length > 0) ||
    Boolean(manifest.callbacks && manifest.callbacks.length > 0)
  );
}

/** 是否显示「通知与回复」页签。 */
export function hasPluginLinkTab(plugin: PluginView): boolean {
  return Boolean(
    plugin.link ||
    (plugin.manifest.events && plugin.manifest.events.length > 0) ||
    (plugin.manifest.callbacks && plugin.manifest.callbacks.length > 0),
  );
}

/** 只有界面、没有任何设备部分（服务、技能、事件或回调）的插件。 */
export function isUIOnlyPlugin(plugin: PluginView): boolean {
  const m = plugin.manifest;
  if (!m.ui) return false;
  return (
    !(m.servers && m.servers.length > 0) &&
    !(m.skills && m.skills.length > 0) &&
    !(m.events && m.events.length > 0) &&
    !(m.callbacks && m.callbacks.length > 0) &&
    !plugin.link
  );
}

/** 是否显示「工具」页签：有可见工具，或声明了 MCP 服务但还没有任何设备连接成功以发现工具。 */
export function hasPluginToolsTab(plugin: PluginView): boolean {
  const hasVisibleTools = plugin.devices.some((d) =>
    d.tools?.some((tool) => !tool.hidden),
  );
  if (hasVisibleTools) return true;
  if (!(plugin.manifest.servers && plugin.manifest.servers.length > 0)) {
    return false;
  }
  const anyReady = plugin.devices.some((d) => d.online && d.state === "ready");
  return !anyReady;
}

/** 是否显示「授权」页签：纯界面插件不需要按 agent 授权。 */
export function hasPluginGrantsTab(plugin: PluginView): boolean {
  return !isUIOnlyPlugin(plugin);
}

/**
 * 判断插件当前是否授权给指定 agentSyncId（与 Go 侧 syncwire.IsPluginGrantedToAgent 语义一致）。
 * autoGrant=true 时除 excludedAgentSyncIds 外全部可用；否则仅 agentSyncIds 可用。
 */
export function isPluginGrantedToAgent(
  plugin: Pick<
    PluginView,
    "autoGrant" | "agentSyncIds" | "excludedAgentSyncIds"
  >,
  agentSyncId: string,
): boolean {
  if (!agentSyncId) return false;
  if (plugin.autoGrant) {
    return !(plugin.excludedAgentSyncIds ?? []).includes(agentSyncId);
  }
  return (plugin.agentSyncIds ?? []).includes(agentSyncId);
}

/**
 * 计算切换「新建的 agent 自动可用」开关后的授权补丁，确保 existingAgentSyncIds 中
 * 每个现有 agent 的可用状态保持不变。
 */
export function buildAutoGrantTogglePatch(
  plugin: Pick<
    PluginView,
    "autoGrant" | "agentSyncIds" | "excludedAgentSyncIds"
  >,
  nextAutoGrant: boolean,
  existingAgentSyncIds: readonly string[],
): Pick<
  PluginPatchInput,
  "autoGrant" | "agentSyncIds" | "excludedAgentSyncIds"
> {
  const uniqueAgents: string[] = [];
  const seen = new Set<string>();
  for (const id of existingAgentSyncIds) {
    if (!id || seen.has(id)) continue;
    seen.add(id);
    uniqueAgents.push(id);
  }
  if (nextAutoGrant) {
    return {
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: uniqueAgents.filter(
        (id) => !isPluginGrantedToAgent(plugin, id),
      ),
    };
  }
  return {
    autoGrant: false,
    agentSyncIds: uniqueAgents.filter((id) =>
      isPluginGrantedToAgent(plugin, id),
    ),
    excludedAgentSyncIds: [],
  };
}

/**
 * 计算勾选或取消单个 agent 时发往 patchPlugin 的授权补丁：
 * - autoGrant=true：修改 excludedAgentSyncIds；
 * - autoGrant=false：修改 agentSyncIds。
 */
export function buildAgentGrantTogglePatch(
  plugin: Pick<
    PluginView,
    "autoGrant" | "agentSyncIds" | "excludedAgentSyncIds"
  >,
  agentSyncId: string,
  checked: boolean,
): Pick<PluginPatchInput, "agentSyncIds" | "excludedAgentSyncIds"> {
  if (plugin.autoGrant) {
    const currentExcluded = plugin.excludedAgentSyncIds ?? [];
    const nextExcluded = checked
      ? currentExcluded.filter((id) => id !== agentSyncId)
      : Array.from(new Set([...currentExcluded, agentSyncId]));
    return { excludedAgentSyncIds: nextExcluded };
  }
  const currentIds = plugin.agentSyncIds ?? [];
  const nextIds = checked
    ? Array.from(new Set([...currentIds, agentSyncId]))
    : currentIds.filter((id) => id !== agentSyncId);
  return { agentSyncIds: nextIds };
}

/**
 * 插件启用着，却没有任何 Agent 能用它：没授权，或授权的 Agent 后端都不支持插件。
 * 只收发通知、没有工具的插件不需要授权，不算。
 */
export function lacksAgentAccess(
  plugin: PluginView,
  agents: PluginAgentOption[],
): boolean {
  if (!plugin.enabled) return false;
  if (isUIOnlyPlugin(plugin)) return false;
  if (
    hasPluginLinkTab(plugin) &&
    !plugin.devices.some((d) => d.tools?.some((tool) => !tool.hidden))
  ) {
    return false;
  }
  return !agents.some(
    (agent) =>
      agent.backendSupported && isPluginGrantedToAgent(plugin, agent.syncId),
  );
}

/** 判断远程服务类插件（不能运行本地回调）。 */
export function isRemoteOnlyPlugin(plugin: PluginView): boolean {
  if (plugin.source.type === "remote") return true;
  const servers = plugin.manifest.servers;
  if (servers && servers.length > 0) {
    return servers.every((server) => server.type === "http");
  }
  return false;
}
