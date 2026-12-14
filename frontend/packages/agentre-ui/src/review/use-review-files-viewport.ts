// 文件页视口与持久化辅助 hook：本地偏好、主题回退、文件排序、视口附近侦测与滚动活跃文件跟踪。
import * as React from "react";

import { useTheme } from "../theme";

import type { FileContentLoader } from "./file-loader";
import {
  isAttachmentAnchor,
  threadMatchesDeliverable,
  threadMatchesFile,
} from "./outdated";
import type { OrphanThreadGroup } from "./review-file-notices";
import type {
  DeliverableAttachment,
  DiffRange,
  ReviewFileChange,
  ReviewThread,
  Round,
} from "./types";
import {
  computeFileVersion,
  isFileViewed,
  loadViewedMap,
  setFileViewed,
  type FileVersion,
} from "./viewed-store";

const INITIAL_NEAR_COUNT = 5;

export function useStoredState<T extends string>(
  key: string,
  fallback: T,
): [T, (v: T) => void] {
  const [v, setV] = React.useState<T>(() => {
    try {
      const stored = window.localStorage.getItem(key) as T | null;
      return stored ?? fallback;
    } catch {
      return fallback;
    }
  });
  const update = React.useCallback(
    (next: T) => {
      try {
        window.localStorage.setItem(key, next);
      } catch {
        // 隐私模式或配额满时仅保留内存态。
      }
      setV(next);
    },
    [key],
  );
  return [v, update];
}

/** 从 ThemeProvider 读取当前浅/暗色；在未包裹 ThemeProvider 的独立单测里安全回退到文档类。 */
export function useSafeEffectiveTheme(): "light" | "dark" {
  try {
    return useTheme().effectiveTheme;
  } catch {
    if (
      typeof document !== "undefined" &&
      document.documentElement.classList.contains("dark")
    ) {
      return "dark";
    }
    return "light";
  }
}

/** 目录优先、同级按字母排序，保持与文件树顺序一致。 */
export function sortFiles(files: ReviewFileChange[]): ReviewFileChange[] {
  return [...files].sort((a, b) => {
    const ap = a.path.split("/");
    const bp = b.path.split("/");
    const n = Math.min(ap.length, bp.length);
    for (let i = 0; i < n; i++) {
      const aDir = i < ap.length - 1;
      const bDir = i < bp.length - 1;
      if (aDir !== bDir) return aDir ? -1 : 1;
      const c = ap[i].localeCompare(bp[i]);
      if (c !== 0) return c;
    }
    return ap.length - bp.length;
  });
}

export function rangeKeyOf(range: DiffRange): string {
  return range.kind === "round" ? `round:${range.n}` : range.kind;
}

/**
 * 视口附近侦测与滚动活跃文件跟踪：
 * - 首屏立即将前 INITIAL_NEAR_COUNT 个文件纳入渲染窗口；
 * - 离开视口远的文件退化为固定高度占位，回到视口附近时恢复渲染；
 * - 最靠上的文件头为当前活跃文件（仅驱动文件树高亮，不引起文件区块重绘）。
 */
