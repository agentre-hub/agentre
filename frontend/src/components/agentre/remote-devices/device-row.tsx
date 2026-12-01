// frontend/src/components/agentre/remote-devices/device-row.tsx
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";

import {
  Badge,
  Button,
  copyTextWithToast,
  DeviceListRow,
  formatRelativeTime,
  type DeviceDetailPorts,
  type DeviceLabelParts,
  type DeviceListItemView,
  type DeviceRowDragBinding,
} from "@agentre-hub/agentre-ui";
import { cn } from "@agentre-hub/agentre-ui";

import type { device_facts_svc } from "../../../../wailsjs/go/models";

import { useUpdateStore } from "@/stores/update-store";

import { agentredVersionState, isProtocolRefusal } from "./agentred-version";
import { DeviceActionMenu } from "./device-action-menu";
import {
  ProtocolMismatch,
  VersionBadge,
  versionLabel,
} from "./device-row-version";
import {
  ActiveTurnsConfirm,
  UpgradeStatus,
  upgradeMenuItem,
  upgradeOwnsFeedback,
} from "./device-row-upgrade";
import { DevicePortForward } from "./device-port-forward";
import { friendlyLastError } from "./format";
import { useDeviceUpgrade } from "./use-device-upgrade";
import type { DevicePath, DeviceRowModel } from "./use-remote-devices";

/** 作用在 LAN 配对行(paired_agentreds)上的那组动作。 */
export type DeviceRowActions = {
  /**
   * 「刷新直连」与「TLS 信任」两项只在这一行真的有 LAN 地址时才给得出来:
   * 账号收编来的行(IsRelayOnly)也有配对行,但没有可拨的地址、也没有可信任的直连
   * 端点 —— 给了只会点出一个无意义的失败。不传就不画。
   */
  onRefresh?: () => void;
  onRename: () => void;
  onEditTLS?: () => void;
  onRemove: () => void;
};

type Props = {
  device: DeviceRowModel;
  /** 整份设备列表算出的标签。 */
  label?: DeviceLabelParts;
  now: number;
  /** 账号独有的行没有配对行,这组动作无处落脚 —— 不传就不画菜单。 */
  actions?: DeviceRowActions;
  /**
   * 桌面端已知的最新 agentred 发布版本(见 useLatestAgentredVersion)。
   * 不传 / 空串 = 不知道:显示版本但不下判断,绝不借「没有徽标」冒充已是最新(决策 19)。
   */
  latestVersion?: string;
  /** 账号设备顺序里这台设备的标签；不在顺序里的行没有。 */
  labels?: string[];
  /** 这台设备最后一次上报的情况。 */
  facts?: device_facts_svc.DeviceFactsView;
  /** 展开态由设备页统一持有（「各设备上」点一台会要求展开它）；不传时行自己记。 */
  expanded?: boolean;
  onExpandedChange?: (expanded: boolean) => void;
  /** 拖动排序（账号设备顺序）：宿主的 useSortable 结果与方向键等价物。 */
  drag?: DeviceRowDragBinding;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
  /** 展开区的写入口（刷新、标签、CLI 路径）。 */
  detail?: DeviceDetailPorts;
};

function tlsBadgeVariant(
  mode: string,
): "secondary" | "outline" | "destructive" {
  if (mode === "skip-verify") return "destructive";
  if (mode === "pin-cert" || mode === "ca-bundle") return "outline";
  return "secondary";
}

function tlsBadgeLabel(mode: string, t: TFunction): string {
  switch (mode) {
    case "default":
      return t("remoteDevices.tls.modes.default.label");
    case "pin-cert":
      return t("remoteDevices.tls.modes.pinCert.label");
    case "ca-bundle":
      return t("remoteDevices.tls.modes.caBundle.label");
    case "skip-verify":
      return t("remoteDevices.tls.modes.skipVerify.label");
    default:
      return mode;
  }
}

