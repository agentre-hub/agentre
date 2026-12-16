import {
  cardElementChildren,
  cardIsQuickChoice,
  cardPlainText,
  CUSTOM_OPTION_VALUE,
  isCardField,
  mayHaveInlineCards,
  type Card,
  type CardActionRequest,
  type CardElement,
  type CardField,
  type CardState,
  type CardText,
} from "simple-intelligent-ui";

import type {
  TranscriptCardAnswer,
  TranscriptMessage,
} from "../transcript/dto";
import { parseCardReply } from "./parse";

/**
 * 推导后的单张卡片定格答案。
 *
 * 摘要算法沿用 `simple-intelligent-ui` 的 `inlineCardDigest(raw)`：
 * 将原始 `<card>…</card>` 片段做 CRLF→LF 与 trim 规整后，以同步无依赖的双 32 位哈希
 * （FNV-1a + Murmur 常数）拼长度 `${h1}${h2}-${len}` 生成跨端一致的稳定摘要。
 */
export interface ResolvedCardAnswer {
  digest: string;
  index: number;
  action: string;
  buttonText?: string;
  values: Record<string, unknown>;
}

/** 单条助手消息下已定格卡片的查找表：键为 `${digest}:${index}`。 */
export type MessageCardAnswers = ReadonlyMap<string, ResolvedCardAnswer>;

/** 整条对话的卡片定格索引：`assistantMessageId → (${digest}:${index} → ResolvedCardAnswer)`。 */
export type CardAnswerIndex = ReadonlyMap<number, MessageCardAnswers>;

type MessageWithOptionalCardAnswer = TranscriptMessage & {
  cardAnswer?: TranscriptCardAnswer;
};

export function cardAnswerKey(digest: string, index: number): string {
  return `${digest}:${index}`;
}

export function buildCardDraftKey(params: {
  conversationId: string | number;
  messageId: string | number;
  digest: string;
  index: number;
}): string {
  return `card-draft:${params.conversationId}:${params.messageId}:${params.digest}:${params.index}`;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** 把 wire/持久化里的 valuesJson（JSON 字符串、对象或 UTF-8 字节）安全解析为字段表。 */
export function parseCardAnswerValues(raw: unknown): Record<string, unknown> {
  if (raw == null) return {};
  if (ArrayBuffer.isView(raw)) {
    if (raw.byteLength === 0) return {};
    const bytes = new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength);
    const decoded = new TextDecoder().decode(bytes).trim();
    if (!decoded) return {};
    try {
      const parsed: unknown = JSON.parse(decoded);
      return isPlainRecord(parsed) ? { ...parsed } : {};
    } catch {
      return {};
    }
  }
  if (isPlainRecord(raw)) return { ...raw };
  if (typeof raw !== "string") return {};
  const text = raw.trim();
  if (!text) return {};
  try {
    const parsed: unknown = JSON.parse(text);
    return isPlainRecord(parsed) ? { ...parsed } : {};
  } catch {
    return {};
  }
}

function extractUserMessageCardAnswer(
  message: TranscriptMessage,
): ResolvedCardAnswer | null {
  const fromBlocks = (message.blocks ?? []).find(
    (b) => b.cardAnswer,
  )?.cardAnswer;
  const fromMessage = (message as MessageWithOptionalCardAnswer).cardAnswer;
  const raw = fromBlocks ?? fromMessage;
  if (!raw || typeof raw.digest !== "string" || !raw.digest) return null;
  if (
    typeof raw.index !== "number" ||
    !Number.isInteger(raw.index) ||
    raw.index < 0
  ) {
    return null;
  }
  return {
    digest: raw.digest,
    index: raw.index,
    action: raw.action ?? "",
    ...(raw.buttonText ? { buttonText: raw.buttonText } : {}),
    values: parseCardAnswerValues(raw.valuesJson),
  };
}

