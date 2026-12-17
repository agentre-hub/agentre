// 懒加载的 @pierre/diffs 渲染器封装：
// - 仅本文件引用 @pierre/diffs，由 ReviewFiles 经 React.lazy 按需加载，看板与对话首屏不承担其体积；
// - 使用 shiki-js（纯 JS 正则引擎，无 WASM、无网络请求）且 disableWorkerPool（Wails webview 兼容）；
// - 自动展开包含讨论锚点的折叠未改动区；
// - 配色通过 --diffs-* CSS 变量跟随 useTheme 的浅/暗色，讨论行标记与复制规则注入 shadow root。
import {
  i18n as diffsI18n,
  parseDiffFromFile,
  type ContextContent,
  type FileDiffMetadata,
  type Hunk,
  type LineAnnotation,
} from "@pierre/diffs";
import {
  FileDiff,
  File as PierreFile,
  type DiffLineAnnotation,
  type FileDiffOptions,
  type FileOptions,
  type SelectedLineRange,
} from "@pierre/diffs/react";
import * as React from "react";

import { useUiTranslation } from "../i18n";

import type {
  AnchoredItem,
  DiffViewMode,
  LineAnchor,
  ReviewFileChange,
} from "./types";

import "./pierre-diff.css";

type Meta = { key: string };

/** 编辑框的 annotation key；放在列表最后，插进来不会挪动已有讨论的下标。 */
const EDITOR_KEY = "\u0000editor";
const MARK_STYLE_ATTR = "data-review-marks";

type Side = "deletions" | "additions";
const sideOf = (a: { side?: "original" }): Side =>
  a.side === "original" ? "deletions" : "additions";

/** 库给的范围（可能倒着拖、可能跨两侧）→ 我们的锚点；跨侧时退成松手那一行。 */
export function toLineAnchor(r: SelectedLineRange): LineAnchor {
  const s = r.side ?? "additions";
  const e = r.endSide ?? s;
  if (s !== e) {
    return e === "deletions"
      ? { side: "original", startLine: r.end, endLine: r.end }
      : { startLine: r.end, endLine: r.end };
  }
  const startLine = Math.min(r.start, r.end);
  const endLine = Math.max(r.start, r.end);
  return s === "deletions"
    ? { side: "original", startLine, endLine }
    : { startLine, endLine };
}

/**
 * 若某条讨论锚点落在折叠的未改动区（某个 hunk 的 collapsedBefore 或末尾折叠区），
 * 把那一段展开成上下文行，确保讨论卡片可见且不误展其它无关折叠区。
 */