function hasPairingAlert(device: DeviceRowModel): boolean {
  if (device.lan?.lastError === "tofu_mismatch") return true;
  // 协议不匹配不是「暂时不在线」:这台机器可能好好地在跑,只是桌面端已经够不着它,
  // 灰点会把它说成一次普通的掉线(决策 13 把强提示只留给「已经用不了」)。
  return isProtocolRefusal(device.lan?.lastError ?? "");
}

// ── R15 可达路径 chip ───────────────────────────────────────────────────────
// 路径信息只在设备面板呈现(R16),不进入聊天界面。失效态除样式(划线/淡出)外
// 另有文字表达;在用态高亮并以 aria-label 说明 —— 均不靠颜色单独传达。
function PathChip({ path, t }: { path: DevicePath; t: TFunction }) {
  const label = t(
    path.kind === "lan" ? "remoteDevices.path.lan" : "remoteDevices.path.relay",
  );
  const inUse = path.state === "in-use";
  const dead = path.state === "dead";
  const aria = inUse
    ? t("remoteDevices.path.inUseAria", { path: label })
    : dead
      ? t("remoteDevices.path.unreachableAria", { path: label })
      : label;
  return (
    <span
      aria-label={aria}
      title={aria}
      className={cn(
        "inline-flex shrink-0 items-center rounded-full px-2 text-2xs leading-5",
        inUse
          ? "bg-primary-soft font-semibold text-primary-text"
          : "bg-button-fill text-muted-foreground",
        dead && "line-through opacity-60",
      )}
    >
      {dead ? t("remoteDevices.path.unreachableLabel", { path: label }) : label}
    </span>
  );
}

// 未登录行的指引动作:登录是 daemon 侧动作(agentred login),桌面端给的是指引
// 与后果说明。登录后,同一账号下的其它设备才能看到这台机器。
function SignedOutNote({ t }: { t: TFunction }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="flex flex-col gap-1 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant="outline">{t("remoteDevices.signedOut.label")}</Badge>
        <span className="text-muted-foreground">
          {t("remoteDevices.signedOut.note")}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="h-6 px-1.5 text-xs"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
        >
          {t("remoteDevices.signedOut.howTo")}
        </Button>
      </div>
      {open ? (
        <div className="text-muted-foreground">
          {t("remoteDevices.signedOut.instructions")}
        </div>
      ) : null}
    </div>
  );
}

