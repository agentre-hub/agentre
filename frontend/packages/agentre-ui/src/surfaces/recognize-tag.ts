/**
 * 正文标签识别器与线性行内代码扫描器。
 *
 * 只负责校验标签名、识别行首/行内/自闭合/流式未闭合标签与跳过行内反引号代码，
 * 不了解插件登记表、宿主视图或具体标签含义。
 */

import {
  MarkdownBlockTracker,
  matchFenceOpen,
  measureLeadingIndent,
  readFenceBlock,
  type TextLine,
  type WorkCounter,
} from "./recognize-fence";

interface BacktickRun {
  readonly start: number;
  readonly end: number;
  readonly len: number;
}

interface ParagraphBackticks {
  readonly paraStart: number;
  readonly endOffset: number;
  readonly openAtEnd: boolean;
  readonly runs: ReadonlyArray<BacktickRun>;
  readonly nextSameLen: Int32Array;
}

interface OpeningTagEnd {
  readonly end: number;
  readonly selfClosing: boolean;
}

interface RecognizedTag {
  readonly start: number;
  readonly end: number;
  readonly name: string;
  readonly content: string;
  readonly complete: boolean;
}

interface LineTagScanResult {
  readonly endLineIndex: number;
  readonly endedOnSurface: boolean;
  readonly reachedEofSurface: boolean;
  readonly lastSurfaceEnd: number;
}

const TAG_NAME_RE = /^[a-z][a-z0-9-]{0,31}$/;

const CHAR_TAB = 9;
const CHAR_LF = 10;
const CHAR_CR = 13;
const CHAR_SPACE = 32;
const CHAR_DQUOTE = 34;
const CHAR_SQUOTE = 39;
const CHAR_DASH = 45;
const CHAR_SLASH = 47;
const CHAR_ZERO = 48;
const CHAR_NINE = 57;
const CHAR_LT = 60;
const CHAR_GT = 62;
const CHAR_LOWER_A = 97;
const CHAR_LOWER_Z = 122;
const CHAR_BACKTICK = 96;

/** 校验正文标签名：小写字母开头，仅含小写字母、数字与连字符，最长 32 字符。 */
export function isValidTagName(name: string): boolean {
  return TAG_NAME_RE.test(name);
}

function isParagraphBoundaryLine(text: string, line: TextLine): boolean {
  const indent = measureLeadingIndent(text, line.start, line.contentEnd);
  if (indent.offset === line.contentEnd) return true;
  // 任何合法围栏起始（含列表项内缩进围栏）都会打断段落，不能与正文反引号配对。
  return (
    matchFenceOpen(text, line.start, line.contentEnd, 0, indent.columns) !==
    null
  );
}

/**
 * 判断段落是否处于文末且尚未闭合（后面既没有真正空行，也没有围栏或其他块）。
 * 单个尾随换行或文末尚未换行的空白行不结束段落，流式场景下仍可能收到闭合反引号。
 */
function isStillOpenParagraph(
  text: string,
  lines: ReadonlyArray<TextLine>,
  paraEnd: number,
): boolean {
  if (paraEnd === lines.length - 1) return true;
  if (paraEnd === lines.length - 2) {
    const last = lines[lines.length - 1]!;
    if (last.lineEnd === last.contentEnd) {
      const indent = measureLeadingIndent(text, last.start, last.contentEnd);
      return indent.offset === last.contentEnd;
    }
  }
  return false;
}

function indexParagraphBackticks(
  text: string,
  paraStart: number,
  startOffset: number,
  endOffset: number,
  openAtEnd: boolean,
  stats?: WorkCounter,
): ParagraphBackticks {
  const runs: BacktickRun[] = [];
  let i = startOffset;
  while (i < endOffset) {
    if (stats) stats.steps += 1;
    if (text.charCodeAt(i) === CHAR_BACKTICK) {
      const runStart = i;
      while (i < endOffset && text.charCodeAt(i) === CHAR_BACKTICK) {
        i += 1;
        if (stats) stats.steps += 1;
      }
      runs.push({ start: runStart, end: i, len: i - runStart });
    } else {
      i += 1;
    }
  }

  const nextSameLen = new Int32Array(runs.length);
  const lastByLen = new Map<number, number>();
  for (let r = runs.length - 1; r >= 0; r -= 1) {
    if (stats) stats.steps += 1;
    const len = runs[r]!.len;
    const next = lastByLen.get(len);
    nextSameLen[r] = next === undefined ? -1 : next;
    lastByLen.set(len, r);
  }

  return { paraStart, endOffset, openAtEnd, runs, nextSameLen };
}

