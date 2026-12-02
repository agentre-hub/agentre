import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderHook, act, waitFor } from "@testing-library/react";

vi.mock("../../../../wailsjs/go/app/App", () => ({
  RemoteDeviceList: vi.fn(),
  RemoteDeviceAdd: vi.fn(),
  RemoteDeviceRemove: vi.fn(),
  RemoteDeviceUpdateTLS: vi.fn(),
  RemoteDeviceRefresh: vi.fn(),
  RemoteDeviceRename: vi.fn(),
  RemoteDeviceListRemoved: vi.fn(),
  RemoteDeviceRestore: vi.fn(),
  ServerListDevices: vi.fn(),
}));

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
}));

import {
  RemoteDeviceList,
  RemoteDeviceAdd,
  RemoteDeviceListRemoved,
  RemoteDeviceRestore,
  ServerListDevices,
} from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";
import {
  useRemoteDevices,
  mergeDeviceSources,
  type DeviceView,
} from "./use-remote-devices";
import type { server_svc } from "../../../../wailsjs/go/models";

const mockList = RemoteDeviceList as unknown as ReturnType<typeof vi.fn>;
const mockAdd = RemoteDeviceAdd as unknown as ReturnType<typeof vi.fn>;
const mockServerList = ServerListDevices as unknown as ReturnType<typeof vi.fn>;
const mockListRemoved = RemoteDeviceListRemoved as unknown as ReturnType<
  typeof vi.fn
>;
const mockRestore = RemoteDeviceRestore as unknown as ReturnType<typeof vi.fn>;
const mockEventsOn = EventsOn as unknown as ReturnType<typeof vi.fn>;

beforeEach(() => {
  mockList.mockReset();
  mockAdd.mockReset();
  mockEventsOn.mockReset();
  mockServerList.mockReset();
  mockEventsOn.mockImplementation(() => vi.fn()); // 默认返回 unsubscribe stub
  // 默认未登录:ServerListDevices 拒绝 → 账号来源 unknown,不判未登录。
  mockServerList.mockRejectedValue(new Error("not logged in"));
  mockListRemoved.mockReset();
  mockListRemoved.mockResolvedValue([]);
  mockRestore.mockReset();
});

const lanDevice = (over: Partial<DeviceView> = {}): DeviceView => ({
  id: 1,
  name: "linux-srv",
  url: "ws://192.168.1.100:7456/rpc",
  daemonFingerprint: "fp-1",
  instanceUUID: "u1",
  tlsMode: "default",
  tlsCertPEM: "",
  pairedAt: 1,
  lastSeenAt: 1_700_000_000_000,
  lastError: "",
  online: true,
  revokesOnRemove: true,
  ...over,
});

const accountDevice = (
  over: Partial<server_svc.Device> = {},
): server_svc.Device => ({
  id: 10,
  name: "linux-srv",
  kind: "agentred",
  platform: "linux",
  version: "0.3.0",
  fingerprint: "fp-1",
  lastSeenAt: 1_700_000_000_000,
  status: 1, // ACTIVE
  online: true, // 中继在线登记(R20)
  isThisDevice: false,
  ...over,
});