export function useReviewFilesViewport(
  scrollerRef: React.RefObject<HTMLDivElement | null>,
  files: ReviewFileChange[],
  firstItemKey?: string | null,
) {
  const [active, setActive] = React.useState<string | null>(null);
  const [nearSet, setNearSet] = React.useState<Set<string>>(() => new Set());
  // 点击文件树某一项后锁定高亮，直到用户手动滚动才恢复 scroll spy，避免末尾文件滚不到顶时跳回别的行。
  const manualLockRef = React.useRef(false);

  const selectActive = React.useCallback((key: string) => {
    manualLockRef.current = true;
    setActive(key);
  }, []);

  React.useEffect(() => {
    setNearSet(new Set(files.slice(0, INITIAL_NEAR_COUNT).map((f) => f.path)));
  }, [files]);

  React.useEffect(() => {
    const root = scrollerRef.current;
    if (!root || typeof IntersectionObserver === "undefined") return;

    const io = new IntersectionObserver(
      (entries) => {
        setNearSet((prev) => {
          let changed = false;
          const next = new Set(prev);
          for (const entry of entries) {
            const path = (entry.target as HTMLElement).dataset.reviewFile;
            if (!path) continue;
            if (entry.isIntersecting) {
              if (!next.has(path)) {
                next.add(path);
                changed = true;
              }
            } else if (next.has(path)) {
              next.delete(path);
              changed = true;
            }
          }
          return changed ? next : prev;
        });
      },
      { root, rootMargin: "800px 0px" },
    );

    const sections = root.querySelectorAll<HTMLElement>("[data-review-file]");
    sections.forEach((sec) => io.observe(sec));
    return () => io.disconnect();
  }, [files, scrollerRef]);

  React.useEffect(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const onScroll = () => {
      if (manualLockRef.current) return;
      const top = el.getBoundingClientRect().top;
      let cur: string | null = null;
      for (const sec of el.querySelectorAll<HTMLElement>(
        "[data-review-deliverable], [data-review-file]",
      )) {
        if (sec.getBoundingClientRect().top - top <= 8) {
          cur = sec.dataset.reviewDeliverable ?? sec.dataset.reviewFile ?? null;
        } else {
          break;
        }
      }
      setActive(cur ?? firstItemKey ?? files[0]?.path ?? null);
    };
    const unlock = () => {
      manualLockRef.current = false;
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        e.key === "ArrowDown" ||
        e.key === "ArrowUp" ||
        e.key === "PageDown" ||
        e.key === "PageUp" ||
        e.key === "Home" ||
        e.key === "End" ||
        e.key === " "
      ) {
        manualLockRef.current = false;
      }
    };
    onScroll();
    el.addEventListener("scroll", onScroll, { passive: true });
    el.addEventListener("wheel", unlock, { passive: true });
    el.addEventListener("touchstart", unlock, { passive: true });
    el.addEventListener("pointerdown", unlock, { passive: true });
    el.addEventListener("keydown", onKeyDown);
    // 图片或 diff 异步加载改变高度时同步更新当前活跃项。
    el.addEventListener("load", onScroll, true);
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(onScroll);
      for (const sec of el.querySelectorAll<HTMLElement>(
        "[data-review-deliverable], [data-review-file]",
      )) {
        ro.observe(sec);
      }
    }
    return () => {
      el.removeEventListener("scroll", onScroll);
      el.removeEventListener("wheel", unlock);
      el.removeEventListener("touchstart", unlock);
      el.removeEventListener("pointerdown", unlock);
      el.removeEventListener("keydown", onKeyDown);
      el.removeEventListener("load", onScroll, true);
      ro?.disconnect();
    };
  }, [files, firstItemKey, scrollerRef]);

  return { active, setActive, selectActive, nearSet };
}

