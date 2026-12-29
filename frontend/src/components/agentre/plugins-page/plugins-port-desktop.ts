/**
 * 桌面端插件页与市场视图的宿主端口适配器（实现 `@agentre-hub/agentre-ui` 的 `PluginsPort`）。
 *
 * - 全部读写经 Wails 绑定（`internal/app/plugin.go`）落到桌面端 `plugin_svc`；
 * - DTO 映射在同一文件内收口：把后端 `reasonCode` / `errorCode` 统一转换成共享包
 *   `PluginErrorCode`（并把启动中的 `stopped + plugin_starting` 规整为 `starting`），
 *   确保用户永不看到裸后端错误码或无意义兜底文案；
 * - 密钥写入按设备拆分上报，部分失败时明确点名失败设备且绝不透出密钥值；
 * - OAuth 登录与外部主页链接统一经桌面端外部浏览器接口 `BrowserOpenURL` 打开；
 * - 本地目录选择复用既有原生目录选择框 `SelectDirectory`。
 */

import {
  decodeProgramAppId,
  type AddPluginInput,
  type AppView,
  type MarketCatalogItemView,
  type MarketCatalogResult,
  type MarketItemKind,
  type MarketSourceView,
  type PluginAgentOption,
  type PluginBindStartResult,
  type PluginBindState,
  type PluginBindStatusResult,
  type PluginCallbackCapability,
  type PluginConfigFieldSpec,
  type PluginConfigFieldType,
  type PluginDeviceOption,
  type PluginDeviceStateView,
  type PluginDeviceStatus,
  type PluginEventKind,
  type PluginInspectPreview,
  type PluginInstallMarketInput,
  type PluginLinkView,
  type PluginManifestUIView,
  type PluginManifestView,
  type PluginOAuthStartResult,
  type PluginOriginView,
  type PluginPatchInput,
  type PluginPlacementMode,
  type PluginPlacementView,
  type PluginServerSummary,
  type PluginSourceType,
  type PluginTakeoverView,
  type PluginToolMode,
  type PluginToolView,
  type PluginUIClaimView,
  type PluginUpdateAvailableView,
  type PluginUpdateDiffChange,
  type PluginView,
  type PluginsPort,
} from "@agentre-hub/agentre-ui";
import { toast } from "sonner";

import i18n from "@/i18n";
import {
  mapAppReasonToErrorCode,
  parseAppErrorReason,
} from "@/lib/app-page-errors";
import {
  DesktopPluginPortError,
  mapPluginReasonToErrorCode,
  toDesktopPluginPortError,
} from "@/lib/plugin-page-errors";

import {
  AddPlugin,
  AddPluginSource,
  GetPlugin,
  GetPluginCatalog,
  GetPluginCatalogItem,
  GetPluginDeviceLog,
  InspectPluginSource,
  InstallFromMarket,
  ListPluginAgents,
  ListPluginDevices,
  ListPluginSources,
  ListPlugins,
  LogoutPluginOAuth,
  PatchPlugin,
  PollPluginBindStatus,
  RemovePluginSource,
  RetryPluginAccountInstall,
  RetryPluginDevice,
  SelectDirectory,
  SetPluginSecrets,
  StartPluginBind,
  StartPluginOAuth,
  UnbindPluginPerson,
  UninstallPlugin,
  UpdatePlugin,
} from "../../../../wailsjs/go/app/App";
import { plugin_svc } from "../../../../wailsjs/go/models";
import { BrowserOpenURL } from "../../../../wailsjs/runtime/runtime";

export interface DesktopPluginsPortOptions {
  /** 全部应用（`createDesktopAppsPort().listApps`）；市场据此认出装过的应用。 */
  listApps?: () => Promise<AppView[]>;
  /** 从市场安装或打开应用后的导航回调。 */
  onOpenApp?: (appId: string) => void;
  /** 可覆盖桌面外部浏览器打开器（单测注入用，默认 Wails `BrowserOpenURL`）。 */
  openExternalUrl?: (url: string) => void;
}

