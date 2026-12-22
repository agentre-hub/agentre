// 按需懒加载单文件两侧正文：
// - 限制并发（默认 4），避免大 PR 一次并发打爆本机/远端 git 宿主；
// - 切换轮次或范围时递增代次，丢弃所有过期响应；
// - 单文件失败互不影响，支持按文件重试；
// - 同时缓存早期轮次的历史正文，供 outdated.ts 做跨轮行号映射。
import * as React from "react";

import type { FileAtResult, ReviewFileChange, ReviewPorts } from "./types";

export type LoadedFileState =
  | { status: "idle" }
  | { status: "loading" }
  | {
      status: "loaded";
      original: string;
      modified: string;
      tooLarge?: boolean;
    }
  /** cause 是拒绝时的原始值，由界面翻译成事实句。 */
  | { status: "error"; error: string; cause?: unknown };

const IDLE_STATE: LoadedFileState = { status: "idle" };
const TOO_LARGE_STATE: LoadedFileState = {
  status: "loaded",
  original: "",
  modified: "",
  tooLarge: true,
};

export interface UseFileContentLoaderOptions {
  reviewId: string;
  rangeKey: string;
  files: ReviewFileChange[];
  baseCommit?: string;
  headCommit?: string;
  ports: ReviewPorts;
  maxConcurrency?: number;
}

export type LoadPriority = "high" | "low";

export interface FileContentLoader {
  getState(file: ReviewFileChange): LoadedFileState;
  requestLoad(file: ReviewFileChange, priority?: LoadPriority): void;
  retry(file: ReviewFileChange): void;
  /** 获取早期轮次某提交下的文件正文（返回 undefined 表示未加载/加载中，null 表示不存在或失败）。 */
  getHistoricalContent(commit: string, path: string): string | null | undefined;
  requestHistorical(commit: string, path: string): void;
}

