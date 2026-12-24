/**
 * 空白页下方的待处理（规格 2026-12-23-home-redesign「待处理卡片」「桌面端」）：等批准或
 * 回答的对话与状态栏同一口径，再加上等我处理的审阅。呈现在共享包的 AttentionQueue，这里
 * 只接数据与动作。挂着就读取，所以只在空白页真摆在眼前时渲染它。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";
import {
  attentionCount,
  AttentionQueue,
  type AttentionItem,
  type Person,
  type ReviewSummary,
} from "@agentre-hub/agentre-ui";

import { useNow } from "@/hooks/use-now";
import { useProjectTree } from "@/hooks/use-project-tree";
import { deriveSessionClassifications } from "@/lib/app-status-bar";
import { projectChain } from "@/lib/project-chain";
import { clampSessionTitle } from "@/lib/session-title";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { useReviewsNeedingMe } from "../reviews/use-review-needs-me";
import { desktopTranscriptPorts } from "../transcript-ports-desktop";

import { useRemoteDeviceStates } from "./use-remote-device-states";
import { useWaitingRequests } from "./use-waiting-requests";

const NOW_TICK_MS = 30_000;

const SESSION_PREFIX = "session:";
const REVIEW_PREFIX = "review:";
/** 卡片只在对话那几类上要提交与重读，所以这里拿到的一定是对话。 */
const sessionIdOf = (item: AttentionItem) =>
  Number(item.id.slice(SESSION_PREFIX.length));

type WaitingSession = {
  id: number;
  title: string;
  agent: AttentionItem["agent"];
  projectId: number;
  /** 0 = 本机。 */
  execDeviceId: number;
  lastMessageAt: number;
};

/** 状态栏「待审批」数的那些会话。 */
function useWaitingSessions(): WaitingSession[] {
  const agents = useChatAgentsStore((s) => s.agents);
  const statuses = useSessionStatusStore((s) => s.statuses);
  const metas = useSessionMetaStore((s) => s.metas);
  const readOverrides = useSessionReadStore((s) => s.overrides);
  return React.useMemo(() => {
    return deriveSessionClassifications(agents, statuses, metas, readOverrides)
      .filter((entry) => entry.pendingTier === "approval")
      .map(({ id, owner, session, lastMessageAt }) => ({
        id,
        title: metas.get(id)?.title || session.title || "",
        agent: {
          name: owner.name ?? "",
          color: owner.avatarColor,
          iconKey: owner.avatarIcon,
        },
        projectId: session.projectId ?? 0,
        execDeviceId: session.execDeviceId ?? 0,
        lastMessageAt,
      }));
  }, [agents, metas, readOverrides, statuses]);
}

/** 审阅卡片上的头像：交付它的 Agent，否则第一位 Agent 审阅人。 */
function reviewAgent(
  review: ReviewSummary,
  me: string,
): AttentionItem["agent"] {
  const people: Person[] = [
    ...(review.origin.kind === "me" ? [] : [review.origin.agent]),
    ...review.reviewers,
  ];
  const agent = people.find((person) => person.kind === "agent");
  return agent
    ? { name: agent.name, color: agent.color, iconKey: agent.avatarIcon }
    : { name: me };
}

export function WaitingItems({
  onOpenReview,
}: {
  onOpenReview?: (id: string) => void;
}) {
  const { t } = useTranslation();
  const now = useNow(NOW_TICK_MS);
  const sessions = useWaitingSessions();
  const reviews = useReviewsNeedingMe();
  const devices = useRemoteDeviceStates();
  const { tree } = useProjectTree();
  const openSession = useChatTabsStore((s) => s.openSession);

  // 远端会话先弄清设备在不在线再列：不在线的读了也拿不到，先按「正在读」列出来还会占着
  // 展开的那一件。认不出的设备照常读。
  const known = sessions.filter(
    (s) => s.execDeviceId === 0 || devices !== null,
  );
  const isOffline = (s: WaitingSession) =>
    devices?.get(s.execDeviceId)?.online === false;
  const { detailOf, submit, retry } = useWaitingRequests(
    known.filter((s) => !isOffline(s)).map((s) => s.id),
  );

  const items: AttentionItem[] = [];
  for (const s of known) {
    const detail = isOffline(s)
      ? ({ kind: "offline" } as const)
      : detailOf(s.id);
    if (!detail) continue;
    items.push({
      id: `${SESSION_PREFIX}${s.id}`,
      title: clampSessionTitle(s.title || t("chatPanel.untitled")),
      agent: s.agent,
      projectName:
        s.projectId > 0 ? projectChain(tree, s.projectId).at(-1) : undefined,
      deviceName:
        s.execDeviceId === 0
          ? t("remoteDevices.thisDevice")
          : devices?.get(s.execDeviceId)?.name,
      since: s.lastMessageAt,
      detail,
    });
  }
  for (const review of reviews) {
    items.push({
      id: `${REVIEW_PREFIX}${review.id}`,
      title: review.title,
      agent: reviewAgent(review, t("chatTabs.empty.waiting.me")),
      projectName: review.project.name || undefined,
      since: review.updatedAt,
      detail: {
        kind: "review",
        round: review.round,
        unresolved: review.unresolved,
      },
    });
  }
  items.sort((a, b) => b.since - a.since);

  // 一件都没列出过就什么也不画。列出过的留着：处理完的结果由卡片自己留在原位。
  const [listed, setListed] = React.useState(false);
  if (items.length > 0 && !listed) setListed(true);
  if (!listed) return null;

  const count = attentionCount(items);

  return (
    // 卡片全撤走时它什么都不渲染，标题跟着收起。
    <section className="flex flex-col gap-1.5 pt-8 has-[>:empty]:hidden">
      <h2 aria-live="polite" className="px-1 text-sm font-semibold">
        {t("chatTabs.empty.waiting.heading")}
        {count > 0 ? (
          <span className="ml-2 font-normal text-muted-foreground tabular-nums">
            {count}
          </span>
        ) : null}
      </h2>
      <div>
        <AttentionQueue
          wide
          now={now}
          items={items}
          onOpen={(item) => {
            if (item.id.startsWith(REVIEW_PREFIX)) {
              onOpenReview?.(item.id.slice(REVIEW_PREFIX.length));
            } else {
              openSession(sessionIdOf(item));
            }
          }}
          onAnswerPermission={(item, input) => {
            const sessionId = sessionIdOf(item);
            return submit(sessionId, input.requestId, () =>
              desktopTranscriptPorts.answerToolPermission({
                sessionId,
                ...input,
              }),
            );
          }}
          onAnswerQuestion={(item, input) => {
            const sessionId = sessionIdOf(item);
            return submit(sessionId, input.requestId, () =>
              desktopTranscriptPorts.answerUserQuestion({
                sessionId,
                ...input,
              }),
            );
          }}
          onRetry={(item) => retry(sessionIdOf(item))}
        />
      </div>
    </section>
  );
}
