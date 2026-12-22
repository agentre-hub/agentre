// 审阅里没发出去的内容：整体意见、回复、行评论、交付物评论。随写随存、按审阅分开，发出或取消即清。
//
// 存在哪由宿主决定（ReviewPorts.loadInputDraft / saveInputDraft）；宿主没提供时只在本次运行内保留。
// 读写都是静默的：存不下就当没存，绝不打断输入。
import * as React from "react";

import { hasUnsentAttachment } from "./attachments";
import type { Attachment, ReviewPorts, ReviewThread } from "./types";

export type ReviewInputPart = "submit" | "replies" | "lines" | "deliverables";

export interface ReviewInputValue {
  text: string;
  attachments: Attachment[];
}

export interface ReviewInputDrafts {
  /** 审阅还没读到时为 undefined：此时读不到也不写。 */
  reviewId: string | undefined;
  read<T extends ReviewInputValue>(
    part: ReviewInputPart,
    entry: string,
  ): T | undefined;
  /** 某一类的全部条目。 */
  readAll<T extends ReviewInputValue>(part: ReviewInputPart): Record<string, T>;
  /** 写一条；传 null、或文字与附件都空时删掉这条。 */
  write<T extends ReviewInputValue>(
    part: ReviewInputPart,
    entry: string,
    value: T | null,
  ): void;
}

type StoragePorts = Pick<ReviewPorts, "loadInputDraft" | "saveInputDraft">;

const memoryByPorts = new WeakMap<
  object,
  Map<string, Record<string, unknown>>
>();

function memoryOf(ports: StoragePorts): Map<string, Record<string, unknown>> {
  let map = memoryByPorts.get(ports);
  if (!map) {
    map = new Map();
    memoryByPorts.set(ports, map);
  }
  return map;
}

function toValue(raw: unknown): ReviewInputValue | undefined {
  if (typeof raw !== "object" || raw === null) return undefined;
  const v = raw as Partial<ReviewInputValue>;
  return {
    ...raw,
    text: typeof v.text === "string" ? v.text : "",
    attachments: Array.isArray(v.attachments) ? v.attachments : [],
  };
}

function createDrafts(
  ports: StoragePorts,
  reviewId: string | undefined,
): ReviewInputDrafts {
  const keyOf = (part: ReviewInputPart) => `review:${reviewId}:${part}`;
  const load = (part: ReviewInputPart): Record<string, unknown> => {
    if (!reviewId) return {};
    return (
      (ports.loadInputDraft
        ? ports.loadInputDraft(keyOf(part))
        : memoryOf(ports).get(keyOf(part))) ?? {}
    );
  };

  return {
    reviewId,
    read<T extends ReviewInputValue>(part: ReviewInputPart, entry: string) {
      return toValue(load(part)[entry]) as T | undefined;
    },
    readAll<T extends ReviewInputValue>(part: ReviewInputPart) {
      const out: Record<string, T> = {};
      for (const [entry, raw] of Object.entries(load(part))) {
        const value = toValue(raw);
        if (value) out[entry] = value as T;
      }
      return out;
    },
    write(part, entry, value) {
      if (!reviewId) return;
      const next = { ...load(part) };
      // 没传完的附件只在这次输入里有意义：存下来再打开时传不完，还会挡住发送。
      const attachments = (value?.attachments ?? []).filter(
        (a) => !hasUnsentAttachment([a]),
      );
      if (value && (value.text.trim() !== "" || attachments.length > 0)) {
        next[entry] = { ...value, attachments };
      } else {
        if (!(entry in next)) return;
        delete next[entry];
      }
      const record = Object.keys(next).length > 0 ? next : null;
      if (ports.saveInputDraft) {
        ports.saveInputDraft(keyOf(part), record);
      } else if (record) {
        memoryOf(ports).set(keyOf(part), record);
      } else {
        memoryOf(ports).delete(keyOf(part));
      }
    },
  };
}

export function useReviewInputDrafts(
  ports: ReviewPorts,
  reviewId: string | undefined,
): ReviewInputDrafts {
  return React.useMemo(() => createDrafts(ports, reviewId), [ports, reviewId]);
}

export const ReviewInputDraftsContext =
  React.createContext<ReviewInputDrafts | null>(null);

type EditingValue = ReviewInputValue & {
  id?: string;
  /** 打开页面时恢复出来的，不是用户刚点开的：不抢焦点。 */
  restored?: boolean;
};

/** 正在改的那条草稿评论还在不在；新写的一律算在。 */
export function isEditableDraft(
  id: string | undefined,
  threads: readonly ReviewThread[],
): boolean {
  return !id || threads.some((th) => th.id === id && th.draft);
}

/** 交付物评论编辑框的状态：与 useState 同形，写到一半的内容随写随存、挂载时恢复。 */
export function useDraftedEditing<T extends EditingValue>(
  entry: string,
  {
    threads,
    readOnly,
  }: { threads: readonly ReviewThread[]; readOnly?: boolean },
): [T | null, (next: T | null | ((prev: T | null) => T | null)) => void] {
  const drafts = React.useContext(ReviewInputDraftsContext);
  const [editing, setState] = React.useState<T | null>(() => {
    if (readOnly) return null;
    const saved = drafts?.read<T>("deliverables", entry);
    return saved && isEditableDraft(saved.id, threads)
      ? { ...saved, restored: true }
      : null;
  });
  const latestRef = React.useRef(editing);

  const setEditing = React.useCallback(
    (next: T | null | ((prev: T | null) => T | null)) => {
      const value = typeof next === "function" ? next(latestRef.current) : next;
      latestRef.current = value;
      setState(value);
      drafts?.write("deliverables", entry, value);
    },
    [drafts, entry],
  );
  return [editing, setEditing];
}