export function expandHunksForAnchors(
  fileDiff: FileDiffMetadata,
  anchors: LineAnchor[],
): FileDiffMetadata {
  if (anchors.length === 0 || fileDiff.isPartial) return fileDiff;
  const hunks = fileDiff.hunks;
  if (hunks.length === 0) return fileDiff;

  let changed = false;
  const nextHunks: Hunk[] = hunks.map((h) => ({
    ...h,
    hunkContent: [...h.hunkContent],
  }));

  const anchorHitsGap = (
    addStart: number,
    addEnd: number,
    delStart: number,
    delEnd: number,
  ) =>
    anchors.some((a) => {
      if (a.side === "original") {
        return a.startLine <= delEnd && a.endLine >= delStart;
      }
      return a.startLine <= addEnd && a.endLine >= addStart;
    });

  // 1. 检查每个 hunk 之前的 collapsedBefore 折叠区。
  for (let i = 0; i < nextHunks.length; i++) {
    const h = nextHunks[i];
    if (h.collapsedBefore <= 0) continue;

    const gapAddEnd = h.additionStart - 1;
    const gapAddStart = gapAddEnd - h.collapsedBefore + 1;
    const gapDelEnd = h.deletionStart - 1;
    const gapDelStart = gapDelEnd - h.collapsedBefore + 1;

    if (!anchorHitsGap(gapAddStart, gapAddEnd, gapDelStart, gapDelEnd)) {
      continue;
    }

    const gapCount = h.collapsedBefore;
    const ctx: ContextContent = {
      type: "context",
      lines: gapCount,
      additionLineIndex: Math.max(0, h.additionLineIndex - gapCount),
      deletionLineIndex: Math.max(0, h.deletionLineIndex - gapCount),
    };

    h.hunkContent = [ctx, ...h.hunkContent];
    h.additionStart -= gapCount;
    h.additionCount += gapCount;
    h.additionLineIndex = ctx.additionLineIndex;
    h.deletionStart -= gapCount;
    h.deletionCount += gapCount;
    h.deletionLineIndex = ctx.deletionLineIndex;
    h.splitLineCount += gapCount;
    h.unifiedLineCount += gapCount;
    h.splitLineStart -= gapCount;
    h.unifiedLineStart -= gapCount;
    h.collapsedBefore = 0;
    changed = true;
  }

  // 2. 检查最后一个 hunk 之后的末尾折叠区。
  const last = nextHunks[nextHunks.length - 1];
  const tailAddStart = last.additionStart + last.additionCount;
  const tailAddEnd = fileDiff.additionLines.length;
  const tailDelStart = last.deletionStart + last.deletionCount;
  const tailDelEnd = fileDiff.deletionLines.length;
  const tailCount = Math.min(
    Math.max(0, tailAddEnd - tailAddStart + 1),
    Math.max(0, tailDelEnd - tailDelStart + 1),
  );

  if (
    tailCount > 0 &&
    anchorHitsGap(
      tailAddStart,
      tailAddStart + tailCount - 1,
      tailDelStart,
      tailDelStart + tailCount - 1,
    )
  ) {
    const ctx: ContextContent = {
      type: "context",
      lines: tailCount,
      additionLineIndex: last.additionLineIndex + last.additionCount,
      deletionLineIndex: last.deletionLineIndex + last.deletionCount,
    };
    last.hunkContent = [...last.hunkContent, ctx];
    last.additionCount += tailCount;
    last.deletionCount += tailCount;
    last.splitLineCount += tailCount;
    last.unifiedLineCount += tailCount;
    changed = true;
  }

  if (!changed) return fileDiff;
  return {
    ...fileDiff,
    hunks: nextHunks,
  };
}

/**
 * 库自带控件交互态 + 复制规则：
 * - 展开按钮 / 分隔条悬停铺底色；
 * - 行号列与 +/- 标记 user-select: none，跨文件选中复制时只复制纯代码正文。
 */
const CHROME_CSS = `
[data-expand-button]:hover, [data-expand-index] [data-separator-content]:hover {
  background-color: color-mix(in oklab, var(--foreground) 7%, var(--muted)); color: var(--foreground); text-decoration: none;
}
[data-gutter], [data-column-number], [data-gutter-utility], [data-line-indicator], [data-separator-wrapper] {
  user-select: none !important;
  -webkit-user-select: none !important;
}`;

type Rows = { gutter: string[]; content: string[] };

function rowSelectors(mode: DiffViewMode, side: Side, n: number): Rows {
  if (mode === "split") {
    const col = side === "deletions" ? "[data-deletions]" : "[data-additions]";
    return {
      gutter: [`${col} [data-column-number="${n}"]`],
      content: [`${col} [data-line="${n}"]`],
    };
  }
  if (side === "additions") {
    const notDel = ':not([data-line-type="change-deletion"])';
    return {
      gutter: [`[data-unified] [data-column-number="${n}"]${notDel}`],
      content: [`[data-unified] [data-line="${n}"]${notDel}`],
    };
  }
  return {
    gutter: [
      `[data-unified] [data-column-number="${n}"][data-line-type="change-deletion"]`,
    ],
    content: [
      `[data-unified] [data-line="${n}"][data-line-type="change-deletion"]`,
      `[data-unified] [data-alt-line="${n}"]:not([data-line-type^="change"])`,
    ],
  };
}