export function DeviceRow({
  device,
  label,
  now,
  actions,
  latestVersion,
  labels,
  facts,
  expanded,
  onExpandedChange,
  drag,
  onMoveUp,
  onMoveDown,
  detail,
}: Props) {
  const { t } = useTranslation();
  const [ownExpanded, setOwnExpanded] = useState(false);
  const isExpanded = expanded ?? ownExpanded;
  // LAN 配对行。undefined = 这一行只来自账号清单,没有本机配对行可依附。
  const lan = device.lan;
  const friendlyErr = friendlyLastError(lan?.lastError ?? "", t);
  const isTofu = lan?.lastError === "tofu_mismatch";
  const [showPortForward, setShowPortForward] = useState(false);
  // 版本与短 commit 来自 watcher 最近一次 health.ping(进程内缓存,不落库)。
  const versionState = agentredVersionState({
    version: lan?.daemonVersion ?? "",
    commit: lan?.daemonCommit ?? "",
    lastError: lan?.lastError ?? "",
    latest: latestVersion ?? "",
  });
  const version = versionLabel(versionState, t);
  // deviceId=0 是账号独有行(没有 lan)的占位:菜单里不会画出升级项,状态机因此
  // 永远不会被触发,给一个稳定的非法 id 只是为了满足 Hooks 的固定调用顺序。
  const upgrade = useDeviceUpgrade(lan?.id ?? 0, lan?.daemonVersion ?? "");
  // 桌面端自己的构建渠道(来自 AppInfo.channel,App.tsx 写入 update-store —— 单一
  // 来源,这里不重复取数),决定一键升级这一整项在 Dev 里要不要出现(决策 9)。
  const buildChannel = useUpdateStore((s) => s.channel);
  const upgradeEntry = lan
    ? upgradeMenuItem(versionState, upgrade.phase, upgrade, t, buildChannel)
    : undefined;
  // 可复制的命令跟着升级项一起进菜单,不按状态二选一(决策 18):一键升级够不着的
  // 那些时候它是唯一的出口,而入口时有时无会让人怀疑自己记错了位置。Dev 没有一键
  // 升级这个功能整体(决策 9),两者一起不出现。
  const upgradeItem = upgradeEntry
    ? {
        ...upgradeEntry,
        onCopyCommand: () => {
          void copyTextWithToast(t("remoteDevices.upgrade.command"), {
            successTitle: t("remoteDevices.upgrade.copySuccess"),
          });
        },
      }
    : undefined;

  const view: DeviceListItemView = {
    fingerprint: lan?.daemonFingerprint || device.account?.fingerprint || "",
    name: device.name,
    kind: "agentred",
    isSelf: false,
    online: device.online,
    lastSeenAt: device.lastSeenAt,
    labels: labels ?? [],
    version: version || device.account?.version || undefined,
    // 账号清单那一行优先；未登录账号时取它心跳里自报的系统（同一种 GOOS/GOARCH 写法）。
    platform: device.account?.platform || lan?.daemonOS || undefined,
    facts: facts?.facts ?? null,
    reportedAt: facts?.reportedAt ?? 0,
  };

  return (
    <DeviceListRow
      testId="device-row"
      device={view}
      label={label}
      now={now}
      expanded={isExpanded}
      onExpandedChange={(open) => {
        setOwnExpanded(open);
        onExpandedChange?.(open);
      }}
      drag={drag}
      onMoveUp={onMoveUp}
      onMoveDown={onMoveDown}
      alert={hasPairingAlert(device)}
      detail={detail}
      badges={
        /* TLS 信任模式是配对行上的字段。 */
        lan ? (
          <Badge variant={tlsBadgeVariant(lan.tlsMode)}>
            {tlsBadgeLabel(lan.tlsMode, t)}
          </Badge>
        ) : null
      }
      meta={
        <>
          <span aria-hidden="true">·</span>
          <span className="truncate">
            {/* R15:地址位显示 LAN url,或中转路径在用时的「经中转」。账号独有的
                行没有 LAN 地址,中转就是它唯一的地址形态。 */}
            {lan && !device.viaRelay
              ? lan.url
              : t("remoteDevices.status.viaRelay")}
          </span>
          <VersionBadge state={versionState} t={t} />
          {device.paths.map((p) => (
            <PathChip key={p.kind} path={p} t={t} />
          ))}
        </>
      }
      menu={
        actions ? (
          <DeviceActionMenu
            onRefresh={actions.onRefresh}
            onRename={actions.onRename}
            onEditTLS={actions.onEditTLS}
            onRemove={actions.onRemove}
            onTogglePortForward={() => setShowPortForward((s) => !s)}
            upgrade={upgradeItem}
          />
        ) : null
      }
    >
      {device.signedOut ? <SignedOutNote t={t} /> : null}
      {versionState.kind === "protocol-mismatch" ? (
        <ProtocolMismatch detail={friendlyErr} t={t} />
      ) : upgradeOwnsFeedback(upgrade.phase) ? (
        <UpgradeStatus phase={upgrade.phase} deviceId={lan?.id ?? 0} t={t} />
      ) : friendlyErr ? (
        <div
          className={`text-xs ${isTofu ? "text-destructive-text" : "text-muted-foreground"}`}
        >
          {friendlyErr}
        </div>
      ) : null}
      {upgrade.phase.kind === "active-turns" ? (
        <ActiveTurnsConfirm phase={upgrade.phase} upgrade={upgrade} t={t} />
      ) : null}
      {showPortForward && lan ? (
        <DevicePortForward
          deviceId={lan.id}
          offline={!device.online}
          offlineDetail={
            device.lastSeenAt > 0
              ? t("remoteDevices.status.lastConnected", {
                  time: formatRelativeTime(device.lastSeenAt, now, t),
                })
              : undefined
          }
        />
      ) : null}
    </DeviceListRow>
  );
}