/**
 * 统计一条消息里连续文本块拆成若干文本段后，每张卡片的 `(digest, index)` 坐标。
 * 与 `transcript-rows.ts` 合并连续 `text` 块的顺序一致：跨工具块的分段顺延序号。
 */
export function collectAssistantCardCoords(
  message: TranscriptMessage,
): Array<{ digest: string; index: number }> {
  const coords: Array<{ digest: string; index: number }> = [];
  let runningIndex = 0;
  let pendingText = "";

  const flush = () => {
    if (!pendingText) return;
    const text = pendingText;
    pendingText = "";
    if (!mayHaveInlineCards(text)) return;
    const { segments } = parseCardReply(text);
    for (const seg of segments) {
      if (seg.type !== "card") continue;
      coords.push({ digest: seg.digest, index: runningIndex });
      runningIndex += 1;
    }
  };

  for (const block of message.blocks ?? []) {
    if (block.parentToolUseId) continue;
    if (block.type === "text") {
      pendingText += block.text ?? "";
    } else {
      flush();
    }
  }
  flush();
  return coords;
}

/** 统计单段文本中真正会被解析为卡片的数量（跳过代码围栏与行内代码）。 */
export function countReplyCards(text: string): number {
  if (!mayHaveInlineCards(text)) return 0;
  let count = 0;
  for (const seg of parseCardReply(text).segments) {
    if (seg.type === "card") count += 1;
  }
  return count;
}

/**
 * 按整条会话消息顺序推导每张卡片的定格状态（一次扫描、O(N)）：
 * 后出现的用户消息带 `cardAnswer(digest, index)` 时，归属到它之前**最近**一条包含同
 * `(digest, index)` 卡片的助手消息；若同一卡片出现在两条不同助手消息里，只定格最近的那一条。
 */
export function buildCardAnswerIndex(
  messages: readonly TranscriptMessage[],
): CardAnswerIndex {
  const latestOwnerByCard = new Map<string, number>();
  const frozenByMessage = new Map<number, Map<string, ResolvedCardAnswer>>();

  for (const message of messages) {
    if (message.role === "assistant") {
      const coords = collectAssistantCardCoords(message);
      for (const { digest, index } of coords) {
        latestOwnerByCard.set(cardAnswerKey(digest, index), message.id);
      }
      continue;
    }
    if (message.role === "user") {
      const answer = extractUserMessageCardAnswer(message);
      if (!answer) continue;
      const key = cardAnswerKey(answer.digest, answer.index);
      const ownerId = latestOwnerByCard.get(key);
      if (ownerId === undefined) continue;
      let perMessage = frozenByMessage.get(ownerId);
      if (!perMessage) {
        perMessage = new Map();
        frozenByMessage.set(ownerId, perMessage);
      }
      // 已经定格的卡片不可重复提交，以最早生效的那条回话为准。
      if (!perMessage.has(key)) {
        perMessage.set(key, answer);
      }
    }
  }

  return frozenByMessage;
}

/** 把推导出的定格答案组装成 `CardView` 可直接消费的 `CardState`（status="done"）。 */
export function cardStateFromAnswer(
  card: Card,
  answer: ResolvedCardAnswer,
): CardState {
  return {
    card,
    status: "done",
    values: answer.values,
    result: {
      action: answer.action ? { name: answer.action } : {},
      actionName: answer.action || undefined,
      buttonText: answer.buttonText || undefined,
      values: answer.values,
      fields: answer.values,
    },
  };
}