describe("mergeDeviceSources (R15)", () => {
  it("merges LAN + account rows with the same fingerprint into one row", () => {
    const rows = mergeDeviceSources([lanDevice()], {
      known: true,
      devices: [accountDevice()],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].name).toBe("linux-srv");
    expect(rows[0].account?.fingerprint).toBe("fp-1");
    expect(rows[0].signedOut).toBe(false);
    expect(rows[0].viaRelay).toBe(false);
    // LAN 在线 → 直连在用,中转可用。
    expect(rows[0].paths).toEqual([
      { kind: "lan", state: "in-use" },
      { kind: "relay", state: "available" },
    ]);
  });

  it("marks relay in-use and LAN dead when the LAN path is offline", () => {
    const rows = mergeDeviceSources([lanDevice({ online: false })], {
      known: true,
      devices: [accountDevice()],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].viaRelay).toBe(true);
    expect(rows[0].paths).toEqual([
      { kind: "lan", state: "dead" },
      { kind: "relay", state: "in-use" },
    ]);
  });

  // 收编自账号的行没有 LAN 地址(url 为空 = 后端的 IsRelayOnly)。它确实有一行本地
  // 记录——那正是让它能被选成「运行设备」的东西——但它**没有** LAN 路径。照 LAN 行
  // 渲染会画出一条根本不存在的直连路径,把「本机从没配对过这台机器」说成「直连在用」。
  it("does not invent a LAN path for a row adopted from the account (no url)", () => {
    const rows = mergeDeviceSources([lanDevice({ url: "" })], {
      known: true,
      devices: [accountDevice()],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].paths).toEqual([{ kind: "relay", state: "in-use" }]);
    expect(rows[0].viaRelay).toBe(true);
    expect(rows[0].online).toBe(true);
    expect(rows[0].signedOut).toBe(false);
  });

  // 收编行 + 账号侧中继离线 = 这台机器此刻真的够不着,不能因为本地有一行就报在线。
  it("an adopted row whose relay presence is gone is offline with a dead relay path", () => {
    const rows = mergeDeviceSources([lanDevice({ url: "" })], {
      known: true,
      devices: [accountDevice({ online: false })],
    });
    expect(rows[0].paths).toEqual([{ kind: "relay", state: "dead" }]);
    expect(rows[0].online).toBe(false);
  });

  it("marks a LAN-only device signed out when the account list is known", () => {
    const rows = mergeDeviceSources([lanDevice()], {
      known: true,
      devices: [],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].signedOut).toBe(true);
    expect(rows[0].account).toBeUndefined();
    expect(rows[0].paths).toEqual([{ kind: "lan", state: "in-use" }]);
  });

  // 「未登录账号」是一句断言:这台机器不在账号清单里。指纹为空的 LAN 行(还没握过手 /
  // 旧配对行)根本无从判断,accountByFp 也刻意不收空指纹键——拿空串去查必然 miss,
  // 于是一台**已登录**的机器被标成「未登录账号 · 其它设备看不到它」。缺少依据时不下结论。
  it("does not claim anything about a LAN row that carries no daemon fingerprint", () => {
    const rows = mergeDeviceSources([lanDevice({ daemonFingerprint: "" })], {
      known: true,
      devices: [accountDevice()],
    });
    const lanRow = rows.find((r) => r.lan?.id === 1);
    expect(lanRow?.account).toBeUndefined();
    expect(lanRow?.signedOut).toBe(false);
    // 这条 LAN 行没有指纹,连不上任何账号行 —— 于是那台账号设备照样自己成一行。
    // 猜它俩是同一台机器需要一个我们没有的依据,而猜错的代价是把一台确实
    // 在线的机器藏起来,正是这次要修的毛病。
    expect(rows.map((r) => r.key)).toEqual(["lan:1", "account:10"]);
  });

  it("does not mark signed out when the account list is unknown (not logged in)", () => {
    const rows = mergeDeviceSources([lanDevice()], {
      known: false,
      devices: [],
    });
    expect(rows[0].signedOut).toBe(false);
  });

  it("treats a daemon with no relay presence as a dead relay path", () => {
    const rows = mergeDeviceSources([lanDevice()], {
      known: true,
      devices: [accountDevice({ online: false })],
    });
    expect(rows[0].viaRelay).toBe(false);
    expect(rows[0].paths).toEqual([
      { kind: "lan", state: "in-use" },
      { kind: "relay", state: "dead" },
    ]);
  });

  // R15:「该行呈现它的可达路径而非凭据来源」。账号侧的 Status 是授权标志
  // (ACTIVE / REVOKED),不是可达性 —— 一台关机的机器账号行仍是 ACTIVE,
  // 拿 Status 当路径状态会让面板宣称一条通向关机机器的中转路径。
  it("does not claim a relay path from the account authorization flag alone", () => {
    const rows = mergeDeviceSources([lanDevice({ online: false })], {
      known: true,
      devices: [accountDevice({ status: 1, online: false })],
    });
    expect(rows[0].viaRelay).toBe(false);
    expect(rows[0].paths).toEqual([
      { kind: "lan", state: "dead" },
      { kind: "relay", state: "dead" },
    ]);
  });

  // 反向:授权已撤销但机器此刻仍挂在中转上 —— 路径标记跟随可达性,
  // 撤销后 daemon 无法续期在线登记,online 自然落回 false。
  it("reports a reachable relay path even when the account row is not ACTIVE", () => {
    const rows = mergeDeviceSources([lanDevice({ online: false })], {
      known: true,
      devices: [accountDevice({ status: 2, online: true })],
    });
    expect(rows[0].viaRelay).toBe(true);
    expect(rows[0].paths).toEqual([
      { kind: "lan", state: "dead" },
      { kind: "relay", state: "in-use" },
    ]);
  });

  it("keeps distinct rows per LAN fingerprint", () => {
    const rows = mergeDeviceSources(
      [
        lanDevice({ id: 1, daemonFingerprint: "fp-1" }),
        lanDevice({ id: 2, name: "pi", daemonFingerprint: "fp-2" }),
      ],
      { known: true, devices: [accountDevice()] },
    );
    expect(rows).toHaveLength(2);
    expect(rows.map((r) => r.name)).toEqual(["linux-srv", "pi"]);
  });

  // ── 账号独有的机器(按指纹全外连接)────────────────────────────────────────
  // 合并以 LAN 为左表做左连接时,一台只登记在账号里、本机从没 LAN 配对过的
  // agentred 一行都不产生 —— 用户在远端服务器上登录了同一个账号、中转也在线,
  // 面板却只看得见本机。两侧都要当左表。
  it("emits a row for an account-only agentred that was never paired over LAN", () => {
    const rows = mergeDeviceSources([], {
      known: true,
      devices: [accountDevice({ fingerprint: "fp-cloud", name: "cloud-box" })],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].name).toBe("cloud-box");
    expect(rows[0].account?.fingerprint).toBe("fp-cloud");
    // 没有本机配对行 —— 这一行在类型上就没有 LAN 来源。
    expect(rows[0].lan).toBeUndefined();
    // 只有中转一条可达路径。
    expect(rows[0].paths).toEqual([{ kind: "relay", state: "in-use" }]);
    expect(rows[0].viaRelay).toBe(true);
    expect(rows[0].online).toBe(true);
    // 「未登录账号」= 仅本机配对、账号清单里没有它。账号独有的行按定义不是未登录。
    expect(rows[0].signedOut).toBe(false);
  });

  it("keeps an account-only machine listed while its relay presence is gone", () => {
    const rows = mergeDeviceSources([], {
      known: true,
      devices: [
        accountDevice({
          fingerprint: "fp-cloud",
          name: "cloud-box",
          online: false,
        }),
      ],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].paths).toEqual([{ kind: "relay", state: "dead" }]);
    expect(rows[0].online).toBe(false);
    expect(rows[0].viaRelay).toBe(false);
    expect(rows[0].lastSeenAt).toBe(1_700_000_000_000);
  });

  it("produces one row per machine across LAN-only, both, and account-only", () => {
    const rows = mergeDeviceSources(
      [
        lanDevice({ id: 1, name: "linux-srv", daemonFingerprint: "fp-1" }),
        lanDevice({ id: 2, name: "pi", daemonFingerprint: "fp-lan-only" }),
      ],
      {
        known: true,
        devices: [
          accountDevice({ id: 10, fingerprint: "fp-1" }),
          accountDevice({
            id: 11,
            name: "cloud-box",
            fingerprint: "fp-acct-only",
          }),
        ],
      },
    );
    expect(rows.map((r) => r.name)).toEqual(["linux-srv", "pi", "cloud-box"]);
    expect(rows.map((r) => r.lan?.id)).toEqual([1, 2, undefined]);
    // 两边都有的那台只占一行,不因为参与合并而被复制成两行。
    expect(rows.filter((r) => r.account?.fingerprint === "fp-1")).toHaveLength(
      1,
    );
    expect(rows[1].signedOut).toBe(true);
    expect(rows[2].signedOut).toBe(false);
  });

  // 账号清单里 kind=desktop 的机器由 DesktopDeviceRow 单独成行(R19),
  // 合并结果里再产生一行就是同一台机器出现两次。
  it("leaves the account's desktop entries to their own row shape", () => {
    const rows = mergeDeviceSources([], {
      known: true,
      devices: [
        accountDevice({
          id: 12,
          kind: "desktop",
          name: "my-mac",
          fingerprint: "fp-desktop",
          isThisDevice: true,
        }),
      ],
    });
    expect(rows).toEqual([]);
  });

  // spec 2026-11-25「设备页」:agrctl login 登记的 cli 设备不参与派发,不进设备页。
  it("leaves the account's cli devices out of the device page", () => {
    const rows = mergeDeviceSources([], {
      known: true,
      devices: [
        accountDevice({
          id: 13,
          kind: "cli",
          name: "agrctl on laptop",
          fingerprint: "fp-cli",
        }),
      ],
    });
    expect(rows).toEqual([]);
  });

  // 配对行 id 与账号设备 ID 是两个自增序列,会撞号 —— 行键必须自带来源。
  it("gives LAN and account-only rows distinct keys when their ids collide", () => {
    const rows = mergeDeviceSources([lanDevice({ id: 10 })], {
      known: true,
      devices: [
        accountDevice({ id: 10, name: "cloud-box", fingerprint: "fp-cloud" }),
      ],
    });
    expect(rows).toHaveLength(2);
    expect(new Set(rows.map((r) => r.key)).size).toBe(2);
  });

  // 账号清单未知(未登录 / 拉取失败)时没有账号来源,一行都不该凭空多出来。
  it("adds no account-only rows when the account list is unknown", () => {
    const rows = mergeDeviceSources([lanDevice()], {
      known: false,
      devices: [],
    });
    expect(rows).toHaveLength(1);
    expect(rows[0].lan?.id).toBe(1);
  });
});