function rangeRows(mode: DiffViewMode, anchors: LineAnchor[]): Rows {
  const out: Rows = { gutter: [], content: [] };
  for (const a of anchors) {
    for (let n = a.startLine; n <= a.endLine && n - a.startLine < 400; n++) {
      const r = rowSelectors(mode, sideOf(a), n);
      out.gutter.push(...r.gutter);
      out.content.push(...r.content);
    }
  }
  return out;
}

function markCSS(
  mode: DiffViewMode,
  items: AnchoredItem[],
  editing: LineAnchor | null,
): string {
  const css: string[] = [CHROME_CSS];
  const open = rangeRows(
    mode,
    items.filter((it) => it.tone !== "resolved").map((it) => it.anchor),
  );
  if (open.gutter.length) {
    css.push(
      `${open.gutter.join(",\n")} { color: var(--review-mark-fg) !important; box-shadow: inset -2px 0 0 var(--review-mark); }`,
    );
  }
  const orphan = open.content.filter((s) => s.includes("data-alt-line"));
  if (orphan.length) {
    css.push(
      `${orphan.join(",\n")} { box-shadow: inset 2px 0 0 var(--review-mark); }`,
    );
  }
  if (editing) {
    const r = rangeRows(mode, [editing]);
    css.push(
      `${[...r.gutter, ...r.content].join(",\n")} { background-color: var(--review-editing-bg) !important; }`,
    );
  }
  return css.join("\n");
}

export interface PierreDiffProps {
  file: Pick<ReviewFileChange, "path" | "oldPath" | "status"> & {
    original: string;
    modified: string;
  };
  mode: DiffViewMode;
  theme: "light" | "dark";
  items: AnchoredItem[];
  editing: LineAnchor | null;
  readOnly: boolean;
  onStartComment: (anchor: LineAnchor) => void;
  renderItem: (key: string) => React.ReactNode;
  renderEditor: () => React.ReactNode;
}

