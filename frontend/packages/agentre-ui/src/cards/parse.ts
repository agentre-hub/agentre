import {
  cardPlainText,
  cardRecordPlainText,
  mayHaveInlineCards,
  parseReply,
  type CardState,
  type ParsedReply,
  type ParseReplyOptions,
} from "simple-intelligent-ui";

const FENCE_OPEN_RE = /^[ \t]*(`{3,}|~{3,})(.*)$/;
const HAS_FENCE_RE = /^[ \t]*(?:`{3,}|~{3,})/m;

interface MaskResult {
  masked: string;
  fences: string[];
}

function placeholderFor(index: number): string {
  return `\uE000AGENTRE_CARD_FENCE_${index}\uE001`;
}

const PLACEHOLDER_RE = /\uE000AGENTRE_CARD_FENCE_(\d+)\uE001/g;

/**
 * 遮罩顶层（不在 `<card>…</card>` 内）的围栏代码块。
 *
 * `simple-intelligent-ui` 的 `parseReply` 会把「围栏里只装了一张 `<card>`」自动解包当卡片渲染；
 * 但 Agentre 规则明确要求围栏代码块内的 `<card>` 一律按代码文本呈现。遮罩后再交给库解析，
 * 既不改库源码，也不影响卡片内部自带的 Markdown 代码块。
 */
function maskTopLevelCodeFences(source: string): MaskResult {
  if (!HAS_FENCE_RE.test(source)) {
    return { masked: source, fences: [] };
  }

  const lines = source.split("\n");
  const out: string[] = [];
  const fences: string[] = [];
  let inCard = false;
  let i = 0;

  while (i < lines.length) {
    const line = lines[i]!;
    if (!inCard) {
      const openMatch = FENCE_OPEN_RE.exec(line);
      if (openMatch) {
        const marker = openMatch[1]!;
        const ch = marker[0]!;
        const minLen = marker.length;
        const closeRe = new RegExp(
          `^[ \\t]*${ch === "`" ? "`" : "~"}{${minLen},}[ \\t]*$`,
        );
        const fenceLines: string[] = [line];
        i += 1;
        while (i < lines.length) {
          const cur = lines[i]!;
          fenceLines.push(cur);
          i += 1;
          if (closeRe.test(cur)) break;
        }
        const idx = fences.length;
        fences.push(fenceLines.join("\n"));
        out.push(placeholderFor(idx));
        continue;
      }
    }

    // 简单跟踪顶层 `<card>` 开关（跳过行内反引号），避免遮罩卡片正文里的代码块。
    let ticks = 0;
    for (let j = 0; j < line.length; j += 1) {
      if (line[j] === "`") {
        let n = 0;
        while (j + n < line.length && line[j + n] === "`") n += 1;
        if (ticks === 0) ticks = n;
        else if (ticks === n) ticks = 0;
        j += n - 1;
        continue;
      }
      if (ticks > 0 || line[j] !== "<") continue;
      if (!inCard && /^<card(?=[\s/>])/i.test(line.slice(j))) {
        inCard = true;
      } else if (inCard && /^<\/card\s*>/i.test(line.slice(j))) {
        inCard = false;
      }
    }

    out.push(line);
    i += 1;
  }

  return { masked: out.join("\n"), fences };
}

function restoreFences(text: string, fences: readonly string[]): string {
  if (fences.length === 0 || !text.includes("\uE000")) return text;
  return text.replace(
    PLACEHOLDER_RE,
    (_, idxStr: string) => fences[Number(idxStr)] ?? "",
  );
}

/** 解析回复正文：保留顶层围栏代码块与行内代码内的 `<card>` 为普通文本，其余交给卡片库解析。 */
export function parseCardReply(
  source: string,
  options: ParseReplyOptions = {},
): ParsedReply {
  if (!mayHaveInlineCards(source)) {
    return {
      segments: source ? [{ type: "text", text: source }] : [],
      issues: [],
      pending: false,
    };
  }
  const { masked, fences } = maskTopLevelCodeFences(source);
  const parsed = parseReply(masked, options);
  if (fences.length === 0) return parsed;
  return {
    ...parsed,
    segments: parsed.segments.map((seg) =>
      seg.type === "text"
        ? { ...seg, text: restoreFences(seg.text, fences) }
        : seg,
    ),
  };
}

/** 把含卡片的正文转为可读纯文本（供复制、搜索与导出），围栏代码内的 `<card>` 原样保留。 */
export function cardReplyPlainText(
  source: string,
  records?: ReadonlyArray<
    Pick<CardState, "card" | "status" | "values" | "result"> | undefined
  >,
): string {
  if (!mayHaveInlineCards(source)) return source;
  const parsed = parseCardReply(source);
  let cardIdx = 0;
  return parsed.segments
    .map((seg) => {
      if (seg.type === "text") return seg.text;
      const record = records?.[cardIdx++];
      return record ? cardRecordPlainText(record) : cardPlainText(seg.card);
    })
    .join("\n\n");
}
