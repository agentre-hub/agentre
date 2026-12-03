import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import {
  RemoteDeviceList,
  RemoteDeviceAdd,
  RemoteDeviceRemove,
  RemoteDeviceUpdateTLS,
  RemoteDeviceRefresh,
  RemoteDeviceRename,
  RemoteDeviceListRemoved,
  RemoteDeviceRestore,
  ServerListDevices,
} from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";
import type {
  remote_device_svc,
  server_svc,
} from "../../../../wailsjs/go/models";

export type DeviceView = remote_device_svc.DeviceView;
export type AddRequest = remote_device_svc.AddRequest;

/** 一台被用户从这台桌面移除过、仍在账号里的机器（D15），名字取账号清单里的当前名字。 */
export type RemovedDeviceView = { fingerprint: string; name: string };

// ── R15 可达路径 ─────────────────────────────────────────────────────────────
// 一行一台机器:LAN 配对与账号归属两来源按设备指纹合并。该行呈现「可达路径」
// 而非凭据来源 —— 直连(LAN)与中转(账号)各自是一条路径。

export type PathKind = "lan" | "relay";
/** 路径状态:在用(高亮)/ 可用(存在但非当前在用)/ 失效(试过但不可达)。 */
export type PathState = "in-use" | "available" | "dead";

export type DevicePath = {
  kind: PathKind;
  state: PathState;
};

/** 账号来源。known=false 表示桌面未登录或没拉到清单 —— 此时无法判定「未登录账号」。 */
export type AccountSource = {
  known: boolean;
  devices: server_svc.Device[];
};

/** 一行设备里两种来源共有的部分。 */
type DeviceRowBase = {
  /**
   * 列表键。配对行 id 与账号设备 ID 是两个各自自增的序列,会撞号,
   * 所以键自带来源前缀。
   */
  key: string;
  name: string;
  /** 这台机器此刻有没有一条在用的可达路径。 */
  online: boolean;
  lastSeenAt: number;
  /** 可达路径 chips。 */
  paths: DevicePath[];
  /** 未登录账号:仅本机配对、账号清单里没有这台机器的指纹(且清单已知)。 */
  signedOut: boolean;
  /** true → 主地址位显示「经中转」而非 LAN url(中转路径在用)。 */
  viaRelay: boolean;
};

/**
 * 有本机 LAN 配对行(paired_agentreds)的一行。TLS 信任、LAN 地址,以及刷新直连 /
 * 改名 / 改 TLS / 删配对这组动作,作用的都是 lan 这一行。
 */
export type LanDeviceRow = DeviceRowBase & {
  lan: DeviceView;
  /** 账号来源的设备(指纹匹配);undefined = 这台机器还没登录到账号。 */
  account?: server_svc.Device;
};

/** 账号独有的一行:账号清单里有、本机没有配对行 —— 中转是它唯一一条路径。 */
export type AccountDeviceRow = DeviceRowBase & {
  lan?: undefined;
  account: server_svc.Device;
};

/** 合并后的一行设备。lan 在不在,就是这一行有没有 LAN 来源。 */
export type DeviceRowModel = LanDeviceRow | AccountDeviceRow;

/**
 * 按设备指纹把两个来源合成「一行一台机器」:LAN 独有、两边都有、账号独有
 * 三种都产生行(全外连接)。以 LAN 为左表做左连接会漏掉最后一种 —— 一台
 * 只登记在账号里、本机从没配对过的 agentred 就整台看不见。
 *
 * removedFingerprints 是用户从这台桌面移除过的机器(D15):它们即使还在账号里也不产生
 * 账号独有行。本机还有存活配对行的指纹照常显示 —— 移除之后又亲手配对回来的机器,存活行
 * 就是用户最新的意图。
 */
