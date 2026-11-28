// 设备页的行序（spec 2026-11-25「设备页」）：这台电脑、其它桌面端、agentred 同列，不含 cli。
//
// 顺序的唯一来源是账号设备顺序（ListDevicePrefs，已按「本机始终排第一」排好）；它目前只认
// 本机与已配对的 agentred，所以只有这些行能拖。还没进顺序的 agentred 行（账号独有、没有指纹
// 的配对行）接在后面，账号里的其它桌面端再接在最后——它们都不能拖。
import type {
  device_facts_svc,
  device_pref_svc,
  server_svc,
} from "../../../../wailsjs/go/models";

import type { AccountSource, DeviceRowModel } from "./use-remote-devices";

type EntryBase = {
  fingerprint: string;
  /** 在账号设备顺序里、可以拖动的行。 */
  reorderable: boolean;
  labels: string[];
  facts?: device_facts_svc.DeviceFactsView;
};

export type SelfDeviceEntry = EntryBase & {
  type: "self";
  /** 账号设备清单里本机那一行；未登录账号时没有。 */
  account?: server_svc.Device;
};

export type AgentredDeviceEntry = EntryBase & {
  type: "agentred";
  row: DeviceRowModel;
};

export type DesktopDeviceEntry = EntryBase & {
  type: "desktop";
  account: server_svc.Device;
};

export type DeviceEntry =
  | SelfDeviceEntry
  | AgentredDeviceEntry
  | DesktopDeviceEntry;

export type ComposeDeviceEntriesInput = {
  /** 账号设备顺序；null = 没读到（此时用 selfFingerprint 摆本机，什么都不能拖）。 */
  prefs: device_pref_svc.DeviceItem[] | null;
  selfFingerprint?: string;
  /** LAN 配对与账号 agentred 合并后的行（mergeDeviceSources）。 */
  rows: DeviceRowModel[];
  account: AccountSource;
  facts: device_facts_svc.DeviceFactsView[];
};

function rowFingerprint(row: DeviceRowModel): string {
  return row.lan?.daemonFingerprint || row.account?.fingerprint || "";
}

export function composeDeviceEntries(
  input: ComposeDeviceEntriesInput,
): DeviceEntry[] {
  const factsByFP = new Map<string, device_facts_svc.DeviceFactsView>();
  for (const f of input.facts) {
    if (f.fingerprint) factsByFP.set(f.fingerprint, f);
  }
  const knownSelfFP =
    input.prefs?.find((p) => p.isSelf)?.fingerprint ?? input.selfFingerprint;
  const selfAccount = input.account.known
    ? input.account.devices.find(
        (d) =>
          d.isThisDevice || (!!knownSelfFP && d.fingerprint === knownSelfFP),
      )
    : undefined;
  const selfFP = knownSelfFP || selfAccount?.fingerprint || "";
  const ordered = input.prefs !== null;

  const entries: DeviceEntry[] = [];
  const placedRows = new Set<DeviceRowModel>();
  const selfEntry = (labels: string[]): SelfDeviceEntry => ({
    type: "self",
    fingerprint: selfFP,
    reorderable: ordered,
    labels,
    facts: factsByFP.get(selfFP),
    account: selfAccount,
  });

  if (input.prefs) {
    for (const p of input.prefs) {
      if (p.isSelf) {
        entries.push(selfEntry(p.labels ?? []));
        continue;
      }
      const row = input.rows.find(
        (r) => !placedRows.has(r) && rowFingerprint(r) === p.fingerprint,
      );
      if (!row) continue;
      placedRows.add(row);
      entries.push({
        type: "agentred",
        fingerprint: p.fingerprint,
        reorderable: true,
        labels: p.labels ?? [],
        facts: factsByFP.get(p.fingerprint),
        row,
      });
    }
  }
  if (!entries.some((e) => e.type === "self") && selfFP !== "") {
    entries.unshift(selfEntry([]));
  }

  for (const row of input.rows) {
    if (placedRows.has(row)) continue;
    const fingerprint = rowFingerprint(row);
    entries.push({
      type: "agentred",
      fingerprint,
      reorderable: false,
      labels: [],
      facts: fingerprint ? factsByFP.get(fingerprint) : undefined,
      row,
    });
  }

  if (input.account.known) {
    for (const d of input.account.devices) {
      if (d.kind !== "desktop" || d === selfAccount) continue;
      entries.push({
        type: "desktop",
        fingerprint: d.fingerprint,
        reorderable: false,
        labels: [],
        facts: factsByFP.get(d.fingerprint),
        account: d,
      });
    }
  }
  return entries;
}
