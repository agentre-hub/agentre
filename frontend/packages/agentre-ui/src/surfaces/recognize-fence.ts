/**
 * 代码块（围栏）识别器与基础行/缩进/块上下文扫描原语。
 *
 * 只负责按 CommonMark 规则识别围栏代码块边界、列表项缩进上下文与缩进代码块，
 * 不了解插件登记表、标签语法或渲染方式。
 */

export interface WorkCounter {
  steps: number;
}

export interface TextLine {
  readonly start: number;
  readonly contentEnd: number;
  readonly lineEnd: number;
}

interface LeadingIndent {
  readonly columns: number;
  readonly offset: number;
}

interface ListMarkerMatch {
  readonly contentIndent: number;
  readonly afterMarkerOffset: number;
  readonly afterMarkerCol: number;
}

interface FenceOpenMatch {
  readonly fenceStart: number;
  readonly markerChar: "`" | "~";
  readonly markerLength: number;
  readonly language: string;
  readonly indentColumns: number;
  readonly containerIndent: number;
}

interface FenceBlockMatch {
  readonly start: number;
  readonly end: number;
  readonly endLineIndex: number;
  readonly language: string;
  readonly content: string;
  readonly complete: boolean;
}

interface LineBlockClassification {
  readonly kind: "blank" | "indented-code" | "fence" | "content";
  readonly indent: LeadingIndent;
  readonly fenceOpen: FenceOpenMatch | null;
}

const CHAR_TAB = 9;
const CHAR_LF = 10;
const CHAR_CR = 13;
const CHAR_SPACE = 32;
const CHAR_RPAREN = 41;
const CHAR_ASTERISK = 42;
const CHAR_PLUS = 43;
const CHAR_DASH = 45;
const CHAR_DOT = 46;
const CHAR_ZERO = 48;
const CHAR_NINE = 57;
const CHAR_UNDERSCORE = 95;
const CHAR_BACKTICK = 96;
const CHAR_TILDE = 126;

/**
 * 线性切分所有行并保留原字节偏移（兼容 LF、CRLF 与孤立 CR）。
 * 末尾若有换行符，追加一个空尾行以准确表达流式未闭合块末尾的换行。
 */
export function indexLines(text: string, stats?: WorkCounter): TextLine[] {
  const len = text.length;
  if (len === 0) return [];

  const lines: TextLine[] = [];
  let lineStart = 0;
  let i = 0;

  while (i < len) {
    if (stats) stats.steps += 1;
    const ch = text.charCodeAt(i);
    if (ch === CHAR_LF) {
      lines.push({ start: lineStart, contentEnd: i, lineEnd: i + 1 });
      i += 1;
      lineStart = i;
    } else if (ch === CHAR_CR) {
      const nextIsLf = i + 1 < len && text.charCodeAt(i + 1) === CHAR_LF;
      const lineEnd = nextIsLf ? i + 2 : i + 1;
      lines.push({ start: lineStart, contentEnd: i, lineEnd });
      i = lineEnd;
      lineStart = i;
    } else {
      i += 1;
    }
  }

  if (lineStart <= len) {
    lines.push({ start: lineStart, contentEnd: len, lineEnd: len });
  }
  return lines;
}

/** 统计行首空白占据的列宽（制表符按 4 列对齐展开，符合 CommonMark）。 */
export function measureLeadingIndent(
  text: string,
  start: number,
  end: number,
  startCol = 0,
  stats?: WorkCounter,
): LeadingIndent {
  let col = startCol;
  let offset = start;
  while (offset < end) {
    const ch = text.charCodeAt(offset);
    if (ch === CHAR_SPACE) {
      col += 1;
      offset += 1;
      if (stats) stats.steps += 1;
    } else if (ch === CHAR_TAB) {
      col += 4 - (col % 4);
      offset += 1;
      if (stats) stats.steps += 1;
    } else {
      break;
    }
  }
  return { columns: col, offset };
}

