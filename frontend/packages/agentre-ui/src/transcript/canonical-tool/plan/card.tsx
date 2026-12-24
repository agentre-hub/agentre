import * as React from "react";
import {
  CheckCircle2,
  ClipboardList,
  MessageSquareText,
  Send,
  X,
} from "lucide-react";

import { Button } from "../../../ui/button";
import { MarkdownText } from "../../markdown-text";
import { Textarea } from "../../../ui/textarea";
import {
  TranscriptCard,
  TranscriptCardBody,
  TranscriptCardHeader,
} from "../../transcript-card";
import {
  clearTranscriptDraftState,
  loadTranscriptDraftState,
  saveTranscriptDraftState,
} from "../../chat-panel-scroll-state";
import { cn } from "../../../lib/utils";
import { useIsStreamActive } from "../../live-state";
import { useTranscriptBooleanState } from "../../transcript-ui-state";
import { useTranscriptPorts } from "../../ports-context";
import { useUiTranslation } from "../../../i18n";
import { failureDetailText } from "../../failure-detail";
import { isAskExpiredError } from "../../ask-expired";

import type { CanonicalCardProps, PlanActionStream } from "../props";
import type { CanonicalDTO, PlanActionDTO } from "../types";

import { metaFor, splitActions } from "./action-labels";

type NormalizedPlan = {
  allowed?: boolean;
  expired?: boolean;
  requestId: string;
  resolved?: boolean;
  text: string;
  actions: PlanActionDTO[];
};

type PlanFeedbackDraftState = { feedback: string; feedbackOpen: boolean };

function readPlan(toolBlock: unknown): NormalizedPlan | undefined {
  const block = toolBlock as {
    canonical?: CanonicalDTO;
    text?: string;
    type?: string;
  };
  const canonical = block.canonical;
  if (canonical?.kind === "plan.approve_request") {
    const plan = canonical.planApprove;
    if (!plan.requestId) return undefined;
    return {
      allowed: plan.allowed,
      expired: plan.expired,
      requestId: plan.requestId,
      resolved: plan.resolved,
      text: plan.planText ?? "",
      actions: plan.actions ?? [],
    };
  }
  if (canonical?.kind === "plan.update" && block.type === "plan") {
    const plan = canonical.planUpdate;
    const text = plan.text ?? block.text ?? "";
    const actions = plan.actions ?? [];
    if (!text && actions.length === 0) return undefined;
    return {
      requestId: "",
      text,
      actions,
    };
  }
  return undefined;
}

function readPlanActionStream(resp: unknown): PlanActionStream | null {
  if (!resp || typeof resp !== "object") return null;
  const value = resp as Partial<PlanActionStream>;
  if (
    typeof value.stream !== "string" ||
    value.stream.length === 0 ||
    typeof value.sessionId !== "number" ||
    value.sessionId <= 0 ||
    typeof value.userMessageId !== "number" ||
    value.userMessageId <= 0 ||
    typeof value.assistantMessageId !== "number" ||
    value.assistantMessageId <= 0
  ) {
    return null;
  }
  return {
    sessionId: value.sessionId,
    userMessageId: value.userMessageId,
    assistantMessageId: value.assistantMessageId,
    stream: value.stream,
  };
}

function sendTextForAction(
  action: PlanActionDTO,
  requestId: string,
  feedbackText: string,
  t: (key: string) => string,
): string {
  if (action.id === "plan.execute") return "Implement the plan.";
  if (action.id === "plan.refine" && !requestId) {
    return feedbackText.trim() || t("canonical.plan.refineDefaultPrompt");
  }
  return "";
}

