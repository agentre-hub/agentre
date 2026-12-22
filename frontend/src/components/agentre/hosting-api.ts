/**
 * 桌面端「Agentre 托管」项目设置的 Wails 调用封装（规格 2026-12-10「Git 托管」）。
 *
 * 沿用 `update-api.ts` 的直接调用方式（`window.go.app.App.*`），与 wailsjs 生成的绑定
 * 实现完全一致，不依赖重新跑 `wails generate` 才出现的声明文件。
 */
import type {
  ProjectHostingAction,
  ProjectHostingMachineView,
  ProjectHostingOutcome,
  ProjectHostingPort,
  ProjectHostingRemote,
  ProjectHostingView,
} from "@agentre-hub/agentre-ui";

import { classifyAppError } from "@/lib/app-error";

type RawHostingMachine = {
  id: string;
  name: string;
  online?: boolean;
  remote?: ProjectHostingRemote;
  remoteUrl?: string;
};

type RawBasePushProblem = {
  machine: string;
  code:
    | "no_machine"
    | "no_commits"
    | "not_a_repo"
    | "conflict"
    | "auth_failed"
    | "network"
    | "credential_failed"
    | "push_failed"
    | "inspect_failed";
  detail?: string;
};

type RawHostingView = {
  state: "signedOut" | "disabled" | "enabled";
  repoUrl?: string;
  upstreamUrl?: string;
  tokenSet?: boolean;
  repoExists?: boolean;
  lastSync?: {
    at: number;
    ok: boolean;
    code?: string;
    reason?: string;
  };
  usage?: {
    bytes: number;
    quotaBytes: number;
  };
  machines?: RawHostingMachine[];
  basePush?: {
    problems?: RawBasePushProblem[];
  };
};

function callBinding<T>(name: string, ...args: unknown[]): Promise<T> {
  const fn = window.go?.app?.App?.[name];
  if (typeof fn !== "function") {
    return Promise.reject(new Error(`Wails binding ${name} is not available`));
  }
  return fn(...args) as Promise<T>;
}

function toHostingView(raw: RawHostingView): ProjectHostingView {
  if (!raw || raw.state === "signedOut") {
    return { state: "signedOut" };
  }
  if (raw.state === "disabled") {
    return {
      state: "disabled",
      repoUrl: raw.repoUrl ?? "",
      upstreamUrl: raw.upstreamUrl || undefined,
      tokenSet: Boolean(raw.tokenSet),
      repoExists: Boolean(raw.repoExists),
    };
  }
  return {
    state: "enabled",
    repoUrl: raw.repoUrl ?? "",
    upstreamUrl: raw.upstreamUrl ?? "",
    tokenSet: Boolean(raw.tokenSet),
    lastSync: raw.lastSync
      ? {
          at: raw.lastSync.at,
          ok: Boolean(raw.lastSync.ok),
          code: raw.lastSync.code || undefined,
          reason: raw.lastSync.reason || undefined,
        }
      : undefined,
    usage: raw.usage
      ? { bytes: raw.usage.bytes, quotaBytes: raw.usage.quotaBytes }
      : undefined,
    machines: raw.machines?.map(
      (m): ProjectHostingMachineView => ({
        id: m.id,
        name: m.name,
        online: m.online,
        remote: m.remote,
        remoteUrl: m.remoteUrl || undefined,
      }),
    ),
    basePush: raw.basePush
      ? {
          problems: raw.basePush.problems?.map((p) => ({
            machine: p.machine,
            code: p.code,
            detail: p.detail || undefined,
          })),
        }
      : undefined,
  };
}

/** 带业务码的那句是给人看的事实；不带码的是机器原话，正文留空，由共享包说哪件事没成。 */
function writeFailure(err: unknown): ProjectHostingOutcome {
  const { message, detail } = classifyAppError(err);
  return { ok: false, message, detail };
}

/** 构造桌面端交给共享 `ProjectSettingsDialog` 的 `ProjectHostingPort`。 */
export function createDesktopHostingPort(): ProjectHostingPort {
  return {
    async load(projectId: string): Promise<ProjectHostingView> {
      const raw = await callBinding<RawHostingView>(
        "ProjectHostingGet",
        Number(projectId),
      );
      return toHostingView(raw);
    },
    async write(
      projectId: string,
      action: ProjectHostingAction,
    ): Promise<ProjectHostingOutcome> {
      const id = Number(projectId);
      try {
        let raw: RawHostingView;
        switch (action.kind) {
          case "enable":
            raw = await callBinding<RawHostingView>(
              "ProjectHostingEnable",
              id,
              action.upstreamUrl,
              action.token !== undefined ? action.token : null,
            );
            break;
          case "pushBase":
            raw = await callBinding<RawHostingView>(
              "ProjectHostingPushBase",
              id,
            );
            break;
          case "updateUpstream":
            raw = await callBinding<RawHostingView>(
              "ProjectHostingUpdateUpstream",
              id,
              action.upstreamUrl,
              action.token !== undefined ? action.token : null,
            );
            break;
          case "clearToken":
            raw = await callBinding<RawHostingView>(
              "ProjectHostingClearToken",
              id,
            );
            break;
          case "sync":
            raw = await callBinding<RawHostingView>("ProjectHostingSync", id);
            break;
          case "disable":
            raw = await callBinding<RawHostingView>(
              "ProjectHostingDisable",
              id,
            );
            break;
          case "deleteRepo":
            raw = await callBinding<RawHostingView>("ProjectHostingDelete", id);
            break;
        }
        return { ok: true, view: toHostingView(raw) };
      } catch (e) {
        return writeFailure(e);
      }
    },
  };
}