/** 按文件分组讨论串、统计未解决数，并在「全部改动」视图下归集已不在列表中的孤立对话串（含较早轮次已移除的附件）。 */
export function useGroupedReviewThreads({
  files,
  deliverableItems,
  threads,
  range,
  roundsByN,
  getHistoricalContent,
}: {
  files: ReviewFileChange[];
  /** 未加载或加载失败时为 undefined，不把未知态误判为已移除。 */
  deliverableItems?: DeliverableAttachment[];
  threads: ReviewThread[];
  range: DiffRange;
  roundsByN: Map<number, Round>;
  getHistoricalContent: FileContentLoader["getHistoricalContent"];
}) {
  const visibleThreads = React.useMemo(
    () =>
      threads.filter((th) => range.kind !== "round" || th.round === range.n),
    [threads, range],
  );

  const {
    threadsByPath,
    unresolvedByPath,
    orphanThreads,
    removedAttachmentThreads,
  } = React.useMemo(() => {
    const byPath = new Map<string, ReviewThread[]>();
    const unresolved = new Map<string, number>();
    const orphans: ReviewThread[] = [];
    const removedAtts: ReviewThread[] = [];

    for (const f of files) {
      byPath.set(f.path, []);
      unresolved.set(f.path, 0);
    }
    for (const th of visibleThreads) {
      if (th.anchor.kind === "codeLine") {
        const path = th.anchor.path;
        const matched = files.find((f) => threadMatchesFile(path, f));
        if (matched) {
          byPath.get(matched.path)!.push(th);
          if (!th.resolved) {
            unresolved.set(
              matched.path,
              (unresolved.get(matched.path) ?? 0) + 1,
            );
          }
        } else if (range.kind === "all") {
          orphans.push(th);
        }
      } else if (
        deliverableItems !== undefined &&
        range.kind === "all" &&
        isAttachmentAnchor(th.anchor) &&
        th.anchor.attachmentId !== "__note__" &&
        !deliverableItems.some((it) => threadMatchesDeliverable(th, it))
      ) {
        removedAtts.push(th);
      }
    }
    return {
      threadsByPath: byPath,
      unresolvedByPath: unresolved,
      orphanThreads: orphans,
      removedAttachmentThreads: removedAtts,
    };
  }, [deliverableItems, files, range.kind, visibleThreads]);

  const orphanGroups: OrphanThreadGroup[] = React.useMemo(() => {
    const groups: OrphanThreadGroup[] = [];

    if (removedAttachmentThreads.length > 0) {
      const byName = new Map<string, ReviewThread[]>();
      for (const th of removedAttachmentThreads) {
        if (!isAttachmentAnchor(th.anchor)) continue;
        const name = th.anchor.name;
        const list = byName.get(name);
        if (list) list.push(th);
        else byName.set(name, [th]);
      }
      for (const [name, list] of [...byName.entries()].sort(([a], [b]) =>
        a.localeCompare(b),
      )) {
        groups.push({
          path: name,
          kind: "removedAttachment",
          threads: list.map((thread) => ({ thread })),
        });
      }
    }

    if (orphanThreads.length > 0) {
      const grouped = new Map<string, ReviewThread[]>();
      for (const th of orphanThreads) {
        if (th.anchor.kind !== "codeLine") continue;
        const list = grouped.get(th.anchor.path);
        if (list) list.push(th);
        else grouped.set(th.anchor.path, [th]);
      }
      for (const [path, list] of [...grouped.entries()].sort(([a], [b]) =>
        a.localeCompare(b),
      )) {
        groups.push({
          path,
          kind: "code",
          threads: list.map((th) => {
            const side =
              th.anchor.kind === "codeLine" ? th.anchor.side : undefined;
            const rd = roundsByN.get(th.round);
            const commit = rd
              ? side === "original"
                ? rd.base
                : rd.head
              : undefined;
            const histContent = commit
              ? getHistoricalContent(commit, path)
              : undefined;
            return { thread: th, histContent };
          }),
        });
      }
    }

    return groups;
  }, [
    getHistoricalContent,
    orphanThreads,
    removedAttachmentThreads,
    roundsByN,
  ]);

  return { visibleThreads, threadsByPath, unresolvedByPath, orphanGroups };
}

/** 计算每个文件当前这一版与「已看」态，提供切换与强制取消已看的方法。 */
export function useViewedFiles({
  reviewId,
  files,
  headCommit,
  getFileState,
}: {
  reviewId: string;
  files: ReviewFileChange[];
  headCommit?: string;
  getFileState: FileContentLoader["getState"];
}) {
  const [revision, setRevision] = React.useState(0);

  const versionMap = React.useMemo(() => {
    const out = new Map<string, FileVersion>();
    for (const f of files) {
      const st = getFileState(f);
      const loaded = st.status === "loaded" && !st.tooLarge ? st : null;
      out.set(f.path, computeFileVersion(f, loaded, headCommit));
    }
    return out;
  }, [files, getFileState, headCommit]);

  const viewedSet = React.useMemo(() => {
    void revision;
    const stored = loadViewedMap(reviewId);
    const set = new Set<string>();
    for (const f of files) {
      const ver = versionMap.get(f.path);
      if (ver && isFileViewed(stored[f.path], ver)) {
        set.add(f.path);
      }
    }
    return set;
  }, [files, reviewId, revision, versionMap]);

  const toggleViewed = React.useCallback(
    (path: string) => {
      const ver = versionMap.get(path);
      if (!ver) return;
      const next = !viewedSet.has(path);
      setFileViewed(reviewId, path, ver, next);
      setRevision((v) => v + 1);
    },
    [reviewId, versionMap, viewedSet],
  );

  const clearViewed = React.useCallback(
    (path: string) => {
      const ver = versionMap.get(path);
      if (!ver || !viewedSet.has(path)) return;
      setFileViewed(reviewId, path, ver, false);
      setRevision((v) => v + 1);
    },
    [reviewId, versionMap, viewedSet],
  );

  return { viewedSet, toggleViewed, clearViewed };
}
