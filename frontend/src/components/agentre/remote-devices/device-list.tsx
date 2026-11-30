// 设置 › 设备页的设备列表（spec 2026-11-25「设备页」）：这台电脑、其它桌面端与 agentred
// 同列，顺序即账号设备顺序、可拖动；「在这台电脑上，本机始终排第一」开着时本机固定在
// 第一位、不可拖动。每一行是共享包的 DeviceListRow（经 DeviceRow / DesktopDeviceRow 接上
// 这台桌面端独有的配对操作与会话列表），展开看设备情况。
import { useState } from "react";
import { useTranslation } from "react-i18next";

import {
  DeviceLocalFirstSwitch,
  DeviceSortableList,
  SortableDevice,
  deviceLabels,
  moveDeviceOrder,
  useUiTranslation,
  type DeviceDetailPorts,
  type DeviceRowDragBinding,
} from "@agentre-hub/agentre-ui";

import type { server_svc } from "../../../../wailsjs/go/models";

import { DesktopDeviceRow } from "./desktop-device-row";
import type { DeviceEntry } from "./device-entries";
import { DeviceRow, type DeviceRowActions } from "./device-row";
import type { useDevicePage } from "./use-device-page";
import type { DeviceRowModel } from "./use-remote-devices";

type DevicePage = ReturnType<typeof useDevicePage>;

type Props = {
  entries: DeviceEntry[];
  page: DevicePage;
  now: number;
  latestVersion?: string;
  /** 一台 agentred 行上的配对操作（改名、删除、TLS…）；没有配对行时为 undefined。 */
  actionsFor: (row: DeviceRowModel) => DeviceRowActions | undefined;
  /** 展开着的行（按指纹；没有指纹的配对行按行键）。 */
  expanded: ReadonlySet<string>;
  onExpandedChange: (key: string, open: boolean) => void;
  /** 行根节点登记（设备页据此把「各设备上」点过来的那台滚进视野）。 */
  registerRow: (fingerprint: string, node: HTMLElement | null) => void;
};