export function useFileContentLoader({
  reviewId,
  rangeKey,
  files,
  baseCommit,
  headCommit,
  ports,
  maxConcurrency = 4,
}: UseFileContentLoaderOptions): FileContentLoader {
  const fileAt = ports.fileAt;
  const scopeKey = `${reviewId}|${rangeKey}|${baseCommit ?? ""}|${headCommit ?? ""}`;

  // 把状态与 scopeKey 绑定，切换范围时无需在渲染期读写 ref，立即可见空态。
  const [scopedStates, setScopedStates] = React.useState<{
    scope: string;
    map: Record<string, LoadedFileState>;
  }>({ scope: scopeKey, map: {} });

  const [scopedHistorical, setScopedHistorical] = React.useState<{
    reviewId: string;
    map: Record<string, string | null>;
  }>({ reviewId, map: {} });

  const states = React.useMemo(
    () => (scopedStates.scope === scopeKey ? scopedStates.map : {}),
    [scopedStates, scopeKey],
  );
  const historical = React.useMemo(
    () => (scopedHistorical.reviewId === reviewId ? scopedHistorical.map : {}),
    [scopedHistorical, reviewId],
  );

  // 以下 ref 仅在 effect 与事件回调里读写，绝不在渲染期访问。
  const genRef = React.useRef(0);
  const inFlightRef = React.useRef(0);
  const highQueueRef = React.useRef<ReviewFileChange[]>([]);
  const lowQueueRef = React.useRef<ReviewFileChange[]>([]);
  const scheduledRef = React.useRef<Set<string>>(new Set());
  const statesRef = React.useRef<Record<string, LoadedFileState>>({});
  const historicalInFlightRef = React.useRef<Set<string>>(new Set());
  const historicalRef = React.useRef<Record<string, string | null>>({});
  const reviewIdRef = React.useRef(reviewId);
  const pumpRef = React.useRef<() => void>(() => {});

  React.useLayoutEffect(() => {
    statesRef.current = states;
  }, [states]);

  React.useLayoutEffect(() => {
    historicalRef.current = historical;
  }, [historical]);

  // 切换审阅 / 范围 / 提交基线时递增代次并清空队列，丢弃所有在途旧响应。
  React.useLayoutEffect(() => {
    genRef.current += 1;
    inFlightRef.current = 0;
    highQueueRef.current = [];
    lowQueueRef.current = [];
    scheduledRef.current.clear();
    statesRef.current = {};
    setScopedStates({ scope: scopeKey, map: {} });
  }, [scopeKey]);

  React.useLayoutEffect(() => {
    reviewIdRef.current = reviewId;
    historicalInFlightRef.current.clear();
    historicalRef.current = {};
    setScopedHistorical({ reviewId, map: {} });
  }, [reviewId]);

  const filesByPath = React.useMemo(() => {
    const map = new Map<string, ReviewFileChange>();
    for (const f of files) map.set(f.path, f);
    return map;
  }, [files]);

  const setFileState = React.useCallback(
    (path: string, nextState: LoadedFileState) => {
      setScopedStates((prev) => {
        const base = prev.scope === scopeKey ? prev.map : {};
        return {
          scope: scopeKey,
          map: { ...base, [path]: nextState },
        };
      });
    },
    [scopeKey],
  );

  React.useLayoutEffect(() => {
    pumpRef.current = () => {
      if (!fileAt) return;
      const myGen = genRef.current;

      while (
        inFlightRef.current < maxConcurrency &&
        (highQueueRef.current.length > 0 || lowQueueRef.current.length > 0)
      ) {
        const file =
          highQueueRef.current.length > 0
            ? highQueueRef.current.shift()!
            : lowQueueRef.current.shift()!;
        if (!filesByPath.has(file.path)) {
          scheduledRef.current.delete(file.path);
          continue;
        }

        const leftCommit = file.leftCommit ?? baseCommit;
        const rightCommit = file.rightCommit ?? headCommit;
        const needLeft = file.status !== "added" && Boolean(leftCommit);
        const needRight = file.status !== "deleted" && Boolean(rightCommit);

        if (!needLeft && !needRight) {
          scheduledRef.current.delete(file.path);
          setFileState(file.path, {
            status: "loaded",
            original: file.original ?? "",
            modified: file.modified ?? "",
            tooLarge: file.tooLarge,
          });
          continue;
        }

        inFlightRef.current += 1;
        setFileState(file.path, { status: "loading" });

        const empty: Promise<FileAtResult> = Promise.resolve({
          content: "",
          exists: false,
        });
        const leftP = needLeft
          ? fileAt(reviewId, leftCommit!, file.oldPath ?? file.path)
          : empty;
        const rightP = needRight
          ? fileAt(reviewId, rightCommit!, file.path)
          : empty;

        void Promise.all([leftP, rightP]).then(
          ([leftRes, rightRes]) => {
            if (genRef.current !== myGen) return;
            inFlightRef.current = Math.max(0, inFlightRef.current - 1);
            scheduledRef.current.delete(file.path);
            setFileState(file.path, {
              status: "loaded",
              original: leftRes.exists ? leftRes.content : "",
              modified: rightRes.exists ? rightRes.content : "",
              tooLarge: Boolean(leftRes.tooLarge || rightRes.tooLarge),
            });
            pumpRef.current();
          },
          (err: unknown) => {
            if (genRef.current !== myGen) return;
            inFlightRef.current = Math.max(0, inFlightRef.current - 1);
            scheduledRef.current.delete(file.path);
            setFileState(file.path, {
              status: "error",
              error: err instanceof Error ? err.message : String(err),
              cause: err,
            });
            pumpRef.current();
          },
        );
      }
    };
  }, [
    baseCommit,
    fileAt,
    filesByPath,
    headCommit,
    maxConcurrency,
    reviewId,
    setFileState,
  ]);

  const preloadedStates = React.useMemo(() => {
    const map = new Map<ReviewFileChange, LoadedFileState>();
    for (const f of files) {
      if (f.tooLarge) {
        map.set(f, TOO_LARGE_STATE);
      } else if (f.original !== undefined && f.modified !== undefined) {
        map.set(f, {
          status: "loaded",
          original: f.original,
          modified: f.modified,
        });
      }
    }
    return map;
  }, [files]);

  const getState = React.useCallback(
    (file: ReviewFileChange): LoadedFileState => {
      const pre = preloadedStates.get(file);
      if (pre) return pre;
      if (file.tooLarge) return TOO_LARGE_STATE;
      if (file.original !== undefined && file.modified !== undefined) {
        return {
          status: "loaded",
          original: file.original,
          modified: file.modified,
        };
      }
      return states[file.path] ?? IDLE_STATE;
    },
    [preloadedStates, states],
  );

  const enqueue = React.useCallback(
    (
      file: ReviewFileChange,
      forceRetry: boolean,
      priority: LoadPriority = "high",
    ) => {
      if (file.binary || file.tooLarge) return;
      if (file.original !== undefined && file.modified !== undefined) return;
      if (!fileAt) return;

      const cur = statesRef.current[file.path];
      if (
        !forceRetry &&
        (cur?.status === "loaded" ||
          cur?.status === "loading" ||
          cur?.status === "error")
      ) {
        return;
      }
      if (scheduledRef.current.has(file.path)) {
        // 视口滚到该文件时，把低优先级预取队列里的项提升到高优先级队首。
        if (priority === "high") {
          const idx = lowQueueRef.current.findIndex(
            (x) => x.path === file.path,
          );
          if (idx >= 0) {
            lowQueueRef.current.splice(idx, 1);
            highQueueRef.current.push(file);
          }
        }
        return;
      }

      scheduledRef.current.add(file.path);
      if (priority === "high") {
        highQueueRef.current.push(file);
      } else {
        lowQueueRef.current.push(file);
      }
      pumpRef.current();
    },
    [fileAt],
  );

  const requestLoad = React.useCallback(
    (file: ReviewFileChange, priority: LoadPriority = "high") =>
      enqueue(file, false, priority),
    [enqueue],
  );

  const retry = React.useCallback(
    (file: ReviewFileChange) => {
      setScopedStates((prev) => {
        if (prev.scope !== scopeKey) return prev;
        const next = { ...prev.map };
        delete next[file.path];
        return { scope: scopeKey, map: next };
      });
      enqueue(file, true, "high");
    },
    [enqueue, scopeKey],
  );

  const getHistoricalContent = React.useCallback(
    (commit: string, path: string): string | null | undefined => {
      const key = `${commit}:${path}`;
      if (key in historical) return historical[key];
      return undefined;
    },
    [historical],
  );

  const requestHistorical = React.useCallback(
    (commit: string, path: string) => {
      if (!fileAt || !commit) return;
      const key = `${commit}:${path}`;
      if (
        key in historicalRef.current ||
        historicalInFlightRef.current.has(key)
      ) {
        return;
      }
      const myReview = reviewId;
      historicalInFlightRef.current.add(key);
      void fileAt(reviewId, commit, path).then(
        (res) => {
          if (reviewIdRef.current !== myReview) return;
          historicalInFlightRef.current.delete(key);
          setScopedHistorical((prev) => ({
            reviewId: myReview,
            map: {
              ...(prev.reviewId === myReview ? prev.map : {}),
              [key]: res.exists && !res.tooLarge ? res.content : null,
            },
          }));
        },
        () => {
          if (reviewIdRef.current !== myReview) return;
          historicalInFlightRef.current.delete(key);
          setScopedHistorical((prev) => ({
            reviewId: myReview,
            map: {
              ...(prev.reviewId === myReview ? prev.map : {}),
              [key]: null,
            },
          }));
        },
      );
    },
    [fileAt, reviewId],
  );

  return React.useMemo(
    () => ({
      getState,
      requestLoad,
      retry,
      getHistoricalContent,
      requestHistorical,
    }),
    [getHistoricalContent, getState, requestHistorical, requestLoad, retry],
  );
}