function dedentLine(
  text: string,
  start: number,
  end: number,
  maxColumns: number,
  stats?: WorkCounter,
): string {
  if (maxColumns <= 0 || start >= end) {
    return text.slice(start, end);
  }
  let col = 0;
  let offset = start;
  while (offset < end && col < maxColumns) {
    const ch = text.charCodeAt(offset);
    if (ch === CHAR_SPACE) {
      col += 1;
      offset += 1;
      if (stats) stats.steps += 1;
    } else if (ch === CHAR_TAB) {
      const nextCol = col + (4 - (col % 4));
      offset += 1;
      if (stats) stats.steps += 1;
      if (nextCol > maxColumns) {
        return " ".repeat(nextCol - maxColumns) + text.slice(offset, end);
      }
      col = nextCol;
    } else {
      break;
    }
  }
  return text.slice(offset, end);
}

function isThematicBreak(
  text: string,
  offset: number,
  contentEnd: number,
  stats?: WorkCounter,
): boolean {
  if (offset >= contentEnd) return false;
  const marker = text.charCodeAt(offset);
  if (
    marker !== CHAR_DASH &&
    marker !== CHAR_ASTERISK &&
    marker !== CHAR_UNDERSCORE
  ) {
    return false;
  }
  let count = 0;
  for (let i = offset; i < contentEnd; i += 1) {
    if (stats) stats.steps += 1;
    const ch = text.charCodeAt(i);
    if (ch === marker) {
      count += 1;
    } else if (ch !== CHAR_SPACE && ch !== CHAR_TAB) {
      return false;
    }
  }
  return count >= 3;
}

function parseListMarker(
  text: string,
  offset: number,
  contentEnd: number,
  startCol: number,
  stats?: WorkCounter,
): ListMarkerMatch | null {
  if (offset >= contentEnd) return null;
  if (isThematicBreak(text, offset, contentEnd, stats)) return null;

  const first = text.charCodeAt(offset);
  let markerEnd = offset;

  if (first === CHAR_DASH || first === CHAR_PLUS || first === CHAR_ASTERISK) {
    markerEnd = offset + 1;
  } else if (first >= CHAR_ZERO && first <= CHAR_NINE) {
    let digits = 0;
    while (markerEnd < contentEnd && digits < 9) {
      const ch = text.charCodeAt(markerEnd);
      if (ch < CHAR_ZERO || ch > CHAR_NINE) break;
      markerEnd += 1;
      digits += 1;
      if (stats) stats.steps += 1;
    }
    if (markerEnd >= contentEnd) return null;
    const delim = text.charCodeAt(markerEnd);
    if (delim !== CHAR_DOT && delim !== CHAR_RPAREN) return null;
    markerEnd += 1;
  } else {
    return null;
  }

  const markerEndCol = startCol + (markerEnd - offset);

  if (markerEnd === contentEnd) {
    return {
      contentIndent: markerEndCol + 1,
      afterMarkerOffset: markerEnd,
      afterMarkerCol: markerEndCol,
    };
  }

  const nextCh = text.charCodeAt(markerEnd);
  if (nextCh !== CHAR_SPACE && nextCh !== CHAR_TAB) {
    return null;
  }

  const afterWs = measureLeadingIndent(
    text,
    markerEnd,
    contentEnd,
    markerEndCol,
    stats,
  );
  const wsCols = afterWs.columns - markerEndCol;

  // 标记后仅余空白（空列表项）或缩进 >= 5 列（列表项内首行即缩进代码块）：
  // 按 CommonMark §5.2，正文缩进固定为 markerEndCol + 1。
  if (afterWs.offset === contentEnd || wsCols >= 5) {
    const stepOffset =
      text.charCodeAt(markerEnd) === CHAR_SPACE ? markerEnd + 1 : markerEnd;
    const stepCol =
      text.charCodeAt(markerEnd) === CHAR_SPACE
        ? markerEndCol + 1
        : markerEndCol;
    return {
      contentIndent: markerEndCol + 1,
      afterMarkerOffset: stepOffset,
      afterMarkerCol: stepCol,
    };
  }

  return {
    contentIndent: afterWs.columns,
    afterMarkerOffset: afterWs.offset,
    afterMarkerCol: afterWs.columns,
  };
}

/** 校验并归一化代码块语言名（忽略大小写，不能含空白或为空）。 */
export function normalizeFenceName(name: string): string | null {
  const trimmed = name.trim();
  if (trimmed.length === 0) return null;
  for (let i = 0; i < trimmed.length; i += 1) {
    const ch = trimmed.charCodeAt(i);
    if (
      ch === CHAR_SPACE ||
      ch === CHAR_TAB ||
      ch === CHAR_LF ||
      ch === CHAR_CR
    ) {
      return null;
    }
  }
  return trimmed.toLowerCase();
}