/**
 * 段落内单调递增的行内代码游标：
 * - 配对的同长度反引号构成闭合代码区间；
 * - 流式且段落未结束时，未配对反引号起至段落末尾暂视为待闭合代码，防止标签先闪现再消失；
 * - 遇到已完成的 surface 后经 `skipBefore` 跳过其内部反引号，避免泄漏到后续内容。
 */
class ParagraphCodeCursor {
  readonly para: ParagraphBackticks;
  runIdx: number;

  constructor(para: ParagraphBackticks, runIdx = 0) {
    this.para = para;
    this.runIdx = runIdx;
  }

  clone(): ParagraphCodeCursor {
    return new ParagraphCodeCursor(this.para, this.runIdx);
  }

  skipBefore(offset: number, stats?: WorkCounter): void {
    const { runs } = this.para;
    while (this.runIdx < runs.length && runs[this.runIdx]!.start < offset) {
      this.runIdx += 1;
      if (stats) stats.steps += 1;
    }
  }

  isInside(offset: number, stats?: WorkCounter): boolean {
    const { runs, nextSameLen, openAtEnd, endOffset } = this.para;
    while (this.runIdx < runs.length) {
      const run = runs[this.runIdx]!;
      if (offset < run.start) return false;
      const closeIdx = nextSameLen[this.runIdx]!;
      if (closeIdx !== -1) {
        const closeEnd = runs[closeIdx]!.end;
        if (offset < closeEnd) return true;
        this.runIdx = closeIdx + 1;
        if (stats) stats.steps += 1;
      } else if (openAtEnd) {
        return offset < endOffset;
      } else {
        this.runIdx += 1;
        if (stats) stats.steps += 1;
      }
    }
    return false;
  }
}

/**
 * 段落级反引号索引缓存：每个非代码段落最多扫一次反引号，
 * 供主循环和行内标签前瞻共用，总工作量严格 O(n)。
 */
export class ParagraphInlineCodeCache {
  private readonly byParaStart = new Map<number, ParagraphBackticks>();
  private readonly lineToParaStart = new Map<number, number>();
  private readonly streaming: boolean;
  private activeCursor: ParagraphCodeCursor | null = null;

  constructor(streaming: boolean) {
    this.streaming = streaming;
  }

  getCursorForLine(
    text: string,
    lines: ReadonlyArray<TextLine>,
    lineIndex: number,
    minOffset: number,
    stats?: WorkCounter,
  ): ParagraphCodeCursor {
    const para = this.getParagraph(text, lines, lineIndex, stats);
    if (!this.activeCursor || this.activeCursor.para !== para) {
      this.activeCursor = new ParagraphCodeCursor(para);
    }
    if (minOffset > lines[para.paraStart]!.start) {
      this.activeCursor.skipBefore(minOffset, stats);
    }
    return this.activeCursor;
  }

  getParagraph(
    text: string,
    lines: ReadonlyArray<TextLine>,
    lineIndex: number,
    stats?: WorkCounter,
  ): ParagraphBackticks {
    const existingParaStart = this.lineToParaStart.get(lineIndex);
    if (existingParaStart !== undefined) {
      return this.byParaStart.get(existingParaStart)!;
    }

    let paraStart = lineIndex;
    while (paraStart > 0) {
      if (isParagraphBoundaryLine(text, lines[paraStart - 1]!)) break;
      paraStart -= 1;
    }

    const cached = this.byParaStart.get(paraStart);
    if (cached) {
      this.lineToParaStart.set(lineIndex, paraStart);
      return cached;
    }

    let paraEnd = lineIndex;
    while (paraEnd + 1 < lines.length) {
      if (isParagraphBoundaryLine(text, lines[paraEnd + 1]!)) break;
      paraEnd += 1;
    }

    const openAtEnd =
      this.streaming && isStillOpenParagraph(text, lines, paraEnd);
    const para = indexParagraphBackticks(
      text,
      paraStart,
      lines[paraStart]!.start,
      lines[paraEnd]!.contentEnd,
      openAtEnd,
      stats,
    );
    this.byParaStart.set(paraStart, para);
    for (let i = paraStart; i <= paraEnd; i += 1) {
      this.lineToParaStart.set(i, paraStart);
    }
    return para;
  }
}

function isTagNameBodyChar(ch: number): boolean {
  return (
    (ch >= CHAR_LOWER_A && ch <= CHAR_LOWER_Z) ||
    (ch >= CHAR_ZERO && ch <= CHAR_NINE) ||
    ch === CHAR_DASH
  );
}

