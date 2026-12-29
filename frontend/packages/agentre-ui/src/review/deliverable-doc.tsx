// Markdown / 纯文本交付物卡：文件头右侧「预览 / 源码」分段（Markdown 默认预览，纯文本只有源码）；
// Markdown 预览按块显示讨论计数并跳到源码行；源码视图走懒加载的 PierreSingleFile，
// 「自上一轮以来」复用 PierreDiff 对比，行间评论 / 拖选 / 草稿 / 已过时全部沿用。
import { FileCode2, FileText, MessageSquare } from "lucide-react";
import * as React from "react";

import { PreviewSkeleton } from "../file-preview/preview-feedback";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { MarkdownText } from "../transcript/markdown-text";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { useTouch } from "../ui/touch";

import { AttachmentPortsContext } from "./attachments";
import {
  DeliverableCardHeader,
  DeliverableUnavailable,
} from "./deliverable-file";
import { useDraftedEditing } from "./input-drafts";
import {
  applyResolvedThread,
  extractSnippet,
  isThreadOnPrevVersion,
  isThreadOnShownVersion,
  resolveDeliverableThread,
  splitLines,
} from "./outdated";
import { CommentEditor, ThreadCard, type ThreadUi } from "./thread";
import type {
  AnchoredItem,
  Attachment,
  DeliverableAttachment,
  DiffRange,
  DiffViewMode,
  LineAnchor,
  LiveSessionsMap,
  ReplyThreadInput,
  ReviewFileChange,
  ReviewThread,
} from "./types";

const LazyPierreDiff = React.lazy(() => import("./pierre-diff"));
const LazyPierreSingleFile = React.lazy(() =>
  import("./pierre-diff").then((m) => ({ default: m.PierreSingleFile })),
);

export type MarkdownBlock = {
  startLine: number;
  endLine: number;
  text: string;
};

const LIST_ITEM_RE = /^\s*(?:[-*+]|\d+[.)])\s+/;
const REF_DEF_RE = /^\s{0,3}\[[^\]]+\]:\s+\S/;
const INDENTED_RE = /^(?: {2,}|\t)/;

/**
 * 将 Markdown 文本拆成顶层块并保留 1-based 行号区间，供预览态按块挂讨论数：
 * - 尊重围栏代码块；
 * - 空行后的缩进续段 / 缩进围栏、以及松散列表的后续列表项归入同一块；
 * - 收集文档中所有引用式链接定义并附到每块渲染文本末尾，确保跨块引用链接正常解析。
 */