// D15：用户从这台桌面移除过的机器（按指纹的移除记录），即使还在账号里也不再以账号独有行出现。
describe("mergeDeviceSources with removed machines (D15)", () => {
  it("drops an account-only row whose fingerprint this desktop removed", () => {
    const rows = mergeDeviceSources(
      [],
      { known: true, devices: [accountDevice({ fingerprint: "fp-cloud" })] },
      ["fp-cloud"],
    );
    expect(rows).toEqual([]);
  });

  it("keeps account-only rows for machines that were never removed", () => {
    const rows = mergeDeviceSources(
      [],
      {
        known: true,
        devices: [
          accountDevice({ id: 21, fingerprint: "fp-cloud" }),
          accountDevice({ id: 22, name: "gpu-node", fingerprint: "fp-gpu" }),
        ],
      },
      ["fp-cloud"],
    );
    expect(rows.map((r) => r.name)).toEqual(["gpu-node"]);
  });

  it("still shows a live local row even if an older removal record shares its fingerprint", () => {
    const rows = mergeDeviceSources(
      [lanDevice({ daemonFingerprint: "fp-1" })],
      { known: true, devices: [accountDevice({ fingerprint: "fp-1" })] },
      ["fp-1"],
    );
    expect(rows).toHaveLength(1);
    expect(rows[0].lan?.id).toBe(1);
  });
});