function PierreDiffImpl({
  file,
  mode,
  theme,
  items,
  editing,
  readOnly,
  onStartComment,
  renderItem,
  renderEditor,
}: PierreDiffProps) {
  const { t, i18n } = useUiTranslation();
  const locale = i18n.language || "en";

  React.useEffect(() => {
    // pierre 内部插值占位符是 {count}，i18next 的占位符是 {{count}}，这里透传占位串交给 pierre 替换。
    diffsI18n.set({
      locale,
      messages: {
        unmodifiedLines: t("review.diff.unmodifiedLines", {
          count: "{count}" as unknown as number,
        }),
        unknownUnmodifiedLines: t("review.diff.unknownUnmodifiedLines"),
        loadingUnchangedLines: t("review.diff.loadingUnchangedLines"),
        failedToLoadUnchangedLines: t("review.diff.failedToLoadUnchangedLines"),
        expandAll: t("review.diff.expandAll"),
        expandLine: t("review.diff.expandLine"),
        noNewlineAtEndOfFile: t("review.diff.noNewlineAtEndOfFile"),
      },
    });
  }, [locale, t]);

  const rawDiff = React.useMemo(
    () =>
      parseDiffFromFile(
        file.status === "added"
          ? null
          : { name: file.oldPath ?? file.path, contents: file.original },
        file.status === "deleted"
          ? null
          : { name: file.path, contents: file.modified },
      ),
    [file.path, file.oldPath, file.status, file.original, file.modified],
  );

  const anchorSig =
    items
      .map(
        (it) =>
          `${it.key}|${sideOf(it.anchor)}|${it.anchor.startLine}-${it.anchor.endLine}`,
      )
      .join(";") +
    (editing
      ? `;E|${sideOf(editing)}|${editing.startLine}-${editing.endLine}`
      : "");

  const fileDiff = React.useMemo(() => {
    const anchors = items.map((it) => it.anchor);
    if (editing) anchors.push(editing);
    return expandHunksForAnchors(rawDiff, anchors);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rawDiff, anchorSig]);

  const startRef = React.useRef(onStartComment);
  React.useLayoutEffect(() => {
    startRef.current = onStartComment;
  }, [onStartComment]);

  const options = React.useMemo<FileDiffOptions<Meta, undefined>>(
    () => ({
      diffStyle: mode,
      theme: { light: "github-light-default", dark: "github-dark-default" },
      themeType: theme,
      preferredHighlighter: "shiki-js",
      disableFileHeader: true,
      overflow: "scroll",
      hunkSeparators: "line-info",
      expansionLineCount: 20,
      lineHoverHighlight: readOnly ? "disabled" : "both",
      ...(readOnly
        ? {}
        : {
            enableGutterUtility: true,
            onGutterUtilityClick: (r: SelectedLineRange) =>
              startRef.current(toLineAnchor(r)),
            enableLineSelection: true,
            onLineSelectionEnd: (r: SelectedLineRange | null) => {
              if (r) startRef.current(toLineAnchor(r));
            },
          }),
    }),
    [mode, theme, readOnly],
  );

  const annotations = React.useMemo<DiffLineAnnotation<Meta>[]>(() => {
    const list: DiffLineAnnotation<Meta>[] = items.map((it) => ({
      side: sideOf(it.anchor),
      lineNumber: it.anchor.endLine,
      metadata: { key: it.key },
    }));
    if (editing) {
      list.push({
        side: sideOf(editing),
        lineNumber: editing.endLine,
        metadata: { key: EDITOR_KEY },
      });
    }
    return list;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [anchorSig]);

  const css = markCSS(mode, items, editing);
  const host = React.useRef<HTMLDivElement>(null);
  React.useLayoutEffect(() => {
    const root = host.current?.querySelector("diffs-container")?.shadowRoot;
    if (!root) return;
    let el = root.querySelector<HTMLStyleElement>(`style[${MARK_STYLE_ATTR}]`);
    if (!el) {
      el = document.createElement("style");
      el.setAttribute(MARK_STYLE_ATTR, "");
      root.appendChild(el);
    }
    if (el.textContent !== css) el.textContent = css;
  });

  return (
    <div
      ref={host}
      data-testid="review-pierre"
      data-selectable-text="true"
      className="review-pierre-host"
    >
      <FileDiff<Meta, undefined>
        className="review-pierre"
        fileDiff={fileDiff}
        options={options}
        disableWorkerPool
        lineAnnotations={annotations}
        selectedLines={null}
        renderAnnotation={(a) => (
          <React.Fragment key={a.metadata.key}>
            {a.metadata.key === EDITOR_KEY
              ? renderEditor()
              : renderItem(a.metadata.key)}
          </React.Fragment>
        )}
      />
    </div>
  );
}

const PierreDiff = React.memo(
  PierreDiffImpl,
  (a, b) =>
    a.file.path === b.file.path &&
    a.file.oldPath === b.file.oldPath &&
    a.file.status === b.file.status &&
    a.file.original === b.file.original &&
    a.file.modified === b.file.modified &&
    a.mode === b.mode &&
    a.theme === b.theme &&
    a.readOnly === b.readOnly &&
    a.items.length === 0 &&
    b.items.length === 0 &&
    !a.editing &&
    !b.editing,
);

export default PierreDiff;

function toSingleLineAnchor(r: SelectedLineRange): LineAnchor {
  const startLine = Math.min(r.start, r.end);
  const endLine = Math.max(r.start, r.end);
  return { startLine, endLine };
}

function fileMarkCSS(
  items: AnchoredItem[],
  editing: LineAnchor | null,
): string {
  const css: string[] = [];
  const collect = (anchors: LineAnchor[]) => {
    const gutter: string[] = [];
    const content: string[] = [];
    for (const a of anchors) {
      for (let n = a.startLine; n <= a.endLine && n - a.startLine < 400; n++) {
        gutter.push(`[data-column-number="${n}"]`);
        content.push(`[data-line="${n}"]`);
      }
    }
    return { gutter, content };
  };
  const open = items
    .filter((it) => it.tone === "open" || it.tone === "draft")
    .map((it) => it.anchor);
  if (open.length) {
    const r = collect(open);
    css.push(
      `${r.gutter.join(",\n")} { color: var(--primary-text) !important; font-weight: 600; box-shadow: inset -2px 0 0 var(--primary); }`,
    );
  }
  const outdated = items
    .filter((it) => it.tone === "outdated")
    .map((it) => it.anchor);
  if (outdated.length) {
    const r = collect(outdated);
    css.push(
      `${r.gutter.join(",\n")} { color: var(--status-waiting-text) !important; font-weight: 600; box-shadow: inset -2px 0 0 var(--status-waiting); }`,
    );
  }
  if (editing) {
    const r = collect([editing]);
    css.push(
      `${[...r.gutter, ...r.content].join(",\n")} { background-color: var(--review-editing-bg) !important; }`,
    );
  }
  return css.join("\n");
}

export interface PierreSingleFileProps {
  name: string;
  contents: string;
  theme: "light" | "dark";
  items: AnchoredItem[];
  editing: LineAnchor | null;
  readOnly: boolean;
  onStartComment: (a: LineAnchor) => void;
  renderItem: (key: string) => React.ReactNode;
  renderEditor: () => React.ReactNode;
}

/** 供 Markdown / 纯文本附件源码视图复用的单文件 pierre 渲染器（同在懒加载模块内）。 */
export function PierreSingleFile({
  name,
  contents,
  theme,
  items,
  editing,
  readOnly,
  onStartComment,
  renderItem,
  renderEditor,
}: PierreSingleFileProps) {
  const startRef = React.useRef(onStartComment);
  React.useLayoutEffect(() => {
    startRef.current = onStartComment;
  }, [onStartComment]);

  const fileObj = React.useMemo(() => ({ name, contents }), [name, contents]);

  const options = React.useMemo<FileOptions<Meta, undefined>>(
    () => ({
      theme: { light: "github-light-default", dark: "github-dark-default" },
      themeType: theme,
      preferredHighlighter: "shiki-js",
      disableFileHeader: true,
      overflow: "scroll",
      ...(readOnly
        ? {}
        : {
            enableGutterUtility: true,
            onGutterUtilityClick: (r: SelectedLineRange) =>
              startRef.current(toSingleLineAnchor(r)),
            enableLineSelection: true,
            onLineSelectionEnd: (r: SelectedLineRange | null) => {
              if (r) startRef.current(toSingleLineAnchor(r));
            },
          }),
    }),
    [theme, readOnly],
  );

  const sig =
    items.map((it) => `${it.key}|${it.anchor.endLine}`).join(";") +
    (editing ? `;E|${editing.endLine}` : "");

  const annotations = React.useMemo<LineAnnotation<Meta>[]>(() => {
    const list: LineAnnotation<Meta>[] = items.map((it) => ({
      lineNumber: it.anchor.endLine,
      metadata: { key: it.key },
    }));
    if (editing) {
      list.push({ lineNumber: editing.endLine, metadata: { key: EDITOR_KEY } });
    }
    return list;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig]);

  const css = fileMarkCSS(items, editing);
  const host = React.useRef<HTMLDivElement>(null);
  React.useLayoutEffect(() => {
    const root = host.current?.querySelector("diffs-container")?.shadowRoot;
    if (!root) return;
    let el = root.querySelector<HTMLStyleElement>(`style[${MARK_STYLE_ATTR}]`);
    if (!el) {
      el = document.createElement("style");
      el.setAttribute(MARK_STYLE_ATTR, "");
      root.appendChild(el);
    }
    if (el.textContent !== css) el.textContent = css;
  });

  return (
    <div
      ref={host}
      data-testid="deliverable-pierre-file"
      data-selectable-text="true"
      className="review-pierre-host"
    >
      <PierreFile<Meta, undefined>
        className="review-pierre"
        file={fileObj}
        options={options}
        disableWorkerPool
        lineAnnotations={annotations}
        selectedLines={null}
        renderAnnotation={(a) => (
          <React.Fragment key={a.metadata.key}>
            {a.metadata.key === EDITOR_KEY
              ? renderEditor()
              : renderItem(a.metadata.key)}
          </React.Fragment>
        )}
      />
    </div>
  );
}