function isAsciiWhitespace(ch: number): boolean {
  return (
    ch === CHAR_SPACE || ch === CHAR_TAB || ch === CHAR_LF || ch === CHAR_CR
  );
}

function matchTagNameAt(
  text: string,
  pos: number,
  registeredTags: ReadonlySet<string>,
  streaming: boolean,
  stats?: WorkCounter,
): string | null {
  if (pos >= text.length || text.charCodeAt(pos) !== CHAR_LT) return null;
  const nameStart = pos + 1;
  if (nameStart >= text.length) return null;

  const first = text.charCodeAt(nameStart);
  if (first < CHAR_LOWER_A || first > CHAR_LOWER_Z) return null;

  let cursor = nameStart + 1;
  const maxEnd = Math.min(text.length, nameStart + 33);
  while (cursor < maxEnd && isTagNameBodyChar(text.charCodeAt(cursor))) {
    cursor += 1;
    if (stats) stats.steps += 1;
  }

  if (cursor - nameStart > 32) return null;

  const name = text.slice(nameStart, cursor);
  if (!registeredTags.has(name)) return null;

  if (cursor === text.length) {
    return streaming ? name : null;
  }

  const next = text.charCodeAt(cursor);
  if (isAsciiWhitespace(next) || next === CHAR_GT || next === CHAR_SLASH) {
    return name;
  }
  return null;
}

/**
 * 记录行内未闭合开标签扫描失败的 `(offset, quoteState)` 状态位，
 * 保证极端交替引号长文本上行内扫描总步数仍为 O(n)。
 */
export class MidLineTagFailCache {
  private bits: Uint8Array | null = null;
  private readonly length: number;

  constructor(length: number) {
    this.length = length;
  }

  has(offset: number, state: number): boolean {
    if (!this.bits) return false;
    return (this.bits[offset]! & (1 << state)) !== 0;
  }

  mark(offset: number, state: number): void {
    if (!this.bits) {
      this.bits = new Uint8Array(this.length);
    }
    this.bits[offset] = this.bits[offset]! | (1 << state);
  }
}

function scanOpeningTagEnd(
  text: string,
  afterNamePos: number,
  failCache?: MidLineTagFailCache,
  stats?: WorkCounter,
): OpeningTagEnd | null {
  // quoteState: 0 = 引号外, 1 = 双引号内, 2 = 单引号内
  let quoteState = 0;
  const visitedOffsets: number[] = [];
  const visitedStates: number[] = [];

  for (let i = afterNamePos; i < text.length; i += 1) {
    if (failCache && failCache.has(i, quoteState)) {
      for (let k = 0; k < visitedOffsets.length; k += 1) {
        failCache.mark(visitedOffsets[k]!, visitedStates[k]!);
      }
      return null;
    }
    if (stats) stats.steps += 1;
    if (failCache) {
      visitedOffsets.push(i);
      visitedStates.push(quoteState);
    }

    const ch = text.charCodeAt(i);
    if (quoteState === 1) {
      if (ch === CHAR_DQUOTE) quoteState = 0;
      continue;
    }
    if (quoteState === 2) {
      if (ch === CHAR_SQUOTE) quoteState = 0;
      continue;
    }

    if (ch === CHAR_DQUOTE) {
      quoteState = 1;
    } else if (ch === CHAR_SQUOTE) {
      quoteState = 2;
    } else if (ch === CHAR_LT) {
      // 未被引号包裹的 `<` 说明当前并非闭合的开标签，停止避免跨段吞并。
      if (failCache && visitedOffsets.length > 64) {
        for (let k = 0; k < visitedOffsets.length; k += 1) {
          failCache.mark(visitedOffsets[k]!, visitedStates[k]!);
        }
      }
      return null;
    } else if (ch === CHAR_GT) {
      const selfClosing =
        i > afterNamePos && text.charCodeAt(i - 1) === CHAR_SLASH;
      return { end: i + 1, selfClosing };
    }
  }

  if (failCache && visitedOffsets.length > 64) {
    for (let k = 0; k < visitedOffsets.length; k += 1) {
      failCache.mark(visitedOffsets[k]!, visitedStates[k]!);
    }
  }
  return null;
}