describe("useRemoteDevices removed machines (D15)", () => {
  it("exposes only removed machines that are still in the account, named as the account names them", async () => {
    mockList.mockResolvedValue([]);
    mockServerList.mockResolvedValue([
      accountDevice({ id: 21, name: "cloud-box", fingerprint: "fp-cloud" }),
    ]);
    mockListRemoved.mockResolvedValue([
      { fingerprint: "fp-cloud", name: "old name" },
      { fingerprint: "fp-gone", name: "left the account" },
    ]);

    const { result } = renderHook(() => useRemoteDevices());

    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices).toEqual([]);
    expect(result.current.removedDevices).toEqual([
      { fingerprint: "fp-cloud", name: "cloud-box" },
    ]);
  });

  // 移除之后又亲手 LAN 配对回来的机器,存活行就是用户最新的意图:mergeDeviceSources
  // 照常把它显示在设备列表里。「已移除」入口收的是面板不再显示的那些机器,再把这一台
  // 列进去,同一台机器就在同一页上既是一行设备、又是一台「已移除」。
  it("leaves out a removed machine that this desktop has paired again", async () => {
    mockList.mockResolvedValue([lanDevice({ daemonFingerprint: "fp-cloud" })]);
    mockServerList.mockResolvedValue([
      accountDevice({ id: 21, name: "cloud-box", fingerprint: "fp-cloud" }),
    ]);
    mockListRemoved.mockResolvedValue([
      { fingerprint: "fp-cloud", name: "cloud-box" },
    ]);

    const { result } = renderHook(() => useRemoteDevices());

    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices).toHaveLength(1);
    expect(result.current.removedDevices).toEqual([]);
  });

  it("exposes no removed machines while the account list is unknown", async () => {
    mockList.mockResolvedValue([]);
    mockListRemoved.mockResolvedValue([
      { fingerprint: "fp-cloud", name: "cloud-box" },
    ]);

    const { result } = renderHook(() => useRemoteDevices());

    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.removedDevices).toEqual([]);
  });

  it("restore() calls the binding with the fingerprint, then reloads", async () => {
    mockList.mockResolvedValue([]);
    mockRestore.mockResolvedValue(undefined);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    const loadsBefore = mockList.mock.calls.length;

    await act(async () => {
      await result.current.restore("fp-cloud");
    });

    expect(mockRestore).toHaveBeenCalledWith("fp-cloud");
    expect(mockList.mock.calls.length).toBe(loadsBefore + 1);
  });
});