/**
 * 检查 `[fromOffset, contentEnd)` 是否为围栏代码块起始行。
 * 允许相对当前容器缩进 0–3 列，支持 3 个及以上的 `` ` `` 或 `~`。
 */
export function matchFenceOpen(
  text: string,
  fromOffset: number,
  contentEnd: number,
  startCol: number,
  containerIndent: number,
  stats?: WorkCounter,
): FenceOpenMatch | null {
  const indent = measureLeadingIndent(
    text,
    fromOffset,
    contentEnd,
    startCol,
    stats,
  );
  const relativeIndent = indent.columns - containerIndent;
  if (relativeIndent < 0 || relativeIndent > 3 || indent.offset >= contentEnd) {
    return null;
  }

  const markerCode = text.charCodeAt(indent.offset);
  if (markerCode !== CHAR_BACKTICK && markerCode !== CHAR_TILDE) {
    return null;
  }

  let cursor = indent.offset;
  while (cursor < contentEnd && text.charCodeAt(cursor) === markerCode) {
    cursor += 1;
    if (stats) stats.steps += 1;
  }
  const markerLength = cursor - indent.offset;
  if (markerLength < 3) return null;

  // CommonMark §4.5：反引号围栏的信息串中不能再出现反引号（否则属于行内代码）。
  if (markerCode === CHAR_BACKTICK) {
    for (let i = cursor; i < contentEnd; i += 1) {
      if (stats) stats.steps += 1;
      if (text.charCodeAt(i) === CHAR_BACKTICK) return null;
    }
  }

  let langStart = cursor;
  while (langStart < contentEnd) {
    const ch = text.charCodeAt(langStart);
    if (ch !== CHAR_SPACE && ch !== CHAR_TAB) break;
    langStart += 1;
    if (stats) stats.steps += 1;
  }
  let langEnd = langStart;
  while (langEnd < contentEnd) {
    const ch = text.charCodeAt(langEnd);
    if (ch === CHAR_SPACE || ch === CHAR_TAB) break;
    langEnd += 1;
    if (stats) stats.steps += 1;
  }

  const language =
    langEnd > langStart ? text.slice(langStart, langEnd).toLowerCase() : "";

  return {
    fenceStart: fromOffset,
    markerChar: markerCode === CHAR_BACKTICK ? "`" : "~",
    markerLength,
    language,
    indentColumns: indent.columns,
    containerIndent,
  };
}

function isFenceCloseLine(
  text: string,
  line: TextLine,
  markerChar: "`" | "~",
  markerLength: number,
  maxIndentColumns: number,
  stats?: WorkCounter,
): boolean {
  const indent = measureLeadingIndent(
    text,
    line.start,
    line.contentEnd,
    0,
    stats,
  );
  if (indent.columns > maxIndentColumns || indent.offset >= line.contentEnd) {
    return false;
  }

  const targetCode = markerChar === "`" ? CHAR_BACKTICK : CHAR_TILDE;
  let cursor = indent.offset;
  while (cursor < line.contentEnd && text.charCodeAt(cursor) === targetCode) {
    cursor += 1;
    if (stats) stats.steps += 1;
  }
  if (cursor - indent.offset < markerLength) {
    return false;
  }

  while (cursor < line.contentEnd) {
    const ch = text.charCodeAt(cursor);
    if (ch !== CHAR_SPACE && ch !== CHAR_TAB) return false;
    cursor += 1;
    if (stats) stats.steps += 1;
  }
  return true;
}

