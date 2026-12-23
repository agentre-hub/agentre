import * as React from "react";

import {
  attentionReasonFor,
  useSessionAttentionList,
} from "@/stores/attention-store";
import {
  useSessionIndexFilterStore,
  type StatusFilter,
} from "@/stores/session-index-filter-store";
import type { SessionMeta } from "@/stores/session-meta-store";
import type { SessionStatusValue } from "@/stores/session-status-store";

/**
 * 搜索态。它与状态 chip 拆成两个 hook，因为改完之后两者落在取数的**两侧**：
 * 关键词进查询（组装组之前就要有），状态 chip 过已经摆好的行（组装之后才算得出）。
 */
type IndexSearch = {
  query: string;
  setQuery: React.Dispatch<React.SetStateAction<string>>;
  /** 小写化 + trim 后的搜索词，随输入即时变。空串 = 没在搜。*/
  needle: string;
  /**
   * 喂给取数的搜索词：`needle` 去抖之后的值。搜索走的是服务端查询，每敲一个字符就
   * 发一轮 RPC 没有必要。
   */
  keyword: string;
  /** 搜索是否生效。拖拽排序、空态文案按它判断（决策 9）。 */
  searching: boolean;
};

type UseIndexFilterOptions = {
  /** 当前轴摆出来的全部会话 id（用于算未读读数与状态命中）。 */
  sessionIDs: readonly number[];
};

type IndexFilter = {
  statusFilter: StatusFilter;
  setStatusFilter: React.Dispatch<React.SetStateAction<StatusFilter>>;
  unreadCount: number;
  /**
   * 状态 chip 的命中集合。`null` = 没按状态筛。
   *
   * **搜索不在这里**：关键词是取数 scope 的一部分（见 use-index-groups），列表本身
   * 就已经是过滤后的，再在前端过一遍只会把「首屏窗口之外的命中」重新挡掉 —— 那正是
   * 此前搜不到东西的原因。留在前端的只有 running / 未读，它们是 attention store 的
   * 实时派生态，落不进 SQL。
   */
  visibleSessionIDs: ReadonlySet<number> | null;
};

/** 搜索去抖窗口。够短到打完一个词就出结果，够长到不会逐字符打 RPC。 */
const SEARCH_DEBOUNCE_MS = 200;

function useDebouncedKeyword(needle: string, delayMs: number): string {
  const [settled, setSettled] = React.useState(needle);
  React.useEffect(() => {
    if (needle === "") {
      setSettled("");
      return;
    }
    if (settled === needle) return;
    const timer = setTimeout(() => setSettled(needle), delayMs);
    return () => clearTimeout(timer);
  }, [needle, delayMs, settled]);
  // 清空搜索词时立即回到未过滤列表（未搜索页本就留在缓存里），避免定位清除搜索后白等去抖。
  return needle === "" ? "" : settled;
}

const SESSION_ID_WORD_RE = /^(?:sess-)?([1-9]\d*)$/i;

/**
 * 与后端 chat_repo.indexScope 对齐的多词搜索判定：按空白拆词，每个词都必须命中
 * 标题、Agent 名、项目名、conversationId 或 `sess-<id>` / 纯数字会话 id 之一。
 */
function sessionMatchesSearch(
  sessionId: number,
  meta: Pick<SessionMeta, "title" | "agentName" | "conversationId">,
  agentName: string,
  projectName: string,
  needle: string,
): boolean {
  const trimmed = needle.trim().toLowerCase();
  if (!trimmed) return true;
  const words = trimmed.split(/\s+/);
  const fields = [
    meta.title ?? "",
    agentName || meta.agentName || "",
    projectName,
    meta.conversationId ?? "",
  ].map((s) => s.toLowerCase());
  return words.every((word) => {
    const idMatch = SESSION_ID_WORD_RE.exec(word);
    if (idMatch && Number(idMatch[1]) === sessionId) return true;
    return fields.some((field) => field.includes(word));
  });
}

/** 单条会话是否命中状态筛选 chip（与 useIndexFilter 同一口径）。 */
function sessionMatchesStatusFilter(
  meta: SessionMeta,
  status: SessionStatusValue | undefined,
  readOverride: number | undefined,
  statusFilter: StatusFilter,
): boolean {
  if (statusFilter === null) return true;
  const reason = attentionReasonFor(meta, status, readOverride);
  return (reason === "bg_running" ? "running" : reason) === statusFilter;
}

// useIndexSearch 只管搜索框本身:输入态、归一化、去抖。它必须在组装组之前调用 ——
// 关键词是取数 scope 的一部分。
function useIndexSearch(): IndexSearch {
  const query = useSessionIndexFilterStore((s) => s.query);
  const setQuery = useSessionIndexFilterStore((s) => s.setQuery);
  const needle = query.trim().toLowerCase();
  const keyword = useDebouncedKeyword(needle, SEARCH_DEBOUNCE_MS);
  return { query, setQuery, needle, keyword, searching: needle.length > 0 };
}

// useIndexFilter 管状态 chip:attention 读数与命中集合。它过的是已经摆好的行,
// 所以在组装组之后调用。
function useIndexFilter({ sessionIDs }: UseIndexFilterOptions): IndexFilter {
  const statusFilter = useSessionIndexFilterStore((s) => s.statusFilter);
  const setStatusFilter = useSessionIndexFilterStore((s) => s.setStatusFilter);

  const attentionItems = useSessionAttentionList(sessionIDs);
  const reasonBySession = React.useMemo(
    () => new Map(attentionItems.map((i) => [i.sessionId, i.reason])),
    [attentionItems],
  );
  const unreadCount = React.useMemo(
    () => attentionItems.filter((i) => i.reason === "unread").length,
    [attentionItems],
  );

  const visibleSessionIDs = React.useMemo<ReadonlySet<number> | null>(() => {
    if (statusFilter === null) return null;
    const hit = new Set<number>();
    for (const sid of sessionIDs) {
      const reason = reasonBySession.get(sid);
      // 只剩子代理在跑的会话也是「运行中」。
      if ((reason === "bg_running" ? "running" : reason) === statusFilter)
        hit.add(sid);
    }
    return hit;
  }, [statusFilter, sessionIDs, reasonBySession]);

  return { statusFilter, setStatusFilter, unreadCount, visibleSessionIDs };
}

export {
  sessionMatchesSearch,
  sessionMatchesStatusFilter,
  useIndexFilter,
  useIndexSearch,
};
export type { IndexFilter, IndexSearch, StatusFilter };
