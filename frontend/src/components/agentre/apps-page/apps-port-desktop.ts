/**
 * 桌面端 AppsPort 适配器：把共享包 @agentre-hub/agentre-ui 的 AppsView 接到
 * Wails `internal/app/apps.go` 绑定与桌面端路由/对话标签页上。
 *
 * 远端设备上的程序应用在视图层使用 `@agentre-hub/agentre-ui` 的
 * `encodeProgramAppId(deviceFingerprint, rawAppId)` 唯一标识，本机程序应用与网页应用
 * 保留原始 id；每次调用 Wails 绑定前按 `decodeProgramAppId` 解码出 `(rawId, deviceFp)`，
 * 不维护按原始 appId 建键的可变映射，避免多设备同名应用互相覆盖。
 */

import { toast } from "sonner";
import {
  decodeProgramAppId,
  encodeProgramAppId,
  type AppAgentOption,
  type AppControlAction,
  type AppRegisterDirectoryInput,
  type AppShareUpdateInput,
  type AppShareView,
  type AppStartedSessionView,
  type AppUpdateInput,
  type AppView,
  type AppsPort,
  type PluginDeviceOption,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { appMarketPath } from "@/lib/app-routing";
import { mapAppReasonToErrorCode, toAppPortError } from "@/lib/app-page-errors";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import {
  useChatTabsStore,
  type NewSessionSeed,
} from "@/stores/chat-tabs-store";
import { readLastAgentId } from "@/stores/last-agent-persistence";
import { useProjectListStore } from "@/stores/project-list-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import {
  AnswerAppAgentAccess,
  ControlApp,
  DeleteApp,
  GetApp,
  GetAppLog,
  GetAppShare,
  ListAppAgents,
  ListAppDevices,
  ListAppSessions,
  ListApps,
  RefreshWebAppShare,
  RegisterDirectoryApp,
  RotateAppShare,
  SelectDirectory,
  SetAppSecrets,
  UpdateApp,
  UpdateAppShare,
} from "../../../../wailsjs/go/app/App";
import { app_svc } from "../../../../wailsjs/go/models";
import { BrowserOpenURL } from "../../../../wailsjs/runtime/runtime";

export interface DesktopAppsPortDeps {
  navigate: (to: string) => void;
}

type SessionLocator = {
  sessionId?: number;
  deviceFingerprint?: string;
  deviceName?: string;
  title?: string;
};

type RawStartedSession = app_svc.AppStartedSessionView & {
  sessionId?: number;
};

type DecodedAppTarget = {
  rawId: string;
  deviceFingerprint: string;
  isRemote: boolean;
};

function decodeAppTarget(id: string): DecodedAppTarget {
  const decoded = decodeProgramAppId(id);
  if (decoded) {
    return {
      rawId: decoded.rawAppId,
      deviceFingerprint: decoded.deviceFingerprint,
      isRemote: true,
    };
  }
  return { rawId: id, deviceFingerprint: "", isRemote: false };
}

function encodeAppView(
  view: AppView,
  localDeviceFp: string,
  forceRemoteFp?: string,
): AppView {
  if (view.kind !== "program" || !view.deviceFingerprint) {
    return view;
  }
  const isRemote =
    (forceRemoteFp !== undefined && view.deviceFingerprint === forceRemoteFp) ||
    view.deviceFingerprint !== localDeviceFp;
  if (!isRemote || decodeProgramAppId(view.id)) {
    return view;
  }
  return {
    ...view,
    id: encodeProgramAppId(view.deviceFingerprint, view.id),
  };
}

function isSafeHttpUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function normalizePath(p: string): string {
  return p.trim().replace(/[\\/]+$/, "");
}

function pickDefaultChattableAgentId(): number | null {
  const agents = useChatAgentsStore.getState().agents;
  const chattable = agents.filter((a) => a.chattable !== false);
  const lastId = readLastAgentId();
  const matched =
    (lastId ? chattable.find((a) => a.id === lastId) : undefined) ??
    chattable[0];
  return matched ? matched.id : null;
}

function findLocalProjectIdByPath(dir: string): number {
  const target = normalizePath(dir);
  if (!target) return 0;
  const projects = useProjectListStore.getState().projects;
  const hit = projects.find((p) => normalizePath(p.path) === target);
  return hit ? hit.id : 0;
}

async function runPortCall<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn();
  } catch (err) {
    throw toAppPortError(err);
  }
}