export const PlanCard: React.FC<CanonicalCardProps> = ({
  toolBlock,
  sessionId,
  onPlanActionStarted,
  uiStateKey,
  tabStateKey,
}) => {
  const { t } = useUiTranslation();
  const ports = useTranscriptPorts();
  const plan = readPlan(toolBlock);
  const feedbackDraftKey =
    plan && !plan.resolved && (plan.requestId || uiStateKey)
      ? `planFeedback:${plan.requestId || uiStateKey}`
      : undefined;
  const streamActive = useIsStreamActive(sessionId);

  const [expanded, setExpanded] = useTranscriptBooleanState(
    uiStateKey,
    !!plan?.text,
  );
  const [feedbackOpen, setFeedbackOpen] = React.useState(() => {
    const saved = loadTranscriptDraftState<PlanFeedbackDraftState>(
      tabStateKey,
      feedbackDraftKey,
    );
    return saved?.feedbackOpen ?? false;
  });
  const [feedback, setFeedback] = React.useState(() => {
    const saved = loadTranscriptDraftState<PlanFeedbackDraftState>(
      tabStateKey,
      feedbackDraftKey,
    );
    return saved?.feedback ?? "";
  });
  const [submitting, setSubmitting] = React.useState(false);
  // 提交失败:null 表示没有失败;detail 是机器原话,只进 title。
  const [failure, setFailure] = React.useState<{ detail?: string } | null>(
    null,
  );
  const [localResolution, setLocalResolution] = React.useState<{
    allowed: boolean;
    resolved: boolean;
    expired?: boolean;
  } | null>(null);
  const feedbackDraftClearedRef = React.useRef(false);
  const planResolved = !!plan?.resolved || !!localResolution?.resolved;

  React.useEffect(() => {
    if (planResolved) {
      feedbackDraftClearedRef.current = true;
      clearTranscriptDraftState(tabStateKey, feedbackDraftKey);
      return;
    }
    if (feedbackDraftClearedRef.current) return;
    saveTranscriptDraftState<PlanFeedbackDraftState>(
      tabStateKey,
      feedbackDraftKey,
      {
        feedback,
        feedbackOpen,
      },
    );
  }, [feedback, feedbackDraftKey, feedbackOpen, planResolved, tabStateKey]);

  if (!plan) return null;
  const activePlan = plan;

  const bodyText = activePlan.text.replace(/^#?\s*Plan\s*\n?/i, "");
  const resolved = planResolved;
  const allowed = activePlan.resolved
    ? activePlan.allowed
    : localResolution?.allowed;
  const approved = resolved && !!allowed;
  const expired = !!activePlan.expired || !!localResolution?.expired;
  const visibleActions: PlanActionDTO[] = resolved ? [] : activePlan.actions;
  const { primary: primaryActions, refine: refineAction } =
    splitActions(visibleActions);
  const startsNewTurn = !activePlan.requestId;
  const actionsDisabled = (streamActive && startsNewTurn) || submitting;

  async function dispatchAction(action: PlanActionDTO, feedbackText: string) {
    if (!sessionId) return;
    if (submitting) return;
    if (streamActive && startsNewTurn) return;
    setFailure(null);
    setSubmitting(true);
    try {
      const resp = await ports.resolvePlanAction({
        sessionId,
        requestId: activePlan.requestId,
        actionId: action.id,
        feedback: feedbackText,
      });
      const userText = sendTextForAction(
        action,
        activePlan.requestId,
        feedbackText,
        t,
      );
      const stream = userText ? readPlanActionStream(resp) : null;
      if (stream) {
        onPlanActionStarted?.(stream, userText);
      }
      if (!activePlan.requestId) {
        setLocalResolution({
          resolved: true,
          allowed: action.kind !== "refine",
        });
      }
      feedbackDraftClearedRef.current = true;
      clearTranscriptDraftState(tabStateKey, feedbackDraftKey);
      if (action.kind === "refine") {
        setFeedbackOpen(false);
        setFeedback("");
      }
    } catch (err) {
      // 引擎已经不再等这份计划的答复：锁卡，不留着能再点。
      if (activePlan.requestId && isAskExpiredError(err)) {
        setLocalResolution({ resolved: true, allowed: false, expired: true });
        return;
      }
      setFailure({ detail: failureDetailText(err) || undefined });
    } finally {
      setSubmitting(false);
    }
  }

  const title = expired
    ? t("canonical.plan.title.expired")
    : resolved
      ? approved
        ? t("canonical.plan.title.approved")
        : t("canonical.plan.title.refining")
      : t("canonical.plan.title.pending");
  const subtitle = expired
    ? t("canonical.plan.subtitle.expired")
    : resolved
      ? approved
        ? t("canonical.plan.subtitle.approved")
        : t("canonical.plan.subtitle.refining")
      : visibleActions.length > 0
        ? t("canonical.plan.subtitle.chooseAction")
        : t("canonical.plan.subtitle.saved");

  return (
    <TranscriptCard
      data-testid="plan-card"
      role="region"
      aria-label={t("canonical.plan.aria")}
      tone={!resolved ? "pending" : approved ? "done" : "default"}
    >
      <TranscriptCardHeader
        onClick={() => setExpanded((v) => !v)}
        aria-expanded={expanded}
        className={cn(
          "gap-3",
          !resolved && "bg-status-waiting-bg/40 hover:bg-status-waiting-bg/60",
        )}
      >
        <span
          className={cn(
            "flex size-7 shrink-0 items-center justify-center rounded-lg",
            approved
              ? "bg-status-running-bg text-status-running-text"
              : "bg-primary text-primary-foreground",
          )}
        >
          {approved ? (
            <CheckCircle2 className="size-4" aria-hidden />
          ) : (
            <ClipboardList className="size-4" aria-hidden />
          )}
        </span>
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-semibold text-foreground">
            {title}
          </div>
          <div className="truncate text-xs text-muted-foreground">
            {subtitle}
          </div>
        </div>
        {activePlan.text ? (
          <span className="rounded-sm bg-muted px-2 py-0.5 font-mono text-meta text-muted-foreground">
            {t("canonical.plan.charCount", {
              count: activePlan.text.length,
            })}
          </span>
        ) : null}
      </TranscriptCardHeader>

      {expanded ? (
        <TranscriptCardBody
          data-selectable-text="true"
          className="max-h-[480px] overflow-auto"
        >
          {bodyText ? (
            <MarkdownText text={bodyText} />
          ) : (
            <div className="text-xs text-muted-foreground">
              {t("canonical.plan.empty")}
            </div>
          )}
        </TranscriptCardBody>
      ) : null}

      {visibleActions.length > 0 ? (
        <TranscriptCardBody className="flex flex-wrap items-center gap-2">
          {primaryActions.map((action) => {
            const meta = metaFor(action, activePlan, t);
            const Icon = meta.icon;
            return (
              <Button
                key={action.id}
                size="sm"
                variant={meta.variant}
                disabled={actionsDisabled}
                onClick={() => void dispatchAction(action, "")}
              >
                <Icon className="mr-1 size-3.5" aria-hidden />
                {meta.label}
              </Button>
            );
          })}
          {refineAction ? (
            <Button
              size="sm"
              variant={metaFor(refineAction, activePlan, t).variant}
              disabled={actionsDisabled}
              onClick={() => setFeedbackOpen((v) => !v)}
              aria-expanded={feedbackOpen}
            >
              {feedbackOpen ? (
                <X className="mr-1 size-3.5" aria-hidden />
              ) : (
                (() => {
                  const Icon = metaFor(refineAction, activePlan, t).icon;
                  return <Icon className="mr-1 size-3.5" aria-hidden />;
                })()
              )}
              {feedbackOpen
                ? t("canonical.plan.feedback.collapse")
                : metaFor(refineAction, activePlan, t).label}
            </Button>
          ) : null}
          {failure ? (
            <span
              title={failure.detail}
              className="text-xs text-destructive-text"
            >
              {t("canonical.plan.submitFailed")}
            </span>
          ) : null}
        </TranscriptCardBody>
      ) : null}

      {feedbackOpen && refineAction ? (
        <TranscriptCardBody className="flex flex-col gap-2 bg-muted/50">
          <div className="flex items-center gap-1.5 text-xs text-foreground">
            <MessageSquareText className="size-3.5 text-muted-foreground" />
            <span className="font-medium">
              {t("canonical.plan.feedback.title")}
            </span>
            <span className="text-muted-foreground">
              {t("canonical.plan.feedback.description")}
            </span>
          </div>
          <Textarea
            value={feedback}
            onChange={(e) => setFeedback(e.target.value)}
            placeholder={t("canonical.plan.feedback.placeholder")}
            rows={3}
            disabled={actionsDisabled}
            // 移动端 16px（iOS 聚焦小于 16px 的输入会放大视口），md 及以上 14px。
            className="text-base md:text-sm"
          />
          <div className="flex items-center justify-between gap-2">
            <span className="font-mono text-meta text-muted-foreground">
              {t("canonical.plan.feedback.charCount", {
                count: feedback.length,
              })}
            </span>
            <Button
              size="sm"
              disabled={actionsDisabled}
              onClick={() => void dispatchAction(refineAction, feedback.trim())}
            >
              <Send className="mr-1 size-3.5" aria-hidden />
              {feedback.trim()
                ? t("canonical.plan.feedback.sendWithFeedback")
                : t("canonical.plan.feedback.sendWithoutFeedback")}
            </Button>
          </div>
        </TranscriptCardBody>
      ) : null}
    </TranscriptCard>
  );
};