export function mergeDeviceSources(
  lan: DeviceView[],
  account: AccountSource,
  removedFingerprints: readonly string[] = [],
): DeviceRowModel[] {
  const removed = new Set(removedFingerprints);
  const accountByFp = new Map<string, server_svc.Device>();
  for (const d of account.devices) {
    if (d.fingerprint && !accountByFp.has(d.fingerprint)) {
      accountByFp.set(d.fingerprint, d);
    }
  }
  const claimedFingerprints = new Set<string>();
  const rows: DeviceRowModel[] = lan.map((d) => {
    const acc = accountByFp.get(d.daemonFingerprint);
    if (acc) claimedFingerprints.add(d.daemonFingerprint);
    // url 为空 = 后端收编自账号的行(paired_agentred_entity.IsRelayOnly):本机有一行
    // 记录(它正是让这台机器能被选成「运行设备」的东西),但**没有** LAN 路径。画一条
    // 直连 chip 会把「本机从没配对过它」说成「直连在用」。
    const relayOnly = !d.url;
    const online = d.online;
    const paths: DevicePath[] = relayOnly
      ? []
      : [{ kind: "lan", state: online ? "in-use" : "dead" }];
    let relayInUse = false;
    if (relayOnly) {
      const relayReachable = acc?.online ?? false;
      relayInUse = relayReachable;
      paths.push({ kind: "relay", state: relayReachable ? "in-use" : "dead" });
    } else if (acc) {
      // 中转路径是否可达,取 daemon 在 server 上的中继在线登记(R20),
      // 而不是账号侧的授权标志 —— R15 要求这一行呈现「可达路径」而非
      // 「凭据来源」。授权被撤销的机器无法再续期在线登记,Online 会自行落回 false。
      const relayReachable = acc.online;
      relayInUse = relayReachable && !online;
      paths.push({
        kind: "relay",
        state: relayReachable ? (online ? "available" : "in-use") : "dead",
      });
    }
    return {
      key: `lan:${d.id}`,
      name: d.name,
      // 收编行没有 LAN 握手,d.online(由 last_seen_at 推出)对它没有意义:
      // 它是否可达完全取决于账号侧的中继登记。
      online: relayOnly ? relayInUse : online || relayInUse,
      lastSeenAt: d.lastSeenAt,
      lan: d,
      account: acc,
      paths,
      // 指纹为空的 LAN 行无从与账号清单对照(accountByFp 也不收空键),缺少依据时
      // 不下「未登录账号」的结论 —— 否则一台已登录的机器会被标成别人看不到它。
      signedOut: account.known && !!d.daemonFingerprint && acc == null,
      viaRelay: relayInUse,
    };
  });

  // 账号独有:账号清单里有、没有任何配对行匹配这个指纹。accountByFp 已按指纹
  // 去重、且不收空指纹 —— 没有指纹的账号行既无从与 LAN 对照,也无从经中转寻址。
  for (const acc of accountByFp.values()) {
    if (claimedFingerprints.has(acc.fingerprint)) continue;
    if (removed.has(acc.fingerprint)) continue;
    // kind=desktop 的机器由 DesktopDeviceRow 单独成行(R19),这里再出一行
    // 就是同一台机器在面板上出现两次。cli 设备(agrctl login)不参与派发,
    // 不进设备页(spec 2026-11-25「设备页」)。
    if (acc.kind === "desktop" || acc.kind === "cli") continue;
    const relayReachable = acc.online;
    rows.push({
      key: `account:${acc.id}`,
      name: acc.name || acc.fingerprint,
      online: relayReachable,
      lastSeenAt: acc.lastSeenAt,
      account: acc,
      // 没有配对行 → 没有 LAN 路径,中转是唯一一条。
      paths: [{ kind: "relay", state: relayReachable ? "in-use" : "dead" }],
      // 它就在账号清单里,按定义不是未登录。
      signedOut: false,
      viaRelay: relayReachable,
    });
  }

  return rows;
}

type StateEvent = {
  id: number;
  name: string;
  online: boolean;
  lastSeenAt: number;
  lastError: string;
};

const EVENT_NAME = "remote.device.state";