const VALID_TOOL_MODES = new Set<PluginToolMode>(["allow", "ask", "off"]);
const VALID_DEVICE_STATUSES = new Set<PluginDeviceStatus>([
  "ready",
  "needs_config",
  "needs_login",
  "missing_runtime",
  "failed",
  "stopped",
  "offline",
]);
const VALID_SOURCE_TYPES = new Set<PluginSourceType>([
  "remote",
  "command",
  "git",
  "index",
  "directory",
]);
const VALID_CONFIG_FIELD_TYPES = new Set<PluginConfigFieldType>([
  "string",
  "number",
  "boolean",
  "select",
]);
const VALID_EVENT_KINDS = new Set<PluginEventKind>([
  "turn.ended",
  "session.waiting",
  "session.failed",
  "app.stopped",
]);
const VALID_CALLBACKS = new Set<PluginCallbackCapability>([
  "reply",
  "approve",
  "create",
]);
const VALID_BIND_STATES = new Set<PluginBindState>([
  "waiting",
  "claimed",
  "confirmed",
  "expired",
]);
const VALID_DIFF_KINDS = new Set<PluginUpdateDiffChange["kind"]>([
  "permission",
  "tool",
  "command",
  "url",
  "callback",
  "domain",
  "claim",
  "action",
]);
const VALID_DIFF_ACTIONS = new Set<PluginUpdateDiffChange["action"]>([
  "added",
  "removed",
  "changed",
]);

