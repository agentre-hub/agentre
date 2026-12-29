/**
 * 正在进行的市场安装。
 *
 * 安装可能要几分钟，而弹窗随时能关、页面随时能走，所以进度放在组件之外：弹窗、市场详情、
 * 市场列表与应用页看的都是这里的同一份。
 *
 * 装程序应用的请求发往设备，途中断线（手机锁屏、切网络）时设备仍会装完。这里因此不把
 * 断线当失败：等设备重新应答，已经装好就算完成，否则再发一次同样的请求——设备会把它并入
 * 还在做的那一次。
 */
import * as React from "react";

import type { AppView } from "../apps/types";
import {
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { MarketCatalogItemView, PluginsPort } from "../plugins/types";
import { installedAppsOf } from "./installed-apps";

export type InstallPhase =
  | "downloading"
  | "starting"
  | "offline"
  | "failed"
  | "done";

export interface InstallResult {
  syncId?: string;
  appId?: string;
}

export interface InstallJob {
  id: string;
  item: MarketCatalogItemView;
  deviceFingerprint?: string;
  deviceName?: string;
  /** 设备上已有旧版本，这次是更新。 */
  updating: boolean;
  phase: InstallPhase;
  startedAt: number;
  phaseStartedAt: number;
  /** 下载用了多久；进入启动之后才有。 */
  downloadMs?: number;
  /** 设备最近一次应答的时刻。 */
  deviceSeenAt?: number;
  error?: ResolvePluginErrorInput;
  result?: InstallResult;
}

export interface StartInstallInput {
  item: MarketCatalogItemView;
  deviceFingerprint?: string;
  deviceName?: string;
  updating?: boolean;
  port: PluginsPort;
}

/** 设备端一次安装最多做这么久；过了还没有结果就不再等。 */
export const INSTALL_LIMIT_MS = 15 * 60_000;
const POLL_MS = 3_000;

/** 只说明「没联系上」、说明不了装没装成的错误码。 */
const LOST_CONTACT = new Set(["device_offline", "connect_failed"]);

const sleep = (ms: number) =>
  new Promise<void>((resolve) => setTimeout(resolve, ms));

const isProgramApp = (item: MarketCatalogItemView) =>
  item.kind === "app" && item.appKind !== "web";

export const isActiveInstall = (job: InstallJob): boolean =>
  job.phase !== "failed" && job.phase !== "done";

type SettledListener = (job: InstallJob) => void;

/** 存进浏览器、刷新后接着跟的那一份：只有设备上的安装需要。 */
interface SavedInstall {
  item: MarketCatalogItemView;
  deviceFingerprint: string;
  deviceName?: string;
  updating: boolean;
  startedAt: number;
}

export class InstallJobs {
  private jobs: readonly InstallJob[] = [];
  private readonly ports = new Map<string, PluginsPort>();
  private readonly watched = new Map<string, number>();
  private readonly listeners = new Set<() => void>();
  private readonly settled = new Set<SettledListener>();
  private storageKey: string | null = null;
  /** 手上这些安装属于哪个账号；换账号时丢掉。 */
  private account: string | null = null;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  readonly getSnapshot = (): readonly InstallJob[] => this.jobs;

  /** 有一个安装做完或失败时通知一次。 */
  readonly onSettled = (listener: SettledListener): (() => void) => {
    this.settled.add(listener);
    return () => this.settled.delete(listener);
  };

  /** 弹窗正开着看这一个：结果就在眼前，不必再弹通知。 */
  readonly watch = (id: string): (() => void) => {
    this.watched.set(id, (this.watched.get(id) ?? 0) + 1);
    return () => {
      const left = (this.watched.get(id) ?? 1) - 1;
      if (left > 0) this.watched.set(id, left);
      else this.watched.delete(id);
    };
  };

  isWatched(id: string): boolean {
    return this.watched.has(id);
  }

  /** 开始一次安装；同一个条目在同一台设备上正在装时，交回那一个。 */
  start(input: StartInstallInput): InstallJob {
    const id = `${input.item.id}|${input.deviceFingerprint ?? ""}`;
    const current = this.find(id);
    if (current && isActiveInstall(current)) return current;
    const now = Date.now();
    const job: InstallJob = {
      id,
      item: input.item,
      deviceFingerprint: input.deviceFingerprint,
      deviceName: input.deviceName,
      updating: input.updating ?? false,
      phase: "downloading",
      startedAt: now,
      phaseStartedAt: now,
    };
    this.ports.set(id, input.port);
    this.put(job);
    void this.run(id, input.port, false);
    return job;
  }

  /** 失败之后按原样再来一次。 */
  retry(id: string): void {
    const job = this.find(id);
    const port = this.ports.get(id);
    if (!job || !port || job.phase !== "failed") return;
    this.start({ ...job, port });
  }

  dismiss(id: string): void {
    this.ports.delete(id);
    this.commit(this.jobs.filter((job) => job.id !== id));
  }

  /**
   * 把进行中的安装记在浏览器里，并接上刷新之前没做完的那些。`storageKey` 要带账号：
   * 换了账号不能接着跟别人的安装。返回停止记录的函数。
   */
  persist(storageKey: string, port: PluginsPort): () => void {
    if (this.account !== null && this.account !== storageKey) this.jobs = [];
    this.account = storageKey;
    this.storageKey = storageKey;
    for (const saved of this.readSaved(storageKey)) {
      const id = `${saved.item.id}|${saved.deviceFingerprint}`;
      if (this.find(id)) continue;
      this.ports.set(id, port);
      this.put({
        id,
        ...saved,
        phase: "downloading",
        phaseStartedAt: saved.startedAt,
      });
      void this.run(id, port, true);
    }
    this.save();
    return () => {
      if (this.storageKey === storageKey) this.storageKey = null;
    };
  }

  private find(id: string): InstallJob | undefined {
    return this.jobs.find((job) => job.id === id);
  }

  private put(job: InstallJob): void {
    this.commit([...this.jobs.filter((other) => other.id !== job.id), job]);
  }

  private patch(id: string, change: Partial<InstallJob>): void {
    this.commit(
      this.jobs.map((job) => (job.id === id ? { ...job, ...change } : job)),
    );
  }

  private commit(jobs: readonly InstallJob[]): void {
    this.jobs = jobs;
    this.save();
    for (const listener of this.listeners) listener();
  }

  private enter(id: string, phase: "downloading" | "starting" | "offline") {
    const job = this.find(id);
    if (!job || job.phase === phase) return;
    const now = Date.now();
    this.patch(id, {
      phase,
      // 掉线再回来接着算原来的下载时间。
      phaseStartedAt: phase === "downloading" ? job.startedAt : now,
      ...(phase === "starting" && job.downloadMs === undefined
        ? { downloadMs: now - job.startedAt }
        : {}),
    });
  }

  private settle(id: string, change: Partial<InstallJob>): void {
    this.patch(id, change);
    const job = this.find(id);
    if (job) for (const listener of this.settled) listener(job);
  }

  private async run(id: string, port: PluginsPort, resumed: boolean) {
    const job = this.find(id);
    if (!job) return;
    const deadline = job.startedAt + INSTALL_LIMIT_MS;
    const followsDevice =
      isProgramApp(job.item) &&
      Boolean(job.deviceFingerprint && port.listInstalledApps);
    let lastError: ResolvePluginErrorInput = { code: "connect_failed" };

    for (let first = !resumed; ; first = false) {
      if (!first) {
        const appId = await this.awaitDevice(job, port, deadline);
        if (appId) {
          this.settle(id, { phase: "done", result: { appId } });
          return;
        }
        if (Date.now() >= deadline) {
          this.settle(id, { phase: "failed", error: lastError });
          return;
        }
      }
      const stopFollowing = followsDevice
        ? this.followStage(job, port)
        : () => {};
      try {
        const result = await port.installFromMarket({
          item: job.item,
          deviceFingerprint: job.deviceFingerprint,
        });
        this.settle(id, { phase: "done", result });
        return;
      } catch (err) {
        lastError = extractErrorInfo(err);
        if (!followsDevice || !LOST_CONTACT.has(lastError.code ?? "")) {
          this.settle(id, { phase: "failed", error: lastError });
          return;
        }
      } finally {
        stopFollowing();
      }
    }
  }

  /** 设备上现在的这个应用；只认这次要装的版本。 */
  private async onDevice(
    job: InstallJob,
    port: PluginsPort,
  ): Promise<AppView | undefined> {
    const apps = await port.listInstalledApps!(job.deviceFingerprint);
    this.patch(job.id, { deviceSeenAt: Date.now() });
    return installedAppsOf(job.item, apps).find(
      (app) =>
        app.deviceFingerprint === job.deviceFingerprint &&
        (!job.item.version || app.version === job.item.version),
    );
  }

  /** 请求在飞时顺带看设备：新版本已经登记上，就是下载完、在启动了。 */
  private followStage(job: InstallJob, port: PluginsPort): () => void {
    let stopped = false;
    void (async () => {
      while (!stopped) {
        await sleep(POLL_MS);
        if (stopped) return;
        try {
          if ((await this.onDevice(job, port)) && !stopped) {
            this.enter(job.id, "starting");
          }
        } catch {
          // 只是看不到进度；结果以安装请求自己的应答为准。
        }
      }
    })();
    return () => {
      stopped = true;
    };
  }

  /** 断线或刷新之后：等设备应答。已经装好交回应用 id，否则返回 null，由调用方再发一次。 */
  private async awaitDevice(
    job: InstallJob,
    port: PluginsPort,
    deadline: number,
  ): Promise<string | null> {
    while (Date.now() < deadline) {
      try {
        const app = await this.onDevice(job, port);
        if (!app) {
          this.enter(job.id, "downloading");
          return null;
        }
        if (app.state !== "starting") return app.id;
        this.enter(job.id, "starting");
      } catch {
        this.enter(job.id, "offline");
      }
      await sleep(POLL_MS);
    }
    return null;
  }

  private save(): void {
    if (!this.storageKey) return;
    const saved: SavedInstall[] = this.jobs
      .filter(
        (job) =>
          isActiveInstall(job) &&
          isProgramApp(job.item) &&
          job.deviceFingerprint,
      )
      .map((job) => ({
        item: job.item,
        deviceFingerprint: job.deviceFingerprint!,
        deviceName: job.deviceName,
        updating: job.updating,
        startedAt: job.startedAt,
      }));
    try {
      if (saved.length > 0) {
        localStorage.setItem(this.storageKey, JSON.stringify(saved));
      } else {
        localStorage.removeItem(this.storageKey);
      }
    } catch {
      // 存不下时只是刷新后接不上，安装本身不受影响。
    }
  }

  private readSaved(storageKey: string): SavedInstall[] {
    try {
      const raw: unknown = JSON.parse(localStorage.getItem(storageKey) ?? "[]");
      if (!Array.isArray(raw)) return [];
      return (raw as SavedInstall[]).filter(
        (saved) =>
          Boolean(saved?.item?.id && saved.deviceFingerprint) &&
          Date.now() - saved.startedAt < INSTALL_LIMIT_MS,
      );
    } catch {
      return [];
    }
  }
}

export const installJobs = new InstallJobs();

export function useInstallJobs(): readonly InstallJob[] {
  return React.useSyncExternalStore(
    installJobs.subscribe,
    installJobs.getSnapshot,
  );
}