describe("useRemoteDevices", () => {
  it("moves an initial load failure to error and a successful retry to ready", async () => {
    mockList.mockRejectedValueOnce(new Error("list unavailable"));
    const { result } = renderHook(() => useRemoteDevices());

    await waitFor(() => expect(result.current.loadState).toBe("error"));
    expect(result.current.devices).toEqual([]);

    mockList.mockResolvedValueOnce([lanDevice()]);
    await act(async () => {
      await result.current.reload();
    });

    expect(result.current.loadState).toBe("ready");
    expect(result.current.devices).toHaveLength(1);
  });

  it("keeps existing devices ready when a background focus reload fails", async () => {
    mockList.mockResolvedValueOnce([lanDevice()]);
    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));

    mockList.mockRejectedValueOnce(new Error("refresh unavailable"));
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
      await Promise.resolve();
    });
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));

    expect(result.current.loadState).toBe("ready");
    expect(result.current.devices).toHaveLength(1);
    expect(result.current.devices[0].name).toBe("linux-srv");
  });

  it("keeps the newest result when overlapping reloads finish out of order", async () => {
    let resolveInitial!: (devices: DeviceView[]) => void;
    mockList
      .mockImplementationOnce(
        () =>
          new Promise<DeviceView[]>((resolve) => {
            resolveInitial = resolve;
          }),
      )
      .mockResolvedValueOnce([lanDevice({ id: 2, name: "newest" })]);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));

    await act(async () => {
      await result.current.reload();
    });
    expect(result.current.devices[0].name).toBe("newest");

    await act(async () => {
      resolveInitial([lanDevice({ name: "stale" })]);
      await Promise.resolve();
    });

    expect(result.current.devices[0].name).toBe("newest");
  });

  it("loads devices on mount", async () => {
    // url 必须写出来:它现在是「这一行有没有 LAN 路径」的标记,省略即表示收编行。
    mockList.mockResolvedValueOnce([{ id: 1, name: "a", url: "ws://a/rpc" }]);
    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices[0].name).toBe("a");
    // 未登录 → 无账号来源,单行只有 LAN 直连路径。
    expect(result.current.devices[0].paths).toEqual([
      { kind: "lan", state: "dead" },
    ]);
    expect(result.current.devices[0].signedOut).toBe(false);
  });

  it("reloads on window focus", async () => {
    mockList.mockResolvedValueOnce([]);
    renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    mockList.mockResolvedValueOnce([{ id: 2, name: "b" }]);
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
  });

  it("add() calls binding then reloads", async () => {
    mockList.mockResolvedValue([]);
    mockAdd.mockResolvedValueOnce({ id: 3, name: "c" });
    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    await act(async () => {
      await result.current.add({
        url: "ws://h/rpc",
        pairingCode: "ABC2DE",
        displayName: "c",
        tlsMode: "default",
        tlsCertPEM: "",
      });
    });
    expect(mockAdd).toHaveBeenCalled();
    expect(mockList).toHaveBeenCalledTimes(2);
  });

  it("merges remote.device.state events into devices by id", async () => {
    mockList.mockResolvedValueOnce([
      {
        id: 1,
        name: "a",
        url: "ws://a/rpc",
        online: false,
        lastSeenAt: 0,
        lastError: "",
      },
      {
        id: 2,
        name: "b",
        url: "ws://b/rpc",
        online: false,
        lastSeenAt: 0,
        lastError: "",
      },
    ]);
    const handlers: Record<string, (p: unknown) => void> = {};
    mockEventsOn.mockImplementation(
      (name: string, fn: (p: unknown) => void) => {
        handlers[name] = fn;
        return () => {};
      },
    );

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));

    await act(async () => {
      handlers["remote.device.state"]({
        id: 1,
        name: "a",
        online: true,
        lastSeenAt: 12345,
        lastError: "",
      });
    });

    const rowOf = (id: number) =>
      result.current.devices.find((d) => d.lan?.id === id);
    expect(rowOf(1)?.online).toBe(true);
    expect(rowOf(1)?.lastSeenAt).toBe(12345);
    // 在线态变化后路径重算:LAN 直连从 dead 翻成 in-use。
    expect(rowOf(1)?.paths).toEqual([{ kind: "lan", state: "in-use" }]);
    expect(rowOf(2)?.online).toBe(false);
  });

  it("ignores events for unknown id", async () => {
    mockList.mockResolvedValueOnce([
      { id: 1, name: "a", online: false, lastSeenAt: 0, lastError: "" },
    ]);
    const handlers: Record<string, (p: unknown) => void> = {};
    mockEventsOn.mockImplementation(
      (name: string, fn: (p: unknown) => void) => {
        handlers[name] = fn;
        return () => {};
      },
    );
    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    await act(async () => {
      handlers["remote.device.state"]({
        id: 999,
        name: "?",
        online: true,
        lastSeenAt: 1,
        lastError: "",
      });
    });
    expect(result.current.devices).toHaveLength(1);
    expect(result.current.devices[0].lan?.id).toBe(1);
  });
});