export function splitMarkdownBlocks(src: string): MarkdownBlock[] {
  const lines = splitLines(src);
  if (lines.length === 0) return [];

  // 第一遍：找出围栏外的引用式链接定义，并标记哪些行属于纯引用定义。
  const refDefs: string[] = [];
  const isRefDefLine = new Uint8Array(lines.length);
  {
    let inFence = false;
    let fenceChar = "";
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const fm = /^(\s*)(`{3,}|~{3,})/.exec(line);
      if (fm) {
        const ch = fm[2][0];
        if (!inFence) {
          inFence = true;
          fenceChar = ch;
        } else if (ch === fenceChar) {
          inFence = false;
          fenceChar = "";
        }
        continue;
      }
      if (!inFence && REF_DEF_RE.test(line)) {
        refDefs.push(line);
        isRefDefLine[i] = 1;
      }
    }
  }

  const nextNonBlankIndex = (from: number): number => {
    for (let j = from; j < lines.length; j++) {
      if (lines[j].trim() !== "") return j;
    }
    return -1;
  };

  const blocks: MarkdownBlock[] = [];
  let inFence = false;
  let fenceChar = "";
  let inList = false;
  let blockStart = -1;
  let lastContentLine = -1;
  let buf: string[] = [];

  const flush = () => {
    if (blockStart > 0 && lastContentLine >= blockStart && buf.length > 0) {
      // 去掉块末尾可能残留的空行。
      while (buf.length > 0 && buf[buf.length - 1].trim() === "") {
        buf.pop();
      }
      if (buf.length > 0) {
        const body = buf.join("\n");
        const text =
          refDefs.length > 0 ? `${body}\n\n${refDefs.join("\n")}` : body;
        blocks.push({ startLine: blockStart, endLine: lastContentLine, text });
      }
    }
    blockStart = -1;
    lastContentLine = -1;
    inList = false;
    buf = [];
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const lineNo = i + 1;

    if (!inFence && isRefDefLine[i]) {
      flush();
      continue;
    }

    const fenceMatch = /^(\s*)(`{3,}|~{3,})/.exec(line);
    if (fenceMatch) {
      const ch = fenceMatch[2][0];
      if (!inFence) {
        inFence = true;
        fenceChar = ch;
      } else if (ch === fenceChar) {
        inFence = false;
        fenceChar = "";
      }
      if (blockStart < 0) blockStart = lineNo;
      lastContentLine = lineNo;
      buf.push(line);
      continue;
    }

    if (!inFence && line.trim() === "") {
      if (blockStart > 0) {
        const nextIdx = nextNonBlankIndex(i + 1);
        if (nextIdx >= 0 && !isRefDefLine[nextIdx]) {
          const nextLine = lines[nextIdx];
          if (
            INDENTED_RE.test(nextLine) ||
            (inList && LIST_ITEM_RE.test(nextLine))
          ) {
            buf.push(line);
            continue;
          }
        }
        flush();
      }
      continue;
    }

    if (blockStart < 0) {
      blockStart = lineNo;
      inList = LIST_ITEM_RE.test(line);
    }
    lastContentLine = lineNo;
    buf.push(line);
  }
  flush();
  return blocks;
}

function quickLineDiffStats(
  original: string,
  modified: string,
): { added: number; deleted: number } {
  const a = splitLines(original);
  const b = splitLines(modified);
  const countsA = new Map<string, number>();
  for (const l of a) countsA.set(l, (countsA.get(l) ?? 0) + 1);
  let common = 0;
  for (const l of b) {
    const c = countsA.get(l) ?? 0;
    if (c > 0) {
      countsA.set(l, c - 1);
      common++;
    }
  }
  return { added: b.length - common, deleted: a.length - common };
}