function extractActionName(action: Record<string, unknown>): string {
  for (const key of ["name", "action", "kind", "value"] as const) {
    const val = action[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return "";
}

function collapseLine(raw: string): string {
  return raw.replace(/\s*[\r\n]+\s*/g, " ").trim();
}

function readCardText(
  value: CardText | { content: CardText } | undefined,
): string {
  if (!value) return "";
  if (typeof value === "string") return value;
  if ("content" in value) return readCardText(value.content);
  return "";
}

const EVAL_MARKER = "\u001f";

function toFormulaFieldStub(field: CardField): CardField {
  const safeLabel = field.name || "field";
  switch (field.tag) {
    case "slider":
      return {
        tag: "slider",
        name: field.name,
        label: safeLabel,
        ...(field.min !== undefined ? { min: field.min } : {}),
        ...(field.max !== undefined ? { max: field.max } : {}),
        ...(field.step !== undefined ? { step: field.step } : {}),
        ...(field.default_value !== undefined
          ? { default_value: field.default_value }
          : {}),
      };
    case "rating":
      return {
        tag: "rating",
        name: field.name,
        label: safeLabel,
        ...(field.default_value !== undefined
          ? { default_value: field.default_value }
          : {}),
      };
    case "input":
      return {
        tag: "input",
        name: field.name,
        ...(field.input_type ? { input_type: field.input_type } : {}),
        ...(field.default_value !== undefined
          ? { default_value: field.default_value }
          : {}),
      };
    case "checker":
      return {
        tag: "checker",
        name: field.name,
        text: safeLabel,
        ...(field.checked !== undefined ? { checked: field.checked } : {}),
      };
    case "select_static":
      return {
        tag: "select_static",
        name: field.name,
        options: field.options.map((o) => ({ value: o.value, text: o.value })),
        ...(field.initial_option !== undefined
          ? { initial_option: field.initial_option }
          : {}),
      };
    case "multi_select_static":
      return {
        tag: "multi_select_static",
        name: field.name,
        options: field.options.map((o) => ({ value: o.value, text: o.value })),
        ...(field.initial_options !== undefined
          ? { initial_options: field.initial_options }
          : {}),
      };
    case "overflow":
      return {
        tag: "overflow",
        name: field.name,
        options: field.options.map((o) => ({ value: o.value, text: o.value })),
      };
    case "date_picker":
    case "picker_time":
    case "picker_datetime":
      return { tag: field.tag, name: field.name };
  }
}

function buildTemplateEvaluator(
  card: Card,
  calcs: readonly CardElement[],
  fields: readonly CardField[],
  values: Record<string, unknown>,
  action: Record<string, unknown>,
): (raw: string) => string {
  const hasPassword = fields.some(
    (f) => f.tag === "input" && f.input_type === "password",
  );
  const namedFields = fields.filter((f) => Boolean(f.name));
  // 保留字段类型与数值边界以便公式正常求值，去掉原标签文案避免标签里的 {formula}
  // 触发 0.2.1 的 protectedText 校验；不使用 hiddenExtraFieldKeys，否则公式读不到该字段值。
  const fieldStubs: CardElement[] = namedFields.map(toFormulaFieldStub);

  return (raw: string): string => {
    if (!raw.includes("{") || hasPassword) return collapseLine(raw);
    const reduced: Card = {
      schema: card.schema,
      ...(card.config ? { config: card.config } : {}),
      body: {
        elements: [
          ...calcs,
          ...fieldStubs,
          {
            tag: "div",
            text: { tag: "plain_text", content: `${EVAL_MARKER}${raw}` },
          },
        ],
      },
    };
    const evaluated = cardPlainText(reduced, {
      mode: "snapshot",
      values,
      result: { action, values, fields: values },
    });
    const markerIdx = evaluated.lastIndexOf(EVAL_MARKER);
    const extracted =
      markerIdx >= 0 ? evaluated.slice(markerIdx + EVAL_MARKER.length) : raw;
    return collapseLine(extracted);
  };
}

/**
 * 把卡片提交时的标题、已填字段可读值与按钮文字拼成单行人类可读消息，供用户气泡显示，
 * 例如「存储换算：每月读取 8 TB · 确认」。绝不输出静态内容、统计项、JSON、密码值或 `<calc>` 中间量。
 */
export function formatCardAnswerText(
  card: Card,
  request: CardActionRequest,
): string {
  const values = request.form_value ? { ...request.form_value } : {};
  const calcs: CardElement[] = [];
  const fields: CardField[] = [];

  const collect = (elements: readonly CardElement[]) => {
    for (const el of elements) {
      // 0.2.1 约束 <when> 内只放纯展示内容，跳过即可。
      if (el.tag === "when") continue;
      if (el.tag === "calc") {
        calcs.push(el);
        continue;
      }
      if (isCardField(el)) {
        fields.push(el);
        continue;
      }
      collect(cardElementChildren(el));
    }
  };
  collect(card.body.elements);

  const evalStr = buildTemplateEvaluator(
    card,
    calcs,
    fields,
    values,
    request.action,
  );
  const title = evalStr(readCardText(card.header?.title));
  const quickChoice = cardIsQuickChoice(card);
  const fieldParts: string[] = [];

  for (const el of fields) {
    if (!el.name || !(el.name in values)) continue;
    const raw = values[el.name];
    switch (el.tag) {
      case "slider": {
        if (raw === "" || raw == null) break;
        const label = evalStr(readCardText(el.label)) || el.name;
        const unit = el.unit ? evalStr(readCardText(el.unit)) : "";
        fieldParts.push(
          `${label} ${collapseLine(String(raw))}${unit ? ` ${unit}` : ""}`,
        );
        break;
      }
      case "rating": {
        if (raw === "" || raw == null || raw === 0) break;
        const label = evalStr(readCardText(el.label)) || el.name;
        fieldParts.push(`${label} ${collapseLine(String(raw))}/5`);
        break;
      }
      case "input": {
        if (raw === "" || raw == null) break;
        const display =
          el.input_type === "password" ? "••••••" : collapseLine(String(raw));
        if (!display) break;
        const label = evalStr(readCardText(el.label)) || el.name;
        fieldParts.push(`${label} ${display}`);
        break;
      }
      case "select_static":
      case "overflow": {
        if (raw === "" || raw == null) break;
        let display: string;
        if (raw === CUSTOM_OPTION_VALUE) {
          display = collapseLine(String(values[`${el.name}__custom`] ?? ""));
        } else {
          const opt = el.options.find((o) => o.value === String(raw));
          display = opt
            ? evalStr(readCardText(opt.text))
            : collapseLine(String(raw));
        }
        if (!display) break;
        const label = evalStr(readCardText(el.label));
        fieldParts.push(
          quickChoice || !label ? display : `${label} ${display}`,
        );
        break;
      }
      case "multi_select_static": {
        if (!Array.isArray(raw) || raw.length === 0) break;
        const labels = raw
          .map((v) => {
            if (v === CUSTOM_OPTION_VALUE) {
              return collapseLine(String(values[`${el.name}__custom`] ?? ""));
            }
            const opt = el.options.find((o) => o.value === String(v));
            return opt
              ? evalStr(readCardText(opt.text))
              : collapseLine(String(v));
          })
          .filter(Boolean);
        if (labels.length === 0) break;
        const label = evalStr(readCardText(el.label)) || el.name;
        fieldParts.push(`${label} ${labels.join("、")}`);
        break;
      }
      case "date_picker":
      case "picker_time":
      case "picker_datetime": {
        if (raw === "" || raw == null) break;
        const display = collapseLine(String(raw));
        if (!display) break;
        const label = evalStr(readCardText(el.label)) || el.name;
        fieldParts.push(`${label} ${display}`);
        break;
      }
      case "checker": {
        if (raw !== true) break;
        const label =
          evalStr(readCardText(el.text)) ||
          evalStr(readCardText(el.label)) ||
          el.name;
        if (label) fieldParts.push(label);
        break;
      }
    }
  }

  const buttonText = collapseLine(request.button_text ?? "");
  const detailParts = [...fieldParts];
  if (buttonText && !quickChoice) {
    detailParts.push(buttonText);
  }
  const detail = detailParts.join(" · ");
  if (title && detail) return `${title}：${detail}`;
  if (detail) return detail;
  if (title) return title;
  return collapseLine(extractActionName(request.action));
}
