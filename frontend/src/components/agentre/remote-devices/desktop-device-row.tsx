// frontend/src/components/agentre/remote-devices/desktop-device-row.tsx
//
// 设备页里的桌面端行（这台电脑与账号里的其它桌面端，R19，决策 13）：行本身是共享包的
// DeviceListRow；未运行时按 R2 说明「Agentre 没开」（与 agentred 的「离线」区分）。展开
// 一行看它上报的情况；另一台正在运行的桌面端还在下面列出它的会话列表，点击一条会话 →
// 切到聊天页并打开 Peer Tab。

import { useState } from "react";
import { MessageSquare, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  Badge,
  DeviceListRow,
  lifecycleToAgentStatus,
  SessionLifecycle,
  type DeviceDetailPorts,
  type DeviceLabelParts,
  type DeviceListItemView,
  type DeviceRowDragBinding,
} from "@agentre-hub/agentre-ui";

import { PeerListSessions } from "../../../../wailsjs/go/app/App";
import type {
  device_facts_svc,
  peer_svc,
  server_svc,
  wire,
} from "../../../../wailsjs/go/models";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { splitErrorDetail } from "@/lib/error-detail";

type Props = {
  device: server_svc.Device;
  /** 整份设备列表算出的标签。 */
  label?: DeviceLabelParts;
  now: number;
  /** 账号设备顺序里这台设备的标签。 */
  labels?: string[];
  /** 这台设备最后一次上报的情况。 */
  facts?: device_facts_svc.DeviceFactsView;
  /** 展开态由设备页统一持有；不传时行自己记。 */
  expanded?: boolean;
  onExpandedChange?: (expanded: boolean) => void;
  drag?: DeviceRowDragBinding;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
  /** 「本机始终排第一」开着时的本机行。 */
  pinned?: boolean;
  /** 展开区的写入口（刷新、标签、CLI 路径）。 */
  detail?: DeviceDetailPorts;
};

/**
 * 展开一台远端桌面端时一页要几条。
 *
 * 与索引里那些「先摆几条」的窗口不同，这里是一段可以一直往下翻的清单，所以一页给得
 * 宽一些；剩下的走行尾那颗「加载更多」。
 */
export const DESKTOP_SESSIONS_PAGE_SIZE = 20;