// 只靠账号存在的配对行(收编来的纯中转行、账号直连行)离开账号后,后端在那一行上标
// leftAccount;设备页不再把它列成一台配对设备。判据在后端,前端只照办。
describe("useRemoteDevices paired rows that left the account", () => {
  it("Given a paired row the backend marks as left the account, Then the page does not list it, and keeps the others", async () => {
    mockList.mockResolvedValue([
      lanDevice({
        id: 5,
        name: "gpu-node",
        url: "",
        daemonFingerprint: "fp-gpu",
        leftAccount: true,
      }),
      lanDevice({ id: 3, name: "lan-box", daemonFingerprint: "fp-lan" }),
    ]);
    mockServerList.mockResolvedValue([]);

    const { result } = renderHook(() => useRemoteDevices());

    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices.map((d) => d.name)).toEqual(["lan-box"]);
  });

  it("Given the same row is back in the account, When the page reloads, Then it is listed again", async () => {
    mockList
      .mockResolvedValueOnce([
        lanDevice({
          id: 5,
          name: "gpu-node",
          url: "",
          daemonFingerprint: "fp-gpu",
          leftAccount: true,
        }),
      ])
      .mockResolvedValue([
        lanDevice({
          id: 5,
          name: "gpu-node",
          url: "",
          daemonFingerprint: "fp-gpu",
        }),
      ]);
    mockServerList
      .mockResolvedValueOnce([])
      .mockResolvedValue([
        accountDevice({ id: 21, name: "gpu-node", fingerprint: "fp-gpu" }),
      ]);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices.map((d) => d.name)).toEqual([]);

    await act(async () => {
      await result.current.reload();
    });

    expect(result.current.devices.map((d) => d.name)).toEqual(["gpu-node"]);
  });

  // 后端的 leftAccount 按最近一次成功读到的账号清单判定,而读账号清单(ServerListDevices)
  // 正是刷新那份清单的地方:先读它,配对行才按这一轮的清单标,而不是上一轮的。
  it("reads the account list before the paired rows in each reload", async () => {
    const order: string[] = [];
    mockServerList.mockImplementation(async () => {
      order.push("account");
      return [];
    });
    mockList.mockImplementation(async () => {
      order.push("paired");
      return [];
    });

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));

    expect(order).toEqual(["account", "paired"]);
  });
});

