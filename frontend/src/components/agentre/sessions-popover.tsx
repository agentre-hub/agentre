import * as React from "react";
import { useTranslation } from "react-i18next";
import {
  SessionForkMark,
  SessionGroupOverflow,
  isOpenInNewTabModifier,
} from "@agentre-hub/agentre-ui";

import { attentionReasonFor } from "@/stores/attention-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { formatCompactRelativeTime as relativeTime } from "@agentre-hub/agentre-ui";

import type { chat_svc } from "../../../wailsjs/go/models";
import { AgentAvatar, StatusDot } from "./primitives";
import { indexRowFromMeta } from "./session-index/row-model";
import { SessionStatusTail } from "./session-index/session-status-tail";
import type { AgentColor } from "./types";

const PAGE_SIZE = 20;

// SessionsPopoverItem —— popover 内列表行需要的最小字段。
export type SessionsPopoverItem = {
  id: number;
  title: string;
  status: string;
  needsAttention: boolean;
  bgRunning: boolean;
  lastMessageAt: number;
  lastReadAt: number;
  /** 从别的对话分出来的。 */
  forked?: boolean;
};

/** 索引行（ListChatIndexSessions / ListChatAgentSessions 同一种行）→ 弹层要的那几格。 */
export function popoverItemFromLite(
  s: chat_svc.ChatSessionLite,
): SessionsPopoverItem {
  return {
    id: s.id,
    title: s.title ?? "",
    status: s.status ?? "idle",
    needsAttention: s.needsAttention ?? false,
    bgRunning: s.bgRunning ?? false,
    lastMessageAt: s.lastMessageAt ?? 0,
    lastReadAt: s.lastReadAt ?? 0,
    forked: (s as { forked?: boolean }).forked,
  };
}

export type SessionsPopoverPage = {
  sessions: SessionsPopoverItem[];
  total: number;
  hasMore: boolean;
};

export type SessionsPopoverLoader = (opts: {
  offset: number;
  limit: number;
}) => Promise<SessionsPopoverPage>;

type HeaderInfo = {
  name: string;
  avatarColor?: string;
  avatarIcon?: string;
  avatarDataUrl?: string;
};

type SessionsPopoverProps = {
  header: HeaderInfo;
  // loader：每次需要拉一页就调一次；offset 是「已经加载的条数」，limit=PAGE_SIZE。
  // 调用方负责把后端 binding 适配到 SessionsPopoverPage 形状。
  loader: SessionsPopoverLoader;
  onClose: () => void;
  onSelectSession: (sessionId: number, opts?: { newTab?: boolean }) => void;
};

// 单行单独成组件：每条各自订阅自己的实时状态、已读与元数据，与侧栏同一个判定、同一份
// 投影；三个 store 里还没有它（弹层翻到的老会话）时用这一页取回来的那几格。
function SessionRow({
  session,
  onSelect,
}: {
  session: SessionsPopoverItem;
  onSelect: (id: number, opts?: { newTab?: boolean }) => void;
}) {
  const { t } = useTranslation();
  const live = useSessionStatusStore((s) => s.statuses.get(session.id));
  const meta = useSessionMetaStore((s) => s.metas.get(session.id));
  const readOverride = useSessionReadStore((s) => s.overrides.get(session.id));
  const status = live ?? {
    agentStatus: session.status,
    needsAttention: session.needsAttention,
    bgRunning: session.bgRunning,
  };
  const reason = attentionReasonFor(meta ?? session, status, readOverride);
  const row = indexRowFromMeta({
    sessionID: session.id,
    title: session.title,
    lastMessageAt: session.lastMessageAt,
    agentStatus: status.agentStatus,
    reason,
    t,
  });
  return (
    <button
      type="button"
      className="flex w-full cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 text-left outline-none transition-colors hover:bg-accent focus-visible:focus-outline"
      onClick={(e) =>
        onSelect(session.id, { newTab: isOpenInNewTabModifier(e) })
      }
    >
      <StatusDot status={row.status} size="xs" className="mt-1.5" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1 text-xs font-medium text-foreground">
          {(meta?.forked ?? session.forked) ? <SessionForkMark /> : null}
          <span className="min-w-0 truncate">{row.title}</span>
        </div>
        <div className="mt-0.5 truncate font-mono text-2xs text-muted-foreground">
          {relativeTime(session.lastMessageAt)}
        </div>
      </div>
      <SessionStatusTail row={row} reason={reason} />
    </button>
  );
}

function SessionsPopover({
  header,
  loader,
  onClose,
  onSelectSession,
}: SessionsPopoverProps) {
  const loaderRef = React.useRef(loader);
  React.useEffect(() => {
    loaderRef.current = loader;
  }, [loader]);

  // The group scope is fixed for this mounted popover. Parent rerenders may allocate a
  // new adapter function, but only close/reopen should reset the shared paging cycle.
  const loadPage = React.useCallback(async (cursor: string | null) => {
    const offset = cursor === null ? 0 : Number(cursor);
    if (!Number.isSafeInteger(offset) || offset < 0) {
      throw new Error("invalid desktop session offset cursor");
    }

    const page = await loaderRef.current({ offset, limit: PAGE_SIZE });
    return {
      rows: page.sessions,
      total: page.total,
      nextCursor: page.hasMore ? String(offset + page.sessions.length) : null,
    };
  }, []);

  return (
    <SessionGroupOverflow
      title={header.name}
      avatar={
        <AgentAvatar
          name={header.name}
          initials={header.name.charAt(0)}
          color={(header.avatarColor as AgentColor) || "agent-1"}
          avatarDataUrl={header.avatarDataUrl}
          avatarIcon={header.avatarIcon}
          size="sm"
        />
      }
      loadPage={loadPage}
      getRowKey={(session) => session.id}
      renderRow={(session, close) => (
        <SessionRow
          session={session}
          onSelect={(id, opts) => {
            onSelectSession(id, opts);
            close();
          }}
        />
      )}
      onClose={onClose}
      side="right"
      align="start"
      sideOffset={8}
    />
  );
}

export { SessionsPopover };