function matchClosingTagAt(
  text: string,
  pos: number,
  name: string,
  stats?: WorkCounter,
): number {
  if (
    pos + 2 + name.length >= text.length ||
    text.charCodeAt(pos) !== CHAR_LT ||
    text.charCodeAt(pos + 1) !== CHAR_SLASH
  ) {
    return -1;
  }
  for (let i = 0; i < name.length; i += 1) {
    if (stats) stats.steps += 1;
    if (text.charCodeAt(pos + 2 + i) !== name.charCodeAt(i)) {
      return -1;
    }
  }
  let cursor = pos + 2 + name.length;
  while (cursor < text.length && isAsciiWhitespace(text.charCodeAt(cursor))) {
    cursor += 1;
    if (stats) stats.steps += 1;
  }
  if (cursor < text.length && text.charCodeAt(cursor) === CHAR_GT) {
    return cursor + 1;
  }
  return -1;
}

function findLineStartTagClose(
  text: string,
  name: string,
  fromOffset: number,
  stats?: WorkCounter,
): number {
  const needle = `</${name}`;
  let searchFrom = fromOffset;
  while (searchFrom < text.length) {
    const idx = text.indexOf(needle, searchFrom);
    if (idx === -1) {
      if (stats) stats.steps += text.length - searchFrom;
      return -1;
    }
    if (stats) stats.steps += idx - searchFrom + needle.length;
    const closeEnd = matchClosingTagAt(text, idx, name, stats);
    if (closeEnd !== -1) return closeEnd;
    searchFrom = idx + needle.length;
  }
  return -1;
}

function findMidLineTagCloseOutsideCode(
  text: string,
  lines: ReadonlyArray<TextLine>,
  startLineIndex: number,
  fromOffset: number,
  name: string,
  initialListStack: ReadonlyArray<number>,
  startCodeCursor: ParagraphCodeCursor,
  inlineCache: ParagraphInlineCodeCache,
  noCloseAfter: Set<string>,
  stats?: WorkCounter,
): number {
  if (noCloseAfter.has(name)) return -1;

  const singleTagSet = new Set<string>([name]);
  const tracker = new MarkdownBlockTracker(initialListStack, true);
  let codeCursor = startCodeCursor.clone();

  for (let lineIdx = startLineIndex; lineIdx < lines.length; lineIdx += 1) {
    if (stats) stats.steps += 1;
    const line = lines[lineIdx]!;

    if (lineIdx > startLineIndex) {
      const cls = tracker.classifyLine(text, line, stats);
      if (cls.kind === "blank" || cls.kind === "indented-code") {
        continue;
      }
      if (cls.kind === "fence" && cls.fenceOpen) {
        const block = readFenceBlock(
          text,
          lines,
          lineIdx,
          cls.fenceOpen,
          stats,
        );
        lineIdx = block.endLineIndex;
        continue;
      }
      tracker.inParagraph = true;
      const para = inlineCache.getParagraph(text, lines, lineIdx, stats);
      if (para !== codeCursor.para) {
        codeCursor = new ParagraphCodeCursor(para);
      }
    }

    const scanStart = lineIdx === startLineIndex ? fromOffset : line.start;
    for (let pos = scanStart; pos < line.contentEnd; pos += 1) {
      if (stats) stats.steps += 1;
      if (text.charCodeAt(pos) !== CHAR_LT) continue;
      if (codeCursor.isInside(pos, stats)) continue;

      const closeEnd = matchClosingTagAt(text, pos, name, stats);
      if (closeEnd !== -1) {
        return closeEnd;
      }
      // 遇到同名新开标签说明前一个行内提及只是正文词，立即中止以防吞并后文。
      if (matchTagNameAt(text, pos, singleTagSet, false, stats) !== null) {
        return -1;
      }
    }
  }

  noCloseAfter.add(name);
  return -1;
}

function tryMatchMidLineTag(
  text: string,
  lines: ReadonlyArray<TextLine>,
  lineIndex: number,
  pos: number,
  name: string,
  listStack: ReadonlyArray<number>,
  codeCursor: ParagraphCodeCursor,
  inlineCache: ParagraphInlineCodeCache,
  failCache: MidLineTagFailCache,
  noCloseAfter: Set<string>,
  stats?: WorkCounter,
): RecognizedTag | null {
  const afterName = pos + 1 + name.length;
  const openEnd = scanOpeningTagEnd(text, afterName, failCache, stats);
  if (!openEnd) return null;

  if (openEnd.selfClosing) {
    return {
      start: pos,
      end: openEnd.end,
      name,
      content: text.slice(pos, openEnd.end),
      complete: true,
    };
  }

  const closeEnd = findMidLineTagCloseOutsideCode(
    text,
    lines,
    lineIndex,
    openEnd.end,
    name,
    listStack,
    codeCursor,
    inlineCache,
    noCloseAfter,
    stats,
  );
  if (closeEnd === -1) return null;

  return {
    start: pos,
    end: closeEnd,
    name,
    content: text.slice(pos, closeEnd),
    complete: true,
  };
}

