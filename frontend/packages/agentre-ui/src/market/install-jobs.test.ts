import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AppView } from "../apps/types";
import type { MarketCatalogItemView, PluginsPort } from "../plugins/types";
import { INSTALL_LIMIT_MS, InstallJobs, type InstallJob } from "./install-jobs";

const item: MarketCatalogItemView = {
  id: "official:app:status-panel",
  kind: "app",
  appKind: "program",
  key: "status-panel",
  name: "Status Panel",
  version: "0.2.0",
  description: "",
  categories: [],
  sourceSyncId: "official",
  sourceName: "Official",
  official: true,
  permissions: [],
  sourceSpec: { type: "index", official: true },
};

const app = (state: AppView["state"], version = "0.2.0"): AppView => ({
  id: "fp-1::status-panel",
  name: "Status Panel",
  kind: "program",
  state,
  version,
  deviceFingerprint: "fp-1",
  deviceName: "coding",
  deviceOnline: true,
  source: { type: "market", managed: true },
});

const coded = (code: string) => Object.assign(new Error(code), { code });

function setup(over: Partial<PluginsPort>) {
  const jobs = new InstallJobs();
  const settled: InstallJob[] = [];
  jobs.onSettled((job) => settled.push(job));
  const port = {
    installFromMarket: vi.fn(() => new Promise<never>(() => {})),
    listInstalledApps: vi.fn(async () => []),
    ...over,
  } as unknown as PluginsPort;
  const start = () =>
    jobs.start({
      item,
      deviceFingerprint: "fp-1",
      deviceName: "coding",
      port,
    });
  return { jobs, settled, port, start, job: () => jobs.getSnapshot()[0] };
}

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
});
afterEach(() => vi.useRealTimers());

describe("InstallJobs", () => {
  it("Given an install, Then it moves from downloading to starting to done and reports once", async () => {
    let finish: (v: { appId: string }) => void = () => {};
    let onDevice: AppView[] = [];
    const { start, job, settled } = setup({
      installFromMarket: vi.fn(
        () => new Promise<{ appId: string }>((r) => (finish = r)),
      ),
      listInstalledApps: vi.fn(async () => onDevice),
    });
    start();
    await vi.advanceTimersByTimeAsync(4_000);
    expect(job().phase).toBe("downloading");

    onDevice = [app("starting")];
    await vi.advanceTimersByTimeAsync(3_000);
    expect(job()).toMatchObject({ phase: "starting", downloadMs: 6_000 });

    finish({ appId: "fp-1::status-panel" });
    await vi.advanceTimersByTimeAsync(0);
    expect(job()).toMatchObject({
      phase: "done",
      result: { appId: "fp-1::status-panel" },
    });
    expect(settled).toHaveLength(1);
  });

  it("Given an older version is running during an update, Then it still counts as downloading", async () => {
    const { start, job } = setup({
      listInstalledApps: vi.fn(async () => [app("running", "0.1.0")]),
    });
    start();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(job().phase).toBe("downloading");
  });

  it("Given the same install is started twice, Then the second joins the first", () => {
    const { start, port } = setup({});
    expect(start().id).toBe(start().id);
    expect(port.installFromMarket).toHaveBeenCalledTimes(1);
  });

  it("Given the connection drops and the device finished meanwhile, Then the job completes without asking again", async () => {
    let reachable = false;
    const { start, job, port, settled } = setup({
      installFromMarket: vi.fn(async () => {
        throw coded("device_offline");
      }),
      listInstalledApps: vi.fn(async () => {
        if (!reachable) throw coded("device_offline");
        return [app("running")];
      }),
    });
    start();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(job().phase).toBe("offline");
    expect(settled).toHaveLength(0);

    reachable = true;
    await vi.advanceTimersByTimeAsync(3_000);
    expect(job()).toMatchObject({
      phase: "done",
      result: { appId: "fp-1::status-panel" },
    });
    expect(port.installFromMarket).toHaveBeenCalledTimes(1);
  });

  it("Given the connection drops and the app is not there yet, Then the same request is sent again", async () => {
    const installFromMarket = vi
      .fn()
      .mockRejectedValueOnce(coded("device_offline"))
      .mockResolvedValueOnce({ appId: "fp-1::status-panel" });
    const { start, job } = setup({ installFromMarket });
    start();
    await vi.advanceTimersByTimeAsync(0);
    expect(installFromMarket).toHaveBeenCalledTimes(2);
    expect(job().phase).toBe("done");
  });

  it("Given the device never comes back, Then the job fails after the limit", async () => {
    const { start, job } = setup({
      installFromMarket: vi.fn(async () => {
        throw coded("device_offline");
      }),
      listInstalledApps: vi.fn(async () => {
        throw coded("device_offline");
      }),
    });
    start();
    await vi.advanceTimersByTimeAsync(INSTALL_LIMIT_MS + 5_000);
    expect(job()).toMatchObject({
      phase: "failed",
      error: { code: "device_offline" },
    });
  });

  it("Given the device reports a real failure, Then it fails at once and retry starts over", async () => {
    const installFromMarket = vi
      .fn()
      .mockRejectedValueOnce(coded("download_failed"))
      .mockResolvedValueOnce({ appId: "a" });
    const { start, job, jobs } = setup({ installFromMarket });
    const { id } = start();
    await vi.advanceTimersByTimeAsync(0);
    expect(job()).toMatchObject({
      phase: "failed",
      error: { code: "download_failed" },
    });
    jobs.retry(id);
    await vi.advanceTimersByTimeAsync(0);
    expect(job().phase).toBe("done");
    expect(job().error).toBeUndefined();
  });

  it("Given a plugin install loses the network, Then it fails instead of waiting for a device", async () => {
    const { jobs, port, job } = setup({
      installFromMarket: vi.fn(async () => {
        throw coded("connect_failed");
      }),
    });
    jobs.start({ item: { ...item, kind: "plugin" }, port });
    await vi.advanceTimersByTimeAsync(0);
    expect(job().phase).toBe("failed");
  });

  it("Given the page reloads mid-install, Then the job resumes from storage and finishes", async () => {
    const before = setup({});
    before.jobs.persist("installs.7", before.port);
    before.start();
    await vi.advanceTimersByTimeAsync(5_000);

    const after = setup({
      listInstalledApps: vi.fn(async () => [app("running")]),
    });
    after.jobs.persist("installs.7", after.port);
    expect(after.job()).toMatchObject({
      phase: "downloading",
      deviceName: "coding",
      startedAt: before.job().startedAt,
    });
    await vi.advanceTimersByTimeAsync(0);
    expect(after.job().phase).toBe("done");
    expect(after.port.installFromMarket).not.toHaveBeenCalled();
    expect(localStorage.getItem("installs.7")).toBeNull();
  });

  it("Given another account's storage key, Then nothing is resumed", () => {
    const before = setup({});
    before.jobs.persist("installs.7", before.port);
    before.start();
    const other = setup({});
    other.jobs.persist("installs.8", other.port);
    expect(other.jobs.getSnapshot()).toHaveLength(0);
  });
});