/**
 * 「设备清单可能变了」，不带 payload：心跳带回新的版本或系统、账号里有设备上线、配对或
 * 移除、账号通道（重）连上。名字与 Go 侧 remote_device_svc.DevicesChangedEvent 一字不差。
 */
export const DEVICE_LIST_CHANGED_EVENT = "remote.devices.changed";

/** 连续几条通知合并成一次重读的尾随延迟。 */
const DEVICE_LIST_RELOAD_DELAY_MS = 150;

/**
 * 账号清单已知、窗口可见时重拉一次的间隔。账号设备集合在别处变化(一台已配对的 agentred
 * 登录到同一个账号、上线)时桌面端没有事件交到前端,不重拉的话那一行会一直停在「未登录
 * 账号」,直到用户切走窗口再切回。
 */
export const ACCOUNT_LIST_POLL_MS = 20_000;

export type RemoteDevicesLoadState = "loading" | "error" | "ready";

export function useRemoteDevices() {
  const [lanDevices, setLanDevices] = useState<DeviceView[]>([]);
  const [removed, setRemoved] = useState<remote_device_svc.RemovedDevice[]>([]);
  const [account, setAccount] = useState<AccountSource>({
    known: false,
    devices: [],
  });
  const [loadState, setLoadState] = useState<RemoteDevicesLoadState>("loading");
  const hasLoaded = useRef(false);
  const reloadSequence = useRef(0);

  // 合并后的行 = LAN 来源 + 账号来源。在线态事件只改 LAN 来源,merge 重算路径。
  const devices = useMemo(
    () =>
      mergeDeviceSources(
        lanDevices,
        account,
        removed.map((r) => r.fingerprint),
      ),
    [lanDevices, account, removed],
  );

  // 「已移除」入口只列仍在账号里的机器:不在账号里的,面板本来就看不到它,也无从经收编
  // 请回来(再 LAN 配对一次才是它的路)。账号清单未知时一台都不列。
  //
  // 本机还有存活配对行的指纹同样不列:移除之后又亲手 LAN 配对回来的机器,设备列表里
  // 就有它那一行(mergeDeviceSources 认同一条规则 —— 存活行是用户最新的意图)。这个
  // 入口收的是面板不再显示的机器,把它也列进来,同一台机器会在同一页上既是一行设备、
  // 又是一台等着「恢复」的已移除机器。
  const removedDevices = useMemo<RemovedDeviceView[]>(() => {
    if (!account.known) return [];
    const accountByFp = new Map(
      account.devices.map((d) => [d.fingerprint, d] as const),
    );
    const pairedAgain = new Set(
      lanDevices.map((d) => d.daemonFingerprint).filter(Boolean),
    );
    return removed.flatMap((r) => {
      if (pairedAgain.has(r.fingerprint)) return [];
      const acc = accountByFp.get(r.fingerprint);
      return acc
        ? [{ fingerprint: r.fingerprint, name: acc.name || r.name }]
        : [];
    });
  }, [account, lanDevices, removed]);

  const reload = useCallback(async () => {
    const sequence = ++reloadSequence.current;
    if (!hasLoaded.current) setLoadState("loading");

    try {
      // 账号来源:未登录时 ServerListDevices 本地即返回 ErrNotLoggedIn(known=false,
      // 不判未登录);已登录但拉取失败(服务器离线)同样 known=false,不把每台都误标未登录。
      // 先读它:后端按最近一次成功读到的账号清单给配对行标 leftAccount,这一轮的清单
      // 要先记下,配对行才不按上一轮的判。
      let acc: AccountSource;
      try {
        const accountList = (await ServerListDevices()) ?? [];
        acc = { known: true, devices: accountList };
      } catch {
        acc = { known: false, devices: [] };
      }
      const [listResult, removedResult] = await Promise.all([
        RemoteDeviceList(),
        RemoteDeviceListRemoved(),
      ]);
      // 只靠账号存在、已离开账号的配对行不再是一台配对设备(判据在后端)。
      const list = (listResult ?? []).filter((d) => !d.leftAccount);
      const removedList = removedResult ?? [];
      if (sequence !== reloadSequence.current) return;
      setLanDevices(list);
      setRemoved(removedList);
      setAccount(acc);
      hasLoaded.current = true;
      setLoadState("ready");
    } catch (error) {
      if (sequence === reloadSequence.current && !hasLoaded.current) {
        setLoadState("error");
      }
      throw error;
    }
  }, []);

  useEffect(() => {
    void reload().catch(() => {});
  }, [reload]);

  useEffect(() => {
    const off = EventsOn(EVENT_NAME, (payload: unknown) => {
      const ev = payload as StateEvent;
      setLanDevices((prev) =>
        prev.map((d) =>
          d.id === ev.id
            ? {
                ...d,
                name: ev.name || d.name,
                online: ev.online,
                lastSeenAt: ev.lastSeenAt,
                lastError: ev.lastError,
              }
            : d,
        ),
      );
    });
    const onFocus = () => {
      void reload().catch(() => {});
    };
    window.addEventListener("focus", onFocus);
    // 切回可见与聚焦是同一件事:窗口被盖住期间错过的变化,一露面就补上。
    const onVisibility = () => {
      if (document.visibilityState === "visible") void reload().catch(() => {});
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      off?.();
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [reload]);

  // 设备清单可能变了（见 DEVICE_LIST_CHANGED_EVENT）：重读一次。几条通知挨在一起
  // 合并成一次；重读期间又来一条，就在这次之后再来一次——正在读的可能是旧数据。
  // 窗口不可见时什么都不做：重新可见本身就会重读。
  useEffect(() => {
    let timer: number | undefined;
    let running = false;
    let pending = false;
    let stopped = false;

    const clearTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
    };

    const run = () => {
      if (stopped) return;
      running = true;
      pending = false;
      void reload()
        .catch(() => {})
        .finally(() => {
          running = false;
          if (stopped) return;
          if (pending) {
            pending = false;
            schedule();
          }
        });
    };

    const schedule = () => {
      if (stopped) return;
      clearTimer();
      timer = window.setTimeout(() => {
        timer = undefined;
        if (stopped) return;
        if (document.visibilityState !== "visible") {
          pending = false;
          return;
        }
        if (running) {
          pending = true;
          return;
        }
        run();
      }, DEVICE_LIST_RELOAD_DELAY_MS);
    };

    const off = EventsOn(DEVICE_LIST_CHANGED_EVENT, schedule);

    return () => {
      stopped = true;
      clearTimer();
      off?.();
    };
  }, [reload]);

  // 未登录(清单未知)时账号那一侧没有可变的东西,不轮询;窗口不可见时也不轮询。
  useEffect(() => {
    if (!account.known) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void reload().catch(() => {});
    }, ACCOUNT_LIST_POLL_MS);
    return () => window.clearInterval(timer);
  }, [account.known, reload]);

  return {
    devices,
    removedDevices,
    accountDevices: account.devices,
    loadState,
    reload,
    add: async (req: AddRequest) => {
      await RemoteDeviceAdd(req);
      await reload();
    },
    /**
     * 解除配对。本机一定删;交回的 agentredStillPaired 说明那台 agentred 连不上或拒绝了,
     * 它那边仍留着这台电脑的配对。
     */
    remove: async (id: number) => {
      const result = await RemoteDeviceRemove(id);
      await reload();
      return { agentredStillPaired: result?.agentredStillPaired ?? false };
    },
    restore: async (fingerprint: string) => {
      await RemoteDeviceRestore(fingerprint);
      await reload();
    },
    updateTLS: async (id: number, mode: string, pem: string) => {
      await RemoteDeviceUpdateTLS(id, mode, pem);
      await reload();
    },
    rename: async (id: number, name: string) => {
      await RemoteDeviceRename(id, name);
      await reload();
    },
    refresh: async (id: number) => {
      const v = await RemoteDeviceRefresh(id);
      setLanDevices((prev) => prev.map((x) => (x.id === id ? (v ?? x) : x)));
    },
  };
}