export function DesktopDeviceRow({
  device,
  label,
  now,
  labels,
  facts,
  expanded,
  onExpandedChange,
  drag,
  onMoveUp,
  onMoveDown,
  pinned,
  detail,
}: Props) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const openPeerTab = useChatTabsStore((s) => s.openPeerTab);
  const [ownExpanded, setOwnExpanded] = useState(false);
  const open = expanded ?? ownExpanded;
  const [loading, setLoading] = useState(false);
  const [sessions, setSessions] = useState<wire.SessionSummary[] | null>(null);
  /** 接着往下翻的游标；空 = 没有下一页（也包括「还没展开」那一刻）。 */
  const [cursor, setCursor] = useState("");
  const [error, setError] = useState<string | null>(null);

  const isThis = device.isThisDevice;
  // 本机那一行不拿服务端的在线登记当判据：这个界面此刻正由这台桌面端画着，它必然
  // 在跑。刚走完设备流登录的那一瞬服务端还没把本机登记成在线，而设备清单也不会
  // 自己再拉一次 —— 照 device.online 说下去，自己那一行就会说自己没运行，直到
  // 离开这一页再回来。
  const running = isThis || device.online;
  // 会话列表只给另一台正在运行的桌面端：本机的会话就在这个应用里。
  const listsSessions = running && !isThis;

  /**
   * 取一页。`from` 是上一页给的游标（空 = 第一页，替换而不是追加）。
   *
   * 按页要而不是整份：那台机器上可能有几千条对话，整份过 Wails 桥既撑住主进程，
   * 也让展开那一下一直空着等解码。
   */
  const loadPage = async (from: string) => {
    setLoading(true);
    setError(null);
    try {
      const result = await PeerListSessions({
        fingerprint: device.fingerprint,
        cursor: from,
        limit: DESKTOP_SESSIONS_PAGE_SIZE,
      } as peer_svc.ListSessionsRequest);
      const page = result?.sessions ?? [];
      setSessions((prev) => (from === "" ? page : [...(prev ?? []), ...page]));
      setCursor(result?.hasMore ? (result.cursor ?? "") : "");
    } catch (e) {
      const { msg } = splitErrorDetail(e);
      setError(msg);
      // 第一页失败时摆空态；翻到一半失败保留已经翻出来的那些，只把失败说出来。
      setSessions((prev) => (from === "" ? [] : prev));
    } finally {
      setLoading(false);
    }
  };

  const openSession = (s: wire.SessionSummary) => {
    openPeerTab({
      fingerprint: device.fingerprint,
      conversationId: s.conversationId,
      title: s.title || t("remoteDevices.desktop.untitledSession"),
      deviceName: device.name,
    });
    navigate("/chat");
  };

  const view: DeviceListItemView = {
    fingerprint: device.fingerprint,
    name: device.name || device.fingerprint,
    kind: "desktop",
    isSelf: isThis,
    online: running,
    lastSeenAt: device.lastSeenAt,
    labels: labels ?? [],
    version: device.version || undefined,
    platform: device.platform || undefined,
    facts: facts?.facts ?? null,
    reportedAt: facts?.reportedAt ?? 0,
  };

  return (
    <DeviceListRow
      testId="desktop-device-row"
      device={view}
      label={label}
      now={now}
      expanded={open}
      onExpandedChange={(next) => {
        setOwnExpanded(next);
        onExpandedChange?.(next);
        // 第一次展开时取第一页；之后收起再展开沿用已经翻出来的那些。
        if (next && listsSessions && sessions === null && !loading) {
          void loadPage("");
        }
      }}
      drag={drag}
      onMoveUp={onMoveUp}
      onMoveDown={onMoveDown}
      pinned={pinned}
      detail={detail}
      detailExtra={
        listsSessions ? (
          <div
            data-testid="desktop-session-list"
            className="flex flex-col gap-1"
          >
            {/* 翻到一半时已经列出来的那些留在原地：把它们换成一个转圈，等于每翻一页
                就把读者刚看的位置抹掉一次。 */}
            {sessions?.map((s) => (
              <button
                key={s.conversationId}
                type="button"
                onClick={() => openSession(s)}
                className="flex items-center gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-accent"
              >
                <MessageSquare
                  className="size-3.5 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
                <span className="min-w-0 flex-1 truncate">
                  {s.title || t("remoteDevices.desktop.untitledSession")}
                </span>
                <SessionStateBadge
                  lifecycle={s.lifecycleState}
                  waiting={!!s.waitingForInput}
                  bgRunning={(s.backgroundWork?.agents ?? 0) > 0}
                />
              </button>
            ))}
            {loading ? (
              <div className="flex items-center gap-1 px-1 text-xs text-muted-foreground">
                <Loader2 className="size-3 animate-spin" aria-hidden="true" />
                {t("remoteDevices.desktop.loadingSessions")}
              </div>
            ) : error ? (
              <div className="px-1 text-xs text-destructive-text">{error}</div>
            ) : sessions && sessions.length === 0 ? (
              <div className="px-1 text-xs text-muted-foreground">
                {t("remoteDevices.desktop.noSessions")}
              </div>
            ) : cursor ? (
              <button
                type="button"
                data-testid="peer-sessions-load-more"
                onClick={() => void loadPage(cursor)}
                className="rounded px-2 py-1.5 text-left text-xs text-muted-foreground hover:bg-accent"
              >
                {t("remoteDevices.desktop.loadMoreSessions")}
              </button>
            ) : null}
          </div>
        ) : null
      }
    />
  );
}

/**
 * 认得出的生命周期各自的说法。`idle` 不在表里 —— 它与不认识的旧取值共用下面那条
 * 退路（次级徽标 + 「闲置」），列进来只会让同一件事有两个出口。
 *
 * failed 与 interrupted 各占一行而不是合并：前者只是「上一轮的结局是错误」，会话
 * 照旧接得上；后者是自锁终态。少了 failed 这一行它就会落进退路被冒充成「闲着」，
 * 失败静默消失。
 */
const SESSION_STATE_LABEL_KEY: Record<string, string> = {
  [SessionLifecycle.running]: "remoteDevices.desktop.session.running",
  [SessionLifecycle.interrupted]: "remoteDevices.desktop.session.interrupted",
  [SessionLifecycle.failed]: "remoteDevices.desktop.session.failed",
};

function SessionStateBadge({
  lifecycle,
  waiting,
  bgRunning,
}: {
  lifecycle: string;
  waiting: boolean;
  bgRunning: boolean;
}) {
  const { t } = useTranslation();
  // 「这一档要不要紧」由共享包判（`lifecycleToAgentStatus`），本行只负责画。此前
  // 这里是一份自己的 switch，控制台那边另有一份 —— 2026-09-04 它们真的分了叉：
  // 那一份把 interrupted 也算成出错，于是 agentred 一重启，控制台整列永久红着。
  const status = lifecycleToAgentStatus({
    lifecycleState: lifecycle,
    waiting,
    bgRunning,
  });
  if (status === "waiting") {
    return (
      <Badge variant="outline" className="text-status-waiting-text">
        {t("remoteDevices.desktop.session.waiting")}
      </Badge>
    );
  }
  const labelKey =
    SESSION_STATE_LABEL_KEY[
      status === "running" ? SessionLifecycle.running : lifecycle
    ];
  if (!labelKey) {
    return (
      <Badge variant="secondary">
        {t("remoteDevices.desktop.session.idle")}
      </Badge>
    );
  }
  return (
    <Badge
      variant="outline"
      className={status === "error" ? "text-destructive-text" : undefined}
    >
      {t(labelKey)}
    </Badge>
  );
}
