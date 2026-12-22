import * as React from "react";
import {
  cardHasActionButtons,
  cardIsQuickChoice,
  mayHaveInlineCards,
  type Card,
  type CardActionRequest,
  type CardState,
  type CardText,
  type ReplySegment,
} from "simple-intelligent-ui";
import {
  CardThemeProvider,
  CardView,
  type CardActionOutcome,
  type CardMessages,
  type CardTheme,
} from "simple-intelligent-ui/react";
import { toast } from "sonner";

import "./layer-order.css";
import "simple-intelligent-ui/styles.layer.css";
import "./cards.css";

import { useUiTranslation } from "../i18n";
import { OpenLinkConfirmDialog } from "../sandbox/open-link-confirm-dialog";
import { parseAllowedLinkUrl } from "../sandbox/protocol";
import { MarkdownText, StreamingMarkdown } from "../transcript/markdown-text";
import { useOptionalPortIfProvided } from "../transcript/ports-context";
import { readInMemoryCardDraft, writeInMemoryCardDraft } from "./draft-store";
import {
  buildCardDraftKey,
  cardAnswerKey,
  cardStateFromAnswer,
  formatCardAnswerText,
  type MessageCardAnswers,
  type ResolvedCardAnswer,
} from "./frozen";
import { renderCardIcon } from "./icons";
import { useCardMessages } from "./messages";
import { parseCardReply } from "./parse";

type CardSegment = Extract<ReplySegment, { type: "card" }>;

