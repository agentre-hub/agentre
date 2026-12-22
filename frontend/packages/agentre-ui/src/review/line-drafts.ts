// 代码行评论写到一半的内容：文件页与单文件视图共用，离开再回来时编辑框在原来的行上开着。
import * as React from "react";

import {
  isEditableDraft,
  type ReviewInputDrafts,
  type ReviewInputValue,
} from "./input-drafts";
import type { Attachment, LineAnchor, ReviewThread } from "./types";

export type EditingTarget = LineAnchor & {
  path: string;
  id?: string;
  initialText: string;
  initialAttachments: Attachment[];
  draftKey: string;
  /** 打开页面时恢复出来的，不是用户刚点开的：不抢焦点。 */
  restored?: boolean;
};

export function draftKeyFor(
  path: string,
  anchor: LineAnchor,
  id?: string,
): string {
  if (id) return `draft:${id}`;
  return `new:${path}:${anchor.side ?? "modified"}:${anchor.startLine}:${anchor.endLine}`;
}

type SavedLine = ReviewInputValue & {
  /** 编辑框开在哪：行号只在同一轮、同一范围里作数。 */
  open?: LineAnchor & {
    path: string;
    id?: string;
    round: number;
    range: string;
    at: number;
  };
};

export interface LineDrafts {
  editing: EditingTarget | null;
  setEditing: React.Dispatch<React.SetStateAction<EditingTarget | null>>;
  readDraft: (key: string) => ReviewInputValue | undefined;
  writeDraft: (target: EditingTarget, value: ReviewInputValue) => void;
  clearDraft: (key: string) => void;
}

export function useLineDrafts({
  drafts,
  scope,
  ready,
  round,
  rangeKey,
  paths,
  threads,
  readOnly,
}: {
  drafts: ReviewInputDrafts;
  /** 眼前看的是什么（审阅，或审阅里的某个文件）：换了就重新恢复。 */
  scope: string;
  /** 审阅与文件都读到了：之前不恢复。 */
  ready: boolean;
  round: number;
  rangeKey: string;
  paths: readonly string[];
  threads: readonly ReviewThread[];
  readOnly: boolean;
}): LineDrafts {
  const restore = (): EditingTarget | null => {
    if (!ready || readOnly) return null;
    const open = Object.entries(drafts.readAll<SavedLine>("lines"))
      .filter(
        ([, v]) =>
          v.open &&
          v.open.round === round &&
          v.open.range === rangeKey &&
          paths.includes(v.open.path) &&
          isEditableDraft(v.open.id, threads),
      )
      .sort(([, a], [, b]) => b.open!.at - a.open!.at)[0];
    if (!open) return null;
    const [draftKey, value] = open;
    const { path, id, side, startLine, endLine } = value.open!;
    return {
      path,
      ...(id ? { id } : {}),
      ...(side ? { side } : {}),
      startLine,
      endLine,
      initialText: value.text,
      initialAttachments: value.attachments,
      draftKey,
      restored: true,
    };
  };

  const [editing, setEditing] = React.useState<EditingTarget | null>(restore);
  // 单文件视图挂载时审阅还没读到，读到后补一次；换文件也重来一次。
  const restoredScopeRef = React.useRef(ready ? scope : null);
  React.useEffect(() => {
    if (!ready || restoredScopeRef.current === scope) return;
    restoredScopeRef.current = scope;
    setEditing(restore());
    // 同一个 scope 只恢复一次：之后的刷新不动用户正在写的编辑框。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, scope]);

  const readDraft = React.useCallback(
    (key: string) => drafts.read("lines", key),
    [drafts],
  );
  const writeDraft = React.useCallback(
    (target: EditingTarget, value: ReviewInputValue) => {
      const { path, id, side, startLine, endLine } = target;
      drafts.write<SavedLine>("lines", target.draftKey, {
        ...value,
        open: {
          path,
          ...(id ? { id } : {}),
          ...(side ? { side } : {}),
          startLine,
          endLine,
          round,
          range: rangeKey,
          at: Date.now(),
        },
      });
    },
    [drafts, rangeKey, round],
  );
  const clearDraft = React.useCallback(
    (key: string) => drafts.write("lines", key, null),
    [drafts],
  );

  return { editing, setEditing, readDraft, writeDraft, clearDraft };
}