/** 从起始围栏行向后读取直至匹配闭合行或文末，返回源码范围与去缩进后的代码正文。 */
export function readFenceBlock(
  text: string,
  lines: ReadonlyArray<TextLine>,
  openLineIndex: number,
  open: FenceOpenMatch,
  stats?: WorkCounter,
): FenceBlockMatch {
  const maxCloseIndent = open.containerIndent + 3;
  let closeLineIndex = -1;

  for (let i = openLineIndex + 1; i < lines.length; i += 1) {
    if (stats) stats.steps += 1;
    if (
      isFenceCloseLine(
        text,
        lines[i]!,
        open.markerChar,
        open.markerLength,
        maxCloseIndent,
        stats,
      )
    ) {
      closeLineIndex = i;
      break;
    }
  }

  const complete = closeLineIndex !== -1;
  const endLineIndex = complete ? closeLineIndex : lines.length - 1;
  const end = complete ? lines[closeLineIndex]!.contentEnd : text.length;
  const bodyLastIndex = complete ? closeLineIndex - 1 : lines.length - 1;

  const contentLines: string[] = [];
  for (let i = openLineIndex + 1; i <= bodyLastIndex; i += 1) {
    const line = lines[i]!;
    contentLines.push(
      dedentLine(text, line.start, line.contentEnd, open.indentColumns, stats),
    );
  }

  return {
    start: open.fenceStart,
    end,
    endLineIndex,
    language: open.language,
    content: contentLines.join("\n"),
    complete,
  };
}

/**
 * 逐行维护 CommonMark 列表缩进栈、段落连续性与缩进代码块状态，
 * 供标签前瞻与顶层调度共用同一套块级判定。
 */
export class MarkdownBlockTracker {
  readonly listStack: number[];
  inParagraph: boolean;
  inIndentedCode: boolean;

  constructor(
    initialListStack: ReadonlyArray<number> = [],
    inParagraph = false,
  ) {
    this.listStack = initialListStack.slice();
    this.inParagraph = inParagraph;
    this.inIndentedCode = false;
  }

  classifyLine(
    text: string,
    line: TextLine,
    stats?: WorkCounter,
  ): LineBlockClassification {
    const indent = measureLeadingIndent(
      text,
      line.start,
      line.contentEnd,
      0,
      stats,
    );
    if (indent.offset === line.contentEnd) {
      this.inParagraph = false;
      return { kind: "blank", indent, fenceOpen: null };
    }

    while (
      this.listStack.length > 0 &&
      indent.columns < this.listStack[this.listStack.length - 1]!
    ) {
      this.listStack.pop();
    }
    let containerIndent =
      this.listStack.length > 0
        ? this.listStack[this.listStack.length - 1]!
        : 0;

    if (this.inIndentedCode) {
      if (indent.columns >= containerIndent + 4) {
        return { kind: "indented-code", indent, fenceOpen: null };
      }
      this.inIndentedCode = false;
    }

    if (!this.inParagraph && indent.columns >= containerIndent + 4) {
      this.inIndentedCode = true;
      return { kind: "indented-code", indent, fenceOpen: null };
    }

    let checkOffset = line.start;
    let checkCol = 0;
    let strippedListMarker = false;

    // 同一行可能嵌套多层列表标记（如 `- - ```lang`），逐层剥离。
    while (true) {
      const curIndent =
        checkOffset === line.start
          ? indent
          : measureLeadingIndent(
              text,
              checkOffset,
              line.contentEnd,
              checkCol,
              stats,
            );
      if (curIndent.columns - containerIndent > 3) break;
      const marker = parseListMarker(
        text,
        curIndent.offset,
        line.contentEnd,
        curIndent.columns,
        stats,
      );
      if (!marker) break;
      this.listStack.push(marker.contentIndent);
      containerIndent = marker.contentIndent;
      checkOffset = marker.afterMarkerOffset;
      checkCol = marker.afterMarkerCol;
      this.inParagraph = false;
      strippedListMarker = true;
    }

    if (strippedListMarker) {
      const afterMarkerIndent = measureLeadingIndent(
        text,
        checkOffset,
        line.contentEnd,
        checkCol,
        stats,
      );
      if (
        afterMarkerIndent.offset < line.contentEnd &&
        afterMarkerIndent.columns >= containerIndent + 4
      ) {
        this.inIndentedCode = true;
        return { kind: "indented-code", indent, fenceOpen: null };
      }
    }

    const fenceOpen = matchFenceOpen(
      text,
      checkOffset,
      line.contentEnd,
      checkCol,
      containerIndent,
      stats,
    );
    if (fenceOpen) {
      this.inParagraph = false;
      return { kind: "fence", indent, fenceOpen };
    }

    return { kind: "content", indent, fenceOpen: null };
  }
}