function advanceLineIndex(
  lines: ReadonlyArray<TextLine>,
  offset: number,
  hintIndex: number,
  stats?: WorkCounter,
): number {
  let idx = hintIndex;
  while (idx + 1 < lines.length && lines[idx]!.lineEnd <= offset) {
    idx += 1;
    if (stats) stats.steps += 1;
  }
  return idx;
}

/**
 * 扫描单行正文（以及任何跨行标签闭合后的同行剩余部分），产出所有匹配的标签。
 */
export function scanTagsFromContentLine(
  text: string,
  lines: ReadonlyArray<TextLine>,
  startLineIndex: number,
  firstNonWsOffsetInitial: number,
  minCodeOffset: number,
  registeredTags: ReadonlySet<string>,
  streaming: boolean,
  listStack: ReadonlyArray<number>,
  inlineCache: ParagraphInlineCodeCache,
  failCache: MidLineTagFailCache,
  noCloseAfter: Set<string>,
  onMatch: (match: RecognizedTag) => void,
  stats?: WorkCounter,
): LineTagScanResult {
  let curLineIndex = startLineIndex;
  let curLine = lines[curLineIndex]!;
  let lastSurfaceEnd = minCodeOffset;

  let codeCursor = inlineCache.getCursorForLine(
    text,
    lines,
    curLineIndex,
    lastSurfaceEnd,
    stats,
  );
  let pos = curLine.start;
  let firstNonWsOffset = firstNonWsOffsetInitial;
  let endedOnSurface = false;

  const advanceAfterTag = (tagEnd: number): void => {
    lastSurfaceEnd = tagEnd;
    const nextLineIdx = advanceLineIndex(lines, tagEnd, curLineIndex, stats);
    curLineIndex = nextLineIdx;
    curLine = lines[curLineIndex]!;
    codeCursor = inlineCache.getCursorForLine(
      text,
      lines,
      curLineIndex,
      lastSurfaceEnd,
      stats,
    );
    pos = tagEnd;
    firstNonWsOffset = -1;
    endedOnSurface = pos >= curLine.contentEnd;
  };

  while (pos < curLine.contentEnd) {
    if (stats) stats.steps += 1;
    if (text.charCodeAt(pos) !== CHAR_LT) {
      pos += 1;
      continue;
    }
    if (codeCursor.isInside(pos, stats)) {
      pos += 1;
      continue;
    }

    const name = matchTagNameAt(text, pos, registeredTags, streaming, stats);
    if (!name) {
      pos += 1;
      continue;
    }

    const isLineStart = pos === firstNonWsOffset;
    const afterName = pos + 1 + name.length;

    if (isLineStart) {
      const openEnd = scanOpeningTagEnd(text, afterName, undefined, stats);
      if (!openEnd) {
        onMatch({
          start: pos,
          end: text.length,
          name,
          content: text.slice(pos),
          complete: false,
        });
        return {
          endLineIndex: lines.length - 1,
          endedOnSurface: true,
          reachedEofSurface: true,
          lastSurfaceEnd: text.length,
        };
      }
      if (openEnd.selfClosing) {
        onMatch({
          start: pos,
          end: openEnd.end,
          name,
          content: text.slice(pos, openEnd.end),
          complete: true,
        });
        advanceAfterTag(openEnd.end);
        continue;
      }
      const closeEnd = findLineStartTagClose(text, name, openEnd.end, stats);
      if (closeEnd === -1) {
        onMatch({
          start: pos,
          end: text.length,
          name,
          content: text.slice(pos),
          complete: false,
        });
        return {
          endLineIndex: lines.length - 1,
          endedOnSurface: true,
          reachedEofSurface: true,
          lastSurfaceEnd: text.length,
        };
      }
      onMatch({
        start: pos,
        end: closeEnd,
        name,
        content: text.slice(pos, closeEnd),
        complete: true,
      });
      advanceAfterTag(closeEnd);
      continue;
    }

    const midMatch = tryMatchMidLineTag(
      text,
      lines,
      curLineIndex,
      pos,
      name,
      listStack,
      codeCursor,
      inlineCache,
      failCache,
      noCloseAfter,
      stats,
    );
    if (!midMatch) {
      pos += 1;
      continue;
    }
    onMatch(midMatch);
    advanceAfterTag(midMatch.end);
  }

  return {
    endLineIndex: curLineIndex,
    endedOnSurface,
    reachedEofSurface: false,
    lastSurfaceEnd,
  };
}