export function DeviceList({
  entries,
  page,
  now,
  latestVersion,
  actionsFor,
  expanded,
  onExpandedChange,
  registerRow,
}: Props) {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const [announcement, setAnnouncement] = useState("");
  const {
    refreshFacts,
    saveLabels,
    getCLIPath,
    setCLIPath,
    setProjectPath,
    setHeldProjectPath,
    reorder,
  } = page;

  const pinnedFP =
    page.localFirst && page.prefs !== null
      ? entries.find((e) => e.type === "self")?.fingerprint
      : undefined;
  // 账号设备顺序里的设备，按显示顺序（本机优先开着时本机在最前）。
  const order = entries.filter((e) => e.reorderable).map((e) => e.fingerprint);
  const sortableIDs = order.filter((fp) => fp !== pinnedFP);

  // 账号设备顺序里的设备都有偏好与覆盖可写；每台都能叫来重探（这台电脑就地重探，已配对的
  // agentred 经配对连接，其余经账号中继）。项目路径能在这里改的：这台电脑的（projects.path），
  // 与已配对 agentred 的（这台桌面端的项目位置表，agentred 不上报路径）；别的桌面端的本机
  // 路径存在它自己那里。
  const portsFor = (entry: DeviceEntry): DeviceDetailPorts => {
    const fp = entry.fingerprint;
    const ports: DeviceDetailPorts = {
      engineName: (syncId) => page.engineNames.get(syncId),
      projectName: (syncId) => page.projects.get(syncId)?.name,
    };
    if (fp !== "") ports.refresh = () => refreshFacts(fp);
    if (entry.type === "self" && fp !== "") {
      ports.projectPaths = {
        set: (projectSyncId, path) => setProjectPath(fp, projectSyncId, path),
      };
    }
    if (entry.type === "agentred" && entry.row.lan && fp !== "") {
      const pairedId = entry.row.lan.id;
      ports.projectPaths = {
        set: (projectSyncId, path) =>
          setHeldProjectPath(pairedId, projectSyncId, path),
        rows: page.heldPaths.get(fp) ?? [],
        projects: [...page.projects].map(([syncId, p]) => ({
          syncId,
          name: p.name,
        })),
      };
    }
    if (!entry.reorderable) return ports;
    return {
      ...ports,
      saveLabels: (labels) => saveLabels(fp, labels),
      cliPaths: {
        get: (runtime) => getCLIPath(fp, runtime),
        set: (runtime, path) => setCLIPath(fp, runtime, path),
      },
    };
  };

  const labels = deviceLabels(entries, (entry) => {
    const name =
      entry.type === "agentred"
        ? entry.row.name
        : entry.type === "self"
          ? selfDevice(entry.fingerprint, entry.account, page.self, t).name ||
            entry.fingerprint
          : entry.account.name || entry.account.fingerprint;
    return {
      fingerprint: entry.fingerprint,
      name,
      kind: entry.type === "agentred" ? "agentred" : "desktop",
    };
  });

  const move = (from: number, to: number) => {
    const next = moveDeviceOrder(order, from, to, pinnedFP);
    if (next === order) return;
    setAnnouncement(
      uiT("devices.order.moved", { position: to + 1, total: next.length }),
    );
    void reorder([...next]).catch(() => {});
  };
  const moveByID = (fromID: string, toID: string) =>
    move(order.indexOf(fromID), order.indexOf(toID));

  const renderEntry = (entry: DeviceEntry, drag?: DeviceRowDragBinding) => {
    const fp = entry.fingerprint;
    // 还没握过手的配对行没有指纹，只能按行键区分展开态。
    const rowKey =
      entry.type === "agentred" ? entry.row.key : `${entry.type}:${fp}`;
    const expandKey = fp || rowKey;
    const index = order.indexOf(fp);
    const reorderProps =
      drag !== undefined && index >= 0
        ? {
            drag,
            onMoveUp: index > 0 ? () => move(index, index - 1) : undefined,
            onMoveDown:
              index < order.length - 1
                ? () => move(index, index + 1)
                : undefined,
          }
        : {};
    const common = {
      now,
      label: labels(entry),
      labels: entry.labels,
      facts: entry.facts,
      expanded: expanded.has(expandKey),
      onExpandedChange: (open: boolean) => onExpandedChange(expandKey, open),
      detail: portsFor(entry),
      ...reorderProps,
    };
    const body =
      entry.type === "agentred" ? (
        <DeviceRow
          device={entry.row}
          actions={actionsFor(entry.row)}
          latestVersion={latestVersion}
          {...common}
        />
      ) : entry.type === "desktop" ? (
        <DesktopDeviceRow device={entry.account} {...common} />
      ) : (
        <DesktopDeviceRow
          device={selfDevice(entry.fingerprint, entry.account, page.self, t)}
          pinned={fp === pinnedFP}
          {...common}
        />
      );
    return (
      <div key={rowKey} ref={(node) => registerRow(fp, node)}>
        {body}
      </div>
    );
  };

  // 可拖动的设备连成一段放进 DndContext：账号设备顺序里的设备在 entries 里本来就排在
  // 最前（本机固定时本机在它们之前），不在顺序里的行接在后面。
  const sortableSet = new Set(sortableIDs);
  const head = entries.filter((e) => pinnedFP && e.fingerprint === pinnedFP);
  const sortableEntries = entries.filter(
    (e) => e.reorderable && sortableSet.has(e.fingerprint),
  );
  const tail = entries.filter(
    (e) => !head.includes(e) && !sortableEntries.includes(e),
  );

  return (
    <div className="flex flex-col gap-2">
      {page.prefs !== null ? (
        <DeviceLocalFirstSwitch
          checked={page.localFirst}
          onCheckedChange={(on) => void page.setLocalFirst(on).catch(() => {})}
        />
      ) : null}
      {head.map((e) => renderEntry(e))}
      {sortableEntries.length > 0 ? (
        <DeviceSortableList ids={sortableIDs} onMove={moveByID}>
          {sortableEntries.map((e) => (
            <SortableDevice key={e.fingerprint} id={e.fingerprint}>
              {(drag) => renderEntry(e, drag)}
            </SortableDevice>
          ))}
        </DeviceSortableList>
      ) : null}
      {tail.map((e) => renderEntry(e))}
      <p role="status" data-testid="device-order-announcer" className="sr-only">
        {announcement}
      </p>
    </div>
  );
}

/**
 * 本机那一行：账号清单里有就用它（名字、版本、系统）；未登录账号时叫「本机」，版本与系统
 * 取自这台桌面端自己。
 */
function selfDevice(
  fingerprint: string,
  account: server_svc.Device | undefined,
  self: DevicePage["self"],
  t: (key: string) => string,
): server_svc.Device {
  if (account) return { ...account, isThisDevice: true };
  return {
    id: 0,
    name: t("remoteDevices.thisDevice"),
    kind: "desktop",
    platform: self.platform,
    version: self.version,
    fingerprint,
    lastSeenAt: 0,
    status: 0,
    online: true,
    isThisDevice: true,
  };
}