function isSafeHttpUrl(url: string | undefined): url is string {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function asPlacementMode(value: string | undefined): PluginPlacementMode {
  return value === "device" ? "device" : "session";
}

function asSourceType(value: string | undefined): PluginSourceType {
  if (value && VALID_SOURCE_TYPES.has(value as PluginSourceType)) {
    return value as PluginSourceType;
  }
  return "index";
}

function asDeviceStatus(
  value: string | undefined,
  online: boolean,
): PluginDeviceStatus {
  if (!online) return "offline";
  if (value && VALID_DEVICE_STATUSES.has(value as PluginDeviceStatus)) {
    return value as PluginDeviceStatus;
  }
  return "failed";
}

function asEventKinds(
  values: readonly string[] | undefined,
): PluginEventKind[] {
  if (!values?.length) return [];
  return values.filter((v): v is PluginEventKind =>
    VALID_EVENT_KINDS.has(v as PluginEventKind),
  );
}

function asCallbacks(
  values: readonly string[] | undefined,
): PluginCallbackCapability[] {
  if (!values?.length) return [];
  return values.filter((v): v is PluginCallbackCapability =>
    VALID_CALLBACKS.has(v as PluginCallbackCapability),
  );
}

function asBindState(value: string | undefined): PluginBindState {
  if (value && VALID_BIND_STATES.has(value as PluginBindState)) {
    return value as PluginBindState;
  }
  return "waiting";
}

function mapToolDto(raw: plugin_svc.PluginToolView): PluginToolView {
  return {
    name: raw.name,
    title: raw.title || undefined,
    description: raw.description || undefined,
    readOnly: raw.readOnly || undefined,
    hidden: raw.hidden || undefined,
  };
}

function mapOriginDto(
  raw: plugin_svc.PluginOriginView | undefined,
): PluginOriginView {
  return {
    type: asSourceType(raw?.type),
    url: raw?.url || undefined,
    ref: raw?.ref || undefined,
    commit: raw?.commit || undefined,
    path: raw?.path || undefined,
    archive: raw?.archive || undefined,
    sha256: raw?.sha256 || undefined,
    sourceSyncId: raw?.sourceSyncId || undefined,
    sourceName: raw?.sourceName || undefined,
    localOnly: raw?.localOnly || undefined,
    official: raw?.official || undefined,
  };
}

function mapConfigFieldDto(
  raw: plugin_svc.PluginConfigFieldSpec,
): PluginConfigFieldSpec {
  const fieldType: PluginConfigFieldType = VALID_CONFIG_FIELD_TYPES.has(
    raw.type as PluginConfigFieldType,
  )
    ? (raw.type as PluginConfigFieldType)
    : "string";
  return {
    key: raw.key,
    title: raw.title || raw.key,
    description: raw.description || undefined,
    type: fieldType,
    options: raw.options?.length ? [...raw.options] : undefined,
    secret: raw.secret || undefined,
    required: raw.required || undefined,
    default: raw.default || undefined,
    header: raw.header
      ? {
          name: raw.header.name,
          prefix: raw.header.prefix || undefined,
        }
      : undefined,
  };
}

function mapServerDto(
  raw: plugin_svc.PluginServerSummary,
): PluginServerSummary {
  return {
    name: raw.name,
    type: raw.type === "http" ? "http" : "stdio",
    command: raw.command || undefined,
    args: raw.args?.length ? [...raw.args] : undefined,
    url: raw.url || undefined,
  };
}

function mapUIClaimDto(raw: plugin_svc.PluginUIClaimView): PluginUIClaimView {
  return {
    placement: raw.placement,
    name: raw.name,
  };
}

function mapManifestUIDto(
  raw: plugin_svc.PluginManifestUIView | undefined,
): PluginManifestUIView | undefined {
  if (!raw) return undefined;
  return {
    api: raw.api,
    supported: Boolean(raw.supported),
    claims: raw.claims?.length ? raw.claims.map(mapUIClaimDto) : undefined,
    actions: raw.actions?.length ? [...raw.actions] : undefined,
    domains: raw.domains?.length ? [...raw.domains] : undefined,
    unsupportedPlacements: raw.unsupportedPlacements?.length
      ? [...raw.unsupportedPlacements]
      : undefined,
  };
}

function mapTakeoversDto(
  raw: readonly plugin_svc.PluginTakeoverView[] | undefined,
): PluginTakeoverView[] | undefined {
  if (!raw?.length) return undefined;
  return raw.map((other) => ({
    syncId: other.syncId,
    name: other.name,
    claims: (other.claims ?? []).map(mapUIClaimDto),
    localOnly: other.localOnly || undefined,
  }));
}

function mapManifestDto(
  raw: plugin_svc.PluginManifestView | undefined,
): PluginManifestView {
  if (!raw) return {};
  const events = asEventKinds(raw.events);
  const callbacks = asCallbacks(raw.callbacks);
  return {
    displayName: raw.displayName || undefined,
    icon: raw.icon || undefined,
    publisher: raw.publisher || undefined,
    categories: raw.categories?.length ? [...raw.categories] : undefined,
    placement:
      raw.placement === "device" || raw.placement === "session"
        ? raw.placement
        : undefined,
    permissions: raw.permissions?.length ? [...raw.permissions] : undefined,
    domains: raw.domains?.length ? [...raw.domains] : undefined,
    config: raw.config?.length ? raw.config.map(mapConfigFieldDto) : undefined,
    events: events.length ? events : undefined,
    eventBody: raw.eventBody || undefined,
    callbacks: callbacks.length ? callbacks : undefined,
    servers: raw.servers?.length ? raw.servers.map(mapServerDto) : undefined,
    skills: raw.skills?.length ? [...raw.skills] : undefined,
    oauth: raw.oauth || undefined,
    homepage: raw.homepage || undefined,
    botHandle: raw.botHandle || undefined,
    ui: mapManifestUIDto(raw.ui),
  };
}

function mapUpdateDiffChangeDto(
  raw: plugin_svc.PluginUpdateDiffChange,
): PluginUpdateDiffChange {
  const kind: PluginUpdateDiffChange["kind"] = VALID_DIFF_KINDS.has(
    raw.kind as PluginUpdateDiffChange["kind"],
  )
    ? (raw.kind as PluginUpdateDiffChange["kind"])
    : "permission";
  const action: PluginUpdateDiffChange["action"] = VALID_DIFF_ACTIONS.has(
    raw.action as PluginUpdateDiffChange["action"],
  )
    ? (raw.action as PluginUpdateDiffChange["action"])
    : "changed";
  return {
    kind,
    action,
    label: raw.label,
    detail: raw.detail || undefined,
  };
}

function mapUpdateAvailableDto(
  raw: plugin_svc.PluginUpdateAvailableView | undefined,
): PluginUpdateAvailableView | undefined {
  if (!raw) return undefined;
  return {
    version: raw.version,
    commit: raw.commit || undefined,
    changes: (raw.changes ?? []).map(mapUpdateDiffChangeDto),
    takeovers: mapTakeoversDto(raw.takeovers),
  };
}

function normalizeDeviceReasonCode(
  state: PluginDeviceStatus,
  reasonCode: string | undefined,
  reason: string | undefined,
): string | undefined {
  const trimmedCode = reasonCode?.trim().toLowerCase() ?? "";
  // 共享包 `isDeviceStarting` 约定 state="stopped" 且 reasonCode="starting"；
  // 后端在启动期间上报 `plugin_starting`，在此边界规整。
  if (
    state === "stopped" &&
    (trimmedCode === "plugin_starting" ||
      trimmedCode === "starting" ||
      reason?.trim().toLowerCase() === "starting")
  ) {
    return "starting";
  }
  if (!trimmedCode) return undefined;
  return mapPluginReasonToErrorCode(trimmedCode, reason);
}

function mapDeviceStateDto(
  raw: plugin_svc.PluginDeviceStateView,
): PluginDeviceStateView {
  const online = Boolean(raw.online);
  const state = asDeviceStatus(raw.state, online);
  return {
    fingerprint: raw.fingerprint,
    name: raw.name,
    kind: raw.kind || undefined,
    online,
    state,
    reason: raw.reason || undefined,
    reasonCode: normalizeDeviceReasonCode(state, raw.reasonCode, raw.reason),
    missingConfig: raw.missingConfig?.length
      ? [...raw.missingConfig]
      : undefined,
    missingCommand: raw.missingCommand || undefined,
    secretsSet: raw.secretsSet?.length ? [...raw.secretsSet] : undefined,
    account: raw.account || undefined,
    version: raw.version || undefined,
    tools: raw.tools?.length ? raw.tools.map(mapToolDto) : undefined,
    needsUpgrade: raw.needsUpgrade || undefined,
  };
}

function mapLinkDto(
  raw: plugin_svc.PluginLinkView | undefined,
): PluginLinkView | undefined {
  if (!raw) return undefined;
  const events: Partial<Record<PluginEventKind, boolean>> = {};
  for (const [k, v] of Object.entries(raw.events ?? {})) {
    if (VALID_EVENT_KINDS.has(k as PluginEventKind)) {
      events[k as PluginEventKind] = Boolean(v);
    }
  }
  return {
    events,
    includeBody: Boolean(raw.includeBody),
    can: {
      reply: Boolean(raw.can?.reply),
      approve: Boolean(raw.can?.approve),
      create: Boolean(raw.can?.create),
    },
    createAgentSyncIds: [...(raw.createAgentSyncIds ?? [])],
    defaultAgentSyncId: raw.defaultAgentSyncId || undefined,
    people: (raw.people ?? []).map((p) => ({
      externalId: p.externalId,
      name: p.name,
      boundAt: p.boundAt,
    })),
  };
}

function mapToolModesDto(
  raw: Record<string, string> | undefined,
): Record<string, PluginToolMode> {
  const out: Record<string, PluginToolMode> = {};
  for (const [k, v] of Object.entries(raw ?? {})) {
    out[k] = VALID_TOOL_MODES.has(v as PluginToolMode)
      ? (v as PluginToolMode)
      : "ask";
  }
  return out;
}

export function mapPluginViewDto(raw: plugin_svc.PluginView): PluginView {
  const placement: PluginPlacementView = {
    mode: asPlacementMode(raw.placement?.mode),
    deviceFingerprint: raw.placement?.deviceFingerprint || undefined,
  };
  return {
    syncId: raw.syncId,
    key: raw.key,
    name: raw.name,
    version: raw.version,
    description: raw.description || undefined,
    icon: raw.icon || undefined,
    enabled: Boolean(raw.enabled),
    localOnly: raw.localOnly || undefined,
    deviceOnlyReason: raw.deviceOnlyReason
      ? mapPluginReasonToErrorCode(raw.deviceOnlyReason)
      : undefined,
    shownByOthers: mapTakeoversDto(raw.shownByOthers),
    source: mapOriginDto(raw.source),
    manifest: mapManifestDto(raw.manifest),
    config: { ...(raw.config ?? {}) },
    placement,
    toolModes: mapToolModesDto(raw.toolModes),
    agentSyncIds: [...(raw.agentSyncIds ?? [])],
    autoGrant: Boolean(raw.autoGrant),
    excludedAgentSyncIds: [...(raw.excludedAgentSyncIds ?? [])],
    link: mapLinkDto(raw.link),
    devices: (raw.devices ?? []).map(mapDeviceStateDto),
    updateAvailable: mapUpdateAvailableDto(raw.updateAvailable),
    updatedAt: raw.updatedAt || undefined,
  };
}

export function mapDeviceOptionDto(
  raw: plugin_svc.PluginDeviceOption,
): PluginDeviceOption {
  return {
    fingerprint: raw.fingerprint,
    name: raw.name,
    kind: raw.kind || undefined,
    online: Boolean(raw.online),
    isCurrent: raw.isCurrent || undefined,
    needsUpgrade: raw.needsUpgrade || undefined,
  };
}

export function mapAgentOptionDto(
  raw: plugin_svc.PluginAgentOption,
): PluginAgentOption {
  return {
    syncId: raw.syncId,
    name: raw.name,
    avatarColor: raw.avatarColor || undefined,
    avatarDataUrl: raw.avatarDataUrl || undefined,
    iconKey: raw.iconKey || undefined,
    backendSupported: Boolean(raw.backendSupported),
    backendName: raw.backendName || undefined,
  };
}

export function mapMarketSourceDto(
  raw: plugin_svc.MarketSourceView,
): MarketSourceView {
  return {
    syncId: raw.syncId,
    name: raw.name,
    url: raw.url,
    ref: raw.ref || undefined,
    official: raw.official || undefined,
    error: raw.error || undefined,
    errorCode: raw.errorCode
      ? mapPluginReasonToErrorCode(raw.errorCode, raw.error)
      : undefined,
    fetchedAt: raw.fetchedAt || undefined,
    stale: raw.stale || undefined,
  };
}

export function mapMarketCatalogItemDto(
  raw: plugin_svc.MarketCatalogItemView,
): MarketCatalogItemView {
  const kind: MarketItemKind = raw.kind === "app" ? "app" : "plugin";
  const callbacks = asCallbacks(raw.callbacks);
  const events = asEventKinds(raw.events);
  return {
    id: raw.id,
    kind,
    key: raw.key,
    name: raw.name,
    version: raw.version,
    description: raw.description ?? "",
    icon: raw.icon || undefined,
    publisher: raw.publisher || undefined,
    categories: [...(raw.categories ?? [])],
    sourceSyncId: raw.sourceSyncId,
    sourceName: raw.sourceName,
    official: Boolean(raw.official),
    homepage: raw.homepage || undefined,
    runsSummary: raw.runsSummary || undefined,
    runsSubprocess: raw.runsSubprocess || undefined,
    usesAgents: raw.usesAgents || undefined,
    needsConfigSummary: raw.needsConfigSummary || undefined,
    permissions: [...(raw.permissions ?? [])],
    domains: raw.domains?.length ? [...raw.domains] : undefined,
    callbacks: callbacks.length ? callbacks : undefined,
    events: events.length ? events : undefined,
    tools: raw.tools?.length ? raw.tools.map(mapToolDto) : undefined,
    placementRequired:
      raw.placementRequired === "device" || raw.placementRequired === "session"
        ? raw.placementRequired
        : undefined,
    appKind:
      raw.appKind === "program" || raw.appKind === "web"
        ? raw.appKind
        : undefined,
    installedSyncId: raw.installedSyncId || undefined,
    installedVersion: raw.installedVersion || undefined,
    updateAvailable: mapUpdateAvailableDto(raw.updateAvailable),
    ui: mapManifestUIDto(raw.ui),
    takeovers: mapTakeoversDto(raw.takeovers),
    sourceSpec: mapOriginDto(raw.sourceSpec),
  };
}

export function mapMarketCatalogResultDto(
  raw: plugin_svc.MarketCatalogResult | null | undefined,
): MarketCatalogResult {
  if (!raw) return { items: [] };
  return {
    items: (raw.items ?? []).map(mapMarketCatalogItemDto),
    fetchedAt: raw.fetchedAt || undefined,
    stale: raw.stale || undefined,
    error: raw.error || undefined,
    errorCode: raw.errorCode
      ? mapPluginReasonToErrorCode(raw.errorCode, raw.error)
      : undefined,
    offlineOnly: raw.offlineOnly || undefined,
  };
}

export function mapInspectPreviewDto(
  raw: plugin_svc.PluginInspectPreview,
): PluginInspectPreview {
  const callbacks = asCallbacks(raw.callbacks);
  const events = asEventKinds(raw.events);
  return {
    key: raw.key,
    name: raw.name,
    version: raw.version,
    commit: raw.commit || undefined,
    description: raw.description || undefined,
    publisher: raw.publisher || undefined,
    official: raw.official || undefined,
    runsSummary: raw.runsSummary || undefined,
    runsSubprocess: raw.runsSubprocess || undefined,
    needsConfig: [...(raw.needsConfig ?? [])],
    permissions: [...(raw.permissions ?? [])],
    domains: raw.domains?.length ? [...raw.domains] : undefined,
    callbacks: callbacks.length ? callbacks : undefined,
    events: events.length ? events : undefined,
    placementRequired:
      raw.placementRequired === "device" || raw.placementRequired === "session"
        ? raw.placementRequired
        : undefined,
    ui: mapManifestUIDto(raw.ui),
    takeovers: mapTakeoversDto(raw.takeovers),
    source: mapOriginDto(raw.source),
  };
}

/** 应用安装的错误走应用那套原因码；原文去掉桥接前缀后留给「查看详情」。 */
function toAppInstallError(error: unknown): DesktopPluginPortError {
  const reason = parseAppErrorReason(error);
  const raw = error instanceof Error ? error.message : String(error ?? "");
  const message = reason
    ? raw.slice(raw.indexOf(reason) + reason.length).trim()
    : raw;
  return new DesktopPluginPortError(mapAppReasonToErrorCode(reason), message, {
    cause: error,
    reason: reason || undefined,
  });
}

/**
 * 创建桌面端 `PluginsPort` 实例，封装 Wails 绑定调用、DTO 规范化与错误映射。
 */
export function createDesktopPluginsPort(
  options: DesktopPluginsPortOptions = {},
): PluginsPort {
  const confirmTokenBySyncId = new Map<string, string>();
  const deviceNameByFingerprint = new Map<string, string>();

  const rememberPluginMetadata = (raw: plugin_svc.PluginView | null) => {
    if (!raw) return;
    if (raw.updateAvailable?.confirmToken) {
      confirmTokenBySyncId.set(raw.syncId, raw.updateAvailable.confirmToken);
    } else {
      confirmTokenBySyncId.delete(raw.syncId);
    }
    for (const dev of raw.devices ?? []) {
      if (dev.fingerprint && dev.name) {
        deviceNameByFingerprint.set(dev.fingerprint, dev.name);
      }
    }
  };

  const rememberCatalogMetadata = (
    raw: plugin_svc.MarketCatalogItemView | null | undefined,
  ) => {
    if (!raw) return;
    if (raw.installedSyncId && raw.updateAvailable?.confirmToken) {
      confirmTokenBySyncId.set(
        raw.installedSyncId,
        raw.updateAvailable.confirmToken,
      );
    }
  };

  /** 后端交回的是设备上的原始 id；其他设备上的应用要换成列表里那个带设备的 id。 */
  const openableAppId = async (
    appId: string,
    deviceFingerprint?: string,
  ): Promise<string> => {
    if (!deviceFingerprint || !options.listApps) return appId;
    const apps = await options.listApps().catch(() => [] as AppView[]);
    return (
      apps.find(
        (app) =>
          app.deviceFingerprint === deviceFingerprint &&
          (decodeProgramAppId(app.id)?.rawAppId ?? app.id) === appId,
      )?.id ?? appId
    );
  };

  const openExternal = (url: string) => {
    if (!isSafeHttpUrl(url)) return;
    if (options.openExternalUrl) {
      options.openExternalUrl(url);
    } else {
      BrowserOpenURL(url);
    }
  };

  const resolveDeviceNames = async (
    fingerprints: readonly string[],
  ): Promise<Map<string, string>> => {
    const missing = fingerprints.some((fp) => !deviceNameByFingerprint.has(fp));
    if (missing) {
      try {
        const list = await ListPluginDevices();
        for (const dev of list ?? []) {
          if (dev.fingerprint && dev.name) {
            deviceNameByFingerprint.set(dev.fingerprint, dev.name);
          }
        }
      } catch {
        // 拉取设备名失败不影响密钥分发本身，回退展示指纹。
      }
    }
    const out = new Map<string, string>();
    for (const fp of fingerprints) {
      out.set(fp, deviceNameByFingerprint.get(fp) ?? fp);
    }
    return out;
  };

  return {
    async listPlugins(): Promise<PluginView[]> {
      try {
        const rows = await ListPlugins();
        const list = rows ?? [];
        for (const row of list) rememberPluginMetadata(row);
        return list.map(mapPluginViewDto);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async getPlugin(syncId: string): Promise<PluginView | null> {
      try {
        const row = await GetPlugin(syncId);
        if (!row) return null;
        rememberPluginMetadata(row);
        return mapPluginViewDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async listDevices(): Promise<PluginDeviceOption[]> {
      try {
        const rows = await ListPluginDevices();
        const list = (rows ?? []).map(mapDeviceOptionDto);
        for (const dev of list) {
          if (dev.fingerprint && dev.name) {
            deviceNameByFingerprint.set(dev.fingerprint, dev.name);
          }
        }
        return list;
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async listAgents(): Promise<PluginAgentOption[]> {
      try {
        const rows = await ListPluginAgents();
        return (rows ?? []).map(mapAgentOptionDto);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async inspectPluginSource(
      input: Extract<AddPluginInput, { type: "git" | "directory" }>,
    ): Promise<PluginInspectPreview> {
      try {
        const req = plugin_svc.InspectPluginSourceInput.createFrom(
          input.type === "git"
            ? {
                type: "git",
                url: input.url,
                ref: input.ref ?? "",
                path: input.path ?? "",
              }
            : {
                type: "directory",
                path: input.path,
              },
        );
        const res = await InspectPluginSource(req);
        return mapInspectPreviewDto(res);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async addPlugin(input: AddPluginInput): Promise<PluginView> {
      try {
        const req = plugin_svc.AddPluginInput.createFrom(input);
        const row = await AddPlugin(req);
        rememberPluginMetadata(row);
        return mapPluginViewDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async installFromMarket(
      input: PluginInstallMarketInput,
    ): Promise<{ syncId?: string; appId?: string }> {
      try {
        const req = plugin_svc.InstallMarketInput.createFrom({
          item: input.item,
          deviceFingerprint: input.deviceFingerprint ?? "",
        });
        const res = await InstallFromMarket(req);
        return {
          syncId: res?.syncId || undefined,
          appId: res?.appId
            ? await openableAppId(res.appId, input.deviceFingerprint)
            : undefined,
        };
      } catch (err) {
        if (input.item.kind === "app") throw toAppInstallError(err);
        throw toDesktopPluginPortError(err);
      }
    },

    listInstalledApps: options.listApps
      ? async (deviceFingerprint?: string): Promise<AppView[]> => {
          const apps = await options.listApps!();
          if (!deviceFingerprint) return apps;
          const there = apps.filter(
            (app) => app.deviceFingerprint === deviceFingerprint,
          );
          // 离线设备的应用来自它上次的上报，说明不了此刻装没装好。
          if (there.some((app) => app.deviceOnline === false)) {
            throw new DesktopPluginPortError("device_offline");
          }
          return there;
        }
      : undefined,

    async updatePlugin(syncId: string): Promise<PluginView> {
      try {
        const token = confirmTokenBySyncId.get(syncId) ?? "";
        const row = await UpdatePlugin(syncId, token);
        rememberPluginMetadata(row);
        return mapPluginViewDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async uninstallPlugin(syncId: string): Promise<void> {
      try {
        await UninstallPlugin(syncId);
        confirmTokenBySyncId.delete(syncId);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async retryAccountInstall(syncId: string): Promise<PluginView> {
      try {
        const row = await RetryPluginAccountInstall(syncId);
        rememberPluginMetadata(row);
        return mapPluginViewDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async patchPlugin(
      syncId: string,
      patch: PluginPatchInput,
    ): Promise<PluginView> {
      try {
        const req = plugin_svc.PluginPatchInput.createFrom(patch);
        const row = await PatchPlugin(syncId, req);
        rememberPluginMetadata(row);
        return mapPluginViewDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async setSecrets(
      syncId: string,
      input: { secrets: Record<string, string>; deviceFingerprints: string[] },
    ): Promise<void> {
      const targets = Array.from(
        new Set(input.deviceFingerprints.filter(Boolean)),
      );
      if (targets.length === 0) return;

      const nameByFp = await resolveDeviceNames(targets);
      // 按设备逐一分发，确保部分设备失败时能精确点名失败设备且已成功的设备不受回滚。
      const settled = await Promise.all(
        targets.map(async (fp) => {
          try {
            const req = plugin_svc.SetPluginSecretsInput.createFrom({
              secrets: input.secrets,
              deviceFingerprints: [fp],
            });
            await SetPluginSecrets(syncId, req);
            return null;
          } catch (rawErr) {
            return {
              name: nameByFp.get(fp) ?? fp,
              err: toDesktopPluginPortError(rawErr),
            };
          }
        }),
      );
      const failures = settled.filter(
        (item): item is { name: string; err: DesktopPluginPortError } =>
          item !== null,
      );

      if (failures.length === 0) return;

      const failedNames = failures.map((f) => f.name).join(", ");
      const primary = failures[0].err;
      const partial = failures.length < targets.length;

      if (partial) {
        const notice = i18n.t("pluginsPage.secretsPartialFailed", {
          devices: failedNames,
        });
        toast.warning(notice);
        throw new DesktopPluginPortError(primary.code, notice, {
          cause: primary,
          reason: primary.reason,
        });
      }

      const detail = i18n.t("pluginsPage.secretsFailed", {
        devices: failedNames,
      });
      throw new DesktopPluginPortError(primary.code, detail, {
        cause: primary,
        reason: primary.reason,
      });
    },

    async startOAuth(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<PluginOAuthStartResult> {
      try {
        const res = await StartPluginOAuth(syncId, deviceFingerprint);
        const authorizeUrl = res?.authorizeUrl?.trim() || undefined;
        if (authorizeUrl && isSafeHttpUrl(authorizeUrl)) {
          openExternal(authorizeUrl);
        }
        return {
          authorizeUrl,
          state: res?.state || undefined,
          expiresAt: res?.expiresAt || undefined,
        };
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async logoutOAuth(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<void> {
      try {
        await LogoutPluginOAuth(syncId, deviceFingerprint);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async retryDevice(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<void> {
      try {
        await RetryPluginDevice(syncId, deviceFingerprint);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async getDeviceLog(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<string> {
      try {
        const text = await GetPluginDeviceLog(syncId, deviceFingerprint);
        return text ?? "";
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async startBind(syncId: string): Promise<PluginBindStartResult> {
      try {
        const res = await StartPluginBind(syncId);
        return {
          code: res.code,
          expiresAt: res.expiresAt,
          botHandle: res.botHandle || undefined,
        };
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async pollBindStatus(
      syncId: string,
      code: string,
      opts?: { confirm?: boolean; cancel?: boolean },
    ): Promise<PluginBindStatusResult> {
      try {
        const res = await PollPluginBindStatus(
          syncId,
          code,
          Boolean(opts?.confirm),
          Boolean(opts?.cancel),
        );
        return {
          state: asBindState(res?.state),
          externalId: res?.externalId || undefined,
          name: res?.name || undefined,
        };
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async unbindPerson(syncId: string, externalId: string): Promise<void> {
      try {
        await UnbindPluginPerson(syncId, externalId);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async listSources(): Promise<MarketSourceView[]> {
      try {
        const rows = await ListPluginSources();
        return (rows ?? []).map(mapMarketSourceDto);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async addSource(input: {
      name?: string;
      url: string;
      ref?: string;
    }): Promise<MarketSourceView> {
      try {
        const req = plugin_svc.AddSourceInput.createFrom({
          name: input.name?.trim() ?? "",
          url: input.url.trim(),
          ref: input.ref?.trim() ?? "",
        });
        const row = await AddPluginSource(req);
        return mapMarketSourceDto(row);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async removeSource(syncId: string): Promise<void> {
      try {
        await RemovePluginSource(syncId);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async getCatalog(opts?: {
      refresh?: boolean;
    }): Promise<MarketCatalogResult> {
      try {
        const raw = await GetPluginCatalog(Boolean(opts?.refresh));
        for (const item of raw?.items ?? []) {
          rememberCatalogMetadata(item);
        }
        return mapMarketCatalogResultDto(raw);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async getCatalogItem(id: string): Promise<MarketCatalogItemView | null> {
      try {
        const raw = await GetPluginCatalogItem(id);
        if (!raw) return null;
        rememberCatalogMetadata(raw);
        return mapMarketCatalogItemDto(raw);
      } catch (err) {
        throw toDesktopPluginPortError(err);
      }
    },

    async pickDirectory(): Promise<string | null> {
      try {
        const picked = await SelectDirectory(
          i18n.t("pluginsPage.pickDirectoryTitle"),
        );
        return picked?.trim() ? picked : null;
      } catch {
        return null;
      }
    },

    openApp: options.onOpenApp,
    openExternalUrl: openExternal,
  };
}