export function DeliverableDocCard({
  item,
  round = 1,
  range,
  mode,
  theme,
  threads,
  ui,
  live,
  seen = false,
  readOnly,
  bare,
  onToggleViewed,
  onRetry,
  onAddThread,
  onUpdateDraft,
  onDeleteDraft,
  onReply,
  onResolve,
}: {
  item: DeliverableAttachment;
  round?: number;
  range: DiffRange;
  mode: DiffViewMode;
  theme: "light" | "dark";
  threads: ReviewThread[];
  ui: ThreadUi;
  live?: LiveSessionsMap;
  seen?: boolean;
  readOnly: boolean;
  bare?: boolean;
  onToggleViewed?: () => void;
  onRetry: () => void;
  onAddThread: (
    anchor: LineAnchor,
    body: string,
    attachments?: Attachment[],
    snippet?: string,
  ) => Promise<unknown> | void;
  onUpdateDraft: (
    threadId: string,
    body: string,
    attachments?: Attachment[],
  ) => Promise<unknown> | void;
  onDeleteDraft: (threadId: string) => void;
  onReply: (
    threadId: string,
    input: ReplyThreadInput,
  ) => void | Promise<unknown>;
  onResolve: (threadId: string, resolved: boolean) => void | Promise<unknown>;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const attPorts = React.useContext(AttachmentPortsContext);
  const isMarkdown = item.kind === "markdown";
  const showDiff =
    range.kind === "incremental" &&
    item.status === "modified" &&
    item.original !== undefined &&
    item.modified !== undefined &&
    item.original !== item.modified;
  const [view, setView] = React.useState<"preview" | "source">(() =>
    isMarkdown && !showDiff ? "preview" : "source",
  );
  const [editing, setEditing] = useDraftedEditing<
    LineAnchor & {
      id?: string;
      text: string;
      attachments: Attachment[];
      restored?: boolean;
    }
  >(`doc:${item.id}:${round}`, { threads, readOnly });
  const [oldTexts, setOldTexts] = React.useState<Record<string, string | null>>(
    {},
  );
  const requestedTextsRef = React.useRef<Set<string>>(new Set());
  const aliveRef = React.useRef(true);
  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  React.useEffect(() => {
    if (showDiff) setView("source");
  }, [showDiff]);

  React.useEffect(() => {
    if (!attPorts.attachmentText || item.status === "deleted") return;
    const needed = new Set<string>();
    for (const th of threads) {
      if (th.anchor.kind !== "attachmentLine") continue;
      if (isThreadOnShownVersion(th, item)) continue;
      // 左侧锚点引用的是 attachmentId 之前的版本，不拉取 attachmentId 本身的正文。
      if (th.anchor.side === "original") continue;
      if (isThreadOnPrevVersion(th, item, round) && item.original !== undefined)
        continue;
      const attId = th.anchor.attachmentId;
      if (!attId || requestedTextsRef.current.has(attId)) {
        continue;
      }
      needed.add(attId);
    }
    if (needed.size === 0) return;
    for (const attId of needed) {
      requestedTextsRef.current.add(attId);
      void attPorts
        .attachmentText({
          id: attId,
          sha256: attId,
          name: item.name,
          size: 0,
          mime: item.mime,
        })
        .then((text) => {
          if (aliveRef.current) {
            setOldTexts((prev) => ({ ...prev, [attId]: text }));
          }
        })
        .catch(() => {
          if (aliveRef.current) {
            setOldTexts((prev) => ({ ...prev, [attId]: null }));
          }
        });
    }
  }, [attPorts, item, round, threads]);

  const effectiveView = isMarkdown ? view : "source";
  const unresolved = threads.filter((c) => !c.resolved).length;

  const resolvedEntries = React.useMemo(() => {
    return threads
      .filter((th) => th.anchor.kind === "attachmentLine")
      .map((th) => {
        const a = th.anchor as Extract<
          typeof th.anchor,
          { kind: "attachmentLine" }
        >;
        const cachedOld =
          a.attachmentId in oldTexts ? oldTexts[a.attachmentId] : undefined;
        const resolved = resolveDeliverableThread(th, {
          item,
          shownRound: round,
          threadFileContent: cachedOld,
        });
        const applied = applyResolvedThread(th, {
          outdated: resolved.outdated,
          placement: resolved.anchor ? "line" : "header",
          anchor: resolved.anchor,
          snippet: resolved.snippet,
        });
        const anchor: LineAnchor = resolved.anchor ?? {
          side: a.side,
          startLine: a.startLine,
          endLine: a.endLine,
        };
        return {
          thread: applied,
          resolved,
          anchor,
          placement: resolved.anchor ? ("line" as const) : ("header" as const),
        };
      });
  }, [item, oldTexts, round, threads]);

  const headerEntries = React.useMemo(
    () =>
      resolvedEntries.filter(
        (x) => x.placement === "header" && x.thread.id !== editing?.id,
      ),
    [editing?.id, resolvedEntries],
  );

  const byKey = React.useMemo(
    () => new Map(resolvedEntries.map((x) => [x.thread.id, x])),
    [resolvedEntries],
  );

  const items: AnchoredItem[] = React.useMemo(
    () =>
      resolvedEntries
        .filter((x) => x.placement === "line" && x.thread.id !== editing?.id)
        .map(({ thread, resolved, anchor }) => ({
          key: thread.id,
          anchor,
          tone: thread.draft
            ? "draft"
            : thread.resolved
              ? "resolved"
              : resolved.outdated
                ? "outdated"
                : "open",
        })),
    [editing?.id, resolvedEntries],
  );

  const stats = React.useMemo(
    () =>
      item.status === "modified" &&
      item.original !== undefined &&
      item.modified !== undefined
        ? quickLineDiffStats(item.original, item.modified)
        : null,
    [item.modified, item.original, item.status],
  );

  const diffFile: Pick<ReviewFileChange, "path" | "oldPath" | "status"> & {
    original: string;
    modified: string;
  } = React.useMemo(
    () => ({
      path: item.name,
      status:
        item.status === "added"
          ? "added"
          : item.status === "deleted"
            ? "deleted"
            : "modified",
      original: item.original ?? "",
      modified: item.modified ?? "",
    }),
    [item.name, item.status, item.original, item.modified],
  );

  const blocks = React.useMemo(
    () => (isMarkdown ? splitMarkdownBlocks(item.modified ?? "") : []),
    [isMarkdown, item.modified],
  );

  // 源码视图是懒加载的，跳转后要等讨论卡真的出现；卸载或改跳别处时停止这次等待。
  const jumpTimer = React.useRef<number | undefined>(undefined);
  React.useEffect(() => () => window.clearTimeout(jumpTimer.current), []);

  const jumpToThreadInSource = (tid: string) => {
    setView("source");
    window.clearTimeout(jumpTimer.current);
    let left = 20;
    const escaped =
      typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(tid)
        : tid;
    const tick = () => {
      const el = document.querySelector<HTMLElement>(
        `[data-testid="review-thread"][data-thread-id="${escaped}"]`,
      );
      if (el) {
        el.scrollIntoView({ block: "center" });
      } else if (left-- > 0) {
        jumpTimer.current = window.setTimeout(tick, 80);
      }
    };
    jumpTimer.current = window.setTimeout(tick, 40);
  };

  const renderThread = (key: string) => {
    const entry = byKey.get(key);
    if (!entry) return null;
    const { thread: th, resolved, anchor } = entry;
    return (
      <ThreadCard
        thread={th}
        ui={ui}
        live={live}
        readOnly={readOnly}
        removed={resolved.removed}
        onReply={(input) => onReply(th.id, input)}
        onResolve={(r) => onResolve(th.id, r)}
        onEditDraft={() =>
          setEditing({
            side: anchor.side,
            startLine: anchor.startLine,
            endLine: anchor.endLine,
            id: th.id,
            text: th.messages[0]?.body ?? "",
            attachments: th.messages[0]?.attachments ?? [],
          })
        }
        onDeleteDraft={() => onDeleteDraft(th.id)}
      />
    );
  };

  const renderEditor = () =>
    editing ? (
      <CommentEditor
        anchor={{
          kind: "attachmentLine",
          attachmentId: item.id,
          name: item.name,
          side: editing.side,
          startLine: editing.startLine,
          endLine: editing.endLine,
        }}
        text={editing.text}
        autoFocus={!editing.restored}
        attachments={editing.attachments}
        existing={Boolean(editing.id)}
        onChange={(text) => setEditing((e) => (e ? { ...e, text } : e))}
        onAttachmentsChange={(next) =>
          setEditing((e) =>
            e
              ? {
                  ...e,
                  attachments:
                    typeof next === "function" ? next(e.attachments) : next,
                }
              : e,
          )
        }
        onCancel={() => setEditing(null)}
        onSubmit={() => {
          const e = editing;
          if (!e.text.trim() && e.attachments.length === 0) return;
          const atts = e.attachments.length > 0 ? e.attachments : undefined;
          const req = e.id
            ? onUpdateDraft(e.id, e.text.trim(), atts)
            : onAddThread(
                { side: e.side, startLine: e.startLine, endLine: e.endLine },
                e.text.trim(),
                atts,
                extractSnippet(
                  e.side === "original" ? item.original : item.modified,
                  e.startLine,
                  e.endLine,
                ),
              );
          return Promise.resolve(req).then(() => {
            setEditing(null);
          });
        }}
      />
    ) : null;

  const viewToggle =
    isMarkdown && !item.unavailable && item.status !== "deleted" ? (
      <SegmentedControl
        value={view}
        onValueChange={(v: string) => v && setView(v as "preview" | "source")}
        aria-label={item.name}
      >
        <SegmentedControlItem
          value="preview"
          data-testid={`doc-view-preview-${item.id}`}
          className="h-6 cursor-pointer px-2 text-2xs"
        >
          {t("review.deliverable.preview")}
        </SegmentedControlItem>
        <SegmentedControlItem
          value="source"
          data-testid={`doc-view-source-${item.id}`}
          className="h-6 cursor-pointer px-2 text-2xs"
        >
          {t("review.deliverable.source")}
        </SegmentedControlItem>
      </SegmentedControl>
    ) : null;

  return (
    <section
      data-review-deliverable={item.id}
      data-name={item.name}
      data-deliverable-kind={item.kind}
      data-doc-view={effectiveView}
      className="mb-2 bg-sheet"
    >
      {bare ? (
        viewToggle ? (
          <div className="mb-2 flex items-center justify-end">{viewToggle}</div>
        ) : null
      ) : (
        <DeliverableCardHeader
          title={item.name}
          icon={
            isMarkdown ? (
              <FileText className="size-3.5" aria-hidden="true" />
            ) : (
              <FileCode2 className="size-3.5" aria-hidden="true" />
            )
          }
          status={item.status}
          meta={
            stats ? (
              <span
                aria-hidden="true"
                className="inline-flex shrink-0 items-center gap-1 font-mono text-2xs font-medium"
              >
                {stats.added > 0 ? (
                  <span className="text-status-running-text">
                    +{stats.added}
                  </span>
                ) : null}
                {stats.deleted > 0 ? (
                  <span className="text-destructive-text">
                    −{stats.deleted}
                  </span>
                ) : null}
              </span>
            ) : null
          }
          unresolved={unresolved}
          seen={seen}
          onToggleViewed={onToggleViewed}
          copyText={item.name}
          extra={viewToggle}
        />
      )}
      {seen ? null : item.status === "deleted" ? (
        <div className="bg-sheet">
          <div className="px-4 py-4 text-xs text-muted-foreground">
            {t("review.deliverable.deletedHint")}
          </div>
          {resolvedEntries.length > 0 ? (
            <div className="py-1.5">
              {resolvedEntries.map((x) => (
                <React.Fragment key={x.thread.id}>
                  {renderThread(x.thread.id)}
                </React.Fragment>
              ))}
            </div>
          ) : null}
        </div>
      ) : item.unavailable ? (
        <DeliverableUnavailable
          name={item.name}
          unavailable={item.unavailable}
          onRetry={onRetry}
        />
      ) : effectiveView === "preview" ? (
        <div
          data-testid={`doc-preview-${item.id}`}
          className={cn("bg-sheet", bare ? "py-1" : "px-4 py-4 sm:px-5")}
        >
          <div className={cn(!bare && "max-w-[48rem] pl-6", "space-y-3")}>
            {blocks.length > 0 ? (
              blocks.map((block) => {
                const blockThreads = resolvedEntries.filter(
                  (x) =>
                    x.anchor.startLine <= block.endLine &&
                    x.anchor.endLine >= block.startLine,
                );
                return (
                  <div
                    key={`${block.startLine}-${block.endLine}`}
                    className="group/block relative flex items-start gap-2"
                  >
                    <div className="min-w-0 flex-1">
                      <MarkdownText text={block.text} />
                    </div>
                    {blockThreads.length > 0 ? (
                      <button
                        type="button"
                        data-testid="doc-block-comments"
                        title={t("review.deliverable.jumpToSource", {
                          line: blockThreads[0].anchor.startLine,
                        })}
                        onClick={() =>
                          jumpToThreadInSource(blockThreads[0].thread.id)
                        }
                        className={cn(
                          "mt-1 inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md bg-primary-soft px-1.5 py-0.5 font-mono text-2xs font-medium text-primary-text transition-colors hover:bg-primary/20 focus-visible:focus-outline",
                          // 一行字的段落彼此只隔 36px，透明区会盖住下一段的。
                          isTouch && "min-h-11 min-w-11 justify-center",
                        )}
                      >
                        <MessageSquare className="size-3" aria-hidden="true" />
                        {blockThreads.length}
                      </button>
                    ) : null}
                  </div>
                );
              })
            ) : (
              <MarkdownText text={item.modified ?? ""} />
            )}
            {resolvedEntries.length > 0 ? (
              <div
                data-testid="doc-preview-discussions"
                className="mt-4 flex flex-wrap items-center gap-1.5 pt-2"
              >
                <span className="inline-flex items-center gap-1 text-2xs font-medium text-muted-foreground">
                  <MessageSquare className="size-3" aria-hidden="true" />
                  {t("review.deliverable.viewDiscussions", {
                    count: resolvedEntries.length,
                  })}
                </span>
                {resolvedEntries.map(({ thread: th, resolved, anchor }) => (
                  <button
                    key={th.id}
                    type="button"
                    data-testid={`doc-preview-jump-${th.id}`}
                    title={t("review.deliverable.jumpToSource", {
                      line: anchor.startLine,
                    })}
                    onClick={() => jumpToThreadInSource(th.id)}
                    className={cn(
                      "inline-flex max-w-[260px] cursor-pointer items-center gap-1.5 rounded-md bg-field-fill px-2 py-0.5 text-2xs text-foreground transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
                      th.resolved && "opacity-60",
                      isTouch && "min-h-11",
                    )}
                  >
                    <span className="shrink-0 font-mono text-2xs text-primary-text">
                      L{anchor.startLine}
                    </span>
                    <span className="truncate">
                      {th.messages[0]?.body ?? ""}
                    </span>
                    {resolved.outdated ? (
                      <span className="shrink-0 rounded bg-status-waiting-bg px-1 text-2xs text-status-waiting-text">
                        {t("review.thread.outdated")}
                      </span>
                    ) : null}
                  </button>
                ))}
              </div>
            ) : null}
          </div>
        </div>
      ) : showDiff ? (
        <div data-testid={`doc-diff-${item.id}`} data-selectable-text="true">
          {headerEntries.length > 0 ? (
            <div className="py-1.5">
              {headerEntries.map((x) => (
                <React.Fragment key={x.thread.id}>
                  {renderThread(x.thread.id)}
                </React.Fragment>
              ))}
            </div>
          ) : null}
          <React.Suspense
            fallback={<PreviewSkeleton label={t("review.diff.loadingFile")} />}
          >
            <LazyPierreDiff
              file={diffFile}
              mode={mode}
              theme={theme}
              items={items}
              editing={editing}
              readOnly={readOnly}
              onStartComment={(a) =>
                setEditing({ ...a, text: "", attachments: [] })
              }
              renderItem={renderThread}
              renderEditor={renderEditor}
            />
          </React.Suspense>
        </div>
      ) : (
        <div data-testid={`doc-source-${item.id}`}>
          {headerEntries.length > 0 ? (
            <div className="py-1.5">
              {headerEntries.map((x) => (
                <React.Fragment key={x.thread.id}>
                  {renderThread(x.thread.id)}
                </React.Fragment>
              ))}
            </div>
          ) : null}
          <React.Suspense
            fallback={<PreviewSkeleton label={t("review.diff.loadingFile")} />}
          >
            <LazyPierreSingleFile
              name={item.name}
              contents={item.modified ?? ""}
              theme={theme}
              items={items}
              editing={editing}
              readOnly={readOnly}
              onStartComment={(a) =>
                setEditing({ ...a, text: "", attachments: [] })
              }
              renderItem={renderThread}
              renderEditor={renderEditor}
            />
          </React.Suspense>
        </div>
      )}
    </section>
  );
}