export function createDesktopAppsPort({
  navigate,
}: DesktopAppsPortDeps): AppsPort {
  let localDeviceFp: string | null = null;
  let localDeviceFpPromise: Promise<string> | null = null;
  const sessionByConvId = new Map<string, SessionLocator>();

  const recordLocalDeviceFromList = (devices: PluginDeviceOption[]): string => {
    const current = devices.find((d) => d.isCurrent);
    if (current?.fingerprint) {
      localDeviceFp = current.fingerprint;
    } else if (localDeviceFp === null) {
      localDeviceFp = "";
    }
    return localDeviceFp;
  };

  const ensureLocalDeviceFp = async (): Promise<string> => {
    if (localDeviceFp !== null) return localDeviceFp;
    if (!localDeviceFpPromise) {
      localDeviceFpPromise = ListAppDevices()
        .then((list) =>
          recordLocalDeviceFromList(
            (list ?? []) as unknown as PluginDeviceOption[],
          ),
        )
        .catch(() => "")
        .finally(() => {
          localDeviceFpPromise = null;
        });
    }
    return localDeviceFpPromise;
  };

  const rememberSessions = (
    sessions: RawStartedSession[],
    deviceFingerprint?: string,
    deviceName?: string,
  ) => {
    for (const s of sessions) {
      if (!s?.conversationId) continue;
      sessionByConvId.set(s.conversationId, {
        sessionId:
          typeof s.sessionId === "number" && s.sessionId > 0
            ? s.sessionId
            : undefined,
        deviceFingerprint: deviceFingerprint || undefined,
        deviceName,
        title: s.title,
      });
    }
  };

  const normalizeView = (
    view: AppView,
    localFp: string,
    forceRemoteFp?: string,
  ): AppView => {
    const encoded = encodeAppView(view, localFp, forceRemoteFp);
    if (encoded.sessions) {
      const isRemote = decodeProgramAppId(encoded.id) !== null;
      rememberSessions(
        encoded.sessions as RawStartedSession[],
        isRemote ? encoded.deviceFingerprint : undefined,
        encoded.deviceName,
      );
    }
    const rawReasonCode = encoded.reasonCode?.trim();
    if (rawReasonCode) {
      return {
        ...encoded,
        reasonCode: mapAppReasonToErrorCode(rawReasonCode),
      };
    }
    return encoded;
  };

  const openSeededChat = (projectId: number, seed: NewSessionSeed) => {
    const agentId = pickDefaultChattableAgentId();
    if (!agentId) {
      toast.error(i18n.t("appsPage.errors.noAgent"));
      return;
    }
    useChatTabsStore.getState().openNewSession(projectId, agentId, "", seed);
    navigate("/chat");
  };

  return {
    async listApps(): Promise<AppView[]> {
      const [list, localFp] = await Promise.all([
        runPortCall(() => ListApps()),
        ensureLocalDeviceFp(),
      ]);
      const views = ((list ?? []) as unknown as AppView[]).map((item) =>
        normalizeView(item, localFp),
      );
      return views;
    },

    async getApp(id: string): Promise<AppView | null> {
      const { rawId, deviceFingerprint, isRemote } = decodeAppTarget(id);
      const [item, localFp] = await Promise.all([
        runPortCall(() => GetApp(rawId, deviceFingerprint)),
        ensureLocalDeviceFp(),
      ]);
      const view = (item ?? null) as unknown as AppView | null;
      if (!view) return null;
      return normalizeView(
        view,
        localFp,
        isRemote ? deviceFingerprint : undefined,
      );
    },

    async listDevices(): Promise<PluginDeviceOption[]> {
      const list = ((await runPortCall(() => ListAppDevices())) ??
        []) as unknown as PluginDeviceOption[];
      recordLocalDeviceFromList(list);
      return list;
    },

    async listAgents(): Promise<AppAgentOption[]> {
      const list = (await runPortCall(() => ListAppAgents())) ?? [];
      return list as unknown as AppAgentOption[];
    },

    async controlApp(id: string, action: AppControlAction): Promise<AppView> {
      const { rawId, deviceFingerprint, isRemote } = decodeAppTarget(id);
      const updated = (await runPortCall(() =>
        ControlApp(rawId, deviceFingerprint, action),
      )) as unknown as AppView;
      const localFp = await ensureLocalDeviceFp();
      return normalizeView(
        updated,
        localFp,
        isRemote ? deviceFingerprint : undefined,
      );
    },

    async deleteApp(id: string): Promise<void> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      await runPortCall(() => DeleteApp(rawId, deviceFingerprint));
    },

    async updateApp(id: string, patch: AppUpdateInput): Promise<AppView> {
      const { rawId, deviceFingerprint, isRemote } = decodeAppTarget(id);
      const payload = app_svc.AppUpdateInput.createFrom(patch);
      const updated = (await runPortCall(() =>
        UpdateApp(rawId, deviceFingerprint, payload),
      )) as unknown as AppView;
      const localFp = await ensureLocalDeviceFp();
      return normalizeView(
        updated,
        localFp,
        isRemote ? deviceFingerprint : undefined,
      );
    },

    async setAppSecrets(
      id: string,
      input: { secrets: Record<string, string> },
    ): Promise<void> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      await runPortCall(() =>
        SetAppSecrets(rawId, deviceFingerprint, input.secrets, []),
      );
    },

    async getAppLog(id: string): Promise<string> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      const text = await runPortCall(() => GetAppLog(rawId, deviceFingerprint));
      return text ?? "";
    },

    async answerAgentAccess(
      id: string,
      input: { allow: boolean; agentSyncIds: string[] },
    ): Promise<AppView> {
      const { rawId, deviceFingerprint, isRemote } = decodeAppTarget(id);
      const updated = (await runPortCall(() =>
        AnswerAppAgentAccess(
          rawId,
          deviceFingerprint,
          input.allow,
          input.agentSyncIds,
        ),
      )) as unknown as AppView;
      const localFp = await ensureLocalDeviceFp();
      return normalizeView(
        updated,
        localFp,
        isRemote ? deviceFingerprint : undefined,
      );
    },

    async listAppSessions(id: string): Promise<AppStartedSessionView[]> {
      const { rawId, deviceFingerprint, isRemote } = decodeAppTarget(id);
      const list =
        (await runPortCall(() => ListAppSessions(rawId, deviceFingerprint))) ??
        [];
      rememberSessions(
        list as RawStartedSession[],
        isRemote ? deviceFingerprint : undefined,
      );
      return list as unknown as AppStartedSessionView[];
    },

    async getAppShare(id: string): Promise<AppShareView> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      const share = await runPortCall(() =>
        GetAppShare(rawId, deviceFingerprint),
      );
      return share as unknown as AppShareView;
    },

    async updateAppShare(
      id: string,
      input: AppShareUpdateInput,
    ): Promise<AppShareView> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      const payload = app_svc.AppShareUpdateInput.createFrom(input);
      const share = await runPortCall(() =>
        UpdateAppShare(rawId, deviceFingerprint, payload),
      );
      return share as unknown as AppShareView;
    },

    async rotateAppShare(id: string): Promise<AppShareView> {
      const { rawId, deviceFingerprint } = decodeAppTarget(id);
      const share = await runPortCall(() =>
        RotateAppShare(rawId, deviceFingerprint),
      );
      return share as unknown as AppShareView;
    },

    async refreshWebAppShare(id: string): Promise<AppShareView> {
      const { rawId } = decodeAppTarget(id);
      const share = await runPortCall(() => RefreshWebAppShare(rawId));
      return share as unknown as AppShareView;
    },

    async registerDirectoryApp(
      input: AppRegisterDirectoryInput,
    ): Promise<AppView> {
      const payload = app_svc.AppRegisterDirectoryInput.createFrom(input);
      const [created, localFp] = await Promise.all([
        runPortCall(() => RegisterDirectoryApp(payload)),
        ensureLocalDeviceFp(),
      ]);
      return normalizeView(created as unknown as AppView, localFp);
    },

    async pickDirectory(): Promise<string | null> {
      const chosen = await runPortCall(() =>
        SelectDirectory(i18n.t("appsPage.pickDirectoryTitle")),
      );
      return chosen && chosen.trim() ? chosen.trim() : null;
    },

    openMarket(): void {
      navigate(appMarketPath);
    },

    createWithAgent(): void {
      openSeededChat(0, {
        text: i18n.t("appsPage.drafts.createWithAgent"),
      });
    },

    editWithAgent(app: AppView): void {
      const decoded = decodeProgramAppId(app.id);
      const isRemote =
        decoded !== null ||
        (app.kind === "program" &&
          Boolean(
            localDeviceFp &&
            app.deviceFingerprint &&
            app.deviceFingerprint !== localDeviceFp,
          ));
      const directory = app.source.directory?.trim() || "";
      // 其他机器的目录路径绝不能拿去匹配本机项目列表，避免把远端应用错误绑定到同名本机项目。
      const projectId =
        !isRemote && directory ? findLocalProjectIdByPath(directory) : 0;
      const text = directory
        ? i18n.t("appsPage.drafts.editWithAgentDir", {
            name: app.name,
            directory,
          })
        : i18n.t("appsPage.drafts.editWithAgent", { name: app.name });
      // `NewSessionSeed.execDevice` 传给 dispatch_svc.Plan.ManualDevice：本机与远端都用各自
      // 的设备指纹钉住目标机器（空串表示自动派发）。
      const execDevice = decoded?.deviceFingerprint || app.deviceFingerprint;
      const seed: NewSessionSeed = {
        text,
        ...(directory ? { cwd: directory } : {}),
        ...(execDevice ? { execDevice } : {}),
      };
      openSeededChat(projectId, seed);
    },

    fillComposerFromApp({ appName, text }): void {
      openSeededChat(0, {
        text,
        source: appName,
      });
    },

    openSession(conversationId: string): void {
      const cached = sessionByConvId.get(conversationId);
      let sessionId = cached?.sessionId ?? 0;
      if (!sessionId) {
        const metas = useSessionMetaStore.getState().metas;
        for (const [id, meta] of metas.entries()) {
          if (meta.conversationId === conversationId) {
            sessionId = id;
            break;
          }
        }
      }
      if (sessionId > 0) {
        useChatTabsStore.getState().openSession(sessionId);
        navigate("/chat");
        return;
      }
      if (cached?.deviceFingerprint) {
        useChatTabsStore.getState().openPeerTab({
          fingerprint: cached.deviceFingerprint,
          conversationId,
          title: cached.title,
          deviceName: cached.deviceName ?? cached.deviceFingerprint,
        });
        navigate("/chat");
        return;
      }
      toast.error(i18n.t("appsPage.errors.sessionNotFound"));
    },

    openExternalUrl(url: string): void {
      if (!isSafeHttpUrl(url)) return;
      BrowserOpenURL(url);
    },
  };
}