function extractActionName(action: Record<string, unknown>): string {
  for (const key of ["name", "action", "kind", "value"] as const) {
    const val = action[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return "";
}

function readTitleText(
  title: CardText | { content: CardText } | undefined,
): string {
  if (!title) return "";
  if (typeof title === "string") return title;
  if ("content" in title) return readTitleText(title.content);
  return "";
}

const ThemedCardView = React.memo(function ThemedCardView({
  theme,
  ...props
}: React.ComponentProps<typeof CardView> & { theme: CardTheme }) {
  return (
    <CardThemeProvider value={theme}>
      <CardView {...props} />
    </CardThemeProvider>
  );
});

interface CardSlotProps {
  segment: CardSegment;
  ordinal: number;
  messageId: number;
  sessionId?: number;
  streaming: boolean;
  readOnlySession: boolean;
  frozenAnswer?: ResolvedCardAnswer;
  cardTheme: CardTheme;
  untitledLabel: string;
  onRequestOpenUrl: (url: string) => void;
  onSubmittedAnnouncement: (title: string) => void;
}

const CardSlot = React.memo(function CardSlot({
  segment,
  ordinal,
  messageId,
  sessionId,
  streaming,
  readOnlySession,
  frozenAnswer,
  cardTheme,
  untitledLabel,
  onRequestOpenUrl,
  onSubmittedAnnouncement,
}: CardSlotProps) {
  const { t } = useUiTranslation();
  const sendCardAnswer = useOptionalPortIfProvided("sendCardAnswer");
  const loadCardDraft = useOptionalPortIfProvided("loadCardDraft");
  const saveCardDraft = useOptionalPortIfProvided("saveCardDraft");

  const cardInstanceId = `${messageId}:${ordinal}`;
  const draftKey = React.useMemo(
    () =>
      buildCardDraftKey({
        conversationId: sessionId ?? 0,
        messageId,
        digest: segment.digest,
        index: ordinal,
      }),
    [sessionId, messageId, segment.digest, ordinal],
  );

  // 按 draftKey 绑定本地提交定格态，避免同一槽位原地切换到其他消息/会话时串用旧定格态。
  const [localSubmitted, setLocalSubmitted] = React.useState<
    { draftKey: string; answer: ResolvedCardAnswer } | undefined
  >(undefined);
  const effectiveAnswer =
    frozenAnswer ??
    (localSubmitted?.draftKey === draftKey ? localSubmitted.answer : undefined);

  const initialSeedKeyRef = React.useRef<string | null>(null);
  const [initialDraft] = React.useState<Record<string, unknown> | undefined>(
    () => {
      if (effectiveAnswer || loadCardDraft || streaming) return undefined;
      const mem = readInMemoryCardDraft(draftKey);
      if (mem) initialSeedKeyRef.current = draftKey;
      return mem;
    },
  );
  const [syncedDraft, setSyncedDraft] = React.useState<
    { values: Record<string, unknown>; updatedAt: string } | undefined
  >(undefined);
  const draftSeqRef = React.useRef(0);
  const draftValuesRef = React.useRef<Record<string, unknown>>(
    initialDraft ? { ...initialDraft } : {},
  );
  const activeDraftKeyRef = React.useRef(draftKey);

  // 未定格且非流式时从宿主草稿端口（或流式结束后的内存草稿）恢复未提交字段值。
  React.useEffect(() => {
    if (activeDraftKeyRef.current !== draftKey) {
      activeDraftKeyRef.current = draftKey;
      draftValuesRef.current = {};
      setSyncedDraft(undefined);
    }
    if (effectiveAnswer || streaming) return;
    if (!loadCardDraft) {
      if (initialSeedKeyRef.current === draftKey) return;
      const mem = readInMemoryCardDraft(draftKey);
      if (mem) {
        draftValuesRef.current = { ...mem, ...draftValuesRef.current };
        draftSeqRef.current += 1;
        setSyncedDraft({
          values: { ...draftValuesRef.current },
          updatedAt: `draft-${draftSeqRef.current}`,
        });
      }
      return;
    }
    let cancelled = false;
    void Promise.resolve(loadCardDraft(draftKey)).then(
      (loaded) => {
        if (cancelled || !loaded) return;
        draftValuesRef.current = { ...loaded, ...draftValuesRef.current };
        draftSeqRef.current += 1;
        setSyncedDraft({
          values: { ...draftValuesRef.current },
          updatedAt: `draft-${draftSeqRef.current}`,
        });
      },
      () => {
        // 草稿读取失败不影响卡片正常交互。
      },
    );
    return () => {
      cancelled = true;
    };
  }, [draftKey, effectiveAnswer, loadCardDraft, streaming]);

  // 流式阶段逐字到达时未闭合标签会被裁剪，解析结果常连续多个 chunk 不变；
  // 稳定住 Card 引用配合 ThemedCardView，避免未增项时重复编译与整卡重渲。
  const stableCardRef = React.useRef<{ json: string; card: Card } | null>(null);
  const cardJson = streaming ? JSON.stringify(segment.card) : "";
  const stableCard = React.useMemo(() => {
    if (!streaming) {
      stableCardRef.current = null;
      return segment.card;
    }
    if (stableCardRef.current?.json === cardJson) {
      return stableCardRef.current.card;
    }
    stableCardRef.current = { json: cardJson, card: segment.card };
    return segment.card;
  }, [cardJson, segment.card, streaming]);

  const cardReadOnly = Boolean(
    streaming ||
    segment.streaming ||
    !segment.closed ||
    segment.interactionBroken,
  );

  const isActionableCard = React.useMemo(
    () => cardHasActionButtons(stableCard) || cardIsQuickChoice(stableCard),
    [stableCard],
  );

  const disabledReason = React.useMemo(() => {
    if (effectiveAnswer || cardReadOnly) return undefined;
    if (readOnlySession) return t("cards.readOnlyReason");
    if (!sendCardAnswer && isActionableCard) {
      return t("cards.noSendPortReason");
    }
    return undefined;
  }, [
    cardReadOnly,
    effectiveAnswer,
    isActionableCard,
    readOnlySession,
    sendCardAnswer,
    t,
  ]);

  // 给 CardView 稳定的 record.id，确保渐进流式预览、流式结束与草稿恢复期间不重建实例。
  const cardRecord = React.useMemo<CardState>(() => {
    if (effectiveAnswer) {
      return {
        id: cardInstanceId,
        ...cardStateFromAnswer(stableCard, effectiveAnswer),
      };
    }
    return {
      id: cardInstanceId,
      card: stableCard,
      status: "open",
      ...(syncedDraft
        ? {
            values: syncedDraft.values,
            valuesUpdatedAt: syncedDraft.updatedAt,
          }
        : {}),
    };
  }, [cardInstanceId, effectiveAnswer, stableCard, syncedDraft]);

  const handleValuesChange = React.useCallback(
    (delta: Record<string, unknown>) => {
      const merged = { ...draftValuesRef.current, ...delta };
      draftValuesRef.current = merged;
      if (saveCardDraft) {
        void Promise.resolve(saveCardDraft(draftKey, merged)).catch(() => {
          // 草稿写入失败不打断用户操作，继续留在内存态。
        });
      } else {
        writeInMemoryCardDraft(draftKey, merged);
      }
    },
    [draftKey, saveCardDraft],
  );

  const handleAction = React.useCallback(
    async (request: CardActionRequest): Promise<CardActionOutcome> => {
      if (!sendCardAnswer) {
        return { ok: false, message: t("cards.noSendPortReason"), final: true };
      }
      const action = extractActionName(request.action);
      const values = request.form_value ? { ...request.form_value } : {};
      const text = formatCardAnswerText(segment.card, request);
      try {
        await sendCardAnswer({
          sessionId,
          digest: segment.digest,
          index: ordinal,
          action,
          ...(request.button_text ? { buttonText: request.button_text } : {}),
          values,
          text,
        });
      } catch {
        const message = t("cards.sendFailed");
        toast.error(message);
        return { ok: false, message };
      }

      // 发送成功后立即定格并清除本机草稿。
      draftValuesRef.current = {};
      writeInMemoryCardDraft(draftKey, null);
      if (saveCardDraft) {
        void Promise.resolve(saveCardDraft(draftKey, null)).catch(() => {});
      }
      setLocalSubmitted({
        draftKey,
        answer: {
          digest: segment.digest,
          index: ordinal,
          action,
          ...(request.button_text ? { buttonText: request.button_text } : {}),
          values,
        },
      });
      const title =
        readTitleText(segment.card.header?.title).trim() || untitledLabel;
      onSubmittedAnnouncement(title);
      return { ok: true };
    },
    [
      draftKey,
      onSubmittedAnnouncement,
      ordinal,
      saveCardDraft,
      segment.card,
      segment.digest,
      sendCardAnswer,
      sessionId,
      t,
      untitledLabel,
    ],
  );

  return (
    <div className="agentre-card-slot" data-selectable-text="true">
      <ThemedCardView
        theme={cardTheme}
        record={cardRecord}
        readOnly={cardReadOnly}
        skeleton={Boolean(segment.streaming)}
        formulas={streaming ? false : undefined}
        imagePolicy="click"
        disabledReason={disabledReason}
        initialValues={effectiveAnswer ? undefined : initialDraft}
        onOpenUrl={onRequestOpenUrl}
        onValuesChange={
          effectiveAnswer || cardReadOnly ? undefined : handleValuesChange
        }
        onAction={
          effectiveAnswer || cardReadOnly || !sendCardAnswer
            ? undefined
            : handleAction
        }
      />
    </div>
  );
});

export interface CardMessageProps {
  text: string;
  sessionId?: number;
  messageId: number;
  cwd?: string;
  streaming?: boolean;
  readOnly?: boolean;
  /** 本文本段在所属消息中的起始卡片序号（跨工具块的多段文本顺延计数）。 */
  cardIndexOffset?: number;
  /** 本消息内已推导出的卡片定格答案表（由 buildCardAnswerIndex 一次性算好）。 */
  cardAnswers?: MessageCardAnswers;
  /** 定稿文本段的渲染方式；转录传入与普通消息相同的渲染器，mention 等标记才不会露出原文。 */
  renderText?: (text: string) => React.ReactNode;
}

const PORTAL_STYLES: CardTheme["styles"] = {
  // 模态对话框（Radix Dialog）会把 body 置为 pointer-events: none，
  // 挂在 body 上的可交互 portal 需要显式恢复可点性。
  menu: { pointerEvents: "auto" },
  sheet: { pointerEvents: "auto" },
  lightbox: { pointerEvents: "auto" },
};

/**
 * 渲染可能含 `<card>…</card>` 的助手正文：
 * - 无卡片标签或卡片仅在代码围栏/行内代码中时，直接走现有 MarkdownText / StreamingMarkdown 快路径；
 * - 含真实卡片时按书写顺序交错渲染 Markdown 段与 CardView，流式期间保持早期卡片实例不重建。
 */
export const CardMessage = React.memo(function CardMessage({
  text,
  sessionId,
  messageId,
  cwd,
  streaming = false,
  readOnly = false,
  cardIndexOffset = 0,
  cardAnswers,
  renderText,
}: CardMessageProps) {
  const { t } = useUiTranslation();
  const openExternalURL = useOptionalPortIfProvided("openExternalURL");
  const cardMessages: Required<CardMessages> = useCardMessages();

  const cardTheme = React.useMemo<CardTheme>(
    () => ({
      messages: cardMessages,
      renderIcon: renderCardIcon,
      styles: PORTAL_STYLES,
    }),
    [cardMessages],
  );

  const [pendingLinkUrl, setPendingLinkUrl] = React.useState<string | null>(
    null,
  );
  const [liveAnnouncement, setLiveAnnouncement] = React.useState("");

  const hasTag = mayHaveInlineCards(text);
  const parsed = React.useMemo(
    () => (hasTag ? parseCardReply(text, { streaming }) : null),
    [hasTag, streaming, text],
  );
  const hasCardSegment = Boolean(
    parsed?.segments.some((seg) => seg.type === "card"),
  );

  const handleRequestOpenUrl = React.useCallback((rawUrl: string) => {
    const safe = parseAllowedLinkUrl(rawUrl);
    if (!safe) return;
    setPendingLinkUrl(safe);
  }, []);

  const handleConfirmOpenUrl = React.useCallback(
    (url: string) => {
      setPendingLinkUrl(null);
      if (!openExternalURL) return;
      void openExternalURL(url, { sessionId });
    },
    [openExternalURL, sessionId],
  );

  const handleSubmittedAnnouncement = React.useCallback(
    (title: string) => {
      setLiveAnnouncement(t("cards.submittedAnnouncement", { title }));
    },
    [t],
  );

  const renderStableText = (value: string): React.ReactNode =>
    renderText ? (
      renderText(value)
    ) : (
      <MarkdownText cwd={cwd} sessionId={sessionId} text={value} />
    );

  // 快路径：无卡片或卡片全在代码块内 → 原样交给既有 Markdown 渲染器。
  if (!hasCardSegment || !parsed) {
    return streaming ? (
      <StreamingMarkdown cwd={cwd} sessionId={sessionId} text={text} />
    ) : (
      <>{renderStableText(text)}</>
    );
  }

  let textOrdinal = 0;
  let cardOrdinal = 0;
  const lastSegmentIdx = parsed.segments.length - 1;

  return (
    <div className="flex flex-col gap-2">
      {parsed.segments.map((segment, segIdx) => {
        if (segment.type === "text") {
          const idx = textOrdinal++;
          const isStreamingTail = streaming && segIdx === lastSegmentIdx;
          return (
            <React.Fragment key={`text-${idx}`}>
              {isStreamingTail ? (
                <StreamingMarkdown
                  cwd={cwd}
                  sessionId={sessionId}
                  text={segment.text}
                />
              ) : (
                renderStableText(segment.text)
              )}
            </React.Fragment>
          );
        }

        const idx = cardOrdinal++;
        const ordinal = cardIndexOffset + idx;
        const frozenAnswer = cardAnswers?.get(
          cardAnswerKey(segment.digest, ordinal),
        );
        return (
          <CardSlot
            key={`card-${idx}`}
            segment={segment}
            ordinal={ordinal}
            messageId={messageId}
            sessionId={sessionId}
            streaming={streaming}
            readOnlySession={readOnly}
            frozenAnswer={frozenAnswer}
            cardTheme={cardTheme}
            untitledLabel={cardMessages.untitled}
            onRequestOpenUrl={handleRequestOpenUrl}
            onSubmittedAnnouncement={handleSubmittedAnnouncement}
          />
        );
      })}

      <span
        data-testid="card-submit-live"
        aria-live="polite"
        className="sr-only"
      >
        {liveAnnouncement}
      </span>

      <OpenLinkConfirmDialog
        url={pendingLinkUrl}
        onCancel={() => setPendingLinkUrl(null)}
        onConfirm={handleConfirmOpenUrl}
      />
    </div>
  );
});

export type { Card };