// 账号设备集合在别处变化(一台已配对的 agentred 登录到同一个账号)时没有事件到前端:
// 设备页开着、账号清单已知时按间隔重拉,不必等用户切走窗口再切回。
describe("useRemoteDevices account list refresh while the page is open", () => {
  const setVisibility = (state: DocumentVisibilityState) => {
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => state,
    });
  };

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    setVisibility("visible");
  });
  afterEach(() => {
    vi.useRealTimers();
    setVisibility("visible");
  });

  it("Given a paired agentred not yet in the account list, When it logs into the account, Then its row stops saying signed out without a focus event", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    mockServerList.mockReset();
    mockServerList.mockResolvedValueOnce([]);
    mockServerList.mockResolvedValue([accountDevice()]);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    expect(result.current.devices[0].signedOut).toBe(true);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });

    await waitFor(() =>
      expect(result.current.devices[0].signedOut).toBe(false),
    );
  });

  it("Given the window is hidden, Then it does not poll, and becoming visible again reloads", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    mockServerList.mockReset();
    mockServerList.mockResolvedValue([]);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    const calls = mockServerList.mock.calls.length;

    setVisibility("hidden");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(90_000);
    });
    expect(mockServerList).toHaveBeenCalledTimes(calls);

    setVisibility("visible");
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(mockServerList).toHaveBeenCalledTimes(calls + 1),
    );
  });

  it("Given the account list is unknown (not logged in), Then it does not poll", async () => {
    mockList.mockResolvedValue([lanDevice()]);

    const { result } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(result.current.loadState).toBe("ready"));
    const calls = mockServerList.mock.calls.length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(90_000);
    });
    expect(mockServerList).toHaveBeenCalledTimes(calls);
  });
});

// server 的设备上线通知、以及账号通道每次（重）连成功，都要求在打开的设备页上立刻
// 重读一次。连续几条通知只重读一次；重读期间又来一条，要在那次之后再来一次（正在读
// 的可能是旧数据）。窗口不可见时什么都不做——重新可见本身就会重读。
describe("useRemoteDevices device list changed event", () => {
  const EVENT = "remote.devices.changed";
  const setVisibility = (state: DocumentVisibilityState) => {
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => state,
    });
  };
  let handlers: Record<string, (payload?: unknown) => void>;
  let offs: Record<string, ReturnType<typeof vi.fn>>;

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    setVisibility("visible");
    handlers = {};
    offs = {};
    mockEventsOn.mockImplementation(
      (name: string, fn: (payload?: unknown) => void) => {
        handlers[name] = fn;
        offs[name] = vi.fn();
        return offs[name];
      },
    );
  });
  afterEach(() => {
    vi.useRealTimers();
    setVisibility("visible");
  });

  it("Given several events close together, Then it reloads once after a short delay", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    const before = mockList.mock.calls.length;

    act(() => {
      handlers[EVENT]();
      handlers[EVENT]();
      handlers[EVENT]();
    });
    expect(mockList).toHaveBeenCalledTimes(before);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(before + 1));

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(mockList).toHaveBeenCalledTimes(before + 1);
  });

  it("Given an event while a reload is running, Then it reloads once more after it", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    const before = mockList.mock.calls.length;

    let resolveRunning!: (devices: DeviceView[]) => void;
    mockList.mockImplementationOnce(
      () =>
        new Promise<DeviceView[]>((resolve) => {
          resolveRunning = resolve;
        }),
    );

    act(() => {
      handlers[EVENT]();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(mockList).toHaveBeenCalledTimes(before + 1);

    // 加载还挂着时又来一条：不能并行，也不能丢。
    act(() => {
      handlers[EVENT]();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(mockList).toHaveBeenCalledTimes(before + 1);

    await act(async () => {
      resolveRunning([lanDevice()]);
      await Promise.resolve();
      await vi.advanceTimersByTimeAsync(1000);
    });
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(before + 2));
  });

  it("Given the page is hidden, Then it does nothing until it is visible again", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    const before = mockList.mock.calls.length;

    setVisibility("hidden");
    act(() => {
      handlers[EVENT]();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(mockList).toHaveBeenCalledTimes(before);
  });

  it("Given a pending event when the page unmounts, Then it clears the timer and unsubscribes", async () => {
    mockList.mockResolvedValue([lanDevice()]);
    const { unmount } = renderHook(() => useRemoteDevices());
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    const before = mockList.mock.calls.length;

    act(() => {
      handlers[EVENT]();
    });
    unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(mockList).toHaveBeenCalledTimes(before);
    expect(offs[EVENT]).toHaveBeenCalledTimes(1);
  });
});
